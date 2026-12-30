// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/images/pkg/common"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

type collectorSelfMonitoringExpectations struct {
	endpoint       string
	protocol       string
	authTokenValue string
	secretRefName  string
	secretRefKey   string
	otlpHeaders    map[string]string
	exportIsDash0  bool
}

const (
	numberOfResourcesWithKubernetesInfrastructureMetricsCollectionEnabled    = 14
	numberOfResourcesWithoutKubernetesInfrastructureMetricsCollectionEnabled = 9

	otelExporterOtlpEndpointEnvVarName = "OTEL_EXPORTER_OTLP_ENDPOINT"
	otelExporterOtlpHeadersEnvVarName  = "OTEL_EXPORTER_OTLP_HEADERS"
	otelExporterOtlpProtocolEnvVarName = "OTEL_EXPORTER_OTLP_PROTOCOL"
)

// Test helper functions for creating exporters
func defaultDash0ExportersWithToken() otlpExporters {
	return otlpExporters{
		Default: []otlpExporter{{
			Name:     "otlp_grpc/dash0/default",
			Endpoint: EndpointDash0Test,
			Authorization: &dash0ExporterAuthorization{
				EnvVarName: authEnvVarNameDefault,
				Authorization: dash0common.Authorization{
					Token: &AuthorizationTokenTest,
				},
			},
			Headers: []dash0common.Header{
				{
					Name:  util.AuthorizationHeaderName,
					Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefault),
				},
			},
		}},
	}
}

func defaultDash0ExportersWithSecretRef() otlpExporters {
	return otlpExporters{
		Default: []otlpExporter{{
			Name:     "otlp_grpc/dash0/default",
			Endpoint: EndpointDash0Test,
			Authorization: &dash0ExporterAuthorization{
				EnvVarName: authEnvVarNameDefault,
				Authorization: dash0common.Authorization{
					SecretRef: &SecretRefTest,
				},
			},
			Headers: []dash0common.Header{
				{
					Name:  util.AuthorizationHeaderName,
					Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefault),
				},
			},
		}},
	}
}

func defaultDash0ExportersWithCustomDataset() otlpExporters {
	return otlpExporters{
		Default: []otlpExporter{{
			Name:     "otlp_grpc/dash0/default",
			Endpoint: EndpointDash0Test,
			Authorization: &dash0ExporterAuthorization{
				EnvVarName: authEnvVarNameDefault,
				Authorization: dash0common.Authorization{
					Token: &AuthorizationTokenTest,
				},
			},
			Headers: []dash0common.Header{
				{
					Name:  util.AuthorizationHeaderName,
					Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefault),
				},
				{
					Name:  util.Dash0DatasetHeaderName,
					Value: DatasetCustomTest,
				},
			},
		}},
	}
}

func defaultGrpcExporters() otlpExporters {
	return otlpExporters{
		Default: []otlpExporter{{
			Name:     "otlp_grpc/default",
			Endpoint: EndpointGrpcTest,
			Headers: []dash0common.Header{
				{Name: "Key", Value: "Value"},
			},
		}},
	}
}

func defaultHttpExporters() otlpExporters {
	return otlpExporters{
		Default: []otlpExporter{{
			Name:     "otlp_http/default/proto",
			Endpoint: EndpointHttpTest,
			Encoding: "proto",
			Headers: []dash0common.Header{
				{Name: "Key", Value: "Value"},
			},
		}},
	}
}

func multipleDefaultDash0Exporters() otlpExporters {
	alternativeToken := AuthorizationTokenTestAlternative
	return otlpExporters{
		Default: []otlpExporter{
			{
				Name:     "otlp_grpc/dash0/default_0",
				Endpoint: EndpointDash0Test,
				Authorization: &dash0ExporterAuthorization{
					EnvVarName: authEnvVarNameDefaultIndexed(0),
					Authorization: dash0common.Authorization{
						Token: &AuthorizationTokenTest,
					},
				},
				Headers: []dash0common.Header{
					{
						Name:  util.AuthorizationHeaderName,
						Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefaultIndexed(0)),
					},
				},
			},
			{
				Name:     "otlp_grpc/dash0/default_1",
				Endpoint: EndpointDash0TestAlternative,
				Authorization: &dash0ExporterAuthorization{
					EnvVarName: authEnvVarNameDefaultIndexed(1),
					Authorization: dash0common.Authorization{
						Token: &alternativeToken,
					},
				},
				Headers: []dash0common.Header{
					{
						Name:  util.AuthorizationHeaderName,
						Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefaultIndexed(1)),
					},
				},
			},
		},
	}
}

func multipleMixedDefaultExporters() otlpExporters {
	return otlpExporters{
		Default: []otlpExporter{
			{
				Name:     "otlp_grpc/dash0/default_0",
				Endpoint: EndpointDash0Test,
				Authorization: &dash0ExporterAuthorization{
					EnvVarName: authEnvVarNameDefaultIndexed(0),
					Authorization: dash0common.Authorization{
						Token: &AuthorizationTokenTest,
					},
				},
				Headers: []dash0common.Header{
					{
						Name:  util.AuthorizationHeaderName,
						Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefaultIndexed(0)),
					},
				},
			},
			{
				Name:     "otlp_grpc/default_1",
				Endpoint: EndpointGrpcTest,
				Headers: []dash0common.Header{
					{Name: "Key", Value: "Value"},
				},
			},
			{
				Name:     "otlp_http/default_2/proto",
				Endpoint: EndpointHttpTest,
				Encoding: "proto",
				Headers: []dash0common.Header{
					{Name: "Key", Value: "Value"},
				},
			},
		},
	}
}

func multipleDefaultAndNamespacedExporters() otlpExporters {
	alternativeToken := AuthorizationTokenTestAlternative
	return otlpExporters{
		Default: []otlpExporter{
			{
				Name:     "otlp_grpc/dash0/default_0",
				Endpoint: EndpointDash0Test,
				Authorization: &dash0ExporterAuthorization{
					EnvVarName: authEnvVarNameDefaultIndexed(0),
					Authorization: dash0common.Authorization{
						Token: &AuthorizationTokenTest,
					},
				},
				Headers: []dash0common.Header{
					{
						Name:  util.AuthorizationHeaderName,
						Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefaultIndexed(0)),
					},
				},
			},
			{
				Name:     "otlp_grpc/default_1",
				Endpoint: EndpointGrpcTest,
				Headers: []dash0common.Header{
					{Name: "Key", Value: "Value"},
				},
			},
		},
		Namespaced: namespacedOtlpExporters{
			"namespace-1": {
				{
					Name:     "otlp_grpc/dash0/ns/namespace-1_0",
					Endpoint: EndpointDash0TestAlternative,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNsIndexed("namespace-1", 0),
						Authorization: dash0common.Authorization{
							Token: &alternativeToken,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNsIndexed("namespace-1", 0)),
						},
					},
				},
				{
					Name:     "otlp_http/ns/namespace-1_1/proto",
					Endpoint: EndpointHttpTest,
					Encoding: "proto",
					Headers: []dash0common.Header{
						{Name: "Key", Value: "Value"},
					},
				},
			},
		},
	}
}

func multipleDefaultAndMultipleNamespacedExporters() otlpExporters {
	alternativeToken := AuthorizationTokenTestAlternative
	return otlpExporters{
		Default: []otlpExporter{
			{
				Name:     "otlp_grpc/dash0/default_0",
				Endpoint: EndpointDash0Test,
				Authorization: &dash0ExporterAuthorization{
					EnvVarName: authEnvVarNameDefaultIndexed(0),
					Authorization: dash0common.Authorization{
						Token: &AuthorizationTokenTest,
					},
				},
				Headers: []dash0common.Header{
					{
						Name:  util.AuthorizationHeaderName,
						Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefaultIndexed(0)),
					},
				},
			},
			{
				Name:     "otlp_grpc/default_1",
				Endpoint: EndpointGrpcTest,
				Headers: []dash0common.Header{
					{Name: "Key", Value: "Value"},
				},
			},
		},
		Namespaced: namespacedOtlpExporters{
			"namespace-1": {
				{
					Name:     "otlp_grpc/dash0/ns/namespace-1_0",
					Endpoint: EndpointDash0TestAlternative,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNsIndexed("namespace-1", 0),
						Authorization: dash0common.Authorization{
							Token: &alternativeToken,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNsIndexed("namespace-1", 0)),
						},
					},
				},
				{
					Name:     "otlp_http/ns/namespace-1_1/proto",
					Endpoint: EndpointHttpTest,
					Encoding: "proto",
					Headers: []dash0common.Header{
						{Name: "Key", Value: "Value"},
					},
				},
			},
			"namespace-2": {
				{
					Name:     "otlp_grpc/dash0/ns/namespace-2_0",
					Endpoint: EndpointDash0TestAlternative,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNsIndexed("namespace-2", 0),
						Authorization: dash0common.Authorization{
							Token: &alternativeToken,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNsIndexed("namespace-2", 0)),
						},
					},
				},
			},
			"namespace-3": {
				{
					Name:     "otlp_grpc/dash0/ns/namespace-3_0",
					Endpoint: EndpointDash0TestAlternative,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNsIndexed("namespace-3", 0),
						Authorization: dash0common.Authorization{
							Token: &alternativeToken,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNsIndexed("namespace-3", 0)),
						},
					},
				},
				{
					Name:     "otlp_http/ns/namespace-3_1/proto",
					Endpoint: EndpointHttpTest,
					Encoding: "proto",
					Headers: []dash0common.Header{
						{Name: "Key", Value: "Value"},
					},
				},
			},
		},
	}
}

