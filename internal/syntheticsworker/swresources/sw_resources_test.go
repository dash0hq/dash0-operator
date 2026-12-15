// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package swresources

import (
	"context"
	"errors"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var (
	syntheticsWorkerAuthToken = "synthetics-worker-auth-token"

	syntheticsWorkerTestResource = &corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{
			Kind:       "ConfigMap",
			APIVersion: "v1",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-config-map",
			Namespace: OperatorNamespace,
			Labels: map[string]string{
				"label": "value",
			},
		},
		Data: map[string]string{
			"key": "value",
		},
	}
)

var _ = Describe("IsNonBlockingError", func() {
	forbidden := apierrors.NewForbidden(
		schema.GroupResource{Group: "apps", Resource: "deployments"},
		"dash0-operator-synthetics-worker",
		errors.New("deployments.apps is forbidden"),
	)

	DescribeTable(
		"reports whether a reconcile error must not cause a reconcile retry",
		func(err error, expectedNonBlocking bool) {
			Expect(IsNonBlockingError(err)).To(Equal(expectedNonBlocking))
		},
		Entry("a misconfiguration", ErrNoAuthorizationToken, true),
		Entry("the API server rejecting the deployment", forbidden, true),
		// The error travels through the resource manager, so the check has to survive wrapping.
		Entry("a wrapped rejection", fmt.Errorf("cannot create the deployment: %w", forbidden), true),
		Entry("any other error", errors.New("connection refused"), false),
	)
})

