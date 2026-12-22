// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

type NotificationChannelReconciler struct {
	client.Client
	apiSyncController[*dash0v1beta1.Dash0NotificationChannel]
	pseudoClusterUid types.UID
	apiClientPool    *ApiClientPool
}

func NewNotificationChannelReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *NotificationChannelReconciler {
	r := &NotificationChannelReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(
		r,
		k8sClient,
		apiReader,
		leaderElectionAware,
		apiSyncControllerConfig[*dash0v1beta1.Dash0NotificationChannel]{
			newObject:          func() *dash0v1beta1.Dash0NotificationChannel { return &dash0v1beta1.Dash0NotificationChannel{} },
			newList:            func() client.ObjectList { return &dash0v1beta1.Dash0NotificationChannelList{} },
			organizationScoped: true,
		},
	)
	return r
}

func (r *NotificationChannelReconciler) KindDisplayName() string {
	return "notification channel"
}

func (r *NotificationChannelReconciler) ShortName() string {
	return "notification-channel"
}

func (r *NotificationChannelReconciler) Kind() string {
	return "Dash0NotificationChannel"
}

func (r *NotificationChannelReconciler) ControllerName() string {
	return "dash0_notification_channel_controller"
}

func (r *NotificationChannelReconciler) MapResourceToApiCalls(
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	logger logd.Logger,
) *ResourceToRequestsResult {
	itemName := preconditionChecksResult.k8sName

	notificationChannelUrl, notificationChannelOrigin := r.renderNotificationChannelUrl(
		preconditionChecksResult,
		apiConfig.Endpoint,
	)

	var apiClientCall *ApiClientCall
	switch action {
	case upsertAction:
		notificationChannelDefinition, err := mapToNotificationChannelDefinition(preconditionChecksResult.resource)
		if err != nil {
			conversionErr := fmt.Errorf("unable to convert the notification channel to the Dash0 API format: %w", err)
			logger.Error(conversionErr, "error converting notification channel")
			return NewResourceToRequestsResultSingleItemConversionError(apiConfig, itemName, conversionErr.Error())
		}
		apiClientCall = &ApiClientCall{
			Method: http.MethodPut,
			Url:    notificationChannelUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				updatedNotificationChannel, err := putUnlessUpToDate(
					apiObjectAccess[dash0apiclient.NotificationChannelDefinition]{
						get: func() (*dash0apiclient.NotificationChannelDefinition, error) {
							return apiClient.GetNotificationChannel(ctx, notificationChannelOrigin)
						},
						isUpToDate: func(existing *dash0apiclient.NotificationChannelDefinition) (bool, error) {
							return isNotificationChannelUpToDate(existing, notificationChannelDefinition)
						},
						put: func() (*dash0apiclient.NotificationChannelDefinition, error) {
							return apiClient.UpdateNotificationChannel(
								ctx,
								notificationChannelOrigin,
								notificationChannelDefinition,
							)
						},
					},
					fmt.Sprintf("%s \"%s\"", r.ShortName(), itemName),
					logger,
				)
				if err != nil {
					return "", err
				}
				if updatedNotificationChannel == nil {
					return "", errors.New("unexpected nil/empty response body")
				}
				return dash0apiclient.GetNotificationChannelID(updatedNotificationChannel), nil
			},
		}
	case deleteAction:
		apiClientCall = &ApiClientCall{
			Method: http.MethodDelete,
			Url:    notificationChannelUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return "", apiClient.DeleteNotificationChannel(ctx, notificationChannelOrigin)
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
		notificationChannelOrigin,
	)
}

// mapToNotificationChannelDefinition converts the notification channel resource to the typed notification channel
// definition of the Dash0 API client. The resource is first transformed into the API payload format (see
// prepareNotificationChannelApiPayload). Fields that the Dash0 API does not define for notification channels (for
// example metadata.namespace, status, Kubernetes labels and annotations) are dropped.
func mapToNotificationChannelDefinition(
	resource map[string]any,
) (*dash0apiclient.NotificationChannelDefinition, error) {
	prepareNotificationChannelApiPayload(resource)
	serializedResource, err := json.Marshal(resource)
	if err != nil {
		return nil, err
	}
	notificationChannelDefinition := &dash0apiclient.NotificationChannelDefinition{}
	if err = json.Unmarshal(serializedResource, notificationChannelDefinition); err != nil {
		return nil, err
	}
	return notificationChannelDefinition, nil
}