var _ = Describe("The desired state of the OpenTelemetry Collector resources", func() {
	It("should derive the trace reservoir storage size limit and ephemeral-storage request from max disk bytes", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			Images:            TestImages,
			SignalControl: SignalControlConfig{
				Enabled:                       true,
				SamplingEnabled:               true,
				SamplingReservoirType:         "disk",
				SamplingReservoirMaxDiskBytes: 1024 * 1024 * 1024, // 1Gi -> derived 1280Mi (x1.25)
				SamplingReservoirMetricLevel:  "basic",
				Endpoint:                      "decision-maker.example.com:443",
				ApiEndpoint:                   "https://control-plane-api.dash0.com",
				Dataset:                       "default",
			},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		signalControlCollector := getSignalControlCollector(desiredState)
		Expect(signalControlCollector).NotTo(BeNil())
		signalControlPodSpec := signalControlCollector.Spec.Template.Spec

		reservoirVolume := FindVolumeByName(signalControlPodSpec.Volumes, "trace-reservoir")
		Expect(reservoirVolume).NotTo(BeNil())
		Expect(reservoirVolume.VolumeSource.EmptyDir).NotTo(BeNil())
		Expect(reservoirVolume.VolumeSource.EmptyDir.SizeLimit).NotTo(BeNil())
		Expect(reservoirVolume.VolumeSource.EmptyDir.SizeLimit.String()).To(Equal("1280Mi"))

		collectorContainer := signalControlPodSpec.Containers[0]
		Expect(collectorContainer.Name).To(Equal("opentelemetry-collector"))
		Expect(collectorContainer.Resources.Requests.StorageEphemeral().String()).To(Equal("1280Mi"))

		// The daemonset no longer runs the sampling processor, so it needs neither the volume nor the request.
		daemonSetPodSpec := getDaemonSet(desiredState).Spec.Template.Spec
		Expect(FindVolumeByName(daemonSetPodSpec.Volumes, "trace-reservoir")).To(BeNil())
		Expect(daemonSetPodSpec.Containers[0].Resources.Requests.StorageEphemeral().IsZero()).To(BeTrue())
	})

	Describe("OTLP host ports on the DaemonSet collector container", func() {
		It("should use the configured host ports when host ports are enabled", func() {
			desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         defaultDash0ExportersWithToken(),
				Images:            TestImages,
				OtlpGrpcHostPort:  4317,
				OtlpHttpHostPort:  4318,
			}, nil, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())

			container := getDaemonSet(desiredState).Spec.Template.Spec.Containers[0]
			otlpPort := findContainerPortByName(container.Ports, "otlp")
			otlpHttpPort := findContainerPortByName(container.Ports, "otlp-http")
			Expect(otlpPort).NotTo(BeNil())
			Expect(otlpPort.ContainerPort).To(Equal(int32(4317)))
			Expect(otlpPort.HostPort).To(Equal(int32(4317)))
			Expect(otlpHttpPort).NotTo(BeNil())
			Expect(otlpHttpPort.ContainerPort).To(Equal(int32(4318)))
			Expect(otlpHttpPort.HostPort).To(Equal(int32(4318)))
		})

		It("should use the default host ports when configured with the default values", func() {
			desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         defaultDash0ExportersWithToken(),
				Images:            TestImages,
				OtlpGrpcHostPort:  DefaultOtlpGrpcHostPort,
				OtlpHttpHostPort:  DefaultOtlpHttpHostPort,
			}, nil, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())

			container := getDaemonSet(desiredState).Spec.Template.Spec.Containers[0]
			otlpPort := findContainerPortByName(container.Ports, "otlp")
			otlpHttpPort := findContainerPortByName(container.Ports, "otlp-http")
			Expect(otlpPort.HostPort).To(Equal(int32(40317)))
			Expect(otlpHttpPort.HostPort).To(Equal(int32(40318)))
		})

		It("should not set host ports when host ports are disabled, regardless of the configured values", func() {
			desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         defaultDash0ExportersWithToken(),
				Images:            TestImages,
				DisableHostPorts:  true,
				OtlpGrpcHostPort:  4317,
				OtlpHttpHostPort:  4318,
			}, nil, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())

			container := getDaemonSet(desiredState).Spec.Template.Spec.Containers[0]
			otlpPort := findContainerPortByName(container.Ports, "otlp")
			otlpHttpPort := findContainerPortByName(container.Ports, "otlp-http")
			Expect(otlpPort.ContainerPort).To(Equal(int32(4317)))
			Expect(otlpPort.HostPort).To(Equal(int32(0)))
			Expect(otlpHttpPort.ContainerPort).To(Equal(int32(4318)))
			Expect(otlpHttpPort.HostPort).To(Equal(int32(0)))
		})
	})

	Describe("the service account of the DaemonSet collector", func() {
		configWithServiceAccount := func(serviceAccountName string) *oTelColConfig {
			return &oTelColConfig{
				OperatorNamespace:           OperatorNamespace,
				NamePrefix:                  namePrefix,
				Exporters:                   defaultDash0ExportersWithToken(),
				Images:                      TestImages,
				DaemonSetServiceAccountName: serviceAccountName,
			}
		}

		expectDaemonSetServiceAccount := func(desiredState []clientObject, serviceAccountName string) {
			Expect(getDaemonSet(desiredState).Spec.Template.Spec.ServiceAccountName).To(Equal(serviceAccountName))
			roleBinding := findObjectByName(desiredState, ExpectedDaemonSetRoleBindingName).(*rbacv1.RoleBinding)
			Expect(roleBinding.Subjects).To(ConsistOf(rbacv1.Subject{
				Kind: "ServiceAccount", Name: serviceAccountName, Namespace: OperatorNamespace,
			}))
			clusterRoleBinding :=
				findObjectByName(desiredState, ExpectedDaemonSetClusterRoleBinding).(*rbacv1.ClusterRoleBinding)
			Expect(clusterRoleBinding.Subjects).To(ConsistOf(rbacv1.Subject{
				Kind: "ServiceAccount", Name: serviceAccountName, Namespace: OperatorNamespace,
			}))
		}

		It("should be the operator-managed service account by default", func() {
			desiredState, err := assembleDesiredStateForUpsert(configWithServiceAccount(""), nil, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())

			Expect(findObjectByName(desiredState, ExpectedDaemonSetServiceAccountName)).ToNot(BeNil())
			expectDaemonSetServiceAccount(desiredState, ExpectedDaemonSetServiceAccountName)
		})

		It("should be the external service account if one is configured", func() {
			desiredState, err := assembleDesiredStateForUpsert(
				configWithServiceAccount(OlmDaemonSetServiceAccountName), nil, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())

			Expect(findObjectByName(desiredState, ExpectedDaemonSetServiceAccountName)).To(BeNil())
			Expect(findObjectByName(desiredState, OlmDaemonSetServiceAccountName)).To(BeNil())
			expectDaemonSetServiceAccount(desiredState, OlmDaemonSetServiceAccountName)
		})

		It("should manage the service account if the configured name is the one of the operator-managed account", func() {
			desiredState, err := assembleDesiredStateForUpsert(
				configWithServiceAccount(ExpectedDaemonSetServiceAccountName), nil, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())

			Expect(findObjectByName(desiredState, ExpectedDaemonSetServiceAccountName)).ToNot(BeNil())
			expectDaemonSetServiceAccount(desiredState, ExpectedDaemonSetServiceAccountName)
		})

		It("should keep the operator-managed but not the external service account in the desired state for deletion",
			func() {
				desiredState, err := assembleDesiredStateForDelete(
					configWithServiceAccount(OlmDaemonSetServiceAccountName), util.ExtraConfigDefaults)
				Expect(err).ToNot(HaveOccurred())

				Expect(findObjectByName(desiredState, ExpectedDaemonSetServiceAccountName)).ToNot(BeNil())
				Expect(findObjectByName(desiredState, OlmDaemonSetServiceAccountName)).To(BeNil())
			})

		// Pruning and the removal of obsolete resources match by name only.
		It("should not share its name with a resource the operator deletes in an OLM installation", func() {
			// the OLM bundle sets DASH0_MANAGED_RESOURCE_NAME_PREFIX to dash0-operator
			config := configWithServiceAccount(OlmDaemonSetServiceAccountName)
			config.NamePrefix = "dash0-operator"
			desiredState, err := assembleDesiredStateForDelete(config, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())
			Expect(findObjectByName(desiredState, OlmDaemonSetServiceAccountName)).To(BeNil())
			for _, object := range compileObsoleteResources(OperatorNamespace, config.NamePrefix) {
				Expect(object.GetName()).ToNot(Equal(OlmDaemonSetServiceAccountName))
			}
		})
	})

	It("should not override an explicit ephemeral-storage request", func() {
		extraConfig := util.ExtraConfigDefaults
		extraConfig.CollectorDaemonSetCollectorContainerResources = util.ResourceRequirementsWithGoMemLimit{
			Limits: util.ExtraConfigDefaults.CollectorDaemonSetCollectorContainerResources.Limits,
			Requests: corev1.ResourceList{
				corev1.ResourceMemory:           resource.MustParse("500Mi"),
				corev1.ResourceEphemeralStorage: resource.MustParse("5Gi"),
			},
			GoMemLimit: util.ExtraConfigDefaults.CollectorDaemonSetCollectorContainerResources.GoMemLimit,
		}

		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			Images:            TestImages,
			SignalControl: SignalControlConfig{
				Enabled:                       true,
				SamplingEnabled:               true,
				SamplingReservoirType:         "disk",
				SamplingReservoirMaxDiskBytes: 1024 * 1024 * 1024,
				SamplingReservoirMetricLevel:  "basic",
				Endpoint:                      "decision-maker.example.com:443",
				ApiEndpoint:                   "https://control-plane-api.dash0.com",
				Dataset:                       "default",
			},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, nil, extraConfig)
		Expect(err).ToNot(HaveOccurred())

		daemonSet := getDaemonSet(desiredState)
		collectorContainer := daemonSet.Spec.Template.Spec.Containers[0]
		Expect(collectorContainer.Resources.Requests.StorageEphemeral().String()).To(Equal("5Gi"))
	})

	DescribeTable("the ephemeral-storage request of the SignalControl collector with a disk reservoir",
		func(settings *dash0v1alpha1.ContainerResourcesWithGoMemLimit, expectedEphemeralStorage string, expectedMemory string) {
			extraConfig := util.EffectiveExtraConfig(
				util.ExtraConfigDefaults, util.ExtraConfigDefaults, nil, &dash0v1alpha1.Dash0SignalControl{
					Spec: dash0v1alpha1.Dash0SignalControlSpec{
						Components: &dash0v1alpha1.SignalControlComponents{
							Collector: &dash0v1alpha1.SignalControlCollectorSettings{CollectorContainerResources: settings},
						},
					},
				})
			desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         defaultDash0ExportersWithToken(),
				Images:            TestImages,
				SignalControl: SignalControlConfig{
					Enabled:                       true,
					SamplingEnabled:               true,
					SamplingReservoirType:         "disk",
					SamplingReservoirMaxDiskBytes: 1024 * 1024 * 1024,
					SamplingReservoirMetricLevel:  "basic",
					Endpoint:                      "decision-maker.example.com:443",
					ApiEndpoint:                   "https://control-plane-api.dash0.com",
					Dataset:                       "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, nil, extraConfig)
			Expect(err).ToNot(HaveOccurred())

			collectorContainer := getSignalControlCollector(desiredState).Spec.Template.Spec.Containers[0]
			Expect(collectorContainer.Resources.Requests.StorageEphemeral().String()).To(Equal(expectedEphemeralStorage))
			Expect(collectorContainer.Resources.Requests.Memory().String()).To(Equal(expectedMemory))
		},
		Entry("is derived from max disk bytes without component settings", nil, "1280Mi", "1Gi"),
		Entry("is derived from max disk bytes if the component settings are empty",
			&dash0v1alpha1.ContainerResourcesWithGoMemLimit{}, "1280Mi", "1Gi"),
		Entry("is derived from max disk bytes if the component settings do not request ephemeral storage",
			&dash0v1alpha1.ContainerResourcesWithGoMemLimit{
				ContainerResources: dash0v1alpha1.ContainerResources{
					Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")},
				},
			}, "1280Mi", "2Gi"),
		Entry("is taken from the component settings if they request ephemeral storage",
			&dash0v1alpha1.ContainerResourcesWithGoMemLimit{
				ContainerResources: dash0v1alpha1.ContainerResources{
					Requests: corev1.ResourceList{corev1.ResourceEphemeralStorage: resource.MustParse("3Gi")},
				},
			}, "3Gi", "1Gi"),
		Entry("is derived from max disk bytes regardless of the ephemeral-storage limit of the component settings",
			&dash0v1alpha1.ContainerResourcesWithGoMemLimit{
				ContainerResources: dash0v1alpha1.ContainerResources{
					Limits: corev1.ResourceList{corev1.ResourceEphemeralStorage: resource.MustParse("1Gi")},
				},
			}, "1280Mi", "1Gi"),
	)

	It("should not provision the disk reservoir volume, mount, or ephemeral-storage request for an "+
		"in-memory reservoir", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			Images:            TestImages,
			SignalControl: SignalControlConfig{
				Enabled:                      true,
				SamplingEnabled:              true,
				SamplingReservoirType:        "serialized_memory",
				SamplingReservoirMetricLevel: "basic",
				Endpoint:                     "decision-maker.example.com:443",
				ApiEndpoint:                  "https://control-plane-api.dash0.com",
				Dataset:                      "default",
			},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		daemonSetPodSpec := getDaemonSet(desiredState).Spec.Template.Spec
		Expect(FindVolumeByName(daemonSetPodSpec.Volumes, "trace-reservoir")).To(BeNil())

		collectorContainer := daemonSetPodSpec.Containers[0]
		for _, vm := range collectorContainer.VolumeMounts {
			Expect(vm.Name).ToNot(Equal("trace-reservoir"))
		}
		Expect(collectorContainer.Resources.Requests.StorageEphemeral().IsZero()).To(BeTrue())
	})

	Describe("in SCE-only mode", func() {
		sceOnlyConfig := func() *oTelColConfig {
			return &oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         defaultDash0ExportersWithToken(),
				Images:            TestImages,
				SignalControl: SignalControlConfig{
					Enabled:     true,
					Endpoint:    "decision-maker.example.com:443",
					ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset:     "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				SignalControlSceOnlyMode:                         true,
			}
		}

		It("should only contain the SignalControl collector resources", func() {
			monitoringResources := []dash0v1beta1.Dash0Monitoring{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name:      MonitoringResourceName,
						Namespace: "namespace-1",
					},
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						LogCollection:   dash0common.LogCollection{Enabled: new(true)},
						EventCollection: dash0common.EventCollection{Enabled: new(true)},
					},
				},
			}
			desiredState, err := assembleDesiredStateForUpsert(
				sceOnlyConfig(), monitoringResources, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())

			// config map, service, pod disruption budget, deployment
			Expect(desiredState).To(HaveLen(4))
			Expect(getSignalControlCollector(desiredState)).ToNot(BeNil())
			Expect(getDaemonSet(desiredState)).To(BeNil())
			Expect(getDeployment(desiredState)).To(BeNil())
		})

		It("should contain no resources if SignalControl is not active", func() {
			config := sceOnlyConfig()
			config.SignalControl.Enabled = false
			desiredState, err := assembleDesiredStateForUpsert(config, nil, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())
			Expect(desiredState).To(BeEmpty())
		})

		It("should still contain the producer collectors when assembling the desired state for deletion", func() {
			desiredState, err := assembleDesiredStateForDelete(sceOnlyConfig(), util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())
			Expect(getSignalControlCollector(desiredState)).ToNot(BeNil())
			Expect(getDaemonSet(desiredState)).ToNot(BeNil())
			Expect(getDeployment(desiredState)).ToNot(BeNil())
		})
	})

	DescribeTable(
		"should only enable Kubernetes object collection when both the cluster-wide switch and the namespace opt-in "+
			"are set",
		func(clusterSwitchEnabled bool, namespaceOptIn bool) {
			monitoringResources := []dash0v1beta1.Dash0Monitoring{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name:      MonitoringResourceName,
						Namespace: "namespace-1",
					},
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						// Infrastructure metrics and event collection are off, so the deployment collector is only
						// created when Kubernetes object collection is active.
						EventCollection:            dash0common.EventCollection{Enabled: new(false)},
						KubernetesObjectCollection: dash0common.KubernetesObjectCollection{Enabled: new(namespaceOptIn)},
					},
				},
			}
			desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
				OperatorNamespace:                 OperatorNamespace,
				NamePrefix:                        namePrefix,
				Exporters:                         defaultDash0ExportersWithToken(),
				Images:                            TestImages,
				KubernetesObjectCollectionEnabled: clusterSwitchEnabled,
			}, monitoringResources, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())

			if clusterSwitchEnabled && namespaceOptIn {
				Expect(getDeployment(desiredState)).ToNot(BeNil())
				configMapContent := getDeploymentCollectorConfigMap(desiredState).Data["config.yaml"]
				Expect(configMapContent).To(ContainSubstring("k8s_objects/default"))
				Expect(configMapContent).To(ContainSubstring("k8s_objects/highcardinality"))
				Expect(configMapContent).To(ContainSubstring("- 'namespace-1'"))
			} else {
				Expect(getDeployment(desiredState)).To(BeNil())
			}
		},
		Entry("cluster-wide switch off, namespace opt-in off", false, false),
		Entry("cluster-wide switch off, namespace opt-in on", false, true),
		Entry("cluster-wide switch on, namespace opt-in off", true, false),
		Entry("cluster-wide switch on, namespace opt-in on", true, true),
	)

	It("should not enable Kubernetes object collection for the operator namespace", func() {
		// The manifests of the operator's own workloads can embed the ingest token in places the redaction processor
		// cannot mask, so the operator namespace must never be part of the k8s_objects receiver configuration.
		monitoringResources := []dash0v1beta1.Dash0Monitoring{
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      MonitoringResourceName,
					Namespace: OperatorNamespace,
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					EventCollection:            dash0common.EventCollection{Enabled: new(false)},
					KubernetesObjectCollection: dash0common.KubernetesObjectCollection{Enabled: new(true)},
				},
			},
		}
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace:                 OperatorNamespace,
			NamePrefix:                        namePrefix,
			Exporters:                         defaultDash0ExportersWithToken(),
			Images:                            TestImages,
			KubernetesObjectCollectionEnabled: true,
		}, monitoringResources, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())
		Expect(getDeployment(desiredState)).To(BeNil())
	})

	It("should describe the desired state as a set of Kubernetes client objects", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		Expect(desiredState).To(HaveLen(numberOfResourcesWithKubernetesInfrastructureMetricsCollectionEnabled))

		for _, wrapper := range desiredState {
			object := wrapper.object
			annotations := object.GetAnnotations()
			Expect(annotations).To(HaveLen(2))
			Expect(annotations["argocd.argoproj.io/sync-options"]).To(Equal("Prune=false"))
			Expect(annotations["argocd.argoproj.io/compare-options"]).To(Equal("IgnoreExtraneous"))
		}
		collectorConfigConfigMapContent := getDaemonSetCollectorConfigMapContent(desiredState)
		Expect(collectorConfigConfigMapContent).To(ContainSubstring(fmt.Sprintf("endpoint: %s", EndpointDash0TestQuoted)))
		Expect(collectorConfigConfigMapContent).NotTo(ContainSubstring("file/traces"))
		Expect(collectorConfigConfigMapContent).NotTo(ContainSubstring("file/metrics"))
		Expect(collectorConfigConfigMapContent).NotTo(ContainSubstring("file/logs"))

		fileOffsetConfigMapContent := getFileOffsetConfigMapContent(desiredState)
		Expect(fileOffsetConfigMapContent).NotTo(BeNil())

		daemonSet := getDaemonSet(desiredState)
		Expect(daemonSet).NotTo(BeNil())
		Expect(daemonSet.ObjectMeta.Labels["dash0.com/enable"]).To(Equal("false"))
		daemonSetPodSpec := daemonSet.Spec.Template.Spec

		Expect(daemonSetPodSpec.InitContainers).To(HaveLen(1))
		Expect(daemonSetPodSpec.InitContainers[0].Name).To(Equal("filelog-offset-init"))
		Expect(daemonSetPodSpec.Containers).To(HaveLen(3))
		daemonSetCollectorContainer := daemonSetPodSpec.Containers[0]
		Expect(daemonSetCollectorContainer.Name).To(Equal("opentelemetry-collector"))
		daemonSetCollectorContainerArgs := daemonSetCollectorContainer.Args
		daemonSetConfigReloaderContainer := daemonSetPodSpec.Containers[1]
		Expect(daemonSetConfigReloaderContainer.Name).To(Equal("configuration-reloader"))
		daemonSetFileLogOffsetSyncContainer := daemonSetPodSpec.Containers[2]
		Expect(daemonSetFileLogOffsetSyncContainer.Name).To(Equal("filelog-offset-sync"))

		Expect(daemonSetPodSpec.Volumes).To(HaveLen(6))
		configMapVolume := FindVolumeByName(daemonSetPodSpec.Volumes, "opentelemetry-collector-configmap")
		Expect(configMapVolume).NotTo(BeNil())
		Expect(configMapVolume.VolumeSource.ConfigMap.LocalObjectReference.Name).
			To(Equal(ExpectedDaemonSetCollectorConfigMapName))
		Expect(FindVolumeMountByName(daemonSetCollectorContainer.VolumeMounts, "opentelemetry-collector-configmap")).NotTo(BeNil())
		Expect(FindVolumeMountByName(daemonSetConfigReloaderContainer.VolumeMounts, "opentelemetry-collector-configmap")).NotTo(BeNil())

		pidFileVolume := FindVolumeByName(daemonSetPodSpec.Volumes, "opentelemetry-collector-pidfile")
		Expect(pidFileVolume).NotTo(BeNil())
		Expect(pidFileVolume.VolumeSource.EmptyDir).NotTo(BeNil())
		Expect(FindVolumeMountByName(daemonSetCollectorContainer.VolumeMounts, "opentelemetry-collector-pidfile")).NotTo(BeNil())
		Expect(FindVolumeMountByName(daemonSetConfigReloaderContainer.VolumeMounts, "opentelemetry-collector-pidfile")).NotTo(BeNil())
		Expect(FindVolumeMountByName(daemonSetCollectorContainer.VolumeMounts, "hostfs")).NotTo(BeNil())

		Expect(daemonSetCollectorContainer).NotTo(BeNil())
		Expect(daemonSetCollectorContainer.Image).To(Equal(CollectorImageTest))
		Expect(daemonSetCollectorContainer.ImagePullPolicy).To(Equal(corev1.PullAlways))
		Expect(daemonSetCollectorContainer.Resources.Limits.Memory().String()).To(Equal("500Mi"))
		Expect(daemonSetCollectorContainer.Resources.Requests.Memory().String()).To(Equal("500Mi"))
		Expect(daemonSetCollectorContainerArgs).To(HaveLen(2))
		Expect(daemonSetCollectorContainerArgs[0]).To(Equal("--config=file:/etc/otelcol/conf/config.yaml"))
		Expect(daemonSetCollectorContainerArgs[1]).To(Equal("--feature-gates=-processor.k8sattributes.DontEmitV0K8sConventions"))
		Expect(daemonSetCollectorContainer.VolumeMounts).To(HaveLen(6))
		Expect(daemonSetCollectorContainer.VolumeMounts).To(
			ContainElement(MatchVolumeMount("opentelemetry-collector-configmap", "/etc/otelcol/conf")))
		Expect(daemonSetCollectorContainer.VolumeMounts).To(
			ContainElement(MatchVolumeMount("opentelemetry-collector-pidfile", "/etc/otelcol/run")))
		Expect(daemonSetCollectorContainer.VolumeMounts).To(
			ContainElement(MatchVolumeMount("node-pod-logs", "/var/log/pods")))
		Expect(daemonSetCollectorContainer.VolumeMounts).To(
			ContainElement(MatchVolumeMount("node-docker-container-logs", "/var/lib/docker/containers")))
		Expect(daemonSetCollectorContainer.VolumeMounts).To(
			ContainElement(MatchVolumeMount("filelogreceiver-offsets", "/var/otelcol/filelogreceiver_offsets")))
		Expect(daemonSetCollectorContainer.VolumeMounts).To(ContainElement(MatchVolumeMount("hostfs", "/hostfs")))

		Expect(daemonSetConfigReloaderContainer).NotTo(BeNil())
		Expect(daemonSetConfigReloaderContainer.Image).To(Equal(ConfigurationReloaderImageTest))
		Expect(daemonSetConfigReloaderContainer.ImagePullPolicy).To(Equal(corev1.PullAlways))
		Expect(daemonSetConfigReloaderContainer.Resources.Limits.Memory().String()).To(Equal("26Mi"))
		Expect(daemonSetConfigReloaderContainer.Resources.Requests.Memory().String()).To(Equal("12Mi"))
		configReloaderContainerArgs := daemonSetConfigReloaderContainer.Args
		Expect(configReloaderContainerArgs).To(HaveLen(3))
		Expect(configReloaderContainerArgs[0]).To(Equal("--pidfile=/etc/otelcol/run/pid.file"))
		Expect(configReloaderContainerArgs[1]).To(Equal("--frequency=5s"))
		Expect(configReloaderContainerArgs[2]).To(Equal("/etc/otelcol/conf/config.yaml"))
		Expect(daemonSetConfigReloaderContainer.VolumeMounts).To(HaveLen(2))
		Expect(daemonSetConfigReloaderContainer.VolumeMounts).To(
			ContainElement(MatchVolumeMount("opentelemetry-collector-configmap", "/etc/otelcol/conf")))
		Expect(daemonSetConfigReloaderContainer.VolumeMounts).To(
			ContainElement(MatchVolumeMount("opentelemetry-collector-pidfile", "/etc/otelcol/run")))

		Expect(daemonSetFileLogOffsetSyncContainer).NotTo(BeNil())
		Expect(daemonSetFileLogOffsetSyncContainer.Resources.Limits.Memory().String()).To(Equal("32Mi"))
		Expect(daemonSetFileLogOffsetSyncContainer.Resources.Requests.Memory().String()).To(Equal("32Mi"))

		Expect(daemonSetPodSpec.Tolerations).To(HaveLen(0))
		Expect(daemonSetPodSpec.Affinity).ToNot(BeNil())
		Expect(daemonSetPodSpec.Affinity.NodeAffinity).To(Equal(util.ExtraConfigDefaults.DaemonSetNodeAffinity))

		deployment := getDeployment(desiredState)
		Expect(deployment).NotTo(BeNil())
		Expect(deployment.Labels["dash0.com/enable"]).To(Equal("false"))
		deploymentPodSpec := deployment.Spec.Template.Spec

		Expect(deploymentPodSpec.Containers).To(HaveLen(2))
		deploymentCollectorContainer := deploymentPodSpec.Containers[0]
		deploymentConfigReloaderContainer := deploymentPodSpec.Containers[1]

		Expect(deploymentPodSpec.Volumes).To(HaveLen(2))
		configMapVolume = FindVolumeByName(deploymentPodSpec.Volumes, "opentelemetry-collector-configmap")
		Expect(configMapVolume).NotTo(BeNil())
		Expect(configMapVolume.VolumeSource.ConfigMap.LocalObjectReference.Name).
			To(Equal(ExpectedDeploymentCollectorConfigMapName))
		Expect(FindVolumeMountByName(deploymentCollectorContainer.VolumeMounts, "opentelemetry-collector-configmap")).NotTo(BeNil())
		Expect(FindVolumeMountByName(deploymentCollectorContainer.VolumeMounts, "opentelemetry-collector-configmap")).NotTo(BeNil())

		Expect(deploymentCollectorContainer).NotTo(BeNil())
		Expect(deploymentCollectorContainer.Image).To(Equal(CollectorImageTest))
		Expect(deploymentCollectorContainer.ImagePullPolicy).To(Equal(corev1.PullAlways))
		Expect(deploymentCollectorContainer.Resources.Limits.Memory().String()).To(Equal("500Mi"))
		Expect(deploymentCollectorContainer.Resources.Requests.Memory().String()).To(Equal("500Mi"))
		deploymentCollectorContainerArgs := deploymentCollectorContainer.Args
		Expect(deploymentCollectorContainerArgs).To(HaveLen(2))
		Expect(deploymentCollectorContainerArgs[0]).To(Equal("--config=file:/etc/otelcol/conf/config.yaml"))
		Expect(deploymentCollectorContainerArgs[1]).To(Equal("--feature-gates=-processor.k8sattributes.DontEmitV0K8sConventions"))
		Expect(deploymentCollectorContainer.VolumeMounts).To(HaveLen(2))
		Expect(deploymentCollectorContainer.VolumeMounts).To(
			ContainElement(MatchVolumeMount("opentelemetry-collector-configmap", "/etc/otelcol/conf")))
		Expect(deploymentCollectorContainer.VolumeMounts).To(
			ContainElement(MatchVolumeMount("opentelemetry-collector-pidfile", "/etc/otelcol/run")))

		Expect(deploymentConfigReloaderContainer).NotTo(BeNil())
		Expect(deploymentConfigReloaderContainer.Image).To(Equal(ConfigurationReloaderImageTest))
		Expect(deploymentConfigReloaderContainer.ImagePullPolicy).To(Equal(corev1.PullAlways))
		Expect(deploymentConfigReloaderContainer.Resources.Limits.Memory().String()).To(Equal("26Mi"))
		Expect(deploymentConfigReloaderContainer.Resources.Requests.Memory().String()).To(Equal("12Mi"))
		deploymentConfigReloaderContainerArgs := deploymentConfigReloaderContainer.Args
		Expect(deploymentConfigReloaderContainerArgs).To(HaveLen(3))
		Expect(deploymentConfigReloaderContainerArgs[0]).To(Equal("--pidfile=/etc/otelcol/run/pid.file"))
		Expect(configReloaderContainerArgs[1]).To(Equal("--frequency=5s"))
		Expect(deploymentConfigReloaderContainerArgs[2]).To(Equal("/etc/otelcol/conf/config.yaml"))
		Expect(deploymentConfigReloaderContainer.VolumeMounts).To(HaveLen(2))
		Expect(deploymentConfigReloaderContainer.VolumeMounts).To(
			ContainElement(MatchVolumeMount("opentelemetry-collector-configmap", "/etc/otelcol/conf")))
		Expect(deploymentConfigReloaderContainer.VolumeMounts).To(
			ContainElement(MatchVolumeMount("opentelemetry-collector-pidfile", "/etc/otelcol/run")))

		Expect(findObjectByName(desiredState, ExpectedDeploymentServiceAccountName)).ToNot(BeNil())
		Expect(findObjectByName(desiredState, ExpectedDeploymentClusterRoleName)).ToNot(BeNil())
		Expect(findObjectByName(desiredState, ExpectedDeploymentClusterRoleBindingName)).ToNot(BeNil())
		Expect(findObjectByName(desiredState, ExpectedDeploymentCollectorConfigMapName)).ToNot(BeNil())
	})

	It("should grant the deployment collector read access to the collected kinds only with object collection", func() {
		hasRuleFor := func(clusterRole *rbacv1.ClusterRole, group string, resource string) bool {
			for _, rule := range clusterRole.Rules {
				if slices.Contains(rule.APIGroups, group) && slices.Contains(rule.Resources, resource) {
					Expect(rule.Verbs).To(ConsistOf("get", "list", "watch"))
					return true
				}
			}
			return false
		}
		customResources := []CollectedCustomResource{
			{Group: "cert-manager.io", Resource: "certificates", Namespaced: true},
			{Group: "cert-manager.io", Resource: "clusterissuers"},
		}

		withoutObjectCollection := assembleClusterRoleForDeployment(&oTelColConfig{
			NamePrefix: namePrefix,
			KubernetesObjectCollectionCustomResources: customResources,
		})
		Expect(hasRuleFor(withoutObjectCollection, "", "configmaps")).To(BeFalse())
		Expect(hasRuleFor(withoutObjectCollection, "networking.k8s.io", "ingresses")).To(BeFalse())
		Expect(hasRuleFor(withoutObjectCollection, "cert-manager.io", "certificates")).To(BeFalse())

		withObjectCollection := assembleClusterRoleForDeployment(&oTelColConfig{
			NamePrefix:                                namePrefix,
			KubernetesObjectCollectionEnabled:         true,
			KubernetesObjectCollectionCustomResources: customResources,
		})
		for _, resource := range []string{"configmaps", "persistentvolumeclaims", "serviceaccounts"} {
			Expect(hasRuleFor(withObjectCollection, "", resource)).To(BeTrue(), resource)
		}
		Expect(hasRuleFor(withObjectCollection, "networking.k8s.io", "ingresses")).To(BeTrue())
		Expect(hasRuleFor(withObjectCollection, "networking.k8s.io", "networkpolicies")).To(BeTrue())
		Expect(hasRuleFor(withObjectCollection, "cert-manager.io", "certificates")).To(BeTrue())
		Expect(hasRuleFor(withObjectCollection, "cert-manager.io", "clusterissuers")).To(BeFalse())
		Expect(hasRuleFor(withObjectCollection, "", "secrets")).To(BeFalse())

		withClusterScopedObjects := assembleClusterRoleForDeployment(&oTelColConfig{
			NamePrefix:                                namePrefix,
			KubernetesObjectCollectionEnabled:         true,
			CollectClusterScopedObjects:               true,
			KubernetesObjectCollectionCustomResources: customResources,
		})
		Expect(hasRuleFor(withClusterScopedObjects, "cert-manager.io", "clusterissuers")).To(BeTrue())
	})

	It("should grant the daemonset collector access to the kubelet's /pods endpoint only via the given subresource",
		func() {
			kubeletPodsEndpointRules := func(clusterRole *rbacv1.ClusterRole) []rbacv1.PolicyRule {
				var rules []rbacv1.PolicyRule
				for _, rule := range clusterRole.Rules {
					if slices.Contains(rule.Resources, nodesPodsSubresource) ||
						slices.Contains(rule.Resources, nodesProxySubresource) {
						rules = append(rules, rule)
					}
				}
				return rules
			}

			withoutAccess := assembleClusterRoleForDaemonSet(&oTelColConfig{NamePrefix: namePrefix})
			Expect(kubeletPodsEndpointRules(withoutAccess)).To(BeEmpty())
			for _, subresource := range []string{nodesPodsSubresource, nodesProxySubresource} {
				withAccess := assembleClusterRoleForDaemonSet(&oTelColConfig{
					NamePrefix:                     namePrefix,
					KubeletPodsEndpointSubresource: subresource,
				})
				Expect(kubeletPodsEndpointRules(withAccess)).To(ConsistOf(rbacv1.PolicyRule{
					APIGroups: []string{""},
					Resources: []string{subresource},
					Verbs:     []string{"get"},
				}))
				Expect(withAccess.Rules).To(HaveLen(len(withoutAccess.Rules) + 1))
			}
		})

	DescribeTable("should decide which node subresource the daemonset collector needs for the kubelet's /pods endpoint",
		func(
			isGkeAutopilot bool,
			kubeletStatsReceiverConfig util.KubeletStatsReceiverConfig,
			minimumKubeletVersionInfo cluster.KubernetesVersionInfo,
			expectedSubresource string,
		) {
			subresource, reason := kubeletPodsEndpointSubresource(
				isGkeAutopilot,
				kubeletStatsReceiverConfig,
				minimumKubeletVersionInfo,
			)
			Expect(subresource).To(Equal(expectedSubresource))
			Expect(reason).ToNot(BeEmpty())
		},
		Entry("none if the kubeletstats receiver is disabled",
			false,
			util.KubeletStatsReceiverConfig{Enabled: false, AuthType: kubeletStatsAuthTypeServiceAccount},
			kubeletVersion(35),
			"",
		),
		Entry("none on GKE Autopilot",
			true,
			util.KubeletStatsReceiverConfig{Enabled: true, AuthType: kubeletStatsAuthTypeServiceAccount},
			kubeletVersion(35),
			"",
		),
		Entry("none for the read-only endpoint",
			false,
			util.KubeletStatsReceiverConfig{Enabled: true, AuthType: kubeletStatsAuthTypeNone},
			kubeletVersion(35),
			"",
		),
		Entry("none for client certificate authentication",
			false,
			util.KubeletStatsReceiverConfig{Enabled: true, AuthType: kubeletStatsAuthTypeTls},
			kubeletVersion(35),
			"",
		),
		Entry("nodes/proxy while the minimum kubelet version is unknown",
			false,
			util.KubeletStatsReceiverConfig{Enabled: true, AuthType: kubeletStatsAuthTypeServiceAccount},
			cluster.KubernetesVersionInfo{},
			nodesProxySubresource,
		),
		Entry("nodes/proxy if a kubelet is older than 1.36",
			false,
			util.KubeletStatsReceiverConfig{Enabled: true, AuthType: kubeletStatsAuthTypeServiceAccount},
			kubeletVersion(35),
			nodesProxySubresource,
		),
		Entry("nodes/pods if all kubelets are on 1.36 or newer",
			false,
			util.KubeletStatsReceiverConfig{Enabled: true, AuthType: kubeletStatsAuthTypeServiceAccount},
			kubeletVersion(36),
			nodesPodsSubresource,
		),
		Entry("nodes/proxy for auth_type kubeConfig, which goes through the API server's node proxy",
			false,
			util.KubeletStatsReceiverConfig{Enabled: true, AuthType: "kubeConfig"},
			kubeletVersion(36),
			nodesProxySubresource,
		),
		Entry("nodes/proxy for an endpoint with a path, like the API server's node proxy",
			false,
			util.KubeletStatsReceiverConfig{
				Enabled:  true,
				Endpoint: "https://kubernetes.default.svc/api/v1/nodes/${env:K8S_NODE_NAME}/proxy",
				AuthType: kubeletStatsAuthTypeServiceAccount,
			},
			kubeletVersion(36),
			nodesProxySubresource,
		),
	)

	DescribeTable("should detect kubeletstats receiver endpoints with a path",
		func(endpoint string, expected bool) {
			Expect(endpointHasPath(endpoint)).To(Equal(expected))
		},
		Entry("node IP", kubeletStatsNodeIpEndpoint, false),
		Entry("node IP (IPv6)", kubeletStatsNodeIpEndpointIpv6, false),
		Entry("node name", kubeletStatsNodeNameEndpoint, false),
		Entry("read-only endpoint", kubeletStatsReadOnlyEndpoint, false),
		Entry("without scheme", "${env:K8S_NODE_NAME}:10250", false),
		Entry("trailing slash", "https://${env:K8S_NODE_IP}:10250/", false),
		Entry("API server node proxy", "https://kubernetes.default.svc/api/v1/nodes/${env:K8S_NODE_NAME}/proxy", true),
		Entry("without scheme, with :// in the query", "kubernetes.default.svc/api/v1/nodes/n/proxy?x=https://y", true),
	)

	It("should use the SignalControl collector image only for the SignalControl collector", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			Images:            TestImages,
			SignalControl: SignalControlConfig{
				Enabled:     true,
				Endpoint:    "decision-maker.example.com:443",
				ApiEndpoint: "https://control-plane-api.dash0.com",
				Dataset:     "default",
			},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		signalControlCollectorContainer := getSignalControlCollector(desiredState).Spec.Template.Spec.Containers[0]
		Expect(signalControlCollectorContainer.Image).To(Equal(SignalControlCollectorImageTest))
		Expect(signalControlCollectorContainer.ImagePullPolicy).To(Equal(corev1.PullAlways))

		// The two producer collectors no longer run any SignalControl component, so they keep the regular image.
		daemonSetCollectorContainer := getDaemonSet(desiredState).Spec.Template.Spec.Containers[0]
		Expect(daemonSetCollectorContainer.Image).To(Equal(CollectorImageTest))

		deploymentCollectorContainer := getDeployment(desiredState).Spec.Template.Spec.Containers[0]
		Expect(deploymentCollectorContainer.Image).To(Equal(CollectorImageTest))
	})

	It("should spread the SignalControl collector over the availability zones without ever blocking scheduling, "+
		"and guard it with a pod disruption budget", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			Images:            TestImages,
			SignalControl: SignalControlConfig{
				Enabled:     true,
				Endpoint:    "decision-maker.example.com:443",
				ApiEndpoint: "https://control-plane-api.dash0.com",
				Dataset:     "default",
			},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		constraints := getSignalControlCollector(desiredState).Spec.Template.Spec.TopologySpreadConstraints
		Expect(constraints).To(HaveLen(2))

		// Replicas are distributed as evenly as the number of zones allows. Both constraints must stay advisory and
		// carry no minDomains: with DoNotSchedule the scheduler rejects every node that does not carry the topology
		// key, so no replica could be scheduled at all on a cluster whose nodes are not labelled with a zone.
		Expect(constraints[0].TopologyKey).To(Equal("topology.kubernetes.io/zone"))
		Expect(constraints[0].MaxSkew).To(Equal(int32(1)))
		Expect(constraints[0].WhenUnsatisfiable).To(Equal(corev1.ScheduleAnyway))
		Expect(constraints[0].MinDomains).To(BeNil())
		Expect(constraints[0].MatchLabelKeys).To(ConsistOf("pod-template-hash"))
		Expect(constraints[0].LabelSelector.MatchLabels).
			To(HaveKeyWithValue("app.kubernetes.io/component", "signal-control-collector"))

		Expect(constraints[1].TopologyKey).To(Equal("kubernetes.io/hostname"))
		Expect(constraints[1].MaxSkew).To(Equal(int32(1)))
		Expect(constraints[1].WhenUnsatisfiable).To(Equal(corev1.ScheduleAnyway))
		Expect(constraints[1].MinDomains).To(BeNil())
		Expect(constraints[1].MatchLabelKeys).To(ConsistOf("pod-template-hash"))

		// Never drop below the configured replica count while rolling, and add at most one pod at a time.
		strategy := getSignalControlCollector(desiredState).Spec.Strategy
		Expect(strategy.Type).To(Equal(appsv1.RollingUpdateDeploymentStrategyType))
		Expect(strategy.RollingUpdate.MaxUnavailable.IntValue()).To(Equal(0))
		Expect(strategy.RollingUpdate.MaxSurge.IntValue()).To(Equal(1))

		pdb := findObjectByName(desiredState, ExpectedSignalControlCollectorPdbName)
		Expect(pdb).ToNot(BeNil())
		pdbSpec := pdb.(*policyv1.PodDisruptionBudget).Spec
		Expect(pdbSpec.MinAvailable).To(BeNil())
		Expect(pdbSpec.MaxUnavailable.IntValue()).To(Equal(1))
		Expect(pdbSpec.Selector.MatchLabels).
			To(HaveKeyWithValue("app.kubernetes.io/component", "signal-control-collector"))
	})

	Describe("the replicas of the cluster metrics collector", func() {
		assemble := func(replicas int32) []clientObject {
			desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         defaultDash0ExportersWithToken(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				DeploymentCollectorReplicas:                      replicas,
				Images:                                           TestImages,
			}, nil, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())
			return desiredState
		}

		indexOf := func(desiredState []clientObject, name string) int {
			return slices.IndexFunc(desiredState, func(o clientObject) bool { return o.object.GetName() == name })
		}

		DescribeTable("should run a single replica without leader election",
			func(replicas int32) {
				desiredState := assemble(replicas)
				Expect(desiredState).To(HaveLen(numberOfResourcesWithKubernetesInfrastructureMetricsCollectionEnabled))
				deployment := getDeployment(desiredState)
				Expect(*deployment.Spec.Replicas).To(Equal(int32(1)))
				Expect(deployment.Spec.Template.Spec.TopologySpreadConstraints).To(BeEmpty())
				Expect(findObjectByName(desiredState, ExpectedDeploymentRoleName)).To(BeNil())
				Expect(findObjectByName(desiredState, ExpectedDeploymentRoleBindingName)).To(BeNil())
				Expect(findObjectByName(desiredState, ExpectedDeploymentPdbName)).To(BeNil())
				Expect(getDeploymentCollectorConfigMapContent(desiredState)).ToNot(ContainSubstring("k8s_leader_elector"))
			},
			Entry("when the number of replicas is not set", int32(0)),
			Entry("with one replica", int32(1)),
		)

		It("should elect a leader, spread the replicas, and guard them with a pod disruption budget", func() {
			desiredState := assemble(3)
			Expect(desiredState).To(HaveLen(numberOfResourcesWithKubernetesInfrastructureMetricsCollectionEnabled + 3))

			deployment := getDeployment(desiredState)
			Expect(*deployment.Spec.Replicas).To(Equal(int32(3)))
			constraints := deployment.Spec.Template.Spec.TopologySpreadConstraints
			Expect(constraints).To(HaveLen(2))
			Expect(constraints[0].TopologyKey).To(Equal("topology.kubernetes.io/zone"))
			Expect(constraints[0].WhenUnsatisfiable).To(Equal(corev1.ScheduleAnyway))
			Expect(constraints[0].LabelSelector.MatchLabels).
				To(HaveKeyWithValue("app.kubernetes.io/component", "cluster-metrics-collector"))
			Expect(constraints[1].TopologyKey).To(Equal("kubernetes.io/hostname"))
			Expect(constraints[1].WhenUnsatisfiable).To(Equal(corev1.ScheduleAnyway))

			role := findObjectByName(desiredState, ExpectedDeploymentRoleName).(*rbacv1.Role)
			Expect(role.Namespace).To(Equal(OperatorNamespace))
			Expect(role.Rules).To(ConsistOf(
				rbacv1.PolicyRule{
					APIGroups: []string{"coordination.k8s.io"},
					Resources: []string{"leases"},
					Verbs:     []string{"create"},
				},
				rbacv1.PolicyRule{
					APIGroups:     []string{"coordination.k8s.io"},
					Resources:     []string{"leases"},
					ResourceNames: []string{ExpectedDeploymentCollectorLeaseName},
					Verbs:         []string{"get", "update", "patch"},
				},
			))
			roleBinding := findObjectByName(desiredState, ExpectedDeploymentRoleBindingName).(*rbacv1.RoleBinding)
			Expect(roleBinding.Namespace).To(Equal(OperatorNamespace))
			Expect(roleBinding.RoleRef.Name).To(Equal(ExpectedDeploymentRoleName))
			Expect(roleBinding.Subjects).To(ConsistOf(rbacv1.Subject{
				Kind:      "ServiceAccount",
				Name:      ExpectedDeploymentServiceAccountName,
				Namespace: OperatorNamespace,
			}))
			// The replicas need access to the lease as soon as they start.
			Expect(indexOf(desiredState, ExpectedDeploymentRoleBindingName)).
				To(BeNumerically("<", indexOf(desiredState, ExpectedDeploymentName)))

			pdbSpec := findObjectByName(desiredState, ExpectedDeploymentPdbName).(*policyv1.PodDisruptionBudget).Spec
			Expect(pdbSpec.MinAvailable).To(BeNil())
			Expect(pdbSpec.MaxUnavailable.IntValue()).To(Equal(1))
			Expect(pdbSpec.Selector.MatchLabels).
				To(HaveKeyWithValue("app.kubernetes.io/component", "cluster-metrics-collector"))

			collectorConfig := parseConfigMapContent(getDeploymentCollectorConfigMap(desiredState))
			Expect(ReadFromMap(collectorConfig, []string{"extensions", "k8s_leader_elector"})).To(Equal(map[string]any{
				"auth_type":       "serviceAccount",
				"lease_name":      ExpectedDeploymentCollectorLeaseName,
				"lease_namespace": OperatorNamespace,
			}))
			Expect(ReadFromMap(collectorConfig, []string{"service", "extensions"})).To(ContainElement("k8s_leader_elector"))
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "k8s_cluster", "k8s_leader_elector"})).
				To(Equal("k8s_leader_elector"))
		})

		It("should include the leader election resources in the desired state for deletion", func() {
			desiredState, err := assembleDesiredStateForDelete(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         defaultDash0ExportersWithToken(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				Images: TestImages,
			}, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())
			Expect(findObjectByName(desiredState, ExpectedDeploymentRoleName)).ToNot(BeNil())
			Expect(findObjectByName(desiredState, ExpectedDeploymentRoleBindingName)).ToNot(BeNil())
			Expect(findObjectByName(desiredState, ExpectedDeploymentPdbName)).ToNot(BeNil())
		})
	})

	DescribeTable("should set spec.trafficDistribution on the SignalControl collector service depending on the "+
		"Kubernetes version",
		func(version cluster.KubernetesVersion, versionDetected bool, expectedValue *string) {
			config := &oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         defaultDash0ExportersWithToken(),
				Images:            TestImages,
				SignalControl: SignalControlConfig{
					Enabled:     true,
					Endpoint:    "decision-maker.example.com:443",
					ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset:     "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}
			config.ServiceTrafficDistribution = cluster.ResolveServiceTrafficDistribution(
				cluster.KubernetesVersionInfo{Version: version, Detected: versionDetected},
				logd.Discard(),
			)

			service := assembleSignalControlCollectorService(config)
			if expectedValue == nil {
				Expect(service.Spec.TrafficDistribution).To(BeNil())
			} else {
				Expect(service.Spec.TrafficDistribution).ToNot(BeNil())
				Expect(*service.Spec.TrafficDistribution).To(Equal(*expectedValue))
			}

			// The daemonset service routes node-locally and must never carry the field: kube-proxy gives
			// internalTrafficPolicy Local precedence, so the zone hints would have no effect there anyway.
			daemonSetService := assembleService(config)
			Expect(daemonSetService.Spec.TrafficDistribution).To(BeNil())
			Expect(*daemonSetService.Spec.InternalTrafficPolicy).To(Equal(corev1.ServiceInternalTrafficPolicyLocal))
		},
		Entry("omitted on 1.29", cluster.KubernetesVersion{Major: 1, Minor: 29}, true, nil),
		Entry("omitted on 1.30", cluster.KubernetesVersion{Major: 1, Minor: 30}, true, nil),
		Entry("set on 1.31", cluster.KubernetesVersion{Major: 1, Minor: 31}, true, ptr.To("PreferClose")),
		Entry("set on 1.34", cluster.KubernetesVersion{Major: 1, Minor: 34}, true, ptr.To("PreferClose")),
		Entry("omitted when the version is unknown", cluster.KubernetesVersion{}, false, nil),
	)

	DescribeTable("should expose the out-of-band ORCA port of the SignalControl collector only when it is served",
		func(loadReporting bool, outOfBand bool, expectPort bool) {
			config := &oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         defaultDash0ExportersWithToken(),
				Images:            TestImages,
				SignalControl: SignalControlConfig{
					Enabled:                           true,
					LoadReportingEnabled:              loadReporting,
					LoadReportingTargetItemsPerSecond: 20000,
					LoadReportingOutOfBandEnabled:     outOfBand,
					Endpoint:                          "decision-maker.example.com:443",
					ApiEndpoint:                       "https://control-plane-api.dash0.com",
					Dataset:                           "default",
				},
			}

			container, err := assembleSignalControlCollectorContainer(config, corev1.EnvVar{},
				util.ExtraConfigDefaults.SignalControlCollectorContainerResources,
				util.ExtraConfigDefaults.SignalControlCollectorProbes)
			Expect(err).ToNot(HaveOccurred())
			service := assembleSignalControlCollectorService(config)

			if expectPort {
				Expect(container.Ports).To(ContainElement(corev1.ContainerPort{
					Name: "orca", Protocol: corev1.ProtocolTCP, ContainerPort: 4320,
				}))
				Expect(service.Spec.Ports).To(ContainElement(corev1.ServicePort{
					Name: "orca", Port: 4320, TargetPort: intstr.FromInt32(4320), Protocol: corev1.ProtocolTCP,
					AppProtocol: ptr.To("grpc"),
				}))
			} else {
				Expect(container.Ports).To(HaveLen(2))
				Expect(service.Spec.Ports).To(HaveLen(2))
			}
		},
		Entry("load reporting disabled", false, false, false),
		Entry("in-band load reporting only", true, false, false),
		Entry("out-of-band stream without load reporting", false, true, false),
		Entry("out-of-band stream", true, true, true),
	)

	It("should not deploy a SignalControl collector when SignalControl is enabled but no SignalControl collector image is provided", func() {
		images := TestImages
		images.SignalControlCollectorImage = ""
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			Images:            images,
			SignalControl: SignalControlConfig{
				Enabled:     true,
				Endpoint:    "decision-maker.example.com:443",
				ApiEndpoint: "https://control-plane-api.dash0.com",
				Dataset:     "default",
			},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		Expect(getSignalControlCollector(desiredState)).To(BeNil())

		daemonSetCollectorContainer := getDaemonSet(desiredState).Spec.Template.Spec.Containers[0]
		Expect(daemonSetCollectorContainer.Image).To(Equal(CollectorImageTest))
		Expect(daemonSetCollectorContainer.Env).ToNot(ContainElement(HaveField("Name", "DASH0_SIGNAL_CONTROL_AUTH_TOKEN")))
	})

	It("should add the profilesSupport feature gate to the daemonset collector args when profiling is enabled", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			ProfilingEnabled:                                 true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())

		daemonSet := findObjectByName(desiredState, ExpectedDaemonSetName)
		Expect(daemonSet).ToNot(BeNil())
		daemonSetPodSpec := daemonSet.(*appsv1.DaemonSet).Spec.Template.Spec
		daemonSetCollectorContainer := daemonSetPodSpec.Containers[0]
		Expect(daemonSetCollectorContainer.Name).To(Equal("opentelemetry-collector"))
		Expect(daemonSetCollectorContainer.Args).To(HaveLen(2))
		Expect(daemonSetCollectorContainer.Args[0]).To(Equal("--config=file:/etc/otelcol/conf/config.yaml"))
		Expect(daemonSetCollectorContainer.Args[1]).To(Equal(
			"--feature-gates=service.profilesSupport,-processor.k8sattributes.DontEmitV0K8sConventions"))
	})

	It("should only add the -processor.k8sattributes.DontEmitV0K8sConventions feature gate to the daemonset and "+
		"deployment collector args by default", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			Images: TestImages,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		expectedArgs := []string{
			"--config=file:/etc/otelcol/conf/config.yaml",
			"--feature-gates=-processor.k8sattributes.DontEmitV0K8sConventions",
		}
		Expect(getDaemonSet(desiredState).Spec.Template.Spec.Containers[0].Args).To(Equal(expectedArgs))
		Expect(getDeployment(desiredState).Spec.Template.Spec.Containers[0].Args).To(Equal(expectedArgs))
	})

	It("should add the k8s_attributes ShareProcessorBetweenPipelines feature gate to the daemonset and deployment "+
		"collector args when enabled", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			K8sAttributesShareProcessor:                      true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		expectedArgs := []string{
			"--config=file:/etc/otelcol/conf/config.yaml",
			"--feature-gates=processor.k8sattributes.ShareProcessorBetweenPipelines," +
				"-processor.k8sattributes.DontEmitV0K8sConventions",
		}
		Expect(getDaemonSet(desiredState).Spec.Template.Spec.Containers[0].Args).To(Equal(expectedArgs))
		Expect(getDeployment(desiredState).Spec.Template.Spec.Containers[0].Args).To(Equal(expectedArgs))
	})

	It("should combine the profilesSupport and the k8s_attributes ShareProcessorBetweenPipelines feature gates in "+
		"the daemonset collector args", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			ProfilingEnabled:                                 true,
			K8sAttributesShareProcessor:                      true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		Expect(getDaemonSet(desiredState).Spec.Template.Spec.Containers[0].Args).To(Equal([]string{
			"--config=file:/etc/otelcol/conf/config.yaml",
			"--feature-gates=service.profilesSupport,processor.k8sattributes.ShareProcessorBetweenPipelines," +
				"-processor.k8sattributes.DontEmitV0K8sConventions",
		}))
	})

	It("should not add the -processor.resourcedetection.propagateerrors feature gate to the collector args when SignalControl is disabled", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			Images:            TestImages,
			SignalControl:     SignalControlConfig{Enabled: false},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())

		expectedArgs := []string{
			"--config=file:/etc/otelcol/conf/config.yaml",
			"--feature-gates=-processor.k8sattributes.DontEmitV0K8sConventions",
		}
		Expect(getDaemonSet(desiredState).Spec.Template.Spec.Containers[0].Args).To(Equal(expectedArgs))
		Expect(getDeployment(desiredState).Spec.Template.Spec.Containers[0].Args).To(Equal(expectedArgs))
	})

	It("should not add the -processor.resourcedetection.propagateerrors feature gate to any collector, since none of "+
		"them runs the resource_detection processor on the SignalControl image", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			Images:            TestImages,
			SignalControl: SignalControlConfig{
				Enabled:     true,
				Endpoint:    "decision-maker.example.com:443",
				ApiEndpoint: "https://control-plane-api.dash0.com",
				Dataset:     "default",
			},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())

		signalControlCollectorContainer := getSignalControlCollector(desiredState).Spec.Template.Spec.Containers[0]
		Expect(signalControlCollectorContainer.Args).To(ConsistOf("--config=file:/etc/otelcol/conf/config.yaml"))

		daemonSetCollectorContainer := getDaemonSet(desiredState).Spec.Template.Spec.Containers[0]
		Expect(daemonSetCollectorContainer.Args).To(ConsistOf(
			"--config=file:/etc/otelcol/conf/config.yaml",
			"--feature-gates=-processor.k8sattributes.DontEmitV0K8sConventions",
		))

		deploymentCollectorContainer := getDeployment(desiredState).Spec.Template.Spec.Containers[0]
		Expect(deploymentCollectorContainer.Args).To(ConsistOf(
			"--config=file:/etc/otelcol/conf/config.yaml",
			"--feature-gates=-processor.k8sattributes.DontEmitV0K8sConventions",
		))
	})

	It("should omit all resources related to the collector deployment if collecting cluster metrics is disabled", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: false,
			Images: TestImages,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		Expect(desiredState).To(HaveLen(numberOfResourcesWithoutKubernetesInfrastructureMetricsCollectionEnabled))

		collectorConfigConfigMapContent := getDaemonSetCollectorConfigMapContent(desiredState)
		Expect(collectorConfigConfigMapContent).To(
			ContainSubstring(fmt.Sprintf("endpoint: %s", EndpointDash0TestQuoted)))
		Expect(collectorConfigConfigMapContent).NotTo(ContainSubstring("file/traces"))
		Expect(collectorConfigConfigMapContent).NotTo(ContainSubstring("file/metrics"))
		Expect(collectorConfigConfigMapContent).NotTo(ContainSubstring("file/logs"))

		fileOffsetConfigMapContent := getFileOffsetConfigMapContent(desiredState)
		Expect(fileOffsetConfigMapContent).NotTo(BeNil())

		Expect(findObjectByName(desiredState, ExpectedDeploymentServiceAccountName)).To(BeNil())
		Expect(findObjectByName(desiredState, ExpectedDeploymentClusterRoleName)).To(BeNil())
		Expect(findObjectByName(desiredState, ExpectedDeploymentClusterRoleBindingName)).To(BeNil())
		Expect(findObjectByName(desiredState, ExpectedDeploymentCollectorConfigMapName)).To(BeNil())
		Expect(getDeployment(desiredState)).To(BeNil())

		daemonSet := getDaemonSet(desiredState)
		Expect(daemonSet).NotTo(BeNil())
		podSpec := daemonSet.Spec.Template.Spec
		Expect(podSpec.Volumes).To(HaveLen(5))
		Expect(FindVolumeMountByName(
			FindContainerByName(podSpec.Containers, "opentelemetry-collector").VolumeMounts, "hostfs")).To(BeNil())
		collectorContainer := podSpec.Containers[0]
		Expect(collectorContainer).NotTo(BeNil())
		Expect(collectorContainer.VolumeMounts).To(HaveLen(5))
		Expect(collectorContainer.VolumeMounts).ToNot(ContainElement(MatchVolumeMount("hostfs", "/hostfs")))
	})

	It("should use the authorization token directly if provided", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		configMapContent := getDaemonSetCollectorConfigMapContent(desiredState)
		Expect(configMapContent).To(ContainSubstring(fmt.Sprintf("\"Authorization\": \"Bearer ${env:%s}\"", authEnvVarNameDefault)))

		daemonSet := getDaemonSet(desiredState)

		authTokenEnvVar := FindEnvVarByName(daemonSet.Spec.Template.Spec.Containers[0].Env, authEnvVarNameDefault)
		Expect(authTokenEnvVar).NotTo(BeNil())
		Expect(authTokenEnvVar.Value).To(Equal(AuthorizationTokenTest))
	})

	It("should use the secret reference if provided (and no authorization token has been provided)", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithSecretRef(),
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		configMapContent := getDaemonSetCollectorConfigMapContent(desiredState)
		Expect(configMapContent).To(ContainSubstring(fmt.Sprintf("\"Authorization\": \"Bearer ${env:%s}\"", authEnvVarNameDefault)))

		daemonSet := getDaemonSet(desiredState)
		podSpec := daemonSet.Spec.Template.Spec
		container := podSpec.Containers[0]
		authTokenEnvVar := FindEnvVarByName(container.Env, authEnvVarNameDefault)
		Expect(authTokenEnvVar).NotTo(BeNil())
		Expect(authTokenEnvVar.ValueFrom.SecretKeyRef.Name).To(Equal(SecretRefTest.Name))
		Expect(authTokenEnvVar.ValueFrom.SecretKeyRef.Key).To(Equal(SecretRefTest.Key))
	})

	It("should add a secret-backed env var for a gRPC/HTTP header sourced from a secret", func() {
		headerEnvVarName := "DASH0_HEADER_HTTP_DEFAULT_0_0"
		exporters := otlpExporters{
			Default: []otlpExporter{{
				Name:     "otlp_http/default_0/proto",
				Endpoint: EndpointHttpTest,
				Encoding: "proto",
				Headers: []dash0common.Header{
					{Name: "X-Api-Key", Value: fmt.Sprintf("${env:%s}", headerEnvVarName)},
				},
				HeaderEnvVars: []headerSecretEnvVar{
					{
						EnvVarName:   headerEnvVarName,
						SecretKeyRef: &dash0common.SecretKeySelector{Name: "my-secret", Key: "api-key"},
					},
				},
			}},
		}

		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         exporters,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		configMapContent := getDaemonSetCollectorConfigMapContent(desiredState)
		Expect(configMapContent).To(ContainSubstring(fmt.Sprintf("\"X-Api-Key\": \"${env:%s}\"", headerEnvVarName)))

		daemonSet := getDaemonSet(desiredState)
		container := daemonSet.Spec.Template.Spec.Containers[0]
		headerEnvVar := FindEnvVarByName(container.Env, headerEnvVarName)
		Expect(headerEnvVar).NotTo(BeNil())
		Expect(headerEnvVar.ValueFrom.SecretKeyRef.Name).To(Equal("my-secret"))
		Expect(headerEnvVar.ValueFrom.SecretKeyRef.Key).To(Equal("api-key"))
	})

	It("should not add the auth token env var if no Dash0 exporter is used", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultHttpExporters(),
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		configMapContent := getDaemonSetCollectorConfigMapContent(desiredState)
		Expect(configMapContent).NotTo(ContainSubstring("\"Authorization\": \"Bearer ${env:"))

		daemonSet := getDaemonSet(desiredState)
		podSpec := daemonSet.Spec.Template.Spec
		container := podSpec.Containers[0]
		authTokenEnvVar := FindEnvVarByName(container.Env, authEnvVarNameDefault)
		Expect(authTokenEnvVar).To(BeNil())
	})

	It("should add multiple auth env vars for namespaced exporters with tokens", func() {
		namespace1 := "test-namespace-1"
		namespace2 := "test-namespace-2"
		token1 := "test-token-1"
		token2 := "test-token-2"

		exporters := otlpExporters{
			Default: []otlpExporter{{
				Name:     "otlp_grpc/dash0/default",
				Endpoint: EndpointDash0Test,
				Authorization: &dash0ExporterAuthorization{
					EnvVarName: authEnvVarNameDefault,
					Authorization: dash0common.Authorization{
						Token: &AuthorizationTokenTest,
					},
				},
				Headers: []dash0common.Header{
					{
						Name:  util.AuthorizationHeaderName,
						Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefault),
					},
				},
			}},
			Namespaced: namespacedOtlpExporters{
				namespace1: []otlpExporter{{
					Name:     fmt.Sprintf("otlp_grpc/dash0/ns/%s", namespace1),
					Endpoint: EndpointDash0Test,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNs(namespace1),
						Authorization: dash0common.Authorization{
							Token: &token1,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNs(namespace1)),
						},
					},
				}},
				namespace2: []otlpExporter{{
					Name:     fmt.Sprintf("otlp_grpc/dash0/ns/%s", namespace2),
					Endpoint: EndpointDash0Test,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNs(namespace2),
						Authorization: dash0common.Authorization{
							Token: &token2,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNs(namespace2)),
						},
					},
				}},
			},
		}

		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         exporters,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		daemonSet := getDaemonSet(desiredState)
		podSpec := daemonSet.Spec.Template.Spec
		container := podSpec.Containers[0]

		// Verify default auth env var
		defaultAuthEnvVar := FindEnvVarByName(container.Env, authEnvVarNameDefault)
		Expect(defaultAuthEnvVar).NotTo(BeNil())
		Expect(defaultAuthEnvVar.Value).To(Equal(AuthorizationTokenTest))

		// Verify namespace-1 auth env var
		ns1AuthEnvVar := FindEnvVarByName(container.Env, authEnvVarNameForNs(namespace1))
		Expect(ns1AuthEnvVar).NotTo(BeNil())
		Expect(ns1AuthEnvVar.Value).To(Equal(token1))

		// Verify namespace-2 auth env var
		ns2AuthEnvVar := FindEnvVarByName(container.Env, authEnvVarNameForNs(namespace2))
		Expect(ns2AuthEnvVar).NotTo(BeNil())
		Expect(ns2AuthEnvVar.Value).To(Equal(token2))
	})

	It("should add multiple auth env vars for namespaced exporters with secret refs", func() {
		namespace1 := "test-namespace-1"
		namespace2 := "test-namespace-2"
		secretRef1 := dash0common.SecretRef{
			Name: "secret-1",
			Key:  "key-1",
		}
		secretRef2 := dash0common.SecretRef{
			Name: "secret-2",
			Key:  "key-2",
		}

		exporters := otlpExporters{
			Default: []otlpExporter{{
				Name:     "otlp_grpc/dash0/default",
				Endpoint: EndpointDash0Test,
				Authorization: &dash0ExporterAuthorization{
					EnvVarName: authEnvVarNameDefault,
					Authorization: dash0common.Authorization{
						SecretRef: &SecretRefTest,
					},
				},
				Headers: []dash0common.Header{
					{
						Name:  util.AuthorizationHeaderName,
						Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefault),
					},
				},
			}},
			Namespaced: namespacedOtlpExporters{
				namespace1: []otlpExporter{{
					Name:     fmt.Sprintf("otlp_grpc/dash0/ns/%s", namespace1),
					Endpoint: EndpointDash0Test,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNs(namespace1),
						Authorization: dash0common.Authorization{
							SecretRef: &secretRef1,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNs(namespace1)),
						},
					},
				}},
				namespace2: []otlpExporter{{
					Name:     fmt.Sprintf("otlp_grpc/dash0/ns/%s", namespace2),
					Endpoint: EndpointDash0Test,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNs(namespace2),
						Authorization: dash0common.Authorization{
							SecretRef: &secretRef2,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNs(namespace2)),
						},
					},
				}},
			},
		}

		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         exporters,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		daemonSet := getDaemonSet(desiredState)
		podSpec := daemonSet.Spec.Template.Spec
		container := podSpec.Containers[0]

		// Verify default auth env var
		defaultAuthEnvVar := FindEnvVarByName(container.Env, authEnvVarNameDefault)
		Expect(defaultAuthEnvVar).NotTo(BeNil())
		Expect(defaultAuthEnvVar.ValueFrom.SecretKeyRef.Name).To(Equal(SecretRefTest.Name))
		Expect(defaultAuthEnvVar.ValueFrom.SecretKeyRef.Key).To(Equal(SecretRefTest.Key))

		// Verify namespace-1 auth env var
		ns1AuthEnvVar := FindEnvVarByName(container.Env, authEnvVarNameForNs(namespace1))
		Expect(ns1AuthEnvVar).NotTo(BeNil())
		Expect(ns1AuthEnvVar.ValueFrom.SecretKeyRef.Name).To(Equal(secretRef1.Name))
		Expect(ns1AuthEnvVar.ValueFrom.SecretKeyRef.Key).To(Equal(secretRef1.Key))

		// Verify namespace-2 auth env var
		ns2AuthEnvVar := FindEnvVarByName(container.Env, authEnvVarNameForNs(namespace2))
		Expect(ns2AuthEnvVar).NotTo(BeNil())
		Expect(ns2AuthEnvVar.ValueFrom.SecretKeyRef.Name).To(Equal(secretRef2.Name))
		Expect(ns2AuthEnvVar.ValueFrom.SecretKeyRef.Key).To(Equal(secretRef2.Key))
	})

	It("should add multiple auth env vars with mixed token and secret ref types", func() {
		namespace1 := "test-namespace-token"
		namespace2 := "test-namespace-secret"
		token1 := "test-token-1"
		secretRef2 := dash0common.SecretRef{
			Name: "secret-2",
			Key:  "key-2",
		}

		exporters := otlpExporters{
			Default: []otlpExporter{{
				Name:     "otlp_grpc/dash0/default",
				Endpoint: EndpointDash0Test,
				Authorization: &dash0ExporterAuthorization{
					EnvVarName: authEnvVarNameDefault,
					Authorization: dash0common.Authorization{
						Token: &AuthorizationTokenTest,
					},
				},
				Headers: []dash0common.Header{
					{
						Name:  util.AuthorizationHeaderName,
						Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefault),
					},
				},
			}},
			Namespaced: namespacedOtlpExporters{
				namespace1: []otlpExporter{{
					Name:     fmt.Sprintf("otlp_grpc/dash0/ns/%s", namespace1),
					Endpoint: EndpointDash0Test,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNs(namespace1),
						Authorization: dash0common.Authorization{
							Token: &token1,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNs(namespace1)),
						},
					},
				}},
				namespace2: []otlpExporter{{
					Name:     fmt.Sprintf("otlp_grpc/dash0/ns/%s", namespace2),
					Endpoint: EndpointDash0Test,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNs(namespace2),
						Authorization: dash0common.Authorization{
							SecretRef: &secretRef2,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNs(namespace2)),
						},
					},
				}},
			},
		}

		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         exporters,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		daemonSet := getDaemonSet(desiredState)
		podSpec := daemonSet.Spec.Template.Spec
		container := podSpec.Containers[0]

		// Verify default auth env var (token)
		defaultAuthEnvVar := FindEnvVarByName(container.Env, authEnvVarNameDefault)
		Expect(defaultAuthEnvVar).NotTo(BeNil())
		Expect(defaultAuthEnvVar.Value).To(Equal(AuthorizationTokenTest))

		// Verify namespace-1 auth env var (token)
		ns1AuthEnvVar := FindEnvVarByName(container.Env, authEnvVarNameForNs(namespace1))
		Expect(ns1AuthEnvVar).NotTo(BeNil())
		Expect(ns1AuthEnvVar.Value).To(Equal(token1))

		// Verify namespace-2 auth env var (secret ref)
		ns2AuthEnvVar := FindEnvVarByName(container.Env, authEnvVarNameForNs(namespace2))
		Expect(ns2AuthEnvVar).NotTo(BeNil())
		Expect(ns2AuthEnvVar.ValueFrom.SecretKeyRef.Name).To(Equal(secretRef2.Name))
		Expect(ns2AuthEnvVar.ValueFrom.SecretKeyRef.Key).To(Equal(secretRef2.Key))
	})

	It("should verify correct env var naming for namespaced exporters", func() {
		// Test various namespace naming patterns
		namespace1 := "simple"
		namespace2 := "with-dashes"
		namespace3 := "with-multiple-dashes-here"

		token1 := "token-1"
		token2 := "token-2"
		token3 := "token-3"

		exporters := otlpExporters{
			Namespaced: namespacedOtlpExporters{
				namespace1: []otlpExporter{{
					Name:     fmt.Sprintf("otlp_grpc/dash0/ns/%s", namespace1),
					Endpoint: EndpointDash0Test,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNs(namespace1),
						Authorization: dash0common.Authorization{
							Token: &token1,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNs(namespace1)),
						},
					},
				}},
				namespace2: []otlpExporter{{
					Name:     fmt.Sprintf("otlp_grpc/dash0/ns/%s", namespace2),
					Endpoint: EndpointDash0Test,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNs(namespace2),
						Authorization: dash0common.Authorization{
							Token: &token2,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNs(namespace2)),
						},
					},
				}},
				namespace3: []otlpExporter{{
					Name:     fmt.Sprintf("otlp_grpc/dash0/ns/%s", namespace3),
					Endpoint: EndpointDash0Test,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameForNs(namespace3),
						Authorization: dash0common.Authorization{
							Token: &token3,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNs(namespace3)),
						},
					},
				}},
			},
		}

		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         exporters,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		daemonSet := getDaemonSet(desiredState)
		podSpec := daemonSet.Spec.Template.Spec
		container := podSpec.Containers[0]

		// Verify env var names follow the expected pattern: OTELCOL_AUTH_TOKEN_NS_<NAMESPACE>
		// where <NAMESPACE> has dashes replaced with underscores and is uppercase
		ns1AuthEnvVar := FindEnvVarByName(container.Env, "OTELCOL_AUTH_TOKEN_NS_SIMPLE")
		Expect(ns1AuthEnvVar).NotTo(BeNil())

		ns2AuthEnvVar := FindEnvVarByName(container.Env, "OTELCOL_AUTH_TOKEN_NS_WITH_DASHES")
		Expect(ns2AuthEnvVar).NotTo(BeNil())

		ns3AuthEnvVar := FindEnvVarByName(container.Env, "OTELCOL_AUTH_TOKEN_NS_WITH_MULTIPLE_DASHES_HERE")
		Expect(ns3AuthEnvVar).NotTo(BeNil())
	})

	It("should correctly apply Dash0 export self-monitoring with token on the daemonset", func() {
		export := Dash0ExportWithEndpointAndToken()
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
				SelfMonitoringEnabled: true,
				Export:                *export,
			},
			Images: TestImages,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).NotTo(HaveOccurred())

		daemonSet := getDaemonSet(desiredState)

		verifySelfMonitoringSettings(
			daemonSet,
			collectorSelfMonitoringExpectations{
				exportIsDash0:  true,
				endpoint:       EndpointDash0WithProtocolTest,
				protocol:       common.ProtocolGrpc,
				authTokenValue: AuthorizationTokenTest,
				otlpHeaders: map[string]string{
					util.AuthorizationHeaderName: "Bearer $(SELF_MONITORING_AUTH_TOKEN)",
				},
			},
		)
	})

	It("should correctly apply Dash0 export self-monitoring with a secret ref on the daemonset", func() {
		export := Dash0ExportWithEndpointAndSecretRef()
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithSecretRef(),
			SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
				SelfMonitoringEnabled: true,
				Export:                *export,
			},
			Images: TestImages,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).NotTo(HaveOccurred())

		daemonSet := getDaemonSet(desiredState)

		verifySelfMonitoringSettings(
			daemonSet,
			collectorSelfMonitoringExpectations{
				exportIsDash0: true,
				endpoint:      EndpointDash0WithProtocolTest,
				protocol:      common.ProtocolGrpc,
				secretRefName: SecretRefTest.Name,
				secretRefKey:  SecretRefTest.Key,
				otlpHeaders: map[string]string{
					util.AuthorizationHeaderName: "Bearer $(SELF_MONITORING_AUTH_TOKEN)",
				},
			},
		)
	})

	It("should correctly apply Dash0 export self-monitoring with a custom dataset on the daemonset", func() {
		export := Dash0ExportWithEndpointTokenAndCustomDataset()
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithCustomDataset(),
			SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
				SelfMonitoringEnabled: true,
				Export:                *export,
			},
			Images: TestImages,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).NotTo(HaveOccurred())

		daemonSet := getDaemonSet(desiredState)

		verifySelfMonitoringSettings(
			daemonSet,
			collectorSelfMonitoringExpectations{
				exportIsDash0:  true,
				endpoint:       EndpointDash0WithProtocolTest,
				protocol:       common.ProtocolGrpc,
				authTokenValue: AuthorizationTokenTest,
				otlpHeaders: map[string]string{
					util.AuthorizationHeaderName: "Bearer $(SELF_MONITORING_AUTH_TOKEN)",
					util.Dash0DatasetHeaderName:  DatasetCustomTest,
				},
			},
		)
	})

	It("should correctly apply self-monitoring with a gRCP export on the daemonset", func() {
		export := GrpcExportTest()
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultGrpcExporters(),
			SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
				SelfMonitoringEnabled: true,
				Export:                *export,
			},
			Images: TestImages,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).NotTo(HaveOccurred())

		daemonSet := getDaemonSet(desiredState)

		verifySelfMonitoringSettings(
			daemonSet,
			collectorSelfMonitoringExpectations{
				exportIsDash0: false,
				endpoint:      EndpointGrpcWithProtocolTest,
				protocol:      common.ProtocolGrpc,
				otlpHeaders: map[string]string{
					"Key": "Value",
				},
			},
		)
	})

	It("should correctly apply self-monitoring with an HTTP/proto export on the daemonset", func() {
		export := HttpExportTest()
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultHttpExporters(),
			SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
				SelfMonitoringEnabled: true,
				Export:                *export,
			},
			Images: TestImages,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).NotTo(HaveOccurred())

		daemonSet := getDaemonSet(desiredState)

		verifySelfMonitoringSettings(
			daemonSet,
			collectorSelfMonitoringExpectations{
				exportIsDash0: false,
				endpoint:      EndpointHttpTest,
				protocol:      common.ProtocolHttpProtobuf,
				otlpHeaders: map[string]string{
					"Key": "Value",
				},
			},
		)
	})

	It("should correctly apply disabled self-monitoring settings to the daemonset", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
				SelfMonitoringEnabled: false,
			},
			Images: TestImages,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).NotTo(HaveOccurred())

		daemonSet := getDaemonSet(desiredState)

		verifyAbsentSelfMonitoringSettings(daemonSet)
	})

	It("should render custom tolerations, node affinity, and priority classes", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfig{
			DaemonSetTolerations: []corev1.Toleration{
				{
					Key:      "key1",
					Operator: corev1.TolerationOpEqual,
					Value:    "value1",
					Effect:   corev1.TaintEffectNoSchedule,
				},
				{
					Key:      "key2",
					Operator: corev1.TolerationOpExists,
					Effect:   corev1.TaintEffectNoSchedule,
				},
			},
			DaemonSetNodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "affinity-key1",
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{"affinity-key1-value1", "affinity-key1-value2"},
								},
								{
									Key:      "affinity-key2",
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{"affinity-key2-value1"},
								},
							},
						},
					},
				},
			},
			CollectorDaemonSetPriorityClassName: "daemonset-prio",
			DaemonSetSysctls: []corev1.Sysctl{
				{Name: "net.ipv4.tcp_keepalive_time", Value: "200"},
				{Name: "net.ipv4.tcp_keepalive_intvl", Value: "30"},
			},
			DaemonSetSELinuxOptions: &corev1.SELinuxOptions{Type: "spc_t"},
			DeploymentTolerations: []corev1.Toleration{
				{
					Key:      "key3",
					Operator: corev1.TolerationOpEqual,
					Value:    "value3",
					Effect:   corev1.TaintEffectNoSchedule,
				},
				{
					Key:      "key4",
					Operator: corev1.TolerationOpExists,
					Effect:   corev1.TaintEffectNoSchedule,
				},
			},
			DeploymentNodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "affinity-key1",
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{"affinity-key1-value1"},
								},
							},
						},
					},
				},
				PreferredDuringSchedulingIgnoredDuringExecution: []corev1.PreferredSchedulingTerm{
					{
						Preference: corev1.NodeSelectorTerm{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "affinity-key2",
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{"affinity-key2-value1", "affinity-key2-value2"},
								},
							},
						},
					},
				},
			},
			CollectorDeploymentPriorityClassName: "deployment-prio",
			DeploymentSysctls: []corev1.Sysctl{
				{Name: "net.ipv4.tcp_keepalive_time", Value: "200"},
			},
		})

		Expect(err).ToNot(HaveOccurred())

		daemonSetPodSpec := getDaemonSet(desiredState).Spec.Template.Spec
		Expect(daemonSetPodSpec.Tolerations).To(HaveLen(2))
		Expect(daemonSetPodSpec.Tolerations).To(HaveLen(2))
		Expect(daemonSetPodSpec.Tolerations[0].Key).To(Equal("key1"))
		Expect(daemonSetPodSpec.Tolerations[0].Operator).To(Equal(corev1.TolerationOpEqual))
		Expect(daemonSetPodSpec.Tolerations[0].Value).To(Equal("value1"))
		Expect(daemonSetPodSpec.Tolerations[0].Effect).To(Equal(corev1.TaintEffectNoSchedule))
		Expect(daemonSetPodSpec.Tolerations[0].TolerationSeconds).To(BeNil())
		Expect(daemonSetPodSpec.Tolerations[1].Key).To(Equal("key2"))
		Expect(daemonSetPodSpec.Tolerations[1].Operator).To(Equal(corev1.TolerationOpExists))
		Expect(daemonSetPodSpec.Tolerations[1].Value).To(BeEmpty())
		Expect(daemonSetPodSpec.Tolerations[1].Effect).To(Equal(corev1.TaintEffectNoSchedule))
		Expect(daemonSetPodSpec.Tolerations[1].TolerationSeconds).To(BeNil())
		daemonSetAffinityReq := daemonSetPodSpec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
		Expect(daemonSetAffinityReq).To(HaveLen(1))
		Expect(daemonSetAffinityReq[0].MatchExpressions).To(HaveLen(2))
		Expect(daemonSetAffinityReq[0].MatchExpressions[0].Key).To(Equal("affinity-key1"))
		Expect(daemonSetAffinityReq[0].MatchExpressions[0].Operator).To(Equal(corev1.NodeSelectorOpIn))
		Expect(daemonSetAffinityReq[0].MatchExpressions[0].Values).To(HaveLen(2))
		Expect(daemonSetAffinityReq[0].MatchExpressions[0].Values[0]).To(Equal("affinity-key1-value1"))
		Expect(daemonSetAffinityReq[0].MatchExpressions[0].Values[1]).To(Equal("affinity-key1-value2"))
		Expect(daemonSetAffinityReq[0].MatchExpressions[1].Key).To(Equal("affinity-key2"))
		Expect(daemonSetAffinityReq[0].MatchExpressions[1].Operator).To(Equal(corev1.NodeSelectorOpIn))
		Expect(daemonSetAffinityReq[0].MatchExpressions[1].Values).To(HaveLen(1))
		Expect(daemonSetAffinityReq[0].MatchExpressions[1].Values[0]).To(Equal("affinity-key2-value1"))
		Expect(daemonSetPodSpec.PriorityClassName).To(Equal("daemonset-prio"))
		Expect(daemonSetPodSpec.SecurityContext.Sysctls).To(Equal([]corev1.Sysctl{
			{Name: "net.ipv4.tcp_keepalive_time", Value: "200"},
			{Name: "net.ipv4.tcp_keepalive_intvl", Value: "30"},
		}))
		Expect(daemonSetPodSpec.SecurityContext.SELinuxOptions).To(Equal(&corev1.SELinuxOptions{Type: "spc_t"}))

		deploymentPodSpec := getDeployment(desiredState).Spec.Template.Spec
		Expect(deploymentPodSpec.Tolerations).To(HaveLen(2))
		Expect(deploymentPodSpec.Tolerations).To(HaveLen(2))
		Expect(deploymentPodSpec.Tolerations[0].Key).To(Equal("key3"))
		Expect(deploymentPodSpec.Tolerations[0].Operator).To(Equal(corev1.TolerationOpEqual))
		Expect(deploymentPodSpec.Tolerations[0].Value).To(Equal("value3"))
		Expect(deploymentPodSpec.Tolerations[0].Effect).To(Equal(corev1.TaintEffectNoSchedule))
		Expect(deploymentPodSpec.Tolerations[0].TolerationSeconds).To(BeNil())
		Expect(deploymentPodSpec.Tolerations[1].Key).To(Equal("key4"))
		Expect(deploymentPodSpec.Tolerations[1].Operator).To(Equal(corev1.TolerationOpExists))
		Expect(deploymentPodSpec.Tolerations[1].Value).To(BeEmpty())
		Expect(deploymentPodSpec.Tolerations[1].Effect).To(Equal(corev1.TaintEffectNoSchedule))
		Expect(deploymentPodSpec.Tolerations[1].TolerationSeconds).To(BeNil())
		deploymentAffinityReq := deploymentPodSpec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
		Expect(deploymentAffinityReq).To(HaveLen(1))
		Expect(deploymentAffinityReq[0].MatchExpressions).To(HaveLen(1))
		Expect(deploymentAffinityReq[0].MatchExpressions[0].Key).To(Equal("affinity-key1"))
		Expect(deploymentAffinityReq[0].MatchExpressions[0].Operator).To(Equal(corev1.NodeSelectorOpIn))
		Expect(deploymentAffinityReq[0].MatchExpressions[0].Values).To(HaveLen(1))
		Expect(deploymentAffinityReq[0].MatchExpressions[0].Values[0]).To(Equal("affinity-key1-value1"))
		deploymentAffinityPref := deploymentPodSpec.Affinity.NodeAffinity.PreferredDuringSchedulingIgnoredDuringExecution
		Expect(deploymentAffinityPref).To(HaveLen(1))
		Expect(deploymentAffinityPref[0].Preference.MatchExpressions).To(HaveLen(1))
		Expect(deploymentAffinityPref[0].Preference.MatchExpressions[0].Key).To(Equal("affinity-key2"))
		Expect(deploymentAffinityPref[0].Preference.MatchExpressions[0].Operator).To(Equal(corev1.NodeSelectorOpIn))
		Expect(deploymentAffinityPref[0].Preference.MatchExpressions[0].Values).To(HaveLen(2))
		Expect(deploymentAffinityPref[0].Preference.MatchExpressions[0].Values[0]).To(Equal("affinity-key2-value1"))
		Expect(deploymentAffinityPref[0].Preference.MatchExpressions[0].Values[1]).To(Equal("affinity-key2-value2"))

		Expect(deploymentPodSpec.PriorityClassName).To(Equal("deployment-prio"))
		Expect(deploymentPodSpec.SecurityContext.Sysctls).To(Equal([]corev1.Sysctl{
			{Name: "net.ipv4.tcp_keepalive_time", Value: "200"},
		}))
		Expect(deploymentPodSpec.SecurityContext.SELinuxOptions).To(BeNil())
	})

	It("should not set pod sysctls or seLinuxOptions on the collectors by default", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		Expect(getDaemonSet(desiredState).Spec.Template.Spec.SecurityContext.Sysctls).To(BeNil())
		Expect(getDeployment(desiredState).Spec.Template.Spec.SecurityContext.Sysctls).To(BeNil())
		Expect(getDaemonSet(desiredState).Spec.Template.Spec.SecurityContext.SELinuxOptions).To(BeNil())
	})

	DescribeTable("should run the collectors with read-only root file systems and non-root groups",
		func(isOpenShift bool, offsetStorageVolume *corev1.Volume) {
			desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         defaultDash0ExportersWithToken(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				UseHostMetricsReceiver:                           true,
				Images:                                           TestImages,
				OffsetStorageVolume:                              offsetStorageVolume,
				IsOpenShift:                                      isOpenShift,
				SignalControl: SignalControlConfig{
					Enabled:     true,
					Endpoint:    "decision-maker.example.com:443",
					ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset:     "default",
				},
			}, nil, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())

			daemonSetPodSpec := getDaemonSet(desiredState).Spec.Template.Spec
			// The DaemonSet collector reads the container log files via the root group.
			Expect(*daemonSetPodSpec.SecurityContext.RunAsGroup).To(Equal(int64(0)))

			deploymentPodSpec := getDeployment(desiredState).Spec.Template.Spec
			signalControlCollector := getSignalControlCollector(desiredState)
			Expect(signalControlCollector).ToNot(BeNil())
			signalControlPodSpec := signalControlCollector.Spec.Template.Spec
			for _, podSpec := range []corev1.PodSpec{deploymentPodSpec, signalControlPodSpec} {
				Expect(*podSpec.SecurityContext.RunAsGroup).To(Equal(int64(65532)))
				// containerd rejects a pod-level runAsGroup without a pod-level runAsUser; on OpenShift, the SCC assigns
				// the UID.
				if isOpenShift {
					Expect(podSpec.SecurityContext.RunAsUser).To(BeNil())
				} else {
					Expect(*podSpec.SecurityContext.RunAsUser).To(Equal(int64(65532)))
				}
			}

			for _, podSpec := range []corev1.PodSpec{daemonSetPodSpec, deploymentPodSpec, signalControlPodSpec} {
				for _, container := range slices.Concat(podSpec.InitContainers, podSpec.Containers) {
					Expect(*container.SecurityContext.ReadOnlyRootFilesystem).To(BeTrue(), container.Name)
				}
			}
		},
		Entry("with the default filelog offset storage", false, nil),
		Entry("with a filelog offset volume", false, &corev1.Volume{
			Name: "filelogreceiver-offsets",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: "offset-storage-claim",
				},
			},
		}),
		Entry("on OpenShift", true, nil),
	)

	It("should render additional collector labels and annotations", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfig{
			CollectorDaemonSetLabels:          map[string]string{"ds-label": "ds-label-value"},
			CollectorDaemonSetAnnotations:     map[string]string{"ds-annotation": "ds-annotation-value"},
			CollectorDaemonSetPodLabels:       map[string]string{"ds-pod-label": "ds-pod-label-value"},
			CollectorDaemonSetPodAnnotations:  map[string]string{"ds-pod-annotation": "ds-pod-annotation-value"},
			CollectorDeploymentLabels:         map[string]string{"deploy-label": "deploy-label-value"},
			CollectorDeploymentAnnotations:    map[string]string{"deploy-annotation": "deploy-annotation-value"},
			CollectorDeploymentPodLabels:      map[string]string{"deploy-pod-label": "deploy-pod-label-value"},
			CollectorDeploymentPodAnnotations: map[string]string{"deploy-pod-annotation": "deploy-pod-annotation-value"},
		})
		Expect(err).ToNot(HaveOccurred())

		daemonSet := getDaemonSet(desiredState)
		Expect(daemonSet.ObjectMeta.Labels).To(HaveKeyWithValue("ds-label", "ds-label-value"))
		// operator-managed labels are still present
		Expect(daemonSet.ObjectMeta.Labels).To(HaveKeyWithValue("dash0.com/enable", "false"))
		Expect(daemonSet.ObjectMeta.Annotations).To(HaveKeyWithValue("ds-annotation", "ds-annotation-value"))
		Expect(daemonSet.Spec.Template.Labels).To(HaveKeyWithValue("ds-pod-label", "ds-pod-label-value"))
		Expect(daemonSet.Spec.Template.Annotations).To(HaveKeyWithValue("ds-pod-annotation", "ds-pod-annotation-value"))

		deployment := getDeployment(desiredState)
		Expect(deployment.ObjectMeta.Labels).To(HaveKeyWithValue("deploy-label", "deploy-label-value"))
		Expect(deployment.ObjectMeta.Labels).To(HaveKeyWithValue("dash0.com/enable", "false"))
		Expect(deployment.ObjectMeta.Annotations).To(HaveKeyWithValue("deploy-annotation", "deploy-annotation-value"))
		Expect(deployment.Spec.Template.Labels).To(HaveKeyWithValue("deploy-pod-label", "deploy-pod-label-value"))
		Expect(deployment.Spec.Template.Annotations).To(HaveKeyWithValue("deploy-pod-annotation", "deploy-pod-annotation-value"))
	})

	It("should not override operator-managed collector labels with additional labels", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfig{
			CollectorDaemonSetLabels: map[string]string{"dash0.com/enable": "true"},
		})
		Expect(err).ToNot(HaveOccurred())

		// the operator-managed value wins over the additional label
		Expect(getDaemonSet(desiredState).ObjectMeta.Labels).To(HaveKeyWithValue("dash0.com/enable", "false"))
	})

	It("should render custom probe values", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfig{
			DaemonSetProbes: util.CollectorProbes{
				Liveness: corev1.Probe{
					InitialDelaySeconds: 1,
					TimeoutSeconds:      2,
					PeriodSeconds:       3,
					FailureThreshold:    15,
				},
				Readiness: corev1.Probe{
					InitialDelaySeconds: 4,
					TimeoutSeconds:      5,
					PeriodSeconds:       6,
					FailureThreshold:    16,
				},
				Startup: corev1.Probe{
					InitialDelaySeconds: 7,
					TimeoutSeconds:      8,
					PeriodSeconds:       9,
					FailureThreshold:    17,
				},
			},
			DeploymentProbes: util.CollectorProbes{
				Liveness: corev1.Probe{
					InitialDelaySeconds: 2,
					TimeoutSeconds:      3,
					PeriodSeconds:       4,
					FailureThreshold:    18,
				},
				Readiness: corev1.Probe{
					InitialDelaySeconds: 5,
					TimeoutSeconds:      6,
					PeriodSeconds:       7,
					FailureThreshold:    19,
				},
				Startup: corev1.Probe{
					InitialDelaySeconds: 8,
					TimeoutSeconds:      9,
					PeriodSeconds:       10,
					FailureThreshold:    20,
				},
			},
		})

		Expect(err).ToNot(HaveOccurred())

		daemonSetPodSpec := getDaemonSet(desiredState).Spec.Template.Spec
		daemonSetLivenessProbe := daemonSetPodSpec.Containers[0].LivenessProbe
		daemonSetReadinessProbe := daemonSetPodSpec.Containers[0].ReadinessProbe
		daemonSetStartupProbe := daemonSetPodSpec.Containers[0].StartupProbe
		Expect(daemonSetLivenessProbe.InitialDelaySeconds).To(Equal(int32(1)))
		Expect(daemonSetLivenessProbe.TimeoutSeconds).To(Equal(int32(2)))
		Expect(daemonSetLivenessProbe.PeriodSeconds).To(Equal(int32(3)))
		Expect(daemonSetLivenessProbe.FailureThreshold).To(Equal(int32(15)))
		Expect(daemonSetReadinessProbe.InitialDelaySeconds).To(Equal(int32(4)))
		Expect(daemonSetReadinessProbe.TimeoutSeconds).To(Equal(int32(5)))
		Expect(daemonSetReadinessProbe.PeriodSeconds).To(Equal(int32(6)))
		Expect(daemonSetReadinessProbe.FailureThreshold).To(Equal(int32(16)))
		Expect(daemonSetStartupProbe.InitialDelaySeconds).To(Equal(int32(7)))
		Expect(daemonSetStartupProbe.TimeoutSeconds).To(Equal(int32(8)))
		Expect(daemonSetStartupProbe.PeriodSeconds).To(Equal(int32(9)))
		Expect(daemonSetStartupProbe.FailureThreshold).To(Equal(int32(17)))

		deploymentPodSpec := getDeployment(desiredState).Spec.Template.Spec
		deploymentLivenessProbe := deploymentPodSpec.Containers[0].LivenessProbe
		deploymentReadinessProbe := deploymentPodSpec.Containers[0].ReadinessProbe
		deploymentStartupProbe := deploymentPodSpec.Containers[0].StartupProbe
		Expect(deploymentLivenessProbe.InitialDelaySeconds).To(Equal(int32(2)))
		Expect(deploymentLivenessProbe.TimeoutSeconds).To(Equal(int32(3)))
		Expect(deploymentLivenessProbe.PeriodSeconds).To(Equal(int32(4)))
		Expect(deploymentLivenessProbe.FailureThreshold).To(Equal(int32(18)))
		Expect(deploymentReadinessProbe.InitialDelaySeconds).To(Equal(int32(5)))
		Expect(deploymentReadinessProbe.TimeoutSeconds).To(Equal(int32(6)))
		Expect(deploymentReadinessProbe.PeriodSeconds).To(Equal(int32(7)))
		Expect(deploymentReadinessProbe.FailureThreshold).To(Equal(int32(19)))
		Expect(deploymentStartupProbe.InitialDelaySeconds).To(Equal(int32(8)))
		Expect(deploymentStartupProbe.TimeoutSeconds).To(Equal(int32(9)))
		Expect(deploymentStartupProbe.PeriodSeconds).To(Equal(int32(10)))
		Expect(deploymentStartupProbe.FailureThreshold).To(Equal(int32(20)))
	})

	It("should collect logs from namespaces, but not from the operator namespace", func() {
		monitoringResources := []dash0v1beta1.Dash0Monitoring{
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      MonitoringResourceName,
					Namespace: "namespace-1",
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					LogCollection: dash0common.LogCollection{Enabled: new(true)},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      MonitoringResourceName,
					Namespace: OperatorNamespace,
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					LogCollection: dash0common.LogCollection{Enabled: new(true)},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      MonitoringResourceName,
					Namespace: "namespace-2",
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					LogCollection: dash0common.LogCollection{Enabled: new(true)},
				},
			},
		}
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace:      OperatorNamespace,
			NamePrefix:             namePrefix,
			Exporters:              defaultDash0ExportersWithToken(),
			AllMonitoringResources: monitoringResources,
			Images:                 TestImages,
		}, monitoringResources, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		configMapContent := getDaemonSetCollectorConfigMapContent(desiredState)
		Expect(configMapContent).To(ContainSubstring("- /var/log/pods/namespace-1_*/*/*.log"))
		Expect(configMapContent).NotTo(ContainSubstring(fmt.Sprintf("- /var/log/pods/%s_*/*/*.log", OperatorNamespace)))
		Expect(configMapContent).To(ContainSubstring("- /var/log/pods/namespace-2_*/*/*.log"))
	})

	It("should collect Kubernetes infrastructure metrics when enabled", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			Images: TestImages,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		configMapContent := getDeploymentCollectorConfigMapContent(desiredState)
		Expect(configMapContent).To(ContainSubstring("k8s_cluster:"))
		Expect(configMapContent).To(ContainSubstring("metrics/common-processors:"))
	})

	It("should collect events from configured namespaces", func() {
		monitoringResources := []dash0v1beta1.Dash0Monitoring{
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      MonitoringResourceName,
					Namespace: "namespace-1",
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					EventCollection: dash0common.EventCollection{Enabled: new(true)},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      MonitoringResourceName,
					Namespace: "namespace-2",
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					EventCollection: dash0common.EventCollection{Enabled: new(false)},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      MonitoringResourceName,
					Namespace: "namespace-3",
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					EventCollection: dash0common.EventCollection{Enabled: new(true)},
				},
			},
		}
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace:      OperatorNamespace,
			NamePrefix:             namePrefix,
			Exporters:              defaultDash0ExportersWithToken(),
			AllMonitoringResources: monitoringResources,
			Images:                 TestImages,
		}, monitoringResources, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		configMapContent := getDeploymentCollectorConfigMapContent(desiredState)
		Expect(configMapContent).To(ContainSubstring("- 'namespace-1'"))
		Expect(configMapContent).NotTo(ContainSubstring("- 'namespace-2'"))
		Expect(configMapContent).To(ContainSubstring("- 'namespace-3'"))
	})

	It("should scrape Prometheus metrics from namespaces when enabled", func() {
		monitoringResources := []dash0v1beta1.Dash0Monitoring{
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      MonitoringResourceName,
					Namespace: "default-to-true",
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{},
			},
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      MonitoringResourceName,
					Namespace: "explicitly-set",
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					PrometheusScraping: dash0common.PrometheusScraping{Enabled: new(true)},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      MonitoringResourceName,
					Namespace: "new-setting-false",
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					PrometheusScraping: dash0common.PrometheusScraping{Enabled: new(false)},
				},
			},
		}
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace:      OperatorNamespace,
			NamePrefix:             namePrefix,
			Exporters:              defaultDash0ExportersWithToken(),
			AllMonitoringResources: monitoringResources,
			Images:                 TestImages,
		}, monitoringResources, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		configMap := getDaemonSetCollectorConfigMap(desiredState)
		collectorConfig := parseConfigMapContent(configMap)
		namespaces := ReadFromMap(collectorConfig, []string{
			"receivers",
			"prometheus",
			"config",
			"scrape_configs",
			"job_name=dash0-kubernetes-pods-scrape-config",
			"kubernetes_sd_configs",
			"role=pod",
			"namespaces",
			"names",
		})
		Expect(namespaces).To(HaveLen(2))
		Expect(namespaces).To(ContainElement("default-to-true"))
		Expect(namespaces).To(ContainElement("explicitly-set"))
	})

	It("should mount the secret containing the client TLS certs when mTLS is enabled for the target-allocator", func() {
		const certSecretName = "ta-mtls-client-cert-secret"
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfig{
			TargetAllocatorMtlsEnabled:              true,
			TargetAllocatorMtlsClientCertSecretName: certSecretName,
		})

		Expect(err).ToNot(HaveOccurred())

		daemonSetPodSpec := getDaemonSet(desiredState).Spec.Template.Spec
		Expect(daemonSetPodSpec.Volumes).To(ContainElement(MatchVolume(
			targetAllocatorCertsVolumeName,
			"secret", map[string]string{
				"secretName": certSecretName,
			},
		)))

		Expect(daemonSetPodSpec.Containers[0].VolumeMounts).To(ContainElement(MatchVolumeMount(
			targetAllocatorCertsVolumeName,
			targetAllocatorCertsVolumeDir,
		)))
	})

	It("should add the target-allocator mTLS CA hash to the daemonset pod template", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
			TargetAllocatorMtlsCaSha:                         "ca-sha",
		}, nil, util.ExtraConfig{
			TargetAllocatorMtlsEnabled:              true,
			TargetAllocatorMtlsClientCertSecretName: "ta-mtls-client-cert-secret",
			CollectorDaemonSetPodAnnotations: map[string]string{
				"ds-pod-annotation":                "ds-pod-annotation-value",
				targetAllocatorMtlsCaShaAnnotation: "user-value",
			},
		})

		Expect(err).ToNot(HaveOccurred())
		annotations := getDaemonSet(desiredState).Spec.Template.Annotations
		Expect(annotations).To(HaveKeyWithValue(targetAllocatorMtlsCaShaAnnotation, "ca-sha"))
		Expect(annotations).To(HaveKeyWithValue("ds-pod-annotation", "ds-pod-annotation-value"))
		Expect(getDeployment(desiredState).Spec.Template.Annotations).ToNot(HaveKey(targetAllocatorMtlsCaShaAnnotation))
	})

	It("should not add a target-allocator mTLS CA hash to the daemonset pod template if there is none", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfig{})

		Expect(err).ToNot(HaveOccurred())
		Expect(getDaemonSet(desiredState).Spec.Template.Annotations).To(BeNil())
	})

	It("should mount the certificates of the exporters with tls settings into the daemonset and the cluster metrics "+
		"collector, but not into the SignalControl collector", func() {
		exporters := cmTestExportersWithTls()
		exporters.Default = append(defaultDash0ExportersWithToken().Default, exporters.Default...)
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         exporters,
			Images:            TestImages,
			ExportTlsCaSha:    "export-ca-sha",
			SignalControl: SignalControlConfig{
				Enabled:     true,
				Endpoint:    "decision-maker.example.com:443",
				ApiEndpoint: "https://control-plane-api.dash0.com",
				Dataset:     "default",
			},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, nil, util.ExtraConfig{
			CollectorDeploymentPodAnnotations: map[string]string{
				"deployment-pod-annotation": "deployment-pod-annotation-value",
				exportTlsCaShaAnnotation:    "user-value",
			},
		})
		Expect(err).ToNot(HaveOccurred())

		expectedVolume := corev1.Volume{
			Name: exportTlsVolumeName,
			VolumeSource: corev1.VolumeSource{
				Projected: &corev1.ProjectedVolumeSource{
					Sources: []corev1.VolumeProjection{
						{Secret: &corev1.SecretProjection{
							LocalObjectReference: corev1.LocalObjectReference{Name: "ca-secret"},
							Items:                []corev1.KeyToPath{{Key: "ca.crt", Path: "grpc/default_0/ca.crt"}},
						}},
						{Secret: &corev1.SecretProjection{
							LocalObjectReference: corev1.LocalObjectReference{Name: "client-cert"},
							Items:                []corev1.KeyToPath{{Key: "tls.crt", Path: "grpc/default_0/tls.crt"}},
						}},
						{Secret: &corev1.SecretProjection{
							LocalObjectReference: corev1.LocalObjectReference{Name: "client-cert"},
							Items:                []corev1.KeyToPath{{Key: "tls.key", Path: "grpc/default_0/tls.key"}},
						}},
						{ConfigMap: &corev1.ConfigMapProjection{
							LocalObjectReference: corev1.LocalObjectReference{Name: "ca-bundle"},
							Items: []corev1.KeyToPath{
								{Key: "ca.crt", Path: "http/ns/" + namespace1 + "_0/ca.crt"},
							},
						}},
					},
				},
			},
		}
		expectedVolumeMount := corev1.VolumeMount{
			Name:      exportTlsVolumeName,
			MountPath: "/etc/certs/exports",
			ReadOnly:  true,
		}
		expectedEnvVars := []corev1.EnvVar{
			{Name: "DASH0_EXPORT_TLS_GRPC_DEFAULT_0_CA_CRT", Value: "/etc/certs/exports/grpc/default_0/ca.crt"},
			{Name: "DASH0_EXPORT_TLS_GRPC_DEFAULT_0_TLS_CRT", Value: "/etc/certs/exports/grpc/default_0/tls.crt"},
			{Name: "DASH0_EXPORT_TLS_GRPC_DEFAULT_0_TLS_KEY", Value: "/etc/certs/exports/grpc/default_0/tls.key"},
			{
				Name:  "DASH0_EXPORT_TLS_HTTP_NS_NAMESPACE_1_0_CA_CRT",
				Value: "/etc/certs/exports/http/ns/" + namespace1 + "_0/ca.crt",
			},
		}
		hasExportTlsEnvVar := func(container corev1.Container) bool {
			return slices.ContainsFunc(container.Env, func(envVar corev1.EnvVar) bool {
				return strings.HasPrefix(envVar.Name, "DASH0_EXPORT_TLS_")
			})
		}

		for _, podTemplate := range []corev1.PodTemplateSpec{
			getDaemonSet(desiredState).Spec.Template,
			getDeployment(desiredState).Spec.Template,
		} {
			Expect(FindVolumeByName(podTemplate.Spec.Volumes, exportTlsVolumeName)).To(Equal(&expectedVolume))
			collectorContainer := podTemplate.Spec.Containers[0]
			Expect(collectorContainer.Name).To(Equal(openTelemetryCollector))
			Expect(FindVolumeMountByName(collectorContainer.VolumeMounts, exportTlsVolumeName)).
				To(Equal(&expectedVolumeMount))
			Expect(collectorContainer.Env).To(ContainElements(expectedEnvVars))
			for _, container := range podTemplate.Spec.Containers[1:] {
				Expect(FindVolumeMountByName(container.VolumeMounts, exportTlsVolumeName)).To(BeNil())
				Expect(hasExportTlsEnvVar(container)).To(BeFalse())
			}
			Expect(podTemplate.Annotations).To(HaveKeyWithValue(exportTlsCaShaAnnotation, "export-ca-sha"))
		}
		Expect(getDeployment(desiredState).Spec.Template.Annotations).
			To(HaveKeyWithValue("deployment-pod-annotation", "deployment-pod-annotation-value"))

		signalControlCollector := getSignalControlCollector(desiredState).Spec.Template
		Expect(FindVolumeByName(signalControlCollector.Spec.Volumes, exportTlsVolumeName)).To(BeNil())
		for _, container := range signalControlCollector.Spec.Containers {
			Expect(FindVolumeMountByName(container.VolumeMounts, exportTlsVolumeName)).To(BeNil())
			Expect(hasExportTlsEnvVar(container)).To(BeFalse())
		}
		Expect(signalControlCollector.Annotations).ToNot(HaveKey(exportTlsCaShaAnnotation))
	})

	It("should neither add the export TLS volume nor the CA hash if no exporter has tls settings", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			Images:            TestImages,
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, nil, util.ExtraConfig{})
		Expect(err).ToNot(HaveOccurred())

		for _, podTemplate := range []corev1.PodTemplateSpec{
			getDaemonSet(desiredState).Spec.Template,
			getDeployment(desiredState).Spec.Template,
		} {
			Expect(FindVolumeByName(podTemplate.Spec.Volumes, exportTlsVolumeName)).To(BeNil())
			for _, container := range podTemplate.Spec.Containers {
				Expect(FindVolumeMountByName(container.VolumeMounts, exportTlsVolumeName)).To(BeNil())
				for _, envVar := range container.Env {
					Expect(envVar.Name).ToNot(HavePrefix("DASH0_EXPORT_TLS_"))
				}
			}
			Expect(podTemplate.Annotations).ToNot(HaveKey(exportTlsCaShaAnnotation))
		}
	})

	It("should omit the filelog offset container but add the volume ownership container if a PVC volume is provided for filelog offset storage", func() {
		offsetStorageVolume := corev1.Volume{
			Name: "filelogreceiver-offsets",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: "offset-storage-claim",
				},
			},
		}
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
			OffsetStorageVolume:                              &offsetStorageVolume,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		Expect(desiredState).To(HaveLen(numberOfResourcesWithKubernetesInfrastructureMetricsCollectionEnabled - 1))

		Expect(getConfigMap(desiredState, ExpectedDaemonSetFilelogOffsetSyncConfigMapName)).To(BeNil())

		daemonSet := getDaemonSet(desiredState)
		Expect(daemonSet).NotTo(BeNil())
		daemonSetPodSpec := daemonSet.Spec.Template.Spec

		Expect(daemonSetPodSpec.InitContainers).To(HaveLen(1))
		filelogOffsetVolumeOwnershipInitContainer := daemonSetPodSpec.InitContainers[0]
		Expect(filelogOffsetVolumeOwnershipInitContainer.Image).To(Equal(TestImages.FilelogOffsetVolumeOwnershipImage))
		Expect(filelogOffsetVolumeOwnershipInitContainer.ImagePullPolicy).To(Equal(corev1.PullAlways))

		Expect(daemonSetPodSpec.Containers).To(HaveLen(2))
		daemonSetCollectorContainer := daemonSetPodSpec.Containers[0]

		Expect(daemonSetPodSpec.Volumes).To(HaveLen(6))
		offsetVolumeFromDesiredState := FindVolumeByName(daemonSetPodSpec.Volumes, offsetStorageVolume.Name)
		Expect(offsetVolumeFromDesiredState).ToNot(BeNil())
		Expect(*offsetVolumeFromDesiredState).To(Equal(offsetStorageVolume))
		offsetVolumeMount := FindVolumeMountByName(daemonSetCollectorContainer.VolumeMounts, offsetStorageVolume.Name)
		Expect(offsetVolumeFromDesiredState).NotTo(BeNil())
		Expect(offsetVolumeMount.SubPathExpr).To(Equal("$(K8S_NODE_NAME)"))
	})

	It("should add GKE Autopilot allowlist match labels to daemonset and deployment", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
			IsGkeAutopilot:                                   true,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())

		daemonSet := getDaemonSet(desiredState)
		Expect(daemonSet).NotTo(BeNil())
		daemonSetTemplateLabels := daemonSet.Spec.Template.Labels
		daemonSetValue, ok := daemonSetTemplateLabels[gkeAutopilotAllowlistLabelKey]
		Expect(ok).To(BeTrue())
		Expect(daemonSetValue).To(Equal(gkeAutopilotAllowlistLabelDaemonsetValue))

		deployment := getDeployment(desiredState)
		Expect(deployment).NotTo(BeNil())
		deploymentTemplateLabels := deployment.Spec.Template.Labels
		deploymentValue, ok := deploymentTemplateLabels[gkeAutopilotAllowlistLabelKey]
		Expect(ok).To(BeTrue())
		Expect(deploymentValue).To(Equal(gkeAutopilotAllowlistLabelDeploymentValue))
	})

	It("should add the feature gates to the daemonset and deployment collector args on GKE Autopilot", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			K8sAttributesShareProcessor:                      true,
			Images:                                           TestImages,
			IsGkeAutopilot:                                   true,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		expectedArgs := []string{
			"--config=file:/etc/otelcol/conf/config.yaml",
			"--feature-gates=processor.k8sattributes.ShareProcessorBetweenPipelines," +
				"-processor.k8sattributes.DontEmitV0K8sConventions",
		}
		Expect(getDaemonSet(desiredState).Spec.Template.Spec.Containers[0].Args).To(Equal(expectedArgs))
		Expect(getDeployment(desiredState).Spec.Template.Spec.Containers[0].Args).To(Equal(expectedArgs))
	})

	It("should omit the filelog offset container but add the volume ownership container if a host volume is provided for filelog offset storage", func() {
		offsetStorageVolume := corev1.Volume{
			Name: "filelogreceiver-offsets",
			VolumeSource: corev1.VolumeSource{
				HostPath: &corev1.HostPathVolumeSource{},
			},
		}
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
			OffsetStorageVolume:                              &offsetStorageVolume,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		Expect(desiredState).To(HaveLen(numberOfResourcesWithKubernetesInfrastructureMetricsCollectionEnabled - 1))

		Expect(getConfigMap(desiredState, ExpectedDaemonSetFilelogOffsetSyncConfigMapName)).To(BeNil())

		daemonSet := getDaemonSet(desiredState)
		Expect(daemonSet).NotTo(BeNil())
		daemonSetPodSpec := daemonSet.Spec.Template.Spec

		Expect(daemonSetPodSpec.InitContainers).To(HaveLen(1))
		filelogOffsetVolumeOwnershipInitContainer := daemonSetPodSpec.InitContainers[0]
		Expect(filelogOffsetVolumeOwnershipInitContainer.Image).To(Equal(TestImages.FilelogOffsetVolumeOwnershipImage))
		Expect(filelogOffsetVolumeOwnershipInitContainer.ImagePullPolicy).To(Equal(corev1.PullAlways))

		Expect(daemonSetPodSpec.Containers).To(HaveLen(2))
		daemonSetCollectorContainer := daemonSetPodSpec.Containers[0]

		Expect(daemonSetPodSpec.Volumes).To(HaveLen(6))
		offsetVolumeFromDesiredState := FindVolumeByName(daemonSetPodSpec.Volumes, offsetStorageVolume.Name)
		Expect(offsetVolumeFromDesiredState).ToNot(BeNil())
		Expect(*offsetVolumeFromDesiredState).To(Equal(offsetStorageVolume))
		offsetVolumeMount := FindVolumeMountByName(daemonSetCollectorContainer.VolumeMounts, offsetStorageVolume.Name)
		Expect(offsetVolumeFromDesiredState).NotTo(BeNil())
		Expect(offsetVolumeMount.SubPathExpr).To(Equal("$(K8S_NODE_NAME)"))
	})

	It("should add the migrate init container and keep the filelog offsets config map while the migration is pending", func() {
		config := &oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
			OffsetStorageVolume: filelogOffsetHostPathVolume(
				"/var/lib/dash0-operator/filelog-offsets", OperatorNamespace),
			MigrateFilelogOffsetsFromConfigMap: true,
			KeepFilelogOffsetsConfigMap:        true,
		}
		desiredState, err := assembleDesiredStateForUpsert(config, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		Expect(desiredState).To(HaveLen(numberOfResourcesWithKubernetesInfrastructureMetricsCollectionEnabled))
		Expect(getConfigMap(desiredState, ExpectedDaemonSetFilelogOffsetSyncConfigMapName)).ToNot(BeNil())

		daemonSetPodSpec := getDaemonSet(desiredState).Spec.Template.Spec
		Expect(daemonSetPodSpec.InitContainers).To(HaveLen(2))
		Expect(daemonSetPodSpec.InitContainers[0].Name).To(Equal("filelog-offset-volume-ownership"))
		migrateInitContainer := daemonSetPodSpec.InitContainers[1]
		Expect(migrateInitContainer.Name).To(Equal("filelog-offset-migrate"))
		Expect(migrateInitContainer.Image).To(Equal(TestImages.FilelogOffsetSyncImage))
		Expect(migrateInitContainer.Args).To(Equal([]string{"--mode=migrate"}))
		Expect(*migrateInitContainer.SecurityContext.RunAsNonRoot).To(BeTrue())
		Expect(migrateInitContainer.Env).To(ContainElement(MatchEnvVar("K8S_CONFIGMAP_NAME", ExpectedDaemonSetFilelogOffsetSyncConfigMapName)))
		Expect(migrateInitContainer.VolumeMounts).To(HaveLen(1))
		Expect(migrateInitContainer.VolumeMounts[0].Name).To(Equal("filelogreceiver-offsets"))
		Expect(migrateInitContainer.VolumeMounts[0].MountPath).To(Equal("/var/otelcol/filelogreceiver_offsets"))
		Expect(migrateInitContainer.VolumeMounts[0].SubPathExpr).To(Equal("$(K8S_NODE_NAME)"))

		Expect(daemonSetPodSpec.Containers).To(HaveLen(2))
		offsetVolume := FindVolumeByName(daemonSetPodSpec.Volumes, "filelogreceiver-offsets")
		Expect(offsetVolume).ToNot(BeNil())
		Expect(offsetVolume.HostPath).ToNot(BeNil())
		Expect(offsetVolume.HostPath.Path).To(Equal("/var/lib/dash0-operator/filelog-offsets/" + OperatorNamespace))
		Expect(*offsetVolume.HostPath.Type).To(Equal(corev1.HostPathDirectoryOrCreate))
		offsetVolumeMount := FindVolumeMountByName(daemonSetPodSpec.Containers[0].VolumeMounts, "filelogreceiver-offsets")
		Expect(offsetVolumeMount).ToNot(BeNil())
		Expect(offsetVolumeMount.SubPathExpr).To(Equal("$(K8S_NODE_NAME)"))
	})

	It("should keep the migrate init container without the filelog offsets config map after the migration", func() {
		offsetStorageVolume := corev1.Volume{
			Name: "custom-offset-volume",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: "offset-storage-claim",
				},
			},
		}
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			Images:                                           TestImages,
			OffsetStorageVolume:                              &offsetStorageVolume,
			MigrateFilelogOffsetsFromConfigMap:               true,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		Expect(desiredState).To(HaveLen(numberOfResourcesWithKubernetesInfrastructureMetricsCollectionEnabled - 1))
		Expect(getConfigMap(desiredState, ExpectedDaemonSetFilelogOffsetSyncConfigMapName)).To(BeNil())

		daemonSetPodSpec := getDaemonSet(desiredState).Spec.Template.Spec
		Expect(daemonSetPodSpec.InitContainers).To(HaveLen(2))
		Expect(daemonSetPodSpec.InitContainers[0].Name).To(Equal("filelog-offset-volume-ownership"))
		migrateInitContainer := daemonSetPodSpec.InitContainers[1]
		Expect(migrateInitContainer.Name).To(Equal("filelog-offset-migrate"))
		Expect(migrateInitContainer.VolumeMounts).To(HaveLen(1))
		Expect(migrateInitContainer.VolumeMounts[0].Name).To(Equal("custom-offset-volume"))
		Expect(migrateInitContainer.VolumeMounts[0].MountPath).To(Equal("/var/otelcol/filelogreceiver_offsets"))
		Expect(migrateInitContainer.VolumeMounts[0].SubPathExpr).To(Equal("$(K8S_NODE_NAME)"))
		Expect(daemonSetPodSpec.Containers).To(HaveLen(2))
	})

	It("should include the filelog offsets config map in the desired state for deletion also with a user-provided volume", func() {
		desiredState, err := assembleDesiredStateForDelete(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Images:            TestImages,
			OffsetStorageVolume: &corev1.Volume{
				Name: "filelogreceiver-offsets",
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{},
				},
			},
		}, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		Expect(getConfigMap(desiredState, ExpectedDaemonSetFilelogOffsetSyncConfigMapName)).ToNot(BeNil())
	})

	It("should create config with multiple default Dash0 exports (two Dash0 endpoints)", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         multipleDefaultDash0Exporters(),
			Images:            TestImages,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		configMapContent := getDaemonSetCollectorConfigMapContent(desiredState)
		Expect(configMapContent).To(ContainSubstring(fmt.Sprintf("endpoint: %s", EndpointDash0TestQuoted)))
		Expect(configMapContent).To(ContainSubstring(EndpointDash0TestAlternative))

		daemonSet := getDaemonSet(desiredState)
		podSpec := daemonSet.Spec.Template.Spec
		container := podSpec.Containers[0]

		// Verify both auth env vars are present with indexed names
		authEnvVar0 := FindEnvVarByName(container.Env, authEnvVarNameDefaultIndexed(0))
		Expect(authEnvVar0).NotTo(BeNil())
		Expect(authEnvVar0.Value).To(Equal(AuthorizationTokenTest))

		authEnvVar1 := FindEnvVarByName(container.Env, authEnvVarNameDefaultIndexed(1))
		Expect(authEnvVar1).NotTo(BeNil())
		Expect(authEnvVar1.Value).To(Equal(AuthorizationTokenTestAlternative))
	})

	It("should create config with multiple mixed default exports (Dash0, gRPC, HTTP)", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         multipleMixedDefaultExporters(),
			Images:            TestImages,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		configMapContent := getDaemonSetCollectorConfigMapContent(desiredState)

		// All three endpoints should appear in the config map
		Expect(configMapContent).To(ContainSubstring(fmt.Sprintf("endpoint: %s", EndpointDash0TestQuoted)))
		Expect(configMapContent).To(ContainSubstring(EndpointGrpcTest))
		Expect(configMapContent).To(ContainSubstring(EndpointHttpTest))

		daemonSet := getDaemonSet(desiredState)
		podSpec := daemonSet.Spec.Template.Spec
		container := podSpec.Containers[0]

		// Only the Dash0 exporter should have an auth env var
		authEnvVar0 := FindEnvVarByName(container.Env, authEnvVarNameDefaultIndexed(0))
		Expect(authEnvVar0).NotTo(BeNil())
		Expect(authEnvVar0.Value).To(Equal(AuthorizationTokenTest))

		// gRPC and HTTP exporters don't have Dash0 auth env vars
		authEnvVar1 := FindEnvVarByName(container.Env, authEnvVarNameDefaultIndexed(1))
		Expect(authEnvVar1).To(BeNil())
		authEnvVar2 := FindEnvVarByName(container.Env, authEnvVarNameDefaultIndexed(2))
		Expect(authEnvVar2).To(BeNil())
	})

	It("should create config with multiple default and namespaced exports", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         multipleDefaultAndNamespacedExporters(),
			Images:            TestImages,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())
		configMapContent := getDaemonSetCollectorConfigMapContent(desiredState)

		// Default exporters should be in the config
		Expect(configMapContent).To(ContainSubstring(fmt.Sprintf("endpoint: %s", EndpointDash0TestQuoted)))
		Expect(configMapContent).To(ContainSubstring(EndpointGrpcTest))

		// Namespaced exporters should also be in the config
		Expect(configMapContent).To(ContainSubstring(EndpointDash0TestAlternative))
		Expect(configMapContent).To(ContainSubstring(EndpointHttpTest))

		daemonSet := getDaemonSet(desiredState)
		podSpec := daemonSet.Spec.Template.Spec
		container := podSpec.Containers[0]

		// Default Dash0 auth env var (indexed)
		defaultAuthEnvVar := FindEnvVarByName(container.Env, authEnvVarNameDefaultIndexed(0))
		Expect(defaultAuthEnvVar).NotTo(BeNil())
		Expect(defaultAuthEnvVar.Value).To(Equal(AuthorizationTokenTest))

		// Namespaced Dash0 auth env var (indexed)
		nsAuthEnvVar := FindEnvVarByName(container.Env, authEnvVarNameForNsIndexed("namespace-1", 0))
		Expect(nsAuthEnvVar).NotTo(BeNil())
		Expect(nsAuthEnvVar.Value).To(Equal(AuthorizationTokenTestAlternative))
	})

	It("should create config with multiple default exports and verify deployment also gets auth env vars", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         multipleDefaultDash0Exporters(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			Images: TestImages,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())

		// Check deployment config map
		deploymentConfigMapContent := getDeploymentCollectorConfigMapContent(desiredState)
		Expect(deploymentConfigMapContent).To(ContainSubstring(fmt.Sprintf("endpoint: %s", EndpointDash0TestQuoted)))
		Expect(deploymentConfigMapContent).To(ContainSubstring(EndpointDash0TestAlternative))

		// Check deployment container env vars
		deployment := getDeployment(desiredState)
		Expect(deployment).NotTo(BeNil())
		deploymentContainer := deployment.Spec.Template.Spec.Containers[0]

		authEnvVar0 := FindEnvVarByName(deploymentContainer.Env, authEnvVarNameDefaultIndexed(0))
		Expect(authEnvVar0).NotTo(BeNil())
		Expect(authEnvVar0.Value).To(Equal(AuthorizationTokenTest))

		authEnvVar1 := FindEnvVarByName(deploymentContainer.Env, authEnvVarNameDefaultIndexed(1))
		Expect(authEnvVar1).NotTo(BeNil())
		Expect(authEnvVar1.Value).To(Equal(AuthorizationTokenTestAlternative))
	})

	It("should create config with multiple Dash0 exports with mixed auth (token and secret ref)", func() {
		secretRef := dash0common.SecretRef{
			Name: "multi-export-secret",
			Key:  "multi-export-key",
		}
		exporters := otlpExporters{
			Default: []otlpExporter{
				{
					Name:     "otlp_grpc/dash0/default_0",
					Endpoint: EndpointDash0Test,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameDefaultIndexed(0),
						Authorization: dash0common.Authorization{
							Token: &AuthorizationTokenTest,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefaultIndexed(0)),
						},
					},
				},
				{
					Name:     "otlp_grpc/dash0/default_1",
					Endpoint: EndpointDash0TestAlternative,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameDefaultIndexed(1),
						Authorization: dash0common.Authorization{
							SecretRef: &secretRef,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefaultIndexed(1)),
						},
					},
				},
			},
		}

		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         exporters,
			Images:            TestImages,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())

		daemonSet := getDaemonSet(desiredState)
		container := daemonSet.Spec.Template.Spec.Containers[0]

		// First export uses token
		authEnvVar0 := FindEnvVarByName(container.Env, authEnvVarNameDefaultIndexed(0))
		Expect(authEnvVar0).NotTo(BeNil())
		Expect(authEnvVar0.Value).To(Equal(AuthorizationTokenTest))

		// Second export uses secret ref
		authEnvVar1 := FindEnvVarByName(container.Env, authEnvVarNameDefaultIndexed(1))
		Expect(authEnvVar1).NotTo(BeNil())
		Expect(authEnvVar1.ValueFrom).NotTo(BeNil())
		Expect(authEnvVar1.ValueFrom.SecretKeyRef.Name).To(Equal(secretRef.Name))
		Expect(authEnvVar1.ValueFrom.SecretKeyRef.Key).To(Equal(secretRef.Key))
	})

	It("should create config with multiple namespaced exports each having multiple exporters", func() {
		token1 := "token-ns1"
		token2 := "token-ns2"
		exporters := otlpExporters{
			Default: []otlpExporter{
				{
					Name:     "otlp_grpc/dash0/default_0",
					Endpoint: EndpointDash0Test,
					Authorization: &dash0ExporterAuthorization{
						EnvVarName: authEnvVarNameDefaultIndexed(0),
						Authorization: dash0common.Authorization{
							Token: &AuthorizationTokenTest,
						},
					},
					Headers: []dash0common.Header{
						{
							Name:  util.AuthorizationHeaderName,
							Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefaultIndexed(0)),
						},
					},
				},
			},
			Namespaced: namespacedOtlpExporters{
				"ns-alpha": {
					{
						Name:     "otlp_grpc/dash0/ns/ns-alpha_0",
						Endpoint: EndpointDash0Test,
						Authorization: &dash0ExporterAuthorization{
							EnvVarName: authEnvVarNameForNsIndexed("ns-alpha", 0),
							Authorization: dash0common.Authorization{
								Token: &token1,
							},
						},
						Headers: []dash0common.Header{
							{
								Name:  util.AuthorizationHeaderName,
								Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNsIndexed("ns-alpha", 0)),
							},
						},
					},
					{
						Name:     "otlp_grpc/ns/ns-alpha_1",
						Endpoint: EndpointGrpcTest,
						Headers: []dash0common.Header{
							{Name: "Key", Value: "Value"},
						},
					},
				},
				"ns-beta": {
					{
						Name:     "otlp_grpc/dash0/ns/ns-beta_0",
						Endpoint: EndpointDash0TestAlternative,
						Authorization: &dash0ExporterAuthorization{
							EnvVarName: authEnvVarNameForNsIndexed("ns-beta", 0),
							Authorization: dash0common.Authorization{
								Token: &token2,
							},
						},
						Headers: []dash0common.Header{
							{
								Name:  util.AuthorizationHeaderName,
								Value: fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameForNsIndexed("ns-beta", 0)),
							},
						},
					},
					{
						Name:     "otlp_http/ns/ns-beta_1/proto",
						Endpoint: EndpointHttpTest,
						Encoding: "proto",
						Headers: []dash0common.Header{
							{Name: "Key", Value: "Value"},
						},
					},
				},
			},
		}

		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         exporters,
			Images:            TestImages,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())

		daemonSet := getDaemonSet(desiredState)
		container := daemonSet.Spec.Template.Spec.Containers[0]

		// Default export auth
		defaultAuth := FindEnvVarByName(container.Env, authEnvVarNameDefaultIndexed(0))
		Expect(defaultAuth).NotTo(BeNil())
		Expect(defaultAuth.Value).To(Equal(AuthorizationTokenTest))

		// ns-alpha Dash0 export auth
		nsAlphaAuth := FindEnvVarByName(container.Env, authEnvVarNameForNsIndexed("ns-alpha", 0))
		Expect(nsAlphaAuth).NotTo(BeNil())
		Expect(nsAlphaAuth.Value).To(Equal(token1))

		// ns-beta Dash0 export auth
		nsBetaAuth := FindEnvVarByName(container.Env, authEnvVarNameForNsIndexed("ns-beta", 0))
		Expect(nsBetaAuth).NotTo(BeNil())
		Expect(nsBetaAuth.Value).To(Equal(token2))

		// Config map should contain all endpoints
		configMapContent := getDaemonSetCollectorConfigMapContent(desiredState)
		Expect(configMapContent).To(ContainSubstring(fmt.Sprintf("endpoint: %s", EndpointDash0TestQuoted)))
		Expect(configMapContent).To(ContainSubstring(EndpointGrpcTest))
		Expect(configMapContent).To(ContainSubstring(EndpointDash0TestAlternative))
		Expect(configMapContent).To(ContainSubstring(EndpointHttpTest))
	})

	It("should store the config map content as gzip-compressed binary data when CompressConfigMap is enabled", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			UseHostMetricsReceiver:                           true,
			CompressConfigMap:                                true,
			Images:                                           TestImages,
		}, nil, util.ExtraConfigDefaults)

		Expect(err).ToNot(HaveOccurred())

		daemonSetConfigMap := getDaemonSetCollectorConfigMap(desiredState)
		Expect(daemonSetConfigMap.Data).NotTo(HaveKey("config.yaml"))
		Expect(daemonSetConfigMap.BinaryData).To(HaveKey("config.yaml"))
		daemonSetConfigMapContent := decompressConfigMapContent(daemonSetConfigMap.BinaryData["config.yaml"])
		Expect(daemonSetConfigMapContent).To(ContainSubstring(fmt.Sprintf("endpoint: %s", EndpointDash0TestQuoted)))

		deploymentConfigMap := getDeploymentCollectorConfigMap(desiredState)
		Expect(deploymentConfigMap.Data).NotTo(HaveKey("config.yaml"))
		Expect(deploymentConfigMap.BinaryData).To(HaveKey("config.yaml"))
		deploymentConfigMapContent := decompressConfigMapContent(deploymentConfigMap.BinaryData["config.yaml"])
		Expect(deploymentConfigMapContent).To(ContainSubstring(fmt.Sprintf("endpoint: %s", EndpointDash0TestQuoted)))

		daemonSet := getDaemonSet(desiredState)
		Expect(daemonSet).NotTo(BeNil())
		daemonSetPodSpec := daemonSet.Spec.Template.Spec
		Expect(daemonSetPodSpec.Volumes).To(HaveLen(7))
		Expect(FindVolumeByName(daemonSetPodSpec.Volumes, "opentelemetry-collector-configmap-compressed")).NotTo(BeNil())
		Expect(FindVolumeByName(daemonSetPodSpec.Volumes, "opentelemetry-collector-configmap-decompressed")).NotTo(BeNil())
		daemonSetCollectorContainer := daemonSetPodSpec.Containers[0]
		Expect(FindVolumeMountByName(daemonSetCollectorContainer.VolumeMounts, "opentelemetry-collector-configmap-compressed")).NotTo(BeNil())
		Expect(FindVolumeMountByName(daemonSetCollectorContainer.VolumeMounts, "opentelemetry-collector-configmap-decompressed")).NotTo(BeNil())
		daemonSetConfigReloaderContainer := daemonSetPodSpec.Containers[1]
		configReloaderArgs := daemonSetConfigReloaderContainer.Args
		Expect(configReloaderArgs).To(HaveLen(4))
		Expect(configReloaderArgs[0]).To(Equal("--pidfile=/etc/otelcol/run/pid.file"))
		Expect(configReloaderArgs[1]).To(Equal("--decompressedoutput=/etc/otelcol/conf/config.yaml"))
		Expect(configReloaderArgs[2]).To(Equal("--frequency=5s"))
		Expect(configReloaderArgs[3]).To(Equal("/etc/otelcol/conf-compressed/config.yaml"))
		Expect(FindVolumeMountByName(daemonSetConfigReloaderContainer.VolumeMounts, "opentelemetry-collector-configmap-compressed")).NotTo(BeNil())
		Expect(FindVolumeMountByName(daemonSetConfigReloaderContainer.VolumeMounts, "opentelemetry-collector-configmap-decompressed")).NotTo(BeNil())

		deployment := getDeployment(desiredState)
		Expect(deployment).NotTo(BeNil())
		deploymentPodSpec := deployment.Spec.Template.Spec
		Expect(deploymentPodSpec.Volumes).To(HaveLen(3))
		Expect(FindVolumeByName(deploymentPodSpec.Volumes, "opentelemetry-collector-configmap-compressed")).NotTo(BeNil())
		Expect(FindVolumeByName(deploymentPodSpec.Volumes, "opentelemetry-collector-configmap-decompressed")).NotTo(BeNil())
		deploymentCollectorContainer := deploymentPodSpec.Containers[0]
		Expect(FindVolumeMountByName(deploymentCollectorContainer.VolumeMounts, "opentelemetry-collector-configmap-compressed")).NotTo(BeNil())
		Expect(FindVolumeMountByName(deploymentCollectorContainer.VolumeMounts, "opentelemetry-collector-configmap-decompressed")).NotTo(BeNil())
		deploymentConfigReloaderContainer := deploymentPodSpec.Containers[1]
		deploymentConfigReloaderArgs := deploymentConfigReloaderContainer.Args
		Expect(deploymentConfigReloaderArgs).To(HaveLen(4))
		Expect(deploymentConfigReloaderArgs[0]).To(Equal("--pidfile=/etc/otelcol/run/pid.file"))
		Expect(deploymentConfigReloaderArgs[1]).To(Equal("--decompressedoutput=/etc/otelcol/conf/config.yaml"))
		Expect(deploymentConfigReloaderArgs[2]).To(Equal("--frequency=5s"))
		Expect(deploymentConfigReloaderArgs[3]).To(Equal("/etc/otelcol/conf-compressed/config.yaml"))
		Expect(FindVolumeMountByName(deploymentConfigReloaderContainer.VolumeMounts, "opentelemetry-collector-configmap-compressed")).NotTo(BeNil())
		Expect(FindVolumeMountByName(deploymentConfigReloaderContainer.VolumeMounts, "opentelemetry-collector-configmap-decompressed")).NotTo(BeNil())
	})

	It("should pass the collector health check endpoint to the configuration reloader of every collector pod", func() {
		desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         defaultDash0ExportersWithToken(),
			Images:            TestImages,
			SignalControl: SignalControlConfig{
				Enabled:     true,
				Endpoint:    "decision-maker.example.com:443",
				ApiEndpoint: "https://control-plane-api.dash0.com",
				Dataset:     "default",
			},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, nil, util.ExtraConfigDefaults)
		Expect(err).ToNot(HaveOccurred())

		for _, podSpec := range []corev1.PodSpec{
			getDaemonSet(desiredState).Spec.Template.Spec,
			getDeployment(desiredState).Spec.Template.Spec,
			getSignalControlCollector(desiredState).Spec.Template.Spec,
		} {
			configReloaderContainer := FindContainerByName(podSpec.Containers, "configuration-reloader")
			Expect(configReloaderContainer).NotTo(BeNil())
			podIpEnvVar := FindEnvVarByName(configReloaderContainer.Env, "DASH0_POD_IP")
			Expect(podIpEnvVar).NotTo(BeNil())
			Expect(podIpEnvVar.ValueFrom.FieldRef.FieldPath).To(Equal("status.podIP"))
			Expect(configReloaderContainer.Env).To(
				ContainElement(MatchEnvVar("DASH0_COLLECTOR_HEALTH_CHECK_PORT", "13133")))
		}
	})

	Context("pprof in the auxiliary containers of the collector pods", func() {
		assemblePodSpecs := func(enableProfExtension bool) []corev1.PodSpec {
			desiredState, err := assembleDesiredStateForUpsert(&oTelColConfig{
				OperatorNamespace:   OperatorNamespace,
				NamePrefix:          namePrefix,
				Exporters:           defaultDash0ExportersWithToken(),
				Images:              TestImages,
				EnableProfExtension: enableProfExtension,
				SignalControl: SignalControlConfig{
					Enabled:     true,
					Endpoint:    "decision-maker.example.com:443",
					ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset:     "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, nil, util.ExtraConfigDefaults)
			Expect(err).ToNot(HaveOccurred())
			return []corev1.PodSpec{
				getDaemonSet(desiredState).Spec.Template.Spec,
				getDeployment(desiredState).Spec.Template.Spec,
				getSignalControlCollector(desiredState).Spec.Template.Spec,
			}
		}

		It("should not set the pprof port env var when the pprof extension is disabled", func() {
			for _, podSpec := range assemblePodSpecs(false) {
				for _, container := range append(podSpec.Containers, podSpec.InitContainers...) {
					Expect(FindEnvVarByName(container.Env, "DASH0_PPROF_PORT")).To(
						BeNil(),
						"unexpected pprof port env var in container %s",
						container.Name,
					)
				}
			}
		})

		It("should set a distinct pprof port env var per auxiliary container when the pprof extension is enabled",
			func() {
				podSpecs := assemblePodSpecs(true)

				for _, podSpec := range podSpecs {
					configReloaderContainer := FindContainerByName(podSpec.Containers, "configuration-reloader")
					Expect(configReloaderContainer).NotTo(BeNil())
					pprofPortEnvVar := FindEnvVarByName(configReloaderContainer.Env, "DASH0_PPROF_PORT")
					Expect(pprofPortEnvVar).NotTo(BeNil())
					Expect(pprofPortEnvVar.Value).To(Equal("1778"))
				}

				fileLogOffsetSyncContainer :=
					FindContainerByName(podSpecs[0].Containers, "filelog-offset-sync")
				Expect(fileLogOffsetSyncContainer).NotTo(BeNil())
				pprofPortEnvVar := FindEnvVarByName(fileLogOffsetSyncContainer.Env, "DASH0_PPROF_PORT")
				Expect(pprofPortEnvVar).NotTo(BeNil())
				Expect(pprofPortEnvVar.Value).To(Equal("1779"))
			})

		It("should not set the pprof port env var on init containers when the pprof extension is enabled", func() {
			for _, podSpec := range assemblePodSpecs(true) {
				for _, initContainer := range podSpec.InitContainers {
					Expect(FindEnvVarByName(initContainer.Env, "DASH0_PPROF_PORT")).To(
						BeNil(),
						"unexpected pprof port env var in init container %s",
						initContainer.Name,
					)
				}
			}
		})
	})

	It("rendered objects must be stable", func() {
		mr1 := dash0v1beta1.Dash0Monitoring{
			ObjectMeta: metav1.ObjectMeta{
				Name:      MonitoringResourceName,
				Namespace: "namespace-1",
			},
			Spec: dash0v1beta1.Dash0MonitoringSpec{
				PrometheusScraping: dash0common.PrometheusScraping{
					Enabled: new(true),
				},
				LogCollection: dash0common.LogCollection{
					Enabled: new(true),
				},
			},
		}
		mr2 := dash0v1beta1.Dash0Monitoring{
			ObjectMeta: metav1.ObjectMeta{
				Name:      MonitoringResourceName,
				Namespace: "namespace-2",
			},
			Spec: dash0v1beta1.Dash0MonitoringSpec{
				PrometheusScraping: dash0common.PrometheusScraping{
					Enabled: new(true),
				},
				LogCollection: dash0common.LogCollection{
					Enabled: new(false),
				},
			},
		}
		mr3 := dash0v1beta1.Dash0Monitoring{
			ObjectMeta: metav1.ObjectMeta{
				Name:      MonitoringResourceName,
				Namespace: "namespace-3",
			},
			Spec: dash0v1beta1.Dash0MonitoringSpec{
				PrometheusScraping: dash0common.PrometheusScraping{
					Enabled: new(false),
				},
				LogCollection: dash0common.LogCollection{
					Enabled: new(false),
				},
			},
		}
		mr4 := dash0v1beta1.Dash0Monitoring{
			ObjectMeta: metav1.ObjectMeta{
				Name:      MonitoringResourceName,
				Namespace: "namespace-4",
			},
			Spec: dash0v1beta1.Dash0MonitoringSpec{
				PrometheusScraping: dash0common.PrometheusScraping{
					Enabled: new(false),
				},
				LogCollection: dash0common.LogCollection{
					Enabled: new(true),
				},
			},
		}

		monitoringResources1 := []dash0v1beta1.Dash0Monitoring{mr1, mr2, mr3, mr4}
		desiredState1, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace:      OperatorNamespace,
			NamePrefix:             namePrefix,
			Exporters:              multipleDefaultAndMultipleNamespacedExporters(),
			AllMonitoringResources: monitoringResources1,
			Images:                 TestImages,
		}, monitoringResources1, util.ExtraConfigDefaults)
		Expect(err).NotTo(HaveOccurred())

		monitoringResources2 := []dash0v1beta1.Dash0Monitoring{mr3, mr4, mr1, mr2}
		desiredState2, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace:      OperatorNamespace,
			NamePrefix:             namePrefix,
			Exporters:              multipleDefaultAndMultipleNamespacedExporters(),
			AllMonitoringResources: monitoringResources2,
			Images:                 TestImages,
		}, monitoringResources2, util.ExtraConfigDefaults)
		Expect(err).NotTo(HaveOccurred())

		monitoringResources3 := []dash0v1beta1.Dash0Monitoring{mr4, mr3, mr2, mr1}
		desiredState3, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace:      OperatorNamespace,
			NamePrefix:             namePrefix,
			Exporters:              multipleDefaultAndMultipleNamespacedExporters(),
			AllMonitoringResources: monitoringResources3,
			Images:                 TestImages,
		}, monitoringResources3, util.ExtraConfigDefaults)
		Expect(err).NotTo(HaveOccurred())

		monitoringResources4 := []dash0v1beta1.Dash0Monitoring{mr3, mr1, mr4, mr2}
		desiredState4, err := assembleDesiredStateForUpsert(&oTelColConfig{
			OperatorNamespace:      OperatorNamespace,
			NamePrefix:             namePrefix,
			Exporters:              multipleDefaultAndMultipleNamespacedExporters(),
			AllMonitoringResources: monitoringResources4,
			Images:                 TestImages,
		}, monitoringResources4, util.ExtraConfigDefaults)
		Expect(err).NotTo(HaveOccurred())

		Expect(reflect.DeepEqual(desiredState1, desiredState2)).To(BeTrue())
		Expect(reflect.DeepEqual(desiredState1, desiredState3)).To(BeTrue())
		Expect(reflect.DeepEqual(desiredState1, desiredState4)).To(BeTrue())
		Expect(reflect.DeepEqual(desiredState2, desiredState3)).To(BeTrue())
		Expect(reflect.DeepEqual(desiredState2, desiredState4)).To(BeTrue())
		Expect(reflect.DeepEqual(desiredState3, desiredState4)).To(BeTrue())
	})
})

