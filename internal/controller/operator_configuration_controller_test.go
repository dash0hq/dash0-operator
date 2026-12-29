// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/images/pkg/common"
	"github.com/dash0hq/dash0-operator/internal/collectors"
	"github.com/dash0hq/dash0-operator/internal/collectors/otelcolresources"
	"github.com/dash0hq/dash0-operator/internal/kubectlconnector"
	"github.com/dash0hq/dash0-operator/internal/kubectlconnector/kcresources"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/syntheticsworker"
	"github.com/dash0hq/dash0-operator/internal/syntheticsworker/swresources"
	"github.com/dash0hq/dash0-operator/internal/targetallocator"
	"github.com/dash0hq/dash0-operator/internal/targetallocator/taresources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	zaputil "github.com/dash0hq/dash0-operator/internal/util/zap"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

type ApiClientSetRemoveTestConfig struct {
	operatorConfigurationResourceSpec dash0v1alpha1.Dash0OperatorConfigurationSpec
	dataset                           string
	createSecret                      *corev1.Secret
	expectSetApiEndpointAndDataset    bool
	expectedApiConfigs                []ApiConfig
	expectRemoveApiEndpointAndDataset bool
}

type SelfMonitoringTestConfig struct {
	createExport          func() *dash0common.Export
	createSecret          *corev1.Secret
	selfMonitoringEnabled bool
	expectedSdkIsActive   bool
	expectHasConfig       bool
	expectedEndpoint      string
	expectedProtocol      string
	expectedHeaders       map[string]string
}

