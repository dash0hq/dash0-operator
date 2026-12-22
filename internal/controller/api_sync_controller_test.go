// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	. "github.com/dash0hq/dash0-operator/test/util"
)

var _ = Describe("The shared API sync controller", func() {
	ctx := context.Background()

	var (
		backend *transformationRuleTestAPI
		kube    client.Client
		r       *TelemetryTransformationRuleReconciler
		request reconcile.Request
	)

	BeforeEach(func() {
		backend = &transformationRuleTestAPI{rules: map[string]transformationRuleTestEntry{}, fail: map[string]int{}}
		resource := transformationRuleTestResource()
		scheme := runtime.NewScheme()
		Expect(dash0v1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(dash0v1beta1.AddToScheme(scheme)).To(Succeed())
		monitoring := &dash0v1beta1.Dash0Monitoring{ObjectMeta: metav1.ObjectMeta{Name: "monitoring", Namespace: "namespace"}}
		kube = fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(resource).WithObjects(resource, monitoring).Build()
		request = reconcile.Request{NamespacedName: client.ObjectKeyFromObject(resource)}
	})

	setUp := func(handler http.Handler) {
		server := httptest.NewServer(handler)
		DeferCleanup(server.Close)
		r = NewTelemetryTransformationRuleReconciler(kube, kube, "cluster-uid", NewLeaderElectionAwareMock(true),
			NewApiClientPool(dash0apiclient.NewTransport(dash0apiclient.WithTransportMaxRetries(0)), "test"))
		r.defaultApiConfigs.Set([]ApiConfig{{Endpoint: server.URL + "/", Dataset: "production", Token: AuthorizationTokenTest}})
	}

	reconcileAndExpectRequeueAfter := func(expected time.Duration) {
		GinkgoHelper()
		result, err := r.Reconcile(ctx, request)
		Expect(err).ToNot(HaveOccurred())
		Expect(result.RequeueAfter).To(Equal(expected))
	}

	It("never reconciles the same resource twice at the same time and merges queued requests", func() {
		api := &blockingApi{next: backend, release: make(chan struct{})}
		setUp(api)
		startApiSyncTestController(ctx, r)

		r.triggers.add(request, 0)
		Eventually(api.inFlight.Load).Should(Equal(int32(1)))
		for range 3 {
			r.triggers.add(request, 0)
		}
		close(api.release)

		Eventually(api.requests.Load).Should(Equal(int32(2)))
		Consistently(api.requests.Load, 300*time.Millisecond).Should(Equal(int32(2)))
		Expect(api.maxInFlight.Load()).To(Equal(int32(1)))
	})

	It("requeues a retryable failure with a growing delay, and starts over after a success", func() {
		setUp(backend)
		backend.fail[http.MethodPut] = http.StatusServiceUnavailable
		reconcileAndExpectRequeueAfter(synchronizationRetryBaseDelay)
		reconcileAndExpectRequeueAfter(2 * synchronizationRetryBaseDelay)

		delete(backend.fail, http.MethodPut)
		reconcileAndExpectRequeueAfter(0)

		backend.fail[http.MethodPut] = http.StatusTooManyRequests
		reconcileAndExpectRequeueAfter(synchronizationRetryBaseDelay)
	})

	It("caps the delay between retries at the configured maximum", func() {
		setUp(backend)
		r.retries.configure(SynchronizationRetrySettings{Enabled: true, MaxDelay: 15 * time.Second})
		backend.fail[http.MethodPut] = http.StatusServiceUnavailable
		reconcileAndExpectRequeueAfter(synchronizationRetryBaseDelay)
		reconcileAndExpectRequeueAfter(15 * time.Second)
		reconcileAndExpectRequeueAfter(15 * time.Second)
	})

	DescribeTable("does not requeue failures that are not retried", func(status int) {
		setUp(backend)
		backend.fail[http.MethodPut] = status
		reconcileAndExpectRequeueAfter(0)
	},
		Entry("validation", http.StatusBadRequest),
		Entry("authorization", http.StatusForbidden),
		Entry("conflict", http.StatusConflict),
	)

	It("does not requeue when retries are disabled", func() {
		setUp(backend)
		r.retries.configure(SynchronizationRetrySettings{Enabled: false})
		backend.fail[http.MethodPut] = http.StatusServiceUnavailable
		reconcileAndExpectRequeueAfter(0)
	})

	It("does not retry a failed delete of a resource that has been deleted", func() {
		setUp(backend)
		reconcileAndExpectRequeueAfter(0)
		resource := &dash0v1alpha1.Dash0TelemetryTransformationRule{}
		Expect(kube.Get(ctx, request.NamespacedName, resource)).To(Succeed())
		Expect(kube.Delete(ctx, resource)).To(Succeed())
		backend.fail[http.MethodDelete] = http.StatusServiceUnavailable
		reconcileAndExpectRequeueAfter(0)
	})

	It("buffers triggers until the controller starts, keeping the shortest delay per request", func() {
		source := &apiSyncTriggerSource{}
		first := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "namespace", Name: "first"}}
		second := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "namespace", Name: "second"}}
		source.add(first, time.Hour)
		source.add(first, 0)
		source.add(second, 0)

		queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		DeferCleanup(queue.ShutDown)
		Expect(queue.Len()).To(Equal(0))
		Expect(source.Start(ctx, queue)).To(Succeed())
		Eventually(queue.Len).Should(Equal(2))

		third := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "namespace", Name: "third"}}
		source.add(third, 0)
		Eventually(queue.Len).Should(Equal(3))
	})

	Describe("resynchronization after a failed precondition", func() {
		puts := func() int {
			backend.mu.Lock()
			defer backend.mu.Unlock()
			return backend.creates + backend.updates
		}

		reconcileAndExpectNoRequest := func() {
			GinkgoHelper()
			reconcileAndExpectRequeueAfter(0)
			Expect(puts()).To(Equal(0))
		}

		deleteMonitoringResource := func() *dash0v1beta1.Dash0Monitoring {
			GinkgoHelper()
			monitoring := &dash0v1beta1.Dash0Monitoring{}
			Expect(kube.Get(ctx, types.NamespacedName{Namespace: "namespace", Name: "monitoring"}, monitoring)).To(Succeed())
			Expect(kube.Delete(ctx, monitoring)).To(Succeed())
			monitoring.ResourceVersion = ""
			return monitoring
		}

		It("synchronizes skipped resources once when the monitoring resource appears", func() {
			setUp(backend)
			monitoring := deleteMonitoringResource()
			reconcileAndExpectNoRequest()

			startApiSyncTestController(ctx, r)
			Expect(kube.Create(ctx, monitoring)).To(Succeed())
			r.SetSynchronizationEnabled(ctx, "other-namespace", monitoring, logd.FromContext(ctx))
			Consistently(puts, 200*time.Millisecond).Should(Equal(0))
			r.SetSynchronizationEnabled(ctx, "namespace", monitoring, logd.FromContext(ctx))
			Eventually(puts).Should(Equal(1))

			r.SetSynchronizationEnabled(ctx, "namespace", monitoring, logd.FromContext(ctx))
			Consistently(puts, 200*time.Millisecond).Should(Equal(1))
		})

		It("synchronizes resources again that have been skipped although the API config has not changed", func() {
			setUp(backend)
			apiConfigs := r.defaultApiConfigs.Get()
			r.namespacedApiConfigs.Set("namespace", apiConfigs)
			monitoring := deleteMonitoringResource()
			reconcileAndExpectNoRequest()

			startApiSyncTestController(ctx, r)
			Expect(kube.Create(ctx, monitoring)).To(Succeed())
			r.SetNamespacedApiConfigs(ctx, "namespace", apiConfigs, logd.FromContext(ctx))
			r.SetSynchronizationEnabled(ctx, "namespace", monitoring, logd.FromContext(ctx))
			Eventually(puts).Should(Equal(1))
		})

		It("does not synchronize a namespace again in which no resource has been skipped", func() {
			setUp(backend)
			reconcileAndExpectRequeueAfter(0)
			Expect(puts()).To(Equal(1))
			startApiSyncTestController(ctx, r)
			r.SetSynchronizationEnabled(ctx, "namespace", nil, logd.FromContext(ctx))
			Consistently(puts, 200*time.Millisecond).Should(Equal(1))
		})

		It("requeues a resource when the monitoring resource cannot be read", func() {
			failLookup := true
			kube = interceptor.NewClient(kube.(client.WithWatch), interceptor.Funcs{
				List: func(
					ctx context.Context,
					next client.WithWatch,
					list client.ObjectList,
					opts ...client.ListOption,
				) error {
					if _, isMonitoringList := list.(*dash0v1beta1.Dash0MonitoringList); isMonitoringList && failLookup {
						return errors.New("test failure")
					}
					return next.List(ctx, list, opts...)
				},
			})
			setUp(backend)
			reconcileAndExpectRequeueAfter(synchronizationRetryBaseDelay)
			reconcileAndExpectRequeueAfter(2 * synchronizationRetryBaseDelay)
			Expect(puts()).To(Equal(0))

			failLookup = false
			reconcileAndExpectRequeueAfter(0)
			Expect(puts()).To(Equal(1))
		})
	})

	Describe("resynchronization of the resources of a dataset", func() {
		var datasetReconciler *DatasetReconciler

		createsAndUpdates := func() int {
			backend.mu.Lock()
			defer backend.mu.Unlock()
			return backend.creates + backend.updates
		}

		BeforeEach(func() {
			setUp(backend)
			datasetReconciler = NewDatasetReconciler(kube, kube, "cluster-uid", NewLeaderElectionAwareMock(true), nil)
			SynchronizeResourcesWhenDatasetIsCreated([]ApiSyncController{r, datasetReconciler})
			startApiSyncTestController(ctx, r)
		})

		It("synchronizes all resources when the default API config uses the dataset", func() {
			datasetReconciler.onDatasetCreated(ctx, "other", logd.FromContext(ctx))
			Consistently(createsAndUpdates, 200*time.Millisecond).Should(Equal(0))
			datasetReconciler.onDatasetCreated(ctx, "production", logd.FromContext(ctx))
			Eventually(createsAndUpdates).Should(Equal(1))
		})

		It("synchronizes the resources of a namespace when its API config uses the dataset", func() {
			apiConfigs := r.defaultApiConfigs.Get()
			r.defaultApiConfigs.Clear()
			r.namespacedApiConfigs.Set("namespace", apiConfigs)
			datasetReconciler.onDatasetCreated(ctx, "production", logd.FromContext(ctx))
			Eventually(createsAndUpdates).Should(Equal(1))
		})

		It("does not synchronize resources that do not belong to a dataset", func() {
			r.config.organizationScoped = true
			datasetReconciler.onDatasetCreated(ctx, "production", logd.FromContext(ctx))
			Consistently(createsAndUpdates, 200*time.Millisecond).Should(Equal(0))
		})
	})

	DescribeTable("names the reconcile request metric after the kind", func(kind string, expected string) {
		Expect(reconcileRequestMetricName(kind)).To(Equal(expected))
	},
		Entry(nil, "Dash0Dataset", "dataset.reconcile_requests"),
		Entry(nil, "Dash0GenerativeAiEvaluation", "generativeaievaluation.reconcile_requests"),
		Entry(nil, "Dash0NotificationChannel", "notificationchannel.reconcile_requests"),
		Entry(nil, "Dash0SamplingRule", "samplingrule.reconcile_requests"),
		Entry(nil, "Dash0SignalToMetrics", "signaltometrics.reconcile_requests"),
		Entry(nil, "SLO", "slo.reconcile_requests"),
		Entry(nil, "Dash0SpamFilter", "spamfilter.reconcile_requests"),
		Entry(nil, "Dash0SyntheticCheck", "syntheticcheck.reconcile_requests"),
		Entry(nil, "Dash0Team", "team.reconcile_requests"),
		Entry(nil, "Dash0TelemetryTransformationRule", "telemetrytransformationrule.reconcile_requests"),
		Entry(nil, "Dash0TimeSeriesAggregation", "timeseriesaggregation.reconcile_requests"),
		Entry(nil, "Dash0View", "view.reconcile_requests"),
	)
})

