// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package scresources

import (
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

const (
	testOperatorVersion  = "v1.2.3"
	testOtlpGrpcHostPort = int32(40317)
)

var (
	testSelfMonitoring = edgeProxySelfMonitoring{otlpGrpcHostPort: testOtlpGrpcHostPort}

	minimalSignalControl = &dash0v1alpha1.Dash0SignalControl{
		Spec: dash0v1alpha1.Dash0SignalControlSpec{},
	}

	operatorConfigWithDash0Export = &dash0v1alpha1.Dash0OperatorConfiguration{
		Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
			Export: &dash0common.Export{
				Dash0: &dash0common.Dash0Configuration{
					Endpoint: "ingress.dash0.com:4317",
					Authorization: dash0common.Authorization{
						Token: ptr("auth-token"),
					},
				},
			},
		},
	}
)

var _ = Describe("Edge Proxy deployment self-monitoring env vars", func() {
	It("injects OTel exporter env vars when self-monitoring is enabled (default, nil)", func() {
		opConfig := operatorConfigWithDash0Export.DeepCopy()
		opConfig.Spec.SelfMonitoring.Enabled = nil

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, opConfig,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		container := dep.Spec.Template.Spec.Containers[0]
		expectSelfMonitoringEnvVarsPresent(container, testOperatorVersion, 40317)
	})

	It("injects OTel exporter env vars when self-monitoring is explicitly enabled", func() {
		opConfig := operatorConfigWithDash0Export.DeepCopy()
		opConfig.Spec.SelfMonitoring.Enabled = ptr(true)

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, opConfig,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		container := dep.Spec.Template.Spec.Containers[0]
		expectSelfMonitoringEnvVarsPresent(container, testOperatorVersion, 40317)
	})

	It("injects OTel exporter env vars pointing at a custom OTLP gRPC host port", func() {
		opConfig := operatorConfigWithDash0Export.DeepCopy()
		opConfig.Spec.SelfMonitoring.Enabled = ptr(true)

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, opConfig,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion,
			edgeProxySelfMonitoring{otlpGrpcHostPort: 4317}, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		container := dep.Spec.Template.Spec.Containers[0]
		expectSelfMonitoringEnvVarsPresent(container, testOperatorVersion, 4317)
	})

	It("does not inject OTel exporter env vars when self-monitoring is explicitly disabled", func() {
		opConfig := operatorConfigWithDash0Export.DeepCopy()
		opConfig.Spec.SelfMonitoring.Enabled = ptr(false)

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, opConfig,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		container := dep.Spec.Template.Spec.Containers[0]
		expectSelfMonitoringEnvVarsAbsent(container)
	})

	It("does not inject OTel exporter env vars when operator config is nil", func() {
		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, nil,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		container := dep.Spec.Template.Spec.Containers[0]
		expectSelfMonitoringEnvVarsAbsent(container)
	})

	Describe("in SCE-only mode", func() {
		assembleWithDirectExportOnPlatform := func(
			selfMonitoringConfiguration selfmonitoringapiaccess.SelfMonitoringConfiguration,
			isGkeAutopilot bool,
		) corev1.Container {
			dep := assembleEdgeProxyDeployment(
				OperatorNamespace, "test-prefix", minimalSignalControl, operatorConfigWithDash0Export,
				"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion,
				edgeProxySelfMonitoring{
					otlpGrpcHostPort: testOtlpGrpcHostPort,
					directExport:     &selfMonitoringConfiguration,
				},
				util.ExtraConfig{}, isGkeAutopilot, false, logd.Discard(),
			)
			return dep.Spec.Template.Spec.Containers[0]
		}
		assembleWithDirectExport := func(
			selfMonitoringConfiguration selfmonitoringapiaccess.SelfMonitoringConfiguration,
		) corev1.Container {
			return assembleWithDirectExportOnPlatform(selfMonitoringConfiguration, false)
		}
		dash0SelfMonitoringConfiguration := selfmonitoringapiaccess.SelfMonitoringConfiguration{
			SelfMonitoringEnabled: true,
			Export: dash0common.Export{
				Dash0: &dash0common.Dash0Configuration{
					Endpoint: "ingress.dash0.com:4317",
					Authorization: dash0common.Authorization{
						Token: ptr("self-monitoring-token"),
					},
				},
			},
		}

		It("sends self-monitoring telemetry directly to a Dash0 export", func() {
			container := assembleWithDirectExport(dash0SelfMonitoringConfiguration)

			envByName := map[string]corev1.EnvVar{}
			for _, e := range container.Env {
				envByName[e.Name] = e
			}
			Expect(envByName).ToNot(HaveKey("DASH0_NODE_IP"))
			Expect(envByName["OTEL_EXPORTER_OTLP_ENDPOINT"].Value).To(Equal("https://ingress.dash0.com:4317"))
			Expect(envByName["OTEL_EXPORTER_OTLP_PROTOCOL"].Value).To(Equal("grpc"))
			Expect(envByName["OTEL_EXPORTER_OTLP_HEADERS"].Value).To(
				ContainSubstring("Bearer $(SELF_MONITORING_AUTH_TOKEN)"))
			Expect(envByName["SELF_MONITORING_AUTH_TOKEN"].Value).To(Equal("self-monitoring-token"))
			Expect(envByName["OTEL_RESOURCE_ATTRIBUTES"].Value).To(Equal(
				"service.namespace=dash0-operator,service.name=edge-proxy,service.version=" + testOperatorVersion,
			))
		})

		It("does not send self-monitoring telemetry for a non-Dash0 export", func() {
			container := assembleWithDirectExport(selfmonitoringapiaccess.SelfMonitoringConfiguration{
				SelfMonitoringEnabled: true,
				Export: dash0common.Export{
					Grpc: &dash0common.GrpcConfiguration{
						Endpoint: "otel-collector.example.com:4317",
					},
				},
			})
			expectSelfMonitoringEnvVarsAbsent(container)
		})

		It("does not send self-monitoring telemetry when self-monitoring is disabled", func() {
			container := assembleWithDirectExport(selfmonitoringapiaccess.SelfMonitoringConfiguration{
				SelfMonitoringEnabled: false,
			})
			expectSelfMonitoringEnvVarsAbsent(container)
		})

		It("sends self-monitoring telemetry directly to a Dash0 export on GKE Autopilot", func() {
			container := assembleWithDirectExportOnPlatform(dash0SelfMonitoringConfiguration, true)

			envByName := map[string]corev1.EnvVar{}
			for _, e := range container.Env {
				envByName[e.Name] = e
			}
			Expect(envByName["OTEL_EXPORTER_OTLP_ENDPOINT"].Value).To(Equal("https://ingress.dash0.com:4317"))
			Expect(envByName["SELF_MONITORING_AUTH_TOKEN"].Value).To(Equal("self-monitoring-token"))
		})
	})
})

