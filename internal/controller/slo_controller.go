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
	"reflect"
	"sync/atomic"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	openslov1 "github.com/dash0hq/dash0-operator/api/openslo/v1"
	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

const (
	// See api/openslo/v1/groupversion_info.go for why the group is domain-qualified.
	sloCrdQualifiedName = "slos.openslo.com"

	// The document envelope for the Dash0 API body. The CR uses the same values, but client-go strips TypeMeta on
	// read, so the controller sets them explicitly.
	sloApiVersion = "openslo.com/v1"
	sloKind       = "SLO"
)

type SLOReconciler struct {
	client.Client
	apiSyncController[*openslov1.SLO]
	pseudoClusterUid types.UID
	apiClientPool    *ApiClientPool

	// conflictingCrdDetected reports that the slos.openslo.com CRD in the cluster is not the one the Dash0 operator
	// ships. While set, the reconciler synchronizes nothing, so it cannot clobber a CRD Dash0 does not own.
	conflictingCrdDetected atomic.Bool
}

func NewSLOReconciler(
	k8sClient client.Client,
	apiReader client.Reader,
	pseudoClusterUid types.UID,
	leaderElectionAware util.LeaderElectionAware,
	apiClientPool *ApiClientPool,
) *SLOReconciler {
	r := &SLOReconciler{
		Client:           k8sClient,
		pseudoClusterUid: pseudoClusterUid,
		apiClientPool:    apiClientPool,
	}
	r.initApiSyncController(
		r,
		k8sClient,
		apiReader,
		leaderElectionAware,
		apiSyncControllerConfig[*openslov1.SLO]{
			newObject:                func() *openslov1.SLO { return &openslov1.SLO{} },
			newList:                  func() client.ObjectList { return &openslov1.SLOList{} },
			synchronizationSuspended: r.conflictingCrdDetected.Load,
		},
	)
	return r
}

// SetupApiSyncController registers the SLO reconciler with the manager. setup.StartupK8sClient has to be uncached:
// conflict detection runs before the manager starts, where a cache-backed read fails with "the cache is not started".
func (r *SLOReconciler) SetupApiSyncController(
	ctx context.Context,
	mgr manager.Manager,
	setup ApiSyncControllerSetup,
) error {
	logger := setup.Logger
	r.retries.configure(setup.Retries)
	// TODO(phase3): confirm the conflict policy with Michele. Provisionally: the Helm chart ships the CRD
	// unconditionally, and a conflict only logs and stops synchronizing, instead of surfacing as a status condition.
	conflict, err := r.detectConflictingCrd(ctx, setup.StartupK8sClient)
	if err != nil {
		return fmt.Errorf(
			"unable to look up the %s custom resource definition for conflict detection: %w",
			sloCrdQualifiedName,
			err,
		)
	}
	r.setConflictingCrdDetected(conflict, logger)

	// Watch unconditionally and let the conflict guards decide per event, so the CRD watch below can change the
	// verdict without a restart.
	// The event filter ignores changes in the status subresource, but reacts on changes to spec, labels and
	// annotations.
	if err := r.setupController(mgr, sloPredicate{}); err != nil {
		return err
	}

	return ctrl.NewControllerManagedBy(mgr).
		Named("slo_crd_conflict_detection").
		For(
			&apiextensionsv1.CustomResourceDefinition{},
			builder.WithPredicates(sloCrdPredicate{}),
		).
		Complete(reconcile.Func(
			func(ctx context.Context, _ reconcile.Request) (reconcile.Result, error) {
				conflict, err := r.detectConflictingCrd(ctx, r.Client)
				if err != nil {
					return reconcile.Result{}, err
				}
				if r.setConflictingCrdDetected(conflict, logger) {
					// The initial synchronization is skipped while a conflict is active and nothing else triggers it
					// afterwards, so the SLO resources that existed during the conflict would stay unsynchronized
					// until they change. Run it again from scratch.
					r.restartInitialSynchronization(ctx, logger)
				}
				return reconcile.Result{}, nil
			},
		))
}

// setConflictingCrdDetected records the conflict verdict and reports whether a previously detected conflict has just
// been resolved. Only transitions are logged, so re-evaluation does not repeat the warning.
func (r *SLOReconciler) setConflictingCrdDetected(conflict bool, logger logd.Logger) (conflictResolved bool) {
	previous := r.conflictingCrdDetected.Swap(conflict)
	if previous == conflict {
		return false
	}
	if conflict {
		logger.Error(
			fmt.Errorf("incompatible %s custom resource definition detected", sloCrdQualifiedName),
			fmt.Sprintf(
				"An %s custom resource definition that is not managed by the Dash0 operator is already present in "+
					"this cluster. The Dash0 operator will not synchronize SLO resources to avoid "+
					"clobbering a CRD it does not own. Remove the conflicting CRD (or the Dash0 operator's SLO support) "+
					"to resolve this conflict.",
				sloCrdQualifiedName,
			),
		)
		return false
	}
	logger.Info(
		fmt.Sprintf(
			"The conflicting %s custom resource definition is gone, the Dash0 operator will synchronize SLO "+
				"resources again.",
			sloCrdQualifiedName,
		),
	)
	return true
}

