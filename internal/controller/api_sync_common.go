// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/resources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8sretry "k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type ApiConfig struct {
	Endpoint string
	Dataset  string
	Token    string
}

// ValidatedApiConfigAndToken ensures a complete API sync config where all fields have been validated, correctly
// formatted and (for optional values) defaults have been applied.
type ValidatedApiConfigAndToken struct {
	ApiConfig
}

func NewValidatedApiConfigAndToken(endpoint string, dataset string, token string) *ValidatedApiConfigAndToken {
	if !strings.HasSuffix(endpoint, "/") {
		endpoint = endpoint + "/"
	}
	if dataset == "" {
		dataset = util.DatasetDefault
	}
	return &ValidatedApiConfigAndToken{
		ApiConfig: ApiConfig{
			Endpoint: endpoint,
			Dataset:  dataset,
			Token:    token,
		},
	}
}

type ApiClient interface {
	SetDefaultApiConfigs(context.Context, []ApiConfig, logd.Logger)
	RemoveDefaultApiConfigs(context.Context, logd.Logger)
}

type NamespacedApiClient interface {
	SetNamespacedApiConfigs(context.Context, string, []ApiConfig, logd.Logger)
	RemoveNamespacedApiConfigs(context.Context, string, logd.Logger)
	SetSynchronizationEnabled(context.Context, string, *dash0v1beta1.Dash0Monitoring, logd.Logger)
	RemoveSynchronizationEnabled(string)
}

// preconditionErrorItemName is the item name under which an error is recorded that affects all items of a resource.
const preconditionErrorItemName = "*"

type ResourceToRequestsResult struct {
	ApiConfig ApiConfig
	// the number of alerting rules in this resource (only relevant for PrometheusRule resources)
	AlertingRulesTotal int
	// the number of recording rules in this resource (only relevant for PrometheusRule resources)
	RecordingRulesTotal int
	// the number of orphan delete requests (rules removed from the resource but still present in the Dash0 API)
	OrphanDeletesTotal int
	// the request objects for which the conversion was successful
	ApiRequests []WrappedApiRequest
	// only set for resource types with a one-to-many relationship between Kubernetes resources and Dash0 entities,
	// contains a list of all Dash0 origins produced by this Kubernetes resource for this ApiConfig
	OriginsInResource []ApiObjectOrigin
	// synchronization errors that occurred during the conversion - if there is a synchronization error for a resource,
	// ApiRequests must not contain a request for the associated resource
	SynchronizationErrors map[string]string
	// SynchronizationErrorStatusCodes maps an item name (the same keys as in SynchronizationErrors) to the HTTP status
	// code that the Dash0 API returned for the failed synchronization attempt of that item, if the failure was caused
	// by an unexpected HTTP response. The status code is 0 for transport-level errors (network errors, timeouts, or
	// errors that occurred before an HTTP request was even sent) where no HTTP response was received, and 400 for
	// resources that cannot be converted to the Dash0 API format. This is used to decide whether a failed
	// synchronization should be retried (see SynchronizationRetryRunnable).
	SynchronizationErrorStatusCodes map[string]int
	// validation issues that occurred while preparing the request
	ValidationIssues map[string][]string
}

func NewResourceToRequestsResult(
	apiConfig ApiConfig,
	apiRequests []WrappedApiRequest,
	origins []ApiObjectOrigin,
	validationIssues map[string][]string,
	synchronizationErrors map[string]string,
) *ResourceToRequestsResult {
	return &ResourceToRequestsResult{
		ApiConfig:             apiConfig,
		ApiRequests:           apiRequests,
		OriginsInResource:     origins,
		ValidationIssues:      validationIssues,
		SynchronizationErrors: synchronizationErrors,
	}
}

// NewResourceToRequestsResultSingleItemApiClientCall creates a result with a single call via the Dash0 API client.
func NewResourceToRequestsResultSingleItemApiClientCall(
	apiConfig ApiConfig,
	apiClientCall *ApiClientCall,
	itemName string,
	origin string,
) *ResourceToRequestsResult {
	return NewResourceToRequestsResult(
		apiConfig,
		[]WrappedApiRequest{
			{
				ApiClientCall: apiClientCall,
				ItemName:      itemName,
				Origin:        origin,
			},
		},
		nil,
		nil,
		nil,
	)
}

func NewResourceToRequestsResultSingleItemValidationIssue(
	apiConfig ApiConfig,
	itemName string,
	issue string,
) *ResourceToRequestsResult {
	return NewResourceToRequestsResult(
		apiConfig,
		nil,
		nil,
		map[string][]string{
			itemName: {issue},
		},
		nil,
	)
}

func NewResourceToRequestsResultSingleItemError(
	apiConfig ApiConfig,
	itemName string,
	errorMessage string,
) *ResourceToRequestsResult {
	return NewResourceToRequestsResult(apiConfig, nil, nil, nil, map[string]string{itemName: errorMessage})
}

// NewResourceToRequestsResultSingleItemConversionError creates a result with a synchronization error for a resource that
// cannot be converted to the Dash0 API format. The error is recorded with status code 400, since retrying will not fix
// an invalid resource.
func NewResourceToRequestsResultSingleItemConversionError(
	apiConfig ApiConfig,
	itemName string,
	errorMessage string,
) *ResourceToRequestsResult {
	result := NewResourceToRequestsResultSingleItemError(apiConfig, itemName, errorMessage)
	result.SynchronizationErrorStatusCodes = map[string]int{itemName: http.StatusBadRequest}
	return result
}

func NewResourceToRequestsResultPreconditionError(apiConfig ApiConfig, errorMessage string) *ResourceToRequestsResult {
	return NewResourceToRequestsResult(
		apiConfig,
		nil,
		nil,
		nil,
		map[string]string{preconditionErrorItemName: errorMessage},
	)
}

func (m *ResourceToRequestsResult) IsNoOp() bool {
	return len(m.ApiRequests) == 0 &&
		len(m.ValidationIssues) == 0 &&
		len(m.SynchronizationErrors) == 0
}

func (m *ResourceToRequestsResult) HasNoErrorsAndNoIssues() bool {
	return len(m.ValidationIssues) == 0 && len(m.SynchronizationErrors) == 0
}

// TotalProcessed returns the total number of items processed, that is, update attempts (including failed attempts due to
// validation issues or synchronization errors), plus deleted orphans (only relevant for 1-to-many resource types like
// PrometheusRules).
func (m *ResourceToRequestsResult) TotalProcessed() int {
	return len(m.ApiRequests) + len(m.ValidationIssues) + len(m.SynchronizationErrors)
}

// ApiSyncReconciler is the common interface for reconcilers that synchonize their Kubernetes resources to the Dash0
// API. This can either be resource types owned by the Dash0 operator (like Dash0SyntheticCheck), which then also
// implement the OwnedResourceReconciler interface, or third-party resource types (like PrometheusRule or
// PersesDashboard), which implement the ThirdPartyResourceReconciler interface.
type ApiSyncReconciler interface {
	KindDisplayName() string
	ShortName() string
	// Kind returns the Kubernetes kind of the synchronized resource type, for example PrometheusRule or Dash0View.
	Kind() string
	GetDefaultApiConfigs() []ApiConfig
	GetNamespacedApiConfigs(string) ([]ApiConfig, bool)
	ControllerName() string
	K8sClient() client.Client

	// MapResourceToApiCalls converts a Kubernetes resource object to a list of calls to the Dash0 API via the Dash0
	// API client (see ApiClientCall). It returns:
	// - the total number of eligible items in the Kubernetes resource,
	// - the request objects for which the conversion was successful,
	// - validation issues for items that were invalid and
	// - synchronization errors that occurred during the conversion.
	MapResourceToApiCalls(*preconditionValidationResult, ApiConfig, apiAction, logd.Logger) *ResourceToRequestsResult
}

// OwnedResourceReconciler extends the ApiSyncReconciler interface with methods that are specific to resource types
// owned by the Dash0 operator (like Dash0SyntheticCheck, Dash0View).
type OwnedResourceReconciler interface {
	ApiSyncReconciler

	// ApplySynchronizationResultToStatus writes the result of a synchronization attempt of the given generation of the
	// resource to the in-memory status of the Kubernetes resource that has been synchronized. It does not update the
	// resource in the cluster, see writeOwnedResourceStatus. This is only supported for resource types owned by the
	// Dash0 operator, not for third-party resource types.
	ApplySynchronizationResultToStatus(
		ownedResource client.Object,
		generation int64,
		syncResults synchronizationResults,
	)

	// ApiReader returns a reader that reads directly from the Kubernetes API server, bypassing the cache.
	ApiReader() client.Reader
}

// WrappedApiRequest bundles a call via the Dash0 API client (ApiClientCall) with additional metadata.
type WrappedApiRequest struct {
	ApiClientCall *ApiClientCall
	ItemName      string
	Origin        string
	// ObjectType is the type of the Dash0 API object the request is sent for, see ApiObjectOrigin.
	ObjectType string
}

