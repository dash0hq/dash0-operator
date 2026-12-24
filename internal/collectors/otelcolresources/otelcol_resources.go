// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cisco-open/k8s-objectmatcher/patch"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/agent0connector/a0cresources"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/syntheticsworker/swresources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	"github.com/dash0hq/dash0-operator/internal/util/pointers"
	"github.com/dash0hq/dash0-operator/internal/util/resources"
)

type OTelColResourceManager struct {
	client.Client
	// discoveryClient reads the kinds the API server serves without a cache, see servesResource.
	discoveryClient                  discovery.DiscoveryInterface
	scheme                           *runtime.Scheme
	operatorManagerDeployment        *appsv1.Deployment
	collectorConfig                  util.CollectorConfig
	obsoleteResourcesHaveBeenDeleted atomic.Bool
	kubeletStatsReceiverConfig       atomic.Pointer[util.KubeletStatsReceiverConfig]
	leaderElectionAware              util.LeaderElectionAware
	// filelogOffsetHostPathProbeResult caches the conclusive outcome of the hostPath admission probe for the lifetime
	// of the process, see probeFilelogOffsetHostPath. Nil until the probe has had a conclusive outcome.
	filelogOffsetHostPathProbeResult atomic.Pointer[hostPathProbeResult]
	lastInconclusiveHostPathProbe    atomic.Pointer[string]
	lastFilelogOffsetStorageDecision atomic.Pointer[string]
	// lastOttlValidationResults holds the validation results of the filters and transforms of the monitoring resources
	// from the last reconciliation, see withoutInvalidFiltersAndTransforms.
	lastOttlValidationResults atomic.Pointer[ottlValidationResults]

	// reportMutex guards the reporter and reportsHaveBeenSkipped, and serializes the leader check of
	// reportGoMemLimitInversions with ConsumeSkippedReports.
	reportMutex                 sync.Mutex
	reportsHaveBeenSkipped      bool
	goMemLimitInversionReporter util.GoMemLimitInversionReporter
}

const (
	bogusDeploymentPatch = "{\"spec\":{\"strategy\":{\"$retainKeys\":[\"type\"],\"rollingUpdate\":null}}}"
)

var (
	knownIrrelevantPatches = []string{bogusDeploymentPatch}

	dummyImagesForDeletion = util.Images{
		OperatorImage:                     "ghcr.io/dash0hq/operator-controller:latest",
		InitContainerImage:                "ghcr.io/dash0hq/instrumentation:latest",
		CollectorImage:                    "ghcr.io/dash0hq/collector:latest",
		SignalControlCollectorImage:       "ghcr.io/dash0hq/signal-control-collector:latest",
		ConfigurationReloaderImage:        "ghcr.io/dash0hq/configuration-reloader:latest",
		FilelogOffsetSyncImage:            "ghcr.io/dash0hq/filelog-offset-sync:latest",
		FilelogOffsetVolumeOwnershipImage: "ghcr.io/dash0hq/filelog-offset-volume-ownership:latest",
	}
)

func NewOTelColResourceManager(
	k8sClient client.Client,
	discoveryClient discovery.DiscoveryInterface,
	scheme *runtime.Scheme,
	operatorManagerDeployment *appsv1.Deployment,
	collectorConfig util.CollectorConfig,
	leaderElectionAware util.LeaderElectionAware,
) *OTelColResourceManager {
	return &OTelColResourceManager{
		Client:                    k8sClient,
		discoveryClient:           discoveryClient,
		scheme:                    scheme,
		operatorManagerDeployment: operatorManagerDeployment,
		collectorConfig:           collectorConfig,
		leaderElectionAware:       leaderElectionAware,
	}
}

// SignalControlSceOnlyMode reports whether SCE-only mode is active.
func (m *OTelColResourceManager) SignalControlSceOnlyMode() bool {
	return m.collectorConfig.SignalControlSceOnlyMode
}

