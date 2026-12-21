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

	dash0dashv1alpha1 "github.com/dash0hq/dash0-operator/api/dash0/v1alpha1"
	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

type GenerativeAiEvaluationReconciler struct {
	client.Client
	apiSyncController[*dash0dashv1alpha1.Dash0GenerativeAiEvaluation]
	pseudoClusterUid types.UID
	apiClientPool    *ApiClientPool
}

func NewGenerativeAiEvaluationReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *GenerativeAiEvaluationReconciler {
	r := &GenerativeAiEvaluationReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(
		r,
		k8sClient,
		apiReader,
		leaderElectionAware,
		apiSyncControllerConfig[*dash0dashv1alpha1.Dash0GenerativeAiEvaluation]{
			newObject: func() *dash0dashv1alpha1.Dash0GenerativeAiEvaluation {
				return &dash0dashv1alpha1.Dash0GenerativeAiEvaluation{}
			},
			newList: func() client.ObjectList { return &dash0dashv1alpha1.Dash0GenerativeAiEvaluationList{} },
		},
	)
	return r
}

func (r *GenerativeAiEvaluationReconciler) KindDisplayName() string {
	return "generative AI evaluation"
}

func (r *GenerativeAiEvaluationReconciler) ShortName() string {
	return "generative-ai-evaluation"
}

func (r *GenerativeAiEvaluationReconciler) Kind() string {
	return "Dash0GenerativeAiEvaluation"
}

func (r *GenerativeAiEvaluationReconciler) ControllerName() string {
	return "dash0_generative_ai_evaluation_controller"
}

func (r *GenerativeAiEvaluationReconciler) MapResourceToApiCalls(
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	logger logd.Logger,
) *ResourceToRequestsResult {
	itemName := preconditionChecksResult.k8sName

	generativeAiEvaluationUrl, generativeAiEvaluationOrigin :=
		r.renderGenerativeAiEvaluationUrl(preconditionChecksResult, apiConfig.Endpoint, apiConfig.Dataset)

	dataset := apiConfig.Dataset

	var apiClientCall *ApiClientCall
	switch action {
	case upsertAction:
		generativeAiEvaluationDefinition, err := mapToGenerativeAiEvaluationDefinition(preconditionChecksResult.resource)
		if err != nil {
			logger.Error(err, "error converting generative AI evaluation")
			return NewResourceToRequestsResultSingleItemConversionError(apiConfig, itemName, err.Error())
		}
		apiClientCall = &ApiClientCall{
			Method: http.MethodPut,
			Url:    generativeAiEvaluationUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				updatedGenerativeAiEvaluation, err := apiClient.UpdateGenerativeAiEvaluation(
					ctx, generativeAiEvaluationOrigin, generativeAiEvaluationDefinition, &dataset)
				if err != nil {
					return "", err
				}
				if updatedGenerativeAiEvaluation == nil {
					return "", errors.New("unexpected nil/empty response body")
				}
				return dash0apiclient.GetGenerativeAiEvaluationID(updatedGenerativeAiEvaluation), nil
			},
		}
	case deleteAction:
		apiClientCall = &ApiClientCall{
			Method: http.MethodDelete,
			Url:    generativeAiEvaluationUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return "", apiClient.DeleteGenerativeAiEvaluation(ctx, generativeAiEvaluationOrigin, &dataset)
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
		generativeAiEvaluationOrigin,
	)
}

// mapToGenerativeAiEvaluationDefinition converts the generative AI evaluation resource to the typed generative AI
// evaluation definition of the Dash0 API client. Fields that the Dash0 API does not define for generative AI
// evaluations (for example metadata.namespace, status, Kubernetes labels and annotations other than the dash0.com/
// ones of the API) are dropped.
func mapToGenerativeAiEvaluationDefinition(
	resource map[string]any,
) (*dash0apiclient.GenerativeAiEvaluationDefinition, error) {
	serializedResource, err := json.Marshal(resource)
	if err != nil {
		return nil, err
	}
	generativeAiEvaluationDefinition := &dash0apiclient.GenerativeAiEvaluationDefinition{}
	if err = json.Unmarshal(serializedResource, generativeAiEvaluationDefinition); err != nil {
		return nil, fmt.Errorf("unable to convert the generative AI evaluation to the Dash0 API format: %w", err)
	}
	return generativeAiEvaluationDefinition, nil
}

