// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package kubectlconnector

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/events"
	k8sretry "k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/kubectlconnector/kcresources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	"github.com/dash0hq/dash0-operator/internal/util/pointers"
	"github.com/dash0hq/dash0-operator/internal/util/resources"
)

type KubectlConnectorManager struct {
	client.Client
	kubectlConnectorResourceManager *kcresources.KubectlConnectorResourceManager
	eventRecorder                   events.EventRecorder
	extraConfig                     atomic.Pointer[util.ExtraConfig]
	extraConfigDefaults             util.ExtraConfig
	developmentMode                 bool
	reconcileGuard                  util.ReconcileGuard
	leaderElectionAware             util.LeaderElectionAware
}

type KubectlConnectorReconcileTrigger string

const (
	TriggeredByWatchEvent                                  KubectlConnectorReconcileTrigger = "watch"
	TriggeredByDash0OperatorConfigurationResourceReconcile KubectlConnectorReconcileTrigger = "resource"

	kubectlConnectorDisabledMessage = "The operator has not deployed the kubectl connector because it is disabled " +
		"in the Dash0 operator configuration resource (kubectlConnector.enabled: false)."
)

func NewKubectlConnectorManager(
	k8sClient client.Client,
	extraConfig util.ExtraConfig,
	extraConfigDefaults util.ExtraConfig,
	developmentMode bool,
	kubectlConnectorResourceManager *kcresources.KubectlConnectorResourceManager,
	eventRecorder events.EventRecorder,
	leaderElectionAware util.LeaderElectionAware,
) *KubectlConnectorManager {
	m := &KubectlConnectorManager{
		Client:                          k8sClient,
		extraConfigDefaults:             extraConfigDefaults,
		developmentMode:                 developmentMode,
		kubectlConnectorResourceManager: kubectlConnectorResourceManager,
		eventRecorder:                   eventRecorder,
		leaderElectionAware:             leaderElectionAware,
	}
	m.extraConfig.Store(&extraConfig)
	return m
}

// UpdateExtraConfig applies an updated extra config map (e.g. changed labels, annotations, tolerations or node
// affinity) to the kubectl connector resources managed by the operator.
func (m *KubectlConnectorManager) UpdateExtraConfig(ctx context.Context, newConfig util.ExtraConfig, logger logd.Logger) {
	previousConfig := m.extraConfig.Swap(&newConfig)
	if !m.leaderElectionAware.IsLeader() {
		// The extra config map watch runs in every operator manager replica, including a replica that has not acquired
		// the leader lease, for example an operator manager pod of the next version that is waiting for the previous
		// one to terminate. Only the leader manages the kubectl connector resources. The stored configuration is applied
		// by the first reconciliation after this replica has become leader.
		logger.Info("not reconciling the kubectl connector resources after the extra config map update, this " +
			"operator manager replica is not the leader")
		return
	}
	if previousConfig == nil || !reflect.DeepEqual(*previousConfig, newConfig) {
		hasBeenReconciled, err := m.ReconcileKubectlConnector(ctx, TriggeredByWatchEvent)
		if err != nil {
			logger.ErrorTelemetryCollectionIssue(err, "Failed to create/update kubectl connector resources after extra config map update.")
		}
		if hasBeenReconciled {
			logger.Info("successfully reconciled kubectl connector resources after extra config map update")
		}
	} else {
		logger.Info("ignoring extra config map update, both the new and the old extra config map have the same content")
	}
}

