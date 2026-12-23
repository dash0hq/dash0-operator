// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	openslov1 "github.com/dash0hq/dash0-operator/api/openslo/v1"
	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	"github.com/h2non/gock"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"

	. "github.com/dash0hq/dash0-operator/test/util"
)

const (
	sloName        = "test-slo"
	sloApiBasePath = "/api/slos/"

	sloId                       = "slo-id"
	sloOriginPattern            = "dash0-operator_%s_test-dataset_test-namespace_test-slo"
	sloOriginPatternAlternative = "dash0-operator_%s_test-dataset-alt_test-namespace_test-slo"
	sloManagedByLabel           = "dash0.com/managed-by-operator"

	sloEnableDefaultCheckRulesAnnotation = "dash0.com/enable-default-check-rules"
	sloBuiltInAlertEnabledAnnotation     = "dash0.com/built-in-alert-enabled"
	sloWindowStartAnnotation             = "dash0.com/window-start"

	sloCheckoutRequestsQuery           = `http_server_request_duration_seconds_count{service_name="checkout"}`
	sloSuccessfulCheckoutRequestsQuery = `http_server_request_duration_seconds_count{service_name="checkout",http_response_status_code!~"5.."}`
	sloFailedCheckoutRequestsQuery     = `http_server_request_duration_seconds_count{service_name="checkout",http_response_status_code=~"5.."}`
	sloCheckoutLatencyQuery            = `histogram_quantile(0.95, sum by (le) (rate(http_server_request_duration_seconds_bucket{service_name="checkout"}[1m])))`
)

var (
	defaultExpectedPathSLO = fmt.Sprintf(
		"%s.*%s",
		sloApiBasePath,
		"dash0-operator_.*_test-dataset_test-namespace_test-slo",
	)
	expectedPathSLOAlternative = fmt.Sprintf(
		"%s.*%s",
		sloApiBasePath,
		"dash0-operator_.*_test-dataset-alt_test-namespace_test-slo",
	)
	sloLeaderElectionAware = NewLeaderElectionAwareMock(true)
)

