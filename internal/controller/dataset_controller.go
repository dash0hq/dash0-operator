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

type DatasetReconciler struct {
	client.Client
	apiSyncController[*dash0dashv1alpha1.Dash0Dataset]
	pseudoClusterUid types.UID
	apiClientPool    *ApiClientPool
	// onDatasetCreated is called with the slug of a dataset after it has been created in Dash0. Optional.
	onDatasetCreated func(context.Context, string, logd.Logger)
}

// NewDatasetReconciler creates the reconciler for Dash0Dataset resources. The pool's transport should retry 409
// responses, which the Dash0 API returns when concurrent writes to one dataset race.
func NewDatasetReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *DatasetReconciler {
	r := &DatasetReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(
		r,
		k8sClient,
		apiReader,
		leaderElectionAware,
		apiSyncControllerConfig[*dash0dashv1alpha1.Dash0Dataset]{
			newObject:          func() *dash0dashv1alpha1.Dash0Dataset { return &dash0dashv1alpha1.Dash0Dataset{} },
			newList:            func() client.ObjectList { return &dash0dashv1alpha1.Dash0DatasetList{} },
			organizationScoped: true,
		},
	)
	return r
}

// SynchronizeResourcesWhenDatasetIsCreated makes the dataset reconciler among the given controllers resynchronize the
// resources of all other controllers that belong to a dataset as soon as it has created that dataset. The Dash0 API
// rejects resources for a dataset that does not exist with a client error, which is not retried.
func SynchronizeResourcesWhenDatasetIsCreated(apiSyncControllers []ApiSyncController) {
	type datasetResourceSynchronizer interface {
		synchronizeResourcesOfDataset(context.Context, string, logd.Logger)
	}
	for _, apiSyncController := range apiSyncControllers {
		datasetReconciler, ok := apiSyncController.(*DatasetReconciler)
		if !ok {
			continue
		}
		datasetReconciler.onDatasetCreated = func(ctx context.Context, dataset string, logger logd.Logger) {
			for _, candidate := range apiSyncControllers {
				if synchronizer, ok := candidate.(datasetResourceSynchronizer); ok {
					synchronizer.synchronizeResourcesOfDataset(ctx, dataset, logger)
				}
			}
		}
	}
}

func (r *DatasetReconciler) KindDisplayName() string {
	return "dataset"
}

func (r *DatasetReconciler) ShortName() string {
	return "dataset"
}

func (r *DatasetReconciler) ControllerName() string {
	return "dash0_dataset_controller"
}

func (r *DatasetReconciler) Kind() string {
	return "Dash0Dataset"
}

func (r *DatasetReconciler) MapResourceToApiCalls(
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	logger logd.Logger,
) *ResourceToRequestsResult {
	itemName := preconditionChecksResult.k8sName
	datasetOrigin := r.datasetOrigin(preconditionChecksResult)

	var apiClientCall *ApiClientCall
	switch action {
	case upsertAction:
		datasetDefinition, err := mapToDatasetDefinition(preconditionChecksResult.resource, datasetOrigin)
		if err != nil {
			logger.Error(err, "error converting dataset")
			return NewResourceToRequestsResultSingleItemConversionError(apiConfig, itemName, err.Error())
		}
		slug := dash0apiclient.StringValue(datasetDefinition.Spec.Slug)
		apiClientCall = &ApiClientCall{
			Method: http.MethodPut,
			Url:    renderDatasetUrl(apiConfig.Endpoint, slug),
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return upsertDataset(ctx, apiClient, slug, datasetOrigin, datasetDefinition, func() {
					if r.onDatasetCreated != nil {
						r.onDatasetCreated(ctx, slug, logger)
					}
				})
			},
		}
	case deleteAction:
		// The slug may have changed since the last sync, so the dataset is addressed by the origin the operator set.
		apiClientCall = &ApiClientCall{
			Method: http.MethodDelete,
			Url:    renderDatasetUrl(apiConfig.Endpoint, datasetOrigin),
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return "", apiClient.DeleteDataset(ctx, datasetOrigin)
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
		datasetOrigin,
	)
}

// upsertDataset updates the dataset with the given slug, or creates it when it does not exist. A soft-deleted dataset
// also answers 404, and the create restores it. An existing dataset without an origin, for example one created in the
// Dash0 UI, is adopted. An existing dataset with another origin is left untouched. A dataset with the same origin
// under another slug is deleted before the create. onCreated is called after a successful create.
func upsertDataset(
	ctx context.Context,
	apiClient dash0apiclient.Client,
	slug string,
	origin string,
	datasetDefinition *dash0apiclient.DatasetDefinition,
	onCreated func(),
) (string, error) {
	var result *dash0apiclient.DatasetDefinition
	existing, err := apiClient.GetDataset(ctx, slug)
	switch {
	case err == nil:
		if existingOrigin := datasetOriginLabel(existing); existingOrigin != "" && existingOrigin != origin {
			return "", &apiSyncHttpError{
				statusCode: http.StatusConflict,
				err: fmt.Errorf(
					"the dataset %s already exists in Dash0 and is managed by another origin (%s)",
					slug,
					existingOrigin,
				),
			}
		}
		result, err = apiClient.UpdateDataset(ctx, slug, datasetDefinition)
	case dash0apiclient.IsNotFound(err):
		if err = deleteDatasetWithSameOriginAndOtherSlug(ctx, apiClient, origin); err != nil {
			return "", err
		}
		result, err = apiClient.CreateDataset(ctx, datasetDefinition)
		if err == nil {
			onCreated()
		}
		// The API ignores spec.permissions on create.
		if err == nil && datasetDefinition.Spec.Permissions != nil && len(*datasetDefinition.Spec.Permissions) > 0 {
			result, err = apiClient.UpdateDataset(ctx, slug, datasetDefinition)
		}
	}
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", errors.New("unexpected nil/empty response body")
	}
	return dash0apiclient.GetDatasetID(result), nil
}

