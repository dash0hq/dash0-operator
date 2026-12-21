// SPDX-FileCopyrightText: Copyright 2025 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
)

// Dash0View is the Schema for the Dash0View API
//
// +kubebuilder:object:root=true
// +groupName=operator.dash0.com
// +kubebuilder:subresource:status
type Dash0View struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   Dash0ViewSpec   `json:"spec,omitempty"`
	Status Dash0ViewStatus `json:"status,omitempty"`
}

// Dash0ViewSpec defines the desired state of Dash0View
type Dash0ViewSpec struct {
	// The view type describes where this view configuration is intended to be applied in the UI.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=resources;spans;logs;metrics;failed_checks;web_events;services;slos;sql;profiles;kubernetes_pods;aws_lambda;gcp_cloud_run_jobs;gcp_cloud_run_services;gcp_cloud_sql_instances;gcp_cloud_storage;gcp_pubsub
	Type string `json:"type"`

	// +kubebuilder:validation:Required
	Display Dash0ViewDisplay `json:"display"`

	// +kubebuilder:validation:Optional
	Permissions []Dash0ViewPermission `json:"permissions,omitempty"`

	// A set of attribute keys to group the view by. This property may be missing to indicate that
	// no configuration was historically made for this view, i.e., the view was saved before the
	// grouping capability was added. In that case, you can assume a default grouping should be used.
	// +kubebuilder:validation:Optional
	GroupBy []string `json:"groupBy,omitempty"`

	// The filter for the whole view.
	// +kubebuilder:validation:Optional
	Filter []Dash0ViewFilter `json:"filter,omitempty"`

	// An implicit filter the user cannot change that will always be applied to the view. It will not
	// be shown in the UI.
	// +kubebuilder:validation:Optional
	ImplicitFilter []Dash0ViewFilter `json:"implicitFilter,omitempty"`

	// A filter the UI applies to the rows it has loaded, for attributes the query cannot filter on, such as a
	// Kubernetes pod's phase. Only applicable when type is "kubernetes_pods", where only `is` and `is_one_of`
	// criteria on `k8s.pod.phase` apply.
	// +kubebuilder:validation:Optional
	ClientFilter []Dash0ViewFilter `json:"clientFilter,omitempty"`

	// The SQL query associated with this view. Only applicable when type is "sql". When the view is loaded, this
	// query is used to populate the editor and is executed automatically.
	// +kubebuilder:validation:Optional
	Query string `json:"query,omitempty"`

	// The profile type selected in the view. Only applicable when type is "profiles".
	// +kubebuilder:validation:Optional
	ProfileType *Dash0ViewProfileType `json:"profileType,omitempty"`

	// Filters that prune the frames within each kept stack. Only applicable when type is "profiles".
	// +kubebuilder:validation:Optional
	FrameFilters []Dash0ViewProfileFrameFilter `json:"frameFilters,omitempty"`

	// Filters that drop whole samples whose stack does not match. Only applicable when type is "profiles".
	// +kubebuilder:validation:Optional
	StackFilters []Dash0ViewProfileStackFilter `json:"stackFilters,omitempty"`

	// Attribute keys used to aggregate the time series. Only applicable when type is "profiles".
	// +kubebuilder:validation:Optional
	SumBy []string `json:"sumBy,omitempty"`

	// Whether to invert the call stack. Only applicable when type is "profiles". Defaults to false when omitted.
	// +kubebuilder:validation:Optional
	InvertCallStack *bool `json:"invertCallStack,omitempty"`

	// The settings of the service map. Only applicable when type is "services".
	// +kubebuilder:validation:Optional
	ServiceMapProperties *Dash0ViewServiceMapProperties `json:"serviceMapProperties,omitempty"`

	// +kubebuilder:validation:Optional
	Table *Dash0ViewTable `json:"table,omitempty"`

	// A visualization configuration for the view. We only support a single visualization for now per view.
	// +kubebuilder:validation:Optional
	Visualizations []Dash0ViewVisualization `json:"visualizations,omitempty"`
}

// Dash0ViewDisplay defines the display configuration
type Dash0ViewDisplay struct {
	// Short-form name for the view to be shown prominently within the view list and atop
	// the screen when the view is selected.
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Long-form explanation what the view is doing. Shown within the list of views to help
	// team members understand the purpose of the view.
	// +kubebuilder:validation:Optional
	Description string `json:"description,omitempty"`

	// Deprecated: Dash0 ignores this field. Use the annotation dash0.com/folder-path instead, for example
	// `dash0.com/folder-path: "/Shop/Checkout"` places the view in the folder `Checkout`, which is within the folder
	// `Shop`.
	// +kubebuilder:validation:Optional
	Folder []string `json:"folder,omitempty"`
}

