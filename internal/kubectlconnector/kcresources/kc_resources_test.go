// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package kcresources

import (
	"context"
	"errors"
	"time"

	"github.com/cisco-open/k8s-objectmatcher/patch"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var (
	agent0ConnectorAuthToken = "kubectl-connector-auth-token"

	agent0ConnectorTestResource = &corev1.ConfigMap{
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

var _ = Describe("The kubectl connector resource manager", Ordered, func() {
	ctx := context.Background()
	logger := logd.FromContext(ctx)

	var manager *KubectlConnectorResourceManager

	BeforeAll(func() {
		EnsureOperatorNamespaceExists(ctx, k8sClient)
	})

	BeforeEach(func() {
		manager = newAgent0ConnectorResourceManager(dash0common.Authorization{Token: &agent0ConnectorAuthToken})
	})

	AfterEach(func() {
		_, err := manager.DeleteResources(ctx, util.ExtraConfig{}, logger)
		Expect(err).ToNot(HaveOccurred())
		Eventually(func(g Gomega) {
			verifyAgent0ConnectorResourcesDoNotExist(ctx, g)
		}, 500*time.Millisecond, 20*time.Millisecond).Should(Succeed())
		Expect(k8sClient.DeleteAllOf(ctx, &corev1.ConfigMap{}, client.InNamespace(OperatorNamespace))).To(Succeed())
	})

	Context("when dealing with individual resources", func() {
		It("should create a single resource", func() {
			isNew, isChanged, err := manager.createOrUpdateResource(ctx, agent0ConnectorTestResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeTrue())
			Expect(isChanged).To(BeFalse())
			verifyConfigMap(ctx, agent0ConnectorTestResource)
		})

		It("should update a single object", func() {
			err := manager.createResource(ctx, agent0ConnectorTestResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())

			updated := agent0ConnectorTestResource.DeepCopy()
			updated.Data["key"] = "updated value"
			isNew, isChanged, err := manager.createOrUpdateResource(ctx, updated, logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeFalse())
			Expect(isChanged).To(BeTrue())
			verifyConfigMap(ctx, updated)
		})

		It("should report that nothing has changed for a single object", func() {
			err := manager.createResource(ctx, agent0ConnectorTestResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())

			isNew, isChanged, err := manager.createOrUpdateResource(ctx, agent0ConnectorTestResource.DeepCopy(), logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeFalse())
			Expect(isChanged).To(BeFalse())
			verifyConfigMap(ctx, agent0ConnectorTestResource)
		})

		It("should retry an update that conflicts with a concurrent modification", func() {
			err := manager.createResource(ctx, agent0ConnectorTestResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())

			conflictingClient := &ConflictOnFirstUpdateClient{Client: k8sClient}
			managerWithConflicts := NewKubectlConnectorResourceManager(
				conflictingClient,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				manager.kubectlConnectorConfig,
			)

			updated := agent0ConnectorTestResource.DeepCopy()
			updated.Data["key"] = "value after a conflict"
			isNew, isChanged, err := managerWithConflicts.createOrUpdateResource(ctx, updated, logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeFalse())
			Expect(isChanged).To(BeTrue())
			Expect(conflictingClient.UpdateCalls).To(Equal(2), "expected exactly one retry after the conflict")
			verifyConfigMap(ctx, updated)
		})
	})

	Context("when creating all kubectl connector resources", func() {
		It("should create the service account, cluster role, cluster role binding, and deployment", func() {
			created, updated, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())
			Expect(updated).To(BeFalse())

			verifyAgent0ConnectorResourcesExist(ctx)
		})

		It("should make the operator configuration resource the owner of cluster-scoped resources", func() {
			_, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())

			for _, object := range []client.Object{
				&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: ClusterRoleName(testNamePrefix)}},
				&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: ClusterRoleBindingName(testNamePrefix)}},
			} {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
				ownerReferences := object.GetOwnerReferences()
				Expect(ownerReferences).To(HaveLen(1))
				Expect(ownerReferences[0].Kind).To(Equal("Dash0OperatorConfiguration"))
				Expect(ownerReferences[0].UID).To(Equal(OperatorConfigurationResourceUid))
				Expect(ownerReferences[0].Controller).To(BeNil())
				Expect(*ownerReferences[0].BlockOwnerDeletion).To(BeTrue())
			}

			for _, object := range []client.Object{
				&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
					Namespace: OperatorNamespace,
					Name:      ServiceAccountName(testNamePrefix),
				}},
				&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
					Namespace: OperatorNamespace,
					Name:      DeploymentName(testNamePrefix),
				}},
			} {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
				ownerReferences := object.GetOwnerReferences()
				Expect(ownerReferences).To(HaveLen(1))
				Expect(ownerReferences[0].UID).To(Equal(OperatorManagerDeploymentUID))
			}
		})

		It("should add the owner reference to existing cluster-scoped resources that do not have one", func() {
			clusterRoleName := ClusterRoleName(testNamePrefix)
			existingClusterRole := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: clusterRoleName}}
			Expect(patch.DefaultAnnotator.SetLastAppliedAnnotation(existingClusterRole)).To(Succeed())
			Expect(k8sClient.Create(ctx, existingClusterRole)).To(Succeed())

			_, updated, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(updated).To(BeTrue())

			clusterRole := &rbacv1.ClusterRole{}
			Expect(k8sClient.Get(ctx, client.ObjectKey{Name: clusterRoleName}, clusterRole)).To(Succeed())
			Expect(clusterRole.GetOwnerReferences()).To(HaveLen(1))
			Expect(clusterRole.GetOwnerReferences()[0].UID).To(Equal(OperatorConfigurationResourceUid))
		})
	})

	Context("when custom cluster role rules are configured", func() {
		It("grants the custom rules instead of the default rules", func() {
			created, _, err := manager.CreateOrUpdateKubectlConnectorResources(ctx, util.ExtraConfig{
				KubectlConnectorClusterRoleRules: []rbacv1.PolicyRule{
					{
						APIGroups: []string{""},
						Resources: []string{"configmaps", "pods"},
						Verbs:     []string{"get", "list"},
					},
					{
						NonResourceURLs: []string{"*"},
						Verbs:           []string{"get"},
					},
				},
			}, DefaultOperatorConfigurationResourceWithUid(), logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())

			clusterRole := &rbacv1.ClusterRole{}
			Expect(k8sClient.Get(ctx, client.ObjectKey{Name: ClusterRoleName(testNamePrefix)}, clusterRole)).To(Succeed())
			Expect(clusterRole.Rules).To(HaveLen(2))
			Expect(clusterRole.Rules[0].Resources).To(ConsistOf("configmaps", "pods"))
			Expect(clusterRole.Rules[1].NonResourceURLs).To(ConsistOf("*"))
		})

		It("falls back to the default rules when the custom rules are removed again", func() {
			created, _, err := manager.CreateOrUpdateKubectlConnectorResources(ctx, util.ExtraConfig{
				KubectlConnectorClusterRoleRules: []rbacv1.PolicyRule{
					{
						APIGroups: []string{""},
						Resources: []string{"pods"},
						Verbs:     []string{"get", "list"},
					},
				},
			}, DefaultOperatorConfigurationResourceWithUid(), logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())

			// The user removes operator.agent0Connector.clusterRole.rules again, so the Helm chart stops rendering the
			// key and the extra config map arrives without it. The existing cluster role has to be updated back to the
			// default rules rather than keeping the custom ones.
			_, updated, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(updated).To(BeTrue())

			clusterRole := &rbacv1.ClusterRole{}
			Expect(k8sClient.Get(ctx, client.ObjectKey{Name: ClusterRoleName(testNamePrefix)}, clusterRole)).To(Succeed())
			Expect(clusterRole.Rules).To(ConsistOf(defaultKubectlConnectorRbacRules))
		})

		It("aborts and creates nothing when the custom rules are not read-only", func() {
			// The Helm chart rejects such a rule already; this covers an extra config map that has been edited directly.
			created, updated, err := manager.CreateOrUpdateKubectlConnectorResources(ctx, util.ExtraConfig{
				KubectlConnectorClusterRoleRules: []rbacv1.PolicyRule{
					{
						APIGroups: []string{""},
						Resources: []string{"pods"},
						Verbs:     []string{"get", "list", "delete"},
					},
				},
			}, DefaultOperatorConfigurationResourceWithUid(), logger)

			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring(`rules[0]: the verb "delete" is not allowed`))
			Expect(errors.Is(err, ErrMisconfigured)).To(BeTrue())
			Expect(created).To(BeFalse())
			Expect(updated).To(BeFalse())
			verifyAgent0ConnectorResourcesDoNotExist(ctx, Default)
		})

		It("leaves the rules of an existing cluster role untouched when the custom rules are not read-only", func() {
			created, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())

			_, _, err = manager.CreateOrUpdateKubectlConnectorResources(ctx, util.ExtraConfig{
				KubectlConnectorClusterRoleRules: []rbacv1.PolicyRule{
					{
						APIGroups: []string{"*"},
						Resources: []string{"*"},
						Verbs:     []string{"*"},
					},
				},
			}, DefaultOperatorConfigurationResourceWithUid(), logger)
			Expect(err).To(HaveOccurred())

			clusterRole := &rbacv1.ClusterRole{}
			Expect(k8sClient.Get(ctx, client.ObjectKey{Name: ClusterRoleName(testNamePrefix)}, clusterRole)).To(Succeed())
			for _, rule := range clusterRole.Rules {
				Expect(rule.Verbs).ToNot(ContainElement("*"))
			}
		})
	})

	Context("when resolving the authorization for the kubectl connector workload", func() {
		It("passes a literal token as the DASH0_KUBECTL_CONNECTOR_AUTH_TOKEN environment variable", func() {
			created, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())

			container := getDeployedAgent0ConnectorContainer(ctx)
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: authTokenEnvVarName, Value: agent0ConnectorAuthToken}))
		})

		It("resolves a secret ref into the DASH0_KUBECTL_CONNECTOR_AUTH_TOKEN environment variable", func() {
			manager = newAgent0ConnectorResourceManager(dash0common.Authorization{
				SecretRef: &dash0common.SecretRef{
					Name: "dash0-kubectl-connector-authorization-secret",
					Key:  "token",
				},
			})
			created, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())

			container := getDeployedAgent0ConnectorContainer(ctx)
			tokenEnvVar := util.GetEnvVar(&container, authTokenEnvVarName)
			Expect(tokenEnvVar).ToNot(BeNil())
			Expect(tokenEnvVar.Value).To(BeEmpty())
			Expect(tokenEnvVar.ValueFrom).ToNot(BeNil())
			Expect(tokenEnvVar.ValueFrom.SecretKeyRef).ToNot(BeNil())
			Expect(tokenEnvVar.ValueFrom.SecretKeyRef.Name).To(Equal("dash0-kubectl-connector-authorization-secret"))
			Expect(tokenEnvVar.ValueFrom.SecretKeyRef.Key).To(Equal("token"))
		})

		It("aborts and returns an error when no authorization token is available", func() {
			// Authorization is deliberately left unset (neither token nor secretRef).
			manager = newAgent0ConnectorResourceManager(dash0common.Authorization{})

			created, updated, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)

			Expect(err).To(HaveOccurred())
			Expect(errors.Is(err, ErrMisconfigured)).To(BeTrue())
			Expect(created).To(BeFalse())
			Expect(updated).To(BeFalse())
			verifyAgent0ConnectorResourcesDoNotExist(ctx, Default)
		})
	})

	Context("when self-monitoring is enabled in the Dash0OperatorConfiguration resource", func() {
		It("sets the environment variables of the OTel SDK on the deployed container", func() {
			created, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())

			container := getDeployedAgent0ConnectorContainer(ctx)
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: "SELF_MONITORING_AUTH_TOKEN", Value: AuthorizationTokenTest}))
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: "OTEL_EXPORTER_OTLP_ENDPOINT", Value: EndpointDash0WithProtocolTest}))
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: "OTEL_EXPORTER_OTLP_PROTOCOL", Value: "grpc"}))
		})

		It("omits the environment variables of the OTel SDK when there is no operator configuration resource", func() {
			created, _, err := manager.CreateOrUpdateKubectlConnectorResources(ctx, util.ExtraConfig{}, nil, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())

			container := getDeployedAgent0ConnectorContainer(ctx)
			for _, envVar := range container.Env {
				Expect(envVar.Name).ToNot(HavePrefix("OTEL_"))
			}
		})
	})

	Context("when kubectl connector resources have been modified externally", func() {
		It("should reconcile the resources back into the desired state", func() {
			created, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())

			// Change an arbitrary field, then simulate a reconcile cycle and verify the resource is back in its
			// desired state.
			deployment := &appsv1.Deployment{}
			Expect(k8sClient.Get(
				ctx,
				client.ObjectKey{Name: DeploymentName(testNamePrefix), Namespace: OperatorNamespace},
				deployment,
			)).To(Succeed())
			var changedReplicas int32 = 5
			deployment.Spec.Replicas = &changedReplicas
			Expect(k8sClient.Update(ctx, deployment)).To(Succeed())

			created, updated, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeFalse())
			Expect(updated).To(BeTrue())

			reconciled := &appsv1.Deployment{}
			Expect(k8sClient.Get(
				ctx,
				client.ObjectKey{Name: DeploymentName(testNamePrefix), Namespace: OperatorNamespace},
				reconciled,
			)).To(Succeed())
			Expect(*reconciled.Spec.Replicas).To(Equal(int32(1)))
		})
	})

	Context("when the kubectl connector deployment has been restarted via kubectl rollout restart", func() {
		It("should keep the restart annotation, also when reconciling other changes", func() {
			createOrUpdate := func() bool {
				created, updated, err := manager.CreateOrUpdateKubectlConnectorResources(
					ctx,
					util.ExtraConfig{},
					DefaultOperatorConfigurationResourceWithUid(),
					logger,
				)
				Expect(err).ToNot(HaveOccurred())
				Expect(created).To(BeFalse())
				return updated
			}
			getDeployment := func() *appsv1.Deployment {
				GinkgoHelper()
				deployment := &appsv1.Deployment{}
				Expect(k8sClient.Get(
					ctx,
					client.ObjectKey{Name: DeploymentName(testNamePrefix), Namespace: OperatorNamespace},
					deployment,
				)).To(Succeed())
				return deployment
			}

			created, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())

			deployment := getDeployment()
			SimulateKubectlRolloutRestart(&deployment.Spec.Template)
			Expect(k8sClient.Update(ctx, deployment)).To(Succeed())

			Expect(createOrUpdate()).To(BeFalse())
			Expect(getDeployment().Spec.Template.Annotations).To(
				HaveKeyWithValue(KubectlRestartedAtAnnotationTest, KubectlRestartedAtTest))

			deployment = getDeployment()
			var changedReplicas int32 = 5
			deployment.Spec.Replicas = &changedReplicas
			Expect(k8sClient.Update(ctx, deployment)).To(Succeed())

			Expect(createOrUpdate()).To(BeTrue())
			reconciled := getDeployment()
			Expect(*reconciled.Spec.Replicas).To(Equal(int32(1)))
			Expect(reconciled.Spec.Template.Annotations).To(
				HaveKeyWithValue(KubectlRestartedAtAnnotationTest, KubectlRestartedAtTest))
		})
	})

	Context("when kubectl connector resources have been deleted externally", func() {
		It("should re-create the resources", func() {
			created, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())

			serviceAccount := &corev1.ServiceAccount{}
			Expect(k8sClient.Get(
				ctx,
				client.ObjectKey{Name: ServiceAccountName(testNamePrefix), Namespace: OperatorNamespace},
				serviceAccount,
			)).To(Succeed())
			Expect(k8sClient.Delete(ctx, serviceAccount)).To(Succeed())

			created, _, err = manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())

			VerifyResourceExists(
				ctx,
				k8sClient,
				OperatorNamespace,
				ServiceAccountName(testNamePrefix),
				&corev1.ServiceAccount{},
			)
		})
	})

	Context("when all kubectl connector resources are up to date", func() {
		It("should report that nothing has changed", func() {
			created, updated, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeTrue())
			Expect(updated).To(BeFalse())

			created, updated, err = manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(created).To(BeFalse())
			Expect(updated).To(BeFalse())

			verifyAgent0ConnectorResourcesExist(ctx)
		})
	})

	Context("when resources with the former name agent0-connector exist", func() {
		AfterEach(func() {
			deleteLegacyResourcesInTest(ctx)
		})

		It("deletes the legacy deployment first and creates the new deployment only once it is gone", func() {
			createLegacyResources(ctx, legacyLabels())

			_, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx, util.ExtraConfig{}, DefaultOperatorConfigurationResourceWithUid(), logger)
			Expect(err).ToNot(HaveOccurred())

			// envtest has no garbage collector, so the legacy deployment stays in the foreground deletion state, like a
			// deployment whose pods are still terminating.
			legacyDeployment := &appsv1.Deployment{}
			Expect(k8sClient.Get(ctx, legacyKey(LegacyDeploymentName(testNamePrefix)),
				legacyDeployment)).To(Succeed())
			Expect(legacyDeployment.DeletionTimestamp).ToNot(BeNil())
			Expect(legacyDeployment.Finalizers).To(ContainElement(metav1.FinalizerDeleteDependents))
			Expect(k8sClient.Get(ctx, legacyKey(DeploymentName(testNamePrefix)),
				&appsv1.Deployment{})).To(MatchError(ContainSubstring("not found")))
			// The terminating pod of the legacy deployment might still use its service account and RBAC resources.
			VerifyResourceExists(ctx, k8sClient, OperatorNamespace, LegacyServiceAccountName(testNamePrefix),
				&corev1.ServiceAccount{})
			VerifyResourceExists(ctx, k8sClient, "", LegacyClusterRoleName(testNamePrefix), &rbacv1.ClusterRole{})
			VerifyResourceExists(ctx, k8sClient, "", LegacyClusterRoleBindingName(testNamePrefix),
				&rbacv1.ClusterRoleBinding{})

			completeForegroundDeletion(ctx, legacyDeployment)

			_, _, err = manager.CreateOrUpdateKubectlConnectorResources(
				ctx, util.ExtraConfig{}, DefaultOperatorConfigurationResourceWithUid(), logger)
			Expect(err).ToNot(HaveOccurred())
			verifyAgent0ConnectorResourcesExist(ctx)
			verifyLegacyResourcesDoNotExist(ctx)
		})

		It("leaves resources with the legacy names alone that the operator has not created", func() {
			createLegacyResources(ctx, map[string]string{"app": "something-else"})

			_, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx, util.ExtraConfig{}, DefaultOperatorConfigurationResourceWithUid(), logger)
			Expect(err).ToNot(HaveOccurred())

			verifyAgent0ConnectorResourcesExist(ctx)
			legacyDeployment := &appsv1.Deployment{}
			Expect(k8sClient.Get(ctx, legacyKey(LegacyDeploymentName(testNamePrefix)),
				legacyDeployment)).To(Succeed())
			Expect(legacyDeployment.DeletionTimestamp).To(BeNil())
			VerifyResourceExists(ctx, k8sClient, OperatorNamespace, LegacyServiceAccountName(testNamePrefix),
				&corev1.ServiceAccount{})
			VerifyResourceExists(ctx, k8sClient, "", LegacyClusterRoleName(testNamePrefix), &rbacv1.ClusterRole{})
			VerifyResourceExists(ctx, k8sClient, "", LegacyClusterRoleBindingName(testNamePrefix),
				&rbacv1.ClusterRoleBinding{})
		})

		It("deletes the legacy resources when the kubectl connector resources are deleted", func() {
			createLegacyResources(ctx, legacyLabels())

			_, err := manager.DeleteResources(ctx, util.ExtraConfig{}, logger)
			Expect(err).ToNot(HaveOccurred())
			legacyDeployment := &appsv1.Deployment{}
			Expect(k8sClient.Get(ctx, legacyKey(LegacyDeploymentName(testNamePrefix)),
				legacyDeployment)).To(Succeed())
			Expect(legacyDeployment.DeletionTimestamp).ToNot(BeNil())
			completeForegroundDeletion(ctx, legacyDeployment)

			_, err = manager.DeleteResources(ctx, util.ExtraConfig{}, logger)
			Expect(err).ToNot(HaveOccurred())
			verifyLegacyResourcesDoNotExist(ctx)
		})
	})

	Context("when an owner cluster role is configured", func() {
		const ownerClusterRoleName = "dash0-operator-manager-kubectl-connector"

		BeforeEach(func() {
			config := manager.kubectlConnectorConfig
			config.OwnerClusterRoleName = ownerClusterRoleName
			manager = NewKubectlConnectorResourceManager(k8sClient, k8sClient.Scheme(), OperatorManagerDeployment, config)
		})

		AfterEach(func() {
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, &rbacv1.ClusterRole{
				ObjectMeta: metav1.ObjectMeta{Name: ownerClusterRoleName},
			}))).To(Succeed())
		})

		It("makes the owner cluster role the only owner of every kubectl connector resource", func() {
			ownerClusterRole := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: ownerClusterRoleName}}
			Expect(k8sClient.Create(ctx, ownerClusterRole)).To(Succeed())

			_, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx, util.ExtraConfig{}, DefaultOperatorConfigurationResourceWithUid(), logger)
			Expect(err).ToNot(HaveOccurred())

			expectedOwnerReferences := []metav1.OwnerReference{{
				APIVersion: "rbac.authorization.k8s.io/v1",
				Kind:       "ClusterRole",
				Name:       ownerClusterRoleName,
				UID:        ownerClusterRole.UID,
			}}
			for _, resource := range []client.Object{
				&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
					Name: ServiceAccountName(testNamePrefix), Namespace: OperatorNamespace}},
				&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: ClusterRoleName(testNamePrefix)}},
				&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: ClusterRoleBindingName(testNamePrefix)}},
				&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
					Name: DeploymentName(testNamePrefix), Namespace: OperatorNamespace}},
			} {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(resource), resource)).To(Succeed())
				Expect(resource.GetOwnerReferences()).To(Equal(expectedOwnerReferences), resource.GetName())
			}
		})

		It("creates nothing while the owner cluster role does not exist", func() {
			_, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx, util.ExtraConfig{}, DefaultOperatorConfigurationResourceWithUid(), logger)
			Expect(err).To(MatchError(ContainSubstring(ownerClusterRoleName)))

			verifyAgent0ConnectorResourcesDoNotExist(ctx, Default)
		})
	})

	Context("when deleting all kubectl connector resources", func() {
		It("should delete the resources", func() {
			_, _, err := manager.CreateOrUpdateKubectlConnectorResources(
				ctx,
				util.ExtraConfig{},
				DefaultOperatorConfigurationResourceWithUid(),
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			verifyAgent0ConnectorResourcesExist(ctx)

			deleted, err := manager.DeleteResources(ctx, util.ExtraConfig{}, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(deleted).To(BeTrue())

			verifyAgent0ConnectorResourcesDoNotExist(ctx, Default)

			// Deletion must be idempotent: deleting again must not error, but must report that nothing was deleted.
			deleted, err = manager.DeleteResources(ctx, util.ExtraConfig{}, logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(deleted).To(BeFalse())
		})
	})
})

func newAgent0ConnectorResourceManager(authorization dash0common.Authorization) *KubectlConnectorResourceManager {
	return NewKubectlConnectorResourceManager(
		k8sClient,
		k8sClient.Scheme(),
		OperatorManagerDeployment,
		util.Agent0ConnectorConfig{
			Images: util.Images{
				Agent0ConnectorImage:           testImage,
				Agent0ConnectorImagePullPolicy: corev1.PullAlways,
			},
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        testNamePrefix,
			PseudoClusterUid:  testPseudoClusterUid,
			ServerAddress:     Agent0ConnectorServerAddress,
			Authorization:     authorization,
			DevelopmentMode:   true,
		},
	)
}

func getDeployedAgent0ConnectorContainer(ctx context.Context) corev1.Container {
	GinkgoHelper()
	deployment := &appsv1.Deployment{}
	Expect(k8sClient.Get(
		ctx,
		client.ObjectKey{Name: DeploymentName(testNamePrefix), Namespace: OperatorNamespace},
		deployment,
	)).To(Succeed())
	Expect(deployment.Spec.Template.Spec.Containers).To(HaveLen(1))
	return deployment.Spec.Template.Spec.Containers[0]
}

func verifyAgent0ConnectorResourcesExist(ctx context.Context) {
	GinkgoHelper()
	VerifyResourceExists(ctx, k8sClient, OperatorNamespace, ServiceAccountName(testNamePrefix), &corev1.ServiceAccount{})
	VerifyResourceExists(ctx, k8sClient, "", ClusterRoleName(testNamePrefix), &rbacv1.ClusterRole{})
	VerifyResourceExists(ctx, k8sClient, "", ClusterRoleBindingName(testNamePrefix), &rbacv1.ClusterRoleBinding{})
	VerifyResourceExists(ctx, k8sClient, OperatorNamespace, DeploymentName(testNamePrefix), &appsv1.Deployment{})
}

func verifyAgent0ConnectorResourcesDoNotExist(ctx context.Context, g Gomega) {
	g.Expect(k8sClient.Get(
		ctx,
		client.ObjectKey{Name: ServiceAccountName(testNamePrefix), Namespace: OperatorNamespace},
		&corev1.ServiceAccount{},
	)).To(MatchError(ContainSubstring("not found")))
	g.Expect(k8sClient.Get(
		ctx,
		client.ObjectKey{Name: ClusterRoleName(testNamePrefix)},
		&rbacv1.ClusterRole{},
	)).To(MatchError(ContainSubstring("not found")))
	g.Expect(k8sClient.Get(
		ctx,
		client.ObjectKey{Name: ClusterRoleBindingName(testNamePrefix)},
		&rbacv1.ClusterRoleBinding{},
	)).To(MatchError(ContainSubstring("not found")))
	g.Expect(k8sClient.Get(
		ctx,
		client.ObjectKey{Name: DeploymentName(testNamePrefix), Namespace: OperatorNamespace},
		&appsv1.Deployment{},
	)).To(MatchError(ContainSubstring("not found")))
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

func legacyLabels() map[string]string {
	return map[string]string{
		util.AppKubernetesIoNameLabel:      "dash0-agent0-connector",
		util.AppKubernetesIoInstanceLabel:  "dash0-operator",
		util.AppKubernetesIoManagedByLabel: "dash0-operator",
	}
}

func legacyKey(name string) client.ObjectKey {
	return client.ObjectKey{Name: name, Namespace: OperatorNamespace}
}

// createLegacyResources creates the resources an operator version before the rename of the agent0-connector to
// kubectl connector has created, with the given labels.
func createLegacyResources(ctx context.Context, labels map[string]string) {
	GinkgoHelper()
	Expect(k8sClient.Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
		Name: LegacyServiceAccountName(testNamePrefix), Namespace: OperatorNamespace, Labels: labels,
	}})).To(Succeed())
	Expect(k8sClient.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{
		Name: LegacyClusterRoleName(testNamePrefix), Labels: labels,
	}})).To(Succeed())
	Expect(k8sClient.Create(ctx, &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: LegacyClusterRoleBindingName(testNamePrefix), Labels: labels},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: LegacyClusterRoleName(testNamePrefix),
		},
	})).To(Succeed())
	selector := map[string]string{"legacy": "agent0-connector"}
	Expect(k8sClient.Create(ctx, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name: LegacyDeploymentName(testNamePrefix), Namespace: OperatorNamespace, Labels: labels,
		},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: selector},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: selector},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name: "agent0-connector", Image: "ghcr.io/dash0hq/agent0-connector:0.164.0",
				}}},
			},
		},
	})).To(Succeed())
}

