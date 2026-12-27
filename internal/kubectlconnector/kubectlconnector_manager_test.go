// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package kubectlconnector

import (
	"context"
	"errors"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/kubectlconnector/kcresources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

const agent0ConnectorTestNamePrefix = "dash0-operator-test"

func newResourceManager() *kcresources.KubectlConnectorResourceManager {
	token := AuthorizationTokenTest
	return kcresources.NewKubectlConnectorResourceManager(
		k8sClient,
		k8sClient.Scheme(),
		OperatorManagerDeployment,
		util.Agent0ConnectorConfig{
			Images:            util.Images{Agent0ConnectorImage: "ghcr.io/dash0hq/kubectl-connector:test"},
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        agent0ConnectorTestNamePrefix,
			ServerAddress:     "https://example.com:4317",
			Authorization:     dash0common.Authorization{Token: &token},
		},
	)
}

// eventRecorder and leaderElection are set by newManager and newManagerWithExtraConfig, so that a test can assert which
// events the manager under test has queued, and can switch the leadership of the manager under test.
var (
	eventRecorder  *events.FakeRecorder
	leaderElection *LeaderElectionAwareMock
)

func newManager() *KubectlConnectorManager {
	return newManagerWithExtraConfig(util.ExtraConfig{})
}

func newManagerWithExtraConfig(extraConfig util.ExtraConfig) *KubectlConnectorManager {
	eventRecorder = events.NewFakeRecorder(10)
	leaderElection = NewLeaderElectionAwareMock(true)
	return NewKubectlConnectorManager(
		k8sClient, extraConfig, util.ExtraConfigDefaults, false, newResourceManager(), eventRecorder, leaderElection)
}

// recordedEvents drains the events the manager under test has queued so far.
func recordedEvents() []string {
	var recorded []string
	for {
		select {
		case event := <-eventRecorder.Events:
			recorded = append(recorded, event)
		default:
			return recorded
		}
	}
}

func expectAgent0ConnectorStatus(ctx context.Context) *dash0v1alpha1.KubectlConnectorStatus {
	GinkgoHelper()
	operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
	Expect(operatorConfigurationResource.Status.KubectlConnector).ToNot(BeNil())
	return operatorConfigurationResource.Status.KubectlConnector
}

var _ = Describe("The kubectl connector failure reason", func() {
	forbidden := apierrors.NewForbidden(
		schema.GroupResource{Group: "rbac.authorization.k8s.io", Resource: "clusterroles"},
		"dash0-operator-kubectl-connector-cr",
		errors.New("user \"system:serviceaccount:dash0-system:dash0-operator-sa\" (groups=[]) is attempting to grant "+
			"RBAC permissions not currently held"),
	)

	DescribeTable(
		"maps a reconcile error to the identifier reported in the status",
		func(err error, expectedReason string) {
			Expect(kubectlConnectorFailureReason(err)).To(Equal(expectedReason))
		},
		Entry("invalid cluster role rules", kcresources.ErrInvalidClusterRoleRules,
			StatusReasonInvalidClusterRoleRules),
		Entry("missing authorization token", kcresources.ErrNoAuthorizationToken,
			StatusReasonNoAuthorizationToken),
		Entry("the API server rejecting the cluster role", forbidden,
			StatusReasonOperatorMissingPermissions),
		// The error travels through the resource manager, so the check has to survive wrapping.
		Entry("a wrapped rejection", fmt.Errorf("cannot create the cluster role: %w", forbidden),
			StatusReasonOperatorMissingPermissions),
		Entry("any other error", errors.New("connection refused"), StatusReasonReconcileFailed),
	)

	It("maps forbidden", func() {
		message := kubectlConnectorFailureMessage(StatusReasonOperatorMissingPermissions, forbidden)
		Expect(message).To(ContainSubstring("privilege escalation prevention"))
		Expect(message).To(ContainSubstring(forbidden.Error()))
		Expect(message).ToNot(Equal(forbidden.Error()))
	})

	It("reports any other failure with the error itself", func() {
		err := errors.New("connection refused")
		Expect(kubectlConnectorFailureMessage(StatusReasonReconcileFailed, err)).To(Equal("connection refused"))
	})
})

var _ = Describe("The kubectl connector manager", Ordered, func() {
	ctx := context.Background()

	BeforeAll(func() {
		EnsureOperatorNamespaceExists(ctx, k8sClient)
	})

	AfterEach(func() {
		_, err := newResourceManager().DeleteResources(ctx, util.ExtraConfig{}, logd.FromContext(ctx))
		Expect(err).ToNot(HaveOccurred())
		DeleteAllOperatorConfigurationResources(ctx, k8sClient)
	})

	It("creates the kubectl connector resources when enabled and an operator configuration resource exists", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)

		hasBeenReconciled, err := newManager().ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)

		Expect(err).ToNot(HaveOccurred())
		Expect(hasBeenReconciled).To(BeTrue())
		expectAgent0ConnectorResourcesToExist(ctx)
	})

	It("removes the kubectl connector resources when it is disabled in the operator configuration resource", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		manager := newManager()
		_, err := manager.ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)
		Expect(err).ToNot(HaveOccurred())
		expectAgent0ConnectorResourcesToExist(ctx)
		Expect(expectAgent0ConnectorStatus(ctx).Deployed).To(BeTrue())

		disableAgent0ConnectorInOperatorConfigurationResource(ctx)
		_ = recordedEvents()
		hasBeenReconciled, err := manager.ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)

		Expect(err).ToNot(HaveOccurred())
		Expect(hasBeenReconciled).To(BeTrue())
		expectAgent0ConnectorResourcesToNotExist(ctx)
		status := expectAgent0ConnectorStatus(ctx)
		Expect(status.Deployed).To(BeFalse())
		Expect(status.Reason).To(Equal(StatusReasonDisabled))
		Expect(status.Message).To(ContainSubstring("disabled in the Dash0 operator configuration resource"))
		Expect(recordedEvents()).To(ContainElement(ContainSubstring("KubectlConnectorDisabled")))
	})

	It("honors an opt-out in the deprecated spec.agent0Connector.enabled of an existing resource", func() {
		spec := OperatorConfigurationResourceDefaultSpec
		spec.Agent0Connector = dash0v1alpha1.KubectlConnector{Enabled: ptr.To(false)}
		CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, spec)

		_, err := newManager().ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)

		Expect(err).ToNot(HaveOccurred())
		expectAgent0ConnectorResourcesToNotExist(ctx)
		Expect(expectAgent0ConnectorStatus(ctx).Reason).To(Equal(StatusReasonDisabled))
	})

	It("lets spec.kubectlConnector.enabled overrule the deprecated spec.agent0Connector.enabled", func() {
		spec := OperatorConfigurationResourceDefaultSpec
		spec.KubectlConnector = dash0v1alpha1.KubectlConnector{Enabled: ptr.To(true)}
		spec.Agent0Connector = dash0v1alpha1.KubectlConnector{Enabled: ptr.To(false)}
		CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, spec)

		_, err := newManager().ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)

		Expect(err).ToNot(HaveOccurred())
		expectAgent0ConnectorResourcesToExist(ctx)
	})

	It("writes the status to status.kubectlConnector and to the deprecated status.agent0Connector", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)

		_, err := newManager().ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)

		Expect(err).ToNot(HaveOccurred())
		resource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
		Expect(resource.Status.KubectlConnector).ToNot(BeNil())
		Expect(resource.Status.KubectlConnector.Deployed).To(BeTrue())
		Expect(resource.Status.Agent0Connector).ToNot(BeNil())
		Expect(resource.Status.Agent0Connector.Deployed).To(BeTrue())
	})

	It("copies a status written by an older operator version to status.kubectlConnector without an event", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		resource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
		previousTransition := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
		resource.Status.Agent0Connector = &dash0v1alpha1.KubectlConnectorStatus{
			Deployed:           true,
			Reason:             StatusReasonDeployed,
			LastTransitionTime: previousTransition,
		}
		Expect(k8sClient.Status().Update(ctx, resource)).To(Succeed())
		_, err := newManager().ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)
		Expect(err).ToNot(HaveOccurred())

		resource = LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
		Expect(resource.Status.KubectlConnector).ToNot(BeNil())
		Expect(resource.Status.KubectlConnector.Deployed).To(BeTrue())
		Expect(resource.Status.KubectlConnector.LastTransitionTime.UTC()).To(Equal(previousTransition.UTC()))
		Expect(resource.Status.Agent0Connector).To(Equal(resource.Status.KubectlConnector))
		Expect(recordedEvents()).ToNot(ContainElement(ContainSubstring("KubectlConnectorDeployed")))
	})

	It("reports the kubectl connector as disabled only once while it stays disabled", func() {
		CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, operatorConfigurationSpecWithAgent0Connector(false))
		manager := newManager()
		_, err := manager.ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)
		Expect(err).ToNot(HaveOccurred())
		Expect(recordedEvents()).To(ContainElement(ContainSubstring("KubectlConnectorDisabled")))

		// Reconciling again must not queue the event a second time, the outcome has not changed.
		_, err = manager.ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)

		Expect(err).ToNot(HaveOccurred())
		Expect(recordedEvents()).To(BeEmpty())
	})

	It("deploys the kubectl connector when it is explicitly enabled in the operator configuration resource", func() {
		CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, operatorConfigurationSpecWithAgent0Connector(true))

		hasBeenReconciled, err := newManager().ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)

		Expect(err).ToNot(HaveOccurred())
		Expect(hasBeenReconciled).To(BeTrue())
		expectAgent0ConnectorResourcesToExist(ctx)
	})

	It("removes the kubectl connector resources when there is no operator configuration resource", func() {
		// Create the resources first (with an operator configuration resource present), ...
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		_, err := newManager().ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)
		Expect(err).ToNot(HaveOccurred())
		expectAgent0ConnectorResourcesToExist(ctx)

		// ... then delete the operator configuration resource and reconcile again.
		DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		hasBeenReconciled, err := newManager().ReconcileKubectlConnector(ctx, TriggeredByWatchEvent)

		Expect(err).ToNot(HaveOccurred())
		Expect(hasBeenReconciled).To(BeTrue())
		expectAgent0ConnectorResourcesToNotExist(ctx)
	})

	It("applies an updated extra config map to the kubectl connector deployment", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		manager := newManager()
		_, err := manager.ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)
		Expect(err).ToNot(HaveOccurred())
		expectAgent0ConnectorResourcesToExist(ctx)

		manager.UpdateExtraConfig(ctx, util.ExtraConfig{
			KubectlConnectorTolerations: []corev1.Toleration{
				{
					Key:      "kubectl-connector-key",
					Operator: corev1.TolerationOpExists,
					Effect:   corev1.TaintEffectNoSchedule,
				},
			},
		}, logd.FromContext(ctx))

		deployment := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx,
			client.ObjectKey{Namespace: OperatorNamespace, Name: kcresources.DeploymentName(agent0ConnectorTestNamePrefix)},
			deployment)).To(Succeed())
		Expect(deployment.Spec.Template.Spec.Tolerations).To(HaveLen(1))
		Expect(deployment.Spec.Template.Spec.Tolerations[0].Key).To(Equal("kubectl-connector-key"))
	})

	It("does not touch the kubectl connector resources for an extra config map update while it is not the leader", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		manager := newManager()
		leaderElection.SetLeader(false)

		manager.UpdateExtraConfig(ctx, util.ExtraConfig{
			KubectlConnectorTolerations: []corev1.Toleration{{Key: "kubectl-connector-key", Operator: corev1.TolerationOpExists}},
		}, logd.FromContext(ctx))
		expectAgent0ConnectorResourcesToNotExist(ctx)

		// The first reconciliation after the replica has become leader applies the stored extra config map.
		leaderElection.SetLeader(true)
		_, err := manager.ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)
		Expect(err).ToNot(HaveOccurred())
		deployment := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx,
			client.ObjectKey{Namespace: OperatorNamespace, Name: kcresources.DeploymentName(agent0ConnectorTestNamePrefix)},
			deployment)).To(Succeed())
		Expect(deployment.Spec.Template.Spec.Tolerations).To(HaveLen(1))
		Expect(deployment.Spec.Template.Spec.Tolerations[0].Key).To(Equal("kubectl-connector-key"))
	})

	It("applies the component settings of the operator configuration resource instead of the Helm values", func() {
		spec := OperatorConfigurationResourceDefaultSpec
		spec.Components = &dash0v1alpha1.OperatorConfigurationComponents{
			KubectlConnector: &dash0v1alpha1.KubectlConnectorSettings{
				MaxConcurrentCommands: new(int32(5)),
				EnablePprof:           new(true),
				AllowedKubectlCommands: &dash0v1alpha1.KubectlConnectorAllowedKubectlCommands{
					Logs: new(true),
				},
				WorkloadSettings: dash0v1alpha1.WorkloadSettings{
					Tolerations: []corev1.Toleration{
						{Key: "resource-key", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
					},
				},
			},
		}
		CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, spec)
		manager := newManagerWithExtraConfig(util.ExtraConfig{
			KubectlConnectorMaxConcurrentCommands:  3,
			KubectlConnectorAllowedKubectlCommands: map[string]bool{"get": true},
			KubectlConnectorTolerations: []corev1.Toleration{
				{Key: "helm-key", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
			},
		})

		_, err := manager.ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)
		Expect(err).ToNot(HaveOccurred())

		deployment := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx,
			client.ObjectKey{Namespace: OperatorNamespace, Name: kcresources.DeploymentName(agent0ConnectorTestNamePrefix)},
			deployment)).To(Succeed())
		Expect(deployment.Spec.Template.Spec.Tolerations).To(HaveLen(1))
		Expect(deployment.Spec.Template.Spec.Tolerations[0].Key).To(Equal("resource-key"))
		Expect(deployment.Spec.Template.Spec.Containers[0].Env).To(ContainElements(
			corev1.EnvVar{Name: "DASH0_KUBECTL_CONNECTOR_MAX_CONCURRENT_COMMANDS", Value: "5"},
			corev1.EnvVar{Name: "DASH0_PPROF_PORT", Value: "1777"},
			corev1.EnvVar{
				Name:  "DASH0_KUBECTL_CONNECTOR_ALLOWED_KUBECTL_COMMANDS",
				Value: "api-resources,api-versions,auth,cluster-info,explain,get,logs,top,version",
			},
		))
	})

	It("does not report an error when the kubectl connector is misconfigured", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		manager := newManagerWithExtraConfig(extraConfigWithWriteVerb())

		hasBeenReconciled, err := manager.ReconcileKubectlConnector(
			ctx,
			TriggeredByDash0OperatorConfigurationResourceReconcile,
		)

		// Reporting an error would make the caller requeue the reconcile request, and it would abort the caller's
		// remaining reconciliation steps.
		Expect(err).ToNot(HaveOccurred())
		Expect(hasBeenReconciled).To(BeFalse())
		expectAgent0ConnectorResourcesToNotExist(ctx)
	})

	It("reports a misconfiguration in the status and queues a warning event", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		manager := newManagerWithExtraConfig(extraConfigWithWriteVerb())

		_, err := manager.ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)
		Expect(err).ToNot(HaveOccurred())

		status := expectAgent0ConnectorStatus(ctx)
		Expect(status.Deployed).To(BeFalse())
		Expect(status.Reason).To(Equal(StatusReasonInvalidClusterRoleRules))
		Expect(status.Message).To(ContainSubstring(`the verb "delete" is not allowed`))
		Expect(status.LastTransitionTime).ToNot(BeZero())

		Expect(recordedEvents()).To(ConsistOf(ContainSubstring("KubectlConnectorNotDeployed")))
	})

	It("keeps the operator configuration resource available while the kubectl connector is misconfigured", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
		operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
		Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())

		manager := newManagerWithExtraConfig(extraConfigWithWriteVerb())
		_, err := manager.ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)
		Expect(err).ToNot(HaveOccurred())

		// The kubectl connector is an optional feature, an issue with it must not make the operator configuration
		// resource unavailable or degraded.
		operatorConfigurationResource = LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
		Expect(operatorConfigurationResource.IsAvailable()).To(BeTrue())
		Expect(operatorConfigurationResource.IsDegraded()).To(BeFalse())
		Expect(operatorConfigurationResource.Status.KubectlConnector.Deployed).To(BeFalse())
	})

	It("queues no second event while the misconfiguration is unchanged", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		manager := newManagerWithExtraConfig(extraConfigWithWriteVerb())

		_, err := manager.ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)
		Expect(err).ToNot(HaveOccurred())
		Expect(recordedEvents()).To(HaveLen(1))

		// Reconciliation is triggered by every watch event on the kubectl connector resources, an event per attempt
		// would flood the resource.
		_, err = manager.ReconcileKubectlConnector(ctx, TriggeredByWatchEvent)
		Expect(err).ToNot(HaveOccurred())
		Expect(recordedEvents()).To(BeEmpty())
	})

	It("reports the recovery in the status and queues a normal event", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		manager := newManagerWithExtraConfig(extraConfigWithWriteVerb())
		_, err := manager.ReconcileKubectlConnector(ctx, TriggeredByDash0OperatorConfigurationResourceReconcile)
		Expect(err).ToNot(HaveOccurred())
		Expect(expectAgent0ConnectorStatus(ctx).Deployed).To(BeFalse())
		Expect(recordedEvents()).To(HaveLen(1))

		// The operator of the cluster corrects the rules.
		manager.UpdateExtraConfig(ctx, util.ExtraConfig{}, logd.FromContext(ctx))

		status := expectAgent0ConnectorStatus(ctx)
		Expect(status.Deployed).To(BeTrue())
		Expect(status.Reason).To(Equal(StatusReasonDeployed))
		Expect(recordedEvents()).To(ConsistOf(ContainSubstring("KubectlConnectorDeployed")))
		expectAgent0ConnectorResourcesToExist(ctx)
	})

	It("does not reconcile when a reconciliation is already in progress, but does not lose the trigger", func() {
		CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		manager := newManager()

		// Occupy the manager's reconcile guard and trigger a reconciliation from within it, the way a watch event or
		// an extra config map update would arrive while a reconciliation is running.
		executions := 0
		var skippedHasBeenReconciled bool
		var skippedErr error
		_, err := manager.reconcileGuard.Run(func() (bool, error) {
			executions++
			if executions == 1 {
				skippedHasBeenReconciled, skippedErr =
					manager.ReconcileKubectlConnector(ctx, TriggeredByWatchEvent)
			}
			return true, nil
		}, nil, nil)

		Expect(err).ToNot(HaveOccurred())
		Expect(skippedErr).ToNot(HaveOccurred())
		Expect(skippedHasBeenReconciled).To(BeFalse())
		// The reconciliation was not executed, so no resources were created ...
		expectAgent0ConnectorResourcesToNotExist(ctx)
		// ... but the trigger was recorded and the guard repeated the reconciliation once, instead of dropping it.
		Expect(executions).To(Equal(2))
	})
})

