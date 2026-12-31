// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

type Action string

const (
	ActionInstrumentation        Action = "Instrumentation"
	ActionUninstrumentation      Action = "Uninstrumentation"
	ActionKubectlConnectorDeploy Action = "KubectlConnectorDeployment"
	ActionSyntheticsWorkerDeploy Action = "SyntheticsWorkerDeployment"
	ActionSynchronization        Action = "Synchronization"
)

type Reason string

// Instrumentation-related event reasons:
const (
	ReasonSuccessfulInstrumentation              Reason = "SuccessfulInstrumentation"
	ReasonPartiallyUnsuccessfulInstrumentation   Reason = "PartiallyUnsuccessfulInstrumentation"
	ReasonNoInstrumentationNecessary             Reason = "AlreadyInstrumented"
	ReasonFailedInstrumentation                  Reason = "FailedInstrumentation"
	ReasonSuccessfulUninstrumentation            Reason = "SuccessfulUninstrumentation"
	ReasonPartiallyUnsuccessfulUninstrumentation Reason = "PartiallyUnsuccessfulUninstrumentation"
	ReasonNoUninstrumentationNecessary           Reason = "AlreadyNotInstrumented"
	ReasonFailedUninstrumentation                Reason = "FailedUninstrumentation"
)

// Event reasons unrelated to workload instrumentation:
const (
	ReasonKubectlConnectorDeployed    Reason = "KubectlConnectorDeployed"
	ReasonKubectlConnectorNotDeployed Reason = "KubectlConnectorNotDeployed"
	ReasonKubectlConnectorDisabled    Reason = "KubectlConnectorDisabled"

	ReasonSyntheticsWorkerDeployed    Reason = "SyntheticsWorkerDeployed"
	ReasonSyntheticsWorkerNotDeployed Reason = "SyntheticsWorkerNotDeployed"
	ReasonSyntheticsWorkerDisabled    Reason = "SyntheticsWorkerDisabled"

	ReasonDeprecatedFieldUsed Reason = "DeprecatedFieldUsed"

	ReasonInstrumentationDisabledButModeIsNotNone Reason = "InstrumentationDisabledButModeIsNotNone"
)

// AllInstrumentationEvents lists the events the instrumentation webhook queues for a workload. The webhook cannot set
// the involved object's UID, so MonitoringReconciler#attachDanglingEvents looks them up by reason and attaches them
// afterwards.
var AllInstrumentationEvents = []Reason{
	ReasonSuccessfulInstrumentation,
	ReasonPartiallyUnsuccessfulInstrumentation,
	ReasonNoInstrumentationNecessary,
	ReasonFailedInstrumentation,
	ReasonSuccessfulUninstrumentation,
	ReasonPartiallyUnsuccessfulUninstrumentation,
	ReasonNoUninstrumentationNecessary,
	ReasonFailedUninstrumentation,
}