// ReconcileKubectlConnector can be triggered by
// 1. a reconcile request from the Dash0OperatorConfiguration resource, or
// 2. a change event on one of the kubectl connector related resources that the operator manages.
//
// Returns a boolean flag indicating whether the reconciliation has been performed (true) or has been cancelled, due to
// another reconciliation already being in progress or due to the kubectl connector being misconfigured. A return value
// of (true, nil) does not necessarily indicate that any kubectl connector resource has been created, updated, or
// deleted; it only indicates that the reconciliation has been performed.
//
// A request that arrives while a reconciliation is in progress is not executed. The reconciliation which is in progress
// repeats itself once it is done, see util.ReconcileGuard. Without that, a corrected extra config map arriving
// mid-reconciliation would be stored but never applied, since neither controller requeues periodically.
//
// A misconfiguration of the kubectl connector is reported as (false, nil): the error is not passed on to the caller,
// since requeuing the reconcile request cannot fix it, and since reconciling kubectl connector must not block the
// caller's remaining reconciliation steps. It is reported in the status of the Dash0OperatorConfiguration resource
// (status.agent0Connector) and, on a change of the outcome, as a Kubernetes event.
func (m *KubectlConnectorManager) ReconcileKubectlConnector(
	ctx context.Context,
	trigger KubectlConnectorReconcileTrigger,
) (bool, error) {
	logger := logd.FromContext(ctx)
	logger.Debug("ReconcileKubectlConnector", "trigger", trigger)

	return m.reconcileGuard.Run(
		func() (bool, error) {
			return m.reconcileKubectlConnector(ctx, logger)
		},
		func() {
			if m.developmentMode {
				logger.Info("creation/update of the kubectl connector resources is already in progress, the " +
					"additional reconciliation request will be served by the reconciliation which is in progress.")
			}
		},
		func() {
			logger.Warn("the reconciliation of the kubectl connector resources kept being triggered while it was running, " +
				"stopped repeating it, the pending reconciliation request is dropped.")
		},
	)
}

// reconcileKubectlConnector is the body of ReconcileKubectlConnector, executed under the manager's reconcile guard. It
// reads the operator configuration resource and the extra config itself, which is what allows the guard to repeat it
// for a trigger that arrived while it was running.
func (m *KubectlConnectorManager) reconcileKubectlConnector(ctx context.Context, logger logd.Logger) (bool, error) {
	operatorConfigurationResource, err := resources.FindOperatorConfigurationResource(ctx, m.Client, logger)
	if err != nil {
		return false, err
	}

	fileExtraConfig := m.extraConfig.Load()
	if fileExtraConfig == nil {
		return false, fmt.Errorf("extra config is nil in KubectlConnectorManager#ReconcileKubectlConnector")
	}
	extraConfig := util.EffectiveExtraConfig(*fileExtraConfig, m.extraConfigDefaults, operatorConfigurationResource, nil)

	if operatorConfigurationResource == nil {
		logger.Debug("The Dash0OperatorConfiguration resource is missing or has been deleted, the kubectl connector " +
			"deployment (if present) will be removed.")
		err = m.removeKubectlConnector(ctx, extraConfig, logger)
		return err == nil, err
	}

	if !m.kubectlConnectorEnabled(operatorConfigurationResource) {
		logger.Debug("The kubectl connector deployment is disabled, it (if present) will be removed.")
		if err = m.removeKubectlConnector(ctx, extraConfig, logger); err != nil {
			return false, err
		}
		m.reportKubectlConnectorDisabled(ctx, operatorConfigurationResource, logger)
		return true, nil
	}

	hasBeenReconciled, err := m.createOrUpdateKubectlConnector(ctx, extraConfig, operatorConfigurationResource, logger)
	m.reportKubectlConnectorStatus(ctx, operatorConfigurationResource, err, logger)
	if errors.Is(err, kcresources.ErrMisconfigured) {
		// Requeuing the reconcile request cannot fix a Helm-level misconfiguration, and kubectl connector deployment must
		// not block the remaining reconciliation steps for the Dash0OperatorConfiguration resource. The status and the
		// Kubernetes event above report it instead.
		return false, nil
	}
	return hasBeenReconciled, err
}

// kubectlConnectorEnabled reports whether the optional kubectl connector deployment should be managed. The
// KubectlConnectorManager only exists when the kubectl connector is enabled via the Helm chart
// (operator.kubectlConnector.enabled, or its deprecated predecessor operator.agent0Connector.enabled), see
// setupAgent0ConnectorManager, so only the opt-out in spec.kubectlConnector.enabled (or the deprecated
// spec.agent0Connector.enabled) of the Dash0OperatorConfiguration resource is evaluated here.
func (m *KubectlConnectorManager) kubectlConnectorEnabled(
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
) bool {
	// The default fallback here (if neither spec.kubectlConnector.enabled nor the deprecated spec.agent0Connector.enabled
	// is set) is true; we only get here if the kubectl connector has been enabled via Helm, so the user has already
	// intentionally enabled it at the Helm level.
	return pointers.ReadBoolPointerWithDefault(
		operatorConfigurationResource.Spec.EffectiveKubectlConnector().Enabled, true)
}