// operatorConfigurationSpecWithAgent0Connector returns the default operator configuration spec with an explicit value
// for spec.agent0Connector.enabled.
func operatorConfigurationSpecWithAgent0Connector(enabled bool) dash0v1alpha1.Dash0OperatorConfigurationSpec {
	spec := OperatorConfigurationResourceDefaultSpec
	spec.KubectlConnector = dash0v1alpha1.KubectlConnector{Enabled: &enabled}
	return spec
}

// disableAgent0ConnectorInOperatorConfigurationResource sets spec.agent0Connector.enabled to false on the operator
// configuration resource in the cluster, which is how a user opts out of the kubectl connector.
func disableAgent0ConnectorInOperatorConfigurationResource(ctx context.Context) {
	GinkgoHelper()
	operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
	operatorConfigurationResource.Spec.KubectlConnector.Enabled = ptr.To(false)
	Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(Succeed())
}

// extraConfigWithWriteVerb returns custom cluster role rules with a write verb, e.g. an invalid configuration.
func extraConfigWithWriteVerb() util.ExtraConfig {
	return util.ExtraConfig{
		KubectlConnectorClusterRoleRules: []rbacv1.PolicyRule{
			{
				APIGroups: []string{""},
				Resources: []string{"pods"},
				Verbs:     []string{"get", "list", "delete"},
			},
			{
				NonResourceURLs: []string{"*"},
				Verbs:           []string{"get"},
			},
		},
	}
}