func getConfigMap(desiredState []clientObject, name string) *corev1.ConfigMap {
	if object := findObjectByName(desiredState, name); object != nil {
		return object.(*corev1.ConfigMap)
	}
	return nil
}

func getDaemonSetCollectorConfigMap(desiredState []clientObject) *corev1.ConfigMap {
	return getConfigMap(desiredState, ExpectedDaemonSetCollectorConfigMapName)
}

func getDaemonSetCollectorConfigMapContent(desiredState []clientObject) string {
	return getDaemonSetCollectorConfigMap(desiredState).Data["config.yaml"]
}

func decompressConfigMapContent(compressed []byte) string {
	gzReader, err := gzip.NewReader(bytes.NewReader(compressed))
	Expect(err).ToNot(HaveOccurred(), "failed to create gzip reader for config map content")
	defer func() { _ = gzReader.Close() }()
	decompressed, err := io.ReadAll(gzReader)
	Expect(err).ToNot(HaveOccurred(), "failed to decompress config map content")
	return string(decompressed)
}

func getDeploymentCollectorConfigMap(desiredState []clientObject) *corev1.ConfigMap {
	return getConfigMap(desiredState, ExpectedDeploymentCollectorConfigMapName)
}

func getDeploymentCollectorConfigMapContent(desiredState []clientObject) string {
	return getDeploymentCollectorConfigMap(desiredState).Data["config.yaml"]
}

