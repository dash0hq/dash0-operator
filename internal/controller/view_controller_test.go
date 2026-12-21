// SPDX-FileCopyrightText: Copyright 2025 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	"github.com/h2non/gock"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

const (
	viewName            = "test-view"
	extraNamespaceViews = "extra-namespace-views"
	viewName2           = "test-view-2"
	viewApiBasePath     = "/api/views/"

	viewId                       = "view-id"
	viewOriginPattern            = "dash0-operator_%s_test-dataset_test-namespace_test-view"
	viewOriginPatternExtra       = "dash0-operator_%s_test-dataset_extra-namespace-views_test-view-2"
	viewOriginPatternAlternative = "dash0-operator_%s_test-dataset-alt_test-namespace_test-view"
)

var (
	defaultExpectedPathView = fmt.Sprintf(
		"%s.*%s",
		viewApiBasePath,
		"dash0-operator_.*_test-dataset_test-namespace_test-view",
	)
	expectedPathViewAlternative = fmt.Sprintf(
		"%s.*%s",
		viewApiBasePath,
		"dash0-operator_.*_test-dataset-alt_test-namespace_test-view",
	)
	defaultExpectedPathView2 = fmt.Sprintf(
		"%s.*%s",
		viewApiBasePath,
		"dash0-operator_.*_test-dataset_extra-namespace-views_test-view-2",
	)
	viewLeaderElectionAware = NewLeaderElectionAwareMock(true)
)

