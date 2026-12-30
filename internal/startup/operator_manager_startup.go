// SPDX-FileCopyrightText: Copyright 2025 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package startup

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	"github.com/go-logr/zapr"
	persesv1alpha1 "github.com/perses/perses-operator/api/v1alpha1"
	persesv1alpha2 "github.com/perses/perses-operator/api/v1alpha2"
	prometheusv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/metadata"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	crzap "sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	k8swebhook "sigs.k8s.io/controller-runtime/pkg/webhook"

	dash0dashv1alpha1 "github.com/dash0hq/dash0-operator/api/dash0/v1alpha1"
	openslov1 "github.com/dash0hq/dash0-operator/api/openslo/v1"
	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/images/pkg/common"
	"github.com/dash0hq/dash0-operator/internal/allowlistreadycheck"
	"github.com/dash0hq/dash0-operator/internal/collectors"
	"github.com/dash0hq/dash0-operator/internal/collectors/otelcolresources"
	"github.com/dash0hq/dash0-operator/internal/componentsettings"
	"github.com/dash0hq/dash0-operator/internal/controller"
	"github.com/dash0hq/dash0-operator/internal/instrumentation"
	"github.com/dash0hq/dash0-operator/internal/kubectlconnector"
	"github.com/dash0hq/dash0-operator/internal/kubectlconnector/kcresources"
	"github.com/dash0hq/dash0-operator/internal/postdelete"
	"github.com/dash0hq/dash0-operator/internal/postinstall"
	"github.com/dash0hq/dash0-operator/internal/predelete"
	"github.com/dash0hq/dash0-operator/internal/profiling"
	"github.com/dash0hq/dash0-operator/internal/profiling/prresources"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/signalcontrol"
	"github.com/dash0hq/dash0-operator/internal/signalcontrol/scresources"
	"github.com/dash0hq/dash0-operator/internal/syntheticsworker"
	"github.com/dash0hq/dash0-operator/internal/syntheticsworker/swresources"
	"github.com/dash0hq/dash0-operator/internal/targetallocator"
	"github.com/dash0hq/dash0-operator/internal/targetallocator/taresources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	zaputil "github.com/dash0hq/dash0-operator/internal/util/zap"
	"github.com/dash0hq/dash0-operator/internal/webhookcerts"
	"github.com/dash0hq/dash0-operator/internal/webhooks"
)

type environmentVariables struct {
	operatorNamespace                           string
	deploymentName                              string
	webhookServiceName                          string
	webhookServicePort                          int32
	webhookCertificatesSecretName               string
	previousCertificatesSecretName              string
	caBundleTargets                             []webhookcerts.Target
	iacPeriodicRetryEnabled                     bool
	iacPeriodicRetryInterval                    time.Duration
	autoPatchPersesDashboardConversionWebhook   bool
	managedResourceNamePrefix                   string
	operatorImage                               string
	instrumentationImage                        string
	instrumentationImagePullPolicy              corev1.PullPolicy
	collectorImage                              string
	collectorImagePullPolicy                    corev1.PullPolicy
	signalControlCollectorImage                 string
	signalControlCollectorImagePullPolicy       corev1.PullPolicy
	targetAllocatorImage                        string
	targetAllocatorImagePullPolicy              corev1.PullPolicy
	configurationReloaderImage                  string
	configurationReloaderImagePullPolicy        corev1.PullPolicy
	filelogOffsetSyncImage                      string
	filelogOffsetSyncImagePullPolicy            corev1.PullPolicy
	filelogOffsetVolumeOwnershipImage           string
	filelogOffsetVolumeOwnershipImagePullPolicy corev1.PullPolicy
	edgeProxyImage                              string
	edgeProxyImagePullPolicy                    corev1.PullPolicy
	agent0ConnectorImage                        string
	agent0ConnectorImagePullPolicy              corev1.PullPolicy
	agent0ConnectorEnabled                      bool
	agent0ConnectorServerAddress                string
	agent0ConnectorInsecure                     bool
	agent0ConnectorToken                        string
	agent0ConnectorSecretRefName                string
	agent0ConnectorSecretRefKey                 string
	kubectlConnectorOwnerClusterRole            string
	syntheticsWorkerImage                       string
	syntheticsWorkerImagePullPolicy             corev1.PullPolicy
	syntheticsWorkerEnabled                     bool
	syntheticsWorkerServerAddress               string
	syntheticsWorkerInsecure                    bool
	syntheticsWorkerPriorityClassName           string
	syntheticsWorkerBrowserChecksEnabled        bool
	ebpfProfilerEnabled                         bool
	ebpfProfilerImage                           string
	ebpfProfilerImagePullPolicy                 corev1.PullPolicy
	debuginfoProxyImage                         string
	debuginfoProxyImagePullPolicy               corev1.PullPolicy
	nodeIp                                      string
	nodeName                                    string
	podIp                                       string
	sendBatchSize                               *uint32
	sendBatchMaxSize                            *uint32
	sendingQueueSizeMiB                         *uint32
	fileLogMaxLogSizeBytes                      *uint64
	k8sAttributesDisableReplicasetInformer      bool
	k8sAttributesDisableJobInformer             bool
	k8sAttributesWaitForMetadata                bool
	k8sAttributesWaitForMetadataTimeout         string
	k8sAttributesShareProcessor                 bool
	kubeletStatsAutoDetectEndpoint              bool
	kubeletStatsReceiverConfig                  *util.KubeletStatsReceiverConfig
	instrumentationDebug                        bool
	disabledAutoInstrumentationRuntimes         []util.AutoInstrumentationRuntime
	debugVerbosityDetailed                      bool
	disableCollectorResourceWatches             bool
	enablePprofExtension                        bool
	compressConfigMaps                          bool
}

type commandLineArguments struct {
	isUninstrumentAll                                                     bool
	autoOperatorConfigurationResourceAvailableCheck                       bool
	webhookEndpointReadyCheck                                             bool
	allowlistSynchronizerReadyCheck                                       bool
	allowlistVersion                                                      string
	deleteAllowlistSynchronizer                                           bool
	operatorConfigurationManagedViaHelm                                   bool
	operatorConfigurationEndpoint                                         string
	operatorConfigurationToken                                            string
	operatorConfigurationSecretRefName                                    string
	operatorConfigurationSecretRefKey                                     string
	operatorConfigurationDataset                                          string
	operatorConfigurationApiEndpoint                                      string
	operatorConfigurationKeepaliveTime                                    string
	operatorConfigurationKeepaliveTimeout                                 string
	operatorConfigurationKeepalivePermitWithoutStream                     bool
	operatorConfigurationSelfMonitoringEnabled                            bool
	operatorConfigurationKubernetesInfrastructureMetricsCollectionEnabled bool
	operatorConfigurationKubernetesObjectCollectionEnabled                bool
	operatorConfigurationCollectClusterScopedObjects                      bool
	operatorConfigurationCollectConfigMapData                             bool
	operatorConfigurationCollectPodLabelsAndAnnotationsEnabled            bool
	operatorConfigurationCollectNamespaceLabelsAndAnnotationsEnabled      bool
	operatorConfigurationCollectNodeLabelsAndAnnotationsEnabled           bool
	operatorConfigurationPrometheusCrdSupportEnabled                      bool
	operatorConfigurationProfilingEnabled                                 bool
	operatorConfigurationEbpfProfilerEnabled                              bool
	operatorConfigurationEbpfProfilerPIDNamespaceTranslationMode          string
	operatorConfigurationEbpfProfilerEnableOOMProfiling                   bool
	operatorConfigurationClusterName                                      string
	operatorConfigurationAutoMonitorNamespacesEnabled                     bool
	operatorConfigurationAutoMonitorNamespacesLabelSelector               string
	operatorConfigurationInstrumentationDelivery                          dash0v1alpha1.InstrumentationDelivery
	telemetryCollectionEnabled                                            bool
	instrumentationEnabled                                                bool
	featureSignalControlEnabled                                           bool
	signalControlSceOnlyMode                                              bool
	forceUseOpenTelemetryCollectorServiceUrl                              bool
	isGkeAutopilot                                                        bool
	awsAccountId                                                          string
	isOpenShift                                                           bool
	disableOpenTelemetryCollectorHostPorts                                bool
	otlpGrpcHostPort                                                      int
	otlpHttpHostPort                                                      int
	otelCollectorDaemonSetServiceAccountName                              string
	ebpfProfilerServiceAccountName                                        string
	instrumentationDelays                                                 *util.DelayConfig
	metricsAddr                                                           string
	enableLeaderElection                                                  bool
	probeAddr                                                             string
	secureMetrics                                                         bool
	enableHTTP2                                                           bool
	logLevel                                                              string
}

// pprofLogger adapts logd.Logger to common.PprofLogger. The shared helper logs in the slog style, while logd.Logger
// inherits logr's Error(err, msg, keysAndValues...) signature; the error itself arrives as a key/value pair in args.
type pprofLogger struct {
	logger logd.Logger
}

func (l pprofLogger) Info(msg string, args ...any) {
	l.logger.Info(msg, args...)
}

func (l pprofLogger) Warn(msg string, args ...any) {
	l.logger.Warn(msg, args...)
}

func (l pprofLogger) Error(msg string, args ...any) {
	l.logger.Error(nil, msg, args...)
}

const (
	operatorConfigurationProfilingEnabledFlagName = "operator-configuration-profiling-enabled"

	operatorNamespaceEnvVarName                           = "DASH0_OPERATOR_NAMESPACE"
	deploymentNameEnvVarName                              = "DASH0_DEPLOYMENT_NAME"
	webhookServiceNameEnvVarName                          = "DASH0_WEBHOOK_SERVICE_NAME"
	webhookServicePortEnvVarName                          = "DASH0_WEBHOOK_SERVICE_PORT"
	webhookCertificatesSecretNameEnvVarName               = "DASH0_WEBHOOK_CERTIFICATES_SECRET_NAME"
	previousCertificatesSecretNameEnvVarName              = "DASH0_PREVIOUS_CERTIFICATES_SECRET_NAME"
	caBundleTargetsEnvVarName                             = "DASH0_CA_BUNDLE_TARGETS"
	persesDashboardAutoPatchConversionWebhookEnvVarName   = "DASH0_PERSES_DASHBOARD_AUTO_PATCH_CONVERSION_WEBHOOK"
	periodicRetryEnabledEnvVarName                        = "DASH0_IAC_PERIODIC_RETRY_ENABLED"
	periodicRetryIntervalEnvVarName                       = "DASH0_IAC_PERIODIC_RETRY_INTERVAL"
	managedResourceNamePrefixEnvVarName                   = "DASH0_MANAGED_RESOURCE_NAME_PREFIX"
	operatorImageEnvVarName                               = "DASH0_OPERATOR_IMAGE"
	instrumentationImageEnvVarName                        = "DASH0_INSTRUMENTATION_IMAGE"
	instrumentationImagePullPolicyEnvVarName              = "DASH0_INSTRUMENTATION_IMAGE_PULL_POLICY"
	collectorImageEnvVarName                              = "DASH0_COLLECTOR_IMAGE"
	collectorImageImagePullPolicyEnvVarName               = "DASH0_COLLECTOR_IMAGE_PULL_POLICY"
	signalControlCollectorImageEnvVarName                 = "DASH0_SIGNAL_CONTROL_COLLECTOR_IMAGE"
	signalControlCollectorImagePullPolicyEnvVarName       = "DASH0_SIGNAL_CONTROL_COLLECTOR_IMAGE_PULL_POLICY"
	targetAllocatorImageEnvVarName                        = "DASH0_TARGET_ALLOCATOR_IMAGE"
	targetAllocatorImageImagePullPolicyEnvVarName         = "DASH0_TARGET_ALLOCATOR_IMAGE_PULL_POLICY"
	configurationReloaderImageEnvVarName                  = "DASH0_CONFIGURATION_RELOADER_IMAGE"
	configurationReloaderImagePullPolicyEnvVarName        = "DASH0_CONFIGURATION_RELOADER_IMAGE_PULL_POLICY"
	filelogOffsetSyncImageEnvVarName                      = "DASH0_FILELOG_OFFSET_SYNC_IMAGE"
	filelogOffsetSyncImagePullPolicyEnvVarName            = "DASH0_FILELOG_OFFSET_SYNC_IMAGE_PULL_POLICY"
	filelogOffsetVolumeOwnershipImageEnvVarName           = "DASH0_FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE"
	filelogOffsetVolumeOwnershipImagePullPolicyEnvVarName = "DASH0_FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_PULL_POLICY"
	edgeProxyImageEnvVarName                              = "DASH0_EDGE_PROXY_IMAGE"
	edgeProxyImagePullPolicyEnvVarName                    = "DASH0_EDGE_PROXY_IMAGE_PULL_POLICY"
	kubectlConnectorImageEnvVarName                       = "DASH0_KUBECTL_CONNECTOR_IMAGE"
	kubectlConnectorImagePullPolicyEnvVarName             = "DASH0_KUBECTL_CONNECTOR_IMAGE_PULL_POLICY"
	kubectlConnectorEnabledEnvVarName                     = "DASH0_KUBECTL_CONNECTOR_ENABLED"
	kubectlConnectorServerAddressEnvVarName               = "DASH0_KUBECTL_CONNECTOR_SERVER_ADDRESS"
	kubectlConnectorInsecureEnvVarName                    = "DASH0_KUBECTL_CONNECTOR_INSECURE"
	kubectlConnectorTokenEnvVarName                       = "DASH0_KUBECTL_CONNECTOR_TOKEN"
	kubectlConnectorSecretRefNameEnvVarName               = "DASH0_KUBECTL_CONNECTOR_SECRET_REF_NAME"
	kubectlConnectorSecretRefKeyEnvVarName                = "DASH0_KUBECTL_CONNECTOR_SECRET_REF_KEY"
	kubectlConnectorOwnerClusterRoleEnvVarName            = "DASH0_KUBECTL_CONNECTOR_OWNER_CLUSTER_ROLE"
	kubectlConnectorEnvVarNamePrefix                      = "DASH0_KUBECTL_CONNECTOR_"
	legacyKubectlConnectorEnvVarNamePrefix                = "DASH0_AGENT0_CONNECTOR_"
	syntheticsWorkerImageEnvVarName                       = "DASH0_SYNTHETICS_WORKER_IMAGE"
	syntheticsWorkerImagePullPolicyEnvVarName             = "DASH0_SYNTHETICS_WORKER_IMAGE_PULL_POLICY"
	syntheticsWorkerEnabledEnvVarName                     = "DASH0_SYNTHETICS_WORKER_ENABLED"
	syntheticsWorkerServerAddressEnvVarName               = "DASH0_SYNTHETICS_WORKER_SERVER_ADDRESS"
	syntheticsWorkerInsecureEnvVarName                    = "DASH0_SYNTHETICS_WORKER_INSECURE"
	syntheticsWorkerPriorityClassNameEnvVarName           = "DASH0_SYNTHETICS_WORKER_PRIORITY_CLASS_NAME"
	syntheticsWorkerBrowserChecksEnabledEnvVarName        = "DASH0_SYNTHETICS_WORKER_BROWSER_CHECKS_ENABLED"
	ebpfProfilerEnabledEnvVarName                         = "DASH0_EBPF_PROFILER_ENABLED"
	ebpfProfilerImageEnvVarName                           = "DASH0_EBPF_PROFILER_IMAGE"
	ebpfProfilerImagePullPolicyEnvVarName                 = "DASH0_EBPF_PROFILER_IMAGE_PULL_POLICY"
	debuginfoProxyImageEnvVarName                         = "DASH0_DEBUGINFO_PROXY_IMAGE"
	debuginfoProxyImagePullPolicyEnvVarName               = "DASH0_DEBUGINFO_PROXY_IMAGE_PULL_POLICY"
	k8sNodeIpEnvVarName                                   = "K8S_NODE_IP"
	k8sNodeNameEnvVarName                                 = "K8S_NODE_NAME"
	k8sPodIpEnvVarName                                    = "K8S_POD_IP"

	developmentModeEnvVarName                        = "DASH0_DEVELOPMENT_MODE"
	instrumentationDebugEnvVarName                   = "DASH0_INSTRUMENTATION_DEBUG"
	enableDotnetAutoInstrumentationEnvVarName        = "DASH0_ENABLE_DOTNET_AUTO_INSTRUMENTATION"
	enableJvmAutoInstrumentationEnvVarName           = "DASH0_ENABLE_JVM_AUTO_INSTRUMENTATION"
	enableNodeJsAutoInstrumentationEnvVarName        = "DASH0_ENABLE_NODEJS_AUTO_INSTRUMENTATION"
	enablePythonAutoInstrumentationEnvVarName        = "DASH0_ENABLE_PYTHON_AUTO_INSTRUMENTATION"
	enableRubyAutoInstrumentationEnvVarName          = "DASH0_ENABLE_RUBY_AUTO_INSTRUMENTATION"
	disableCollectorResourceWatchesEnvVarName        = "DASH0_DISABLE_COLLECTOR_RESOURCE_WATCHES"
	debugVerbosityDetailedEnvVarName                 = "OTEL_COLLECTOR_DEBUG_VERBOSITY_DETAILED"
	sendBatchSizeEnvVarName                          = "OTEL_COLLECTOR_SEND_BATCH_SIZE"
	sendBatchMaxSizeEnvVarName                       = "OTEL_COLLECTOR_SEND_BATCH_MAX_SIZE"
	sendingQueueSizeMiBEnvVarName                    = "OTEL_COLLECTOR_SENDING_QUEUE_SIZE_MIB"
	fileLogMaxLogSizeEnvVarName                      = "OTEL_COLLECTOR_FILE_LOG_MAX_LOG_SIZE"
	k8sAttributesDisableReplicasetInformerEnvVarName = "OTEL_COLLECTOR_K8SATTRIBUTES_DISABLE_REPLICASET_INFORMER"
	k8sAttributesDisableJobInformerEnvVarName        = "OTEL_COLLECTOR_K8SATTRIBUTES_DISABLE_JOB_INFORMER"
	k8sAttributesWaitForMetadataEnvVarName           = "OTEL_COLLECTOR_K8SATTRIBUTES_WAIT_FOR_METADATA"
	k8sAttributesWaitForMetadataTimeoutEnvVarName    = "OTEL_COLLECTOR_K8SATTRIBUTES_WAIT_FOR_METADATA_TIMEOUT"
	k8sAttributesShareProcessorEnvVarName            = "OTEL_COLLECTOR_K8SATTRIBUTES_SHARE_PROCESSOR_BETWEEN_PIPELINES"
	enablePprofExtensionEnvVarName                   = "OTEL_COLLECTOR_ENABLE_PPROF_EXTENSION"
	compressConfigMapsEnvVarName                     = "OTEL_COLLECTOR_COMPRESS_CONFIG_MAPS"
	kubeletStatsAutoDetectEndpointEnvVarName         = "OTEL_COLLECTOR_KUBELETSTATS_AUTO_DETECT_ENDPOINT"
	kubeletStatsEndpointEnvVarName                   = "OTEL_COLLECTOR_KUBELETSTATS_ENDPOINT"
	kubeletStatsAuthTypeEnvVarName                   = "OTEL_COLLECTOR_KUBELETSTATS_AUTH_TYPE"
	kubeletStatsInsecureSkipVerifyEnvVarName         = "OTEL_COLLECTOR_KUBELETSTATS_INSECURE_SKIP_VERIFY"

	//nolint
	mandatoryEnvVarMissingMessageTemplate = "cannot start the Dash0 operator, the mandatory environment variable \"%s\" is missing"

	// The Helm values behind the OTLP host port CLI flags. Validation errors name these rather than the flags, since
	// the Helm chart is how the operator is configured; the flags are only how the values arrive.
	otlpGrpcHostPortHelmValue = "operator.collectors.otlpGrpcHostPort"
	otlpHttpHostPortHelmValue = "operator.collectors.otlpHttpHostPort"

	envVarValueTrue = "true"

	// defaultPeriodicRetryInterval is the fallback interval for the periodic synchronization retry job, used when
	// DASH0_IAC_PERIODIC_RETRY_INTERVAL is unset or cannot be parsed as a positive duration.
	defaultPeriodicRetryInterval = 10 * time.Minute
)