func expectSelfMonitoringEnvVarsPresent(container corev1.Container, operatorVersion string, expectedOtlpGrpcHostPort int32) {
	envByName := map[string]corev1.EnvVar{}
	for _, e := range container.Env {
		envByName[e.Name] = e
	}

	Expect(envByName).To(HaveKey("DASH0_NODE_IP"))
	Expect(envByName["DASH0_NODE_IP"].ValueFrom).ToNot(BeNil())
	Expect(envByName["DASH0_NODE_IP"].ValueFrom.FieldRef.FieldPath).To(Equal("status.hostIP"))

	Expect(envByName).To(HaveKey("OTEL_EXPORTER_OTLP_ENDPOINT"))
	Expect(envByName["OTEL_EXPORTER_OTLP_ENDPOINT"].Value).To(Equal(
		fmt.Sprintf("http://$(DASH0_NODE_IP):%d", expectedOtlpGrpcHostPort),
	))

	Expect(envByName).To(HaveKey("OTEL_EXPORTER_OTLP_PROTOCOL"))
	Expect(envByName["OTEL_EXPORTER_OTLP_PROTOCOL"].Value).To(Equal("grpc"))

	Expect(envByName).To(HaveKey("OTEL_RESOURCE_ATTRIBUTES"))
	Expect(envByName["OTEL_RESOURCE_ATTRIBUTES"].Value).To(Equal(
		"service.namespace=dash0-operator,service.name=edge-proxy,service.version=" + operatorVersion,
	))
}

