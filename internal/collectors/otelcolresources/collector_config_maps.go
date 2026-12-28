// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/targetallocator/taresources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
)

const (
	commonExportErrorPrefix = "cannot assemble the exporters for the configuration:"

	// defaultExporterBatchMinSizeBytes and defaultExporterBatchMaxSizeBytes bound the batches of all exporters, measured
	// in protobuf-encoded bytes. The maximum stays well below the maximum gRPC message size of the Dash0 ingress
	// (64 MiB), which rejects larger messages with a permanent error, so the exporter would drop the whole batch. The
	// batcher splits requests that are larger than the maximum, but drops a single item (log record, span, data point)
	// that is larger than the maximum. The minimum roughly matches a batch of 8192 typical items.
	defaultExporterBatchMinSizeBytes = 2 * mebibyte
	defaultExporterBatchMaxSizeBytes = 32 * mebibyte
	// defaultExporterBatchMinSizeItems is the minimum batch size if batches are sized in items, which is the case when
	// sendBatchSize or sendBatchMaxSize is set.
	defaultExporterBatchMinSizeItems = 8192
	batchSizerBytes                  = "bytes"
	batchSizerItems                  = "items"
	// exporterQueueSoftLimitPercent is the share of the memory_limiter soft limit that the sending queue of each
	// exporter may hold, measured in protobuf-encoded bytes. Decoded telemetry takes up roughly 1.5 to 3.5 times its
	// encoded size on the heap, so a single full queue stays below the soft limit, and one slow or unavailable export
	// destination of one signal cannot take up all the collector's memory. The collector creates one queue per exporter
	// and signal, though: while Dash0 is unavailable, the queues of all signals fill at the same time, and the
	// memory_limiter, not the queue capacity, bounds how much telemetry is buffered. The in-memory queue does not
	// preallocate its capacity.
	exporterQueueSoftLimitPercent = 20
	// defaultExporterQueueSizeMiB is the sending queue capacity of each exporter if the collector container has no
	// memory limit to derive it from.
	defaultExporterQueueSizeMiB = 64
	mebibyte                    = 1024 * 1024
	// nonDash0ExporterMinNumConsumers and nonDash0ExporterMaxNumConsumers bound the number of batches that an exporter
	// to another backend than Dash0 sends concurrently (upstream default: 10), see NonDash0 and nonDash0ExportSettings
	// in exporters.partial.yaml.template. The maximum limits the number of concurrent requests to the backend.
	nonDash0ExporterMinNumConsumers = 20
	nonDash0ExporterMaxNumConsumers = 100
	// fileLogMaxLogSizeQueueDivisor relates the max_log_size of the file_log receivers' container parser to the sending
	// queue capacity, see fileLogMaxLogSizeBytes. The container parser and the file_log receiver each batch up to 100
	// log records, and each appends a complete incoming batch to a batch that is not full yet, so a request of the
	// file_log receiver can hold up to about 200 log records. A recombined log record can exceed max_log_size by one
	// partial line of the container runtime (16 KiB). The sending queue rejects a request that is larger than its
	// capacity, which the file_log receiver retries until it gives up and drops the request, without reading any other
	// log line in the meantime.
	fileLogMaxLogSizeQueueDivisor = 256
	// fileLogMaxLogSizeLowerBound is the smallest max_log_size, which also applies to collectors with very small
	// sending queues.
	fileLogMaxLogSizeLowerBound = 100 * 1024
	// containerRuntimePartialLineSize is the size of the partial lines into which the container runtime splits long log
	// lines.
	containerRuntimePartialLineSize = 16 * 1024
	// fileLogMaxLogSizeUpperBound is the largest max_log_size. The Dash0 backend truncates log bodies larger than 1 MiB.
	// The container parser only emits a log record once it is larger than max_log_size, so the limit is one partial line
	// below 1 MiB: log lines of up to 1 MiB still arrive as one log record, and the parts of longer lines do not exceed
	// 1 MiB.
	fileLogMaxLogSizeUpperBound = mebibyte - containerRuntimePartialLineSize
)

// exporterBatching holds the sending_queue settings that are rendered for every exporter, see the sendingQueue
// template in exporters.partial.yaml.template. The queue is sized in bytes, the batches are sized in bytes or items,
// depending on BatchSizer. MaxSize zero means no upper bound, NumConsumers zero means upstream's default.
type exporterBatching struct {
	QueueSizeBytes uint64
	BatchSizer     string
	MinSize        uint32
	MaxSize        uint32
	NumConsumers   uint32
}

// NonDash0 returns the sending_queue settings for exporters to other backends than Dash0. A batch keeps its share of
// the queue capacity until its export has finished, so more concurrent exports only help as long as the batches in
// flight fit into the queue. For batches sized in bytes, the number of consumers is therefore the number of batches of
// the minimum size that fit into the queue, between nonDash0ExporterMinNumConsumers and
// nonDash0ExporterMaxNumConsumers.
func (b exporterBatching) NonDash0() exporterBatching {
	b.NumConsumers = nonDash0ExporterMinNumConsumers
	if b.BatchSizer == batchSizerBytes {
		b.NumConsumers = uint32(min(
			max(b.QueueSizeBytes/uint64(b.MinSize), nonDash0ExporterMinNumConsumers),
			nonDash0ExporterMaxNumConsumers,
		))
	}
	return b
}

type customFilters struct {
	ErrorMode           dash0common.FilterTransformErrorMode
	SpanConditions      []string
	SpanEventConditions []string
	MetricConditions    []string
	DataPointConditions []string
	LogRecordConditions []string
	ProfileConditions   []string
}

func (cf *customFilters) HasTraceFilters() bool {
	return len(cf.SpanConditions) > 0 || len(cf.SpanEventConditions) > 0
}

func (cf *customFilters) HasMetricFilters() bool {
	return len(cf.MetricConditions) > 0 || len(cf.DataPointConditions) > 0
}

func (cf *customFilters) HasLogFilters() bool {
	return len(cf.LogRecordConditions) > 0
}

func (cf *customFilters) HasProfileFilters() bool {
	return len(cf.ProfileConditions) > 0
}

type customTransforms struct {
	GlobalErrorMode dash0common.FilterTransformErrorMode
	TraceGroups     []customTransformGroup
	MetricGroups    []customTransformGroup
	LogGroups       []customTransformGroup
	ProfileGroups   []customTransformGroup
}

type customTransformGroup struct {
	Context    string
	ErrorMode  dash0common.FilterTransformErrorMode
	Conditions []string
	Statements []string
}

func (ct *customTransforms) HasTraceTransforms() bool {
	return len(ct.TraceGroups) > 0
}

func (ct *customTransforms) HasMetricTransforms() bool {
	return len(ct.MetricGroups) > 0
}

func (ct *customTransforms) HasLogTransforms() bool {
	return len(ct.LogGroups) > 0
}

func (ct *customTransforms) HasProfileTransforms() bool {
	return len(ct.ProfileGroups) > 0
}