var _ = Describe(
	"The SLO controller", Ordered, func() {
		var (
			testStartedAt time.Time
			clusterId     string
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
			},
		)

		Describe(
			"the SLO reconciler", func() {
				var sloReconciler *SLOReconciler

				BeforeEach(
					func() {
						sloReconciler = NewSLOReconciler(
							k8sClient,
							k8sClient,
							types.UID(clusterId),
							sloLeaderElectionAware,
							testApiClientPool(),
						)
						startApiSyncTestController(ctx, sloReconciler)
						sloReconciler.defaultApiConfigs.Set(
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
						deleteSLOResourceIfItExists(ctx, k8sClient, TestNamespaceName, sloName)
					},
				)

				It(
					"ignores SLO resource changes if no Dash0 monitoring resource exists in the namespace", func() {
						expectSLOPutRequest(clusterId, defaultExpectedPathSLO)
						defer gock.Off()

						sloResource := createSLOResource()
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						Expect(gock.IsPending()).To(BeTrue())
						verifySLOHasNoSynchronizationStatus(ctx, k8sClient)
					},
				)

				It(
					"ignores SLO resource changes if the API endpoint is not configured", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectSLOPutRequest(clusterId, defaultExpectedPathSLO)
						defer gock.Off()

						sloReconciler.RemoveDefaultApiConfigs(ctx, logger)

						sloResource := createSLOResource()
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())
						result, err := sloReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      sloName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						Expect(gock.IsPending()).To(BeTrue())
						verifySLOHasNoSynchronizationStatus(ctx, k8sClient)
					},
				)

				It(
					"creates an SLO", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectSLOPutRequest(clusterId, defaultExpectedPathSLO)
						defer gock.Off()

						sloResource := createSLOResource()
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						result, err := sloReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      sloName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifySLOSynchronizationStatus(
							ctx,
							k8sClient,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							sloId,
							fmt.Sprintf(sloOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"creates an SLO with namespaced config from the monitoring resource", func() {
						monitoringResource := DefaultMonitoringResourceWithCustomApiConfigAndToken(
							MonitoringResourceQualifiedName,
							ApiEndpointTestAlternative,
							DatasetCustomTestAlternative,
							AuthorizationTokenTestAlternative,
						)
						EnsureMonitoringResourceWithSpecExistsAndIsAvailable(ctx, k8sClient, monitoringResource.Spec)

						gock.New(ApiEndpointTestAlternative).
							Put(expectedPathSLOAlternative).
							MatchHeader("Authorization", AuthorizationHeaderTestAlternative).
							MatchParam("dataset", DatasetCustomTestAlternative).
							Times(1).
							Reply(200).
							JSON(sloPutResponse(clusterId, sloOriginPatternAlternative, DatasetCustomTestAlternative))
						defer gock.Off()

						sloResource := createSLOResource()
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						sloReconciler.SetNamespacedApiConfigs(
							ctx, TestNamespaceName, []ApiConfig{
								{
									Endpoint: ApiEndpointTestAlternative,
									Dataset:  DatasetCustomTestAlternative,
									Token:    AuthorizationTokenTestAlternative,
								},
							}, logger,
						)

						// setting the namespaced API config already triggers a reconciliation, so no explicit
						// Reconcile call here

						verifySLOSynchronizationStatus(
							ctx,
							k8sClient,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							sloId,
							fmt.Sprintf(sloOriginPatternAlternative, clusterId),
							ApiEndpointStandardizedTestAlternative,
							DatasetCustomTestAlternative,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"deletes an SLO if labelled with dash0.com/enable=false", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectSLODeleteRequest(defaultExpectedPathSLO)
						defer gock.Off()

						sloResource := createSLOResource()
						sloResource.Labels = map[string]string{"dash0.com/enable": "false"}
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						result, err := sloReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      sloName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"retries synchronization when synchronizing an SLO", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						gock.New(ApiEndpointTest).
							Put(defaultExpectedPathSLO).
							MatchParam("dataset", DatasetCustomTest).
							Times(2).
							Reply(503).
							JSON(map[string]string{})
						expectSLOPutRequest(clusterId, defaultExpectedPathSLO)
						defer gock.Off()

						sloResource := createSLOResource()
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						result, err := sloReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      sloName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifySLOSynchronizationStatus(
							ctx,
							k8sClient,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							sloId,
							fmt.Sprintf(sloOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"updates an SLO", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectSLOPutRequest(clusterId, defaultExpectedPathSLO)
						defer gock.Off()

						sloResource := createSLOResource()
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						sloResource.Spec.Objectives[0].Target = ptr.To(float32(0.995))
						Expect(k8sClient.Update(ctx, sloResource)).To(Succeed())

						result, err := sloReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      sloName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifySLOSynchronizationStatus(
							ctx,
							k8sClient,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							sloId,
							fmt.Sprintf(sloOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				DescribeTable(
					"sends the dash0.com/enable-default-check-rules annotation to Dash0 unchanged",
					func(enableDefaultCheckRules string) {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						sloResource := createSLOResource()
						sloResource.Annotations[sloEnableDefaultCheckRulesAnnotation] = enableDefaultCheckRules
						expectedAnnotations := maps.Clone(sloResource.Annotations)

						var sentAnnotations map[string]string
						gock.New(ApiEndpointTest).
							Put(defaultExpectedPathSLO).
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							AddMatcher(recordSLORequestAnnotations(&sentAnnotations)).
							Times(1).
							Reply(200).
							JSON(sloPutResponse(clusterId, sloOriginPattern, DatasetCustomTest))
						defer gock.Off()

						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						result, err := sloReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      sloName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifySLOSynchronizationStatus(
							ctx,
							k8sClient,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							sloId,
							fmt.Sprintf(sloOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())
						Expect(sentAnnotations).To(Equal(expectedAnnotations))
					},
					Entry("set to false", "false"),
					Entry("set to true", "true"),
				)

				DescribeTable(
					"does not write the server-managed annotations of the Dash0 response back to the SLO resource",
					func(resourceAnnotations map[string]string, responseAnnotations map[string]any) {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						response := sloPutResponse(clusterId, sloOriginPattern, DatasetCustomTest)
						response["metadata"].(map[string]any)["annotations"] = responseAnnotations
						gock.New(ApiEndpointTest).
							Put(defaultExpectedPathSLO).
							MatchHeader("Authorization", AuthorizationHeaderTest).
							MatchParam("dataset", DatasetCustomTest).
							Times(1).
							Reply(200).
							JSON(response)
						defer gock.Off()

						sloResource := createSLOResource()
						maps.Copy(sloResource.Annotations, resourceAnnotations)
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())
						beforeSynchronization := &openslov1.SLO{}
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sloResource), beforeSynchronization)).
							To(Succeed())

						result, err := sloReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      sloName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						verifySLOSynchronizationStatus(
							ctx,
							k8sClient,
							dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
							testStartedAt,
							sloId,
							fmt.Sprintf(sloOriginPattern, clusterId),
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"",
						)
						Expect(gock.IsDone()).To(BeTrue())

						afterSynchronization := &openslov1.SLO{}
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sloResource), afterSynchronization)).
							To(Succeed())
						Expect(afterSynchronization.Annotations).To(Equal(beforeSynchronization.Annotations))
						Expect(afterSynchronization.Annotations).ToNot(HaveKey(sloBuiltInAlertEnabledAnnotation))
						Expect(afterSynchronization.Annotations).ToNot(HaveKey(sloWindowStartAnnotation))
						Expect(afterSynchronization.Generation).To(Equal(beforeSynchronization.Generation))
						Expect(
							sloPredicate{}.Update(
								event.UpdateEvent{ObjectOld: beforeSynchronization, ObjectNew: afterSynchronization},
							),
						).To(BeFalse(), "writing the synchronization status must not trigger another reconcile request")
					},
					Entry(
						"the annotation set to false",
						map[string]string{sloEnableDefaultCheckRulesAnnotation: "false"},
						map[string]any{
							sloEnableDefaultCheckRulesAnnotation: "false",
							sloBuiltInAlertEnabledAnnotation:     "false",
							sloWindowStartAnnotation:             "2026-12-01T00:00:00Z",
						},
					),
					Entry(
						"the annotation absent",
						map[string]string{},
						map[string]any{
							sloBuiltInAlertEnabledAnnotation: "true",
							sloWindowStartAnnotation:         "2026-12-01T00:00:00Z",
						},
					),
				)

				It(
					"deletes an SLO", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						expectSLODeleteRequest(defaultExpectedPathSLO)
						defer gock.Off()

						sloResource := createSLOResource()
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())
						Expect(k8sClient.Delete(ctx, sloResource)).To(Succeed())

						result, err := sloReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      sloName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))

						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"reports http errors when synchronizing an SLO", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						gock.New(ApiEndpointTest).
							Put(defaultExpectedPathSLO).
							MatchParam("dataset", DatasetCustomTest).
							Times(3).
							Reply(503).
							JSON(map[string]string{})
						defer gock.Off()

						sloResource := createSLOResource()
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						result, err := sloReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      sloName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{RequeueAfter: synchronizationRetryBaseDelay}))

						verifySLOSynchronizationStatus(
							ctx,
							k8sClient,
							dash0common.Dash0ApiResourceSynchronizationStatusFailed,
							testStartedAt,
							"",
							"",
							ApiEndpointStandardizedTest,
							DatasetCustomTest,
							"unexpected status code 503",
						)
						Expect(gock.IsDone()).To(BeTrue())
					},
				)

				It(
					"does not synchronize when a conflicting slos.openslo CRD is detected", func() {
						EnsureMonitoringResourceWithoutExportExistsAndIsAvailable(ctx, k8sClient)

						// No gock expectations: the reconciler must not issue any API request in this state.
						defer gock.Off()

						sloReconciler.conflictingCrdDetected.Store(true)

						sloResource := createSLOResource()
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						result, err := sloReconciler.Reconcile(
							ctx, reconcile.Request{
								NamespacedName: types.NamespacedName{
									Namespace: TestNamespaceName,
									Name:      sloName,
								},
							},
						)
						Expect(err).NotTo(HaveOccurred())
						Expect(result).To(Equal(reconcile.Result{}))
						Expect(gock.IsPending()).To(BeFalse())
					},
				)
			},
		)

		Describe(
			"mapping SLO resources to http requests", func() {
				var sloReconciler *SLOReconciler

				BeforeEach(
					func() {
						sloReconciler = &SLOReconciler{}
					},
				)

				It(
					"builds an openslo.com/v1 SLO API body with apiVersion, kind and spec", func() {
						resultingSLO := mapSLOYamlToApiBody(sloReconciler, sloYamlForMapping, logger)
						// client-go strips TypeMeta on read, so the controller has to set the envelope itself.
						Expect(resultingSLO["apiVersion"]).To(Equal("openslo.com/v1"))
						Expect(resultingSLO["kind"]).To(Equal("SLO"))
						Expect(ReadFromMap(resultingSLO, []string{"metadata", "name"})).To(Equal(sloName))
						Expect(
							ReadFromMap(
								resultingSLO,
								[]string{"metadata", "annotations", "dash0.com/display-name"},
							),
						).To(Equal("Checkout availability"))

						// Assert the whole spec, so that a field silently dropped by the round-trip in mapToSLODefinition
						// fails here.
						Expect(resultingSLO["spec"]).To(Equal(map[string]any{
							"description":     "99 percent of checkout HTTP requests succeed over a rolling 28-day window.",
							"service":         "checkout",
							"budgetingMethod": "Occurrences",
							"timeWindow": []any{
								map[string]any{
									"duration":  "28d",
									"isRolling": true,
								},
							},
							"indicator": map[string]any{
								"metadata": map[string]any{
									"name": "checkout-success-ratio",
								},
								"spec": map[string]any{
									"ratioMetric": map[string]any{
										"counter": true,
										"good": map[string]any{
											"metricSource": map[string]any{
												"type": "Prometheus",
												"spec": map[string]any{
													"query": "http_server_request_duration_seconds_count{service_name=\"checkout\",http_response_status_code!~\"5..\"}",
												},
											},
										},
										"total": map[string]any{
											"metricSource": map[string]any{
												"type": "Prometheus",
												"spec": map[string]any{
													"query": "http_server_request_duration_seconds_count{service_name=\"checkout\"}",
												},
											},
										},
									},
								},
							},
							"objectives": []any{
								map[string]any{
									"displayName": "99% availability",
									"target":      0.99,
								},
							},
						}))
					},
				)

				It(
					"carries a bad and total indicator into the SLO API body", func() {
						resultingSLO := mapSLOYamlToApiBody(sloReconciler, sloYamlForMappingBadTotal, logger)
						Expect(ReadFromMap(resultingSLO, []string{"spec", "indicator", "spec"})).To(Equal(map[string]any{
							"ratioMetric": map[string]any{
								"counter": true,
								"bad": map[string]any{
									"metricSource": map[string]any{
										"type": "Prometheus",
										"spec": map[string]any{
											"query": "http_server_request_duration_seconds_count{service_name=\"checkout\",http_response_status_code=~\"5..\"}",
										},
									},
								},
								"total": map[string]any{
									"metricSource": map[string]any{
										"type": "Prometheus",
										"spec": map[string]any{
											"query": "http_server_request_duration_seconds_count{service_name=\"checkout\"}",
										},
									},
								},
							},
						}))
					},
				)

				It(
					"carries a raw indicator, its rawType and the indicator description into the SLO API body", func() {
						resultingSLO := mapSLOYamlToApiBody(sloReconciler, sloYamlForMappingRaw, logger)
						Expect(ReadFromMap(resultingSLO, []string{"spec", "indicator", "spec"})).To(Equal(map[string]any{
							"description": "Share of checkout requests that failed.",
							"ratioMetric": map[string]any{
								"rawType": "failure",
								"raw": map[string]any{
									"metricSource": map[string]any{
										"type": "Prometheus",
										"spec": map[string]any{
											"query": "checkout:error_ratio",
										},
									},
								},
							},
						}))
					},
				)

				It(
					"carries a threshold indicator, op, value and the time slice fields into the SLO API body", func() {
						resultingSLO := mapSLOYamlToApiBody(sloReconciler, sloYamlForMappingThreshold, logger)
						Expect(resultingSLO["spec"]).To(Equal(map[string]any{
							"budgetingMethod": "Timeslices",
							"indicator": map[string]any{
								"spec": map[string]any{
									"thresholdMetric": map[string]any{
										"metricSource": map[string]any{
											"type": "Prometheus",
											"spec": map[string]any{
												"query": sloCheckoutLatencyQuery,
											},
										},
									},
								},
							},
							"objectives": []any{
								map[string]any{
									"displayName":     "p95 latency below 500ms",
									"target":          0.99,
									"op":              "lt",
									"value":           0.5,
									"timeSliceWindow": "1m",
									"timeSliceTarget": float64(1),
								},
							},
						}))
					},
				)

				It(
					"carries a ratio indicator with Timeslices budgeting and timeSliceTarget into the SLO API body", func() {
						resultingSLO := mapSLOYamlToApiBody(sloReconciler, sloYamlForMappingRatioTimeslices, logger)
						Expect(resultingSLO["spec"]).To(Equal(map[string]any{
							"budgetingMethod": "Timeslices",
							"indicator": map[string]any{
								"spec": map[string]any{
									"ratioMetric": map[string]any{
										"good": map[string]any{
											"metricSource": map[string]any{
												"type": "Prometheus",
												"spec": map[string]any{
													"query": sloSuccessfulCheckoutRequestsQuery,
												},
											},
										},
										"total": map[string]any{
											"metricSource": map[string]any{
												"type": "Prometheus",
												"spec": map[string]any{
													"query": sloCheckoutRequestsQuery,
												},
											},
										},
									},
								},
							},
							"objectives": []any{
								map[string]any{
									"displayName":     "99% good minutes",
									"target":          0.99,
									"timeSliceWindow": "1m",
									"timeSliceTarget": 0.95,
								},
							},
						}))
					},
				)

				It(
					"carries a threshold indicator with Occurrences budgeting into the SLO API body", func() {
						resultingSLO := mapSLOYamlToApiBody(
							sloReconciler,
							sloYamlForMappingThresholdOccurrences,
							logger,
						)
						Expect(resultingSLO["spec"]).To(Equal(map[string]any{
							"budgetingMethod": "Occurrences",
							"indicator": map[string]any{
								"spec": map[string]any{
									"thresholdMetric": map[string]any{
										"metricSource": map[string]any{
											"type": "Prometheus",
											"spec": map[string]any{
												"query": sloCheckoutLatencyQuery,
											},
										},
									},
								},
							},
							"objectives": []any{
								map[string]any{
									"displayName": "p95 latency below 500ms",
									"target":      0.99,
									"op":          "lt",
									"value":       0.5,
								},
							},
						}))
					},
				)

				It(
					"reports a non-retryable synchronization error for an SLO that cannot be converted", func() {
						slo := map[string]any{}
						Expect(yaml.Unmarshal([]byte(`
apiVersion: openslo.com/v1
kind: SLO
metadata:
  name: test-slo
spec:
  service: checkout
  budgetingMethod: Occurrences
  objectives:
    - displayName: 99% availability
      target: 99%
`), &slo)).To(Succeed())
						apiConfig := ApiConfig{Endpoint: ApiEndpointTest, Dataset: DatasetCustomTest, Token: AuthorizationTokenTest}
						resourceToRequestsResult :=
							sloReconciler.MapResourceToApiCalls(
								&preconditionValidationResult{k8sName: sloName, k8sNamespace: TestNamespaceName, resource: slo},
								apiConfig, upsertAction, logger)
						Expect(resourceToRequestsResult.ApiRequests).To(BeEmpty())
						synchronizationError, httpStatusCode := firstSynchronizationErrorAndStatusCode(resourceToRequestsResult)
						Expect(synchronizationError).To(ContainSubstring("unable to convert the SLO"))
						Expect(httpStatusCode).To(Equal(http.StatusBadRequest))
						Expect(isRetryableHttpStatusCode(httpStatusCode)).To(BeFalse())
					},
				)
			},
		)

		Describe(
			"conflict detection", func() {
				It(
					"treats a slos.openslo CRD carrying the operator marker label as managed", func() {
						crd := &apiextensionsv1.CustomResourceDefinition{
							ObjectMeta: metav1.ObjectMeta{
								Name:   sloCrdQualifiedName,
								Labels: map[string]string{sloManagedByLabel: "true"},
							},
						}
						Expect(crdIsManagedByDash0Operator(crd)).To(BeTrue())
					},
				)
				It(
					"treats a slos.openslo CRD without the operator marker label as a conflict", func() {
						crd := &apiextensionsv1.CustomResourceDefinition{
							ObjectMeta: metav1.ObjectMeta{
								Name:   sloCrdQualifiedName,
								Labels: map[string]string{"app.kubernetes.io/managed-by": "some-other-operator"},
							},
						}
						Expect(crdIsManagedByDash0Operator(crd)).To(BeFalse())
					},
				)
				It(
					"treats a slos.openslo CRD with no labels as a conflict", func() {
						crd := &apiextensionsv1.CustomResourceDefinition{
							ObjectMeta: metav1.ObjectMeta{Name: sloCrdQualifiedName},
						}
						Expect(crdIsManagedByDash0Operator(crd)).To(BeFalse())
					},
				)

				It(
					"recognizes the CRD the operator actually ships as managed", func() {
						// The marker label has to survive generation and installation, or the operator treats its own
						// CRD as foreign and stops synchronizing.
						reconciler := &SLOReconciler{Client: k8sClient}
						conflict, err := reconciler.detectConflictingCrd(ctx, k8sClient)
						Expect(err).NotTo(HaveOccurred())
						Expect(conflict).To(BeFalse())
					},
				)

				It(
					"reports a conflict when the installed CRD loses the marker label", func() {
						makeInstalledSloCrdLookForeign(ctx)

						reconciler := &SLOReconciler{Client: k8sClient}
						conflict, err := reconciler.detectConflictingCrd(ctx, k8sClient)
						Expect(err).NotTo(HaveOccurred())
						Expect(conflict).To(BeTrue())
					},
				)

				It(
					"propagates a lookup error instead of assuming there is no conflict", func() {
						reconciler := &SLOReconciler{Client: k8sClient}
						lookupError := fmt.Errorf("the cache is not started, can not read objects")
						conflict, err := reconciler.detectConflictingCrd(
							ctx,
							erroringCrdClient{Client: k8sClient, err: lookupError},
						)
						Expect(err).To(MatchError(lookupError))
						Expect(conflict).To(BeFalse())
					},
				)

				It(
					"fails the setup when the CRD lookup fails, rather than silently proceeding", func() {
						reconciler := NewSLOReconciler(
							k8sClient,
							k8sClient,
							types.UID(clusterId),
							sloLeaderElectionAware,
							testApiClientPool(),
						)
						lookupError := fmt.Errorf("the cache is not started, can not read objects")
						err := reconciler.SetupApiSyncController(
							ctx,
							mgr,
							ApiSyncControllerSetup{
								StartupK8sClient: erroringCrdClient{Client: k8sClient, err: lookupError},
								Logger:           logger,
							},
						)
						Expect(err).To(MatchError(ContainSubstring("the cache is not started")))
						Expect(reconciler.conflictingCrdDetected.Load()).To(BeFalse())
					},
				)

				It(
					"logs a conflict but still registers the watch, so the verdict can change later", func() {
						makeInstalledSloCrdLookForeign(ctx)

						reconciler := NewSLOReconciler(
							k8sClient,
							k8sClient,
							types.UID(clusterId),
							sloLeaderElectionAware,
							testApiClientPool(),
						)
						Expect(reconciler.SetupApiSyncController(
							ctx,
							mgr,
							ApiSyncControllerSetup{StartupK8sClient: k8sClient, Logger: logger},
						)).To(Succeed())
						Expect(reconciler.conflictingCrdDetected.Load()).To(BeTrue())
					},
				)

				It(
					"clears the conflict flag once the conflicting CRD is gone", func() {
						reconciler := NewSLOReconciler(
							k8sClient,
							k8sClient,
							types.UID(clusterId),
							sloLeaderElectionAware,
							testApiClientPool(),
						)
						reconciler.conflictingCrdDetected.Store(true)

						conflict, err := reconciler.detectConflictingCrd(ctx, k8sClient)
						Expect(err).NotTo(HaveOccurred())
						Expect(reconciler.setConflictingCrdDetected(conflict, logger)).To(BeTrue())

						Expect(reconciler.conflictingCrdDetected.Load()).To(BeFalse())
					},
				)

				It(
					"reports no resolution when the verdict does not change, so the initial synchronization is not "+
						"repeated on every CRD event", func() {
						reconciler := NewSLOReconciler(
							k8sClient,
							k8sClient,
							types.UID(clusterId),
							sloLeaderElectionAware,
							testApiClientPool(),
						)

						Expect(reconciler.setConflictingCrdDetected(false, logger)).To(BeFalse())
						Expect(reconciler.setConflictingCrdDetected(true, logger)).To(BeFalse())
						Expect(reconciler.setConflictingCrdDetected(true, logger)).To(BeFalse())
						Expect(reconciler.setConflictingCrdDetected(false, logger)).To(BeTrue())
					},
				)
			},
		)

		Describe(
			"the CRD schema", func() {
				AfterEach(
					func() {
						deleteSLOResourceIfItExists(ctx, k8sClient, TestNamespaceName, sloName)
					},
				)

				It(
					"accepts an SLO without a time window", func() {
						sloResource := createSLOResource()
						sloResource.Spec.TimeWindow = nil
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())
					},
				)

				It(
					"rejects a time window duration other than 28d or 4w", func() {
						sloResource := createSLOResource()
						sloResource.Spec.TimeWindow[0].Duration = "7d"
						Expect(k8sClient.Create(ctx, sloResource)).To(MatchError(ContainSubstring("28d")))
					},
				)

				It(
					"accepts an objective that uses targetPercent instead of target", func() {
						sloResource := createSLOResource()
						sloResource.Spec.Objectives[0].Target = nil
						sloResource.Spec.Objectives[0].TargetPercent = ptr.To(float32(99.0))
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())
					},
				)

				It(
					"rejects an objective that sets both target and targetPercent", func() {
						sloResource := createSLOResource()
						sloResource.Spec.Objectives[0].TargetPercent = ptr.To(float32(99.0))
						Expect(k8sClient.Create(ctx, sloResource)).To(
							MatchError(ContainSubstring("exactly one of target or targetPercent must be set")))
					},
				)

				It(
					"rejects an objective that sets neither target nor targetPercent", func() {
						sloResource := createSLOResource()
						sloResource.Spec.Objectives[0].Target = nil
						Expect(k8sClient.Create(ctx, sloResource)).To(
							MatchError(ContainSubstring("exactly one of target or targetPercent must be set")))
					},
				)

				It(
					"accepts a bad and total indicator", func() {
						sloResource := createSLOResource()
						ratioMetric := sloResource.Spec.Indicator.Spec.RatioMetric
						ratioMetric.Bad = prometheusMetricSource(sloFailedCheckoutRequestsQuery)
						ratioMetric.Good = nil
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())
					},
				)

				It(
					"accepts a raw indicator with a rawType", func() {
						sloResource := createSLOResource()
						sloResource.Spec.Indicator.Spec.RatioMetric = &openslov1.SLORatioMetric{
							Raw:     prometheusMetricSource("checkout:success_ratio"),
							RawType: "success",
						}
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())
					},
				)

				It(
					"rejects a raw indicator without a rawType", func() {
						sloResource := createSLOResource()
						sloResource.Spec.Indicator.Spec.RatioMetric = &openslov1.SLORatioMetric{
							Raw: prometheusMetricSource("checkout:success_ratio"),
						}
						Expect(k8sClient.Create(ctx, sloResource)).To(
							MatchError(ContainSubstring("rawType is required when raw is set")))
					},
				)

				It(
					"rejects a rawType other than success or failure", func() {
						sloResource := createSLOResource()
						sloResource.Spec.Indicator.Spec.RatioMetric = &openslov1.SLORatioMetric{
							Raw:     prometheusMetricSource("checkout:success_ratio"),
							RawType: "ratio",
						}
						Expect(k8sClient.Create(ctx, sloResource)).To(MatchError(ContainSubstring(`"success", "failure"`)))
					},
				)

				It(
					"stores an indicator description", func() {
						sloResource := createSLOResource()
						sloResource.Spec.Indicator.Spec.Description = "Share of checkout requests that succeed."
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						storedSLO := &openslov1.SLO{}
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sloResource), storedSLO)).To(Succeed())
						Expect(storedSLO.Spec.Indicator.Spec.Description).To(Equal("Share of checkout requests that succeed."))
					},
				)

				It(
					"rejects an indicator description longer than 1050 characters", func() {
						sloResource := createSLOResource()
						sloResource.Spec.Indicator.Spec.Description = strings.Repeat("a", 1051)
						Expect(k8sClient.Create(ctx, sloResource)).To(
							MatchError(ContainSubstring("spec.indicator.spec.description: Too long")))
					},
				)

				DescribeTable(
					"rejects a ratio metric that does not have exactly one shape",
					func(modify func(ratioMetric *openslov1.SLORatioMetric)) {
						sloResource := createSLOResource()
						modify(sloResource.Spec.Indicator.Spec.RatioMetric)
						Expect(k8sClient.Create(ctx, sloResource)).To(
							MatchError(ContainSubstring("exactly one of good and total, bad and total, or raw must be set")))
					},
					Entry(
						"no metric source", func(ratioMetric *openslov1.SLORatioMetric) {
							*ratioMetric = openslov1.SLORatioMetric{}
						},
					),
					Entry(
						"good without total", func(ratioMetric *openslov1.SLORatioMetric) {
							ratioMetric.Total = nil
						},
					),
					Entry(
						"bad without total", func(ratioMetric *openslov1.SLORatioMetric) {
							ratioMetric.Bad = prometheusMetricSource(sloFailedCheckoutRequestsQuery)
							ratioMetric.Good = nil
							ratioMetric.Total = nil
						},
					),
					Entry(
						"good, bad and total", func(ratioMetric *openslov1.SLORatioMetric) {
							ratioMetric.Bad = prometheusMetricSource(sloFailedCheckoutRequestsQuery)
						},
					),
					Entry(
						"good, total and raw", func(ratioMetric *openslov1.SLORatioMetric) {
							ratioMetric.Raw = prometheusMetricSource("checkout:success_ratio")
						},
					),
					Entry(
						"raw and good", func(ratioMetric *openslov1.SLORatioMetric) {
							ratioMetric.Total = nil
							ratioMetric.Raw = prometheusMetricSource("checkout:success_ratio")
						},
					),
					Entry(
						"raw and bad", func(ratioMetric *openslov1.SLORatioMetric) {
							*ratioMetric = openslov1.SLORatioMetric{
								Bad: prometheusMetricSource(sloFailedCheckoutRequestsQuery),
								Raw: prometheusMetricSource("checkout:success_ratio"),
							}
						},
					),
					Entry(
						"raw, good and bad", func(ratioMetric *openslov1.SLORatioMetric) {
							ratioMetric.Total = nil
							ratioMetric.Bad = prometheusMetricSource(sloFailedCheckoutRequestsQuery)
							ratioMetric.Raw = prometheusMetricSource("checkout:success_ratio")
						},
					),
					Entry(
						"raw and total", func(ratioMetric *openslov1.SLORatioMetric) {
							ratioMetric.Good = nil
							ratioMetric.Raw = prometheusMetricSource("checkout:success_ratio")
						},
					),
				)

				DescribeTable(
					"rejects a rawType without raw",
					func(modify func(ratioMetric *openslov1.SLORatioMetric)) {
						sloResource := createSLOResource()
						modify(sloResource.Spec.Indicator.Spec.RatioMetric)
						sloResource.Spec.Indicator.Spec.RatioMetric.RawType = "success"
						Expect(k8sClient.Create(ctx, sloResource)).To(
							MatchError(ContainSubstring("rawType can only be set together with raw")))
					},
					Entry(
						"good and total", func(ratioMetric *openslov1.SLORatioMetric) {},
					),
					Entry(
						"bad and total", func(ratioMetric *openslov1.SLORatioMetric) {
							ratioMetric.Bad = prometheusMetricSource(sloFailedCheckoutRequestsQuery)
							ratioMetric.Good = nil
						},
					),
				)

				It(
					"accepts a threshold SLO with Timeslices budgeting and stores all of its fields", func() {
						sloResource := createThresholdSLOResource()
						sloResource.Spec.Objectives[0].TimeSliceWindow = "1m"
						sloResource.Spec.Objectives[0].TimeSliceTarget = ptr.To(float32(1))
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						storedSLO := &openslov1.SLO{}
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sloResource), storedSLO)).To(Succeed())
						Expect(storedSLO.Spec).To(Equal(sloResource.Spec))
					},
				)

				It(
					"accepts a threshold objective with a value of 0 and without time slice fields", func() {
						sloResource := createThresholdSLOResource()
						sloResource.Spec.Objectives[0].Op = "lte"
						sloResource.Spec.Objectives[0].Value = ptr.To(float32(0))
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						storedSLO := &openslov1.SLO{}
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sloResource), storedSLO)).To(Succeed())
						Expect(storedSLO.Spec.Objectives).To(Equal(sloResource.Spec.Objectives))
					},
				)

				DescribeTable(
					"checks that a threshold value fits in a 32-bit float",
					func(value any, expectedResult gomegatypes.GomegaMatcher) {
						unstructuredSLO := sloWithObjectiveField(createThresholdSLOResource(), "value", value)
						Expect(k8sClient.Create(ctx, unstructuredSLO)).To(expectedResult)
					},
					Entry("an integer", int64(500), Succeed()),
					Entry("the largest float32", 3.4028234663852886e+38, Succeed()),
					Entry("the smallest float32", -3.4028234663852886e+38, Succeed()),
					Entry("above the float32 range", 1e39, MatchError(ContainSubstring("value must fit in a 32-bit float"))),
					Entry("below the float32 range", -1e39, MatchError(ContainSubstring("value must fit in a 32-bit float"))),
				)

				DescribeTable(
					"checks the timeSliceTarget of a threshold SLO with Timeslices budgeting",
					func(timeSliceTarget any, expectedResult gomegatypes.GomegaMatcher) {
						unstructuredSLO := sloWithObjectiveField(createThresholdSLOResource(), "timeSliceTarget", timeSliceTarget)
						Expect(k8sClient.Create(ctx, unstructuredSLO)).To(expectedResult)
					},
					Entry("an integer 1", int64(1), Succeed()),
					Entry("a float 1", 1.0, Succeed()),
					Entry(
						"a fraction", 0.99, MatchError(ContainSubstring("the timeSliceTarget of a thresholdMetric SLO must be 1")),
					),
					Entry("above 1", 1.5, MatchError(ContainSubstring("timeSliceTarget in body should be less than or equal to 1"))),
				)

				DescribeTable(
					"rejects a threshold SLO with Timeslices budgeting that the Dash0 API rejects",
					func(modify func(sloResource *openslov1.SLO), expectedMessage string) {
						sloResource := createThresholdSLOResource()
						modify(sloResource)
						Expect(k8sClient.Create(ctx, sloResource)).To(MatchError(ContainSubstring(expectedMessage)))
					},
					Entry(
						"RatioTimeslices budgeting", func(sloResource *openslov1.SLO) {
							sloResource.Spec.BudgetingMethod = "RatioTimeslices"
						},
						`supported values: "Occurrences", "Timeslices"`,
					),
					Entry(
						"a ratioMetric instead of the thresholdMetric", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Indicator.Spec = openslov1.SLOIndicatorSpec{
								RatioMetric: createSLOResource().Spec.Indicator.Spec.RatioMetric,
							}
						},
						"op and value can only be set with a thresholdMetric indicator",
					),
					Entry(
						"a ratioMetric next to the thresholdMetric", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Indicator.Spec.RatioMetric = createSLOResource().Spec.Indicator.Spec.RatioMetric
						},
						"exactly one of ratioMetric or thresholdMetric must be set",
					),
					Entry(
						"neither a ratioMetric nor a thresholdMetric", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Indicator.Spec = openslov1.SLOIndicatorSpec{}
						},
						"exactly one of ratioMetric or thresholdMetric must be set",
					),
					Entry(
						"no op", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].Op = ""
						},
						"the objective of a thresholdMetric SLO must set op and value",
					),
					Entry(
						"no value", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].Value = nil
						},
						"the objective of a thresholdMetric SLO must set op and value",
					),
					Entry(
						"an op other than lt, lte, gt or gte", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].Op = "eq"
						},
						`supported values: "lt", "lte", "gt", "gte"`,
					),
					Entry(
						"a timeSliceWindow other than 1m", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].TimeSliceWindow = "5m"
						},
						`supported values: "1m"`,
					),
					Entry(
						"neither target nor targetPercent", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].Target = nil
						},
						"exactly one of target or targetPercent must be set",
					),
				)

				It(
					"accepts a threshold SLO with Occurrences budgeting and stores all of its fields", func() {
						sloResource := createThresholdOccurrencesSLOResource()
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						storedSLO := &openslov1.SLO{}
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sloResource), storedSLO)).To(Succeed())
						Expect(storedSLO.Spec).To(Equal(sloResource.Spec))
					},
				)

				DescribeTable(
					"rejects a threshold SLO with Occurrences budgeting that the Dash0 API rejects",
					func(modify func(sloResource *openslov1.SLO), expectedMessage string) {
						sloResource := createThresholdOccurrencesSLOResource()
						modify(sloResource)
						Expect(k8sClient.Create(ctx, sloResource)).To(MatchError(ContainSubstring(expectedMessage)))
					},
					Entry(
						"no op", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].Op = ""
						},
						"the objective of a thresholdMetric SLO must set op and value",
					),
					Entry(
						"no value", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].Value = nil
						},
						"the objective of a thresholdMetric SLO must set op and value",
					),
					Entry(
						"timeSliceWindow", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].TimeSliceWindow = "1m"
						},
						"timeSliceWindow and timeSliceTarget can only be set with budgetingMethod Timeslices",
					),
					Entry(
						"timeSliceTarget", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].TimeSliceTarget = ptr.To(float32(1))
						},
						"timeSliceWindow and timeSliceTarget can only be set with budgetingMethod Timeslices",
					),
				)

				DescribeTable(
					"rejects a ratio SLO with Occurrences budgeting that the Dash0 API rejects",
					func(modify func(sloResource *openslov1.SLO), expectedMessage string) {
						sloResource := createSLOResource()
						modify(sloResource)
						Expect(k8sClient.Create(ctx, sloResource)).To(MatchError(ContainSubstring(expectedMessage)))
					},
					Entry(
						"a thresholdMetric next to the ratioMetric", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Indicator.Spec.ThresholdMetric = thresholdMetric(sloCheckoutLatencyQuery)
						},
						"exactly one of ratioMetric or thresholdMetric must be set",
					),
					Entry(
						"op", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].Op = "lt"
						},
						"op and value can only be set with a thresholdMetric indicator",
					),
					Entry(
						"value", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].Value = ptr.To(float32(0.5))
						},
						"op and value can only be set with a thresholdMetric indicator",
					),
					Entry(
						"timeSliceWindow", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].TimeSliceWindow = "1m"
						},
						"timeSliceWindow and timeSliceTarget can only be set with budgetingMethod Timeslices",
					),
					Entry(
						"timeSliceTarget", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].TimeSliceTarget = ptr.To(float32(1))
						},
						"timeSliceWindow and timeSliceTarget can only be set with budgetingMethod Timeslices",
					),
				)

				It(
					"accepts a ratio SLO with Timeslices budgeting and stores all of its fields", func() {
						sloResource := createRatioTimeslicesSLOResource()
						sloResource.Spec.Objectives[0].TimeSliceWindow = "1m"
						Expect(k8sClient.Create(ctx, sloResource)).To(Succeed())

						storedSLO := &openslov1.SLO{}
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sloResource), storedSLO)).To(Succeed())
						Expect(storedSLO.Spec).To(Equal(sloResource.Spec))
					},
				)

				DescribeTable(
					"checks the timeSliceTarget of a ratio SLO with Timeslices budgeting",
					func(timeSliceTarget any, expectedResult gomegatypes.GomegaMatcher) {
						unstructuredSLO := sloWithObjectiveField(
							createRatioTimeslicesSLOResource(),
							"timeSliceTarget",
							timeSliceTarget,
						)
						Expect(k8sClient.Create(ctx, unstructuredSLO)).To(expectedResult)
					},
					Entry("an integer 1", int64(1), Succeed()),
					Entry("a fraction", 0.95, Succeed()),
					Entry("a small fraction", 0.001, Succeed()),
					Entry("0", int64(0), MatchError(ContainSubstring("timeSliceTarget in body should be greater than 0"))),
					Entry(
						"a negative fraction",
						-0.5,
						MatchError(ContainSubstring("timeSliceTarget in body should be greater than 0")),
					),
					Entry("above 1", 1.5, MatchError(ContainSubstring("timeSliceTarget in body should be less than or equal to 1"))),
					Entry(
						"an integer above 1",
						int64(2),
						MatchError(ContainSubstring("timeSliceTarget in body should be less than or equal to 1")),
					),
				)

				DescribeTable(
					"rejects a ratio SLO with Timeslices budgeting that the Dash0 API rejects",
					func(modify func(sloResource *openslov1.SLO), expectedMessage string) {
						sloResource := createRatioTimeslicesSLOResource()
						modify(sloResource)
						Expect(k8sClient.Create(ctx, sloResource)).To(MatchError(ContainSubstring(expectedMessage)))
					},
					Entry(
						"no timeSliceTarget", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].TimeSliceTarget = nil
						},
						"the objective of a ratioMetric SLO with budgetingMethod Timeslices must set timeSliceTarget",
					),
					Entry(
						"op", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].Op = "gte"
						},
						"op and value can only be set with a thresholdMetric indicator",
					),
					Entry(
						"value", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].Value = ptr.To(float32(0.95))
						},
						"op and value can only be set with a thresholdMetric indicator",
					),
					Entry(
						"a timeSliceWindow other than 1m", func(sloResource *openslov1.SLO) {
							sloResource.Spec.Objectives[0].TimeSliceWindow = "5m"
						},
						`supported values: "1m"`,
					),
				)
			},
		)
	},
)

