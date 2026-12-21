// SPDX-FileCopyrightText: Copyright 2025 Dash0 Inc.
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

type SyntheticCheckReconciler struct {
	client.Client
	apiSyncController[*dash0v1alpha1.Dash0SyntheticCheck]
	pseudoClusterUid types.UID
	apiClientPool    *ApiClientPool
}

func NewSyntheticCheckReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *SyntheticCheckReconciler {
	r := &SyntheticCheckReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(
		r,
		k8sClient,
		apiReader,
		leaderElectionAware,
		apiSyncControllerConfig[*dash0v1alpha1.Dash0SyntheticCheck]{
			newObject: func() *dash0v1alpha1.Dash0SyntheticCheck { return &dash0v1alpha1.Dash0SyntheticCheck{} },
			newList:   func() client.ObjectList { return &dash0v1alpha1.Dash0SyntheticCheckList{} },
		},
	)
	return r
}

func (r *SyntheticCheckReconciler) KindDisplayName() string {
	return "synthetic check"
}

func (r *SyntheticCheckReconciler) ShortName() string {
	return "check"
}

func (r *SyntheticCheckReconciler) Kind() string {
	return "Dash0SyntheticCheck"
}

func (r *SyntheticCheckReconciler) ControllerName() string {
	return "dash0_synthetic_check_controller"
}

func (r *SyntheticCheckReconciler) MapResourceToApiCalls(
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	logger logd.Logger,
) *ResourceToRequestsResult {
	itemName := preconditionChecksResult.k8sName
	syntheticCheckUrl, syntheticCheckOrigin := r.renderSyntheticCheckUrl(
		preconditionChecksResult,
		apiConfig.Endpoint,
		apiConfig.Dataset,
	)

	dataset := apiConfig.Dataset

	var apiClientCall *ApiClientCall
	switch action {
	case upsertAction:
		syntheticCheckDefinition, err := mapToSyntheticCheckDefinition(preconditionChecksResult.resource)
		if err != nil {
			conversionErr := fmt.Errorf("unable to convert the synthetic check to the Dash0 API format: %w", err)
			logger.Error(conversionErr, "error converting synthetic check")
			return NewResourceToRequestsResultSingleItemConversionError(apiConfig, itemName, conversionErr.Error())
		}
		apiClientCall = &ApiClientCall{
			Method: http.MethodPut,
			Url:    syntheticCheckUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				updatedSyntheticCheck, err := apiClient.UpdateSyntheticCheck(
					ctx,
					syntheticCheckOrigin,
					syntheticCheckDefinition,
					&dataset,
				)
				if err != nil {
					return "", err
				}
				if updatedSyntheticCheck == nil {
					return "", errors.New("unexpected nil/empty response body")
				}
				return dash0apiclient.GetSyntheticCheckID(updatedSyntheticCheck), nil
			},
		}
	case deleteAction:
		apiClientCall = &ApiClientCall{
			Method: http.MethodDelete,
			Url:    syntheticCheckUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return "", apiClient.DeleteSyntheticCheck(ctx, syntheticCheckOrigin, &dataset)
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
		syntheticCheckOrigin,
	)
}

// mapToSyntheticCheckDefinition converts the synthetic check resource to the typed synthetic check definition of the
// Dash0 API client. Fields that the Dash0 API does not define for synthetic checks (for example metadata.namespace,
// status, Kubernetes labels and annotations other than dash0.com/*) are dropped.
func mapToSyntheticCheckDefinition(syntheticCheck map[string]any) (*dash0apiclient.SyntheticCheckDefinition, error) {
	serializedSyntheticCheck, err := json.Marshal(syntheticCheck)
	if err != nil {
		return nil, err
	}
	syntheticCheckDefinition := &dash0apiclient.SyntheticCheckDefinition{}
	if err = json.Unmarshal(serializedSyntheticCheck, syntheticCheckDefinition); err != nil {
		return nil, err
	}
	return syntheticCheckDefinition, nil
}

func (r *SyntheticCheckReconciler) renderSyntheticCheckUrl(
	preconditionChecksResult *preconditionValidationResult,
	endpoint string,
	dataset string,
) (string, string) {
	syntheticCheckOrigin := fmt.Sprintf(
		// we deliberately use _ as the separator, since that is an illegal character in Kubernetes names. This avoids
		// any potential naming collisions (e.g. namespace="abc" & name="def-ghi" vs. namespace="abc-def" & name="ghi").
		"dash0-operator_%s_%s_%s_%s",
		r.pseudoClusterUid,
		datasetInOrigin(dataset),
		preconditionChecksResult.k8sNamespace,
		preconditionChecksResult.k8sName,
	)
	return fmt.Sprintf(
		"%sapi/synthetic-checks/%s?dataset=%s",
		endpoint,
		url.PathEscape(syntheticCheckOrigin),
		url.QueryEscape(dataset),
	), syntheticCheckOrigin
}

func (r *SyntheticCheckReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	generation int64,
	syncResults synchronizationResults,
) {
	syntheticCheck := synchronizedResource.(*dash0v1alpha1.Dash0SyntheticCheck)

	syncResults.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &syntheticCheck.Status.SynchronizationStatus,
			synchronizedAt:        &syntheticCheck.Status.SynchronizedAt,
			observedGeneration:    &syntheticCheck.Status.ObservedGeneration,
			validationIssues:      &syntheticCheck.Status.ValidationIssues,
		},
	)

	// result(s) per apiConfig
	syntheticCheckSyncResults := make([]dash0v1alpha1.Dash0SyntheticCheckSynchronizationResultPerEndpointAndDataset, 0,
		len(syncResults.resultsPerApiConfig))
	for _, res := range syncResults.resultsPerApiConfig {
		synchronizationStatus := dash0common.Dash0ApiResourceSynchronizationStatusFailed
		// for synthetic checks there can be only one sync error per endpoint/dataset
		synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(res.resourceToRequestsResult)
		if synchronizationError == "" {
			// no error: mark this endpoint/dataset as successful (this also clears errors from previous attempts)
			synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		syncResultPerEndpointAndDataset := dash0v1alpha1.Dash0SyntheticCheckSynchronizationResultPerEndpointAndDataset{
			SynchronizationStatus: synchronizationStatus,
			Dash0ApiEndpoint:      res.apiConfig.Endpoint,
			Dash0Dataset:          res.apiConfig.Dataset,
			SynchronizationError:  synchronizationError,
			HttpStatusCode:        httpStatusCode,
		}
		if len(res.successfullySynchronized) > 0 {
			// for synthetic checks we only have at most one successful result per endpoint/dataset
			synchronized := res.successfullySynchronized[0]
			if synchronized.Labels.Id != "" {
				syncResultPerEndpointAndDataset.Dash0Id = synchronized.Labels.Id
			}
			if synchronized.Labels.Origin != "" {
				syncResultPerEndpointAndDataset.Dash0Origin = synchronized.Labels.Origin
			}
		}
		syntheticCheckSyncResults = append(syntheticCheckSyncResults, syncResultPerEndpointAndDataset)
	}
	syntheticCheck.Status.SynchronizationResults = syntheticCheckSyncResults
}
