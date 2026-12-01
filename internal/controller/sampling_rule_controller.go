// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	otelmetric "go.opentelemetry.io/otel/metric"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

type SamplingRuleReconciler struct {
	client.Client
	pseudoClusterUid       types.UID
	leaderElectionAware    util.LeaderElectionAware
	apiClientPool          *ApiClientPool
	defaultApiConfigs      selfmonitoringapiaccess.SynchronizedSlice[ApiConfig]
	namespacedApiConfigs   selfmonitoringapiaccess.SynchronizedMapSlice[ApiConfig]
	initialSyncMutex       sync.Mutex
	initialSyncInProgress  atomic.Bool
	initialSyncHasHappened atomic.Bool
	namespacedSyncMutex    selfmonitoringapiaccess.NamespaceMutex
}

var (
	samplingRuleReconcileRequestMetric otelmetric.Int64Counter
)

func NewSamplingRuleReconciler(
	k8sClient client.Client,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *SamplingRuleReconciler {
	return &SamplingRuleReconciler{
		Client:               k8sClient,
		pseudoClusterUid:     pseudoClusterUid,
		leaderElectionAware:  leaderElectionAware,
		apiClientPool:        apiClientPool,
		defaultApiConfigs:    *selfmonitoringapiaccess.NewSynchronizedSlice[ApiConfig](),
		namespacedApiConfigs: *selfmonitoringapiaccess.NewSynchronizedMapSlice[ApiConfig](),
		namespacedSyncMutex:  *selfmonitoringapiaccess.NewNamespaceMutex(),
	}
}

func (r *SamplingRuleReconciler) SetupWithManager(mgr manager.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&dash0v1alpha1.Dash0SamplingRule{}).
		WithEventFilter(generationLabelOrDash0AnnotationChangePredicate).
		Complete(r)
}

func (r *SamplingRuleReconciler) InitializeSelfMonitoringMetrics(
	meter otelmetric.Meter,
	metricNamePrefix string,
	logger logd.Logger,
) {
	reconcileRequestMetricName := fmt.Sprintf("%s%s", metricNamePrefix, "samplingrule.reconcile_requests")
	var err error
	if samplingRuleReconcileRequestMetric, err = meter.Int64Counter(
		reconcileRequestMetricName,
		otelmetric.WithUnit("1"),
		otelmetric.WithDescription("Counter for sampling rule reconcile requests"),
	); err != nil {
		logger.Error(err, fmt.Sprintf("Cannot initialize the metric %s.", reconcileRequestMetricName))
	}
}

func (r *SamplingRuleReconciler) KindDisplayName() string {
	return "sampling rule"
}

func (r *SamplingRuleReconciler) ShortName() string {
	return "sampling-rule"
}

func (r *SamplingRuleReconciler) Kind() string {
	return "Dash0SamplingRule"
}

func (r *SamplingRuleReconciler) GetDefaultApiConfigs() []ApiConfig {
	return r.defaultApiConfigs.Get()
}

func (r *SamplingRuleReconciler) GetNamespacedApiConfigs(namespace string) ([]ApiConfig, bool) {
	return r.namespacedApiConfigs.Get(namespace)
}

func (r *SamplingRuleReconciler) ControllerName() string {
	return "dash0_sampling_rule_controller"
}

func (r *SamplingRuleReconciler) K8sClient() client.Client {
	return r.Client
}

func (r *SamplingRuleReconciler) SetDefaultApiConfigs(
	ctx context.Context,
	apiConfigs []ApiConfig,
	logger logd.Logger,
) {
	r.defaultApiConfigs.Set(apiConfigs)
	r.maybeDoInitialSynchronizationOfAllResources(ctx, logger)
}

func (r *SamplingRuleReconciler) RemoveDefaultApiConfigs(_ context.Context, _ logd.Logger) {
	r.defaultApiConfigs.Clear()
}

func (r *SamplingRuleReconciler) SetNamespacedApiConfigs(
	ctx context.Context,
	namespace string,
	updatedApiConfigs []ApiConfig,
	logger logd.Logger,
) {
	if updatedApiConfigs != nil {
		previousApiConfigs, _ := r.namespacedApiConfigs.Get(namespace)

		r.namespacedApiConfigs.Set(namespace, updatedApiConfigs)

		if !slices.Equal(previousApiConfigs, updatedApiConfigs) {
			r.synchronizeNamespacedResources(ctx, namespace, logger)
		}
	}
}

