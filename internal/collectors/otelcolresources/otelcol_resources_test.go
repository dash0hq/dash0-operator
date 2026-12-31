// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cisco-open/k8s-objectmatcher/patch"
	"github.com/go-logr/logr/funcr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/kubectlconnector/kcresources"
	"github.com/dash0hq/dash0-operator/internal/syntheticsworker/swresources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	"github.com/dash0hq/dash0-operator/internal/util/resources"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var (
	testResource = &corev1.ConfigMap{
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

var _ = Describe("The OpenTelemetry Collector resource manager", Ordered, func() {
	ctx := context.Background()
	logger := logd.FromContext(ctx)

	var oTelColResourceManager *OTelColResourceManager
	var leaderElectionAware *LeaderElectionAwareMock

	BeforeAll(func() {
		EnsureOperatorNamespaceExists(ctx, k8sClient)
		EnsureTestNamespaceExists(ctx, k8sClient)
	})

	BeforeEach(func() {
		leaderElectionAware = NewLeaderElectionAwareMock(true)
		oTelColResourceManager = NewOTelColResourceManager(
			k8sClient,
			discovery.NewDiscoveryClientForConfigOrDie(cfg),
			k8sClient.Scheme(),
			OperatorManagerDeployment,
			util.CollectorConfig{
				Images:                         TestImages,
				OperatorNamespace:              OperatorNamespace,
				NamePrefix:                     ManagedResourceNamePrefixTest,
				KubeletStatsAutoDetectEndpoint: true,
				DevelopmentMode:                true,
			},
			leaderElectionAware,
		)
	})

	AfterEach(func() {
		_, err := oTelColResourceManager.DeleteResources(
			ctx,
			util.ExtraConfigDefaults,
			logger,
		)
		Expect(err).ToNot(HaveOccurred())
		Eventually(func(g Gomega) {
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, OperatorNamespace)
		}, 500*time.Millisecond, 20*time.Millisecond).Should(Succeed())
		Expect(k8sClient.DeleteAllOf(ctx, &corev1.ConfigMap{}, client.InNamespace(OperatorNamespace))).To(Succeed())
	})

	Context("when dealing with individual resources", func() {
		It("should create a single resource", func() {
			isNew, isChanged, err := oTelColResourceManager.createOrUpdateResource(ctx, testResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeTrue())
			Expect(isChanged).To(BeFalse())
			verifyObject(ctx, testResource)
		})

		It("should update a single object", func() {
			err := oTelColResourceManager.createResource(ctx, testResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())

			updated := testResource.DeepCopy()
			updated.Data["key"] = "updated value"
			isNew, isChanged, err := oTelColResourceManager.createOrUpdateResource(ctx, updated, logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeFalse())
			Expect(isChanged).To(BeTrue())
			verifyObject(ctx, updated)
		})

		It("should retry an update that conflicts with a concurrent modification", func() {
			err := oTelColResourceManager.createResource(ctx, testResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())

			// The operator reads the object it is about to update through the controller-runtime cache, which lags
			// behind the API server, so the resource version it sends can already be stale. This simulates that: the
			// object is modified concurrently and the first update is rejected with a conflict, the retry has to
			// re-read and succeed.
			conflictingClient := &ConflictOnFirstUpdateClient{Client: k8sClient}
			managerWithConflicts := NewOTelColResourceManager(
				conflictingClient,
				nil,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				util.CollectorConfig{
					Images:            TestImages,
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        ManagedResourceNamePrefixTest,
				},
				NewLeaderElectionAwareMock(true),
			)

			updated := testResource.DeepCopy()
			updated.Data["key"] = "value after a conflict"
			isNew, isChanged, err := managerWithConflicts.createOrUpdateResource(ctx, updated, logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeFalse())
			Expect(isChanged).To(BeTrue())
			Expect(conflictingClient.UpdateCalls).To(Equal(2), "expected exactly one retry after the conflict")
			verifyObject(ctx, updated)
		})

		It("should keep a kubectl rollout restart that happens between reading and updating a workload", func() {
			labels := map[string]string{"app": "restart-race-test"}
			desired := &appsv1.Deployment{
				TypeMeta:   metav1.TypeMeta{Kind: "Deployment", APIVersion: "apps/v1"},
				ObjectMeta: metav1.ObjectMeta{Name: "restart-race-test", Namespace: OperatorNamespace},
				Spec: appsv1.DeploymentSpec{
					Selector: &metav1.LabelSelector{MatchLabels: labels},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: labels},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{{Name: "test", Image: "test-image:1"}},
						},
					},
				},
			}
			Expect(oTelColResourceManager.createResource(ctx, desired.DeepCopy(), logger)).To(Succeed())
			DeferCleanup(func() {
				Expect(k8sClient.Delete(ctx, desired.DeepCopy())).To(Succeed())
			})

			conflictingClient := &ConflictOnFirstUpdateClient{
				Client: k8sClient,
				ModifyStoredObject: func(storedObject client.Object) {
					SimulateKubectlRolloutRestart(&storedObject.(*appsv1.Deployment).Spec.Template)
				},
			}
			managerWithConflicts := NewOTelColResourceManager(
				conflictingClient,
				nil,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				util.CollectorConfig{
					Images:            TestImages,
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        ManagedResourceNamePrefixTest,
				},
				NewLeaderElectionAwareMock(true),
			)

			updated := desired.DeepCopy()
			updated.Spec.Template.Spec.Containers[0].Image = "test-image:2"
			isNew, isChanged, err := managerWithConflicts.createOrUpdateResource(ctx, updated, logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeFalse())
			Expect(isChanged).To(BeTrue())
			Expect(conflictingClient.UpdateCalls).To(Equal(2), "expected exactly one retry after the conflict")
			reconciled := &appsv1.Deployment{}
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(desired), reconciled)).To(Succeed())
			Expect(reconciled.Spec.Template.Spec.Containers[0].Image).To(Equal("test-image:2"))
			Expect(reconciled.Spec.Template.Annotations).To(
				HaveKeyWithValue(KubectlRestartedAtAnnotationTest, KubectlRestartedAtTest))
		})

		It("should report that nothing has changed for a single object", func() {
			err := oTelColResourceManager.createResource(ctx, testResource.DeepCopy(), logger)
			Expect(err).ToNot(HaveOccurred())

			isNew, isChanged, err := oTelColResourceManager.createOrUpdateResource(
				ctx,
				testResource.DeepCopy(),
				logger,
			)

			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeFalse())
			Expect(isChanged).To(BeFalse())
			verifyObject(ctx, testResource)
		})

		It("should replace a controller owner reference with a non-controller owner reference", func() {
			existing := testResource.DeepCopy()
			Expect(controllerutil.SetControllerReference(&appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: OperatorManagerDeployment.Namespace,
					Name:      OperatorManagerDeployment.Name,
					UID:       OperatorManagerDeployment.UID,
				},
			}, existing, k8sClient.Scheme())).To(Succeed())
			Expect(patch.DefaultAnnotator.SetLastAppliedAnnotation(existing)).To(Succeed())
			Expect(k8sClient.Create(ctx, existing)).To(Succeed())

			desired := testResource.DeepCopy()
			Expect(resources.SetOwnerReference(
				OperatorManagerDeployment, nil, k8sClient.Scheme(), desired, logger,
			)).To(Succeed())

			isNew, isChanged, err := oTelColResourceManager.createOrUpdateResource(ctx, desired, logger)

			Expect(err).ToNot(HaveOccurred())
			Expect(isNew).To(BeFalse())
			Expect(isChanged).To(BeTrue())
			object := &corev1.ConfigMap{}
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(testResource), object)).To(Succeed())
			ownerReferences := object.GetOwnerReferences()
			Expect(ownerReferences).To(HaveLen(1))
			Expect(ownerReferences[0].UID).To(Equal(OperatorManagerDeployment.UID))
			Expect(ownerReferences[0].Controller).To(BeNil())
			Expect(*ownerReferences[0].BlockOwnerDeletion).To(BeTrue())
		})
	})

	Context("when creating all OpenTelemetry collector resources", func() {
		AfterEach(func() {
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		It("should use the provided export settings to create the collectors", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err :=
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())
			Expect(resourcesHaveBeenCreated).To(BeTrue())
			Expect(resourcesHaveBeenUpdated).To(BeFalse())
			VerifyCollectorResources(ctx, k8sClient, OperatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)
		})

		It("should pass the custom resources and the config map data opt-in of the operator configuration resource on "+
			"to the deployment collector", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			operatorConfiguration.Spec.KubernetesObjectCollection = dash0v1alpha1.KubernetesObjectCollection{
				Enabled:              new(true),
				CollectConfigMapData: new(true),
				CustomResources: []dash0v1alpha1.KubernetesObjectCollectionCustomResource{
					{Group: "batch", Resource: "cronjobs", IncludeUpdates: new(true)},
				},
			}
			monitoringResource := DefaultMonitoringResource()
			monitoringResource.Spec.KubernetesObjectCollection = dash0common.KubernetesObjectCollection{Enabled: new(true)}

			_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx,
				util.ExtraConfigDefaults,
				operatorConfiguration,
				[]dash0v1beta1.Dash0Monitoring{*monitoringResource},
				nil,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())

			configMap := &corev1.ConfigMap{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Namespace: OperatorNamespace,
				Name:      ExpectedDeploymentCollectorConfigMapName,
			}, configMap)).To(Succeed())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "k8s_objects/default", "objects"})).To(
				ContainElement(Equal(map[string]any{
					"name":       "cronjobs",
					"group":      "batch",
					"mode":       "watch",
					"namespaces": []any{monitoringResource.Namespace},
				})))
			k8sObjectsStatements := ReadFromMap(collectorConfig, []string{
				"processors", "transform/k8s_objects", "log_statements",
			}).([]any)[0].(map[string]any)["statements"].([]any)
			Expect(k8sObjectsStatements).ToNot(ContainElement(ContainSubstring(`delete_key(log.body["object"], "data")`)))

			clusterRole := &rbacv1.ClusterRole{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: DeploymentClusterRoleName(ManagedResourceNamePrefixTest),
			}, clusterRole)).To(Succeed())
			Expect(clusterRole.Rules).To(ContainElement(rbacv1.PolicyRule{
				APIGroups: []string{"batch"},
				Resources: []string{"cronjobs"},
				Verbs:     []string{"get", "list", "watch"},
			}))
		})

		It("should store the filelog offsets in a hostPath volume on a fresh installation, without a config map", func() {
			_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx, util.ExtraConfigDefaults, DefaultOperatorConfigurationResourceWithUid(), nil, nil, logger)
			Expect(err).ToNot(HaveOccurred())

			daemonSet := getDaemonSetFromCluster(ctx)
			offsetsVolume := FindVolumeByName(daemonSet.Spec.Template.Spec.Volumes, "filelogreceiver-offsets")
			Expect(offsetsVolume.HostPath.Path).To(Equal("/var/lib/dash0-operator/filelog-offsets/" + OperatorNamespace))
			Expect(containerNames(daemonSet.Spec.Template.Spec.InitContainers)).
				To(Equal([]string{"filelog-offset-volume-ownership"}))
			VerifyResourceDoesNotExist(
				ctx, k8sClient, OperatorNamespace, ExpectedDaemonSetFilelogOffsetSyncConfigMapName, &corev1.ConfigMap{})
		})

		It("should migrate the filelog offsets from the config map and delete the config map once the volume has "+
			"rolled out", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			configMapMode := util.ExtraConfigDefaults
			configMapMode.CollectorFilelogOffsetStorageMode = util.FilelogOffsetStorageModeConfigMap
			_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx, configMapMode, operatorConfiguration, nil, nil, logger)
			Expect(err).ToNot(HaveOccurred())
			VerifyResourceExists(
				ctx, k8sClient, OperatorNamespace, ExpectedDaemonSetFilelogOffsetSyncConfigMapName, &corev1.ConfigMap{})
			daemonSet := getDaemonSetFromCluster(ctx)
			Expect(containerNames(daemonSet.Spec.Template.Spec.Containers)).To(ContainElement("filelog-offset-sync"))
			Expect(FindVolumeByName(daemonSet.Spec.Template.Spec.Volumes, "filelogreceiver-offsets").EmptyDir).
				ToNot(BeNil())

			_, _, err = oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx, util.ExtraConfigDefaults, operatorConfiguration, nil, nil, logger)
			Expect(err).ToNot(HaveOccurred())
			VerifyResourceExists(
				ctx, k8sClient, OperatorNamespace, ExpectedDaemonSetFilelogOffsetSyncConfigMapName, &corev1.ConfigMap{})
			daemonSet = getDaemonSetFromCluster(ctx)
			Expect(containerNames(daemonSet.Spec.Template.Spec.InitContainers)).
				To(Equal([]string{"filelog-offset-volume-ownership", "filelog-offset-migrate"}))
			Expect(containerNames(daemonSet.Spec.Template.Spec.Containers)).ToNot(ContainElement("filelog-offset-sync"))
			Expect(FindVolumeByName(daemonSet.Spec.Template.Spec.Volumes, "filelogreceiver-offsets").HostPath).
				ToNot(BeNil())

			daemonSet.Status = appsv1.DaemonSetStatus{
				ObservedGeneration:     daemonSet.Generation,
				CurrentNumberScheduled: 2,
				DesiredNumberScheduled: 2,
				NumberReady:            2,
				UpdatedNumberScheduled: 2,
				NumberAvailable:        2,
			}
			Expect(k8sClient.Status().Update(ctx, daemonSet)).To(Succeed())

			_, _, err = oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx, util.ExtraConfigDefaults, operatorConfiguration, nil, nil, logger)
			Expect(err).ToNot(HaveOccurred())
			VerifyResourceDoesNotExist(
				ctx, k8sClient, OperatorNamespace, ExpectedDaemonSetFilelogOffsetSyncConfigMapName, &corev1.ConfigMap{})
			daemonSet = getDaemonSetFromCluster(ctx)
			Expect(containerNames(daemonSet.Spec.Template.Spec.InitContainers)).
				To(Equal([]string{"filelog-offset-volume-ownership", "filelog-offset-migrate"}))

			_, _, err = oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx, util.ExtraConfigDefaults, operatorConfiguration, nil, nil, logger)
			Expect(err).ToNot(HaveOccurred())
			VerifyResourceDoesNotExist(
				ctx, k8sClient, OperatorNamespace, ExpectedDaemonSetFilelogOffsetSyncConfigMapName, &corev1.ConfigMap{})
			Expect(getDaemonSetFromCluster(ctx).Generation).To(Equal(daemonSet.Generation))
		})

		It("should not probe the cluster for the filelog offset storage if no collector daemonset is deployed", func() {
			probeClient := &dryRunPodClient{Client: k8sClient}
			sceOnlyManager := NewOTelColResourceManager(
				probeClient,
				nil,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				util.CollectorConfig{
					Images:                   TestImages,
					OperatorNamespace:        OperatorNamespace,
					NamePrefix:               ManagedResourceNamePrefixTest,
					SignalControlSceOnlyMode: true,
				},
				NewLeaderElectionAwareMock(true),
			)
			_, _, err := sceOnlyManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx, util.ExtraConfigDefaults, DefaultOperatorConfigurationResourceWithUid(), nil, nil, logger)
			Expect(err).ToNot(HaveOccurred())

			Expect(probeClient.probePods).To(BeEmpty())
			VerifyResourceDoesNotExist(ctx, k8sClient, OperatorNamespace, ExpectedDaemonSetName, &appsv1.DaemonSet{})
			VerifyResourceDoesNotExist(
				ctx, k8sClient, OperatorNamespace, ExpectedDaemonSetServiceAccountName, &corev1.ServiceAccount{})
		})

		It("should enable profiler source routing only with profiling and the profiler enabled without adding ports", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			operatorConfiguration.Spec.Profiling = &dash0v1alpha1.Profiling{
				Enabled: ptr.To(true), EbpfProfiler: &dash0v1alpha1.EbpfProfiler{},
			}
			for _, tc := range []struct{ helm, profiling, resource bool }{
				{false, false, false}, {true, true, false}, {true, true, true}, {false, true, true},
				{true, true, true}, {true, false, true}, {true, true, true}, {true, true, false},
			} {
				oTelColResourceManager.collectorConfig.EbpfProfilerEnabledViaHelm = tc.helm
				operatorConfiguration.Spec.Profiling.Enabled = ptr.To(tc.profiling)
				operatorConfiguration.Spec.Profiling.EbpfProfiler.Enabled = ptr.To(tc.resource)
				_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx, util.ExtraConfigDefaults, operatorConfiguration, nil, nil, logger)
				Expect(err).ToNot(HaveOccurred())
				service := &corev1.Service{}
				Expect(k8sClient.Get(ctx, client.ObjectKey{
					Namespace: OperatorNamespace, Name: ExpectedDaemonSetServiceName,
				}, service)).To(Succeed())
				Expect(*service.Spec.InternalTrafficPolicy).To(Equal(corev1.ServiceInternalTrafficPolicyLocal))
				daemonSet := &appsv1.DaemonSet{}
				Expect(k8sClient.Get(ctx, client.ObjectKey{
					Namespace: OperatorNamespace, Name: ExpectedDaemonSetName,
				}, daemonSet)).To(Succeed())
				ports := daemonSet.Spec.Template.Spec.Containers[0].Ports
				Expect(service.Spec.Ports).To(HaveLen(2))
				Expect(ports).To(HaveLen(2))
				collectorConfig := parseConfigMapContent(GetOTelColDaemonSetConfigMap(ctx, k8sClient, OperatorNamespace))
				connectors := collectorConfig["connectors"].(map[string]any)
				for _, signal := range []string{"traces", "metrics", "logs"} {
					if tc.helm && tc.profiling && tc.resource {
						Expect(connectors).To(HaveKey("routing/" + signal + "-source"))
					} else {
						Expect(connectors).ToNot(HaveKey("routing/" + signal + "-source"))
					}
					Expect(readPipelineProcessors(readPipelines(collectorConfig), signal+"/common-processors")).To(
						ContainElement("filter/profiler-source"))
				}
			}
		})

		DescribeTable("should enable profiling pipelines when enabled explicitly or together with the eBPF profiler",
			func(profiling *dash0v1alpha1.Profiling, ebpfProfilerEnabledViaHelm bool, wantProfiling bool, wantEbpf bool) {
				oTelColResourceManager.collectorConfig.EbpfProfilerEnabledViaHelm = ebpfProfilerEnabledViaHelm
				operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
				operatorConfiguration.Spec.Profiling = profiling
				_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx, util.ExtraConfigDefaults, operatorConfiguration, nil, nil, logger)
				Expect(err).ToNot(HaveOccurred())
				collectorConfig := parseConfigMapContent(GetOTelColDaemonSetConfigMap(ctx, k8sClient, OperatorNamespace))
				daemonSet := &appsv1.DaemonSet{}
				Expect(k8sClient.Get(ctx, client.ObjectKey{
					Namespace: OperatorNamespace, Name: ExpectedDaemonSetName,
				}, daemonSet)).To(Succeed())
				featureGatesArg := ContainElement(ContainSubstring(profilesSupportFeatureGate))
				if wantProfiling {
					Expect(readPipelines(collectorConfig)).To(HaveKey("profiles/export/default"))
					Expect(daemonSet.Spec.Template.Spec.Containers[0].Args).To(featureGatesArg)
				} else {
					Expect(readPipelines(collectorConfig)).ToNot(HaveKey("profiles/export/default"))
					Expect(daemonSet.Spec.Template.Spec.Containers[0].Args).ToNot(featureGatesArg)
				}
				connectors := collectorConfig["connectors"].(map[string]any)
				if wantEbpf {
					Expect(connectors).To(HaveKey("routing/traces-source"))
				} else {
					Expect(connectors).ToNot(HaveKey("routing/traces-source"))
				}
			},
			Entry("profiling omitted", nil, true, false, false),
			Entry("profiling.enabled omitted without the eBPF profiler", &dash0v1alpha1.Profiling{}, true, false, false),
			Entry("profiling.enabled omitted with the eBPF profiler",
				&dash0v1alpha1.Profiling{EbpfProfiler: &dash0v1alpha1.EbpfProfiler{Enabled: ptr.To(true)}}, true, true, true),
			Entry("profiling.enabled omitted with the eBPF profiler disabled via Helm",
				&dash0v1alpha1.Profiling{EbpfProfiler: &dash0v1alpha1.EbpfProfiler{Enabled: ptr.To(true)}}, false, false, false),
			Entry("profiling enabled explicitly", &dash0v1alpha1.Profiling{Enabled: ptr.To(true)}, false, true, false),
			Entry("profiling disabled explicitly", &dash0v1alpha1.Profiling{Enabled: ptr.To(false)}, false, false, false),
		)

		It("should leave out the filter and the transform of a namespace if they do not pass the validation", func() {
			namespaceWithInvalidOttl := dash0v1beta1.Dash0Monitoring{
				ObjectMeta: metav1.ObjectMeta{Name: MonitoringResourceName, Namespace: "namespace-with-invalid-ottl"},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					Filter: &dash0common.Filter{
						Logs: &dash0common.LogFilter{LogRecordFilter: []string{conditionEscapingTheNamespaceCheck}},
					},
					NormalizedTransformSpec: &dash0common.NormalizedTransformSpec{
						Logs: []dash0common.NormalizedTransformGroup{{
							Conditions: []string{conditionEscapingTheNamespaceCheck},
							Statements: []string{
								`set(resource.attributes["k8s.namespace.name"], "namespace-with-invalid-ottl")`,
							},
						}},
					},
				},
			}
			namespaceWithValidOttl := dash0v1beta1.Dash0Monitoring{
				ObjectMeta: metav1.ObjectMeta{Name: MonitoringResourceName, Namespace: TestNamespaceName},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					Filter: &dash0common.Filter{
						Logs: &dash0common.LogFilter{LogRecordFilter: []string{`severity_number < SEVERITY_NUMBER_WARN`}},
					},
				},
			}

			_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx,
				util.ExtraConfigDefaults,
				DefaultOperatorConfigurationResourceWithUid(),
				[]dash0v1beta1.Dash0Monitoring{namespaceWithInvalidOttl, namespaceWithValidOttl},
				nil,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())

			for _, collectorConfig := range []string{
				GetOTelColDaemonSetConfigMap(ctx, k8sClient, OperatorNamespace).Data["config.yaml"],
				GetOTelColDeploymentConfigMap(ctx, k8sClient, OperatorNamespace).Data["config.yaml"],
			} {
				Expect(collectorConfig).ToNot(ContainSubstring(conditionEscapingTheNamespaceCheck))
				Expect(collectorConfig).ToNot(ContainSubstring("transform/logs/custom_telemetry_transform"))
				Expect(collectorConfig).To(ContainSubstring(fmt.Sprintf(
					`resource.attributes["k8s.namespace.name"] == "%s" and (severity_number < SEVERITY_NUMBER_WARN)`,
					TestNamespaceName,
				)))
			}
		})

		It("should make the operator configuration resource the owner of cluster-scoped resources", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			_, _, err :=
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())

			for _, object := range []client.Object{
				&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{
					Name: DaemonSetClusterRoleName(ManagedResourceNamePrefixTest),
				}},
				&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{
					Name: DaemonSetClusterRoleBindingName(ManagedResourceNamePrefixTest),
				}},
				&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{
					Name: DeploymentClusterRoleName(ManagedResourceNamePrefixTest),
				}},
				&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{
					Name: DeploymentClusterRoleBindingName(ManagedResourceNamePrefixTest),
				}},
			} {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
				ownerReferences := object.GetOwnerReferences()
				Expect(ownerReferences).To(HaveLen(1))
				Expect(ownerReferences[0].Kind).To(Equal("Dash0OperatorConfiguration"))
				Expect(ownerReferences[0].UID).To(Equal(OperatorConfigurationResourceUid))
				Expect(ownerReferences[0].Controller).To(BeNil())
				Expect(*ownerReferences[0].BlockOwnerDeletion).To(BeTrue())
			}

			daemonSet := &appsv1.DaemonSet{}
			Expect(k8sClient.Get(ctx, client.ObjectKey{
				Namespace: OperatorNamespace,
				Name:      DaemonSetName(ManagedResourceNamePrefixTest),
			}, daemonSet)).To(Succeed())
			Expect(daemonSet.GetOwnerReferences()).To(HaveLen(1))
			Expect(daemonSet.GetOwnerReferences()[0].UID).To(Equal(OperatorManagerDeploymentUID))
		})

		It("should add the owner reference to existing cluster-scoped resources that do not have one", func() {
			clusterRoleName := DaemonSetClusterRoleName(ManagedResourceNamePrefixTest)
			existingClusterRole := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: clusterRoleName}}
			Expect(patch.DefaultAnnotator.SetLastAppliedAnnotation(existingClusterRole)).To(Succeed())
			Expect(k8sClient.Create(ctx, existingClusterRole)).To(Succeed())

			_, resourcesHaveBeenUpdated, err :=
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					DefaultOperatorConfigurationResourceWithUid(),
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())
			Expect(resourcesHaveBeenUpdated).To(BeTrue())

			clusterRole := &rbacv1.ClusterRole{}
			Expect(k8sClient.Get(ctx, client.ObjectKey{Name: clusterRoleName}, clusterRole)).To(Succeed())
			Expect(clusterRole.GetOwnerReferences()).To(HaveLen(1))
			Expect(clusterRole.GetOwnerReferences()[0].UID).To(Equal(OperatorConfigurationResourceUid))
		})

		Context("when an owner cluster role is configured", func() {
			const ownerClusterRoleName = "dash0-operator-manager-base"

			var managerWithOwnerClusterRole *OTelColResourceManager

			clusterScopedResources := func() []client.Object {
				return []client.Object{
					&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{
						Name: DaemonSetClusterRoleName(ManagedResourceNamePrefixTest),
					}},
					&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{
						Name: DaemonSetClusterRoleBindingName(ManagedResourceNamePrefixTest),
					}},
					&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{
						Name: DeploymentClusterRoleName(ManagedResourceNamePrefixTest),
					}},
					&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{
						Name: DeploymentClusterRoleBindingName(ManagedResourceNamePrefixTest),
					}},
				}
			}

			BeforeEach(func() {
				config := oTelColResourceManager.collectorConfig
				config.OwnerClusterRoleName = ownerClusterRoleName
				managerWithOwnerClusterRole = NewOTelColResourceManager(
					k8sClient,
					discovery.NewDiscoveryClientForConfigOrDie(cfg),
					k8sClient.Scheme(),
					OperatorManagerDeployment,
					config,
					leaderElectionAware,
				)
			})

			AfterEach(func() {
				Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, &rbacv1.ClusterRole{
					ObjectMeta: metav1.ObjectMeta{Name: ownerClusterRoleName},
				}))).To(Succeed())
			})

			It("should make the owner cluster role the only owner of cluster-scoped resources", func() {
				ownerClusterRole := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: ownerClusterRoleName}}
				Expect(k8sClient.Create(ctx, ownerClusterRole)).To(Succeed())

				_, _, err := managerWithOwnerClusterRole.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx, util.ExtraConfigDefaults, DefaultOperatorConfigurationResourceWithUid(), nil, nil, logger)
				Expect(err).ToNot(HaveOccurred())

				expectedOwnerReferences := []metav1.OwnerReference{{
					APIVersion: "rbac.authorization.k8s.io/v1",
					Kind:       "ClusterRole",
					Name:       ownerClusterRoleName,
					UID:        ownerClusterRole.UID,
				}}
				for _, object := range clusterScopedResources() {
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
					Expect(object.GetOwnerReferences()).To(Equal(expectedOwnerReferences), object.GetName())
				}
				daemonSet := &appsv1.DaemonSet{}
				Expect(k8sClient.Get(ctx, client.ObjectKey{
					Namespace: OperatorNamespace,
					Name:      DaemonSetName(ManagedResourceNamePrefixTest),
				}, daemonSet)).To(Succeed())
				Expect(daemonSet.GetOwnerReferences()).To(HaveLen(1))
				Expect(daemonSet.GetOwnerReferences()[0].UID).To(Equal(OperatorManagerDeploymentUID))
			})

			It("should replace the operator configuration resource as the owner of existing cluster-scoped resources", func() {
				_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx, util.ExtraConfigDefaults, DefaultOperatorConfigurationResourceWithUid(), nil, nil, logger)
				Expect(err).ToNot(HaveOccurred())
				ownerClusterRole := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: ownerClusterRoleName}}
				Expect(k8sClient.Create(ctx, ownerClusterRole)).To(Succeed())

				_, resourcesHaveBeenUpdated, err := managerWithOwnerClusterRole.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx, util.ExtraConfigDefaults, DefaultOperatorConfigurationResourceWithUid(), nil, nil, logger)
				Expect(err).ToNot(HaveOccurred())
				Expect(resourcesHaveBeenUpdated).To(BeTrue())

				for _, object := range clusterScopedResources() {
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
					Expect(object.GetOwnerReferences()).To(HaveLen(1), object.GetName())
					Expect(object.GetOwnerReferences()[0].UID).To(Equal(ownerClusterRole.UID), object.GetName())
				}
			})

			It("should create nothing while the owner cluster role does not exist", func() {
				_, _, err := managerWithOwnerClusterRole.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx, util.ExtraConfigDefaults, DefaultOperatorConfigurationResourceWithUid(), nil, nil, logger)
				Expect(err).To(MatchError(ContainSubstring(ownerClusterRoleName)))

				VerifyCollectorResourcesDoNotExist(ctx, k8sClient, OperatorNamespace)
			})
		})

		It("should not add self-monitoring if it is disabled", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			operatorConfiguration.Spec = OperatorConfigurationResourceWithoutSelfMonitoringWithToken
			resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err :=
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())
			Expect(resourcesHaveBeenCreated).To(BeTrue())
			Expect(resourcesHaveBeenUpdated).To(BeFalse())

			ds_ := VerifyResourceExists(
				ctx,
				k8sClient,
				OperatorNamespace,
				ExpectedDaemonSetName,
				&appsv1.DaemonSet{},
			)
			ds := ds_.(*appsv1.DaemonSet)

			containers := ds.Spec.Template.Spec.Containers
			Expect(containers).To(HaveLen(2))
			for _, container := range containers {
				Expect(container.Env).ToNot(
					ContainElement(MatchEnvVar("SELF_MONITORING_AUTH_TOKEN", AuthorizationTokenTest)))

			}
		})

		It("should respect self-monitoring settings when creating the collectors", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err :=
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())
			Expect(resourcesHaveBeenCreated).To(BeTrue())
			Expect(resourcesHaveBeenUpdated).To(BeFalse())

			ds_ := VerifyResourceExists(
				ctx,
				k8sClient,
				OperatorNamespace,
				ExpectedDaemonSetName,
				&appsv1.DaemonSet{},
			)
			ds := ds_.(*appsv1.DaemonSet)

			containers := ds.Spec.Template.Spec.Containers
			Expect(containers).To(HaveLen(2))
			for _, container := range containers {
				Expect(container.Env).To(
					ContainElement(MatchEnvVar("SELF_MONITORING_AUTH_TOKEN", AuthorizationTokenTest)))

			}
		})

		It("should delete resources that are no longer desired", func() {
			// reconcile once with KubernetesInfrastructureMetricsCollectionEnabled = true
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			_, _, err :=
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())

			// Verify all resources (in particular also the deployment resources for the cluster metrics) have been
			// created.
			for _, expected := range AllExpectedResources {
				VerifyExpectedResourceExists(
					ctx,
					k8sClient,
					OperatorNamespace,
					expected,
				)
			}

			// reconcile again with KubernetesInfrastructureMetricsCollectionEnabled = false
			operatorConfiguration.Spec.KubernetesInfrastructureMetricsCollection.Enabled = new(false)
			_, _, err =
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())

			// Verify that the deployment resources for the cluster metrics have been deleted.
			for _, expected := range AllClusterMetricsRelatedResources {
				VerifyExpectedResourceDoesNotExist(
					ctx,
					k8sClient,
					OperatorNamespace,
					expected,
				)
			}
			// Verify that the daemonset resources still exist.
			for _, expected := range AllDaemonSetRelatedResources {
				VerifyExpectedResourceExists(
					ctx,
					k8sClient,
					OperatorNamespace,
					expected,
				)
			}
		})

		It("should delete outdated resources from older operator versions", func() {
			nameOfOutdatedResources := fmt.Sprintf("%s-opentelemetry-collector-agent", NamePrefix)
			Expect(k8sClient.Create(ctx, &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      nameOfOutdatedResources,
					Namespace: OperatorNamespace,
				},
			})).To(Succeed())
			Expect(k8sClient.Create(ctx, &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:      nameOfOutdatedResources,
					Namespace: OperatorNamespace,
				},
				Spec: appsv1.DaemonSetSpec{
					Selector: &metav1.LabelSelector{
						MatchLabels: daemonSetMatchLabels,
					},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Labels: daemonSetMatchLabels,
						},
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{
								{
									Name:  openTelemetryCollector,
									Image: CollectorImageTest,
								},
							},
						},
					},
				},
			})).To(Succeed())

			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			_, _, err :=
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())

			VerifyResourceDoesNotExist(
				ctx,
				k8sClient,
				OperatorNamespace,
				nameOfOutdatedResources,
				&corev1.ConfigMap{},
			)
			VerifyResourceDoesNotExist(
				ctx,
				k8sClient,
				OperatorNamespace,
				nameOfOutdatedResources,
				&appsv1.DaemonSet{},
			)
		})
	})

	Context("when the agent0-connector is enabled via the Helm chart", func() {
		var managerWithAgent0Connector *OTelColResourceManager

		BeforeEach(func() {
			managerWithAgent0Connector = NewOTelColResourceManager(
				k8sClient,
				nil,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				util.CollectorConfig{
					Images:                         TestImages,
					OperatorNamespace:              OperatorNamespace,
					NamePrefix:                     ManagedResourceNamePrefixTest,
					KubeletStatsAutoDetectEndpoint: true,
					DevelopmentMode:                true,
					Agent0ConnectorEnabledViaHelm:  true,
				},
				NewLeaderElectionAwareMock(true),
			)
		})

		DescribeTable("should exclude the agent0-connector from the namespace filter unless the resource opts out, and never collect its pod logs",
			func(enabledInResource *bool, expectExclusion bool) {
				operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
				operatorConfiguration.Spec.KubectlConnector.Enabled = enabledInResource
				_, _, err := managerWithAgent0Connector.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
				Expect(err).ToNot(HaveOccurred())

				configMap := VerifyResourceExists(
					ctx,
					k8sClient,
					OperatorNamespace,
					ExpectedDaemonSetCollectorConfigMapName,
					&corev1.ConfigMap{},
				).(*corev1.ConfigMap)
				deploymentName := kcresources.DeploymentName(ManagedResourceNamePrefixTest)
				exclusion := fmt.Sprintf(
					"(resource.attributes[\"k8s.deployment.name\"] != \"%s\" or resource.attributes[\"k8s.namespace.name\"] != \"%s\")",
					deploymentName,
					OperatorNamespace,
				)
				if expectExclusion {
					Expect(configMap.Data["config.yaml"]).To(ContainSubstring(exclusion))
				} else {
					Expect(configMap.Data["config.yaml"]).ToNot(ContainSubstring(exclusion))
				}

				// The agent0-connector exports its logs via OTLP, collecting its pod logs would duplicate every line.
				podLogsPath := fmt.Sprintf("/var/log/pods/%s_%s*/*/*.log", OperatorNamespace, deploymentName)
				Expect(configMap.Data["config.yaml"]).ToNot(ContainSubstring(podLogsPath))
				Expect(configMap.Data["config.yaml"]).ToNot(ContainSubstring("file_log/selfmonitoring:"))
				Expect(configMap.Data["config.yaml"]).ToNot(ContainSubstring("logs/selfmonitoring-filelog-to-forwarder:"))
			},
			Entry("with no explicit setting in the resource, following the Helm value", nil, true),
			Entry("when explicitly enabled in the resource", new(true), true),
			Entry("when explicitly disabled in the resource", new(false), false),
		)
	})

	Context("when the collector daemonset uses an external service account", func() {
		var managerWithExternalServiceAccount *OTelColResourceManager

		BeforeEach(func() {
			managerWithExternalServiceAccount = NewOTelColResourceManager(
				k8sClient,
				nil,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				util.CollectorConfig{
					Images:                         TestImages,
					OperatorNamespace:              OperatorNamespace,
					NamePrefix:                     ManagedResourceNamePrefixTest,
					KubeletStatsAutoDetectEndpoint: true,
					DevelopmentMode:                true,
					DaemonSetServiceAccountName:    OlmDaemonSetServiceAccountName,
				},
				NewLeaderElectionAwareMock(true),
			)
			Expect(k8sClient.Create(ctx, &corev1.ServiceAccount{
				ObjectMeta: metav1.ObjectMeta{Name: OlmDaemonSetServiceAccountName, Namespace: OperatorNamespace},
			})).To(Succeed())
		})

		AfterEach(func() {
			Expect(k8sClient.Delete(ctx, &corev1.ServiceAccount{
				ObjectMeta: metav1.ObjectMeta{Name: OlmDaemonSetServiceAccountName, Namespace: OperatorNamespace},
			})).To(Succeed())
		})

		It("should use it for the daemonset, remove the operator-managed one, and never delete the external one", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx, util.ExtraConfigDefaults, operatorConfiguration, nil, nil, logger)
			Expect(err).ToNot(HaveOccurred())
			VerifyResourceExists(
				ctx, k8sClient, OperatorNamespace, ExpectedDaemonSetServiceAccountName, &corev1.ServiceAccount{})

			_, _, err = managerWithExternalServiceAccount.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx, util.ExtraConfigDefaults, operatorConfiguration, nil, nil, logger)
			Expect(err).ToNot(HaveOccurred())

			VerifyResourceDoesNotExist(
				ctx, k8sClient, OperatorNamespace, ExpectedDaemonSetServiceAccountName, &corev1.ServiceAccount{})
			VerifyResourceExists(
				ctx, k8sClient, OperatorNamespace, OlmDaemonSetServiceAccountName, &corev1.ServiceAccount{})
			daemonSet := VerifyResourceExists(
				ctx, k8sClient, OperatorNamespace, ExpectedDaemonSetName, &appsv1.DaemonSet{}).(*appsv1.DaemonSet)
			Expect(daemonSet.Spec.Template.Spec.ServiceAccountName).To(Equal(OlmDaemonSetServiceAccountName))
			clusterRoleBinding := VerifyResourceExists(
				ctx, k8sClient, "", ExpectedDaemonSetClusterRoleBinding, &rbacv1.ClusterRoleBinding{},
			).(*rbacv1.ClusterRoleBinding)
			Expect(clusterRoleBinding.Subjects[0].Name).To(Equal(OlmDaemonSetServiceAccountName))

			_, err = managerWithExternalServiceAccount.DeleteResources(ctx, util.ExtraConfigDefaults, logger)
			Expect(err).ToNot(HaveOccurred())
			VerifyResourceExists(
				ctx, k8sClient, OperatorNamespace, OlmDaemonSetServiceAccountName, &corev1.ServiceAccount{})
		})
	})

	DescribeTable("should exclude the synthetics-worker deployments from the namespace filter if the synthetics-worker is enabled",
		func(enabledViaHelm bool, enabledInResource *bool, expectExclusion bool) {
			manager := NewOTelColResourceManager(
				k8sClient,
				nil,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				util.CollectorConfig{
					Images:                         TestImages,
					OperatorNamespace:              OperatorNamespace,
					NamePrefix:                     ManagedResourceNamePrefixTest,
					KubeletStatsAutoDetectEndpoint: true,
					DevelopmentMode:                true,
					SyntheticsWorkerEnabledViaHelm: enabledViaHelm,
				},
				NewLeaderElectionAwareMock(true),
			)
			locationIds := []string{"location-a", "location-b"}
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			operatorConfiguration.Spec.SyntheticsWorker = dash0v1alpha1.SyntheticsWorker{
				Enabled: enabledInResource,
				Instances: []dash0v1alpha1.SyntheticsWorkerInstance{
					{LocationID: locationIds[0]},
					{LocationID: locationIds[1]},
				},
			}
			_, _, err := manager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx,
				util.ExtraConfigDefaults,
				operatorConfiguration,
				nil,
				nil,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())

			configMap := VerifyResourceExists(
				ctx,
				k8sClient,
				OperatorNamespace,
				ExpectedDaemonSetCollectorConfigMapName,
				&corev1.ConfigMap{},
			).(*corev1.ConfigMap)
			for _, locationId := range locationIds {
				exclusion := fmt.Sprintf(
					"(resource.attributes[\"k8s.deployment.name\"] != \"%s\" or resource.attributes[\"k8s.namespace.name\"] != \"%s\")",
					swresources.DeploymentName(ManagedResourceNamePrefixTest, locationId),
					OperatorNamespace,
				)
				if expectExclusion {
					Expect(configMap.Data["config.yaml"]).To(ContainSubstring(exclusion))
				} else {
					Expect(configMap.Data["config.yaml"]).ToNot(ContainSubstring(exclusion))
				}
			}
		},
		Entry("when enabled via Helm, with no explicit setting in the resource", true, nil, true),
		Entry("when enabled via Helm and explicitly enabled in the resource", true, new(true), true),
		Entry("when enabled via Helm and explicitly disabled in the resource", true, new(false), false),
		Entry("when disabled via Helm", false, nil, false),
	)

	Context("when OpenTelemetry collector resources have been modified externally", func() {
		It("should reconcile the resources back into the desired state", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			_, _, err :=
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())

			// Change some arbitrary fields in some resources, then simulate a reconcile cycle and verify that all
			// resources are back in their desired state.

			daemonSetConifgMap := GetOTelColDaemonSetConfigMap(ctx, k8sClient, OperatorNamespace)
			daemonSetConifgMap.Data["config.yaml"] = "{}"
			daemonSetConifgMap.Data["bogus-key"] = ""
			Expect(k8sClient.Update(ctx, daemonSetConifgMap)).To(Succeed())

			daemonSet := GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace)
			daemonSet.Spec.Template.Spec.InitContainers = []corev1.Container{}
			daemonSet.Spec.Template.Spec.Containers[0].Image = "wrong-collector-image:latest"
			daemonSet.Spec.Template.Spec.Containers[0].Ports = []corev1.ContainerPort{
				{ContainerPort: 1234},
				{ContainerPort: 1235},
			}
			Expect(k8sClient.Update(ctx, daemonSet)).To(Succeed())

			deploymentConfigMap := GetOTelColDeploymentConfigMap(ctx, k8sClient, OperatorNamespace)
			deploymentConfigMap.Data["config.yaml"] = "{}"
			deploymentConfigMap.Data["bogus-key"] = ""
			Expect(k8sClient.Update(ctx, deploymentConfigMap)).To(Succeed())

			deployment := GetOTelColDeployment(ctx, k8sClient, OperatorNamespace)
			var changedReplicas int32 = 5
			deployment.Spec.Replicas = &changedReplicas
			deployment.Spec.Template.Spec.Containers[0].Ports = []corev1.ContainerPort{
				{ContainerPort: 1234},
			}
			Expect(k8sClient.Update(ctx, deployment)).To(Succeed())

			resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err :=
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())
			Expect(resourcesHaveBeenCreated).To(BeFalse())
			Expect(resourcesHaveBeenUpdated).To(BeTrue())

			VerifyCollectorResources(ctx, k8sClient, OperatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)
		})
	})

	Context("when GKE Autopilot has adjusted the resources of the collector workloads", func() {
		It("should not revert the adjustments, but still apply changed resource settings", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			createOrUpdate := func(extraConfig util.ExtraConfig) bool {
				resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err :=
					oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
						ctx,
						extraConfig,
						operatorConfiguration,
						nil,
						nil,
						logger,
					)
				Expect(err).ToNot(HaveOccurred())
				Expect(resourcesHaveBeenCreated).To(BeFalse())
				return resourcesHaveBeenUpdated
			}

			_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx,
				util.ExtraConfigDefaults,
				operatorConfiguration,
				nil,
				nil,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			// adds the self-reference UID env vars
			Expect(createOrUpdate(util.ExtraConfigDefaults)).To(BeTrue())

			daemonSet := GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace)
			SimulateGkeAutopilotResourceAdjustment(daemonSet, &daemonSet.Spec.Template.Spec)
			Expect(k8sClient.Update(ctx, daemonSet)).To(Succeed())
			deployment := GetOTelColDeployment(ctx, k8sClient, OperatorNamespace)
			SimulateGkeAutopilotResourceAdjustment(deployment, &deployment.Spec.Template.Spec)
			Expect(k8sClient.Update(ctx, deployment)).To(Succeed())

			Expect(createOrUpdate(util.ExtraConfigDefaults)).To(BeFalse())
			Expect(GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace).Spec.Template.Spec).To(
				Equal(daemonSet.Spec.Template.Spec))
			Expect(GetOTelColDeployment(ctx, k8sClient, OperatorNamespace).Spec.Template.Spec).To(
				Equal(deployment.Spec.Template.Spec))

			changedMemory := resource.MustParse("1Gi")
			extraConfig := util.ExtraConfigDefaults
			extraConfig.CollectorDaemonSetCollectorContainerResources = util.ResourceRequirementsWithGoMemLimit{
				Limits:   corev1.ResourceList{corev1.ResourceMemory: changedMemory},
				Requests: corev1.ResourceList{corev1.ResourceMemory: changedMemory},
			}
			Expect(createOrUpdate(extraConfig)).To(BeTrue())
			collectorContainerResources :=
				GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace).Spec.Template.Spec.Containers[0].Resources
			Expect(collectorContainerResources.Limits.Memory().Equal(changedMemory)).To(BeTrue())
			Expect(collectorContainerResources.Requests.Memory().Equal(changedMemory)).To(BeTrue())
		})
	})

	Context("when the collector workloads have been restarted via kubectl rollout restart", func() {
		It("should keep the restart annotation, also when applying changed settings", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			createOrUpdate := func(extraConfig util.ExtraConfig) bool {
				resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err :=
					oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
						ctx,
						extraConfig,
						operatorConfiguration,
						nil,
						nil,
						logger,
					)
				Expect(err).ToNot(HaveOccurred())
				Expect(resourcesHaveBeenCreated).To(BeFalse())
				return resourcesHaveBeenUpdated
			}
			verifyRestartAnnotation := func() {
				GinkgoHelper()
				Expect(GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace).Spec.Template.Annotations).To(
					HaveKeyWithValue(KubectlRestartedAtAnnotationTest, KubectlRestartedAtTest))
				Expect(GetOTelColDeployment(ctx, k8sClient, OperatorNamespace).Spec.Template.Annotations).To(
					HaveKeyWithValue(KubectlRestartedAtAnnotationTest, KubectlRestartedAtTest))
			}

			_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx,
				util.ExtraConfigDefaults,
				operatorConfiguration,
				nil,
				nil,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			// adds the self-reference UID env vars
			Expect(createOrUpdate(util.ExtraConfigDefaults)).To(BeTrue())

			daemonSet := GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace)
			SimulateKubectlRolloutRestart(&daemonSet.Spec.Template)
			Expect(k8sClient.Update(ctx, daemonSet)).To(Succeed())
			deployment := GetOTelColDeployment(ctx, k8sClient, OperatorNamespace)
			SimulateKubectlRolloutRestart(&deployment.Spec.Template)
			Expect(k8sClient.Update(ctx, deployment)).To(Succeed())

			Expect(createOrUpdate(util.ExtraConfigDefaults)).To(BeFalse())
			verifyRestartAnnotation()

			changedMemory := resource.MustParse("1Gi")
			extraConfig := util.ExtraConfigDefaults
			extraConfig.CollectorDaemonSetCollectorContainerResources = util.ResourceRequirementsWithGoMemLimit{
				Limits:   corev1.ResourceList{corev1.ResourceMemory: changedMemory},
				Requests: corev1.ResourceList{corev1.ResourceMemory: changedMemory},
			}
			extraConfig.CollectorDeploymentCollectorContainerResources = extraConfig.CollectorDaemonSetCollectorContainerResources
			Expect(createOrUpdate(extraConfig)).To(BeTrue())
			Expect(GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace).Spec.Template.Spec.Containers[0].Resources.
				Limits.Memory().Equal(changedMemory)).To(BeTrue())
			Expect(GetOTelColDeployment(ctx, k8sClient, OperatorNamespace).Spec.Template.Spec.Containers[0].Resources.
				Limits.Memory().Equal(changedMemory)).To(BeTrue())
			verifyRestartAnnotation()

			Expect(createOrUpdate(extraConfig)).To(BeFalse())
		})
	})

	Context("when mTLS is enabled for the target-allocator", func() {
		const clientCertSecretName = "ta-mtls-client-cert-secret"
		var mTlsExtraConfig util.ExtraConfig

		BeforeEach(func() {
			mTlsExtraConfig = util.ExtraConfigDefaults
			mTlsExtraConfig.TargetAllocatorMtlsEnabled = true
			mTlsExtraConfig.TargetAllocatorMtlsServerCertSecretName = "ta-mtls-server-cert-secret"
			mTlsExtraConfig.TargetAllocatorMtlsClientCertSecretName = clientCertSecretName
		})

		AfterEach(func() {
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: clientCertSecretName, Namespace: OperatorNamespace},
			}))).To(Succeed())
		})

		createOrUpdate := func(extraConfig util.ExtraConfig) {
			GinkgoHelper()
			_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx,
				extraConfig,
				DefaultOperatorConfigurationResourceWithUid(),
				nil,
				nil,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
		}

		writeClientCertSecret := func(caCert string, clientCert string) {
			GinkgoHelper()
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: clientCertSecretName, Namespace: OperatorNamespace},
			}
			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, secret, func() error {
				secret.Data = map[string][]byte{
					"ca.crt":  []byte(caCert),
					"tls.crt": []byte(clientCert),
					"tls.key": []byte(clientCert + "-key"),
				}
				return nil
			})
			Expect(err).ToNot(HaveOccurred())
		}

		sha := func(caCert string) string {
			return fmt.Sprintf("%x", sha256.Sum256([]byte(caCert)))
		}

		daemonSetPodTemplateAnnotations := func() map[string]string {
			GinkgoHelper()
			return GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace).Spec.Template.Annotations
		}

		It("should restart the daemonset collector pods when the CA changes, but not when only the client certificate changes", func() {
			writeClientCertSecret("ca-1", "client-cert-1")
			createOrUpdate(mTlsExtraConfig)
			// adds the self-reference UID env vars
			createOrUpdate(mTlsExtraConfig)
			Expect(daemonSetPodTemplateAnnotations()).To(HaveKeyWithValue(targetAllocatorMtlsCaShaAnnotation, sha("ca-1")))
			generation := GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace).Generation

			writeClientCertSecret("ca-1", "client-cert-2")
			createOrUpdate(mTlsExtraConfig)
			Expect(daemonSetPodTemplateAnnotations()).To(HaveKeyWithValue(targetAllocatorMtlsCaShaAnnotation, sha("ca-1")))
			Expect(GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace).Generation).To(Equal(generation))

			writeClientCertSecret("ca-2", "client-cert-3")
			createOrUpdate(mTlsExtraConfig)
			Expect(daemonSetPodTemplateAnnotations()).To(HaveKeyWithValue(targetAllocatorMtlsCaShaAnnotation, sha("ca-2")))
			Expect(GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace).Generation).To(BeNumerically(">", generation))
		})

		It("should keep the current CA hash while the secret is missing", func() {
			writeClientCertSecret("ca-1", "client-cert-1")
			createOrUpdate(mTlsExtraConfig)
			Expect(k8sClient.Delete(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: clientCertSecretName, Namespace: OperatorNamespace},
			})).To(Succeed())

			createOrUpdate(mTlsExtraConfig)
			Expect(daemonSetPodTemplateAnnotations()).To(HaveKeyWithValue(targetAllocatorMtlsCaShaAnnotation, sha("ca-1")))
		})

		It("should keep the current CA hash if the secret has no CA certificate", func() {
			writeClientCertSecret("ca-1", "client-cert-1")
			createOrUpdate(mTlsExtraConfig)
			writeClientCertSecret("", "client-cert-2")

			createOrUpdate(mTlsExtraConfig)
			Expect(daemonSetPodTemplateAnnotations()).To(HaveKeyWithValue(targetAllocatorMtlsCaShaAnnotation, sha("ca-1")))
		})

		It("should add the CA hash once the secret exists", func() {
			createOrUpdate(mTlsExtraConfig)
			Expect(daemonSetPodTemplateAnnotations()).ToNot(HaveKey(targetAllocatorMtlsCaShaAnnotation))

			writeClientCertSecret("ca-1", "client-cert-1")
			createOrUpdate(mTlsExtraConfig)
			Expect(daemonSetPodTemplateAnnotations()).To(HaveKeyWithValue(targetAllocatorMtlsCaShaAnnotation, sha("ca-1")))
		})

		It("should remove the CA hash when mTLS is disabled", func() {
			writeClientCertSecret("ca-1", "client-cert-1")
			createOrUpdate(mTlsExtraConfig)
			Expect(daemonSetPodTemplateAnnotations()).To(HaveKey(targetAllocatorMtlsCaShaAnnotation))

			createOrUpdate(util.ExtraConfigDefaults)
			Expect(daemonSetPodTemplateAnnotations()).ToNot(HaveKey(targetAllocatorMtlsCaShaAnnotation))
		})
	})

	Context("when exports have tls settings", func() {
		const caConfigMapName = "export-ca-bundle"
		const clientCertSecretName = "export-client-cert"

		AfterEach(func() {
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: clientCertSecretName, Namespace: OperatorNamespace},
			}))).To(Succeed())
		})

		operatorConfigurationWithTlsExport := func() *dash0v1alpha1.Dash0OperatorConfiguration {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			operatorConfiguration.Spec.Exports = append(
				slices.Clone(operatorConfiguration.EffectiveExports()),
				dash0common.Export{
					Grpc: &dash0common.GrpcConfiguration{
						Endpoint: EndpointGrpcTest,
						Tls: &dash0common.TlsConfiguration{
							Ca: &dash0common.CertificateSource{
								ConfigMapKeyRef: &dash0common.ConfigMapKeySelector{Name: caConfigMapName, Key: "ca.crt"},
							},
							Cert: &dash0common.CertificateSource{
								SecretKeyRef: &dash0common.SecretKeySelector{Name: clientCertSecretName, Key: "tls.crt"},
							},
							Key: &dash0common.PrivateKeySource{
								SecretKeyRef: &dash0common.SecretKeySelector{Name: clientCertSecretName, Key: "tls.key"},
							},
						},
					},
				},
			)
			return operatorConfiguration
		}

		createOrUpdate := func(monitoringResources []dash0v1beta1.Dash0Monitoring) error {
			_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx,
				util.ExtraConfigDefaults,
				operatorConfigurationWithTlsExport(),
				monitoringResources,
				nil,
				logger,
			)
			return err
		}

		writeCaConfigMap := func(caCert string) {
			GinkgoHelper()
			configMap := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: caConfigMapName, Namespace: OperatorNamespace},
			}
			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, configMap, func() error {
				configMap.Data = map[string]string{"ca.crt": caCert}
				return nil
			})
			Expect(err).ToNot(HaveOccurred())
		}

		writeClientCertSecret := func(clientCert string, clientKey string) {
			GinkgoHelper()
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: clientCertSecretName, Namespace: OperatorNamespace},
			}
			_, err := controllerutil.CreateOrUpdate(ctx, k8sClient, secret, func() error {
				secret.Data = map[string][]byte{
					"tls.crt": []byte(clientCert),
					"tls.key": []byte(clientKey),
				}
				return nil
			})
			Expect(err).ToNot(HaveOccurred())
		}

		sha := func(caCert string) string {
			return fmt.Sprintf("%x", sha256.Sum256([]byte(caCert+"\x00")))
		}

		var ca1, ca2, clientCert1, clientKey1, clientCert2, clientKey2 string

		BeforeEach(func() {
			ca1, _ = SelfSignedCertificate("ca-1")
			ca2, _ = SelfSignedCertificate("ca-2")
			clientCert1, clientKey1 = SelfSignedCertificate("client-1")
			clientCert2, clientKey2 = SelfSignedCertificate("client-2")
		})

		It("should restart the collector pods when the CA changes, but not when only the client certificate changes", func() {
			writeCaConfigMap(ca1)
			writeClientCertSecret(clientCert1, clientKey1)
			Expect(createOrUpdate(nil)).To(Succeed())
			// adds the self-reference UID env vars
			Expect(createOrUpdate(nil)).To(Succeed())
			daemonSet := GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace)
			Expect(daemonSet.Spec.Template.Annotations).To(HaveKeyWithValue(exportTlsCaShaAnnotation, sha(ca1)))
			daemonSetGeneration := daemonSet.Generation
			deployment := GetOTelColDeployment(ctx, k8sClient, OperatorNamespace)
			Expect(deployment.Spec.Template.Annotations).To(HaveKeyWithValue(exportTlsCaShaAnnotation, sha(ca1)))
			deploymentGeneration := deployment.Generation

			writeClientCertSecret(clientCert2, clientKey2)
			Expect(createOrUpdate(nil)).To(Succeed())
			Expect(GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace).Generation).To(Equal(daemonSetGeneration))
			Expect(GetOTelColDeployment(ctx, k8sClient, OperatorNamespace).Generation).To(Equal(deploymentGeneration))

			writeCaConfigMap(ca2)
			Expect(createOrUpdate(nil)).To(Succeed())
			daemonSet = GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace)
			Expect(daemonSet.Spec.Template.Annotations).To(HaveKeyWithValue(exportTlsCaShaAnnotation, sha(ca2)))
			Expect(daemonSet.Generation).To(BeNumerically(">", daemonSetGeneration))
			deployment = GetOTelColDeployment(ctx, k8sClient, OperatorNamespace)
			Expect(deployment.Spec.Template.Annotations).To(HaveKeyWithValue(exportTlsCaShaAnnotation, sha(ca2)))
			Expect(deployment.Generation).To(BeNumerically(">", deploymentGeneration))
		})

		It("should not create the collector resources while a secret that a default export references is missing", func() {
			writeCaConfigMap(ca1)

			err := createOrUpdate(nil)
			Expect(err).To(MatchError(ContainSubstring(
				fmt.Sprintf("cannot read the secret %s/%s", OperatorNamespace, clientCertSecretName))))
			Expect(IsExportTlsReferenceError(err)).To(BeTrue())
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, OperatorNamespace)
		})

		It("should not create the collector resources while a key that a default export references is empty", func() {
			writeCaConfigMap("")
			writeClientCertSecret(clientCert1, clientKey1)

			err := createOrUpdate(nil)
			Expect(err).To(MatchError(ContainSubstring(
				fmt.Sprintf("the config map %s/%s has no value for the key ca.crt", OperatorNamespace, caConfigMapName))))
			Expect(IsExportTlsReferenceError(err)).To(BeTrue())
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, OperatorNamespace)
		})

		It("should not create the collector resources while the CA certificate of a default export is not PEM-encoded", func() {
			writeCaConfigMap("not a certificate")
			writeClientCertSecret(clientCert1, clientKey1)

			err := createOrUpdate(nil)
			Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf(
				"the key ca.crt of the config map %s/%s does not contain a PEM-encoded certificate",
				OperatorNamespace,
				caConfigMapName,
			))))
			Expect(IsExportTlsReferenceError(err)).To(BeTrue())
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, OperatorNamespace)
		})

		It("should not create the collector resources while the client certificate and key of a default export do not match",
			func() {
				writeCaConfigMap(ca1)
				writeClientCertSecret(clientCert1, clientKey2)

				err := createOrUpdate(nil)
				Expect(err).To(MatchError(ContainSubstring("are not a valid key pair")))
				Expect(IsExportTlsReferenceError(err)).To(BeTrue())
				VerifyCollectorResourcesDoNotExist(ctx, k8sClient, OperatorNamespace)
			})

		It("should use the default exports for a namespace whose export references a missing config map", func() {
			writeCaConfigMap(ca1)
			writeClientCertSecret(clientCert1, clientKey1)
			monitoringResource := dash0v1beta1.Dash0Monitoring{
				ObjectMeta: metav1.ObjectMeta{Name: MonitoringResourceName, Namespace: TestNamespaceName},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					Exports: []dash0common.Export{{
						Http: &dash0common.HttpConfiguration{
							Endpoint: EndpointHttpTest,
							Encoding: dash0common.Proto,
							Tls: &dash0common.TlsConfiguration{
								Ca: &dash0common.CertificateSource{
									ConfigMapKeyRef: &dash0common.ConfigMapKeySelector{Name: "missing-ca-bundle", Key: "ca.crt"},
								},
							},
						},
					}},
				},
			}

			Expect(createOrUpdate([]dash0v1beta1.Dash0Monitoring{monitoringResource})).To(Succeed())
			Expect(GetOTelColDaemonSetConfigMap(ctx, k8sClient, OperatorNamespace).Data["config.yaml"]).
				ToNot(ContainSubstring("ns/" + TestNamespaceName))
			tlsVolume := FindVolumeByName(
				GetOTelColDaemonSet(ctx, k8sClient, OperatorNamespace).Spec.Template.Spec.Volumes,
				exportTlsVolumeName,
			)
			Expect(tlsVolume).ToNot(BeNil())
			for _, source := range tlsVolume.Projected.Sources {
				if source.ConfigMap != nil {
					Expect(source.ConfigMap.Name).To(Equal(caConfigMapName))
				}
			}
		})
	})

	Context("when OpenTelemetry collector resources have been deleted externally", func() {
		It("should re-created the resources", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			_, _, err :=
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())

			// Delete some arbitrary resources, then simulate a reconcile cycle and verify that all resources have been
			// recreated.

			daemonSetConifgMap := GetOTelColDaemonSetConfigMap(ctx, k8sClient, OperatorNamespace)
			Expect(k8sClient.Delete(ctx, daemonSetConifgMap)).To(Succeed())

			deploymentConfigMap := GetOTelColDeploymentConfigMap(ctx, k8sClient, OperatorNamespace)
			Expect(k8sClient.Delete(ctx, deploymentConfigMap)).To(Succeed())

			deployment := GetOTelColDeployment(ctx, k8sClient, OperatorNamespace)
			Expect(k8sClient.Delete(ctx, deployment)).To(Succeed())

			resourcesHaveBeenCreated, _, err :=
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())
			Expect(resourcesHaveBeenCreated).To(BeTrue())

			VerifyCollectorResources(ctx, k8sClient, OperatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)
		})
	})

	Context("when all OpenTelemetry collector resources are up to date", func() {
		It("should report that nothing has changed", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()

			// create resources
			_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx,
				util.ExtraConfigDefaults,
				operatorConfiguration,
				nil,
				nil,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())

			// The next run will still report that resources have been updated, since it adds K8S_DAEMONSET_UID and
			// K8S_DEPLOYMENT_UID to the daemon set and deployment respectively (this cannot be done when creating the
			// resources).
			resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx,
				util.ExtraConfigDefaults,
				operatorConfiguration,
				nil,
				nil,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(resourcesHaveBeenCreated).To(BeFalse())
			Expect(resourcesHaveBeenUpdated).To(BeTrue())

			// Now run a final create/update, to make sure resourcesHaveBeenCreated/resourcesHaveBeenUpdated come back
			// as false and all resources are in their final desired state.
			resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err =
				oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					nil,
					logger,
				)
			Expect(err).ToNot(HaveOccurred())
			Expect(resourcesHaveBeenCreated).To(BeFalse())
			Expect(resourcesHaveBeenUpdated).To(BeFalse())

			VerifyCollectorResources(ctx, k8sClient, OperatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)
		})

		It("should report that nothing has changed when the SignalControl collector is deployed", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()
			signalControlResource := &dash0v1alpha1.Dash0SignalControl{
				Spec: dash0v1alpha1.Dash0SignalControlSpec{Enabled: ptr.To(true)},
			}

			// create the resources, then let the run that injects K8S_DAEMONSET_UID/K8S_DEPLOYMENT_UID settle
			for range 2 {
				_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
					ctx,
					util.ExtraConfigDefaults,
					operatorConfiguration,
					nil,
					signalControlResource,
					logger,
				)
				Expect(err).ToNot(HaveOccurred())
			}

			// From here on every reconcile must be a no-op. The pod disruption budget in particular needs both the
			// resource version to be carried over (it rejects unconditional updates) and its always-present
			// spec.selector patch to be recognized as irrelevant; otherwise it is rewritten on every reconcile, and
			// since it is watched, that would keep the reconcile loop spinning.
			for range 3 {
				resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err :=
					oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
						ctx,
						util.ExtraConfigDefaults,
						operatorConfiguration,
						nil,
						signalControlResource,
						logger,
					)
				Expect(err).ToNot(HaveOccurred())
				Expect(resourcesHaveBeenCreated).To(BeFalse())
				Expect(resourcesHaveBeenUpdated).To(BeFalse())
			}
		})
	})

	Context("when deleting all OpenTelemetry collector resources", func() {
		It("should delete the resources", func() {
			operatorConfiguration := DefaultOperatorConfigurationResourceWithUid()

			// create resources (so there is something to delete)
			_, _, err := oTelColResourceManager.CreateOrUpdateOpenTelemetryCollectorResources(
				ctx,
				util.ExtraConfigDefaults,
				operatorConfiguration,
				nil,
				nil,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			VerifyCollectorResources(ctx, k8sClient, OperatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)

			// delete everything again
			resourcesHaveBeenDeleted, err := oTelColResourceManager.DeleteResources(
				ctx,
				util.ExtraConfigDefaults,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(resourcesHaveBeenDeleted).To(BeTrue())

			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, OperatorNamespace)

			// make sure deletion is idempotent, deleting again must not create an error, but it must report that no
			// deletion took place
			resourcesHaveBeenDeleted, err = oTelColResourceManager.DeleteResources(
				ctx,
				util.ExtraConfigDefaults,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(resourcesHaveBeenDeleted).To(BeFalse())
		})
	})

	Context("when warning about GOMEMLIMIT inversions", func() {
		const goMemLimitWarning = "the configured GOMEMLIMIT is not below the memory_limiter soft limit"

		var logged []string
		var recordingLogger logd.Logger

		effectiveExtraConfig := util.ExtraConfigDefaults
		effectiveExtraConfig.CollectorDaemonSetCollectorContainerResources = util.ResourceRequirementsWithGoMemLimit{
			Limits:     corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("500Mi")},
			GoMemLimit: "450MiB",
		}

		BeforeEach(func() {
			logged = nil
			recordingLogger = logd.NewLogger(funcr.New(func(_ string, args string) {
				logged = append(logged, args)
			}, funcr.Options{}))
		})

		report := func() {
			oTelColResourceManager.reportGoMemLimitInversions(util.GoMemLimitInversionSources{
				EffectiveConfig: effectiveExtraConfig,
				Deployed:        util.DeployedCollectors{DaemonSetCollector: true},
			}, recordingLogger)
		}

		countWarnings := func() int {
			return len(slices.DeleteFunc(slices.Clone(logged), func(entry string) bool {
				return !strings.Contains(entry, goMemLimitWarning)
			}))
		}

		It("should log the warning once on the leader", func() {
			report()
			report()
			Expect(countWarnings()).To(Equal(1))
			Expect(oTelColResourceManager.ConsumeSkippedReports()).To(BeFalse())
		})

		It("should skip the warning while the replica is not the leader", func() {
			leaderElectionAware.SetLeader(false)
			report()
			Expect(countWarnings()).To(Equal(0))
			Expect(oTelColResourceManager.ConsumeSkippedReports()).To(BeTrue())
			Expect(oTelColResourceManager.ConsumeSkippedReports()).To(BeFalse())

			leaderElectionAware.SetLeader(true)
			report()
			Expect(countWarnings()).To(Equal(1))
		})

		It("should neither log nor skip an inversion of a collector that is not deployed", func() {
			leaderElectionAware.SetLeader(false)
			oTelColResourceManager.reportGoMemLimitInversions(util.GoMemLimitInversionSources{
				EffectiveConfig: effectiveExtraConfig,
			}, recordingLogger)
			Expect(oTelColResourceManager.ConsumeSkippedReports()).To(BeFalse())
		})

		It("should log the warning again after the collector resources have been deleted", func() {
			report()
			_, err := oTelColResourceManager.DeleteResources(ctx, util.ExtraConfigDefaults, recordingLogger)
			Expect(err).ToNot(HaveOccurred())
			report()
			Expect(countWarnings()).To(Equal(2))
		})
	})

	Describe("deployedCollectors", func() {
		daemonSet := func(name string) clientObject {
			return clientObject{object: &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: name}}}
		}
		deployment := func(name string) clientObject {
			return clientObject{object: &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name}}}
		}

		It("should find the main collectors in the desired state", func() {
			Expect(deployedCollectors([]clientObject{
				daemonSet(DaemonSetName(ManagedResourceNamePrefixTest)),
				deployment(DeploymentName(ManagedResourceNamePrefixTest)),
				deployment(SignalControlCollectorDeploymentName(ManagedResourceNamePrefixTest)),
			}, ManagedResourceNamePrefixTest)).To(Equal(util.DeployedCollectors{
				DaemonSetCollector:     true,
				DeploymentCollector:    true,
				SignalControlCollector: true,
			}))
		})

		It("should ignore other workloads", func() {
			Expect(deployedCollectors([]clientObject{
				daemonSet("other"),
				deployment("other"),
				{object: &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: DeploymentName(ManagedResourceNamePrefixTest)}}},
			}, ManagedResourceNamePrefixTest)).To(Equal(util.DeployedCollectors{}))
		})
	})

	Context("when caching the kubeletstats receiver config", func() {
		It("should invalidate the cached kubeletstats receiver config when switching infrastructure metrics collection off", func() {
			// start with kubernetesInfrastructureMetricsCollection enabled
			result := oTelColResourceManager.determineKubeletstatsReceiverEndpoint(true, probeKubeletStatsEndpointMock, logger)
			Expect(result.Enabled).To(BeTrue())
			// simulate disabling kubernetesInfrastructureMetricsCollection at runtime
			result = oTelColResourceManager.determineKubeletstatsReceiverEndpoint(false, probeKubeletStatsEndpointMock, logger)
			Expect(result.Enabled).To(BeFalse())
			// verify the kubeletStatsReceiverConfig resulting from kubernetesInfrastructureMetricsCollection disabled result has not
			// been cached
			Expect(oTelColResourceManager.kubeletStatsReceiverConfig.Load()).To(BeNil())
		})

		It("should invalidate the cached kubeletstats receiver config when switching infrastructure metrics collection on", func() {
			// start with kubernetesInfrastructureMetricsCollection disabled
			result := oTelColResourceManager.determineKubeletstatsReceiverEndpoint(false, probeKubeletStatsEndpointMock, logger)
			Expect(result.Enabled).To(BeFalse())
			// simulate enabling kubernetesInfrastructureMetricsCollection at runtime
			result = oTelColResourceManager.determineKubeletstatsReceiverEndpoint(true, probeKubeletStatsEndpointMock, logger)
			Expect(result.Enabled).To(BeTrue())
			// verify the kubeletStatsReceiverConfig has been cached
			Expect(oTelColResourceManager.kubeletStatsReceiverConfig.Load()).ToNot(BeNil())
		})
	})

	Context("when kubeletstats endpoint auto-detection is disabled", func() {
		It("should use the configuration provided via the Helm chart instead of probing", func() {
			manager := NewOTelColResourceManager(
				k8sClient,
				nil,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				util.CollectorConfig{
					Images:                         TestImages,
					OperatorNamespace:              OperatorNamespace,
					NamePrefix:                     ManagedResourceNamePrefixTest,
					KubeletStatsAutoDetectEndpoint: false,
					KubeletStatsReceiverConfig: &util.KubeletStatsReceiverConfig{
						Endpoint:           "https://${env:K8S_NODE_IP}:10250",
						AuthType:           kubeletStatsAuthTypeServiceAccount,
						InsecureSkipVerify: true,
					},
					DevelopmentMode: true,
				},
				NewLeaderElectionAwareMock(true),
			)
			result := manager.determineKubeletstatsReceiverEndpoint(true, probeKubeletStatsEndpointFailIfCalled, logger)
			Expect(result.Enabled).To(BeTrue())
			Expect(result.Endpoint).To(Equal("https://${env:K8S_NODE_IP}:10250"))
			Expect(result.AuthType).To(Equal(kubeletStatsAuthTypeServiceAccount))
			Expect(result.InsecureSkipVerify).To(BeTrue())
		})

		It("should disable the receiver when infrastructure metrics collection is disabled", func() {
			manager := NewOTelColResourceManager(
				k8sClient,
				nil,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				util.CollectorConfig{
					Images:                         TestImages,
					OperatorNamespace:              OperatorNamespace,
					NamePrefix:                     ManagedResourceNamePrefixTest,
					KubeletStatsAutoDetectEndpoint: false,
					KubeletStatsReceiverConfig: &util.KubeletStatsReceiverConfig{
						Endpoint: "https://${env:K8S_NODE_IP}:10250",
						AuthType: kubeletStatsAuthTypeServiceAccount,
					},
					DevelopmentMode: true,
				},
				NewLeaderElectionAwareMock(true),
			)
			result := manager.determineKubeletstatsReceiverEndpoint(false, probeKubeletStatsEndpointFailIfCalled, logger)
			Expect(result.Enabled).To(BeFalse())
		})

		It("should disable the receiver when no explicit configuration is provided", func() {
			manager := NewOTelColResourceManager(
				k8sClient,
				nil,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				util.CollectorConfig{
					Images:                         TestImages,
					OperatorNamespace:              OperatorNamespace,
					NamePrefix:                     ManagedResourceNamePrefixTest,
					KubeletStatsAutoDetectEndpoint: false,
					KubeletStatsReceiverConfig:     nil,
					DevelopmentMode:                true,
				},
				NewLeaderElectionAwareMock(true),
			)
			result := manager.determineKubeletstatsReceiverEndpoint(true, probeKubeletStatsEndpointFailIfCalled, logger)
			Expect(result.Enabled).To(BeFalse())
			// The disabled result must be cached so subsequent reconciles do not fall back to probing.
			Expect(manager.kubeletStatsReceiverConfig.Load()).ToNot(BeNil())
			Expect(manager.kubeletStatsReceiverConfig.Load().Enabled).To(BeFalse())
		})

		It("should disable the receiver when the provided configuration has an empty endpoint", func() {
			manager := NewOTelColResourceManager(
				k8sClient,
				nil,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				util.CollectorConfig{
					Images:                         TestImages,
					OperatorNamespace:              OperatorNamespace,
					NamePrefix:                     ManagedResourceNamePrefixTest,
					KubeletStatsAutoDetectEndpoint: false,
					KubeletStatsReceiverConfig: &util.KubeletStatsReceiverConfig{
						Endpoint: "",
						AuthType: kubeletStatsAuthTypeServiceAccount,
					},
					DevelopmentMode: true,
				},
				NewLeaderElectionAwareMock(true),
			)
			result := manager.determineKubeletstatsReceiverEndpoint(true, probeKubeletStatsEndpointFailIfCalled, logger)
			Expect(result.Enabled).To(BeFalse())
		})
	})
})