type CollectorConfig struct {
	Images            Images
	OperatorNamespace string
	// NamePrefix is used as a prefix for all Kubernetes resources created by the operator (the collectors, the
	// target-allocator, the eBPF profiler, the agent0-connector and the synthetics workers), set to the value of
	// the environment variable DASH0_MANAGED_RESOURCE_NAME_PREFIX, which the operator Helm chart sets to
	// operator.managedResourceNamePrefix, or to the Helm release name if that is not set.
	NamePrefix                             string
	Agent0ConnectorEnabledViaHelm          bool
	SyntheticsWorkerEnabledViaHelm         bool
	EbpfProfilerEnabledViaHelm             bool
	SendBatchSize                          *uint32
	SendBatchMaxSize                       *uint32
	SendingQueueSizeMiB                    *uint32
	FileLogMaxLogSizeBytes                 *uint64
	K8sAttributesDisableReplicasetInformer bool
	K8sAttributesDisableJobInformer        bool
	K8sAttributesWaitForMetadata           bool
	K8sAttributesWaitForMetadataTimeout    string
	K8sAttributesShareProcessor            bool
	NodeIp                                 string
	NodeName                               string
	// KubeletStatsAutoDetectEndpoint controls whether the operator probes the node's kubelet at startup to determine the
	// kubeletstats receiver endpoint and TLS mode automatically. It is set from the Helm value
	// operator.collectors.kubeletstats.autoDetectEndpoint (default true). When false, KubeletStatsReceiverConfig is used
	// to configure the kubeletstats receiver instead of probing.
	KubeletStatsAutoDetectEndpoint bool
	// KubeletStatsReceiverConfig is the fixed kubeletstats receiver configuration provided via the Helm chart
	// (operator.collectors.kubeletstats.endpoint / authType / insecureSkipVerify). It is only set (non-nil) when
	// KubeletStatsAutoDetectEndpoint is false and is used verbatim instead of probing the node's kubelet.
	KubeletStatsReceiverConfig *KubeletStatsReceiverConfig
	PseudoClusterUid           types.UID
	// KubernetesApiServerVersion is the Kubernetes API server version, detected at operator manager startup; its
	// Detected flag reports whether that detection succeeded. Used to decide whether the operator's services can carry
	// spec.trafficDistribution.
	KubernetesApiServerVersion cluster.KubernetesVersionInfo
	IsIPv6Cluster              bool
	IsDocker                   bool
	DisableHostPorts           bool
	// OtlpGrpcHostPort and OtlpHttpHostPort are the host ports the collector DaemonSet pods use for the gRPC/HTTP OTLP
	// receivers, set from the Helm values operator.collectors.otlpGrpcHostPort / otlpHttpHostPort via the CLI flags
	// --dash0-otel-collector-otlp-grpc-host-port / --dash0-otel-collector-otlp-http-host-port. They only take effect
	// when DisableHostPorts is false.
	OtlpGrpcHostPort int32
	OtlpHttpHostPort int32
	// DaemonSetServiceAccountName is the name of a service account that the collector DaemonSet uses instead of the one
	// the operator manages, set via --dash0-otel-collector-daemonset-service-account-name. The operator neither creates
	// nor deletes that service account. Empty unless set, i.e. for Helm installs.
	DaemonSetServiceAccountName string
	// OwnerClusterRoleName is the name of the cluster role that the Helm chart renders for the basic permissions of the
	// operator manager (<chart name>-manager-base), set from the environment variable DASH0_COLLECTOR_OWNER_CLUSTER_ROLE.
	// When it is set, this cluster role owns the cluster roles and cluster role bindings of the collectors, so Kubernetes'
	// garbage collection deletes them when the chart is uninstalled. It is empty when the operator has not been installed
	// via the Helm chart (OLM), these resources are then owned by the operator configuration resource.
	OwnerClusterRoleName string
	IsGkeAutopilot       bool
	IsOpenShift          bool
	// NodeSELinuxIndication tells whether the container runtime of the nodes likely confines containers with SELinux,
	// detected at operator manager startup, see cluster.DetectNodeSELinuxIndication.
	NodeSELinuxIndication  cluster.NodeSELinuxIndication
	DevelopmentMode        bool
	DebugVerbosityDetailed bool
	EnableProfExtension    bool
	CompressConfigMap      bool
	// SignalControlSceOnlyMode is true if SignalControl is enabled and telemetry collection is disabled via Helm. If
	// true, neither the collector DaemonSet nor the cluster metrics collector Deployment is deployed.
	SignalControlSceOnlyMode bool
}

// KubeletStatsReceiverConfig holds the configuration for the kubeletstats receiver in the DaemonSet collector. It is
// either determined automatically by probing the node's kubelet (see the otelcolresources package) or provided
// explicitly via the Helm chart when endpoint auto-detection is disabled.
type KubeletStatsReceiverConfig struct {
	Enabled            bool
	Endpoint           string
	AuthType           string
	InsecureSkipVerify bool
}