var _ = Describe("Edge Proxy deployment pprof", func() {
	findPortByName := func(container corev1.Container, name string) *corev1.ContainerPort {
		for i := range container.Ports {
			if container.Ports[i].Name == name {
				return &container.Ports[i]
			}
		}
		return nil
	}

	It("keeps the pprof/internal admin server disabled by default", func() {
		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, operatorConfigWithDash0Export,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		container := dep.Spec.Template.Spec.Containers[0]
		listenAddressInternal := FindEnvVarByName(container.Env, "LISTENADDRESSINTERNAL")
		Expect(listenAddressInternal).NotTo(BeNil())
		Expect(listenAddressInternal.Value).To(BeEmpty())
		Expect(findPortByName(container, "internal")).To(BeNil())
	})

	It("enables the pprof/internal admin server on loopback when opted in", func() {
		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, operatorConfigWithDash0Export,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring,
			util.ExtraConfig{EdgeProxyEnablePprof: true}, false, false, logd.Discard(),
		)

		container := dep.Spec.Template.Spec.Containers[0]
		listenAddressInternal := FindEnvVarByName(container.Env, "LISTENADDRESSINTERNAL")
		Expect(listenAddressInternal).NotTo(BeNil())
		Expect(listenAddressInternal.Value).To(Equal("127.0.0.1:8012"))
		internalPort := findPortByName(container, "internal")
		Expect(internalPort).NotTo(BeNil())
		Expect(internalPort.ContainerPort).To(Equal(int32(8012)))
	})
})

var _ = Describe("Edge Proxy deployment scheduling and resources", func() {
	It("renders container resources, GOMEMLIMIT, tolerations, and node affinity from extraConfig", func() {
		extraConfig := util.ExtraConfig{
			EdgeProxyContainerResources: util.ResourceRequirementsWithGoMemLimit{
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("250m"),
					corev1.ResourceMemory: resource.MustParse("256Mi"),
				},
				GoMemLimit: "200MiB",
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("100m"),
					corev1.ResourceMemory: resource.MustParse("128Mi"),
				},
			},
			EdgeProxyTolerations: []corev1.Toleration{
				{
					Key:      "edge-proxy-key",
					Operator: corev1.TolerationOpEqual,
					Value:    "edge-proxy-value",
					Effect:   corev1.TaintEffectNoSchedule,
				},
			},
			EdgeProxyNodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "dash0.com/enable",
									Operator: corev1.NodeSelectorOpNotIn,
									Values:   []string{"false"},
								},
							},
						},
					},
				},
			},
		}

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, operatorConfigWithDash0Export,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, extraConfig, false, false, logd.Discard(),
		)

		podSpec := dep.Spec.Template.Spec
		container := podSpec.Containers[0]

		Expect(container.Resources.Limits.Cpu().String()).To(Equal("250m"))
		Expect(container.Resources.Limits.Memory().String()).To(Equal("256Mi"))
		Expect(container.Resources.Requests.Cpu().String()).To(Equal("100m"))
		Expect(container.Resources.Requests.Memory().String()).To(Equal("128Mi"))
		Expect(container.Env).To(ContainElement(MatchEnvVar(util.EnvVarGoMemLimit, "200MiB")))

		Expect(podSpec.Tolerations).To(HaveLen(1))
		Expect(podSpec.Tolerations[0].Key).To(Equal("edge-proxy-key"))
		Expect(podSpec.Tolerations[0].Operator).To(Equal(corev1.TolerationOpEqual))
		Expect(podSpec.Tolerations[0].Value).To(Equal("edge-proxy-value"))
		Expect(podSpec.Tolerations[0].Effect).To(Equal(corev1.TaintEffectNoSchedule))

		Expect(podSpec.Affinity).ToNot(BeNil())
		Expect(podSpec.Affinity.NodeAffinity).To(Equal(extraConfig.EdgeProxyNodeAffinity))
	})

	It("leaves Affinity unset when EdgeProxyNodeAffinity is nil", func() {
		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, operatorConfigWithDash0Export,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		Expect(dep.Spec.Template.Spec.Affinity).To(BeNil())
		Expect(dep.Spec.Template.Spec.Tolerations).To(BeEmpty())
	})

	It("renders the configured replica count from extraConfig", func() {
		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, operatorConfigWithDash0Export,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion,
			testSelfMonitoring, util.ExtraConfig{EdgeProxyReplicas: 3}, false, false, logd.Discard(),
		)

		Expect(dep.Spec.Replicas).ToNot(BeNil())
		Expect(*dep.Spec.Replicas).To(Equal(int32(3)))
	})
})

