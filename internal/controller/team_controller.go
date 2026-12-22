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

type TeamReconciler struct {
	client.Client
	apiSyncController[*dash0dashv1alpha1.Dash0Team]
	pseudoClusterUid types.UID
	apiClientPool    *ApiClientPool
}

func NewTeamReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *TeamReconciler {
	r := &TeamReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(
		r,
		k8sClient,
		apiReader,
		leaderElectionAware,
		apiSyncControllerConfig[*dash0dashv1alpha1.Dash0Team]{
			newObject:          func() *dash0dashv1alpha1.Dash0Team { return &dash0dashv1alpha1.Dash0Team{} },
			newList:            func() client.ObjectList { return &dash0dashv1alpha1.Dash0TeamList{} },
			organizationScoped: true,
		},
	)
	return r
}

func (r *TeamReconciler) KindDisplayName() string {
	return "team"
}

func (r *TeamReconciler) ShortName() string {
	return "team"
}

func (r *TeamReconciler) Kind() string {
	return "Dash0Team"
}

func (r *TeamReconciler) ControllerName() string {
	return "dash0_team_controller"
}

func (r *TeamReconciler) MapResourceToApiCalls(
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	logger logd.Logger,
) *ResourceToRequestsResult {
	itemName := preconditionChecksResult.k8sName

	teamUrl, teamOrigin := r.renderTeamUrl(
		preconditionChecksResult,
		apiConfig.Endpoint,
	)

	var apiClientCall *ApiClientCall
	switch action {
	case upsertAction:
		// The API expects a TeamDefinitionV1Alpha1 envelope. The controller preserves the CR's metadata.name as the
		// technical name and passes spec.display and spec.members through unchanged. The server accepts emails in
		// spec.members and resolves them to internal IDs during reconciliation, so no client-side lookup is needed.
		teamDefinition, err := mapToTeamDefinition(preconditionChecksResult.resource, preconditionChecksResult.k8sName)
		if err != nil {
			logger.Error(err, "error converting team")
			return NewResourceToRequestsResultSingleItemConversionError(apiConfig, itemName, err.Error())
		}
		apiClientCall = &ApiClientCall{
			Method: http.MethodPut,
			Url:    teamUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				var existingMembers []dash0apiclient.MemberDefinition
				upsertedTeam, err := putUnlessUpToDate(
					apiObjectAccess[dash0apiclient.TeamDefinitionV1Alpha1]{
						get: func() (*dash0apiclient.TeamDefinitionV1Alpha1, error) {
							existing, err := apiClient.GetTeamWithAssets(ctx, teamOrigin)
							if err != nil {
								return nil, err
							}
							existingMembers = existing.Members
							return &existing.Team, nil
						},
						isUpToDate: func(existing *dash0apiclient.TeamDefinitionV1Alpha1) (bool, error) {
							return isTeamUpToDate(existing, existingMembers, teamDefinition), nil
						},
						put: func() (*dash0apiclient.TeamDefinitionV1Alpha1, error) {
							return apiClient.UpsertTeam(ctx, teamOrigin, teamDefinition)
						},
					},
					fmt.Sprintf("%s \"%s\"", r.ShortName(), itemName),
					logger,
				)
				if err != nil {
					return "", err
				}
				if upsertedTeam == nil {
					return "", errors.New("unexpected nil/empty response body")
				}
				return dash0apiclient.GetTeamID(upsertedTeam), nil
			},
		}
	case deleteAction:
		apiClientCall = &ApiClientCall{
			Method: http.MethodDelete,
			Url:    teamUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return "", apiClient.DeleteTeam(ctx, teamOrigin)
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
		teamOrigin,
	)
}

// mapToTeamDefinition converts the team resource to the typed team definition of the Dash0 API client. The resource
// is first projected into the API payload format (see prepareTeamApiPayload). Kubernetes labels and annotations are
// kept, the Dash0 API ignores all keys except the reserved dash0.com/* ones.
func mapToTeamDefinition(resource map[string]any, k8sName string) (*dash0apiclient.TeamDefinitionV1Alpha1, error) {
	prepareTeamApiPayload(resource, k8sName)
	serializedResource, err := json.Marshal(resource)
	if err != nil {
		return nil, err
	}
	teamDefinition := &dash0apiclient.TeamDefinitionV1Alpha1{}
	if err = json.Unmarshal(serializedResource, teamDefinition); err != nil {
		return nil, fmt.Errorf("unable to convert the team to the Dash0 API format: %w", err)
	}
	return teamDefinition, nil
}