// ApiObjectOrigin identifies a Dash0 API object by its origin and its type. The type is only set for Kubernetes
// resource types that are synchronized to more than one Dash0 API (a PrometheusRule produces check rules and recording
// rules), since objects of different types can have the same origin. It is empty for resource types that are
// synchronized to a single Dash0 API.
type ApiObjectOrigin struct {
	ObjectType string
	Origin     string
}

// ApiClientCall is a deferred call to the Dash0 API via the Dash0 API client. Method and Url describe the HTTP request
// the call will issue, they are used for logging and error messages, and to tell DELETE calls apart from upserts.
type ApiClientCall struct {
	Method string
	Url    string
	// Execute performs the call and returns the Dash0 id of the synchronized object, if available.
	Execute func(ctx context.Context) (string, error)
}

func (r *WrappedApiRequest) method() string {
	return r.ApiClientCall.Method
}

func (r *WrappedApiRequest) url() string {
	return r.ApiClientCall.Url
}

func (r *WrappedApiRequest) apiObjectOrigin() ApiObjectOrigin {
	return ApiObjectOrigin{ObjectType: r.ObjectType, Origin: r.Origin}
}

type Dash0ApiObjectLabels struct {
	Id     string
	Origin string
}

type SuccessfulSynchronizationResult struct {
	ItemName string
	Labels   Dash0ApiObjectLabels
}

type apiAction int

const (
	upsertAction apiAction = iota
	deleteAction
)

type preconditionValidationResult struct {
	// synchronizeResource = false means no sync action whatsoever will happen for this resource, usually because a
	// precondition for synchronizing resources is not met (no API token etc.)
	synchronizeResource bool

	// preconditionFailure is set when synchronizeResource is false because a precondition failed, although the
	// resource should be synchronized (as opposed to synchronization not being configured).
	preconditionFailure apiSyncPreconditionFailure

	// notSynchronizedReason explains why the resource will not be synchronized when synchronizeResource is false
	// because synchronization is not configured, a precondition is not met, or the resource could not be processed.
	notSynchronizedReason string

	// apiConfigUnavailable is true when the only reason for notSynchronizedReason is that no Dash0 API config is
	// available (yet), for example while the operator starts. A skipped synchronization for this reason does not
	// overwrite a status that already reports a synchronization of the current generation.
	apiConfigUnavailable bool

	// typeIndependentValidationIssues lists violations of the requirements that every synchronized resource has to fulfill,
	// independent of its type (see validateTypeIndependentRequirements). They are checked together with the
	// preconditions because they are the same for all resource types, but unlike notSynchronizedReason they describe a
	// problem with the resource itself.
	typeIndependentValidationIssues []string

	// syncDisabledViaLabel = false means that the resource has the label dash0.com/enable=false set; this will turn
	// any create/update event for the object into a delete request (for most purposes it would be enough to ignore
	// resources with that label, but when a resource has been synchronized earlier, and then the dash0.com/enable=false
	// is added after the fact, we need to delete the object in Dash0 to get back into a consistent state)
	syncDisabledViaLabel bool

	// resource is the Kubernetes resource that is being reconciled, as a map
	resource map[string]any

	// monitoringResource is the Dash0 monitoring resource that was found in the same namespace as the resource
	monitoringResource *dash0v1beta1.Dash0Monitoring
	// validatedApiConfigs are the validated and standardized API configs containing the endpoint, dataset and token
	validatedApiConfigs []ValidatedApiConfigAndToken

	// k8sNamespace is Kubernetes namespace in which the Dash0 API resource has been found
	k8sNamespace string

	// k8sNamespace is Kubernetes name of the Dash0 API resource
	k8sName string
}

type synchronizationResults struct {
	alertingRulesTotal  int
	recordingRulesTotal int
	orphanDeletesTotal  int
	validationIssues    map[string][]string
	resultsPerApiConfig []synchronizationResultPerApiConfig
	isDeletion          bool

	// notSynchronizedReason is set when the resource has not been synchronized because synchronization is not
	// configured for it, a precondition is not met or the resource could not be processed. Only used for resource types
	// owned by the operator.
	notSynchronizedReason string

	// typeIndependentValidationIssues is set when the resource has not been synchronized because it violates the
	// requirements that every synchronized resource has to fulfill, independent of its type (see
	// validateTypeIndependentRequirements). Only used for resource types owned by the operator.
	typeIndependentValidationIssues []string
}

// ownedResourceCommonStatus holds pointers to the status fields that all resource types owned by the operator have in
// common.
type ownedResourceCommonStatus struct {
	synchronizationStatus        *dash0common.Dash0ApiResourceSynchronizationStatus
	synchronizedAt               **metav1.Time
	observedGeneration           *int64
	synchronizationSkippedReason *string
	validationIssues             *[]string
}

// writeCommonStatus sets the status fields that all resource types owned by the operator have in common, and reports
// whether the synchronization results per endpoint and dataset need to be replaced. That is only the case when the
// resource has actually been synchronized; when the synchronization has been skipped, the results and the timestamp of
// the most recent synchronization are kept.
//
// status.validationIssues only lists the type-independent validation issues. Type-specific validation issues reported
// by MapResourceToApiCalls (synchronizationResults.validationIssues) are not written to the status; an owned resource
// type that adds such validation needs to write them as well.
func (s *synchronizationResults) writeCommonStatus(generation int64, status ownedResourceCommonStatus) bool {
	*status.observedGeneration = generation
	switch {
	case s.notSynchronizedReason != "":
		*status.synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized
		*status.synchronizationSkippedReason = s.notSynchronizedReason
		*status.validationIssues = nil
		return false
	case len(s.typeIndependentValidationIssues) > 0:
		*status.synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusFailed
		*status.synchronizationSkippedReason = ""
		*status.validationIssues = s.typeIndependentValidationIssues
		return false
	default:
		*status.synchronizationStatus = s.resourceSyncStatus()
		*status.synchronizationSkippedReason = ""
		*status.validationIssues = nil
		*status.synchronizedAt = &metav1.Time{Time: time.Now()}
		return true
	}
}

func (s *synchronizationResults) totalProcessed() int {
	return s.alertingRulesTotal + s.recordingRulesTotal + s.orphanDeletesTotal +
		len(s.validationIssues)
}

func (s *synchronizationResults) allSynchronizationErrors() []map[string]string {
	if s == nil {
		return nil
	}
	var allSyncErrors []map[string]string
	for _, resultsPerApiConfig := range s.resultsPerApiConfig {
		allSyncErrors = append(allSyncErrors, resultsPerApiConfig.resourceToRequestsResult.SynchronizationErrors)
	}
	return allSyncErrors
}

func (s *synchronizationResults) resourceSyncStatus() dash0common.Dash0ApiResourceSynchronizationStatus {
	var hasError, hasSuccess bool

	for _, resultPerApiConfig := range s.resultsPerApiConfig {
		if len(resultPerApiConfig.successfullySynchronized) > 0 {
			hasSuccess = true
		}
		if len(resultPerApiConfig.resourceToRequestsResult.SynchronizationErrors) > 0 {
			hasError = true
		}
	}

	if hasSuccess && (hasError || len(s.validationIssues) > 0) {
		return dash0common.Dash0ApiResourceSynchronizationStatusPartiallySuccessful
	} else if hasSuccess {
		return dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
	} else {
		return dash0common.Dash0ApiResourceSynchronizationStatusFailed
	}
}

type synchronizationResultPerApiConfig struct {
	apiConfig                ApiConfig
	successfullySynchronized []SuccessfulSynchronizationResult
	resourceToRequestsResult *ResourceToRequestsResult
}

// firstSynchronizationErrorAndStatusCode returns the first synchronization error message and its associated HTTP status
// code across all configured API endpoints, for resource types that have at most one synchronization error per API
// config (all resource types owned by the operator, as well as Perses dashboards). It returns ("", 0) if the
// synchronization for the given result did not produce an error. The HTTP status code is 0 for transport-level errors
// (network errors, timeouts) where no HTTP response was received.
func firstSynchronizationErrorAndStatusCode(result *ResourceToRequestsResult) (string, int) {
	if len(result.SynchronizationErrors) == 0 {
		return "", 0
	}
	itemName := slices.Collect(maps.Keys(result.SynchronizationErrors))[0]
	return result.SynchronizationErrors[itemName], result.SynchronizationErrorStatusCodes[itemName]
}

