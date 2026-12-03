// SPDX-FileCopyrightText: Copyright 2025 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	. "github.com/dash0hq/dash0-operator/test/util"
)

var _ = Describe("The API Sync", Ordered, func() {

	type cleanUpMetadataTestConfig struct {
		resource map[string]any
		expected map[string]any
	}

	DescribeTable("cleans up resource metadata", func(testConfig cleanUpMetadataTestConfig) {
		cleanUpMetadata(testConfig.resource)
		Expect(testConfig.resource).To(Equal(testConfig.expected))
	},
		Entry("does nothing on empty resource", cleanUpMetadataTestConfig{
			resource: map[string]any{},
			expected: map[string]any{},
		}),

		Entry("removes managedFields", cleanUpMetadataTestConfig{
			resource: map[string]any{
				"metadata": map[string]any{
					"managedFields": []map[string]any{},
					"annotations": map[string]any{
						"dash0.com/folder-path": "/folder",
					},
					"labels": map[string]any{
						"label": "value",
					},
				},
				"spec": map[string]any{
					"key": "value",
				},
			},
			expected: map[string]any{
				"metadata": map[string]any{
					"annotations": map[string]any{
						"dash0.com/folder-path": "/folder",
					},
					"labels": map[string]any{
						"label": "value",
					},
				},
				"spec": map[string]any{
					"key": "value",
				},
			},
		}),

		Entry("removes last-applied-configuration annotation", cleanUpMetadataTestConfig{
			resource: map[string]any{
				"metadata": map[string]any{
					"annotations": map[string]any{
						"kubectl.kubernetes.io/last-applied-configuration": "{}",
						"dash0.com/folder-path":                            "/folder",
					},
					"labels": map[string]any{
						"label": "value",
					},
				},
				"spec": map[string]any{
					"key": "value",
				},
			},
			expected: map[string]any{
				"metadata": map[string]any{
					"annotations": map[string]any{
						"dash0.com/folder-path": "/folder",
					},
					"labels": map[string]any{
						"label": "value",
					},
				},
				"spec": map[string]any{
					"key": "value",
				},
			},
		}),

		Entry("removes dash0.com labels", cleanUpMetadataTestConfig{
			resource: map[string]any{
				"metadata": map[string]any{
					"annotations": map[string]any{
						"dash0.com/folder-path": "/folder",
					},
					"labels": map[string]any{
						"label":             "value",
						"dash0.com/dataset": "default",
						"dash0.com/id":      "14cdf74a-3b1c-48a3-ab6a-b97910853760",
						"dash0.com/source":  "userdefined",
						"dash0.com/version": "1",
					},
				},
				"spec": map[string]any{
					"key": "value",
				},
			},
			expected: map[string]any{
				"metadata": map[string]any{
					"annotations": map[string]any{
						"dash0.com/folder-path": "/folder",
					},
					"labels": map[string]any{
						"label": "value",
					},
				},
				"spec": map[string]any{
					"key": "value",
				},
			},
		}),
	)

	Describe("stripKubernetesOnlyMetadataFields", func() {
		It("removes ObjectMeta fields the Dash0 API does not consume", func() {
			resource := map[string]any{
				"metadata": map[string]any{
					"name":                       "some-name",
					"namespace":                  "some-namespace",
					"resourceVersion":            "12345",
					"uid":                        "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
					"generation":                 int64(3),
					"creationTimestamp":          "2026-07-01T00:00:00Z",
					"deletionTimestamp":          "2026-07-02T00:00:00Z",
					"deletionGracePeriodSeconds": int64(30),
					"ownerReferences": []map[string]any{
						{"apiVersion": "v1", "kind": "Pod", "name": "owner"},
					},
					"finalizers": []string{"dash0.com/finalizer"},
					"selfLink":   "/api/v1/namespaces/some-namespace/objects/some-name",
					"labels": map[string]any{
						"team": "backend",
					},
				},
				"spec": map[string]any{
					"key": "value",
				},
			}

			stripKubernetesOnlyMetadataFields(resource)

			Expect(resource).To(Equal(map[string]any{
				"metadata": map[string]any{
					"name": "some-name",
					"labels": map[string]any{
						"team": "backend",
					},
				},
				"spec": map[string]any{
					"key": "value",
				},
			}))
		})

		It("is a no-op when metadata is missing", func() {
			resource := map[string]any{"spec": map[string]any{"key": "value"}}
			stripKubernetesOnlyMetadataFields(resource)
			Expect(resource).To(Equal(map[string]any{"spec": map[string]any{"key": "value"}}))
		})

		It("is a no-op when metadata is not a map", func() {
			resource := map[string]any{"metadata": "not-a-map"}
			stripKubernetesOnlyMetadataFields(resource)
			Expect(resource).To(Equal(map[string]any{"metadata": "not-a-map"}))
		})
	})

	Describe("resourceSyncStatus", func() {
		It("returns successful when all configs succeed and there are no validation issues", func() {
			results := synchronizationResults{
				alertingRulesTotal: 2,
				resultsPerApiConfig: []synchronizationResultPerApiConfig{
					{
						apiConfig: ApiConfig{Endpoint: "ep1"},
						successfullySynchronized: []SuccessfulSynchronizationResult{
							{ItemName: "item1"},
						},
						resourceToRequestsResult: &ResourceToRequestsResult{},
					},
					{
						apiConfig: ApiConfig{Endpoint: "ep2"},
						successfullySynchronized: []SuccessfulSynchronizationResult{
							{ItemName: "item1"},
						},
						resourceToRequestsResult: &ResourceToRequestsResult{},
					},
				},
			}
			Expect(results.resourceSyncStatus()).To(Equal(
				dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
			))
		})

		It("returns partially-successful when some configs succeed and some have sync errors", func() {
			results := synchronizationResults{
				alertingRulesTotal: 2,
				resultsPerApiConfig: []synchronizationResultPerApiConfig{
					{
						apiConfig: ApiConfig{Endpoint: "ep1"},
						successfullySynchronized: []SuccessfulSynchronizationResult{
							{ItemName: "item1"},
						},
						resourceToRequestsResult: &ResourceToRequestsResult{},
					},
					{
						apiConfig: ApiConfig{Endpoint: "ep2"},
						resourceToRequestsResult: &ResourceToRequestsResult{
							SynchronizationErrors: map[string]string{
								"item1": "connection refused",
							},
						},
					},
				},
			}
			Expect(results.resourceSyncStatus()).To(Equal(
				dash0common.Dash0ApiResourceSynchronizationStatusPartiallySuccessful,
			))
		})

		It("returns partially-successful when some configs succeed but there are validation issues", func() {
			results := synchronizationResults{
				alertingRulesTotal: 2,
				validationIssues: map[string][]string{
					"item2": {"missing field X"},
				},
				resultsPerApiConfig: []synchronizationResultPerApiConfig{
					{
						apiConfig: ApiConfig{Endpoint: "ep1"},
						successfullySynchronized: []SuccessfulSynchronizationResult{
							{ItemName: "item1"},
						},
						resourceToRequestsResult: &ResourceToRequestsResult{},
					},
				},
			}
			Expect(results.resourceSyncStatus()).To(Equal(
				dash0common.Dash0ApiResourceSynchronizationStatusPartiallySuccessful,
			))
		})

		It("returns failed when no configs succeed", func() {
			results := synchronizationResults{
				alertingRulesTotal: 2,
				resultsPerApiConfig: []synchronizationResultPerApiConfig{
					{
						apiConfig: ApiConfig{Endpoint: "ep1"},
						resourceToRequestsResult: &ResourceToRequestsResult{
							SynchronizationErrors: map[string]string{
								"item1": "connection refused",
							},
						},
					},
					{
						apiConfig: ApiConfig{Endpoint: "ep2"},
						resourceToRequestsResult: &ResourceToRequestsResult{
							SynchronizationErrors: map[string]string{
								"item1": "timeout",
							},
						},
					},
				},
			}
			Expect(results.resourceSyncStatus()).To(Equal(
				dash0common.Dash0ApiResourceSynchronizationStatusFailed,
			))
		})
	})

	Describe("writeCommonStatus", func() {
		type commonStatus struct {
			synchronizationStatus dash0common.Dash0ApiResourceSynchronizationStatus
			synchronizedAt        metav1.Time
			observedGeneration    int64
			validationIssues      []string
		}

		previousSynchronizedAt := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
		var status commonStatus
		var pointers ownedResourceCommonStatus

		BeforeEach(func() {
			status = commonStatus{
				synchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
				synchronizedAt:        previousSynchronizedAt,
				observedGeneration:    1,
				validationIssues:      []string{"previous issue"},
			}
			pointers = ownedResourceCommonStatus{
				synchronizationStatus: &status.synchronizationStatus,
				synchronizedAt:        &status.synchronizedAt,
				observedGeneration:    &status.observedGeneration,
				validationIssues:      &status.validationIssues,
			}
		})

		It("writes the result of a synchronization", func() {
			results := synchronizationResults{
				resultsPerApiConfig: []synchronizationResultPerApiConfig{
					{
						apiConfig: ApiConfig{Endpoint: "ep1"},
						successfullySynchronized: []SuccessfulSynchronizationResult{
							{ItemName: "item1"},
						},
						resourceToRequestsResult: &ResourceToRequestsResult{},
					},
				},
			}
			testStartedAt := time.Now()
			results.writeCommonStatus(3, pointers)
			Expect(status.synchronizationStatus).To(Equal(dash0common.Dash0ApiResourceSynchronizationStatusSuccessful))
			Expect(status.observedGeneration).To(Equal(int64(3)))
			Expect(status.synchronizedAt.Time).To(BeTemporally(">=", testStartedAt))
			Expect(status.validationIssues).To(BeNil())
		})
	})
})