func (m *OTelColResourceManager) CreateOrUpdateOpenTelemetryCollectorResources(
	ctx context.Context,
	extraConfig util.ExtraConfig,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
	allMonitoringResources []dash0v1beta1.Dash0Monitoring,
	signalControlResource *dash0v1alpha1.Dash0SignalControl,
	logger logd.Logger,
) (bool, bool, error) {
	selfMonitoringConfiguration, err :=
		selfmonitoringapiaccess.ConvertOperatorConfigurationResourceToSelfMonitoringConfiguration(
			ctx,
			m.Client,
			m.collectorConfig.OperatorNamespace,
			operatorConfigurationResource,
			logger,
		)
	if err != nil {
		logger.Error(
			err,
			"cannot generate self-monitoring configuration",
		)
		selfMonitoringConfiguration = selfmonitoringapiaccess.SelfMonitoringConfiguration{
			SelfMonitoringEnabled: false,
		}
	}
	// ConvertOperatorConfigurationResourceToSelfMonitoringConfiguration might have resolved Kubernetes secrets to literal
	// values, which is required for the in-process self-monitoring setup in the operator manager. The OTel collector
	// resources do not need access to resolved secret literals, they attach the secret ref as an env var to the
	// container.
	selfMonitoringConfiguration.ResolvedSecretHeaderValues = nil
	selfMonitoringConfiguration.ResolvedTls = nil

	prometheusCrdSupportEnabled := false
	clusterName := ""

	kubernetesInfrastructureMetricsCollectionEnabled :=
		pointers.IsOptOutFlagWithDeprecatedVariantEnabled(
			//nolint:staticcheck
			operatorConfigurationResource.Spec.KubernetesInfrastructureMetricsCollectionEnabled,
			operatorConfigurationResource.Spec.KubernetesInfrastructureMetricsCollection.Enabled,
		)
	collectPodLabelsAndAnnotationsEnabled :=
		pointers.ReadBoolPointerWithDefault(
			operatorConfigurationResource.Spec.CollectPodLabelsAndAnnotations.Enabled,
			true,
		)
	collectNamespaceLabelsAndAnnotationsEnabled :=
		pointers.ReadBoolPointerWithDefault(
			operatorConfigurationResource.Spec.CollectNamespaceLabelsAndAnnotations.Enabled,
			false,
		)
	collectNodeLabelsAndAnnotationsEnabled :=
		pointers.ReadBoolPointerWithDefault(
			operatorConfigurationResource.Spec.CollectNodeLabelsAndAnnotations.Enabled,
			false,
		)
	kubernetesObjectCollectionEnabled :=
		pointers.ReadBoolPointerWithDefault(
			operatorConfigurationResource.Spec.KubernetesObjectCollection.Enabled,
			false,
		)
	collectClusterScopedObjects :=
		pointers.ReadBoolPointerWithDefault(
			operatorConfigurationResource.Spec.KubernetesObjectCollection.CollectClusterScopedObjects,
			true,
		)
	collectConfigMapData :=
		pointers.ReadBoolPointerWithDefault(
			operatorConfigurationResource.Spec.KubernetesObjectCollection.CollectConfigMapData,
			false,
		)
	prometheusCrdSupportEnabled =
		pointers.ReadBoolPointerWithDefault(
			operatorConfigurationResource.Spec.PrometheusCrdSupport.Enabled,
			false,
		)
	ebpfProfilerEnabled := m.collectorConfig.EbpfProfilerEnabledViaHelm &&
		operatorConfigurationResource.Spec.Profiling != nil &&
		operatorConfigurationResource.Spec.Profiling.EbpfProfiler != nil &&
		pointers.ReadBoolPointerWithDefault(operatorConfigurationResource.Spec.Profiling.EbpfProfiler.Enabled, false)
	// An unset profiling.enabled follows the eBPF profiler.
	profilingEnabled :=
		operatorConfigurationResource.Spec.Profiling != nil &&
			pointers.ReadBoolPointerWithDefault(
				operatorConfigurationResource.Spec.Profiling.Enabled,
				ebpfProfilerEnabled,
			)
	agent0ConnectorEnabled :=
		operatorConfigurationResource.Spec.EffectiveKubectlConnector().IsEnabled(m.collectorConfig.Agent0ConnectorEnabledViaHelm)
	var syntheticsWorkerDeploymentNames []string
	if operatorConfigurationResource.Spec.SyntheticsWorker.IsEnabled(m.collectorConfig.SyntheticsWorkerEnabledViaHelm) {
		for _, instance := range operatorConfigurationResource.Spec.SyntheticsWorker.Instances {
			syntheticsWorkerDeploymentNames = append(
				syntheticsWorkerDeploymentNames,
				swresources.DeploymentName(m.collectorConfig.NamePrefix, instance.LocationID),
			)
		}
	}
	clusterName = operatorConfigurationResource.Spec.ClusterName
	var collectedCustomResources []CollectedCustomResource
	if kubernetesObjectCollectionEnabled {
		collectedCustomResources = m.resolveCollectedCustomResources(
			ctx,
			operatorConfigurationResource.Spec.KubernetesObjectCollection.CustomResources,
			logger,
		)
	}
	kubeletStatsReceiverConfig := util.KubeletStatsReceiverConfig{Enabled: false}
	// The kubeletstats receiver only runs in the collector daemonset, which SCE-only mode does not deploy.
	if !m.collectorConfig.SignalControlSceOnlyMode {
		kubeletStatsReceiverConfig =
			m.determineKubeletstatsReceiverEndpoint(
				kubernetesInfrastructureMetricsCollectionEnabled,
				probeKubeletStatsEndpoint,
				logger,
			)
	}

	defaultExporters, err := getDefaultOtlpExporters(operatorConfigurationResource)
	if err != nil {
		return false, false, err
	}
	namespacedExporters := getNamespacedOtlpExporters(allMonitoringResources, logger)
	otlpExporters := otlpExporters{
		Default:    defaultExporters,
		Namespaced: namespacedExporters,
	}
	exportTlsCaSha, err := m.resolveExportTls(ctx, &otlpExporters, logger)
	if err != nil {
		return false, false, err
	}

	config := &oTelColConfig{
		OperatorNamespace:             m.collectorConfig.OperatorNamespace,
		OperatorManagerDeploymentName: m.operatorManagerDeployment.Name,
		NamePrefix:                    m.collectorConfig.NamePrefix,
		Exporters:                     otlpExporters,
		AllMonitoringResources:        allMonitoringResources,
		SendBatchSize:                 m.collectorConfig.SendBatchSize,
		SendBatchMaxSize:              m.collectorConfig.SendBatchMaxSize,
		SendingQueueSizeMiB:           m.collectorConfig.SendingQueueSizeMiB,
		FileLogMaxLogSizeBytes:        m.collectorConfig.FileLogMaxLogSizeBytes,
		SelfMonitoringConfiguration:   selfMonitoringConfiguration,
		KubernetesInfrastructureMetricsCollectionEnabled: kubernetesInfrastructureMetricsCollectionEnabled,
		CollectPodLabelsAndAnnotationsEnabled:            collectPodLabelsAndAnnotationsEnabled,
		CollectNamespaceLabelsAndAnnotationsEnabled:      collectNamespaceLabelsAndAnnotationsEnabled,
		CollectNodeLabelsAndAnnotationsEnabled:           collectNodeLabelsAndAnnotationsEnabled,
		KubernetesObjectCollectionEnabled:                kubernetesObjectCollectionEnabled,
		CollectClusterScopedObjects:                      collectClusterScopedObjects,
		CollectConfigMapData:                             collectConfigMapData,
		KubernetesObjectCollectionCustomResources:        collectedCustomResources,
		K8sAttributesDisableReplicasetInformer:           m.collectorConfig.K8sAttributesDisableReplicasetInformer,
		K8sAttributesDisableJobInformer:                  m.collectorConfig.K8sAttributesDisableJobInformer,
		K8sAttributesWaitForMetadata:                     m.collectorConfig.K8sAttributesWaitForMetadata,
		K8sAttributesWaitForMetadataTimeout:              m.collectorConfig.K8sAttributesWaitForMetadataTimeout,
		K8sAttributesShareProcessor:                      m.collectorConfig.K8sAttributesShareProcessor,
		PrometheusCrdSupportEnabled:                      prometheusCrdSupportEnabled,
		Agent0ConnectorEnabled:                           agent0ConnectorEnabled,
		Agent0ConnectorDeploymentName:                    a0cresources.DeploymentName(m.collectorConfig.NamePrefix),
		SyntheticsWorkerDeploymentNames:                  syntheticsWorkerDeploymentNames,
		KubeletStatsReceiverConfig:                       kubeletStatsReceiverConfig,
		AutoNamespaceMonitoringEnabled:                   operatorConfigurationResource.Spec.AutoMonitorNamespaces.IsEnabled(),
		// The hostmetrics receiver requires mapping the root file system as a volume mount, see
		// https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/receiver/hostmetricsreceiver#collecting-host-metrics-from-inside-a-container-linux-only.
		// Therefore, we disable the hostmetrics receiver on platforms where this is not possible or not supported:
		// - Disable the hostmetrics receiver when the node runtime is Docker. Mapping / is as a host path is apparently
		//   not supported in Docker, at least not in Docker Desktop. See
		//   https://github.com/prometheus/node_exporter/issues/2002#issuecomment-801763211 and similar.
		//   For this reason, we do not allow enabling the hostmetrics receiver when the node runtime is Docker.
		UseHostMetricsReceiver:      kubernetesInfrastructureMetricsCollectionEnabled && !m.collectorConfig.IsDocker,
		DisableHostPorts:            m.collectorConfig.DisableHostPorts,
		OtlpGrpcHostPort:            ResolveOtlpGrpcHostPort(m.collectorConfig.OtlpGrpcHostPort),
		OtlpHttpHostPort:            ResolveOtlpHttpHostPort(m.collectorConfig.OtlpHttpHostPort),
		DaemonSetServiceAccountName: m.collectorConfig.DaemonSetServiceAccountName,
		ClusterName:                 clusterName,
		PseudoClusterUid:            m.collectorConfig.PseudoClusterUid,
		Images:                      m.collectorConfig.Images,
		IsIPv6Cluster:               m.collectorConfig.IsIPv6Cluster,
		IsGkeAutopilot:              m.collectorConfig.IsGkeAutopilot,
		IsOpenShift:                 m.collectorConfig.IsOpenShift,
		ServiceTrafficDistribution: cluster.ResolveServiceTrafficDistribution(
			m.collectorConfig.KubernetesApiServerVersion,
			logger,
		),
		GlobalFilter:              globalFilter(operatorConfigurationResource),
		GlobalNormalizedTransform: globalNormalizedTransform(operatorConfigurationResource),
		SignalControl:             signalControlConfigFromResource(signalControlResource, operatorConfigurationResource, m.collectorConfig.OperatorNamespace, m.collectorConfig.NamePrefix, logger),
		DevelopmentMode:           m.collectorConfig.DevelopmentMode,
		DebugVerbosityDetailed:    m.collectorConfig.DebugVerbosityDetailed,
		EnableProfExtension:       m.collectorConfig.EnableProfExtension,
		ProfilingEnabled:          profilingEnabled,
		EbpfProfilerEnabled:       ebpfProfilerEnabled && profilingEnabled,
		CompressConfigMap:         m.collectorConfig.CompressConfigMap,
		SignalControlSceOnlyMode:  m.collectorConfig.SignalControlSceOnlyMode,
	}
	config.DaemonSetCollectorMemoryLimit = *extraConfig.CollectorDaemonSetCollectorContainerResources.Limits.Memory()
	config.DeploymentCollectorMemoryLimit = *extraConfig.CollectorDeploymentCollectorContainerResources.Limits.Memory()
	config.SignalControlCollectorMemoryLimit = *extraConfig.SignalControlCollectorContainerResources.Limits.Memory()
	config.DeploymentCollectorReplicas = extraConfig.CollectorDeploymentReplicas
	config.TargetAllocatorMtlsCaSha = m.targetAllocatorMtlsCaSha(ctx, extraConfig, logger)
	config.ExportTlsCaSha = exportTlsCaSha
	if err = m.resolveFilelogOffsetStorage(ctx, config, extraConfig, operatorConfigurationResource, logger); err != nil {
		return false, false, err
	}
	if config.signalControlGatewayActive() {
		logger.Debug(fmt.Sprintf("Deploying the SignalControl collector (image %s), since SignalControl is enabled "+
			"via the Dash0SignalControl resource. The daemonset and the cluster-metrics collector export their "+
			"Dash0-bound telemetry to it instead of exporting to Dash0 directly.",
			config.signalControlCollectorImage()))
	}
	if config.ProfilingEnabled && len(otlpExporters.Namespaced) > 0 {
		logger.Debug(fmt.Sprintf("Profiles from the namespaces %v are exported via the default exporters, although "+
			"these namespaces have a namespace-specific export, since the routing connector does not support profiles.",
			otlpExporters.AllNamespaceKeys()))
	}
	validatedMonitoringResources, validationResults :=
		withoutInvalidFiltersAndTransforms(allMonitoringResources, m.lastOttlValidationResults.Load(), logger)
	m.lastOttlValidationResults.Store(validationResults)
	desiredState, err := assembleDesiredStateForUpsert(config, validatedMonitoringResources, extraConfig)
	if err != nil {
		return false, false, err
	}
	m.reportGoMemLimitInversions(util.GoMemLimitInversionSources{
		EffectiveConfig:                 extraConfig,
		Deployed:                        deployedCollectors(desiredState, config.NamePrefix),
		OperatorConfigurationComponents: util.OperatorConfigurationComponentsOf(operatorConfigurationResource),
		SignalControlComponents:         util.SignalControlComponentsOf(signalControlResource),
	}, logger)
	resourcesHaveBeenCreated := false
	resourcesHaveBeenUpdated := false
	for _, wrapper := range desiredState {
		desiredResource := wrapper.object
		if err = resources.SetOwnerReference(
			m.operatorManagerDeployment, operatorConfigurationResource, m.scheme, desiredResource, logger,
		); err != nil {
			return resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err
		}
		isNew, isChanged, err := m.createOrUpdateResource(
			ctx,
			desiredResource,
			logger,
		)
		if err != nil {
			return resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err
		} else if isNew {
			resourcesHaveBeenCreated = true
		} else if isChanged {
			resourcesHaveBeenUpdated = true
		}
	}

	if err = m.deleteResourcesThatAreNoLongerDesired(ctx, *config, extraConfig, desiredState, logger); err != nil {
		return resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err
	}
	if err = m.deleteObsoleteResourcesFromPreviousOperatorVersions(ctx, m.collectorConfig.OperatorNamespace, logger); err != nil {
		return resourcesHaveBeenCreated, resourcesHaveBeenUpdated, err
	}

	return resourcesHaveBeenCreated, resourcesHaveBeenUpdated, nil
}