const sloYamlForMapping = `
apiVersion: openslo.com/v1
kind: SLO
metadata:
  name: test-slo
  annotations:
    dash0.com/display-name: Checkout availability
spec:
  description: 99 percent of checkout HTTP requests succeed over a rolling 28-day window.
  service: checkout
  budgetingMethod: Occurrences
  timeWindow:
    - duration: 28d
      isRolling: true
  indicator:
    metadata:
      name: checkout-success-ratio
    spec:
      ratioMetric:
        counter: true
        good:
          metricSource:
            type: Prometheus
            spec:
              query: 'http_server_request_duration_seconds_count{service_name="checkout",http_response_status_code!~"5.."}'
        total:
          metricSource:
            type: Prometheus
            spec:
              query: 'http_server_request_duration_seconds_count{service_name="checkout"}'
  objectives:
    - displayName: 99% availability
      target: 0.99
`

const sloYamlForMappingBadTotal = `
apiVersion: openslo.com/v1
kind: SLO
metadata:
  name: test-slo
spec:
  budgetingMethod: Occurrences
  indicator:
    spec:
      ratioMetric:
        counter: true
        bad:
          metricSource:
            type: Prometheus
            spec:
              query: 'http_server_request_duration_seconds_count{service_name="checkout",http_response_status_code=~"5.."}'
        total:
          metricSource:
            type: Prometheus
            spec:
              query: 'http_server_request_duration_seconds_count{service_name="checkout"}'
  objectives:
    - target: 0.99
`

