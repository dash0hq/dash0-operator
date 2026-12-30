// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/images/pkg/common"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/pointers"
)

type SignalControlConfig struct {
	Enabled                            bool
	SamplingEnabled                    bool
	SamplingFallbackSampleRatio        string
	SamplingDebug                      bool
	SamplingEnableBatching             bool
	SamplingReservoirType              string
	SamplingReservoirMaxDiskBytes      int64
	SamplingReservoirMaxMemoryBytes    int64
	SamplingReservoirMetricLevel       string
	SamplingReservoirBufferDuration    string
	SignalToMetricsEnabled             bool
	SignalToMetricsMaxTimeSeries       *int32
	SignalToMetricsFlushInterval       string
	SignalToMetricsCacheExpiration     string
	RedMetricsMaxTimeSeries            *int32
	RedMetricsAdditionalSpanAttributes []string
	SpamFilterEnabled                  bool
	SpamFilterCacheExpiration          string
	SpamFilterAllowNoSettingsExt       bool
	TransformEnabled                   bool
	LogEnrichmentEnabled               bool
	LogPatternRefreshInterval          string
	LogParserCacheExpiration           string
	LogGroupingCacheExpiration         string
	CardholderDataRedactionEnabled     bool
	LoadReportingEnabled               bool
	LoadReportingTargetItemsPerSecond  int32
	LoadReportingOutOfBandEnabled      bool
	OperationPreferSpanName            bool
	OperationCardinalityRules          []SignalControlCardinalityRule
	Endpoint                           string
	ApiEndpoint                        string
	AuthEnvVar                         string
	Dataset                            string
	Insecure                           bool
	EdgeProxyEnabled                   bool
	EdgeProxyName                      string
}

// UsesDiskReservoir reports whether the collector should provision the disk-backed trace reservoir (the
// ephemeral volume, its mount, and the derived ephemeral-storage request). This is only the case when
// SignalControl and tail-sampling are enabled and the reservoir type is "disk".
func (c SignalControlConfig) UsesDiskReservoir() bool {
	return c.Enabled && c.SamplingEnabled && c.SamplingReservoirType == "disk"
}

// ServesOrcaOutOfBand reports whether the SignalControl collector serves the out-of-band ORCA stream, which needs
// a container port and a service port of its own.
func (c SignalControlConfig) ServesOrcaOutOfBand() bool {
	return c.Enabled && c.LoadReportingEnabled && c.LoadReportingOutOfBandEnabled
}

// durationStringOrEmpty renders a positive duration as a Go duration string, or "" for a nil or
// non-positive value so the collector config omits it and the component keeps its own default.
func durationStringOrEmpty(d *metav1.Duration) string {
	if d == nil || d.Duration <= 0 {
		return ""
	}
	return d.Duration.String()
}

type SignalControlCardinalityRule struct {
	Id                string
	SourceAttribute   string
	QuickFilter       string
	OperationMatchers []SignalControlOperationMatcher
}

type SignalControlOperationMatcher struct {
	Regex        string
	Replacements []string
	QuickFilter  string
	Literal      bool
}

type oTelColConfig struct {
	// OperatorNamespace is the namespace of the Dash0 operator
	OperatorNamespace string
	// NamePrefix is used as a prefix for all Kubernetes resources created by the operator, set to the value of
	// the environment variable DASH0_MANAGED_RESOURCE_NAME_PREFIX, which the operator Helm chart sets to
	// operator.managedResourceNamePrefix, or to the Helm release name if that is not set.
	// The collector configuration also uses it to derive the names of the target-allocator resources.
	NamePrefix string
	// OperatorManagerDeploymentName is the name of the operator manager deployment, used to exclude the operator
	// manager's own metrics from namespace-based filtering.
	OperatorManagerDeploymentName                    string
	Exporters                                        otlpExporters
	AllMonitoringResources                           []dash0v1beta1.Dash0Monitoring
	SendBatchSize                                    *uint32
	SendBatchMaxSize                                 *uint32
	SendingQueueSizeMiB                              *uint32
	FileLogMaxLogSizeBytes                           *uint64
	SelfMonitoringConfiguration                      selfmonitoringapiaccess.SelfMonitoringConfiguration
	KubernetesInfrastructureMetricsCollectionEnabled bool
	CollectPodLabelsAndAnnotationsEnabled            bool
	CollectNamespaceLabelsAndAnnotationsEnabled      bool
	CollectNodeLabelsAndAnnotationsEnabled           bool
	KubernetesObjectCollectionEnabled                bool
	CollectClusterScopedObjects                      bool
	CollectConfigMapData                             bool
	KubernetesObjectCollectionCustomResources        []CollectedCustomResource
	K8sAttributesDisableReplicasetInformer           bool
	K8sAttributesDisableJobInformer                  bool
	K8sAttributesWaitForMetadata                     bool
	K8sAttributesWaitForMetadataTimeout              string
	K8sAttributesShareProcessor                      bool
	PrometheusCrdSupportEnabled                      bool
	Agent0ConnectorEnabled                           bool
	Agent0ConnectorDeploymentName                    string
	SyntheticsWorkerDeploymentNames                  []string
	KubeletStatsReceiverConfig                       util.KubeletStatsReceiverConfig
	// KubeletPodsEndpointSubresource is the node subresource (nodes/pods or nodes/proxy) that grants the collector
	// daemonset access to the kubelet's /pods endpoint, empty if the daemonset does not call that endpoint with its
	// service account token. See kubeletPodsEndpointSubresource.
	KubeletPodsEndpointSubresource string
	UseHostMetricsReceiver         bool
	DisableHostPorts               bool
	OtlpGrpcHostPort               int32
	OtlpHttpHostPort               int32
	// DaemonSetServiceAccountName is the name of an external service account for the collector daemonset, which the
	// operator neither creates nor deletes. When empty, the daemonset uses the service account the operator manages.
	DaemonSetServiceAccountName string
	PseudoClusterUid            types.UID
	ClusterName                 string
	Images                      util.Images
	IsIPv6Cluster               bool
	IsGkeAutopilot              bool
	IsOpenShift                 bool
	// ServiceTrafficDistribution is the value for spec.trafficDistribution on the operator's services, or nil when the
	// Kubernetes version does not enable the field by default. See cluster.ResolveServiceTrafficDistribution.
	ServiceTrafficDistribution *string
	// OffsetStorageVolume is the volume for the filelog receiver offsets, either provided by the user or a hostPath
	// volume chosen by the operator (see resolveFilelogOffsetStorage). When nil, the offsets are kept in an emptyDir
	// volume and synchronized to a config map by a sidecar container.
	OffsetStorageVolume *corev1.Volume
	// MigrateFilelogOffsetsFromConfigMap adds an init container to a collector daemonset with OffsetStorageVolume that
	// restores the offsets from the config map of the config map based storage into the volume, unless the volume holds
	// offsets that are at least as recent, so that switching to the volume keeps the offsets. The init container
	// tolerates a missing config map. See planFilelogOffsetsMigration.
	MigrateFilelogOffsetsFromConfigMap bool
	// KeepFilelogOffsetsConfigMap keeps the config map of the config map based storage in the desired state although
	// the offsets are stored in OffsetStorageVolume, so that pods which have not been rolled over to the volume yet can
	// still be migrated. See planFilelogOffsetsMigration.
	KeepFilelogOffsetsConfigMap    bool
	SignalControl                  SignalControlConfig
	AutoNamespaceMonitoringEnabled bool
	// GlobalFilter and GlobalNormalizedTransform are the cluster-wide filters and transformations from the operator
	// configuration resource. In contrast to the filters and transformations of monitoring resources, their conditions
	// are not scoped to a namespace.
	GlobalFilter              *dash0common.Filter
	GlobalNormalizedTransform *dash0common.NormalizedTransformSpec
	DevelopmentMode           bool
	DebugVerbosityDetailed    bool
	EnableProfExtension       bool
	ProfilingEnabled          bool
	EbpfProfilerEnabled       bool
	CompressConfigMap         bool
	// DaemonSetCollectorMemoryLimit, DeploymentCollectorMemoryLimit and SignalControlCollectorMemoryLimit are the
	// container memory limits of the three collectors, used to derive the memory_limiter thresholds. A zero value
	// makes the templates fall back to the percentage-based memory_limiter configuration.
	DaemonSetCollectorMemoryLimit     resource.Quantity
	DeploymentCollectorMemoryLimit    resource.Quantity
	SignalControlCollectorMemoryLimit resource.Quantity
	// DeploymentCollectorReplicas is the number of replicas of the cluster metrics collector deployment, a value below 1
	// is treated as 1. With more than one replica, the replicas use leader election, so that only one of them runs the
	// receivers at any time.
	DeploymentCollectorReplicas int32
	SignalControlSceOnlyMode    bool
	// TargetAllocatorMtlsCaSha is a hash of the CA certificate in the target-allocator mTLS client cert secret, empty if
	// mTLS is disabled. It is added to the daemonset collector's pod template, so that the collector pods are restarted
	// when the CA changes; the collector reloads the client certificate and key at runtime, but not the CA.
	TargetAllocatorMtlsCaSha string
	// ExportTlsCaSha is a hash of the CA certificates that the tls settings of the exporters reference, empty if there
	// are none. It is added to the pod templates of the collector daemonset and the cluster metrics collector, which
	// read the CA certificates only when they start or reload their configuration. The SignalControl collector only uses
	// Dash0 exporters, which have no tls settings.
	ExportTlsCaSha string
}

func (c *oTelColConfig) usesOffsetStorageVolume() bool {
	return c.OffsetStorageVolume != nil
}

func (c *oTelColConfig) deploymentCollectorReplicas() int32 {
	return max(c.DeploymentCollectorReplicas, 1)
}

// deploymentCollectorUsesLeaderElection reports whether the replicas of the cluster metrics collector deployment elect
// a leader via the k8s_leader_elector extension. The receivers of that collector (k8s_cluster, k8s_events,
// k8s_objects) produce cluster-wide telemetry, so only the leader runs them, the other replicas are on standby.
func (c *oTelColConfig) deploymentCollectorUsesLeaderElection() bool {
	return c.deploymentCollectorReplicas() > 1
}

// usesExternalDaemonSetServiceAccount treats the name of the operator-managed service account as not external, since
// pruning would otherwise delete the service account the daemonset runs with.
func (c *oTelColConfig) usesExternalDaemonSetServiceAccount() bool {
	return c.DaemonSetServiceAccountName != "" &&
		c.DaemonSetServiceAccountName != daemonsetServiceAccountName(c.NamePrefix)
}

// collectorDaemonSetServiceAccountName returns the name of the service account the collector daemonset runs with, and
// which the role bindings for the daemonset refer to.
func (c *oTelColConfig) collectorDaemonSetServiceAccountName() string {
	if c.usesExternalDaemonSetServiceAccount() {
		return c.DaemonSetServiceAccountName
	}
	return daemonsetServiceAccountName(c.NamePrefix)
}

// deploysProducerCollectors reports whether the collector daemonset and the cluster metrics collector deployment are
// deployed, which is the case unless SCE-only mode is active.
func (c *oTelColConfig) deploysProducerCollectors() bool {
	return !c.SignalControlSceOnlyMode
}

// signalControlGatewayActive reports whether the dedicated SignalControl collector deployment (the "gateway") is
// deployed. All SignalControl components run there; the daemonset and the cluster-metrics deployment forward their
// Dash0-bound telemetry to it instead of exporting to Dash0 themselves.
//
// Three conditions must hold: SignalControl is enabled via the Dash0SignalControl resource, the SignalControl
// collector image has been provided by the Helm chart (which only happens when the SignalControl feature is enabled
// at install/upgrade time), and there is at least one Dash0 exporter for the gateway to export to. The exact same
// expression gates the "export to the gateway" switch in all three collector configuration templates.
func (c *oTelColConfig) signalControlGatewayActive() bool {
	return c.SignalControl.Enabled &&
		c.Images.SignalControlCollectorImage != "" &&
		(len(c.Exporters.DefaultDash0Exporters()) > 0 || c.Exporters.HasNamespacedDash0Exporters())
}

// collectorImage returns the collector image for the daemonset and the cluster-metrics deployment. Since
// SignalControl moved into its own collector deployment, these two workloads always run the regular collector image,
// which does not contain any of the dash0* SignalControl components.
func (c *oTelColConfig) collectorImage() string {
	return c.Images.CollectorImage
}

// collectorImagePullPolicy returns the image pull policy matching the image returned by collectorImage.
func (c *oTelColConfig) collectorImagePullPolicy() corev1.PullPolicy {
	return c.Images.CollectorImagePullPolicy
}

// signalControlCollectorImage returns the image for the SignalControl collector deployment. It is only used when
// signalControlGatewayActive reports true, which already guarantees a non-empty image.
func (c *oTelColConfig) signalControlCollectorImage() string {
	return c.Images.SignalControlCollectorImage
}

// signalControlCollectorImagePullPolicy returns the image pull policy matching signalControlCollectorImage. It does
// not fall back to the regular collector's pull policy: the Helm chart only ever emits the SignalControl pull policy
// when one is configured for the SignalControl collector image.
func (c *oTelColConfig) signalControlCollectorImagePullPolicy() corev1.PullPolicy {
	return c.Images.SignalControlCollectorImagePullPolicy
}

// This type just exists to ensure all created objects go through addCommonMetadata.
type clientObject struct {
	object client.Object
}

type NamespacedFilter struct {
	Namespace string
	dash0common.Filter
}

type NamespacedTransform struct {
	Namespace string
	Transform dash0common.NormalizedTransformSpec
}

type TargetAllocatorMtlsConfig struct {
	Enabled              bool
	ClientCertSecretName string
}

