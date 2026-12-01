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
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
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
			synchronizationStatus        dash0common.Dash0ApiResourceSynchronizationStatus
			synchronizedAt               *metav1.Time
			observedGeneration           int64
			synchronizationSkippedReason string
			validationIssues             []string
		}

		previousSynchronizedAt := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
		var status commonStatus
		var pointers ownedResourceCommonStatus

		BeforeEach(func() {
			status = commonStatus{
				synchronizationStatus:        dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
				synchronizedAt:               ptr.To(previousSynchronizedAt),
				observedGeneration:           1,
				synchronizationSkippedReason: "previous reason",
				validationIssues:             []string{"previous issue"},
			}
			pointers = ownedResourceCommonStatus{
				synchronizationStatus:        &status.synchronizationStatus,
				synchronizedAt:               &status.synchronizedAt,
				observedGeneration:           &status.observedGeneration,
				synchronizationSkippedReason: &status.synchronizationSkippedReason,
				validationIssues:             &status.validationIssues,
			}
		})

		It("writes the result of a synchronization and asks to replace the results per endpoint", func() {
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
			Expect(results.writeCommonStatus(3, pointers)).To(BeTrue())
			Expect(status.synchronizationStatus).To(Equal(dash0common.Dash0ApiResourceSynchronizationStatusSuccessful))
			Expect(status.observedGeneration).To(Equal(int64(3)))
			Expect(status.synchronizedAt).NotTo(BeNil())
			Expect(status.synchronizedAt.Time).To(BeTemporally(">=", testStartedAt))
			Expect(status.synchronizationSkippedReason).To(BeEmpty())
			Expect(status.validationIssues).To(BeNil())
		})

		It("writes a skipped synchronization and keeps the results and the time of the last synchronization", func() {
			results := synchronizationResults{notSynchronizedReason: "There is no Dash0 monitoring resource in namespace test."}
			Expect(results.writeCommonStatus(3, pointers)).To(BeFalse())
			Expect(status.synchronizationStatus).To(Equal(dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized))
			Expect(status.observedGeneration).To(Equal(int64(3)))
			Expect(status.synchronizedAt).To(Equal(ptr.To(previousSynchronizedAt)))
			Expect(status.synchronizationSkippedReason).To(
				Equal("There is no Dash0 monitoring resource in namespace test."))
			Expect(status.validationIssues).To(BeNil())
		})

		It("does not set the time of the last synchronization when a resource is skipped before its first sync", func() {
			status.synchronizedAt = nil
			results := synchronizationResults{notSynchronizedReason: "There is no Dash0 monitoring resource in namespace test."}
			Expect(results.writeCommonStatus(1, pointers)).To(BeFalse())
			Expect(status.synchronizationStatus).To(Equal(dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized))
			Expect(status.synchronizedAt).To(BeNil())
		})

		It("writes validation issues of the resource as failed and keeps the results and the time of the last "+
			"synchronization", func() {
			results := synchronizationResults{typeIndependentValidationIssues: []string{"The resource has no spec."}}
			Expect(results.writeCommonStatus(3, pointers)).To(BeFalse())
			Expect(status.synchronizationStatus).To(Equal(dash0common.Dash0ApiResourceSynchronizationStatusFailed))
			Expect(status.observedGeneration).To(Equal(int64(3)))
			Expect(status.synchronizedAt).To(Equal(ptr.To(previousSynchronizedAt)))
			Expect(status.synchronizationSkippedReason).To(BeEmpty())
			Expect(status.validationIssues).To(Equal([]string{"The resource has no spec."}))
		})

		It("reports a skipped synchronization when there is both a reason and a validation issue", func() {
			results := synchronizationResults{
				notSynchronizedReason:           "There is no Dash0 monitoring resource in namespace test.",
				typeIndependentValidationIssues: []string{"The resource has no spec."},
			}
			Expect(results.writeCommonStatus(3, pointers)).To(BeFalse())
			Expect(status.synchronizationStatus).To(Equal(dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized))
			Expect(status.synchronizedAt).To(Equal(ptr.To(previousSynchronizedAt)))
		})
	})

	Describe("writeSkippedSynchronizationResult", func() {
		ctx := context.Background()
		logger := logd.FromContext(ctx)
		var reconciler *recordingOwnedResourceReconciler
		var ownedResource *dash0v1alpha1.Dash0View

		BeforeEach(func() {
			reconciler = newRecordingOwnedResourceReconciler(fake.NewClientBuilder().WithScheme(scheme.Scheme).Build())
			ownedResource = createViewResource(TestNamespaceName, "skipped-view")
		})

		It("writes the reason why the resource has not been synchronized", func() {
			writeSkippedSynchronizationResult(
				ctx,
				reconciler,
				ownedResource,
				&preconditionValidationResult{notSynchronizedReason: "reason"},
				logger,
			)
			Expect(reconciler.writtenResults).To(Equal([]synchronizationResults{{notSynchronizedReason: "reason"}}))
			Expect(reconciler.writtenObjects).To(Equal([]client.Object{ownedResource}))
		})

		It("writes a validation issue of the resource", func() {
			writeSkippedSynchronizationResult(
				ctx,
				reconciler,
				ownedResource,
				&preconditionValidationResult{typeIndependentValidationIssues: []string{"The resource has no spec."}},
				logger,
			)
			Expect(reconciler.writtenResults).To(Equal([]synchronizationResults{
				{typeIndependentValidationIssues: []string{"The resource has no spec."}},
			}))
		})

		It("writes nothing without an owned resource", func() {
			writeSkippedSynchronizationResult(
				ctx,
				reconciler,
				nil,
				&preconditionValidationResult{notSynchronizedReason: "reason"},
				logger,
			)
			Expect(reconciler.writtenResults).To(BeEmpty())
		})

		It("writes nothing for a reconciler of a third-party resource type", func() {
			Expect(func() {
				writeSkippedSynchronizationResult(
					ctx,
					thirdPartyResourceReconcilerStub{},
					ownedResource,
					&preconditionValidationResult{notSynchronizedReason: "reason"},
					logger,
				)
			}).NotTo(Panic())
		})

		type existingStatusTestConfig struct {
			synchronizationStatus dash0common.Dash0ApiResourceSynchronizationStatus
			observedGeneration    int64
			apiConfigUnavailable  bool
			expectStatusWrite     bool
		}

		DescribeTable("handles the existing status of the resource", func(testConfig existingStatusTestConfig) {
			ownedResource.Generation = 2
			ownedResource.Status.SynchronizationStatus = testConfig.synchronizationStatus
			ownedResource.Status.ObservedGeneration = testConfig.observedGeneration

			writeSkippedSynchronizationResult(
				ctx,
				reconciler,
				ownedResource,
				&preconditionValidationResult{
					notSynchronizedReason: "reason",
					apiConfigUnavailable:  testConfig.apiConfigUnavailable,
				},
				logger,
			)

			if testConfig.expectStatusWrite {
				Expect(reconciler.writtenResults).To(Equal([]synchronizationResults{{notSynchronizedReason: "reason"}}))
			} else {
				Expect(reconciler.writtenResults).To(BeEmpty())
			}
		},
			Entry("keeps a successful status of the current generation when no API config is available",
				existingStatusTestConfig{
					synchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
					observedGeneration:    2,
					apiConfigUnavailable:  true,
				}),
			Entry("keeps a partially successful status of the current generation when no API config is available",
				existingStatusTestConfig{
					synchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusPartiallySuccessful,
					observedGeneration:    2,
					apiConfigUnavailable:  true,
				}),
			Entry("keeps a failed status of the current generation when no API config is available",
				existingStatusTestConfig{
					synchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusFailed,
					observedGeneration:    2,
					apiConfigUnavailable:  true,
				}),
			Entry("overwrites a successful status of a previous generation when no API config is available",
				existingStatusTestConfig{
					synchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
					observedGeneration:    1,
					apiConfigUnavailable:  true,
					expectStatusWrite:     true,
				}),
			Entry("overwrites a not-synchronized status of the current generation when no API config is available",
				existingStatusTestConfig{
					synchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized,
					observedGeneration:    2,
					apiConfigUnavailable:  true,
					expectStatusWrite:     true,
				}),
			Entry("overwrites a status of the current generation without a synchronization status when no API "+
				"config is available",
				existingStatusTestConfig{
					observedGeneration:   2,
					apiConfigUnavailable: true,
					expectStatusWrite:    true,
				}),
			Entry("writes a status when there is none and no API config is available",
				existingStatusTestConfig{
					apiConfigUnavailable: true,
					expectStatusWrite:    true,
				}),
			Entry("overwrites a successful status of the current generation for other reasons",
				existingStatusTestConfig{
					synchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
					observedGeneration:    2,
					expectStatusWrite:     true,
				}),
		)
	})

	Describe("synchronizing a resource when a precondition is not met", func() {
		ctx := context.Background()
		logger := logd.FromContext(ctx)
		var reconciler *recordingOwnedResourceReconciler
		var ownedResource *dash0v1alpha1.Dash0View
		var unstructuredResource *unstructured.Unstructured

		BeforeEach(func() {
			reconciler = newRecordingOwnedResourceReconciler(fake.NewClientBuilder().WithScheme(scheme.Scheme).Build())
			ownedResource = createViewResource(TestNamespaceName, "precondition-view")
			var err error
			unstructuredResource, err = structToMap(ownedResource)
			Expect(err).NotTo(HaveOccurred())
		})

		AfterEach(func() {
			apiSyncFailures.delete(newApiSyncResourceKey(reconciler, TestNamespaceName, "precondition-view"))
		})

		It("writes the reason to the status for an upsert", func() {
			synchronizeViaApiAndUpdateStatus(ctx, reconciler, unstructuredResource, ownedResource, upsertAction, logger)
			Expect(reconciler.writtenResults).To(HaveLen(1))
			Expect(reconciler.writtenResults[0].notSynchronizedReason).To(
				Equal("There is no Dash0 monitoring resource in namespace test-namespace."))
		})

		It("does not write a status for a deletion", func() {
			synchronizeViaApiAndUpdateStatus(ctx, reconciler, unstructuredResource, ownedResource, deleteAction, logger)
			Expect(reconciler.writtenResults).To(BeEmpty())
		})
	})

	Describe("validatePreconditionsAndPreprocess", func() {
		ctx := context.Background()
		logger := logd.FromContext(ctx)

		monitoringResourceWithSpec := func(spec dash0v1beta1.Dash0MonitoringSpec) *dash0v1beta1.Dash0Monitoring {
			return &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: MonitoringResourceQualifiedName.Namespace,
					Name:      MonitoringResourceQualifiedName.Name,
				},
				Spec: spec,
			}
		}

		viewWithoutSpec := func() *unstructured.Unstructured {
			return &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "operator.dash0.com/v1alpha1",
				"kind":       "Dash0View",
				"metadata": map[string]any{
					"namespace": TestNamespaceName,
					"name":      "view-without-spec",
				},
			}}
		}

		type preconditionTestConfig struct {
			client                       func() client.Client
			defaultApiConfigs            []ApiConfig
			resource                     func() *unstructured.Unstructured
			expectedReason               string
			expectedValidationIssues     []string
			expectedPreconditionFailure  apiSyncPreconditionFailure
			expectedApiConfigUnavailable bool
		}

		DescribeTable("reports why a resource is not synchronized", func(testConfig preconditionTestConfig) {
			reconciler := NewViewReconciler(
				testConfig.client(),
				"cluster-id",
				NewLeaderElectionAwareMock(true),
				recorder,
				testApiClientPool(),
			)
			reconciler.defaultApiConfigs.Set(testConfig.defaultApiConfigs)
			resource := testConfig.resource
			if resource == nil {
				resource = func() *unstructured.Unstructured {
					unstructuredResource, err := structToMap(createViewResource(TestNamespaceName, "precondition-view"))
					Expect(err).NotTo(HaveOccurred())
					return unstructuredResource
				}
			}

			result := validatePreconditionsAndPreprocess(ctx, reconciler, resource(), logger)

			Expect(result.synchronizeResource).To(BeFalse())
			if testConfig.expectedReason == "" {
				Expect(result.notSynchronizedReason).To(BeEmpty())
			} else {
				Expect(result.notSynchronizedReason).To(ContainSubstring(testConfig.expectedReason))
			}
			Expect(result.typeIndependentValidationIssues).To(Equal(testConfig.expectedValidationIssues))
			Expect(result.preconditionFailure).To(Equal(testConfig.expectedPreconditionFailure))
			Expect(result.apiConfigUnavailable).To(Equal(testConfig.expectedApiConfigUnavailable))
		},
			Entry("when the lookup of the monitoring resource fails", preconditionTestConfig{
				client: func() client.Client {
					return fake.NewClientBuilder().
						WithScheme(scheme.Scheme).
						WithInterceptorFuncs(interceptor.Funcs{
							List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
								return errors.New("list failed")
							},
						}).
						Build()
				},
				defaultApiConfigs: []ApiConfig{apiSyncTestApiConfig},
				expectedReason: "An error occurred when looking up the Dash0 monitoring resource in namespace " +
					"test-namespace: list failed",
				expectedPreconditionFailure: apiSyncPreconditionFailureMonitoringResourceLookup,
			}),
			Entry("when there is no monitoring resource", preconditionTestConfig{
				client: func() client.Client {
					return fake.NewClientBuilder().WithScheme(scheme.Scheme).Build()
				},
				defaultApiConfigs: []ApiConfig{apiSyncTestApiConfig},
				expectedReason:    "There is no Dash0 monitoring resource in namespace test-namespace.",
			}),
			Entry("when the API config of the monitoring resource is not available", preconditionTestConfig{
				client: func() client.Client {
					return fake.NewClientBuilder().
						WithScheme(scheme.Scheme).
						WithObjects(monitoringResourceWithSpec(MonitoringResourceDefaultSpec)).
						Build()
				},
				defaultApiConfigs: []ApiConfig{apiSyncTestApiConfig},
				expectedReason: "The Dash0 API config of the Dash0 monitoring resource in namespace test-namespace " +
					"is not available (yet).",
				expectedPreconditionFailure:  apiSyncPreconditionFailureApiConfigUnavailable,
				expectedApiConfigUnavailable: true,
			}),
			Entry("when the Dash0 export of the monitoring resource has no API endpoint", preconditionTestConfig{
				client: func() client.Client {
					spec := *MonitoringResourceDefaultSpec.DeepCopy()
					spec.Exports[0].Dash0.ApiEndpoint = ""
					return fake.NewClientBuilder().
						WithScheme(scheme.Scheme).
						WithObjects(monitoringResourceWithSpec(spec)).
						Build()
				},
				defaultApiConfigs: []ApiConfig{apiSyncTestApiConfig},
				expectedReason: "The Dash0 monitoring resource in namespace test-namespace has a Dash0 export without " +
					"a Dash0 API endpoint",
			}),
			Entry("when there is no valid API config", preconditionTestConfig{
				client: func() client.Client {
					return fake.NewClientBuilder().
						WithScheme(scheme.Scheme).
						WithObjects(monitoringResourceWithSpec(MonitoringResourceDefaultSpecWithoutExport)).
						Build()
				},
				expectedReason: "No valid Dash0 API config is available, neither in the Dash0 monitoring resource in " +
					"namespace test-namespace nor in the Dash0 operator configuration resource.",
				expectedApiConfigUnavailable: true,
			}),
			Entry("when the resource has no spec", preconditionTestConfig{
				client: func() client.Client {
					return fake.NewClientBuilder().
						WithScheme(scheme.Scheme).
						WithObjects(monitoringResourceWithSpec(MonitoringResourceDefaultSpecWithoutExport)).
						Build()
				},
				defaultApiConfigs:        []ApiConfig{apiSyncTestApiConfig},
				resource:                 viewWithoutSpec,
				expectedValidationIssues: []string{"The resource has no spec."},
			}),
			Entry("when the resource object is empty and there is no default API config", preconditionTestConfig{
				client: func() client.Client {
					return fake.NewClientBuilder().WithScheme(scheme.Scheme).Build()
				},
				resource: func() *unstructured.Unstructured { return &unstructured.Unstructured{} },
				expectedReason: "No valid Dash0 API config is available in the Dash0 operator configuration " +
					"resource.",
				expectedApiConfigUnavailable: true,
			}),
			Entry("when the resource object is empty", preconditionTestConfig{
				client: func() client.Client {
					return fake.NewClientBuilder().WithScheme(scheme.Scheme).Build()
				},
				defaultApiConfigs: []ApiConfig{apiSyncTestApiConfig},
				resource:          func() *unstructured.Unstructured { return &unstructured.Unstructured{} },
				expectedReason:    "The resource object is absent or empty.",
			}),
			Entry("when a resource without namespace has no spec", preconditionTestConfig{
				client: func() client.Client {
					return fake.NewClientBuilder().WithScheme(scheme.Scheme).Build()
				},
				defaultApiConfigs: []ApiConfig{apiSyncTestApiConfig},
				resource: func() *unstructured.Unstructured {
					return &unstructured.Unstructured{Object: map[string]any{
						"metadata": map[string]any{"name": "view-without-namespace"},
					}}
				},
				expectedValidationIssues: []string{"The resource has no spec."},
			}),
		)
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
	skippedSynchronization := synchronizationResults{
		notSynchronizedReason: "There is no Dash0 monitoring resource in namespace test.",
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

	DescribeTable("keeps the results and the time of the last synchronization when the synchronization is skipped",
		func(testConfig statusSequenceTestConfig) {
			reconciler := testConfig.reconciler()
			resource := testConfig.resource()
			Expect(k8sClient.Create(ctx, resource)).To(Succeed())
			DeferCleanup(func() {
				Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, resource))).To(Succeed())
			})

			reconciler.WriteSynchronizationResultToSynchronizedResource(ctx, resource, skippedSynchronization, logger)
			status := readStatus(resource)
			Expect(status["synchronizationStatus"]).To(
				Equal(string(dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized)))
			Expect(status).NotTo(HaveKey("synchronizedAt"))
			Expect(status["synchronizationResults"]).To(BeEmpty())

			reconciler.WriteSynchronizationResultToSynchronizedResource(ctx, resource, successfulSynchronization, logger)
			status = readStatus(resource)
			Expect(status["synchronizationStatus"]).To(
				Equal(string(dash0common.Dash0ApiResourceSynchronizationStatusSuccessful)))
			Expect(status).NotTo(HaveKey("synchronizationSkippedReason"))
			Expect(status["synchronizationResults"]).To(HaveLen(1))
			synchronizedAt := status["synchronizedAt"]
			Expect(synchronizedAt).NotTo(BeNil())
			resultsOfFirstSynchronization := status["synchronizationResults"]

			reconciler.WriteSynchronizationResultToSynchronizedResource(ctx, resource, skippedSynchronization, logger)
			status = readStatus(resource)
			Expect(status["synchronizationStatus"]).To(
				Equal(string(dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized)))
			Expect(status["synchronizationSkippedReason"]).To(
				Equal("There is no Dash0 monitoring resource in namespace test."))
			Expect(status["synchronizedAt"]).To(Equal(synchronizedAt))
			Expect(status["synchronizationResults"]).To(Equal(resultsOfFirstSynchronization))
			Expect(status["observedGeneration"]).To(Equal(resource.GetGeneration()))

			reconciler.WriteSynchronizationResultToSynchronizedResource(ctx, resource, successfulSynchronization, logger)
			status = readStatus(resource)
			Expect(status["synchronizationStatus"]).To(
				Equal(string(dash0common.Dash0ApiResourceSynchronizationStatusSuccessful)))
			Expect(status).NotTo(HaveKey("synchronizationSkippedReason"))
			Expect(status["synchronizedAt"]).NotTo(BeNil())
			Expect(status["synchronizationResults"]).To(HaveLen(1))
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

