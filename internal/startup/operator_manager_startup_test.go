// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package startup

import (
	"os"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	crzap "sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/dash0hq/dash0-operator/internal/util"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var _ = Describe("operator manager startup", func() {
	var mgr ctrl.Manager

	BeforeEach(func() {
		var err error
		mgr, err = ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme.Scheme})
		Expect(err).NotTo(HaveOccurred())
		Expect(mgr).NotTo(BeNil())
	})

	Context("agent0 connector", func() {
		It("does not create the manager or register the controller when the agent0-connector feature is disabled", func() {
			envVars := environmentVariables{
				operatorNamespace:         OperatorNamespace,
				managedResourceNamePrefix: "dash0-operator-test",
				agent0ConnectorEnabled:    false,
			}
			agent0ConnectorManager, err := setupAgent0ConnectorManager(
				mgr,
				k8sClient,
				envVars,
				util.Images{},
				&appsv1.Deployment{},
				"cluster-uid",
				false,
				false,
				false,
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(agent0ConnectorManager).To(BeNil())
		})

		It("creates the manager and registers the controller when the agent0-connector feature is enabled", func() {
			envVars := environmentVariables{
				operatorNamespace:            OperatorNamespace,
				managedResourceNamePrefix:    "dash0-operator-test",
				agent0ConnectorEnabled:       true,
				agent0ConnectorServerAddress: "example.com:4317",
			}
			agent0ConnectorManager, err := setupAgent0ConnectorManager(
				mgr,
				k8sClient,
				envVars,
				util.Images{},
				&appsv1.Deployment{},
				"cluster-uid",
				false,
				false,
				false,
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(agent0ConnectorManager).NotTo(BeNil())
		})
	})

	Context("kubectl connector environment variables", func() {
		AfterEach(func() {
			for _, key := range []string{
				"DASH0_KUBECTL_CONNECTOR_ENABLED", "DASH0_AGENT0_CONNECTOR_ENABLED",
				"DASH0_KUBECTL_CONNECTOR_SERVER_ADDRESS", "DASH0_AGENT0_CONNECTOR_SERVER_ADDRESS",
			} {
				Expect(os.Unsetenv(key)).To(Succeed())
			}
		})

		It("reads the current name when the former name is not set", func() {
			Expect(os.Setenv("DASH0_KUBECTL_CONNECTOR_ENABLED", "true")).To(Succeed())
			names := newKubectlConnectorEnvVarNames()

			Expect(names.name(kubectlConnectorEnabledEnvVarName)).To(Equal("DASH0_KUBECTL_CONNECTOR_ENABLED"))
			Expect(names.legacyNamesInUse).To(BeEmpty())
		})

		It("reads the former name when it is set, also when the current name is set as well", func() {
			// The cluster service version of the OLM bundle sets DASH0_KUBECTL_CONNECTOR_ENABLED=false, a Subscription that
			// predates the rename sets DASH0_AGENT0_CONNECTOR_ENABLED=true.
			Expect(os.Setenv("DASH0_KUBECTL_CONNECTOR_ENABLED", "false")).To(Succeed())
			Expect(os.Setenv("DASH0_AGENT0_CONNECTOR_ENABLED", "true")).To(Succeed())
			Expect(os.Setenv("DASH0_AGENT0_CONNECTOR_SERVER_ADDRESS", "example.com:443")).To(Succeed())
			names := newKubectlConnectorEnvVarNames()

			Expect(readOptionalBoolFromEnvironmentVariable(names.name(kubectlConnectorEnabledEnvVarName), false)).To(BeTrue())
			Expect(os.Getenv(names.name(kubectlConnectorServerAddressEnvVarName))).To(Equal("example.com:443"))
			Expect(names.legacyNamesInUse).To(ConsistOf(
				"DASH0_AGENT0_CONNECTOR_ENABLED", "DASH0_AGENT0_CONNECTOR_SERVER_ADDRESS"))
		})
	})

	Context("logging", func() {
		DescribeTable("mirrors the resolved stdout log level onto the OTel bridge to Dash0",
			func(level zapcore.Level) {
				wrapper := setUpLogging(crzap.Level(zap.NewAtomicLevelAt(level)))
				bridge := wrapper.RootDelegatingZapCore

				// No delegate is set yet, so Enabled(lvl) reflects the buffering level: lvl >= dc.level.
				Expect(bridge.Enabled(level)).To(BeTrue())
				Expect(bridge.Enabled(level - 1)).To(BeFalse())
			},
			Entry("debug", zapcore.DebugLevel),
			Entry("info", zapcore.InfoLevel),
			Entry("warn", zapcore.WarnLevel),
			Entry("error", zapcore.ErrorLevel),
		)
	})

	Context("readKubeletStatsReceiverConfigFromEnv", func() {
		AfterEach(func() {
			for _, key := range []string{
				kubeletStatsAutoDetectEndpointEnvVarName,
				kubeletStatsEndpointEnvVarName,
				kubeletStatsAuthTypeEnvVarName,
				kubeletStatsInsecureSkipVerifyEnvVarName,
			} {
				Expect(os.Unsetenv(key)).To(Succeed())
			}
		})

		type readKubeletStatsEnvTest struct {
			env                map[string]string
			expectedAutoDetect bool
			expectedConfig     *util.KubeletStatsReceiverConfig
		}

		DescribeTable("derives the auto-detection flag and fixed config from the environment",
			func(t readKubeletStatsEnvTest) {
				for key, value := range t.env {
					Expect(os.Setenv(key, value)).To(Succeed())
				}

				autoDetect, config := readKubeletStatsReceiverConfigFromEnv()

				Expect(autoDetect).To(Equal(t.expectedAutoDetect))
				if t.expectedConfig == nil {
					Expect(config).To(BeNil())
				} else {
					Expect(config).To(Equal(t.expectedConfig))
				}
			},
			Entry("enables auto-detection when no env vars are set", readKubeletStatsEnvTest{
				env:                map[string]string{},
				expectedAutoDetect: true,
				expectedConfig:     nil,
			}),
			Entry(`keeps auto-detection enabled for the explicit flag "true"`, readKubeletStatsEnvTest{
				env:                map[string]string{kubeletStatsAutoDetectEndpointEnvVarName: "true"},
				expectedAutoDetect: true,
				expectedConfig:     nil,
			}),
			Entry(`keeps auto-detection enabled for any value other than "false"`, readKubeletStatsEnvTest{
				env:                map[string]string{kubeletStatsAutoDetectEndpointEnvVarName: "0"},
				expectedAutoDetect: true,
				expectedConfig:     nil,
			}),
			Entry(`disables auto-detection and reads the fixed config for "false"`, readKubeletStatsEnvTest{
				env: map[string]string{
					kubeletStatsAutoDetectEndpointEnvVarName: "false",
					kubeletStatsEndpointEnvVarName:           "https://${env:K8S_NODE_IP}:10250",
					kubeletStatsAuthTypeEnvVarName:           "serviceAccount",
					kubeletStatsInsecureSkipVerifyEnvVarName: "true",
				},
				expectedAutoDetect: false,
				expectedConfig: &util.KubeletStatsReceiverConfig{
					Enabled:            true,
					Endpoint:           "https://${env:K8S_NODE_IP}:10250",
					AuthType:           "serviceAccount",
					InsecureSkipVerify: true,
				},
			}),
			Entry("parses the auto-detection flag case-insensitively", readKubeletStatsEnvTest{
				env: map[string]string{
					kubeletStatsAutoDetectEndpointEnvVarName: "FALSE",
					kubeletStatsEndpointEnvVarName:           "http://${env:K8S_NODE_IP}:10255",
					kubeletStatsAuthTypeEnvVarName:           "none",
				},
				expectedAutoDetect: false,
				expectedConfig: &util.KubeletStatsReceiverConfig{
					Enabled:            true,
					Endpoint:           "http://${env:K8S_NODE_IP}:10255",
					AuthType:           "none",
					InsecureSkipVerify: false,
				},
			}),
			Entry("parses insecureSkipVerify case-insensitively", readKubeletStatsEnvTest{
				env: map[string]string{
					kubeletStatsAutoDetectEndpointEnvVarName: "false",
					kubeletStatsEndpointEnvVarName:           "https://${env:K8S_NODE_IP}:10250",
					kubeletStatsAuthTypeEnvVarName:           "serviceAccount",
					kubeletStatsInsecureSkipVerifyEnvVarName: "TRUE",
				},
				expectedAutoDetect: false,
				expectedConfig: &util.KubeletStatsReceiverConfig{
					Enabled:            true,
					Endpoint:           "https://${env:K8S_NODE_IP}:10250",
					AuthType:           "serviceAccount",
					InsecureSkipVerify: true,
				},
			}),
			Entry("defaults insecureSkipVerify to false when it is unset", readKubeletStatsEnvTest{
				env: map[string]string{
					kubeletStatsAutoDetectEndpointEnvVarName: "false",
					kubeletStatsEndpointEnvVarName:           "https://${env:K8S_NODE_IP}:10250",
					kubeletStatsAuthTypeEnvVarName:           "serviceAccount",
				},
				expectedAutoDetect: false,
				expectedConfig: &util.KubeletStatsReceiverConfig{
					Enabled:            true,
					Endpoint:           "https://${env:K8S_NODE_IP}:10250",
					AuthType:           "serviceAccount",
					InsecureSkipVerify: false,
				},
			}),
			// The function itself does not validate the endpoint; it returns a non-nil config with an empty endpoint and
			// relies on determineKubeletstatsReceiverEndpoint to disable the receiver in that case (see the tests in
			// otelcol_resources_test.go). This documents that boundary.
			Entry("returns a non-nil config with an empty endpoint when only the flag is set", readKubeletStatsEnvTest{
				env: map[string]string{
					kubeletStatsAutoDetectEndpointEnvVarName: "false",
				},
				expectedAutoDetect: false,
				expectedConfig: &util.KubeletStatsReceiverConfig{
					Enabled:            true,
					Endpoint:           "",
					AuthType:           "",
					InsecureSkipVerify: false,
				},
			}),
		)
	})

	Context("deriveImpliedCommandLineArguments", func() {
		DescribeTable("derives whether workload instrumentation is enabled", func(
			telemetryCollectionEnabled bool,
			instrumentationEnabled bool,
			expectedInstrumentationEnabled bool,
		) {
			cliArgs := &commandLineArguments{
				telemetryCollectionEnabled: telemetryCollectionEnabled,
				instrumentationEnabled:     instrumentationEnabled,
			}
			deriveImpliedCommandLineArguments(cliArgs)
			Expect(cliArgs.instrumentationEnabled).To(Equal(expectedInstrumentationEnabled))
		},
			Entry("telemetry collection and instrumentation enabled", true, true, true),
			Entry("instrumentation disabled", true, false, false),
			Entry("telemetry collection disabled", false, true, false),
			Entry("telemetry collection and instrumentation disabled", false, false, false),
		)
	})

	Context("resolveOperatorConfigurationProfilingEnabled", func() {
		const profilingEnvVarName = "DASH0_OPERATOR_CONFIGURATION_PROFILING_ENABLED"

		AfterEach(func() {
			Expect(os.Unsetenv(profilingEnvVarName)).To(Succeed())
		})

		DescribeTable("resolves the profiling setting of the operator configuration resource",
			func(args []string, envVarValue string, expected bool) {
				if envVarValue != "" {
					Expect(os.Setenv(profilingEnvVarName, envVarValue)).To(Succeed())
				}
				fs, cliArgs := freshOperatorFlagSet()
				Expect(fs.Parse(args)).To(Succeed())
				_, err := applyEnvironmentVariableDefaults(fs)
				Expect(err).NotTo(HaveOccurred())

				Expect(resolveOperatorConfigurationProfilingEnabled(
					fs,
					cliArgs.operatorConfigurationProfilingEnabled,
					cliArgs.operatorConfigurationEbpfProfilerEnabled,
				)).To(Equal(expected))
			},
			Entry("disabled when nothing is set", nil, "", false),
			Entry("enabled together with the eBPF profiler",
				[]string{"--operator-configuration-ebpf-profiler-enabled=true"}, "", true),
			Entry("explicit argument true without the eBPF profiler",
				[]string{"--operator-configuration-profiling-enabled=true"}, "", true),
			Entry("explicit argument false with the eBPF profiler", []string{
				"--operator-configuration-profiling-enabled=false",
				"--operator-configuration-ebpf-profiler-enabled=true",
			}, "", false),
			Entry("environment variable true without the eBPF profiler", nil, "true", true),
			Entry("environment variable false with the eBPF profiler",
				[]string{"--operator-configuration-ebpf-profiler-enabled=true"}, "false", false),
		)
	})
})

var _ = Describe("validateOtlpHostPorts", func() {
	It("accepts the default ports", func() {
		Expect(validateOtlpHostPorts(40317, 40318)).To(Succeed())
	})

	It("accepts the standard OTLP ports", func() {
		Expect(validateOtlpHostPorts(4317, 4318)).To(Succeed())
	})

	It("names the Helm value that is out of range", func() {
		Expect(validateOtlpHostPorts(70000, 40318)).To(
			MatchError("operator.collectors.otlpGrpcHostPort must be in the range 1-65535, but was 70000"))
		Expect(validateOtlpHostPorts(40317, 0)).To(
			MatchError("operator.collectors.otlpHttpHostPort must be in the range 1-65535, but was 0"))
	})

	It("names both Helm values when the ports are equal", func() {
		Expect(validateOtlpHostPorts(4317, 4317)).To(MatchError(
			"operator.collectors.otlpGrpcHostPort and operator.collectors.otlpHttpHostPort must be different, " +
				"both are set to 4317"))
	})

	DescribeTable("rejects invalid input",
		func(grpcPort int, httpPort int) {
			Expect(validateOtlpHostPorts(grpcPort, httpPort)).To(HaveOccurred())
		},
		Entry("grpc port is zero", 0, 40318),
		Entry("grpc port is negative", -1, 40318),
		Entry("grpc port is above the valid range", 65536, 40318),
		Entry("http port is zero", 40317, 0),
		Entry("http port is above the valid range", 40317, 65536),
		Entry("grpc and http ports are equal", 4317, 4317),
	)
})