type collectorConfigurationTemplateValues struct {
	OperatorNamespace                                string
	NamePrefix                                       string
	Exporters                                        otlpExporters
	ExporterBatching                                 exporterBatching
	KubernetesInfrastructureMetricsCollectionEnabled bool
	CollectPodLabelsAndAnnotationsEnabled            bool
	CollectNamespaceLabelsAndAnnotationsEnabled      bool
	CollectNodeLabelsAndAnnotationsEnabled           bool
	LabelAndAnnotationExclusionPatterns              []string
	K8sAttributesDisableReplicasetInformer           bool
	K8sAttributesDisableJobInformer                  bool
	K8sAttributesWaitForMetadata                     bool
	K8sAttributesWaitForMetadataTimeout              string
	PrometheusCrdSupportEnabled                      bool
	TargetAllocatorAppKubernetesIoInstance           string
	TargetAllocatorAppKubernetesIoName               string
	TargetAllocatorServiceName                       string
	TargetAllocatorMtlsEnabled                       bool
	TargetAllocatorMtlsClientCertsDir                string
	KubeletStatsReceiverConfig                       util.KubeletStatsReceiverConfig
	UseHostMetricsReceiver                           bool
	IsGkeAutopilot                                   bool
	PseudoClusterUid                                 string
	ClusterName                                      string
	Eks                                              *cluster.EksCluster
	Gke                                              *cluster.GkeCluster
	OperatorVersion                                  string
	NamespacesWithLogCollection                      []string
	NamespacesWithEventCollection                    []string
	NamespacesWithKubernetesObjectCollection         []string
	CollectClusterScopedObjects                      bool
	CollectConfigMapData                             bool
	KubernetesObjectCollectionCustomResources        []CollectedCustomResource
	NamespaceOttlFilter                              string
	NamespacesWithPrometheusScraping                 []string
	CustomFilters                                    customFilters
	CustomTransforms                                 customTransforms
	SelfIpReference                                  string
	InternalTelemetryEnabled                         bool
	SelfMonitoringEnabled                            bool
	SelfMonitoringMetricsConfig                      string
	SelfMonitoringLogsConfig                         string
	DevelopmentMode                                  bool
	DebugVerbosityDetailed                           bool
	EnableProfExtension                              bool
	ProfilingEnabled                                 bool
	EbpfProfilerEnabled                              bool
	PodAssociationPipelines                          map[string]string
	SignalControl                                    SignalControlConfig
	SignalControlGatewayActive                       bool
	SignalControlCollectorServiceName                string
	SignalControlCollectorDeploymentName             string
	SignalControlSceOnlyMode                         bool
	// DeploymentCollectorLeaderElection is set when the cluster metrics collector runs with more than one replica; its
	// receivers then only run in the replica that holds the lease DeploymentCollectorLeaseName.
	DeploymentCollectorLeaderElection bool
	DeploymentCollectorLeaseName      string
	// MemoryLimiterLimitMiB and MemoryLimiterSpikeLimitMiB are the memory_limiter limit_mib / spike_limit_mib
	// derived from the collector container memory limit. When MemoryLimiterLimitMiB is zero (no limit set), the
	// template falls back to the percentage-based memory_limiter configuration.
	MemoryLimiterLimitMiB      int
	MemoryLimiterSpikeLimitMiB int
	// OtlpGrpcMaxRecvMsgSizeMiB is the max_recv_msg_size_mib of the OTLP gRPC receiver, see otlpGrpcMaxRecvMsgSizeMiB.
	OtlpGrpcMaxRecvMsgSizeMiB uint64
	// FileLogMaxLogSizeBytes is the max_log_size of the container parser of the file_log receivers, see
	// fileLogMaxLogSizeBytes.
	FileLogMaxLogSizeBytes uint64
}

var (
	//go:embed exporters.partial.yaml.template
	exportersPartialTemplateSource string

	//go:embed daemonset.config.yaml.template
	daemonSetCollectorConfigurationTemplateSource string
	daemonSetCollectorConfigurationTemplate       = parseCollectorConfigurationTemplate(
		"daemonset-collector-configuration", daemonSetCollectorConfigurationTemplateSource)

	//go:embed deployment.config.yaml.template
	deploymentCollectorConfigurationTemplateSource string
	deploymentCollectorConfigurationTemplate       = parseCollectorConfigurationTemplate(
		"deployment-collector-configuration", deploymentCollectorConfigurationTemplateSource)

	//go:embed signalcontrol.config.yaml.template
	signalControlCollectorConfigurationTemplateSource string
	signalControlCollectorConfigurationTemplate       = parseCollectorConfigurationTemplate(
		"signal-control-collector-configuration", signalControlCollectorConfigurationTemplateSource)
)

// collectorConfigurationTemplateFuncs are the functions available in the collector configuration templates. Values
// that are not under the operator's control, like the cluster name, need to be rendered with one of them.
var collectorConfigurationTemplateFuncs = template.FuncMap{
	"yamlString":                   yamlString,
	"ottlStringInSingleQuotedYaml": ottlStringInSingleQuotedYaml,
}

// parseCollectorConfigurationTemplate parses one collector configuration template together with the shared partials
// from exporters.partial.yaml.template. The partial file contains only definitions, so parsing it into the template
// set does not replace the main template's body.
func parseCollectorConfigurationTemplate(name string, source string) *template.Template {
	parsed := template.Must(template.New(name).Funcs(collectorConfigurationTemplateFuncs).Parse(source))
	return template.Must(parsed.Parse(exportersPartialTemplateSource))
}

// yamlString renders s as a double-quoted YAML scalar for the collector configuration, including the surrounding
// quotes. Dollar signs are doubled since the collector's configuration resolver would otherwise interpret them as
// the start of an environment variable reference (${env:...}) and unescapes $$ to $.
func yamlString(s string) string {
	return strconv.Quote(escapeCollectorConfigDollarSigns(s))
}

// ottlStringInSingleQuotedYaml renders s as an OTTL string literal, including the surrounding double quotes, for use
// in an OTTL statement that is a single-quoted YAML scalar in the collector configuration. OTTL unescapes string
// literals with strconv.UnquoteChar, hence strconv.Quote produces a literal OTTL reads back as s. Single quotes are
// doubled for the YAML scalar, and dollar signs for the collector's configuration resolver (see yamlString).
func ottlStringInSingleQuotedYaml(s string) string {
	return strings.ReplaceAll(strconv.Quote(escapeCollectorConfigDollarSigns(s)), "'", "''")
}

func escapeCollectorConfigDollarSigns(s string) string {
	return strings.ReplaceAll(s, "$", "$$")
}

type excludedMetadataKey struct {
	// key is the literal label/annotation key that must not be collected.
	key string
	// entities lists the Kubernetes object types ("pod", "namespace", "node") on which the key must not be collected.
	entities []string
}