var _ = Describe("Edge Proxy deployment GKE Autopilot allowlist label", func() {
	It("adds the matching-allowlist label to the pod template on GKE Autopilot", func() {
		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, operatorConfigWithDash0Export,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, true, false, logd.Discard(),
		)

		value, ok := dep.Spec.Template.Labels[gkeAutopilotAllowlistLabelKey]
		Expect(ok).To(BeTrue())
		Expect(value).To(Equal(gkeAutopilotAllowlistLabelEdgeProxyValue))
	})

	It("does not add the matching-allowlist label when not on GKE Autopilot", func() {
		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, operatorConfigWithDash0Export,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		_, ok := dep.Spec.Template.Labels[gkeAutopilotAllowlistLabelKey]
		Expect(ok).To(BeFalse())
	})
})

var _ = Describe("Edge Proxy tail-sampling gating", func() {
	envNames := func(container corev1.Container) map[string]corev1.EnvVar {
		m := map[string]corev1.EnvVar{}
		for _, e := range container.Env {
			m[e.Name] = e
		}
		return m
	}

	It("runs the proxy settings-only when sampling is disabled and an API endpoint is available", func() {
		opConfig := operatorConfigWithDash0Export.DeepCopy()
		opConfig.Spec.Export.Dash0.ApiEndpoint = "https://api.dash0.com"
		sc := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Sampling: dash0v1alpha1.SamplingConfig{Enabled: ptr(false)},
			},
		}

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", sc, opConfig,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		env := envNames(dep.Spec.Template.Spec.Containers[0])
		Expect(env).To(HaveKey("UPSTREAM_TAILSAMPLING_ENABLED"))
		Expect(env["UPSTREAM_TAILSAMPLING_ENABLED"].Value).To(Equal("false"))
		Expect(env).ToNot(HaveKey("UPSTREAM_ADDRESS"))
		Expect(env).To(HaveKey("UPSTREAM_EDGESETTINGS_ENABLED"))
	})

	It("derives the API endpoint from the Dash0 export, not from dash0Api", func() {
		opConfig := operatorConfigWithDash0Export.DeepCopy()
		opConfig.Spec.Dash0Api = []dash0common.Dash0ApiConfiguration{
			{Endpoint: "https://api.other-region.dash0.com", Authorization: dash0common.Authorization{Token: ptr("other")}},
		}
		sc := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Sampling: dash0v1alpha1.SamplingConfig{Enabled: ptr(false)},
			},
		}

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", sc, opConfig,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		env := envNames(dep.Spec.Template.Spec.Containers[0])
		Expect(env).To(HaveKey("UPSTREAM_TAILSAMPLING_ENABLED"))
		Expect(env["UPSTREAM_TAILSAMPLING_ENABLED"].Value).To(Equal("false"))
		Expect(env).To(HaveKey("UPSTREAM_EDGESETTINGS_ENABLED"))
		Expect(env["UPSTREAM_EDGESETTINGS_ADDRESS"].Value).To(Equal("https://api.dash0.com"))
	})

	It("keeps tail sampling on when sampling is enabled", func() {
		opConfig := operatorConfigWithDash0Export.DeepCopy()
		opConfig.Spec.Export.Dash0.ApiEndpoint = "https://api.dash0.com"

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, opConfig,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		env := envNames(dep.Spec.Template.Spec.Containers[0])
		Expect(env).To(HaveKey("UPSTREAM_ADDRESS"))
		Expect(env).ToNot(HaveKey("UPSTREAM_TAILSAMPLING_ENABLED"))
	})

	It("keeps tail sampling on when sampling is disabled but no API endpoint is available", func() {
		opConfig := operatorConfigWithDash0Export.DeepCopy()
		opConfig.Spec.Export.Dash0.Endpoint = "otlp-proxy.example.com:4317"
		sc := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Sampling: dash0v1alpha1.SamplingConfig{Enabled: ptr(false)},
			},
		}

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", sc, opConfig,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		env := envNames(dep.Spec.Template.Spec.Containers[0])
		Expect(env).To(HaveKey("UPSTREAM_ADDRESS"))
		Expect(env).ToNot(HaveKey("UPSTREAM_TAILSAMPLING_ENABLED"))
	})
})