type TargetAllocatorConfig struct {
	Images            Images
	OperatorNamespace string
	// NamePrefix is used as a prefix for all Kubernetes resources created by the operator, including the OTel
	// target-allocator resources, set to the value of the environment variable DASH0_MANAGED_RESOURCE_NAME_PREFIX,
	// which the operator Helm chart sets to operator.managedResourceNamePrefix, or to the Helm release name if that is
	// not set.
	NamePrefix string
	// CollectorComponent is used as a label matcher, so scrape targets are only assigned to Dash0 daemonset collectors.
	CollectorComponent string
	// OwnerClusterRoleName is the name of the cluster role that owns the cluster role and cluster role binding of the
	// target-allocator, see CollectorConfig.OwnerClusterRoleName.
	OwnerClusterRoleName string
	IsGkeAutopilot       bool
	IsOpenShift          bool
	DevelopmentMode      bool
}

type Agent0ConnectorConfig struct {
	Images            Images
	OperatorNamespace string
	// NamePrefix is used as a prefix for the agent0-connector Kubernetes resources created by the operator, set to the
	// value of the environment variable DASH0_MANAGED_RESOURCE_NAME_PREFIX, which the operator Helm chart sets to
	// operator.managedResourceNamePrefix, or to the Helm release name if that is not set.
	NamePrefix string
	// PseudoClusterUid is the UID of the kube-system namespace (equal to the k8s.cluster.uid resource attribute). The
	// agent0-connector workload uses it as its client ID when connecting to the Dash0 backend.
	PseudoClusterUid types.UID
	// ServerAddress is the address of the Dash0 backend service the agent0-connector workload connects to. It is set
	// from the Helm value operator.kubectlConnector.serverAddress and passed to the workload via the
	// DASH0_KUBECTL_CONNECTOR_SERVER_ADDRESS environment variable.
	ServerAddress string
	// Insecure disables TLS for the agent0-connector workload's connection to the Dash0 backend. It is set from the Helm
	// value operator.kubectlConnector.insecure and passed to the workload via the DASH0_KUBECTL_CONNECTOR_INSECURE
	// environment variable. It is only intended for local development.
	Insecure bool
	// Authorization holds the Dash0 authorization token for the agent0-connector workload, either as a literal token (set
	// from the Helm value operator.kubectlConnector.token) or as a reference to a Kubernetes secret (set from the Helm
	// value operator.kubectlConnector.secretRef). It is passed to the workload via the DASH0_KUBECTL_CONNECTOR_AUTH_TOKEN
	// environment variable.
	Authorization dash0common.Authorization
	// OwnerClusterRoleName is the name of the cluster role that the Helm chart renders for the operator manager to manage
	// the kubectl connector resources (<chart name>-manager-kubectl-connector), set from the environment variable
	// DASH0_KUBECTL_CONNECTOR_OWNER_CLUSTER_ROLE. When it is set, this cluster role is the only owner of all kubectl
	// connector resources, so Kubernetes' garbage collection deletes them as soon as the cluster role is gone: after a
	// Helm rollback to an operator version that uses the former name agent0-connector, after switching off the kubectl
	// connector via Helm, and after uninstalling the chart. It is empty when the operator has not been installed via the
	// Helm chart (OLM), the resources are then owned by the operator manager deployment or the operator configuration
	// resource, like all other resources the operator manages.
	OwnerClusterRoleName string
	IsGkeAutopilot       bool
	IsOpenShift          bool
	DevelopmentMode      bool
}

