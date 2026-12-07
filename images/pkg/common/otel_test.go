// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	lognoop "go.opentelemetry.io/otel/log/noop"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

func TestOTelSDKIsConfigured(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	if OTelSDKIsConfigured() {
		t.Errorf("OTelSDKIsConfigured() = true, want false when OTEL_EXPORTER_OTLP_ENDPOINT is unset")
	}

	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://example.com:4318")
	if !OTelSDKIsConfigured() {
		t.Errorf("OTelSDKIsConfigured() = false, want true when OTEL_EXPORTER_OTLP_ENDPOINT is set")
	}
}

func TestEndpointHasScheme(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		want     bool
	}{
		{
			name:     "empty string",
			endpoint: "",
			want:     false,
		},
		{
			name:     "host and port without scheme",
			endpoint: "example.com:4317",
			want:     false,
		},
		{
			name:     "protocol-relative URL",
			endpoint: "//example.com:4317",
			want:     false,
		},
		{
			name:     "http scheme",
			endpoint: "http://example.com:4318",
			want:     true,
		},
		{
			name:     "https scheme",
			endpoint: "https://example.com",
			want:     true,
		},
		{
			name:     "grpc scheme",
			endpoint: "grpc://example.com:4317",
			want:     true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EndpointHasScheme(tt.endpoint); got != tt.want {
				t.Errorf("EndpointHasScheme(%q) = %v, want %v", tt.endpoint, got, tt.want)
			}
		})
	}
}

func TestAppendSignalSpecificPath(t *testing.T) {
	tests := []struct {
		name               string
		baseUrl            string
		signalSpecificPath string
		want               string
		wantErr            bool
	}{
		{
			name:               "base URL without trailing slash",
			baseUrl:            "https://example.com",
			signalSpecificPath: otlpLogsDefaultSignalPath,
			want:               "https://example.com/v1/logs",
		},
		{
			name:               "base URL with trailing slash",
			baseUrl:            "https://example.com/",
			signalSpecificPath: otlpMetricsDefaultSignalPath,
			want:               "https://example.com/v1/metrics",
		},
		{
			name:               "base URL with port",
			baseUrl:            "http://example.com:4318",
			signalSpecificPath: otlpLogsDefaultSignalPath,
			want:               "http://example.com:4318/v1/logs",
		},
		{
			name:               "base URL with existing path",
			baseUrl:            "https://example.com/otlp",
			signalSpecificPath: otlpLogsDefaultSignalPath,
			want:               "https://example.com/otlp/v1/logs",
		},
		{
			name:               "unparseable base URL",
			baseUrl:            ":example.com",
			signalSpecificPath: otlpLogsDefaultSignalPath,
			wantErr:            true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := appendSignalSpecificPath(tt.baseUrl, tt.signalSpecificPath)
			if (err != nil) != tt.wantErr {
				t.Fatalf("appendSignalSpecificPath(%q, %q) error = %v, wantErr %v",
					tt.baseUrl, tt.signalSpecificPath, err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("appendSignalSpecificPath(%q, %q) = %q, want %q",
					tt.baseUrl, tt.signalSpecificPath, got, tt.want)
			}
		})
	}
}

func TestAssembleResourceWithExplicitValues(t *testing.T) {
	resourceAttributes := assembleResource(
		context.Background(),
		"service-name",
		"service-version",
		"pseudo-cluster-uid",
		"cluster-name",
		"deployment-uid",
		"deployment-name",
		"container-name",
	)

	expectedAttributes := map[string]string{
		"service.namespace":   OperatorManagerServiceNamespace,
		"service.name":        "service-name",
		"service.version":     "service-version",
		"k8s.cluster.uid":     "pseudo-cluster-uid",
		"k8s.cluster.name":    "cluster-name",
		"k8s.deployment.uid":  "deployment-uid",
		"k8s.deployment.name": "deployment-name",
		"k8s.container.name":  "container-name",
	}
	for key, want := range expectedAttributes {
		if got := attributeValue(resourceAttributes.Attributes(), key); got != want {
			t.Errorf("resource attribute %q = %q, want %q", key, got, want)
		}
	}
}