var _ = Describe(
	"The View controller", Ordered, func() {
		var (
			extraMonitoringResourceNames []types.NamespacedName
			testStartedAt                time.Time
			clusterId                    string
		)

		ctx := context.Background()
		logger := logd.FromContext(ctx)

		BeforeAll(
			func() {
				EnsureTestNamespaceExists(ctx, k8sClient)
				EnsureOperatorNamespaceExists(ctx, k8sClient)
				clusterId = string(cluster.ReadPseudoClusterUid(ctx, k8sClient, logger))
			},
		)

		BeforeEach(
			func() {
				testStartedAt = time.Now()
				extraMonitoringResourceNames = make([]types.NamespacedName, 0)
			},
		)

		AfterEach(
			func() {
				DeleteMonitoringResource(ctx, k8sClient)
				for _, name := range extraMonitoringResourceNames {
					DeleteMonitoringResourceByName(ctx, k8sClient, name, true)
				}
				extraMonitoringResourceNames = make([]types.NamespacedName, 0)
			},
		)

		Describe(
			"the view reconciler", func() {
				var viewReconciler *ViewReconciler

				BeforeEach(
					func() {
						viewReconciler = createViewReconciler(clusterId)

						// Set default API configs directly (not via SetDefaultApiConfigs) to avoid
						// triggering maybeDoInitialSynchronizationOfAllResources, which would set
						// initialSyncHasHappend to true and prevent the DescribeTable tests from
						// verifying initial sync behavior.
						viewReconciler.defaultApiConfigs.Set(
							[]ApiConfig{
								{
									Endpoint: ApiEndpointTest,
									Dataset:  DatasetCustomTest,
									Token:    AuthorizationTokenTest,
								},
							},
						)

					},
				)

				AfterEach(
					func() {
						VerifyNoUnmatchedGockRequests()

						DeleteMonitoringResourceIfItExists(ctx, k8sClient)
						deleteViewResourceIfItExists(ctx, k8sClient, TestNamespaceName, viewName)
						deleteViewResourceIfItExists(ctx, k8sClient, extraNamespaceViews, viewName2)
					},
				)

				It(
					"it ignores view resource changes if no Dash0 monitoring resource exists in the namespace", func() {
						expectViewPutRequest(clusterId, defaultExpectedPathView)
						defer gock.Off()

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())

						_, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{Namespace: TestNamespaceName, Name: viewName},
							},
						)
						Expect(err).NotTo(HaveOccurred())

						Expect(gock.IsPending()).To(BeTrue())
						verifyOwnedResourceIsNotSynchronized(
							ctx,
							k8sClient,
							&dash0v1alpha1.Dash0View{ObjectMeta: metav1.ObjectMeta{Namespace: TestNamespaceName, Name: viewName}},
							"There is no Dash0 monitoring resource in namespace",
						)
					},
				)

				It(
					"it ignores view resource changes if the API endpoint is not configured", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewPutRequest(clusterId, defaultExpectedPathView)
						defer gock.Off()

						viewReconciler.RemoveDefaultApiConfigs(ctx, logger)

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())
						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						Expect(gock.IsPending()).To(BeTrue())
						verifyOwnedResourceIsNotSynchronized(
							ctx,
							k8sClient,
							&dash0v1alpha1.Dash0View{ObjectMeta: metav1.ObjectMeta{Namespace: TestNamespaceName, Name: viewName}},
							"No valid Dash0 API config is available",
						)
					},
				)

				It(
					"it ignores view resource changes if the auth token has not been provided yet", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewPutRequest(clusterId, defaultExpectedPathView)
						defer gock.Off()

						// Remove API configs which also removes the auth tokens (since tokens are now part of ApiConfig)
						viewReconciler.RemoveDefaultApiConfigs(ctx, logger)

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())
						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						Expect(gock.IsPending()).To(BeTrue())
						verifyOwnedResourceIsNotSynchronized(
							ctx,
							k8sClient,
							&dash0v1alpha1.Dash0View{ObjectMeta: metav1.ObjectMeta{Namespace: TestNamespaceName, Name: viewName}},
							"No valid Dash0 API config is available",
						)
					},
				)

				It(
					"keeps the status of the current generation when the API config is not available", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewPutRequest(clusterId, defaultExpectedPathView)
						defer gock.Off()

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())
						request := reconcile.Request{
							NamespacedName: types.NamespacedName{Namespace: TestNamespaceName, Name: viewName},
						}
						_, err := viewReconciler.Reconcile(ctx, request)
						Expect(err).NotTo(HaveOccurred())
						Expect(gock.IsDone()).To(BeTrue())
						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							viewId,
							fmt.Sprintf(viewOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						synchronizedView := &dash0v1alpha1.Dash0View{}
						Expect(k8sClient.Get(ctx, request.NamespacedName, synchronizedView)).To(Succeed())
						Expect(synchronizedView.Status.ObservedGeneration).To(Equal(synchronizedView.Generation))

						viewReconciler.RemoveDefaultApiConfigs(ctx, logger)
						_, err = viewReconciler.Reconcile(ctx, request)
						Expect(err).NotTo(HaveOccurred())

						viewAfterSkippedSynchronization := &dash0v1alpha1.Dash0View{}
						Expect(k8sClient.Get(ctx, request.NamespacedName, viewAfterSkippedSynchronization)).To(Succeed())
						Expect(viewAfterSkippedSynchronization.Status.SynchronizationStatus).To(
							Equal(dash0common.Dash0ApiResourceSynchronizationStatusSuccessful))
						Expect(viewAfterSkippedSynchronization.Status.SynchronizedAt).To(
							Equal(synchronizedView.Status.SynchronizedAt))
						Expect(viewAfterSkippedSynchronization.Status.SynchronizationSkippedReason).To(BeEmpty())

						viewAfterSkippedSynchronization.Spec.Display.Name = "Changed Test View"
						Expect(k8sClient.Update(ctx, viewAfterSkippedSynchronization)).To(Succeed())
						_, err = viewReconciler.Reconcile(ctx, request)
						Expect(err).NotTo(HaveOccurred())
						verifyOwnedResourceIsNotSynchronized(
							ctx,
							k8sClient,
							&dash0v1alpha1.Dash0View{ObjectMeta: metav1.ObjectMeta{Namespace: TestNamespaceName, Name: viewName}},
							"No valid Dash0 API config is available",
						)
					},
				)

				It(
					"creates a view", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewPutRequest(clusterId, defaultExpectedPathView)
						defer gock.Off()

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())

						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							viewId,
							fmt.Sprintf(viewOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"synchronizes a view with the deprecated field spec.display.folder and queues a warning event",
					func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewPutRequest(clusterId, defaultExpectedPathView)
						defer gock.Off()

						viewResource := createViewResource(TestNamespaceName, viewName)
						viewResource.Spec.Display.Folder = []string{"Shop", "Checkout"}
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())

						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))
						Expect(gock.IsDone()).To(BeTrue())

						VerifyEvent(
							ctx,
							clientset,
							TestNamespaceName,
							viewName,
							corev1.EventTypeWarning,
							util.ReasonDeprecatedFieldUsed,
							util.ActionSynchronization,
							"The field spec.display.folder is deprecated and ignored by Dash0. Use the annotation "+
								"dash0.com/folder-path: \"/Shop/Checkout\" instead.",
						)
					},
				)

				It(
					"creates a view with namespaced config from the monitoring resource", func() {
						monitoringResource := DefaultMonitoringResourceWithCustomApiConfigAndToken(
							MonitoringResourceQualifiedName,
							ApiEndpointTestAlternative,
							DatasetCustomTestAlternative,
							AuthorizationTokenTestAlternative,
						)
						EnsureMonitoringResourceWithSpecExistsAndIsAvailable(ctx, k8sClient, monitoringResource.Spec)

						expectViewPutRequestCustom(
							clusterId,
							expectedPathViewAlternative,
							ApiEndpointTestAlternative,
							DatasetCustomTestAlternative,
							AuthorizationTokenTestAlternative,
							viewOriginPatternAlternative,
						)
						defer gock.Off()

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())

						viewReconciler.SetNamespacedApiConfigs(
							ctx, TestNamespaceName, []ApiConfig{
								{
									Endpoint: ApiEndpointTestAlternative,
									Dataset:  DatasetCustomTestAlternative,
									Token:    AuthorizationTokenTestAlternative,
								},
							}, logger,
						)

						// note: we don't trigger reconcile here because setting the API config and token already triggers a reconciliation

						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							viewId,
							fmt.Sprintf(viewOriginPatternAlternative, clusterId),
							ApiEndpointStandardizedTestAlternative,
							DatasetCustomTestAlternative,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"creates a view with two API configs (multi-export)", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewPutRequest(clusterId, defaultExpectedPathView)
						expectViewPutRequestCustom(
							clusterId,
							expectedPathViewAlternative,
							ApiEndpointTestAlternative,
							DatasetCustomTestAlternative,
							AuthorizationTokenTestAlternative,
							viewOriginPatternAlternative,
						)
						defer gock.Off()

						viewReconciler.defaultApiConfigs.Set(
							[]ApiConfig{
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
							},
						)

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())

						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifyViewMultiExportSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							[]expectedViewSyncResult{
								{
									id:          viewId,
									origin:      fmt.Sprintf(viewOriginPattern, clusterId),
									apiEndpoint: ApiEndpointStandardizedTest,
									dataset:     DatasetCustomTest,
									syncError:   "",
								},
								{
									id:          viewId,
									origin:      fmt.Sprintf(viewOriginPatternAlternative, clusterId),
									apiEndpoint: ApiEndpointStandardizedTestAlternative,
									dataset:     DatasetCustomTestAlternative,
									syncError:   "",
								},
							},
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"creates a view with two API configs where one fails (partially-successful)", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						// First API config succeeds
						expectViewPutRequest(clusterId, defaultExpectedPathView)

						// Second API config fails
						gock.New(ApiEndpointTestAlternative).
							Put(expectedPathViewAlternative).
							MatchParam("dataset", DatasetCustomTestAlternative).
							Times(3). // 3 retries
							Reply(503).
							JSON(map[string]string{})
						defer gock.Off()

						viewReconciler.defaultApiConfigs.Set(
							[]ApiConfig{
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
							},
						)

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())

						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						Eventually(
							func(g Gomega) {
								view := &dash0v1alpha1.Dash0View{}
								err := k8sClient.Get(
									ctx, types.NamespacedName{
										Namespace: TestNamespaceName,
										Name:      viewName,
									}, view,
								)
								g.Expect(err).NotTo(HaveOccurred())
								g.Expect(view.Status.SynchronizationStatus).To(Equal(
									dash0common.Dash0ApiResourceSynchronizationStatusPartiallySuccessful,
								))
								g.Expect(view.Status.SynchronizationResults).To(HaveLen(2))
							},
						).Should(Succeed())
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"deletes a view with two API configs (multi-export)", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewDeleteRequest(defaultExpectedPathView)
						expectViewDeleteRequestCustom(
							expectedPathViewAlternative,
							ApiEndpointTestAlternative,
							AuthorizationTokenTestAlternative,
							DatasetCustomTestAlternative,
							http.StatusOK,
						)
						defer gock.Off()

						viewReconciler.defaultApiConfigs.Set(
							[]ApiConfig{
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
							},
						)

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())
						Expect(k8sClient.Delete(ctx, viewResource)).To(Succeed())

						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"updates a view", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewPutRequest(clusterId, defaultExpectedPathView)
						defer gock.Off()

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())

						// Modify the resource
						viewResource.Spec.Display.Name = "Updated View"
						Expect(k8sClient.Update(ctx, viewResource)).To(Succeed())

						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							viewId,
							fmt.Sprintf(viewOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"writes the observed generation and keeps the previous synchronization results when the "+
						"synchronization of a new generation is skipped", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewPutRequest(clusterId, defaultExpectedPathView)
						defer gock.Off()

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())
						request := reconcile.Request{
							NamespacedName: types.NamespacedName{Namespace: TestNamespaceName, Name: viewName},
						}
						_, err := viewReconciler.Reconcile(ctx, request)
						Expect(err).NotTo(HaveOccurred())
						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							viewId,
							fmt.Sprintf(viewOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())

						viewReconciler.RemoveDefaultApiConfigs(ctx, logger)
						Expect(k8sClient.Get(ctx, request.NamespacedName, viewResource)).To(Succeed())
						viewResource.Spec.Display.Name = "Updated View"
						Expect(k8sClient.Update(ctx, viewResource)).To(Succeed())
						Expect(viewResource.Generation).To(Equal(int64(2)))

						_, err = viewReconciler.Reconcile(ctx, request)
						Expect(err).NotTo(HaveOccurred())

						verifyOwnedResourceIsNotSynchronized(
							ctx,
							k8sClient,
							&dash0v1alpha1.Dash0View{
								ObjectMeta: metav1.ObjectMeta{Namespace: TestNamespaceName, Name: viewName},
							},
							"No valid Dash0 API config is available",
						)
						updatedView := &dash0v1alpha1.Dash0View{}
						Expect(k8sClient.Get(ctx, request.NamespacedName, updatedView)).To(Succeed())
						Expect(updatedView.Status.ObservedGeneration).To(Equal(int64(2)))
						Expect(updatedView.Status.SynchronizationResults).To(HaveLen(1))
						Expect(updatedView.Status.SynchronizationResults[0].Dash0Id).To(Equal(viewId))
						Expect(updatedView.Status.SynchronizationResults[0].SynchronizationStatus).To(
							Equal(dash0common.Dash0ApiResourceSynchronizationStatusSuccessful))
					},
				)

				It(
					"deletes a view", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewDeleteRequest(defaultExpectedPathView)
						defer gock.Off()

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())
						Expect(k8sClient.Delete(ctx, viewResource)).To(Succeed())

						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						// We do not call verifyViewSynchronizationStatus in this test case since the entire view resource is
						// deleted, hence there is nothing to write the status to.
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"deletes a view if labelled with dash0.com/enable=false", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewDeleteRequestWithHttpStatus(defaultExpectedPathView, http.StatusNotFound)
						defer gock.Off()

						viewResource := createViewResourceWithEnableLabel(TestNamespaceName, viewName, "false")
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())

						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							"", // when deleting an object, we do not get an HTTP response body with an ID
							fmt.Sprintf(viewOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"creates a view if dash0.com/enable is set but not to \"false\"", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectViewPutRequest(clusterId, defaultExpectedPathView)
						defer gock.Off()

						viewResource := createViewResourceWithEnableLabel(TestNamespaceName, viewName, "whatever")
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())

						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							viewId,
							fmt.Sprintf(viewOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"reports http errors when synchronizing a view", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						gock.New(ApiEndpointTest).
							Put(defaultExpectedPathView).
							MatchParam("dataset", DatasetCustomTest).
							Times(3).
							Reply(503).
							JSON(map[string]string{})
						defer gock.Off()

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())

						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusFailed,
							testStartedAt,
							"",
							"",
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"unexpected status code 503 when trying to synchronize the view \"test-view\": "+
								"PUT https://api.dash0.com/api/views/"+
								"dash0-operator_"+clusterId+
								"_test-dataset_test-namespace_test-view?dataset=test-dataset, response body is {}",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"reports a failed view in the self-monitoring metrics until it is synchronized successfully", func() {
						reader := initApiSyncMetricsForTest(logger)
						defer resetApiSyncMetricsForTest()
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						gock.New(ApiEndpointTest).
							Put(defaultExpectedPathView).
							MatchParam("dataset", DatasetCustomTest).
							Times(3).
							Reply(503).
							JSON(map[string]string{})
						defer gock.Off()

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())
						request := reconcile.Request{
							NamespacedName: types.NamespacedName{Namespace: TestNamespaceName, Name: viewName},
						}

						_, err := viewReconciler.Reconcile(ctx, request)
						Expect(err).NotTo(HaveOccurred())

						unsynchronized := collectApiSyncUnsynchronizedResources(ctx, reader)
						Expect(unsynchronized).To(HaveLen(1))
						attributes := unsynchronized[0].Attributes
						Expect(apiSyncAttributeValue(attributes, apiSyncAttributeResourceKind)).To(
							Equal(attribute.StringValue("Dash0View")))
						Expect(apiSyncAttributeValue(attributes, apiSyncAttributeResourceNamespace)).To(
							Equal(attribute.StringValue(TestNamespaceName)))
						Expect(apiSyncAttributeValue(attributes, apiSyncAttributeResourceName)).To(
							Equal(attribute.StringValue(viewName)))
						Expect(apiSyncAttributeValue(attributes, apiSyncAttributeStatus)).To(Equal(attribute.StringValue("failed")))
						Expect(apiSyncAttributeValue(attributes, apiSyncAttributeHttpStatusCode)).To(Equal(attribute.IntValue(503)))
						Expect(gock.IsDone()).To(BeTrue())

						expectViewPutRequest(clusterId, defaultExpectedPathView)
						_, err = viewReconciler.Reconcile(ctx, request)
						Expect(err).NotTo(HaveOccurred())

						Expect(collectApiSyncUnsynchronizedResources(ctx, reader)).To(BeEmpty())
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"reports a view in the self-monitoring metrics while the API config of its namespace is unavailable",
					func() {
						reader := initApiSyncMetricsForTest(logger)
						defer resetApiSyncMetricsForTest()
						monitoringResource := DefaultMonitoringResourceWithCustomApiConfigAndToken(
							MonitoringResourceQualifiedName,
							ApiEndpointTestAlternative,
							DatasetCustomTestAlternative,
							AuthorizationTokenTestAlternative,
						)
						EnsureMonitoringResourceWithSpecExistsAndIsAvailable(ctx, k8sClient, monitoringResource.Spec)

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())
						_, err := viewReconciler.Reconcile(ctx, reconcile.Request{
							NamespacedName: types.NamespacedName{Namespace: TestNamespaceName, Name: viewName},
						})
						Expect(err).NotTo(HaveOccurred())

						Expect(collectApiSyncUnsynchronizedResources(ctx, reader)).To(ConsistOf(
							metricdata.DataPoint[int64]{
								Attributes: attribute.NewSet(
									attribute.String(apiSyncAttributeResourceKind, "Dash0View"),
									attribute.String(apiSyncAttributeResourceNamespace, TestNamespaceName),
									attribute.String(apiSyncAttributeResourceName, viewName),
									attribute.String(apiSyncAttributeStatus, "failed"),
									attribute.String(apiSyncAttributeErrorType, "api_config_unavailable"),
								),
								Value: 1,
							},
						))

						expectViewPutRequestCustom(
							clusterId,
							expectedPathViewAlternative,
							ApiEndpointTestAlternative,
							DatasetCustomTestAlternative,
							AuthorizationTokenTestAlternative,
							viewOriginPatternAlternative,
						)
						defer gock.Off()

						viewReconciler.SetNamespacedApiConfigs(
							ctx, TestNamespaceName, []ApiConfig{
								{
									Endpoint: ApiEndpointTestAlternative,
									Dataset:  DatasetCustomTestAlternative,
									Token:    AuthorizationTokenTestAlternative,
								},
							}, logger,
						)

						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							viewId,
							fmt.Sprintf(viewOriginPatternAlternative, clusterId),
							ApiEndpointStandardizedTestAlternative,
							DatasetCustomTestAlternative,
							"",
						)
						Expect(collectApiSyncUnsynchronizedResources(ctx, reader)).To(BeEmpty())
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"does not report a view in the self-monitoring metrics when the Dash0 export of its namespace has no "+
						"API endpoint", func() {
						reader := initApiSyncMetricsForTest(logger)
						defer resetApiSyncMetricsForTest()
						monitoringResource := DefaultMonitoringResourceWithCustomApiConfigAndToken(
							MonitoringResourceQualifiedName,
							"",
							DatasetCustomTestAlternative,
							AuthorizationTokenTestAlternative,
						)
						EnsureMonitoringResourceWithSpecExistsAndIsAvailable(ctx, k8sClient, monitoringResource.Spec)
						setApiSyncTestFailure(
							apiSyncResourceKey{kind: "Dash0View", namespace: TestNamespaceName, name: viewName},
						)

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())
						_, err := viewReconciler.Reconcile(ctx, reconcile.Request{
							NamespacedName: types.NamespacedName{Namespace: TestNamespaceName, Name: viewName},
						})
						Expect(err).NotTo(HaveOccurred())

						Expect(collectApiSyncUnsynchronizedResources(ctx, reader)).To(BeEmpty())
					},
				)

				It(
					"retries synchronization when synchronizing a view", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						gock.New(ApiEndpointTest).
							Put(defaultExpectedPathView).
							MatchParam("dataset", DatasetCustomTest).
							Times(2).
							Reply(503).
							JSON(map[string]any{})
						expectViewPutRequest(clusterId, defaultExpectedPathView)
						defer gock.Off()

						viewResource := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource)).To(Succeed())

						result, err := viewReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      viewName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							viewId,
							fmt.Sprintf(viewOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				type maybeDoInitialSynchronizationOfAllResourcesTest struct {
					disableSync func()
					enabledSync func()
				}

				DescribeTable(
					"synchronizes all existing view resources when the auth token or api endpoint become available",
					func(testConfig maybeDoInitialSynchronizationOfAllResourcesTest) {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						// Disable synchronization by removing the auth token or api endpoint.
						testConfig.disableSync()

						EnsureNamespaceExists(ctx, k8sClient, extraNamespaceViews)
						secondMonitoringResource := EnsureMonitoringResourceWithSpecExistsInNamespaceAndIsAvailable(
							ctx,
							k8sClient,
							MonitoringResourceDefaultSpecWithoutExport,
							types.NamespacedName{Namespace: extraNamespaceViews, Name: MonitoringResourceName},
						)
						extraMonitoringResourceNames = append(
							extraMonitoringResourceNames, types.NamespacedName{
								Namespace: secondMonitoringResource.Namespace,
								Name:      secondMonitoringResource.Name,
							},
						)

						expectViewPutRequest(clusterId, defaultExpectedPathView)
						expectViewPutRequest(clusterId, defaultExpectedPathView2)
						defer gock.Off()

						viewResource1 := createViewResource(TestNamespaceName, viewName)
						Expect(k8sClient.Create(ctx, viewResource1)).To(Succeed())
						viewResource2 := createViewResource(extraNamespaceViews, viewName2)
						Expect(k8sClient.Create(ctx, viewResource2)).To(Succeed())

						// verify that the views have not been synchronized yet
						Expect(gock.IsPending()).To(BeTrue())
						verifyViewHasNoSynchronizationStatus(ctx, k8sClient, TestNamespaceName, viewName)
						verifyViewHasNoSynchronizationStatus(ctx, k8sClient, extraNamespaceViews, viewName2)

						// Now provide the auth token or API endpoint, which was unset before. This should trigger initial
						// synchronization of all resources.
						testConfig.enabledSync()

						// Verify both view resources have been synchronized
						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							TestNamespaceName,
							viewName,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							viewId,
							fmt.Sprintf(viewOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						verifyViewSynchronizationStatus(
							ctx,
							k8sClient,
							extraNamespaceViews,
							viewName2,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							viewId,
							fmt.Sprintf(viewOriginPatternExtra, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
					Entry(
						"when the auth token becomes available", maybeDoInitialSynchronizationOfAllResourcesTest{
							disableSync: func() {
								viewReconciler.RemoveDefaultApiConfigs(ctx, logger)
							},
							enabledSync: func() {
								viewReconciler.SetDefaultApiConfigs(
									ctx, []ApiConfig{
										{
											Endpoint: ApiEndpointTest,
											Dataset:  DatasetCustomTest,
											Token:    AuthorizationTokenTest,
										},
									}, logger,
								)
							},
						},
					),
					Entry(
						"when the api endpoint becomes available", maybeDoInitialSynchronizationOfAllResourcesTest{
							disableSync: func() {
								viewReconciler.RemoveDefaultApiConfigs(ctx, logger)
							},
							enabledSync: func() {
								viewReconciler.SetDefaultApiConfigs(
									ctx,
									[]ApiConfig{
										{
											Endpoint: ApiEndpointTest,
											Dataset:  DatasetCustomTest,
											Token:    AuthorizationTokenTest,
										},
									},
									logger,
								)
							},
						},
					),
					Entry(
						"when the operator manager becomes leader", maybeDoInitialSynchronizationOfAllResourcesTest{
							disableSync: func() {
								viewLeaderElectionAware.SetLeader(false)
							},
							enabledSync: func() {
								viewLeaderElectionAware.SetLeader(true)
								viewReconciler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
							},
						},
					),
					Entry(
						"only sync once even if the the auth token is set multiple times",
						maybeDoInitialSynchronizationOfAllResourcesTest{
							disableSync: func() {
								viewReconciler.RemoveDefaultApiConfigs(ctx, logger)
							},
							enabledSync: func() {
								// gock only expects two PUT requests, so if we would synchronize twice, the test would fail
								viewReconciler.SetDefaultApiConfigs(
									ctx, []ApiConfig{
										{
											Endpoint: ApiEndpointTest,
											Dataset:  DatasetCustomTest,
											Token:    AuthorizationTokenTest,
										},
									}, logger,
								)
								viewReconciler.SetDefaultApiConfigs(
									ctx, []ApiConfig{
										{
											Endpoint: ApiEndpointTest,
											Dataset:  DatasetCustomTest,
											Token:    AuthorizationTokenTest,
										},
									}, logger,
								)
							},
						},
					),
				)
			},
		)

		Describe(
			"the CRD schema", func() {
				const schemaTestViewName = "view-schema-test"

				AfterEach(
					func() {
						deleteViewResourceIfItExists(ctx, k8sClient, TestNamespaceName, schemaTestViewName)
					},
				)

				prefixStackFilter := func(frames ...dash0v1alpha1.Dash0ViewProfileStackPrefixFrame) dash0v1alpha1.Dash0ViewProfileStackFilter {
					return dash0v1alpha1.Dash0ViewProfileStackFilter{Kind: "prefix", Prefix: frames}
				}

				DescribeTable(
					"validates the view spec",
					func(modifySpec func(spec *dash0v1alpha1.Dash0ViewSpec), expectedError string) {
						resource := createViewResource(TestNamespaceName, schemaTestViewName)
						modifySpec(&resource.Spec)
						err := k8sClient.Create(ctx, resource)
						if expectedError == "" {
							Expect(err).ToNot(HaveOccurred())
						} else {
							Expect(err).To(MatchError(ContainSubstring(expectedError)))
						}
					},
					Entry(
						"accepts a profiles view",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.Type = "profiles"
							spec.ProfileType = &dash0v1alpha1.Dash0ViewProfileType{
								SampleType: "cpu",
								SampleUnit: "nanoseconds",
								PeriodType: "cpu",
								PeriodUnit: "nanoseconds",
								Delta:      true,
							}
							spec.FrameFilters = []dash0v1alpha1.Dash0ViewProfileFrameFilter{
								{Field: "lineNumber", Operator: "gte", Value: "10"},
								{Field: "sourceFile", Operator: "starts_with", Value: "vendor/"},
								{Field: "address", Operator: "is_not", Value: "0x4a2f"},
							}
							spec.StackFilters = []dash0v1alpha1.Dash0ViewProfileStackFilter{
								{Kind: "field", Field: "functionName", Operator: "does_not_contain", Value: ptr.To("")},
								prefixStackFilter(
									dash0v1alpha1.Dash0ViewProfileStackPrefixFrame{
										FunctionName: &dash0v1alpha1.Dash0ViewProfileFrameStringMatch{Value: ptr.To("main")},
										LineNumber:   &dash0v1alpha1.Dash0ViewProfileFrameIntegerMatch{Value: ptr.To(int64(0))},
										FrameType: &dash0v1alpha1.Dash0ViewProfileFrameTypeMatch{
											IsNull: ptr.To(true),
										},
									},
									dash0v1alpha1.Dash0ViewProfileStackPrefixFrame{},
								),
								{
									Kind:     "prefix",
									Operator: "is_not",
									Prefix:   []dash0v1alpha1.Dash0ViewProfileStackPrefixFrame{{}},
								},
							}
							spec.SumBy = []string{"service.name"}
							spec.InvertCallStack = ptr.To(true)
						},
						"",
					),
					Entry(
						"accepts a services view",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.Type = "services"
							spec.ServiceMapProperties = &dash0v1alpha1.Dash0ViewServiceMapProperties{
								Layout:               "force",
								SelectedMetric:       "requests",
								ExternalServices:     "hide",
								ShowIndirectServices: ptr.To(false),
							}
						},
						"",
					),
					Entry(
						"rejects a numeric operator for a text field in a frame filter",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.FrameFilters = []dash0v1alpha1.Dash0ViewProfileFrameFilter{
								{Field: "functionName", Operator: "gt", Value: "main"},
							}
						},
						"the operators gt, gte, lt and lte only apply to the fields lineNumber and columnNumber",
					),
					Entry(
						"rejects a substring operator for the address in a frame filter",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.FrameFilters = []dash0v1alpha1.Dash0ViewProfileFrameFilter{
								{Field: "address", Operator: "contains", Value: "0x4a"},
							}
						},
						"do not apply to the fields lineNumber, columnNumber and address",
					),
					Entry(
						"rejects a numeric operator for a text field in a stack filter",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.StackFilters = []dash0v1alpha1.Dash0ViewProfileStackFilter{
								{Kind: "field", Field: "sourceFile", Operator: "lt", Value: ptr.To("main.go")},
							}
						},
						"the operators gt, gte, lt and lte only apply to the fields lineNumber and columnNumber",
					),
					Entry(
						"rejects a substring operator for a numeric field in a stack filter",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.StackFilters = []dash0v1alpha1.Dash0ViewProfileStackFilter{
								{Kind: "field", Field: "lineNumber", Operator: "starts_with", Value: ptr.To("1")},
							}
						},
						"do not apply to the fields lineNumber, columnNumber and address",
					),
					Entry(
						"rejects a stack filter of kind field without a value",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.StackFilters = []dash0v1alpha1.Dash0ViewProfileStackFilter{
								{Kind: "field", Field: "functionName", Operator: "is"},
							}
						},
						"stack filters of kind field require field, operator and value, and do not support prefix",
					),
					Entry(
						"rejects a stack filter of kind field with a prefix",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.StackFilters = []dash0v1alpha1.Dash0ViewProfileStackFilter{
								{
									Kind:     "field",
									Field:    "functionName",
									Operator: "is",
									Value:    ptr.To("main"),
									Prefix:   []dash0v1alpha1.Dash0ViewProfileStackPrefixFrame{{}},
								},
							}
						},
						"stack filters of kind field require field, operator and value, and do not support prefix",
					),
					Entry(
						"rejects a stack filter of kind prefix without a prefix",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.StackFilters = []dash0v1alpha1.Dash0ViewProfileStackFilter{{Kind: "prefix"}}
						},
						"stack filters of kind prefix require prefix, and do not support field and value",
					),
					Entry(
						"rejects a stack filter of kind prefix with a field and a value",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							filter := prefixStackFilter(dash0v1alpha1.Dash0ViewProfileStackPrefixFrame{})
							filter.Field = "functionName"
							filter.Value = ptr.To("main")
							spec.StackFilters = []dash0v1alpha1.Dash0ViewProfileStackFilter{filter}
						},
						"stack filters of kind prefix require prefix, and do not support field and value",
					),
					Entry(
						"rejects an operator other than is and is_not for a stack filter of kind prefix",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							filter := prefixStackFilter(dash0v1alpha1.Dash0ViewProfileStackPrefixFrame{})
							filter.Operator = "contains"
							spec.StackFilters = []dash0v1alpha1.Dash0ViewProfileStackFilter{filter}
						},
						"stack filters of kind prefix only support the operators is and is_not",
					),
					Entry(
						"rejects a string match with a value and isNull",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.StackFilters = []dash0v1alpha1.Dash0ViewProfileStackFilter{
								prefixStackFilter(dash0v1alpha1.Dash0ViewProfileStackPrefixFrame{
									SourceFile: &dash0v1alpha1.Dash0ViewProfileFrameStringMatch{
										Value:  ptr.To("main.go"),
										IsNull: ptr.To(false),
									},
								}),
							}
						},
						"set exactly one of value and isNull",
					),
					Entry(
						"rejects an integer match without a value and isNull",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.StackFilters = []dash0v1alpha1.Dash0ViewProfileStackFilter{
								prefixStackFilter(dash0v1alpha1.Dash0ViewProfileStackPrefixFrame{
									ColumnNumber: &dash0v1alpha1.Dash0ViewProfileFrameIntegerMatch{},
								}),
							}
						},
						"set exactly one of value and isNull",
					),
					Entry(
						"rejects a frame type match without a value and isNull",
						func(spec *dash0v1alpha1.Dash0ViewSpec) {
							spec.StackFilters = []dash0v1alpha1.Dash0ViewProfileStackFilter{
								prefixStackFilter(dash0v1alpha1.Dash0ViewProfileStackPrefixFrame{
									FrameType: &dash0v1alpha1.Dash0ViewProfileFrameTypeMatch{},
								}),
							}
						},
						"set exactly one of value and isNull",
					),
				)
			},
		)

		Describe(
			"mapping view resources to http requests", func() {

				type viewToRequestTestConfig struct {
					view                string
					expectedAnnotations map[string]string
				}

				var viewReconciler *ViewReconciler

				BeforeEach(
					func() {
						viewReconciler = &ViewReconciler{}
					},
				)

				DescribeTable(
					"maps views", func(testConfig viewToRequestTestConfig) {
						view := map[string]any{}
						Expect(yaml.Unmarshal([]byte(testConfig.view), &view)).To(Succeed())
						apiConfig := ApiConfig{
							Endpoint: ApiEndpointTest,
							Dataset:  DatasetCustomTest,
							Token:    AuthorizationTokenTest,
						}
						preconditionValidationResult := &preconditionValidationResult{
							k8sName:      "dash0-view",
							k8sNamespace: TestNamespaceName,
							resource:     view,
							validatedApiConfigs: []ValidatedApiConfigAndToken{
								*NewValidatedApiConfigAndToken(apiConfig.Endpoint, apiConfig.Dataset, apiConfig.Token),
							},
						}
						resourceToRequestsResult :=
							viewReconciler.MapResourceToApiCalls(preconditionValidationResult, apiConfig, upsertAction, logger)
						Expect(resourceToRequestsResult.TotalProcessed()).To(Equal(1))
						Expect(resourceToRequestsResult.OriginsInResource).To(BeNil())
						Expect(resourceToRequestsResult.ValidationIssues).To(BeNil())
						Expect(resourceToRequestsResult.SynchronizationErrors).To(BeNil())

						Expect(resourceToRequestsResult.ApiRequests).To(HaveLen(1))
						apiRequest := resourceToRequestsResult.ApiRequests[0]
						Expect(apiRequest.ItemName).To(Equal("dash0-view"))
						Expect(apiRequest.ApiClientCall).ToNot(BeNil())
						Expect(apiRequest.ApiClientCall.Method).To(Equal(http.MethodPut))
						viewDefinition, err := mapToViewDefinition(view)
						Expect(err).ToNot(HaveOccurred())
						body, err := json.Marshal(viewDefinition)
						Expect(err).ToNot(HaveOccurred())
						resultingViewInRequest := map[string]any{}
						Expect(json.Unmarshal(body, &resultingViewInRequest)).To(Succeed())
						Expect(resultingViewInRequest["spec"]).ToNot(BeNil())

						Expect(resultingViewInRequest["metadata"]).ToNot(BeNil())
						Expect(ReadFromMap(resultingViewInRequest, []string{"metadata", "name"})).To(Equal("dash0-view"))

						if testConfig.expectedAnnotations != nil {
							annotationsRaw := ReadFromMap(resultingViewInRequest, []string{"metadata", "annotations"})
							Expect(annotationsRaw).ToNot(BeNil())
							annotations := annotationsRaw.(map[string]any)
							Expect(annotations).To(HaveLen(len(testConfig.expectedAnnotations)))
							for expectedKey, expectedValue := range testConfig.expectedAnnotations {
								value, ok := annotations[expectedKey]
								Expect(ok).To(BeTrue())
								Expect(value).To(Equal(expectedValue))
							}
						} else {
							Expect(ReadFromMap(resultingViewInRequest, []string{"metadata", "annotations"})).To(BeNil())
						}
					},
					Entry(
						"should map view", viewToRequestTestConfig{
							view: `
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0View
metadata:
  name: dash0-view
spec:
  display:
    name: Dash0 View Example
    description: This is an example view.
  filter:
    - key: http.status_code
      operator: gte
      value:
        stringValue: "200"
`,
						},
					),
					Entry(
						"should send annotations", viewToRequestTestConfig{
							view: `
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0View
metadata:
  name: dash0-view
  annotations:
    dash0.com/folder-path: /shop/checkout
    dash0.com/sharing: team:team_01abc
    dash0com/not-part-of-the-api: dropped
spec:
  display:
    name: Dash0 View Example
    description: This is an example view.
  filter:
    - key: http.status_code
      operator: gte
      value:
        stringValue: "200"
`,
							expectedAnnotations: map[string]string{
								"dash0.com/folder-path": "/shop/checkout",
								"dash0.com/sharing":     "team:team_01abc",
							},
						},
					),
				)

				It(
					"reports a non-retryable synchronization error for a view that cannot be converted", func() {
						view := map[string]any{}
						Expect(yaml.Unmarshal([]byte(`
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0View
metadata:
  name: dash0-view
  annotations:
    dash0.com/deleted-at: "2026-10-19"
spec:
  display:
    name: Dash0 View Example
`), &view)).To(Succeed())
						apiConfig := ApiConfig{
							Endpoint: ApiEndpointTest,
							Dataset:  DatasetCustomTest,
							Token:    AuthorizationTokenTest,
						}
						resourceToRequestsResult :=
							viewReconciler.MapResourceToApiCalls(
								&preconditionValidationResult{
									k8sName:      "dash0-view",
									k8sNamespace: TestNamespaceName,
									resource:     view,
								},
								apiConfig,
								upsertAction,
								logger,
							)
						Expect(resourceToRequestsResult.ApiRequests).To(BeEmpty())
						synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(resourceToRequestsResult)
						Expect(synchronizationError).To(ContainSubstring("unable to convert the view"))
						Expect(httpStatusCode).To(Equal(http.StatusBadRequest))
						Expect(isRetryableSynchronizationError(synchronizationError, httpStatusCode)).To(BeFalse())
					},
				)
			},
		)
	},
)

