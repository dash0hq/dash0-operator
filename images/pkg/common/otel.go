// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package common // import "github.com/dash0hq/dash0-operator/images/pkg/common"

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"log"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelzap"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	otellog "go.opentelemetry.io/otel/log"
	lognoop "go.opentelemetry.io/otel/log/noop"
	otelmetric "go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"google.golang.org/grpc/credentials"

	"github.com/dash0hq/dash0-operator/images/pkg/nodeuid"
)

type OTelSdkConfig struct {
	Endpoint string
	Protocol string
	// Insecure disables TLS for gRPC endpoints without http:// or https:// scheme. For all other endpoints, the scheme
	// determines whether TLS is used.
	Insecure bool
	// InsecureSkipVerify skips the verification of the server certificate for endpoints that use TLS.
	InsecureSkipVerify bool
	// Tls holds the certificates for endpoints that use TLS, nil if the system's CA certificates are used and no client
	// certificate is sent.
	Tls *TlsCertificates

	ServiceName      string
	ServiceVersion   string
	PseudoClusterUid string
	ClusterName      string
	DeploymentUid    string
	DeploymentName   string
	ContainerName    string

	LogLevel string
	Headers  map[string]string
}

// TlsCertificates holds PEM-encoded certificates for a TLS connection. Empty fields are not used.
type TlsCertificates struct {
	// CaCertificate is used instead of the system's CA certificates to verify the server's certificate.
	CaCertificate string
	// ClientCertificate and ClientKey are sent to the server for mutual TLS, they are either both set or both empty.
	ClientCertificate string
	ClientKey         string
}

const (
	OperatorManagerServiceNamespace = "dash0-operator"

	ProtocolGrpc         = "grpc"
	ProtocolHttpProtobuf = "http/protobuf"
	ProtocolHttpJson     = "http/json"

	// nolint:lll
	// default OTLP signal paths, see
	// https://github.com/open-telemetry/opentelemetry-specification/blob/main/specification/protocol/exporter.md#endpoint-urls-for-otlphttp
	otlpLogsDefaultSignalPath    = "/v1/logs"
	otlpMetricsDefaultSignalPath = "/v1/metrics"

	// nodeUidWaitTimeout bounds how long assembling the resource waits for the node UID lookup that PrefetchNodeUid
	// started. That lookup normally finishes long before the OTel SDK is initialized, so this deadline only applies
	// when it has not, and the attribute is then left unset rather than delaying the SDK.
	nodeUidWaitTimeout = 5 * time.Second
)

var (
	meterProvider       otelmetric.MeterProvider
	loggerProvider      otellog.LoggerProvider
	shutdownFunctions   []func(ctx context.Context) error
	oTelSdkMutex        sync.Mutex
	endpointSchemeRegex = regexp.MustCompile(`^\w+://`)
)

func OTelSDKIsConfigured() bool {
	return os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != ""
}

// PrefetchNodeUid starts resolving the UID of the node this process runs on in the background, so that the
// k8s.node.uid resource attribute is already available when the OTel SDK is initialized.
//
// Call it once, as early in the process lifetime as possible. Reading the node UID requires a request to the
// Kubernetes API, and the OTel SDK of the operator manager is initialized (and re-initialized, whenever the operator
// configuration resource changes) while oTelSdkMutex is held, so doing the lookup there would block every concurrent
// caller for the duration of that request. Prefetching moves it off that path entirely.
func PrefetchNodeUid(ctx context.Context) {
	nodeuid.Prefetch(ctx, os.Getenv("K8S_NODE_NAME"))
}