func (r *GenerativeAiEvaluationReconciler) renderGenerativeAiEvaluationUrl(
	preconditionChecksResult *preconditionValidationResult,
	endpoint string,
	dataset string,
) (string, string) {
	generativeAiEvaluationOrigin := fmt.Sprintf(
		// we deliberately use _ as the separator, since that is an illegal character in Kubernetes names. This avoids
		// any potential naming collisions (e.g. namespace="abc" & name="def-ghi" vs. namespace="abc-def" & name="ghi").
		"dash0-operator_%s_%s_%s_%s",
		r.pseudoClusterUid,
		datasetInOrigin(dataset),
		preconditionChecksResult.k8sNamespace,
		preconditionChecksResult.k8sName,
	)
	return fmt.Sprintf(
		"%sapi/generative-ai-evaluations/%s?dataset=%s",
		endpoint,
		url.PathEscape(generativeAiEvaluationOrigin),
		url.QueryEscape(dataset),
	), generativeAiEvaluationOrigin
}

func (r *GenerativeAiEvaluationReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	generation int64,
	syncResults synchronizationResults,
) {
	generativeAiEvaluation := synchronizedResource.(*dash0dashv1alpha1.Dash0GenerativeAiEvaluation)

	syncResults.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &generativeAiEvaluation.Status.SynchronizationStatus,
			synchronizedAt:        &generativeAiEvaluation.Status.SynchronizedAt,
			observedGeneration:    &generativeAiEvaluation.Status.ObservedGeneration,
			validationIssues:      &generativeAiEvaluation.Status.ValidationIssues,
		},
	)

	// result(s) per apiConfig
	generativeAiEvaluationSyncResults :=
		make([]dash0dashv1alpha1.Dash0GenerativeAiEvaluationSynchronizationResultPerEndpointAndDataset, 0,
			len(syncResults.resultsPerApiConfig))
	for _, res := range syncResults.resultsPerApiConfig {
		synchronizationStatus := dash0common.Dash0ApiResourceSynchronizationStatusFailed
		// for generative AI evaluations there can be only one sync error per endpoint/dataset
		synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(res.resourceToRequestsResult)
		if synchronizationError == "" {
			// no error: mark this endpoint/dataset as successful (this also clears errors from previous attempts)
			synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		syncResultPerEndpointAndDataset :=
			dash0dashv1alpha1.Dash0GenerativeAiEvaluationSynchronizationResultPerEndpointAndDataset{
				SynchronizationStatus: synchronizationStatus,
				Dash0ApiEndpoint:      res.apiConfig.Endpoint,
				Dash0Dataset:          res.apiConfig.Dataset,
				SynchronizationError:  synchronizationError,
				HttpStatusCode:        httpStatusCode,
			}
		if len(res.successfullySynchronized) > 0 {
			// for generative AI evaluations we only have at most one successful result per endpoint/dataset
			synchronized := res.successfullySynchronized[0]
			if synchronized.Labels.Id != "" {
				syncResultPerEndpointAndDataset.Dash0Id = synchronized.Labels.Id
			}
			if synchronized.Labels.Origin != "" {
				syncResultPerEndpointAndDataset.Dash0Origin = synchronized.Labels.Origin
			}
		}
		generativeAiEvaluationSyncResults = append(generativeAiEvaluationSyncResults, syncResultPerEndpointAndDataset)
	}
	generativeAiEvaluation.Status.SynchronizationResults = generativeAiEvaluationSyncResults
}
