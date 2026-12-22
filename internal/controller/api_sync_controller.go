// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	otelmetric "go.opentelemetry.io/otel/metric"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

const (
	// DefaultSynchronizationRetryMaxDelay is the longest delay between two attempts to synchronize a resource whose
	// synchronization keeps failing with a retryable error.
	DefaultSynchronizationRetryMaxDelay = 10 * time.Minute

	// synchronizationRetryBaseDelay is the delay before the first retry of a failed synchronization. It doubles with
	// every failed attempt, up to the configured maximum delay.
	synchronizationRetryBaseDelay = 10 * time.Second

	// apiSyncTriggerStagger is the delay between two resources that are enqueued together (initial synchronization,
	// resynchronization after an API config change), to spread the requests to the Dash0 API.
	apiSyncTriggerStagger = 50 * time.Millisecond
)

// ApiSyncController is implemented by every reconciler that synchronizes Kubernetes resources to the Dash0 API. The
// operator manager wires all of them in one place, so a new resource type cannot miss a part of the wiring.
type ApiSyncController interface {
	ApiClient
	NamespacedApiClient
	util.LeaderElectionClient
	selfmonitoringapiaccess.SelfMonitoringMetricsClient

	// Kind returns the Kubernetes kind of the synchronized resource type.
	Kind() string

	// SetupApiSyncController registers the controller(s) of the reconciler with the manager.
	SetupApiSyncController(context.Context, manager.Manager, ApiSyncControllerSetup) error
}

// ApiSyncControllerSetup holds the settings that are passed to every ApiSyncController when it is registered with the
// manager.
type ApiSyncControllerSetup struct {
	// StartupK8sClient is an uncached client, for reads that happen before the manager's cache has been started.
	StartupK8sClient client.Client
	Retries          SynchronizationRetrySettings
	PeriodicResync   PeriodicResyncSettings
	Logger           logd.Logger
}

// SynchronizationRetrySettings configures the retry of synchronizations that failed with a retryable error (see
// isRetryableHttpStatusCode).
type SynchronizationRetrySettings struct {
	Enabled bool
	// MaxDelay is the longest delay between two attempts; values <= 0 select DefaultSynchronizationRetryMaxDelay.
	MaxDelay time.Duration
}

// DefaultSynchronizationRetrySettings returns the retry settings that apply when none are configured.
func DefaultSynchronizationRetrySettings() SynchronizationRetrySettings {
	return SynchronizationRetrySettings{Enabled: true, MaxDelay: DefaultSynchronizationRetryMaxDelay}
}

// apiSyncControllerConfig holds the type-specific settings of an apiSyncController.
type apiSyncControllerConfig[T client.Object] struct {
	newObject func() T
	newList   func() client.ObjectList
	// toUnstructured converts the resource to the map that is synchronized, structToMap is used when it is nil.
	toUnstructured func(T) (*unstructured.Unstructured, error)
	// beforeSynchronization is called for every resource that exists, before it is synchronized. Optional.
	beforeSynchronization func(T, logd.Logger)
	// synchronizationSuspended reports whether no resource of this type must be synchronized at the moment. Optional.
	synchronizationSuspended func() bool
	// organizationScoped is set for resource types that do not belong to a dataset in Dash0.
	organizationScoped bool
}

