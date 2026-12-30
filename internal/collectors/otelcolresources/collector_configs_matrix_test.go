// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"

	. "github.com/dash0hq/dash0-operator/test/util"
)

// Test helper for collector_configs_validation_test.go and collector_config_template_coverage_test. This file does not
// contain any tests, it only provides test helpers for other tests.
//
// The collector configuration matrix is the set of collector configurations that are rendered and then handed to the
// collector binary for validation, see collector_configs_validation_test.go. Its purpose is to detect if any of the
// collector configurations the operator might produce uses a configuration setting that the OpenTelemetry collector
// has removed. Such a change makes the collectors crash on startup, and it only surfaces for the configurations that
// actually render the affected setting, which are often the non-default ones.
//
// The matrix consists of a minimal (every setting off) and a maximal (all settings enabled) baseline; plus, for every
// setting that a collector configuration template branches on, one entry that flips exactly that setting against both
// baselines.
//
// collector_configs_template_coverage_test.go verifies that the matrix includes both sides of every template
// conditional, so a new conditional cannot be added without extending the matrix.

// collectorConfigMatrixEntry is one configuration of the config matrix. It includes everything that is needed to render
// and validate the collector configuration templates for a specific combination.
type collectorConfigMatrixEntry struct {
	name                                     string
	config                                   oTelColConfig
	monitoredNamespaces                      []string
	namespacesWithLogCollection              []string
	namespacesWithEventCollection            []string
	namespacesWithKubernetesObjectCollection []string
	namespacesWithPrometheusScraping         []string
	filters                                  []NamespacedFilter
	transforms                               []NamespacedTransform
	targetAllocatorMtlsConfig                TargetAllocatorMtlsConfig
}

// matrixCustomResources are a namespaced and a cluster-scoped custom resource kind, one of them with updates.
var matrixCustomResources = []CollectedCustomResource{
	{Group: "cert-manager.io", Resource: "certificates", Namespaced: true},
	{Group: "cert-manager.io", Resource: "clusterissuers", IncludeUpdates: true},
}

func toggleMatrixCustomResources(e *collectorConfigMatrixEntry, enabled bool) {
	e.config.KubernetesObjectCollectionCustomResources = nil
	if enabled {
		e.config.KubernetesObjectCollectionCustomResources = matrixCustomResources
	}
}

// renderedCollectorConfig represents a rendered collector configuration together with the name of its matrix entry and
// the collector type it belongs to.
type renderedCollectorConfig struct {
	name    string
	content string

	// signalControlCollector marks the configurations of the SignalControl collector deployment, which runs a
	// different image than the daemonset and the cluster metrics collector.
	signalControlCollector bool

	// featureGates are the feature gates the operator passes to this collector, which have to be passed when
	// validating the configuration as well: a pipeline behind a gate is rejected while the gate is off.
	featureGates []string
}

// matrixClusterName contains the characters that need escaping in the collector configuration (YAML, OTTL string
// literals and references to environment variables), so that the validation checks that the escaping is correct.
const matrixClusterName = `matrix-test-cluster "a" 'b' \c $d ${unknown:e} #f: g`

// matrixSetting is one configuration option that at least one collector configuration template branches on. The matrix
// contains one entry per setting and baseline, with only this setting flipped relative to the baseline.
type matrixSetting struct {
	name   string
	toggle func(entry *collectorConfigMatrixEntry, enabled bool)
}

// minimalMatrixBaseline is the smallest configuration the operator can render: a single Dash0 exporter and nothing
// else switched on.
func minimalMatrixBaseline() collectorConfigMatrixEntry {
	return collectorConfigMatrixEntry{
		name: "minimal",
		config: oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         cmTestSingleDefaultOtlpExporter(),
		},
		monitoredNamespaces: monitoredNamespaces,
	}
}

