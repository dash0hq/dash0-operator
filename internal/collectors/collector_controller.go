// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package collectors

import (
	"bytes"
	"context"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/dash0hq/dash0-operator/internal/collectors/otelcolresources"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

type CollectorReconciler struct {
	client.Client
	collectorManager  *CollectorManager
	operatorNamespace string
	namePrefix        string
}

func NewCollectorReconciler(
	k8sClient client.Client,
	collectorManager *CollectorManager,
	operatorNamespace string,
	namePrefix string,
) *CollectorReconciler {
	return &CollectorReconciler{
		Client:            k8sClient,
		collectorManager:  collectorManager,
		operatorNamespace: operatorNamespace,
		namePrefix:        namePrefix,
	}
}

func (r *CollectorReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("collectorcontroller").
		Watches(
			&corev1.ConfigMap{},
			&handler.EnqueueRequestForObject{},
			r.withNamePredicate([]string{
				otelcolresources.DaemonSetCollectorConfigConfigMapName(r.namePrefix),
				otelcolresources.DeploymentCollectorConfigConfigMapName(r.namePrefix),
				otelcolresources.SignalControlCollectorConfigConfigMapName(r.namePrefix),
				// Note: We are deliberately not watching the file_log receiver offsets ConfigMap, since it is updated
				// frequently by the filelog offset sync container and does not require reconciliation.
			}, true)).
		Watches(
			&rbacv1.ClusterRole{},
			&handler.EnqueueRequestForObject{},
			r.withNamePredicate([]string{
				otelcolresources.DaemonSetClusterRoleName(r.namePrefix),
				otelcolresources.DeploymentClusterRoleName(r.namePrefix),
			}, false)).
		Watches(
			&rbacv1.ClusterRoleBinding{},
			&handler.EnqueueRequestForObject{},
			r.withNamePredicate([]string{
				otelcolresources.DeploymentClusterRoleBindingName(r.namePrefix),
				otelcolresources.DaemonSetClusterRoleBindingName(r.namePrefix),
			}, false)).
		Watches(
			&corev1.Service{},
			&handler.EnqueueRequestForObject{},
			r.withNamePredicate([]string{
				otelcolresources.ServiceName(r.namePrefix),
				otelcolresources.SignalControlCollectorServiceName(r.namePrefix),
			}, true)).
		Watches(
			&appsv1.DaemonSet{},
			&handler.EnqueueRequestForObject{},
			builder.WithPredicates(
				r.createNameFilterPredicate([]string{
					otelcolresources.DaemonSetName(r.namePrefix),
				}, true), generationOrLabelChangePredicate)).
		Watches(
			&appsv1.Deployment{},
			&handler.EnqueueRequestForObject{},
			builder.WithPredicates(
				r.createNameFilterPredicate([]string{
					otelcolresources.DeploymentName(r.namePrefix),
					otelcolresources.SignalControlCollectorDeploymentName(r.namePrefix),
				}, true), generationOrLabelChangePredicate)).
		Watches(
			&policyv1.PodDisruptionBudget{},
			&handler.EnqueueRequestForObject{},
			r.withNamePredicate([]string{
				otelcolresources.DeploymentCollectorPodDisruptionBudgetName(r.namePrefix),
				otelcolresources.SignalControlCollectorPodDisruptionBudgetName(r.namePrefix),
			}, true)).
		Watches(
			&corev1.Secret{},
			&handler.EnqueueRequestForObject{},
			builder.WithPredicates(r.targetAllocatorMtlsClientCertSecretPredicate())).
		Watches(
			&corev1.Secret{},
			&handler.EnqueueRequestForObject{},
			builder.WithPredicates(r.exportTlsReferencePredicate())).
		Watches(
			&corev1.ConfigMap{},
			&handler.EnqueueRequestForObject{},
			builder.WithPredicates(r.exportTlsReferencePredicate())).
		Complete(r)
}

// targetAllocatorMtlsClientCertSecretPredicate matches events for the target-allocator mTLS client cert secret. Updates
// only match if they change the CA certificate, since the collector reloads the client certificate and key by itself.
// The secret name is looked up for every event, since it can be changed via the operator configuration resource at
// runtime.
func (r *CollectorReconciler) targetAllocatorMtlsClientCertSecretPredicate() predicate.Funcs {
	isClientCertSecret := func(object client.Object) bool {
		secretName := r.collectorManager.TargetAllocatorMtlsClientCertSecretName()
		return secretName != "" && resourceMatches(object, r.operatorNamespace, []string{secretName})
	}
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return isClientCertSecret(e.Object)
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			return isClientCertSecret(e.ObjectNew) && !bytes.Equal(caCertOf(e.ObjectOld), caCertOf(e.ObjectNew))
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return isClientCertSecret(e.Object)
		},
		GenericFunc: func(e event.GenericEvent) bool {
			return isClientCertSecret(e.Object)
		},
	}
}

func caCertOf(object client.Object) []byte {
	if secret, ok := object.(*corev1.Secret); ok {
		return secret.Data[otelcolresources.TargetAllocatorMtlsCaCertKey]
	}
	return nil
}

// exportTlsReferencePredicate matches events for the secrets and config maps that the tls settings of the exports
// reference. Updates only match if they change the value of a referenced key. The references are looked up for every
// event, since they change with the exports of the operator configuration and monitoring resources.
func (r *CollectorReconciler) exportTlsReferencePredicate() predicate.Funcs {
	referencedKeys := func(object client.Object) []string {
		if object.GetNamespace() != r.operatorNamespace {
			return nil
		}
		_, isSecret := object.(*corev1.Secret)
		return r.collectorManager.ExportTlsReferencedKeys(object.GetName(), isSecret)
	}
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return len(referencedKeys(e.Object)) > 0
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			for _, key := range referencedKeys(e.ObjectNew) {
				if !bytes.Equal(valueOf(e.ObjectOld, key), valueOf(e.ObjectNew, key)) {
					return true
				}
			}
			return false
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return len(referencedKeys(e.Object)) > 0
		},
		GenericFunc: func(e event.GenericEvent) bool {
			return len(referencedKeys(e.Object)) > 0
		},
	}
}

func valueOf(object client.Object, key string) []byte {
	switch o := object.(type) {
	case *corev1.Secret:
		return o.Data[key]
	case *corev1.ConfigMap:
		if value, ok := o.Data[key]; ok {
			return []byte(value)
		}
		return o.BinaryData[key]
	}
	return nil
}

var generationOrLabelChangePredicate = predicate.Or(predicate.GenerationChangedPredicate{}, predicate.LabelChangedPredicate{})

func (r *CollectorReconciler) withNamePredicate(resourceNames []string, namespaced bool) builder.Predicates {
	return builder.WithPredicates(r.createNameFilterPredicate(resourceNames, namespaced))
}

func (r *CollectorReconciler) createNameFilterPredicate(resourceNames []string, namespaced bool) predicate.Funcs {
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

func (r *CollectorReconciler) Reconcile(
	ctx context.Context,
	request reconcile.Request,
) (reconcile.Result, error) {
	logger := logd.FromContext(ctx)
	logger.Info("reconciling collector resources", "request", request)

	hasBeenReconciled, err := r.collectorManager.ReconcileOpenTelemetryCollector(
		ctx,
	)
	if err != nil {
		logger.ErrorTelemetryCollectionIssue(err, "Failed to create/update collector resources.")
		return reconcile.Result{}, err
	}
	if hasBeenReconciled {
		logger.Info(
			"successfully reconciled collector resources",
			"request",
			request,
		)
	}

	return reconcile.Result{}, nil
}