// recordingOwnedResourceReconciler is a view reconciler that records the synchronization results it is asked to write
// to the status of a resource, instead of writing them.
type recordingOwnedResourceReconciler struct {
	*ViewReconciler
	writtenObjects []client.Object
	writtenResults []synchronizationResults
}

func newRecordingOwnedResourceReconciler(k8sClient client.Client) *recordingOwnedResourceReconciler {
	return &recordingOwnedResourceReconciler{
		ViewReconciler: NewViewReconciler(
			k8sClient,
			"cluster-id",
			NewLeaderElectionAwareMock(true),
			recorder,
			testApiClientPool(),
		),
	}
}

func (r *recordingOwnedResourceReconciler) WriteSynchronizationResultToSynchronizedResource(
	_ context.Context,
	synchronizedResource client.Object,
	syncResults synchronizationResults,
	_ logd.Logger,
) {
	r.writtenObjects = append(r.writtenObjects, synchronizedResource)
	r.writtenResults = append(r.writtenResults, syncResults)
}

// thirdPartyResourceReconcilerStub is an ApiSyncReconciler that does not implement OwnedResourceReconciler. Calling
// any of its methods panics.
type thirdPartyResourceReconcilerStub struct {
	ApiSyncReconciler
}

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

// verifyOwnedResourceIsNotSynchronized verifies that the status of the given resource reports that the current
// generation of the resource has not been synchronized to the Dash0 API, for a reason containing expectedReason. The
// given object only needs to have its namespace and name set; its type determines the resource type.
func verifyOwnedResourceIsNotSynchronized(
	ctx context.Context,
	k8sClient client.Client,
	resource client.Object,
	expectedReason string,
) {
	Eventually(func(g Gomega) {
		g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(resource), resource)).To(Succeed())
		unstructuredResource, err := runtime.DefaultUnstructuredConverter.ToUnstructured(resource)
		g.Expect(err).NotTo(HaveOccurred())
		status, _, _ := unstructured.NestedMap(unstructuredResource, "status")
		g.Expect(status["synchronizationStatus"]).To(
			Equal(string(dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized)))
		g.Expect(status["synchronizationSkippedReason"]).To(ContainSubstring(expectedReason))
		g.Expect(status["observedGeneration"]).To(Equal(resource.GetGeneration()))
	}).Should(Succeed())
}

// verifyOwnedResourceHasNeverBeenSynchronized verifies the same as verifyOwnedResourceIsNotSynchronized, and in
// addition that the status has no time and no results of a previous synchronization.
func verifyOwnedResourceHasNeverBeenSynchronized(
	ctx context.Context,
	k8sClient client.Client,
	resource client.Object,
	expectedReason string,
) {
	verifyOwnedResourceIsNotSynchronized(ctx, k8sClient, resource, expectedReason)
	unstructuredResource, err := runtime.DefaultUnstructuredConverter.ToUnstructured(resource)
	Expect(err).NotTo(HaveOccurred())
	status, _, _ := unstructured.NestedMap(unstructuredResource, "status")
	Expect(status).NotTo(HaveKey("synchronizedAt"))
	Expect(status).NotTo(HaveKey("validationIssues"))
	Expect(status["synchronizationResults"]).To(BeEmpty())
}
