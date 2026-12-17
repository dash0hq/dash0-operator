// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0operator "github.com/dash0hq/dash0-operator/api/operator"
	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
)

// Dash0SignalControl is the schema for the Dash0SignalControl API. It configures the SignalControl
// feature cluster-wide. This is a singleton resource — only one instance may exist per cluster.
//
// +kubebuilder:object:root=true
// +groupName=operator.dash0.com
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:printcolumn:name="Enabled",type="boolean",JSONPath=".spec.enabled"
// +kubebuilder:printcolumn:name="EdgeProxy",type="boolean",JSONPath=".spec.edgeProxy.enabled"
// +kubebuilder:printcolumn:name="Available",type="string",JSONPath=`.status.conditions[?(@.type == "Available")].status`
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
type Dash0SignalControl struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   Dash0SignalControlSpec   `json:"spec,omitempty"`
	Status Dash0SignalControlStatus `json:"status,omitempty"`
}

// Dash0SignalControlSpec describes the cluster-wide configuration for SignalControl Edge. When enabled, the operator
// deploys the SignalControl collector and, unless disabled, the Edge Proxy. The per-node collectors forward the
// telemetry destined for Dash0 to the SignalControl collector, which runs the SignalControl components (spam
// filters, transformation rules, signal to metrics, RED metrics and tail sampling, among others) before it exports
// to Dash0.
type Dash0SignalControlSpec struct {
	// Whether SignalControl is enabled. When disabled, no SignalControl components are added to the collector pipeline
	// and no SignalControl resources (e.g. Edge Proxy) are deployed, regardless of other settings in this resource. This
	// setting is optional, it defaults to true.
	//
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled"`

	// Configuration for the Edge Proxy. When enabled, the operator deploys the Edge Proxy as a Deployment and
	// Service in the operator namespace. The Edge Proxy consolidates collector-to-Decision-Maker connections,
	// reducing egress and improving reliability. Recommended for clusters with multiple collector instances.
	//
	// +kubebuilder:validation:Optional
	EdgeProxy EdgeProxyConfig `json:"edgeProxy,omitempty"`

	// Configuration for the dash0sampling processor in the collector pipeline.
	//
	// +kubebuilder:validation:Optional
	Sampling SamplingConfig `json:"sampling,omitempty"`

	// Configuration for the dash0redmetrics connector. This connector generates RED (Rate, Errors, Duration)
	// metrics from 100% of spans before sampling, ensuring metric accuracy regardless of the sample rate.
	//
	// +kubebuilder:validation:Optional
	RedMetrics RedMetricsConfig `json:"redMetrics,omitempty"`

	// Configuration for the dash0signaltometrics connector in the collector pipeline. The connector derives
	// custom metrics from spans and log records at the edge based on Dash0SignalToMetrics rules synced to
	// the Dash0 control plane.
	//
	// +kubebuilder:validation:Optional
	SignalToMetrics SignalToMetricsConfig `json:"signalToMetrics,omitempty"`

	// Configuration for the dash0filter processor in the collector pipeline. The processor drops spans,
	// metric data points, and log records that match Dash0SpamFilter rules synced to the Dash0 control
	// plane, allowing high-volume or low-value telemetry to be filtered out at the edge before it leaves
	// the cluster.
	//
	// +kubebuilder:validation:Optional
	SpamFilter SpamFilterConfig `json:"spamFilter,omitempty"`

	// Configuration for the dash0transform processor in the collector pipeline. The processor applies the
	// transformation rules configured in Dash0 to spans, metric data points, and log records before they leave the
	// cluster, and marks the telemetry it processed so that Dash0 does not apply the rules a second time.
	//
	// +kubebuilder:validation:Optional
	Transform TransformConfig `json:"transform,omitempty"`

	// Configuration for the dash0operation processor. This processor derives dash0.operation.* and dash0.span.*
	// attributes from OpenTelemetry semantic conventions.
	//
	// +kubebuilder:validation:Optional
	OperationProcessor OperationProcessorConfig `json:"operationProcessor,omitempty"`

	// Configuration for log enrichment, which applies centrally learned log patterns to this cluster's
	// logs: it sets the OTLP severity, a normalized dash0.log.message, and the dash0.log.pattern that the
	// record matched. Enrichment runs after signal-to-metrics and before the post-filter step of the spam
	// filter, so post-filter rules can match on the pattern and severity it adds. This setting is optional.
	//
	// +kubebuilder:validation:Optional
	LogEnrichment LogEnrichmentConfig `json:"logEnrichment,omitempty"`

	// Configuration for redacting sensitive data from telemetry before it leaves the cluster. Each kind of sensitive
	// data is enabled individually. Redaction runs right after the pre-filter step of the spam filter, so every later
	// processor and connector works on redacted telemetry. Only telemetry destined for Dash0 passes through the
	// SignalControl collector, telemetry sent to other exporters is not redacted. This setting is optional, all kinds
	// of redaction are disabled by default.
	//
	// +kubebuilder:validation:Optional
	Redaction RedactionConfig `json:"redaction,omitempty"`

	// Configuration for reporting the load of the SignalControl collector to its senders with ORCA (Open Request
	// Cost Aggregation), so that a load balancer in front of the collector, such as Envoy with the
	// client_side_weighted_round_robin policy, sends less telemetry to the busier collector pods. Only a sender
	// that reads ORCA reports benefits: the operator's own collectors send through the Kubernetes service and ignore
	// them. This setting is optional, load reporting is disabled by default.
	//
	// +kubebuilder:validation:Optional
	LoadReporting LoadReportingConfig `json:"loadReporting,omitempty"`

	// Selects the spam filters, signal-to-metrics rules and transformation rules the SignalControl collector runs, by
	// the labels of the rules (spec.labels of each rule resource). When absent, the collector runs every rule. Sampling
	// rules, time series aggregations, the signal-to-metrics rules the collector defines itself, and enabled
	// signal-to-metrics rules for logs with dropMatched are never excluded.
	//
	// The selection applies per collector, not per data source. Dash0 does not run signal-to-metrics or transformation
	// rules a second time for telemetry the SignalControl collector has processed, so an excluded rule of these types
	// is applied to none of the telemetry that passes through this collector. An excluded spam filter drops the
	// telemetry in Dash0 instead, after this collector's metrics have already counted it. This setting is optional.
	//
	// +kubebuilder:validation:Optional
	RuleSelection *RuleSelectionConfig `json:"ruleSelection,omitempty"`

	// The Dash0 API endpoint used by the dash0settingsonedge extension to fetch settings and rules (it queries
	// {endpoint}/api/edge/settings on the region-bound Dash0 public API). This setting is optional. When not set,
	// it is derived from the first Dash0 export of the operator configuration resource, so that it matches the
	// export's authorization: the export's deprecated apiEndpoint if set, otherwise its endpoint with "ingress."
	// replaced by "api." (e.g., ingress.eu-central-1.aws.dash0.com:4317 becomes
	// https://api.eu-central-1.aws.dash0.com). The field name is retained for backwards compatibility; it must point
	// at the public API host, not the control-plane-api host.
	//
	// +kubebuilder:validation:Optional
	ControlPlaneApiEndpoint string `json:"controlPlaneApiEndpoint,omitempty"`

	// Settings for the SignalControl workloads the operator manages. Every setting in this section is optional. A
	// setting that is absent keeps the value provided via the Helm chart. A setting that is present replaces the Helm
	// value, and the fields it leaves out take their defaults, not the values provided via Helm: resources are merged
	// with the default resources per resource, probes with the default probes per field, and the required and the
	// preferred node affinity each replace their default. An empty object
	// (e.g. containerResources: {}, probes: {}, nodeAffinity: {}) therefore means the defaults. Empty labels,
	// annotations, podLabels, podAnnotations, tolerations and sysctls and an empty priorityClassName count as absent. A
	// setting that Kubernetes would reject in the pod template of the workload, and an invalid GOMEMLIMIT, are rejected.
	// A setting that replaces a custom Helm value with a different one is reported as a warning in the operator log, and
	// as an admission warning when spec.components is created or changed.
	//
	// +kubebuilder:validation:Optional
	Components *SignalControlComponents `json:"components,omitempty"`
}