// targetAllocatorMtlsCaSha returns a hash of the CA certificate in the target-allocator mTLS client cert secret, or an
// empty string if mTLS is disabled. If the CA certificate cannot be read, the hash on the existing daemonset collector's
// pod template is kept: restarting the collector pods while the secret is missing would leave them unable to mount it.
func (m *OTelColResourceManager) targetAllocatorMtlsCaSha(
	ctx context.Context,
	extraConfig util.ExtraConfig,
	logger logd.Logger,
) string {
	if !extraConfig.TargetAllocatorMtlsEnabled {
		return ""
	}
	secretName := extraConfig.TargetAllocatorMtlsClientCertSecretName
	secret := &corev1.Secret{}
	err := m.Get(ctx, client.ObjectKey{Namespace: m.collectorConfig.OperatorNamespace, Name: secretName}, secret)
	if err == nil {
		if caCert := secret.Data[TargetAllocatorMtlsCaCertKey]; len(caCert) > 0 {
			return fmt.Sprintf("%x", sha256.Sum256(caCert))
		}
		err = fmt.Errorf("the secret has no %s entry", TargetAllocatorMtlsCaCertKey)
	}
	logger.ErrorAsWarnTelemetryCollectionIssue(
		err,
		fmt.Sprintf("Cannot read the CA certificate from the target-allocator mTLS client cert secret %s/%s. The "+
			"daemonset collector needs this secret to fetch scrape targets from the target-allocator.",
			m.collectorConfig.OperatorNamespace, secretName),
	)
	existingDaemonSet := &appsv1.DaemonSet{}
	if err = m.Get(ctx, client.ObjectKey{
		Namespace: m.collectorConfig.OperatorNamespace,
		Name:      DaemonSetName(m.collectorConfig.NamePrefix),
	}, existingDaemonSet); err != nil {
		return ""
	}
	return existingDaemonSet.Spec.Template.Annotations[targetAllocatorMtlsCaShaAnnotation]
}

// ExportTlsReferenceError reports a secret or config map key that the tls settings of an exporter reference and that
// does not exist, is empty, or does not hold a certificate or key that the collector can load.
type ExportTlsReferenceError struct {
	err error
}

func (e *ExportTlsReferenceError) Error() string {
	return e.err.Error()
}

func (e *ExportTlsReferenceError) Unwrap() error {
	return e.err
}

// IsExportTlsReferenceError reports whether err is or wraps an ExportTlsReferenceError.
func IsExportTlsReferenceError(err error) bool {
	var referenceErr *ExportTlsReferenceError
	return errors.As(err, &referenceErr)
}

