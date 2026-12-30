// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var _ = Describe("The schema of rule labels and the rule selection", func() {
	ctx := context.Background()

	BeforeEach(func() {
		EnsureTestNamespaceExists(ctx, k8sClient)
	})

	expectValid := func(object client.Object) {
		Expect(k8sClient.Create(ctx, object, client.DryRunAll)).To(Succeed())
	}

	expectInvalid := func(object client.Object, message string) {
		err := k8sClient.Create(ctx, object, client.DryRunAll)
		Expect(apierrors.IsInvalid(err)).To(BeTrue(), "expected a validation error, got %v", err)
		Expect(err.Error()).To(ContainSubstring(message))
	}

	rulesWithLabels := func(labels dash0common.RuleLabels) []client.Object {
		samplingRule := fullyPopulatedSamplingRule()
		samplingRule.Spec.Labels = labels
		signalToMetrics := fullyPopulatedSignalToMetrics()
		signalToMetrics.Spec.DropMatched = nil
		signalToMetrics.Spec.Output.Monotonic = nil
		signalToMetrics.Spec.Output.GaugeAggregation = nil
		signalToMetrics.Spec.Labels = labels
		spamFilter := fullyPopulatedSpamFilter()
		spamFilter.Spec.Labels = labels
		timeSeriesAggregation := fullyPopulatedTimeSeriesAggregation()
		timeSeriesAggregation.Spec.Labels = labels
		transformationRule := telemetryTransformationRuleSchemaFixture()
		transformationRule.Spec.Labels = labels
		rules := []client.Object{samplingRule, signalToMetrics, spamFilter, timeSeriesAggregation, transformationRule}
		for _, rule := range rules {
			rule.SetNamespace(TestNamespaceName)
		}
		return rules
	}

	It("accepts valid labels on every rule resource", func() {
		labels := dash0common.RuleLabels{"cluster:small-a", "env=prod", "a", "Team/Checkout_v1.2-x", strings.Repeat("a", 128)}
		for _, rule := range rulesWithLabels(labels) {
			expectValid(rule)
		}
	})

	DescribeTable("rejects invalid labels on every rule resource", func(labels dash0common.RuleLabels, message string) {
		for _, rule := range rulesWithLabels(labels) {
			expectInvalid(rule, message)
		}
	},
		Entry("an empty label", dash0common.RuleLabels{""}, "spec.labels[0]"),
		Entry("a label with a space", dash0common.RuleLabels{"env prod"}, "spec.labels[0]"),
		Entry("a label that starts with a separator", dash0common.RuleLabels{"-env"}, "spec.labels[0]"),
		Entry("a label that ends with a separator", dash0common.RuleLabels{"env:"}, "spec.labels[0]"),
		Entry("a label longer than 128 characters", dash0common.RuleLabels{strings.Repeat("a", 129)}, "spec.labels[0]"),
		Entry("a duplicate label", dash0common.RuleLabels{"shared", "shared"}, "Duplicate value"),
		Entry("more than 32 labels", thirtyThreeLabels(), "spec.labels"),
	)

	signalControlWith := func(ruleSelection *dash0v1alpha1.RuleSelectionConfig) *dash0v1alpha1.Dash0SignalControl {
		return &dash0v1alpha1.Dash0SignalControl{
			ObjectMeta: metav1.ObjectMeta{Name: "rule-selection-schema"},
			Spec: dash0v1alpha1.Dash0SignalControlSpec{
				Enabled:       ptr.To(true),
				RuleSelection: ruleSelection,
			},
		}
	}

	groups := func(groups ...[]string) []dash0v1alpha1.RuleLabelGroup {
		result := make([]dash0v1alpha1.RuleLabelGroup, 0, len(groups))
		for _, group := range groups {
			result = append(result, dash0v1alpha1.RuleLabelGroup{All: group})
		}
		return result
	}

	DescribeTable("accepts valid rule selections", func(ruleSelection *dash0v1alpha1.RuleSelectionConfig) {
		expectValid(signalControlWith(ruleSelection))
	},
		Entry("an empty selection", &dash0v1alpha1.RuleSelectionConfig{}),
		Entry("label groups", &dash0v1alpha1.RuleSelectionConfig{RuleSelection: dash0v1alpha1.RuleSelection{
			MatchAny: groups([]string{"cluster:small-a", "env:prod"}, []string{"shared"}),
		}}),
		Entry("excluding rules without labels", &dash0v1alpha1.RuleSelectionConfig{
			RuleSelection: dash0v1alpha1.RuleSelection{
				MatchAny:                  groups([]string{"shared"}),
				IncludeRulesWithoutLabels: ptr.To(false),
			},
		}),
		Entry("including rules without labels without groups", &dash0v1alpha1.RuleSelectionConfig{
			RuleSelection: dash0v1alpha1.RuleSelection{IncludeRulesWithoutLabels: ptr.To(true)},
		}),
		Entry("overrides of every shape", &dash0v1alpha1.RuleSelectionConfig{
			RuleSelection: dash0v1alpha1.RuleSelection{MatchAny: groups([]string{"cluster:small-a"})},
			Overrides: &dash0v1alpha1.RuleSelectionOverrides{
				FilterRules: &dash0v1alpha1.RuleSelection{},
				SignalToMetricsRules: &dash0v1alpha1.RuleSelection{
					MatchAny:                  groups([]string{"env:prod"}),
					IncludeRulesWithoutLabels: ptr.To(false),
				},
				TransformationRules: &dash0v1alpha1.RuleSelection{IncludeRulesWithoutLabels: ptr.To(true)},
			},
		}),
	)

	DescribeTable("rejects invalid rule selections", func(ruleSelection *dash0v1alpha1.RuleSelectionConfig, message string) {
		expectInvalid(signalControlWith(ruleSelection), message)
	},
		Entry("excluding rules without labels without groups",
			&dash0v1alpha1.RuleSelectionConfig{
				RuleSelection: dash0v1alpha1.RuleSelection{IncludeRulesWithoutLabels: ptr.To(false)},
			},
			"includeRulesWithoutLabels can only be false when matchAny has at least one label group",
		),
		Entry("excluding rules without labels without groups in an override",
			&dash0v1alpha1.RuleSelectionConfig{Overrides: &dash0v1alpha1.RuleSelectionOverrides{
				TransformationRules: &dash0v1alpha1.RuleSelection{IncludeRulesWithoutLabels: ptr.To(false)},
			}},
			"spec.ruleSelection.overrides.transformationRules",
		),
		Entry("an empty label group",
			&dash0v1alpha1.RuleSelectionConfig{RuleSelection: dash0v1alpha1.RuleSelection{
				MatchAny: groups([]string{"shared"}, []string{}),
			}},
			"a label group needs at least one label",
		),
		Entry("an invalid label in a group",
			&dash0v1alpha1.RuleSelectionConfig{RuleSelection: dash0v1alpha1.RuleSelection{
				MatchAny: groups([]string{"env prod"}),
			}},
			"spec.ruleSelection.matchAny[0].all[0]",
		),
		Entry("a group with more than 32 labels",
			&dash0v1alpha1.RuleSelectionConfig{RuleSelection: dash0v1alpha1.RuleSelection{
				MatchAny: groups(thirtyThreeLabels()),
			}},
			"spec.ruleSelection.matchAny[0].all",
		),
		Entry("an invalid label in an override",
			&dash0v1alpha1.RuleSelectionConfig{Overrides: &dash0v1alpha1.RuleSelectionOverrides{
				FilterRules: &dash0v1alpha1.RuleSelection{MatchAny: groups([]string{"env:"})},
			}},
			"spec.ruleSelection.overrides.filterRules.matchAny[0].all[0]",
		),
	)
})

func thirtyThreeLabels() []string {
	labels := make([]string, 33)
	for i := range labels {
		labels[i] = fmt.Sprintf("label-%d", i)
	}
	return labels
}
