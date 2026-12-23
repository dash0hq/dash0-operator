// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	prometheusv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllertest"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	"github.com/h2non/gock"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

const (
	checkRuleOriginPattern            = "dash0-operator_%s_test-dataset_test-namespace_test-rule_%s_%s"
	checkRuleOriginPatternAlternative = "dash0-operator_%s_test-dataset-alt_test-namespace_test-rule_%s_%s"
)

var (
	prometheusRuleCrd *apiextensionsv1.CustomResourceDefinition

	checkRuleApiBasePath     = "/api/alerting/check-rules/"
	recordingRuleApiBasePath = "/api/recording-rules/"

	defaultRuleObjectMeta = metav1.ObjectMeta{
		Name:      "test-rule",
		Namespace: TestNamespaceName,
	}
)

type checkRuleRequestExpectation struct {
	group string
	alert string
}

type ruleWithExpectedOrigin struct {
	itemName string
	origin   string
}

var _ = Describe(
	"The Prometheus rule controller", Ordered, func() {
		ctx := context.Background()
		logger := logd.FromContext(ctx)
		var clusterId string

		BeforeAll(
			func() {
				EnsureTestNamespaceExists(ctx, k8sClient)
				EnsureOperatorNamespaceExists(ctx, k8sClient)
				clusterId = string(cluster.ReadPseudoClusterUid(ctx, k8sClient, logger))
			},
		)

		Describe(
			"the Prometheus rule CRD reconciler", func() {

				AfterEach(
					func() {
						deletePrometheusRuleCrdIfItExists(ctx)
					},
				)

				It(
					"does not start watching Prometheus rules if the CRD does not exist and neither API endpoint nor auth token have been provided",
					func() {
						prometheusRuleCrdReconciler := createPrometheusRuleCrdReconciler()
						Expect(prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
					},
				)

				It(
					"does not start watching Prometheus rules if the CRD does not exist and the auth token has not been provided",
					func() {
						prometheusRuleCrdReconciler := createPrometheusRuleCrdReconciler()
						Expect(prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())
						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
								},
							}, logger,
						)
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
					},
				)

				It(
					"does not start watching Prometheus rules if the CRD does not exist and the API endpoint has not been provided",
					func() {
						prometheusRuleCrdReconciler := createPrometheusRuleCrdReconciler()
						Expect(prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())
						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Token: AuthorizationTokenTest,
								},
							}, logger,
						)
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
					},
				)

				It(
					"does not start watching Prometheus rules if the API endpoint & auth token have been provided but the CRD does not exist",
					func() {
						prometheusRuleCrdReconciler := createPrometheusRuleCrdReconciler()
						Expect(prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())
						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
									Token:    AuthorizationTokenTest,
								},
							}, logger,
						)
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
					},
				)

				It(
					"does not start watching Prometheus rules if the CRD exists but the auth token has not been provided",
					func() {
						prometheusRuleCrdReconciler := createPrometheusRuleCrdReconciler()
						ensurePrometheusRuleCrdExists(ctx)
						Expect(prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())
						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
								},
							}, logger,
						)
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
					},
				)

				It(
					"does not start watching Prometheus rules if the CRD exists but the API endpoint has not been provided",
					func() {
						prometheusRuleCrdReconciler := createPrometheusRuleCrdReconciler()
						ensurePrometheusRuleCrdExists(ctx)
						Expect(prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())
						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Token: AuthorizationTokenTest,
								},
							}, logger,
						)
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
					},
				)

				It(
					"starts watching Prometheus rules if the CRD exists and the API endpoint and auth token have been provided",
					func() {
						ensurePrometheusRuleCrdExists(ctx)
						prometheusRuleCrdReconciler := createPrometheusRuleCrdReconciler()
						Expect(prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
									Token:    AuthorizationTokenTest,
								},
							}, logger,
						)
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeTrue())
					},
				)

				It(
					"starts watching Prometheus rules if the API endpoint and auth token have been provided and the CRD is created later on",
					func() {
						prometheusRuleCrdReconciler := createPrometheusRuleCrdReconciler()
						Expect(prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())

						// provide the API endpoint and the auth token first
						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
									Token:    AuthorizationTokenTest,
								},
							}, logger,
						)

						// create the CRD a bit later
						time.Sleep(100 * time.Millisecond)
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
						ensurePrometheusRuleCrdExists(ctx)
						// watches are not triggered in unit tests
						prometheusRuleCrdReconciler.Create(
							ctx,
							event.TypedCreateEvent[client.Object]{
								Object: prometheusRuleCrd,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						// verify that the controller starts watching when it sees the CRD being created
						Eventually(
							func(g Gomega) {
								g.Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeTrue())
							},
						).Should(Succeed())
					},
				)

				It(
					"stops watching Prometheus rules if the CRD is deleted", func() {
						prometheusRuleCrdReconciler := createPrometheusRuleCrdReconciler()
						ensurePrometheusRuleCrdExists(ctx)
						Expect(prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
									Token:    AuthorizationTokenTest,
								},
							}, logger,
						)
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeTrue())

						deletePrometheusRuleCrdIfItExists(ctx)
						// watches are not triggered in unit tests
						prometheusRuleCrdReconciler.Delete(
							ctx,
							event.TypedDeleteEvent[client.Object]{
								Object: prometheusRuleCrd,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)
						Eventually(
							func(g Gomega) {
								Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
							},
						).Should(Succeed())
					},
				)

				It(
					"tracks per-namespace sync-enabled state and clears it on removal",
					func() {
						crdReconciler := createPrometheusRuleCrdReconciler()
						Expect(crdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())
						reconciler := crdReconciler.prometheusRuleReconciler
						namespace := TestNamespaceName

						syncDisabled := &dash0v1beta1.Dash0Monitoring{}
						syncDisabled.Spec.SynchronizePrometheusRules = new(bool) // false

						syncEnabled := &dash0v1beta1.Dash0Monitoring{}
						// nil means default=true

						By("First call with sync disabled — stores false, no resync")
						crdReconciler.SetSynchronizationEnabled(ctx, namespace, syncDisabled, logger)
						val, ok := reconciler.namespacedSyncEnabled.Load(namespace)
						Expect(ok).To(BeTrue())
						Expect(val).To(BeFalse())

						By("Second call still disabled — no state change")
						crdReconciler.SetSynchronizationEnabled(ctx, namespace, syncDisabled, logger)
						val, _ = reconciler.namespacedSyncEnabled.Load(namespace)
						Expect(val).To(BeFalse())

						By("Transition to enabled — state updated")
						crdReconciler.SetSynchronizationEnabled(ctx, namespace, syncEnabled, logger)
						val, _ = reconciler.namespacedSyncEnabled.Load(namespace)
						Expect(val).To(BeTrue())

						By("Already enabled — no state change")
						crdReconciler.SetSynchronizationEnabled(ctx, namespace, syncEnabled, logger)
						val, _ = reconciler.namespacedSyncEnabled.Load(namespace)
						Expect(val).To(BeTrue())

						By("RemoveNamespacedApiConfigs does not clear the sync-enabled state")
						reconciler.namespacedApiConfigs.Set(namespace, []ApiConfig{{Endpoint: "x", Token: "t"}})
						crdReconciler.RemoveNamespacedApiConfigs(ctx, namespace, logger)
						val, _ = reconciler.namespacedSyncEnabled.Load(namespace)
						Expect(val).To(BeTrue())

						By("RemoveSynchronizationEnabled clears the sync-enabled state")
						crdReconciler.RemoveSynchronizationEnabled(namespace)
						_, ok = reconciler.namespacedSyncEnabled.Load(namespace)
						Expect(ok).To(BeFalse())
					},
				)

				It(
					"can cope with multiple consecutive create & delete events", func() {
						prometheusRuleCrdReconciler := createPrometheusRuleCrdReconciler()
						Expect(prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())
						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
									Token:    AuthorizationTokenTest,
								},
							}, logger,
						)

						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
						ensurePrometheusRuleCrdExists(ctx)
						prometheusRuleCrdReconciler.Create(
							ctx,
							event.TypedCreateEvent[client.Object]{
								Object: prometheusRuleCrd,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)
						Eventually(
							func(g Gomega) {
								g.Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeTrue())
							},
						).Should(Succeed())

						deletePrometheusRuleCrdIfItExists(ctx)
						prometheusRuleCrdReconciler.Delete(
							ctx,
							event.TypedDeleteEvent[client.Object]{
								Object: prometheusRuleCrd,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)
						Eventually(
							func(g Gomega) {
								g.Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeFalse())
							},
						).Should(Succeed())

						ensurePrometheusRuleCrdExists(ctx)
						prometheusRuleCrdReconciler.Create(
							ctx,
							event.TypedCreateEvent[client.Object]{
								Object: prometheusRuleCrd,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)
						Eventually(
							func(g Gomega) {
								g.Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeTrue())
							},
						).Should(Succeed())
					},
				)
			},
		)

		Describe(
			"the Prometheus rule resource reconciler", func() {
				var prometheusRuleCrdReconciler *PrometheusRuleCrdReconciler
				var prometheusRuleReconciler *PrometheusRuleReconciler

				BeforeAll(
					func() {
						prometheusRuleCrdReconciler = createPrometheusRuleCrdReconciler()
						ensurePrometheusRuleCrdExists(ctx)

						Expect(prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, k8sClient, logger)).To(Succeed())
					},
				)

				BeforeEach(
					func() {
						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
									Token:    AuthorizationTokenTest,
								},
							}, logger,
						)
						Expect(isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler)).To(BeTrue())
						prometheusRuleReconciler = prometheusRuleCrdReconciler.prometheusRuleReconciler
						startApiSyncTestController(ctx, prometheusRuleReconciler)
					},
				)

				AfterEach(
					func() {
						prometheusRuleCrdReconciler.RemoveNamespacedApiConfigs(ctx, TestNamespaceName, logger)
						waitForThirdPartyResourceSynchronizationToFinish(
							&prometheusRuleReconciler.namespaceResyncsInFlight,
							&prometheusRuleReconciler.thirdPartyApiSync,
						)
						VerifyNoUnmatchedGockRequests()
						DeleteMonitoringResourceIfItExists(ctx, k8sClient)
					},
				)

				AfterAll(
					func() {
						deletePrometheusRuleCrdIfItExists(ctx)
					},
				)

				It(
					"it ignores Prometheus rule resource changes if no Dash0 monitoring resource exists in the namespace",
					func() {
						expectCheckRulePutRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						Expect(gock.IsPending()).To(BeTrue())
					},
				)

				It(
					"it ignores Prometheus rule resource changes if synchronization is disabled via the Dash0 monitoring resource",
					func() {
						monitoringResource := EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)
						monitoringResource.Spec.SynchronizePrometheusRules = new(false)
						Expect(k8sClient.Update(ctx, monitoringResource)).To(Succeed())

						expectCheckRulePutRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyNoPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(ctx, k8sClient)
						Expect(gock.IsPending()).To(BeTrue())
					},
				)

				It(
					"it ignores Prometheus rule resource changes if the API endpoint is not configured", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectCheckRulePutRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						defer gock.Off()

						prometheusRuleCrdReconciler.RemoveDefaultApiConfigs(ctx, logger)

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyNoPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(ctx, k8sClient)
						Expect(gock.IsPending()).To(BeTrue())
					},
				)

				It(
					"creates check rules", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchOriginsGetRequest(clusterId)
						expectCheckRulePutRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							defaultExpectedPrometheusSyncResult(clusterId),
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"keeps a rule whose synchronization failed with a retryable error for the next attempt, which "+
						"synchronizes the current state of the rule and fetches the existing origins again", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)
						ruleResource := createDefaultPrometheusRuleResource()
						Expect(k8sClient.Create(ctx, ruleResource.DeepCopy())).To(Succeed())
						DeferCleanup(func() {
							Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, ruleResource.DeepCopy()))).To(Succeed())
						})
						request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&ruleResource)}
						prometheusRuleReconciler.retries.forget(request)
						prometheusRuleReconciler.addPendingJob(request, &thirdPartySyncJob{
							resource:           &ruleResource,
							action:             upsertAction,
							originsInNamespace: newExistingOriginsInNamespace(TestNamespaceName),
						})
						defer gock.Off()

						expectFetchExistingRuleOriginsGetRequests(
							ApiEndpointTest,
							AuthorizationHeaderTest,
							DatasetCustomTest,
							fmt.Sprintf("dash0-operator_%s_%s_%s_", clusterId, DatasetCustomTest, TestNamespaceName),
							nil,
							nil,
						)
						expectAllRuleRequestsWithHttpStatus(http.MethodPut, http.StatusServiceUnavailable)
						result, err := prometheusRuleReconciler.Reconcile(ctx, request)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{RequeueAfter: synchronizationRetryBaseDelay}))
						job := prometheusRuleReconciler.pendingJob(request)
						Expect(job).NotTo(BeNil())
						Expect(job.awaitingRetry).To(BeTrue())
						Expect(job.originsInNamespace).To(BeNil())
						Expect(gock.IsDone()).To(BeTrue())

						expectFetchOriginsGetRequest(clusterId)
						expectCheckRulePutRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						result, err = prometheusRuleReconciler.Reconcile(ctx, request)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))
						Expect(prometheusRuleReconciler.pendingJob(request)).To(BeNil())
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"drops a rule that awaits a retry when it no longer exists", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)
						ruleResource := createDefaultPrometheusRuleResource()
						request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&ruleResource)}
						prometheusRuleReconciler.addPendingJob(request, &thirdPartySyncJob{
							resource:      &ruleResource,
							action:        upsertAction,
							awaitingRetry: true,
						})

						result, err := prometheusRuleReconciler.Reconcile(ctx, request)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))
						Expect(prometheusRuleReconciler.pendingJob(request)).To(BeNil())
					},
				)

				It(
					"does not retry the deletion of a rule that failed with a retryable error", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)
						ruleResource := createDefaultPrometheusRuleResource()
						request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&ruleResource)}
						prometheusRuleReconciler.addPendingJob(request, &thirdPartySyncJob{
							resource: &ruleResource,
							action:   deleteAction,
						})
						defer gock.Off()

						expectFetchExistingOriginsForDefaultRuleResource(clusterId)
						expectAllRuleRequestsWithHttpStatus(http.MethodDelete, http.StatusServiceUnavailable)
						result, err := prometheusRuleReconciler.Reconcile(ctx, request)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))
						Expect(prometheusRuleReconciler.pendingJob(request)).To(BeNil())
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"creates check rules with namespaced config from the monitoring resource", func() {
						monitoringResource := DefaultMonitoringResourceWithCustomApiConfigAndToken(
							MonitoringResourceQualifiedName,
							ApiEndpointTestAlternative,
							DatasetCustomTestAlternative,
							AuthorizationTokenTestAlternative,
						)
						EnsureMonitoringResourceWithSpecExistsAndIsAvailable(ctx, k8sClient, monitoringResource.Spec)

						expectFetchOriginsGetRequestCustom(
							clusterId,
							ApiEndpointTestAlternative,
							AuthorizationHeaderTestAlternative,
							DatasetCustomTestAlternative,
						)
						expectCheckRulePutRequestsCustom(
							clusterId,
							ApiEndpointTestAlternative,
							AuthorizationHeaderTestAlternative,
							DatasetCustomTestAlternative,
							defaultCheckRuleRequests(),
						)
						expectRecordingRulePutRequestsCustom(
							clusterId,
							ApiEndpointTestAlternative,
							AuthorizationHeaderTestAlternative,
							DatasetCustomTestAlternative,
							defaultRecordingRuleRequests(),
						)
						defer gock.Off()

						prometheusRuleCrdReconciler.SetNamespacedApiConfigs(
							ctx, TestNamespaceName, []ApiConfig{
								{
									Endpoint: ApiEndpointTestAlternative,
									Dataset:  DatasetCustomTestAlternative,
									Token:    AuthorizationTokenTestAlternative,
								},
							}, logger,
						)

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							expectedPrometheusSyncResult(
								clusterId,
								ApiEndpointStandardizedTestAlternative,
								DatasetCustomTestAlternative,
								checkRuleOriginPatternAlternative,
							),
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"creates check rules with two API configs (multi-export)", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						// Expect GET + PUT requests for both API configs
						expectFetchOriginsGetRequest(clusterId)
						expectCheckRulePutRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						expectFetchOriginsGetRequestCustom(
							clusterId,
							ApiEndpointTestAlternative,
							AuthorizationHeaderTestAlternative,
							DatasetCustomTestAlternative,
						)
						expectCheckRulePutRequestsCustom(
							clusterId,
							ApiEndpointTestAlternative,
							AuthorizationHeaderTestAlternative,
							DatasetCustomTestAlternative,
							defaultCheckRuleRequests(),
						)
						expectRecordingRulePutRequestsCustom(
							clusterId,
							ApiEndpointTestAlternative,
							AuthorizationHeaderTestAlternative,
							DatasetCustomTestAlternative,
							defaultRecordingRuleRequests(),
						)
						defer gock.Off()

						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
									Token:    AuthorizationTokenTest,
								},
								{
									Endpoint: ApiEndpointTestAlternative,
									Dataset:  DatasetCustomTestAlternative,
									Token:    AuthorizationTokenTestAlternative,
								},
							}, logger,
						)

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleMultiExportSynchronizationResult(
							ctx,
							k8sClient,
							dash0common.PrometheusRuleSynchronizationResult{
								SynchronizationStatus: dash0common.ThirdPartySynchronizationStatusSuccessful,
								AlertingRulesTotal:    4,
								RecordingRulesTotal:   1,
								InvalidRulesTotal:     0,
								InvalidRules:          nil,
								SynchronizationResults: []dash0common.PrometheusRuleSynchronizationResultPerEndpointAndDataset{
									{
										Dash0ApiEndpoint:       ApiEndpointStandardizedTest,
										Dash0Dataset:           DatasetCustomTest,
										SynchronizedRulesTotal: 5,
										SynchronizedRulesAttributes: map[string]dash0common.PrometheusRuleSynchronizedRuleAttributes{
											"dash0/group-1 - rule-1-1": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-1"),
											},
											"dash0/group-1 - rule-1-2": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-2"),
											},
											"dash0/group-1 - rule-1-3": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-3"),
											},
											"dash0/group-2 - rule-2-1": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-2", "rule-2-1"),
											},
											"dash0/group-2 - rule-2-2": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-2", "rule-2-2"),
											},
										},
										SynchronizationErrorsTotal: 0,
										SynchronizationErrors:      nil,
									},
									{
										Dash0ApiEndpoint:       ApiEndpointStandardizedTestAlternative,
										Dash0Dataset:           DatasetCustomTestAlternative,
										SynchronizedRulesTotal: 5,
										SynchronizedRulesAttributes: map[string]dash0common.PrometheusRuleSynchronizedRuleAttributes{
											"dash0/group-1 - rule-1-1": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPatternAlternative, clusterId, "dash0|group-1", "rule-1-1"),
											},
											"dash0/group-1 - rule-1-2": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPatternAlternative, clusterId, "dash0|group-1", "rule-1-2"),
											},
											"dash0/group-1 - rule-1-3": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPatternAlternative, clusterId, "dash0|group-1", "rule-1-3"),
											},
											"dash0/group-2 - rule-2-1": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPatternAlternative, clusterId, "dash0|group-2", "rule-2-1"),
											},
											"dash0/group-2 - rule-2-2": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPatternAlternative, clusterId, "dash0|group-2", "rule-2-2"),
											},
										},
										SynchronizationErrorsTotal: 0,
										SynchronizationErrors:      nil,
									},
								},
							},
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"creates check rules with two API configs where one fails (partially-successful)", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						// First API config succeeds
						expectFetchOriginsGetRequest(clusterId)
						expectCheckRulePutRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())

						// Second API config fails (all PUT requests return 503)
						expectFetchOriginsGetRequestCustom(
							clusterId,
							ApiEndpointTestAlternative,
							AuthorizationHeaderTestAlternative,
							DatasetCustomTestAlternative,
						)
						for _, expectedRequest := range defaultCheckRuleRequests() {
							origin :=
								fmt.Sprintf(
									"dash0-operator_%s_%s_test-namespace_test-rule_%s_%s",
									clusterId,
									DatasetCustomTestAlternative,
									strings.ReplaceAll(expectedRequest.group, "/", "|"),
									expectedRequest.alert,
								)
							expectedPath := fmt.Sprintf("%s.*%s", checkRuleApiBasePath, origin)
							gock.New(ApiEndpointTestAlternative).
								Put(expectedPath).
								MatchHeader("Authorization", AuthorizationHeaderTestAlternative).
								MatchParam("dataset", DatasetCustomTestAlternative).
								Times(3). // 3 retries
								Reply(503).
								JSON(map[string]string{})
						}
						// Recording rule PUT also fails on the second config
						for _, expectedRequest := range defaultRecordingRuleRequests() {
							origin :=
								fmt.Sprintf(
									"dash0-operator_%s_%s_test-namespace_test-rule_%s_%s",
									clusterId,
									DatasetCustomTestAlternative,
									strings.ReplaceAll(expectedRequest.group, "/", "|"),
									expectedRequest.alert,
								)
							expectedPath := fmt.Sprintf("%s.*%s", recordingRuleApiBasePath, origin)
							gock.New(ApiEndpointTestAlternative).
								Put(expectedPath).
								MatchHeader("Authorization", AuthorizationHeaderTestAlternative).
								MatchParam("dataset", DatasetCustomTestAlternative).
								Times(3). // 3 retries
								Reply(503).
								JSON(map[string]string{})
						}
						defer gock.Off()

						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
									Token:    AuthorizationTokenTest,
								},
								{
									Endpoint: ApiEndpointTestAlternative,
									Dataset:  DatasetCustomTestAlternative,
									Token:    AuthorizationTokenTestAlternative,
								},
							}, logger,
						)

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						Eventually(
							func(g Gomega) {
								monRes := LoadMonitoringResourceOrFail(ctx, k8sClient, g)
								results := monRes.Status.PrometheusRuleSynchronizationResults
								g.Expect(results).NotTo(BeNil())
								g.Expect(results).To(HaveLen(1))
								result := results[fmt.Sprintf("%s/%s", TestNamespaceName, "test-rule")]
								g.Expect(result.SynchronizationStatus).To(
									Equal(dash0common.ThirdPartySynchronizationStatusPartiallySuccessful),
								)
								g.Expect(result.SynchronizationResults).To(HaveLen(2))
							},
						).Should(Succeed())

						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"deletes check rules with two API configs (multi-export)", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						// Expect DELETE requests for both API configs
						expectFetchExistingOriginsForDefaultRuleResource(clusterId)
						expectFetchExistingOriginsForDefaultRuleResourceCustom(
							clusterId,
							ApiEndpointTestAlternative,
							AuthorizationHeaderTestAlternative,
							DatasetCustomTestAlternative,
							defaultCheckRuleRequests(),
							defaultRecordingRuleRequests(),
						)
						expectCheckRuleDeleteRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRuleDeleteRequests(clusterId, defaultRecordingRuleRequests())
						expectCheckRuleDeleteRequestsCustom(
							clusterId,
							ApiEndpointTestAlternative,
							AuthorizationHeaderTestAlternative,
							DatasetCustomTestAlternative,
							defaultCheckRuleRequests(),
							http.StatusOK,
						)
						expectRecordingRuleDeleteRequestsCustom(
							clusterId,
							ApiEndpointTestAlternative,
							AuthorizationHeaderTestAlternative,
							DatasetCustomTestAlternative,
							defaultRecordingRuleRequests(),
							http.StatusOK,
						)
						defer gock.Off()

						prometheusRuleCrdReconciler.SetDefaultApiConfigs(
							ctx, []ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
									Token:    AuthorizationTokenTest,
								},
								{
									Endpoint: ApiEndpointTestAlternative,
									Dataset:  DatasetCustomTestAlternative,
									Token:    AuthorizationTokenTestAlternative,
								},
							}, logger,
						)

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Delete(
							ctx,
							event.TypedDeleteEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						Eventually(
							func(g Gomega) {
								monRes := LoadMonitoringResourceOrFail(ctx, k8sClient, g)
								results := monRes.Status.PrometheusRuleSynchronizationResults
								g.Expect(results).NotTo(BeNil())
								g.Expect(results).To(HaveLen(1))
								result := results[fmt.Sprintf("%s/%s", TestNamespaceName, "test-rule")]
								g.Expect(result.SynchronizationStatus).To(
									Equal(dash0common.ThirdPartySynchronizationStatusSuccessful),
								)
								g.Expect(result.SynchronizationResults).To(HaveLen(2))
							},
						).Should(Succeed())
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"updates check rules", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchOriginsGetRequest(clusterId)
						expectCheckRulePutRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Update(
							ctx,
							event.TypedUpdateEvent[*unstructured.Unstructured]{
								ObjectNew: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							defaultExpectedPrometheusSyncResult(clusterId),
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"updates check rules if dash0.com/enable is set but not to \"false\"", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchOriginsGetRequest(clusterId)
						expectCheckRulePutRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResourceWithEnableLabel("whatever")
						prometheusRuleReconciler.Update(
							ctx,
							event.TypedUpdateEvent[*unstructured.Unstructured]{
								ObjectNew: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							defaultExpectedPrometheusSyncResult(clusterId),
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"deletes all check rules on Create (and does not try to create them) if labelled with dash0.com/enable=false",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchExistingOriginsForDefaultRuleResource(clusterId)
						expectCheckRuleDeleteRequestsWithHttpStatus(clusterId, defaultCheckRuleRequests(), http.StatusNotFound)
						expectRecordingRuleDeleteRequests(clusterId, defaultRecordingRuleRequests())
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResourceWithEnableLabel("false")
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							defaultExpectedPrometheusSyncResult(clusterId),
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"deletes all check rules on Update (and does not try to update them) if labelled with dash0.com/enable=false",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchExistingOriginsForDefaultRuleResource(clusterId)
						expectCheckRuleDeleteRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRuleDeleteRequests(clusterId, defaultRecordingRuleRequests())
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResourceWithEnableLabel("false")
						prometheusRuleReconciler.Update(
							ctx,
							event.TypedUpdateEvent[*unstructured.Unstructured]{
								ObjectNew: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							defaultExpectedPrometheusSyncResult(clusterId),
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"does not send DELETE requests on Create if labelled with dash0.com/enable=false and none of the "+
						"rules exist in Dash0",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchExistingOriginsForDefaultRuleResourceCustom(
							clusterId,
							ApiEndpointTest,
							AuthorizationHeaderTest,
							DatasetCustomTest,
							nil,
							nil,
						)
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResourceWithEnableLabel("false")
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						expectedResult := defaultExpectedPrometheusSyncResult(clusterId)
						expectedResult.SynchronizationResults[0].SynchronizedRulesTotal = 0
						expectedResult.SynchronizationResults[0].SynchronizedRulesAttributes = nil
						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							expectedResult,
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"Update only deletes the rules that exist in Dash0 if labelled with dash0.com/enable=false",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						existingCheckRules := defaultCheckRuleRequests()[1:3]
						expectFetchExistingOriginsForDefaultRuleResourceCustom(
							clusterId,
							ApiEndpointTest,
							AuthorizationHeaderTest,
							DatasetCustomTest,
							existingCheckRules,
							nil,
						)
						expectCheckRuleDeleteRequests(clusterId, existingCheckRules)
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResourceWithEnableLabel("false")
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						expectedResult := defaultExpectedPrometheusSyncResult(clusterId)
						expectedResult.SynchronizationResults[0].SynchronizedRulesTotal = 2
						expectedResult.SynchronizationResults[0].SynchronizedRulesAttributes =
							map[string]dash0common.PrometheusRuleSynchronizedRuleAttributes{
								"dash0/group-1 - rule-1-2": {
									Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-2"),
								},
								"dash0/group-2 - rule-2-1": {
									Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-2", "rule-2-1"),
								},
							}
						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							expectedResult,
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"Create records an error and does not send DELETE requests if the existing rules cannot be fetched",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						gock.New(ApiEndpointTest).
							Get("/api/alerting/check-rules").
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(http.StatusForbidden)
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResourceWithEnableLabel("false")
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							dash0common.PrometheusRuleSynchronizationResult{
								SynchronizationStatus: dash0common.ThirdPartySynchronizationStatusFailed,
								SynchronizationResults: []dash0common.PrometheusRuleSynchronizationResultPerEndpointAndDataset{
									{
										Dash0ApiEndpoint:           ApiEndpointStandardizedTest,
										Dash0Dataset:               DatasetCustomTest,
										SynchronizationErrorsTotal: 1,
										SynchronizationErrors: map[string]string{
											"*": "^unexpected status code 403 when trying to fetch existing origins: GET .*",
										},
										SynchronizationErrorHttpStatusCodes: map[string]int{
											"*": http.StatusForbidden,
										},
									},
								},
							},
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"Create till creates check rules but does not delete orphaned rules if the existing rules cannot be "+
						"fetched, and records the error",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						gock.New(ApiEndpointTest).
							Get("/api/alerting/check-rules").
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(http.StatusForbidden)
						expectCheckRulePutRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						expectedResult := defaultExpectedPrometheusSyncResult(clusterId)
						expectedResult.SynchronizationStatus = dash0common.ThirdPartySynchronizationStatusPartiallySuccessful
						expectedResult.SynchronizationResults[0].SynchronizationErrorsTotal = 1
						expectedResult.SynchronizationResults[0].SynchronizationErrors = map[string]string{
							"*": "^unexpected status code 403 when trying to fetch existing origins: GET .*",
						}
						expectedResult.SynchronizationResults[0].SynchronizationErrorHttpStatusCodes = map[string]int{
							"*": http.StatusForbidden,
						}
						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							expectedResult,
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"synchronizeViaApiAndUpdateStatusWithOriginsInNamespace: fetches the existing rules only once "+
						"for resources with sync disabled, only deletes rules that exist",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						namespaceOriginPrefix := fmt.Sprintf(
							"dash0-operator_%s_%s_%s_",
							clusterId,
							DatasetCustomTest,
							TestNamespaceName,
						)
						expectFetchExistingRuleOriginsGetRequests(
							ApiEndpointTest,
							AuthorizationHeaderTest,
							DatasetCustomTest,
							namespaceOriginPrefix,
							[]string{
								ruleOriginForResource(clusterId, DatasetCustomTest, "test-rule-2", defaultCheckRuleRequests()[0]),
								// This origin must not be attributed to the resource test-rule-2.
								ruleOriginForResource(clusterId, DatasetCustomTest, "test-rule-20", defaultCheckRuleRequests()[0]),
							},
							[]string{
								ruleOriginForResource(clusterId, DatasetCustomTest, "test-rule-2", defaultRecordingRuleRequests()[0]),
							},
						)
						gock.New(ApiEndpointTest).
							Delete(checkRuleApiBasePath+ruleOriginForResource(
								clusterId, DatasetCustomTest, "test-rule-2", defaultCheckRuleRequests()[0],
							)).
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(http.StatusOK)
						gock.New(ApiEndpointTest).
							Delete(recordingRuleApiBasePath+ruleOriginForResource(
								clusterId, DatasetCustomTest, "test-rule-2", defaultRecordingRuleRequests()[0],
							)).
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(http.StatusOK)
						defer gock.Off()

						originsInNamespace := newExistingOriginsInNamespace(TestNamespaceName)
						for _, name := range []string{"test-rule-1", "test-rule-2", "test-rule-3"} {
							objectMeta := defaultRuleObjectMeta
							objectMeta.Name = name
							objectMeta.Labels = map[string]string{"dash0.com/enable": "false"}
							ruleResource := createPrometheusRuleResourceWithObjectMeta(createDefaultSpec(), objectMeta)
							synchronizeViaApiAndUpdateStatusWithOriginsInNamespace(
								ctx,
								prometheusRuleReconciler,
								&ruleResource,
								nil,
								upsertAction,
								originsInNamespace,
								logger,
							)
						}

						Expect(gock.IsDone()).To(BeTrue())
						monRes := LoadMonitoringResourceOrFail(ctx, k8sClient, Default)
						results := monRes.Status.PrometheusRuleSynchronizationResults
						Expect(results).To(HaveLen(3))
						for _, name := range []string{"test-rule-1", "test-rule-2", "test-rule-3"} {
							result := results[fmt.Sprintf("%s/%s", TestNamespaceName, name)]
							Expect(result.SynchronizationStatus).To(
								Equal(dash0common.ThirdPartySynchronizationStatusSuccessful),
							)
						}
						Expect(results[fmt.Sprintf("%s/test-rule-2", TestNamespaceName)].
							SynchronizationResults[0].SynchronizedRulesTotal).To(Equal(2))
					},
				)

				It(
					"synchronizeViaApiAndUpdateStatusWithOriginsInNamespace: fetches the existing rules only once "+
						"for resources with sync enabled, only deletes rules that have been removed from the "+
						"respective resource",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						resourceNames := []string{"test-rule-1", "test-rule-2"}
						orphanedCheckRuleOfTestRule2 := checkRuleRequestExpectation{
							group: "dash0/group-9",
							alert: "orphaned-check-rule",
						}
						orphanedRecordingRuleOfTestRule1 := checkRuleRequestExpectation{
							group: "dash0/group-9",
							alert: "orphaned-recording-rule",
						}
						expectFetchExistingRuleOriginsGetRequests(
							ApiEndpointTest,
							AuthorizationHeaderTest,
							DatasetCustomTest,
							fmt.Sprintf("dash0-operator_%s_%s_%s_", clusterId, DatasetCustomTest, TestNamespaceName),
							[]string{
								ruleOriginForResource(clusterId, DatasetCustomTest, "test-rule-1", defaultCheckRuleRequests()[0]),
								ruleOriginForResource(clusterId, DatasetCustomTest, "test-rule-2", defaultCheckRuleRequests()[0]),
								ruleOriginForResource(clusterId, DatasetCustomTest, "test-rule-2", orphanedCheckRuleOfTestRule2),
								// This origin must neither be attributed to the resource test-rule-2 nor be deleted.
								ruleOriginForResource(clusterId, DatasetCustomTest, "test-rule-20", orphanedCheckRuleOfTestRule2),
							},
							[]string{
								ruleOriginForResource(clusterId, DatasetCustomTest, "test-rule-1", orphanedRecordingRuleOfTestRule1),
								// This origin must neither be attributed to the resource test-rule-1 nor be deleted.
								ruleOriginForResource(clusterId, DatasetCustomTest, "test-rule-10", orphanedRecordingRuleOfTestRule1),
							},
						)
						for _, resourceName := range resourceNames {
							expectRulePutRequestsForResource(clusterId, resourceName, checkRuleApiBasePath, defaultCheckRuleRequests())
							expectRulePutRequestsForResource(
								clusterId, resourceName, recordingRuleApiBasePath, defaultRecordingRuleRequests(),
							)
						}
						// Each orphaned rule is only deleted via the API it exists in.
						for _, orphan := range []struct {
							apiBasePath string
							origin      string
						}{
							{
								apiBasePath: checkRuleApiBasePath,
								origin: ruleOriginForResource(
									clusterId, DatasetCustomTest, "test-rule-2", orphanedCheckRuleOfTestRule2,
								),
							},
							{
								apiBasePath: recordingRuleApiBasePath,
								origin: ruleOriginForResource(
									clusterId, DatasetCustomTest, "test-rule-1", orphanedRecordingRuleOfTestRule1,
								),
							},
						} {
							gock.New(ApiEndpointTest).
								Delete(orphan.apiBasePath+orphan.origin).
								MatchHeader("Authorization", AuthorizationHeaderTest).
								MatchParam("dataset", DatasetCustomTest).
								Times(1).
								Reply(http.StatusOK)
						}
						defer gock.Off()

						originsInNamespace := newExistingOriginsInNamespace(TestNamespaceName)
						for _, name := range resourceNames {
							objectMeta := defaultRuleObjectMeta
							objectMeta.Name = name
							ruleResource := createPrometheusRuleResourceWithObjectMeta(createDefaultSpec(), objectMeta)
							synchronizeViaApiAndUpdateStatusWithOriginsInNamespace(
								ctx,
								prometheusRuleReconciler,
								&ruleResource,
								nil,
								upsertAction,
								originsInNamespace,
								logger,
							)
						}

						Expect(gock.IsDone()).To(BeTrue())
						monRes := LoadMonitoringResourceOrFail(ctx, k8sClient, Default)
						results := monRes.Status.PrometheusRuleSynchronizationResults
						Expect(results).To(HaveLen(len(resourceNames)))
						for _, name := range resourceNames {
							result := results[fmt.Sprintf("%s/%s", TestNamespaceName, name)]
							Expect(result.SynchronizationStatus).To(
								Equal(dash0common.ThirdPartySynchronizationStatusSuccessful),
							)
						}
					},
				)

				It(
					"synchronizeViaApiAndUpdateStatusWithOriginsInNamespace: tries to fetch the existing rules "+
						"only once for resources with sync disabled, records an error and does not send DELETE "+
						"requests if fetching them fails",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						gock.New(ApiEndpointTest).
							Get("/api/alerting/check-rules").
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(http.StatusForbidden)
						defer gock.Off()

						resourceNames := []string{"test-rule-1", "test-rule-2", "test-rule-3"}
						originsInNamespace := newExistingOriginsInNamespace(TestNamespaceName)
						for _, name := range resourceNames {
							objectMeta := defaultRuleObjectMeta
							objectMeta.Name = name
							objectMeta.Labels = map[string]string{"dash0.com/enable": "false"}
							ruleResource := createPrometheusRuleResourceWithObjectMeta(createDefaultSpec(), objectMeta)
							synchronizeViaApiAndUpdateStatusWithOriginsInNamespace(
								ctx,
								prometheusRuleReconciler,
								&ruleResource,
								nil,
								upsertAction,
								originsInNamespace,
								logger,
							)
						}

						Expect(gock.IsDone()).To(BeTrue())
						monRes := LoadMonitoringResourceOrFail(ctx, k8sClient, Default)
						results := monRes.Status.PrometheusRuleSynchronizationResults
						Expect(results).To(HaveLen(len(resourceNames)))
						for _, name := range resourceNames {
							result := results[fmt.Sprintf("%s/%s", TestNamespaceName, name)]
							Expect(result.SynchronizationStatus).To(Equal(dash0common.ThirdPartySynchronizationStatusFailed))
							Expect(result.SynchronizationResults).To(HaveLen(1))
							Expect(result.SynchronizationResults[0].SynchronizationErrors["*"]).To(
								MatchRegexp("^unexpected status code 403 when trying to fetch existing origins: GET .*"),
							)
							Expect(result.SynchronizationResults[0].SynchronizationErrorHttpStatusCodes["*"]).To(
								Equal(http.StatusForbidden),
							)
						}
					},
				)

				It(
					"synchronizeViaApiAndUpdateStatusWithOriginsInNamespace: tries to fetch the existing rules "+
						"only once for resources with sync enabled, and still updates the rules if fetching them fails",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						gock.New(ApiEndpointTest).
							Get("/api/alerting/check-rules").
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(http.StatusForbidden)
						resourceNames := []string{"test-rule-1", "test-rule-2"}
						for _, resourceName := range resourceNames {
							expectRulePutRequestsForResource(clusterId, resourceName, checkRuleApiBasePath, defaultCheckRuleRequests())
							expectRulePutRequestsForResource(
								clusterId, resourceName, recordingRuleApiBasePath, defaultRecordingRuleRequests(),
							)
						}
						defer gock.Off()

						originsInNamespace := newExistingOriginsInNamespace(TestNamespaceName)
						for _, name := range resourceNames {
							objectMeta := defaultRuleObjectMeta
							objectMeta.Name = name
							ruleResource := createPrometheusRuleResourceWithObjectMeta(createDefaultSpec(), objectMeta)
							synchronizeViaApiAndUpdateStatusWithOriginsInNamespace(
								ctx,
								prometheusRuleReconciler,
								&ruleResource,
								nil,
								upsertAction,
								originsInNamespace,
								logger,
							)
						}

						Expect(gock.IsDone()).To(BeTrue())
						monRes := LoadMonitoringResourceOrFail(ctx, k8sClient, Default)
						results := monRes.Status.PrometheusRuleSynchronizationResults
						Expect(results).To(HaveLen(len(resourceNames)))
						for _, name := range resourceNames {
							result := results[fmt.Sprintf("%s/%s", TestNamespaceName, name)]
							Expect(result.SynchronizationStatus).To(
								Equal(dash0common.ThirdPartySynchronizationStatusPartiallySuccessful),
							)
							Expect(result.SynchronizationResults).To(HaveLen(1))
							Expect(result.SynchronizationResults[0].SynchronizedRulesTotal).To(Equal(5))
							Expect(result.SynchronizationResults[0].SynchronizationErrors["*"]).To(
								MatchRegexp("^unexpected status code 403 when trying to fetch existing origins: GET .*"),
							)
							Expect(result.SynchronizationResults[0].SynchronizationErrorHttpStatusCodes["*"]).To(
								Equal(http.StatusForbidden),
							)
						}
					},
				)

				It(
					"synchronizeNamespacedResources: fetches the existing rules only once when a namespace-wide "+
						"resync is triggered, and only deletes rules that exist",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						resourceNames := []string{"test-rule-1", "test-rule-2", "test-rule-3"}
						namespaceOriginPrefix := fmt.Sprintf(
							"dash0-operator_%s_%s_%s_",
							clusterId,
							DatasetCustomTest,
							TestNamespaceName,
						)
						expectFetchExistingRuleOriginsGetRequests(
							ApiEndpointTest,
							AuthorizationHeaderTest,
							DatasetCustomTest,
							namespaceOriginPrefix,
							[]string{
								ruleOriginForResource(clusterId, DatasetCustomTest, "test-rule-2", defaultCheckRuleRequests()[0]),
							},
							[]string{},
						)
						gock.New(ApiEndpointTest).
							Delete(checkRuleApiBasePath+ruleOriginForResource(
								clusterId, DatasetCustomTest, "test-rule-2", defaultCheckRuleRequests()[0],
							)).
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(http.StatusOK)
						defer gock.Off()

						deleteRuleResources := createDisabledPrometheusRuleResourcesInKubernetes(ctx, resourceNames)
						defer deleteRuleResources()

						prometheusRuleReconciler.synchronizeNamespacedResources(ctx, TestNamespaceName, logger)

						Eventually(func(g Gomega) {
							monRes := LoadMonitoringResourceOrFail(ctx, k8sClient, g)
							results := monRes.Status.PrometheusRuleSynchronizationResults
							g.Expect(results).To(HaveLen(len(resourceNames)))
							for _, name := range resourceNames {
								g.Expect(results[fmt.Sprintf("%s/%s", TestNamespaceName, name)].SynchronizationStatus).To(
									Equal(dash0common.ThirdPartySynchronizationStatusSuccessful),
								)
							}
						}, 5*time.Second, 50*time.Millisecond).Should(Succeed())
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"synchronizeNamespacedResources: tries to fetch the existing rules only once when a "+
						"namespace-wide resync is triggered and fetching them fails",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						resourceNames := []string{"test-rule-1", "test-rule-2", "test-rule-3"}
						gock.New(ApiEndpointTest).
							Get("/api/alerting/check-rules").
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(http.StatusForbidden)
						defer gock.Off()

						deleteRuleResources := createDisabledPrometheusRuleResourcesInKubernetes(ctx, resourceNames)
						defer deleteRuleResources()

						prometheusRuleReconciler.synchronizeNamespacedResources(ctx, TestNamespaceName, logger)

						Eventually(func(g Gomega) {
							monRes := LoadMonitoringResourceOrFail(ctx, k8sClient, g)
							results := monRes.Status.PrometheusRuleSynchronizationResults
							g.Expect(results).To(HaveLen(len(resourceNames)))
							for _, name := range resourceNames {
								result := results[fmt.Sprintf("%s/%s", TestNamespaceName, name)]
								g.Expect(result.SynchronizationStatus).To(
									Equal(dash0common.ThirdPartySynchronizationStatusFailed),
								)
								g.Expect(result.SynchronizationResults).To(HaveLen(1))
								g.Expect(result.SynchronizationResults[0].SynchronizationErrors["*"]).To(
									MatchRegexp("^unexpected status code 403 when trying to fetch existing origins: GET .*"),
								)
							}
						}, 5*time.Second, 50*time.Millisecond).Should(Succeed())
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"deletes individual check rules when the rule has been removed from the PrometheusRule resource", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchOriginsGetRequest(clusterId)
						expectCheckRulePutRequests(
							clusterId,
							[]checkRuleRequestExpectation{
								{
									group: "dash0/group-1",
									alert: "rule-1-1",
								},
								{
									group: "dash0/group-2",
									alert: "rule-2-1",
								},
								{
									group: "dash0/group-2",
									alert: "rule-2-2",
								},
							},
						)
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						orphanedRules := []checkRuleRequestExpectation{
							{
								group: "dash0/group-1",
								alert: "rule-1-2",
							},
						}
						expectCheckRuleDeleteRequests(clusterId, orphanedRules)
						defer gock.Off()

						spec := createDefaultSpec()
						spec.Groups[0].Rules = slices.Delete(spec.Groups[0].Rules, 1, 2)
						ruleResource := createPrometheusRuleResource(spec)
						prometheusRuleReconciler.Update(
							ctx,
							event.TypedUpdateEvent[*unstructured.Unstructured]{
								ObjectNew: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							dash0common.PrometheusRuleSynchronizationResult{
								SynchronizationStatus: dash0common.ThirdPartySynchronizationStatusSuccessful,
								// 4 upserts (3 alerting + 1 recording) + 1 delete
								AlertingRulesTotal:  3,
								RecordingRulesTotal: 1,
								InvalidRulesTotal:   0,
								InvalidRules:        nil,
								SynchronizationResults: []dash0common.PrometheusRuleSynchronizationResultPerEndpointAndDataset{
									{
										Dash0ApiEndpoint:       ApiEndpointStandardizedTest,
										Dash0Dataset:           DatasetCustomTest,
										SynchronizedRulesTotal: 5,
										SynchronizedRulesAttributes: map[string]dash0common.PrometheusRuleSynchronizedRuleAttributes{
											"dash0/group-1 - rule-1-1": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-1"),
											},
											"dash0/group-1 - rule-1-3": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-3"),
											},
											"dash0/group-2 - rule-2-1": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-2", "rule-2-1"),
											},
											"dash0/group-2 - rule-2-2": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-2", "rule-2-2"),
											},
											"dash0-operator_" + clusterId + "_test-dataset_test-namespace_test-rule_dash0|group-1_rule-1-2 (deleted)": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-2"),
											},
										},
										SynchronizationErrorsTotal: 0,
										SynchronizationErrors:      nil,
									},
								},
							},
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"deletes individual check rules when the group has been removed from the PrometheusRule resource", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchOriginsGetRequest(clusterId)
						expectCheckRulePutRequests(
							clusterId,
							[]checkRuleRequestExpectation{
								{
									group: "dash0/group-1",
									alert: "rule-1-1",
								},
								{
									group: "dash0/group-1",
									alert: "rule-1-2",
								},
							},
						)
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						orphanedRules := []checkRuleRequestExpectation{
							{
								group: "dash0/group-2",
								alert: "rule-2-1",
							},
							{
								group: "dash0/group-2",
								alert: "rule-2-2",
							},
						}
						expectCheckRuleDeleteRequests(clusterId, orphanedRules)
						defer gock.Off()

						spec := createDefaultSpec()
						spec.Groups = slices.Delete(spec.Groups, 1, 2)
						ruleResource := createPrometheusRuleResource(spec)
						prometheusRuleReconciler.Update(
							ctx,
							event.TypedUpdateEvent[*unstructured.Unstructured]{
								ObjectNew: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							dash0common.PrometheusRuleSynchronizationResult{
								SynchronizationStatus: dash0common.ThirdPartySynchronizationStatusSuccessful,
								AlertingRulesTotal:    2,
								RecordingRulesTotal:   1,
								InvalidRulesTotal:     0,
								InvalidRules:          nil,
								SynchronizationResults: []dash0common.PrometheusRuleSynchronizationResultPerEndpointAndDataset{
									{
										Dash0ApiEndpoint:       ApiEndpointStandardizedTest,
										Dash0Dataset:           DatasetCustomTest,
										SynchronizedRulesTotal: 5,
										SynchronizedRulesAttributes: map[string]dash0common.PrometheusRuleSynchronizedRuleAttributes{
											"dash0/group-1 - rule-1-1": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-1"),
											},
											"dash0/group-1 - rule-1-2": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-2"),
											},
											"dash0/group-1 - rule-1-3": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-3"),
											},
											"dash0-operator_" + clusterId + "_test-dataset_test-namespace_test-rule_dash0|group-2_rule-2-1 (deleted)": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-2", "rule-2-1"),
											},
											"dash0-operator_" + clusterId + "_test-dataset_test-namespace_test-rule_dash0|group-2_rule-2-2 (deleted)": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-2", "rule-2-2"),
											},
										},
										SynchronizationErrorsTotal: 0,
										SynchronizationErrors:      nil,
									},
								},
							},
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"deletes individual check rules when the group in the PrometheusRule resource has been renamed", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchOriginsGetRequest(clusterId)
						expectCheckRulePutRequests(
							clusterId,
							[]checkRuleRequestExpectation{
								{
									group: "dash0/group-1",
									alert: "rule-1-1",
								},
								{
									group: "dash0/group-1",
									alert: "rule-1-2",
								},
								{
									group: "renamed",
									alert: "rule-2-1",
								},
								{
									group: "renamed",
									alert: "rule-2-2",
								},
							},
						)
						expectRecordingRulePutRequests(clusterId, defaultRecordingRuleRequests())
						orphanedRules := []checkRuleRequestExpectation{
							{
								group: "dash0/group-2",
								alert: "rule-2-1",
							},
							{
								group: "dash0/group-2",
								alert: "rule-2-2",
							},
						}
						expectCheckRuleDeleteRequests(clusterId, orphanedRules)
						defer gock.Off()

						spec := createDefaultSpec()
						spec.Groups[1].Name = "renamed"
						ruleResource := createPrometheusRuleResource(spec)
						prometheusRuleReconciler.Update(
							ctx,
							event.TypedUpdateEvent[*unstructured.Unstructured]{
								ObjectNew: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							dash0common.PrometheusRuleSynchronizationResult{
								SynchronizationStatus: dash0common.ThirdPartySynchronizationStatusSuccessful,
								AlertingRulesTotal:    4,
								RecordingRulesTotal:   1,
								InvalidRulesTotal:     0,
								InvalidRules:          nil,
								SynchronizationResults: []dash0common.PrometheusRuleSynchronizationResultPerEndpointAndDataset{
									{
										Dash0ApiEndpoint:       ApiEndpointStandardizedTest,
										Dash0Dataset:           DatasetCustomTest,
										SynchronizedRulesTotal: 7,
										SynchronizedRulesAttributes: map[string]dash0common.PrometheusRuleSynchronizedRuleAttributes{
											"dash0/group-1 - rule-1-1": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-1"),
											},
											"dash0/group-1 - rule-1-2": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-2"),
											},
											"dash0/group-1 - rule-1-3": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-1", "rule-1-3"),
											},
											"renamed - rule-2-1": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "renamed", "rule-2-1"),
											},
											"renamed - rule-2-2": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "renamed", "rule-2-2"),
											},
											"dash0-operator_" + clusterId + "_test-dataset_test-namespace_test-rule_dash0|group-2_rule-2-1 (deleted)": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-2", "rule-2-1"),
											},
											"dash0-operator_" + clusterId + "_test-dataset_test-namespace_test-rule_dash0|group-2_rule-2-2 (deleted)": {
												Dash0Origin: fmt.Sprintf(checkRuleOriginPattern, clusterId, "dash0|group-2", "rule-2-2"),
											},
										},
										SynchronizationErrorsTotal: 0,
										SynchronizationErrors:      nil,
									},
								},
							},
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				DescribeTable(
					"only deletes the stale rule when a check rule and a recording rule have the same origin",
					func(alertingRuleGroupFirst bool) {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						// The groups "a_b" and "a" with the rules "c" and "b_c" render the same origin. The rule in the
						// first group gets that origin, the rule in the second group gets it with the counter appended.
						// Dash0 still has the rule from the second group under the origin without the counter, from the
						// time before the first group was added to the resource.
						firstGroup := prometheusv1.RuleGroup{
							Name:  "a_b",
							Rules: []prometheusv1.Rule{{Alert: "c", Expr: intstr.FromString("vector(1)")}},
						}
						secondGroup := prometheusv1.RuleGroup{
							Name:  "a",
							Rules: []prometheusv1.Rule{{Record: "b_c", Expr: intstr.FromString("vector(1)")}},
						}
						firstApiBasePath, secondApiBasePath := checkRuleApiBasePath, recordingRuleApiBasePath
						firstItemName, secondItemName := "a_b - c", "a - b_c"
						if !alertingRuleGroupFirst {
							firstGroup, secondGroup = secondGroup, firstGroup
							firstApiBasePath, secondApiBasePath = secondApiBasePath, firstApiBasePath
							firstItemName, secondItemName = secondItemName, firstItemName
						}
						resourceName := defaultRuleObjectMeta.Name
						sameOrigin := checkRuleRequestExpectation{group: "a_b", alert: "c"}
						sameOriginWithCounter := checkRuleRequestExpectation{group: "a_b", alert: "c_1"}
						origin := ruleOriginForResource(clusterId, DatasetCustomTest, resourceName, sameOrigin)
						existingOrigins := map[string][]string{
							firstApiBasePath:  {origin},
							secondApiBasePath: {origin, origin + "_1"},
						}
						expectFetchExistingRuleOriginsGetRequests(
							ApiEndpointTest,
							AuthorizationHeaderTest,
							DatasetCustomTest,
							fmt.Sprintf("dash0-operator_%s_%s_%s_%s_", clusterId, DatasetCustomTest, TestNamespaceName, resourceName),
							existingOrigins[checkRuleApiBasePath],
							existingOrigins[recordingRuleApiBasePath],
						)
						expectRulePutRequestsForResource(
							clusterId, resourceName, firstApiBasePath, []checkRuleRequestExpectation{sameOrigin},
						)
						expectRulePutRequestsForResource(
							clusterId, resourceName, secondApiBasePath, []checkRuleRequestExpectation{sameOriginWithCounter},
						)
						gock.New(ApiEndpointTest).
							Delete("^"+regexp.QuoteMeta(secondApiBasePath+origin)+"$").
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(http.StatusOK)
						defer gock.Off()

						ruleResource := createPrometheusRuleResource(
							prometheusv1.PrometheusRuleSpec{Groups: []prometheusv1.RuleGroup{firstGroup, secondGroup}},
						)
						prometheusRuleReconciler.Update(
							ctx,
							event.TypedUpdateEvent[*unstructured.Unstructured]{
								ObjectNew: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							dash0common.PrometheusRuleSynchronizationResult{
								SynchronizationStatus: dash0common.ThirdPartySynchronizationStatusSuccessful,
								AlertingRulesTotal:    1,
								RecordingRulesTotal:   1,
								InvalidRulesTotal:     0,
								InvalidRules:          nil,
								SynchronizationResults: []dash0common.PrometheusRuleSynchronizationResultPerEndpointAndDataset{
									{
										Dash0ApiEndpoint:       ApiEndpointStandardizedTest,
										Dash0Dataset:           DatasetCustomTest,
										SynchronizedRulesTotal: 3,
										SynchronizedRulesAttributes: map[string]dash0common.PrometheusRuleSynchronizedRuleAttributes{
											firstItemName:         {Dash0Origin: origin},
											secondItemName:        {Dash0Origin: origin + "_1"},
											origin + " (deleted)": {Dash0Origin: origin},
										},
										SynchronizationErrorsTotal: 0,
										SynchronizationErrors:      nil,
									},
								},
							},
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
					Entry("stale recording rule", true),
					Entry("stale check rule", false),
				)

				It(
					"deletes all check rules when the whole PrometheusRule resource has been deleted", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchExistingOriginsForDefaultRuleResource(clusterId)
						expectCheckRuleDeleteRequestsWithHttpStatus(clusterId, defaultCheckRuleRequests(), http.StatusNotFound)
						expectRecordingRuleDeleteRequestsWithHttpStatus(clusterId, defaultRecordingRuleRequests(), http.StatusNotFound)
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Delete(
							ctx,
							event.TypedDeleteEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							defaultExpectedPrometheusSyncResult(clusterId),
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"sends DELETE requests for all check rules when the whole PrometheusRule resource has been deleted, "+
						"even if the existing rules cannot be fetched",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						gock.New(ApiEndpointTest).
							Get("/api/alerting/check-rules").
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(http.StatusForbidden)
						expectCheckRuleDeleteRequests(clusterId, defaultCheckRuleRequests())
						expectRecordingRuleDeleteRequests(clusterId, defaultRecordingRuleRequests())
						defer gock.Off()

						ruleResource := createDefaultPrometheusRuleResource()
						prometheusRuleReconciler.Delete(
							ctx,
							event.TypedDeleteEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							defaultExpectedPrometheusSyncResult(clusterId),
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"reports validation issues and http errors for Prometheus rules", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchOriginsGetRequest(clusterId)

						// successful check rule requests (HTTP 200)
						for _, pathRegex := range []string{
							fmt.Sprintf(
								"dash0-operator_%s_test-dataset_test-namespace_test-rule_dash0\\|group-1_rule-1-3",
								clusterId,
							),
							fmt.Sprintf(
								"dash0-operator_%s_test-dataset_test-namespace_test-rule_dash0\\|group-2_rule-2-1",
								clusterId,
							),
						} {
							gock.New(ApiEndpointTest).
								Put(fmt.Sprintf("%s.*%s", checkRuleApiBasePath, pathRegex)).
								MatchParam("dataset", DatasetCustomTest).
								Times(1).
								Reply(200).
								JSON(map[string]string{})
						}
						// successful recording rule requests (HTTP 200)
						expectRecordingRulePutRequests(clusterId, []checkRuleRequestExpectation{
							{
								group: "dash0/group-1",
								alert: "rule_1_4",
							},
						})
						// failed requests (HTTP 401)
						for _, pathRegex := range []string{
							fmt.Sprintf(
								"dash0-operator_%s_test-dataset_test-namespace_test-rule_dash0\\|group-1_rule-1-2",
								clusterId,
							),
							fmt.Sprintf(
								"dash0-operator_%s_test-dataset_test-namespace_test-rule_dash0\\|group-2_rule-2-3",
								clusterId,
							),
						} {
							gock.New(ApiEndpointTest).
								Put(fmt.Sprintf("%s.*%s", checkRuleApiBasePath, pathRegex)).
								MatchParam("dataset", DatasetCustomTest).
								Times(1).
								Reply(401).
								JSON(map[string]string{})
						}
						defer gock.Off()

						ruleResource := createPrometheusRuleResource(
							prometheusv1.PrometheusRuleSpec{
								Groups: []prometheusv1.RuleGroup{
									{
										Name: "dash0/group-1",
										Rules: []prometheusv1.Rule{
											{
												Alert: "rule-1-1", // invalid due to missing threshold annotations
												Expr:  intstr.FromString("something something $__threshold something"),
											},
											{
												Alert: "rule-1-2", // PUT requests will receive HTTP 401
												Expr:  intstr.FromString("vector(1)"),
											},
											{
												Alert: "rule-1-3", // should be synchronized successfully
												Expr:  intstr.FromString("vector(1)"),
											},
											{
												Record: "rule_1_4", // recording rule, should be synchronized successfully
												Expr:   intstr.FromString("vector(1)"),
											},
											{
												// invalid, since it has neither record nor alert
												Expr: intstr.FromString("vector(1)"),
											},
										},
									},
									{
										Name: "dash0/group-2",
										Rules: []prometheusv1.Rule{
											{
												Alert: "rule-2-1", // should be synchronized successfully
												Expr:  intstr.FromString("vector(1)"),
											},
											{
												Alert: "rule-2-2", // invalid due to missing threshold annotations
												Expr:  intstr.FromString("something something $__threshold something"),
											},
											{
												Alert: "rule-2-3", // PUT requests will receive HTTP 401
												Expr:  intstr.FromString("vector(1)"),
											},
										},
									},
								},
							},
						)
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							dash0common.PrometheusRuleSynchronizationResult{
								SynchronizationStatus: dash0common.ThirdPartySynchronizationStatusPartiallySuccessful,
								AlertingRulesTotal:    7,
								RecordingRulesTotal:   1,
								InvalidRulesTotal:     3,
								InvalidRules: map[string][]string{
									"dash0/group-1 - rule-1-1": {thresholdAnnotationsMissingMessage()},
									"dash0/group-1 - 4":        {"rule has neither the alert nor the record attribute"},
									"dash0/group-2 - rule-2-2": {thresholdAnnotationsMissingMessage()},
								},
								SynchronizationResults: []dash0common.PrometheusRuleSynchronizationResultPerEndpointAndDataset{
									{
										Dash0ApiEndpoint:       ApiEndpointStandardizedTest,
										Dash0Dataset:           DatasetCustomTest,
										SynchronizedRulesTotal: 3,
										SynchronizedRulesAttributes: map[string]dash0common.PrometheusRuleSynchronizedRuleAttributes{
											"dash0/group-1 - rule-1-3": {
												Dash0Origin: fmt.Sprintf(
													checkRuleOriginPattern,
													clusterId,
													"dash0|group-1",
													"rule-1-3",
												),
											},
											"dash0/group-1 - rule_1_4": {
												Dash0Origin: fmt.Sprintf(
													checkRuleOriginPattern,
													clusterId,
													"dash0|group-1",
													"rule_1_4",
												),
											},
											"dash0/group-2 - rule-2-1": {
												Dash0Origin: fmt.Sprintf(
													checkRuleOriginPattern,
													clusterId,
													"dash0|group-2",
													"rule-2-1",
												),
											},
										},
										SynchronizationErrorsTotal: 2,
										SynchronizationErrors: map[string]string{
											"dash0/group-1 - rule-1-2": "^unexpected status code 401 when synchronizing the rule \"dash0/group-1 - rule-1-2\": PUT https://api.dash0.com/api/alerting/check-rules/dash0-operator_" + clusterId + "_test-dataset_test-namespace_test-rule_dash0|group-1_rule-1-2\\?dataset=test-dataset, response body is {}\n$",
											"dash0/group-2 - rule-2-3": "^unexpected status code 401 when synchronizing the rule \"dash0/group-2 - rule-2-3\": PUT https://api.dash0.com/api/alerting/check-rules/dash0-operator_" + clusterId + "_test-dataset_test-namespace_test-rule_dash0|group-2_rule-2-3\\?dataset=test-dataset, response body is {}\n$",
										},
										SynchronizationErrorHttpStatusCodes: map[string]int{
											"dash0/group-1 - rule-1-2": 401,
											"dash0/group-2 - rule-2-3": 401,
										},
									},
								},
							},
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"reports as failed if no Prometheus rule is synchronized succcessul", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectFetchOriginsGetRequest(clusterId)

						// failed request, HTTP 401, no retry
						gock.New(ApiEndpointTest).
							Put(
								fmt.Sprintf(
									"%s.*%s",
									checkRuleApiBasePath,
									"dash0-operator_"+clusterId+"_test-dataset_test-namespace_test-rule_dash0|group-1_rule-1-2",
								),
							).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(401).
							JSON(map[string]string{})
						// failed recording rule request, HTTP 401, no retry
						gock.New(ApiEndpointTest).
							Put(
								fmt.Sprintf(
									"%s.*%s",
									recordingRuleApiBasePath,
									"dash0-operator_"+clusterId+"_test-dataset_test-namespace_test-rule_dash0|group-1_rule-1-3",
								),
							).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(401).
							JSON(map[string]string{})
						// failed request, HTTP 500, will be retried 3 times
						gock.New(ApiEndpointTest).
							Put(
								fmt.Sprintf(
									"%s.*%s",
									checkRuleApiBasePath,
									"dash0-operator_"+clusterId+"_test-dataset_test-namespace_test-rule_dash0|group-2_rule-2-2",
								),
							).
							MatchParam("dataset", DatasetCustomTest).
							Times(3).
							Reply(500).
							JSON(map[string]string{})
						defer gock.Off()

						ruleResource := createPrometheusRuleResource(
							prometheusv1.PrometheusRuleSpec{
								Groups: []prometheusv1.RuleGroup{
									{
										Name: "dash0/group-1",
										Rules: []prometheusv1.Rule{
											{
												Alert: "rule-1-1", // invalid due to missing threshold annotations
												Expr:  intstr.FromString("something something $__threshold something"),
											},
											{
												Alert: "rule-1-2", // PUT requests will receive HTTP 401
												Expr:  intstr.FromString("vector(1)"),
											},
											{
												Record: "rule-1-3", // recording rule, PUT requests will receive HTTP 401
												Expr:   intstr.FromString("vector(1)"),
											},
											{
												// invalid, since it has neither record nor alert
												Expr: intstr.FromString("vector(1)"),
											},
										},
									},
									{
										Name: "dash0/group-2",
										Rules: []prometheusv1.Rule{
											{
												Alert: "rule-2-1", // invalid due to missing threshold annotations
												Expr:  intstr.FromString("something something $__threshold something"),
											},
											{
												Alert: "rule-2-2", // PUT requests will receive HTTP 500
												Expr:  intstr.FromString("vector(1)"),
											},
										},
									},
								},
							},
						)
						prometheusRuleReconciler.Create(
							ctx,
							event.TypedCreateEvent[*unstructured.Unstructured]{
								Object: &ruleResource,
							},
							&controllertest.TypedQueue[reconcile.Request]{},
						)

						verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
							ctx,
							k8sClient,
							dash0common.PrometheusRuleSynchronizationResult{
								SynchronizationStatus: dash0common.ThirdPartySynchronizationStatusFailed,
								AlertingRulesTotal:    5,
								RecordingRulesTotal:   1,
								InvalidRulesTotal:     3,
								InvalidRules: map[string][]string{
									"dash0/group-1 - rule-1-1": {thresholdAnnotationsMissingMessage()},
									"dash0/group-1 - 3":        {"rule has neither the alert nor the record attribute"},
									"dash0/group-2 - rule-2-1": {thresholdAnnotationsMissingMessage()},
								},
								SynchronizationResults: []dash0common.PrometheusRuleSynchronizationResultPerEndpointAndDataset{
									{
										Dash0ApiEndpoint:            ApiEndpointStandardizedTest,
										Dash0Dataset:                DatasetCustomTest,
										SynchronizedRulesTotal:      0,
										SynchronizedRulesAttributes: nil,
										SynchronizationErrorsTotal:  3,
										SynchronizationErrors: map[string]string{
											"dash0/group-1 - rule-1-2": "^unexpected status code 401 when synchronizing the rule \"dash0/group-1 - rule-1-2\": PUT https://api.dash0.com/api/alerting/check-rules/dash0-operator_" + clusterId + "_test-dataset_test-namespace_test-rule_dash0|group-1_rule-1-2\\?dataset=test-dataset, response body is {}\n$",
											"dash0/group-1 - rule-1-3": "^unexpected status code 401 when synchronizing the rule \"dash0/group-1 - rule-1-3\": PUT https://api.dash0.com/api/recording-rules/dash0-operator_" + clusterId + "_test-dataset_test-namespace_test-rule_dash0|group-1_rule-1-3\\?dataset=test-dataset, response body is {}\n$",
											"dash0/group-2 - rule-2-2": "^unexpected status code 500 when synchronizing the rule \"dash0/group-2 - rule-2-2\": PUT https://api.dash0.com/api/alerting/check-rules/dash0-operator_" + clusterId + "_test-dataset_test-namespace_test-rule_dash0|group-2_rule-2-2\\?dataset=test-dataset, response body is {}\n$",
										},
										SynchronizationErrorHttpStatusCodes: map[string]int{
											"dash0/group-1 - rule-1-2": 401,
											"dash0/group-1 - rule-1-3": 401,
											"dash0/group-2 - rule-2-2": 500,
										},
									},
								},
							},
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)
			},
		)

		Context(
			"converting a single Prometheus rule to a check rule", func() {
				It(
					"should treat an empty rule as invalid", func() {
						rule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						Expect(ok).To(BeFalse())
						Expect(validationIssues).To(HaveLen(1))
						Expect(validationIssues).To(ContainElement("rule has neither the alert nor the record attribute"))
						Expect(rule).To(BeNil())
					},
				)

				It(
					"should treat a rule without alert or record as invalid", func() {
						rule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{
								Expr:          intstr.FromString("expr"),
								For:           ptr.To(prometheusv1.Duration("10s")),
								KeepFiringFor: ptr.To(prometheusv1.NonEmptyDuration("10s")),
							},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						Expect(ok).To(BeFalse())
						Expect(validationIssues).To(HaveLen(1))
						Expect(validationIssues).To(ContainElement("rule has neither the alert nor the record attribute"))
						Expect(rule).To(BeNil())
					},
				)

				It(
					"should convert an almost empty rule", func() {
						rule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{
								Alert: "alert",
							},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						Expect(ok).To(BeTrue())
						Expect(validationIssues).To(BeEmpty())
						Expect(rule.Name).To(Equal("group - alert"))
						Expect(rule.Expression).To(Equal("0"))
						Expect(rule.For).To(Equal(""))
						Expect(rule.KeepFiringFor).To(Equal(""))
						Expect(rule.Annotations).To(BeEmpty())
						Expect(rule.Labels).To(BeEmpty())
					},
				)

				It(
					"should convert a rule with all attributes", func() {
						rule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{
								Alert:         "alert",
								Expr:          intstr.FromString("expr"),
								For:           ptr.To(prometheusv1.Duration("10s")),
								KeepFiringFor: ptr.To(prometheusv1.NonEmptyDuration("20s")),
								Annotations: map[string]string{
									"annotation1": "annotation value 1",
									"annotation2": "annotation value 2",
								},
								Labels: map[string]string{
									"label1": "label value 1",
									"label2": "label value 2",
								},
							},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						Expect(ok).To(BeTrue())
						Expect(validationIssues).To(BeEmpty())
						Expect(rule.Name).To(Equal("group - alert"))
						Expect(rule.Expression).To(Equal("expr"))
						Expect(rule.For).To(Equal("10s"))
						Expect(rule.KeepFiringFor).To(Equal("20s"))
						Expect(rule.Annotations).To(HaveLen(2))
						Expect(rule.Annotations["annotation1"]).To(Equal("annotation value 1"))
						Expect(rule.Annotations["annotation2"]).To(Equal("annotation value 2"))
						Expect(rule.Labels).To(HaveLen(2))
						Expect(rule.Labels["label1"]).To(Equal("label value 1"))
						Expect(rule.Labels["label2"]).To(Equal("label value 2"))
					},
				)

				It(
					"should convert a rule with an int expression", func() {
						rule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{
								Alert: "alert",
								Expr:  intstr.FromInt32(123),
							},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						Expect(ok).To(BeTrue())
						Expect(validationIssues).To(BeEmpty())
						Expect(rule.Name).To(Equal("group - alert"))
						Expect(rule.Expression).To(Equal("123"))
					},
				)

				type thresholdValidationTestConfig struct {
					annotations              map[string]string
					expectedValidationIssues []string
				}

				DescribeTable(
					"threshold validation",
					func(config thresholdValidationTestConfig) {
						rule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{
								Alert:       "alert",
								Expr:        intstr.FromString("foobar $__threshold baz"),
								Annotations: config.annotations,
							},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						if config.expectedValidationIssues == nil {
							Expect(ok).To(BeTrue())
							Expect(validationIssues).To(BeNil())
							Expect(rule).ToNot(BeNil())
						} else {
							Expect(ok).To(BeFalse())
							Expect(validationIssues).To(Equal(config.expectedValidationIssues))
							Expect(rule).To(BeNil())
						}
					},
					// Note: running a focussed test in Idea, which uses --focus under the hood does not work when the
					// test label contains a "$" character. Thus, we refer to $__threshold as threshold in the test labels.
					// That is:
					//   go run github.com/onsi/ginkgo/v2/ginkgo -v "--focus=foo bar baz $__threshold whatever"
					// will run no tests at all.
					Entry(
						"expression with threshold, no annotations -> invalid",
						thresholdValidationTestConfig{
							annotations:              nil,
							expectedValidationIssues: []string{thresholdAnnotationsMissingMessage()},
						},
					),
					Entry(
						"expression with threshold, no threshold annotation -> invalid",
						thresholdValidationTestConfig{
							annotations:              map[string]string{"unrelated": "annotation"},
							expectedValidationIssues: []string{thresholdAnnotationsMissingMessage()},
						},
					),
					Entry(
						"expression with threshold, degraded annotation -> valid",
						thresholdValidationTestConfig{
							annotations: map[string]string{
								thresholdDegradedAnnotation: "10",
							},
							expectedValidationIssues: nil,
						},
					),
					Entry(
						"expression with threshold, legacy degraded annotation -> valid",
						thresholdValidationTestConfig{
							annotations: map[string]string{
								thresholdDegradedAnnotationLegacy: "10",
							},
							expectedValidationIssues: nil,
						},
					),
					Entry(
						"expression with threshold, criticial annotation -> valid",
						thresholdValidationTestConfig{
							annotations: map[string]string{
								thresholdCriticalAnnotation: "10",
							},
							expectedValidationIssues: nil,
						},
					),
					Entry(
						"expression with threshold, legacy criticial annotation -> valid",
						thresholdValidationTestConfig{
							annotations: map[string]string{
								thresholdCriticalAnnotationLegacy: "10",
							},
							expectedValidationIssues: nil,
						},
					),
					Entry(
						"expression with threshold, both annotations -> valid",
						thresholdValidationTestConfig{
							annotations: map[string]string{
								"unrelated":                 "annotation",
								thresholdDegradedAnnotation: "10",
								thresholdCriticalAnnotation: "5",
							},
							expectedValidationIssues: nil,
						},
					),
					Entry(
						"expression with threshold, both legacy annotations -> valid",
						thresholdValidationTestConfig{
							annotations: map[string]string{
								"unrelated":                       "annotation",
								thresholdDegradedAnnotationLegacy: "10",
								thresholdCriticalAnnotationLegacy: "5",
							},
							expectedValidationIssues: nil,
						},
					),
					Entry(
						"expression with threshold, mixed current and legacy annotations -> valid",
						thresholdValidationTestConfig{
							annotations: map[string]string{
								"unrelated":                       "annotation",
								thresholdDegradedAnnotation:       "10",
								thresholdCriticalAnnotationLegacy: "5",
							},
							expectedValidationIssues: nil,
						},
					),
					Entry(
						"degraded annotation is not numerical -> invalid",
						thresholdValidationTestConfig{
							annotations: map[string]string{
								thresholdDegradedAnnotation: "1s",
							},
							expectedValidationIssues: []string{thresholdAnnotationsDegradedNonNumericalMessage("1s")},
						},
					),
					Entry(
						"critical annotation is not numerical -> invalid",
						thresholdValidationTestConfig{
							annotations: map[string]string{
								thresholdCriticalAnnotation: "abc",
							},
							expectedValidationIssues: []string{thresholdAnnotationsCriticalNonNumericalMessage("abc")},
						},
					),
					Entry(
						"both annotation are not numerical -> invalid",
						thresholdValidationTestConfig{
							annotations: map[string]string{
								thresholdDegradedAnnotation: "1s",
								thresholdCriticalAnnotation: "abc",
							},
							expectedValidationIssues: []string{
								thresholdAnnotationsDegradedNonNumericalMessage("1s"),
								thresholdAnnotationsCriticalNonNumericalMessage("abc"),
							},
						},
					),
				)
			},
		)

		Context(
			"converting a PrometheusRule resource to multiple API client calls", func() {
				var prometheusRuleReconciler *PrometheusRuleReconciler
				var recorder *urlRecordingRoundTripper

				BeforeEach(
					func() {
						var apiClientPool *ApiClientPool
						apiClientPool, recorder = urlRecordingApiClientPool()
						prometheusRuleReconciler = &PrometheusRuleReconciler{apiClientPool: apiClientPool}
					},
				)

				It(
					"should route alerting rules to check-rules API and recording rules to recording-rules API",
					func() {
						prometheusRule := map[string]any{}
						prometheusRuleYaml := `
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: mixed-rules
spec:
  groups:
  - name: my-group
    interval: 5m
    rules:
    - alert: high-latency
      expr: "histogram_quantile(0.99, rate(http_duration_seconds_bucket[5m])) > 1"
      for: 10m
      labels:
        severity: critical
      annotations:
        summary: "High latency detected"
        dash0-threshold-degraded: "0.5"
        dash0-threshold-critical: "1"
    - record: job:http_requests:rate5m
      expr: "sum(rate(http_requests_total[5m])) by (job)"
      labels:
        env: production
    - alert: high-error-rate
      expr: "rate(http_requests_total{status=~\"5..\"}[5m]) > 0.1"
      labels:
        severity: warning
      annotations:
        summary: "High error rate"
        dash0-threshold-degraded: "0.05"
        dash0-threshold-critical: "0.1"
`
						Expect(yaml.Unmarshal([]byte(prometheusRuleYaml), &prometheusRule)).To(Succeed())
						apiConfig := ApiConfig{
							Endpoint: "https://api.example.com/",
							Dataset:  "my-dataset",
							Token:    AuthorizationTokenTest,
						}
						preconditionValidationResult := &preconditionValidationResult{
							k8sName:             "mixed-rules",
							k8sNamespace:        TestNamespaceName,
							resource:            prometheusRule,
							validatedApiConfigs: []ValidatedApiConfigAndToken{{}},
						}
						resourceToRequestsResult :=
							prometheusRuleReconciler.MapResourceToApiCalls(
								preconditionValidationResult,
								apiConfig,
								upsertAction,
								logger,
							)

						// All 3 rules should be processed (2 alerting + 1 recording).
						Expect(resourceToRequestsResult.TotalProcessed()).To(Equal(3))
						Expect(resourceToRequestsResult.ApiRequests).To(HaveLen(3))
						Expect(resourceToRequestsResult.OriginsInResource).To(HaveLen(3))
						Expect(resourceToRequestsResult.ValidationIssues).To(BeEmpty())
						Expect(resourceToRequestsResult.SynchronizationErrors).To(BeEmpty())

						// First rule: alerting rule "high-latency" → routed to check-rules API.
						alertReq1 := resourceToRequestsResult.ApiRequests[0]
						Expect(alertReq1.ItemName).To(Equal("my-group - high-latency"))
						Expect(alertReq1.ApiClientCall.Method).To(Equal(http.MethodPut))
						alertReq1Url, alertReq1Body := executeAndRecordApiClientCall(alertReq1, recorder)
						Expect(alertReq1Url.Path).To(HavePrefix("/api/alerting/check-rules/"))
						Expect(alertReq1Body).To(ContainSubstring("histogram_quantile"))

						// Second rule: recording rule "job:http_requests:rate5m" → routed to recording-rules API.
						recordReq := resourceToRequestsResult.ApiRequests[1]
						Expect(recordReq.ItemName).To(Equal("my-group - job:http_requests:rate5m"))
						Expect(recordReq.ApiClientCall.Method).To(Equal(http.MethodPut))
						recordReqUrl, recordReqBody := executeAndRecordApiClientCall(recordReq, recorder)
						Expect(recordReqUrl.Path).To(HavePrefix("/api/recording-rules/"))
						Expect(recordReqBody).To(ContainSubstring("sum(rate(http_requests_total[5m])) by (job)"))

						// Third rule: alerting rule "high-error-rate" → routed to check-rules API.
						alertReq2 := resourceToRequestsResult.ApiRequests[2]
						Expect(alertReq2.ItemName).To(Equal("my-group - high-error-rate"))
						Expect(alertReq2.ApiClientCall.Method).To(Equal(http.MethodPut))
						alertReq2Url, alertReq2Body := executeAndRecordApiClientCall(alertReq2, recorder)
						Expect(alertReq2Url.Path).To(HavePrefix("/api/alerting/check-rules/"))
						Expect(alertReq2Body).To(ContainSubstring("rate(http_requests_total"))
					},
				)

				It(
					"should create unique origins even if alert names are not unique", func() {
						prometheusRule := map[string]any{}
						prometheusRuleYaml := `
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: prometheus-rule
spec:
  groups:
  - name: group-1
    interval: 5m
    rules:
    - alert: alert-1
      expr: "expression 1"
    - alert: alert-2
      expr: "expression 2"
    - alert: alert-1
      expr: "expression 3"
    - alert: alert-1
      expr: "expression 4"
    - record: alert-2
      expr: "expression 5"
  - name: group-2
    interval: 10m
    rules:
    - alert: alert-1
      expr: "expression 6"
`
						Expect(yaml.Unmarshal([]byte(prometheusRuleYaml), &prometheusRule)).To(Succeed())
						apiConfig := ApiConfig{Endpoint: "https://api.example.com/", Token: AuthorizationTokenTest}
						preconditionValidationResult := &preconditionValidationResult{
							k8sName:             "prometheus-rule",
							k8sNamespace:        TestNamespaceName,
							resource:            prometheusRule,
							validatedApiConfigs: []ValidatedApiConfigAndToken{{}},
						}
						resourceToRequestsResult :=
							prometheusRuleReconciler.MapResourceToApiCalls(
								preconditionValidationResult,
								apiConfig,
								upsertAction,
								logger,
							)
						Expect(resourceToRequestsResult.TotalProcessed()).To(Equal(6))
						Expect(resourceToRequestsResult.OriginsInResource).To(HaveLen(6))

						// verify uniqueness of origins
						origins := make(map[string]bool, len(resourceToRequestsResult.OriginsInResource))
						for _, origin := range resourceToRequestsResult.OriginsInResource {
							if origins[origin.Origin] {
								Fail("Duplicate origin string: " + origin.Origin)
							}
							origins[origin.Origin] = true
						}
						checkRule := func(origin string) ApiObjectOrigin {
							return ApiObjectOrigin{ObjectType: checkRuleObjectType, Origin: origin}
						}
						Expect(resourceToRequestsResult.OriginsInResource).To(
							ContainElements(
								checkRule("dash0-operator___test-namespace_prometheus-rule_group-1_alert-1"),
								checkRule("dash0-operator___test-namespace_prometheus-rule_group-1_alert-2"),
								checkRule("dash0-operator___test-namespace_prometheus-rule_group-1_alert-1_1"),
								checkRule("dash0-operator___test-namespace_prometheus-rule_group-1_alert-1_2"),
								ApiObjectOrigin{
									ObjectType: recordingRuleObjectType,
									Origin:     "dash0-operator___test-namespace_prometheus-rule_group-1_alert-2_1",
								},
								checkRule("dash0-operator___test-namespace_prometheus-rule_group-2_alert-1"),
							),
						)

						Expect(resourceToRequestsResult.ValidationIssues).To(BeEmpty())
						Expect(resourceToRequestsResult.SynchronizationErrors).To(BeEmpty())
						Expect(resourceToRequestsResult.ApiRequests).To(HaveLen(6))
						for i, expectedOrigin := range []string{
							"dash0-operator___test-namespace_prometheus-rule_group-1_alert-1",
							"dash0-operator___test-namespace_prometheus-rule_group-1_alert-2",
							"dash0-operator___test-namespace_prometheus-rule_group-1_alert-1_1",
							"dash0-operator___test-namespace_prometheus-rule_group-1_alert-1_2",
							"dash0-operator___test-namespace_prometheus-rule_group-1_alert-2_1",
							"dash0-operator___test-namespace_prometheus-rule_group-2_alert-1",
						} {
							Expect(resourceToRequestsResult.ApiRequests[i].Origin).To(Equal(expectedOrigin))
						}

						verifyRuleApiClientCall(
							resourceToRequestsResult.ApiRequests[0],
							recorder,
							"group-1 - alert-1",
							checkRuleApiBasePath+"dash0-operator___test-namespace_prometheus-rule_group-1_alert-1",
							"expression 1",
						)
						verifyRuleApiClientCall(
							resourceToRequestsResult.ApiRequests[1],
							recorder,
							"group-1 - alert-2",
							checkRuleApiBasePath+"dash0-operator___test-namespace_prometheus-rule_group-1_alert-2",
							"expression 2",
						)
						verifyRuleApiClientCall(
							resourceToRequestsResult.ApiRequests[2],
							recorder,
							"group-1 - alert-1",
							checkRuleApiBasePath+"dash0-operator___test-namespace_prometheus-rule_group-1_alert-1_1",
							"expression 3",
						)
						verifyRuleApiClientCall(
							resourceToRequestsResult.ApiRequests[3],
							recorder,
							"group-1 - alert-1",
							checkRuleApiBasePath+"dash0-operator___test-namespace_prometheus-rule_group-1_alert-1_2",
							"expression 4",
						)
						verifyRuleApiClientCall(
							resourceToRequestsResult.ApiRequests[4],
							recorder,
							"group-1 - alert-2",
							recordingRuleApiBasePath+"dash0-operator___test-namespace_prometheus-rule_group-1_alert-2_1",
							"expression 5",
						)
						verifyRuleApiClientCall(
							resourceToRequestsResult.ApiRequests[5],
							recorder,
							"group-2 - alert-1",
							checkRuleApiBasePath+"dash0-operator___test-namespace_prometheus-rule_group-2_alert-1",
							"expression 6",
						)
					},
				)

				DescribeTable(
					"should create unique origins if a rule name collides with the origin of another rule",
					func(groupsYaml string, expectedRules []ruleWithExpectedOrigin) {
						prometheusRule := map[string]any{}
						prometheusRuleYaml := `
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: prometheus-rule
spec:
  groups:
` + groupsYaml
						Expect(yaml.Unmarshal([]byte(prometheusRuleYaml), &prometheusRule)).To(Succeed())
						apiConfig := ApiConfig{Endpoint: "https://api.example.com/", Token: AuthorizationTokenTest}
						preconditionValidationResult := &preconditionValidationResult{
							k8sName:             "prometheus-rule",
							k8sNamespace:        TestNamespaceName,
							resource:            prometheusRule,
							validatedApiConfigs: []ValidatedApiConfigAndToken{{}},
						}
						resourceToRequestsResult :=
							prometheusRuleReconciler.MapResourceToApiCalls(
								preconditionValidationResult,
								apiConfig,
								upsertAction,
								logger,
							)
						Expect(resourceToRequestsResult.ValidationIssues).To(BeEmpty())
						Expect(resourceToRequestsResult.SynchronizationErrors).To(BeEmpty())
						Expect(resourceToRequestsResult.ApiRequests).To(HaveLen(len(expectedRules)))
						expectedOrigins := make([]ApiObjectOrigin, 0, len(expectedRules))
						for i, expectedRule := range expectedRules {
							origin := "dash0-operator___test-namespace_prometheus-rule_" + expectedRule.origin
							expectedOrigins = append(
								expectedOrigins,
								ApiObjectOrigin{ObjectType: checkRuleObjectType, Origin: origin},
							)
							Expect(resourceToRequestsResult.ApiRequests[i].Origin).To(Equal(origin))
							verifyRuleApiClientCall(
								resourceToRequestsResult.ApiRequests[i],
								recorder,
								expectedRule.itemName,
								checkRuleApiBasePath+origin,
								fmt.Sprintf("expression %d", i+1),
							)
						}
						Expect(resourceToRequestsResult.OriginsInResource).To(Equal(expectedOrigins))
					},
					Entry(
						"rule named like the origin of a preceding duplicate",
						`
  - name: group-1
    rules:
    - alert: alert-1
      expr: "expression 1"
    - alert: alert-1
      expr: "expression 2"
    - alert: alert-1_1
      expr: "expression 3"
`,
						[]ruleWithExpectedOrigin{
							{itemName: "group-1 - alert-1", origin: "group-1_alert-1"},
							{itemName: "group-1 - alert-1", origin: "group-1_alert-1_2"},
							{itemName: "group-1 - alert-1_1", origin: "group-1_alert-1_1"},
						},
					),
					Entry(
						"rule named like the origin of a subsequent duplicate",
						`
  - name: group-1
    rules:
    - alert: alert-1_1
      expr: "expression 1"
    - alert: alert-1
      expr: "expression 2"
    - alert: alert-1
      expr: "expression 3"
`,
						[]ruleWithExpectedOrigin{
							{itemName: "group-1 - alert-1_1", origin: "group-1_alert-1_1"},
							{itemName: "group-1 - alert-1", origin: "group-1_alert-1"},
							{itemName: "group-1 - alert-1", origin: "group-1_alert-1_2"},
						},
					),
					Entry(
						"rule named like the origin of a duplicate in the middle of the duplicates",
						`
  - name: group-1
    rules:
    - alert: alert-1
      expr: "expression 1"
    - alert: alert-1
      expr: "expression 2"
    - alert: alert-1
      expr: "expression 3"
    - alert: alert-1_2
      expr: "expression 4"
`,
						[]ruleWithExpectedOrigin{
							{itemName: "group-1 - alert-1", origin: "group-1_alert-1"},
							{itemName: "group-1 - alert-1", origin: "group-1_alert-1_1"},
							{itemName: "group-1 - alert-1", origin: "group-1_alert-1_3"},
							{itemName: "group-1 - alert-1_2", origin: "group-1_alert-1_2"},
						},
					),
					Entry(
						"group and rule names that render the same origin across groups",
						`
  - name: group_a
    rules:
    - alert: alert-1
      expr: "expression 1"
  - name: group
    rules:
    - alert: a_alert-1
      expr: "expression 2"
`,
						[]ruleWithExpectedOrigin{
							{itemName: "group_a - alert-1", origin: "group_a_alert-1"},
							{itemName: "group - a_alert-1", origin: "group_a_alert-1_1"},
						},
					),
				)

				DescribeTable(
					"should report a malformed rule as a non-retryable conversion error",
					func(action apiAction) {
						prometheusRule := map[string]any{}
						prometheusRuleYaml := `
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: malformed-rule
spec:
  groups:
  - name: group
    rules:
    - alert: alert
      expr: up == 0
      for:
        minutes: 5
`
						Expect(yaml.Unmarshal([]byte(prometheusRuleYaml), &prometheusRule)).To(Succeed())
						resourceToRequestsResult :=
							prometheusRuleReconciler.MapResourceToApiCalls(
								&preconditionValidationResult{
									k8sName:      "malformed-rule",
									k8sNamespace: TestNamespaceName,
									resource:     prometheusRule,
								},
								ApiConfig{Endpoint: "https://api.example.com/", Token: AuthorizationTokenTest},
								action,
								logger,
							)

						Expect(resourceToRequestsResult.ApiRequests).To(BeEmpty())
						Expect(resourceToRequestsResult.SynchronizationErrors).To(HaveKeyWithValue(
							preconditionErrorItemName,
							ContainSubstring("cannot unmarshal object"),
						))
						Expect(resourceToRequestsResult.SynchronizationErrorStatusCodes).To(Equal(map[string]int{
							preconditionErrorItemName: http.StatusBadRequest,
						}))
					},
					Entry("upsert", upsertAction),
					Entry("delete", deleteAction),
				)
			},
		)

		Context(
			"converting a single Prometheus rule to an API client call", func() {

				It(
					"should process a rule that has both record and alert as an alerting rule", func() {
						// In the production flow, recording rules (rule.Record != "") are handled
						// separately in MapResourceToApiCalls before convertAlertingRuleToCheckRule
						// is called. If a rule somehow has both Record and Alert set,
						// convertAlertingRuleToCheckRule treats it as an alerting rule.
						checkRule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{
								Record: "record",
								Alert:  "alert",
							},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						Expect(ok).To(BeTrue())
						Expect(validationIssues).To(BeEmpty())
						Expect(checkRule).NotTo(BeNil())
					},
				)

				It(
					"should treat an empty rule as invalid", func() {
						checkRule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						Expect(ok).To(BeFalse())
						Expect(validationIssues).To(HaveLen(1))
						Expect(validationIssues).To(ContainElement("rule has neither the alert nor the record attribute"))
						Expect(checkRule).To(BeNil())
					},
				)

				It(
					"should treat a rule without alert or record as invalid", func() {
						checkRule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{
								Expr:          intstr.FromString("expr"),
								For:           ptr.To(prometheusv1.Duration("10s")),
								KeepFiringFor: ptr.To(prometheusv1.NonEmptyDuration("10s")),
							},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						Expect(ok).To(BeFalse())
						Expect(validationIssues).To(HaveLen(1))
						Expect(validationIssues).To(ContainElement("rule has neither the alert nor the record attribute"))
						Expect(checkRule).To(BeNil())
					},
				)

				It(
					"should treat a rule with empty expression as invalid", func() {
						checkRule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{
								Alert: "alert",
								Expr:  intstr.FromString(""),
							},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						Expect(ok).To(BeFalse())
						Expect(validationIssues).To(HaveLen(1))
						Expect(validationIssues).To(ContainElement("the rule has no expression attribute (or the expression attribute is empty)"))
						Expect(checkRule).To(BeNil())
					},
				)

				It(
					"should convert an almost empty rule", func() {
						checkRule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{
								Alert: "alert",
							},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						Expect(ok).To(BeTrue())
						Expect(validationIssues).To(BeEmpty())
						alertRule, err := mapToPrometheusAlertRule(checkRule)
						Expect(err).ToNot(HaveOccurred())
						apiClientCall, err := (&PrometheusRuleReconciler{}).createCheckRuleApiClientCall(
							"rule-origin",
							upsertAction,
							ApiConfig{Endpoint: "https://api.dash0.com/", Dataset: "dataset"},
							alertRule,
						)
						Expect(err).ToNot(HaveOccurred())
						Expect(apiClientCall.Method).To(Equal(http.MethodPut))
						Expect(apiClientCall.Url).To(Equal("https://api.dash0.com/api/alerting/check-rules/rule-origin?dataset=dataset"))
					},
				)

				It(
					"should convert a rule with all attributes", func() {
						checkRule, validationIssues, ok := convertAlertingRuleToCheckRule(
							prometheusv1.Rule{
								Alert:         "alert",
								Expr:          intstr.FromString("expr"),
								For:           ptr.To(prometheusv1.Duration("10s")),
								KeepFiringFor: ptr.To(prometheusv1.NonEmptyDuration("20s")),
								Annotations: map[string]string{
									"annotation1": "annotation value 1",
									"annotation2": "annotation value 2",
								},
								Labels: map[string]string{
									"label1": "label value 1",
									"label2": "label value 2",
								},
							},
							upsertAction,
							"group",
							ptr.To(prometheusv1.Duration("10m")),
							nil,
							logger,
						)

						Expect(ok).To(BeTrue())
						Expect(validationIssues).To(BeEmpty())
						alertRule, err := mapToPrometheusAlertRule(checkRule)
						Expect(err).ToNot(HaveOccurred())
						apiClientCall, err := (&PrometheusRuleReconciler{}).createCheckRuleApiClientCall(
							"rule-origin",
							upsertAction,
							ApiConfig{Endpoint: "https://api.dash0.com/", Dataset: "dataset"},
							alertRule,
						)
						Expect(err).ToNot(HaveOccurred())
						Expect(apiClientCall.Method).To(Equal(http.MethodPut))
						Expect(apiClientCall.Url).To(Equal("https://api.dash0.com/api/alerting/check-rules/rule-origin?dataset=dataset"))
					},
				)

				Context(
					"merging metadata annotations with rule annotations", func() {
						It(
							"should use only rule annotations when metadata annotations are nil", func() {
								rule, validationIssues, ok := convertAlertingRuleToCheckRule(
									prometheusv1.Rule{
										Alert: "alert",
										Expr:  intstr.FromString("vector(1)"),
										Annotations: map[string]string{
											"rule-key": "rule-value",
										},
									},
									upsertAction,
									"group",
									ptr.To(prometheusv1.Duration("10m")),
									nil,
									logger,
								)

								Expect(ok).To(BeTrue())
								Expect(validationIssues).To(BeEmpty())
								Expect(rule.Annotations).To(HaveLen(1))
								Expect(rule.Annotations["rule-key"]).To(Equal("rule-value"))
							},
						)

						It(
							"should use only metadata annotations when rule annotations are nil", func() {
								rule, validationIssues, ok := convertAlertingRuleToCheckRule(
									prometheusv1.Rule{
										Alert:       "alert",
										Expr:        intstr.FromString("vector(1)"),
										Annotations: nil,
									},
									upsertAction,
									"group",
									ptr.To(prometheusv1.Duration("10m")),
									map[string]string{
										"metadata-key": "metadata-value",
									},
									logger,
								)

								Expect(ok).To(BeTrue())
								Expect(validationIssues).To(BeEmpty())
								Expect(rule.Annotations).To(HaveLen(1))
								Expect(rule.Annotations["metadata-key"]).To(Equal("metadata-value"))
							},
						)

						It(
							"should use only metadata annotations when rule annotations are empty", func() {
								rule, validationIssues, ok := convertAlertingRuleToCheckRule(
									prometheusv1.Rule{
										Alert:       "alert",
										Expr:        intstr.FromString("vector(1)"),
										Annotations: map[string]string{},
									},
									upsertAction,
									"group",
									ptr.To(prometheusv1.Duration("10m")),
									map[string]string{
										"metadata-key": "metadata-value",
									},
									logger,
								)

								Expect(ok).To(BeTrue())
								Expect(validationIssues).To(BeEmpty())
								Expect(rule.Annotations).To(HaveLen(1))
								Expect(rule.Annotations["metadata-key"]).To(Equal("metadata-value"))
							},
						)

						It(
							"should merge metadata and rule annotations when both have different keys", func() {
								rule, validationIssues, ok := convertAlertingRuleToCheckRule(
									prometheusv1.Rule{
										Alert: "alert",
										Expr:  intstr.FromString("vector(1)"),
										Annotations: map[string]string{
											"rule-key": "rule-value",
										},
									},
									upsertAction,
									"group",
									ptr.To(prometheusv1.Duration("10m")),
									map[string]string{
										"metadata-key": "metadata-value",
									},
									logger,
								)

								Expect(ok).To(BeTrue())
								Expect(validationIssues).To(BeEmpty())
								Expect(rule.Annotations).To(HaveLen(2))
								Expect(rule.Annotations["metadata-key"]).To(Equal("metadata-value"))
								Expect(rule.Annotations["rule-key"]).To(Equal("rule-value"))
							},
						)

						It(
							"should give priority to rule annotations when there are conflicts", func() {
								rule, validationIssues, ok := convertAlertingRuleToCheckRule(
									prometheusv1.Rule{
										Alert: "alert",
										Expr:  intstr.FromString("vector(1)"),
										Annotations: map[string]string{
											"common-key": "rule-value",
											"rule-key":   "rule-value",
										},
									},
									upsertAction,
									"group",
									ptr.To(prometheusv1.Duration("10m")),
									map[string]string{
										"common-key":   "metadata-value",
										"metadata-key": "metadata-value",
									},
									logger,
								)

								Expect(ok).To(BeTrue())
								Expect(validationIssues).To(BeEmpty())
								Expect(rule.Annotations).To(HaveLen(3))
								Expect(rule.Annotations["common-key"]).To(Equal("rule-value"))
								Expect(rule.Annotations["metadata-key"]).To(Equal("metadata-value"))
								Expect(rule.Annotations["rule-key"]).To(Equal("rule-value"))
							},
						)

						It(
							"should handle empty map when both annotations are nil", func() {
								rule, validationIssues, ok := convertAlertingRuleToCheckRule(
									prometheusv1.Rule{
										Alert:       "alert",
										Expr:        intstr.FromString("vector(1)"),
										Annotations: nil,
									},
									upsertAction,
									"group",
									ptr.To(prometheusv1.Duration("10m")),
									nil,
									logger,
								)

								Expect(ok).To(BeTrue())
								Expect(validationIssues).To(BeEmpty())
								Expect(rule.Annotations).NotTo(BeNil())
								Expect(rule.Annotations).To(BeEmpty())
							},
						)

						It(
							"should allow rule to override metadata annotation with empty string", func() {
								rule, validationIssues, ok := convertAlertingRuleToCheckRule(
									prometheusv1.Rule{
										Alert: "alert",
										Expr:  intstr.FromString("vector(1)"),
										Annotations: map[string]string{
											"common-key": "",
										},
									},
									upsertAction,
									"group",
									ptr.To(prometheusv1.Duration("10m")),
									map[string]string{
										"common-key": "metadata-value",
									},
									logger,
								)

								Expect(ok).To(BeTrue())
								Expect(validationIssues).To(BeEmpty())
								Expect(rule.Annotations).To(HaveLen(1))
								Expect(rule.Annotations["common-key"]).To(Equal(""))
							},
						)
					},
				)
			},
		)
	},
)

func createPrometheusRuleCrdReconciler() *PrometheusRuleCrdReconciler {
	crdReconciler := NewPrometheusRuleCrdReconciler(
		k8sClient,
		k8sClient,
		&DummyLeaderElectionAware{Leader: true},
		testApiClientPool(),
	)

	// We create the controller multiple times in tests, this option is required, otherwise the controller
	// runtime will complain.
	crdReconciler.skipNameValidation = true
	return crdReconciler
}

func expectFetchOriginsGetRequestCustom(clusterId string, endpoint string, authHeader string, dataset string) {
	gock.New(endpoint).
		Get("/api/alerting/check-rules").
		MatchHeader("Authorization", authHeader).
		MatchParam("dataset", dataset).
		ParamPresent("originPrefix").
		Times(1).
		Reply(200).
		JSON(
			[]map[string]string{
				{
					"origin": fmt.Sprintf(
						"dash0-operator_%s_%s_test-namespace_test-rule_dash0|group-1_rule-1-1",
						clusterId,
						dataset,
					),
				},
				{
					"origin": fmt.Sprintf(
						"dash0-operator_%s_%s_test-namespace_test-rule_dash0|group-1_rule-1-2",
						clusterId,
						dataset,
					),
				},
				{
					"origin": fmt.Sprintf(
						"dash0-operator_%s_%s_test-namespace_test-rule_dash0|group-2_rule-2-1",
						clusterId,
						dataset,
					),
				},
				{
					"origin": fmt.Sprintf(
						"dash0-operator_%s_%s_test-namespace_test-rule_dash0|group-2_rule-2-2",
						clusterId,
						dataset,
					),
				},
			},
		)
	gock.New(endpoint).
		Get("/api/recording-rules").
		MatchHeader("Authorization", authHeader).
		MatchParam("dataset", dataset).
		ParamPresent("originPrefix").
		Times(1).
		Reply(200).
		JSON([]map[string]string{})
}

func ruleOriginForResource(
	clusterId string,
	dataset string,
	resourceName string,
	rule checkRuleRequestExpectation,
) string {
	return fmt.Sprintf(
		"dash0-operator_%s_%s_%s_%s_%s_%s",
		clusterId,
		dataset,
		TestNamespaceName,
		resourceName,
		strings.ReplaceAll(rule.group, "/", "|"),
		rule.alert,
	)
}

// expectFetchExistingRuleOriginsGetRequests expects one request to each list endpoint (check rules and recording rules)
// with exactly the given origin prefix, and responds with the given origins.
func expectFetchExistingRuleOriginsGetRequests(
	endpoint string,
	authHeader string,
	dataset string,
	originPrefix string,
	checkRuleOrigins []string,
	recordingRuleOrigins []string,
) {
	checkRules := make([]map[string]string, 0, len(checkRuleOrigins))
	for _, origin := range checkRuleOrigins {
		checkRules = append(checkRules, map[string]string{"origin": origin})
	}
	recordingRules := make([]map[string]any, 0, len(recordingRuleOrigins))
	for _, origin := range recordingRuleOrigins {
		recordingRules = append(recordingRules, map[string]any{
			"metadata": map[string]any{
				"labels": map[string]string{"dash0.com/origin": origin},
			},
		})
	}
	originPrefixRegex := "^" + regexp.QuoteMeta(originPrefix) + "$"
	gock.New(endpoint).
		Get("/api/alerting/check-rules").
		MatchHeader("Authorization", authHeader).
		MatchParam("dataset", dataset).
		MatchParam("originPrefix", originPrefixRegex).
		Times(1).
		Reply(200).
		JSON(checkRules)
	gock.New(endpoint).
		Get("/api/recording-rules").
		MatchHeader("Authorization", authHeader).
		MatchParam("dataset", dataset).
		MatchParam("originPrefix", originPrefixRegex).
		Times(1).
		Reply(200).
		JSON(recordingRules)
}

// expectFetchExistingOriginsForDefaultRuleResource expects the requests for fetching the existing origins of the
// resource test-rule, and responds with the origins of all rules in the default spec.
func expectFetchExistingOriginsForDefaultRuleResource(clusterId string) {
	expectFetchExistingOriginsForDefaultRuleResourceCustom(
		clusterId,
		ApiEndpointTest,
		AuthorizationHeaderTest,
		DatasetCustomTest,
		defaultCheckRuleRequests(),
		defaultRecordingRuleRequests(),
	)
}

func expectFetchExistingOriginsForDefaultRuleResourceCustom(
	clusterId string,
	endpoint string,
	authHeader string,
	dataset string,
	existingCheckRules []checkRuleRequestExpectation,
	existingRecordingRules []checkRuleRequestExpectation,
) {
	resourceName := defaultRuleObjectMeta.Name
	checkRuleOrigins := make([]string, 0, len(existingCheckRules))
	for _, rule := range existingCheckRules {
		checkRuleOrigins = append(checkRuleOrigins, ruleOriginForResource(clusterId, dataset, resourceName, rule))
	}
	recordingRuleOrigins := make([]string, 0, len(existingRecordingRules))
	for _, rule := range existingRecordingRules {
		recordingRuleOrigins = append(recordingRuleOrigins, ruleOriginForResource(clusterId, dataset, resourceName, rule))
	}
	expectFetchExistingRuleOriginsGetRequests(
		endpoint,
		authHeader,
		dataset,
		fmt.Sprintf("dash0-operator_%s_%s_%s_%s_", clusterId, dataset, TestNamespaceName, resourceName),
		checkRuleOrigins,
		recordingRuleOrigins,
	)
}

func expectFetchOriginsGetRequest(clusterId string) {
	expectFetchOriginsGetRequestCustom(clusterId, ApiEndpointTest, AuthorizationHeaderTest, DatasetCustomTest)
}

func expectCheckRulePutRequestsCustom(
	clusterId string,
	endpoint string,
	authHeader string,
	dataset string,
	expectedRequests []checkRuleRequestExpectation,
) {
	for _, expectedRequest := range expectedRequests {
		origin :=
			fmt.Sprintf(
				"dash0-operator_%s_%s_test-namespace_test-rule_%s_%s",
				clusterId,
				dataset,
				strings.ReplaceAll(expectedRequest.group, "/", "|"),
				expectedRequest.alert,
			)
		expectedPath := fmt.Sprintf("%s.*%s", checkRuleApiBasePath, origin)
		gock.New(endpoint).
			Put(expectedPath).
			MatchHeader("Authorization", authHeader).
			MatchParam("dataset", dataset).
			Times(1).
			Reply(200).
			JSON(
				map[string]any{
					"id":      origin,
					"dataset": dataset,
				},
			)
	}
}

func expectCheckRulePutRequests(clusterId string, expectedRequests []checkRuleRequestExpectation) {
	expectCheckRulePutRequestsCustom(clusterId, ApiEndpointTest, AuthorizationHeaderTest, DatasetCustomTest, expectedRequests)
}

func expectRecordingRulePutRequestsCustom(
	clusterId string,
	endpoint string,
	authHeader string,
	dataset string,
	expectedRequests []checkRuleRequestExpectation,
) {
	for _, expectedRequest := range expectedRequests {
		origin :=
			fmt.Sprintf(
				"dash0-operator_%s_%s_test-namespace_test-rule_%s_%s",
				clusterId,
				dataset,
				strings.ReplaceAll(expectedRequest.group, "/", "|"),
				expectedRequest.alert,
			)
		expectedPath := fmt.Sprintf("%s.*%s", recordingRuleApiBasePath, origin)
		gock.New(endpoint).
			Put(expectedPath).
			MatchHeader("Authorization", authHeader).
			MatchParam("dataset", dataset).
			Times(1).
			Reply(200).
			JSON(
				map[string]any{
					"id":      origin,
					"dataset": dataset,
				},
			)
	}
}

func expectRecordingRulePutRequests(clusterId string, expectedRequests []checkRuleRequestExpectation) {
	expectRecordingRulePutRequestsCustom(clusterId, ApiEndpointTest, AuthorizationHeaderTest, DatasetCustomTest, expectedRequests)
}

// expectRulePutRequestsForResource expects one PUT request per given rule, derived from the PrometheusRule resource
// with the given name, to the given API base path (check rules or recording rules).
func expectRulePutRequestsForResource(
	clusterId string,
	resourceName string,
	apiBasePath string,
	expectedRequests []checkRuleRequestExpectation,
) {
	for _, expectedRequest := range expectedRequests {
		origin := ruleOriginForResource(clusterId, DatasetCustomTest, resourceName, expectedRequest)
		gock.New(ApiEndpointTest).
			Put("^"+regexp.QuoteMeta(apiBasePath+origin)+"$").
			MatchHeader("Authorization", AuthorizationHeaderTest).
			MatchParam("dataset", DatasetCustomTest).
			Times(1).
			Reply(200).
			JSON(
				map[string]any{
					"id":      origin,
					"dataset": DatasetCustomTest,
				},
			)
	}
}

func defaultRecordingRuleRequests() []checkRuleRequestExpectation {
	return []checkRuleRequestExpectation{
		{
			group: "dash0/group-1",
			alert: "rule-1-3",
		},
	}
}

// expectAllRuleRequestsWithHttpStatus expects every attempt of the requests with the given method for the check rules and
// recording rules of the default spec, and responds with the given status.
func expectAllRuleRequestsWithHttpStatus(method string, status int) {
	const attemptsPerRequest = 3
	for basePath, rules := range map[string][]checkRuleRequestExpectation{
		checkRuleApiBasePath:     defaultCheckRuleRequests(),
		recordingRuleApiBasePath: defaultRecordingRuleRequests(),
	} {
		request := gock.New(ApiEndpointTest)
		request.Method = method
		request.Path(basePath+".*").
			MatchHeader("Authorization", AuthorizationHeaderTest).
			MatchParam("dataset", DatasetCustomTest).
			Times(len(rules) * attemptsPerRequest).
			Reply(status).
			JSON(map[string]string{})
	}
}

func expectCheckRuleDeleteRequests(clusterId string, expectedRequests []checkRuleRequestExpectation) {
	expectCheckRuleDeleteRequestsWithHttpStatus(clusterId, expectedRequests, http.StatusOK)
}

func expectCheckRuleDeleteRequestsWithHttpStatus(
	clusterId string,
	expectedRequests []checkRuleRequestExpectation,
	status int,
) {
	for _, expectedRequest := range expectedRequests {
		origin :=
			fmt.Sprintf(
				"dash0-operator_%s_test-dataset_test-namespace_test-rule_%s_%s",
				clusterId,
				strings.ReplaceAll(expectedRequest.group, "/", "|"),
				expectedRequest.alert,
			)
		expectedPath := fmt.Sprintf("%s.*%s", checkRuleApiBasePath, origin)
		gock.New(ApiEndpointTest).
			Delete(expectedPath).
			MatchHeader("Authorization", AuthorizationHeaderTest).
			MatchParam("dataset", DatasetCustomTest).
			Times(1).
			Reply(status)
	}
}

func expectRecordingRuleDeleteRequests(clusterId string, expectedRequests []checkRuleRequestExpectation) {
	expectRecordingRuleDeleteRequestsWithHttpStatus(clusterId, expectedRequests, http.StatusOK)
}

func expectRecordingRuleDeleteRequestsWithHttpStatus(
	clusterId string,
	expectedRequests []checkRuleRequestExpectation,
	status int,
) {
	for _, expectedRequest := range expectedRequests {
		origin :=
			fmt.Sprintf(
				"dash0-operator_%s_test-dataset_test-namespace_test-rule_%s_%s",
				clusterId,
				strings.ReplaceAll(expectedRequest.group, "/", "|"),
				expectedRequest.alert,
			)
		expectedPath := fmt.Sprintf("%s.*%s", recordingRuleApiBasePath, origin)
		gock.New(ApiEndpointTest).
			Delete(expectedPath).
			MatchHeader("Authorization", AuthorizationHeaderTest).
			MatchParam("dataset", DatasetCustomTest).
			Times(1).
			Reply(status)
	}
}

func createDefaultPrometheusRuleResource() unstructured.Unstructured {
	return createDefaultPrometheusRuleResourceWithEnableLabel("")
}

func createDefaultPrometheusRuleResourceWithEnableLabel(dash0EnableLabelValue string) unstructured.Unstructured {
	objectMeta := defaultRuleObjectMeta
	if dash0EnableLabelValue != "" {
		objectMeta.Labels = map[string]string{
			"dash0.com/enable": dash0EnableLabelValue,
		}
	}
	return createPrometheusRuleResourceWithObjectMeta(createDefaultSpec(), objectMeta)
}

func createPrometheusRuleResource(spec prometheusv1.PrometheusRuleSpec) unstructured.Unstructured {
	return createPrometheusRuleResourceWithObjectMeta(spec, defaultRuleObjectMeta)
}

// createDisabledPrometheusRuleResourcesInKubernetes creates PrometheusRule resources with the label
// dash0.com/enable=false and the default spec in the test namespace, and returns a function that deletes them again.
func createDisabledPrometheusRuleResourcesInKubernetes(ctx context.Context, names []string) func() {
	ruleResources := make([]*unstructured.Unstructured, 0, len(names))
	for _, name := range names {
		objectMeta := defaultRuleObjectMeta
		objectMeta.Name = name
		objectMeta.Labels = map[string]string{"dash0.com/enable": "false"}
		ruleResource := createPrometheusRuleResourceWithObjectMeta(createDefaultSpec(), objectMeta)
		Expect(k8sClient.Create(ctx, &ruleResource)).To(Succeed())
		ruleResources = append(ruleResources, &ruleResource)
	}
	return func() {
		for _, ruleResource := range ruleResources {
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, ruleResource))).To(Succeed())
		}
	}
}