func createViewReconciler(clusterId string) *ViewReconciler {
	viewReconciler := NewViewReconciler(
		k8sClient,
		k8sClient,
		types.UID(clusterId),
		viewLeaderElectionAware,
		recorder,
		testApiClientPool(),
	)
	return viewReconciler
}

func expectViewPutRequestCustom(
	clusterId string,
	expectedPath string,
	endpoint string,
	dataset string,
	token string,
	originPattern string,
) {
	gock.New(endpoint).
		Put(expectedPath).
		MatchHeader("Authorization", token).
		MatchParam("dataset", dataset).
		Times(1).
		Reply(200).
		JSON(viewPutResponse(clusterId, originPattern, dataset))
}

func expectViewPutRequest(clusterId string, expectedPath string) {
	expectViewPutRequestCustom(
		clusterId,
		expectedPath,
		ApiEndpointTest,
		DatasetCustomTest,
		AuthorizationHeaderTest,
		viewOriginPattern,
	)
}

func viewPutResponse(clusterId string, originPattern string, dataset string) map[string]any {
	return map[string]any{
		"metadata": map[string]any{
			"labels": map[string]any{
				"dash0.com/id":      viewId,
				"dash0.com/origin":  fmt.Sprintf(originPattern, clusterId),
				"dash0.com/dataset": dataset,
			},
		},
	}
}