func (r *SamplingRuleReconciler) RemoveNamespacedApiConfigs(
	ctx context.Context,
	namespace string,
	logger logd.Logger,
) {
	if _, exists := r.namespacedApiConfigs.Get(namespace); exists {
		r.namespacedApiConfigs.Delete(namespace)
		r.synchronizeNamespacedResources(ctx, namespace, logger)
	}
}

func (r *SamplingRuleReconciler) SetSynchronizationEnabled(
	_ context.Context,
	_ string,
	_ *dash0v1beta1.Dash0Monitoring,
	_ logd.Logger,
) {
	// no-op: sampling rules do not have a per-namespace sync toggle
}

func (r *SamplingRuleReconciler) RemoveSynchronizationEnabled(_ string) {
	// no-op: sampling rules do not have a per-namespace sync toggle
}

func (r *SamplingRuleReconciler) NotifyOperatorManagerJustBecameLeader(ctx context.Context, logger logd.Logger) {
	r.maybeDoInitialSynchronizationOfAllResources(ctx, logger)
}

func (r *SamplingRuleReconciler) maybeDoInitialSynchronizationOfAllResources(
	ctx context.Context,
	logger logd.Logger,
) {
	r.initialSyncMutex.Lock()
	defer r.initialSyncMutex.Unlock()

	if r.initialSyncHasHappened.Load() || r.initialSyncInProgress.Load() {
		return
	}

	if !r.leaderElectionAware.IsLeader() {
		logger.Info(
			"Waiting for this operator manager replica to become leader before running initial " +
				"synchronization of sampling rules.",
		)
		return
	}
	if len(filterValidApiConfigs(r.defaultApiConfigs.Get(), logger, "default operator configuration")) == 0 {
		logger.Info(
			"Waiting for the Dash0 API config before running initial synchronization of sampling rules. Either " +
				"no Dash0 API config has been provided via the operator configuration resource, or the operator " +
				"configuration resource has not been reconciled yet. If there is an operator configuration resource " +
				"with an API endpoint and a Dash0 auth token or a secret ref present in the cluster, it will be " +
				"reconciled in a few seconds and this message can be safely ignored.",
		)
		return
	}

	logger.Info("Running initial synchronization of sampling rules now.")
	r.initialSyncInProgress.Store(true)

	go func() {
		defer r.initialSyncInProgress.Store(false)

		allSamplingRuleResourcesInCluster := dash0v1alpha1.Dash0SamplingRuleList{}
		if err := r.List(
			ctx,
			&allSamplingRuleResourcesInCluster,
			&client.ListOptions{},
		); err != nil {
			logger.Error(err, "Failed to list all Dash0 sampling rule resources.")
			return
		}

		for _, samplingRuleResource := range allSamplingRuleResourcesInCluster.Items {
			pseudoReconcileRequest := ctrl.Request{
				NamespacedName: client.ObjectKey{
					Namespace: samplingRuleResource.Namespace,
					Name:      samplingRuleResource.Name,
				},
			}
			_, _ = r.Reconcile(ctx, pseudoReconcileRequest)
			time.Sleep(50 * time.Millisecond)
		}
		logger.Info("Initial synchronization of sampling rules has finished.")
		r.initialSyncHasHappened.Store(true)
	}()
}

