// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0operator "github.com/dash0hq/dash0-operator/api/operator"
	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	"github.com/dash0hq/dash0-operator/internal/util/pointers"
)

// Dash0OperatorConfiguration is the schema for the Dash0OperatorConfiguration API
//
// +kubebuilder:object:root=true
// +groupName=operator.dash0.com
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:printcolumn:name="Collect Telemetry",type="boolean",JSONPath=".spec.telemetryCollection.enabled"
// +kubebuilder:printcolumn:name="Collect Metrics",type="boolean",JSONPath=".spec.kubernetesInfrastructureMetricsCollection.enabled"
// +kubebuilder:printcolumn:name="Collect Pod Meta",type="boolean",JSONPath=".spec.collectPodLabelsAndAnnotations.enabled"
// +kubebuilder:printcolumn:name="Collect Namespace Meta",type="boolean",JSONPath=".spec.collectNamespaceLabelsAndAnnotations.enabled"
// +kubebuilder:printcolumn:name="Collect Node Meta",type="boolean",JSONPath=".spec.collectNodeLabelsAndAnnotations.enabled"
// +kubebuilder:printcolumn:name="Available",type="string",JSONPath=`.status.conditions[?(@.type == "Available")].status`
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
type Dash0OperatorConfiguration struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   Dash0OperatorConfigurationSpec   `json:"spec,omitempty"`
	Status Dash0OperatorConfigurationStatus `json:"status,omitempty"`
}

// Dash0OperatorConfigurationSpec describes cluster-wide configuration settings for the Dash0 operator.
type Dash0OperatorConfigurationSpec struct {
	// Deprecated: Use `exports` instead. If both `export` and `exports` are specified, `export` is ignored. The mutating
	// webhook migrates `export` to `exports` if only `export` is specified.
	Export *dash0common.Export `json:"export,omitempty"`

	// The default observability backends to which the operator sends telemetry data. Each export can combine up to
	// three exporters (Dash0, gRPC and HTTP). Telemetry is sent to every exporter of every export. Required unless
	// `selfMonitoring.enabled=false`. Self-monitoring data is only sent to one exporter of the first export, preferring
	// Dash0 over gRPC over HTTP; HTTP with JSON encoding is not supported for self-monitoring data.
	Exports []dash0common.Export `json:"exports,omitempty"`

	// The default connections to the Dash0 API, which the operator uses to manage dashboards, check rules, synthetic
	// checks, views and other Dash0 resources defined as Kubernetes resources. Resources are synchronized to every
	// connection. These settings are independent of `exports`; managing Dash0 resources does not require an export.
	// Collector edge settings and Signal Control use the endpoint of the first connection. Monitoring resources can
	// override these settings for their namespace. If omitted, the deprecated `exports[].dash0.apiEndpoint` settings are
	// used.
	//
	// +kubebuilder:validation:Optional
	Dash0Api []dash0common.Dash0ApiConfiguration `json:"dash0Api,omitempty"`

	// Global opt-out for the operator's self-monitoring.
	//
	// +kubebuilder:default={enabled: true}
	SelfMonitoring SelfMonitoring `json:"selfMonitoring,omitempty"`

	// Settings for collecting Kubernetes infrastructure metrics.
	//
	// +kubebuilder:validation:Optional
	KubernetesInfrastructureMetricsCollection KubernetesInfrastructureMetricsCollection `json:"kubernetesInfrastructureMetricsCollection,omitempty"`

	// Settings for collecting the manifests of Kubernetes objects.
	//
	// +kubebuilder:validation:Optional
	KubernetesObjectCollection KubernetesObjectCollection `json:"kubernetesObjectCollection,omitempty"`

	// Deprecated: Use `kubernetesInfrastructureMetricsCollection.enabled` instead.
	//
	// +kubebuilder:validation:Optional
	KubernetesInfrastructureMetricsCollectionEnabled *bool `json:"kubernetesInfrastructureMetricsCollectionEnabled,omitempty"`

	// Settings for collecting pod labels and annotations as resource attributes.
	//
	// +kubebuilder:validation:Optional
	CollectPodLabelsAndAnnotations CollectPodLabelsAndAnnotations `json:"collectPodLabelsAndAnnotations,omitempty"`

	// Settings for collecting namespace labels and annotations as resource attributes.
	//
	// +kubebuilder:validation:Optional
	CollectNamespaceLabelsAndAnnotations CollectNamespaceLabelsAndAnnotations `json:"collectNamespaceLabelsAndAnnotations,omitempty"`

	// Settings for collecting node labels and annotations as resource attributes.
	//
	// +kubebuilder:validation:Optional
	CollectNodeLabelsAndAnnotations CollectNodeLabelsAndAnnotations `json:"collectNodeLabelsAndAnnotations,omitempty"`

	// Settings for discovering scrape targets via Prometheus CRDs (PodMonitor, ServiceMonitor, ScrapeConfig).
	//
	// +kubebuilder:validation:Optional
	PrometheusCrdSupport PrometheusCrdSupport `json:"prometheusCrdSupport,omitempty"`

	// If set, the value is added to all telemetry as the resource attribute k8s.cluster.name.
	//
	// +kubebuilder:validation:Optional
	ClusterName string `json:"clusterName,omitempty"`

	// Optional filters to drop spans, span events, metrics, metric data points, log records or profiles (see transform
	// for modifying telemetry). In contrast to the filters of a monitoring resource, they apply to all telemetry of the
	// cluster, including telemetry without a namespace, like node metrics. Telemetry is dropped if at least one
	// condition of these filters or of the monitoring resource's filters matches. It is a validation error to set
	// filters together with
	// `telemetryCollection.enabled=false`.
	//
	// +kubebuilder:validation:Optional
	Filter *dash0common.Filter `json:"filter,omitempty"`

	// Optional transformations, e.g. to remove span, metric data point or log record attributes (see filter for dropping
	// telemetry). In contrast to the transformations of a monitoring resource, they apply to all telemetry of the
	// cluster, including telemetry without a namespace, like node metrics, and they are applied after those of the
	// monitoring resources. The OTTL statements of each signal type are applied in the given order. Both the basic and
	// the advanced config style of the transform processor are supported, see
	// https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/processor/transformprocessor. It is a
	// validation error to set transformations together with `telemetryCollection.enabled=false`.
	//
	// +kubebuilder:validation:Optional
	Transform *dash0common.Transform `json:"transform,omitempty"`

	// Only used internally, this field must not be specified by users.
	NormalizedTransformSpec *dash0common.NormalizedTransformSpec `json:"__dash0_internal__normalizedTransform,omitempty"`

	// Cluster-wide settings for the instrumentation of workloads. Per-namespace settings are in the monitoring
	// resources.
	//
	// +kubebuilder:default={instrumentationDelivery: auto}
	InstrumentWorkloads InstrumentWorkloads `json:"instrumentWorkloads,omitempty"`

	// An opt-out switch for all telemetry collection, including the deployment of OpenTelemetry collectors.
	//
	// +kubebuilder:default={enabled: true}
	TelemetryCollection TelemetryCollection `json:"telemetryCollection,omitempty"`

	// Settings for automatically monitoring namespaces.
	//
	// +kubebuilder:default={enabled: false, labelSelector: "dash0.com/enable!=false"}
	AutoMonitorNamespaces AutoMonitorNamespaces `json:"autoMonitorNamespaces,omitempty"`

	// MonitoringTemplate describes the Dash0Monitoring resources that will be created for namespaces in case
	// automatic namespace monitoring is enabled.
	//
	// +kubebuilder:validation:Optional
	MonitoringTemplate *MonitoringTemplate `json:"monitoringTemplate,omitempty"`

	// Profiling describes the profiling configuration for the operator.
	//
	// +kubebuilder:validation:Optional
	Profiling *Profiling `json:"profiling,omitempty"`

	// Settings for the kubectl connector.
	//
	// +kubebuilder:validation:Optional
	KubectlConnector KubectlConnector `json:"kubectlConnector,omitempty"`

	// The schema of agent0Connector deliberately does not repeat the fields of kubectlConnector: the CRD is at the size
	// limit a client-side kubectl apply can handle, and the validating webhook rejects values of the wrong type.
	// spec.kubectlConnector takes precedence when both are set.

	// Deprecated: use spec.kubectlConnector.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	// +kubebuilder:pruning:PreserveUnknownFields
	Agent0Connector KubectlConnector `json:"agent0Connector,omitempty"`

	// Settings for the synthetics-worker.
	//
	// +kubebuilder:validation:Optional
	SyntheticsWorker SyntheticsWorker `json:"syntheticsWorker,omitempty"`

	// Settings for the workloads the operator manages. Every setting in this section is optional. A setting that is
	// absent keeps the value provided via the Helm chart. A setting that is present replaces the Helm value, and the
	// fields it leaves out take their defaults, not the values provided via Helm: resources are merged with the default
	// resources per resource, probes with the default probes per field, and the required and the preferred node affinity
	// each replace their default. An empty object
	// (e.g. containerResources: {}, probes: {}, nodeAffinity: {}) therefore means the defaults, and an empty mTls
	// disables mTLS. Empty labels, annotations, podLabels, podAnnotations, tolerations and sysctls and an empty
	// priorityClassName count as absent. A setting that Kubernetes would reject in the pod template of the workload, and
	// an invalid GOMEMLIMIT, are rejected. A setting that replaces a custom Helm value with a different one is reported
	// as a warning in the operator log, and as an admission warning when spec.components is created or changed.
	//
	// +kubebuilder:validation:Optional
	Components *OperatorConfigurationComponents `json:"components,omitempty"`
}