func expectViewDeleteRequest(expectedPath string) {
	expectViewDeleteRequestWithHttpStatus(expectedPath, http.StatusOK)
}

func expectViewDeleteRequestWithHttpStatus(expectedPath string, status int) {
	gock.New(ApiEndpointTest).
		Delete(expectedPath).
		MatchHeader("Authorization", AuthorizationHeaderTest).
		MatchParam("dataset", DatasetCustomTest).
		Times(1).
		Reply(status)
}

func createViewResource(namespace string, name string) *dash0v1alpha1.Dash0View {
	return createViewResourceWithEnableLabel(namespace, name, "")
}

func createViewResourceWithEnableLabel(
	namespace string,
	name string,
	dash0EnableLabelValue string,
) *dash0v1alpha1.Dash0View {
	objectMeta := metav1.ObjectMeta{
		Name:      name,
		Namespace: namespace,
	}
	if dash0EnableLabelValue != "" {
		objectMeta.Labels = map[string]string{
			"dash0.com/enable": dash0EnableLabelValue,
		}
	}
	return &dash0v1alpha1.Dash0View{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "operator.dash0.com/v1alpha1",
			Kind:       "Dash0View",
		},
		ObjectMeta: objectMeta,
		Spec: dash0v1alpha1.Dash0ViewSpec{
			Type: "resources",
			Display: dash0v1alpha1.Dash0ViewDisplay{
				Name: "Test View",
			},
			Filter: []dash0v1alpha1.Dash0ViewFilter{
				{
					Key:      "service.name",
					Operator: "is",
					Value:    "test-service",
				},
			},
			Table: &dash0v1alpha1.Dash0ViewTable{
				Columns: []dash0v1alpha1.Dash0ViewTableColumn{
					{
						Key: "service.name",
					},
				},
				Sort: []dash0v1alpha1.Dash0ViewTableSort{
					{
						Key:       "service.name",
						Direction: "ascending",
					},
				},
			},
			Visualizations: []dash0v1alpha1.Dash0ViewVisualization{
				{
					Renderers: []dash0v1alpha1.Dash0ViewRenderer{"resources/services/red"},
				},
			},
		},
	}
}