// EdgeProxyConfig configures the Edge Proxy (Decision Maker proxy).
type EdgeProxyConfig struct {
	// Whether to deploy the Edge Proxy. When enabled, collectors connect to the Edge Proxy instead of directly
	// to the cloud Decision Maker. This consolidates N collector connections into 1-2 upstream connections.
	// This setting is optional, it defaults to true.
	//
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled"`

	// The log level for the Edge Proxy. This setting is optional, it defaults to "info".
	//
	// +kubebuilder:default=info
	// +kubebuilder:validation:Enum=trace;debug;info;warn;error
	LogLevel EdgeProxyLogLevel `json:"logLevel,omitempty"`

	// Enable verbose network logging in the Edge Proxy. This is separate from the log level and produces
	// detailed output about gRPC connections and message flow. Warning: high log volume. This setting
	// is optional, it defaults to false.
	//
	// +kubebuilder:validation:Optional
	Debug *bool `json:"debug,omitempty"`

	// Disables TLS for the Edge Proxy's upstream gRPC connection to the Decision Maker. Intended for local
	// development and end-to-end testing against in-cluster mock services. Production deployments
	// should leave this unset so that the Edge Proxy requires TLS upstream. This setting is optional, it
	// defaults to false.
	//
	// +kubebuilder:validation:Optional
	Insecure *bool `json:"insecure,omitempty"`

	// The minimum ratio of connected upstream Decision Maker instances the Edge Proxy tolerates before it
	// signals collectors to enter fallback. "1.0" enters fallback as soon as any upstream connection is lost
	// (fail loud); lower values tolerate partial upstream outages at the risk of silently dropping the sampling
	// decisions routed to a missing upstream. This setting is optional, it defaults to "1.0". Must be a string
	// representation of a float between 0.0 and 1.0.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Pattern=`^(0(\.\d+)?|1(\.0+)?)$`
	// +kubebuilder:default="1.0"
	FallbackMinConnectedRatio *string `json:"fallbackMinConnectedRatio,omitempty"`

	// How often the Edge Proxy refreshes the organization settings feed (spam filters, signal-to-metrics and
	// transformation rules, among others) from the Dash0 API. Tail sampling rules are not part of this feed, the
	// sampling processor receives them from the Decision Maker. Go duration syntax (e.g. "60s", "5m"). Must be
	// between 10s and 1h; a value outside this range is rejected by the Edge Proxy. This setting is optional; the
	// Edge Proxy default (60s) applies when unset.
	//
	// +kubebuilder:validation:Optional
	SettingsRefreshInterval *metav1.Duration `json:"settingsRefreshInterval,omitempty"`
}

