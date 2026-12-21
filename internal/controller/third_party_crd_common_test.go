// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllertest"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var _ = Describe("The pending synchronization jobs of third-party resources", func() {
	ctx := context.Background()

	It("replaces a pending job for the same resource", func() {
		reconciler := newThirdPartyTestReconciler()
		reconciler.enqueue(resourceWithVersion("rule", "1"), upsertAction, nil, 0)
		reconciler.enqueue(resourceWithVersion("rule", "2"), upsertAction, nil, 0)
		reconciler.enqueue(resourceWithVersion("rule", "3"), deleteAction, nil, 0)

		Expect(reconciler.pendingJobs).To(HaveLen(1))
		job := reconciler.pendingJobs[requestFor("rule")]
		Expect(job.resource.GetResourceVersion()).To(Equal("3"))
		Expect(job.action).To(Equal(deleteAction))
	})

	It("keeps separate jobs for different resources", func() {
		reconciler := newThirdPartyTestReconciler()
		reconciler.enqueue(resourceWithVersion("rule-1", "1"), upsertAction, nil, 0)
		reconciler.enqueue(resourceWithVersion("rule-2", "1"), upsertAction, nil, 0)

		Expect(reconciler.pendingJobs).To(HaveLen(2))
	})

	It("enqueues a request for every job, and only one for the same resource", func() {
		reconciler := newThirdPartyTestReconciler()
		reconciler.enqueue(resourceWithVersion("rule-1", "1"), upsertAction, nil, 0)
		reconciler.enqueue(resourceWithVersion("rule-1", "2"), upsertAction, nil, 0)
		reconciler.enqueue(resourceWithVersion("rule-2", "1"), upsertAction, nil, 0)

		Expect(reconciler.triggers.pending).To(HaveLen(2))
	})

	It("ignores a request without a pending job", func() {
		reconciler := newThirdPartyTestReconciler()

		result, err := reconciler.Reconcile(ctx, requestFor("rule"))

		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(reconcile.Result{}))
	})
})

var _ = Describe("The update event handlers of the third-party resource reconcilers", func() {
	ctx := context.Background()

	type testCase struct {
		createReconciler func() (ThirdPartyResourceReconciler, *thirdPartyApiSync)
	}

	prometheusRules := testCase{
		createReconciler: func() (ThirdPartyResourceReconciler, *thirdPartyApiSync) {
			reconciler := &PrometheusRuleReconciler{}
			reconciler.initThirdPartyApiSync(reconciler)
			return reconciler, &reconciler.thirdPartyApiSync
		},
	}
	persesDashboards := testCase{
		createReconciler: func() (ThirdPartyResourceReconciler, *thirdPartyApiSync) {
			reconciler := &PersesDashboardReconciler{}
			reconciler.initThirdPartyApiSync(reconciler)
			return reconciler, &reconciler.thirdPartyApiSync
		},
	}

	DescribeTable("enqueue a synchronization job only if the resource version has changed",
		func(tc testCase, oldResourceVersion string, newResourceVersion string, expectedPendingJobs int) {
			reconciler, apiSync := tc.createReconciler()

			reconciler.Update(
				ctx,
				event.TypedUpdateEvent[*unstructured.Unstructured]{
					ObjectOld: resourceWithVersion("resource", oldResourceVersion),
					ObjectNew: resourceWithVersion("resource", newResourceVersion),
				},
				&controllertest.TypedQueue[reconcile.Request]{},
			)

			Expect(apiSync.pendingJobs).To(HaveLen(expectedPendingJobs))
		},
		Entry("Prometheus rule, unchanged resource version", prometheusRules, "1", "1", 0),
		Entry("Prometheus rule, changed resource version", prometheusRules, "1", "2", 1),
		Entry("Perses dashboard, unchanged resource version", persesDashboards, "1", "1", 0),
		Entry("Perses dashboard, changed resource version", persesDashboards, "1", "2", 1),
	)
})

