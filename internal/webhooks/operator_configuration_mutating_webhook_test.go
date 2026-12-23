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

type monitoringTemplateTestConfig struct {
	autoMonitorNamespacesEnabled bool
	telemetryCollectionEnabled   bool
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
				g.Expect(spec.KubectlConnector.Enabled).To(BeNil())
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
				KubectlConnector: dash0v1alpha1.KubectlConnector{
					Enabled: enabled,
				},
			}

			_, errorResponse := operatorConfigurationMutatingWebhookHandler.
				normalizeOperatorConfigurationResourceSpec(admission.Request{}, &spec, logger)

			Expect(errorResponse).To(BeNil())
			Expect(spec.KubectlConnector.Enabled).To(Equal(enabled))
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

	DescribeTable("should add an empty monitoring template, but not set defaults for its fields",
		func(testConfig monitoringTemplateTestConfig) {
			spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
				TelemetryCollection: dash0v1alpha1.TelemetryCollection{
					Enabled: new(testConfig.telemetryCollectionEnabled),
				},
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
			monitoringTemplateTestConfig{
				autoMonitorNamespacesEnabled: false,
				telemetryCollectionEnabled:   true,
				template:                     nil,
				wanted:                       nil,
			}),
		Entry("if automatic namespace monitoring is disabled but there is a template, leave it unchanged",
			monitoringTemplateTestConfig{
				autoMonitorNamespacesEnabled: false,
				telemetryCollectionEnabled:   true,
				template: &dash0v1alpha1.MonitoringTemplate{
					ObjectMeta: metav1.ObjectMeta{
						Name: "monitoring",
					},
				},
				wanted: &dash0v1alpha1.MonitoringTemplate{
					ObjectMeta: metav1.ObjectMeta{
						Name: "monitoring",
					},
				},
			}),
		Entry("given no monitoring template, add an empty one",
			monitoringTemplateTestConfig{
				autoMonitorNamespacesEnabled: true,
				telemetryCollectionEnabled:   true,
				template:                     nil,
				wanted:                       &dash0v1alpha1.MonitoringTemplate{},
			}),
		Entry("given no monitoring template and telemetry collection is disabled, add an empty one",
			monitoringTemplateTestConfig{
				autoMonitorNamespacesEnabled: true,
				telemetryCollectionEnabled:   false,
				template:                     nil,
				wanted:                       &dash0v1alpha1.MonitoringTemplate{},
			}),
		Entry("given an empty monitoring template, leave it empty",
			monitoringTemplateTestConfig{
				autoMonitorNamespacesEnabled: true,
				telemetryCollectionEnabled:   true,
				template:                     &dash0v1alpha1.MonitoringTemplate{},
				wanted:                       &dash0v1alpha1.MonitoringTemplate{},
			}),
		Entry("given a partial monitoring template, leave the unset fields unset",
			monitoringTemplateTestConfig{
				autoMonitorNamespacesEnabled: true,
				telemetryCollectionEnabled:   true,
				template: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						LogCollection: dash0common.LogCollection{
							Enabled: new(false),
						},
					},
				},
				wanted: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						LogCollection: dash0common.LogCollection{
							Enabled: new(false),
						},
					},
				},
			}),
		Entry("given a monitoring template with all attributes set to non-default values, leave them unchanged",
			monitoringTemplateTestConfig{
				autoMonitorNamespacesEnabled: true,
				telemetryCollectionEnabled:   true,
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
		Entry("given explicit telemetry-related settings and telemetry collection is disabled, leave them unchanged",
			monitoringTemplateTestConfig{
				autoMonitorNamespacesEnabled: true,
				telemetryCollectionEnabled:   false,
				template: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeAll,
						},
						LogCollection: dash0common.LogCollection{
							Enabled: new(true),
						},
					},
				},
				wanted: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeAll,
						},
						LogCollection: dash0common.LogCollection{
							Enabled: new(true),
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

var _ = Describe("The mutating webhook for the operator configuration resource and the deprecated agent0Connector fields", func() {
	// The CRD schema of the deprecated fields does not describe their content, so the webhook is what keeps wrong
	// types from being stored.
	DescribeTable("should deny wrong-typed values and unknown keys",
		func(specJson string, expectedMessage string) {
			request := admission.Request{
				AdmissionRequest: admissionv1.AdmissionRequest{
					Name:      OperatorConfigurationResourceName,
					Operation: admissionv1.Create,
					Object: runtime.RawExtension{
						Raw: []byte(`{"apiVersion":"operator.dash0.com/v1alpha1","kind":"Dash0OperatorConfiguration",` +
							`"metadata":{"name":"` + OperatorConfigurationResourceName + `"},"spec":` + specJson + `}`),
					},
				},
			}

			response := NewOperatorConfigurationMutatingWebhookHandler(k8sClient).Handle(ctx, request)

			Expect(response.Allowed).To(BeFalse())
			Expect(response.Result.Message).To(ContainSubstring(expectedMessage))
		},
		Entry("spec.agent0Connector.enabled is a string",
			`{"agent0Connector":{"enabled":"yes"}}`, "spec.agent0Connector.enabled of type bool"),
		Entry("spec.agent0Connector is a string",
			`{"agent0Connector":"oops"}`, "spec.agent0Connector of type v1alpha1.KubectlConnector"),
		Entry("spec.components.agent0Connector.maxConcurrentCommands is a string",
			`{"components":{"agent0Connector":{"maxConcurrentCommands":"abc"}}}`,
			"spec.components.agent0Connector.maxConcurrentCommands of type int32"),
		Entry("spec.components.agent0Connector.allowedKubectlCommands.get is a string",
			`{"components":{"agent0Connector":{"allowedKubectlCommands":{"get":"no"}}}}`,
			"spec.components.agent0Connector.allowedKubectlCommands.get of type bool"),
		Entry("spec.agent0Connector has an unknown key",
			`{"agent0Connector":{"enabld":false}}`, `spec.agent0Connector: json: unknown field "enabld"`),
		Entry("spec.components.agent0Connector has an unknown key",
			`{"components":{"agent0Connector":{"maxConcurrentCmds":3}}}`,
			`spec.components.agent0Connector: json: unknown field "maxConcurrentCmds"`),
		Entry("spec.components.agent0Connector.allowedKubectlCommands has an unknown key",
			`{"components":{"agent0Connector":{"allowedKubectlCommands":{"bogus":true}}}}`,
			`spec.components.agent0Connector: json: unknown field "bogus"`),
		Entry("spec.components.agent0Connector.containerResources has an unknown key",
			`{"components":{"agent0Connector":{"containerResources":{"limit":{"memory":"1Gi"}}}}}`,
			`spec.components.agent0Connector: json: unknown field "limit"`),
	)

	DescribeTable("should allow valid deprecated fields",
		func(specJson string) {
			request := admission.Request{
				AdmissionRequest: admissionv1.AdmissionRequest{
					Name:      OperatorConfigurationResourceName,
					Operation: admissionv1.Create,
					Object: runtime.RawExtension{
						Raw: []byte(`{"apiVersion":"operator.dash0.com/v1alpha1","kind":"Dash0OperatorConfiguration",` +
							`"metadata":{"name":"` + OperatorConfigurationResourceName + `"},"spec":` + specJson + `}`),
					},
				},
			}

			response := NewOperatorConfigurationMutatingWebhookHandler(k8sClient).Handle(ctx, request)

			Expect(response.Allowed).To(BeTrue())
		},
		Entry("spec.agent0Connector.enabled", `{"agent0Connector":{"enabled":false}}`),
		Entry("every kind of key in spec.components.agent0Connector",
			`{"components":{"agent0Connector":{"maxConcurrentCommands":3,"enablePprof":true,`+
				`"allowedKubectlCommands":{"get":true,"logs":true},`+
				`"containerResources":{"limits":{"memory":"320Mi"},"requests":{"memory":"96Mi"},"gomemlimit":"190MiB"},`+
				`"labels":{"a":"b"},"annotations":{"a":"b"},"podLabels":{"a":"b"},"podAnnotations":{"a":"b"},`+
				`"tolerations":[{"key":"k","operator":"Exists"}],`+
				`"nodeAffinity":{"requiredDuringSchedulingIgnoredDuringExecution":{"nodeSelectorTerms":[]}}}}}`),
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