func getFileOffsetConfigMapContent(desiredState []clientObject) string {
	cm := getConfigMap(desiredState, ExpectedDaemonSetFilelogOffsetSyncConfigMapName)
	return cm.Data["config.yaml"]
}

func getDaemonSet(desiredState []clientObject) *appsv1.DaemonSet {
	if daemonSet := findObjectByName(desiredState, ExpectedDaemonSetName); daemonSet != nil {
		return daemonSet.(*appsv1.DaemonSet)
	}
	return nil
}

func findContainerPortByName(ports []corev1.ContainerPort, name string) *corev1.ContainerPort {
	for _, port := range ports {
		if port.Name == name {
			return &port
		}
	}
	return nil
}

func getDeployment(desiredState []clientObject) *appsv1.Deployment {
	if deployment := findObjectByName(desiredState, ExpectedDeploymentName); deployment != nil {
		return deployment.(*appsv1.Deployment)
	}
	return nil
}

func getSignalControlCollector(desiredState []clientObject) *appsv1.Deployment {
	if deployment := findObjectByName(desiredState, ExpectedSignalControlCollectorName); deployment != nil {
		return deployment.(*appsv1.Deployment)
	}
	return nil
}

func findObjectByName(desiredState []clientObject, name string) client.Object {
	for _, object := range desiredState {
		if object.object.GetName() == name {
			return object.object
		}
	}
	return nil
}