// apiSyncController implements everything that the reconcilers of the resource types owned by the operator have in
// common: the reconcile loop, the initial synchronization, the resynchronization after an API config change and the
// retry of failed synchronizations. The type-specific part (the mapping to Dash0 API calls and the status) is provided
// by the embedding reconciler via ownedApiSyncType.
//
// All reconcile requests go through the workqueue of the controller, including the ones that do not originate from a
// watch event, see apiSyncTriggerSource. The workqueue never hands out the same request twice at the same time, so
// a resource is never synchronized twice in parallel, and requests for a resource that is already queued are merged.
type apiSyncController[T client.Object] struct {
	syncType            OwnedResourceReconciler
	config              apiSyncControllerConfig[T]
	k8sClient           client.Client
	apiReader           client.Reader
	leaderElectionAware util.LeaderElectionAware

	defaultApiConfigs    selfmonitoringapiaccess.SynchronizedSlice[ApiConfig]
	namespacedApiConfigs selfmonitoringapiaccess.SynchronizedMapSlice[ApiConfig]

	initialSyncMutex   sync.Mutex
	initialSyncStarted bool

	// skippedNamespaces is the set of namespaces with resources that have not been synchronized because a precondition
	// was not met, see SetSynchronizationEnabled.
	skippedNamespaces sync.Map

	periodicResync         PeriodicResyncSettings
	triggers               apiSyncTriggerSource
	retries                apiSyncRetries
	reconcileRequestMetric otelmetric.Int64Counter
}

// initApiSyncController initializes the embedded apiSyncController of a reconciler. It is not a constructor, since the controller
// contains locks and must not be copied.
func (c *apiSyncController[T]) initApiSyncController(
	syncType OwnedResourceReconciler,
	k8sClient client.Client,
	apiReader client.Reader,
	leaderElectionAware util.LeaderElectionAware,
	config apiSyncControllerConfig[T],
) {
	c.syncType = syncType
	c.k8sClient = k8sClient
	c.apiReader = apiReader
	c.leaderElectionAware = leaderElectionAware
	c.config = config
	c.retries.configure(DefaultSynchronizationRetrySettings())
}

// SetupApiSyncController registers the controller with the manager. It reacts on changes of the spec, the labels and
// the dash0.com/ annotations of the resource, and on the requests of the apiSyncTriggerSource.
func (c *apiSyncController[T]) SetupApiSyncController(
	_ context.Context,
	mgr manager.Manager,
	setup ApiSyncControllerSetup,
) error {
	c.configure(setup)
	return c.setupController(mgr, generationLabelOrDash0AnnotationChangePredicate)
}

func (c *apiSyncController[T]) configure(setup ApiSyncControllerSetup) {
	c.retries.configure(setup.Retries)
	c.periodicResync = setup.PeriodicResync
}