const sloYamlForMappingRaw = `
apiVersion: openslo.com/v1
kind: SLO
metadata:
  name: test-slo
spec:
  budgetingMethod: Occurrences
  indicator:
    spec:
      description: Share of checkout requests that failed.
      ratioMetric:
        rawType: failure
        raw:
          metricSource:
            type: Prometheus
            spec:
              query: 'checkout:error_ratio'
  objectives:
    - target: 0.99
`

const sloYamlForMappingRatioTimeslices = `
apiVersion: openslo.com/v1
kind: SLO
metadata:
  name: test-slo
spec:
  budgetingMethod: Timeslices
  indicator:
    spec:
      ratioMetric:
        good:
          metricSource:
            type: Prometheus
            spec:
              query: 'http_server_request_duration_seconds_count{service_name="checkout",http_response_status_code!~"5.."}'
        total:
          metricSource:
            type: Prometheus
            spec:
              query: 'http_server_request_duration_seconds_count{service_name="checkout"}'
  objectives:
    - displayName: 99% good minutes
      target: 0.99
      timeSliceWindow: 1m
      timeSliceTarget: 0.95
`

const sloYamlForMappingThresholdOccurrences = `
apiVersion: openslo.com/v1
kind: SLO
metadata:
  name: test-slo
spec:
  budgetingMethod: Occurrences
  indicator:
    spec:
      thresholdMetric:
        metricSource:
          type: Prometheus
          spec:
            query: 'histogram_quantile(0.95, sum by (le) (rate(http_server_request_duration_seconds_bucket{service_name="checkout"}[1m])))'
  objectives:
    - displayName: p95 latency below 500ms
      target: 0.99
      op: lt
      value: 0.5
`

