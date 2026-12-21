// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
)

// Dash0SignalToMetrics is the Schema for the dash0signaltometrics API.
// It defines a single rule that derives a custom metric from spans or log records.
//
// +kubebuilder:object:root=true
// +groupName=operator.dash0.com
// +kubebuilder:subresource:status
type Dash0SignalToMetrics struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   Dash0SignalToMetricsSpec   `json:"spec,omitempty"`
	Status Dash0SignalToMetricsStatus `json:"status,omitempty"`
}

// Dash0SignalToMetricsSpec defines the desired state of a SignalToMetrics rule.
//
// +kubebuilder:validation:XValidation:rule="!has(self.dropMatched) || !self.dropMatched || self.match.signal == 'logs'",message="dropMatched is only allowed when match.signal is 'logs'"
// +kubebuilder:validation:XValidation:rule="!has(self.dropMatched) || !self.dropMatched || self.match.filters.exists(f, f.operator != 'is_any')",message="dropMatched requires at least one filter with an operator other than 'is_any'"
type Dash0SignalToMetricsSpec struct {
	// Whether this rule is active.
	// +kubebuilder:validation:Required
	Enabled bool `json:"enabled"`

	// Display configuration for the rule (e.g. the human-readable name shown in the Dash0 UI).
	// +kubebuilder:validation:Required
	Display Dash0SignalToMetricsDisplay `json:"display"`

	// Match selects which signals this rule applies to.
	// +kubebuilder:validation:Required
	Match Dash0SignalToMetricsMatch `json:"match"`

	// Output controls the metric that is produced for matching signals.
	// +kubebuilder:validation:Required
	Output Dash0SignalToMetricsOutput `json:"output"`

	// When true, the log records this rule matches are dropped once the metric is derived from them. The drop runs
	// after signal-to-metrics conversion, so the dropped log records still count toward the metrics of every rule that
	// matches them. Only allowed for logs rules with at least one filter other than is_any. Defaults to false.
	// +kubebuilder:validation:Optional
	DropMatched *bool `json:"dropMatched,omitempty"`
}

