// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package workloads

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/images/pkg/common"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

const (
	testActor = util.WorkloadModifierActor("actor")
)

// Maintenance note: There is some overlap of test cases between this file and dash0_webhook_test.go. This is
// intentional. However, this test should be used for more fine-grained test cases, while dash0_webhook_test.go should
// be used to verify external effects (recording events etc.) that cannot be covered in this test.

var (
	clusterInstrumentationConfigWithInitContainer = util.NewClusterInstrumentationConfig(
		TestImages,
		PossibleCollectorUrlsTest,
		OTelCollectorNodeLocalBaseUrlTest,
		util.ExtraConfigDefaults,
		dash0v1alpha1.InstrumentationDeliveryInitContainer,
		nil,
		false,
		nil,
		true,
		true,
	)

	clusterInstrumentationConfigWithImageVolumes = util.NewClusterInstrumentationConfig(
		TestImages,
		PossibleCollectorUrlsTest,
		OTelCollectorNodeLocalBaseUrlTest,
		util.ExtraConfigDefaults,
		dash0v1alpha1.InstrumentationDeliveryImageVolume,
		nil,
		false,
		nil,
		true,
		true,
	)

	clusterInstrumentationConfigWithServiceUrl = util.NewClusterInstrumentationConfig(
		TestImages,
		PossibleCollectorUrlsTest,
		OTelCollectorServiceBaseUrlTest,
		util.ExtraConfigDefaults,
		dash0v1alpha1.InstrumentationDeliveryInitContainer,
		nil,
		false,
		nil,
		true,
		true,
	)
)

// clusterInstrumentationConfigWithDisabledRuntimes creates a cluster instrumentation config with auto-instrumentation
// disabled for the given runtimes, all other settings are defaults.
func clusterInstrumentationConfigWithDisabledRuntimes(
	disabledRuntimes ...util.AutoInstrumentationRuntime,
) *util.ClusterInstrumentationConfig {
	return util.NewClusterInstrumentationConfig(
		TestImages,
		PossibleCollectorUrlsTest,
		OTelCollectorNodeLocalBaseUrlTest,
		util.ExtraConfigDefaults,
		dash0v1alpha1.InstrumentationDeliveryInitContainer,
		nil,
		false,
		disabledRuntimes,
		true,
		true,
	)
}

// instrumentedPodMeta returns pod metadata of a workload that an operator version without env var modification tracking
// has instrumented, that is, the current values of env vars without an entry might have been set by the
// operator.
func instrumentedPodMeta() *metav1.ObjectMeta {
	return &metav1.ObjectMeta{Labels: map[string]string{util.InstrumentedLabelKey: "true"}}
}

func legacyModifiedEnvVars() modifiedEnvVars {
	modified, err := readModifiedEnvVars(instrumentedPodMeta())
	Expect(err).ToNot(HaveOccurred())
	return modified
}

func withOverrides[V any](base map[string]V, overrides map[string]V) map[string]V {
	result := maps.Clone(base)
	maps.Copy(result, overrides)
	return result
}

func ownedBy(original *string, applied string) *modifiedEnvVarEntry {
	return &modifiedEnvVarEntry{Original: original, Applied: applied}
}

// modifiedEnvVarEntryOf returns the entry of the dash0.com/modified-env-vars annotation for the given container and
// environment variable, nil if there is none.
func modifiedEnvVarEntryOf(podMeta *metav1.ObjectMeta, containerName string, envVarName string) *modifiedEnvVarEntry {
	modified, err := readModifiedEnvVars(podMeta)
	Expect(err).ToNot(HaveOccurred())
	entry, ok := modified.entries[containerName][envVarName]
	if !ok {
		return nil
	}
	return &entry
}

