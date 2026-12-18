// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	EndpointHttpTest = "https://endpoint.backend.com:4318"
	apiEndpointTest  = "https://api.dash0.com"
)

var (
	SecretRefTest = dash0common.SecretRef{
		Name: "secret-ref",
		Key:  "key",
	}
)

var _ = Describe("v1alpha1 Dash0 operator configuration CRD", func() {

	Describe("cloneAndRedact", func() {

		It("should clear ManagedFields", func() {
			original := Dash0OperatorConfiguration{}
			original.ManagedFields = []metav1.ManagedFieldsEntry{{Manager: "some-manager"}}

			redacted := original.cloneAndRedact()

			Expect(redacted.ManagedFields).To(BeNil())
			Expect(original.ManagedFields).To(HaveLen(1))
		})

		It("should handle a resource with no exports", func() {
			original := Dash0OperatorConfiguration{}

			redacted := original.cloneAndRedact()

			Expect(redacted.Spec.Exports).To(BeEmpty())
		})

		It("should redact the Dash0 token", func() {
			token := "my-secret-token"
			original := Dash0OperatorConfiguration{
				Spec: Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{{
						Dash0: &dash0common.Dash0Configuration{
							Endpoint: EndpointDash0Test,
							Authorization: dash0common.Authorization{
								Token: &token,
							},
						},
					}},
				},
			}

			redacted := original.cloneAndRedact()

			Expect(*redacted.Spec.Exports[0].Dash0.Authorization.Token).To(Equal("<redacted>"))
			Expect(*original.Spec.Exports[0].Dash0.Authorization.Token).To(Equal("my-secret-token"))
		})

		It("should redact the token of a Dash0 API connection", func() {
			token := "my-secret-token"
			original := Dash0OperatorConfiguration{
				Spec: Dash0OperatorConfigurationSpec{
					Dash0Api: []dash0common.Dash0ApiConfiguration{{
						Endpoint:      apiEndpointTest,
						Authorization: dash0common.Authorization{Token: &token},
					}},
				},
			}

			redacted := original.cloneAndRedact()

			Expect(*redacted.Spec.Dash0Api[0].Authorization.Token).To(Equal("<redacted>"))
			Expect(*original.Spec.Dash0Api[0].Authorization.Token).To(Equal("my-secret-token"))
		})

		It("should redact a synthetics-worker instance's literal authorization token", func() {
			token := "my-secret-token"
			original := Dash0OperatorConfiguration{
				Spec: Dash0OperatorConfigurationSpec{
					SyntheticsWorker: SyntheticsWorker{
						Instances: []SyntheticsWorkerInstance{
							{LocationID: "a", Authorization: &dash0common.Authorization{Token: &token}},
						},
					},
				},
			}

			redacted := original.cloneAndRedact()

			Expect(*redacted.Spec.SyntheticsWorker.Instances[0].Authorization.Token).To(Equal("<redacted>"))
			Expect(*original.Spec.SyntheticsWorker.Instances[0].Authorization.Token).To(Equal("my-secret-token"))
		})

		It("should not redact a synthetics-worker instance that uses a SecretRef instead of a token", func() {
			original := Dash0OperatorConfiguration{
				Spec: Dash0OperatorConfigurationSpec{
					SyntheticsWorker: SyntheticsWorker{
						Instances: []SyntheticsWorkerInstance{
							{LocationID: "a", Authorization: &dash0common.Authorization{SecretRef: new(SecretRefTest)}},
						},
					},
				},
			}

			redacted := original.cloneAndRedact()

			Expect(redacted.Spec.SyntheticsWorker.Instances[0].Authorization.Token).To(BeNil())
			Expect(redacted.Spec.SyntheticsWorker.Instances[0].Authorization.SecretRef).ToNot(BeNil())
		})

		It("should drop the kubectl last-applied-configuration annotation, which may embed a plaintext token", func() {
			lastApplied := `{"spec":{"exports":[{"dash0":{"authorization":{"token":"my-secret-token"}}}]}}`
			original := Dash0OperatorConfiguration{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						"kubectl.kubernetes.io/last-applied-configuration": lastApplied,
						"some-other-annotation":                            "keep-me",
					},
				},
			}

			redacted := original.cloneAndRedact()

			Expect(redacted.Annotations).ToNot(HaveKey("kubectl.kubernetes.io/last-applied-configuration"))
			Expect(redacted.Annotations["some-other-annotation"]).To(Equal("keep-me"))
			// the original resource must not be mutated
			Expect(original.Annotations).To(HaveKeyWithValue("kubectl.kubernetes.io/last-applied-configuration", lastApplied))
		})

		It("should not redact a Dash0 export that uses a SecretRef instead of a token", func() {
			original := Dash0OperatorConfiguration{
				Spec: Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{{
						Dash0: &dash0common.Dash0Configuration{
							Endpoint: EndpointDash0Test,
							Authorization: dash0common.Authorization{
								SecretRef: new(SecretRefTest),
							},
						},
					}},
				},
			}

			redacted := original.cloneAndRedact()

			Expect(redacted.Spec.Exports[0].Dash0.Authorization.Token).To(BeNil())
			Expect(redacted.Spec.Exports[0].Dash0.Authorization.SecretRef).ToNot(BeNil())
			Expect(redacted.Spec.Exports[0].Dash0.Authorization.SecretRef.Name).To(Equal(SecretRefTest.Name))
		})

		It("should redact HTTP header values", func() {
			original := Dash0OperatorConfiguration{
				Spec: Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{{
						Http: &dash0common.HttpConfiguration{
							Endpoint: EndpointHttpTest,
							Headers: []dash0common.Header{
								{Name: "Authorization", Value: "Bearer secret-token"},
								{Name: "X-Custom-Header", Value: "another-secret"},
							},
						},
					}},
				},
			}

			redacted := original.cloneAndRedact()

			Expect(redacted.Spec.Exports[0].Http.Headers[0].Name).To(Equal("Authorization"))
			Expect(redacted.Spec.Exports[0].Http.Headers[0].Value).To(Equal("<redacted>"))
			Expect(redacted.Spec.Exports[0].Http.Headers[1].Name).To(Equal("X-Custom-Header"))
			Expect(redacted.Spec.Exports[0].Http.Headers[1].Value).To(Equal("<redacted>"))
			Expect(original.Spec.Exports[0].Http.Headers[0].Value).To(Equal("Bearer secret-token"))
			Expect(original.Spec.Exports[0].Http.Headers[1].Value).To(Equal("another-secret"))
		})

		It("should redact gRPC header values", func() {
			original := Dash0OperatorConfiguration{
				Spec: Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{{
						Grpc: &dash0common.GrpcConfiguration{
							Endpoint: EndpointHttpTest,
							Headers: []dash0common.Header{
								{Name: "Authorization", Value: "Bearer secret-token"},
							},
						},
					}},
				},
			}

			redacted := original.cloneAndRedact()

			Expect(redacted.Spec.Exports[0].Grpc.Headers[0].Name).To(Equal("Authorization"))
			Expect(redacted.Spec.Exports[0].Grpc.Headers[0].Value).To(Equal("<redacted>"))
			Expect(original.Spec.Exports[0].Grpc.Headers[0].Value).To(Equal("Bearer secret-token"))
		})

		It("should leave secret-backed header references intact", func() {
			original := Dash0OperatorConfiguration{
				Spec: Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{{
						Grpc: &dash0common.GrpcConfiguration{
							Endpoint: EndpointHttpTest,
							Headers: []dash0common.Header{
								{Name: "X-Api-Key", ValueFrom: &dash0common.HeaderValueFrom{
									SecretKeyRef: &dash0common.SecretKeySelector{Name: "my-secret", Key: "api-key"},
								}},
							},
						},
					}},
				},
			}

			redacted := original.cloneAndRedact()

			Expect(redacted.Spec.Exports[0].Grpc.Headers[0].Name).To(Equal("X-Api-Key"))
			Expect(redacted.Spec.Exports[0].Grpc.Headers[0].Value).To(BeEmpty())
			Expect(redacted.Spec.Exports[0].Grpc.Headers[0].ValueFrom).ToNot(BeNil())
			Expect(redacted.Spec.Exports[0].Grpc.Headers[0].ValueFrom.SecretKeyRef.Name).To(Equal("my-secret"))
			Expect(redacted.Spec.Exports[0].Grpc.Headers[0].ValueFrom.SecretKeyRef.Key).To(Equal("api-key"))
		})
	})

	Describe("Dash0 API connections", func() {
		token := "token"
		dash0ExportWithApiEndpoint := func(apiEndpoint string, dataset string) dash0common.Export {
			return dash0common.Export{
				Dash0: &dash0common.Dash0Configuration{
					Endpoint:      EndpointDash0Test,
					Dataset:       dataset,
					Authorization: dash0common.Authorization{Token: &token},
					ApiEndpoint:   apiEndpoint,
				},
			}
		}

		It("should return no connections if neither dash0Api nor apiEndpoint is set", func() {
			resource := Dash0OperatorConfiguration{
				Spec: Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{dash0ExportWithApiEndpoint("", "")},
				},
			}
			Expect(resource.EffectiveDash0ApiConfigurations()).To(BeEmpty())
			Expect(resource.HasDash0ApiAccessConfigured()).To(BeFalse())
		})

		It("should use dash0Api if it is set", func() {
			dash0Api := []dash0common.Dash0ApiConfiguration{
				{Endpoint: "https://api-1.dash0.com", Authorization: dash0common.Authorization{Token: &token}},
				{Endpoint: "https://api-2.dash0.com", Authorization: dash0common.Authorization{Token: &token}},
			}
			resource := Dash0OperatorConfiguration{
				Spec: Dash0OperatorConfigurationSpec{
					Dash0Api: dash0Api,
				},
			}
			Expect(resource.EffectiveDash0ApiConfigurations()).To(Equal(dash0Api))
			Expect(resource.HasDash0ApiAccessConfigured()).To(BeTrue())
		})

		It("should derive the connections from the deprecated apiEndpoint if dash0Api is not set", func() {
			resource := Dash0OperatorConfiguration{
				Spec: Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{
						{Grpc: &dash0common.GrpcConfiguration{Endpoint: "otelcol:4317"}},
						dash0ExportWithApiEndpoint("", ""),
						dash0ExportWithApiEndpoint("https://api-2.dash0.com", "dataset-2"),
					},
				},
			}
			Expect(resource.EffectiveDash0ApiConfigurations()).To(Equal([]dash0common.Dash0ApiConfiguration{{
				Endpoint:      "https://api-2.dash0.com",
				Dataset:       "dataset-2",
				Authorization: dash0common.Authorization{Token: &token},
			}}))
			Expect(resource.HasDash0ApiAccessConfigured()).To(BeTrue())
		})
	})

	Describe("KubectlConnector#IsEnabled", func() {

		DescribeTable("should require the Helm value and let the resource opt out",
			func(enabled *bool, enabledViaHelm bool, expected bool) {
				kubectlConnector := KubectlConnector{Enabled: enabled}

				Expect(kubectlConnector.IsEnabled(enabledViaHelm)).To(Equal(expected))
			},
			Entry("unset, enabled via Helm: enabled", nil, true, true),
			Entry("unset, disabled via Helm: disabled", nil, false, false),
			Entry("explicitly true, enabled via Helm: enabled", ptr.To(true), true, true),
			Entry("explicitly true, disabled via Helm: disabled, the Helm value is required",
				ptr.To(true), false, false),
			Entry("explicitly false, enabled via Helm: disabled, the resource opts out",
				ptr.To(false), true, false),
			Entry("explicitly false, disabled via Helm: disabled", ptr.To(false), false, false),
		)
	})

	Describe("EffectiveKubectlConnector", func() {

		DescribeTable("should fall back to the deprecated spec.agent0Connector, which the new field overrules",
			func(kubectlConnector *bool, agent0Connector *bool, expected *bool) {
				spec := Dash0OperatorConfigurationSpec{
					KubectlConnector: KubectlConnector{Enabled: kubectlConnector},
					Agent0Connector:  KubectlConnector{Enabled: agent0Connector},
				}

				Expect(spec.EffectiveKubectlConnector().Enabled).To(Equal(expected))
			},
			Entry("neither set: unset", nil, nil, nil),
			Entry("only the new field set to true", ptr.To(true), nil, ptr.To(true)),
			Entry("only the old field set to false: the opt-out survives the rename", nil, ptr.To(false), ptr.To(false)),
			Entry("only the old field set to true", nil, ptr.To(true), ptr.To(true)),
			Entry("both set, the new field is false", ptr.To(false), ptr.To(true), ptr.To(false)),
			Entry("both set, the new field is true", ptr.To(true), ptr.To(false), ptr.To(true)),
		)

		It("should read the components of the deprecated field, and let kubectlConnector take precedence as a whole",
			func() {
				legacy := &KubectlConnectorSettings{MaxConcurrentCommands: ptr.To(int32(3))}
				current := &KubectlConnectorSettings{EnablePprof: ptr.To(true)}

				settings, field := (&OperatorConfigurationComponents{Agent0Connector: legacy}).EffectiveKubectlConnector()
				Expect(settings).To(BeIdenticalTo(legacy))
				Expect(field).To(Equal("agent0Connector"))

				settings, field = (&OperatorConfigurationComponents{
					KubectlConnector: current,
					Agent0Connector:  legacy,
				}).EffectiveKubectlConnector()
				Expect(settings).To(BeIdenticalTo(current))
				Expect(field).To(Equal("kubectlConnector"))

				settings, field = (&OperatorConfigurationComponents{}).EffectiveKubectlConnector()
				Expect(settings).To(BeNil())
				Expect(field).To(Equal("kubectlConnector"))
			})
	})

	Describe("SetKubectlConnectorStatus", func() {

		It("should write the status to the new and to the deprecated field", func() {
			resource := &Dash0OperatorConfiguration{}

			changed := resource.SetKubectlConnectorStatus(true, "Deployed", "message")

			Expect(changed).To(BeTrue())
			Expect(resource.Status.KubectlConnector).ToNot(BeNil())
			Expect(resource.Status.KubectlConnector.Deployed).To(BeTrue())
			Expect(resource.Status.Agent0Connector).To(Equal(resource.Status.KubectlConnector))
			Expect(resource.Status.Agent0Connector).ToNot(BeIdenticalTo(resource.Status.KubectlConnector))
		})

		It("should not report a change when the status of an older operator version is unchanged", func() {
			previousTransition := metav1.NewTime(metav1.Now().Add(-time.Hour))
			resource := &Dash0OperatorConfiguration{
				Status: Dash0OperatorConfigurationStatus{
					Agent0Connector: &KubectlConnectorStatus{
						Deployed:           true,
						Reason:             "Deployed",
						LastTransitionTime: previousTransition,
					},
				},
			}

			changed := resource.SetKubectlConnectorStatus(true, "Deployed", "message")

			Expect(changed).To(BeFalse())
			Expect(resource.Status.KubectlConnector.LastTransitionTime).To(Equal(previousTransition))
			Expect(resource.Status.Agent0Connector.Message).To(Equal("message"))
		})

		It("should report a change when the status of an older operator version differs", func() {
			resource := &Dash0OperatorConfiguration{
				Status: Dash0OperatorConfigurationStatus{
					Agent0Connector: &KubectlConnectorStatus{Deployed: true, Reason: "Deployed"},
				},
			}

			Expect(resource.SetKubectlConnectorStatus(false, "Disabled", "message")).To(BeTrue())
		})
	})

	Describe("SetSyntheticsWorkerStatus readiness", func() {
		var resource *Dash0OperatorConfiguration

		BeforeEach(func() {
			resource = &Dash0OperatorConfiguration{}
		})

		instance := func(locationID string, ready bool, readyReason string) SyntheticsWorkerInstanceStatus {
			return SyntheticsWorkerInstanceStatus{
				LocationID:  locationID,
				Deployed:    true,
				Ready:       ready,
				ReadyReason: readyReason,
			}
		}

		It("aggregates Ready=true when every instance is ready", func() {
			resource.SetSyntheticsWorkerStatus([]SyntheticsWorkerInstanceStatus{
				instance("a", true, "Ready"),
				instance("b", true, "Ready"),
			})
			Expect(resource.Status.SyntheticsWorker.Ready).To(BeTrue())
			Expect(resource.Status.SyntheticsWorker.ReadyReason).To(Equal("Ready"))
		})

		It("keeps a single instance's reason when only that instance is not ready", func() {
			resource.SetSyntheticsWorkerStatus([]SyntheticsWorkerInstanceStatus{
				instance("a", true, "Ready"),
				instance("b", false, "NoReadyReplicas"),
			})
			Expect(resource.Status.SyntheticsWorker.Ready).To(BeFalse())
			Expect(resource.Status.SyntheticsWorker.ReadyReason).To(Equal("NoReadyReplicas"))
		})

		It("reports PartiallyReady when instances are not ready for different reasons", func() {
			resource.SetSyntheticsWorkerStatus([]SyntheticsWorkerInstanceStatus{
				instance("a", false, "NoReadyReplicas"),
				instance("b", false, "PartiallyReady"),
			})
			Expect(resource.Status.SyntheticsWorker.Ready).To(BeFalse())
			Expect(resource.Status.SyntheticsWorker.ReadyReason).To(Equal("PartiallyReady"))
		})

		It("reports NoInstancesConfigured when there are no instances", func() {
			resource.SetSyntheticsWorkerStatus(nil)
			Expect(resource.Status.SyntheticsWorker.Ready).To(BeFalse())
			Expect(resource.Status.SyntheticsWorker.ReadyReason).To(Equal("NoInstancesConfigured"))
		})

		It("reports changed only on a readiness transition, not on repeating the same outcome", func() {
			Expect(resource.SetSyntheticsWorkerStatus([]SyntheticsWorkerInstanceStatus{
				instance("a", false, "NoReadyReplicas"),
			})).To(BeTrue())

			Expect(resource.SetSyntheticsWorkerStatus([]SyntheticsWorkerInstanceStatus{
				instance("a", false, "NoReadyReplicas"),
			})).To(BeFalse())

			Expect(resource.SetSyntheticsWorkerStatus([]SyntheticsWorkerInstanceStatus{
				instance("a", true, "Ready"),
			})).To(BeTrue())
		})

		It("reports changed when only readyReplicas/desiredReplicas/message differ, without any outcome transition",
			func() {
				Expect(resource.SetSyntheticsWorkerStatus([]SyntheticsWorkerInstanceStatus{
					{LocationID: "a", Deployed: true, Ready: false, ReadyReason: "NoReadyReplicas", ReadyReplicas: 1, DesiredReplicas: 3},
				})).To(BeTrue())

				Expect(resource.SetSyntheticsWorkerStatus([]SyntheticsWorkerInstanceStatus{
					{LocationID: "a", Deployed: true, Ready: false, ReadyReason: "NoReadyReplicas", ReadyReplicas: 2, DesiredReplicas: 3},
				})).To(BeTrue())
			})
	})

	Describe("aggregateSyntheticsWorkerDeployment", func() {
		instance := func(locationID string, deployed bool, reason string) SyntheticsWorkerInstanceStatus {
			return SyntheticsWorkerInstanceStatus{LocationID: locationID, Deployed: deployed, Reason: reason}
		}

		It("reports the single failing instance's reason when only that instance fails to deploy", func() {
			deployed, reason, _ := aggregateSyntheticsWorkerDeployment([]SyntheticsWorkerInstanceStatus{
				instance("a", true, "Deployed"),
				instance("b", false, "NoAuthorizationToken"),
			})
			Expect(deployed).To(BeFalse())
			Expect(reason).To(Equal("NoAuthorizationToken"))
		})

		It("reports PartiallyDeployed when instances fail to deploy for different reasons", func() {
			deployed, reason, _ := aggregateSyntheticsWorkerDeployment([]SyntheticsWorkerInstanceStatus{
				instance("a", false, "NoAuthorizationToken"),
				instance("b", false, "OperatorMissingPermissions"),
			})
			Expect(deployed).To(BeFalse())
			Expect(reason).To(Equal("PartiallyDeployed"))
		})
	})
})
