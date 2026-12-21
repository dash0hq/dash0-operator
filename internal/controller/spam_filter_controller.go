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

type SpamFilterReconciler struct {
	client.Client
	apiSyncController[*dash0v1alpha1.Dash0SpamFilter]
	pseudoClusterUid types.UID
	apiClientPool    *ApiClientPool
}

func NewSpamFilterReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *SpamFilterReconciler {
	r := &SpamFilterReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(
		r,
		k8sClient,
		apiReader,
		leaderElectionAware,
		apiSyncControllerConfig[*dash0v1alpha1.Dash0SpamFilter]{
			newObject: func() *dash0v1alpha1.Dash0SpamFilter { return &dash0v1alpha1.Dash0SpamFilter{} },
			newList:   func() client.ObjectList { return &dash0v1alpha1.Dash0SpamFilterList{} },
		},
	)
	return r
}

func (r *SpamFilterReconciler) KindDisplayName() string {
	return "spam filter"
}

func (r *SpamFilterReconciler) ShortName() string {
	return "spam-filter"
}

func (r *SpamFilterReconciler) Kind() string {
	return "Dash0SpamFilter"
}

func (r *SpamFilterReconciler) ControllerName() string {
	return "dash0_spam_filter_controller"
}

func (r *SpamFilterReconciler) MapResourceToApiCalls(
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	logger logd.Logger,
) *ResourceToRequestsResult {
	itemName := preconditionChecksResult.k8sName

	spamFilterUrl, spamFilterOrigin := r.renderSpamFilterUrl(preconditionChecksResult, apiConfig.Endpoint, apiConfig.Dataset)

	dataset := apiConfig.Dataset

	var apiClientCall *ApiClientCall
	switch action {
	case upsertAction:
		spamFilterDefinition, err := mapToSpamFilterDefinition(preconditionChecksResult.resource)
		if err != nil {
			logger.Error(err, "error converting spam filter")
			return NewResourceToRequestsResultSingleItemConversionError(apiConfig, itemName, err.Error())
		}
		apiClientCall = &ApiClientCall{
			Method: http.MethodPut,
			Url:    spamFilterUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				updatedSpamFilter, err := apiClient.UpdateSpamFilter(ctx, spamFilterOrigin, spamFilterDefinition, &dataset)
				if err != nil {
					return "", err
				}
				if updatedSpamFilter == nil {
					return "", errors.New("unexpected nil/empty response body")
				}
				return dash0apiclient.GetSpamFilterID(updatedSpamFilter), nil
			},
		}
	case deleteAction:
		apiClientCall = &ApiClientCall{
			Method: http.MethodDelete,
			Url:    spamFilterUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return "", apiClient.DeleteSpamFilter(ctx, spamFilterOrigin, &dataset)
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
		spamFilterOrigin,
	)
}

// mapToSpamFilterDefinition converts the spam filter resource to the typed spam filter definition of the Dash0 API
// client. Fields that the Dash0 API does not define for spam filters (for example metadata.namespace, status,
// Kubernetes labels and annotations other than dash0.com/enabled) are dropped.
func mapToSpamFilterDefinition(resource map[string]any) (*dash0apiclient.SpamFilter, error) {
	serializedResource, err := json.Marshal(resource)
	if err != nil {
		return nil, err
	}
	spamFilterDefinition := &dash0apiclient.SpamFilter{}
	if err = json.Unmarshal(serializedResource, spamFilterDefinition); err != nil {
		return nil, fmt.Errorf("unable to convert the spam filter to the Dash0 API format: %w", err)
	}
	return spamFilterDefinition, nil
}

func (r *SpamFilterReconciler) renderSpamFilterUrl(
	preconditionChecksResult *preconditionValidationResult,
	endpoint string,
	dataset string,
) (string, string) {
	spamFilterOrigin := fmt.Sprintf(
		// we deliberately use _ as the separator, since that is an illegal character in Kubernetes names. This avoids
		// any potential naming collisions (e.g. namespace="abc" & name="def-ghi" vs. namespace="abc-def" & name="ghi").
		"dash0-operator_%s_%s_%s_%s",
		r.pseudoClusterUid,
		datasetInOrigin(dataset),
		preconditionChecksResult.k8sNamespace,
		preconditionChecksResult.k8sName,
	)
	return fmt.Sprintf(
		"%sapi/spam-filters/%s?dataset=%s",
		endpoint,
		url.PathEscape(spamFilterOrigin),
		url.QueryEscape(dataset),
	), spamFilterOrigin
}

func (r *SpamFilterReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	generation int64,
	syncResults synchronizationResults,
) {
	spamFilter := synchronizedResource.(*dash0v1alpha1.Dash0SpamFilter)

	syncResults.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &spamFilter.Status.SynchronizationStatus,
			synchronizedAt:        &spamFilter.Status.SynchronizedAt,
			observedGeneration:    &spamFilter.Status.ObservedGeneration,
			validationIssues:      &spamFilter.Status.ValidationIssues,
		},
	)

	// result(s) per apiConfig
	spamFilterSyncResults := make([]dash0v1alpha1.Dash0SpamFilterSynchronizationResultPerEndpointAndDataset, 0,
		len(syncResults.resultsPerApiConfig))
	for _, res := range syncResults.resultsPerApiConfig {
		synchronizationStatus := dash0common.Dash0ApiResourceSynchronizationStatusFailed
		// for spam filters there can be only one sync error per endpoint/dataset
		synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(res.resourceToRequestsResult)
		if synchronizationError == "" {
			// no error: mark this endpoint/dataset as successful (this also clears errors from previous attempts)
			synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		syncResultPerEndpointAndDataset := dash0v1alpha1.Dash0SpamFilterSynchronizationResultPerEndpointAndDataset{
			SynchronizationStatus: synchronizationStatus,
			Dash0ApiEndpoint:      res.apiConfig.Endpoint,
			Dash0Dataset:          res.apiConfig.Dataset,
			SynchronizationError:  synchronizationError,
			HttpStatusCode:        httpStatusCode,
		}
		if len(res.successfullySynchronized) > 0 {
			// for spam filters we only have at most one successful result per endpoint/dataset
			synchronized := res.successfullySynchronized[0]
			if synchronized.Labels.Id != "" {
				syncResultPerEndpointAndDataset.Dash0Id = synchronized.Labels.Id
			}
			if synchronized.Labels.Origin != "" {
				syncResultPerEndpointAndDataset.Dash0Origin = synchronized.Labels.Origin
			}
		}
		spamFilterSyncResults = append(spamFilterSyncResults, syncResultPerEndpointAndDataset)
	}
	spamFilter.Status.SynchronizationResults = spamFilterSyncResults
}