// completeForegroundDeletion does what the garbage collector of a real cluster does once the pods of a deployment
// deleted with foreground propagation are gone: it removes the foregroundDeletion finalizer, which removes the
// deployment.
func completeForegroundDeletion(ctx context.Context, deployment *appsv1.Deployment) {
	GinkgoHelper()
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(deployment), deployment)).To(Succeed())
	deployment.Finalizers = nil
	Expect(k8sClient.Update(ctx, deployment)).To(Succeed())
	Eventually(func(g Gomega) {
		g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(deployment), &appsv1.Deployment{})).To(
			MatchError(ContainSubstring("not found")))
	}, 500*time.Millisecond, 20*time.Millisecond).Should(Succeed())
}

func deleteLegacyResourcesInTest(ctx context.Context) {
	GinkgoHelper()
	legacyDeployment := &appsv1.Deployment{}
	if err := k8sClient.Get(ctx, legacyKey(LegacyDeploymentName(testNamePrefix)),
		legacyDeployment); err == nil {
		legacyDeployment.Finalizers = nil
		Expect(k8sClient.Update(ctx, legacyDeployment)).To(Succeed())
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, legacyDeployment))).To(Succeed())
	}
	for _, resource := range []client.Object{
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
			Name: LegacyServiceAccountName(testNamePrefix), Namespace: OperatorNamespace}},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: LegacyClusterRoleName(testNamePrefix)}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: LegacyClusterRoleBindingName(testNamePrefix)}},
	} {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, resource))).To(Succeed())
	}
}

func verifyLegacyResourcesDoNotExist(ctx context.Context) {
	GinkgoHelper()
	for _, resource := range []client.Object{
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
			Name: LegacyServiceAccountName(testNamePrefix), Namespace: OperatorNamespace}},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: LegacyClusterRoleName(testNamePrefix)}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: LegacyClusterRoleBindingName(testNamePrefix)}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
			Name: LegacyDeploymentName(testNamePrefix), Namespace: OperatorNamespace}},
	} {
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(resource), resource)).To(
			MatchError(ContainSubstring("not found")), resource.GetName())
	}
}