// prepareNotificationChannelApiPayload transforms the Kubernetes CRD resource map into the format expected by the
// Dash0 notification channel API:
//  1. Moves spec.display.name → metadata.name (the API expects the display name there, but Kubernetes metadata.name
//     is restricted to DNS-compatible strings).
//  2. Assembles the type-specific config field (e.g. spec.slackConfig) into spec.config and removes the CRD-specific
//     fields that the API does not understand.
func prepareNotificationChannelApiPayload(resource map[string]any) {
	specRaw, ok := resource["spec"]
	if !ok {
		return
	}
	spec, ok := specRaw.(map[string]any)
	if !ok {
		return
	}

	// 1. Move display name into metadata.name
	if displayRaw, ok := spec["display"]; ok {
		if display, ok := displayRaw.(map[string]any); ok {
			if displayName, ok := display["name"].(string); ok && displayName != "" {
				if metadataRaw, ok := resource["metadata"]; ok {
					if metadata, ok := metadataRaw.(map[string]any); ok {
						metadata["name"] = displayName
					}
				}
			}
		}
		delete(spec, "display")
	}

	// 2. Find the type-specific config and set it as spec.config.
	configFieldNames := []string{
		"slackConfig",
		"slackBotConfig",
		"emailV2Config",
		"webhookConfig",
		"incidentioConfig",
		"opsgenieConfig",
		"pagerdutyConfig",
		"teamsWebhookConfig",
		"discordWebhookConfig",
		"googleChatWebhookConfig",
		"ilertConfig",
		"allQuietConfig",
		"mattermostWebhookConfig",
	}
	for _, fieldName := range configFieldNames {
		if configValue, exists := spec[fieldName]; exists && configValue != nil {
			spec["config"] = configValue
			delete(spec, fieldName)
			break
		}
	}
}

// renderNotificationChannelUrl builds the URL and origin for notification channel API requests.
// Notification channels are organization-level, so the origin omits the dataset segment and the URL has no dataset
// query parameter.
func (r *NotificationChannelReconciler) renderNotificationChannelUrl(
	preconditionChecksResult *preconditionValidationResult,
	endpoint string,
) (string, string) {
	notificationChannelOrigin := fmt.Sprintf(
		// we deliberately use _ as the separator, since that is an illegal character in Kubernetes names. This avoids
		// any potential naming collisions (e.g. namespace="abc" & name="def-ghi" vs. namespace="abc-def" & name="ghi").
		"dash0-operator_%s_%s_%s",
		r.pseudoClusterUid,
		preconditionChecksResult.k8sNamespace,
		preconditionChecksResult.k8sName,
	)
	return fmt.Sprintf(
		"%sapi/notification-channels/%s",
		endpoint,
		notificationChannelOrigin,
	), notificationChannelOrigin
}

func (r *NotificationChannelReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	generation int64,
	syncResults synchronizationResults,
) {
	notificationChannel := synchronizedResource.(*dash0v1beta1.Dash0NotificationChannel)

	syncResults.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &notificationChannel.Status.SynchronizationStatus,
			synchronizedAt:        &notificationChannel.Status.SynchronizedAt,
			observedGeneration:    &notificationChannel.Status.ObservedGeneration,
			validationIssues:      &notificationChannel.Status.ValidationIssues,
		},
	)

	// result(s) per apiConfig
	ncSyncResults := make(
		[]dash0v1beta1.Dash0NotificationChannelSynchronizationResultPerEndpointAndDataset,
		0,
		len(syncResults.resultsPerApiConfig),
	)
	for _, res := range syncResults.resultsPerApiConfig {
		synchronizationStatus := dash0common.Dash0ApiResourceSynchronizationStatusFailed
		// for notification channels there can be only one sync error per endpoint
		synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(res.resourceToRequestsResult)
		if synchronizationError == "" {
			// no error: mark this endpoint as successful (this also clears errors from previous attempts)
			synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		syncResultPerEndpoint := dash0v1beta1.Dash0NotificationChannelSynchronizationResultPerEndpointAndDataset{
			SynchronizationStatus: synchronizationStatus,
			Dash0ApiEndpoint:      res.apiConfig.Endpoint,
			SynchronizationError:  synchronizationError,
			HttpStatusCode:        httpStatusCode,
		}
		if len(res.successfullySynchronized) > 0 {
			// for notification channels we only have at most one successful result per endpoint
			synchronized := res.successfullySynchronized[0]
			if synchronized.Labels.Id != "" {
				syncResultPerEndpoint.Dash0Id = synchronized.Labels.Id
			}
			if synchronized.Labels.Origin != "" {
				syncResultPerEndpoint.Dash0Origin = synchronized.Labels.Origin
			}
		}
		ncSyncResults = append(ncSyncResults, syncResultPerEndpoint)
	}
	notificationChannel.Status.SynchronizationResults = ncSyncResults
}