// SyntheticsWorkerConfig holds the settings of the synthetics-worker workload that are fixed for the lifetime of the
// operator manager process, that is, everything set via the Helm chart. In contrast to util.Agent0ConnectorConfig,
// this deliberately has no Authorization field: the synthetics-worker's authorization and location ID are per-cluster
// settings that live on the Dash0OperatorConfiguration resource (spec.syntheticsWorker), read again on every
// reconciliation, instead of being fixed at Helm-install time.
type SyntheticsWorkerConfig struct {
	Images            Images
	OperatorNamespace string
	// NamePrefix is used as a prefix for the synthetics-worker Kubernetes resources created by the operator, set to the
	// value of the environment variable DASH0_MANAGED_RESOURCE_NAME_PREFIX, which the operator Helm chart sets to
	// operator.managedResourceNamePrefix, or to the Helm release name if that is not set.
	NamePrefix string
	// ServerAddress is the address of the Dash0 backend service the synthetics-worker workload connects to. It is set
	// from the Helm value operator.syntheticsWorker.serverAddress and passed to the workload via the
	// SYNTHETICS_ADDRESS environment variable.
	ServerAddress string
	// Insecure disables TLS for the synthetics-worker workload's connection to the Dash0 backend. It is set from the
	// Helm value operator.syntheticsWorker.insecure and passed to the workload via the SYNTHETICS_INSECURE
	// environment variable. It is only intended for local development.
	Insecure bool
	// PriorityClassName is the priority class applied to every synthetics-worker pod, regardless of instance. It is
	// set from the Helm value operator.syntheticsWorker.priorityClassName.
	PriorityClassName string
	// BrowserChecksEnabled is set from the Helm value operator.syntheticsWorker.browserChecks.enabled. Instances can only
	// run browser checks when it is true; the operator configuration validation webhook rejects them otherwise.
	BrowserChecksEnabled bool
	IsGkeAutopilot       bool
	IsOpenShift          bool
	DevelopmentMode      bool
}

type Images struct {
	OperatorImage                               string
	InitContainerImage                          string
	InitContainerImagePullPolicy                corev1.PullPolicy
	CollectorImage                              string
	CollectorImagePullPolicy                    corev1.PullPolicy
	SignalControlCollectorImage                 string
	SignalControlCollectorImagePullPolicy       corev1.PullPolicy
	TargetAllocatorImage                        string
	TargetAllocatorPullPolicy                   corev1.PullPolicy
	ConfigurationReloaderImage                  string
	ConfigurationReloaderImagePullPolicy        corev1.PullPolicy
	FilelogOffsetSyncImage                      string
	FilelogOffsetSyncImagePullPolicy            corev1.PullPolicy
	FilelogOffsetVolumeOwnershipImage           string
	FilelogOffsetVolumeOwnershipImagePullPolicy corev1.PullPolicy
	EdgeProxyImage                              string
	EdgeProxyImagePullPolicy                    corev1.PullPolicy
	Agent0ConnectorImage                        string
	Agent0ConnectorImagePullPolicy              corev1.PullPolicy
	SyntheticsWorkerImage                       string
	SyntheticsWorkerImagePullPolicy             corev1.PullPolicy
}

func (i Images) GetOperatorVersion() string {
	return getImageVersion(i.OperatorImage)
}

func getImageVersion(image string) string {
	idx := strings.LastIndex(image, "@")
	if idx >= 0 {
		return image[idx+1:]
	}
	idx = strings.LastIndex(image, ":")
	if idx >= 0 {
		return image[idx+1:]
	}
	return ""
}

// RunAsID returns a pointer to id for use as a pod security context runAsUser, or nil when the operator runs on
// OpenShift. Returning nil lets the namespace's SecurityContextConstraints assign an in-range UID, instead of pinning a
// UID that the default MustRunAsRange strategy would reject as out of range. SecurityContextConstraints do not
// constrain runAsGroup, so the group is pinned on OpenShift as well.
func RunAsID(isOpenShift bool, id int64) *int64 {
	if isOpenShift {
		return nil
	}
	return &id
}

// PossibleCollectorUrls holds the two possible base URLs for routing telemetry from instrumented workloads to the
// OpenTelemetry collector daemonset: the service URL of the collector DaemonSet and the node-local URL (node IP plus
// host port). The actual URL used for instrumentation is selected from these two values depending on the cluster setup.
type PossibleCollectorUrls struct {
	NodeLocalBaseUrl string
	ServiceBaseUrl   string
}

// AutoInstrumentationRuntime is a runtime the OpenTelemetry injector can auto-instrument, named as in the injector's
// OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED setting.
type AutoInstrumentationRuntime string