// Dash0ViewPermission defines permission settings for a view
type Dash0ViewPermission struct {
	// +kubebuilder:validation:Optional
	TeamId string `json:"teamId,omitempty"`

	// +kubebuilder:validation:Optional
	UserId string `json:"userId,omitempty"`

	// Use role identifiers such as `admin` and `basic_member` to reference user groups.
	// +kubebuilder:validation:Optional
	Role string `json:"role,omitempty"`

	// Outlines possible actions that matching users can take with this view.
	// +kubebuilder:validation:Required
	Actions []Dash0ViewAction `json:"actions"`
}

// Dash0ViewFilter defines a filter condition
type Dash0ViewFilter struct {
	// The attribute key to be filtered.
	// +kubebuilder:validation:Required
	Key string `json:"key"`

	// The match operation for filtering attributes.
	// +kubebuilder:validation:Required
	Operator Dash0ViewFilterOperator `json:"operator"`

	// +kubebuilder:validation:Optional
	Value string `json:"value,omitempty"`

	// List of values to match against. This parameter is mandatory for the is_one_of and is_not_one_of operators.
	// +kubebuilder:validation:Optional
	Values []string `json:"values,omitempty"`
}

// Dash0ViewFilterOperator defines the operator for a filter in a view.
// +kubebuilder:validation:Enum=is;is_not;is_set;is_not_set;is_one_of;is_not_one_of;gt;lt;gte;lte;matches;does_not_match;contains;does_not_contain;starts_with;does_not_start_with;ends_with;does_not_end_with;is_any
type Dash0ViewFilterOperator string

// Dash0ViewAction defines the possible actions that matching users can take with this view.
// +kubebuilder:validation:Enum="views:read";"views:write";"views:delete"
type Dash0ViewAction string

// Dash0ViewProfileType identifies one profile type. Every field is required, since an omitted field would widen the
// view to profile types that were not asked for.
type Dash0ViewProfileType struct {
	// +kubebuilder:validation:Required
	SampleType string `json:"sampleType"`

	// +kubebuilder:validation:Required
	SampleUnit string `json:"sampleUnit"`

	// +kubebuilder:validation:Required
	PeriodType string `json:"periodType"`

	// +kubebuilder:validation:Required
	PeriodUnit string `json:"periodUnit"`

	// Whether the samples are deltas over the profile's duration rather than cumulative totals.
	// +kubebuilder:validation:Required
	Delta bool `json:"delta"`
}

// Dash0ViewProfileFrameFilter prunes the frames within each kept stack of a profiles view. A stack with no surviving
// frame contributes nothing, but the sample itself is not dropped the way a stack filter drops it. Negative operators
// apply to the frame: does_not_contain means that this frame does not contain the value.
// +kubebuilder:validation:XValidation:rule="!(self.operator in ['gt', 'gte', 'lt', 'lte']) || self.field in ['lineNumber', 'columnNumber']",message="the operators gt, gte, lt and lte only apply to the fields lineNumber and columnNumber"
// +kubebuilder:validation:XValidation:rule="!(self.operator in ['contains', 'does_not_contain', 'starts_with', 'does_not_start_with']) || !(self.field in ['lineNumber', 'columnNumber', 'address'])",message="the operators contains, does_not_contain, starts_with and does_not_start_with do not apply to the fields lineNumber, columnNumber and address"
type Dash0ViewProfileFrameFilter struct {
	// The frame property to compare.
	// +kubebuilder:validation:Required
	Field Dash0ViewProfileStacktraceField `json:"field"`

	// +kubebuilder:validation:Required
	Operator Dash0ViewProfileStacktraceOperator `json:"operator"`

	// The value to compare against, always a string: for lineNumber and columnNumber a non-negative integer, for address
	// 0x followed by hexadecimal digits, and for frameType with the operators is and is_not one of the frame types.
	// +kubebuilder:validation:Required
	Value string `json:"value"`
}