func verifySelfMonitoringSettings(
	collectorDaemonSet *appsv1.DaemonSet,
	expectations collectorSelfMonitoringExpectations,
) {
	for _, container := range collectorDaemonSet.Spec.Template.Spec.Containers {
		if container.Name == openTelemetryCollector {
			verifySelfMonitoringEnvVarsForOtelCollectorContainer(&container, expectations)
			continue
		}
		verifySelfMonitoringEnvVarsForContainer(&container, expectations)
	}
}

// verifySelfMonitoringEnvVarsForOtelCollectorContainer verifies the container running the OpenTelemetry collector,
// which is configured via the service::telemetry section of the collector configuration and only needs the auth token
// env var, but none of the env vars that only the OTel Go SDK reads.
func verifySelfMonitoringEnvVarsForOtelCollectorContainer(
	container *corev1.Container,
	expectations collectorSelfMonitoringExpectations,
) {
	envVars := container.Env
	Expect(slices.IndexFunc(envVars, matchOtelExporterOtlpEndpointEnvVar)).To(Equal(-1))
	Expect(slices.IndexFunc(envVars, matchOtelExporterOtlpProtocolEnvVar)).To(Equal(-1))
	Expect(slices.IndexFunc(envVars, matchOtelExporterOtlpHeadersEnvVar)).To(Equal(-1))
	Expect(FindEnvVarByName(envVars, util.OtelResourceAttributesEnvVarName)).To(BeNil())

	if expectations.exportIsDash0 {
		verifyDash0SelfMonitoringEnvVars(envVars, expectations)
	}
}