func InitOTelSdkFromEnvVars(
	ctx context.Context,
	meterName string,
	containerName string,
) otelmetric.Meter {
	PrefetchNodeUid(ctx)

	// InitOTelSdkFromEnvVars is used in the configuration reloader, filelog offset sync and agent0-connector container.
	// The OTel SDK will either be started once at process startup or not. In contrast to InitOTelSdkWithConfig, it will
	// not be restarted, and the configuration is not modified from different threads. Hence, no thread safety is needed
	// here and oTelSdkMutex is not used.

	if OTelSDKIsConfigured() {

		protocol, protocolIsSet := os.LookupEnv("OTEL_EXPORTER_OTLP_PROTOCOL")
		if !protocolIsSet {
			// http/protobuf is the default transport protocol, see spec:
			// https://github.com/open-telemetry/opentelemetry-specification/blob/main/specification/protocol/exporter.md
			protocol = ProtocolHttpProtobuf
		}

		metricExporter := createMetricExporterFromProtocolEnvVar(ctx, protocol)
		logExporter := createLogExporterFromProtocolEnvVar(ctx, protocol)

		resourceAttributes := assembleResource(
			ctx,
			// serviceName and serviceVersion are read from OTEL_RESOURCE_ATTRIBUTES by the SDK
			"",
			"",
			// pseudoClusterUid will be read from env var
			"",
			// clusterName will be read from env var
			"",
			// deploymentUid will be read from env var
			"",
			// deploymentName will be read from env var
			"",
			containerName,
		)

		sdkMeterProvider := sdkmetric.NewMeterProvider(
			sdkmetric.WithResource(resourceAttributes),
			sdkmetric.WithReader(
				sdkmetric.NewPeriodicReader(
					metricExporter,
					sdkmetric.WithTimeout(10*time.Second),
					sdkmetric.WithInterval(30*time.Second),
				),
			),
		)
		sdkLoggerProvider := sdklog.NewLoggerProvider(
			sdklog.WithResource(resourceAttributes),
			sdklog.WithProcessor(
				sdklog.NewBatchProcessor(logExporter),
			),
		)

		meterProvider = sdkMeterProvider
		loggerProvider = sdkLoggerProvider
		shutdownFunctions = []func(ctx context.Context) error{
			sdkMeterProvider.Shutdown,
			sdkLoggerProvider.Shutdown,
		}
	} else {
		meterProvider = metricnoop.MeterProvider{}
		loggerProvider = lognoop.LoggerProvider{}
	}

	otel.SetMeterProvider(meterProvider)
	otel.SetLoggerProvider(loggerProvider)

	return meterProvider.Meter(meterName)
}

func createMetricExporterFromProtocolEnvVar(ctx context.Context, protocol string) sdkmetric.Exporter {
	var metricExporter sdkmetric.Exporter
	var err error
	switch protocol {
	case ProtocolGrpc:
		if metricExporter, err = otlpmetricgrpc.New(ctx); err != nil {
			log.Fatalf("Cannot create the OTLP gRPC metrics exporter: %v", err)
		}
	case ProtocolHttpProtobuf:
		if metricExporter, err = otlpmetrichttp.New(ctx); err != nil {
			log.Fatalf("Cannot create the OTLP HTTP metrics exporter: %v", err)
		}
	case ProtocolHttpJson:
		log.Fatalf("Cannot create the OTLP HTTP metrics exporter: the protocol 'http/json' is currently unsupported")
	default:
		log.Fatalf(
			"Unexpected OTLP protocol set as value of the 'OTEL_EXPORTER_OTLP_PROTOCOL' environment variable: %v",
			protocol,
		)
	}
	return metricExporter
}

func createLogExporterFromProtocolEnvVar(ctx context.Context, protocol string) sdklog.Exporter {
	var logExporter sdklog.Exporter
	var err error

	switch protocol {
	case ProtocolGrpc:
		if logExporter, err = otlploggrpc.New(ctx); err != nil {
			log.Fatalf("Cannot create the OTLP gRPC log exporter: %v", err)
		}
	case ProtocolHttpProtobuf:
		if logExporter, err = otlploghttp.New(ctx); err != nil {
			log.Fatalf("Cannot create the OTLP HTTP log exporter: %v", err)
		}
	case ProtocolHttpJson:
		log.Fatalf("Cannot create the OTLP HTTP log exporter: the protocol 'http/json' is currently unsupported")
	default:
		log.Fatalf(
			"Unexpected OTLP protocol set as value of the 'OTEL_EXPORTER_OTLP_PROTOCOL' environment variable: %v",
			protocol,
		)
	}
	return logExporter
}

// ExporterFactory creates the metric and log exporters used by InitOTelSdkWithConfig. The production code uses the
// default OTLP-based implementation (see NewDefaultExporterFactory). Tests can inject an alternative factory (e.g. a
// no-op exporter) to avoid network I/O and the blocking shutdown that happens when the actual OTLP gRPC exporters try
// (and fail) to flush telemetry to an unreachable test endpoint.
type ExporterFactory interface {
	CreateMetricExporter(ctx context.Context, oTelSdkConfig *OTelSdkConfig) sdkmetric.Exporter
	CreateLogExporter(ctx context.Context, oTelSdkConfig *OTelSdkConfig) sdklog.Exporter
}