// resolveExportTls checks that every secret and config map key that the tls settings of the exporters reference exists
// and holds a certificate or key that the collector can load, and returns a hash over the referenced CA certificates, or
// an empty string if there are none. A namespace with a missing or invalid value falls back to the default exporters, a
// missing or invalid value of a default exporter is an error.
func (m *OTelColResourceManager) resolveExportTls(
	ctx context.Context,
	exporters *otlpExporters,
	logger logd.Logger,
) (string, error) {
	caCertificates, err := m.readExportTlsCaCertificates(ctx, exporters.Default)
	if err != nil {
		return "", err
	}
	for _, ns := range exporters.AllNamespaceKeys() {
		nsCaCertificates, nsErr := m.readExportTlsCaCertificates(ctx, exporters.Namespaced[ns])
		if nsErr != nil {
			logger.ErrorTelemetryCollectionIssue(nsErr, fmt.Sprintf("Custom exporters for namespace %s could not be "+
				"applied. Default exporters will be used for this namespace.", ns))
			delete(exporters.Namespaced, ns)
			continue
		}
		caCertificates = append(caCertificates, nsCaCertificates...)
	}
	if len(caCertificates) == 0 {
		return "", nil
	}
	hash := sha256.New()
	for _, caCertificate := range caCertificates {
		hash.Write(caCertificate)
		hash.Write([]byte{0})
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

// readExportTlsCaCertificates reads all certificate and key files of the given exporters and returns the content of the
// CA certificates.
func (m *OTelColResourceManager) readExportTlsCaCertificates(
	ctx context.Context,
	exporters []otlpExporter,
) ([][]byte, error) {
	var caCertificates [][]byte
	for _, exporter := range exporters {
		if exporter.Tls == nil {
			continue
		}
		caCertificate, err := m.readExportTls(ctx, exporter.Tls)
		if err != nil {
			return nil, fmt.Errorf("%s the tls settings of the exporter %s cannot be applied: %w",
				commonExportErrorPrefix, exporter.Name, err)
		}
		if caCertificate != nil {
			caCertificates = append(caCertificates, caCertificate)
		}
	}
	return caCertificates, nil
}

// readExportTls reads the files of the tls settings of one exporter, runs the checks that the collector runs when it
// starts the exporter, and returns the CA certificate, or nil if there is none.
func (m *OTelColResourceManager) readExportTls(ctx context.Context, tlsFiles *exporterTls) ([]byte, error) {
	var caCertificate []byte
	if tlsFiles.Ca != nil {
		content, err := m.readExportTlsFile(ctx, *tlsFiles.Ca)
		if err != nil {
			return nil, err
		}
		if !x509.NewCertPool().AppendCertsFromPEM(content) {
			return nil, &ExportTlsReferenceError{
				err: fmt.Errorf("%s does not contain a PEM-encoded certificate", m.exportTlsFileSource(*tlsFiles.Ca)),
			}
		}
		caCertificate = content
	}
	if tlsFiles.Cert != nil && tlsFiles.Key != nil {
		certificate, err := m.readExportTlsFile(ctx, *tlsFiles.Cert)
		if err != nil {
			return nil, err
		}
		key, err := m.readExportTlsFile(ctx, *tlsFiles.Key)
		if err != nil {
			return nil, err
		}
		if _, err = tls.X509KeyPair(certificate, key); err != nil {
			return nil, &ExportTlsReferenceError{
				err: fmt.Errorf("the client certificate from %s and the private key from %s are not a valid key pair: %w",
					m.exportTlsFileSource(*tlsFiles.Cert), m.exportTlsFileSource(*tlsFiles.Key), err),
			}
		}
	}
	return caCertificate, nil
}

func (m *OTelColResourceManager) exportTlsFileSource(file exporterTlsFile) string {
	namespace := m.collectorConfig.OperatorNamespace
	if file.SecretKeyRef != nil {
		return fmt.Sprintf("the key %s of the secret %s/%s", file.SecretKeyRef.Key, namespace, file.SecretKeyRef.Name)
	}
	return fmt.Sprintf("the key %s of the config map %s/%s", file.ConfigMapKeyRef.Key, namespace, file.ConfigMapKeyRef.Name)
}

func (m *OTelColResourceManager) readExportTlsFile(ctx context.Context, file exporterTlsFile) ([]byte, error) {
	namespace := m.collectorConfig.OperatorNamespace
	var content []byte
	switch {
	case file.SecretKeyRef != nil:
		secret := &corev1.Secret{}
		ref := file.SecretKeyRef
		if err := m.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ref.Name}, secret); err != nil {
			return nil, exportTlsReadError(fmt.Errorf("cannot read the secret %s/%s: %w", namespace, ref.Name, err))
		}
		if content = secret.Data[ref.Key]; len(content) == 0 {
			return nil, &ExportTlsReferenceError{
				err: fmt.Errorf("the secret %s/%s has no value for the key %s", namespace, ref.Name, ref.Key),
			}
		}
	case file.ConfigMapKeyRef != nil:
		configMap := &corev1.ConfigMap{}
		ref := file.ConfigMapKeyRef
		if err := m.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ref.Name}, configMap); err != nil {
			return nil, exportTlsReadError(fmt.Errorf("cannot read the config map %s/%s: %w", namespace, ref.Name, err))
		}
		if value, ok := configMap.Data[ref.Key]; ok {
			content = []byte(value)
		} else {
			content = configMap.BinaryData[ref.Key]
		}
		if len(content) == 0 {
			return nil, &ExportTlsReferenceError{
				err: fmt.Errorf("the config map %s/%s has no value for the key %s", namespace, ref.Name, ref.Key),
			}
		}
	}
	return content, nil
}

// exportTlsReadError marks a referenced secret or config map that does not exist as an ExportTlsReferenceError, other
// errors stay as they are.
func exportTlsReadError(err error) error {
	if apierrors.IsNotFound(err) {
		return &ExportTlsReferenceError{err: err}
	}
	return err
}

func (m *OTelColResourceManager) createOrUpdateResource(
	ctx context.Context,
	desiredResource client.Object,
	logger logd.Logger,
) (bool, bool, error) {
	existingResource, err := resources.CreateEmptyReceiverFor(desiredResource)
	if err != nil {
		return false, false, err
	}
	err = m.Get(ctx, client.ObjectKeyFromObject(desiredResource), existingResource)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return false, false, err
		}
		err = m.createResource(ctx, desiredResource, logger)
		if err != nil {
			return false, false, err
		}
		return true, false, nil
	}

	// The update can be rejected with a conflict, particularly right after the resources have been created, while the
	// API server and the built-in controllers are still writing status onto them.
	hasChanged, err := resources.UpdateWithRetryOnConflict(
		ctx,
		m.Client,
		desiredResource,
		func(existingResource client.Object, desiredResource client.Object) (bool, error) {
			return m.updateResource(ctx, existingResource, desiredResource, logger)
		},
	)
	if err != nil {
		return false, false, err
	}
	return false, hasChanged, nil
}

func (m *OTelColResourceManager) createResource(
	ctx context.Context,
	desiredResource client.Object,
	logger logd.Logger,
) error {
	if err := patch.DefaultAnnotator.SetLastAppliedAnnotation(desiredResource); err != nil {
		return err
	}
	err := m.Create(ctx, desiredResource)
	if err != nil {
		return err
	}
	logger.Info(fmt.Sprintf(
		"created resource %s/%s",
		desiredResource.GetNamespace(),
		desiredResource.GetName(),
	))
	return nil
}

func (m *OTelColResourceManager) updateResource(
	ctx context.Context,
	existingResource client.Object,
	desiredResource client.Object,
	logger logd.Logger,
) (bool, error) {
	// This will change the collector daemonset and collector deployment one more time after it has been created
	// initially, by setting their own UID as an environment variable in all containers. Obviously, this cannot be done
	// when creating the daemonset/deployment. The next reconcile cycle after creating the resources will set the UID
	// environment variable, and modifying the containers will automatically restart them.
	m.amendDeploymentAndDaemonSetWithSelfReferenceUIDs(existingResource, desiredResource)

	desiredResourceForComparison := desiredResource.DeepCopyObject().(client.Object)
	resources.AdoptGkeAutopilotResourceAdjustments(existingResource, desiredResourceForComparison, logger)
	patchResult, err := patch.DefaultPatchMaker.Calculate(
		existingResource,
		desiredResourceForComparison,
		patch.IgnoreField("kind"),
		patch.IgnoreField("apiVersion"),
	)
	if err != nil {
		return false, err
	}
	hasChanged := !patchResult.IsEmpty() && !isKnownIrrelevantPatch(desiredResource, patchResult)
	if !hasChanged {
		return false, nil
	}

	if err = patch.DefaultAnnotator.SetLastAppliedAnnotation(desiredResource); err != nil {
		return false, err
	}
	resources.PreserveKubectlRestartedAtAnnotation(existingResource, desiredResource, logger)

	// Carry over the resource version of the live object. Most resource kinds accept an unconditional update (an
	// update without a resource version), but some - PodDisruptionBudget among them - reject it with
	// "metadata.resourceVersion: Invalid value: 0: must be specified for an update". Setting it also turns the update
	// into an optimistic-concurrency-checked one, so a concurrent modification results in a conflict and a retry
	// instead of silently overwriting the other change.
	desiredResource.SetResourceVersion(existingResource.GetResourceVersion())

	err = m.Update(ctx, desiredResource)
	if err != nil {
		return false, err
	}

	logger.Debug(fmt.Sprintf(
		"resource %s/%s was out of sync and has been reconciled",
		desiredResource.GetNamespace(),
		desiredResource.GetName(),
	),
		"patch",
		util.RedactSensitiveEnvVarsInPatch(patchResult.Patch),
	)

	return hasChanged, nil
}

func isKnownIrrelevantPatch(desiredResource client.Object, patchResult *patch.PatchResult) bool {
	if slices.Contains(knownIrrelevantPatches, string(patchResult.Patch)) {
		return true
	}
	if _, isPodDisruptionBudget := desiredResource.(*policyv1.PodDisruptionBudget); isPodDisruptionBudget {
		return isPodDisruptionBudgetSelectorOnlyPatch(patchResult.Patch)
	}
	return false
}

