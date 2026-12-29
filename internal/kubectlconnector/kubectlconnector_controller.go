// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package kubectlconnector

import (
	"context"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/dash0hq/dash0-operator/internal/kubectlconnector/kcresources"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

type KubectlConnectorReconciler struct {
	client.Client
	kubectlConnectorManager *KubectlConnectorManager
	operatorNamespace       string
	namePrefix              string
}

func NewKubectlConnectorReconciler(
	k8sClient client.Client,
	kubectlConnectorManager *KubectlConnectorManager,
	operatorNamespace string,
	namePrefix string,
) *KubectlConnectorReconciler {
	return &KubectlConnectorReconciler{
		Client:                  k8sClient,
		kubectlConnectorManager: kubectlConnectorManager,
		operatorNamespace:       operatorNamespace,
		namePrefix:              namePrefix,
	}
}

func (r *KubectlConnectorReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("kubectlconnectorcontroller").
		Watches(
			&corev1.ServiceAccount{},
			&handler.EnqueueRequestForObject{},
			r.withNamePredicate([]string{
				kcresources.ServiceAccountName(r.namePrefix),
				kcresources.LegacyServiceAccountName(r.namePrefix),
			}, true)).
		Watches(
			&rbacv1.ClusterRole{},
			&handler.EnqueueRequestForObject{},
			r.withNamePredicate([]string{
				kcresources.ClusterRoleName(r.namePrefix),
				kcresources.LegacyClusterRoleName(r.namePrefix),
			}, false)).
		Watches(
			&rbacv1.ClusterRoleBinding{},
			&handler.EnqueueRequestForObject{},
			r.withNamePredicate([]string{
				kcresources.ClusterRoleBindingName(r.namePrefix),
				kcresources.LegacyClusterRoleBindingName(r.namePrefix),
			}, false)).
		Watches(
			&appsv1.Deployment{},
			&handler.EnqueueRequestForObject{},
			builder.WithPredicates(
				r.createNameFilterPredicate([]string{
					kcresources.DeploymentName(r.namePrefix),
					// The legacy names are watched so that a resource that an operator version before the rename (re)creates
					// is deleted right away, and so that the deletion of the legacy deployment triggers the creation of the
					// new one.
					kcresources.LegacyDeploymentName(r.namePrefix),
				}, true), generationOrLabelChangePredicate)).
		Complete(r)
}

var generationOrLabelChangePredicate = predicate.Or(predicate.GenerationChangedPredicate{}, predicate.LabelChangedPredicate{})

func (r *KubectlConnectorReconciler) withNamePredicate(resourceNames []string, namespaced bool) builder.Predicates {
	return builder.WithPredicates(r.createNameFilterPredicate(resourceNames, namespaced))
}

func (r *KubectlConnectorReconciler) createNameFilterPredicate(resourceNames []string, namespaced bool) predicate.Funcs {
	resourceNamespace := ""
	if namespaced {
		resourceNamespace = r.operatorNamespace
	}
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return resourceMatches(e.Object, resourceNamespace, resourceNames)
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			return resourceMatches(e.ObjectOld, resourceNamespace, resourceNames) ||
				resourceMatches(e.ObjectNew, resourceNamespace, resourceNames)
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return resourceMatches(e.Object, resourceNamespace, resourceNames)
		},
		GenericFunc: func(e event.GenericEvent) bool {
			return resourceMatches(e.Object, resourceNamespace, resourceNames)
		},
	}
}

func resourceMatches(object client.Object, resourceNamespace string, resourceNames []string) bool {
	if object.GetNamespace() != resourceNamespace {
		return false
	}
	return slices.Contains(resourceNames, object.GetName())
}

func (r *KubectlConnectorReconciler) Reconcile(
	ctx context.Context,
	request reconcile.Request,
) (reconcile.Result, error) {
	logger := logd.FromContext(ctx)
	logger.Debug("reconciling kubectl connector resources triggered by watch event", "request", request)

	hasBeenReconciled, err := r.kubectlConnectorManager.ReconcileKubectlConnector(ctx, TriggeredByWatchEvent)
	if err != nil {
		logger.Error(err, "Failed to create/update kubectl connector resources.")
		return reconcile.Result{}, err
	}
	if hasBeenReconciled {
		logger.Debug("successfully reconciled kubectl connector resources", "request", request)
	}

	return reconcile.Result{}, nil
}