func TestAssembleResourceFallsBackToEnvVars(t *testing.T) {
	t.Setenv("K8S_CLUSTER_UID", "cluster-uid-from-env")
	t.Setenv("K8S_CLUSTER_NAME", "cluster-name-from-env")
	t.Setenv("K8S_DEPLOYMENT_UID", "deployment-uid-from-env")
	t.Setenv("K8S_DEPLOYMENT_NAME", "deployment-name-from-env")
	t.Setenv("K8S_POD_NAME", "pod-name-from-env")

	resourceAttributes := assembleResource(
		context.Background(),
		"service-name",
		"",
		"",
		"",
		"",
		"",
		"",
	)

	expectedAttributes := map[string]string{
		"k8s.cluster.uid":     "cluster-uid-from-env",
		"k8s.cluster.name":    "cluster-name-from-env",
		"k8s.deployment.uid":  "deployment-uid-from-env",
		"k8s.deployment.name": "deployment-name-from-env",
		"k8s.pod.name":        "pod-name-from-env",
	}
	for key, want := range expectedAttributes {
		if got := attributeValue(resourceAttributes.Attributes(), key); got != want {
			t.Errorf("resource attribute %q = %q, want %q", key, got, want)
		}
	}
	if got := attributeValue(resourceAttributes.Attributes(), "k8s.container.name"); got != "" {
		t.Errorf("resource attribute \"k8s.container.name\" = %q, want it to be absent", got)
	}
}

func TestAssembleResourceExplicitValuesTakePrecedenceOverEnvVars(t *testing.T) {
	t.Setenv("K8S_CLUSTER_NAME", "cluster-name-from-env")

	resourceAttributes := assembleResource(
		context.Background(),
		"service-name",
		"",
		"",
		"explicit-cluster-name",
		"",
		"",
		"",
	)

	if got := attributeValue(resourceAttributes.Attributes(), "k8s.cluster.name"); got != "explicit-cluster-name" {
		t.Errorf("resource attribute \"k8s.cluster.name\" = %q, want %q", got, "explicit-cluster-name")
	}
}

func TestAssembleResourceWithoutServiceNameOmitsServiceAttributes(t *testing.T) {
	resourceAttributes := assembleResource(context.Background(), "", "", "", "", "", "", "container-name")

	for _, key := range []string{"service.namespace", "service.name", "service.version"} {
		if got := attributeValue(resourceAttributes.Attributes(), key); got != "" {
			t.Errorf("resource attribute %q = %q, want it to be absent", key, got)
		}
	}
}

func TestServiceAttributesFromOtelResourceAttributesReachTheSdkResource(t *testing.T) {
	t.Setenv(
		"OTEL_RESOURCE_ATTRIBUTES",
		"service.namespace=namespace-from-env,service.name=name-from-env,service.version=version-from-env",
	)

	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(assembleResource(context.Background(), "", "", "", "", "", "", "container-name")),
		sdkmetric.WithReader(reader),
	)
	defer func() { _ = meterProvider.Shutdown(context.Background()) }()

	var resourceMetrics metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &resourceMetrics); err != nil {
		t.Fatalf("cannot collect metrics: %v", err)
	}

	expectedAttributes := map[string]string{
		"service.namespace":  "namespace-from-env",
		"service.name":       "name-from-env",
		"service.version":    "version-from-env",
		"k8s.container.name": "container-name",
	}
	for key, want := range expectedAttributes {
		if got := attributeValue(resourceMetrics.Resource.Attributes(), key); got != want {
			t.Errorf("resource attribute %q = %q, want %q", key, got, want)
		}
	}
}

func TestInitOTelSdkWithConfigWithoutEndpointUsesNoopProviders(t *testing.T) {
	otelZapBridge, meter := InitOTelSdkWithConfig(
		context.Background(),
		"test-meter",
		&OTelSdkConfig{},
		nil,
	)

	if otelZapBridge == nil {
		t.Errorf("InitOTelSdkWithConfig() returned a nil otelzap core")
	}
	if meter == nil {
		t.Errorf("InitOTelSdkWithConfig() returned a nil meter")
	}
	if _, isNoop := meterProvider.(metricnoop.MeterProvider); !isNoop {
		t.Errorf("meterProvider = %T, want a no-op meter provider when no endpoint is configured", meterProvider)
	}
	if _, isNoop := loggerProvider.(lognoop.LoggerProvider); !isNoop {
		t.Errorf("loggerProvider = %T, want a no-op logger provider when no endpoint is configured", loggerProvider)
	}
	if len(shutdownFunctions) != 0 {
		t.Errorf("len(shutdownFunctions) = %d, want 0 when no endpoint is configured", len(shutdownFunctions))
	}

	// must not panic or block when there is nothing to shut down
	ShutDownOTelSdkThreadSafe(context.Background())
}

type logsServiceServer struct {
	collogspb.UnimplementedLogsServiceServer
}

func (logsServiceServer) Export(
	context.Context,
	*collogspb.ExportLogsServiceRequest,
) (*collogspb.ExportLogsServiceResponse, error) {
	return &collogspb.ExportLogsServiceResponse{}, nil
}

type metricsServiceServer struct {
	colmetricspb.UnimplementedMetricsServiceServer
}