// isPodDisruptionBudgetSelectorOnlyPatch reports whether a patch for a PodDisruptionBudget consists of nothing but
// its spec.selector. PodDisruptionBudgetSpec.Selector is declared with +patchStrategy=replace (k8s.io/api, policy/v1),
// so the strategic merge patch always carries the selector in full, even when the live object and the desired object
// are identical. Without this check the operator would consider the pod disruption budget out of sync on every
// single reconcile.
func isPodDisruptionBudgetSelectorOnlyPatch(rawPatch []byte) bool {
	var parsedPatch map[string]any
	if err := json.Unmarshal(rawPatch, &parsedPatch); err != nil {
		return false
	}
	if len(parsedPatch) != 1 {
		return false
	}
	spec, isMap := parsedPatch["spec"].(map[string]any)
	if !isMap || len(spec) != 1 {
		return false
	}
	_, hasSelector := spec["selector"]
	return hasSelector
}

func (m *OTelColResourceManager) amendDeploymentAndDaemonSetWithSelfReferenceUIDs(
	existingResource client.Object,
	desiredResource client.Object,
) {
	name := desiredResource.GetName()
	uid := existingResource.GetUID()
	if name == DaemonSetName(m.collectorConfig.NamePrefix) {
		daemonset := desiredResource.(*appsv1.DaemonSet)
		addSelfReferenceUidToAllContainers(&daemonset.Spec.Template.Spec.Containers, "K8S_DAEMONSET_UID", uid)
	} else if name == DeploymentName(m.collectorConfig.NamePrefix) ||
		name == SignalControlCollectorDeploymentName(m.collectorConfig.NamePrefix) {
		deployment := desiredResource.(*appsv1.Deployment)
		addSelfReferenceUidToAllContainers(&deployment.Spec.Template.Spec.Containers, "K8S_DEPLOYMENT_UID", uid)
	}
}

func addSelfReferenceUidToAllContainers(containers *[]corev1.Container, envVarName string, uid types.UID) {
	for i, container := range *containers {
		selfReferenceUidIsAlreadyPresent := slices.ContainsFunc(
			container.Env, func(envVar corev1.EnvVar) bool {
				return envVar.Name == envVarName
			},
		)
		if !selfReferenceUidIsAlreadyPresent {
			container.Env = append(
				container.Env, corev1.EnvVar{
					Name:  envVarName,
					Value: string(uid),
				},
			)
			(*containers)[i] = container
		}
	}
}

func (m *OTelColResourceManager) DeleteResources(
	ctx context.Context,
	extraConfig util.ExtraConfig,
	logger logd.Logger,
) (bool, error) {
	logger.Info(
		fmt.Sprintf(
			"Deleting the OpenTelemetry collector Kubernetes resources in the Dash0 operator namespace %s (if any exist).",
			m.collectorConfig.OperatorNamespace,
		),
	)
	// Log the GOMEMLIMIT inversions of the removed collectors again once they are redeployed.
	m.resetReports()

	config := &oTelColConfig{
		OperatorNamespace: m.collectorConfig.OperatorNamespace,
		NamePrefix:        m.collectorConfig.NamePrefix,
		// For deleting the resources, we do not need the actual export settings; we only use assembleDesiredState to
		// collect the kinds and names of all resources that need to be deleted.
		SendBatchSize:               m.collectorConfig.SendBatchSize,
		SendBatchMaxSize:            m.collectorConfig.SendBatchMaxSize,
		SendingQueueSizeMiB:         m.collectorConfig.SendingQueueSizeMiB,
		FileLogMaxLogSizeBytes:      m.collectorConfig.FileLogMaxLogSizeBytes,
		SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{SelfMonitoringEnabled: false},
		// KubernetesInfrastructureMetricsCollectionEnabled=false would lead to not deleting the collector-deployment-
		// related resources, we always try to delete all collector resources (daemonset & deployment), no matter
		// whether both sets have been created earlier or not.
		KubernetesInfrastructureMetricsCollectionEnabled: true,
		K8sAttributesDisableReplicasetInformer:           m.collectorConfig.K8sAttributesDisableReplicasetInformer,
		K8sAttributesDisableJobInformer:                  m.collectorConfig.K8sAttributesDisableJobInformer,
		K8sAttributesWaitForMetadata:                     m.collectorConfig.K8sAttributesWaitForMetadata,
		K8sAttributesWaitForMetadataTimeout:              m.collectorConfig.K8sAttributesWaitForMetadataTimeout,
		UseHostMetricsReceiver:                           !m.collectorConfig.IsDocker,                                 // irrelevant for deletion
		DisableHostPorts:                                 m.collectorConfig.DisableHostPorts,                          // irrelevant for deletion
		OtlpGrpcHostPort:                                 ResolveOtlpGrpcHostPort(m.collectorConfig.OtlpGrpcHostPort), // irrelevant for deletion
		OtlpHttpHostPort:                                 ResolveOtlpHttpHostPort(m.collectorConfig.OtlpHttpHostPort), // irrelevant for deletion
		Images:                                           dummyImagesForDeletion,
		IsIPv6Cluster:                                    m.collectorConfig.IsIPv6Cluster,
		IsGkeAutopilot:                                   m.collectorConfig.IsGkeAutopilot,
		IsOpenShift:                                      m.collectorConfig.IsOpenShift,
		DevelopmentMode:                                  m.collectorConfig.DevelopmentMode,
		DebugVerbosityDetailed:                           m.collectorConfig.DebugVerbosityDetailed,
		EnableProfExtension:                              m.collectorConfig.EnableProfExtension,
		CompressConfigMap:                                m.collectorConfig.CompressConfigMap,
	}
	if extraConfig.CollectorFilelogOffsetStorageVolume != nil {
		config.OffsetStorageVolume = extraConfig.CollectorFilelogOffsetStorageVolume
	}
	desiredResources, err := assembleDesiredStateForDelete(config, extraConfig)
	if err != nil {
		return false, err
	}
	var allErrors []error
	resourcesHaveBeenDeleted := false
	for _, wrapper := range desiredResources {
		desiredResource := wrapper.object
		err = m.Delete(ctx, desiredResource)
		if err != nil {
			if apierrors.IsNotFound(err) {
				// A resource that we want to delete didn't exist in the first place, we can ignore this silently.
			} else {
				allErrors = append(allErrors, err)
			}
		} else {
			resourcesHaveBeenDeleted = true
			logger.Info(
				fmt.Sprintf(
					"deleted resource %s/%s",
					desiredResource.GetNamespace(),
					desiredResource.GetName(),
				),
			)
		}
	}
	if len(allErrors) > 0 {
		return resourcesHaveBeenDeleted, errors.Join(allErrors...)
	}
	return resourcesHaveBeenDeleted, nil
}

func (m *OTelColResourceManager) deleteResourcesThatAreNoLongerDesired(
	ctx context.Context,
	config oTelColConfig,
	extraConfig util.ExtraConfig,
	desiredState []clientObject,
	logger logd.Logger,
) error {
	// override actual config settings with settings that will produce all possible resources
	config.KubernetesInfrastructureMetricsCollectionEnabled = true

	allPossibleResources, err := assembleDesiredStateForDelete(&config, extraConfig)
	if err != nil {
		return err
	}
	var allErrors []error
	for _, possibleResource := range allPossibleResources {
		isDesired := false
		for _, desiredResource := range desiredState {
			// We could also compare the type meta information (group, version, kind) of desiredResource and
			// possibleResources here, to make sure we match objects correctly. Unfortunately the Client.Create call we
			// execute in createResource for some reason resets the TypeMeta of the desiredResource to zero values
			// (empty strings for group, version, and kind), so instead we match by name only. This works because we
			// use unique names for all resources.
			if desiredResource.object.GetName() == possibleResource.object.GetName() {
				isDesired = true
				break
			}
		}
		if !isDesired {
			err = m.Delete(ctx, possibleResource.object)
			if err != nil {
				if apierrors.IsNotFound(err) {
					// expected, ignore silently
				} else {
					allErrors = append(allErrors, err)
				}
			} else {
				logger.Info(fmt.Sprintf(
					"deleted resource %s/%s",
					possibleResource.object.GetNamespace(),
					possibleResource.object.GetName(),
				))
			}
		}
	}

	if len(allErrors) > 0 {
		return errors.Join(allErrors...)
	}
	return nil
}

