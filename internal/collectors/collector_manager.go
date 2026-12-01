// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package collectors

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/metadata"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/collectors/otelcolresources"
	"github.com/dash0hq/dash0-operator/internal/resources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	"github.com/dash0hq/dash0-operator/internal/util/pointers"
)

type CollectorManager struct {
	client.Client
	oTelColResourceManager      *otelcolresources.OTelColResourceManager
	extraConfig                 atomic.Pointer[util.ExtraConfig]
	extraConfigDefaults         util.ExtraConfig
	developmentMode             bool
	signalControlFeatureEnabled bool
	reconcileGuard              util.ReconcileGuard
	// zoneCoverageReporter warns when the Signal Control collector has fewer replicas than the cluster has
	// availability zones. See cluster.ZoneCoverageReporter.
	zoneCoverageReporter *cluster.ZoneCoverageReporter
	// targetAllocatorMtlsClientCertSecretName is the effective name of the target-allocator mTLS client cert secret as
	// of the most recent reconciliation, empty if mTLS is disabled. The collector reconciler watches this secret.
	targetAllocatorMtlsClientCertSecretName atomic.Pointer[string]
	// exportTlsReferences holds the secret and config map keys that the tls settings of the exports reference, as of the
	// most recent reconciliation. The collector reconciler watches these secrets and config maps.
	exportTlsReferences atomic.Pointer[exportTlsReferences]
}

// exportTlsReferences maps the names of the secrets and config maps in the operator namespace that the tls settings of
// the exports reference to the referenced keys.
type exportTlsReferences struct {
	secretKeys    map[string][]string
	configMapKeys map[string][]string
}

type CollectorReconcileTrigger string

const (
	logMsgOperatorConfigMissing string = "No operator configuration resource exists. No Dash0 OpenTelemetry collector " +
		"will be created, existing Dash0 OpenTelemetry collectors (if any) will be removed."
	logMsgDefaultExportMissing string = "There is an operator configuration resource (\"%s\"), but it has no export " +
		"configuration, no Dash0 OpenTelemetry collector will be created, existing Dash0 OpenTelemetry " +
		"collectors (if any) will be removed."
	logMsgTelemetryDisabled string = "Telemetry collection has been disabled explicitly via the operator configuration " +
		"resource (\"%s\"), property telemetryCollection.enabled=false, no Dash0 OpenTelemetry collector " +
		"will be created, existing Dash0 OpenTelemetry collectors (if any) will be removed."
	logMsgSceOnlyModeWithoutSignalControl string = "SCE-only mode is active, but there is no enabled Dash0SignalControl " +
		"resource or the operator configuration has no Dash0 export. No OpenTelemetry collector will be deployed, " +
		"telemetry sent to the Signal Control collector service will be lost."
)

func NewCollectorManager(
	k8sClient client.Client,
	nodeMetadataClient metadata.Interface,
	extraConfig util.ExtraConfig,
	extraConfigDefaults util.ExtraConfig,
	developmentMode bool,
	signalControlFeatureEnabled bool,
	oTelColResourceManager *otelcolresources.OTelColResourceManager,
) *CollectorManager {
	m := &CollectorManager{
		Client:                      k8sClient,
		extraConfigDefaults:         extraConfigDefaults,
		developmentMode:             developmentMode,
		signalControlFeatureEnabled: signalControlFeatureEnabled,
		oTelColResourceManager:      oTelColResourceManager,
		zoneCoverageReporter:        cluster.NewZoneCoverageReporter(nodeMetadataClient),
	}
	m.extraConfig.Store(&extraConfig)
	return m
}

func (m *CollectorManager) UpdateExtraConfig(ctx context.Context, newConfig util.ExtraConfig, logger logd.Logger) {
	previousConfig := m.extraConfig.Swap(&newConfig)
	if previousConfig == nil || !reflect.DeepEqual(*previousConfig, newConfig) {
		hasBeenReconciled, err := m.ReconcileOpenTelemetryCollector(ctx)
		if err != nil {
			logger.ErrorTelemetryCollectionIssue(err, "Failed to create/update collector resources after extra config map update.")
		}
		if hasBeenReconciled {
			logger.Info("successfully reconciled collector resources after extra config map update")
		}
	} else {
		logger.Info("ignoring extra config map update, both the new and the old extra config map have the same content")
	}
}