type otlpExporterFactory struct{}

func (otlpExporterFactory) CreateMetricExporter(ctx context.Context, oTelSdkConfig *OTelSdkConfig) sdkmetric.Exporter {
	return createMetricExporterFromConfig(ctx, oTelSdkConfig)
}

func (otlpExporterFactory) CreateLogExporter(ctx context.Context, oTelSdkConfig *OTelSdkConfig) sdklog.Exporter {
	return createLogExporterFromConfig(ctx, oTelSdkConfig)
}

var defaultExporterFactory ExporterFactory = otlpExporterFactory{}

// NewDefaultExporterFactory returns the production ExporterFactory, which creates real OTLP gRPC/HTTP exporters from
// the given configuration.
func NewDefaultExporterFactory() ExporterFactory {
	return defaultExporterFactory
}

func InitOTelSdkWithConfig(
	ctx context.Context,
	meterName string,
	oTelSdkConfig *OTelSdkConfig,
	exporterFactory ExporterFactory,
) (*otelzap.Core, otelmetric.Meter) {
	// Prefetching the node UID before taking the lock keeps the request to the Kubernetes API off the critical
	// section. It is a no-op if the operator manager has started the prefetch at startup.
	PrefetchNodeUid(ctx)

	// InitOTelSdkWithConfig is used in the operator manager process. Depending on changes to the operator configuration
	// resource (in particular, spec.selfMonitoring.enabled and the export config), the OTel SDK might need to be
	// started, shut down, and restarted multiple times during the lifetime of the operator manager process. This can
	// potentially be triggered by different threads, thus we need thread safety here.
	oTelSdkMutex.Lock()
	defer func() {
		oTelSdkMutex.Unlock()
	}()

	if exporterFactory == nil {
		exporterFactory = defaultExporterFactory
	}

	if oTelSdkConfig.Endpoint != "" {
		// We currently ignore the log level from the config, setting a log level is cumbersome with OTel Go SDK.
		// Would need to be a new logger with the correct level.
		// otel.SetLogger(logger)

		metricExporter := exporterFactory.CreateMetricExporter(ctx, oTelSdkConfig)
		logExporter := exporterFactory.CreateLogExporter(ctx, oTelSdkConfig)

		resourceAttributes := assembleResource(
			ctx,
			oTelSdkConfig.ServiceName,
			oTelSdkConfig.ServiceVersion,
			oTelSdkConfig.PseudoClusterUid,
			oTelSdkConfig.ClusterName,
			oTelSdkConfig.DeploymentUid,
			oTelSdkConfig.DeploymentName,
			oTelSdkConfig.ContainerName,
		)

		sdkMeterProvider := sdkmetric.NewMeterProvider(
			sdkmetric.WithResource(resourceAttributes),
			sdkmetric.WithReader(
				sdkmetric.NewPeriodicReader(
					metricExporter,
					sdkmetric.WithTimeout(10*time.Second),
					sdkmetric.WithInterval(30*time.Second),
				),
			),
		)
		sdkLoggerProvider := sdklog.NewLoggerProvider(
			sdklog.WithResource(resourceAttributes),
			sdklog.WithProcessor(
				sdklog.NewBatchProcessor(logExporter),
			),
		)

		meterProvider = sdkMeterProvider
		loggerProvider = sdkLoggerProvider
		shutdownFunctions = []func(ctx context.Context) error{
			sdkMeterProvider.Shutdown,
			sdkLoggerProvider.Shutdown,
		}
	} else {
		meterProvider = metricnoop.MeterProvider{}
		loggerProvider = lognoop.LoggerProvider{}
	}

	otel.SetMeterProvider(meterProvider)
	otel.SetLoggerProvider(loggerProvider)
	otelZapBridge := otelzap.NewCore(
		"dash0-operator",
		otelzap.WithLoggerProvider(loggerProvider),
	)

	return otelZapBridge, meterProvider.Meter(meterName)
}