// SelfMonitoring describes how the operator will report telemetry about its working to the backend.
type SelfMonitoring struct {
	// Whether the operator collects self-monitoring telemetry and sends it to the configured backend. Defaults to
	// `true`.
	//
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled"`
}

type KubernetesInfrastructureMetricsCollection struct {
	// Whether to collect Kubernetes infrastructure metrics. Defaults to `true`, or to `false` if
	// `telemetryCollection.enabled=false`, in which case setting it to `true` is a validation error.
	//
	// +kubebuilder:validation:Optional
	Enabled *bool `json:"enabled,omitempty"`
}

type PrometheusCrdSupport struct {
	// Whether to discover scrape targets via Prometheus CRDs (PodMonitor, ServiceMonitor, ScrapeConfig) by deploying the
	// OpenTelemetry target-allocator. Defaults to `false`. It is a validation error to set it to `true` together with
	// `telemetryCollection.enabled=false`.
	//
	// +kubebuilder:validation:Optional
	Enabled *bool `json:"enabled,omitempty"`
}

// KubectlConnector contains settings for the kubectl connector, the component that runs read-only kubectl commands in
// the cluster on demand, for Agent0 and for reading the YAML of Kubernetes resources in the Dash0 UI.
type KubectlConnector struct {
	// An opt-out switch for the kubectl connector deployment. Optional. `false` prevents the operator from deploying
	// it even when it is enabled via the Helm chart. `true` is a validation error when it is disabled via the Helm
	// chart. Not supported when the Helm chart manages this resource (operator.dash0Export.enabled=true).
	//
	// +kubebuilder:validation:Optional
	Enabled *bool `json:"enabled,omitempty"`
}

// IsEnabled reports whether the operator deploys the kubectl connector. The parameter enabledViaHelm is the value of
// the Helm value operator.kubectlConnector.enabled (or its deprecated predecessor operator.agent0Connector.enabled),
// which the operator holds for the lifetime of the process. The kubectl connector requires that Helm value; this
// resource can only opt out of it, which is why an unset Enabled flag follows the Helm value.
func (a KubectlConnector) IsEnabled(enabledViaHelm bool) bool {
	return enabledViaHelm && pointers.ReadBoolPointerWithDefault(a.Enabled, true)
}

// EffectiveKubectlConnector returns the kubectl connector settings that take effect: spec.kubectlConnector if its
// enabled flag is set, otherwise the deprecated spec.agent0Connector, which the operator reads as a fallback so that an
// opt-out in an existing resource survives the rename.
func (s *Dash0OperatorConfigurationSpec) EffectiveKubectlConnector() KubectlConnector {
	if s.KubectlConnector.Enabled == nil && s.Agent0Connector.Enabled != nil {
		return s.Agent0Connector
	}
	return s.KubectlConnector
}

// KubectlConnectorRenameDocsUrl is the documentation of the rename of the agent0Connector fields to kubectlConnector.
const KubectlConnectorRenameDocsUrl = "https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/" +
	"docs/kubectl-connector.md#renamed-helm-values-and-operator-configuration-fields"

// DeprecatedKubectlConnectorFields returns the paths of the deprecated agent0Connector fields that this resource
// sets: spec.agent0Connector if it sets an enabled flag, and spec.components.agent0Connector if it is present.
func (s *Dash0OperatorConfigurationSpec) DeprecatedKubectlConnectorFields() []string {
	var fields []string
	if s.Agent0Connector.Enabled != nil {
		fields = append(fields, "spec.agent0Connector")
	}
	if s.Components != nil && s.Components.Agent0Connector != nil {
		fields = append(fields, "spec.components.agent0Connector")
	}
	return fields
}

// DeprecatedKubectlConnectorFieldMessage explains that the given deprecated field (one of the paths returned by
// DeprecatedKubectlConnectorFields) has been renamed, and names the field to use instead.
func DeprecatedKubectlConnectorFieldMessage(deprecatedField string) string {
	replacement := strings.Replace(deprecatedField, "agent0Connector", "kubectlConnector", 1)
	return fmt.Sprintf(
		"The field %s of the Dash0 operator configuration resource is deprecated, it has been renamed to %s. The old "+
			"name still works for now, and when a setting is provided under both names, the value from %s takes "+
			"precedence. Please move your settings to %s and remove %s. See %s.",
		deprecatedField, replacement, replacement, replacement, deprecatedField, KubectlConnectorRenameDocsUrl,
	)
}