// NotifyOperatorManagerJustBecameLeader reconciles the collector resources again if warnings about GOMEMLIMIT
// inversions have been skipped while this replica was not the leader, so that these warnings are logged now.
func (m *CollectorManager) NotifyOperatorManagerJustBecameLeader(ctx context.Context, logger logd.Logger) {
	if !m.oTelColResourceManager.ConsumeSkippedReports() {
		return
	}
	logger.Info("reconciling the collector resources to report warnings that have been skipped before this replica " +
		"became leader")
	go func() {
		if _, err := m.ReconcileOpenTelemetryCollector(ctx); err != nil {
			logger.ErrorTelemetryCollectionIssue(
				err,
				"Failed to reconcile the collector resources after this replica has become leader.",
			)
		}
	}()
}

// TargetAllocatorMtlsClientCertSecretName returns the effective name of the target-allocator mTLS client cert secret
// as of the most recent reconciliation, or an empty string if mTLS is disabled or no reconciliation has happened yet.
func (m *CollectorManager) TargetAllocatorMtlsClientCertSecretName() string {
	if secretName := m.targetAllocatorMtlsClientCertSecretName.Load(); secretName != nil {
		return *secretName
	}
	return ""
}

func (m *CollectorManager) storeTargetAllocatorMtlsClientCertSecretName(extraConfig util.ExtraConfig) {
	secretName := ""
	if extraConfig.TargetAllocatorMtlsEnabled {
		secretName = extraConfig.TargetAllocatorMtlsClientCertSecretName
	}
	m.targetAllocatorMtlsClientCertSecretName.Store(&secretName)
}

// ExportTlsReferencedKeys returns the keys of the secret (isSecret=true) or config map with the given name in the
// operator namespace that the tls settings of the exports reference as of the most recent reconciliation, or nil if the
// object is not referenced.
func (m *CollectorManager) ExportTlsReferencedKeys(name string, isSecret bool) []string {
	references := m.exportTlsReferences.Load()
	if references == nil {
		return nil
	}
	if isSecret {
		return references.secretKeys[name]
	}
	return references.configMapKeys[name]
}

func (m *CollectorManager) storeExportTlsReferences(
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	allMonitoringResources []dash0v1beta1.Dash0Monitoring,
) {
	references := &exportTlsReferences{secretKeys: map[string][]string{}, configMapKeys: map[string][]string{}}
	addCertificateSource := func(source *dash0common.CertificateSource) {
		if source == nil {
			return
		}
		if source.SecretKeyRef != nil {
			references.secretKeys[source.SecretKeyRef.Name] =
				append(references.secretKeys[source.SecretKeyRef.Name], source.SecretKeyRef.Key)
		}
		if source.ConfigMapKeyRef != nil {
			references.configMapKeys[source.ConfigMapKeyRef.Name] =
				append(references.configMapKeys[source.ConfigMapKeyRef.Name], source.ConfigMapKeyRef.Key)
		}
	}
	addTls := func(tls *dash0common.TlsConfiguration) {
		if tls == nil {
			return
		}
		addCertificateSource(tls.Ca)
		addCertificateSource(tls.Cert)
		if tls.Key != nil && tls.Key.SecretKeyRef != nil {
			references.secretKeys[tls.Key.SecretKeyRef.Name] =
				append(references.secretKeys[tls.Key.SecretKeyRef.Name], tls.Key.SecretKeyRef.Key)
		}
	}
	var allExports []dash0common.Export
	if operatorConfigurationResource != nil {
		allExports = append(allExports, operatorConfigurationResource.EffectiveExports()...)
	}
	for _, monitoringResource := range allMonitoringResources {
		allExports = append(allExports, monitoringResource.EffectiveExports()...)
	}
	for _, export := range allExports {
		if export.Grpc != nil {
			addTls(export.Grpc.Tls)
		}
		if export.Http != nil {
			addTls(export.Http.Tls)
		}
	}
	m.exportTlsReferences.Store(references)
}