const (
	// DefaultOtlpGrpcHostPort and DefaultOtlpHttpHostPort are the default host ports for the collector DaemonSet's
	// gRPC/HTTP OTLP receivers, used unless overridden via the Helm values operator.collectors.otlpGrpcHostPort /
	// otlpHttpHostPort.
	//
	// We deliberately do not default to the standard grpc/http ports as host ports. If there is another OTel collector
	// daemonset in the cluster (which is not managed by the operator), it will very likely use the 4317/4318 as host
	// ports. When the operator creates its daemonset, the pods of one of the two otelcol daemonsets would fail to start
	// due to port conflicts.
	DefaultOtlpGrpcHostPort = 40317
	DefaultOtlpHttpHostPort = 40318

	// OlmDaemonSetServiceAccountName is the external service account of the collector daemonset in the OLM bundle. OLM
	// creates it from the CSV and grants it the use of the privileged SecurityContextConstraints on OpenShift.
	OlmDaemonSetServiceAccountName = "dash0-operator-olm-collector"

	otlpGrpcPort = 4317
	otlpHttpPort = 4318
	// orcaOutOfBandPort serves the out-of-band ORCA stream of the SignalControl collector; Envoy's
	// oob_reporting_config.port_value has to name the same port.
	orcaOutOfBandPort = 4320

	probesHttpPort = 13133

	rbacApiGroup = "rbac.authorization.k8s.io"

	nodesPodsSubresource  = "nodes/pods"
	nodesProxySubresource = "nodes/proxy"

	defaultUser int64 = 65532
	// The DaemonSet collector needs the root group to read the container log files, which container runtimes create
	// with mode 0640, owned by root:root.
	defaultGroup int64 = 0
	nonRootGroup int64 = 65532

	openTelemetryCollector                        = "opentelemetry-collector"
	openTelemetryCollectorDaemonSetNameSuffix     = "opentelemetry-collector-agent"
	openTelemetryCollectorDeploymentNameSuffix    = "cluster-metrics-collector"
	openTelemetryCollectorSignalControlNameSuffix = "signal-control-collector"

	daemonSetServiceComponent     = "agent-collector"
	deploymentServiceComponent    = openTelemetryCollectorDeploymentNameSuffix
	signalControlServiceComponent = openTelemetryCollectorSignalControlNameSuffix

	configReloader    = "configuration-reloader"
	fileLogOffsetSync = "filelog-offset-sync"

	// The pprof extension of the opentelemetry-collector container listens on its default port 1777. The auxiliary
	// containers of the collector pod share the same network namespace, hence they need their own separate ports.
	configReloaderPprofPort    = "1778"
	fileLogOffsetSyncPprofPort = "1779"

	// label keys
	dash0OptOutLabelKey = "dash0.com/enable"

	// label values
	appKubernetesIoNameValue      = openTelemetryCollector
	appKubernetesIoInstanceValue  = "dash0-operator"
	appKubernetesIoManagedByValue = "dash0-operator"

	// config paths / config volume mount paths
	// The file provider of the collector image (images/collector/src/fileprovider/provider.go) and the image's
	// entrypoint.sh hard-code collectorConfigurationFilePath, the collector only loads its configuration from that path.
	collectorConfigurationYaml        = "config.yaml"
	collectorConfigDirPath            = "/etc/otelcol/conf"
	collectorConfigurationFilePath    = collectorConfigDirPath + "/" + collectorConfigurationYaml
	collectorConfigCompressedDirPath  = "/etc/otelcol/conf-compressed"
	collectorConfigCompressedFilePath = collectorConfigCompressedDirPath + "/" + collectorConfigurationYaml

	// collector feature gates
	profilesSupportFeatureGate                              = "service.profilesSupport"
	k8sAttributesShareProcessorFeatureGate                  = "processor.k8sattributes.ShareProcessorBetweenPipelines"
	disableK8sAttributesDontEmitV0K8sConventionsFeatureGate = "-processor.k8sattributes.DontEmitV0K8sConventions"

	// config volume names -- the collectors will either use only the collectorConfigMapVolumeNamePlainText (when config
	// map compression is disabled), or collectorConfigMapCompressedVolumeName + collectorConfigMapDecompressedVolumeName
	// (when config map compression is enabled).
	collectorConfigMapVolumeNamePlainText         = "opentelemetry-collector-configmap"
	collectorConfigMapCompressedVolumeName        = "opentelemetry-collector-configmap-compressed"
	collectorConfigMapDecompressedVolumeName      = "opentelemetry-collector-configmap-decompressed"
	collectorConfigMapDecompressedVolumeSizeLimit = "50M"

	collectorPidFilePath = "/etc/otelcol/run/pid.file"
	pidFileVolumeName    = "opentelemetry-collector-pidfile"
	offsetsDirPath       = "/var/otelcol/filelogreceiver_offsets"

	traceReservoirVolumeName = "trace-reservoir"
	traceReservoirDirPath    = "/var/lib/dash0/trace-reservoir"

	gkeAutopilotAllowlistLabelKey                = "cloud.google.com/matching-allowlist"
	gkeAutopilotAllowlistLabelDaemonsetValue     = "dash0-opentelemetry-collector-agent-v1.0.5"
	gkeAutopilotAllowlistLabelDeploymentValue    = "dash0-opentelemetry-cluster-metrics-collector-v1.0.5"
	gkeAutopilotAllowlistLabelSignalControlValue = "dash0-opentelemetry-signal-control-collector-v1.0.5"

	targetAllocatorCertsVolumeName     = "ta-mtls-certs"
	targetAllocatorCertsVolumeDir      = "/etc/certs/ta-client"
	targetAllocatorMtlsCaShaAnnotation = "ta-mtls-ca-sha"

	exportTlsVolumeName      = "export-tls-certs"
	exportTlsVolumeDir       = "/etc/certs/exports"
	exportTlsCaFileName      = "ca.crt"
	exportTlsCertFileName    = "tls.crt"
	exportTlsKeyFileName     = "tls.key"
	exportTlsCaShaAnnotation = "export-tls-ca-sha"
)

// TargetAllocatorMtlsCaCertKey is the key of the CA certificate in the target-allocator mTLS client cert secret.
const TargetAllocatorMtlsCaCertKey = "ca.crt"

var (
	rbacApiVersion = fmt.Sprintf("%s/v1", rbacApiGroup)

	daemonSetMatchLabels = map[string]string{
		util.AppKubernetesIoNameLabel:      appKubernetesIoNameValue,
		util.AppKubernetesIoInstanceLabel:  appKubernetesIoInstanceValue,
		util.AppKubernetesIoComponentLabel: daemonSetServiceComponent,
	}
	deploymentMatchLabels = map[string]string{
		util.AppKubernetesIoNameLabel:      appKubernetesIoNameValue,
		util.AppKubernetesIoInstanceLabel:  appKubernetesIoInstanceValue,
		util.AppKubernetesIoComponentLabel: deploymentServiceComponent,
	}
	signalControlMatchLabels = map[string]string{
		util.AppKubernetesIoNameLabel:      appKubernetesIoNameValue,
		util.AppKubernetesIoInstanceLabel:  appKubernetesIoInstanceValue,
		util.AppKubernetesIoComponentLabel: signalControlServiceComponent,
	}

	nodeIpFieldSpec = corev1.ObjectFieldSelector{
		FieldPath: "status.hostIP",
	}
	k8sNodeIpEnvVar = corev1.EnvVar{
		Name: "K8S_NODE_IP",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &nodeIpFieldSpec,
		},
	}
	nodeNameFieldSpec = corev1.ObjectFieldSelector{
		FieldPath: "spec.nodeName",
	}
	k8sNodeNameEnvVar = corev1.EnvVar{
		Name: "K8S_NODE_NAME",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &nodeNameFieldSpec,
		},
	}
	namespaceFieldSpec = corev1.ObjectFieldSelector{
		FieldPath: "metadata.namespace",
	}
	namespaceEnvVar = corev1.EnvVar{
		Name: "DASH0_OPERATOR_NAMESPACE",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &namespaceFieldSpec,
		},
	}
	podUidFieldSpec = corev1.ObjectFieldSelector{
		FieldPath: "metadata.uid",
	}
	k8sPodUidEnvVar = corev1.EnvVar{
		Name: "K8S_POD_UID",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &podUidFieldSpec,
		},
	}
	podNameFieldSpec = corev1.ObjectFieldSelector{
		FieldPath: "metadata.name",
	}
	k8sPodNameEnvVar = corev1.EnvVar{
		Name: "K8S_POD_NAME",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &podNameFieldSpec,
		},
	}

	configMapItems = []corev1.KeyToPath{{
		Key:  collectorConfigurationYaml,
		Path: collectorConfigurationYaml,
	}}

	// The collectors will either use only the collectorConfigPlainTextVolumeMount (when config map compression is
	// disabled), or collectorConfigCompressedVolumeMount + collectorConfigDecompressedVolumeMount (when config map
	// compression is enabled).
	collectorConfigPlainTextVolumeMount = corev1.VolumeMount{
		Name:      collectorConfigMapVolumeNamePlainText,
		MountPath: collectorConfigDirPath,
		ReadOnly:  true,
	}
	collectorConfigCompressedVolumeMount = corev1.VolumeMount{
		Name:      collectorConfigMapCompressedVolumeName,
		MountPath: collectorConfigCompressedDirPath,
		ReadOnly:  true,
	}
	collectorConfigDecompressedVolumeMount = corev1.VolumeMount{
		Name:      collectorConfigMapDecompressedVolumeName,
		MountPath: collectorConfigDirPath,
		ReadOnly:  false,
	}

	collectorPidFileMountRW = corev1.VolumeMount{
		Name:      pidFileVolumeName,
		MountPath: filepath.Dir(collectorPidFilePath),
		ReadOnly:  false,
	}
	defaultFilelogReceiverOffsetsVolumeMount = corev1.VolumeMount{
		Name:      "filelogreceiver-offsets",
		MountPath: offsetsDirPath,
		ReadOnly:  false,
	}

	probeHandler = corev1.ProbeHandler{
		HTTPGet: &corev1.HTTPGetAction{
			Path: "/",
			Port: intstr.FromInt32(probesHttpPort),
		},
	}
)

func assembleDesiredStateForUpsert(
	config *oTelColConfig,
	allMonitoringResources []dash0v1beta1.Dash0Monitoring,
	extraConfig util.ExtraConfig,
) ([]clientObject, error) {
	monitoredNamespaces := make([]string, 0, len(allMonitoringResources))
	namespacesWithLogCollection := make([]string, 0, len(allMonitoringResources))
	namespacesWithEventCollection := make([]string, 0, len(allMonitoringResources))
	namespacesWithKubernetesObjectCollection := make([]string, 0, len(allMonitoringResources))
	namespacesWithPrometheusScraping := make([]string, 0, len(allMonitoringResources))
	filters := make([]NamespacedFilter, 0, len(allMonitoringResources))
	transforms := make([]NamespacedTransform, 0, len(allMonitoringResources))
	for _, monitoringResource := range allMonitoringResources {
		namespace := monitoringResource.Namespace
		monitoredNamespaces = append(monitoredNamespaces, namespace)
		if pointers.ReadBoolPointerWithDefault(monitoringResource.Spec.LogCollection.Enabled, true) &&
			// We deliberately do not allow collecting logs from the operator namespace, these are available via
			// self-monitoring. Furthermore, if logs from the operator would be enabled via the normal log collection
			// pipeline, and there was a log parsing error that is being logged into the collector log, this might
			// create a feedback cycle.
			namespace != config.OperatorNamespace {
			namespacesWithLogCollection = append(namespacesWithLogCollection, namespace)
		}
		if pointers.ReadBoolPointerWithDefault(monitoringResource.Spec.EventCollection.Enabled, true) {
			namespacesWithEventCollection = append(namespacesWithEventCollection, namespace)
		}
		// Kubernetes object collection requires both the cluster-wide switch on the operator configuration resource and
		// the per-namespace opt-in on the monitoring resource. The operator namespace is excluded: the manifests of the
		// operator's own workloads can embed the ingest token (the --operator-configuration-token container arg, or
		// the last-applied annotation on the collector resources) in places the redaction processor cannot mask.
		if config.KubernetesObjectCollectionEnabled &&
			pointers.ReadBoolPointerWithDefault(monitoringResource.Spec.KubernetesObjectCollection.Enabled, false) &&
			namespace != config.OperatorNamespace {
			namespacesWithKubernetesObjectCollection = append(namespacesWithKubernetesObjectCollection, namespace)
		}
		if pointers.ReadBoolPointerWithDefault(monitoringResource.Spec.PrometheusScraping.Enabled, true) {
			namespacesWithPrometheusScraping = append(namespacesWithPrometheusScraping, namespace)
		}

		filterForNamespace := monitoringResource.Spec.Filter
		if filterForNamespace != nil && filterForNamespace.HasAnyFilters() {
			filters = append(filters, NamespacedFilter{
				Namespace: namespace,
				Filter:    *filterForNamespace,
			})
		}
		transformForNamespace := monitoringResource.Spec.NormalizedTransformSpec
		if transformForNamespace != nil && transformForNamespace.HasAnyStatements() {
			transforms = append(transforms, NamespacedTransform{
				Namespace: namespace,
				Transform: *transformForNamespace,
			})
		}
	}
	return assembleDesiredState(
		config,
		monitoredNamespaces,
		namespacesWithLogCollection,
		namespacesWithEventCollection,
		namespacesWithKubernetesObjectCollection,
		namespacesWithPrometheusScraping,
		filters,
		transforms,
		extraConfig,
		false,
	)
}

// ResolveOtlpGrpcHostPort returns configured, or DefaultOtlpGrpcHostPort if configured is not a positive port number.
func ResolveOtlpGrpcHostPort(configured int32) int32 {
	return resolveHostPort(configured, DefaultOtlpGrpcHostPort)
}

// ResolveOtlpHttpHostPort returns configured, or DefaultOtlpHttpHostPort if configured is not a positive port number.
func ResolveOtlpHttpHostPort(configured int32) int32 {
	return resolveHostPort(configured, DefaultOtlpHttpHostPort)
}

