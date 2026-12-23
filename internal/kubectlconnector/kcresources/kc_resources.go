// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package kcresources

import (
	"context"
	"errors"
	"fmt"

	"github.com/cisco-open/k8s-objectmatcher/patch"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	"github.com/dash0hq/dash0-operator/internal/util/resources"
)

// ErrMisconfigured is wrapped into every error that CreateOrUpdateKubectlConnectorResources returns for an invalid
// Helm level kubectl connector configuration. Such an error is permanent, reconciling again with the same configuration
// fails identically. Callers must not requeue a reconcile request for it.
var ErrMisconfigured = errors.New("the kubectl connector is misconfigured")

// ErrInvalidClusterRoleRules and ErrNoAuthorizationToken are the individual misconfigurations, so that a caller can
// report which one occurred. Both wrap ErrMisconfigured, hence errors.Is(err, ErrMisconfigured) matches either.
var (
	ErrInvalidClusterRoleRules = fmt.Errorf("%w: the custom cluster role rules are invalid", ErrMisconfigured)
	ErrNoAuthorizationToken    = fmt.Errorf("%w: no Dash0 authorization token is available", ErrMisconfigured)
)

type KubectlConnectorResourceManager struct {
	client.Client
	scheme                    *runtime.Scheme
	operatorManagerDeployment *appsv1.Deployment
	kubectlConnectorConfig    util.Agent0ConnectorConfig
}

func NewKubectlConnectorResourceManager(
	k8sClient client.Client,
	scheme *runtime.Scheme,
	operatorManagerDeployment *appsv1.Deployment,
	kubectlConnectorConfig util.Agent0ConnectorConfig,
) *KubectlConnectorResourceManager {
	return &KubectlConnectorResourceManager{
		Client:                    k8sClient,
		scheme:                    scheme,
		operatorManagerDeployment: operatorManagerDeployment,
		kubectlConnectorConfig:    kubectlConnectorConfig,
	}
}

func (m *KubectlConnectorResourceManager) CreateOrUpdateKubectlConnectorResources(
	ctx context.Context,
	extraConfig util.ExtraConfig,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	logger logd.Logger,
) (bool, bool, error) {
	if err := validateClusterRoleRules(extraConfig.KubectlConnectorClusterRoleRules); err != nil {
		logger.ErrorTelemetryCollectionIssue(err, "the custom cluster role rules for the kubectl connector "+
			"(Helm value operator.kubectlConnector.clusterRole.rules or "+
			"operator.kubectlConnector.clusterRole.additionalRules) are invalid, not creating or updating the "+
			"kubectl connector resources")
		// The rules only change when the extra config map changes, and that triggers a new reconciliation via
		// UpdateExtraConfig.
		return false, false, fmt.Errorf("%w: %w", ErrInvalidClusterRoleRules, err)
	}

	authTokenEnvVar, err := util.CreateEnvVarForAuthorization(
		m.kubectlConnectorConfig.Authorization,
		authTokenEnvVarName,
	)
	if err != nil {
		logger.ErrorTelemetryCollectionIssue(err, "no Dash0 authorization token is available for the "+
			"kubectl connector workload, not creating the kubectl connector resources")
		// The authorization is read from the operator manager's environment variables once at startup, so it cannot
		// change while the process runs.
		return false, false, fmt.Errorf("%w: %w", ErrNoAuthorizationToken, err)
	}

	desiredState, err := assembleDesiredState(
		&m.kubectlConnectorConfig,
		&authTokenEnvVar,
		extraConfig,
		m.createSelfMonitoringInput(ctx, operatorConfigurationResource, logger),
	)
	if err != nil {
		logger.Error(err, "cannot assemble the desired state of the kubectl connector resources")
		return false, false, err
	}

	legacyDeploymentIsGone, err := m.deleteLegacyResources(ctx, logger)
	if err != nil {
		logger.Error(err, "cannot delete the kubectl connector resources with the former name agent0-connector")
		return false, false, err
	}

	ownerClusterRole, err := m.findOwnerClusterRole(ctx)
	if err != nil {
		return false, false, err
	}

	resourcesHaveBeenCreated := false
	resourcesHaveBeenUpdated := false
	for _, wrapper := range desiredState {
		desiredResource := wrapper.object
		if _, isDeployment := desiredResource.(*appsv1.Deployment); isDeployment && !legacyDeploymentIsGone {
			// Two connectors with the same cluster UID would keep replacing each other's connection to the Dash0
			// backend. The deletion of the legacy deployment triggers another reconciliation, which creates the deployment.
			logger.Info(fmt.Sprintf(
				"waiting for the deployment %s/%s to be deleted before creating the deployment %s/%s",
				m.kubectlConnectorConfig.OperatorNamespace,
				LegacyDeploymentName(m.kubectlConnectorConfig.NamePrefix),
				desiredResource.GetNamespace(),
				desiredResource.GetName(),
			))
			continue
		}
		if err = m.setOwnerReference(ownerClusterRole, operatorConfigurationResource, desiredResource, logger); err != nil {
			return resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err
		}
		isNew, isChanged, err := m.createOrUpdateResource(ctx, desiredResource, logger)
		if err != nil {
			logger.Error(err, "error while creating/updating kubectl connector resource")
			return resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err
		} else if isNew {
			resourcesHaveBeenCreated = true
		} else if isChanged {
			resourcesHaveBeenUpdated = true
		}
	}

	return resourcesHaveBeenCreated, resourcesHaveBeenUpdated, nil
}