// synchronizeViaApiAndUpdateStatus synchronizes the given dash0ApiResource to the Dash0 API. It either upserts or
// deletes the corresponding Dash0 API object(s), depending on the action. For upserts it
// then writes the synchronization result to the status of the resource.
//
// The synchronization is executed for every validated API config (preconditionChecksResult.validatedApiConfigs).
//
// This function is used for Dash0 resource types (Dash0View etc.), and it delegates to
// synchronizeViaApiAndUpdateStatusWithOriginsInNamespace. Third-party resource types (PersesDashboard,
// PrometheusRule) use synchronizeViaApiAndUpdateStatusWithOriginsInNamespace directly.
//
// Pass a pointer of the corresponding Dash0 type as ownedResource.
func synchronizeViaApiAndUpdateStatus(
	ctx context.Context,
	apiSyncReconciler ApiSyncReconciler,
	dash0ApiResource *unstructured.Unstructured,
	ownedResource client.Object,
	action apiAction,
	logger logd.Logger,
) {
	synchronizeViaApiAndUpdateStatusWithOriginsInNamespace(
		ctx,
		apiSyncReconciler,
		dash0ApiResource,
		ownedResource,
		action,
		nil,
		logger,
	)
}

// synchronizeViaApiAndUpdateStatusWithOriginsInNamespace synchronizes the given dash0ApiResource to the Dash0 API.
// It either upserts or deletes the corresponding Dash0 API object(s), depending on the action.
//
// The synchronization is executed for every validated API config (preconditionChecksResult.validatedApiConfigs).
//
// This function is used for Dash0 resource types (Dash0View etc., via synchronizeViaApiAndUpdateStatus), and for
// third-party resource types.
//
// For third-party resource types, the origins of the Dash0 API objects that already exist for the Kubernetes resource
// are used to decide which DELETE requests need to be sent to remove stale API objects.
// synchronizeViaApiAndUpdateStatusWithOriginsInNamespace can either work from a previously fetched list (passed as
// originsInNamespace), or fetch the origins on demand (when originsInNamespace is nil).
//
// For Dash0 resource types (Dash0View etc.), pass a pointer of the corresponding type as ownedResource. For
// third-party resource types (PersesDashboard, PrometheusRule) pass nil for ownedResource.
func synchronizeViaApiAndUpdateStatusWithOriginsInNamespace(
	ctx context.Context,
	apiSyncReconciler ApiSyncReconciler,
	dash0ApiResource *unstructured.Unstructured,
	ownedResource client.Object,
	action apiAction,
	originsInNamespace *existingOriginsInNamespace,
	logger logd.Logger,
) {
	preconditionChecksResult := validatePreconditionsAndPreprocess(
		ctx,
		apiSyncReconciler,
		dash0ApiResource,
		logger,
	)
	syncKey := newApiSyncResourceKey(apiSyncReconciler, dash0ApiResource.GetNamespace(), dash0ApiResource.GetName())
	if !preconditionChecksResult.synchronizeResource {
		if preconditionChecksResult.preconditionFailure != "" && action != deleteAction {
			recordApiSyncPreconditionFailure(ctx, syncKey, action, preconditionChecksResult.preconditionFailure)
		} else {
			apiSyncFailures.delete(syncKey)
		}
		if action != deleteAction {
			writeSkippedSynchronizationResult(ctx, apiSyncReconciler, ownedResource, preconditionChecksResult, logger)
		}
		return
	}

	resourceHasBeenDeleted := action == deleteAction

	if preconditionChecksResult.syncDisabledViaLabel {
		// The resource has the label dash0.com/enable=false set; thus we override the API action unconditionally with
		// delete, that is, we ask MapResourceToApiCalls to create HTTP DELETE requests. For most purposes it would
		// be enough to ignore resources with that label entirely and issue no HTTP requests, but when a resource has
		// been synchronized earlier, and then the dash0.com/enable=false is added after the fact, we need to delete the
		// object in Dash0 to get back into a consistent state.
		action = deleteAction
	}

	var synchronizationResultsPerApiConfig []synchronizationResultPerApiConfig
	var syncFailures []apiSyncFailure

	for _, validatedApiConfig := range preconditionChecksResult.validatedApiConfigs {
		existingOriginsFromApi, existingOriginsAreKnown, err := fetchExistingOriginsForResource(
			ctx,
			apiSyncReconciler,
			preconditionChecksResult,
			validatedApiConfig.ApiConfig,
			action,
			originsInNamespace,
			logger,
		)
		// If fetching the existing origins fails for a resource that has been deleted in Kubernetes, the DELETE requests
		// are sent without knowing which objects exist, since no later resync will revisit the resource. For an upsert,
		// the objects are still created or updated, only deleting objects that have been removed from the resource is
		// skipped; the fetch error is recorded below, so that the synchronization is retried.
		if err != nil && !resourceHasBeenDeleted && action != upsertAction {
			// The error has already been logged in fetchExistingOriginsForResource. Record the failure for this config
			// and continue with the remaining configs. Without knowing which objects exist, no DELETE requests are sent.
			// This is only relevant for third-party resource types which support fetching existing origins, not for Dash0
			// types.
			requestResult := NewResourceToRequestsResultPreconditionError(validatedApiConfig.ApiConfig, err.Error())
			requestResult.SynchronizationErrorStatusCodes = map[string]int{
				preconditionErrorItemName: httpStatusCodeFromError(err),
			}
			if syncFailure := recordApiSyncResult(
				ctx, syncKey, validatedApiConfig.ApiConfig, action, requestResult, 0,
			); syncFailure != nil {
				syncFailures = append(syncFailures, *syncFailure)
			}
			synchronizationResultsPerApiConfig = append(
				synchronizationResultsPerApiConfig, synchronizationResultPerApiConfig{
					apiConfig:                validatedApiConfig.ApiConfig,
					successfullySynchronized: nil,
					resourceToRequestsResult: requestResult,
				},
			)
			continue
		}

		resourceToRequestsResult := apiSyncReconciler.MapResourceToApiCalls(
			preconditionChecksResult,
			validatedApiConfig.ApiConfig,
			action,
			logger,
		)
		if err != nil && action == upsertAction {
			if resourceToRequestsResult.SynchronizationErrors == nil {
				resourceToRequestsResult.SynchronizationErrors = make(map[string]string)
			}
			if resourceToRequestsResult.SynchronizationErrorStatusCodes == nil {
				resourceToRequestsResult.SynchronizationErrorStatusCodes = make(map[string]int)
			}
			if _, exists := resourceToRequestsResult.SynchronizationErrors[preconditionErrorItemName]; !exists {
				resourceToRequestsResult.SynchronizationErrors[preconditionErrorItemName] = err.Error()
				resourceToRequestsResult.SynchronizationErrorStatusCodes[preconditionErrorItemName] =
					httpStatusCodeFromError(err)
			}
		}

		if existingOriginsAreKnown {
			if action == deleteAction {
				removeDeleteRequestsForObjectsThatDoNotExist(existingOriginsFromApi, resourceToRequestsResult)
			}
			addDeleteRequestsForObjectsThatHaveBeenDeletedInTheKubernetesResource(
				apiSyncReconciler,
				validatedApiConfig.ApiConfig,
				existingOriginsFromApi,
				resourceToRequestsResult,
			)
		}
		if action == deleteAction && resourceToRequestsResult.IsNoOp() {
			logger.Info(
				fmt.Sprintf(
					"%s %s/%s: no %s from this resource exists in %s (%s), nothing to delete.",
					apiSyncReconciler.KindDisplayName(),
					dash0ApiResource.GetNamespace(),
					dash0ApiResource.GetName(),
					apiSyncReconciler.ShortName(),
					validatedApiConfig.Endpoint,
					validatedApiConfig.Dataset,
				),
			)
		} else if resourceToRequestsResult.IsNoOp() {
			logger.Info(
				fmt.Sprintf(
					"%s %s/%s did not contain any %s, skipping.",
					apiSyncReconciler.KindDisplayName(),
					dash0ApiResource.GetNamespace(),
					dash0ApiResource.GetName(),
					apiSyncReconciler.ShortName(),
				),
			)
		}

		var successfullySynchronized []SuccessfulSynchronizationResult
		var httpErrors map[string]string
		var httpErrorStatusCodes map[string]int
		if len(resourceToRequestsResult.ApiRequests) > 0 {
			successfullySynchronized, httpErrors, httpErrorStatusCodes =
				executeAllApiCalls(ctx, apiSyncReconciler, resourceToRequestsResult.ApiRequests, logger)
		}
		if len(httpErrors) > 0 {
			if resourceToRequestsResult.SynchronizationErrors == nil {
				resourceToRequestsResult.SynchronizationErrors = make(map[string]string)
			}
			// In theory, the following map merge could overwrite synchronization errors from the MapResourceToApiCalls
			// stage with errors occurring in executeAllApiCalls, but items that have an error in
			// MapResourceToApiCalls are never converted to requests, so the two maps are disjoint.
			maps.Copy(resourceToRequestsResult.SynchronizationErrors, httpErrors)
			if resourceToRequestsResult.SynchronizationErrorStatusCodes == nil {
				resourceToRequestsResult.SynchronizationErrorStatusCodes = make(map[string]int)
			}
			maps.Copy(resourceToRequestsResult.SynchronizationErrorStatusCodes, httpErrorStatusCodes)
		}

		if syncFailure := recordApiSyncResult(
			ctx, syncKey, validatedApiConfig.ApiConfig, action, resourceToRequestsResult, len(successfullySynchronized),
		); syncFailure != nil {
			syncFailures = append(syncFailures, *syncFailure)
		}
		logAttributes := apiSyncLogAttributes(
			syncKey, validatedApiConfig.ApiConfig, action, resourceToRequestsResult, len(successfullySynchronized),
		)

		totalProcessed := resourceToRequestsResult.TotalProcessed()
		if resourceToRequestsResult.HasNoErrorsAndNoIssues() {
			logger.Info(
				fmt.Sprintf(
					"%s %s/%s: %d %s(s), %d successfully synchronized to %s (%s)",
					apiSyncReconciler.KindDisplayName(),
					dash0ApiResource.GetNamespace(),
					dash0ApiResource.GetName(),
					totalProcessed,
					apiSyncReconciler.ShortName(),
					len(successfullySynchronized),
					validatedApiConfig.Endpoint,
					validatedApiConfig.Dataset,
				),
				logAttributes...,
			)
		} else {
			logger.Warn(
				fmt.Sprintf(
					"%s %s/%s: %d %s(s), validation issues and/or synchronization issues occurred: %d successfully synchronized to %s (%s), validation issues: %v, synchronization errors: %v",
					apiSyncReconciler.KindDisplayName(),
					dash0ApiResource.GetNamespace(),
					dash0ApiResource.GetName(),
					totalProcessed,
					apiSyncReconciler.ShortName(),
					len(successfullySynchronized),
					validatedApiConfig.Endpoint,
					validatedApiConfig.Dataset,
					resourceToRequestsResult.ValidationIssues,
					resourceToRequestsResult.SynchronizationErrors,
				),
				logAttributes...,
			)
		}

		result := synchronizationResultPerApiConfig{
			apiConfig:                validatedApiConfig.ApiConfig,
			successfullySynchronized: successfullySynchronized,
			resourceToRequestsResult: resourceToRequestsResult,
		}

		synchronizationResultsPerApiConfig = append(synchronizationResultsPerApiConfig, result)
	}

	if resourceHasBeenDeleted {
		apiSyncFailures.delete(syncKey)
	} else {
		apiSyncFailures.set(syncKey, syncFailures)
	}

	var syncResults synchronizationResults
	if len(synchronizationResultsPerApiConfig) > 0 {
		// note: properties like alertingRulesTotal and validationIssues do not depend on a specific apiConfig and
		// should be the same in all entries, so we use the values from the first
		first := synchronizationResultsPerApiConfig[0].resourceToRequestsResult
		syncResults = synchronizationResults{
			alertingRulesTotal:  first.AlertingRulesTotal,
			recordingRulesTotal: first.RecordingRulesTotal,
			orphanDeletesTotal:  first.OrphanDeletesTotal,
			validationIssues:    first.ValidationIssues,
			resultsPerApiConfig: synchronizationResultsPerApiConfig,
			isDeletion:          action == deleteAction,
		}
	}

	writeSynchronizationResult(
		ctx,
		apiSyncReconciler,
		preconditionChecksResult.monitoringResource,
		dash0ApiResource,
		ownedResource,
		syncResults,
		resourceHasBeenDeleted,
		logger,
	)
}