// resolveHostPort is a defensive fallback for configurations that never went through the operator manager's CLI flags,
// for example zero-value structs in tests; production configuration always provides a positive, validated value.
func resolveHostPort(configured int32, defaultValue int32) int32 {
	if configured <= 0 {
		return defaultValue
	}
	return configured
}

func assembleDesiredStateForDelete(
	config *oTelColConfig,
	extraConfig util.ExtraConfig,
) ([]clientObject, error) {
	return assembleDesiredState(
		config,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		extraConfig,
		true,
	)
}

func assembleDesiredState(
	config *oTelColConfig,
	monitoredNamespaces []string,
	namespacesWithLogCollection []string,
	namespacesWithEventCollection []string,
	namespacesWithKubernetesObjectCollection []string,
	namespacesWithPrometheusScraping []string,
	filters []NamespacedFilter,
	transforms []NamespacedTransform,
	extraConfig util.ExtraConfig,
	forDeletion bool,
) ([]clientObject, error) {
	// Make sure the resulting objects (in particular the config maps) do not depend on the (potentially non-stable)
	// sort order of the input slices.
	slices.Sort(monitoredNamespaces)
	slices.Sort(namespacesWithLogCollection)
	slices.Sort(namespacesWithEventCollection)
	slices.Sort(namespacesWithKubernetesObjectCollection)
	slices.Sort(namespacesWithPrometheusScraping)
	slices.SortFunc(filters, func(ns1 NamespacedFilter, ns2 NamespacedFilter) int {
		return strings.Compare(ns1.Namespace, ns2.Namespace)
	})
	slices.SortFunc(transforms, func(ns1 NamespacedTransform, ns2 NamespacedTransform) int {
		return strings.Compare(ns1.Namespace, ns2.Namespace)
	})

	targetAllocatorMtlsConfig := TargetAllocatorMtlsConfig{
		Enabled:              extraConfig.TargetAllocatorMtlsEnabled,
		ClientCertSecretName: extraConfig.TargetAllocatorMtlsClientCertSecretName,
	}

	var desiredState []clientObject

	// The SignalControl collector deployment is created before the two producer collectors are (re)configured to
	// export to it, so that its service exists as early as possible. This does not close the window in which the
	// producers already point at it while it is not ready yet: the producers only pick up their new configuration
	// when the configuration reloader next polls. Telemetry sent in the meantime is buffered by the producers' OTLP
	// exporter queue and dropped once that queue overflows. The same window exists in reverse when SignalControl is
	// disabled.
	//
	// When assembling the desired state for deletion, the SignalControl resources are always included, no matter
	// whether SignalControl is currently active: otherwise they would be orphaned when SignalControl is disabled or
	// the operator configuration resource is removed.
	if forDeletion || config.signalControlGatewayActive() {
		signalControlCollectorConfigMap, err := assembleSignalControlCollectorConfigMap(
			config,
			monitoredNamespaces,
			forDeletion,
		)
		if err != nil {
			return desiredState, err
		}
		desiredState = append(desiredState, addCommonMetadata(signalControlCollectorConfigMap))
		desiredState = append(desiredState, addCommonMetadata(assembleSignalControlCollectorService(config)))
		desiredState = append(
			desiredState, addCommonMetadata(assembleSignalControlCollectorPodDisruptionBudget(config)))
		signalControlCollectorDeployment, err := assembleSignalControlCollectorDeployment(config, extraConfig)
		if err != nil {
			return desiredState, err
		}
		desiredState = append(desiredState, addCommonMetadata(signalControlCollectorDeployment))
	}

	// In SCE-only mode, the producer collectors are not deployed. They are still included in the desired state for
	// deletion, so that they are removed when SCE-only mode is enabled for an existing installation.
	if !forDeletion && !config.deploysProducerCollectors() {
		return desiredState, nil
	}

	// The operator-managed service account stays in the desired state for deletion, so that it is removed when the
	// daemonset switches to an external service account.
	if forDeletion || !config.usesExternalDaemonSetServiceAccount() {
		desiredState = append(desiredState, addCommonMetadata(assembleServiceAccountForDaemonSet(config)))
	}
	daemonSetCollectorConfigMap, err := assembleDaemonSetCollectorConfigMap(
		config,
		monitoredNamespaces,
		namespacesWithLogCollection,
		namespacesWithPrometheusScraping,
		filters,
		transforms,
		targetAllocatorMtlsConfig,
		forDeletion,
	)
	if err != nil {
		return desiredState, err
	}
	desiredState = append(desiredState, addCommonMetadata(daemonSetCollectorConfigMap))
	if forDeletion || !config.usesOffsetStorageVolume() || config.KeepFilelogOffsetsConfigMap {
		desiredState = append(desiredState, addCommonMetadata(assembleFilelogOffsetsConfigMap(config)))
	}
	desiredState = append(desiredState, addCommonMetadata(assembleClusterRoleForDaemonSet(config)))
	desiredState = append(desiredState, addCommonMetadata(assembleClusterRoleBindingForDaemonSet(config)))
	desiredState = append(desiredState, addCommonMetadata(assembleRole(config)))
	desiredState = append(desiredState, addCommonMetadata(assembleRoleBinding(config)))
	desiredState = append(desiredState, addCommonMetadata(assembleService(config)))
	collectorDaemonSet, err := assembleCollectorDaemonSet(config, extraConfig)
	if err != nil {
		return desiredState, err
	}
	desiredState = append(desiredState, addCommonMetadata(collectorDaemonSet))

	if config.KubernetesInfrastructureMetricsCollectionEnabled ||
		len(namespacesWithEventCollection) > 0 ||
		len(namespacesWithKubernetesObjectCollection) > 0 {
		desiredState = append(desiredState, addCommonMetadata(assembleServiceAccountForDeployment(config)))
		desiredState = append(desiredState, addCommonMetadata(assembleClusterRoleForDeployment(config)))
		desiredState = append(desiredState, addCommonMetadata(assembleClusterRoleBindingForDeployment(config)))
		if forDeletion || config.deploymentCollectorUsesLeaderElection() {
			desiredState = append(desiredState, addCommonMetadata(assembleRoleForDeployment(config)))
			desiredState = append(desiredState, addCommonMetadata(assembleRoleBindingForDeployment(config)))
			desiredState = append(desiredState, addCommonMetadata(assembleCollectorDeploymentPodDisruptionBudget(config)))
		}
		deploymentCollectorConfigMap, err := assembleDeploymentCollectorConfigMap(
			config,
			monitoredNamespaces,
			namespacesWithEventCollection,
			namespacesWithKubernetesObjectCollection,
			filters,
			transforms,
			forDeletion,
		)
		if err != nil {
			return desiredState, err
		}
		desiredState = append(desiredState, addCommonMetadata(deploymentCollectorConfigMap))
		collectorDeployment, err := assembleCollectorDeployment(config, extraConfig)
		if err != nil {
			return desiredState, err
		}
		desiredState = append(desiredState, addCommonMetadata(collectorDeployment))
	}

	return desiredState, nil
}

func assembleServiceAccountForDaemonSet(config *oTelColConfig) *corev1.ServiceAccount {
	return &corev1.ServiceAccount{
		TypeMeta: metav1.TypeMeta{
			Kind:       "ServiceAccount",
			APIVersion: util.K8sApiVersionCoreV1,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      daemonsetServiceAccountName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
			Labels:    labels(false),
		},
	}
}

func assembleFilelogOffsetsConfigMap(config *oTelColConfig) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		TypeMeta: metav1.TypeMeta{
			Kind:       "ConfigMap",
			APIVersion: util.K8sApiVersionCoreV1,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      FilelogReceiverOffsetsConfigMapName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
			Labels:    labels(false),
		},
	}
}

func assembleRole(config *oTelColConfig) *rbacv1.Role {
	return &rbacv1.Role{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Role",
			APIVersion: rbacApiVersion,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      roleName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
			Labels:    labels(false),
		},
		Rules: []rbacv1.PolicyRule{
			{
				APIGroups: []string{""},
				Resources: []string{"configmaps"},
				Verbs:     []string{"get", "watch", "list", "update", "patch"},
			},
		},
	}
}

func assembleRoleBinding(config *oTelColConfig) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{
		TypeMeta: metav1.TypeMeta{
			Kind:       "RoleBinding",
			APIVersion: rbacApiVersion,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      roleBindingName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
			Labels:    labels(false),
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacApiGroup,
			Kind:     "Role",
			Name:     roleName(config.NamePrefix),
		},
		Subjects: []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      config.collectorDaemonSetServiceAccountName(),
			Namespace: config.OperatorNamespace,
		}},
	}
}

func assembleClusterRoleForDaemonSet(config *oTelColConfig) *rbacv1.ClusterRole {
	rules := []rbacv1.PolicyRule{
		// See the following links for more information on required permissions:
		// - https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/receiver/kubeletstatsreceiver/README.md#role-based-access-control
		// - https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/processor/k8sattributesprocessor/README.md#cluster-scoped-rbac
		// - The prometheusreceiver
		//   (https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/receiver/prometheusreceiver/README.md)
		//   also requires permissions (depending on the configured scrape_configs) but has no dedicated
		//   documentation on that.
		{
			APIGroups: []string{""},
			Resources: []string{
				"pods",
				"namespaces",
				"nodes",
				"configmaps",
				// required for Kubelet Metrics/Kubeletstats receiver and resourcedetection processor
				"nodes/stats",
				"persistentvolumes",
				"persistentvolumeclaims",
				// required for Prometheus receiver
				"endpoints",
				"services",
			},
			Verbs: []string{"get", "watch", "list"},
		},
	}
	if config.KubeletPodsEndpointSubresource != "" {
		rules = append(rules, rbacv1.PolicyRule{
			APIGroups: []string{""},
			// required for Kubeletstats receiver ({request|limit}_utilization metrics), and extra_metadata_labels.
			Resources: []string{config.KubeletPodsEndpointSubresource},
			Verbs:     []string{"get"},
		})
	}
	rules = append(rules,
		rbacv1.PolicyRule{
			APIGroups: []string{"apps"},
			Resources: []string{"daemonsets", "deployments", "replicasets", "statefulsets"},
			Verbs:     []string{"get", "watch", "list"},
		},
		rbacv1.PolicyRule{
			APIGroups: []string{"batch"},
			Resources: []string{"jobs"},
			Verbs:     []string{"get", "watch", "list"},
		},
		rbacv1.PolicyRule{
			APIGroups: []string{"extensions"},
			Resources: []string{"replicasets"},
			Verbs:     []string{"get", "watch", "list"},
		},
		rbacv1.PolicyRule{
			// Required for the EKS resource detector, to read the config map aws-auth in the namespace kube-system.
			APIGroups:     []string{""},
			Resources:     []string{"configmaps"},
			Verbs:         []string{"get"},
			ResourceNames: []string{"kube-system/aws-auth"},
		},
	)
	return &rbacv1.ClusterRole{
		TypeMeta: metav1.TypeMeta{
			Kind:       "ClusterRole",
			APIVersion: rbacApiVersion,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:   DaemonSetClusterRoleName(config.NamePrefix),
			Labels: labels(false),
		},
		Rules: rules,
	}
}

// kubeletPodsEndpointSubresource returns the node subresource the collector daemonset needs to call the kubelet's /pods
// endpoint with its service account token (empty if none), plus the reason. kubeConfig and serviceAccount with an
// endpoint path keep nodes/proxy, since they go through a proxy like the API server's node proxy, which checks it.
func kubeletPodsEndpointSubresource(
	isGkeAutopilot bool,
	kubeletStatsReceiverConfig util.KubeletStatsReceiverConfig,
	minimumKubeletVersionInfo cluster.KubernetesVersionInfo,
) (string, string) {
	authType := kubeletStatsReceiverConfig.AuthType
	switch {
	case !kubeletStatsReceiverConfig.Enabled:
		return "", "the kubeletstats receiver is disabled"
	case isGkeAutopilot:
		return "", "the kubeletstats receiver does not call this endpoint on GKE Autopilot"
	case authType == kubeletStatsAuthTypeNone || authType == kubeletStatsAuthTypeTls:
		return "", fmt.Sprintf("the kubeletstats receiver does not use the service account token (auth_type %s)", authType)
	case authType != kubeletStatsAuthTypeServiceAccount:
		return nodesProxySubresource, fmt.Sprintf("the kubeletstats receiver uses auth_type %s", authType)
	case endpointHasPath(kubeletStatsReceiverConfig.Endpoint):
		return nodesProxySubresource, fmt.Sprintf(
			"the kubeletstats receiver endpoint %s has a path, which indicates a proxy like the API server's node proxy",
			kubeletStatsReceiverConfig.Endpoint)
	case cluster.AllKubeletsAuthorizePodsViaNodesPods(minimumKubeletVersionInfo):
		return nodesPodsSubresource, fmt.Sprintf(
			"the minimum kubelet version among the cluster's nodes is %s", minimumKubeletVersionInfo)
	case !minimumKubeletVersionInfo.Detected:
		return nodesProxySubresource, "the minimum kubelet version among the cluster's nodes is not known (yet), " +
			"nodes/pods is only sufficient if all kubelets are on version 1.36 or newer"
	default:
		return nodesProxySubresource, fmt.Sprintf("the minimum kubelet version among the cluster's nodes is %s, "+
			"nodes/pods is only sufficient if all kubelets are on version 1.36 or newer", minimumKubeletVersionInfo)
	}
}

// endpointHasPath reports whether anything follows the first / after the scheme of the kubeletstats receiver endpoint.
// Like the receiver, it only recognizes the schemes https:// and http://. The endpoint is not parsed as a URL, since it
// may contain placeholders like ${env:K8S_NODE_IP}.
func endpointHasPath(endpoint string) bool {
	endpoint = strings.TrimPrefix(strings.TrimPrefix(endpoint, "https://"), "http://")
	_, path, hasPath := strings.Cut(endpoint, "/")
	return hasPath && path != ""
}