const (
	AutoInstrumentationRuntimeDotnet AutoInstrumentationRuntime = "dotnet"
	AutoInstrumentationRuntimeJvm    AutoInstrumentationRuntime = "jvm"
	AutoInstrumentationRuntimeNodeJs AutoInstrumentationRuntime = "nodejs"
	AutoInstrumentationRuntimePython AutoInstrumentationRuntime = "python"
	AutoInstrumentationRuntimeRuby   AutoInstrumentationRuntime = "ruby"
)

// ClusterInstrumentationConfig holds configuration values relevant for instrumenting workloads which apply to the whole
// cluster, e.g. settings from the helm chart or the operator configuration resource.
type ClusterInstrumentationConfig struct {
	Images
	PossibleCollectorUrls PossibleCollectorUrls
	OTelCollectorBaseUrl  string
	ExtraConfig           atomic.Pointer[ExtraConfig]

	// kubernetesApiServerVersion holds the Kubernetes API server version, detected at operator manager startup. Its
	// Detected flag indicates whether that detection succeeded.
	kubernetesApiServerVersion cluster.KubernetesVersionInfo

	// minimumKubeletVersionDetector provides the minimum kubelet version among the cluster's nodes, which is determined
	// asynchronously after the operator manager has started.
	minimumKubeletVersionDetector *cluster.MinimumKubeletVersionDetector

	// requestedInstrumentationDelivery is the unresolved value of the operator configuration's
	// spec.instrumentWorkloads.instrumentationDelivery setting. It is initialized at operator manager startup from the
	// --operator-configuration-instrumentation-delivery flag (if available) and may be updated at runtime by the
	// operator configuration reconciler when spec.instrumentWorkloads.instrumentationDelivery is changed. The decision
	// whether Kubernetes image volumes or the legacy init container plus emptyDir volume approach is used is derived
	// from this value on demand, see ResolveInstrumentationDelivery.
	requestedInstrumentationDelivery atomic.Pointer[dash0v1alpha1.InstrumentationDelivery]

	// instrumentationInitContainerResources holds the init container resources from spec.components. It takes
	// precedence over ExtraConfig.InstrumentationInitContainerResources.
	instrumentationInitContainerResources atomic.Pointer[corev1.ResourceRequirements]

	InstrumentationDelays *DelayConfig
	InstrumentationDebug  bool
	IsOpenShift           bool
	IsGkeAutopilot        bool

	// DisabledAutoInstrumentationRuntimes lists the runtimes for which auto-instrumentation has been disabled
	// cluster-wide via the Helm values operator.instrumentation.enable*AutoInstrumentation, sorted alphabetically and
	// without duplicates. It is empty if auto-instrumentation is enabled for all runtimes.
	DisabledAutoInstrumentationRuntimes []AutoInstrumentationRuntime

	// TelemetryCollectionEnabledViaHelm is false if telemetry collection has been disabled via the Helm value
	// operator.telemetryCollectionEnabled=false. This also disables workload instrumentation, that is,
	// InstrumentationEnabledViaHelm is false as well. The flag is used to tell which Helm value has disabled workload
	// instrumentation, see InstrumentationDisabledHelmValue.
	TelemetryCollectionEnabledViaHelm bool

	// InstrumentationEnabledViaHelm is false if workload instrumentation has been disabled, either explicitly via the
	// Helm value operator.instrumentation.enabled=false, or implicitly via operator.telemetryCollectionEnabled=false
	// (see TelemetryCollectionEnabledViaHelm). Workloads are then never instrumented. Instrumentation is still removed
	// from workloads, for example when the instrumentWorkloads.mode of a monitoring resource is changed to none.
	// The mutating webhook that instruments workloads is not registered in that case.
	InstrumentationEnabledViaHelm bool
}

// InstrumentationDisabledHelmValue returns the Helm value that has disabled workload instrumentation, for use in
// messages. Disabling telemetry collection via Helm also disables workload instrumentation.
func InstrumentationDisabledHelmValue(telemetryCollectionEnabledViaHelm bool) string {
	if !telemetryCollectionEnabledViaHelm {
		return "operator.telemetryCollectionEnabled=false"
	}
	return "operator.instrumentation.enabled=false"
}

