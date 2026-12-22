// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	otelmetric "go.opentelemetry.io/otel/metric"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/agent0connector"
	"github.com/dash0hq/dash0-operator/internal/collectors"
	"github.com/dash0hq/dash0-operator/internal/componentsettings"
	"github.com/dash0hq/dash0-operator/internal/resources"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/signalcontrol"
	"github.com/dash0hq/dash0-operator/internal/syntheticsworker"
	"github.com/dash0hq/dash0-operator/internal/targetallocator"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/exporters"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

type OperatorConfigurationReconciler struct {
	client.Client
	clientset                   *kubernetes.Clientset
	apiClients                  []ApiClient
	collectorManager            *collectors.CollectorManager
	targetAllocatorManager      *targetallocator.TargetAllocatorManager
	agent0ConnectorManager      *agent0connector.Agent0ConnectorManager
	syntheticsWorkerManager     *syntheticsworker.SyntheticsWorkerManager
	signalControlManager        *signalcontrol.SignalControlManager
	pseudoClusterUid            types.UID
	operatorDeploymentNamespace string
	operatorDeploymentUID       types.UID
	operatorDeploymentName      string
	OperatorManagerPodName      string
	// ComponentSettingsConflictReporter (optional) logs settings that are configured both via Helm and via
	// spec.components.
	ComponentSettingsConflictReporter *componentsettings.ConflictReporter
	oTelSdkStarter                    *selfmonitoringapiaccess.OTelSdkStarter
	DanglingEventsTimeouts            *util.DanglingEventsTimeouts
	images                            util.Images
	operatorNamespace                 string
	developmentMode                   bool
	// exportTlsReferences holds the secret and config map keys that the tls settings of the exports of the operator
	// configuration resource reference, as of the most recent reconciliation.
	exportTlsReferences atomic.Pointer[exporters.TlsReferences]
	// deprecatedFieldsReportedGenerations maps the name of an operator configuration resource to the generation for
	// which the use of deprecated fields has been logged, so that it is logged once per generation.
	deprecatedFieldsReportedGenerations sync.Map
}

const (
	updateStatusFailedMessageOperatorConfiguration = "Failed to update Dash0 operator configuration status " +
		"conditions, requeuing reconcile request."
)

var (
	operatorReconcileRequestMetric otelmetric.Int64Counter
)

func NewOperatorConfigurationReconciler(
	k8sClient client.Client,
	clientset *kubernetes.Clientset,
	apiClients []ApiClient,
	collectorManager *collectors.CollectorManager,
	targetAllocatorManager *targetallocator.TargetAllocatorManager,
	agent0ConnectorManager *agent0connector.Agent0ConnectorManager,
	syntheticsWorkerManager *syntheticsworker.SyntheticsWorkerManager,
	signalControlManager *signalcontrol.SignalControlManager,
	pseudoClusterUid types.UID,
	operatorDeploymentNamespace string,
	operatorDeploymentUID types.UID,
	operatorDeploymentName string,
	oTelSdkStarter *selfmonitoringapiaccess.OTelSdkStarter,
	images util.Images,
	operatorNamespace string,
	developmentMode bool,
) *OperatorConfigurationReconciler {
	return &OperatorConfigurationReconciler{
		Client:                      k8sClient,
		clientset:                   clientset,
		apiClients:                  apiClients,
		collectorManager:            collectorManager,
		targetAllocatorManager:      targetAllocatorManager,
		agent0ConnectorManager:      agent0ConnectorManager,
		syntheticsWorkerManager:     syntheticsWorkerManager,
		signalControlManager:        signalControlManager,
		pseudoClusterUid:            pseudoClusterUid,
		operatorDeploymentNamespace: operatorDeploymentNamespace,
		operatorDeploymentUID:       operatorDeploymentUID,
		operatorDeploymentName:      operatorDeploymentName,
		oTelSdkStarter:              oTelSdkStarter,
		images:                      images,
		operatorNamespace:           operatorNamespace,
		developmentMode:             developmentMode,
	}
}