//nolint:dupl
func createMetricExporterFromConfig(ctx context.Context, oTelSdkConfig *OTelSdkConfig) sdkmetric.Exporter {
	var metricExporter sdkmetric.Exporter
	var err error

	protocol := oTelSdkConfig.Protocol
	if protocol == "" {
		// http/protobuf is the default transport protocol, see spec:
		// https://github.com/open-telemetry/opentelemetry-specification/blob/main/specification/protocol/exporter.md
		protocol = ProtocolHttpProtobuf
	}

	switch protocol {
	case ProtocolGrpc:
		var options []otlpmetricgrpc.Option
		if hasHttpOrHttpsScheme(oTelSdkConfig.Endpoint) {
			log.Printf("Using a gRPC export for self-monitoring metrics (via WithEndpointURL): %s \n", oTelSdkConfig.Endpoint)
			options = []otlpmetricgrpc.Option{otlpmetricgrpc.WithEndpointURL(oTelSdkConfig.Endpoint)}
		} else {
			// WithEndpoint passes the endpoint to gRPC unchanged, so gRPC targets like dns://dns-server/host:port work.
			log.Printf("Using a gRPC export for self-monitoring metrics (via WithEndpoint): %s\n", oTelSdkConfig.Endpoint)
			options = []otlpmetricgrpc.Option{otlpmetricgrpc.WithEndpoint(oTelSdkConfig.Endpoint)}
			if oTelSdkConfig.Insecure {
				options = append(options, otlpmetricgrpc.WithInsecure())
			}
		}
		if tlsConfig := tlsClientConfig(oTelSdkConfig, "metrics"); tlsConfig != nil {
			options = append(options, otlpmetricgrpc.WithTLSCredentials(credentials.NewTLS(tlsConfig)))
		}
		if len(oTelSdkConfig.Headers) > 0 {
			options = append(options, otlpmetricgrpc.WithHeaders(oTelSdkConfig.Headers))
		}
		if metricExporter, err = otlpmetricgrpc.New(ctx, options...); err != nil {
			log.Printf("Cannot create the OTLP gRPC metrics exporter: %v\n", err)
		}
	case ProtocolHttpProtobuf:
		var options []otlpmetrichttp.Option
		if EndpointHasScheme(oTelSdkConfig.Endpoint) {
			// If there is an explicit scheme, we need to use WithEndpointURL (instead of WithEndpoint), otherwise the scheme
			// will be ignored.

			fullUrl, err := appendSignalSpecificPath(oTelSdkConfig.Endpoint, otlpMetricsDefaultSignalPath)
			if err != nil {
				return nil
			}
			log.Printf("Using an HTTP export for self-monitoring metrics (via WithEndpointURL): %s \n", fullUrl)
			options = []otlpmetrichttp.Option{otlpmetrichttp.WithEndpointURL(fullUrl)}
		} else {
			log.Printf("Using an HTTP export for self-monitoring metrics (via WithEndpoint): %s\n", oTelSdkConfig.Endpoint)
			options = []otlpmetrichttp.Option{otlpmetrichttp.WithEndpoint(oTelSdkConfig.Endpoint)}
		}
		if tlsConfig := tlsClientConfig(oTelSdkConfig, "metrics"); tlsConfig != nil {
			options = append(options, otlpmetrichttp.WithTLSClientConfig(tlsConfig))
		}
		if len(oTelSdkConfig.Headers) > 0 {
			options = append(options, otlpmetrichttp.WithHeaders(oTelSdkConfig.Headers))
		}
		if metricExporter, err = otlpmetrichttp.New(ctx, options...); err != nil {
			log.Printf("Cannot create the OTLP HTTP metrics exporter: %v\n", err)
		}
	case ProtocolHttpJson:
		log.Printf("Cannot create the OTLP HTTP metrics exporter: the protocol 'http/json' is currently unsupported\n")
	default:
		log.Printf("Unexpected OTLP protocol for metrics exporter: %v\n", protocol)
	}
	return metricExporter
}