func createPrometheusRuleResourceWithObjectMeta(
	spec prometheusv1.PrometheusRuleSpec,
	objectMeta metav1.ObjectMeta,
) unstructured.Unstructured {
	rule := prometheusv1.PrometheusRule{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "monitoring.coreos.com/v1",
			Kind:       "PrometheusRule",
		},
		ObjectMeta: objectMeta,
		Spec:       spec,
	}
	marshalled, err := json.Marshal(rule)
	Expect(err).NotTo(HaveOccurred())
	unstructuredObject := unstructured.Unstructured{}
	err = json.Unmarshal(marshalled, &unstructuredObject)
	Expect(err).NotTo(HaveOccurred())
	return unstructuredObject
}

func createDefaultSpec() prometheusv1.PrometheusRuleSpec {
	return prometheusv1.PrometheusRuleSpec{
		Groups: []prometheusv1.RuleGroup{
			{
				Name: "dash0/group-1",
				Rules: []prometheusv1.Rule{
					{
						Alert: "rule-1-1",
						Expr:  intstr.FromString("vector(1)"),
					},
					{
						Alert: "rule-1-2",
						Expr:  intstr.FromString("vector(1)"),
					},
					{
						Record: "rule-1-3",
						Expr:   intstr.FromString("vector(1)"),
					},
				},
			},
			{
				Name: "dash0/group-2",
				Rules: []prometheusv1.Rule{
					{
						Alert: "rule-2-1",
						Expr:  intstr.FromString("vector(1)"),
					},
					{
						Alert: "rule-2-2",
						Expr:  intstr.FromString("vector(1)"),
					},
				},
			},
		},
	}
}