// deleteDatasetWithSameOriginAndOtherSlug deletes the dataset that this resource synchronized under its previous slug.
// Without this, a slug change that the operator does not observe as a delete, for example when the resource is
// deleted and recreated while the operator is down, would leave the old dataset behind with the same origin.
func deleteDatasetWithSameOriginAndOtherSlug(
	ctx context.Context,
	apiClient dash0apiclient.Client,
	origin string,
) error {
	_, err := apiClient.GetDataset(ctx, origin)
	if dash0apiclient.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return apiClient.DeleteDataset(ctx, origin)
}

func datasetOriginLabel(dataset *dash0apiclient.DatasetDefinition) string {
	if dataset == nil || dataset.Metadata.Labels == nil || dataset.Metadata.Labels.Dash0Comorigin == nil {
		return ""
	}
	return *dataset.Metadata.Labels.Dash0Comorigin
}

// mapToDatasetDefinition converts the dataset resource to the dataset definition of the Dash0 API client. The display
// name becomes metadata.name, and the origin label marks the dataset as managed by this resource.
func mapToDatasetDefinition(resource map[string]any, origin string) (*dash0apiclient.DatasetDefinition, error) {
	spec := &dash0dashv1alpha1.Dash0DatasetSpec{}
	serializedSpec, err := json.Marshal(resource["spec"])
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(serializedSpec, spec); err != nil {
		return nil, fmt.Errorf("unable to convert the dataset to the Dash0 API format: %w", err)
	}
	if spec.Slug == "" || spec.Display.Name == "" {
		return nil, errors.New(
			"unable to convert the dataset to the Dash0 API format: spec.slug and spec.display.name are required",
		)
	}
	serializedSpec, err = json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	datasetDefinition := &dash0apiclient.DatasetDefinition{
		ApiVersion: "dash0.com/v1alpha1",
		Kind:       dash0apiclient.Dash0Dataset,
		Metadata: dash0apiclient.DatasetMetadata{
			Name:   spec.Display.Name,
			Labels: &dash0apiclient.DatasetLabels{Dash0Comorigin: &origin},
		},
	}
	if err = json.Unmarshal(serializedSpec, &datasetDefinition.Spec); err != nil {
		return nil, fmt.Errorf("unable to convert the dataset to the Dash0 API format: %w", err)
	}
	dash0apiclient.SetDatasetID(datasetDefinition, spec.Slug)
	return datasetDefinition, nil
}

func (r *DatasetReconciler) datasetOrigin(preconditionChecksResult *preconditionValidationResult) string {
	return fmt.Sprintf(
		// _ is an illegal character in Kubernetes names, which avoids collisions between namespace and name parts.
		"dash0-operator_%s_%s_%s",
		r.pseudoClusterUid,
		preconditionChecksResult.k8sNamespace,
		preconditionChecksResult.k8sName,
	)
}

func renderDatasetUrl(endpoint string, originOrSlug string) string {
	return fmt.Sprintf("%sapi/datasets/%s", endpoint, url.PathEscape(originOrSlug))
}

func (r *DatasetReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	generation int64,
	syncResults synchronizationResults,
) {
	dataset := synchronizedResource.(*dash0dashv1alpha1.Dash0Dataset)

	syncResults.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &dataset.Status.SynchronizationStatus,
			synchronizedAt:        &dataset.Status.SynchronizedAt,
			observedGeneration:    &dataset.Status.ObservedGeneration,
			validationIssues:      &dataset.Status.ValidationIssues,
		},
	)

	// result(s) per apiConfig
	datasetSyncResults := make(
		[]dash0dashv1alpha1.Dash0DatasetSynchronizationResultPerEndpoint,
		0,
		len(syncResults.resultsPerApiConfig),
	)
	for _, res := range syncResults.resultsPerApiConfig {
		synchronizationStatus := dash0common.Dash0ApiResourceSynchronizationStatusFailed
		// for datasets there can be only one sync error per endpoint
		synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(res.resourceToRequestsResult)
		if synchronizationError == "" {
			// no error: mark this endpoint as successful (this also clears errors from previous attempts)
			synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		syncResultPerEndpoint := dash0dashv1alpha1.Dash0DatasetSynchronizationResultPerEndpoint{
			SynchronizationStatus: synchronizationStatus,
			Dash0ApiEndpoint:      res.apiConfig.Endpoint,
			SynchronizationError:  synchronizationError,
			HttpStatusCode:        httpStatusCode,
		}
		if len(res.successfullySynchronized) > 0 {
			// for datasets we only have at most one successful result per endpoint
			synchronized := res.successfullySynchronized[0]
			if synchronized.Labels.Id != "" {
				syncResultPerEndpoint.Dash0Id = synchronized.Labels.Id
			}
			if synchronized.Labels.Origin != "" {
				syncResultPerEndpoint.Dash0Origin = synchronized.Labels.Origin
			}
		}
		datasetSyncResults = append(datasetSyncResults, syncResultPerEndpoint)
	}
	dataset.Status.SynchronizationResults = datasetSyncResults
}