// SyntheticsWorker contains settings for the synthetics-worker feature, the private-location runner that dials
// outbound to Dash0 and executes synthetic checks. A cluster can shard checks across multiple Dash0 private
// locations by configuring multiple Instances, each running as its own Kubernetes Deployment.
type SyntheticsWorker struct {
	// An opt-out switch: `false` prevents the operator from deploying any synthetics-worker instance, even when the
	// synthetics-worker is enabled via the Helm chart. `true` is rejected when it is disabled via the Helm chart.
	//
	// +kubebuilder:validation:Optional
	Enabled *bool `json:"enabled,omitempty"`

	// The synthetics-worker deployments the operator manages, one per Dash0 private location. At least one instance is
	// required when the synthetics-worker is enabled.
	//
	// +kubebuilder:validation:Optional
	// +listType=map
	// +listMapKey=locationId
	Instances []SyntheticsWorkerInstance `json:"instances,omitempty"`
}

// SyntheticsWorkerInstance describes a single synthetics-worker Deployment, pinned to one Dash0 private location.
type SyntheticsWorkerInstance struct {
	// The private location this instance executes checks for. Unique within spec.syntheticsWorker.instances, and part of
	// the names of this instance's Kubernetes resources.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=40
	LocationID string `json:"locationId"`

	// The Dash0 authorization token for this instance, either as a literal token or as a reference to a Kubernetes
	// secret. Required when the synthetics-worker is enabled.
	//
	// +kubebuilder:validation:Optional
	Authorization *dash0common.Authorization `json:"authorization,omitempty"`

	// The number of pods this instance runs. Defaults to 1.
	//
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=0
	Replicas *int32 `json:"replicas,omitempty"`

	// The compute resource requirements of this instance's container.
	//
	// +kubebuilder:validation:Optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// Constrains which nodes this instance's pods can be scheduled on, e.g. nodes in one region.
	//
	// +kubebuilder:validation:Optional
	NodeAffinity *corev1.NodeAffinity `json:"nodeAffinity,omitempty"`

	// Allow this instance's pods to be scheduled on nodes with matching taints.
	//
	// +kubebuilder:validation:Optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`

	// Requires the Helm value operator.syntheticsWorker.browserChecks.enabled.
	//
	// +kubebuilder:validation:Optional
	BrowserChecks *SyntheticsWorkerBrowserChecks `json:"browserChecks,omitempty"`
}

// SyntheticsWorkerBrowserChecks configures the browser checks of one synthetics-worker instance. An instance with
// browser checks gets the capabilities SETUID, SETGID and KILL, so that the worker can run the browser and every
// concurrent check as a Linux user of its own, and memory-backed volumes for /tmp and /dev/shm.
type SyntheticsWorkerBrowserChecks struct {
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=false
	Enabled *bool `json:"enabled,omitempty"`

	// Concurrent browser checks per pod. Defaults to 2.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=2
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=63
	Slots *int32 `json:"slots,omitempty"`
}

// RunsBrowserChecks reports whether the instance runs browser checks.
func (i SyntheticsWorkerInstance) RunsBrowserChecks() bool {
	return i.BrowserChecks != nil && pointers.ReadBoolPointerWithDefault(i.BrowserChecks.Enabled, false)
}

// BrowserSlots returns how many browser checks one pod of the instance runs at the same time. The value is only
// meaningful when RunsBrowserChecks is true.
func (i SyntheticsWorkerInstance) BrowserSlots() int32 {
	if i.BrowserChecks == nil {
		return defaultBrowserSlots
	}
	return ptr.Deref(i.BrowserChecks.Slots, defaultBrowserSlots)
}

// defaultBrowserSlots matches the kubebuilder default of SyntheticsWorkerBrowserChecks.Slots, and the default of the
// synthetics-worker itself.
const defaultBrowserSlots int32 = 2

// IsEnabled reports whether the operator deploys the synthetics-worker. The parameter enabledViaHelm is the value of
// the Helm value operator.syntheticsWorker.enabled, which the operator holds for the lifetime of the process. The
// synthetics-worker requires that Helm value; this resource can only opt out of it, which is why an unset Enabled
// flag follows the Helm value.
func (s SyntheticsWorker) IsEnabled(enabledViaHelm bool) bool {
	return enabledViaHelm && pointers.ReadBoolPointerWithDefault(s.Enabled, true)
}

// InstrumentationDelivery selects how the Dash0 instrumentation files (the OpenTelemetry injector and the
// auto-instrumentation agents) are made available to instrumented workload containers.
//
// +kubebuilder:validation:Enum=auto;image-volume;init-container
type InstrumentationDelivery string

const (
	// InstrumentationDeliveryAuto lets the operator decide which delivery mechanism to use, based on the Kubernetes
	// version. If the Kubernetes API server version and the kubelet version of every node are 1.36 or later, the
	// operator uses image volumes; otherwise it falls back to the init container approach. On GKE Autopilot, the
	// GKE version of the Kubernetes API server and of every node also needs to be 1.37.2-gke.1042000 or later.
	InstrumentationDeliveryAuto InstrumentationDelivery = "auto"

	// InstrumentationDeliveryImageVolume forces the operator to use the image volume delivery mechanisms on Kubernetes
	// versions 1.31 - 1.35. The setting is ignored if the Kubernetes API server version or the kubelet version of any
	// node is older than 1.31, and on GKE Autopilot if the GKE version of the Kubernetes API server or of any node is
	// older than 1.37.2-gke.1042000.
	InstrumentationDeliveryImageVolume InstrumentationDelivery = "image-volume"

	// InstrumentationDeliveryInitContainer forces the operator to use the init container plus emptyDir volume delivery
	// approach, even on Kubernetes 1.36 or newer.
	InstrumentationDeliveryInitContainer InstrumentationDelivery = "init-container"
)

// InstrumentWorkloads contains cluster-wide settings that govern how the operator instruments workloads.
type InstrumentWorkloads struct {
	// How the Dash0 instrumentation files are made available to instrumented workload containers:
	//   - "auto" (default): use image volumes if the Kubernetes API server and the kubelets of all nodes are 1.36 or
	//     later, otherwise use an init container. The operator inspects the nodes once at startup and uses an init
	//     container until then. Nodes joining the cluster later are not taken into account.
	//   - "image-volume": always use an image volume sourced from the Dash0 instrumentation image. If the operator has
	//     detected that the API server or the kubelet of a node is older than 1.31, it logs a warning and falls back to
	//     an init container. That fallback does not cover workloads instrumented before the nodes have been inspected,
	//     nor nodes that join later. Kubernetes 1.34 and earlier need the image volume feature gate enabled at cluster
	//     creation time.
	//   - "init-container": always use an init container plus emptyDir volume.
	// Changing this setting does not re-instrument existing workloads. It applies to workloads that are deployed or
	// updated afterwards.
	//
	// +kubebuilder:default=auto
	InstrumentationDelivery InstrumentationDelivery `json:"instrumentationDelivery,omitempty"`
}