var (
	setupLog logd.Logger

	leaderElectionAwareRunnable     = util.NewLeaderElectionAwareRunnable()
	startupTasksK8sClient           client.Client
	isDocker                        bool
	oTelSdkStarter                  *selfmonitoringapiaccess.OTelSdkStarter
	operatorDeploymentSelfReference *appsv1.Deployment
	envVars                         environmentVariables
	extraConfig                     util.ExtraConfig
	extraConfigDefaults             util.ExtraConfig
	extraConfigMapWatcher           = util.NewExtraConfigWatcher()

	// webhookCertificates is only set if the webhook certificates are managed by the operator (self-signed mode of the
	// Helm chart). It is nil if they are provided via a mounted Secret, for example by cert-manager.
	webhookCertificates *webhookcerts.Manager

	persesDashboardSynchronizationQueue *controller.ThirdPartyResourceSyncQueue
	prometheusRuleSynchronizationQueue  *controller.ThirdPartyResourceSyncQueue
)

var (
	runtimeScheme = runtime.NewScheme()
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(runtimeScheme))
	utilruntime.Must(dash0v1alpha1.AddToScheme(runtimeScheme))
	utilruntime.Must(dash0dashv1alpha1.AddToScheme(runtimeScheme))
	utilruntime.Must(dash0v1beta1.AddToScheme(runtimeScheme))
	utilruntime.Must(openslov1.AddToScheme(runtimeScheme))

	// required for Perses dashboard controller and Prometheus rules controller.
	utilruntime.Must(apiextensionsv1.AddToScheme(runtimeScheme))
	utilruntime.Must(persesv1alpha1.AddToScheme(runtimeScheme))
	utilruntime.Must(persesv1alpha2.AddToScheme(runtimeScheme))
	utilruntime.Must(prometheusv1.AddToScheme(runtimeScheme))
}

func Start() {
	ctx := context.Background()

	developmentMode := readBooleanEnvVar(developmentModeEnvVarName)

	cliArgs := defineCommandLineArguments(flag.CommandLine)
	opts, appliedEnvVars, parseErr := parseCommandLineOptions(cliArgs, developmentMode)
	if parseErr != nil {
		fmt.Fprintln(os.Stderr, parseErr.Error())
		os.Exit(1)
	}
	crZapOpts := crzap.UseFlagOptions(&opts)

	// Maintenance note: setupLog is not yet initialized before the call to setUpLogging.
	delegatingZapCoreWrapper := setUpLogging(crZapOpts)
	// setupLog is initialized after this point and can be used

	setupLog.Debug("development/debug mode enabled")
	logAppliedEnvVarDefaults(appliedEnvVars)

	common.StartPprofServerIfConfigured(pprofLogger{logger: setupLog})

	if cliArgs.isUninstrumentAll {
		if err := deleteMonitoringResourcesInAllNamespaces(setupLog); err != nil {
			setupLog.Error(err, "deleting the Dash0 monitoring resources in all namespaces failed")
			os.Exit(1)
		}
		os.Exit(0)
	}
	if cliArgs.autoOperatorConfigurationResourceAvailableCheck {
		if err := waitForOperatorConfigurationResourceAvailability(ctx, setupLog); err != nil {
			setupLog.Error(err, "waiting for the Dash0 operator configuration resource to become available has failed")
			os.Exit(1)
		}
		os.Exit(0)
	}
	if cliArgs.webhookEndpointReadyCheck {
		if err := waitForWebhookEndpointReadiness(ctx, setupLog); err != nil {
			setupLog.Error(err, "waiting for the Dash0 operator webhook service endpoint to become ready has failed")
			os.Exit(1)
		}
		os.Exit(0)
	}
	if cliArgs.allowlistSynchronizerReadyCheck {
		if cliArgs.allowlistVersion == "" {
			setupLog.Error(
				fmt.Errorf("missing required flag"),
				"--allowlist-version is required when using --allowlist-synchronizer-ready-check",
			)
			os.Exit(1)
		}
		if err := waitForAllowlistSynchronizerReadiness(setupLog, cliArgs.allowlistVersion); err != nil {
			setupLog.Error(err, "waiting for the AllowlistSynchronizer resource to become ready has failed")
			os.Exit(1)
		}
		os.Exit(0)
	}
	if cliArgs.deleteAllowlistSynchronizer {
		if err := deleteDash0AllowlistSynchronizer(ctx, setupLog); err != nil {
			setupLog.Error(err, "deleting the AllowlistSynchronizer resource failed")
			os.Exit(1)
		}
		os.Exit(0)
	}

	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancelation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("disabling http/2")
		c.NextProtos = []string{"http/1.1"}
	}

	var tlsOpts []func(*tls.Config)
	if !cliArgs.enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	var err error
	if err = readEnvironmentVariables(setupLog); err != nil {
		setupLog.Error(err, "cannot read environment variables")
		os.Exit(1)
	}

	webhookServerTlsOpts := tlsOpts
	var webhookCertificatesStore *webhookcerts.Store
	if envVars.webhookCertificatesSecretName != "" {
		// The serving certificate is managed by the operator and served from memory, instead of from a mounted Secret.
		webhookCertificatesStore = webhookcerts.NewStore()
		webhookServerTlsOpts = append(slices.Clone(tlsOpts), func(c *tls.Config) {
			c.GetCertificate = webhookCertificatesStore.GetCertificate
		})
	}
	webhookServer := newDrainingWebhookServer(
		k8swebhook.NewServer(
			k8swebhook.Options{
				TLSOpts: webhookServerTlsOpts,
			},
		),
	)
	if err = validateOtlpHostPorts(cliArgs.otlpGrpcHostPort, cliArgs.otlpHttpHostPort); err != nil {
		setupLog.Error(err, "invalid OTLP collector host port configuration")
		os.Exit(1)
	}
	cliArgs.isOpenShift = resolveOpenShiftMode(flag.CommandLine, cliArgs.isOpenShift, setupLog)
	cliArgs.operatorConfigurationProfilingEnabled = resolveOperatorConfigurationProfilingEnabled(
		flag.CommandLine,
		cliArgs.operatorConfigurationProfilingEnabled,
		cliArgs.operatorConfigurationEbpfProfilerEnabled,
	)
	extraConfigDefaults = util.ExtraConfigDefaultsFor(cliArgs.isGkeAutopilot, cliArgs.isOpenShift)
	if err = readExtraConfigMap(extraConfigDefaults); err != nil {
		setupLog.Error(err, "cannot read extra config map file at startup")
		os.Exit(1)
	}
	if err = extraConfigMapWatcher.StartWatch(extraConfigDefaults, setupLog); err != nil {
		setupLog.Error(err, "cannot establish file watch for extra config map")
		os.Exit(1)
	}

	if err = initStartupTasksK8sClient(setupLog); err != nil {
		os.Exit(1)
	}
	detectDocker(
		ctx,
		startupTasksK8sClient,
		setupLog,
	)
	if operatorDeploymentSelfReference, err = findDeploymentReference(
		ctx,
		startupTasksK8sClient,
		envVars.operatorNamespace,
		envVars.deploymentName,
		setupLog,
	); err != nil {
		setupLog.Error(err, "The Dash0 operator manager lookup for its own deployment failed.")
		os.Exit(1)
	}

	// The signal handler can only be set up once; the webhook certificates controller and the manager share it. Both
	// keep running for shutdownDelay after the signal, so the webhook server keeps serving with up-to-date certificates.
	signalHandlerCtx := delayCancellation(ctrl.SetupSignalHandler(), shutdownDelay, webhookServer.startDraining, setupLog)
	if webhookCertificatesStore != nil {
		startWebhookCertificatesManagement(ctx, signalHandlerCtx, webhookCertificatesStore)
	}

	var operatorConfigurationValues *OperatorConfigurationValues
	if operatorConfigurationIsManagedViaHelm(cliArgs) {
		operatorConfigurationValues = &OperatorConfigurationValues{
			Endpoint: cliArgs.operatorConfigurationEndpoint,
			Token:    cliArgs.operatorConfigurationToken,
			SecretRef: SecretRef{
				Name: cliArgs.operatorConfigurationSecretRefName,
				Key:  cliArgs.operatorConfigurationSecretRefKey,
			},
			SelfMonitoringEnabled: cliArgs.operatorConfigurationSelfMonitoringEnabled,
			//nolint:lll
			KubernetesInfrastructureMetricsCollectionEnabled: cliArgs.operatorConfigurationKubernetesInfrastructureMetricsCollectionEnabled,
			KubernetesObjectCollectionEnabled:                cliArgs.operatorConfigurationKubernetesObjectCollectionEnabled,
			CollectClusterScopedObjects:                      cliArgs.operatorConfigurationCollectClusterScopedObjects,
			CollectConfigMapData:                             cliArgs.operatorConfigurationCollectConfigMapData,
			InstrumentationDelivery:                          cliArgs.operatorConfigurationInstrumentationDelivery,
			CollectPodLabelsAndAnnotationsEnabled:            cliArgs.operatorConfigurationCollectPodLabelsAndAnnotationsEnabled,
			CollectNamespaceLabelsAndAnnotationsEnabled:      cliArgs.operatorConfigurationCollectNamespaceLabelsAndAnnotationsEnabled,
			CollectNodeLabelsAndAnnotationsEnabled:           cliArgs.operatorConfigurationCollectNodeLabelsAndAnnotationsEnabled,
			PrometheusCrdSupportEnabled:                      cliArgs.operatorConfigurationPrometheusCrdSupportEnabled,
			ProfilingEnabled:                                 cliArgs.operatorConfigurationProfilingEnabled,
			EbpfProfilerEnabled:                              cliArgs.operatorConfigurationEbpfProfilerEnabled,
			EbpfProfilerPIDNamespaceTranslationMode:          cliArgs.operatorConfigurationEbpfProfilerPIDNamespaceTranslationMode,
			EbpfProfilerEnableOOMProfiling:                   cliArgs.operatorConfigurationEbpfProfilerEnableOOMProfiling,
			TelemetryCollectionEnabled:                       cliArgs.telemetryCollectionEnabled,
			ClusterName:                                      cliArgs.operatorConfigurationClusterName,
			AutoMonitorNamespacesEnabled:                     cliArgs.operatorConfigurationAutoMonitorNamespacesEnabled,
			AutoMonitorNamespacesLabelSelector:               cliArgs.operatorConfigurationAutoMonitorNamespacesLabelSelector,
		}
		if len(cliArgs.operatorConfigurationApiEndpoint) > 0 {
			operatorConfigurationValues.ApiEndpoint = cliArgs.operatorConfigurationApiEndpoint
		}
		if len(cliArgs.operatorConfigurationDataset) > 0 {
			operatorConfigurationValues.Dataset = cliArgs.operatorConfigurationDataset
		}
		if len(cliArgs.operatorConfigurationKeepaliveTime) > 0 {
			operatorConfigurationValues.KeepaliveTime = cliArgs.operatorConfigurationKeepaliveTime
		}
		if len(cliArgs.operatorConfigurationKeepaliveTimeout) > 0 {
			operatorConfigurationValues.KeepaliveTimeout = cliArgs.operatorConfigurationKeepaliveTimeout
		}
		if cliArgs.operatorConfigurationKeepalivePermitWithoutStream {
			operatorConfigurationValues.KeepalivePermitWithoutStream = true
		}
	}

	if err = startOperatorManager(
		ctx,
		signalHandlerCtx,
		cliArgs,
		tlsOpts,
		webhookServer,
		operatorConfigurationValues,
		delegatingZapCoreWrapper,
		developmentMode,
	); err != nil {
		setupLog.Error(err, "The Dash0 operator manager process failed to start.")
		os.Exit(1)
	}
}