func assembleClusterRoleBindingForDaemonSet(config *oTelColConfig) *rbacv1.ClusterRoleBinding {
	return &rbacv1.ClusterRoleBinding{
		TypeMeta: metav1.TypeMeta{
			Kind:       "ClusterRoleBinding",
			APIVersion: rbacApiVersion,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:   DaemonSetClusterRoleBindingName(config.NamePrefix),
			Labels: labels(false),
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacApiGroup,
			Kind:     "ClusterRole",
			Name:     DaemonSetClusterRoleName(config.NamePrefix),
		},
		Subjects: []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      config.collectorDaemonSetServiceAccountName(),
			Namespace: config.OperatorNamespace,
		}},
	}
}

func assembleService(config *oTelColConfig) *corev1.Service {
	return &corev1.Service{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Service",
			APIVersion: util.K8sApiVersionCoreV1,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServiceName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
			Labels:    serviceLabels(),
		},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP,
			Ports: []corev1.ServicePort{
				{
					Name:        "otlp",
					Port:        otlpGrpcPort,
					TargetPort:  intstr.FromInt32(otlpGrpcPort),
					Protocol:    corev1.ProtocolTCP,
					AppProtocol: new("grpc"),
				},
				{
					Name:       "otlp-http",
					Port:       otlpHttpPort,
					TargetPort: intstr.FromInt32(otlpHttpPort),
					Protocol:   corev1.ProtocolTCP,
				},
			},
			Selector: map[string]string{
				util.AppKubernetesIoNameLabel:      appKubernetesIoNameValue,
				util.AppKubernetesIoInstanceLabel:  appKubernetesIoInstanceValue,
				util.AppKubernetesIoComponentLabel: daemonSetServiceComponent,
			},
			InternalTrafficPolicy: ptr.To(corev1.ServiceInternalTrafficPolicyLocal),
		},
	}
}

func assembleCollectorDaemonSet(config *oTelColConfig, extraConfig util.ExtraConfig) (*appsv1.DaemonSet, error) {
	daemonSetName := DaemonSetName(config.NamePrefix)
	workloadNameEnvVar := corev1.EnvVar{
		Name:  "K8S_DAEMONSET_NAME",
		Value: daemonSetName,
	}

	targetAllocatorMtlsConfig := TargetAllocatorMtlsConfig{
		Enabled:              extraConfig.TargetAllocatorMtlsEnabled,
		ClientCertSecretName: extraConfig.TargetAllocatorMtlsClientCertSecretName,
	}

	volumes, filelogOffsetsVolume := assembleCollectorDaemonSetVolumes(config, configMapItems, targetAllocatorMtlsConfig)
	collectorContainer, err := assembleDaemonSetCollectorContainer(
		config,
		workloadNameEnvVar,
		filelogOffsetsVolume,
		extraConfig.CollectorDaemonSetCollectorContainerResources,
		targetAllocatorMtlsConfig,
		extraConfig.DaemonSetProbes,
	)
	if err != nil {
		return nil, err
	}

	podSpec := corev1.PodSpec{
		Tolerations:        extraConfig.DaemonSetTolerations,
		ServiceAccountName: config.collectorDaemonSetServiceAccountName(),
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot: new(true),
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
			RunAsUser:      new(defaultUser),
			RunAsGroup:     new(defaultGroup),
			Sysctls:        extraConfig.DaemonSetSysctls,
			SELinuxOptions: extraConfig.DaemonSetSELinuxOptions,
		},
		// This setting is required to enable the configuration reloader process to send Unix signals to the
		// collector process.
		ShareProcessNamespace: new(true),

		Containers: []corev1.Container{
			collectorContainer,
			assembleConfigurationReloaderContainer(
				config,
				workloadNameEnvVar,
				extraConfig.CollectorDaemonSetConfigurationReloaderContainerResources,
			),
		},
		Volumes:     volumes,
		HostNetwork: false,
	}

	if config.usesOffsetStorageVolume() {
		// Volume file systems by default often belong to root:root, without write permissions for other users.
		// When the otel collector container starts and tries to create the directory for file log offsets within the
		// volume, it might fail because it does not have the required permissions to create the directory. To avoid
		// that, we create the directory in an init container and hand ownership over to the user that the collector
		// process is running under.
		podSpec.InitContainers = []corev1.Container{
			assembleFileLogVolumeOwnershipInitContainer(config, filelogOffsetsVolume),
		}
		if config.MigrateFilelogOffsetsFromConfigMap {
			podSpec.InitContainers = append(
				podSpec.InitContainers,
				assembleFileLogOffsetMigrateInitContainer(
					config,
					workloadNameEnvVar,
					extraConfig.CollectorDaemonSetFileLogOffsetSyncContainerResources,
					filelogOffsetsVolume,
				),
			)
		}
	} else {
		podSpec.InitContainers = []corev1.Container{
			assembleFileLogOffsetSyncInitContainer(
				config,
				workloadNameEnvVar,
				extraConfig.CollectorDaemonSetFileLogOffsetSyncContainerResources,
			),
		}
		podSpec.Containers = append(
			podSpec.Containers,
			assembleFileLogOffsetSyncContainer(
				config,
				workloadNameEnvVar,
				extraConfig.CollectorDaemonSetFileLogOffsetSyncContainerResources,
			),
		)
	}

	if extraConfig.DaemonSetNodeAffinity != nil {
		podSpec.Affinity = &corev1.Affinity{
			NodeAffinity: extraConfig.DaemonSetNodeAffinity,
		}
	}

	priorityClassName := strings.TrimSpace(extraConfig.CollectorDaemonSetPriorityClassName)
	if priorityClassName != "" {
		podSpec.PriorityClassName = priorityClassName
	}

	templateLabels := addGkeAutopilotAllowlistMatchLabel(config, daemonSetMatchLabels, gkeAutopilotAllowlistLabelDaemonsetValue)
	collectorDaemonSet := &appsv1.DaemonSet{
		TypeMeta: util.K8sTypeMetaDaemonSet,
		ObjectMeta: metav1.ObjectMeta{
			Name:        daemonSetName,
			Namespace:   config.OperatorNamespace,
			Labels:      util.MergeMaps(labels(true), extraConfig.CollectorDaemonSetLabels),
			Annotations: util.MergeMaps(nil, extraConfig.CollectorDaemonSetAnnotations),
		},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels: daemonSetMatchLabels,
			},
			UpdateStrategy: appsv1.DaemonSetUpdateStrategy{
				Type: appsv1.RollingUpdateDaemonSetStrategyType,
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      util.MergeMaps(templateLabels, extraConfig.CollectorDaemonSetPodLabels),
					Annotations: util.MergeMaps(daemonSetPodTemplateAnnotations(config), extraConfig.CollectorDaemonSetPodAnnotations),
				},
				Spec: podSpec,
			},
		},
	}

	if config.SelfMonitoringConfiguration.SelfMonitoringEnabled {
		err = selfmonitoringapiaccess.EnableSelfMonitoringInDaemonSet(
			collectorDaemonSet,
			config.SelfMonitoringConfiguration,
			config.Images.GetOperatorVersion(),
			config.DevelopmentMode,
			openTelemetryCollector,
		)
		if err != nil {
			return nil, err
		}
	}

	return collectorDaemonSet, nil
}

func daemonSetPodTemplateAnnotations(config *oTelColConfig) map[string]string {
	annotations := exportTlsPodTemplateAnnotations(config)
	if config.TargetAllocatorMtlsCaSha != "" {
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[targetAllocatorMtlsCaShaAnnotation] = config.TargetAllocatorMtlsCaSha
	}
	return annotations
}

func exportTlsPodTemplateAnnotations(config *oTelColConfig) map[string]string {
	if config.ExportTlsCaSha == "" {
		return nil
	}
	return map[string]string{exportTlsCaShaAnnotation: config.ExportTlsCaSha}
}

// exportTlsFiles returns the certificate and key files of all exporters that have tls settings.
func exportTlsFiles(config *oTelColConfig) []exporterTlsFile {
	var files []exporterTlsFile
	for _, exporter := range config.Exporters.allExporters() {
		if exporter.Tls != nil {
			files = append(files, exporter.Tls.files()...)
		}
	}
	return files
}

// exportTlsVolume returns the projected volume with the certificate files of all exporters that have tls settings, or
// nil if there are none.
func exportTlsVolume(config *oTelColConfig) *corev1.Volume {
	files := exportTlsFiles(config)
	if len(files) == 0 {
		return nil
	}
	sources := make([]corev1.VolumeProjection, 0, len(files))
	for _, file := range files {
		if file.SecretKeyRef != nil {
			sources = append(sources, corev1.VolumeProjection{
				Secret: &corev1.SecretProjection{
					LocalObjectReference: corev1.LocalObjectReference{Name: file.SecretKeyRef.Name},
					Items:                []corev1.KeyToPath{{Key: file.SecretKeyRef.Key, Path: file.Path}},
				},
			})
		} else if file.ConfigMapKeyRef != nil {
			sources = append(sources, corev1.VolumeProjection{
				ConfigMap: &corev1.ConfigMapProjection{
					LocalObjectReference: corev1.LocalObjectReference{Name: file.ConfigMapKeyRef.Name},
					Items:                []corev1.KeyToPath{{Key: file.ConfigMapKeyRef.Key, Path: file.Path}},
				},
			})
		}
	}
	return &corev1.Volume{
		Name: exportTlsVolumeName,
		VolumeSource: corev1.VolumeSource{
			Projected: &corev1.ProjectedVolumeSource{Sources: sources},
		},
	}
}

var exportTlsVolumeMount = corev1.VolumeMount{
	Name:      exportTlsVolumeName,
	MountPath: exportTlsVolumeDir,
	ReadOnly:  true,
}

// addExportTlsFiles mounts the volume from exportTlsVolume into a collector container and adds the environment variables
// with the file paths that the collector configuration references. Only use it for pods that have this volume.
func addExportTlsFiles(
	config *oTelColConfig,
	volumeMounts []corev1.VolumeMount,
	env []corev1.EnvVar,
) ([]corev1.VolumeMount, []corev1.EnvVar) {
	files := exportTlsFiles(config)
	if len(files) == 0 {
		return volumeMounts, env
	}
	volumeMounts = append(volumeMounts, exportTlsVolumeMount)
	for _, file := range files {
		env = append(env, corev1.EnvVar{Name: file.EnvVarName, Value: filepath.Join(exportTlsVolumeDir, file.Path)})
	}
	return volumeMounts, env
}

func assembleFileLogOffsetSyncContainer(
	config *oTelColConfig,
	workloadNameEnvVar corev1.EnvVar,
	resourceRequirements util.ResourceRequirementsWithGoMemLimit,
) corev1.Container {
	filelogOffsetSyncContainer := corev1.Container{
		Name: fileLogOffsetSync,
		Args: []string{"--mode=sync"},
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			RunAsNonRoot:             new(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		},
		Image: config.Images.FilelogOffsetSyncImage,
		Env: []corev1.EnvVar{
			{
				Name:  "GOMEMLIMIT",
				Value: resourceRequirements.EffectiveGoMemLimitPercent(util.GoMemLimitDefaultPercent),
			},
			{
				Name:  "K8S_CONFIGMAP_NAMESPACE",
				Value: config.OperatorNamespace,
			},
			{
				Name:  "K8S_CONFIGMAP_NAME",
				Value: FilelogReceiverOffsetsConfigMapName(config.NamePrefix),
			},
			{
				Name:  "FILELOG_OFFSET_DIRECTORY_PATH",
				Value: offsetsDirPath,
			},
			{
				Name:  "K8S_CLUSTER_UID",
				Value: string(config.PseudoClusterUid),
			},
			{
				Name:  "K8S_CLUSTER_NAME",
				Value: config.ClusterName,
			},
			k8sNodeNameEnvVar,
			namespaceEnvVar,
			workloadNameEnvVar,
			k8sPodUidEnvVar,
			k8sPodNameEnvVar,
		},
		Resources:    resourceRequirements.ToResourceRequirements(),
		VolumeMounts: []corev1.VolumeMount{defaultFilelogReceiverOffsetsVolumeMount},
	}
	if config.EnableProfExtension {
		filelogOffsetSyncContainer.Env = append(filelogOffsetSyncContainer.Env, corev1.EnvVar{
			Name:  common.PprofPortEnvVarName,
			Value: fileLogOffsetSyncPprofPort,
		})
	}
	if config.Images.FilelogOffsetSyncImagePullPolicy != "" {
		filelogOffsetSyncContainer.ImagePullPolicy = config.Images.FilelogOffsetSyncImagePullPolicy
	}
	return filelogOffsetSyncContainer
}