func deleteViewResourceIfItExists(ctx context.Context, k8sClient client.Client, namespace string, name string) {
	view := &dash0v1alpha1.Dash0View{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
	}
	err := k8sClient.Delete(
		ctx, view, &client.DeleteOptions{
			GracePeriodSeconds: new(int64),
		},
	)
	if err != nil && !apierrors.IsNotFound(err) {
		Expect(err).NotTo(HaveOccurred())
	}
}

func verifyViewSynchronizationStatus(
	ctx context.Context,
	k8sClient client.Client,
	namespace string,
	name string,
	expectedStatus dash0common.Dash0ApiResourceSynchronizationStatus,
	testStartedAt time.Time,
	expectedId string,
	expectedOrigin string,
	expectedApiEndpoint string,
	expectedDataset string,
	expectedError string,
) {
	Eventually(
		func(g Gomega) {
			view := &dash0v1alpha1.Dash0View{}
			err := k8sClient.Get(
				ctx, types.NamespacedName{
					Namespace: namespace,
					Name:      name,
				}, view,
			)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(view.Status.SynchronizationStatus).To(Equal(expectedStatus))
			g.Expect(view.Status.ObservedGeneration).To(Equal(view.Generation))
			g.Expect(view.Status.SynchronizationSkippedReason).To(BeEmpty())
			g.Expect(view.Status.SynchronizedAt.Time).To(BeTemporally(">=", testStartedAt.Add(-1*time.Second)))
			g.Expect(view.Status.SynchronizedAt.Time).To(BeTemporally("<=", time.Now()))
			// views have no operator-side validations, all local validations are encoded in the CRD already
			g.Expect(view.Status.ValidationIssues).To(BeNil())

			g.Expect(view.Status.SynchronizationResults).To(HaveLen(1))
			syncResultPerEndpointAndDataset := view.Status.SynchronizationResults[0]
			g.Expect(syncResultPerEndpointAndDataset).ToNot(BeNil())
			g.Expect(syncResultPerEndpointAndDataset.Dash0ApiEndpoint).To(Equal(expectedApiEndpoint))
			g.Expect(syncResultPerEndpointAndDataset.Dash0Dataset).To(Equal(expectedDataset))
			g.Expect(syncResultPerEndpointAndDataset.Dash0Id).To(Equal(expectedId))
			g.Expect(syncResultPerEndpointAndDataset.Dash0Origin).To(Equal(expectedOrigin))
			g.Expect(syncResultPerEndpointAndDataset.SynchronizationError).To(ContainSubstring(expectedError))
		},
	).Should(Succeed())
}