// ReconcileOpenTelemetryCollector can be triggered by a
//  1. a reconcile request from the Dash0OperatorConfiguration resource.
//  2. a reconcile request from a Dash0Monitoring resource in the cluster.
//  3. a change event on one of the OpenTelemetry collector related resources that the operator manages (a change to one
//     of "our" config maps or similar), on the target-allocator mTLS client cert secret, or on a secret or config map
//     that the tls settings of an export reference.
//  4. a file change event picked up by the extra config map watcher
//  5. this replica becoming leader after warnings about GOMEMLIMIT inversions have been skipped
//
// Returns a boolean flag indicating whether the reconciliation has been performed (true) or has been cancelled, due
// to another reconciliation already being in progress or because the resource has been deleted by the operator.
// A return value of (true, nil) does not necessarily indicate that any collector resource has been created, updated, or
// deleted; it only indicates that the reconciliation has been performed.
//
// A request that arrives while a reconciliation is in progress is not executed. The reconciliation which is in progress
// repeats itself once it is done, see util.ReconcileGuard. Without that, an operator configuration or extra config
// change arriving mid-reconciliation would be stored but never applied, since none of the controllers requeues
// periodically.
func (m *CollectorManager) ReconcileOpenTelemetryCollector(
	ctx context.Context,
) (bool, error) {
	logger := logd.FromContext(ctx)

	return m.reconcileGuard.Run(
		func() (bool, error) {
			return m.reconcileOpenTelemetryCollector(ctx, logger)
		},
		func() {
			logger.Debug("creation/update of the OpenTelemetry collector resources is already in progress, the " +
				"additional reconciliation request will be served by the reconciliation which is in progress.")
		},
		func() {
			logger.Warn("the reconciliation of the OpenTelemetry collector resources kept being triggered while it was " +
				"running, stopped repeating it, the pending reconciliation request is dropped.")
		},
	)
}

// reconcileOpenTelemetryCollector is the body of ReconcileOpenTelemetryCollector, executed under the manager's
// reconcile guard. It reads the operator configuration resource, the monitoring resources, the Signal Control resource
// and the extra config itself, which is what allows the guard to repeat it for a trigger that arrived while it was
// running.
func (m *CollectorManager) reconcileOpenTelemetryCollector(ctx context.Context, logger logd.Logger) (bool, error) {
	operatorConfigurationResource, err := m.findOperatorConfigurationResource(ctx, logger)
	if err != nil {
		return false, err
	}
	if operatorConfigurationResource != nil {
		logger.Debug("found operator configuration resource for collector reconciliation", "name", operatorConfigurationResource.Name)
	} else {
		logger.Debug("no operator configuration resource found for collector reconciliation")
	}
	allMonitoringResources, err := m.findAllMonitoringResources(ctx, logger)
	if err != nil {
		return false, err
	}
	logger.Debug("found available monitoring resources for collector reconciliation", "count", len(allMonitoringResources))
	var signalControlResource *dash0v1alpha1.Dash0SignalControl
	signalControlEnabled := false
	if m.signalControlFeatureEnabled {
		signalControlResource, err = m.findSignalControlResource(ctx, logger)
		if err != nil {
			return false, err
		}
		if signalControlResource != nil {
			logger.Debug("found Signal Control resource for collector reconciliation", "name", signalControlResource.Name)
		} else {
			logger.Debug("no Signal Control resource found for collector reconciliation")
		}

		signalControlEnabled = signalControlResource != nil &&
			(signalControlResource.Spec.Enabled == nil || *signalControlResource.Spec.Enabled)

		// Gate Signal Control on a Dash0 export in the operator configuration. Signal Control requires a Dash0 export
		// with an auth token for the Decision Maker connection; without it, treat Signal Control as absent so the
		// collector is rendered without any Signal Control components (plain collector image and config). Note the
		// operator configuration export precondition below only removes the collector when there is no export at all;
		// an Http/Grpc-only export would still build a collector, so this Dash0-specific gate is required separately.
		if signalControlEnabled &&
			(operatorConfigurationResource == nil || !operatorConfigurationResource.HasDash0ExportConfigured()) {
			logger.WarnTelemetryCollectionIssue("Signal Control is enabled, but the operator configuration has no " +
				"Dash0 export; Signal Control components will not be added to the collector.")
			signalControlResource = nil
		}
	}

	fileExtraConfig := m.extraConfig.Load()
	if fileExtraConfig == nil {
		return false, fmt.Errorf("extra config is nil in CollectorManager#ReconcileOpenTelemetryCollector")
	}
	extraConfig := util.EffectiveExtraConfig(
		*fileExtraConfig, m.extraConfigDefaults, operatorConfigurationResource, signalControlResource)
	m.storeTargetAllocatorMtlsClientCertSecretName(extraConfig)
	m.storeExportTlsReferences(operatorConfigurationResource, allMonitoringResources)

	if operatorConfigurationResource == nil {
		logger.WarnTelemetryCollectionIssue(logMsgOperatorConfigMissing)
		err = m.removeOpenTelemetryCollector(ctx, extraConfig, logger)
		return err == nil, err
	} else if !pointers.ReadBoolPointerWithDefault(operatorConfigurationResource.Spec.TelemetryCollection.Enabled, true) &&
		// SCE-only mode implies telemetryCollection.enabled=false, but the Signal Control collector is still deployed.
		!m.oTelColResourceManager.SignalControlSceOnlyMode() {
		logger.Info(fmt.Sprintf(logMsgTelemetryDisabled, operatorConfigurationResource.Name))
		err = m.removeOpenTelemetryCollector(ctx, extraConfig, logger)
		return err == nil, err
	} else if !operatorConfigurationResource.HasExportsConfigured() {
		logger.Info(fmt.Sprintf(logMsgDefaultExportMissing, operatorConfigurationResource.Name))
		err = m.removeOpenTelemetryCollector(ctx, extraConfig, logger)
		return err == nil, err
	} else {
		// Only relevant when a Signal Control collector is actually deployed: the resource may exist while being
		// explicitly disabled or without a Dash0 export, in which case there is nothing to spread over
		// availability zones.
		if signalControlResource != nil && signalControlEnabled {
			m.warnAboutInsufficientZoneCoverage(ctx, extraConfig, logger)
		} else if m.oTelColResourceManager.SignalControlSceOnlyMode() {
			logger.WarnTelemetryCollectionIssue(logMsgSceOnlyModeWithoutSignalControl)
		}
		err = m.createOrUpdateOpenTelemetryCollector(
			ctx,
			operatorConfigurationResource,
			allMonitoringResources,
			signalControlResource,
			extraConfig,
			logger,
		)
		return err == nil, err
	}
}