type CollectPodLabelsAndAnnotations struct {
	// Opt-out for collecting pod labels and annotations as resource attributes. Defaults to `true`, or to `false` if
	// `telemetryCollection.enabled=false`, in which case setting it to `true` is a validation error.
	//
	// +kubebuilder:validation:Optional
	Enabled *bool `json:"enabled,omitempty"`
}

type CollectNamespaceLabelsAndAnnotations struct {
	// Opt-in for collecting namespace labels and annotations as resource attributes. Defaults to `false`. It is a
	// validation error to set it to `true` together with `telemetryCollection.enabled=false`.
	//
	// +kubebuilder:validation:Optional
	Enabled *bool `json:"enabled,omitempty"`
}

type CollectNodeLabelsAndAnnotations struct {
	// Opt-in for collecting node labels and annotations as resource attributes. Defaults to `false`. It is a validation
	// error to set it to `true` together with `telemetryCollection.enabled=false`.
	//
	// +kubebuilder:validation:Optional
	Enabled *bool `json:"enabled,omitempty"`
}

type KubernetesObjectCollection struct {
	// Cluster-wide opt-in for collecting Kubernetes object manifests. Defaults to `false`. If enabled, the operator
	// collects them in every namespace whose Dash0Monitoring resource has `kubernetesObjectCollection.enabled=true`,
	// as well as the manifests of nodes and persistent volumes. It is a validation error to set it to `true` together
	// with `telemetryCollection.enabled=false`.
	//
	// +kubebuilder:validation:Optional
	Enabled *bool `json:"enabled,omitempty"`

	// Opt-out for collecting the manifests of nodes, persistent volumes and cluster-scoped custom resources. Defaults to
	// `true`. They are only collected if `kubernetesObjectCollection.enabled` is `true` and at least one Dash0Monitoring
	// resource has opted into Kubernetes object collection.
	//
	// +kubebuilder:validation:Optional
	CollectClusterScopedObjects *bool `json:"collectClusterScopedObjects,omitempty"`

	// Opt-in for collecting config map data, see the docs before enabling it. Defaults to `false`.
	//
	// +kubebuilder:validation:Optional
	CollectConfigMapData *bool `json:"collectConfigMapData,omitempty"`

	// Custom resource kinds to collect in addition to the built-in kinds.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MaxItems=100
	// +listType=map
	// +listMapKey=group
	// +listMapKey=resource
	CustomResources []KubernetesObjectCollectionCustomResource `json:"customResources,omitempty"`
}

// KubernetesObjectCollectionCustomResource is a custom resource kind to collect.
type KubernetesObjectCollectionCustomResource struct {
	// The API group, for example `cert-manager.io`.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Group string `json:"group"`

	// The plural resource name, for example `certificates`.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Resource string `json:"resource"`

	// Opt-in for collecting updates of objects. Defaults to `false`.
	//
	// +kubebuilder:validation:Optional
	IncludeUpdates *bool `json:"includeUpdates,omitempty"`
}

type TelemetryCollection struct {
	// If disabled, the operator does not collect any telemetry and does not deploy OpenTelemetry collectors, e.g. to only
	// manage dashboards and check rules. Defaults to `true`. The operator's self-monitoring is controlled separately
	// via selfMonitoring.enabled.
	//
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled"`
}

type AutoMonitorNamespaces struct {

	// Whether the operator automatically adds a Dash0Monitoring resource to all existing namespaces at startup and to
	// new namespaces when they are created, based on spec.monitoringTemplate. Namespaces can opt out via
	// spec.autoMonitorNamespaces.labelSelector. Defaults to `false`.
	//
	// +kubebuilder:default=false
	Enabled *bool `json:"enabled"`

	// A label selector for the namespaces that are monitored automatically. It is only used if
	// spec.autoMonitorNamespaces.enabled is true. The default "dash0.com/enable!=false" matches all namespaces except
	// those with the label dash0.com/enable=false.
	//
	// +kubebuilder:default=dash0.com/enable!=false
	LabelSelector string `json:"labelSelector,omitempty"`
}

func (a AutoMonitorNamespaces) IsEnabled() bool {
	return pointers.ReadBoolPointerWithDefault(a.Enabled, false)
}

// MonitoringTemplate describes the Dash0Monitoring resources that will be created for namespaces in case
// automatic namespace monitoring is enabled.
type MonitoringTemplate struct {
	// +kubebuilder:pruning:PreserveUnknownFields
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Specification of the desired settings for monitoring namespaces, i.e., the details of monitoring Kubernetes
	// namespaces with Dash0
	// +kubebuilder:validation:Optional
	Spec dash0v1beta1.Dash0MonitoringSpec `json:"spec,omitempty"`
}

// Profiling describes whether the operator should configure its OpenTelemetry collectors to accept, process
// and export profiling data. When enabled, the daemonset collector will include additional connectors, routing, and
// pipeline definitions for the profiles signal type.
type Profiling struct {
	// If enabled, the operator will set up the pipelines to receive, process and forward profiling data over OTLP.
	// This setting is optional. If it is not set, profiling is enabled together with `ebpfProfiler.enabled`.
	// +kubebuilder:validation:Optional
	Enabled *bool `json:"enabled,omitempty"`

	// Settings for the node-level eBPF profiler. Enabling it requires telemetry collection to be enabled, and the eBPF
	// profiler to be enabled via Helm. It cannot be combined with `enabled: false`.
	//
	// +kubebuilder:validation:Optional
	EbpfProfiler *EbpfProfiler `json:"ebpfProfiler,omitempty"`
}