// EdgeProxyLogLevel describes the log level for the Edge Proxy.
//
// +kubebuilder:validation:Enum=trace;debug;info;warn;error
type EdgeProxyLogLevel string

const (
	EdgeProxyLogLevelTrace EdgeProxyLogLevel = "trace"
	EdgeProxyLogLevelDebug EdgeProxyLogLevel = "debug"
	EdgeProxyLogLevelInfo  EdgeProxyLogLevel = "info"
	EdgeProxyLogLevelWarn  EdgeProxyLogLevel = "warn"
	EdgeProxyLogLevelError EdgeProxyLogLevel = "error"
)

// SamplingConfig configures the dash0sampling processor.
type SamplingConfig struct {
	// Whether tail-sampling is enabled. When disabled, the sampling processor and its Decision Maker
	// connection are not added to the collector pipeline. RED metrics, dash0resource, and dash0operation
	// processors remain active if the overall SignalControl flag (spec.enabled) is true. This setting is optional,
	// it defaults to true.
	//
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled"`

	// The Decision Maker endpoint used by the sampling processor. This setting is optional. When not set,
	// the endpoint is derived from the Dash0 ingress endpoint configured in the operator configuration
	// resource by replacing "ingress." with "decision-maker." and ":4317" with ":443". When the Edge Proxy is
	// enabled, this field is ignored and the sampling processor connects to the in-cluster Edge Proxy service
	// instead.
	//
	// +kubebuilder:validation:Optional
	DecisionMakerEndpoint string `json:"decisionMakerEndpoint,omitempty"`

	// The ratio of traces kept by fallback sampling, which picks traces by a hash of their trace ID. The sampling
	// processor applies fallback sampling to all spans instead of the sampling rules before it has received the first
	// sampling rules from the Decision Maker, and while its connection to a Decision Maker instance is down. A value
	// of "0.01" keeps 1% of traces, "1.0" keeps all traces. Set to "0.0" to turn fallback sampling off: the sampling
	// processor then waits for the first sampling rules before it forwards any spans, and keeps applying the sampling
	// rules it already has while the Decision Maker is unreachable. This setting is optional, it defaults to "0.01".
	// Must be a string representation of a float between 0.0 and 1.0.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Pattern=`^(0(\.\d+)?|1(\.0+)?)$`
	FallbackSampleRatio *string `json:"fallbackSampleRatio,omitempty"`

	// Enable verbose logging of sampling decisions. Warning: this produces high log volume. This setting
	// is optional, it defaults to false.
	//
	// +kubebuilder:validation:Optional
	Debug *bool `json:"debug,omitempty"`

	// Whether satisfaction reports to the Decision Maker are batched instead of sent immediately. Batching
	// groups multiple reports into fewer RPC calls, reducing overhead in high-throughput scenarios at the
	// cost of slightly higher sampling-decision latency. This setting is optional, it defaults to false.
	//
	// +kubebuilder:validation:Optional
	EnableBatching *bool `json:"enableBatching,omitempty"`

	// Configuration for the trace reservoir, the buffer that holds spans awaiting a sampling decision.
	// This setting is optional.
	//
	// +kubebuilder:validation:Optional
	Reservoir *ReservoirConfig `json:"reservoir,omitempty"`
}