// writeSkippedSynchronizationResult writes the reason why a resource has not been synchronized to the status of the
// resource, for resource types owned by the operator. For third-party resource types, nothing is written.
// When the synchronization has been skipped only because no Dash0 API config is available, a status that already
// reports a synchronization of the current generation of the resource is kept.
func writeSkippedSynchronizationResult(
	ctx context.Context,
	apiSyncReconciler ApiSyncReconciler,
	ownedResource client.Object,
	preconditionChecksResult *preconditionValidationResult,
	logger logd.Logger,
) {
	ownedResourceReconciler, ok := apiSyncReconciler.(OwnedResourceReconciler)
	if !ok || ownedResource == nil {
		return
	}
	if preconditionChecksResult.apiConfigUnavailable && statusReportsSynchronizationOfCurrentGeneration(ownedResource) {
		logger.Debug(
			fmt.Sprintf(
				"No Dash0 API config is available for the %s %s/%s, keeping its status, which reports a "+
					"synchronization of the current generation.",
				apiSyncReconciler.KindDisplayName(),
				ownedResource.GetNamespace(),
				ownedResource.GetName(),
			),
		)
		return
	}
	syncResults := synchronizationResults{
		notSynchronizedReason:           preconditionChecksResult.notSynchronizedReason,
		typeIndependentValidationIssues: preconditionChecksResult.typeIndependentValidationIssues,
	}
	writeOwnedResourceStatus(ctx, ownedResourceReconciler, ownedResource, syncResults, logger)
}

// writeOwnedResourceStatus writes a synchronization result to the status of a resource owned by the operator. The
// status of the same resource can be written by several reconciles at the same time. When the update fails with a
// conflict, the resource is read again and
//   - the result is dropped when the resource has been deleted and recreated under the same name in the meantime;
//   - a result of an actual synchronization is applied again on top of the current state of the resource, unless a
//     result of a newer generation of the resource has been written in the meantime;
//   - a skipped synchronization (syncResults.notSynchronizedReason or syncResults.typeIndependentValidationIssues) is
//     dropped when the status has been changed in the meantime by a writer that has processed the same or a newer
//     generation of the resource, since that writer has newer information. A status that reports an older generation
//     is overwritten.
//
// When only other parts of the resource have changed, the result is applied again in both cases. The observed
// generation that is written is always the generation of the resource that has been reconciled.
func writeOwnedResourceStatus(
	ctx context.Context,
	reconciler OwnedResourceReconciler,
	ownedResource client.Object,
	syncResults synchronizationResults,
	logger logd.Logger,
) {
	reconciledGeneration := ownedResource.GetGeneration()
	statusAsRead := statusOf(ownedResource)
	isSkipped := syncResults.notSynchronizedReason != "" || len(syncResults.typeIndependentValidationIssues) > 0

	reconciler.ApplySynchronizationResultToStatus(ownedResource, reconciledGeneration, syncResults)
	err := reconciler.K8sClient().Status().Update(ctx, ownedResource)
	if apierrors.IsConflict(err) {
		err = k8sretry.RetryOnConflict(k8sretry.DefaultRetry, func() error {
			return applySynchronizationResultToCurrentState(
				ctx,
				reconciler,
				ownedResource,
				reconciledGeneration,
				statusAsRead,
				isSkipped,
				syncResults,
				logger,
			)
		})
	}
	if err != nil {
		logger.Error(
			err,
			fmt.Sprintf(
				"Failed to update the status of the %s %s/%s.",
				reconciler.KindDisplayName(),
				ownedResource.GetNamespace(),
				ownedResource.GetName(),
			),
		)
	}
}

// applySynchronizationResultToCurrentState reads the current state of an owned resource after a status update has
// failed with a conflict and writes the synchronization result to it again, if it is still relevant (see
// writeOwnedResourceStatus).
func applySynchronizationResultToCurrentState(
	ctx context.Context,
	reconciler OwnedResourceReconciler,
	ownedResource client.Object,
	reconciledGeneration int64,
	statusAsRead map[string]any,
	isSkipped bool,
	syncResults synchronizationResults,
	logger logd.Logger,
) error {
	// Read into a new, empty object: decoding into an existing object keeps fields that are absent in the response.
	currentResource, ok := reflect.New(reflect.TypeOf(ownedResource).Elem()).Interface().(client.Object)
	if !ok {
		return fmt.Errorf("cannot create an object of type %T", ownedResource)
	}
	if err := reconciler.ApiReader().Get(ctx, client.ObjectKeyFromObject(ownedResource), currentResource); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if currentResource.GetUID() != ownedResource.GetUID() {
		logger.Debug(
			fmt.Sprintf(
				"The %s %s/%s has been deleted and recreated, dropping the synchronization result of the deleted "+
					"resource.",
				reconciler.KindDisplayName(),
				ownedResource.GetNamespace(),
				ownedResource.GetName(),
			),
		)
		return nil
	}
	currentStatus := statusOf(currentResource)
	if !reflect.DeepEqual(currentStatus, statusAsRead) {
		observedGeneration, found, _ := unstructured.NestedInt64(currentStatus, "observedGeneration")
		if isSkipped && found && observedGeneration >= reconciledGeneration {
			logger.Debug(
				fmt.Sprintf(
					"The status of the %s %s/%s has been changed concurrently and reports generation %d, dropping "+
						"the result of the skipped synchronization of generation %d.",
					reconciler.KindDisplayName(),
					ownedResource.GetNamespace(),
					ownedResource.GetName(),
					observedGeneration,
					reconciledGeneration,
				),
			)
			return nil
		}
		if !isSkipped && found && observedGeneration > reconciledGeneration {
			logger.Debug(
				fmt.Sprintf(
					"The status of the %s %s/%s already reports generation %d, dropping the synchronization result of "+
						"generation %d.",
					reconciler.KindDisplayName(),
					ownedResource.GetNamespace(),
					ownedResource.GetName(),
					observedGeneration,
					reconciledGeneration,
				),
			)
			return nil
		}
	}
	reconciler.ApplySynchronizationResultToStatus(currentResource, reconciledGeneration, syncResults)
	return reconciler.K8sClient().Status().Update(ctx, currentResource)
}