func verifySelfMonitoringEnvVarsForContainer(
	container *corev1.Container,
	expectations collectorSelfMonitoringExpectations,
) {
	envVars := container.Env
	endpoint := parseEndpoint(envVars)
	if expectations.endpoint == "" {
		Expect(endpoint).To(BeEmpty())
	} else {
		Expect(endpoint).To(Equal(expectations.endpoint))
	}

	var protocol string
	otelExporterOtlpProtocolEnvVarIdx := slices.IndexFunc(envVars, matchOtelExporterOtlpProtocolEnvVar)
	if otelExporterOtlpProtocolEnvVarIdx >= 0 {
		protocol = envVars[otelExporterOtlpProtocolEnvVarIdx].Value
	}
	if expectations.protocol == "" {
		Expect(protocol).To(BeEmpty())
	} else {
		Expect(protocol).To(Equal(expectations.protocol))
	}

	otlpHeaders := parseHeadersFromEnvVar(envVars)
	Expect(otlpHeaders).To(HaveLen(len(expectations.otlpHeaders)))
	for key, expectedValue := range expectations.otlpHeaders {
		actualValue := otlpHeaders[key]
		Expect(actualValue).To(Equal(expectedValue))
	}

	resourceAttributesEnvVar := FindEnvVarByName(envVars, util.OtelResourceAttributesEnvVarName)
	Expect(resourceAttributesEnvVar).NotTo(BeNil())
	Expect(resourceAttributesEnvVar.Value).To(
		HavePrefix("service.namespace=dash0-operator,service.name=dash0-operator-collector,service.version="),
	)

	if expectations.exportIsDash0 {
		verifyDash0SelfMonitoringEnvVars(envVars, expectations)
	}
}