func ensurePrometheusRuleCrdExists(ctx context.Context) {
	prometheusRuleCrd = EnsurePrometheusRuleCrdExists(
		ctx,
		k8sClient,
	)
}

func deletePrometheusRuleCrdIfItExists(ctx context.Context) {
	if prometheusRuleCrd != nil {
		DeletePrometheusRuleCrdIfItExists(ctx, k8sClient)
		prometheusRuleCrd = nil
	}
}

func isWatchingPrometheusRuleResources(prometheusRuleCrdReconciler *PrometheusRuleCrdReconciler) bool {
	ruleReconciler := prometheusRuleCrdReconciler.prometheusRuleReconciler
	ruleReconciler.ControllerStopFunctionLock().Lock()
	defer ruleReconciler.ControllerStopFunctionLock().Unlock()
	return ruleReconciler.IsWatching()
}

func defaultCheckRuleRequests() []checkRuleRequestExpectation {
	return []checkRuleRequestExpectation{
		{
			group: "dash0/group-1",
			alert: "rule-1-1",
		},
		{
			group: "dash0/group-1",
			alert: "rule-1-2",
		},
		{
			group: "dash0/group-2",
			alert: "rule-2-1",
		},
		{
			group: "dash0/group-2",
			alert: "rule-2-2",
		},
	}
}