var _ = Describe("Writing the synchronization result to an owned resource", Ordered, func() {
	ctx := context.Background()
	logger := logd.FromContext(ctx)
	const clusterId = "cluster-id"
	const resourceName = "status-sequence"

	type statusSequenceTestConfig struct {
		reconciler func() OwnedResourceReconciler
		resource   func() client.Object
	}

	successfulSynchronization := synchronizationResults{
		resultsPerApiConfig: []synchronizationResultPerApiConfig{
			{
				apiConfig: ApiConfig{Endpoint: ApiEndpointStandardizedTest, Dataset: DatasetCustomTest},
				successfullySynchronized: []SuccessfulSynchronizationResult{
					{ItemName: resourceName, Labels: Dash0ApiObjectLabels{Id: "id", Origin: "origin"}},
				},
				resourceToRequestsResult: &ResourceToRequestsResult{},
			},
		},
	}

	readStatus := func(resource client.Object) map[string]any {
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(resource), resource)).To(Succeed())
		unstructuredResource, err := runtime.DefaultUnstructuredConverter.ToUnstructured(resource)
		Expect(err).NotTo(HaveOccurred())
		status, _, _ := unstructured.NestedMap(unstructuredResource, "status")
		return status
	}

	BeforeAll(func() {
		EnsureTestNamespaceExists(ctx, k8sClient)
	})

	DescribeTable("writes the result and the observed generation to the status",
		func(testConfig statusSequenceTestConfig) {
			reconciler := testConfig.reconciler()
			resource := testConfig.resource()
			Expect(k8sClient.Create(ctx, resource)).To(Succeed())
			DeferCleanup(func() {
				Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, resource))).To(Succeed())
			})

			writeOwnedResourceStatus(ctx, reconciler, resource, successfulSynchronization, logger)
			status := readStatus(resource)
			Expect(status["synchronizationStatus"]).To(
				Equal(string(dash0common.Dash0ApiResourceSynchronizationStatusSuccessful)))
			Expect(status["synchronizedAt"]).NotTo(BeNil())
			Expect(status["synchronizationResults"]).To(HaveLen(1))
			Expect(status["observedGeneration"]).To(Equal(resource.GetGeneration()))
		},
		Entry("generative AI evaluation", statusSequenceTestConfig{
			reconciler: func() OwnedResourceReconciler {
				return NewGenerativeAiEvaluationReconciler(
					k8sClient,
					clusterId,
					generativeAiEvaluationLeaderElectionAware,
					testApiClientPool(),
				)
			},
			resource: func() client.Object {
				resource := createGenerativeAiEvaluationResource()
				resource.Name = resourceName
				return resource
			},
		}),
		Entry("notification channel", statusSequenceTestConfig{
			reconciler: func() OwnedResourceReconciler { return createNotificationChannelReconciler(clusterId) },
			resource: func() client.Object {
				return createNotificationChannelResource(TestNamespaceName, resourceName)
			},
		}),
		Entry("sampling rule", statusSequenceTestConfig{
			reconciler: func() OwnedResourceReconciler { return createSamplingRuleReconciler(clusterId) },
			resource:   func() client.Object { return createSamplingRuleResource(TestNamespaceName, resourceName) },
		}),
		Entry("signal to metrics", statusSequenceTestConfig{
			reconciler: func() OwnedResourceReconciler { return createSignalToMetricsReconciler(clusterId) },
			resource:   func() client.Object { return createSignalToMetricsResource(TestNamespaceName, resourceName) },
		}),
		Entry("SLO", statusSequenceTestConfig{
			reconciler: func() OwnedResourceReconciler {
				return NewSLOReconciler(k8sClient, clusterId, sloLeaderElectionAware, testApiClientPool())
			},
			resource: func() client.Object {
				resource := createSLOResource()
				resource.Name = resourceName
				return resource
			},
		}),
		Entry("spam filter", statusSequenceTestConfig{
			reconciler: func() OwnedResourceReconciler { return createSpamFilterReconciler(clusterId) },
			resource:   func() client.Object { return createSpamFilterResource(TestNamespaceName, resourceName) },
		}),
		Entry("synthetic check", statusSequenceTestConfig{
			reconciler: func() OwnedResourceReconciler { return createSyntheticCheckReconciler(clusterId) },
			resource:   func() client.Object { return createSyntheticCheckResource(TestNamespaceName, resourceName) },
		}),
		Entry("team", statusSequenceTestConfig{
			reconciler: func() OwnedResourceReconciler { return createTeamReconciler(clusterId) },
			resource:   func() client.Object { return createTeamResource(TestNamespaceName, resourceName) },
		}),
		Entry("telemetry transformation rule", statusSequenceTestConfig{
			reconciler: func() OwnedResourceReconciler {
				return NewTelemetryTransformationRuleReconciler(
					k8sClient,
					clusterId,
					NewLeaderElectionAwareMock(true),
					testApiClientPool(),
				)
			},
			resource: func() client.Object {
				resource := telemetryTransformationRuleSchemaFixture()
				resource.GenerateName = ""
				resource.Name = resourceName
				return resource
			},
		}),
		Entry("time series aggregation", statusSequenceTestConfig{
			reconciler: func() OwnedResourceReconciler { return createTimeSeriesAggregationReconciler(clusterId) },
			resource: func() client.Object {
				return createTimeSeriesAggregationResource(TestNamespaceName, resourceName)
			},
		}),
		Entry("view", statusSequenceTestConfig{
			reconciler: func() OwnedResourceReconciler { return createViewReconciler(clusterId) },
			resource:   func() client.Object { return createViewResource(TestNamespaceName, resourceName) },
		}),
	)
})

