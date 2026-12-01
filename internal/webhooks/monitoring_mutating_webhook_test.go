// SPDX-FileCopyrightText: Copyright 2025 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package webhooks

import (
	"encoding/json"

	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
	"sigs.k8s.io/yaml"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

type disableLogCollectionTestCase struct {
	namespace              string
	monitoringResourceSpec dash0v1beta1.Dash0MonitoringSpec
	expectPatch            bool
	expectedValue          *bool
}

type monitoringResourceMutationTestConfig struct {
	telemetryCollectionEnabled bool
	spec                       dash0v1beta1.Dash0MonitoringSpec
	wanted                     dash0v1beta1.Dash0MonitoringSpec
}

type normalizeTelemetryRelatedSettingsTestConfig struct {
	spec   dash0v1beta1.Dash0MonitoringSpec
	wanted dash0v1beta1.Dash0MonitoringSpec
}

type normalizeTransformSpecTestCase struct {
	monitoringResourceSpec string
	expected               *dash0common.NormalizedTransformSpec
}

type migrateExportToExportsTestConfig struct {
	operation admissionv1.Operation
	oldSpec   *dash0v1beta1.Dash0MonitoringSpec
	spec      dash0v1beta1.Dash0MonitoringSpec
	wanted    dash0v1beta1.Dash0MonitoringSpec
}

const (
	errorModeKey  = "error_mode"
	contextKey    = "context"
	conditionsKey = "conditions"
	statementsKey = "statements"
)

var _ = Describe("The mutation webhook for the monitoring resource", func() {
	logger := logd.FromContext(ctx)

	Describe("when mutating the operator configuration resource", func() {

		DescribeTable("should disable log collection in the operator namespace", func(testCase disableLogCollectionTestCase) {
			spec := testCase.monitoringResourceSpec
			patchRequired := monitoringMutatingWebhookHandler.overrideLogCollectionDefault(
				toAdmissionRequest(testCase.namespace, spec),
				&spec,
				logger,
			)
			Expect(patchRequired).To(Equal(testCase.expectPatch))
			if testCase.expectPatch {
				Expect(spec.LogCollection.Enabled).ToNot(BeNil())
			}
			if testCase.expectedValue != nil {
				Expect(*spec.LogCollection.Enabled).To(Equal(*testCase.expectedValue))
			}
		},
			Entry("with an empty spec in an arbitrary namespace", disableLogCollectionTestCase{
				namespace:              "some-namespace",
				monitoringResourceSpec: dash0v1beta1.Dash0MonitoringSpec{},
				expectPatch:            false,
				expectedValue:          nil,
			}),
			Entry("with an empty spec in the operator namespace", disableLogCollectionTestCase{
				namespace:              OperatorNamespace,
				monitoringResourceSpec: dash0v1beta1.Dash0MonitoringSpec{},
				expectPatch:            true,
				expectedValue:          new(false),
			}),
			Entry("with log collection disabled in an arbitrary namespace", disableLogCollectionTestCase{
				namespace: "some-namespace",
				monitoringResourceSpec: dash0v1beta1.Dash0MonitoringSpec{
					LogCollection: dash0common.LogCollection{
						Enabled: new(false),
					},
				},
				expectPatch:   false,
				expectedValue: new(false),
			}),
			Entry("with log collection disabled in the operator namespace", disableLogCollectionTestCase{
				namespace: OperatorNamespace,
				monitoringResourceSpec: dash0v1beta1.Dash0MonitoringSpec{
					LogCollection: dash0common.LogCollection{
						Enabled: new(false),
					},
				},
				expectPatch:   false,
				expectedValue: new(false),
			}),
			Entry("with log collection enabled in an arbitrary namespace", disableLogCollectionTestCase{
				namespace: "some-namespace",
				monitoringResourceSpec: dash0v1beta1.Dash0MonitoringSpec{
					LogCollection: dash0common.LogCollection{
						Enabled: new(true),
					},
				},
				expectPatch:   false,
				expectedValue: new(true),
			}),
			Entry("with log collection enabled in the operator namespace", disableLogCollectionTestCase{
				namespace: OperatorNamespace,
				monitoringResourceSpec: dash0v1beta1.Dash0MonitoringSpec{
					LogCollection: dash0common.LogCollection{
						Enabled: new(true),
					},
				},
				expectPatch:   true,
				expectedValue: new(false),
			}),
		)

		DescribeTable("should normalize the resource spec when telemetry collection is enabled", func(testConfig normalizeTelemetryRelatedSettingsTestConfig) {
			spec := testConfig.spec
			monitoringMutatingWebhookHandler.setTelemetryCollectionRelatedDefaults(
				toAdmissionRequest(TestNamespaceName, spec),
				&dash0v1alpha1.Dash0OperatorConfigurationSpec{},
				&spec,
			)
			Expect(spec).To(Equal(testConfig.wanted))
		},
			Entry("given an empty spec, set all default values",
				normalizeTelemetryRelatedSettingsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeAll,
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
				}),
			Entry("given empty structs, set all default values",
				normalizeTelemetryRelatedSettingsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{
						LogCollection:      dash0common.LogCollection{},
						EventCollection:    dash0common.EventCollection{},
						PrometheusScraping: dash0common.PrometheusScraping{},
					},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeAll,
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
				}),
			Entry("do not change values that have been set explicitly",
				normalizeTelemetryRelatedSettingsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeNone,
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
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeNone,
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
				}),
		)

		DescribeTable("should normalize the resource spec when telemetry collection is disabled", func(testConfig normalizeTelemetryRelatedSettingsTestConfig) {
			spec := testConfig.spec
			monitoringMutatingWebhookHandler.setTelemetryCollectionRelatedDefaults(
				toAdmissionRequest(TestNamespaceName, spec),
				&dash0v1alpha1.Dash0OperatorConfigurationSpec{
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
				&spec,
			)
			Expect(spec).To(Equal(testConfig.wanted))
		},
			Entry("given an empty spec, set all default values",
				normalizeTelemetryRelatedSettingsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeNone,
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
				}),
			Entry("given empty structs, set all default values",
				normalizeTelemetryRelatedSettingsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{
						LogCollection:      dash0common.LogCollection{},
						EventCollection:    dash0common.EventCollection{},
						PrometheusScraping: dash0common.PrometheusScraping{},
					},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeNone,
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
				}),
			Entry("do not change values that have been set explicitly",
				// this is an invalid config, but the validation is not covered by this test
				normalizeTelemetryRelatedSettingsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeAll,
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
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeAll,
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
				}),
		)

		DescribeTable("should normalize the resource spec if telemetry collection is disabled via Helm", func(testConfig normalizeTelemetryRelatedSettingsTestConfig) {
			handler := NewMonitoringMutatingWebhookHandler(k8sClient, OperatorNamespace, false, true)
			spec := testConfig.spec
			// no operator configuration resource exists yet
			handler.setTelemetryCollectionRelatedDefaults(toAdmissionRequest(TestNamespaceName, spec), nil, &spec)
			Expect(spec).To(Equal(testConfig.wanted))
		},
			Entry("given an empty spec, disable instrumentation and collection by default",
				normalizeTelemetryRelatedSettingsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeNone,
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
				}),
		)

		DescribeTable("should normalize the resource spec if workload instrumentation is disabled", func(testConfig normalizeTelemetryRelatedSettingsTestConfig) {
			handler := NewMonitoringMutatingWebhookHandler(k8sClient, OperatorNamespace, true, false)
			spec := testConfig.spec
			handler.setTelemetryCollectionRelatedDefaults(toAdmissionRequest(TestNamespaceName, spec), nil, &spec)
			Expect(spec).To(Equal(testConfig.wanted))
		},
			Entry("given an empty spec, disable instrumentation, but enable collection by default",
				normalizeTelemetryRelatedSettingsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeNone,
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
				}),
			Entry("given an explicit mode, keep it, the validation webhook rejects it",
				normalizeTelemetryRelatedSettingsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeAll,
						},
					},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeAll,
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
				}),
		)

		DescribeTable("should normalize the transform spec", func(testCase normalizeTransformSpecTestCase) {
			var unmarshalledYaml map[string]any
			Expect(yaml.Unmarshal([]byte(testCase.monitoringResourceSpec), &unmarshalledYaml)).To(Succeed())
			rawSpecJson, err := json.Marshal(unmarshalledYaml)
			Expect(err).ToNot(HaveOccurred())
			response := monitoringMutatingWebhookHandler.Handle(ctx, admission.Request{
				AdmissionRequest: admissionv1.AdmissionRequest{
					Name:      MonitoringResourceName,
					Namespace: "some-namespace",
					Object: runtime.RawExtension{
						Raw: rawSpecJson,
					},
				},
			})

			Expect(response.Allowed).To(BeTrue())

			var normalizedTransformsPatch any
			for _, patch := range response.Patches {
				if patch.Operation == "add" && patch.Path == "/spec/__dash0_internal__normalizedTransform" {
					normalizedTransformsPatch = patch.Value
				}
			}

			if testCase.expected == nil {
				Expect(normalizedTransformsPatch).To(BeNil())
				return
			}

			Expect(normalizedTransformsPatch).ToNot(BeNil())
			patchAsMap, ok := normalizedTransformsPatch.(map[string]any)
			Expect(ok).To(BeTrue())

			expected := *testCase.expected

			verifyNormalizedTransformGroupsForOneSignal(expected.Traces, patchAsMap, "trace_statements")
			verifyNormalizedTransformGroupsForOneSignal(expected.Metrics, patchAsMap, "metric_statements")
			verifyNormalizedTransformGroupsForOneSignal(expected.Logs, patchAsMap, "log_statements")
			verifyNormalizedTransformGroupsForOneSignal(expected.Profiles, patchAsMap, "profile_statements")

		},
			Entry("without a transform spec", normalizeTransformSpecTestCase{
				monitoringResourceSpec: `
spec: {}
`,
				expected: nil,
			}),

			Entry("an empty transform spec", normalizeTransformSpecTestCase{
				monitoringResourceSpec: `
spec:
  transform: {}
`,
				expected: &dash0common.NormalizedTransformSpec{},
			}),

			Entry("a transform spec with flat string trace statements", normalizeTransformSpecTestCase{
				monitoringResourceSpec: `
spec:
  transform:
    trace_statements:
    - 'trace statement 1'
    - 'trace statement 2'
`,
				expected: &dash0common.NormalizedTransformSpec{
					Traces: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"trace statement 1"}},
						{Statements: []string{"trace statement 2"}},
					},
				},
			}),

			Entry("a transform spec with flat string statements for all signal types", normalizeTransformSpecTestCase{
				monitoringResourceSpec: `
spec:
  transform:
    trace_statements:
      - 'trace statement 1'
      - 'trace statement 2'
    metric_statements:
    - 'metric statement 1'
    - 'metric statement 2'
    log_statements:
    - 'log statement 1'
    - 'log statement 2'
    profile_statements:
    - 'profile statement 1'
    - 'profile statement 2'
`,
				expected: &dash0common.NormalizedTransformSpec{
					Traces: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"trace statement 1"}},
						{Statements: []string{"trace statement 2"}},
					},
					Metrics: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"metric statement 1"}},
						{Statements: []string{"metric statement 2"}},
					},
					Logs: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"log statement 1"}},
						{Statements: []string{"log statement 2"}},
					},
					Profiles: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"profile statement 1"}},
						{Statements: []string{"profile statement 2"}},
					},
				},
			}),

			Entry("a transform spec with advanced style trace groups", normalizeTransformSpecTestCase{
				monitoringResourceSpec: `
spec:
  transform:
    trace_statements:
    - context: 'trace context 1'
      error_mode: silent
      conditions:
      - 'trace condition 1.1'
      - 'trace condition 1.2'
      statements:
      - 'trace statement 1.1'
      - 'trace statement 1.2'
    - context: 'trace context 2'
      error_mode: propagate
      conditions:
      - 'trace condition 2.1'
      - 'trace condition 2.2'
      statements:
      - 'trace statement 2.1'
      - 'trace statement 2.2'
`,
				expected: &dash0common.NormalizedTransformSpec{
					Traces: []dash0common.NormalizedTransformGroup{
						{
							Context:    new("trace context 1"),
							ErrorMode:  ptr.To(dash0common.FilterTransformErrorModeSilent),
							Conditions: []string{"trace condition 1.1", "trace condition 1.2"},
							Statements: []string{"trace statement 1.1", "trace statement 1.2"},
						},
						{
							Context:    new("trace context 2"),
							ErrorMode:  ptr.To(dash0common.FilterTransformErrorModePropagate),
							Conditions: []string{"trace condition 2.1", "trace condition 2.2"},
							Statements: []string{"trace statement 2.1", "trace statement 2.2"},
						},
					},
				},
			}),

			Entry("a transform spec with advanced style, but only statements", normalizeTransformSpecTestCase{
				monitoringResourceSpec: `
spec:
  transform:
    trace_statements:
      - statements:
        - 'trace statement 1.1'
        - 'trace statement 1.2'
`,
				expected: &dash0common.NormalizedTransformSpec{
					Traces: []dash0common.NormalizedTransformGroup{
						{
							Statements: []string{"trace statement 1.1", "trace statement 1.2"},
						},
					},
				},
			}),

			Entry("a transform spec with flat string profile statements", normalizeTransformSpecTestCase{
				monitoringResourceSpec: `
spec:
  transform:
    profile_statements:
    - 'profile statement 1'
    - 'profile statement 2'
`,
				expected: &dash0common.NormalizedTransformSpec{
					Profiles: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"profile statement 1"}},
						{Statements: []string{"profile statement 2"}},
					},
				},
			}),

			Entry("a transform spec with all signals and mixed styles", normalizeTransformSpecTestCase{
				monitoringResourceSpec: `
spec:
  transform:
    trace_statements:
    - conditions:
      - 'trace condition 1.1'
      - 'trace condition 1.2'
      statements:
      - 'trace statement 1.1'
      - 'trace statement 1.2'
    - 'trace statement 2'
    - 'trace statement 3'
    metric_statements:
    - 'metric statement 1'
    - conditions:
      - 'metric condition 2.1'
      - 'metric condition 2.2'
      statements:
      - 'metric statement 2.1'
      - 'metric statement 2.2'
    - 'metric statement 3'
    log_statements:
    - 'log statement 1'
    - 'log statement 2'
    - conditions:
      - 'log condition 3.1'
      - 'log condition 3.2'
      statements:
      - 'log statement 3.1'
      - 'log statement 3.2'
    profile_statements:
    - 'profile statement 1'
    - 'profile statement 2'
`,
				expected: &dash0common.NormalizedTransformSpec{
					Traces: []dash0common.NormalizedTransformGroup{
						{
							Conditions: []string{"trace condition 1.1", "trace condition 1.2"},
							Statements: []string{"trace statement 1.1", "trace statement 1.2"},
						},
						{Statements: []string{"trace statement 2"}},
						{Statements: []string{"trace statement 3"}},
					},
					Metrics: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"metric statement 1"}},
						{
							Conditions: []string{"metric condition 2.1", "metric condition 2.2"},
							Statements: []string{"metric statement 2.1", "metric statement 2.2"},
						},
						{Statements: []string{"metric statement 3"}},
					},
					Logs: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"log statement 1"}},
						{Statements: []string{"log statement 2"}},
						{
							Conditions: []string{"log condition 3.1", "log condition 3.2"},
							Statements: []string{"log statement 3.1", "log statement 3.2"},
						},
					},
					Profiles: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"profile statement 1"}},
						{Statements: []string{"profile statement 2"}},
					},
				},
			}),
		)

		It("should clear the normalized transform spec when the transform has been removed", func() {
			spec := dash0v1beta1.Dash0MonitoringSpec{
				NormalizedTransformSpec: &dash0common.NormalizedTransformSpec{
					Traces: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"truncate_all(span.attributes, 128)"}},
					},
				},
			}

			patchRequired, errorResponse := monitoringMutatingWebhookHandler.normalizeMonitoringResourceSpec(
				toAdmissionRequest(TestNamespaceName, spec),
				&dash0v1alpha1.Dash0OperatorConfigurationSpec{},
				&spec,
				logger,
			)

			Expect(errorResponse).To(BeNil())
			Expect(patchRequired).To(BeTrue())
			Expect(spec.NormalizedTransformSpec).To(BeNil())
		})

		DescribeTable("should handle export to exports migration",
			func(testConfig migrateExportToExportsTestConfig) {
				spec := testConfig.spec
				var req admission.Request
				if testConfig.operation != "" {
					req = toAdmissionRequestWithOldObject(
						TestNamespaceName,
						spec,
						testConfig.operation,
						testConfig.oldSpec,
					)
				} else {
					req = toAdmissionRequest(TestNamespaceName, spec)
				}
				_, errorResponse := monitoringMutatingWebhookHandler.normalizeMonitoringResourceSpec(
					req,
					&dash0v1alpha1.Dash0OperatorConfigurationSpec{},
					&spec,
					logger,
				)
				Expect(errorResponse).To(BeNil())
				// Only check export/exports fields; other defaults are tested elsewhere.
				Expect(spec.Export).To(Equal(testConfig.wanted.Export))
				Expect(spec.Exports).To(Equal(testConfig.wanted.Exports))
			},
			Entry("should migrate deprecated export to exports when only export is set",
				migrateExportToExportsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{
						Export: Dash0ExportWithEndpointAndToken(),
					},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						Export:  nil,
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					},
				}),
			Entry("should not modify exports when only exports is set",
				migrateExportToExportsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						Export:  nil,
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					},
				}),
			Entry("CREATE: should clear export and keep exports when both are set",
				migrateExportToExportsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{
						Export:  Dash0ExportWithEndpointAndToken(),
						Exports: []dash0common.Export{*GrpcExportTest()},
					},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						Export:  nil,
						Exports: []dash0common.Export{*GrpcExportTest()},
					},
				}),
			Entry("UPDATE: should use export when exports is unchanged from stored resource (three-way merge carry-over)",
				migrateExportToExportsTestConfig{
					operation: admissionv1.Update,
					oldSpec: &dash0v1beta1.Dash0MonitoringSpec{
						// This is what was stored after the previous webhook migration.
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					},
					spec: dash0v1beta1.Dash0MonitoringSpec{
						// export has the user's new intended value
						Export: GrpcExportTest(),
						// exports is the same as oldSpec.Exports — carried over by three-way merge
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						Export: nil,
						// The webhook should use the value from export, not the stale exports.
						Exports: []dash0common.Export{*GrpcExportTest()},
					},
				}),
			Entry("UPDATE: should keep exports when exports has been changed by the user",
				migrateExportToExportsTestConfig{
					operation: admissionv1.Update,
					oldSpec: &dash0v1beta1.Dash0MonitoringSpec{
						Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					},
					spec: dash0v1beta1.Dash0MonitoringSpec{
						Export: HttpExportTest(),
						// exports differs from oldSpec — user intentionally changed it
						Exports: []dash0common.Export{*GrpcExportTest()},
					},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						Export:  nil,
						Exports: []dash0common.Export{*GrpcExportTest()},
					},
				}),
			Entry("should not change anything when neither export nor exports is set",
				migrateExportToExportsTestConfig{
					spec: dash0v1beta1.Dash0MonitoringSpec{},
					wanted: dash0v1beta1.Dash0MonitoringSpec{
						Export:  nil,
						Exports: nil,
					},
				}),
		)
	})

	Describe("using the actual webhook", func() {
		AfterEach(func() {
			Expect(
				k8sClient.DeleteAllOf(ctx, &dash0v1beta1.Dash0Monitoring{}, client.InNamespace(TestNamespaceName)),
			).To(Succeed())
			Expect(k8sClient.DeleteAllOf(ctx, &dash0v1alpha1.Dash0OperatorConfiguration{})).To(Succeed())
		})

		DescribeTable("should set default values for telemetry related settings", func(testConfig monitoringResourceMutationTestConfig) {
			operatorConfigurationResource := CreateOperatorConfigurationResourceWithSpec(
				ctx,
				k8sClient,
				dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{*Dash0ExportWithEndpointAndToken()},
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(testConfig.telemetryCollectionEnabled),
					},
				},
			)
			operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
			Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())

			updatedResource, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec:       testConfig.spec,
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(updatedResource).ToNot(BeNil())
			Expect(updatedResource.Spec).To(Equal(testConfig.wanted))
		},
			Entry("enable all the things if telemetry collection is enabled", monitoringResourceMutationTestConfig{
				telemetryCollectionEnabled: true,
				spec:                       dash0v1beta1.Dash0MonitoringSpec{},
				wanted: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						LabelSelector: dash0common.DefaultAutoInstrumentationLabelSelector,
						Mode:          dash0common.InstrumentWorkloadsModeAll,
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
					SynchronizePersesDashboards: new(true),
					SynchronizePrometheusRules:  new(true),
				},
			}),
			Entry("disable all the things if telemetry collection is disabled", monitoringResourceMutationTestConfig{
				telemetryCollectionEnabled: false,
				spec:                       dash0v1beta1.Dash0MonitoringSpec{},
				wanted: dash0v1beta1.Dash0MonitoringSpec{
					InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
						LabelSelector: dash0common.DefaultAutoInstrumentationLabelSelector,
						Mode:          dash0common.InstrumentWorkloadsModeNone,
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
					SynchronizePersesDashboards: new(true),
					SynchronizePrometheusRules:  new(true),
				},
			}),
		)

		It("should normalize the transform spec", func() {
			_, err := CreateMonitoringResourceWithPotentialError(ctx, k8sClient, &dash0v1beta1.Dash0Monitoring{
				ObjectMeta: MonitoringResourceDefaultObjectMeta,
				Spec: dash0v1beta1.Dash0MonitoringSpec{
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
					Transform: &dash0common.Transform{
						Traces: []json.RawMessage{
							[]byte(`"truncate_all(span.attributes, 1024)"`),
						},
						Metrics: []json.RawMessage{
							[]byte(`{
                            "error_mode": "silent",
					        "conditions": [ "metric.type == METRIC_DATA_TYPE_SUM" ],
					        "statements": [ "truncate_all(datapoint.attributes, 1024)" ],
					        "context": "datapoint"
					    }`),
						},
						Logs: []json.RawMessage{
							[]byte(`"truncate_all(log.attributes, 1024)"`),
						},
					},
				},
			})
			Expect(err).ToNot(HaveOccurred())

			normalizedMonitoringResource := LoadMonitoringResourceOrFail(ctx, k8sClient, Default)
			normalizedTransformSpec := normalizedMonitoringResource.Spec.NormalizedTransformSpec
			Expect(normalizedTransformSpec).ToNot(BeNil())
			Expect(normalizedTransformSpec.Traces).To(HaveLen(1))
			t1 := normalizedTransformSpec.Traces[0]
			Expect(t1.Context).To(BeNil())
			Expect(t1.ErrorMode).To(BeNil())
			Expect(t1.Conditions).To(BeNil())
			Expect(t1.Statements).To(HaveLen(1))
			Expect(t1.Statements[0]).To(Equal("truncate_all(span.attributes, 1024)"))
			Expect(normalizedTransformSpec.Metrics).To(HaveLen(1))
			m1 := normalizedTransformSpec.Metrics[0]
			Expect(m1.Context).ToNot(BeNil())
			Expect(*m1.Context).To(Equal("datapoint"))
			Expect(m1.ErrorMode).ToNot(BeNil())
			Expect(string(*m1.ErrorMode)).To(Equal("silent"))
			Expect(m1.Conditions).To(HaveLen(1))
			Expect(m1.Conditions[0]).To(Equal("metric.type == METRIC_DATA_TYPE_SUM"))
			Expect(m1.Statements).To(HaveLen(1))
			Expect(m1.Statements[0]).To(Equal("truncate_all(datapoint.attributes, 1024)"))
			Expect(normalizedTransformSpec.Logs).To(HaveLen(1))
			l1 := normalizedTransformSpec.Logs[0]
			Expect(l1.Context).To(BeNil())
			Expect(l1.ErrorMode).To(BeNil())
			Expect(l1.Conditions).To(BeNil())
			Expect(l1.Statements).To(HaveLen(1))
			Expect(l1.Statements[0]).To(Equal("truncate_all(log.attributes, 1024)"))

		})
	})
})