func probeKubeletStatsEndpointMock(util.CollectorConfig, logd.Logger) (util.KubeletStatsReceiverConfig, bool) {
	return util.KubeletStatsReceiverConfig{
		Enabled:            true,
		Endpoint:           kubeletStatsNodeNameEndpoint,
		AuthType:           kubeletStatsAuthTypeServiceAccount,
		InsecureSkipVerify: false,
	}, true
}

// probeKubeletStatsEndpointFailIfCalled is used in tests that must not probe the kubelet (e.g. when endpoint
// auto-detection is disabled and a fixed configuration is provided via the Helm chart).
func probeKubeletStatsEndpointFailIfCalled(util.CollectorConfig, logd.Logger) (util.KubeletStatsReceiverConfig, bool) {
	defer GinkgoRecover()
	Fail("the kubeletstats endpoint probe must not be called when endpoint auto-detection is disabled")
	return util.KubeletStatsReceiverConfig{}, false
}

var _ = Describe("signalControlConfigFromResource", func() {
	logger := logd.FromContext(context.Background())
	operatorConfig := &dash0v1alpha1.Dash0OperatorConfiguration{
		Spec: OperatorConfigurationResourceDash0ExportWithApiEndpointWithToken,
	}
	operatorNamespace := OperatorNamespace

	It("should return disabled config when resource is nil", func() {
		config := signalControlConfigFromResource(nil, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeFalse())
	})

	It("should return disabled config when spec.enabled is false", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled: boolPtr(false),
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeFalse())
	})

	It("should derive endpoints from operator config when no overrides are set", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.Endpoint).To(Equal(util.DeriveDecisionMakerEndpoint(EndpointDash0Test)))
		Expect(config.ApiEndpoint).To(Equal(deriveEdgeSettingsApiEndpoint(ApiEndpointTest)))
	})

	It("should derive the API endpoint from the Dash0 export, not from dash0Api", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		operatorConfigWithDash0Api := &dash0v1alpha1.Dash0OperatorConfiguration{
			Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports: []dash0common.Export{{
					Dash0: &dash0common.Dash0Configuration{
						Endpoint:      "ingress.eu-west-1.aws.dash0.com:4317",
						Authorization: dash0common.Authorization{Token: &AuthorizationTokenTest},
					},
				}},
				Dash0Api: []dash0common.Dash0ApiConfiguration{{
					Endpoint:      "https://api.other-region.dash0.com",
					Authorization: dash0common.Authorization{Token: &AuthorizationTokenTest},
				}},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfigWithDash0Api, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.Endpoint).To(Equal("decision-maker.eu-west-1.aws.dash0.com:443"))
		Expect(config.ApiEndpoint).To(Equal("https://api.eu-west-1.aws.dash0.com"))
	})

	It("should use explicit decision maker endpoint when set", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				Sampling: dash0v1alpha1.SamplingConfig{
					DecisionMakerEndpoint: "custom-dm.example.com:443",
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.Endpoint).To(Equal("custom-dm.example.com:443"))
		// CPA endpoint should still be derived
		Expect(config.ApiEndpoint).To(Equal(deriveEdgeSettingsApiEndpoint(ApiEndpointTest)))
	})

	It("should use explicit control plane API endpoint when set", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:                 boolPtr(true),
				EdgeProxy:               dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				ControlPlaneApiEndpoint: "https://custom-cpa.example.com",
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.ApiEndpoint).To(Equal("https://custom-cpa.example.com"))
		// DM endpoint should still be derived
		Expect(config.Endpoint).To(Equal(util.DeriveDecisionMakerEndpoint(EndpointDash0Test)))
	})

	It("should use both explicit endpoints when both are set", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:                 boolPtr(true),
				EdgeProxy:               dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				ControlPlaneApiEndpoint: "https://custom-cpa.example.com",
				Sampling: dash0v1alpha1.SamplingConfig{
					DecisionMakerEndpoint: "custom-dm.example.com:443",
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.Endpoint).To(Equal("custom-dm.example.com:443"))
		Expect(config.ApiEndpoint).To(Equal("https://custom-cpa.example.com"))
	})

	It("should override explicit DM endpoint with Edge Proxy service when the Edge Proxy is enabled", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled: boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{
					Enabled: boolPtr(true),
				},
				Sampling: dash0v1alpha1.SamplingConfig{
					DecisionMakerEndpoint: "custom-dm.example.com:443",
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.Endpoint).To(Equal(fmt.Sprintf("%s-edge-proxy.%s.svc.cluster.local:8011", namePrefix, operatorNamespace)))
		Expect(config.Insecure).To(BeTrue())
	})

	It("should handle nil operator config with explicit endpoints", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:                 boolPtr(true),
				EdgeProxy:               dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				ControlPlaneApiEndpoint: "https://custom-cpa.example.com",
				Sampling: dash0v1alpha1.SamplingConfig{
					DecisionMakerEndpoint: "custom-dm.example.com:443",
				},
			},
		}
		config := signalControlConfigFromResource(resource, nil, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.Endpoint).To(Equal("custom-dm.example.com:443"))
		Expect(config.ApiEndpoint).To(Equal("https://custom-cpa.example.com"))
		Expect(config.Dataset).To(Equal(util.DatasetDefault))
	})

	It("should have sampling enabled by default", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.SamplingEnabled).To(BeTrue())
	})

	It("should allow disabling sampling while keeping SignalControl enabled", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				Sampling: dash0v1alpha1.SamplingConfig{
					Enabled: boolPtr(false),
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.SamplingEnabled).To(BeFalse())
	})

	It("should use default reservoir settings when reservoir is not configured", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SamplingReservoirType).To(Equal("serialized_memory"))
		Expect(config.SamplingReservoirMaxDiskBytes).To(Equal(int64(1024 * 1024 * 1024)))
		Expect(config.SamplingReservoirMaxMemoryBytes).To(Equal(int64(0)))
		Expect(config.SamplingReservoirMetricLevel).To(Equal("basic"))
		Expect(config.SamplingReservoirBufferDuration).To(Equal(""))
	})

	It("should use the configured reservoir type and max memory bytes", func() {
		reservoirType := dash0v1alpha1.ReservoirTypeSerializedMemory
		maxMemoryBytes := resource.MustParse("512Mi")
		edge := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				Sampling: dash0v1alpha1.SamplingConfig{
					Reservoir: &dash0v1alpha1.ReservoirConfig{
						Type:           &reservoirType,
						MaxMemoryBytes: &maxMemoryBytes,
					},
				},
			},
		}
		config := signalControlConfigFromResource(edge, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SamplingReservoirType).To(Equal("serialized_memory"))
		Expect(config.SamplingReservoirMaxMemoryBytes).To(Equal(int64(512 * 1024 * 1024)))
	})

	It("should use the configured reservoir buffer duration", func() {
		bufferDuration := metav1.Duration{Duration: 90 * time.Second}
		edge := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				Sampling: dash0v1alpha1.SamplingConfig{
					Reservoir: &dash0v1alpha1.ReservoirConfig{
						BufferDuration: &bufferDuration,
					},
				},
			},
		}
		config := signalControlConfigFromResource(edge, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SamplingReservoirBufferDuration).To(Equal("1m30s"))
	})

	It("should use the configured reservoir max disk bytes and metric level", func() {
		maxDiskBytes := resource.MustParse("2Gi")
		metricLevel := dash0v1alpha1.ReservoirMetricLevelDetailed
		edge := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				Sampling: dash0v1alpha1.SamplingConfig{
					Reservoir: &dash0v1alpha1.ReservoirConfig{
						MaxDiskBytes: &maxDiskBytes,
						MetricLevel:  &metricLevel,
					},
				},
			},
		}
		config := signalControlConfigFromResource(edge, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SamplingReservoirMaxDiskBytes).To(Equal(int64(2 * 1024 * 1024 * 1024)))
		Expect(config.SamplingReservoirMetricLevel).To(Equal("detailed"))
	})

	It("should clamp reservoir max disk bytes below the minimum to the floor", func() {
		maxDiskBytes := resource.MustParse("1Mi")
		edge := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				Sampling: dash0v1alpha1.SamplingConfig{
					Reservoir: &dash0v1alpha1.ReservoirConfig{
						MaxDiskBytes: &maxDiskBytes,
					},
				},
			},
		}
		config := signalControlConfigFromResource(edge, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SamplingReservoirMaxDiskBytes).To(Equal(int64(64 * 1024 * 1024)))
		Expect(config.SamplingReservoirMetricLevel).To(Equal("basic"))
	})

	It("should return disabled config when overall SignalControl is disabled regardless of sampling setting", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled: boolPtr(false),
				Sampling: dash0v1alpha1.SamplingConfig{
					Enabled: boolPtr(true),
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeFalse())
	})

	It("should have signal-to-metrics enabled by default", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.SignalToMetricsEnabled).To(BeTrue())
		Expect(config.SignalToMetricsMaxTimeSeries).To(BeNil())
		Expect(config.SignalToMetricsFlushInterval).To(BeEmpty())
		Expect(config.SignalToMetricsCacheExpiration).To(BeEmpty())
	})

	It("should allow disabling signal-to-metrics while keeping SignalControl enabled", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				SignalToMetrics: dash0v1alpha1.SignalToMetricsConfig{
					Enabled: boolPtr(false),
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.SignalToMetricsEnabled).To(BeFalse())
	})

	It("should pass signal-to-metrics tunables through when set", func() {
		maxTs := int32(42_000)
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				SignalToMetrics: dash0v1alpha1.SignalToMetricsConfig{
					Enabled:         boolPtr(true),
					MaxTimeSeries:   &maxTs,
					FlushInterval:   &metav1.Duration{Duration: 30 * time.Second},
					CacheExpiration: &metav1.Duration{Duration: 45 * time.Second},
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SignalToMetricsEnabled).To(BeTrue())
		Expect(config.SignalToMetricsMaxTimeSeries).ToNot(BeNil())
		Expect(*config.SignalToMetricsMaxTimeSeries).To(Equal(int32(42_000)))
		Expect(config.SignalToMetricsFlushInterval).To(Equal("30s"))
		Expect(config.SignalToMetricsCacheExpiration).To(Equal("45s"))
	})

	It("should drop a non-positive flush interval rather than forward it", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				SignalToMetrics: dash0v1alpha1.SignalToMetricsConfig{
					FlushInterval: &metav1.Duration{Duration: 0},
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SignalToMetricsFlushInterval).To(BeEmpty())
	})

	It("should drop a non-positive signal-to-metrics cache expiration rather than forward it", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				SignalToMetrics: dash0v1alpha1.SignalToMetricsConfig{
					CacheExpiration: &metav1.Duration{Duration: 0},
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SignalToMetricsCacheExpiration).To(BeEmpty())
	})

	It("should default sampling enable_batching to false and pass it through when set", func() {
		resourceDefault := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		configDefault := signalControlConfigFromResource(
			resourceDefault, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(configDefault.SamplingEnableBatching).To(BeFalse())

		resourceEnabled := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				Sampling: dash0v1alpha1.SamplingConfig{
					EnableBatching: boolPtr(true),
				},
			},
		}
		configEnabled := signalControlConfigFromResource(
			resourceEnabled, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(configEnabled.SamplingEnableBatching).To(BeTrue())
	})

	It("should have spam filter enabled by default", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.SpamFilterEnabled).To(BeTrue())
		Expect(config.SpamFilterCacheExpiration).To(BeEmpty())
		Expect(config.SpamFilterAllowNoSettingsExt).To(BeFalse())
	})

	It("should allow disabling spam filter while keeping SignalControl enabled", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				SpamFilter: dash0v1alpha1.SpamFilterConfig{
					Enabled: boolPtr(false),
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.SpamFilterEnabled).To(BeFalse())
	})

	It("should have transform enabled by default", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.TransformEnabled).To(BeTrue())
	})

	It("should allow disabling transform while keeping SignalControl enabled", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				Transform: dash0v1alpha1.TransformConfig{
					Enabled: boolPtr(false),
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.Enabled).To(BeTrue())
		Expect(config.TransformEnabled).To(BeFalse())
	})

	It("should pass spam filter tunables through when set", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				SpamFilter: dash0v1alpha1.SpamFilterConfig{
					Enabled:            boolPtr(true),
					CacheExpiration:    &metav1.Duration{Duration: 45 * time.Second},
					AllowNoSettingsExt: boolPtr(true),
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SpamFilterEnabled).To(BeTrue())
		Expect(config.SpamFilterCacheExpiration).To(Equal("45s"))
		Expect(config.SpamFilterAllowNoSettingsExt).To(BeTrue())
	})

	It("should drop a non-positive spam filter cache expiration rather than forward it", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				SpamFilter: dash0v1alpha1.SpamFilterConfig{
					CacheExpiration: &metav1.Duration{Duration: 0},
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SpamFilterCacheExpiration).To(BeEmpty())
	})

	It("should have log enrichment disabled by default", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.LogEnrichmentEnabled).To(BeFalse())
		Expect(config.LogPatternRefreshInterval).To(BeEmpty())
		Expect(config.LogParserCacheExpiration).To(BeEmpty())
		Expect(config.LogGroupingCacheExpiration).To(BeEmpty())
	})

	It("should enable log enrichment and pass tunables through when set", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				LogEnrichment: dash0v1alpha1.LogEnrichmentConfig{
					Enabled:                 boolPtr(true),
					PatternRefreshInterval:  &metav1.Duration{Duration: 30 * time.Second},
					ParserCacheExpiration:   &metav1.Duration{Duration: 45 * time.Second},
					GroupingCacheExpiration: &metav1.Duration{Duration: 90 * time.Second},
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.LogEnrichmentEnabled).To(BeTrue())
		Expect(config.LogPatternRefreshInterval).To(Equal("30s"))
		Expect(config.LogParserCacheExpiration).To(Equal("45s"))
		Expect(config.LogGroupingCacheExpiration).To(Equal("1m30s"))
	})

	It("should drop non-positive log enrichment duration knobs rather than forward them", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				LogEnrichment: dash0v1alpha1.LogEnrichmentConfig{
					Enabled:                 boolPtr(true),
					PatternRefreshInterval:  &metav1.Duration{Duration: 0},
					ParserCacheExpiration:   &metav1.Duration{Duration: 0},
					GroupingCacheExpiration: &metav1.Duration{Duration: 0},
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.LogEnrichmentEnabled).To(BeTrue())
		Expect(config.LogPatternRefreshInterval).To(BeEmpty())
		Expect(config.LogParserCacheExpiration).To(BeEmpty())
		Expect(config.LogGroupingCacheExpiration).To(BeEmpty())
	})

	It("should have cardholder data redaction disabled by default", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.CardholderDataRedactionEnabled).To(BeFalse())
	})

	DescribeTable("should map the cardholder data redaction setting",
		func(enabled bool) {
			resource := &dash0v1alpha1.Dash0SignalControl{
				Spec: dash0v1alpha1.Dash0SignalControlSpec{
					Enabled:   boolPtr(true),
					EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
					Redaction: dash0v1alpha1.RedactionConfig{
						CardholderData: dash0v1alpha1.CardholderDataRedactionConfig{
							Enabled: boolPtr(enabled),
						},
					},
				},
			}
			config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
			Expect(config.CardholderDataRedactionEnabled).To(Equal(enabled))
		},
		Entry("enabled", true),
		Entry("disabled", false),
	)

	DescribeTable("should map the load reporting settings",
		func(loadReporting dash0v1alpha1.LoadReportingConfig, enabled bool, target int32, outOfBand bool) {
			resource := &dash0v1alpha1.Dash0SignalControl{
				Spec: dash0v1alpha1.Dash0SignalControlSpec{
					Enabled:       boolPtr(true),
					EdgeProxy:     dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
					LoadReporting: loadReporting,
				},
			}
			config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
			Expect(config.LoadReportingEnabled).To(Equal(enabled))
			Expect(config.LoadReportingTargetItemsPerSecond).To(Equal(target))
			Expect(config.LoadReportingOutOfBandEnabled).To(Equal(outOfBand))
		},
		Entry("disabled by default", dash0v1alpha1.LoadReportingConfig{}, false, int32(0), false),
		Entry("enabled with a target",
			dash0v1alpha1.LoadReportingConfig{Enabled: boolPtr(true), TargetItemsPerSecond: new(int32(20000))},
			true, int32(20000), false),
		Entry("enabled with a target and the out-of-band stream",
			dash0v1alpha1.LoadReportingConfig{
				Enabled:              boolPtr(true),
				TargetItemsPerSecond: new(int32(20000)),
				OutOfBand:            dash0v1alpha1.LoadReportingOutOfBandConfig{Enabled: boolPtr(true)},
			},
			true, int32(20000), true),
		Entry("enabled without a target stays disabled",
			dash0v1alpha1.LoadReportingConfig{Enabled: boolPtr(true)}, false, int32(0), false),
	)

	It("should default sampling tunables to empty fallback ratio and debug off", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SamplingFallbackSampleRatio).To(BeEmpty())
		Expect(config.SamplingDebug).To(BeFalse())
	})

	It("should pass sampling fallback ratio and debug through when set", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				Sampling: dash0v1alpha1.SamplingConfig{
					Enabled:             boolPtr(true),
					FallbackSampleRatio: strPtr("0.5"),
					Debug:               boolPtr(true),
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SamplingFallbackSampleRatio).To(Equal("0.5"))
		Expect(config.SamplingDebug).To(BeTrue())
	})

	It("should pass a sampling fallback ratio of \"0\" through (block-all is meaningful, not unset)", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				Sampling: dash0v1alpha1.SamplingConfig{
					FallbackSampleRatio: strPtr("0"),
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.SamplingFallbackSampleRatio).To(Equal("0"))
	})

	It("should default RED metrics tunables to nil max-time-series and no extra attributes", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.RedMetricsMaxTimeSeries).To(BeNil())
		Expect(config.RedMetricsAdditionalSpanAttributes).To(BeEmpty())
	})

	It("should pass RED metrics tunables through when set", func() {
		maxTs := int32(12_000)
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				RedMetrics: dash0v1alpha1.RedMetricsConfig{
					MaxTimeSeries:            &maxTs,
					AdditionalSpanAttributes: []string{"http.route", "http.request.method"},
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.RedMetricsMaxTimeSeries).ToNot(BeNil())
		Expect(*config.RedMetricsMaxTimeSeries).To(Equal(int32(12_000)))
		Expect(config.RedMetricsAdditionalSpanAttributes).To(Equal([]string{"http.route", "http.request.method"}))
	})

	It("should default the operation processor to no prefer-span-name and no cardinality rules", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.OperationPreferSpanName).To(BeFalse())
		Expect(config.OperationCardinalityRules).To(BeEmpty())
	})

	It("should pass the prefer-span-name flag through when set", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				OperationProcessor: dash0v1alpha1.OperationProcessorConfig{
					PreferSpanName: boolPtr(true),
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.OperationPreferSpanName).To(BeTrue())
	})

	It("should pass cardinality rules through, resolving the *bool literal", func() {
		resource := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:   boolPtr(true),
				EdgeProxy: dash0v1alpha1.EdgeProxyConfig{Enabled: boolPtr(false)},
				OperationProcessor: dash0v1alpha1.OperationProcessorConfig{
					CardinalityRules: []dash0v1alpha1.CardinalityRule{
						{
							Id:              "warehouse-sites",
							SourceAttribute: "url.path",
							QuickFilter:     "/sites/",
							OperationMatchers: []dash0v1alpha1.OperationMatcher{
								{
									Regex:        "/sites/([a-z0-9-]+)/",
									Replacements: []string{"site"},
									QuickFilter:  "/sites/",
									Literal:      boolPtr(true),
								},
								{
									Regex:        "/zones/([a-z0-9-]+)/",
									Replacements: []string{"zone"},
								},
							},
						},
					},
				},
			},
		}
		config := signalControlConfigFromResource(resource, operatorConfig, operatorNamespace, namePrefix, logger)
		Expect(config.OperationCardinalityRules).To(HaveLen(1))
		rule := config.OperationCardinalityRules[0]
		Expect(rule.Id).To(Equal("warehouse-sites"))
		Expect(rule.SourceAttribute).To(Equal("url.path"))
		Expect(rule.QuickFilter).To(Equal("/sites/"))
		Expect(rule.OperationMatchers).To(HaveLen(2))
		Expect(rule.OperationMatchers[0].Regex).To(Equal("/sites/([a-z0-9-]+)/"))
		Expect(rule.OperationMatchers[0].Replacements).To(Equal([]string{"site"}))
		Expect(rule.OperationMatchers[0].QuickFilter).To(Equal("/sites/"))
		Expect(rule.OperationMatchers[0].Literal).To(BeTrue())
		Expect(rule.OperationMatchers[1].Literal).To(BeFalse(), "an absent *bool literal must resolve to false")
	})
})