// ReservoirMetricLevel controls the verbosity of the trace reservoir's telemetry.
// +kubebuilder:validation:Enum=basic;detailed
type ReservoirMetricLevel string

const (
	ReservoirMetricLevelBasic    ReservoirMetricLevel = "basic"
	ReservoirMetricLevelDetailed ReservoirMetricLevel = "detailed"
)

// ReservoirType selects the storage backend of the trace reservoir.
// +kubebuilder:validation:Enum=disk;memory;serialized_memory
type ReservoirType string

const (
	// ReservoirTypeDisk buffers spans in sharded files backed by an ephemeral volume; uses maxDiskBytes.
	ReservoirTypeDisk ReservoirType = "disk"
	// ReservoirTypeMemory buffers spans as in-memory traces; uses maxMemoryBytes.
	ReservoirTypeMemory ReservoirType = "memory"
	// ReservoirTypeSerializedMemory buffers spans as in-memory serialized bytes (lower GC pressure); uses
	// maxMemoryBytes. Recommended for high-throughput scenarios.
	ReservoirTypeSerializedMemory ReservoirType = "serialized_memory"
)

// ReservoirConfig configures the trace reservoir of the dash0sampling processor, the buffer that holds
// spans awaiting a sampling decision.
type ReservoirConfig struct {
	// The storage backend of the trace reservoir. "serialized_memory" and "memory" buffer spans in the
	// collector pod's memory (sized via maxMemoryBytes); "disk" buffers them on an ephemeral volume (sized
	// via maxDiskBytes). "serialized_memory" is recommended for high-throughput scenarios. This setting is
	// optional, it defaults to "serialized_memory".
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=serialized_memory
	Type *ReservoirType `json:"type,omitempty"`

	// The maximum age of buffered spans before the reservoir evicts them, i.e. how long a span is retained
	// while it awaits a sampling decision. Applies to all reservoir types. Go duration syntax (e.g. "60s",
	// "90s"). This setting is optional; the processor default (60s) applies when unset.
	//
	// +kubebuilder:validation:Optional
	BufferDuration *metav1.Duration `json:"bufferDuration,omitempty"`

	// The maximum total disk usage of the trace reservoir across all shards. Only used when type is "disk".
	// When the reservoir exceeds this limit, the oldest buffered spans are evicted regardless of age. The
	// operator also derives the reservoir volume's storage size limit and the collector container's
	// ephemeral-storage request from this value, so that the requested storage always exceeds the
	// reservoir's own cap. This setting is optional, it defaults to "1Gi". Values below "64Mi" are raised to
	// "64Mi".
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default="1Gi"
	MaxDiskBytes *resource.Quantity `json:"maxDiskBytes,omitempty"`

	// The maximum memory used by the trace reservoir. Only used when type is "memory" or
	// "serialized_memory". When the reservoir exceeds this limit, the oldest buffered spans are evicted
	// regardless of age. This setting is optional; when unset the processor default (100Mi) applies.
	//
	// +kubebuilder:validation:Optional
	MaxMemoryBytes *resource.Quantity `json:"maxMemoryBytes,omitempty"`

	// The verbosity of the trace reservoir's telemetry. "basic" records only essential metrics and is
	// recommended for production. "detailed" records all metrics including histograms and hot-path counters,
	// useful for load testing or debugging. This setting is optional, it defaults to "basic".
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=basic
	MetricLevel *ReservoirMetricLevel `json:"metricLevel,omitempty"`
}