func defineCommandLineArguments(fs *flag.FlagSet) *commandLineArguments {
	cliArgs := &commandLineArguments{}
	fs.BoolVar(
		&cliArgs.isUninstrumentAll,
		"uninstrument-all",
		false,
		"If set, the process will remove all Dash0 monitoring resources from all namespaces in the cluster, then "+
			"exit. This will trigger the Dash0 monitoring resources' finalizers in each namespace, which in turn will "+
			"revert the instrumentation of all workloads in all namespaces.",
	)
	fs.BoolVar(
		&cliArgs.autoOperatorConfigurationResourceAvailableCheck,
		"auto-operator-configuration-resource-available-check",
		false,
		"If set, the process will only wait until the Dash0 operator configuration resource has been created and "+
			"becomes available, then exit.",
	)
	fs.BoolVar(
		&cliArgs.webhookEndpointReadyCheck,
		"dash0-webhook-endpoint-ready-check",
		false,
		"If set, the process will only wait until the Dash0 operator's webhook service endpoint has a port assigned "+
			"and is marked as ready (that is, until the API server is actually able to reach the webhook), then exit.",
	)
	fs.BoolVar(
		&cliArgs.allowlistSynchronizerReadyCheck,
		"allowlist-synchronizer-ready-check",
		false,
		"If set, the process will wait until the GKE Autopilot AllowlistSynchronizer resource is ready, then exit.",
	)
	fs.StringVar(
		&cliArgs.allowlistVersion,
		"allowlist-version",
		"",
		"The version of the Dash0 operator allowlist to wait for (e.g. v1.0.5). Used with --allowlist-synchronizer-ready-check.",
	)
	fs.BoolVar(
		&cliArgs.deleteAllowlistSynchronizer,
		"delete-allowlist-synchronizer",
		false,
		"If set, the process will remove the GKE Autopilot AllowlistSynchronizer resource from the cluster, then "+
			"exit.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationManagedViaHelm,
		"operator-configuration-managed-via-helm",
		false,
		"If set, the operator manager creates and updates the operator configuration resource from the values provided "+
			"via Helm, that is, from the operator-configuration-* arguments and the exports in the extra config map.",
	)
	fs.StringVar(
		&cliArgs.operatorConfigurationEndpoint,
		"operator-configuration-endpoint",
		"",
		"The Dash0 endpoint gRPC URL for creating an operator configuration resource.",
	)
	fs.StringVar(
		&cliArgs.operatorConfigurationToken,
		"operator-configuration-token",
		"",
		"The Dash0 auth token for creating an operator configuration resource.",
	)
	fs.StringVar(
		&cliArgs.operatorConfigurationSecretRefName,
		"operator-configuration-secret-ref-name",
		"",
		"The name of an existing Kubernetes secret containing the Dash0 auth token, used to creating an operator "+
			"configuration resource.",
	)
	fs.StringVar(
		&cliArgs.operatorConfigurationSecretRefKey,
		"operator-configuration-secret-ref-key",
		"",
		"The key in an existing Kubernetes secret containing the Dash0 auth token, used to creating an operator "+
			"configuration resource.",
	)
	fs.StringVar(
		&cliArgs.operatorConfigurationDataset,
		"operator-configuration-dataset",
		"default",
		"The Dash0 dataset into which telemetry will be reported and which will be used for API access.",
	)
	fs.StringVar(
		&cliArgs.operatorConfigurationApiEndpoint,
		"operator-configuration-api-endpoint",
		"",
		"The Dash0 API endpoint for managing dashboards, check rules, synthetic checks and views via the operator.",
	)
	fs.StringVar(
		&cliArgs.operatorConfigurationKeepaliveTime,
		"operator-configuration-keepalive-time",
		"",
		"The keepalive time for the gRPC connection to the Dash0 backend; will be ignored if "+
			"operator-configuration-endpoint is not set.",
	)
	fs.StringVar(
		&cliArgs.operatorConfigurationKeepaliveTimeout,
		"operator-configuration-keepalive-timeout",
		"",
		"The keepalive timeout for the gRPC connection to the Dash0 backend; will be ignored if "+
			"operator-configuration-endpoint is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationKeepalivePermitWithoutStream,
		"operator-configuration-keepalive-permit-without-stream",
		false,
		"Whether to allow keepalive pings when there are no active gRPC streams; will be ignored if "+
			"operator-configuration-endpoint is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationSelfMonitoringEnabled,
		"operator-configuration-self-monitoring-enabled",
		true,
		"Whether to set selfMonitoring.enabled on the operator configuration resource; will be ignored if "+
			"operator-configuration-endpoint is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationKubernetesInfrastructureMetricsCollectionEnabled,
		"operator-configuration-kubernetes-infrastructure-metrics-collection-enabled",
		true,
		"The value for kubernetesInfrastructureMetricsCollection.enabled on the operator configuration resource; "+
			"will be ignored if operator-configuration-endpoint is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationKubernetesObjectCollectionEnabled,
		"operator-configuration-kubernetes-object-collection-enabled",
		false,
		"The value for kubernetesObjectCollection.enabled on the operator configuration resource; "+
			"will be ignored if operator-configuration-endpoint is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationCollectClusterScopedObjects,
		"operator-configuration-kubernetes-object-collection-collect-cluster-scoped-objects",
		true,
		"The value for kubernetesObjectCollection.collectClusterScopedObjects on the operator configuration "+
			"resource; will be ignored if operator-configuration-endpoint is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationCollectConfigMapData,
		"operator-configuration-kubernetes-object-collection-collect-config-map-data",
		false,
		"The value for kubernetesObjectCollection.collectConfigMapData on the operator configuration "+
			"resource; will be ignored if operator-configuration-endpoint is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationCollectPodLabelsAndAnnotationsEnabled,
		"operator-configuration-collect-pod-labels-and-annotations-enabled",
		true,
		"The value for collectPodLabelsAndAnnotations.enabled on the operator configuration resource; "+
			"will be ignored if operator-configuration-endpoint is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationCollectNamespaceLabelsAndAnnotationsEnabled,
		"operator-configuration-collect-namespace-labels-and-annotations-enabled",
		true,
		"The value for collectNamespaceLabelsAndAnnotations.enabled on the operator configuration resource; "+
			"will be ignored if operator-configuration-endpoint is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationCollectNodeLabelsAndAnnotationsEnabled,
		"operator-configuration-collect-node-labels-and-annotations-enabled",
		true,
		"The value for collectNodeLabelsAndAnnotations.enabled on the operator configuration resource; "+
			"will be ignored if operator-configuration-endpoint is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationPrometheusCrdSupportEnabled,
		"operator-configuration-prometheus-crd-support-enabled",
		false,
		"The value for prometheusCrdSupport.enabled on the operator configuration resource; "+
			"will be ignored if operator-configuration-endpoint is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationProfilingEnabled,
		operatorConfigurationProfilingEnabledFlagName,
		false,
		"The value for profiling.enabled on the operator configuration resource; if not set, it follows "+
			"operator-configuration-ebpf-profiler-enabled; will be ignored if operator-configuration-endpoint is not "+
			"set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationEbpfProfilerEnabled,
		"operator-configuration-ebpf-profiler-enabled",
		false,
		"The value for profiling.ebpfProfiler.enabled on the operator configuration resource.",
	)
	fs.StringVar(
		&cliArgs.operatorConfigurationEbpfProfilerPIDNamespaceTranslationMode,
		"operator-configuration-ebpf-profiler-pid-namespace-translation-mode",
		"",
		"The value for profiling.ebpfProfiler.pidNamespaceTranslationMode on the operator configuration resource; "+
			"will be ignored if operator-configuration-ebpf-profiler-enabled is not set.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationEbpfProfilerEnableOOMProfiling,
		"operator-configuration-ebpf-profiler-enable-oom-profiling",
		false,
		"The value for profiling.ebpfProfiler.enableOOMProfiling on the operator configuration resource; "+
			"will be ignored if operator-configuration-ebpf-profiler-enabled is not set.",
	)
	fs.BoolVar(
		&cliArgs.telemetryCollectionEnabled,
		"dash0-telemetry-collection-enabled",
		true,
		"The value for telemetryCollection.enabled on the operator configuration resource.",
	)
	fs.BoolVar(
		&cliArgs.instrumentationEnabled,
		"dash0-instrumentation-enabled",
		true,
		"Whether workloads are instrumented. If false, the operator does not instrument workloads and rejects "+
			"Dash0 monitoring resources and monitoring templates with instrumentWorkloads.mode other than none. "+
			"Setting --dash0-telemetry-collection-enabled=false implies --dash0-instrumentation-enabled=false.",
	)
	fs.StringVar(
		&cliArgs.logLevel,
		"dash0-log-level",
		"info",
		"The log level for the operator manager (debug, info, warn, error). Ignored when development mode is active.",
	)
	fs.BoolVar(
		&cliArgs.featureSignalControlEnabled,
		"dash0-feature-signal-control-enabled",
		false,
		"Enable SignalControl features (sampling, RED metrics, Edge Proxy).",
	)
	fs.StringVar(
		&cliArgs.operatorConfigurationClusterName,
		"operator-configuration-cluster-name",
		"",
		"The clusterName to set on the operator configuration resource; will be ignored if"+
			"operator-configuration-endpoint is not set. If set, the value will be added as the resource attribute "+
			"k8s.cluster.name to all telemetry.",
	)
	fs.BoolVar(
		&cliArgs.operatorConfigurationAutoMonitorNamespacesEnabled,
		"operator-configuration-auto-monitor-namespaces-enabled",
		false,
		"The value for autoMonitorNamespaces.enabled on the operator configuration resource; "+
			"will be ignored if operator-configuration-endpoint is not set.",
	)
	fs.StringVar(
		&cliArgs.operatorConfigurationAutoMonitorNamespacesLabelSelector,
		"operator-configuration-auto-monitor-namespaces-label-selector",
		"",
		"The value for autoMonitorNamespaces.labelSelector on the operator configuration resource; "+
			"will be ignored if operator-configuration-endpoint is not set.",
	)
	fs.Func(
		"operator-configuration-instrumentation-delivery",
		"The value for spec.instrumentWorkloads.instrumentationDelivery on the operator configuration resource. "+
			"Allowed values are \"auto\", \"image-volume\" and \"init-container\". Will be ignored if "+
			"operator-configuration-endpoint is not set.",
		func(value string) error {
			cliArgs.operatorConfigurationInstrumentationDelivery = dash0v1alpha1.InstrumentationDelivery(value)
			return nil
		},
	)
	fs.BoolVar(
		&cliArgs.forceUseOpenTelemetryCollectorServiceUrl,
		"dash0-force-use-otel-collector-service-url",
		false,
		"When modifying workloads, always use the service URL of the OpenTelemetry collector DaemonSet, instead of "+
			"routing telemetry from workloads via node-local traffic to the node IP/host port of the collector pod.",
	)
	fs.BoolVar(
		&cliArgs.isGkeAutopilot,
		"dash0-gke-autopilot",
		false,
		"Whether the operator is running on GKE Autopilot.",
	)
	fs.Func(
		"dash0-aws-account-id",
		"The AWS account ID of the cluster (twelve digits). On EKS, the collector daemonset adds it as the resource "+
			"attribute cloud.account.id. If not set, the account ID is taken from the IAM role of the operator manager "+
			"(IRSA), if it has one. Ignored on clusters that are not EKS clusters.",
		func(value string) error {
			if value != "" && !cluster.IsValidAwsAccountId(value) {
				return fmt.Errorf("the AWS account ID must have twelve digits, but was %q", value)
			}
			cliArgs.awsAccountId = value
			return nil
		},
	)
	fs.BoolVar(
		&cliArgs.isOpenShift,
		openShiftFlagName,
		false,
		"Whether the operator is running on Red Hat OpenShift. If neither this flag nor DASH0_OPENSHIFT is set, "+
			"OpenShift is detected via the openshift.io/scc annotation of the operator manager pod.",
	)
	fs.BoolVar(
		&cliArgs.disableOpenTelemetryCollectorHostPorts,
		"dash0-disable-otel-collector-host-ports",
		false,
		"Disable the host ports of the OpenTelemetry collector pods managed by the operator. Implies "+
			"--dash0-force-use-otel-collector-service-url.",
	)
	fs.IntVar(
		&cliArgs.otlpGrpcHostPort,
		"dash0-otel-collector-otlp-grpc-host-port",
		otelcolresources.DefaultOtlpGrpcHostPort,
		"The host port used by the gRPC OTLP receiver of the OpenTelemetry collector pods managed by the operator. "+
			"Only takes effect when host ports are not disabled.",
	)
	fs.IntVar(
		&cliArgs.otlpHttpHostPort,
		"dash0-otel-collector-otlp-http-host-port",
		otelcolresources.DefaultOtlpHttpHostPort,
		"The host port used by the HTTP OTLP receiver of the OpenTelemetry collector pods managed by the operator. "+
			"Only takes effect when host ports are not disabled.",
	)
	fs.StringVar(
		&cliArgs.otelCollectorDaemonSetServiceAccountName,
		"dash0-otel-collector-daemonset-service-account-name",
		"",
		"The name of an existing service account in the operator namespace for the OpenTelemetry collector DaemonSet. "+
			"The operator neither creates nor deletes it. When not set, the operator manages the service account itself.",
	)
	fs.StringVar(
		&cliArgs.ebpfProfilerServiceAccountName,
		"dash0-ebpf-profiler-service-account-name",
		"",
		"The name of an existing service account in the operator namespace for the eBPF profiler DaemonSet. The "+
			"operator neither creates nor deletes it. When not set, the operator manages the service account itself.",
	)
	cliArgs.instrumentationDelays = &util.DelayConfig{}
	fs.Uint64Var(
		&cliArgs.instrumentationDelays.AfterEachWorkloadMillis,
		"instrumentation-delay-after-each-workload-millis",
		0,
		"An optional delay to stagger access to the Kubernetes API server to instrument existing workloads at "+
			"operator startup or when enabling instrumentation for a new namespace via Dash0Monitoring resource. This "+
			"delay will be applied after each individual workload.",
	)
	fs.Uint64Var(
		&cliArgs.instrumentationDelays.AfterEachNamespaceMillis,
		"instrumentation-delay-after-each-namespace-millis",
		0,
		"An optional delay to stagger access to the Kubernetes API server to instrument (or update the "+
			"instrumentation of) existing workloads at operator startup. This delay will be applied each time all "+
			"workloads in a namespace have been processed, before starting with the next namespace.",
	)
	fs.StringVar(
		&cliArgs.metricsAddr,
		"metrics-bind-address",
		":8080",
		"The address the metric endpoint binds to.",
	)
	fs.StringVar(
		&cliArgs.probeAddr,
		"health-probe-bind-address",
		":8081",
		"The address the probe endpoint binds to.",
	)
	fs.BoolVar(
		&cliArgs.enableLeaderElection,
		"leader-elect",
		false,
		"Enable leader election for operator manager. "+
			"Enabling this will ensure there is only one active operator manager.",
	)
	fs.BoolVar(
		&cliArgs.secureMetrics,
		"metrics-secure",
		false,
		"If set, the metrics endpoint is served securely.",
	)
	fs.BoolVar(
		&cliArgs.enableHTTP2,
		"enable-http2",
		false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers.",
	)
	return cliArgs
}