// findOwnerClusterRole returns the cluster role that owns the kubectl connector resources (see
// util.Agent0ConnectorConfig.OwnerClusterRoleName), or nil if no owner cluster role is configured. A configured owner
// cluster role that does not exist is an error: the operator does not create the kubectl connector resources without
// it, since that is the situation right after a Helm rollback to an operator version that uses the former name
// agent0-connector or after switching off the kubectl connector via Helm, while this operator manager process is still
// running.
func (m *KubectlConnectorResourceManager) findOwnerClusterRole(ctx context.Context) (*rbacv1.ClusterRole, error) {
	name := m.kubectlConnectorConfig.OwnerClusterRoleName
	if name == "" {
		return nil, nil
	}
	clusterRole := &rbacv1.ClusterRole{}
	if err := m.Get(ctx, client.ObjectKey{Name: name}, clusterRole); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf(
				"the cluster role %s, which owns the kubectl connector resources, does not exist, not creating or updating "+
					"the kubectl connector resources", name)
		}
		return nil, err
	}
	if clusterRole.DeletionTimestamp != nil {
		return nil, fmt.Errorf(
			"the cluster role %s, which owns the kubectl connector resources, is being deleted, not creating or updating "+
				"the kubectl connector resources", name)
	}
	return clusterRole, nil
}

// setOwnerReference makes the owner cluster role the only owner of the given kubectl connector resource. Without an
// owner cluster role, the resource is owned by the operator manager deployment or the operator configuration resource,
// see resources.SetOwnerReference.
func (m *KubectlConnectorResourceManager) setOwnerReference(
	ownerClusterRole *rbacv1.ClusterRole,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	object client.Object,
	logger logd.Logger,
) error {
	if ownerClusterRole == nil {
		return resources.SetOwnerReference(
			m.operatorManagerDeployment, operatorConfigurationResource, m.scheme, object, logger,
		)
	}
	// blockOwnerDeletion is deliberately not set: the OwnerReferencesPermissionEnforcement admission plugin (active on
	// OpenShift, for example) would require the permission to update the finalizers of cluster roles for it.
	object.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: rbacv1.SchemeGroupVersion.String(),
		Kind:       "ClusterRole",
		Name:       ownerClusterRole.Name,
		UID:        ownerClusterRole.UID,
	}})
	return nil
}