// statusOf returns the status of a resource as an unstructured map, or nil when the resource has no status or cannot
// be converted.
func statusOf(resource client.Object) map[string]any {
	unstructuredResource, err := runtime.DefaultUnstructuredConverter.ToUnstructured(resource)
	if err != nil {
		return nil
	}
	status, _, _ := unstructured.NestedMap(unstructuredResource, "status")
	return status
}

// statusReportsSynchronizationOfCurrentGeneration reports whether the status of an owned resource reports a
// synchronization attempt (successful, partially successful or failed) of the current generation of the resource.
func statusReportsSynchronizationOfCurrentGeneration(ownedResource client.Object) bool {
	status := statusOf(ownedResource)
	observedGeneration, found, err := unstructured.NestedInt64(status, "observedGeneration")
	if err != nil || !found || observedGeneration != ownedResource.GetGeneration() {
		return false
	}
	synchronizationStatus, found, err := unstructured.NestedString(status, "synchronizationStatus")
	if err != nil || !found {
		return false
	}
	return synchronizationStatus != "" &&
		synchronizationStatus != string(dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized)
}

// validatePreconditionsAndPreprocess checks whether a resource can be synchronized to the Dash0 API and applies common
// preprocessing steps to the resource payload.
//
// Pre-condition checks:
// - Is there a monitoring resource in the namespace?
// - Is synchronization enabled for the resource type in the namespace?
// - Is synchronization disabled for this resource specifically via the dash0.com/enable label?
// - Are a Dash0 API endpoint and a Dash0 auth token available (either in the operator configuration or the monitoring resource)?
// - Does the resource fulfill the validation requirements that apply to every resource type (see
// validateTypeIndependentRequirements)?
//
// Preprocessing steps:
// - Remove irrelevant metadata like metadata.managedFields and the kubectl.kubernetes.io/last-applied-configuration
// annotation.
// - Remove well-known dash0.com labels that were part of the YAML download in the Dash0 UI for a while, but should not
// be sent to the API:
//   - dash0.com/dataset
//   - dash0.com/id
//   - dash0.com/source
//   - dash0.com/version
func validatePreconditionsAndPreprocess(
	ctx context.Context,
	apiSyncReconciler ApiSyncReconciler,
	dash0ApiResource *unstructured.Unstructured,
	logger logd.Logger,
) *preconditionValidationResult {
	namespace := dash0ApiResource.GetNamespace()
	name := dash0ApiResource.GetName()

	if namespace == "" {
		return validatePreconditionsForClusterScopedResource(apiSyncReconciler, dash0ApiResource, name, logger)
	}

	monitoringRes, err := resources.FindUniqueOrMostRecentResourceInScope(
		ctx,
		apiSyncReconciler.K8sClient(),
		dash0ApiResource.GetNamespace(),
		&dash0v1beta1.Dash0Monitoring{},
		logger,
	)
	if err != nil {
		logger.Error(
			err,
			fmt.Sprintf(
				"An error occurred when looking up the Dash0 monitoring resource in namespace %s while trying to synchronize the %s resource %s.",
				namespace,
				apiSyncReconciler.KindDisplayName(),
				name,
			),
			apiSyncPreconditionFailureLogAttributes(
				newApiSyncResourceKey(apiSyncReconciler, namespace, name),
				apiSyncPreconditionFailureMonitoringResourceLookup,
			)...,
		)
		return &preconditionValidationResult{
			synchronizeResource: false,
			preconditionFailure: apiSyncPreconditionFailureMonitoringResourceLookup,
			notSynchronizedReason: fmt.Sprintf(
				"An error occurred when looking up the Dash0 monitoring resource in namespace %s: %v",
				namespace,
				err,
			),
		}
	}
	if monitoringRes == nil {
		logger.Info(
			fmt.Sprintf(
				"There is no Dash0 monitoring resource in namespace %s, will not synchronize the %s resource %s.",
				namespace,
				apiSyncReconciler.KindDisplayName(),
				name,
			),
		)
		return &preconditionValidationResult{
			synchronizeResource: false,
			notSynchronizedReason: fmt.Sprintf(
				"There is no Dash0 monitoring resource in namespace %s.",
				namespace,
			),
		}
	}
	monitoringResource := monitoringRes.(*dash0v1beta1.Dash0Monitoring)

	if thirdPartyResourceReconciler, ok := apiSyncReconciler.(ThirdPartyResourceReconciler); ok {
		// Only third-party resource reconcilers (like PrometheusRule, PersesDashboard) support disabling
		// synchronization.
		// Our own CRD types have no need for a configuration option in the Dash0 monitoring resource to disable their
		// synchronization for an entire namespace: There is no risk of accidentally having Dash0 synthetic checks or
		// Dash0 view resources in a namespace for other purposes, which a user does not want to synchronize with the
		// Dash0 API. For third-party resource types, this can happen, maybe users have PrometheusRule resources in
		// a namespace for the Prometheus operator or Perses dashboards for the Perses operator, but do not want to
		// synchronize them with Dash0.
		if !thirdPartyResourceReconciler.IsSynchronizationEnabled(monitoringResource) {
			logger.Info(
				fmt.Sprintf(
					"Synchronization for %ss is disabled via the settings of the Dash0 monitoring resource in namespace %s, will not synchronize the %s resource %s.",
					thirdPartyResourceReconciler.KindDisplayName(),
					namespace,
					thirdPartyResourceReconciler.ShortName(),
					name,
				),
			)
			return &preconditionValidationResult{
				synchronizeResource: false,
			}
		}
	}

	var defaultValidatedApiConfigs []ValidatedApiConfigAndToken
	var namespacedValidatedApiConfigs []ValidatedApiConfigAndToken

	namespacedApiConfigs, namespacedApiConfigExists := apiSyncReconciler.GetNamespacedApiConfigs(namespace)

	// A namespace with Dash0 settings of its own never falls back to the default API config. This check is also
	// relevant when the operator starts and we might have already reconciled the operator config but not the monitoring
	// resource in this namespace. In that case we would incorrectly do an initial sync to the default backend even
	// though the monitoring resource defines a custom API config.
	if monitoringResource.HasNamespacedDash0Settings() && !namespacedApiConfigExists {
		// When the monitoring resource configures API access, the API config is missing because its token cannot be
		// resolved or because the monitoring resource has not been reconciled yet. Otherwise, the namespace has a Dash0
		// export but no Dash0 API connection, i.e. synchronization is not configured for this namespace.
		var preconditionFailure apiSyncPreconditionFailure
		var logAttributes []any
		notSynchronizedReason := fmt.Sprintf(
			"The Dash0 monitoring resource in namespace %s has a Dash0 export without a Dash0 API endpoint, "+
				"synchronization to the Dash0 API is not configured for this namespace.",
			namespace,
		)
		apiConfigUnavailable := false
		if monitoringResource.HasDash0ApiAccessConfigured() {
			apiConfigUnavailable = true
			preconditionFailure = apiSyncPreconditionFailureApiConfigUnavailable
			logAttributes = apiSyncPreconditionFailureLogAttributes(
				newApiSyncResourceKey(apiSyncReconciler, namespace, name),
				preconditionFailure,
			)
			notSynchronizedReason = fmt.Sprintf(
				"The Dash0 API config of the Dash0 monitoring resource in namespace %s is not available (yet). "+
					"Either the monitoring resource has not been reconciled so far, or its Dash0 auth token cannot "+
					"be resolved.",
				namespace,
			)
		}
		logger.Warn(
			fmt.Sprintf(
				"The monitoring resource of namespace %s has Dash0 settings of its own, but no API config "+
					"is available (yet). This might happen if the monitoring resource has not been reconciled so far and will "+
					"be resolved once the resource is reconciled. Sync for the %s from %s will be disabled until then.",
				namespace, apiSyncReconciler.ShortName(), name,
			),
			logAttributes...,
		)
		return &preconditionValidationResult{
			synchronizeResource:   false,
			preconditionFailure:   preconditionFailure,
			notSynchronizedReason: notSynchronizedReason,
			apiConfigUnavailable:  apiConfigUnavailable,
		}
	}

	// We first check whether valid apiConfigs exist for the namespace
	if namespacedApiConfigExists {
		validNamespacedConfigs := filterValidApiConfigs(
			namespacedApiConfigs,
			logger,
			fmt.Sprintf("monitoring resource in namespace %s", namespace),
		)
		if len(validNamespacedConfigs) > 0 {
			logger.Info(
				fmt.Sprintf(
					"Found %d valid Dash0 API config(s) in the monitoring resource "+
						"in namespace %s. Sync for the %s from %s will use the endpoint, dataset and token defined in the monitoring resource.",
					len(validNamespacedConfigs), namespace, apiSyncReconciler.ShortName(), name,
				),
			)
			for _, apiConfig := range validNamespacedConfigs {
				validatedApiConfig := NewValidatedApiConfigAndToken(
					apiConfig.Endpoint,
					apiConfig.Dataset,
					apiConfig.Token,
				)
				namespacedValidatedApiConfigs = append(namespacedValidatedApiConfigs, *validatedApiConfig)
			}
		}
	}

	// We also expect default API config(s), even when the namespaced ones are valid.
	// This is done mostly for consistency with the validation logic for the collectors.
	defaultApiConfigs := apiSyncReconciler.GetDefaultApiConfigs()
	validDefaultConfigs := filterValidApiConfigs(defaultApiConfigs, logger, "default operator configuration")
	if len(validDefaultConfigs) > 0 {
		for _, apiConfig := range validDefaultConfigs {
			validatedApiConfig := NewValidatedApiConfigAndToken(
				apiConfig.Endpoint,
				apiConfig.Dataset,
				apiConfig.Token,
			)
			defaultValidatedApiConfigs = append(defaultValidatedApiConfigs, *validatedApiConfig)
		}
	}
	if len(namespacedValidatedApiConfigs) == 0 && len(defaultValidatedApiConfigs) == 0 {
		logger.Info(
			fmt.Sprintf(
				"No valid Dash0 API config(s) available (neither in the monitoring resource "+
					"nor in the operator configuration resource). The %s(s) from %s/%s will not be updated in Dash0.",
				apiSyncReconciler.ShortName(),
				namespace,
				name,
			),
		)
		return &preconditionValidationResult{
			synchronizeResource: false,
			notSynchronizedReason: fmt.Sprintf(
				"No valid Dash0 API config is available, neither in the Dash0 monitoring resource in namespace %s "+
					"nor in the Dash0 operator configuration resource.",
				namespace,
			),
			apiConfigUnavailable: true,
		}
	}

	dash0ApiResourceObject := dash0ApiResource.Object
	if dash0ApiResourceObject == nil {
		logger.Warn(
			fmt.Sprintf(
				"The \"Object\" property in the event for %s in %s/%s is absent or empty, the %s(s) will not be updated in Dash0.",
				apiSyncReconciler.KindDisplayName(),
				namespace,
				name,
				apiSyncReconciler.ShortName(),
			),
		)
		return &preconditionValidationResult{
			synchronizeResource:   false,
			notSynchronizedReason: "The resource object is absent or empty.",
		}
	}

	syncDisabledViaLabel := isSyncDisabledViaLabel(dash0ApiResourceObject)

	cleanUpMetadata(dash0ApiResourceObject)

	if typeIndependentValidationIssues := validateTypeIndependentRequirements(dash0ApiResourceObject); len(typeIndependentValidationIssues) > 0 {
		logger.Warn(
			fmt.Sprintf(
				"%s %s/%s is invalid, the %s(s) will not be updated in Dash0: %s",
				apiSyncReconciler.KindDisplayName(),
				namespace,
				name,
				apiSyncReconciler.ShortName(),
				strings.Join(typeIndependentValidationIssues, " "),
			),
		)
		return &preconditionValidationResult{
			synchronizeResource:             false,
			typeIndependentValidationIssues: typeIndependentValidationIssues,
		}
	}

	var validatedApiConfigs []ValidatedApiConfigAndToken
	if len(namespacedValidatedApiConfigs) > 0 {
		validatedApiConfigs = namespacedValidatedApiConfigs
	} else {
		validatedApiConfigs = defaultValidatedApiConfigs
	}

	return &preconditionValidationResult{
		synchronizeResource:  true,
		syncDisabledViaLabel: syncDisabledViaLabel,
		resource:             dash0ApiResourceObject,
		monitoringResource:   monitoringResource,
		validatedApiConfigs:  validatedApiConfigs,
		k8sNamespace:         namespace,
		k8sName:              name,
	}
}