func assembleCollectorDaemonSetVolumes(
	config *oTelColConfig,
	configMapItems []corev1.KeyToPath,
	targetAllocatorMtlsConfig TargetAllocatorMtlsConfig,
) ([]corev1.Volume, corev1.Volume) {
	var filelogOffsetsVolume corev1.Volume
	if config.usesOffsetStorageVolume() {
		filelogOffsetsVolume = *config.OffsetStorageVolume
	} else {
		offsetsVolumeSizeLimit := resource.MustParse("10M")
		filelogOffsetsVolume = corev1.Volume{
			Name: "filelogreceiver-offsets",
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					SizeLimit: &offsetsVolumeSizeLimit,
				},
			},
		}
	}

	pidFileVolumeSizeLimit := resource.MustParse("1M")
	volumes := []corev1.Volume{
		filelogOffsetsVolume,
		{
			Name: "node-pod-logs",
			VolumeSource: corev1.VolumeSource{
				HostPath: &corev1.HostPathVolumeSource{
					Path: "/var/log/pods/",
				},
			},
		},
		{
			Name: pidFileVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					SizeLimit: &pidFileVolumeSizeLimit,
				},
			},
		},
	}

	if !config.CompressConfigMap {
		volumes = append(volumes, corev1.Volume{
			Name: collectorConfigMapVolumeNamePlainText,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: DaemonSetCollectorConfigConfigMapName(config.NamePrefix),
					},
					Items: configMapItems,
				},
			},
		})
	} else {
		volumes = append(
			volumes,
			corev1.Volume{
				Name: collectorConfigMapCompressedVolumeName,
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: DaemonSetCollectorConfigConfigMapName(config.NamePrefix),
						},
						Items: configMapItems,
					},
				},
			},
			corev1.Volume{
				Name: collectorConfigMapDecompressedVolumeName,
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{
						SizeLimit: new(resource.MustParse(collectorConfigMapDecompressedVolumeSizeLimit)),
					},
				},
			},
		)
	}

	if !config.IsGkeAutopilot {
		// On Docker desktop and other runtimes using docker, the files in /var/log/pods are symlinked to this folder.
		// (In GKE Autopilot we know for sure that /var/lib/docker/containers does not exist, so there is no need to
		// mount it.)
		volumes = append(volumes, corev1.Volume{
			Name: "node-docker-container-logs",
			VolumeSource: corev1.VolumeSource{
				HostPath: &corev1.HostPathVolumeSource{
					Path: "/var/lib/docker/containers",
				},
			},
		})
	}

	if config.UseHostMetricsReceiver {
		// Mounting the entire host file system is required for the hostmetrics receiver, see
		// https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/receiver/hostmetricsreceiver/README.md#collecting-host-metrics-from-inside-a-container-linux-only
		volumes = append(volumes, corev1.Volume{
			Name: "hostfs",
			VolumeSource: corev1.VolumeSource{
				HostPath: &corev1.HostPathVolumeSource{
					Path: "/",
				},
			},
		})
	}

	if targetAllocatorMtlsConfig.Enabled {
		volumes = append(volumes, corev1.Volume{
			Name: targetAllocatorCertsVolumeName,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: targetAllocatorMtlsConfig.ClientCertSecretName,
				},
			},
		})
	}

	if tlsVolume := exportTlsVolume(config); tlsVolume != nil {
		volumes = append(volumes, *tlsVolume)
	}

	return volumes, filelogOffsetsVolume
}

// reservoirStorageMargin is the multiplicative headroom applied to the reservoir's max_disk_bytes when
// deriving the Kubernetes storage size limit and ephemeral-storage request. The reservoir's actual on-disk
// usage can exceed max_disk_bytes (per-shard division, active files that cannot be evicted, and eviction
// running only on the rotation interval), so the requested storage must be larger than the cap itself.
const reservoirStorageMargin = 1.25

// reservoirDefaultMaxDiskBytes is the fallback used when the Dash0SignalControl resource does not specify
// a reservoir max_disk_bytes (matches the +kubebuilder:default of "1Gi").
const reservoirDefaultMaxDiskBytes int64 = 1024 * 1024 * 1024 // 1Gi

// reservoirMaxDiskBytesFloor is the minimum accepted reservoir max_disk_bytes. Smaller values are clamped to
// this floor to keep the reservoir functional.
const reservoirMaxDiskBytesFloor int64 = 64 * 1024 * 1024 // 64Mi

// reservoirDerivedStorage returns the Kubernetes storage quantity derived from the reservoir's
// max_disk_bytes by applying reservoirStorageMargin. All sampling paths share a single dash0sampling
// processor (one reservoir), so no per-namespace scaling is applied.
func reservoirDerivedStorage(maxDiskBytes int64) resource.Quantity {
	derived := int64(math.Ceil(float64(maxDiskBytes) * reservoirStorageMargin))
	return *resource.NewQuantity(derived, resource.BinarySI)
}

func assembleCollectorDaemonSetVolumeMounts(
	config *oTelColConfig,
	filelogOffsetsVolume corev1.Volume,
	targetAllocatorMtlsConfig TargetAllocatorMtlsConfig,
) []corev1.VolumeMount {
	var filelogOffsetVolumeMount corev1.VolumeMount
	if config.usesOffsetStorageVolume() {
		filelogOffsetVolumeMount = createVolumeMountForUserProvidedFileLogOffsetVolume(filelogOffsetsVolume)
	} else {
		filelogOffsetVolumeMount = defaultFilelogReceiverOffsetsVolumeMount
	}
	var volumeMounts []corev1.VolumeMount
	if config.CompressConfigMap {
		volumeMounts = []corev1.VolumeMount{collectorConfigCompressedVolumeMount, collectorConfigDecompressedVolumeMount}
	} else {
		volumeMounts = []corev1.VolumeMount{collectorConfigPlainTextVolumeMount}
	}
	volumeMounts = append(
		volumeMounts,
		collectorPidFileMountRW,
		corev1.VolumeMount{
			Name:      "node-pod-logs",
			MountPath: "/var/log/pods",
			ReadOnly:  true,
		},
		filelogOffsetVolumeMount,
	)
	if !config.IsGkeAutopilot {
		// This volume mount is only useful for Docker Desktop and similar container runtimes. In GKE Autopilot we know
		// for sure that /var/lib/docker/containers does not exist, so there is no need to mount it.
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      "node-docker-container-logs",
			MountPath: "/var/lib/docker/containers",
			ReadOnly:  true,
		})
	}

	if config.UseHostMetricsReceiver {
		// Mounting the entire host file system is required for the hostmetrics receiver, see
		// https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/receiver/hostmetricsreceiver/README.md#collecting-host-metrics-from-inside-a-container-linux-only
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:             "hostfs",
			MountPath:        "/hostfs",
			ReadOnly:         true,
			MountPropagation: ptr.To(corev1.MountPropagationHostToContainer),
		})
	}

	if targetAllocatorMtlsConfig.Enabled {
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      targetAllocatorCertsVolumeName,
			MountPath: targetAllocatorCertsVolumeDir,
		})
	}

	return volumeMounts
}

func createVolumeMountForUserProvidedFileLogOffsetVolume(filelogOffsetsVolume corev1.Volume) corev1.VolumeMount {
	return corev1.VolumeMount{
		Name:        filelogOffsetsVolume.Name,
		MountPath:   offsetsDirPath,
		ReadOnly:    false,
		SubPathExpr: "$(K8S_NODE_NAME)",
	}
}

func assembleCollectorArgs(featureGates []string) []string {
	collectorArgs := []string{
		"--config=file:" + collectorConfigurationFilePath,
	}
	if len(featureGates) > 0 {
		collectorArgs = append(collectorArgs, "--feature-gates="+strings.Join(featureGates, ","))
	}
	return collectorArgs
}

// assembleCollectorEnvVars builds the environment for a collector container. withSignalControlAuthToken must only be
// set for the SignalControl collector: it is the only workload whose configuration references
// DASH0_SIGNAL_CONTROL_AUTH_TOKEN, and the token should not be spread to workloads that do not need it.
func assembleCollectorEnvVars(
	config *oTelColConfig,
	workloadNameEnvVar corev1.EnvVar,
	goMemLimit string,
	withSignalControlAuthToken bool,
) ([]corev1.EnvVar, error) {
	collectorEnv := []corev1.EnvVar{
		{
			Name: "K8S_POD_IP",
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{
					FieldPath: "status.podIP",
				},
			},
		},
		k8sNodeIpEnvVar,
		k8sNodeNameEnvVar,
		namespaceEnvVar,
		workloadNameEnvVar,
		k8sPodUidEnvVar,
		k8sPodNameEnvVar,
		{
			Name:  "DASH0_COLLECTOR_PID_FILE",
			Value: collectorPidFilePath,
		},
		{
			Name:  "GOMEMLIMIT",
			Value: goMemLimit,
		},
	}

	for _, export := range config.Exporters.allExporters() {
		if auth := export.Authorization; auth != nil {
			authTokenEnvVar, err := util.CreateEnvVarForAuthorization(
				auth.Authorization,
				auth.EnvVarName,
			)
			if err != nil {
				return nil, err
			}
			collectorEnv = append(collectorEnv, authTokenEnvVar)
		}
		for _, headerEnvVar := range export.HeaderEnvVars {
			secretEnvVar, err := util.CreateEnvVarForSecretKeySelector(
				headerEnvVar.SecretKeyRef,
				headerEnvVar.EnvVarName,
			)
			if err != nil {
				return nil, err
			}
			collectorEnv = append(collectorEnv, secretEnvVar)
		}
	}

	if withSignalControlAuthToken && config.SignalControl.Enabled {
		// The SignalControl settings extension authenticates against the control plane API and is used by both the
		// sampling processor and the spam filter, so the token is emitted whenever SignalControl is enabled.
		// Uses Kubernetes dependent variable expansion: $(VAR_NAME) references the exporter auth token env var
		// defined earlier in this container's env list. The referenced env var (e.g., OTELCOL_AUTH_TOKEN_DEFAULT_0)
		// must appear before this one.
		collectorEnv = append(collectorEnv,
			corev1.EnvVar{
				Name:  "DASH0_SIGNAL_CONTROL_AUTH_TOKEN",
				Value: fmt.Sprintf("$(%s)", config.SignalControl.AuthEnvVar),
			},
		)
	}

	return collectorEnv, nil
}

func assembleDaemonSetCollectorContainer(
	config *oTelColConfig,
	workloadNameEnvVar corev1.EnvVar,
	filelogOffsetsVolume corev1.Volume,
	resourceRequirements util.ResourceRequirementsWithGoMemLimit,
	targetAllocatorMtlsConfig TargetAllocatorMtlsConfig,
	probes util.CollectorProbes,
) (corev1.Container, error) {
	collectorVolumeMounts := assembleCollectorDaemonSetVolumeMounts(config, filelogOffsetsVolume, targetAllocatorMtlsConfig)
	collectorEnv, err := assembleCollectorEnvVars(config, workloadNameEnvVar, resourceRequirements.EffectiveGoMemLimit(), false)
	if err != nil {
		return corev1.Container{}, err
	}
	collectorVolumeMounts, collectorEnv = addExportTlsFiles(config, collectorVolumeMounts, collectorEnv)

	collectorResources := resourceRequirements.ToResourceRequirements()

	otlpPort := corev1.ContainerPort{
		Name:          "otlp",
		Protocol:      corev1.ProtocolTCP,
		ContainerPort: otlpGrpcPort,
	}
	httpPort := corev1.ContainerPort{
		Name:          "otlp-http",
		Protocol:      corev1.ProtocolTCP,
		ContainerPort: otlpHttpPort,
	}
	if !config.DisableHostPorts {
		otlpPort.HostPort = config.OtlpGrpcHostPort
		httpPort.HostPort = config.OtlpHttpHostPort
	}

	var featureGates []string
	if config.ProfilingEnabled {
		featureGates = append(featureGates, profilesSupportFeatureGate)
	}
	if config.K8sAttributesShareProcessor {
		featureGates = append(featureGates, k8sAttributesShareProcessorFeatureGate)
	}
	// Keeps the legacy container.image.tag attribute next to container.image.tags.
	featureGates = append(featureGates, disableK8sAttributesDontEmitV0K8sConventionsFeatureGate)
	collectorArgs := assembleCollectorArgs(featureGates)

	collectorContainer := corev1.Container{
		Name: openTelemetryCollector,
		Args: collectorArgs,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			RunAsNonRoot:             new(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		},
		Image:          config.collectorImage(),
		Ports:          []corev1.ContainerPort{otlpPort, httpPort},
		Env:            collectorEnv,
		LivenessProbe:  WithProbeHandler(probes.Liveness),
		StartupProbe:   WithProbeHandler(probes.Startup),
		ReadinessProbe: WithProbeHandler(probes.Readiness),
		Resources:      collectorResources,
		VolumeMounts:   collectorVolumeMounts,
	}
	if pullPolicy := config.collectorImagePullPolicy(); pullPolicy != "" {
		collectorContainer.ImagePullPolicy = pullPolicy
	}
	return collectorContainer, nil
}

func assembleConfigurationReloaderContainer(
	config *oTelColConfig,
	workloadNameEnvVar corev1.EnvVar,
	resourceRequirements util.ResourceRequirementsWithGoMemLimit,
) corev1.Container {
	collectorPidFileMountRO := collectorPidFileMountRW
	collectorPidFileMountRO.ReadOnly = true

	var reloaderVolumeMounts []corev1.VolumeMount
	reloaderArgs := []string{
		"--pidfile=" + collectorPidFilePath,
	}

	if config.CompressConfigMap {
		reloaderArgs = append(reloaderArgs, "--decompressedoutput="+collectorConfigurationFilePath)
		reloaderVolumeMounts = []corev1.VolumeMount{
			collectorConfigCompressedVolumeMount,
			collectorConfigDecompressedVolumeMount,
			collectorPidFileMountRO,
		}
	} else {
		reloaderVolumeMounts = []corev1.VolumeMount{
			collectorConfigPlainTextVolumeMount,
			collectorPidFileMountRO,
		}
	}

	checkFrequency := "--frequency=5s"
	if config.AutoNamespaceMonitoringEnabled {
		// With AutoNamespaceMonitoringEnabled, a lot of namespaces are sometimes added en-masse (for example when the
		// namespace watch starts). We do not want to churn the collector pipelines over and over.
		checkFrequency = "--frequency=60s"
	}
	reloaderArgs = append(reloaderArgs, checkFrequency)

	if config.CompressConfigMap {
		reloaderArgs = append(reloaderArgs, collectorConfigCompressedFilePath)
	} else {
		reloaderArgs = append(reloaderArgs, collectorConfigurationFilePath)
	}

	configurationReloaderContainer := corev1.Container{
		Name: configReloader,
		Args: reloaderArgs,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			RunAsNonRoot:             new(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		},
		Image: config.Images.ConfigurationReloaderImage,
		Env: []corev1.EnvVar{
			{
				Name:  util.EnvVarGoMemLimit,
				Value: resourceRequirements.EffectiveGoMemLimitPercent(util.GoMemLimitDefaultPercent),
			},
			{
				Name:  "K8S_CLUSTER_UID",
				Value: string(config.PseudoClusterUid),
			},
			{
				Name:  "K8S_CLUSTER_NAME",
				Value: config.ClusterName,
			},
			k8sNodeNameEnvVar,
			namespaceEnvVar,
			workloadNameEnvVar,
			k8sPodUidEnvVar,
			k8sPodNameEnvVar,
			{
				Name: "DASH0_POD_IP",
				ValueFrom: &corev1.EnvVarSource{
					FieldRef: &corev1.ObjectFieldSelector{
						FieldPath: "status.podIP",
					},
				},
			},
			{
				Name:  "DASH0_COLLECTOR_HEALTH_CHECK_PORT",
				Value: strconv.Itoa(probesHttpPort),
			},
		},
		Resources:    resourceRequirements.ToResourceRequirements(),
		VolumeMounts: reloaderVolumeMounts,
	}
	if config.EnableProfExtension {
		configurationReloaderContainer.Env = append(configurationReloaderContainer.Env, corev1.EnvVar{
			Name:  common.PprofPortEnvVarName,
			Value: configReloaderPprofPort,
		})
	}
	if config.Images.ConfigurationReloaderImagePullPolicy != "" {
		configurationReloaderContainer.ImagePullPolicy = config.Images.ConfigurationReloaderImagePullPolicy
	}
	return configurationReloaderContainer
}

