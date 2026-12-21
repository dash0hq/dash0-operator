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
	"strconv"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

type SamplingRuleReconciler struct {
	client.Client
	apiSyncController[*dash0v1alpha1.Dash0SamplingRule]
	pseudoClusterUid types.UID
	apiClientPool    *ApiClientPool
}

func NewSamplingRuleReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *SamplingRuleReconciler {
	r := &SamplingRuleReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(
		r,
		k8sClient,
		apiReader,
		leaderElectionAware,
		apiSyncControllerConfig[*dash0v1alpha1.Dash0SamplingRule]{
			newObject: func() *dash0v1alpha1.Dash0SamplingRule { return &dash0v1alpha1.Dash0SamplingRule{} },
			newList:   func() client.ObjectList { return &dash0v1alpha1.Dash0SamplingRuleList{} },
		},
	)
	return r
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

func (r *SamplingRuleReconciler) ControllerName() string {
	return "dash0_sampling_rule_controller"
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

func (r *SamplingRuleReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	generation int64,
	syncResults synchronizationResults,
) {
	samplingRule := synchronizedResource.(*dash0v1alpha1.Dash0SamplingRule)

	syncResults.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &samplingRule.Status.SynchronizationStatus,
			synchronizedAt:        &samplingRule.Status.SynchronizedAt,
			observedGeneration:    &samplingRule.Status.ObservedGeneration,
			validationIssues:      &samplingRule.Status.ValidationIssues,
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
	samplingRule.Status.SynchronizationResults = samplingRuleSyncResults
}