var _ = Describe("Dash0 Workload Modification", func() {

	ctx := context.Background()
	logger := logd.FromContext(ctx)
	workloadModifierInitCnt := NewResourceModifier(
		clusterInstrumentationConfigWithInitContainer,
		DefaultNamespaceInstrumentationConfig,
		testActor,
		logger,
	)
	workloadModifierImgVol := NewResourceModifier(
		clusterInstrumentationConfigWithImageVolumes,
		DefaultNamespaceInstrumentationConfig,
		testActor,
		logger,
	)

	type envVarModificationTest struct {
		envVars      []corev1.EnvVar
		expectations map[string]*EnvVarExpectation
	}

	Context("when instrumenting workloads", func() {
		It("should instrument a basic cron job", func() {
			workload := BasicCronJob(TestNamespaceName, CronJobNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyCronJob(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedCronJob(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		})

		It("should instrument a basic daemon set", func() {
			workload := BasicDaemonSet(TestNamespaceName, DaemonSetNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyDaemonSet(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedDaemonSet(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		})

		It("should add Dash0 to a basic deployment (instrumentation init container)", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedDeployment(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		})

		It("should add Dash0 to a basic deployment (instrumentation image volume)", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			modificationResult := workloadModifierImgVol.ModifyDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedDeployment(workload, BasicInstrumentedPodSpecExpectationsWithImageVolume(), IgnoreManagedFields)
		})

		It("should use the collector service URL instead of the node-local endpoint if requested", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			modificationResult :=
				NewResourceModifier(
					util.NewClusterInstrumentationConfig(
						TestImages,
						PossibleCollectorUrlsTest,
						OTelCollectorServiceBaseUrlTest,
						util.ExtraConfigDefaults,
						dash0v1alpha1.InstrumentationDeliveryInitContainer,
						nil,
						false,
						nil,
						true,
						true,
					),
					DefaultNamespaceInstrumentationConfig,
					testActor,
					logger,
				).ModifyDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			envVars := workload.Spec.Template.Spec.Containers[0].Env
			dash0CollectorBaseUrlName := FindEnvVarByName(envVars, envVarDash0CollectorBaseUrlName)
			Expect(dash0CollectorBaseUrlName.Value).To(Equal(OTelCollectorServiceBaseUrlTest))
			otelExporterOtlpEndpointName := FindEnvVarByName(envVars, envVarOtelExporterOtlpEndpointName)
			Expect(otelExporterOtlpEndpointName.Value).To(Equal(OTelCollectorServiceBaseUrlTest))
		})

		It("should instrument a deployment that has multiple containers, and already has volumes and init containers", func() {
			workload := DeploymentWithMoreBellsAndWhistles(TestNamespaceName, DeploymentNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedDeployment(workload, PodSpecExpectations{
				Volumes:               3,
				Dash0VolumeIdx:        2,
				InitContainers:        3,
				Dash0InitContainerIdx: 2,
				Containers: []ContainerExpectations{
					{
						ContainerName:       "test-container-0",
						VolumeMounts:        2,
						Dash0VolumeMountIdx: 1,
						EnvVars: map[string]*EnvVarExpectation{
							"DASH0_NODE_IP": {
								ValueFrom: "status.hostIP",
							},
							"TEST0": {
								Value: "value",
							},
							"LD_PRELOAD": {
								Value: "/__otel_auto_instrumentation/injector/libotelinject.so",
							},
							"OTEL_INJECTOR_CONFIG_FILE": {
								Value: "/__otel_auto_instrumentation/injector/injector.conf",
							},
							"OTEL_JAVAAGENT_CONFIGURATION_FILE": {
								Value: "/__otel_auto_instrumentation/agents/jvm/otel-javaagent-defaults.properties",
							},
							"DASH0_OTEL_COLLECTOR_BASE_URL": {
								Value: OTelCollectorNodeLocalBaseUrlTest,
							},
							"OTEL_EXPORTER_OTLP_ENDPOINT": {
								Value: OTelCollectorNodeLocalBaseUrlTest,
							},
							"OTEL_EXPORTER_OTLP_PROTOCOL": {
								Value: common.ProtocolHttpProtobuf,
							},
							"OTEL_LOGS_EXPORTER": {
								Value: "none",
							},
							"OTEL_INJECTOR_K8S_NAMESPACE_NAME": {
								ValueFrom: "metadata.namespace",
							},
							"OTEL_INJECTOR_K8S_POD_NAME": {
								ValueFrom: "metadata.name",
							},
							"OTEL_INJECTOR_K8S_POD_UID": {
								ValueFrom: "metadata.uid",
							},
							"OTEL_INJECTOR_K8S_CONTAINER_NAME": {
								Value: "test-container-0",
							},
							"OTEL_INJECTOR_SERVICE_NAME": {
								ValueFrom: "metadata.labels['app.kubernetes.io/name']",
							},
							"OTEL_INJECTOR_SERVICE_NAMESPACE": {
								ValueFrom: "metadata.labels['app.kubernetes.io/part-of']",
							},
							"OTEL_INJECTOR_SERVICE_VERSION": {
								ValueFrom: "metadata.labels['app.kubernetes.io/version']",
							},
							"OTEL_INJECTOR_RESOURCE_ATTRIBUTES": {
								UnorderedCommaSeparatedValues: []string{
									"workload.only.1=workload-value-1",
									"workload.only.2=workload-value-2",
									"pod.and.workload=pod-value",
									"pod.only.1=pod-value-1",
									"pod.only.2=pod-value-2",
								},
							},
						},
					},
					{
						ContainerName:       "test-container-1",
						VolumeMounts:        3,
						Dash0VolumeMountIdx: 2,
						EnvVars: map[string]*EnvVarExpectation{
							"DASH0_NODE_IP": {
								ValueFrom: "status.hostIP",
							},
							"TEST0": {
								Value: "value",
							},
							"TEST1": {
								ValueFrom: "metadata.namespace",
							},
							"LD_PRELOAD": {
								Value: "/__otel_auto_instrumentation/injector/libotelinject.so",
							},
							"OTEL_INJECTOR_CONFIG_FILE": {
								Value: "/__otel_auto_instrumentation/injector/injector.conf",
							},
							"OTEL_JAVAAGENT_CONFIGURATION_FILE": {
								Value: "/__otel_auto_instrumentation/agents/jvm/otel-javaagent-defaults.properties",
							},
							"DASH0_OTEL_COLLECTOR_BASE_URL": {
								Value: OTelCollectorNodeLocalBaseUrlTest,
							},
							"OTEL_EXPORTER_OTLP_ENDPOINT": {
								Value: OTelCollectorNodeLocalBaseUrlTest,
							},
							"OTEL_EXPORTER_OTLP_PROTOCOL": {
								Value: common.ProtocolHttpProtobuf,
							},
							"OTEL_LOGS_EXPORTER": {
								Value: "none",
							},
							"OTEL_INJECTOR_K8S_NAMESPACE_NAME": {
								ValueFrom: "metadata.namespace",
							},
							"OTEL_INJECTOR_K8S_POD_NAME": {
								ValueFrom: "metadata.name",
							},
							"OTEL_INJECTOR_K8S_POD_UID": {
								ValueFrom: "metadata.uid",
							},
							"OTEL_INJECTOR_K8S_CONTAINER_NAME": {
								Value: "test-container-1",
							},
							"OTEL_INJECTOR_SERVICE_NAME": {
								ValueFrom: "metadata.labels['app.kubernetes.io/name']",
							},
							"OTEL_INJECTOR_SERVICE_NAMESPACE": {
								ValueFrom: "metadata.labels['app.kubernetes.io/part-of']",
							},
							"OTEL_INJECTOR_SERVICE_VERSION": {
								ValueFrom: "metadata.labels['app.kubernetes.io/version']",
							},
							"OTEL_INJECTOR_RESOURCE_ATTRIBUTES": {
								UnorderedCommaSeparatedValues: []string{
									"workload.only.1=workload-value-1",
									"workload.only.2=workload-value-2",
									"pod.and.workload=pod-value",
									"pod.only.1=pod-value-1",
									"pod.only.2=pod-value-2",
								},
							},
						},
					},
				},
			},
				IgnoreManagedFields,
			)
		})

		It("should update existing Dash0 artifacts in a deployment", func() {
			workload := DeploymentWithExistingDash0Artifacts(TestNamespaceName, DeploymentNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedDeployment(workload, PodSpecExpectations{
				Volumes:               3,
				Dash0VolumeIdx:        1,
				InitContainers:        3,
				Dash0InitContainerIdx: 1,
				Containers: []ContainerExpectations{
					{
						ContainerName:       "test-container-0",
						VolumeMounts:        2,
						Dash0VolumeMountIdx: 1,
						EnvVars: map[string]*EnvVarExpectation{
							"DASH0_NODE_IP": {
								ValueFrom: "status.hostIP",
							},
							"TEST0": {
								Value: "value",
							},
							"LD_PRELOAD": {
								// The operator does not support injecting into containers that already have LD_PRELOAD set via a
								// ValueFrom clause, thus this env var will not be modified.
								ValueFrom: "metadata.namespace",
							},
							"OTEL_INJECTOR_CONFIG_FILE": {
								Value: "/__otel_auto_instrumentation/injector/injector.conf",
							},
							"OTEL_JAVAAGENT_CONFIGURATION_FILE": {
								Value: "/__otel_auto_instrumentation/agents/jvm/otel-javaagent-defaults.properties",
							},
							"DASH0_OTEL_COLLECTOR_BASE_URL": {
								Value: OTelCollectorNodeLocalBaseUrlTest,
							},
							"OTEL_EXPORTER_OTLP_ENDPOINT": {
								Value: OTelCollectorNodeLocalBaseUrlTest,
							},
							"OTEL_EXPORTER_OTLP_PROTOCOL": {
								Value: common.ProtocolHttpProtobuf,
							},
							"OTEL_LOGS_EXPORTER": {
								Value: "none",
							},
							"OTEL_INJECTOR_K8S_NAMESPACE_NAME": {
								ValueFrom: "metadata.namespace",
							},
							"OTEL_INJECTOR_K8S_POD_NAME": {
								ValueFrom: "metadata.name",
							},
							"OTEL_INJECTOR_K8S_POD_UID": {
								ValueFrom: "metadata.uid",
							},
							"OTEL_INJECTOR_K8S_CONTAINER_NAME": {
								Value: "test-container-0",
							},
						},
					},
					{
						ContainerName:       "test-container-1",
						VolumeMounts:        3,
						Dash0VolumeMountIdx: 1,
						EnvVars: map[string]*EnvVarExpectation{
							"DASH0_NODE_IP": {
								ValueFrom: "status.hostIP",
							},
							"LD_PRELOAD": {
								Value: "/__otel_auto_instrumentation/injector/libotelinject.so third_party_preload.so another_third_party_preload.so",
							},
							"OTEL_INJECTOR_CONFIG_FILE": {
								Value: "/__otel_auto_instrumentation/injector/injector.conf",
							},
							"OTEL_JAVAAGENT_CONFIGURATION_FILE": {
								Value: "/__otel_auto_instrumentation/agents/jvm/otel-javaagent-defaults.properties",
							},
							"DASH0_OTEL_COLLECTOR_BASE_URL": {
								Value: OTelCollectorNodeLocalBaseUrlTest,
							},
							"OTEL_EXPORTER_OTLP_ENDPOINT": {
								Value: OTelCollectorNodeLocalBaseUrlTest,
							},
							"OTEL_EXPORTER_OTLP_PROTOCOL": {
								Value: common.ProtocolHttpProtobuf,
							},
							"OTEL_LOGS_EXPORTER": {
								Value: "none",
							},
							"OTEL_INJECTOR_K8S_NAMESPACE_NAME": {
								ValueFrom: "metadata.namespace",
							},
							"OTEL_INJECTOR_K8S_POD_NAME": {
								ValueFrom: "metadata.name",
							},
							"OTEL_INJECTOR_K8S_POD_UID": {
								ValueFrom: "metadata.uid",
							},
							"OTEL_INJECTOR_K8S_CONTAINER_NAME": {
								Value: "test-container-1",
							},
							"TEST4": {
								Value: "value",
							},
						},
					},
				},
			},
				IgnoreManagedFields,
			)
		})

		It("should instrument a basic job", func() {
			workload := BasicJob(TestNamespaceName, JobNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyJob(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedJob(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		})

		It("should instrument a basic ownerless pod", func() {
			workload := BasicPod(TestNamespaceName, PodNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyPod(workload, nil)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedPod(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		})

		It("should instrument a basic pod with an unrecognized owner", func() {
			workload := BasicPod(TestNamespaceName, PodNamePrefix)
			workload.ObjectMeta.OwnerReferences = []metav1.OwnerReference{{
				APIVersion: "core.strimzi.io/v1beta2",
				Kind:       "StrimziPodSet",
			}}
			modificationResult := workloadModifierInitCnt.ModifyPod(workload, nil)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedPod(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		})

		DescribeTable("should not instrument a basic pod owned by another higher level workload", func(owner metav1.TypeMeta) {
			workload := BasicPod(TestNamespaceName, PodNamePrefix)
			workload.ObjectMeta.OwnerReferences = []metav1.OwnerReference{{
				APIVersion: owner.APIVersion,
				Kind:       owner.Kind,
			}}
			modificationResult := workloadModifierInitCnt.ModifyPod(workload, nil)

			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"The workload is part of a higher order workload that will be instrumented by the webhook, no modification by the actor is necessary."))
			VerifyUnmodifiedPod(workload)
		}, Entry("owned by a DaemonSet", util.K8sTypeMetaDaemonSet),
			Entry("owned by a ReplicaSet", util.K8sTypeMetaReplicaSet),
			Entry("owned by a StatefulSet", util.K8sTypeMetaStatefulSet),
			Entry("owned by a CronJob", util.K8sTypeMetaCronJob),
			Entry("owned by a Job", util.K8sTypeMetaJob),
		)

		DescribeTable("should instrument a basic pod owned by another higher level workload with instrumentWorkloads.mode=pods", func(owner metav1.TypeMeta) {
			config := util.NewClusterInstrumentationConfig(
				TestImages,
				PossibleCollectorUrlsTest,
				OTelCollectorNodeLocalBaseUrlTest,
				util.ExtraConfigDefaults,
				dash0v1alpha1.InstrumentationDeliveryInitContainer,
				nil,
				false,
				nil,
				true,
				true,
			)
			namespaceConfig := DefaultNamespaceInstrumentationConfig
			namespaceConfig.InstrumentPods = true
			modifier := NewResourceModifier(config, namespaceConfig, testActor, logger)
			workload := BasicPod(TestNamespaceName, PodNamePrefix)
			workload.ObjectMeta.OwnerReferences = []metav1.OwnerReference{{
				APIVersion: owner.APIVersion,
				Kind:       owner.Kind,
			}}
			modificationResult := modifier.ModifyPod(workload, nil)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedPod(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		}, Entry("owned by a DaemonSet", util.K8sTypeMetaDaemonSet),
			Entry("owned by a ReplicaSet", util.K8sTypeMetaReplicaSet),
			Entry("owned by a StatefulSet", util.K8sTypeMetaStatefulSet),
			Entry("owned by a CronJob", util.K8sTypeMetaCronJob),
			Entry("owned by a Job", util.K8sTypeMetaJob),
		)

		It("should instrument a basic ownerless replica set", func() {
			workload := BasicReplicaSet(TestNamespaceName, ReplicaSetNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyReplicaSet(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedReplicaSet(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		})

		It("should instrument a basic replica set owned by an unrecognized type", func() {
			workload := BasicReplicaSet(TestNamespaceName, ReplicaSetNamePrefix)
			workload.ObjectMeta.OwnerReferences = []metav1.OwnerReference{{
				APIVersion: "something.com/v2alpha47",
				Kind:       "SomeKind",
			}}
			modificationResult := workloadModifierInitCnt.ModifyReplicaSet(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedReplicaSet(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		})

		It("should not instrument a basic replica set that is owned by a deployment", func() {
			workload := ReplicaSetOwnedByDeployment(TestNamespaceName, ReplicaSetNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyReplicaSet(workload)

			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"The workload is part of a higher order workload that will be instrumented by the webhook, no modification by the actor is necessary."))
			VerifyUnmodifiedReplicaSet(workload)
		})

		It("should instrument a basic stateful set", func() {
			workload := BasicStatefulSet(TestNamespaceName, StatefulSetNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyStatefulSet(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyModifiedStatefulSet(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		})

		It("should not try to instrument Windows workloads", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			workload.Spec.Template.Spec.NodeSelector = map[string]string{
				util.KubernetesIoOs: "windows",
			}
			modificationResult := workloadModifierInitCnt.ModifyDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"The actor has not modified this workload since it seems to be targeting a non-Linux operating " +
					"system, workload modifications are only supported for Linux workloads. " +
					"Details: pod.spec.nodeSelector: \"kubernetes.io/os=windows\""))
			VerifyUnmodifiedDeployment(workload)
		})

		It("should not instrument workloads with init container where a container's ephemeral-storage limit is below the threshold", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			workload.Spec.Template.Spec.Containers[0].Resources.Limits = corev1.ResourceList{
				corev1.ResourceEphemeralStorage: resource.MustParse("100M"),
			}
			modificationResult := workloadModifierInitCnt.ModifyDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"The actor has not modified this workload since container \"test-container-0\" has an ephemeral-storage " +
					"limit of 100M, which is below the required threshold of 500M. The Dash0 init-container instrumentation " +
					"requires at least 500M of ephemeral storage, raise the limit or remove it to enable instrumentation, or " +
					"use image volume instrumentation delivery."))
			VerifyUnmodifiedDeployment(workload)
		})

		It("should not suggest image volume delivery on GKE Autopilot below the minimum GKE version when a container's ephemeral-storage limit is below the threshold", func() {
			gkeAutopilotConfig := util.NewClusterInstrumentationConfig(
				TestImages,
				PossibleCollectorUrlsTest,
				OTelCollectorNodeLocalBaseUrlTest,
				util.ExtraConfigDefaults,
				dash0v1alpha1.InstrumentationDeliveryImageVolume,
				nil,
				false,
				nil,
				true,
				true,
			)
			gkeAutopilotConfig.IsGkeAutopilot = true
			gkeAutopilotConfig.SetKubernetesVersions(
				cluster.KubernetesVersionInfo{
					Version:    cluster.KubernetesVersion{Major: 1, Minor: 36},
					Detected:   true,
					GkeVersion: &cluster.GkeVersion{Major: 1, Minor: 36, Patch: 6, Build: 1000},
				},
				cluster.NewMinimumKubeletVersionDetector(),
			)
			modifier := NewResourceModifier(gkeAutopilotConfig, DefaultNamespaceInstrumentationConfig, testActor, logger)
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			workload.Spec.Template.Spec.Containers[0].Resources.Limits = corev1.ResourceList{
				corev1.ResourceEphemeralStorage: resource.MustParse("100M"),
			}
			modificationResult := modifier.ModifyDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"The actor has not modified this workload since container \"test-container-0\" has an ephemeral-storage " +
					"limit of 100M, which is below the required threshold of 500M. The Dash0 init-container instrumentation " +
					"requires at least 500M of ephemeral storage, raise the limit or remove it to enable instrumentation."))
			VerifyUnmodifiedDeployment(workload)
		})

		It("should instrument workloads with image volume even if a container's ephemeral-storage limit is below the threshold", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			workload.Spec.Template.Spec.Containers[0].Resources.Limits = corev1.ResourceList{
				corev1.ResourceEphemeralStorage: resource.MustParse("100M"),
			}
			modificationResult := workloadModifierImgVol.ModifyDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
		})

		It("should instrument workloads where the ephemeral-storage limit equals the threshold", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			workload.Spec.Template.Spec.Containers[0].Resources.Limits = corev1.ResourceList{
				corev1.ResourceEphemeralStorage: resource.MustParse("500M"),
			}
			modificationResult := workloadModifierInitCnt.ModifyDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
		})

		It("should instrument workloads where the ephemeral-storage limit is only set on an init container", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			workload.Spec.Template.Spec.InitContainers = []corev1.Container{{
				Name:  "user-init-container",
				Image: "ubuntu",
				Resources: corev1.ResourceRequirements{
					Limits: corev1.ResourceList{
						corev1.ResourceEphemeralStorage: resource.MustParse("10M"),
					},
				},
			}}
			modificationResult := workloadModifierInitCnt.ModifyDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
		})
	})

	Context("when instrumenting workloads multiple times (instrumentation needs to be idempotent)", func() {
		It("cron job instrumentation needs to be idempotent", func() {
			workload := BasicCronJob(TestNamespaceName, CronJobNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyCronJob(workload)
			Expect(modificationResult.HasBeenModified).To(BeTrue())
			instrumentedOnce := workload.DeepCopy()
			modificationResult = workloadModifierInitCnt.ModifyCronJob(workload)
			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"Dash0 instrumentation was already present on this workload, no modification by the actor is necessary."))
			VerifyModifiedCronJob(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
			Expect(reflect.DeepEqual(instrumentedOnce, workload)).To(BeTrue())
		})

		It("daemon set instrumentation needs to be idempotent", func() {
			workload := BasicDaemonSet(TestNamespaceName, DaemonSetNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyDaemonSet(workload)
			Expect(modificationResult.HasBeenModified).To(BeTrue())
			instrumentedOnce := workload.DeepCopy()
			modificationResult = workloadModifierInitCnt.ModifyDaemonSet(workload)
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"Dash0 instrumentation was already present on this workload, no modification by the actor is necessary."))
			VerifyModifiedDaemonSet(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
			Expect(reflect.DeepEqual(instrumentedOnce, workload)).To(BeTrue())
		})

		It("deployment instrumentation needs to be idempotent", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyDeployment(workload)
			Expect(modificationResult.HasBeenModified).To(BeTrue())
			instrumentedOnce := workload.DeepCopy()
			modificationResult = workloadModifierInitCnt.ModifyDeployment(workload)
			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"Dash0 instrumentation was already present on this workload, no modification by the actor is necessary."))
			VerifyModifiedDeployment(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
			Expect(reflect.DeepEqual(instrumentedOnce, workload)).To(BeTrue())
		})

		It("job instrumentation needs to be idempotent", func() {
			workload := BasicJob(TestNamespaceName, JobNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyJob(workload)
			Expect(modificationResult.HasBeenModified).To(BeTrue())
			instrumentedOnce := workload.DeepCopy()
			modificationResult = workloadModifierInitCnt.ModifyJob(workload)
			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"Dash0 instrumentation was already present on this workload, no modification by the actor is necessary."))
			VerifyModifiedJob(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
			Expect(reflect.DeepEqual(instrumentedOnce, workload)).To(BeTrue())
		})

		It("ownerless pod instrumentation needs to be idempotent", func() {
			workload := BasicPod(TestNamespaceName, PodNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyPod(workload, nil)
			Expect(modificationResult.HasBeenModified).To(BeTrue())
			instrumentedOnce := workload.DeepCopy()
			modificationResult = workloadModifierInitCnt.ModifyPod(workload, nil)
			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"Dash0 instrumentation was already present on this workload, no modification by the actor is necessary."))
			VerifyModifiedPod(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
			Expect(reflect.DeepEqual(instrumentedOnce, workload)).To(BeTrue())
		})

		It("ownerless replica set instrumentation needs to be idempotent", func() {
			workload := BasicReplicaSet(TestNamespaceName, ReplicaSetNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyReplicaSet(workload)
			Expect(modificationResult.HasBeenModified).To(BeTrue())
			instrumentedOnce := workload.DeepCopy()
			modificationResult = workloadModifierInitCnt.ModifyReplicaSet(workload)
			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"Dash0 instrumentation was already present on this workload, no modification by the actor is necessary."))
			VerifyModifiedReplicaSet(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
			Expect(reflect.DeepEqual(instrumentedOnce, workload)).To(BeTrue())
		})

		It("stateful set instrumentation needs to be idempotent", func() {
			workload := BasicStatefulSet(TestNamespaceName, StatefulSetNamePrefix)
			modificationResult := workloadModifierInitCnt.ModifyStatefulSet(workload)
			Expect(modificationResult.HasBeenModified).To(BeTrue())
			instrumentedOnce := workload.DeepCopy()
			modificationResult = workloadModifierInitCnt.ModifyStatefulSet(workload)
			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"Dash0 instrumentation was already present on this workload, no modification by the actor is necessary."))
			VerifyModifiedStatefulSet(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
			Expect(reflect.DeepEqual(instrumentedOnce, workload)).To(BeTrue())
		})
	})

	Context("when the instrumentation delivery mode changes between reconciliations", func() {
		It("should clean up init container artifacts when re-instrumenting init-container -> image-volume", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)

			firstResult := workloadModifierInitCnt.ModifyDeployment(workload)
			Expect(firstResult.HasBeenModified).To(BeTrue())
			VerifyModifiedDeployment(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)

			secondResult := workloadModifierImgVol.ModifyDeployment(workload)
			Expect(secondResult.HasBeenModified).To(BeTrue())
			// The end state must match what would result from instrumenting via image-volume delivery from scratch:
			// no dash0-instrumentation init container, no safe-to-evict-local-volumes annotation, the volume
			// switched from emptyDir to image, and the container volume mount carries the image-volume SubPath.
			VerifyModifiedDeployment(
				workload, BasicInstrumentedPodSpecExpectationsWithImageVolume(), IgnoreManagedFields)
			Expect(workload.Spec.Template.Spec.InitContainers).To(BeEmpty())
			Expect(workload.Spec.Template.Annotations).
				NotTo(HaveKey(safeToEviceLocalVolumesAnnotationName))
		})

		It("should produce a correct image-volume->init-container layout when re-instrumenting", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)

			firstResult := workloadModifierImgVol.ModifyDeployment(workload)
			Expect(firstResult.HasBeenModified).To(BeTrue())
			VerifyModifiedDeployment(
				workload, BasicInstrumentedPodSpecExpectationsWithImageVolume(), IgnoreManagedFields)

			secondResult := workloadModifierInitCnt.ModifyDeployment(workload)
			Expect(secondResult.HasBeenModified).To(BeTrue())
			// The end state must match what would result from instrumenting via init-container delivery from
			// scratch: the dash0-instrumentation init container is added, the safe-to-evict-local-volumes
			// annotation lists the Dash0 volume, the volume switched from image to emptyDir, and the container
			// volume mount no longer has the image-volume SubPath.
			VerifyModifiedDeployment(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		})
	})

	Context("when reverting workloads", func() {
		It("should remove Dash0 from an instrumented cron job", func() {
			workload := InstrumentedCronJob(TestNamespaceName, CronJobNamePrefix)
			modificationResult := workloadModifierInitCnt.RevertCronJob(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyUnmodifiedCronJob(workload)
		})

		It("should remove Dash0 from an instrumented daemon set", func() {
			workload := InstrumentedDaemonSet(TestNamespaceName, DaemonSetNamePrefix)
			modificationResult := workloadModifierInitCnt.RevertDaemonSet(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyUnmodifiedDaemonSet(workload)
		})

		It("should remove Dash0 from an instrumented deployment", func() {
			workload := InstrumentedDeployment(TestNamespaceName, DeploymentNamePrefix)
			modificationResult := workloadModifierInitCnt.RevertDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyUnmodifiedDeployment(workload)
		})

		It("should remove Dash0 from an instrumented deployment that has multiple containers, and already has volumes and init containers previous to being instrumented", func() {
			workload := InstrumentedDeploymentWithMoreBellsAndWhistles(TestNamespaceName, DeploymentNamePrefix)
			modificationResult := workloadModifierInitCnt.RevertDeployment(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyRevertedDeployment(workload, PodSpecExpectations{
				Volumes:               2,
				Dash0VolumeIdx:        -1,
				InitContainers:        2,
				Dash0InitContainerIdx: -1,
				Containers: []ContainerExpectations{
					{
						ContainerName:       "test-container-0",
						VolumeMounts:        1,
						Dash0VolumeMountIdx: -1,
						EnvVars: map[string]*EnvVarExpectation{
							"TEST0": {
								Value: "value",
							},
							"LD_PRELOAD": {
								Value: "/some/preload.so /another/preload.so",
							},
						},
					},
					{
						ContainerName:       "test-container-1",
						VolumeMounts:        2,
						Dash0VolumeMountIdx: -1,
						EnvVars: map[string]*EnvVarExpectation{
							"TEST0": {
								Value: "value",
							},
							"TEST1": {
								ValueFrom: "metadata.namespace",
							},
						},
					},
				},
			})
		})

		It("should remove Dash0 from an instrumented ownerless replica set", func() {
			workload := InstrumentedReplicaSet(TestNamespaceName, ReplicaSetNamePrefix)
			modificationResult := workloadModifierInitCnt.RevertReplicaSet(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyUnmodifiedReplicaSet(workload)
		})

		It("should remove Dash0 from an instrumented pod", func() {
			workload := InstrumentedPod(TestNamespaceName, PodNamePrefix)
			modificationResult := workloadModifierInitCnt.RevertPod(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyUnmodifiedPod(workload)
		})

		It("should only remove the labels from a pod for which an instrumentation attempt has failed", func() {
			workload := BasicPod(TestNamespaceName, PodNamePrefix)
			AddLabel(&workload.ObjectMeta, util.InstrumentedLabelKey, "false")
			modificationResult := workloadModifierInitCnt.RevertPod(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyUnmodifiedPod(workload)
		})

		It("should not modify a pod that is not instrumented", func() {
			workload := BasicPod(TestNamespaceName, PodNamePrefix)
			modificationResult := workloadModifierInitCnt.RevertPod(workload)

			Expect(modificationResult.HasBeenModified).To(BeFalse())
			VerifyUnmodifiedPod(workload)
		})

		It("should remove Dash0 from a replica set owned by an unrecognized type", func() {
			workload := InstrumentedReplicaSet(TestNamespaceName, ReplicaSetNamePrefix)
			workload.ObjectMeta.OwnerReferences = []metav1.OwnerReference{{
				APIVersion: "something.com/v2alpha47",
				Kind:       "SomeKind",
			}}
			modificationResult := workloadModifierInitCnt.RevertReplicaSet(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyUnmodifiedReplicaSet(workload)
		})

		It("should not remove Dash0 from a replica set that is owned by a deployment", func() {
			workload := InstrumentedReplicaSetOwnedByDeployment(TestNamespaceName, ReplicaSetNamePrefix)
			modificationResult := workloadModifierInitCnt.RevertReplicaSet(workload)

			Expect(modificationResult.HasBeenModified).To(BeFalse())
			Expect(modificationResult.RenderReasonMessage(testActor)).To(Equal(
				"The workload is part of a higher order workload that will be instrumented by the webhook, no modification by the actor is necessary."))
			VerifyModifiedReplicaSet(workload, BasicInstrumentedPodSpecExpectations(), IgnoreManagedFields)
		})

		It("should remove Dash0 from an instrumented stateful set", func() {
			workload := InstrumentedStatefulSet(TestNamespaceName, StatefulSetNamePrefix)
			modificationResult := workloadModifierInitCnt.RevertStatefulSet(workload)

			Expect(modificationResult.HasBeenModified).To(BeTrue())
			VerifyUnmodifiedStatefulSet(workload)
		})
	})

	Context("individual modification functions", func() {
		ctx := context.Background()
		logger := logd.FromContext(ctx)
		workloadModifier := NewResourceModifier(
			clusterInstrumentationConfigWithInitContainer,
			DefaultNamespaceInstrumentationConfig,
			testActor,
			logger,
		)

		type instrumentationDeliveryTest struct {
			instrumentationDelivery cluster.ResolvedInstrumentationDelivery
		}

		DescribeTable("should attach the instrumentation either via init container or image volume",
			func(testConfig instrumentationDeliveryTest) {
				config := clusterInstrumentationConfigWithInitContainer
				if testConfig.instrumentationDelivery == cluster.ResolvedInstrumentationDeliveryImageVolume {
					config = clusterInstrumentationConfigWithImageVolumes
				}
				modifier := NewResourceModifier(
					config,
					DefaultNamespaceInstrumentationConfig,
					testActor,
					logger,
				)

				podSpec := &corev1.PodSpec{
					Containers: []corev1.Container{{Name: "test-container-0"}},
				}
				podMeta := &metav1.ObjectMeta{}

				modifier.modifyPodSpec(podSpec, &metav1.ObjectMeta{}, podMeta)

				Expect(podSpec.Volumes).To(HaveLen(1))
				volume := podSpec.Volumes[0]
				Expect(volume.Name).To(Equal(dash0VolumeName))

				mounts := podSpec.Containers[0].VolumeMounts
				Expect(mounts).To(HaveLen(1))
				Expect(mounts[0].Name).To(Equal(dash0VolumeName))
				Expect(mounts[0].MountPath).To(Equal(otelAutoInstrumentationBaseDirectory))
				Expect(mounts[0].ReadOnly).To(BeTrue())

				if testConfig.instrumentationDelivery == cluster.ResolvedInstrumentationDeliveryImageVolume {
					Expect(volume.EmptyDir).To(BeNil())
					Expect(volume.Image).NotTo(BeNil())
					Expect(volume.Image.Reference).To(Equal(InitContainerImageTest))
					Expect(podSpec.InitContainers).To(BeEmpty())
					Expect(mounts[0].SubPath).To(Equal(imageVolumeSubPath))
					Expect(podMeta.Annotations).ToNot(HaveKey(safeToEviceLocalVolumesAnnotationName))
				} else {
					Expect(volume.EmptyDir).NotTo(BeNil())
					Expect(volume.Image).To(BeNil())
					Expect(podSpec.InitContainers).To(HaveLen(1))
					Expect(podSpec.InitContainers[0].Name).To(Equal(initContainerName))
					Expect(podSpec.InitContainers[0].Image).To(Equal(InitContainerImageTest))
					Expect(podSpec.InitContainers[0].VolumeMounts).To(HaveLen(1))
					Expect(podSpec.InitContainers[0].VolumeMounts[0].Name).To(Equal(dash0VolumeName))
					Expect(podSpec.InitContainers[0].VolumeMounts[0].MountPath).To(
						Equal(otelAutoInstrumentationBaseDirectory))
					Expect(mounts[0].SubPath).To(BeEmpty())
					Expect(podMeta.Annotations[safeToEviceLocalVolumesAnnotationName]).To(Equal(dash0VolumeName))
				}
			},
			Entry("via init container", instrumentationDeliveryTest{
				instrumentationDelivery: cluster.ResolvedInstrumentationDeliveryInitContainer,
			}),
			Entry("via image volume", instrumentationDeliveryTest{
				instrumentationDelivery: cluster.ResolvedInstrumentationDeliveryImageVolume,
			}),
		)

		It("pins the init container runAsUser/runAsGroup to 13020 when not on OpenShift", func() {
			modifier := NewResourceModifier(
				clusterInstrumentationConfigWithInitContainer,
				DefaultNamespaceInstrumentationConfig,
				testActor,
				logger,
			)
			podSpec := &corev1.PodSpec{Containers: []corev1.Container{{Name: "test-container-0"}}}
			modifier.modifyPodSpec(podSpec, &metav1.ObjectMeta{}, &metav1.ObjectMeta{})

			Expect(podSpec.InitContainers).To(HaveLen(1))
			sc := podSpec.InitContainers[0].SecurityContext
			Expect(sc).ToNot(BeNil())
			Expect(*sc.RunAsUser).To(Equal(int64(13020)))
			Expect(*sc.RunAsGroup).To(Equal(int64(13020)))
		})

		It("drops the init container runAsUser/runAsGroup on OpenShift so the SCC can assign an in-range UID", func() {
			osConfig := util.NewClusterInstrumentationConfig(
				TestImages,
				PossibleCollectorUrlsTest,
				OTelCollectorNodeLocalBaseUrlTest,
				util.ExtraConfigDefaults,
				dash0v1alpha1.InstrumentationDeliveryInitContainer,
				nil,
				false,
				nil,
				true,
				true,
			)
			osConfig.IsOpenShift = true
			modifier := NewResourceModifier(osConfig, DefaultNamespaceInstrumentationConfig, testActor, logger)

			podSpec := &corev1.PodSpec{Containers: []corev1.Container{{Name: "test-container-0"}}}
			modifier.modifyPodSpec(podSpec, &metav1.ObjectMeta{}, &metav1.ObjectMeta{})

			Expect(podSpec.InitContainers).To(HaveLen(1))
			sc := podSpec.InitContainers[0].SecurityContext
			Expect(sc).ToNot(BeNil())
			Expect(sc.RunAsUser).To(BeNil())
			Expect(sc.RunAsGroup).To(BeNil())
		})

		It("applies the init container resources from the operator configuration resource", func() {
			extraConfig := util.ExtraConfigDefaults
			extraConfig.InstrumentationInitContainerResources = util.ResourceRequirementsWithGoMemLimit{
				Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")},
			}
			config := util.NewClusterInstrumentationConfig(
				TestImages,
				PossibleCollectorUrlsTest,
				OTelCollectorNodeLocalBaseUrlTest,
				extraConfig,
				dash0v1alpha1.InstrumentationDeliveryInitContainer,
				nil,
				false,
				nil,
				true,
				true,
			)
			modifier := NewResourceModifier(config, DefaultNamespaceInstrumentationConfig, testActor, logger)

			podSpec := &corev1.PodSpec{Containers: []corev1.Container{{Name: "test-container-0"}}}
			modifier.modifyPodSpec(podSpec, &metav1.ObjectMeta{}, &metav1.ObjectMeta{})
			Expect(podSpec.InitContainers).To(HaveLen(1))
			Expect(podSpec.InitContainers[0].Resources.Limits.Memory().String()).To(Equal("128Mi"))

			config.UpdateInstrumentationInitContainerResources(&corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m")},
			})
			podSpec = &corev1.PodSpec{Containers: []corev1.Container{{Name: "test-container-0"}}}
			modifier.modifyPodSpec(podSpec, &metav1.ObjectMeta{}, &metav1.ObjectMeta{})
			Expect(podSpec.InitContainers).To(HaveLen(1))
			Expect(podSpec.InitContainers[0].Resources).To(Equal(corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m")},
			}))
		})

		type detectNonLinuxPodTest struct {
			podSpec         corev1.PodSpec
			expectedMessage *string
		}

		DescribeTable("should detect non-Linux pods heuristically based on pod OS, node selectors or node affinities",
			func(testConfig detectNonLinuxPodTest) {
				result := workloadModifier.checkEligibleForModification(&testConfig.podSpec)
				if testConfig.expectedMessage == nil {
					Expect(result).To(BeNil())
				} else {
					Expect(*result).ToNot(BeNil())
					Expect(result.HasBeenModified).To(BeFalse())
					message := result.RenderReasonMessage(testActor)
					Expect(message).To(Equal(*testConfig.expectedMessage))
				}
			},
			Entry("should deem pod spec without any OS specification eligible", detectNonLinuxPodTest{
				podSpec:         corev1.PodSpec{},
				expectedMessage: nil,
			}),
			Entry("should deem pod spec with Linux pod OS eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					OS: &corev1.PodOS{
						Name: corev1.Linux,
					},
				},
				expectedMessage: nil,
			}),
			Entry("should deem pod spec with Windows pod OS non-eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					OS: &corev1.PodOS{
						Name: corev1.Windows,
					},
				},
				expectedMessage: new(
					"The actor has not modified this workload since it seems to be targeting a non-Linux operating " +
						"system, workload modifications are only supported for Linux workloads. Details: " +
						"pod.spec.os.name: \"windows\"",
				),
			}),
			Entry("should deem pod spec with random pod OS non-eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					OS: &corev1.PodOS{
						Name: "whatever",
					},
				},
				expectedMessage: new(
					"The actor has not modified this workload since it seems to be targeting a non-Linux operating " +
						"system, workload modifications are only supported for Linux workloads. Details: " +
						"pod.spec.os.name: \"whatever\""),
			}),
			Entry("should deem pod spec with unrelated node selectors eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					NodeSelector: map[string]string{
						"some-label":    "some-value",
						"another-label": "another-value",
					},
				},
				expectedMessage: nil,
			}),
			Entry("should deem pod spec with Linux node selector eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					NodeSelector: map[string]string{
						util.KubernetesIoOs: "linux",
					},
				},
				expectedMessage: nil,
			}),
			Entry("should deem pod spec with Windows node selector non-eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					NodeSelector: map[string]string{
						util.KubernetesIoOs: "windows",
					},
				},
				expectedMessage: new(
					"The actor has not modified this workload since it seems to be targeting a non-Linux operating " +
						"system, workload modifications are only supported for Linux workloads. " +
						"Details: pod.spec.nodeSelector: \"kubernetes.io/os=windows\"",
				),
			}),
			Entry("should deem pod spec with empty Affinity struct eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					Affinity: &corev1.Affinity{},
				},
				expectedMessage: nil,
			}),
			Entry("should deem pod spec with empty NodeAffinity struct eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					Affinity: &corev1.Affinity{
						NodeAffinity: &corev1.NodeAffinity{},
					},
				},
				expectedMessage: nil,
			}),
			Entry("should deem pod spec with only PreferredDuringSchedulingIgnoredDuringExecution node affinities eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					Affinity: &corev1.Affinity{
						NodeAffinity: &corev1.NodeAffinity{
							PreferredDuringSchedulingIgnoredDuringExecution: []corev1.PreferredSchedulingTerm{
								{Preference: corev1.NodeSelectorTerm{}},
							},
						},
					},
				},
				expectedMessage: nil,
			}),
			Entry("should deem pod spec with unrelated RequiredDuringSchedulingIgnoredDuringExecution node affinities eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					Affinity: &corev1.Affinity{
						NodeAffinity: &corev1.NodeAffinity{
							RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{Key: "some-label", Operator: corev1.NodeSelectorOpIn, Values: []string{"label-value"}},
										},
										MatchFields: []corev1.NodeSelectorRequirement{
											{Key: "field", Operator: corev1.NodeSelectorOpIn, Values: []string{"field-value"}},
										},
									},
								},
							},
						},
					},
				},
				expectedMessage: nil,
			}),
			Entry("should deem pod spec with Linux node affinities via operator 'In' eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					Affinity: &corev1.Affinity{
						NodeAffinity: &corev1.NodeAffinity{
							RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{Key: "some-label1", Operator: corev1.NodeSelectorOpIn, Values: []string{"label-value1"}},
											{Key: util.KubernetesIoOs, Operator: corev1.NodeSelectorOpIn, Values: []string{"windows", "linux"}},
											{Key: "some-label2", Operator: corev1.NodeSelectorOpIn, Values: []string{"label-value2"}},
										},
									},
								},
							},
						},
					},
				},
				expectedMessage: nil,
			}),
			Entry("should deem pod spec with non-Linux node affinities via operator 'In' non-eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					Affinity: &corev1.Affinity{
						NodeAffinity: &corev1.NodeAffinity{
							RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{Key: "some-label1", Operator: corev1.NodeSelectorOpIn, Values: []string{"label-value1"}},
											{Key: util.KubernetesIoOs, Operator: corev1.NodeSelectorOpIn, Values: []string{"some-operating-system", "windows"}},
											{Key: "some-label2", Operator: corev1.NodeSelectorOpIn, Values: []string{"label-value2"}},
										},
									},
								},
							},
						},
					},
				},
				expectedMessage: new(
					"The actor has not modified this workload since it seems to be targeting a non-Linux operating " +
						"system, workload modifications are only supported for Linux workloads. " +
						"Details: pod.spec.affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution." +
						"nodeSelectorTerms.matchExpression: key: \"kubernetes.io/os\", operator: \"In\", " +
						"values: \"[some-operating-system windows]\"",
				),
			}),
			Entry("should deem pod spec with Linux node affinities via operator 'NotIn' eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					Affinity: &corev1.Affinity{
						NodeAffinity: &corev1.NodeAffinity{
							RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{Key: "some-label1", Operator: corev1.NodeSelectorOpIn, Values: []string{"label-value1"}},
											{Key: util.KubernetesIoOs, Operator: corev1.NodeSelectorOpNotIn, Values: []string{"windows", "some-operating-system"}},
											{Key: "some-label2", Operator: corev1.NodeSelectorOpIn, Values: []string{"label-value2"}},
										},
									},
								},
							},
						},
					},
				},
				expectedMessage: nil,
			}),
			Entry("should deem pod spec with non-Linux node affinities via operator 'NotIn' non-eligible", detectNonLinuxPodTest{
				podSpec: corev1.PodSpec{
					Affinity: &corev1.Affinity{
						NodeAffinity: &corev1.NodeAffinity{
							RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{Key: "some-label1", Operator: corev1.NodeSelectorOpIn, Values: []string{"label-value1"}},
											{Key: util.KubernetesIoOs, Operator: corev1.NodeSelectorOpNotIn, Values: []string{"linux", "some-operating-system"}},
											{Key: "some-label2", Operator: corev1.NodeSelectorOpIn, Values: []string{"label-value2"}},
										},
									},
								},
							},
						},
					},
				},
				expectedMessage: new(
					"The actor has not modified this workload since it seems to be targeting a non-Linux operating " +
						"system, workload modifications are only supported for Linux workloads. " +
						"Details: pod.spec.affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution." +
						"nodeSelectorTerms.matchExpression: key: \"kubernetes.io/os\", operator: \"NotIn\", " +
						"values: \"[linux some-operating-system]\"",
				),
			}),
		)

		type ephemeralStorageLimitTest struct {
			// Per-container ephemeral-storage limit, parsed via resource.MustParse. Empty string means "no limit set".
			containerLimits []string
			expectedMessage *string
		}

		buildPodSpec := func(containerLimits []string) corev1.PodSpec {
			containers := make([]corev1.Container, len(containerLimits))
			for i, limitStr := range containerLimits {
				containers[i] = corev1.Container{
					Name:  fmt.Sprintf("c%d", i),
					Image: "ubuntu",
				}
				if limitStr != "" {
					containers[i].Resources.Limits = corev1.ResourceList{
						corev1.ResourceEphemeralStorage: resource.MustParse(limitStr),
					}
				}
			}
			return corev1.PodSpec{Containers: containers}
		}

		DescribeTable("should detect containers with too-low ephemeral-storage limits",
			func(testConfig ephemeralStorageLimitTest) {
				podSpec := buildPodSpec(testConfig.containerLimits)
				result := workloadModifier.checkEligibleForModification(&podSpec)
				if testConfig.expectedMessage == nil {
					Expect(result).To(BeNil())
				} else {
					Expect(result).ToNot(BeNil())
					Expect(result.HasBeenModified).To(BeFalse())
					Expect(result.RenderReasonMessage(testActor)).To(Equal(*testConfig.expectedMessage))
				}
			},
			Entry("no ephemeral-storage limit set is eligible", ephemeralStorageLimitTest{
				containerLimits: []string{""},
				expectedMessage: nil,
			}),
			Entry("ephemeral-storage limit equal to the threshold is eligible", ephemeralStorageLimitTest{
				containerLimits: []string{"500M"},
				expectedMessage: nil,
			}),
			Entry("ephemeral-storage limit above the threshold is eligible", ephemeralStorageLimitTest{
				containerLimits: []string{"1Gi"},
				expectedMessage: nil,
			}),
			Entry("ephemeral-storage limit below the threshold is non-eligible", ephemeralStorageLimitTest{
				containerLimits: []string{"100M"},
				expectedMessage: new(
					"The actor has not modified this workload since container \"c0\" has an ephemeral-storage limit " +
						"of 100M, which is below the required threshold of 500M. The Dash0 init-container instrumentation " +
						"requires at least 500M of ephemeral storage, raise the limit or remove it to enable " +
						"instrumentation, or use image volume instrumentation delivery.",
				),
			}),
			Entry("ephemeral-storage limit just below the threshold is non-eligible", ephemeralStorageLimitTest{
				containerLimits: []string{"499999999"},
				expectedMessage: new(
					"The actor has not modified this workload since container \"c0\" has an ephemeral-storage limit " +
						"of 499999999, which is below the required threshold of 500M. The Dash0 init-container instrumentation " +
						"requires at least 500M of ephemeral storage, raise the limit or remove it to enable instrumentation, " +
						"or use image volume instrumentation delivery.",
				),
			}),
			Entry("only the second container has a too-low limit; workload is non-eligible", ephemeralStorageLimitTest{
				containerLimits: []string{"1Gi", "50M"},
				expectedMessage: new(
					"The actor has not modified this workload since container \"c1\" has an ephemeral-storage limit " +
						"of 50M, which is below the required threshold of 500M. The Dash0 init-container instrumentation " +
						"requires at least 500M of ephemeral storage, raise the limit or remove it to enable " +
						"instrumentation, or use image volume instrumentation delivery.",
				),
			}),
		)

		type addLdPreloadTest struct {
			value                         string
			valueFrom                     string
			ldPreloadExpectation          EnvVarExpectation
			expectedInstrumentationIssues []string
		}

		DescribeTable("should add the OpenTelemetry injector to LD_PRELOAD",
			func(testConfig addLdPreloadTest) {
				container := &corev1.Container{Env: []corev1.EnvVar{}}
				if testConfig.value != "" {
					container.Env = append(
						container.Env,
						corev1.EnvVar{Name: "LD_PRELOAD", Value: testConfig.value},
					)
				} else if testConfig.valueFrom != "" {
					container.Env = append(
						container.Env,
						corev1.EnvVar{
							Name: "LD_PRELOAD",
							ValueFrom: &corev1.EnvVarSource{
								FieldRef: &corev1.ObjectFieldSelector{
									FieldPath: testConfig.valueFrom,
								},
							},
						},
					)
				}

				instrumentationIssues := workloadModifier.addEnvironmentVariables(
					container,
					&metav1.ObjectMeta{},
					&metav1.ObjectMeta{},
				)

				VerifyEnvVar(testConfig.ldPreloadExpectation, container.Env, envVarLdPreloadName, "")
				Expect(instrumentationIssues).To(Equal(testConfig.expectedInstrumentationIssues))
			},
			Entry("should add LD_PRELOAD with only the OpenTelemetry injector if it does not exist", addLdPreloadTest{
				ldPreloadExpectation: EnvVarExpectation{
					Value: envVarLdPreloadValue,
				},
			}),
			Entry("should add LD_PRELOAD with only the OpenTelemetry injector the env var exists but is empty", addLdPreloadTest{
				value: "",
				ldPreloadExpectation: EnvVarExpectation{
					Value: envVarLdPreloadValue,
				},
			}),
			Entry("should add LD_PRELOAD with only the OpenTelemetry injector the env var exists but is only whitespace", addLdPreloadTest{
				value: "   ",
				ldPreloadExpectation: EnvVarExpectation{
					Value: envVarLdPreloadValue,
				},
			}),
			Entry("should do nothing if LD_PRELOAD already has the OpenTelemetry injector as its only element", addLdPreloadTest{
				value: envVarLdPreloadValue,
				ldPreloadExpectation: EnvVarExpectation{
					Value: envVarLdPreloadValue,
				},
			}),
			Entry("should do nothing if LD_PRELOAD already has the OpenTelemetry injector as its first element", addLdPreloadTest{
				value: envVarLdPreloadValue + " one.so two.so",
				ldPreloadExpectation: EnvVarExpectation{
					Value: envVarLdPreloadValue + " one.so two.so",
				},
			}),
			Entry("should do nothing if LD_PRELOAD already has the OpenTelemetry injector in the middle", addLdPreloadTest{
				value: "one.so " + envVarLdPreloadValue + " two.so",
				ldPreloadExpectation: EnvVarExpectation{
					Value: "one.so " + envVarLdPreloadValue + " two.so",
				},
			}),
			Entry("should do nothing if LD_PRELOAD already has the OpenTelemetry injector at the end", addLdPreloadTest{
				value: "one.so two.so " + envVarLdPreloadValue,
				ldPreloadExpectation: EnvVarExpectation{
					Value: "one.so two.so " + envVarLdPreloadValue,
				},
			}),
			Entry("should prepend the OpenTelemetry injector to LD_PRELOAD if there are other libraries", addLdPreloadTest{
				value: "one.so",
				ldPreloadExpectation: EnvVarExpectation{
					Value: envVarLdPreloadValue + " one.so",
				},
			}),
			Entry("should create an instrumentation issue if LD_PRELOAD exists with ValueFrom", addLdPreloadTest{
				valueFrom: "whatever",
				ldPreloadExpectation: EnvVarExpectation{
					ValueFrom: "whatever",
				},
				expectedInstrumentationIssues: []string{
					"Dash0 cannot prepend anything to the environment variable LD_PRELOAD as it is specified via " +
						"ValueFrom, this container will not be instrumented to send telemetry to Dash0.",
				},
			}),
			Entry("should remove the legacy Dash0 injector and add the OpenTelemetry injector to LD_PRELOAD", addLdPreloadTest{
				value: envVarLdPreloadLegacyValue,
				ldPreloadExpectation: EnvVarExpectation{
					Value: envVarLdPreloadValue,
				},
			}),
			Entry("should remove the legacy Dash0 injector and add the OpenTelemetry injector to LD_PRELOAD in combination with other libs", addLdPreloadTest{
				value: "one.so " + envVarLdPreloadLegacyValue + " two.so",
				ldPreloadExpectation: EnvVarExpectation{
					Value: envVarLdPreloadValue + " one.so two.so",
				},
			}),
			Entry("should remove the legacy Dash0 injector and leave the existing OpenTelemetry injector entry in place", addLdPreloadTest{
				value: envVarLdPreloadValue + " " + envVarLdPreloadLegacyValue,
				ldPreloadExpectation: EnvVarExpectation{
					Value: envVarLdPreloadValue,
				},
			}),
			Entry("should remove the legacy Dash0 injector and leave the existing OpenTelemetry injector entry in place with other libraries present", addLdPreloadTest{
				value: "one.so " + envVarLdPreloadValue + " two.so " + envVarLdPreloadLegacyValue,
				ldPreloadExpectation: EnvVarExpectation{
					Value: "one.so " + envVarLdPreloadValue + " two.so",
				},
			}),
		)

		DescribeTable("should remove the OpenTelemetry injector from LD_PRELOAD",
			func(testConfig envVarModificationTest) {
				container := &corev1.Container{Env: testConfig.envVars}
				workloadModifier.removeEnvironmentVariables(container, &metav1.ObjectMeta{})
				Expect(container.Env).To(HaveLen(len(testConfig.expectations)))
				VerifyEnvVarsFromMap(
					testConfig.expectations,
					container.Env,
				)
			},
			Entry("should do nothing if there are no env vars", envVarModificationTest{
				envVars:      nil,
				expectations: map[string]*EnvVarExpectation{},
			}),
			Entry("should do nothing if there is no LD_PRELOAD", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER": {Value: "value"},
				},
			}),
			Entry("should do nothing if LD_PRELOAD does not list the OpenTelemetry injector", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: "one.so  two.so"},
				},
				expectations: map[string]*EnvVarExpectation{
					envVarLdPreloadName: {Value: "one.so  two.so"},
					"OTHER":             {Value: "value"},
				},
			}),
			Entry("should do nothing if LD_PRELOAD uses ValueFrom", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{
						Name: envVarLdPreloadName,
						ValueFrom: &corev1.EnvVarSource{
							FieldRef: &corev1.ObjectFieldSelector{
								FieldPath: "whatever",
							},
						},
					},
					{Name: "OTHER", Value: "value"},
				},
				expectations: map[string]*EnvVarExpectation{
					envVarLdPreloadName: {ValueFrom: "whatever"},
					"OTHER":             {Value: "value"},
				},
			}),
			Entry("should remove LD_PRELOAD if the OpenTelemetry injector is the only library", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: envVarLdPreloadValue},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER": {Value: "value"},
				},
			}),
			Entry("should remove LD_PRELOAD if the OpenTelemetry injector is the only library and has surrounding whitespace", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: "  " + envVarLdPreloadValue + "   "},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER": {Value: "value"},
				},
			}),
			Entry("should remove the OpenTelemetry injector from LD_PRELOAD at the start (space separated)", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: envVarLdPreloadValue + " one.so two.so"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":             {Value: "value"},
					envVarLdPreloadName: {Value: "one.so two.so"},
				},
			}),
			Entry("should remove the OpenTelemetry injector from LD_PRELOAD in the middle (space separated)", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: "one.so " + envVarLdPreloadValue + " two.so"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":             {Value: "value"},
					envVarLdPreloadName: {Value: "one.so two.so"},
				},
			}),
			Entry("should remove the OpenTelemetry injector from LD_PRELOAD with extraneous whitespace (space separated)", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: "  one.so    " + envVarLdPreloadValue + "   two.so  "},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":             {Value: "value"},
					envVarLdPreloadName: {Value: "one.so two.so"},
				},
			}),
			Entry("should remove the OpenTelemetry injector from LD_PRELOAD at the end (space separated)", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: "one.so two.so " + envVarLdPreloadValue},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":             {Value: "value"},
					envVarLdPreloadName: {Value: "one.so two.so"},
				},
			}),
			Entry("should remove the OpenTelemetry injector from LD_PRELOAD at the start (colon separated)", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: envVarLdPreloadValue + ":one.so:two.so"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":             {Value: "value"},
					envVarLdPreloadName: {Value: "one.so:two.so"},
				},
			}),
			Entry("should remove the OpenTelemetry injector from LD_PRELOAD in the middle (colon separated)", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: "one.so:" + envVarLdPreloadValue + ":two.so"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":             {Value: "value"},
					envVarLdPreloadName: {Value: "one.so:two.so"},
				},
			}),
			Entry("should remove the OpenTelemetry injector from LD_PRELOAD with extraneous whitespace (colon separated)", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: "  one.so  :  " + envVarLdPreloadValue + " :  two.so  "},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":             {Value: "value"},
					envVarLdPreloadName: {Value: "one.so:two.so"},
				},
			}),
			Entry("should remove the OpenTelemetry injector from LD_PRELOAD at the end (colon separated)", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: "one.so:two.so:" + envVarLdPreloadValue},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":             {Value: "value"},
					envVarLdPreloadName: {Value: "one.so:two.so"},
				},
			}),
			Entry("should remove the OpenTelemetry injector prepended with a space to a colon-separated LD_PRELOAD", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: envVarLdPreloadValue + " one.so:two.so"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":             {Value: "value"},
					envVarLdPreloadName: {Value: "one.so:two.so"},
				},
			}),
			Entry("should remove LD_PRELOAD if the legacy Dash0 injector is the only library", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: envVarLdPreloadLegacyValue},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER": {Value: "value"},
				},
			}),
			Entry("should remove the legacy Dash0 injector from LD_PRELOAD", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: "one.so " + envVarLdPreloadLegacyValue + " two.so"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":             {Value: "value"},
					envVarLdPreloadName: {Value: "one.so two.so"},
				},
			}),
			Entry("should remove LD_PRELOAD if it only has the OpenTelemetry injector and the legacy Dash0 injector", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: envVarLdPreloadValue + " " + envVarLdPreloadLegacyValue},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER": {Value: "value"},
				},
			}),
			Entry("should remove the OpenTelemetry injector and the legacy Dash0 injector from LD_PRELOAD", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: envVarLdPreloadName, Value: "one.so " + envVarLdPreloadValue + " two.so " + envVarLdPreloadLegacyValue + " three.so"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":             {Value: "value"},
					envVarLdPreloadName: {Value: "one.so two.so three.so"},
				},
			}),
		)

		DescribeTable("should clean up legacy env vars",
			func(testConfig envVarModificationTest) {
				container := &corev1.Container{Env: testConfig.envVars}
				workloadModifier.removeLegacyEnvironmentVariables(container)
				Expect(container.Env).To(HaveLen(len(testConfig.expectations)))
				VerifyEnvVarsFromMap(
					testConfig.expectations,
					container.Env,
				)
			},
			Entry("should do nothing if there are no env vars", envVarModificationTest{
				envVars:      nil,
				expectations: map[string]*EnvVarExpectation{},
			}),
			Entry("should do nothing if there is no NODE_OPTIONS", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER": {Value: "value"},
				},
			}),
			Entry("should do nothing if NODE_OPTIONS does not list the legacy Dash0 Node.js OTel distribution", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: legacyEnvVarNodeOptionsName, Value: " --abort-on-uncaught-exception  --enable-fips "},
				},
				expectations: map[string]*EnvVarExpectation{
					legacyEnvVarNodeOptionsName: {Value: " --abort-on-uncaught-exception  --enable-fips "},
					"OTHER":                     {Value: "value"},
				},
			}),
			Entry("should do nothing if NODE_OPTIONS uses ValueFrom", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{
						Name: legacyEnvVarNodeOptionsName,
						ValueFrom: &corev1.EnvVarSource{
							FieldRef: &corev1.ObjectFieldSelector{
								FieldPath: "whatever",
							},
						},
					},
					{Name: "OTHER", Value: "value"},
				},
				expectations: map[string]*EnvVarExpectation{
					legacyEnvVarNodeOptionsName: {ValueFrom: "whatever"},
					"OTHER":                     {Value: "value"},
				},
			}),
			Entry("should remove NODE_OPTIONS entirely if the Dash0 --require is the only option", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: legacyEnvVarNodeOptionsName, Value: legacyEnvVarNodeOptionsValue},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER": {Value: "value"},
				},
			}),
			Entry("should remove NODE_OPTIONS entirely if the Dash0 --require is the only option and has surrounding whitespace", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: legacyEnvVarNodeOptionsName, Value: "  " + legacyEnvVarNodeOptionsValue + "   "},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER": {Value: "value"},
				},
			}),
			Entry("should remove the Dash0 --require from NODE_OPTIONS at the start", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: legacyEnvVarNodeOptionsName, Value: legacyEnvVarNodeOptionsValue + " --abort-on-uncaught-exception --enable-fips"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":                     {Value: "value"},
					legacyEnvVarNodeOptionsName: {Value: "--abort-on-uncaught-exception --enable-fips"},
				},
			}),
			Entry("should remove the Dash0 --require from NODE_OPTIONS in the middle", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: legacyEnvVarNodeOptionsName, Value: "--abort-on-uncaught-exception " + legacyEnvVarNodeOptionsValue + " --enable-fips"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":                     {Value: "value"},
					legacyEnvVarNodeOptionsName: {Value: "--abort-on-uncaught-exception --enable-fips"},
				},
			}),
			Entry("should remove the Dash0 --require from NODE_OPTIONS with extraneous whitespace", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: legacyEnvVarNodeOptionsName, Value: "  --abort-on-uncaught-exception    " + legacyEnvVarNodeOptionsValue + "   --enable-fips  "},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":                     {Value: "value"},
					legacyEnvVarNodeOptionsName: {Value: "  --abort-on-uncaught-exception      --enable-fips  "},
				},
			}),
			Entry("should remove the Dash0 --require from NODE_OPTIONS at the end", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: legacyEnvVarNodeOptionsName, Value: "--abort-on-uncaught-exception --enable-fips " + legacyEnvVarNodeOptionsValue},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER":                     {Value: "value"},
					legacyEnvVarNodeOptionsName: {Value: "--abort-on-uncaught-exception --enable-fips"},
				},
			}),
			Entry("should remove DASH0_SERVICE_INSTANCE_ID", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: "DASH0_SERVICE_INSTANCE_ID", Value: "foobar"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER": {Value: "value"},
				},
			}),
			Entry("should remove legacy DASH0_* injector resource attribute variables", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "OTHER", Value: "value"},
					{Name: "DASH0_NAMESPACE_NAME", Value: "legacy value"},
					{Name: "DASH0_POD_NAME", Value: "legacy value"},
					{Name: "DASH0_POD_UID", Value: "legacy value"},
					{Name: "DASH0_CONTAINER_NAME", Value: "legacy value"},
					{Name: "DASH0_SERVICE_NAME", Value: "legacy value"},
					{Name: "DASH0_SERVICE_NAMESPACE", Value: "legacy value"},
					{Name: "DASH0_SERVICE_VERSION", Value: "legacy value"},
					{Name: "DASH0_RESOURCE_ATTRIBUTES", Value: "legacy value"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTHER": {Value: "value"},
				},
			}),
		)

		type nodeIpEnvVarTest struct {
			existingEnvVars     []corev1.EnvVar
			expectedEnvVarCount int
		}

		DescribeTable("should prepend DASH0_NODE_IP",
			func(testConfig nodeIpEnvVarTest) {
				container := &corev1.Container{}
				if testConfig.existingEnvVars != nil {
					container.Env = testConfig.existingEnvVars
				}

				workloadModifier.prependDash0NodeIp(container)

				envVars := container.Env
				Expect(len(envVars)).To(Equal(testConfig.expectedEnvVarCount))
				nodeIpEnvVar := envVars[0]
				Expect(nodeIpEnvVar.Name).To(Equal(util.EnvVarDash0NodeIp))
				Expect(nodeIpEnvVar.Value).To(BeEmpty())
				Expect(nodeIpEnvVar.ValueFrom.FieldRef.FieldPath).To(Equal("status.hostIP"))
				if len(envVars) > 1 {
					for _, envVar := range envVars[1:] {
						Expect(envVar.Name).ToNot(Equal(util.EnvVarDash0NodeIp))
					}
				}
			},
			Entry("should add DASH0_NODE_IP to container without environment variables", nodeIpEnvVarTest{
				existingEnvVars:     nil,
				expectedEnvVarCount: 1,
			}),
			Entry("should prepend DASH0_NODE_IP to container with environment variables", nodeIpEnvVarTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  "ENV_VAR_1",
					Value: "VALUE 1",
				}, {
					Name:  "ENV_VAR_2",
					Value: "VALUE 2",
				}},
				expectedEnvVarCount: 3,
			}),
			Entry("should move DASH0_NODE_IP to first entry", nodeIpEnvVarTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  "ENV_VAR_1",
					Value: "VALUE 1",
				}, {
					Name:  "ENV_VAR_2",
					Value: "VALUE 2",
				}, {
					Name: util.EnvVarDash0NodeIp,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							FieldPath: "status.hostIP",
						},
					},
				}},
				expectedEnvVarCount: 3,
			}),
			Entry("should move DASH0_NODE_IP to first entry and remove value", nodeIpEnvVarTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  "ENV_VAR_1",
					Value: "VALUE 1",
				}, {
					Name:  "ENV_VAR_2",
					Value: "VALUE 2",
				}, {
					Name:  util.EnvVarDash0NodeIp,
					Value: "whatever",
				}},
				expectedEnvVarCount: 3,
			}),
		)

		DescribeTable("isOperatorCollectorEndpoint",
			func(value string, expected bool) {
				container := &corev1.Container{
					Env: []corev1.EnvVar{{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: value,
					}},
				}
				Expect(isOperatorCollectorEndpoint(container, 0, PossibleCollectorUrlsTest)).To(Equal(expected))
			},
			Entry("the currently configured node-local URL", OTelCollectorNodeLocalBaseUrlTest, true),
			Entry("a node-local URL with a previously configured host port", "http://$(DASH0_NODE_IP):4318", true),
			Entry("a node-local URL with the shortest possible port", "http://$(DASH0_NODE_IP):1", true),
			Entry("the service URL", OTelCollectorServiceBaseUrlTest, true),
			Entry("a manually configured endpoint", "http://some-endpoint.tld", false),
			Entry("a node-local URL with a different node IP env var", "http://$(K8S_NODE_IP):4318", false),
			Entry("a node-local URL without a port", "http://$(DASH0_NODE_IP)", false),
			Entry("a node-local URL with a non-numeric port", "http://$(DASH0_NODE_IP):port", false),
			Entry("a node-local URL with a trailing path", "http://$(DASH0_NODE_IP):4318/v1/traces", false),
			Entry("a node-local URL with an https scheme", "https://$(DASH0_NODE_IP):4318", false),
			Entry("an empty value", "", false),
		)

		It("isOperatorCollectorEndpoint should reject an endpoint that is populated via valueFrom", func() {
			container := &corev1.Container{
				Env: []corev1.EnvVar{{
					Name: envVarOtelExporterOtlpEndpointName,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{FieldPath: "status.hostIP"},
					},
				}},
			}
			Expect(isOperatorCollectorEndpoint(container, 0, PossibleCollectorUrlsTest)).To(BeFalse())
		})

		type otelExporterEnvVarsTest struct {
			existingEnvVars                       []corev1.EnvVar
			clusterInstrumentationConfig          *util.ClusterInstrumentationConfig
			expectedPreInstrumentationCheckResult bool
			expectedEnvVars                       map[string]*EnvVarExpectation
			expectedInstrumentationIssue          string
			expectedLogMessage                    string
		}

		DescribeTable("should add or update OTEL_EXPORTER_OTLP_ENDPOINT/OTEL_EXPORTER_OTLP_PROTOCOL",
			func(testConfig otelExporterEnvVarsTest) {
				container := &corev1.Container{}
				if testConfig.existingEnvVars != nil {
					container.Env = testConfig.existingEnvVars
				}

				clusterInstrumentationConfig := testConfig.clusterInstrumentationConfig
				if clusterInstrumentationConfig == nil {
					clusterInstrumentationConfig = clusterInstrumentationConfigWithInitContainer
				}

				podMeta := instrumentedPodMeta()
				preInstrumentationCheckResult := otelExportEnvVarsWillBeUpdatedForAtLeastOneContainer(
					podMeta,
					[]corev1.Container{*container},
					clusterInstrumentationConfig,
				)
				Expect(preInstrumentationCheckResult).To(Equal(testConfig.expectedPreInstrumentationCheckResult))

				capturingLogger, capturingLogSink := NewCapturingLogger()
				modifier := NewResourceModifier(
					clusterInstrumentationConfig,
					DefaultNamespaceInstrumentationConfig,
					testActor,
					capturingLogger,
				)

				instrumentationIssues := modifier.addEnvironmentVariables(
					container,
					&metav1.ObjectMeta{},
					podMeta,
				)

				envVars := container.Env
				VerifyEnvVarsFromMap(testConfig.expectedEnvVars, envVars)
				if testConfig.expectedInstrumentationIssue == "" {
					Expect(instrumentationIssues).To(BeNil())
				} else {
					Expect(instrumentationIssues).To(HaveLen(1))
					Expect(instrumentationIssues).To(ContainElement(testConfig.expectedInstrumentationIssue))
				}

				if testConfig.expectedLogMessage == "" {
					capturingLogSink.HasNoLogMessages(Default)
				} else {
					capturingLogSink.HasLogMessage(Default, testConfig.expectedLogMessage)
				}
			},
			Entry("should add OTEL_EXPORTER_OTLP_* to container without environment variables", otelExporterEnvVarsTest{
				existingEnvVars:                       nil,
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: OTelCollectorNodeLocalBaseUrlTest},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolHttpProtobuf},
				},
			}),
			Entry("should add OTEL_EXPORTER_OTLP_* to container with existing environment variables", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  "ENV_VAR_1",
					Value: "VALUE 1",
				}, {
					Name:  "ENV_VAR_2",
					Value: "VALUE 2",
				}},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: OTelCollectorNodeLocalBaseUrlTest},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolHttpProtobuf},
				},
			}),
			Entry("should update OTEL_EXPORTER_OTLP_ENDPOINT when switching from node-local to service URL", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelExporterOtlpEndpointName,
					Value: OTelCollectorNodeLocalBaseUrlTest,
				}, {
					Name:  envVarOtelExporterOtlpProtocolName,
					Value: common.ProtocolHttpProtobuf,
				}},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: OTelCollectorServiceBaseUrlTest},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolHttpProtobuf},
				},
				clusterInstrumentationConfig: clusterInstrumentationConfigWithServiceUrl,
			}),
			Entry("should update OTEL_EXPORTER_OTLP_ENDPOINT when switching from service URL to node-local", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelExporterOtlpEndpointName,
					Value: OTelCollectorServiceBaseUrlTest,
				}, {
					Name:  envVarOtelExporterOtlpProtocolName,
					Value: common.ProtocolHttpProtobuf,
				}},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: OTelCollectorNodeLocalBaseUrlTest},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolHttpProtobuf},
				},
			}),
			Entry("should update OTEL_EXPORTER_OTLP_ENDPOINT and add missing _PROTOCOL when switching from node-local to service URL", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelExporterOtlpEndpointName,
					Value: OTelCollectorNodeLocalBaseUrlTest,
				}},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: OTelCollectorServiceBaseUrlTest},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolHttpProtobuf},
				},
				clusterInstrumentationConfig: clusterInstrumentationConfigWithServiceUrl,
			}),
			Entry("should update OTEL_EXPORTER_OTLP_ENDPOINT when the collector's OTLP host port has been reconfigured", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelExporterOtlpEndpointName,
					Value: "http://$(DASH0_NODE_IP):4318",
				}, {
					Name:  envVarOtelExporterOtlpProtocolName,
					Value: common.ProtocolHttpProtobuf,
				}},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: OTelCollectorNodeLocalBaseUrlTest},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolHttpProtobuf},
				},
			}),
			Entry("should not update OTEL_EXPORTER_OTLP_ENDPOINT when _PROTOCOL is set and has an unexpected value", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelExporterOtlpEndpointName,
					Value: OTelCollectorServiceBaseUrlTest,
				}, {
					Name:  envVarOtelExporterOtlpProtocolName,
					Value: common.ProtocolGrpc,
				}},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: OTelCollectorServiceBaseUrlTest},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolGrpc},
				},
				expectedInstrumentationIssue: otelExporterOtlpNoOverwriteMsg,
				expectedLogMessage:           otelExporterOtlpNoOverwriteMsg,
			}),
			Entry("should not overwrite OTEL_EXPORTER_OTLP_* when OTEL_EXPORTER_OTLP_ENDPOINT is already set to a value not set by the operator", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelExporterOtlpEndpointName,
					Value: "http://some-endpoint.tld",
				}},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: "http://some-endpoint.tld"},
					envVarOtelExporterOtlpProtocolName: nil,
				},
				expectedInstrumentationIssue: otelExporterOtlpNoOverwriteMsg,
				expectedLogMessage:           otelExporterOtlpNoOverwriteMsg,
			}),
			Entry("should not overwrite OTEL_EXPORTER_OTLP_* when OTEL_EXPORTER_OTLP_PROTOCOL is already set", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelExporterOtlpProtocolName,
					Value: common.ProtocolGrpc,
				}},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: nil,
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolGrpc},
				},
				expectedInstrumentationIssue: otelExporterOtlpNoOverwriteMsg,
				expectedLogMessage:           otelExporterOtlpNoOverwriteMsg,
			}),
			Entry("should not overwrite OTEL_EXPORTER_OTLP_* when both OTEL_EXPORTER_OTLP_* variables are already set", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: "http://some-endpoint.tld",
					},
					{
						Name:  envVarOtelExporterOtlpProtocolName,
						Value: common.ProtocolGrpc,
					}},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: "http://some-endpoint.tld"},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolGrpc},
				},
				expectedInstrumentationIssue: otelExporterOtlpNoOverwriteMsg,
				expectedLogMessage:           otelExporterOtlpNoOverwriteMsg,
			}),
			Entry("should not log an issue if both OTEL_EXPORTER_OTLP_* variables are already set correctly", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: OTelCollectorNodeLocalBaseUrlTest,
					},
					{
						Name:  envVarOtelExporterOtlpProtocolName,
						Value: common.ProtocolHttpProtobuf,
					}},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: OTelCollectorNodeLocalBaseUrlTest},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolHttpProtobuf},
				},
			}),
			Entry("should add OTEL_EXPORTER_OTLP_PROTOCOL if only OTEL_EXPORTER_OTLP_ENDPOINT is set correctly", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: OTelCollectorNodeLocalBaseUrlTest,
					}},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: OTelCollectorNodeLocalBaseUrlTest},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolHttpProtobuf},
				},
			}),
			Entry("should not add OTEL_EXPORTER_OTLP_ENDPOINT but log an issue if only OTEL_EXPORTER_OTLP_PROTOCOL is set correctly (endpoint empty)", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: " ",
					},
					{
						Name:  envVarOtelExporterOtlpProtocolName,
						Value: common.ProtocolHttpProtobuf,
					}},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: " "},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolHttpProtobuf},
				},
				expectedInstrumentationIssue: otelExporterOtlpNoOverwriteMsg,
				expectedLogMessage:           otelExporterOtlpNoOverwriteMsg,
			}),
			Entry("should not add OTEL_EXPORTER_OTLP_ENDPOINT but log an issue if only OTEL_EXPORTER_OTLP_PROTOCOL is set correctly", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpProtocolName,
						Value: common.ProtocolHttpProtobuf,
					}},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: nil,
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolHttpProtobuf},
				},
				expectedInstrumentationIssue: otelExporterOtlpNoOverwriteMsg,
				expectedLogMessage:           otelExporterOtlpNoOverwriteMsg,
			}),
		)

		DescribeTable("should remove OTEL_EXPORTER_OTLP_ENDPOINT/OTEL_EXPORTER_OTLP_PROTOCOL",
			func(testConfig otelExporterEnvVarsTest) {
				container := &corev1.Container{}
				if testConfig.existingEnvVars != nil {
					container.Env = testConfig.existingEnvVars
				}

				clusterInstrumentationConfig := testConfig.clusterInstrumentationConfig
				if clusterInstrumentationConfig == nil {
					clusterInstrumentationConfig = clusterInstrumentationConfigWithInitContainer
				}
				modifier := NewResourceModifier(
					clusterInstrumentationConfig,
					DefaultNamespaceInstrumentationConfig,
					testActor,
					logger,
				)
				modifier.removeEnvironmentVariables(container, instrumentedPodMeta())

				envVars := container.Env
				VerifyEnvVarsFromMap(testConfig.expectedEnvVars, envVars)
			},
			Entry("should remove OTEL_EXPORTER_OTLP_* when values match the current config", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: OTelCollectorNodeLocalBaseUrlTest,
					},
					{
						Name:  envVarOtelExporterOtlpProtocolName,
						Value: common.ProtocolHttpProtobuf,
					}},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: nil,
					envVarOtelExporterOtlpProtocolName: nil,
				},
			}),
			Entry("should remove OTEL_EXPORTER_OTLP_* when the collector's OTLP host port has been reconfigured", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: "http://$(DASH0_NODE_IP):4318",
					},
					{
						Name:  envVarOtelExporterOtlpProtocolName,
						Value: common.ProtocolHttpProtobuf,
					}},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: nil,
					envVarOtelExporterOtlpProtocolName: nil,
				},
			}),
			Entry("should remove OTEL_EXPORTER_OTLP_* when current env var is service and new config is node-local", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: OTelCollectorServiceBaseUrlTest,
					},
					{
						Name:  envVarOtelExporterOtlpProtocolName,
						Value: common.ProtocolHttpProtobuf,
					}},
				clusterInstrumentationConfig: clusterInstrumentationConfigWithInitContainer,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: nil,
					envVarOtelExporterOtlpProtocolName: nil,
				},
			}),
			Entry("should remove OTEL_EXPORTER_OTLP_* when current env var is node local and new config is service", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: OTelCollectorNodeLocalBaseUrlTest,
					},
					{
						Name:  envVarOtelExporterOtlpProtocolName,
						Value: common.ProtocolHttpProtobuf,
					}},
				clusterInstrumentationConfig: clusterInstrumentationConfigWithServiceUrl,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: nil,
					envVarOtelExporterOtlpProtocolName: nil,
				},
			}),
			Entry("should leave OTEL_EXPORTER_OTLP_* in place when value is not a value that the operator would set", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: "some-endpoint.tld",
					},
					{
						Name:  envVarOtelExporterOtlpProtocolName,
						Value: common.ProtocolGrpc,
					}},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: "some-endpoint.tld"},
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolGrpc},
				},
			}),
			Entry("should remove OTEL_EXPORTER_OTLP_ENDPOINT when only the endpoint is set to a value the operator would set", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: OTelCollectorNodeLocalBaseUrlTest,
					}},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: nil,
					envVarOtelExporterOtlpProtocolName: nil,
				},
			}),
			Entry("should leave OTEL_EXPORTER_OTLP_* in place when only endpoint is set to a value the operator would not set", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpEndpointName,
						Value: "http://some-endpoint.tld",
					}},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: {Value: "http://some-endpoint.tld"},
					envVarOtelExporterOtlpProtocolName: nil,
				},
			}),
			Entry("should leave OTEL_EXPORTER_OTLP_* in place when only protocol is set", otelExporterEnvVarsTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name:  envVarOtelExporterOtlpProtocolName,
						Value: common.ProtocolHttpProtobuf,
					}},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: nil,
					envVarOtelExporterOtlpProtocolName: {Value: common.ProtocolHttpProtobuf},
				},
			}),
		)

		type otelLogsExporterEnvVarTest struct {
			logCollectionEnabled         bool
			previousLogCollectionEnabled bool
			existingEnvVars              []corev1.EnvVar
			expectedEnvVar               *EnvVarExpectation
		}

		DescribeTable("should set OTEL_LOGS_EXPORTER=none when log collection is enabled in the namespace",
			func(testConfig otelLogsExporterEnvVarTest) {
				container := &corev1.Container{}
				if testConfig.existingEnvVars != nil {
					container.Env = testConfig.existingEnvVars
				}

				nsConfig := DefaultNamespaceInstrumentationConfig
				nsConfig.LogCollectionEnabled = testConfig.logCollectionEnabled
				modifier := NewResourceModifier(clusterInstrumentationConfigWithInitContainer, nsConfig, testActor, logger)
				modifier.addOrUpdateOtelLogsExporterEnvVar(container, legacyModifiedEnvVars())

				VerifyEnvVarsFromMap(
					map[string]*EnvVarExpectation{envVarOtelLogsExporterName: testConfig.expectedEnvVar},
					container.Env,
				)
			},
			Entry("should set OTEL_LOGS_EXPORTER=none when log collection is enabled and env var is absent", otelLogsExporterEnvVarTest{
				logCollectionEnabled: true,
				existingEnvVars:      nil,
				expectedEnvVar:       &EnvVarExpectation{Value: "none"},
			}),
			Entry("should not override an existing OTEL_LOGS_EXPORTER user value when log collection is enabled", otelLogsExporterEnvVarTest{
				logCollectionEnabled: true,
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelLogsExporterName,
					Value: "otlp",
				}},
				expectedEnvVar: &EnvVarExpectation{Value: "otlp"},
			}),
			Entry("should not override an existing OTEL_LOGS_EXPORTER=none set by the user when log collection is enabled", otelLogsExporterEnvVarTest{
				logCollectionEnabled: true,
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelLogsExporterName,
					Value: "none",
				}},
				expectedEnvVar: &EnvVarExpectation{Value: "none"},
			}),
			Entry("should not override OTEL_LOGS_EXPORTER set via ValueFrom when log collection is enabled", otelLogsExporterEnvVarTest{
				logCollectionEnabled: true,
				existingEnvVars: []corev1.EnvVar{{
					Name: envVarOtelLogsExporterName,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"},
					},
				}},
				expectedEnvVar: &EnvVarExpectation{ValueFrom: "metadata.name"},
			}),
			Entry("should not set OTEL_LOGS_EXPORTER when log collection is disabled", otelLogsExporterEnvVarTest{
				logCollectionEnabled: false,
				existingEnvVars:      nil,
				expectedEnvVar:       nil,
			}),
			Entry("should not override an existing OTEL_LOGS_EXPORTER user value when log collection is disabled", otelLogsExporterEnvVarTest{
				logCollectionEnabled: false,
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelLogsExporterName,
					Value: "otlp",
				}},
				expectedEnvVar: &EnvVarExpectation{Value: "otlp"},
			}),
		)

		DescribeTable("should remove OTEL_LOGS_EXPORTER on uninstrumentation only when we set it",
			func(testConfig otelLogsExporterEnvVarTest) {
				container := &corev1.Container{}
				if testConfig.existingEnvVars != nil {
					container.Env = testConfig.existingEnvVars
				}

				nsConfig := DefaultNamespaceInstrumentationConfig
				nsConfig.PreviousLogCollectionEnabled = testConfig.previousLogCollectionEnabled
				modifier := NewResourceModifier(clusterInstrumentationConfigWithInitContainer, nsConfig, testActor, logger)
				modifier.removeEnvironmentVariables(container, instrumentedPodMeta())

				VerifyEnvVarsFromMap(
					map[string]*EnvVarExpectation{envVarOtelLogsExporterName: testConfig.expectedEnvVar},
					container.Env,
				)
			},
			Entry("should remove OTEL_LOGS_EXPORTER=none when we previously set it", otelLogsExporterEnvVarTest{
				previousLogCollectionEnabled: true,
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelLogsExporterName,
					Value: "none",
				}},
				expectedEnvVar: nil,
			}),
			Entry("should not remove a user-set OTEL_LOGS_EXPORTER value", otelLogsExporterEnvVarTest{
				previousLogCollectionEnabled: true,
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelLogsExporterName,
					Value: "otlp",
				}},
				expectedEnvVar: &EnvVarExpectation{Value: "otlp"},
			}),
			Entry("should not touch OTEL_LOGS_EXPORTER when log collection was not enabled previously", otelLogsExporterEnvVarTest{
				previousLogCollectionEnabled: false,
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelLogsExporterName,
					Value: "none",
				}},
				expectedEnvVar: &EnvVarExpectation{Value: "none"},
			}),
		)

		It("should restore the user's OTEL_LOGS_EXPORTER when log collection is disabled", func() {
			container := &corev1.Container{
				Name: "app",
				Env:  []corev1.EnvVar{{Name: envVarOtelLogsExporterName, Value: ""}},
			}
			podMeta := &metav1.ObjectMeta{}
			namespaceInstrumentationConfig := DefaultNamespaceInstrumentationConfig
			NewResourceModifier(
				clusterInstrumentationConfigWithInitContainer,
				namespaceInstrumentationConfig,
				testActor,
				logger,
			).addEnvironmentVariables(container, &metav1.ObjectMeta{}, podMeta)

			VerifyEnvVar(EnvVarExpectation{Value: envVarOtelLogsExporterNoneValue}, container.Env,
				envVarOtelLogsExporterName, container.Name)
			Expect(modifiedEnvVarEntryOf(podMeta, container.Name, envVarOtelLogsExporterName)).
				To(Equal(ownedBy(new(""), envVarOtelLogsExporterNoneValue)))

			namespaceInstrumentationConfig.LogCollectionEnabled = false
			Expect(otelLogsExporterEnvVarWillBeUpdatedForAtLeastOneContainer(
				podMeta,
				[]corev1.Container{*container},
				namespaceInstrumentationConfig,
			)).To(BeTrue())
			NewResourceModifier(
				clusterInstrumentationConfigWithInitContainer,
				namespaceInstrumentationConfig,
				testActor,
				logger,
			).addEnvironmentVariables(container, &metav1.ObjectMeta{}, podMeta)

			Expect(FindEnvVarByName(container.Env, envVarOtelLogsExporterName)).
				To(Equal(&corev1.EnvVar{Name: envVarOtelLogsExporterName}))
			Expect(modifiedEnvVarEntryOf(podMeta, container.Name, envVarOtelLogsExporterName)).
				To(Equal(ownedBy(new(""), "")))
		})

		type objectMetaResourceAttributesTest struct {
			workloadLabels                  map[string]string
			workloadAnnotations             map[string]string
			podLabels                       map[string]string
			podAnnotations                  map[string]string
			containerEnvVars                []corev1.EnvVar
			expectedEnvVars                 map[string]*EnvVarExpectation
			expectedResourceAttributeEnvVar []string
		}

		DescribeTable("should derive resource attributes from labels and annotations",
			func(testConfig objectMetaResourceAttributesTest) {
				workloadMeta := metav1.ObjectMeta{}
				if testConfig.workloadLabels != nil {
					workloadMeta.Labels = testConfig.workloadLabels
				}
				if testConfig.workloadAnnotations != nil {
					workloadMeta.Annotations = testConfig.workloadAnnotations
				}
				podMeta := metav1.ObjectMeta{}
				if testConfig.podLabels != nil {
					podMeta.Labels = testConfig.podLabels
				}
				if testConfig.podAnnotations != nil {
					podMeta.Annotations = testConfig.podAnnotations
				}

				container := &corev1.Container{
					Env: testConfig.containerEnvVars,
				}
				workloadModifier.addEnvironmentVariables(
					container,
					&workloadMeta,
					&podMeta,
				)

				envVars := container.Env
				VerifyEnvVarsFromMap(testConfig.expectedEnvVars, envVars)

				expectedResourceAttributes := testConfig.expectedResourceAttributeEnvVar
				actualResourceAttributes := FindEnvVarByName(envVars, envVarOTelInjectorResourceAttributesName)
				if expectedResourceAttributes != nil {
					Expect(actualResourceAttributes).ToNot(BeNil())
					actualKeyValuePairs := strings.Split(actualResourceAttributes.Value, ",")
					Expect(actualKeyValuePairs).To(HaveLen(len(expectedResourceAttributes)))
					for _, expectedKeyValuePair := range expectedResourceAttributes {
						Expect(actualKeyValuePairs).To(ContainElement(expectedKeyValuePair))
					}
				} else {
					Expect(actualResourceAttributes).To(BeNil())
				}
			},
			Entry("should not add env vars if there is no metadata", objectMetaResourceAttributesTest{
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   nil,
					envVarOTelInjectorServiceVersionName: nil,
				},
			}),
			Entry("should not add env vars if metadata is empty", objectMetaResourceAttributesTest{
				workloadLabels:      map[string]string{},
				workloadAnnotations: map[string]string{},
				podLabels:           map[string]string{},
				podAnnotations:      map[string]string{},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   nil,
					envVarOTelInjectorServiceVersionName: nil,
				},
			}),
			Entry("should not add env vars if metadata is unrelated", objectMetaResourceAttributesTest{
				workloadLabels:      map[string]string{"a": "b"},
				workloadAnnotations: map[string]string{"a": "b"},
				podLabels:           map[string]string{"a": "b"},
				podAnnotations:      map[string]string{"a": "b"},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   nil,
					envVarOTelInjectorServiceVersionName: nil,
				},
			}),
			Entry("should derive env vars from workload labels", objectMetaResourceAttributesTest{
				workloadLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "workload-name",
					util.AppKubernetesIoPartOfLabel:  "workload-part-of",
					util.AppKubernetesIoVersionLabel: "workload-version",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {Value: "workload-name"},
					envVarOTelInjectorServiceNamespace:   {Value: "workload-part-of"},
					envVarOTelInjectorServiceVersionName: {Value: "workload-version"},
				},
			}),
			Entry("should not derive service name from workload labels if OTEL_SERVICE_NAME is set", objectMetaResourceAttributesTest{
				workloadLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "workload-name",
					util.AppKubernetesIoPartOfLabel:  "workload-part-of",
					util.AppKubernetesIoVersionLabel: "workload-version",
				},
				containerEnvVars: []corev1.EnvVar{
					{Name: "OTEL_SERVICE_NAME", Value: "service-name"},
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   {Value: "workload-part-of"},
					envVarOTelInjectorServiceVersionName: {Value: "workload-version"},
				},
			}),
			Entry("should not derive service name from workload labels if service.name is set in OTEL_RESOURCE_ATTRIBUTES", objectMetaResourceAttributesTest{
				workloadLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "workload-name",
					util.AppKubernetesIoPartOfLabel:  "workload-part-of",
					util.AppKubernetesIoVersionLabel: "workload-version",
				},
				containerEnvVars: []corev1.EnvVar{
					{Name: "OTEL_RESOURCE_ATTRIBUTES", Value: "something=else,service.name=service-name,foo=bar"},
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   {Value: "workload-part-of"},
					envVarOTelInjectorServiceVersionName: {Value: "workload-version"},
				},
			}),
			Entry("should not derive service namespace from workload labels if service.namespace is set in OTEL_RESOURCE_ATTRIBUTES", objectMetaResourceAttributesTest{
				workloadLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "workload-name",
					util.AppKubernetesIoPartOfLabel:  "workload-part-of",
					util.AppKubernetesIoVersionLabel: "workload-version",
				},
				containerEnvVars: []corev1.EnvVar{
					{Name: "OTEL_RESOURCE_ATTRIBUTES", Value: "service.namespace=service-name,something=else,foo=bar"},
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {Value: "workload-name"},
					envVarOTelInjectorServiceNamespace:   nil,
					envVarOTelInjectorServiceVersionName: {Value: "workload-version"},
				},
			}),
			Entry("should not derive service version from workload labels if service.version is set in OTEL_RESOURCE_ATTRIBUTES", objectMetaResourceAttributesTest{
				workloadLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "workload-name",
					util.AppKubernetesIoPartOfLabel:  "workload-part-of",
					util.AppKubernetesIoVersionLabel: "workload-version",
				},
				containerEnvVars: []corev1.EnvVar{
					{Name: "OTEL_RESOURCE_ATTRIBUTES", Value: "service.version=1.2.3"},
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {Value: "workload-name"},
					envVarOTelInjectorServiceNamespace:   {Value: "workload-part-of"},
					envVarOTelInjectorServiceVersionName: nil,
				},
			}),
			Entry("resource.opentelemetry.io/service.name should win over app.kubernetes.io/name", objectMetaResourceAttributesTest{
				workloadLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "app.kubernetes.io/name-value",
					util.AppKubernetesIoPartOfLabel:  "app.kubernetes.io/part-of-value",
					util.AppKubernetesIoVersionLabel: "app.kubernetes.io/version-value",
				},
				workloadAnnotations: map[string]string{
					"resource.opentelemetry.io/service.name": "resource.opentelemetry.io/service.name-value",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {Value: "resource.opentelemetry.io/service.name-value"},
					envVarOTelInjectorServiceNamespace:   {Value: "app.kubernetes.io/part-of-value"},
					envVarOTelInjectorServiceVersionName: {Value: "app.kubernetes.io/version-value"},
				},
				expectedResourceAttributeEnvVar: []string{
					"service.name=resource.opentelemetry.io/service.name-value",
				},
			}),
			Entry("resource.opentelemetry.io/service.namespace should win over app.kubernetes.io/part-of", objectMetaResourceAttributesTest{
				workloadLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "app.kubernetes.io/name-value",
					util.AppKubernetesIoPartOfLabel:  "app.kubernetes.io/part-of-value",
					util.AppKubernetesIoVersionLabel: "app.kubernetes.io/version-value",
				},
				workloadAnnotations: map[string]string{
					"resource.opentelemetry.io/service.namespace": "resource.opentelemetry.io/service.namespace-value",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {Value: "app.kubernetes.io/name-value"},
					envVarOTelInjectorServiceNamespace:   {Value: "resource.opentelemetry.io/service.namespace-value"},
					envVarOTelInjectorServiceVersionName: {Value: "app.kubernetes.io/version-value"},
				},
				expectedResourceAttributeEnvVar: []string{
					"service.namespace=resource.opentelemetry.io/service.namespace-value",
				},
			}),
			Entry("resource.opentelemetry.io/service.version should win over app.kubernetes.io/version", objectMetaResourceAttributesTest{
				workloadLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "app.kubernetes.io/name-value",
					util.AppKubernetesIoPartOfLabel:  "app.kubernetes.io/part-of-value",
					util.AppKubernetesIoVersionLabel: "app.kubernetes.io/version-value",
				},
				workloadAnnotations: map[string]string{
					"resource.opentelemetry.io/service.version": "resource.opentelemetry.io/service.version-value",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {Value: "app.kubernetes.io/name-value"},
					envVarOTelInjectorServiceNamespace:   {Value: "app.kubernetes.io/part-of-value"},
					envVarOTelInjectorServiceVersionName: {Value: "resource.opentelemetry.io/service.version-value"},
				},
				expectedResourceAttributeEnvVar: []string{
					"service.version=resource.opentelemetry.io/service.version-value",
				},
			}),
			Entry("resource.opentelemetry.io/service.* should win over app.kubernetes.io/*", objectMetaResourceAttributesTest{
				workloadLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "app.kubernetes.io/name-value",
					util.AppKubernetesIoPartOfLabel:  "app.kubernetes.io/part-of-value",
					util.AppKubernetesIoVersionLabel: "app.kubernetes.io/version-value",
				},
				workloadAnnotations: map[string]string{
					"resource.opentelemetry.io/service.name":      "resource.opentelemetry.io/service.name-value",
					"resource.opentelemetry.io/service.namespace": "resource.opentelemetry.io/service.namespace-value",
					"resource.opentelemetry.io/service.version":   "resource.opentelemetry.io/service.version-value",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {Value: "resource.opentelemetry.io/service.name-value"},
					envVarOTelInjectorServiceNamespace:   {Value: "resource.opentelemetry.io/service.namespace-value"},
					envVarOTelInjectorServiceVersionName: {Value: "resource.opentelemetry.io/service.version-value"},
				},
				expectedResourceAttributeEnvVar: []string{
					"service.name=resource.opentelemetry.io/service.name-value",
					"service.namespace=resource.opentelemetry.io/service.namespace-value",
					"service.version=resource.opentelemetry.io/service.version-value",
				},
			}),
			Entry("resource.opentelemetry.io/service.* should be set independently of app.kubernetes.io/*", objectMetaResourceAttributesTest{
				workloadAnnotations: map[string]string{
					"resource.opentelemetry.io/service.name":      "resource.opentelemetry.io/service.name-value",
					"resource.opentelemetry.io/service.namespace": "resource.opentelemetry.io/service.namespace-value",
					"resource.opentelemetry.io/service.version":   "resource.opentelemetry.io/service.version-value",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {Value: "resource.opentelemetry.io/service.name-value"},
					envVarOTelInjectorServiceNamespace:   {Value: "resource.opentelemetry.io/service.namespace-value"},
					envVarOTelInjectorServiceVersionName: {Value: "resource.opentelemetry.io/service.version-value"},
				},
				expectedResourceAttributeEnvVar: []string{
					"service.name=resource.opentelemetry.io/service.name-value",
					"service.namespace=resource.opentelemetry.io/service.namespace-value",
					"service.version=resource.opentelemetry.io/service.version-value",
				},
			}),
			Entry("should ignore workload labels if name is not set", objectMetaResourceAttributesTest{
				workloadLabels: map[string]string{
					util.AppKubernetesIoPartOfLabel:  "workload-part-of",
					util.AppKubernetesIoVersionLabel: "workload-version",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   nil,
					envVarOTelInjectorServiceVersionName: nil,
				},
			}),
			Entry("should derive env vars from pod labels", objectMetaResourceAttributesTest{
				podLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "pod-name",
					util.AppKubernetesIoPartOfLabel:  "pod-part-of",
					util.AppKubernetesIoVersionLabel: "pod-version",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoNameLabel)},
					envVarOTelInjectorServiceNamespace:   {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoPartOfLabel)},
					envVarOTelInjectorServiceVersionName: {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoVersionLabel)},
				},
			}),
			Entry("should not derive service name from pod labels vif OTEL_SERVICE_NAME is set", objectMetaResourceAttributesTest{
				podLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "pod-name",
					util.AppKubernetesIoPartOfLabel:  "pod-part-of",
					util.AppKubernetesIoVersionLabel: "pod-version",
				},
				containerEnvVars: []corev1.EnvVar{
					{Name: "OTEL_SERVICE_NAME", Value: "service-name"},
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoPartOfLabel)},
					envVarOTelInjectorServiceVersionName: {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoVersionLabel)},
				},
			}),
			Entry("should not derive service name from pod labels if service.name is set in OTEL_RESOURCE_ATTRIBUTES", objectMetaResourceAttributesTest{
				podLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "pod-name",
					util.AppKubernetesIoPartOfLabel:  "pod-part-of",
					util.AppKubernetesIoVersionLabel: "pod-version",
				},
				containerEnvVars: []corev1.EnvVar{
					{Name: "OTEL_RESOURCE_ATTRIBUTES", Value: ",something=else , foo = bar  , service.name = service-name,"},
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoPartOfLabel)},
					envVarOTelInjectorServiceVersionName: {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoVersionLabel)},
				},
			}),
			Entry("should not derive service namespace from pod labels if service.namespace is set in OTEL_RESOURCE_ATTRIBUTES", objectMetaResourceAttributesTest{
				podLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "pod-name",
					util.AppKubernetesIoPartOfLabel:  "pod-part-of",
					util.AppKubernetesIoVersionLabel: "pod-version",
				},
				containerEnvVars: []corev1.EnvVar{
					{Name: "OTEL_RESOURCE_ATTRIBUTES", Value: "   service.namespace   =  service-namespace  "},
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoNameLabel)},
					envVarOTelInjectorServiceNamespace:   nil,
					envVarOTelInjectorServiceVersionName: {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoVersionLabel)},
				},
			}),
			Entry("should not derive service version from pod labels if service.version is set in OTEL_RESOURCE_ATTRIBUTES", objectMetaResourceAttributesTest{
				podLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "pod-name",
					util.AppKubernetesIoPartOfLabel:  "pod-part-of",
					util.AppKubernetesIoVersionLabel: "pod-version",
				},
				containerEnvVars: []corev1.EnvVar{
					{Name: "OTEL_RESOURCE_ATTRIBUTES", Value: "service.version=1.2.3"},
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoNameLabel)},
					envVarOTelInjectorServiceNamespace:   {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoPartOfLabel)},
					envVarOTelInjectorServiceVersionName: nil,
				},
			}),
			Entry("should ignore pod labels if name is not set", objectMetaResourceAttributesTest{
				podLabels: map[string]string{
					util.AppKubernetesIoPartOfLabel:  "pod-part-of",
					util.AppKubernetesIoVersionLabel: "pod-version",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   nil,
					envVarOTelInjectorServiceVersionName: nil,
				},
			}),
			Entry("pod labels should override workload labels", objectMetaResourceAttributesTest{
				workloadLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "workload-name",
					util.AppKubernetesIoPartOfLabel:  "workload-part-of",
					util.AppKubernetesIoVersionLabel: "workload-version",
				},
				podLabels: map[string]string{
					util.AppKubernetesIoNameLabel:    "pod-name",
					util.AppKubernetesIoPartOfLabel:  "pod-part-of",
					util.AppKubernetesIoVersionLabel: "pod-version",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoNameLabel)},
					envVarOTelInjectorServiceNamespace:   {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoPartOfLabel)},
					envVarOTelInjectorServiceVersionName: {ValueFrom: fmt.Sprintf("metadata.labels['%s']", util.AppKubernetesIoVersionLabel)},
				},
			}),
			Entry("should derive resource attributes from workload annotations", objectMetaResourceAttributesTest{
				workloadAnnotations: map[string]string{
					"resource.opentelemetry.io/workload.ra.1": "workload-value-1",
					"resource.opentelemetry.io/workload.ra.2": "workload-value-2",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   nil,
					envVarOTelInjectorServiceVersionName: nil,
				},
				expectedResourceAttributeEnvVar: []string{
					"workload.ra.1=workload-value-1",
					"workload.ra.2=workload-value-2",
				},
			}),
			Entry("should derive resource attributes from pod annotations", objectMetaResourceAttributesTest{
				podAnnotations: map[string]string{
					"resource.opentelemetry.io/pod.ra.1": "pod-value-1",
					"resource.opentelemetry.io/pod.ra.2": "pod-value-2",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   nil,
					envVarOTelInjectorServiceVersionName: nil,
				},
				expectedResourceAttributeEnvVar: []string{"pod.ra.1=pod-value-1", "pod.ra.2=pod-value-2"},
			}),
			Entry("pod annotations override workload annotations", objectMetaResourceAttributesTest{
				workloadAnnotations: map[string]string{
					"resource.opentelemetry.io/workload.ra.1":  "workload-value-1",
					"resource.opentelemetry.io/workload.ra.2":  "workload-value-2",
					"resource.opentelemetry.io/occurs-in-both": "workload-value",
				},
				podAnnotations: map[string]string{
					"resource.opentelemetry.io/pod.ra.1":       "pod-value-1",
					"resource.opentelemetry.io/pod.ra.2":       "pod-value-2",
					"resource.opentelemetry.io/occurs-in-both": "pod-value",
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOTelInjectorServiceName:        nil,
					envVarOTelInjectorServiceNamespace:   nil,
					envVarOTelInjectorServiceVersionName: nil,
				},
				expectedResourceAttributeEnvVar: []string{
					"workload.ra.1=workload-value-1",
					"workload.ra.2=workload-value-2",
					"pod.ra.1=pod-value-1",
					"pod.ra.2=pod-value-2",
					"occurs-in-both=pod-value",
				},
			}),
		)

		It("the DASH0_RESOURCE_ATTRIBUTES value must be stable against reordering of annotations", func() {
			workloadMeta1 := metav1.ObjectMeta{
				Annotations: map[string]string{
					"resource.opentelemetry.io/workload.key.1": "value 1",
					"resource.opentelemetry.io/workload.key.2": "value 2",
					"resource.opentelemetry.io/workload.key.3": "value 3",
				},
			}
			podMeta1 := metav1.ObjectMeta{
				Annotations: map[string]string{
					"resource.opentelemetry.io/pod.key.1": "value 4",
					"resource.opentelemetry.io/pod.key.2": "value 5",
					"resource.opentelemetry.io/pod.key.3": "value 6",
				},
			}
			container1 := &corev1.Container{}
			workloadModifier.addEnvironmentVariables(
				container1,
				&workloadMeta1,
				&podMeta1,
			)

			// now re-order the annotations and generate the DASH0_RESOURCE_ATTRIBUTES value again
			workloadMeta2 := metav1.ObjectMeta{
				Annotations: map[string]string{
					"resource.opentelemetry.io/workload.key.3": "value 3",
					"resource.opentelemetry.io/workload.key.2": "value 2",
					"resource.opentelemetry.io/pod.key.1":      "value 4",
				},
			}
			podMeta2 := metav1.ObjectMeta{
				Annotations: map[string]string{
					"resource.opentelemetry.io/pod.key.3":      "value 6",
					"resource.opentelemetry.io/pod.key.2":      "value 5",
					"resource.opentelemetry.io/workload.key.1": "value 1",
				},
			}
			container2 := &corev1.Container{}
			workloadModifier.addEnvironmentVariables(
				container2,
				&workloadMeta2,
				&podMeta2,
			)

			// Verify that the value of DASH0_RESOURCE_ATTRIBUTES is independent of the order in which annotations
			// are returned by the Kubernetes API:
			dash0ResourceAttributesValue1 := FindEnvVarByName(container1.Env, envVarOTelInjectorResourceAttributesName).Value
			dash0ResourceAttributesValue2 := FindEnvVarByName(container2.Env, envVarOTelInjectorResourceAttributesName).Value
			Expect(dash0ResourceAttributesValue1).To(Equal(dash0ResourceAttributesValue2))
		})

		type otelPropagatorsTest struct {
			existingEnvVars                       []corev1.EnvVar
			namespaceInstrumentationConfig        dash0v1beta1.NamespaceInstrumentationConfig
			expectedPreInstrumentationCheckResult bool
			expectedEnvVars                       map[string]*EnvVarExpectation
		}

		DescribeTable("should add or update OTEL_PROPAGATORS",
			func(testConfig otelPropagatorsTest) {
				container := &corev1.Container{}
				if testConfig.existingEnvVars != nil {
					container.Env = testConfig.existingEnvVars
				}

				// addEnvironmentVariables/addOrUpdateOTelPropagatorsEnvVar and
				// otelPropagatorsEnvVarWillBeUpdatedForAtLeastOneContainer are called at different points in time, but
				// they deliberately share the exact same logic. We opportunistically test both methods here.
				podMeta := instrumentedPodMeta()
				preInstrumentationCheckResult := otelPropagatorsEnvVarWillBeUpdatedForAtLeastOneContainer(
					podMeta,
					[]corev1.Container{*container},
					testConfig.namespaceInstrumentationConfig,
				)
				Expect(preInstrumentationCheckResult).To(Equal(testConfig.expectedPreInstrumentationCheckResult))

				NewResourceModifier(
					clusterInstrumentationConfigWithInitContainer,
					testConfig.namespaceInstrumentationConfig,
					testActor,
					logger,
				).addEnvironmentVariables(
					container,
					&metav1.ObjectMeta{},
					podMeta,
				)

				envVars := container.Env
				VerifyEnvVarsFromMap(testConfig.expectedEnvVars, envVars)
			},
			Entry("should not add OTEL_PROPAGATORS if not configured", otelPropagatorsTest{
				namespaceInstrumentationConfig:        DefaultNamespaceInstrumentationConfig,
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: nil,
				},
			}),
			Entry("should leave existing OTEL_PROPAGATORS in place if not configured and the existing value has not been set by the operator (no previous setting in monitoring resource status)", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  util.OtelPropagatorsEnvVarName,
					Value: "tracecontext,baggage",
				}},
				namespaceInstrumentationConfig:        DefaultNamespaceInstrumentationConfig,
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {Value: "tracecontext,baggage"},
				},
			}),
			Entry("should leave existing OTEL_PROPAGATORS in place if not configured and the existing value has not been set by the operator (previous setting from monitoring resource status does not match current value)", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  util.OtelPropagatorsEnvVarName,
					Value: "tracecontext,baggage",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					PreviousTraceContextPropagators: new("something,else"),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {Value: "tracecontext,baggage"},
				},
			}),
			Entry("should remove existing OTEL_PROPAGATORS if not configured and the existing value has been set by the operator", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  util.OtelPropagatorsEnvVarName,
					Value: "tracecontext,baggage",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					PreviousTraceContextPropagators: new("tracecontext,baggage"),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: nil,
				},
			}),
			Entry("should not add OTEL_PROPAGATORS if configured as empty string", otelPropagatorsTest{
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new(""),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: nil,
				},
			}),
			Entry("should not add OTEL_PROPAGATORS if configured string is only whitespace", otelPropagatorsTest{
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("   "),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: nil,
				},
			}),
			Entry("should add OTEL_PROPAGATORS if configured and the env var does not exist on the container", otelPropagatorsTest{
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("tracecontext,xray"),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {Value: "tracecontext,xray"},
				},
			}),
			Entry("should not update existing OTEL_PROPAGATORS, even if configured, if the current setting uses ValueFrom", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name: util.OtelPropagatorsEnvVarName,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							FieldPath: "field.path",
						},
					},
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("tracecontext,xray"),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {ValueFrom: "field.path"},
				},
			}),
			Entry("should not update existing OTEL_PROPAGATORS, even if configured, if the current setting has not been set by the operator (no previous setting in monitoring resource status)", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  util.OtelPropagatorsEnvVarName,
					Value: "jaeger,b3multi",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("tracecontext,xray"),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {Value: "jaeger,b3multi"},
				},
			}),
			Entry("should not update existing OTEL_PROPAGATORS, even if configured, if the current setting has not been set by the operator (non-matching previous setting in monitoring resource status)", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  util.OtelPropagatorsEnvVarName,
					Value: "jaeger,b3multi",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators:         new("tracecontext,xray"),
					PreviousTraceContextPropagators: new("something,else"),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {Value: "jaeger,b3multi"},
				},
			}),
			Entry("should update existing OTEL_PROPAGATORS if configured, if the current setting has been set by the operator", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  util.OtelPropagatorsEnvVarName,
					Value: "jaeger,b3multi",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators:         new("tracecontext,xray"),
					PreviousTraceContextPropagators: new("jaeger,b3multi"),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {Value: "tracecontext,xray"},
				},
			}),
			Entry("should not update existing OTEL_PROPAGATORS if the value already matches", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  util.OtelPropagatorsEnvVarName,
					Value: "tracecontext,xray",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators:         new("tracecontext,xray"),
					PreviousTraceContextPropagators: new("tracecontext,xray"),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {Value: "tracecontext,xray"},
				},
			}),
			Entry("should not override existing OTEL_PROPAGATORS with ValueFrom, even if configured", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name: util.OtelPropagatorsEnvVarName,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							// unrealistic ValueFrom ref, but does not matter for the test
							FieldPath: "tracecontext,xray",
						},
					},
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("tracecontext,xray"),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {ValueFrom: "tracecontext,xray"},
				},
			}),
		)

		DescribeTable("should remove OTEL_PROPAGATORS when uninstrumentig workloads",
			func(testConfig otelPropagatorsTest) {
				container := &corev1.Container{}
				if testConfig.existingEnvVars != nil {
					container.Env = testConfig.existingEnvVars
				}

				NewResourceModifier(
					clusterInstrumentationConfigWithInitContainer,
					testConfig.namespaceInstrumentationConfig,
					testActor,
					logger,
				).removeEnvironmentVariables(container, instrumentedPodMeta())

				envVars := container.Env
				VerifyEnvVarsFromMap(testConfig.expectedEnvVars, envVars)
			},
			Entry("should not remove OTEL_PROPAGATORS if not configured", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  util.OtelPropagatorsEnvVarName,
					Value: "tracecontext,xray",
				}},
				namespaceInstrumentationConfig: DefaultNamespaceInstrumentationConfig,
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {Value: "tracecontext,xray"},
				},
			}),
			Entry("should not remove OTEL_PROPAGATORS if configured but configured value does not match env var", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  util.OtelPropagatorsEnvVarName,
					Value: "jaeger,b3multi",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("tracecontext,xray"),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {Value: "jaeger,b3multi"},
				},
			}),
			Entry("should not remove OTEL_PROPAGATORS if configured but existing env var uses ValueFrom", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name: util.OtelPropagatorsEnvVarName,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							// unrealistic ValueFrom ref, but does not matter for the test
							FieldPath: "tracecontext,xray",
						},
					},
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("tracecontext,xray"),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: {ValueFrom: "tracecontext,xray"},
				},
			}),
			Entry("should remove OTEL_PROPAGATORS if configured and configured value matches env var", otelPropagatorsTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  util.OtelPropagatorsEnvVarName,
					Value: "tracecontext,xray",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("tracecontext,xray"),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: nil,
				},
			}),
			Entry("should do nothing if env var is not set", otelPropagatorsTest{
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("tracecontext,xray"),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: nil,
				},
			}),
		)

		type otelJavaagentConfigurationFileTest struct {
			existingEnvVars                []corev1.EnvVar
			namespaceInstrumentationConfig dash0v1beta1.NamespaceInstrumentationConfig
			expectedEnvVars                map[string]*EnvVarExpectation
		}

		const javaagentDefaultsFile = "/__otel_auto_instrumentation/agents/jvm/otel-javaagent-defaults.properties"

		DescribeTable("should point the OpenTelemetry Java agent at the defaults file",
			func(testConfig otelJavaagentConfigurationFileTest) {
				container := &corev1.Container{}
				if testConfig.existingEnvVars != nil {
					container.Env = testConfig.existingEnvVars
				}

				NewResourceModifier(
					clusterInstrumentationConfigWithInitContainer,
					testConfig.namespaceInstrumentationConfig,
					testActor,
					logger,
				).addEnvironmentVariables(
					container,
					&metav1.ObjectMeta{},
					&metav1.ObjectMeta{},
				)

				VerifyEnvVarsFromMap(testConfig.expectedEnvVars, container.Env)
			},
			Entry("should set OTEL_JAVAAGENT_CONFIGURATION_FILE and no OTEL_PROPAGATORS when nothing is configured", otelJavaagentConfigurationFileTest{
				namespaceInstrumentationConfig: DefaultNamespaceInstrumentationConfig,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelJavaagentConfigurationFileName: {Value: javaagentDefaultsFile},
					util.OtelPropagatorsEnvVarName:           nil,
				},
			}),
			Entry("should set OTEL_PROPAGATORS from traceContext.propagators, which overrides the defaults file", otelJavaagentConfigurationFileTest{
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("tracecontext,baggage"),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelJavaagentConfigurationFileName: {Value: javaagentDefaultsFile},
					util.OtelPropagatorsEnvVarName:           {Value: "tracecontext,baggage"},
				},
			}),
			Entry("should keep a user-set OTEL_PROPAGATORS, which overrides traceContext.propagators and the defaults file", otelJavaagentConfigurationFileTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  util.OtelPropagatorsEnvVarName,
					Value: "b3multi",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("tracecontext,baggage"),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelJavaagentConfigurationFileName: {Value: javaagentDefaultsFile},
					util.OtelPropagatorsEnvVarName:           {Value: "b3multi"},
				},
			}),
			Entry("should keep a user-set OTEL_JAVAAGENT_CONFIGURATION_FILE", otelJavaagentConfigurationFileTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelJavaagentConfigurationFileName,
					Value: "/app/otel.properties",
				}},
				namespaceInstrumentationConfig: DefaultNamespaceInstrumentationConfig,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelJavaagentConfigurationFileName: {Value: "/app/otel.properties"},
				},
			}),
			Entry("should keep a user-set OTEL_JAVAAGENT_CONFIGURATION_FILE that uses ValueFrom", otelJavaagentConfigurationFileTest{
				existingEnvVars: []corev1.EnvVar{{
					Name: envVarOtelJavaagentConfigurationFileName,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{FieldPath: "field.path"},
					},
				}},
				namespaceInstrumentationConfig: DefaultNamespaceInstrumentationConfig,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelJavaagentConfigurationFileName: {ValueFrom: "field.path"},
				},
			}),
			Entry("should replace an empty OTEL_JAVAAGENT_CONFIGURATION_FILE", otelJavaagentConfigurationFileTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelJavaagentConfigurationFileName,
					Value: " ",
				}},
				namespaceInstrumentationConfig: DefaultNamespaceInstrumentationConfig,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelJavaagentConfigurationFileName: {Value: javaagentDefaultsFile},
				},
			}),
		)

		DescribeTable("should remove OTEL_JAVAAGENT_CONFIGURATION_FILE when uninstrumenting workloads only when we set it",
			func(testConfig otelJavaagentConfigurationFileTest) {
				container := &corev1.Container{Env: testConfig.existingEnvVars}

				NewResourceModifier(
					clusterInstrumentationConfigWithInitContainer,
					testConfig.namespaceInstrumentationConfig,
					testActor,
					logger,
				).removeEnvironmentVariables(container, &metav1.ObjectMeta{})

				VerifyEnvVarsFromMap(testConfig.expectedEnvVars, container.Env)
			},
			Entry("should remove the value set by the operator", otelJavaagentConfigurationFileTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelJavaagentConfigurationFileName,
					Value: javaagentDefaultsFile,
				}},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelJavaagentConfigurationFileName: nil,
				},
			}),
			Entry("should keep a user-set value", otelJavaagentConfigurationFileTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelJavaagentConfigurationFileName,
					Value: "/app/otel.properties",
				}},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelJavaagentConfigurationFileName: {Value: "/app/otel.properties"},
				},
			}),
			Entry("should keep a user-set value that uses ValueFrom", otelJavaagentConfigurationFileTest{
				existingEnvVars: []corev1.EnvVar{{
					Name: envVarOtelJavaagentConfigurationFileName,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{FieldPath: "field.path"},
					},
				}},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelJavaagentConfigurationFileName: {ValueFrom: "field.path"},
				},
			}),
		)

		type captureSqlQueryParametersTest struct {
			existingEnvVars                       []corev1.EnvVar
			namespaceInstrumentationConfig        dash0v1beta1.NamespaceInstrumentationConfig
			expectedPreInstrumentationCheckResult bool
			expectedEnvVars                       map[string]*EnvVarExpectation
		}

		DescribeTable("should add or remove SQL query parameter capture env vars",
			func(testConfig captureSqlQueryParametersTest) {
				container := &corev1.Container{}
				if testConfig.existingEnvVars != nil {
					container.Env = testConfig.existingEnvVars
				}

				preInstrumentationCheckResult := captureSqlQueryParametersEnvVarWillBeUpdatedForAtLeastOneContainer([]corev1.Container{
					*container,
				}, testConfig.namespaceInstrumentationConfig)
				Expect(preInstrumentationCheckResult).To(Equal(testConfig.expectedPreInstrumentationCheckResult))

				NewResourceModifier(
					clusterInstrumentationConfigWithInitContainer,
					testConfig.namespaceInstrumentationConfig,
					testActor,
					logger,
				).addEnvironmentVariables(
					container,
					&metav1.ObjectMeta{},
					&metav1.ObjectMeta{},
				)

				VerifyEnvVarsFromMap(testConfig.expectedEnvVars, container.Env)
			},
			Entry("should not add the env vars if not configured", captureSqlQueryParametersTest{
				namespaceInstrumentationConfig:        DefaultNamespaceInstrumentationConfig,
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: nil,
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     nil,
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        nil,
				},
			}),
			Entry("should not add the env vars if configured to false", captureSqlQueryParametersTest{
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(false),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: nil,
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     nil,
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        nil,
				},
			}),
			Entry("should add all env vars if configured to true and none exist on the container", captureSqlQueryParametersTest{
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "true"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "true"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "true"},
				},
			}),
			Entry("should do nothing if configured to true and all env vars are already set to true", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{
					{Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName, Value: "true"},
				},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "true"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "true"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "true"},
				},
			}),
			Entry("should apply per-env-var decisions independently when configured to true (mix of true, user-set non-true and ValueFrom)", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{
					{Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName, Value: "false"},
					{
						Name: envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName,
						ValueFrom: &corev1.EnvVarSource{
							FieldRef: &corev1.ObjectFieldSelector{FieldPath: "field.path"},
						},
					},
				},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "true"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "false"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {ValueFrom: "field.path"},
				},
			}),
			Entry("should not update JDBC env var if already set to true, but should add missing .NET env vars", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName,
					Value: "true",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "true"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "true"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "true"},
				},
			}),
			Entry("should not update .NET SqlClient env var if already set to true, but should add missing JDBC and EF Core env vars", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName,
					Value: "true",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "true"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "true"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "true"},
				},
			}),
			Entry("should leave existing JDBC env var with non-true value alone if configured to true (user-set, no previous), but should add .NET env vars", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName,
					Value: "false",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "false"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "true"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "true"},
				},
			}),
			Entry("should leave existing .NET EF Core env var with non-true value alone if configured to true (user-set, no previous), but should add other env vars", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName,
					Value: "false",
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "true"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "true"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "false"},
				},
			}),
			Entry("should leave existing JDBC env var via ValueFrom alone even if configured to true, but should add .NET env vars", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{{
					Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							FieldPath: "field.path",
						},
					},
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {ValueFrom: "field.path"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "true"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "true"},
				},
			}),
			Entry("should leave existing .NET SqlClient env var via ValueFrom alone even if configured to true, but should add other env vars", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{{
					Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							FieldPath: "field.path",
						},
					},
				}},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "true"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {ValueFrom: "field.path"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "true"},
				},
			}),
			Entry("should remove existing env vars if not configured anymore and previous was true and value matches", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{
					{Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName, Value: "true"},
				},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					PreviousCaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: nil,
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     nil,
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        nil,
				},
			}),
			Entry("should remove existing env vars if configured to false and previous was true and value matches", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{
					{Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName, Value: "true"},
				},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters:         ptr.To(false),
					PreviousCaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: true,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: nil,
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     nil,
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        nil,
				},
			}),
			Entry("should not remove existing env vars if previous was true but value differs (user changed them)", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{
					{Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName, Value: "false"},
					{Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName, Value: "false"},
					{Name: envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName, Value: "false"},
				},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					PreviousCaptureSqlQueryParameters: ptr.To(true),
				},
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "false"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "false"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "false"},
				},
			}),
			Entry("should not remove existing env vars if no previous setting (env vars are user-set)", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{
					{Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName, Value: "true"},
				},
				namespaceInstrumentationConfig:        DefaultNamespaceInstrumentationConfig,
				expectedPreInstrumentationCheckResult: false,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "true"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "true"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "true"},
				},
			}),
		)

		DescribeTable("should remove SQL query parameter capture env vars when uninstrumenting workloads",
			func(testConfig captureSqlQueryParametersTest) {
				container := &corev1.Container{}
				if testConfig.existingEnvVars != nil {
					container.Env = testConfig.existingEnvVars
				}

				NewResourceModifier(
					clusterInstrumentationConfigWithInitContainer,
					testConfig.namespaceInstrumentationConfig,
					testActor,
					logger,
				).removeEnvironmentVariables(container, &metav1.ObjectMeta{})

				VerifyEnvVarsFromMap(testConfig.expectedEnvVars, container.Env)
			},
			Entry("should not remove any env var if not configured", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{
					{Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName, Value: "true"},
				},
				namespaceInstrumentationConfig: DefaultNamespaceInstrumentationConfig,
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "true"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "true"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "true"},
				},
			}),
			Entry("should not remove any env var if configured but current values differ from what we would set", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{
					{Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName, Value: "false"},
					{Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName, Value: "false"},
					{Name: envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName, Value: "false"},
				},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {Value: "false"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "false"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {Value: "false"},
				},
			}),
			Entry("should not remove any env var if configured but existing env vars use ValueFrom", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{
					{
						Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName,
						ValueFrom: &corev1.EnvVarSource{
							FieldRef: &corev1.ObjectFieldSelector{FieldPath: "field.path"},
						},
					},
					{
						Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName,
						ValueFrom: &corev1.EnvVarSource{
							FieldRef: &corev1.ObjectFieldSelector{FieldPath: "field.path"},
						},
					},
					{
						Name: envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName,
						ValueFrom: &corev1.EnvVarSource{
							FieldRef: &corev1.ObjectFieldSelector{FieldPath: "field.path"},
						},
					},
				},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: {ValueFrom: "field.path"},
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {ValueFrom: "field.path"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {ValueFrom: "field.path"},
				},
			}),
			Entry("should remove env vars individually based on per-env-var state (mix of matching, user-set and ValueFrom)", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{
					{Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName, Value: "false"},
					{
						Name: envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName,
						ValueFrom: &corev1.EnvVarSource{
							FieldRef: &corev1.ObjectFieldSelector{FieldPath: "field.path"},
						},
					},
				},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: nil,
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     {Value: "false"},
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        {ValueFrom: "field.path"},
				},
			}),
			Entry("should remove all env vars if configured and current values match what we would set", captureSqlQueryParametersTest{
				existingEnvVars: []corev1.EnvVar{
					{Name: envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName, Value: "true"},
					{Name: envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName, Value: "true"},
				},
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: nil,
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     nil,
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        nil,
				},
			}),
			Entry("should do nothing if env vars are not set", captureSqlQueryParametersTest{
				namespaceInstrumentationConfig: dash0v1beta1.NamespaceInstrumentationConfig{
					CaptureSqlQueryParameters: ptr.To(true),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarOtelInstrumentationJdbcExperimentalCaptureQueryParametersName: nil,
					envVarOtelDotnetExperimentalSqlClientCaptureQueryParametersName:     nil,
					envVarOtelDotnetExperimentalEfCoreCaptureQueryParametersName:        nil,
				},
			}),
		)

		type injectorConfigFileTest struct {
			existingEnvVars                       []corev1.EnvVar
			expectedPreInstrumentationCheckResult bool
		}

		DescribeTable("should point OTEL_INJECTOR_CONFIG_FILE at injector.conf",
			func(testConfig injectorConfigFileTest) {
				container := &corev1.Container{Env: testConfig.existingEnvVars}
				Expect(otelInjectorConfEnvVarWillBeUpdatedForAtLeastOneContainer([]corev1.Container{*container})).
					To(Equal(testConfig.expectedPreInstrumentationCheckResult))

				workloadModifier.addEnvironmentVariables(container, &metav1.ObjectMeta{}, &metav1.ObjectMeta{})

				VerifyEnvVarsFromMap(map[string]*EnvVarExpectation{
					envVarOtelInjectorConfigFileName: {Value: envVarOtelInjectorConfigFileValue},
				}, container.Env)
			},
			Entry("should set the env var if it does not exist", injectorConfigFileTest{
				expectedPreInstrumentationCheckResult: true,
			}),
			Entry("should set the env var if it is empty", injectorConfigFileTest{
				existingEnvVars:                       []corev1.EnvVar{{Name: envVarOtelInjectorConfigFileName, Value: ""}},
				expectedPreInstrumentationCheckResult: true,
			}),
			Entry("should do nothing if the env var already points at injector.conf", injectorConfigFileTest{
				existingEnvVars: []corev1.EnvVar{
					{Name: envVarOtelInjectorConfigFileName, Value: envVarOtelInjectorConfigFileValue},
				},
				expectedPreInstrumentationCheckResult: false,
			}),
			Entry("should replace a legacy configuration file", injectorConfigFileTest{
				existingEnvVars: []corev1.EnvVar{{
					Name:  envVarOtelInjectorConfigFileName,
					Value: "/__otel_auto_instrumentation/injector/injector-with-python-and-ruby.conf",
				}},
				expectedPreInstrumentationCheckResult: true,
			}),
			Entry("should replace an existing env var that uses ValueFrom", injectorConfigFileTest{
				existingEnvVars: []corev1.EnvVar{{
					Name: envVarOtelInjectorConfigFileName,
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							FieldPath: "whatever",
						},
					},
				}},
				expectedPreInstrumentationCheckResult: true,
			}),
		)

		const autoInstrumentationDisabledTestContainerName = "app"

		modifiedEnvVarsAnnotation := func(original *string, applied string) string {
			originalJson := "null"
			if original != nil {
				originalJson = fmt.Sprintf("%q", *original)
			}
			return fmt.Sprintf(
				`{"%s":{"%s":{"original":%s,"applied":"%s"}}}`,
				autoInstrumentationDisabledTestContainerName,
				envVarOtelInjectorAutoInstrumentationDisabledName,
				originalJson,
				applied,
			)
		}

		podMetaWithModifiedEnvVarsAnnotation := func(annotation string) *metav1.ObjectMeta {
			podMeta := &metav1.ObjectMeta{}
			if annotation != "" {
				podMeta.Annotations = map[string]string{modifiedEnvVarsAnnotationName: annotation}
			}
			return podMeta
		}

		verifyAutoInstrumentationDisabledEntry := func(
			podMeta *metav1.ObjectMeta,
			expectedEntry *modifiedEnvVarEntry,
		) {
			Expect(modifiedEnvVarEntryOf(
				podMeta,
				autoInstrumentationDisabledTestContainerName,
				envVarOtelInjectorAutoInstrumentationDisabledName,
			)).To(Equal(expectedEntry))
		}

		verifyAutoInstrumentationDisabledEnvVar := func(envVars []corev1.EnvVar, expectedValue *string) {
			envVar := FindEnvVarByName(envVars, envVarOtelInjectorAutoInstrumentationDisabledName)
			if expectedValue == nil {
				Expect(envVar).To(BeNil())
				return
			}
			Expect(envVar).ToNot(BeNil())
			Expect(envVar.ValueFrom).To(BeNil())
			Expect(envVar.Value).To(Equal(*expectedValue))
		}

		type autoInstrumentationDisabledTest struct {
			existingValue                         *string
			existingAnnotation                    string
			disabledRuntimes                      []util.AutoInstrumentationRuntime
			expectedPreInstrumentationCheckResult bool
			expectedValue                         *string
			expectedEntry                         *modifiedEnvVarEntry
		}

		DescribeTable("should add the runtimes disabled cluster-wide to OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED",
			func(testConfig autoInstrumentationDisabledTest) {
				container := &corev1.Container{Name: autoInstrumentationDisabledTestContainerName}
				if testConfig.existingValue != nil {
					container.Env = []corev1.EnvVar{{
						Name:  envVarOtelInjectorAutoInstrumentationDisabledName,
						Value: *testConfig.existingValue,
					}}
				}
				podMeta := podMetaWithModifiedEnvVarsAnnotation(testConfig.existingAnnotation)
				clusterInstrumentationConfig := clusterInstrumentationConfigWithDisabledRuntimes(
					testConfig.disabledRuntimes...,
				)
				modifier := NewResourceModifier(
					clusterInstrumentationConfig,
					dash0v1beta1.NamespaceInstrumentationConfig{},
					testActor,
					logger,
				)

				Expect(otelInjectorAutoInstrumentationDisabledEnvVarWillBeUpdatedForAtLeastOneContainer(
					podMeta,
					[]corev1.Container{*container},
					clusterInstrumentationConfig,
				)).To(Equal(testConfig.expectedPreInstrumentationCheckResult))

				instrumentationIssues := modifier.addEnvironmentVariables(container, &metav1.ObjectMeta{}, podMeta)
				Expect(instrumentationIssues).To(BeEmpty())

				verifyAutoInstrumentationDisabledEnvVar(container.Env, testConfig.expectedValue)
				verifyAutoInstrumentationDisabledEntry(podMeta, testConfig.expectedEntry)

				By("instrumenting the container again")
				Expect(otelInjectorAutoInstrumentationDisabledEnvVarWillBeUpdatedForAtLeastOneContainer(
					podMeta,
					[]corev1.Container{*container},
					clusterInstrumentationConfig,
				)).To(BeFalse())
				modifier.addEnvironmentVariables(container, &metav1.ObjectMeta{}, podMeta)
				verifyAutoInstrumentationDisabledEnvVar(container.Env, testConfig.expectedValue)
				verifyAutoInstrumentationDisabledEntry(podMeta, testConfig.expectedEntry)
			},
			Entry("should not set the env var if no runtime is disabled", autoInstrumentationDisabledTest{
				expectedPreInstrumentationCheckResult: false,
			}),
			Entry("should leave the user's value alone if no runtime is disabled", autoInstrumentationDisabledTest{
				existingValue:                         new("nodejs"),
				expectedPreInstrumentationCheckResult: false,
				expectedValue:                         new("nodejs"),
				expectedEntry:                         ownedBy(new("nodejs"), "nodejs"),
			}),
			Entry("should set the env var if a runtime is disabled", autoInstrumentationDisabledTest{
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("jvm"),
				expectedEntry:                         ownedBy(nil, "jvm"),
			}),
			Entry("should list all disabled runtimes in alphabetical order", autoInstrumentationDisabledTest{
				disabledRuntimes: []util.AutoInstrumentationRuntime{
					util.AutoInstrumentationRuntimeNodeJs,
					util.AutoInstrumentationRuntimeDotnet,
					util.AutoInstrumentationRuntimeJvm,
				},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("dotnet,jvm,nodejs"),
				expectedEntry:                         ownedBy(nil, "dotnet,jvm,nodejs"),
			}),
			Entry("should merge the disabled runtimes with the user's value", autoInstrumentationDisabledTest{
				existingValue: new("nodejs"),
				disabledRuntimes: []util.AutoInstrumentationRuntime{
					util.AutoInstrumentationRuntimePython,
					util.AutoInstrumentationRuntimeRuby,
				},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("nodejs,python,ruby"),
				expectedEntry:                         ownedBy(new("nodejs"), "nodejs,python,ruby"),
			}),
			Entry("should normalize whitespace and empty items when merging", autoInstrumentationDisabledTest{
				existingValue:                         new(" nodejs , ,"),
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("jvm,nodejs"),
				expectedEntry:                         ownedBy(new(" nodejs , ,"), "jvm,nodejs"),
			}),
			Entry("should merge with an empty user value", autoInstrumentationDisabledTest{
				existingValue:                         new(""),
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("jvm"),
				expectedEntry:                         ownedBy(new(""), "jvm"),
			}),
			Entry("should leave the user's value alone if it already lists the disabled runtimes", autoInstrumentationDisabledTest{
				existingValue:                         new("nodejs,jvm"),
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: false,
				expectedValue:                         new("nodejs,jvm"),
				expectedEntry:                         ownedBy(new("nodejs,jvm"), "nodejs,jvm"),
			}),
			Entry("should leave the user's value alone if it disables all runtimes", autoInstrumentationDisabledTest{
				existingValue:                         new("*"),
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: false,
				expectedValue:                         new("*"),
				expectedEntry:                         ownedBy(new("*"), "*"),
			}),
			Entry("should do nothing if the operator has already merged the disabled runtimes", autoInstrumentationDisabledTest{
				existingValue:                         new("jvm,nodejs"),
				existingAnnotation:                    modifiedEnvVarsAnnotation(new("nodejs"), "jvm,nodejs"),
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: false,
				expectedValue:                         new("jvm,nodejs"),
				expectedEntry:                         ownedBy(new("nodejs"), "jvm,nodejs"),
			}),
			Entry("should merge the user's value with the new list when the disabled runtimes change", autoInstrumentationDisabledTest{
				existingValue:                         new("jvm,nodejs"),
				existingAnnotation:                    modifiedEnvVarsAnnotation(new("nodejs"), "jvm,nodejs"),
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimePython},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("nodejs,python"),
				expectedEntry:                         ownedBy(new("nodejs"), "nodejs,python"),
			}),
			Entry("should restore the user's value when no runtime is disabled anymore", autoInstrumentationDisabledTest{
				existingValue:                         new("jvm,nodejs"),
				existingAnnotation:                    modifiedEnvVarsAnnotation(new("nodejs"), "jvm,nodejs"),
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("nodejs"),
				expectedEntry:                         ownedBy(new("nodejs"), "nodejs"),
			}),
			Entry("should remove the env var when no runtime is disabled anymore and the user had not set it", autoInstrumentationDisabledTest{
				existingValue:                         new("jvm"),
				existingAnnotation:                    modifiedEnvVarsAnnotation(nil, "jvm"),
				expectedPreInstrumentationCheckResult: true,
			}),
			Entry("should restore an empty user value when no runtime is disabled anymore", autoInstrumentationDisabledTest{
				existingValue:                         new("jvm"),
				existingAnnotation:                    modifiedEnvVarsAnnotation(new(""), "jvm"),
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new(""),
				expectedEntry:                         ownedBy(new(""), ""),
			}),
			Entry("should treat a value that differs from the applied value as the user's new value", autoInstrumentationDisabledTest{
				existingValue:                         new("python"),
				existingAnnotation:                    modifiedEnvVarsAnnotation(new("nodejs"), "jvm,nodejs"),
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("jvm,python"),
				expectedEntry:                         ownedBy(new("python"), "jvm,python"),
			}),
			Entry("should set the env var again if the user has removed it", autoInstrumentationDisabledTest{
				existingAnnotation:                    modifiedEnvVarsAnnotation(new("nodejs"), "jvm,nodejs"),
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("jvm"),
				expectedEntry:                         ownedBy(nil, "jvm"),
			}),
			Entry("should ignore an annotation that cannot be parsed", autoInstrumentationDisabledTest{
				existingValue:                         new("nodejs"),
				existingAnnotation:                    "not json",
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("jvm,nodejs"),
				expectedEntry:                         ownedBy(new("nodejs"), "jvm,nodejs"),
			}),
			Entry("should handle an annotation with the value null", autoInstrumentationDisabledTest{
				existingValue:                         new("nodejs"),
				existingAnnotation:                    "null",
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("jvm,nodejs"),
				expectedEntry:                         ownedBy(new("nodejs"), "jvm,nodejs"),
			}),
		)

		It("should leave OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED alone and report an issue if it uses ValueFrom", func() {
			valueFrom := &corev1.EnvVarSource{
				ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "config"},
					Key:                  "disabled-runtimes",
				},
			}
			container := &corev1.Container{
				Name: autoInstrumentationDisabledTestContainerName,
				Env: []corev1.EnvVar{{
					Name:      envVarOtelInjectorAutoInstrumentationDisabledName,
					ValueFrom: valueFrom,
				}},
			}
			podMeta := podMetaWithModifiedEnvVarsAnnotation(modifiedEnvVarsAnnotation(nil, "jvm"))
			clusterInstrumentationConfig := clusterInstrumentationConfigWithDisabledRuntimes(
				util.AutoInstrumentationRuntimeJvm,
			)

			Expect(otelInjectorAutoInstrumentationDisabledEnvVarWillBeUpdatedForAtLeastOneContainer(
				podMeta,
				[]corev1.Container{*container},
				clusterInstrumentationConfig,
			)).To(BeFalse())

			instrumentationIssues := NewResourceModifier(
				clusterInstrumentationConfig,
				dash0v1beta1.NamespaceInstrumentationConfig{},
				testActor,
				logger,
			).addEnvironmentVariables(container, &metav1.ObjectMeta{}, podMeta)

			Expect(instrumentationIssues).To(HaveLen(1))
			Expect(instrumentationIssues[0]).To(ContainSubstring(envVarOtelInjectorAutoInstrumentationDisabledName))
			envVar := FindEnvVarByName(container.Env, envVarOtelInjectorAutoInstrumentationDisabledName)
			Expect(envVar.Value).To(BeEmpty())
			Expect(envVar.ValueFrom).To(Equal(valueFrom))
			verifyAutoInstrumentationDisabledEntry(podMeta, nil)
		})

		type autoInstrumentationDisabledWithEnvFromTest struct {
			existingValue                         *string
			existingAnnotation                    string
			disabledRuntimes                      []util.AutoInstrumentationRuntime
			expectedPreInstrumentationCheckResult bool
			expectedValue                         *string
			expectedEntry                         *modifiedEnvVarEntry
			expectedValueAfterRevert              *string
		}

		DescribeTable("should merge the runtimes disabled cluster-wide with OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED from envFrom",
			func(testConfig autoInstrumentationDisabledWithEnvFromTest) {
				envFrom := []corev1.EnvFromSource{{
					ConfigMapRef: &corev1.ConfigMapEnvSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: "config"},
					},
				}}
				container := &corev1.Container{
					Name:    autoInstrumentationDisabledTestContainerName,
					EnvFrom: envFrom,
				}
				if testConfig.existingValue != nil {
					container.Env = []corev1.EnvVar{{
						Name:  envVarOtelInjectorAutoInstrumentationDisabledName,
						Value: *testConfig.existingValue,
					}}
				}
				podMeta := podMetaWithModifiedEnvVarsAnnotation(testConfig.existingAnnotation)
				clusterInstrumentationConfig := clusterInstrumentationConfigWithDisabledRuntimes(
					testConfig.disabledRuntimes...,
				)
				modifier := NewResourceModifier(
					clusterInstrumentationConfig,
					dash0v1beta1.NamespaceInstrumentationConfig{},
					testActor,
					logger,
				)

				Expect(otelInjectorAutoInstrumentationDisabledEnvVarWillBeUpdatedForAtLeastOneContainer(
					podMeta,
					[]corev1.Container{*container},
					clusterInstrumentationConfig,
				)).To(Equal(testConfig.expectedPreInstrumentationCheckResult))

				instrumentationIssues := modifier.addEnvironmentVariables(container, &metav1.ObjectMeta{}, podMeta)
				Expect(instrumentationIssues).To(BeEmpty())

				verifyAutoInstrumentationDisabledEnvVar(container.Env, testConfig.expectedValue)
				verifyAutoInstrumentationDisabledEntry(podMeta, testConfig.expectedEntry)
				Expect(container.EnvFrom).To(Equal(envFrom))

				By("instrumenting the container again")
				Expect(otelInjectorAutoInstrumentationDisabledEnvVarWillBeUpdatedForAtLeastOneContainer(
					podMeta,
					[]corev1.Container{*container},
					clusterInstrumentationConfig,
				)).To(BeFalse())
				modifier.addEnvironmentVariables(container, &metav1.ObjectMeta{}, podMeta)
				verifyAutoInstrumentationDisabledEnvVar(container.Env, testConfig.expectedValue)
				verifyAutoInstrumentationDisabledEntry(podMeta, testConfig.expectedEntry)

				By("uninstrumenting the container")
				modifier.removeEnvironmentVariables(container, podMeta)
				verifyAutoInstrumentationDisabledEnvVar(container.Env, testConfig.expectedValueAfterRevert)
				verifyAutoInstrumentationDisabledEntry(podMeta, nil)
				Expect(container.EnvFrom).To(Equal(envFrom))
			},
			Entry("should reference the value from envFrom if the env var is not set", autoInstrumentationDisabledWithEnvFromTest{
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),jvm"),
				expectedEntry:                         ownedBy(nil, "$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),jvm"),
			}),
			Entry("should reference the value from envFrom together with all disabled runtimes", autoInstrumentationDisabledWithEnvFromTest{
				disabledRuntimes: []util.AutoInstrumentationRuntime{
					util.AutoInstrumentationRuntimeNodeJs,
					util.AutoInstrumentationRuntimeDotnet,
				},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),dotnet,nodejs"),
				expectedEntry: ownedBy(
					nil,
					"$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),dotnet,nodejs",
				),
			}),
			Entry("should not set the env var if no runtime is disabled", autoInstrumentationDisabledWithEnvFromTest{
				expectedPreInstrumentationCheckResult: false,
			}),
			Entry("should not reference the value from envFrom if the env var is set", autoInstrumentationDisabledWithEnvFromTest{
				existingValue:                         new("nodejs"),
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("jvm,nodejs"),
				expectedEntry:                         ownedBy(new("nodejs"), "jvm,nodejs"),
				expectedValueAfterRevert:              new("nodejs"),
			}),
			Entry("should do nothing if the operator has already merged the disabled runtimes", autoInstrumentationDisabledWithEnvFromTest{
				existingValue:                         new("$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),jvm"),
				existingAnnotation:                    modifiedEnvVarsAnnotation(nil, "$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),jvm"),
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeJvm},
				expectedPreInstrumentationCheckResult: false,
				expectedValue:                         new("$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),jvm"),
				expectedEntry:                         ownedBy(nil, "$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),jvm"),
			}),
			Entry("should keep the reference when the disabled runtimes change", autoInstrumentationDisabledWithEnvFromTest{
				existingValue:                         new("$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),jvm"),
				existingAnnotation:                    modifiedEnvVarsAnnotation(nil, "$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),jvm"),
				disabledRuntimes:                      []util.AutoInstrumentationRuntime{util.AutoInstrumentationRuntimeDotnet},
				expectedPreInstrumentationCheckResult: true,
				expectedValue:                         new("$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),dotnet"),
				expectedEntry:                         ownedBy(nil, "$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),dotnet"),
			}),
			Entry("should remove the env var when no runtime is disabled anymore", autoInstrumentationDisabledWithEnvFromTest{
				existingValue:                         new("$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),jvm"),
				existingAnnotation:                    modifiedEnvVarsAnnotation(nil, "$(OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED),jvm"),
				expectedPreInstrumentationCheckResult: true,
			}),
		)

		type revertAutoInstrumentationDisabledTest struct {
			existingValue      *string
			existingAnnotation string
			expectedValue      *string
		}

		DescribeTable("should restore the user's OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED when uninstrumenting workloads",
			func(testConfig revertAutoInstrumentationDisabledTest) {
				container := &corev1.Container{
					Name: autoInstrumentationDisabledTestContainerName,
					Env:  []corev1.EnvVar{{Name: envVarLdPreloadName, Value: envVarLdPreloadValue}},
				}
				if testConfig.existingValue != nil {
					container.Env = append(container.Env, corev1.EnvVar{
						Name:  envVarOtelInjectorAutoInstrumentationDisabledName,
						Value: *testConfig.existingValue,
					})
				}
				podMeta := podMetaWithModifiedEnvVarsAnnotation(testConfig.existingAnnotation)

				workloadModifier.removeEnvironmentVariables(container, podMeta)

				verifyAutoInstrumentationDisabledEnvVar(container.Env, testConfig.expectedValue)
				Expect(podMeta.Annotations).ToNot(HaveKey(modifiedEnvVarsAnnotationName))
			},
			Entry("should remove the env var if the user had not set it", revertAutoInstrumentationDisabledTest{
				existingValue:      new("jvm"),
				existingAnnotation: modifiedEnvVarsAnnotation(nil, "jvm"),
			}),
			Entry("should restore the user's value", revertAutoInstrumentationDisabledTest{
				existingValue:      new("jvm,nodejs"),
				existingAnnotation: modifiedEnvVarsAnnotation(new("nodejs"), "jvm,nodejs"),
				expectedValue:      new("nodejs"),
			}),
			Entry("should restore an empty user value", revertAutoInstrumentationDisabledTest{
				existingValue:      new("jvm"),
				existingAnnotation: modifiedEnvVarsAnnotation(new(""), "jvm"),
				expectedValue:      new(""),
			}),
			Entry("should leave a value alone that the user has changed since", revertAutoInstrumentationDisabledTest{
				existingValue:      new("python"),
				existingAnnotation: modifiedEnvVarsAnnotation(new("nodejs"), "jvm,nodejs"),
				expectedValue:      new("python"),
			}),
			Entry("should leave the user's value alone if there is no annotation", revertAutoInstrumentationDisabledTest{
				existingValue: new("nodejs"),
				expectedValue: new("nodejs"),
			}),
			Entry("should not set the env var if the user has removed it since", revertAutoInstrumentationDisabledTest{
				existingAnnotation: modifiedEnvVarsAnnotation(new("nodejs"), "jvm,nodejs"),
			}),
		)

		It("should track OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED per container across instrumentation and uninstrumentation", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			workload.Spec.Template.Spec.Containers = []corev1.Container{
				{
					Name:  "app",
					Image: "app:latest",
					Env:   []corev1.EnvVar{{Name: envVarOtelInjectorAutoInstrumentationDisabledName, Value: "nodejs"}},
				},
				{
					Name:  "sidecar",
					Image: "sidecar:latest",
				},
			}
			workload.Spec.Template.Annotations = map[string]string{
				modifiedEnvVarsAnnotationName: fmt.Sprintf(
					`{"removed-container":{"%s":{"original":null,"applied":"jvm"}}}`,
					envVarOtelInjectorAutoInstrumentationDisabledName,
				),
			}
			modifier := NewResourceModifier(
				clusterInstrumentationConfigWithDisabledRuntimes(util.AutoInstrumentationRuntimeJvm),
				DefaultNamespaceInstrumentationConfig,
				testActor,
				logger,
			)

			Expect(modifier.ModifyDeployment(workload).HasBeenModified).To(BeTrue())

			containers := workload.Spec.Template.Spec.Containers
			VerifyEnvVar(EnvVarExpectation{Value: "jvm,nodejs"}, containers[0].Env,
				envVarOtelInjectorAutoInstrumentationDisabledName, "app")
			VerifyEnvVar(EnvVarExpectation{Value: "jvm"}, containers[1].Env,
				envVarOtelInjectorAutoInstrumentationDisabledName, "sidecar")
			podMeta := &workload.Spec.Template.ObjectMeta
			Expect(modifiedEnvVarEntryOf(podMeta, "app", envVarOtelInjectorAutoInstrumentationDisabledName)).
				To(Equal(ownedBy(new("nodejs"), "jvm,nodejs")))
			Expect(modifiedEnvVarEntryOf(podMeta, "sidecar", envVarOtelInjectorAutoInstrumentationDisabledName)).
				To(Equal(ownedBy(nil, "jvm")))
			modified, err := readModifiedEnvVars(podMeta)
			Expect(err).ToNot(HaveOccurred())
			Expect(modified.entries).To(HaveLen(2))
			Expect(workload.Annotations).ToNot(HaveKey(modifiedEnvVarsAnnotationName))

			Expect(modifier.RevertDeployment(workload).HasBeenModified).To(BeTrue())

			containers = workload.Spec.Template.Spec.Containers
			VerifyEnvVar(EnvVarExpectation{Value: "nodejs"}, containers[0].Env,
				envVarOtelInjectorAutoInstrumentationDisabledName, "app")
			VerifyEnvVarOrUnset(nil, containers[1].Env, envVarOtelInjectorAutoInstrumentationDisabledName, "sidecar")
			Expect(workload.Spec.Template.Annotations).ToNot(HaveKey(modifiedEnvVarsAnnotationName))
		})

		It("should report a modification if only the annotation changes", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			modifier := NewResourceModifier(
				clusterInstrumentationConfigWithDisabledRuntimes(util.AutoInstrumentationRuntimeJvm),
				DefaultNamespaceInstrumentationConfig,
				testActor,
				logger,
			)
			Expect(modifier.ModifyDeployment(workload).HasBeenModified).To(BeTrue())
			Expect(modifier.ModifyDeployment(workload).HasBeenModified).To(BeFalse())
			podMeta := &workload.Spec.Template.ObjectMeta
			expectedAnnotation := podMeta.Annotations[modifiedEnvVarsAnnotationName]
			Expect(expectedAnnotation).ToNot(BeEmpty())

			modified, err := readModifiedEnvVars(podMeta)
			Expect(err).ToNot(HaveOccurred())
			modified.entries["removed-container"] = map[string]modifiedEnvVarEntry{
				envVarOtelInjectorAutoInstrumentationDisabledName: {Applied: "jvm"},
			}
			Expect(writeModifiedEnvVars(podMeta, modified)).To(Succeed())
			Expect(podMeta.Annotations[modifiedEnvVarsAnnotationName]).ToNot(MatchJSON(expectedAnnotation))
			specBefore := workload.Spec.Template.Spec.DeepCopy()

			Expect(modifier.ModifyDeployment(workload).HasBeenModified).To(BeTrue())

			Expect(&workload.Spec.Template.Spec).To(Equal(specBefore))
			Expect(podMeta.Annotations[modifiedEnvVarsAnnotationName]).To(MatchJSON(expectedAnnotation))
		})

		It("should report a modification if reverting only removes the annotation", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			workload.Spec.Template.Annotations = map[string]string{
				modifiedEnvVarsAnnotationName: fmt.Sprintf(
					`{"removed-container":{"%s":{"original":null,"applied":"jvm"}}}`,
					envVarOtelInjectorAutoInstrumentationDisabledName,
				),
			}
			specBefore := workload.Spec.Template.Spec.DeepCopy()
			modifier := NewResourceModifier(
				clusterInstrumentationConfigWithDisabledRuntimes(util.AutoInstrumentationRuntimeJvm),
				DefaultNamespaceInstrumentationConfig,
				testActor,
				logger,
			)

			Expect(modifier.RevertDeployment(workload).HasBeenModified).To(BeTrue())

			Expect(&workload.Spec.Template.Spec).To(Equal(specBefore))
			Expect(workload.Spec.Template.Annotations).ToNot(HaveKey(modifiedEnvVarsAnnotationName))
		})

		DescribeTable("OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED in pods",
			func(existingValue string, existingAnnotation *string, expectedValue string) {
				pod := BasicPod(TestNamespaceName, PodNamePrefix)
				pod.Spec.Containers[0].Env = []corev1.EnvVar{
					{Name: envVarOtelInjectorAutoInstrumentationDisabledName, Value: existingValue},
				}
				if existingAnnotation != nil {
					pod.Annotations = map[string]string{modifiedEnvVarsAnnotationName: *existingAnnotation}
				}
				modifier := NewResourceModifier(
					clusterInstrumentationConfigWithDisabledRuntimes(util.AutoInstrumentationRuntimeDotnet),
					DefaultNamespaceInstrumentationConfig,
					testActor,
					logger,
				)

				Expect(modifier.ModifyPod(pod, nil).HasBeenModified).To(BeTrue())

				containerName := pod.Spec.Containers[0].Name
				VerifyEnvVar(EnvVarExpectation{Value: expectedValue}, pod.Spec.Containers[0].Env,
					envVarOtelInjectorAutoInstrumentationDisabledName, containerName)
				Expect(modifiedEnvVarEntryOf(&pod.ObjectMeta, containerName, envVarOtelInjectorAutoInstrumentationDisabledName)).
					To(Equal(ownedBy(new("nodejs"), expectedValue)))

				Expect(modifier.RevertPod(pod).HasBeenModified).To(BeTrue())

				VerifyEnvVar(EnvVarExpectation{Value: "nodejs"}, pod.Spec.Containers[0].Env,
					envVarOtelInjectorAutoInstrumentationDisabledName, containerName)
				Expect(pod.Annotations).ToNot(HaveKey(modifiedEnvVarsAnnotationName))
			},
			Entry("should merge the value from the user's manifest", "nodejs", nil, "dotnet,nodejs"),
			Entry("should use the original value of a pod template that has been instrumented before",
				"jvm,nodejs",
				new(fmt.Sprintf(
					`{"%s":{"%s":{"original":"nodejs","applied":"jvm,nodejs"}}}`,
					"test-container-0", envVarOtelInjectorAutoInstrumentationDisabledName,
				)),
				"dotnet,nodejs",
			),
		)

		const ownedEnvVarsTestContainerName = "app"
		ownedEnvVarNames := []string{
			envVarLdPreloadName,
			envVarOtelExporterOtlpEndpointName,
			envVarOtelExporterOtlpProtocolName,
			envVarOtelLogsExporterName,
			util.OtelPropagatorsEnvVarName,
		}
		value := func(v string) *EnvVarExpectation {
			return &EnvVarExpectation{Value: v}
		}
		withValueFrom := func(name string) corev1.EnvVar {
			return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"},
			}}
		}
		verifyOwnedEnvVar := func(expectation *EnvVarExpectation, container *corev1.Container, envVarName string) {
			if expectation != nil && expectation.Value == "" && expectation.ValueFrom == "" {
				envVar := FindEnvVarByName(container.Env, envVarName)
				Expect(envVar).ToNot(BeNil(), envVarName)
				Expect(*envVar).To(Equal(corev1.EnvVar{Name: envVarName}))
				return
			}
			VerifyEnvVarOrUnset(expectation, container.Env, envVarName, container.Name)
		}
		operatorValues := map[string]*EnvVarExpectation{
			envVarLdPreloadName:                value(envVarLdPreloadValue),
			envVarOtelExporterOtlpEndpointName: value(OTelCollectorNodeLocalBaseUrlTest),
			envVarOtelExporterOtlpProtocolName: value(common.ProtocolHttpProtobuf),
			envVarOtelLogsExporterName:         value(envVarOtelLogsExporterNoneValue),
		}
		operatorEntries := map[string]*modifiedEnvVarEntry{
			envVarLdPreloadName:                ownedBy(nil, envVarLdPreloadValue),
			envVarOtelExporterOtlpEndpointName: ownedBy(nil, OTelCollectorNodeLocalBaseUrlTest),
			envVarOtelExporterOtlpProtocolName: ownedBy(nil, common.ProtocolHttpProtobuf),
			envVarOtelLogsExporterName:         ownedBy(nil, envVarOtelLogsExporterNoneValue),
		}

		type ownedEnvVarsTest struct {
			instrumentedBefore                    bool
			envVars                               []corev1.EnvVar
			existingEntries                       map[string]*modifiedEnvVarEntry
			clusterInstrumentationConfig          *util.ClusterInstrumentationConfig
			namespaceInstrumentationConfig        *dash0v1beta1.NamespaceInstrumentationConfig
			expectedEnvVars                       map[string]*EnvVarExpectation
			expectedEntries                       map[string]*modifiedEnvVarEntry
			envVarsChangedByUser                  []corev1.EnvVar
			expectedEnvVarsAfterUninstrumentation map[string]*EnvVarExpectation
		}

		DescribeTable("should track the modifications of the env vars the operator sets",
			func(testConfig ownedEnvVarsTest) {
				container := &corev1.Container{Name: ownedEnvVarsTestContainerName, Env: testConfig.envVars}
				podMeta := &metav1.ObjectMeta{}
				if testConfig.instrumentedBefore {
					podMeta = instrumentedPodMeta()
				}
				if testConfig.existingEntries != nil {
					annotation, err := json.Marshal(
						map[string]map[string]*modifiedEnvVarEntry{ownedEnvVarsTestContainerName: testConfig.existingEntries},
					)
					Expect(err).ToNot(HaveOccurred())
					podMeta.Annotations = map[string]string{modifiedEnvVarsAnnotationName: string(annotation)}
				}
				clusterInstrumentationConfig := clusterInstrumentationConfigWithInitContainer
				if testConfig.clusterInstrumentationConfig != nil {
					clusterInstrumentationConfig = testConfig.clusterInstrumentationConfig
				}
				namespaceInstrumentationConfig := DefaultNamespaceInstrumentationConfig
				if testConfig.namespaceInstrumentationConfig != nil {
					namespaceInstrumentationConfig = *testConfig.namespaceInstrumentationConfig
				}
				modifier := NewResourceModifier(
					clusterInstrumentationConfig,
					namespaceInstrumentationConfig,
					testActor,
					logger,
				)

				modifier.addEnvironmentVariables(container, &metav1.ObjectMeta{}, podMeta)

				for _, envVarName := range ownedEnvVarNames {
					verifyOwnedEnvVar(testConfig.expectedEnvVars[envVarName], container, envVarName)
					Expect(modifiedEnvVarEntryOf(podMeta, container.Name, envVarName)).To(
						Equal(testConfig.expectedEntries[envVarName]),
						envVarName,
					)
				}
				containers := []corev1.Container{*container}
				Expect(otelExportEnvVarsWillBeUpdatedForAtLeastOneContainer(
					podMeta, containers, clusterInstrumentationConfig,
				)).To(BeFalse())
				Expect(otelLogsExporterEnvVarWillBeUpdatedForAtLeastOneContainer(
					podMeta, containers, namespaceInstrumentationConfig,
				)).To(BeFalse())
				Expect(otelPropagatorsEnvVarWillBeUpdatedForAtLeastOneContainer(
					podMeta, containers, namespaceInstrumentationConfig,
				)).To(BeFalse())

				By("uninstrumenting the container")
				for _, envVar := range testConfig.envVarsChangedByUser {
					setEnvironmentVariableValue(container, envVar.Name, envVar.Value)
				}
				podMeta.Labels = instrumentedPodMeta().Labels
				modifier.removeEnvironmentVariables(container, podMeta)

				for _, envVarName := range ownedEnvVarNames {
					verifyOwnedEnvVar(testConfig.expectedEnvVarsAfterUninstrumentation[envVarName], container, envVarName)
				}
				Expect(podMeta.Annotations).ToNot(HaveKey(modifiedEnvVarsAnnotationName))
			},
			Entry("should set the env vars and remove them on uninstrumentation", ownedEnvVarsTest{
				expectedEnvVars: operatorValues,
				expectedEntries: operatorEntries,
			}),
			Entry("should add to the user's values and restore them exactly on uninstrumentation", ownedEnvVarsTest{
				envVars: []corev1.EnvVar{
					{Name: envVarLdPreloadName, Value: "one.so:two.so"},
					{Name: envVarOtelLogsExporterName, Value: "otlp"},
					{Name: util.OtelPropagatorsEnvVarName, Value: "b3"},
				},
				namespaceInstrumentationConfig: &dash0v1beta1.NamespaceInstrumentationConfig{
					LogCollectionEnabled:    true,
					TraceContextPropagators: new("tracecontext"),
				},
				expectedEnvVars: withOverrides(operatorValues, map[string]*EnvVarExpectation{
					envVarLdPreloadName:            value(envVarLdPreloadValue + " one.so:two.so"),
					envVarOtelLogsExporterName:     value("otlp"),
					util.OtelPropagatorsEnvVarName: value("b3"),
				}),
				expectedEntries: withOverrides(operatorEntries, map[string]*modifiedEnvVarEntry{
					envVarLdPreloadName:            ownedBy(new("one.so:two.so"), envVarLdPreloadValue+" one.so:two.so"),
					envVarOtelLogsExporterName:     ownedBy(new("otlp"), "otlp"),
					util.OtelPropagatorsEnvVarName: ownedBy(new("b3"), "b3"),
				}),
				expectedEnvVarsAfterUninstrumentation: map[string]*EnvVarExpectation{
					envVarLdPreloadName:            value("one.so:two.so"),
					envVarOtelLogsExporterName:     value("otlp"),
					util.OtelPropagatorsEnvVarName: value("b3"),
				},
			}),
			Entry("should keep user values that equal the values the operator would set", ownedEnvVarsTest{
				envVars: []corev1.EnvVar{
					{Name: envVarOtelExporterOtlpEndpointName, Value: OTelCollectorNodeLocalBaseUrlTest},
					{Name: envVarOtelExporterOtlpProtocolName, Value: common.ProtocolHttpProtobuf},
					{Name: envVarOtelLogsExporterName, Value: envVarOtelLogsExporterNoneValue},
					{Name: util.OtelPropagatorsEnvVarName, Value: "tracecontext"},
				},
				namespaceInstrumentationConfig: &dash0v1beta1.NamespaceInstrumentationConfig{
					LogCollectionEnabled:            true,
					PreviousLogCollectionEnabled:    true,
					TraceContextPropagators:         new("tracecontext"),
					PreviousTraceContextPropagators: new("tracecontext"),
				},
				expectedEnvVars: withOverrides(operatorValues, map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: value("tracecontext"),
				}),
				expectedEntries: map[string]*modifiedEnvVarEntry{
					envVarLdPreloadName: ownedBy(nil, envVarLdPreloadValue),
					envVarOtelExporterOtlpEndpointName: ownedBy(
						new(OTelCollectorNodeLocalBaseUrlTest),
						OTelCollectorNodeLocalBaseUrlTest,
					),
					envVarOtelExporterOtlpProtocolName: ownedBy(
						new(common.ProtocolHttpProtobuf),
						common.ProtocolHttpProtobuf,
					),
					envVarOtelLogsExporterName: ownedBy(
						new(envVarOtelLogsExporterNoneValue),
						envVarOtelLogsExporterNoneValue,
					),
					util.OtelPropagatorsEnvVarName: ownedBy(new("tracecontext"), "tracecontext"),
				},
				expectedEnvVarsAfterUninstrumentation: withOverrides(operatorValues, map[string]*EnvVarExpectation{
					envVarLdPreloadName:            nil,
					util.OtelPropagatorsEnvVarName: value("tracecontext"),
				}),
			}),
			Entry("should set OTEL_EXPORTER_OTLP_* if the user's endpoint is one of the operator's collector URLs and restore it on uninstrumentation", ownedEnvVarsTest{
				envVars: []corev1.EnvVar{
					{Name: envVarOtelExporterOtlpEndpointName, Value: OTelCollectorServiceBaseUrlTest},
				},
				expectedEnvVars: operatorValues,
				expectedEntries: withOverrides(operatorEntries, map[string]*modifiedEnvVarEntry{
					envVarOtelExporterOtlpEndpointName: ownedBy(
						new(OTelCollectorServiceBaseUrlTest),
						OTelCollectorNodeLocalBaseUrlTest,
					),
				}),
				expectedEnvVarsAfterUninstrumentation: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: value(OTelCollectorServiceBaseUrlTest),
				},
			}),
			Entry("should update the values the operator has set when the configuration changes", ownedEnvVarsTest{
				instrumentedBefore: true,
				envVars: []corev1.EnvVar{
					{Name: envVarOtelExporterOtlpEndpointName, Value: OTelCollectorNodeLocalBaseUrlTest},
					{Name: envVarOtelExporterOtlpProtocolName, Value: common.ProtocolHttpProtobuf},
					{Name: envVarOtelLogsExporterName, Value: envVarOtelLogsExporterNoneValue},
					{Name: envVarLdPreloadName, Value: envVarLdPreloadValue},
					{Name: util.OtelPropagatorsEnvVarName, Value: "tracecontext"},
				},
				existingEntries: withOverrides(operatorEntries, map[string]*modifiedEnvVarEntry{
					util.OtelPropagatorsEnvVarName: ownedBy(nil, "tracecontext"),
				}),
				clusterInstrumentationConfig: clusterInstrumentationConfigWithServiceUrl,
				namespaceInstrumentationConfig: &dash0v1beta1.NamespaceInstrumentationConfig{
					TraceContextPropagators: new("b3"),
				},
				expectedEnvVars: withOverrides(operatorValues, map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: value(OTelCollectorServiceBaseUrlTest),
					envVarOtelLogsExporterName:         nil,
					util.OtelPropagatorsEnvVarName:     value("b3"),
				}),
				expectedEntries: withOverrides(operatorEntries, map[string]*modifiedEnvVarEntry{
					envVarOtelExporterOtlpEndpointName: ownedBy(nil, OTelCollectorServiceBaseUrlTest),
					envVarOtelLogsExporterName:         nil,
					util.OtelPropagatorsEnvVarName:     ownedBy(nil, "b3"),
				}),
			}),
			Entry("should leave values alone that the user has changed after the instrumentation", ownedEnvVarsTest{
				namespaceInstrumentationConfig: &dash0v1beta1.NamespaceInstrumentationConfig{
					LogCollectionEnabled:    true,
					TraceContextPropagators: new("tracecontext"),
				},
				expectedEnvVars: withOverrides(operatorValues, map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: value("tracecontext"),
				}),
				expectedEntries: withOverrides(operatorEntries, map[string]*modifiedEnvVarEntry{
					util.OtelPropagatorsEnvVarName: ownedBy(nil, "tracecontext"),
				}),
				envVarsChangedByUser: []corev1.EnvVar{
					{Name: envVarOtelExporterOtlpEndpointName, Value: "http://my-collector:4318"},
					{Name: envVarOtelLogsExporterName, Value: "otlp"},
					{Name: util.OtelPropagatorsEnvVarName, Value: "b3"},
				},
				expectedEnvVarsAfterUninstrumentation: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: value("http://my-collector:4318"),
					envVarOtelExporterOtlpProtocolName: value(common.ProtocolHttpProtobuf),
					envVarOtelLogsExporterName:         value("otlp"),
					util.OtelPropagatorsEnvVarName:     value("b3"),
				},
			}),
			Entry("should restore an empty user value", ownedEnvVarsTest{
				envVars: []corev1.EnvVar{
					{Name: envVarOtelLogsExporterName, Value: ""},
					{Name: util.OtelPropagatorsEnvVarName, Value: " "},
				},
				namespaceInstrumentationConfig: &dash0v1beta1.NamespaceInstrumentationConfig{
					LogCollectionEnabled:    true,
					TraceContextPropagators: new("tracecontext"),
				},
				expectedEnvVars: withOverrides(operatorValues, map[string]*EnvVarExpectation{
					util.OtelPropagatorsEnvVarName: value("tracecontext"),
				}),
				expectedEntries: withOverrides(operatorEntries, map[string]*modifiedEnvVarEntry{
					envVarOtelLogsExporterName:     ownedBy(new(""), envVarOtelLogsExporterNoneValue),
					util.OtelPropagatorsEnvVarName: ownedBy(new(" "), "tracecontext"),
				}),
				expectedEnvVarsAfterUninstrumentation: map[string]*EnvVarExpectation{
					envVarOtelLogsExporterName:     {},
					util.OtelPropagatorsEnvVarName: value(" "),
				},
			}),
			Entry("should derive the user's values of a workload instrumented without modification tracking", ownedEnvVarsTest{
				instrumentedBefore: true,
				envVars: []corev1.EnvVar{
					{Name: envVarLdPreloadName, Value: envVarLdPreloadValue + " one.so"},
					{Name: envVarOtelExporterOtlpEndpointName, Value: OTelCollectorServiceBaseUrlTest},
					{Name: envVarOtelExporterOtlpProtocolName, Value: common.ProtocolHttpProtobuf},
					{Name: envVarOtelLogsExporterName, Value: envVarOtelLogsExporterNoneValue},
					{Name: util.OtelPropagatorsEnvVarName, Value: "tracecontext"},
				},
				namespaceInstrumentationConfig: &dash0v1beta1.NamespaceInstrumentationConfig{
					LogCollectionEnabled:            true,
					PreviousLogCollectionEnabled:    true,
					TraceContextPropagators:         new("b3"),
					PreviousTraceContextPropagators: new("tracecontext"),
				},
				expectedEnvVars: withOverrides(operatorValues, map[string]*EnvVarExpectation{
					envVarLdPreloadName:            value(envVarLdPreloadValue + " one.so"),
					util.OtelPropagatorsEnvVarName: value("b3"),
				}),
				expectedEntries: withOverrides(operatorEntries, map[string]*modifiedEnvVarEntry{
					envVarLdPreloadName: ownedBy(
						new(envVarLdPreloadValue+" one.so"),
						envVarLdPreloadValue+" one.so",
					),
					util.OtelPropagatorsEnvVarName: ownedBy(nil, "b3"),
				}),
				expectedEnvVarsAfterUninstrumentation: map[string]*EnvVarExpectation{
					envVarLdPreloadName: value("one.so"),
				},
			}),
			Entry("should keep the user's values of a workload instrumented without modification tracking", ownedEnvVarsTest{
				instrumentedBefore: true,
				envVars: []corev1.EnvVar{
					{Name: envVarOtelExporterOtlpEndpointName, Value: "http://my-collector:4317"},
					{Name: envVarOtelExporterOtlpProtocolName, Value: common.ProtocolGrpc},
					{Name: envVarOtelLogsExporterName, Value: "otlp"},
					{Name: util.OtelPropagatorsEnvVarName, Value: "b3"},
				},
				namespaceInstrumentationConfig: &dash0v1beta1.NamespaceInstrumentationConfig{
					LogCollectionEnabled:            true,
					PreviousLogCollectionEnabled:    true,
					TraceContextPropagators:         new("tracecontext"),
					PreviousTraceContextPropagators: new("tracecontext"),
				},
				expectedEnvVars: withOverrides(operatorValues, map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: value("http://my-collector:4317"),
					envVarOtelExporterOtlpProtocolName: value(common.ProtocolGrpc),
					envVarOtelLogsExporterName:         value("otlp"),
					util.OtelPropagatorsEnvVarName:     value("b3"),
				}),
				expectedEntries: withOverrides(operatorEntries, map[string]*modifiedEnvVarEntry{
					envVarOtelExporterOtlpEndpointName: ownedBy(
						new("http://my-collector:4317"),
						"http://my-collector:4317",
					),
					envVarOtelExporterOtlpProtocolName: ownedBy(new(common.ProtocolGrpc), common.ProtocolGrpc),
					envVarOtelLogsExporterName:         ownedBy(new("otlp"), "otlp"),
					util.OtelPropagatorsEnvVarName:     ownedBy(new("b3"), "b3"),
				}),
				expectedEnvVarsAfterUninstrumentation: map[string]*EnvVarExpectation{
					envVarOtelExporterOtlpEndpointName: value("http://my-collector:4317"),
					envVarOtelExporterOtlpProtocolName: value(common.ProtocolGrpc),
					envVarOtelLogsExporterName:         value("otlp"),
					util.OtelPropagatorsEnvVarName:     value("b3"),
				},
			}),
			Entry("should not track env vars that use ValueFrom", ownedEnvVarsTest{
				envVars: []corev1.EnvVar{
					withValueFrom(envVarLdPreloadName),
					withValueFrom(envVarOtelExporterOtlpEndpointName),
					withValueFrom(envVarOtelLogsExporterName),
					withValueFrom(util.OtelPropagatorsEnvVarName),
				},
				namespaceInstrumentationConfig: &dash0v1beta1.NamespaceInstrumentationConfig{
					LogCollectionEnabled:    true,
					TraceContextPropagators: new("tracecontext"),
				},
				expectedEnvVars: map[string]*EnvVarExpectation{
					envVarLdPreloadName:                {ValueFrom: "metadata.name"},
					envVarOtelExporterOtlpEndpointName: {ValueFrom: "metadata.name"},
					envVarOtelLogsExporterName:         {ValueFrom: "metadata.name"},
					util.OtelPropagatorsEnvVarName:     {ValueFrom: "metadata.name"},
				},
				expectedEnvVarsAfterUninstrumentation: map[string]*EnvVarExpectation{
					envVarLdPreloadName:                {ValueFrom: "metadata.name"},
					envVarOtelExporterOtlpEndpointName: {ValueFrom: "metadata.name"},
					envVarOtelLogsExporterName:         {ValueFrom: "metadata.name"},
					util.OtelPropagatorsEnvVarName:     {ValueFrom: "metadata.name"},
				},
			}),
		)

		It("should restore the user's env vars when uninstrumenting a deployment", func() {
			workload := BasicDeployment(TestNamespaceName, DeploymentNamePrefix)
			workload.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{
				{Name: envVarLdPreloadName, Value: "one.so:two.so"},
				{Name: envVarOtelLogsExporterName, Value: envVarOtelLogsExporterNoneValue},
			}
			userEnvVars := slices.Clone(workload.Spec.Template.Spec.Containers[0].Env)

			Expect(workloadModifierInitCnt.ModifyDeployment(workload).HasBeenModified).To(BeTrue())
			Expect(workload.Spec.Template.Annotations).To(HaveKey(modifiedEnvVarsAnnotationName))

			Expect(workloadModifierInitCnt.RevertDeployment(workload).HasBeenModified).To(BeTrue())
			Expect(workload.Spec.Template.Spec.Containers[0].Env).To(Equal(userEnvVars))
			Expect(workload.Spec.Template.Annotations).ToNot(HaveKey(modifiedEnvVarsAnnotationName))
		})

		DescribeTable("migrate the legacy Dash0 injector log level",
			func(testConfig envVarModificationTest) {
				container := &corev1.Container{Env: testConfig.envVars}
				workloadModifier.migrateLegacyInjectorLogLevel(container)
				Expect(container.Env).To(HaveLen(len(testConfig.expectations)))
				VerifyEnvVarsFromMap(
					testConfig.expectations,
					container.Env,
				)
			},
			Entry("should migrate the legacy Dash0 injector log level", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "DASH0_INJECTOR_LOG_LEVEL", Value: "none"},
				},
				expectations: map[string]*EnvVarExpectation{
					"OTEL_INJECTOR_LOG_LEVEL": {Value: "none"},
				},
			}),
			Entry("should not migrate the legacy Dash0 injector log level if OTEL_INJECTOR_LOG_LEVEL is already set", envVarModificationTest{
				envVars: []corev1.EnvVar{
					{Name: "DASH0_INJECTOR_LOG_LEVEL", Value: "none"},
					{Name: "OTEL_INJECTOR_LOG_LEVEL", Value: "info"},
				},
				expectations: map[string]*EnvVarExpectation{
					"DASH0_INJECTOR_LOG_LEVEL": {Value: "none"},
					"OTEL_INJECTOR_LOG_LEVEL":  {Value: "info"},
				},
			}),
		)

		type safeToEvictLocalVolumesAnnotationTest struct {
			input    map[string]string
			expected map[string]string
		}

		DescribeTable("should add safe-to-evict local volumes annotation to pod annotations",
			func(testConfig safeToEvictLocalVolumesAnnotationTest) {
				podMeta := metav1.ObjectMeta{
					Annotations: testConfig.input,
				}
				workloadModifier.addSafeToEvictLocalVolumesAnnotation(&podMeta)
				Expect(podMeta.Annotations).To(HaveLen(len(testConfig.expected)))
				for key, expectedValue := range testConfig.expected {
					Expect(podMeta.Annotations[key]).To(Equal(expectedValue))
				}
			},
			Entry("should add annotation if annotations are nil", safeToEvictLocalVolumesAnnotationTest{
				input: nil,
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": dash0VolumeName,
				},
			}),
			Entry("should add annotation zero annotations are present", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": dash0VolumeName,
				},
			}),
			Entry("should leave other annotations alone", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"a": "b",
					"c": "d",
				},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": dash0VolumeName,
					"a": "b",
					"c": "d",
				},
			}),
			Entry("should add volume name to empty annotation list", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "",
					"other": "annotation",
				},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": dash0VolumeName,
					"other": "annotation",
				},
			}),
			Entry("should add volume name to empty annotation list with whitespace", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "  ",
					"other": "annotation",
				},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": dash0VolumeName,
					"other": "annotation",
				},
			}),
			Entry("should add Dash0 volume name to non-empty annotation list", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "volume-one, volume-two",
					"other": "annotation",
				},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "volume-one,volume-two," + dash0VolumeName,
					"other": "annotation",
				},
			}),
			Entry("should add Dash0 volume name to non-empty annotation list with whitespace", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "  volume-one , , volume-two  ",
					"other": "annotation",
				},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "volume-one,volume-two," + dash0VolumeName,
					"other": "annotation",
				},
			}),
			Entry("should leave annotation unchanged if it already has the Dash0 volume name", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "  volume-one ,  dash0-instrumentation , volume-two  ",
					"other": "annotation",
				},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "  volume-one ,  dash0-instrumentation , volume-two  ",
					"other": "annotation",
				},
			}),
		)

		DescribeTable("should remove safe-to-evict local volume annotation from pod annotations",
			func(testConfig safeToEvictLocalVolumesAnnotationTest) {
				podMeta := metav1.ObjectMeta{
					Annotations: testConfig.input,
				}
				workloadModifier.removeSafeToEvictLocalVolumesAnnotation(&podMeta)
				if testConfig.expected == nil {
					Expect(podMeta.Annotations).To(BeNil())
					return
				}
				Expect(podMeta.Annotations).To(HaveLen(len(testConfig.expected)))
				for key, expectedValue := range testConfig.expected {
					Expect(podMeta.Annotations[key]).To(Equal(expectedValue))
				}
			},
			Entry("should leave nil annotations unchanged", safeToEvictLocalVolumesAnnotationTest{
				input:    nil,
				expected: nil,
			}),
			Entry("should leave empty annotations unchanged", safeToEvictLocalVolumesAnnotationTest{
				input:    map[string]string{},
				expected: map[string]string{},
			}),
			Entry("should leave other annotations alone", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"a": "b",
					"c": "d",
				},
				expected: map[string]string{
					"a": "b",
					"c": "d",
				},
			}),
			Entry("should remove Dash0 volume name if it is the only element", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": dash0VolumeName,
					"other": "annotation",
				},
				expected: map[string]string{
					"other": "annotation",
				},
			}),
			Entry("should remove Dash0 volume name if it is the only element, but has surrounding whitespace", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "  dash0-instrumentation  ",
					"other": "annotation",
				},
				expected: map[string]string{
					"other": "annotation",
				},
			}),
			Entry("should do nothing if the annotation only lists other volumes", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "volume-one, volume-two",
					"other": "annotation",
				},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "volume-one, volume-two",
					"other": "annotation",
				},
			}),
			Entry("should remove the Dash0 volume name from a list of volumes, at the start", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "dash0-instrumentation,volume-1,volume-2",
					"other": "annotation",
				},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "volume-1,volume-2",
					"other": "annotation",
				},
			}),
			Entry("should remove the Dash0 volume name from a list of volumes, in the middle", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "volume-1,dash0-instrumentation,volume-2",
					"other": "annotation",
				},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "volume-1,volume-2",
					"other": "annotation",
				},
			}),
			Entry("should remove the Dash0 volume name from a list of volumes, at the end", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "volume-1,volume-2,dash0-instrumentation",
					"other": "annotation",
				},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "volume-1,volume-2",
					"other": "annotation",
				},
			}),
			Entry("should remove the Dash0 volume name from a list of volumes with whitepsace", safeToEvictLocalVolumesAnnotationTest{
				input: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": " volume-1 , dash0-instrumentation , volume-2",
					"other": "annotation",
				},
				expected: map[string]string{
					"cluster-autoscaler.kubernetes.io/safe-to-evict-local-volumes": "volume-1,volume-2",
					"other": "annotation",
				},
			}),
		)
	})
})