// Dash0SignalToMetricsDisplay defines display configuration.
type Dash0SignalToMetricsDisplay struct {
	// Human-readable name for this rule.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// Dash0SignalToMetricsMatch selects which signals are converted to metrics.
type Dash0SignalToMetricsMatch struct {
	// The signal type this rule applies to. Without output.type, spans produce exponential histograms; log records
	// produce count metrics.
	// +kubebuilder:validation:Required
	Signal Dash0SignalToMetricsSignalType `json:"signal"`

	// Filters that determine which spans / log records contribute to the output metric.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	Filters []Dash0SignalToMetricsAttributeFilter `json:"filters"`
}

// Dash0SignalToMetricsSignalType is the signal type a rule applies to.
// +kubebuilder:validation:Enum=spans;logs
type Dash0SignalToMetricsSignalType string

const (
	Dash0SignalToMetricsSignalTypeSpans Dash0SignalToMetricsSignalType = "spans"
	Dash0SignalToMetricsSignalTypeLogs  Dash0SignalToMetricsSignalType = "logs"
)

// Dash0SignalToMetricsAttributeFilter is a single filter against an attribute key.
type Dash0SignalToMetricsAttributeFilter struct {
	// The attribute key to match against.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Key string `json:"key"`

	// The match operator.
	// +kubebuilder:validation:Required
	Operator Dash0SignalToMetricsFilterOperator `json:"operator"`

	// Single value for operators that accept one value (is, is_not, contains, matches, ...).
	// +kubebuilder:validation:Optional
	Value *string `json:"value,omitempty"`

	// List of values for the is_one_of / is_not_one_of operators.
	// +kubebuilder:validation:Optional
	Values []string `json:"values,omitempty"`
}

// Dash0SignalToMetricsMatcher is a key-less variant of an attribute filter used for keepResourceAttributes /
// keepSignalAttributes selection: it matches against attribute keys.
type Dash0SignalToMetricsMatcher struct {
	// The match operator.
	// +kubebuilder:validation:Required
	Operator Dash0SignalToMetricsFilterOperator `json:"operator"`

	// Single value for operators that accept one value.
	// +kubebuilder:validation:Optional
	Value *string `json:"value,omitempty"`

	// List of values for the is_one_of / is_not_one_of operators.
	// +kubebuilder:validation:Optional
	Values []string `json:"values,omitempty"`
}

// Dash0SignalToMetricsFilterOperator enumerates the supported filter / matcher operators.
// The set mirrors the AttributeFilterOperator enum in the dash0 backend's openapi-types/filtering.yml.
// +kubebuilder:validation:Enum=is;is_not;is_set;is_not_set;is_one_of;is_not_one_of;gt;lt;gte;lte;matches;does_not_match;contains;does_not_contain;starts_with;does_not_start_with;ends_with;does_not_end_with;is_any
type Dash0SignalToMetricsFilterOperator string

// Dash0SignalToMetricsOutput controls the resulting metric.
//
// +kubebuilder:validation:XValidation:rule="has(self.type) == has(self.value)",message="value must be set when type is set, and must not be set otherwise"
// +kubebuilder:validation:XValidation:rule="!has(self.monotonic) || (has(self.type) && self.type == 'sum')",message="monotonic is only allowed when type is 'sum'"
// +kubebuilder:validation:XValidation:rule="!has(self.maxSize) || (has(self.type) && self.type == 'exponential-histogram')",message="maxSize is only allowed when type is 'exponential-histogram'"
// +kubebuilder:validation:XValidation:rule="!has(self.count) || (has(self.type) && self.type == 'exponential-histogram')",message="count is only allowed when type is 'exponential-histogram'"
// +kubebuilder:validation:XValidation:rule="!has(self.gaugeAggregation) || (has(self.type) && self.type == 'gauge')",message="gaugeAggregation is only allowed when type is 'gauge'"
type Dash0SignalToMetricsOutput struct {
	// The name of the resulting metric.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Optional description used as metadata on the generated metric.
	// +kubebuilder:validation:Optional
	Description *string `json:"description,omitempty"`

	// Interval at which a data point is emitted for matched signals. Backend bounds: 5s..10m.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^(\d+(ms|s|m|h|d|w|M|Q|y))+$`
	Interval string `json:"interval"`

	// Key matchers that select resource attributes to carry over to the output metric.
	// +kubebuilder:validation:Optional
	KeepResourceAttributes []Dash0SignalToMetricsMatcher `json:"keepResourceAttributes,omitempty"`

	// Key matchers that select span/log record attributes to carry over as metric dimensions.
	// +kubebuilder:validation:Optional
	KeepSignalAttributes []Dash0SignalToMetricsMatcher `json:"keepSignalAttributes,omitempty"`

	// The kind of metric computed from value (sum, gauge or exponential-histogram). The fields value, monotonic,
	// maxSize, count and gaugeAggregation are only allowed when type is set.
	// +kubebuilder:validation:Optional
	Type *Dash0SignalToMetricsOutputType `json:"type,omitempty"`

	// OTTL expression producing the number to record. Required when type is set.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Pattern=`\S`
	Value *string `json:"value,omitempty"`

	// Whether the sum only increases. Only for type sum. Defaults to false.
	// +kubebuilder:validation:Optional
	Monotonic *bool `json:"monotonic,omitempty"`

	// Maximum number of buckets per positive and negative range. Only for type exponential-histogram. Defaults to 160.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=160
	MaxSize *int32 `json:"maxSize,omitempty"`

	// OTTL expression for how often value is recorded. Only for type exponential-histogram. Defaults to "1".
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Pattern=`\S`
	Count *string `json:"count,omitempty"`

	// How the copies of a gauge reported by several collectors are merged into one time series. Only for type gauge.
	// Defaults to last. With sum, avg, min or max, a collector that stops reporting (for example after a restart) keeps
	// contributing its latest value for up to 10 minutes.
	// +kubebuilder:validation:Optional
	GaugeAggregation *Dash0GaugeAggregation `json:"gaugeAggregation,omitempty"`
}

// Dash0SignalToMetricsOutputType is the kind of metric a rule computes from its value expression.
// +kubebuilder:validation:Enum=sum;gauge;exponential-histogram
type Dash0SignalToMetricsOutputType string

const (
	Dash0SignalToMetricsOutputTypeSum                  Dash0SignalToMetricsOutputType = "sum"
	Dash0SignalToMetricsOutputTypeGauge                Dash0SignalToMetricsOutputType = "gauge"
	Dash0SignalToMetricsOutputTypeExponentialHistogram Dash0SignalToMetricsOutputType = "exponential-histogram"
)

// Dash0SignalToMetricsStatus defines the observed state of a Dash0SignalToMetrics resource.
type Dash0SignalToMetricsStatus struct {
	SynchronizationStatus dash0common.Dash0ApiResourceSynchronizationStatus `json:"synchronizationStatus"`
	// SynchronizedAt is the time of the most recent synchronization of the resource with the Dash0 API. It is not
	// updated when the synchronization has been skipped (synchronizationStatus not-synchronized) or when the resource
	// is invalid. It is absent when the resource has never been synchronized.
	// +kubebuilder:validation:Optional
	SynchronizedAt         *metav1.Time                                                     `json:"synchronizedAt,omitempty"`
	ValidationIssues       []string                                                         `json:"validationIssues,omitempty"`
	SynchronizationResults []Dash0SignalToMetricsSynchronizationResultPerEndpointAndDataset `json:"synchronizationResults"`
	// ObservedGeneration is the metadata.generation of the resource that the operator has processed most recently.
	// When it is equal to metadata.generation, the status reflects the current spec of the resource.
	// +kubebuilder:validation:Optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// SynchronizationSkippedReason explains why the resource has not been synchronized to the Dash0 API. It is only
	// set when synchronizationStatus is not-synchronized.
	// +kubebuilder:validation:Optional
	SynchronizationSkippedReason string `json:"synchronizationSkippedReason,omitempty"`
}

// Dash0SignalToMetricsSynchronizationResultPerEndpointAndDataset captures the result of a single sync attempt.
type Dash0SignalToMetricsSynchronizationResultPerEndpointAndDataset struct {
	SynchronizationStatus dash0common.Dash0ApiResourceSynchronizationStatus `json:"synchronizationStatus"`
	Dash0ApiEndpoint      string                                            `json:"dash0ApiEndpoint,omitempty"`
	Dash0Dataset          string                                            `json:"dash0Dataset,omitempty"`
	// +kubebuilder:validation:Optional
	Dash0Id string `json:"dash0Id,omitempty"`
	// +kubebuilder:validation:Optional
	Dash0Origin          string `json:"dash0Origin,omitempty"`
	SynchronizationError string `json:"synchronizationError,omitempty"`
	// HttpStatusCode is the HTTP status code that the Dash0 API returned for the failed synchronization attempt, if the
	// failure was caused by an unexpected HTTP response. It is 0 (absent) for successful synchronizations and for
	// transport-level errors (network errors, timeouts) where no HTTP response was received. It is used to decide
	// whether a failed synchronization should be retried.
	// +kubebuilder:validation:Optional
	HttpStatusCode int `json:"httpStatusCode,omitempty"`
}

// Dash0SignalToMetricsList contains a list of Dash0SignalToMetrics resources.
//
// +kubebuilder:object:root=true
type Dash0SignalToMetricsList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Dash0SignalToMetrics `json:"items"`
}