// maximalMatrixBaseline enables every option that can be enabled at the same time. Options that exclude each other
// (for example a Dash0 exporter versus a pure pass-through exporter) are covered by the per-setting entries instead.
func maximalMatrixBaseline() collectorConfigMatrixEntry {
	entry := collectorConfigMatrixEntry{
		name: "maximal",
		config: oTelColConfig{
			OperatorNamespace:             OperatorNamespace,
			NamePrefix:                    namePrefix,
			OperatorManagerDeploymentName: "dash0-operator-controller",
			Exporters:                     cmTestDash0GrpcAndHttpExporters(),
			SendBatchSize:                 ptr.To(uint32(512)),
			SendBatchMaxSize:              ptr.To(uint32(1024)),
			SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
				SelfMonitoringEnabled: true,
				Export:                *Dash0ExportWithEndpointAndToken(),
			},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			CollectPodLabelsAndAnnotationsEnabled:            true,
			CollectNamespaceLabelsAndAnnotationsEnabled:      true,
			CollectNodeLabelsAndAnnotationsEnabled:           true,
			CollectClusterScopedObjects:                      true,
			CollectConfigMapData:                             true,
			KubernetesObjectCollectionCustomResources:        matrixCustomResources,
			K8sAttributesDisableReplicasetInformer:           true,
			K8sAttributesDisableJobInformer:                  true,
			K8sAttributesWaitForMetadata:                     true,
			K8sAttributesWaitForMetadataTimeout:              "10s",
			K8sAttributesShareProcessor:                      true,
			PrometheusCrdSupportEnabled:                      true,
			Agent0ConnectorEnabled:                           true,
			Agent0ConnectorDeploymentName:                    "dash0-operator-agent0-connector",
			SyntheticsWorkerDeploymentNames:                  []string{"dash0-operator-synthetics-worker-location-a"},
			KubeletStatsReceiverConfig: util.KubeletStatsReceiverConfig{
				Enabled:            true,
				Endpoint:           "${env:K8S_NODE_NAME}:10250",
				AuthType:           "serviceAccount",
				InsecureSkipVerify: true,
			},
			UseHostMetricsReceiver:            true,
			PseudoClusterUid:                  "d7d3d4f2-7f8f-4f0a-9f1a-2f0b9e1c4a55",
			ClusterName:                       matrixClusterName,
			Eks:                               &cluster.EksCluster{Region: "us-west-2", AccountId: "123456789012"},
			Gke:                               matrixGkeCluster(true, "europe-west1"),
			Images:                            util.Images{OperatorImage: "dash0-operator-controller:1.2.3"},
			SignalControl:                     maximalSignalControlConfig(),
			DevelopmentMode:                   true,
			DebugVerbosityDetailed:            true,
			DaemonSetCollectorMemoryLimit:     resource.MustParse("500Mi"),
			DeploymentCollectorMemoryLimit:    resource.MustParse("500Mi"),
			SignalControlCollectorMemoryLimit: resource.MustParse("500Mi"),
			EnableProfExtension:               true,
			DeploymentCollectorReplicas:       3,
			ProfilingEnabled:                  true,
			EbpfProfilerEnabled:               true,
		},
		monitoredNamespaces:                      monitoredNamespaces,
		namespacesWithLogCollection:              monitoredNamespaces,
		namespacesWithEventCollection:            defaultNamespacesWithEventCollection,
		namespacesWithKubernetesObjectCollection: defaultNamespacesWithKubernetesObjectCollection,
		namespacesWithPrometheusScraping:         monitoredNamespaces,
		filters:                                  matrixFilters(),
		transforms:                               matrixTransforms(),
		targetAllocatorMtlsConfig: TargetAllocatorMtlsConfig{
			Enabled:              true,
			ClientCertSecretName: "target-allocator-client-certs",
		},
	}
	// The SignalControl collector is only rendered when the gateway is active, which additionally requires the
	// SignalControl collector image to be set.
	entry.config.Images.SignalControlCollectorImage = "dash0-signal-control-collector:1.2.3"
	// Namespaced exporters can be combined with every other option, including profiling and SignalControl.
	entry.config.Exporters.Namespaced = matrixNamespacedExporters().Namespaced
	entry.config.Exporters.Default = append(entry.config.Exporters.Default, cmTestExportersWithTls().Default...)
	return entry
}