func (m *OTelColResourceManager) deleteObsoleteResourcesFromPreviousOperatorVersions(
	ctx context.Context,
	namespace string,
	logger logd.Logger,
) error {
	if m.obsoleteResourcesHaveBeenDeleted.Load() {
		return nil
	}
	obsoleteResources := compileObsoleteResources(
		namespace,
		m.collectorConfig.NamePrefix,
	)
	var allErrors []error
	for _, obsoleteResource := range obsoleteResources {
		err := m.Delete(ctx, obsoleteResource)
		if err != nil {
			if apierrors.IsNotFound(err) {
				// expected, ignore silently
			} else {
				allErrors = append(allErrors, err)
			}
		} else {
			logger.Info(fmt.Sprintf(
				"deleted obsolete resource %s/%s",
				obsoleteResource.GetNamespace(),
				obsoleteResource.GetName(),
			))
		}
	}
	if len(allErrors) > 0 {
		return errors.Join(allErrors...)
	}

	m.obsoleteResourcesHaveBeenDeleted.Store(true)
	return nil
}

func (m *OTelColResourceManager) determineKubeletstatsReceiverEndpoint(
	kubernetesInfrastructureMetricsCollectionEnabled bool,
	probeKubeletStatsEndpointFn endpointProbeFn,
	logger logd.Logger,
) util.KubeletStatsReceiverConfig {
	if !kubernetesInfrastructureMetricsCollectionEnabled {
		// No need to probe for the kubeletstats endpoint if metric collection is disabled. Not caching the
		// KubeletStatsReceiverConfig for this case (and removing any potentially cached entry) makes sure that switching
		// from kubernetesInfrastructureMetricsCollection.enabled=true to false and vice versa works correctly.
		logger.Info(
			"Kubernetes infrastructure metrics collection is disabled, skipping kubeletstats receiver endpoint lookup.")
		m.kubeletStatsReceiverConfig.Store(nil)
		return util.KubeletStatsReceiverConfig{Enabled: false}
	}

	if cached := m.kubeletStatsReceiverConfig.Load(); cached != nil {
		return *cached
	}

	if !m.collectorConfig.KubeletStatsAutoDetectEndpoint {
		// Endpoint auto-detection has been disabled via the Helm chart; use the explicitly provided configuration
		// instead of probing the node's kubelet.
		if m.collectorConfig.KubeletStatsReceiverConfig == nil ||
			m.collectorConfig.KubeletStatsReceiverConfig.Endpoint == "" {
			// This case does not actually occur, due to Helm level validations: the Helm chart guarantees that a
			// configuration with a non-empty endpoint has been provided if auto-detection is disabled (see the
			// validation in the deployment.yaml template).
			logger.ErrorTelemetryCollectionIssue(
				fmt.Errorf("no valid explicit kubeletstats receiver configuration provided"),
				"Auto-detection of the kubeletstats receiver endpoint is disabled, but no valid explicit configuration "+
					"has been provided, the endpoint is missing. The kubeletstats receiver will be disabled. Some "+
					"Kubernetes infrastructure metrics will be missing.",
			)
			kubeletStatsReceiverConfig := util.KubeletStatsReceiverConfig{Enabled: false}
			m.kubeletStatsReceiverConfig.Store(&kubeletStatsReceiverConfig)
			return kubeletStatsReceiverConfig
		}

		kubeletStatsReceiverConfig := *m.collectorConfig.KubeletStatsReceiverConfig
		kubeletStatsReceiverConfig.Enabled = true
		logger.Info(fmt.Sprintf(
			"Auto-detection of the kubeletstats receiver endpoint is disabled, using the configuration provided via "+
				"the Helm chart: endpoint %s (auth_type: %s, insecure_skip_verify: %t).",
			kubeletStatsReceiverConfig.Endpoint,
			kubeletStatsReceiverConfig.AuthType,
			kubeletStatsReceiverConfig.InsecureSkipVerify,
		))
		m.kubeletStatsReceiverConfig.Store(&kubeletStatsReceiverConfig)
		return kubeletStatsReceiverConfig
	}

	kubeletStatsReceiverConfig, ok := probeKubeletStatsEndpointFn(m.collectorConfig, logger)
	if !ok {
		logger.ErrorTelemetryCollectionIssue(
			fmt.Errorf("cannot determine viable endpoint for kubeletstats receiver endpoint, see above"),
			"The operator ran out of options when trying to find a viable kubeletstats receiver endpoint. The "+
				"kubeletstats receiver will be disabled. Some Kubernetes infrastructure metrics will be missing.",
		)
	}

	// Cache the KubeletStatsReceiverConfig, we do not execute the probeKubeletStatsEndpoint probe on every collector
	// reconcile.
	m.kubeletStatsReceiverConfig.Store(&kubeletStatsReceiverConfig)
	return kubeletStatsReceiverConfig
}

// reportGoMemLimitInversions logs the GOMEMLIMIT inversions of the deployed collectors (see
// util.GoMemLimitInversionReporter), but only on the replica that is the leader: other replicas also render the
// collector resources after an extra config change. A skipped report is made up for once the replica has become
// leader, see ConsumeSkippedReports.
func (m *OTelColResourceManager) reportGoMemLimitInversions(
	sources util.GoMemLimitInversionSources,
	logger logd.Logger,
) {
	m.reportMutex.Lock()
	defer m.reportMutex.Unlock()
	if !m.leaderElectionAware.IsLeader() {
		if util.HasCollectorGoMemLimitInversions(sources) {
			m.reportsHaveBeenSkipped = true
		}
		return
	}
	m.goMemLimitInversionReporter.Report(sources, logger)
}

// deployedCollectors returns the main collectors that the desired state contains.
func deployedCollectors(desiredState []clientObject, namePrefix string) util.DeployedCollectors {
	var deployed util.DeployedCollectors
	for _, wrapper := range desiredState {
		switch object := wrapper.object.(type) {
		case *appsv1.DaemonSet:
			if object.Name == DaemonSetName(namePrefix) {
				deployed.DaemonSetCollector = true
			}
		case *appsv1.Deployment:
			switch object.Name {
			case DeploymentName(namePrefix):
				deployed.DeploymentCollector = true
			case SignalControlCollectorDeploymentName(namePrefix):
				deployed.SignalControlCollector = true
			}
		}
	}
	return deployed
}

// ConsumeSkippedReports reports whether warnings about GOMEMLIMIT inversions have been skipped since the last call,
// because this replica was not the leader at that time.
func (m *OTelColResourceManager) ConsumeSkippedReports() bool {
	m.reportMutex.Lock()
	defer m.reportMutex.Unlock()
	reportsHaveBeenSkipped := m.reportsHaveBeenSkipped
	m.reportsHaveBeenSkipped = false
	return reportsHaveBeenSkipped
}

// resetReports makes the next report log all GOMEMLIMIT inversions again.
func (m *OTelColResourceManager) resetReports() {
	m.reportMutex.Lock()
	defer m.reportMutex.Unlock()
	m.goMemLimitInversionReporter.Reset()
}

// globalFilter returns the cluster-wide filters of the operator configuration resource, or nil if it has none.
func globalFilter(operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration) *dash0common.Filter {
	filter := operatorConfigurationResource.Spec.Filter
	if filter == nil || !filter.HasAnyFilters() {
		return nil
	}
	return filter
}