func (r *OperatorConfigurationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.DanglingEventsTimeouts == nil {
		r.DanglingEventsTimeouts = defaultDanglingEventsTimeouts
	}

	// Changes of the certificates of an export reconcile the operator configuration resource: that reconcile updates the
	// collectors, which use the tls settings of all exports, and the self-monitoring of the operator manager and of every
	// other workload.
	return ctrl.NewControllerManagedBy(mgr).
		For(&dash0v1alpha1.Dash0OperatorConfiguration{}).
		Watches(
			&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(r.exportTlsReferenceRequests),
			builder.WithPredicates(r.exportTlsReferencePredicate())).
		Watches(
			&corev1.ConfigMap{},
			handler.EnqueueRequestsFromMapFunc(r.exportTlsReferenceRequests),
			builder.WithPredicates(r.exportTlsReferencePredicate())).
		Watches(
			&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(r.dash0ApiAuthSecretRequests),
			builder.WithPredicates(authSecretPredicate(r.operatorNamespace))).
		WithEventFilter(operatorConfigurationPredicate{}).
		Complete(r)
}

// exportTlsReferencePredicate matches events for the secrets and config maps that the tls settings of the exports of the
// operator configuration resource or the monitoring resources reference. Updates only match if they change the value of
// a referenced key. The references are looked up for every event, since they change with the exports.
func (r *OperatorConfigurationReconciler) exportTlsReferencePredicate() predicate.Funcs {
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return len(r.exportTlsReferencedKeys(e.Object)) > 0
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			for _, key := range r.exportTlsReferencedKeys(e.ObjectNew) {
				if !bytes.Equal(valueOf(e.ObjectOld, key), valueOf(e.ObjectNew, key)) {
					return true
				}
			}
			return false
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return len(r.exportTlsReferencedKeys(e.Object)) > 0
		},
		GenericFunc: func(e event.GenericEvent) bool {
			return len(r.exportTlsReferencedKeys(e.Object)) > 0
		},
	}
}

