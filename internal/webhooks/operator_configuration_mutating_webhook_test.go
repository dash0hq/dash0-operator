// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package webhooks

import (
	"encoding/json"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

type normalizeOperatorConfigurationResourceSpecTestConfig struct {
	spec   dash0v1alpha1.Dash0OperatorConfigurationSpec
	wanted dash0v1alpha1.Dash0OperatorConfigurationSpec
}

type migrateOperatorConfigExportToExportsTestConfig struct {
	operation admissionv1.Operation
	oldSpec   *dash0v1alpha1.Dash0OperatorConfigurationSpec
	spec      dash0v1alpha1.Dash0OperatorConfigurationSpec
	wanted    dash0v1alpha1.Dash0OperatorConfigurationSpec
}

type setMonitoringTemplateDefaultsTestConfig struct {
	autoMonitorNamespacesEnabled bool
	template                     *dash0v1alpha1.MonitoringTemplate
	wanted                       *dash0v1alpha1.MonitoringTemplate
}

type setSyntheticsWorkerInstanceDefaultsTestConfig struct {
	instances []dash0v1alpha1.SyntheticsWorkerInstance
	wanted    []dash0v1alpha1.SyntheticsWorkerInstance
}

var _ = Describe("The mutating webhook for the operator configuration resource", func() {
	logger := logd.FromContext(ctx)

	Describe("when a new operator configuration resource is created", Ordered, func() {
		AfterEach(func() {
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		It("should set defaults", func() {
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: metav1.ObjectMeta{
						Name: "dash0-operator-configuration-test-1",
					},
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					},
				})
			Expect(err).ToNot(HaveOccurred())

			Eventually(func(g Gomega) {
				operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, g)
				spec := operatorConfigurationResource.Spec
				g.Expect(spec.SelfMonitoring.Enabled).To(Equal(new(true)))
				g.Expect(spec.KubernetesInfrastructureMetricsCollection.Enabled).To(Equal(new(true)))
				//nolint:staticcheck
				g.Expect(spec.KubernetesInfrastructureMetricsCollectionEnabled).To(Equal(new(true)))
				g.Expect(spec.CollectPodLabelsAndAnnotations.Enabled).To(Equal(new(true)))
				g.Expect(spec.CollectNamespaceLabelsAndAnnotations.Enabled).To(Equal(new(false)))
				g.Expect(spec.CollectNodeLabelsAndAnnotations.Enabled).To(Equal(new(false)))
				g.Expect(spec.TelemetryCollection.Enabled).To(Equal(new(true)))
				// the mutating webhook does not default agent0Connector.enabled
				g.Expect(spec.Agent0Connector.Enabled).To(BeNil())
			})
		})

		It("should set defaults if telemetry collection is disabled", func() {
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: metav1.ObjectMeta{
						Name: "dash0-operator-configuration-test-1",
					},
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						TelemetryCollection: dash0v1alpha1.TelemetryCollection{
							Enabled: new(false),
						},
					},
				})
			Expect(err).ToNot(HaveOccurred())

			Eventually(func(g Gomega) {
				operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, g)
				spec := operatorConfigurationResource.Spec
				g.Expect(spec.SelfMonitoring.Enabled).To(Equal(new(false)))
				g.Expect(spec.KubernetesInfrastructureMetricsCollection.Enabled).To(Equal(new(false)))
				//nolint:staticcheck
				g.Expect(spec.KubernetesInfrastructureMetricsCollectionEnabled).To(Equal(new(false)))
				g.Expect(spec.CollectPodLabelsAndAnnotations.Enabled).To(Equal(new(false)))
				g.Expect(spec.CollectNamespaceLabelsAndAnnotations.Enabled).To(Equal(new(false)))
				g.Expect(spec.CollectNodeLabelsAndAnnotations.Enabled).To(Equal(new(false)))
				g.Expect(spec.TelemetryCollection.Enabled).To(Equal(new(false)))
			})
		})
	})

	DescribeTable("should normalize the transform spec",
		func(transform *dash0common.Transform, wanted *dash0common.NormalizedTransformSpec) {
			spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Transform: transform,
			}

			_, errorResponse := operatorConfigurationMutatingWebhookHandler.
				normalizeOperatorConfigurationResourceSpec(admission.Request{}, &spec, logger)

			Expect(errorResponse).To(BeNil())
			Expect(spec.NormalizedTransformSpec).To(Equal(wanted))
		},
		Entry("no transform: nothing to normalize", nil, nil),
		Entry("basic config style",
			&dash0common.Transform{
				Traces: []json.RawMessage{
					json.RawMessage(`"truncate_all(span.attributes, 128)"`),
				},
			},
			&dash0common.NormalizedTransformSpec{
				Traces: []dash0common.NormalizedTransformGroup{
					{Statements: []string{"truncate_all(span.attributes, 128)"}},
				},
			},
		),
		Entry("advanced config style",
			&dash0common.Transform{
				Metrics: []json.RawMessage{
					json.RawMessage(
						`{"context":"datapoint","conditions":["metric.name == \"foo\""],` +
							`"statements":["truncate_all(attributes, 128)"]}`),
				},
			},
			&dash0common.NormalizedTransformSpec{
				Metrics: []dash0common.NormalizedTransformGroup{
					{
						Context:    ptr.To("datapoint"),
						Conditions: []string{`metric.name == "foo"`},
						Statements: []string{"truncate_all(attributes, 128)"},
					},
				},
			},
		),
	)

	It("should clear the normalized transform spec when the transform has been removed", func() {
		spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
			NormalizedTransformSpec: &dash0common.NormalizedTransformSpec{
				Traces: []dash0common.NormalizedTransformGroup{
					{Statements: []string{"truncate_all(span.attributes, 128)"}},
				},
			},
		}

		patchRequired, errorResponse := operatorConfigurationMutatingWebhookHandler.
			normalizeOperatorConfigurationResourceSpec(admission.Request{}, &spec, logger)

		Expect(errorResponse).To(BeNil())
		Expect(patchRequired).To(BeTrue())
		Expect(spec.NormalizedTransformSpec).To(BeNil())
	})

	DescribeTable("should never modify agent0Connector.enabled",
		func(enabled *bool) {
			spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Agent0Connector: dash0v1alpha1.Agent0Connector{
					Enabled: enabled,
				},
			}

			_, errorResponse := operatorConfigurationMutatingWebhookHandler.
				normalizeOperatorConfigurationResourceSpec(admission.Request{}, &spec, logger)

			Expect(errorResponse).To(BeNil())
			Expect(spec.Agent0Connector.Enabled).To(Equal(enabled))
		},
		Entry("unset: stays unset, so the operator resolves it against the Helm value", nil),
		Entry("explicitly false: kept", new(false)),
		Entry("explicitly true: kept", new(true)),
	)

	DescribeTable("should normalize the resource spec", func(testConfig normalizeOperatorConfigurationResourceSpecTestConfig) {
		spec := testConfig.spec
		_, errorResponse := operatorConfigurationMutatingWebhookHandler.normalizeOperatorConfigurationResourceSpec(
			admission.Request{},
			&spec,
			logger,
		)
		Expect(errorResponse).To(BeNil())
		Expect(spec).To(Equal(testConfig.wanted))
	},
		Entry("given an empty spec, set all default values",
			normalizeOperatorConfigurationResourceSpecTestConfig{
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(true),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(true),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(true),
					},
				},
			}),
		Entry("given empty structs, set all default values",
			normalizeOperatorConfigurationResourceSpecTestConfig{
				// This is actully the same test case as before, given how the default values for a structs work in Go.
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{},
					CollectPodLabelsAndAnnotations:            dash0v1alpha1.CollectPodLabelsAndAnnotations{},
					TelemetryCollection:                       dash0v1alpha1.TelemetryCollection{},
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(true),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(true),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(true),
					},
				},
			}),
		Entry("given telemetry collection disabled, set most other flags to false",
			normalizeOperatorConfigurationResourceSpecTestConfig{
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						// self-monitoring does not depend on the telemetry collection flag
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(false),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(false),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			}),
		Entry("given telemetry collection disabled & empty structs, set most other flags to false",
			normalizeOperatorConfigurationResourceSpecTestConfig{
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{},
					CollectPodLabelsAndAnnotations:            dash0v1alpha1.CollectPodLabelsAndAnnotations{},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(false),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(false),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			}),
		Entry("given telemetry collection absent & individual flags disabled, set telemetry collection to true and leave other flags as provided",
			normalizeOperatorConfigurationResourceSpecTestConfig{
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(false),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(false),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(false),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(false),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(false),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(false),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(true),
					},
				},
			}),
		Entry("given telemetry collection enabled explicitly & individual flags disabled, leave everything as provided",
			normalizeOperatorConfigurationResourceSpecTestConfig{
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(false),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(false),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(false),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(true),
					},
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(false),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(false),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(false),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(true),
					},
				},
			}),
		Entry("given telemetry collection enabled implicitly & individual flags enabled, enable telemetry collection",
			normalizeOperatorConfigurationResourceSpecTestConfig{
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(false),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(true),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(true),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(true),
					},
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(false),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(true),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(true),
					},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(true),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(true),
					},
				},
			}),
		Entry("given telemetry collection disabled & individual flags enabled, do nothing",
			// This is an invalid combination, but the validation is not handled in
			// normalizeOperatorConfigurationResourceSpecTestConfig but the validation webhook, so here we are just
			// testing that the normalization does not change the spec.
			normalizeOperatorConfigurationResourceSpecTestConfig{
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(false),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(true),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(false),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(true),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			}),

		Entry("should migrate deprecated export to exports when only export is set",
			normalizeOperatorConfigurationResourceSpecTestConfig{
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Export: Dash0ExportWithEndpointAndToken(),
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Export:  nil,
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(true),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(true),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(true),
					},
				},
			}),
		Entry("should not modify exports when only exports is set",
			normalizeOperatorConfigurationResourceSpecTestConfig{
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Export:  nil,
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(true),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(true),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(true),
					},
				},
			}),
		Entry("CREATE: should clear export and keep exports when both are set",
			normalizeOperatorConfigurationResourceSpecTestConfig{
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Export:  Dash0ExportWithEndpointAndToken(),
					Exports: []dash0common.Export{*GrpcExportTest()},
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					// export is cleared, exports is kept as-is
					Export:  nil,
					Exports: []dash0common.Export{*GrpcExportTest()},
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(true),
					},
					KubernetesInfrastructureMetricsCollectionEnabled: new(true),
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(true),
					},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(false),
					},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(false),
					},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(false),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(true),
					},
				},
			}),
	)

	It("should default the instrumentWorkloads.mode of the monitoring template to none if workload instrumentation is disabled", func() {
		spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
			AutoMonitorNamespaces: dash0v1alpha1.AutoMonitorNamespaces{
				Enabled: new(true),
			},
		}
		_, errorResponse := NewOperatorConfigurationMutatingWebhookHandler(k8sClient, false).
			normalizeOperatorConfigurationResourceSpec(admission.Request{}, &spec, logger)
		Expect(errorResponse).To(BeNil())
		Expect(spec.MonitoringTemplate).ToNot(BeNil())
		Expect(spec.MonitoringTemplate.Spec.InstrumentWorkloads.Mode).To(Equal(dash0common.InstrumentWorkloadsModeNone))
		Expect(spec.MonitoringTemplate.Spec.InstrumentWorkloads.LabelSelector).To(Equal("dash0.com/enable!=false"))
		Expect(*spec.MonitoringTemplate.Spec.LogCollection.Enabled).To(BeTrue())
	})

	It("should keep an explicit instrumentWorkloads.mode of the monitoring template if workload instrumentation is disabled", func() {
		spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
			AutoMonitorNamespaces: dash0v1alpha1.AutoMonitorNamespaces{
				Enabled: new(true),
			},
			MonitoringTemplate: &dash0v1alpha1.MonitoringTemplate{
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeAll,
					},
				},
			},
		}
		_, errorResponse := NewOperatorConfigurationMutatingWebhookHandler(k8sClient, false).
			normalizeOperatorConfigurationResourceSpec(admission.Request{}, &spec, logger)
		Expect(errorResponse).To(BeNil())
		Expect(spec.MonitoringTemplate.Spec.InstrumentWorkloads.Mode).To(Equal(dash0common.InstrumentWorkloadsModeAll))
	})

	It("should default the telemetry-related settings of the monitoring template to off if telemetry collection is disabled", func() {
		spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
			TelemetryCollection: dash0v1alpha1.TelemetryCollection{
				Enabled: new(false),
			},
			AutoMonitorNamespaces: dash0v1alpha1.AutoMonitorNamespaces{
				Enabled: new(true),
			},
		}
		_, errorResponse := operatorConfigurationMutatingWebhookHandler.normalizeOperatorConfigurationResourceSpec(
			admission.Request{},
			&spec,
			logger,
		)
		Expect(errorResponse).To(BeNil())
		Expect(spec.MonitoringTemplate).To(Equal(&dash0v1alpha1.MonitoringTemplate{
			Spec: dash0v1beta1.Dash0MonitoringSpec{
				InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
					Mode:          dash0common.InstrumentWorkloadsModeNone,
					LabelSelector: "dash0.com/enable!=false",
				},
				LogCollection: dash0common.LogCollection{
					Enabled: new(false),
				},
				EventCollection: dash0common.EventCollection{
					Enabled: new(false),
				},
				PrometheusScraping: dash0common.PrometheusScraping{
					Enabled: new(false),
				},
			},
		}))
	})

	It("should keep explicit telemetry-related settings of the monitoring template if telemetry collection is disabled", func() {
		monitoringTemplate := &dash0v1alpha1.MonitoringTemplate{
			Spec: dash0v1beta1.Dash0MonitoringSpec{
				InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
					Mode:          dash0common.InstrumentWorkloadsModeAll,
					LabelSelector: "dash0.com/enable!=false",
				},
				LogCollection: dash0common.LogCollection{
					Enabled: new(true),
				},
				EventCollection: dash0common.EventCollection{
					Enabled: new(true),
				},
				PrometheusScraping: dash0common.PrometheusScraping{
					Enabled: new(true),
				},
			},
		}
		spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
			TelemetryCollection: dash0v1alpha1.TelemetryCollection{
				Enabled: new(false),
			},
			AutoMonitorNamespaces: dash0v1alpha1.AutoMonitorNamespaces{
				Enabled: new(true),
			},
			MonitoringTemplate: monitoringTemplate.DeepCopy(),
		}
		_, errorResponse := operatorConfigurationMutatingWebhookHandler.normalizeOperatorConfigurationResourceSpec(
			admission.Request{},
			&spec,
			logger,
		)
		Expect(errorResponse).To(BeNil())
		Expect(spec.MonitoringTemplate).To(Equal(monitoringTemplate))
	})

	DescribeTable("should set monitoring template defaults", func(testConfig setMonitoringTemplateDefaultsTestConfig) {
		spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
			AutoMonitorNamespaces: dash0v1alpha1.AutoMonitorNamespaces{
				Enabled: new(testConfig.autoMonitorNamespacesEnabled),
			},
			MonitoringTemplate: testConfig.template,
		}
		_, errorResponse := operatorConfigurationMutatingWebhookHandler.normalizeOperatorConfigurationResourceSpec(
			admission.Request{},
			&spec,
			logger,
		)
		Expect(errorResponse).To(BeNil())
		Expect(spec.MonitoringTemplate).To(Equal(testConfig.wanted))
	},
		Entry("if automatic namespace monitoring is disabled and template is nil, do nothing",
			setMonitoringTemplateDefaultsTestConfig{
				autoMonitorNamespacesEnabled: false,
				template:                     nil,
				wanted:                       nil,
			}),
		Entry("if automatic namespace monitoring is disabled but there is a template, set all monitoring template defaults",
			setMonitoringTemplateDefaultsTestConfig{
				autoMonitorNamespacesEnabled: false,
				template: &dash0v1alpha1.MonitoringTemplate{
					ObjectMeta: metav1.ObjectMeta{
						Name: "monitoring",
					},
				},
				wanted: &dash0v1alpha1.MonitoringTemplate{
					ObjectMeta: metav1.ObjectMeta{
						Name: "monitoring",
					},
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode:          dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
							LabelSelector: "dash0.com/enable!=false",
						},
						LogCollection: dash0common.LogCollection{
							Enabled: new(true),
						},
						EventCollection: dash0common.EventCollection{
							Enabled: new(true),
						},
						PrometheusScraping: dash0common.PrometheusScraping{
							Enabled: new(true),
						},
					},
				},
			}),
		Entry("given no MonitoringTemplate, set all monitoring template defaults",
			setMonitoringTemplateDefaultsTestConfig{
				autoMonitorNamespacesEnabled: true,
				template:                     nil,
				wanted: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode:          dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
							LabelSelector: "dash0.com/enable!=false",
						},
						LogCollection: dash0common.LogCollection{
							Enabled: new(true),
						},
						EventCollection: dash0common.EventCollection{
							Enabled: new(true),
						},
						PrometheusScraping: dash0common.PrometheusScraping{
							Enabled: new(true),
						},
					},
				},
			}),
		Entry("given an empty MonitoringTemplate, set all monitoring template defaults",
			setMonitoringTemplateDefaultsTestConfig{
				autoMonitorNamespacesEnabled: true,
				template:                     &dash0v1alpha1.MonitoringTemplate{},
				wanted: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode:          dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
							LabelSelector: "dash0.com/enable!=false",
						},
						LogCollection: dash0common.LogCollection{
							Enabled: new(true),
						},
						EventCollection: dash0common.EventCollection{
							Enabled: new(true),
						},
						PrometheusScraping: dash0common.PrometheusScraping{
							Enabled: new(true),
						},
					},
				},
			}),
		Entry("given a MonitoringTemplate with all attributes set to non-default values, leave them unchanged",
			setMonitoringTemplateDefaultsTestConfig{
				autoMonitorNamespacesEnabled: true,
				template: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode:          dash0common.InstrumentWorkloadsModeAll,
							LabelSelector: "myapp.com/monitored=true",
						},
						LogCollection: dash0common.LogCollection{
							Enabled: new(false),
						},
						EventCollection: dash0common.EventCollection{
							Enabled: new(false),
						},
						PrometheusScraping: dash0common.PrometheusScraping{
							Enabled: new(false),
						},
					},
				},
				wanted: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode:          dash0common.InstrumentWorkloadsModeAll,
							LabelSelector: "myapp.com/monitored=true",
						},
						LogCollection: dash0common.LogCollection{
							Enabled: new(false),
						},
						EventCollection: dash0common.EventCollection{
							Enabled: new(false),
						},
						PrometheusScraping: dash0common.PrometheusScraping{
							Enabled: new(false),
						},
					},
				},
			}),
	)

	DescribeTable("should default synthetics-worker instance NodeAffinity", func(testConfig setSyntheticsWorkerInstanceDefaultsTestConfig) {
		spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
			SyntheticsWorker: dash0v1alpha1.SyntheticsWorker{
				Instances: testConfig.instances,
			},
		}
		_, errorResponse := operatorConfigurationMutatingWebhookHandler.normalizeOperatorConfigurationResourceSpec(
			admission.Request{},
			&spec,
			logger,
		)
		Expect(errorResponse).To(BeNil())
		Expect(spec.SyntheticsWorker.Instances).To(Equal(testConfig.wanted))
	},
		Entry("given an instance without NodeAffinity, set the default",
			setSyntheticsWorkerInstanceDefaultsTestConfig{
				instances: []dash0v1alpha1.SyntheticsWorkerInstance{
					{LocationID: "location-1"},
				},
				wanted: []dash0v1alpha1.SyntheticsWorkerInstance{
					{LocationID: "location-1", NodeAffinity: defaultSyntheticsWorkerNodeAffinity()},
				},
			}),
		Entry("given an instance with an explicit NodeAffinity, leave it unchanged",
			setSyntheticsWorkerInstanceDefaultsTestConfig{
				instances: []dash0v1alpha1.SyntheticsWorkerInstance{
					{
						LocationID: "location-1",
						NodeAffinity: &corev1.NodeAffinity{
							RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{Key: "custom", Operator: corev1.NodeSelectorOpExists},
										},
									},
								},
							},
						},
					},
				},
				wanted: []dash0v1alpha1.SyntheticsWorkerInstance{
					{
						LocationID: "location-1",
						NodeAffinity: &corev1.NodeAffinity{
							RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{Key: "custom", Operator: corev1.NodeSelectorOpExists},
										},
									},
								},
							},
						},
					},
				},
			}),
		Entry("given multiple instances, default only the ones missing NodeAffinity",
			setSyntheticsWorkerInstanceDefaultsTestConfig{
				instances: []dash0v1alpha1.SyntheticsWorkerInstance{
					{LocationID: "location-1"},
					{
						LocationID: "location-2",
						NodeAffinity: &corev1.NodeAffinity{
							RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{Key: "custom", Operator: corev1.NodeSelectorOpExists},
										},
									},
								},
							},
						},
					},
				},
				wanted: []dash0v1alpha1.SyntheticsWorkerInstance{
					{LocationID: "location-1", NodeAffinity: defaultSyntheticsWorkerNodeAffinity()},
					{
						LocationID: "location-2",
						NodeAffinity: &corev1.NodeAffinity{
							RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
								NodeSelectorTerms: []corev1.NodeSelectorTerm{
									{
										MatchExpressions: []corev1.NodeSelectorRequirement{
											{Key: "custom", Operator: corev1.NodeSelectorOpExists},
										},
									},
								},
							},
						},
					},
				},
			}),
	)

	DescribeTable("should handle export to exports migration on UPDATE",
		func(testConfig migrateOperatorConfigExportToExportsTestConfig) {
			spec := testConfig.spec
			req := toOperatorConfigAdmissionRequestWithOldObject(
				spec,
				testConfig.operation,
				testConfig.oldSpec,
			)
			_, errorResponse := operatorConfigurationMutatingWebhookHandler.normalizeOperatorConfigurationResourceSpec(
				req,
				&spec,
				logger,
			)
			Expect(errorResponse).To(BeNil())
			// Only check export/exports fields; other defaults are tested elsewhere.
			//nolint:staticcheck
			Expect(spec.Export).To(Equal(testConfig.wanted.Export))
			Expect(spec.Exports).To(Equal(testConfig.wanted.Exports))
		},
		Entry("UPDATE: should use export when exports is unchanged from stored resource (three-way merge carry-over)",
			migrateOperatorConfigExportToExportsTestConfig{
				operation: admissionv1.Update,
				oldSpec: &dash0v1alpha1.Dash0OperatorConfigurationSpec{
					// This is what was stored after the previous webhook migration.
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				},
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					// export has the user's new intended value
					Export: GrpcExportTest(),
					// exports is the same as oldSpec.Exports — carried over by three-way merge
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Export: nil,
					// The webhook should use the value from export, not the stale exports.
					Exports: []dash0common.Export{*GrpcExportTest()},
				},
			}),
		Entry("UPDATE: should keep exports when exports has been changed by the user",
			migrateOperatorConfigExportToExportsTestConfig{
				operation: admissionv1.Update,
				oldSpec: &dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				},
				spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Export: HttpExportTest(),
					// exports differs from oldSpec — user intentionally changed it
					Exports: []dash0common.Export{*GrpcExportTest()},
				},
				wanted: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Export:  nil,
					Exports: []dash0common.Export{*GrpcExportTest()},
				},
			}),
	)
})

func toOperatorConfigAdmissionRequestWithOldObject(
	spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	operation admissionv1.Operation,
	oldSpec *dash0v1alpha1.Dash0OperatorConfigurationSpec,
) admission.Request {
	rawJson, err := json.Marshal(dash0v1alpha1.Dash0OperatorConfiguration{
		Spec: spec,
	})
	Expect(err).ToNot(HaveOccurred())

	req := admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			Name:      OperatorConfigurationResourceName,
			Operation: operation,
			Object: runtime.RawExtension{
				Raw: rawJson,
			},
		},
	}

	if oldSpec != nil {
		oldRawJson, err := json.Marshal(dash0v1alpha1.Dash0OperatorConfiguration{
			Spec: *oldSpec,
		})
		Expect(err).ToNot(HaveOccurred())
		req.AdmissionRequest.OldObject = runtime.RawExtension{
			Raw: oldRawJson,
		}
	}

	return req
}