func expectedPrometheusSyncResult(
	clusterId string,
	apiEndpoint string,
	dataset string,
	originPattern string,
) dash0common.PrometheusRuleSynchronizationResult {
	return dash0common.PrometheusRuleSynchronizationResult{
		SynchronizationStatus: dash0common.ThirdPartySynchronizationStatusSuccessful,
		AlertingRulesTotal:    4,
		RecordingRulesTotal:   1,
		InvalidRulesTotal:     0,
		InvalidRules:          nil,
		SynchronizationResults: []dash0common.PrometheusRuleSynchronizationResultPerEndpointAndDataset{
			{
				Dash0ApiEndpoint:       apiEndpoint,
				Dash0Dataset:           dataset,
				SynchronizedRulesTotal: 5,
				SynchronizedRulesAttributes: map[string]dash0common.PrometheusRuleSynchronizedRuleAttributes{
					"dash0/group-1 - rule-1-1": {
						Dash0Origin: fmt.Sprintf(originPattern, clusterId, "dash0|group-1", "rule-1-1"),
					},
					"dash0/group-1 - rule-1-2": {
						Dash0Origin: fmt.Sprintf(originPattern, clusterId, "dash0|group-1", "rule-1-2"),
					},
					"dash0/group-1 - rule-1-3": {
						Dash0Origin: fmt.Sprintf(originPattern, clusterId, "dash0|group-1", "rule-1-3"),
					},
					"dash0/group-2 - rule-2-1": {
						Dash0Origin: fmt.Sprintf(originPattern, clusterId, "dash0|group-2", "rule-2-1"),
					},
					"dash0/group-2 - rule-2-2": {
						Dash0Origin: fmt.Sprintf(originPattern, clusterId, "dash0|group-2", "rule-2-2"),
					},
				},
				SynchronizationErrorsTotal: 0,
				SynchronizationErrors:      nil,
			},
		},
	}
}