const sloYamlForMappingThreshold = `
apiVersion: openslo.com/v1
kind: SLO
metadata:
  name: test-slo
spec:
  budgetingMethod: Timeslices
  indicator:
    spec:
      thresholdMetric:
        metricSource:
          type: Prometheus
          spec:
            query: 'histogram_quantile(0.95, sum by (le) (rate(http_server_request_duration_seconds_bucket{service_name="checkout"}[1m])))'
  objectives:
    - displayName: p95 latency below 500ms
      target: 0.99
      op: lt
      value: 0.5
      timeSliceWindow: 1m
      timeSliceTarget: 1
`

// makeInstalledSloCrdLookForeign strips the marker label from the CRD envtest installed, and restores it when the
// spec ends. The labels are cloned first, because the delete would otherwise mutate the map the restore puts back.
func makeInstalledSloCrdLookForeign(ctx context.Context) {
	crd := &apiextensionsv1.CustomResourceDefinition{}
	Expect(k8sClient.Get(ctx, client.ObjectKey{Name: sloCrdQualifiedName}, crd)).To(Succeed())
	Expect(crd.Labels).To(HaveKeyWithValue(sloManagedByLabel, "true"))
	originalLabels := maps.Clone(crd.Labels)

	DeferCleanup(
		func() {
			restored := &apiextensionsv1.CustomResourceDefinition{}
			Expect(k8sClient.Get(ctx, client.ObjectKey{Name: sloCrdQualifiedName}, restored)).To(Succeed())
			restored.Labels = originalLabels
			Expect(k8sClient.Update(ctx, restored)).To(Succeed())
		},
	)

	delete(crd.Labels, sloManagedByLabel)
	Expect(k8sClient.Update(ctx, crd)).To(Succeed())
}