// validateTypeIndependentRequirements validates the requirements that every synchronized resource has to fulfill,
// independent of its type, and returns the violations. Type-specific validation happens when the resource is mapped to
// API calls.
func validateTypeIndependentRequirements(resourceObject map[string]any) []string {
	if resourceObject["spec"] == nil {
		return []string{"The resource has no spec."}
	}
	return nil
}

func validatePreconditionsForClusterScopedResource(
	apiSyncReconciler ApiSyncReconciler,
	dash0ApiResource *unstructured.Unstructured,
	name string,
	logger logd.Logger,
) *preconditionValidationResult {
	defaultApiConfigs := apiSyncReconciler.GetDefaultApiConfigs()
	validDefaultConfigs := filterValidApiConfigs(defaultApiConfigs, logger, "default operator configuration")
	if len(validDefaultConfigs) == 0 {
		logger.Warn(
			fmt.Sprintf(
				"No valid Dash0 API config(s) available in the operator configuration resource. "+
					"The %s %s will not be updated in Dash0.",
				apiSyncReconciler.ShortName(),
				name,
			),
		)
		return &preconditionValidationResult{
			synchronizeResource:   false,
			notSynchronizedReason: "No valid Dash0 API config is available in the Dash0 operator configuration resource.",
			apiConfigUnavailable:  true,
		}
	}

	var validatedApiConfigs []ValidatedApiConfigAndToken
	for _, apiConfig := range validDefaultConfigs {
		validatedApiConfigs = append(validatedApiConfigs, *NewValidatedApiConfigAndToken(
			apiConfig.Endpoint,
			apiConfig.Dataset,
			apiConfig.Token,
		))
	}

	dash0ApiResourceObject := dash0ApiResource.Object
	if dash0ApiResourceObject == nil {
		logger.Warn(
			fmt.Sprintf(
				"The \"Object\" property in the event for %s %s is absent or empty, the %s(s) will not be updated in Dash0.",
				apiSyncReconciler.KindDisplayName(),
				name,
				apiSyncReconciler.ShortName(),
			),
		)
		return &preconditionValidationResult{
			synchronizeResource:   false,
			notSynchronizedReason: "The resource object is absent or empty.",
		}
	}

	syncDisabledViaLabel := isSyncDisabledViaLabel(dash0ApiResourceObject)
	cleanUpMetadata(dash0ApiResourceObject)

	if typeIndependentValidationIssues := validateTypeIndependentRequirements(dash0ApiResourceObject); len(typeIndependentValidationIssues) > 0 {
		logger.Warn(
			fmt.Sprintf(
				"%s %s is invalid, the %s(s) will not be updated in Dash0: %s",
				apiSyncReconciler.KindDisplayName(),
				name,
				apiSyncReconciler.ShortName(),
				strings.Join(typeIndependentValidationIssues, " "),
			),
		)
		return &preconditionValidationResult{
			synchronizeResource:             false,
			typeIndependentValidationIssues: typeIndependentValidationIssues,
		}
	}

	return &preconditionValidationResult{
		synchronizeResource:  true,
		syncDisabledViaLabel: syncDisabledViaLabel,
		resource:             dash0ApiResourceObject,
		monitoringResource:   nil,
		validatedApiConfigs:  validatedApiConfigs,
		k8sName:              name,
	}
}

func isSyncDisabledViaLabel(dash0ApiResourceObject map[string]any) bool {
	if metadataRaw := dash0ApiResourceObject["metadata"]; metadataRaw != nil {
		if metadata, ok := metadataRaw.(map[string]any); ok {
			if labelsRaw := metadata["labels"]; labelsRaw != nil {
				if labels, ok := labelsRaw.(map[string]any); ok {
					if dash0Enable := labels["dash0.com/enable"]; dash0Enable == "false" {
						return true
					}
				}
			}
		}
	}
	return false
}