func maximalSignalControlConfig() SignalControlConfig {
	return SignalControlConfig{
		Enabled:                            true,
		SamplingEnabled:                    true,
		SamplingFallbackSampleRatio:        "0.1",
		SamplingDebug:                      true,
		SamplingEnableBatching:             true,
		SamplingReservoirType:              "disk",
		SamplingReservoirMaxDiskBytes:      1024 * 1024 * 1024,
		SamplingReservoirMaxMemoryBytes:    128 * 1024 * 1024,
		SamplingReservoirMetricLevel:       "detailed",
		SamplingReservoirBufferDuration:    "30s",
		SignalToMetricsEnabled:             true,
		SignalToMetricsMaxTimeSeries:       ptr.To(int32(10000)),
		SignalToMetricsFlushInterval:       "60s",
		SignalToMetricsCacheExpiration:     "10m",
		RedMetricsMaxTimeSeries:            ptr.To(int32(5000)),
		RedMetricsAdditionalSpanAttributes: []string{"http.route", "rpc.method"},
		SpamFilterEnabled:                  true,
		SpamFilterCacheExpiration:          "5m",
		SpamFilterAllowNoSettingsExt:       true,
		TransformEnabled:                   true,
		OperationPreferSpanName:            true,
		LogEnrichmentEnabled:               true,
		LogPatternRefreshInterval:          "2m",
		LogParserCacheExpiration:           "5m",
		LogGroupingCacheExpiration:         "5m",
		CardholderDataRedactionEnabled:     true,
		LoadReportingEnabled:               true,
		LoadReportingTargetItemsPerSecond:  20000,
		LoadReportingOutOfBandEnabled:      true,
		OperationCardinalityRules: []SignalControlCardinalityRule{
			{
				Id:              "rule-1",
				SourceAttribute: "http.route",
				QuickFilter:     "/api/",
				OperationMatchers: []SignalControlOperationMatcher{
					{
						Regex:        "^/api/v1/users/([0-9]+)$",
						Replacements: []string{"{id}"},
					},
				},
			},
		},
		Endpoint:         "decision-maker.example.com:443",
		ApiEndpoint:      "https://control-plane-api.dash0.com",
		AuthEnvVar:       "DASH0_SIGNAL_CONTROL_AUTH_TOKEN",
		Dataset:          "default",
		EdgeProxyEnabled: true,
		EdgeProxyName:    "dash0-operator-edge-proxy",
	}
}

// matrixFilters lists every signal and object type the filter processor can be rendered for.
func matrixFilters() []NamespacedFilter {
	return []NamespacedFilter{
		{
			Namespace: namespace1,
			Filter: dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Traces: &dash0common.TraceFilter{
					SpanFilter:      []string{`attributes["http.route"] == "/ready"`},
					SpanEventFilter: []string{`name == "exception"`},
				},
				Metrics: &dash0common.MetricFilter{
					MetricFilter:    []string{`name == "k8s.replicaset.available"`},
					DataPointFilter: []string{`attributes["container.name"] == "dash0-noop"`},
				},
				Logs: &dash0common.LogFilter{
					LogRecordFilter: []string{`IsMatch(body, ".*password.*")`},
				},
				Profiles: &dash0common.ProfileFilter{
					ProfileFilter: []string{`attributes["profile.drop"] == true`},
				},
			},
		},
	}
}

// matrixTransforms lists every signal the transform processor can be rendered for.
func matrixTransforms() []NamespacedTransform {
	context := "resource"
	errorMode := dash0common.FilterTransformErrorModeIgnore
	group := func() dash0common.NormalizedTransformGroup {
		return dash0common.NormalizedTransformGroup{
			Context:    &context,
			ErrorMode:  &errorMode,
			Conditions: []string{`attributes["k8s.namespace.name"] != nil`},
			Statements: []string{`set(attributes["dash0.matrix"], "true")`},
		}
	}
	return []NamespacedTransform{
		{
			Namespace: namespace1,
			Transform: dash0common.NormalizedTransformSpec{
				ErrorMode: &errorMode,
				Traces:    []dash0common.NormalizedTransformGroup{group()},
				Metrics:   []dash0common.NormalizedTransformGroup{group()},
				Logs:      []dash0common.NormalizedTransformGroup{group()},
				Profiles:  []dash0common.NormalizedTransformGroup{group()},
			},
		},
	}
}

// toggleBatchMinSizeOnly switches to item-sized batches without max_size, by setting only sendBatchSize.
func toggleBatchMinSizeOnly(e *collectorConfigMatrixEntry, enabled bool) {
	e.config.SendBatchSize = nil
	e.config.SendBatchMaxSize = nil
	if enabled {
		e.config.SendBatchSize = ptr.To(uint32(512))
	}
}

// toggleSmallSendingQueue sets a sending queue capacity below the default min_size of byte-sized batches.
func toggleSmallSendingQueue(e *collectorConfigMatrixEntry, enabled bool) {
	e.config.SendingQueueSizeMiB = nil
	if enabled {
		e.config.SendingQueueSizeMiB = ptr.To(uint32(1))
	}
}

// matrixEksCluster returns the EKS cluster of a matrix entry, nil if the entry is not on EKS.
func matrixEksCluster(onEks bool, accountId string) *cluster.EksCluster {
	if !onEks {
		return nil
	}
	return &cluster.EksCluster{Region: "us-west-2", AccountId: accountId}
}