func (metricsServiceServer) Export(
	context.Context,
	*colmetricspb.ExportMetricsServiceRequest,
) (*colmetricspb.ExportMetricsServiceResponse, error) {
	return &colmetricspb.ExportMetricsServiceResponse{}, nil
}

// startGrpcServer starts an OTLP gRPC receiver, using TLS with the given config if it is not nil.
func startGrpcServer(t *testing.T, tlsConfig *tls.Config) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	var serverOptions []grpc.ServerOption
	if tlsConfig != nil {
		serverOptions = append(serverOptions, grpc.Creds(credentials.NewTLS(tlsConfig)))
	}
	grpcServer := grpc.NewServer(serverOptions...)
	collogspb.RegisterLogsServiceServer(grpcServer, logsServiceServer{})
	colmetricspb.RegisterMetricsServiceServer(grpcServer, metricsServiceServer{})
	go func() {
		_ = grpcServer.Serve(listener)
	}()
	t.Cleanup(grpcServer.Stop)
	return listener.Addr().String()
}

func TestExportersHonorTlsSettings(t *testing.T) {
	otlpHttpHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	})
	httpServer := httptest.NewTLSServer(otlpHttpHandler)
	defer httpServer.Close()
	httpPlaintextServer := httptest.NewServer(otlpHttpHandler)
	defer httpPlaintextServer.Close()
	selfSignedCertificate := httpServer.TLS.Certificates[0]
	caCertificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: httpServer.Certificate().Raw}))
	clientCertificate, clientKey, clientCas := createClientCertificate(t)
	mtlsConfig := &tls.Config{
		Certificates: []tls.Certificate{selfSignedCertificate},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCas,
	}
	httpMtlsServer := httptest.NewUnstartedServer(otlpHttpHandler)
	httpMtlsServer.TLS = mtlsConfig
	httpMtlsServer.StartTLS()
	defer httpMtlsServer.Close()
	grpcTlsAddress := startGrpcServer(t, &tls.Config{Certificates: []tls.Certificate{selfSignedCertificate}})
	grpcMtlsAddress := startGrpcServer(t, mtlsConfig)
	grpcPlaintextAddress := startGrpcServer(t, nil)

	tests := []struct {
		name          string
		oTelSdkConfig OTelSdkConfig
		wantSuccess   bool
	}{
		{
			name: "gRPC, https, certificate verification fails",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: "https://" + grpcTlsAddress,
				Protocol: ProtocolGrpc,
			},
			wantSuccess: false,
		},
		{
			name: "gRPC, https, insecureSkipVerify",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint:           "https://" + grpcTlsAddress,
				Protocol:           ProtocolGrpc,
				InsecureSkipVerify: true,
			},
			wantSuccess: true,
		},
		{
			name: "gRPC, no scheme, insecureSkipVerify",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint:           grpcTlsAddress,
				Protocol:           ProtocolGrpc,
				InsecureSkipVerify: true,
			},
			wantSuccess: true,
		},
		{
			name: "gRPC, gRPC target with scheme, insecureSkipVerify",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint:           "passthrough:///" + grpcTlsAddress,
				Protocol:           ProtocolGrpc,
				InsecureSkipVerify: true,
			},
			wantSuccess: true,
		},
		{
			name: "gRPC, gRPC target with scheme, insecure",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: "passthrough:///" + grpcPlaintextAddress,
				Protocol: ProtocolGrpc,
				Insecure: true,
			},
			wantSuccess: true,
		},
		{
			name: "gRPC, dns target without slashes, insecure",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: "dns:" + grpcPlaintextAddress,
				Protocol: ProtocolGrpc,
				Insecure: true,
			},
			wantSuccess: true,
		},
		{
			name: "gRPC, dns target without address",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: "dns://" + grpcPlaintextAddress,
				Protocol: ProtocolGrpc,
				Insecure: true,
			},
			wantSuccess: false,
		},
		{
			name: "gRPC, http, insecureSkipVerify is ignored",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint:           "http://" + grpcPlaintextAddress,
				Protocol:           ProtocolGrpc,
				InsecureSkipVerify: true,
			},
			wantSuccess: true,
		},
		{
			name: "gRPC, https, CA certificate",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: "https://" + grpcTlsAddress,
				Protocol: ProtocolGrpc,
				Tls:      &TlsCertificates{CaCertificate: caCertificate},
			},
			wantSuccess: true,
		},
		{
			name: "gRPC, no scheme, CA certificate",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: grpcTlsAddress,
				Protocol: ProtocolGrpc,
				Tls:      &TlsCertificates{CaCertificate: caCertificate},
			},
			wantSuccess: true,
		},
		{
			name: "gRPC, https, mutual TLS",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: "https://" + grpcMtlsAddress,
				Protocol: ProtocolGrpc,
				Tls: &TlsCertificates{
					CaCertificate:     caCertificate,
					ClientCertificate: clientCertificate,
					ClientKey:         clientKey,
				},
			},
			wantSuccess: true,
		},
		{
			name: "gRPC, https, mutual TLS without client certificate",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: "https://" + grpcMtlsAddress,
				Protocol: ProtocolGrpc,
				Tls:      &TlsCertificates{CaCertificate: caCertificate},
			},
			wantSuccess: false,
		},
		{
			name: "gRPC, http, certificates are ignored",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: "http://" + grpcPlaintextAddress,
				Protocol: ProtocolGrpc,
				Tls:      &TlsCertificates{CaCertificate: caCertificate},
			},
			wantSuccess: true,
		},
		{
			name: "HTTP, https, certificate verification fails",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: httpServer.URL,
				Protocol: ProtocolHttpProtobuf,
			},
			wantSuccess: false,
		},
		{
			name: "HTTP, https, insecureSkipVerify",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint:           httpServer.URL,
				Protocol:           ProtocolHttpProtobuf,
				InsecureSkipVerify: true,
			},
			wantSuccess: true,
		},
		{
			name: "HTTP, http, insecureSkipVerify is ignored",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint:           httpPlaintextServer.URL,
				Protocol:           ProtocolHttpProtobuf,
				InsecureSkipVerify: true,
			},
			wantSuccess: true,
		},
		{
			name: "HTTP, https, CA certificate",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: httpServer.URL,
				Protocol: ProtocolHttpProtobuf,
				Tls:      &TlsCertificates{CaCertificate: caCertificate},
			},
			wantSuccess: true,
		},
		{
			name: "HTTP, https, mutual TLS",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: httpMtlsServer.URL,
				Protocol: ProtocolHttpProtobuf,
				Tls: &TlsCertificates{
					CaCertificate:     caCertificate,
					ClientCertificate: clientCertificate,
					ClientKey:         clientKey,
				},
			},
			wantSuccess: true,
		},
		{
			name: "HTTP, https, mutual TLS without client certificate",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: httpMtlsServer.URL,
				Protocol: ProtocolHttpProtobuf,
				Tls:      &TlsCertificates{CaCertificate: caCertificate},
			},
			wantSuccess: false,
		},
		{
			name: "HTTP, http, certificates are ignored",
			oTelSdkConfig: OTelSdkConfig{
				Endpoint: httpPlaintextServer.URL,
				Protocol: ProtocolHttpProtobuf,
				Tls:      &TlsCertificates{CaCertificate: caCertificate},
			},
			wantSuccess: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logCtx, cancelLogCtx := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancelLogCtx()
			logExporter := createLogExporterFromConfig(logCtx, &tt.oTelSdkConfig)
			defer func() { _ = logExporter.Shutdown(context.Background()) }()
			var record sdklog.Record
			record.SetBody(attribute.StringValue("test"))
			logErr := logExporter.Export(logCtx, []sdklog.Record{record})

			metricCtx, cancelMetricCtx := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancelMetricCtx()
			metricExporter := createMetricExporterFromConfig(metricCtx, &tt.oTelSdkConfig)
			defer func() { _ = metricExporter.Shutdown(context.Background()) }()
			metricErr := metricExporter.Export(metricCtx, &metricdata.ResourceMetrics{
				ScopeMetrics: []metricdata.ScopeMetrics{{
					Metrics: []metricdata.Metrics{{
						Name: "test",
						Data: metricdata.Gauge[int64]{DataPoints: []metricdata.DataPoint[int64]{{Value: 1}}},
					}},
				}},
			})

			if tt.wantSuccess {
				if logErr != nil {
					t.Errorf("log export failed: %v", logErr)
				}
				if metricErr != nil {
					t.Errorf("metric export failed: %v", metricErr)
				}
			} else {
				if logErr == nil {
					t.Errorf("log export succeeded, want an error")
				}
				if metricErr == nil {
					t.Errorf("metric export succeeded, want an error")
				}
			}
		})
	}
}

// createClientCertificate creates a self-signed client certificate and returns it and its key PEM-encoded, together
// with a pool that verifies it.
func createClientCertificate(t *testing.T) (string, string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("cannot generate the client key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "self-monitoring-client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("cannot create the client certificate: %v", err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("cannot parse the client certificate: %v", err)
	}
	keyDer, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("cannot marshal the client key: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(certificate)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDer})),
		pool
}

func attributeValue(attributes []attribute.KeyValue, key string) string {
	for _, keyValue := range attributes {
		if string(keyValue.Key) == key {
			return keyValue.Value.Emit()
		}
	}
	return ""
}