// cleanUpMetadata removes fields from the resource that are somewhat large and not relevant for synchronizing a
// resource with the Dash0 API, to reduce the payload size of the request sent to the API (e.g. metadata.managedFields,
// metadata.annotations.kubectl.kubernetes.io/last-applied-configuration).
//
// This runs on the Unstructured backing map for third-party resources, so it must NOT strip fields that
// controller-runtime / Unstructured helpers (GetNamespace, GetUID, GetResourceVersion, GetOwnerReferences, ...)
// read on the SAME object later — doing so produces silent status-write bugs when qualifiedName or similar keys
// are derived from those getters. Per-controller wire-payload prep helpers can call
// stripKubernetesOnlyMetadataFields on a copied map to drop those K8s-only fields safely.
func cleanUpMetadata(resource map[string]any) {
	metadataRaw := resource["metadata"]
	if metadataRaw != nil {
		metadata, ok := metadataRaw.(map[string]any)
		if ok {
			delete(metadata, "managedFields")
			annotationsRaw := metadata["annotations"]
			if annotationsRaw != nil {
				annotations, ok := annotationsRaw.(map[string]any)
				if ok {
					delete(annotations, "kubectl.kubernetes.io/last-applied-configuration")
				}
			}
			labelsRaw := metadata["labels"]
			if labelsRaw != nil {
				labels, ok := labelsRaw.(map[string]any)
				if ok {
					delete(labels, "dash0.com/dataset")
					delete(labels, "dash0.com/id")
					delete(labels, "dash0.com/source")
					delete(labels, "dash0.com/version")
				}
			}
		}
	}
}

// stripKubernetesOnlyMetadataFields removes ObjectMeta fields that the Dash0 API does not consume (namespace,
// resourceVersion, uid, generation, timestamps, ownerReferences, finalizers, selfLink). This exists as a
// separate helper — rather than being folded into cleanUpMetadata — because these fields are read by the
// controller-runtime / Unstructured helpers on the SAME object during downstream reconciliation (qualifiedName
// derivation, retry bookkeeping). Only call it on a resource map that will be used solely for the outbound
// wire payload (e.g. the map produced by structToMap for owned resources, or a copied map for third-party).
func stripKubernetesOnlyMetadataFields(resource map[string]any) {
	metadataRaw, ok := resource["metadata"]
	if !ok {
		return
	}
	metadata, ok := metadataRaw.(map[string]any)
	if !ok {
		return
	}
	delete(metadata, "namespace")
	delete(metadata, "resourceVersion")
	delete(metadata, "uid")
	delete(metadata, "generation")
	delete(metadata, "creationTimestamp")
	delete(metadata, "deletionTimestamp")
	delete(metadata, "deletionGracePeriodSeconds")
	delete(metadata, "ownerReferences")
	delete(metadata, "finalizers")
	delete(metadata, "selfLink")
}

// fetchExistingOriginsForResource retrieves the origins of the Dash0 API objects for a given Kubernetes resource
// that currently exist in the backend. This is particularly relevant for resource types that have a 1-to-many
// relationship between Kubernetes resource and Dash0 API object.
//
// The boolean return value is false if the existing origins are unknown, either because the reconciler does not support
// retrieving them, or because they are not required for the given action. (A nil value in the first return value does
// not necessarily mean the origins are unknown, it can also represent an empty list.)
//
// For a delete action, the existing origins are used to only send DELETE requests for objects that actually exist.
func fetchExistingOriginsForResource(
	ctx context.Context,
	apiSyncReconciler ApiSyncReconciler,
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	originsInNamespace *existingOriginsInNamespace,
	logger logd.Logger,
) ([]ApiObjectOrigin, bool, error) {
	thirdPartyResourceReconciler, ok := apiSyncReconciler.(ThirdPartyResourceReconciler)
	if !ok {
		// this resource reconciler synchronizes a resource type owned by the Dash0 operator, fetching existing origins
		// is neither supported nor necessary since there is a one-to-one relationship between K8s resource and Dash0
		// API object
		return nil, false, nil
	}
	mapsToMultipleApiObjects := thirdPartyResourceReconciler.MapsToMultipleApiObjects()
	switch {
	case originsInNamespace != nil && (mapsToMultipleApiObjects || action == deleteAction):
		return filterOriginsOfResourceInNamespace(
			ctx,
			thirdPartyResourceReconciler,
			preconditionChecksResult,
			apiConfig,
			originsInNamespace,
			logger,
		)
	case mapsToMultipleApiObjects:
		return fetchOriginsOfResource(ctx, thirdPartyResourceReconciler, preconditionChecksResult, apiConfig, logger)
	default:
		// For resource types with a one-to-one relationship between K8s resource and Dash0 API object (like Perses
		// dashboards), fetching the origins of a single resource would not save any requests.
		return nil, false, nil
	}
}

// filterOriginsOfResourceInNamespace returns the origins of the Dash0 API objects for a given Kubernetes resource from
// the list of origins of all objects in the namespace. The list is only fetched from the backend on the first call per
// API config, and then reused for the rest of the namespace-wide resync.
func filterOriginsOfResourceInNamespace(
	ctx context.Context,
	thirdPartyResourceReconciler ThirdPartyResourceReconciler,
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	originsInNamespace *existingOriginsInNamespace,
	logger logd.Logger,
) ([]ApiObjectOrigin, bool, error) {
	allOriginsInNamespace, err := originsInNamespace.get(ctx, thirdPartyResourceReconciler, apiConfig, logger)
	if err != nil {
		return nil, false, err
	}
	var originsOfResource []ApiObjectOrigin
	for _, origin := range allOriginsInNamespace {
		if thirdPartyResourceReconciler.IsOriginOfResource(origin.Origin, preconditionChecksResult, apiConfig) {
			originsOfResource = append(originsOfResource, origin)
		}
	}
	return originsOfResource, true, nil
}

// fetchOriginsOfResource fetches the origins of the Dash0 API objects for a given Kubernetes resource from the backend.
func fetchOriginsOfResource(
	ctx context.Context,
	thirdPartyResourceReconciler ThirdPartyResourceReconciler,
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	logger logd.Logger,
) ([]ApiObjectOrigin, bool, error) {
	origins, err :=
		thirdPartyResourceReconciler.FetchExistingResourceOrigins(ctx, preconditionChecksResult, apiConfig, logger)
	if err != nil {
		return nil, false, err
	}
	return origins, true, nil
}

// existingOriginsInNamespace holds the origins of all Dash0 API objects that have been synchronized from one Kubernetes
// namespace. One instance is reused by all synchronization actions that a single invocation of
// synchronizeNamespacedResources triggers, so that the list of existing origins is fetched once per namespace and API
// config (instead of once per Kubernetes resource). The origins for an API config are fetched when the first job that
// needs them is processed. A failed fetch is remembered as well, so that the remaining jobs of the run do not repeat
// it.
type existingOriginsInNamespace struct {
	namespace           string
	lock                sync.Mutex
	originsPerApiConfig map[ApiConfig]existingOriginsFetchResult
}

type existingOriginsFetchResult struct {
	origins []ApiObjectOrigin
	err     error
}

func newExistingOriginsInNamespace(namespace string) *existingOriginsInNamespace {
	return &existingOriginsInNamespace{
		namespace:           namespace,
		originsPerApiConfig: make(map[ApiConfig]existingOriginsFetchResult),
	}
}

// get returns the origins of all Dash0 API objects that exist in the given API config for this namespace. The
// origins are fetched on the first call for an API config; later calls for the same API config return the memoized
// result, including a memoized error. Safe for concurrent use.
//
// Worst case, it returns a list the size of all objects in the dataset; for dashboards that limit is 512
// and for check rules it is 128, see https://www.dash0.com/docs/dash0/cost-control/quotas-and-limits.
func (o *existingOriginsInNamespace) get(
	ctx context.Context,
	thirdPartyResourceReconciler ThirdPartyResourceReconciler,
	apiConfig ApiConfig,
	logger logd.Logger,
) ([]ApiObjectOrigin, error) {
	o.lock.Lock()
	defer o.lock.Unlock()
	if fetchResult, ok := o.originsPerApiConfig[apiConfig]; ok {
		return fetchResult.origins, fetchResult.err
	}
	var fetchResult existingOriginsFetchResult
	fetchResult.origins, fetchResult.err =
		thirdPartyResourceReconciler.FetchExistingNamespaceOrigins(ctx, o.namespace, apiConfig, logger)
	o.originsPerApiConfig[apiConfig] = fetchResult
	return fetchResult.origins, fetchResult.err
}

func addDeleteRequestsForObjectsThatHaveBeenDeletedInTheKubernetesResource(
	apiSyncReconciler ApiSyncReconciler,
	apiConfig ApiConfig,
	existingOriginsFromApi []ApiObjectOrigin,
	resourceToRequestsResult *ResourceToRequestsResult,
) {
	thirdPartyResourceReconciler, ok := apiSyncReconciler.(ThirdPartyResourceReconciler)
	if !ok {
		// This resource reconciler synchronizes a resource type owned by the Dash0 operator, deleting existing objects
		// on upsert is not supported nor necessary since there is a one-to-one relationship between K8s resources and
		// Dash0 API objects.
		return
	}
	deleteApiCalls := thirdPartyResourceReconciler.CreateDeleteRequests(
		apiConfig,
		existingOriginsFromApi,
		resourceToRequestsResult.OriginsInResource,
	)
	resourceToRequestsResult.OrphanDeletesTotal = len(deleteApiCalls)
	resourceToRequestsResult.ApiRequests = slices.Concat(resourceToRequestsResult.ApiRequests, deleteApiCalls)
}