var _ = Describe("The synthetics-worker resource manager", Ordered, func() {
	ctx := context.Background()
	logger := logd.FromContext(ctx)

	var manager *SyntheticsWorkerResourceManager

	BeforeAll(func() {
		EnsureOperatorNamespaceExists(ctx, k8sClient)
	})

	BeforeEach(func() {
		manager = newSyntheticsWorkerResourceManager()
	})

	AfterEach(func() {
		_, err := manager.DeleteResources(ctx, logger)
		Expect(err).ToNot(HaveOccurred())
		Eventually(func(g Gomega) {
			verifyNoSyntheticsWorkerResourcesExist(ctx, g)
		}, 500*time.Millisecond, 20*time.Millisecond).Should(Succeed())
		Expect(k8sClient.DeleteAllOf(ctx, &corev1.ConfigMap{}, client.InNamespace(OperatorNamespace))).To(Succeed())
	})

	Context("when dealing with individual resources", func() {
		It("should create a single resource", func() {
			isNew, isChanged, err := manager.createOrUpdateResource(ctx, syntheticsWorkerTestResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeTrue())
			Expect(isChanged).To(BeFalse())
			verifyConfigMap(ctx, syntheticsWorkerTestResource)
		})

		It("should update a single object", func() {
			_, _, err := manager.createOrUpdateResource(ctx, syntheticsWorkerTestResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())

			updated := syntheticsWorkerTestResource.DeepCopy()
			updated.Data["key"] = "updated value"
			isNew, isChanged, err := manager.createOrUpdateResource(ctx, updated, logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeFalse())
			Expect(isChanged).To(BeTrue())
			verifyConfigMap(ctx, updated)
		})

		It("should report that nothing has changed for a single object", func() {
			_, _, err := manager.createOrUpdateResource(ctx, syntheticsWorkerTestResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())

			isNew, isChanged, err := manager.createOrUpdateResource(ctx, syntheticsWorkerTestResource.DeepCopy(), logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeFalse())
			Expect(isChanged).To(BeFalse())
			verifyConfigMap(ctx, syntheticsWorkerTestResource)
		})

		It("should retry an update that conflicts with a concurrent modification", func() {
			_, _, err := manager.createOrUpdateResource(ctx, syntheticsWorkerTestResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())

			conflictingClient := &ConflictOnFirstUpdateClient{Client: k8sClient}
			managerWithConflicts := NewSyntheticsWorkerResourceManager(
				conflictingClient,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				manager.syntheticsWorkerConfig,
			)

			updated := syntheticsWorkerTestResource.DeepCopy()
			updated.Data["key"] = "value after a conflict"
			isNew, isChanged, err := managerWithConflicts.createOrUpdateResource(ctx, updated, logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeFalse())
			Expect(isChanged).To(BeTrue())
			Expect(conflictingClient.UpdateCalls).To(Equal(2), "expected exactly one retry after the conflict")
			verifyConfigMap(ctx, updated)
		})
	})

	Context("when creating all synthetics-worker resources", func() {
		It("should create the service account and deployment", func() {
			results, err := manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			created, updated := aggregateResults(results)
			Expect(created).To(BeTrue())
			Expect(updated).To(BeFalse())
			Expect(results).To(HaveLen(1))
			// envtest does not run a Deployment controller, so no replica ever becomes ready.
			Expect(results[0].DesiredReplicas).To(Equal(int32(1)))
			Expect(results[0].ReadyReplicas).To(Equal(int32(0)))

			verifySyntheticsWorkerResourcesExist(ctx)
		})

		It("should make the operator manager deployment the owner of all resources and add the ArgoCD annotations", func() {
			_, err := manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())

			for _, object := range []client.Object{
				&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
					Name:      ServiceAccountName(testNamePrefix),
					Namespace: OperatorNamespace,
				}},
				&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
					Name:      DeploymentName(testNamePrefix, testLocationID),
					Namespace: OperatorNamespace,
				}},
			} {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
				ownerReferences := object.GetOwnerReferences()
				Expect(ownerReferences).To(HaveLen(1))
				Expect(ownerReferences[0].Kind).To(Equal("Deployment"))
				Expect(ownerReferences[0].UID).To(Equal(OperatorManagerDeployment.UID))
				Expect(ownerReferences[0].Controller).To(BeNil())
				Expect(*ownerReferences[0].BlockOwnerDeletion).To(BeTrue())
				annotations := object.GetAnnotations()
				Expect(annotations).To(HaveKeyWithValue("argocd.argoproj.io/sync-options", "Prune=false"))
				Expect(annotations).To(HaveKeyWithValue("argocd.argoproj.io/compare-options", "IgnoreExtraneous"))
			}
		})

		It("creates one deployment per instance and one shared service account, and does not let one instance's "+
			"misconfiguration block the others", func() {
			resource := DefaultOperatorConfigurationResource()
			brokenToken := ""
			resource.Spec.SyntheticsWorker = dash0v1alpha1.SyntheticsWorker{
				Instances: []dash0v1alpha1.SyntheticsWorkerInstance{
					{LocationID: "location-a", Authorization: &dash0common.Authorization{Token: &syntheticsWorkerAuthToken}},
					{LocationID: "location-b", Authorization: &dash0common.Authorization{Token: &brokenToken}},
				},
			}

			results, err := manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(results).To(HaveLen(2))

			var okResult, brokenResult InstanceResult
			for _, result := range results {
				switch result.LocationID {
				case "location-a":
					okResult = result
				case "location-b":
					brokenResult = result
				}
			}
			Expect(okResult.Err).ToNot(HaveOccurred())
			Expect(okResult.Created).To(BeTrue())
			Expect(errors.Is(brokenResult.Err, ErrNoAuthorizationToken)).To(BeTrue())

			VerifyResourceExists(ctx, k8sClient, OperatorNamespace, ServiceAccountName(testNamePrefix), &corev1.ServiceAccount{})
			VerifyResourceExists(ctx, k8sClient, OperatorNamespace, DeploymentName(testNamePrefix, "location-a"), &appsv1.Deployment{})
			Expect(k8sClient.Get(
				ctx,
				client.ObjectKey{Name: DeploymentName(testNamePrefix, "location-b"), Namespace: OperatorNamespace},
				&appsv1.Deployment{},
			)).To(MatchError(ContainSubstring("not found")))
		})

		It("deletes the resources of an instance that has been removed from the instance list", func() {
			resource := DefaultOperatorConfigurationResource()
			resource.Spec.SyntheticsWorker = dash0v1alpha1.SyntheticsWorker{
				Instances: []dash0v1alpha1.SyntheticsWorkerInstance{
					{LocationID: "location-a", Authorization: &dash0common.Authorization{Token: &syntheticsWorkerAuthToken}},
					{LocationID: "location-b", Authorization: &dash0common.Authorization{Token: &syntheticsWorkerAuthToken}},
				},
			}
			_, err := manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)
			Expect(err).ToNot(HaveOccurred())
			VerifyResourceExists(ctx, k8sClient, OperatorNamespace, DeploymentName(testNamePrefix, "location-b"), &appsv1.Deployment{})

			resource.Spec.SyntheticsWorker.Instances = resource.Spec.SyntheticsWorker.Instances[:1]
			_, err = manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)
			Expect(err).ToNot(HaveOccurred())

			VerifyResourceExists(ctx, k8sClient, OperatorNamespace, DeploymentName(testNamePrefix, "location-a"), &appsv1.Deployment{})
			VerifyResourceExists(ctx, k8sClient, OperatorNamespace, ServiceAccountName(testNamePrefix), &corev1.ServiceAccount{})
			Expect(k8sClient.Get(
				ctx,
				client.ObjectKey{Name: DeploymentName(testNamePrefix, "location-b"), Namespace: OperatorNamespace},
				&appsv1.Deployment{},
			)).To(MatchError(ContainSubstring("not found")))
		})

		It("deletes the shared service account when the last instance has been removed", func() {
			resource := operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken)
			_, err := manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)
			Expect(err).ToNot(HaveOccurred())
			verifySyntheticsWorkerResourcesExist(ctx)

			resource.Spec.SyntheticsWorker.Instances = nil
			_, err = manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)
			Expect(err).ToNot(HaveOccurred())

			verifySyntheticsWorkerResourcesDoNotExist(ctx, Default, testLocationID)
		})

		It("moves an existing instance to the shared service account and deletes its own service account", func() {
			// Operator versions before the shared service account created one service account per instance, named
			// <prefix>-synthetics-worker-<locationId>-sa.
			legacyServiceAccount := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
				Name:      testNamePrefix + "-synthetics-worker-" + testLocationID + "-sa",
				Namespace: OperatorNamespace,
				Labels:    labels(testLocationID),
			}}
			Expect(k8sClient.Create(ctx, legacyServiceAccount)).To(Succeed())

			_, err := manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())

			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(legacyServiceAccount), &corev1.ServiceAccount{})).
				To(MatchError(ContainSubstring("not found")))
			deployment := &appsv1.Deployment{}
			Expect(k8sClient.Get(
				ctx,
				client.ObjectKey{Name: DeploymentName(testNamePrefix, testLocationID), Namespace: OperatorNamespace},
				deployment,
			)).To(Succeed())
			Expect(deployment.Spec.Template.Spec.ServiceAccountName).To(Equal(ServiceAccountName(testNamePrefix)))
		})
	})

	Context("when an instance fails during the move to the shared service account", func() {
		It("keeps the old service accounts until a pass in which every instance succeeds", func() {
			legacyServiceAccount := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
				Name:      testNamePrefix + "-synthetics-worker-location-b-sa",
				Namespace: OperatorNamespace,
				Labels:    labels("location-b"),
			}}
			Expect(k8sClient.Create(ctx, legacyServiceAccount)).To(Succeed())
			resource := DefaultOperatorConfigurationResource()
			resource.Spec.SyntheticsWorker = dash0v1alpha1.SyntheticsWorker{
				Instances: []dash0v1alpha1.SyntheticsWorkerInstance{
					{LocationID: "location-a", Authorization: &dash0common.Authorization{Token: &syntheticsWorkerAuthToken}},
					{LocationID: "location-b", Authorization: &dash0common.Authorization{Token: &syntheticsWorkerAuthToken}},
				},
			}
			failingManager := NewSyntheticsWorkerResourceManager(
				&createErrInjectingClient{
					Client:         k8sClient,
					failCreateName: DeploymentName(testNamePrefix, "location-b"),
				},
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				manager.syntheticsWorkerConfig,
			)

			_, err := failingManager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)

			Expect(err).To(HaveOccurred())
			VerifyResourceExists(ctx, k8sClient, OperatorNamespace, legacyServiceAccount.Name, &corev1.ServiceAccount{})

			_, err = manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(legacyServiceAccount), &corev1.ServiceAccount{})).
				To(MatchError(ContainSubstring("not found")))

			resource.Spec.SyntheticsWorker.Instances = nil
			_, err = manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)
			Expect(err).ToNot(HaveOccurred())
		})
	})

	Context("when the Dash0OperatorConfiguration resource is missing", func() {
		It("aborts and returns an error", func() {
			results, err := manager.CreateOrUpdateSyntheticsWorkerResources(ctx, nil, logger)

			Expect(err).To(HaveOccurred())
			Expect(errors.Is(err, ErrMisconfigured)).To(BeTrue())
			Expect(results).To(BeEmpty())
		})
	})

	Context("when resolving the authorization for the synthetics-worker workload", func() {
		It("passes a literal token via the DASH0_SYNTHETICS_WORKER_AUTH_TOKEN environment variable", func() {
			results, err := manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			created, _ := aggregateResults(results)
			Expect(created).To(BeTrue())

			container := getDeployedSyntheticsWorkerContainer(ctx)
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: authTokenEnvVarName, Value: syntheticsWorkerAuthToken}))
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: headersEnvVarName, Value: "authorization=Bearer $(DASH0_SYNTHETICS_WORKER_AUTH_TOKEN)"}))
		})

		It("resolves a secret ref into the DASH0_SYNTHETICS_WORKER_AUTH_TOKEN environment variable", func() {
			resource := DefaultOperatorConfigurationResource()
			resource.Spec.SyntheticsWorker = dash0v1alpha1.SyntheticsWorker{
				Instances: []dash0v1alpha1.SyntheticsWorkerInstance{
					{
						LocationID: testLocationID,
						Authorization: &dash0common.Authorization{
							SecretRef: &dash0common.SecretRef{
								Name: "dash0-synthetics-worker-authorization-secret",
								Key:  "token",
							},
						},
					},
				},
			}
			results, err := manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)
			Expect(err).ToNot(HaveOccurred())
			created, _ := aggregateResults(results)
			Expect(created).To(BeTrue())

			container := getDeployedSyntheticsWorkerContainer(ctx)
			tokenEnvVar := util.GetEnvVar(&container, authTokenEnvVarName)
			Expect(tokenEnvVar).ToNot(BeNil())
			Expect(tokenEnvVar.Value).To(BeEmpty())
			Expect(tokenEnvVar.ValueFrom).ToNot(BeNil())
			Expect(tokenEnvVar.ValueFrom.SecretKeyRef).ToNot(BeNil())
			Expect(tokenEnvVar.ValueFrom.SecretKeyRef.Name).To(Equal("dash0-synthetics-worker-authorization-secret"))
			Expect(tokenEnvVar.ValueFrom.SecretKeyRef.Key).To(Equal("token"))
		})

		It("reports the instance as misconfigured, without a top-level error, when no authorization token is available", func() {
			resource := DefaultOperatorConfigurationResource()
			resource.Spec.SyntheticsWorker = dash0v1alpha1.SyntheticsWorker{
				Instances: []dash0v1alpha1.SyntheticsWorkerInstance{{LocationID: testLocationID}},
			}

			results, err := manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(results).To(HaveLen(1))
			Expect(errors.Is(results[0].Err, ErrMisconfigured)).To(BeTrue())
			Expect(errors.Is(results[0].Err, ErrNoAuthorizationToken)).To(BeTrue())
			Expect(results[0].Created).To(BeFalse())
			verifySyntheticsWorkerDeploymentDoesNotExist(ctx, Default, testLocationID)
		})
	})

	Context("when self-monitoring is enabled in the Dash0OperatorConfiguration resource", func() {
		It("sets the environment variables of the OTel SDK on the deployed container", func() {
			results, err := manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			created, _ := aggregateResults(results)
			Expect(created).To(BeTrue())

			container := getDeployedSyntheticsWorkerContainer(ctx)
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: "SELF_MONITORING_AUTH_TOKEN", Value: AuthorizationTokenTest}))
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: "OTEL_EXPORTER_OTLP_ENDPOINT", Value: EndpointDash0WithProtocolTest}))
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: "OTEL_EXPORTER_OTLP_PROTOCOL", Value: "grpc"}))
		})

		It("omits the environment variables of the OTel SDK when there is no operator configuration resource for "+
			"self-monitoring purposes", func() {
			resource := operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken)
			resource.Spec.Export = nil
			resource.Spec.Exports = nil
			results, err := manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)
			Expect(err).ToNot(HaveOccurred())
			created, _ := aggregateResults(results)
			Expect(created).To(BeTrue())

			container := getDeployedSyntheticsWorkerContainer(ctx)
			for _, envVar := range container.Env {
				Expect(envVar.Name).ToNot(HavePrefix("OTEL_"))
			}
		})
	})

	Context("when synthetics-worker resources have been modified externally", func() {
		It("should reconcile the resources back into the desired state", func() {
			results, err := manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			created, _ := aggregateResults(results)
			Expect(created).To(BeTrue())

			deployment := &appsv1.Deployment{}
			Expect(k8sClient.Get(
				ctx,
				client.ObjectKey{Name: DeploymentName(testNamePrefix, testLocationID), Namespace: OperatorNamespace},
				deployment,
			)).To(Succeed())
			var changedReplicas int32 = 5
			deployment.Spec.Replicas = &changedReplicas
			Expect(k8sClient.Update(ctx, deployment)).To(Succeed())

			results, err = manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			created, updated := aggregateResults(results)
			Expect(created).To(BeFalse())
			Expect(updated).To(BeTrue())

			reconciled := &appsv1.Deployment{}
			Expect(k8sClient.Get(
				ctx,
				client.ObjectKey{Name: DeploymentName(testNamePrefix, testLocationID), Namespace: OperatorNamespace},
				reconciled,
			)).To(Succeed())
			Expect(*reconciled.Spec.Replicas).To(Equal(int32(1)))
		})
	})

	Context("when GKE Autopilot has adjusted a synthetics-worker deployment's resources", func() {
		It("should not revert the adjustment, but still apply changed resource settings", func() {
			results, err := manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			created, _ := aggregateResults(results)
			Expect(created).To(BeTrue())

			deployment := &appsv1.Deployment{}
			Expect(k8sClient.Get(
				ctx,
				client.ObjectKey{Name: DeploymentName(testNamePrefix, testLocationID), Namespace: OperatorNamespace},
				deployment,
			)).To(Succeed())
			SimulateGkeAutopilotResourceAdjustment(deployment, &deployment.Spec.Template.Spec)
			Expect(k8sClient.Update(ctx, deployment)).To(Succeed())

			results, err = manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			_, updated := aggregateResults(results)
			Expect(updated).To(BeFalse())

			reconciled := &appsv1.Deployment{}
			Expect(k8sClient.Get(
				ctx,
				client.ObjectKey{Name: DeploymentName(testNamePrefix, testLocationID), Namespace: OperatorNamespace},
				reconciled,
			)).To(Succeed())
			Expect(reconciled.Spec.Template.Spec).To(Equal(deployment.Spec.Template.Spec))
		})
	})

	Context("when the operator is switched to GKE Autopilot", func() {
		It("should add the allowlist match label to the pod template of an existing deployment, keeping its selector",
			func() {
				_, err := manager.CreateOrUpdateSyntheticsWorkerResources(
					ctx,
					operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
					logger,
				)
				Expect(err).ToNot(HaveOccurred())
				key := client.ObjectKey{Name: DeploymentName(testNamePrefix, testLocationID), Namespace: OperatorNamespace}
				before := &appsv1.Deployment{}
				Expect(k8sClient.Get(ctx, key, before)).To(Succeed())
				Expect(before.Spec.Template.Labels).ToNot(HaveKey("cloud.google.com/matching-allowlist"))

				manager.syntheticsWorkerConfig.IsGkeAutopilot = true
				results, err := manager.CreateOrUpdateSyntheticsWorkerResources(
					ctx,
					operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
					logger,
				)
				Expect(err).ToNot(HaveOccurred())
				Expect(results).To(HaveLen(1))
				Expect(results[0].Err).ToNot(HaveOccurred())
				Expect(results[0].Updated).To(BeTrue())

				after := &appsv1.Deployment{}
				Expect(k8sClient.Get(ctx, key, after)).To(Succeed())
				Expect(after.Spec.Template.Labels).To(
					HaveKeyWithValue("cloud.google.com/matching-allowlist", "dash0-synthetics-worker-v1.0.5"))
				Expect(after.Spec.Selector).To(Equal(before.Spec.Selector))
			})
	})

	Context("when a synthetics-worker deployment has been restarted via kubectl rollout restart", func() {
		It("should keep the restart annotation, also when reconciling other changes", func() {
			createOrUpdate := func() (bool, bool) {
				results, err := manager.CreateOrUpdateSyntheticsWorkerResources(
					ctx,
					operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
					logger,
				)
				Expect(err).ToNot(HaveOccurred())
				return aggregateResults(results)
			}
			getDeployment := func() *appsv1.Deployment {
				GinkgoHelper()
				deployment := &appsv1.Deployment{}
				Expect(k8sClient.Get(
					ctx,
					client.ObjectKey{Name: DeploymentName(testNamePrefix, testLocationID), Namespace: OperatorNamespace},
					deployment,
				)).To(Succeed())
				return deployment
			}

			created, _ := createOrUpdate()
			Expect(created).To(BeTrue())

			deployment := getDeployment()
			SimulateKubectlRolloutRestart(&deployment.Spec.Template)
			Expect(k8sClient.Update(ctx, deployment)).To(Succeed())

			_, updated := createOrUpdate()
			Expect(updated).To(BeFalse())
			Expect(getDeployment().Spec.Template.Annotations).To(
				HaveKeyWithValue(KubectlRestartedAtAnnotationTest, KubectlRestartedAtTest))

			deployment = getDeployment()
			var changedReplicas int32 = 5
			deployment.Spec.Replicas = &changedReplicas
			Expect(k8sClient.Update(ctx, deployment)).To(Succeed())

			_, updated = createOrUpdate()
			Expect(updated).To(BeTrue())
			reconciled := getDeployment()
			Expect(*reconciled.Spec.Replicas).To(Equal(int32(1)))
			Expect(reconciled.Spec.Template.Annotations).To(
				HaveKeyWithValue(KubectlRestartedAtAnnotationTest, KubectlRestartedAtTest))
		})
	})

	Context("when all synthetics-worker resources are up to date", func() {
		It("should report that nothing has changed", func() {
			results, err := manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			created, updated := aggregateResults(results)
			Expect(created).To(BeTrue())
			Expect(updated).To(BeFalse())

			results, err = manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			created, updated = aggregateResults(results)
			Expect(created).To(BeFalse())
			Expect(updated).To(BeFalse())

			verifySyntheticsWorkerResourcesExist(ctx)
		})
	})

	Context("when deleting orphaned resources partially fails", func() {
		It("still deletes the resources it can, and joins the failures into the returned error", func() {
			resource := DefaultOperatorConfigurationResource()
			resource.Spec.SyntheticsWorker = dash0v1alpha1.SyntheticsWorker{
				Instances: []dash0v1alpha1.SyntheticsWorkerInstance{
					{LocationID: "location-a", Authorization: &dash0common.Authorization{Token: &syntheticsWorkerAuthToken}},
					{LocationID: "location-b", Authorization: &dash0common.Authorization{Token: &syntheticsWorkerAuthToken}},
				},
			}
			_, err := manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)
			Expect(err).ToNot(HaveOccurred())

			failingManager := NewSyntheticsWorkerResourceManager(
				&deleteErrInjectingClient{
					Client:         k8sClient,
					failDeleteName: DeploymentName(testNamePrefix, "location-b"),
				},
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				manager.syntheticsWorkerConfig,
			)
			resource.Spec.SyntheticsWorker.Instances = nil

			_, err = failingManager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)

			Expect(err).To(HaveOccurred())
			verifySyntheticsWorkerDeploymentDoesNotExist(ctx, Default, "location-a")
			VerifyResourceExists(
				ctx, k8sClient, OperatorNamespace, DeploymentName(testNamePrefix, "location-b"), &appsv1.Deployment{})

			resource.Spec.SyntheticsWorker.Instances = nil
			_, err = manager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)
			Expect(err).ToNot(HaveOccurred())
		})
	})

	Context("when a per-instance error is transient", func() {
		It("propagates it as the feature-wide error so the reconcile is retried, without blocking other instances",
			func() {
				failingManager := NewSyntheticsWorkerResourceManager(
					&createErrInjectingClient{
						Client:         k8sClient,
						failCreateName: DeploymentName(testNamePrefix, "location-b"),
					},
					k8sClient.Scheme(),
					OperatorManagerDeployment,
					util.SyntheticsWorkerConfig{
						Images: util.Images{
							SyntheticsWorkerImage:           testImage,
							SyntheticsWorkerImagePullPolicy: corev1.PullAlways,
						},
						OperatorNamespace: OperatorNamespace,
						NamePrefix:        testNamePrefix,
						ServerAddress:     SyntheticsWorkerServerAddress,
						DevelopmentMode:   true,
					},
				)

				resource := DefaultOperatorConfigurationResource()
				resource.Spec.SyntheticsWorker = dash0v1alpha1.SyntheticsWorker{
					Instances: []dash0v1alpha1.SyntheticsWorkerInstance{
						{LocationID: "location-a", Authorization: &dash0common.Authorization{Token: &syntheticsWorkerAuthToken}},
						{LocationID: "location-b", Authorization: &dash0common.Authorization{Token: &syntheticsWorkerAuthToken}},
					},
				}

				results, err := failingManager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)

				Expect(err).To(HaveOccurred())
				Expect(errors.Is(err, ErrMisconfigured)).To(BeFalse())

				var okResult, brokenResult InstanceResult
				for _, result := range results {
					switch result.LocationID {
					case "location-a":
						okResult = result
					case "location-b":
						brokenResult = result
					}
				}
				Expect(okResult.Err).ToNot(HaveOccurred())
				Expect(okResult.Created).To(BeTrue())
				Expect(brokenResult.Err).To(HaveOccurred())
				VerifyResourceExists(
					ctx, k8sClient, OperatorNamespace, DeploymentName(testNamePrefix, "location-a"), &appsv1.Deployment{})
			})
	})

	Context("when the shared service account cannot be written", func() {
		It("reports the error for every instance and deploys none of them", func() {
			failingManager := NewSyntheticsWorkerResourceManager(
				&createErrInjectingClient{
					Client:         k8sClient,
					failCreateName: ServiceAccountName(testNamePrefix),
				},
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				manager.syntheticsWorkerConfig,
			)
			resource := DefaultOperatorConfigurationResource()
			resource.Spec.SyntheticsWorker = dash0v1alpha1.SyntheticsWorker{
				Instances: []dash0v1alpha1.SyntheticsWorkerInstance{
					{LocationID: "location-a", Authorization: &dash0common.Authorization{Token: &syntheticsWorkerAuthToken}},
					{LocationID: "location-b", Authorization: &dash0common.Authorization{Token: &syntheticsWorkerAuthToken}},
				},
			}

			results, err := failingManager.CreateOrUpdateSyntheticsWorkerResources(ctx, resource, logger)

			Expect(apierrors.IsServiceUnavailable(err)).To(BeTrue())
			Expect(results).To(HaveLen(2))
			for _, result := range results {
				Expect(result.Err).To(MatchError(err))
				verifySyntheticsWorkerDeploymentDoesNotExist(ctx, Default, result.LocationID)
			}
			Expect([]string{results[0].LocationID, results[1].LocationID}).To(Equal([]string{"location-a", "location-b"}))
		})
	})

	Context("when deleting all synthetics-worker resources", func() {
		It("should delete the resources", func() {
			_, err := manager.CreateOrUpdateSyntheticsWorkerResources(
				ctx,
				operatorConfigurationResourceWithSyntheticsWorker(syntheticsWorkerAuthToken),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			verifySyntheticsWorkerResourcesExist(ctx)

			deleted, err := manager.DeleteResources(ctx, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(deleted).To(BeTrue())

			verifySyntheticsWorkerResourcesDoNotExist(ctx, Default, testLocationID)

			// Deletion must be idempotent: deleting again must not error, but must report that nothing was deleted.
			deleted, err = manager.DeleteResources(ctx, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(deleted).To(BeFalse())
		})
	})
})

// aggregateResults folds a slice of InstanceResult into the created/updated summary the pre-multi-instance tests
// asserted on.
func aggregateResults(results []InstanceResult) (created bool, updated bool) {
	for _, result := range results {
		created = created || result.Created
		updated = updated || result.Updated
	}
	return created, updated
}

func newSyntheticsWorkerResourceManager() *SyntheticsWorkerResourceManager {
	return NewSyntheticsWorkerResourceManager(
		k8sClient,
		k8sClient.Scheme(),
		OperatorManagerDeployment,
		util.SyntheticsWorkerConfig{
			Images: util.Images{
				SyntheticsWorkerImage:           testImage,
				SyntheticsWorkerImagePullPolicy: corev1.PullAlways,
			},
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        testNamePrefix,
			ServerAddress:     SyntheticsWorkerServerAddress,
			DevelopmentMode:   true,
		},
	)
}

const testLocationID = "test-location"

// operatorConfigurationResourceWithSyntheticsWorker returns the default operator configuration resource with a single
// spec.syntheticsWorker instance populated with a location ID and the given literal authorization token.
func operatorConfigurationResourceWithSyntheticsWorker(token string) *dash0v1alpha1.Dash0OperatorConfiguration {
	resource := DefaultOperatorConfigurationResource()
	resource.Spec.SyntheticsWorker = dash0v1alpha1.SyntheticsWorker{
		Instances: []dash0v1alpha1.SyntheticsWorkerInstance{
			{LocationID: testLocationID, Authorization: &dash0common.Authorization{Token: &token}},
		},
	}
	return resource
}

func getDeployedSyntheticsWorkerContainer(ctx context.Context) corev1.Container {
	GinkgoHelper()
	deployment := &appsv1.Deployment{}
	Expect(k8sClient.Get(
		ctx,
		client.ObjectKey{Name: DeploymentName(testNamePrefix, testLocationID), Namespace: OperatorNamespace},
		deployment,
	)).To(Succeed())
	Expect(deployment.Spec.Template.Spec.Containers).To(HaveLen(1))
	return deployment.Spec.Template.Spec.Containers[0]
}

func verifySyntheticsWorkerResourcesExist(ctx context.Context) {
	GinkgoHelper()
	VerifyResourceExists(ctx, k8sClient, OperatorNamespace, ServiceAccountName(testNamePrefix), &corev1.ServiceAccount{})
	VerifyResourceExists(ctx, k8sClient, OperatorNamespace, DeploymentName(testNamePrefix, testLocationID), &appsv1.Deployment{})
}

// verifySyntheticsWorkerResourcesDoNotExist checks that neither the instance's deployment nor the shared service
// account exists; use it only when no instance at all is left.
func verifySyntheticsWorkerResourcesDoNotExist(ctx context.Context, g Gomega, locationID string) {
	g.Expect(k8sClient.Get(
		ctx,
		client.ObjectKey{Name: ServiceAccountName(testNamePrefix), Namespace: OperatorNamespace},
		&corev1.ServiceAccount{},
	)).To(MatchError(ContainSubstring("not found")))
	verifySyntheticsWorkerDeploymentDoesNotExist(ctx, g, locationID)
}

func verifySyntheticsWorkerDeploymentDoesNotExist(ctx context.Context, g Gomega, locationID string) {
	g.Expect(k8sClient.Get(
		ctx,
		client.ObjectKey{Name: DeploymentName(testNamePrefix, locationID), Namespace: OperatorNamespace},
		&appsv1.Deployment{},
	)).To(MatchError(ContainSubstring("not found")))
}

// verifyNoSyntheticsWorkerResourcesExist checks, by label rather than by name, that no Deployment or ServiceAccount of
// any synthetics-worker instance remains - used in AfterEach, where the set of instance names a given test used is
// not known generically.
func verifyNoSyntheticsWorkerResourcesExist(ctx context.Context, g Gomega) {
	var deployments appsv1.DeploymentList
	g.Expect(k8sClient.List(ctx, &deployments, client.InNamespace(OperatorNamespace), client.MatchingLabels(FeatureLabelSelector()))).To(Succeed())
	g.Expect(deployments.Items).To(BeEmpty())

	var serviceAccounts corev1.ServiceAccountList
	g.Expect(k8sClient.List(ctx, &serviceAccounts, client.InNamespace(OperatorNamespace), client.MatchingLabels(FeatureLabelSelector()))).To(Succeed())
	g.Expect(serviceAccounts.Items).To(BeEmpty())
}

// createErrInjectingClient fails the Create call for one specific object name, to simulate a transient API error
// (e.g. a timeout or conflict) for a single synthetics-worker instance.
type createErrInjectingClient struct {
	client.Client
	failCreateName string
}

func (c *createErrInjectingClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if obj.GetName() == c.failCreateName {
		return apierrors.NewServiceUnavailable("simulated transient failure")
	}
	return c.Client.Create(ctx, obj, opts...)
}

// deleteErrInjectingClient fails the Delete call for one specific object name, to simulate one orphaned resource
// failing to delete while the others still succeed.
type deleteErrInjectingClient struct {
	client.Client
	failDeleteName string
}

func (c *deleteErrInjectingClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if obj.GetName() == c.failDeleteName {
		return apierrors.NewServiceUnavailable("simulated transient failure")
	}
	return c.Client.Delete(ctx, obj, opts...)
}

func verifyConfigMap(ctx context.Context, testObject *corev1.ConfigMap) {
	GinkgoHelper()
	object := &corev1.ConfigMap{}
	err := k8sClient.Get(ctx, client.ObjectKeyFromObject(testObject), object)
	Expect(err).ToNot(HaveOccurred())
	Expect(object.Name).To(Equal(testObject.Name))
	Expect(object.Namespace).To(Equal(testObject.Namespace))
	Expect(object.Labels).To(Equal(testObject.Labels))
	Expect(object.Data).To(Equal(testObject.Data))
}
