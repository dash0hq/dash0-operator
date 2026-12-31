// SPDX-FileCopyrightText: Copyright 2025 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package resources

import (
	"context"
	"fmt"
	"strings"

	"github.com/dash0hq/dash0-operator/internal/resources"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	appsv1 "k8s.io/api/apps/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
)

// todo: merge with resources_util

func FindOperatorConfigurationResource(
	ctx context.Context,
	k8sClient client.Client,
	logger logd.Logger,
) (*dash0v1alpha1.Dash0OperatorConfiguration, error) {
	operatorConfigurationResource, err := resources.FindUniqueOrMostRecentResourceInScope(
		ctx,
		k8sClient,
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

func FindAllMonitoringResources(
	ctx context.Context,
	k8sClient client.Client,
	logger logd.Logger,
) ([]dash0v1beta1.Dash0Monitoring, error) {
	monitoringResourceList := dash0v1beta1.Dash0MonitoringList{}
	if err := k8sClient.List(
		ctx,
		&monitoringResourceList,
		&client.ListOptions{},
	); err != nil {
		logger.Error(err, "Failed to list all Dash0 monitoring resources, requeuing reconcile request.")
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
	return monitoringResources, nil
}

func CreateEmptyReceiverFor(desiredResource client.Object) (client.Object, error) {
	objectKind := desiredResource.GetObjectKind()
	gvk := schema.GroupVersionKind{
		Group:   objectKind.GroupVersionKind().Group,
		Version: objectKind.GroupVersionKind().Version,
		Kind:    objectKind.GroupVersionKind().Kind,
	}
	runtimeObject, err := scheme.Scheme.New(gvk)
	if err != nil {
		return nil, err
	}
	return runtimeObject.(client.Object), nil
}

// SetOwnerReference sets the owner reference of the given object, depending on its scope. Namespaced objects are owned
// by the operator manager deployment. Cluster-scoped objects cannot have a namespace-scoped owner, so they are owned by
// the (cluster-scoped) operator configuration resource instead; without an owner they would never be garbage collected,
// e.g. when the operator is uninstalled. If the object is cluster-scoped and there is no operator configuration
// resource, no owner reference is set.
func SetOwnerReference(
	operatorManagerDeployment *appsv1.Deployment,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	scheme *runtime.Scheme,
	object client.Object,
	logger logd.Logger,
) error {
	var owner client.Object
	if object.GetNamespace() != "" {
		owner = &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: operatorManagerDeployment.Namespace,
				Name:      operatorManagerDeployment.Name,
				UID:       operatorManagerDeployment.UID,
			},
		}
	} else if operatorConfigurationResource != nil {
		owner = operatorConfigurationResource
	} else {
		return nil
	}
	if err := controllerutil.SetOwnerReference(
		owner,
		object,
		scheme,
		controllerutil.WithBlockOwnerDeletion(true),
	); err != nil {
		logger.Error(err, "cannot set owner reference on object")
		return err
	}
	return nil
}

// SetOwnerReferenceWithOwnerClusterRole works like SetOwnerReference, except that a cluster-scoped object is owned by
// the given owner cluster role (see FindOwnerClusterRole) instead of the operator configuration resource, if an owner
// cluster role is given.
func SetOwnerReferenceWithOwnerClusterRole(
	operatorManagerDeployment *appsv1.Deployment,
	ownerClusterRole *rbacv1.ClusterRole,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	scheme *runtime.Scheme,
	object client.Object,
	logger logd.Logger,
) error {
	if ownerClusterRole != nil && object.GetNamespace() == "" {
		SetClusterRoleAsOnlyOwner(ownerClusterRole, object)
		return nil
	}
	return SetOwnerReference(operatorManagerDeployment, operatorConfigurationResource, scheme, object, logger)
}

// FindOwnerClusterRole returns the cluster role with the given name, or nil if the name is empty. The Helm chart passes
// the names of some of its cluster roles to the operator manager, so that they can own resources the operator creates:
// Kubernetes' garbage collection reliably deletes these resources as soon as Helm removes the cluster role, also when
// the operator manager is no longer running. Installations via OLM have no such cluster roles. A configured owner
// cluster role that does not exist or is being deleted is an error, the caller must then not create or update the
// resources it would own.
func FindOwnerClusterRole(
	ctx context.Context,
	k8sClient client.Client,
	name string,
	ownedResources string,
) (*rbacv1.ClusterRole, error) {
	if name == "" {
		return nil, nil
	}
	clusterRole := &rbacv1.ClusterRole{}
	if err := k8sClient.Get(ctx, client.ObjectKey{Name: name}, clusterRole); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("the cluster role %s, which owns %s, does not exist", name, ownedResources)
		}
		return nil, err
	}
	if clusterRole.DeletionTimestamp != nil {
		return nil, fmt.Errorf("the cluster role %s, which owns %s, is being deleted", name, ownedResources)
	}
	return clusterRole, nil
}

// SetClusterRoleAsOnlyOwner makes the given cluster role the only owner of the given object. blockOwnerDeletion is
// deliberately not set: the OwnerReferencesPermissionEnforcement admission plugin (active on OpenShift, for example)
// would require the permission to update the finalizers of cluster roles for it.
func SetClusterRoleAsOnlyOwner(ownerClusterRole *rbacv1.ClusterRole, object client.Object) {
	object.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: rbacv1.SchemeGroupVersion.String(),
		Kind:       "ClusterRole",
		Name:       ownerClusterRole.Name,
		UID:        ownerClusterRole.UID,
	}})
}

func RenderName(prefix string, parts ...string) string {
	return strings.Join(append([]string{prefix}, parts...), "-")
}