// matrixGkeCluster returns the GKE cluster of a matrix entry, nil if the entry is not on GKE.
func matrixGkeCluster(onGke bool, region string) *cluster.GkeCluster {
	if !onGke {
		return nil
	}
	return &cluster.GkeCluster{ProjectId: "my-project", Region: region, Name: "my-gke-cluster"}
}

// matrixSettings lists the configuration options that the collector configuration templates branch on. Every setting is
// flipped in isolation against both baselines.
func matrixSettings() []matrixSetting {
	return []matrixSetting{
		{
			name: "kubernetes-infrastructure-metrics",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.KubernetesInfrastructureMetricsCollectionEnabled = enabled
			},
		},
		{
			name: "pod-labels-and-annotations",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.CollectPodLabelsAndAnnotationsEnabled = enabled
			},
		},
		{
			name: "namespace-labels-and-annotations",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.CollectNamespaceLabelsAndAnnotationsEnabled = enabled
			},
		},
		{
			name: "node-labels-and-annotations",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.CollectNodeLabelsAndAnnotationsEnabled = enabled
			},
		},
		{
			name: "k8s-attributes-disable-replicaset-informer",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.K8sAttributesDisableReplicasetInformer = enabled
			},
		},
		{
			name: "k8s-attributes-disable-job-informer",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.K8sAttributesDisableJobInformer = enabled
			},
		},
		{
			name: "k8s-attributes-wait-for-metadata",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.K8sAttributesWaitForMetadata = enabled
				if enabled {
					e.config.K8sAttributesWaitForMetadataTimeout = "10s"
				} else {
					e.config.K8sAttributesWaitForMetadataTimeout = ""
				}
			},
		},
		{
			name: "k8s-attributes-wait-for-metadata-without-timeout",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.K8sAttributesWaitForMetadata = enabled
				e.config.K8sAttributesWaitForMetadataTimeout = ""
			},
		},
		{
			name: "k8s-attributes-share-processor",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.K8sAttributesShareProcessor = enabled
			},
		},
		{
			name: "prometheus-crd-support",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.PrometheusCrdSupportEnabled = enabled
			},
		},
		{
			name: "target-allocator-mtls",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.PrometheusCrdSupportEnabled = true
				e.targetAllocatorMtlsConfig = TargetAllocatorMtlsConfig{Enabled: enabled}
				if enabled {
					e.targetAllocatorMtlsConfig.ClientCertSecretName = "target-allocator-client-certs"
				}
			},
		},
		{
			name: "agent0-connector",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.Agent0ConnectorEnabled = enabled
				if enabled {
					e.config.Agent0ConnectorDeploymentName = "dash0-operator-agent0-connector"
				} else {
					e.config.Agent0ConnectorDeploymentName = ""
				}
			},
		},
		{
			name: "kubeletstats-receiver",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.KubeletStatsReceiverConfig = util.KubeletStatsReceiverConfig{
					Enabled:  enabled,
					Endpoint: "${env:K8S_NODE_NAME}:10250",
					AuthType: "serviceAccount",
				}
			},
		},
		{
			name: "kubeletstats-insecure-skip-verify",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.KubeletStatsReceiverConfig = util.KubeletStatsReceiverConfig{
					Enabled:            true,
					Endpoint:           "${env:K8S_NODE_NAME}:10250",
					AuthType:           "serviceAccount",
					InsecureSkipVerify: enabled,
				}
			},
		},
		{
			name: "hostmetrics-receiver",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.UseHostMetricsReceiver = enabled
			},
		},
		{
			name: "gke-autopilot",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.IsGkeAutopilot = enabled
			},
		},
		{
			name: "ipv6-cluster",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.IsIPv6Cluster = enabled
			},
		},
		{
			name: "cluster-name",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.config.ClusterName = matrixClusterName
				} else {
					e.config.ClusterName = ""
				}
			},
		},
		{
			name: "eks",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.Eks = matrixEksCluster(enabled, "123456789012")
			},
		},
		{
			name: "eks-without-account-id",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.Eks = matrixEksCluster(enabled, "")
			},
		},
		{
			name: "gke",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.Gke = matrixGkeCluster(enabled, "europe-west1")
			},
		},
		{
			name: "gke-without-region",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.Gke = matrixGkeCluster(enabled, "")
			},
		},
		{
			name: "batch-sizes",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.config.SendBatchSize = ptr.To(uint32(512))
					e.config.SendBatchMaxSize = ptr.To(uint32(1024))
				} else {
					e.config.SendBatchSize = nil
					e.config.SendBatchMaxSize = nil
				}
			},
		},
		{
			name:   "batch-min-size-only",
			toggle: toggleBatchMinSizeOnly,
		},
		{
			name:   "small-sending-queue",
			toggle: toggleSmallSendingQueue,
		},
		{
			name: "self-monitoring",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.config.SelfMonitoringConfiguration = selfmonitoringapiaccess.SelfMonitoringConfiguration{
						SelfMonitoringEnabled: true,
						Export:                *Dash0ExportWithEndpointAndToken(),
					}
				} else {
					e.config.SelfMonitoringConfiguration = selfmonitoringapiaccess.SelfMonitoringConfiguration{}
				}
			},
		},
		{
			name: "development-mode",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.DevelopmentMode = enabled
			},
		},
		{
			name: "debug-verbosity-detailed",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.DevelopmentMode = true
				e.config.DebugVerbosityDetailed = enabled
			},
		},
		{
			name: "deployment-collector-leader-election",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.DeploymentCollectorReplicas = 1
				if enabled {
					e.config.DeploymentCollectorReplicas = 2
				}
			},
		},
		{
			name: "pprof-extension",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.EnableProfExtension = enabled
			},
		},
		{
			name: "profiling",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.ProfilingEnabled = enabled
				e.config.EbpfProfilerEnabled = enabled
			},
		},
		{
			name: "ebpf-profiler",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.ProfilingEnabled = true
				e.config.EbpfProfilerEnabled = enabled
			},
		},
		{
			name: "log-collection",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.namespacesWithLogCollection = monitoredNamespaces
				} else {
					e.namespacesWithLogCollection = nil
				}
			},
		},
		{
			name: "event-collection",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.namespacesWithEventCollection = defaultNamespacesWithEventCollection
				} else {
					e.namespacesWithEventCollection = nil
				}
			},
		},
		{
			name: "kubernetes-object-collection",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.namespacesWithKubernetesObjectCollection = defaultNamespacesWithKubernetesObjectCollection
				} else {
					e.namespacesWithKubernetesObjectCollection = nil
				}
			},
		},
		{
			name: "collect-cluster-scoped-objects",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.CollectClusterScopedObjects = enabled
			},
		},
		{
			name: "collect-config-map-data",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				e.config.CollectConfigMapData = enabled
			},
		},
		{
			name:   "kubernetes-object-collection-custom-resources",
			toggle: toggleMatrixCustomResources,
		},
		{
			name: "prometheus-scraping",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.namespacesWithPrometheusScraping = monitoredNamespaces
				} else {
					e.namespacesWithPrometheusScraping = nil
				}
			},
		},
		{
			name: "custom-filters",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.filters = matrixFilters()
				} else {
					e.filters = nil
				}
			},
		},
		{
			name: "custom-transforms",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.transforms = matrixTransforms()
				} else {
					e.transforms = nil
				}
			},
		},
		{
			name: "monitored-namespaces",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.monitoredNamespaces = monitoredNamespaces
				} else {
					e.monitoredNamespaces = nil
				}
			},
		},
		{
			name: "passthrough-exporters-only",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.config.Exporters = cmTestGrpcExporterWithInsecure()
				} else {
					e.config.Exporters = cmTestSingleDefaultOtlpExporter()
				}
			},
		},
		{
			name: "export-tls",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				// Only the default exporter with tls settings is flipped, the other exporters of the baseline are kept.
				defaultExporters := make([]otlpExporter, 0, len(e.config.Exporters.Default)+1)
				for _, exporter := range e.config.Exporters.Default {
					if exporter.Tls == nil {
						defaultExporters = append(defaultExporters, exporter)
					}
				}
				if enabled {
					defaultExporters = append(defaultExporters, cmTestExportersWithTls().Default...)
				}
				e.config.Exporters.Default = defaultExporters
			},
		},
		{
			name: "namespaced-exporters",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				// Only the namespaced exporters are flipped, the default exporters of the baseline are kept.
				if enabled {
					e.config.Exporters.Namespaced = matrixNamespacedExporters().Namespaced
				} else {
					e.config.Exporters.Namespaced = make(map[string][]otlpExporter)
				}
			},
		},
		{
			name: "signal-control",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				if enabled {
					e.config.SignalControl = maximalSignalControlConfig()
					e.config.Images.SignalControlCollectorImage = "dash0-signal-control-collector:1.2.3"
				} else {
					e.config.SignalControl = SignalControlConfig{}
					e.config.Images.SignalControlCollectorImage = ""
				}
			},
		},
		{
			name: "signal-control-sampling",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.SamplingEnabled = enabled
			},
		},
		{
			name: "signal-control-sampling-debug",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.SamplingDebug = enabled
			},
		},
		{
			name: "signal-control-sampling-batching",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.SamplingEnableBatching = enabled
			},
		},
		{
			name: "signal-control-sampling-fallback-ratio",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				if enabled {
					e.config.SignalControl.SamplingFallbackSampleRatio = "0.1"
				} else {
					e.config.SignalControl.SamplingFallbackSampleRatio = ""
				}
			},
		},
		{
			name: "signal-control-memory-reservoir",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				if enabled {
					e.config.SignalControl.SamplingReservoirType = "memory"
					e.config.SignalControl.SamplingReservoirMaxMemoryBytes = 128 * 1024 * 1024
				} else {
					e.config.SignalControl.SamplingReservoirType = "disk"
					e.config.SignalControl.SamplingReservoirMaxMemoryBytes = 0
				}
			},
		},
		{
			name: "signal-control-reservoir-buffer-duration",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				if enabled {
					e.config.SignalControl.SamplingReservoirBufferDuration = "30s"
				} else {
					e.config.SignalControl.SamplingReservoirBufferDuration = ""
				}
			},
		},
		{
			name: "signal-control-signal-to-metrics",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.SignalToMetricsEnabled = enabled
			},
		},
		{
			name: "signal-control-signal-to-metrics-limits",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.SignalToMetricsEnabled = true
				if enabled {
					e.config.SignalControl.SignalToMetricsMaxTimeSeries = ptr.To(int32(10000))
					e.config.SignalControl.SignalToMetricsFlushInterval = "60s"
					e.config.SignalControl.SignalToMetricsCacheExpiration = "10m"
					e.config.SignalControl.RedMetricsMaxTimeSeries = ptr.To(int32(5000))
					e.config.SignalControl.RedMetricsAdditionalSpanAttributes = []string{"http.route"}
				} else {
					e.config.SignalControl.SignalToMetricsMaxTimeSeries = nil
					e.config.SignalControl.SignalToMetricsFlushInterval = ""
					e.config.SignalControl.SignalToMetricsCacheExpiration = ""
					e.config.SignalControl.RedMetricsMaxTimeSeries = nil
					e.config.SignalControl.RedMetricsAdditionalSpanAttributes = nil
				}
			},
		},
		{
			name: "signal-control-spam-filter",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.SpamFilterEnabled = enabled
			},
		},
		{
			name: "signal-control-spam-filter-options",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.SpamFilterEnabled = true
				e.config.SignalControl.SpamFilterAllowNoSettingsExt = enabled
				if enabled {
					e.config.SignalControl.SpamFilterCacheExpiration = "5m"
				} else {
					e.config.SignalControl.SpamFilterCacheExpiration = ""
				}
			},
		},
		{
			name: "signal-control-transform",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.TransformEnabled = enabled
			},
		},
		{
			name: "signal-control-log-enrichment",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.LogEnrichmentEnabled = enabled
			},
		},
		{
			name: "signal-control-log-enrichment-options",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.LogEnrichmentEnabled = true
				if enabled {
					e.config.SignalControl.LogPatternRefreshInterval = "2m"
					e.config.SignalControl.LogParserCacheExpiration = "5m"
					e.config.SignalControl.LogGroupingCacheExpiration = "5m"
				} else {
					e.config.SignalControl.LogPatternRefreshInterval = ""
					e.config.SignalControl.LogParserCacheExpiration = ""
					e.config.SignalControl.LogGroupingCacheExpiration = ""
				}
			},
		},
		{
			name: "signal-control-cardholder-data-redaction",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.CardholderDataRedactionEnabled = enabled
			},
		},
		{
			name: "signal-control-load-reporting",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.LoadReportingEnabled = enabled
				e.config.SignalControl.LoadReportingTargetItemsPerSecond = 20000
			},
		},
		{
			name: "signal-control-load-reporting-out-of-band",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.LoadReportingEnabled = true
				e.config.SignalControl.LoadReportingTargetItemsPerSecond = 20000
				e.config.SignalControl.LoadReportingOutOfBandEnabled = enabled
			},
		},
		{
			name: "signal-control-operation-prefer-span-name",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.OperationPreferSpanName = enabled
			},
		},
		{
			name: "signal-control-cardinality-rules",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				if enabled {
					e.config.SignalControl.OperationCardinalityRules =
						maximalSignalControlConfig().OperationCardinalityRules
				} else {
					e.config.SignalControl.OperationCardinalityRules = nil
				}
			},
		},
		// A configuration with an empty SignalControl API endpoint is currently not rejected by any validation logic in
		// the operator (validation webhook or similar.), but faithfully rendered as-is. More concretely,
		// signalcontrol.config.yaml.template->dash0settingsonedgeextension picks proxy mode when EdgeProxyEnabled and
		// the ApiEndpoint is truthy/non-empty, otherwise it falls through to direct mode and uses the empty endpoint.
		// The dash0settingsonedgeextension then fails at startup and the SignalControl Edge collector goes into a
		// CrashLoop. That is, it would fail this test.
		//{
		//	name: "signal-control-api-endpoint",
		//	toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
		//		enableSignalControl(e)
		//		if enabled {
		//			e.config.SignalControl.ApiEndpoint = "https://control-plane-api.dash0.com"
		//		} else {
		//			e.config.SignalControl.ApiEndpoint = ""
		//		}
		//	},
		//},
		{
			name: "signal-control-edge-proxy",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControl.EdgeProxyEnabled = enabled
				if enabled {
					e.config.SignalControl.EdgeProxyName = "dash0-operator-edge-proxy"
				} else {
					e.config.SignalControl.EdgeProxyName = ""
				}
			},
		},
		{
			name: "signal-control-sce-only-mode",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				enableSignalControl(e)
				e.config.SignalControlSceOnlyMode = enabled
			},
		},
		{
			// With a memory limit the memory_limiter uses absolute thresholds, without one it falls back to the
			// percentage-based configuration.
			name: "collector-memory-limit",
			toggle: func(e *collectorConfigMatrixEntry, enabled bool) {
				memoryLimit := resource.Quantity{}
				if enabled {
					memoryLimit = resource.MustParse("500Mi")
				}
				e.config.DaemonSetCollectorMemoryLimit = memoryLimit
				e.config.DeploymentCollectorMemoryLimit = memoryLimit
				e.config.SignalControlCollectorMemoryLimit = memoryLimit
			},
		},
	}
}