var _ = Describe(
	"The operation configuration resource controller", Ordered, func() {

		var (
			reconciler                                        *OperatorConfigurationReconciler
			createdObjectsOperatorConfigurationControllerTest []client.Object
			apiClient1                                        *DummyApiClient
			apiClient2                                        *DummyApiClient
			selfMonitoringMetricsClient1                      *DummySelfMonitoringMetricsClient
			selfMonitoringMetricsClient2                      *DummySelfMonitoringMetricsClient
		)

		ctx := context.Background()

		BeforeAll(
			func() {
				EnsureTestNamespaceExists(ctx, k8sClient)
				EnsureOperatorNamespaceExists(ctx, k8sClient)
			},
		)

		BeforeEach(
			func() {
				apiClient1 = &DummyApiClient{}
				apiClient2 = &DummyApiClient{}
				selfMonitoringMetricsClient1 = &DummySelfMonitoringMetricsClient{}
				selfMonitoringMetricsClient2 = &DummySelfMonitoringMetricsClient{}
			},
		)

		AfterEach(
			func() {
				for _, apiClient := range []*DummyApiClient{apiClient1, apiClient2} {
					apiClient.Reset()
				}
				for _, selfMonitoringMetricsClient := range []*DummySelfMonitoringMetricsClient{
					selfMonitoringMetricsClient1,
					selfMonitoringMetricsClient2,
				} {
					selfMonitoringMetricsClient.Reset()
				}
				createdObjectsOperatorConfigurationControllerTest = DeleteAllCreatedObjects(
					ctx,
					k8sClient,
					createdObjectsOperatorConfigurationControllerTest,
				)
			},
		)

		Describe(
			"updates all registered API and auth token clients", func() {
				AfterEach(
					func() {
						RemoveOperatorConfigurationResource(ctx, k8sClient)
					},
				)

				DescribeTable(
					"when setting or removing the API config or authorization", func(config ApiClientSetRemoveTestConfig) {
						if config.createSecret != nil {
							Expect(k8sClient.Create(ctx, config.createSecret)).To(Succeed())
							createdObjectsOperatorConfigurationControllerTest = append(
								createdObjectsOperatorConfigurationControllerTest,
								config.createSecret,
							)
						}

						reconciler, _ = createReconciler(apiClient1, apiClient2)
						operatorConfigurationResource := CreateOperatorConfigurationResourceWithSpec(
							ctx,
							k8sClient,
							config.operatorConfigurationResourceSpec,
						)

						expectedDataset := ""
						if config.dataset != "" {
							operatorConfigurationResource.Spec.Exports[0].Dash0.Dataset = config.dataset
							Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(Succeed())
							expectedDataset = config.dataset
						}

						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						verifyOperatorConfigurationResourceIsAvailable(ctx)

						for _, apiClient := range []*DummyApiClient{apiClient1, apiClient2} {
							if config.expectSetApiEndpointAndDataset {
								Expect(apiClient.setDefaultApiEndpointCalls).To(Equal(1))
								Expect(apiClient.removeDefaultApiEndpointCalls).To(Equal(0))
								Expect(apiClient.defaultApiConfigs).ToNot(BeNil())
								if config.expectedApiConfigs != nil {
									Expect(apiClient.defaultApiConfigs).To(HaveLen(len(config.expectedApiConfigs)))
								}
								for i, expectedApiConfig := range config.expectedApiConfigs {
									expectedEndpoint := expectedApiConfig.Endpoint
									if expectedEndpoint == "" {
										expectedEndpoint = ApiEndpointTest
									}
									expectedDs := expectedApiConfig.Dataset
									if expectedDs == "" {
										expectedDs = expectedDataset
									}
									Expect(apiClient.defaultApiConfigs[i].Endpoint).To(Equal(expectedEndpoint))
									Expect(apiClient.defaultApiConfigs[i].Dataset).To(Equal(expectedDs))
									Expect(apiClient.defaultApiConfigs[i].Token).To(Equal(expectedApiConfig.Token))
								}
							}
							if config.expectRemoveApiEndpointAndDataset {
								Expect(apiClient.setDefaultApiEndpointCalls).To(Equal(0))
								Expect(apiClient.removeDefaultApiEndpointCalls).To(Equal(1))
								Expect(apiClient.defaultApiConfigs).To(BeNil())
							}
						}
					},

					Entry(
						"no API endpoint, no Dash0 export", ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: OperatorConfigurationResourceWithoutExport,
							expectSetApiEndpointAndDataset:    false,
							expectRemoveApiEndpointAndDataset: true,
						},
					),
					Entry(
						"no API endpoint, Dash0 export with token", ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: OperatorConfigurationResourceDash0ExportWithoutApiEndpointWithToken,
							expectSetApiEndpointAndDataset:    false,
							expectRemoveApiEndpointAndDataset: true,
						},
					),
					Entry(
						"no API endpoint, Dash0 export with secret ref", ApiClientSetRemoveTestConfig{
							createSecret:                      DefaultSecret(),
							operatorConfigurationResourceSpec: OperatorConfigurationResourceDash0ExportWithoutApiEndpointWithSecretRef,
							expectSetApiEndpointAndDataset:    false,
							expectRemoveApiEndpointAndDataset: true,
						},
					),
					Entry(
						"API endpoint, Dash0 export with token", ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: OperatorConfigurationResourceDash0ExportWithApiEndpointWithToken,
							expectSetApiEndpointAndDataset:    true,
							expectRemoveApiEndpointAndDataset: false,
							expectedApiConfigs:                []ApiConfig{{Token: AuthorizationTokenTest}},
						},
					),
					Entry(
						"API endpoint, Dash0 export with secret ref", ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: OperatorConfigurationResourceDash0ExportWithApiEndpointWithSecretRef,
							createSecret:                      DefaultSecret(),
							expectSetApiEndpointAndDataset:    true,
							expectRemoveApiEndpointAndDataset: false,
							expectedApiConfigs:                []ApiConfig{{Token: AuthorizationTokenTestFromSecret}},
						},
					),
					Entry(
						"API endpoint, Dash0 export with token, custom dataset", ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: OperatorConfigurationResourceDash0ExportWithApiEndpointWithToken,
							dataset:                           "custom-dataset",
							expectSetApiEndpointAndDataset:    true,
							expectRemoveApiEndpointAndDataset: false,
							expectedApiConfigs:                []ApiConfig{{Token: AuthorizationTokenTest}},
						},
					),
					Entry(
						"API endpoint, Dash0 export with secret ref, custom dataset", ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: OperatorConfigurationResourceDash0ExportWithApiEndpointWithSecretRef,
							dataset:                           "custom-dataset",
							createSecret:                      DefaultSecret(),
							expectSetApiEndpointAndDataset:    true,
							expectRemoveApiEndpointAndDataset: false,
							expectedApiConfigs:                []ApiConfig{{Token: AuthorizationTokenTestFromSecret}},
						},
					),

					Entry(
						"multiple exports, first Dash0 with API endpoint and token, second gRPC", ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
								SelfMonitoring: dash0v1alpha1.SelfMonitoring{
									Enabled: new(false),
								},
								Exports: []dash0common.Export{
									{
										Dash0: &dash0common.Dash0Configuration{
											Endpoint:    EndpointDash0Test,
											ApiEndpoint: ApiEndpointTest,
											Authorization: dash0common.Authorization{
												Token: &AuthorizationTokenTest,
											},
										},
									},
									{
										Grpc: &dash0common.GrpcConfiguration{
											Endpoint: EndpointGrpcTest,
											Headers: []dash0common.Header{
												{
													Name:  "Key",
													Value: "Value",
												},
											},
										},
									},
								},
							},
							expectSetApiEndpointAndDataset:    true,
							expectRemoveApiEndpointAndDataset: false,
							expectedApiConfigs:                []ApiConfig{{Token: AuthorizationTokenTest}},
						},
					),

					Entry(
						"multiple exports, first Dash0 with API endpoint and secret ref, second Dash0 with token",
						ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
								SelfMonitoring: dash0v1alpha1.SelfMonitoring{
									Enabled: new(false),
								},
								Exports: []dash0common.Export{
									{
										Dash0: &dash0common.Dash0Configuration{
											Endpoint:    EndpointDash0Test,
											ApiEndpoint: ApiEndpointTest,
											Authorization: dash0common.Authorization{
												SecretRef: &SecretRefTest,
											},
										},
									},
									{
										Dash0: &dash0common.Dash0Configuration{
											Endpoint:    EndpointDash0TestAlternative,
											ApiEndpoint: ApiEndpointTestAlternative,
											Authorization: dash0common.Authorization{
												Token: &AuthorizationTokenTestAlternative,
											},
										},
									},
								},
							},
							createSecret:                      DefaultSecret(),
							expectSetApiEndpointAndDataset:    true,
							expectRemoveApiEndpointAndDataset: false,
							expectedApiConfigs: []ApiConfig{
								{Endpoint: ApiEndpointTest, Token: AuthorizationTokenTestFromSecret},
								{Endpoint: ApiEndpointTestAlternative, Token: AuthorizationTokenTestAlternative},
							},
						},
					),

					Entry(
						"multiple exports, neither Dash0 export has API endpoint", ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
								SelfMonitoring: dash0v1alpha1.SelfMonitoring{
									Enabled: new(false),
								},
								Exports: []dash0common.Export{
									{
										Dash0: &dash0common.Dash0Configuration{
											Endpoint: EndpointDash0Test,
											Authorization: dash0common.Authorization{
												Token: &AuthorizationTokenTest,
											},
										},
									},
									{
										Dash0: &dash0common.Dash0Configuration{
											Endpoint: EndpointDash0TestAlternative,
											Authorization: dash0common.Authorization{
												Token: &AuthorizationTokenTestAlternative,
											},
										},
									},
								},
							},
							expectSetApiEndpointAndDataset:    false,
							expectRemoveApiEndpointAndDataset: true,
						},
					),

					Entry(
						"dash0Api with token, no export", ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
								SelfMonitoring: dash0v1alpha1.SelfMonitoring{
									Enabled: new(false),
								},
								Dash0Api: []dash0common.Dash0ApiConfiguration{
									{
										Endpoint: ApiEndpointTest,
										Dataset:  "api-dataset",
										Authorization: dash0common.Authorization{
											Token: &AuthorizationTokenTest,
										},
									},
								},
							},
							expectSetApiEndpointAndDataset:    true,
							expectRemoveApiEndpointAndDataset: false,
							expectedApiConfigs: []ApiConfig{
								{Endpoint: ApiEndpointTest, Dataset: "api-dataset", Token: AuthorizationTokenTest},
							},
						},
					),

					Entry(
						"dash0Api with secret ref and token, Dash0 export without API endpoint", ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
								SelfMonitoring: dash0v1alpha1.SelfMonitoring{
									Enabled: new(false),
								},
								Exports: []dash0common.Export{
									{
										Dash0: &dash0common.Dash0Configuration{
											Endpoint: EndpointDash0Test,
											Dataset:  "export-dataset",
											Authorization: dash0common.Authorization{
												Token: &AuthorizationTokenTest,
											},
										},
									},
								},
								Dash0Api: []dash0common.Dash0ApiConfiguration{
									{
										Endpoint: ApiEndpointTest,
										Authorization: dash0common.Authorization{
											SecretRef: &SecretRefTest,
										},
									},
									{
										Endpoint: ApiEndpointTestAlternative,
										Dataset:  "api-dataset",
										Authorization: dash0common.Authorization{
											Token: &AuthorizationTokenTestAlternative,
										},
									},
								},
							},
							createSecret:                      DefaultSecret(),
							expectSetApiEndpointAndDataset:    true,
							expectRemoveApiEndpointAndDataset: false,
							expectedApiConfigs: []ApiConfig{
								{Endpoint: ApiEndpointTest, Token: AuthorizationTokenTestFromSecret},
								{
									Endpoint: ApiEndpointTestAlternative,
									Dataset:  "api-dataset",
									Token:    AuthorizationTokenTestAlternative,
								},
							},
						},
					),

					Entry(
						"multiple exports, first gRPC, second Dash0 with API endpoint and token", ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
								SelfMonitoring: dash0v1alpha1.SelfMonitoring{
									Enabled: new(false),
								},
								Exports: []dash0common.Export{
									{
										Grpc: &dash0common.GrpcConfiguration{
											Endpoint: EndpointGrpcTest,
											Headers: []dash0common.Header{
												{
													Name:  "Key",
													Value: "Value",
												},
											},
										},
									},
									{
										Dash0: &dash0common.Dash0Configuration{
											Endpoint:    EndpointDash0TestAlternative,
											ApiEndpoint: ApiEndpointTestAlternative,
											Authorization: dash0common.Authorization{
												Token: &AuthorizationTokenTestAlternative,
											},
										},
									},
								},
							},
							expectSetApiEndpointAndDataset:    true,
							expectRemoveApiEndpointAndDataset: false,
							expectedApiConfigs: []ApiConfig{
								{
									Endpoint: ApiEndpointTestAlternative,
									Token:    AuthorizationTokenTestAlternative,
								},
							},
						},
					),

					Entry(
						"multiple exports, first has non-existing secret, second has token",
						ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
								SelfMonitoring: dash0v1alpha1.SelfMonitoring{
									Enabled: new(false),
								},
								Exports: []dash0common.Export{
									{
										Dash0: &dash0common.Dash0Configuration{
											Endpoint:    EndpointDash0Test,
											ApiEndpoint: ApiEndpointTest,
											Authorization: dash0common.Authorization{
												SecretRef: &SecretRefTest, // secret NOT created
											},
										},
									},
									{
										Dash0: &dash0common.Dash0Configuration{
											Endpoint:    EndpointDash0TestAlternative,
											ApiEndpoint: ApiEndpointTestAlternative,
											Authorization: dash0common.Authorization{
												Token: &AuthorizationTokenTestAlternative,
											},
										},
									},
								},
							},
							// no createSecret — first export's secret ref cannot be resolved
							expectSetApiEndpointAndDataset:    true,
							expectRemoveApiEndpointAndDataset: false,
							expectedApiConfigs: []ApiConfig{
								{Endpoint: ApiEndpointTestAlternative, Token: AuthorizationTokenTestAlternative},
							},
						},
					),

					Entry(
						"multiple exports, all have non-existing secrets — all removed",
						ApiClientSetRemoveTestConfig{
							operatorConfigurationResourceSpec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
								SelfMonitoring: dash0v1alpha1.SelfMonitoring{
									Enabled: new(false),
								},
								Exports: []dash0common.Export{
									{
										Dash0: &dash0common.Dash0Configuration{
											Endpoint:    EndpointDash0Test,
											ApiEndpoint: ApiEndpointTest,
											Authorization: dash0common.Authorization{
												SecretRef: &SecretRefTest,
											},
										},
									},
									{
										Dash0: &dash0common.Dash0Configuration{
											Endpoint:    EndpointDash0TestAlternative,
											ApiEndpoint: ApiEndpointTestAlternative,
											Authorization: dash0common.Authorization{
												SecretRef: &SecretRefTest,
											},
										},
									},
								},
							},
							expectSetApiEndpointAndDataset:    false,
							expectRemoveApiEndpointAndDataset: true,
						},
					),
				)
			},
		)

		Describe(
			"when creating the operator configuration resource", func() {
				var (
					delegatingZapCoreWrapper *zaputil.DelegatingZapCoreWrapper
				)

				BeforeEach(
					func() {
						reconciler, delegatingZapCoreWrapper = createReconciler(apiClient1, apiClient2)
					},
				)

				AfterEach(
					func() {
						RemoveOperatorConfigurationResource(ctx, k8sClient)
					},
				)

				Describe(
					"when creating the collector resources", func() {

						It(
							"should add the collector resources", func() {
								CreateOperatorConfigurationResourceWithSpec(
									ctx,
									k8sClient,
									dash0v1alpha1.Dash0OperatorConfigurationSpec{
										Exports: Dash0ExportWithEndpointAndToken().ToExports(),
										SelfMonitoring: dash0v1alpha1.SelfMonitoring{
											Enabled: new(false),
										},
										ClusterName: ClusterNameTest,
									},
								)

								triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)

								VerifyCollectorResources(
									ctx,
									k8sClient,
									OperatorNamespace,
									EndpointDash0Test,
									AuthorizationDefaultEnvVar,
									AuthorizationTokenTest,
								)
							},
						)

						DescribeTable(
							"it starts the OTel SDK for self-monitoring in the operator manager deployment",
							func(config SelfMonitoringTestConfig) {
								if config.createSecret != nil {
									Expect(k8sClient.Create(ctx, config.createSecret)).To(Succeed())
									createdObjectsOperatorConfigurationControllerTest = append(
										createdObjectsOperatorConfigurationControllerTest,
										config.createSecret,
									)
								}

								CreateOperatorConfigurationResourceWithSpec(
									ctx,
									k8sClient,
									dash0v1alpha1.Dash0OperatorConfigurationSpec{
										Exports: config.createExport().ToExports(),
										SelfMonitoring: dash0v1alpha1.SelfMonitoring{
											Enabled: new(config.selfMonitoringEnabled),
										},
										ClusterName: ClusterNameTest,
									},
								)

								reconciler.oTelSdkStarter.WaitForOTelConfig(
									[]selfmonitoringapiaccess.SelfMonitoringMetricsClient{
										selfMonitoringMetricsClient1,
										selfMonitoringMetricsClient2,
									},
								)
								triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
								verifyOperatorConfigurationResourceIsAvailable(ctx)

								Eventually(
									func(g Gomega) {
										sdkIsActive, activeOTelSdkConfig :=
											reconciler.oTelSdkStarter.ForTestOnlyGetState()
										g.Expect(sdkIsActive).To(Equal(config.expectedSdkIsActive))
										if config.expectHasConfig {
											g.Expect(activeOTelSdkConfig).ToNot(BeNil())
											g.Expect(activeOTelSdkConfig.Endpoint).To(Equal(config.expectedEndpoint))
											g.Expect(activeOTelSdkConfig.Protocol).To(Equal(config.expectedProtocol))
											verifyOperatorManagerResourceAttributes(g, activeOTelSdkConfig)

											g.Expect(activeOTelSdkConfig.Headers).To(HaveLen(len(config.expectedHeaders)))
											for key, value := range config.expectedHeaders {
												g.Expect(activeOTelSdkConfig.Headers[key]).To(Equal(value))
											}

										} else {
											g.Expect(activeOTelSdkConfig).To(BeNil())
										}

										for _, smc := range []*DummySelfMonitoringMetricsClient{
											selfMonitoringMetricsClient1,
											selfMonitoringMetricsClient2,
										} {
											if config.expectedSdkIsActive {
												g.Expect(delegatingZapCoreWrapper.RootDelegatingZapCore.ForTestOnlyHasDelegate()).To(BeTrue())
												g.Expect(smc.InitializeSelfMonitoringMetricsCalls.Load()).To(Equal(int32(1)))
											} else {
												g.Expect(delegatingZapCoreWrapper.RootDelegatingZapCore.ForTestOnlyHasDelegate()).To(BeFalse())
												g.Expect(smc.InitializeSelfMonitoringMetricsCalls.Load()).To(Equal(int32(0)))
											}
										}
									}, 1*time.Second, pollingInterval,
								).Should(Succeed())
							},

							Entry(
								"without an export", SelfMonitoringTestConfig{
									createExport:          NoExport,
									selfMonitoringEnabled: false,
									expectedSdkIsActive:   false,
									expectHasConfig:       false,
								},
							),
							Entry(
								"with a Dash0 export with a token", SelfMonitoringTestConfig{
									createExport:          Dash0ExportWithEndpointAndToken,
									selfMonitoringEnabled: true,
									expectedSdkIsActive:   true,
									expectHasConfig:       true,
									expectedEndpoint:      EndpointDash0Test,
									expectedProtocol:      common.ProtocolGrpc,
									expectedHeaders: map[string]string{
										util.AuthorizationHeaderName: AuthorizationHeaderTest,
									},
								},
							),
							Entry(
								"with a Dash0 export with a token and a custom dataset", SelfMonitoringTestConfig{
									createExport:          Dash0ExportWithEndpointTokenAndCustomDataset,
									selfMonitoringEnabled: true,
									expectedSdkIsActive:   true,
									expectHasConfig:       true,
									expectedEndpoint:      EndpointDash0Test,
									expectedProtocol:      common.ProtocolGrpc,
									expectedHeaders: map[string]string{
										util.AuthorizationHeaderName: AuthorizationHeaderTest,
										util.Dash0DatasetHeaderName:  DatasetCustomTest,
									},
								},
							),
							Entry(
								"with a Dash0 export with a secret ref", SelfMonitoringTestConfig{
									createExport:          Dash0ExportWithEndpointAndSecretRef,
									createSecret:          DefaultSecret(),
									selfMonitoringEnabled: true,
									expectedSdkIsActive:   true,
									expectHasConfig:       true,
									expectedEndpoint:      EndpointDash0Test,
									expectedProtocol:      common.ProtocolGrpc,
									expectedHeaders: map[string]string{
										util.AuthorizationHeaderName: AuthorizationHeaderTestFromSecret,
									},
								},
							),
							Entry(
								"with a Grpc export", SelfMonitoringTestConfig{
									createExport:          GrpcExportTest,
									selfMonitoringEnabled: true,
									expectedSdkIsActive:   true,
									expectHasConfig:       true,
									expectedEndpoint:      EndpointGrpcWithProtocolTest,
									expectedProtocol:      common.ProtocolGrpc,
									expectedHeaders: map[string]string{
										"Key": "Value",
									},
								},
							),
							Entry(
								"with an HTTP export", SelfMonitoringTestConfig{
									createExport:          HttpExportTest,
									selfMonitoringEnabled: true,
									expectedSdkIsActive:   true,
									expectHasConfig:       true,
									expectedEndpoint:      EndpointHttpTest,
									expectedProtocol:      common.ProtocolHttpProtobuf,
									expectedHeaders: map[string]string{
										"Key": "Value",
									},
								},
							),
						)

						It(
							"starts the OTel SDK using the first Dash0 export when multiple exports are configured", func() {
								CreateOperatorConfigurationResourceWithSpec(
									ctx,
									k8sClient,
									dash0v1alpha1.Dash0OperatorConfigurationSpec{
										Exports: []dash0common.Export{
											{
												Dash0: &dash0common.Dash0Configuration{
													Endpoint: EndpointDash0Test,
													Authorization: dash0common.Authorization{
														Token: &AuthorizationTokenTest,
													},
												},
											},
											{
												Grpc: &dash0common.GrpcConfiguration{
													Endpoint: EndpointGrpcTest,
													Headers: []dash0common.Header{
														{
															Name:  "Key",
															Value: "Value",
														},
													},
												},
											},
										},
										SelfMonitoring: dash0v1alpha1.SelfMonitoring{
											Enabled: new(true),
										},
										ClusterName: ClusterNameTest,
									},
								)

								reconciler.oTelSdkStarter.WaitForOTelConfig(
									[]selfmonitoringapiaccess.SelfMonitoringMetricsClient{
										selfMonitoringMetricsClient1,
										selfMonitoringMetricsClient2,
									},
								)
								triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
								verifyOperatorConfigurationResourceIsAvailable(ctx)

								Eventually(
									func(g Gomega) {
										sdkIsActive, activeOTelSdkConfig :=
											reconciler.oTelSdkStarter.ForTestOnlyGetState()
										g.Expect(sdkIsActive).To(BeTrue())
										g.Expect(activeOTelSdkConfig).ToNot(BeNil())
										g.Expect(activeOTelSdkConfig.Endpoint).To(Equal(EndpointDash0Test))
										g.Expect(activeOTelSdkConfig.Protocol).To(Equal(common.ProtocolGrpc))
										verifyOperatorManagerResourceAttributes(g, activeOTelSdkConfig)
										g.Expect(activeOTelSdkConfig.Headers).To(HaveLen(1))
										g.Expect(activeOTelSdkConfig.Headers[util.AuthorizationHeaderName]).To(Equal(AuthorizationHeaderTest))
									}, 1*time.Second, pollingInterval,
								).Should(Succeed())
							},
						)

						It(
							"starts the OTel SDK using the first export when multiple Dash0 exports are configured", func() {
								CreateOperatorConfigurationResourceWithSpec(
									ctx,
									k8sClient,
									dash0v1alpha1.Dash0OperatorConfigurationSpec{
										Exports: []dash0common.Export{
											{
												Dash0: &dash0common.Dash0Configuration{
													Endpoint: EndpointDash0Test,
													Authorization: dash0common.Authorization{
														Token: &AuthorizationTokenTest,
													},
												},
											},
											{
												Dash0: &dash0common.Dash0Configuration{
													Endpoint: EndpointDash0TestAlternative,
													Authorization: dash0common.Authorization{
														Token: &AuthorizationTokenTestAlternative,
													},
													Dataset: DatasetCustomTest,
												},
											},
										},
										SelfMonitoring: dash0v1alpha1.SelfMonitoring{
											Enabled: new(true),
										},
										ClusterName: ClusterNameTest,
									},
								)

								reconciler.oTelSdkStarter.WaitForOTelConfig(
									[]selfmonitoringapiaccess.SelfMonitoringMetricsClient{
										selfMonitoringMetricsClient1,
										selfMonitoringMetricsClient2,
									},
								)
								triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
								verifyOperatorConfigurationResourceIsAvailable(ctx)

								Eventually(
									func(g Gomega) {
										sdkIsActive, activeOTelSdkConfig :=
											reconciler.oTelSdkStarter.ForTestOnlyGetState()
										g.Expect(sdkIsActive).To(BeTrue())
										g.Expect(activeOTelSdkConfig).ToNot(BeNil())
										// Verify it uses the first Dash0 export's endpoint, not the second
										g.Expect(activeOTelSdkConfig.Endpoint).To(Equal(EndpointDash0Test))
										g.Expect(activeOTelSdkConfig.Protocol).To(Equal(common.ProtocolGrpc))
										verifyOperatorManagerResourceAttributes(g, activeOTelSdkConfig)
										g.Expect(activeOTelSdkConfig.Headers).To(HaveLen(1))
										g.Expect(activeOTelSdkConfig.Headers[util.AuthorizationHeaderName]).To(Equal(AuthorizationHeaderTest))
									}, 1*time.Second, pollingInterval,
								).Should(Succeed())
							},
						)
					},
				)
			},
		)

		Describe(
			"when updating or deleting the existing operator configuration resource", func() {
				var (
					delegatingZapCoreWrapper *zaputil.DelegatingZapCoreWrapper
				)

				BeforeEach(
					func() {
						reconciler, delegatingZapCoreWrapper = createReconciler(apiClient1, apiClient2)

						// Reconcile once with self-monitoring enabled and an export, so the tests below start in a state where the
						// OTel SDK is already active.
						CreateOperatorConfigurationResourceWithSpec(
							ctx,
							k8sClient,
							dash0v1alpha1.Dash0OperatorConfigurationSpec{
								Exports: Dash0ExportWithEndpointAndToken().ToExports(),
								SelfMonitoring: dash0v1alpha1.SelfMonitoring{
									Enabled: new(true),
								},
								ClusterName: ClusterNameTest,
							},
						)

						reconciler.oTelSdkStarter.WaitForOTelConfig(
							[]selfmonitoringapiaccess.SelfMonitoringMetricsClient{
								selfMonitoringMetricsClient1,
								selfMonitoringMetricsClient2,
							},
						)
						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						verifyOperatorConfigurationResourceIsAvailable(ctx)

						Eventually(
							func(g Gomega) {
								g.Expect(delegatingZapCoreWrapper.RootDelegatingZapCore.ForTestOnlyHasDelegate()).To(BeTrue())
								sdkIsActive, activeOTelSdkConfig :=
									reconciler.oTelSdkStarter.ForTestOnlyGetState()
								g.Expect(sdkIsActive).To(BeTrue())
								g.Expect(activeOTelSdkConfig).ToNot(BeNil())
							}, 1*time.Second, pollingInterval,
						).Should(Succeed())

						resetCallCounts(
							apiClient1,
							apiClient2,
							selfMonitoringMetricsClient1,
							selfMonitoringMetricsClient2,
						)
					},
				)

				AfterEach(
					func() {
						RemoveOperatorConfigurationResource(ctx, k8sClient)
					},
				)

				It(
					"shuts down the OTel SDK when self-monitoring is disabled or the export config removed", func() {
						// update operator configuration, removing the export and disabling self-monitoring
						updatedOperatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
						updatedOperatorConfigurationResource.Spec.SelfMonitoring.Enabled = new(false)
						updatedOperatorConfigurationResource.Spec.Exports = nil
						Expect(k8sClient.Update(ctx, updatedOperatorConfigurationResource)).To(Succeed())

						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						verifyOperatorConfigurationResourceIsAvailable(ctx)

						// verify the OTel SDK has been shut down
						Eventually(
							func(g Gomega) {
								g.Expect(delegatingZapCoreWrapper.RootDelegatingZapCore.ForTestOnlyHasDelegate()).To(BeFalse())
								sdkIsActive, activeOTelSdkConfig :=
									reconciler.oTelSdkStarter.ForTestOnlyGetState()
								g.Expect(activeOTelSdkConfig).ToNot(BeNil())
								g.Expect(sdkIsActive).To(BeFalse())
							}, 1*time.Second, pollingInterval,
						).Should(Succeed())
					},
				)

				It(
					"restarts the OTel SDK after shutting it down previously", func() {
						// update operator configuration, removing the export and disabling self-monitoring
						updatedOperatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
						updatedOperatorConfigurationResource.Spec.SelfMonitoring.Enabled = new(false)
						updatedOperatorConfigurationResource.Spec.Exports = nil
						Expect(k8sClient.Update(ctx, updatedOperatorConfigurationResource)).To(Succeed())

						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						verifyOperatorConfigurationResourceIsAvailable(ctx)

						// verify the OTel SDK has been shut down
						Eventually(
							func(g Gomega) {
								g.Expect(delegatingZapCoreWrapper.RootDelegatingZapCore.ForTestOnlyHasDelegate()).To(BeFalse())
								sdkIsActive, _ :=
									reconciler.oTelSdkStarter.ForTestOnlyGetState()
								g.Expect(sdkIsActive).To(BeFalse())
							}, 1*time.Second, pollingInterval,
						).Should(Succeed())

						// update operator configuration _once again_, adding the export config back and enabling self-monitoring
						// again
						updatedOperatorConfigurationResource = LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
						updatedOperatorConfigurationResource.Spec.SelfMonitoring.Enabled = new(true)
						updatedOperatorConfigurationResource.Spec.Exports = Dash0ExportWithEndpointAndToken().ToExports()
						Expect(k8sClient.Update(ctx, updatedOperatorConfigurationResource)).To(Succeed())

						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						verifyOperatorConfigurationResourceIsAvailable(ctx)

						// verify the OTel SDK has been started again
						Eventually(
							func(g Gomega) {
								g.Expect(delegatingZapCoreWrapper.RootDelegatingZapCore.ForTestOnlyHasDelegate()).To(BeTrue())
								sdkIsActive, activeOTelSdkConfig :=
									reconciler.oTelSdkStarter.ForTestOnlyGetState()
								g.Expect(sdkIsActive).To(BeTrue())

								g.Expect(activeOTelSdkConfig).ToNot(BeNil())
								g.Expect(activeOTelSdkConfig.Endpoint).To(Equal(EndpointDash0Test))
								g.Expect(activeOTelSdkConfig.Protocol).To(Equal(common.ProtocolGrpc))
								verifyOperatorManagerResourceAttributes(g, activeOTelSdkConfig)

								g.Expect(activeOTelSdkConfig.Headers).To(HaveLen(1))
								g.Expect(activeOTelSdkConfig.Headers[util.AuthorizationHeaderName]).To(Equal(AuthorizationHeaderTest))
							}, 1*time.Second, pollingInterval,
						).Should(Succeed())
					},
				)

				It(
					"restarts the OTel SDK when it is already running and there is a configuration change", func() {

						// update operator configuration, but do not disable self-monitoring, only change endpoint, dataset and
						// token
						updatedOperatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
						updatedOperatorConfigurationResource.Spec.Exports = []dash0common.Export{
							{
								Dash0: &dash0common.Dash0Configuration{
									Endpoint: EndpointDash0TestAlternative,
									Authorization: dash0common.Authorization{
										Token: &AuthorizationTokenTestAlternative,
									},
									Dataset: DatasetCustomTest,
								},
							},
						}
						Expect(k8sClient.Update(ctx, updatedOperatorConfigurationResource)).To(Succeed())

						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						verifyOperatorConfigurationResourceIsAvailable(ctx)

						// Verify the OTel SDK has been restarted - well, within this test case we can not actually verify that the
						// SDK has been shut down before being restarted, but we can verify the new config values. The aspect of
						// shutting it down and actually restarting it is covered in otel_init_wait_test.go
						Eventually(
							func(g Gomega) {
								g.Expect(delegatingZapCoreWrapper.RootDelegatingZapCore.ForTestOnlyHasDelegate()).To(BeTrue())

								sdkIsActive, activeOTelSdkConfig :=
									reconciler.oTelSdkStarter.ForTestOnlyGetState()
								g.Expect(sdkIsActive).To(BeTrue())

								g.Expect(activeOTelSdkConfig).ToNot(BeNil())
								g.Expect(activeOTelSdkConfig.Endpoint).To(Equal(EndpointDash0TestAlternative))
								g.Expect(activeOTelSdkConfig.Protocol).To(Equal(common.ProtocolGrpc))
								verifyOperatorManagerResourceAttributes(g, activeOTelSdkConfig)

								g.Expect(activeOTelSdkConfig.Headers).To(HaveLen(2))
								g.Expect(activeOTelSdkConfig.Headers[util.AuthorizationHeaderName]).To(
									Equal(AuthorizationHeaderTestAlternative),
								)
								g.Expect(activeOTelSdkConfig.Headers[util.Dash0DatasetHeaderName]).To(Equal(DatasetCustomTest))
							}, 1*time.Second, pollingInterval,
						).Should(Succeed())
					},
				)

				It(
					"restarts the OTel SDK when updating from a single export to multiple exports", func() {
						// update operator configuration, changing from single export to multiple exports
						updatedOperatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
						updatedOperatorConfigurationResource.Spec.Exports = []dash0common.Export{
							{
								Dash0: &dash0common.Dash0Configuration{
									Endpoint: EndpointDash0TestAlternative,
									Authorization: dash0common.Authorization{
										Token: &AuthorizationTokenTestAlternative,
									},
									Dataset: DatasetCustomTest,
								},
							},
							{
								Grpc: &dash0common.GrpcConfiguration{
									Endpoint: EndpointGrpcTest,
									Headers: []dash0common.Header{
										{
											Name:  "Key",
											Value: "Value",
										},
									},
								},
							},
						}
						Expect(k8sClient.Update(ctx, updatedOperatorConfigurationResource)).To(Succeed())

						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						verifyOperatorConfigurationResourceIsAvailable(ctx)

						// Verify the OTel SDK uses the first export's configuration
						Eventually(
							func(g Gomega) {
								g.Expect(delegatingZapCoreWrapper.RootDelegatingZapCore.ForTestOnlyHasDelegate()).To(BeTrue())

								sdkIsActive, activeOTelSdkConfig :=
									reconciler.oTelSdkStarter.ForTestOnlyGetState()
								g.Expect(sdkIsActive).To(BeTrue())

								g.Expect(activeOTelSdkConfig).ToNot(BeNil())
								g.Expect(activeOTelSdkConfig.Endpoint).To(Equal(EndpointDash0TestAlternative))
								g.Expect(activeOTelSdkConfig.Protocol).To(Equal(common.ProtocolGrpc))
								verifyOperatorManagerResourceAttributes(g, activeOTelSdkConfig)

								g.Expect(activeOTelSdkConfig.Headers).To(HaveLen(2))
								g.Expect(activeOTelSdkConfig.Headers[util.AuthorizationHeaderName]).To(
									Equal(AuthorizationHeaderTestAlternative),
								)
								g.Expect(activeOTelSdkConfig.Headers[util.Dash0DatasetHeaderName]).To(Equal(DatasetCustomTest))
							}, 1*time.Second, pollingInterval,
						).Should(Succeed())
					},
				)

				It(
					"updates API clients when changing from single export to multiple exports with API endpoint", func() {
						// update operator configuration, adding multiple exports where the first has an API endpoint
						updatedOperatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
						updatedOperatorConfigurationResource.Spec.Exports = []dash0common.Export{
							{
								Dash0: &dash0common.Dash0Configuration{
									Endpoint:    EndpointDash0TestAlternative,
									ApiEndpoint: ApiEndpointTestAlternative,
									Authorization: dash0common.Authorization{
										Token: &AuthorizationTokenTestAlternative,
									},
									Dataset: DatasetCustomTest,
								},
							},
							{
								Dash0: &dash0common.Dash0Configuration{
									Endpoint:    EndpointDash0Test,
									ApiEndpoint: ApiEndpointTest,
									Authorization: dash0common.Authorization{
										Token: &AuthorizationTokenTest,
									},
								},
							},
						}
						Expect(k8sClient.Update(ctx, updatedOperatorConfigurationResource)).To(Succeed())

						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						verifyOperatorConfigurationResourceIsAvailable(ctx)

						// Verify the API clients use the first export's API endpoint, not the second
						for _, apiClient := range []*DummyApiClient{apiClient1, apiClient2} {
							Expect(apiClient.setDefaultApiEndpointCalls).To(Equal(1))
							Expect(apiClient.removeDefaultApiEndpointCalls).To(Equal(0))
							Expect(apiClient.defaultApiConfigs).ToNot(BeNil())
							Expect(apiClient.defaultApiConfigs).To(HaveLen(2))
							Expect(apiClient.defaultApiConfigs[0].Endpoint).To(Equal(ApiEndpointTestAlternative))
							Expect(apiClient.defaultApiConfigs[0].Dataset).To(Equal(DatasetCustomTest))
							Expect(apiClient.defaultApiConfigs[0].Token).To(Equal(AuthorizationTokenTestAlternative))
							Expect(apiClient.defaultApiConfigs[1].Endpoint).To(Equal(ApiEndpointTest))
							Expect(apiClient.defaultApiConfigs[1].Dataset).To(BeEmpty())
							Expect(apiClient.defaultApiConfigs[1].Token).To(Equal(AuthorizationTokenTest))
						}
					},
				)

				It(
					"shuts down the OTel SDK and removes config values from API clients when the operator configuration resource is deleted",
					func() {
						resource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
						Expect(k8sClient.Delete(ctx, resource)).To(Succeed())

						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						VerifyOperatorConfigurationResourceByNameDoesNotExist(ctx, k8sClient, Default, resource.Name)

						for _, apiClient := range []*DummyApiClient{apiClient1, apiClient2} {
							Expect(apiClient.setDefaultApiEndpointCalls).To(Equal(0))
							Expect(apiClient.removeDefaultApiEndpointCalls).To(Equal(1))
							Expect(apiClient.defaultApiConfigs).To(BeNil())
						}

						Eventually(
							func(g Gomega) {
								g.Expect(delegatingZapCoreWrapper.RootDelegatingZapCore.ForTestOnlyHasDelegate()).To(BeFalse())
								sdkIsActive, activeOTelSdkConfig :=
									reconciler.oTelSdkStarter.ForTestOnlyGetState()
								g.Expect(sdkIsActive).To(BeFalse())
								g.Expect(activeOTelSdkConfig).To(BeNil())
							},
						)
					},
				)

				It(
					"should remove the collector resources when the operator configuration resource is deleted", func() {
						VerifyCollectorResources(
							ctx,
							k8sClient,
							OperatorNamespace,
							EndpointDash0Test,
							AuthorizationDefaultEnvVar,
							AuthorizationTokenTest,
						)

						resource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
						Expect(k8sClient.Delete(ctx, resource)).To(Succeed())

						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						VerifyOperatorConfigurationResourceByNameDoesNotExist(ctx, k8sClient, Default, resource.Name)

						VerifyCollectorResourcesDoNotExist(ctx, k8sClient, OperatorNamespace)
					},
				)
			},
		)

		Describe(
			"when self-healing a degraded resource state", func() {

				BeforeEach(
					func() {
						reconciler, _ = createReconciler(apiClient1, apiClient2)

						CreateOperatorConfigurationResourceWithSpec(
							ctx,
							k8sClient,
							dash0v1alpha1.Dash0OperatorConfigurationSpec{
								Exports: Dash0ExportWithEndpointAndToken().ToExports(),
								SelfMonitoring: dash0v1alpha1.SelfMonitoring{
									Enabled: new(false),
								},
								ClusterName: ClusterNameTest,
							},
						)
						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						verifyOperatorConfigurationResourceIsAvailable(ctx)

						// start test in a degraded state
						resource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
						resource.EnsureResourceIsMarkedAsDegraded("TestReason", "This is a test message.")
						Expect(k8sClient.Status().Update(ctx, resource)).To(Succeed())
						verifyOperatorConfigurationResourceIsDegraded(ctx)
					},
				)

				AfterEach(
					func() {
						RemoveOperatorConfigurationResource(ctx, k8sClient)
					},
				)

				It(
					"reconciling should self-heal the degraded state", func() {
						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
						verifyOperatorConfigurationResourceIsAvailable(ctx)
					},
				)
			},
		)

		Describe(
			"when the agent0-connector is misconfigured", func() {

				AfterEach(
					func() {
						RemoveOperatorConfigurationResource(ctx, k8sClient)
					},
				)

				It(
					"should continue with the remaining reconciliation steps instead of requeuing the request",
					func() {
						reconciler, _ = createReconcilerWithAgent0ConnectorManager(
							apiClient1,
							apiClient2,
							newAgent0ConnectorManagerWithInvalidClusterRoleRules(),
						)
						CreateOperatorConfigurationResourceWithSpec(
							ctx,
							k8sClient,
							dash0v1alpha1.Dash0OperatorConfigurationSpec{
								Exports: Dash0ExportWithEndpointAndToken().ToExports(),
								SelfMonitoring: dash0v1alpha1.SelfMonitoring{
									Enabled: new(false),
								},
								ClusterName: ClusterNameTest,
							},
						)

						// triggerOperatorConfigurationReconcileRequest asserts that Reconcile returns no error, that
						// is, that the misconfiguration of the agent0-connector is not propagated to
						// controller-runtime. Marking the resource as available is the last step of the reconcile
						// function, so it also proves that the misconfiguration does not abort the reconciliation.
						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)

						verifyOperatorConfigurationResourceIsAvailable(ctx)
					},
				)
			},
		)

		Describe(
			"when the synthetics-worker is misconfigured", func() {

				AfterEach(
					func() {
						RemoveOperatorConfigurationResource(ctx, k8sClient)
					},
				)

				It(
					"should continue with the remaining reconciliation steps instead of requeuing the request",
					func() {
						reconciler, _ = createReconcilerWithSyntheticsWorkerManager(
							apiClient1,
							apiClient2,
							newSyntheticsWorkerManager(),
						)
						spec := OperatorConfigurationResourceDefaultSpec
						spec.SelfMonitoring = dash0v1alpha1.SelfMonitoring{
							Enabled: new(false),
						}
						spec.SyntheticsWorker = dash0v1alpha1.SyntheticsWorker{
							Instances: []dash0v1alpha1.SyntheticsWorkerInstance{
								// Authorization is deliberately left unset, which the synthetics-worker resource
								// manager reports as a misconfiguration.
								{LocationID: "test-location"},
							},
						}
						CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, spec)

						// triggerOperatorConfigurationReconcileRequest asserts that Reconcile returns no error, that
						// is, that the misconfiguration of the synthetics-worker is not propagated to
						// controller-runtime. Marking the resource as available is the last step of the reconcile
						// function, so it also proves that the misconfiguration does not abort the reconciliation.
						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)

						verifyOperatorConfigurationResourceIsAvailable(ctx)
					},
				)
			},
		)

		Describe(
			"uniqueness check", func() {
				It(
					"should mark only the most recent resource as available and the other ones as degraded when multiple resources exist",
					func() {
						reconciler, _ = createReconciler(apiClient1, apiClient2)
						firstName := types.NamespacedName{Name: "resource-1"}
						firstResource := CreateOperatorConfigurationResourceWithName(
							ctx,
							k8sClient,
							firstName.Name,
							OperatorConfigurationResourceWithoutSelfMonitoringWithToken,
						)
						createdObjectsOperatorConfigurationControllerTest = append(
							createdObjectsOperatorConfigurationControllerTest,
							firstResource,
						)
						time.Sleep(10 * time.Millisecond)

						secondName := types.NamespacedName{Name: "resource-2"}
						secondResource := CreateOperatorConfigurationResourceWithName(
							ctx,
							k8sClient,
							secondName.Name,
							OperatorConfigurationResourceWithoutSelfMonitoringWithToken,
						)
						createdObjectsOperatorConfigurationControllerTest = append(
							createdObjectsOperatorConfigurationControllerTest,
							secondResource,
						)
						time.Sleep(10 * time.Millisecond)

						thirdName := types.NamespacedName{Name: "resource-3"}
						thirdResource := CreateOperatorConfigurationResourceWithName(
							ctx,
							k8sClient,
							thirdName.Name,
							OperatorConfigurationResourceWithoutSelfMonitoringWithToken,
						)
						createdObjectsOperatorConfigurationControllerTest = append(
							createdObjectsOperatorConfigurationControllerTest,
							thirdResource,
						)
						time.Sleep(10 * time.Millisecond)

						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, firstName.Name)
						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, secondName.Name)
						triggerOperatorConfigurationReconcileRequest(ctx, reconciler, thirdName.Name)

						Eventually(
							func(g Gomega) {
								resource1Available := LoadOperatorConfigurationResourceStatusCondition(
									ctx,
									k8sClient,
									firstName.Name,
									dash0common.ConditionTypeAvailable,
								)
								resource1Degraded := LoadOperatorConfigurationResourceStatusCondition(
									ctx,
									k8sClient,
									firstName.Name,
									dash0common.ConditionTypeDegraded,
								)
								resource2Available := LoadOperatorConfigurationResourceStatusCondition(
									ctx,
									k8sClient,
									secondName.Name,
									dash0common.ConditionTypeAvailable,
								)
								resource2Degraded := LoadOperatorConfigurationResourceStatusCondition(
									ctx,
									k8sClient,
									secondName.Name,
									dash0common.ConditionTypeDegraded,
								)
								resource3Available := LoadOperatorConfigurationResourceStatusCondition(
									ctx,
									k8sClient,
									thirdName.Name,
									dash0common.ConditionTypeAvailable,
								)
								resource3Degraded := LoadOperatorConfigurationResourceStatusCondition(
									ctx,
									k8sClient,
									thirdName.Name,
									dash0common.ConditionTypeDegraded,
								)

								// The first two resource should have been marked as degraded.
								VerifyResourceStatusCondition(
									g,
									resource1Available,
									metav1.ConditionFalse,
									"NewerResourceIsPresent",
									"There is a more recently created Dash0 operator configuration resource in this cluster, please "+
										"remove all but one resource instance.",
								)
								VerifyResourceStatusCondition(
									g,
									resource1Degraded,
									metav1.ConditionTrue,
									"NewerResourceIsPresent",
									"There is a more recently created Dash0 operator configuration resource in this cluster, please "+
										"remove all but one resource instance.",
								)
								VerifyResourceStatusCondition(
									g, resource2Available, metav1.ConditionFalse, "NewerResourceIsPresent",
									"There is a more recently created Dash0 operator configuration resource in this cluster, please "+
										"remove all but one resource instance.",
								)
								VerifyResourceStatusCondition(
									g, resource2Degraded, metav1.ConditionTrue, "NewerResourceIsPresent",
									"There is a more recently created Dash0 operator configuration resource in this cluster, please "+
										"remove all but one resource instance.",
								)

								// The third (and most recent) resource should have been marked as available.
								VerifyResourceStatusCondition(
									g,
									resource3Available,
									metav1.ConditionTrue,
									"ReconcileFinished",
									"Dash0 operator configuration is available in this cluster now.",
								)
								g.Expect(resource3Degraded).To(BeNil())

							}, timeout, pollingInterval,
						).Should(Succeed())
					},
				)
			},
		)
	},
)