// NewClusterInstrumentationConfig creates the cluster-wide configuration for instrumenting workloads.
func NewClusterInstrumentationConfig(
	images Images,
	possibleCollectorUrls PossibleCollectorUrls,
	oTelCollectorBaseUrl string,
	extraConfig ExtraConfig,
	requestedInstrumentationDelivery dash0v1alpha1.InstrumentationDelivery,
	instrumentationDelays *DelayConfig,
	instrumentationDebug bool,
	disabledAutoInstrumentationRuntimes []AutoInstrumentationRuntime,
	telemetryCollectionEnabledViaHelm bool,
	instrumentationEnabledViaHelm bool,
) *ClusterInstrumentationConfig {
	c := &ClusterInstrumentationConfig{
		Images:                              images,
		PossibleCollectorUrls:               possibleCollectorUrls,
		OTelCollectorBaseUrl:                oTelCollectorBaseUrl,
		InstrumentationDelays:               instrumentationDelays,
		InstrumentationDebug:                instrumentationDebug,
		DisabledAutoInstrumentationRuntimes: slices.Compact(slices.Sorted(slices.Values(disabledAutoInstrumentationRuntimes))),
		TelemetryCollectionEnabledViaHelm:   telemetryCollectionEnabledViaHelm,
		InstrumentationEnabledViaHelm:       instrumentationEnabledViaHelm,
	}
	c.ExtraConfig.Store(&extraConfig)
	c.requestedInstrumentationDelivery.Store(&requestedInstrumentationDelivery)
	return c
}

// SetKubernetesVersions stores the detected Kubernetes API server version and the detector for the minimum kubelet
// version in the ClusterInstrumentationConfig. Intended to be called once at operator manager startup, before the
// config is shared with reconcilers and webhooks.
func (c *ClusterInstrumentationConfig) SetKubernetesVersions(
	apiServerVersion cluster.KubernetesVersionInfo,
	minimumKubeletVersionDetector *cluster.MinimumKubeletVersionDetector,
) {
	c.kubernetesApiServerVersion = apiServerVersion
	c.minimumKubeletVersionDetector = minimumKubeletVersionDetector
}

// WaitForInstrumentationDeliveryAutoToBeResolved returns the instrumentation delivery mechanism to use, waiting for the
// minimum kubelet version detection first if the outcome depends on it, e.g. if the requested mode is "auto". Use it
// before instrumenting workloads in bulk: while the detection is still in progress, "auto" resolves to the
// init-container fallback, and workloads that have been instrumented already are not re-instrumented when the resolved
// mechanism changes later. It gives up waiting after the given timeout and then returns the mechanism that is effective
// at that point.
//
// If the requested delivery is neither "auto" nor empty, the method will not wait.
func (c *ClusterInstrumentationConfig) WaitForInstrumentationDeliveryAutoToBeResolved(
	ctx context.Context,
	timeout time.Duration,
) cluster.ResolvedInstrumentationDelivery {
	requestedInstrumentationDelivery := c.requestedInstrumentationDelivery.Load()
	if requestedInstrumentationDelivery != nil &&
		cluster.RequestedInstrumentationDeliveryOrDefault(*requestedInstrumentationDelivery) ==
			dash0v1alpha1.InstrumentationDeliveryAuto {
		c.minimumKubeletVersionDetector.WaitForDetection(ctx, timeout)
	}
	return c.ResolveInstrumentationDelivery()
}

// UpdateRequestedInstrumentationDelivery stores the requested (unresolved) instrumentation delivery setting that has
// been read from the Dash0OperatorConfiguration resource. It returns the resolved delivery mechanism that has been
// effective before the update and the new resolved mechanism that is effective now, after updating it.
func (c *ClusterInstrumentationConfig) UpdateRequestedInstrumentationDelivery(
	requestedInstrumentationDelivery dash0v1alpha1.InstrumentationDelivery,
	logger logd.Logger,
) (cluster.ResolvedInstrumentationDelivery, cluster.ResolvedInstrumentationDelivery) {
	previous := c.ResolveInstrumentationDelivery()
	c.requestedInstrumentationDelivery.Store(&requestedInstrumentationDelivery)
	return previous, c.resolveInstrumentationDelivery(logger)
}