func parseCommandLineOptions(cliArgs *commandLineArguments, developmentMode bool) (crzap.Options, []appliedEnvVar, error) {
	var opts crzap.Options
	if developmentMode {
		opts = crzap.Options{
			Development: true,
		}
	} else {
		opts = crzap.Options{
			Development: false,
		}
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	appliedEnvVars, err := applyEnvironmentVariableDefaults(flag.CommandLine)
	if err != nil {
		return opts, nil, err
	}

	if !developmentMode {
		var level zapcore.Level
		if err := level.UnmarshalText([]byte(strings.ToLower(cliArgs.logLevel))); err != nil {
			fmt.Fprintf(os.Stderr, "invalid --dash0-log-level value %q, defaulting to info: %v\n", cliArgs.logLevel, err)
			level = zapcore.InfoLevel
		}
		lvl := zap.NewAtomicLevelAt(level)
		opts.Level = &lvl
	}

	deriveImpliedCommandLineArguments(cliArgs)
	return opts, appliedEnvVars, nil
}

// deriveImpliedCommandLineArguments derives the values of command line arguments that are implied by other command line
// arguments.
func deriveImpliedCommandLineArguments(cliArgs *commandLineArguments) {
	if cliArgs.disableOpenTelemetryCollectorHostPorts {
		// disableOpenTelemetryCollectorHostPorts implies forceUseOpenTelemetryCollectorServiceUrl
		cliArgs.forceUseOpenTelemetryCollectorServiceUrl = true
	}

	// Workload instrumentation is implicitly disabled when telemetry collection is disabled via Helm.
	cliArgs.instrumentationEnabled = cliArgs.instrumentationEnabled && cliArgs.telemetryCollectionEnabled

	cliArgs.signalControlSceOnlyMode = cliArgs.featureSignalControlEnabled && !cliArgs.telemetryCollectionEnabled
}

func setUpLogging(crZapOpts crzap.Opts) *zaputil.DelegatingZapCoreWrapper {
	o := zaputil.ConvertOptions([]crzap.Opts{crZapOpts})

	// this basically mimics New<type>Config, but with a custom sink
	sink := zapcore.AddSync(o.DestWriter)

	o.ZapOpts = append(o.ZapOpts, zap.ErrorOutput(sink))
	defaultZapCore := zapcore.NewCore(&crzap.KubeAwareEncoder{Encoder: o.Encoder, Verbose: o.Development}, sink, o.Level)

	delegatingZapCoreWrapper := zaputil.NewDelegatingZapCoreWrapper()
	// Mirror the resolved stdout log level (o.Level) onto the OTel bridge so that Dash0 self-monitoring receives
	// exactly the same log records as stdout.
	if leveler, ok := o.Level.(interface{ Level() zapcore.Level }); ok {
		delegatingZapCoreWrapper.RootDelegatingZapCore.SetBufferingLevel(leveler.Level())
	}

	// Send log records to stdout (defaultZapCore) and also to the OTel log SDK (delegatingZapCore). Additional plot
	// twist: The OTel logger will only be initialized later, potentially after the operator configuration has been
	// reconciled. The delegatingZapCore will buffer all messages logged at startup up to the point when the OTel logger
	// is actually initialized, then re-spool them to the OTel SDK logger.
	teeCore := zapcore.NewTee(
		defaultZapCore,
		delegatingZapCoreWrapper.RootDelegatingZapCore,
	)
	crZapRawLogger := zaputil.NewRawFromCore(o, teeCore)
	zapLogger := zapr.NewLogger(crZapRawLogger)

	// Set the created tee logger as the logger for the controller-runtime package.
	ctrl.SetLogger(zapLogger)

	setupLog = logd.NewLogger(ctrl.Log.WithName("setup"))

	return delegatingZapCoreWrapper
}

// readBooleanEnvVar reports whether the environment variable with the given name is set to "true", ignoring case.
func readBooleanEnvVar(name string) bool {
	value, isSet := os.LookupEnv(name)
	return isSet && strings.ToLower(value) == envVarValueTrue
}

func readEnvironmentVariables(logger logd.Logger) error {
	operatorNamespace, isSet := os.LookupEnv(operatorNamespaceEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, operatorNamespaceEnvVarName)
	}

	deploymentName, isSet := os.LookupEnv(deploymentNameEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, deploymentNameEnvVarName)
	}

	webhookServiceName, isSet := os.LookupEnv(webhookServiceNameEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, webhookServiceNameEnvVarName)
	}

	webhookServicePort, err := readWebhookServicePortFromEnvironmentVariable()
	if err != nil {
		return err
	}

	// The Helm chart only sets the following variables if the operator manages the webhook certificates itself.
	webhookCertificatesSecretName, _ := os.LookupEnv(webhookCertificatesSecretNameEnvVarName)
	previousCertificatesSecretName, _ := os.LookupEnv(previousCertificatesSecretNameEnvVarName)
	caBundleTargets, err := webhookcerts.ParseTargets(os.Getenv(caBundleTargetsEnvVarName))
	if err != nil {
		return fmt.Errorf("cannot parse %s: %w", caBundleTargetsEnvVarName, err)
	}

	autoPatchPersesDashboardConversionWebhook :=
		readOptionalBoolFromEnvironmentVariable(persesDashboardAutoPatchConversionWebhookEnvVarName, true)

	iacPeriodicRetryEnabled := readOptionalBoolFromEnvironmentVariable(periodicRetryEnabledEnvVarName, true)
	iacPeriodicRetryInterval :=
		readOptionalDurationFromEnvironmentVariable(periodicRetryIntervalEnvVarName, defaultPeriodicRetryInterval)

	managedResourceNamePrefix, isSet := os.LookupEnv(managedResourceNamePrefixEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, managedResourceNamePrefixEnvVarName)
	}

	operatorImage, isSet := os.LookupEnv(operatorImageEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, operatorImageEnvVarName)
	}

	instrumentationImage, isSet := os.LookupEnv(instrumentationImageEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, instrumentationImageEnvVarName)
	}
	instrumentationImagePullPolicy :=
		readOptionalPullPolicyFromEnvironmentVariable(instrumentationImagePullPolicyEnvVarName)

	collectorImage, isSet := os.LookupEnv(collectorImageEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, collectorImageEnvVarName)
	}
	collectorImagePullPolicy := readOptionalPullPolicyFromEnvironmentVariable(collectorImageImagePullPolicyEnvVarName)

	// The SignalControl collector image is only passed by the Helm chart when the SignalControl feature is
	// enabled, hence it is optional here. The operator picks it over the regular collector image at reconcile time, but
	// only when SignalControl is also enabled via the Dash0SignalControl resource.
	signalControlCollectorImage, _ := os.LookupEnv(signalControlCollectorImageEnvVarName)
	signalControlCollectorImagePullPolicy :=
		readOptionalPullPolicyFromEnvironmentVariable(signalControlCollectorImagePullPolicyEnvVarName)

	targetAllocatorImage, isSet := os.LookupEnv(targetAllocatorImageEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, targetAllocatorImageEnvVarName)
	}
	targetAllocatorImagePullPolicy := readOptionalPullPolicyFromEnvironmentVariable(targetAllocatorImageImagePullPolicyEnvVarName)

	configurationReloaderImage, isSet := os.LookupEnv(configurationReloaderImageEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, configurationReloaderImageEnvVarName)
	}
	configurationReloaderImagePullPolicy :=
		readOptionalPullPolicyFromEnvironmentVariable(configurationReloaderImagePullPolicyEnvVarName)

	filelogOffsetSyncImage, isSet := os.LookupEnv(filelogOffsetSyncImageEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, filelogOffsetSyncImageEnvVarName)
	}
	filelogOffsetSyncImagePullPolicy :=
		readOptionalPullPolicyFromEnvironmentVariable(filelogOffsetSyncImagePullPolicyEnvVarName)

	filelogOffsetVolumeOwnershipImage, isSet := os.LookupEnv(filelogOffsetVolumeOwnershipImageEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, filelogOffsetVolumeOwnershipImageEnvVarName)
	}
	filelogOffsetVolumeOwnershipImagePullPolicy :=
		readOptionalPullPolicyFromEnvironmentVariable(filelogOffsetVolumeOwnershipImagePullPolicyEnvVarName)

	edgeProxyImage, _ := os.LookupEnv(edgeProxyImageEnvVarName)
	edgeProxyImagePullPolicy := readOptionalPullPolicyFromEnvironmentVariable(edgeProxyImagePullPolicyEnvVarName)

	kcEnv := newKubectlConnectorEnvVarNames()
	agent0ConnectorImage, _ := os.LookupEnv(kcEnv.name(kubectlConnectorImageEnvVarName))
	agent0ConnectorImagePullPolicy :=
		readOptionalPullPolicyFromEnvironmentVariable(kcEnv.name(kubectlConnectorImagePullPolicyEnvVarName))
	agent0ConnectorEnabled := readOptionalBoolFromEnvironmentVariable(kcEnv.name(kubectlConnectorEnabledEnvVarName), false)
	agent0ConnectorServerAddress, _ := os.LookupEnv(kcEnv.name(kubectlConnectorServerAddressEnvVarName))
	agent0ConnectorInsecure := readBooleanEnvVar(kcEnv.name(kubectlConnectorInsecureEnvVarName))
	agent0ConnectorToken, _ := os.LookupEnv(kcEnv.name(kubectlConnectorTokenEnvVarName))
	agent0ConnectorSecretRefName, _ := os.LookupEnv(kcEnv.name(kubectlConnectorSecretRefNameEnvVarName))
	agent0ConnectorSecretRefKey, _ := os.LookupEnv(kcEnv.name(kubectlConnectorSecretRefKeyEnvVarName))
	kubectlConnectorOwnerClusterRole, _ := os.LookupEnv(kubectlConnectorOwnerClusterRoleEnvVarName)
	if len(kcEnv.legacyNamesInUse) > 0 {
		logger.Warn(fmt.Sprintf(
			"The environment variables %s are deprecated, they have been renamed from %s* to %s*. The old names "+
				"still work for now, and when a setting is provided under both names, the value from the old name takes "+
				"precedence. Please move your settings to the new names (for an installation via OLM: in the env "+
				"settings of the Subscription) and remove the old names.",
			strings.Join(kcEnv.legacyNamesInUse, ", "),
			legacyKubectlConnectorEnvVarNamePrefix,
			kubectlConnectorEnvVarNamePrefix,
		))
	}

	syntheticsWorkerImage, _ := os.LookupEnv(syntheticsWorkerImageEnvVarName)
	syntheticsWorkerImagePullPolicy := readOptionalPullPolicyFromEnvironmentVariable(syntheticsWorkerImagePullPolicyEnvVarName)
	syntheticsWorkerEnabled := readOptionalBoolFromEnvironmentVariable(syntheticsWorkerEnabledEnvVarName, false)
	syntheticsWorkerServerAddress, _ := os.LookupEnv(syntheticsWorkerServerAddressEnvVarName)
	syntheticsWorkerInsecure := readBooleanEnvVar(syntheticsWorkerInsecureEnvVarName)
	syntheticsWorkerPriorityClassName, _ := os.LookupEnv(syntheticsWorkerPriorityClassNameEnvVarName)
	syntheticsWorkerBrowserChecksEnabled := readOptionalBoolFromEnvironmentVariable(
		syntheticsWorkerBrowserChecksEnabledEnvVarName, false)

	ebpfProfilerEnabled := readOptionalBoolFromEnvironmentVariable(ebpfProfilerEnabledEnvVarName, false)
	ebpfProfilerImage, _ := os.LookupEnv(ebpfProfilerImageEnvVarName)
	ebpfProfilerImagePullPolicy := readOptionalPullPolicyFromEnvironmentVariable(ebpfProfilerImagePullPolicyEnvVarName)
	debuginfoProxyImage, _ := os.LookupEnv(debuginfoProxyImageEnvVarName)
	debuginfoProxyImagePullPolicy := readOptionalPullPolicyFromEnvironmentVariable(debuginfoProxyImagePullPolicyEnvVarName)

	nodeIp, isSet := os.LookupEnv(k8sNodeIpEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, k8sNodeIpEnvVarName)
	}
	nodeName, isSet := os.LookupEnv(k8sNodeNameEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, k8sNodeNameEnvVarName)
	}
	podIp, isSet := os.LookupEnv(k8sPodIpEnvVarName)
	if !isSet {
		return fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, k8sPodIpEnvVarName)
	}

	instrumentationDebug := readBooleanEnvVar(instrumentationDebugEnvVarName)
	disabledAutoInstrumentationRuntimes := readDisabledAutoInstrumentationRuntimes()

	debugVerbosityDetailed := readBooleanEnvVar(debugVerbosityDetailedEnvVarName)

	disableCollectorResourceWatches := readBooleanEnvVar(disableCollectorResourceWatchesEnvVarName)

	var sendBatchSize *uint32
	sendBatchSizeRaw, isSet := os.LookupEnv(sendBatchSizeEnvVarName)
	if isSet {
		converted, err := strconv.Atoi(sendBatchSizeRaw)
		if err != nil {
			logger.ErrorAsWarn(err, fmt.Sprintf("Ignoring invalid value for %s: %s", sendBatchSizeEnvVarName, sendBatchSizeRaw))
		} else {
			sendBatchSize = ptr.To(uint32(converted))
		}
	}

	var sendBatchMaxSize *uint32
	sendBatchMaxSizeRaw, isSet := os.LookupEnv(sendBatchMaxSizeEnvVarName)
	if isSet {
		converted, err := strconv.Atoi(sendBatchMaxSizeRaw)
		if err != nil {
			logger.ErrorAsWarn(err, fmt.Sprintf("Ignoring invalid value for %s: %s", sendBatchMaxSizeEnvVarName, sendBatchMaxSizeRaw))
		} else {
			sendBatchMaxSize = ptr.To(uint32(converted))
		}
	}

	var sendingQueueSizeMiB *uint32
	sendingQueueSizeMiBRaw, isSet := os.LookupEnv(sendingQueueSizeMiBEnvVarName)
	if isSet {
		converted, err := strconv.ParseUint(sendingQueueSizeMiBRaw, 10, 32)
		if err != nil {
			logger.ErrorAsWarn(
				err,
				fmt.Sprintf("Ignoring invalid value for %s: %s", sendingQueueSizeMiBEnvVarName, sendingQueueSizeMiBRaw),
			)
		} else {
			sendingQueueSizeMiB = ptr.To(uint32(converted))
		}
	}

	var fileLogMaxLogSizeBytes *uint64
	fileLogMaxLogSizeRaw, isSet := os.LookupEnv(fileLogMaxLogSizeEnvVarName)
	if isSet {
		converted, err := parseByteSize(fileLogMaxLogSizeRaw)
		if err != nil {
			logger.ErrorAsWarn(
				err,
				fmt.Sprintf("Ignoring invalid value for %s: %s", fileLogMaxLogSizeEnvVarName, fileLogMaxLogSizeRaw),
			)
		} else {
			fileLogMaxLogSizeBytes = ptr.To(converted)
		}
	}

	k8sAttributesDisableReplicasetInformer := readBooleanEnvVar(k8sAttributesDisableReplicasetInformerEnvVarName)
	k8sAttributesDisableJobInformer := readBooleanEnvVar(k8sAttributesDisableJobInformerEnvVarName)

	k8sAttributesWaitForMetadata := readBooleanEnvVar(k8sAttributesWaitForMetadataEnvVarName)
	k8sAttributesWaitForMetadataTimeout, _ := os.LookupEnv(k8sAttributesWaitForMetadataTimeoutEnvVarName)

	k8sAttributesShareProcessor := readBooleanEnvVar(k8sAttributesShareProcessorEnvVarName)

	kubeletStatsAutoDetectEndpoint, kubeletStatsReceiverConfig := readKubeletStatsReceiverConfigFromEnv()

	enablePprofExtension := readBooleanEnvVar(enablePprofExtensionEnvVarName)

	compressConfigMaps := readBooleanEnvVar(compressConfigMapsEnvVarName)

	envVars = environmentVariables{
		operatorNamespace:                           operatorNamespace,
		deploymentName:                              deploymentName,
		webhookServiceName:                          webhookServiceName,
		webhookServicePort:                          webhookServicePort,
		webhookCertificatesSecretName:               webhookCertificatesSecretName,
		previousCertificatesSecretName:              previousCertificatesSecretName,
		caBundleTargets:                             caBundleTargets,
		iacPeriodicRetryEnabled:                     iacPeriodicRetryEnabled,
		iacPeriodicRetryInterval:                    iacPeriodicRetryInterval,
		autoPatchPersesDashboardConversionWebhook:   autoPatchPersesDashboardConversionWebhook,
		managedResourceNamePrefix:                   managedResourceNamePrefix,
		operatorImage:                               operatorImage,
		instrumentationImage:                        instrumentationImage,
		instrumentationImagePullPolicy:              instrumentationImagePullPolicy,
		collectorImage:                              collectorImage,
		collectorImagePullPolicy:                    collectorImagePullPolicy,
		signalControlCollectorImage:                 signalControlCollectorImage,
		signalControlCollectorImagePullPolicy:       signalControlCollectorImagePullPolicy,
		targetAllocatorImage:                        targetAllocatorImage,
		targetAllocatorImagePullPolicy:              targetAllocatorImagePullPolicy,
		configurationReloaderImage:                  configurationReloaderImage,
		configurationReloaderImagePullPolicy:        configurationReloaderImagePullPolicy,
		filelogOffsetSyncImage:                      filelogOffsetSyncImage,
		filelogOffsetSyncImagePullPolicy:            filelogOffsetSyncImagePullPolicy,
		filelogOffsetVolumeOwnershipImage:           filelogOffsetVolumeOwnershipImage,
		filelogOffsetVolumeOwnershipImagePullPolicy: filelogOffsetVolumeOwnershipImagePullPolicy,
		edgeProxyImage:                              edgeProxyImage,
		edgeProxyImagePullPolicy:                    edgeProxyImagePullPolicy,
		agent0ConnectorImage:                        agent0ConnectorImage,
		agent0ConnectorImagePullPolicy:              agent0ConnectorImagePullPolicy,
		agent0ConnectorEnabled:                      agent0ConnectorEnabled,
		agent0ConnectorServerAddress:                agent0ConnectorServerAddress,
		agent0ConnectorInsecure:                     agent0ConnectorInsecure,
		agent0ConnectorToken:                        agent0ConnectorToken,
		agent0ConnectorSecretRefName:                agent0ConnectorSecretRefName,
		agent0ConnectorSecretRefKey:                 agent0ConnectorSecretRefKey,
		kubectlConnectorOwnerClusterRole:            kubectlConnectorOwnerClusterRole,
		syntheticsWorkerImage:                       syntheticsWorkerImage,
		syntheticsWorkerImagePullPolicy:             syntheticsWorkerImagePullPolicy,
		syntheticsWorkerEnabled:                     syntheticsWorkerEnabled,
		syntheticsWorkerServerAddress:               syntheticsWorkerServerAddress,
		syntheticsWorkerInsecure:                    syntheticsWorkerInsecure,
		syntheticsWorkerPriorityClassName:           syntheticsWorkerPriorityClassName,
		syntheticsWorkerBrowserChecksEnabled:        syntheticsWorkerBrowserChecksEnabled,
		ebpfProfilerEnabled:                         ebpfProfilerEnabled,
		ebpfProfilerImage:                           ebpfProfilerImage,
		ebpfProfilerImagePullPolicy:                 ebpfProfilerImagePullPolicy,
		debuginfoProxyImage:                         debuginfoProxyImage,
		debuginfoProxyImagePullPolicy:               debuginfoProxyImagePullPolicy,
		nodeIp:                                      nodeIp,
		nodeName:                                    nodeName,
		podIp:                                       podIp,
		sendBatchSize:                               sendBatchSize,
		sendBatchMaxSize:                            sendBatchMaxSize,
		sendingQueueSizeMiB:                         sendingQueueSizeMiB,
		fileLogMaxLogSizeBytes:                      fileLogMaxLogSizeBytes,
		k8sAttributesDisableReplicasetInformer:      k8sAttributesDisableReplicasetInformer,
		k8sAttributesDisableJobInformer:             k8sAttributesDisableJobInformer,
		k8sAttributesWaitForMetadata:                k8sAttributesWaitForMetadata,
		k8sAttributesWaitForMetadataTimeout:         k8sAttributesWaitForMetadataTimeout,
		k8sAttributesShareProcessor:                 k8sAttributesShareProcessor,
		kubeletStatsAutoDetectEndpoint:              kubeletStatsAutoDetectEndpoint,
		kubeletStatsReceiverConfig:                  kubeletStatsReceiverConfig,
		instrumentationDebug:                        instrumentationDebug,
		disabledAutoInstrumentationRuntimes:         disabledAutoInstrumentationRuntimes,
		debugVerbosityDetailed:                      debugVerbosityDetailed,
		disableCollectorResourceWatches:             disableCollectorResourceWatches,
		enablePprofExtension:                        enablePprofExtension,
		compressConfigMaps:                          compressConfigMaps,
	}

	return nil
}

// readKubeletStatsReceiverConfigFromEnv reads the kubeletstats receiver settings from the environment. Endpoint
// auto-detection is enabled by default; only an explicit "false" for OTEL_COLLECTOR_KUBELETSTATS_AUTO_DETECT_ENDPOINT
// disables it. When it is disabled, the Helm chart provides the fixed configuration via the
// OTEL_COLLECTOR_KUBELETSTATS_* env vars (and guarantees that at least an endpoint is set), and the returned config
// is non-nil.
func readKubeletStatsReceiverConfigFromEnv() (bool, *util.KubeletStatsReceiverConfig) {
	autoDetectEndpointRaw, isSet := os.LookupEnv(kubeletStatsAutoDetectEndpointEnvVarName)
	autoDetectEndpoint := !isSet || strings.ToLower(autoDetectEndpointRaw) != "false"
	if autoDetectEndpoint {
		return true, nil
	}
	endpoint, _ := os.LookupEnv(kubeletStatsEndpointEnvVarName)
	authType, _ := os.LookupEnv(kubeletStatsAuthTypeEnvVarName)
	insecureSkipVerify := readBooleanEnvVar(kubeletStatsInsecureSkipVerifyEnvVarName)
	return false, &util.KubeletStatsReceiverConfig{
		Enabled:            true,
		Endpoint:           endpoint,
		AuthType:           authType,
		InsecureSkipVerify: insecureSkipVerify,
	}
}

// resolveOperatorConfigurationProfilingEnabled returns the value of --operator-configuration-profiling-enabled if the
// flag has been set explicitly, either as a command-line argument or via its environment variable. Otherwise, profiling
// is enabled together with the eBPF profiler (--operator-configuration-ebpf-profiler-enabled).
func resolveOperatorConfigurationProfilingEnabled(fs *flag.FlagSet, flagValue bool, ebpfProfilerEnabled bool) bool {
	explicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == operatorConfigurationProfilingEnabledFlagName {
			explicit = true
		}
	})
	if explicit {
		return flagValue
	}
	return ebpfProfilerEnabled
}

// readExtraConfigMap reads the config map content, which is basically a container for structured configuration data
// that would be cumbersome to pass in as a command line argument.
func readExtraConfigMap(defaults util.ExtraConfig) error {
	var err error
	extraConfig, err = util.ReadExtraConfigMap(defaults, setupLog)
	if err != nil {
		return err
	}
	return nil
}

// validateOtlpHostPorts checks that the configured OTLP collector host ports are valid port numbers and distinct
// from each other. It does not (and cannot) detect whether a port is already in use on a given node -- that surfaces
// as a normal Kubernetes pod scheduling failure once the collector DaemonSet is applied.
func validateOtlpHostPorts(grpcHostPort int, httpHostPort int) error {
	ports := []struct {
		helmValue string
		value     int
	}{
		{helmValue: otlpGrpcHostPortHelmValue, value: grpcHostPort},
		{helmValue: otlpHttpHostPortHelmValue, value: httpHostPort},
	}
	for _, port := range ports {
		if port.value < 1 || port.value > 65535 {
			return fmt.Errorf(
				"%s must be in the range 1-65535, but was %d",
				port.helmValue,
				port.value,
			)
		}
	}
	if grpcHostPort == httpHostPort {
		return fmt.Errorf(
			"%s and %s must be different, both are set to %d",
			otlpGrpcHostPortHelmValue,
			otlpHttpHostPortHelmValue,
			grpcHostPort,
		)
	}
	return nil
}

func readWebhookServicePortFromEnvironmentVariable() (int32, error) {
	raw, isSet := os.LookupEnv(webhookServicePortEnvVarName)
	if !isSet {
		return 0, fmt.Errorf(mandatoryEnvVarMissingMessageTemplate, webhookServicePortEnvVarName)
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("cannot parse %s=%q as integer: %w", webhookServicePortEnvVarName, raw, err)
	}
	return int32(parsed), nil
}

// kubectlConnectorEnvVarNames resolves the name under which a kubectl connector setting is read from the environment.
type kubectlConnectorEnvVarNames struct {
	legacyNamesInUse []string
}

func newKubectlConnectorEnvVarNames() *kubectlConnectorEnvVarNames {
	return &kubectlConnectorEnvVarNames{}
}

// name returns the environment variable to read the given kubectl connector setting (DASH0_KUBECTL_CONNECTOR_*) from:
// the former name DASH0_AGENT0_CONNECTOR_* if that is set, and the given name otherwise. The former name takes
// precedence, like the deprecated Helm value operator.agent0Connector: OLM users set these variables on the
// Subscription, while the cluster service version sets some of the new names itself (for example
// DASH0_KUBECTL_CONNECTOR_ENABLED=false), which would otherwise override a setting on the Subscription that still uses
// the former name.
func (n *kubectlConnectorEnvVarNames) name(envVarName string) string {
	legacyName := legacyKubectlConnectorEnvVarNamePrefix + strings.TrimPrefix(envVarName, kubectlConnectorEnvVarNamePrefix)
	if _, isSet := os.LookupEnv(legacyName); isSet {
		n.legacyNamesInUse = append(n.legacyNamesInUse, legacyName)
		return legacyName
	}
	return envVarName
}

func readOptionalBoolFromEnvironmentVariable(envVarName string, defaultValue bool) bool {
	raw, isSet := os.LookupEnv(envVarName)
	if !isSet {
		return defaultValue
	}
	return strings.ToLower(raw) == envVarValueTrue
}

// readDisabledAutoInstrumentationRuntimes returns the runtimes for which auto-instrumentation has been disabled via the
// environment variables DASH0_ENABLE_<RUNTIME>_AUTO_INSTRUMENTATION. Auto-instrumentation is enabled for a runtime if
// its environment variable is unset.
func readDisabledAutoInstrumentationRuntimes() []util.AutoInstrumentationRuntime {
	var disabledRuntimes []util.AutoInstrumentationRuntime
	for _, runtimeEnvVar := range []struct {
		runtime    util.AutoInstrumentationRuntime
		envVarName string
	}{
		{util.AutoInstrumentationRuntimeDotnet, enableDotnetAutoInstrumentationEnvVarName},
		{util.AutoInstrumentationRuntimeJvm, enableJvmAutoInstrumentationEnvVarName},
		{util.AutoInstrumentationRuntimeNodeJs, enableNodeJsAutoInstrumentationEnvVarName},
		{util.AutoInstrumentationRuntimePython, enablePythonAutoInstrumentationEnvVarName},
		{util.AutoInstrumentationRuntimeRuby, enableRubyAutoInstrumentationEnvVarName},
	} {
		if !readOptionalBoolFromEnvironmentVariable(runtimeEnvVar.envVarName, true) {
			disabledRuntimes = append(disabledRuntimes, runtimeEnvVar.runtime)
		}
	}
	return disabledRuntimes
}

// readOptionalDurationFromEnvironmentVariable reads a Go duration string (as understood by time.ParseDuration, e.g.
// "30s", "10m", "2h") from the given environment variable. If the variable is unset, cannot be parsed, or is not a
// positive duration, the provided default value is used (and a warning is logged for unparseable/non-positive values).
func readOptionalDurationFromEnvironmentVariable(envVarName string, defaultValue time.Duration) time.Duration {
	raw, isSet := os.LookupEnv(envVarName)
	if !isSet || raw == "" {
		return defaultValue
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		setupLog.Warn(
			fmt.Sprintf(
				"Ignoring invalid value for %s (%q): %v. Using the default of %s instead.",
				envVarName, raw, err, defaultValue,
			),
		)
		return defaultValue
	}
	if parsed <= 0 {
		setupLog.Warn(
			fmt.Sprintf(
				"Ignoring non-positive value for %s (%q). Using the default of %s instead.",
				envVarName, raw, defaultValue,
			),
		)
		return defaultValue
	}
	return parsed
}

// setupSpamFilterReconciler constructs and wires the spam-filter reconciler with the manager and the
// leader-election-aware runnable. Extracting this into its own helper (matched by setupTeamReconciler) keeps
// startDash0Controllers under the golangci-lint cyclomatic-complexity threshold without conflating unrelated
// reconcilers under one grouping helper.
func setupSpamFilterReconciler(
	mgr manager.Manager,
	k8sClient client.Client,
	clusterUid types.UID,
	leaderElectionAwareRunnable *util.LeaderElectionAwareRunnable,
	apiClientPool *controller.ApiClientPool,
) (*controller.SpamFilterReconciler, error) {
	spamFilterReconciler := controller.NewSpamFilterReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err := spamFilterReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to set up the spam filter reconciler: %w", err)
	}
	leaderElectionAwareRunnable.AddLeaderElectionClient(spamFilterReconciler)
	return spamFilterReconciler, nil
}