func verifyOperatorManagerResourceAttributes(g Gomega, oTelSdkConfig *common.OTelSdkConfig) {
	g.Expect(oTelSdkConfig.ServiceName).To(Equal("operator-manager"))
	g.Expect(oTelSdkConfig.ServiceVersion).To(Equal("1.2.3"))
	g.Expect(oTelSdkConfig.PseudoClusterUid).To(Equal(ClusterUidTest))
	g.Expect(oTelSdkConfig.ClusterName).To(Equal(ClusterNameTest))
	g.Expect(oTelSdkConfig.DeploymentUid).To(Equal(OperatorManagerDeploymentUIDStr))
	g.Expect(oTelSdkConfig.DeploymentName).To(Equal(OperatorManagerDeploymentName))
	g.Expect(oTelSdkConfig.ContainerName).To(Equal("operator-manager"))
}

func createReconciler(apiClient1 *DummyApiClient, apiClient2 *DummyApiClient) (*OperatorConfigurationReconciler, *zaputil.DelegatingZapCoreWrapper) {
	return createReconcilerWithManagers(apiClient1, apiClient2, nil, nil)
}

func createReconcilerWithAgent0ConnectorManager(
	apiClient1 *DummyApiClient,
	apiClient2 *DummyApiClient,
	agent0ConnectorManager *kubectlconnector.KubectlConnectorManager,
) (*OperatorConfigurationReconciler, *zaputil.DelegatingZapCoreWrapper) {
	return createReconcilerWithManagers(apiClient1, apiClient2, agent0ConnectorManager, nil)
}