// labelAndAnnotationKeysExcludedFromCollection lists the keys of labels and annotations that must never be collected
// as resource attributes, even if collecting labels and annotations is enabled for the respective object type. This
// is meant for metadata that is either controller-internal bookkeeping updated on live objects (which would lead to
// constant resource attribute churn), or large payloads without telemetry value, or annotations that might contain
// sensitive information. Customers can always add custom transforms additionally
var labelAndAnnotationKeysExcludedFromCollection = []excludedMetadataKey{
	// CAST AI workload autoscaler bookkeeping, updated on running pods whenever a recommendation is applied.
	{key: "autoscaling.cast.ai/recommendation-applied-at", entities: []string{"pod"}},
	{key: "autoscaling.cast.ai/vertical-recommendation-hash", entities: []string{"pod"}},

	// Rewritten by the kubelet whenever CSI drivers (re)register on the node.
	{key: "csi.volume.kubernetes.io/nodeid", entities: []string{"node"}},

	// Karpenter drift-detection bookkeeping, updated on running nodes whenever the owning NodePool/EC2NodeClass
	// changes.
	{key: "karpenter.sh/nodepool-hash", entities: []string{"node"}},
	{key: "karpenter.sh/nodepool-hash-version", entities: []string{"node"}},
	{key: "karpenter.sh/nodeclaim-termination-timestamp", entities: []string{"node"}},
	{key: "karpenter.k8s.aws/ec2nodeclass-hash", entities: []string{"node"}},
	{key: "karpenter.k8s.aws/ec2nodeclass-hash-version", entities: []string{"node"}},

	// Written by kubectl apply (and compatible clients), contains the full previous object spec (up to 256KB) and can
	// contain sensitive data like environment variable values.
	{key: "kubectl.kubernetes.io/last-applied-configuration", entities: []string{"pod", "namespace", "node"}},

	// Managed by the node TTL controller, its value changes with the cluster size.
	{key: "node.alpha.kubernetes.io/ttl", entities: []string{"node"}},

	// Kyverno mutation bookkeeping, contains the JSON patches applied by mutation policies.
	{key: "policies.kyverno.io/last-applied-patches", entities: []string{"pod", "namespace", "node"}},

	// Vertical pod autoscaler admission controller bookkeeping, written to every pod that is managed by a
	// VerticalPodAutoscaler.
	{key: "vpaUpdates", entities: []string{"pod"}},
	{key: "vpaObservedContainers", entities: []string{"pod"}},

	// kured (Kubernetes reboot daemon) bookkeeping, updated on running nodes during reboot cycles.
	{key: "weave.works/kured-reboot-in-progress", entities: []string{"node"}},
	{key: "weave.works/kured-most-recent-reboot-needed", entities: []string{"node"}},
}

func assembleDaemonSetCollectorConfigMap(
	config *oTelColConfig,
	monitoredNamespaces []string,
	namespacesWithLogCollection []string,
	namespacesWithPrometheusScraping []string,
	filters []NamespacedFilter,
	transforms []NamespacedTransform,
	targetAllocatorMtlsConfig TargetAllocatorMtlsConfig,
	forDeletion bool,
) (*corev1.ConfigMap, error) {
	return assembleCollectorConfigMap(
		config,
		monitoredNamespaces,
		namespacesWithLogCollection,
		nil, // namespacesWithEventCollection is not used when rendering the daemonset config map
		nil, // namespacesWithKubernetesObjectCollection is not used when rendering the daemonset config map
		namespacesWithPrometheusScraping,
		filters,
		transforms,
		config.DaemonSetCollectorMemoryLimit,
		nil, // the daemonset collector does not receive the batches of other collectors
		daemonSetCollectorConfigurationTemplate,
		DaemonSetCollectorConfigConfigMapName(config.NamePrefix),
		targetAllocatorMtlsConfig,
		forDeletion,
	)
}

func assembleDeploymentCollectorConfigMap(
	config *oTelColConfig,
	monitoredNamespaces []string,
	namespacesWithEventCollection []string,
	namespacesWithKubernetesObjectCollection []string,
	filters []NamespacedFilter,
	transforms []NamespacedTransform,
	forDeletion bool,
) (*corev1.ConfigMap, error) {
	return assembleCollectorConfigMap(
		config,
		monitoredNamespaces,
		nil, // namespacesWithLogCollection is not used when rendering the deployment config map
		namespacesWithEventCollection,
		namespacesWithKubernetesObjectCollection,
		nil, // namespacesWithPrometheusScraping is not used when rendering the deployment config map
		filters,
		transforms,
		config.DeploymentCollectorMemoryLimit,
		nil, // the deployment collector does not receive the batches of other collectors
		deploymentCollectorConfigurationTemplate,
		DeploymentCollectorConfigConfigMapName(config.NamePrefix),
		TargetAllocatorMtlsConfig{}, // target-allocator mTLS config is not used when rendering the deployment config map
		forDeletion,
	)
}

// assembleSignalControlCollectorConfigMap renders the configuration of the SignalControl collector deployment. That
// collector receives the Dash0-bound telemetry of the other two collector workloads via OTLP, applies SignalControl
// and exports to Dash0, so it needs neither the namespace lists (all enrichment and filtering has already happened
// upstream) nor the target-allocator mTLS config.
func assembleSignalControlCollectorConfigMap(
	config *oTelColConfig,
	monitoredNamespaces []string,
	forDeletion bool,
) (*corev1.ConfigMap, error) {
	var producerCollectorMemoryLimits []resource.Quantity
	if config.deploysProducerCollectors() {
		producerCollectorMemoryLimits = []resource.Quantity{
			config.DaemonSetCollectorMemoryLimit,
			config.DeploymentCollectorMemoryLimit,
		}
	}
	return assembleCollectorConfigMap(
		config,
		monitoredNamespaces,
		nil, // namespacesWithLogCollection is not used when rendering the SignalControl collector config map
		nil, // namespacesWithEventCollection is not used when rendering the SignalControl collector config map
		nil, // namespacesWithKubernetesObjectCollection is not used when rendering the SignalControl collector config map
		nil, // namespacesWithPrometheusScraping is not used when rendering the SignalControl collector config map
		nil, // custom filters are applied upstream, in the daemonset and deployment collectors
		nil, // custom transforms are applied upstream, in the daemonset and deployment collectors
		config.SignalControlCollectorMemoryLimit,
		producerCollectorMemoryLimits,
		signalControlCollectorConfigurationTemplate,
		SignalControlCollectorConfigConfigMapName(config.NamePrefix),
		TargetAllocatorMtlsConfig{}, // target-allocator mTLS config is not used for the SignalControl collector
		forDeletion,
	)
}