// Dash0ViewProfileStackFilter drops the samples of a profiles view whose stack does not match. The kind selects the
// form of the filter:
//   - field: one frame property is compared against one value, and the stack matches when any frame in it matches. Set
//     field, operator and value. Negative operators apply to the whole stack: does_not_contain means that no frame in
//     the stack contains the value.
//   - prefix: a run of frames at the top of the stack is matched position by position, which is how the UI zooms into
//     a subtree. Set prefix.
//
// +kubebuilder:validation:XValidation:rule="self.kind != 'field' || (has(self.field) && has(self.operator) && has(self.value) && !has(self.prefix))",message="stack filters of kind field require field, operator and value, and do not support prefix"
// +kubebuilder:validation:XValidation:rule="self.kind != 'prefix' || (has(self.prefix) && !has(self.field) && !has(self.value))",message="stack filters of kind prefix require prefix, and do not support field and value"
// +kubebuilder:validation:XValidation:rule="self.kind != 'prefix' || !has(self.operator) || self.operator in ['is', 'is_not']",message="stack filters of kind prefix only support the operators is and is_not"
// +kubebuilder:validation:XValidation:rule="!has(self.field) || !has(self.operator) || !(self.operator in ['gt', 'gte', 'lt', 'lte']) || self.field in ['lineNumber', 'columnNumber']",message="the operators gt, gte, lt and lte only apply to the fields lineNumber and columnNumber"
// +kubebuilder:validation:XValidation:rule="!has(self.field) || !has(self.operator) || !(self.operator in ['contains', 'does_not_contain', 'starts_with', 'does_not_start_with']) || !(self.field in ['lineNumber', 'columnNumber', 'address'])",message="the operators contains, does_not_contain, starts_with and does_not_start_with do not apply to the fields lineNumber, columnNumber and address"
type Dash0ViewProfileStackFilter struct {
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=field;prefix
	Kind string `json:"kind"`

	// The frame property to compare. Only for kind field.
	// +kubebuilder:validation:Optional
	Field Dash0ViewProfileStacktraceField `json:"field,omitempty"`

	// For kind prefix, only is and is_not apply, and they negate the positional match as a whole: is_not keeps the
	// samples whose stack does not begin with the prefix. Defaults to is for kind prefix.
	// +kubebuilder:validation:Optional
	Operator Dash0ViewProfileStacktraceOperator `json:"operator,omitempty"`

	// The value to compare against, always a string: for lineNumber and columnNumber a non-negative integer, for address
	// 0x followed by hexadecimal digits, and for frameType with the operators is and is_not one of the frame types.
	// Only for kind field.
	// +kubebuilder:validation:Optional
	Value *string `json:"value,omitempty"`

	// The frames the top of the stack must match, position by position. What follows them is unconstrained. Only for
	// kind prefix.
	// +kubebuilder:validation:Optional
	Prefix []Dash0ViewProfileStackPrefixFrame `json:"prefix,omitempty"`
}

// Dash0ViewProfileStacktraceField is a frame property that stack and frame filters compare.
// +kubebuilder:validation:Enum=functionName;systemName;executableName;buildId;sourceFile;lineNumber;columnNumber;address;frameType
type Dash0ViewProfileStacktraceField string

// Dash0ViewProfileStacktraceOperator defines how stack and frame filters compare their value against a frame
// property. is and is_not apply to every field, gt, gte, lt and lte only to lineNumber and columnNumber, contains,
// does_not_contain, starts_with and does_not_start_with only to the fields other than lineNumber, columnNumber and
// address.
// +kubebuilder:validation:Enum=is;is_not;gt;gte;lt;lte;contains;does_not_contain;starts_with;does_not_start_with
type Dash0ViewProfileStacktraceOperator string

// Dash0ViewProfileStackPrefixFrame is one position in the prefix of a stack filter. A frame matches this position when
// every property set here matches, a property that is not set is unconstrained.
type Dash0ViewProfileStackPrefixFrame struct {
	// The demangled function name.
	// +kubebuilder:validation:Optional
	FunctionName *Dash0ViewProfileFrameStringMatch `json:"functionName,omitempty"`

	// The raw symbol name, before demangling.
	// +kubebuilder:validation:Optional
	SystemName *Dash0ViewProfileFrameStringMatch `json:"systemName,omitempty"`

	// The binary or shared library the frame is in.
	// +kubebuilder:validation:Optional
	ExecutableName *Dash0ViewProfileFrameStringMatch `json:"executableName,omitempty"`

	// The build ID of the binary.
	// +kubebuilder:validation:Optional
	BuildId *Dash0ViewProfileFrameStringMatch `json:"buildId,omitempty"`

	// The source file the frame resolves to.
	// +kubebuilder:validation:Optional
	SourceFile *Dash0ViewProfileFrameStringMatch `json:"sourceFile,omitempty"`

	// The line in the source file.
	// +kubebuilder:validation:Optional
	LineNumber *Dash0ViewProfileFrameIntegerMatch `json:"lineNumber,omitempty"`

	// The column in the source file.
	// +kubebuilder:validation:Optional
	ColumnNumber *Dash0ViewProfileFrameIntegerMatch `json:"columnNumber,omitempty"`

	// The instruction address within the binary, as 0x followed by hexadecimal digits. Case does not matter.
	// +kubebuilder:validation:Optional
	Address *Dash0ViewProfileFrameStringMatch `json:"address,omitempty"`

	// The interpreter or compiler the frame came from.
	// +kubebuilder:validation:Optional
	FrameType *Dash0ViewProfileFrameTypeMatch `json:"frameType,omitempty"`
}

