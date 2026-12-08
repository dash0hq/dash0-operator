// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	"fmt"
	"path"
	"sort"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/exporters"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	"github.com/dash0hq/dash0-operator/internal/util/pointers"
)

type otlpExporter struct {
	Name               string
	Endpoint           string
	Authorization      *dash0ExporterAuthorization
	Headers            []dash0common.Header
	HeaderEnvVars      []headerSecretEnvVar
	Encoding           string
	Insecure           bool
	InsecureSkipVerify bool
	// Tls holds the certificate files of a gRPC or HTTP exporter that uses TLS and has tls settings, otherwise it is nil.
	Tls          *exporterTls
	Keepalive    *dash0common.KeepaliveClientConfig
	BalancerName string
	// Dataset is the Dash0 dataset this exporter targets. It is only meaningful for Dash0 exporters
	// (IsDash0 == true); for generic gRPC/HTTP exporters it is empty. An empty value on a Dash0 exporter
	// means no Dash0-Dataset header is sent; Signal Control treats it as the default dataset.
	Dataset string
}

// exporterTls holds the certificate files of an exporter. Cert and Key are either both set or both nil.
type exporterTls struct {
	Ca   *exporterTlsFile
	Cert *exporterTlsFile
	Key  *exporterTlsFile
}

// exporterTlsFile links a file in the export TLS volume to the secret or config map key it is projected from. Exactly
// one of SecretKeyRef and ConfigMapKeyRef is set. The collector configuration references the file via the environment
// variable EnvVarName, which is only set in pods that mount the volume, so that pods which have been created before the
// file was added load the configuration without the file instead of failing to start the exporter.
type exporterTlsFile struct {
	// Path is relative to exportTlsVolumeDir.
	Path            string
	EnvVarName      string
	SecretKeyRef    *dash0common.SecretKeySelector
	ConfigMapKeyRef *dash0common.ConfigMapKeySelector
}

func newExporterTlsFile(
	filePath string,
	secretKeyRef *dash0common.SecretKeySelector,
	configMapKeyRef *dash0common.ConfigMapKeySelector,
) *exporterTlsFile {
	return &exporterTlsFile{
		Path:            filePath,
		EnvVarName:      exporters.TlsFileEnvVarName(filePath),
		SecretKeyRef:    secretKeyRef,
		ConfigMapKeyRef: configMapKeyRef,
	}
}

func (t *exporterTls) files() []exporterTlsFile {
	var files []exporterTlsFile
	for _, file := range []*exporterTlsFile{t.Ca, t.Cert, t.Key} {
		if file != nil {
			files = append(files, *file)
		}
	}
	return files
}

// IsDash0 reports whether this is a Dash0 exporter (as opposed to a generic gRPC/HTTP exporter). Only Dash0
// exporters carry a dataset and receive Signal Control processing; generic exporters are exported raw.
func (e *otlpExporter) IsDash0() bool {
	return e.Authorization != nil
}

// datasetBranch is one Signal Control dataset branch within a namespace: all of the namespace's Dash0 exporters
// that share Dataset. Branches are ordered by the dataset's first appearance in the namespace's exporter list.
// DatasetIndex (an integer) is used in the ID-safe pipeline/component names, while Dataset is emitted only as a
// rendered value (unquoted, consistent with the existing default path's .SignalControl.Dataset). Tail sampling
// runs only on the first branch (DatasetIndex 0).
type datasetBranch struct {
	DatasetIndex int
	Dataset      string
	Exporters    []otlpExporter
}

// namespaceSC is the per-namespace Signal Control grouping consumed by the collector config templates. The
// namespace's Dash0 exporters are grouped into one datasetBranch per distinct dataset (DatasetBranches, ordered by
// first appearance). Every branch runs the non-sampling SC components (resource/operation, spam filter, RED, s2m)
// against its own dataset. Tail sampling is applied ONLY to the first branch (DatasetIndex 0), because a single
// trace must not be run through the sampling processor under more than one dataset (the Decision Maker coordinates
// per trace-id, dataset-blind). Non-Dash0 exporters (Passthrough) receive the raw telemetry without SC.
type namespaceSC struct {
	DatasetBranches []datasetBranch
	Passthrough     []otlpExporter
}

