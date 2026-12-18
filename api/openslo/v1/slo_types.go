// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
)

// SLO is the Schema for the SLOs API. The spec is the subset of OpenSLO v1 that the Dash0 API supports, and its JSON
// shape mirrors the API's SloSpec field-for-field, so the controller carries it across without converting fields.
//
// +kubebuilder:object:root=true
// +kubebuilder:resource:path=slos,scope=Namespaced
// +groupName=openslo.com
// +kubebuilder:subresource:status
// +kubebuilder:metadata:labels="dash0.com/managed-by-operator=true"
type SLO struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SLOSpec   `json:"spec,omitempty"`
	Status SLOStatus `json:"status,omitempty"`
}

// SLOSpec defines the desired state of an SLO. The JSON tags match the Dash0 API SloSpec exactly.
//
// +kubebuilder:validation:XValidation:rule="!has(self.indicator.spec.thresholdMetric) || self.objectives.all(o, has(o.op) && has(o.value))",message="the objective of a thresholdMetric SLO must set op and value"
// +kubebuilder:validation:XValidation:rule="!has(self.indicator.spec.ratioMetric) || self.objectives.all(o, !has(o.op) && !has(o.value))",message="op and value can only be set with a thresholdMetric indicator"
// +kubebuilder:validation:XValidation:rule="self.budgetingMethod == 'Timeslices' || self.objectives.all(o, !has(o.timeSliceWindow) && !has(o.timeSliceTarget))",message="timeSliceWindow and timeSliceTarget can only be set with budgetingMethod Timeslices"
// +kubebuilder:validation:XValidation:rule="self.budgetingMethod != 'Timeslices' || !has(self.indicator.spec.ratioMetric) || self.objectives.all(o, has(o.timeSliceTarget))",message="the objective of a ratioMetric SLO with budgetingMethod Timeslices must set timeSliceTarget"
// +kubebuilder:validation:XValidation:rule="!has(self.indicator.spec.thresholdMetric) || self.objectives.all(o, !has(o.timeSliceTarget) || o.timeSliceTarget == 1.0)",message="the timeSliceTarget of a thresholdMetric SLO must be 1"
type SLOSpec struct {
	// Description is an optional human-readable description of the SLO.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MaxLength=1050
	Description string `json:"description,omitempty"`

	// Service is the name of the service this SLO is associated with.
	// +kubebuilder:validation:Optional
	Service string `json:"service,omitempty"`

	// BudgetingMethod is the error-budget accounting method, Occurrences or Timeslices, and works with both kinds of
	// indicator. With a ratioMetric indicator, Occurrences counts good events against all events, and Timeslices counts
	// good 1m time slices against all time slices, where a time slice is good when its ratio reaches timeSliceTarget.
	// With a thresholdMetric indicator, both methods judge every 1m time slice by comparing the query result with op
	// and value of the objective.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=Occurrences;Timeslices
	BudgetingMethod string `json:"budgetingMethod"`

	// TimeWindow is the time window over which the SLO is evaluated. At most one item is supported, and it must be a
	// rolling 28d (4w) window; calendar-aligned windows and other durations are rejected by the Dash0 API. When
	// omitted, a rolling 28d window is used.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=1
	TimeWindow []SLOTimeWindow `json:"timeWindow,omitempty"`

	// Indicator is the inline service level indicator (SLI) for the SLO. Only an inline indicator is supported;
	// indicatorRef is not supported.
	// +kubebuilder:validation:Required
	Indicator SLOIndicator `json:"indicator"`

	// Objectives are the objective thresholds for the SLO. Dash0 supports exactly one objective.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=1
	Objectives []SLOObjective `json:"objectives"`
}

// SLOTimeWindow is a rolling time window over which the SLO is evaluated.
type SLOTimeWindow struct {
	// Duration is the length of the rolling window as an OpenSLO duration string. Dash0 evaluates SLOs over a fixed
	// 28-day window, so only "28d" and its equivalent "4w" are accepted.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum="28d";"4w"
	Duration string `json:"duration"`

	// IsRolling indicates whether this is a rolling time window. Dash0 only supports rolling windows, so this must
	// be set to true.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=true
	IsRolling bool `json:"isRolling"`
}