func assembleFileLogOffsetSyncInitContainer(
	config *oTelColConfig,
	workloadNameEnvVar corev1.EnvVar,
	resourceRequirements util.ResourceRequirementsWithGoMemLimit,
) corev1.Container {
	return assembleFileLogOffsetInitContainer(
		config,
		workloadNameEnvVar,
		resourceRequirements,
		"filelog-offset-init",
		"init",
		defaultFilelogReceiverOffsetsVolumeMount,
	)
}

// assembleFileLogOffsetMigrateInitContainer restores the offsets from the config map into the offset storage volume,
// unless the volume holds offsets that are at least as recent. It must run after the volume ownership init container,
// which makes the volume writable for the collector's user. See images/filelogoffsetsync/README.md.
func assembleFileLogOffsetMigrateInitContainer(
	config *oTelColConfig,
	workloadNameEnvVar corev1.EnvVar,
	resourceRequirements util.ResourceRequirementsWithGoMemLimit,
	filelogOffsetsVolume corev1.Volume,
) corev1.Container {
	return assembleFileLogOffsetInitContainer(
		config,
		workloadNameEnvVar,
		resourceRequirements,
		fileLogOffsetMigrateInitContainerName,
		"migrate",
		createVolumeMountForUserProvidedFileLogOffsetVolume(filelogOffsetsVolume),
	)
}

func assembleFileLogOffsetInitContainer(
	config *oTelColConfig,
	workloadNameEnvVar corev1.EnvVar,
	resourceRequirements util.ResourceRequirementsWithGoMemLimit,
	name string,
	mode string,
	volumeMount corev1.VolumeMount,
) corev1.Container {
	initFilelogOffsetSyncContainer := corev1.Container{
		Name: name,
		Args: []string{"--mode=" + mode},
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			RunAsNonRoot:             new(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		},
		Image: config.Images.FilelogOffsetSyncImage,
		Env: []corev1.EnvVar{
			{
				Name:  util.EnvVarGoMemLimit,
				Value: resourceRequirements.EffectiveGoMemLimitPercent(util.GoMemLimitDefaultPercent),
			},
			{
				Name:  "K8S_CONFIGMAP_NAMESPACE",
				Value: config.OperatorNamespace,
			},
			{
				Name:  "K8S_CONFIGMAP_NAME",
				Value: FilelogReceiverOffsetsConfigMapName(config.NamePrefix),
			},
			{
				Name:  "FILELOG_OFFSET_DIRECTORY_PATH",
				Value: offsetsDirPath,
			},
			{
				Name:  "K8S_CLUSTER_UID",
				Value: string(config.PseudoClusterUid),
			},
			{
				Name:  "K8S_CLUSTER_NAME",
				Value: config.ClusterName,
			},
			k8sNodeNameEnvVar,
			namespaceEnvVar,
			workloadNameEnvVar,
			k8sPodUidEnvVar,
			k8sPodNameEnvVar,
		},
		Resources:    resourceRequirements.ToResourceRequirements(),
		VolumeMounts: []corev1.VolumeMount{volumeMount},
	}
	if config.Images.FilelogOffsetSyncImagePullPolicy != "" {
		initFilelogOffsetSyncContainer.ImagePullPolicy = config.Images.FilelogOffsetSyncImagePullPolicy
	}
	return initFilelogOffsetSyncContainer
}

func assembleFileLogVolumeOwnershipInitContainer(
	config *oTelColConfig,
	filelogOffsetsVolume corev1.Volume,
) corev1.Container {
	// See images/filelogoffsetvolumeownership/README.md for information on this init container.
	initFilelogOffsetVolumeOwnershipContainer := corev1.Container{
		Name:  "filelog-offset-volume-ownership",
		Image: config.Images.FilelogOffsetVolumeOwnershipImage,
		Env: []corev1.EnvVar{
			k8sNodeNameEnvVar,
		},
		SecurityContext: &corev1.SecurityContext{
			// this container needs to run as root
			RunAsUser:                new(int64(0)),
			RunAsNonRoot:             new(false),
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			Privileged:               new(false),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
				Add:  []corev1.Capability{"CHOWN"},
			},
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		},
		Resources: corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("32Mi"),
			},
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("100m"),
				corev1.ResourceMemory: resource.MustParse("10Mi"),
			},
		},
		VolumeMounts: []corev1.VolumeMount{
			createVolumeMountForUserProvidedFileLogOffsetVolume(filelogOffsetsVolume),
		},
	}
	if config.Images.FilelogOffsetVolumeOwnershipImagePullPolicy != "" {
		initFilelogOffsetVolumeOwnershipContainer.ImagePullPolicy = config.Images.FilelogOffsetVolumeOwnershipImagePullPolicy
	}
	return initFilelogOffsetVolumeOwnershipContainer
}

func assembleServiceAccountForDeployment(config *oTelColConfig) *corev1.ServiceAccount {
	return &corev1.ServiceAccount{
		TypeMeta: metav1.TypeMeta{
			Kind:       "ServiceAccount",
			APIVersion: util.K8sApiVersionCoreV1,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      deploymentServiceAccountName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
			Labels:    labels(false),
		},
	}
}

func assembleClusterRoleForDeployment(config *oTelColConfig) *rbacv1.ClusterRole {
	// See the following links for more information on required permissions:
	// - https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/receiver/k8sclusterreceiver/README.md#rbac
	// - https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/receiver/k8seventsreceiver/README.md#rbac
	// - https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/processor/k8sattributesprocessor/README.md#cluster-scoped-rbac
	clusterRole := &rbacv1.ClusterRole{
		TypeMeta: metav1.TypeMeta{
			Kind:       "ClusterRole",
			APIVersion: rbacApiVersion,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:   DeploymentClusterRoleName(config.NamePrefix),
			Labels: labels(false),
		},
		Rules: []rbacv1.PolicyRule{
			{
				APIGroups: []string{""},
				Resources: []string{
					"events",
					"namespaces",
					"namespaces/status",
					"nodes",
					"nodes/spec",
					"persistentvolumes",
					"pods",
					"pods/status",
					"replicationcontrollers",
					"replicationcontrollers/status",
					"resourcequotas",
					"services",
				},
				Verbs: []string{
					"get",
					"list",
					"watch",
				},
			},
			{
				APIGroups: []string{"apps"},
				Resources: []string{
					"daemonsets",
					"deployments",
					"replicasets",
					"statefulsets",
				},
				Verbs: []string{
					"get",
					"list",
					"watch",
				},
			},
			{
				APIGroups: []string{"extensions"},
				Resources: []string{
					"daemonsets",
					"deployments",
					"replicasets",
				},
				Verbs: []string{
					"get",
					"list",
					"watch",
				},
			},
			{
				APIGroups: []string{"batch"},
				Resources: []string{
					"jobs",
					"cronjobs",
				},
				Verbs: []string{
					"get",
					"list",
					"watch",
				},
			},
			{
				APIGroups: []string{"autoscaling"},
				Resources: []string{
					"horizontalpodautoscalers",
				},
				Verbs: []string{
					"get",
					"list",
					"watch",
				},
			},
		},
	}
	if config.KubernetesObjectCollectionEnabled {
		clusterRole.Rules = append(clusterRole.Rules, kubernetesObjectCollectionRules(config)...)
	}
	return clusterRole
}

// kubernetesObjectCollectionRules returns the permissions the k8s_objects receiver needs beyond those of the other
// receivers. The operator can only grant permissions it holds itself, see resolveCollectedCustomResources.
func kubernetesObjectCollectionRules(config *oTelColConfig) []rbacv1.PolicyRule {
	readVerbs := []string{"get", "list", "watch"}
	rules := make([]rbacv1.PolicyRule, 0, 2+len(config.KubernetesObjectCollectionCustomResources))
	rules = append(rules,
		rbacv1.PolicyRule{
			APIGroups: []string{""},
			Resources: []string{"configmaps", "persistentvolumeclaims", "serviceaccounts"},
			Verbs:     readVerbs,
		},
		rbacv1.PolicyRule{
			APIGroups: []string{"networking.k8s.io"},
			Resources: []string{"ingresses", "networkpolicies"},
			Verbs:     readVerbs,
		},
	)
	for _, customResource := range config.KubernetesObjectCollectionCustomResources {
		if !customResource.Namespaced && !config.CollectClusterScopedObjects {
			continue
		}
		rules = append(rules, rbacv1.PolicyRule{
			APIGroups: []string{customResource.Group},
			Resources: []string{customResource.Resource},
			Verbs:     readVerbs,
		})
	}
	return rules
}

func assembleClusterRoleBindingForDeployment(config *oTelColConfig) *rbacv1.ClusterRoleBinding {
	return &rbacv1.ClusterRoleBinding{
		TypeMeta: metav1.TypeMeta{
			Kind:       "ClusterRoleBinding",
			APIVersion: rbacApiVersion,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:   DeploymentClusterRoleBindingName(config.NamePrefix),
			Labels: labels(false),
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacApiGroup,
			Kind:     "ClusterRole",
			Name:     DeploymentClusterRoleName(config.NamePrefix),
		},
		Subjects: []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      deploymentServiceAccountName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
		}},
	}
}

// assembleRoleForDeployment grants the cluster metrics collector access to the lease that its replicas use for leader
// election. The create verb cannot be restricted to a resource name, see
// https://kubernetes.io/docs/reference/access-authn-authz/rbac/#referring-to-resources.
func assembleRoleForDeployment(config *oTelColConfig) *rbacv1.Role {
	return &rbacv1.Role{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Role",
			APIVersion: rbacApiVersion,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      deploymentRoleName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
			Labels:    labels(false),
		},
		Rules: []rbacv1.PolicyRule{
			{
				APIGroups: []string{coordinationv1.GroupName},
				Resources: []string{"leases"},
				Verbs:     []string{"create"},
			},
			{
				APIGroups:     []string{coordinationv1.GroupName},
				Resources:     []string{"leases"},
				ResourceNames: []string{deploymentCollectorLeaseName(config.NamePrefix)},
				Verbs:         []string{"get", "update", "patch"},
			},
		},
	}
}

func assembleRoleBindingForDeployment(config *oTelColConfig) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{
		TypeMeta: metav1.TypeMeta{
			Kind:       "RoleBinding",
			APIVersion: rbacApiVersion,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      deploymentRoleBindingName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
			Labels:    labels(false),
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacApiGroup,
			Kind:     "Role",
			Name:     deploymentRoleName(config.NamePrefix),
		},
		Subjects: []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      deploymentServiceAccountName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
		}},
	}
}

// assembleCollectorDeploymentPodDisruptionBudget keeps voluntary disruptions (node drains, cluster upgrades, node
// scale-down) from evicting more than one replica of the cluster metrics collector at a time, so that a standby
// replica is left to take over the leader election lease.
func assembleCollectorDeploymentPodDisruptionBudget(config *oTelColConfig) *policyv1.PodDisruptionBudget {
	maxUnavailable := intstr.FromInt32(1)
	return &policyv1.PodDisruptionBudget{
		TypeMeta: metav1.TypeMeta{
			Kind:       "PodDisruptionBudget",
			APIVersion: "policy/v1",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      DeploymentCollectorPodDisruptionBudgetName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
			Labels:    labels(false),
		},
		Spec: policyv1.PodDisruptionBudgetSpec{
			MaxUnavailable: &maxUnavailable,
			Selector:       &metav1.LabelSelector{MatchLabels: deploymentMatchLabels},
		},
	}
}