//nolint:dupl
func createLogExporterFromConfig(ctx context.Context, oTelSdkConfig *OTelSdkConfig) sdklog.Exporter {
	var logExporter sdklog.Exporter
	var err error

	protocol := oTelSdkConfig.Protocol
	if protocol == "" {
		// http/protobuf is the default transport protocol, see spec:
		// https://github.com/open-telemetry/opentelemetry-specification/blob/main/specification/protocol/exporter.md
		protocol = ProtocolHttpProtobuf
	}

	switch protocol {
	case ProtocolGrpc:
		var options []otlploggrpc.Option
		if hasHttpOrHttpsScheme(oTelSdkConfig.Endpoint) {
			log.Printf("Using a gRPC export for logs self-monitoring (via WithEndpointURL): %s \n", oTelSdkConfig.Endpoint)
			options = []otlploggrpc.Option{otlploggrpc.WithEndpointURL(oTelSdkConfig.Endpoint)}
		} else {
			// WithEndpoint passes the endpoint to gRPC unchanged, so gRPC targets like dns://dns-server/host:port work.
			log.Printf("Using a gRPC export for logs self-monitoring (via WithEndpoint): %s\n", oTelSdkConfig.Endpoint)
			options = []otlploggrpc.Option{otlploggrpc.WithEndpoint(oTelSdkConfig.Endpoint)}
			if oTelSdkConfig.Insecure {
				options = append(options, otlploggrpc.WithInsecure())
			}
		}
		if tlsConfig := tlsClientConfig(oTelSdkConfig, "logs"); tlsConfig != nil {
			options = append(options, otlploggrpc.WithTLSCredentials(credentials.NewTLS(tlsConfig)))
		}
		if len(oTelSdkConfig.Headers) > 0 {
			options = append(options, otlploggrpc.WithHeaders(oTelSdkConfig.Headers))
		}
		if logExporter, err = otlploggrpc.New(ctx, options...); err != nil {
			log.Printf("Cannot create the OTLP gRPC logs exporter: %v\n", err)
		}
	case ProtocolHttpProtobuf:
		var options []otlploghttp.Option
		if EndpointHasScheme(oTelSdkConfig.Endpoint) {
			// If there is an explicit scheme, we need to use WithEndpointURL (instead of WithEndpoint), otherwise the scheme
			// will be ignored.

			fullUrl, err := appendSignalSpecificPath(oTelSdkConfig.Endpoint, otlpLogsDefaultSignalPath)
			if err != nil {
				return nil
			}
			log.Printf("Using an HTTP export for logs self-monitoring (via WithEndpointURL): %s \n", fullUrl)
			options = []otlploghttp.Option{otlploghttp.WithEndpointURL(fullUrl)}
		} else {
			log.Printf("Using an HTTP export for logs self-monitoring (via WithEndpoint): %s\n", oTelSdkConfig.Endpoint)
			options = []otlploghttp.Option{otlploghttp.WithEndpoint(oTelSdkConfig.Endpoint)}
		}
		if tlsConfig := tlsClientConfig(oTelSdkConfig, "logs"); tlsConfig != nil {
			options = append(options, otlploghttp.WithTLSClientConfig(tlsConfig))
		}
		if len(oTelSdkConfig.Headers) > 0 {
			options = append(options, otlploghttp.WithHeaders(oTelSdkConfig.Headers))
		}
		if logExporter, err = otlploghttp.New(ctx, options...); err != nil {
			log.Printf("Cannot create the OTLP HTTP logs exporter: %v\n", err)
		}
	case ProtocolHttpJson:
		log.Printf("Cannot create the OTLP HTTP logs exporter: the protocol 'http/json' is currently unsupported\n")
	default:
		log.Printf("Unexpected OTLP protocol for logs exporter: %v\n", protocol)
	}
	return logExporter
}