func (r *SamplingRuleReconciler) synchronizeNamespacedResources(
	ctx context.Context,
	namespace string,
	logger logd.Logger,
) {
	if !r.leaderElectionAware.IsLeader() {
		logger.Info(
			"Waiting for this operator manager replica to become leader before running " +
				"synchronization of sampling rules.",
		)
		return
	}

	// namespacedSyncMutex is used so we don't trigger multiple syncs in parallel in a single namespace.
	// That happens for example when the export from a monitoring resource is removed, since that updates both the API
	// config and auth token at almost the same time, triggering two resyncs.
	r.namespacedSyncMutex.Lock(namespace)

	logger.Info(fmt.Sprintf("Running synchronization of sampling rules in namespace %s now.", namespace))

	go func() {
		defer r.namespacedSyncMutex.Unlock(namespace)

		allResources := dash0v1alpha1.Dash0SamplingRuleList{}
		if err := r.List(
			ctx,
			&allResources,
			&client.ListOptions{
				Namespace: namespace,
			},
		); err != nil {
			logger.Error(err, fmt.Sprintf("Failed to list Dash0 sampling rule resources in namespace %s.", namespace))
			return
		}

		for _, resource := range allResources.Items {
			pseudoReconcileRequest := ctrl.Request{
				NamespacedName: client.ObjectKey{
					Namespace: resource.Namespace,
					Name:      resource.Name,
				},
			}
			_, _ = r.Reconcile(ctx, pseudoReconcileRequest)
			// stagger API requests a bit
			time.Sleep(50 * time.Millisecond)
		}
		logger.Info(fmt.Sprintf("Synchronization of sampling rules in namespace %s has finished.", namespace))
	}()
}

func (r *SamplingRuleReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	if samplingRuleReconcileRequestMetric != nil {
		samplingRuleReconcileRequestMetric.Add(ctx, 1)
	}

	qualifiedName := req.NamespacedName.String() //nolint:staticcheck
	logger := logd.FromContext(ctx)
	logger.Info("processing reconcile request for a sampling rule resource", "name", qualifiedName)

	action := upsertAction
	samplingRuleResource := &dash0v1alpha1.Dash0SamplingRule{}
	if err := r.Get(ctx, req.NamespacedName, samplingRuleResource); err != nil {
		if apierrors.IsNotFound(err) {
			action = deleteAction
			logger.Info("reconciling the deletion of the sampling rule resource", "name", qualifiedName)
			samplingRuleResource = &dash0v1alpha1.Dash0SamplingRule{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: req.Namespace,
					Name:      req.Name,
				},
			}
		} else {
			logger.Error(
				err,
				fmt.Sprintf(
					"Failed to get the sampling rule \"%s\", requeuing reconcile request.",
					qualifiedName,
				),
			)
			return ctrl.Result{}, err
		}
	}

	unstructuredResource, err := structToMap(samplingRuleResource)
	if err != nil {
		msg := "cannot serialize the sampling rule resource"
		logger.Error(err, msg)
		if action != deleteAction {
			r.WriteSynchronizationResultToSynchronizedResource(
				ctx,
				samplingRuleResource,
				synchronizationResults{notSynchronizedReason: fmt.Sprintf("%s: %v", msg, err)},
				logger,
			)
		}
		return reconcile.Result{}, nil
	}

	synchronizeViaApiAndUpdateStatus(
		ctx,
		r,
		unstructuredResource,
		samplingRuleResource,
		action,
		logger,
	)

	return reconcile.Result{}, nil
}

func (r *SamplingRuleReconciler) MapResourceToApiCalls(
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	logger logd.Logger,
) *ResourceToRequestsResult {
	itemName := preconditionChecksResult.k8sName
	samplingRuleUrl, samplingRuleOrigin := r.renderSamplingRuleUrl(
		preconditionChecksResult,
		apiConfig.Endpoint,
		apiConfig.Dataset,
	)

	dataset := apiConfig.Dataset

	var apiClientCall *ApiClientCall
	switch action {
	case upsertAction:
		samplingDefinition, err := mapToSamplingDefinition(preconditionChecksResult.resource, itemName, dataset)
		if err != nil {
			logger.Error(err, "error converting sampling rule")
			return NewResourceToRequestsResultSingleItemConversionError(apiConfig, itemName, err.Error())
		}
		apiClientCall = &ApiClientCall{
			Method: http.MethodPut,
			Url:    samplingRuleUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				updatedSamplingRule, err := apiClient.UpdateSamplingRule(
					ctx,
					samplingRuleOrigin,
					samplingDefinition,
					&dataset,
				)
				if err != nil {
					return "", err
				}
				if updatedSamplingRule == nil {
					return "", errors.New("unexpected nil/empty response body")
				}
				return samplingDefinitionId(updatedSamplingRule), nil
			},
		}
	case deleteAction:
		apiClientCall = &ApiClientCall{
			Method: http.MethodDelete,
			Url:    samplingRuleUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return "", apiClient.DeleteSamplingRule(ctx, samplingRuleOrigin, &dataset)
			},
		}
	default:
		unknownActionErr := fmt.Errorf("unknown API action: %d", action)
		logger.Error(unknownActionErr, "unknown API action")
		return NewResourceToRequestsResultSingleItemError(apiConfig, itemName, unknownActionErr.Error())
	}

	return NewResourceToRequestsResultSingleItemApiClientCall(
		apiConfig,
		apiClientCall,
		itemName,
		samplingRuleOrigin,
	)
}

