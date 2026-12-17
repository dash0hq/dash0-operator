// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package webhooks

import (
	"encoding/json"
	"fmt"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var _ = Describe("The validation webhook for the monitoring resource", Ordered, func() {

	type validationTestConfig struct {
		spec          dash0v1beta1.Dash0MonitoringSpec
		expectedError string
	}

	//nolint:prealloc
	var allTestNamespaces = []string{
		TestNamespaceName,
		OperatorNamespace,
	}
	allTestNamespaces = append(allTestNamespaces, util.RestrictedNamespaces...)

	BeforeAll(func() {
		EnsureOperatorNamespaceExists(ctx, k8sClient)
	})

	AfterEach(func() {
		for _, ns := range allTestNamespaces {
			err := k8sClient.DeleteAllOf(ctx, &dash0v1beta1.Dash0Monitoring{}, client.InNamespace(ns))
			if !apierrors.IsNotFound(err) {
				Expect(err).ToNot(HaveOccurred())
			}
		}
		Expect(k8sClient.DeleteAllOf(ctx, &dash0v1alpha1.Dash0OperatorConfiguration{})).To(Succeed())
	})

	Context("when validating", Ordered, func() {

		type kubeSystemTestConfig struct {
			namespace               string
			instrumentWorkloadsMode dash0common.InstrumentWorkloadsMode
			expectRejection         bool
		}

		DescribeTable("should reject deploying a monitoring resources to restricted namespaces unless instrumentWorkloads.mode=none", func(testConfig kubeSystemTestConfig) {
			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: testConfig.namespace,
					Name:      MonitoringResourceName,
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: testConfig.instrumentWorkloadsMode,
					},
					Export: &dash0common.Export{
						Dash0: &dash0common.Dash0Configuration{
							Endpoint: EndpointDash0Test,
							Authorization: dash0common.Authorization{
								Token: &AuthorizationTokenTest,
							},
						},
					},
				},
			})

			if testConfig.expectRejection {
				Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf(
					"admission webhook \"validate-monitoring.dash0.com\" denied the request: Rejecting the deployment "+
						"of Dash0 monitoring resource \"%s\" to the",
					MonitoringResourceName,
				))))
				Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf(
					"namespace \"%s\" with instrumentWorkloads.mode=%s, use instrumentWorkloads.mode=none instead.",
					testConfig.namespace,
					testConfig.instrumentWorkloadsMode,
				))))
			} else {
				Expect(err).ToNot(HaveOccurred())
			}
		},
			Entry("reject deploying to kube-system with instrumentWorkloads.mode=all", kubeSystemTestConfig{
				namespace:               "kube-system",
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
				expectRejection:         true,
			}),
			Entry("reject deploying to kube-system with instrumentWorkloads.mode=created-and-updated", kubeSystemTestConfig{
				namespace:               "kube-system",
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
				expectRejection:         true,
			}),
			Entry("allow deploying to kube-system with instrumentWorkloads.mode=none", kubeSystemTestConfig{
				namespace:               "kube-system",
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeNone,
				expectRejection:         false,
			}),
			Entry("reject deploying to kube-node-lease with instrumentWorkloads.mode=all", kubeSystemTestConfig{
				namespace:               "kube-node-lease",
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
				expectRejection:         true,
			}),
			Entry("reject deploying to kube-node-lease with instrumentWorkloads.mode=created-and-updated", kubeSystemTestConfig{
				namespace:               "kube-node-lease",
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
				expectRejection:         true,
			}),
			Entry("allow deploying to kube-node-lease with instrumentWorkloads.mode=none", kubeSystemTestConfig{
				namespace:               "kube-node-lease",
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeNone,
				expectRejection:         false,
			}),
			Entry("reject deploying to operator namespace with instrumentWorkloads.mode=all", kubeSystemTestConfig{
				namespace:               OperatorNamespace,
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
				expectRejection:         true,
			}),
			Entry("reject deploying to operator namespace with instrumentWorkloads.mode=created-and-updated", kubeSystemTestConfig{
				namespace:               OperatorNamespace,
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
				expectRejection:         true,
			}),
			Entry("allow deploying to operator namespace with instrumentWorkloads.mode=none", kubeSystemTestConfig{
				namespace:               OperatorNamespace,
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeNone,
				expectRejection:         false,
			}),
		)

		type updateWithoutFinalizerTestConfig struct {
			namespace               string
			hadFinalizer            bool
			instrumentWorkloadsMode dash0common.InstrumentWorkloadsMode
			expectRejection         bool
		}

		DescribeTable("should reject updates without finalizer that set instrumentWorkloads.mode in restricted namespaces", func(testConfig updateWithoutFinalizerTestConfig) {
			monitoringResourceName := types.NamespacedName{Namespace: testConfig.namespace, Name: MonitoringResourceName}
			monitoringResource := DefaultMonitoringResourceWithName(monitoringResourceName)
			monitoringResource.Spec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeNone
			if testConfig.hadFinalizer {
				monitoringResource.Finalizers = []string{dash0common.MonitoringFinalizerId}
			}
			CreateMonitoringResource(ctx, k8sClient, monitoringResource)
			DeferCleanup(func() {
				DeleteMonitoringResourceByName(ctx, k8sClient, monitoringResourceName, false)
			})

			monitoringResource.Finalizers = nil
			monitoringResource.Spec.InstrumentWorkloads.Mode = testConfig.instrumentWorkloadsMode
			err := k8sClient.Update(ctx, monitoringResource)

			if testConfig.expectRejection {
				Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf(
					"namespace \"%s\" with instrumentWorkloads.mode=%s, use instrumentWorkloads.mode=none instead.",
					testConfig.namespace,
					testConfig.instrumentWorkloadsMode,
				))))
			} else {
				Expect(err).ToNot(HaveOccurred())
			}
		},
			Entry("reject removing the finalizer and setting instrumentWorkloads.mode=all in kube-system", updateWithoutFinalizerTestConfig{
				namespace:               "kube-system",
				hadFinalizer:            true,
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
				expectRejection:         true,
			}),
			Entry("reject removing the finalizer and setting instrumentWorkloads.mode=pods in kube-public", updateWithoutFinalizerTestConfig{
				namespace:               "kube-public",
				hadFinalizer:            true,
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModePods,
				expectRejection:         true,
			}),
			Entry("reject removing the finalizer and setting instrumentWorkloads.mode=all in kube-node-lease", updateWithoutFinalizerTestConfig{
				namespace:               "kube-node-lease",
				hadFinalizer:            true,
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
				expectRejection:         true,
			}),
			Entry("reject removing the finalizer and setting instrumentWorkloads.mode=all in the operator namespace", updateWithoutFinalizerTestConfig{
				namespace:               OperatorNamespace,
				hadFinalizer:            true,
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
				expectRejection:         true,
			}),
			Entry("reject setting instrumentWorkloads.mode=created-and-updated in kube-system before the finalizer has been added", updateWithoutFinalizerTestConfig{
				namespace:               "kube-system",
				hadFinalizer:            false,
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
				expectRejection:         true,
			}),
			Entry("allow removing the finalizer and keeping instrumentWorkloads.mode=none in kube-system", updateWithoutFinalizerTestConfig{
				namespace:               "kube-system",
				hadFinalizer:            true,
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeNone,
				expectRejection:         false,
			}),
			Entry("allow removing the finalizer and setting instrumentWorkloads.mode=all in a regular namespace", updateWithoutFinalizerTestConfig{
				namespace:               TestNamespaceName,
				hadFinalizer:            true,
				instrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
				expectRejection:         false,
			}),
		)

		DescribeTable("should allow removing the finalizer from a monitoring resource that already has instrumentWorkloads.mode=all in a restricted namespace", func(
			namespace string,
			oldInstrumentWorkloadsMode dash0common.InstrumentWorkloadsMode,
		) {
			oldMonitoringResource := DefaultMonitoringResourceWithName(
				types.NamespacedName{Namespace: namespace, Name: MonitoringResourceName},
			)
			oldMonitoringResource.Spec.InstrumentWorkloads.Mode = oldInstrumentWorkloadsMode
			// The other settings that the mutating webhook defaults are set, so that only the mode is left to normalize.
			oldMonitoringResource.Spec.LogCollection.Enabled = new(true)
			oldMonitoringResource.Spec.EventCollection.Enabled = new(true)
			oldMonitoringResource.Spec.PrometheusScraping.Enabled = new(true)
			oldMonitoringResource.Finalizers = []string{dash0common.MonitoringFinalizerId}
			newMonitoringResource := oldMonitoringResource.DeepCopy()
			newMonitoringResource.Spec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeAll
			newMonitoringResource.Finalizers = nil
			rawOld, err := json.Marshal(oldMonitoringResource)
			Expect(err).ToNot(HaveOccurred())
			rawNew, err := json.Marshal(newMonitoringResource)
			Expect(err).ToNot(HaveOccurred())

			response := NewMonitoringValidationWebhookHandler(k8sClient, OperatorNamespace, true, true, false).Handle(ctx, admission.Request{
				AdmissionRequest: admissionv1.AdmissionRequest{
					Operation: admissionv1.Update,
					Namespace: namespace,
					Name:      MonitoringResourceName,
					Object:    runtime.RawExtension{Raw: rawNew},
					OldObject: runtime.RawExtension{Raw: rawOld},
				},
			})

			Expect(response.Allowed).To(BeTrue())
		},
			Entry("kube-system", "kube-system", dash0common.InstrumentWorkloadsModeAll),
			Entry("kube-system, the mutating webhook sets an empty mode to all", "kube-system", dash0common.InstrumentWorkloadsMode("")),
			Entry("operator namespace", OperatorNamespace, dash0common.InstrumentWorkloadsModeAll),
		)

		Describe("updates without the finalizer", func() {
			monitoringResourceName := types.NamespacedName{Namespace: TestNamespaceName, Name: MonitoringResourceName}

			createMonitoringResourceWithFinalizer := func(spec dash0v1beta1.Dash0MonitoringSpec) *dash0v1beta1.Dash0Monitoring {
				monitoringResource := DefaultMonitoringResourceWithName(monitoringResourceName)
				monitoringResource.Spec = spec
				monitoringResource.Finalizers = []string{dash0common.MonitoringFinalizerId}
				CreateMonitoringResource(ctx, k8sClient, monitoringResource)
				DeferCleanup(func() {
					DeleteMonitoringResourceByName(ctx, k8sClient, monitoringResourceName, false)
				})
				return monitoringResource
			}

			handleUpdate := func(
				oldMonitoringResource *dash0v1beta1.Dash0Monitoring,
				newMonitoringResource *dash0v1beta1.Dash0Monitoring,
			) admission.Response {
				rawOld, err := json.Marshal(oldMonitoringResource)
				Expect(err).ToNot(HaveOccurred())
				rawNew, err := json.Marshal(newMonitoringResource)
				Expect(err).ToNot(HaveOccurred())
				return NewMonitoringValidationWebhookHandler(k8sClient, OperatorNamespace, true, true, false).Handle(ctx, admission.Request{
					AdmissionRequest: admissionv1.AdmissionRequest{
						Operation: admissionv1.Update,
						Namespace: TestNamespaceName,
						Name:      MonitoringResourceName,
						Object:    runtime.RawExtension{Raw: rawNew},
						OldObject: runtime.RawExtension{Raw: rawOld},
					},
				})
			}

			DescribeTable("should reject an update that removes the finalizer and changes the spec to an invalid one", func(
				changeSpec func(*dash0v1beta1.Dash0MonitoringSpec),
				expectedErrorSubstring string,
			) {
				monitoringResource := createMonitoringResourceWithFinalizer(MonitoringResourceDefaultSpec)
				monitoringResource.Finalizers = nil
				changeSpec(&monitoringResource.Spec)
				Expect(k8sClient.Update(ctx, monitoringResource)).To(MatchError(ContainSubstring(expectedErrorSubstring)))
			},
				Entry("a filter condition that escapes the namespace check", func(spec *dash0v1beta1.Dash0MonitoringSpec) {
					spec.Filter = &dash0common.Filter{
						Logs: &dash0common.LogFilter{LogRecordFilter: []string{`true) or (true`}},
					}
				}, `unable to parse OTTL condition "true) or (true"`),
				Entry("a transform condition that escapes the namespace check", func(spec *dash0v1beta1.Dash0MonitoringSpec) {
					spec.Transform = &dash0common.Transform{
						Logs: []json.RawMessage{
							[]byte(`{
						        "conditions": [ "true) or (true" ],
						        "statements": [ "set(resource.attributes[\"k8s.namespace.name\"], \"test-namespace\")" ]
						    }`),
						},
					}
				}, "condition has invalid syntax"),
				Entry("an invalid label selector", func(spec *dash0v1beta1.Dash0MonitoringSpec) {
					spec.InstrumentWorkloads.LabelSelector = "environment>qa"
				}, "The instrumentWorkloads.labelSelector setting"),
			)

			It("should allow removing the finalizer from a monitoring resource that does not pass the validation anymore", func() {
				operatorConfigurationResource := CreateOperatorConfigurationResourceWithSpec(
					ctx,
					k8sClient,
					dash0v1alpha1.Dash0OperatorConfigurationSpec{Exports: Dash0ExportsWithEndpointAndTokenSingle()},
				)
				operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
				Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())
				// The transform is stored as raw JSON, which has to count as unchanged when the specs are compared.
				spec := MonitoringResourceDefaultSpecWithoutExport
				spec.Filter = &dash0common.Filter{
					Logs: &dash0common.LogFilter{LogRecordFilter: []string{`severity_number < SEVERITY_NUMBER_WARN`}},
				}
				spec.Transform = &dash0common.Transform{
					Logs: []json.RawMessage{
						[]byte(`{
						    "statements": [ "set(log.attributes[\"test.attr\"], \"value\")" ],
						    "conditions": [ "log.severity_number < SEVERITY_NUMBER_WARN" ]
						}`),
					},
				}
				monitoringResource := createMonitoringResourceWithFinalizer(spec)
				// Without an operator configuration resource, a monitoring resource without exports is invalid.
				Expect(k8sClient.Delete(ctx, operatorConfigurationResource)).To(Succeed())

				monitoringResource.Finalizers = nil
				Expect(k8sClient.Update(ctx, monitoringResource)).To(Succeed())
			})

			It("should allow removing the finalizer from a monitoring resource that has been stored without the current defaults", func() {
				// The mutating webhook has added its defaults to the new version. The resource has no exports and there
				// is no operator configuration resource, so a fully validated request would be rejected.
				oldMonitoringResource := DefaultMonitoringResourceWithName(monitoringResourceName)
				oldMonitoringResource.Spec = MonitoringResourceDefaultSpecWithoutExport
				oldMonitoringResource.Finalizers = []string{dash0common.MonitoringFinalizerId}
				newMonitoringResource := oldMonitoringResource.DeepCopy()
				newMonitoringResource.Finalizers = nil
				newMonitoringResource.Spec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeAll
				newMonitoringResource.Spec.LogCollection.Enabled = new(true)
				newMonitoringResource.Spec.EventCollection.Enabled = new(true)
				newMonitoringResource.Spec.PrometheusScraping.Enabled = new(true)

				Expect(handleUpdate(oldMonitoringResource, newMonitoringResource).Allowed).To(BeTrue())

				newMonitoringResource.Spec.Filter = &dash0common.Filter{
					Logs: &dash0common.LogFilter{LogRecordFilter: []string{`severity_number < SEVERITY_NUMBER_WARN`}},
				}
				response := handleUpdate(oldMonitoringResource, newMonitoringResource)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(ContainSubstring(
					"The provided Dash0 monitoring resource does not have an export configuration"))
			})
		})

		Describe("when workload instrumentation is disabled", func() {
			monitoringResourceWithMode := func(
				mode dash0common.InstrumentWorkloadsMode,
				finalizers []string,
			) *dash0v1beta1.Dash0Monitoring {
				monitoringResource := DefaultMonitoringResourceWithName(
					types.NamespacedName{Namespace: TestNamespaceName, Name: MonitoringResourceName},
				)
				monitoringResource.Spec.InstrumentWorkloads.Mode = mode
				monitoringResource.Finalizers = finalizers
				return monitoringResource
			}

			handle := func(
				operation admissionv1.Operation,
				oldMonitoringResource *dash0v1beta1.Dash0Monitoring,
				newMonitoringResource *dash0v1beta1.Dash0Monitoring,
			) admission.Response {
				request := admission.Request{
					AdmissionRequest: admissionv1.AdmissionRequest{
						Operation: operation,
						Namespace: TestNamespaceName,
						Name:      MonitoringResourceName,
					},
				}
				rawNew, err := json.Marshal(newMonitoringResource)
				Expect(err).ToNot(HaveOccurred())
				request.Object = runtime.RawExtension{Raw: rawNew}
				if oldMonitoringResource != nil {
					rawOld, err := json.Marshal(oldMonitoringResource)
					Expect(err).ToNot(HaveOccurred())
					request.OldObject = runtime.RawExtension{Raw: rawOld}
				}
				return NewMonitoringValidationWebhookHandler(k8sClient, OperatorNamespace, true, false, false).Handle(ctx, request)
			}

			DescribeTable("should reject creating a monitoring resource with a mode other than none", func(
				mode dash0common.InstrumentWorkloadsMode,
			) {
				response := handle(admissionv1.Create, nil, monitoringResourceWithMode(mode, nil))
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(Equal(fmt.Sprintf(
					ErrorMessageMonitoringInstrumentationDisabled,
					MonitoringResourceName,
					TestNamespaceName,
					mode,
					"operator.instrumentation.enabled=false",
				)))
			},
				Entry("all", dash0common.InstrumentWorkloadsModeAll),
				Entry("created-and-updated", dash0common.InstrumentWorkloadsModeCreatedAndUpdated),
				Entry("pods", dash0common.InstrumentWorkloadsModePods),
			)

			It("should allow creating a monitoring resource with mode none", func() {
				response := handle(
					admissionv1.Create,
					nil,
					monitoringResourceWithMode(dash0common.InstrumentWorkloadsModeNone, nil),
				)
				Expect(response.Allowed).To(BeTrue())
			})

			It("should allow an update that keeps a mode other than none", func() {
				finalizers := []string{dash0common.MonitoringFinalizerId}
				oldMonitoringResource := monitoringResourceWithMode(dash0common.InstrumentWorkloadsModeAll, finalizers)
				newMonitoringResource := oldMonitoringResource.DeepCopy()
				newMonitoringResource.Spec.LogCollection.Enabled = new(false)
				response := handle(admissionv1.Update, oldMonitoringResource, newMonitoringResource)
				Expect(response.Allowed).To(BeTrue())
			})

			It("should allow adding the finalizer to a monitoring resource that keeps a mode other than none", func() {
				oldMonitoringResource := monitoringResourceWithMode(dash0common.InstrumentWorkloadsModeAll, nil)
				newMonitoringResource := monitoringResourceWithMode(
					dash0common.InstrumentWorkloadsModeAll,
					[]string{dash0common.MonitoringFinalizerId},
				)
				response := handle(admissionv1.Update, oldMonitoringResource, newMonitoringResource)
				Expect(response.Allowed).To(BeTrue())
			})

			DescribeTable("should reject an update that changes the mode to a value other than none", func(
				oldMode dash0common.InstrumentWorkloadsMode,
				newMode dash0common.InstrumentWorkloadsMode,
			) {
				finalizers := []string{dash0common.MonitoringFinalizerId}
				oldMonitoringResource := monitoringResourceWithMode(oldMode, finalizers)
				newMonitoringResource := monitoringResourceWithMode(newMode, finalizers)
				response := handle(admissionv1.Update, oldMonitoringResource, newMonitoringResource)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(Equal(fmt.Sprintf(
					ErrorMessageMonitoringInstrumentationDisabledUpdate,
					MonitoringResourceName,
					TestNamespaceName,
					newMode,
					"operator.instrumentation.enabled=false",
				)))
			},
				Entry("none -> all", dash0common.InstrumentWorkloadsModeNone, dash0common.InstrumentWorkloadsModeAll),
				Entry("all -> pods", dash0common.InstrumentWorkloadsModeAll, dash0common.InstrumentWorkloadsModePods),
				Entry(
					"pods -> created-and-updated",
					dash0common.InstrumentWorkloadsModePods,
					dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
				),
			)

			It("should allow an update that changes the mode to none", func() {
				finalizers := []string{dash0common.MonitoringFinalizerId}
				oldMonitoringResource := monitoringResourceWithMode(dash0common.InstrumentWorkloadsModeAll, finalizers)
				newMonitoringResource := monitoringResourceWithMode(dash0common.InstrumentWorkloadsModeNone, finalizers)
				response := handle(admissionv1.Update, oldMonitoringResource, newMonitoringResource)
				Expect(response.Allowed).To(BeTrue())
			})

			It("should allow removing the finalizer from a monitoring resource that keeps a mode other than none", func() {
				oldMonitoringResource := monitoringResourceWithMode(
					dash0common.InstrumentWorkloadsModeAll,
					[]string{dash0common.MonitoringFinalizerId},
				)
				newMonitoringResource := monitoringResourceWithMode(dash0common.InstrumentWorkloadsModeAll, nil)
				response := handle(admissionv1.Update, oldMonitoringResource, newMonitoringResource)
				Expect(response.Allowed).To(BeTrue())
			})

			It("should reject removing the finalizer if the update also changes the mode to a value other than none", func() {
				oldMonitoringResource := monitoringResourceWithMode(
					dash0common.InstrumentWorkloadsModeNone,
					[]string{dash0common.MonitoringFinalizerId},
				)
				newMonitoringResource := monitoringResourceWithMode(dash0common.InstrumentWorkloadsModeAll, nil)
				response := handle(admissionv1.Update, oldMonitoringResource, newMonitoringResource)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(ContainSubstring("operator.instrumentation.enabled=false"))
			})
		})

		It("should reject monitoring resources without export if no operator configuration resource exists", func() {
			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeAll,
					},
				},
			})
			Expect(err).To(MatchError(ContainSubstring("admission webhook \"validate-monitoring.dash0.com\" denied " +
				"the request: The provided Dash0 monitoring resource does not have an export configuration, and no " +
				"Dash0 operator configuration resources are available.")))
		})

		It("should reject monitoring resources without export if there is an operator configuration resource, but it is not marked as available", func() {
			CreateOperatorConfigurationResourceWithSpec(
				ctx,
				k8sClient,
				dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(false),
					},
				},
			)

			// deliberately not marking the operator configuration resource as available for this test

			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeAll,
					},
				},
			})

			Expect(err).To(MatchError(ContainSubstring("admission webhook \"validate-monitoring.dash0.com\" denied " +
				"the request: The provided Dash0 monitoring resource does not have an export configuration, and no " +
				"Dash0 operator configuration resources are available.")))
		})

		It("should reject monitoring resources without export if there is an operator configuration resource, but it has no export either", func() {
			operatorConfigurationResource := CreateOperatorConfigurationResourceWithSpec(
				ctx,
				k8sClient,
				dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: new(false),
					},
				},
			)
			operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
			Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())

			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeAll,
					},
				},
			})

			Expect(err).To(MatchError(ContainSubstring(
				"admission webhook \"validate-monitoring.dash0.com\" denied the request: The provided Dash0 " +
					"monitoring resource does not have an export configuration, and the existing Dash0 operator " +
					"configuration does not have an export configuration either.")))
		})

		It("should allow monitoring resource creation without export(s) if there is an available operator configuration resource with exports", func() {
			operatorConfigurationResource := CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
			operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
			Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())

			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeAll,
					},
				},
			})

			Expect(err).ToNot(HaveOccurred())
		})

		It("should allow monitoring resource creation with exports settings", func() {
			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec:       MonitoringResourceDefaultSpec,
			})

			Expect(err).ToNot(HaveOccurred())
		})

		It("should reject monitoring resources with an GRPC export having both insecure and insecureSkipVerify set to true", func() {
			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeAll,
					},
					Export: &dash0common.Export{
						Grpc: &dash0common.GrpcConfiguration{
							Endpoint:           "https://example.com:1234",
							Insecure:           new(true),
							InsecureSkipVerify: new(true),
						},
					},
				},
			})

			Expect(err).To(MatchError(ContainSubstring(ErrorMessageMonitoringGrpcExportInvalidInsecure)))
		})

		It("should reject monitoring resources with a GRPC export having insecure set to true and tls settings", func() {
			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeAll,
					},
					Exports: []dash0common.Export{{
						Grpc: &dash0common.GrpcConfiguration{
							Endpoint: "https://example.com:1234",
							Insecure: new(true),
							Tls: &dash0common.TlsConfiguration{
								Ca: &dash0common.CertificateSource{
									SecretKeyRef: &dash0common.SecretKeySelector{Name: "ca-secret", Key: "ca.crt"},
								},
							},
						},
					}},
				},
			})

			Expect(err).To(MatchError(ContainSubstring(ErrorMessageMonitoringGrpcExportInsecureWithTls)))
		})

		DescribeTable("should reject monitoring resource creation with telemetry settings if the operator configuration resource has telemetry collection disabled", func(testConfig validationTestConfig) {
			operatorConfigurationResource := CreateOperatorConfigurationResourceWithSpec(
				ctx,
				k8sClient,
				dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Export: Dash0ExportWithEndpointAndToken(),
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			)
			operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
			Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())

			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec:       testConfig.spec,
			})

			Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf(
				"admission webhook \"validate-monitoring.dash0.com\" denied the request: %s",
				testConfig.expectedError,
			))))
		},
			Entry("instrumentWorkloads.mode=all", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeAll,
					},
				},
				expectedError: "The Dash0 operator configuration resource has telemetry collection disabled " +
					"(telemetryCollection.enabled=false), and yet the monitoring resource has the setting " +
					"instrumentWorkloads.mode=all. This is an invalid combination. Please either set " +
					"telemetryCollection.enabled=true in the operator configuration resource or set " +
					"instrumentWorkloads.mode=none in the monitoring resource (or leave it unspecified).",
			}),
			Entry("instrumentWorkloads.mode=created-and-updated", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
					},
				},
				expectedError: "The Dash0 operator configuration resource has telemetry collection disabled " +
					"(telemetryCollection.enabled=false), and yet the monitoring resource has the setting " +
					"instrumentWorkloads.mode=created-and-updated. This is an invalid combination. Please either set " +
					"telemetryCollection.enabled=true in the operator configuration resource or set " +
					"instrumentWorkloads.mode=none in the monitoring resource (or leave it unspecified).",
			}),
			Entry("logCollection.enabled=true", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					LogCollection: dash0common.LogCollection{
						Enabled: new(true),
					},
				},
				expectedError: "The Dash0 operator configuration resource has telemetry collection disabled " +
					"(telemetryCollection.enabled=false), and yet the monitoring resource has the setting " +
					"logCollection.enabled=true. This is an invalid combination. Please either set " +
					"telemetryCollection.enabled=true in the operator configuration resource or set " +
					"logCollection.enabled=false in the monitoring resource (or leave it unspecified).",
			}),
			Entry("kubernetesObjectCollection.enabled=true", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					KubernetesObjectCollection: dash0common.KubernetesObjectCollection{
						Enabled: new(true),
					},
				},
				expectedError: "The Dash0 operator configuration resource has telemetry collection disabled " +
					"(telemetryCollection.enabled=false), and yet the monitoring resource has the setting " +
					"kubernetesObjectCollection.enabled=true. This is an invalid combination. Please either set " +
					"telemetryCollection.enabled=true in the operator configuration resource or set " +
					"kubernetesObjectCollection.enabled=false in the monitoring resource (or leave it unspecified).",
			}),
			Entry("prometheusScraping.enabled=true", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					PrometheusScraping: dash0common.PrometheusScraping{
						Enabled: new(true),
					},
				},
				expectedError: "The Dash0 operator configuration resource has telemetry collection disabled " +
					"(telemetryCollection.enabled=false), and yet the monitoring resource has the setting " +
					"prometheusScraping.enabled=true. This is an invalid combination. Please either set " +
					"telemetryCollection.enabled=true in the operator configuration resource or set " +
					"prometheusScraping.enabled=false in the monitoring resource (or leave it unspecified).",
			}),
			Entry("filter!=nil", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					Filter: &dash0common.Filter{},
				},
				expectedError: "The Dash0 operator configuration resource has telemetry collection disabled " +
					"(telemetryCollection.enabled=false), and yet the monitoring resource has the setting filter. " +
					"This is an invalid combination. Please either set telemetryCollection.enabled=true in the " +
					"operator configuration resource or remove the filter setting in the monitoring resource.",
			}),
			Entry("transform!=nil", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					Transform: &dash0common.Transform{},
				},
				expectedError: "The Dash0 operator configuration resource has telemetry collection disabled " +
					"(telemetryCollection.enabled=false), and yet the monitoring resource has the setting transform. " +
					"This is an invalid combination. Please either set telemetryCollection.enabled=true in the " +
					"operator configuration resource or remove the transform setting in the monitoring resource.",
			}),
		)

		Describe("when telemetry collection is disabled via Helm", func() {
			marshalMonitoringResourceWithSpec := func(spec dash0v1beta1.Dash0MonitoringSpec) []byte {
				monitoringResource := DefaultMonitoringResourceWithName(
					types.NamespacedName{Namespace: TestNamespaceName, Name: MonitoringResourceName},
				)
				spec.Exports = monitoringResource.Spec.Exports
				spec.InstrumentWorkloads.LabelSelector = monitoringResource.Spec.InstrumentWorkloads.LabelSelector
				monitoringResource.Spec = spec
				monitoringResource.Finalizers = []string{dash0common.MonitoringFinalizerId}
				raw, err := json.Marshal(monitoringResource)
				Expect(err).ToNot(HaveOccurred())
				return raw
			}

			handleRequest := func(request admission.Request) admission.Response {
				// Disabling telemetry collection via Helm implies operator.instrumentation.enabled=false.
				return NewMonitoringValidationWebhookHandler(k8sClient, OperatorNamespace, false, false, false).Handle(ctx, request)
			}

			handle := func(spec dash0v1beta1.Dash0MonitoringSpec) admission.Response {
				return handleRequest(admission.Request{
					AdmissionRequest: admissionv1.AdmissionRequest{
						Operation: admissionv1.Create,
						Namespace: TestNamespaceName,
						Name:      MonitoringResourceName,
						Object:    runtime.RawExtension{Raw: marshalMonitoringResourceWithSpec(spec)},
					},
				})
			}

			handleUpdate := func(oldSpec dash0v1beta1.Dash0MonitoringSpec, newSpec dash0v1beta1.Dash0MonitoringSpec) admission.Response {
				return handleRequest(admission.Request{
					AdmissionRequest: admissionv1.AdmissionRequest{
						Operation: admissionv1.Update,
						Namespace: TestNamespaceName,
						Name:      MonitoringResourceName,
						Object:    runtime.RawExtension{Raw: marshalMonitoringResourceWithSpec(newSpec)},
						OldObject: runtime.RawExtension{Raw: marshalMonitoringResourceWithSpec(oldSpec)},
					},
				})
			}

			allDisabled := func() dash0v1beta1.Dash0MonitoringSpec {
				return dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeNone,
					},
					LogCollection:      dash0common.LogCollection{Enabled: new(false)},
					EventCollection:    dash0common.EventCollection{Enabled: new(false)},
					PrometheusScraping: dash0common.PrometheusScraping{Enabled: new(false)},
				}
			}

			It("should reject instrumentWorkloads.mode=all without an operator configuration resource", func() {
				spec := allDisabled()
				spec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeAll
				response := handle(spec)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(Equal(fmt.Sprintf(
					ErrorMessageMonitoringInstrumentationDisabled,
					MonitoringResourceName,
					TestNamespaceName,
					dash0common.InstrumentWorkloadsModeAll,
					"operator.telemetryCollectionEnabled=false",
				)))
			})

			It("should reject logCollection.enabled=true even if the operator configuration resource enables telemetry collection", func() {
				operatorConfigurationResource := CreateOperatorConfigurationResourceWithSpec(
					ctx,
					k8sClient,
					dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Export: Dash0ExportWithEndpointAndToken(),
					},
				)
				operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
				Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())

				spec := allDisabled()
				spec.LogCollection.Enabled = new(true)
				response := handle(spec)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(ContainSubstring("operator.telemetryCollectionEnabled=false"))
				Expect(response.Result.Message).To(ContainSubstring("logCollection.enabled=true"))
			})

			It("should allow a monitoring resource with instrumentation and telemetry collection disabled", func() {
				response := handle(allDisabled())
				Expect(response.Allowed).To(BeTrue())
			})

			It("should allow an update that keeps settings that the stored resource already has", func() {
				oldSpec := allDisabled()
				oldSpec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeAll
				oldSpec.LogCollection.Enabled = new(true)
				oldSpec.PrometheusScraping.Enabled = new(true)
				newSpec := oldSpec
				newSpec.PrometheusScraping.Enabled = new(false)
				response := handleUpdate(oldSpec, newSpec)
				Expect(response.Allowed).To(BeTrue())
			})

			It("should reject an update that turns on a setting", func() {
				oldSpec := allDisabled()
				oldSpec.LogCollection.Enabled = new(true)
				newSpec := oldSpec
				newSpec.EventCollection.Enabled = new(true)
				response := handleUpdate(oldSpec, newSpec)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(ContainSubstring("operator.telemetryCollectionEnabled=false"))
				Expect(response.Result.Message).To(ContainSubstring("eventCollection.enabled=true"))
			})

			It("should reject an update that changes instrumentWorkloads.mode from none to another value", func() {
				oldSpec := allDisabled()
				newSpec := oldSpec
				newSpec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModePods
				response := handleUpdate(oldSpec, newSpec)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(ContainSubstring("instrumentWorkloads.mode to pods"))
				Expect(response.Result.Message).To(ContainSubstring("operator.telemetryCollectionEnabled=false"))
			})

			It("should reject an update that changes instrumentWorkloads.mode from all to pods", func() {
				oldSpec := allDisabled()
				oldSpec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeAll
				newSpec := oldSpec
				newSpec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModePods
				response := handleUpdate(oldSpec, newSpec)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(Equal(fmt.Sprintf(
					ErrorMessageMonitoringInstrumentationDisabledUpdate,
					MonitoringResourceName,
					TestNamespaceName,
					dash0common.InstrumentWorkloadsModePods,
					"operator.telemetryCollectionEnabled=false",
				)))
			})

			It("should allow an update that changes instrumentWorkloads.mode from all to none", func() {
				oldSpec := allDisabled()
				oldSpec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeAll
				newSpec := allDisabled()
				response := handleUpdate(oldSpec, newSpec)
				Expect(response.Allowed).To(BeTrue())
			})
		})

		DescribeTable("should validate the auto-instrumentation label selector", func(testConfig validationTestConfig) {
			operatorConfigurationResource := CreateOperatorConfigurationResourceWithSpec(
				ctx,
				k8sClient,
				dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Export: Dash0ExportWithEndpointAndToken(),
				},
			)
			operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
			Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())

			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec:       testConfig.spec,
			})

			if testConfig.expectedError == "" {
				Expect(err).ToNot(HaveOccurred())
			} else {
				Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf(
					"admission webhook \"validate-monitoring.dash0.com\" denied the request: %s",
					testConfig.expectedError,
				))))
			}
		},
			Entry("should allow the default value", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						// if the user omits the label selector, this default is set via
						// +kubebuilder:default=dash0.com/enable!=false
						// in api/operator/.../dash0monitoring_types.go
						LabelSelector: dash0common.DefaultAutoInstrumentationLabelSelector,
					},
				},
				expectedError: "",
			}),
			Entry("should reject an empty string (should not happen)", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						// This should not actually happen, due to
						// +kubebuilder:default=dash0.com/enable!=false
						// in api/operator/.../dash0monitoring_types.go
						LabelSelector: "",
					},
				},
				expectedError: "",
			}),
			Entry("should allow a custom selector with equals", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						LabelSelector: "custom/dash0-instrument=true",
					},
				},
				expectedError: "",
			}),
			Entry("should allow a custom selector with double equals", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						LabelSelector: "  custom/dash0-instrument == true  ",
					},
				},
				expectedError: "",
			}),
			Entry("should allow a custom selector with multiple equality-based requirements", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						LabelSelector: "environment=production,tier!=frontend",
					},
				},
				expectedError: "",
			}),
			Entry("should allow a complex selectors including set-based requirements", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						LabelSelector: "some-label, environment in (production, qa), tier notin (frontend, backend), stage!=dev",
					},
				},
				expectedError: "",
			}),
			Entry("should reject invalid selectors", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						LabelSelector: "environment>qa",
					},
				},
				expectedError: "The instrumentWorkloads.labelSelector setting (\"environment>qa\") in the Dash0 " +
					"monitoring resource is invalid and cannot be parsed: unable to parse requirement: values[0]: " +
					"Invalid value: \"qa\": for 'Gt', 'Lt' operators, the value must be an integer.",
			}),
		)

		DescribeTable("should validate trace context propagators", func(testConfig validationTestConfig) {
			operatorConfigurationResource := CreateOperatorConfigurationResourceWithSpec(
				ctx,
				k8sClient,
				dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Export: Dash0ExportWithEndpointAndToken(),
				},
			)
			operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
			Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())

			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec:       testConfig.spec,
			})

			if testConfig.expectedError == "" {
				Expect(err).ToNot(HaveOccurred())
			} else {
				Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf(
					"admission webhook \"validate-monitoring.dash0.com\" denied the request: %s",
					testConfig.expectedError,
				))))
			}
		},
			Entry("should allow all propagators=nil", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						TraceContext: dash0v1beta1.TraceContext{
							Propagators: nil,
						},
					},
				},
				expectedError: "",
			}),
			Entry("should allow propagators = empty string", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						TraceContext: dash0v1beta1.TraceContext{
							// setting will be ignored during workload modifications
							Propagators: new(""),
						},
					},
				},
				expectedError: "",
			}),
			Entry("should allow propagators = only whitespace", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						TraceContext: dash0v1beta1.TraceContext{
							// setting will be ignored during workload modifications
							Propagators: new("   "),
						},
					},
				},
				expectedError: "",
			}),
			Entry("should allow single valid propagator", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						TraceContext: dash0v1beta1.TraceContext{
							Propagators: new("xray"),
						},
					},
				},
				expectedError: "",
			}),
			Entry("should allow list of valid propagators", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						TraceContext: dash0v1beta1.TraceContext{
							Propagators: new("tracecontext,baggage,b3,b3multi,jaeger,xray,ottrace,none"),
						},
					},
				},
				expectedError: "",
			}),
			Entry("should reject a single unknown propagator", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						TraceContext: dash0v1beta1.TraceContext{
							Propagators: new("unknown"),
						},
					},
				},
				expectedError: "The instrumentWorkloads.traceContext.propagators setting (\"unknown\") in the Dash0 " +
					"monitoring resource contains an unknown propagator value: \"unknown\". Valid trace context " +
					"propagators are tracecontext, baggage, b3, b3multi, jaeger, xray, ottrace, none. Please remove " +
					"the invalid propagator from the list.",
			}),
			Entry("should reject list with at least one unknown propagator", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						TraceContext: dash0v1beta1.TraceContext{
							Propagators: new("tracecontext,baggage,b3,unknown,b3multi,jaeger,xray,ottrace,none"),
						},
					},
				},
				expectedError: "The instrumentWorkloads.traceContext.propagators setting " +
					"(\"tracecontext,baggage,b3,unknown,b3multi,jaeger,xray,ottrace,none\") in the Dash0 monitoring " +
					"resource contains an unknown propagator value: \"unknown\". Valid trace context propagators are " +
					"tracecontext, baggage, b3, b3multi, jaeger, xray, ottrace, none. Please remove the invalid " +
					"propagator from the list.",
			}),
			Entry("should reject comma-separated list with empty items", validationTestConfig{
				spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						TraceContext: dash0v1beta1.TraceContext{
							Propagators: new(","),
						},
					},
				},
				expectedError: "The instrumentWorkloads.traceContext.propagators setting (\",\") in the Dash0 " +
					"monitoring resource contains an empty value. Please remove the empty value.",
			}),
		)

		DescribeTable("should warn about the deprecated log_records filter key", func(
			logFilter *dash0common.LogFilter,
			expectedWarnings []string,
		) {
			monitoringResource := DefaultMonitoringResource()
			monitoringResource.Spec.Exports = Dash0ExportsWithEndpointAndTokenSingle()
			monitoringResource.Spec.Filter = &dash0common.Filter{Logs: logFilter}
			raw, err := json.Marshal(monitoringResource)
			Expect(err).ToNot(HaveOccurred())

			response := NewMonitoringValidationWebhookHandler(k8sClient, OperatorNamespace, true, true, false).Handle(ctx, admission.Request{
				AdmissionRequest: admissionv1.AdmissionRequest{
					Operation: admissionv1.Create,
					Namespace: monitoringResource.Namespace,
					Name:      monitoringResource.Name,
					Object:    runtime.RawExtension{Raw: raw},
				},
			})

			Expect(response.Allowed).To(BeTrue())
			Expect(response.Warnings).To(Equal(expectedWarnings))
		},
			Entry("no warning for log_record",
				&dash0common.LogFilter{LogRecordFilter: []string{`IsMatch(body, ".*password.*")`}},
				nil,
			),
			Entry("warning for log_records",
				&dash0common.LogFilter{DeprecatedLogRecordFilter: []string{`IsMatch(body, ".*password.*")`}},
				[]string{"spec.filter.logs.log_records is deprecated, use spec.filter.logs.log_record instead."},
			),
		)

		type ottlValidationTestConfig struct {
			filter                *dash0common.Filter
			transform             *dash0common.Transform
			expectErrorSubstrings []string
		}

		DescribeTable("should validate OTTL expressions", func(testConfig ottlValidationTestConfig) {
			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: TestNamespaceName,
					Name:      MonitoringResourceName,
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					Export: &dash0common.Export{
						Dash0: &dash0common.Dash0Configuration{
							Endpoint: EndpointDash0Test,
							Authorization: dash0common.Authorization{
								Token: &AuthorizationTokenTest,
							},
						},
					},
					Filter:    testConfig.filter,
					Transform: testConfig.transform,
				},
			})

			if len(testConfig.expectErrorSubstrings) > 0 {
				for _, expectedErrorSubstring := range testConfig.expectErrorSubstrings {
					Expect(err).To(MatchError(ContainSubstring(expectedErrorSubstring)))
				}
			} else {
				Expect(err).ToNot(HaveOccurred())
			}
		},
			Entry("should allow monitoring resource without filter or transform", ottlValidationTestConfig{}),
			Entry("should reject monitoring resource with invalid syntax in span filter", ottlValidationTestConfig{
				filter: &dash0common.Filter{
					Traces: &dash0common.TraceFilter{
						SpanFilter: []string{
							"invalid_syntax(...",
						},
					},
				},
				expectErrorSubstrings: []string{
					`admission webhook "validate-monitoring.dash0.com" denied the request: `,
					"unable to parse OTTL condition \"invalid_syntax(...\": 1:15: condition has invalid syntax near `(...`: (expected <opcomparison> Value)",
				},
			}),
			Entry("should reject monitoring resource with invalid syntax in span event filter", ottlValidationTestConfig{
				filter: &dash0common.Filter{
					Traces: &dash0common.TraceFilter{
						SpanEventFilter: []string{
							"invalid_syntax(...",
						},
					},
				},
				expectErrorSubstrings: []string{
					`admission webhook "validate-monitoring.dash0.com" denied the request: `,
					"unable to parse OTTL condition \"invalid_syntax(...\": 1:15: condition has invalid syntax near `(...`: (expected <opcomparison> Value)",
				},
			}),
			Entry("should reject monitoring resource with invalid syntax in metric filter", ottlValidationTestConfig{
				filter: &dash0common.Filter{
					Metrics: &dash0common.MetricFilter{
						MetricFilter: []string{
							`IsMatch(name, "^kafka\.consumer\.(?!records_consumed_total).*")`,
							`IsMatch(name, "^kafka\.producer\.(?!record_error_rate).*")`,
						},
					},
				},
				expectErrorSubstrings: []string{
					`admission webhook "validate-monitoring.dash0.com" denied the request: `,
					`unable to parse OTTL condition "IsMatch(name, \"^kafka\\.consumer\\.(?!records_consumed_total).*\")": 1:15: condition failed to parse near ` +
						"`" + `"^kafka\.c` + "`" + `: invalid quoted string "\"^kafka\\.consumer\\.(?!records_consumed_total).*\"": invalid syntax`,
					`unable to parse OTTL condition "IsMatch(name, \"^kafka\\.producer\\.(?!record_error_rate).*\")": 1:15: condition failed to parse near ` +
						"`" + `"^kafka\.p` + "`" + `: invalid quoted string "\"^kafka\\.producer\\.(?!record_error_rate).*\"": invalid syntax`,
				},
			}),
			Entry("should reject monitoring resource with invalid syntax in metric datapoint filter", ottlValidationTestConfig{
				filter: &dash0common.Filter{
					Metrics: &dash0common.MetricFilter{
						DataPointFilter: []string{
							"invalid_syntax(...",
						},
					},
				},
				expectErrorSubstrings: []string{
					`admission webhook "validate-monitoring.dash0.com" denied the request: `,
					"unable to parse OTTL condition \"invalid_syntax(...\": 1:15: condition has invalid syntax near `(...`: (expected <opcomparison> Value)",
				},
			}),
			Entry("should reject monitoring resource with invalid syntax in log record filter", ottlValidationTestConfig{
				filter: &dash0common.Filter{
					Logs: &dash0common.LogFilter{
						LogRecordFilter: []string{
							"invalid_syntax(...",
						},
					},
				},
				expectErrorSubstrings: []string{
					`admission webhook "validate-monitoring.dash0.com" denied the request: `,
					"unable to parse OTTL condition \"invalid_syntax(...\": 1:15: condition has invalid syntax near `(...`: (expected <opcomparison> Value)",
				},
			}),
			Entry("should reject monitoring resource with invalid syntax in deprecated log_records filter", ottlValidationTestConfig{
				filter: &dash0common.Filter{
					Logs: &dash0common.LogFilter{
						DeprecatedLogRecordFilter: []string{
							"invalid_syntax(...",
						},
					},
				},
				expectErrorSubstrings: []string{
					`admission webhook "validate-monitoring.dash0.com" denied the request: `,
					"unable to parse OTTL condition \"invalid_syntax(...\": 1:15: condition has invalid syntax near `(...`: (expected <opcomparison> Value)",
				},
			}),
			Entry("should allow monitoring resource with log_record and deprecated log_records filter", ottlValidationTestConfig{
				filter: &dash0common.Filter{
					Logs: &dash0common.LogFilter{
						LogRecordFilter:           []string{`IsMatch(body, ".*password.*")`},
						DeprecatedLogRecordFilter: []string{`severity_number < SEVERITY_NUMBER_WARN`},
					},
				},
			}),
			Entry("should reject monitoring resource with invalid syntax in profile filter", ottlValidationTestConfig{
				filter: &dash0common.Filter{
					Profiles: &dash0common.ProfileFilter{
						ProfileFilter: []string{
							"invalid_syntax(...",
						},
					},
				},
				expectErrorSubstrings: []string{
					`admission webhook "validate-monitoring.dash0.com" denied the request: `,
					"unable to parse OTTL condition \"invalid_syntax(...\": 1:15: condition has invalid syntax near `(...`: (expected <opcomparison> Value)",
				},
			}),
			Entry("should allow monitoring resource with valid filter", ottlValidationTestConfig{
				filter: &dash0common.Filter{
					Traces: &dash0common.TraceFilter{
						SpanFilter: []string{
							`attributes["http.route"] == "/ready"`,
							`attributes["http.route"] == "/metrics"`,
						},
						SpanEventFilter: []string{
							`attributes["grpc"] == true`,
							`IsMatch(name, ".*grpc.*")`,
						},
					},
					Metrics: &dash0common.MetricFilter{
						MetricFilter: []string{
							`name == "k8s.replicaset.available"`,
							`name == "k8s.replicaset.desired"`,
						},
						DataPointFilter: []string{
							`metric.type == METRIC_DATA_TYPE_SUMMARY`,
							`resource.attributes["service.name"] == "my_service_name"`,
						},
					},
					Logs: &dash0common.LogFilter{
						LogRecordFilter: []string{
							`IsMatch(body, ".*password.*")`,
							`severity_number < SEVERITY_NUMBER_WARN`,
						},
					},
					Profiles: &dash0common.ProfileFilter{
						ProfileFilter: []string{
							`duration > 1000000`,
						},
					},
				},
			}),
			Entry("should reject monitoring resource with invalid profiles transform", ottlValidationTestConfig{
				transform: &dash0common.Transform{
					Profiles: []json.RawMessage{
						[]byte(`"invalid_syntax(..."`),
					},
				},
				expectErrorSubstrings: []string{
					`admission webhook "validate-monitoring.dash0.com" denied the request: `,
					"1:16: statement has invalid syntax near `...`: (expected \")\" Key*)",
				},
			}),
			Entry("should reject monitoring resource with invalid traces transform", ottlValidationTestConfig{
				transform: &dash0common.Transform{
					Traces: []json.RawMessage{
						[]byte(`"invalid_syntax(..."`),
					},
				},
				expectErrorSubstrings: []string{
					`admission webhook "validate-monitoring.dash0.com" denied the request: `,
					"1:16: statement has invalid syntax near `...`: (expected \")\" Key*)",
				},
			}),
			Entry("should reject monitoring resource with invalid metrics transform", ottlValidationTestConfig{
				transform: &dash0common.Transform{
					Metrics: []json.RawMessage{
						[]byte(`"invalid_syntax(..."`),
					},
				},
				expectErrorSubstrings: []string{
					`admission webhook "validate-monitoring.dash0.com" denied the request: `,
					"1:16: statement has invalid syntax near `...`: (expected \")\" Key*)",
				},
			}),
			Entry("should reject monitoring resource with invalid logs transform", ottlValidationTestConfig{
				transform: &dash0common.Transform{
					Logs: []json.RawMessage{
						[]byte(`"invalid_syntax(..."`),
					},
				},
				expectErrorSubstrings: []string{
					`admission webhook "validate-monitoring.dash0.com" denied the request: `,
					"1:16: statement has invalid syntax near `...`: (expected \")\" Key*)",
				},
			}),
			Entry("should allow monitoring resource with valid transform", ottlValidationTestConfig{
				transform: &dash0common.Transform{
					Traces: []json.RawMessage{
						[]byte(`"truncate_all(span.attributes, 1024)"`),
					},
					Metrics: []json.RawMessage{
						[]byte(`{
					        "conditions": [ "metric.type == METRIC_DATA_TYPE_SUM" ],
					        "statements": [ "truncate_all(datapoint.attributes, 1024)" ]
					    }`),
					},
					Logs: []json.RawMessage{
						[]byte(`"truncate_all(log.attributes, 1024)"`),
					},
					Profiles: []json.RawMessage{
						[]byte(`"truncate_all(profile.attributes, 1024)"`),
					},
				},
			}),
			Entry("should allow monitoring resource with a converter name as a function argument in a transform without context", ottlValidationTestConfig{
				transform: &dash0common.Transform{
					Logs: []json.RawMessage{
						[]byte(`"replace_pattern(log.attributes[\"user.email\"], \"^(.*)$\", \"$$1\", SHA256)"`),
					},
				},
			}),
			Entry("should reject monitoring resource with an unknown transform context", ottlValidationTestConfig{
				transform: &dash0common.Transform{
					Logs: []json.RawMessage{
						[]byte(`{
					        "context": "no_such_context",
					        "statements": [ "truncate_all(log.attributes, 1024)" ]
					    }`),
					},
				},
				expectErrorSubstrings: []string{
					`unknown context no_such_context`,
				},
			}),
			Entry("should reject monitoring resource with invalid syntax in transform conditions", ottlValidationTestConfig{
				transform: &dash0common.Transform{
					Metrics: []json.RawMessage{
						[]byte(`{
					        "conditions": [ "invalid_syntax(..." ],
					        "statements": [ "truncate_all(datapoint.attributes, 1024)" ]
					    }`),
					},
				},
				expectErrorSubstrings: []string{
					"1:15: condition has invalid syntax near `(...`: (expected <opcomparison> Value)",
				},
			}),
			Entry("should reject monitoring resource with an undefined transform function", ottlValidationTestConfig{
				transform: &dash0common.Transform{
					Traces: []json.RawMessage{
						[]byte(`"no_such_function(span.attributes)"`),
					},
				},
				expectErrorSubstrings: []string{
					`inferred context "span" does not support the function "no_such_function"`,
				},
			}),
			Entry("should reject monitoring resource with an undefined filter function", ottlValidationTestConfig{
				filter: &dash0common.Filter{
					Logs: &dash0common.LogFilter{
						LogRecordFilter: []string{`NoSuchFunction(body)`},
					},
				},
				expectErrorSubstrings: []string{
					`undefined function "NoSuchFunction"`,
				},
			}),
			Entry("should allow all error modes in filter and transform", ottlValidationTestConfig{
				filter: &dash0common.Filter{
					ErrorMode: dash0common.FilterTransformErrorModeSilent,
					Logs: &dash0common.LogFilter{
						LogRecordFilter: []string{`IsMatch(body, ".*password.*")`},
					},
				},
				transform: &dash0common.Transform{
					ErrorMode: new(dash0common.FilterTransformErrorModePropagate),
					Logs: []json.RawMessage{
						[]byte(`{
					        "context": "log",
					        "error_mode": "ignore",
					        "statements": [ "truncate_all(log.attributes, 1024)" ]
					    }`),
					},
				},
			}),
		)

		type autoMonitoringNamespaceValidationTestConfig struct {
			doNotCreateOperatorConfiguration bool
			autoMonitorNamespacesEnabled     *bool
			namespace                        string
			labelSelector                    string
			namespaceLabels                  map[string]string
			monitoringResourceLabels         map[string]string
			expectRejection                  bool
		}

		DescribeTable("should reject custom monitoring resources in automatically monitored namespaces", func(
			config autoMonitoringNamespaceValidationTestConfig,
		) {
			namespace := config.namespace
			if namespace == "" {
				namespace = TestNamespaceName
			}

			if len(config.namespaceLabels) > 0 {
				ns := &corev1.Namespace{}
				Expect(k8sClient.Get(ctx, types.NamespacedName{Name: namespace}, ns)).To(Succeed())
				previousLabels := ns.Labels
				ns.Labels = config.namespaceLabels
				Expect(k8sClient.Update(ctx, ns)).To(Succeed())
				DeferCleanup(func() {
					ns := &corev1.Namespace{}
					Expect(k8sClient.Get(ctx, types.NamespacedName{Name: namespace}, ns)).To(Succeed())
					ns.Labels = previousLabels
					Expect(k8sClient.Update(ctx, ns)).To(Succeed())
				})
			}

			if !config.doNotCreateOperatorConfiguration {
				operatorConfigurationResource := CreateOperatorConfigurationResourceWithSpec(
					ctx,
					k8sClient,
					dash0v1alpha1.Dash0OperatorConfigurationSpec{
						Exports: Dash0ExportsWithEndpointAndTokenSingle(),
						AutoMonitorNamespaces: dash0v1alpha1.AutoMonitorNamespaces{
							Enabled:       config.autoMonitorNamespacesEnabled,
							LabelSelector: config.labelSelector,
						},
					},
				)
				operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
				Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())
			}

			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: namespace,
					Name:      MonitoringResourceName,
					Labels:    config.monitoringResourceLabels,
				},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeNone,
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
					},
				},
			})

			if config.expectRejection {
				Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf(
					"admission webhook \"validate-monitoring.dash0.com\" denied the request: "+
						"Namespace \"%s\" is automatically managed by Dash0. Adding a custom Dash0 monitoring "+
						"resource to an automatically managed namespace is not allowed.",
					namespace,
				))))
			} else {
				Expect(err).ToNot(HaveOccurred())
			}
		},
			Entry("do not reject due to autoMonitorNamespaces when there is no operator configuration resource",
				autoMonitoringNamespaceValidationTestConfig{
					doNotCreateOperatorConfiguration: true,
					expectRejection:                  false,
				},
			),
			Entry("allow when autoMonitorNamespaces is explicitly disabled",
				autoMonitoringNamespaceValidationTestConfig{
					autoMonitorNamespacesEnabled: new(false),
					expectRejection:              false,
				},
			),
			Entry("allow when autoMonitorNamespaces is not set",
				autoMonitoringNamespaceValidationTestConfig{
					autoMonitorNamespacesEnabled: nil,
					expectRejection:              false,
				},
			),
			Entry("reject when autoMonitorNamespaces is enabled and the auto-monitoring label is absent",
				autoMonitoringNamespaceValidationTestConfig{
					autoMonitorNamespacesEnabled: new(true),
					expectRejection:              true,
				},
			),
			Entry("allow when autoMonitorNamespaces is enabled and the resource has the auto-monitoring label",
				autoMonitoringNamespaceValidationTestConfig{
					autoMonitorNamespacesEnabled: new(true),
					monitoringResourceLabels:     map[string]string{util.AutoMonitoredNamespaceLabel: "true"},
					expectRejection:              false,
				},
			),
			Entry("reject when namespace matches the default label selector (no labels on namespace)",
				// Default selector "dash0.com/enable!=false" matches a namespace that has no labels at all.
				autoMonitoringNamespaceValidationTestConfig{
					autoMonitorNamespacesEnabled: new(true),
					labelSelector:                "dash0.com/enable!=false",
					expectRejection:              true,
				},
			),
			Entry("allow when namespace has opted out via dash0.com/enable=false",
				autoMonitoringNamespaceValidationTestConfig{
					autoMonitorNamespacesEnabled: new(true),
					labelSelector:                "dash0.com/enable!=false",
					namespaceLabels:              map[string]string{"dash0.com/enable": "false"},
					expectRejection:              false,
				},
			),
			Entry("allow when namespace does not carry a label required by a custom selector",
				autoMonitoringNamespaceValidationTestConfig{
					autoMonitorNamespacesEnabled: new(true),
					labelSelector:                "dash0.com/monitor-this-namespace=true",
					expectRejection:              false,
				},
			),
			Entry("reject when namespace matches a custom label selector",
				autoMonitoringNamespaceValidationTestConfig{
					autoMonitorNamespacesEnabled: new(true),
					labelSelector:                "dash0.com/monitor-this-namespace=true",
					namespaceLabels:              map[string]string{"dash0.com/monitor-this-namespace": "true"},
					expectRejection:              true,
				},
			),
			Entry("allow manually managed monitoring resource in a restricted namespace",
				autoMonitoringNamespaceValidationTestConfig{
					namespace:                    "kube-system",
					autoMonitorNamespacesEnabled: new(true),
					labelSelector:                "dash0.com/enable!=false",
					expectRejection:              false,
				},
			),
			Entry("allow manually managed monitoring resource in the operator namespace",
				autoMonitoringNamespaceValidationTestConfig{
					namespace:                    OperatorNamespace,
					autoMonitorNamespacesEnabled: new(true),
					labelSelector:                "dash0.com/enable!=false",
					expectRejection:              false,
				},
			),
		)

		It("should allow monitoring resource creation with only export set (mutating webhook migrates it)", func() {
			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					Export: Dash0ExportWithEndpointAndToken(),
				},
			})

			Expect(err).ToNot(HaveOccurred())
		})

		Describe("Dash0 API and export settings", func() {
			dash0ApiConfigurations := func() []dash0common.Dash0ApiConfiguration {
				return []dash0common.Dash0ApiConfiguration{{
					Endpoint:      ApiEndpointTest,
					Authorization: dash0common.Authorization{Token: &AuthorizationTokenTest},
				}}
			}

			telemetryDisabledSpec := func() dash0v1beta1.Dash0MonitoringSpec {
				return dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						Mode: dash0common.InstrumentWorkloadsModeNone,
					},
					LogCollection:      dash0common.LogCollection{Enabled: new(false)},
					EventCollection:    dash0common.EventCollection{Enabled: new(false)},
					PrometheusScraping: dash0common.PrometheusScraping{Enabled: new(false)},
				}
			}

			createOperatorConfiguration := func(spec dash0v1alpha1.Dash0OperatorConfigurationSpec) {
				operatorConfigurationResource := CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, spec)
				operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
				Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())
			}

			marshal := func(spec dash0v1beta1.Dash0MonitoringSpec) []byte {
				monitoringResource := DefaultMonitoringResourceWithName(
					types.NamespacedName{Namespace: TestNamespaceName, Name: MonitoringResourceName},
				)
				spec.InstrumentWorkloads.LabelSelector = monitoringResource.Spec.InstrumentWorkloads.LabelSelector
				monitoringResource.Spec = spec
				monitoringResource.Finalizers = []string{dash0common.MonitoringFinalizerId}
				raw, err := json.Marshal(monitoringResource)
				Expect(err).ToNot(HaveOccurred())
				return raw
			}

			handleCreateWith := func(
				handler *MonitoringValidationWebhookHandler,
				spec dash0v1beta1.Dash0MonitoringSpec,
			) admission.Response {
				return handler.Handle(
					ctx, admission.Request{
						AdmissionRequest: admissionv1.AdmissionRequest{
							Operation: admissionv1.Create,
							Namespace: TestNamespaceName,
							Name:      MonitoringResourceName,
							Object:    runtime.RawExtension{Raw: marshal(spec)},
						},
					})
			}

			handleCreate := func(spec dash0v1beta1.Dash0MonitoringSpec) admission.Response {
				return handleCreateWith(
					NewMonitoringValidationWebhookHandler(k8sClient, OperatorNamespace, true, true, false),
					spec,
				)
			}

			handleUpdate := func(oldSpec, newSpec dash0v1beta1.Dash0MonitoringSpec) admission.Response {
				return NewMonitoringValidationWebhookHandler(k8sClient, OperatorNamespace, true, true, false).Handle(
					ctx, admission.Request{
						AdmissionRequest: admissionv1.AdmissionRequest{
							Operation: admissionv1.Update,
							Namespace: TestNamespaceName,
							Name:      MonitoringResourceName,
							Object:    runtime.RawExtension{Raw: marshal(newSpec)},
							OldObject: runtime.RawExtension{Raw: marshal(oldSpec)},
						},
					})
			}

			It("should reject dash0Api together with the deprecated apiEndpoint", func() {
				createOperatorConfiguration(dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: Dash0ExportsWithEndpointAndTokenSingle(),
				})
				response := handleCreate(dash0v1beta1.Dash0MonitoringSpec{
					Exports:  []dash0common.Export{*Dash0ExportWithEndpointTokenAndCustomDatasetAndApiEndpoint()},
					Dash0Api: dash0ApiConfigurations(),
				})
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(Equal(ErrorMessageMonitoringDash0ApiAndApiEndpointAreMutuallyExclusive))
			})

			It("should allow dash0Api without warnings", func() {
				createOperatorConfiguration(dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: Dash0ExportsWithEndpointAndTokenSingle(),
				})
				response := handleCreate(dash0v1beta1.Dash0MonitoringSpec{
					Exports:  Dash0ExportsWithEndpointAndTokenSingle(),
					Dash0Api: dash0ApiConfigurations(),
				})
				Expect(response.Allowed).To(BeTrue())
				Expect(response.Warnings).To(BeEmpty())
			})

			It("should warn about the deprecated apiEndpoint", func() {
				createOperatorConfiguration(dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: Dash0ExportsWithEndpointAndTokenSingle(),
				})
				response := handleCreate(dash0v1beta1.Dash0MonitoringSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointTokenAndCustomDatasetAndApiEndpoint()},
				})
				Expect(response.Allowed).To(BeTrue())
				Expect(response.Warnings).To(Equal([]string{WarningMonitoringDeprecatedApiEndpoint}))
			})

			It("should reject exports if the operator configuration resource has no exports", func() {
				createOperatorConfiguration(dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
					Dash0Api:       dash0ApiConfigurations(),
				})
				response := handleCreate(dash0v1beta1.Dash0MonitoringSpec{
					Exports: Dash0ExportsWithEndpointAndTokenSingle(),
				})
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(Equal(ErrorMessageMonitoringExportsWithoutDefaultExport))
			})

			It("should allow an update that keeps the exports if the operator configuration resource has no exports", func() {
				createOperatorConfiguration(dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
				})
				oldSpec := dash0v1beta1.Dash0MonitoringSpec{
					Exports: Dash0ExportsWithEndpointAndTokenSingle(),
				}
				newSpec := oldSpec
				newSpec.Dash0Api = dash0ApiConfigurations()
				response := handleUpdate(oldSpec, newSpec)
				Expect(response.Allowed).To(BeTrue())
			})

			It("should reject an update that changes the exports if the operator configuration resource has no exports", func() {
				createOperatorConfiguration(dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
				})
				oldSpec := dash0v1beta1.Dash0MonitoringSpec{
					Exports: Dash0ExportsWithEndpointAndTokenSingle(),
				}
				newSpec := dash0v1beta1.Dash0MonitoringSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointTokenAndCustomDataset()},
				}
				response := handleUpdate(oldSpec, newSpec)
				Expect(response.Allowed).To(BeFalse())
				Expect(response.Result.Message).To(Equal(ErrorMessageMonitoringExportsWithoutDefaultExport))
			})

			It("should allow a monitoring resource without exports if telemetry collection is disabled and the operator configuration resource has no exports", func() {
				createOperatorConfiguration(dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring:      dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{Enabled: new(false)},
					Dash0Api:            dash0ApiConfigurations(),
				})
				spec := telemetryDisabledSpec()
				spec.Dash0Api = dash0ApiConfigurations()
				response := handleCreate(spec)
				Expect(response.Allowed).To(BeTrue())
				Expect(response.Warnings).To(BeEmpty())
			})

			It("should warn about exports if telemetry collection is disabled", func() {
				createOperatorConfiguration(dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring:      dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{Enabled: new(false)},
				})
				spec := telemetryDisabledSpec()
				spec.Exports = Dash0ExportsWithEndpointAndTokenSingle()
				response := handleCreate(spec)
				Expect(response.Allowed).To(BeTrue())
				Expect(response.Warnings).To(Equal([]string{WarningMonitoringExportsWithTelemetryCollectionDisabled}))
			})

			type exportWarningsTestConfig struct {
				signalControlSceOnlyMode     bool
				noOperatorConfiguration      bool
				operatorConfigurationExports []dash0common.Export
				// signalControlEnabled is the spec.enabled value of the Dash0SignalControl resource, nil creates none.
				signalControlEnabled *bool
				exports              []dash0common.Export
				expectedWarnings     []string
			}

			DescribeTable("export warnings when telemetry collection is disabled via Helm",
				func(testConfig exportWarningsTestConfig) {
					if !testConfig.noOperatorConfiguration {
						createOperatorConfiguration(dash0v1alpha1.Dash0OperatorConfigurationSpec{
							Exports:             testConfig.operatorConfigurationExports,
							SelfMonitoring:      dash0v1alpha1.SelfMonitoring{Enabled: new(false)},
							TelemetryCollection: dash0v1alpha1.TelemetryCollection{Enabled: new(false)},
						})
					}
					if testConfig.signalControlEnabled != nil {
						signalControl := &dash0v1alpha1.Dash0SignalControl{
							ObjectMeta: metav1.ObjectMeta{Name: "dash0-signal-control-test"},
							Spec:       dash0v1alpha1.Dash0SignalControlSpec{Enabled: testConfig.signalControlEnabled},
						}
						Expect(k8sClient.Create(ctx, signalControl)).To(Succeed())
						DeferCleanup(func() {
							Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, signalControl))).To(Succeed())
						})
					}
					spec := telemetryDisabledSpec()
					spec.Exports = testConfig.exports
					// Disabling telemetry collection via Helm implies operator.instrumentation.enabled=false.
					response := handleCreateWith(
						NewMonitoringValidationWebhookHandler(
							k8sClient, OperatorNamespace, false, false, testConfig.signalControlSceOnlyMode,
						),
						spec,
					)
					Expect(response.Allowed).To(BeTrue())
					if len(testConfig.expectedWarnings) == 0 {
						Expect(response.Warnings).To(BeEmpty())
					} else {
						Expect(response.Warnings).To(Equal(testConfig.expectedWarnings))
					}
				},
				Entry("SCE-only mode, Dash0 export", exportWarningsTestConfig{
					signalControlSceOnlyMode:     true,
					operatorConfigurationExports: Dash0ExportsWithEndpointAndTokenSingle(),
					signalControlEnabled:         new(true),
					exports:                      Dash0ExportsWithEndpointAndTokenSingle(),
				}),
				Entry("SCE-only mode, gRPC export", exportWarningsTestConfig{
					signalControlSceOnlyMode:     true,
					operatorConfigurationExports: Dash0ExportsWithEndpointAndTokenSingle(),
					signalControlEnabled:         new(true),
					exports:                      []dash0common.Export{*GrpcExportTest()},
					expectedWarnings:             []string{WarningMonitoringNonDash0ExportsInSceOnlyMode},
				}),
				Entry("SCE-only mode, HTTP export", exportWarningsTestConfig{
					signalControlSceOnlyMode:     true,
					operatorConfigurationExports: Dash0ExportsWithEndpointAndTokenSingle(),
					signalControlEnabled:         new(true),
					exports:                      []dash0common.Export{*HttpExportTest()},
					expectedWarnings:             []string{WarningMonitoringNonDash0ExportsInSceOnlyMode},
				}),
				Entry("SCE-only mode, Dash0 and gRPC export", exportWarningsTestConfig{
					signalControlSceOnlyMode:     true,
					operatorConfigurationExports: Dash0ExportsWithEndpointAndTokenSingle(),
					signalControlEnabled:         new(true),
					exports:                      []dash0common.Export{*Dash0ExportWithEndpointAndToken(), *GrpcExportTest()},
					expectedWarnings:             []string{WarningMonitoringNonDash0ExportsInSceOnlyMode},
				}),
				Entry("SCE-only mode, Dash0 export, no Dash0SignalControl resource", exportWarningsTestConfig{
					signalControlSceOnlyMode:     true,
					operatorConfigurationExports: Dash0ExportsWithEndpointAndTokenSingle(),
					exports:                      Dash0ExportsWithEndpointAndTokenSingle(),
					expectedWarnings: []string{
						WarningMonitoringExportsWithoutSignalControlCollectorInSceOnlyMode,
					},
				}),
				Entry("SCE-only mode, gRPC export, no Dash0SignalControl resource", exportWarningsTestConfig{
					signalControlSceOnlyMode:     true,
					operatorConfigurationExports: Dash0ExportsWithEndpointAndTokenSingle(),
					exports:                      []dash0common.Export{*GrpcExportTest()},
					expectedWarnings: []string{
						WarningMonitoringExportsWithoutSignalControlCollectorInSceOnlyMode,
					},
				}),
				Entry("SCE-only mode, Dash0 export, disabled Dash0SignalControl resource", exportWarningsTestConfig{
					signalControlSceOnlyMode:     true,
					operatorConfigurationExports: Dash0ExportsWithEndpointAndTokenSingle(),
					signalControlEnabled:         new(false),
					exports:                      Dash0ExportsWithEndpointAndTokenSingle(),
					expectedWarnings: []string{
						WarningMonitoringExportsWithoutSignalControlCollectorInSceOnlyMode,
					},
				}),
				Entry("SCE-only mode, Dash0 export, operator configuration without exports", exportWarningsTestConfig{
					signalControlSceOnlyMode: true,
					signalControlEnabled:     new(true),
					exports:                  Dash0ExportsWithEndpointAndTokenSingle(),
					expectedWarnings: []string{
						WarningMonitoringExportsWithoutSignalControlCollectorInSceOnlyMode,
					},
				}),
				Entry("SCE-only mode, gRPC export, operator configuration with a gRPC export", exportWarningsTestConfig{
					signalControlSceOnlyMode:     true,
					operatorConfigurationExports: []dash0common.Export{*GrpcExportTest()},
					signalControlEnabled:         new(true),
					exports:                      []dash0common.Export{*GrpcExportTest()},
					expectedWarnings: []string{
						WarningMonitoringExportsWithoutSignalControlCollectorInSceOnlyMode,
					},
				}),
				Entry("SCE-only mode, Dash0 export, no operator configuration", exportWarningsTestConfig{
					signalControlSceOnlyMode: true,
					noOperatorConfiguration:  true,
					signalControlEnabled:     new(true),
					exports:                  Dash0ExportsWithEndpointAndTokenSingle(),
					expectedWarnings: []string{
						WarningMonitoringExportsWithoutSignalControlCollectorInSceOnlyMode,
					},
				}),
				Entry("telemetry collection disabled without SignalControl, Dash0 export", exportWarningsTestConfig{
					operatorConfigurationExports: Dash0ExportsWithEndpointAndTokenSingle(),
					exports:                      Dash0ExportsWithEndpointAndTokenSingle(),
					expectedWarnings:             []string{WarningMonitoringExportsWithTelemetryCollectionDisabled},
				}),
			)
		})
	})
})