// globalNormalizedTransform returns the cluster-wide transformations of the operator configuration resource in their
// normalized form, or nil if it has none. The normalized form is written by the operator configuration mutating
// webhook.
func globalNormalizedTransform(
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
) *dash0common.NormalizedTransformSpec {
	transform := operatorConfigurationResource.Spec.NormalizedTransformSpec
	if transform == nil || !transform.HasAnyStatements() {
		return nil
	}
	return transform
}

// ReservoirEphemeralStorageRequest returns the ephemeral-storage request that the operator derives for the disk-backed
// trace reservoir of the given resource; it is added to the SignalControl collector container unless the container has
// an explicit ephemeral-storage request other than 0. Returns false if the resource does not use a disk-backed reservoir.
func ReservoirEphemeralStorageRequest(signalControlResource *dash0v1alpha1.Dash0SignalControl) (resource.Quantity, bool) {
	spec := signalControlResource.Spec
	reservoir := spec.Sampling.Reservoir
	if !pointers.ReadBoolPointerWithDefault(spec.Enabled, true) ||
		!pointers.ReadBoolPointerWithDefault(spec.Sampling.Enabled, true) ||
		reservoir == nil || reservoir.Type == nil || *reservoir.Type != dash0v1alpha1.ReservoirTypeDisk {
		return resource.Quantity{}, false
	}
	return reservoirDerivedStorage(reservoirMaxDiskBytes(reservoir)), true
}

// reservoirMaxDiskBytes returns maxDiskBytes of the trace reservoir (reservoirDefaultMaxDiskBytes if unset), raised to
// reservoirMaxDiskBytesFloor.
func reservoirMaxDiskBytes(reservoir *dash0v1alpha1.ReservoirConfig) int64 {
	if reservoir.MaxDiskBytes == nil {
		return reservoirDefaultMaxDiskBytes
	}
	return max(reservoir.MaxDiskBytes.Value(), reservoirMaxDiskBytesFloor)
}

func signalControlConfigFromResource(
	resource *dash0v1alpha1.Dash0SignalControl,
	operatorConfig *dash0v1alpha1.Dash0OperatorConfiguration,
	operatorNamespace string,
	namePrefix string,
	logger logd.Logger,
) SignalControlConfig {
	if resource == nil {
		return SignalControlConfig{Enabled: false}
	}
	if !pointers.ReadBoolPointerWithDefault(resource.Spec.Enabled, true) {
		logger.Info("SignalControl is explicitly disabled via the Dash0SignalControl resource.")
		return SignalControlConfig{Enabled: false}
	}

	edgeProxyEnabled := pointers.ReadBoolPointerWithDefault(resource.Spec.EdgeProxy.Enabled, true)
	samplingEnabled := pointers.ReadBoolPointerWithDefault(resource.Spec.Sampling.Enabled, true)
	var samplingFallbackSampleRatio string
	if r := resource.Spec.Sampling.FallbackSampleRatio; r != nil {
		samplingFallbackSampleRatio = *r
	}
	samplingDebug := pointers.ReadBoolPointerWithDefault(resource.Spec.Sampling.Debug, false)
	samplingEnableBatching := pointers.ReadBoolPointerWithDefault(resource.Spec.Sampling.EnableBatching, false)
	samplingReservoirType := string(dash0v1alpha1.ReservoirTypeSerializedMemory)
	samplingReservoirMaxDiskBytes := reservoirDefaultMaxDiskBytes
	// Left at 0 when unset so that no max_memory_bytes is rendered and the processor's own default (100Mi)
	// applies for the memory/serialized_memory reservoir types.
	var samplingReservoirMaxMemoryBytes int64
	samplingReservoirMetricLevel := string(dash0v1alpha1.ReservoirMetricLevelBasic)
	var samplingReservoirBufferDuration string
	if r := resource.Spec.Sampling.Reservoir; r != nil {
		if r.Type != nil && *r.Type != "" {
			samplingReservoirType = string(*r.Type)
		}
		if r.MaxDiskBytes != nil && r.MaxDiskBytes.Value() < reservoirMaxDiskBytesFloor && samplingEnabled {
			logger.WarnTelemetryCollectionIssue(fmt.Sprintf("The configured trace reservoir maxDiskBytes "+
				"(%d bytes) is below the minimum of %d bytes; the minimum is used instead.",
				r.MaxDiskBytes.Value(), reservoirMaxDiskBytesFloor))
		}
		samplingReservoirMaxDiskBytes = reservoirMaxDiskBytes(r)
		if r.MaxMemoryBytes != nil {
			samplingReservoirMaxMemoryBytes = r.MaxMemoryBytes.Value()
		}
		if d := r.BufferDuration; d != nil && d.Duration > 0 {
			samplingReservoirBufferDuration = d.Duration.String()
		}
		if r.MetricLevel != nil && *r.MetricLevel != "" {
			samplingReservoirMetricLevel = string(*r.MetricLevel)
		}
	}
	signalToMetricsEnabled := pointers.ReadBoolPointerWithDefault(resource.Spec.SignalToMetrics.Enabled, true)
	signalToMetricsFlushInterval := durationStringOrEmpty(resource.Spec.SignalToMetrics.FlushInterval)
	signalToMetricsCacheExpiration := durationStringOrEmpty(resource.Spec.SignalToMetrics.CacheExpiration)
	spamFilterEnabled := pointers.ReadBoolPointerWithDefault(resource.Spec.SpamFilter.Enabled, true)
	spamFilterCacheExpiration := durationStringOrEmpty(resource.Spec.SpamFilter.CacheExpiration)
	spamFilterAllowNoSettingsExt := pointers.ReadBoolPointerWithDefault(resource.Spec.SpamFilter.AllowNoSettingsExt, false)
	transformEnabled := pointers.ReadBoolPointerWithDefault(resource.Spec.Transform.Enabled, true)

	logEnrichmentEnabled := pointers.ReadBoolPointerWithDefault(resource.Spec.LogEnrichment.Enabled, false)
	logPatternRefreshInterval := durationStringOrEmpty(resource.Spec.LogEnrichment.PatternRefreshInterval)
	logParserCacheExpiration := durationStringOrEmpty(resource.Spec.LogEnrichment.ParserCacheExpiration)
	logGroupingCacheExpiration := durationStringOrEmpty(resource.Spec.LogEnrichment.GroupingCacheExpiration)

	cardholderDataRedactionEnabled :=
		pointers.ReadBoolPointerWithDefault(resource.Spec.Redaction.CardholderData.Enabled, false)

	loadReportingEnabled := pointers.ReadBoolPointerWithDefault(resource.Spec.LoadReporting.Enabled, false)
	var loadReportingTargetItemsPerSecond int32
	if resource.Spec.LoadReporting.TargetItemsPerSecond != nil {
		loadReportingTargetItemsPerSecond = *resource.Spec.LoadReporting.TargetItemsPerSecond
	}
	if loadReportingEnabled && loadReportingTargetItemsPerSecond <= 0 {
		logger.Info("Load reporting is enabled in the SignalControl resource but targetItemsPerSecond is not set, " +
			"so the SignalControl collector does not report its load.")
		loadReportingEnabled = false
	}
	loadReportingOutOfBandEnabled :=
		pointers.ReadBoolPointerWithDefault(resource.Spec.LoadReporting.OutOfBand.Enabled, false)

	operationPreferSpanName := pointers.ReadBoolPointerWithDefault(resource.Spec.OperationProcessor.PreferSpanName, false)
	var operationCardinalityRules []SignalControlCardinalityRule
	for _, rule := range resource.Spec.OperationProcessor.CardinalityRules {
		matchers := make([]SignalControlOperationMatcher, 0, len(rule.OperationMatchers))
		for _, matcher := range rule.OperationMatchers {
			matchers = append(matchers, SignalControlOperationMatcher{
				Regex:        matcher.Regex,
				Replacements: matcher.Replacements,
				QuickFilter:  matcher.QuickFilter,
				Literal:      pointers.ReadBoolPointerWithDefault(matcher.Literal, false),
			})
		}
		operationCardinalityRules = append(operationCardinalityRules, SignalControlCardinalityRule{
			Id:                rule.Id,
			SourceAttribute:   rule.SourceAttribute,
			QuickFilter:       rule.QuickFilter,
			OperationMatchers: matchers,
		})
	}

	derivedEndpoint, derivedApiEndpoint, dataset, dash0ExportIndex := deriveDash0EndpointsAndDataset(operatorConfig)
	hasDash0Export := derivedEndpoint != "" || derivedApiEndpoint != ""
	endpoint := derivedEndpoint
	apiEndpoint := derivedApiEndpoint
	if resource.Spec.Sampling.DecisionMakerEndpoint != "" {
		endpoint = resource.Spec.Sampling.DecisionMakerEndpoint
	}
	if resource.Spec.ControlPlaneApiEndpoint != "" {
		apiEndpoint = deriveEdgeSettingsApiEndpoint(resource.Spec.ControlPlaneApiEndpoint)
	}
	if !hasDash0Export {
		logger.WarnTelemetryCollectionIssue("No Dash0 export is configured in the operator configuration resource. The " +
			"sampling processor and Edge Proxy will not have an authorization token for the Decision Maker. " +
			"Configure a Dash0 export with an auth token in the operator configuration resource.")
	}
	insecure := false
	if edgeProxyEnabled {
		endpoint = fmt.Sprintf("%s-edge-proxy.%s.svc.cluster.local:8011", namePrefix, operatorNamespace)
		insecure = true
	}

	if endpoint == "" && apiEndpoint == "" {
		logger.Info("SignalControl is enabled but no Decision Maker or Dash0 API endpoints could be " +
			"derived from the operator configuration resource (and no explicit overrides are set). Signal " +
			"Control will remain disabled in the collector config until a valid operator configuration with a " +
			"Dash0 export is available.")
		return SignalControlConfig{Enabled: false}
	}

	return SignalControlConfig{
		Enabled:                            true,
		SamplingEnabled:                    samplingEnabled,
		SamplingFallbackSampleRatio:        samplingFallbackSampleRatio,
		SamplingDebug:                      samplingDebug,
		SamplingEnableBatching:             samplingEnableBatching,
		SamplingReservoirType:              samplingReservoirType,
		SamplingReservoirMaxDiskBytes:      samplingReservoirMaxDiskBytes,
		SamplingReservoirMaxMemoryBytes:    samplingReservoirMaxMemoryBytes,
		SamplingReservoirMetricLevel:       samplingReservoirMetricLevel,
		SamplingReservoirBufferDuration:    samplingReservoirBufferDuration,
		SignalToMetricsEnabled:             signalToMetricsEnabled,
		SignalToMetricsMaxTimeSeries:       resource.Spec.SignalToMetrics.MaxTimeSeries,
		SignalToMetricsFlushInterval:       signalToMetricsFlushInterval,
		SignalToMetricsCacheExpiration:     signalToMetricsCacheExpiration,
		RedMetricsMaxTimeSeries:            resource.Spec.RedMetrics.MaxTimeSeries,
		RedMetricsAdditionalSpanAttributes: resource.Spec.RedMetrics.AdditionalSpanAttributes,
		SpamFilterEnabled:                  spamFilterEnabled,
		SpamFilterCacheExpiration:          spamFilterCacheExpiration,
		SpamFilterAllowNoSettingsExt:       spamFilterAllowNoSettingsExt,
		TransformEnabled:                   transformEnabled,
		LogEnrichmentEnabled:               logEnrichmentEnabled,
		LogPatternRefreshInterval:          logPatternRefreshInterval,
		LogParserCacheExpiration:           logParserCacheExpiration,
		LogGroupingCacheExpiration:         logGroupingCacheExpiration,
		CardholderDataRedactionEnabled:     cardholderDataRedactionEnabled,
		LoadReportingEnabled:               loadReportingEnabled,
		LoadReportingTargetItemsPerSecond:  loadReportingTargetItemsPerSecond,
		LoadReportingOutOfBandEnabled:      loadReportingOutOfBandEnabled,
		OperationPreferSpanName:            operationPreferSpanName,
		OperationCardinalityRules:          operationCardinalityRules,
		Endpoint:                           endpoint,
		ApiEndpoint:                        apiEndpoint,
		AuthEnvVar:                         authEnvVarNameDefaultIndexed(dash0ExportIndex),
		Dataset:                            dataset,
		Insecure:                           insecure,
		EdgeProxyEnabled:                   edgeProxyEnabled,
		EdgeProxyName:                      namePrefix + "-edge-proxy",
		RuleSelection:                      signalControlRuleSelection(resource.Spec.RuleSelection),
	}
}