// warnAboutInsufficientZoneCoverage warns when the cluster has more availability zones than the Signal Control
// collector has replicas. The collector's service prefers endpoints in the sender's own zone, but kube-proxy can only
// do that for zones that actually have a ready endpoint; senders in the remaining zones fall back to the full endpoint
// set and their telemetry crosses zones.
//
// This deliberately only warns. Deriving the replica count from the zone count would mean writing spec.replicas from
// the reconciler that also watches that very deployment, so any nondeterminism in the zone count would turn into
// replica churn - and every restarted replica discards its tail-sampling reservoir.
func (m *CollectorManager) warnAboutInsufficientZoneCoverage(
	ctx context.Context,
	extraConfig util.ExtraConfig,
	logger logd.Logger,
) {
	m.zoneCoverageReporter.Report(ctx, extraConfig.SignalControlCollectorReplicas, cluster.ZoneCoverageMessages{
		Warn: func(zoneCount int, replicaCount int32) string {
			return fmt.Sprintf(
				"The cluster has %d availability zones but the Signal Control collector runs with %d replicas, so at least "+
					"one zone has no Signal Control collector pod. Telemetry from those zones is sent to a collector in "+
					"another zone, which works but incurs cross-zone traffic cost. Set "+
					"operator.collectors.signalControlCollectorReplicas (or spec.components.collector.replicas in the "+
					"Dash0SignalControl resource) to at least %d to avoid that.",
				zoneCount, replicaCount, zoneCount,
			)
		},
		Resolved: func(zoneCount int, replicaCount int32) string {
			return fmt.Sprintf(
				"The Signal Control collector now runs with %d replicas across %d availability zones, so every zone has a "+
					"Signal Control collector pod and cross-zone traffic is avoided.",
				replicaCount, zoneCount,
			)
		},
		ListErrDebug: "cannot list nodes to check the Signal Control collector's availability zone coverage",
	}, logger)
}