func parseEndpoint(envVars []corev1.EnvVar) string {
	otelExporterOtlpEndpointEnvVarIdx := slices.IndexFunc(envVars, matchOtelExporterOtlpEndpointEnvVar)
	if otelExporterOtlpEndpointEnvVarIdx < 0 {
		return ""
	}
	otelExporterOtlpEndpointEnvVar := envVars[otelExporterOtlpEndpointEnvVarIdx]
	if otelExporterOtlpEndpointEnvVar.Value == "" && otelExporterOtlpEndpointEnvVar.ValueFrom != nil {
		Fail("retrieving the endpoint from OTEL_EXPORTER_OTLP_ENDPOINT with a ValueFrom source is not supported")
	} else if otelExporterOtlpEndpointEnvVar.Value == "" {
		Fail("there is an OTEL_EXPORTER_OTLP_ENDPOINT env var but it has no value")
	}
	return otelExporterOtlpEndpointEnvVar.Value
}

func parseHeadersFromEnvVar(envVars []corev1.EnvVar) map[string]string {
	otelExporterOtlpHeadersEnvVarValue := ""
	headers := map[string]string{}
	if otelExporterOtlpHeadersEnvVarIdx :=
		slices.IndexFunc(envVars, matchOtelExporterOtlpHeadersEnvVar); otelExporterOtlpHeadersEnvVarIdx >= 0 {
		otelExporterOtlpHeadersEnvVarValue = envVars[otelExporterOtlpHeadersEnvVarIdx].Value
		keyValuePairs := strings.SplitSeq(otelExporterOtlpHeadersEnvVarValue, ",")
		for keyValuePair := range keyValuePairs {
			parts := strings.Split(keyValuePair, "=")
			if len(parts) == 2 {
				headers[parts[0]] = parts[1]
			}
		}
	}

	return headers
}