// assembleResource sets the service.* attributes only when they are passed explicitly. Containers using
// InitOTelSdkFromEnvVars get them via OTEL_RESOURCE_ATTRIBUTES, which the SDK merges with lower precedence than this
// resource, so setting them here would shadow those.
func assembleResource(
	ctx context.Context,
	serviceName,
	serviceVersion,
	pseudoClusterUid string,
	clusterName string,
	deploymentUid string,
	deploymentName string,
	containerName string,
) *resource.Resource {
	var attributes []attribute.KeyValue

	if serviceName != "" {
		attributes = append(
			attributes,
			semconv.ServiceNamespace(OperatorManagerServiceNamespace),
			semconv.ServiceName(serviceName),
		)
	}
	if serviceVersion != "" {
		attributes = append(attributes, semconv.ServiceVersion(serviceVersion))
	}

	if pseudoClusterUid != "" {
		attributes = append(attributes, semconv.K8SClusterUID(pseudoClusterUid))
	} else if pseudoClusterUidFromEnvVar := os.Getenv("K8S_CLUSTER_UID"); pseudoClusterUidFromEnvVar != "" {
		attributes = append(attributes, semconv.K8SClusterUID(pseudoClusterUidFromEnvVar))
	}
	if clusterName != "" {
		attributes = append(attributes, semconv.K8SClusterName(clusterName))
	} else if clusterNameFromEnvVar := os.Getenv("K8S_CLUSTER_NAME"); clusterNameFromEnvVar != "" {
		attributes = append(attributes, semconv.K8SClusterName(clusterNameFromEnvVar))
	}

	if nodeName := os.Getenv("K8S_NODE_NAME"); nodeName != "" {
		attributes = append(attributes, semconv.K8SNodeName(nodeName))
		// The node UID, unlike the node name, is not available via the downward API and has to be read from the
		// Kubernetes API. PrefetchNodeUid starts that lookup in the background, so this only collects the result and
		// gives up quickly if it is not available yet, rather than holding oTelSdkMutex for the duration of a request.
		if nodeUid := nodeuid.GetNodeUid(nodeUidWaitTimeout); nodeUid != "" {
			attributes = append(attributes, semconv.K8SNodeUID(nodeUid))
		}
	}

	if namespace := os.Getenv("DASH0_OPERATOR_NAMESPACE"); namespace != "" {
		attributes = append(attributes, semconv.K8SNamespaceName(namespace))
	}

	if daemonSetUid := os.Getenv("K8S_DAEMONSET_UID"); daemonSetUid != "" {
		attributes = append(attributes, semconv.K8SDaemonSetUID(daemonSetUid))
	}
	if daemonSetName := os.Getenv("K8S_DAEMONSET_NAME"); daemonSetName != "" {
		attributes = append(attributes, semconv.K8SDaemonSetName(daemonSetName))
	}
	if deploymentUid != "" {
		attributes = append(attributes, semconv.K8SDeploymentUID(deploymentUid))
	} else if deploymentUidFromEnvVar := os.Getenv("K8S_DEPLOYMENT_UID"); deploymentUidFromEnvVar != "" {
		attributes = append(attributes, semconv.K8SDeploymentUID(deploymentUidFromEnvVar))
	}
	if deploymentName != "" {
		attributes = append(attributes, semconv.K8SDeploymentName(deploymentName))
	} else if deploymentNameFromEnvVar := os.Getenv("K8S_DEPLOYMENT_NAME"); deploymentNameFromEnvVar != "" {
		attributes = append(attributes, semconv.K8SDeploymentName(deploymentNameFromEnvVar))
	}

	if podUid := os.Getenv("K8S_POD_UID"); podUid != "" {
		attributes = append(attributes, semconv.K8SPodUID(podUid))
	}
	if podName := os.Getenv("K8S_POD_NAME"); podName != "" {
		attributes = append(attributes, semconv.K8SPodName(podName))
	}
	if containerName != "" {
		attributes = append(attributes, semconv.K8SContainerName(containerName))
	}

	resource, err := resource.New(
		ctx,
		resource.WithAttributes(attributes...),
	)
	if err != nil {
		log.Printf("Cannot initialize the OpenTelemetry resource: %v\n", err)
	}
	return resource
}

func appendSignalSpecificPath(baseUrl string, signalSpecificPath string) (string, error) {
	// nolint:lll
	// The OTLP ingress endpoint configured via the Dash0OperatorConfiguration resource is assumed to be the *base*
	// ingress URL. The HTTP ingress endpoints per signal are almost always base plus /v1/$signal (e.g. plus /v1/logs,
	// /v1/metrics, /v1/traces), by convention. WithEndpointURL does not append the per-signal URL path by default, and
	// this is by design. (See https://github.com/open-telemetry/opentelemetry-go/issues/8537 for details.)
	// Hence, we need to append it here explicitly when using WithEndpointURL.
	// We also use the configured URL to set OTEL_EXPORTER_OTLP_ENDPOINT for various containers, which is subject to the
	// same behavior of appending /v1/$signal, so this is consistent with how other components are treating the
	// configured URL, see
	// https://github.com/open-telemetry/opentelemetry-specification/blob/main/specification/protocol/exporter.md#endpoint-urls-for-otlphttp.
	//
	// We currently do not support HTTP backends that use ingress endpoints without the /v1/$signal paths, this would
	// require an additional explicit configuration option in api/operator/common/common_shared_types.go#HttpConfiguration
	// (and changes to how we configure the HTTP endpoint via environment variables.)
	fullUrl, err := url.JoinPath(baseUrl, signalSpecificPath)
	if err != nil {
		log.Printf("Cannot parse URL for the OTLP HTTP exporter: %v\n", err)
		return "", err
	}
	return fullUrl, nil
}