func assembleCollectorConfigMap(
	config *oTelColConfig,
	monitoredNamespaces []string,
	namespacesWithLogCollection []string,
	namespacesWithEventCollection []string,
	namespacesWithKubernetesObjectCollection []string,
	namespacesWithPrometheusScraping []string,
	filters []NamespacedFilter,
	transforms []NamespacedTransform,
	collectorMemoryLimit resource.Quantity,
	upstreamCollectorMemoryLimits []resource.Quantity,
	template *template.Template,
	configMapName string,
	targetAllocatorMtlsConfig TargetAllocatorMtlsConfig,
	forDeletion bool,
) (*corev1.ConfigMap, error) {
	configMap := corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{
			Kind:       "ConfigMap",
			APIVersion: "v1",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      configMapName,
			Namespace: config.OperatorNamespace,
			Labels:    labels(false),
		},
		Data: map[string]string{},
	}

	if forDeletion {
		// no need to render an actual config map just for deleting the config map
		return &configMap, nil
	}

	collectorConfiguration, err := renderCollectorConfiguration(template,
		newCollectorConfigurationTemplateValues(
			config,
			monitoredNamespaces,
			namespacesWithLogCollection,
			namespacesWithEventCollection,
			namespacesWithKubernetesObjectCollection,
			namespacesWithPrometheusScraping,
			filters,
			transforms,
			collectorMemoryLimit,
			upstreamCollectorMemoryLimits,
			targetAllocatorMtlsConfig,
		))
	if err != nil {
		return nil, fmt.Errorf("cannot render the collector configuration template: %w", err)
	}

	if !config.CompressConfigMap {
		// config map compression is not enabled, return plain text config map
		configMap.Data = map[string]string{
			collectorConfigurationYaml: collectorConfiguration,
		}
		return &configMap, nil
	}

	// config map compression is enabled, compress the configuration with gzip
	compressedConfiguration, err := compressContent(collectorConfiguration)
	if err != nil {
		return nil, err
	}
	configMap.Data = nil
	configMap.BinaryData = map[string][]byte{
		collectorConfigurationYaml: compressedConfiguration.Bytes(),
	}
	return &configMap, nil
}

// newExporterBatching derives the sending_queue settings of all exporters of one collector. By default, batches are
// sized in bytes, between defaultExporterBatchMinSizeBytes and defaultExporterBatchMaxSizeBytes. If one of the
// optional settings sendBatchSize and sendBatchMaxSize (Helm values operator.collectors.sendBatchSize/sendBatchMaxSize)
// is set, batches are sized in items instead, and these settings map to the batch's min_size and max_size. The queue
// capacity is sendingQueueSizeMiB (Helm value operator.collectors.sendingQueueSizeMiB) if set, otherwise
// exporterQueueSoftLimitPercent of the collector's memory_limiter soft limit, or defaultExporterQueueSizeMiB if the
// collector has no memory limit (memorySoftLimitMiB is zero).
func newExporterBatching(
	sendBatchSize *uint32,
	sendBatchMaxSize *uint32,
	sendingQueueSizeMiB *uint32,
	memorySoftLimitMiB int,
) exporterBatching {
	batchSizer := batchSizerBytes
	minSize := uint32(defaultExporterBatchMinSizeBytes)
	maxSize := uint32(defaultExporterBatchMaxSizeBytes)
	sendBatchSizeIsSet := sendBatchSize != nil && *sendBatchSize > 0
	sendBatchMaxSizeIsSet := sendBatchMaxSize != nil && *sendBatchMaxSize > 0
	if sendBatchSizeIsSet || sendBatchMaxSizeIsSet {
		batchSizer = batchSizerItems
		minSize = defaultExporterBatchMinSizeItems
		if sendBatchSizeIsSet {
			minSize = *sendBatchSize
		}
		maxSize = 0
		if sendBatchMaxSizeIsSet {
			maxSize = *sendBatchMaxSize
		}
	}
	queueSizeMiB := uint64(defaultExporterQueueSizeMiB)
	if sendingQueueSizeMiB != nil && *sendingQueueSizeMiB > 0 {
		queueSizeMiB = uint64(*sendingQueueSizeMiB)
	} else if memorySoftLimitMiB > 0 {
		queueSizeMiB = uint64(max(1, memorySoftLimitMiB*exporterQueueSoftLimitPercent/100))
	}
	if batchSizer == batchSizerBytes {
		// The collector rejects a configuration with min_size > queue_size if both use the same sizer.
		minSize = uint32(min(uint64(minSize), queueSizeMiB*mebibyte))
	}
	return exporterBatching{
		QueueSizeBytes: queueSizeMiB * mebibyte,
		BatchSizer:     batchSizer,
		MinSize:        minSize,
		MaxSize:        maxSize,
	}
}

// otlpGrpcMaxRecvMsgSizeMiB derives the max_recv_msg_size_mib of a collector's OTLP gRPC receiver from the capacity of
// the sending queues of its exporters. A sending queue rejects every request that is larger than its capacity. The
// receiver checks a request before processors drop parts of it, so a request that would only fit into the queue after
// filtering is rejected as well. That is acceptable, since such a request would typically not fit into the queue, and
// rejecting it in the receiver avoids using up memory for decoding it.
// A collector that only receives the batches of other collectors (upstreamCollectorMemoryLimits) is limited further to
// the largest batch these can send. The capacity of their sending queues bounds that: a batch consists of requests that
// their queue accepted and keeps accounting for until the batch has been exported.
func otlpGrpcMaxRecvMsgSizeMiB(
	config *oTelColConfig,
	collectorMemoryLimit resource.Quantity,
	upstreamCollectorMemoryLimits []resource.Quantity,
) uint64 {
	maxBytes := exporterQueueSizeBytes(config, collectorMemoryLimit)
	if len(upstreamCollectorMemoryLimits) > 0 {
		var largestUpstreamBatchBytes uint64
		for _, upstreamCollectorMemoryLimit := range upstreamCollectorMemoryLimits {
			largestUpstreamBatchBytes = max(
				largestUpstreamBatchBytes,
				exporterQueueSizeBytes(config, upstreamCollectorMemoryLimit),
			)
		}
		maxBytes = min(maxBytes, largestUpstreamBatchBytes)
	}
	return maxBytes / mebibyte
}

// exporterQueueSizeBytes returns the sending queue capacity of the exporters of a collector with the given memory limit.
func exporterQueueSizeBytes(config *oTelColConfig, collectorMemoryLimit resource.Quantity) uint64 {
	memorySettings, _ := util.DeriveCollectorMemorySettings(collectorMemoryLimit)
	return newExporterBatching(
		config.SendBatchSize,
		config.SendBatchMaxSize,
		config.SendingQueueSizeMiB,
		memorySettings.SoftMiB,
	).QueueSizeBytes
}

// fileLogMaxLogSizeBytes returns the max_log_size of the container parser of the file_log receivers. If
// configuredMaxLogSizeBytes (Helm value operator.collectors.file_log.max_log_size) is set, it is used, but at most
// fileLogMaxLogSizeUpperBound; with a value above the derived limit, a request of the file_log receiver can be too
// large for the sending queue. Otherwise, the limit is derived from the sending queue capacity of the collector's
// exporters. The container runtime splits long log lines into partial lines, which the container parser joins again up
// to max_log_size; longer lines arrive as several log records. The limit is chosen so that a request of the file_log
// receiver with records of that size fits into the sending queue, see fileLogMaxLogSizeQueueDivisor, and it is bounded
// by fileLogMaxLogSizeLowerBound and fileLogMaxLogSizeUpperBound. Requests can still be too large for queues smaller
// than about 25 MiB, for which the lower bound applies, or if custom transforms enlarge the log records.
func fileLogMaxLogSizeBytes(configuredMaxLogSizeBytes *uint64, queueSizeBytes uint64) uint64 {
	if configuredMaxLogSizeBytes != nil && *configuredMaxLogSizeBytes > 0 {
		return min(*configuredMaxLogSizeBytes, fileLogMaxLogSizeUpperBound)
	}
	return min(max(queueSizeBytes/fileLogMaxLogSizeQueueDivisor, fileLogMaxLogSizeLowerBound), fileLogMaxLogSizeUpperBound)
}

