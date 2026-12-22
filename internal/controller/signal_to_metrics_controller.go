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

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

type SignalToMetricsReconciler struct {
	client.Client
	apiSyncController[*dash0v1alpha1.Dash0SignalToMetrics]
	pseudoClusterUid types.UID
	apiClientPool    *ApiClientPool
}

func NewSignalToMetricsReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *SignalToMetricsReconciler {
	r := &SignalToMetricsReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(
		r,
		k8sClient,
		apiReader,
		leaderElectionAware,
		apiSyncControllerConfig[*dash0v1alpha1.Dash0SignalToMetrics]{
			newObject: func() *dash0v1alpha1.Dash0SignalToMetrics { return &dash0v1alpha1.Dash0SignalToMetrics{} },
			newList:   func() client.ObjectList { return &dash0v1alpha1.Dash0SignalToMetricsList{} },
		},
	)
	return r
}

func (r *SignalToMetricsReconciler) KindDisplayName() string {
	return "signal to metrics rule"
}

func (r *SignalToMetricsReconciler) ShortName() string {
	return "signal-to-metrics"
}

func (r *SignalToMetricsReconciler) Kind() string {
	return "Dash0SignalToMetrics"
}

func (r *SignalToMetricsReconciler) ControllerName() string {
	return "dash0_signal_to_metrics_controller"
}

func (r *SignalToMetricsReconciler) MapResourceToApiCalls(
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	logger logd.Logger,
) *ResourceToRequestsResult {
	itemName := preconditionChecksResult.k8sName
	signalToMetricsUrl, signalToMetricsOrigin := r.renderSignalToMetricsUrl(
		preconditionChecksResult,
		apiConfig.Endpoint,
		apiConfig.Dataset,
	)

	dataset := apiConfig.Dataset

	var apiClientCall *ApiClientCall
	switch action {
	case upsertAction:
		signalToMetricsDefinition, err := mapToSignalToMetricsDefinition(preconditionChecksResult.resource)
		if err != nil {
			logger.Error(err, "error converting signal-to-metrics rule")
			return NewResourceToRequestsResultSingleItemConversionError(apiConfig, itemName, err.Error())
		}
		apiClientCall = &ApiClientCall{
			Method: http.MethodPut,
			Url:    signalToMetricsUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				updatedSignalToMetrics, err := putUnlessUpToDate(
					apiObjectAccess[dash0apiclient.SignalToMetricsDefinition]{
						get: func() (*dash0apiclient.SignalToMetricsDefinition, error) {
							return apiClient.GetSignalToMetrics(ctx, signalToMetricsOrigin, &dataset)
						},
						isUpToDate: func(existing *dash0apiclient.SignalToMetricsDefinition) (bool, error) {
							return isSignalToMetricsUpToDate(existing, signalToMetricsDefinition)
						},
						put: func() (*dash0apiclient.SignalToMetricsDefinition, error) {
							return apiClient.UpdateSignalToMetrics(
								ctx,
								signalToMetricsOrigin,
								signalToMetricsDefinition,
								&dataset,
							)
						},
					},
					fmt.Sprintf("%s \"%s\"", r.ShortName(), itemName),
					logger,
				)
				if err != nil {
					return "", err
				}
				if updatedSignalToMetrics == nil {
					return "", errors.New("unexpected nil/empty response body")
				}
				return dash0apiclient.GetSignalToMetricsID(updatedSignalToMetrics), nil
			},
		}
	case deleteAction:
		apiClientCall = &ApiClientCall{
			Method: http.MethodDelete,
			Url:    signalToMetricsUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return "", apiClient.DeleteSignalToMetrics(ctx, signalToMetricsOrigin, &dataset)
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
		signalToMetricsOrigin,
	)
}

// mapToSignalToMetricsDefinition converts the signal-to-metrics resource to the typed signal-to-metrics definition of
// the Dash0 API client. Fields that the Dash0 API does not define for signal-to-metrics rules (for example apiVersion,
// metadata.namespace, status, Kubernetes labels and annotations other than the dash0.com/ annotations of the API) are
// dropped.
func mapToSignalToMetricsDefinition(resource map[string]any) (*dash0apiclient.SignalToMetricsDefinition, error) {
	serializedResource, err := json.Marshal(resource)
	if err != nil {
		return nil, err
	}
	signalToMetricsDefinition := &dash0apiclient.SignalToMetricsDefinition{}
	if err = json.Unmarshal(serializedResource, signalToMetricsDefinition); err != nil {
		return nil, fmt.Errorf("unable to convert the signal-to-metrics rule to the Dash0 API format: %w", err)
	}
	return signalToMetricsDefinition, nil
}

func (r *SignalToMetricsReconciler) renderSignalToMetricsUrl(
	preconditionChecksResult *preconditionValidationResult,
	endpoint string,
	dataset string,
) (string, string) {
	signalToMetricsOrigin := fmt.Sprintf(
		// we deliberately use _ as the separator, since that is an illegal character in Kubernetes names. This avoids
		// any potential naming collisions (e.g. namespace="abc" & name="def-ghi" vs. namespace="abc-def" & name="ghi").
		"dash0-operator_%s_%s_%s_%s",
		r.pseudoClusterUid,
		datasetInOrigin(dataset),
		preconditionChecksResult.k8sNamespace,
		preconditionChecksResult.k8sName,
	)
	return fmt.Sprintf(
		"%sapi/signal-to-metrics/%s?dataset=%s",
		endpoint,
		url.PathEscape(signalToMetricsOrigin),
		url.QueryEscape(dataset),
	), signalToMetricsOrigin
}

func (r *SignalToMetricsReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	generation int64,
	syncResults synchronizationResults,
) {
	signalToMetrics := synchronizedResource.(*dash0v1alpha1.Dash0SignalToMetrics)

	syncResults.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &signalToMetrics.Status.SynchronizationStatus,
			synchronizedAt:        &signalToMetrics.Status.SynchronizedAt,
			observedGeneration:    &signalToMetrics.Status.ObservedGeneration,
			validationIssues:      &signalToMetrics.Status.ValidationIssues,
		},
	)

	syncResultsForStatus := make([]dash0v1alpha1.Dash0SignalToMetricsSynchronizationResultPerEndpointAndDataset, 0,
		len(syncResults.resultsPerApiConfig))
	for _, res := range syncResults.resultsPerApiConfig {
		synchronizationStatus := dash0common.Dash0ApiResourceSynchronizationStatusFailed
		// for signal-to-metrics resources there can be only one sync error per endpoint/dataset
		synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(res.resourceToRequestsResult)
		if synchronizationError == "" {
			// no error: mark this endpoint/dataset as successful (this also clears errors from previous attempts)
			synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		syncResultPerEndpointAndDataset := dash0v1alpha1.Dash0SignalToMetricsSynchronizationResultPerEndpointAndDataset{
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
		syncResultsForStatus = append(syncResultsForStatus, syncResultPerEndpointAndDataset)
	}
	signalToMetrics.Status.SynchronizationResults = syncResultsForStatus
}