var _ = Describe("Writing synchronization results to the Dash0 monitoring resource status", func() {
	ctx := context.Background()
	logger := logd.FromContext(ctx)

	BeforeEach(func() {
		EnsureTestNamespaceExists(ctx, k8sClient)
	})

	AfterEach(func() {
		DeleteMonitoringResourceIfItExists(ctx, k8sClient)
	})

	It("keeps the results of concurrent writes for different resources", func() {
		monitoringResource := EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)
		reconcilers := []ThirdPartyResourceReconciler{
			&PrometheusRuleReconciler{Client: k8sClient, apiReader: k8sClient},
			&PersesDashboardReconciler{Client: k8sClient, apiReader: k8sClient},
		}
		const writesPerReconciler = 10
		var wg sync.WaitGroup
		for _, reconciler := range reconcilers {
			for i := range writesPerReconciler {
				wg.Go(func() {
					writeSynchronizationResultToDash0MonitoringStatus(
						ctx,
						reconciler,
						monitoringResource.DeepCopy(),
						resourceWithVersion(fmt.Sprintf("resource-%d", i), "1"),
						synchronizationResults{},
						logger,
					)
				})
			}
		}
		wg.Wait()

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(monitoringResource), monitoringResource)).To(Succeed())
		Expect(monitoringResource.Status.PrometheusRuleSynchronizationResults).To(HaveLen(writesPerReconciler))
		Expect(monitoringResource.Status.PersesDashboardSynchronizationResults).To(HaveLen(writesPerReconciler))
	})

	It("removes sub-fields of the previous result for the same resource", func() {
		monitoringResource := EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)
		reconciler := &PrometheusRuleReconciler{Client: k8sClient, apiReader: k8sClient}
		ruleResource := resourceWithVersion("rule", "1")
		qualifiedName := ruleResource.GetNamespace() + "/" + ruleResource.GetName()

		writeSynchronizationResultToDash0MonitoringStatus(
			ctx,
			reconciler,
			monitoringResource.DeepCopy(),
			ruleResource,
			synchronizationResults{validationIssues: map[string][]string{"group - alert": {"invalid"}}},
			logger,
		)
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(monitoringResource), monitoringResource)).To(Succeed())
		Expect(monitoringResource.Status.PrometheusRuleSynchronizationResults[qualifiedName].InvalidRules).To(HaveLen(1))

		writeSynchronizationResultToDash0MonitoringStatus(
			ctx,
			reconciler,
			monitoringResource.DeepCopy(),
			ruleResource,
			synchronizationResults{},
			logger,
		)
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(monitoringResource), monitoringResource)).To(Succeed())
		result := monitoringResource.Status.PrometheusRuleSynchronizationResults[qualifiedName]
		Expect(result.InvalidRules).To(BeEmpty())
		Expect(result.InvalidRulesTotal).To(Equal(0))
	})

	It("writes the complete result when the previous attempt has failed", func() {
		monitoringResource := EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)
		reconciler := &PrometheusRuleReconciler{
			Client:    &firstStatusPatchFailsClient{Client: k8sClient},
			apiReader: k8sClient,
		}
		ruleResource := resourceWithVersion("rule", "1")
		qualifiedName := ruleResource.GetNamespace() + "/" + ruleResource.GetName()

		writeSynchronizationResultToDash0MonitoringStatus(
			ctx,
			reconciler,
			monitoringResource.DeepCopy(),
			ruleResource,
			synchronizationResults{validationIssues: map[string][]string{"group - alert": {"invalid"}}},
			logger,
		)

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(monitoringResource), monitoringResource)).To(Succeed())
		result := monitoringResource.Status.PrometheusRuleSynchronizationResults[qualifiedName]
		Expect(result.SynchronizationStatus).To(Equal(dash0common.ThirdPartySynchronizationStatusFailed))
		Expect(result.InvalidRulesTotal).To(Equal(1))
		Expect(result.InvalidRules).To(HaveLen(1))
	})
})

// firstStatusPatchFailsClient lets the first status patch fail without sending it to the API server.
type firstStatusPatchFailsClient struct {
	client.Client
	failed atomic.Bool
}

func (c *firstStatusPatchFailsClient) Status() client.SubResourceWriter {
	return &firstPatchFailsStatusWriter{SubResourceWriter: c.Client.Status(), failed: &c.failed}
}

type firstPatchFailsStatusWriter struct {
	client.SubResourceWriter
	failed *atomic.Bool
}

func (w *firstPatchFailsStatusWriter) Patch(
	ctx context.Context,
	obj client.Object,
	patch client.Patch,
	opts ...client.SubResourcePatchOption,
) error {
	if w.failed.CompareAndSwap(false, true) {
		return errors.New("simulated transient error")
	}
	return w.SubResourceWriter.Patch(ctx, obj, patch, opts...)
}

func newThirdPartyTestReconciler() *PrometheusRuleReconciler {
	reconciler := &PrometheusRuleReconciler{}
	reconciler.initThirdPartyApiSync(reconciler)
	return reconciler
}

func requestFor(name string) reconcile.Request {
	return reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "test-namespace", Name: name}}
}

func resourceWithVersion(name string, resourceVersion string) *unstructured.Unstructured {
	resource := &unstructured.Unstructured{}
	resource.SetNamespace("test-namespace")
	resource.SetName(name)
	resource.SetResourceVersion(resourceVersion)
	return resource
}

func (s *thirdPartyApiSync) triggerSource() *apiSyncTriggerSource {
	return &s.triggers
}

// addPendingJob adds a pending job without enqueuing a reconcile request, so a test can call Reconcile for it directly.
func (s *thirdPartyApiSync) addPendingJob(request reconcile.Request, job *thirdPartySyncJob) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.pendingJobs == nil {
		s.pendingJobs = make(map[reconcile.Request]*thirdPartySyncJob)
	}
	s.pendingJobs[request] = job
}

func (s *thirdPartyApiSync) pendingJob(request reconcile.Request) *thirdPartySyncJob {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.pendingJobs[request]
}

// unprocessedJobs returns the number of pending jobs that have not been attempted yet.
func (s *thirdPartyApiSync) unprocessedJobs() int {
	s.lock.Lock()
	defer s.lock.Unlock()
	count := 0
	for _, job := range s.pendingJobs {
		if !job.awaitingRetry {
			count++
		}
	}
	return count
}

// waitForThirdPartyResourceSynchronizationToFinish waits until no namespace-wide resync started by
// synchronizeNamespacedResources is running anymore and every pending job has been attempted at least once, that is,
// until all synchronization work a spec has triggered has been processed and cannot spill over into the next spec.
func waitForThirdPartyResourceSynchronizationToFinish(
	namespaceResyncsInFlight *atomic.Int32,
	apiSync *thirdPartyApiSync,
) {
	GinkgoHelper()
	// A resync adds its jobs before it finishes, hence the order of the two checks.
	Eventually(func(g Gomega) {
		g.Expect(namespaceResyncsInFlight.Load()).To(BeZero())
		g.Expect(apiSync.unprocessedJobs()).To(BeZero())
	}, 10*time.Second, 20*time.Millisecond).Should(Succeed())
}