func (r *OperatorConfigurationReconciler) exportTlsReferencedKeys(object client.Object) []string {
	if object.GetNamespace() != r.operatorNamespace {
		return nil
	}
	_, isSecret := object.(*corev1.Secret)
	keys := r.exportTlsReferences.Load().ReferencedKeys(object.GetName(), isSecret)
	if r.collectorManager == nil {
		return keys
	}
	return slices.Concat(keys, r.collectorManager.ExportTlsReferencedKeys(object.GetName(), isSecret))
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

func (r *OperatorConfigurationReconciler) exportTlsReferenceRequests(
	ctx context.Context,
	object client.Object,
) []reconcile.Request {
	logger := logd.FromContext(ctx)
	operatorConfigurationResource, err := resources.FindUniqueOrMostRecentResourceInScope(
		ctx, r.Client, "", &dash0v1alpha1.Dash0OperatorConfiguration{}, logger)
	if err != nil || operatorConfigurationResource == nil {
		return nil
	}
	logger.Info(
		"a secret or config map that the tls settings of an export reference has changed, reconciling the operator "+
			"configuration resource",
		"namespace", object.GetNamespace(),
		"name", object.GetName(),
	)
	return []reconcile.Request{{NamespacedName: client.ObjectKeyFromObject(operatorConfigurationResource.Get())}}
}

// dash0ApiAuthSecretRequests returns a request for the operator configuration resource if one of its Dash0 API
// connections reads its auth token from the given secret.
func (r *OperatorConfigurationReconciler) dash0ApiAuthSecretRequests(
	ctx context.Context,
	secret client.Object,
) []reconcile.Request {
	logger := logd.FromContext(ctx)
	resource, err := resources.FindUniqueOrMostRecentResourceInScope(
		ctx, r.Client, "", &dash0v1alpha1.Dash0OperatorConfiguration{}, logger)
	if err != nil || resource == nil {
		return nil
	}
	operatorConfigurationResource := resource.(*dash0v1alpha1.Dash0OperatorConfiguration)
	if !usesAuthSecret(operatorConfigurationResource.EffectiveDash0ApiConfigurations(), secret.GetName()) {
		return nil
	}
	logger.Info(
		"a secret with an auth token for the Dash0 API has changed, reconciling the operator configuration resource",
		"namespace", secret.GetNamespace(),
		"name", secret.GetName(),
	)
	return []reconcile.Request{{NamespacedName: client.ObjectKeyFromObject(operatorConfigurationResource)}}
}

// reportDeprecatedFields logs a warning when the resource uses deprecated fields, once per generation of the resource.
func (r *OperatorConfigurationReconciler) reportDeprecatedFields(
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	logger logd.Logger,
) {
	deprecatedFields := operatorConfigurationResource.Spec.DeprecatedKubectlConnectorFields()
	name := operatorConfigurationResource.Name
	if len(deprecatedFields) == 0 {
		r.deprecatedFieldsReportedGenerations.Delete(name)
		return
	}
	generation := operatorConfigurationResource.Generation
	if reported, ok := r.deprecatedFieldsReportedGenerations.Load(name); ok && reported == generation {
		return
	}
	r.deprecatedFieldsReportedGenerations.Store(name, generation)
	messages := make([]string, 0, len(deprecatedFields))
	for _, deprecatedField := range deprecatedFields {
		messages = append(messages, dash0v1alpha1.DeprecatedKubectlConnectorFieldMessage(deprecatedField))
	}
	logger.Warn(strings.Join(messages, " "), "name", name, "generation", generation)
}

func (r *OperatorConfigurationReconciler) InitializeSelfMonitoringMetrics(
	meter otelmetric.Meter,
	metricNamePrefix string,
	logger logd.Logger,
) {
	reconcileRequestMetricName := fmt.Sprintf("%s%s", metricNamePrefix, "operatorconfiguration.reconcile_requests")
	var err error
	if operatorReconcileRequestMetric, err = meter.Int64Counter(
		reconcileRequestMetricName,
		otelmetric.WithUnit("1"),
		otelmetric.WithDescription("Counter for operator configuration resource reconcile requests"),
	); err != nil {
		logger.Error(err, fmt.Sprintf("Cannot initialize the metric %s.", reconcileRequestMetricName))
	}
}

// Reconcile is part of the main kubernetes reconciliation loop which aims to move the current state of the cluster
// closer to the desired state. Needs to be idempotent.
func (r *OperatorConfigurationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if operatorReconcileRequestMetric != nil {
		operatorReconcileRequestMetric.Add(ctx, 1)
	}

	logger := logd.FromContext(ctx)
	logger.Info("processing reconcile request for an operator configuration resource")

	resourceDeleted := false
	checkResourceResult, err := resources.VerifyThatResourceExists(
		ctx,
		r.Client,
		req,
		&dash0v1alpha1.Dash0OperatorConfiguration{},
		logger,
	)
	if err != nil {
		logger.Error(err, "operator configuration resource existence check failed")
		return ctrl.Result{}, err
	} else if checkResourceResult.ResourceDoesNotExist {
		resourceDeleted = true
	} else if checkResourceResult.StopReconcile {
		logger.Info("stopping operator configuration resource reconcile request after resource existence check")
		return ctrl.Result{}, nil
	}

	if resourceDeleted {
		logger.Info("Reconciling the deletion of the operator configuration resource", "name", req.Name)
		r.exportTlsReferences.Store(nil)
		r.deprecatedFieldsReportedGenerations.Delete(req.Name)
		r.removeAllOperatorConfigurationSettings(ctx, logger)
		r.ComponentSettingsConflictReporter.Report(ctx, logger)
		if err = r.reconcileOpenTelemetryCollector(ctx, logger); err != nil {
			return ctrl.Result{}, err
		}
		if err = r.reconcileOpenTelemetryTargetAllocator(ctx, logger); err != nil {
			return ctrl.Result{}, err
		}
		if err = r.reconcileAgent0Connector(ctx, logger); err != nil {
			return ctrl.Result{}, err
		}
		if err = r.reconcileSyntheticsWorker(ctx, logger); err != nil {
			return ctrl.Result{}, err
		}
		if err = r.reconcileSignalControl(ctx, logger); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	operatorConfigurationResource := checkResourceResult.Resource.(*dash0v1alpha1.Dash0OperatorConfiguration)
	logger.Debug("operator configuration resource found, proceeding with reconciliation", "name", operatorConfigurationResource.Name)
	defer func() {
		operatorConfigurationResource.LogResourceAsEvent(logger)
	}()

	stopReconcile, err :=
		resources.VerifyThatResourceIsUniqueInScope(
			ctx,
			r.Client,
			req,
			operatorConfigurationResource,
			updateStatusFailedMessageOperatorConfiguration,
			logger,
		)
	if err != nil {
		logger.Error(err, "error in operator configuration resource uniqueness check")
		return ctrl.Result{}, err
	} else if stopReconcile {
		logger.Info("stopping operator configuration resource reconcile after uniqueness check")
		return ctrl.Result{}, nil
	}
	r.exportTlsReferences.Store(exporters.NewTlsReferences(operatorConfigurationResource.EffectiveExports()))
	r.reportDeprecatedFields(operatorConfigurationResource, logger)

	if _, err = resources.InitStatusConditions(
		ctx,
		r.Client,
		operatorConfigurationResource,
		operatorConfigurationResource.Status.Conditions,
		logger,
	); err != nil {
		logger.Error(err, "error when initializing operator configuration resource status conditions")
		return ctrl.Result{}, err
	}

	selfMonitoringConfiguration, err :=
		selfmonitoringapiaccess.ConvertOperatorConfigurationResourceToSelfMonitoringConfiguration(
			ctx,
			r.Client,
			r.operatorNamespace,
			operatorConfigurationResource,
			logger,
		)
	if err != nil {
		logger.Error(
			err,
			"cannot generate self-monitoring configuration from operator configuration resource",
		)
		r.oTelSdkStarter.RemoveOTelSdkParameters(ctx, logger)
		return ctrl.Result{}, err
	}

	logger.Info("applying self-monitoring configuration", "configuration", selfMonitoringConfiguration.RedactedForLogging())
	r.applyOperatorManagerSelfMonitoringSettings(
		ctx,
		selfMonitoringConfiguration,
		operatorConfigurationResource.Spec.ClusterName,
		logger,
	)

	r.applyApiAccessSettings(ctx, operatorConfigurationResource, logger)

	r.ComponentSettingsConflictReporter.Report(ctx, logger)

	if err = r.reconcileOpenTelemetryCollector(ctx, logger); err != nil {
		return ctrl.Result{}, err
	}

	if err = r.reconcileOpenTelemetryTargetAllocator(ctx, logger); err != nil {
		return ctrl.Result{}, err
	}

	if err = r.reconcileAgent0Connector(ctx, logger); err != nil {
		return ctrl.Result{}, err
	}

	if err = r.reconcileSyntheticsWorker(ctx, logger); err != nil {
		return ctrl.Result{}, err
	}

	if err = r.reconcileSignalControl(ctx, logger); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.Get(
		ctx,
		types.NamespacedName{
			Namespace: "",
			Name:      operatorConfigurationResource.Name,
		},
		operatorConfigurationResource); err != nil {
		logger.Error(err, "failed to reload the operator configuration to update its status")
		return ctrl.Result{}, err
	}
	operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
	if err = r.Status().Update(ctx, operatorConfigurationResource); err != nil {
		logger.Error(err, updateStatusFailedMessageOperatorConfiguration)
		return ctrl.Result{}, fmt.Errorf("cannot mark the Dash0 operator configuration resource as available: %w", err)
	}

	logger.Debug("reconciliations triggered by operator configuration were successful")
	return ctrl.Result{}, nil
}

func (r *OperatorConfigurationReconciler) applyOperatorManagerSelfMonitoringSettings(
	ctx context.Context,
	selfMonitoringAndApiAccessConfiguration selfmonitoringapiaccess.SelfMonitoringConfiguration,
	clusterName string,
	logger logd.Logger,
) {
	if selfMonitoringAndApiAccessConfiguration.SelfMonitoringEnabled {
		r.oTelSdkStarter.SetOTelSdkParameters(
			ctx,
			selfMonitoringAndApiAccessConfiguration.Export,
			selfMonitoringAndApiAccessConfiguration.Token,
			selfMonitoringAndApiAccessConfiguration.ResolvedSecretHeaderValues,
			selfMonitoringAndApiAccessConfiguration.ResolvedTls,
			r.pseudoClusterUid,
			clusterName,
			r.operatorDeploymentNamespace,
			r.operatorDeploymentUID,
			r.operatorDeploymentName,
			r.images.GetOperatorVersion(),
			r.developmentMode,
			logger,
		)
	} else {
		r.oTelSdkStarter.RemoveOTelSdkParameters(
			ctx,
			logger,
		)
	}
}

func (r *OperatorConfigurationReconciler) applyApiAccessSettings(
	ctx context.Context,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	logger logd.Logger,
) {
	if !operatorConfigurationResource.HasDash0ApiAccessConfigured() {
		logger.Warn(
			"The Dash0 API settings (spec.dash0Api) required for managing dashboards, check rules, synthetic " +
				"checks and views via the operator are missing or have been removed, the operator will not update " +
				"these resources in Dash0.",
		)
		for _, apiClient := range r.apiClients {
			apiClient.RemoveDefaultApiConfigs(ctx, logger)
		}
		return
	}

	var apiConfigs []ApiConfig
	for idx, dash0ApiConfiguration := range operatorConfigurationResource.EffectiveDash0ApiConfigurations() {
		token, err := selfmonitoringapiaccess.GetAuthToken(
			ctx,
			r.Client,
			r.operatorNamespace,
			dash0ApiConfiguration.Authorization,
			logger,
		)
		if err != nil || token == nil || *token == "" {
			logger.Error(
				err,
				fmt.Sprintf(
					"The operator could not get the auth token for Dash0 API connection #%d (endpoint: %s) or the "+
						"token was empty. This connection will be skipped, but other connections will continue to be "+
						"processed.",
					idx+1,
					dash0ApiConfiguration.Endpoint,
				),
			)
			continue
		}
		apiConfigs = append(
			apiConfigs, ApiConfig{
				Endpoint: dash0ApiConfiguration.Endpoint,
				Dataset:  dash0ApiConfiguration.Dataset,
				Token:    *token,
			},
		)
	}

	if len(apiConfigs) == 0 {
		logger.Warn(
			"None of the configured Dash0 API connections have valid settings. " +
				"The operator will not update dashboards, check rules, synthetic checks or views in Dash0.",
		)
		for _, apiClient := range r.apiClients {
			apiClient.RemoveDefaultApiConfigs(ctx, logger)
		}
		return
	}

	for _, apiClient := range r.apiClients {
		apiClient.SetDefaultApiConfigs(ctx, apiConfigs, logger)
	}
}

func (r *OperatorConfigurationReconciler) removeAllOperatorConfigurationSettings(
	ctx context.Context,
	logger logd.Logger,
) {
	for _, apiClient := range r.apiClients {
		apiClient.RemoveDefaultApiConfigs(ctx, logger)
	}
	r.oTelSdkStarter.RemoveOTelSdkParameters(
		ctx,
		logger,
	)
}

func (r *OperatorConfigurationReconciler) reconcileOpenTelemetryCollector(
	ctx context.Context,
	logger logd.Logger,
) error {
	if r.collectorManager == nil {
		// If telemetry collection is disabled via Helm, the collector manager is not initialized.
		logger.Debug("collector manager is not initialized, possibly due to telemetry collection being disabled, " +
			"skipping OpenTelemetry collector reconciliation")
		return nil
	}
	if _, err := r.collectorManager.ReconcileOpenTelemetryCollector(
		ctx,
	); err != nil {
		logger.Error(err, "Failed to reconcile the OpenTelemetry collector, requeuing reconcile request.")
		return err
	}
	return nil
}

func (r *OperatorConfigurationReconciler) reconcileOpenTelemetryTargetAllocator(
	ctx context.Context,
	logger logd.Logger,
) error {
	if r.targetAllocatorManager == nil {
		// If telemetry collection is disabled via Helm, the target allocator manager is not initialized.
		logger.Debug("target allocator manager is not initialized, possibly due to telemetry collection being disabled, " +
			"skipping OpenTelemetry target allocator reconciliation")
		return nil
	}
	logger.Info("Reconciling OpenTelemetry target allocator.")
	if _, err := r.targetAllocatorManager.ReconcileTargetAllocator(
		ctx,
		targetallocator.TriggeredByDash0ResourceReconcile,
	); err != nil {
		logger.Error(err, "Failed to reconcile the OpenTelemetry target-allocator, requeuing reconcile request.")
		return err
	}
	return nil
}

func (r *OperatorConfigurationReconciler) reconcileAgent0Connector(
	ctx context.Context,
	logger logd.Logger,
) error {
	if r.agent0ConnectorManager == nil {
		logger.Debug("agent0-connector manager is not initialized, skipping agent0-connector reconciliation")
		return nil
	}
	if _, err := r.agent0ConnectorManager.ReconcileAgent0Connector(
		ctx,
		agent0connector.TriggeredByDash0OperatorConfigurationResourceReconcile,
	); err != nil {
		logger.Error(err, "Failed to reconcile the agent0-connector resources, requeuing reconcile request.")
		return err
	}
	return nil
}

func (r *OperatorConfigurationReconciler) reconcileSyntheticsWorker(
	ctx context.Context,
	logger logd.Logger,
) error {
	if r.syntheticsWorkerManager == nil {
		logger.Debug("synthetics-worker manager is not initialized, skipping synthetics-worker reconciliation")
		return nil
	}
	if _, err := r.syntheticsWorkerManager.ReconcileSyntheticsWorker(
		ctx,
		syntheticsworker.TriggeredByDash0OperatorConfigurationResourceReconcile,
	); err != nil {
		logger.Error(err, "Failed to reconcile the synthetics-worker resources, requeuing reconcile request.")
		return err
	}
	return nil
}

func (r *OperatorConfigurationReconciler) reconcileSignalControl(
	ctx context.Context,
	logger logd.Logger,
) error {
	if r.signalControlManager == nil {
		// Signal Control feature is disabled via Helm, skip.
		return nil
	}
	if _, err := r.signalControlManager.Reconcile(ctx); err != nil {
		logger.Error(err, "Failed to reconcile Signal Control, requeuing reconcile request.")
		return err
	}
	return nil
}

// An event filter that ignores changes in the status subresource but reacts on changes to spec, labels and
// annotations. This is necessary because we update the status subresource when reconciling the resource, and without
// the filter this would cause another no-op reconcile request.
//
// We also allow the transition of the Available condition to True to trigger a reconcile. This is needed because
// reconcileOpenTelemetryCollector uses amendDeploymentAndDaemonSetWithSelfReferenceUIDs, which can only set the
// DaemonSet/Deployment UID env var on the second reconcile (after the resource has been created). Without this, the
// UID-setting reconcile would be deferred until an unrelated spec change triggers a reconcile.
type operatorConfigurationPredicate struct {
	predicate.Funcs
}

func (p operatorConfigurationPredicate) Update(e event.UpdateEvent) bool {
	if e.ObjectOld == nil || e.ObjectNew == nil {
		return true
	}

	oldObj, okOld := e.ObjectOld.(*dash0v1alpha1.Dash0OperatorConfiguration)
	newObj, okNew := e.ObjectNew.(*dash0v1alpha1.Dash0OperatorConfiguration)

	if !okOld || !okNew {
		return true
	}

	if oldObj.DeletionTimestamp == nil && newObj.DeletionTimestamp != nil {
		return true
	}

	specChanged := !reflect.DeepEqual(oldObj.Spec, newObj.Spec)
	labelsChanged := !reflect.DeepEqual(oldObj.Labels, newObj.Labels)
	annotationsChanged := !reflect.DeepEqual(oldObj.Annotations, newObj.Annotations)
	availableBecameTrue := util.AvailableConditionBecameTrue(oldObj.Status.Conditions, newObj.Status.Conditions)

	return specChanged || labelsChanged || annotationsChanged || availableBecameTrue
}
