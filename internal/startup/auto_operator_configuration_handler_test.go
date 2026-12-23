// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package startup

import (
	"context"
	"encoding/json"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	"github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var (
	secretRef = SecretRef{
		Name: "test-secret",
		Key:  "test-key",
	}
	operatorConfigurationValuesWithToken = OperatorConfigurationValues{
		Endpoint: EndpointDash0Test,
		Token:    AuthorizationTokenTest,
	}
	operatorConfigurationValuesWithTokenAndTelemetryCollection = OperatorConfigurationValues{
		Endpoint:                   EndpointDash0Test,
		Token:                      AuthorizationTokenTest,
		TelemetryCollectionEnabled: true,
	}
	operatorConfigurationValuesWithSecretRef = OperatorConfigurationValues{
		Endpoint:  EndpointDash0Test,
		SecretRef: secretRef,
	}
)

var _ = Describe(
	"Create an operator configuration resource at startup", Ordered, func() {

		ctx := context.Background()
		logger := logd.FromContext(ctx)
		var readyCheckExecuter *ReadyCheckExecuter

		BeforeAll(
			func() {
				EnsureOperatorNamespaceExists(ctx, k8sClient)
			},
		)

		BeforeEach(
			func() {
				readyCheckExecuter = NewReadyCheckExecuter(
					k8sClient,
					OperatorNamespace,
					OperatorWebhookServiceName,
				)
				readyCheckExecuter.bypassWebhookCheck = true
			},
		)

		AfterEach(
			func() {
				DeleteAllOperatorConfigurationResources(ctx, k8sClient)
			},
		)

		Describe("waiting for the first create/update", func() {
			It("should report the first create/update as done once the resource has been created", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{},
				)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				// The resource is only created once this replica has become leader.
				Expect(handler.WaitForFirstCreateOrUpdate(ctx, 500*time.Millisecond)).To(BeFalse())

				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				Expect(handler.WaitForFirstCreateOrUpdate(ctx, 10*time.Second)).To(BeTrue())
				LoadOperatorConfigurationResourceByNameOrFail(ctx, k8sClient, Default, util.OperatorConfigurationAutoResourceName)
			})

			It("should report the first create/update as done if the validation fails", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Token: AuthorizationTokenTest,
					},
					util.ExtraConfig{},
				)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).To(HaveOccurred())
				Expect(handler.WaitForFirstCreateOrUpdate(ctx, time.Second)).To(BeTrue())
			})

			It("should report the first create/update as done if a manually created resource prevents it", func() {
				CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())
				Expect(handler.WaitForFirstCreateOrUpdate(ctx, 10*time.Second)).To(BeTrue())
			})
		})

		DescribeTable("should apply the Helm eBPF profiler opt-in", func(telemetryEnabled, profilingEnabled, profilerEnabled bool) {
			handler := NewAutoOperatorConfigurationResourceHandler(k8sClient, readyCheckExecuter,
				OperatorConfigurationValues{
					Endpoint: EndpointDash0Test, Token: AuthorizationTokenTest,
					TelemetryCollectionEnabled: telemetryEnabled, ProfilingEnabled: profilingEnabled,
					EbpfProfilerEnabled: profilerEnabled,
				}, util.ExtraConfig{})
			handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
			_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
			Expect(err).NotTo(HaveOccurred())
			Eventually(func(g Gomega) {
				var configuration v1alpha1.Dash0OperatorConfiguration
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName}, &configuration)).To(Succeed())
				g.Expect(configuration.Spec.Profiling.Enabled).To(HaveValue(Equal(telemetryEnabled && profilingEnabled)))
				if telemetryEnabled && profilerEnabled {
					g.Expect(configuration.Spec.Profiling.EbpfProfiler).NotTo(BeNil())
					g.Expect(configuration.Spec.Profiling.EbpfProfiler.Enabled).To(HaveValue(BeTrue()))
				} else {
					g.Expect(configuration.Spec.Profiling.EbpfProfiler).To(BeNil())
				}
			}, 5*time.Second, 100*time.Millisecond).Should(Succeed())
		},
			Entry("enables the profiler", true, true, true),
			Entry("remains opt-in", true, true, false),
			Entry("does not enable profiling or the profiler without telemetry collection", false, true, true),
			Entry("ignores disabled profiling without telemetry collection", false, false, true),
		)

		DescribeTable("should apply the Helm eBPF profiler PID namespace translation mode", func(mode string) {
			handler := NewAutoOperatorConfigurationResourceHandler(k8sClient, readyCheckExecuter,
				OperatorConfigurationValues{
					Endpoint: EndpointDash0Test, Token: AuthorizationTokenTest,
					TelemetryCollectionEnabled: true, ProfilingEnabled: true, EbpfProfilerEnabled: true,
					EbpfProfilerPIDNamespaceTranslationMode: mode,
				}, util.ExtraConfig{})
			handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
			_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
			Expect(err).NotTo(HaveOccurred())
			Eventually(func(g Gomega) {
				var configuration v1alpha1.Dash0OperatorConfiguration
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName}, &configuration)).To(Succeed())
				g.Expect(configuration.Spec.Profiling.EbpfProfiler).NotTo(BeNil())
				g.Expect(configuration.Spec.Profiling.EbpfProfiler.PIDNamespaceTranslationMode).To(Equal(mode))
			}, 5*time.Second, 100*time.Millisecond).Should(Succeed())
		},
			Entry("sets the mode", "auto"),
			Entry("leaves the mode unset", ""),
		)

		DescribeTable("should apply the Helm eBPF profiler OOM profiling setting", func(enabled bool) {
			handler := NewAutoOperatorConfigurationResourceHandler(k8sClient, readyCheckExecuter,
				OperatorConfigurationValues{
					Endpoint: EndpointDash0Test, Token: AuthorizationTokenTest,
					TelemetryCollectionEnabled: true, ProfilingEnabled: true, EbpfProfilerEnabled: true,
					EbpfProfilerEnableOOMProfiling: enabled,
				}, util.ExtraConfig{})
			handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
			_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
			Expect(err).NotTo(HaveOccurred())
			Eventually(func(g Gomega) {
				var configuration v1alpha1.Dash0OperatorConfiguration
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName}, &configuration)).To(Succeed())
				g.Expect(configuration.Spec.Profiling.EbpfProfiler).NotTo(BeNil())
				g.Expect(ptr.Deref(configuration.Spec.Profiling.EbpfProfiler.EnableOOMProfiling, false)).To(Equal(enabled))
			}, 5*time.Second, 100*time.Millisecond).Should(Succeed())
		},
			Entry("enables OOM profiling", true),
			Entry("leaves OOM profiling off by default", false),
		)

		It(
			"should fail validation if the eBPF profiler is enabled with profiling disabled", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Endpoint:                   EndpointDash0Test,
						Token:                      AuthorizationTokenTest,
						TelemetryCollectionEnabled: true,
						ProfilingEnabled:           false,
						EbpfProfilerEnabled:        true,
					},
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).To(
					MatchError(
						ContainSubstring(
							"--operator-configuration-ebpf-profiler-enabled (Helm value operator.ebpfProfilerEnabled) " +
								"cannot be combined with --operator-configuration-profiling-enabled=false",
						),
					),
				)
			},
		)

		It(
			"should fail validation if neither an endpoint nor exports have been provided", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Token: AuthorizationTokenTest,
					},
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).To(
					MatchError(
						ContainSubstring(
							"invalid operator configuration: the operator configuration resource is managed via Helm, but " +
								"neither --operator-configuration-endpoint (Helm value operator.dash0Export.endpoint), " +
								"--operator-configuration-api-endpoint (Helm value operator.dash0Export.apiEndpoint) nor " +
								"any export (Helm value operator.exports) has been provided",
						),
					),
				)
			},
		)

		It(
			"should fail validation if no token and no secret reference have been provided", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Endpoint: AuthorizationTokenTest,
					},
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).To(
					MatchError(
						ContainSubstring(
							"neither --operator-configuration-token nor --operator-configuration-secret-ref-name have " +
								"been provided",
						),
					),
				)
			},
		)

		It(
			"should fail validation if no token and no secret reference key have been provided", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Endpoint: AuthorizationTokenTest,
						SecretRef: SecretRef{
							Name: "test-secret",
						},
					},
					util.ExtraConfig{},
				)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).To(
					MatchError(
						ContainSubstring(
							"neither --operator-configuration-token nor --operator-configuration-secret-ref-key have " +
								"been provided",
						),
					),
				)
			},
		)

		It(
			"should create a new operator configuration resource with a token", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())

						g.Expect(operatorConfiguration.Annotations).To(HaveLen(3))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/sync-options"]).To(Equal("Prune=false"))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/compare-options"]).To(Equal("IgnoreExtraneous"))
						g.Expect(operatorConfiguration.Annotations[managedByHelmAnnotationKey]).To(
							Equal(
								"DO NOT EDIT THIS RESOURCE. This operator configuration resource is managed by the operator Helm " +
									"chart (Helm values operator.dash0Export.* and operator.exports), manual modifications to this " +
									"resource (i.e. via kubectl or k9s) will be overwritten when the operator manager is restarted " +
									"or the operator is updated to a new version. See " +
									"https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/" +
									"dash0-operator/docs/configuration.md#" +
									"notes-on-creating-the-operator-configuration-resource-via-helm.",
							),
						)

						spec := operatorConfiguration.Spec
						export := spec.Exports[0]
						g.Expect(export).ToNot(BeNil())
						dash0Export := export.Dash0
						g.Expect(dash0Export).ToNot(BeNil())
						g.Expect(export.Grpc).To(BeNil())
						g.Expect(export.Http).To(BeNil())
						g.Expect(dash0Export.Endpoint).To(Equal(EndpointDash0Test))
						g.Expect(dash0Export.Authorization.Token).ToNot(BeNil())
						g.Expect(*dash0Export.Authorization.Token).To(Equal(AuthorizationTokenTest))
						g.Expect(dash0Export.Authorization.SecretRef).To(BeNil())
						g.Expect(dash0Export.Authorization.SecretRef).To(BeNil())
						g.Expect(*spec.SelfMonitoring.Enabled).To(BeFalse())
						g.Expect(*spec.KubernetesInfrastructureMetricsCollection.Enabled).To(BeFalse())
						g.Expect(*spec.CollectPodLabelsAndAnnotations.Enabled).To(BeFalse())
						g.Expect(spec.ClusterName).To(BeEmpty())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should create a new operator configuration resource with a secret reference", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithSecretRef,
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())

						g.Expect(operatorConfiguration.Annotations).To(HaveLen(3))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/sync-options"]).To(Equal("Prune=false"))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/compare-options"]).To(Equal("IgnoreExtraneous"))

						export := operatorConfiguration.Spec.Exports[0]
						g.Expect(export).ToNot(BeNil())
						dash0Export := export.Dash0
						g.Expect(dash0Export).ToNot(BeNil())
						g.Expect(export.Grpc).To(BeNil())
						g.Expect(export.Http).To(BeNil())
						g.Expect(dash0Export.Endpoint).To(Equal(EndpointDash0Test))
						g.Expect(dash0Export.Authorization.Token).To(BeNil())
						g.Expect(dash0Export.Authorization.SecretRef).ToNot(BeNil())
						g.Expect(dash0Export.Authorization.SecretRef.Name).To(Equal("test-secret"))
						g.Expect(dash0Export.Authorization.SecretRef.Key).To(Equal("test-key"))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should wait for the replica to become leader", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{},
				)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				// The handler should not be able to proceed if we do not notify it about getting elected as leader.
				Consistently(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).To(MatchError("dash0operatorconfigurations.operator.dash0.com \"dash0-operator-configuration-auto-resource\" not found"))
					}, 500*time.Millisecond, 100*time.Millisecond,
				).Should(Succeed())

				// now make this replica the leader, which should allow the handler to proceed
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should wait for the webhook service endpoint ready check", func() {
				readyCheckExecuter.bypassWebhookCheck = false
				// The handler never stops waiting for the webhook service on its own, so it needs to be stopped explicitly.
				handlerCtx, stopHandler := context.WithCancel(ctx)
				DeferCleanup(stopHandler)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(handlerCtx, logger)
				Expect(err).ToNot(HaveOccurred())

				// The handler should not be able to proceed if we do not skip the webhook
				// check (we never start the ready check executer in the test).
				Consistently(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).To(MatchError("dash0operatorconfigurations.operator.dash0.com \"dash0-operator-configuration-auto-resource\" not found"))
					}, 500*time.Millisecond, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should set the API endpoint", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Endpoint:    EndpointDash0Test,
						Token:       AuthorizationTokenTest,
						ApiEndpoint: ApiEndpointTest,
					},
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())

						g.Expect(operatorConfiguration.Annotations).To(HaveLen(3))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/sync-options"]).To(Equal("Prune=false"))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/compare-options"]).To(Equal("IgnoreExtraneous"))

						export := operatorConfiguration.Spec.Exports[0]
						g.Expect(export).ToNot(BeNil())
						dash0Export := export.Dash0
						g.Expect(dash0Export).ToNot(BeNil())
						g.Expect(dash0Export.ApiEndpoint).To(BeEmpty())
						g.Expect(operatorConfiguration.Spec.Dash0Api).To(HaveLen(1))
						dash0Api := operatorConfiguration.Spec.Dash0Api[0]
						g.Expect(dash0Api.Endpoint).To(Equal(ApiEndpointTest))
						g.Expect(dash0Api.Dataset).To(BeEmpty())
						g.Expect(dash0Api.Authorization.Token).ToNot(BeNil())
						g.Expect(*dash0Api.Authorization.Token).To(Equal(AuthorizationTokenTest))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should create an operator configuration resource with only Dash0 API access", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						SecretRef:                  secretRef,
						ApiEndpoint:                ApiEndpointTest,
						Dataset:                    "custom",
						SelfMonitoringEnabled:      false,
						TelemetryCollectionEnabled: false,
					},
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.Spec.Exports).To(BeEmpty())
						g.Expect(operatorConfiguration.Spec.Dash0Api).To(HaveLen(1))
						dash0Api := operatorConfiguration.Spec.Dash0Api[0]
						g.Expect(dash0Api.Endpoint).To(Equal(ApiEndpointTest))
						g.Expect(dash0Api.Dataset).To(Equal("custom"))
						g.Expect(dash0Api.Authorization.Token).To(BeNil())
						g.Expect(dash0Api.Authorization.SecretRef).ToNot(BeNil())
						g.Expect(dash0Api.Authorization.SecretRef.Name).To(Equal("test-secret"))
						g.Expect(dash0Api.Authorization.SecretRef.Key).To(Equal("test-key"))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		DescribeTable(
			"should fail validation if telemetry collection or self-monitoring is enabled but there is no export",
			func(telemetryCollectionEnabled bool, selfMonitoringEnabled bool) {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Token:                      AuthorizationTokenTest,
						ApiEndpoint:                ApiEndpointTest,
						TelemetryCollectionEnabled: telemetryCollectionEnabled,
						SelfMonitoringEnabled:      selfMonitoringEnabled,
					},
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).To(
					MatchError(
						ContainSubstring(
							"invalid operator configuration: telemetry collection or self-monitoring is enabled, but " +
								"there is no export to send the telemetry to",
						),
					),
				)
			},
			Entry("telemetry collection enabled", true, false),
			Entry("self-monitoring enabled", false, true),
			Entry("both enabled", true, true),
		)

		It(
			"should set a custom dataset", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Endpoint: EndpointDash0Test,
						Token:    AuthorizationTokenTest,
						Dataset:  "custom",
					},
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())

						g.Expect(operatorConfiguration.Annotations).To(HaveLen(3))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/sync-options"]).To(Equal("Prune=false"))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/compare-options"]).To(Equal("IgnoreExtraneous"))

						export := operatorConfiguration.Spec.Exports[0]
						g.Expect(export).ToNot(BeNil())
						dash0Export := export.Dash0
						g.Expect(dash0Export).ToNot(BeNil())
						g.Expect(dash0Export.Dataset).To(Equal("custom"))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should set keepalive configuration", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Endpoint:                     EndpointDash0Test,
						Token:                        AuthorizationTokenTest,
						KeepaliveTime:                "30s",
						KeepaliveTimeout:             "10s",
						KeepalivePermitWithoutStream: true,
					},
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())

						export := operatorConfiguration.Spec.Exports[0]
						dash0Export := export.Dash0
						g.Expect(dash0Export).ToNot(BeNil())
						g.Expect(dash0Export.Keepalive).ToNot(BeNil())
						g.Expect(dash0Export.Keepalive.Time).ToNot(BeNil())
						g.Expect(*dash0Export.Keepalive.Time).To(Equal("30s"))
						g.Expect(dash0Export.Keepalive.Timeout).ToNot(BeNil())
						g.Expect(*dash0Export.Keepalive.Timeout).To(Equal("10s"))
						g.Expect(dash0Export.Keepalive.PermitWithoutStream).ToNot(BeNil())
						g.Expect(*dash0Export.Keepalive.PermitWithoutStream).To(BeTrue())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should not set keepalive when no keepalive values are provided", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())

						export := operatorConfiguration.Spec.Exports[0]
						dash0Export := export.Dash0
						g.Expect(dash0Export).ToNot(BeNil())
						g.Expect(dash0Export.Keepalive).To(BeNil())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should set partial keepalive configuration", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Endpoint:      EndpointDash0Test,
						Token:         AuthorizationTokenTest,
						KeepaliveTime: "60s",
					},
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())

						export := operatorConfiguration.Spec.Exports[0]
						dash0Export := export.Dash0
						g.Expect(dash0Export).ToNot(BeNil())
						g.Expect(dash0Export.Keepalive).ToNot(BeNil())
						g.Expect(dash0Export.Keepalive.Time).ToNot(BeNil())
						g.Expect(*dash0Export.Keepalive.Time).To(Equal("60s"))
						g.Expect(dash0Export.Keepalive.Timeout).To(BeNil())
						g.Expect(dash0Export.Keepalive.PermitWithoutStream).To(BeNil())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should set the cluster name", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Endpoint:    EndpointDash0Test,
						Token:       AuthorizationTokenTest,
						ClusterName: "cluster-name",
					},
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())

						g.Expect(operatorConfiguration.Annotations).To(HaveLen(3))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/sync-options"]).To(Equal("Prune=false"))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/compare-options"]).To(Equal("IgnoreExtraneous"))

						spec := operatorConfiguration.Spec
						export := spec.Exports[0]
						g.Expect(export).ToNot(BeNil())
						dash0Export := export.Dash0
						g.Expect(dash0Export).ToNot(BeNil())
						g.Expect(spec.ClusterName).To(Equal("cluster-name"))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should set telemetry-dependent settings to false when telemetryCollectionEnabled is false", func() {
				monitoringTemplateJSON := json.RawMessage(
					`{"spec":{"instrumentWorkloads":{"mode":"all"},"logCollection":{"enabled":true},` +
						`"eventCollection":{"enabled":false},"kubernetesObjectCollection":{"enabled":true},` +
						`"prometheusScraping":{"enabled":true},"filter":{"traces":{"span":["span filter"]}},` +
						`"transform":{"trace_statements":["truncate_all(span.attributes, 1024)"]}}}`,
				)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Endpoint:              EndpointDash0Test,
						Token:                 AuthorizationTokenTest,
						SelfMonitoringEnabled: true,
						KubernetesInfrastructureMetricsCollectionEnabled: true,
						KubernetesObjectCollectionEnabled:                true,
						CollectClusterScopedObjects:                      true,
						CollectPodLabelsAndAnnotationsEnabled:            true,
						CollectNamespaceLabelsAndAnnotationsEnabled:      true,
						CollectNodeLabelsAndAnnotationsEnabled:           true,
						PrometheusCrdSupportEnabled:                      true,
						ProfilingEnabled:                                 true,
						AutoMonitorNamespacesEnabled:                     true,
						TelemetryCollectionEnabled:                       false,
					},
					util.ExtraConfig{MonitoringTemplateRaw: &monitoringTemplateJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())

						spec := operatorConfiguration.Spec
						g.Expect(spec.SelfMonitoring.Enabled).ToNot(BeNil())
						g.Expect(*spec.SelfMonitoring.Enabled).To(BeTrue())
						g.Expect(spec.KubernetesInfrastructureMetricsCollection.Enabled).ToNot(BeNil())
						g.Expect(*spec.KubernetesInfrastructureMetricsCollection.Enabled).To(BeFalse())
						g.Expect(spec.KubernetesObjectCollection.Enabled).ToNot(BeNil())
						g.Expect(*spec.KubernetesObjectCollection.Enabled).To(BeFalse())
						// collectClusterScopedObjects is an opt-out that is inert while enabled=false, so it is not
						// forced off together with the telemetry-dependent settings.
						g.Expect(spec.KubernetesObjectCollection.CollectClusterScopedObjects).ToNot(BeNil())
						g.Expect(*spec.KubernetesObjectCollection.CollectClusterScopedObjects).To(BeTrue())
						g.Expect(spec.CollectPodLabelsAndAnnotations.Enabled).ToNot(BeNil())
						g.Expect(*spec.CollectPodLabelsAndAnnotations.Enabled).To(BeFalse())
						g.Expect(spec.CollectNamespaceLabelsAndAnnotations.Enabled).ToNot(BeNil())
						g.Expect(*spec.CollectNamespaceLabelsAndAnnotations.Enabled).To(BeFalse())
						g.Expect(spec.CollectNodeLabelsAndAnnotations.Enabled).ToNot(BeNil())
						g.Expect(*spec.CollectNodeLabelsAndAnnotations.Enabled).To(BeFalse())
						g.Expect(spec.PrometheusCrdSupport.Enabled).ToNot(BeNil())
						g.Expect(*spec.PrometheusCrdSupport.Enabled).To(BeFalse())
						g.Expect(spec.Profiling).ToNot(BeNil())
						g.Expect(spec.Profiling.Enabled).ToNot(BeNil())
						g.Expect(*spec.Profiling.Enabled).To(BeFalse())
						// Automatic namespace monitoring creates monitoring resources for synchronizing Dash0 API
						// resources, which works without telemetry collection.
						g.Expect(spec.AutoMonitorNamespaces.IsEnabled()).To(BeTrue())
						g.Expect(spec.TelemetryCollection.Enabled).ToNot(BeNil())
						g.Expect(*spec.TelemetryCollection.Enabled).To(BeFalse())
						g.Expect(spec.MonitoringTemplate).ToNot(BeNil())
						// Settings that conflict with disabled telemetry collection are removed, so that they get their
						// defaults for disabled telemetry collection when the template is applied; settings that do not
						// conflict are kept.
						templateSpec := spec.MonitoringTemplate.Spec
						g.Expect(templateSpec.InstrumentWorkloads.Mode).To(BeEmpty())
						g.Expect(templateSpec.LogCollection.Enabled).To(BeNil())
						g.Expect(templateSpec.EventCollection.Enabled).To(Equal(new(false)))
						g.Expect(templateSpec.KubernetesObjectCollection.Enabled).To(BeNil())
						g.Expect(templateSpec.PrometheusScraping.Enabled).To(BeNil())
						g.Expect(templateSpec.Filter).To(BeNil())
						g.Expect(templateSpec.Transform).To(BeNil())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should create a new operator configuration resource with a monitoring template", func() {
				monitoringTemplateJSON := json.RawMessage(`{"spec":{"instrumentWorkloads":{"mode":"none"}}}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{MonitoringTemplateRaw: &monitoringTemplateJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{
								Name: util.OperatorConfigurationAutoResourceName,
							}, &operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())

						monitoringTemplate := operatorConfiguration.Spec.MonitoringTemplate
						g.Expect(monitoringTemplate).ToNot(BeNil())
						g.Expect(monitoringTemplate.Spec.InstrumentWorkloads.Mode).To(BeEquivalentTo("none"))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should fail to create the resource if the monitoring template is invalid JSON", func() {
				invalid := json.RawMessage(`{not valid json}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{MonitoringTemplateRaw: &invalid},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).To(
					MatchError(
						ContainSubstring("invalid operator configuration: the monitoring template cannot be parsed"),
					),
				)
			},
		)

		It(
			"should update the existing resource when UpdateExtraConfig is called with a new monitoring template", func() {
				// Start without a monitoring template
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.Spec.MonitoringTemplate).To(BeNil())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				// Now call UpdateExtraConfig with a non-nil monitoring template.
				monitoringTemplateJSON := json.RawMessage(`{"spec":{"instrumentWorkloads":{"mode":"none"}}}`)
				handler.UpdateExtraConfig(ctx, util.ExtraConfig{MonitoringTemplateRaw: &monitoringTemplateJSON}, logger)

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						monitoringTemplate := operatorConfiguration.Spec.MonitoringTemplate
						g.Expect(monitoringTemplate).ToNot(BeNil())
						g.Expect(monitoringTemplate.Spec.InstrumentWorkloads.Mode).To(BeEquivalentTo("none"))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should update the existing resource when UpdateExtraConfig is called removing the monitoring template", func() {
				monitoringTemplateJSON := json.RawMessage(`{"spec":{"instrumentWorkloads":{"mode":"none"}}}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{MonitoringTemplateRaw: &monitoringTemplateJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.Spec.MonitoringTemplate).ToNot(BeNil())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				// Now call UpdateExtraConfig with a nil monitoring template (removing it)
				handler.UpdateExtraConfig(ctx, util.ExtraConfig{MonitoringTemplateRaw: nil}, logger)

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.Spec.MonitoringTemplate).To(BeNil())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should update the existing resource when UpdateExtraConfig is called with a changed monitoring template", func() {
				monitoringTemplateJSON := json.RawMessage(`{"spec":{"instrumentWorkloads":{"mode":"none"}}}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithTokenAndTelemetryCollection,
					util.ExtraConfig{MonitoringTemplateRaw: &monitoringTemplateJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.Spec.MonitoringTemplate).ToNot(BeNil())
						g.Expect(operatorConfiguration.Spec.MonitoringTemplate.Spec.InstrumentWorkloads.Mode).To(BeEquivalentTo("none"))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				// Now call UpdateExtraConfig with an updated monitoring template
				updatedMonitoringTemplateJSON := json.RawMessage(`{"spec":{"instrumentWorkloads":{"mode":"all"}}}`)
				handler.UpdateExtraConfig(ctx, util.ExtraConfig{MonitoringTemplateRaw: &updatedMonitoringTemplateJSON}, logger)

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						monitoringTemplate := operatorConfiguration.Spec.MonitoringTemplate
						g.Expect(monitoringTemplate).ToNot(BeNil())
						g.Expect(monitoringTemplate.Spec.InstrumentWorkloads.Mode).To(BeEquivalentTo("all"))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should not update the resource when UpdateExtraConfig is called with the same monitoring template", func() {
				monitoringTemplateJSON := json.RawMessage(`{"spec":{"instrumentWorkloads":{"mode":"none"}}}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{MonitoringTemplateRaw: &monitoringTemplateJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				var resourceVersionAfterCreate string
				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						resourceVersionAfterCreate = operatorConfiguration.ResourceVersion
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				// Call UpdateExtraConfig with the exact same content - should be a no-op
				sameMonitoringTemplateJSON := json.RawMessage(`{"spec":{"instrumentWorkloads":{"mode":"none"}}}`)
				handler.UpdateExtraConfig(ctx, util.ExtraConfig{MonitoringTemplateRaw: &sameMonitoringTemplateJSON}, logger)

				// The resource version should remain unchanged since no update was triggered
				Consistently(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.ResourceVersion).To(Equal(resourceVersionAfterCreate))
					}, 500*time.Millisecond, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should not update the resource when UpdateExtraConfig is called with both old and new monitoring templates being nil", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				var resourceVersionAfterCreate string
				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						resourceVersionAfterCreate = operatorConfiguration.ResourceVersion
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				// Call UpdateExtraConfig with nil monitoring template (both old and new are nil) - should be a no-op
				handler.UpdateExtraConfig(ctx, util.ExtraConfig{MonitoringTemplateRaw: nil}, logger)

				// The resource version should remain unchanged since no update was triggered
				Consistently(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.ResourceVersion).To(Equal(resourceVersionAfterCreate))
					}, 500*time.Millisecond, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should create a new operator configuration resource with cluster-wide filters and transformations",
			func() {
				filterJSON := json.RawMessage(
					`{"traces":{"span":["attributes[\"http.route\"] == \"/ready\""]}}`)
				transformJSON := json.RawMessage(
					`{"trace_statements":["truncate_all(span.attributes, 128)"]}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithTokenAndTelemetryCollection,
					util.ExtraConfig{FilterRaw: &filterJSON, TransformRaw: &transformJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						filter := operatorConfiguration.Spec.Filter
						g.Expect(filter).ToNot(BeNil())
						g.Expect(filter.Traces).ToNot(BeNil())
						g.Expect(filter.Traces.SpanFilter).To(
							ConsistOf(`attributes["http.route"] == "/ready"`))
						transform := operatorConfiguration.Spec.Transform
						g.Expect(transform).ToNot(BeNil())
						g.Expect(transform.Traces).To(HaveLen(1))
						g.Expect(string(transform.Traces[0])).To(
							Equal(`"truncate_all(span.attributes, 128)"`))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should keep log filters specified via log_record and the deprecated log_records",
			func() {
				filterJSON := json.RawMessage(
					`{"logs":{"log_record":["severity_number < SEVERITY_NUMBER_WARN"],` +
						`"log_records":["IsMatch(body, \".*password.*\")"]}}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithTokenAndTelemetryCollection,
					util.ExtraConfig{FilterRaw: &filterJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						filter := operatorConfiguration.Spec.Filter
						g.Expect(filter).ToNot(BeNil())
						g.Expect(filter.Logs).ToNot(BeNil())
						g.Expect(filter.Logs.LogRecordFilter).To(
							ConsistOf("severity_number < SEVERITY_NUMBER_WARN"))
						g.Expect(filter.Logs.DeprecatedLogRecordFilter).To(
							ConsistOf(`IsMatch(body, ".*password.*")`))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should drop cluster-wide filters and transformations if telemetry collection is disabled", func() {
				filterJSON := json.RawMessage(
					`{"traces":{"span":["attributes[\"http.route\"] == \"/ready\""]}}`)
				transformJSON := json.RawMessage(
					`{"trace_statements":["truncate_all(span.attributes, 128)"]}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{FilterRaw: &filterJSON, TransformRaw: &transformJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(*operatorConfiguration.Spec.TelemetryCollection.Enabled).To(BeFalse())
						g.Expect(operatorConfiguration.Spec.Filter).To(BeNil())
						g.Expect(operatorConfiguration.Spec.Transform).To(BeNil())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should fail to create the resource if the filter is invalid JSON", func() {
				invalid := json.RawMessage(`{not valid json}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithTokenAndTelemetryCollection,
					util.ExtraConfig{FilterRaw: &invalid},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).To(
					MatchError(
						ContainSubstring("invalid operator configuration: the filter cannot be parsed"),
					),
				)
			},
		)

		It(
			"should update the existing resource when UpdateExtraConfig is called with a changed filter", func() {
				filterJSON := json.RawMessage(
					`{"traces":{"span":["attributes[\"http.route\"] == \"/ready\""]}}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithTokenAndTelemetryCollection,
					util.ExtraConfig{FilterRaw: &filterJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.Spec.Filter).ToNot(BeNil())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				updatedFilterJSON := json.RawMessage(
					`{"traces":{"span":["attributes[\"http.route\"] == \"/metrics\""]}}`)
				handler.UpdateExtraConfig(ctx, util.ExtraConfig{FilterRaw: &updatedFilterJSON}, logger)

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						filter := operatorConfiguration.Spec.Filter
						g.Expect(filter).ToNot(BeNil())
						g.Expect(filter.Traces).ToNot(BeNil())
						g.Expect(filter.Traces.SpanFilter).To(
							ConsistOf(`attributes["http.route"] == "/metrics"`))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should not update the resource when UpdateExtraConfig is called with the same filter and transform", func() {
				filterJSON := json.RawMessage(
					`{"traces":{"span":["attributes[\"http.route\"] == \"/ready\""]}}`)
				transformJSON := json.RawMessage(
					`{"trace_statements":["truncate_all(span.attributes, 128)"]}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithTokenAndTelemetryCollection,
					util.ExtraConfig{FilterRaw: &filterJSON, TransformRaw: &transformJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				// Modify the resource directly, an unwanted update by the handler would revert this change.
				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.Spec.Filter).ToNot(BeNil())
						g.Expect(operatorConfiguration.Spec.Transform).ToNot(BeNil())
						operatorConfiguration.Spec.Filter = nil
						operatorConfiguration.Spec.Transform = nil
						g.Expect(k8sClient.Update(ctx, &operatorConfiguration)).To(Succeed())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				sameFilterJSON := json.RawMessage(
					`{"traces":{"span":["attributes[\"http.route\"] == \"/ready\""]}}`)
				sameTransformJSON := json.RawMessage(
					`{"trace_statements":["truncate_all(span.attributes, 128)"]}`)
				handler.UpdateExtraConfig(
					ctx,
					util.ExtraConfig{FilterRaw: &sameFilterJSON, TransformRaw: &sameTransformJSON},
					logger,
				)

				Consistently(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.Spec.Filter).To(BeNil())
						g.Expect(operatorConfiguration.Spec.Transform).To(BeNil())
					}, 1*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should create the resource with synthetics-worker instances and update them via UpdateExtraConfig",
			func() {
				instancesJSON := json.RawMessage(
					`[{"locationId":"install-local","authorization":{"secretRef":` +
						`{"name":"dash0-synthetics-worker-token","key":"token"}},"replicas":2}]`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{SyntheticsWorkerInstancesRaw: &instancesJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						instances := operatorConfiguration.Spec.SyntheticsWorker.Instances
						g.Expect(instances).To(HaveLen(1))
						g.Expect(instances[0].LocationID).To(Equal("install-local"))
						g.Expect(instances[0].Authorization).ToNot(BeNil())
						g.Expect(instances[0].Authorization.Token).To(BeNil())
						g.Expect(instances[0].Authorization.SecretRef).To(Equal(
							&dash0common.SecretRef{Name: "dash0-synthetics-worker-token", Key: "token"}))
						g.Expect(*instances[0].Replicas).To(Equal(int32(2)))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				updatedInstancesJSON := json.RawMessage(
					`[{"locationId":"install-local","authorization":{"token":"token-1"}},` +
						`{"locationId":"install-local-2","authorization":{"token":"token-2"}}]`)
				handler.UpdateExtraConfig(
					ctx,
					util.ExtraConfig{SyntheticsWorkerInstancesRaw: &updatedInstancesJSON},
					logger,
				)

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						instances := operatorConfiguration.Spec.SyntheticsWorker.Instances
						g.Expect(instances).To(HaveLen(2))
						g.Expect(instances[0].LocationID).To(Equal("install-local"))
						g.Expect(*instances[0].Authorization.Token).To(Equal("token-1"))
						g.Expect(instances[1].LocationID).To(Equal("install-local-2"))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				handler.UpdateExtraConfig(ctx, util.ExtraConfig{}, logger)

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.Spec.SyntheticsWorker.Instances).To(BeEmpty())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should create the resource with Kubernetes object collection custom resources and update them via "+
				"UpdateExtraConfig",
			func() {
				customResourcesJSON := json.RawMessage(
					`[{"group":"cert-manager.io","resource":"certificates","includeUpdates":true}]`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithTokenAndTelemetryCollection,
					util.ExtraConfig{KubernetesObjectCollectionCustomResourcesRaw: &customResourcesJSON},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.Spec.KubernetesObjectCollection.CustomResources).To(Equal(
							[]v1alpha1.KubernetesObjectCollectionCustomResource{{
								Group:          "cert-manager.io",
								Resource:       "certificates",
								IncludeUpdates: new(true),
							}}))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				handler.UpdateExtraConfig(ctx, util.ExtraConfig{}, logger)

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						err := k8sClient.Get(
							ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
							&operatorConfiguration,
						)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(operatorConfiguration.Spec.KubernetesObjectCollection.CustomResources).To(BeEmpty())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It("should create the resource with config map data collection", func() {
			values := operatorConfigurationValuesWithTokenAndTelemetryCollection
			values.CollectConfigMapData = true
			handler := NewAutoOperatorConfigurationResourceHandler(
				k8sClient,
				readyCheckExecuter,
				values,
				util.ExtraConfig{},
			)
			handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
			_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
			Expect(err).ToNot(HaveOccurred())

			Eventually(
				func(g Gomega) {
					operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
					err := k8sClient.Get(
						ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
						&operatorConfiguration,
					)
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(operatorConfiguration.Spec.KubernetesObjectCollection.CollectConfigMapData).To(Equal(new(true)))
				}, 5*time.Second, 100*time.Millisecond,
			).Should(Succeed())
		})

		It(
			"should fail to create the resource if the Kubernetes object collection custom resources are invalid JSON",
			func() {
				invalid := json.RawMessage(`{"group":"not-a-list"}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{KubernetesObjectCollectionCustomResourcesRaw: &invalid},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).To(MatchError(ContainSubstring(
					"invalid operator configuration: the Kubernetes object collection custom resources cannot be parsed")))
			},
		)

		It(
			"should fail to create the resource if the synthetics-worker instances are invalid JSON", func() {
				invalid := json.RawMessage(`{"locationId":"not-a-list"}`)
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{SyntheticsWorkerInstancesRaw: &invalid},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).To(
					MatchError(
						ContainSubstring(
							"invalid operator configuration: the synthetics-worker instances cannot be parsed"),
					),
				)
			},
		)

		It(
			"should update the existing resource if there already is an auto-operator-configuration-resource", func() {
				handler1 := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Endpoint:              "endpoint-1.dash0.com:4317",
						Token:                 AuthorizationTokenTest,
						ApiEndpoint:           "https://api-1.dash0.com",
						Dataset:               "dataset-1",
						SelfMonitoringEnabled: false,
						KubernetesInfrastructureMetricsCollectionEnabled: true,
						CollectPodLabelsAndAnnotationsEnabled:            true,
						PrometheusCrdSupportEnabled:                      false,
						ProfilingEnabled:                                 false,
						TelemetryCollectionEnabled:                       true,
					},
					util.ExtraConfig{},
				)
				handler1.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler1.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						list := v1alpha1.Dash0OperatorConfigurationList{}
						g.Expect(k8sClient.List(ctx, &list)).To(Succeed())
						g.Expect(list.Items).To(HaveLen(1))
						operatorConfiguration := list.Items[0]
						g.Expect(operatorConfiguration.Name).To(Equal(util.OperatorConfigurationAutoResourceName))
						g.Expect(operatorConfiguration.Annotations).To(HaveLen(3))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/sync-options"]).To(Equal("Prune=false"))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/compare-options"]).To(Equal("IgnoreExtraneous"))

						export := operatorConfiguration.Spec.Exports[0]
						g.Expect(export).ToNot(BeNil())
						dash0Export := export.Dash0
						g.Expect(dash0Export).ToNot(BeNil())
						g.Expect(export.Grpc).To(BeNil())
						g.Expect(export.Http).To(BeNil())
						g.Expect(dash0Export.Endpoint).To(Equal("endpoint-1.dash0.com:4317"))
						g.Expect(dash0Export.Authorization.Token).ToNot(BeNil())
						g.Expect(*dash0Export.Authorization.Token).To(Equal(AuthorizationTokenTest))
						g.Expect(dash0Export.Authorization.SecretRef).To(BeNil())
						g.Expect(dash0Export.ApiEndpoint).To(BeEmpty())
						g.Expect(operatorConfiguration.Spec.Dash0Api).To(HaveLen(1))
						g.Expect(operatorConfiguration.Spec.Dash0Api[0].Endpoint).To(Equal("https://api-1.dash0.com"))
						g.Expect(operatorConfiguration.Spec.Dash0Api[0].Dataset).To(Equal("dataset-1"))
						g.Expect(dash0Export.Dataset).To(Equal("dataset-1"))
						g.Expect(*operatorConfiguration.Spec.SelfMonitoring.Enabled).To(BeFalse())
						g.Expect(*operatorConfiguration.Spec.KubernetesInfrastructureMetricsCollection.Enabled).To(BeTrue())
						g.Expect(*operatorConfiguration.Spec.CollectPodLabelsAndAnnotations.Enabled).To(BeTrue())
						g.Expect(*operatorConfiguration.Spec.PrometheusCrdSupport.Enabled).To(BeFalse())
						g.Expect(operatorConfiguration.Spec.Profiling).ToNot(BeNil())
						g.Expect(*operatorConfiguration.Spec.Profiling.Enabled).To(BeFalse())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				// Now simulate a new startup of the operator manager process with different operator-configuration-xxx flags
				handler2 := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{
						Endpoint:              "endpoint-2.dash0.com:4317",
						SecretRef:             secretRef,
						ApiEndpoint:           "https://api-2.dash0.com",
						Dataset:               "dataset-2",
						SelfMonitoringEnabled: true,
						KubernetesInfrastructureMetricsCollectionEnabled: false,
						CollectPodLabelsAndAnnotationsEnabled:            false,
						PrometheusCrdSupportEnabled:                      true,
						ProfilingEnabled:                                 true,
						TelemetryCollectionEnabled:                       true,
					},
					util.ExtraConfig{},
				)
				handler2.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err = handler2.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				// verify that there is _still_ only one resource, and that its settings have been updated.
				Eventually(
					func(g Gomega) {
						list := v1alpha1.Dash0OperatorConfigurationList{}
						g.Expect(k8sClient.List(ctx, &list)).To(Succeed())
						g.Expect(list.Items).To(HaveLen(1))
						operatorConfiguration := list.Items[0]
						g.Expect(operatorConfiguration.Name).To(Equal(util.OperatorConfigurationAutoResourceName))
						g.Expect(operatorConfiguration.Annotations).To(HaveLen(3))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/sync-options"]).To(Equal("Prune=false"))
						g.Expect(operatorConfiguration.Annotations["argocd.argoproj.io/compare-options"]).To(Equal("IgnoreExtraneous"))
						export := operatorConfiguration.Spec.Exports[0]
						g.Expect(export).ToNot(BeNil())
						dash0Export := export.Dash0
						g.Expect(dash0Export).ToNot(BeNil())
						g.Expect(export.Grpc).To(BeNil())
						g.Expect(export.Http).To(BeNil())
						g.Expect(dash0Export.Endpoint).To(Equal("endpoint-2.dash0.com:4317"))
						g.Expect(dash0Export.Authorization.Token).To(BeNil())
						g.Expect(dash0Export.Authorization.SecretRef).ToNot(BeNil())
						g.Expect(dash0Export.Authorization.SecretRef.Name).To(Equal("test-secret"))
						g.Expect(dash0Export.Authorization.SecretRef.Key).To(Equal("test-key"))
						g.Expect(dash0Export.ApiEndpoint).To(BeEmpty())
						g.Expect(operatorConfiguration.Spec.Dash0Api).To(HaveLen(1))
						g.Expect(operatorConfiguration.Spec.Dash0Api[0].Endpoint).To(Equal("https://api-2.dash0.com"))
						g.Expect(operatorConfiguration.Spec.Dash0Api[0].Dataset).To(Equal("dataset-2"))
						g.Expect(dash0Export.Dataset).To(Equal("dataset-2"))
						g.Expect(*operatorConfiguration.Spec.SelfMonitoring.Enabled).To(BeTrue())
						g.Expect(*operatorConfiguration.Spec.KubernetesInfrastructureMetricsCollection.Enabled).To(BeFalse())
						g.Expect(*operatorConfiguration.Spec.CollectPodLabelsAndAnnotations.Enabled).To(BeFalse())
						g.Expect(*operatorConfiguration.Spec.PrometheusCrdSupport.Enabled).To(BeTrue())
						g.Expect(operatorConfiguration.Spec.Profiling).ToNot(BeNil())
						g.Expect(*operatorConfiguration.Spec.Profiling.Enabled).To(BeTrue())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should create a new operator configuration resource with exports only", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{},
					util.ExtraConfig{Exports: []dash0common.Export{
						{
							Grpc: &dash0common.GrpcConfiguration{
								Endpoint: "otel-collector.other-namespace.svc.cluster.local:4317",
								Insecure: ptr.To(true),
								Headers: []dash0common.Header{{
									Name:  "x-tenant",
									Value: "tenant-1",
								}},
							},
						},
					}},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						g.Expect(
							k8sClient.Get(
								ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
								&operatorConfiguration,
							),
						).To(Succeed())

						exports := operatorConfiguration.Spec.Exports
						g.Expect(exports).To(HaveLen(1))
						g.Expect(exports[0].Dash0).To(BeNil())
						g.Expect(exports[0].Http).To(BeNil())
						grpcExport := exports[0].Grpc
						g.Expect(grpcExport).ToNot(BeNil())
						g.Expect(grpcExport.Endpoint).To(Equal("otel-collector.other-namespace.svc.cluster.local:4317"))
						g.Expect(*grpcExport.Insecure).To(BeTrue())
						g.Expect(grpcExport.Headers).To(HaveLen(1))
						g.Expect(grpcExport.Headers[0].Name).To(Equal("x-tenant"))
						g.Expect(grpcExport.Headers[0].Value).To(Equal("tenant-1"))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should put the Dash0 export first and default the encoding of an http export", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{Exports: []dash0common.Export{
						{Http: &dash0common.HttpConfiguration{Endpoint: "https://otlp.example.com"}},
						{Grpc: &dash0common.GrpcConfiguration{Endpoint: "otelcol:4317"}},
					}},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						g.Expect(
							k8sClient.Get(
								ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
								&operatorConfiguration,
							),
						).To(Succeed())

						exports := operatorConfiguration.Spec.Exports
						g.Expect(exports).To(HaveLen(3))
						g.Expect(exports[0].Dash0).ToNot(BeNil())
						g.Expect(exports[0].Dash0.Endpoint).To(Equal(EndpointDash0Test))
						g.Expect(exports[1].Http).ToNot(BeNil())
						g.Expect(exports[1].Http.Encoding).To(Equal(dash0common.Proto))
						g.Expect(exports[2].Grpc).ToNot(BeNil())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should convert the apiEndpoint of a Dash0 export from operator.exports into a dash0Api entry", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{},
					util.ExtraConfig{Exports: []dash0common.Export{
						{Grpc: &dash0common.GrpcConfiguration{Endpoint: "otelcol:4317"}},
						*Dash0ExportWithEndpointTokenAndCustomDatasetAndApiEndpoint(),
					}},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						g.Expect(
							k8sClient.Get(
								ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
								&operatorConfiguration,
							),
						).To(Succeed())

						exports := operatorConfiguration.Spec.Exports
						g.Expect(exports).To(HaveLen(2))
						g.Expect(exports[1].Dash0).ToNot(BeNil())
						g.Expect(exports[1].Dash0.Endpoint).To(Equal(EndpointDash0Test))
						g.Expect(exports[1].Dash0.ApiEndpoint).To(BeEmpty())
						g.Expect(operatorConfiguration.Spec.Dash0Api).To(HaveLen(1))
						dash0Api := operatorConfiguration.Spec.Dash0Api[0]
						g.Expect(dash0Api.Endpoint).To(Equal(ApiEndpointTest))
						g.Expect(dash0Api.Dataset).To(Equal(DatasetCustomTest))
						g.Expect(*dash0Api.Authorization.Token).To(Equal(AuthorizationTokenTest))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		DescribeTable(
			"should fail validation for an invalid export",
			func(export dash0common.Export, expectedErrorMessage string) {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					OperatorConfigurationValues{},
					util.ExtraConfig{Exports: []dash0common.Export{export}},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).To(MatchError(ContainSubstring(expectedErrorMessage)))
			},
			Entry(
				"no exporter at all",
				dash0common.Export{},
				"operator.exports[0] has none of dash0, grpc or http set",
			),
			Entry(
				"dash0 without endpoint",
				dash0common.Export{Dash0: &dash0common.Dash0Configuration{}},
				"operator.exports[0].dash0 has no endpoint",
			),
			Entry(
				"grpc without endpoint",
				dash0common.Export{Grpc: &dash0common.GrpcConfiguration{}},
				"operator.exports[0].grpc has no endpoint",
			),
			Entry(
				"http without endpoint",
				dash0common.Export{Http: &dash0common.HttpConfiguration{}},
				"operator.exports[0].http has no endpoint",
			),
		)

		It(
			"should update the existing resource when UpdateExtraConfig is called with new exports", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						g.Expect(
							k8sClient.Get(
								ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
								&operatorConfiguration,
							),
						).To(Succeed())
						g.Expect(operatorConfiguration.Spec.Exports).To(HaveLen(1))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				handler.UpdateExtraConfig(
					ctx,
					util.ExtraConfig{
						Exports: []dash0common.Export{
							{Grpc: &dash0common.GrpcConfiguration{Endpoint: "otelcol:4317"}},
						},
					},
					logger,
				)

				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						g.Expect(
							k8sClient.Get(
								ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
								&operatorConfiguration,
							),
						).To(Succeed())
						exports := operatorConfiguration.Spec.Exports
						g.Expect(exports).To(HaveLen(2))
						g.Expect(exports[0].Dash0).ToNot(BeNil())
						g.Expect(exports[1].Grpc).ToNot(BeNil())
						g.Expect(exports[1].Grpc.Endpoint).To(Equal("otelcol:4317"))
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"should not update the resource when UpdateExtraConfig is called with the same exports", func() {
				handler := NewAutoOperatorConfigurationResourceHandler(
					k8sClient,
					readyCheckExecuter,
					operatorConfigurationValuesWithToken,
					util.ExtraConfig{
						Exports: []dash0common.Export{
							{Grpc: &dash0common.GrpcConfiguration{Endpoint: "otelcol:4317"}},
						},
					},
				)
				handler.NotifyOperatorManagerJustBecameLeader(ctx, logger)
				_, err := handler.CreateOrUpdateOperatorConfigurationResource(ctx, logger)
				Expect(err).ToNot(HaveOccurred())

				// Modify the resource directly, an unwanted update by the handler would revert this change.
				Eventually(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						g.Expect(
							k8sClient.Get(
								ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
								&operatorConfiguration,
							),
						).To(Succeed())
						g.Expect(operatorConfiguration.Spec.Exports).To(HaveLen(2))
						operatorConfiguration.Spec.Exports = operatorConfiguration.Spec.Exports[:1]
						g.Expect(k8sClient.Update(ctx, &operatorConfiguration)).To(Succeed())
					}, 5*time.Second, 100*time.Millisecond,
				).Should(Succeed())

				handler.UpdateExtraConfig(
					ctx,
					util.ExtraConfig{
						Exports: []dash0common.Export{
							{Grpc: &dash0common.GrpcConfiguration{Endpoint: "otelcol:4317"}},
						},
					},
					logger,
				)

				Consistently(
					func(g Gomega) {
						operatorConfiguration := v1alpha1.Dash0OperatorConfiguration{}
						g.Expect(
							k8sClient.Get(
								ctx, types.NamespacedName{Name: util.OperatorConfigurationAutoResourceName},
								&operatorConfiguration,
							),
						).To(Succeed())
						exports := operatorConfiguration.Spec.Exports
						g.Expect(exports).To(HaveLen(1))
						g.Expect(exports[0].Dash0).ToNot(BeNil())
					}, 1*time.Second, 100*time.Millisecond,
				).Should(Succeed())
			},
		)
	},
)