var _ = DescribeTable(
	"retryable HTTP status codes",
	func(httpStatusCode int, expectedRetryable bool) {
		Expect(isRetryableHttpStatusCode(httpStatusCode)).To(Equal(expectedRetryable))
	},
	Entry("server error", 503, true),
	Entry("rate limiting", 429, true),
	Entry("transport-level error (no status code)", 0, true),
	Entry("client error", 400, false),
	Entry("conflict", 409, false),
)

// apiSyncTestTarget is a reconciler with an embedded apiSyncController or thirdPartyApiSync.
type apiSyncTestTarget interface {
	reconcile.Reconciler
	triggerSource() *apiSyncTriggerSource
}

func (c *apiSyncController[T]) triggerSource() *apiSyncTriggerSource {
	return &c.triggers
}

// startApiSyncTestController runs a controller for the given reconciler until the end of the current spec. The
// controller only processes the requests of the reconciler's apiSyncTriggerSource, so it needs no cache; tests
// simulate watch events by calling Reconcile directly.
func startApiSyncTestController(ctx context.Context, target apiSyncTestTarget) {
	GinkgoHelper()
	testController, err := controller.NewTypedUnmanaged(
		"api-sync-test",
		controller.TypedOptions[reconcile.Request]{
			Reconciler:         target,
			SkipNameValidation: new(true),
		},
	)
	Expect(err).ToNot(HaveOccurred())
	Expect(testController.Watch(target.triggerSource())).To(Succeed())
	controllerCtx, stopController := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		defer GinkgoRecover()
		Expect(testController.Start(controllerCtx)).To(Succeed())
	}()
	DeferCleanup(func() {
		stopController()
		<-stopped
	})
}

// blockingApi holds every request until release is closed, and records how many requests are in flight at the same
// time.
type blockingApi struct {
	next        http.Handler
	release     chan struct{}
	requests    atomic.Int32
	inFlight    atomic.Int32
	maxInFlight atomic.Int32
}

func (a *blockingApi) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	a.requests.Add(1)
	inFlight := a.inFlight.Add(1)
	defer a.inFlight.Add(-1)
	for {
		maxInFlight := a.maxInFlight.Load()
		if inFlight <= maxInFlight || a.maxInFlight.CompareAndSwap(maxInFlight, inFlight) {
			break
		}
	}
	<-a.release
	a.next.ServeHTTP(w, request)
}