func toAdmissionRequest(namespace string, spec dash0v1beta1.Dash0MonitoringSpec) admission.Request {
	rawJson, err := json.Marshal(dash0v1beta1.Dash0Monitoring{
		Spec: spec,
	})
	Expect(err).ToNot(HaveOccurred())
	return admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			Name:      MonitoringResourceName,
			Namespace: namespace,
			Object: runtime.RawExtension{
				Raw: rawJson,
			},
		},
	}
}

func toAdmissionRequestWithOldObject(
	namespace string,
	spec dash0v1beta1.Dash0MonitoringSpec,
	operation admissionv1.Operation,
	oldSpec *dash0v1beta1.Dash0MonitoringSpec,
) admission.Request {
	rawJson, err := json.Marshal(dash0v1beta1.Dash0Monitoring{
		Spec: spec,
	})
	Expect(err).ToNot(HaveOccurred())

	req := admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			Name:      MonitoringResourceName,
			Namespace: namespace,
			Operation: operation,
			Object: runtime.RawExtension{
				Raw: rawJson,
			},
		},
	}

	if oldSpec != nil {
		oldRawJson, err := json.Marshal(dash0v1beta1.Dash0Monitoring{
			Spec: *oldSpec,
		})
		Expect(err).ToNot(HaveOccurred())
		req.AdmissionRequest.OldObject = runtime.RawExtension{
			Raw: oldRawJson,
		}
	}

	return req
}