// NamespaceSC groups each namespace's exporters into per-dataset SC branches plus a passthrough branch. Dash0
// exporters are grouped by dataset (an empty dataset resolves to util.DatasetDefault), preserving the order in
// which datasets first appear in the namespace's exporter list, so DatasetIndex 0 is the first exporter's dataset.
func (e *otlpExporters) NamespaceSC() map[string]namespaceSC {
	result := make(map[string]namespaceSC, len(e.Namespaced))
	for _, ns := range e.AllNamespaceKeys() {
		var sc namespaceSC
		indexByDataset := map[string]int{}
		for _, exp := range e.Namespaced[ns] {
			if !exp.IsDash0() {
				sc.Passthrough = append(sc.Passthrough, exp)
				continue
			}
			dataset := exp.Dataset
			if dataset == "" {
				dataset = util.DatasetDefault
			}
			idx, ok := indexByDataset[dataset]
			if !ok {
				idx = len(sc.DatasetBranches)
				indexByDataset[dataset] = idx
				sc.DatasetBranches = append(sc.DatasetBranches, datasetBranch{DatasetIndex: idx, Dataset: dataset})
			}
			sc.DatasetBranches[idx].Exporters = append(sc.DatasetBranches[idx].Exporters, exp)
		}
		result[ns] = sc
	}
	return result
}

// HasNamespacedDash0Exporters reports whether any namespace has at least one Dash0 exporter (i.e. at least one
// dataset branch). Used to decide whether the post-sampling router / per-namespace sampled-export pipelines are
// needed: when no namespace has a Dash0 exporter, sampled traces have only the default destination.
func (e *otlpExporters) HasNamespacedDash0Exporters() bool {
	for _, sc := range e.NamespaceSC() {
		if len(sc.DatasetBranches) > 0 {
			return true
		}
	}
	return false
}

// DefaultDash0Exporters returns the default-path Dash0 exporters, i.e. the ones that receive Signal Control
// (Signal Control is only supported for Dash0 exporters). The SC dataset for the default path remains the
// cluster-wide .SignalControl.Dataset (first default export's dataset).
func (e *otlpExporters) DefaultDash0Exporters() []otlpExporter {
	out := make([]otlpExporter, 0, len(e.Default))
	for _, exp := range e.Default {
		if exp.IsDash0() {
			out = append(out, exp)
		}
	}
	return out
}

// DefaultDash0ExportersShareDataset reports whether all default-path Dash0 exporters export to the same dataset. The
// default path applies the transformation rules of one dataset only, so it must not mark telemetry as transformed that
// it also sends to another dataset.
func (e *otlpExporters) DefaultDash0ExportersShareDataset() bool {
	first := ""
	for i, exp := range e.DefaultDash0Exporters() {
		dataset := exp.Dataset
		if dataset == "" {
			dataset = util.DatasetDefault
		}
		if i == 0 {
			first = dataset
		} else if dataset != first {
			return false
		}
	}
	return true
}

// DefaultCounterExporter returns the single default-path exporter that must carry the Signal Control counters, or
// nil when there is no default Dash0 exporter.
func (e *otlpExporters) DefaultCounterExporter() *otlpExporter {
	for _, exp := range e.Default {
		if exp.IsDash0() {
			return &exp
		}
	}
	return nil
}

// CounterExporter returns the single exporter of this dataset branch that carries the branch's Signal Control
// counters, or nil when the branch has none. All of a branch's exporters target the branch's dataset, so any one
// of them carries the correct Dash0-Dataset header; exactly one is used for the same reason as on the default
// path, see DefaultCounterExporter.
func (b datasetBranch) CounterExporter() *otlpExporter {
	if len(b.Exporters) == 0 {
		return nil
	}
	return &b.Exporters[0]
}