// newCollectorConfigurationTemplateValues derives the values for one collector configuration template from the
// operator's collector configuration. It is the single place where the template's view of the configuration is
// assembled, which allows tests to inspect the exact values a template is rendered with.
func newCollectorConfigurationTemplateValues(
	config *oTelColConfig,
	monitoredNamespaces []string,
	namespacesWithLogCollection []string,
	namespacesWithEventCollection []string,
	namespacesWithKubernetesObjectCollection []string,
	namespacesWithPrometheusScraping []string,
	filters []NamespacedFilter,
	transforms []NamespacedTransform,
	collectorMemoryLimit resource.Quantity,
	upstreamCollectorMemoryLimits []resource.Quantity,
	targetAllocatorMtlsConfig TargetAllocatorMtlsConfig,
) *collectorConfigurationTemplateValues {
	selfIpReference := "${env:K8S_POD_IP}"
	if config.IsIPv6Cluster {
		selfIpReference = "[${env:K8S_POD_IP}]"
	}
	namespaceOttlFilter := renderOttlNamespaceFilter(
		monitoredNamespaces,
		config,
	)
	customTelemetryFilters := aggregateCustomFilters(filters, config.GlobalFilter)
	customTelemetryTransforms := aggregateCustomTransforms(transforms, config.GlobalNormalizedTransform)
	selfMonitoringMetricsConfig :=
		selfmonitoringapiaccess.ConvertExportConfigurationToCollectorMetricsSelfMonitoringPipelineString(
			config.SelfMonitoringConfiguration,
		)
	selfMonitoringLogsConfig :=
		selfmonitoringapiaccess.ConvertExportConfigurationToCollectorLogsSelfMonitoringPipelineString(
			config.SelfMonitoringConfiguration,
		)

	targetAllocatorServiceName := taresources.ServiceName(config.NamePrefix)

	memoryLimiterLimitMiB := 0
	memoryLimiterSpikeMiB := 0
	memoryLimiterSoftMiB := 0
	if settings, ok := util.DeriveCollectorMemorySettings(collectorMemoryLimit); ok {
		memoryLimiterLimitMiB = settings.LimitMiB
		memoryLimiterSpikeMiB = settings.SpikeMiB
		memoryLimiterSoftMiB = settings.SoftMiB
	}
	podAssociationPipelines := map[string]string{
		"common-processors": "k8s_attributes",
	}
	if config.EbpfProfilerEnabled {
		podAssociationPipelines["ebpf-profiler"] = "k8s_attributes/profiles"
	}
	exporterBatching := newExporterBatching(
		config.SendBatchSize,
		config.SendBatchMaxSize,
		config.SendingQueueSizeMiB,
		memoryLimiterSoftMiB,
	)

	return &collectorConfigurationTemplateValues{
		OperatorNamespace: config.OperatorNamespace,
		NamePrefix:        config.NamePrefix,
		Exporters:         config.Exporters,
		ExporterBatching:  exporterBatching,
		KubernetesInfrastructureMetricsCollectionEnabled: config.KubernetesInfrastructureMetricsCollectionEnabled,
		CollectPodLabelsAndAnnotationsEnabled:            config.CollectPodLabelsAndAnnotationsEnabled,
		CollectNamespaceLabelsAndAnnotationsEnabled:      config.CollectNamespaceLabelsAndAnnotationsEnabled,
		CollectNodeLabelsAndAnnotationsEnabled:           config.CollectNodeLabelsAndAnnotationsEnabled,
		LabelAndAnnotationExclusionPatterns:              labelAndAnnotationExclusionPatterns(),
		K8sAttributesDisableReplicasetInformer:           config.K8sAttributesDisableReplicasetInformer,
		K8sAttributesDisableJobInformer:                  config.K8sAttributesDisableJobInformer,
		K8sAttributesWaitForMetadata:                     config.K8sAttributesWaitForMetadata,
		K8sAttributesWaitForMetadataTimeout:              config.K8sAttributesWaitForMetadataTimeout,
		PrometheusCrdSupportEnabled:                      config.PrometheusCrdSupportEnabled,
		TargetAllocatorAppKubernetesIoName:               taresources.AppKubernetesIoNameValue,
		TargetAllocatorAppKubernetesIoInstance:           taresources.AppKubernetesIoInstanceValue,
		TargetAllocatorServiceName:                       targetAllocatorServiceName,
		TargetAllocatorMtlsEnabled:                       targetAllocatorMtlsConfig.Enabled,
		TargetAllocatorMtlsClientCertsDir:                targetAllocatorCertsVolumeDir,
		KubeletStatsReceiverConfig:                       config.KubeletStatsReceiverConfig,
		UseHostMetricsReceiver:                           config.UseHostMetricsReceiver,
		IsGkeAutopilot:                                   config.IsGkeAutopilot,
		PseudoClusterUid:                                 string(config.PseudoClusterUid),
		ClusterName:                                      config.ClusterName,
		Eks:                                              config.Eks,
		Gke:                                              config.Gke,
		OperatorVersion:                                  config.Images.GetOperatorVersion(),
		NamespacesWithLogCollection:                      namespacesWithLogCollection,
		NamespacesWithEventCollection:                    namespacesWithEventCollection,
		NamespacesWithKubernetesObjectCollection:         namespacesWithKubernetesObjectCollection,
		CollectClusterScopedObjects:                      config.CollectClusterScopedObjects,
		CollectConfigMapData:                             config.CollectConfigMapData,
		KubernetesObjectCollectionCustomResources:        config.KubernetesObjectCollectionCustomResources,
		NamespaceOttlFilter:                              namespaceOttlFilter,
		NamespacesWithPrometheusScraping:                 namespacesWithPrometheusScraping,
		CustomFilters:                                    customTelemetryFilters,
		CustomTransforms:                                 customTelemetryTransforms,
		SelfIpReference:                                  selfIpReference,
		InternalTelemetryEnabled:                         selfMonitoringMetricsConfig != "" || selfMonitoringLogsConfig != "",
		SelfMonitoringEnabled:                            config.SelfMonitoringConfiguration.SelfMonitoringEnabled,
		SelfMonitoringMetricsConfig:                      selfMonitoringMetricsConfig,
		SelfMonitoringLogsConfig:                         selfMonitoringLogsConfig,
		DevelopmentMode:                                  config.DevelopmentMode,
		DebugVerbosityDetailed:                           config.DebugVerbosityDetailed,
		EnableProfExtension:                              config.EnableProfExtension,
		ProfilingEnabled:                                 config.ProfilingEnabled,
		EbpfProfilerEnabled:                              config.EbpfProfilerEnabled,
		PodAssociationPipelines:                          podAssociationPipelines,
		SignalControl:                                    config.SignalControl,
		SignalControlGatewayActive:                       config.signalControlGatewayActive(),
		SignalControlCollectorServiceName:                SignalControlCollectorServiceName(config.NamePrefix),
		SignalControlCollectorDeploymentName:             SignalControlCollectorDeploymentName(config.NamePrefix),
		SignalControlSceOnlyMode:                         config.SignalControlSceOnlyMode,
		DeploymentCollectorLeaderElection:                config.deploymentCollectorUsesLeaderElection(),
		DeploymentCollectorLeaseName:                     deploymentCollectorLeaseName(config.NamePrefix),
		MemoryLimiterLimitMiB:                            memoryLimiterLimitMiB,
		MemoryLimiterSpikeLimitMiB:                       memoryLimiterSpikeMiB,
		OtlpGrpcMaxRecvMsgSizeMiB: otlpGrpcMaxRecvMsgSizeMiB(
			config,
			collectorMemoryLimit,
			upstreamCollectorMemoryLimits,
		),
		FileLogMaxLogSizeBytes: fileLogMaxLogSizeBytes(config.FileLogMaxLogSizeBytes, exporterBatching.QueueSizeBytes),
	}
}