// UpdateInstrumentationInitContainerResources stores the init container resources from spec.components, nil if they are
// not set.
func (c *ClusterInstrumentationConfig) UpdateInstrumentationInitContainerResources(
	resources *corev1.ResourceRequirements,
) {
	c.instrumentationInitContainerResources.Store(resources.DeepCopy())
}

// InstrumentationInitContainerResources returns the init container resources from spec.components if they are set,
// otherwise the ones from the extra config map.
func (c *ClusterInstrumentationConfig) InstrumentationInitContainerResources() corev1.ResourceRequirements {
	if resources := c.instrumentationInitContainerResources.Load(); resources != nil {
		return *resources.DeepCopy()
	}
	var resources ResourceRequirementsWithGoMemLimit
	if extraConfig := c.ExtraConfig.Load(); extraConfig != nil {
		resources = extraConfig.InstrumentationInitContainerResources.DeepCopy()
	}
	return resources.ToResourceRequirements()
}

// ResolveInstrumentationDelivery resolves the stored requested instrumentation delivery setting to the effective
// delivery mechanism depending on the current knowledge about the Kubernetes API server version and the minimum kubelet
// version among all nodes of the cluster, and on whether the cluster is a GKE Autopilot cluster.
//
// This is derived on demand, because the minimum kubelet version is detected asynchronously after the operator manager
// has started. The mode "auto" resolves to init-container until all nodes have been inspected, and potentially to
// image-volumes afterwards (if all kubelets are recent enough).
func (c *ClusterInstrumentationConfig) ResolveInstrumentationDelivery() cluster.ResolvedInstrumentationDelivery {
	return c.resolveInstrumentationDelivery(logd.Discard())
}

// ImageVolumeDeliveryIsPossible reports whether the operator would use image volumes if the instrumentation delivery
// was set to "image-volume", based on the current knowledge about the cluster.
func (c *ClusterInstrumentationConfig) ImageVolumeDeliveryIsPossible() bool {
	return cluster.ResolveInstrumentationDelivery(
		dash0v1alpha1.InstrumentationDeliveryImageVolume,
		c.IsGkeAutopilot,
		c.kubernetesApiServerVersion,
		c.minimumKubeletVersionDetector.Get(),
		logd.Discard(),
	) == cluster.ResolvedInstrumentationDeliveryImageVolume
}

func (c *ClusterInstrumentationConfig) resolveInstrumentationDelivery(
	logger logd.Logger,
) cluster.ResolvedInstrumentationDelivery {
	requestedInstrumentationDelivery := c.requestedInstrumentationDelivery.Load()
	if requestedInstrumentationDelivery == nil {
		return cluster.ResolvedInstrumentationDeliveryInitContainer
	}
	return cluster.ResolveInstrumentationDelivery(
		*requestedInstrumentationDelivery,
		c.IsGkeAutopilot,
		c.kubernetesApiServerVersion,
		c.minimumKubeletVersionDetector.Get(),
		logger,
	)
}

type DelayConfig struct {
	// AfterEachWorkloadMillis determines the delay to wait after updating a single workload, when instrumenting
	// workloads in a namespace either when running InstrumentAtStartup or when instrumentation is enabled for a new
	// workspace via a monitoring resource.
	AfterEachWorkloadMillis uint64

	// AfterEachNamespace determines the delay to wait after updating the instrumentation in one namespace when running
	// InstrumentAtStartup.
	AfterEachNamespaceMillis uint64
}

type ModificationMode string

const (
	ModificationModeInstrumentation   ModificationMode = "instrumentation"
	ModificationModeUninstrumentation ModificationMode = "uninstrumentation"
)

type DanglingEventsTimeouts struct {
	InitialTimeout time.Duration
	Backoff        wait.Backoff
}