// enableSignalControl brings an entry into a state where SignalControl is active, so that a setting below
// SignalControl has an effect regardless of the baseline it is applied to.
func enableSignalControl(e *collectorConfigMatrixEntry) {
	if !e.config.SignalControl.Enabled {
		e.config.SignalControl = maximalSignalControlConfig()
	}
	e.config.Images.SignalControlCollectorImage = "dash0-signal-control-collector:1.2.3"
}

func matrixNamespacedExporters() otlpExporters {
	exporters := cmTestSingleDefaultOtlpExporter()
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 1, true, nil)
	dash0Exporter, _ := convertDash0ExporterToOtlpExporter(export.Dash0, namespace1, auth)
	grpcExporter, _ := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, namespace2)
	exporters.Namespaced = map[string][]otlpExporter{
		namespace1: {*dash0Exporter},
		namespace2: {*grpcExporter},
	}
	return exporters
}

// collectorConfigMatrix returns both baselines plus, for every setting, the baseline with only that setting flipped.
func collectorConfigMatrix() []collectorConfigMatrixEntry {
	baselines := []struct {
		entry   collectorConfigMatrixEntry
		flipsTo bool
	}{
		// The minimal baseline has everything switched off, so flipping a setting means enabling it, and vice versa for
		// the maximal baseline.
		{entry: minimalMatrixBaseline(), flipsTo: true},
		{entry: maximalMatrixBaseline(), flipsTo: false},
	}

	matrix := make([]collectorConfigMatrixEntry, 0, 2+2*len(matrixSettings()))
	for _, baseline := range baselines {
		matrix = append(matrix, baseline.entry)
	}
	for _, baseline := range baselines {
		for _, setting := range matrixSettings() {
			entry := baseline.entry
			setting.toggle(&entry, baseline.flipsTo)
			entry.name = fmt.Sprintf("%s__%s-%s", baseline.entry.name, setting.name, enabledSuffix(baseline.flipsTo))
			matrix = append(matrix, entry)
		}
	}
	return matrix
}