func compressContent(collectorConfiguration string) (bytes.Buffer, error) {
	var compressedConfig bytes.Buffer
	gzWriter := gzip.NewWriter(&compressedConfig)
	if _, err := gzWriter.Write([]byte(collectorConfiguration)); err != nil {
		return bytes.Buffer{}, fmt.Errorf("cannot gzip collector configuration: %w", err)
	}
	if err := gzWriter.Close(); err != nil {
		return bytes.Buffer{}, fmt.Errorf("cannot close gzip writer for collector configuration: %w", err)
	}
	return compressedConfig, nil
}

func renderOttlNamespaceFilter(
	monitoredNamespaces []string,
	config *oTelColConfig,
) string {
	selfMonitoringEnabled := config.SelfMonitoringConfiguration.SelfMonitoringEnabled

	// Do not drop metrics from the operator manager or the collectors, even if there isn't a Dash0Monitoring resource in
	// the operator namespace. Operator manager metrics are considered self-monitoring and therefore controlled via the
	// global SelfMonitoring config from the Dash0OperatorConfiguration.
	operatorManagerExclusion := ""
	if selfMonitoringEnabled && config.OperatorManagerDeploymentName != "" {
		operatorManagerExclusion = fmt.Sprintf(
			"(resource.attributes[\"k8s.deployment.name\"] != \"%[2]s\" or "+
				"resource.attributes[\"k8s.namespace.name\"] != \"%[1]s\") and\n          "+
				"(resource.attributes[\"k8s.daemonset.name\"] != \"%[3]s\" or "+
				"resource.attributes[\"k8s.namespace.name\"] != \"%[1]s\") and\n          "+
				"(resource.attributes[\"k8s.deployment.name\"] != \"%[4]s\" or "+
				"resource.attributes[\"k8s.namespace.name\"] != \"%[1]s\") and\n          ",
			config.OperatorNamespace,
			config.OperatorManagerDeploymentName,
			DaemonSetName(config.NamePrefix),
			DeploymentName(config.NamePrefix),
		)
	}
	// Do not drop metrics from the target-allocator even if there isn't a Dash0Monitoring resource in the namespace.
	// target-allocator metrics are considered self-monitoring and therefore controlled via the global SelfMonitoring
	// config (and prometheusCrdSupportEnabled) from the Dash0OperatorConfiguration.
	taExclusion := ""
	if selfMonitoringEnabled && config.PrometheusCrdSupportEnabled {
		taDeploymentName := taresources.DeploymentName(config.NamePrefix)
		taExclusion = fmt.Sprintf("(resource.attributes[\"k8s.deployment.name\"] != \"%s\" or "+
			"resource.attributes[\"k8s.namespace.name\"] != \"%s\") and\n          ",
			taDeploymentName,
			config.OperatorNamespace,
		)
	}
	// Do not drop metrics from the SignalControl collector deployment even if there isn't a Dash0Monitoring resource
	// in the operator namespace; like the other collectors, its metrics are considered self-monitoring.
	signalControlCollectorExclusion := ""
	if selfMonitoringEnabled && config.signalControlGatewayActive() {
		signalControlCollectorExclusion = fmt.Sprintf("(resource.attributes[\"k8s.deployment.name\"] != \"%s\" or "+
			"resource.attributes[\"k8s.namespace.name\"] != \"%s\") and\n          ",
			SignalControlCollectorDeploymentName(config.NamePrefix),
			config.OperatorNamespace,
		)
	}
	// Do not drop metrics about the Edge Proxy pod (kubeletstats / k8s_cluster receivers) nor OTLP-pushed metrics from
	// the Edge Proxy itself when self-monitoring is enabled.
	edgeProxyExclusion := ""
	if selfMonitoringEnabled && config.SignalControl.Enabled && config.SignalControl.EdgeProxyEnabled {
		edgeProxyExclusion = fmt.Sprintf("(resource.attributes[\"k8s.deployment.name\"] != \"%s\" or "+
			"resource.attributes[\"k8s.namespace.name\"] != \"%s\") and\n          ",
			config.SignalControl.EdgeProxyName,
			config.OperatorNamespace,
		)
	}
	// Do not drop metrics about the agent0-connector pod (kubeletstats / k8s_cluster receivers) nor OTLP-pushed metrics
	// from agent0-connector itself when self-monitoring is enabled. agent0-connector metrics are considered
	// self-monitoring and therefore controlled via the global SelfMonitoring config from the Dash0OperatorConfiguration.
	agent0ConnectorExclusion := ""
	if selfMonitoringEnabled && config.Agent0ConnectorEnabled {
		agent0ConnectorExclusion = fmt.Sprintf("(resource.attributes[\"k8s.deployment.name\"] != \"%s\" or "+
			"resource.attributes[\"k8s.namespace.name\"] != \"%s\") and\n          ",
			config.Agent0ConnectorDeploymentName,
			config.OperatorNamespace,
		)
	}
	// Do not drop metrics about the synthetics-worker pods (kubeletstats / k8s_cluster receivers) when self-monitoring is
	// enabled. There is one deployment per configured synthetics-worker instance.
	var syntheticsWorkerExclusion strings.Builder
	if selfMonitoringEnabled {
		for _, deploymentName := range config.SyntheticsWorkerDeploymentNames {
			fmt.Fprintf(&syntheticsWorkerExclusion, "(resource.attributes[\"k8s.deployment.name\"] != \"%s\" or "+
				"resource.attributes[\"k8s.namespace.name\"] != \"%s\") and\n          ",
				deploymentName,
				config.OperatorNamespace,
			)
		}
	}
	selfMonitoringExclusions := operatorManagerExclusion + taExclusion + signalControlCollectorExclusion +
		edgeProxyExclusion + agent0ConnectorExclusion + syntheticsWorkerExclusion.String()

	// Drop all metrics that have a namespace resource attribute but are from a namespace that is not in the
	// list of monitored namespaces.
	namespaceOttlFilter := fmt.Sprintf("%sresource.attributes[\"k8s.namespace.name\"] != nil\n", selfMonitoringExclusions)
	for _, namespace := range monitoredNamespaces {
		// Be wary of indentation, all lines after the first must start with at least 10 spaces for YAML compliance.
		namespaceOttlFilter = namespaceOttlFilter +
			fmt.Sprintf("          and resource.attributes[\"k8s.namespace.name\"] != \"%s\"\n", namespace)
	}
	return namespaceOttlFilter
}