func verifyNormalizedTransformGroupsForOneSignal(
	expectedGroups []dash0common.NormalizedTransformGroup,
	patchAsMap map[string]any,
	fieldName string,
) {
	if expectedGroups == nil {
		Expect(patchAsMap[fieldName]).To(BeNil())
	} else {
		traceStatements, ok := patchAsMap[fieldName].([]any)
		Expect(ok).To(BeTrue())
		Expect(traceStatements).To(HaveLen(len(expectedGroups)))
		for i, expectedTransformGroup := range expectedGroups {
			actualTransformGroup := traceStatements[i].(map[string]any)
			verifyString(expectedTransformGroup.Context, actualTransformGroup, contextKey)
			verifyErrorMode(expectedTransformGroup.ErrorMode, actualTransformGroup)
			verifyListOfStrings(expectedTransformGroup.Statements, actualTransformGroup, statementsKey)
			verifyListOfStrings(expectedTransformGroup.Conditions, actualTransformGroup, conditionsKey)
		}
	}
}

func verifyString(expectedString *string, actualTransformGroup map[string]any, key string) {
	if expectedString == nil {
		Expect(actualTransformGroup[key]).To(BeNil())
	} else {
		actualValue := actualTransformGroup[key]
		Expect(actualValue).To(Equal(*expectedString))
	}
}

func verifyErrorMode(expectedErrorMode *dash0common.FilterTransformErrorMode, actualTransformGroup map[string]any) {
	if expectedErrorMode == nil {
		Expect(actualTransformGroup[errorModeKey]).To(BeNil())
	} else {
		actualValue := actualTransformGroup[errorModeKey]
		Expect(actualValue).To(Equal(string(*expectedErrorMode)))
	}
}

func verifyListOfStrings(expectedStrings []string, actualTransformGroup map[string]any, key string) {
	if expectedStrings == nil {
		Expect(actualTransformGroup[key]).To(BeNil())
	} else {
		actualValues := actualTransformGroup[key].([]any)
		Expect(actualValues).To(HaveLen(len(expectedStrings)))
		for j, expectedStatement := range expectedStrings {
			Expect(actualValues[j]).To(Equal(expectedStatement))
		}
	}
}