// Dash0ViewProfileFrameStringMatch constrains one string property of a prefix frame. Set exactly one of value and
// isNull.
// +kubebuilder:validation:XValidation:rule="has(self.value) != has(self.isNull)",message="set exactly one of value and isNull"
type Dash0ViewProfileFrameStringMatch struct {
	// The property must equal this string exactly. The empty string is a valid value.
	// +kubebuilder:validation:Optional
	Value *string `json:"value,omitempty"`

	// When true, the property must be absent at this frame.
	// +kubebuilder:validation:Optional
	IsNull *bool `json:"isNull,omitempty"`
}

// Dash0ViewProfileFrameIntegerMatch constrains one numeric property of a prefix frame. Set exactly one of value and
// isNull.
// +kubebuilder:validation:XValidation:rule="has(self.value) != has(self.isNull)",message="set exactly one of value and isNull"
type Dash0ViewProfileFrameIntegerMatch struct {
	// The property must equal this value exactly.
	// +kubebuilder:validation:Optional
	Value *int64 `json:"value,omitempty"`

	// When true, the property must be absent at this frame.
	// +kubebuilder:validation:Optional
	IsNull *bool `json:"isNull,omitempty"`
}

// Dash0ViewProfileFrameTypeMatch constrains the frame type of a prefix frame. Set exactly one of value and isNull.
// +kubebuilder:validation:XValidation:rule="has(self.value) != has(self.isNull)",message="set exactly one of value and isNull"
type Dash0ViewProfileFrameTypeMatch struct {
	// The frame type must equal this value, as defined by the OpenTelemetry attribute profile.frame.type.
	// +kubebuilder:validation:Optional
	Value *Dash0ViewProfileFrameType `json:"value,omitempty"`

	// When true, the frame carries no frame type.
	// +kubebuilder:validation:Optional
	IsNull *bool `json:"isNull,omitempty"`
}

// Dash0ViewProfileFrameType is the interpreter or compiler of a frame, as defined by the OpenTelemetry attribute
// profile.frame.type.
// +kubebuilder:validation:Enum=beam;cpython;cuda;dotnet;go;jvm;kernel;luajit;native;perl;php;ruby;rust;v8js
type Dash0ViewProfileFrameType string

// Dash0ViewServiceMapProperties defines the settings of the service map of a services view.
type Dash0ViewServiceMapProperties struct {
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=flow;force
	Layout string `json:"layout"`

	// +kubebuilder:validation:Required
	SelectedMetric string `json:"selectedMetric"`

	// +kubebuilder:validation:Required
	NodeSizing bool `json:"nodeSizing"`

	// +kubebuilder:validation:Required
	Particles bool `json:"particles"`

	// How external services are shown.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=all;group;hide
	ExternalServices string `json:"externalServices"`

	// The identifiers of the groups of external services that are expanded to show all services within.
	// +kubebuilder:validation:Optional
	ExpandedGroups []string `json:"expandedGroups,omitempty"`

	// Whether services that do not match the filter, but communicate with services that do, are shown. Defaults to
	// true when omitted.
	// +kubebuilder:validation:Optional
	ShowIndirectServices *bool `json:"showIndirectServices,omitempty"`

	// Whether the services that Dash0 synthetic checks report as are shown. Defaults to true when omitted.
	// +kubebuilder:validation:Optional
	ShowSyntheticServices *bool `json:"showSyntheticServices,omitempty"`
}

// Dash0ViewTable defines table configuration
type Dash0ViewTable struct {
	// +kubebuilder:validation:Required
	Columns []Dash0ViewTableColumn `json:"columns"`

	// Any attribute keys to order by.
	// +kubebuilder:validation:Required
	Sort []Dash0ViewTableSort `json:"sort"`
}