func defaultExpectedPrometheusSyncResult(clusterId string) dash0common.PrometheusRuleSynchronizationResult {
	return expectedPrometheusSyncResult(clusterId, ApiEndpointStandardizedTest, DatasetCustomTest, checkRuleOriginPattern)
}

func verifyRuleApiClientCall(
	apiRequest WrappedApiRequest,
	recorder *urlRecordingRoundTripper,
	itemName string,
	expectedPath string,
	expression string,
) {
	GinkgoHelper()
	Expect(apiRequest.ItemName).To(Equal(itemName))
	Expect(apiRequest.ApiClientCall.Method).To(Equal(http.MethodPut))
	requestUrl, body := executeAndRecordApiClientCall(apiRequest, recorder)
	Expect(requestUrl.Path).To(Equal(expectedPath))
	Expect(body).To(ContainSubstring(expression))
}

// executeAndRecordApiClientCall executes the API client call of the given request against the recorder that backs the
// reconciler's API client pool, and returns the URL and the body of the HTTP request the call has issued.
func executeAndRecordApiClientCall(
	apiRequest WrappedApiRequest,
	recorder *urlRecordingRoundTripper,
) (*url.URL, string) {
	GinkgoHelper()
	Expect(apiRequest.ApiClientCall).ToNot(BeNil())
	recordedBefore := len(recorder.urls)
	_, _ = apiRequest.ApiClientCall.Execute(context.Background())
	Expect(recorder.urls).To(HaveLen(recordedBefore + 1))
	return recorder.urls[recordedBefore], recorder.bodies[recordedBefore]
}

func verifyPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
	ctx context.Context,
	k8sClient client.Client,
	expectedResult dash0common.PrometheusRuleSynchronizationResult,
) {
	Eventually(
		func(g Gomega) {
			monRes := LoadMonitoringResourceOrFail(ctx, k8sClient, g)
			results := monRes.Status.PrometheusRuleSynchronizationResults
			g.Expect(results).NotTo(BeNil())
			g.Expect(results).To(HaveLen(1))
			result := results[fmt.Sprintf("%s/%s", TestNamespaceName, "test-rule")]
			g.Expect(result).NotTo(BeNil())

			actualSyncResult := &result.SynchronizationResults[0]
			expectedSyncResult := &expectedResult.SynchronizationResults[0]

			if len(expectedSyncResult.SynchronizationErrors) > 0 {
				// http errors contain a different random path for each run
				g.Expect(actualSyncResult.SynchronizationErrors).To(HaveLen(len(expectedSyncResult.SynchronizationErrors)))
				for _, expectedSyncErrRegex := range expectedSyncResult.SynchronizationErrors {
					g.Expect(actualSyncResult.SynchronizationErrors).To(ContainElement(MatchRegexp(expectedSyncErrRegex)))
				}
			}

			// The HTTP status codes for failed synchronizations are only verified when the expectation provides them
			// (most tests do not care about the exact codes); otherwise they are ignored below.
			if expectedSyncResult.SynchronizationErrorHttpStatusCodes != nil {
				g.Expect(actualSyncResult.SynchronizationErrorHttpStatusCodes).
					To(Equal(expectedSyncResult.SynchronizationErrorHttpStatusCodes))
			}

			// we do not verify the exact timestamp
			expectedResult.SynchronizedAt = result.SynchronizedAt
			// errors have been verified using regex
			expectedSyncResult.SynchronizationErrors = nil
			actualSyncResult.SynchronizationErrors = nil
			// status codes have been verified above (if provided)
			expectedSyncResult.SynchronizationErrorHttpStatusCodes = nil
			actualSyncResult.SynchronizationErrorHttpStatusCodes = nil

			g.Expect(result).To(Equal(expectedResult))
		},
	).Should(Succeed())
}