// RedMetricsConfig configures the dash0redmetrics connector.
type RedMetricsConfig struct {
	// Soft limit for the number of time series held in memory. This setting is optional, it defaults
	// to 5000.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Minimum=1
	MaxTimeSeries *int32 `json:"maxTimeSeries,omitempty"`

	// Additional low-cardinality span attributes to include as metric dimensions. Each attribute should
	// have at most 3 unique values to avoid high cardinality. Attribute names must be non-empty and
	// unique. This setting is optional, it defaults to an empty list.
	//
	// +kubebuilder:validation:Optional
	// +listType=set
	// +kubebuilder:validation:items:MinLength=1
	AdditionalSpanAttributes []string `json:"additionalSpanAttributes,omitempty"`
}

// SignalToMetricsConfig configures the dash0signaltometrics connector. The connector derives
// custom metrics from spans and log records at the edge based on Dash0SignalToMetrics rules synced to
// the Dash0 control plane.
type SignalToMetricsConfig struct {
	// Whether to wire the dash0signaltometrics connector into the trace and log pipelines of the SignalControl
	// collector. When disabled, Dash0SignalToMetrics rules synced to the Dash0 control plane are not
	// evaluated at the edge. This setting is optional, it defaults to true.
	//
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled"`

	// Soft cap on the number of time series held in memory by the connector. When exceeded, the
	// connector starts expiring idle time series progressively until the count is within the limit.
	// This setting is optional; the connector default (30000) applies when unset.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Minimum=1
	MaxTimeSeries *int32 `json:"maxTimeSeries,omitempty"`

	// How often accumulated metrics are flushed to the metrics pipeline. Go duration syntax (e.g.
	// "60s", "5m"). This setting is optional; the connector default (60s) applies when unset.
	//
	// +kubebuilder:validation:Optional
	FlushInterval *metav1.Duration `json:"flushInterval,omitempty"`

	// How long compiled rulesets are cached before the connector re-fetches them from the
	// dash0settingsonedgeextension. Go duration syntax (e.g. "30s", "5m"). Must be between 10s and 1h; a
	// non-zero value outside this range is rejected at admission. This setting is optional; the connector
	// default (60s) applies when unset.
	//
	// +kubebuilder:validation:Optional
	CacheExpiration *metav1.Duration `json:"cacheExpiration,omitempty"`
}

// SpamFilterConfig configures the dash0filter processor. The processor drops spans, metric data points,
// and log records that match Dash0SpamFilter rules synced to the Dash0 control plane.
type SpamFilterConfig struct {
	// Whether to wire the dash0filter processor into the collector pipelines. When disabled,
	// Dash0SpamFilter rules synced to the Dash0 control plane are not evaluated at the edge and no
	// telemetry is dropped by the spam filter. This setting is optional, it defaults to true.
	//
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled"`

	// How long compiled filter rules are cached before the processor re-fetches them from the
	// dash0settingsonedgeextension. Go duration syntax (e.g. "30s", "5m"). Must be between 10s and 1h; a
	// non-zero value outside this range is rejected at admission. This setting is optional; the processor
	// default (60s) applies when unset.
	//
	// +kubebuilder:validation:Optional
	CacheExpiration *metav1.Duration `json:"cacheExpiration,omitempty"`

	// Allow the dash0filter processor to start even when the dash0settingsonedgeextension is not
	// loaded. Intended for testing and development; in production this should remain unset so the
	// processor fails fast on a misconfigured pipeline. This setting is optional, it defaults to false.
	//
	// +kubebuilder:validation:Optional
	AllowNoSettingsExt *bool `json:"allowNoSettingsExt,omitempty"`
}

// TransformConfig configures the dash0transform processor. The processor applies the transformation rules
// configured in Dash0 to spans, metric data points, and log records.
type TransformConfig struct {
	// Whether to wire the dash0transform processor into the collector pipelines. When disabled, transformation
	// rules are not applied at the edge, and Dash0 applies them after ingestion instead. This setting is optional,
	// it defaults to true.
	//
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled"`
}

// OperationProcessorConfig configures the dash0operation processor.
type OperationProcessorConfig struct {
	// Controls whether the OpenTelemetry span name is used as both dash0.operation.name and
	// dash0.span.name instead of the rule-derived pattern name. Rules are still evaluated to determine
	// the operation type. This setting is optional, it defaults to false.
	//
	// +kubebuilder:validation:Optional
	PreferSpanName *bool `json:"preferSpanName,omitempty"`

	// Custom rules for normalizing high-cardinality operation names. Rules are evaluated in order, first
	// match wins. This setting is optional, it defaults to an empty list.
	//
	// +kubebuilder:validation:Optional
	CardinalityRules []CardinalityRule `json:"cardinalityRules,omitempty"`
}

