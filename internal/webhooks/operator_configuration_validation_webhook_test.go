// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package webhooks

import (
	"encoding/json"
	"fmt"
	"net/http"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var _ = Describe("The validation webhook for the operator configuration resource", func() {

	AfterEach(func() {
		DeleteAllOperatorConfigurationResources(ctx, k8sClient)
	})

	It("should reject a new operator configuration resource if there already is one in the cluster", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: metav1.ObjectMeta{
					Name: "dash0-operator-configuration-test-1",
				},
				Spec: OperatorConfigurationResourceDefaultSpec,
			})
		Expect(err).ToNot(HaveOccurred())

		_, err = CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: metav1.ObjectMeta{
					Name: "dash0-operator-configuration-test-2",
				},
				Spec: OperatorConfigurationResourceDefaultSpec,
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: At least one Dash0 " +
				"operator configuration resource (dash0-operator-configuration-test-1) already exists in this " +
				"cluster. Only one operator configuration resource is allowed per cluster.")))
	})

	It("should reject a new operator configuration resource without spec (and thus without export) since self-monitoring defaults to true", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The provided " +
				"Dash0 operator configuration resource has self-monitoring enabled, but it does not have an " +
				"export configuration. Either disable self-monitoring or provide an export configuration for " +
				"self-monitoring telemetry.")))
	})

	It("should reject a new operator configuration resource without export if self-monitoring is unset and defaults to true", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The provided " +
				"Dash0 operator configuration resource has self-monitoring enabled, but it does not have an " +
				"export configuration. Either disable self-monitoring or provide an export configuration for " +
				"self-monitoring telemetry.")))
	})

	It("should reject a new operator configuration resource without export if self-monitoring is enabled", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(true),
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The provided " +
				"Dash0 operator configuration resource has self-monitoring enabled, but it does not have an " +
				"export configuration. Either disable self-monitoring or provide an export configuration for " +
				"self-monitoring telemetry.")))
	})

	It("should allow a new operator configuration resource without export if self-monitoring is disabled", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(false),
					},
				},
			})
		Expect(err).ToNot(HaveOccurred())
	})

	It("should allow a new operator configuration resource with self-monitoring enabled if it has an export", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec:       OperatorConfigurationResourceDefaultSpec,
			})
		Expect(err).ToNot(HaveOccurred())
	})

	It("should reject a new operator configuration resource with telemetry collection disabled but Kubernetes infra metrics collection explicitly enabled", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					KubernetesInfrastructureMetricsCollection: dash0v1alpha1.KubernetesInfrastructureMetricsCollection{
						Enabled: new(true),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The provided " +
				"Dash0 operator configuration resource has Kubernetes infrastructure metrics collection explicitly " +
				"enabled, although telemetry collection is disabled. This is an invalid combination. Please either " +
				"set telemetryCollection.enabled=true or " +
				"kubernetesInfrastructureMetricsCollection.enabled=false.")))
	})

	It("should reject a new operator configuration resource with telemetry collection disabled but Kubernetes infra metrics collection explicitly enabled (via legacy setting)", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					KubernetesInfrastructureMetricsCollectionEnabled: new(true),
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The provided " +
				"Dash0 operator configuration resource has Kubernetes infrastructure metrics collection explicitly " +
				"enabled (via the deprecated legacy setting kubernetesInfrastructureMetricsCollectionEnabled), " +
				"although telemetry collection is disabled. This is an invalid combination. Please either set " +
				"telemetryCollection.enabled=true or " +
				"kubernetesInfrastructureMetricsCollection.enabled=false.")))
	})

	It("should reject a new operator configuration resource with telemetry collection disabled but label collection explicitly enabled", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					CollectPodLabelsAndAnnotations: dash0v1alpha1.CollectPodLabelsAndAnnotations{
						Enabled: new(true),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The provided " +
				"Dash0 operator configuration resource has pod label and annotation collection explicitly " +
				"enabled, although telemetry collection is disabled. This is an invalid combination. Please either " +
				"set telemetryCollection.enabled=true or " +
				"collectPodLabelsAndAnnotations.enabled=false.")))
	})

	It("should reject a new operator configuration resource with telemetry collection disabled but namespace label collection explicitly enabled", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					CollectNamespaceLabelsAndAnnotations: dash0v1alpha1.CollectNamespaceLabelsAndAnnotations{
						Enabled: new(true),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The provided " +
				"Dash0 operator configuration resource has namespace label and annotation collection explicitly " +
				"enabled, although telemetry collection is disabled. This is an invalid combination. Please either " +
				"set telemetryCollection.enabled=true or " +
				"collectNamespaceLabelsAndAnnotations.enabled=false.")))
	})

	It("should reject a new operator configuration resource with telemetry collection disabled but node label collection explicitly enabled", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					CollectNodeLabelsAndAnnotations: dash0v1alpha1.CollectNodeLabelsAndAnnotations{
						Enabled: new(true),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The provided " +
				"Dash0 operator configuration resource has node label and annotation collection explicitly " +
				"enabled, although telemetry collection is disabled. This is an invalid combination. Please either " +
				"set telemetryCollection.enabled=true or " +
				"collectNodeLabelsAndAnnotations.enabled=false.")))
	})

	It("should reject a new operator configuration resource with telemetry collection disabled but Kubernetes object collection explicitly enabled", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					KubernetesObjectCollection: dash0v1alpha1.KubernetesObjectCollection{
						Enabled: new(true),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The provided " +
				"Dash0 operator configuration resource has Kubernetes object collection explicitly " +
				"enabled, although telemetry collection is disabled. This is an invalid combination. Please either " +
				"set telemetryCollection.enabled=true or " +
				"kubernetesObjectCollection.enabled=false.")))
	})

	It("should accept a new operator configuration resource with telemetry collection disabled and Kubernetes object collection unspecified", func() {
		// Kubernetes object collection is opt-in, so leaving it unspecified must not be treated as an opt-in - unlike
		// the settings above, which the mutating webhook derives from telemetryCollection.enabled.
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(false),
					},
				},
			})
		Expect(err).ToNot(HaveOccurred())
	})

	It("should reject a new operator configuration resource with telemetry collection disabled but Prometheus CRD support explicitly enabled", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					PrometheusCrdSupport: dash0v1alpha1.PrometheusCrdSupport{
						Enabled: new(true),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(ErrorMessageOperatorConfigurationPrometheusCrdSupportInvalid)))
	})

	It("should reject a new operator configuration resource with telemetry collection disabled but profiling explicitly enabled", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					Profiling: &dash0v1alpha1.Profiling{
						Enabled: new(true),
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"profiling explicitly enabled, although telemetry collection is disabled")))
	})

	It("should reject a new operator configuration resource with telemetry collection disabled but filters set", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					Filter: &dash0common.Filter{
						Traces: &dash0common.TraceFilter{
							SpanFilter: []string{`attributes["http.route"] == "/ready"`},
						},
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"telemetry filters, although telemetry collection is disabled")))
	})

	It("should reject a new operator configuration resource with telemetry collection disabled but transformations set", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					Transform: &dash0common.Transform{
						Traces: []json.RawMessage{
							json.RawMessage(`"truncate_all(span.attributes, 128)"`),
						},
					},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"telemetry transformations, although telemetry collection is disabled")))
	})

	It("should reject a new operator configuration resource with an invalid filter condition", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					Filter: &dash0common.Filter{
						Traces: &dash0common.TraceFilter{
							SpanFilter: []string{`NoSuchFunction(attributes["http.route"])`},
						},
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(`undefined function "NoSuchFunction"`)))
	})

	It("should reject a new operator configuration resource with an invalid transform statement", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					Transform: &dash0common.Transform{
						Traces: []json.RawMessage{
							json.RawMessage(`"no_such_function(span.attributes, 128)"`),
						},
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			`inferred context "span" does not support the function "no_such_function"`)))
	})

	It("should allow a new operator configuration resource with valid filters and transformations", func() {
		operatorConfigurationResource, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					Filter: &dash0common.Filter{
						Traces: &dash0common.TraceFilter{
							SpanFilter: []string{`attributes["http.route"] == "/ready"`},
						},
					},
					Transform: &dash0common.Transform{
						Traces: []json.RawMessage{
							json.RawMessage(`"truncate_all(span.attributes, 128)"`),
						},
					},
				},
			})
		Expect(err).ToNot(HaveOccurred())
		Expect(operatorConfigurationResource).ToNot(BeNil())
	})

	It("should reject a new operator configuration resource with a GRPC export having both insecure and insecureSkipVerify set to true", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{
						{
							Grpc: &dash0common.GrpcConfiguration{
								Endpoint:           EndpointGrpcTest,
								Insecure:           new(true),
								InsecureSkipVerify: new(true),
							},
						},
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(ErrorMessageOperatorConfigurationGrpcExportInvalidInsecure)))
	})

	It("should allow a new operator configuration resource with tls settings for GRPC and HTTP exports", func() {
		operatorConfigurationResource, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{
						{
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
							Http: &dash0common.HttpConfiguration{
								Endpoint: EndpointHttpTest,
								Encoding: dash0common.Proto,
								Tls: &dash0common.TlsConfiguration{
									Ca: &dash0common.CertificateSource{
										SecretKeyRef: &dash0common.SecretKeySelector{Name: "ca-secret", Key: "ca.crt"},
									},
								},
							},
						},
					},
				},
			})
		Expect(err).ToNot(HaveOccurred())
		Expect(operatorConfigurationResource).ToNot(BeNil())
	})

	It("should reject a new operator configuration resource with a GRPC export having insecure set to true and tls settings", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{
						{
							Grpc: &dash0common.GrpcConfiguration{
								Endpoint: EndpointGrpcTest,
								Insecure: new(true),
								Tls: &dash0common.TlsConfiguration{
									Ca: &dash0common.CertificateSource{
										ConfigMapKeyRef: &dash0common.ConfigMapKeySelector{Name: "ca-bundle", Key: "ca.crt"},
									},
								},
							},
						},
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(ErrorMessageOperatorConfigurationGrpcExportInsecureWithTls)))
	})

	It("should reject tls settings with a client certificate but without a key", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{
						{
							Grpc: &dash0common.GrpcConfiguration{
								Endpoint: EndpointGrpcTest,
								Tls: &dash0common.TlsConfiguration{
									Cert: &dash0common.CertificateSource{
										SecretKeyRef: &dash0common.SecretKeySelector{Name: "client-cert", Key: "tls.crt"},
									},
								},
							},
						},
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring("cert and key have to be provided together")))
	})

	It("should reject a CA certificate that references both a secret and a config map", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{
						{
							Http: &dash0common.HttpConfiguration{
								Endpoint: EndpointHttpTest,
								Encoding: dash0common.Proto,
								Tls: &dash0common.TlsConfiguration{
									Ca: &dash0common.CertificateSource{
										SecretKeyRef:    &dash0common.SecretKeySelector{Name: "ca-secret", Key: "ca.crt"},
										ConfigMapKeyRef: &dash0common.ConfigMapKeySelector{Name: "ca-bundle", Key: "ca.crt"},
									},
								},
							},
						},
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring("exactly one of secretKeyRef or configMapKeyRef has to be provided")))
	})

	It("should allow updating an existing operator configuration resource", func() {
		operatorConfiguration, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(false),
					},
				},
			})
		Expect(err).ToNot(HaveOccurred())

		operatorConfiguration.Spec.SelfMonitoring.Enabled = new(true)
		operatorConfiguration.Spec.Exports = []dash0common.Export{
			{
				Dash0: &dash0common.Dash0Configuration{
					Endpoint: EndpointDash0Test,
					Authorization: dash0common.Authorization{
						Token: &AuthorizationTokenTest,
					},
				},
			},
		}

		err = k8sClient.Update(ctx, operatorConfiguration)
		Expect(err).ToNot(HaveOccurred())
	})

	It("should allow a new operator configuration resource with only exports set", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(false),
					},
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				},
			})
		Expect(err).ToNot(HaveOccurred())
	})

	It("should allow a new operator configuration resource with only export set (mutating webhook migrates it)", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(false),
					},
					Export: Dash0ExportWithEndpointAndToken(),
				},
			})
		Expect(err).ToNot(HaveOccurred())
	})

	It("should reject a monitoring template with exports", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					MonitoringTemplate: &dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
								Mode: dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
							},
							LogCollection:      dash0common.LogCollection{Enabled: new(true)},
							EventCollection:    dash0common.EventCollection{Enabled: new(true)},
							PrometheusScraping: dash0common.PrometheusScraping{Enabled: new(true)},
						},
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The provided Dash0 " +
				"operator configuration resource has a monitoring template with `exports`. Please use the `exports` field in " +
				"the operator configuration and remove the `exports` from the monitoringTemplate.spec.")))
	})

	It("should reject a monitoring template with legacy export", func() {
		_, err := CreateOperatorConfigurationResource(
			ctx,
			k8sClient,
			&dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					MonitoringTemplate: &dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							Export: Dash0ExportWithEndpointAndToken(),
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
								Mode: dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
							},
							LogCollection:      dash0common.LogCollection{Enabled: new(true)},
							EventCollection:    dash0common.EventCollection{Enabled: new(true)},
							PrometheusScraping: dash0common.PrometheusScraping{Enabled: new(true)},
						},
					},
				},
			})
		Expect(err).To(MatchError(ContainSubstring(
			"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The provided Dash0 " +
				"operator configuration resource has a monitoring template with `export`. Please use the `exports` field in " +
				"the operator configuration and remove the `export` from the monitoringTemplate.spec.")))
	})

	Context("when Signal Control is enabled", func() {
		const signalControlName = "dash0-signal-control-test"

		createSignalControl := func(enabled *bool) {
			Expect(k8sClient.Create(ctx, &dash0v1alpha1.Dash0SignalControl{
				ObjectMeta: metav1.ObjectMeta{Name: signalControlName},
				Spec:       dash0v1alpha1.Dash0SignalControlSpec{Enabled: enabled},
			})).To(Succeed())
		}

		AfterEach(func() {
			signalControl := &dash0v1alpha1.Dash0SignalControl{ObjectMeta: metav1.ObjectMeta{Name: signalControlName}}
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, signalControl))).To(Succeed())
		})

		It("should reject creating an operator configuration resource without a Dash0 export", func() {
			createSignalControl(new(true))
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
					},
				})
			Expect(err).To(MatchError(ContainSubstring(
				ErrorMessageOperatorConfigurationDash0ExportRequiredBySignalControl)))
		})

		It("should reject creating an operator configuration resource with only a non-Dash0 export", func() {
			createSignalControl(new(true))
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
						Exports:        []dash0common.Export{*HttpExportTest()},
					},
				})
			Expect(err).To(MatchError(ContainSubstring(
				ErrorMessageOperatorConfigurationDash0ExportRequiredBySignalControl)))
		})

		It("should reject removing the Dash0 export from an existing operator configuration resource", func() {
			createSignalControl(new(true))
			operatorConfiguration, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
						Exports:        []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					},
				})
			Expect(err).ToNot(HaveOccurred())

			operatorConfiguration.Spec.Exports = nil
			err = k8sClient.Update(ctx, operatorConfiguration)
			Expect(err).To(MatchError(ContainSubstring(
				ErrorMessageOperatorConfigurationDash0ExportRequiredBySignalControl)))
		})

		It("should allow an operator configuration resource that keeps a Dash0 export", func() {
			createSignalControl(new(true))
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					},
				})
			Expect(err).ToNot(HaveOccurred())
		})

		It("should allow an operator configuration resource without a Dash0 export when Signal Control is disabled", func() {
			createSignalControl(new(false))
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
					},
				})
			Expect(err).ToNot(HaveOccurred())
		})
	})

	Context("with telemetry collection disabled via Helm", Ordered, func() {
		BeforeAll(func() {
			operatorConfigurationValidationWebhookHandler.telemetryCollectionEnabledViaHelm = false
		})

		AfterAll(func() {
			operatorConfigurationValidationWebhookHandler.telemetryCollectionEnabledViaHelm = true
		})

		It("should reject enabling telemetry collection via the operator configuration resource", func() {
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						TelemetryCollection: dash0v1alpha1.TelemetryCollection{
							Enabled: new(true),
						},
					},
				})
			Expect(err).To(MatchError(ContainSubstring(
				"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: Telemetry collection " +
					"has been disabled via the Helm chart (operator.telemetryCollectionEnabled: false), but the provided Dash0 " +
					"operator configuration resource has telemetryCollection.enabled=true. Telemetry collection cannot be " +
					"enabled via the operator configuration resource when it has been disabled via the Helm chart. Instead, " +
					"run helm upgrade --install to set operator.telemetryCollectionEnabled: true via the Helm chart.")))
		})

		It("should allow updates when operator configuration resource has telemetry collection disabled", func() {
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						TelemetryCollection: dash0v1alpha1.TelemetryCollection{
							Enabled: new(false),
						},
					},
				})
			Expect(err).ToNot(HaveOccurred())
		})

		It("should reject an update that enables telemetry collection", func() {
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						TelemetryCollection: dash0v1alpha1.TelemetryCollection{
							Enabled: new(false),
						},
					},
				})
			Expect(err).ToNot(HaveOccurred())

			operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
			operatorConfigurationResource.Spec.TelemetryCollection.Enabled = new(true)

			Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(
				MatchError(ContainSubstring(ErrorMessageTelemetryCollectionDisabledViaHelm)))
		})

		Describe("with telemetry collection enabled in the stored resource", func() {
			BeforeEach(func() {
				// Store telemetryCollection.enabled=true while telemetry collection is still enabled via Helm, then
				// disable it via Helm.
				operatorConfigurationValidationWebhookHandler.telemetryCollectionEnabledViaHelm = true
				_, err := CreateOperatorConfigurationResource(
					ctx,
					k8sClient,
					&dash0v1alpha1.Dash0OperatorConfiguration{
						ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
						Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
							Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						},
					})
				Expect(err).ToNot(HaveOccurred())
				operatorConfigurationValidationWebhookHandler.telemetryCollectionEnabledViaHelm = false
			})

			It("should allow an unrelated update", func() {
				operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
				Expect(*operatorConfigurationResource.Spec.TelemetryCollection.Enabled).To(BeTrue())
				operatorConfigurationResource.Spec.ClusterName = "cluster-name-set-after-the-fact"

				Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(Succeed())
			})

			It("should allow disabling telemetry collection", func() {
				operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
				operatorConfigurationResource.Spec.TelemetryCollection.Enabled = new(false)
				operatorConfigurationResource.Spec.KubernetesInfrastructureMetricsCollection.Enabled = new(false)
				//nolint:staticcheck
				operatorConfigurationResource.Spec.KubernetesInfrastructureMetricsCollectionEnabled = new(false)
				operatorConfigurationResource.Spec.CollectPodLabelsAndAnnotations.Enabled = new(false)
				operatorConfigurationResource.Spec.PrometheusCrdSupport.Enabled = new(false)

				Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(Succeed())
			})
		})
	})

	Describe("kubectl connector", func() {
		It("should reject enabling the agent0-connector when it is disabled via Helm", func() {
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						KubectlConnector: dash0v1alpha1.KubectlConnector{
							Enabled: new(true),
						},
					},
				})
			Expect(err).To(MatchError(ContainSubstring(
				"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The kubectl connector " +
					"has been disabled via the Helm chart (operator.kubectlConnector.enabled: false), but the provided Dash0 " +
					"operator configuration resource has kubectlConnector.enabled=true (or the deprecated " +
					"agent0Connector.enabled=true). The kubectl connector cannot be enabled via the operator configuration " +
					"resource when it has been disabled via the Helm chart. Instead, run helm upgrade --install to set " +
					"operator.kubectlConnector.enabled: true via the Helm chart.")))
		})

		It("should reject enabling the kubectl connector via the deprecated spec.agent0Connector when it is disabled via Helm",
			func() {
				_, err := CreateOperatorConfigurationResource(
					ctx,
					k8sClient,
					&dash0v1alpha1.Dash0OperatorConfiguration{
						ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
						Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
							Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
							Agent0Connector: dash0v1alpha1.KubectlConnector{
								Enabled: new(true),
							},
						},
					})
				Expect(err).To(MatchError(ContainSubstring(ErrorMessageKubectlConnectorDisabledViaHelm)))
			})

		It("should allow disabling the agent0-connector when it is disabled via Helm", func() {
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						KubectlConnector: dash0v1alpha1.KubectlConnector{
							Enabled: new(false),
						},
					},
				})
			Expect(err).ToNot(HaveOccurred())
		})

		It("should reject an update that enables the agent0-connector when it is disabled via Helm", func() {
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					},
				})
			Expect(err).ToNot(HaveOccurred())

			operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
			operatorConfigurationResource.Spec.KubectlConnector.Enabled = new(true)

			Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(
				MatchError(ContainSubstring(ErrorMessageKubectlConnectorDisabledViaHelm)))
		})

		It("should allow an unrelated update when the agent0-connector has been disabled via Helm after the fact", func() {
			// Store agent0Connector.enabled=true while the agent0-connector is still enabled via Helm, ...
			operatorConfigurationValidationWebhookHandler.agent0ConnectorEnabledViaHelm = true
			DeferCleanup(func() {
				operatorConfigurationValidationWebhookHandler.agent0ConnectorEnabledViaHelm = false
			})
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						KubectlConnector: dash0v1alpha1.KubectlConnector{
							Enabled: new(true),
						},
					},
				})
			Expect(err).ToNot(HaveOccurred())

			// ... then disable it via Helm and update an unrelated field.
			operatorConfigurationValidationWebhookHandler.agent0ConnectorEnabledViaHelm = false
			operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
			operatorConfigurationResource.Spec.ClusterName = "cluster-name-set-after-the-fact"

			Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(Succeed())
		})

		Describe("with the agent0-connector enabled via Helm", Ordered, func() {
			BeforeAll(func() {
				operatorConfigurationValidationWebhookHandler.agent0ConnectorEnabledViaHelm = true
			})

			AfterAll(func() {
				operatorConfigurationValidationWebhookHandler.agent0ConnectorEnabledViaHelm = false
			})

			It("should allow enabling the agent0-connector", func() {
				_, err := CreateOperatorConfigurationResource(
					ctx,
					k8sClient,
					&dash0v1alpha1.Dash0OperatorConfiguration{
						ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
						Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
							Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
							KubectlConnector: dash0v1alpha1.KubectlConnector{
								Enabled: new(true),
							},
						},
					})
				Expect(err).ToNot(HaveOccurred())
			})

			It("should allow disabling the agent0-connector", func() {
				_, err := CreateOperatorConfigurationResource(
					ctx,
					k8sClient,
					&dash0v1alpha1.Dash0OperatorConfiguration{
						ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
						Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
							Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
							KubectlConnector: dash0v1alpha1.KubectlConnector{
								Enabled: new(false),
							},
						},
					})
				Expect(err).ToNot(HaveOccurred())
			})
		})
	})

	Describe("deprecated log_records filter key", func() {
		deprecatedLogFilter := func() *dash0common.Filter {
			return &dash0common.Filter{
				Logs: &dash0common.LogFilter{
					DeprecatedLogRecordFilter: []string{`IsMatch(body, ".*password.*")`},
				},
			}
		}

		It("should not warn if log_record is used", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				Filter: &dash0common.Filter{
					Logs: &dash0common.LogFilter{
						LogRecordFilter: []string{`IsMatch(body, ".*password.*")`},
					},
				},
			}))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(BeEmpty())
		})

		It("should warn if log_records is used in the cluster-wide filter or in the monitoring template", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				Filter:  deprecatedLogFilter(),
				MonitoringTemplate: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						Filter: deprecatedLogFilter(),
					},
				},
			}))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(ConsistOf(
				"spec.filter.logs.log_records is deprecated, use spec.filter.logs.log_record instead.",
				"spec.monitoringTemplate.spec.filter.logs.log_records is deprecated, use "+
					"spec.monitoringTemplate.spec.filter.logs.log_record instead.",
			))
		})
	})

	Describe("Dash0 API settings", func() {
		dash0ApiConfigurations := func() []dash0common.Dash0ApiConfiguration {
			return []dash0common.Dash0ApiConfiguration{{
				Endpoint:      ApiEndpointTest,
				Authorization: dash0common.Authorization{Token: &AuthorizationTokenTest},
			}}
		}

		newHandler := func() *OperatorConfigurationValidationWebhookHandler {
			return NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
		}

		AfterEach(func() {
			Expect(k8sClient.DeleteAllOf(ctx, &dash0v1beta1.Dash0Monitoring{}, client.InNamespace(TestNamespaceName))).
				To(Succeed())
		})

		It("should allow dash0Api without an export if telemetry collection is disabled via Helm", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, false, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(dash0v1alpha1.Dash0OperatorConfigurationSpec{
				SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
				Dash0Api:       dash0ApiConfigurations(),
			}))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(BeEmpty())
		})

		It("should warn if telemetry collection is enabled but there are no exports", func() {
			response := newHandler().Handle(ctx, operatorConfigurationAdmissionRequest(dash0v1alpha1.Dash0OperatorConfigurationSpec{
				SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
				Dash0Api:       dash0ApiConfigurations(),
			}))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(Equal([]string{WarningOperatorConfigurationTelemetryCollectionWithoutExports}))
		})

		It("should reject dash0Api together with the deprecated apiEndpoint", func() {
			response := newHandler().Handle(ctx, operatorConfigurationAdmissionRequest(dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports:  []dash0common.Export{*Dash0ExportWithEndpointTokenAndCustomDatasetAndApiEndpoint()},
				Dash0Api: dash0ApiConfigurations(),
			}))
			Expect(response.Allowed).To(BeFalse())
			Expect(response.Result.Message).To(Equal(ErrorMessageOperatorConfigurationDash0ApiAndApiEndpointAreMutuallyExclusive))
		})

		It("should reject dash0Api in the monitoring template", func() {
			response := newHandler().Handle(ctx, operatorConfigurationAdmissionRequest(dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				MonitoringTemplate: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						Dash0Api: dash0ApiConfigurations(),
					},
				},
			}))
			Expect(response.Allowed).To(BeFalse())
			Expect(response.Result.Message).To(Equal(ErrorMessageOperatorConfigurationMonitoringTemplateWithDash0Api))
		})

		It("should warn about the deprecated apiEndpoint", func() {
			response := newHandler().Handle(ctx, operatorConfigurationAdmissionRequest(dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports: []dash0common.Export{*Dash0ExportWithEndpointTokenAndCustomDatasetAndApiEndpoint()},
			}))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(Equal([]string{WarningOperatorConfigurationDeprecatedApiEndpoint}))
		})

		It("should warn if there are no exports but monitoring resources have exports of their own", func() {
			EnsureTestNamespaceExists(ctx, k8sClient)
			monitoringResource := DefaultMonitoringResource()
			monitoringResource.Spec.Exports = Dash0ExportsWithEndpointAndTokenSingle()
			Expect(k8sClient.Create(ctx, monitoringResource)).To(Succeed())

			Eventually(func(g Gomega) {
				response := newHandler().Handle(ctx, operatorConfigurationAdmissionRequest(dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
					Dash0Api:       dash0ApiConfigurations(),
				}))
				g.Expect(response.Allowed).To(BeTrue())
				g.Expect(response.Warnings).To(Equal([]string{
					WarningOperatorConfigurationTelemetryCollectionWithoutExports,
					WarningOperatorConfigurationNoExportsButMonitoringResourcesWithExports,
				}))
			}).Should(Succeed())
		})
	})

	Describe("deprecated kubectl connector fields", func() {
		const docsUrl = "https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/docs/" +
			"kubectl-connector.md#renamed-helm-values-and-operator-configuration-fields"
		const warningSpecField = "The field spec.agent0Connector of the Dash0 operator configuration resource is " +
			"deprecated, it has been renamed to spec.kubectlConnector. The old name still works for now, and when a " +
			"setting is provided under both names, the value from spec.kubectlConnector takes precedence. Please move " +
			"your settings to spec.kubectlConnector and remove spec.agent0Connector. See " + docsUrl + "."
		const warningComponentsField = "The field spec.components.agent0Connector of the Dash0 operator " +
			"configuration resource is deprecated, it has been renamed to spec.components.kubectlConnector. The old " +
			"name still works for now, and when a setting is provided under both names, the value from " +
			"spec.components.kubectlConnector takes precedence. Please move your settings to " +
			"spec.components.kubectlConnector and remove spec.components.agent0Connector. See " + docsUrl + "."

		var handler *OperatorConfigurationValidationWebhookHandler

		BeforeEach(func() {
			handler = NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
		})

		specWith := func(
			agent0Connector dash0v1alpha1.KubectlConnector,
			components *dash0v1alpha1.OperatorConfigurationComponents,
		) dash0v1alpha1.Dash0OperatorConfigurationSpec {
			return dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports:         []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				Agent0Connector: agent0Connector,
				Components:      components,
			}
		}

		It("should allow, with a warning, a resource that sets spec.agent0Connector", func() {
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(
				specWith(dash0v1alpha1.KubectlConnector{Enabled: new(false)}, nil)))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(Equal([]string{warningSpecField}))
		})

		It("should allow, with a warning, a resource that sets spec.components.agent0Connector", func() {
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(
				specWith(dash0v1alpha1.KubectlConnector{}, &dash0v1alpha1.OperatorConfigurationComponents{
					Agent0Connector: &dash0v1alpha1.KubectlConnectorSettings{MaxConcurrentCommands: new(int32(4))},
				})))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(Equal([]string{warningComponentsField}))
		})

		It("should return one warning per deprecated field", func() {
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(
				specWith(dash0v1alpha1.KubectlConnector{Enabled: new(false)}, &dash0v1alpha1.OperatorConfigurationComponents{
					Agent0Connector: &dash0v1alpha1.KubectlConnectorSettings{MaxConcurrentCommands: new(int32(4))},
				})))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(ConsistOf(warningSpecField, warningComponentsField))
		})

		It("should not warn about the new fields", func() {
			spec := specWith(dash0v1alpha1.KubectlConnector{}, &dash0v1alpha1.OperatorConfigurationComponents{
				KubectlConnector: &dash0v1alpha1.KubectlConnectorSettings{MaxConcurrentCommands: new(int32(4))},
			})
			spec.KubectlConnector = dash0v1alpha1.KubectlConnector{Enabled: new(false)}
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(spec))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(BeEmpty())
		})
	})

	Describe("component settings", func() {
		componentsSpec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
			Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
			Components: &dash0v1alpha1.OperatorConfigurationComponents{
				KubectlConnector: &dash0v1alpha1.KubectlConnectorSettings{
					MaxConcurrentCommands: new(int32(4)),
				},
			},
		}

		It("should not return warnings when the Helm chart uses the default values", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(componentsSpec))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(BeEmpty())
		})

		It("should return a warning for a setting that overrides a different value provided via the Helm chart", func() {
			extraConfig := util.ExtraConfigDefaults
			extraConfig.KubectlConnectorMaxConcurrentCommands = 3
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, extraConfig, util.ExtraConfigDefaults)
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(componentsSpec))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(ConsistOf(
				"spec.components.kubectlConnector.maxConcurrentCommands overrides the custom Helm value " +
					"operator.kubectlConnector.maxConcurrentCommands (or operator.agent0Connector.maxConcurrentCommands): 4 instead of 3"))
		})

		It("should use the extra configuration from the latest update", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			extraConfig := util.ExtraConfigDefaults
			extraConfig.KubectlConnectorMaxConcurrentCommands = 3
			handler.UpdateExtraConfig(ctx, extraConfig, logd.FromContext(ctx))
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(componentsSpec))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(HaveLen(1))
		})

		It("should reject a resource request that is greater than the limit", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				Components: &dash0v1alpha1.OperatorConfigurationComponents{
					InstrumentationInitContainer: &dash0v1alpha1.InstrumentationInitContainerSettings{
						Resources: &dash0v1alpha1.ContainerResources{
							Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")},
							Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")},
						},
					},
				},
			}
			expectedMessage := "The provided Dash0 operator configuration resource has invalid component settings: " +
				"spec.components.instrumentationInitContainer.resources.requests[memory]: Invalid value: \"128Mi\": " +
				"must be less than or equal to the memory limit of 64Mi."
			request := operatorConfigurationAdmissionRequest(spec)
			for _, operation := range []admissionv1.Operation{admissionv1.Create, admissionv1.Update} {
				request.Operation = operation
				response := handler.Handle(ctx, request)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(Equal(expectedMessage))
			}
		})

		It("should reject allowed kubectl commands that disable every command", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			spec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				Components: &dash0v1alpha1.OperatorConfigurationComponents{
					KubectlConnector: &dash0v1alpha1.KubectlConnectorSettings{
						AllowedKubectlCommands: &dash0v1alpha1.KubectlConnectorAllowedKubectlCommands{
							ApiResources: new(false),
							ApiVersions:  new(false),
							Auth:         new(false),
							ClusterInfo:  new(false),
							Explain:      new(false),
							Get:          new(false),
							Top:          new(false),
							Version:      new(false),
						},
					},
				},
			}
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(spec))
			Expect(response.Allowed).To(BeFalse())
			Expect(response.Result.Message).To(ContainSubstring(
				"spec.components.kubectlConnector.allowedKubectlCommands: Forbidden: at least one kubectl command"))
		})

		Describe("updates that leave spec.components unchanged", func() {
			// A GOMEMLIMIT that is not below the memory limit, e.g. in a resource stored without the validation webhook.
			invalidSpec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				Components: &dash0v1alpha1.OperatorConfigurationComponents{
					DaemonSetCollector: &dash0v1alpha1.DaemonSetCollectorSettings{
						CollectorContainerResources: &dash0v1alpha1.ContainerResourcesWithGoMemLimit{
							ContainerResources: dash0v1alpha1.ContainerResources{
								Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("500Mi")},
							},
							GoMemLimit: "600MiB",
						},
					},
				},
			}

			updateRequest := func(
				oldSpec dash0v1alpha1.Dash0OperatorConfigurationSpec,
				spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
			) admission.Request {
				request := operatorConfigurationAdmissionRequest(spec)
				request.Operation = admissionv1.Update
				request.OldObject = operatorConfigurationAdmissionRequest(oldSpec).Object
				return request
			}

			It("should allow an update of other fields without checking spec.components again", func() {
				extraConfig := util.ExtraConfigDefaults
				extraConfig.KubectlConnectorMaxConcurrentCommands = 3
				handler := NewOperatorConfigurationValidationWebhookHandler(
					k8sClient, true, true, false, false, extraConfig, util.ExtraConfigDefaults)
				spec := *invalidSpec.DeepCopy()
				spec.Components.KubectlConnector = &dash0v1alpha1.KubectlConnectorSettings{MaxConcurrentCommands: new(int32(4))}
				updatedSpec := *spec.DeepCopy()
				updatedSpec.ClusterName = "updated-cluster-name"
				response := handler.Handle(ctx, updateRequest(spec, updatedSpec))
				Expect(response.Allowed).To(BeTrue())
				Expect(response.Warnings).To(BeEmpty())
			})

			It("should reject an update that changes spec.components while a setting is invalid", func() {
				handler := NewOperatorConfigurationValidationWebhookHandler(
					k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
				updatedSpec := *invalidSpec.DeepCopy()
				updatedSpec.Components.KubectlConnector =
					&dash0v1alpha1.KubectlConnectorSettings{MaxConcurrentCommands: new(int32(4))}
				response := handler.Handle(ctx, updateRequest(invalidSpec, updatedSpec))
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(ContainSubstring(
					"spec.components.daemonSetCollector.collectorContainerResources.gomemlimit: Invalid value: " +
						"\"600MiB\": must be less than the memory limit of 500Mi"))
			})

			It("should reject an update with an OldObject that cannot be decoded", func() {
				handler := NewOperatorConfigurationValidationWebhookHandler(
					k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
				request := updateRequest(invalidSpec, invalidSpec)
				request.OldObject = runtime.RawExtension{Raw: []byte("{")}
				response := handler.Handle(ctx, request)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Code).To(Equal(int32(http.StatusBadRequest)))
			})
		})

		It("should accept a required node affinity without node selector terms, which removes the default", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(
				dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					Components: &dash0v1alpha1.OperatorConfigurationComponents{
						TargetAllocator: &dash0v1alpha1.TargetAllocatorSettings{
							WorkloadSettings: dash0v1alpha1.WorkloadSettings{
								NodeAffinity: &corev1.NodeAffinity{
									RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
										NodeSelectorTerms: []corev1.NodeSelectorTerm{},
									},
								},
							},
						},
					},
				}))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(BeEmpty())
		})

		It("should check a GOMEMLIMIT against the default memory limit if the setting does not set one", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(
				dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					Components: &dash0v1alpha1.OperatorConfigurationComponents{
						TargetAllocator: &dash0v1alpha1.TargetAllocatorSettings{
							ContainerResources: &dash0v1alpha1.ContainerResourcesWithGoMemLimit{GoMemLimit: "600MiB"},
						},
					},
				}))
			Expect(response.Allowed).To(BeFalse())
			Expect(response.Result.Message).To(ContainSubstring(
				"spec.components.targetAllocator.containerResources.gomemlimit: Invalid value: \"600MiB\": must be " +
					"less than the memory limit of 500Mi"))
		})
	})

	Describe("when workload instrumentation is disabled via Helm", func() {
		specWithTemplateMode := func(mode dash0common.InstrumentWorkloadsMode) dash0v1alpha1.Dash0OperatorConfigurationSpec {
			return dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				AutoMonitorNamespaces: dash0v1alpha1.AutoMonitorNamespaces{
					Enabled: new(true),
				},
				MonitoringTemplate: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: mode,
						},
					},
				},
			}
		}

		DescribeTable("should reject a monitoring template with a mode other than none", func(
			mode dash0common.InstrumentWorkloadsMode,
		) {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, false, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			request := operatorConfigurationAdmissionRequest(specWithTemplateMode(mode))
			for _, operation := range []admissionv1.Operation{admissionv1.Create, admissionv1.Update} {
				request.Operation = operation
				response := handler.Handle(ctx, request)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(Equal(
					fmt.Sprintf(
						ErrorMessageOperatorConfigurationMonitoringTemplateInstrumentationDisabled,
						mode,
						"operator.instrumentation.enabled=false",
					)))
			}
		},
			Entry("all", dash0common.InstrumentWorkloadsModeAll),
			Entry("created-and-updated", dash0common.InstrumentWorkloadsModeCreatedAndUpdated),
			Entry("pods", dash0common.InstrumentWorkloadsModePods),
		)

		It("should name operator.telemetryCollectionEnabled=false when telemetry collection is disabled via Helm", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, false, false, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			spec := specWithTemplateMode(dash0common.InstrumentWorkloadsModeAll)
			spec.AutoMonitorNamespaces.Enabled = new(false)
			spec.TelemetryCollection.Enabled = new(false)
			spec.KubernetesInfrastructureMetricsCollection.Enabled = new(false)
			spec.KubernetesInfrastructureMetricsCollectionEnabled = new(false)
			spec.CollectPodLabelsAndAnnotations.Enabled = new(false)
			spec.CollectNamespaceLabelsAndAnnotations.Enabled = new(false)
			spec.CollectNodeLabelsAndAnnotations.Enabled = new(false)
			spec.PrometheusCrdSupport.Enabled = new(false)
			response := handler.Handle(ctx, operatorConfigurationAdmissionRequest(spec))
			Expect(response.Allowed).To(BeFalse())
			Expect(response.Result.Message).To(Equal(fmt.Sprintf(
				ErrorMessageOperatorConfigurationMonitoringTemplateInstrumentationDisabled,
				dash0common.InstrumentWorkloadsModeAll,
				"operator.telemetryCollectionEnabled=false",
			)))
		})

		It("should allow a monitoring template with mode none", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, false, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			response := handler.Handle(
				ctx,
				operatorConfigurationAdmissionRequest(specWithTemplateMode(dash0common.InstrumentWorkloadsModeNone)),
			)
			Expect(response.Allowed).To(BeTrue())
		})

		updateRequest := func(
			oldSpec dash0v1alpha1.Dash0OperatorConfigurationSpec,
			spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
		) admission.Request {
			request := operatorConfigurationAdmissionRequest(spec)
			request.Operation = admissionv1.Update
			request.OldObject = operatorConfigurationAdmissionRequest(oldSpec).Object
			return request
		}

		It("should allow an update that keeps the stored template mode other than none", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, false, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			oldSpec := specWithTemplateMode(dash0common.InstrumentWorkloadsModeCreatedAndUpdated)
			spec := specWithTemplateMode(dash0common.InstrumentWorkloadsModeCreatedAndUpdated)
			spec.Exports = []dash0common.Export{*Dash0ExportWithEndpointAndToken(), *GrpcExportTest()}
			response := handler.Handle(ctx, updateRequest(oldSpec, spec))
			Expect(response.Allowed).To(BeTrue())
		})

		DescribeTable("should reject an update that changes the template mode to a value other than none", func(
			oldMode dash0common.InstrumentWorkloadsMode,
			mode dash0common.InstrumentWorkloadsMode,
		) {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, false, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			response := handler.Handle(ctx, updateRequest(specWithTemplateMode(oldMode), specWithTemplateMode(mode)))
			Expect(response.Allowed).To(BeFalse())
			Expect(response.Result.Message).To(Equal(
				fmt.Sprintf(
					ErrorMessageOperatorConfigurationMonitoringTemplateInstrumentationDisabled,
					mode,
					"operator.instrumentation.enabled=false",
				)))
		},
			Entry("none -> all", dash0common.InstrumentWorkloadsModeNone, dash0common.InstrumentWorkloadsModeAll),
			Entry(
				"created-and-updated -> all",
				dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
				dash0common.InstrumentWorkloadsModeAll,
			),
		)

		It("should reject an update that adds a template with a mode other than none", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, false, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			oldSpec := specWithTemplateMode(dash0common.InstrumentWorkloadsModeAll)
			oldSpec.MonitoringTemplate = nil
			response := handler.Handle(
				ctx,
				updateRequest(oldSpec, specWithTemplateMode(dash0common.InstrumentWorkloadsModeAll)),
			)
			Expect(response.Allowed).To(BeFalse())
		})

		It("should allow an update that changes the template mode to none", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, false, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			response := handler.Handle(
				ctx,
				updateRequest(
					specWithTemplateMode(dash0common.InstrumentWorkloadsModeAll),
					specWithTemplateMode(dash0common.InstrumentWorkloadsModeNone),
				),
			)
			Expect(response.Allowed).To(BeTrue())
		})

		It("should allow a monitoring template with a mode other than none if instrumentation is enabled", func() {
			handler := NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
			response := handler.Handle(
				ctx,
				operatorConfigurationAdmissionRequest(specWithTemplateMode(dash0common.InstrumentWorkloadsModeAll)),
			)
			Expect(response.Allowed).To(BeTrue())
		})
	})

	Describe("when telemetry collection is disabled in the operator configuration resource", func() {
		// A spec with telemetryCollection.enabled=false and automatic namespace monitoring, with all telemetry-related
		// settings of the monitoring template turned off explicitly.
		specWithTelemetryCollectionDisabled := func() dash0v1alpha1.Dash0OperatorConfigurationSpec {
			return dash0v1alpha1.Dash0OperatorConfigurationSpec{
				SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
				TelemetryCollection: dash0v1alpha1.TelemetryCollection{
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
				AutoMonitorNamespaces: dash0v1alpha1.AutoMonitorNamespaces{
					Enabled: new(true),
				},
				MonitoringTemplate: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode:          dash0common.InstrumentWorkloadsModeNone,
							LabelSelector: "dash0.com/enable!=false",
						},
						LogCollection:      dash0common.LogCollection{Enabled: new(false)},
						EventCollection:    dash0common.EventCollection{Enabled: new(false)},
						PrometheusScraping: dash0common.PrometheusScraping{Enabled: new(false)},
					},
				},
			}
		}

		type templateSettingTestConfig struct {
			apply      func(*dash0v1beta1.Dash0MonitoringSpec)
			setting    string
			resolution string
		}

		templateSettingEntries := []TableEntry{
			Entry("instrumentWorkloads.mode", templateSettingTestConfig{
				apply: func(s *dash0v1beta1.Dash0MonitoringSpec) {
					s.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeAll
				},
				setting:    "instrumentWorkloads.mode=all",
				resolution: "set instrumentWorkloads.mode=none in the monitoring template (or leave it unspecified)",
			}),
			Entry("logCollection.enabled", templateSettingTestConfig{
				apply:      func(s *dash0v1beta1.Dash0MonitoringSpec) { s.LogCollection.Enabled = new(true) },
				setting:    "logCollection.enabled=true",
				resolution: "set logCollection.enabled=false in the monitoring template (or leave it unspecified)",
			}),
			Entry("eventCollection.enabled", templateSettingTestConfig{
				apply:      func(s *dash0v1beta1.Dash0MonitoringSpec) { s.EventCollection.Enabled = new(true) },
				setting:    "eventCollection.enabled=true",
				resolution: "set eventCollection.enabled=false in the monitoring template (or leave it unspecified)",
			}),
			Entry("kubernetesObjectCollection.enabled", templateSettingTestConfig{
				apply: func(s *dash0v1beta1.Dash0MonitoringSpec) {
					s.KubernetesObjectCollection.Enabled = new(true)
				},
				setting: "kubernetesObjectCollection.enabled=true",
				resolution: "set kubernetesObjectCollection.enabled=false in the monitoring template (or leave it " +
					"unspecified)",
			}),
			Entry("prometheusScraping.enabled", templateSettingTestConfig{
				apply:      func(s *dash0v1beta1.Dash0MonitoringSpec) { s.PrometheusScraping.Enabled = new(true) },
				setting:    "prometheusScraping.enabled=true",
				resolution: "set prometheusScraping.enabled=false in the monitoring template (or leave it unspecified)",
			}),
			Entry("filter", templateSettingTestConfig{
				apply: func(s *dash0v1beta1.Dash0MonitoringSpec) {
					s.Filter = &dash0common.Filter{
						Traces: &dash0common.TraceFilter{SpanFilter: []string{"span filter"}},
					}
				},
				setting:    "filter",
				resolution: "remove the filter setting in the monitoring template",
			}),
			Entry("transform", templateSettingTestConfig{
				apply: func(s *dash0v1beta1.Dash0MonitoringSpec) {
					s.Transform = &dash0common.Transform{
						Traces: []json.RawMessage{[]byte(`"truncate_all(span.attributes, 1024)"`)},
					}
				},
				setting:    "transform",
				resolution: "remove the transform setting in the monitoring template",
			}),
		}

		newHandler := func() *OperatorConfigurationValidationWebhookHandler {
			return NewOperatorConfigurationValidationWebhookHandler(
				k8sClient, true, true, false, false, util.ExtraConfigDefaults, util.ExtraConfigDefaults)
		}

		updateRequest := func(
			oldSpec dash0v1alpha1.Dash0OperatorConfigurationSpec,
			spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
		) admission.Request {
			request := operatorConfigurationAdmissionRequest(spec)
			request.Operation = admissionv1.Update
			request.OldObject = operatorConfigurationAdmissionRequest(oldSpec).Object
			return request
		}

		It("should allow a monitoring template with all telemetry-related settings turned off", func() {
			response := newHandler().Handle(ctx, operatorConfigurationAdmissionRequest(specWithTelemetryCollectionDisabled()))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(BeEmpty())
		})

		It("should allow a monitoring template that leaves the telemetry-related settings unspecified", func() {
			spec := specWithTelemetryCollectionDisabled()
			spec.MonitoringTemplate = &dash0v1alpha1.MonitoringTemplate{
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						LabelSelector: "myapp.com/monitored=true",
					},
				},
			}
			response := newHandler().Handle(ctx, operatorConfigurationAdmissionRequest(spec))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(BeEmpty())
		})

		It("should allow an empty monitoring template", func() {
			spec := specWithTelemetryCollectionDisabled()
			spec.MonitoringTemplate = &dash0v1alpha1.MonitoringTemplate{}
			response := newHandler().Handle(ctx, operatorConfigurationAdmissionRequest(spec))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(BeEmpty())
		})

		DescribeTable("should reject a monitoring template with a telemetry-related setting",
			func(testConfig templateSettingTestConfig) {
				spec := specWithTelemetryCollectionDisabled()
				testConfig.apply(&spec.MonitoringTemplate.Spec)
				response := newHandler().Handle(ctx, operatorConfigurationAdmissionRequest(spec))
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(Equal(fmt.Sprintf(
					ErrorMessageOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled,
					testConfig.setting,
					testConfig.resolution,
				)))
			},
			templateSettingEntries,
		)

		DescribeTable("should reject an update that sets a telemetry-related setting in the monitoring template",
			func(testConfig templateSettingTestConfig) {
				spec := specWithTelemetryCollectionDisabled()
				testConfig.apply(&spec.MonitoringTemplate.Spec)
				response := newHandler().Handle(ctx, updateRequest(specWithTelemetryCollectionDisabled(), spec))
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(Equal(fmt.Sprintf(
					ErrorMessageOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled,
					testConfig.setting,
					testConfig.resolution,
				)))
			},
			templateSettingEntries,
		)

		DescribeTable("should allow an update that keeps a stored telemetry-related setting, with a warning",
			func(testConfig templateSettingTestConfig) {
				spec := specWithTelemetryCollectionDisabled()
				testConfig.apply(&spec.MonitoringTemplate.Spec)
				response := newHandler().Handle(ctx, updateRequest(spec, spec))
				Expect(response.Allowed).To(BeTrue())
				Expect(response.Warnings).To(Equal([]string{fmt.Sprintf(
					WarningOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled,
					testConfig.setting,
					testConfig.resolution,
				)}))
			},
			templateSettingEntries,
		)

		It("should allow disabling telemetry collection while the monitoring template keeps the stored defaults, "+
			"with warnings", func() {
			oldSpec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				AutoMonitorNamespaces: dash0v1alpha1.AutoMonitorNamespaces{
					Enabled: new(true),
				},
				MonitoringTemplate: &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode:          dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
							LabelSelector: "dash0.com/enable!=false",
						},
						LogCollection:      dash0common.LogCollection{Enabled: new(true)},
						EventCollection:    dash0common.EventCollection{Enabled: new(true)},
						PrometheusScraping: dash0common.PrometheusScraping{Enabled: new(true)},
					},
				},
			}
			spec := specWithTelemetryCollectionDisabled()
			spec.MonitoringTemplate = oldSpec.MonitoringTemplate.DeepCopy()

			response := newHandler().Handle(ctx, updateRequest(oldSpec, spec))

			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(ConsistOf(
				fmt.Sprintf(
					WarningOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled,
					"instrumentWorkloads.mode=created-and-updated",
					"set instrumentWorkloads.mode=none in the monitoring template (or leave it unspecified)",
				),
				fmt.Sprintf(
					WarningOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled,
					"logCollection.enabled=true",
					"set logCollection.enabled=false in the monitoring template (or leave it unspecified)",
				),
				fmt.Sprintf(
					WarningOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled,
					"eventCollection.enabled=true",
					"set eventCollection.enabled=false in the monitoring template (or leave it unspecified)",
				),
				fmt.Sprintf(
					WarningOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled,
					"prometheusScraping.enabled=true",
					"set prometheusScraping.enabled=false in the monitoring template (or leave it unspecified)",
				),
			))
		})

		It("should allow disabling telemetry collection without warnings if the monitoring template leaves the "+
			"telemetry-related settings unspecified", func() {
			oldSpec := dash0v1alpha1.Dash0OperatorConfigurationSpec{
				Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
				AutoMonitorNamespaces: dash0v1alpha1.AutoMonitorNamespaces{
					Enabled: new(true),
				},
				MonitoringTemplate: &dash0v1alpha1.MonitoringTemplate{},
			}
			spec := specWithTelemetryCollectionDisabled()
			spec.MonitoringTemplate = &dash0v1alpha1.MonitoringTemplate{}

			response := newHandler().Handle(ctx, updateRequest(oldSpec, spec))

			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(BeEmpty())
		})

		It("should allow telemetry-related settings in the monitoring template if telemetry collection is enabled", func() {
			spec := specWithTelemetryCollectionDisabled()
			spec.TelemetryCollection.Enabled = new(true)
			spec.Exports = []dash0common.Export{*Dash0ExportWithEndpointAndToken()}
			spec.MonitoringTemplate.Spec.LogCollection.Enabled = new(true)
			spec.MonitoringTemplate.Spec.PrometheusScraping.Enabled = new(true)
			response := newHandler().Handle(ctx, operatorConfigurationAdmissionRequest(spec))
			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(BeEmpty())
		})
	})

	Describe("synthetics-worker", func() {
		It("should reject enabling the synthetics-worker when it is disabled via Helm", func() {
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						SyntheticsWorker: dash0v1alpha1.SyntheticsWorker{
							Enabled: new(true),
						},
					},
				})
			Expect(err).To(MatchError(ContainSubstring(
				"admission webhook \"validate-operator-configuration.dash0.com\" denied the request: The " +
					"synthetics-worker has been disabled via the Helm chart (operator.syntheticsWorker.enabled: false), " +
					"but the provided Dash0 operator configuration resource has syntheticsWorker.enabled=true. The " +
					"synthetics-worker cannot be enabled via the operator configuration resource when it has been " +
					"disabled via the Helm chart. Instead, run helm upgrade --install to set " +
					"operator.syntheticsWorker.enabled: true via the Helm chart.")))
		})

		It("should allow disabling the synthetics-worker when it is disabled via Helm", func() {
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						SyntheticsWorker: dash0v1alpha1.SyntheticsWorker{
							Enabled: new(false),
						},
					},
				})
			Expect(err).ToNot(HaveOccurred())
		})

		It("should reject an update that enables the synthetics-worker when it is disabled via Helm", func() {
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					},
				})
			Expect(err).ToNot(HaveOccurred())

			operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
			operatorConfigurationResource.Spec.SyntheticsWorker.Enabled = new(true)

			Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(
				MatchError(ContainSubstring(ErrorMessageSyntheticsWorkerDisabledViaHelm)))
		})

		It("should allow an unrelated update when the synthetics-worker has been disabled via Helm after the fact", func() {
			// Store syntheticsWorker.enabled=true while the synthetics-worker is still enabled via Helm, ...
			operatorConfigurationValidationWebhookHandler.syntheticsWorkerEnabledViaHelm = true
			DeferCleanup(func() {
				operatorConfigurationValidationWebhookHandler.syntheticsWorkerEnabledViaHelm = false
			})
			_, err := CreateOperatorConfigurationResource(
				ctx,
				k8sClient,
				&dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						SyntheticsWorker: dash0v1alpha1.SyntheticsWorker{
							Enabled: new(true),
							Instances: []dash0v1alpha1.SyntheticsWorkerInstance{{
								LocationID: "test-location",
							}},
						},
					},
				})
			Expect(err).ToNot(HaveOccurred())

			// ... then disable it via Helm and update an unrelated field.
			operatorConfigurationValidationWebhookHandler.syntheticsWorkerEnabledViaHelm = false
			operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
			operatorConfigurationResource.Spec.ClusterName = "cluster-name-set-after-the-fact"

			Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(Succeed())
		})

		Describe("with the synthetics-worker enabled via Helm", Ordered, func() {
			BeforeAll(func() {
				operatorConfigurationValidationWebhookHandler.syntheticsWorkerEnabledViaHelm = true
			})

			AfterAll(func() {
				operatorConfigurationValidationWebhookHandler.syntheticsWorkerEnabledViaHelm = false
			})

			It("should allow enabling the synthetics-worker", func() {
				_, err := CreateOperatorConfigurationResource(
					ctx,
					k8sClient,
					&dash0v1alpha1.Dash0OperatorConfiguration{
						ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
						Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
							Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
							SyntheticsWorker: dash0v1alpha1.SyntheticsWorker{
								Enabled: new(true),
								Instances: []dash0v1alpha1.SyntheticsWorkerInstance{{
									LocationID: "test-location",
								}},
							},
						},
					})
				Expect(err).ToNot(HaveOccurred())
			})

			DescribeTable("should only accept non-negative replica counts", func(replicas int32, expectedMessage string) {
				err := k8sClient.Create(ctx, &dash0v1alpha1.Dash0OperatorConfiguration{
					ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
					Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						SyntheticsWorker: dash0v1alpha1.SyntheticsWorker{
							Enabled: new(true),
							Instances: []dash0v1alpha1.SyntheticsWorkerInstance{{
								LocationID: "test-location",
								Replicas:   new(replicas),
							}},
						},
					},
				}, client.DryRunAll)
				if expectedMessage == "" {
					Expect(err).ToNot(HaveOccurred())
				} else {
					Expect(err).To(MatchError(ContainSubstring(expectedMessage)))
				}
			},
				Entry("-1", int32(-1), "replicas in body should be greater than or equal to 0"),
				Entry("0", int32(0), ""),
				Entry("3", int32(3), ""),
			)

			It("should allow disabling the synthetics-worker", func() {
				_, err := CreateOperatorConfigurationResource(
					ctx,
					k8sClient,
					&dash0v1alpha1.Dash0OperatorConfiguration{
						ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
						Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
							Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
							SyntheticsWorker: dash0v1alpha1.SyntheticsWorker{
								Enabled: new(false),
							},
						},
					})
				Expect(err).ToNot(HaveOccurred())
			})

			It("should reject enabling the synthetics-worker without any instances", func() {
				_, err := CreateOperatorConfigurationResource(
					ctx,
					k8sClient,
					&dash0v1alpha1.Dash0OperatorConfiguration{
						ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
						Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
							Exports:          []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
							SyntheticsWorker: dash0v1alpha1.SyntheticsWorker{Enabled: new(true)},
						},
					})
				Expect(err).To(MatchError(ContainSubstring(ErrorMessageSyntheticsWorkerEnabledWithoutInstances)))
			})

			It("should reject a resource with an unset enabled flag and no instances, since it defaults to enabled", func() {
				_, err := CreateOperatorConfigurationResource(
					ctx,
					k8sClient,
					&dash0v1alpha1.Dash0OperatorConfiguration{
						ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
						Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
							Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						},
					})
				Expect(err).To(MatchError(ContainSubstring(ErrorMessageSyntheticsWorkerEnabledWithoutInstances)))
			})

			It("should allow an unrelated update to a pre-existing enabled-without-instances resource", func() {
				// Simulates the operator's own auto-created configuration resource, which never sets
				// syntheticsWorker.instances; only the request that first creates this state is rejected.
				operatorConfigurationValidationWebhookHandler.syntheticsWorkerEnabledViaHelm = false
				_, err := CreateOperatorConfigurationResource(
					ctx,
					k8sClient,
					&dash0v1alpha1.Dash0OperatorConfiguration{
						ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
						Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
							Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
						},
					})
				Expect(err).ToNot(HaveOccurred())
				operatorConfigurationValidationWebhookHandler.syntheticsWorkerEnabledViaHelm = true

				operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
				operatorConfigurationResource.Spec.ClusterName = "cluster-name-set-after-the-fact"

				Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(Succeed())
			})

			Describe("browser checks", func() {
				AfterEach(func() {
					operatorConfigurationValidationWebhookHandler.SyntheticsWorkerBrowserChecksEnabledViaHelm = false
				})

				It("should reject an instance with browser checks when they are disabled via Helm", func() {
					_, err := CreateOperatorConfigurationResource(
						ctx, k8sClient, operatorConfigurationWithBrowserInstance("test-location", true))
					Expect(err).To(MatchError(ContainSubstring(
						fmt.Sprintf(ErrorMessageSyntheticsWorkerBrowserChecksDisabledViaHelm, "test-location"))))
				})

				It("should allow an instance with browser checks disabled when they are disabled via Helm", func() {
					_, err := CreateOperatorConfigurationResource(
						ctx, k8sClient, operatorConfigurationWithBrowserInstance("test-location", false))
					Expect(err).ToNot(HaveOccurred())
				})

				It("should allow an instance with browser checks when they are enabled via Helm", func() {
					operatorConfigurationValidationWebhookHandler.SyntheticsWorkerBrowserChecksEnabledViaHelm = true
					_, err := CreateOperatorConfigurationResource(
						ctx, k8sClient, operatorConfigurationWithBrowserInstance("test-location", true))
					Expect(err).ToNot(HaveOccurred())
				})

				It("should reject enabling browser checks for an existing instance when they are disabled via Helm", func() {
					_, err := CreateOperatorConfigurationResource(
						ctx, k8sClient, operatorConfigurationWithBrowserInstance("test-location", false))
					Expect(err).ToNot(HaveOccurred())

					operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
					operatorConfigurationResource.Spec.SyntheticsWorker.Instances[0].BrowserChecks.Enabled = new(true)

					Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(MatchError(ContainSubstring(
						fmt.Sprintf(ErrorMessageSyntheticsWorkerBrowserChecksDisabledViaHelm, "test-location"))))
				})

				It("should allow an unrelated update when browser checks have been disabled via Helm after the fact", func() {
					operatorConfigurationValidationWebhookHandler.SyntheticsWorkerBrowserChecksEnabledViaHelm = true
					_, err := CreateOperatorConfigurationResource(
						ctx, k8sClient, operatorConfigurationWithBrowserInstance("test-location", true))
					Expect(err).ToNot(HaveOccurred())

					operatorConfigurationValidationWebhookHandler.SyntheticsWorkerBrowserChecksEnabledViaHelm = false
					operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
					operatorConfigurationResource.Spec.ClusterName = "cluster-name-set-after-the-fact"

					Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(Succeed())
				})

				It("should reject adding a second instance with browser checks when they are disabled via Helm", func() {
					operatorConfigurationValidationWebhookHandler.SyntheticsWorkerBrowserChecksEnabledViaHelm = true
					_, err := CreateOperatorConfigurationResource(
						ctx, k8sClient, operatorConfigurationWithBrowserInstance("location-a", true))
					Expect(err).ToNot(HaveOccurred())

					operatorConfigurationValidationWebhookHandler.SyntheticsWorkerBrowserChecksEnabledViaHelm = false
					operatorConfigurationResource := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
					operatorConfigurationResource.Spec.SyntheticsWorker.Instances = append(
						operatorConfigurationResource.Spec.SyntheticsWorker.Instances,
						dash0v1alpha1.SyntheticsWorkerInstance{
							LocationID:    "location-b",
							BrowserChecks: &dash0v1alpha1.SyntheticsWorkerBrowserChecks{Enabled: new(true)},
						},
					)

					Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(MatchError(ContainSubstring(
						fmt.Sprintf(ErrorMessageSyntheticsWorkerBrowserChecksDisabledViaHelm, "location-b"))))
				})

				DescribeTable("should only accept 1 to 63 slots", func(slots int32, expectedMessage string) {
					operatorConfigurationValidationWebhookHandler.SyntheticsWorkerBrowserChecksEnabledViaHelm = true
					resource := operatorConfigurationWithBrowserInstance("test-location", true)
					resource.Spec.SyntheticsWorker.Instances[0].BrowserChecks.Slots = new(slots)
					err := k8sClient.Create(ctx, resource, client.DryRunAll)
					if expectedMessage == "" {
						Expect(err).ToNot(HaveOccurred())
					} else {
						Expect(err).To(MatchError(ContainSubstring(expectedMessage)))
					}
				},
					Entry("0", int32(0), "slots in body should be greater than or equal to 1"),
					Entry("1", int32(1), ""),
					Entry("63", int32(63), ""),
					Entry("64", int32(64), "slots in body should be less than or equal to 63"),
				)
			})
		})
	})
})

func operatorConfigurationWithBrowserInstance(locationID string, browserChecks bool) *dash0v1alpha1.Dash0OperatorConfiguration {
	return &dash0v1alpha1.Dash0OperatorConfiguration{
		ObjectMeta: OperatorConfigurationResourceDefaultObjectMeta,
		Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
			Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
			SyntheticsWorker: dash0v1alpha1.SyntheticsWorker{
				Enabled: new(true),
				Instances: []dash0v1alpha1.SyntheticsWorkerInstance{{
					LocationID:    locationID,
					BrowserChecks: &dash0v1alpha1.SyntheticsWorkerBrowserChecks{Enabled: new(browserChecks)},
				}},
			},
		},
	}
}

func operatorConfigurationAdmissionRequest(spec dash0v1alpha1.Dash0OperatorConfigurationSpec) admission.Request {
	rawJson, err := json.Marshal(dash0v1alpha1.Dash0OperatorConfiguration{Spec: spec})
	Expect(err).ToNot(HaveOccurred())
	return admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			Name:      OperatorConfigurationResourceName,
			Operation: admissionv1.Create,
			Object: runtime.RawExtension{
				Raw: rawJson,
			},
		},
	}
}