func assembleCollectorDeployment(
	config *oTelColConfig,
	extraConfig util.ExtraConfig,
) (*appsv1.Deployment, error) {
	deploymentName := DeploymentName(config.NamePrefix)
	workloadNameEnvVar := corev1.EnvVar{
		Name:  "K8S_DEPLOYMENT_NAME",
		Value: deploymentName,
	}
	collectorContainer, err := assembleDeploymentCollectorContainer(
		config,
		workloadNameEnvVar,
		extraConfig.CollectorDeploymentCollectorContainerResources,
		extraConfig.DeploymentProbes,
	)
	if err != nil {
		return nil, err
	}

	volumes := assembleCollectorDeploymentVolumes(
		config,
		DeploymentCollectorConfigConfigMapName(config.NamePrefix),
		configMapItems,
	)
	if tlsVolume := exportTlsVolume(config); tlsVolume != nil {
		volumes = append(volumes, *tlsVolume)
	}

	podSpec := corev1.PodSpec{
		Tolerations:        extraConfig.DeploymentTolerations,
		ServiceAccountName: deploymentServiceAccountName(config.NamePrefix),
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot: new(true),
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
			// containerd rejects a pod-level runAsGroup without a pod-level runAsUser when it creates the pod sandbox.
			RunAsUser:  util.RunAsID(config.IsOpenShift, defaultUser),
			RunAsGroup: new(nonRootGroup),
			Sysctls:    extraConfig.DeploymentSysctls,
		},
		// This setting is required to enable the configuration reloader process to send Unix signals to the
		// collector process.
		ShareProcessNamespace: new(true),
		Containers: []corev1.Container{
			collectorContainer,
			assembleConfigurationReloaderContainer(
				config,
				workloadNameEnvVar,
				extraConfig.CollectorDeploymentConfigurationReloaderContainerResources,
			),
		},
		Volumes:     volumes,
		HostNetwork: false,
	}

	if extraConfig.DeploymentNodeAffinity != nil {
		podSpec.Affinity = &corev1.Affinity{
			NodeAffinity: extraConfig.DeploymentNodeAffinity,
		}
	}
	if config.deploymentCollectorUsesLeaderElection() {
		podSpec.TopologySpreadConstraints = spreadOverZonesAndNodes(deploymentMatchLabels)
	}

	priorityClassName := strings.TrimSpace(extraConfig.CollectorDeploymentPriorityClassName)
	if priorityClassName != "" {
		podSpec.PriorityClassName = priorityClassName
	}

	templateLabels := addGkeAutopilotAllowlistMatchLabel(config, deploymentMatchLabels, gkeAutopilotAllowlistLabelDeploymentValue)
	collectorDeployment := &appsv1.Deployment{
		TypeMeta: util.K8sTypeMetaDeployment,
		ObjectMeta: metav1.ObjectMeta{
			Name:        deploymentName,
			Namespace:   config.OperatorNamespace,
			Labels:      util.MergeMaps(labels(true), extraConfig.CollectorDeploymentLabels),
			Annotations: util.MergeMaps(nil, extraConfig.CollectorDeploymentAnnotations),
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To(config.deploymentCollectorReplicas()),
			Selector: &metav1.LabelSelector{
				MatchLabels: deploymentMatchLabels,
			},
			Strategy: appsv1.DeploymentStrategy{
				Type: appsv1.RollingUpdateDeploymentStrategyType,
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      util.MergeMaps(templateLabels, extraConfig.CollectorDeploymentPodLabels),
					Annotations: util.MergeMaps(exportTlsPodTemplateAnnotations(config), extraConfig.CollectorDeploymentPodAnnotations),
				},
				Spec: podSpec,
			},
		},
	}

	if config.SelfMonitoringConfiguration.SelfMonitoringEnabled {
		err = selfmonitoringapiaccess.EnableSelfMonitoringInDeployment(
			collectorDeployment,
			config.SelfMonitoringConfiguration,
			config.Images.GetOperatorVersion(),
			config.DevelopmentMode,
			openTelemetryCollector,
		)
		if err != nil {
			return nil, err
		}
	}

	return collectorDeployment, nil
}

func assembleCollectorDeploymentVolumes(
	config *oTelColConfig,
	configMapName string,
	configMapItems []corev1.KeyToPath,
) []corev1.Volume {
	pidFileVolumeSizeLimit := resource.MustParse("1M")
	volumes := []corev1.Volume{
		{
			Name: pidFileVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					SizeLimit: &pidFileVolumeSizeLimit,
				},
			},
		},
	}

	if !config.CompressConfigMap {
		volumes = append(
			volumes,
			corev1.Volume{
				Name: collectorConfigMapVolumeNamePlainText,
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: configMapName,
						},
						Items: configMapItems,
					},
				},
			},
		)
	} else {
		volumes = append(
			volumes,
			corev1.Volume{
				Name: collectorConfigMapCompressedVolumeName,
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: configMapName,
						},
						Items: configMapItems,
					},
				},
			},
			corev1.Volume{
				Name: collectorConfigMapDecompressedVolumeName,
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{
						SizeLimit: new(resource.MustParse(collectorConfigMapDecompressedVolumeSizeLimit)),
					},
				},
			})
	}
	return volumes
}

func assembleDeploymentCollectorContainer(
	config *oTelColConfig,
	workloadNameEnvVar corev1.EnvVar,
	resourceRequirements util.ResourceRequirementsWithGoMemLimit,
	probes util.CollectorProbes,
) (corev1.Container, error) {
	var collectorVolumeMounts []corev1.VolumeMount
	if config.CompressConfigMap {
		collectorVolumeMounts = []corev1.VolumeMount{
			collectorConfigCompressedVolumeMount,
			collectorConfigDecompressedVolumeMount,
			collectorPidFileMountRW,
		}
	} else {
		collectorVolumeMounts = []corev1.VolumeMount{
			collectorConfigPlainTextVolumeMount,
			collectorPidFileMountRW,
		}
	}
	collectorEnv, err := assembleCollectorEnvVars(config, workloadNameEnvVar, resourceRequirements.EffectiveGoMemLimit(), false)
	if err != nil {
		return corev1.Container{}, err
	}
	collectorVolumeMounts, collectorEnv = addExportTlsFiles(config, collectorVolumeMounts, collectorEnv)

	var featureGates []string
	if config.K8sAttributesShareProcessor {
		featureGates = append(featureGates, k8sAttributesShareProcessorFeatureGate)
	}
	// Keeps the legacy container.image.tag attribute next to container.image.tags.
	featureGates = append(featureGates, disableK8sAttributesDontEmitV0K8sConventionsFeatureGate)
	collectorArgs := assembleCollectorArgs(featureGates)

	collectorContainer := corev1.Container{
		Name: openTelemetryCollector,
		Args: collectorArgs,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			RunAsNonRoot:             new(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		},
		Image:          config.collectorImage(),
		Env:            collectorEnv,
		LivenessProbe:  WithProbeHandler(probes.Liveness),
		StartupProbe:   WithProbeHandler(probes.Startup),
		ReadinessProbe: WithProbeHandler(probes.Readiness),
		Resources:      resourceRequirements.ToResourceRequirements(),
		VolumeMounts:   collectorVolumeMounts,
	}
	if pullPolicy := config.collectorImagePullPolicy(); pullPolicy != "" {
		collectorContainer.ImagePullPolicy = pullPolicy
	}
	return collectorContainer, nil
}

// assembleSignalControlCollectorService exposes the SignalControl collector deployment to the other collector
// workloads. It is a regular (non-headless) ClusterIP service on purpose: only a service with a virtual IP is
// programmed by kube-proxy, which is the prerequisite for zone-aware routing via EndpointSlice hints
// (spec.trafficDistribution). A headless service, or a client-side balancer resolving pod IPs directly, bypasses
// kube-proxy and makes those hints inert. Since kube-proxy picks a backend per connection and the producers hold
// long-lived HTTP/2 connections, the collector's OTLP receiver ages connections out so senders redistribute over time.
//
// Unlike the daemonset's service, this one must not set InternalTrafficPolicy: Local, which would blackhole all
// cross-node traffic.
func assembleSignalControlCollectorService(config *oTelColConfig) *corev1.Service {
	service := &corev1.Service{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Service",
			APIVersion: util.K8sApiVersionCoreV1,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      SignalControlCollectorServiceName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
			Labels:    signalControlCollectorServiceLabels(),
		},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP,
			// Prefer endpoints in the sender's own availability zone, so the producers' telemetry does not cross
			// zones. This only takes effect when the sender's zone has a ready endpoint; otherwise kube-proxy falls
			// back to the full endpoint set for that node, which costs cross-zone traffic but never drops it. That is
			// also why the operator warns when there are fewer replicas than zones, see
			// CollectorManager.warnAboutInsufficientZoneCoverage.
			TrafficDistribution: config.ServiceTrafficDistribution,
			Ports: []corev1.ServicePort{
				{
					Name:        "otlp",
					Port:        otlpGrpcPort,
					TargetPort:  intstr.FromInt32(otlpGrpcPort),
					Protocol:    corev1.ProtocolTCP,
					AppProtocol: new("grpc"),
				},
				{
					Name:       "otlp-http",
					Port:       otlpHttpPort,
					TargetPort: intstr.FromInt32(otlpHttpPort),
					Protocol:   corev1.ProtocolTCP,
				},
			},
			Selector: signalControlMatchLabels,
		},
	}
	if config.SignalControl.ServesOrcaOutOfBand() {
		service.Spec.Ports = append(service.Spec.Ports, corev1.ServicePort{
			Name:        "orca",
			Port:        orcaOutOfBandPort,
			TargetPort:  intstr.FromInt32(orcaOutOfBandPort),
			Protocol:    corev1.ProtocolTCP,
			AppProtocol: new("grpc"),
		})
	}
	return service
}

func assembleSignalControlCollectorDeployment(
	config *oTelColConfig,
	extraConfig util.ExtraConfig,
) (*appsv1.Deployment, error) {
	deploymentName := SignalControlCollectorDeploymentName(config.NamePrefix)
	workloadNameEnvVar := corev1.EnvVar{
		Name:  "K8S_DEPLOYMENT_NAME",
		Value: deploymentName,
	}
	collectorContainer, err := assembleSignalControlCollectorContainer(
		config,
		workloadNameEnvVar,
		extraConfig.SignalControlCollectorContainerResources,
		extraConfig.SignalControlCollectorProbes,
	)
	if err != nil {
		return nil, err
	}

	volumes := assembleCollectorDeploymentVolumes(
		config,
		SignalControlCollectorConfigConfigMapName(config.NamePrefix),
		configMapItems,
	)
	if config.SignalControl.UsesDiskReservoir() {
		traceReservoirSizeLimit := reservoirDerivedStorage(config.SignalControl.SamplingReservoirMaxDiskBytes)
		volumes = append(volumes, corev1.Volume{
			Name: traceReservoirVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					SizeLimit: &traceReservoirSizeLimit,
				},
			},
		})
	}

	podSpec := corev1.PodSpec{
		Tolerations: extraConfig.SignalControlCollectorTolerations,
		// The SignalControl collector talks to the Dash0 API and the Decision Maker, but never to the Kubernetes API
		// server: it runs neither k8s_attributes nor any of the Kubernetes receivers. Hence it needs no service
		// account and no RBAC.
		AutomountServiceAccountToken: new(false),
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot: new(true),
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
			// containerd rejects a pod-level runAsGroup without a pod-level runAsUser when it creates the pod sandbox.
			RunAsUser:  util.RunAsID(config.IsOpenShift, defaultUser),
			RunAsGroup: new(nonRootGroup),
			Sysctls:    extraConfig.SignalControlCollectorSysctls,
		},
		// This setting is required to enable the configuration reloader process to send Unix signals to the
		// collector process.
		ShareProcessNamespace: new(true),
		Containers: []corev1.Container{
			collectorContainer,
			assembleConfigurationReloaderContainer(
				config,
				workloadNameEnvVar,
				extraConfig.SignalControlCollectorConfigurationReloaderContainerResources,
			),
		},
		Volumes:     volumes,
		HostNetwork: false,
	}

	if extraConfig.SignalControlCollectorNodeAffinity != nil {
		podSpec.Affinity = &corev1.Affinity{
			NodeAffinity: extraConfig.SignalControlCollectorNodeAffinity,
		}
	}
	podSpec.TopologySpreadConstraints = spreadOverZonesAndNodes(signalControlMatchLabels)

	priorityClassName := strings.TrimSpace(extraConfig.SignalControlCollectorPriorityClassName)
	if priorityClassName != "" {
		podSpec.PriorityClassName = priorityClassName
	}

	replicas := extraConfig.SignalControlCollectorReplicas
	templateLabels :=
		addGkeAutopilotAllowlistMatchLabel(config, signalControlMatchLabels, gkeAutopilotAllowlistLabelSignalControlValue)
	collectorDeployment := &appsv1.Deployment{
		TypeMeta: util.K8sTypeMetaDeployment,
		ObjectMeta: metav1.ObjectMeta{
			Name:        deploymentName,
			Namespace:   config.OperatorNamespace,
			Labels:      util.MergeMaps(labels(true), extraConfig.SignalControlCollectorLabels),
			Annotations: util.MergeMaps(nil, extraConfig.SignalControlCollectorAnnotations),
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{
				MatchLabels: signalControlMatchLabels,
			},
			Strategy: appsv1.DeploymentStrategy{
				Type: appsv1.RollingUpdateDeploymentStrategyType,
				// Never go below the configured replica count during a rollout, and add at most one pod at a time.
				// The defaults (25% each) already amount to this at two or three replicas; the explicit values matter
				// from four replicas up, which is what a cluster with several availability zones is expected to run.
				// The cluster-metrics collector deliberately stays on the defaults: it is not on the export path and
				// holds no buffered telemetry.
				RollingUpdate: &appsv1.RollingUpdateDeployment{
					MaxUnavailable: ptr.To(intstr.FromInt32(0)),
					MaxSurge:       ptr.To(intstr.FromInt32(1)),
				},
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      util.MergeMaps(templateLabels, extraConfig.SignalControlCollectorPodLabels),
					Annotations: util.MergeMaps(nil, extraConfig.SignalControlCollectorPodAnnotations),
				},
				Spec: podSpec,
			},
		},
	}

	if config.SelfMonitoringConfiguration.SelfMonitoringEnabled {
		err = selfmonitoringapiaccess.EnableSelfMonitoringInDeployment(
			collectorDeployment,
			config.SelfMonitoringConfiguration,
			config.Images.GetOperatorVersion(),
			config.DevelopmentMode,
			openTelemetryCollector,
		)
		if err != nil {
			return nil, err
		}
	}

	return collectorDeployment, nil
}