// erroringCrdClient fails every Get with a fixed error. It stands in for the cache-backed client that
// SetupWithManager would use before the manager has started, whose reads fail with "the cache is not started".
type erroringCrdClient struct {
	client.Client
	err error
}

func (c erroringCrdClient) Get(
	context.Context,
	client.ObjectKey,
	client.Object,
	...client.GetOption,
) error {
	return c.err
}

func expectSLOPutRequest(clusterId string, expectedPath string) {
	gock.New(ApiEndpointTest).
		Put(expectedPath).
		MatchHeader("Authorization", AuthorizationHeaderTest).
		MatchParam("dataset", DatasetCustomTest).
		Times(1).
		Reply(200).
		JSON(sloPutResponse(clusterId, sloOriginPattern, DatasetCustomTest))
}

func sloPutResponse(clusterId string, originPattern string, dataset string) map[string]any {
	return map[string]any{
		"metadata": map[string]any{
			"labels": map[string]any{
				"dash0.com/id":      sloId,
				"dash0.com/origin":  fmt.Sprintf(originPattern, clusterId),
				"dash0.com/dataset": dataset,
			},
		},
	}
}

func recordSLORequestAnnotations(sentAnnotations *map[string]string) gock.MatchFunc {
	return func(req *http.Request, _ *gock.Request) (bool, error) {
		body := struct {
			Metadata struct {
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
		}{}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return false, err
		}
		*sentAnnotations = body.Metadata.Annotations
		return true, nil
	}
}