// reportKubectlConnectorStatus records the outcome of the last attempt to create or update the kubectl connector
// resources in the status of the Dash0OperatorConfiguration resource and queues a Kubernetes event when the outcome
// changed.
func (m *KubectlConnectorManager) reportKubectlConnectorStatus(
	ctx context.Context,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	reconcileErr error,
	logger logd.Logger,
) {
	deployed := reconcileErr == nil
	reason := StatusReasonDeployed
	message := "The operator has deployed the kubectl connector."
	if !deployed {
		reason = kubectlConnectorFailureReason(reconcileErr)
		message = kubectlConnectorFailureMessage(reason, reconcileErr)
	}

	changed, err := m.updateKubectlConnectorStatus(
		ctx,
		operatorConfigurationResource,
		func(resource *dash0v1alpha1.Dash0OperatorConfiguration) bool {
			return resource.SetKubectlConnectorStatus(deployed, reason, message)
		},
	)
	if err != nil {
		logger.Error(err, "cannot record the kubectl connector status in the Dash0OperatorConfiguration resource")
		return
	}
	if !changed {
		return
	}
	if deployed {
		util.QueueKubectlConnectorDeployedEvent(m.eventRecorder, operatorConfigurationResource)
	} else {
		util.QueueKubectlConnectorNotDeployedEvent(m.eventRecorder, operatorConfigurationResource, message)
	}
}

// reportKubectlConnectorDisabled records in the status of the Dash0OperatorConfiguration resource that the
// kubectl connector is not deployed because it is disabled, and queues a Kubernetes event when the outcome changed.
// Reporting the reason instead of removing the status is what distinguishes a deliberately disabled kubectl connector
// from one that the operator has never deployed or has failed to deploy.
func (m *KubectlConnectorManager) reportKubectlConnectorDisabled(
	ctx context.Context,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	logger logd.Logger,
) {
	changed, err := m.updateKubectlConnectorStatus(
		ctx,
		operatorConfigurationResource,
		func(resource *dash0v1alpha1.Dash0OperatorConfiguration) bool {
			return resource.SetKubectlConnectorStatus(false, StatusReasonDisabled, kubectlConnectorDisabledMessage)
		},
	)
	if err != nil {
		logger.Error(err, "cannot record the kubectl connector status in the Dash0OperatorConfiguration resource")
		return
	}
	if !changed {
		return
	}
	util.QueueKubectlConnectorDisabledEvent(m.eventRecorder, operatorConfigurationResource, kubectlConnectorDisabledMessage)
}

