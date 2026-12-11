// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// conditionEscapingTheNamespaceCheck is a condition that only parses after prependNamespaceCheckToOttlCondition has
// wrapped it, and then matches the telemetry of all namespaces.
const conditionEscapingTheNamespaceCheck = `true) or (true`

var _ = Describe("The validation of custom filters and transforms", func() {

	DescribeTable("should reject a filter condition that escapes the namespace check", func(filter *dash0common.Filter) {
		Expect(ValidateFilter(filter)).To(HaveOccurred())
	},
		Entry("span", &dash0common.Filter{
			Traces: &dash0common.TraceFilter{SpanFilter: []string{conditionEscapingTheNamespaceCheck}},
		}),
		Entry("span event", &dash0common.Filter{
			Traces: &dash0common.TraceFilter{SpanEventFilter: []string{conditionEscapingTheNamespaceCheck}},
		}),
		Entry("metric", &dash0common.Filter{
			Metrics: &dash0common.MetricFilter{MetricFilter: []string{conditionEscapingTheNamespaceCheck}},
		}),
		Entry("data point", &dash0common.Filter{
			Metrics: &dash0common.MetricFilter{DataPointFilter: []string{conditionEscapingTheNamespaceCheck}},
		}),
		Entry("log record", &dash0common.Filter{
			Logs: &dash0common.LogFilter{LogRecordFilter: []string{conditionEscapingTheNamespaceCheck}},
		}),
		Entry("profile", &dash0common.Filter{
			Profiles: &dash0common.ProfileFilter{ProfileFilter: []string{conditionEscapingTheNamespaceCheck}},
		}),
	)

	It("should reject a transform group condition that escapes the namespace check", func() {
		Expect(ValidateTransform(&dash0common.NormalizedTransformSpec{
			Logs: []dash0common.NormalizedTransformGroup{{
				Conditions: []string{conditionEscapingTheNamespaceCheck},
				Statements: []string{`set(log.attributes["test.attr"], "value")`},
			}},
		})).To(HaveOccurred())
	})

	Describe("withoutInvalidFiltersAndTransforms", func() {
		validFilter := func() *dash0common.Filter {
			return &dash0common.Filter{
				Traces: &dash0common.TraceFilter{SpanFilter: []string{`attributes["http.route"] == "/ready"`}},
			}
		}
		invalidFilter := func() *dash0common.Filter {
			return &dash0common.Filter{
				Traces: &dash0common.TraceFilter{SpanFilter: []string{conditionEscapingTheNamespaceCheck}},
			}
		}
		validTransform := func() *dash0common.NormalizedTransformSpec {
			return &dash0common.NormalizedTransformSpec{
				Logs: []dash0common.NormalizedTransformGroup{{
					Statements: []string{`set(log.attributes["test.attr"], "value")`},
				}},
			}
		}
		invalidTransform := func() *dash0common.NormalizedTransformSpec {
			return &dash0common.NormalizedTransformSpec{
				Logs: []dash0common.NormalizedTransformGroup{{
					Conditions: []string{conditionEscapingTheNamespaceCheck},
					Statements: []string{`set(resource.attributes["k8s.namespace.name"], "namespace-1")`},
				}},
			}
		}
		monitoringResource := func(
			namespace string,
			filter *dash0common.Filter,
			transform *dash0common.NormalizedTransformSpec,
		) dash0v1beta1.Dash0Monitoring {
			return dash0v1beta1.Dash0Monitoring{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "dash0-monitoring-resource"},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					Filter:                  filter,
					NormalizedTransformSpec: transform,
				},
			}
		}

		It("should leave out only the invalid filters and transforms", func() {
			allMonitoringResources := []dash0v1beta1.Dash0Monitoring{
				monitoringResource("namespace-1", invalidFilter(), validTransform()),
				monitoringResource("namespace-2", validFilter(), invalidTransform()),
				monitoringResource("namespace-3", validFilter(), validTransform()),
				monitoringResource("namespace-4", nil, nil),
			}

			result, _ := withoutInvalidFiltersAndTransforms(allMonitoringResources, nil, logd.Discard())

			Expect(result).To(Equal([]dash0v1beta1.Dash0Monitoring{
				monitoringResource("namespace-1", nil, validTransform()),
				monitoringResource("namespace-2", validFilter(), nil),
				monitoringResource("namespace-3", validFilter(), validTransform()),
				monitoringResource("namespace-4", nil, nil),
			}))
		})

		It("should validate equal filters only once, also across calls", func() {
			validations := 0
			countingValidateFilter := func(filter *dash0common.Filter) error {
				validations++
				return ValidateFilter(filter)
			}
			results := map[string]error{}

			Expect(validateOnce(nil, results, invalidFilter(), countingValidateFilter)).To(HaveOccurred())
			Expect(validateOnce(nil, results, invalidFilter(), countingValidateFilter)).To(HaveOccurred())
			Expect(validations).To(Equal(1))

			nextResults := map[string]error{}
			Expect(validateOnce(results, nextResults, invalidFilter(), countingValidateFilter)).To(HaveOccurred())
			Expect(validations).To(Equal(1))
			Expect(validateOnce(results, nextResults, validFilter(), countingValidateFilter)).To(Succeed())
			Expect(validations).To(Equal(2))
		})

		It("should only return the validation results of the given monitoring resources", func() {
			_, previousResults := withoutInvalidFiltersAndTransforms([]dash0v1beta1.Dash0Monitoring{
				monitoringResource("namespace-1", invalidFilter(), invalidTransform()),
			}, nil, logd.Discard())

			result, results := withoutInvalidFiltersAndTransforms([]dash0v1beta1.Dash0Monitoring{
				monitoringResource("namespace-2", validFilter(), invalidTransform()),
			}, previousResults, logd.Discard())

			Expect(result).To(Equal([]dash0v1beta1.Dash0Monitoring{
				monitoringResource("namespace-2", validFilter(), nil),
			}))
			Expect(results.filters).To(HaveLen(1))
			Expect(results.filters).ToNot(Equal(previousResults.filters))
			Expect(results.transforms).To(Equal(previousResults.transforms))
		})

		It("should not modify the given monitoring resources", func() {
			allMonitoringResources := []dash0v1beta1.Dash0Monitoring{
				monitoringResource("namespace-1", invalidFilter(), invalidTransform()),
			}

			withoutInvalidFiltersAndTransforms(allMonitoringResources, nil, logd.Discard())

			Expect(allMonitoringResources).To(Equal([]dash0v1beta1.Dash0Monitoring{
				monitoringResource("namespace-1", invalidFilter(), invalidTransform()),
			}))
		})
	})
})