// prepareTeamApiPayload projects the operator's CR shape into the TeamDefinitionV1Alpha1 envelope the Dash0
// API expects. cleanUpMetadata (called earlier via the shared precondition path) has already stripped
// managedFields, dash0.com/{id,dataset,source,version} labels, and the kubectl last-applied-configuration
// annotation. This helper adds team-specific projections and delegates the remaining Kubernetes-only field
// stripping to stripKubernetesOnlyMetadataFields (safe here because the resource map for teams comes from
// structToMap, i.e. a fresh copy — not the Unstructured backing map used by third-party controllers).
func prepareTeamApiPayload(resource map[string]any, k8sName string) {
	resource["kind"] = "Dash0Team"
	resource["apiVersion"] = "dash0.com/v1alpha1"

	stripKubernetesOnlyMetadataFields(resource)

	if metadataRaw, ok := resource["metadata"]; ok {
		if metadata, ok := metadataRaw.(map[string]any); ok {
			metadata["name"] = k8sName
		}
	}
	delete(resource, "status")
}

// renderTeamUrl builds the URL and origin for team API requests. Teams are organization-scoped, so the
// origin omits the dataset segment (matching notification channels) and the URL has no dataset query
// parameter.
func (r *TeamReconciler) renderTeamUrl(
	preconditionChecksResult *preconditionValidationResult,
	endpoint string,
) (string, string) {
	teamOrigin := fmt.Sprintf(
		// we deliberately use _ as the separator, since that is an illegal character in Kubernetes names. This avoids
		// any potential naming collisions (e.g. namespace="abc" & name="def-ghi" vs. namespace="abc-def" & name="ghi").
		"dash0-operator_%s_%s_%s",
		r.pseudoClusterUid,
		preconditionChecksResult.k8sNamespace,
		preconditionChecksResult.k8sName,
	)
	return fmt.Sprintf(
		"%sapi/teams/%s",
		endpoint,
		url.PathEscape(teamOrigin),
	), teamOrigin
}

func (r *TeamReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	generation int64,
	syncResults synchronizationResults,
) {
	team := synchronizedResource.(*dash0dashv1alpha1.Dash0Team)

	syncResults.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &team.Status.SynchronizationStatus,
			synchronizedAt:        &team.Status.SynchronizedAt,
			observedGeneration:    &team.Status.ObservedGeneration,
			validationIssues:      &team.Status.ValidationIssues,
		},
	)

	// result(s) per apiConfig
	teamSyncResults := make(
		[]dash0dashv1alpha1.Dash0TeamSynchronizationResultPerEndpointAndDataset,
		0,
		len(syncResults.resultsPerApiConfig),
	)
	for _, res := range syncResults.resultsPerApiConfig {
		synchronizationStatus := dash0common.Dash0ApiResourceSynchronizationStatusFailed
		// for teams there can be only one sync error per endpoint
		synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(res.resourceToRequestsResult)
		if synchronizationError == "" {
			// no error: mark this endpoint as successful (this also clears errors from previous attempts)
			synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		syncResultPerEndpoint := dash0dashv1alpha1.Dash0TeamSynchronizationResultPerEndpointAndDataset{
			SynchronizationStatus: synchronizationStatus,
			Dash0ApiEndpoint:      res.apiConfig.Endpoint,
			SynchronizationError:  synchronizationError,
			HttpStatusCode:        httpStatusCode,
		}
		if len(res.successfullySynchronized) > 0 {
			// for teams we only have at most one successful result per endpoint
			synchronized := res.successfullySynchronized[0]
			if synchronized.Labels.Id != "" {
				syncResultPerEndpoint.Dash0Id = synchronized.Labels.Id
			}
			if synchronized.Labels.Origin != "" {
				syncResultPerEndpoint.Dash0Origin = synchronized.Labels.Origin
			}
		}
		teamSyncResults = append(teamSyncResults, syncResultPerEndpoint)
	}
	team.Status.SynchronizationResults = teamSyncResults
}