// updateKubectlConnectorStatus applies the given modification to the status of the Dash0OperatorConfiguration resource
// and reports whether the outcome changed. The resource is read again for every attempt: the kubectl connector is
// reconciled from three independent triggers, which can collide with each other and with the status update of the
// operator configuration controller.
func (m *KubectlConnectorManager) updateKubectlConnectorStatus(
	ctx context.Context,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	modify func(*dash0v1alpha1.Dash0OperatorConfiguration) bool,
) (bool, error) {
	changed := false
	err := k8sretry.RetryOnConflict(k8sretry.DefaultRetry, func() error {
		resource := &dash0v1alpha1.Dash0OperatorConfiguration{}
		if err := m.Get(ctx, client.ObjectKeyFromObject(operatorConfigurationResource), resource); err != nil {
			return err
		}
		// A status that an older operator version has written only to status.agent0Connector needs to be written once
		// to status.kubectlConnector as well, even if the outcome itself did not change.
		mirrorMissing := resource.Status.KubectlConnectorStatusNeedsMirroring()
		changed = modify(resource)
		if !changed && !mirrorMissing {
			return nil
		}
		return m.Status().Update(ctx, resource)
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// The programmatic identifiers reported in status.agent0Connector.reason of the Dash0OperatorConfiguration resource.
// They name the individual outcome and are therefore more specific than the reason of the Kubernetes event, which only
// distinguishes deployed, not deployed and disabled. A new failure mode needs an entry here and in
// kubectlConnectorFailureReason, otherwise it is reported as StatusReasonReconcileFailed.
const (
	StatusReasonDeployed                   = "Deployed"
	StatusReasonDisabled                   = "Disabled"
	StatusReasonInvalidClusterRoleRules    = "InvalidClusterRoleRules"
	StatusReasonNoAuthorizationToken       = "NoAuthorizationToken"
	StatusReasonOperatorMissingPermissions = "OperatorMissingPermissions"
	StatusReasonReconcileFailed            = "ReconcileFailed"
)

// kubectlConnectorFailureReason maps a reconcile error to the programmatic identifier reported in the status.
func kubectlConnectorFailureReason(err error) string {
	switch {
	case errors.Is(err, kcresources.ErrInvalidClusterRoleRules):
		return StatusReasonInvalidClusterRoleRules
	case errors.Is(err, kcresources.ErrNoAuthorizationToken):
		return StatusReasonNoAuthorizationToken
	case apierrors.IsForbidden(err):
		return StatusReasonOperatorMissingPermissions
	default:
		return StatusReasonReconcileFailed
	}
}

// kubectlConnectorFailureMessage describes a reconcile failure for the status and for the Kubernetes event.
func kubectlConnectorFailureMessage(reason string, err error) string {
	if reason != StatusReasonOperatorMissingPermissions {
		return err.Error()
	}
	return fmt.Sprintf(
		"The API server rejected a kubectl connector resource as forbidden. One possible cause is Kubernetes' "+
			"privilege escalation prevention (the operator can only grant permissions it holds itself). The API "+
			"server reported: %s",
		err.Error(),
	)
}

// createOrUpdateKubectlConnector creates or updates the kubectl connector resources. The returned flag reports whether
// the resources have been reconciled. Every error is passed on, including a misconfiguration, which the caller reports
// via the status and a Kubernetes event before it stops the error from reaching its own caller.
func (m *KubectlConnectorManager) createOrUpdateKubectlConnector(
	ctx context.Context,
	extraConfig util.ExtraConfig,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	logger logd.Logger,
) (bool, error) {
	resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err :=
		m.kubectlConnectorResourceManager.CreateOrUpdateKubectlConnectorResources(
			ctx,
			extraConfig,
			operatorConfigurationResource,
			logger,
		)
	if err != nil {
		if !errors.Is(err, kcresources.ErrMisconfigured) {
			// The resource manager has already logged the details of a misconfiguration.
			logger.Error(err, "failed to create one or more of the kubectl connector resources")
		}
		return false, err
	}

	if resourcesHaveBeenCreated && resourcesHaveBeenUpdated {
		logger.Info("kubectl connector Kubernetes resources have been created and updated.")
	} else if resourcesHaveBeenCreated {
		logger.Info("kubectl connector Kubernetes resources have been created.")
	} else if resourcesHaveBeenUpdated {
		logger.Info("kubectl connector Kubernetes resources have been updated.")
	} else {
		logger.Debug("kubectl connector Kubernetes resources are already up to date, no changes required")
	}

	return true, nil
}

func (m *KubectlConnectorManager) removeKubectlConnector(
	ctx context.Context,
	extraConfig util.ExtraConfig,
	logger logd.Logger,
) error {
	resourcesHaveBeenDeleted, err := m.kubectlConnectorResourceManager.DeleteResources(ctx, extraConfig, logger)
	if err != nil {
		logger.Error(err, "Failed to delete the kubectl connector Kubernetes resources, requeuing reconcile request.")
		return err
	}
	if resourcesHaveBeenDeleted {
		logger.Info("kubectl connector Kubernetes resources have been deleted.")
	} else {
		logger.Debug("no kubectl connector Kubernetes resources to delete")
	}
	return nil
}