// DefaultPassthrough returns the default-path non-Dash0 exporters (generic gRPC/HTTP). They receive the raw
// telemetry without any Signal Control, mirroring the per-namespace passthrough behavior.
func (e *otlpExporters) DefaultPassthrough() []otlpExporter {
	out := make([]otlpExporter, 0, len(e.Default))
	for _, exp := range e.Default {
		if !exp.IsDash0() {
			out = append(out, exp)
		}
	}
	return out
}

type defaultOtlpExporters = []otlpExporter

type namespacedOtlpExporters = map[string][]otlpExporter

type otlpExporters struct {
	Default    defaultOtlpExporters
	Namespaced namespacedOtlpExporters
}

// headerSecretEnvVar links a generated collector environment variable name to the Kubernetes secret key from which its
// value is sourced. The environment variable is added to the collector pod and referenced from the rendered header
// value via ${env:EnvVarName}.
type headerSecretEnvVar struct {
	EnvVarName   string
	SecretKeyRef *dash0common.SecretKeySelector
}

func (e *otlpExporters) AllNamespaceKeys() []string {
	keys := make([]string, 0, len(e.Namespaced))
	for k := range e.Namespaced {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (e *otlpExporters) allNamespacedExporters() []otlpExporter {
	all := make([]otlpExporter, 0, len(e.Namespaced))
	for _, k := range e.AllNamespaceKeys() {
		all = append(all, e.Namespaced[k]...)
	}
	return all
}

func (e *otlpExporters) allExporters() []otlpExporter {
	nsExporters := e.allNamespacedExporters()
	all := make([]otlpExporter, 0, len(e.Default)+len(nsExporters))
	all = append(all, e.Default...)
	all = append(all, nsExporters...)
	return all
}

const (
	dash0ExporterNamePrefix = "otlp_grpc/dash0"
	grpcExporterNamePrefix  = "otlp_grpc"
	httpExporterNamePrefix  = "otlp_http"
)

func getDefaultOtlpExporters(dash0Config *dash0v1alpha1.Dash0OperatorConfiguration) ([]otlpExporter, error) {
	if !dash0Config.HasExportsConfigured() {
		return nil, nil
	}

	exporters := make([]otlpExporter, 0, dash0Config.ExportsCount())
	for i, export := range dash0Config.EffectiveExports() {
		exp, err := convertExportSettingsToExporterList(&export, i, true, nil)
		if err != nil {
			return nil, err
		} else {
			exporters = append(exporters, exp...)
		}
	}
	return exporters, nil
}

// getNamespacedOtlpExporters will log and continue on errors. If a namespace has invalid exporter settings, the
// remaining namespaces will still be handled correctly. For the invalid namespace, the default exporters will be used.
func getNamespacedOtlpExporters(
	allMonitoringResources []dash0v1beta1.Dash0Monitoring,
	logger logd.Logger,
) namespacedOtlpExporters {
	nsExporters := make(map[string][]otlpExporter, len(allMonitoringResources))
monitoringResources:
	for _, monitoringResource := range allMonitoringResources {
		if !monitoringResource.HasExportsConfigured() {
			continue
		}
		ns := monitoringResource.Namespace

		exporters := make([]otlpExporter, 0, monitoringResource.ExportsCount())
		for i, export := range monitoringResource.EffectiveExports() {
			exp, err := convertExportSettingsToExporterList(&export, i, false, &ns)
			if err != nil {
				logger.ErrorTelemetryCollectionIssue(err, fmt.Sprintf("Custom exporters for namespace %s could not be applied. "+
					"Default exporters will be used for this namespace.", ns))
				continue monitoringResources
			} else {
				exporters = append(exporters, exp...)
			}
		}
		nsExporters[ns] = exporters
	}
	return nsExporters
}

func convertExportSettingsToExporterList(
	export *dash0common.Export,
	index int,
	isDefault bool,
	namespace *string,
) ([]otlpExporter, error) {
	if export == nil {
		return nil, nil
	}
	if !isDefault && namespace == nil {
		return nil, fmt.Errorf("no valid nameSuffix provided for namespaced exporter, unable to create OpenTelemetry collector")
	}

	var nameSuffix string
	if isDefault {
		nameSuffix = exporters.NameSuffixDefault(index)
	} else {
		nameSuffix = exporters.NameSuffixNs(index, *namespace)
	}

	var exporterList []otlpExporter

	if export.Dash0 == nil && export.Grpc == nil && export.Http == nil {
		return nil, fmt.Errorf("%s no exporter configuration found", commonExportErrorPrefix)
	}

	if export.Dash0 != nil {
		var auth *dash0ExporterAuthorization
		var err error
		if isDefault {
			auth, err = dash0ExporterAuthorizationForExport(*export, index, isDefault, nil)
		} else {
			auth, err = dash0ExporterAuthorizationForExport(*export, index, isDefault, namespace)
		}
		if err != nil {
			return nil, err
		}

		dash0Exporter, err := convertDash0ExporterToOtlpExporter(export.Dash0, nameSuffix, auth)
		if err != nil {
			return nil, err
		}
		exporterList = append(exporterList, *dash0Exporter)
	}

	if export.Grpc != nil {
		grpcExporter, err := convertGrpcExporterToOtlpExporter(export.Grpc, nameSuffix)
		if err != nil {
			return nil, err
		}
		exporterList = append(exporterList, *grpcExporter)
	}

	if export.Http != nil {
		httpExporter, err := convertHttpExporterToOtlpExporter(export.Http, nameSuffix)
		if err != nil {
			return nil, err
		}
		exporterList = append(exporterList, *httpExporter)
	}

	return exporterList, nil
}

func convertDash0ExporterToOtlpExporter(
	d0 *dash0common.Dash0Configuration,
	nameSuffix string,
	auth *dash0ExporterAuthorization,
) (*otlpExporter, error) {
	if d0.Endpoint == "" {
		return nil, fmt.Errorf("no endpoint provided for the Dash0 exporter, unable to create the OpenTelemetry collector")
	} else if auth == nil {
		return nil, fmt.Errorf("no authorization provided for the Dash0 exporter, unable to create the OpenTelemetry collector")
	}
	headers := []dash0common.Header{
		{
			Name:  util.AuthorizationHeaderName,
			Value: authHeaderValue(auth.EnvVarName),
		},
	}
	if d0.Dataset != "" {
		headers = append(headers, dash0common.Header{
			Name:  util.Dash0DatasetHeaderName,
			Value: d0.Dataset,
		})
	}
	dash0Exporter := otlpExporter{
		Name:          fmt.Sprintf("%s/%s", dash0ExporterNamePrefix, nameSuffix),
		Endpoint:      d0.Endpoint,
		Headers:       headers,
		Authorization: auth,
		Dataset:       d0.Dataset,
		Keepalive:     d0.Keepalive,
		// For the dash0 exporter we always use pick_first, since client-side load balancing is
		// not needed and it avoids the issue of the exporter trying both the IPv4 and IPv6
		// addresses continuously, which leads to excessive warning logs since one will fail.
		// (Which one will fail, depends on whether the cluster has IPv4 or IPv6 networking.)
		BalancerName: string(dash0common.PickFirst),
	}
	setGrpcTlsFromPrefix(d0.Endpoint, &dash0Exporter)
	return &dash0Exporter, nil
}

func convertGrpcExporterToOtlpExporter(grpc *dash0common.GrpcConfiguration, nameSuffix string) (*otlpExporter, error) {
	if grpc.Endpoint == "" {
		return nil, fmt.Errorf("no endpoint provided for the gRPC exporter, unable to create the OpenTelemetry collector")
	}
	headers, headerEnvVars, err := resolveExporterHeaders(grpc.Headers, "GRPC", nameSuffix)
	if err != nil {
		return nil, err
	}
	grpcExporter := otlpExporter{
		Name:          fmt.Sprintf("%s/%s", grpcExporterNamePrefix, nameSuffix),
		Endpoint:      grpc.Endpoint,
		Headers:       headers,
		HeaderEnvVars: headerEnvVars,
		Keepalive:     grpc.Keepalive,
		BalancerName:  string(grpc.BalancerName),
	}
	if grpc.Insecure != nil {
		grpcExporter.Insecure = *grpc.Insecure
	} else {
		setGrpcTlsFromPrefix(grpc.Endpoint, &grpcExporter)
	}
	setInsecureSkipVerify(grpc.Endpoint, grpc.InsecureSkipVerify, &grpcExporter)
	// The collector uses TLS for a gRPC exporter with insecure: true as soon as it has a CA certificate, so the
	// certificate files are only set for exporters that are supposed to use TLS. An http:// endpoint without an explicit
	// insecure setting has been made insecure above, with an explicit insecure: false the collector uses TLS for it.
	if !grpcExporter.Insecure {
		if grpcExporter.Tls, err = convertTlsSettings(grpc.Tls, "grpc", nameSuffix); err != nil {
			return nil, err
		}
	}
	return &grpcExporter, nil
}

func convertHttpExporterToOtlpExporter(http *dash0common.HttpConfiguration, nameSuffix string) (*otlpExporter, error) {
	if http.Endpoint == "" {
		return nil, fmt.Errorf("no endpoint provided for the HTTP exporter, unable to create the OpenTelemetry collector")
	}
	if http.Encoding == "" {
		return nil, fmt.Errorf("no encoding provided for the HTTP exporter, unable to create the OpenTelemetry collector")
	}
	headers, headerEnvVars, err := resolveExporterHeaders(http.Headers, "HTTP", nameSuffix)
	if err != nil {
		return nil, err
	}
	encoding := string(http.Encoding)
	httpExporter := otlpExporter{
		Name:          fmt.Sprintf("%s/%s/%s", httpExporterNamePrefix, nameSuffix, encoding),
		Endpoint:      http.Endpoint,
		Headers:       headers,
		HeaderEnvVars: headerEnvVars,
		Encoding:      encoding,
	}
	setInsecureSkipVerify(http.Endpoint, http.InsecureSkipVerify, &httpExporter)
	if !hasNonTlsPrefix(http.Endpoint) {
		if httpExporter.Tls, err = convertTlsSettings(http.Tls, "http", nameSuffix); err != nil {
			return nil, err
		}
	}
	return &httpExporter, nil
}

func setInsecureSkipVerify(endpoint string, insecureSkipVerify *bool, exporter *otlpExporter) {
	if !hasNonTlsPrefix(endpoint) && pointers.ReadBoolPointerWithDefault(insecureSkipVerify, false) {
		exporter.InsecureSkipVerify = true
	}
}

// convertTlsSettings maps the tls settings of a gRPC or HTTP export to files in the export TLS volume. The protocol
// ("grpc" or "http") and the exporter's nameSuffix make up a directory that is unique per exporter, since one export
// can define both a gRPC and an HTTP exporter with the same nameSuffix.
func convertTlsSettings(
	tlsConfig *dash0common.TlsConfiguration,
	protocol string,
	nameSuffix string,
) (*exporterTls, error) {
	if tlsConfig == nil || (tlsConfig.Ca == nil && tlsConfig.Cert == nil && tlsConfig.Key == nil) {
		return nil, nil
	}
	if (tlsConfig.Cert == nil) != (tlsConfig.Key == nil) {
		return nil, fmt.Errorf("%s the tls settings of the %s export %s must provide cert and key together",
			commonExportErrorPrefix, protocol, nameSuffix)
	}
	directory := path.Join(protocol, nameSuffix)
	result := &exporterTls{}
	var err error
	if tlsConfig.Ca != nil {
		if result.Ca, err = certificateFile(
			tlsConfig.Ca, path.Join(directory, exportTlsCaFileName), "ca", nameSuffix,
		); err != nil {
			return nil, err
		}
	}
	if tlsConfig.Cert != nil {
		if result.Cert, err = certificateFile(
			tlsConfig.Cert, path.Join(directory, exportTlsCertFileName), "cert", nameSuffix,
		); err != nil {
			return nil, err
		}
		keyRef := tlsConfig.Key.SecretKeyRef
		if keyRef == nil || keyRef.Name == "" || keyRef.Key == "" {
			return nil, fmt.Errorf("%s tls.key of the export %s must reference a secret name and key",
				commonExportErrorPrefix, nameSuffix)
		}
		result.Key = newExporterTlsFile(path.Join(directory, exportTlsKeyFileName), keyRef, nil)
	}
	return result, nil
}

func certificateFile(
	source *dash0common.CertificateSource,
	filePath string,
	fieldName string,
	nameSuffix string,
) (*exporterTlsFile, error) {
	secretKeyRef := source.SecretKeyRef
	configMapKeyRef := source.ConfigMapKeyRef
	switch {
	case secretKeyRef != nil && configMapKeyRef == nil && secretKeyRef.Name != "" && secretKeyRef.Key != "":
		return newExporterTlsFile(filePath, secretKeyRef, nil), nil
	case configMapKeyRef != nil && secretKeyRef == nil && configMapKeyRef.Name != "" && configMapKeyRef.Key != "":
		return newExporterTlsFile(filePath, nil, configMapKeyRef), nil
	default:
		return nil, fmt.Errorf("%s tls.%s of the export %s must reference exactly one secret or config map with name "+
			"and key", commonExportErrorPrefix, fieldName, nameSuffix)
	}
}

func authHeaderValue(envVarName string) string {
	return fmt.Sprintf("Bearer ${env:%s}", envVarName)
}

// resolveExporterHeaders translates the configured headers of a gRPC or HTTP exporter into the headers rendered into
// the collector configuration plus the list of environment variables that need to be added to the collector pod.
// Headers with a literal value are passed through unchanged. Headers whose value is sourced from a Kubernetes secret
// (valueFrom.secretKeyRef) are rendered as a ${env:...} reference, and a corresponding environment variable (backed by
// the secret) is returned so the collector can resolve the value at runtime. The protocol ("GRPC" or "HTTP") and the
// exporter's nameSuffix are used to derive a collector-pod-wide unique environment variable name per header.
func resolveExporterHeaders(
	headers []dash0common.Header,
	protocol string,
	nameSuffix string,
) ([]dash0common.Header, []headerSecretEnvVar, error) {
	if len(headers) == 0 {
		return nil, nil, nil
	}
	resolvedHeaders := make([]dash0common.Header, 0, len(headers))
	var headerEnvVars []headerSecretEnvVar
	for i, header := range headers {
		hasValue := header.Value != ""
		hasValueFrom := header.ValueFrom != nil
		if hasValue == hasValueFrom {
			return nil, nil, fmt.Errorf(
				"%s header %q must have exactly one of value or valueFrom set", commonExportErrorPrefix, header.Name)
		}
		if !hasValueFrom {
			resolvedHeaders = append(resolvedHeaders, header)
			continue
		}
		if header.ValueFrom.SecretKeyRef == nil ||
			header.ValueFrom.SecretKeyRef.Name == "" ||
			header.ValueFrom.SecretKeyRef.Key == "" {
			return nil, nil, fmt.Errorf(
				"%s header %q valueFrom must reference a secret name and key", commonExportErrorPrefix, header.Name)
		}
		envVarName := exporters.HeaderSecretEnvVarName(protocol, nameSuffix, i)
		resolvedHeaders = append(resolvedHeaders, dash0common.Header{
			Name:  header.Name,
			Value: fmt.Sprintf("${env:%s}", envVarName),
		})
		headerEnvVars = append(headerEnvVars, headerSecretEnvVar{
			EnvVarName:   envVarName,
			SecretKeyRef: header.ValueFrom.SecretKeyRef,
		})
	}
	return resolvedHeaders, headerEnvVars, nil
}