// setupTeamReconciler constructs and wires the team reconciler with the manager and the leader-election-aware
// runnable. Companion to setupSpamFilterReconciler; see its godoc for the rationale.
func setupTeamReconciler(
	mgr manager.Manager,
	k8sClient client.Client,
	clusterUid types.UID,
	leaderElectionAwareRunnable *util.LeaderElectionAwareRunnable,
	apiClientPool *controller.ApiClientPool,
) (*controller.TeamReconciler, error) {
	teamReconciler := controller.NewTeamReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err := teamReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to set up the team reconciler: %w", err)
	}
	leaderElectionAwareRunnable.AddLeaderElectionClient(teamReconciler)
	return teamReconciler, nil
}

// setupDatasetReconciler constructs and wires the dataset reconciler with the manager and the leader-election-aware
// runnable. Companion to setupSpamFilterReconciler; see its godoc for the rationale.
func setupDatasetReconciler(
	mgr manager.Manager,
	k8sClient client.Client,
	clusterUid types.UID,
	leaderElectionAwareRunnable *util.LeaderElectionAwareRunnable,
	apiClientPool *controller.ApiClientPool,
) (*controller.DatasetReconciler, error) {
	datasetReconciler := controller.NewDatasetReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err := datasetReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to set up the dataset reconciler: %w", err)
	}
	leaderElectionAwareRunnable.AddLeaderElectionClient(datasetReconciler)
	return datasetReconciler, nil
}

// setupGenerativeAiEvaluationReconciler constructs and wires the generative AI evaluation reconciler with the manager
// and the leader-election-aware runnable. Companion to setupSpamFilterReconciler; see its godoc for the rationale.
func setupGenerativeAiEvaluationReconciler(
	mgr manager.Manager,
	k8sClient client.Client,
	clusterUid types.UID,
	leaderElectionAwareRunnable *util.LeaderElectionAwareRunnable,
	apiClientPool *controller.ApiClientPool,
) (*controller.GenerativeAiEvaluationReconciler, error) {
	generativeAiEvaluationReconciler := controller.NewGenerativeAiEvaluationReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err := generativeAiEvaluationReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to set up the generative AI evaluation reconciler: %w", err)
	}
	leaderElectionAwareRunnable.AddLeaderElectionClient(generativeAiEvaluationReconciler)
	return generativeAiEvaluationReconciler, nil
}

// setupTimeSeriesAggregationReconciler constructs and wires the time-series-aggregation reconciler with the manager and
// the leader-election-aware runnable. Companion to setupSpamFilterReconciler; see its godoc for the rationale.
func setupTimeSeriesAggregationReconciler(
	mgr manager.Manager,
	k8sClient client.Client,
	clusterUid types.UID,
	leaderElectionAwareRunnable *util.LeaderElectionAwareRunnable,
	apiClientPool *controller.ApiClientPool,
) (*controller.TimeSeriesAggregationReconciler, error) {
	timeSeriesAggregationReconciler := controller.NewTimeSeriesAggregationReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err := timeSeriesAggregationReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to set up the time series aggregation reconciler: %w", err)
	}
	leaderElectionAwareRunnable.AddLeaderElectionClient(timeSeriesAggregationReconciler)
	return timeSeriesAggregationReconciler, nil
}

// allOwnedIacResourceSynchronizationControllers gathers the reconcilers of the operator-owned resource types into a
// slice of OwnedIacResourceSynchronizationController for the periodic synchronization retry runnable. The sampling rule
// reconciler is optional (it is only created when the corresponding feature is enabled), so it is only included when
// non-nil.
func allOwnedIacResourceSynchronizationControllers(
	notificationChannelReconciler *controller.NotificationChannelReconciler,
	signalToMetricsReconciler *controller.SignalToMetricsReconciler,
	sloReconciler *controller.SLOReconciler,
	spamFilterReconciler *controller.SpamFilterReconciler,
	syntheticCheckReconciler *controller.SyntheticCheckReconciler,
	teamReconciler *controller.TeamReconciler,
	datasetReconciler *controller.DatasetReconciler,
	timeSeriesAggregationReconciler *controller.TimeSeriesAggregationReconciler,
	generativeAiEvaluationReconciler *controller.GenerativeAiEvaluationReconciler,
	viewReconciler *controller.ViewReconciler,
	telemetryTransformationRuleReconciler *controller.TelemetryTransformationRuleReconciler,
	samplingRuleReconciler *controller.SamplingRuleReconciler,
) []controller.OwnedIacResourceSynchronizationController {
	controllers := []controller.OwnedIacResourceSynchronizationController{
		generativeAiEvaluationReconciler,
		notificationChannelReconciler,
		signalToMetricsReconciler,
		sloReconciler,
		spamFilterReconciler,
		syntheticCheckReconciler,
		teamReconciler,
		datasetReconciler,
		timeSeriesAggregationReconciler,
		viewReconciler,
		telemetryTransformationRuleReconciler,
	}
	if samplingRuleReconciler != nil {
		controllers = append(controllers, samplingRuleReconciler)
	}
	return controllers
}

// setupSyntheticCheckReconciler constructs and wires the synthetic check reconciler with the manager and the
// leader-election-aware runnable. Companion to setupSpamFilterReconciler; see its godoc for the rationale.
func setupSyntheticCheckReconciler(
	mgr manager.Manager,
	k8sClient client.Client,
	clusterUid types.UID,
	leaderElectionAwareRunnable *util.LeaderElectionAwareRunnable,
	apiClientPool *controller.ApiClientPool,
) (*controller.SyntheticCheckReconciler, error) {
	syntheticCheckReconciler := controller.NewSyntheticCheckReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err := syntheticCheckReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to set up the synthetic check reconciler: %w", err)
	}
	leaderElectionAwareRunnable.AddLeaderElectionClient(syntheticCheckReconciler)
	return syntheticCheckReconciler, nil
}

// setupSLOReconciler constructs and wires the SLO reconciler with the manager and the leader-election-aware runnable.
// Companion to setupSpamFilterReconciler; see its godoc for the rationale. It also takes the uncached startup client,
// see SLOReconciler.SetupWithManager.
func setupSLOReconciler(
	ctx context.Context,
	mgr manager.Manager,
	k8sClient client.Client,
	startupK8sClient client.Client,
	clusterUid types.UID,
	leaderElectionAwareRunnable *util.LeaderElectionAwareRunnable,
	apiClientPool *controller.ApiClientPool,
	logger logd.Logger,
) (*controller.SLOReconciler, error) {
	sloReconciler := controller.NewSLOReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err := sloReconciler.SetupWithManager(ctx, mgr, startupK8sClient, logger); err != nil {
		return nil, fmt.Errorf("unable to set up the SLO reconciler: %w", err)
	}
	leaderElectionAwareRunnable.AddLeaderElectionClient(sloReconciler)
	return sloReconciler, nil
}

// setupSynchronizationRetryRunnable adds the periodic synchronization retry runnable to the manager, unless it has been
// disabled via operator.iac.periodicRetry.enabled=false in the Helm values.
func setupSynchronizationRetryRunnable(
	mgr ctrl.Manager,
	k8sClient client.Client,
	persesDashboardCrdReconciler *controller.PersesDashboardCrdReconciler,
	prometheusRuleCrdReconciler *controller.PrometheusRuleCrdReconciler,
	ownedIacResourceSynchronizationControllers []controller.OwnedIacResourceSynchronizationController,
) error {
	if !envVars.iacPeriodicRetryEnabled {
		setupLog.Info("The periodic synchronization retry job is disabled (operator.iac.periodicRetry.enabled=false).")
		return nil
	}
	setupLog.Info(
		fmt.Sprintf(
			"The periodic synchronization retry job is enabled and will run every %s.",
			envVars.iacPeriodicRetryInterval,
		),
	)
	if err := mgr.Add(controller.NewSynchronizationRetryRunnable(
		k8sClient,
		persesDashboardCrdReconciler,
		prometheusRuleCrdReconciler,
		ownedIacResourceSynchronizationControllers,
		envVars.iacPeriodicRetryInterval,
		setupLog,
	)); err != nil {
		return fmt.Errorf("unable to add the synchronization retry runnable to the manager: %w", err)
	}
	return nil
}

func readOptionalPullPolicyFromEnvironmentVariable(envVarName string) corev1.PullPolicy {
	pullPolicyRaw := os.Getenv(envVarName)
	if pullPolicyRaw != "" {
		if pullPolicyRaw == string(corev1.PullAlways) ||
			pullPolicyRaw == string(corev1.PullIfNotPresent) ||
			pullPolicyRaw == string(corev1.PullNever) {
			return corev1.PullPolicy(pullPolicyRaw)
		} else {
			setupLog.Warn(
				fmt.Sprintf(
					"Ignoring unknown pull policy setting (%s): %s.", envVarName, pullPolicyRaw,
				),
			)
		}
	}
	return ""
}

func initStartupTasksK8sClient(logger logd.Logger) error {
	cfg := ctrl.GetConfigOrDie()
	var err error
	if startupTasksK8sClient, err = client.New(
		cfg, client.Options{
			Scheme: runtimeScheme,
		},
	); err != nil {
		logger.Error(err, "failed to create Kubernetes API client for startup tasks")
		return err
	}
	return nil
}

// startWebhookCertificatesManagement loads (or creates) the webhook certificates and injects the CA bundle before the
// manager starts, then starts the controller that keeps them up to date. Both run on every replica, independent of
// leader election: a new pod needs its certificate before it can become ready, while the old pod still holds the lease.
func startWebhookCertificatesManagement(
	ctx context.Context,
	signalHandlerCtx context.Context,
	store *webhookcerts.Store,
) {
	persesCrdName := ""
	if envVars.autoPatchPersesDashboardConversionWebhook {
		persesCrdName = controller.PersesDashboardCrdName
	}
	logger := setupLog.WithName("webhook-certificates")
	webhookCertificates = webhookcerts.NewManager(
		webhookcerts.Config{
			OperatorNamespace:  envVars.operatorNamespace,
			SecretName:         envVars.webhookCertificatesSecretName,
			PreviousSecretName: envVars.previousCertificatesSecretName,
			DeploymentName:     envVars.deploymentName,
			WebhookServiceName: envVars.webhookServiceName,
			Targets:            envVars.caBundleTargets,
			PersesCrdName:      persesCrdName,
		},
		startupTasksK8sClient,
		store,
	)
	if err := webhookCertificates.Bootstrap(ctx, logger); err != nil {
		msg := "Could not load and inject the webhook certificates at startup, the webhook certificates controller will " +
			"retry."
		if !store.IsReady() {
			msg += " The pod will not become ready until this has succeeded."
		}
		logger.Error(err, msg)
	}
	webhookCertificates.StartController(signalHandlerCtx, ctrl.GetConfigOrDie(), runtimeScheme, logger)
}

func detectDocker(
	ctx context.Context,
	k8sClient client.Client,
	logger logd.Logger,
) {
	nodeList := &corev1.NodeList{}
	err := k8sClient.List(ctx, nodeList, &client.ListOptions{Limit: 1})
	if err != nil {
		logger.Error(err, "cannot list nodes for container runtime detection")
		// assume it's not Docker
		return
	}
	for _, node := range nodeList.Items {
		if strings.Contains(node.Status.NodeInfo.ContainerRuntimeVersion, "docker://") {
			isDocker = true
		}
	}
}

/*
newManagerCacheOptions returns the cache options of the operator manager.

The operator manager only reads and watches secrets and config maps in the operator namespace and does not always hold
cluster-wide permissions for them (for config maps, e.g. with telemetry collection disabled). Without restricting their
cache to the operator namespace, the first Get or watch for a secret or config map would make controller-runtime
list/watch them in the entire cluster to build its cache, which fails without cluster-wide permissions.

The managed fields of all cached objects are stripped, since the operator never reads them from the cache, and they make
up a large part of the memory of objects like config maps or the replica sets watched for pod-level instrumentation.
*/
func newManagerCacheOptions(operatorNamespace string) cache.Options {
	return cache.Options{
		ByObject: map[client.Object]cache.ByObject{
			&corev1.Secret{}: {
				Namespaces: map[string]cache.Config{
					operatorNamespace: {},
				},
			},
			&corev1.ConfigMap{}: {
				Namespaces: map[string]cache.Config{
					operatorNamespace: {},
				},
			},
		},
		DefaultTransform: cache.TransformStripManagedFields(),
	}
}

func startOperatorManager(
	ctx context.Context,
	signalHandlerCtx context.Context,
	cliArgs *commandLineArguments,
	tlsOpts []func(*tls.Config),
	webhookServer k8swebhook.Server,
	operatorConfigurationValues *OperatorConfigurationValues,
	delegatingZapCoreWrapper *zaputil.DelegatingZapCoreWrapper,
	developmentMode bool,
) error {
	// Start resolving the node UID for the self-monitoring telemetry in the background as early as possible, so it is
	// available by the time the OTel SDK is started.
	common.PrefetchNodeUid(ctx)

	options := ctrl.Options{
		Scheme: runtimeScheme,
		Metrics: metricsserver.Options{
			BindAddress:   cliArgs.metricsAddr,
			SecureServing: cliArgs.secureMetrics,
			TLSOpts:       tlsOpts,
		},
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: cliArgs.probeAddr,
		LeaderElection:         cliArgs.enableLeaderElection,
		LeaderElectionID:       "5ae7ac41.dash0.com",

		// We are deliberately not setting LeaderElectionReleaseOnCancel to true, since we cannot guarantee that the
		// operator manager will terminate immediately, we need to shut down a couple of internal components before
		// terminating (self monitoring OTel SDK shutdown etc.).
		LeaderElectionReleaseOnCancel: false,

		Cache: newManagerCacheOptions(envVars.operatorNamespace),
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), options)
	if err != nil {
		return fmt.Errorf("unable to create the manager: %w", err)
	}
	if webhookCertificates != nil {
		webhookCertificates.SetEventRecorder(
			mgr.GetEventRecorder("dash0-webhook-certificates"),
			operatorDeploymentSelfReference,
		)
	}

	clientset, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		return fmt.Errorf("unable to create the clientset client")
	}

	// Used for reads that only need object metadata, see CollectorManager.warnAboutInsufficientZoneCoverage.
	nodeMetadataClient, err := metadata.NewForConfig(mgr.GetConfig())
	if err != nil {
		return fmt.Errorf("unable to create the metadata client")
	}

	kubernetesApiServerVersionInfo := cluster.DetectKubernetesApiServerVersion(clientset, setupLog)

	operatorConfigurationTokenRedacted := ""
	if cliArgs.operatorConfigurationToken != "" {
		operatorConfigurationTokenRedacted = "<redacted>"
	}
	setupLog.Info(
		"operator manager configuration:",

		"operator image",
		envVars.operatorImage,

		"init container image",
		envVars.instrumentationImage,
		"init container image pull policy override",
		envVars.instrumentationImagePullPolicy,

		"collector image",
		envVars.collectorImage,
		"collector image pull policy override",
		envVars.collectorImagePullPolicy,

		"SignalControl collector image",
		envVars.signalControlCollectorImage,
		"SignalControl collector image pull policy override",
		envVars.signalControlCollectorImagePullPolicy,

		"target-allocator image",
		envVars.targetAllocatorImage,
		"target-allocator image pull policy override",
		envVars.targetAllocatorImagePullPolicy,

		"configuration reloader image",
		envVars.configurationReloaderImage,
		"configuration reloader image pull policy override",
		envVars.configurationReloaderImagePullPolicy,

		"edge proxy image",
		envVars.edgeProxyImage,
		"edge proxy image pull policy override",
		envVars.edgeProxyImagePullPolicy,

		"operator namespace",
		envVars.operatorNamespace,
		"operator manager deployment name",
		envVars.deploymentName,
		"managed resource name prefix",
		envVars.managedResourceNamePrefix,

		"operator configuration endpoint",
		cliArgs.operatorConfigurationEndpoint,
		"operator configuration api endpoint",
		cliArgs.operatorConfigurationApiEndpoint,
		"operator configuration dataset",
		cliArgs.operatorConfigurationDataset,
		"operator configuration token",
		operatorConfigurationTokenRedacted,
		"operator configuration secret ref name",
		cliArgs.operatorConfigurationSecretRefName,
		"operator configuration secret ref key",
		cliArgs.operatorConfigurationSecretRefKey,
		"operator configuration self-monitoring enabled",
		cliArgs.operatorConfigurationSelfMonitoringEnabled,
		"operator configuration kubernetes infrastructure metrics collection enabled",
		cliArgs.operatorConfigurationKubernetesInfrastructureMetricsCollectionEnabled,
		"operator configuration kubernetes object collection enabled",
		cliArgs.operatorConfigurationKubernetesObjectCollectionEnabled,
		"operator configuration kubernetes object collection collect cluster-scoped objects",
		cliArgs.operatorConfigurationCollectClusterScopedObjects,
		"operator configuration kubernetes object collection collect config map data",
		cliArgs.operatorConfigurationCollectConfigMapData,
		"operator configuration collect pod labels and annotations enabled",
		cliArgs.operatorConfigurationCollectPodLabelsAndAnnotationsEnabled,
		"operator configuration collect namespace labels and annotations enabled",
		cliArgs.operatorConfigurationCollectNamespaceLabelsAndAnnotationsEnabled,
		"operator configuration collect node labels and annotations enabled",
		cliArgs.operatorConfigurationCollectNodeLabelsAndAnnotationsEnabled,
		"operator configuration prometheus crd support enabled",
		cliArgs.operatorConfigurationPrometheusCrdSupportEnabled,
		"operator configuration profiling enabled",
		cliArgs.operatorConfigurationProfilingEnabled,
		"operator configuration cluster name",
		cliArgs.operatorConfigurationClusterName,
		"auto-monitor namespaces enabled",
		cliArgs.operatorConfigurationAutoMonitorNamespacesEnabled,
		"auto-monitor namespaces label selector",
		cliArgs.operatorConfigurationAutoMonitorNamespacesLabelSelector,

		"telemetry collection enabled",
		cliArgs.telemetryCollectionEnabled,
		"instrumentation enabled",
		cliArgs.instrumentationEnabled,
		"feature SignalControl enabled",
		cliArgs.featureSignalControlEnabled,
		"SignalControl SCE-only mode",
		cliArgs.signalControlSceOnlyMode,
		"force-use OpenTelemetry collector service URL",
		cliArgs.forceUseOpenTelemetryCollectorServiceUrl,
		"disable OpenTelemetry collector host ports",
		cliArgs.disableOpenTelemetryCollectorHostPorts,
		"OpenTelemetry collector DaemonSet service account name",
		cliArgs.otelCollectorDaemonSetServiceAccountName,
		"eBPF profiler service account name",
		cliArgs.ebpfProfilerServiceAccountName,
		"is GKE Autopilot",
		cliArgs.isGkeAutopilot,
		"AWS account ID",
		cliArgs.awsAccountId,
		"is OpenShift",
		cliArgs.isOpenShift,

		"metrics bind address",
		cliArgs.metricsAddr,
		"health probe bind address",
		cliArgs.probeAddr,
		"leader election enabled",
		cliArgs.enableLeaderElection,
		"metrics secure",
		cliArgs.secureMetrics,
		"http2 enabled",
		cliArgs.enableHTTP2,

		"extra config",
		extraConfig,

		"requested instrumentation delivery",
		cliArgs.operatorConfigurationInstrumentationDelivery,
		"instrumentation delays",
		cliArgs.instrumentationDelays,
		"development mode",
		developmentMode,
		"verbosity detailed",
		envVars.debugVerbosityDetailed,
		"enable pprof extension",
		envVars.enablePprofExtension,
		"compress config maps",
		envVars.compressConfigMaps,
		"instrumentation debug",
		envVars.instrumentationDebug,
		"runtimes with auto-instrumentation disabled",
		envVars.disabledAutoInstrumentationRuntimes,
		"watch collector resources",
		!envVars.disableCollectorResourceWatches,
		"Kubernetes API server version",
		kubernetesApiServerVersionInfo,
	)

	err = startDash0Controllers(
		ctx,
		mgr,
		clientset,
		nodeMetadataClient,
		cliArgs,
		operatorConfigurationValues,
		kubernetesApiServerVersionInfo,
		delegatingZapCoreWrapper,
		developmentMode,
	)
	if err != nil {
		return err
	}

	defer func() {
		if persesDashboardSynchronizationQueue != nil {
			controller.StopProcessingThirdPartySynchronizationQueue(persesDashboardSynchronizationQueue, setupLog)
		}
		if prometheusRuleSynchronizationQueue != nil {
			controller.StopProcessingThirdPartySynchronizationQueue(prometheusRuleSynchronizationQueue, setupLog)
		}
	}()

	if err = mgr.Add(leaderElectionAwareRunnable); err != nil {
		return fmt.Errorf("unable to add the leader election aware runnable: %w", err)
	}

	setupLog.Info("starting manager (waiting for leader election)")
	if err = mgr.Start(signalHandlerCtx); err != nil {
		return fmt.Errorf("unable to set up the signal handler: %w", err)
	}
	// ^mgr.Start(...) blocks. It only returns when the manager is terminating.

	extraConfigMapWatcher.CloseWatch()

	if oTelSdkStarter != nil {
		oTelSdkStarter.ShutDown(ctx, setupLog)
	}

	return nil
}