func expectSLODeleteRequest(expectedPath string) {
	gock.New(ApiEndpointTest).
		Delete(expectedPath).
		MatchHeader("Authorization", AuthorizationHeaderTest).
		MatchParam("dataset", DatasetCustomTest).
		Times(1).
		Reply(http.StatusOK)
}

func createSLOResource() *openslov1.SLO {
	return &openslov1.SLO{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "openslo.com/v1",
			Kind:       "SLO",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      sloName,
			Namespace: TestNamespaceName,
			Annotations: map[string]string{
				"dash0.com/display-name": "Checkout availability",
				"dash0.com/enabled":      "true",
			},
		},
		Spec: openslov1.SLOSpec{
			Description:     "99 percent of checkout HTTP requests succeed over a rolling 28-day window.",
			Service:         "checkout",
			BudgetingMethod: "Occurrences",
			TimeWindow: []openslov1.SLOTimeWindow{
				{
					Duration:  "28d",
					IsRolling: true,
				},
			},
			Indicator: openslov1.SLOIndicator{
				Metadata: &openslov1.SLOIndicatorMetadata{
					Name: "checkout-success-ratio",
				},
				Spec: openslov1.SLOIndicatorSpec{
					RatioMetric: &openslov1.SLORatioMetric{
						Counter: ptr.To(true),
						Good: prometheusMetricSource(
							`http_server_request_duration_seconds_count{service_name="checkout",http_response_status_code!~"5.."}`,
						),
						Total: prometheusMetricSource(
							`http_server_request_duration_seconds_count{service_name="checkout"}`,
						),
					},
				},
			},
			Objectives: []openslov1.SLOObjective{
				{
					DisplayName: "99% availability",
					Target:      ptr.To(float32(0.99)),
				},
			},
		},
	}
}