// CardinalityRule defines a rule for normalizing high-cardinality attribute values.
type CardinalityRule struct {
	// Unique identifier for this rule.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Id string `json:"id"`

	// The attribute to apply this rule to. If empty, the rule applies to all URL-related attributes.
	//
	// +kubebuilder:validation:Optional
	SourceAttribute string `json:"sourceAttribute,omitempty"`

	// A substring pre-filter for performance. Only values containing this substring are evaluated
	// against the matchers.
	//
	// +kubebuilder:validation:Optional
	QuickFilter string `json:"quickFilter,omitempty"`

	// Matchers to apply to attribute values. Evaluated in order, first match wins.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	OperationMatchers []OperationMatcher `json:"operationMatchers"`
}

// OperationMatcher defines a regex-based matcher for normalizing operation names.
type OperationMatcher struct {
	// Regular expression with capture groups for matching attribute values.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=2048
	Regex string `json:"regex"`

	// Replacement values for the capture groups.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	Replacements []string `json:"replacements"`

	// A substring pre-filter for this specific matcher.
	//
	// +kubebuilder:validation:Optional
	QuickFilter string `json:"quickFilter,omitempty"`

	// If true, replacement values are used as-is without {}-wrapping.
	//
	// +kubebuilder:validation:Optional
	Literal *bool `json:"literal,omitempty"`
}

// LogEnrichmentConfig configures log enrichment. Learned log patterns are applied to this cluster's
// logs to set the OTLP severity, a normalized dash0.log.message, and the dash0.log.pattern the record
// matched. Enrichment runs after signal-to-metrics and before the post-filter step of the spam filter, so
// post-filter rules can match on what it adds.
type LogEnrichmentConfig struct {
	// Whether to enrich logs with centrally learned log patterns. This setting is optional, it defaults
	// to false.
	//
	// +kubebuilder:default=false
	Enabled *bool `json:"enabled"`

	// How often learned log patterns are fetched from Dash0. Go duration syntax (e.g. "60s", "5m"). Must
	// be between 10s and 1h. This setting is optional; when unset, the settings refresh interval applies.
	//
	// +kubebuilder:validation:Optional
	PatternRefreshInterval *metav1.Duration `json:"patternRefreshInterval,omitempty"`

	// How long fetched log patterns are cached before they are re-read. Go duration syntax. Must be
	// between 10s and 1h. This setting is optional, it defaults to 1m.
	//
	// +kubebuilder:validation:Optional
	ParserCacheExpiration *metav1.Duration `json:"parserCacheExpiration,omitempty"`

	// How long fetched log templates are cached before they are re-read. Go duration syntax. Must be
	// between 10s and 1h. This setting is optional, it defaults to 1m.
	//
	// +kubebuilder:validation:Optional
	GroupingCacheExpiration *metav1.Duration `json:"groupingCacheExpiration,omitempty"`
}

// RedactionConfig configures which kinds of sensitive data are redacted from telemetry in the SignalControl
// collector.
type RedactionConfig struct {
	// Configuration for redacting cardholder data (payment card numbers, card verification codes, track data and PIN
	// blocks) via the dash0redaction processor. Primary account numbers are masked to their first six and last four
	// digits, sensitive authentication data (card verification codes, track data, PIN blocks) is replaced as a whole.
	// Matching values are redacted in place, signals are never dropped. Detection is pattern-based and cannot catch
	// encoded, encrypted, or split card numbers.
	//
	// +kubebuilder:validation:Optional
	CardholderData CardholderDataRedactionConfig `json:"cardholderData,omitempty"`
}

// CardholderDataRedactionConfig configures the redaction of cardholder data.
type CardholderDataRedactionConfig struct {
	// Whether to redact cardholder data. This setting is optional, it defaults to false.
	//
	// +kubebuilder:default=false
	Enabled *bool `json:"enabled"`
}

