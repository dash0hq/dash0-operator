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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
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
			testClient := testConfig.client()
			reconciler := NewViewReconciler(
				testClient,
				testClient,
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

			writeOwnedResourceStatus(ctx, reconciler, resource, skippedSynchronization, logger)
			status := readStatus(resource)
			Expect(status["synchronizationStatus"]).To(
				Equal(string(dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized)))
			Expect(status).NotTo(HaveKey("synchronizedAt"))
			Expect(status["synchronizationResults"]).To(BeEmpty())

			writeOwnedResourceStatus(ctx, reconciler, resource, successfulSynchronization, logger)
			status = readStatus(resource)
			Expect(status["synchronizationStatus"]).To(
				Equal(string(dash0common.Dash0ApiResourceSynchronizationStatusSuccessful)))
			Expect(status).NotTo(HaveKey("synchronizationSkippedReason"))
			Expect(status["synchronizationResults"]).To(HaveLen(1))
			synchronizedAt := status["synchronizedAt"]
			Expect(synchronizedAt).NotTo(BeNil())
			resultsOfFirstSynchronization := status["synchronizationResults"]

			writeOwnedResourceStatus(ctx, reconciler, resource, skippedSynchronization, logger)
			status = readStatus(resource)
			Expect(status["synchronizationStatus"]).To(
				Equal(string(dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized)))
			Expect(status["synchronizationSkippedReason"]).To(
				Equal("There is no Dash0 monitoring resource in namespace test."))
			Expect(status["synchronizedAt"]).To(Equal(synchronizedAt))
			Expect(status["synchronizationResults"]).To(Equal(resultsOfFirstSynchronization))
			Expect(status["observedGeneration"]).To(Equal(resource.GetGeneration()))

			writeOwnedResourceStatus(ctx, reconciler, resource, successfulSynchronization, logger)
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
				return NewSLOReconciler(k8sClient, k8sClient, clusterId, sloLeaderElectionAware, testApiClientPool())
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

var _ = Describe("Writing the status of an owned resource after a conflict", func() {
	ctx := context.Background()
	logger := logd.FromContext(ctx)
	const viewName = "conflicting-view"
	const reconciledGeneration = int64(2)

	realResult := synchronizationResults{
		resultsPerApiConfig: []synchronizationResultPerApiConfig{
			{
				apiConfig: ApiConfig{Endpoint: ApiEndpointStandardizedTest, Dataset: DatasetCustomTest},
				successfullySynchronized: []SuccessfulSynchronizationResult{
					{ItemName: viewName, Labels: Dash0ApiObjectLabels{Id: "our-id", Origin: "origin"}},
				},
				resourceToRequestsResult: &ResourceToRequestsResult{},
			},
		},
	}
	skippedResult := synchronizationResults{notSynchronizedReason: "our reason"}

	// concurrentWrite changes the view in the cluster between the read and the write of the status.
	type concurrentWrite func(ctx context.Context, underlyingClient client.Client, view *dash0v1alpha1.Dash0View)

	writeConcurrentStatus := func(
		synchronizationStatus dash0common.Dash0ApiResourceSynchronizationStatus,
		observedGeneration int64,
		skippedReason string,
	) concurrentWrite {
		return func(ctx context.Context, underlyingClient client.Client, view *dash0v1alpha1.Dash0View) {
			view.Status.SynchronizationStatus = synchronizationStatus
			view.Status.ObservedGeneration = observedGeneration
			view.Status.SynchronizationSkippedReason = skippedReason
			view.Status.SynchronizationResults = []dash0v1alpha1.Dash0ViewSynchronizationResultPerEndpointAndDataset{}
			Expect(underlyingClient.Status().Update(ctx, view)).To(Succeed())
		}
	}
	addLabel := func(ctx context.Context, underlyingClient client.Client, view *dash0v1alpha1.Dash0View) {
		view.Labels = map[string]string{"unrelated": "change"}
		Expect(underlyingClient.Update(ctx, view)).To(Succeed())
	}
	changeSpec := func(ctx context.Context, underlyingClient client.Client, view *dash0v1alpha1.Dash0View) {
		view.Spec.Display.Name = "Changed View"
		view.Generation = reconciledGeneration + 1
		Expect(underlyingClient.Update(ctx, view)).To(Succeed())
	}

	type conflictTestConfig struct {
		syncResults                   synchronizationResults
		concurrentWrite               concurrentWrite
		expectedSynchronizationStatus dash0common.Dash0ApiResourceSynchronizationStatus
		expectedObservedGeneration    int64
		expectedSkippedReason         string
		expectedResultIds             []string
	}

	// setUpConflict creates a view and a reconciler whose first status update of the view runs into a conflict because
	// the given concurrent write happens right before it.
	setUpConflict := func(
		write concurrentWrite,
		firstUpdateError func(ctx context.Context, underlyingClient client.Client, view *dash0v1alpha1.Dash0View) error,
	) (*ViewReconciler, *dash0v1alpha1.Dash0View, *int) {
		statusUpdates := 0
		view := createViewResource(TestNamespaceName, viewName)
		view.UID = "uid-of-the-reconciled-view"
		view.Generation = reconciledGeneration
		view.Status.SynchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusFailed
		view.Status.ObservedGeneration = reconciledGeneration - 1
		view.Status.SynchronizationResults = []dash0v1alpha1.Dash0ViewSynchronizationResultPerEndpointAndDataset{}
		fakeClient := fake.NewClientBuilder().
			WithScheme(scheme.Scheme).
			WithObjects(view).
			WithStatusSubresource(&dash0v1alpha1.Dash0View{}).
			WithInterceptorFuncs(interceptor.Funcs{
				SubResourceUpdate: func(
					ctx context.Context,
					underlyingClient client.Client,
					subResourceName string,
					obj client.Object,
					opts ...client.SubResourceUpdateOption,
				) error {
					statusUpdates++
					if statusUpdates == 1 {
						concurrentlyChangedView := &dash0v1alpha1.Dash0View{}
						Expect(underlyingClient.Get(ctx, client.ObjectKeyFromObject(obj), concurrentlyChangedView)).
							To(Succeed())
						if firstUpdateError != nil {
							return firstUpdateError(ctx, underlyingClient, concurrentlyChangedView)
						}
						write(ctx, underlyingClient, concurrentlyChangedView)
					}
					return underlyingClient.SubResource(subResourceName).Update(ctx, obj, opts...)
				},
			}).
			Build()
		reconciler := NewViewReconciler(
			fakeClient,
			fakeClient,
			"cluster-id",
			NewLeaderElectionAwareMock(true),
			recorder,
			testApiClientPool(),
		)
		viewAsRead := &dash0v1alpha1.Dash0View{}
		Expect(fakeClient.Get(ctx, client.ObjectKeyFromObject(view), viewAsRead)).To(Succeed())
		return reconciler, viewAsRead, &statusUpdates
	}

	readView := func(reconciler *ViewReconciler) *dash0v1alpha1.Dash0View {
		view := &dash0v1alpha1.Dash0View{}
		Expect(reconciler.Get(ctx, client.ObjectKey{Namespace: TestNamespaceName, Name: viewName}, view)).To(Succeed())
		return view
	}

	DescribeTable("resolves the conflict", func(testConfig conflictTestConfig) {
		reconciler, viewAsRead, _ := setUpConflict(testConfig.concurrentWrite, nil)

		writeOwnedResourceStatus(ctx, reconciler, viewAsRead, testConfig.syncResults, logger)

		view := readView(reconciler)
		Expect(view.Status.SynchronizationStatus).To(Equal(testConfig.expectedSynchronizationStatus))
		Expect(view.Status.ObservedGeneration).To(Equal(testConfig.expectedObservedGeneration))
		Expect(view.Status.SynchronizationSkippedReason).To(Equal(testConfig.expectedSkippedReason))
		resultIds := make([]string, 0, len(view.Status.SynchronizationResults))
		for _, result := range view.Status.SynchronizationResults {
			resultIds = append(resultIds, result.Dash0Id)
		}
		Expect(resultIds).To(Equal(testConfig.expectedResultIds))
	},
		Entry("a real result wins against a concurrent skipped result of the same generation", conflictTestConfig{
			syncResults: realResult,
			concurrentWrite: writeConcurrentStatus(
				dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized,
				reconciledGeneration,
				"concurrent reason",
			),
			expectedSynchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
			expectedObservedGeneration:    reconciledGeneration,
			expectedResultIds:             []string{"our-id"},
		}),
		Entry("a skipped result yields to a concurrent real result", conflictTestConfig{
			syncResults: skippedResult,
			concurrentWrite: writeConcurrentStatus(
				dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
				reconciledGeneration,
				"",
			),
			expectedSynchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
			expectedObservedGeneration:    reconciledGeneration,
			expectedResultIds:             []string{},
		}),
		Entry("a skipped result wins against a concurrent real result of an older generation", conflictTestConfig{
			syncResults: skippedResult,
			concurrentWrite: writeConcurrentStatus(
				dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
				reconciledGeneration-1,
				"",
			),
			expectedSynchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized,
			expectedObservedGeneration:    reconciledGeneration,
			expectedSkippedReason:         "our reason",
			expectedResultIds:             []string{},
		}),
		Entry("a skipped result yields to a concurrent skipped result of a newer generation", conflictTestConfig{
			syncResults: skippedResult,
			concurrentWrite: writeConcurrentStatus(
				dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized,
				reconciledGeneration+1,
				"concurrent reason",
			),
			expectedSynchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized,
			expectedObservedGeneration:    reconciledGeneration + 1,
			expectedSkippedReason:         "concurrent reason",
			expectedResultIds:             []string{},
		}),
		Entry("a skipped result is written when only the metadata has changed concurrently", conflictTestConfig{
			syncResults:                   skippedResult,
			concurrentWrite:               addLabel,
			expectedSynchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized,
			expectedObservedGeneration:    reconciledGeneration,
			expectedSkippedReason:         "our reason",
			expectedResultIds:             []string{},
		}),
		Entry("a real result yields to a concurrent result of a newer generation", conflictTestConfig{
			syncResults: realResult,
			concurrentWrite: writeConcurrentStatus(
				dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized,
				reconciledGeneration+1,
				"concurrent reason",
			),
			expectedSynchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusNotSynchronized,
			expectedObservedGeneration:    reconciledGeneration + 1,
			expectedSkippedReason:         "concurrent reason",
			expectedResultIds:             []string{},
		}),
		Entry("a real result keeps the reconciled generation when the spec has changed concurrently",
			conflictTestConfig{
				syncResults:                   realResult,
				concurrentWrite:               changeSpec,
				expectedSynchronizationStatus: dash0common.Dash0ApiResourceSynchronizationStatusSuccessful,
				expectedObservedGeneration:    reconciledGeneration,
				expectedResultIds:             []string{"our-id"},
			}),
	)

	It("writes nothing when the resource has been deleted concurrently", func() {
		reconciler, viewAsRead, statusUpdates := setUpConflict(
			nil,
			func(ctx context.Context, underlyingClient client.Client, view *dash0v1alpha1.Dash0View) error {
				Expect(underlyingClient.Delete(ctx, view)).To(Succeed())
				return apierrors.NewConflict(
					schema.GroupResource{Group: "operator.dash0.com", Resource: "dash0views"},
					view.Name,
					errors.New("the object has been modified"),
				)
			},
		)

		writeOwnedResourceStatus(ctx, reconciler, viewAsRead, realResult, logger)

		Expect(*statusUpdates).To(Equal(1))
		err := reconciler.Get(ctx, client.ObjectKey{Namespace: TestNamespaceName, Name: viewName}, viewAsRead)
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	})

	It("writes nothing when the resource has been deleted and recreated concurrently", func() {
		reconciler, viewAsRead, statusUpdates := setUpConflict(
			nil,
			func(ctx context.Context, underlyingClient client.Client, view *dash0v1alpha1.Dash0View) error {
				Expect(underlyingClient.Delete(ctx, view)).To(Succeed())
				recreatedView := createViewResource(TestNamespaceName, viewName)
				recreatedView.UID = "uid-of-the-recreated-view"
				recreatedView.Generation = 1
				Expect(underlyingClient.Create(ctx, recreatedView)).To(Succeed())
				recreatedView.Status.SynchronizationStatus = dash0common.Dash0ApiResourceSynchronizationStatusFailed
				recreatedView.Status.ObservedGeneration = 1
				recreatedView.Status.SynchronizationResults =
					[]dash0v1alpha1.Dash0ViewSynchronizationResultPerEndpointAndDataset{}
				Expect(underlyingClient.Status().Update(ctx, recreatedView)).To(Succeed())
				return apierrors.NewConflict(
					schema.GroupResource{Group: "operator.dash0.com", Resource: "dash0views"},
					view.Name,
					errors.New("Precondition failed: UID in precondition does not match"),
				)
			},
		)

		writeOwnedResourceStatus(ctx, reconciler, viewAsRead, realResult, logger)

		Expect(*statusUpdates).To(Equal(1))
		view := readView(reconciler)
		Expect(string(view.UID)).To(Equal("uid-of-the-recreated-view"))
		Expect(view.Status.SynchronizationStatus).To(Equal(dash0common.Dash0ApiResourceSynchronizationStatusFailed))
		Expect(view.Status.ObservedGeneration).To(Equal(int64(1)))
		Expect(view.Status.SynchronizationResults).To(BeEmpty())
	})

	It("does not retry an update that fails for another reason than a conflict", func() {
		reconciler, viewAsRead, statusUpdates := setUpConflict(
			nil,
			func(context.Context, client.Client, *dash0v1alpha1.Dash0View) error {
				return errors.New("the API server is not available")
			},
		)

		writeOwnedResourceStatus(ctx, reconciler, viewAsRead, realResult, logger)

		Expect(*statusUpdates).To(Equal(1))
		view := readView(reconciler)
		Expect(view.Status.SynchronizationStatus).To(Equal(dash0common.Dash0ApiResourceSynchronizationStatusFailed))
		Expect(view.Status.ObservedGeneration).To(Equal(reconciledGeneration - 1))
	})
})

// recordingOwnedResourceReconciler is a view reconciler that records the synchronization results it is asked to apply
// to the status of a resource, instead of applying them.
type recordingOwnedResourceReconciler struct {
	*ViewReconciler
	writtenObjects []client.Object
	writtenResults []synchronizationResults
}

func newRecordingOwnedResourceReconciler(k8sClient client.Client) *recordingOwnedResourceReconciler {
	return &recordingOwnedResourceReconciler{
		ViewReconciler: NewViewReconciler(
			k8sClient,
			k8sClient,
			"cluster-id",
			NewLeaderElectionAwareMock(true),
			recorder,
			testApiClientPool(),
		),
	}
}

func (r *recordingOwnedResourceReconciler) ApplySynchronizationResultToStatus(
	synchronizedResource client.Object,
	_ int64,
	syncResults synchronizationResults,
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

	It("appends the client's hint to the operator's error message", func() {
		const hint = "the auth token does not start with a known Dash0 prefix"
		err := convertApiClientError(
			fmt.Errorf("wrapped: %w", &dash0apiclient.APIError{
				StatusCode: http.StatusUnauthorized,
				Body:       `{"error":"x"}`,
				Hint:       hint,
			}),
			actionLabel,
			false,
		)
		Expect(err).To(HaveOccurred())
		Expect(httpStatusCodeFromError(err)).To(Equal(http.StatusUnauthorized))
		Expect(err.Error()).To(Equal(fmt.Sprintf(
			`unexpected status code 401 when trying to %s, response body is {"error":"x"}; %s`,
			actionLabel,
			hint,
		)))
	})

	It("maps an invalid auth token to status code 401, which is not retried", func() {
		_, poolErr := testApiClientPool().Get(ApiEndpointStandardizedTest, "dash0_pk_abc123")
		err := convertApiClientError(poolErr, actionLabel, false)
		Expect(err).To(HaveOccurred())
		Expect(httpStatusCodeFromError(err)).To(Equal(http.StatusUnauthorized))
		Expect(isRetryableHttpStatusCode(httpStatusCodeFromError(err))).To(BeFalse())
		Expect(err).To(MatchError(dash0apiclient.ErrPublicAuthToken))
		Expect(err.Error()).To(Equal("unable to " + actionLabel + ": " + dash0apiclient.ErrPublicAuthToken.Error()))
	})

	It("maps a malformed auth token to status code 401, which is not retried", func() {
		_, poolErr := testApiClientPool().Get(ApiEndpointStandardizedTest, "dash0_sk_abc123\n")
		err := convertApiClientError(poolErr, actionLabel, false)
		Expect(err).To(HaveOccurred())
		Expect(httpStatusCodeFromError(err)).To(Equal(http.StatusUnauthorized))
		Expect(isRetryableHttpStatusCode(httpStatusCodeFromError(err))).To(BeFalse())
		Expect(err).To(MatchError(dash0apiclient.ErrInvalidAuthToken))
		Expect(err.Error()).To(HavePrefix("unable to " + actionLabel + ": dash0: invalid auth token: it has leading or trailing whitespace"))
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