func signalControlRuleSelection(ruleSelection *dash0v1alpha1.RuleSelectionConfig) *SignalControlRuleSelection {
	if ruleSelection == nil {
		return nil
	}
	result := &SignalControlRuleSelection{
		SignalControlRuleSelectionCondition: signalControlRuleSelectionCondition(ruleSelection.RuleSelection),
	}
	if ruleSelection.Overrides == nil {
		return result
	}
	for _, override := range []struct {
		key       string
		selection *dash0v1alpha1.RuleSelection
	}{
		{"filter_rules", ruleSelection.Overrides.FilterRules},
		{"signal_to_metrics_rules", ruleSelection.Overrides.SignalToMetricsRules},
		{"transformation_rules", ruleSelection.Overrides.TransformationRules},
	} {
		if override.selection != nil {
			result.Overrides = append(result.Overrides, SignalControlRuleSelectionOverride{
				Key:                                 override.key,
				SignalControlRuleSelectionCondition: signalControlRuleSelectionCondition(*override.selection),
			})
		}
	}
	return result
}

func signalControlRuleSelectionCondition(selection dash0v1alpha1.RuleSelection) SignalControlRuleSelectionCondition {
	condition := SignalControlRuleSelectionCondition{}
	for _, group := range selection.MatchAny {
		condition.MatchAny = append(condition.MatchAny, group.All)
	}
	if selection.IncludeRulesWithoutLabels != nil {
		condition.IncludeRulesWithoutLabels = strconv.FormatBool(*selection.IncludeRulesWithoutLabels)
	}
	return condition
}

// deriveDash0EndpointsAndDataset returns the Decision Maker endpoint, the edge settings API endpoint (see
// util.Dash0ApiEndpointForExport), the dataset and the index of the first Dash0 export in the operator configuration
// resource. The index is the position in the export list, which is also what the auth token
// environment variable name is derived from (see authEnvVarNameDefaultIndexed), so it must not be assumed to be zero:
// the first Dash0 export can be preceded by generic gRPC/HTTP exports.
func deriveDash0EndpointsAndDataset(operatorConfig *dash0v1alpha1.Dash0OperatorConfiguration) (string, string, string, int) {
	if operatorConfig == nil {
		return "", "", util.DatasetDefault, 0
	}
	exports := operatorConfig.EffectiveExports()
	for i, export := range exports {
		if export.Dash0 != nil {
			dmEndpoint := util.DeriveDecisionMakerEndpoint(export.Dash0.Endpoint)
			apiEndpoint := util.Dash0ApiEndpointForExport(export.Dash0)
			dataset := export.Dash0.Dataset
			if dataset == "" {
				dataset = util.DatasetDefault
			}
			return dmEndpoint, apiEndpoint, dataset, i
		}
	}
	return "", "", util.DatasetDefault, 0
}

// deriveEdgeSettingsApiEndpoint returns the endpoint the dash0settingsonedgeextension queries for edge settings
// (it appends /api/edge/settings). Edge settings are served by the region-bound Dash0 public API, so the endpoint
// is the given Dash0 API endpoint as-is (e.g. https://api.eu-central-1.aws.dash0.com); only a trailing slash is
// trimmed so the extension's path join does not produce a double slash.
func deriveEdgeSettingsApiEndpoint(apiEndpoint string) string {
	return strings.TrimSuffix(apiEndpoint, "/")
}