func (c *apiSyncController[T]) setupController(mgr manager.Manager, eventFilter predicate.Predicate) error {
	if c.periodicResync.Enabled {
		if err := mgr.Add(&periodicResyncRunnable{
			interval: c.periodicResync.Interval,
			resync: func(ctx context.Context) {
				c.synchronizeNamespacedResources(ctx, "", logd.FromContext(ctx))
			},
		}); err != nil {
			return err
		}
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(c.config.newObject()).
		WithEventFilter(eventFilter).
		WatchesRawSource(&c.triggers).
		Complete(c)
}

// InitializeSelfMonitoringMetrics registers the reconcile request counter of the resource type.
func (c *apiSyncController[T]) InitializeSelfMonitoringMetrics(
	meter otelmetric.Meter,
	metricNamePrefix string,
	logger logd.Logger,
) {
	name := metricNamePrefix + reconcileRequestMetricName(c.syncType.Kind())
	var err error
	if c.reconcileRequestMetric, err = meter.Int64Counter(
		name,
		otelmetric.WithUnit("1"),
		otelmetric.WithDescription(fmt.Sprintf("Counter for %s reconcile requests", c.syncType.KindDisplayName())),
	); err != nil {
		logger.Error(err, fmt.Sprintf("Cannot initialize the metric %s.", name))
	}
}

// reconcileRequestMetricName returns the name of the reconcile request counter of a resource type (without the metric
// name prefix), for example view.reconcile_requests for Dash0View.
func reconcileRequestMetricName(kind string) string {
	return fmt.Sprintf("%s.reconcile_requests", strings.ToLower(strings.TrimPrefix(kind, "Dash0")))
}

// K8sClient returns the Kubernetes client used for synchronization.
func (c *apiSyncController[T]) K8sClient() client.Client {
	return c.k8sClient
}

// ApiReader returns a reader that reads directly from the Kubernetes API server, bypassing the cache.
func (c *apiSyncController[T]) ApiReader() client.Reader {
	return c.apiReader
}

// GetDefaultApiConfigs returns the API configs from the operator configuration resource.
func (c *apiSyncController[T]) GetDefaultApiConfigs() []ApiConfig {
	return c.defaultApiConfigs.Get()
}

// GetNamespacedApiConfigs returns the API configs of the monitoring resource in the given namespace.
func (c *apiSyncController[T]) GetNamespacedApiConfigs(namespace string) ([]ApiConfig, bool) {
	return c.namespacedApiConfigs.Get(namespace)
}

// SetDefaultApiConfigs updates the API configs from the operator configuration resource. It starts the initial
// synchronization when it has not happened yet, and resynchronizes all resources when the configs have changed after
// that.
func (c *apiSyncController[T]) SetDefaultApiConfigs(ctx context.Context, apiConfigs []ApiConfig, logger logd.Logger) {
	previousApiConfigs := c.defaultApiConfigs.Get()
	c.defaultApiConfigs.Set(apiConfigs)
	if c.hasInitialSynchronizationStarted() && !slices.Equal(previousApiConfigs, apiConfigs) {
		c.synchronizeNamespacedResources(ctx, "", logger)
		return
	}
	c.maybeDoInitialSynchronizationOfAllResources(ctx, logger)
}

// RemoveDefaultApiConfigs removes the API configs from the operator configuration resource.
func (c *apiSyncController[T]) RemoveDefaultApiConfigs(_ context.Context, _ logd.Logger) {
	c.defaultApiConfigs.Clear()
}

// SetNamespacedApiConfigs updates the API configs of a namespace and resynchronizes the resources in the namespace when
// they have changed.
func (c *apiSyncController[T]) SetNamespacedApiConfigs(
	ctx context.Context,
	namespace string,
	updatedApiConfigs []ApiConfig,
	logger logd.Logger,
) {
	if updatedApiConfigs == nil {
		return
	}
	previousApiConfigs, _ := c.namespacedApiConfigs.Get(namespace)
	c.namespacedApiConfigs.Set(namespace, updatedApiConfigs)
	if !slices.Equal(previousApiConfigs, updatedApiConfigs) {
		c.synchronizeNamespacedResources(ctx, namespace, logger)
	}
}

// RemoveNamespacedApiConfigs removes the API configs of a namespace and resynchronizes the resources in the namespace
// with the default API configs.
func (c *apiSyncController[T]) RemoveNamespacedApiConfigs(ctx context.Context, namespace string, logger logd.Logger) {
	if _, exists := c.namespacedApiConfigs.Get(namespace); exists {
		c.namespacedApiConfigs.Delete(namespace)
		c.synchronizeNamespacedResources(ctx, namespace, logger)
	}
}

// SetSynchronizationEnabled is called whenever the monitoring resource of a namespace has been reconciled, after its API
// configs have been applied. Resource types owned by the operator have no per-namespace sync toggle, but resources that
// have been skipped earlier, for example because there was no monitoring resource in the namespace, might be
// synchronizable now.
func (c *apiSyncController[T]) SetSynchronizationEnabled(
	ctx context.Context,
	namespace string,
	_ *dash0v1beta1.Dash0Monitoring,
	logger logd.Logger,
) {
	if _, hasSkippedResources := c.skippedNamespaces.LoadAndDelete(namespace); hasSkippedResources {
		c.synchronizeNamespacedResources(ctx, namespace, logger)
	}
}

// synchronizeResourcesOfDataset enqueues the resources that are synchronized to the given dataset.
func (c *apiSyncController[T]) synchronizeResourcesOfDataset(ctx context.Context, dataset string, logger logd.Logger) {
	if c.config.organizationScoped {
		return
	}
	usesDataset := func(apiConfig ApiConfig) bool { return apiConfig.Dataset == dataset }
	if slices.ContainsFunc(c.defaultApiConfigs.Get(), usesDataset) {
		c.synchronizeNamespacedResources(ctx, "", logger)
		return
	}
	for _, namespace := range c.namespacedApiConfigs.Keys() {
		apiConfigs, _ := c.namespacedApiConfigs.Get(namespace)
		if slices.ContainsFunc(apiConfigs, usesDataset) {
			c.synchronizeNamespacedResources(ctx, namespace, logger)
		}
	}
}

// RemoveSynchronizationEnabled is a no-op: resource types owned by the operator have no per-namespace sync toggle.
func (c *apiSyncController[T]) RemoveSynchronizationEnabled(_ string) {
}

// NotifyOperatorManagerJustBecameLeader starts the initial synchronization once API configs are available.
func (c *apiSyncController[T]) NotifyOperatorManagerJustBecameLeader(ctx context.Context, logger logd.Logger) {
	c.maybeDoInitialSynchronizationOfAllResources(ctx, logger)
}

func (c *apiSyncController[T]) hasInitialSynchronizationStarted() bool {
	c.initialSyncMutex.Lock()
	defer c.initialSyncMutex.Unlock()
	return c.initialSyncStarted
}

// maybeDoInitialSynchronizationOfAllResources enqueues all resources of this type once this replica is the leader and
// a valid default API config is available. It does so at most once, unless the enqueuing fails, or
// restartInitialSynchronization is called.
func (c *apiSyncController[T]) maybeDoInitialSynchronizationOfAllResources(ctx context.Context, logger logd.Logger) {
	c.initialSyncMutex.Lock()
	defer c.initialSyncMutex.Unlock()

	if c.initialSyncStarted {
		return
	}
	kindDisplayName := c.syncType.KindDisplayName()
	if !c.leaderElectionAware.IsLeader() {
		logger.Info(fmt.Sprintf(
			"Waiting for this operator manager replica to become leader before running the initial synchronization "+
				"of %s resources.",
			kindDisplayName,
		))
		return
	}
	if len(filterValidApiConfigs(c.defaultApiConfigs.Get(), logger, "default operator configuration")) == 0 {
		logger.Info(fmt.Sprintf(
			"Waiting for the Dash0 API config before running the initial synchronization of %s resources. Either "+
				"no Dash0 API config has been provided via the operator configuration resource, or the operator "+
				"configuration resource has not been reconciled yet. If there is an operator configuration resource "+
				"with an API endpoint and a Dash0 auth token or a secret ref present in the cluster, it will be "+
				"reconciled in a few seconds and this message can be safely ignored.",
			kindDisplayName,
		))
		return
	}

	logger.Info(fmt.Sprintf("Running the initial synchronization of %s resources now.", kindDisplayName))
	c.initialSyncStarted = true
	go func() {
		if err := c.enqueueResources(ctx, ""); err != nil {
			logger.Error(err, fmt.Sprintf("Failed to list the %s resources for the initial synchronization.", kindDisplayName))
			c.initialSyncMutex.Lock()
			c.initialSyncStarted = false
			c.initialSyncMutex.Unlock()
		}
	}()
}

// restartInitialSynchronization runs the initial synchronization again, for resources that have been skipped while
// the synchronization of the whole resource type was suspended.
func (c *apiSyncController[T]) restartInitialSynchronization(ctx context.Context, logger logd.Logger) {
	c.initialSyncMutex.Lock()
	c.initialSyncStarted = false
	c.initialSyncMutex.Unlock()
	c.maybeDoInitialSynchronizationOfAllResources(ctx, logger)
}

// synchronizeNamespacedResources enqueues all resources of this type in the given namespace, or in all namespaces if
// namespace is empty.
func (c *apiSyncController[T]) synchronizeNamespacedResources(ctx context.Context, namespace string, logger logd.Logger) {
	kindDisplayName := c.syncType.KindDisplayName()
	scope := "all namespaces"
	if namespace != "" {
		scope = fmt.Sprintf("namespace %s", namespace)
	}
	if !c.leaderElectionAware.IsLeader() {
		logger.Info(fmt.Sprintf(
			"Waiting for this operator manager replica to become leader before running the synchronization of %s "+
				"resources in %s.",
			kindDisplayName,
			scope,
		))
		return
	}
	logger.Info(fmt.Sprintf("Running the synchronization of %s resources in %s now.", kindDisplayName, scope))
	go func() {
		if err := c.enqueueResources(ctx, namespace); err != nil {
			logger.Error(err, fmt.Sprintf("Failed to list the %s resources in %s.", kindDisplayName, scope))
		}
	}()
}

// enqueueResources lists the resources in the given namespace (all namespaces if namespace is empty) and enqueues a
// reconcile request for each of them, staggered by apiSyncTriggerStagger.
func (c *apiSyncController[T]) enqueueResources(ctx context.Context, namespace string) error {
	list := c.config.newList()
	if err := c.k8sClient.List(ctx, list, client.InNamespace(namespace)); err != nil {
		return err
	}
	var delay time.Duration
	return apimeta.EachListItem(list, func(item runtime.Object) error {
		resource, ok := item.(client.Object)
		if !ok {
			return fmt.Errorf("unexpected list item of type %T", item)
		}
		c.triggers.add(reconcile.Request{NamespacedName: client.ObjectKeyFromObject(resource)}, delay)
		delay += apiSyncTriggerStagger
		return nil
	})
}

// Reconcile synchronizes one resource to the Dash0 API: it upserts the Dash0 API object(s) when the resource exists,
// or deletes them when the resource is gone. When a resource that exists could not be synchronized because of a
// retryable error, the request is requeued with an exponentially growing delay.
func (c *apiSyncController[T]) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	if c.reconcileRequestMetric != nil {
		c.reconcileRequestMetric.Add(ctx, 1)
	}
	if c.config.synchronizationSuspended != nil && c.config.synchronizationSuspended() {
		c.retries.forget(req)
		return reconcile.Result{}, nil
	}

	kindDisplayName := c.syncType.KindDisplayName()
	qualifiedName := req.String()
	logger := logd.FromContext(ctx)
	logger.Info(fmt.Sprintf("processing reconcile request for a %s resource", kindDisplayName), "name", qualifiedName)

	action := upsertAction
	resource := c.config.newObject()
	if err := c.k8sClient.Get(ctx, req.NamespacedName, resource); err != nil {
		if !apierrors.IsNotFound(err) {
			logger.Error(
				err,
				fmt.Sprintf("Failed to get the %s \"%s\", requeuing reconcile request.", kindDisplayName, qualifiedName),
			)
			return reconcile.Result{}, err
		}
		action = deleteAction
		logger.Info(fmt.Sprintf("reconciling the deletion of the %s resource", kindDisplayName), "name", qualifiedName)
		resource = c.config.newObject()
		resource.SetNamespace(req.Namespace)
		resource.SetName(req.Name)
	} else if c.config.beforeSynchronization != nil {
		c.config.beforeSynchronization(resource, logger)
	}

	unstructuredResource, err := c.toUnstructured(resource)
	if err != nil {
		logger.Error(err, fmt.Sprintf("cannot serialize the %s resource", kindDisplayName))
		if action != deleteAction {
			writeOwnedResourceStatus(ctx, c.syncType, resource, synchronizationResults{}, logger)
		}
		c.retries.forget(req)
		return reconcile.Result{}, nil
	}

	syncResults := synchronizeViaApiAndUpdateStatus(ctx, c.syncType, unstructuredResource, resource, action, logger)
	if syncResults.preconditionsNotMet && action != deleteAction {
		c.skippedNamespaces.Store(req.Namespace, struct{}{})
	}
	return c.retries.resultAfterSynchronization(req, kindDisplayName, action, syncResults, logger), nil
}