// Dash0ViewTableColumn defines a table column
type Dash0ViewTableColumn struct {
	// The key of the attribute to be displayed in this column. This can also be a built-in column name.
	// +kubebuilder:validation:Required
	Key string `json:"key"`

	// +kubebuilder:validation:Optional
	Label string `json:"label,omitempty"`

	// A CSS grid layout sizing instruction. Supports hard-coded sizing such as `7rem`, but also `min-content`
	// and similar variants.
	// +kubebuilder:validation:Optional
	ColSize string `json:"colSize,omitempty"`
}

// Dash0ViewTableSort defines sort configuration
type Dash0ViewTableSort struct {
	// Any attribute key to order by.
	// +kubebuilder:validation:Required
	Key string `json:"key"`

	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=ascending;descending
	// +kubebuilder:default=ascending
	Direction string `json:"direction"`
}

// Dash0ViewVisualization defines visualization configuration
type Dash0ViewVisualization struct {
	// The Y axis scale for the visualization.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Enum=linear;log10
	YAxisScale string `json:"yAxisScale,omitempty"`

	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Enum=logs_total;logs_rate;spans_total;spans_rate;spans_errors_total;spans_errors_rate;spans_errors_percentage;spans_duration_p99;spans_duration_p95;spans_duration_p90;spans_duration_p75;spans_duration_p50;spans_duration_avg
	// +kubebuilder:deprecated
	Metric string `json:"metric,omitempty"`

	// The renderer type for the visualization. The pattern matching is inspired by glob, where `*` can be used as a wildcard.
	// The matching prioritizes precise matches before wildcard matches.
	// If there are multiple renderers, select buttons will be added to allow toggling between the renderers.
	// +kubebuilder:validation:Optional
	// +kubebuilder:deprecated
	Renderer Dash0ViewRenderer `json:"renderer,omitempty"`

	// A set of visualizations (charts) to render as part of this view. We currently only expect
	// to render a single
	// +kubebuilder:validation:Required
	Renderers []Dash0ViewRenderer `json:"renderers"`
}

// Dash0ViewRenderer defines a visualization renderer.
// +kubebuilder:validation:Enum=traces-explorer/*/outliers;traces-explorer/*/red;logging/*/stacked_bar;resources/*/table-tree;resources/overview/overview;resources/services/red;resources/operations/red;resources/names/red;resources/k8s-cron-jobs/executions;resources/k8s-cron-jobs/red;resources/k8s-daemon-sets/scheduled-nodes;resources/k8s-daemon-sets/red;resources/k8s-deployments/replicas;resources/k8s-deployments/red;resources/k8s-jobs/executions;resources/k8s-jobs/red;resources/k8s-namespaces/red;resources/k8s-nodes/cpu-memory-disk;resources/k8s-nodes/status;resources/k8s-pods/cpu-memory;resources/k8s-pods/status;resources/k8s-pods/red;resources/k8s-replica-sets/replicas;resources/k8s-replica-sets/red;resources/k8s-stateful-sets/replicas;resources/k8s-stateful-sets/red;resources/faas/red
type Dash0ViewRenderer string

// Dash0ViewStatus defines the observed state of Dash0View
type Dash0ViewStatus struct {
	SynchronizationStatus dash0common.Dash0ApiResourceSynchronizationStatus `json:"synchronizationStatus"`
	// SynchronizedAt is the time of the most recent synchronization of the resource with the Dash0 API. It is not
	// updated when the synchronization has been skipped (synchronizationStatus not-synchronized) or when the resource
	// is invalid. It is absent when the resource has never been synchronized.
	// +kubebuilder:validation:Optional
	SynchronizedAt         *metav1.Time                                          `json:"synchronizedAt,omitempty"`
	ValidationIssues       []string                                              `json:"validationIssues,omitempty"`
	SynchronizationResults []Dash0ViewSynchronizationResultPerEndpointAndDataset `json:"synchronizationResults"`
	// ObservedGeneration is the metadata.generation of the resource that the operator has processed most recently.
	// When it is equal to metadata.generation, the status reflects the current spec of the resource.
	// +kubebuilder:validation:Optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// SynchronizationSkippedReason explains why the resource has not been synchronized to the Dash0 API. It is only
	// set when synchronizationStatus is not-synchronized.
	// +kubebuilder:validation:Optional
	SynchronizationSkippedReason string `json:"synchronizationSkippedReason,omitempty"`
}

// Dash0ViewSynchronizationResultPerEndpointAndDataset defines the synchronization result per endpoint and dataset
type Dash0ViewSynchronizationResultPerEndpointAndDataset struct {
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

// Dash0ViewList contains a list of Dash0View resources.
type Dash0ViewList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Dash0View `json:"items"`
}