// SLOIndicator is an inline service level indicator (SLI).
type SLOIndicator struct {
	// Metadata holds optional metadata for the inline SLI.
	// +kubebuilder:validation:Optional
	Metadata *SLOIndicatorMetadata `json:"metadata,omitempty"`

	// Spec is the SLI specification.
	// +kubebuilder:validation:Required
	Spec SLOIndicatorSpec `json:"spec"`
}

// SLOIndicatorMetadata holds metadata for an inline SLI.
type SLOIndicatorMetadata struct {
	// Name is the name of the SLI.
	// +kubebuilder:validation:Optional
	Name string `json:"name,omitempty"`

	// DisplayName is a human-readable display name for the SLI.
	// +kubebuilder:validation:Optional
	DisplayName string `json:"displayName,omitempty"`
}

// SLOIndicatorSpec is the specification of an inline SLI. Exactly one of ratioMetric or thresholdMetric has to be set.
//
// +kubebuilder:validation:XValidation:rule="has(self.ratioMetric) != has(self.thresholdMetric)",message="exactly one of ratioMetric or thresholdMetric must be set"
type SLOIndicatorSpec struct {
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MaxLength=1050
	Description string `json:"description,omitempty"`

	// RatioMetric is a ratio-based SLI metric, for budgetingMethod Occurrences or Timeslices. With Timeslices, Dash0
	// computes the ratio once per 1m time slice and compares it with timeSliceTarget of the objective.
	// +kubebuilder:validation:Optional
	RatioMetric *SLORatioMetric `json:"ratioMetric,omitempty"`

	// ThresholdMetric is a threshold-based SLI metric, for budgetingMethod Timeslices or Occurrences. With both, Dash0
	// evaluates its query once per 1m time slice and compares the result with op and value of the objective.
	// +kubebuilder:validation:Optional
	ThresholdMetric *SLOThresholdMetric `json:"thresholdMetric,omitempty"`
}

// SLORatioMetric is a ratio-based SLI metric.
//
// +kubebuilder:validation:XValidation:rule="has(self.raw) ? !has(self.good) && !has(self.bad) && !has(self.total) : has(self.total) && has(self.good) != has(self.bad)",message="exactly one of good and total, bad and total, or raw must be set, without any other metric source"
// +kubebuilder:validation:XValidation:rule="!has(self.rawType) || has(self.raw)",message="rawType can only be set together with raw"
// +kubebuilder:validation:XValidation:rule="!has(self.raw) || has(self.rawType)",message="rawType is required when raw is set"
type SLORatioMetric struct {
	// Counter indicates whether the underlying metric is a monotonically increasing counter (true) or a gauge-like
	// value (false).
	// +kubebuilder:validation:Optional
	Counter *bool `json:"counter,omitempty"`

	// Good is the metric source counting good (successful) events.
	// +kubebuilder:validation:Optional
	Good *SLOMetricSourceWrapper `json:"good,omitempty"`

	// +kubebuilder:validation:Optional
	Bad *SLOMetricSourceWrapper `json:"bad,omitempty"`

	// Total is the metric source counting all events.
	// +kubebuilder:validation:Optional
	Total *SLOMetricSourceWrapper `json:"total,omitempty"`

	// +kubebuilder:validation:Optional
	Raw *SLOMetricSourceWrapper `json:"raw,omitempty"`

	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Enum=success;failure
	RawType string `json:"rawType,omitempty"`
}

// SLOThresholdMetric is a threshold-based SLI metric.
type SLOThresholdMetric struct {
	// MetricSource is the metric source whose query returns the value of a time slice.
	// +kubebuilder:validation:Required
	MetricSource SLOMetricSource `json:"metricSource"`
}

// SLOMetricSourceWrapper wraps a metric source for use as the numerator or denominator of a ratio metric.
type SLOMetricSourceWrapper struct {
	// MetricSource is the underlying metric source.
	// +kubebuilder:validation:Required
	MetricSource SLOMetricSource `json:"metricSource"`
}

// SLOMetricSource is the connection and query details for a metric data source. Only the Prometheus type is
// supported.
type SLOMetricSource struct {
	// Type is the metric source type. Only "Prometheus" is supported.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=Prometheus
	Type string `json:"type"`

	// Spec holds the data-source-specific query parameters (for Prometheus, a PromQL query).
	// +kubebuilder:validation:Required
	Spec SLOMetricSourceSpec `json:"spec"`
}

// SLOMetricSourceSpec holds the query for a Prometheus metric source.
type SLOMetricSourceSpec struct {
	// Query is the PromQL query used to compute the metric.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Query string `json:"query"`
}