// removeDeleteRequestsForObjectsThatDoNotExist drops all DELETE requests for objects whose origin and type are not in
// the list of existing origins, so that deleting a resource that has never been synchronized does not produce any
// requests.
func removeDeleteRequestsForObjectsThatDoNotExist(
	existingOriginsFromApi []ApiObjectOrigin,
	resourceToRequestsResult *ResourceToRequestsResult,
) {
	resourceToRequestsResult.ApiRequests = slices.DeleteFunc(
		resourceToRequestsResult.ApiRequests,
		func(apiRequest WrappedApiRequest) bool {
			return apiRequest.method() == http.MethodDelete &&
				!slices.Contains(existingOriginsFromApi, apiRequest.apiObjectOrigin())
		},
	)
}

// structToMap converts any struct to an unstructured.Unstructured object.
func structToMap(obj any) (*unstructured.Unstructured, error) {
	jsonBytes, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	var object map[string]any
	if err = json.Unmarshal(jsonBytes, &object); err != nil {
		return nil, err
	}
	return &unstructured.Unstructured{
		Object: object,
	}, nil
}

// executeAllApiCalls executes the Dash0 API client calls of all requests in the given list and returns the names
// of the items that were successfully synchronized, a map of name to error message for items that were rejected by the
// Dash0 API, and a map of name to HTTP status code for the failed items (0 if the failure was a transport-level error
// where no HTTP response was received). The keys of the two maps are identical.
func executeAllApiCalls(
	ctx context.Context,
	apiSyncReconciler ApiSyncReconciler,
	allRequests []WrappedApiRequest,
	logger logd.Logger,
) ([]SuccessfulSynchronizationResult, map[string]string, map[string]int) {
	successfullySynchronized := make([]SuccessfulSynchronizationResult, 0)
	httpErrors := make(map[string]string)
	httpErrorStatusCodes := make(map[string]int)
	for _, apiRequest := range allRequests {
		actionLabel := fmt.Sprintf(
			"synchronize the %s \"%s\": %s %s",
			apiSyncReconciler.ShortName(),
			apiRequest.ItemName,
			apiRequest.method(),
			apiRequest.url(),
		)
		isDelete := apiRequest.method() == http.MethodDelete
		id, err := executeApiClientCall(ctx, apiRequest.ApiClientCall, actionLabel, isDelete, logger)
		if err != nil {
			httpErrors[apiRequest.ItemName] = err.Error()
			httpErrorStatusCodes[apiRequest.ItemName] = httpStatusCodeFromError(err)
		} else {
			// The Dash0ApiObjectLabels will be used to provide additional information in the resources status when
			// we write the synchronization results, like the object's Dash0 id and origin.
			// We do not receive a response body from HTTP DELETE requests, so the id will be omitted for deletes.
			labels := Dash0ApiObjectLabels{
				Id:     id,
				Origin: apiRequest.Origin,
			}
			syncResponse := SuccessfulSynchronizationResult{
				ItemName: apiRequest.ItemName,
				Labels:   labels,
			}
			successfullySynchronized = append(successfullySynchronized, syncResponse)
		}
	}
	if len(successfullySynchronized) == 0 {
		successfullySynchronized = nil
	}
	return successfullySynchronized, httpErrors, httpErrorStatusCodes
}

// executeApiClientCall executes a single call via the Dash0 API client and returns the Dash0 id of the synchronized
// object. Errors are converted with convertApiClientError, so they carry the HTTP status code of the failed request.
func executeApiClientCall(
	ctx context.Context,
	apiClientCall *ApiClientCall,
	actionLabel string,
	isDelete bool,
	logger logd.Logger,
) (string, error) {
	logger.Info(fmt.Sprintf("executing HTTP request to %s", actionLabel))
	id, err := apiClientCall.Execute(ctx)
	if err == nil {
		return id, nil
	}
	err = convertApiClientError(err, actionLabel, isDelete)
	if err == nil {
		return "", nil
	}
	logger.Error(err, fmt.Sprintf("unable to %s", actionLabel))
	return "", err
}

// convertApiClientError maps an error returned by the Dash0 API client to an apiSyncHttpError. It returns nil for a
// 404 response to a delete request, since the object to delete is already gone. An invalid auth token is reported with
// status code 401, so it is not retried. The client's hint for fixing the error, if any, is appended to the message.
// An error that already is an apiSyncHttpError is returned unchanged.
func convertApiClientError(err error, actionLabel string, isDelete bool) error {
	var syncHttpErr *apiSyncHttpError
	if errors.As(err, &syncHttpErr) {
		return err
	}
	var invalidTokenErr *invalidAuthTokenError
	if errors.As(err, &invalidTokenErr) {
		return &apiSyncHttpError{
			statusCode: http.StatusUnauthorized,
			err:        fmt.Errorf("unable to %s: %w", actionLabel, err),
		}
	}
	var apiErr *dash0apiclient.APIError
	if !errors.As(err, &apiErr) {
		return &apiSyncHttpError{statusCode: 0, err: err}
	}
	if isDelete && apiErr.StatusCode == http.StatusNotFound {
		return nil
	}
	message := fmt.Sprintf(
		"unexpected status code %d when trying to %s, response body is %s",
		apiErr.StatusCode,
		actionLabel,
		apiErr.Body,
	)
	if apiErr.Hint != "" {
		message += "; " + apiErr.Hint
	}
	return &apiSyncHttpError{
		statusCode: apiErr.StatusCode,
		err:        errors.New(message),
	}
}

// datasetInOrigin returns the dataset as it is contained in the origin of objects the operator synchronizes to Dash0.
// The origins are defined as the path-unescaped form of url.QueryEscape(dataset), which is the dataset itself except
// that spaces are replaced by "+".
func datasetInOrigin(dataset string) string {
	return strings.ReplaceAll(dataset, " ", "+")
}

// apiSyncHttpError wraps an error that occurred while synchronizing a resource to the Dash0 API together with the HTTP
// status code that caused it. A statusCode of 0 indicates a transport-level error (network error, timeout) where no
// HTTP response was received, or an error that occurred before the HTTP request was sent. The status code is used to
// decide whether a failed synchronization should be retried (see SynchronizationRetryRunnable).
type apiSyncHttpError struct {
	statusCode int
	err        error
}

func (e *apiSyncHttpError) Error() string {
	return e.err.Error()
}

func (e *apiSyncHttpError) Unwrap() error {
	return e.err
}

// httpStatusCodeFromError returns the HTTP status code associated with the given error if it is (or wraps) an
// apiSyncHttpError. It returns 0 if no HTTP status code is available, which is the case for transport-level errors
// (network errors, timeouts) and errors that occurred before an HTTP request was sent.
func httpStatusCodeFromError(err error) int {
	var apiErr *apiSyncHttpError
	if errors.As(err, &apiErr) {
		return apiErr.statusCode
	}
	return 0
}

// writeSynchronizationResult writes the result of a synchronization attempt to the status of a Kubernetes
// resources. For third-party resource types, where we have no business in writing to the resource's status, the
// synchronization result is written to a map in the status of the Dash0 monitoring resource in the same namespace.
// For resource types owned by the Dash0 operator, the synchronization result is written directly to the status of
// the resource that has been synchronized.
func writeSynchronizationResult(
	ctx context.Context,
	apiSyncReconciler ApiSyncReconciler,
	monitoringResource *dash0v1beta1.Dash0Monitoring,
	dash0ApiResource *unstructured.Unstructured,
	ownedResource client.Object,
	syncResults synchronizationResults,
	resourceHasBeenDeleted bool,
	logger logd.Logger,

) {
	ownedResourceReconciler, ok := apiSyncReconciler.(OwnedResourceReconciler)
	if ok {
		if resourceHasBeenDeleted {
			// the resource has been deleted, so we cannot update its status
			return
		}
		writeOwnedResourceStatus(
			ctx,
			ownedResourceReconciler,
			ownedResource,
			syncResults,
			logger,
		)
		return
	}
	thirdPartyResourceReconciler, ok := apiSyncReconciler.(ThirdPartyResourceReconciler)
	if ok {
		writeSynchronizationResultToDash0MonitoringStatus(
			ctx,
			thirdPartyResourceReconciler,
			monitoringResource,
			dash0ApiResource,
			syncResults,
			logger,
		)
		return
	}
	logger.Error(
		fmt.Errorf("cannot write synchronization results"),
		"api sync synchronizer neither implements OwnedResourceReconciler ThirdPartyResourceReconciler, cannot write synchronization results to status",
	)
}