// deleteLegacyResources deletes the kubectl connector resources that operator versions before the rename have created
// with the former name agent0-connector (deployment, service account, cluster role and cluster role binding), and
// reports whether the legacy deployment is gone.
//
// Only resources that carry the labels the operator has set on them are deleted. The deployment is deleted with
// foreground propagation: Kubernetes removes the deployment object only after its pods have terminated, so the caller
// can wait for the deployment to be gone before it creates the new deployment, and there is never a second connector
// with the same cluster UID connected to the Dash0 backend. The service account and the RBAC resources are deleted
// after the deployment is gone, since its terminating pod might still use them.
func (m *KubectlConnectorResourceManager) deleteLegacyResources(ctx context.Context, logger logd.Logger) (bool, error) {
	namePrefix := m.kubectlConnectorConfig.NamePrefix
	namespace := m.kubectlConnectorConfig.OperatorNamespace

	legacyDeployment := &appsv1.Deployment{}
	err := m.Get(ctx, client.ObjectKey{Namespace: namespace, Name: LegacyDeploymentName(namePrefix)}, legacyDeployment)
	if err != nil && !apierrors.IsNotFound(err) {
		return false, err
	}
	if err == nil && isLegacyKubectlConnectorResource(legacyDeployment) {
		if legacyDeployment.DeletionTimestamp == nil {
			if err = m.Delete(
				ctx,
				legacyDeployment,
				client.PropagationPolicy(metav1.DeletePropagationForeground),
			); err != nil && !apierrors.IsNotFound(err) {
				return false, err
			}
			logger.Info(fmt.Sprintf(
				"deleting the deployment %s/%s, which an operator version before the rename of the agent0-connector to "+
					"kubectl connector has created", namespace, legacyDeployment.Name))
		}
		return false, nil
	}

	for _, legacyResource := range []client.Object{
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: LegacyServiceAccountName(namePrefix)}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: LegacyClusterRoleBindingName(namePrefix)}},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: LegacyClusterRoleName(namePrefix)}},
	} {
		if err = m.Get(ctx, client.ObjectKeyFromObject(legacyResource), legacyResource); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return true, err
		}
		if !isLegacyKubectlConnectorResource(legacyResource) || legacyResource.GetDeletionTimestamp() != nil {
			continue
		}
		if err = m.Delete(ctx, legacyResource); err != nil && !apierrors.IsNotFound(err) {
			return true, err
		}
		logger.Info(fmt.Sprintf(
			"deleted the resource %s, which an operator version before the rename of the agent0-connector to kubectl "+
				"connector has created", client.ObjectKeyFromObject(legacyResource)))
	}
	return true, nil
}

// isLegacyKubectlConnectorResource reports whether the given resource carries the labels that operator versions before
// the rename have set on the agent0-connector resources.
func isLegacyKubectlConnectorResource(object client.Object) bool {
	objectLabels := object.GetLabels()
	return objectLabels[util.AppKubernetesIoNameLabel] == legacyAppKubernetesIoNameValue &&
		objectLabels[util.AppKubernetesIoManagedByLabel] == appKubernetesIoManagedByValue
}

// createSelfMonitoringInput derives the self-monitoring settings for the kubectl connector workload from the
// Dash0OperatorConfiguration resource. A configuration that cannot be derived disables self-monitoring.
func (m *KubectlConnectorResourceManager) createSelfMonitoringInput(
	ctx context.Context,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	logger logd.Logger,
) selfMonitoringInput {
	if operatorConfigurationResource == nil {
		return selfMonitoringInput{}
	}

	selfMonitoringConfiguration, err :=
		selfmonitoringapiaccess.ConvertOperatorConfigurationResourceToSelfMonitoringConfiguration(
			ctx,
			m.Client,
			m.kubectlConnectorConfig.OperatorNamespace,
			operatorConfigurationResource,
			logger,
		)
	if err != nil {
		logger.Error(err, "cannot generate the self-monitoring configuration for the kubectl connector workload")
		selfMonitoringConfiguration = selfmonitoringapiaccess.SelfMonitoringConfiguration{
			SelfMonitoringEnabled: false,
		}
	}
	// ConvertOperatorConfigurationResourceToSelfMonitoringConfiguration might have resolved Kubernetes secrets to
	// literal values, which is required for the in-process self-monitoring setup in the operator manager. The
	// kubectl connector workload does not need access to resolved secret literals, it receives the secret refs as
	// environment variables of its container.
	selfMonitoringConfiguration.Token = nil
	selfMonitoringConfiguration.ResolvedSecretHeaderValues = nil
	selfMonitoringConfiguration.ResolvedTls = nil

	return selfMonitoringInput{
		configuration: selfMonitoringConfiguration,
		clusterName:   operatorConfigurationResource.Spec.ClusterName,
	}
}