func (c *apiSyncController[T]) toUnstructured(resource T) (*unstructured.Unstructured, error) {
	if c.config.toUnstructured != nil {
		return c.config.toUnstructured(resource)
	}
	return structToMap(resource)
}

// apiSyncTriggerSource feeds reconcile requests that do not originate from a watch of the controller (initial
// synchronization, resynchronization after an API config change, events of the watches for third-party resources)
// into the workqueue of a controller, so they are processed like watch events: one at a time per resource, and merged
// with requests for the same resource that are already queued. Requests that arrive before the controller has been
// started are buffered until it starts.
type apiSyncTriggerSource struct {
	lock    sync.Mutex
	queue   workqueue.TypedRateLimitingInterface[reconcile.Request]
	pending map[reconcile.Request]time.Duration
}

// Start implements source.TypedSource.
func (s *apiSyncTriggerSource) Start(
	_ context.Context,
	queue workqueue.TypedRateLimitingInterface[reconcile.Request],
) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.queue = queue
	for request, delay := range s.pending {
		queue.AddAfter(request, delay)
	}
	s.pending = nil
	return nil
}

// String implements fmt.Stringer, controller-runtime uses it to log the source.
func (s *apiSyncTriggerSource) String() string {
	return "api sync triggers"
}

func (s *apiSyncTriggerSource) add(request reconcile.Request, delay time.Duration) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.queue != nil {
		s.queue.AddAfter(request, delay)
		return
	}
	if s.pending == nil {
		s.pending = make(map[reconcile.Request]time.Duration)
	}
	if pendingDelay, isPending := s.pending[request]; !isPending || delay < pendingDelay {
		s.pending[request] = delay
	}
}

