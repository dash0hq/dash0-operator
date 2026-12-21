// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

// TelemetryTransformationRuleReconciler synchronizes transformation rules with their configured Dash0 datasets.
type TelemetryTransformationRuleReconciler struct {
	client.Client
	apiSyncController[*dash0v1alpha1.Dash0TelemetryTransformationRule]
	pseudoClusterUid types.UID
	apiClientPool    *ApiClientPool
}

// NewTelemetryTransformationRuleReconciler creates a transformation rule reconciler using the shared API transport.
func NewTelemetryTransformationRuleReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *TelemetryTransformationRuleReconciler {
	r := &TelemetryTransformationRuleReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(
		r,
		k8sClient,
		apiReader,
		leaderElectionAware,
		apiSyncControllerConfig[*dash0v1alpha1.Dash0TelemetryTransformationRule]{
			newObject: func() *dash0v1alpha1.Dash0TelemetryTransformationRule {
				return &dash0v1alpha1.Dash0TelemetryTransformationRule{}
			},
			newList:        func() client.ObjectList { return &dash0v1alpha1.Dash0TelemetryTransformationRuleList{} },
			toUnstructured: telemetryTransformationRuleToMap,
		},
	)
	return r
}

func (r *TelemetryTransformationRuleReconciler) Kind() string {
	return "Dash0TelemetryTransformationRule"
}

// KindDisplayName returns the resource name for synchronization messages.
func (r *TelemetryTransformationRuleReconciler) KindDisplayName() string {
	return "telemetry transformation rule"
}

// ShortName returns the resource name used in API messages.
func (r *TelemetryTransformationRuleReconciler) ShortName() string {
	return "telemetry-transformation-rule"
}

// ControllerName returns the controller's log identity.
func (r *TelemetryTransformationRuleReconciler) ControllerName() string {
	return "dash0_telemetry_transformation_rule_controller"
}

// Preserve OTLP integers such as timeUnixNano through the intermediate map used by synchronization.
func telemetryTransformationRuleToMap(resource *dash0v1alpha1.Dash0TelemetryTransformationRule) (*unstructured.Unstructured, error) {
	raw, err := json.Marshal(resource)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil {
		return nil, err
	}
	return &unstructured.Unstructured{Object: object}, nil
}

// MapResourceToApiCalls prepares typed client calls for one rule in one dataset.
func (r *TelemetryTransformationRuleReconciler) MapResourceToApiCalls(
	preconditions *preconditionValidationResult, config ApiConfig, action apiAction, logger logd.Logger,
) *ResourceToRequestsResult {
	origin := fmt.Sprintf("dash0-operator_%s_%s_%s_%s", r.pseudoClusterUid, datasetInOrigin(config.Dataset),
		preconditions.k8sNamespace, preconditions.k8sName)
	requestURL := fmt.Sprintf("%sapi/telemetry-transformation-rules/%s?dataset=%s",
		config.Endpoint, url.PathEscape(origin), url.QueryEscape(config.Dataset))
	call := &ApiClientCall{Method: http.MethodPut, Url: requestURL}
	switch action {
	case upsertAction:
		definition, err := mapToTelemetryTransformationRuleDefinition(preconditions.resource)
		if err != nil {
			return NewResourceToRequestsResultSingleItemConversionError(config, preconditions.k8sName, err.Error())
		}
		definition.Metadata.Labels = &dash0apiclient.TelemetryTransformationRuleLabels{
			Dash0Comorigin: &origin, Dash0Comdataset: &config.Dataset,
		}
		// Without dash0.com/updated-at the PUT overwrites unconditionally, so a replay of a committed write succeeds.
		definition.Metadata.Annotations = nil
		call.Execute = func(ctx context.Context) (string, error) {
			apiClient, err := r.apiClientPool.Get(config.Endpoint, config.Token)
			if err != nil {
				return "", err
			}
			updated, err := apiClient.UpdateTelemetryTransformationRule(ctx, origin, definition, &config.Dataset)
			if err != nil {
				return "", err
			}
			if updated == nil {
				return "", errors.New("unexpected nil/empty response body")
			}
			return dash0apiclient.GetTelemetryTransformationRuleID(updated), nil
		}
	case deleteAction:
		call.Method = http.MethodDelete
		call.Execute = func(ctx context.Context) (string, error) {
			apiClient, err := r.apiClientPool.Get(config.Endpoint, config.Token)
			if err != nil {
				return "", err
			}
			return "", apiClient.DeleteTelemetryTransformationRule(ctx, origin, nil, &config.Dataset)
		}
	default:
		logger.Error(fmt.Errorf("unknown API action: %d", action), "Cannot synchronize telemetry transformation rule.")
		return NewResourceToRequestsResultSingleItemError(config, preconditions.k8sName, "unknown API action")
	}
	return NewResourceToRequestsResultSingleItemApiClientCall(config, call, preconditions.k8sName, origin)
}

func mapToTelemetryTransformationRuleDefinition(resource map[string]any) (*dash0apiclient.TelemetryTransformationRuleDefinition, error) {
	raw, err := json.Marshal(resource)
	if err != nil {
		return nil, err
	}
	definition := &dash0apiclient.TelemetryTransformationRuleDefinition{}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(definition); err != nil {
		return nil, fmt.Errorf("cannot convert telemetry transformation rule to the Dash0 API format: %w", err)
	}
	definition.Kind = "Dash0TelemetryTransformationRule"
	return definition, nil
}

// ApplySynchronizationResultToStatus records endpoint, dataset, identity, and API errors in the in-memory status.
func (r *TelemetryTransformationRuleReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object, generation int64, results synchronizationResults,
) {
	resource := synchronizedResource.(*dash0v1alpha1.Dash0TelemetryTransformationRule)
	results.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &resource.Status.SynchronizationStatus,
			synchronizedAt:        &resource.Status.SynchronizedAt,
			observedGeneration:    &resource.Status.ObservedGeneration,
			validationIssues:      &resource.Status.ValidationIssues,
		},
	)
	for _, issues := range results.validationIssues {
		resource.Status.ValidationIssues = append(resource.Status.ValidationIssues, issues...)
	}
	resource.Status.SynchronizationResults = make([]dash0v1alpha1.Dash0TelemetryTransformationRuleSynchronizationResultPerEndpointAndDataset,
		0, len(results.resultsPerApiConfig))
	for _, result := range results.resultsPerApiConfig {
		message, status := firstSynchronizationErrorAndStatusCode(result.resourceToRequestsResult)
		entry := dash0v1alpha1.Dash0TelemetryTransformationRuleSynchronizationResultPerEndpointAndDataset{
			SynchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusFailed,
			Dash0ApiEndpoint:      result.apiConfig.Endpoint, Dash0Dataset: result.apiConfig.Dataset,
			SynchronizationError: message, HttpStatusCode: status,
		}
		if message == "" {
			entry.SynchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		if len(result.successfullySynchronized) > 0 {
			entry.Dash0Id = result.successfullySynchronized[0].Labels.Id
			entry.Dash0Origin = result.successfullySynchronized[0].Labels.Origin
		}
		resource.Status.SynchronizationResults = append(resource.Status.SynchronizationResults, entry)
	}
}