// EbpfProfiler configures the node-level eBPF profiler.
type EbpfProfiler struct {
	// Whether to deploy the eBPF profiler. This requires an explicit opt-in and defaults to false.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=false
	Enabled *bool `json:"enabled,omitempty"`

	// Settings for uploading debug information to Dash0 exports. Other export types do not receive debug information.
	//
	// +kubebuilder:validation:Optional
	Debuginfo *EbpfProfilerDebuginfo `json:"debuginfo,omitempty"`

	// Tracers to enable. When omitted or empty, defaults to python, hotspot, php, ruby, perl, v8, dotnet, beam, luajit,
	// labels and cuda. An explicit list replaces these defaults. Native tracing is always enabled. Go frames use native
	// tracing, not in-agent Go symbolization. The labels tracer enables Go goroutine labels and native custom labels.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:items:Enum=all;native;python;hotspot;php;ruby;perl;v8;dotnet;cuda;labels;beam;luajit
	// +kubebuilder:validation:MaxItems=13
	Tracers []string `json:"tracers,omitempty"`

	// PID namespace translation mode. When omitted, the agent defaults to none. Use auto for nested PID namespaces,
	// such as kind: it uses recursive translation when supported, otherwise exact. Exact collects processes in the
	// agent's PID namespace; recursive also collects descendants and requires kernel BTF.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Enum=none;auto;exact;recursive
	PIDNamespaceTranslationMode string `json:"pidNamespaceTranslationMode,omitempty"`

	// CPU sampling frequency in samples per second. Defaults to 19.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=19
	// +kubebuilder:validation:Minimum=1
	CPUSamplingFrequency *int32 `json:"cpuSamplingFrequency,omitempty"`

	// The probability of recording an off-CPU event, from 0 to 1. Defaults to 0, which disables off-CPU profiling.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=0
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1
	OffCPUThreshold *float64 `json:"offCPUThreshold,omitempty"`

	// Settings for probabilistic CPU profiling. When omitted, CPU sampling is always active. Off-CPU sampling is not
	// affected by probabilistic toggling.
	//
	// +kubebuilder:validation:Optional
	ProbabilisticSampling *ProbabilisticSampling `json:"probabilisticSampling,omitempty"`

	// Whether to collect error frames. Defaults to false.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=false
	EnableErrorFrames *bool `json:"enableErrorFrames,omitempty"`

	// Records heap profiles of Go processes ended by the OOM killer.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=false
	EnableOOMProfiling *bool `json:"enableOOMProfiling,omitempty"`

	// Scaling factor for eBPF map sizes. Each increment doubles the map size. Defaults to 0.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=0
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=8
	MapScaleFactor *int32 `json:"mapScaleFactor,omitempty"`

	// The profiler's log level. When omitted, the profiler uses its default log level.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Enum=error;warn;info;debug
	LogLevel string `json:"logLevel,omitempty"`
}

// EbpfProfilerDebuginfo configures uploads of debug information from the eBPF profiler.
type EbpfProfilerDebuginfo struct {
	// Whether to upload debug information to each configured Dash0 export. Defaults to true. Uploads are only active
	// when the eBPF profiler, profiling and telemetry collection are enabled.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=true
	UploadEnabled *bool `json:"uploadEnabled,omitempty"`

	// Maximum number of concurrent uploads. Defaults to 25.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=25
	// +kubebuilder:validation:Minimum=1
	MaxConcurrentUploads *int32 `json:"maxConcurrentUploads,omitempty"`

	// Maximum number of queued uploads. Defaults to 4096.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=4096
	// +kubebuilder:validation:Minimum=1
	QueueSize *int32 `json:"queueSize,omitempty"`
}

// ProbabilisticSampling configures the intervals during which CPU sampling is active. It does not affect off-CPU
// sampling.
type ProbabilisticSampling struct {
	// Duration of each interval for which CPU sampling is enabled or disabled. Defaults to 1m, must be between 1m and 5m.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default="1m"
	// +kubebuilder:validation:XValidation:rule="duration(self) >= duration('1m') && duration(self) <= duration('5m')",message="interval must be between 1m and 5m"
	Interval metav1.Duration `json:"interval,omitempty"`

	// Integer threshold for probabilistic CPU profiling, from 1 to 100. At each interval, sampling is active when a
	// random integer from 0 to 99 is less than this threshold. Defaults to 100, which keeps CPU sampling always active.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:default=100
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	Threshold *int32 `json:"threshold,omitempty"`
}

// Dash0OperatorConfigurationStatus defines the observed state of the Dash0 operator configuration resource.
type Dash0OperatorConfigurationStatus struct {
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type" protobuf:"bytes,1,rep,name=conditions"`

	// The spec.autoMonitorNamespaces.labelSelector of the last reconciliation by the auto-namespace-monitoring
	// controller. If it differs from the current one, the namespace watch is recreated.
	//
	// +kubebuilder:validation:Optional
	PreviousAutoMonitorNamespacesLabelSelector string `json:"previousAutoMonitorNamespacesLabelSelector,omitempty"`

	// The effective monitoring template of the last reconciliation.
	//
	// +kubebuilder:validation:Optional
	PreviousMonitoringTemplate *MonitoringTemplate `json:"previousMonitoringTemplate,omitempty"`

	// Whether the operator has deployed the kubectl connector, and why not if it hasn't (a disabled one reports
	// deployed=false and reason=Disabled). Absent until the first reconciliation, which only happens when it is enabled
	// via the Helm value operator.kubectlConnector.enabled.
	//
	// +kubebuilder:validation:Optional
	KubectlConnector *KubectlConnectorStatus `json:"kubectlConnector,omitempty"`

	// The schema of agent0Connector deliberately does not repeat the fields of kubectlConnector, see
	// Dash0OperatorConfigurationSpec#Agent0Connector. The operator writes both fields with the same content.

	// Deprecated: use status.kubectlConnector.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	// +kubebuilder:pruning:PreserveUnknownFields
	Agent0Connector *KubectlConnectorStatus `json:"agent0Connector,omitempty"`

	// Whether the operator has deployed the synthetics-worker, and why not if it hasn't. A disabled synthetics-worker
	// has deployed=false and reason=Disabled. Absent until the operator reconciles the synthetics-worker for the first
	// time, which it only does when it is enabled via the Helm value operator.syntheticsWorker.enabled.
	//
	// +kubebuilder:validation:Optional
	SyntheticsWorker *SyntheticsWorkerStatus `json:"syntheticsWorker,omitempty"`
}

func (d *Dash0OperatorConfiguration) IsMarkedForDeletion() bool {
	deletionTimestamp := d.GetDeletionTimestamp()
	return deletionTimestamp != nil && !deletionTimestamp.IsZero()
}

func (d *Dash0OperatorConfiguration) IsAvailable() bool {
	if condition := d.getCondition(dash0common.ConditionTypeAvailable); condition != nil {
		return condition.Status == metav1.ConditionTrue
	}
	return false
}

func (d *Dash0OperatorConfiguration) IsDegraded() bool {
	if condition := d.getCondition(dash0common.ConditionTypeDegraded); condition != nil {
		return condition.Status == metav1.ConditionTrue
	}
	return false
}

func (d *Dash0OperatorConfiguration) getCondition(conditionType dash0common.ConditionType) *metav1.Condition {
	for _, c := range d.Status.Conditions {
		if c.Type == string(conditionType) {
			return &c

		}
	}
	return nil
}

func (d *Dash0OperatorConfiguration) SetAvailableConditionToUnknown() {
	meta.SetStatusCondition(
		&d.Status.Conditions,
		metav1.Condition{
			Type:    string(dash0common.ConditionTypeAvailable),
			Status:  metav1.ConditionUnknown,
			Reason:  "ReconcileStarted",
			Message: "Dash0 has started resource reconciliation for the cluster-wide operator configuration.",
		},
	)
	meta.SetStatusCondition(
		&d.Status.Conditions,
		metav1.Condition{
			Type:    string(dash0common.ConditionTypeDegraded),
			Status:  metav1.ConditionTrue,
			Reason:  "ReconcileStarted",
			Message: "Dash0 operator configuration resource reconciliation is in progress.",
		},
	)
}