// appendSamplingRuleNamespacedApiClient appends the sampling rule reconciler to the given list of namespaced API
// clients if it is present (it is only instantiated when the SignalControl feature is enabled).
func appendSamplingRuleNamespacedApiClient(
	clients []controller.NamespacedApiClient,
	samplingRuleReconciler *controller.SamplingRuleReconciler,
) []controller.NamespacedApiClient {
	if samplingRuleReconciler != nil {
		return append(clients, samplingRuleReconciler)
	}
	return clients
}

// startDash0Controllers wires every reconciler the operator manager owns. It has grown one branch beyond the
// gocyclo threshold because each additional reconciler adds an `if err != nil { return … }` path; the extra
// paths are structurally identical and splitting into a wrapper would only obscure the setup ordering.
//
//nolint:gocyclo
func startDash0Controllers(
	ctx context.Context,
	mgr manager.Manager,
	clientset *kubernetes.Clientset,
	nodeMetadataClient metadata.Interface,
	cliArgs *commandLineArguments,
	operatorConfigurationValues *OperatorConfigurationValues,
	kubernetesApiServerVersionInfo cluster.KubernetesVersionInfo,
	delegatingZapCoreWrapper *zaputil.DelegatingZapCoreWrapper,
	developmentMode bool,
) error {
	images := util.Images{
		OperatorImage:                               envVars.operatorImage,
		InitContainerImage:                          envVars.instrumentationImage,
		InitContainerImagePullPolicy:                envVars.instrumentationImagePullPolicy,
		CollectorImage:                              envVars.collectorImage,
		CollectorImagePullPolicy:                    envVars.collectorImagePullPolicy,
		SignalControlCollectorImage:                 envVars.signalControlCollectorImage,
		SignalControlCollectorImagePullPolicy:       envVars.signalControlCollectorImagePullPolicy,
		TargetAllocatorImage:                        envVars.targetAllocatorImage,
		TargetAllocatorPullPolicy:                   envVars.targetAllocatorImagePullPolicy,
		ConfigurationReloaderImage:                  envVars.configurationReloaderImage,
		ConfigurationReloaderImagePullPolicy:        envVars.configurationReloaderImagePullPolicy,
		FilelogOffsetSyncImage:                      envVars.filelogOffsetSyncImage,
		FilelogOffsetSyncImagePullPolicy:            envVars.filelogOffsetSyncImagePullPolicy,
		FilelogOffsetVolumeOwnershipImage:           envVars.filelogOffsetVolumeOwnershipImage,
		FilelogOffsetVolumeOwnershipImagePullPolicy: envVars.filelogOffsetVolumeOwnershipImagePullPolicy,
		EdgeProxyImage:                              envVars.edgeProxyImage,
		EdgeProxyImagePullPolicy:                    envVars.edgeProxyImagePullPolicy,
		Agent0ConnectorImage:                        envVars.agent0ConnectorImage,
		Agent0ConnectorImagePullPolicy:              envVars.agent0ConnectorImagePullPolicy,
		SyntheticsWorkerImage:                       envVars.syntheticsWorkerImage,
		SyntheticsWorkerImagePullPolicy:             envVars.syntheticsWorkerImagePullPolicy,
	}

	dash0ApiTransport := dash0apiclient.NewTransport(
		dash0apiclient.WithTransportMaxRetries(2),
		dash0apiclient.WithTransportRetryWaitMin(1*time.Second),
		dash0apiclient.WithTransportRetryWaitMax(3*time.Second),
	)
	apiClientPool := controller.NewApiClientPool(
		dash0ApiTransport,
		util.RenderUserAgent(images.GetOperatorVersion()),
	)
	// Concurrent writes to one dataset fail with 409 until the dataset version settles. Other resource types do not
	// have that guarantee for a 409, so only dataset requests retry it.
	datasetApiClientPool := controller.NewApiClientPool(
		dash0apiclient.NewTransport(
			dash0apiclient.WithTransportMaxRetries(2),
			dash0apiclient.WithTransportRetryWaitMin(1*time.Second),
			dash0apiclient.WithTransportRetryWaitMax(3*time.Second),
			dash0apiclient.WithTransportRetryOnConflict(),
		),
		util.RenderUserAgent(images.GetOperatorVersion()),
	)

	isIPv6Cluster := util.IsIPv6Address(envVars.podIp)
	possibleCollectorUrls := collectors.RenderCollectorBaseUrls(
		envVars.managedResourceNamePrefix,
		envVars.operatorNamespace,
		int32(cliArgs.otlpHttpHostPort),
	)
	oTelCollectorBaseUrl := collectors.SelectCollectorBaseUrl(
		possibleCollectorUrls,
		cliArgs.forceUseOpenTelemetryCollectorServiceUrl,
		isIPv6Cluster,
	)

	readyCheckExecuter, err := registerHealthAndReadyChecks(ctx, mgr)
	if err != nil {
		return err
	}

	operatorConfigurationResource, autoOperatorConfigurationResourceHandler :=
		createOrUpdateAutoOperatorConfigurationResource(
			ctx,
			readyCheckExecuter,
			operatorConfigurationValues,
			setupLog,
		)

	k8sClient := mgr.GetClient()

	if err = mgr.Add(NewLogConfigurationResourcesRunnable(k8sClient)); err != nil {
		return fmt.Errorf("unable to add log-operator-configuration task: %w", err)
	}

	clusterInstrumentationConfig := util.NewClusterInstrumentationConfig(
		images,
		possibleCollectorUrls,
		oTelCollectorBaseUrl,
		extraConfig,
		cliArgs.operatorConfigurationInstrumentationDelivery,
		cliArgs.instrumentationDelays,
		envVars.instrumentationDebug,
		envVars.disabledAutoInstrumentationRuntimes,
		cliArgs.telemetryCollectionEnabled,
		cliArgs.instrumentationEnabled,
	)
	clusterInstrumentationConfig.IsOpenShift = cliArgs.isOpenShift
	clusterInstrumentationConfig.IsGkeAutopilot = cliArgs.isGkeAutopilot
	if err = watchOperatorConfigurationInstrumentationSettings(
		ctx, mgr, clusterInstrumentationConfig, extraConfigDefaults,
	); err != nil {
		return err
	}

	startMinimumKubeletVersionDetection(
		ctx,
		clientset,
		clusterInstrumentationConfig,
		kubernetesApiServerVersionInfo,
		cliArgs.operatorConfigurationInstrumentationDelivery,
	)

	clusterUid, err := cluster.ReadPseudoClusterUidOrFail(ctx, startupTasksK8sClient, setupLog)
	if err != nil {
		return err
	}

	var instrumenter *instrumentation.Instrumenter
	var collectorManager *collectors.CollectorManager
	var targetallocatorManager *targetallocator.TargetAllocatorManager

	if cliArgs.telemetryCollectionEnabled || cliArgs.signalControlSceOnlyMode {
		if cliArgs.signalControlSceOnlyMode {
			if err = mgr.Add(NewWarnAboutInstrumentedPodsRunnable(clientset)); err != nil {
				return fmt.Errorf("unable to add the task for checking for instrumented pods: %w", err)
			}
		} else {
			if instrumenter, err = setupInstrumenters(
				mgr,
				k8sClient,
				clientset,
				clusterInstrumentationConfig,
				newWaitForHelmManagedInstrumentationSettings(
					autoOperatorConfigurationResourceHandler,
					startupTasksK8sClient,
					clusterInstrumentationConfig,
					extraConfigDefaults,
				),
			); err != nil {
				return err
			}
		}

		var nodeSELinuxIndication cluster.NodeSELinuxIndication
		var eksCluster *cluster.EksCluster
		var gkeCluster *cluster.GkeCluster
		if !cliArgs.signalControlSceOnlyMode {
			nodeSELinuxIndication = cluster.DetectNodeSELinuxIndication(ctx, clientset, setupLog)
			eksCluster = cluster.DetectEksCluster(
				cluster.ServiceAccountTokenPath,
				cliArgs.awsAccountId,
				os.Getenv("AWS_ROLE_ARN"),
				setupLog,
			)
			gkeCluster = cluster.DetectGkeCluster(cluster.ServiceAccountTokenPath, setupLog)
		}
		collectorConfig := util.CollectorConfig{
			Images:                                 images,
			OperatorNamespace:                      envVars.operatorNamespace,
			NamePrefix:                             envVars.managedResourceNamePrefix,
			Agent0ConnectorEnabledViaHelm:          envVars.agent0ConnectorEnabled,
			SyntheticsWorkerEnabledViaHelm:         envVars.syntheticsWorkerEnabled,
			EbpfProfilerEnabledViaHelm:             envVars.ebpfProfilerEnabled,
			SendBatchSize:                          envVars.sendBatchSize,
			SendBatchMaxSize:                       envVars.sendBatchMaxSize,
			SendingQueueSizeMiB:                    envVars.sendingQueueSizeMiB,
			FileLogMaxLogSizeBytes:                 envVars.fileLogMaxLogSizeBytes,
			K8sAttributesDisableReplicasetInformer: envVars.k8sAttributesDisableReplicasetInformer,
			K8sAttributesDisableJobInformer:        envVars.k8sAttributesDisableJobInformer,
			K8sAttributesWaitForMetadata:           envVars.k8sAttributesWaitForMetadata,
			K8sAttributesWaitForMetadataTimeout:    envVars.k8sAttributesWaitForMetadataTimeout,
			K8sAttributesShareProcessor:            envVars.k8sAttributesShareProcessor,
			NodeIp:                                 envVars.nodeIp,
			NodeName:                               envVars.nodeName,
			KubeletStatsAutoDetectEndpoint:         envVars.kubeletStatsAutoDetectEndpoint,
			KubeletStatsReceiverConfig:             envVars.kubeletStatsReceiverConfig,
			PseudoClusterUid:                       clusterUid,
			Eks:                                    eksCluster,
			Gke:                                    gkeCluster,
			KubernetesApiServerVersion:             kubernetesApiServerVersionInfo,
			IsIPv6Cluster:                          isIPv6Cluster,
			IsDocker:                               isDocker,
			DisableHostPorts:                       cliArgs.disableOpenTelemetryCollectorHostPorts,
			OtlpGrpcHostPort:                       int32(cliArgs.otlpGrpcHostPort),
			OtlpHttpHostPort:                       int32(cliArgs.otlpHttpHostPort),
			DaemonSetServiceAccountName:            cliArgs.otelCollectorDaemonSetServiceAccountName,
			IsGkeAutopilot:                         cliArgs.isGkeAutopilot,
			IsOpenShift:                            cliArgs.isOpenShift,
			NodeSELinuxIndication:                  nodeSELinuxIndication,
			DevelopmentMode:                        developmentMode,
			DebugVerbosityDetailed:                 envVars.debugVerbosityDetailed,
			EnableProfExtension:                    envVars.enablePprofExtension,
			CompressConfigMap:                      envVars.compressConfigMaps,
			SignalControlSceOnlyMode:               cliArgs.signalControlSceOnlyMode,
		}
		oTelColResourceManager := otelcolresources.NewOTelColResourceManager(
			k8sClient,
			clientset.Discovery(),
			mgr.GetScheme(),
			operatorDeploymentSelfReference,
			collectorConfig,
			leaderElectionAwareRunnable,
		)
		collectorManager = collectors.NewCollectorManager(
			k8sClient,
			nodeMetadataClient,
			extraConfig,
			extraConfigDefaults,
			developmentMode,
			cliArgs.featureSignalControlEnabled,
			oTelColResourceManager,
		)
		// We update the extra config map in the collectorManager when the extra config map changes, and also trigger a
		// reconciliation of the collectors. This makes sure changed resource settings, filelog offset volumes or toleration
		// taints are applied more or less immediately. (Noticing the changed config map can take a minute or a bit more.)
		extraConfigMapWatcher.AddClient(collectorManager)
		leaderElectionAwareRunnable.AddLeaderElectionClient(collectorManager)

		if err := setupCollectorReconciler(mgr, k8sClient, collectorManager, envVars); err != nil {
			return err
		}

		if !cliArgs.signalControlSceOnlyMode {
			if targetallocatorManager, err = setupTargetAllocatorManager(
				mgr, k8sClient, clientset, images, cliArgs, developmentMode,
			); err != nil {
				return err
			}
		}
	}

	agent0ConnectorManager, err := setupAgent0ConnectorManager(
		mgr,
		k8sClient,
		envVars,
		images,
		operatorDeploymentSelfReference,
		clusterUid,
		developmentMode,
		cliArgs.isGkeAutopilot,
		cliArgs.isOpenShift,
	)
	if err != nil {
		return err
	}

	componentSettingsConflictReporter := componentsettings.NewConflictReporter(
		k8sClient,
		extraConfig,
		extraConfigDefaults,
		cliArgs.featureSignalControlEnabled,
		leaderElectionAwareRunnable,
	)
	extraConfigMapWatcher.AddClient(componentSettingsConflictReporter)
	leaderElectionAwareRunnable.AddLeaderElectionClient(componentSettingsConflictReporter)

	syntheticsWorkerManager, err := setupSyntheticsWorkerManager(
		mgr,
		k8sClient,
		envVars,
		images,
		operatorDeploymentSelfReference,
		developmentMode,
		cliArgs.isGkeAutopilot,
		cliArgs.isOpenShift,
	)
	if err != nil {
		return err
	}

	profilerResourceManager := prresources.NewResourceManager(
		k8sClient, mgr.GetScheme(), operatorDeploymentSelfReference,
		prresources.Config{
			Namespace: envVars.operatorNamespace, NamePrefix: envVars.managedResourceNamePrefix,
			Enabled: envVars.ebpfProfilerEnabled, TelemetryCollectionEnabled: cliArgs.telemetryCollectionEnabled,
			ProfilerImage: envVars.ebpfProfilerImage, ProfilerImagePullPolicy: envVars.ebpfProfilerImagePullPolicy,
			ProxyImage: envVars.debuginfoProxyImage, ProxyImagePullPolicy: envVars.debuginfoProxyImagePullPolicy,
			ServiceAccountName: cliArgs.ebpfProfilerServiceAccountName, IsGkeAutopilot: cliArgs.isGkeAutopilot,
			IsOpenShift: cliArgs.isOpenShift,
		},
	)
	profilerManager := profiling.NewManager(profilerResourceManager, extraConfig, extraConfigDefaults)
	// Update the extra config in the profiling manager when the extra config map changes, and also trigger a
	// reconciliation of the profiler and debuginfo proxy resources.
	extraConfigMapWatcher.AddClient(profilerManager)
	profilerReconciler := profiling.NewReconciler(k8sClient, profilerManager)
	if err := profilerReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to set up the eBPF profiler reconciler: %w", err)
	}

	var scManager *signalcontrol.SignalControlManager
	if !cliArgs.featureSignalControlEnabled {
		setupLog.Info("SignalControl features are disabled.")
	} else {
		setupLog.Info("SignalControl features are enabled.")
		scResourceManager := scresources.NewSignalControlResourceManager(
			k8sClient,
			mgr.GetScheme(),
			operatorDeploymentSelfReference,
			envVars.operatorNamespace,
			envVars.managedResourceNamePrefix,
			envVars.edgeProxyImage,
			envVars.edgeProxyImagePullPolicy,
			images.GetOperatorVersion(),
			int32(cliArgs.otlpGrpcHostPort),
			kubernetesApiServerVersionInfo,
			cliArgs.isGkeAutopilot,
			cliArgs.isOpenShift,
			cliArgs.signalControlSceOnlyMode,
			developmentMode,
		)
		scManager = signalcontrol.NewSignalControlManager(
			k8sClient,
			scResourceManager,
			nodeMetadataClient,
			extraConfig,
			extraConfigDefaults,
		)
		// Update the extra config in the SignalControl manager when the extra config map changes, and also trigger a
		// reconciliation of the SignalControl resources.
		extraConfigMapWatcher.AddClient(scManager)
		scReconciler := signalcontrol.NewSignalControlReconciler(
			k8sClient,
			scManager,
			collectorManager,
		)
		scReconciler.ComponentSettingsConflictReporter = componentSettingsConflictReporter
		if err := scReconciler.SetupWithManager(mgr); err != nil {
			return fmt.Errorf("unable to set up the SignalControl reconciler: %w", err)
		}
		setupLog.Info("The SignalControl reconciler has been started.")
	} // closes else (SignalControl enabled)

	syntheticCheckReconciler, err := setupSyntheticCheckReconciler(
		mgr,
		k8sClient,
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err != nil {
		return err
	}

	sloReconciler, err := setupSLOReconciler(
		ctx,
		mgr,
		k8sClient,
		startupTasksK8sClient,
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
		setupLog,
	)
	if err != nil {
		return err
	}

	viewReconciler := controller.NewViewReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		clusterUid,
		leaderElectionAwareRunnable,
		mgr.GetEventRecorder("dash0-view-controller"),
		apiClientPool,
	)
	if err := viewReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to set up the view reconciler: %w", err)
	}
	leaderElectionAwareRunnable.AddLeaderElectionClient(viewReconciler)

	notificationChannelReconciler := controller.NewNotificationChannelReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err := notificationChannelReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to set up the notification channel reconciler: %w", err)
	}
	leaderElectionAwareRunnable.AddLeaderElectionClient(notificationChannelReconciler)

	spamFilterReconciler, err := setupSpamFilterReconciler(
		mgr,
		k8sClient,
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err != nil {
		return err
	}

	teamReconciler, err := setupTeamReconciler(
		mgr,
		k8sClient,
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err != nil {
		return err
	}

	datasetReconciler, err := setupDatasetReconciler(
		mgr,
		k8sClient,
		clusterUid,
		leaderElectionAwareRunnable,
		datasetApiClientPool,
	)
	if err != nil {
		return err
	}

	timeSeriesAggregationReconciler, err := setupTimeSeriesAggregationReconciler(
		mgr,
		k8sClient,
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err != nil {
		return err
	}

	generativeAiEvaluationReconciler, err := setupGenerativeAiEvaluationReconciler(
		mgr,
		k8sClient,
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err != nil {
		return err
	}

	var samplingRuleReconciler *controller.SamplingRuleReconciler
	if cliArgs.featureSignalControlEnabled {
		samplingRuleReconciler = controller.NewSamplingRuleReconciler(
			k8sClient,
			mgr.GetAPIReader(),
			clusterUid,
			leaderElectionAwareRunnable,
			apiClientPool,
		)
		if err := samplingRuleReconciler.SetupWithManager(mgr); err != nil {
			return fmt.Errorf("unable to set up the sampling rule reconciler: %w", err)
		}
		leaderElectionAwareRunnable.AddLeaderElectionClient(samplingRuleReconciler)
	}

	signalToMetricsReconciler := controller.NewSignalToMetricsReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err := signalToMetricsReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to set up the signal-to-metrics reconciler: %w", err)
	}
	leaderElectionAwareRunnable.AddLeaderElectionClient(signalToMetricsReconciler)

	telemetryTransformationRuleReconciler := controller.NewTelemetryTransformationRuleReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		clusterUid,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err := telemetryTransformationRuleReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to set up the telemetry transformation rule reconciler: %w", err)
	}
	leaderElectionAwareRunnable.AddLeaderElectionClient(telemetryTransformationRuleReconciler)

	persesDashboardSynchronizationQueue =
		controller.NewThirdPartyResourceSyncQueue("dash0-perses-dashboard-synchronization-queue")
	prometheusRuleSynchronizationQueue =
		controller.NewThirdPartyResourceSyncQueue("dash0-prometheus-rule-synchronization-queue")

	persesConversionWebhookSettings := controller.PersesDashboardConversionWebhookSettings{
		AutoPatchConversionWebhook: envVars.autoPatchPersesDashboardConversionWebhook,
		OperatorNamespace:          envVars.operatorNamespace,
		WebhookServiceName:         envVars.webhookServiceName,
		WebhookServicePort:         envVars.webhookServicePort,
	}
	if webhookCertificates != nil {
		persesConversionWebhookSettings.CaBundleSource = webhookCertificates.Store().CaBundle
	}
	persesDashboardCrdReconciler := controller.NewPersesDashboardCrdReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		persesDashboardSynchronizationQueue,
		leaderElectionAwareRunnable,
		apiClientPool,
		persesConversionWebhookSettings,
	)
	if err := persesDashboardCrdReconciler.SetupWithManager(ctx, mgr, startupTasksK8sClient, setupLog); err != nil {
		return fmt.Errorf("unable to set up the Perses dashboard reconciler: %w", err)
	}
	if webhookCertificates != nil {
		webhookCertificates.Store().OnCaBundleChange(func([]byte) {
			persesDashboardCrdReconciler.OnCaBundleChange(ctx, setupLog)
		})
	}

	prometheusRuleCrdReconciler := controller.NewPrometheusRuleCrdReconciler(
		k8sClient,
		mgr.GetAPIReader(),
		prometheusRuleSynchronizationQueue,
		leaderElectionAwareRunnable,
		apiClientPool,
	)
	if err := prometheusRuleCrdReconciler.SetupWithManager(ctx, mgr, startupTasksK8sClient, setupLog); err != nil {
		return fmt.Errorf("unable to set up the Prometheus rule reconciler: %w", err)
	}

	controller.StartProcessingThirdPartySynchronizationQueue(persesDashboardSynchronizationQueue, setupLog)
	controller.StartProcessingThirdPartySynchronizationQueue(prometheusRuleSynchronizationQueue, setupLog)

	// Periodically retry synchronizing iac resources (Prometheus rules, Perses dashboards, notification channels,
	// sampling rules, etc.) for which the previous synchronization attempt failed due to a transient error (server error
	// or rate limiting). This can be disabled or have its interval adjusted via operator.iac.periodicRetry in the Helm
	// values.
	if err = setupSynchronizationRetryRunnable(
		mgr,
		k8sClient,
		persesDashboardCrdReconciler,
		prometheusRuleCrdReconciler,
		allOwnedIacResourceSynchronizationControllers(
			notificationChannelReconciler,
			signalToMetricsReconciler,
			sloReconciler,
			spamFilterReconciler,
			syntheticCheckReconciler,
			teamReconciler,
			datasetReconciler,
			timeSeriesAggregationReconciler,
			generativeAiEvaluationReconciler,
			viewReconciler,
			telemetryTransformationRuleReconciler,
			samplingRuleReconciler,
		),
	); err != nil {
		return err
	}

	setupLog.Info("Creating the self-monitoring OTel SDK starter.")
	oTelSdkStarter = selfmonitoringapiaccess.NewOTelSdkStarter(delegatingZapCoreWrapper, common.NewDefaultExporterFactory())

	setupLog.Info("Creating the operator configuration resource reconciler.")
	apiClients := []controller.ApiClient{
		syntheticCheckReconciler,
		sloReconciler,
		viewReconciler,
		notificationChannelReconciler,
		spamFilterReconciler,
		teamReconciler,
		datasetReconciler,
		timeSeriesAggregationReconciler,
		generativeAiEvaluationReconciler,
		signalToMetricsReconciler,
		telemetryTransformationRuleReconciler,
		persesDashboardCrdReconciler,
		prometheusRuleCrdReconciler,
	}
	if samplingRuleReconciler != nil {
		apiClients = append(apiClients, samplingRuleReconciler)
	}
	operatorConfigurationReconciler := controller.NewOperatorConfigurationReconciler(
		k8sClient,
		clientset,
		apiClients,
		collectorManager,
		targetallocatorManager,
		agent0ConnectorManager,
		syntheticsWorkerManager,
		scManager,
		clusterUid,
		operatorDeploymentSelfReference.Namespace,
		operatorDeploymentSelfReference.UID,
		operatorDeploymentSelfReference.Name,
		oTelSdkStarter,
		images,
		envVars.operatorNamespace,
		developmentMode,
	)
	operatorConfigurationReconciler.ComponentSettingsConflictReporter = componentSettingsConflictReporter
	setupLog.Info("Starting the operator configuration resource reconciler.")
	if err := operatorConfigurationReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to set up the operator configuration resource reconciler: %w", err)
	}
	setupLog.Info("The operator configuration resource reconciler has been started.")

	setupLog.Info("Creating the monitoring resource reconciler.")
	namespacedApiClients := appendSamplingRuleNamespacedApiClient(
		[]controller.NamespacedApiClient{
			syntheticCheckReconciler,
			sloReconciler,
			viewReconciler,
			notificationChannelReconciler,
			spamFilterReconciler,
			teamReconciler,
			datasetReconciler,
			timeSeriesAggregationReconciler,
			generativeAiEvaluationReconciler,
			signalToMetricsReconciler,
			telemetryTransformationRuleReconciler,
			persesDashboardCrdReconciler,
			prometheusRuleCrdReconciler,
		},
		samplingRuleReconciler,
	)
	monitoringReconciler := controller.NewMonitoringReconciler(
		k8sClient,
		clientset,
		namespacedApiClients,
		instrumenter,
		collectorManager,
		targetallocatorManager,
		nil,
		envVars.operatorNamespace,
	)
	setupLog.Info("Starting the monitoring resource reconciler.")
	if err := monitoringReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to set up the monitoring reconciler: %w", err)
	}
	setupLog.Info("The monitoring resource reconciler has been started.")

	setupLog.Info("Creating the auto-namespace-monitoring reconciler.")
	autoNamespaceMonitoringReconciler := controller.NewAutoNamespaceMonitoringReconciler(
		k8sClient,
		envVars.operatorNamespace,
		operatorDeploymentSelfReference.CreationTimestamp.Time,
		cliArgs.telemetryCollectionEnabled,
		cliArgs.instrumentationEnabled,
	)
	setupLog.Info("Starting the auto-namespace-monitoring reconciler.")
	if err := autoNamespaceMonitoringReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to set up the auto-namespace-monitoring reconciler: %w", err)
	}
	setupLog.Info("The auto-namespace-monitoring reconciler has been started.")

	if cliArgs.telemetryCollectionEnabled {
		if err := setupInstrumentationWebhook(
			mgr,
			k8sClient,
			clusterInstrumentationConfig,
		); err != nil {
			return err
		}
	}

	if err := setupResourceWebhooks(
		mgr,
		k8sClient,
		envVars.operatorNamespace,
		cliArgs.telemetryCollectionEnabled,
		cliArgs.instrumentationEnabled,
		cliArgs.featureSignalControlEnabled,
		cliArgs.signalControlSceOnlyMode,
		envVars.agent0ConnectorEnabled,
		envVars.syntheticsWorkerEnabled,
		envVars.syntheticsWorkerBrowserChecksEnabled,
		envVars.ebpfProfilerEnabled,
	); err != nil {
		return err
	}

	// Every reconciler that implements SelfMonitoringMetricsClient (i.e. exposes
	// InitializeSelfMonitoringMetrics) must be listed here. Missing entries silently drop the
	// reconciler's counters — the metric handle stays nil and no values are ever emitted.
	selfMonitoringClients := []selfmonitoringapiaccess.SelfMonitoringMetricsClient{
		operatorConfigurationReconciler,
		monitoringReconciler,
		notificationChannelReconciler,
		syntheticCheckReconciler,
		teamReconciler,
		datasetReconciler,
		sloReconciler,
		viewReconciler,
		spamFilterReconciler,
		timeSeriesAggregationReconciler,
		generativeAiEvaluationReconciler,
		signalToMetricsReconciler,
		telemetryTransformationRuleReconciler,
		persesDashboardCrdReconciler,
		prometheusRuleCrdReconciler,
		&controller.ApiSyncMetrics{},
		autoNamespaceMonitoringReconciler,
	}
	if samplingRuleReconciler != nil {
		selfMonitoringClients = append(selfMonitoringClients, samplingRuleReconciler)
	}
	oTelSdkStarter.WaitForOTelConfig(selfMonitoringClients)

	triggerSecretRefExchangeAndStartSelfMonitoringIfPossible(
		ctx,
		startupTasksK8sClient,
		envVars.operatorNamespace,
		oTelSdkStarter,
		operatorConfigurationResource,
		clusterUid,
		images.GetOperatorVersion(),
		developmentMode,
	)

	return nil
}