func createReconcilerWithSyntheticsWorkerManager(
	apiClient1 *DummyApiClient,
	apiClient2 *DummyApiClient,
	syntheticsWorkerManager *syntheticsworker.SyntheticsWorkerManager,
) (*OperatorConfigurationReconciler, *zaputil.DelegatingZapCoreWrapper) {
	return createReconcilerWithManagers(apiClient1, apiClient2, nil, syntheticsWorkerManager)
}

func createReconcilerWithManagers(
	apiClient1 *DummyApiClient,
	apiClient2 *DummyApiClient,
	agent0ConnectorManager *kubectlconnector.KubectlConnectorManager,
	syntheticsWorkerManager *syntheticsworker.SyntheticsWorkerManager,
) (*OperatorConfigurationReconciler, *zaputil.DelegatingZapCoreWrapper) {
	oTelColResourceManager := otelcolresources.NewOTelColResourceManager(
		k8sClient,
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
	collectorManager := collectors.NewCollectorManager(
		k8sClient,
		nodeMetadataClient,
		util.ExtraConfigDefaults,
		util.ExtraConfigDefaults,
		false,
		false,
		oTelColResourceManager,
	)
	targetallocatorResourceManager := taresources.NewTargetAllocatorResourceManager(
		k8sClient,
		k8sClient.Scheme(),
		OperatorManagerDeployment,
		util.TargetAllocatorConfig{
			Images:             TestImages,
			OperatorNamespace:  OperatorNamespace,
			NamePrefix:         ManagedResourceNamePrefixTest,
			CollectorComponent: otelcolresources.CollectorDaemonSetServiceComponent(),
		},
	)
	targetallocatorManager := targetallocator.NewTargetAllocatorManager(
		k8sClient, clientset, util.ExtraConfigDefaults, util.ExtraConfigDefaults, false, targetallocatorResourceManager,
	)
	delegatingZapCoreWrapper := zaputil.NewDelegatingZapCoreWrapper()
	otelSdkStarter := selfmonitoringapiaccess.NewOTelSdkStarter(delegatingZapCoreWrapper, NewNoopExporterFactory())

	operatorConfigurationReconciler := NewOperatorConfigurationReconciler(
		k8sClient,
		clientset,
		[]ApiClient{
			apiClient1,
			apiClient2,
		},
		collectorManager,
		targetallocatorManager,
		agent0ConnectorManager,
		syntheticsWorkerManager,
		nil,
		ClusterUidTest,
		OperatorManagerDeployment.Namespace,
		OperatorManagerDeployment.UID,
		OperatorManagerDeployment.Name,
		otelSdkStarter,
		TestImages,
		OperatorNamespace,
		false,
	)
	return operatorConfigurationReconciler, delegatingZapCoreWrapper
}

// newSyntheticsWorkerManager creates a synthetics-worker manager. Whether a reconcile with it is misconfigured
// depends on the Dash0OperatorConfiguration resource under test (spec.syntheticsWorker.instances in particular), not
// on this manager's own configuration.
func newSyntheticsWorkerManager() *syntheticsworker.SyntheticsWorkerManager {
	syntheticsWorkerResourceManager := swresources.NewSyntheticsWorkerResourceManager(
		k8sClient,
		k8sClient.Scheme(),
		OperatorManagerDeployment,
		util.SyntheticsWorkerConfig{
			Images:            TestImages,
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        "unit-test",
			ServerAddress:     SyntheticsWorkerServerAddress,
		},
	)
	return syntheticsworker.NewSyntheticsWorkerManager(
		k8sClient,
		false,
		syntheticsWorkerResourceManager,
		recorder,
	)
}

// newAgent0ConnectorManagerWithInvalidClusterRoleRules creates an agent0-connector manager with custom cluster role
// rules that grant a write verb. The resource manager rejects these rules as a misconfiguration.
func newAgent0ConnectorManagerWithInvalidClusterRoleRules() *kubectlconnector.KubectlConnectorManager {
	authToken := AuthorizationTokenTest
	agent0ConnectorResourceManager := kcresources.NewKubectlConnectorResourceManager(
		k8sClient,
		k8sClient.Scheme(),
		OperatorManagerDeployment,
		util.Agent0ConnectorConfig{
			Images:            TestImages,
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        "unit-test",
			ServerAddress:     Agent0ConnectorServerAddress,
			Authorization:     dash0common.Authorization{Token: &authToken},
		},
	)
	extraConfig := util.ExtraConfigDefaults
	extraConfig.KubectlConnectorClusterRoleRules = []rbacv1.PolicyRule{
		{
			APIGroups: []string{""},
			Resources: []string{"pods"},
			Verbs:     []string{"get", "list", "delete"},
		},
	}
	return kubectlconnector.NewKubectlConnectorManager(
		k8sClient,
		extraConfig,
		util.ExtraConfigDefaults,
		false,
		agent0ConnectorResourceManager,
		recorder,
		NewLeaderElectionAwareMock(true),
	)
}

func triggerOperatorConfigurationReconcileRequest(
	ctx context.Context,
	reconciler *OperatorConfigurationReconciler,
	name string,
) {
	triggerOperatorReconcileRequestForName(ctx, reconciler, name)
}

func triggerOperatorReconcileRequestForName(
	ctx context.Context,
	reconciler *OperatorConfigurationReconciler,
	dash0OperatorResourceName string,
) {
	By("Triggering an operator configuration resource reconcile request")
	_, err := reconciler.Reconcile(
		ctx, reconcile.Request{
			NamespacedName: types.NamespacedName{Name: dash0OperatorResourceName},
		},
	)
	Expect(err).NotTo(HaveOccurred())
}

func verifyOperatorConfigurationResourceIsAvailable(ctx context.Context) {
	var availableCondition *metav1.Condition
	By("Verifying status conditions")
	Eventually(
		func(g Gomega) {
			resource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, g)
			availableCondition = meta.FindStatusCondition(
				resource.Status.Conditions,
				string(dash0common.ConditionTypeAvailable),
			)
			g.Expect(availableCondition.Status).To(Equal(metav1.ConditionTrue))
			degradedCondition := meta.FindStatusCondition(
				resource.Status.Conditions,
				string(dash0common.ConditionTypeDegraded),
			)
			g.Expect(degradedCondition).To(BeNil())
		}, timeout, pollingInterval,
	).Should(Succeed())
}

