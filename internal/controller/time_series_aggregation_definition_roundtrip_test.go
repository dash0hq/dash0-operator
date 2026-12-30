// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
)

var _ = Describe("Converting a Dash0TimeSeriesAggregation to the API client's TimeSeriesAggregationDefinition", func() {
	It("loses no field of the time series aggregation spec", func() {
		roundTripped := roundTripTimeSeriesAggregation(fullyPopulatedTimeSeriesAggregation())

		Expect(roundTripped["kind"]).To(Equal("Dash0TimeSeriesAggregation"))
		Expect(roundTripped["spec"]).To(Equal(map[string]any{
			"labels":   []any{"cluster:small-a", "shared"},
			"enabled":  true,
			"priority": float64(5),
			"display": map[string]any{
				"name": "HTTP server duration",
			},
			"match": map[string]any{
				"metricNameMatcher": map[string]any{
					"operator": "is_one_of",
					"values":   []any{"http.server.duration", "http.server.request.duration"},
				},
				"otherFilters": []any{
					map[string]any{
						"key":      "k8s.namespace.name",
						"operator": "is",
						"value":    "kube-system",
					},
					map[string]any{
						"key":      "service.name",
						"operator": "is_one_of",
						"values":   []any{"frontend", "backend"},
					},
				},
			},
			"sample": map[string]any{
				"interval":   "60s",
				"delay":      "30s",
				"staleAfter": "5m",
			},
			"attributeModifications": []any{
				map[string]any{
					"kind": "drop_attributes",
					"spec": map[string]any{
						"context": "datapoint",
						"keyMatcher": map[string]any{
							"operator": "is",
							"value":    "http.route",
						},
					},
				},
				map[string]any{
					"kind": "keep_attributes",
					"spec": map[string]any{
						"context": "resource",
						"keyMatcher": map[string]any{
							"operator": "is_one_of",
							"values":   []any{"service.name", "k8s.namespace.name"},
						},
					},
				},
				map[string]any{
					"kind": "keep_entity",
					"spec": map[string]any{
						"entities": []any{"k8s.deployment", "k8s.namespace"},
					},
				},
				map[string]any{
					"kind": "drop_entity",
					"spec": map[string]any{
						"entities": []any{"k8s.pod"},
					},
				},
			},
			"gaugeAggregation": "avg",
		}))
		Expect(roundTripped["metadata"]).To(Equal(map[string]any{
			"name":        "full-time-series-aggregation",
			"annotations": map[string]any{},
			"labels":      map[string]any{},
		}))
		Expect(roundTripped).ToNot(HaveKey("status"))
	})

	It("does not add a gauge aggregation that is not set", func() {
		timeSeriesAggregation := fullyPopulatedTimeSeriesAggregation()
		timeSeriesAggregation.Spec.GaugeAggregation = nil
		Expect(roundTripTimeSeriesAggregation(timeSeriesAggregation)["spec"]).ToNot(HaveKey("gaugeAggregation"))
	})
})

func roundTripTimeSeriesAggregation(resource *dash0v1alpha1.Dash0TimeSeriesAggregation) map[string]any {
	unstructuredResource, err := structToMap(resource)
	Expect(err).ToNot(HaveOccurred())
	timeSeriesAggregationDefinition, err := mapToTimeSeriesAggregationDefinition(unstructuredResource.Object)
	Expect(err).ToNot(HaveOccurred())
	serialized, err := json.Marshal(timeSeriesAggregationDefinition)
	Expect(err).ToNot(HaveOccurred())
	roundTripped := map[string]any{}
	Expect(json.Unmarshal(serialized, &roundTripped)).To(Succeed())
	return roundTripped
}

func fullyPopulatedTimeSeriesAggregation() *dash0v1alpha1.Dash0TimeSeriesAggregation {
	return &dash0v1alpha1.Dash0TimeSeriesAggregation{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "operator.dash0.com/v1alpha1",
			Kind:       "Dash0TimeSeriesAggregation",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "full-time-series-aggregation",
			Namespace: "namespace",
			Labels: map[string]string{
				"app.kubernetes.io/name": "dropped",
			},
			Annotations: map[string]string{
				"example.com/not-part-of-the-api": "dropped",
			},
		},
		Spec: dash0v1alpha1.Dash0TimeSeriesAggregationSpec{
			Labels:   dash0common.RuleLabels{"cluster:small-a", "shared"},
			Enabled:  true,
			Priority: 5,
			Display: &dash0v1alpha1.Dash0TimeSeriesAggregationDisplay{
				Name: "HTTP server duration",
			},
			Match: dash0v1alpha1.Dash0TimeSeriesAggregationMatch{
				MetricNameMatcher: dash0v1alpha1.Dash0TimeSeriesAggregationMatcher{
					Operator: "is_one_of",
					Values:   []string{"http.server.duration", "http.server.request.duration"},
				},
				OtherFilters: []dash0v1alpha1.Dash0TimeSeriesAggregationAttributeFilter{
					{
						Key:      "k8s.namespace.name",
						Operator: "is",
						Value:    ptr.To("kube-system"),
					},
					{
						Key:      "service.name",
						Operator: "is_one_of",
						Values:   []string{"frontend", "backend"},
					},
				},
			},
			Sample: dash0v1alpha1.Dash0TimeSeriesAggregationSample{
				Interval:   "60s",
				Delay:      "30s",
				StaleAfter: "5m",
			},
			AttributeModifications: []dash0v1alpha1.Dash0TimeSeriesAggregationAttributeModification{
				{
					Kind: dash0v1alpha1.Dash0TimeSeriesAggregationDropAttributes,
					Spec: dash0v1alpha1.Dash0TimeSeriesAggregationAttributeModificationSpec{
						Context: "datapoint",
						KeyMatcher: &dash0v1alpha1.Dash0TimeSeriesAggregationMatcher{
							Operator: "is",
							Value:    ptr.To("http.route"),
						},
					},
				},
				{
					Kind: dash0v1alpha1.Dash0TimeSeriesAggregationKeepAttributes,
					Spec: dash0v1alpha1.Dash0TimeSeriesAggregationAttributeModificationSpec{
						Context: "resource",
						KeyMatcher: &dash0v1alpha1.Dash0TimeSeriesAggregationMatcher{
							Operator: "is_one_of",
							Values:   []string{"service.name", "k8s.namespace.name"},
						},
					},
				},
				{
					Kind: dash0v1alpha1.Dash0TimeSeriesAggregationKeepEntity,
					Spec: dash0v1alpha1.Dash0TimeSeriesAggregationAttributeModificationSpec{
						Entities: []string{"k8s.deployment", "k8s.namespace"},
					},
				},
				{
					Kind: dash0v1alpha1.Dash0TimeSeriesAggregationDropEntity,
					Spec: dash0v1alpha1.Dash0TimeSeriesAggregationAttributeModificationSpec{
						Entities: []string{"k8s.pod"},
					},
				},
			},
			GaugeAggregation: ptr.To(dash0v1alpha1.Dash0GaugeAggregationAvg),
		},
		Status: dash0v1alpha1.Dash0TimeSeriesAggregationStatus{
			SynchronizationStatus: "successful",
		},
	}
}