func (m *KubectlConnectorResourceManager) createOrUpdateResource(
	ctx context.Context,
	desiredResource client.Object,
	logger logd.Logger,
) (bool, bool, error) {
	existingResource, err := resources.CreateEmptyReceiverFor(desiredResource)
	if err != nil {
		return false, false, err
	}
	err = m.Get(ctx, client.ObjectKeyFromObject(desiredResource), existingResource)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return false, false, err
		}
		err = m.createResource(ctx, desiredResource, logger)
		if err != nil {
			return false, false, err
		}
		return true, false, nil
	}
	hasChanged, err := resources.UpdateWithRetryOnConflict(
		ctx,
		m.Client,
		desiredResource,
		func(existingResource client.Object, desiredResource client.Object) (bool, error) {
			return m.updateResource(ctx, existingResource, desiredResource, logger)
		},
	)
	if err != nil {
		return false, false, err
	}
	return false, hasChanged, nil
}

func (m *KubectlConnectorResourceManager) createResource(
	ctx context.Context,
	desiredResource client.Object,
	logger logd.Logger,
) error {
	if err := patch.DefaultAnnotator.SetLastAppliedAnnotation(desiredResource); err != nil {
		return err
	}
	err := m.Create(ctx, desiredResource)
	if err != nil {
		return err
	}
	logger.Info(fmt.Sprintf(
		"created resource %s/%s",
		desiredResource.GetNamespace(),
		desiredResource.GetName(),
	))
	return nil
}

func (m *KubectlConnectorResourceManager) updateResource(
	ctx context.Context,
	existingResource client.Object,
	desiredResource client.Object,
	logger logd.Logger,
) (bool, error) {

	desiredResourceForComparison := desiredResource.DeepCopyObject().(client.Object)
	resources.AdoptGkeAutopilotResourceAdjustments(existingResource, desiredResourceForComparison, logger)
	patchResult, err := patch.DefaultPatchMaker.Calculate(
		existingResource,
		desiredResourceForComparison,
		patch.IgnoreField("kind"),
		patch.IgnoreField("apiVersion"),
	)
	if err != nil {
		return false, err
	}
	hasChanged := !patchResult.IsEmpty()
	if !hasChanged {
		return false, nil
	}

	if err = patch.DefaultAnnotator.SetLastAppliedAnnotation(desiredResource); err != nil {
		return false, err
	}
	resources.PreserveKubectlRestartedAtAnnotation(existingResource, desiredResource, logger)
	// Carry over the live resource version, so that a concurrent modification results in a conflict and a retry.
	desiredResource.SetResourceVersion(existingResource.GetResourceVersion())

	err = m.Update(ctx, desiredResource)
	if err != nil {
		return false, err
	}

	if m.kubectlConnectorConfig.DevelopmentMode {
		logger.Info(fmt.Sprintf(
			"resource %s/%s was out of sync and has been reconciled",
			desiredResource.GetNamespace(),
			desiredResource.GetName(),
		),
			"patch",
			util.RedactSensitiveEnvVarsInPatch(patchResult.Patch),
		)
	}

	return hasChanged, nil
}

func (m *KubectlConnectorResourceManager) DeleteResources(
	ctx context.Context,
	extraConfig util.ExtraConfig,
	logger logd.Logger,
) (bool, error) {
	logger.Info(
		fmt.Sprintf(
			"Deleting the kubectl connector Kubernetes resources in the Dash0 operator namespace %s (if existing).",
			m.kubectlConnectorConfig.OperatorNamespace,
		))
	if _, err := m.deleteLegacyResources(ctx, logger); err != nil {
		return false, err
	}
	// A missing authorization token or disabled self-monitoring are irrelevant for deleting the kubectl connector resources,
	// only their names and namespaces matter.
	desiredResources, err := assembleDesiredState(&m.kubectlConnectorConfig, nil, extraConfig, selfMonitoringInput{})
	if err != nil {
		return false, err
	}
	var allErrors []error
	resourcesHaveBeenDeleted := false
	for _, wrapper := range desiredResources {
		desiredResource := wrapper.object
		err := m.Delete(ctx, desiredResource)
		if err != nil {
			if apierrors.IsNotFound(err) {
				// A resource that we want to delete didn't exist in the first place, we can ignore this silently.
			} else {
				allErrors = append(allErrors, err)
			}
		} else {
			resourcesHaveBeenDeleted = true
			logger.Info(fmt.Sprintf(
				"deleted resource %s/%s",
				desiredResource.GetNamespace(),
				desiredResource.GetName(),
			))
		}
	}
	if len(allErrors) > 0 {
		return resourcesHaveBeenDeleted, errors.Join(allErrors...)
	}
	return resourcesHaveBeenDeleted, nil
}