func verifyOperatorConfigurationResourceIsDegraded(ctx context.Context) {
	var availableCondition *metav1.Condition
	By("Verifying status conditions")
	Eventually(
		func(g Gomega) {
			resource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, g)
			availableCondition = meta.FindStatusCondition(
				resource.Status.Conditions,
				string(dash0common.ConditionTypeAvailable),
			)
			g.Expect(availableCondition.Status).To(Equal(metav1.ConditionFalse))
			degradedCondition := meta.FindStatusCondition(
				resource.Status.Conditions,
				string(dash0common.ConditionTypeDegraded),
			)
			g.Expect(degradedCondition.Status).To(Equal(metav1.ConditionTrue))
		}, timeout, pollingInterval,
	).Should(Succeed())
}

func resetCallCounts(
	apiClient1 *DummyApiClient,
	apiClient2 *DummyApiClient,
	selfMonitoringMetricsClient1 *DummySelfMonitoringMetricsClient,
	selfMonitoringMetricsClient2 *DummySelfMonitoringMetricsClient,
) {
	for _, apiClient := range []*DummyApiClient{apiClient1, apiClient2} {
		apiClient.ResetCallCounts()
	}
	for _, selfMonitoringMetricsClient := range []*DummySelfMonitoringMetricsClient{
		selfMonitoringMetricsClient1,
		selfMonitoringMetricsClient2,
	} {
		selfMonitoringMetricsClient.ResetCallCounts()
	}
}