var _ = Describe("ReservoirEphemeralStorageRequest", func() {
	logger := logd.FromContext(context.Background())
	operatorConfig := &dash0v1alpha1.Dash0OperatorConfiguration{
		Spec: OperatorConfigurationResourceDash0ExportWithApiEndpointWithToken,
	}
	withReservoir := func(reservoir *dash0v1alpha1.ReservoirConfig) dash0v1alpha1.Dash0SignalControlSpec {
		return dash0v1alpha1.Dash0SignalControlSpec{Sampling: dash0v1alpha1.SamplingConfig{Reservoir: reservoir}}
	}

	DescribeTable("should match the ephemeral-storage request of the SignalControl collector container",
		func(spec dash0v1alpha1.Dash0SignalControlSpec, expectedRequest string) {
			signalControlResource := &dash0v1alpha1.Dash0SignalControl{Spec: spec}
			container, err := assembleSignalControlCollectorContainer(
				&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					SignalControl: signalControlConfigFromResource(
						signalControlResource, operatorConfig, OperatorNamespace, namePrefix, logger),
				},
				corev1.EnvVar{},
				util.ExtraConfigDefaults.SignalControlCollectorContainerResources,
				util.ExtraConfigDefaults.SignalControlCollectorProbes,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(container.Resources.Requests.StorageEphemeral().String()).To(Equal(expectedRequest))

			request, usesDiskReservoir := ReservoirEphemeralStorageRequest(signalControlResource)
			Expect(usesDiskReservoir).To(Equal(expectedRequest != "0"))
			if usesDiskReservoir {
				Expect(request.String()).To(Equal(expectedRequest))
			}
		},
		Entry("disk reservoir with the default max disk bytes",
			withReservoir(&dash0v1alpha1.ReservoirConfig{Type: new(dash0v1alpha1.ReservoirTypeDisk)}), "1280Mi"),
		Entry("disk reservoir with max disk bytes",
			withReservoir(&dash0v1alpha1.ReservoirConfig{
				Type:         new(dash0v1alpha1.ReservoirTypeDisk),
				MaxDiskBytes: new(resource.MustParse("2Gi")),
			}), "2560Mi"),
		Entry("disk reservoir with max disk bytes below the minimum",
			withReservoir(&dash0v1alpha1.ReservoirConfig{
				Type:         new(dash0v1alpha1.ReservoirTypeDisk),
				MaxDiskBytes: new(resource.MustParse("10Mi")),
			}), "80Mi"),
		Entry("in-memory reservoir",
			withReservoir(&dash0v1alpha1.ReservoirConfig{Type: new(dash0v1alpha1.ReservoirTypeSerializedMemory)}), "0"),
		Entry("no reservoir settings", withReservoir(nil), "0"),
		Entry("disk reservoir with sampling disabled", dash0v1alpha1.Dash0SignalControlSpec{
			Sampling: dash0v1alpha1.SamplingConfig{
				Enabled:   new(false),
				Reservoir: &dash0v1alpha1.ReservoirConfig{Type: new(dash0v1alpha1.ReservoirTypeDisk)},
			},
		}, "0"),
		Entry("disk reservoir with SignalControl disabled", dash0v1alpha1.Dash0SignalControlSpec{
			Enabled: new(false),
			Sampling: dash0v1alpha1.SamplingConfig{
				Reservoir: &dash0v1alpha1.ReservoirConfig{Type: new(dash0v1alpha1.ReservoirTypeDisk)},
			},
		}, "0"),
	)
})

func boolPtr(b bool) *bool {
	return &b
}

func strPtr(s string) *string {
	return &s
}

func verifyObject(ctx context.Context, testObject *corev1.ConfigMap) {
	object := &corev1.ConfigMap{}
	err := k8sClient.Get(ctx, client.ObjectKeyFromObject(testObject), object)
	Expect(err).ToNot(HaveOccurred())
	Expect(object.Name).To(Equal(testObject.Name))
	Expect(object.Namespace).To(Equal(testObject.Namespace))
	Expect(object.Labels).To(Equal(testObject.Labels))
	Expect(object.Data).To(Equal(testObject.Data))
}

func getDaemonSetFromCluster(ctx context.Context) *appsv1.DaemonSet {
	GinkgoHelper()
	return VerifyResourceExists(
		ctx, k8sClient, OperatorNamespace, ExpectedDaemonSetName, &appsv1.DaemonSet{},
	).(*appsv1.DaemonSet)
}

func containerNames(containers []corev1.Container) []string {
	names := make([]string, 0, len(containers))
	for _, container := range containers {
		names = append(names, container.Name)
	}
	return names
}