// LoadReportingConfig configures the ORCA load reports of the SignalControl collector's OTLP gRPC receiver.
//
// +kubebuilder:validation:XValidation:rule="!has(self.enabled) || !self.enabled || has(self.targetItemsPerSecond)",message="targetItemsPerSecond is required when load reporting is enabled"
type LoadReportingConfig struct {
	// Whether the OTLP gRPC receiver of the SignalControl collector reports its load with ORCA, in the
	// endpoint-load-metrics-bin trailer of every response. This setting is optional, it defaults to false.
	//
	// +kubebuilder:default=false
	Enabled *bool `json:"enabled"`

	// The number of spans, metric data points and log records per second that one SignalControl collector pod
	// sustains. The reported application utilization is the received items per second divided by this target, or
	// the heap usage relative to the memory limit, whichever is higher. Set it to the rate a pod handles at its
	// resource limits, not its peak. Required when load reporting is enabled.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Minimum=1
	TargetItemsPerSecond *int32 `json:"targetItemsPerSecond,omitempty"`

	// Configuration for the out-of-band ORCA stream (xds.service.orca.v3.OpenRcaService), which pushes the load
	// to the load balancer every second, also while a pod receives no requests. Envoy reads it from version 1.39 on,
	// with enable_oob_load_report and oob_reporting_config.port_value set to 4320.
	//
	// +kubebuilder:validation:Optional
	OutOfBand LoadReportingOutOfBandConfig `json:"outOfBand,omitempty"`
}

// LoadReportingOutOfBandConfig configures the out-of-band ORCA stream of the SignalControl collector.
type LoadReportingOutOfBandConfig struct {
	// Whether the SignalControl collector serves the out-of-band ORCA stream on port 4320. This setting is
	// optional, it defaults to false.
	//
	// +kubebuilder:default=false
	Enabled *bool `json:"enabled"`
}

// RuleSelectionConfig is the default rule selection, which applies to every rule type, plus optional overrides per
// rule type.
type RuleSelectionConfig struct {
	RuleSelection `json:",inline"`

	// Overrides replace the default selection for one rule type as a whole. An override that is absent uses the default
	// selection, an empty override ({}) keeps every rule of its type. This setting is optional.
	//
	// +kubebuilder:validation:Optional
	Overrides *RuleSelectionOverrides `json:"overrides,omitempty"`
}

// RuleSelection keeps a rule when the rule carries every label of at least one group in matchAny.
//
// +kubebuilder:validation:XValidation:rule="!has(self.includeRulesWithoutLabels) || self.includeRulesWithoutLabels || (has(self.matchAny) && size(self.matchAny) > 0)",message="includeRulesWithoutLabels can only be false when matchAny has at least one label group"
type RuleSelection struct {
	// The label groups. A rule is kept when it carries every label of at least one group. When absent or empty, every
	// rule is kept. This setting is optional.
	//
	// +kubebuilder:validation:Optional
	// +listType=atomic
	MatchAny []RuleLabelGroup `json:"matchAny,omitempty"`

	// Whether rules without labels are kept. Setting it to false requires at least one group in matchAny. When it is
	// false and a rule type has rules but none of them carries labels, the collector keeps every rule of that type and
	// logs a warning. This setting is optional, it defaults to true.
	//
	// +kubebuilder:validation:Optional
	IncludeRulesWithoutLabels *bool `json:"includeRulesWithoutLabels,omitempty"`
}

// RuleLabelGroup matches a rule that carries all of its labels.
//
// +kubebuilder:validation:XValidation:rule="size(self.all) > 0",message="a label group needs at least one label"
type RuleLabelGroup struct {
	// The labels a rule needs to carry to match this group, at least one. Labels are case-sensitive.
	//
	// +kubebuilder:validation:Required
	All dash0common.RuleLabels `json:"all"`
}

// RuleSelectionOverrides replace the default rule selection for individual rule types.
type RuleSelectionOverrides struct {
	// The selection for spam filters. This setting is optional.
	//
	// +kubebuilder:validation:Optional
	FilterRules *RuleSelection `json:"filterRules,omitempty"`

	// The selection for signal-to-metrics rules. This setting is optional.
	//
	// +kubebuilder:validation:Optional
	SignalToMetricsRules *RuleSelection `json:"signalToMetricsRules,omitempty"`

	// The selection for transformation rules. This setting is optional.
	//
	// +kubebuilder:validation:Optional
	TransformationRules *RuleSelection `json:"transformationRules,omitempty"`
}

// Dash0SignalControlStatus defines the observed state of the Dash0SignalControl resource.
type Dash0SignalControlStatus struct {
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type" protobuf:"bytes,1,rep,name=conditions"`
}

func (d *Dash0SignalControl) IsMarkedForDeletion() bool {
	deletionTimestamp := d.GetDeletionTimestamp()
	return deletionTimestamp != nil && !deletionTimestamp.IsZero()
}

func (d *Dash0SignalControl) IsAvailable() bool {
	if condition := d.getCondition(dash0common.ConditionTypeAvailable); condition != nil {
		return condition.Status == metav1.ConditionTrue
	}
	return false
}