var _ = Describe("Converting API client errors", func() {
	const actionLabel = "synchronize the view \"v\": PUT https://api.dash0.com/api/views/o?dataset=d"

	It("treats 404 for a delete as success", func() {
		err := convertApiClientError(&dash0apiclient.APIError{StatusCode: http.StatusNotFound}, actionLabel, true)
		Expect(err).ToNot(HaveOccurred())
	})

	DescribeTable("keeps the status code and renders the operator's error message",
		func(statusCode int, isDelete bool) {
			err := convertApiClientError(
				&dash0apiclient.APIError{StatusCode: statusCode, Body: `{"error":"x"}`},
				actionLabel,
				isDelete,
			)
			Expect(err).To(HaveOccurred())
			Expect(httpStatusCodeFromError(err)).To(Equal(statusCode))
			Expect(err.Error()).To(Equal(fmt.Sprintf(
				`unexpected status code %d when trying to %s, response body is {"error":"x"}`,
				statusCode,
				actionLabel,
			)))
		},
		Entry("404 for a put", http.StatusNotFound, false),
		Entry("400", http.StatusBadRequest, false),
		Entry("429", http.StatusTooManyRequests, false),
		Entry("503", http.StatusServiceUnavailable, false),
		Entry("500 for a delete", http.StatusInternalServerError, true),
	)

	It("maps an invalid auth token to status code 401, which is not retried", func() {
		_, poolErr := testApiClientPool().Get(ApiEndpointStandardizedTest, "not-a-dash0-token")
		err := convertApiClientError(poolErr, actionLabel, false)
		Expect(err).To(HaveOccurred())
		Expect(httpStatusCodeFromError(err)).To(Equal(http.StatusUnauthorized))
		Expect(isRetryableHttpStatusCode(httpStatusCodeFromError(err))).To(BeFalse())
		Expect(err.Error()).To(Equal(
			"unable to " + actionLabel + `: the Dash0 auth token is invalid, it must start with "auth_" or "dash0_at_"`,
		))
	})

	It("maps errors without an HTTP response to status code 0", func() {
		transportErr := errors.New("connection refused")
		err := convertApiClientError(transportErr, actionLabel, false)
		Expect(err).To(HaveOccurred())
		Expect(httpStatusCodeFromError(err)).To(Equal(0))
		Expect(errors.Is(err, transportErr)).To(BeTrue())
		Expect(isRetryableHttpStatusCode(httpStatusCodeFromError(err))).To(BeTrue())
	})
})

var _ = Describe("The dataset in the origin", func() {
	DescribeTable("is the path-unescaped form of the query-escaped dataset",
		func(dataset string) {
			expected, err := url.PathUnescape(url.QueryEscape(dataset))
			Expect(err).ToNot(HaveOccurred())
			Expect(datasetInOrigin(dataset)).To(Equal(expected))
		},
		Entry("plain dataset", "default"),
		Entry("dataset with a space", "my dataset"),
		Entry("dataset with a slash", "a/b"),
		Entry("dataset with a percent sign", "100%"),
		Entry("dataset with non-ASCII and reserved characters", "ä+ö&x=y;z,?#"),
	)
})