type DummyApiClient struct {
	setDefaultApiEndpointCalls    int
	removeDefaultApiEndpointCalls int
	defaultApiConfigs             []ApiConfig
}

func (c *DummyApiClient) SetDefaultApiConfigs(_ context.Context, apiConfigs []ApiConfig, _ logd.Logger) {
	c.setDefaultApiEndpointCalls++
	c.defaultApiConfigs = apiConfigs
}

func (c *DummyApiClient) RemoveDefaultApiConfigs(_ context.Context, _ logd.Logger) {
	c.removeDefaultApiEndpointCalls++
	c.defaultApiConfigs = nil
}

func (c *DummyApiClient) Reset() {
	c.ResetCallCounts()
	c.defaultApiConfigs = nil
}

func (c *DummyApiClient) ResetCallCounts() {
	c.setDefaultApiEndpointCalls = 0
	c.removeDefaultApiEndpointCalls = 0
}

type DummyNamespacedApiClient struct {
	setNamespacedApiEndpointCalls    int
	removeNamespacedApiEndpointCalls int
	setSyncEnabledCalls              int
	namespacedApiconfigs             map[string][]ApiConfig
	lastMonitoringResource           *dash0v1beta1.Dash0Monitoring
}

func NewDummyNamespacedApiClient() *DummyNamespacedApiClient {
	return &DummyNamespacedApiClient{
		namespacedApiconfigs: make(map[string][]ApiConfig),
	}
}