func (d *Dash0SignalControl) IsDegraded() bool {
	if condition := d.getCondition(dash0common.ConditionTypeDegraded); condition != nil {
		return condition.Status == metav1.ConditionTrue
	}
	return false
}

func (d *Dash0SignalControl) getCondition(conditionType dash0common.ConditionType) *metav1.Condition {
	for _, c := range d.Status.Conditions {
		if c.Type == string(conditionType) {
			return &c
		}
	}
	return nil
}

func (d *Dash0SignalControl) SetAvailableConditionToUnknown() {
	meta.SetStatusCondition(
		&d.Status.Conditions,
		metav1.Condition{
			Type:    string(dash0common.ConditionTypeAvailable),
			Status:  metav1.ConditionUnknown,
			Reason:  "ReconcileStarted",
			Message: "Dash0 has started SignalControl resource reconciliation.",
		},
	)
	meta.SetStatusCondition(
		&d.Status.Conditions,
		metav1.Condition{
			Type:    string(dash0common.ConditionTypeDegraded),
			Status:  metav1.ConditionTrue,
			Reason:  "ReconcileStarted",
			Message: "Dash0 SignalControl resource reconciliation is in progress.",
		},
	)
}

func (d *Dash0SignalControl) EnsureResourceIsMarkedAsAvailable() {
	meta.SetStatusCondition(
		&d.Status.Conditions,
		metav1.Condition{
			Type:    string(dash0common.ConditionTypeAvailable),
			Status:  metav1.ConditionTrue,
			Reason:  "ReconcileFinished",
			Message: "Dash0 SignalControl is available in this cluster now.",
		},
	)
	meta.RemoveStatusCondition(&d.Status.Conditions, string(dash0common.ConditionTypeDegraded))
}

func (d *Dash0SignalControl) EnsureResourceIsMarkedAsAboutToBeDeleted() {
	d.EnsureResourceIsMarkedAsDegraded(
		"Dash0SignalControlResourceHasBeenRemoved",
		"Dash0 SignalControl is inactive in this cluster now.",
	)
}

func (d *Dash0SignalControl) EnsureResourceIsMarkedAsDegraded(
	reason string,
	message string,
) {
	meta.SetStatusCondition(
		&d.Status.Conditions,
		metav1.Condition{
			Type:    string(dash0common.ConditionTypeAvailable),
			Status:  metav1.ConditionFalse,
			Reason:  reason,
			Message: message,
		},
	)
	meta.SetStatusCondition(
		&d.Status.Conditions,
		metav1.Condition{
			Type:    string(dash0common.ConditionTypeDegraded),
			Status:  metav1.ConditionTrue,
			Reason:  reason,
			Message: message,
		},
	)
}

func (d *Dash0SignalControl) GetNaturalLanguageResourceTypeName() string {
	return "Dash0 SignalControl resource"
}

func (d *Dash0SignalControl) Get() client.Object {
	return d
}

func (d *Dash0SignalControl) GetName() string {
	return d.Name
}

func (d *Dash0SignalControl) GetUID() types.UID {
	return d.UID
}

func (d *Dash0SignalControl) GetCreationTimestamp() metav1.Time {
	return d.CreationTimestamp
}

func (d *Dash0SignalControl) GetReceiver() client.Object {
	return &Dash0SignalControl{}
}

func (d *Dash0SignalControl) GetListReceiver() client.ObjectList {
	return &Dash0SignalControlList{}
}

func (d *Dash0SignalControl) IsClusterResource() bool {
	return true
}

func (d *Dash0SignalControl) RequestToName(_ ctrl.Request) string {
	return d.Name
}

func (d *Dash0SignalControl) All(list client.ObjectList) []dash0operator.Dash0Resource {
	items := list.(*Dash0SignalControlList).Items
	result := make([]dash0operator.Dash0Resource, len(items))
	for i := range items {
		result[i] = &items[i]
	}
	return result
}

func (d *Dash0SignalControl) Items(list client.ObjectList) []client.Object {
	items := list.(*Dash0SignalControlList).Items
	result := make([]client.Object, len(items))
	for i := range items {
		result[i] = &items[i]
	}
	return result
}

func (d *Dash0SignalControl) At(list client.ObjectList, index int) dash0operator.Dash0Resource {
	return &list.(*Dash0SignalControlList).Items[index]
}

//+kubebuilder:object:root=true

// Dash0SignalControlList contains a list of Dash0SignalControl resources.
type Dash0SignalControlList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Dash0SignalControl `json:"items"`
}