func registerHealthAndReadyChecks(ctx context.Context, mgr manager.Manager) (*ReadyCheckExecuter, error) {
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return nil, fmt.Errorf("unable to set up the operator manager health check: %w", err)
	}
	readyCheckExecuter := NewReadyCheckExecuter(
		startupTasksK8sClient,
		envVars.operatorNamespace,
		envVars.webhookServiceName,
	)
	readyCheckExecuter.start(ctx, setupLog)
	if err := mgr.AddReadyzCheck("readyz", readyCheckExecuter.isReady); err != nil {
		return readyCheckExecuter, fmt.Errorf("unable to set up the operator manager ready check: %w", err)
	}
	// The webhook service endpoint check above is also satisfied by the endpoint of another replica.
	if err := mgr.AddReadyzCheck("webhook-server", mgr.GetWebhookServer().StartedChecker()); err != nil {
		return readyCheckExecuter, fmt.Errorf("unable to set up the webhook server ready check: %w", err)
	}
	if webhookCertificates != nil {
		if err := mgr.AddReadyzCheck("webhook-certificates", webhookCertificates.Store().ReadyCheck); err != nil {
			return readyCheckExecuter, fmt.Errorf("unable to set up the webhook certificates ready check: %w", err)
		}
	}
	return readyCheckExecuter, nil
}

func findDeploymentReference(
	ctx context.Context,
	k8sClient client.Client,
	operatorNamespace string,
	deploymentName string,
	logger logd.Logger,
) (*appsv1.Deployment, error) {
	deploymentReference := &appsv1.Deployment{}
	fullyQualifiedName := fmt.Sprintf("%s/%s", operatorNamespace, deploymentName)
	if err := k8sClient.Get(
		ctx, client.ObjectKey{
			Namespace: operatorNamespace,
			Name:      deploymentName,
		}, deploymentReference,
	); err != nil {
		logger.Error(err, fmt.Sprintf("failed to get reference to deployment %s", deploymentName))
		return nil, err
	}
	if deploymentReference.UID == "" {
		msg := fmt.Sprintf("reference for deployment %s (%s) has no UID", deploymentName, fullyQualifiedName)
		err := fmt.Errorf("%s", msg)
		logger.Error(err, msg)
		return nil, err
	}
	logger.Debug(fmt.Sprintf("found deployment reference with UID: %s", deploymentReference.UID))
	return deploymentReference, nil
}

func operatorConfigurationIsManagedViaHelm(cliArgs *commandLineArguments) bool {
	// cliArgs.operatorConfigurationManagedViaHelm is provided via Helm if and only if operator.dash0Export.enabled is
	// true or operator.exports is non-empty. The check for cliArgs.operatorConfigurationEndpoint keeps argument sets
	// that predate that flag working, where the endpoint was the only signal.
	return cliArgs.operatorConfigurationManagedViaHelm || len(cliArgs.operatorConfigurationEndpoint) > 0
}

func createOrUpdateAutoOperatorConfigurationResource(
	ctx context.Context,
	readyCheckExecuter *ReadyCheckExecuter,
	operatorConfigurationValues *OperatorConfigurationValues,
	logger logd.Logger,
) (*dash0v1alpha1.Dash0OperatorConfiguration, *AutoOperatorConfigurationResourceHandler) {
	if operatorConfigurationValues == nil {
		return nil, nil
	}
	autoOperatorConfigurationResourceHandler := NewAutoOperatorConfigurationResourceHandler(
		startupTasksK8sClient,
		readyCheckExecuter,
		*operatorConfigurationValues,
		extraConfig,
	)
	leaderElectionAwareRunnable.AddLeaderElectionClient(autoOperatorConfigurationResourceHandler)
	if operatorConfigurationResource, err :=
		autoOperatorConfigurationResourceHandler.CreateOrUpdateOperatorConfigurationResource(
			ctx,
			logger,
		); err != nil {
		logger.Error(err, "Failed to create the requested Dash0 operator configuration resource.")
		return nil, autoOperatorConfigurationResourceHandler
	} else {
		extraConfigMapWatcher.AddClient(autoOperatorConfigurationResourceHandler)
		return operatorConfigurationResource, autoOperatorConfigurationResourceHandler
	}
}

func startMinimumKubeletVersionDetection(
	ctx context.Context,
	clientset *kubernetes.Clientset,
	clusterInstrumentationConfig *util.ClusterInstrumentationConfig,
	kubernetesApiServerVersionInfo cluster.KubernetesVersionInfo,
	requestedInstrumentationDelivery dash0v1alpha1.InstrumentationDelivery,
) {
	minimumKubeletVersionDetector := cluster.NewMinimumKubeletVersionDetector()
	clusterInstrumentationConfig.SetKubernetesVersions(
		kubernetesApiServerVersionInfo,
		minimumKubeletVersionDetector,
	)
	minimumKubeletVersionDetector.StartDetection(
		ctx,
		clientset,
		func() {
			setupLog.Info(
				"the instrumentation delivery mechanism has been re-evaluated after determining the minimum "+
					"kubelet version among the cluster's nodes",
				"requested instrumentation delivery",
				requestedInstrumentationDelivery,
				"resolved instrumentation delivery",
				clusterInstrumentationConfig.ResolveInstrumentationDelivery(),
			)
		},
		setupLog,
	)
}

// setupInstrumentationWebhook registers the handler for the instrumentation webhook, unless workload instrumentation
// is disabled. The Helm chart does not register the webhook configuration for the instrumentation webhook in that case.
func setupInstrumentationWebhook(
	mgr ctrl.Manager,
	k8sClient client.Client,
	clusterInstrumentationConfig *util.ClusterInstrumentationConfig,
) error {
	if !clusterInstrumentationConfig.InstrumentationEnabledViaHelm {
		return nil
	}
	instrumentationWebhookHandler := webhooks.NewInstrumentationWebhookHandler(
		k8sClient,
		mgr.GetAPIReader(),
		mgr.GetCache(),
		mgr.GetEventRecorder("dash0-instrumentation-webhook"),
		clusterInstrumentationConfig,
	)
	if err := instrumentationWebhookHandler.SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create the instrumentation webhook: %w", err)
	}
	// For consistency, we update the extra config map in the instrumentation webhook handler as well.
	// In case instrumentation-related settings have been changed (e.g., operator.initContainerResources),
	// workloads that are created or updated afterwards will be instrumented with the updated settings.
	extraConfigMapWatcher.AddClient(instrumentationWebhookHandler)
	return nil
}

// setupInstrumenters creates the instrumenter used by the controllers and webhooks, and registers the
// instrument-at-startup task. If workload instrumentation is disabled, the instrument-at-startup task is not registered,
// and the instrumenter only removes instrumentation from workloads.
func setupInstrumenters(
	mgr ctrl.Manager,
	k8sClient client.Client,
	clientset *kubernetes.Clientset,
	clusterInstrumentationConfig *util.ClusterInstrumentationConfig,
	waitForOperatorConfigurationResource func(context.Context, logd.Logger),
) (*instrumentation.Instrumenter, error) {
	instrumenter := instrumentation.NewInstrumenter(
		k8sClient,
		mgr.GetAPIReader(),
		clientset,
		mgr.GetEventRecorder("dash0-monitoring-controller"),
		clusterInstrumentationConfig,
	)
	// For consistency, we update the extra config map in the instrumenter handler as well. However, even if
	// instrumentation related settings have been changed (e.g. operator.initContainerResources), we will not
	// re-instrument existing workloads to update the settings. It would make no sense, since the init container
	// only runs once at pod startup of the workload, so changing resource settings for the init container afterwards
	// is useless.
	extraConfigMapWatcher.AddClient(instrumenter)

	if !clusterInstrumentationConfig.InstrumentationEnabledViaHelm {
		// The instrumenter is still needed to remove the instrumentation from workloads, when the instrumentWorkloads.mode
		// of a monitoring resource is changed to none, or when a monitoring resource is deleted.
		return instrumenter, nil
	}

	startupInstrumenter := instrumentation.NewInstrumenter(
		// The k8s client will be added later, in internal/startup/instrument_at_startup.go#Start.
		nil,
		mgr.GetAPIReader(),
		clientset,
		mgr.GetEventRecorder("dash0-startup-tasks"),
		clusterInstrumentationConfig,
	)
	// For consistency, we update the extra config map in the startupInstrumenter handler as well if it changes. Since
	// this instrumenter only runs once at startup, this has no effect whatsoever.
	extraConfigMapWatcher.AddClient(startupInstrumenter)
	// register the instrument-at-startup task to run once this operator manager becomes leader
	if err := mgr.Add(
		NewInstrumentAtStartupRunnable(mgr, startupInstrumenter, waitForOperatorConfigurationResource),
	); err != nil {
		return nil, fmt.Errorf("unable to add instrument-at-startup task: %w", err)
	}
	return instrumenter, nil
}