func verifyNoPrometheusRuleSynchronizationResultHasBeenWrittenToMonitoringResourceStatus(
	ctx context.Context,
	k8sClient client.Client,
) {
	Consistently(
		func(g Gomega) {
			monRes := LoadMonitoringResourceOrFail(ctx, k8sClient, g)
			results := monRes.Status.PrometheusRuleSynchronizationResults
			g.Expect(results).To(BeNil())
		}, 200*time.Millisecond, 50*time.Millisecond,
	).Should(Succeed())
}

func expectCheckRuleDeleteRequestsCustom(
	clusterId string,
	endpoint string,
	authHeader string,
	dataset string,
	expectedRequests []checkRuleRequestExpectation,
	status int,
) {
	for _, expectedRequest := range expectedRequests {
		origin :=
			fmt.Sprintf(
				"dash0-operator_%s_%s_test-namespace_test-rule_%s_%s",
				clusterId,
				dataset,
				strings.ReplaceAll(expectedRequest.group, "/", "|"),
				expectedRequest.alert,
			)
		expectedPath := fmt.Sprintf("%s.*%s", checkRuleApiBasePath, origin)
		gock.New(endpoint).
			Delete(expectedPath).
			MatchHeader("Authorization", authHeader).
			MatchParam("dataset", dataset).
			Times(1).
			Reply(status)
	}
}