// sloCrdPredicate keeps the conflict-detection watch from waking on every CRD in the cluster.
type sloCrdPredicate struct {
	predicate.Funcs
}

func (sloCrdPredicate) Create(e event.CreateEvent) bool {
	return e.Object != nil && e.Object.GetName() == sloCrdQualifiedName
}

func (sloCrdPredicate) Update(e event.UpdateEvent) bool {
	return e.ObjectNew != nil && e.ObjectNew.GetName() == sloCrdQualifiedName
}

func (sloCrdPredicate) Delete(e event.DeleteEvent) bool {
	return e.Object != nil && e.Object.GetName() == sloCrdQualifiedName
}

func (sloCrdPredicate) Generic(e event.GenericEvent) bool {
	return e.Object != nil && e.Object.GetName() == sloCrdQualifiedName
}

// detectConflictingCrd reports whether the slos.openslo.com CustomResourceDefinition in the cluster is one the Dash0
// operator does not manage. A missing CRD is not a conflict, since the Helm chart ships it. A lookup error is
// returned rather than read as "no conflict", because guessing would let the operator write to a foreign CRD.
func (r *SLOReconciler) detectConflictingCrd(ctx context.Context, k8sClient client.Client) (bool, error) {
	crd := &apiextensionsv1.CustomResourceDefinition{}
	if err := k8sClient.Get(ctx, client.ObjectKey{Name: sloCrdQualifiedName}, crd); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return !crdIsManagedByDash0Operator(crd), nil
}

// The marker label that identifies the operator's own CRD, set by the +kubebuilder:metadata:labels marker on the SLO
// type so that both the generated base and the Helm chart copy carry it.
const (
	sloCrdManagedByOperatorLabelKey   = "dash0.com/managed-by-operator"
	sloCrdManagedByOperatorLabelValue = "true"
)

func crdIsManagedByDash0Operator(crd *apiextensionsv1.CustomResourceDefinition) bool {
	if crd == nil || crd.Labels == nil {
		return false
	}
	return crd.Labels[sloCrdManagedByOperatorLabelKey] == sloCrdManagedByOperatorLabelValue
}

func (r *SLOReconciler) KindDisplayName() string {
	return "SLO"
}

func (r *SLOReconciler) ShortName() string {
	return "SLO"
}

func (r *SLOReconciler) Kind() string {
	return sloKind
}

func (r *SLOReconciler) ControllerName() string {
	return "dash0_slo_controller"
}