// labelAndAnnotationExclusionPatterns renders labelAndAnnotationKeysExcludedFromCollection into regex patterns for
// the OTTL function delete_matching_keys, each matching both the label and the annotation resource attribute of the
// excluded key on all affected object types. The patterns are rendered into OTTL string literals, which unescape
// `\\` to `\`, hence the backslashes of the regex-quoted key need to be doubled.
func labelAndAnnotationExclusionPatterns() []string {
	patterns := make([]string, 0, len(labelAndAnnotationKeysExcludedFromCollection))
	for _, excludedKey := range labelAndAnnotationKeysExcludedFromCollection {
		patterns = append(patterns, fmt.Sprintf(
			`^k8s\\.(%s)\\.(label|annotation)\\.%s$`,
			strings.Join(excludedKey.entities, "|"),
			strings.ReplaceAll(regexp.QuoteMeta(excludedKey.key), `\`, `\\`),
		))
	}
	return patterns
}

func aggregateCustomFilters(
	filtersSpec []NamespacedFilter,
	globalFilter *dash0common.Filter,
) customFilters {
	var errorMode dash0common.FilterTransformErrorMode
	var allSpanFilters []string
	var allSpanEventFilters []string
	var allMetricFilters []string
	var allDataPointFilters []string
	var allLogRecordFilters []string
	var allProfileFilters []string
	for _, filterSpecForNamespace := range filtersSpec {
		if !filterSpecForNamespace.HasAnyFilters() {
			continue
		}
		namespace := filterSpecForNamespace.Namespace
		if filterSpecForNamespace.Traces != nil && filterSpecForNamespace.Traces.HasAnyFilters() {
			if len(filterSpecForNamespace.Traces.SpanFilter) > 0 {
				for _, condition := range filterSpecForNamespace.Traces.SpanFilter {
					allSpanFilters =
						append(allSpanFilters, prependNamespaceCheckToOttlCondition(namespace, condition))
				}
			}
			if len(filterSpecForNamespace.Traces.SpanEventFilter) > 0 {
				for _, condition := range filterSpecForNamespace.Traces.SpanEventFilter {
					allSpanEventFilters =
						append(allSpanEventFilters, prependNamespaceCheckToOttlCondition(namespace, condition))
				}
			}
		}
		if filterSpecForNamespace.Metrics != nil && filterSpecForNamespace.Metrics.HasAnyFilters() {
			if len(filterSpecForNamespace.Metrics.MetricFilter) > 0 {
				for _, condition := range filterSpecForNamespace.Metrics.MetricFilter {
					allMetricFilters =
						append(allMetricFilters, prependNamespaceCheckToOttlCondition(namespace, condition))
				}
			}
			if len(filterSpecForNamespace.Metrics.DataPointFilter) > 0 {
				for _, condition := range filterSpecForNamespace.Metrics.DataPointFilter {
					allDataPointFilters =
						append(allDataPointFilters, prependNamespaceCheckToOttlCondition(namespace, condition))
				}
			}
		}
		if filterSpecForNamespace.Logs != nil && filterSpecForNamespace.Logs.HasAnyFilters() {
			for _, condition := range filterSpecForNamespace.Logs.EffectiveLogRecordFilter() {
				allLogRecordFilters =
					append(allLogRecordFilters, prependNamespaceCheckToOttlCondition(namespace, condition))
			}
		}
		if filterSpecForNamespace.Profiles != nil && filterSpecForNamespace.Profiles.HasAnyFilters() {
			if len(filterSpecForNamespace.Profiles.ProfileFilter) > 0 {
				for _, condition := range filterSpecForNamespace.Profiles.ProfileFilter {
					allProfileFilters =
						append(allProfileFilters, prependNamespaceCheckToOttlCondition(namespace, condition))
				}
			}
		}

		// Each namespace could specify a different error mode, however, we only render one filterprocessor per signal,
		// so we use the "most severe" error mode (silent < ignore < propagate).
		errorMode = compareErrorMode(errorMode, filterSpecForNamespace.ErrorMode)
	}

	// The cluster-wide filters from the operator configuration resource are appended to the conditions of all
	// namespaces. Their conditions are deliberately not scoped to a namespace, so they also apply to telemetry that is
	// not associated with a namespace, like node metrics or cluster-level metrics.
	if globalFilter != nil && globalFilter.HasAnyFilters() {
		if globalFilter.Traces != nil {
			allSpanFilters = slices.Concat(allSpanFilters, globalFilter.Traces.SpanFilter)
			allSpanEventFilters = slices.Concat(allSpanEventFilters, globalFilter.Traces.SpanEventFilter)
		}
		if globalFilter.Metrics != nil {
			allMetricFilters = slices.Concat(allMetricFilters, globalFilter.Metrics.MetricFilter)
			allDataPointFilters = slices.Concat(allDataPointFilters, globalFilter.Metrics.DataPointFilter)
		}
		if globalFilter.Logs != nil {
			allLogRecordFilters = slices.Concat(allLogRecordFilters, globalFilter.Logs.EffectiveLogRecordFilter())
		}
		if globalFilter.Profiles != nil {
			allProfileFilters = slices.Concat(allProfileFilters, globalFilter.Profiles.ProfileFilter)
		}
		errorMode = compareErrorMode(errorMode, globalFilter.ErrorMode)
	}

	if errorMode == "" {
		// If no error mode has been specified at all, use ignore as the default. This should not actually happen
		// if there is at least one monitoring resource with a telemetry filter, since the Dash0Monitoring spec
		// defines a default via +kubebuilder:default=ignore.
		errorMode = dash0common.FilterTransformErrorModeIgnore
	}

	return customFilters{
		ErrorMode:           errorMode,
		SpanConditions:      allSpanFilters,
		SpanEventConditions: allSpanEventFilters,
		MetricConditions:    allMetricFilters,
		DataPointConditions: allDataPointFilters,
		LogRecordConditions: allLogRecordFilters,
		ProfileConditions:   allProfileFilters,
	}
}

func prependNamespaceCheckToOttlCondition(namespace string, condition string) string {
	return fmt.Sprintf(`resource.attributes["k8s.namespace.name"] == "%s" and (%s)`, namespace, condition)
}

func aggregateCustomTransforms(
	transformsSpec []NamespacedTransform,
	globalTransform *dash0common.NormalizedTransformSpec,
) customTransforms {
	var globalErrorMode dash0common.FilterTransformErrorMode
	var allTraceGroups []customTransformGroup
	var allMetricTraceGroups []customTransformGroup
	var allLogGroups []customTransformGroup
	var allProfileGroups []customTransformGroup
	for _, namespacedTransform := range transformsSpec {
		transform := namespacedTransform.Transform
		if !transform.HasAnyStatements() {
			continue
		}
		namespace := namespacedTransform.Namespace
		if len(transform.Traces) > 0 {
			allTraceGroups =
				slices.Concat(allTraceGroups,
					prependNamespaceConditionToTransformGroupConditions(namespace, transform.Traces))
		}
		if len(transform.Metrics) > 0 {
			allMetricTraceGroups =
				slices.Concat(allMetricTraceGroups,
					prependNamespaceConditionToTransformGroupConditions(namespace, transform.Metrics))
		}
		if len(transform.Logs) > 0 {
			allLogGroups =
				slices.Concat(allLogGroups,
					prependNamespaceConditionToTransformGroupConditions(namespace, transform.Logs))
		}
		if len(transform.Profiles) > 0 {
			allProfileGroups =
				slices.Concat(allProfileGroups,
					prependNamespaceConditionToTransformGroupConditions(namespace, transform.Profiles))
		}

		// Each namespace could specify a different error mode, however, we only render one transform processor per
		// signal, so we use the "most severe" error mode (silent < ignore < propagate).
		if transform.ErrorMode != nil {
			globalErrorMode = compareErrorMode(globalErrorMode, *transform.ErrorMode)
		}
	}

	// The cluster-wide transformations from the operator configuration resource are appended after the transformations
	// of all namespaces, that is, they are applied last. Their conditions are deliberately not scoped to a namespace,
	// so they also apply to telemetry that is not associated with a namespace, like node metrics or cluster-level
	// metrics.
	if globalTransform != nil && globalTransform.HasAnyStatements() {
		allTraceGroups = slices.Concat(allTraceGroups, convertTransformGroups(globalTransform.Traces))
		allMetricTraceGroups = slices.Concat(allMetricTraceGroups, convertTransformGroups(globalTransform.Metrics))
		allLogGroups = slices.Concat(allLogGroups, convertTransformGroups(globalTransform.Logs))
		allProfileGroups = slices.Concat(allProfileGroups, convertTransformGroups(globalTransform.Profiles))
		if globalTransform.ErrorMode != nil {
			globalErrorMode = compareErrorMode(globalErrorMode, *globalTransform.ErrorMode)
		}
	}

	if globalErrorMode == "" {
		// If no error mode has been specified at all, use ignore as the default. This should not actually happen
		// if there is at least one monitoring resource with a transform configuration, since the Dash0Monitoring spec
		// defines a default via +kubebuilder:default=ignore.
		globalErrorMode = dash0common.FilterTransformErrorModeIgnore
	}

	return customTransforms{
		GlobalErrorMode: globalErrorMode,
		TraceGroups:     allTraceGroups,
		MetricGroups:    allMetricTraceGroups,
		LogGroups:       allLogGroups,
		ProfileGroups:   allProfileGroups,
	}
}

func prependNamespaceConditionToTransformGroupConditions(
	namespace string,
	transformGroups []dash0common.NormalizedTransformGroup,
) []customTransformGroup {
	groupsWithNamespaceCondition := make([]customTransformGroup, 0, len(transformGroups))
	for _, transformGroup := range transformGroups {
		transformGroupWithNamespaceCondition := convertTransformGroup(transformGroup)
		// The transformprocessor ORs items in the list of conditions for a group. To scope the user's conditions to a specific
		// namespace, we prepend the namespace check with AND to each existing condition.
		if len(transformGroup.Conditions) > 0 {
			transformGroupWithNamespaceCondition.Conditions = make([]string, 0, len(transformGroup.Conditions))
			for _, condition := range transformGroup.Conditions {
				transformGroupWithNamespaceCondition.Conditions = append(
					transformGroupWithNamespaceCondition.Conditions,
					prependNamespaceCheckToOttlCondition(namespace, condition),
				)
			}
		} else {
			transformGroupWithNamespaceCondition.Conditions = []string{
				fmt.Sprintf(`resource.attributes["k8s.namespace.name"] == "%s"`, namespace),
			}
		}

		groupsWithNamespaceCondition = append(groupsWithNamespaceCondition, transformGroupWithNamespaceCondition)
	}
	return groupsWithNamespaceCondition
}

func convertTransformGroups(transformGroups []dash0common.NormalizedTransformGroup) []customTransformGroup {
	converted := make([]customTransformGroup, 0, len(transformGroups))
	for _, transformGroup := range transformGroups {
		converted = append(converted, convertTransformGroup(transformGroup))
	}
	return converted
}

func convertTransformGroup(transformGroup dash0common.NormalizedTransformGroup) customTransformGroup {
	converted := customTransformGroup{}
	if transformGroup.Context != nil && *transformGroup.Context != "" {
		converted.Context = *transformGroup.Context
	}
	if transformGroup.ErrorMode != nil && *transformGroup.ErrorMode != "" {
		converted.ErrorMode = *transformGroup.ErrorMode
	}
	if len(transformGroup.Conditions) > 0 {
		converted.Conditions = transformGroup.Conditions
	}
	if len(transformGroup.Statements) > 0 {
		converted.Statements = transformGroup.Statements
	}
	return converted
}

func compareErrorMode(
	errorMode1 dash0common.FilterTransformErrorMode,
	errorMode2 dash0common.FilterTransformErrorMode,
) dash0common.FilterTransformErrorMode {
	if (errorMode1 == "") ||
		(errorMode1 == dash0common.FilterTransformErrorModeSilent &&
			(errorMode2 == dash0common.FilterTransformErrorModeIgnore || errorMode2 == dash0common.FilterTransformErrorModePropagate)) ||
		(errorMode1 == dash0common.FilterTransformErrorModeIgnore && errorMode2 == dash0common.FilterTransformErrorModePropagate) {
		return errorMode2
	}
	return errorMode1
}

func renderCollectorConfiguration(
	template *template.Template,
	templateValues *collectorConfigurationTemplateValues,
) (string, error) {
	var collectorConfiguration bytes.Buffer
	if err := template.Execute(&collectorConfiguration, templateValues); err != nil {
		return "", err
	}
	return collectorConfiguration.String(), nil
}

func hasNonTlsPrefix(endpoint string) bool {
	endpointNormalized := strings.ToLower(endpoint)
	return strings.HasPrefix(endpointNormalized, "http://")
}

func setGrpcTlsFromPrefix(endpoint string, exporter *otlpExporter) {
	if exporter.Insecure || hasNonTlsPrefix(endpoint) {
		exporter.Insecure = true
	}
}