// spreadOverZonesAndNodes spreads the replicas of a collector deployment (the SignalControl collector, or the
// cluster metrics collector when it runs with more than one replica) evenly over the cluster's availability zones and
// nodes. maxSkew bounds the difference between the per-zone pod counts, not the count itself, so with more replicas
// than zones several replicas share a zone (evenly), and with fewer replicas than zones each one gets its own zone.
//
// Both constraints are advisory (ScheduleAnyway). DoNotSchedule must not be used for the zone constraint: the
// scheduler rejects every node that does not carry the constraint's topology key outright, instead of ignoring it, so
// on a cluster whose nodes are not labelled with topology.kubernetes.io/zone - kind, minikube and many on-premises
// clusters - no replica could be scheduled at all. minDomains is left unset for the same reason.
//
// matchLabelKeys scopes both constraints to one ReplicaSet, so that during a rolling update the outgoing pods are not
// counted against the incoming ones (which would block the rollout on a zone-saturated cluster).
func spreadOverZonesAndNodes(matchLabels map[string]string) []corev1.TopologySpreadConstraint {
	labelSelector := &metav1.LabelSelector{MatchLabels: matchLabels}
	return []corev1.TopologySpreadConstraint{
		{
			MaxSkew:           1,
			TopologyKey:       corev1.LabelTopologyZone,
			WhenUnsatisfiable: corev1.ScheduleAnyway,
			LabelSelector:     labelSelector,
			MatchLabelKeys:    []string{appsv1.DefaultDeploymentUniqueLabelKey},
		},
		{
			MaxSkew:           1,
			TopologyKey:       corev1.LabelHostname,
			WhenUnsatisfiable: corev1.ScheduleAnyway,
			LabelSelector:     labelSelector,
			MatchLabelKeys:    []string{appsv1.DefaultDeploymentUniqueLabelKey},
		},
	}
}

// assembleSignalControlCollectorPodDisruptionBudget keeps voluntary disruptions (node drains, cluster upgrades) from
// taking down more than one SignalControl collector replica at a time. Together with the topology spread constraints
// this is what keeps the SignalControl path available while a zone or node is being drained.
func assembleSignalControlCollectorPodDisruptionBudget(config *oTelColConfig) *policyv1.PodDisruptionBudget {
	maxUnavailable := intstr.FromInt32(1)
	return &policyv1.PodDisruptionBudget{
		TypeMeta: metav1.TypeMeta{
			Kind:       "PodDisruptionBudget",
			APIVersion: "policy/v1",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      SignalControlCollectorPodDisruptionBudgetName(config.NamePrefix),
			Namespace: config.OperatorNamespace,
			Labels:    labels(false),
		},
		Spec: policyv1.PodDisruptionBudgetSpec{
			// maxUnavailable, never minAvailable: with minAvailable a single-replica deployment can never be drained.
			MaxUnavailable: &maxUnavailable,
			Selector:       &metav1.LabelSelector{MatchLabels: signalControlMatchLabels},
		},
	}
}

func assembleSignalControlCollectorContainer(
	config *oTelColConfig,
	workloadNameEnvVar corev1.EnvVar,
	resourceRequirements util.ResourceRequirementsWithGoMemLimit,
	probes util.CollectorProbes,
) (corev1.Container, error) {
	var collectorVolumeMounts []corev1.VolumeMount
	if config.CompressConfigMap {
		collectorVolumeMounts = []corev1.VolumeMount{
			collectorConfigCompressedVolumeMount,
			collectorConfigDecompressedVolumeMount,
			collectorPidFileMountRW,
		}
	} else {
		collectorVolumeMounts = []corev1.VolumeMount{
			collectorConfigPlainTextVolumeMount,
			collectorPidFileMountRW,
		}
	}

	// When the trace reservoir is active, request ephemeral storage derived from its max_disk_bytes so the
	// scheduler reserves enough node scratch space. An explicit user-provided ephemeral-storage request is
	// never overridden.
	collectorResources := resourceRequirements.ToResourceRequirements()
	if config.SignalControl.UsesDiskReservoir() {
		collectorVolumeMounts = append(collectorVolumeMounts, corev1.VolumeMount{
			Name:      traceReservoirVolumeName,
			MountPath: traceReservoirDirPath,
		})
		if collectorResources.Requests.StorageEphemeral().IsZero() {
			// Clone the requests map so the shared resourceRequirements passed by the caller is not mutated.
			requests := maps.Clone(collectorResources.Requests)
			if requests == nil {
				requests = corev1.ResourceList{}
			}
			requests[corev1.ResourceEphemeralStorage] =
				reservoirDerivedStorage(config.SignalControl.SamplingReservoirMaxDiskBytes)
			collectorResources.Requests = requests
		}
	}

	collectorEnv, err := assembleCollectorEnvVars(config, workloadNameEnvVar, resourceRequirements.EffectiveGoMemLimit(), true)
	if err != nil {
		return corev1.Container{}, err
	}

	// No --feature-gates argument: this collector runs no resourcedetection processor, all resource detection has
	// already happened in the producer collectors.
	collectorArgs := []string{
		"--config=file:" + collectorConfigurationFilePath,
	}

	collectorContainer := corev1.Container{
		Name: openTelemetryCollector,
		Args: collectorArgs,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			RunAsNonRoot:             new(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		},
		Image: config.signalControlCollectorImage(),
		Ports: []corev1.ContainerPort{
			{
				Name:          "otlp",
				Protocol:      corev1.ProtocolTCP,
				ContainerPort: otlpGrpcPort,
			},
			{
				Name:          "otlp-http",
				Protocol:      corev1.ProtocolTCP,
				ContainerPort: otlpHttpPort,
			},
		},
		Env:            collectorEnv,
		LivenessProbe:  WithProbeHandler(probes.Liveness),
		StartupProbe:   WithProbeHandler(probes.Startup),
		ReadinessProbe: WithProbeHandler(probes.Readiness),
		Resources:      collectorResources,
		VolumeMounts:   collectorVolumeMounts,
	}
	if config.SignalControl.ServesOrcaOutOfBand() {
		collectorContainer.Ports = append(collectorContainer.Ports, corev1.ContainerPort{
			Name:          "orca",
			Protocol:      corev1.ProtocolTCP,
			ContainerPort: orcaOutOfBandPort,
		})
	}
	if pullPolicy := config.signalControlCollectorImagePullPolicy(); pullPolicy != "" {
		collectorContainer.ImagePullPolicy = pullPolicy
	}
	return collectorContainer, nil
}

// Maintenance note: Names for Kubernetes objects _must_ be unique, otherwise the logic in
// otelcol_resources.go#deleteResourcesThatAreNoLongerDesired does not work correctly.

func daemonsetServiceAccountName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollector, "sa")
}

func deploymentServiceAccountName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorDeploymentNameSuffix, "sa")
}

func FilelogReceiverOffsetsConfigMapName(namePrefix string) string {
	return renderName(namePrefix, "filelogoffsets", "cm")
}

func DaemonSetCollectorConfigConfigMapName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorDaemonSetNameSuffix, "cm")
}

func DeploymentCollectorConfigConfigMapName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorDeploymentNameSuffix, "cm")
}

func SignalControlCollectorConfigConfigMapName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorSignalControlNameSuffix, "cm")
}

func DaemonSetClusterRoleName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollector, "cr")
}

func DeploymentClusterRoleName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorDeploymentNameSuffix, "cr")
}

func DaemonSetClusterRoleBindingName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollector, "crb")
}

func DeploymentClusterRoleBindingName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorDeploymentNameSuffix, "crb")
}

func roleName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollector, "role")
}

func roleBindingName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollector, "rolebinding")
}

func deploymentRoleName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorDeploymentNameSuffix, "role")
}

func deploymentRoleBindingName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorDeploymentNameSuffix, "rolebinding")
}

func deploymentCollectorLeaseName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorDeploymentNameSuffix, "lease")
}

func ServiceName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollector, "service")
}

func SignalControlCollectorServiceName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorSignalControlNameSuffix, "service")
}

// DeploymentCollectorPodDisruptionBudgetName returns the name of the pod disruption budget of the cluster metrics
// collector deployment.
func DeploymentCollectorPodDisruptionBudgetName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorDeploymentNameSuffix, "pdb")
}

func SignalControlCollectorPodDisruptionBudgetName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorSignalControlNameSuffix, "pdb")
}

func serviceLabels() map[string]string {
	lbls := labels(false)
	lbls[util.AppKubernetesIoComponentLabel] = daemonSetServiceComponent
	return lbls
}

func signalControlCollectorServiceLabels() map[string]string {
	lbls := labels(false)
	lbls[util.AppKubernetesIoComponentLabel] = signalControlServiceComponent
	return lbls
}

func DaemonSetName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorDaemonSetNameSuffix, "daemonset")
}

func DeploymentName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorDeploymentNameSuffix, "deployment")
}

func SignalControlCollectorDeploymentName(namePrefix string) string {
	return renderName(namePrefix, openTelemetryCollectorSignalControlNameSuffix, "deployment")
}

func renderName(prefix string, parts ...string) string {
	return strings.Join(append([]string{prefix}, parts...), "-")
}

func labels(addOptOutLabel bool) map[string]string {
	lbls := map[string]string{
		util.AppKubernetesIoNameLabel:      appKubernetesIoNameValue,
		util.AppKubernetesIoInstanceLabel:  appKubernetesIoInstanceValue,
		util.AppKubernetesIoManagedByLabel: appKubernetesIoManagedByValue,
	}
	if addOptOutLabel {
		lbls[dash0OptOutLabelKey] = "false"
	}
	return lbls
}

func addCommonMetadata(object client.Object) clientObject {
	// For clusters managed by ArgoCD, we need to prevent ArgoCD to sync or prune resources that have no owner
	// reference, which are all cluster-scoped resources, like cluster roles & cluster role bindings. We could add the
	// annotation to achieve that only to the cluster-scoped resources, but instead we just apply it to all resources we
	// manage.
	// * https://github.com/argoproj/argo-cd/issues/4764#issuecomment-722661940 -- this is where they say that only top
	//   level resources are pruned (that is basically the same as resources without an owner reference).
	// * The docs for preventing this on a resource level are here:
	//   https://argo-cd.readthedocs.io/en/stable/user-guide/sync-options/#no-prune-resources
	//   https://argo-cd.readthedocs.io/en/stable/user-guide/compare-options/#ignoring-resources-that-are-extraneous
	if object.GetAnnotations() == nil {
		object.SetAnnotations(map[string]string{})
	}
	object.GetAnnotations()["argocd.argoproj.io/sync-options"] = "Prune=false"
	object.GetAnnotations()["argocd.argoproj.io/compare-options"] = "IgnoreExtraneous"
	return clientObject{
		object: object,
	}
}

func addGkeAutopilotAllowlistMatchLabel(
	config *oTelColConfig,
	originalLabels map[string]string,
	gkeAutopilotAllowlistLabelValue string,
) map[string]string {
	if !config.IsGkeAutopilot {
		return originalLabels
	}
	modifiedLabels := make(map[string]string, len(originalLabels)+1)
	maps.Copy(modifiedLabels, originalLabels)
	modifiedLabels[gkeAutopilotAllowlistLabelKey] = gkeAutopilotAllowlistLabelValue
	return modifiedLabels
}

func WithProbeHandler(probe corev1.Probe) *corev1.Probe {
	probe.ProbeHandler = probeHandler
	return &probe
}

func compileObsoleteResources(namespace string, namePrefix string) []client.Object {
	openTelemetryCollectorSuffix := "opentelemetry-collector"
	openTelemetryCollectorAgentSuffix := "opentelemetry-collector-agent"
	clusterMetricsCollectorSuffix := "cluster-metrics-collector"

	return []client.Object{
		// K8s resources that were created by the operator in versions 0.9.0 to 0.16.0, becoming obsolete with
		// version 0.17.0:
		&corev1.ServiceAccount{
			ObjectMeta: obsoleteResourceObjectMeta(
				namespace, fmt.Sprintf("%s-%s", namePrefix, openTelemetryCollectorSuffix)),
		},
		&corev1.ConfigMap{
			ObjectMeta: obsoleteResourceObjectMeta(
				namespace, fmt.Sprintf("%s-%s", namePrefix, openTelemetryCollectorAgentSuffix)),
		},
		&corev1.ConfigMap{
			ObjectMeta: obsoleteResourceObjectMeta(
				namespace, fmt.Sprintf("%s-%s", namePrefix, "filelogoffsets")),
		},
		&rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf("%s-%s", namePrefix, openTelemetryCollectorSuffix),
			},
		},
		&rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf("%s-%s", namePrefix, openTelemetryCollectorSuffix),
			},
		},
		&rbacv1.Role{
			ObjectMeta: obsoleteResourceObjectMeta(
				namespace, fmt.Sprintf("%s-%s", namePrefix, openTelemetryCollectorSuffix)),
		},
		&rbacv1.RoleBinding{
			ObjectMeta: obsoleteResourceObjectMeta(
				namespace, fmt.Sprintf("%s-%s", namePrefix, openTelemetryCollectorSuffix)),
		},
		&corev1.Service{
			ObjectMeta: obsoleteResourceObjectMeta(
				namespace, fmt.Sprintf("%s-%s", namePrefix, openTelemetryCollectorSuffix)),
		},
		&appsv1.DaemonSet{
			ObjectMeta: obsoleteResourceObjectMeta(
				namespace, fmt.Sprintf("%s-%s", namePrefix, openTelemetryCollectorAgentSuffix)),
		},

		// Additional deployment related resources that were only created in version 0.16.0, also obsolete starting at
		// version 0.17.0:
		&corev1.ServiceAccount{
			ObjectMeta: obsoleteResourceObjectMeta(
				namespace, fmt.Sprintf("%s-%s", namePrefix, clusterMetricsCollectorSuffix)),
		},
		&rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf("%s-%s", namePrefix, clusterMetricsCollectorSuffix),
			},
		},
		&rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf("%s-%s", namePrefix, clusterMetricsCollectorSuffix),
			},
		},
		&corev1.ConfigMap{
			ObjectMeta: obsoleteResourceObjectMeta(
				namespace, fmt.Sprintf("%s-%s", namePrefix, clusterMetricsCollectorSuffix)),
		},
		&appsv1.Deployment{
			ObjectMeta: obsoleteResourceObjectMeta(
				namespace, fmt.Sprintf("%s-%s", namePrefix, clusterMetricsCollectorSuffix)),
		},
	}
}

func obsoleteResourceObjectMeta(namespace string, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:      name,
		Namespace: namespace,
	}
}

// exposing this const for the configuration of the target-allocator
func CollectorDaemonSetServiceComponent() string {
	return daemonSetServiceComponent
}