func (r *SLOReconciler) MapResourceToApiCalls(
	preconditionChecksResult *preconditionValidationResult,
	apiConfig ApiConfig,
	action apiAction,
	logger logd.Logger,
) *ResourceToRequestsResult {
	itemName := preconditionChecksResult.k8sName
	sloUrl, sloOrigin := r.renderSLOUrl(
		preconditionChecksResult,
		apiConfig.Endpoint,
		apiConfig.Dataset,
	)

	dataset := apiConfig.Dataset

	var apiClientCall *ApiClientCall
	switch action {
	case upsertAction:
		sloDefinition, err := mapToSLODefinition(preconditionChecksResult.resource)
		if err != nil {
			conversionErr := fmt.Errorf("unable to convert the SLO to the Dash0 API format: %w", err)
			logger.Error(conversionErr, "error converting SLO")
			return NewResourceToRequestsResultSingleItemConversionError(apiConfig, itemName, conversionErr.Error())
		}
		apiClientCall = &ApiClientCall{
			Method: http.MethodPut,
			Url:    sloUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				updatedSLO, err := apiClient.UpdateSLO(ctx, sloOrigin, sloDefinition, &dataset)
				if err != nil {
					return "", err
				}
				if updatedSLO == nil {
					return "", errors.New("unexpected nil/empty response body")
				}
				return dash0apiclient.GetSLOID(updatedSLO), nil
			},
		}
	case deleteAction:
		apiClientCall = &ApiClientCall{
			Method: http.MethodDelete,
			Url:    sloUrl,
			Execute: func(ctx context.Context) (string, error) {
				apiClient, err := r.apiClientPool.Get(apiConfig.Endpoint, apiConfig.Token)
				if err != nil {
					return "", err
				}
				return "", apiClient.DeleteSLO(ctx, sloOrigin, &dataset)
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
		sloOrigin,
	)
}

// mapToSLODefinition converts the SLO resource to the typed OpenSLO document of the Dash0 API client. The CR mirrors
// dash0apiclient.SloDefinition field-for-field, so a JSON round-trip carries it across and any spec field whose tag
// stops matching is dropped silently. slo_definition_roundtrip_test.go asserts the whole spec to catch that.
func mapToSLODefinition(resource map[string]any) (*dash0apiclient.SloDefinition, error) {
	resourceBytes, err := json.Marshal(resource)
	if err != nil {
		return nil, err
	}
	sloDefinition := &dash0apiclient.SloDefinition{}
	if err = json.Unmarshal(resourceBytes, sloDefinition); err != nil {
		return nil, err
	}
	sloDefinition.ApiVersion = dash0apiclient.SloDefinitionApiVersion(sloApiVersion)
	sloDefinition.Kind = dash0apiclient.SloDefinitionKind(sloKind)
	dash0apiclient.StripSLOServerFields(sloDefinition)
	return sloDefinition, nil
}

func (r *SLOReconciler) renderSLOUrl(
	preconditionChecksResult *preconditionValidationResult,
	endpoint string,
	dataset string,
) (string, string) {
	sloOrigin := fmt.Sprintf(
		// we deliberately use _ as the separator, since that is an illegal character in Kubernetes names. This avoids
		// any potential naming collisions (e.g. namespace="abc" & name="def-ghi" vs. namespace="abc-def" & name="ghi").
		"dash0-operator_%s_%s_%s_%s",
		r.pseudoClusterUid,
		datasetInOrigin(dataset),
		preconditionChecksResult.k8sNamespace,
		preconditionChecksResult.k8sName,
	)
	return fmt.Sprintf(
		"%sapi/slos/%s?dataset=%s",
		endpoint,
		url.PathEscape(sloOrigin),
		url.QueryEscape(dataset),
	), sloOrigin
}

func (r *SLOReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	generation int64,
	syncResults synchronizationResults,
) {
	slo := synchronizedResource.(*openslov1.SLO)

	syncResults.writeCommonStatus(
		generation,
		ownedResourceCommonStatus{
			synchronizationStatus: &slo.Status.SynchronizationStatus,
			synchronizedAt:        &slo.Status.SynchronizedAt,
			observedGeneration:    &slo.Status.ObservedGeneration,
			validationIssues:      &slo.Status.ValidationIssues,
		},
	)

	// result(s) per apiConfig
	sloSyncResults := make([]openslov1.SLOSynchronizationResultPerEndpointAndDataset, 0,
		len(syncResults.resultsPerApiConfig))
	for _, res := range syncResults.resultsPerApiConfig {
		synchronizationStatus := dash0common.Dash0ApiResourceSynchronizationStatusFailed
		// for SLOs there can be only one sync error per endpoint/dataset
		synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(res.resourceToRequestsResult)
		if synchronizationError == "" {
			// no error: mark this endpoint/dataset as successful (this also clears errors from previous attempts)
			synchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusSuccessful
		}
		syncResultPerEndpointAndDataset := openslov1.SLOSynchronizationResultPerEndpointAndDataset{
			SynchronizationStatus: synchronizationStatus,
			Dash0ApiEndpoint:      res.apiConfig.Endpoint,
			Dash0Dataset:          res.apiConfig.Dataset,
			SynchronizationError:  synchronizationError,
			HttpStatusCode:        httpStatusCode,
		}
		if len(res.successfullySynchronized) > 0 {
			// for SLOs we only have at most one successful result per endpoint/dataset
			synchronized := res.successfullySynchronized[0]
			if synchronized.Labels.Id != "" {
				syncResultPerEndpointAndDataset.Dash0Id = synchronized.Labels.Id
			}
			if synchronized.Labels.Origin != "" {
				syncResultPerEndpointAndDataset.Dash0Origin = synchronized.Labels.Origin
			}
		}
		sloSyncResults = append(sloSyncResults, syncResultPerEndpointAndDataset)
	}
	slo.Status.SynchronizationResults = sloSyncResults
}

// An event filter that ignores changes in the status subresource but reacts on changes to spec, label and annotations.
type sloPredicate struct {
	predicate.Funcs
}

func (p sloPredicate) Update(e event.UpdateEvent) bool {
	if e.ObjectOld == nil || e.ObjectNew == nil {
		return true
	}

	oldObj, okOld := e.ObjectOld.(*openslov1.SLO)
	newObj, okNew := e.ObjectNew.(*openslov1.SLO)

	if !okOld || !okNew {
		return true
	}

	specChanged := !reflect.DeepEqual(oldObj.Spec, newObj.Spec)
	labelsChanged := !reflect.DeepEqual(oldObj.Labels, newObj.Labels)
	annotationsChanged := !reflect.DeepEqual(oldObj.Annotations, newObj.Annotations)

	return specChanged || labelsChanged || annotationsChanged
}