// ShutDownOTelSdk calls the Shutdown function on the sdkMeterProvider, and removes the references to the
// sdkMeterProvider and the shutdown functions.
func ShutDownOTelSdk(ctx context.Context) {
	if len(shutdownFunctions) == 0 {
		return
	}

	timeoutCtx, cancelFun := context.WithTimeout(ctx, time.Second)
	defer cancelFun()
	for _, shutdownFunction := range shutdownFunctions {
		if err := shutdownFunction(timeoutCtx); err != nil {
			log.Printf("Failed to shutdown self monitoring, telemetry may have been lost:%v\n", err)
		}
	}
	shutdownFunctions = nil
	meterProvider = nil
}

// ShutDownOTelSdkThreadSafe calls the Shutdown function on the sdkMeterProvider, and removes the references to the
// sdkMeterProvider and the shutdown functions. This variant of ShutDownOTelSdk is to be used in the operator manager.
// Auxiliary collector processes like configreloader and filelogoffsetsync can use ShutDownOTelSdk directly.
func ShutDownOTelSdkThreadSafe(ctx context.Context) {
	oTelSdkMutex.Lock()
	defer func() {
		oTelSdkMutex.Unlock()
	}()

	ShutDownOTelSdk(ctx)
}

func EndpointHasScheme(endpoint string) bool {
	return endpointSchemeRegex.MatchString(endpoint)
}

func hasHttpOrHttpsScheme(endpoint string) bool {
	endpointLowerCase := strings.ToLower(endpoint)
	return strings.HasPrefix(endpointLowerCase, "http://") || strings.HasPrefix(endpointLowerCase, "https://")
}

// tlsClientConfig returns a TLS config with the certificates from oTelSdkConfig.Tls, or that skips the verification of
// the server certificate if that is requested, for endpoints that use TLS. It returns nil if there is nothing to
// configure, and for plaintext endpoints, since the OTel exporters prefer TLS credentials over an insecure connection.
func tlsClientConfig(oTelSdkConfig *OTelSdkConfig, signal string) *tls.Config {
	certificates := oTelSdkConfig.Tls
	if (!oTelSdkConfig.InsecureSkipVerify && certificates == nil) || usesPlaintext(oTelSdkConfig) {
		return nil
	}
	tlsConfig := &tls.Config{}
	if oTelSdkConfig.InsecureSkipVerify {
		log.Printf("Skipping the certificate verification for self-monitoring %s\n", signal)
		tlsConfig.InsecureSkipVerify = true
	}
	if certificates == nil {
		return tlsConfig
	}
	if certificates.CaCertificate != "" {
		caCertificates := x509.NewCertPool()
		if caCertificates.AppendCertsFromPEM([]byte(certificates.CaCertificate)) {
			log.Printf("Verifying the server certificate with the configured CA certificate for self-monitoring %s\n", signal)
			tlsConfig.RootCAs = caCertificates
		} else {
			log.Printf("Ignoring the CA certificate for self-monitoring %s, it is not PEM-encoded\n", signal)
		}
	}
	if certificates.ClientCertificate != "" {
		clientCertificate, err :=
			tls.X509KeyPair([]byte(certificates.ClientCertificate), []byte(certificates.ClientKey))
		if err == nil {
			log.Printf("Sending the configured client certificate for self-monitoring %s\n", signal)
			tlsConfig.Certificates = []tls.Certificate{clientCertificate}
		} else {
			log.Printf("Ignoring the client certificate for self-monitoring %s: %v\n", signal, err)
		}
	}
	return tlsConfig
}

func usesPlaintext(oTelSdkConfig *OTelSdkConfig) bool {
	endpointLowerCase := strings.ToLower(oTelSdkConfig.Endpoint)
	if strings.HasPrefix(endpointLowerCase, "http://") {
		return true
	}
	if strings.HasPrefix(endpointLowerCase, "https://") {
		return false
	}
	return oTelSdkConfig.Insecure
}