func expectAgent0ConnectorResourcesToExist(ctx context.Context) {
	GinkgoHelper()
	Expect(k8sClient.Get(ctx,
		client.ObjectKey{Namespace: OperatorNamespace, Name: kcresources.ServiceAccountName(agent0ConnectorTestNamePrefix)},
		&corev1.ServiceAccount{})).To(Succeed())
	Expect(k8sClient.Get(ctx,
		client.ObjectKey{Name: kcresources.ClusterRoleName(agent0ConnectorTestNamePrefix)},
		&rbacv1.ClusterRole{})).To(Succeed())
	Expect(k8sClient.Get(ctx,
		client.ObjectKey{Name: kcresources.ClusterRoleBindingName(agent0ConnectorTestNamePrefix)},
		&rbacv1.ClusterRoleBinding{})).To(Succeed())
	Expect(k8sClient.Get(ctx,
		client.ObjectKey{Namespace: OperatorNamespace, Name: kcresources.DeploymentName(agent0ConnectorTestNamePrefix)},
		&appsv1.Deployment{})).To(Succeed())
}

func expectAgent0ConnectorResourcesToNotExist(ctx context.Context) {
	GinkgoHelper()
	Expect(apierrors.IsNotFound(k8sClient.Get(ctx,
		client.ObjectKey{Namespace: OperatorNamespace, Name: kcresources.ServiceAccountName(agent0ConnectorTestNamePrefix)},
		&corev1.ServiceAccount{}))).To(BeTrue())
	Expect(apierrors.IsNotFound(k8sClient.Get(ctx,
		client.ObjectKey{Name: kcresources.ClusterRoleName(agent0ConnectorTestNamePrefix)},
		&rbacv1.ClusterRole{}))).To(BeTrue())
	Expect(apierrors.IsNotFound(k8sClient.Get(ctx,
		client.ObjectKey{Name: kcresources.ClusterRoleBindingName(agent0ConnectorTestNamePrefix)},
		&rbacv1.ClusterRoleBinding{}))).To(BeTrue())
	Expect(apierrors.IsNotFound(k8sClient.Get(ctx,
		client.ObjectKey{Namespace: OperatorNamespace, Name: kcresources.DeploymentName(agent0ConnectorTestNamePrefix)},
		&appsv1.Deployment{}))).To(BeTrue())
}