func verifyDash0SelfMonitoringEnvVars(
	containerEnvVars []corev1.EnvVar,
	expectations collectorSelfMonitoringExpectations,
) {
	// we always put the auth token as the first env var since it is referenced later in the OTLP header env var
	authTokenEnvVar := containerEnvVars[0]
	Expect(authTokenEnvVar.Name).To(Equal(selfmonitoringapiaccess.CollectorSelfMonitoringAuthTokenEnvVarName))
	if expectations.authTokenValue != "" {
		Expect(authTokenEnvVar.ValueFrom).To(BeNil())
		Expect(authTokenEnvVar.Value).To(Equal(expectations.authTokenValue))
	} else if expectations.secretRefName != "" && expectations.secretRefKey != "" {
		Expect(authTokenEnvVar.Value).To(BeEmpty())
		valueFrom := authTokenEnvVar.ValueFrom
		Expect(valueFrom).NotTo(BeNil())
		secretKeyRef := valueFrom.SecretKeyRef
		Expect(secretKeyRef).NotTo(BeNil())
		Expect(secretKeyRef.LocalObjectReference.Name).To(Equal(expectations.secretRefName))
		Expect(secretKeyRef.Key).To(Equal(expectations.secretRefKey))
	} else {
		Fail("auth token expectations cannot be verified")
	}
}

func matchOtelExporterOtlpProtocolEnvVar(e corev1.EnvVar) bool {
	return e.Name == otelExporterOtlpProtocolEnvVarName
}

func matchOtelExporterOtlpEndpointEnvVar(e corev1.EnvVar) bool {
	return e.Name == otelExporterOtlpEndpointEnvVarName
}

func matchOtelExporterOtlpHeadersEnvVar(e corev1.EnvVar) bool {
	return e.Name == otelExporterOtlpHeadersEnvVarName
}

func verifyAbsentSelfMonitoringSettings(collectorDaemonSet *appsv1.DaemonSet) {
	for _, container := range collectorDaemonSet.Spec.Template.Spec.Containers {
		verifyAbsentSelfMonitoringEnvVarsForContainer(&container)
	}
}

func verifyAbsentSelfMonitoringEnvVarsForContainer(container *corev1.Container) {
	envVars := container.Env
	Expect(parseEndpoint(envVars)).To(BeEmpty())
	var protocol string
	otelExporterOtlpProtocolEnvVarIdx := slices.IndexFunc(envVars, matchOtelExporterOtlpProtocolEnvVar)
	if otelExporterOtlpProtocolEnvVarIdx >= 0 {
		protocol = envVars[otelExporterOtlpProtocolEnvVarIdx].Value
	}
	Expect(protocol).To(BeEmpty())
	Expect(parseHeadersFromEnvVar(envVars)).To(BeEmpty())
}

func kubeletVersion(minor int) cluster.KubernetesVersionInfo {
	return cluster.KubernetesVersionInfo{Version: cluster.KubernetesVersion{Major: 1, Minor: minor}, Detected: true}
}
