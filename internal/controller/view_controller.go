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
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

type ViewReconciler struct {
	client.Client
	apiSyncController[*dash0v1alpha1.Dash0View]
	pseudoClusterUid types.UID
	recorder         events.EventRecorder
	apiClientPool    *ApiClientPool
}

const viewFolderPathAnnotation = "dash0.com/folder-path"

func NewViewReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	recorder events.EventRecorder,
	apiClientPool *ApiClientPool,
) *ViewReconciler {
	r := &ViewReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		recorder:         recorder,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(r, k8sClient, apiReader, leaderElectionAware, apiSyncControllerConfig[*dash0v1alpha1.Dash0View]{
		newObject:             func() *dash0v1alpha1.Dash0View { return &dash0v1alpha1.Dash0View{} },
		newList:               func() client.ObjectList { return &dash0v1alpha1.Dash0ViewList{} },
		beforeSynchronization: r.warnAboutDeprecatedFolderField,
	})
	return r
}

func (r *ViewReconciler) KindDisplayName() string {
	return "view"
}

func (r *ViewReconciler) ShortName() string {
	return "view"
}

func (r *ViewReconciler) Kind() string {
	return "Dash0View"
}

func (r *ViewReconciler) ControllerName() string {
	return "dash0_view_controller"
}

func (r *ViewReconciler) warnAboutDeprecatedFolderField(viewResource *dash0v1alpha1.Dash0View, logger logd.Logger) {
	folder := viewResource.Spec.Display.Folder //nolint:staticcheck
	if len(folder) == 0 {
		return
	}
	message := fmt.Sprintf(
		"The field spec.display.folder is deprecated and ignored by Dash0. Use the annotation %s: \"/%s\" instead.",
		viewFolderPathAnnotation,
		strings.Join(folder, "/"),
	)
	logger.Warn(message, "namespace", viewResource.Namespace, "name", viewResource.Name)
	if r.recorder != nil {
		r.recorder.Eventf(
			viewResource,
			nil,
			corev1.EventTypeWarning,
			string(util.ReasonDeprecatedFieldUsed),
			string(util.ActionSynchronization),
			message,
		)
	}
}

func (r *ViewReconciler) MapResourceToApiCalls(
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	logger logd.Logger,
) *ResourceToRequestsResult {
	itemName := preconditionChecksResult.k8sName

	viewUrl, viewOrigin := r.renderViewUrl(preconditionChecksResult, apiConfig.Endpoint, apiConfig.Dataset)
	dataset := apiConfig.Dataset

	var apiClientCall *ApiClientCall
	switch action {
	case upsertAction:
		viewDefinition, err := mapToViewDefinition(preconditionChecksResult.resource)
		if err != nil {
			conversionErr := fmt.Errorf("unable to convert the view to the Dash0 API format: %w", err)
			logger.Error(conversionErr, "error converting view")
			return NewResourceToRequestsResultSingleItemConversionError(apiConfig, itemName, conversionErr.Error())
		}
		apiClientCall = &ApiClientCall{
			Method: http.MethodPut,
			Url:    viewUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				updatedView, err := apiClient.UpdateView(ctx, viewOrigin, viewDefinition, &dataset)
				if err != nil {
					return "", err
				}
				if updatedView == nil {
					return "", errors.New("unexpected nil/empty response body")
				}
				return dash0apiclient.GetViewID(updatedView), nil
			},
		}
	case deleteAction:
		apiClientCall = &ApiClientCall{
			Method: http.MethodDelete,
			Url:    viewUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return "", apiClient.DeleteView(ctx, viewOrigin, &dataset)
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
		viewOrigin,
	)
}

// mapToViewDefinition converts the view resource to the typed view definition of the Dash0 API client. Fields that
// the Dash0 API does not define for views (for example metadata.namespace, status) are dropped.
func mapToViewDefinition(view map[string]any) (*dash0apiclient.ViewDefinition, error) {
	serializedView, err := json.Marshal(view)
	if err != nil {
		return nil, err
	}
	viewDefinition := &dash0apiclient.ViewDefinition{}
	if err = json.Unmarshal(serializedView, viewDefinition); err != nil {
		return nil, err
	}
	return viewDefinition, nil
}

func (r *ViewReconciler) renderViewUrl(
	preconditionChecksResult *preconditionValidationResult,
	endpoint string,
	dataset string,
) (string, string) {
	viewOrigin := fmt.Sprintf(
		// we deliberately use _ as the separator, since that is an illegal character in Kubernetes names. This avoids
		// any potential naming collisions (e.g. namespace="abc" & name="def-ghi" vs. namespace="abc-def" & name="ghi").
		"dash0-operator_%s_%s_%s_%s",
		r.pseudoClusterUid,
		datasetInOrigin(dataset),
		preconditionChecksResult.k8sNamespace,
		preconditionChecksResult.k8sName,
	)
	return fmt.Sprintf(
		"%sapi/views/%s?dataset=%s",
		endpoint,
		url.PathEscape(viewOrigin),
		url.QueryEscape(dataset),
	), viewOrigin
}

func (r *ViewReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	generation int64,
	syncResults synchronizationResults,
) {
	view := synchronizedResource.(*dash0v1alpha1.Dash0View)

	syncResults.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &view.Status.SynchronizationStatus,
			synchronizedAt:        &view.Status.SynchronizedAt,
			observedGeneration:    &view.Status.ObservedGeneration,
			validationIssues:      &view.Status.ValidationIssues,
		},
	)

	// result(s) per apiConfig
	viewSyncResults := make([]dash0v1alpha1.Dash0ViewSynchronizationResultPerEndpointAndDataset, 0,
		len(syncResults.resultsPerApiConfig))
	for _, res := range syncResults.resultsPerApiConfig {
		synchronizationStatus := dash0common.Dash0ApiResourceSynchronizationStatusFailed
		// for views there can be only one sync error per endpoint/dataset
		synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(res.resourceToRequestsResult)
		if synchronizationError == "" {
			// no error: mark this endpoint/dataset as successful (this also clears errors from previous attempts)
			synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		syncResultPerEndpointAndDataset := dash0v1alpha1.Dash0ViewSynchronizationResultPerEndpointAndDataset{
			SynchronizationStatus: synchronizationStatus,
			Dash0ApiEndpoint:      res.apiConfig.Endpoint,
			Dash0Dataset:          res.apiConfig.Dataset,
			SynchronizationError:  synchronizationError,
			HttpStatusCode:        httpStatusCode,
		}
		if len(res.successfullySynchronized) > 0 {
			// for views we only have at most one successful result per endpoint/dataset
			synchronized := res.successfullySynchronized[0]
			if synchronized.Labels.Id != "" {
				syncResultPerEndpointAndDataset.Dash0Id = synchronized.Labels.Id
			}
			if synchronized.Labels.Origin != "" {
				syncResultPerEndpointAndDataset.Dash0Origin = synchronized.Labels.Origin
			}
		}
		viewSyncResults = append(viewSyncResults, syncResultPerEndpointAndDataset)
	}
	view.Status.SynchronizationResults = viewSyncResults
}
