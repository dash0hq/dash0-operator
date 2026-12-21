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

type TimeSeriesAggregationReconciler struct {
	client.Client
	apiSyncController[*dash0v1alpha1.Dash0TimeSeriesAggregation]
	pseudoClusterUid types.UID
	apiClientPool    *ApiClientPool
}

func NewTimeSeriesAggregationReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *TimeSeriesAggregationReconciler {
	r := &TimeSeriesAggregationReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(
		r,
		k8sClient,
		apiReader,
		leaderElectionAware,
		apiSyncControllerConfig[*dash0v1alpha1.Dash0TimeSeriesAggregation]{
			newObject: func() *dash0v1alpha1.Dash0TimeSeriesAggregation { return &dash0v1alpha1.Dash0TimeSeriesAggregation{} },
			newList:   func() client.ObjectList { return &dash0v1alpha1.Dash0TimeSeriesAggregationList{} },
		},
	)
	return r
}

func (r *TimeSeriesAggregationReconciler) KindDisplayName() string {
	return "time series aggregation"
}

func (r *TimeSeriesAggregationReconciler) ShortName() string {
	return "time-series-aggregation"
}

func (r *TimeSeriesAggregationReconciler) Kind() string {
	return "Dash0TimeSeriesAggregation"
}

func (r *TimeSeriesAggregationReconciler) ControllerName() string {
	return "dash0_time_series_aggregation_controller"
}

func (r *TimeSeriesAggregationReconciler) MapResourceToApiCalls(
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	logger logd.Logger,
) *ResourceToRequestsResult {
	itemName := preconditionChecksResult.k8sName

	timeSeriesAggregationUrl, timeSeriesAggregationOrigin :=
		r.renderTimeSeriesAggregationUrl(preconditionChecksResult, apiConfig.Endpoint, apiConfig.Dataset)

	dataset := apiConfig.Dataset

	var apiClientCall *ApiClientCall
	switch action {
	case upsertAction:
		timeSeriesAggregationDefinition, err := mapToTimeSeriesAggregationDefinition(preconditionChecksResult.resource)
		if err != nil {
			logger.Error(err, "error converting time series aggregation")
			return NewResourceToRequestsResultSingleItemConversionError(apiConfig, itemName, err.Error())
		}
		apiClientCall = &ApiClientCall{
			Method: http.MethodPut,
			Url:    timeSeriesAggregationUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				updatedTimeSeriesAggregation, err := apiClient.UpdateTimeSeriesAggregation(
					ctx, timeSeriesAggregationOrigin, timeSeriesAggregationDefinition, &dataset)
				if err != nil {
					return "", err
				}
				if updatedTimeSeriesAggregation == nil {
					return "", errors.New("unexpected nil/empty response body")
				}
				return dash0apiclient.GetTimeSeriesAggregationID(updatedTimeSeriesAggregation), nil
			},
		}
	case deleteAction:
		apiClientCall = &ApiClientCall{
			Method: http.MethodDelete,
			Url:    timeSeriesAggregationUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return "", apiClient.DeleteTimeSeriesAggregation(ctx, timeSeriesAggregationOrigin, &dataset)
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
		timeSeriesAggregationOrigin,
	)
}

// mapToTimeSeriesAggregationDefinition converts the time series aggregation resource to the typed time series
// aggregation definition of the Dash0 API client. Fields that the Dash0 API does not define for time series
// aggregations (for example metadata.namespace, status, Kubernetes labels and annotations) are dropped.
func mapToTimeSeriesAggregationDefinition(
	resource map[string]any,
) (*dash0apiclient.TimeSeriesAggregationDefinition, error) {
	serializedResource, err := json.Marshal(resource)
	if err != nil {
		return nil, err
	}
	timeSeriesAggregationDefinition := &dash0apiclient.TimeSeriesAggregationDefinition{}
	if err = json.Unmarshal(serializedResource, timeSeriesAggregationDefinition); err != nil {
		return nil, fmt.Errorf("unable to convert the time series aggregation to the Dash0 API format: %w", err)
	}
	return timeSeriesAggregationDefinition, nil
}

func (r *TimeSeriesAggregationReconciler) renderTimeSeriesAggregationUrl(
	preconditionChecksResult *preconditionValidationResult,
	endpoint string,
	dataset string,
) (string, string) {
	timeSeriesAggregationOrigin := fmt.Sprintf(
		// we deliberately use _ as the separator, since that is an illegal character in Kubernetes names. This avoids
		// any potential naming collisions (e.g. namespace="abc" & name="def-ghi" vs. namespace="abc-def" & name="ghi").
		"dash0-operator_%s_%s_%s_%s",
		r.pseudoClusterUid,
		datasetInOrigin(dataset),
		preconditionChecksResult.k8sNamespace,
		preconditionChecksResult.k8sName,
	)
	return fmt.Sprintf(
		"%sapi/time-series-aggregations/%s?dataset=%s",
		endpoint,
		url.PathEscape(timeSeriesAggregationOrigin),
		url.QueryEscape(dataset),
	), timeSeriesAggregationOrigin
}

func (r *TimeSeriesAggregationReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	generation int64,
	syncResults synchronizationResults,
) {
	timeSeriesAggregation := synchronizedResource.(*dash0v1alpha1.Dash0TimeSeriesAggregation)

	syncResults.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &timeSeriesAggregation.Status.SynchronizationStatus,
			synchronizedAt:        &timeSeriesAggregation.Status.SynchronizedAt,
			observedGeneration:    &timeSeriesAggregation.Status.ObservedGeneration,
			validationIssues:      &timeSeriesAggregation.Status.ValidationIssues,
		},
	)

	// result(s) per apiConfig
	timeSeriesAggregationSyncResults :=
		make([]dash0v1alpha1.Dash0TimeSeriesAggregationSynchronizationResultPerEndpointAndDataset, 0,
			len(syncResults.resultsPerApiConfig))
	for _, res := range syncResults.resultsPerApiConfig {
		synchronizationStatus := dash0common.Dash0ApiResourceSynchronizationStatusFailed
		// for time series aggregations there can be only one sync error per endpoint/dataset
		synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(res.resourceToRequestsResult)
		if synchronizationError == "" {
			// no error: mark this endpoint/dataset as successful (this also clears errors from previous attempts)
			synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		syncResultPerEndpointAndDataset :=
			dash0v1alpha1.Dash0TimeSeriesAggregationSynchronizationResultPerEndpointAndDataset{
				SynchronizationStatus: synchronizationStatus,
				Dash0ApiEndpoint:      res.apiConfig.Endpoint,
				Dash0Dataset:          res.apiConfig.Dataset,
				SynchronizationError:  synchronizationError,
				HttpStatusCode:        httpStatusCode,
			}
		if len(res.successfullySynchronized) > 0 {
			// for time series aggregations we only have at most one successful result per endpoint/dataset
			synchronized := res.successfullySynchronized[0]
			if synchronized.Labels.Id != "" {
				syncResultPerEndpointAndDataset.Dash0Id = synchronized.Labels.Id
			}
			if synchronized.Labels.Origin != "" {
				syncResultPerEndpointAndDataset.Dash0Origin = synchronized.Labels.Origin
			}
		}
		timeSeriesAggregationSyncResults = append(timeSeriesAggregationSyncResults, syncResultPerEndpointAndDataset)
	}
	timeSeriesAggregation.Status.SynchronizationResults = timeSeriesAggregationSyncResults
}
