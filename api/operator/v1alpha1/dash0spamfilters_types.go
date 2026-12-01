// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
)

// Dash0SpamFilter is the Schema for the Dash0SpamFilter API
//
// +kubebuilder:object:root=true
// +groupName=operator.dash0.com
// +kubebuilder:subresource:status
type Dash0SpamFilter struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   Dash0SpamFilterSpec   `json:"spec,omitempty"`
	Status Dash0SpamFilterStatus `json:"status,omitempty"`
}

// Dash0SpamFilterSpec defines the desired state of Dash0SpamFilter
type Dash0SpamFilterSpec struct {
	// MaxItems=1 matches the OpenAPI spec of the Dash0 API, the backend discards all contexts but the first.

	// The signal context this spam filter applies to. Exactly one context is supported.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=1
	// +kubebuilder:validation:items:Enum=datapoint;log;profile_sample;span;web_event
	Contexts []string `json:"contexts"`

	// The filter conditions that define which telemetry data to drop.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	Filter []Dash0SpamFilterCondition `json:"filter"`
}

// Dash0SpamFilterCondition defines a single filter condition for spam filtering,
// matching the Dash0 API's AttributeFilter schema.
type Dash0SpamFilterCondition struct {
	// The attribute key to match against.
	// +kubebuilder:validation:Required
	Key string `json:"key"`

	// The comparison operator (e.g., "is", "is_not", "contains", "starts_with").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=is;is_not;is_set;is_not_set;is_one_of;is_not_one_of;gt;lt;gte;lte;matches;does_not_match;contains;does_not_contain;starts_with;does_not_start_with;ends_with;does_not_end_with;is_any
	Operator string `json:"operator"`

	// The value to compare against. Optional for operators like "is_set" and "is_not_set".
	// +kubebuilder:validation:Optional
	Value *string `json:"value,omitempty"`

	// The list of values to compare against. Mandatory for the "is_one_of" and "is_not_one_of" operators.
	// +kubebuilder:validation:Optional
	Values []string `json:"values,omitempty"`
}

// Dash0SpamFilterStatus defines the observed state of Dash0SpamFilter
type Dash0SpamFilterStatus struct {
	SynchronizationStatus dash0common.Dash0ApiResourceSynchronizationStatus `json:"synchronizationStatus"`
	// SynchronizedAt is the time of the most recent synchronization of the resource with the Dash0 API. It is not
	// updated when the synchronization has been skipped (synchronizationStatus not-synchronized) or when the resource
	// is invalid. It is absent when the resource has never been synchronized.
	// +kubebuilder:validation:Optional
	SynchronizedAt         *metav1.Time                                                `json:"synchronizedAt,omitempty"`
	ValidationIssues       []string                                                    `json:"validationIssues,omitempty"`
	SynchronizationResults []Dash0SpamFilterSynchronizationResultPerEndpointAndDataset `json:"synchronizationResults"`
	// ObservedGeneration is the metadata.generation of the resource that the operator has processed most recently.
	// When it is equal to metadata.generation, the status reflects the current spec of the resource.
	// +kubebuilder:validation:Optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// SynchronizationSkippedReason explains why the resource has not been synchronized to the Dash0 API. It is only
	// set when synchronizationStatus is not-synchronized.
	// +kubebuilder:validation:Optional
	SynchronizationSkippedReason string `json:"synchronizationSkippedReason,omitempty"`
}

// Dash0SpamFilterSynchronizationResultPerEndpointAndDataset defines the synchronization result per endpoint and dataset
type Dash0SpamFilterSynchronizationResultPerEndpointAndDataset struct {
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

//+kubebuilder:object:root=true

// Dash0SpamFilterList contains a list of Dash0SpamFilter resources.
type Dash0SpamFilterList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Dash0SpamFilter `json:"items"`
}