// setupTargetAllocatorManager creates the target allocator manager and sets up the target allocator reconciler.
func setupTargetAllocatorManager(
	mgr ctrl.Manager,
	k8sClient client.Client,
	clientset *kubernetes.Clientset,
	images util.Images,
	cliArgs *commandLineArguments,
	developmentMode bool,
) (*targetallocator.TargetAllocatorManager, error) {
	targetAllocatorConfig := util.TargetAllocatorConfig{
		Images:             images,
		OperatorNamespace:  envVars.operatorNamespace,
		NamePrefix:         envVars.managedResourceNamePrefix,
		CollectorComponent: otelcolresources.CollectorDaemonSetServiceComponent(),
		IsGkeAutopilot:     cliArgs.isGkeAutopilot,
		IsOpenShift:        cliArgs.isOpenShift,
	}
	targetallocatorResourceManager := taresources.NewTargetAllocatorResourceManager(
		k8sClient,
		mgr.GetScheme(),
		operatorDeploymentSelfReference,
		targetAllocatorConfig,
	)
	targetallocatorManager := targetallocator.NewTargetAllocatorManager(
		k8sClient, clientset, extraConfig, extraConfigDefaults, developmentMode, targetallocatorResourceManager,
	)
	// We update the extra config map in the targetallocatorManager when the extra config map changes, and also trigger a
	// reconciliation of the target-allocator.
	extraConfigMapWatcher.AddClient(targetallocatorManager)
	targetAllocatorReconciler := targetallocator.NewTargetAllocatorReconciler(
		k8sClient,
		targetallocatorManager,
		envVars.operatorNamespace,
		envVars.managedResourceNamePrefix,
	)
	if err := targetAllocatorReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to set up the target-allocator reconciler: %w", err)
	}
	return targetallocatorManager, nil
}

// setupCollectorReconciler sets up the reconciler that watches the OpenTelemetry collector resources managed by the
// operator, unless the troubleshooting setting operator.disableCollectorResourceWatches is enabled.
func setupCollectorReconciler(
	mgr ctrl.Manager,
	k8sClient client.Client,
	collectorManager *collectors.CollectorManager,
	envVars environmentVariables,
) error {
	if envVars.disableCollectorResourceWatches {
		setupLog.Warn(
			"The setting operator.disableCollectorResourceWatches is true, collector resources will not be " +
				"watched. This setting is intended for troubleshooting the OpenTelemetry collector setup.",
		)
		return nil
	}
	collectorReconciler := collectors.NewCollectorReconciler(
		k8sClient,
		collectorManager,
		envVars.operatorNamespace,
		envVars.managedResourceNamePrefix,
	)
	if err := collectorReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to set up the collector reconciler: %w", err)
	}
	return nil
}

func setupAgent0ConnectorManager(
	mgr ctrl.Manager,
	k8sClient client.Client,
	envVars environmentVariables,
	images util.Images,
	operatorDeploymentSelfReference *appsv1.Deployment,
	pseudoClusterUid types.UID,
	developmentMode bool,
	isGkeAutopilot bool,
	isOpenShift bool,
) (*kubectlconnector.KubectlConnectorManager, error) {
	if !envVars.agent0ConnectorEnabled {
		// We might not have the permissions to manage the kubectl connector resources (in particular when telemetry
		// collection is also disabled), e.g. no permission to manage cluster roles, config maps etc.
		return nil, nil
	}
	agent0ConnectorConfig := util.Agent0ConnectorConfig{
		Images:               images,
		OperatorNamespace:    envVars.operatorNamespace,
		NamePrefix:           envVars.managedResourceNamePrefix,
		PseudoClusterUid:     pseudoClusterUid,
		ServerAddress:        envVars.agent0ConnectorServerAddress,
		Insecure:             envVars.agent0ConnectorInsecure,
		Authorization:        agent0ConnectorAuthorization(envVars),
		OwnerClusterRoleName: envVars.kubectlConnectorOwnerClusterRole,
		IsGkeAutopilot:       isGkeAutopilot,
		IsOpenShift:          isOpenShift,
		DevelopmentMode:      developmentMode,
	}
	agent0ConnectorResourceManager := kcresources.NewKubectlConnectorResourceManager(
		k8sClient,
		mgr.GetScheme(),
		operatorDeploymentSelfReference,
		agent0ConnectorConfig,
	)
	agent0ConnectorManager := kubectlconnector.NewKubectlConnectorManager(
		k8sClient,
		extraConfig,
		extraConfigDefaults,
		developmentMode,
		agent0ConnectorResourceManager,
		mgr.GetEventRecorder("dash0-kubectl-connector"),
		leaderElectionAwareRunnable,
	)
	extraConfigMapWatcher.AddClient(agent0ConnectorManager)
	agent0ConnectorReconciler := kubectlconnector.NewKubectlConnectorReconciler(
		k8sClient,
		agent0ConnectorManager,
		envVars.operatorNamespace,
		envVars.managedResourceNamePrefix,
	)
	if err := agent0ConnectorReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to set up the kubectl connector reconciler: %w", err)
	}
	return agent0ConnectorManager, nil
}

func setupSyntheticsWorkerManager(
	mgr ctrl.Manager,
	k8sClient client.Client,
	envVars environmentVariables,
	images util.Images,
	operatorDeploymentSelfReference *appsv1.Deployment,
	developmentMode bool,
	isGkeAutopilot bool,
	isOpenShift bool,
) (*syntheticsworker.SyntheticsWorkerManager, error) {
	if !envVars.syntheticsWorkerEnabled {
		// We might not have the permissions to manage the synthetics-worker resources (in particular when telemetry
		// collection is also disabled), e.g. no permission to manage deployments.
		return nil, nil
	}
	syntheticsWorkerConfig := util.SyntheticsWorkerConfig{
		Images:               images,
		OperatorNamespace:    envVars.operatorNamespace,
		NamePrefix:           envVars.managedResourceNamePrefix,
		ServerAddress:        envVars.syntheticsWorkerServerAddress,
		Insecure:             envVars.syntheticsWorkerInsecure,
		PriorityClassName:    envVars.syntheticsWorkerPriorityClassName,
		BrowserChecksEnabled: envVars.syntheticsWorkerBrowserChecksEnabled,
		IsGkeAutopilot:       isGkeAutopilot,
		IsOpenShift:          isOpenShift,
		DevelopmentMode:      developmentMode,
	}
	syntheticsWorkerResourceManager := swresources.NewSyntheticsWorkerResourceManager(
		k8sClient,
		mgr.GetScheme(),
		operatorDeploymentSelfReference,
		syntheticsWorkerConfig,
	)
	syntheticsWorkerManager := syntheticsworker.NewSyntheticsWorkerManager(
		k8sClient,
		developmentMode,
		syntheticsWorkerResourceManager,
		mgr.GetEventRecorder("dash0-synthetics-worker"),
	)
	syntheticsWorkerReconciler := syntheticsworker.NewSyntheticsWorkerReconciler(
		k8sClient,
		syntheticsWorkerManager,
		envVars.operatorNamespace,
		envVars.managedResourceNamePrefix,
	)
	if err := syntheticsWorkerReconciler.SetupWithManager(mgr); err != nil {
		return nil, fmt.Errorf("unable to set up the synthetics-worker reconciler: %w", err)
	}
	return syntheticsWorkerManager, nil
}

// agent0ConnectorAuthorization builds the Dash0 authorization configuration for the kubectl connector workload from the
// operator's environment variables. A literal token (operator.kubectlConnector.token) takes precedence over a secret
// reference (operator.kubectlConnector.secretRef); if neither is configured, an empty authorization is returned (the
// Helm chart enforces that one is provided when the kubectl connector is enabled).
func agent0ConnectorAuthorization(envVars environmentVariables) dash0common.Authorization {
	if envVars.agent0ConnectorToken != "" {
		return dash0common.Authorization{Token: &envVars.agent0ConnectorToken}
	}
	if envVars.agent0ConnectorSecretRefName != "" && envVars.agent0ConnectorSecretRefKey != "" {
		return dash0common.Authorization{
			SecretRef: &dash0common.SecretRef{
				Name: envVars.agent0ConnectorSecretRefName,
				Key:  envVars.agent0ConnectorSecretRefKey,
			},
		}
	}
	return dash0common.Authorization{}
}

// triggerSecretRefExchangeAndStartSelfMonitoringIfPossible starts the OTel SDK directly, instead of waiting for the
// operator configuration resource to be picked up by a reconcile cycle. That is, if the command line parameters used to
// start the operator manager process had instructions to create an auto operator configuration resource,
// createOrUpdateAutoOperatorConfigurationResource has already triggered the asynchronous creation of the resource.
// Instead of waiting for the resource to actually be created, and then waiting for a reconcile request being routed to
// the OperatorConfigurationController, just for the purpose of initializing the OTel SDK, we can initialize the OTel
// SDK right away with the values from the command line parameters.
// The function also triggers exchanging the secret ref for a token if necessary (i.e. if the operator configuration
// resource command line parameters specify a secret ref instead of a token).
func triggerSecretRefExchangeAndStartSelfMonitoringIfPossible(
	ctx context.Context,
	k8sClient client.Client,
	operatorNamespace string,
	oTelSdkStarter *selfmonitoringapiaccess.OTelSdkStarter,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	pseudoClusterUid types.UID,
	operatorVersion string,
	developmentMode bool,
) {
	if operatorConfigurationResource == nil {
		return
	}

	if operatorConfigurationResource.Spec.SelfMonitoring.Enabled == nil ||
		!*operatorConfigurationResource.Spec.SelfMonitoring.Enabled {
		return
	}

	selfMonitoringConfiguration, err :=
		selfmonitoringapiaccess.ConvertOperatorConfigurationResourceToSelfMonitoringConfiguration(
			ctx,
			k8sClient,
			operatorNamespace,
			operatorConfigurationResource,
			setupLog,
		)
	if err != nil {
		setupLog.Error(
			err,
			"cannot generate self-monitoring configuration from operator configuration resource startup values",
		)
		return
	}

	oTelSdkStarter.SetOTelSdkParameters(
		ctx,
		selfMonitoringConfiguration.Export,
		selfMonitoringConfiguration.Token,
		selfMonitoringConfiguration.ResolvedSecretHeaderValues,
		selfMonitoringConfiguration.ResolvedTls,
		pseudoClusterUid,
		operatorConfigurationResource.Spec.ClusterName,
		operatorDeploymentSelfReference.Namespace,
		operatorDeploymentSelfReference.UID,
		operatorDeploymentSelfReference.Name,
		operatorVersion,
		developmentMode,
		setupLog,
	)
}

func deleteMonitoringResourcesInAllNamespaces(logger logd.Logger) error {
	handler, err := predelete.NewOperatorPreDeleteHandler()
	if err != nil {
		logger.Error(err, "Failed to create the pre-delete handler.")
		return err
	}
	if err = handler.DeleteAllMonitoringResources(); err != nil {
		logger.Error(err, "Failed to delete all monitoring resources.")
		return err
	}
	return nil
}

func waitForOperatorConfigurationResourceAvailability(ctx context.Context, logger logd.Logger) error {
	handler, err := postinstall.NewOperatorPostInstallHandler()
	if err != nil {
		logger.Error(err, "Failed to create the post-install handler.")
		return err
	}
	if err = waitForWebhookReachability(ctx, handler, logger); err != nil {
		return err
	}
	if err = handler.WaitForOperatorConfigurationResourceToBecomeAvailable(); err != nil {
		logger.Error(err, "Failed to wait for the operator monitoring resource.")
		return err
	}
	return nil
}

// waitForWebhookEndpointReadiness runs as a standalone process (invoked via the --dash0-webhook-endpoint-ready-check
// flag from a Helm post-install/post-upgrade hook). It waits until the operator's webhook service endpoint has a port
// assigned and is marked as ready, so that helm install/upgrade --wait only terminates once the API server is actually
// able to reach the webhook. This closes the race in which an operator configuration resource is created (e.g. via
// kubectl apply) immediately after helm returns, but before the webhook service is routable.
func waitForWebhookEndpointReadiness(ctx context.Context, logger logd.Logger) error {
	// Note: waiting on the EndpointSlice Ready condition alone would accept the endpoints of pods of an older revision,
	// and it would not guarantee that kube-proxy on the API server's node has reprogrammed its rules. The webhook
	// reachability check therefore sends dry-run requests through the API server first.
	operatorNamespace := os.Getenv(operatorNamespaceEnvVarName)
	if operatorNamespace == "" {
		return fmt.Errorf("the environment variable %s is not set", operatorNamespaceEnvVarName)
	}
	webhookServiceName := os.Getenv(webhookServiceNameEnvVarName)
	if webhookServiceName == "" {
		return fmt.Errorf("the environment variable %s is not set", webhookServiceNameEnvVarName)
	}

	handler, err := postinstall.NewOperatorPostInstallHandler()
	if err != nil {
		logger.Error(err, "Failed to create the post-install handler.")
		return err
	}
	if err = waitForWebhookReachability(ctx, handler, logger); err != nil {
		return err
	}

	cfg := ctrl.GetConfigOrDie()
	k8sClient, err := client.New(cfg, client.Options{Scheme: runtimeScheme})
	if err != nil {
		logger.Error(err, "failed to create Kubernetes API client for the webhook endpoint ready check")
		return err
	}

	readyCheckExecuter := NewReadyCheckExecuter(k8sClient, operatorNamespace, webhookServiceName)
	return readyCheckExecuter.waitForWebhookServiceEndpointToBecomeReady(ctx, logger)
}

// waitForWebhookReachability waits until the rollout of the operator manager deployment is complete and the API server
// can call the operator's webhooks. It is skipped if the Helm chart does not provide the deployment name.
func waitForWebhookReachability(
	ctx context.Context,
	handler *postinstall.OperatorPostInstallHandler,
	logger logd.Logger,
) error {
	operatorNamespace := os.Getenv(operatorNamespaceEnvVarName)
	deploymentName := os.Getenv(deploymentNameEnvVarName)
	if operatorNamespace == "" || deploymentName == "" {
		logger.Info(fmt.Sprintf(
			"skipping the webhook reachability check, since %s or %s is not set",
			operatorNamespaceEnvVarName,
			deploymentNameEnvVarName,
		))
		return nil
	}
	if err := handler.WaitForWebhooksToBecomeReachable(ctx, operatorNamespace, deploymentName); err != nil {
		logger.Error(err, "Failed to wait for the operator's webhooks to become reachable.")
		return err
	}
	return nil
}

func waitForAllowlistSynchronizerReadiness(logger logd.Logger, version string) error {
	handler, err := allowlistreadycheck.NewOperatorPreInstallHandler(version)
	if err != nil {
		logger.Error(err, "Failed to create the pre-install handler.")
		return err
	}
	if err = handler.WaitForAllowlistSynchronizerToBecomeReady(); err != nil {
		logger.Error(err, "Failed to wait for the AllowlistSynchronizer to become ready.")
		return err
	}
	return nil
}

func deleteDash0AllowlistSynchronizer(ctx context.Context, logger logd.Logger) error {
	handler, err := postdelete.NewOperatorPostDeleteHandler()
	if err != nil {
		logger.Error(err, "Failed to create the post-delete handler.")
		return err
	}
	if err = handler.DeleteGkeAutopilotAllowlistSynchronizer(ctx, logger); err != nil {
		return err
	}
	return nil
}

func setupResourceWebhooks(
	mgr ctrl.Manager,
	k8sClient client.Client,
	operatorNamespace string,
	telemetryCollectionEnabled bool,
	instrumentationEnabled bool,
	signalControlEnabled bool,
	signalControlSceOnlyMode bool,
	agent0ConnectorEnabled bool,
	syntheticsWorkerEnabled bool,
	syntheticsWorkerBrowserChecksEnabled bool,
	ebpfProfilerEnabled bool,
) error {
	if err := webhooks.NewOperatorConfigurationMutatingWebhookHandler(
		k8sClient,
	).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create the operator configuration mutating webhook: %w", err)
	}
	operatorConfigurationValidationWebhookHandler := webhooks.NewOperatorConfigurationValidationWebhookHandler(
		k8sClient,
		telemetryCollectionEnabled,
		instrumentationEnabled,
		agent0ConnectorEnabled,
		syntheticsWorkerEnabled,
		extraConfig,
		extraConfigDefaults,
	)
	operatorConfigurationValidationWebhookHandler.EbpfProfilerEnabledViaHelm = ebpfProfilerEnabled
	operatorConfigurationValidationWebhookHandler.SyntheticsWorkerBrowserChecksEnabledViaHelm =
		syntheticsWorkerBrowserChecksEnabled
	if err := operatorConfigurationValidationWebhookHandler.SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create the operator configuration validation webhook: %w", err)
	}
	extraConfigMapWatcher.AddClient(operatorConfigurationValidationWebhookHandler)
	if signalControlEnabled {
		signalControlValidationWebhookHandler := webhooks.NewSignalControlValidationWebhookHandler(
			k8sClient,
			extraConfig,
			extraConfigDefaults,
		)
		if err := signalControlValidationWebhookHandler.SetupWebhookWithManager(mgr); err != nil {
			return fmt.Errorf("unable to create the SignalControl validation webhook: %w", err)
		}
		extraConfigMapWatcher.AddClient(signalControlValidationWebhookHandler)
	}
	if err := webhooks.NewMonitoringMutatingWebhookHandler(
		k8sClient,
		operatorNamespace,
		telemetryCollectionEnabled,
		instrumentationEnabled,
	).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create the monitoring mutating webhook: %w", err)
	}
	if err := webhooks.NewMonitoringValidationWebhookHandler(
		k8sClient,
		operatorNamespace,
		telemetryCollectionEnabled,
		instrumentationEnabled,
		signalControlSceOnlyMode,
	).SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create the monitoring validation webhook: %w", err)
	}
	if err := webhooks.SetupDash0MonitoringConversionWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create the monitoring conversion webhook: %w", err)
	}
	if err := webhooks.SetupPersesDashboardConversionWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create the Perses dashboard conversion webhook: %w", err)
	}
	return nil
}