// SLOObjective is an objective threshold for the SLO. Exactly one of target or targetPercent has to be set; they are
// two spellings of the same budget target.
//
// +kubebuilder:validation:XValidation:rule="has(self.target) != has(self.targetPercent)",message="exactly one of target or targetPercent must be set"
// +kubebuilder:validation:XValidation:rule="!has(self.value) || (self.value >= -3.4028234663852886e+38 && self.value <= 3.4028234663852886e+38)",message="value must fit in a 32-bit float"
type SLOObjective struct {
	// DisplayName is a human-readable name for this objective.
	// +kubebuilder:validation:Optional
	DisplayName string `json:"displayName,omitempty"`

	// Target is the budget target for this objective as a fraction in the range [0.0, 1.0) (for example, 0.99 for a
	// 99 percent target). Mutually exclusive with targetPercent.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1
	// +kubebuilder:validation:ExclusiveMaximum=true
	Target *float32 `json:"target,omitempty"`

	// TargetPercent is the budget target for this objective as a percentage in the range [0.0, 100.0) (for example,
	// 99 for a 99 percent target). Mutually exclusive with target.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	// +kubebuilder:validation:ExclusiveMaximum=true
	TargetPercent *float32 `json:"targetPercent,omitempty"`

	// Op is the comparison operator that the value of a time slice must satisfy against value for the slice to be
	// good. Required with a thresholdMetric indicator, not allowed with a ratioMetric indicator.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Enum=lt;lte;gt;gte
	Op string `json:"op,omitempty"`

	// Value is the threshold that the value of a time slice is compared against, in the unit of the query result. It
	// has to fit in a 32-bit float. Required with a thresholdMetric indicator, not allowed with a ratioMetric
	// indicator.
	// +kubebuilder:validation:Optional
	Value *float32 `json:"value,omitempty"`

	// TimeSliceWindow is the size of a time slice. Optional with budgetingMethod Timeslices, where 1m, the default, is
	// the only supported size. Not allowed with Occurrences.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Enum="1m"
	TimeSliceWindow string `json:"timeSliceWindow,omitempty"`

	// TimeSliceTarget is the fraction of a time slice that must be good for the slice to count as good, in the range
	// (0.0, 1.0]. With budgetingMethod Timeslices, it is required for a ratioMetric indicator, where a time slice is
	// good when its ratio is at least timeSliceTarget, and optional for a thresholdMetric indicator, where 1, the
	// default, is the only supported value. Not allowed with Occurrences.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:ExclusiveMinimum=true
	// +kubebuilder:validation:Maximum=1
	TimeSliceTarget *float32 `json:"timeSliceTarget,omitempty"`
}

// SLOStatus defines the observed state of an SLO, in the same shape as Dash0SyntheticCheckStatus.
type SLOStatus struct {
	SynchronizationStatus dash0common.Dash0ApiResourceSynchronizationStatus `json:"synchronizationStatus"`
	// SynchronizedAt is the time of the most recent synchronization of the resource with the Dash0 API. It is not
	// updated when the synchronization has been skipped (synchronizationStatus not-synchronized) or when the resource
	// is invalid. It is absent when the resource has never been synchronized.
	// +kubebuilder:validation:Optional
	SynchronizedAt         *metav1.Time                                    `json:"synchronizedAt,omitempty"`
	ValidationIssues       []string                                        `json:"validationIssues,omitempty"`
	SynchronizationResults []SLOSynchronizationResultPerEndpointAndDataset `json:"synchronizationResults"`
	// ObservedGeneration is the metadata.generation of the resource that the operator has processed most recently.
	// When it is equal to metadata.generation, the status reflects the current spec of the resource.
	// +kubebuilder:validation:Optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// SynchronizationSkippedReason explains why the resource has not been synchronized to the Dash0 API. It is only
	// set when synchronizationStatus is not-synchronized.
	// +kubebuilder:validation:Optional
	SynchronizationSkippedReason string `json:"synchronizationSkippedReason,omitempty"`
}

// SLOSynchronizationResultPerEndpointAndDataset defines the synchronization result per endpoint and dataset.
type SLOSynchronizationResultPerEndpointAndDataset struct {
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

// SLOList contains a list of SLO.
//
// +kubebuilder:object:root=true
type SLOList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SLO `json:"items"`
}