func (m *CollectorManager) createOrUpdateOpenTelemetryCollector(
	ctx context.Context,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	allMonitoringResources []dash0v1beta1.Dash0Monitoring,
	signalControlResource *dash0v1alpha1.Dash0SignalControl,
	extraConfig util.ExtraConfig,
	logger logd.Logger,
) error {
	slices.SortFunc(
		allMonitoringResources,
		func(mr1 dash0v1beta1.Dash0Monitoring, mr2 dash0v1beta1.Dash0Monitoring) int {
			return strings.Compare(mr1.Namespace, mr2.Namespace)
		},
	)
	resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err :=
		m.oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
			ctx,
			extraConfig,
			operatorConfigurationResource,
			allMonitoringResources,
			signalControlResource,
			logger,
		)
	if otelcolresources.IsExportTlsReferenceError(err) {
		// Not returned as an error, so that it does not hold up the other reconciliations of the operator
		// configuration. The watch on the referenced secrets and config maps triggers the next attempt.
		logger.ErrorTelemetryCollectionIssue(
			err,
			"the tls settings of an export of the operator configuration resource cannot be applied, the "+
				"OpenTelemetry collector resources are not updated until the referenced secret or config map is fixed",
		)
		return nil
	} else if err != nil {
		logger.ErrorTelemetryCollectionIssue(
			err,
			"failed to create one or more of the OpenTelemetry collector DaemonSet/Deployment resources, some or "+
				"all telemetry will be missing",
		)
		return err
	}
	if resourcesHaveBeenCreated && resourcesHaveBeenUpdated {
		logger.Info("OpenTelemetry collector Kubernetes resources have been created and updated.")
	} else if resourcesHaveBeenCreated {
		logger.Info("OpenTelemetry collector Kubernetes resources have been created.")
	} else if resourcesHaveBeenUpdated {
		logger.Info("OpenTelemetry collector Kubernetes resources have been updated.")
	} else {
		logger.Debug("OpenTelemetry collector Kubernetes resources are already up to date, no changes required")
	}
	return nil
}

func (m *CollectorManager) removeOpenTelemetryCollector(
	ctx context.Context,
	extraConfig util.ExtraConfig,
	logger logd.Logger,
) error {
	resourcesHaveBeenDeleted, err := m.oTelColResourceManager.DeleteResources(
		ctx,
		extraConfig,
		logger,
	)
	if err != nil {
		logger.Error(
			err,
			"Failed to delete the OpenTelemetry collector Kubernetes resources, requeuing reconcile request.",
		)
		return err
	}
	if resourcesHaveBeenDeleted {
		logger.Info("OpenTelemetry collector Kubernetes resources have been deleted.")
	} else {
		logger.Debug("no OpenTelemetry collector Kubernetes resources to delete")
	}
	return nil
}

func (m *CollectorManager) findOperatorConfigurationResource(
	ctx context.Context,
	logger logd.Logger,
) (*dash0v1alpha1.Dash0OperatorConfiguration, error) {
	operatorConfigurationResource, err := resources.FindUniqueOrMostRecentResourceInScope(
		ctx,
		m.Client,
		"", /* cluster-scope, thus no namespace */
		&dash0v1alpha1.Dash0OperatorConfiguration{},
		logger,
	)
	if err != nil {
		return nil, err
	}
	if operatorConfigurationResource == nil {
		return nil, nil
	}
	return operatorConfigurationResource.(*dash0v1alpha1.Dash0OperatorConfiguration), nil
}

func (m *CollectorManager) findSignalControlResource(
	ctx context.Context,
	logger logd.Logger,
) (*dash0v1alpha1.Dash0SignalControl, error) {
	signalControlResource, err := resources.FindUniqueOrMostRecentResourceInScope(
		ctx,
		m.Client,
		"",
		&dash0v1alpha1.Dash0SignalControl{},
		logger,
	)
	if err != nil {
		return nil, err
	}
	if signalControlResource == nil {
		return nil, nil
	}
	return signalControlResource.(*dash0v1alpha1.Dash0SignalControl), nil
}

func (m *CollectorManager) findAllMonitoringResources(
	ctx context.Context,
	logger logd.Logger,
) ([]dash0v1beta1.Dash0Monitoring, error) {
	monitoringResourceList := dash0v1beta1.Dash0MonitoringList{}
	if err := m.List(
		ctx,
		&monitoringResourceList,
		&client.ListOptions{},
	); err != nil {
		logger.ErrorTelemetryCollectionIssue(err, "Failed to list all Dash0 monitoring resources, requeuing reconcile request.")
		return nil, err
	}

	// filter monitoring resources that are not in state available
	monitoringResources := make([]dash0v1beta1.Dash0Monitoring, 0, len(monitoringResourceList.Items))
	for _, mr := range monitoringResourceList.Items {
		availableCondition := meta.FindStatusCondition(
			mr.Status.Conditions,
			string(dash0common.ConditionTypeAvailable),
		)
		if availableCondition == nil || availableCondition.Status != metav1.ConditionTrue {
			continue
		}
		monitoringResources = append(monitoringResources, mr)
	}
	logger.Debug(
		"filtered monitoring resources by availability",
		"total", len(monitoringResourceList.Items),
		"available", len(monitoringResources),
	)
	return monitoringResources, nil
}