func (c *DummyNamespacedApiClient) SetNamespacedApiConfigs(
	_ context.Context,
	namespace string,
	apiConfigs []ApiConfig,
	_ logd.Logger,
) {
	c.setNamespacedApiEndpointCalls++
	c.namespacedApiconfigs[namespace] = apiConfigs
}

func (c *DummyNamespacedApiClient) RemoveNamespacedApiConfigs(_ context.Context, namespace string, _ logd.Logger) {
	c.removeNamespacedApiEndpointCalls++
	delete(c.namespacedApiconfigs, namespace)
}

func (c *DummyNamespacedApiClient) SetSynchronizationEnabled(
	_ context.Context,
	_ string,
	monitoringResource *dash0v1beta1.Dash0Monitoring,
	_ logd.Logger,
) {
	c.setSyncEnabledCalls++
	c.lastMonitoringResource = monitoringResource
}

func (c *DummyNamespacedApiClient) RemoveSynchronizationEnabled(_ string) {
}

func (c *DummyNamespacedApiClient) Reset() {
	c.ResetCallCounts()
	c.namespacedApiconfigs = make(map[string][]ApiConfig)
	c.lastMonitoringResource = nil
}

func (c *DummyNamespacedApiClient) ResetCallCounts() {
	c.setNamespacedApiEndpointCalls = 0
	c.removeNamespacedApiEndpointCalls = 0
	c.setSyncEnabledCalls = 0
}

var _ = Describe("reportDeprecatedFields", func() {
	const docsUrl = "https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/docs/" +
		"kubectl-connector.md#renamed-helm-values-and-operator-configuration-fields"
	const messageSpecField = "The field spec.agent0Connector of the Dash0 operator configuration resource is " +
		"deprecated, it has been renamed to spec.kubectlConnector. The old name still works for now, and when a " +
		"setting is provided under both names, the value from spec.kubectlConnector takes precedence. Please move " +
		"your settings to spec.kubectlConnector and remove spec.agent0Connector. See " + docsUrl + "."
	const messageComponentsField = "The field spec.components.agent0Connector of the Dash0 operator configuration " +
		"resource is deprecated, it has been renamed to spec.components.kubectlConnector. The old name still works " +
		"for now, and when a setting is provided under both names, the value from spec.components.kubectlConnector " +
		"takes precedence. Please move your settings to spec.components.kubectlConnector and remove " +
		"spec.components.agent0Connector. See " + docsUrl + "."

	var reconciler *OperatorConfigurationReconciler

	BeforeEach(func() {
		reconciler = &OperatorConfigurationReconciler{}
	})

	resourceWith := func(
		generation int64,
		spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	) *dash0v1alpha1.Dash0OperatorConfiguration {
		return &dash0v1alpha1.Dash0OperatorConfiguration{
			ObjectMeta: metav1.ObjectMeta{Name: OperatorConfigurationResourceName, Generation: generation},
			Spec:       spec,
		}
	}

	deprecatedSpec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
		Agent0Connector: dash0v1alpha1.KubectlConnector{Enabled: new(false)},
	}

	It("should log once per generation when spec.agent0Connector is set", func() {
		logger, logSink := NewCapturingLogger()

		reconciler.reportDeprecatedFields(resourceWith(1, deprecatedSpec), logger)
		logSink.HasLogMessage(Default, messageSpecField)

		logSink.Reset()
		reconciler.reportDeprecatedFields(resourceWith(1, deprecatedSpec), logger)
		logSink.HasNoLogMessages(Default)

		reconciler.reportDeprecatedFields(resourceWith(2, deprecatedSpec), logger)
		logSink.HasLogMessage(Default, messageSpecField)
	})

	It("should log a single line for spec.components.agent0Connector, and one for both fields together", func() {
		logger, logSink := NewCapturingLogger()
		componentsSpec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
			Components: &dash0v1alpha1.OperatorConfigurationComponents{
				Agent0Connector: &dash0v1alpha1.KubectlConnectorSettings{MaxConcurrentCommands: new(int32(4))},
			},
		}
		reconciler.reportDeprecatedFields(resourceWith(1, componentsSpec), logger)
		logSink.HasLogMessage(Default, messageComponentsField)

		logSink.Reset()
		bothSpec := deprecatedSpec
		bothSpec.Components = componentsSpec.Components
		reconciler.reportDeprecatedFields(resourceWith(2, bothSpec), logger)
		logSink.HasLogMessage(Default, messageSpecField+" "+messageComponentsField)
	})

	It("should log again when the deprecated field is removed and later added back", func() {
		logger, logSink := NewCapturingLogger()
		reconciler.reportDeprecatedFields(resourceWith(1, deprecatedSpec), logger)
		reconciler.reportDeprecatedFields(resourceWith(2, dash0v1alpha1.Dash0OperatorConfigurationSpec{}), logger)
		logSink.Reset()
		reconciler.reportDeprecatedFields(resourceWith(1, deprecatedSpec), logger)
		logSink.HasLogMessage(Default, messageSpecField)
	})

	It("should not log anything when only the new fields are used", func() {
		logger, logSink := NewCapturingLogger()
		reconciler.reportDeprecatedFields(resourceWith(1, dash0v1alpha1.Dash0OperatorConfigurationSpec{
			KubectlConnector: dash0v1alpha1.KubectlConnector{Enabled: new(false)},
			Components: &dash0v1alpha1.OperatorConfigurationComponents{
				KubectlConnector: &dash0v1alpha1.KubectlConnectorSettings{MaxConcurrentCommands: new(int32(4))},
			},
		}), logger)
		logSink.HasNoLogMessages(Default)
	})
})

var _ = Describe("The reconciliation of an operator configuration resource with deprecated fields", Ordered, func() {
	ctx := context.Background()

	BeforeAll(func() {
		EnsureTestNamespaceExists(ctx, k8sClient)
		EnsureOperatorNamespaceExists(ctx, k8sClient)
	})

	AfterEach(func() {
		RemoveOperatorConfigurationResource(ctx, k8sClient)
	})

	It("should log that spec.agent0Connector is deprecated, once for repeated reconcile requests", func() {
		reconciler, _ := createReconciler(&DummyApiClient{}, &DummyApiClient{})
		logger, logSink := NewCapturingLogger()
		ctxWithCapturingLogger := log.IntoContext(ctx, logger.Logger)
		spec := OperatorConfigurationResourceDefaultSpec
		spec.SelfMonitoring = dash0v1alpha1.SelfMonitoring{Enabled: new(false)}
		spec.Agent0Connector = dash0v1alpha1.KubectlConnector{Enabled: new(false)}
		CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, spec)
		message := dash0v1alpha1.DeprecatedKubectlConnectorFieldMessage("spec.agent0Connector")

		triggerOperatorConfigurationReconcileRequest(ctxWithCapturingLogger, reconciler, OperatorConfigurationResourceName)
		logSink.HasLogMessage(Default, message)

		logSink.Reset()
		triggerOperatorConfigurationReconcileRequest(ctxWithCapturingLogger, reconciler, OperatorConfigurationResourceName)
		logSink.HasNoLogMessage(Default, message)
	})

	It("should not log anything about deprecated fields for a resource that does not use them", func() {
		reconciler, _ := createReconciler(&DummyApiClient{}, &DummyApiClient{})
		logger, logSink := NewCapturingLogger()
		spec := OperatorConfigurationResourceDefaultSpec
		spec.SelfMonitoring = dash0v1alpha1.SelfMonitoring{Enabled: new(false)}
		CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, spec)

		triggerOperatorConfigurationReconcileRequest(
			log.IntoContext(ctx, logger.Logger), reconciler, OperatorConfigurationResourceName)
		logSink.HasNoLogMessage(Default, dash0v1alpha1.DeprecatedKubectlConnectorFieldMessage("spec.agent0Connector"))
	})
})