// mapToSamplingDefinition converts the sampling rule resource to the typed sampling definition of the Dash0 API client.
func mapToSamplingDefinition(
	samplingRule map[string]any,
	name string,
	dataset string,
) (*dash0apiclient.SamplingDefinition, error) {
	apiPayload, err := transformToSamplingApiPayload(samplingRule, name, dataset)
	if err != nil {
		return nil, err
	}
	serializedSamplingRule, err := json.Marshal(apiPayload)
	if err != nil {
		return nil, err
	}
	samplingDefinition := &dash0apiclient.SamplingDefinition{}
	if err = json.Unmarshal(serializedSamplingRule, samplingDefinition); err != nil {
		return nil, fmt.Errorf("unable to convert the sampling rule %s to the Dash0 API format: %w", name, err)
	}
	return samplingDefinition, nil
}

func samplingDefinitionId(samplingDefinition *dash0apiclient.SamplingDefinition) string {
	labels := samplingDefinition.Metadata.Labels
	if labels == nil || labels.Dash0Comid == nil {
		return ""
	}
	return *labels.Dash0Comid
}

// transformToSamplingApiPayload converts the K8s resource map into the SamplingDefinition format expected by the
// Dash0 API. The API expects kind "Dash0Sampling", simplified metadata, the probabilistic rate as a number rather
// than a string, and a spec for error conditions.
func transformToSamplingApiPayload(resource map[string]interface{}, name string, dataset string) (map[string]interface{}, error) {
	spec, ok := resource["spec"].(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("sampling rule %s has no spec", name)
	}

	specCopy, err := deepCopyMap(spec)
	if err != nil {
		return nil, fmt.Errorf("sampling rule %s: %w", name, err)
	}
	normalizeConditions(specCopy)

	apiPayload := map[string]interface{}{
		"kind": "Dash0Sampling",
		"metadata": map[string]interface{}{
			"name": name,
			"labels": map[string]interface{}{
				"dash0.com/dataset": dataset,
			},
		},
		"spec": specCopy,
	}
	return apiPayload, nil
}

func deepCopyMap(m map[string]interface{}) (map[string]interface{}, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("cannot marshal map for deep copy: %w", err)
	}
	var result map[string]interface{}
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("cannot unmarshal map for deep copy: %w", err)
	}
	return result, nil
}

// normalizeConditions recursively converts the conditions of a sampling rule spec to the format the Dash0 API
// expects, see normalizeCondition.
func normalizeConditions(spec map[string]interface{}) {
	conditions, ok := spec["conditions"]
	if !ok {
		return
	}
	condMap, ok := conditions.(map[string]interface{})
	if !ok {
		return
	}
	normalizeCondition(condMap)
}

// normalizeCondition converts the probabilistic rate from a string to a number, and adds an empty spec to error
// conditions, which the custom resource allows to omit but the Dash0 API requires.
func normalizeCondition(condition map[string]interface{}) {
	if condition["kind"] == "error" && condition["spec"] == nil {
		condition["spec"] = map[string]interface{}{}
	}
	condSpec, ok := condition["spec"].(map[string]interface{})
	if !ok {
		return
	}
	if rateStr, ok := condSpec["rate"].(string); ok {
		if rate, err := strconv.ParseFloat(rateStr, 64); err == nil {
			condSpec["rate"] = rate
		}
	}
	if subConditions, ok := condSpec["conditions"].([]interface{}); ok {
		for _, sub := range subConditions {
			if subMap, ok := sub.(map[string]interface{}); ok {
				normalizeCondition(subMap)
			}
		}
	}
}

