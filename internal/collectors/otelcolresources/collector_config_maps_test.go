// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl/contexts/ottldatapoint"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl/contexts/ottllog"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl/contexts/ottlmetric"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl/contexts/ottlresource"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl/ottlfuncs"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	"github.com/dash0hq/dash0-operator/images/pkg/common"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
	. "github.com/dash0hq/dash0-operator/test/util/targetallocator"
)

type configMapType string
type signalType string
type objectType string

const (
	configMapTypeDaemonSet  configMapType = "DaemonSet"
	configMapTypeDeployment configMapType = "Deployment"
	signalTypeTraces        signalType    = "traces"
	signalTypeMetrics       signalType    = "metrics"
	signalTypeLogs          signalType    = "logs"
	signalTypeProfiles      signalType    = "profiles"
	objectTypeSpan          objectType    = "span"
	objectTypeSpanEvent     objectType    = "spanevent"
	objectTypeMetric        objectType    = "metric"
	objectTypeDataPoint     objectType    = "datapoint"
	objectTypeLogRecord     objectType    = "log_record"
	objectTypeProfile       objectType    = "profile"
)

type configMapTypeDefinition struct {
	cmType                    configMapType
	assembleConfigMapFunction func(
		*oTelColConfig,
		[]string,
		[]NamespacedFilter,
		[]NamespacedTransform,
		bool,
	) (*corev1.ConfigMap, error)
}

type conditionExpectationsPerObjectType map[signalType]map[objectType][]string

type filterExpectations struct {
	signalsWithFilters []signalType
	conditions         conditionExpectationsPerObjectType
	// errorMode is the error mode expected on the rendered filter processors, defaults to "ignore" when empty.
	errorMode             dash0common.FilterTransformErrorMode
	signalsWithoutFilters []signalType
}

type filterTestConfigExpectations struct {
	daemonset  filterExpectations
	deployment filterExpectations
}

type filterTestConfig struct {
	configMapTypeDefinition
	filters          []NamespacedFilter
	globalFilter     *dash0common.Filter
	profilingEnabled bool
	expectations     filterTestConfigExpectations
}

type groupExpectations struct {
	conditions []string
	statements []string
}

type groupExpectationsPerSignalType map[signalType][]groupExpectations

type transformExpectations struct {
	signalsWithTransforms    []signalType
	groups                   groupExpectationsPerSignalType
	signalsWithoutTransforms []signalType
}

type transformTestConfigExpectations struct {
	daemonset  transformExpectations
	deployment transformExpectations
}

type transformTestConfig struct {
	configMapTypeDefinition
	transforms       []NamespacedTransform
	globalTransform  *dash0common.NormalizedTransformSpec
	profilingEnabled bool
	expectations     transformTestConfigExpectations
}

const (
	grpcEndpointTest         = "example.com:4317"
	httpInsecureEndpointTest = "http://example.com:1234"
	namespace1               = "namespace-1"
	namespace2               = "namespace-2"
	namespace3               = "namespace-3"
)

var (
	bearerWithAuthToken                             = fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefaultIndexed(0))
	monitoredNamespaces                             = []string{namespace1, namespace2}
	emptyTargetAllocatorMtlsConfig                  = TargetAllocatorMtlsConfig{}
	defaultNamespacesWithEventCollection            = []string{namespace2, namespace3}
	defaultNamespacesWithKubernetesObjectCollection = []string{namespace2, namespace3}
)

func cmTestSingleDefaultOtlpExporter() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	exporter, _ := convertDash0ExporterToOtlpExporter(export.Dash0, "default", auth)
	return otlpExporters{
		Default:    []otlpExporter{*exporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestTwoDefaultDash0Exporters(firstExport *dash0common.Export, secondExport *dash0common.Export) otlpExporters {
	exps := make([]otlpExporter, 0, 2)
	for i, export := range []*dash0common.Export{firstExport, secondExport} {
		auth, err := dash0ExporterAuthorizationForExport(*export, i, true, nil)
		Expect(err).ToNot(HaveOccurred())
		exporter, err := convertDash0ExporterToOtlpExporter(export.Dash0, fmt.Sprintf("default-%d", i), auth)
		Expect(err).ToNot(HaveOccurred())
		exps = append(exps, *exporter)
	}
	return otlpExporters{
		Default:    exps,
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestSingleDefaultOtlpExporterWithCustomDs() otlpExporters {
	export := Dash0ExportWithEndpointTokenAndCustomDataset()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	exporter, _ := convertDash0ExporterToOtlpExporter(Dash0ExportWithEndpointTokenAndCustomDataset().Dash0, "default", auth)
	return otlpExporters{
		Default:    []otlpExporter{*exporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestDash0AndGrpcExporters() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	dash0Exporter, err := convertDash0ExporterToOtlpExporter(Dash0ExportWithEndpointAndToken().Dash0, "default", auth)
	Expect(err).ToNot(HaveOccurred())
	grpcExporter, err := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, "default")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default:    []otlpExporter{*dash0Exporter, *grpcExporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestDash0AndHttpExporters() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	dash0Exporter, err := convertDash0ExporterToOtlpExporter(Dash0ExportWithEndpointAndToken().Dash0, "default", auth)
	Expect(err).ToNot(HaveOccurred())
	httpExporter, err := convertHttpExporterToOtlpExporter(HttpExportTest().Http, "default")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default:    []otlpExporter{*dash0Exporter, *httpExporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestDash0GrpcAndHttpExporters() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	dash0Exporter, err := convertDash0ExporterToOtlpExporter(Dash0ExportWithEndpointAndToken().Dash0, "default", auth)
	Expect(err).ToNot(HaveOccurred())
	grpcExporter, err := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, "default")
	Expect(err).ToNot(HaveOccurred())
	httpExporter, err := convertHttpExporterToOtlpExporter(HttpExportTest().Http, "default")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default:    []otlpExporter{*dash0Exporter, *grpcExporter, *httpExporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestGrpcExporterWithInsecure() otlpExporters {
	grpcExporter, err := convertGrpcExporterToOtlpExporter(&dash0common.GrpcConfiguration{
		Endpoint: grpcEndpointTest,
		Insecure: new(true),
		Headers: []dash0common.Header{{
			Name:  "Key",
			Value: "Value",
		}},
	}, "default")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default:    []otlpExporter{*grpcExporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestHttpExporterWithInsecure() otlpExporters {
	httpExporter, err := convertHttpExporterToOtlpExporter(&dash0common.HttpConfiguration{
		Endpoint: httpInsecureEndpointTest,
		Encoding: dash0common.Proto,
		Headers: []dash0common.Header{
			{
				Name:  "Key",
				Value: "Value",
			},
		},
	}, "default")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default:    []otlpExporter{*httpExporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestExportersWithTls() otlpExporters {
	grpcExporter, err := convertGrpcExporterToOtlpExporter(&dash0common.GrpcConfiguration{
		Endpoint:           grpcEndpointTest,
		InsecureSkipVerify: new(true),
		Tls: &dash0common.TlsConfiguration{
			Ca: &dash0common.CertificateSource{
				SecretKeyRef: &dash0common.SecretKeySelector{Name: "ca-secret", Key: "ca.crt"},
			},
			Cert: &dash0common.CertificateSource{
				SecretKeyRef: &dash0common.SecretKeySelector{Name: "client-cert", Key: "tls.crt"},
			},
			Key: &dash0common.PrivateKeySource{
				SecretKeyRef: &dash0common.SecretKeySelector{Name: "client-cert", Key: "tls.key"},
			},
		},
	}, "default_0")
	Expect(err).ToNot(HaveOccurred())
	httpExporterNs1, err := convertHttpExporterToOtlpExporter(&dash0common.HttpConfiguration{
		Endpoint: "https://otlp.example.com:4318",
		Encoding: dash0common.Proto,
		Tls: &dash0common.TlsConfiguration{
			Ca: &dash0common.CertificateSource{
				ConfigMapKeyRef: &dash0common.ConfigMapKeySelector{Name: "ca-bundle", Key: "ca.crt"},
			},
		},
	}, "ns/"+namespace1+"_0")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default: []otlpExporter{*grpcExporter},
		Namespaced: map[string][]otlpExporter{
			namespace1: {*httpExporterNs1},
		},
	}
}

func cmTestDash0ExporterWithKeepalive() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	export.Dash0.Keepalive = &dash0common.KeepaliveClientConfig{
		Time:                new("30s"),
		Timeout:             new("10s"),
		PermitWithoutStream: new(true),
	}
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	exporter, err := convertDash0ExporterToOtlpExporter(export.Dash0, "default", auth)
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default:    []otlpExporter{*exporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestGrpcExporterWithKeepalive() otlpExporters {
	grpcExporter, err := convertGrpcExporterToOtlpExporter(&dash0common.GrpcConfiguration{
		Endpoint: grpcEndpointTest,
		Keepalive: &dash0common.KeepaliveClientConfig{
			Time:                new("30s"),
			Timeout:             new("10s"),
			PermitWithoutStream: new(true),
		},
	}, "default")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default:    []otlpExporter{*grpcExporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestDash0ExporterWithPartialKeepalive() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	export.Dash0.Keepalive = &dash0common.KeepaliveClientConfig{
		Time: new("60s"),
	}
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	exporter, err := convertDash0ExporterToOtlpExporter(export.Dash0, "default", auth)
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default:    []otlpExporter{*exporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestGrpcExporterWithPartialKeepalive() otlpExporters {
	grpcExporter, err := convertGrpcExporterToOtlpExporter(&dash0common.GrpcConfiguration{
		Endpoint: grpcEndpointTest,
		Keepalive: &dash0common.KeepaliveClientConfig{
			Time: new("60s"),
		},
	}, "default")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default:    []otlpExporter{*grpcExporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestGrpcExporterWithBalancerName() otlpExporters {
	grpcExporter, err := convertGrpcExporterToOtlpExporter(&dash0common.GrpcConfiguration{
		Endpoint:     grpcEndpointTest,
		BalancerName: dash0common.PickFirst,
	}, "default")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default:    []otlpExporter{*grpcExporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

func cmTestNamespacedExportersWithBalancerName() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	dash0ExporterDefault, err := convertDash0ExporterToOtlpExporter(export.Dash0, "default", auth)
	Expect(err).ToNot(HaveOccurred())

	grpcExporterNs1, err := convertGrpcExporterToOtlpExporter(&dash0common.GrpcConfiguration{
		Endpoint:     grpcEndpointTest,
		BalancerName: dash0common.PickFirst,
	}, "ns/"+namespace1)
	Expect(err).ToNot(HaveOccurred())

	return otlpExporters{
		Default: []otlpExporter{*dash0ExporterDefault},
		Namespaced: map[string][]otlpExporter{
			namespace1: {*grpcExporterNs1},
		},
	}
}

func cmTestNamespacedExportersWithKeepalive() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	dash0ExporterDefault, err := convertDash0ExporterToOtlpExporter(export.Dash0, "default", auth)
	Expect(err).ToNot(HaveOccurred())

	dash0ExportNs := Dash0ExportWithEndpointAndToken()
	dash0ExportNs.Dash0.Keepalive = &dash0common.KeepaliveClientConfig{
		Time:                new("30s"),
		Timeout:             new("10s"),
		PermitWithoutStream: new(true),
	}
	ns1 := namespace1
	authNs, _ := dash0ExporterAuthorizationForExport(*dash0ExportNs, 0, false, &ns1)
	dash0ExporterNs1, err := convertDash0ExporterToOtlpExporter(dash0ExportNs.Dash0, "ns/"+namespace1, authNs)
	Expect(err).ToNot(HaveOccurred())

	grpcExporterNs2, err := convertGrpcExporterToOtlpExporter(&dash0common.GrpcConfiguration{
		Endpoint: grpcEndpointTest,
		Keepalive: &dash0common.KeepaliveClientConfig{
			Time: new("45s"),
		},
	}, "ns/"+namespace2)
	Expect(err).ToNot(HaveOccurred())

	return otlpExporters{
		Default: []otlpExporter{*dash0ExporterDefault},
		Namespaced: map[string][]otlpExporter{
			namespace1: {*dash0ExporterNs1},
			namespace2: {*grpcExporterNs2},
		},
	}
}

func cmTestNamespacedOtlpExporters() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	dash0ExporterDefault, err := convertDash0ExporterToOtlpExporter(Dash0ExportWithEndpointAndToken().Dash0, "default", auth)
	Expect(err).ToNot(HaveOccurred())
	grpcExporterNs1, err := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, "ns/"+namespace1)
	Expect(err).ToNot(HaveOccurred())
	httpExporterNs2, err := convertHttpExporterToOtlpExporter(HttpExportTest().Http, "ns/"+namespace2)
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default: []otlpExporter{*dash0ExporterDefault},
		Namespaced: map[string][]otlpExporter{
			namespace1: {*grpcExporterNs1},
			namespace2: {*httpExporterNs2},
		},
	}
}

func cmTestMultipleNamespacedOtlpExporters() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	dash0ExporterDefault, err := convertDash0ExporterToOtlpExporter(Dash0ExportWithEndpointAndToken().Dash0, "default", auth)
	Expect(err).ToNot(HaveOccurred())
	grpcExporterNs1, err := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, "ns/"+namespace1)
	Expect(err).ToNot(HaveOccurred())
	httpExporterNs1, err := convertHttpExporterToOtlpExporter(HttpExportTest().Http, "ns/"+namespace1)
	Expect(err).ToNot(HaveOccurred())
	export2 := Dash0ExportWithEndpointAndToken()
	export2.Dash0 = &dash0common.Dash0Configuration{
		Endpoint: EndpointDash0TestAlternative,
		Authorization: dash0common.Authorization{
			Token: &AuthorizationTokenTestAlternative,
		},
	}
	auth2, _ := dash0ExporterAuthorizationForExport(*export2, 0, true, nil)
	dash0ExporterNs2, err := convertDash0ExporterToOtlpExporter(export2.Dash0, "ns/"+namespace2, auth2)
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default: []otlpExporter{*dash0ExporterDefault},
		Namespaced: map[string][]otlpExporter{
			namespace1: {*grpcExporterNs1, *httpExporterNs1},
			namespace2: {*dash0ExporterNs2},
		},
	}
}

// cmTestNamespacedMultiDatasetExporters models a namespace (namespace1) that fans out to two Dash0 datasets
// (ds-a first, then ds-b) plus a non-Dash0 (passthrough) exporter, to exercise the per-dataset SC branches and the
// "sample only the first dataset" behaviour.
func cmTestNamespacedMultiDatasetExporters() otlpExporters {
	defaultExport := Dash0ExportWithEndpointAndToken()
	defaultAuth, _ := dash0ExporterAuthorizationForExport(*defaultExport, 0, true, nil)
	dash0ExporterDefault, err := convertDash0ExporterToOtlpExporter(defaultExport.Dash0, "default", defaultAuth)
	Expect(err).ToNot(HaveOccurred())

	exportA := Dash0ExportWithEndpointAndToken()
	exportA.Dash0.Dataset = "ds-a"
	authA, _ := dash0ExporterAuthorizationForExport(*exportA, 0, true, nil)
	dash0ExporterNs1A, err := convertDash0ExporterToOtlpExporter(exportA.Dash0, "ns/"+namespace1+"/0", authA)
	Expect(err).ToNot(HaveOccurred())

	exportB := Dash0ExportWithEndpointAndToken()
	exportB.Dash0.Dataset = "ds-b"
	authB, _ := dash0ExporterAuthorizationForExport(*exportB, 1, true, nil)
	dash0ExporterNs1B, err := convertDash0ExporterToOtlpExporter(exportB.Dash0, "ns/"+namespace1+"/1", authB)
	Expect(err).ToNot(HaveOccurred())

	grpcExporterNs1, err := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, "ns/"+namespace1+"/2")
	Expect(err).ToNot(HaveOccurred())

	return otlpExporters{
		Default: []otlpExporter{*dash0ExporterDefault},
		Namespaced: map[string][]otlpExporter{
			namespace1: {*dash0ExporterNs1A, *dash0ExporterNs1B, *grpcExporterNs1},
		},
	}
}

// cmTestMixedDefaultOtlpExporters models a default export list with both a Dash0 exporter and a non-Dash0
// (passthrough) exporter, to exercise the default-path Dash0/passthrough split (SC must not be applied to the
// non-Dash0 default exporter). A namespaced exporter is included because the default split is only performed for
// configs that use routing, i.e. that have namespaced exporters.
func cmTestMixedDefaultOtlpExporters() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	dash0ExporterDefault, err := convertDash0ExporterToOtlpExporter(export.Dash0, "default", auth)
	Expect(err).ToNot(HaveOccurred())
	grpcExporterDefault, err := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, "default_1")
	Expect(err).ToNot(HaveOccurred())
	dash0ExporterNs1, err := convertDash0ExporterToOtlpExporter(export.Dash0, "ns/"+namespace1, auth)
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default: []otlpExporter{*dash0ExporterDefault, *grpcExporterDefault},
		Namespaced: map[string][]otlpExporter{
			namespace1: {*dash0ExporterNs1},
		},
	}
}

// cmTestMixedDefaultNoNamespacedExporters is the same mixed (Dash0 + non-Dash0) default as
// cmTestMixedDefaultOtlpExporters but with NO namespaced exporters, to exercise the non-namespaced default split.
func cmTestMixedDefaultNoNamespacedExporters() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	dash0ExporterDefault, err := convertDash0ExporterToOtlpExporter(export.Dash0, "default", auth)
	Expect(err).ToNot(HaveOccurred())
	grpcExporterDefault, err := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, "default_1")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default: []otlpExporter{*dash0ExporterDefault, *grpcExporterDefault},
	}
}

// cmTestPassthroughOnlyDefaultExporters has a default export list with ONLY a non-Dash0 exporter (no Dash0), to
// exercise the "SC enabled but nothing to apply it to" case (all default telemetry must be passthrough, no SC).
func cmTestPassthroughOnlyDefaultExporters() otlpExporters {
	grpcExporterDefault, err := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, "default")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default: []otlpExporter{*grpcExporterDefault},
	}
}

// assertCollectorConfigStructurallyValid checks invariants the OpenTelemetry collector enforces at load that the
// per-field unit assertions do not: (1) no routing connector with an empty table, (2) no pipeline with an empty
// receivers or exporters list, and (3) no "one-sided" connector (a connector used only as a receiver or only as an
// exporter; it must be used on both sides, or not at all). This catches the classes of template bug that slipped
// through structural map assertions (empty routing tables, dangling forks). desc labels the config under test.
func assertCollectorConfigStructurallyValid(collectorConfig map[string]interface{}, desc string) {
	connectorsRaw, _ := collectorConfig["connectors"].(map[string]interface{})
	pipelines := readPipelines(collectorConfig)

	for name, c := range connectorsRaw {
		if strings.HasPrefix(name, "routing/") {
			cm, _ := c.(map[string]interface{})
			table, _ := cm["table"].([]interface{})
			Expect(table).ToNot(BeEmpty(), "%s: routing connector %q has an empty table", desc, name)
		}
	}

	usedAsReceiver := map[string]bool{}
	usedAsExporter := map[string]bool{}
	for name := range pipelines {
		recv := readPipelineReceivers(pipelines, name)
		exp := readPipelineExporters(pipelines, name)
		Expect(recv).ToNot(BeEmpty(), "%s: pipeline %q has no receivers", desc, name)
		Expect(exp).ToNot(BeEmpty(), "%s: pipeline %q has no exporters", desc, name)
		for _, r := range recv {
			usedAsReceiver[fmt.Sprintf("%v", r)] = true
		}
		for _, e := range exp {
			usedAsExporter[fmt.Sprintf("%v", e)] = true
		}
	}

	for name := range connectorsRaw {
		r := usedAsReceiver[name]
		e := usedAsExporter[name]
		Expect(r).To(Equal(e), "%s: connector %q is one-sided (usedAsReceiver=%t usedAsExporter=%t)", desc, name, r, e)
	}
}

// topLevelComponentKeys returns the set of keys declared under a top-level collector config section
// (e.g. "processors", "receivers", "exporters", "connectors", "extensions"), tolerating a missing/nil section.
func topLevelComponentKeys(collectorConfig map[string]interface{}, section string) map[string]bool {
	out := map[string]bool{}
	if m, ok := collectorConfig[section].(map[string]interface{}); ok {
		for k := range m {
			out[k] = true
		}
	}
	return out
}

// assertNoDanglingPipelineComponents verifies every component referenced by a pipeline is actually declared:
// receivers/exporters must be a declared receiver/exporter or a connector, processors must be a declared processor,
// and every service.extensions entry must be a declared extension. This catches dangling references (a component
// referenced by a pipeline but never declared) that the OpenTelemetry collector rejects at startup but that the
// per-field / structural-validity assertions do not surface. desc labels the config under test.
func assertNoDanglingPipelineComponents(collectorConfig map[string]interface{}, desc string) {
	declaredReceivers := topLevelComponentKeys(collectorConfig, "receivers")
	declaredProcessors := topLevelComponentKeys(collectorConfig, "processors")
	declaredExporters := topLevelComponentKeys(collectorConfig, "exporters")
	declaredConnectors := topLevelComponentKeys(collectorConfig, "connectors")
	declaredExtensions := topLevelComponentKeys(collectorConfig, "extensions")

	pipelines := readPipelines(collectorConfig)
	for name := range pipelines {
		for _, r := range readPipelineReceivers(pipelines, name) {
			key := fmt.Sprintf("%v", r)
			Expect(declaredReceivers[key] || declaredConnectors[key]).
				To(BeTrue(), "%s: pipeline %q references undeclared receiver %q", desc, name, key)
		}
		for _, p := range readPipelineProcessors(pipelines, name) {
			key := fmt.Sprintf("%v", p)
			Expect(declaredProcessors[key]).
				To(BeTrue(), "%s: pipeline %q references undeclared processor %q", desc, name, key)
		}
		for _, e := range readPipelineExporters(pipelines, name) {
			key := fmt.Sprintf("%v", e)
			Expect(declaredExporters[key] || declaredConnectors[key]).
				To(BeTrue(), "%s: pipeline %q references undeclared exporter %q", desc, name, key)
		}
	}
	for _, ext := range readServiceExtensions(collectorConfig) {
		key := fmt.Sprintf("%v", ext)
		Expect(declaredExtensions[key]).
			To(BeTrue(), "%s: service.extensions references undeclared extension %q", desc, key)
	}

	// A metric_recorder naming an extension that is not started resolves to nothing at runtime: the producer records
	// no counters, and a counting dash0metering instance additionally stops marking, which stops every SignalControl
	// capability behind it. The collector does not reject this at load, so nothing but an assertion catches it.
	enabledExtensions := map[string]bool{}
	for _, ext := range readServiceExtensions(collectorConfig) {
		enabledExtensions[fmt.Sprintf("%v", ext)] = true
	}
	// Both sections: the producers declare metric_recorder on processors, the drain side declares it on the receiver
	// paired with the extension, and either one naming a recorder that is not started is the same mistake.
	for _, section := range []string{"processors", "receivers"} {
		components, _ := collectorConfig[section].(map[string]interface{})
		for name, component := range components {
			settings, ok := component.(map[string]interface{})
			if !ok {
				continue
			}
			recorder, ok := settings["metric_recorder"].(string)
			if !ok {
				continue
			}
			Expect(enabledExtensions[recorder]).To(BeTrue(),
				"%s: %s %q names metric_recorder %q, which is not in service.extensions", desc, section, name, recorder)
		}
	}
}

// cmTestMultipleDefaultDash0Exporters creates two Dash0 default exporters (simulating two Exports entries
// each with a Dash0 config), which is only possible with multiple Exports array elements.
func cmTestMultipleDefaultDash0Exporters() otlpExporters {
	export1 := Dash0ExportWithEndpointAndToken()
	auth1, _ := dash0ExporterAuthorizationForExport(*export1, 0, true, nil)
	dash0Exporter1, err := convertDash0ExporterToOtlpExporter(export1.Dash0, "default_0", auth1)
	Expect(err).ToNot(HaveOccurred())

	export2 := &dash0common.Export{
		Dash0: &dash0common.Dash0Configuration{
			Endpoint: EndpointDash0TestAlternative,
			Authorization: dash0common.Authorization{
				Token: &AuthorizationTokenTestAlternative,
			},
		},
	}
	auth2, _ := dash0ExporterAuthorizationForExport(*export2, 1, true, nil)
	dash0Exporter2, err := convertDash0ExporterToOtlpExporter(export2.Dash0, "default_1", auth2)
	Expect(err).ToNot(HaveOccurred())

	return otlpExporters{
		Default:    []otlpExporter{*dash0Exporter1, *dash0Exporter2},
		Namespaced: make(map[string][]otlpExporter),
	}
}

// cmTestMultipleExportsDefaultMixed creates three default exporters from multiple Exports entries:
// Exports[0] has Dash0, Exports[1] has gRPC, Exports[2] has HTTP.
func cmTestMultipleExportsDefaultMixed() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	dash0Exporter, err := convertDash0ExporterToOtlpExporter(export.Dash0, "default_0", auth)
	Expect(err).ToNot(HaveOccurred())
	grpcExporter, err := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, "default_1")
	Expect(err).ToNot(HaveOccurred())
	httpExporter, err := convertHttpExporterToOtlpExporter(HttpExportTest().Http, "default_2")
	Expect(err).ToNot(HaveOccurred())
	return otlpExporters{
		Default:    []otlpExporter{*dash0Exporter, *grpcExporter, *httpExporter},
		Namespaced: make(map[string][]otlpExporter),
	}
}

// cmTestMultipleExportsWithNamespacedMultiExporters creates a scenario where multiple Exports entries
// produce multiple exporters per namespace.
func cmTestMultipleExportsWithNamespacedMultiExporters() otlpExporters {
	export := Dash0ExportWithEndpointAndToken()
	auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
	dash0ExporterDefault, err := convertDash0ExporterToOtlpExporter(export.Dash0, "default_0", auth)
	Expect(err).ToNot(HaveOccurred())

	// namespace-1: Exports[0] = Dash0, Exports[1] = gRPC (two separate Exports entries)
	ns1 := namespace1
	authNs1, _ := dash0ExporterAuthorizationForExport(*Dash0ExportWithEndpointAndToken(), 0, false, &ns1)
	dash0ExporterNs1, err := convertDash0ExporterToOtlpExporter(Dash0ExportWithEndpointAndToken().Dash0, "ns/"+namespace1+"_0", authNs1)
	Expect(err).ToNot(HaveOccurred())
	grpcExporterNs1, err := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, "ns/"+namespace1+"_1")
	Expect(err).ToNot(HaveOccurred())

	// namespace-2: Exports[0] = HTTP, Exports[1] = Dash0 (two separate Exports entries)
	ns2 := namespace2
	export2 := &dash0common.Export{
		Dash0: &dash0common.Dash0Configuration{
			Endpoint: EndpointDash0TestAlternative,
			Authorization: dash0common.Authorization{
				Token: &AuthorizationTokenTestAlternative,
			},
		},
	}
	authNs2, _ := dash0ExporterAuthorizationForExport(*export2, 1, false, &ns2)
	httpExporterNs2, err := convertHttpExporterToOtlpExporter(HttpExportTest().Http, "ns/"+namespace2+"_0")
	Expect(err).ToNot(HaveOccurred())
	dash0ExporterNs2, err := convertDash0ExporterToOtlpExporter(export2.Dash0, "ns/"+namespace2+"_1", authNs2)
	Expect(err).ToNot(HaveOccurred())

	return otlpExporters{
		Default: []otlpExporter{*dash0ExporterDefault},
		Namespaced: map[string][]otlpExporter{
			namespace1: {*dash0ExporterNs1, *grpcExporterNs1},
			namespace2: {*httpExporterNs2, *dash0ExporterNs2},
		},
	}
}

var _ = Describe("The OpenTelemetry Collector ConfigMaps", func() {

	cmTypeDefDaemonSet := configMapTypeDefinition{
		cmType:                    configMapTypeDaemonSet,
		assembleConfigMapFunction: assembleDaemonSetCollectorConfigMapForTest,
	}
	cmTypeDefDeployment := configMapTypeDefinition{
		cmType:                    configMapTypeDeployment,
		assembleConfigMapFunction: assembleDeploymentCollectorConfigMapForTest,
	}

	configMapTypeDefinitions := []configMapTypeDefinition{
		cmTypeDefDaemonSet,
		cmTypeDefDeployment,
	}

	daemonSetAndDeployment := make([]TableEntry, 0, len(configMapTypeDefinitions))
	for _, cmTypeDef := range configMapTypeDefinitions {
		daemonSetAndDeployment = append(
			daemonSetAndDeployment,
			Entry(fmt.Sprintf("for the %s", string(cmTypeDef.cmType)), cmTypeDef))
	}

	Describe("renders exporters", func() {

		DescribeTable("should render the default OTLP exporter without other exporters", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(1))

			exporter := exporters["otlp_grpc/dash0/default"]
			Expect(exporter).ToNot(BeNil())
			dash0OtlpExporter := exporter.(map[string]any)
			Expect(dash0OtlpExporter).ToNot(BeNil())
			Expect(dash0OtlpExporter["endpoint"]).To(Equal(EndpointDash0Test))
			headersRaw := dash0OtlpExporter["headers"]
			Expect(headersRaw).ToNot(BeNil())
			headers := headersRaw.(map[string]any)
			Expect(headers).To(HaveLen(1))
			Expect(headers[util.AuthorizationHeaderName]).To(Equal(bearerWithAuthToken))
			Expect(headers[util.Dash0DatasetHeaderName]).To(BeNil())
			Expect(dash0OtlpExporter["encoding"]).To(BeNil())

		}, daemonSetAndDeployment)

		DescribeTable("should render the default OTLP exporter with custom dataset", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporterWithCustomDs(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(1))

			exporter := exporters["otlp_grpc/dash0/default"]
			Expect(exporter).ToNot(BeNil())
			dash0OtlpExporter := exporter.(map[string]any)
			Expect(dash0OtlpExporter).ToNot(BeNil())
			Expect(dash0OtlpExporter["endpoint"]).To(Equal(EndpointDash0Test))
			headersRaw := dash0OtlpExporter["headers"]
			Expect(headersRaw).ToNot(BeNil())
			headers := headersRaw.(map[string]any)
			Expect(headers).To(HaveLen(2))
			Expect(headers[util.AuthorizationHeaderName]).To(Equal(bearerWithAuthToken))
			Expect(headers[util.Dash0DatasetHeaderName]).To(Equal(DatasetCustomTest))
			Expect(dash0OtlpExporter["encoding"]).To(BeNil())
		}, daemonSetAndDeployment)

		DescribeTable("should render a debug exporter in development mode", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				DevelopmentMode: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(2))

			debugExporterRaw := exporters["debug"]
			Expect(debugExporterRaw).ToNot(BeNil())
			debugExporter := debugExporterRaw.(map[string]any)
			Expect(debugExporter).To(HaveLen(0))

			exporter := exporters["otlp_grpc/dash0/default"]
			Expect(exporter).ToNot(BeNil())
			dash0OtlpExporter := exporter.(map[string]any)
			Expect(dash0OtlpExporter).ToNot(BeNil())
			Expect(dash0OtlpExporter["endpoint"]).To(Equal(EndpointDash0Test))
			headersRaw := dash0OtlpExporter["headers"]
			Expect(headersRaw).ToNot(BeNil())
			headers := headersRaw.(map[string]any)
			Expect(headers).To(HaveLen(1))
			Expect(headers[util.AuthorizationHeaderName]).To(Equal(bearerWithAuthToken))
			Expect(headers[util.Dash0DatasetHeaderName]).To(BeNil())
			Expect(dash0OtlpExporter["encoding"]).To(BeNil())

		}, daemonSetAndDeployment)

		DescribeTable("should render a debug exporter with verbosity: detailed when requested", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				DevelopmentMode:        false,
				DebugVerbosityDetailed: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(2))

			debugExporterRaw := exporters["debug"]
			Expect(debugExporterRaw).ToNot(BeNil())
			debugExporter := debugExporterRaw.(map[string]any)
			Expect(debugExporter).To(HaveLen(1))
			Expect(debugExporter["verbosity"]).To(Equal("detailed"))

		}, daemonSetAndDeployment)

		DescribeTable("should not render the pprof extension when not requested", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace:   OperatorNamespace,
				NamePrefix:          namePrefix,
				Exporters:           cmTestSingleDefaultOtlpExporter(),
				EnableProfExtension: false,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			extensionsRaw := collectorConfig["extensions"]
			Expect(extensionsRaw).ToNot(BeNil())
			extensions := extensionsRaw.(map[string]any)
			Expect(maps.Keys(extensions)).ToNot(ContainElement("pprof"))

			serviceExtensions := ReadFromMap(collectorConfig, []string{"service", "extensions"})
			Expect(serviceExtensions).To(Not(BeNil()))
			Expect(serviceExtensions).ToNot(ContainElement("pprof"))
		}, daemonSetAndDeployment)

		DescribeTable("should render the pprof extension when requested", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace:   OperatorNamespace,
				NamePrefix:          namePrefix,
				Exporters:           cmTestSingleDefaultOtlpExporter(),
				EnableProfExtension: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			extensionsRaw := collectorConfig["extensions"]
			Expect(extensionsRaw).ToNot(BeNil())
			extensions := extensionsRaw.(map[string]any)
			Expect(maps.Keys(extensions)).To(ContainElement("pprof"))

			serviceExtensions := ReadFromMap(collectorConfig, []string{"service", "extensions"})
			Expect(serviceExtensions).To(Not(BeNil()))
			Expect(serviceExtensions).To(ContainElement("pprof"))
		}, daemonSetAndDeployment)

		DescribeTable("should render multiple default OTLP exporters (Dash0 + gRPC)", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestDash0AndGrpcExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(2))

			// Verify Dash0 exporter
			dash0Exporter := exporters["otlp_grpc/dash0/default"]
			Expect(dash0Exporter).ToNot(BeNil())
			dash0OtlpExporter := dash0Exporter.(map[string]any)
			Expect(dash0OtlpExporter["endpoint"]).To(Equal(EndpointDash0Test))
			headersRaw := dash0OtlpExporter["headers"]
			Expect(headersRaw).ToNot(BeNil())
			headers := headersRaw.(map[string]any)
			Expect(headers[util.AuthorizationHeaderName]).To(Equal(bearerWithAuthToken))

			// Verify gRPC exporter
			grpcExporter := exporters["otlp_grpc/default"]
			Expect(grpcExporter).ToNot(BeNil())
			grpcOtlpExporter := grpcExporter.(map[string]any)
			Expect(grpcOtlpExporter["endpoint"]).To(Equal(EndpointGrpcTest))
			grpcHeadersRaw := grpcOtlpExporter["headers"]
			Expect(grpcHeadersRaw).ToNot(BeNil())
			grpcHeaders := grpcHeadersRaw.(map[string]any)
			Expect(grpcHeaders["Key"]).To(Equal("Value"))
		}, daemonSetAndDeployment)

		DescribeTable("should render multiple default OTLP exporters (Dash0 + HTTP)", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestDash0AndHttpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(2))

			// Verify Dash0 exporter
			dash0Exporter := exporters["otlp_grpc/dash0/default"]
			Expect(dash0Exporter).ToNot(BeNil())
			dash0OtlpExporter := dash0Exporter.(map[string]any)
			Expect(dash0OtlpExporter["endpoint"]).To(Equal(EndpointDash0Test))

			// Verify HTTP exporter
			httpExporter := exporters["otlp_http/default/proto"]
			Expect(httpExporter).ToNot(BeNil())
			httpOtlpExporter := httpExporter.(map[string]any)
			Expect(httpOtlpExporter["endpoint"]).To(Equal(EndpointHttpTest))
			Expect(httpOtlpExporter["encoding"]).To(Equal("proto"))
			httpHeadersRaw := httpOtlpExporter["headers"]
			Expect(httpHeadersRaw).ToNot(BeNil())
			httpHeaders := httpHeadersRaw.(map[string]any)
			Expect(httpHeaders["Key"]).To(Equal("Value"))
		}, daemonSetAndDeployment)

		DescribeTable("should render multiple default OTLP exporters (Dash0 + gRPC + HTTP)", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestDash0GrpcAndHttpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(3))

			// Verify Dash0 exporter
			dash0Exporter := exporters["otlp_grpc/dash0/default"]
			Expect(dash0Exporter).ToNot(BeNil())
			dash0OtlpExporter := dash0Exporter.(map[string]any)
			Expect(dash0OtlpExporter["endpoint"]).To(Equal(EndpointDash0Test))

			// Verify gRPC exporter
			grpcExporter := exporters["otlp_grpc/default"]
			Expect(grpcExporter).ToNot(BeNil())
			grpcOtlpExporter := grpcExporter.(map[string]any)
			Expect(grpcOtlpExporter["endpoint"]).To(Equal(EndpointGrpcTest))

			// Verify HTTP exporter
			httpExporter := exporters["otlp_http/default/proto"]
			Expect(httpExporter).ToNot(BeNil())
			httpOtlpExporter := httpExporter.(map[string]any)
			Expect(httpOtlpExporter["endpoint"]).To(Equal(EndpointHttpTest))
			Expect(httpOtlpExporter["encoding"]).To(Equal("proto"))
		}, daemonSetAndDeployment)

		DescribeTable("should render gRPC exporter with insecure flag", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestGrpcExporterWithInsecure(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(1))

			// Verify gRPC exporter with insecure flag
			grpcExporter := exporters["otlp_grpc/default"]
			Expect(grpcExporter).ToNot(BeNil())
			grpcOtlpExporter := grpcExporter.(map[string]any)
			Expect(grpcOtlpExporter["endpoint"]).To(Equal(grpcEndpointTest))

			// Verify tls config with insecure = true
			tlsRaw := grpcOtlpExporter["tls"]
			Expect(tlsRaw).ToNot(BeNil())
			tls := tlsRaw.(map[string]any)
			Expect(tls["insecure"]).To(Equal(true))
		}, daemonSetAndDeployment)

		DescribeTable("should render HTTP exporter with insecure endpoint (http://)", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestHttpExporterWithInsecure(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(1))

			// Verify HTTP exporter with insecure endpoint
			httpExporter := exporters["otlp_http/default/proto"]
			Expect(httpExporter).ToNot(BeNil())
			httpOtlpExporter := httpExporter.(map[string]any)
			Expect(httpOtlpExporter["endpoint"]).To(Equal(httpInsecureEndpointTest))
			Expect(httpOtlpExporter["encoding"]).To(Equal("proto"))
		}, daemonSetAndDeployment)

		DescribeTable("should render the tls settings of gRPC and HTTP exporters", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestExportersWithTls(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exporters := collectorConfig["exporters"].(map[string]any)

			grpcExporter := exporters["otlp_grpc/default_0"].(map[string]any)
			Expect(grpcExporter["tls"]).To(Equal(map[string]any{
				"insecure_skip_verify": true,
				"ca_file":              "${env:DASH0_EXPORT_TLS_GRPC_DEFAULT_0_CA_CRT:-}",
				"cert_file":            "${env:DASH0_EXPORT_TLS_GRPC_DEFAULT_0_TLS_CRT:-}",
				"key_file":             "${env:DASH0_EXPORT_TLS_GRPC_DEFAULT_0_TLS_KEY:-}",
				"reload_interval":      "5m",
			}))

			httpExporter := exporters["otlp_http/ns/"+namespace1+"_0/proto"].(map[string]any)
			Expect(httpExporter["tls"]).To(Equal(map[string]any{
				"ca_file": "${env:DASH0_EXPORT_TLS_HTTP_NS_NAMESPACE_1_0_CA_CRT:-}",
			}))
		}, daemonSetAndDeployment)

		DescribeTable("should render Dash0 exporter with keepalive config", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestDash0ExporterWithKeepalive(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)

			dash0Exporter := exporters["otlp_grpc/dash0/default"]
			Expect(dash0Exporter).ToNot(BeNil())
			dash0OtlpExporter := dash0Exporter.(map[string]any)

			keepaliveRaw := dash0OtlpExporter["keepalive"]
			Expect(keepaliveRaw).ToNot(BeNil())
			keepalive := keepaliveRaw.(map[string]any)
			Expect(keepalive["time"]).To(Equal("30s"))
			Expect(keepalive["timeout"]).To(Equal("10s"))
			Expect(keepalive["permit_without_stream"]).To(Equal(true))
		}, daemonSetAndDeployment)

		DescribeTable("should render gRPC exporter with keepalive config", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestGrpcExporterWithKeepalive(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)

			grpcExporter := exporters["otlp_grpc/default"]
			Expect(grpcExporter).ToNot(BeNil())
			grpcOtlpExporter := grpcExporter.(map[string]any)

			keepaliveRaw := grpcOtlpExporter["keepalive"]
			Expect(keepaliveRaw).ToNot(BeNil())
			keepalive := keepaliveRaw.(map[string]any)
			Expect(keepalive["time"]).To(Equal("30s"))
			Expect(keepalive["timeout"]).To(Equal("10s"))
			Expect(keepalive["permit_without_stream"]).To(Equal(true))
		}, daemonSetAndDeployment)

		DescribeTable("should render Dash0 exporter with partial keepalive config", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestDash0ExporterWithPartialKeepalive(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)

			dash0Exporter := exporters["otlp_grpc/dash0/default"]
			Expect(dash0Exporter).ToNot(BeNil())
			dash0OtlpExporter := dash0Exporter.(map[string]any)

			keepaliveRaw := dash0OtlpExporter["keepalive"]
			Expect(keepaliveRaw).ToNot(BeNil())
			keepalive := keepaliveRaw.(map[string]any)
			Expect(keepalive["time"]).To(Equal("60s"))
			Expect(keepalive).ToNot(HaveKey("timeout"))
			Expect(keepalive).ToNot(HaveKey("permit_without_stream"))
		}, daemonSetAndDeployment)

		DescribeTable("should render gRPC exporter with partial keepalive config", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestGrpcExporterWithPartialKeepalive(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)

			grpcExporter := exporters["otlp_grpc/default"]
			Expect(grpcExporter).ToNot(BeNil())
			grpcOtlpExporter := grpcExporter.(map[string]any)

			keepaliveRaw := grpcOtlpExporter["keepalive"]
			Expect(keepaliveRaw).ToNot(BeNil())
			keepalive := keepaliveRaw.(map[string]any)
			Expect(keepalive["time"]).To(Equal("60s"))
			Expect(keepalive).ToNot(HaveKey("timeout"))
			Expect(keepalive).ToNot(HaveKey("permit_without_stream"))
		}, daemonSetAndDeployment)

		DescribeTable("should not render keepalive when not configured", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)

			dash0Exporter := exporters["otlp_grpc/dash0/default"]
			Expect(dash0Exporter).ToNot(BeNil())
			dash0OtlpExporter := dash0Exporter.(map[string]any)
			Expect(dash0OtlpExporter).ToNot(HaveKey("keepalive"))
		}, daemonSetAndDeployment)

		DescribeTable("should render namespaced exporters with keepalive config", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedExportersWithKeepalive(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(3))

			// Default exporter should have no keepalive
			defaultExporter := exporters["otlp_grpc/dash0/default"]
			Expect(defaultExporter).ToNot(BeNil())
			defaultOtlpExporter := defaultExporter.(map[string]any)
			Expect(defaultOtlpExporter).ToNot(HaveKey("keepalive"))

			// Namespaced Dash0 exporter with full keepalive
			dash0ExporterNs1 := exporters["otlp_grpc/dash0/ns/"+namespace1]
			Expect(dash0ExporterNs1).ToNot(BeNil())
			dash0OtlpExporterNs1 := dash0ExporterNs1.(map[string]any)
			keepaliveRaw := dash0OtlpExporterNs1["keepalive"]
			Expect(keepaliveRaw).ToNot(BeNil())
			keepalive := keepaliveRaw.(map[string]any)
			Expect(keepalive["time"]).To(Equal("30s"))
			Expect(keepalive["timeout"]).To(Equal("10s"))
			Expect(keepalive["permit_without_stream"]).To(Equal(true))

			// Namespaced gRPC exporter with partial keepalive
			grpcExporterNs2 := exporters["otlp_grpc/ns/"+namespace2]
			Expect(grpcExporterNs2).ToNot(BeNil())
			grpcOtlpExporterNs2 := grpcExporterNs2.(map[string]any)
			keepaliveRaw2 := grpcOtlpExporterNs2["keepalive"]
			Expect(keepaliveRaw2).ToNot(BeNil())
			keepalive2 := keepaliveRaw2.(map[string]any)
			Expect(keepalive2["time"]).To(Equal("45s"))
			Expect(keepalive2).ToNot(HaveKey("timeout"))
			Expect(keepalive2).ToNot(HaveKey("permit_without_stream"))
		}, daemonSetAndDeployment)

		DescribeTable("should always render balancer_name: pick_first on the Dash0 exporter", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)

			dash0Exporter := exporters["otlp_grpc/dash0/default"]
			Expect(dash0Exporter).ToNot(BeNil())
			dash0OtlpExporter := dash0Exporter.(map[string]any)
			Expect(dash0OtlpExporter["balancer_name"]).To(Equal("pick_first"))
		}, daemonSetAndDeployment)

		DescribeTable("should render balancer_name on gRPC exporter when configured", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestGrpcExporterWithBalancerName(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)

			grpcExporter := exporters["otlp_grpc/default"]
			Expect(grpcExporter).ToNot(BeNil())
			grpcOtlpExporter := grpcExporter.(map[string]any)
			Expect(grpcOtlpExporter["balancer_name"]).To(Equal("pick_first"))
		}, daemonSetAndDeployment)

		DescribeTable("should not render balancer_name on gRPC exporter when not configured", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestGrpcExporterWithKeepalive(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)

			grpcExporter := exporters["otlp_grpc/default"]
			Expect(grpcExporter).ToNot(BeNil())
			grpcOtlpExporter := grpcExporter.(map[string]any)
			Expect(grpcOtlpExporter).ToNot(HaveKey("balancer_name"))
		}, daemonSetAndDeployment)

		DescribeTable("should render balancer_name in namespaced exporters", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedExportersWithBalancerName(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)

			// Default Dash0 exporter always pick_first
			defaultDash0 := exporters["otlp_grpc/dash0/default"].(map[string]any)
			Expect(defaultDash0["balancer_name"]).To(Equal("pick_first"))

			// Namespaced gRPC exporter with the configured value
			grpcNs1 := exporters["otlp_grpc/ns/"+namespace1].(map[string]any)
			Expect(grpcNs1["balancer_name"]).To(Equal("pick_first"))
		}, daemonSetAndDeployment)

		DescribeTable("should render namespaced OTLP exporters", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(3))

			// Verify default Dash0 exporter
			dash0Exporter := exporters["otlp_grpc/dash0/default"]
			Expect(dash0Exporter).ToNot(BeNil())

			// Verify namespaced gRPC exporter for namespace1
			grpcExporterNs1 := exporters["otlp_grpc/ns/"+namespace1]
			Expect(grpcExporterNs1).ToNot(BeNil())
			grpcOtlpExporter := grpcExporterNs1.(map[string]any)
			Expect(grpcOtlpExporter["endpoint"]).To(Equal(EndpointGrpcTest))

			// Verify namespaced HTTP exporter for namespace2
			httpExporterNs2 := exporters["otlp_http/ns/"+namespace2+"/proto"]
			Expect(httpExporterNs2).ToNot(BeNil())
			httpOtlpExporter := httpExporterNs2.(map[string]any)
			Expect(httpOtlpExporter["endpoint"]).To(Equal(EndpointHttpTest))
			Expect(httpOtlpExporter["encoding"]).To(Equal("proto"))
		}, daemonSetAndDeployment)

		DescribeTable("should render multiple namespaced OTLP exporters", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMultipleNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(4))

			// Verify default Dash0 exporter
			dash0Exporter := exporters["otlp_grpc/dash0/default"]
			Expect(dash0Exporter).ToNot(BeNil())

			// Verify namespace1 has both gRPC and HTTP exporters
			grpcExporterNs1 := exporters["otlp_grpc/ns/"+namespace1]
			Expect(grpcExporterNs1).ToNot(BeNil())

			httpExporterNs1 := exporters["otlp_http/ns/"+namespace1+"/proto"]
			Expect(httpExporterNs1).ToNot(BeNil())

			// Verify namespace2 has a Dash0 exporter
			dash0ExporterNs2 := exporters["otlp_grpc/dash0/ns/"+namespace2]
			Expect(dash0ExporterNs2).ToNot(BeNil())
			dash0OtlpExporter := dash0ExporterNs2.(map[string]any)
			Expect(dash0OtlpExporter["endpoint"]).To(Equal(EndpointDash0TestAlternative))
		}, daemonSetAndDeployment)

		DescribeTable("should render two Dash0 default exporters from multiple Exports entries", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMultipleDefaultDash0Exporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(2))

			// Verify first Dash0 exporter
			dash0Exporter1 := exporters["otlp_grpc/dash0/default_0"]
			Expect(dash0Exporter1).ToNot(BeNil())
			dash0OtlpExporter1 := dash0Exporter1.(map[string]any)
			Expect(dash0OtlpExporter1["endpoint"]).To(Equal(EndpointDash0Test))
			headers1 := dash0OtlpExporter1["headers"].(map[string]any)
			Expect(headers1[util.AuthorizationHeaderName]).To(
				Equal(fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefaultIndexed(0))))

			// Verify second Dash0 exporter (different endpoint and auth)
			dash0Exporter2 := exporters["otlp_grpc/dash0/default_1"]
			Expect(dash0Exporter2).ToNot(BeNil())
			dash0OtlpExporter2 := dash0Exporter2.(map[string]any)
			Expect(dash0OtlpExporter2["endpoint"]).To(Equal(EndpointDash0TestAlternative))
			headers2 := dash0OtlpExporter2["headers"].(map[string]any)
			Expect(headers2[util.AuthorizationHeaderName]).To(
				Equal(fmt.Sprintf("Bearer ${env:%s}", authEnvVarNameDefaultIndexed(1))))
		}, daemonSetAndDeployment)

		DescribeTable("should render mixed default exporters from multiple Exports entries (Dash0 + gRPC + HTTP)", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMultipleExportsDefaultMixed(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			Expect(exporters).To(HaveLen(3))

			// Verify Dash0 exporter (index 0)
			dash0Exporter := exporters["otlp_grpc/dash0/default_0"]
			Expect(dash0Exporter).ToNot(BeNil())
			dash0OtlpExporter := dash0Exporter.(map[string]any)
			Expect(dash0OtlpExporter["endpoint"]).To(Equal(EndpointDash0Test))

			// Verify gRPC exporter (index 1)
			grpcExporter := exporters["otlp_grpc/default_1"]
			Expect(grpcExporter).ToNot(BeNil())
			grpcOtlpExporter := grpcExporter.(map[string]any)
			Expect(grpcOtlpExporter["endpoint"]).To(Equal(EndpointGrpcTest))

			// Verify HTTP exporter (index 2)
			httpExporter := exporters["otlp_http/default_2/proto"]
			Expect(httpExporter).ToNot(BeNil())
			httpOtlpExporter := httpExporter.(map[string]any)
			Expect(httpOtlpExporter["endpoint"]).To(Equal(EndpointHttpTest))
			Expect(httpOtlpExporter["encoding"]).To(Equal("proto"))
		}, daemonSetAndDeployment)

		It("should list all default exporters in the default export pipeline [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMultipleExportsDefaultMixed(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// All three exporters should be in the traces/export/default pipeline
			tracesExportDefaultExporters := readPipelineExporters(pipelines, "traces/export/default")
			Expect(tracesExportDefaultExporters).To(ContainElement("otlp_grpc/dash0/default_0"))
			Expect(tracesExportDefaultExporters).To(ContainElement("otlp_grpc/default_1"))
			Expect(tracesExportDefaultExporters).To(ContainElement("otlp_http/default_2/proto"))

			// All three exporters should be in the metrics/export/default pipeline
			metricsExportDefaultExporters := readPipelineExporters(pipelines, "metrics/export/default")
			Expect(metricsExportDefaultExporters).To(ContainElement("otlp_grpc/dash0/default_0"))
			Expect(metricsExportDefaultExporters).To(ContainElement("otlp_grpc/default_1"))
			Expect(metricsExportDefaultExporters).To(ContainElement("otlp_http/default_2/proto"))

			// All three exporters should be in the logs/export/default pipeline
			logsExportDefaultExporters := readPipelineExporters(pipelines, "logs/export/default")
			Expect(logsExportDefaultExporters).To(ContainElement("otlp_grpc/dash0/default_0"))
			Expect(logsExportDefaultExporters).To(ContainElement("otlp_grpc/default_1"))
			Expect(logsExportDefaultExporters).To(ContainElement("otlp_http/default_2/proto"))
		})

		It("derives the memory_limiter thresholds from the collector memory limit [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace:             OperatorNamespace,
				NamePrefix:                    namePrefix,
				Exporters:                     cmTestMultipleExportsDefaultMixed(),
				DaemonSetCollectorMemoryLimit: resource.MustParse("500Mi"),
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			config := configMap.Data["config.yaml"]
			Expect(config).To(ContainSubstring("limit_mib: 404"))
			Expect(config).To(ContainSubstring("spike_limit_mib: 32"))
			Expect(config).NotTo(ContainSubstring("limit_percentage"))
		})

		It("falls back to the percentage memory_limiter when no memory limit is set [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMultipleExportsDefaultMixed(),
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			config := configMap.Data["config.yaml"]
			Expect(config).To(ContainSubstring("limit_percentage: 80"))
			Expect(config).To(ContainSubstring("spike_limit_percentage: 25"))
			Expect(config).NotTo(ContainSubstring("limit_mib"))
		})

		It("should list all default exporters in the default export pipeline [Deployment]", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMultipleExportsDefaultMixed(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, defaultNamespacesWithEventCollection, nil, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// All three exporters should be in the metrics/export/default pipeline
			metricsExportDefaultExporters := readPipelineExporters(pipelines, "metrics/export/default")
			Expect(metricsExportDefaultExporters).To(ContainElement("otlp_grpc/dash0/default_0"))
			Expect(metricsExportDefaultExporters).To(ContainElement("otlp_grpc/default_1"))
			Expect(metricsExportDefaultExporters).To(ContainElement("otlp_http/default_2/proto"))

			// All three exporters should be in the logs/export/default pipeline
			logsExportDefaultExporters := readPipelineExporters(pipelines, "logs/export/default")
			Expect(logsExportDefaultExporters).To(ContainElement("otlp_grpc/dash0/default_0"))
			Expect(logsExportDefaultExporters).To(ContainElement("otlp_grpc/default_1"))
			Expect(logsExportDefaultExporters).To(ContainElement("otlp_http/default_2/proto"))
		})

		DescribeTable("should render namespaced exporters with multiple Exports entries per namespace", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMultipleExportsWithNamespacedMultiExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			exportersRaw := collectorConfig["exporters"]
			Expect(exportersRaw).ToNot(BeNil())
			exporters := exportersRaw.(map[string]any)
			// 1 default + 2 for namespace1 + 2 for namespace2 = 5
			Expect(exporters).To(HaveLen(5))

			// Verify default exporter
			defaultExporter := exporters["otlp_grpc/dash0/default_0"]
			Expect(defaultExporter).ToNot(BeNil())

			// Verify namespace-1 exporters (Dash0 + gRPC)
			dash0ExporterNs1 := exporters["otlp_grpc/dash0/ns/"+namespace1+"_0"]
			Expect(dash0ExporterNs1).ToNot(BeNil())
			dash0OtlpExporterNs1 := dash0ExporterNs1.(map[string]any)
			Expect(dash0OtlpExporterNs1["endpoint"]).To(Equal(EndpointDash0Test))

			grpcExporterNs1 := exporters["otlp_grpc/ns/"+namespace1+"_1"]
			Expect(grpcExporterNs1).ToNot(BeNil())
			grpcOtlpExporterNs1 := grpcExporterNs1.(map[string]any)
			Expect(grpcOtlpExporterNs1["endpoint"]).To(Equal(EndpointGrpcTest))

			// Verify namespace-2 exporters (HTTP + Dash0)
			httpExporterNs2 := exporters["otlp_http/ns/"+namespace2+"_0/proto"]
			Expect(httpExporterNs2).ToNot(BeNil())
			httpOtlpExporterNs2 := httpExporterNs2.(map[string]any)
			Expect(httpOtlpExporterNs2["endpoint"]).To(Equal(EndpointHttpTest))

			dash0ExporterNs2 := exporters["otlp_grpc/dash0/ns/"+namespace2+"_1"]
			Expect(dash0ExporterNs2).ToNot(BeNil())
			dash0OtlpExporterNs2 := dash0ExporterNs2.(map[string]any)
			Expect(dash0OtlpExporterNs2["endpoint"]).To(Equal(EndpointDash0TestAlternative))
		}, daemonSetAndDeployment)

		It("should list all namespaced exporters in namespace-specific export pipelines [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMultipleExportsWithNamespacedMultiExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// namespace-1 pipelines should include both Dash0 and gRPC exporters
			tracesExportNs1Exporters := readPipelineExporters(pipelines, "traces/export/ns/"+namespace1)
			Expect(tracesExportNs1Exporters).To(ContainElement("otlp_grpc/dash0/ns/" + namespace1 + "_0"))
			Expect(tracesExportNs1Exporters).To(ContainElement("otlp_grpc/ns/" + namespace1 + "_1"))

			metricsExportNs1Exporters := readPipelineExporters(pipelines, "metrics/export/ns/"+namespace1)
			Expect(metricsExportNs1Exporters).To(ContainElement("otlp_grpc/dash0/ns/" + namespace1 + "_0"))
			Expect(metricsExportNs1Exporters).To(ContainElement("otlp_grpc/ns/" + namespace1 + "_1"))

			logsExportNs1Exporters := readPipelineExporters(pipelines, "logs/export/ns/"+namespace1)
			Expect(logsExportNs1Exporters).To(ContainElement("otlp_grpc/dash0/ns/" + namespace1 + "_0"))
			Expect(logsExportNs1Exporters).To(ContainElement("otlp_grpc/ns/" + namespace1 + "_1"))

			// namespace-2 pipelines should include both HTTP and Dash0 exporters
			tracesExportNs2Exporters := readPipelineExporters(pipelines, "traces/export/ns/"+namespace2)
			Expect(tracesExportNs2Exporters).To(ContainElement("otlp_http/ns/" + namespace2 + "_0/proto"))
			Expect(tracesExportNs2Exporters).To(ContainElement("otlp_grpc/dash0/ns/" + namespace2 + "_1"))

			metricsExportNs2Exporters := readPipelineExporters(pipelines, "metrics/export/ns/"+namespace2)
			Expect(metricsExportNs2Exporters).To(ContainElement("otlp_http/ns/" + namespace2 + "_0/proto"))
			Expect(metricsExportNs2Exporters).To(ContainElement("otlp_grpc/dash0/ns/" + namespace2 + "_1"))

			logsExportNs2Exporters := readPipelineExporters(pipelines, "logs/export/ns/"+namespace2)
			Expect(logsExportNs2Exporters).To(ContainElement("otlp_http/ns/" + namespace2 + "_0/proto"))
			Expect(logsExportNs2Exporters).To(ContainElement("otlp_grpc/dash0/ns/" + namespace2 + "_1"))
		})

		It("should list all namespaced exporters in namespace-specific export pipelines [Deployment]", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMultipleExportsWithNamespacedMultiExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, defaultNamespacesWithEventCollection, nil, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// namespace-1 pipelines should include both Dash0 and gRPC exporters
			metricsExportNs1Exporters := readPipelineExporters(pipelines, "metrics/export/ns/"+namespace1)
			Expect(metricsExportNs1Exporters).To(ContainElement("otlp_grpc/dash0/ns/" + namespace1 + "_0"))
			Expect(metricsExportNs1Exporters).To(ContainElement("otlp_grpc/ns/" + namespace1 + "_1"))

			logsExportNs1Exporters := readPipelineExporters(pipelines, "logs/export/ns/"+namespace1)
			Expect(logsExportNs1Exporters).To(ContainElement("otlp_grpc/dash0/ns/" + namespace1 + "_0"))
			Expect(logsExportNs1Exporters).To(ContainElement("otlp_grpc/ns/" + namespace1 + "_1"))

			// namespace-2 pipelines should include both HTTP and Dash0 exporters
			metricsExportNs2Exporters := readPipelineExporters(pipelines, "metrics/export/ns/"+namespace2)
			Expect(metricsExportNs2Exporters).To(ContainElement("otlp_http/ns/" + namespace2 + "_0/proto"))
			Expect(metricsExportNs2Exporters).To(ContainElement("otlp_grpc/dash0/ns/" + namespace2 + "_1"))

			logsExportNs2Exporters := readPipelineExporters(pipelines, "logs/export/ns/"+namespace2)
			Expect(logsExportNs2Exporters).To(ContainElement("otlp_http/ns/" + namespace2 + "_0/proto"))
			Expect(logsExportNs2Exporters).To(ContainElement("otlp_grpc/dash0/ns/" + namespace2 + "_1"))
		})

		It("should render routing connectors when namespaced exporters are configured [DaemonSet])", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			// Verify routing connectors are created
			connectorsRaw := collectorConfig["connectors"]
			Expect(connectorsRaw).ToNot(BeNil())
			connectors := connectorsRaw.(map[string]any)

			// Verify routing connector for traces
			routingTracesRaw := connectors["routing/traces"]
			Expect(routingTracesRaw).ToNot(BeNil())
			routingTraces := routingTracesRaw.(map[string]any)
			Expect(routingTraces["error_mode"]).To(Equal("ignore"))
			defaultPipelinesTraces := routingTraces["default_pipelines"].([]any)
			Expect(defaultPipelinesTraces).To(ContainElement("traces/export/default"))

			// Verify routing connector for metrics
			routingMetricsRaw := connectors["routing/metrics"]
			Expect(routingMetricsRaw).ToNot(BeNil())
			routingMetrics := routingMetricsRaw.(map[string]any)
			Expect(routingMetrics["error_mode"]).To(Equal("ignore"))
			defaultPipelinesMetrics := routingMetrics["default_pipelines"].([]any)
			Expect(defaultPipelinesMetrics).To(ContainElement("metrics/export/default"))

			// Verify routing connector for logs
			routingLogsRaw := connectors["routing/logs"]
			Expect(routingLogsRaw).ToNot(BeNil())
			routingLogs := routingLogsRaw.(map[string]any)
			Expect(routingLogs["error_mode"]).To(Equal("ignore"))
			defaultPipelinesLogs := routingLogs["default_pipelines"].([]any)
			Expect(defaultPipelinesLogs).To(ContainElement("logs/export/default"))
		})

		It("should render routing connectors when namespaced exporters are configured [Deployment])", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, defaultNamespacesWithEventCollection, nil, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			// Verify routing connectors are created
			connectorsRaw := collectorConfig["connectors"]
			Expect(connectorsRaw).ToNot(BeNil())
			connectors := connectorsRaw.(map[string]any)

			// Verify routing connector for metrics
			routingMetricsRaw := connectors["routing/metrics"]
			Expect(routingMetricsRaw).ToNot(BeNil())
			routingMetrics := routingMetricsRaw.(map[string]any)
			Expect(routingMetrics["error_mode"]).To(Equal("ignore"))
			defaultPipelinesMetrics := routingMetrics["default_pipelines"].([]any)
			Expect(defaultPipelinesMetrics).To(ContainElement("metrics/export/default"))

			// Verify routing connector for logs
			routingLogsRaw := connectors["routing/logs"]
			Expect(routingLogsRaw).ToNot(BeNil())
			routingLogs := routingLogsRaw.(map[string]any)
			Expect(routingLogs["error_mode"]).To(Equal("ignore"))
			defaultPipelinesLogs := routingLogs["default_pipelines"].([]any)
			Expect(defaultPipelinesLogs).To(ContainElement("logs/export/default"))
		})

		It("should not render profiling pipelines or connectors when profiling is disabled [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				ProfilingEnabled:  false,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			connectors := collectorConfig["connectors"].(map[string]any)
			Expect(connectors).ToNot(HaveKey("forward/profiles-processors"))
			Expect(connectors).ToNot(HaveKey("forward/profiles-default-exporter"))

			pipelines := readPipelines(collectorConfig)
			for pipelineName := range pipelines {
				Expect(pipelineName).ToNot(HavePrefix("profiles"))
			}
		})

		It("should render profiling pipelines and connectors when profiling is enabled [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				ProfilingEnabled:  true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			connectors := collectorConfig["connectors"].(map[string]any)
			Expect(connectors).To(HaveKey("forward/profiles-processors"))
			Expect(connectors).To(HaveKey("forward/profiles-default-exporter"))

			pipelines := readPipelines(collectorConfig)

			// Verify the profiles intake pipeline
			profilesReceivers := readPipelineReceivers(pipelines, "profiles")
			Expect(profilesReceivers).To(ContainElement("otlp"))
			profilesExporters := readPipelineExporters(pipelines, "profiles")
			Expect(profilesExporters).To(ContainElement("forward/profiles-processors"))

			// Verify the profiles/common-processors pipeline
			commonProcessors := readPipelineProcessors(pipelines, "profiles/common-processors")
			Expect(commonProcessors).To(ContainElement("memory_limiter"))
			Expect(commonProcessors).To(ContainElement("resource_detection"))
			Expect(commonProcessors).To(ContainElement("k8s_attributes/profiles"))
			Expect(commonProcessors).ToNot(ContainElement("k8s_attributes"))
			Expect(commonProcessors).To(ContainElement("transform/resources"))
			commonExporters := readPipelineExporters(pipelines, "profiles/common-processors")
			Expect(commonExporters).To(ContainElement("forward/profiles-default-exporter"))

			// Verify the profiles/export/default pipeline
			defaultExporters := readPipelineExporters(pipelines, "profiles/export/default")
			Expect(defaultExporters).To(ContainElement("otlp_grpc/dash0/default"))
		})

		It("should isolate all eBPF agent signals while preserving downstream processing across the configuration matrix", func() {
			for _, entry := range collectorConfigMatrix() {
				By(entry.name)
				configMap, err := assembleDaemonSetCollectorConfigMap(&entry.config, entry.monitoredNamespaces,
					entry.namespacesWithLogCollection, entry.namespacesWithPrometheusScraping, entry.filters, entry.transforms,
					entry.targetAllocatorMtlsConfig, false)
				Expect(err).ToNot(HaveOccurred())
				collectorConfig := parseConfigMapContent(configMap)
				receivers := collectorConfig["receivers"].(map[string]any)
				connectors := collectorConfig["connectors"].(map[string]any)
				pipelines := readPipelines(collectorConfig)
				Expect(receivers).ToNot(HaveKey("otlp/ebpf-profiler"))
				endpoint := "${env:K8S_POD_IP}:4317"
				if entry.config.IsIPv6Cluster {
					endpoint = "[${env:K8S_POD_IP}]:4317"
				}
				Expect(ReadFromMap(receivers, []string{"otlp", "protocols", "grpc", "endpoint"})).
					To(Equal(endpoint))
				if entry.config.ProfilingEnabled {
					Expect(readPipelineReceivers(pipelines, "profiles")).To(ConsistOf("otlp"))
				} else {
					Expect(pipelines).ToNot(HaveKey("profiles"))
				}
				for _, signal := range []string{"traces", "metrics", "logs"} {
					agentPipeline := signal + "/ebpf-profiler"
					commonPipeline := signal + "/common-processors"
					sourceRouter := "routing/" + signal + "-source"
					commonProcessors := readPipelineProcessors(pipelines, commonPipeline)
					Expect(slices.Index(commonProcessors, any("filter/profiler-source"))).To(BeNumerically(">=", 0))
					Expect(slices.Index(commonProcessors, any("filter/profiler-source"))).To(
						BeNumerically("<", slices.Index(commonProcessors, any("k8s_attributes"))))
					processor := collectorConfig["processors"].(map[string]any)["filter/profiler-source"]
					Expect(ReadFromMap(processor.(map[string]any), []string{signal, "resource"})).To(
						ConsistOf(`attributes["parca.agent"] == "true"`))
					if !entry.config.EbpfProfilerEnabled {
						Expect(connectors).ToNot(HaveKey(sourceRouter))
						Expect(pipelines).ToNot(HaveKey(signal + "/route-source"))
						Expect(pipelines).ToNot(HaveKey(agentPipeline))
						Expect(readPipelineReceivers(pipelines, commonPipeline)).To(ConsistOf("forward/" + signal + "-processors"))
						continue
					}
					Expect(readPipelineReceivers(pipelines, signal+"/route-source")).To(ConsistOf("forward/" + signal + "-processors"))
					Expect(readPipelineProcessors(pipelines, signal+"/route-source")).To(BeEmpty())
					Expect(readPipelineExporters(pipelines, signal+"/route-source")).To(ConsistOf(sourceRouter))
					Expect(connectors[sourceRouter]).To(Equal(map[string]any{
						"default_pipelines": []any{commonPipeline},
						"error_mode":        "ignore",
						"table": []any{map[string]any{
							"context": "resource", "condition": `attributes["parca.agent"] == "true"`,
							"pipelines": []any{agentPipeline},
						}},
					}))
					Expect(readPipelineReceivers(pipelines, agentPipeline)).To(ConsistOf(sourceRouter))
					Expect(readPipelineReceivers(pipelines, commonPipeline)).To(ConsistOf(sourceRouter))
					processors := readPipelineProcessors(pipelines, agentPipeline)
					Expect(processors).To(ContainElement("k8s_attributes/profiles"))
					Expect(processors).ToNot(ContainElement("k8s_attributes"))
					Expect(processors).ToNot(ContainElement("filter/profiler-source"))
					remaining := func(processors []any) []any {
						return slices.DeleteFunc(slices.Clone(processors), func(processor any) bool {
							return processor == "memory_limiter" || processor == "k8s_attributes" ||
								processor == "k8s_attributes/profiles" || processor == "filter/profiler-source"
						})
					}
					Expect(remaining(processors)).To(Equal(remaining(readPipelineProcessors(pipelines, commonPipeline))))
					Expect(readPipelineExporters(pipelines, agentPipeline)).To(
						Equal(readPipelineExporters(pipelines, commonPipeline)))
					Expect(readPipelineProcessors(pipelines, commonPipeline)).To(ContainElement("k8s_attributes"))
				}
			}
		})

		It("should render k8s_attributes/profiles without connection pod association and with container.id [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				ProfilingEnabled:  true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			// Verify k8s_attributes/profiles processor exists
			k8sAttrProfilesRaw := ReadFromMap(collectorConfig, []string{"processors", "k8s_attributes/profiles"})
			Expect(k8sAttrProfilesRaw).ToNot(BeNil())
			k8sAttrProfiles := k8sAttrProfilesRaw.(map[string]any)

			// Verify pod_association has container.id first, then k8s.pod.ip and k8s.pod.uid, and no connection
			podAssociation := k8sAttrProfiles["pod_association"].([]any)
			podAssocSources := make([]string, 0)
			for _, assoc := range podAssociation {
				sources := assoc.(map[string]any)["sources"].([]any)
				for _, src := range sources {
					srcMap := src.(map[string]any)
					from := srcMap["from"].(string)
					if from == "connection" {
						podAssocSources = append(podAssocSources, "connection")
					} else if name, ok := srcMap["name"]; ok {
						podAssocSources = append(podAssocSources, name.(string))
					}
				}
			}
			Expect(podAssocSources).To(Equal([]string{"container.id", "k8s.pod.ip", "k8s.pod.uid"}))

			// Verify the base k8s_attributes processor has connection but no container.id
			k8sAttrRaw := ReadFromMap(collectorConfig, []string{"processors", "k8s_attributes"})
			Expect(k8sAttrRaw).ToNot(BeNil())
			k8sAttr := k8sAttrRaw.(map[string]any)
			basePodAssociation := k8sAttr["pod_association"].([]any)
			basePodAssocSources := make([]string, 0)
			for _, assoc := range basePodAssociation {
				sources := assoc.(map[string]any)["sources"].([]any)
				for _, src := range sources {
					srcMap := src.(map[string]any)
					from := srcMap["from"].(string)
					if from == "connection" {
						basePodAssocSources = append(basePodAssocSources, "connection")
					} else if name, ok := srcMap["name"]; ok {
						basePodAssocSources = append(basePodAssocSources, name.(string))
					}
				}
			}
			Expect(basePodAssocSources).To(ContainElement("connection"))
			Expect(basePodAssocSources).ToNot(ContainElement("container.id"))
		})

		It("should omit resource-only agent association when profiling is disabled [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				ProfilingEnabled:  false,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			processors := collectorConfig["processors"].(map[string]any)
			Expect(processors).ToNot(HaveKey("k8s_attributes/profiles"))
			Expect(processors).To(HaveKey("k8s_attributes"))
			Expect(readPipelines(collectorConfig)).ToNot(HaveKey("profiles"))
		})

		It("should export profiles via the default exporters even with namespaced exporters [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				ProfilingEnabled:  true,
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			// The routing connector does not support profiles, only the other signals are routed per namespace.
			connectors := collectorConfig["connectors"].(map[string]any)
			Expect(connectors).ToNot(HaveKey("routing/profiles"))
			Expect(connectors).To(HaveKey("routing/traces"))

			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineExporters(pipelines, "profiles/common-processors")).To(
				ConsistOf("forward/profiles-default-exporter"))
			Expect(readPipelineReceivers(pipelines, "profiles/export/default")).To(
				ConsistOf("forward/profiles-default-exporter"))
			Expect(readPipelineExporters(pipelines, "profiles/export/default")).To(
				ConsistOf("otlp_grpc/dash0/default"))
			for pipelineName := range pipelines {
				Expect(pipelineName).ToNot(HavePrefix("profiles/export/ns/"))
			}
		})

		It("should render routing table entries with correct namespace conditions [DaemonSet])", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			connectorsRaw := collectorConfig["connectors"]
			Expect(connectorsRaw).ToNot(BeNil())
			connectors := connectorsRaw.(map[string]any)

			// Verify routing table entries for traces
			routingTraces := connectors["routing/traces"].(map[string]any)
			tracesTable := routingTraces["table"].([]any)
			Expect(tracesTable).To(HaveLen(2)) // namespace1 and namespace2
			verifyRoutingTableEntry(tracesTable, namespace1, "traces/export/ns/"+namespace1)
			verifyRoutingTableEntry(tracesTable, namespace2, "traces/export/ns/"+namespace2)

			// Verify routing table entries for metrics
			routingMetrics := connectors["routing/metrics"].(map[string]any)
			metricsTable := routingMetrics["table"].([]any)
			Expect(metricsTable).To(HaveLen(2))
			verifyRoutingTableEntry(metricsTable, namespace1, "metrics/export/ns/"+namespace1)
			verifyRoutingTableEntry(metricsTable, namespace2, "metrics/export/ns/"+namespace2)

			// Verify routing table entries for logs
			routingLogs := connectors["routing/logs"].(map[string]any)
			logsTable := routingLogs["table"].([]any)
			Expect(logsTable).To(HaveLen(2))
			verifyRoutingTableEntry(logsTable, namespace1, "logs/export/ns/"+namespace1)
			verifyRoutingTableEntry(logsTable, namespace2, "logs/export/ns/"+namespace2)
		})

		It("should render routing table entries with correct namespace conditions [Deployment])", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, defaultNamespacesWithEventCollection, nil, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			connectorsRaw := collectorConfig["connectors"]
			Expect(connectorsRaw).ToNot(BeNil())
			connectors := connectorsRaw.(map[string]any)

			// Verify routing table entries for metrics
			routingMetrics := connectors["routing/metrics"].(map[string]any)
			metricsTable := routingMetrics["table"].([]any)
			Expect(metricsTable).To(HaveLen(2))
			verifyRoutingTableEntry(metricsTable, namespace1, "metrics/export/ns/"+namespace1)
			verifyRoutingTableEntry(metricsTable, namespace2, "metrics/export/ns/"+namespace2)

			// Verify routing table entries for logs
			routingLogs := connectors["routing/logs"].(map[string]any)
			logsTable := routingLogs["table"].([]any)
			Expect(logsTable).To(HaveLen(2))
			verifyRoutingTableEntry(logsTable, namespace1, "logs/export/ns/"+namespace1)
			verifyRoutingTableEntry(logsTable, namespace2, "logs/export/ns/"+namespace2)
		})

		It("should render namespace-specific export pipelines [DaemonSet])", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// Verify namespace-specific traces export pipelines
			tracesExportNs1Receivers := readPipelineReceivers(pipelines, "traces/export/ns/"+namespace1)
			Expect(tracesExportNs1Receivers).To(ContainElement("routing/traces"))
			tracesExportNs1Exporters := readPipelineExporters(pipelines, "traces/export/ns/"+namespace1)
			Expect(tracesExportNs1Exporters).To(ContainElement("otlp_grpc/ns/" + namespace1))

			tracesExportNs2Receivers := readPipelineReceivers(pipelines, "traces/export/ns/"+namespace2)
			Expect(tracesExportNs2Receivers).To(ContainElement("routing/traces"))
			tracesExportNs2Exporters := readPipelineExporters(pipelines, "traces/export/ns/"+namespace2)
			Expect(tracesExportNs2Exporters).To(ContainElement("otlp_http/ns/" + namespace2 + "/proto"))

			// Verify namespace-specific metrics export pipelines
			metricsExportNs1Receivers := readPipelineReceivers(pipelines, "metrics/export/ns/"+namespace1)
			Expect(metricsExportNs1Receivers).To(ContainElement("routing/metrics"))
			metricsExportNs1Exporters := readPipelineExporters(pipelines, "metrics/export/ns/"+namespace1)
			Expect(metricsExportNs1Exporters).To(ContainElement("otlp_grpc/ns/" + namespace1))

			metricsExportNs2Receivers := readPipelineReceivers(pipelines, "metrics/export/ns/"+namespace2)
			Expect(metricsExportNs2Receivers).To(ContainElement("routing/metrics"))
			metricsExportNs2Exporters := readPipelineExporters(pipelines, "metrics/export/ns/"+namespace2)
			Expect(metricsExportNs2Exporters).To(ContainElement("otlp_http/ns/" + namespace2 + "/proto"))

			// Verify namespace-specific logs export pipelines
			logsExportNs1Receivers := readPipelineReceivers(pipelines, "logs/export/ns/"+namespace1)
			Expect(logsExportNs1Receivers).To(ContainElement("routing/logs"))
			logsExportNs1Exporters := readPipelineExporters(pipelines, "logs/export/ns/"+namespace1)
			Expect(logsExportNs1Exporters).To(ContainElement("otlp_grpc/ns/" + namespace1))

			logsExportNs2Receivers := readPipelineReceivers(pipelines, "logs/export/ns/"+namespace2)
			Expect(logsExportNs2Receivers).To(ContainElement("routing/logs"))
			logsExportNs2Exporters := readPipelineExporters(pipelines, "logs/export/ns/"+namespace2)
			Expect(logsExportNs2Exporters).To(ContainElement("otlp_http/ns/" + namespace2 + "/proto"))
		})

		It("should render namespace-specific export pipelines [Deployment])", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, defaultNamespacesWithEventCollection, nil, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// Verify namespace-specific metrics export pipelines
			metricsExportNs1Receivers := readPipelineReceivers(pipelines, "metrics/export/ns/"+namespace1)
			Expect(metricsExportNs1Receivers).To(ContainElement("routing/metrics"))
			metricsExportNs1Exporters := readPipelineExporters(pipelines, "metrics/export/ns/"+namespace1)
			Expect(metricsExportNs1Exporters).To(ContainElement("otlp_grpc/ns/" + namespace1))

			metricsExportNs2Receivers := readPipelineReceivers(pipelines, "metrics/export/ns/"+namespace2)
			Expect(metricsExportNs2Receivers).To(ContainElement("routing/metrics"))
			metricsExportNs2Exporters := readPipelineExporters(pipelines, "metrics/export/ns/"+namespace2)
			Expect(metricsExportNs2Exporters).To(ContainElement("otlp_http/ns/" + namespace2 + "/proto"))

			// Verify namespace-specific logs export pipelines
			logsExportNs1Receivers := readPipelineReceivers(pipelines, "logs/export/ns/"+namespace1)
			Expect(logsExportNs1Receivers).To(ContainElement("routing/logs"))
			logsExportNs1Exporters := readPipelineExporters(pipelines, "logs/export/ns/"+namespace1)
			Expect(logsExportNs1Exporters).To(ContainElement("otlp_grpc/ns/" + namespace1))

			logsExportNs2Receivers := readPipelineReceivers(pipelines, "logs/export/ns/"+namespace2)
			Expect(logsExportNs2Receivers).To(ContainElement("routing/logs"))
			logsExportNs2Exporters := readPipelineExporters(pipelines, "logs/export/ns/"+namespace2)
			Expect(logsExportNs2Exporters).To(ContainElement("otlp_http/ns/" + namespace2 + "/proto"))
		})

		It("should wire common-processors pipelines to routing connectors when namespaced exporters exist [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// Verify traces/common-processors exports to routing/traces
			tracesCommonProcessorsExporters := readPipelineExporters(pipelines, "traces/common-processors")
			Expect(tracesCommonProcessorsExporters).To(ContainElement("routing/traces"))
			Expect(tracesCommonProcessorsExporters).ToNot(ContainElement("forward/traces-default-exporter"))

			// Verify metrics/common-processors exports to routing/metrics
			metricsCommonProcessorsExporters := readPipelineExporters(pipelines, "metrics/common-processors")
			Expect(metricsCommonProcessorsExporters).To(ContainElement("routing/metrics"))
			Expect(metricsCommonProcessorsExporters).ToNot(ContainElement("forward/metrics-default-exporter"))

			// Verify logs/common-processors exports to routing/logs
			logsCommonProcessorsExporters := readPipelineExporters(pipelines, "logs/common-processors")
			Expect(logsCommonProcessorsExporters).To(ContainElement("routing/logs"))
			Expect(logsCommonProcessorsExporters).ToNot(ContainElement("forward/logs-default-exporter"))
		})

		It("should wire common-processors pipelines to routing connectors when namespaced exporters exist [Deployment]", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, defaultNamespacesWithEventCollection, nil, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// Verify metrics/common-processors exports to routing/metrics
			metricsCommonProcessorsExporters := readPipelineExporters(pipelines, "metrics/common-processors")
			Expect(metricsCommonProcessorsExporters).To(ContainElement("routing/metrics"))
			Expect(metricsCommonProcessorsExporters).ToNot(ContainElement("forward/metrics-default-exporter"))

			// Verify logs/common-processors exports to routing/logs
			logsCommonProcessorsExporters := readPipelineExporters(pipelines, "logs/k8sevents")
			Expect(logsCommonProcessorsExporters).To(ContainElement("routing/logs"))
			Expect(logsCommonProcessorsExporters).ToNot(ContainElement("forward/logs-default-exporter"))
		})

		It("should wire default export pipelines to receive from routing connectors when namespaced exporters exist [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// Verify traces/export/default receives from routing/traces
			tracesExportDefaultReceivers := readPipelineReceivers(pipelines, "traces/export/default")
			Expect(tracesExportDefaultReceivers).To(ContainElement("routing/traces"))
			Expect(tracesExportDefaultReceivers).ToNot(ContainElement("forward/traces-default-exporter"))

			// Verify metrics/export/default receives from routing/metrics
			metricsExportDefaultReceivers := readPipelineReceivers(pipelines, "metrics/export/default")
			Expect(metricsExportDefaultReceivers).To(ContainElement("routing/metrics"))
			Expect(metricsExportDefaultReceivers).ToNot(ContainElement("forward/metrics-default-exporter"))

			// Verify logs/export/default receives from routing/logs
			logsExportDefaultReceivers := readPipelineReceivers(pipelines, "logs/export/default")
			Expect(logsExportDefaultReceivers).To(ContainElement("routing/logs"))
			Expect(logsExportDefaultReceivers).ToNot(ContainElement("forward/logs-default-exporter"))
		})

		It("should wire default export pipelines to receive from routing connectors when namespaced exporters exist [Deployment]", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, defaultNamespacesWithEventCollection, nil, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// Verify metrics/export/default receives from routing/metrics
			metricsExportDefaultReceivers := readPipelineReceivers(pipelines, "metrics/export/default")
			Expect(metricsExportDefaultReceivers).To(ContainElement("routing/metrics"))
			Expect(metricsExportDefaultReceivers).ToNot(ContainElement("forward/metrics-default-exporter"))

			// Verify logs/export/default receives from routing/logs
			logsExportDefaultReceivers := readPipelineReceivers(pipelines, "logs/export/default")
			Expect(logsExportDefaultReceivers).To(ContainElement("routing/logs"))
			Expect(logsExportDefaultReceivers).ToNot(ContainElement("forward/logs-default-exporter"))
		})

		DescribeTable("should not render routing connectors when no namespaced exporters exist", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			// Verify routing connectors are NOT created
			connectorsRaw := collectorConfig["connectors"]
			Expect(connectorsRaw).ToNot(BeNil())
			connectors := connectorsRaw.(map[string]any)
			Expect(connectors["routing/traces"]).To(BeNil())
			Expect(connectors["routing/metrics"]).To(BeNil())
			Expect(connectors["routing/logs"]).To(BeNil())

			// Verify forward connectors are used instead
			Expect(connectors["forward/traces-default-exporter"]).ToNot(BeNil())
			Expect(connectors["forward/metrics-default-exporter"]).ToNot(BeNil())
			Expect(connectors["forward/logs-default-exporter"]).ToNot(BeNil())
		}, daemonSetAndDeployment)

		It("should use forward connectors in pipelines when no namespaced exporters exist [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// Verify common-processors pipelines export to forward connectors
			tracesCommonProcessorsExporters := readPipelineExporters(pipelines, "traces/common-processors")
			Expect(tracesCommonProcessorsExporters).To(ContainElement("forward/traces-default-exporter"))
			Expect(tracesCommonProcessorsExporters).ToNot(ContainElement("routing/traces"))

			metricsCommonProcessorsExporters := readPipelineExporters(pipelines, "metrics/common-processors")
			Expect(metricsCommonProcessorsExporters).To(ContainElement("forward/metrics-default-exporter"))
			Expect(metricsCommonProcessorsExporters).ToNot(ContainElement("routing/metrics"))

			logsCommonProcessorsExporters := readPipelineExporters(pipelines, "logs/common-processors")
			Expect(logsCommonProcessorsExporters).To(ContainElement("forward/logs-default-exporter"))
			Expect(logsCommonProcessorsExporters).ToNot(ContainElement("routing/logs"))

			// Verify default export pipelines receive from forward connectors
			tracesExportDefaultReceivers := readPipelineReceivers(pipelines, "traces/export/default")
			Expect(tracesExportDefaultReceivers).To(ContainElement("forward/traces-default-exporter"))
			Expect(tracesExportDefaultReceivers).ToNot(ContainElement("routing/traces"))

			metricsExportDefaultReceivers := readPipelineReceivers(pipelines, "metrics/export/default")
			Expect(metricsExportDefaultReceivers).To(ContainElement("forward/metrics-default-exporter"))
			Expect(metricsExportDefaultReceivers).ToNot(ContainElement("routing/metrics"))

			logsExportDefaultReceivers := readPipelineReceivers(pipelines, "logs/export/default")
			Expect(logsExportDefaultReceivers).To(ContainElement("forward/logs-default-exporter"))
			Expect(logsExportDefaultReceivers).ToNot(ContainElement("routing/logs"))
		})

		It("should use forward connectors in pipelines when no namespaced exporters exist [Deployment]", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, defaultNamespacesWithEventCollection, nil, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			metricsCommonProcessorsExporters := readPipelineExporters(pipelines, "metrics/common-processors")
			Expect(metricsCommonProcessorsExporters).To(ContainElement("forward/metrics-default-exporter"))
			Expect(metricsCommonProcessorsExporters).ToNot(ContainElement("routing/metrics"))

			logsCommonProcessorsExporters := readPipelineExporters(pipelines, "logs/k8sevents")
			Expect(logsCommonProcessorsExporters).To(ContainElement("forward/logs-default-exporter"))
			Expect(logsCommonProcessorsExporters).ToNot(ContainElement("routing/logs"))

			metricsExportDefaultReceivers := readPipelineReceivers(pipelines, "metrics/export/default")
			Expect(metricsExportDefaultReceivers).To(ContainElement("forward/metrics-default-exporter"))
			Expect(metricsExportDefaultReceivers).ToNot(ContainElement("routing/metrics"))

			logsExportDefaultReceivers := readPipelineReceivers(pipelines, "logs/export/default")
			Expect(logsExportDefaultReceivers).To(ContainElement("forward/logs-default-exporter"))
			Expect(logsExportDefaultReceivers).ToNot(ContainElement("routing/logs"))
		})

		It("should render structurally valid collector configs across exporter/SC combinations [DaemonSet+Deployment]", func() {
			exporterCases := map[string]otlpExporters{
				"single-default-dash0":          cmTestSingleDefaultOtlpExporter(),
				"mixed-default-no-namespaced":   cmTestMixedDefaultNoNamespacedExporters(),
				"mixed-default-with-namespaced": cmTestMixedDefaultOtlpExporters(),
				"namespaced-multi-dataset":      cmTestNamespacedMultiDatasetExporters(),
				"namespaced-passthrough-only":   cmTestNamespacedOtlpExporters(),
				"passthrough-only-default":      cmTestPassthroughOnlyDefaultExporters(),
			}
			scVariants := map[string]SignalControlConfig{
				"sc-off": {Enabled: false},
				"sc-full": {
					Enabled: true, SamplingEnabled: true, SpamFilterEnabled: true, SignalToMetricsEnabled: true,
					Endpoint: "decision-maker.example.com:443", ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset: "default", SamplingReservoirType: "serialized_memory", SamplingReservoirMetricLevel: "basic",
				},
				"sc-no-sampling": {
					Enabled: true, SamplingEnabled: false, SpamFilterEnabled: true, SignalToMetricsEnabled: true,
					Endpoint: "decision-maker.example.com:443", ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset: "default",
				},
			}

			for exName, exporters := range exporterCases {
				for scName, sc := range scVariants {
					desc := exName + "/" + scName

					dsCM, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
						OperatorNamespace: OperatorNamespace,
						NamePrefix:        namePrefix,
						Exporters:         exporters,
						Images:            TestImages,
						SignalControl:     sc,
						KubernetesInfrastructureMetricsCollectionEnabled: true,
					}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)
					Expect(err).ToNot(HaveOccurred(), "daemonset/"+desc)
					assertCollectorConfigStructurallyValid(parseConfigMapContent(dsCM), "daemonset/"+desc)

					depCM, err := assembleDeploymentCollectorConfigMapForTest(&oTelColConfig{
						OperatorNamespace: OperatorNamespace,
						NamePrefix:        namePrefix,
						Exporters:         exporters,
						Images:            TestImages,
						SignalControl:     sc,
						KubernetesInfrastructureMetricsCollectionEnabled: true,
					}, monitoredNamespaces, nil, nil, false)
					Expect(err).ToNot(HaveOccurred(), "deployment/"+desc)
					assertCollectorConfigStructurallyValid(parseConfigMapContent(depCM), "deployment/"+desc)
				}
			}
		})

		It("should create per-dataset SC branches and sample only the first dataset for a multi-dataset namespace [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedMultiDatasetExporters(),
				SignalControl: SignalControlConfig{
					Enabled:                true,
					SamplingEnabled:        true,
					SpamFilterEnabled:      true,
					SignalToMetricsEnabled: true,
					Endpoint:               "decision-maker.example.com:443",
					ApiEndpoint:            "https://control-plane-api.dash0.com",
					Dataset:                "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			connectors := collectorConfig["connectors"].(map[string]interface{})
			pipelines := readPipelines(collectorConfig)

			// One SC dataset branch per distinct dataset, each with its own attribute-stamping processor.
			Expect(processors).To(HaveKey("resource/signal_control_attributes/ns/" + namespace1 + "/0"))
			Expect(processors).To(HaveKey("resource/signal_control_attributes/ns/" + namespace1 + "/1"))

			// Non-sampling SC (spam filter) runs on BOTH branches, each via its own per-branch filter instance.
			Expect(readPipelineProcessors(pipelines, "traces/sc/ns/"+namespace1+"/0")).To(ContainElement("dash0filter/ns/" + namespace1 + "/0/ingress"))
			Expect(readPipelineProcessors(pipelines, "traces/sc/ns/"+namespace1+"/1")).To(ContainElement("dash0filter/ns/" + namespace1 + "/1/ingress"))

			// Sampling ONLY on the first branch: after the egress filter stage, branch 0 forwards to the SHARED
			// sampler; branch 1 exports directly.
			for _, idx := range []string{"0", "1"} {
				branch := namespace1 + "/" + idx
				Expect(readPipelineExporters(pipelines, "traces/sc/ns/"+branch)).
					To(ContainElement("forward/traces-post-filter/ns/" + branch))
				Expect(readPipelineProcessors(pipelines, "traces/post-filter/ns/"+branch)).To(Equal([]any{
					"dash0metering/ns/" + branch + "/post-filter",
					"dash0filter/ns/" + branch + "/egress",
				}))
			}
			Expect(readPipelineExporters(pipelines, "traces/post-filter/ns/"+namespace1+"/0")).
				To(ContainElement("forward/traces-to-sampling"))
			Expect(readPipelineExporters(pipelines, "traces/post-filter/ns/"+namespace1+"/1")).
				ToNot(ContainElement("forward/traces-to-sampling"))

			// A single shared sampling processor/reservoir handles all branches (no per-namespace sampler).
			Expect(processors).To(HaveKey("dash0sampling"))
			Expect(processors).ToNot(HaveKey("dash0sampling/ns/" + namespace1))
			Expect(pipelines).To(HaveKey("traces/sampled"))
			Expect(pipelines).ToNot(HaveKey("traces/sampled/ns/" + namespace1))
			Expect(readPipelineProcessors(pipelines, "traces/sampled")).To(ContainElement("dash0sampling"))

			// Kept traces are routed back to the namespace's first-dataset (ds-a) exporters via routing/traces-sampled.
			Expect(connectors).To(HaveKey("routing/traces-sampled"))
			Expect(readPipelineExporters(pipelines, "traces/sampled")).To(ContainElement("routing/traces-sampled"))
			Expect(pipelines).To(HaveKey("traces/export/sampled/ns/" + namespace1))
			Expect(readPipelineReceivers(pipelines, "traces/export/sampled/ns/"+namespace1)).
				To(ContainElement("routing/traces-sampled"))

			// Per-branch RED/s2m connectors and local derived-metrics export.
			Expect(connectors).To(HaveKey("dash0redmetrics/ns/" + namespace1 + "/0"))
			Expect(connectors).To(HaveKey("dash0redmetrics/ns/" + namespace1 + "/1"))
			Expect(readPipelineReceivers(pipelines, "metrics/derived/ns/"+namespace1+"/0")).
				To(ContainElement("dash0redmetrics/ns/" + namespace1 + "/0"))

			// The non-Dash0 (passthrough) exporter is never forwarded here, it is exported by the producer collectors.
			Expect(pipelines).ToNot(HaveKey("traces/export/ns/" + namespace1 + "/passthrough"))
		})

		It("should keep SignalControl off a non-Dash0 default exporter via a default passthrough [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMixedDefaultOtlpExporters(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			connectors := collectorConfig["connectors"].(map[string]interface{})
			pipelines := readPipelines(collectorConfig)

			dash0Name := "otlp_grpc/dash0/default"
			grpcName := "otlp_grpc/default_1"

			// Routing is used even without namespaced exporters, to split the default Dash0 vs non-Dash0 telemetry.
			Expect(connectors).To(HaveKey("routing/traces"))
			routingTraces := connectors["routing/traces"].(map[string]interface{})
			defaultPipelines := routingTraces["default_pipelines"].([]interface{})
			Expect(defaultPipelines).To(ContainElement("traces/sc/default"))
			Expect(defaultPipelines).ToNot(ContainElement("traces/export/default/passthrough"))

			Expect(readPipelineReceivers(pipelines, "traces/sc/default")).To(ContainElement("routing/traces"))

			// The SC'd default sink exports ONLY the Dash0 default exporter.
			Expect(readPipelineExporters(pipelines, "traces/export/default")).To(ContainElement(dash0Name))
			Expect(readPipelineExporters(pipelines, "traces/export/default")).ToNot(ContainElement(grpcName))

			// The passthrough copy never reaches this collector, the producers export it themselves.
			Expect(pipelines).ToNot(HaveKey("traces/export/default/passthrough"))
		})

		It("should fork the non-namespaced mixed default: SC to the Dash0 default, passthrough raw [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMixedDefaultNoNamespacedExporters(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			connectors := collectorConfig["connectors"].(map[string]interface{})
			pipelines := readPipelines(collectorConfig)

			// Without namespaced Dash0 exporters there is no routing (an empty routing table would be rejected by
			// the collector); the OTLP entry pipelines feed the default SC branch via forward/{signal}-to-sc.
			Expect(connectors).ToNot(HaveKey("routing/traces"))
			Expect(connectors).ToNot(HaveKey("routing/traces-sampled"))
			Expect(connectors).ToNot(HaveKey("routing/metrics"))
			Expect(connectors).To(HaveKey("forward/traces-to-sc"))

			// Only the Dash0-bound telemetry reaches this collector, so the SC branch exports to the Dash0 exporter
			// only; the raw passthrough exporter is not referenced by any pipeline here.
			Expect(readPipelineProcessors(pipelines, "traces/sc/default")).To(ContainElement("resource/signal_control_attributes"))
			Expect(readPipelineReceivers(pipelines, "traces/sc/default")).To(ContainElement("forward/traces-to-sc"))
			Expect(readPipelineExporters(pipelines, "traces/export/default")).ToNot(ContainElement("otlp_grpc/default_1"))

			// The SC branch applies SignalControl and feeds sampling + RED metrics.
			Expect(readPipelineReceivers(pipelines, "traces/sc/default")).To(ContainElement("forward/traces-to-sc"))
			scProcessors := readPipelineProcessors(pipelines, "traces/sc/default")
			Expect(scProcessors).To(ContainElement("resource/signal_control_attributes"))
			Expect(scProcessors).To(ContainElement("dash0filter/ingress"))

			// The SC'd default sink exports ONLY the Dash0 default exporter, never the passthrough one.
			Expect(readPipelineExporters(pipelines, "traces/export/default")).To(ContainElement("otlp_grpc/dash0/default"))
			Expect(readPipelineExporters(pipelines, "traces/export/default")).ToNot(ContainElement("otlp_grpc/default_1"))

			// Same fork for metrics (deployment-style k8s metrics run here too) and logs.
			Expect(connectors).To(HaveKey("forward/metrics-to-sc"))
			Expect(connectors).To(HaveKey("forward/logs-to-sc"))
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(ContainElement("resource/signal_control_attributes"))
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).To(ContainElement("resource/signal_control_attributes"))
		})

		It("should route namespaced traces before sampling when SignalControl is enabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMultipleNamespacedOtlpExporters(),
				SignalControl: SignalControlConfig{
					Enabled:         true,
					SamplingEnabled: true,
					Endpoint:        "decision-maker.example.com:443",
					ApiEndpoint:     "https://control-plane-api.dash0.com",
					Dataset:         "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			connectors := collectorConfig["connectors"].(map[string]interface{})
			pipelines := readPipelines(collectorConfig)

			// routing/traces default_pipelines should point to signal-control-pre-sampling
			routingTraces := connectors["routing/traces"].(map[string]interface{})
			defaultPipelines := routingTraces["default_pipelines"].([]interface{})
			Expect(defaultPipelines).To(ContainElement("traces/sc/default"))
			Expect(defaultPipelines).ToNot(ContainElement("traces/export/default"))

			// The entry pipeline hands everything to routing/traces, which picks the default or a namespaced branch.
			Expect(readPipelineExporters(pipelines, "traces/otlp-to-sc")).To(ContainElement("routing/traces"))
			Expect(readPipelineReceivers(pipelines, "traces/sc/default")).To(ContainElement("routing/traces"))

			// traces/sc/default hands over to the post-filter pipeline, which forwards to sampling + RED metrics
			scPreSamplingReceivers := readPipelineReceivers(pipelines, "traces/sc/default")
			Expect(scPreSamplingReceivers).To(ContainElement("routing/traces"))
			Expect(readPipelineExporters(pipelines, "traces/sc/default")).To(Equal([]any{"forward/traces-post-filter"}))
			postFilterExporters := readPipelineExporters(pipelines, "traces/post-filter/default")
			Expect(postFilterExporters).To(ContainElement("forward/traces-to-sampling"))
			Expect(postFilterExporters).To(ContainElement("dash0redmetrics"))

			// traces/sampled feeds the shared post-sampling router (kept traces are routed back per destination).
			sampledExporters := readPipelineExporters(pipelines, "traces/sampled")
			Expect(sampledExporters).To(ContainElement("routing/traces-sampled"))
			Expect(sampledExporters).ToNot(ContainElement("forward/traces-default-exporter"))

			// The default (unmatched) sampled traces land in traces/export/default via routing/traces-sampled.
			tracesExportDefaultReceivers := readPipelineReceivers(pipelines, "traces/export/default")
			Expect(tracesExportDefaultReceivers).To(ContainElement("routing/traces-sampled"))
			Expect(tracesExportDefaultReceivers).ToNot(ContainElement("forward/traces-default-exporter"))

			// namespace1 has only non-Dash0 exporters, so nothing from it is forwarded to this collector.
			Expect(pipelines).ToNot(HaveKey("traces/export/ns/" + namespace1 + "/passthrough"))
			Expect(pipelines).ToNot(HaveKey("traces/sc/ns/" + namespace1 + "/0"))

			// namespace2's Dash0 exporter gets its own SC branch (branch 0), which feeds the shared sampler, and its
			// kept traces are routed to a per-namespace sampled export.
			ns2ScProcessors := readPipelineProcessors(pipelines, "traces/sc/ns/"+namespace2+"/0")
			Expect(ns2ScProcessors).To(ContainElement("resource/signal_control_attributes/ns/" + namespace2 + "/0"))
			Expect(readPipelineExporters(pipelines, "traces/post-filter/ns/"+namespace2+"/0")).
				To(ContainElement("forward/traces-to-sampling"))
			Expect(readPipelineReceivers(pipelines, "traces/export/sampled/ns/"+namespace2)).To(ContainElement("routing/traces-sampled"))

			// dash0settingsonedgeextension extension should be configured and listed in service extensions
			extensions := collectorConfig["extensions"].(map[string]interface{})
			Expect(extensions).To(HaveKey("dash0settingsonedgeextension"))
			settingsOnEdge := extensions["dash0settingsonedgeextension"].(map[string]interface{})
			Expect(settingsOnEdge["endpoint"]).To(Equal("https://control-plane-api.dash0.com"))

			serviceConfig := collectorConfig["service"].(map[string]interface{})
			serviceExtensions := serviceConfig["extensions"].([]interface{})
			Expect(serviceExtensions).To(ContainElement("dash0settingsonedgeextension"))
		})

		DescribeTable("should not batch received telemetry in the pipelines [SignalControl]",
			func(exporters otlpExporters, sceOnlyMode bool, expectedProcessors []any) {
				configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         exporters,
					SignalControl: SignalControlConfig{
						Enabled:     true,
						Endpoint:    "decision-maker.example.com:443",
						ApiEndpoint: "https://control-plane-api.dash0.com",
						Dataset:     "default",
					},
					SignalControlSceOnlyMode: sceOnlyMode,
				}, monitoredNamespaces, false)

				Expect(err).ToNot(HaveOccurred())
				pipelines := readPipelines(parseConfigMapContent(configMap))
				for _, pipeline := range []string{"traces/otlp-to-sc", "metrics/otlp-to-sc", "logs/otlp-to-sc"} {
					Expect(readPipelineProcessors(pipelines, pipeline)).To(Equal(expectedProcessors), pipeline)
				}
			},
			Entry("without routing, SCE-only mode", cmTestSingleDefaultOtlpExporter(), true,
				[]any{"memory_limiter"}),
			Entry("without routing, regular mode", cmTestSingleDefaultOtlpExporter(), false,
				[]any{"memory_limiter"}),
			Entry("with routing, SCE-only mode", cmTestMultipleNamespacedOtlpExporters(), true,
				[]any{"memory_limiter"}),
			Entry("with routing, regular mode", cmTestMultipleNamespacedOtlpExporters(), false,
				[]any{"memory_limiter"}),
		)

		It("should subscribe the settings extension to the Edge Proxy when the Edge Proxy is enabled [SignalControl]", func() {
			edgeProxyEndpoint := namePrefix + "-edge-proxy." + OperatorNamespace + ".svc.cluster.local:8011"
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:          true,
					SamplingEnabled:  true,
					Endpoint:         edgeProxyEndpoint,
					ApiEndpoint:      "https://control-plane-api.dash0.com",
					Dataset:          "default",
					Insecure:         true,
					EdgeProxyEnabled: true,
					EdgeProxyName:    namePrefix + "-edge-proxy",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			extensions := collectorConfig["extensions"].(map[string]interface{})
			settingsOnEdge := extensions["dash0settingsonedgeextension"].(map[string]interface{})

			// Edge Proxy mode: the extension subscribes to the in-cluster proxy, not the Dash0 API directly.
			proxy := settingsOnEdge["proxy"].(map[string]interface{})
			Expect(proxy["address"]).To(Equal(edgeProxyEndpoint))
			Expect(proxy["insecure"]).To(BeTrue())
			Expect(settingsOnEdge).ToNot(HaveKey("endpoint"))
			Expect(settingsOnEdge).ToNot(HaveKey("auth_token"))
		})

		It("should keep the settings extension in direct mode when the Edge Proxy is enabled but no API endpoint is known [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:          true,
					SamplingEnabled:  true,
					Endpoint:         namePrefix + "-edge-proxy." + OperatorNamespace + ".svc.cluster.local:8011",
					ApiEndpoint:      "",
					Dataset:          "default",
					Insecure:         true,
					EdgeProxyEnabled: true,
					EdgeProxyName:    namePrefix + "-edge-proxy",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			extensions := collectorConfig["extensions"].(map[string]interface{})
			settingsOnEdge := extensions["dash0settingsonedgeextension"].(map[string]interface{})

			// Without an API endpoint the proxy serves no settings feed, so the extension must NOT subscribe to it
			// (which would loop silently); it stays in direct mode with an empty endpoint that fails loud at startup.
			Expect(settingsOnEdge).ToNot(HaveKey("proxy"))
			Expect(settingsOnEdge).To(HaveKey("endpoint"))
		})

		It("should collect Edge Proxy logs via file_log/selfmonitoring when SignalControl + Edge Proxy + self-monitoring enabled [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:          true,
					SamplingEnabled:  true,
					Endpoint:         "decision-maker.example.com:443",
					ApiEndpoint:      "https://control-plane-api.dash0.com",
					Dataset:          "default",
					EdgeProxyEnabled: true,
					EdgeProxyName:    namePrefix + "-edge-proxy",
				},
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			// file_log/selfmonitoring should include Edge Proxy pod log path
			receivers := collectorConfig["receivers"].(map[string]interface{})
			Expect(receivers).To(HaveKey("file_log/selfmonitoring"))
			filelogConfig := receivers["file_log/selfmonitoring"].(map[string]interface{})
			includePaths := filelogConfig["include"].([]interface{})
			edgeProxyPathFound := false
			for _, p := range includePaths {
				if path, ok := p.(string); ok {
					if strings.Contains(path, namePrefix+"-edge-proxy") {
						edgeProxyPathFound = true
					}
				}
			}
			Expect(edgeProxyPathFound).To(BeTrue(), "Edge Proxy pod log path not found in file_log/selfmonitoring include list")

			// logs/selfmonitoring-filelog-to-forwarder pipeline should exist
			pipelines := readPipelines(collectorConfig)
			Expect(pipelines).To(HaveKey("logs/selfmonitoring-filelog-to-forwarder"))
		})

		It("should not include Edge Proxy logs in file_log/selfmonitoring when Edge Proxy is disabled [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:          true,
					SamplingEnabled:  true,
					Endpoint:         "decision-maker.example.com:443",
					ApiEndpoint:      "https://control-plane-api.dash0.com",
					Dataset:          "default",
					EdgeProxyEnabled: false,
				},
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			configContent := configMap.Data["config.yaml"]
			Expect(configContent).ToNot(ContainSubstring(namePrefix + "-edge-proxy"))
		})

		It("should not collect Edge Proxy logs when self-monitoring is disabled [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:          true,
					SamplingEnabled:  true,
					Endpoint:         "decision-maker.example.com:443",
					ApiEndpoint:      "https://control-plane-api.dash0.com",
					Dataset:          "default",
					EdgeProxyEnabled: true,
					EdgeProxyName:    namePrefix + "-edge-proxy",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			configContent := configMap.Data["config.yaml"]
			Expect(configContent).ToNot(ContainSubstring(namePrefix + "-edge-proxy"))
			Expect(configContent).ToNot(ContainSubstring("file_log/selfmonitoring"))
		})

		It("should drop Edge-Proxy-originated OTLP logs when SignalControl + Edge Proxy + self-monitoring are enabled [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:          true,
					SamplingEnabled:  true,
					Endpoint:         "decision-maker.example.com:443",
					ApiEndpoint:      "https://control-plane-api.dash0.com",
					Dataset:          "default",
					EdgeProxyEnabled: true,
					EdgeProxyName:    namePrefix + "-edge-proxy",
				},
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).To(HaveKey("filter/logs/drop_edge_proxy_otlp_selfmonitoring"))

			logRecordConditions := ReadFromMap(processors, []string{
				"filter/logs/drop_edge_proxy_otlp_selfmonitoring", "logs", "log_record",
			}).([]interface{})
			Expect(logRecordConditions).To(HaveLen(1))
			Expect(logRecordConditions[0]).To(Equal(
				`resource.attributes["service.name"] == "edge-proxy" and ` +
					`resource.attributes["service.namespace"] == "dash0-operator" and ` +
					`resource.attributes["telemetry.sdk.language"] != nil`,
			))

			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineProcessors(pipelines, "logs/otlp-to-forwarder")).
				To(ContainElement("filter/logs/drop_edge_proxy_otlp_selfmonitoring"))
		})

		It("should not drop Edge Proxy OTLP logs when self-monitoring is disabled [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:          true,
					SamplingEnabled:  true,
					Endpoint:         "decision-maker.example.com:443",
					ApiEndpoint:      "https://control-plane-api.dash0.com",
					Dataset:          "default",
					EdgeProxyEnabled: true,
					EdgeProxyName:    namePrefix + "-edge-proxy",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).ToNot(HaveKey("filter/logs/drop_edge_proxy_otlp_selfmonitoring"))

			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineProcessors(pipelines, "logs/otlp-to-forwarder")).
				ToNot(ContainElement("filter/logs/drop_edge_proxy_otlp_selfmonitoring"))
		})

		It("should not add Edge Proxy OTLP drop filter when Edge Proxy is disabled [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:          true,
					SamplingEnabled:  true,
					Endpoint:         "decision-maker.example.com:443",
					ApiEndpoint:      "https://control-plane-api.dash0.com",
					Dataset:          "default",
					EdgeProxyEnabled: false,
				},
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).ToNot(HaveKey("filter/logs/drop_edge_proxy_otlp_selfmonitoring"))
		})

		It("should wire the dash0signaltometrics connector when SignalControl + signalToMetrics are enabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                true,
					SamplingEnabled:        true,
					SignalToMetricsEnabled: true,
					Endpoint:               "decision-maker.example.com:443",
					ApiEndpoint:            "https://control-plane-api.dash0.com",
					Dataset:                "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			// Connector carries only the metric recorder when no tunables are set
			connectors := collectorConfig["connectors"].(map[string]interface{})
			Expect(connectors).To(HaveKey("dash0signaltometrics"))
			s2m := connectors["dash0signaltometrics"].(map[string]interface{})
			Expect(s2m).To(Equal(map[string]interface{}{"metric_recorder": "dash0metricrecorder"}))

			// Spans flow into dash0signaltometrics from the traces SC branch, and into dash0redmetrics from the
			// post-filter branch behind it.
			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineReceivers(pipelines, "traces/sc/default")).To(ContainElement("forward/traces-to-sc"))
			Expect(readPipelineExporters(pipelines, "traces/sc/default")).To(ContainElement("dash0signaltometrics"))
			Expect(readPipelineExporters(pipelines, "traces/post-filter/default")).To(ContainElement("dash0redmetrics"))

			// Logs derive s2m in the logs SC branch.
			Expect(readPipelineReceivers(pipelines, "logs/sc/default")).To(ContainElement("forward/logs-to-sc"))
			Expect(readPipelineExporters(pipelines, "logs/sc/default")).To(ContainElement("dash0signaltometrics"))

			// Emitted metrics enter the metrics path via metrics/derived/default (not re-ingested through the
			// otlp forwarder).
			derivedReceivers := readPipelineReceivers(pipelines, "metrics/derived/default")
			Expect(derivedReceivers).To(ContainElement("dash0redmetrics"))
			Expect(derivedReceivers).To(ContainElement("dash0signaltometrics"))
		})

		It("should also wire the dash0signaltometrics connector in traces/sc/default when namespaced exporters are configured [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				SignalControl: SignalControlConfig{
					Enabled:                true,
					SamplingEnabled:        true,
					SignalToMetricsEnabled: true,
					Endpoint:               "decision-maker.example.com:443",
					ApiEndpoint:            "https://control-plane-api.dash0.com",
					Dataset:                "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			Expect(readPipelineExporters(pipelines, "traces/sc/default")).To(ContainElement("dash0signaltometrics"))
			Expect(readPipelineExporters(pipelines, "traces/post-filter/default")).To(ContainElement("dash0redmetrics"))
		})

		It("should render dash0signaltometrics tunables when set on the SignalControl config [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                        true,
					SamplingEnabled:                true,
					SignalToMetricsEnabled:         true,
					SignalToMetricsMaxTimeSeries:   ptr.To(int32(50000)),
					SignalToMetricsFlushInterval:   "30s",
					SignalToMetricsCacheExpiration: "45s",
					Endpoint:                       "decision-maker.example.com:443",
					ApiEndpoint:                    "https://control-plane-api.dash0.com",
					Dataset:                        "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			connectors := collectorConfig["connectors"].(map[string]interface{})
			Expect(connectors).To(HaveKey("dash0signaltometrics"))
			s2m := connectors["dash0signaltometrics"].(map[string]interface{})
			Expect(s2m).To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder"))
			Expect(s2m["max_time_series"]).To(Equal(50000))
			Expect(s2m["metrics_flush_interval"]).To(Equal("30s"))
			Expect(s2m["cache_expiration"]).To(Equal("45s"))
		})

		It("should keep the default dash0signaltometrics off namespaced logs, wiring a per-branch instance instead [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedMultiDatasetExporters(),
				SignalControl: SignalControlConfig{
					Enabled:                true,
					SamplingEnabled:        true,
					SignalToMetricsEnabled: true,
					Endpoint:               "decision-maker.example.com:443",
					ApiEndpoint:            "https://control-plane-api.dash0.com",
					Dataset:                "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// With namespaced exporters, the default s2m instance only sees the default branch's logs; the
			// namespaced-bound logs go through their own per-branch s2m instance.
			Expect(readPipelineExporters(pipelines, "logs/otlp-to-sc")).To(ContainElement("routing/logs"))

			// The default instance is wired into the default logs SC branch, each namespaced dataset branch gets
			// its own instance so its derived metrics egress through that branch's exporter.
			Expect(readPipelineExporters(pipelines, "logs/sc/default")).To(ContainElement("dash0signaltometrics"))
			Expect(readPipelineExporters(pipelines, "logs/sc/ns/"+namespace1+"/0")).
				To(ContainElement("dash0signaltometrics/ns/" + namespace1 + "/0"))
			Expect(readPipelineExporters(pipelines, "logs/sc/ns/"+namespace1+"/0")).
				ToNot(ContainElement("dash0signaltometrics"))
		})

		It("should still wire dash0signaltometrics when sampling is disabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                true,
					SamplingEnabled:        false,
					SignalToMetricsEnabled: true,
					Endpoint:               "decision-maker.example.com:443",
					ApiEndpoint:            "https://control-plane-api.dash0.com",
					Dataset:                "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			connectors := collectorConfig["connectors"].(map[string]interface{})
			Expect(connectors).To(HaveKey("dash0signaltometrics"))
			Expect(connectors).ToNot(HaveKey("dash0sampling"), "sampling processor is in processors map, not connectors")

			// No sampling: the post-filter branch exports RED metrics plus the default forward directly.
			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineReceivers(pipelines, "traces/sc/default")).To(ContainElement("forward/traces-to-sc"))
			Expect(readPipelineExporters(pipelines, "traces/sc/default")).To(ContainElement("dash0signaltometrics"))
			postFilterExporters := readPipelineExporters(pipelines, "traces/post-filter/default")
			Expect(postFilterExporters).To(ContainElement("dash0redmetrics"))
			Expect(postFilterExporters).To(ContainElement("forward/traces-default-exporter"))
			Expect(postFilterExporters).ToNot(ContainElement("forward/traces-to-sampling"))
		})

		It("should not wire the dash0signaltometrics connector when signalToMetrics is disabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                true,
					SamplingEnabled:        true,
					SignalToMetricsEnabled: false,
					Endpoint:               "decision-maker.example.com:443",
					ApiEndpoint:            "https://control-plane-api.dash0.com",
					Dataset:                "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			connectors := collectorConfig["connectors"].(map[string]interface{})
			Expect(connectors).ToNot(HaveKey("dash0signaltometrics"))

			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineExporters(pipelines, "traces/sc/default")).
				ToNot(ContainElement("dash0signaltometrics"))
			Expect(readPipelineExporters(pipelines, "logs/sc/default")).
				ToNot(ContainElement("dash0signaltometrics"))
			Expect(readPipelineReceivers(pipelines, "metrics/otlp-to-sc")).
				ToNot(ContainElement("dash0signaltometrics"))
		})

		It("should wire the dash0filter processor when SignalControl + spamFilter are enabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).To(HaveKey("dash0filter/ingress"))
			webFilter := processors["dash0filter/ingress"].(map[string]interface{})
			// With a default Dash0 exporter the metric recorder is active, so dash0filter always carries the
			// metric_recorder wiring even when no spam-filter tunables are set.
			Expect(webFilter).To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder"))
			Expect(webFilter).To(Equal(map[string]interface{}{
				"signal_control_role":         "ingress",
				"signal_control_modes":        true,
				"apply_positive_filters_only": true,
				"metric_recorder":             "dash0metricrecorder",
				"default_dataset":             "default",
			}), "dash0filter/ingress should carry no tunables when none are set")
			Expect(processors["dash0filter/egress"]).To(Equal(map[string]interface{}{
				"signal_control_role":  "egress",
				"signal_control_modes": true,
				"metric_recorder":      "dash0metricrecorder",
				"default_dataset":      "default",
			}))
			Expect(processors).ToNot(HaveKey("dash0filter"))

			// Without namespaced exporters the default SC branch is fed via forward/{signal}-to-sc.
			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineProcessors(pipelines, "traces/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0filter/ingress",
				"dash0resource",
				"dash0operation",
			}))
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0filter/ingress",
				"dash0resource",
			}), "dash0resource must run before the exporters so dash0signaltometrics copies the edge-origin marker")
			metricsScProcessors := readPipelineProcessors(pipelines, "metrics/sc/default")
			Expect(metricsScProcessors).To(ContainElements("resource/signal_control_attributes", "dash0filter/ingress", "dash0filter/egress"),
				"dash0filter must run after resource/signal_control_attributes sets SignalControl attributes")

			// Traces and logs reach the egress stage only after the metrics are derived from them, and the traces
			// egress stage feeds sampling.
			Expect(readPipelineExporters(pipelines, "traces/sc/default")).To(ConsistOf("forward/traces-post-filter"))
			Expect(readPipelineProcessors(pipelines, "traces/post-filter/default")).
				To(Equal([]any{"dash0metering/post-filter", "dash0filter/egress"}))
			Expect(readPipelineExporters(pipelines, "traces/post-filter/default")).
				To(ConsistOf("dash0redmetrics", "forward/traces-to-sampling"))
			Expect(readPipelineExporters(pipelines, "logs/sc/default")).To(ConsistOf("forward/logs-post-filter"))
			Expect(readPipelineProcessors(pipelines, "logs/post-filter/default")).
				To(Equal([]any{"dash0metering/post-filter", "dash0filter/egress"}))
			Expect(readPipelineExporters(pipelines, "logs/post-filter/default")).
				To(ConsistOf("forward/logs-default-exporter"))
			Expect(processors["dash0metering/post-filter"]).To(HaveKeyWithValue("mode", "mark_only"))
		})

		It("should render dash0filter tunables when set on the SignalControl config [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                      true,
					SamplingEnabled:              true,
					SpamFilterEnabled:            true,
					SpamFilterCacheExpiration:    "30s",
					SpamFilterAllowNoSettingsExt: true,
					Endpoint:                     "decision-maker.example.com:443",
					ApiEndpoint:                  "https://control-plane-api.dash0.com",
					Dataset:                      "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).To(HaveKey("dash0filter/ingress"))
			webFilter := processors["dash0filter/ingress"].(map[string]interface{})
			Expect(webFilter["cache_expiration"]).To(Equal("30s"))
			Expect(webFilter["allow_no_settings_ext"]).To(BeTrue())
			// The metric_recorder wiring coexists with the spam-filter tunables.
			Expect(webFilter).To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder"))
		})

		It("should move dash0filter out of common-processors into the SC branches with namespaced exporters [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// With namespaced exporters, each branch gets its own dash0filter instance so its spam counters egress
			// through that branch's exporter.

			// It runs in the default SC branches (downstream of routing) instead.
			Expect(readPipelineProcessors(pipelines, "traces/sc/default")).To(ContainElement("dash0filter/ingress"))
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).To(ContainElement("dash0filter/ingress"))
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(ContainElements("dash0filter/ingress", "dash0filter/egress"))
		})

		It("should still wire dash0filter when sampling is disabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   false,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).To(HaveKey("dash0filter/ingress"))

			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineProcessors(pipelines, "traces/sc/default")).To(ContainElement("dash0filter/ingress"))
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).To(ContainElement("dash0filter/ingress"))
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(ContainElements("dash0filter/ingress", "dash0filter/egress"))
		})

		It("should not wire the dash0filter processor when spamFilter is disabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: false,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).ToNot(HaveKey("dash0filter/ingress"))

			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineProcessors(pipelines, "traces/sc/default")).
				ToNot(ContainElement("dash0filter/ingress"))
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).
				ToNot(ContainElement("dash0filter/ingress"))
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).
				ToNot(ContainElement("dash0filter/ingress"))
			Expect(readPipelineProcessors(pipelines, "traces/post-filter/default")).
				To(Equal([]any{"dash0metering/post-filter"}))
			Expect(pipelines["logs/post-filter/default"]).ToNot(HaveKey("processors"))
			Expect(readPipelineExporters(pipelines, "logs/post-filter/default")).
				To(ConsistOf("forward/logs-default-exporter"))
		})

		It("should wire the dash0filter processor into the metrics pipeline when SignalControl + spamFilter "+
			"are enabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).To(HaveKey("resource/signal_control_attributes"))
			Expect(processors).To(HaveKey("dash0filter/ingress"))
			webFilter := processors["dash0filter/ingress"].(map[string]interface{})
			// With a default Dash0 exporter and infrastructure metrics enabled the metric recorder is active, so
			// dash0filter always carries the metric_recorder wiring even when no spam-filter tunables are set.
			Expect(webFilter).To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder"))
			Expect(webFilter).To(HaveKeyWithValue("default_dataset", "default"))
			Expect(webFilter).To(HaveLen(5),
				"dash0filter/ingress should carry only its role, signal_control_modes, apply_positive_filters_only, "+
					"metric_recorder and default_dataset when no tunables set")

			extensions := collectorConfig["extensions"].(map[string]interface{})
			Expect(extensions).To(HaveKey("dash0settingsonedgeextension"))
			serviceExtensions := (collectorConfig["service"].(map[string]interface{}))["extensions"].([]interface{})
			Expect(serviceExtensions).To(ContainElement("dash0settingsonedgeextension"))

			// Without namespaced exporters the default SC branch is fed via forward/metrics-to-sc.
			pipelines := readPipelines(collectorConfig)
			metricsScProcessors := readPipelineProcessors(pipelines, "metrics/sc/default")
			Expect(metricsScProcessors).To(ContainElements("resource/signal_control_attributes", "dash0filter/ingress", "dash0filter/egress"),
				"dash0filter must run after resource/signal_control_attributes sets SignalControl attributes")
		})

		It("should render dash0filter tunables when set on the SignalControl config [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                      true,
					SamplingEnabled:              true,
					SpamFilterEnabled:            true,
					SpamFilterCacheExpiration:    "30s",
					SpamFilterAllowNoSettingsExt: true,
					Endpoint:                     "decision-maker.example.com:443",
					ApiEndpoint:                  "https://control-plane-api.dash0.com",
					Dataset:                      "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).To(HaveKey("dash0filter/ingress"))
			webFilter := processors["dash0filter/ingress"].(map[string]interface{})
			Expect(webFilter["cache_expiration"]).To(Equal("30s"))
			Expect(webFilter["allow_no_settings_ext"]).To(BeTrue())
			// The metric_recorder wiring coexists with the spam-filter tunables.
			Expect(webFilter).To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder"))
		})

		It("should move dash0filter out of metrics/common-processors into the SC branch with namespaced exporters [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedOtlpExporters(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)
			// The default metrics SC branch (downstream of routing) runs the shared dash0filter instance.
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(ContainElements("dash0filter/ingress", "dash0filter/egress"))
		})

		It("should keep SignalControl off a non-Dash0 default exporter via a default passthrough [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMixedDefaultOtlpExporters(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			connectors := collectorConfig["connectors"].(map[string]interface{})
			pipelines := readPipelines(collectorConfig)

			grpcName := "otlp_grpc/default_1"
			dash0Name := "otlp_grpc/dash0/default"

			// Routing is used (namespaced exporters present) and its default_pipelines split the default Dash0 vs
			// non-Dash0 metrics.
			Expect(connectors).To(HaveKey("routing/metrics"))
			// SC runs in the default SC branch.
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(ContainElement("resource/signal_control_attributes"))
			// The SC'd default sink exports only the Dash0 exporter; the passthrough carries the non-Dash0 one with no SC.
			Expect(readPipelineExporters(pipelines, "metrics/export/default")).To(ContainElement(dash0Name))
			Expect(readPipelineExporters(pipelines, "metrics/export/default")).ToNot(ContainElement(grpcName))
			Expect(pipelines).ToNot(HaveKey("metrics/export/default/passthrough"))
		})

		It("should still wire dash0filter into the metrics pipeline when sampling is disabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   false,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).To(HaveKey("dash0filter/ingress"))

			extensions := collectorConfig["extensions"].(map[string]interface{})
			Expect(extensions).To(HaveKey("dash0settingsonedgeextension"))

			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(ContainElements("dash0filter/ingress", "dash0filter/egress"))
		})

		It("should not wire the dash0filter processor when spamFilter is disabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: false,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).ToNot(HaveKey("dash0filter/ingress"))
			// resource/signal_control_attributes and the settings extension are still wired whenever
			// SignalControl is enabled, regardless of the spam filter.
			Expect(processors).To(HaveKey("resource/signal_control_attributes"))

			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).
				ToNot(ContainElement("dash0filter/ingress"))
		})

		It("should wire the dash0metricrecorder extension + receiver when SignalControl + spamFilter are enabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			// The extension is declared with the built-in defaults (rendered as an empty body) and started via
			// service.extensions.
			extensions := collectorConfig["extensions"].(map[string]interface{})
			Expect(extensions).To(HaveKey("dash0metricrecorder"))
			Expect(extensions["dash0metricrecorder"].(map[string]interface{})).To(BeEmpty())
			Expect(readServiceExtensions(collectorConfig)).To(ContainElement("dash0metricrecorder"))

			// The receiver drains the extension of the same component ID.
			receivers := collectorConfig["receivers"].(map[string]interface{})
			Expect(receivers).To(HaveKey("dash0metricrecorder"))
			Expect(receivers["dash0metricrecorder"].(map[string]interface{})["metric_recorder"]).
				To(Equal("dash0metricrecorder"))

			// The producer (dash0filter) points at the extension.
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors["dash0filter/ingress"].(map[string]interface{})["metric_recorder"]).
				To(Equal("dash0metricrecorder"))

			// The counters get their own pipeline and exactly one exporter, so a datapoint reaches Dash0 once. The
			// exporter is asserted by name rather than against another pipeline, which renders from the same
			// template fragment and would agree with it even if both lost the exporter.
			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineReceivers(pipelines, "metrics/signal-control-counters")).
				To(ConsistOf("dash0metricrecorder"))
			Expect(readPipelineExporters(pipelines, "metrics/signal-control-counters")).
				To(ConsistOf("otlp_grpc/dash0/default"))
			Expect(readPipelineReceivers(pipelines, "metrics/derived/default")).
				ToNot(ContainElement("dash0metricrecorder"))
		})

		It("should still wire the dash0metricrecorder when spamFilter is disabled, for the metering counters [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: false,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			// dash0redmetrics is a SignalControl capability and is wired unconditionally, so metering - and hence
			// a recorder to count into - is required even with the spam filter off.
			Expect(collectorConfig["extensions"].(map[string]interface{})).To(HaveKey("dash0metricrecorder"))
			Expect(collectorConfig["receivers"].(map[string]interface{})).To(HaveKey("dash0metricrecorder"))
			Expect(readServiceExtensions(collectorConfig)).To(ContainElement("dash0metricrecorder"))
			Expect(readPipelineReceivers(readPipelines(collectorConfig), "metrics/signal-control-counters")).
				To(ConsistOf("dash0metricrecorder"))
			Expect(collectorConfig["processors"].(map[string]interface{})).ToNot(HaveKey("dash0filter/ingress"))
		})

		It("should not wire the dash0metricrecorder when there is no default Dash0 export path [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestPassthroughOnlyDefaultExporters(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			// $scDefault is false (no default Dash0 exporter), so the recorder is not wired and dash0filter carries
			// no metric_recorder.
			Expect(collectorConfig["extensions"].(map[string]interface{})).ToNot(HaveKey("dash0metricrecorder"))
			Expect(collectorConfig["receivers"].(map[string]interface{})).ToNot(HaveKey("dash0metricrecorder"))
			Expect(readPipelines(collectorConfig)).ToNot(HaveKey("metrics/signal-control-counters"))
			if dash0filter, ok := collectorConfig["processors"].(map[string]interface{})["dash0filter/ingress"].(map[string]interface{}); ok {
				Expect(dash0filter).ToNot(HaveKey("metric_recorder"))
			}
		})

		It("should wire the dash0metricrecorder extension + receiver when SignalControl + spamFilter are enabled [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			extensions := collectorConfig["extensions"].(map[string]interface{})
			Expect(extensions).To(HaveKey("dash0metricrecorder"))
			Expect(readServiceExtensions(collectorConfig)).To(ContainElement("dash0metricrecorder"))

			receivers := collectorConfig["receivers"].(map[string]interface{})
			Expect(receivers).To(HaveKey("dash0metricrecorder"))
			Expect(receivers["dash0metricrecorder"].(map[string]interface{})["metric_recorder"]).
				To(Equal("dash0metricrecorder"))

			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors["dash0filter/ingress"].(map[string]interface{})["metric_recorder"]).
				To(Equal("dash0metricrecorder"))

			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineReceivers(pipelines, "metrics/signal-control-counters")).
				To(ConsistOf("dash0metricrecorder"))
			Expect(readPipelineExporters(pipelines, "metrics/signal-control-counters")).
				To(ConsistOf("otlp_grpc/dash0/default"))
		})

		It("should wire the dash0metricrecorder independently of infrastructure metrics collection [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: false,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			// This collector always has a metrics egress path for the SignalControl counters, so the recorder does
			// not depend on Kubernetes infrastructure metrics collection (unlike on the cluster-metrics collector).
			Expect(collectorConfig["extensions"].(map[string]interface{})).To(HaveKey("dash0metricrecorder"))
			Expect(collectorConfig["receivers"].(map[string]interface{})).To(HaveKey("dash0metricrecorder"))
			Expect(readPipelineReceivers(readPipelines(collectorConfig), "metrics/signal-control-counters")).
				To(ConsistOf("dash0metricrecorder"))
			Expect(collectorConfig["processors"].(map[string]interface{})["dash0filter/ingress"].(map[string]interface{})).
				To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder"))
		})

		It("should wire a per-branch dash0metricrecorder for each namespaced dataset, exporting to that branch's exporters [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedMultiDatasetExporters(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// namespace-1 has two Dash0 dataset branches (0 and 1); each gets its own recorder instance.
			for _, idx := range []string{"0", "1"} {
				id := "dash0metricrecorder/ns/" + namespace1 + "/" + idx
				filterID := "dash0filter/ns/" + namespace1 + "/" + idx + "/ingress"

				Expect(collectorConfig["extensions"].(map[string]interface{})).To(HaveKey(id))
				Expect(readServiceExtensions(collectorConfig)).To(ContainElement(id))
				Expect(collectorConfig["receivers"].(map[string]interface{})[id].(map[string]interface{})["metric_recorder"]).
					To(Equal(id))
				Expect(collectorConfig["processors"].(map[string]interface{})[filterID].(map[string]interface{})["metric_recorder"]).
					To(Equal(id))

				// The per-branch filter (not the shared dash0filter) runs in all three per-ns SC pipelines.
				Expect(readPipelineProcessors(pipelines, "traces/sc/ns/"+namespace1+"/"+idx)).To(ContainElement(filterID))
				Expect(readPipelineProcessors(pipelines, "metrics/sc/ns/"+namespace1+"/"+idx)).To(ContainElement(filterID))
				Expect(readPipelineProcessors(pipelines, "logs/sc/ns/"+namespace1+"/"+idx)).To(ContainElement(filterID))

				// The branch drains its recorder through the branch's own single exporter, so the counts carry the
				// branch's dataset (via that exporter's Dash0-Dataset header) and reach Dash0 exactly once. Both
				// lists are pinned in full, so an extra receiver or a second exporter fails here.
				counterPipeline := "metrics/signal-control-counters/ns/" + namespace1 + "/" + idx
				Expect(readPipelineReceivers(pipelines, counterPipeline)).To(ConsistOf(id))
				Expect(readPipelineExporters(pipelines, counterPipeline)).
					To(ConsistOf("otlp_grpc/dash0/ns/" + namespace1 + "/" + idx))

				// signalToMetrics is off in this config, so RED metrics are the only receiver of the derived
				// pipeline; the recorder must not ride it, since it fans out to every exporter of the branch.
				Expect(readPipelineReceivers(pipelines, "metrics/derived/ns/"+namespace1+"/"+idx)).
					To(ConsistOf("dash0redmetrics/ns/" + namespace1 + "/" + idx))
			}
		})

		It("should still wire the per-branch dash0metricrecorder when spamFilter is disabled with namespaced datasets [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedMultiDatasetExporters(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SamplingEnabled:   true,
					SpamFilterEnabled: false,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// With the spam filter off no filter is wired, but every branch still has a metering instance recording
			// into its recorder - the first one counts, the rest report only that they are metering - so the
			// per-branch recorders and their drains remain.
			Expect(collectorConfig["processors"].(map[string]interface{})).ToNot(HaveKey("dash0filter/ns/" + namespace1 + "/0/ingress"))
			for _, idx := range []string{"0", "1"} {
				id := "dash0metricrecorder/ns/" + namespace1 + "/" + idx
				Expect(collectorConfig["extensions"].(map[string]interface{})).To(HaveKey(id))
				Expect(collectorConfig["receivers"].(map[string]interface{})).To(HaveKey(id))
				Expect(collectorConfig["processors"].(map[string]interface{})).ToNot(HaveKey("dash0filter/ns/" + namespace1 + "/" + idx))
				Expect(collectorConfig["processors"].(map[string]interface{})["dash0metering/ns/"+namespace1+"/"+idx].(map[string]interface{})).
					To(HaveKeyWithValue("metric_recorder", id))
				Expect(readPipelineReceivers(pipelines, "metrics/signal-control-counters/ns/"+namespace1+"/"+idx)).
					To(ConsistOf(id))
				Expect(readServiceExtensions(collectorConfig)).To(ContainElement(id))
			}
			verifyProcessorDoesNotAppearInAnyPipeline(collectorConfig, "dash0filter/ns/"+namespace1+"/0/ingress")
		})

		It("should wire a per-branch dash0metricrecorder for each namespaced dataset [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedMultiDatasetExporters(),
				SignalControl: SignalControlConfig{
					Enabled:           true,
					SpamFilterEnabled: true,
					Endpoint:          "decision-maker.example.com:443",
					ApiEndpoint:       "https://control-plane-api.dash0.com",
					Dataset:           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			for _, idx := range []string{"0", "1"} {
				id := "dash0metricrecorder/ns/" + namespace1 + "/" + idx
				filterID := "dash0filter/ns/" + namespace1 + "/" + idx + "/ingress"

				Expect(collectorConfig["extensions"].(map[string]interface{})).To(HaveKey(id))
				Expect(readServiceExtensions(collectorConfig)).To(ContainElement(id))
				Expect(collectorConfig["receivers"].(map[string]interface{})[id].(map[string]interface{})["metric_recorder"]).
					To(Equal(id))
				Expect(collectorConfig["processors"].(map[string]interface{})[filterID].(map[string]interface{})["metric_recorder"]).
					To(Equal(id))
				Expect(readPipelineProcessors(pipelines, "metrics/sc/ns/"+namespace1+"/"+idx)).To(ContainElement(filterID))

				counterPipeline := "metrics/signal-control-counters/ns/" + namespace1 + "/" + idx
				Expect(readPipelineReceivers(pipelines, counterPipeline)).To(ConsistOf(id))
				Expect(readPipelineExporters(pipelines, counterPipeline)).
					To(ConsistOf("otlp_grpc/dash0/ns/" + namespace1 + "/" + idx))
			}
		})

		It("should render dash0operation as an empty object when no operation processor tunables are set [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:     true,
					Endpoint:    "decision-maker.example.com:443",
					ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset:     "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).To(HaveKey("dash0operation"))
			Expect(processors["dash0operation"].(map[string]interface{})).
				To(BeEmpty(), "dash0operation should render as `{}` when no tunables set")
		})

		It("should render prefer_span_name when set on the SignalControl config [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                 true,
					OperationPreferSpanName: true,
					Endpoint:                "decision-maker.example.com:443",
					ApiEndpoint:             "https://control-plane-api.dash0.com",
					Dataset:                 "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			operation := processors["dash0operation"].(map[string]interface{})
			Expect(operation["prefer_span_name"]).To(BeTrue())
			Expect(operation).ToNot(HaveKey("cardinality_rules"))
		})

		It("should render cardinality_rules with nested operation_matchers when set on the SignalControl config [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled: true,
					OperationCardinalityRules: []SignalControlCardinalityRule{
						{
							Id:              "warehouse-sites",
							SourceAttribute: "url.path",
							QuickFilter:     "/sites/",
							OperationMatchers: []SignalControlOperationMatcher{
								{
									Regex:        "/sites/([a-z0-9-]+)/",
									Replacements: []string{"site"},
									QuickFilter:  "/sites/",
									Literal:      true,
								},
								{
									Regex:        "/zones/([a-z0-9-]+)/",
									Replacements: []string{"zone"},
								},
							},
						},
					},
					Endpoint:    "decision-maker.example.com:443",
					ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset:     "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			operation := processors["dash0operation"].(map[string]interface{})
			Expect(operation).ToNot(HaveKey("prefer_span_name"))

			rules := operation["cardinality_rules"].([]interface{})
			Expect(rules).To(HaveLen(1))
			rule := rules[0].(map[string]interface{})
			Expect(rule["id"]).To(Equal("warehouse-sites"))
			Expect(rule["source_attribute"]).To(Equal("url.path"))
			Expect(rule["quick_filter"]).To(Equal("/sites/"))

			matchers := rule["operation_matchers"].([]interface{})
			Expect(matchers).To(HaveLen(2))
			first := matchers[0].(map[string]interface{})
			Expect(first["regex"]).To(Equal("/sites/([a-z0-9-]+)/"))
			Expect(first["replacements"]).To(Equal([]interface{}{"site"}))
			Expect(first["quick_filter"]).To(Equal("/sites/"))
			Expect(first["literal"]).To(BeTrue())

			second := matchers[1].(map[string]interface{})
			Expect(second["regex"]).To(Equal("/zones/([a-z0-9-]+)/"))
			Expect(second["replacements"]).To(Equal([]interface{}{"zone"}))
			Expect(second).ToNot(HaveKey("quick_filter"), "an unset quick_filter must be omitted")
			Expect(second).ToNot(HaveKey("literal"), "a false literal must be omitted")
		})

		It("should render sampling fallback ratio and debug when set on the SignalControl config [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                     true,
					SamplingEnabled:             true,
					SamplingFallbackSampleRatio: "0.5",
					SamplingDebug:               true,
					Endpoint:                    "decision-maker.example.com:443",
					ApiEndpoint:                 "https://control-plane-api.dash0.com",
					Dataset:                     "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			sampling := processors["dash0sampling"].(map[string]interface{})
			Expect(sampling["fallback_sample_ratio"]).To(Equal(0.5))
			Expect(sampling["debug"]).To(BeTrue())
		})

		It("should omit sampling fallback ratio and debug when unset [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:         true,
					SamplingEnabled: true,
					Endpoint:        "decision-maker.example.com:443",
					ApiEndpoint:     "https://control-plane-api.dash0.com",
					Dataset:         "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			sampling := processors["dash0sampling"].(map[string]interface{})
			Expect(sampling).ToNot(HaveKey("fallback_sample_ratio"))
			Expect(sampling).ToNot(HaveKey("debug"))
			Expect(sampling).To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder"))
		})

		It("should render the disk trace reservoir max_disk_bytes and metric_level [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                       true,
					SamplingEnabled:               true,
					SamplingReservoirType:         "disk",
					SamplingReservoirMaxDiskBytes: 2 * 1024 * 1024 * 1024,
					SamplingReservoirMetricLevel:  "detailed",
					Endpoint:                      "decision-maker.example.com:443",
					ApiEndpoint:                   "https://control-plane-api.dash0.com",
					Dataset:                       "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			sampling := processors["dash0sampling"].(map[string]interface{})
			reservoir := sampling["reservoir"].(map[string]interface{})
			Expect(reservoir["type"]).To(Equal("disk"))
			Expect(reservoir["data_dir"]).To(Equal("/var/lib/dash0/trace-reservoir"))
			Expect(reservoir["max_disk_bytes"]).To(BeNumerically("==", int64(2*1024*1024*1024)))
			Expect(reservoir["metric_level"]).To(Equal("detailed"))
			Expect(reservoir).ToNot(HaveKey("max_memory_bytes"))
		})

		It("should render the serialized_memory trace reservoir without disk fields or max_memory_bytes when "+
			"unset [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                      true,
					SamplingEnabled:              true,
					SamplingReservoirType:        "serialized_memory",
					SamplingReservoirMetricLevel: "basic",
					Endpoint:                     "decision-maker.example.com:443",
					ApiEndpoint:                  "https://control-plane-api.dash0.com",
					Dataset:                      "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			sampling := processors["dash0sampling"].(map[string]interface{})
			reservoir := sampling["reservoir"].(map[string]interface{})
			Expect(reservoir["type"]).To(Equal("serialized_memory"))
			Expect(reservoir["metric_level"]).To(Equal("basic"))
			Expect(reservoir).ToNot(HaveKey("data_dir"))
			Expect(reservoir).ToNot(HaveKey("max_disk_bytes"))
			Expect(reservoir).ToNot(HaveKey("max_memory_bytes"))
			Expect(reservoir).ToNot(HaveKey("buffer_duration"))
		})

		It("should render the serialized_memory trace reservoir max_memory_bytes when set [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                         true,
					SamplingEnabled:                 true,
					SamplingReservoirType:           "serialized_memory",
					SamplingReservoirMaxMemoryBytes: 512 * 1024 * 1024,
					SamplingReservoirMetricLevel:    "basic",
					Endpoint:                        "decision-maker.example.com:443",
					ApiEndpoint:                     "https://control-plane-api.dash0.com",
					Dataset:                         "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			sampling := processors["dash0sampling"].(map[string]interface{})
			reservoir := sampling["reservoir"].(map[string]interface{})
			Expect(reservoir["type"]).To(Equal("serialized_memory"))
			Expect(reservoir["max_memory_bytes"]).To(BeNumerically("==", int64(512*1024*1024)))
			Expect(reservoir).ToNot(HaveKey("data_dir"))
			Expect(reservoir).ToNot(HaveKey("max_disk_bytes"))
		})

		It("should render the trace reservoir buffer_duration when set [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                         true,
					SamplingEnabled:                 true,
					SamplingReservoirType:           "serialized_memory",
					SamplingReservoirMetricLevel:    "basic",
					SamplingReservoirBufferDuration: "1m30s",
					Endpoint:                        "decision-maker.example.com:443",
					ApiEndpoint:                     "https://control-plane-api.dash0.com",
					Dataset:                         "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			sampling := processors["dash0sampling"].(map[string]interface{})
			reservoir := sampling["reservoir"].(map[string]interface{})
			Expect(reservoir["buffer_duration"]).To(Equal("1m30s"))
		})

		It("should render sampling enable_batching when set [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                true,
					SamplingEnabled:        true,
					SamplingEnableBatching: true,
					Endpoint:               "decision-maker.example.com:443",
					ApiEndpoint:            "https://control-plane-api.dash0.com",
					Dataset:                "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			sampling := processors["dash0sampling"].(map[string]interface{})
			Expect(sampling["enable_batching"]).To(BeTrue())
		})

		It("should omit sampling enable_batching when unset [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:         true,
					SamplingEnabled: true,
					Endpoint:        "decision-maker.example.com:443",
					ApiEndpoint:     "https://control-plane-api.dash0.com",
					Dataset:         "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			sampling := processors["dash0sampling"].(map[string]interface{})
			Expect(sampling).ToNot(HaveKey("enable_batching"))
		})

		It("should render dash0redmetrics as an empty object when no tunables are set [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:     true,
					Endpoint:    "decision-maker.example.com:443",
					ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset:     "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			connectors := collectorConfig["connectors"].(map[string]interface{})
			Expect(connectors).To(HaveKey("dash0redmetrics"))
			Expect(connectors["dash0redmetrics"].(map[string]interface{})).
				To(BeEmpty(), "dash0redmetrics should render as `{}` when no tunables set")
		})

		It("should render dash0redmetrics tunables when set on the SignalControl config [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                            true,
					RedMetricsMaxTimeSeries:            ptr.To(int32(12000)),
					RedMetricsAdditionalSpanAttributes: []string{"http.route", "http.request.method"},
					Endpoint:                           "decision-maker.example.com:443",
					ApiEndpoint:                        "https://control-plane-api.dash0.com",
					Dataset:                            "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			connectors := collectorConfig["connectors"].(map[string]interface{})
			redMetrics := connectors["dash0redmetrics"].(map[string]interface{})
			Expect(redMetrics["max_time_series"]).To(Equal(12000))
			Expect(redMetrics["additional_span_attributes"]).
				To(Equal([]interface{}{"http.route", "http.request.method"}))
		})
	})

	DescribeTable("should batch in the exporters", func(
		sendBatchSize *uint32,
		sendBatchMaxSize *uint32,
		sendingQueueSizeMiB *uint32,
		expectedSendingQueue map[string]any,
	) {
		exps := cmTestMultipleNamespacedOtlpExporters()
		nonDash0ExporterNames := map[string]bool{}
		for _, ns := range exps.AllNamespaceKeys() {
			for _, exporter := range exps.Namespaced[ns] {
				if !exporter.IsDash0() {
					nonDash0ExporterNames[exporter.Name] = true
				}
			}
		}
		Expect(nonDash0ExporterNames).ToNot(BeEmpty())
		expectedNonDash0SendingQueue := maps.Clone(expectedSendingQueue)
		expectedNonDash0SendingQueue["num_consumers"] =
			int(newExporterBatching(sendBatchSize, sendBatchMaxSize, sendingQueueSizeMiB, 0).NonDash0().NumConsumers)
		for _, cmTypeDef := range configMapTypeDefinitions {
			config := &oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         exps,
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				SendBatchSize:       sendBatchSize,
				SendBatchMaxSize:    sendBatchMaxSize,
				SendingQueueSizeMiB: sendingQueueSizeMiB,
				SignalControl: SignalControlConfig{
					Enabled:     true,
					Endpoint:    "decision-maker.example.com:443",
					ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset:     "default",
				},
				DevelopmentMode: true,
			}
			config.Images.SignalControlCollectorImage = "signal-control-collector:latest"
			configMap, err := cmTypeDef.assembleConfigMapFunction(config, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			exporters := ReadFromMap(parseConfigMapContent(configMap), []string{"exporters"}).(map[string]any)
			Expect(exporters).To(HaveKey("otlp/signal-control-collector"))
			for name, exporter := range exporters {
				if name == "debug" {
					continue
				}
				expected := expectedSendingQueue
				if nonDash0ExporterNames[name] {
					expected = expectedNonDash0SendingQueue
				}
				Expect(ReadFromMap(exporter.(map[string]any), []string{"sending_queue"})).
					To(Equal(expected), fmt.Sprintf("%s: %s", cmTypeDef.cmType, name))
			}
		}
	},
		Entry("with byte-sized batches if no batch size settings are provided", nil, nil, nil, map[string]any{
			"sizer":      "bytes",
			"queue_size": 67108864,
			"batch": map[string]any{
				"sizer":         "bytes",
				"flush_timeout": "200ms",
				"min_size":      2097152,
				"max_size":      33554432,
			},
		}),
		Entry("with byte-sized batches if the batch size settings are zero", ptr.To(uint32(0)), ptr.To(uint32(0)), nil,
			map[string]any{
				"sizer":      "bytes",
				"queue_size": 67108864,
				"batch": map[string]any{
					"sizer":         "bytes",
					"flush_timeout": "200ms",
					"min_size":      2097152,
					"max_size":      33554432,
				},
			}),
		Entry("with item-sized batches and max_size if sendBatchMaxSize is set", nil, ptr.To(uint32(16384)), nil,
			map[string]any{
				"sizer":      "bytes",
				"queue_size": 67108864,
				"batch": map[string]any{
					"sizer":         "items",
					"flush_timeout": "200ms",
					"min_size":      8192,
					"max_size":      16384,
				},
			}),
		Entry("with item-sized batches and min_size if sendBatchSize is set", ptr.To(uint32(4096)), nil, nil,
			map[string]any{
				"sizer":      "bytes",
				"queue_size": 67108864,
				"batch": map[string]any{
					"sizer":         "items",
					"flush_timeout": "200ms",
					"min_size":      4096,
				},
			}),
		Entry("with item-sized batches, min_size and max_size if both are set",
			ptr.To(uint32(4096)), ptr.To(uint32(16384)), nil,
			map[string]any{
				"sizer":      "bytes",
				"queue_size": 67108864,
				"batch": map[string]any{
					"sizer":         "items",
					"flush_timeout": "200ms",
					"min_size":      4096,
					"max_size":      16384,
				},
			}),
		Entry("with the configured queue size if sendingQueueSizeMiB is set", nil, nil, ptr.To(uint32(100)), map[string]any{
			"sizer":      "bytes",
			"queue_size": 104857600,
			"batch": map[string]any{
				"sizer":         "bytes",
				"flush_timeout": "200ms",
				"min_size":      2097152,
				"max_size":      33554432,
			},
		}),
		Entry("with min_size capped at the queue size if the queue is smaller than the default min_size",
			nil, nil, ptr.To(uint32(1)),
			map[string]any{
				"sizer":      "bytes",
				"queue_size": 1048576,
				"batch": map[string]any{
					"sizer":         "bytes",
					"flush_timeout": "200ms",
					"min_size":      1048576,
					"max_size":      33554432,
				},
			}),
		Entry("without capping min_size at the queue size if batches are sized in items",
			ptr.To(uint32(2000000)), nil, ptr.To(uint32(1)),
			map[string]any{
				"sizer":      "bytes",
				"queue_size": 1048576,
				"batch": map[string]any{
					"sizer":         "items",
					"flush_timeout": "200ms",
					"min_size":      2000000,
				},
			}),
	)

	DescribeTable("should size the sending queue", func(
		sendingQueueSizeMiB *uint32,
		memorySoftLimitMiB int,
		expectedQueueSizeMiB uint64,
	) {
		Expect(newExporterBatching(nil, nil, sendingQueueSizeMiB, memorySoftLimitMiB).QueueSizeBytes).
			To(Equal(expectedQueueSizeMiB * 1024 * 1024))
	},
		Entry("with the default if the collector has no memory limit", nil, 0, uint64(64)),
		Entry("with a share of the memory_limiter soft limit", nil, 372, uint64(74)),
		Entry("with at least one MiB if the memory_limiter soft limit is very small", nil, 3, uint64(1)),
		Entry("with the configured size, which takes precedence", ptr.To(uint32(100)), 372, uint64(100)),
		Entry("with a share of the memory_limiter soft limit if the configured size is zero", ptr.To(uint32(0)), 372, uint64(74)),
	)

	DescribeTable("should derive the number of consumers of exporters to other backends than Dash0", func(
		sendBatchSize *uint32,
		sendingQueueSizeMiB uint32,
		expectedNumConsumers uint32,
	) {
		batching := newExporterBatching(sendBatchSize, nil, ptr.To(sendingQueueSizeMiB), 0)
		Expect(batching.NumConsumers).To(BeZero())
		Expect(batching.NonDash0().NumConsumers).To(Equal(expectedNumConsumers))
	},
		Entry("with the minimum if the queue is smaller than min_size", nil, uint32(1), uint32(20)),
		Entry("with the minimum if fewer batches fit into the queue", nil, uint32(38), uint32(20)),
		Entry("with the number of batches that fit into the queue", nil, uint32(74), uint32(37)),
		Entry("with the number of batches that fit into a larger queue", nil, uint32(174), uint32(87)),
		Entry("with the maximum if more batches fit into the queue", nil, uint32(1000), uint32(100)),
		Entry("with the minimum if batches are sized in items", ptr.To(uint32(4096)), uint32(174), uint32(20)),
	)

	It("should derive the sending queue capacity from the collector's memory limit", func() {
		config := &oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         cmTestSingleDefaultOtlpExporter(),
			KubernetesInfrastructureMetricsCollectionEnabled: true,
			DaemonSetCollectorMemoryLimit:                    resource.MustParse("500Mi"),
			DeploymentCollectorMemoryLimit:                   resource.MustParse("1Gi"),
		}
		expectedQueueSizePerCollector := map[configMapType]int{
			// 500Mi: memory_limiter soft limit 372 MiB, 20% of it is 74 MiB
			configMapTypeDaemonSet: 74 * 1024 * 1024,
			// 1Gi: memory_limiter soft limit 871 MiB, 20% of it is 174 MiB
			configMapTypeDeployment: 174 * 1024 * 1024,
		}
		for _, cmTypeDef := range configMapTypeDefinitions {
			configMap, err := cmTypeDef.assembleConfigMapFunction(config, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			exporters := ReadFromMap(parseConfigMapContent(configMap), []string{"exporters"}).(map[string]any)
			for name, exporter := range exporters {
				Expect(ReadFromMap(exporter.(map[string]any), []string{"sending_queue", "queue_size"})).
					To(Equal(expectedQueueSizePerCollector[cmTypeDef.cmType]), fmt.Sprintf("%s: %s", cmTypeDef.cmType, name))
			}
		}
	})

	DescribeTable("should derive the message size limit of the OTLP gRPC receivers from the sending queue capacities", func(
		daemonSetMemoryLimit string,
		deploymentMemoryLimit string,
		signalControlMemoryLimit string,
		sendingQueueSizeMiB *uint32,
		sceOnlyMode bool,
		expectedDaemonSetMiB int,
		expectedSignalControlMiB int,
	) {
		parseMemoryLimit := func(limit string) resource.Quantity {
			if limit == "" {
				return resource.Quantity{}
			}
			return resource.MustParse(limit)
		}
		config := &oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         cmTestSingleDefaultOtlpExporter(),
			SignalControl: SignalControlConfig{
				Enabled:     true,
				Endpoint:    "decision-maker.example.com:443",
				ApiEndpoint: "https://control-plane-api.dash0.com",
				Dataset:     "default",
			},
			SignalControlSceOnlyMode:          sceOnlyMode,
			SendingQueueSizeMiB:               sendingQueueSizeMiB,
			DaemonSetCollectorMemoryLimit:     parseMemoryLimit(daemonSetMemoryLimit),
			DeploymentCollectorMemoryLimit:    parseMemoryLimit(deploymentMemoryLimit),
			SignalControlCollectorMemoryLimit: parseMemoryLimit(signalControlMemoryLimit),
		}
		maxRecvMsgSizePath := []string{"receivers", "otlp", "protocols", "grpc", "max_recv_msg_size_mib"}

		daemonSetConfigMap, err := assembleDaemonSetCollectorConfigMap(
			config, monitoredNamespaces, nil, nil, nil, nil, TargetAllocatorMtlsConfig{}, false)
		Expect(err).ToNot(HaveOccurred())
		Expect(ReadFromMap(parseConfigMapContent(daemonSetConfigMap), maxRecvMsgSizePath)).
			To(Equal(expectedDaemonSetMiB))

		signalControlConfigMap, err := assembleSignalControlCollectorConfigMap(config, monitoredNamespaces, false)
		Expect(err).ToNot(HaveOccurred())
		Expect(ReadFromMap(parseConfigMapContent(signalControlConfigMap), maxRecvMsgSizePath)).
			To(Equal(expectedSignalControlMiB))
	},
		// memory_limiter soft limits: 500Mi -> 372 MiB, 1Gi -> 871 MiB, 2Gi -> 1742 MiB; the queues get 20% of it.
		Entry("with the default memory limits", "500Mi", "500Mi", "1Gi", nil, false, 74, 74),
		Entry("with the default queue capacity if the collectors have no memory limit", "", "", "", nil, false, 64, 64),
		Entry("with the configured queue capacity", "500Mi", "500Mi", "1Gi", ptr.To(uint32(100)), false, 100, 100),
		Entry("with the largest producer queue capacity for the SignalControl collector",
			"500Mi", "1Gi", "2Gi", nil, false, 74, 174),
		Entry("with the SignalControl collector's own queue capacity if the daemonset's exceeds it",
			"2Gi", "500Mi", "1Gi", nil, false, 348, 174),
		Entry("with the SignalControl collector's own queue capacity if the deployment's exceeds it",
			"500Mi", "2Gi", "1Gi", nil, false, 74, 174),
		Entry("with the SignalControl collector's own queue capacity in SCE-only mode",
			"500Mi", "500Mi", "1Gi", nil, true, 74, 174),
	)

	DescribeTable("should set the max_log_size of the file_log receivers", func(
		daemonSetMemoryLimit string,
		sendingQueueSizeMiB *uint32,
		configuredMaxLogSizeBytes *uint64,
		expectedMaxLogSize int,
	) {
		config := &oTelColConfig{
			OperatorNamespace:      OperatorNamespace,
			NamePrefix:             namePrefix,
			Exporters:              cmTestSingleDefaultOtlpExporter(),
			SendingQueueSizeMiB:    sendingQueueSizeMiB,
			FileLogMaxLogSizeBytes: configuredMaxLogSizeBytes,
			SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
				SelfMonitoringEnabled: true,
			},
			PrometheusCrdSupportEnabled: true,
		}
		if daemonSetMemoryLimit != "" {
			config.DaemonSetCollectorMemoryLimit = resource.MustParse(daemonSetMemoryLimit)
		}
		configMap, err := assembleDaemonSetCollectorConfigMap(
			config, monitoredNamespaces, monitoredNamespaces, nil, nil, nil, TargetAllocatorMtlsConfig{}, false)
		Expect(err).ToNot(HaveOccurred())
		collectorConfig := parseConfigMapContent(configMap)
		for _, receiverName := range []string{"file_log", "file_log/selfmonitoring"} {
			operators := ReadFromMap(collectorConfig, []string{"receivers", receiverName, "operators"}).([]any)
			containerParser := operators[0].(map[string]any)
			Expect(containerParser["type"]).To(Equal("container"), receiverName)
			Expect(containerParser["max_log_size"]).To(Equal(expectedMaxLogSize), receiverName)
		}
	},
		// The queue gets 20% of the memory_limiter soft limit, max_log_size is 1/256 of the queue capacity.
		Entry("with the default memory limit (queue capacity 74 MiB)", "500Mi", nil, nil, 74*1024*1024/256),
		Entry("with the default queue capacity if the collector has no memory limit (64 MiB)", "", nil, nil, 256*1024),
		Entry("with a larger memory limit (queue capacity 174 MiB)", "1Gi", nil, nil, 174*1024*1024/256),
		Entry("with at most 1008 KiB for large memory limits (queue capacity 348 MiB)", "2Gi", nil, nil, 1008*1024),
		Entry("with the configured queue capacity", "500Mi", ptr.To(uint32(100)), nil, 100*1024*1024/256),
		Entry("with at least 100 KiB for small queue capacities", "500Mi", ptr.To(uint32(20)), nil, 100*1024),
		Entry("with the configured value above the derived limit", "500Mi", nil, ptr.To(uint64(1000000)), 1000000),
		Entry("with the configured value below the derived limit", "500Mi", nil, ptr.To(uint64(50000)), 50000),
		Entry("with at most 1008 KiB for the configured value", "500Mi", nil, ptr.To(uint64(1024*1024)), 1008*1024),
		Entry("with the derived limit if the configured value is 0", "500Mi", nil, ptr.To(uint64(0)), 74*1024*1024/256),
	)

	DescribeTable("should bound max_log_size of the file_log receivers", func(queueSizeBytes uint64, expected uint64) {
		Expect(fileLogMaxLogSizeBytes(nil, queueSizeBytes)).To(Equal(expected))
	},
		Entry("with the lower bound for an empty queue", uint64(0), uint64(100*1024)),
		Entry("with the lower bound up to a queue capacity of 25 MiB", uint64(25*1024*1024), uint64(100*1024)),
		Entry("with 1/256 of the queue capacity", uint64(64*1024*1024), uint64(256*1024)),
		Entry("with the upper bound from a queue capacity of 252 MiB", uint64(252*1024*1024), uint64(1008*1024)),
		Entry("with the upper bound for very large queues", uint64(10*1024*1024*1024), uint64(1008*1024)),
	)

	DescribeTable("should keep the queues of exporters to other backends than Dash0 draining", func(
		exportersUnderTest func() otlpExporters,
	) {
		exps := exportersUnderTest()
		allExporters := slices.Clone(exps.Default)
		for _, ns := range exps.AllNamespaceKeys() {
			allExporters = append(allExporters, exps.Namespaced[ns]...)
		}
		for _, cmTypeDef := range configMapTypeDefinitions {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         exps,
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			renderedExporters := ReadFromMap(parseConfigMapContent(configMap), []string{"exporters"}).(map[string]any)
			for _, exporter := range allExporters {
				description := fmt.Sprintf("%s: %s", cmTypeDef.cmType, exporter.Name)
				Expect(renderedExporters).To(HaveKey(exporter.Name), description)
				renderedExporter := renderedExporters[exporter.Name].(map[string]any)
				retryOnFailure := ReadFromMap(renderedExporter, []string{"retry_on_failure"})
				timeout := ReadFromMap(renderedExporter, []string{"timeout"})
				numConsumers := ReadFromMap(renderedExporter, []string{"sending_queue", "num_consumers"})
				if exporter.IsDash0() {
					Expect(retryOnFailure).To(BeNil(), description)
					Expect(timeout).To(BeNil(), description)
					Expect(numConsumers).To(BeNil(), description)
				} else {
					Expect(retryOnFailure).To(Equal(map[string]any{"enabled": false}), description)
					Expect(timeout).To(Equal("5s"), description)
					Expect(numConsumers).To(Equal(32), description)
				}
			}
		}
	},
		Entry("for default exporters", cmTestDash0GrpcAndHttpExporters),
		Entry("for namespaced exporters", cmTestNamespacedExportersWithBalancerName),
		Entry("for namespaced gRPC and HTTP exporters", cmTestMultipleNamespacedOtlpExporters),
	)

	It("should resend rejected batches from the file_log receivers instead of dropping them [DaemonSet]", func() {
		configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
			OperatorNamespace:           OperatorNamespace,
			NamePrefix:                  namePrefix,
			Exporters:                   cmTestSingleDefaultOtlpExporter(),
			PrometheusCrdSupportEnabled: true,
			SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
				SelfMonitoringEnabled: true,
			},
			KubernetesInfrastructureMetricsCollectionEnabled: true,
		}, monitoredNamespaces, monitoredNamespaces, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)
		Expect(err).ToNot(HaveOccurred())
		receivers := ReadFromMap(parseConfigMapContent(configMap), []string{"receivers"}).(map[string]any)
		for _, receiver := range []string{"file_log", "file_log/selfmonitoring"} {
			Expect(receivers).To(HaveKey(receiver))
			Expect(ReadFromMap(receivers[receiver].(map[string]any), []string{"retry_on_failure"})).
				To(Equal(map[string]any{"enabled": true}), receiver)
		}
	})

	It("should not use the batch processor in any collector", func() {
		for _, sceOnlyMode := range []bool{false, true} {
			config := &oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestMultipleNamespacedOtlpExporters(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				SendBatchSize:    ptr.To(uint32(4096)),
				SendBatchMaxSize: ptr.To(uint32(16384)),
				SignalControl: SignalControlConfig{
					Enabled:                true,
					SpamFilterEnabled:      true,
					SignalToMetricsEnabled: true,
					Endpoint:               "decision-maker.example.com:443",
					ApiEndpoint:            "https://control-plane-api.dash0.com",
					Dataset:                "default",
				},
				SignalControlSceOnlyMode: sceOnlyMode,
				EbpfProfilerEnabled:      true,
			}
			config.Images.SignalControlCollectorImage = "signal-control-collector:latest"
			configMaps := map[string]func() (*corev1.ConfigMap, error){
				"daemonset": func() (*corev1.ConfigMap, error) {
					return assembleDaemonSetCollectorConfigMapForTest(config, monitoredNamespaces, nil, nil, false)
				},
				"deployment": func() (*corev1.ConfigMap, error) {
					return assembleDeploymentCollectorConfigMapForTest(config, monitoredNamespaces, nil, nil, false)
				},
				"signal-control": func() (*corev1.ConfigMap, error) {
					return assembleSignalControlCollectorConfigMap(config, monitoredNamespaces, false)
				},
			}
			for name, assemble := range configMaps {
				desc := fmt.Sprintf("%s, SCE-only mode: %t", name, sceOnlyMode)
				configMap, err := assemble()
				Expect(err).ToNot(HaveOccurred(), desc)
				collectorConfig := parseConfigMapContent(configMap)
				Expect(ReadFromMap(collectorConfig, []string{"processors"})).ToNot(HaveKey("batch"), desc)
				pipelines := readPipelines(collectorConfig)
				Expect(pipelines).ToNot(BeEmpty(), desc)
				for pipelineName := range pipelines {
					Expect(readPipelineProcessors(pipelines, pipelineName)).
						ToNot(ContainElement("batch"), fmt.Sprintf("%s: %s", desc, pipelineName))
				}
			}
		}
	})

	Describe("the cluster and operator attributes", func() {
		const pseudoClusterUid = "d7d3d4f2-7f8f-4f0a-9f1a-2f0b9e1c4a55"
		const clusterNameStatementPrefix = `set(resource.attributes["k8s.cluster.name"], `
		const clusterNameStatementSuffix = `) where resource.attributes["k8s.cluster.name"] == nil`

		expectedStatementsWithoutClusterName := func(cmTypeDef configMapTypeDefinition) []any {
			return []any{
				`set(resource.attributes["k8s.cluster.uid"], "` + pseudoClusterUid +
					`") where resource.attributes["k8s.cluster.uid"] == nil`,
				`set(resource.attributes["dash0.operator.collector_managed_by"], "dash0-operator")`,
				`set(resource.attributes["dash0.operator.collector_role"], "` +
					strings.ToLower(string(cmTypeDef.cmType)) + `")`,
				`set(resource.attributes["dash0.operator.version"], "1.2.3")`,
				`set(resource.attributes["dash0.operator.uid"], "` + pseudoClusterUid + `")`,
			}
		}

		assembleCollectorConfig := func(cmTypeDef configMapTypeDefinition, clusterName string) map[string]any {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				PseudoClusterUid: pseudoClusterUid,
				ClusterName:      clusterName,
				Images:           util.Images{OperatorImage: "dash0-operator-controller:1.2.3"},
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
					Export:                *Dash0ExportWithEndpointAndToken(),
				},
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			return parseConfigMapContent(configMap)
		}

		DescribeTable("should add the cluster uid and the operator attributes, but not the cluster name if it has not "+
			"been set", func(cmTypeDef configMapTypeDefinition) {
			collectorConfig := assembleCollectorConfig(cmTypeDef, "")
			for _, statementsKey := range []string{"trace_statements", "metric_statements", "log_statements"} {
				Expect(readClusterAndOperatorAttributeStatements(collectorConfig, statementsKey)).
					To(Equal(expectedStatementsWithoutClusterName(cmTypeDef)), statementsKey)
			}
			Expect(readPipelineProcessors(readPipelines(collectorConfig), "metrics/common-processors")).
				To(ContainElement("transform/cluster_and_operator_attributes"))
		}, daemonSetAndDeployment)

		DescribeTable("should add k8s.cluster.name if the cluster name has been set", func(cmTypeDef configMapTypeDefinition) {
			collectorConfig := assembleCollectorConfig(cmTypeDef, "cluster-name")
			expectedStatements := append(
				[]any{clusterNameStatementPrefix + `"cluster-name"` + clusterNameStatementSuffix},
				expectedStatementsWithoutClusterName(cmTypeDef)...,
			)
			for _, statementsKey := range []string{"trace_statements", "metric_statements", "log_statements"} {
				Expect(readClusterAndOperatorAttributeStatements(collectorConfig, statementsKey)).
					To(Equal(expectedStatements), statementsKey)
			}
			Expect(readSelfMonitoringResourceAttribute(collectorConfig, "k8s.cluster.name")).To(Equal("cluster-name"))
		}, daemonSetAndDeployment)

		DescribeTable("should escape the cluster name", func(cmTypeDef configMapTypeDefinition) {
			clusterName := `a "b" \c 'd' $e ${f} #g: h` + "\n"
			collectorConfig := assembleCollectorConfig(cmTypeDef, clusterName)
			Expect(readClusterAndOperatorAttributeStatements(collectorConfig, "log_statements")[0]).To(Equal(
				clusterNameStatementPrefix + `"a \"b\" \\c 'd' $$e $${f} #g: h\n"` + clusterNameStatementSuffix))
			Expect(readSelfMonitoringResourceAttribute(collectorConfig, "k8s.cluster.name")).
				To(Equal(`a "b" \c 'd' $$e $${f} #g: h` + "\n"))

			resourceAttributes := executeClusterAndOperatorAttributeStatements(collectorConfig, map[string]string{})
			Expect(resourceAttributes["k8s.cluster.name"]).To(Equal(clusterName))
		}, daemonSetAndDeployment)

		DescribeTable("should keep k8s.cluster.name and k8s.cluster.uid if present, and overwrite the operator attributes",
			func(cmTypeDef configMapTypeDefinition) {
				collectorConfig := assembleCollectorConfig(cmTypeDef, "cluster-name")
				resourceAttributes := executeClusterAndOperatorAttributeStatements(collectorConfig, map[string]string{
					"k8s.cluster.name":                    "existing-cluster-name",
					"k8s.cluster.uid":                     "existing-cluster-uid",
					"dash0.operator.collector_managed_by": "someone-else",
					"dash0.operator.collector_role":       "something-else",
					"dash0.operator.version":              "0.0.1",
					"dash0.operator.uid":                  "existing-operator-uid",
				})
				Expect(resourceAttributes).To(Equal(map[string]any{
					"k8s.cluster.name":                    "existing-cluster-name",
					"k8s.cluster.uid":                     "existing-cluster-uid",
					"dash0.operator.collector_managed_by": "dash0-operator",
					"dash0.operator.collector_role":       strings.ToLower(string(cmTypeDef.cmType)),
					"dash0.operator.version":              "1.2.3",
					"dash0.operator.uid":                  pseudoClusterUid,
				}))
			}, daemonSetAndDeployment)

		Describe("on EKS", func() {
			eksStatements := []any{
				`set(resource.attributes["cloud.provider"], "aws") where resource.attributes["cloud.provider"] == nil`,
				`set(resource.attributes["cloud.platform"], "aws_eks") where resource.attributes["cloud.platform"] == nil`,
				`set(resource.attributes["cloud.region"], "us-west-2") where resource.attributes["cloud.region"] == nil`,
			}
			accountIdStatement :=
				`set(resource.attributes["cloud.account.id"], "123456789012") where resource.attributes["cloud.account.id"] == nil`

			assembleCollectorConfigOnEks := func(cmTypeDef configMapTypeDefinition, eks *cluster.EksCluster) map[string]any {
				configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: true,
					PseudoClusterUid: pseudoClusterUid,
					Eks:              eks,
					Images:           util.Images{OperatorImage: "dash0-operator-controller:1.2.3"},
					ProfilingEnabled: true,
				}, monitoredNamespaces, nil, nil, false)
				Expect(err).ToNot(HaveOccurred())
				return parseConfigMapContent(configMap)
			}

			It("should add the cloud attributes of the cluster [DaemonSet]", func() {
				collectorConfig := assembleCollectorConfigOnEks(
					cmTypeDefDaemonSet,
					&cluster.EksCluster{Region: "us-west-2", AccountId: "123456789012"},
				)
				expectedStatements := expectedStatementsWithoutClusterName(cmTypeDefDaemonSet)
				expectedStatements = slices.Concat(
					expectedStatements[:1], eksStatements, []any{accountIdStatement}, expectedStatements[1:],
				)
				for _, statementsKey := range []string{
					"trace_statements", "metric_statements", "log_statements", "profile_statements",
				} {
					Expect(readClusterAndOperatorAttributeStatements(collectorConfig, statementsKey)).
						To(Equal(expectedStatements), statementsKey)
				}
			})

			It("should not add cloud.account.id if the account ID is unknown [DaemonSet]", func() {
				collectorConfig := assembleCollectorConfigOnEks(cmTypeDefDaemonSet, &cluster.EksCluster{Region: "us-west-2"})
				expectedStatements := expectedStatementsWithoutClusterName(cmTypeDefDaemonSet)
				expectedStatements = slices.Concat(expectedStatements[:1], eksStatements, expectedStatements[1:])
				Expect(readClusterAndOperatorAttributeStatements(collectorConfig, "log_statements")).
					To(Equal(expectedStatements))
			})

			It("should add the cloud attributes of the cluster [Deployment]", func() {
				collectorConfig := assembleCollectorConfigOnEks(
					cmTypeDefDeployment,
					&cluster.EksCluster{Region: "us-west-2", AccountId: "123456789012"},
				)
				expectedStatements := expectedStatementsWithoutClusterName(cmTypeDefDeployment)
				expectedStatements = slices.Concat(
					expectedStatements[:1], eksStatements, []any{accountIdStatement}, expectedStatements[1:],
				)
				for _, statementsKey := range []string{"trace_statements", "metric_statements", "log_statements"} {
					Expect(readClusterAndOperatorAttributeStatements(collectorConfig, statementsKey)).
						To(Equal(expectedStatements), statementsKey)
				}
			})

			It("should not add cloud.account.id if the account ID is unknown [Deployment]", func() {
				collectorConfig := assembleCollectorConfigOnEks(cmTypeDefDeployment, &cluster.EksCluster{Region: "us-west-2"})
				expectedStatements := expectedStatementsWithoutClusterName(cmTypeDefDeployment)
				expectedStatements = slices.Concat(expectedStatements[:1], eksStatements, expectedStatements[1:])
				Expect(readClusterAndOperatorAttributeStatements(collectorConfig, "log_statements")).
					To(Equal(expectedStatements))
			})

			It("should add the cloud attributes after the resource detection [Deployment]", func() {
				collectorConfig := assembleCollectorConfigOnEks(cmTypeDefDeployment, &cluster.EksCluster{Region: "us-west-2"})
				pipelines := ReadFromMap(collectorConfig, []string{"service", "pipelines"}).(map[string]any)
				checked := 0
				for name, pipeline := range pipelines {
					processors, _ := pipeline.(map[string]any)["processors"].([]any)
					detection := slices.Index(processors, any("resource_detection"))
					if detection < 0 {
						continue
					}
					checked++
					Expect(slices.Index(processors, any("transform/cluster_and_operator_attributes"))).
						To(BeNumerically(">", detection), name)
				}
				Expect(checked).To(BeNumerically(">", 0))
			})

			It("should add the cloud attributes only where they are missing [DaemonSet]", func() {
				collectorConfig := assembleCollectorConfigOnEks(
					cmTypeDefDaemonSet,
					&cluster.EksCluster{Region: "us-west-2", AccountId: "123456789012"},
				)
				Expect(executeClusterAndOperatorAttributeStatements(collectorConfig, map[string]string{})).
					To(Equal(map[string]any{
						"cloud.provider":                      "aws",
						"cloud.platform":                      "aws_eks",
						"cloud.region":                        "us-west-2",
						"cloud.account.id":                    "123456789012",
						"k8s.cluster.uid":                     pseudoClusterUid,
						"dash0.operator.collector_managed_by": "dash0-operator",
						"dash0.operator.collector_role":       "daemonset",
						"dash0.operator.version":              "1.2.3",
						"dash0.operator.uid":                  pseudoClusterUid,
					}))

				resourceAttributes := executeClusterAndOperatorAttributeStatements(collectorConfig, map[string]string{
					"cloud.provider":   "aws",
					"cloud.platform":   "aws_eks",
					"cloud.region":     "us-west-2",
					"cloud.account.id": "210987654321",
				})
				Expect(resourceAttributes).To(HaveKeyWithValue("cloud.account.id", "210987654321"))
				Expect(resourceAttributes).To(HaveKeyWithValue("cloud.region", "us-west-2"))
			})

			It("should add the availability zone from the zone label of the node [DaemonSet]", func() {
				collectorConfig := assembleCollectorConfigOnEks(cmTypeDefDaemonSet, &cluster.EksCluster{Region: "us-west-2"})
				for _, processor := range []string{"k8s_attributes", "k8s_attributes/profiles"} {
					labels := ReadFromMap(collectorConfig, []string{"processors", processor, "extract", "labels"})
					Expect(labels).To(Equal([]any{
						map[string]any{
							"tag_name": "cloud.availability_zone",
							"key":      "topology.kubernetes.io/zone",
							"from":     "node",
						},
					}), processor)
					Expect(ReadFromMap(collectorConfig, []string{"processors", processor, "extract"})).
						ToNot(HaveKey("annotations"), processor)
				}
			})

			It("should not add the availability zone if the cluster is not an EKS cluster [DaemonSet]", func() {
				collectorConfig := assembleCollectorConfigOnEks(cmTypeDefDaemonSet, nil)
				for _, processor := range []string{"k8s_attributes", "k8s_attributes/profiles"} {
					Expect(ReadFromMap(collectorConfig, []string{"processors", processor, "extract"})).
						ToNot(HaveKey("labels"), processor)
				}
			})
		})

		Describe("on GKE", func() {
			gke := &cluster.GkeCluster{ProjectId: "my-project", Region: "europe-west1", Name: "my-gke-cluster"}
			clusterNameStatement :=
				`set(resource.attributes["k8s.cluster.name"], "my-gke-cluster") where resource.attributes["k8s.cluster.name"] == nil`
			gkeStatements := []any{
				clusterNameStatement,
				`set(resource.attributes["cloud.provider"], "gcp") where resource.attributes["cloud.provider"] == nil`,
				`set(resource.attributes["cloud.platform"], "gcp_kubernetes_engine") where resource.attributes["cloud.platform"] == nil`,
				`set(resource.attributes["cloud.account.id"], "my-project") where resource.attributes["cloud.account.id"] == nil`,
			}
			regionStatement :=
				`set(resource.attributes["cloud.region"], "europe-west1") where resource.attributes["cloud.region"] == nil`

			assembleCollectorConfigOnGke := func(
				cmTypeDef configMapTypeDefinition,
				gke *cluster.GkeCluster,
				clusterName string,
			) map[string]any {
				configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: true,
					PseudoClusterUid: pseudoClusterUid,
					ClusterName:      clusterName,
					Gke:              gke,
					Images:           util.Images{OperatorImage: "dash0-operator-controller:1.2.3"},
					ProfilingEnabled: true,
				}, monitoredNamespaces, nil, nil, false)
				Expect(err).ToNot(HaveOccurred())
				return parseConfigMapContent(configMap)
			}

			It("should add the cloud attributes and the name of the cluster [DaemonSet]", func() {
				collectorConfig := assembleCollectorConfigOnGke(cmTypeDefDaemonSet, gke, "")
				expectedStatements := expectedStatementsWithoutClusterName(cmTypeDefDaemonSet)
				expectedStatements = slices.Concat(
					expectedStatements[:1], gkeStatements, []any{regionStatement}, expectedStatements[1:],
				)
				for _, statementsKey := range []string{
					"trace_statements", "metric_statements", "log_statements", "profile_statements",
				} {
					Expect(readClusterAndOperatorAttributeStatements(collectorConfig, statementsKey)).
						To(Equal(expectedStatements), statementsKey)
				}
			})

			It("should not add cloud.region if the region is unknown [DaemonSet]", func() {
				collectorConfig := assembleCollectorConfigOnGke(
					cmTypeDefDaemonSet,
					&cluster.GkeCluster{ProjectId: "my-project", Name: "my-gke-cluster"},
					"",
				)
				expectedStatements := expectedStatementsWithoutClusterName(cmTypeDefDaemonSet)
				expectedStatements = slices.Concat(expectedStatements[:1], gkeStatements, expectedStatements[1:])
				Expect(readClusterAndOperatorAttributeStatements(collectorConfig, "log_statements")).
					To(Equal(expectedStatements))
			})

			It("should add the cloud attributes and the name of the cluster [Deployment]", func() {
				collectorConfig := assembleCollectorConfigOnGke(cmTypeDefDeployment, gke, "")
				expectedStatements := expectedStatementsWithoutClusterName(cmTypeDefDeployment)
				expectedStatements = slices.Concat(
					expectedStatements[:1], gkeStatements, []any{regionStatement}, expectedStatements[1:],
				)
				for _, statementsKey := range []string{"trace_statements", "metric_statements", "log_statements"} {
					Expect(readClusterAndOperatorAttributeStatements(collectorConfig, statementsKey)).
						To(Equal(expectedStatements), statementsKey)
				}
			})

			It("should not add cloud.region if the region is unknown [Deployment]", func() {
				collectorConfig := assembleCollectorConfigOnGke(
					cmTypeDefDeployment,
					&cluster.GkeCluster{ProjectId: "my-project", Name: "my-gke-cluster"},
					"",
				)
				expectedStatements := expectedStatementsWithoutClusterName(cmTypeDefDeployment)
				expectedStatements = slices.Concat(expectedStatements[:1], gkeStatements, expectedStatements[1:])
				Expect(readClusterAndOperatorAttributeStatements(collectorConfig, "log_statements")).
					To(Equal(expectedStatements))
			})

			It("should add the attributes only where they are missing [DaemonSet]", func() {
				collectorConfig := assembleCollectorConfigOnGke(cmTypeDefDaemonSet, gke, "")
				resourceAttributes := executeClusterAndOperatorAttributeStatements(collectorConfig, map[string]string{})
				Expect(resourceAttributes).To(HaveKeyWithValue("cloud.provider", "gcp"))
				Expect(resourceAttributes).To(HaveKeyWithValue("cloud.platform", "gcp_kubernetes_engine"))
				Expect(resourceAttributes).To(HaveKeyWithValue("cloud.account.id", "my-project"))
				Expect(resourceAttributes).To(HaveKeyWithValue("cloud.region", "europe-west1"))
				Expect(resourceAttributes).To(HaveKeyWithValue("k8s.cluster.name", "my-gke-cluster"))
				Expect(resourceAttributes).ToNot(HaveKey("cloud.availability_zone"))

				detectedAttributes := map[string]string{
					"cloud.provider":   "detected-provider",
					"cloud.platform":   "detected-platform",
					"cloud.account.id": "detected-project",
					"cloud.region":     "detected-region",
					"k8s.cluster.name": "detected-name",
				}
				resourceAttributes = executeClusterAndOperatorAttributeStatements(collectorConfig, detectedAttributes)
				for name, value := range detectedAttributes {
					Expect(resourceAttributes).To(HaveKeyWithValue(name, value))
				}
			})

			DescribeTable("should prefer the configured cluster name over the name of the GKE cluster",
				func(cmTypeDef configMapTypeDefinition) {
					collectorConfig := assembleCollectorConfigOnGke(cmTypeDef, gke, "configured-name")
					Expect(executeClusterAndOperatorAttributeStatements(collectorConfig, map[string]string{})).
						To(HaveKeyWithValue("k8s.cluster.name", "configured-name"))
				}, daemonSetAndDeployment)

			It("should add the availability zone and the host type from the labels of the node [DaemonSet]", func() {
				collectorConfig := assembleCollectorConfigOnGke(cmTypeDefDaemonSet, gke, "")
				for _, processor := range []string{"k8s_attributes", "k8s_attributes/profiles"} {
					Expect(ReadFromMap(collectorConfig, []string{"processors", processor, "extract", "labels"})).
						To(Equal([]any{
							map[string]any{
								"tag_name": "cloud.availability_zone",
								"key":      "topology.kubernetes.io/zone",
								"from":     "node",
							},
							map[string]any{
								"tag_name": "host.type",
								"key":      "node.kubernetes.io/instance-type",
								"from":     "node",
							},
						}), processor)
				}
				Expect(ReadFromMap(collectorConfig, []string{"processors", "resource_detection", "gcp"})).
					To(Equal(map[string]any{
						"resource_attributes": map[string]any{
							"cloud.availability_zone": map[string]any{"enabled": false},
							"host.type":               map[string]any{"enabled": false},
						},
					}))
			})

			It("should keep the defaults of the gcp detector if the cluster is not a GKE cluster [DaemonSet]", func() {
				collectorConfig := assembleCollectorConfigOnGke(cmTypeDefDaemonSet, nil, "")
				Expect(ReadFromMap(collectorConfig, []string{"processors", "resource_detection"})).ToNot(HaveKey("gcp"))
				for _, processor := range []string{"k8s_attributes", "k8s_attributes/profiles"} {
					Expect(ReadFromMap(collectorConfig, []string{"processors", processor, "extract"})).
						ToNot(HaveKey("labels"), processor)
				}
			})
		})

		It("should escape the cluster name for the internal telemetry resource of the SignalControl collector "+
			"[SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				ClusterName:       `a "b" \c 'd' $e ${f} #g: h`,
				SignalControl: SignalControlConfig{
					Enabled:     true,
					Endpoint:    "decision-maker.example.com:443",
					ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset:     "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
					Export:                *Dash0ExportWithEndpointAndToken(),
				},
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(readSelfMonitoringResourceAttribute(collectorConfig, "k8s.cluster.name")).
				To(Equal(`a "b" \c 'd' $$e $${f} #g: h`))
		})
	})

	Context("the resource_detection processor", func() {
		DescribeTable("should render fail_on_missing_metadata: false if SignalControl is disabled",
			func(cmTypeDef configMapTypeDefinition) {
				configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: true,
					SignalControl: SignalControlConfig{Enabled: false},
				}, monitoredNamespaces, nil, nil, false)

				Expect(err).ToNot(HaveOccurred())
				collectorConfig := parseConfigMapContent(configMap)
				resourceDetectionProcessor :=
					ReadFromMap(collectorConfig, []string{"processors", "resource_detection"})
				Expect(resourceDetectionProcessor).ToNot(BeNil())
				Expect(resourceDetectionProcessor).To(HaveKeyWithValue("fail_on_missing_metadata", false))
			}, daemonSetAndDeployment)

		DescribeTable("should also render fail_on_missing_metadata: false if SignalControl is enabled, since "+
			"SignalControl no longer changes which image these two collectors run",
			func(cmTypeDef configMapTypeDefinition) {
				configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: true,
					SignalControl: SignalControlConfig{
						Enabled:     true,
						Endpoint:    "decision-maker.example.com:443",
						ApiEndpoint: "https://control-plane-api.dash0.com",
						Dataset:     "default",
					},
				}, monitoredNamespaces, nil, nil, false)

				Expect(err).ToNot(HaveOccurred())
				collectorConfig := parseConfigMapContent(configMap)
				resourceDetectionProcessor :=
					ReadFromMap(collectorConfig, []string{"processors", "resource_detection"})
				Expect(resourceDetectionProcessor).ToNot(BeNil())
				Expect(resourceDetectionProcessor).To(HaveKeyWithValue("fail_on_missing_metadata", false))
			}, daemonSetAndDeployment)

		It("should not render the resource_detection processor at all for the SignalControl collector, since all "+
			"resource detection has already happened upstream", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:     true,
					Endpoint:    "decision-maker.example.com:443",
					ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset:     "default",
				},
			}, monitoredNamespaces, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).ToNot(HaveKey("resource_detection"))
			Expect(processors).ToNot(HaveKey("k8s_attributes"))
			Expect(processors).ToNot(HaveKey("transform/cluster_and_operator_attributes"))
		})
	})

	Describe("should enable/disable kubernetes infrastructure metrics collection and the host_metrics receiver", func() {
		It("should not render the kubelet_stats receiver and host_metrics if kubernetes infrastructure metrics collection is disabled", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: false,
				KubeletStatsReceiverConfig:                       util.KubeletStatsReceiverConfig{Enabled: false},
				UseHostMetricsReceiver:                           false,
			}, nil, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			kubeletStatsReceiver := ReadFromMap(collectorConfig, []string{"receivers", "kubelet_stats"})
			Expect(kubeletStatsReceiver).To(BeNil())
			hostMetricsReceiver := ReadFromMap(collectorConfig, []string{"receivers", "host_metrics"})
			Expect(hostMetricsReceiver).To(BeNil())

			pipelines := readPipelines(collectorConfig)
			metricsReceivers := readPipelineReceivers(pipelines, "metrics/otlp-to-forwarder")
			Expect(metricsReceivers).ToNot(BeNil())
			Expect(metricsReceivers).To(ContainElement("otlp"))
			Expect(metricsReceivers).ToNot(ContainElement("kubelet_stats"))
			Expect(metricsReceivers).ToNot(ContainElement("host_metrics"))
			defaultMetricsExporters := readPipelineExporters(pipelines, "metrics/otlp-to-forwarder")
			Expect(defaultMetricsExporters).To(ContainElement("forward/metrics-processors"))
		})

		type kubeletStatsReceiverConfigTestWanted struct {
			endpoint           string
			authType           string
			insecureSkipVerify bool
		}

		type kubeletStatsReceiverConfigTest struct {
			kubeletStatsReceiverConfig util.KubeletStatsReceiverConfig
			wanted                     kubeletStatsReceiverConfigTestWanted
		}

		DescribeTable("should render the kubelet_stats and host_metrics receiver if kubernetes infrastructure metrics collection is enabled",
			func(testConfig kubeletStatsReceiverConfigTest) {
				configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: true,
					KubeletStatsReceiverConfig:                       testConfig.kubeletStatsReceiverConfig,
					UseHostMetricsReceiver:                           true,
				}, nil, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)
				Expect(err).ToNot(HaveOccurred())
				collectorConfig := parseConfigMapContent(configMap)
				kubeletStatsReceiverRaw := ReadFromMap(collectorConfig, []string{"receivers", "kubelet_stats"})
				Expect(kubeletStatsReceiverRaw).ToNot(BeNil())
				kubeletStatsReceiver := kubeletStatsReceiverRaw.(map[string]any)
				endpoint := kubeletStatsReceiver["endpoint"]
				Expect(endpoint).To(Equal(testConfig.wanted.endpoint))
				authType := kubeletStatsReceiver["auth_type"]
				Expect(authType).To(Equal(testConfig.wanted.authType))
				insecureSkipVerifyPropertyValue, hasInsecureSkipVerifyProperty := kubeletStatsReceiver["insecure_skip_verify"]
				if testConfig.wanted.insecureSkipVerify {
					Expect(hasInsecureSkipVerifyProperty).To(BeTrue())
					Expect(insecureSkipVerifyPropertyValue).To(BeTrue())
				} else {
					Expect(hasInsecureSkipVerifyProperty).To(BeFalse())
				}

				hostMetricsReceiver := ReadFromMap(collectorConfig, []string{"receivers", "host_metrics"})
				Expect(hostMetricsReceiver).ToNot(BeNil())

				pipelines := readPipelines(collectorConfig)
				metricsReceivers := readPipelineReceivers(pipelines, "metrics/otlp-to-forwarder")
				Expect(metricsReceivers).ToNot(BeNil())
				Expect(metricsReceivers).To(ContainElement("otlp"))
				Expect(metricsReceivers).To(ContainElement("kubelet_stats"))
				Expect(metricsReceivers).To(ContainElement("host_metrics"))
				defaultMetricsExporters := readPipelineExporters(pipelines, "metrics/otlp-to-forwarder")
				Expect(defaultMetricsExporters).To(ContainElement("forward/metrics-processors"))
			},

			Entry("should use node name as endpoint", kubeletStatsReceiverConfigTest{
				kubeletStatsReceiverConfig: util.KubeletStatsReceiverConfig{
					Enabled:  true,
					Endpoint: "https://${env:K8S_NODE_NAME}:10250",
					AuthType: "serviceAccount",
				},
				wanted: kubeletStatsReceiverConfigTestWanted{
					endpoint: "https://${env:K8S_NODE_NAME}:10250",
					authType: "serviceAccount",
				},
			}),
			Entry("should use node IP as endpoint", kubeletStatsReceiverConfigTest{
				kubeletStatsReceiverConfig: util.KubeletStatsReceiverConfig{
					Enabled:  true,
					Endpoint: "https://${env:K8S_NODE_IP}:10250",
					AuthType: "serviceAccount",
				},
				wanted: kubeletStatsReceiverConfigTestWanted{
					endpoint: "https://${env:K8S_NODE_IP}:10250",
					authType: "serviceAccount",
				},
			}),
			Entry("should use read-only endpoint", kubeletStatsReceiverConfigTest{
				kubeletStatsReceiverConfig: util.KubeletStatsReceiverConfig{
					Enabled:  true,
					Endpoint: "http://${env:K8S_NODE_IP}:10255",
					AuthType: "none",
				},
				wanted: kubeletStatsReceiverConfigTestWanted{
					endpoint: "http://${env:K8S_NODE_IP}:10255",
					authType: "none",
				},
			}),
			Entry("should use node IP as endpoint with insecure_skip_verify", kubeletStatsReceiverConfigTest{
				kubeletStatsReceiverConfig: util.KubeletStatsReceiverConfig{
					Enabled:            true,
					Endpoint:           "https://${env:K8S_NODE_IP}:10250",
					AuthType:           "serviceAccount",
					InsecureSkipVerify: true,
				},
				wanted: kubeletStatsReceiverConfigTestWanted{
					endpoint:           "https://${env:K8S_NODE_IP}:10250",
					authType:           "serviceAccount",
					insecureSkipVerify: true,
				},
			}),
		)
	})

	type deploymentNameFromReplicasetTest struct {
		cmTypeDef                              configMapTypeDefinition
		k8sAttributesDisableReplicasetInformer bool
		profilingEnabled                       bool
		k8sAttributesProcessorName             string
	}

	DescribeTable("should enable/disable the replicaset informer", func(testConfig deploymentNameFromReplicasetTest) {
		configMap, err := testConfig.cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
			OperatorNamespace:                      OperatorNamespace,
			NamePrefix:                             namePrefix,
			Exporters:                              cmTestSingleDefaultOtlpExporter(),
			K8sAttributesDisableReplicasetInformer: testConfig.k8sAttributesDisableReplicasetInformer,
			ProfilingEnabled:                       testConfig.profilingEnabled,
		}, monitoredNamespaces, nil, nil, false)
		Expect(err).ToNot(HaveOccurred())
		collectorConfig := parseConfigMapContent(configMap)
		k8sAttributesProcessorRaw := ReadFromMap(collectorConfig, []string{"processors", testConfig.k8sAttributesProcessorName})
		Expect(k8sAttributesProcessorRaw).ToNot(BeNil())
		k8sAttributesProcessor := k8sAttributesProcessorRaw.(map[string]any)
		// No matter how k8sAttributesDisableReplicasetInformer is set, deployment_name_from_replicaset is no longer valid
		// and should never be set.
		deploymentNameFromReplicasetRaw := ReadFromMap(k8sAttributesProcessor, []string{"extract", "deployment_name_from_replicaset"})
		Expect(deploymentNameFromReplicasetRaw).To(BeNil())
		metadataListRaw := ReadFromMap(k8sAttributesProcessor, []string{"extract", "metadata"})
		Expect(metadataListRaw).ToNot(BeNil())
		metadataList := metadataListRaw.([]any)

		// The K8sAttributesDisableReplicasetInformer flag informs whether k8s.deployment.uid is extracted; this implicitly
		// makes the k8s_attributes processor start the replicaset informer.
		if testConfig.k8sAttributesDisableReplicasetInformer {
			Expect(metadataList).ToNot(ContainElement("k8s.deployment.uid"))
		} else {
			Expect(metadataList).To(ContainElement("k8s.deployment.uid"))
		}
	},
		Entry("daemonset/replicaset informer disabled/k8s_attributes", deploymentNameFromReplicasetTest{
			cmTypeDef:                              cmTypeDefDaemonSet,
			k8sAttributesDisableReplicasetInformer: true,
			k8sAttributesProcessorName:             "k8s_attributes",
		}),
		Entry("deployment/replicaset informer disabled/k8s_attributes", deploymentNameFromReplicasetTest{
			cmTypeDef:                              cmTypeDefDeployment,
			k8sAttributesDisableReplicasetInformer: true,
			k8sAttributesProcessorName:             "k8s_attributes",
		}),
		Entry("daemonset/replicaset informer enabled/k8s_attributes", deploymentNameFromReplicasetTest{
			cmTypeDef:                              cmTypeDefDaemonSet,
			k8sAttributesDisableReplicasetInformer: false,
			k8sAttributesProcessorName:             "k8s_attributes",
		}),
		Entry("deployment/replicaset informer enabled/k8s_attributes", deploymentNameFromReplicasetTest{
			cmTypeDef:                              cmTypeDefDeployment,
			k8sAttributesDisableReplicasetInformer: false,
			k8sAttributesProcessorName:             "k8s_attributes",
		}),

		// k8s_attributes/profiles is a separate configuration of the k8s_attributes, hence it gets its own dedicated tests
		Entry("daemonset/replicaset informer disabled/k8s_attributes/profiling", deploymentNameFromReplicasetTest{
			cmTypeDef:                              cmTypeDefDaemonSet,
			k8sAttributesDisableReplicasetInformer: true,
			profilingEnabled:                       true,
			k8sAttributesProcessorName:             "k8s_attributes/profiles",
		}),
		Entry("daemonset/replicaset informer enabled/k8s_attributes/profiling", deploymentNameFromReplicasetTest{
			cmTypeDef:                              cmTypeDefDaemonSet,
			k8sAttributesDisableReplicasetInformer: false,
			profilingEnabled:                       true,
			k8sAttributesProcessorName:             "k8s_attributes/profiles",
		}),
	)

	type jobInformerTest struct {
		cmTypeDef                       configMapTypeDefinition
		k8sAttributesDisableJobInformer bool
		profilingEnabled                bool
		k8sAttributesProcessorName      string
	}

	DescribeTable("should enable/disable the job informer", func(testConfig jobInformerTest) {
		configMap, err := testConfig.cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
			OperatorNamespace:               OperatorNamespace,
			NamePrefix:                      namePrefix,
			Exporters:                       cmTestSingleDefaultOtlpExporter(),
			K8sAttributesDisableJobInformer: testConfig.k8sAttributesDisableJobInformer,
			ProfilingEnabled:                testConfig.profilingEnabled,
		}, monitoredNamespaces, nil, nil, false)
		Expect(err).ToNot(HaveOccurred())
		collectorConfig := parseConfigMapContent(configMap)
		metadataListRaw := ReadFromMap(
			collectorConfig,
			[]string{"processors", testConfig.k8sAttributesProcessorName, "extract", "metadata"},
		)
		Expect(metadataListRaw).ToNot(BeNil())
		metadataList := metadataListRaw.([]any)

		// The K8sAttributesDisableJobInformer flag informs whether k8s.cronjob.uid is extracted; this implicitly makes
		// the k8s_attributes processor start the job informer. k8s.cronjob.name is derived from the job name if the job
		// informer is not running, so it is always extracted.
		Expect(metadataList).To(ContainElement("k8s.cronjob.name"))
		if testConfig.k8sAttributesDisableJobInformer {
			Expect(metadataList).ToNot(ContainElement("k8s.cronjob.uid"))
		} else {
			Expect(metadataList).To(ContainElement("k8s.cronjob.uid"))
		}
	},
		Entry("daemonset/job informer disabled/k8s_attributes", jobInformerTest{
			cmTypeDef:                       cmTypeDefDaemonSet,
			k8sAttributesDisableJobInformer: true,
			k8sAttributesProcessorName:      "k8s_attributes",
		}),
		Entry("deployment/job informer disabled/k8s_attributes", jobInformerTest{
			cmTypeDef:                       cmTypeDefDeployment,
			k8sAttributesDisableJobInformer: true,
			k8sAttributesProcessorName:      "k8s_attributes",
		}),
		Entry("daemonset/job informer enabled/k8s_attributes", jobInformerTest{
			cmTypeDef:                       cmTypeDefDaemonSet,
			k8sAttributesDisableJobInformer: false,
			k8sAttributesProcessorName:      "k8s_attributes",
		}),
		Entry("deployment/job informer enabled/k8s_attributes", jobInformerTest{
			cmTypeDef:                       cmTypeDefDeployment,
			k8sAttributesDisableJobInformer: false,
			k8sAttributesProcessorName:      "k8s_attributes",
		}),

		// k8s_attributes/profiles is a separate configuration of the k8s_attributes, hence it gets its own dedicated tests
		Entry("daemonset/job informer disabled/k8s_attributes/profiling", jobInformerTest{
			cmTypeDef:                       cmTypeDefDaemonSet,
			k8sAttributesDisableJobInformer: true,
			profilingEnabled:                true,
			k8sAttributesProcessorName:      "k8s_attributes/profiles",
		}),
		Entry("daemonset/job informer enabled/k8s_attributes/profiling", jobInformerTest{
			cmTypeDef:                       cmTypeDefDaemonSet,
			k8sAttributesDisableJobInformer: false,
			profilingEnabled:                true,
			k8sAttributesProcessorName:      "k8s_attributes/profiles",
		}),
	)

	type containerImageTagTest struct {
		cmTypeDef                  configMapTypeDefinition
		profilingEnabled           bool
		k8sAttributesProcessorName string
	}

	DescribeTable("should extract container.image.tag and container.image.tags", func(testConfig containerImageTagTest) {
		configMap, err := testConfig.cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         cmTestSingleDefaultOtlpExporter(),
			ProfilingEnabled:  testConfig.profilingEnabled,
		}, monitoredNamespaces, nil, nil, false)
		Expect(err).ToNot(HaveOccurred())
		collectorConfig := parseConfigMapContent(configMap)
		metadataListRaw := ReadFromMap(
			collectorConfig,
			[]string{"processors", testConfig.k8sAttributesProcessorName, "extract", "metadata"},
		)
		Expect(metadataListRaw).ToNot(BeNil())
		Expect(metadataListRaw.([]any)).To(ContainElements("container.image.tag", "container.image.tags"))
	},
		Entry("daemonset/k8s_attributes", containerImageTagTest{
			cmTypeDef:                  cmTypeDefDaemonSet,
			k8sAttributesProcessorName: "k8s_attributes",
		}),
		Entry("deployment/k8s_attributes", containerImageTagTest{
			cmTypeDef:                  cmTypeDefDeployment,
			k8sAttributesProcessorName: "k8s_attributes",
		}),
		Entry("daemonset/k8s_attributes/profiles", containerImageTagTest{
			cmTypeDef:                  cmTypeDefDaemonSet,
			profilingEnabled:           true,
			k8sAttributesProcessorName: "k8s_attributes/profiles",
		}),
	)

	Describe("should enable/disable wait_for_metadata", func() {
		DescribeTable("should configure the k8s_attributes processor to wait for metadata if enabled", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace:                   OperatorNamespace,
				NamePrefix:                          namePrefix,
				Exporters:                           cmTestSingleDefaultOtlpExporter(),
				K8sAttributesWaitForMetadata:        true,
				K8sAttributesWaitForMetadataTimeout: "30s",
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			k8sAttributesProcessorRaw := ReadFromMap(collectorConfig, []string{"processors", "k8s_attributes"})
			Expect(k8sAttributesProcessorRaw).ToNot(BeNil())
			k8sAttributesProcessor := k8sAttributesProcessorRaw.(map[string]any)
			waitForMetadataRaw := ReadFromMap(k8sAttributesProcessor, []string{"wait_for_metadata"})
			Expect(waitForMetadataRaw).ToNot(BeNil())
			Expect(waitForMetadataRaw.(bool)).To(BeTrue())
			waitForMetadataTimeoutRaw := ReadFromMap(k8sAttributesProcessor, []string{"wait_for_metadata_timeout"})
			Expect(waitForMetadataTimeoutRaw).ToNot(BeNil())
			Expect(waitForMetadataTimeoutRaw.(string)).To(Equal("30s"))
		}, daemonSetAndDeployment)

		DescribeTable("should not render wait_for_metadata in the k8s_attributes processor by default", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			k8sAttributesProcessorRaw := ReadFromMap(collectorConfig, []string{"processors", "k8s_attributes"})
			Expect(k8sAttributesProcessorRaw).ToNot(BeNil())
			k8sAttributesProcessor := k8sAttributesProcessorRaw.(map[string]any)
			Expect(ReadFromMap(k8sAttributesProcessor, []string{"wait_for_metadata"})).To(BeNil())
			Expect(ReadFromMap(k8sAttributesProcessor, []string{"wait_for_metadata_timeout"})).To(BeNil())
		}, daemonSetAndDeployment)
	})

	Describe("should enable/disable collecting labels and annotations", func() {
		DescribeTable("should not render the label/annotation collection snippet if disabled for namespaces and pods", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				CollectPodLabelsAndAnnotationsEnabled:            false,
				CollectNamespaceLabelsAndAnnotationsEnabled:      false,
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			k8sAttributesProcessorRaw := ReadFromMap(collectorConfig, []string{"processors", "k8s_attributes"})
			Expect(k8sAttributesProcessorRaw).ToNot(BeNil())
			k8sAttributesProcessor := k8sAttributesProcessorRaw.(map[string]any)
			labelsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "labels"})
			Expect(labelsSnippet).To(BeNil())
			annotationsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "annotations"})
			Expect(annotationsSnippet).To(BeNil())
		}, daemonSetAndDeployment)

		DescribeTable("should collect labels and annotation from namespaces and pods if both are enabled", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				CollectPodLabelsAndAnnotationsEnabled:            true,
				CollectNamespaceLabelsAndAnnotationsEnabled:      true,
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			k8sAttributesProcessorRaw := ReadFromMap(collectorConfig, []string{"processors", "k8s_attributes"})
			Expect(k8sAttributesProcessorRaw).ToNot(BeNil())
			k8sAttributesProcessor := k8sAttributesProcessorRaw.(map[string]any)
			labelsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "labels"})
			Expect(labelsSnippet).ToNot(BeNil())
			Expect(labelsSnippet).To(HaveLen(2))
			annotationsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "annotations"})
			Expect(annotationsSnippet).ToNot(BeNil())
			Expect(annotationsSnippet).To(HaveLen(2))
			namespaceLabelTag := ReadFromMap(labelsSnippet, []string{"0", "tag_name"})
			Expect(namespaceLabelTag).To(Equal("k8s.namespace.label.$$1"))
			podLabelTag := ReadFromMap(labelsSnippet, []string{"1", "tag_name"})
			Expect(podLabelTag).To(Equal("k8s.pod.label.$$1"))
			namespaceAnnotationTag := ReadFromMap(annotationsSnippet, []string{"0", "tag_name"})
			Expect(namespaceAnnotationTag).To(Equal("k8s.namespace.annotation.$$1"))
			podAnnotationTag := ReadFromMap(annotationsSnippet, []string{"1", "tag_name"})
			Expect(podAnnotationTag).To(Equal("k8s.pod.annotation.$$1"))
		}, daemonSetAndDeployment)

		DescribeTable("should collect only namespace labels/annotations when only namespace collection is enabled", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				CollectPodLabelsAndAnnotationsEnabled:            false,
				CollectNamespaceLabelsAndAnnotationsEnabled:      true,
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			k8sAttributesProcessorRaw := ReadFromMap(collectorConfig, []string{"processors", "k8s_attributes"})
			Expect(k8sAttributesProcessorRaw).ToNot(BeNil())
			k8sAttributesProcessor := k8sAttributesProcessorRaw.(map[string]any)
			labelsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "labels"})
			Expect(labelsSnippet).ToNot(BeNil())
			Expect(labelsSnippet).To(HaveLen(1))
			annotationsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "annotations"})
			Expect(annotationsSnippet).ToNot(BeNil())
			Expect(annotationsSnippet).To(HaveLen(1))
			namespaceLabelTag := ReadFromMap(labelsSnippet, []string{"0", "tag_name"})
			Expect(namespaceLabelTag).To(Equal("k8s.namespace.label.$$1"))
			namespaceAnnotationTag := ReadFromMap(annotationsSnippet, []string{"0", "tag_name"})
			Expect(namespaceAnnotationTag).To(Equal("k8s.namespace.annotation.$$1"))
		}, daemonSetAndDeployment)

		DescribeTable("should collect only pod labels/annotations when only pod collection is enabled", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				CollectPodLabelsAndAnnotationsEnabled:            true,
				CollectNamespaceLabelsAndAnnotationsEnabled:      false,
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			k8sAttributesProcessorRaw := ReadFromMap(collectorConfig, []string{"processors", "k8s_attributes"})
			Expect(k8sAttributesProcessorRaw).ToNot(BeNil())
			k8sAttributesProcessor := k8sAttributesProcessorRaw.(map[string]any)
			labelsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "labels"})
			Expect(labelsSnippet).ToNot(BeNil())
			Expect(labelsSnippet).To(HaveLen(1))
			annotationsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "annotations"})
			Expect(annotationsSnippet).ToNot(BeNil())
			Expect(annotationsSnippet).To(HaveLen(1))
			namespaceLabelTag := ReadFromMap(labelsSnippet, []string{"0", "tag_name"})
			Expect(namespaceLabelTag).To(Equal("k8s.pod.label.$$1"))
			namespaceAnnotationTag := ReadFromMap(annotationsSnippet, []string{"0", "tag_name"})
			Expect(namespaceAnnotationTag).To(Equal("k8s.pod.annotation.$$1"))
		}, daemonSetAndDeployment)

		DescribeTable("should collect only node labels/annotations when only node collection is enabled", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				CollectNodeLabelsAndAnnotationsEnabled:           true,
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			k8sAttributesProcessorRaw := ReadFromMap(collectorConfig, []string{"processors", "k8s_attributes"})
			Expect(k8sAttributesProcessorRaw).ToNot(BeNil())
			k8sAttributesProcessor := k8sAttributesProcessorRaw.(map[string]any)
			labelsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "labels"})
			Expect(labelsSnippet).ToNot(BeNil())
			Expect(labelsSnippet).To(HaveLen(1))
			annotationsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "annotations"})
			Expect(annotationsSnippet).ToNot(BeNil())
			Expect(annotationsSnippet).To(HaveLen(1))
			nodeLabelTag := ReadFromMap(labelsSnippet, []string{"0", "tag_name"})
			Expect(nodeLabelTag).To(Equal("k8s.node.label.$$1"))
			nodeAnnotationTag := ReadFromMap(annotationsSnippet, []string{"0", "tag_name"})
			Expect(nodeAnnotationTag).To(Equal("k8s.node.annotation.$$1"))
		}, daemonSetAndDeployment)

		DescribeTable("should collect labels and annotations from namespaces, nodes and pods if all are enabled", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				CollectPodLabelsAndAnnotationsEnabled:            true,
				CollectNamespaceLabelsAndAnnotationsEnabled:      true,
				CollectNodeLabelsAndAnnotationsEnabled:           true,
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			k8sAttributesProcessorRaw := ReadFromMap(collectorConfig, []string{"processors", "k8s_attributes"})
			Expect(k8sAttributesProcessorRaw).ToNot(BeNil())
			k8sAttributesProcessor := k8sAttributesProcessorRaw.(map[string]any)
			labelsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "labels"})
			Expect(labelsSnippet).ToNot(BeNil())
			Expect(labelsSnippet).To(HaveLen(3))
			annotationsSnippet := ReadFromMap(k8sAttributesProcessor, []string{"extract", "annotations"})
			Expect(annotationsSnippet).ToNot(BeNil())
			Expect(annotationsSnippet).To(HaveLen(3))
			Expect(ReadFromMap(labelsSnippet, []string{"0", "tag_name"})).To(Equal("k8s.namespace.label.$$1"))
			Expect(ReadFromMap(labelsSnippet, []string{"1", "tag_name"})).To(Equal("k8s.node.label.$$1"))
			Expect(ReadFromMap(labelsSnippet, []string{"2", "tag_name"})).To(Equal("k8s.pod.label.$$1"))
			Expect(ReadFromMap(annotationsSnippet, []string{"0", "tag_name"})).To(Equal("k8s.namespace.annotation.$$1"))
			Expect(ReadFromMap(annotationsSnippet, []string{"1", "tag_name"})).To(Equal("k8s.node.annotation.$$1"))
			Expect(ReadFromMap(annotationsSnippet, []string{"2", "tag_name"})).To(Equal("k8s.pod.annotation.$$1"))
		}, daemonSetAndDeployment)

		DescribeTable("should remove labels and annotations that are excluded from collection", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				CollectPodLabelsAndAnnotationsEnabled:            true,
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			for _, statementGroup := range []string{"trace_statements", "metric_statements", "log_statements"} {
				statementsRaw := ReadFromMap(
					collectorConfig,
					[]string{"processors", "transform/resources", statementGroup, "0", "statements"},
				)
				Expect(statementsRaw).ToNot(BeNil())
				statements := statementsRaw.([]any)
				// spot-check a few fully rendered statements to pin down the escaping
				Expect(statements).To(ContainElement(
					`delete_matching_keys(resource.attributes, ` +
						`"^k8s\\.(pod)\\.(label|annotation)\\.autoscaling\\.cast\\.ai/recommendation-applied-at$")`))
				Expect(statements).To(ContainElement(
					`delete_matching_keys(resource.attributes, ` +
						`"^k8s\\.(pod|namespace|node)\\.(label|annotation)\\.kubectl\\.kubernetes\\.io/last-applied-configuration$")`))
				Expect(statements).To(ContainElement(
					`delete_matching_keys(resource.attributes, ` +
						`"^k8s\\.(node)\\.(label|annotation)\\.karpenter\\.sh/nodepool-hash$")`))
				for _, pattern := range labelAndAnnotationExclusionPatterns() {
					Expect(statements).To(ContainElement(
						fmt.Sprintf(`delete_matching_keys(resource.attributes, "%s")`, pattern)))
				}
			}
		}, daemonSetAndDeployment)

		It("should render valid exclusion regexes that match exactly the excluded label/annotation attributes", func() {
			patterns := labelAndAnnotationExclusionPatterns()
			Expect(patterns).To(HaveLen(len(labelAndAnnotationKeysExcludedFromCollection)))
			for i, excludedKey := range labelAndAnnotationKeysExcludedFromCollection {
				// delete_matching_keys receives the pattern after OTTL string literal unescaping (`\\` becomes `\`).
				regex, err := regexp.Compile(strings.ReplaceAll(patterns[i], `\\`, `\`))
				Expect(err).ToNot(HaveOccurred())
				for _, entity := range excludedKey.entities {
					Expect(regex.MatchString(fmt.Sprintf("k8s.%s.label.%s", entity, excludedKey.key))).To(BeTrue())
					Expect(regex.MatchString(fmt.Sprintf("k8s.%s.annotation.%s", entity, excludedKey.key))).To(BeTrue())
				}
				// attributes the operator relies on for service attribute mapping must never match
				Expect(regex.MatchString("k8s.pod.label.app.kubernetes.io/name")).To(BeFalse())
				Expect(regex.MatchString("k8s.pod.annotation.prometheus.io/port")).To(BeFalse())
			}
		})
	})

	Describe("discard metrics from unmonitored namespaces", func() {

		type ottlFilterExpressionTestConfig struct {
			monitoredNamespaces             []string
			selfMonitoringEnabled           bool
			prometheusCrdSupportEnabled     bool
			operatorManagerDeploymentName   string
			signalControl                   SignalControlConfig
			syntheticsWorkerDeploymentNames []string
			expectedExpression              string
		}

		DescribeTable("should render the namespace filter ottl expression correctly", func(testConfig ottlFilterExpressionTestConfig) {
			colConfig := &oTelColConfig{
				OperatorNamespace:             OperatorNamespace,
				NamePrefix:                    namePrefix,
				OperatorManagerDeploymentName: testConfig.operatorManagerDeploymentName,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: testConfig.selfMonitoringEnabled,
				},
				PrometheusCrdSupportEnabled:     testConfig.prometheusCrdSupportEnabled,
				SignalControl:                   testConfig.signalControl,
				SyntheticsWorkerDeploymentNames: testConfig.syntheticsWorkerDeploymentNames,
			}
			expression := renderOttlNamespaceFilter(
				testConfig.monitoredNamespaces,
				colConfig,
			)
			Expect(expression).To(Equal(testConfig.expectedExpression))
		},
			Entry("with nil", ottlFilterExpressionTestConfig{
				monitoredNamespaces: nil,
				expectedExpression:  "resource.attributes[\"k8s.namespace.name\"] != nil\n",
			}),
			Entry("with an empty slice", ottlFilterExpressionTestConfig{
				monitoredNamespaces: []string{},
				expectedExpression:  "resource.attributes[\"k8s.namespace.name\"] != nil\n",
			}),
			Entry("with one namespace", ottlFilterExpressionTestConfig{
				monitoredNamespaces: []string{namespace1},
				expectedExpression: "resource.attributes[\"k8s.namespace.name\"] != nil\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-1\"\n",
			}),
			Entry("with two namespaces", ottlFilterExpressionTestConfig{
				monitoredNamespaces: []string{namespace1, namespace2},
				expectedExpression: "resource.attributes[\"k8s.namespace.name\"] != nil\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-1\"\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-2\"\n",
			}),
			Entry("with three namespaces", ottlFilterExpressionTestConfig{
				monitoredNamespaces: []string{namespace1, namespace2, namespace3},
				expectedExpression: "resource.attributes[\"k8s.namespace.name\"] != nil\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-1\"\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-2\"\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-3\"\n",
			}),
			Entry("with no namespaces, self-monitoring enabled, Prometheus CRD support disabled", ottlFilterExpressionTestConfig{
				monitoredNamespaces:           nil,
				selfMonitoringEnabled:         true,
				prometheusCrdSupportEnabled:   false,
				operatorManagerDeploymentName: OperatorManagerDeploymentName,
				expectedExpression: "(resource.attributes[\"k8s.deployment.name\"] != \"" + OperatorManagerDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.daemonset.name\"] != \"" + ExpectedDaemonSetName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          resource.attributes[\"k8s.namespace.name\"] != nil\n",
			}),
			Entry("with one namespace, self-monitoring enabled, Prometheus CRD support disabled", ottlFilterExpressionTestConfig{
				monitoredNamespaces:           []string{namespace1},
				selfMonitoringEnabled:         true,
				prometheusCrdSupportEnabled:   false,
				operatorManagerDeploymentName: OperatorManagerDeploymentName,
				expectedExpression: "(resource.attributes[\"k8s.deployment.name\"] != \"" + OperatorManagerDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.daemonset.name\"] != \"" + ExpectedDaemonSetName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          resource.attributes[\"k8s.namespace.name\"] != nil\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-1\"\n",
			}),
			Entry("with two namespaces, self-monitoring enabled, Prometheus CRD support disabled", ottlFilterExpressionTestConfig{
				monitoredNamespaces:           []string{namespace1, namespace2},
				selfMonitoringEnabled:         true,
				prometheusCrdSupportEnabled:   false,
				operatorManagerDeploymentName: OperatorManagerDeploymentName,
				expectedExpression: "(resource.attributes[\"k8s.deployment.name\"] != \"" + OperatorManagerDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.daemonset.name\"] != \"" + ExpectedDaemonSetName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          resource.attributes[\"k8s.namespace.name\"] != nil\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-1\"\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-2\"\n",
			}),
			Entry("with no namespaces, self-monitoring enabled, Prometheus CRD support enabled", ottlFilterExpressionTestConfig{
				monitoredNamespaces:           nil,
				selfMonitoringEnabled:         true,
				prometheusCrdSupportEnabled:   true,
				operatorManagerDeploymentName: OperatorManagerDeploymentName,
				expectedExpression: "(resource.attributes[\"k8s.deployment.name\"] != \"" + OperatorManagerDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.daemonset.name\"] != \"" + ExpectedDaemonSetName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedTargetAllocatorDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          resource.attributes[\"k8s.namespace.name\"] != nil\n",
			}),
			Entry("with one namespace, self-monitoring enabled, Prometheus CRD support enabled", ottlFilterExpressionTestConfig{
				monitoredNamespaces:           []string{namespace1},
				selfMonitoringEnabled:         true,
				prometheusCrdSupportEnabled:   true,
				operatorManagerDeploymentName: OperatorManagerDeploymentName,
				expectedExpression: "(resource.attributes[\"k8s.deployment.name\"] != \"" + OperatorManagerDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.daemonset.name\"] != \"" + ExpectedDaemonSetName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedTargetAllocatorDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          resource.attributes[\"k8s.namespace.name\"] != nil\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-1\"\n",
			}),
			Entry("with two namespaces, self-monitoring enabled, Prometheus CRD support enabled", ottlFilterExpressionTestConfig{
				monitoredNamespaces:           []string{namespace1, namespace2},
				selfMonitoringEnabled:         true,
				prometheusCrdSupportEnabled:   true,
				operatorManagerDeploymentName: OperatorManagerDeploymentName,
				expectedExpression: "(resource.attributes[\"k8s.deployment.name\"] != \"" + OperatorManagerDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.daemonset.name\"] != \"" + ExpectedDaemonSetName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedTargetAllocatorDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          resource.attributes[\"k8s.namespace.name\"] != nil\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-1\"\n" +
					"          and resource.attributes[\"k8s.namespace.name\"] != \"namespace-2\"\n",
			}),
			Entry("with no namespaces, self-monitoring enabled, SignalControl with Edge Proxy enabled", ottlFilterExpressionTestConfig{
				monitoredNamespaces:           nil,
				selfMonitoringEnabled:         true,
				prometheusCrdSupportEnabled:   false,
				operatorManagerDeploymentName: OperatorManagerDeploymentName,
				signalControl: SignalControlConfig{
					Enabled:          true,
					EdgeProxyEnabled: true,
					EdgeProxyName:    namePrefix + "-edge-proxy",
				},
				expectedExpression: "(resource.attributes[\"k8s.deployment.name\"] != \"" + OperatorManagerDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.daemonset.name\"] != \"" + ExpectedDaemonSetName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + namePrefix + "-edge-proxy\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          resource.attributes[\"k8s.namespace.name\"] != nil\n",
			}),
			Entry("SignalControl enabled but Edge Proxy disabled - no Edge Proxy exclusion", ottlFilterExpressionTestConfig{
				monitoredNamespaces:           nil,
				selfMonitoringEnabled:         true,
				prometheusCrdSupportEnabled:   false,
				operatorManagerDeploymentName: OperatorManagerDeploymentName,
				signalControl: SignalControlConfig{
					Enabled:          true,
					EdgeProxyEnabled: false,
					EdgeProxyName:    namePrefix + "-edge-proxy",
				},
				expectedExpression: "(resource.attributes[\"k8s.deployment.name\"] != \"" + OperatorManagerDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.daemonset.name\"] != \"" + ExpectedDaemonSetName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          resource.attributes[\"k8s.namespace.name\"] != nil\n",
			}),
			Entry("self-monitoring disabled - Edge Proxy exclusion not added even if Edge Proxy enabled", ottlFilterExpressionTestConfig{
				monitoredNamespaces:           nil,
				selfMonitoringEnabled:         false,
				prometheusCrdSupportEnabled:   false,
				operatorManagerDeploymentName: OperatorManagerDeploymentName,
				signalControl: SignalControlConfig{
					Enabled:          true,
					EdgeProxyEnabled: true,
					EdgeProxyName:    namePrefix + "-edge-proxy",
				},
				expectedExpression: "resource.attributes[\"k8s.namespace.name\"] != nil\n",
			}),
			Entry("with no namespaces, self-monitoring enabled, two synthetics-worker instances", ottlFilterExpressionTestConfig{
				monitoredNamespaces:           nil,
				selfMonitoringEnabled:         true,
				prometheusCrdSupportEnabled:   false,
				operatorManagerDeploymentName: OperatorManagerDeploymentName,
				syntheticsWorkerDeploymentNames: []string{
					namePrefix + "-synthetics-worker-location-a",
					namePrefix + "-synthetics-worker-location-b",
				},
				expectedExpression: "(resource.attributes[\"k8s.deployment.name\"] != \"" + OperatorManagerDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.daemonset.name\"] != \"" + ExpectedDaemonSetName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + ExpectedDeploymentName + "\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + namePrefix + "-synthetics-worker-location-a\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          (resource.attributes[\"k8s.deployment.name\"] != \"" + namePrefix + "-synthetics-worker-location-b\" or " +
					"resource.attributes[\"k8s.namespace.name\"] != \"" + OperatorNamespace + "\") and\n" +
					"          resource.attributes[\"k8s.namespace.name\"] != nil\n",
			}),
			Entry("self-monitoring disabled - synthetics-worker exclusions not added", ottlFilterExpressionTestConfig{
				monitoredNamespaces:           nil,
				selfMonitoringEnabled:         false,
				prometheusCrdSupportEnabled:   false,
				operatorManagerDeploymentName: OperatorManagerDeploymentName,
				syntheticsWorkerDeploymentNames: []string{
					namePrefix + "-synthetics-worker-location-a",
				},
				expectedExpression: "resource.attributes[\"k8s.namespace.name\"] != nil\n",
			}),
		)

		type ottlFilterEvaluationTestConfig struct {
			monitoredNamespaces             []string
			selfMonitoringEnabled           bool
			prometheusCrdSupportEnabled     bool
			operatorManagerDeploymentName   string
			signalControl                   SignalControlConfig
			syntheticsWorkerDeploymentNames []string
			resourceAttributes              map[string]string
			expectedToBeDropped             bool
		}

		DescribeTable("should let self-monitoring metrics pass through the OTTL namespace filter", func(testConfig ottlFilterEvaluationTestConfig) {
			colConfig := &oTelColConfig{
				OperatorNamespace:             OperatorNamespace,
				NamePrefix:                    namePrefix,
				OperatorManagerDeploymentName: testConfig.operatorManagerDeploymentName,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: testConfig.selfMonitoringEnabled,
				},
				PrometheusCrdSupportEnabled:     testConfig.prometheusCrdSupportEnabled,
				SignalControl:                   testConfig.signalControl,
				SyntheticsWorkerDeploymentNames: testConfig.syntheticsWorkerDeploymentNames,
			}
			expression := renderOttlNamespaceFilter(testConfig.monitoredNamespaces, colConfig)

			settings := component.TelemetrySettings{Logger: zap.NewNop()}
			parser, err := ottlmetric.NewParser(nil, settings)
			Expect(err).NotTo(HaveOccurred())
			conditions, err := parser.ParseConditions([]string{expression})
			Expect(err).NotTo(HaveOccurred())
			condSeq := ottlmetric.NewConditionSequence(conditions, settings)

			resourceMetrics := pmetric.NewResourceMetrics()
			for k, v := range testConfig.resourceAttributes {
				resourceMetrics.Resource().Attributes().PutStr(k, v)
			}
			scopeMetrics := resourceMetrics.ScopeMetrics().AppendEmpty()
			metric := scopeMetrics.Metrics().AppendEmpty()
			tCtx := ottlmetric.NewTransformContext(resourceMetrics, scopeMetrics, metric)
			defer tCtx.Close()

			result, err := condSeq.Eval(context.Background(), tCtx)
			Expect(err).NotTo(HaveOccurred())
			Expect(result).To(Equal(testConfig.expectedToBeDropped))
		},
			Entry("operator manager metrics are not dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.deployment.name": OperatorManagerDeploymentName,
						"k8s.namespace.name":  OperatorNamespace,
					},
					expectedToBeDropped: false,
				}),
			Entry("daemonset collector metrics are not dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.daemonset.name": ExpectedDaemonSetName,
						"k8s.namespace.name": OperatorNamespace,
					},
					expectedToBeDropped: false,
				}),
			Entry("deployment collector metrics are not dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.deployment.name": ExpectedDeploymentName,
						"k8s.namespace.name":  OperatorNamespace,
					},
					expectedToBeDropped: false,
				}),
			Entry("target allocator metrics are not dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   true,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.deployment.name": ExpectedTargetAllocatorDeploymentName,
						"k8s.namespace.name":  OperatorNamespace,
					},
					expectedToBeDropped: false,
				}),
			Entry("metrics from a random deployment in a monitored namespace are not dropped (self-monitoring enabled)",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.deployment.name": "some-deployment",
						"k8s.namespace.name":  namespace1,
					},
					expectedToBeDropped: false,
				}),
			Entry("metrics from a random deployment in a monitored namespace are not dropped (self-monitoring disabled)",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         false,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.deployment.name": "some-deployment",
						"k8s.namespace.name":  namespace1,
					},
					expectedToBeDropped: false,
				}),
			Entry("metrics from a random workload in a monitored namespace are not dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         false,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.namespace.name": namespace2,
					},
					expectedToBeDropped: false,
				}),
			Entry("metrics from a random deployment in an unmonitored namespace are dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.deployment.name": "some-deployment",
						"k8s.namespace.name":  "some-namespace",
					},
					expectedToBeDropped: true,
				}),
			Entry("metrics from a random daemonset in an unmonitored namespace are dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.daemonset.name": "some-daemonset",
						"k8s.namespace.name": "some-namespace",
					},
					expectedToBeDropped: true,
				}),
			Entry("metrics from a random deployment in the operator namespace are dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   true,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.deployment.name": "some-deployment",
						"k8s.namespace.name":  OperatorNamespace,
					},
					expectedToBeDropped: true,
				}),
			Entry("metrics from a random daemonset in the operator namespace are dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   true,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.daemonset.name": "some-daemonset",
						"k8s.namespace.name": OperatorNamespace,
					},
					expectedToBeDropped: true,
				}),
			Entry("metrics from a deployment with the same name as the operator manager in a different namespace are dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.deployment.name": OperatorManagerDeploymentName,
						"k8s.namespace.name":  "some-namespace",
					},
					expectedToBeDropped: true,
				}),
			Entry("metrics from a daemonset with the same name as the collector in a different namespace are dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.daemonset.name": ExpectedDaemonSetName,
						"k8s.namespace.name": "some-namespace",
					},
					expectedToBeDropped: true,
				}),
			Entry("metrics from a deployment with the same name as the collector in a different namespace are dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.deployment.name": ExpectedDeploymentName,
						"k8s.namespace.name":  "some-namespace",
					},
					expectedToBeDropped: true,
				}),
			Entry("metrics from a deployment with the same name as the target allocator in a different namespace are dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					resourceAttributes: map[string]string{
						"k8s.deployment.name": ExpectedTargetAllocatorDeploymentName,
						"k8s.namespace.name":  "some-namespace",
					},
					expectedToBeDropped: true,
				}),
			Entry("Edge Proxy metrics are not dropped when self-monitoring and SignalControl are enabled",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					signalControl: SignalControlConfig{
						Enabled:          true,
						EdgeProxyEnabled: true,
						EdgeProxyName:    namePrefix + "-edge-proxy",
					},
					resourceAttributes: map[string]string{
						"k8s.deployment.name": namePrefix + "-edge-proxy",
						"k8s.namespace.name":  OperatorNamespace,
					},
					expectedToBeDropped: false,
				}),
			Entry("Edge Proxy metrics in a different namespace are still dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					signalControl: SignalControlConfig{
						Enabled:          true,
						EdgeProxyEnabled: true,
						EdgeProxyName:    namePrefix + "-edge-proxy",
					},
					resourceAttributes: map[string]string{
						"k8s.deployment.name": namePrefix + "-edge-proxy",
						"k8s.namespace.name":  "some-namespace",
					},
					expectedToBeDropped: true,
				}),
			Entry("Edge Proxy metrics are dropped when Edge Proxy is disabled in SignalControl config",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					signalControl: SignalControlConfig{
						Enabled:          true,
						EdgeProxyEnabled: false,
						EdgeProxyName:    namePrefix + "-edge-proxy",
					},
					resourceAttributes: map[string]string{
						"k8s.deployment.name": namePrefix + "-edge-proxy",
						"k8s.namespace.name":  OperatorNamespace,
					},
					expectedToBeDropped: true,
				}),
			Entry("synthetics-worker metrics are not dropped when self-monitoring is enabled",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					syntheticsWorkerDeploymentNames: []string{
						namePrefix + "-synthetics-worker-location-a",
						namePrefix + "-synthetics-worker-location-b",
					},
					resourceAttributes: map[string]string{
						"k8s.deployment.name": namePrefix + "-synthetics-worker-location-b",
						"k8s.namespace.name":  OperatorNamespace,
					},
					expectedToBeDropped: false,
				}),
			Entry("synthetics-worker metrics in a different namespace are still dropped",
				ottlFilterEvaluationTestConfig{
					monitoredNamespaces:           []string{namespace1, namespace2},
					selfMonitoringEnabled:         true,
					prometheusCrdSupportEnabled:   false,
					operatorManagerDeploymentName: OperatorManagerDeploymentName,
					syntheticsWorkerDeploymentNames: []string{
						namePrefix + "-synthetics-worker-location-a",
					},
					resourceAttributes: map[string]string{
						"k8s.deployment.name": namePrefix + "-synthetics-worker-location-a",
						"k8s.namespace.name":  "some-namespace",
					},
					expectedToBeDropped: true,
				}),
		)

		DescribeTable("should render the namespace filter and add it to the metrics pipeline", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, nil, nil, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			filterProcessor := ReadFromMap(collectorConfig, []string{
				"processors",
				"filter/metrics/only_monitored_namespaces",
			})
			Expect(filterProcessor).ToNot(BeNil())
			filters := ReadFromMap(filterProcessor, []string{"metrics", "metric"})
			Expect(filters).To(HaveLen(1))
			filterString := filters.([]any)[0].(string)
			Expect(filterString).To(Equal(`resource.attributes["k8s.namespace.name"] != nil and resource.attributes["k8s.namespace.name"] != "namespace-1" and resource.attributes["k8s.namespace.name"] != "namespace-2"`))
			pipelines := readPipelines(collectorConfig)
			metricsProcessors := readPipelineProcessors(pipelines, "metrics/common-processors")
			Expect(metricsProcessors).ToNot(BeNil())
			Expect(metricsProcessors).To(ContainElement("filter/metrics/only_monitored_namespaces"))
		}, daemonSetAndDeployment)

		It("should render the namespace filter and add it to the profiles pipeline [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				ProfilingEnabled:  true,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			filterProcessor := ReadFromMap(collectorConfig, []string{
				"processors",
				"filter/profiles/only_monitored_namespaces",
			})
			Expect(filterProcessor).ToNot(BeNil())
			filters := ReadFromMap(filterProcessor, []string{"profiles", "profile"})
			Expect(filters).To(HaveLen(1))
			filterString := filters.([]any)[0].(string)
			Expect(filterString).To(Equal(`resource.attributes["k8s.namespace.name"] != nil and resource.attributes["k8s.namespace.name"] != "namespace-1" and resource.attributes["k8s.namespace.name"] != "namespace-2"`))
			pipelines := readPipelines(collectorConfig)
			profilesProcessors := readPipelineProcessors(pipelines, "profiles/common-processors")
			Expect(profilesProcessors).ToNot(BeNil())
			Expect(profilesProcessors).To(ContainElement("filter/profiles/only_monitored_namespaces"))
		})

		It("should not render the profiles namespace filter when profiling is disabled [DaemonSet]", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				ProfilingEnabled:  false,
			}, monitoredNamespaces, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			filterProcessor := ReadFromMap(collectorConfig, []string{
				"processors",
				"filter/profiles/only_monitored_namespaces",
			})
			Expect(filterProcessor).To(BeNil())
		})
	})

	Describe("prometheus scraping config", func() {
		var config = &oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         cmTestSingleDefaultOtlpExporter(),
		}

		It("should not render the prometheus scraping config if no namespace has scraping enabled", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(config, []string{}, []string{}, []string{}, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "prometheus"})).To(BeNil())

			pipelines := readPipelines(collectorConfig)
			Expect(pipelines["metrics/prometheus"]).To(BeNil())
		})

		It("should render the prometheus scraping config with all namespaces for which scraping is enabled", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(
				config,
				[]string{"namespace-1", "namespace-2", "namespace-3"},
				nil,
				[]string{"namespace-1", "namespace-2"},
				nil,
				nil,
				emptyTargetAllocatorMtlsConfig,
				false,
			)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "prometheus"})).ToNot(BeNil())
			for _, jobName := range []string{
				"dash0-kubernetes-pods-scrape-config",
				"dash0-kubernetes-pods-scrape-config-slow",
			} {
				verifyScrapeJobHasNamespaces(collectorConfig, jobName)
			}

			pipelines := readPipelines(collectorConfig)
			prometheusMetricsReceivers := readPipelineReceivers(pipelines, "metrics/prometheus-to-forwarder")
			Expect(prometheusMetricsReceivers).ToNot(BeNil())
			Expect(prometheusMetricsReceivers).To(ContainElement("prometheus"))
			prometheusMetricsProcessors := readPipelineProcessors(pipelines, "metrics/prometheus-to-forwarder")
			Expect(prometheusMetricsProcessors).ToNot(BeNil())
			Expect(prometheusMetricsProcessors).To(ContainElement("transform/metrics/prometheus_service_attributes"))
			prometheusMetricsExporters := readPipelineExporters(pipelines, "metrics/prometheus-to-forwarder")
			Expect(prometheusMetricsExporters).ToNot(BeNil())
			Expect(prometheusMetricsExporters).To(ContainElement("forward/metrics-processors"))
		})

		It("should render the target-allocator self-monitoring scrape job when self-monitoring and Prometheus CRD support are enabled", func() {
			taConfig := &oTelColConfig{
				OperatorNamespace:           OperatorNamespace,
				NamePrefix:                  namePrefix,
				Exporters:                   cmTestSingleDefaultOtlpExporter(),
				PrometheusCrdSupportEnabled: true,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
				},
			}
			configMap, err := assembleDaemonSetCollectorConfigMap(taConfig, []string{}, []string{}, []string{}, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "prometheus"})).ToNot(BeNil())

			// verify the ta scrape job exists with correct label selector and namespace targeting
			taJobNamespaceNames := ReadFromMap(collectorConfig, []string{
				"receivers", "prometheus", "config", "scrape_configs",
				"job_name=dash0-target-allocator-selfmonitoring",
				"kubernetes_sd_configs", "role=pod", "namespaces", "names",
			})
			Expect(taJobNamespaceNames).ToNot(BeNil())
			Expect(taJobNamespaceNames.([]interface{})).To(ContainElement(OperatorNamespace))

			taJobLabelSelector := ReadFromMap(collectorConfig, []string{
				"receivers", "prometheus", "config", "scrape_configs",
				"job_name=dash0-target-allocator-selfmonitoring",
				"kubernetes_sd_configs", "role=pod", "selectors", "0", "label",
			})
			Expect(taJobLabelSelector).To(Equal(
				"app.kubernetes.io/instance=dash0-operator,app.kubernetes.io/name=opentelemetry-target-allocator",
			))

			// verify the transform processor is defined
			Expect(ReadFromMap(collectorConfig, []string{
				"processors",
				"transform/metrics/prometheus_service_attributes",
			})).ToNot(BeNil())

			pipelines := readPipelines(collectorConfig)
			prometheusMetricsReceivers := readPipelineReceivers(pipelines, "metrics/prometheus-to-forwarder")
			Expect(prometheusMetricsReceivers).ToNot(BeNil())
			Expect(prometheusMetricsReceivers).To(ContainElement("prometheus"))
			prometheusMetricsProcessors := readPipelineProcessors(pipelines, "metrics/prometheus-to-forwarder")
			Expect(prometheusMetricsProcessors).ToNot(BeNil())
			Expect(prometheusMetricsProcessors).To(ContainElement("transform/metrics/prometheus_service_attributes"))
		})

		It("should render the target-allocator self-monitoring scrape job alongside namespace scrape jobs", func() {
			taConfig := &oTelColConfig{
				OperatorNamespace:           OperatorNamespace,
				NamePrefix:                  namePrefix,
				Exporters:                   cmTestSingleDefaultOtlpExporter(),
				PrometheusCrdSupportEnabled: true,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
				},
			}
			configMap, err := assembleDaemonSetCollectorConfigMap(
				taConfig,
				[]string{namespace1, namespace2},
				nil,
				[]string{namespace1, namespace2},
				nil,
				nil,
				emptyTargetAllocatorMtlsConfig,
				false,
			)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			scrapeConfigs := ReadFromMap(collectorConfig, []string{"receivers", "prometheus", "config", "scrape_configs"})
			Expect(scrapeConfigs).ToNot(BeNil())

			// verify the ta self-monitoring job is present
			taJob := ReadFromMap(scrapeConfigs, []string{"job_name=dash0-target-allocator-selfmonitoring"})
			Expect(taJob).ToNot(BeNil())

			// verify the regular namespace scrape jobs are also present
			for _, jobName := range []string{
				"dash0-kubernetes-pods-scrape-config",
				"dash0-kubernetes-pods-scrape-config-slow",
			} {
				verifyScrapeJobHasNamespaces(collectorConfig, jobName)
			}
		})

		It("should not render the target-allocator self-monitoring scrape job when self-monitoring is disabled", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(
				config,
				[]string{namespace1},
				nil,
				[]string{namespace1},
				nil,
				nil,
				emptyTargetAllocatorMtlsConfig,
				false,
			)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			scrapeConfigs := ReadFromMap(collectorConfig, []string{"receivers", "prometheus", "config", "scrape_configs"})
			Expect(scrapeConfigs).ToNot(BeNil())
			taJob := ReadFromMap(scrapeConfigs, []string{"job_name=dash0-target-allocator-selfmonitoring"})
			Expect(taJob).To(BeNil())
		})

		It("should not render the target-allocator self-monitoring scrape job when Prometheus CRD support is disabled", func() {
			taConfig := &oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
				},
			}
			configMap, err := assembleDaemonSetCollectorConfigMap(
				taConfig,
				[]string{namespace1},
				nil,
				[]string{namespace1},
				nil,
				nil,
				emptyTargetAllocatorMtlsConfig,
				false,
			)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			scrapeConfigs := ReadFromMap(collectorConfig, []string{"receivers", "prometheus", "config", "scrape_configs"})
			Expect(scrapeConfigs).ToNot(BeNil())
			taJob := ReadFromMap(scrapeConfigs, []string{"job_name=dash0-target-allocator-selfmonitoring"})
			Expect(taJob).To(BeNil())
		})

		It("should render the prometheus api_server config when development mode is enabled", func() {
			devConfig := &oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				DevelopmentMode:   true,
			}
			configMap, err := assembleDaemonSetCollectorConfigMap(
				devConfig,
				[]string{namespace1, namespace2},
				nil,
				[]string{namespace1},
				nil,
				nil,
				emptyTargetAllocatorMtlsConfig,
				false,
			)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "prometheus"})).ToNot(BeNil())
			apiServer := ReadFromMap(collectorConfig, []string{"receivers", "prometheus", "api_server"})
			Expect(apiServer).ToNot(BeNil())
			apiServerMap := apiServer.(map[string]any)
			Expect(apiServerMap["enabled"]).To(Equal(true))
			serverConfig := apiServerMap["server_config"]
			Expect(serverConfig).ToNot(BeNil())
			serverConfigMap := serverConfig.(map[string]any)
			Expect(serverConfigMap["endpoint"]).To(Equal("localhost:9191"))
		})

		It("should not render the prometheus api_server config when development mode is disabled", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(
				config,
				[]string{namespace1, namespace2},
				nil,
				[]string{namespace1},
				nil,
				nil,
				emptyTargetAllocatorMtlsConfig,
				false,
			)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "prometheus"})).ToNot(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "prometheus", "api_server"})).To(BeNil())
		})

		type prometheusServiceAttributesTestConfig struct {
			resourceAttributes         map[string]string
			dataPointAttributes        map[string]string
			expectedResourceAttributes map[string]any
		}

		DescribeTable("should derive the service attributes of scraped metrics", func(testConfig prometheusServiceAttributesTestConfig) {
			configMap, err := assembleDaemonSetCollectorConfigMap(
				config,
				[]string{namespace1},
				nil,
				[]string{namespace1},
				nil,
				nil,
				emptyTargetAllocatorMtlsConfig,
				false,
			)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			transformProcessor := ReadFromMap(collectorConfig, []string{
				"processors",
				"transform/metrics/prometheus_service_attributes",
			}).(map[string]any)
			Expect(transformProcessor["error_mode"]).To(Equal("ignore"))
			var statements []string
			for _, group := range transformProcessor["metric_statements"].([]any) {
				groupMap := group.(map[string]any)
				Expect(groupMap["context"]).To(Equal("datapoint"))
				for _, statement := range groupMap["statements"].([]any) {
					statements = append(statements, statement.(string))
				}
			}

			settings := component.TelemetrySettings{Logger: zap.NewNop()}
			parser, err := ottldatapoint.NewParser(ottlfuncs.StandardFuncs[*ottldatapoint.TransformContext](), settings)
			Expect(err).NotTo(HaveOccurred())
			parsedStatements, err := parser.ParseStatements(statements)
			Expect(err).NotTo(HaveOccurred())
			statementSeq := ottldatapoint.NewStatementSequence(
				parsedStatements,
				settings,
				ottldatapoint.WithStatementSequenceErrorMode(ottl.IgnoreError),
			)

			resourceMetrics := pmetric.NewResourceMetrics()
			for k, v := range testConfig.resourceAttributes {
				resourceMetrics.Resource().Attributes().PutStr(k, v)
			}
			scopeMetrics := resourceMetrics.ScopeMetrics().AppendEmpty()
			metric := scopeMetrics.Metrics().AppendEmpty()
			dataPoint := metric.SetEmptyGauge().DataPoints().AppendEmpty()
			for k, v := range testConfig.dataPointAttributes {
				dataPoint.Attributes().PutStr(k, v)
			}
			tCtx := ottldatapoint.NewTransformContext(resourceMetrics, scopeMetrics, metric, dataPoint)
			defer tCtx.Close()

			Expect(statementSeq.Execute(context.Background(), tCtx)).To(Succeed())
			Expect(resourceMetrics.Resource().Attributes().AsRaw()).To(Equal(testConfig.expectedResourceAttributes))
		},
			Entry("service attributes are derived from app.kubernetes.io labels if there is no target_info",
				prometheusServiceAttributesTestConfig{
					resourceAttributes: map[string]string{
						"service.name":        "dash0-kubernetes-pods-scrape-config",
						"service.instance.id": "10.1.2.3:8080",
					},
					dataPointAttributes: map[string]string{
						"app_kubernetes_io_name":    "my-app",
						"app_kubernetes_io_version": "1.2.3",
						"app_kubernetes_io_part_of": "my-system",
					},
					expectedResourceAttributes: map[string]any{
						"service.name":        "my-app",
						"service.version":     "1.2.3",
						"service.namespace":   "my-system",
						"service.instance.id": "10.1.2.3:8080",
					},
				}),
			Entry("service attributes are derived from app.kubernetes.io labels for the slow scrape job",
				prometheusServiceAttributesTestConfig{
					resourceAttributes: map[string]string{
						"service.name":        "dash0-kubernetes-pods-scrape-config-slow",
						"service.instance.id": "10.1.2.3:8080",
					},
					dataPointAttributes: map[string]string{
						"app_kubernetes_io_name": "my-app",
					},
					expectedResourceAttributes: map[string]any{
						"service.name":        "my-app",
						"service.instance.id": "10.1.2.3:8080",
					},
				}),
			Entry("the scrape job name is removed if there is neither target_info nor an app.kubernetes.io/name label",
				prometheusServiceAttributesTestConfig{
					resourceAttributes: map[string]string{
						"service.name":        "dash0-kubernetes-pods-scrape-config",
						"service.instance.id": "10.1.2.3:8080",
					},
					dataPointAttributes: map[string]string{
						"app": "my-app",
					},
					expectedResourceAttributes: map[string]any{},
				}),
			Entry("service_name from target_info takes precedence over app.kubernetes.io labels",
				prometheusServiceAttributesTestConfig{
					resourceAttributes: map[string]string{
						"service.name":        "dash0-kubernetes-pods-scrape-config",
						"service.instance.id": "10.1.2.3:8080",
						"service_name":        "from-target-info",
					},
					dataPointAttributes: map[string]string{
						"app_kubernetes_io_name": "my-app",
					},
					expectedResourceAttributes: map[string]any{
						"service.name":        "from-target-info",
						"service.instance.id": "10.1.2.3:8080",
						"service_name":        "from-target-info",
					},
				}),
			Entry("metrics from other scrape jobs are left untouched",
				prometheusServiceAttributesTestConfig{
					resourceAttributes: map[string]string{
						"service.name":        "serviceMonitor/namespace-1/service-monitor/0",
						"service.instance.id": "10.1.2.3:8080",
					},
					dataPointAttributes: map[string]string{
						"app_kubernetes_io_name": "my-app",
					},
					expectedResourceAttributes: map[string]any{
						"service.name":        "serviceMonitor/namespace-1/service-monitor/0",
						"service.instance.id": "10.1.2.3:8080",
					},
				}),
		)
	})

	Describe("log collection", func() {
		var config = &oTelColConfig{
			OperatorNamespace: OperatorNamespace,
			NamePrefix:        namePrefix,
			Exporters:         cmTestSingleDefaultOtlpExporter(),
		}

		It("should not render the file_log receiver if no namespace has log collection enabled", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(config, []string{}, []string{}, []string{}, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "file_log"})).To(BeNil())

			filelogServiceAttributeProcessor :=
				ReadFromMap(collectorConfig, []string{"processors", "transform/logs/filelog_service_attributes"})
			Expect(filelogServiceAttributeProcessor).To(BeNil())

			pipelines := readPipelines(collectorConfig)
			Expect(pipelines["logs/file_log"]).To(BeNil())
			logsCommonProcessorsPipelineProcessors := readPipelineProcessors(pipelines, "logs/common-processors")
			Expect(logsCommonProcessorsPipelineProcessors).ToNot(BeNil())
			Expect(logsCommonProcessorsPipelineProcessors).ToNot(ContainElement("transform/logs/filelog_service_attributes"))
		})

		It("should render the file_log config with all namespaces for which log collection is enabled", func() {
			configMap, err := assembleDaemonSetCollectorConfigMap(
				config,
				[]string{"namespace-1", "namespace-2", "namespace-3"},
				[]string{"namespace-1", "namespace-2"},
				nil,
				nil,
				nil,
				emptyTargetAllocatorMtlsConfig,
				false,
			)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			fileLogReceiverRaw := ReadFromMap(collectorConfig, []string{"receivers", "file_log"})
			Expect(fileLogReceiverRaw).ToNot(BeNil())
			fileLogReceiver := fileLogReceiverRaw.(map[string]any)
			filePatterns := fileLogReceiver["include"].([]any)
			Expect(filePatterns).To(HaveLen(2))
			Expect(filePatterns).To(ContainElement("/var/log/pods/namespace-1_*/*/*.log"))
			Expect(filePatterns).To(ContainElement("/var/log/pods/namespace-2_*/*/*.log"))
			Expect(fileLogReceiver["start_at"]).To(Equal("beginning"))

			filelogServiceAttributeProcessor :=
				ReadFromMap(collectorConfig, []string{"processors", "transform/logs/filelog_service_attributes"})
			Expect(filelogServiceAttributeProcessor).ToNot(BeNil())

			pipelines := readPipelines(collectorConfig)
			logsFilelogReceivers := readPipelineReceivers(pipelines, "logs/filelog-to-forwarder")
			Expect(logsFilelogReceivers).ToNot(BeNil())
			Expect(logsFilelogReceivers).To(ContainElement("file_log"))
			logsFilelogProcessors := readPipelineProcessors(pipelines, "logs/filelog-to-forwarder")
			Expect(logsFilelogProcessors).ToNot(BeNil())
			logsFilelogExporters := readPipelineExporters(pipelines, "logs/filelog-to-forwarder")
			Expect(logsFilelogExporters).ToNot(BeNil())
			Expect(logsFilelogExporters).To(ContainElement("forward/logs-processors"))

			LogsCommonProcessorsPipelineReceivers := readPipelineReceivers(pipelines, "logs/common-processors")
			Expect(LogsCommonProcessorsPipelineReceivers).ToNot(BeNil())
			Expect(LogsCommonProcessorsPipelineReceivers).To(ConsistOf("forward/logs-processors"))
			LogsCommonProcessorsPipelineProcessors := readPipelineProcessors(pipelines, "logs/common-processors")
			Expect(LogsCommonProcessorsPipelineProcessors).ToNot(BeNil())
			Expect(LogsCommonProcessorsPipelineProcessors).To(ContainElement("transform/logs/filelog_service_attributes"))
		})
	})

	DescribeTable("leader election of the cluster metrics collector replicas",
		func(replicas int32, expectLeaderElection bool) {
			configMap, err := assembleDeploymentCollectorConfigMap(
				&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: true,
					DeploymentCollectorReplicas:                      replicas,
				},
				[]string{"namespace"},
				[]string{"namespace"},
				[]string{"namespace"},
				nil,
				nil,
				false,
			)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			receivers := []string{"k8s_cluster", "k8s_events", "k8s_objects/default", "k8s_objects/highcardinality"}
			if !expectLeaderElection {
				Expect(ReadFromMap(collectorConfig, []string{"extensions", "k8s_leader_elector"})).To(BeNil())
				Expect(ReadFromMap(collectorConfig, []string{"service", "extensions"})).
					ToNot(ContainElement("k8s_leader_elector"))
				for _, receiver := range receivers {
					Expect(ReadFromMap(collectorConfig, []string{"receivers", receiver})).ToNot(BeNil())
					Expect(ReadFromMap(collectorConfig, []string{"receivers", receiver, "k8s_leader_elector"})).To(BeNil())
				}
				return
			}
			Expect(ReadFromMap(collectorConfig, []string{"extensions", "k8s_leader_elector"})).To(Equal(map[string]any{
				"auth_type":       "serviceAccount",
				"lease_name":      ExpectedDeploymentCollectorLeaseName,
				"lease_namespace": OperatorNamespace,
			}))
			Expect(ReadFromMap(collectorConfig, []string{"service", "extensions"})).To(ContainElement("k8s_leader_elector"))
			for _, receiver := range receivers {
				Expect(ReadFromMap(collectorConfig, []string{"receivers", receiver, "k8s_leader_elector"})).
					To(Equal("k8s_leader_elector"), "receiver %s does not use the leader elector", receiver)
			}
		},
		Entry("not used with the default number of replicas", int32(0), false),
		Entry("not used with one replica", int32(1), false),
		Entry("used with two replicas", int32(2), true),
	)

	Describe("Kubernetes infrastructure metrics collection", func() {
		It("should not render the k8s_cluster receiver and the associated pipeline if Kubernetes infrastructure metrics collection is disabled", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(
				&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: false,
				},
				[]string{
					"namespace",
				},
				[]string{
					"namespace",
				},
				nil,
				nil,
				nil,
				false,
			)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "k8s_cluster"})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{
				"processors",
				"filter/metrics/only_monitored_namespaces",
			})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{
				"processors",
				"filter/drop-replicaset-metrics-zero-value",
			})).To(BeNil())
			pipelines := readPipelines(collectorConfig)
			Expect(pipelines["metrics/common-processors"]).To(BeNil())
		})

		It("should not render the resource_detection processor if neither cluster metrics nor event collection is enabled", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(
				&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: false,
				},
				[]string{"namespace"},
				[]string{},
				nil,
				nil,
				nil,
				false,
			)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"processors", "resource_detection"})).To(BeNil())
		})

		DescribeTable("should render the k8s_cluster receiver and the associated pipeline if Kubernetes infrastructure metrics collection is enabled",
			func(k8sEventCollectionEnabledForAtLeastOneNamespace bool) {
				var namespacesWithEventCollection []string
				if k8sEventCollectionEnabledForAtLeastOneNamespace {
					namespacesWithEventCollection = []string{"namespace-1"}
				}
				configMap, err := assembleDeploymentCollectorConfigMap(
					&oTelColConfig{
						OperatorNamespace: OperatorNamespace,
						NamePrefix:        namePrefix,
						Exporters:         cmTestSingleDefaultOtlpExporter(),
						KubernetesInfrastructureMetricsCollectionEnabled: true,
					},
					[]string{"namespace-1"},
					namespacesWithEventCollection,
					nil,
					nil,
					nil,
					false,
				)
				Expect(err).ToNot(HaveOccurred())
				collectorConfig := parseConfigMapContent(configMap)
				Expect(ReadFromMap(collectorConfig, []string{"receivers", "k8s_cluster"})).ToNot(BeNil())
				Expect(ReadFromMap(collectorConfig, []string{
					"processors",
					"filter/metrics/only_monitored_namespaces",
				})).ToNot(BeNil())
				Expect(ReadFromMap(collectorConfig, []string{
					"processors",
					"filter/drop-replicaset-metrics-zero-value",
				})).ToNot(BeNil())
				Expect(ReadFromMap(collectorConfig, []string{"processors", "resource_detection"})).ToNot(BeNil())
				pipelines := readPipelines(collectorConfig)
				Expect(pipelines["metrics/common-processors"]).NotTo(BeNil())
				Expect(readPipelineProcessors(pipelines, "metrics/common-processors")).
					To(ContainElement("resource_detection"))
			},
			Entry("without K8s event collection", false),
			Entry("together with K8s event collection", true),
		)
	})

	Describe("event collection", func() {
		It("should not render the k8s_event receiver if no namespace has event collection enabled", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(
				&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: true,
				},
				[]string{},
				[]string{},
				nil,
				nil,
				nil,
				false,
			)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "k8s_events"})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{"processors", "transform/k8s_events"})).To(BeNil())
			pipelines := readPipelines(collectorConfig)
			Expect(pipelines["logs/k8sevents"]).To(BeNil())
		})

		DescribeTable("should render the k8s_events receiver with all namespaces for which event collection is enabled",
			func(kubernetesInfrastructureMetricsCollectionEnabled bool) {
				configMap, err := assembleDeploymentCollectorConfigMap(
					&oTelColConfig{
						OperatorNamespace: OperatorNamespace,
						NamePrefix:        namePrefix,
						Exporters:         cmTestSingleDefaultOtlpExporter(),
						KubernetesInfrastructureMetricsCollectionEnabled: kubernetesInfrastructureMetricsCollectionEnabled,
					},
					[]string{"namespace-1", "namespace-2", "namespace-3"},
					[]string{"namespace-1", "namespace-2"},
					nil,
					nil,
					nil,
					false,
				)
				Expect(err).ToNot(HaveOccurred())
				collectorConfig := parseConfigMapContent(configMap)
				k8sEventsReceiverRaw := ReadFromMap(collectorConfig, []string{"receivers", "k8s_events"})
				Expect(k8sEventsReceiverRaw).ToNot(BeNil())
				k8sEventsReceiver := k8sEventsReceiverRaw.(map[string]any)
				namespaces := k8sEventsReceiver["namespaces"].([]any)
				Expect(namespaces).To(HaveLen(2))
				Expect(namespaces).To(ContainElement("namespace-1"))
				Expect(namespaces).To(ContainElement("namespace-2"))

				Expect(ReadFromMap(collectorConfig, []string{"processors", "transform/k8s_events"})).ToNot(BeNil())
				Expect(ReadFromMap(collectorConfig, []string{"processors", "resource_detection"})).ToNot(BeNil())

				pipelines := readPipelines(collectorConfig)
				Expect(pipelines["logs/k8sevents"]).NotTo(BeNil())
				Expect(readPipelineProcessors(pipelines, "logs/k8sevents")).
					To(ContainElement("resource_detection"))
			},
			Entry("without Kubernetes infra metrics collection", false),
			Entry("together with Kubernetes infra metrics collection", true),
		)

		type eventFilterTransformTestConfig struct {
			filters                     []NamespacedFilter
			transforms                  []NamespacedTransform
			globalFilter                *dash0common.Filter
			globalTransform             *dash0common.NormalizedTransformSpec
			expectedFilterConditions    []any
			expectedTransformConditions []any
		}

		DescribeTable("should apply custom log filters and transforms to Kubernetes events",
			func(testConfig eventFilterTransformTestConfig) {
				configMap, err := assembleDeploymentCollectorConfigMap(
					&oTelColConfig{
						OperatorNamespace:         OperatorNamespace,
						NamePrefix:                namePrefix,
						Exporters:                 cmTestSingleDefaultOtlpExporter(),
						GlobalFilter:              testConfig.globalFilter,
						GlobalNormalizedTransform: testConfig.globalTransform,
					},
					monitoredNamespaces,
					monitoredNamespaces,
					nil,
					testConfig.filters,
					testConfig.transforms,
					false,
				)
				Expect(err).ToNot(HaveOccurred())
				collectorConfig := parseConfigMapContent(configMap)

				filterProcessorRaw := ReadFromMap(collectorConfig, []string{"processors", "filter/logs/custom_telemetry_filter"})
				Expect(filterProcessorRaw).ToNot(BeNil())
				Expect(ReadFromMap(filterProcessorRaw, []string{"logs", "log_record"})).
					To(Equal(testConfig.expectedFilterConditions))

				transformProcessorRaw :=
					ReadFromMap(collectorConfig, []string{"processors", "transform/logs/custom_telemetry_transform"})
				Expect(transformProcessorRaw).ToNot(BeNil())
				groupsRaw := ReadFromMap(transformProcessorRaw, []string{"log_statements"})
				Expect(groupsRaw).To(HaveLen(1))
				group := groupsRaw.([]any)[0]
				Expect(ReadFromMap(group, []string{"statements"})).To(Equal([]any{"log statement"}))
				if testConfig.expectedTransformConditions == nil {
					Expect(ReadFromMap(group, []string{"conditions"})).To(BeNil())
				} else {
					Expect(ReadFromMap(group, []string{"conditions"})).To(Equal(testConfig.expectedTransformConditions))
				}

				pipelines := readPipelines(collectorConfig)
				Expect(readPipelineProcessors(pipelines, "logs/k8sevents")).To(Equal([]any{
					"memory_limiter",
					"resource_detection",
					"transform/k8s_events",
					"k8s_attributes",
					"transform/cluster_and_operator_attributes",
					"filter/logs/custom_telemetry_filter",
					"transform/logs/custom_telemetry_transform",
					"transform/resources",
				}))
			},
			Entry("namespaced filters and transforms", eventFilterTransformTestConfig{
				filters: []NamespacedFilter{
					{
						Namespace: namespace1,
						Filter: dash0common.Filter{
							Logs: &dash0common.LogFilter{
								LogRecordFilter: []string{"log record condition"},
							},
						},
					},
				},
				transforms: []NamespacedTransform{
					{
						Namespace: namespace1,
						Transform: dash0common.NormalizedTransformSpec{
							Logs: []dash0common.NormalizedTransformGroup{
								{Statements: []string{"log statement"}},
							},
						},
					},
				},
				expectedFilterConditions: []any{
					`resource.attributes["k8s.namespace.name"] == "namespace-1" and (log record condition)`,
				},
				expectedTransformConditions: []any{
					`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
				},
			}),
			Entry("cluster-wide filters and transforms", eventFilterTransformTestConfig{
				globalFilter: &dash0common.Filter{
					Logs: &dash0common.LogFilter{
						LogRecordFilter: []string{"global log record condition"},
					},
				},
				globalTransform: &dash0common.NormalizedTransformSpec{
					Logs: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"log statement"}},
					},
				},
				expectedFilterConditions: []any{"global log record condition"},
			}),
		)

		It("should not render custom log filters and transforms if no namespace has event collection enabled", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(
				&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: true,
				},
				monitoredNamespaces,
				nil,
				nil,
				[]NamespacedFilter{
					{
						Namespace: namespace1,
						Filter: dash0common.Filter{
							Logs: &dash0common.LogFilter{
								LogRecordFilter: []string{"log record condition"},
							},
						},
					},
				},
				[]NamespacedTransform{
					{
						Namespace: namespace1,
						Transform: dash0common.NormalizedTransformSpec{
							Logs: []dash0common.NormalizedTransformGroup{
								{Statements: []string{"log statement"}},
							},
						},
					},
				},
				false,
			)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"processors", "filter/logs/custom_telemetry_filter"})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{"processors", "transform/logs/custom_telemetry_transform"})).
				To(BeNil())
			verifyProcessorDoesNotAppearInAnyPipeline(collectorConfig, "filter/logs/custom_telemetry_filter")
			verifyProcessorDoesNotAppearInAnyPipeline(collectorConfig, "transform/logs/custom_telemetry_transform")
		})
	})

	Describe("Kubernetes object collection", func() {
		It("should not render the k8s_objects receivers if no namespace has Kubernetes object collection enabled", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(
				&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
				},
				[]string{"namespace-1"},
				[]string{"namespace-1"},
				nil,
				nil,
				nil,
				false,
			)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "k8s_objects/default"})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "k8s_objects/highcardinality"})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{"processors", "transform/k8s_objects"})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{"processors", "redaction/k8s_objects"})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{"processors", "log_dedup/k8s_objects"})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{"processors", "transform/k8s_objects_size_limit"})).To(BeNil())
			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineReceivers(pipelines, "logs/k8sevents")).To(ConsistOf("k8s_events"))
		})

		DescribeTable("should render both k8s_objects receiver instances for all namespaces with Kubernetes object collection enabled",
			func(eventCollectionEnabled bool) {
				var namespacesWithEventCollection []string
				if eventCollectionEnabled {
					namespacesWithEventCollection = []string{"namespace-1"}
				}
				configMap, err := assembleDeploymentCollectorConfigMap(
					&oTelColConfig{
						OperatorNamespace:           OperatorNamespace,
						NamePrefix:                  namePrefix,
						Exporters:                   cmTestSingleDefaultOtlpExporter(),
						CollectClusterScopedObjects: true,
					},
					[]string{"namespace-1", "namespace-2", "namespace-3"},
					namespacesWithEventCollection,
					[]string{"namespace-1", "namespace-2"},
					nil,
					nil,
					false,
				)
				Expect(err).ToNot(HaveOccurred())
				collectorConfig := parseConfigMapContent(configMap)

				defaultInstanceRaw := ReadFromMap(collectorConfig, []string{"receivers", "k8s_objects/default"})
				Expect(defaultInstanceRaw).ToNot(BeNil())
				defaultInstance := defaultInstanceRaw.(map[string]any)
				Expect(defaultInstance["include_initial_state"]).To(BeTrue())
				Expect(k8sObjectsReceiverObjectNames(defaultInstance)).To(Equal([]any{
					"deployments",
					"statefulsets",
					"daemonsets",
					"services",
					"ingresses",
					"networkpolicies",
					"persistentvolumeclaims",
					"serviceaccounts",
					"configmaps",
					"nodes",
					"persistentvolumes",
				}))
				for _, object := range defaultInstance["objects"].([]any) {
					objectMap := object.(map[string]any)
					Expect(objectMap["mode"]).To(Equal("watch"))
					switch objectMap["name"] {
					case "nodes", "persistentvolumes":
						Expect(objectMap).ToNot(HaveKey("namespaces"))
					default:
						Expect(objectMap["namespaces"]).To(Equal([]any{"namespace-1", "namespace-2"}))
					}
					switch objectMap["name"] {
					case "ingresses", "networkpolicies":
						Expect(objectMap["group"]).To(Equal("networking.k8s.io"))
					case "configmaps":
						Expect(objectMap["exclude_watch_type"]).To(Equal([]any{"MODIFIED"}))
					default:
						Expect(objectMap).ToNot(HaveKey("group"))
						Expect(objectMap).ToNot(HaveKey("exclude_watch_type"))
					}
				}

				highCardinalityInstanceRaw :=
					ReadFromMap(collectorConfig, []string{"receivers", "k8s_objects/highcardinality"})
				Expect(highCardinalityInstanceRaw).ToNot(BeNil())
				highCardinalityInstance := highCardinalityInstanceRaw.(map[string]any)
				Expect(highCardinalityInstance["include_initial_state"]).To(BeFalse())
				Expect(k8sObjectsReceiverObjectNames(highCardinalityInstance)).To(Equal([]any{"pods", "replicasets"}))
				for _, object := range highCardinalityInstance["objects"].([]any) {
					objectMap := object.(map[string]any)
					Expect(objectMap["mode"]).To(Equal("watch"))
					Expect(objectMap["namespaces"]).To(Equal([]any{"namespace-1", "namespace-2"}))
				}

				Expect(ReadFromMap(collectorConfig, []string{"processors", "resource_detection"})).ToNot(BeNil())

				transformRaw := ReadFromMap(collectorConfig, []string{"processors", "transform/k8s_objects"})
				Expect(transformRaw).ToNot(BeNil())
				transformStatementGroup :=
					transformRaw.(map[string]any)["log_statements"].([]any)[0].(map[string]any)
				Expect(transformStatementGroup["conditions"]).To(
					Equal([]any{`IsMap(log.body) and log.body["object"] != nil`}))
				Expect(transformStatementGroup["statements"]).To(ContainElement(
					`set(log.attributes["k8s.object.resource_version"], ` +
						`log.body["object"]["metadata"]["resourceVersion"]) ` +
						`where log.body["object"]["metadata"]["resourceVersion"] != nil`,
				))

				redactionRaw := ReadFromMap(collectorConfig, []string{"processors", "redaction/k8s_objects"})
				Expect(redactionRaw).ToNot(BeNil())
				redaction := redactionRaw.(map[string]any)
				Expect(redaction["allow_all_keys"]).To(BeTrue())
				Expect(redaction["blocked_key_patterns"]).To(Equal([]any{"^value$"}))

				logDedupRaw := ReadFromMap(collectorConfig, []string{"processors", "log_dedup/k8s_objects"})
				Expect(logDedupRaw).ToNot(BeNil())
				logDedup := logDedupRaw.(map[string]any)
				Expect(logDedup["interval"]).To(Equal("30s"))
				Expect(logDedup["conditions"]).To(Equal([]any{
					`IsMap(log.body) and log.body["type"] == "MODIFIED" and log.body["object"]["kind"] == "Pod" and ` +
						`log.body["object"]["apiVersion"] == "v1"`,
				}))
				Expect(logDedup["include_fields"]).To(Equal([]any{
					"body.type",
					"body.object.metadata.uid",
					"body.object.metadata.labels",
					"body.object.metadata.annotations",
					"body.object.spec",
					"body.object.status.phase",
					"body.object.status.conditions",
					"body.object.status.containerStatuses",
				}))

				pipelines := readPipelines(collectorConfig)
				pipelineReceivers := readPipelineReceivers(pipelines, "logs/k8sevents")
				Expect(pipelineReceivers).To(ContainElements("k8s_objects/default", "k8s_objects/highcardinality"))
				pipelineProcessors := readPipelineProcessors(pipelines, "logs/k8sevents")

				transformIndex := indexOfPipelineEntry(pipelineProcessors, "transform/k8s_objects")
				redactionIndex := indexOfPipelineEntry(pipelineProcessors, "redaction/k8s_objects")
				logDedupIndex := indexOfPipelineEntry(pipelineProcessors, "log_dedup/k8s_objects")
				sizeLimitIndex := indexOfPipelineEntry(pipelineProcessors, "transform/k8s_objects_size_limit")
				k8sAttributesIndex := indexOfPipelineEntry(pipelineProcessors, "k8s_attributes")
				Expect(transformIndex).To(BeNumerically(">=", 0))
				Expect(redactionIndex).To(BeNumerically(">", transformIndex))
				Expect(logDedupIndex).To(BeNumerically(">", redactionIndex))
				Expect(sizeLimitIndex).To(BeNumerically(">", logDedupIndex))
				Expect(k8sAttributesIndex).To(BeNumerically(">", sizeLimitIndex))
				if eventCollectionEnabled {
					Expect(pipelineReceivers).To(ContainElement("k8s_events"))
					Expect(pipelineProcessors).To(ContainElement("transform/k8s_events"))
				} else {
					Expect(pipelineReceivers).ToNot(ContainElement("k8s_events"))
					Expect(pipelineProcessors).ToNot(ContainElement("transform/k8s_events"))
					Expect(ReadFromMap(collectorConfig, []string{"processors", "transform/k8s_events"})).To(BeNil())
				}
			},
			Entry("without event collection", false),
			Entry("together with event collection", true),
		)

		It("should omit nodes and persistent volumes when collecting cluster-scoped objects is disabled", func() {
			configMap, err := assembleDeploymentCollectorConfigMap(
				&oTelColConfig{
					OperatorNamespace:           OperatorNamespace,
					NamePrefix:                  namePrefix,
					Exporters:                   cmTestSingleDefaultOtlpExporter(),
					CollectClusterScopedObjects: false,
				},
				[]string{"namespace-1"},
				nil,
				[]string{"namespace-1"},
				nil,
				nil,
				false,
			)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			defaultInstanceRaw := ReadFromMap(collectorConfig, []string{"receivers", "k8s_objects/default"})
			Expect(defaultInstanceRaw).ToNot(BeNil())
			defaultInstance := defaultInstanceRaw.(map[string]any)
			Expect(k8sObjectsReceiverObjectNames(defaultInstance)).To(Equal([]any{
				"deployments",
				"statefulsets",
				"daemonsets",
				"services",
				"ingresses",
				"networkpolicies",
				"persistentvolumeclaims",
				"serviceaccounts",
				"configmaps",
			}))

			highCardinalityInstanceRaw :=
				ReadFromMap(collectorConfig, []string{"receivers", "k8s_objects/highcardinality"})
			Expect(highCardinalityInstanceRaw).ToNot(BeNil())
			Expect(k8sObjectsReceiverObjectNames(highCardinalityInstanceRaw.(map[string]any))).To(
				Equal([]any{"pods", "replicasets"}))
		})

		customResources := []CollectedCustomResource{
			{Group: "cert-manager.io", Resource: "certificates", Namespaced: true},
			{Group: "cert-manager.io", Resource: "clusterissuers", IncludeUpdates: true},
		}

		It("should collect custom resources in the namespaces with Kubernetes object collection or cluster-wide", func() {
			defaultInstance := renderK8sObjectsDefaultInstance(&oTelColConfig{
				OperatorNamespace:           OperatorNamespace,
				NamePrefix:                  namePrefix,
				Exporters:                   cmTestSingleDefaultOtlpExporter(),
				CollectClusterScopedObjects: true,
				KubernetesObjectCollectionCustomResources: customResources,
			})

			// A listed kind whose definition was deleted since the operator resolved it must not stop the collector.
			Expect(defaultInstance["error_mode"]).To(Equal("ignore"))

			certificates := k8sObjectsReceiverObject(defaultInstance, "certificates")
			Expect(certificates).To(Equal(map[string]any{
				"name":               "certificates",
				"group":              "cert-manager.io",
				"mode":               "watch",
				"exclude_watch_type": []any{"MODIFIED"},
				"namespaces":         []any{"namespace-1"},
			}))
			clusterIssuers := k8sObjectsReceiverObject(defaultInstance, "clusterissuers")
			Expect(clusterIssuers).To(Equal(map[string]any{
				"name":  "clusterissuers",
				"group": "cert-manager.io",
				"mode":  "watch",
			}))
		})

		It("should not collect cluster-scoped custom resources if cluster-scoped objects are disabled", func() {
			defaultInstance := renderK8sObjectsDefaultInstance(&oTelColConfig{
				OperatorNamespace:           OperatorNamespace,
				NamePrefix:                  namePrefix,
				Exporters:                   cmTestSingleDefaultOtlpExporter(),
				CollectClusterScopedObjects: false,
				KubernetesObjectCollectionCustomResources: customResources,
			})

			Expect(k8sObjectsReceiverObject(defaultInstance, "certificates")).ToNot(BeNil())
			Expect(k8sObjectsReceiverObject(defaultInstance, "clusterissuers")).To(BeNil())
		})

		k8sObjectsCollectorConfig := func(collectConfigMapData bool) map[string]any {
			configMap, err := assembleDeploymentCollectorConfigMap(
				&oTelColConfig{
					OperatorNamespace:    OperatorNamespace,
					NamePrefix:           namePrefix,
					Exporters:            cmTestSingleDefaultOtlpExporter(),
					CollectConfigMapData: collectConfigMapData,
				},
				[]string{"namespace-1"},
				nil,
				[]string{"namespace-1"},
				nil,
				nil,
				false,
			)
			Expect(err).ToNot(HaveOccurred())
			return parseConfigMapContent(configMap)
		}
		k8sObjectsStatements := func(processor string, collectConfigMapData bool) []any {
			transformRaw := ReadFromMap(k8sObjectsCollectorConfig(collectConfigMapData), []string{"processors", processor})
			Expect(transformRaw).ToNot(BeNil())
			return transformRaw.(map[string]any)["log_statements"].([]any)[0].(map[string]any)["statements"].([]any)
		}
		removeConfigMapData := []any{
			`delete_key(log.body["object"], "data") where log.body["object"]["apiVersion"] == "v1" and ` +
				`log.body["object"]["kind"] == "ConfigMap"`,
			`delete_key(log.body["object"], "binaryData") where log.body["object"]["apiVersion"] == "v1" and ` +
				`log.body["object"]["kind"] == "ConfigMap"`,
		}
		truncateLargeObjects := []any{
			`set(log.attributes["k8s.object.truncated"], true) where Len(String(log.body)) > 1000000`,
			`keep_keys(log.body["object"], ["apiVersion", "kind", "metadata"]) ` +
				`where log.attributes["k8s.object.truncated"] == true`,
		}

		It("should remove the data of config maps and truncate large objects", func() {
			Expect(k8sObjectsStatements("transform/k8s_objects", false)).To(ContainElements(removeConfigMapData...))
			Expect(k8sObjectsStatements("transform/k8s_objects_size_limit", false)).To(
				ContainElements(truncateLargeObjects...))
		})

		It("should keep the data of config maps if the customer opted into it, and still truncate large objects", func() {
			statements := k8sObjectsStatements("transform/k8s_objects", true)
			for _, statement := range removeConfigMapData {
				Expect(statements).ToNot(ContainElement(statement))
			}
			Expect(k8sObjectsStatements("transform/k8s_objects_size_limit", true)).To(
				ContainElements(truncateLargeObjects...))
		})

		// processK8sObject runs a record with the given body through the transform processors of the k8s_objects
		// pipeline and returns its body and attributes.
		processK8sObject := func(collectConfigMapData bool, body any) (any, map[string]any) {
			collectorConfig := k8sObjectsCollectorConfig(collectConfigMapData)
			resourceLogs := plog.NewResourceLogs()
			logRecord := resourceLogs.ScopeLogs().AppendEmpty().LogRecords().AppendEmpty()
			Expect(logRecord.Body().FromRaw(body)).To(Succeed())
			executeLogStatements(collectorConfig, "transform/k8s_objects", resourceLogs)
			executeLogStatements(collectorConfig, "transform/k8s_objects_size_limit", resourceLogs)
			return logRecord.Body().AsRaw(), logRecord.Attributes().AsRaw()
		}
		k8sObjectRecord := func(object map[string]any) map[string]any {
			return map[string]any{"type": "ADDED", "object": object}
		}
		configMap := func(data string) map[string]any {
			return map[string]any{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata":   map[string]any{"name": "app-config", "namespace": "namespace-1"},
				"data":       map[string]any{"password": data},
				"binaryData": map[string]any{"keystore": "c2VjcmV0"},
			}
		}

		It("should remove the data of a config map when the statements are executed", func() {
			body, attributes := processK8sObject(false, k8sObjectRecord(configMap("s3cr3t")))

			Expect(body).To(Equal(k8sObjectRecord(map[string]any{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata":   map[string]any{"name": "app-config", "namespace": "namespace-1"},
			})))
			Expect(attributes).ToNot(HaveKey("k8s.object.truncated"))
		})

		It("should keep the data of a config map when the statements are executed and the customer opted into it",
			func() {
				body, _ := processK8sObject(true, k8sObjectRecord(configMap("s3cr3t")))

				Expect(body).To(Equal(k8sObjectRecord(configMap("s3cr3t"))))
			})

		It("should keep a data field of other kinds when the statements are executed", func() {
			widget := map[string]any{
				"apiVersion": "example.com/v1",
				"kind":       "ConfigMap",
				"metadata":   map[string]any{"name": "widget"},
				"data":       map[string]any{"size": "large"},
			}

			body, _ := processK8sObject(false, k8sObjectRecord(widget))

			Expect(body).To(Equal(k8sObjectRecord(widget)))
		})

		It("should truncate a large object to its apiVersion, kind and metadata when the statements are executed",
			func() {
				body, attributes := processK8sObject(true, k8sObjectRecord(configMap(strings.Repeat("x", 1000001))))

				Expect(body).To(Equal(k8sObjectRecord(map[string]any{
					"apiVersion": "v1",
					"kind":       "ConfigMap",
					"metadata":   map[string]any{"name": "app-config", "namespace": "namespace-1"},
				})))
				Expect(attributes).To(HaveKeyWithValue("k8s.object.truncated", true))
			})

		It("should leave Kubernetes event records with a string body alone when the statements are executed", func() {
			body, attributes := processK8sObject(false, "Pulled image")

			Expect(body).To(Equal("Pulled image"))
			Expect(attributes).To(BeEmpty())
		})
	})

	Describe("SignalControl log enrichment [SignalControl]", func() {
		logEnrichmentSC := func() SignalControlConfig {
			return SignalControlConfig{
				Enabled:              true,
				LogEnrichmentEnabled: true,
				Endpoint:             "decision-maker.example.com:443",
				ApiEndpoint:          "https://control-plane-api.dash0.com",
				Dataset:              "default",
			}
		}

		assembleWith := func(sc SignalControlConfig, exporters otlpExporters) map[string]interface{} {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         exporters,
				SignalControl:     sc,
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			return parseConfigMapContent(configMap)
		}

		It("runs the parser then grouping before the egress filter on the default logs pipeline [SignalControl]", func() {
			sc := logEnrichmentSC()
			sc.SpamFilterEnabled = true
			collectorConfig := assembleWith(sc, cmTestSingleDefaultOtlpExporter())
			pipelines := readPipelines(collectorConfig)

			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0filter/ingress",
				"dash0resource",
			}))
			Expect(readPipelineProcessors(pipelines, "logs/post-filter/default")).To(Equal([]any{
				"dash0metering/post-filter",
				"dash0logparser",
				"dash0loggrouping",
				"dash0filter/egress",
			}))

			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors["dash0logparser"].(map[string]interface{})["enable"]).
				To(HaveKeyWithValue("default", true))
			Expect(processors["dash0loggrouping"].(map[string]interface{})["enable"]).
				To(HaveKeyWithValue("default", true))

			assertCollectorConfigStructurallyValid(collectorConfig, "signal-control/log-enrichment-default")
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/log-enrichment-default")
		})

		It("runs enrichment even when no spam filter or metering is present [SignalControl]", func() {
			collectorConfig := assembleWith(logEnrichmentSC(), cmTestSingleDefaultOtlpExporter())
			pipelines := readPipelines(collectorConfig)

			// No spam filter, signal-to-metrics or transform, so no metering and no filter; enrichment still runs.
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0resource",
			}))
			Expect(readPipelineProcessors(pipelines, "logs/post-filter/default")).To(Equal([]any{
				"dash0logparser",
				"dash0loggrouping",
			}))
		})

		It("enables log-pattern polling on the settings extension in direct mode [SignalControl]", func() {
			collectorConfig := assembleWith(logEnrichmentSC(), cmTestSingleDefaultOtlpExporter())
			extensions := collectorConfig["extensions"].(map[string]interface{})
			settingsOnEdge := extensions["dash0settingsonedgeextension"].(map[string]interface{})
			logPatterns := settingsOnEdge["log_patterns"].(map[string]interface{})
			Expect(logPatterns).To(HaveKeyWithValue("enabled", true))
		})

		It("renders parser and grouping tunables and the pattern refresh interval when set [SignalControl]", func() {
			sc := logEnrichmentSC()
			sc.LogPatternRefreshInterval = "30s"
			sc.LogParserCacheExpiration = "2m"
			sc.LogGroupingCacheExpiration = "3m"
			collectorConfig := assembleWith(sc, cmTestSingleDefaultOtlpExporter())

			processors := collectorConfig["processors"].(map[string]interface{})
			parser := processors["dash0logparser"].(map[string]interface{})
			Expect(parser).To(HaveKeyWithValue("edge_cache_expiration", "2m"))
			grouping := processors["dash0loggrouping"].(map[string]interface{})
			Expect(grouping).To(HaveKeyWithValue("cache_expiration", "3m"))

			extensions := collectorConfig["extensions"].(map[string]interface{})
			settingsOnEdge := extensions["dash0settingsonedgeextension"].(map[string]interface{})
			logPatterns := settingsOnEdge["log_patterns"].(map[string]interface{})
			Expect(logPatterns).To(HaveKeyWithValue("refresh_interval", "30s"))
		})

		It("declares no log processors and no pattern polling when disabled [SignalControl]", func() {
			sc := logEnrichmentSC()
			sc.LogEnrichmentEnabled = false
			sc.SpamFilterEnabled = true
			collectorConfig := assembleWith(sc, cmTestSingleDefaultOtlpExporter())

			processors := topLevelComponentKeys(collectorConfig, "processors")
			Expect(processors).ToNot(HaveKey("dash0logparser"))
			Expect(processors).ToNot(HaveKey("dash0loggrouping"))
			verifyProcessorDoesNotAppearInAnyPipeline(collectorConfig, "dash0logparser")
			verifyProcessorDoesNotAppearInAnyPipeline(collectorConfig, "dash0loggrouping")

			extensions := collectorConfig["extensions"].(map[string]interface{})
			settingsOnEdge := extensions["dash0settingsonedgeextension"].(map[string]interface{})
			Expect(settingsOnEdge).ToNot(HaveKey("log_patterns"))
		})

		It("does not put log_patterns on the extension in Edge Proxy mode [SignalControl]", func() {
			sc := logEnrichmentSC()
			sc.EdgeProxyEnabled = true
			sc.Endpoint = namePrefix + "-edge-proxy." + OperatorNamespace + ".svc.cluster.local:8011"
			collectorConfig := assembleWith(sc, cmTestSingleDefaultOtlpExporter())

			extensions := collectorConfig["extensions"].(map[string]interface{})
			settingsOnEdge := extensions["dash0settingsonedgeextension"].(map[string]interface{})
			// In Edge Proxy mode the extension subscribes over gRPC and patterns ride that stream, so the
			// log_patterns block would be ignored; the operator does not render it (the Edge Proxy gates polling).
			Expect(settingsOnEdge).To(HaveKey("proxy"))
			Expect(settingsOnEdge).ToNot(HaveKey("log_patterns"))
			Expect(readPipelineProcessors(readPipelines(collectorConfig), "logs/post-filter/default")).
				To(ContainElement("dash0logparser"))
		})

		It("wires enrichment into namespaced logs pipelines before the namespaced egress filter [SignalControl]", func() {
			sc := logEnrichmentSC()
			sc.SpamFilterEnabled = true
			collectorConfig := assembleWith(sc, cmTestNamespacedMultiDatasetExporters())
			pipelines := readPipelines(collectorConfig)

			for _, idx := range []string{"0", "1"} {
				branch := namespace1 + "/" + idx
				Expect(readPipelineProcessors(pipelines, "logs/sc/ns/"+branch)).To(Equal([]any{
					"resource/signal_control_attributes/ns/" + branch,
					"dash0metering/ns/" + branch,
					"dash0filter/ns/" + branch + "/ingress",
					"dash0resource",
				}), branch)
				Expect(readPipelineProcessors(pipelines, "logs/post-filter/ns/"+branch)).To(Equal([]any{
					"dash0metering/ns/" + branch + "/post-filter",
					"dash0logparser",
					"dash0loggrouping",
					"dash0filter/ns/" + branch + "/egress",
				}), branch)
			}
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/log-enrichment-ns")
		})
	})

	Describe("SignalControl load reporting [SignalControl]", func() {
		assembleWith := func(loadReporting bool, outOfBand bool) map[string]any {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:                           true,
					LoadReportingEnabled:              loadReporting,
					LoadReportingTargetItemsPerSecond: 20000,
					LoadReportingOutOfBandEnabled:     outOfBand,
					Endpoint:                          "decision-maker.example.com:443",
					ApiEndpoint:                       "https://control-plane-api.dash0.com",
					Dataset:                           "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			return parseConfigMapContent(configMap)
		}

		It("does not report load by default [SignalControl]", func() {
			collectorConfig := assembleWith(false, false)

			Expect(ReadFromMap(collectorConfig, []string{"extensions", "dash0orcaextension"})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{"service", "extensions"})).ToNot(ContainElement("dash0orcaextension"))
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "otlp", "protocols", "grpc", "middlewares"})).To(BeNil())
		})

		It("reports load on the OTLP gRPC receiver [SignalControl]", func() {
			collectorConfig := assembleWith(true, false)

			Expect(ReadFromMap(collectorConfig, []string{"extensions", "dash0orcaextension"})).To(Equal(map[string]any{
				"target_items_per_second": 20000,
			}))
			Expect(ReadFromMap(collectorConfig, []string{"service", "extensions"})).To(ContainElement("dash0orcaextension"))
			Expect(ReadFromMap(collectorConfig, []string{"receivers", "otlp", "protocols", "grpc", "middlewares"})).
				To(Equal([]any{map[string]any{"id": "dash0orcaextension"}}))
		})

		It("serves the out-of-band stream on port 4320 [SignalControl]", func() {
			collectorConfig := assembleWith(true, true)

			Expect(ReadFromMap(collectorConfig, []string{"extensions", "dash0orcaextension", "out_of_band", "endpoint"})).
				To(Equal("${env:K8S_POD_IP}:4320"))
		})
	})

	Describe("SignalControl cardholder data redaction [SignalControl]", func() {
		redactionSC := func() SignalControlConfig {
			return SignalControlConfig{
				Enabled:                        true,
				CardholderDataRedactionEnabled: true,
				Endpoint:                       "decision-maker.example.com:443",
				ApiEndpoint:                    "https://control-plane-api.dash0.com",
				Dataset:                        "default",
			}
		}

		allComponentsSC := func() SignalControlConfig {
			sc := redactionSC()
			sc.SamplingEnabled = true
			sc.SpamFilterEnabled = true
			sc.SignalToMetricsEnabled = true
			sc.LogEnrichmentEnabled = true
			return sc
		}

		assembleWith := func(sc SignalControlConfig, exporters otlpExporters) map[string]interface{} {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         exporters,
				SignalControl:     sc,
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			return parseConfigMapContent(configMap)
		}

		processorAfter := func(pipelines map[string]any, pipelineName string, predecessor string) any {
			processors := readPipelineProcessors(pipelines, pipelineName)
			for i, processor := range processors {
				if processor == predecessor && i+1 < len(processors) {
					return processors[i+1]
				}
			}
			Fail(fmt.Sprintf("%s has no processor after %s: %v", pipelineName, predecessor, processors))
			return nil
		}

		It("runs redaction right after the ingress filter in every default SignalControl pipeline [SignalControl]", func() {
			collectorConfig := assembleWith(allComponentsSC(), cmTestSingleDefaultOtlpExporter())
			pipelines := readPipelines(collectorConfig)

			Expect(readPipelineProcessors(pipelines, "traces/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0filter/ingress",
				"dash0redaction",
				"dash0resource",
				"dash0operation",
			}))
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0filter/ingress",
				"dash0redaction",
				"dash0resource",
				"dash0operation",
				"dash0filter/egress",
			}))
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0filter/ingress",
				"dash0redaction",
				"dash0resource",
			}))

			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors["dash0redaction"]).To(Equal(map[string]interface{}{
				"metric_recorder": "dash0metricrecorder",
			}))

			assertCollectorConfigStructurallyValid(collectorConfig, "signal-control/redaction-default")
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/redaction-default")
		})

		It("runs redaction when all other SignalControl components are disabled [SignalControl]", func() {
			collectorConfig := assembleWith(redactionSC(), cmTestSingleDefaultOtlpExporter())
			pipelines := readPipelines(collectorConfig)

			Expect(readPipelineProcessors(pipelines, "traces/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0redaction",
				"dash0resource",
				"dash0operation",
			}))
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0redaction",
				"dash0operation",
			}))
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0redaction",
				"dash0resource",
			}))

			assertCollectorConfigStructurallyValid(collectorConfig, "signal-control/redaction-only")
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/redaction-only")
		})

		It("wires a redaction instance per dataset branch into the namespaced pipelines [SignalControl]", func() {
			collectorConfig := assembleWith(allComponentsSC(), cmTestNamespacedMultiDatasetExporters())
			pipelines := readPipelines(collectorConfig)
			processors := collectorConfig["processors"].(map[string]interface{})

			for _, idx := range []string{"0", "1"} {
				branch := namespace1 + "/" + idx
				for _, signal := range []string{"traces", "metrics", "logs"} {
					Expect(processorAfter(pipelines, signal+"/sc/ns/"+branch, "dash0filter/ns/"+branch+"/ingress")).
						To(Equal("dash0redaction/ns/"+branch), signal+" "+branch)
				}
				Expect(processors["dash0redaction/ns/"+branch]).To(Equal(map[string]interface{}{
					"metric_recorder": "dash0metricrecorder/ns/" + branch,
				}), branch)
			}
			for _, signal := range []string{"traces", "metrics", "logs"} {
				Expect(processorAfter(pipelines, signal+"/sc/default", "dash0filter/ingress")).
					To(Equal("dash0redaction"), signal)
			}

			assertCollectorConfigStructurallyValid(collectorConfig, "signal-control/redaction-ns")
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/redaction-ns")
		})

		It("declares no redaction processor when disabled [SignalControl]", func() {
			sc := allComponentsSC()
			sc.CardholderDataRedactionEnabled = false
			collectorConfig := assembleWith(sc, cmTestNamespacedMultiDatasetExporters())

			for name := range topLevelComponentKeys(collectorConfig, "processors") {
				Expect(name).ToNot(HavePrefix("dash0redaction"))
			}
			pipelines := readPipelines(collectorConfig)
			for pipelineName := range pipelines {
				for _, processor := range readPipelineProcessors(pipelines, pipelineName) {
					Expect(processor).ToNot(HavePrefix("dash0redaction"), pipelineName)
				}
			}
		})
	})

	Describe("SignalControl transformation rules [SignalControl]", func() {
		transformSC := func() SignalControlConfig {
			return SignalControlConfig{
				Enabled:                        true,
				SpamFilterEnabled:              true,
				TransformEnabled:               true,
				LogEnrichmentEnabled:           true,
				CardholderDataRedactionEnabled: true,
				Endpoint:                       "decision-maker.example.com:443",
				ApiEndpoint:                    "https://control-plane-api.dash0.com",
				Dataset:                        "default",
			}
		}

		assembleWith := func(sc SignalControlConfig, exporters otlpExporters) map[string]interface{} {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         exporters,
				SignalControl:     sc,
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			return parseConfigMapContent(configMap)
		}

		It("runs transform after redaction and before dash0resource in every default SignalControl pipeline [SignalControl]", func() {
			collectorConfig := assembleWith(transformSC(), cmTestSingleDefaultOtlpExporter())
			pipelines := readPipelines(collectorConfig)

			Expect(readPipelineProcessors(pipelines, "traces/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0filter/ingress",
				"dash0redaction",
				"dash0transform",
				"dash0resource",
				"dash0operation",
			}))
			Expect(readPipelineExporters(pipelines, "traces/sc/default")).To(Equal([]any{"forward/traces-post-filter"}))
			Expect(readPipelineProcessors(pipelines, "traces/post-filter/default")).
				To(Equal([]any{"dash0metering/post-filter", "dash0filter/egress"}))
			Expect(readPipelineExporters(pipelines, "traces/post-filter/default")).
				To(Equal([]any{"dash0redmetrics", "forward/traces-default-exporter"}))

			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0filter/ingress",
				"dash0redaction",
				"dash0transform",
				"dash0resource",
				"dash0operation",
				"dash0filter/egress",
			}))

			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0filter/ingress",
				"dash0redaction",
				"dash0transform",
				"dash0resource",
			}))
			Expect(readPipelineProcessors(pipelines, "logs/post-filter/default")).To(Equal([]any{
				"dash0metering/post-filter",
				"dash0logparser",
				"dash0loggrouping",
				"dash0filter/egress",
			}))

			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors["dash0transform"]).To(Equal(map[string]interface{}{
				"enable":          map[string]interface{}{"default": true},
				"metric_recorder": "dash0metricrecorder",
				"default_dataset": "default",
			}))

			extensions := collectorConfig["extensions"].(map[string]interface{})
			Expect(extensions["dash0settingsonedgeextension"]).To(HaveKeyWithValue("drop_matched_logs", true))

			assertCollectorConfigStructurallyValid(collectorConfig, "signal-control/transform-default")
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/transform-default")
		})

		It("leaves transform out of the default branch when its exports go to different datasets [SignalControl]", func() {
			collectorConfig := assembleWith(transformSC(), cmTestTwoDefaultDash0Exporters(
				Dash0ExportWithEndpointAndToken(),
				Dash0ExportWithEndpointTokenAndCustomDataset(),
			))
			pipelines := readPipelines(collectorConfig)

			Expect(collectorConfig["processors"].(map[string]interface{})).ToNot(HaveKey("dash0transform"))
			for _, pipeline := range []string{"traces/sc/default", "metrics/sc/default", "logs/sc/default"} {
				Expect(readPipelineProcessors(pipelines, pipeline)).ToNot(ContainElement("dash0transform"), pipeline)
			}

			assertCollectorConfigStructurallyValid(collectorConfig, "signal-control/transform-default-mixed-datasets")
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/transform-default-mixed-datasets")
		})

		It("keeps transform in the default branch when all its exports go to the same dataset [SignalControl]", func() {
			collectorConfig := assembleWith(transformSC(), cmTestTwoDefaultDash0Exporters(
				Dash0ExportWithEndpointAndToken(),
				Dash0ExportWithEndpointTokenAndExplicitDefaultDataset(),
			))
			pipelines := readPipelines(collectorConfig)

			Expect(collectorConfig["processors"].(map[string]interface{})).To(HaveKey("dash0transform"))
			for _, pipeline := range []string{"traces/sc/default", "metrics/sc/default", "logs/sc/default"} {
				Expect(readPipelineProcessors(pipelines, pipeline)).To(ContainElement("dash0transform"), pipeline)
			}
		})

		It("wires a transform instance per dataset branch that falls back to the branch's dataset [SignalControl]", func() {
			collectorConfig := assembleWith(transformSC(), cmTestNamespacedMultiDatasetExporters())
			pipelines := readPipelines(collectorConfig)
			processors := collectorConfig["processors"].(map[string]interface{})

			for idx, dataset := range map[string]string{"0": "ds-a", "1": "ds-b"} {
				branch := namespace1 + "/" + idx
				for _, signal := range []string{"traces", "logs"} {
					Expect(readPipelineProcessors(pipelines, signal+"/sc/ns/"+branch)).To(Equal(withOperationOnTraces(signal,
						"resource/signal_control_attributes/ns/"+branch,
						"dash0metering/ns/"+branch,
						"dash0filter/ns/"+branch+"/ingress",
						"dash0redaction/ns/"+branch,
						"dash0transform/ns/"+branch,
						"dash0resource",
					)), signal+" "+branch)
				}
				Expect(readPipelineProcessors(pipelines, "traces/post-filter/ns/"+branch)).To(Equal([]any{
					"dash0metering/ns/" + branch + "/post-filter",
					"dash0filter/ns/" + branch + "/egress",
				}), branch)
				Expect(readPipelineProcessors(pipelines, "metrics/sc/ns/"+branch)).To(Equal([]any{
					"resource/signal_control_attributes/ns/" + branch,
					"dash0metering/ns/" + branch,
					"dash0filter/ns/" + branch + "/ingress",
					"dash0redaction/ns/" + branch,
					"dash0transform/ns/" + branch,
					"dash0resource",
					"dash0operation",
					"dash0filter/ns/" + branch + "/egress",
				}), branch)
				Expect(readPipelineProcessors(pipelines, "logs/post-filter/ns/"+branch)).To(Equal([]any{
					"dash0metering/ns/" + branch + "/post-filter",
					"dash0logparser",
					"dash0loggrouping",
					"dash0filter/ns/" + branch + "/egress",
				}), branch)

				Expect(processors["dash0transform/ns/"+branch]).To(Equal(map[string]interface{}{
					"enable":          map[string]interface{}{"default": true},
					"metric_recorder": "dash0metricrecorder/ns/" + branch,
					"default_dataset": dataset,
				}), branch)
			}

			assertCollectorConfigStructurallyValid(collectorConfig, "signal-control/transform-ns")
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/transform-ns")
		})

		It("runs metering before transform in every pipeline when transform is the only capability [SignalControl]", func() {
			sc := transformSC()
			sc.SpamFilterEnabled = false
			sc.LogEnrichmentEnabled = false
			sc.CardholderDataRedactionEnabled = false
			collectorConfig := assembleWith(sc, cmTestSingleDefaultOtlpExporter())
			pipelines := readPipelines(collectorConfig)

			for _, pipelineName := range []string{"traces/sc/default", "logs/sc/default"} {
				Expect(readPipelineProcessors(pipelines, pipelineName)).To(Equal(withOperationOnTraces(pipelineName,
					"resource/signal_control_attributes",
					"dash0metering",
					"dash0transform",
					"dash0resource",
				)), pipelineName)
			}
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0transform",
				"dash0resource",
				"dash0operation",
			}))
			Expect(readPipelineProcessors(pipelines, "traces/post-filter/default")).
				To(Equal([]any{"dash0metering/post-filter"}))
			Expect(pipelines["logs/post-filter/default"]).ToNot(HaveKey("processors"))
			for name := range topLevelComponentKeys(collectorConfig, "processors") {
				Expect(name).ToNot(HavePrefix("dash0filter"))
			}
			extensions := collectorConfig["extensions"].(map[string]interface{})
			Expect(extensions["dash0settingsonedgeextension"]).ToNot(HaveKey("drop_matched_logs"))

			assertCollectorConfigStructurallyValid(collectorConfig, "signal-control/transform-only")
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/transform-only")
		})

		It("keeps both filter stages and declares no transform when transform is disabled [SignalControl]", func() {
			sc := transformSC()
			sc.TransformEnabled = false
			collectorConfig := assembleWith(sc, cmTestNamespacedMultiDatasetExporters())
			pipelines := readPipelines(collectorConfig)

			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0filter/ingress",
				"dash0redaction",
				"dash0resource",
				"dash0operation",
				"dash0filter/egress",
			}))
			Expect(readPipelineProcessors(pipelines, "logs/sc/ns/"+namespace1+"/0")).To(Equal([]any{
				"resource/signal_control_attributes/ns/" + namespace1 + "/0",
				"dash0metering/ns/" + namespace1 + "/0",
				"dash0filter/ns/" + namespace1 + "/0/ingress",
				"dash0redaction/ns/" + namespace1 + "/0",
				"dash0resource",
			}))
			Expect(readPipelineProcessors(pipelines, "logs/post-filter/ns/"+namespace1+"/0")).To(Equal([]any{
				"dash0metering/ns/" + namespace1 + "/0/post-filter",
				"dash0logparser",
				"dash0loggrouping",
				"dash0filter/ns/" + namespace1 + "/0/egress",
			}))
			for name := range topLevelComponentKeys(collectorConfig, "processors") {
				Expect(name).ToNot(HavePrefix("dash0transform"))
			}
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/transform-disabled")
		})

		It("drops metering from metrics and logs again when transform is disabled and no capability is left [SignalControl]", func() {
			sc := transformSC()
			sc.TransformEnabled = false
			sc.SpamFilterEnabled = false
			sc.LogEnrichmentEnabled = false
			sc.CardholderDataRedactionEnabled = false
			pipelines := readPipelines(assembleWith(sc, cmTestSingleDefaultOtlpExporter()))

			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).
				To(Equal([]any{"resource/signal_control_attributes", "dash0operation"}))
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).
				To(Equal([]any{"resource/signal_control_attributes", "dash0resource"}))
		})
	})

	Describe("SignalControl metering [SignalControl]", func() {
		meteringSC := func() SignalControlConfig {
			return SignalControlConfig{
				Enabled:                true,
				SamplingEnabled:        true,
				SpamFilterEnabled:      true,
				SignalToMetricsEnabled: true,
				Endpoint:               "decision-maker.example.com:443",
				ApiEndpoint:            "https://control-plane-api.dash0.com",
				Dataset:                "default",
			}
		}

		assembleWith := func(sc SignalControlConfig, exporters otlpExporters) map[string]interface{} {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         exporters,
				SignalControl:     sc,
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			return parseConfigMapContent(configMap)
		}

		It("declares the default metering processor as the counting instance of the default recorder [SignalControl]", func() {
			collectorConfig := assembleWith(meteringSC(), cmTestSingleDefaultOtlpExporter())

			metering := collectorConfig["processors"].(map[string]interface{})["dash0metering"].(map[string]interface{})
			Expect(metering).To(HaveKeyWithValue("mode", "count_and_mark"))
			Expect(metering).To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder"))
		})

		It("puts metering before every capability on the default SC pipelines [SignalControl]", func() {
			pipelines := readPipelines(assembleWith(meteringSC(), cmTestSingleDefaultOtlpExporter()))

			// Metering runs right after resource/signal_control_attributes, which stamps the dataset the counts are
			// attributed to, and before the first capability in each chain, as on Dash0.
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0filter/ingress",
				"dash0resource",
				"dash0operation",
				"dash0filter/egress",
			}))
			for _, pipelineName := range []string{"traces/sc/default", "logs/sc/default"} {
				Expect(readPipelineProcessors(pipelines, pipelineName)).To(Equal(withOperationOnTraces(pipelineName,
					"resource/signal_control_attributes",
					"dash0metering",
					"dash0filter/ingress",
					"dash0resource",
				)), pipelineName)
			}
			// The post-filter pipelines are fed by the SC pipelines, so their telemetry arrives already counted.
			Expect(readPipelineProcessors(pipelines, "traces/post-filter/default")).
				To(Equal([]any{"dash0metering/post-filter", "dash0filter/egress"}))
			Expect(readPipelineProcessors(pipelines, "logs/post-filter/default")).
				To(Equal([]any{"dash0metering/post-filter", "dash0filter/egress"}))
		})

		It("marks without counting on the sampled traces pipeline, which is fed by the SC pipelines [SignalControl]", func() {
			collectorConfig := assembleWith(meteringSC(), cmTestSingleDefaultOtlpExporter())

			// The spans arrive already marked and counted, so this instance must not count them again. It keeps a
			// recorder anyway: mark_only records no volume, but that is what lets it report the evaluations metric
			// that tells Dash0 this pipeline is metered.
			metering := collectorConfig["processors"].(map[string]interface{})["dash0metering/sampling"].(map[string]interface{})
			Expect(metering).To(HaveKeyWithValue("mode", "mark_only"))
			Expect(metering).To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder"))

			Expect(readPipelineProcessors(readPipelines(collectorConfig), "traces/sampled")).
				To(Equal([]any{"dash0metering/sampling", "dash0sampling"}))
		})

		It("does not declare the sampling metering instance when sampling is disabled [SignalControl]", func() {
			sc := meteringSC()
			sc.SamplingEnabled = false
			collectorConfig := assembleWith(sc, cmTestSingleDefaultOtlpExporter())

			Expect(collectorConfig["processors"].(map[string]interface{})).ToNot(HaveKey("dash0metering/sampling"))
			verifyProcessorDoesNotAppearInAnyPipeline(collectorConfig, "dash0metering/sampling")
		})

		It("keeps metering on the traces pipeline but drops it from metrics and logs when no capability is left there [SignalControl]", func() {
			sc := meteringSC()
			sc.SpamFilterEnabled = false
			sc.SignalToMetricsEnabled = false
			collectorConfig := assembleWith(sc, cmTestSingleDefaultOtlpExporter())
			pipelines := readPipelines(collectorConfig)

			// dash0redmetrics is unconditional, so the traces pipelines always carry a capability...
			Expect(readPipelineProcessors(pipelines, "traces/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0resource",
				"dash0operation",
			}))
			Expect(readPipelineProcessors(pipelines, "traces/post-filter/default")).
				To(Equal([]any{"dash0metering/post-filter"}))
			// ...while the metrics and logs pipelines now run no capability, hence no metering. dash0resource goes
			// with it on the metrics path: it is there only to pair the edge-origin marker with metering's mark.
			Expect(readPipelineProcessors(pipelines, "metrics/sc/default")).
				To(Equal([]any{"resource/signal_control_attributes", "dash0operation"}))
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).
				To(Equal([]any{"resource/signal_control_attributes", "dash0resource"}))
		})

		It("keeps metering on the logs pipeline when only signalToMetrics remains [SignalControl]", func() {
			sc := meteringSC()
			sc.SpamFilterEnabled = false
			collectorConfig := assembleWith(sc, cmTestSingleDefaultOtlpExporter())
			pipelines := readPipelines(collectorConfig)

			// dash0signaltometrics is an exporter on this pipeline, so metering runs in front of it.
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).To(Equal([]any{
				"resource/signal_control_attributes",
				"dash0metering",
				"dash0resource",
			}))
			Expect(readPipelineExporters(pipelines, "logs/sc/default")).To(ContainElement("dash0signaltometrics"))
		})

		It("counts in the first dataset branch only and marks in its clones [SignalControl]", func() {
			collectorConfig := assembleWith(meteringSC(), cmTestNamespacedMultiDatasetExporters())
			processors := collectorConfig["processors"].(map[string]interface{})
			pipelines := readPipelines(collectorConfig)

			// The routing connector clones each resource to every dataset branch of the matched namespace, so only
			// the first branch may count; the others would bill the same signal again.
			b0 := "dash0metering/ns/" + namespace1 + "/0"
			Expect(processors[b0].(map[string]interface{})).To(HaveKeyWithValue("mode", "count_and_mark"))
			Expect(processors[b0].(map[string]interface{})).
				To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder/ns/"+namespace1+"/0"))

			// The clone branch records no volume but keeps its own recorder, so it still reports that it is metering.
			b1 := "dash0metering/ns/" + namespace1 + "/1"
			Expect(processors[b1].(map[string]interface{})).To(HaveKeyWithValue("mode", "mark_only"))
			Expect(processors[b1].(map[string]interface{})).
				To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder/ns/"+namespace1+"/1"))

			for _, idx := range []string{"0", "1"} {
				branch := namespace1 + "/" + idx
				metering := "dash0metering/ns/" + branch
				for _, signal := range []string{"traces", "logs"} {
					Expect(readPipelineProcessors(pipelines, signal+"/sc/ns/"+branch)).To(Equal(withOperationOnTraces(signal,
						"resource/signal_control_attributes/ns/"+branch,
						metering,
						"dash0filter/ns/"+branch+"/ingress",
						"dash0resource",
					)), signal+" "+branch)
				}
				Expect(readPipelineProcessors(pipelines, "metrics/sc/ns/"+branch)).To(Equal([]any{
					"resource/signal_control_attributes/ns/" + branch,
					metering,
					"dash0filter/ns/" + branch + "/ingress",
					"dash0resource",
					"dash0operation",
					"dash0filter/ns/" + branch + "/egress",
				}))

				// Both branches only mark in their post-filter pipelines, which their SC pipelines feed.
				postFilterMetering := metering + "/post-filter"
				Expect(processors[postFilterMetering].(map[string]interface{})).To(HaveKeyWithValue("mode", "mark_only"))
				Expect(readPipelineProcessors(pipelines, "traces/post-filter/ns/"+branch)).To(Equal([]any{
					postFilterMetering,
					"dash0filter/ns/" + branch + "/egress",
				}))
				Expect(readPipelineProcessors(pipelines, "logs/post-filter/ns/"+branch)).To(Equal([]any{
					postFilterMetering,
					"dash0filter/ns/" + branch + "/egress",
				}))
			}

			assertCollectorConfigStructurallyValid(collectorConfig, "signal-control/metering-ns-multi-dataset")
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/metering-ns-multi-dataset")
		})

		It("does not declare any metering processor without a Dash0 export path [SignalControl]", func() {
			collectorConfig := assembleWith(meteringSC(), cmTestPassthroughOnlyDefaultExporters())

			// Without a Dash0 exporter there is no SC branch, hence no capability and nothing to meter. Anchored on a
			// processor that is always declared, so a missing processors section fails rather than satisfying the
			// loop with no iterations.
			processorNames := topLevelComponentKeys(collectorConfig, "processors")
			Expect(processorNames).To(HaveKey("dash0resource"))
			for name := range processorNames {
				Expect(name).ToNot(HavePrefix("dash0metering"))
			}
		})

		It("drains the counters through one exporter only, while the telemetry fans out to all of them [SignalControl]", func() {
			// Two default Dash0 exports. The telemetry legitimately goes to both; a counter datapoint must not, since
			// the accountant sums what arrives and would charge the same usage once per export.
			collectorConfig := assembleWith(meteringSC(), cmTestMultipleDefaultDash0Exporters())
			pipelines := readPipelines(collectorConfig)

			Expect(readPipelineExporters(pipelines, "metrics/export/default")).
				To(ConsistOf("otlp_grpc/dash0/default_0", "otlp_grpc/dash0/default_1"))
			Expect(readPipelineExporters(pipelines, "metrics/signal-control-counters")).
				To(ConsistOf("otlp_grpc/dash0/default_0"))
		})

		It("drains a branch's counters through one exporter only when the branch has several [SignalControl]", func() {
			// Two Dash0 exports of one namespace targeting the SAME dataset land in one branch, so the branch has two
			// exporters and the same single-delivery rule applies.
			export := Dash0ExportWithEndpointAndToken()
			auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
			first, err := convertDash0ExporterToOtlpExporter(export.Dash0, "ns/"+namespace1+"/0", auth)
			Expect(err).ToNot(HaveOccurred())
			second, err := convertDash0ExporterToOtlpExporter(export.Dash0, "ns/"+namespace1+"/0b", auth)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := assembleWith(meteringSC(), otlpExporters{
				Default:    cmTestSingleDefaultOtlpExporter().Default,
				Namespaced: map[string][]otlpExporter{namespace1: {*first, *second}},
			})
			pipelines := readPipelines(collectorConfig)
			branch := namespace1 + "/0"

			Expect(readPipelineExporters(pipelines, "metrics/sc/ns/"+branch)).To(ConsistOf(
				"otlp_grpc/dash0/ns/"+branch, "otlp_grpc/dash0/ns/"+namespace1+"/0b"))
			Expect(readPipelineExporters(pipelines, "metrics/signal-control-counters/ns/"+branch)).
				To(ConsistOf("otlp_grpc/dash0/ns/" + branch))

			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/metering-branch-two-exporters")
		})

		It("wires only the per-namespace metering when the default export is not a Dash0 export [SignalControl]", func() {
			// A passthrough-only default export plus one namespaced Dash0 export: the only combination in which the
			// default metering instance and the default recorder must be absent while the per-namespace ones must not.
			grpcExporterDefault, err := convertGrpcExporterToOtlpExporter(GrpcExportTest().Grpc, "default")
			Expect(err).ToNot(HaveOccurred())
			export := Dash0ExportWithEndpointAndToken()
			auth, _ := dash0ExporterAuthorizationForExport(*export, 0, true, nil)
			dash0ExporterNs1, err := convertDash0ExporterToOtlpExporter(export.Dash0, "ns/"+namespace1+"/0", auth)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := assembleWith(meteringSC(), otlpExporters{
				Default:    []otlpExporter{*grpcExporterDefault},
				Namespaced: map[string][]otlpExporter{namespace1: {*dash0ExporterNs1}},
			})

			branch := namespace1 + "/0"
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors).ToNot(HaveKey("dash0metering"))
			// Paired with a key that is always present, so a missing extensions section fails here rather than
			// satisfying the negative assertion with an empty map.
			Expect(topLevelComponentKeys(collectorConfig, "extensions")).To(HaveKey("dash0settingsonedgeextension"))
			Expect(topLevelComponentKeys(collectorConfig, "extensions")).ToNot(HaveKey("dash0metricrecorder"))
			Expect(processors).To(HaveKey("dash0metering/ns/" + branch))
			Expect(processors["dash0metering/ns/"+branch].(map[string]interface{})).
				To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder/ns/"+branch))
			Expect(readPipelineProcessors(readPipelines(collectorConfig), "traces/sc/ns/"+branch)).
				To(ContainElement("dash0metering/ns/" + branch))

			assertCollectorConfigStructurallyValid(collectorConfig, "signal-control/metering-ns-only")
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/metering-ns-only")
		})

	})

	Describe("SignalControl on the logs pipeline [SignalControl]", func() {
		fullSC := func() SignalControlConfig {
			return SignalControlConfig{
				Enabled:                true,
				SpamFilterEnabled:      true,
				SignalToMetricsEnabled: true,
				Endpoint:               "decision-maker.example.com:443",
				ApiEndpoint:            "https://control-plane-api.dash0.com",
				Dataset:                "default",
			}
		}

		It("wires the SC prelude, spam filter and s2m on logs/sc/default when all gates are on [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl:     fullSC(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			connectors := collectorConfig["connectors"].(map[string]interface{})
			Expect(connectors).To(HaveKey("dash0signaltometrics"))
			Expect(connectors).To(HaveKey("forward/logs-to-sc"))

			// Everything enters via the OTLP receiver; with a default Dash0 exporter it feeds the default logs SC
			// branch, which runs the SC prelude and the spam filter.
			Expect(readPipelineExporters(pipelines, "logs/otlp-to-sc")).To(ContainElement("forward/logs-to-sc"))
			logsScProcessors := readPipelineProcessors(pipelines, "logs/sc/default")
			Expect(logsScProcessors).To(ContainElements("resource/signal_control_attributes", "dash0resource", "dash0filter/ingress"),
				"dash0filter must run after resource/signal_control_attributes, and dash0resource stamps the resource hash for s2m")

			// s2m is an exporter on the logs SC branch and a receiver on the derived-metrics pipeline. The egress
			// filter stage runs after s2m has seen the logs, so it is the one that applies the drop filters of
			// signal-to-metrics rules with dropMatched.
			Expect(readPipelineExporters(pipelines, "logs/sc/default")).
				To(ConsistOf("dash0signaltometrics", "forward/logs-post-filter"))
			Expect(readPipelineReceivers(pipelines, "metrics/derived/default")).To(ContainElement("dash0signaltometrics"))
			Expect(readPipelineReceivers(pipelines, "logs/post-filter/default")).To(ConsistOf("forward/logs-post-filter"))
			Expect(readPipelineProcessors(pipelines, "logs/post-filter/default")).To(ContainElement("dash0filter/egress"))

			// The default dash0filter instances record spam counts through the default metric recorder.
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors["dash0filter/ingress"].(map[string]interface{})).
				To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder"))

			assertCollectorConfigStructurallyValid(collectorConfig, "deployment/all-on")
			assertNoDanglingPipelineComponents(collectorConfig, "deployment/all-on")
		})

		It("renders dash0signaltometrics tunables on the deployment logs path [SignalControl]", func() {
			sc := fullSC()
			sc.SignalToMetricsMaxTimeSeries = ptr.To(int32(50000))
			sc.SignalToMetricsFlushInterval = "30s"
			sc.SignalToMetricsCacheExpiration = "45s"
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl:     sc,
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			s2m := collectorConfig["connectors"].(map[string]interface{})["dash0signaltometrics"].(map[string]interface{})
			Expect(s2m["max_time_series"]).To(Equal(50000))
			Expect(s2m["metrics_flush_interval"]).To(Equal("30s"))
			Expect(s2m["cache_expiration"]).To(Equal("45s"))
		})

		It("wires per-branch spam filter and s2m on logs/sc/ns for namespaced multi-dataset exporters [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedMultiDatasetExporters(),
				SignalControl:     fullSC(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)
			connectors := collectorConfig["connectors"].(map[string]interface{})

			// Logs are routed per namespace/dataset branch.
			Expect(readPipelineExporters(pipelines, "logs/otlp-to-sc")).To(ContainElement("routing/logs"))

			b0 := namespace1 + "/0"
			Expect(connectors).To(HaveKey("dash0signaltometrics/ns/" + b0))
			Expect(connectors["dash0signaltometrics/ns/"+b0]).
				To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder/ns/"+b0))
			Expect(readPipelineProcessors(pipelines, "logs/sc/ns/"+b0)).To(ContainElements(
				"resource/signal_control_attributes/ns/"+b0, "dash0resource", "dash0filter/ns/"+b0+"/ingress"))
			Expect(readPipelineExporters(pipelines, "logs/sc/ns/"+b0)).
				To(ConsistOf("dash0signaltometrics/ns/"+b0, "forward/logs-post-filter/ns/"+b0))
			Expect(readPipelineProcessors(pipelines, "logs/post-filter/ns/"+b0)).
				To(ContainElement("dash0filter/ns/" + b0 + "/egress"))
			Expect(readPipelineReceivers(pipelines, "metrics/derived/ns/"+b0)).
				To(ContainElement("dash0signaltometrics/ns/" + b0))

			// The per-branch dash0filter instances record spam counts through their own per-branch metric recorder.
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors["dash0filter/ns/"+b0+"/ingress"]).To(Equal(map[string]interface{}{
				"signal_control_role":         "ingress",
				"signal_control_modes":        true,
				"apply_positive_filters_only": true,
				"metric_recorder":             "dash0metricrecorder/ns/" + b0,
				"default_dataset":             "ds-a",
			}))
			Expect(processors["dash0filter/ns/"+b0+"/egress"]).To(Equal(map[string]interface{}{
				"signal_control_role":  "egress",
				"signal_control_modes": true,
				"metric_recorder":      "dash0metricrecorder/ns/" + b0,
				"default_dataset":      "ds-a",
			}))

			assertCollectorConfigStructurallyValid(collectorConfig, "deployment/ns-multi-dataset")
			assertNoDanglingPipelineComponents(collectorConfig, "deployment/ns-multi-dataset")
		})

		It("wires s2m and the metric recorder independently of infrastructure metrics collection [SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestNamespacedMultiDatasetExporters(),
				SignalControl:     fullSC(),
				KubernetesInfrastructureMetricsCollectionEnabled: false,
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			// Unlike the cluster-metrics collector, this collector always has a metrics egress path, so the
			// derived-metrics pipeline and the counter drain do not depend on infrastructure metrics collection.
			b0 := namespace1 + "/0"
			connectors := topLevelComponentKeys(collectorConfig, "connectors")
			Expect(connectors).To(HaveKey("dash0signaltometrics/ns/" + b0))
			Expect(topLevelComponentKeys(collectorConfig, "extensions")).To(HaveKey("dash0metricrecorder/ns/" + b0))
			Expect(pipelines).To(HaveKey("metrics/derived/ns/" + b0))
			Expect(readPipelineReceivers(pipelines, "metrics/signal-control-counters/ns/"+b0)).
				To(ConsistOf("dash0metricrecorder/ns/" + b0))

			Expect(readPipelineProcessors(pipelines, "logs/sc/ns/"+b0)).To(ContainElement("dash0filter/ns/" + b0 + "/ingress"))
			processors := collectorConfig["processors"].(map[string]interface{})
			Expect(processors["dash0filter/ns/"+b0+"/ingress"].(map[string]interface{})).
				To(HaveKeyWithValue("metric_recorder", "dash0metricrecorder/ns/"+b0))

			assertCollectorConfigStructurallyValid(collectorConfig, "signal-control/infra-off")
			assertNoDanglingPipelineComponents(collectorConfig, "signal-control/infra-off")
		})

		It("keeps the logs spam filter but omits s2m when signalToMetrics is disabled [SignalControl]", func() {
			sc := fullSC()
			sc.SignalToMetricsEnabled = false
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl:     sc,
				KubernetesInfrastructureMetricsCollectionEnabled: true,
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)

			Expect(topLevelComponentKeys(collectorConfig, "connectors")).ToNot(HaveKey("dash0signaltometrics"))
			Expect(readPipelineReceivers(pipelines, "metrics/derived/default")).To(ConsistOf("dash0redmetrics"))
			Expect(readPipelineProcessors(pipelines, "logs/sc/default")).To(ContainElement("dash0filter/ingress"))
			Expect(readPipelineExporters(pipelines, "logs/sc/default")).To(ConsistOf("forward/logs-post-filter"))
			Expect(readPipelineProcessors(pipelines, "logs/post-filter/default")).To(ContainElement("dash0filter/egress"))

			assertNoDanglingPipelineComponents(collectorConfig, "deployment/s2m-off")
		})

		It("renders structurally valid configs with event collection across exporter/SC/infra combinations [SignalControl]", func() {
			exporterCases := map[string]otlpExporters{
				"single-default-dash0":          cmTestSingleDefaultOtlpExporter(),
				"mixed-default-with-namespaced": cmTestMixedDefaultOtlpExporters(),
				"mixed-default-no-namespaced":   cmTestMixedDefaultNoNamespacedExporters(),
				"namespaced-multi-dataset":      cmTestNamespacedMultiDatasetExporters(),
				"namespaced-passthrough-only":   cmTestNamespacedOtlpExporters(),
				"passthrough-only-default":      cmTestPassthroughOnlyDefaultExporters(),
			}
			scVariants := map[string]SignalControlConfig{
				"sc-off":  {Enabled: false},
				"sc-spam": {Enabled: true, SpamFilterEnabled: true, Endpoint: "dm:443", ApiEndpoint: "https://cp", Dataset: "default"},
				"sc-s2m":  {Enabled: true, SignalToMetricsEnabled: true, Endpoint: "dm:443", ApiEndpoint: "https://cp", Dataset: "default"},
				"sc-full": {Enabled: true, SpamFilterEnabled: true, SignalToMetricsEnabled: true, Endpoint: "dm:443", ApiEndpoint: "https://cp", Dataset: "default"},
			}
			for exName, exporters := range exporterCases {
				for scName, sc := range scVariants {
					for _, infra := range []bool{true, false} {
						config := &oTelColConfig{
							OperatorNamespace: OperatorNamespace,
							NamePrefix:        namePrefix,
							Exporters:         exporters,
							SignalControl:     sc,
							KubernetesInfrastructureMetricsCollectionEnabled: infra,
						}
						config.Images.SignalControlCollectorImage = "signal-control-collector:latest"
						if !config.signalControlGatewayActive() {
							// Without SignalControl or without any Dash0 exporter this collector is not deployed.
							continue
						}
						desc := fmt.Sprintf("signal-control/%s/%s/infra=%t", exName, scName, infra)
						cm, err := assembleSignalControlCollectorConfigMap(config, monitoredNamespaces, false)
						Expect(err).ToNot(HaveOccurred(), desc)
						collectorConfig := parseConfigMapContent(cm)
						assertCollectorConfigStructurallyValid(collectorConfig, desc)
						assertNoDanglingPipelineComponents(collectorConfig, desc)
					}
				}
			}
		})
	})

	Describe("configurable filtering of telemetry per namespace", func() {
		var filterTestConfigs []TableEntry
		for _, cmTypeDef := range configMapTypeDefinitions {
			filterTestConfigs = slices.Concat(filterTestConfigs, []TableEntry{

				Entry(fmt.Sprintf("[config map type: %s]: should render no filters if filter list is nil", cmTypeDef.cmType),
					filterTestConfig{
						configMapTypeDefinition: cmTypeDef,
						filters:                 nil,
						expectations: filterTestConfigExpectations{
							daemonset:  emptyFilterExpectations(),
							deployment: emptyFilterExpectations(),
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should render no filters if filter list is empty", cmTypeDef.cmType),
					filterTestConfig{
						configMapTypeDefinition: cmTypeDef,
						filters:                 []NamespacedFilter{},
						expectations: filterTestConfigExpectations{
							daemonset:  emptyFilterExpectations(),
							deployment: emptyFilterExpectations(),
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should render no filters if no filters are configured", cmTypeDef.cmType),
					filterTestConfig{
						configMapTypeDefinition: cmTypeDef,
						filters: []NamespacedFilter{
							{
								Namespace: namespace1,
								// no filters for this namespace
							},
							{
								Namespace: namespace2,
								// no filters for this namespace
							},
						},
						expectations: filterTestConfigExpectations{
							daemonset:  emptyFilterExpectations(),
							deployment: emptyFilterExpectations(),
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should filter traces/spans", cmTypeDef.cmType),
					createFilterTestForSingleObjectType(cmTypeDef,
						signalTypeTraces,
						objectTypeSpan,
						[]string{
							`attributes["http.route"] == "/ready"`,
							`attributes["http.route"] == "/metrics"`,
						},
						[]string{
							`attributes["express.type"] == "middleware"`,
							`attributes["express.type"] == "request_handler"`,
						},
					)),
				Entry(fmt.Sprintf("[config map type: %s]: should filter traces/span events", cmTypeDef.cmType),
					createFilterTestForSingleObjectType(cmTypeDef,
						signalTypeTraces,
						objectTypeSpanEvent,
						[]string{
							`attributes["grpc"] == true`,
							`IsMatch(name, ".*grpc.*")`,
						},
						[]string{
							`an ottl span event condition`,
							`another ottl span event condition`,
						},
					)),

				Entry(fmt.Sprintf("[config map type: %s]: should filter metrics/metrics", cmTypeDef.cmType),
					createFilterTestForSingleObjectType(cmTypeDef,
						signalTypeMetrics,
						objectTypeMetric,
						[]string{
							`name == "k8s.replicaset.available"`,
							`name == "k8s.replicaset.desired"`,
						},
						[]string{
							`type == METRIC_DATA_TYPE_HISTOGRAM`,
							`type == METRIC_DATA_TYPE_SUMMARY`,
						},
					)),
				Entry(fmt.Sprintf("[config map type: %s]: should filter metrics/data points", cmTypeDef.cmType),
					createFilterTestForSingleObjectType(cmTypeDef,
						signalTypeMetrics,
						objectTypeDataPoint,
						[]string{
							`metric.name == "some.metric" and value_int == 0`,
							`resource.attributes["service.name"] == "my_service_name"`,
						},
						[]string{
							`an ottl metric datapoint condition`,
							`another ottl metric datapoint condition`,
						},
					)),

				Entry(fmt.Sprintf("[config map type: %s]: should filter logs/log records", cmTypeDef.cmType),
					createFilterTestForSingleObjectType(cmTypeDef,
						signalTypeLogs,
						objectTypeLogRecord,
						[]string{
							`IsMatch(body, ".*password.*")`,
							`severity_number < SEVERITY_NUMBER_WARN`,
						},
						[]string{
							`an ottl log record condition`,
							`another ottl log record condition`,
						},
					)),

				Entry(fmt.Sprintf("[config map type: %s]: should filter profiles/profiles", cmTypeDef.cmType),
					createFilterTestForSingleObjectType(cmTypeDef,
						signalTypeProfiles,
						objectTypeProfile,
						[]string{
							`an ottl profile condition`,
							`another ottl profile condition`,
						},
						[]string{
							`a third ottl profile condition`,
							`a fourth ottl profile condition`,
						},
					)),

				Entry(fmt.Sprintf("[config map type: %s]: should apply trace filter to only one namespace", cmTypeDef.cmType),
					filterTestConfig{
						configMapTypeDefinition: cmTypeDef,
						filters: []NamespacedFilter{
							{
								Namespace: namespace1,
								Filter: dash0common.Filter{
									ErrorMode: dash0common.FilterTransformErrorModeIgnore,
									Traces: &dash0common.TraceFilter{
										SpanFilter:      []string{"span condition 1", "span condition 2"},
										SpanEventFilter: []string{"span event condition 1", "span event condition 2"},
									},
								},
							},
							{
								Namespace: namespace2,
								// no filters for this namespace
							},
						},
						expectations: filterTestConfigExpectations{
							daemonset: filterExpectations{
								signalsWithFilters:    []signalType{signalTypeTraces},
								signalsWithoutFilters: []signalType{signalTypeMetrics, signalTypeLogs, signalTypeProfiles},
								conditions: conditionExpectationsPerObjectType{
									signalTypeTraces: {
										objectTypeSpan: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (span condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (span condition 2)`,
										},
										objectTypeSpanEvent: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (span event condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (span event condition 2)`,
										},
									},
								},
							},
							deployment: emptyFilterExpectations(),
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should apply metric filter to only one namespace", cmTypeDef.cmType),
					filterTestConfig{
						configMapTypeDefinition: cmTypeDef,
						filters: []NamespacedFilter{
							{
								Namespace: namespace1,
								Filter: dash0common.Filter{
									ErrorMode: dash0common.FilterTransformErrorModeIgnore,
									Metrics: &dash0common.MetricFilter{
										MetricFilter:    []string{"metric condition 1", "metric condition 2"},
										DataPointFilter: []string{"data point condition 1", "data point condition 2"},
									},
								},
							},
							{
								Namespace: namespace2,
								// no filters for this namespace
							},
						},
						expectations: filterTestConfigExpectations{
							daemonset: filterExpectations{
								signalsWithFilters:    []signalType{signalTypeMetrics},
								signalsWithoutFilters: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								conditions: conditionExpectationsPerObjectType{
									signalTypeMetrics: {
										objectTypeMetric: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 2)`,
										},
										objectTypeDataPoint: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (data point condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (data point condition 2)`,
										},
									},
								},
							},
							deployment: filterExpectations{
								signalsWithFilters:    []signalType{signalTypeMetrics},
								signalsWithoutFilters: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								conditions: conditionExpectationsPerObjectType{
									signalTypeMetrics: {
										objectTypeMetric: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 2)`,
										},
										objectTypeDataPoint: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (data point condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (data point condition 2)`,
										},
									},
								},
							},
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should apply log filter to only one namespace", cmTypeDef.cmType),
					filterTestConfig{
						configMapTypeDefinition: cmTypeDef,
						filters: []NamespacedFilter{
							{
								Namespace: namespace1,
								Filter: dash0common.Filter{
									ErrorMode: dash0common.FilterTransformErrorModeIgnore,
									Logs: &dash0common.LogFilter{
										LogRecordFilter: []string{"log record condition 1", "log record condition 2"},
									},
								},
							},
							{
								Namespace: namespace2,
								// no filters for this namespace
							},
						},
						expectations: filterTestConfigExpectations{
							daemonset: filterExpectations{
								signalsWithFilters:    []signalType{signalTypeLogs},
								signalsWithoutFilters: []signalType{signalTypeTraces, signalTypeMetrics, signalTypeProfiles},
								conditions: conditionExpectationsPerObjectType{
									signalTypeLogs: {
										objectTypeLogRecord: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (log record condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (log record condition 2)`,
										},
									},
								},
							},
							deployment: emptyFilterExpectations(),
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should apply filters for all signals to only one namespace", cmTypeDef.cmType),
					filterTestConfig{
						configMapTypeDefinition: cmTypeDef,
						profilingEnabled:        true,
						filters: []NamespacedFilter{
							{
								Namespace: namespace1,
								Filter: dash0common.Filter{
									ErrorMode: dash0common.FilterTransformErrorModeIgnore,
									Traces: &dash0common.TraceFilter{
										SpanFilter:      []string{"span condition 1", "span condition 2"},
										SpanEventFilter: []string{"span event condition 1", "span event condition 2"},
									},
									Metrics: &dash0common.MetricFilter{
										MetricFilter:    []string{"metric condition 1", "metric condition 2"},
										DataPointFilter: []string{"data point condition 1", "data point condition 2"},
									},
									Logs: &dash0common.LogFilter{
										LogRecordFilter: []string{"log record condition 1", "log record condition 2"},
									},
									Profiles: &dash0common.ProfileFilter{
										ProfileFilter: []string{"profile condition 1", "profile condition 2"},
									},
								},
							},
							{
								Namespace: namespace2,
								// no filters for this namespace
							},
						},
						expectations: filterTestConfigExpectations{
							daemonset: filterExpectations{
								signalsWithFilters:    []signalType{signalTypeTraces, signalTypeMetrics, signalTypeLogs, signalTypeProfiles},
								signalsWithoutFilters: nil,
								conditions: conditionExpectationsPerObjectType{
									signalTypeTraces: {
										objectTypeSpan: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (span condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (span condition 2)`,
										},
										objectTypeSpanEvent: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (span event condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (span event condition 2)`,
										},
									},
									signalTypeMetrics: {
										objectTypeMetric: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 2)`,
										},
										objectTypeDataPoint: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (data point condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (data point condition 2)`,
										},
									},
									signalTypeLogs: {
										objectTypeLogRecord: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (log record condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (log record condition 2)`,
										},
									},
									signalTypeProfiles: {
										objectTypeProfile: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (profile condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (profile condition 2)`,
										},
									},
								},
							},
							deployment: filterExpectations{
								signalsWithFilters:    []signalType{signalTypeMetrics},
								signalsWithoutFilters: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								conditions: conditionExpectationsPerObjectType{
									signalTypeMetrics: {
										objectTypeMetric: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 2)`,
										},
										objectTypeDataPoint: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (data point condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (data point condition 2)`,
										},
									},
								},
							},
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should render cluster-wide filters without a namespace check",
					cmTypeDef.cmType),
					filterTestConfig{
						configMapTypeDefinition: cmTypeDef,
						profilingEnabled:        true,
						globalFilter: &dash0common.Filter{
							ErrorMode: dash0common.FilterTransformErrorModeIgnore,
							Traces: &dash0common.TraceFilter{
								SpanFilter:      []string{"global span condition"},
								SpanEventFilter: []string{"global span event condition"},
							},
							Metrics: &dash0common.MetricFilter{
								MetricFilter:    []string{"global metric condition"},
								DataPointFilter: []string{"global data point condition"},
							},
							Logs: &dash0common.LogFilter{
								LogRecordFilter: []string{"global log record condition"},
							},
							Profiles: &dash0common.ProfileFilter{
								ProfileFilter: []string{"global profile condition"},
							},
						},
						expectations: filterTestConfigExpectations{
							daemonset: filterExpectations{
								signalsWithFilters: allSignals(),
								conditions: conditionExpectationsPerObjectType{
									signalTypeTraces: {
										objectTypeSpan:      []string{"global span condition"},
										objectTypeSpanEvent: []string{"global span event condition"},
									},
									signalTypeMetrics: {
										objectTypeMetric:    []string{"global metric condition"},
										objectTypeDataPoint: []string{"global data point condition"},
									},
									signalTypeLogs: {
										objectTypeLogRecord: []string{"global log record condition"},
									},
									signalTypeProfiles: {
										objectTypeProfile: []string{"global profile condition"},
									},
								},
							},
							deployment: filterExpectations{
								signalsWithFilters:    []signalType{signalTypeMetrics},
								signalsWithoutFilters: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								conditions: conditionExpectationsPerObjectType{
									signalTypeMetrics: {
										objectTypeMetric:    []string{"global metric condition"},
										objectTypeDataPoint: []string{"global data point condition"},
									},
								},
							},
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should render cluster-wide filters after namespaced filters",
					cmTypeDef.cmType),
					filterTestConfig{
						configMapTypeDefinition: cmTypeDef,
						filters: []NamespacedFilter{
							{
								Namespace: namespace1,
								Filter: dash0common.Filter{
									ErrorMode: dash0common.FilterTransformErrorModeIgnore,
									Metrics: &dash0common.MetricFilter{
										MetricFilter: []string{"metric condition 1"},
									},
								},
							},
							{
								Namespace: namespace2,
								Filter: dash0common.Filter{
									ErrorMode: dash0common.FilterTransformErrorModeIgnore,
									Metrics: &dash0common.MetricFilter{
										MetricFilter: []string{"metric condition 2"},
									},
								},
							},
						},
						globalFilter: &dash0common.Filter{
							ErrorMode: dash0common.FilterTransformErrorModeIgnore,
							Metrics: &dash0common.MetricFilter{
								MetricFilter: []string{"global metric condition"},
							},
						},
						expectations: filterTestConfigExpectations{
							daemonset: filterExpectations{
								signalsWithFilters: []signalType{signalTypeMetrics},
								signalsWithoutFilters: []signalType{
									signalTypeTraces,
									signalTypeLogs,
									signalTypeProfiles,
								},
								conditions: conditionExpectationsPerObjectType{
									signalTypeMetrics: {
										objectTypeMetric: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-2" and (metric condition 2)`,
											"global metric condition",
										},
									},
								},
							},
							deployment: filterExpectations{
								signalsWithFilters: []signalType{signalTypeMetrics},
								signalsWithoutFilters: []signalType{
									signalTypeTraces,
									signalTypeLogs,
									signalTypeProfiles,
								},
								conditions: conditionExpectationsPerObjectType{
									signalTypeMetrics: {
										objectTypeMetric: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 1)`,
											`resource.attributes["k8s.namespace.name"] == "namespace-2" and (metric condition 2)`,
											"global metric condition",
										},
									},
								},
							},
						},
					}),

				Entry(fmt.Sprintf(
					"[config map type: %s]: should render no cluster-wide profile filters if profiling is disabled",
					cmTypeDef.cmType),
					filterTestConfig{
						configMapTypeDefinition: cmTypeDef,
						profilingEnabled:        false,
						globalFilter: &dash0common.Filter{
							ErrorMode: dash0common.FilterTransformErrorModeIgnore,
							Profiles: &dash0common.ProfileFilter{
								ProfileFilter: []string{"global profile condition"},
							},
						},
						expectations: filterTestConfigExpectations{
							daemonset:  emptyFilterExpectations(),
							deployment: emptyFilterExpectations(),
						},
					}),

				Entry(fmt.Sprintf(
					"[config map type: %s]: should render the most severe error mode on the filter processors",
					cmTypeDef.cmType),
					filterTestConfig{
						configMapTypeDefinition: cmTypeDef,
						filters: []NamespacedFilter{
							{
								Namespace: namespace1,
								Filter: dash0common.Filter{
									ErrorMode: dash0common.FilterTransformErrorModeSilent,
									Metrics: &dash0common.MetricFilter{
										MetricFilter: []string{"metric condition 1"},
									},
								},
							},
						},
						globalFilter: &dash0common.Filter{
							ErrorMode: dash0common.FilterTransformErrorModePropagate,
							Metrics: &dash0common.MetricFilter{
								MetricFilter: []string{"global metric condition"},
							},
						},
						expectations: filterTestConfigExpectations{
							daemonset: filterExpectations{
								signalsWithFilters: []signalType{signalTypeMetrics},
								signalsWithoutFilters: []signalType{
									signalTypeTraces,
									signalTypeLogs,
									signalTypeProfiles,
								},
								errorMode: dash0common.FilterTransformErrorModePropagate,
								conditions: conditionExpectationsPerObjectType{
									signalTypeMetrics: {
										objectTypeMetric: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 1)`,
											"global metric condition",
										},
									},
								},
							},
							deployment: filterExpectations{
								signalsWithFilters: []signalType{signalTypeMetrics},
								signalsWithoutFilters: []signalType{
									signalTypeTraces,
									signalTypeLogs,
									signalTypeProfiles,
								},
								errorMode: dash0common.FilterTransformErrorModePropagate,
								conditions: conditionExpectationsPerObjectType{
									signalTypeMetrics: {
										objectTypeMetric: []string{
											`resource.attributes["k8s.namespace.name"] == "namespace-1" and (metric condition 1)`,
											"global metric condition",
										},
									},
								},
							},
						},
					}),

				//
			})
		}

		DescribeTable("filter telemetry", func(testConfig filterTestConfig) {
			configMap, err := testConfig.assembleConfigMapFunction(
				&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: true,
					ProfilingEnabled: testConfig.profilingEnabled,
					GlobalFilter:     testConfig.globalFilter,
				},
				monitoredNamespaces,
				testConfig.filters,
				nil,
				false,
			)
			Expect(err).ToNot(HaveOccurred())

			var expectations filterExpectations
			switch testConfig.cmType {
			case configMapTypeDaemonSet:
				expectations = testConfig.expectations.daemonset
			case configMapTypeDeployment:
				expectations = testConfig.expectations.deployment
			}

			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)
			for _, signal := range expectations.signalsWithFilters {
				filterProcessorName := fmt.Sprintf("filter/%s/custom_telemetry_filter", signal)
				filterProcessorRaw := ReadFromMap(
					collectorConfig,
					[]string{"processors", filterProcessorName},
				)
				Expect(filterProcessorRaw).ToNot(BeNil(),
					fmt.Sprintf("expected filter processor %s to exist, but it didn't", filterProcessorName))
				filterProcessor := filterProcessorRaw.(map[string]any)
				expectedErrorMode := expectations.errorMode
				if expectedErrorMode == "" {
					expectedErrorMode = dash0common.FilterTransformErrorModeIgnore
				}
				Expect(filterProcessor["error_mode"]).To(BeEquivalentTo(expectedErrorMode))

				for objectType, expectedConditionsForObjectType := range expectations.conditions[signal] {
					hasExpectedConditions := false
					if len(expectedConditionsForObjectType) > 0 {
						hasExpectedConditions = true
					}
					filterConditionsRaw := ReadFromMap(filterProcessor, []string{string(signal), string(objectType)})
					Expect(filterConditionsRaw).ToNot(BeNil(),
						"expected %d filter conditions but there were none for signal \"%s\" and object type \"%s\"",
						len(expectedConditionsForObjectType), signal, objectType)
					actualFilterConditions := filterConditionsRaw.([]any)
					Expect(actualFilterConditions).To(HaveLen(len(expectedConditionsForObjectType)))
					for i, expectedCondition := range expectedConditionsForObjectType {
						Expect(actualFilterConditions[i]).To(Equal(expectedCondition))
					}
					if !hasExpectedConditions {
						Fail(
							fmt.Sprintf(
								"expected conditions are empty for signal %s and object type %s, although there should "+
									"be conditions for this combination of signal type and object type; this is "+
									"probably an error in the test config for this test case",
								signal,
								objectType,
							))
					}
				}

				commonProcessorsProcessors := readPipelineProcessors(pipelines, fmt.Sprintf("%s/common-processors", signal))
				Expect(commonProcessorsProcessors).To(ContainElements(filterProcessorName))
			}

			for _, signal := range expectations.signalsWithoutFilters {
				filterProcessorName := fmt.Sprintf("filter/%s/custom_telemetry_filter", signal)
				filterProcessorRaw := ReadFromMap(
					collectorConfig,
					[]string{"processors", filterProcessorName},
				)
				Expect(filterProcessorRaw).To(BeNil(),
					fmt.Sprintf("expected filter processor %s to be nil, but it wasn't", filterProcessorName))

				verifyProcessorDoesNotAppearInAnyPipeline(
					collectorConfig,
					filterProcessorName,
				)
			}
		}, filterTestConfigs)

		type filterErrorModeTestConfig struct {
			errorModes      []dash0common.FilterTransformErrorMode
			globalErrorMode *dash0common.FilterTransformErrorMode
			expected        dash0common.FilterTransformErrorMode
		}

		DescribeTable("filter processor should use the most severe error mode", func(testConfig filterErrorModeTestConfig) {
			filters := make([]NamespacedFilter, 0, len(testConfig.errorModes))
			for _, errorMode := range testConfig.errorModes {
				filters = append(filters, NamespacedFilter{
					Namespace: namespace1,
					Filter: dash0common.Filter{
						ErrorMode: errorMode,
						Traces: &dash0common.TraceFilter{
							SpanFilter: []string{
								"condition",
							},
						},
					},
				})
			}
			var globalFilter *dash0common.Filter
			if testConfig.globalErrorMode != nil {
				globalFilter = &dash0common.Filter{
					ErrorMode: *testConfig.globalErrorMode,
					Traces: &dash0common.TraceFilter{
						SpanFilter: []string{
							"global condition",
						},
					},
				}
			}
			result := aggregateCustomFilters(filters, globalFilter)
			Expect(result.ErrorMode).To(Equal(testConfig.expected))

		},
			Entry("no error mode provided", filterErrorModeTestConfig{
				errorModes: nil,
				expected:   dash0common.FilterTransformErrorModeIgnore,
			}),
			Entry("single error mode is used", filterErrorModeTestConfig{
				errorModes: []dash0common.FilterTransformErrorMode{dash0common.FilterTransformErrorModeSilent},
				expected:   dash0common.FilterTransformErrorModeSilent,
			}),
			Entry("most severe error mode is used", filterErrorModeTestConfig{
				errorModes: []dash0common.FilterTransformErrorMode{
					dash0common.FilterTransformErrorModeSilent,
					dash0common.FilterTransformErrorModeIgnore,
					dash0common.FilterTransformErrorModePropagate,
				},
				expected: dash0common.FilterTransformErrorModePropagate,
			}),
			Entry("error mode of the global filter is used", filterErrorModeTestConfig{
				errorModes:      nil,
				globalErrorMode: new(dash0common.FilterTransformErrorModeSilent),
				expected:        dash0common.FilterTransformErrorModeSilent,
			}),
			Entry("most severe error mode of namespaced and global filters is used", filterErrorModeTestConfig{
				errorModes: []dash0common.FilterTransformErrorMode{
					dash0common.FilterTransformErrorModeSilent,
				},
				globalErrorMode: new(dash0common.FilterTransformErrorModePropagate),
				expected:        dash0common.FilterTransformErrorModePropagate,
			}),
			Entry("most severe error mode is used when the namespaced filter is more severe", filterErrorModeTestConfig{
				errorModes: []dash0common.FilterTransformErrorMode{
					dash0common.FilterTransformErrorModePropagate,
				},
				globalErrorMode: new(dash0common.FilterTransformErrorModeSilent),
				expected:        dash0common.FilterTransformErrorModePropagate,
			}),
		)

		It("should aggregate log record conditions from log_record and the deprecated log_records", func() {
			result := aggregateCustomFilters(
				[]NamespacedFilter{
					{
						Namespace: namespace1,
						Filter: dash0common.Filter{
							Logs: &dash0common.LogFilter{
								LogRecordFilter:           []string{"condition 1"},
								DeprecatedLogRecordFilter: []string{"condition 2"},
							},
						},
					},
					{
						Namespace: namespace2,
						Filter: dash0common.Filter{
							Logs: &dash0common.LogFilter{
								DeprecatedLogRecordFilter: []string{"condition 3"},
							},
						},
					},
				},
				&dash0common.Filter{
					Logs: &dash0common.LogFilter{
						LogRecordFilter:           []string{"global condition 1"},
						DeprecatedLogRecordFilter: []string{"global condition 2"},
					},
				},
			)
			Expect(result.LogRecordConditions).To(Equal([]string{
				`resource.attributes["k8s.namespace.name"] == "namespace-1" and (condition 1)`,
				`resource.attributes["k8s.namespace.name"] == "namespace-1" and (condition 2)`,
				`resource.attributes["k8s.namespace.name"] == "namespace-2" and (condition 3)`,
				"global condition 1",
				"global condition 2",
			}))
		})
	})

	Describe("configurable transformation of telemetry per namespace", func() {
		var transformTestConfigs []TableEntry
		for _, cmTypeDef := range configMapTypeDefinitions {
			transformTestConfigs = slices.Concat(transformTestConfigs, []TableEntry{

				Entry(fmt.Sprintf("[config map type: %s]: should render no transforms if transform list is nil", cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						transforms:              nil,
						expectations: transformTestConfigExpectations{
							daemonset:  emptyTransformExpectations(),
							deployment: emptyTransformExpectations(),
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should render no transforms if transform list is empty", cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						transforms:              []NamespacedTransform{},
						expectations: transformTestConfigExpectations{
							daemonset:  emptyTransformExpectations(),
							deployment: emptyTransformExpectations(),
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should render no transforms if no transforms are configured", cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						transforms: []NamespacedTransform{
							{
								Namespace: namespace1,
								// no transforms for this namespace
							},
							{
								Namespace: namespace2,
								// no transforms for this namespace
							},
						},
						expectations: transformTestConfigExpectations{
							daemonset:  emptyTransformExpectations(),
							deployment: emptyTransformExpectations(),
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should transform traces", cmTypeDef.cmType),
					createTransformTestForSingleObjectType(cmTypeDef,
						signalTypeTraces,
						[]string{"statement 1", "statement 2"},
						[]string{"statement 3", "statement 4"},
					)),

				Entry(fmt.Sprintf("[config map type: %s]: should transform metrics", cmTypeDef.cmType),
					createTransformTestForSingleObjectType(cmTypeDef,
						signalTypeMetrics,
						[]string{"statement 1", "statement 2"},
						[]string{"statement 3", "statement 4"},
					)),

				Entry(fmt.Sprintf("[config map type: %s]: should transform logs", cmTypeDef.cmType),
					createTransformTestForSingleObjectType(cmTypeDef,
						signalTypeLogs,
						[]string{"statement 1", "statement 2"},
						[]string{"statement 3", "statement 4"},
					)),

				Entry(fmt.Sprintf("[config map type: %s]: should transform profiles", cmTypeDef.cmType),
					createTransformTestForSingleObjectType(cmTypeDef,
						signalTypeProfiles,
						[]string{"statement 1", "statement 2"},
						[]string{"statement 3", "statement 4"},
					)),

				Entry(fmt.Sprintf("[config map type: %s]: should apply trace transform to only one namespace", cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						transforms: []NamespacedTransform{
							{
								Namespace: namespace1,
								Transform: dash0common.NormalizedTransformSpec{
									ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
									Traces: []dash0common.NormalizedTransformGroup{
										{Statements: []string{"statement 1"}},
										{Statements: []string{"statement 2"}},
									},
								},
							},
							{
								Namespace: namespace2,
								// no transforms for this namespace
							},
						},
						expectations: transformTestConfigExpectations{
							daemonset: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeTraces},
								signalsWithoutTransforms: []signalType{signalTypeMetrics, signalTypeLogs, signalTypeProfiles},
								groups: groupExpectationsPerSignalType{
									signalTypeTraces: []groupExpectations{
										{
											statements: []string{"statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"statement 2"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
									},
								},
							},
							deployment: emptyTransformExpectations(),
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should apply metric transform to only one namespace", cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						transforms: []NamespacedTransform{
							{
								Namespace: namespace1,
								Transform: dash0common.NormalizedTransformSpec{
									ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
									Metrics: []dash0common.NormalizedTransformGroup{
										{Statements: []string{"statement 1"}},
										{Statements: []string{"statement 2"}},
									},
								},
							},
							{
								Namespace: namespace2,
								// no transforms for this namespace
							},
						},
						expectations: transformTestConfigExpectations{
							daemonset: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeMetrics},
								signalsWithoutTransforms: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								groups: groupExpectationsPerSignalType{
									signalTypeMetrics: {
										{
											statements: []string{"statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"statement 2"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
									},
								},
							},
							deployment: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeMetrics},
								signalsWithoutTransforms: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								groups: groupExpectationsPerSignalType{
									signalTypeMetrics: []groupExpectations{
										{
											statements: []string{"statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"statement 2"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
									},
								},
							},
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should apply log transform to only one namespace", cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						transforms: []NamespacedTransform{
							{
								Namespace: namespace2,
								Transform: dash0common.NormalizedTransformSpec{
									ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
									Logs: []dash0common.NormalizedTransformGroup{
										{Statements: []string{"statement 1"}},
										{Statements: []string{"statement 2"}},
									},
								},
							},
							{
								Namespace: namespace1,
								// no transforms for this namespace
							},
						},
						expectations: transformTestConfigExpectations{
							daemonset: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeLogs},
								signalsWithoutTransforms: []signalType{signalTypeTraces, signalTypeMetrics, signalTypeProfiles},
								groups: groupExpectationsPerSignalType{
									signalTypeLogs: []groupExpectations{
										{
											statements: []string{"statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-2"`,
											},
										},
										{
											statements: []string{"statement 2"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-2"`,
											},
										},
									},
								},
							},
							deployment: emptyTransformExpectations(),
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should apply transforms for all signals to only one namespace", cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						profilingEnabled:        true,
						transforms: []NamespacedTransform{
							{
								Namespace: namespace1,
								Transform: dash0common.NormalizedTransformSpec{
									ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
									Traces: []dash0common.NormalizedTransformGroup{
										{Statements: []string{"trace statement 1"}},
										{Statements: []string{"trace statement 2"}},
									},
									Metrics: []dash0common.NormalizedTransformGroup{
										{Statements: []string{"metric statement 1"}},
										{Statements: []string{"metric statement 2"}},
									},
									Logs: []dash0common.NormalizedTransformGroup{
										{Statements: []string{"log statement 1"}},
										{Statements: []string{"log statement 2"}},
									},
									Profiles: []dash0common.NormalizedTransformGroup{
										{Statements: []string{"profile statement 1"}},
										{Statements: []string{"profile statement 2"}},
									},
								},
							},
							{
								Namespace: namespace2,
								// no transforms for this namespace
							},
						},
						expectations: transformTestConfigExpectations{
							daemonset: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeTraces, signalTypeMetrics, signalTypeLogs, signalTypeProfiles},
								signalsWithoutTransforms: nil,
								groups: groupExpectationsPerSignalType{
									signalTypeTraces: []groupExpectations{
										{
											statements: []string{"trace statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"trace statement 2"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
									},
									signalTypeMetrics: []groupExpectations{
										{
											statements: []string{"metric statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"metric statement 2"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
									},
									signalTypeLogs: []groupExpectations{
										{
											statements: []string{"log statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"log statement 2"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
									},
									signalTypeProfiles: []groupExpectations{
										{
											statements: []string{"profile statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"profile statement 2"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
									},
								},
							},
							deployment: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeMetrics},
								signalsWithoutTransforms: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								groups: groupExpectationsPerSignalType{
									signalTypeMetrics: {
										{
											statements: []string{"metric statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"metric statement 2"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
									},
								},
							},
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should AND-prepend the namespace condition to a single existing condition per signal", cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						profilingEnabled:        true,
						transforms: []NamespacedTransform{
							{
								Namespace: namespace1,
								Transform: dash0common.NormalizedTransformSpec{
									ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
									Traces: []dash0common.NormalizedTransformGroup{
										{
											Conditions: []string{`attributes["http.status_code"] >= 500`},
											Statements: []string{"trace statement 1"},
										},
									},
									Metrics: []dash0common.NormalizedTransformGroup{
										{
											Conditions: []string{`name == "system.cpu.usage"`},
											Statements: []string{"metric statement 1"},
										},
									},
									Logs: []dash0common.NormalizedTransformGroup{
										{
											Conditions: []string{`severity_number >= SEVERITY_NUMBER_WARN`},
											Statements: []string{"log statement 1"},
										},
									},
									Profiles: []dash0common.NormalizedTransformGroup{
										{
											Conditions: []string{`attributes["profile.kind"] == "cpu"`},
											Statements: []string{"profile statement 1"},
										},
									},
								},
							},
						},
						expectations: transformTestConfigExpectations{
							daemonset: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeTraces, signalTypeMetrics, signalTypeLogs, signalTypeProfiles},
								signalsWithoutTransforms: nil,
								groups: groupExpectationsPerSignalType{
									signalTypeTraces: []groupExpectations{
										{
											statements: []string{"trace statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1" and (attributes["http.status_code"] >= 500)`,
											},
										},
									},
									signalTypeMetrics: []groupExpectations{
										{
											statements: []string{"metric statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1" and (name == "system.cpu.usage")`,
											},
										},
									},
									signalTypeLogs: []groupExpectations{
										{
											statements: []string{"log statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1" and (severity_number >= SEVERITY_NUMBER_WARN)`,
											},
										},
									},
									signalTypeProfiles: []groupExpectations{
										{
											statements: []string{"profile statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1" and (attributes["profile.kind"] == "cpu")`,
											},
										},
									},
								},
							},
							deployment: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeMetrics},
								signalsWithoutTransforms: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								groups: groupExpectationsPerSignalType{
									signalTypeMetrics: []groupExpectations{
										{
											statements: []string{"metric statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1" and (name == "system.cpu.usage")`,
											},
										},
									},
								},
							},
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should AND-prepend the namespace condition to each of multiple existing conditions", cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						transforms: []NamespacedTransform{
							{
								Namespace: namespace1,
								Transform: dash0common.NormalizedTransformSpec{
									ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
									Metrics: []dash0common.NormalizedTransformGroup{
										{
											Conditions: []string{
												`name == "system.cpu.usage"`,
												`name == "system.memory.usage"`,
											},
											Statements: []string{"metric statement 1"},
										},
									},
								},
							},
						},
						expectations: transformTestConfigExpectations{
							daemonset: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeMetrics},
								signalsWithoutTransforms: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								groups: groupExpectationsPerSignalType{
									signalTypeMetrics: []groupExpectations{
										{
											statements: []string{"metric statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1" and (name == "system.cpu.usage")`,
												`resource.attributes["k8s.namespace.name"] == "namespace-1" and (name == "system.memory.usage")`,
											},
										},
									},
								},
							},
							deployment: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeMetrics},
								signalsWithoutTransforms: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								groups: groupExpectationsPerSignalType{
									signalTypeMetrics: []groupExpectations{
										{
											statements: []string{"metric statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1" and (name == "system.cpu.usage")`,
												`resource.attributes["k8s.namespace.name"] == "namespace-1" and (name == "system.memory.usage")`,
											},
										},
									},
								},
							},
						},
					}),

				Entry(fmt.Sprintf("[config map type: %s]: should mix groups with and without existing conditions across namespaces", cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						transforms: []NamespacedTransform{
							{
								Namespace: namespace1,
								Transform: dash0common.NormalizedTransformSpec{
									ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
									Metrics: []dash0common.NormalizedTransformGroup{
										{
											Conditions: []string{`name == "system.cpu.usage"`},
											Statements: []string{"metric statement 1"},
										},
										{
											// no user-defined conditions on this group
											Statements: []string{"metric statement 2"},
										},
									},
								},
							},
							{
								Namespace: namespace2,
								Transform: dash0common.NormalizedTransformSpec{
									ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
									Metrics: []dash0common.NormalizedTransformGroup{
										{
											Conditions: []string{
												`name == "http.server.duration"`,
												`name == "http.client.duration"`,
											},
											Statements: []string{"metric statement 3"},
										},
									},
								},
							},
						},
						expectations: transformTestConfigExpectations{
							daemonset: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeMetrics},
								signalsWithoutTransforms: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								groups: groupExpectationsPerSignalType{
									signalTypeMetrics: []groupExpectations{
										{
											statements: []string{"metric statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1" and (name == "system.cpu.usage")`,
											},
										},
										{
											statements: []string{"metric statement 2"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"metric statement 3"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-2" and (name == "http.server.duration")`,
												`resource.attributes["k8s.namespace.name"] == "namespace-2" and (name == "http.client.duration")`,
											},
										},
									},
								},
							},
							deployment: transformExpectations{
								signalsWithTransforms:    []signalType{signalTypeMetrics},
								signalsWithoutTransforms: []signalType{signalTypeTraces, signalTypeLogs, signalTypeProfiles},
								groups: groupExpectationsPerSignalType{
									signalTypeMetrics: []groupExpectations{
										{
											statements: []string{"metric statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1" and (name == "system.cpu.usage")`,
											},
										},
										{
											statements: []string{"metric statement 2"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"metric statement 3"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-2" and (name == "http.server.duration")`,
												`resource.attributes["k8s.namespace.name"] == "namespace-2" and (name == "http.client.duration")`,
											},
										},
									},
								},
							},
						},
					}),

				Entry(fmt.Sprintf(
					"[config map type: %s]: should render cluster-wide transforms without a namespace condition",
					cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						profilingEnabled:        true,
						globalTransform: &dash0common.NormalizedTransformSpec{
							ErrorMode: new(dash0common.FilterTransformErrorModeIgnore),
							Traces: []dash0common.NormalizedTransformGroup{
								{Statements: []string{"global span statement"}},
							},
							Metrics: []dash0common.NormalizedTransformGroup{
								{Statements: []string{"global metric statement"}},
							},
							Logs: []dash0common.NormalizedTransformGroup{
								{Statements: []string{"global log statement"}},
							},
							Profiles: []dash0common.NormalizedTransformGroup{
								{Statements: []string{"global profile statement"}},
							},
						},
						expectations: transformTestConfigExpectations{
							daemonset: transformExpectations{
								signalsWithTransforms: allSignals(),
								groups: groupExpectationsPerSignalType{
									signalTypeTraces: {
										{statements: []string{"global span statement"}},
									},
									signalTypeMetrics: {
										{statements: []string{"global metric statement"}},
									},
									signalTypeLogs: {
										{statements: []string{"global log statement"}},
									},
									signalTypeProfiles: {
										{statements: []string{"global profile statement"}},
									},
								},
							},
							deployment: transformExpectations{
								signalsWithTransforms: []signalType{signalTypeMetrics},
								signalsWithoutTransforms: []signalType{
									signalTypeTraces,
									signalTypeLogs,
									signalTypeProfiles,
								},
								groups: groupExpectationsPerSignalType{
									signalTypeMetrics: {
										{statements: []string{"global metric statement"}},
									},
								},
							},
						},
					}),

				Entry(fmt.Sprintf(
					"[config map type: %s]: should render cluster-wide transforms after namespaced transforms",
					cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						transforms: []NamespacedTransform{
							{
								Namespace: namespace1,
								Transform: dash0common.NormalizedTransformSpec{
									ErrorMode: new(dash0common.FilterTransformErrorModeIgnore),
									Metrics: []dash0common.NormalizedTransformGroup{
										{Statements: []string{"metric statement 1"}},
									},
								},
							},
						},
						globalTransform: &dash0common.NormalizedTransformSpec{
							ErrorMode: new(dash0common.FilterTransformErrorModeIgnore),
							Metrics: []dash0common.NormalizedTransformGroup{
								{
									Conditions: []string{`name == "http.server.duration"`},
									Statements: []string{"global metric statement"},
								},
							},
						},
						expectations: transformTestConfigExpectations{
							daemonset: transformExpectations{
								signalsWithTransforms: []signalType{signalTypeMetrics},
								signalsWithoutTransforms: []signalType{
									signalTypeTraces,
									signalTypeLogs,
									signalTypeProfiles,
								},
								groups: groupExpectationsPerSignalType{
									signalTypeMetrics: {
										{
											statements: []string{"metric statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"global metric statement"},
											conditions: []string{`name == "http.server.duration"`},
										},
									},
								},
							},
							deployment: transformExpectations{
								signalsWithTransforms: []signalType{signalTypeMetrics},
								signalsWithoutTransforms: []signalType{
									signalTypeTraces,
									signalTypeLogs,
									signalTypeProfiles,
								},
								groups: groupExpectationsPerSignalType{
									signalTypeMetrics: {
										{
											statements: []string{"metric statement 1"},
											conditions: []string{
												`resource.attributes["k8s.namespace.name"] == "namespace-1"`,
											},
										},
										{
											statements: []string{"global metric statement"},
											conditions: []string{`name == "http.server.duration"`},
										},
									},
								},
							},
						},
					}),

				Entry(fmt.Sprintf(
					"[config map type: %s]: should render no cluster-wide profile transforms if profiling is disabled",
					cmTypeDef.cmType),
					transformTestConfig{
						configMapTypeDefinition: cmTypeDef,
						profilingEnabled:        false,
						globalTransform: &dash0common.NormalizedTransformSpec{
							ErrorMode: new(dash0common.FilterTransformErrorModeIgnore),
							Profiles: []dash0common.NormalizedTransformGroup{
								{Statements: []string{"global profile statement"}},
							},
						},
						expectations: transformTestConfigExpectations{
							daemonset:  emptyTransformExpectations(),
							deployment: emptyTransformExpectations(),
						},
					}),

				//
			})
		}

		DescribeTable("transform telemetry", func(testConfig transformTestConfig) {
			configMap, err := testConfig.assembleConfigMapFunction(
				&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: true,
					ProfilingEnabled:          testConfig.profilingEnabled,
					GlobalNormalizedTransform: testConfig.globalTransform,
				},
				monitoredNamespaces,
				nil,
				testConfig.transforms,
				false,
			)
			Expect(err).ToNot(HaveOccurred())

			var expectations transformExpectations
			switch testConfig.cmType {
			case configMapTypeDaemonSet:
				expectations = testConfig.expectations.daemonset
			case configMapTypeDeployment:
				expectations = testConfig.expectations.deployment
			}

			collectorConfig := parseConfigMapContent(configMap)
			pipelines := readPipelines(collectorConfig)
			for _, signal := range expectations.signalsWithTransforms {
				transformProcessorName := fmt.Sprintf("transform/%s/custom_telemetry_transform", signal)
				transformProcessorRaw := ReadFromMap(
					collectorConfig,
					[]string{"processors", transformProcessorName},
				)
				Expect(transformProcessorRaw).ToNot(BeNil(),
					fmt.Sprintf("expected transform processor %s to exist, but it didn't", transformProcessorName))
				transformProcessor := transformProcessorRaw.(map[string]any)
				Expect(transformProcessor["error_mode"]).To(Equal("ignore"))

				signalGroupsLabel := ""
				switch signal {
				case signalTypeTraces:
					signalGroupsLabel = "trace_statements"
				case signalTypeMetrics:
					signalGroupsLabel = "metric_statements"
				case signalTypeLogs:
					signalGroupsLabel = "log_statements"
				case signalTypeProfiles:
					signalGroupsLabel = "profile_statements"
				default:
					Fail(fmt.Sprintf("unknown signal type: %s", signal))
				}

				expectedGroups := expectations.groups[signal]
				groupsRaw := ReadFromMap(transformProcessor, []string{signalGroupsLabel})
				Expect(groupsRaw).ToNot(BeNil(),
					"expected %d transform group(s) but there were none for signal \"%s\"",
					len(expectedGroups), signal)
				groups := groupsRaw.([]any)
				Expect(groups).To(HaveLen(len(expectedGroups)))

				for i, expectedGroup := range expectedGroups {
					expectedStatements := expectedGroup.statements
					actualStatementsRaw := ReadFromMap(groups[i], []string{"statements"})
					Expect(actualStatementsRaw).ToNot(BeNil(),
						"expected %d transform statement(s) but there were none for signal \"%s\"",
						len(expectedStatements), signal)
					actualTransformStatements := actualStatementsRaw.([]any)
					Expect(actualTransformStatements).To(HaveLen(len(expectedStatements)))
					for i, expectedStatement := range expectedStatements {
						Expect(actualTransformStatements[i]).To(Equal(expectedStatement))
					}

					expectedConditions := expectedGroup.conditions
					actualConditionsRaw := ReadFromMap(groups[i], []string{"conditions"})
					if len(expectedConditions) == 0 {
						Expect(actualConditionsRaw).To(BeNil(),
							"expected no transform conditions but there were some for signal \"%s\"", signal)
					} else {
						Expect(actualConditionsRaw).ToNot(BeNil(),
							"expected %d transform condition(s) but there were none for signal \"%s\"",
							len(expectedConditions), signal)
						actualTransformConditions := actualConditionsRaw.([]any)
						Expect(actualTransformConditions).To(HaveLen(len(expectedConditions)))
						for i, expectedCondition := range expectedConditions {
							Expect(actualTransformConditions[i]).To(Equal(expectedCondition))
						}
					}
				}

				commonProcessorsPipelineProcessors := readPipelineProcessors(pipelines, fmt.Sprintf("%s/common-processors", signal))
				Expect(commonProcessorsPipelineProcessors).To(ContainElements(transformProcessorName))
			}

			for _, signal := range expectations.signalsWithoutTransforms {
				transformProcessorName := fmt.Sprintf("transform/%s/custom_telemetry_transform", signal)
				transformProcessorRaw := ReadFromMap(
					collectorConfig,
					[]string{"processors", transformProcessorName},
				)
				Expect(transformProcessorRaw).To(BeNil(),
					fmt.Sprintf("expected transform processor %s to be nil, but it wasn't", transformProcessorName))

				verifyProcessorDoesNotAppearInAnyPipeline(
					collectorConfig,
					transformProcessorName,
				)
			}
		}, transformTestConfigs)

		type transformErrorModeTestConfig struct {
			errorModes      []dash0common.FilterTransformErrorMode
			globalErrorMode *dash0common.FilterTransformErrorMode
			expected        dash0common.FilterTransformErrorMode
		}

		DescribeTable("transform processor should use the most severe error mode", func(testConfig transformErrorModeTestConfig) {
			transforms := make([]NamespacedTransform, 0, len(testConfig.errorModes))
			for _, errorMode := range testConfig.errorModes {
				transforms = append(transforms, NamespacedTransform{
					Namespace: namespace1,
					Transform: dash0common.NormalizedTransformSpec{
						ErrorMode: new(errorMode),
						Traces: []dash0common.NormalizedTransformGroup{
							{Statements: []string{"statement"}},
						},
					},
				})
			}
			var globalTransform *dash0common.NormalizedTransformSpec
			if testConfig.globalErrorMode != nil {
				globalTransform = &dash0common.NormalizedTransformSpec{
					ErrorMode: testConfig.globalErrorMode,
					Traces: []dash0common.NormalizedTransformGroup{
						{Statements: []string{"global statement"}},
					},
				}
			}
			result := aggregateCustomTransforms(transforms, globalTransform)
			Expect(result.GlobalErrorMode).To(Equal(testConfig.expected))

		},
			Entry("no error mode provided", transformErrorModeTestConfig{
				errorModes: nil,
				expected:   dash0common.FilterTransformErrorModeIgnore,
			}),
			Entry("single error mode is used", transformErrorModeTestConfig{
				errorModes: []dash0common.FilterTransformErrorMode{dash0common.FilterTransformErrorModeSilent},
				expected:   dash0common.FilterTransformErrorModeSilent,
			}),
			Entry("most severe error mode is used", transformErrorModeTestConfig{
				errorModes: []dash0common.FilterTransformErrorMode{
					dash0common.FilterTransformErrorModeSilent,
					dash0common.FilterTransformErrorModeIgnore,
					dash0common.FilterTransformErrorModePropagate,
				},
				expected: dash0common.FilterTransformErrorModePropagate,
			}),
			Entry("error mode of the global transform is used", transformErrorModeTestConfig{
				errorModes:      nil,
				globalErrorMode: new(dash0common.FilterTransformErrorModeSilent),
				expected:        dash0common.FilterTransformErrorModeSilent,
			}),
			Entry("most severe error mode of namespaced and global transforms is used", transformErrorModeTestConfig{
				errorModes: []dash0common.FilterTransformErrorMode{
					dash0common.FilterTransformErrorModeSilent,
				},
				globalErrorMode: new(dash0common.FilterTransformErrorModePropagate),
				expected:        dash0common.FilterTransformErrorModePropagate,
			}),
			Entry("most severe error mode is used when the namespaced transform is more severe",
				transformErrorModeTestConfig{
					errorModes: []dash0common.FilterTransformErrorMode{
						dash0common.FilterTransformErrorModePropagate,
					},
					globalErrorMode: new(dash0common.FilterTransformErrorModeSilent),
					expected:        dash0common.FilterTransformErrorModePropagate,
				}),
		)
	})

	Describe("on an IPv4 or IPv6 cluster", func() {
		type ipVersionTestConfig struct {
			ipv6     bool
			expected string
		}

		DescribeTable("should render IPv4 addresses in an IPv4 cluster", func(testConfig *ipVersionTestConfig) {
			var config = &oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				IsIPv6Cluster:     testConfig.ipv6,
			}

			expected := testConfig.expected
			configMap, err := assembleDaemonSetCollectorConfigMap(config, nil, nil, nil, nil, nil, emptyTargetAllocatorMtlsConfig, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			healthCheckEndpoint := ReadFromMap(collectorConfig, []string{"extensions", "health_check", "endpoint"})
			grpcOtlpEndpoint := ReadFromMap(collectorConfig, []string{"receivers", "otlp", "protocols", "grpc", "endpoint"})
			httpOtlpEndpoint := ReadFromMap(collectorConfig, []string{"receivers", "otlp", "protocols", "http", "endpoint"})
			Expect(healthCheckEndpoint).To(Equal(fmt.Sprintf("%s:13133", expected)))
			Expect(grpcOtlpEndpoint).To(Equal(fmt.Sprintf("%s:4317", expected)))
			Expect(httpOtlpEndpoint).To(Equal(fmt.Sprintf("%s:4318", expected)))

			configMap, err = assembleDeploymentCollectorConfigMap(config, nil, nil, nil, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig = parseConfigMapContent(configMap)
			healthCheckEndpoint = ReadFromMap(collectorConfig, []string{"extensions", "health_check", "endpoint"})
			Expect(healthCheckEndpoint).To(Equal(fmt.Sprintf("%s:13133", expected)))
		},
			Entry("IPv4 cluster", &ipVersionTestConfig{
				ipv6:     false,
				expected: "${env:K8S_POD_IP}",
			}),
			Entry("IPv6 cluster", &ipVersionTestConfig{
				ipv6:     true,
				expected: "[${env:K8S_POD_IP}]",
			}),
		)
	})

	Describe("render self monitoring pipeline", func() {

		DescribeTable("should not render the internal telemetry section if self monitoring is not enabled", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: false,
				},
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(readSelfMonitoringTelemetry(collectorConfig)).To(BeNil())
		}, daemonSetAndDeployment)

		DescribeTable("should not render the internal telemetry section if there is no self monitoring export", func(cmTypeDef configMapTypeDefinition) {
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
					Export:                dash0common.Export{},
				},
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(readSelfMonitoringTelemetry(collectorConfig)).To(BeNil())
		}, daemonSetAndDeployment)

		DescribeTable("should render service.namespace on the internal telemetry resource",
			func(cmTypeDef configMapTypeDefinition) {
				configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        namePrefix,
					Exporters:         cmTestSingleDefaultOtlpExporter(),
					KubernetesInfrastructureMetricsCollectionEnabled: true,
					SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
						SelfMonitoringEnabled: true,
						Export:                *Dash0ExportWithEndpointAndToken(),
					},
				}, monitoredNamespaces, nil, nil, false)
				Expect(err).ToNot(HaveOccurred())
				collectorConfig := parseConfigMapContent(configMap)
				Expect(readSelfMonitoringResourceAttribute(collectorConfig, "service.namespace")).
					To(Equal("dash0-operator"))
			}, daemonSetAndDeployment)

		It("should render service.namespace on the internal telemetry resource of the SignalControl collector "+
			"[SignalControl]", func() {
			configMap, err := assembleSignalControlCollectorConfigMap(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				SignalControl: SignalControlConfig{
					Enabled:     true,
					Endpoint:    "decision-maker.example.com:443",
					ApiEndpoint: "https://control-plane-api.dash0.com",
					Dataset:     "default",
				},
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
					Export:                *Dash0ExportWithEndpointAndToken(),
				},
			}, monitoredNamespaces, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			Expect(readSelfMonitoringResourceAttribute(collectorConfig, "service.namespace")).
				To(Equal("dash0-operator"))
		})

		DescribeTable("should render metrics & logs pipelines for a Dash0 export", func(cmTypeDef configMapTypeDefinition) {
			export := Dash0ExportWithEndpointAndToken()
			configMap, err := cmTypeDef.assembleConfigMapFunction(&oTelColConfig{
				OperatorNamespace: OperatorNamespace,
				NamePrefix:        namePrefix,
				Exporters:         cmTestSingleDefaultOtlpExporter(),
				KubernetesInfrastructureMetricsCollectionEnabled: true,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
					Export:                *export,
				},
			}, monitoredNamespaces, nil, nil, false)
			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			selfMonitoringLogsPipelineRaw := readSelfMonitoringLogsPipeline(collectorConfig)
			Expect(selfMonitoringLogsPipelineRaw).ToNot(BeNil())
			selfMonitoringLogsPipeline, ok := selfMonitoringLogsPipelineRaw.(map[string]any)
			Expect(ok).To(BeTrue())
			otlpExporter := readOtlpExporterFromSelfMonitoringLogsPipeline(selfMonitoringLogsPipeline)
			Expect(otlpExporter["protocol"]).To(Equal(common.ProtocolGrpc))
			Expect(otlpExporter["endpoint"]).To(Equal(EndpointDash0WithProtocolTest))
			headersRaw := otlpExporter["headers"]
			Expect(headersRaw).ToNot(BeNil())
			headers, ok := headersRaw.([]any)
			Expect(ok).To(BeTrue())
			Expect(headers).To(HaveLen(1))
			header0, ok := headers[0].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(header0["name"]).To(Equal(util.AuthorizationHeaderName))
			Expect(header0["value"]).To(Equal("Bearer ${env:SELF_MONITORING_AUTH_TOKEN}"))

			selfMonitoringMetricsPipelineRaw := readSelfMonitoringMetricsPipeline(collectorConfig)
			Expect(selfMonitoringMetricsPipelineRaw).ToNot(BeNil())
			selfMonitoringMetricsPipeline, ok := selfMonitoringMetricsPipelineRaw.(map[string]any)
			Expect(ok).To(BeTrue())
			otlpExporter = readOtlpExporterFromSelfMonitoringMetricsPipeline(selfMonitoringMetricsPipeline)
			Expect(otlpExporter["protocol"]).To(Equal(common.ProtocolGrpc))
			Expect(otlpExporter["endpoint"]).To(Equal(EndpointDash0WithProtocolTest))
			headersRaw = otlpExporter["headers"]
			Expect(headersRaw).ToNot(BeNil())
			headers, ok = headersRaw.([]any)
			Expect(ok).To(BeTrue())
			Expect(headers).To(HaveLen(1))
			header0, ok = headers[0].(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(header0["name"]).To(Equal(util.AuthorizationHeaderName))
			Expect(header0["value"]).To(Equal("Bearer ${env:SELF_MONITORING_AUTH_TOKEN}"))
		}, daemonSetAndDeployment)
	})

	Describe("target-allocator config", func() {
		taMtlsConfig := TargetAllocatorMtlsConfig{
			Enabled:              true,
			ClientCertSecretName: "ta-mtls-client-cert-secret",
		}

		nsWithPrometheusScraping := []string{"ns1", "ns2", "ns3"}

		It("should not render the target-allocator config if prometheusCrdSupport is not enabled", func() {
			config := &oTelColConfig{
				OperatorNamespace:           OperatorNamespace,
				NamePrefix:                  namePrefix,
				Exporters:                   cmTestSingleDefaultOtlpExporter(),
				PrometheusCrdSupportEnabled: false,
			}
			configMap, err := assembleDaemonSetCollectorConfigMap(config, []string{}, []string{}, nsWithPrometheusScraping, nil, nil, taMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			taConfig := ReadFromMap(collectorConfig, []string{"receivers", "prometheus", "target_allocator"})
			Expect(taConfig).To(BeNil())
		})

		It("should use the target-allocator HTTPS endpoint and configure TLS if mTLS is enabled", func() {
			config := &oTelColConfig{
				OperatorNamespace:           OperatorNamespace,
				NamePrefix:                  namePrefix,
				Exporters:                   cmTestSingleDefaultOtlpExporter(),
				PrometheusCrdSupportEnabled: true,
			}
			configMap, err := assembleDaemonSetCollectorConfigMap(config, []string{}, []string{}, nsWithPrometheusScraping, nil, nil, taMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			taConfig := ReadFromMap(collectorConfig, []string{"receivers", "prometheus", "target_allocator"})
			Expect(taConfig).ToNot(BeNil())

			endpoint, ok := ReadFromMap(taConfig, []string{"endpoint"}).(string)
			Expect(ok).To(BeTrue())
			Expect(endpoint).To(HavePrefix("https://"))

			tlsConfig, ok := ReadFromMap(taConfig, []string{"tls"}).(map[string]any)
			Expect(ok).To(BeTrue())
			Expect(tlsConfig["ca_file"]).To(Equal(fmt.Sprintf("%s/ca.crt", targetAllocatorCertsVolumeDir)))
			Expect(tlsConfig["cert_file"]).To(Equal(fmt.Sprintf("%s/tls.crt", targetAllocatorCertsVolumeDir)))
			Expect(tlsConfig["key_file"]).To(Equal(fmt.Sprintf("%s/tls.key", targetAllocatorCertsVolumeDir)))
			Expect(tlsConfig["reload_interval"]).To(Equal("5m"))
		})

		It("should use the target-allocator HTTP endpoint if mTLS is disabled", func() {
			config := &oTelColConfig{
				OperatorNamespace:           OperatorNamespace,
				NamePrefix:                  namePrefix,
				Exporters:                   cmTestSingleDefaultOtlpExporter(),
				PrometheusCrdSupportEnabled: true,
			}
			configMap, err := assembleDaemonSetCollectorConfigMap(config, []string{}, []string{}, nsWithPrometheusScraping, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)
			taConfig := ReadFromMap(collectorConfig, []string{"receivers", "prometheus", "target_allocator"})
			Expect(taConfig).ToNot(BeNil())

			endpoint, ok := ReadFromMap(taConfig, []string{"endpoint"}).(string)
			Expect(ok).To(BeTrue())
			Expect(endpoint).To(HavePrefix("http://"))

			tlsConfig := ReadFromMap(taConfig, []string{"tls"})
			Expect(tlsConfig).To(BeNil())
		})
	})

	Describe("target-allocator self-monitoring", func() {
		It("should render the file_log/selfmonitoring receiver and pipeline when both SelfMonitoringEnabled and PrometheusCrdSupportEnabled are true", func() {
			config := &oTelColConfig{
				OperatorNamespace:           OperatorNamespace,
				NamePrefix:                  namePrefix,
				Exporters:                   cmTestSingleDefaultOtlpExporter(),
				PrometheusCrdSupportEnabled: true,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
				},
			}
			configMap, err := assembleDaemonSetCollectorConfigMap(config, []string{}, []string{}, []string{}, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			filelogReceiverRaw := ReadFromMap(collectorConfig, []string{"receivers", "file_log/selfmonitoring"})
			Expect(filelogReceiverRaw).ToNot(BeNil())
			filelogReceiver, ok := filelogReceiverRaw.(map[string]interface{})
			Expect(ok).To(BeTrue())
			includeRaw := filelogReceiver["include"]
			Expect(includeRaw).ToNot(BeNil())
			include, ok := includeRaw.([]interface{})
			Expect(ok).To(BeTrue())
			Expect(include).To(HaveLen(1))
			Expect(include[0].(string)).To(ContainSubstring(
				fmt.Sprintf("%s_%s-opentelemetry-target-allocator", OperatorNamespace, namePrefix),
			))
			Expect(filelogReceiver["start_at"]).To(Equal("beginning"))

			pipelines := readPipelines(collectorConfig)
			Expect(readPipelineReceivers(pipelines, "logs/selfmonitoring-filelog-to-forwarder")).To(ConsistOf("file_log/selfmonitoring"))
			Expect(readPipelineProcessors(pipelines, "logs/selfmonitoring-filelog-to-forwarder")).To(ConsistOf("memory_limiter"))
			Expect(readPipelineExporters(pipelines, "logs/selfmonitoring-filelog-to-forwarder")).To(ConsistOf("forward/logs-processors"))
		})

		It("should not render the file_log/selfmonitoring receiver and pipeline when SelfMonitoringEnabled is false", func() {
			config := &oTelColConfig{
				OperatorNamespace:           OperatorNamespace,
				NamePrefix:                  namePrefix,
				Exporters:                   cmTestSingleDefaultOtlpExporter(),
				PrometheusCrdSupportEnabled: true,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: false,
				},
			}
			configMap, err := assembleDaemonSetCollectorConfigMap(config, []string{}, []string{}, []string{}, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			Expect(ReadFromMap(collectorConfig, []string{"receivers", "file_log/selfmonitoring"})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{
				"service",
				"pipelines",
				"logs/selfmonitoring-filelog-to-forwarder",
			})).To(BeNil())
		})

		It("should not render the file_log/selfmonitoring receiver and pipeline when PrometheusCrdSupportEnabled is false", func() {
			config := &oTelColConfig{
				OperatorNamespace:           OperatorNamespace,
				NamePrefix:                  namePrefix,
				Exporters:                   cmTestSingleDefaultOtlpExporter(),
				PrometheusCrdSupportEnabled: false,
				SelfMonitoringConfiguration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
					SelfMonitoringEnabled: true,
				},
			}
			configMap, err := assembleDaemonSetCollectorConfigMap(config, []string{}, []string{}, []string{}, nil, nil, emptyTargetAllocatorMtlsConfig, false)

			Expect(err).ToNot(HaveOccurred())
			collectorConfig := parseConfigMapContent(configMap)

			Expect(ReadFromMap(collectorConfig, []string{"receivers", "file_log/selfmonitoring"})).To(BeNil())
			Expect(ReadFromMap(collectorConfig, []string{
				"service",
				"pipelines",
				"logs/selfmonitoring-filelog-to-forwarder",
			})).To(BeNil())
		})
	})
})

func assembleDaemonSetCollectorConfigMapForTest(
	config *oTelColConfig,
	monitoredNamespaces []string,
	filters []NamespacedFilter,
	transforms []NamespacedTransform,
	forDeletion bool,
) (*corev1.ConfigMap, error) {
	return assembleDaemonSetCollectorConfigMap(
		config,
		monitoredNamespaces,
		nil,
		nil,
		filters,
		transforms,
		emptyTargetAllocatorMtlsConfig,
		forDeletion,
	)
}

func assembleDeploymentCollectorConfigMapForTest(
	config *oTelColConfig,
	monitoredNamespaces []string,
	filters []NamespacedFilter,
	transforms []NamespacedTransform,
	forDeletion bool,
) (*corev1.ConfigMap, error) {
	return assembleDeploymentCollectorConfigMap(
		config,
		monitoredNamespaces,
		nil,
		nil,
		filters,
		transforms,
		forDeletion,
	)
}

func parseConfigMapContent(configMap *corev1.ConfigMap) map[string]any {
	return ParseConfigMapContent(configMap, "config.yaml")
}

func indexOfPipelineEntry(entries []any, name string) int {
	for i, entry := range entries {
		if entry == name {
			return i
		}
	}
	return -1
}

func renderK8sObjectsDefaultInstance(config *oTelColConfig) map[string]any {
	GinkgoHelper()
	configMap, err := assembleDeploymentCollectorConfigMap(
		config,
		[]string{"namespace-1"},
		nil,
		[]string{"namespace-1"},
		nil,
		nil,
		false,
	)
	Expect(err).ToNot(HaveOccurred())
	defaultInstanceRaw := ReadFromMap(parseConfigMapContent(configMap), []string{"receivers", "k8s_objects/default"})
	Expect(defaultInstanceRaw).ToNot(BeNil())
	return defaultInstanceRaw.(map[string]any)
}

func k8sObjectsReceiverObject(receiver map[string]any, name string) map[string]any {
	for _, object := range receiver["objects"].([]any) {
		objectMap := object.(map[string]any)
		if objectMap["name"] == name {
			return objectMap
		}
	}
	return nil
}

func k8sObjectsReceiverObjectNames(receiver map[string]any) []any {
	objects := receiver["objects"].([]any)
	names := make([]any, 0, len(objects))
	for _, object := range objects {
		names = append(names, object.(map[string]any)["name"])
	}
	return names
}

func verifyProcessorDoesNotAppearInAnyPipeline(
	collectorConfig map[string]any,
	processorName string,
) {
	pipelines := readPipelines(collectorConfig)
	Expect(pipelines).ToNot(BeNil())
	for pipelineName := range pipelines {
		Expect(pipelineName).ToNot(BeNil())
		processors := readPipelineProcessors(pipelines, pipelineName)
		Expect(processors).ToNot(ContainElements(processorName))
	}
}

func verifyScrapeJobHasNamespaces(collectorConfig map[string]any, jobName string) {
	namespacesKubernetesPodsRaw :=
		ReadFromMap(
			collectorConfig,
			pathToScrapeJob(jobName),
		)
	namespacesKubernetesPods := namespacesKubernetesPodsRaw.([]any)
	Expect(namespacesKubernetesPods).To(ContainElements("namespace-1", "namespace-2"))
}

func pathToScrapeJob(jobName string) []string {
	return []string{
		"receivers",
		"prometheus",
		"config",
		"scrape_configs",
		fmt.Sprintf("job_name=%s", jobName),
		"kubernetes_sd_configs",
		"role=pod",
		"namespaces",
		"names",
	}
}

func readPipelines(collectorConfig map[string]any) map[string]any {
	return ((collectorConfig["service"]).(map[string]any)["pipelines"]).(map[string]any)
}

func readServiceExtensions(collectorConfig map[string]any) []any {
	extensionsRaw := (collectorConfig["service"]).(map[string]any)["extensions"]
	if extensionsRaw == nil {
		return nil
	}
	return extensionsRaw.([]any)
}

func readPipelineReceivers(pipelines map[string]any, pipelineName string) []any {
	return readPipelineList(pipelines, pipelineName, "receivers")
}

// withOperationOnTraces appends dash0operation to the expected processors when the pipeline or signal is traces,
// because only the traces SignalControl pipelines run dash0operation before the metric-deriving connectors.
func withOperationOnTraces(pipelineOrSignal string, processors ...any) []any {
	if strings.HasPrefix(pipelineOrSignal, "traces") {
		return append(processors, "dash0operation")
	}
	return processors
}

func readPipelineProcessors(pipelines map[string]any, pipelineName string) []any {
	return readPipelineList(pipelines, pipelineName, "processors")
}

func readPipelineExporters(pipelines map[string]any, pipelineName string) []any {
	return readPipelineList(pipelines, pipelineName, "exporters")
}

func readPipelineList(pipelines map[string]any, pipelineName string, listName string) []any {
	pipelineRaw := pipelines[pipelineName]
	Expect(pipelineRaw).ToNot(BeNil(), fmt.Sprintf("pipeline %s was nil", pipelineName))
	pipeline := pipelineRaw.(map[string]any)
	listRaw := pipeline[listName]
	if listRaw == nil {
		return nil
	}
	return listRaw.([]any)
}

func readSelfMonitoringTelemetry(collectorConfig map[string]any) any {
	return ReadFromMap(
		collectorConfig,
		[]string{
			"service",
			"telemetry",
		})
}

// readClusterAndOperatorAttributeStatements returns the statements of the transform/cluster_and_operator_attributes
// processor for one signal, statementsKey is trace_statements, metric_statements, log_statements or
// profile_statements.
func readClusterAndOperatorAttributeStatements(collectorConfig map[string]any, statementsKey string) []any {
	groupsRaw := ReadFromMap(
		collectorConfig,
		[]string{"processors", "transform/cluster_and_operator_attributes", statementsKey},
	)
	Expect(groupsRaw).ToNot(BeNil())
	groups, ok := groupsRaw.([]any)
	Expect(ok).To(BeTrue())
	Expect(groups).To(HaveLen(1))
	group, ok := groups[0].(map[string]any)
	Expect(ok).To(BeTrue())
	Expect(group["context"]).To(Equal("resource"))
	statements, ok := group["statements"].([]any)
	Expect(ok).To(BeTrue())
	return statements
}

// executeLogStatements runs the log statements of the given transform processor on the first log record of
// resourceLogs, like the transform processor does: the statements of a group run if one of its conditions matches.
// Unlike the processor, which is configured with error_mode: ignore, an error fails the test.
func executeLogStatements(collectorConfig map[string]any, processor string, resourceLogs plog.ResourceLogs) {
	settings := component.TelemetrySettings{Logger: zap.NewNop()}
	parser, err := ottllog.NewParser(
		ottlfuncs.StandardFuncs[*ottllog.TransformContext](),
		settings,
		ottllog.EnablePathContextNames(),
	)
	Expect(err).NotTo(HaveOccurred())
	scopeLogs := resourceLogs.ScopeLogs().At(0)
	logRecord := scopeLogs.LogRecords().At(0)
	groups := ReadFromMap(collectorConfig, []string{"processors", processor, "log_statements"}).([]any)
	for _, groupRaw := range groups {
		group := groupRaw.(map[string]any)
		Expect(group["context"]).To(Equal("log"))
		var conditions, statements []string
		for _, condition := range group["conditions"].([]any) {
			conditions = append(conditions, condition.(string))
		}
		for _, statement := range group["statements"].([]any) {
			statements = append(statements, statement.(string))
		}
		parsedConditions, err := parser.ParseConditions(conditions)
		Expect(err).NotTo(HaveOccurred())
		parsedStatements, err := parser.ParseStatements(statements)
		Expect(err).NotTo(HaveOccurred())

		tCtx := ottllog.NewTransformContext(resourceLogs, scopeLogs, logRecord)
		conditionSeq := ottllog.NewConditionSequence(
			parsedConditions,
			settings,
			ottllog.WithConditionSequenceErrorMode(ottl.PropagateError),
		)
		matches, err := conditionSeq.Eval(context.Background(), tCtx)
		Expect(err).NotTo(HaveOccurred())
		if matches {
			statementSeq := ottllog.NewStatementSequence(
				parsedStatements,
				settings,
				ottllog.WithStatementSequenceErrorMode(ottl.PropagateError),
			)
			Expect(statementSeq.Execute(context.Background(), tCtx)).To(Succeed())
		}
		tCtx.Close()
	}
}

// executeClusterAndOperatorAttributeStatements runs the log statements of the
// transform/cluster_and_operator_attributes processor with the OTTL parser on a resource with the given attributes
// and returns the resulting resource attributes. Like the collector's configuration resolver, it unescapes $$ to $
// before the statements are parsed.
func executeClusterAndOperatorAttributeStatements(
	collectorConfig map[string]any,
	attributes map[string]string,
) map[string]any {
	renderedStatements := readClusterAndOperatorAttributeStatements(collectorConfig, "log_statements")
	statements := make([]string, 0, len(renderedStatements))
	for _, statement := range renderedStatements {
		statements = append(statements, strings.ReplaceAll(statement.(string), "$$", "$"))
	}
	settings := component.TelemetrySettings{Logger: zap.NewNop()}
	parser, err := ottlresource.NewParser(ottlfuncs.StandardFuncs[*ottlresource.TransformContext](), settings)
	Expect(err).NotTo(HaveOccurred())
	parsedStatements, err := parser.ParseStatements(statements)
	Expect(err).NotTo(HaveOccurred())
	statementSeq := ottlresource.NewStatementSequence(
		parsedStatements,
		settings,
		ottlresource.WithStatementSequenceErrorMode(ottl.PropagateError),
	)

	resourceLogs := plog.NewResourceLogs()
	for k, v := range attributes {
		resourceLogs.Resource().Attributes().PutStr(k, v)
	}
	tCtx := ottlresource.NewTransformContext(resourceLogs.Resource(), resourceLogs)
	defer tCtx.Close()
	Expect(statementSeq.Execute(context.Background(), tCtx)).To(Succeed())
	return resourceLogs.Resource().Attributes().AsRaw()
}

// readSelfMonitoringResourceAttribute returns the value of the resource attribute with the given name from the
// service::telemetry::resource section, or nil if there is no such attribute.
func readSelfMonitoringResourceAttribute(collectorConfig map[string]any, name string) any {
	attributesRaw := ReadFromMap(
		collectorConfig,
		[]string{
			"service",
			"telemetry",
			"resource",
			"attributes",
		})
	Expect(attributesRaw).ToNot(BeNil())
	attributes, ok := attributesRaw.([]any)
	Expect(ok).To(BeTrue())
	for _, attributeRaw := range attributes {
		attribute, ok := attributeRaw.(map[string]any)
		Expect(ok).To(BeTrue())
		if attribute["name"] == name {
			return attribute["value"]
		}
	}
	return nil
}

func readSelfMonitoringMetricsPipeline(collectorConfig map[string]any) any {
	return ReadFromMap(
		collectorConfig,
		[]string{
			"service",
			"telemetry",
			"metrics",
		})
}

func readOtlpExporterFromSelfMonitoringMetricsPipeline(selfMonitoringLogsPipeline map[string]any) map[string]any {
	otlpExporterRaw := ReadFromMap(
		selfMonitoringLogsPipeline,
		[]string{
			"readers",
			"0",
			"periodic",
			"exporter",
			"otlp",
		},
	)
	Expect(otlpExporterRaw).ToNot(BeNil())
	otlpExporter, ok := otlpExporterRaw.(map[string]any)
	Expect(ok).To(BeTrue())
	return otlpExporter
}

func readSelfMonitoringLogsPipeline(collectorConfig map[string]any) any {
	return ReadFromMap(
		collectorConfig,
		[]string{
			"service",
			"telemetry",
			"logs",
		})
}

func readOtlpExporterFromSelfMonitoringLogsPipeline(selfMonitoringLogsPipeline map[string]any) map[string]any {
	otlpExporterRaw := ReadFromMap(
		selfMonitoringLogsPipeline,
		[]string{
			"processors",
			"0",
			"batch",
			"exporter",
			"otlp",
		},
	)
	Expect(otlpExporterRaw).ToNot(BeNil())
	otlpExporter, ok := otlpExporterRaw.(map[string]any)
	Expect(ok).To(BeTrue())
	return otlpExporter
}

func createFilterTestForSingleObjectType(
	cmTypeDef configMapTypeDefinition,
	signalT signalType,
	objectT objectType,
	conditionsNamespace1 []string,
	conditionsNamespace2 []string,
) filterTestConfig {
	signalsWithoutFiltersDaemonset := allSignals()
	signalsWithoutFiltersDaemonset = slices.DeleteFunc(signalsWithoutFiltersDaemonset, func(s signalType) bool {
		return s == signalT
	})
	signalsWithoutFiltersDeployment := allSignals()
	if signalT == signalTypeMetrics {
		signalsWithoutFiltersDeployment = slices.DeleteFunc(signalsWithoutFiltersDeployment, func(s signalType) bool {
			return s == signalT
		})
	}

	var filter1 dash0common.Filter
	var filter2 dash0common.Filter
	switch signalT {
	case signalTypeTraces:
		switch objectT {
		case objectTypeSpan:
			filter1 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Traces: &dash0common.TraceFilter{
					SpanFilter: conditionsNamespace1,
				},
			}
			filter2 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Traces: &dash0common.TraceFilter{
					SpanFilter: conditionsNamespace2,
				},
			}
		case objectTypeSpanEvent:
			filter1 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Traces: &dash0common.TraceFilter{
					SpanEventFilter: conditionsNamespace1,
				},
			}
			filter2 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Traces: &dash0common.TraceFilter{
					SpanEventFilter: conditionsNamespace2,
				},
			}
		default:
			Fail(fmt.Sprintf("unsupported object type %s for signal type %s", objectT, signalT))
		}

	case signalTypeMetrics:
		switch objectT {
		case objectTypeMetric:
			filter1 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Metrics: &dash0common.MetricFilter{
					MetricFilter: conditionsNamespace1,
				},
			}
			filter2 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Metrics: &dash0common.MetricFilter{
					MetricFilter: conditionsNamespace2,
				},
			}
		case objectTypeDataPoint:
			filter1 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Metrics: &dash0common.MetricFilter{
					DataPointFilter: conditionsNamespace1,
				},
			}
			filter2 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Metrics: &dash0common.MetricFilter{
					DataPointFilter: conditionsNamespace2,
				},
			}
		default:
			Fail(fmt.Sprintf("unsupported object type %s for signal type %s", objectT, signalT))
		}

	case signalTypeLogs:
		switch objectT {
		case objectTypeLogRecord:
			filter1 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Logs: &dash0common.LogFilter{
					LogRecordFilter: conditionsNamespace1,
				},
			}
			filter2 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Logs: &dash0common.LogFilter{
					LogRecordFilter: conditionsNamespace2,
				},
			}
		default:
			Fail(fmt.Sprintf("unsupported object type %s for signal type %s", objectT, signalT))
		}

	case signalTypeProfiles:
		switch objectT {
		case objectTypeProfile:
			filter1 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Profiles: &dash0common.ProfileFilter{
					ProfileFilter: conditionsNamespace1,
				},
			}
			filter2 = dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Profiles: &dash0common.ProfileFilter{
					ProfileFilter: conditionsNamespace2,
				},
			}
		default:
			Fail(fmt.Sprintf("unsupported object type %s for signal type %s", objectT, signalT))
		}
	}

	daemonSetExpectations := filterExpectations{
		signalsWithFilters: []signalType{signalT},
		conditions: conditionExpectationsPerObjectType{
			signalT: {
				objectT: slices.Concat(
					prependNamespaceCheckToAllOttlCondition(namespace1, conditionsNamespace1),
					prependNamespaceCheckToAllOttlCondition(namespace2, conditionsNamespace2),
				),
			},
		},
		signalsWithoutFilters: signalsWithoutFiltersDaemonset,
	}
	var deploymentExpectations filterExpectations
	if signalT == signalTypeMetrics {
		deploymentExpectations = filterExpectations{
			signalsWithFilters: []signalType{signalT},
			conditions: conditionExpectationsPerObjectType{
				signalT: {
					objectT: slices.Concat(
						prependNamespaceCheckToAllOttlCondition(namespace1, conditionsNamespace1),
						prependNamespaceCheckToAllOttlCondition(namespace2, conditionsNamespace2),
					),
				},
			},
			signalsWithoutFilters: signalsWithoutFiltersDaemonset,
		}
	} else {
		deploymentExpectations = filterExpectations{
			signalsWithoutFilters: signalsWithoutFiltersDeployment,
		}
	}

	return filterTestConfig{
		configMapTypeDefinition: cmTypeDef,
		profilingEnabled:        signalT == signalTypeProfiles,
		filters: []NamespacedFilter{
			{
				Namespace: namespace1,
				Filter:    filter1,
			},
			{
				Namespace: namespace2,
				Filter:    filter2,
			},
		},
		expectations: filterTestConfigExpectations{
			daemonset:  daemonSetExpectations,
			deployment: deploymentExpectations,
		},
	}
}

func emptyFilterExpectations() filterExpectations {
	return filterExpectations{
		signalsWithoutFilters: allSignals(),
	}
}

func allSignals() []signalType {
	return []signalType{signalTypeTraces, signalTypeMetrics, signalTypeLogs, signalTypeProfiles}
}

func prependNamespaceCheckToAllOttlCondition(namespace string, conditions []string) []string {
	processedConditions := make([]string, 0, len(conditions))
	for _, condition := range conditions {
		processedConditions = append(
			processedConditions,
			prependNamespaceCheckToOttlCondition(namespace, condition),
		)
	}
	return processedConditions
}

func createTransformTestForSingleObjectType(
	cmTypeDef configMapTypeDefinition,
	signalT signalType,
	statementsNamespace1 []string,
	statementsNamespace2 []string,
) transformTestConfig {
	signalsWithoutTransformsDaemonset := allSignals()
	signalsWithoutTransformsDaemonset = slices.DeleteFunc(signalsWithoutTransformsDaemonset, func(s signalType) bool {
		return s == signalT
	})
	signalsWithoutTransformsDeployment := allSignals()
	if signalT == signalTypeMetrics {
		signalsWithoutTransformsDeployment = slices.DeleteFunc(signalsWithoutTransformsDeployment, func(s signalType) bool {
			return s == signalT
		})
	}

	var transform1 dash0common.NormalizedTransformSpec
	var transform2 dash0common.NormalizedTransformSpec
	switch signalT {
	case signalTypeTraces:
		transform1 = dash0common.NormalizedTransformSpec{
			ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
			Traces: []dash0common.NormalizedTransformGroup{
				{Statements: statementsNamespace1},
			},
		}
		transform2 = dash0common.NormalizedTransformSpec{
			ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
			Traces: []dash0common.NormalizedTransformGroup{
				{Statements: statementsNamespace2},
			},
		}

	case signalTypeMetrics:
		transform1 = dash0common.NormalizedTransformSpec{
			ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
			Metrics: []dash0common.NormalizedTransformGroup{
				{Statements: statementsNamespace1},
			},
		}
		transform2 = dash0common.NormalizedTransformSpec{
			ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
			Metrics: []dash0common.NormalizedTransformGroup{
				{Statements: statementsNamespace2},
			},
		}

	case signalTypeLogs:
		transform1 = dash0common.NormalizedTransformSpec{
			ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
			Logs: []dash0common.NormalizedTransformGroup{
				{Statements: statementsNamespace1},
			},
		}
		transform2 = dash0common.NormalizedTransformSpec{
			ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
			Logs: []dash0common.NormalizedTransformGroup{
				{Statements: statementsNamespace2},
			},
		}

	case signalTypeProfiles:
		transform1 = dash0common.NormalizedTransformSpec{
			ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
			Profiles: []dash0common.NormalizedTransformGroup{
				{Statements: statementsNamespace1},
			},
		}
		transform2 = dash0common.NormalizedTransformSpec{
			ErrorMode: ptr.To(dash0common.FilterTransformErrorModeIgnore),
			Profiles: []dash0common.NormalizedTransformGroup{
				{Statements: statementsNamespace2},
			},
		}
	}

	daemonSetExpectations := transformExpectations{
		signalsWithTransforms: []signalType{signalT},
		groups: groupExpectationsPerSignalType{
			signalT: []groupExpectations{
				{
					conditions: []string{
						fmt.Sprintf(
							`resource.attributes["k8s.namespace.name"] == "%s"`,
							namespace1,
						),
					},
					statements: statementsNamespace1,
				},
				{
					conditions: []string{
						fmt.Sprintf(
							`resource.attributes["k8s.namespace.name"] == "%s"`,
							namespace2,
						),
					},
					statements: statementsNamespace2,
				},
			},
		},
		signalsWithoutTransforms: signalsWithoutTransformsDaemonset,
	}
	var deploymentExpectations transformExpectations
	if signalT == signalTypeMetrics {
		deploymentExpectations = transformExpectations{
			signalsWithTransforms: []signalType{signalT},
			groups: groupExpectationsPerSignalType{
				signalT: []groupExpectations{
					{
						conditions: []string{
							fmt.Sprintf(
								`resource.attributes["k8s.namespace.name"] == "%s"`,
								namespace1,
							),
						},
						statements: statementsNamespace1,
					},
					{
						conditions: []string{
							fmt.Sprintf(
								`resource.attributes["k8s.namespace.name"] == "%s"`,
								namespace2,
							),
						},
						statements: statementsNamespace2,
					},
				},
			},
			signalsWithoutTransforms: signalsWithoutTransformsDaemonset,
		}
	} else {
		deploymentExpectations = transformExpectations{
			signalsWithoutTransforms: signalsWithoutTransformsDeployment,
		}
	}

	return transformTestConfig{
		configMapTypeDefinition: cmTypeDef,
		profilingEnabled:        signalT == signalTypeProfiles,
		transforms: []NamespacedTransform{
			{
				Namespace: namespace1,
				Transform: transform1,
			},
			{
				Namespace: namespace2,
				Transform: transform2,
			},
		},
		expectations: transformTestConfigExpectations{
			daemonset:  daemonSetExpectations,
			deployment: deploymentExpectations,
		},
	}
}

func emptyTransformExpectations() transformExpectations {
	return transformExpectations{
		signalsWithoutTransforms: allSignals(),
	}
}

func verifyRoutingTableEntry(table []any, namespace string, expectedPipeline string) {
	expectedCondition := fmt.Sprintf(`attributes["k8s.namespace.name"] == "%s"`, namespace)
	found := false
	for _, entryRaw := range table {
		entry := entryRaw.(map[string]any)
		condition := entry["condition"].(string)
		if condition == expectedCondition {
			found = true
			Expect(entry["context"]).To(Equal("resource"))
			pipelines := entry["pipelines"].([]any)
			Expect(pipelines).To(ContainElement(expectedPipeline))
			break
		}
	}
	Expect(found).To(BeTrue(), fmt.Sprintf("expected routing table entry for namespace %s not found", namespace))
}