func (d *Dash0OperatorConfiguration) EnsureResourceIsMarkedAsAvailable() {
	// If the available status is already true, the status condition is not updated, except for Reason, Message and
	// ObservedGeneration timestamp. In particular, LastTransitionTime is not updated. Thus, this operation is
	// effectively idempotent.
	meta.SetStatusCondition(
		&d.Status.Conditions,
		metav1.Condition{
			Type:    string(dash0common.ConditionTypeAvailable),
			Status:  metav1.ConditionTrue,
			Reason:  "ReconcileFinished",
			Message: "Dash0 operator configuration is available in this cluster now.",
		},
	)
	meta.RemoveStatusCondition(&d.Status.Conditions, string(dash0common.ConditionTypeDegraded))
}

func (d *Dash0OperatorConfiguration) EnsureResourceIsMarkedAsAboutToBeDeleted() {
	d.EnsureResourceIsMarkedAsDegraded(
		"Dash0OperatorConfigurationResourceHasBeenRemoved",
		"Dash0 operator configuration is inactive in this cluster now.",
	)
}

func (d *Dash0OperatorConfiguration) EnsureResourceIsMarkedAsDegraded(
	reason string,
	message string,
) {
	// If the available status is already false, the status condition is not updated, except for Reason, Message and
	// ObservedGeneration timestamp. In particular, LastTransitionTime is not updated. Thus, this operation is
	// effectively idempotent.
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

// EffectiveExports returns Exports if set, otherwise wraps the deprecated Export field into a single-element slice.
// This ensures code that reads exports works for resources that have not yet been migrated by the mutating webhook.
func (d *Dash0OperatorConfiguration) EffectiveExports() []dash0common.Export {
	if len(d.Spec.Exports) > 0 {
		return d.Spec.Exports
	}
	//nolint:staticcheck
	if d.Spec.Export != nil {
		//nolint:staticcheck
		return []dash0common.Export{*d.Spec.Export}
	}
	return nil
}

func (d *Dash0OperatorConfiguration) HasExportsConfigured() bool {
	return d != nil && len(d.EffectiveExports()) > 0
}

func (d *Dash0OperatorConfiguration) ExportsCount() int {
	if !d.HasExportsConfigured() {
		return 0
	} else {
		return dash0common.CountExports(d.EffectiveExports())
	}
}

func (d *Dash0OperatorConfiguration) HasDash0ExportConfigured() bool {
	return len(d.GetDash0Exports()) > 0
}

func (d *Dash0OperatorConfiguration) GetFirstDash0Export() *dash0common.Export {
	exports := d.EffectiveExports()
	for i := range exports {
		if exports[i].HasDash0ExportConfigured() {
			return &exports[i]
		}
	}
	return nil
}

func (d *Dash0OperatorConfiguration) GetDash0Exports() []dash0common.Dash0Configuration {
	var dash0Configs []dash0common.Dash0Configuration
	exports := d.EffectiveExports()
	for i := range exports {
		if exports[i].HasDash0ExportConfigured() {
			dash0Configs = append(dash0Configs, *exports[i].Dash0)
		}
	}
	return dash0Configs
}

// HasDash0ApiAccessConfigured returns true if the operator configuration resource has at least one Dash0 API
// connection, either via dash0Api or via the deprecated apiEndpoint field of a Dash0 export.
func (d *Dash0OperatorConfiguration) HasDash0ApiAccessConfigured() bool {
	return len(d.EffectiveDash0ApiConfigurations()) > 0
}

// EffectiveDash0ApiConfigurations returns the Dash0 API connections of the operator configuration resource, see
// dash0common.EffectiveDash0ApiConfigurations.
func (d *Dash0OperatorConfiguration) EffectiveDash0ApiConfigurations() []dash0common.Dash0ApiConfiguration {
	if d == nil {
		return nil
	}
	return dash0common.EffectiveDash0ApiConfigurations(d.Spec.Dash0Api, d.EffectiveExports())
}

func (d *Dash0OperatorConfiguration) GetNaturalLanguageResourceTypeName() string {
	return "Dash0 operator configuration resource"
}

func (d *Dash0OperatorConfiguration) Get() client.Object {
	return d
}

func (d *Dash0OperatorConfiguration) GetName() string {
	return d.Name
}

func (d *Dash0OperatorConfiguration) GetUID() types.UID {
	return d.UID
}

func (d *Dash0OperatorConfiguration) GetCreationTimestamp() metav1.Time {
	return d.CreationTimestamp
}

func (d *Dash0OperatorConfiguration) GetReceiver() client.Object {
	return &Dash0OperatorConfiguration{}
}

func (d *Dash0OperatorConfiguration) GetListReceiver() client.ObjectList {
	return &Dash0OperatorConfigurationList{}
}

func (d *Dash0OperatorConfiguration) IsClusterResource() bool {
	return true
}

func (d *Dash0OperatorConfiguration) RequestToName(ctrl.Request) string {
	return d.Name
}

func (d *Dash0OperatorConfiguration) All(list client.ObjectList) []dash0operator.Dash0Resource {
	items := list.(*Dash0OperatorConfigurationList).Items
	result := make([]dash0operator.Dash0Resource, len(items))
	for i := range items {
		result[i] = &items[i]
	}
	return result
}

func (d *Dash0OperatorConfiguration) Items(list client.ObjectList) []client.Object {
	items := list.(*Dash0OperatorConfigurationList).Items
	result := make([]client.Object, len(items))
	for i := range items {
		result[i] = &items[i]
	}
	return result
}

func (d *Dash0OperatorConfiguration) At(list client.ObjectList, index int) dash0operator.Dash0Resource {
	return &list.(*Dash0OperatorConfigurationList).Items[index]
}

func (d *Dash0OperatorConfiguration) LogResourceAsEvent(logger logd.Logger) {
	redactedOperatorConfiguration := d.cloneAndRedact()
	if operatorConfigurationResourceMarshalled, err := json.Marshal(redactedOperatorConfiguration); err != nil {
		logger.Error(err, "cannot marshal Dash0OperatorConfiguration resource for dash0.operator_configuration event")
	} else {
		logger.Info(
			// per https://opentelemetry.io/docs/specs/semconv/general/events, events should not use the log body
			"",
			"otel.event.name", "dash0.operator_configuration_resource",
			"dash0.monitoring.operator_configuration_resource.snapshot", string(operatorConfigurationResourceMarshalled),
			"dash0.monitoring.operator_configuration_resource.namespace", d.GetNamespace(),
			"dash0.monitoring.operator_configuration_resource.name", d.GetName(),
		)
	}
}

func (d *Dash0OperatorConfiguration) cloneAndRedact() Dash0OperatorConfiguration {
	redactedResource := Dash0OperatorConfiguration{}
	d.DeepCopyInto(&redactedResource)
	redactedResource.ManagedFields = nil
	// This annotation embeds a verbatim copy of the spec (including the plaintext token) that Export.Redact() cannot reach.
	delete(redactedResource.Annotations, "kubectl.kubernetes.io/last-applied-configuration")
	for _, export := range redactedResource.EffectiveExports() {
		export.Redact()
	}
	for i := range redactedResource.Spec.Dash0Api {
		redactedResource.Spec.Dash0Api[i].Authorization.Redact()
	}
	for _, instance := range redactedResource.Spec.SyntheticsWorker.Instances {
		if instance.Authorization != nil {
			instance.Authorization.Redact()
		}
	}
	return redactedResource
}

// KubectlConnectorStatus reports whether the operator has deployed the kubectl connector, that is, whether it has
// successfully created or updated the kubectl connector's service account, cluster role, cluster role binding and
// deployment. It does not report whether the kubectl connector's pod is up: a successful deployment can still fail to
// start, which the deployment resource itself reports.
//
// This is deliberately not a status condition: the kubectl connector is an optional feature, and an issue with it
// neither makes the operator configuration resource unavailable nor degraded.
type KubectlConnectorStatus struct {
	// Deployed reports whether the operator created or updated the kubectl connector resources the last time it tried.
	Deployed bool `json:"deployed"`

	// Reason is a programmatic identifier for the last negative outcome, e.g. "InvalidClusterRoleRules".
	//
	// +kubebuilder:validation:Optional
	Reason string `json:"reason,omitempty"`

	// Message describes the last outcome in a human-readable form.
	//
	// +kubebuilder:validation:Optional
	Message string `json:"message,omitempty"`

	// LastTransitionTime is the time at which Deployed last changed.
	//
	// +kubebuilder:validation:Optional
	LastTransitionTime metav1.Time `json:"lastTransitionTime,omitempty"`
}

// SetKubectlConnectorStatus records the outcome of the last attempt to create or update the kubectl connector
// resources, in status.kubectlConnector and, for tooling that has not been updated yet, in the deprecated
// status.agent0Connector. It reports whether the recorded state changed, so that the caller only queues a Kubernetes
// event on a transition instead of on every reconciliation. A status that an older operator version has written to
// status.agent0Connector counts as the previous state when status.kubectlConnector is absent, so that upgrading the
// operator does not look like a transition.
//
// A change is the value of Deployed flipping, the status appearing for the first time, or the reason changing while
// the kubectl connector is not deployed - an operator who fixes one misconfiguration and runs into the next one has to
// learn about the second one as well. LastTransitionTime only advances when Deployed flips, mirroring the semantics of
// a status condition.
func (d *Dash0OperatorConfiguration) SetKubectlConnectorStatus(deployed bool, reason string, message string) bool {
	previous := d.Status.KubectlConnector
	if previous == nil {
		previous = d.Status.Agent0Connector
	}
	changed := previous == nil ||
		previous.Deployed != deployed ||
		(!deployed && previous.Reason != reason)

	lastTransitionTime := metav1.Now()
	if previous != nil && previous.Deployed == deployed {
		lastTransitionTime = previous.LastTransitionTime
	}
	d.Status.KubectlConnector = &KubectlConnectorStatus{
		Deployed:           deployed,
		Reason:             reason,
		Message:            message,
		LastTransitionTime: lastTransitionTime,
	}
	d.Status.Agent0Connector = d.Status.KubectlConnector.DeepCopy()
	return changed
}

// KubectlConnectorStatusNeedsMirroring reports whether status.kubectlConnector and the deprecated
// status.agent0Connector are not both set, which is the case for a status that an older operator version has written.
func (s *Dash0OperatorConfigurationStatus) KubectlConnectorStatusNeedsMirroring() bool {
	return s.KubectlConnector == nil || s.Agent0Connector == nil
}

// SyntheticsWorkerStatus reports the aggregate and per-instance state of the synthetics-worker feature: whether the
// operator has deployed each instance, and whether its replicas are ready (connected to Dash0). It does not cover a
// cluster that is unreachable entirely; see dash0.synthetic_check.private_location.connected_workers for that.
// Deliberately not a status condition: the feature is optional, an issue with it does not make the resource degraded.
type SyntheticsWorkerStatus struct {
	// Deployed reports whether every configured instance was successfully created or updated the last time the
	// operator tried. It is false if the feature is disabled, or if any single instance failed.
	Deployed bool `json:"deployed"`

	// Reason is a programmatic identifier for the last negative outcome, e.g. "NoAuthorizationToken". When multiple
	// instances fail for different reasons, this reports "PartiallyDeployed"; see Instances for the per-instance
	// reasons.
	//
	// +kubebuilder:validation:Optional
	Reason string `json:"reason,omitempty"`

	// Message describes the last outcome in a human-readable form.
	//
	// +kubebuilder:validation:Optional
	Message string `json:"message,omitempty"`

	// LastTransitionTime is the time at which Deployed last changed.
	//
	// +kubebuilder:validation:Optional
	LastTransitionTime metav1.Time `json:"lastTransitionTime,omitempty"`

	// Ready reports whether every configured instance has every desired replica ready. False if there are no
	// instances or any single instance is not fully ready; see Instances for the per-instance state.
	Ready bool `json:"ready"`

	// ReadyReason is a programmatic identifier for the aggregate readiness outcome, e.g. "PartiallyReady". As with
	// Deployed/Reason, "PartiallyReady" means the not-ready instances disagree on why, not that some are ready; see
	// Instances for the per-instance reasons.
	//
	// +kubebuilder:validation:Optional
	ReadyReason string `json:"readyReason,omitempty"`

	// Instances reports the individual outcome for each configured synthetics-worker instance.
	//
	// +kubebuilder:validation:Optional
	// +listType=map
	// +listMapKey=locationId
	Instances []SyntheticsWorkerInstanceStatus `json:"instances,omitempty"`
}

// SyntheticsWorkerInstanceStatus reports whether the operator has deployed one synthetics-worker instance and
// whether its replicas are ready.
type SyntheticsWorkerInstanceStatus struct {
	// LocationID identifies the instance this status refers to, matching spec.syntheticsWorker.instances[].locationId.
	LocationID string `json:"locationId"`

	// Deployed reports whether the operator has successfully created or updated this instance's resources the last
	// time it tried.
	Deployed bool `json:"deployed"`

	// Reason is a programmatic identifier for the last negative outcome, e.g. "NoAuthorizationToken".
	//
	// +kubebuilder:validation:Optional
	Reason string `json:"reason,omitempty"`

	// Message describes the last outcome in a human-readable form.
	//
	// +kubebuilder:validation:Optional
	Message string `json:"message,omitempty"`

	// LastTransitionTime is the time at which Deployed last changed for this instance.
	//
	// +kubebuilder:validation:Optional
	LastTransitionTime metav1.Time `json:"lastTransitionTime,omitempty"`

	// ReadyReplicas is the number of ready replicas reported by this instance's Deployment.
	ReadyReplicas int32 `json:"readyReplicas"`

	// DesiredReplicas is the number of replicas configured for this instance's Deployment.
	DesiredReplicas int32 `json:"desiredReplicas"`

	// Ready reports whether every desired replica of this instance is ready, i.e. has an open task-dispatch stream to
	// Dash0.
	Ready bool `json:"ready"`

	// ReadyReason is a programmatic identifier for the readiness outcome: "Ready", "NoReadyReplicas" or
	// "PartiallyReady".
	//
	// +kubebuilder:validation:Optional
	ReadyReason string `json:"readyReason,omitempty"`
}

// SetSyntheticsWorkerStatus records the outcome of the last attempt to create or update every synthetics-worker
// instance. It reports whether anything in the recorded status changed (including e.g. readyReplicas alone), so the
// resource is only written to the API server when there is something new to persist. The aggregate Deployed is true
// only if every instance deployed; LastTransitionTime only advances when Deployed flips, condition-style.
func (d *Dash0OperatorConfiguration) SetSyntheticsWorkerStatus(instances []SyntheticsWorkerInstanceStatus) bool {
	previous := d.Status.SyntheticsWorker

	now := metav1.Now()
	previousByLocationID := map[string]SyntheticsWorkerInstanceStatus{}
	if previous != nil {
		for _, instance := range previous.Instances {
			previousByLocationID[instance.LocationID] = instance
		}
	}

	for i, instance := range instances {
		instances[i] = mergeSyntheticsWorkerInstanceStatus(previousByLocationID, now, instance)
	}

	aggregateDeployed, aggregateReason, aggregateMessage := aggregateSyntheticsWorkerDeployment(instances)
	aggregateReady, aggregateReadyReason := aggregateSyntheticsWorkerReadiness(instances)

	previousDeployed := previous != nil && previous.Deployed
	lastTransitionTime := now
	if previous != nil && previousDeployed == aggregateDeployed {
		lastTransitionTime = previous.LastTransitionTime
	}
	newStatus := &SyntheticsWorkerStatus{
		Deployed:           aggregateDeployed,
		Reason:             aggregateReason,
		Message:            aggregateMessage,
		LastTransitionTime: lastTransitionTime,
		Ready:              aggregateReady,
		ReadyReason:        aggregateReadyReason,
		Instances:          instances,
	}
	changed := !reflect.DeepEqual(previous, newStatus)
	d.Status.SyntheticsWorker = newStatus
	return changed
}

// mergeSyntheticsWorkerInstanceStatus carries LastTransitionTime forward from the previous status of the same
// instance (matched by LocationID), unless Deployed just flipped.
func mergeSyntheticsWorkerInstanceStatus(
	previousByLocationID map[string]SyntheticsWorkerInstanceStatus,
	now metav1.Time,
	instance SyntheticsWorkerInstanceStatus,
) SyntheticsWorkerInstanceStatus {
	previousInstance, ok := previousByLocationID[instance.LocationID]
	if !ok {
		instance.LastTransitionTime = now
		return instance
	}
	if previousInstance.Deployed == instance.Deployed {
		instance.LastTransitionTime = previousInstance.LastTransitionTime
	}
	return instance
}

// aggregateSyntheticsWorkerOutcome walks instances and reports whether every one of them satisfies ok. Otherwise it
// reports the reason they disagree on, or partialReason/partialMessage when they disagree for different reasons.
func aggregateSyntheticsWorkerOutcome(
	instances []SyntheticsWorkerInstanceStatus,
	ok func(SyntheticsWorkerInstanceStatus) bool,
	reasonOf func(SyntheticsWorkerInstanceStatus) (reason string, message string),
	partialReason string,
	partialMessage string,
) (bool, string, string) {
	reason, message := "", ""
	for _, instance := range instances {
		if ok(instance) {
			continue
		}
		instanceReason, instanceMessage := reasonOf(instance)
		if reason == "" {
			reason, message = instanceReason, instanceMessage
		} else if reason != instanceReason {
			reason, message = partialReason, partialMessage
		}
	}
	return reason == "", reason, message
}

// aggregateSyntheticsWorkerDeployment reports Deployed/Reason/Message for the whole feature: true only if every
// instance deployed, "PartiallyDeployed" if multiple instances failed for different reasons.
func aggregateSyntheticsWorkerDeployment(instances []SyntheticsWorkerInstanceStatus) (bool, string, string) {
	if len(instances) == 0 {
		return false, "NoInstancesConfigured", "The synthetics-worker is enabled but spec.syntheticsWorker.instances is empty."
	}
	if ok, reason, message := aggregateSyntheticsWorkerOutcome(
		instances,
		func(i SyntheticsWorkerInstanceStatus) bool { return i.Deployed },
		func(i SyntheticsWorkerInstanceStatus) (string, string) { return i.Reason, i.Message },
		"PartiallyDeployed",
		"some synthetics-worker instances failed to deploy for different reasons",
	); !ok {
		return false, reason, message
	}
	return true, "Deployed", "The operator has deployed the synthetics-worker."
}

// aggregateSyntheticsWorkerReadiness reports Ready/ReadyReason for the whole feature: true only if every instance is
// ready, "PartiallyReady" if multiple instances are not ready for different reasons.
func aggregateSyntheticsWorkerReadiness(instances []SyntheticsWorkerInstanceStatus) (bool, string) {
	if len(instances) == 0 {
		return false, "NoInstancesConfigured"
	}
	if ok, reason, _ := aggregateSyntheticsWorkerOutcome(
		instances,
		func(i SyntheticsWorkerInstanceStatus) bool { return i.Ready },
		func(i SyntheticsWorkerInstanceStatus) (string, string) { return i.ReadyReason, "" },
		"PartiallyReady",
		"",
	); !ok {
		return false, reason
	}
	return true, "Ready"
}

// SetSyntheticsWorkerDisabledStatus records that the synthetics-worker feature itself is disabled (as opposed to
// enabled but partially or fully failing to deploy, which is reported via SetSyntheticsWorkerStatus). It reports
// whether the recorded state changed, using the same semantics as SetSyntheticsWorkerStatus.
func (d *Dash0OperatorConfiguration) SetSyntheticsWorkerDisabledStatus(reason string, message string) bool {
	previous := d.Status.SyntheticsWorker
	changed := previous == nil || previous.Deployed || previous.Ready || previous.Reason != reason ||
		len(previous.Instances) != 0

	lastTransitionTime := metav1.Now()
	if previous != nil && !previous.Deployed {
		lastTransitionTime = previous.LastTransitionTime
	}
	d.Status.SyntheticsWorker = &SyntheticsWorkerStatus{
		Deployed:           false,
		Reason:             reason,
		Message:            message,
		LastTransitionTime: lastTransitionTime,
		ReadyReason:        reason,
	}
	return changed
}

//+kubebuilder:object:root=true

// Dash0OperatorConfigurationList contains a list of Dash0OperatorConfiguration resources.
type Dash0OperatorConfigurationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Dash0OperatorConfiguration `json:"items"`
}