type expectedViewSyncResult struct {
	id          string
	origin      string
	apiEndpoint string
	dataset     string
	syncError   string
}

func verifyViewMultiExportSynchronizationStatus(
	ctx context.Context,
	k8sClient client.Client,
	namespace string,
	name string,
	expectedStatus dash0common.Dash0ApiResourceSynchronizationStatus,
	testStartedAt time.Time,
	expectedResults []expectedViewSyncResult,
) {
	Eventually(
		func(g Gomega) {
			view := &dash0v1alpha1.Dash0View{}
			err := k8sClient.Get(
				ctx, types.NamespacedName{
					Namespace: namespace,
					Name:      name,
				}, view,
			)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(view.Status.SynchronizationStatus).To(Equal(expectedStatus))
			g.Expect(view.Status.ObservedGeneration).To(Equal(view.Generation))
			g.Expect(view.Status.SynchronizationSkippedReason).To(BeEmpty())
			g.Expect(view.Status.SynchronizedAt.Time).To(BeTemporally(">=", testStartedAt.Add(-1*time.Second)))
			g.Expect(view.Status.SynchronizedAt.Time).To(BeTemporally("<=", time.Now()))
			g.Expect(view.Status.ValidationIssues).To(BeNil())

			g.Expect(view.Status.SynchronizationResults).To(HaveLen(len(expectedResults)))
			for i, expected := range expectedResults {
				syncResult := view.Status.SynchronizationResults[i]
				g.Expect(syncResult.Dash0ApiEndpoint).To(Equal(expected.apiEndpoint))
				g.Expect(syncResult.Dash0Dataset).To(Equal(expected.dataset))
				g.Expect(syncResult.Dash0Id).To(Equal(expected.id))
				g.Expect(syncResult.Dash0Origin).To(Equal(expected.origin))
				g.Expect(syncResult.SynchronizationError).To(ContainSubstring(expected.syncError))
			}
		},
	).Should(Succeed())
}

func expectViewDeleteRequestCustom(
	expectedPath string,
	endpoint string,
	token string,
	dataset string,
	status int,
) {
	gock.New(endpoint).
		Delete(expectedPath).
		MatchHeader("Authorization", token).
		MatchParam("dataset", dataset).
		Times(1).
		Reply(status)
}

func verifyViewHasNoSynchronizationStatus(
	ctx context.Context,
	k8sClient client.Client,
	namespace string,
	name string,
) {
	Eventually(
		func(g Gomega) {
			view := &dash0v1alpha1.Dash0View{}
			err := k8sClient.Get(
				ctx, types.NamespacedName{
					Namespace: namespace,
					Name:      name,
				}, view,
			)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(view.Status.SynchronizationStatus)).To(Equal(""))
			g.Expect(view.Status.ValidationIssues).To(BeNil())
			g.Expect(view.Status.SynchronizationResults).To(HaveLen(0))
		},
	).Should(Succeed())
}