func (r *SamplingRuleReconciler) renderSamplingRuleUrl(
	preconditionChecksResult *preconditionValidationResult,
	endpoint string,
	dataset string,
) (string, string) {
	samplingRuleOrigin := fmt.Sprintf(
		// we deliberately use _ as the separator, since that is an illegal character in Kubernetes names. This avoids
		// any potential naming collisions (e.g. namespace="abc" & name="def-ghi" vs. namespace="abc-def" & name="ghi").
		"dash0-operator_%s_%s_%s_%s",
		r.pseudoClusterUid,
		datasetInOrigin(dataset),
		preconditionChecksResult.k8sNamespace,
		preconditionChecksResult.k8sName,
	)
	return fmt.Sprintf(
		"%sapi/sampling-rules/%s?dataset=%s",
		endpoint,
		url.PathEscape(samplingRuleOrigin),
		url.QueryEscape(dataset),
	), samplingRuleOrigin
}

func (r *SamplingRuleReconciler) WriteSynchronizationResultToSynchronizedResource(
	ctx context.Context,
	synchronizedResource client.Object,
	syncResults synchronizationResults,
	logger logd.Logger,
) {
	samplingRule := synchronizedResource.(*dash0v1alpha1.Dash0SamplingRule)

	replaceSynchronizationResults := syncResults.writeCommonStatus(
		samplingRule.GetGeneration(),
		ownedResourceCommonStatus{
			synchronizationStatus:        &samplingRule.Status.SynchronizationStatus,
			synchronizedAt:               &samplingRule.Status.SynchronizedAt,
			observedGeneration:           &samplingRule.Status.ObservedGeneration,
			synchronizationSkippedReason: &samplingRule.Status.SynchronizationSkippedReason,
			validationIssues:             &samplingRule.Status.ValidationIssues,
		},
	)

	samplingRuleSyncResults := make([]dash0v1alpha1.Dash0SamplingRuleSynchronizationResultPerEndpointAndDataset, 0,
		len(syncResults.resultsPerApiConfig))
	for _, res := range syncResults.resultsPerApiConfig {
		synchronizationStatus := dash0common.Dash0ApiResourceSynchronizationStatusFailed
		// for sampling rules there can be only one sync error per endpoint/dataset
		synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(res.resourceToRequestsResult)
		if synchronizationError == "" {
			// no error: mark this endpoint/dataset as successful (this also clears errors from previous attempts)
			synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		syncResultPerEndpointAndDataset := dash0v1alpha1.Dash0SamplingRuleSynchronizationResultPerEndpointAndDataset{
			SynchronizationStatus: synchronizationStatus,
			Dash0ApiEndpoint:      res.apiConfig.Endpoint,
			Dash0Dataset:          res.apiConfig.Dataset,
			SynchronizationError:  synchronizationError,
			HttpStatusCode:        httpStatusCode,
		}
		if len(res.successfullySynchronized) > 0 {
			synchronized := res.successfullySynchronized[0]
			if synchronized.Labels.Id != "" {
				syncResultPerEndpointAndDataset.Dash0Id = synchronized.Labels.Id
			}
			if synchronized.Labels.Origin != "" {
				syncResultPerEndpointAndDataset.Dash0Origin = synchronized.Labels.Origin
			}
		}
		samplingRuleSyncResults = append(samplingRuleSyncResults, syncResultPerEndpointAndDataset)
	}
	if replaceSynchronizationResults || samplingRule.Status.SynchronizationResults == nil {
		samplingRule.Status.SynchronizationResults = samplingRuleSyncResults
	}

	if err := r.Status().Update(ctx, samplingRule); err != nil {
		logger.Error(err, "Failed to update Dash0 sampling rule status.")
	}
}

func (r *SamplingRuleReconciler) CreateReconcileRequestsForRetryableSyncErrors(
	ctx context.Context,
) ([]reconcile.Request, error) {
	allResources := &dash0v1alpha1.Dash0SamplingRuleList{}
	if err := r.List(ctx, allResources); err != nil {
		return nil, err
	}
	var requests []reconcile.Request
	for i := range allResources.Items {
		resource := &allResources.Items[i]
		for _, syncResult := range resource.Status.SynchronizationResults {
			if isRetryableSynchronizationError(syncResult.SynchronizationError, syncResult.HttpStatusCode) {
				requests = append(requests, reconcile.Request{
					NamespacedName: client.ObjectKey{Namespace: resource.Namespace, Name: resource.Name},
				})
				break
			}
		}
	}
	return requests, nil
}