var _ = Describe("Edge Proxy log-pattern polling", func() {
	envNames := func(container corev1.Container) map[string]corev1.EnvVar {
		m := map[string]corev1.EnvVar{}
		for _, e := range container.Env {
			m[e.Name] = e
		}
		return m
	}

	It("enables log-pattern polling on the edge-settings upstream when log enrichment is enabled", func() {
		opConfig := operatorConfigWithDash0Export.DeepCopy()
		opConfig.Spec.Export.Dash0.ApiEndpoint = "https://api.dash0.com"
		sc := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				LogEnrichment: dash0v1alpha1.LogEnrichmentConfig{
					Enabled:                ptr(true),
					PatternRefreshInterval: &metav1.Duration{Duration: 30 * time.Second},
				},
			},
		}

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", sc, opConfig,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		env := envNames(dep.Spec.Template.Spec.Containers[0])
		Expect(env["UPSTREAM_EDGESETTINGS_LOGPATTERNS_ENABLED"].Value).To(Equal("true"))
		Expect(env["UPSTREAM_EDGESETTINGS_LOGPATTERNS_REFRESHINTERVAL"].Value).To(Equal("30s"))
	})

	It("omits the refresh interval env var when only enablement is set", func() {
		opConfig := operatorConfigWithDash0Export.DeepCopy()
		opConfig.Spec.Export.Dash0.ApiEndpoint = "https://api.dash0.com"
		sc := &dash0v1alpha1.Dash0SignalControl{
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				LogEnrichment: dash0v1alpha1.LogEnrichmentConfig{Enabled: ptr(true)},
			},
		}

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", sc, opConfig,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		env := envNames(dep.Spec.Template.Spec.Containers[0])
		Expect(env).To(HaveKey("UPSTREAM_EDGESETTINGS_LOGPATTERNS_ENABLED"))
		Expect(env).ToNot(HaveKey("UPSTREAM_EDGESETTINGS_LOGPATTERNS_REFRESHINTERVAL"))
	})

	It("does not set log-pattern env vars when log enrichment is disabled", func() {
		opConfig := operatorConfigWithDash0Export.DeepCopy()
		opConfig.Spec.Export.Dash0.ApiEndpoint = "https://api.dash0.com"

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, opConfig,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)

		env := envNames(dep.Spec.Template.Spec.Containers[0])
		Expect(env).To(HaveKey("UPSTREAM_EDGESETTINGS_ENABLED"))
		Expect(env).ToNot(HaveKey("UPSTREAM_EDGESETTINGS_LOGPATTERNS_ENABLED"))
		Expect(env).ToNot(HaveKey("UPSTREAM_EDGESETTINGS_LOGPATTERNS_REFRESHINTERVAL"))
	})
})

var _ = Describe("Edge Proxy deployment labels and annotations", func() {
	It("merges labels, annotations, pod labels, and pod annotations from extraConfig", func() {
		extraConfig := util.ExtraConfig{
			EdgeProxyLabels:         map[string]string{"team": "obs"},
			EdgeProxyAnnotations:    map[string]string{"ann/key": "v1"},
			EdgeProxyPodLabels:      map[string]string{"pod-label": "pv"},
			EdgeProxyPodAnnotations: map[string]string{"pod-ann/key": "pa"},
		}

		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, operatorConfigWithDash0Export,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, extraConfig, false, false, logd.Discard(),
		)

		Expect(dep.Labels).To(HaveKeyWithValue("team", "obs"))
		Expect(dep.Labels).To(HaveKeyWithValue(util.AppKubernetesIoNameLabel, edgeProxyComponentName))
		Expect(dep.Annotations).To(HaveKeyWithValue("ann/key", "v1"))

		tmpl := dep.Spec.Template.ObjectMeta
		Expect(tmpl.Labels).To(HaveKeyWithValue("pod-label", "pv"))
		Expect(tmpl.Labels).To(HaveKeyWithValue(util.AppKubernetesIoComponentLabel, edgeProxyComponentName))
		Expect(tmpl.Annotations).To(HaveKeyWithValue("pod-ann/key", "pa"))
	})
})