var _ = Describe("operatorConfigurationPredicate", func() {
	p := operatorConfigurationPredicate{}

	baseOperatorConfig := func() *dash0v1alpha1.Dash0OperatorConfiguration {
		return &dash0v1alpha1.Dash0OperatorConfiguration{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "test",
				Labels:      map[string]string{"key": "value"},
				Annotations: map[string]string{"ann": "value"},
			},
			Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{},
		}
	}

	It("should return true when spec changes", func() {
		oldObj := baseOperatorConfig()
		newObj := baseOperatorConfig()
		enabled := true
		newObj.Spec.KubernetesInfrastructureMetricsCollectionEnabled = &enabled

		Expect(p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: newObj})).To(BeTrue())
	})

	It("should return true when labels change", func() {
		oldObj := baseOperatorConfig()
		newObj := baseOperatorConfig()
		newObj.Labels["new-label"] = "new-value"

		Expect(p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: newObj})).To(BeTrue())
	})

	It("should return true when annotations change", func() {
		oldObj := baseOperatorConfig()
		newObj := baseOperatorConfig()
		newObj.Annotations["new-ann"] = "new-value"

		Expect(p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: newObj})).To(BeTrue())
	})

	It("should return false when only status changes without available becoming true", func() {
		oldObj := baseOperatorConfig()
		oldObj.Status.Conditions = []metav1.Condition{{
			Type:   string(dash0common.ConditionTypeAvailable),
			Status: metav1.ConditionTrue,
		}}
		newObj := baseOperatorConfig()
		newObj.Status.Conditions = []metav1.Condition{{
			Type:   string(dash0common.ConditionTypeAvailable),
			Status: metav1.ConditionTrue,
		}}

		Expect(p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: newObj})).To(BeFalse())
	})

	It("should return true when available condition becomes true", func() {
		oldObj := baseOperatorConfig()
		newObj := baseOperatorConfig()
		newObj.Status.Conditions = []metav1.Condition{{
			Type:   string(dash0common.ConditionTypeAvailable),
			Status: metav1.ConditionTrue,
		}}

		Expect(p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: newObj})).To(BeTrue())
	})

	It("should return true when both spec and status change", func() {
		oldObj := baseOperatorConfig()
		newObj := baseOperatorConfig()
		enabled := true
		newObj.Spec.KubernetesInfrastructureMetricsCollectionEnabled = &enabled
		newObj.Status.Conditions = []metav1.Condition{{
			Type:   string(dash0common.ConditionTypeAvailable),
			Status: metav1.ConditionTrue,
		}}

		Expect(p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: newObj})).To(BeTrue())
	})

	It("should return true when deletion timestamp is set", func() {
		oldObj := baseOperatorConfig()
		newObj := baseOperatorConfig()
		now := metav1.Now()
		newObj.DeletionTimestamp = &now

		Expect(p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: newObj})).To(BeTrue())
	})

	It("should return true when ObjectOld is nil", func() {
		Expect(p.Update(event.UpdateEvent{ObjectOld: nil, ObjectNew: baseOperatorConfig()})).To(BeTrue())
	})

	It("should return true when ObjectNew is nil", func() {
		Expect(p.Update(event.UpdateEvent{ObjectOld: baseOperatorConfig(), ObjectNew: nil})).To(BeTrue())
	})
})

var _ = Describe("The watch on the secrets and config maps that the tls settings of exports reference", Ordered, func() {
	ctx := context.Background()
	var reconciler *OperatorConfigurationReconciler

	BeforeAll(func() {
		EnsureTestNamespaceExists(ctx, k8sClient)
		EnsureOperatorNamespaceExists(ctx, k8sClient)
	})

	BeforeEach(func() {
		reconciler, _ = createReconciler(&DummyApiClient{}, &DummyApiClient{})
	})

	AfterEach(func() {
		DeleteMonitoringResourceIfItExists(ctx, k8sClient)
		RemoveOperatorConfigurationResource(ctx, k8sClient)
	})

	secret := func(namespace string, name string, data map[string]string) *corev1.Secret {
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
		for key, value := range data {
			if s.Data == nil {
				s.Data = map[string][]byte{}
			}
			s.Data[key] = []byte(value)
		}
		return s
	}

	configMap := func(namespace string, name string, data map[string]string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Data: data}
	}

	createAndReconcileOperatorConfigurationWithTlsExport := func() {
		spec := OperatorConfigurationResourceDefaultSpec
		spec.Exports = []dash0common.Export{{
			Grpc: &dash0common.GrpcConfiguration{
				Endpoint: EndpointGrpcTest,
				Tls: &dash0common.TlsConfiguration{
					Ca: &dash0common.CertificateSource{
						ConfigMapKeyRef: &dash0common.ConfigMapKeySelector{Name: "ca-bundle", Key: "ca.crt"},
					},
					Cert: &dash0common.CertificateSource{
						SecretKeyRef: &dash0common.SecretKeySelector{Name: "client-cert", Key: "tls.crt"},
					},
					Key: &dash0common.PrivateKeySource{
						SecretKeyRef: &dash0common.SecretKeySelector{Name: "client-cert", Key: "tls.key"},
					},
				},
			},
		}}
		CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, spec)
		triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
	}

	It("should not match any secret or config map before the first reconciliation", func() {
		p := reconciler.exportTlsReferencePredicate()
		Expect(p.Create(event.CreateEvent{Object: configMap(OperatorNamespace, "ca-bundle", nil)})).To(BeFalse())
		Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "client-cert", nil)})).To(BeFalse())
	})

	It("should match the referenced secrets and config maps of the operator configuration and monitoring resources", func() {
		monitoringResourceSpec := MonitoringResourceDefaultSpec
		monitoringResourceSpec.Exports = []dash0common.Export{{
			Http: &dash0common.HttpConfiguration{
				Endpoint: EndpointHttpTest,
				Encoding: dash0common.Proto,
				Tls: &dash0common.TlsConfiguration{
					Ca: &dash0common.CertificateSource{
						SecretKeyRef: &dash0common.SecretKeySelector{Name: "namespace-ca", Key: "ca.crt"},
					},
				},
			},
		}}
		EnsureMonitoringResourceWithSpecExistsAndIsAvailable(ctx, k8sClient, monitoringResourceSpec)
		createAndReconcileOperatorConfigurationWithTlsExport()
		p := reconciler.exportTlsReferencePredicate()

		Expect(p.Create(event.CreateEvent{Object: configMap(OperatorNamespace, "ca-bundle", nil)})).To(BeTrue())
		Expect(p.Delete(event.DeleteEvent{Object: configMap(OperatorNamespace, "ca-bundle", nil)})).To(BeTrue())
		Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "client-cert", nil)})).To(BeTrue())
		Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "namespace-ca", nil)})).To(BeTrue())

		Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "ca-bundle", nil)})).To(BeFalse())
		Expect(p.Create(event.CreateEvent{Object: configMap(OperatorNamespace, "client-cert", nil)})).To(BeFalse())
		Expect(p.Create(event.CreateEvent{Object: configMap(OperatorNamespace, "other", nil)})).To(BeFalse())
		Expect(p.Create(event.CreateEvent{Object: configMap(TestNamespaceName, "ca-bundle", nil)})).To(BeFalse())
		Expect(p.Create(event.CreateEvent{Object: secret(TestNamespaceName, "namespace-ca", nil)})).To(BeFalse())
	})

	It("should match the referenced secrets and config maps of the operator configuration without a collector manager", func() {
		reconciler.collectorManager = nil
		createAndReconcileOperatorConfigurationWithTlsExport()
		p := reconciler.exportTlsReferencePredicate()

		Expect(p.Create(event.CreateEvent{Object: configMap(OperatorNamespace, "ca-bundle", nil)})).To(BeTrue())
		Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "client-cert", nil)})).To(BeTrue())
		Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "other", nil)})).To(BeFalse())
	})

	It("should not match any secret or config map after the operator configuration resource has been deleted", func() {
		reconciler.collectorManager = nil
		createAndReconcileOperatorConfigurationWithTlsExport()
		RemoveOperatorConfigurationResource(ctx, k8sClient)
		triggerOperatorConfigurationReconcileRequest(ctx, reconciler, OperatorConfigurationResourceName)
		p := reconciler.exportTlsReferencePredicate()

		Expect(p.Create(event.CreateEvent{Object: configMap(OperatorNamespace, "ca-bundle", nil)})).To(BeFalse())
		Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "client-cert", nil)})).To(BeFalse())
	})

	It("should only match updates that change the value of a referenced key", func() {
		createAndReconcileOperatorConfigurationWithTlsExport()
		p := reconciler.exportTlsReferencePredicate()

		Expect(p.Update(event.UpdateEvent{
			ObjectOld: configMap(OperatorNamespace, "ca-bundle", map[string]string{"ca.crt": "ca-1"}),
			ObjectNew: configMap(OperatorNamespace, "ca-bundle", map[string]string{"ca.crt": "ca-2"}),
		})).To(BeTrue())
		Expect(p.Update(event.UpdateEvent{
			ObjectOld: configMap(OperatorNamespace, "ca-bundle", nil),
			ObjectNew: configMap(OperatorNamespace, "ca-bundle", map[string]string{"ca.crt": "ca-1"}),
		})).To(BeTrue())
		Expect(p.Update(event.UpdateEvent{
			ObjectOld: secret(OperatorNamespace, "client-cert", map[string]string{"tls.crt": "c1", "tls.key": "k1"}),
			ObjectNew: secret(OperatorNamespace, "client-cert", map[string]string{"tls.crt": "c1", "tls.key": "k2"}),
		})).To(BeTrue())

		Expect(p.Update(event.UpdateEvent{
			ObjectOld: configMap(OperatorNamespace, "ca-bundle", map[string]string{"ca.crt": "ca-1", "other": "1"}),
			ObjectNew: configMap(OperatorNamespace, "ca-bundle", map[string]string{"ca.crt": "ca-1", "other": "2"}),
		})).To(BeFalse())
		Expect(p.Update(event.UpdateEvent{
			ObjectOld: secret(OperatorNamespace, "client-cert", map[string]string{"tls.crt": "c1", "tls.key": "k1"}),
			ObjectNew: secret(OperatorNamespace, "client-cert", map[string]string{"tls.crt": "c1", "tls.key": "k1"}),
		})).To(BeFalse())
	})

	It("should map an event to a reconcile request for the operator configuration resource", func() {
		Expect(reconciler.exportTlsReferenceRequests(ctx, secret(OperatorNamespace, "client-cert", nil))).To(BeEmpty())

		CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, OperatorConfigurationResourceDefaultSpec)
		Expect(reconciler.exportTlsReferenceRequests(ctx, secret(OperatorNamespace, "client-cert", nil))).To(
			Equal([]reconcile.Request{{NamespacedName: types.NamespacedName{Name: OperatorConfigurationResourceName}}}))
	})
})