func createThresholdSLOResource() *openslov1.SLO {
	sloResource := createSLOResource()
	sloResource.Spec.Description = "The p95 latency of checkout HTTP requests stays below 500ms in 99 percent of all minutes."
	sloResource.Spec.BudgetingMethod = "Timeslices"
	sloResource.Spec.Indicator = openslov1.SLOIndicator{
		Metadata: &openslov1.SLOIndicatorMetadata{
			Name: "checkout-p95-latency",
		},
		Spec: openslov1.SLOIndicatorSpec{
			ThresholdMetric: thresholdMetric(sloCheckoutLatencyQuery),
		},
	}
	sloResource.Spec.Objectives = []openslov1.SLOObjective{
		{
			DisplayName: "p95 latency below 500ms",
			Target:      ptr.To(float32(0.99)),
			Op:          "lt",
			Value:       ptr.To(float32(0.5)),
		},
	}
	return sloResource
}

func createThresholdOccurrencesSLOResource() *openslov1.SLO {
	sloResource := createThresholdSLOResource()
	sloResource.Spec.Description = "The p95 latency of checkout HTTP requests stays below 500ms in 99 percent of checks."
	sloResource.Spec.BudgetingMethod = "Occurrences"
	return sloResource
}

func createRatioTimeslicesSLOResource() *openslov1.SLO {
	sloResource := createSLOResource()
	sloResource.Spec.Description = "At least 95 percent of checkout HTTP requests succeed in 99 percent of all minutes."
	sloResource.Spec.BudgetingMethod = "Timeslices"
	sloResource.Spec.Objectives = []openslov1.SLOObjective{
		{
			DisplayName:     "99% good minutes",
			Target:          ptr.To(float32(0.99)),
			TimeSliceTarget: ptr.To(float32(0.95)),
		},
	}
	return sloResource
}

func sloWithObjectiveField(sloResource *openslov1.SLO, field string, value any) *unstructured.Unstructured {
	GinkgoHelper()
	unstructuredSLO, err := structToMap(sloResource)
	Expect(err).ToNot(HaveOccurred())
	objectives, _, err := unstructured.NestedSlice(unstructuredSLO.Object, "spec", "objectives")
	Expect(err).ToNot(HaveOccurred())
	objectives[0].(map[string]any)[field] = value
	Expect(unstructured.SetNestedSlice(unstructuredSLO.Object, objectives, "spec", "objectives")).To(Succeed())
	return unstructuredSLO
}

func prometheusMetricSource(query string) *openslov1.SLOMetricSourceWrapper {
	return &openslov1.SLOMetricSourceWrapper{
		MetricSource: openslov1.SLOMetricSource{
			Type: "Prometheus",
			Spec: openslov1.SLOMetricSourceSpec{
				Query: query,
			},
		},
	}
}

func thresholdMetric(query string) *openslov1.SLOThresholdMetric {
	return &openslov1.SLOThresholdMetric{
		MetricSource: prometheusMetricSource(query).MetricSource,
	}
}

func mapSLOYamlToApiBody(sloReconciler *SLOReconciler, sloYaml string, logger logd.Logger) map[string]any {
	GinkgoHelper()
	slo := map[string]any{}
	Expect(yaml.Unmarshal([]byte(sloYaml), &slo)).To(Succeed())
	apiConfig := ApiConfig{
		Endpoint: ApiEndpointTest,
		Dataset:  DatasetCustomTest,
		Token:    AuthorizationTokenTest,
	}
	preconditionValidationResult := &preconditionValidationResult{
		k8sName:      sloName,
		k8sNamespace: TestNamespaceName,
		resource:     slo,
		validatedApiConfigs: []ValidatedApiConfigAndToken{
			*NewValidatedApiConfigAndToken(apiConfig.Endpoint, apiConfig.Dataset, apiConfig.Token),
		},
	}
	resourceToRequestsResult := sloReconciler.MapResourceToApiCalls(
		preconditionValidationResult,
		apiConfig,
		upsertAction,
		logger,
	)
	Expect(resourceToRequestsResult.TotalProcessed()).To(Equal(1))
	Expect(resourceToRequestsResult.ValidationIssues).To(BeNil())
	Expect(resourceToRequestsResult.SynchronizationErrors).To(BeNil())
	Expect(resourceToRequestsResult.ApiRequests).To(HaveLen(1))

	apiRequest := resourceToRequestsResult.ApiRequests[0]
	Expect(apiRequest.ItemName).To(Equal(sloName))
	Expect(apiRequest.ApiClientCall).ToNot(BeNil())
	Expect(apiRequest.ApiClientCall.Method).To(Equal(http.MethodPut))
	sloDefinition, err := mapToSLODefinition(slo)
	Expect(err).ToNot(HaveOccurred())
	body, err := json.Marshal(sloDefinition)
	Expect(err).ToNot(HaveOccurred())
	resultingSLO := map[string]any{}
	Expect(json.Unmarshal(body, &resultingSLO)).To(Succeed())
	return resultingSLO
}

func deleteSLOResourceIfItExists(
	ctx context.Context,
	k8sClient client.Client,
	namespace string,
	name string,
) {
	slo := &openslov1.SLO{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
	}
	err := k8sClient.Delete(
		ctx, slo, &client.DeleteOptions{
			GracePeriodSeconds: new(int64),
		},
	)
	if err != nil && !apierrors.IsNotFound(err) {
		Expect(err).NotTo(HaveOccurred())
	}
}

func verifySLOHasNoSynchronizationStatus(
	ctx context.Context,
	k8sClient client.Client,
) {
	Eventually(
		func(g Gomega) {
			slo := &openslov1.SLO{}
			err := k8sClient.Get(
				ctx, types.NamespacedName{
					Namespace: TestNamespaceName,
					Name:      sloName,
				}, slo,
			)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(string(slo.Status.SynchronizationStatus)).To(Equal(""))
			g.Expect(slo.Status.ValidationIssues).To(BeNil())
			g.Expect(slo.Status.SynchronizationResults).To(HaveLen(0))
		},
	).Should(Succeed())
}

func verifySLOSynchronizationStatus(
	ctx context.Context,
	k8sClient client.Client,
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
			slo := &openslov1.SLO{}
			err := k8sClient.Get(
				ctx, types.NamespacedName{
					Namespace: TestNamespaceName,
					Name:      sloName,
				}, slo,
			)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(slo.Status.SynchronizationStatus).To(Equal(expectedStatus))
			g.Expect(slo.Status.ObservedGeneration).To(Equal(slo.Generation))
			g.Expect(slo.Status.SynchronizedAt.Time).To(BeTemporally(">=", testStartedAt.Add(-1*time.Second)))
			g.Expect(slo.Status.SynchronizedAt.Time).To(BeTemporally("<=", time.Now()))
			g.Expect(slo.Status.ValidationIssues).To(BeNil())

			g.Expect(slo.Status.SynchronizationResults).To(HaveLen(1))
			syncResultPerEndpointAndDataset := slo.Status.SynchronizationResults[0]
			g.Expect(syncResultPerEndpointAndDataset.Dash0ApiEndpoint).To(Equal(expectedApiEndpoint))
			g.Expect(syncResultPerEndpointAndDataset.Dash0Dataset).To(Equal(expectedDataset))
			g.Expect(syncResultPerEndpointAndDataset.Dash0Id).To(Equal(expectedId))
			g.Expect(syncResultPerEndpointAndDataset.Dash0Origin).To(Equal(expectedOrigin))
			g.Expect(syncResultPerEndpointAndDataset.SynchronizationError).To(ContainSubstring(expectedError))
		},
	).Should(Succeed())
}