var _ = Describe("Edge Proxy pod security context", func() {
	It("pins the pod-level runAsUser and runAsGroup when not on OpenShift", func() {
		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, nil,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, false, logd.Discard(),
		)
		sc := dep.Spec.Template.Spec.SecurityContext
		Expect(sc).ToNot(BeNil())
		Expect(*sc.RunAsNonRoot).To(BeTrue())
		Expect(*sc.RunAsUser).To(Equal(int64(10001)))
		Expect(*sc.RunAsGroup).To(Equal(int64(10001)))
	})

	It("omits the pod-level runAsUser on OpenShift so the SCC can assign an in-range UID, but pins runAsGroup", func() {
		dep := assembleEdgeProxyDeployment(
			OperatorNamespace, "test-prefix", minimalSignalControl, nil,
			"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring, util.ExtraConfig{}, false, true, logd.Discard(),
		)
		sc := dep.Spec.Template.Spec.SecurityContext
		Expect(sc).ToNot(BeNil())
		Expect(*sc.RunAsNonRoot).To(BeTrue())
		Expect(sc.RunAsUser).To(BeNil())
		Expect(*sc.RunAsGroup).To(Equal(int64(10001)))
	})
})

func expectSelfMonitoringEnvVarsAbsent(container corev1.Container) {
	envByName := map[string]corev1.EnvVar{}
	for _, e := range container.Env {
		envByName[e.Name] = e
	}
	Expect(envByName).ToNot(HaveKey("DASH0_NODE_IP"))
	Expect(envByName).ToNot(HaveKey("OTEL_EXPORTER_OTLP_ENDPOINT"))
	Expect(envByName).ToNot(HaveKey("OTEL_EXPORTER_OTLP_PROTOCOL"))
	Expect(envByName).ToNot(HaveKey("OTEL_RESOURCE_ATTRIBUTES"))
}

func ptr[T any](v T) *T { return &v }

var _ = Describe("Edge Proxy service zone-aware routing", func() {
	DescribeTable("sets spec.trafficDistribution according to the Kubernetes version",
		func(versionInfo cluster.KubernetesVersionInfo, expected *string) {
			desiredState := assembleDesiredState(
				OperatorNamespace, "test-prefix", minimalSignalControl, operatorConfigWithDash0Export,
				"edge-proxy:latest", corev1.PullIfNotPresent, testOperatorVersion, testSelfMonitoring,
				versionInfo, util.ExtraConfig{}, false, false, false, logd.Discard(),
			)
			service := edgeProxyServiceFrom(desiredState)
			Expect(service).ToNot(BeNil())
			if expected == nil {
				Expect(service.Spec.TrafficDistribution).To(BeNil())
			} else {
				Expect(service.Spec.TrafficDistribution).ToNot(BeNil())
				Expect(*service.Spec.TrafficDistribution).To(Equal(*expected))
			}
		},
		Entry("omitted on 1.29",
			cluster.KubernetesVersionInfo{Version: cluster.KubernetesVersion{Major: 1, Minor: 29}, Detected: true}, nil),
		Entry("omitted on 1.30",
			cluster.KubernetesVersionInfo{Version: cluster.KubernetesVersion{Major: 1, Minor: 30}, Detected: true}, nil),
		Entry("set on 1.31",
			cluster.KubernetesVersionInfo{Version: cluster.KubernetesVersion{Major: 1, Minor: 31}, Detected: true},
			ptr("PreferClose")),
		Entry("set on 1.34",
			cluster.KubernetesVersionInfo{Version: cluster.KubernetesVersion{Major: 1, Minor: 34}, Detected: true},
			ptr("PreferClose")),
		Entry("omitted when the version is unknown", cluster.KubernetesVersionInfo{}, nil),
	)

	It("omits spec.trafficDistribution on the service assembled for deletion", func() {
		desiredState := assembleDesiredStateForDelete(OperatorNamespace, "test-prefix", logd.Discard())
		service := edgeProxyServiceFrom(desiredState)
		Expect(service).ToNot(BeNil())
		Expect(service.Spec.TrafficDistribution).To(BeNil())
	})
})

func edgeProxyServiceFrom(objs []clientObject) *corev1.Service {
	for _, o := range objs {
		if service, ok := o.object.(*corev1.Service); ok {
			return service
		}
	}
	return nil
}