func expectRecordingRuleDeleteRequestsCustom(
	clusterId string,
	endpoint string,
	authHeader string,
	dataset string,
	expectedRequests []checkRuleRequestExpectation,
	status int,
) {
	for _, expectedRequest := range expectedRequests {
		origin :=
			fmt.Sprintf(
				"dash0-operator_%s_%s_test-namespace_test-rule_%s_%s",
				clusterId,
				dataset,
				strings.ReplaceAll(expectedRequest.group, "/", "|"),
				expectedRequest.alert,
			)
		expectedPath := fmt.Sprintf("%s.*%s", recordingRuleApiBasePath, origin)
		gock.New(endpoint).
			Delete(expectedPath).
			MatchHeader("Authorization", authHeader).
			MatchParam("dataset", dataset).
			Times(1).
			Reply(status)
	}
}

func verifyPrometheusRuleMultiExportSynchronizationResult(
	ctx context.Context,
	k8sClient client.Client,
	expectedResult dash0common.PrometheusRuleSynchronizationResult,
) {
	Eventually(
		func(g Gomega) {
			monRes := LoadMonitoringResourceOrFail(ctx, k8sClient, g)
			results := monRes.Status.PrometheusRuleSynchronizationResults
			g.Expect(results).NotTo(BeNil())
			g.Expect(results).To(HaveLen(1))
			result := results[fmt.Sprintf("%s/%s", TestNamespaceName, "test-rule")]
			g.Expect(result).NotTo(BeNil())

			g.Expect(result.SynchronizationStatus).To(Equal(expectedResult.SynchronizationStatus))
			g.Expect(result.AlertingRulesTotal).To(Equal(expectedResult.AlertingRulesTotal))
			g.Expect(result.RecordingRulesTotal).To(Equal(expectedResult.RecordingRulesTotal))
			g.Expect(result.InvalidRulesTotal).To(Equal(expectedResult.InvalidRulesTotal))
			g.Expect(result.SynchronizationResults).To(HaveLen(len(expectedResult.SynchronizationResults)))

			for i, expectedSyncResult := range expectedResult.SynchronizationResults {
				actualSyncResult := result.SynchronizationResults[i]
				g.Expect(actualSyncResult.Dash0ApiEndpoint).To(Equal(expectedSyncResult.Dash0ApiEndpoint))
				g.Expect(actualSyncResult.Dash0Dataset).To(Equal(expectedSyncResult.Dash0Dataset))
				g.Expect(actualSyncResult.SynchronizedRulesTotal).To(Equal(expectedSyncResult.SynchronizedRulesTotal))
				g.Expect(actualSyncResult.SynchronizationErrorsTotal).To(Equal(expectedSyncResult.SynchronizationErrorsTotal))
				g.Expect(actualSyncResult.SynchronizedRulesAttributes).To(Equal(expectedSyncResult.SynchronizedRulesAttributes))
			}
		},
	).Should(Succeed())
}

func thresholdAnnotationsMissingMessage() string {
	return fmt.Sprintf(
		thresholdAnnotationsMissingMessagePattern,
		thresholdReference,
		thresholdDegradedAnnotation,
		thresholdCriticalAnnotation,
	)
}

func thresholdAnnotationsDegradedNonNumericalMessage(value string) string {
	return fmt.Sprintf(thresholdAnnotationsNonNumericalMessagePattern, thresholdReference, "degraded", value)
}

func thresholdAnnotationsCriticalNonNumericalMessage(value string) string {
	return fmt.Sprintf(thresholdAnnotationsNonNumericalMessagePattern, thresholdReference, "critical", value)
}