// apiSyncRetries computes the delay before the next attempt to synchronize a resource whose synchronization failed
// with a retryable error. The delay grows exponentially per resource and is reset once the resource has been
// synchronized without a retryable error.
type apiSyncRetries struct {
	lock    sync.RWMutex
	enabled bool
	backoff workqueue.TypedRateLimiter[reconcile.Request]
}

func (r *apiSyncRetries) configure(settings SynchronizationRetrySettings) {
	maxDelay := settings.MaxDelay
	if maxDelay <= 0 {
		maxDelay = DefaultSynchronizationRetryMaxDelay
	}
	r.lock.Lock()
	defer r.lock.Unlock()
	r.enabled = settings.Enabled
	r.backoff = workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](
		min(synchronizationRetryBaseDelay, maxDelay),
		maxDelay,
	)
}

func (r *apiSyncRetries) next(request reconcile.Request) (time.Duration, bool) {
	r.lock.RLock()
	defer r.lock.RUnlock()
	if !r.enabled || r.backoff == nil {
		return 0, false
	}
	return r.backoff.When(request), true
}

// resultAfterSynchronization returns the result of a reconcile request that has synchronized a resource: the request
// is requeued with the next delay when the synchronization of a resource that still exists failed with a retryable
// error. Failed deletes are not retried, once the resource is gone there is nothing left to reconcile.
func (r *apiSyncRetries) resultAfterSynchronization(
	request reconcile.Request,
	kindDisplayName string,
	action apiAction,
	syncResults synchronizationResults,
	logger logd.Logger,
) reconcile.Result {
	if action == deleteAction || !syncResults.hasRetryableSynchronizationError() {
		r.forget(request)
		return reconcile.Result{}
	}
	delay, retry := r.next(request)
	if !retry {
		return reconcile.Result{}
	}
	logger.Info(
		fmt.Sprintf(
			"The synchronization of the %s %s failed with a retryable error, retrying in %s.",
			kindDisplayName,
			request,
			delay,
		),
	)
	return reconcile.Result{RequeueAfter: delay}
}

func (r *apiSyncRetries) forget(request reconcile.Request) {
	r.lock.RLock()
	defer r.lock.RUnlock()
	if r.backoff != nil {
		r.backoff.Forget(request)
	}
}