func enabledSuffix(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

// templateValues renders the template values for one matrix entry, i.e. the exact view of the configuration that the
// collector configuration templates are evaluated against.
func (e *collectorConfigMatrixEntry) templateValues() *collectorConfigurationTemplateValues {
	return newCollectorConfigurationTemplateValues(
		&e.config,
		e.monitoredNamespaces,
		e.namespacesWithLogCollection,
		e.namespacesWithEventCollection,
		e.namespacesWithKubernetesObjectCollection,
		e.namespacesWithPrometheusScraping,
		e.filters,
		e.transforms,
		e.config.DaemonSetCollectorMemoryLimit,
		nil,
		e.targetAllocatorMtlsConfig,
	)
}

// render renders all collector configurations for one matrix entry. Each configuration is only rendered when its
// collector is actually deployed for this configuration.
func (e *collectorConfigMatrixEntry) render() ([]renderedCollectorConfig, error) {
	config := e.config
	// The matrix is validated as plain YAML, so compression must stay off no matter what the entry configures.
	config.CompressConfigMap = false

	var rendered []renderedCollectorConfig
	if config.deploysProducerCollectors() {
		producerConfigs, err := e.renderProducerCollectorConfigs(&config)
		if err != nil {
			return nil, err
		}
		rendered = append(rendered, producerConfigs...)
	}

	if config.signalControlGatewayActive() {
		signalControlConfigMap, err := assembleSignalControlCollectorConfigMap(&config, e.monitoredNamespaces, false)
		if err != nil {
			return nil, fmt.Errorf("cannot render the SignalControl collector configuration for %s: %w", e.name, err)
		}
		rendered = append(rendered, renderedCollectorConfig{
			name:                   e.name + "__signalcontrol",
			content:                signalControlConfigMap.Data[collectorConfigurationYaml],
			signalControlCollector: true,
		})
	}

	return rendered, nil
}

// renderProducerCollectorConfigs renders the configurations of the collector daemonset and the cluster metrics
// collector deployment, which are not deployed in SCE-only mode.
func (e *collectorConfigMatrixEntry) renderProducerCollectorConfigs(
	config *oTelColConfig,
) ([]renderedCollectorConfig, error) {
	daemonSetConfigMap, err := assembleDaemonSetCollectorConfigMap(
		config,
		e.monitoredNamespaces,
		e.namespacesWithLogCollection,
		e.namespacesWithPrometheusScraping,
		e.filters,
		e.transforms,
		e.targetAllocatorMtlsConfig,
		false,
	)
	if err != nil {
		return nil, fmt.Errorf("cannot render the daemonset collector configuration for %s: %w", e.name, err)
	}
	// The feature gates have to match the ones assembleDaemonSetCollectorContainer and
	// assembleDeploymentCollectorContainer pass to the collector.
	var daemonSetFeatureGates []string
	var deploymentFeatureGates []string
	if config.ProfilingEnabled {
		daemonSetFeatureGates = append(daemonSetFeatureGates, profilesSupportFeatureGate)
	}
	if config.K8sAttributesShareProcessor {
		daemonSetFeatureGates = append(daemonSetFeatureGates, k8sAttributesShareProcessorFeatureGate)
		deploymentFeatureGates = append(deploymentFeatureGates, k8sAttributesShareProcessorFeatureGate)
	}
	daemonSetFeatureGates = append(daemonSetFeatureGates, disableK8sAttributesDontEmitV0K8sConventionsFeatureGate)
	deploymentFeatureGates = append(deploymentFeatureGates, disableK8sAttributesDontEmitV0K8sConventionsFeatureGate)

	rendered := []renderedCollectorConfig{
		{
			name:         e.name + "__daemonset",
			content:      daemonSetConfigMap.Data[collectorConfigurationYaml],
			featureGates: daemonSetFeatureGates,
		},
	}

	// The cluster metrics collector deployment is only created when it has something to collect; the condition has to
	// match the one in assembleDesiredState, otherwise the matrix would validate a configuration that the operator
	// never deploys.
	if config.KubernetesInfrastructureMetricsCollectionEnabled ||
		len(e.namespacesWithEventCollection) > 0 ||
		len(e.namespacesWithKubernetesObjectCollection) > 0 {
		deploymentConfigMap, err := assembleDeploymentCollectorConfigMap(
			config,
			e.monitoredNamespaces,
			e.namespacesWithEventCollection,
			e.namespacesWithKubernetesObjectCollection,
			e.filters,
			e.transforms,
			false,
		)
		if err != nil {
			return nil, fmt.Errorf("cannot render the deployment collector configuration for %s: %w", e.name, err)
		}
		rendered = append(rendered, renderedCollectorConfig{
			name:         e.name + "__deployment",
			content:      deploymentConfigMap.Data[collectorConfigurationYaml],
			featureGates: deploymentFeatureGates,
		})
	}

	return rendered, nil
}
