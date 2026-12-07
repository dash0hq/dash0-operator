// SPDX-FileCopyrightText: Copyright 2025 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package common

// This file contains common types used in multiple custom resource definitions (e.g. Dash0Monitoring and
// Dash0OperatorConfiguration), and potentially also in multiple versions of those.

type ConditionType string

const (
	ConditionTypeAvailable ConditionType = "Available"
	ConditionTypeDegraded  ConditionType = "Degraded"
	RedactedValue                        = "<redacted>"
)

// Export describes the observability backend to which telemetry data will be sent: Dash0, an OTLP-compatible receiver
// via gRPC or HTTP, or a combination of these three exporters. At least one exporter has to be defined.
//
// +kubebuilder:validation:MinProperties=1
type Export struct {
	// Settings for sending telemetry to Dash0.
	//
	// +kubebuilder:validation:Optional
	Dash0 *Dash0Configuration `json:"dash0,omitempty"`

	// Settings for sending telemetry to an OTLP-compatible receiver via HTTP.
	//
	// +kubebuilder:validation:Optional
	Http *HttpConfiguration `json:"http,omitempty"`

	// Settings for sending telemetry to an OTLP-compatible receiver via gRPC.
	//
	// +kubebuilder:validation:Optional
	Grpc *GrpcConfiguration `json:"grpc,omitempty"`
}

// Dash0Configuration describes to which Dash0 ingress endpoint telemetry data will be sent.
type Dash0Configuration struct {
	// The OTLP/gRPC endpoint of your Dash0 organization, see
	// https://app.dash0.com/goto/settings/endpoints?endpoint_type=otlp_grpc. It starts with `ingress.` and ends in
	// `dash0.com:4317`.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Endpoint string `json:"endpoint"`

	// The identifier (not the display name) of the Dash0 dataset to which telemetry data will be sent, see
	// https://app.dash0.com/settings/datasets. If omitted, Dash0 selects the dataset based on the authorization token.
	Dataset string `json:"dataset,omitempty"`

	// The authorization settings for sending data to Dash0. Exactly one of token and secretRef has to be provided.
	//
	// +kubebuilder:validation:Required
	Authorization Authorization `json:"authorization"`

	// Deprecated: Use `dash0Api` instead. If `dash0Api` is not set, every Dash0 export with an `apiEndpoint` is used as
	// a Dash0 API connection, with the dataset and authorization of the export. Setting both `dash0Api` and
	// `apiEndpoint` is a validation error.
	//
	// +kubebuilder:validation:Optional
	ApiEndpoint string `json:"apiEndpoint,omitempty"`

	// The client-side gRPC keepalive settings. There is usually no need to configure them.
	//
	// +kubebuilder:validation:Optional
	Keepalive *KeepaliveClientConfig `json:"keepalive,omitempty"`
}

// Dash0ApiConfiguration describes a connection to the Dash0 API. The operator uses it to manage dashboards, check
// rules, synthetic checks, views and other Dash0 resources that are defined as Kubernetes resources. It is independent
// of the exports, which describe where telemetry is sent.
type Dash0ApiConfiguration struct {
	// The API endpoint of your Dash0 organization, see
	// https://app.dash0.com/goto/settings/endpoints?endpoint_type=api_http. It starts with `https://api.` and ends in
	// `.dash0.com`.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Endpoint string `json:"endpoint"`

	// The identifier (not the display name) of the Dash0 dataset in which the resources are managed, see
	// https://app.dash0.com/settings/datasets. If omitted, the dataset "default" is used.
	//
	// +kubebuilder:validation:Optional
	Dataset string `json:"dataset,omitempty"`

	// The authorization settings for the Dash0 API. Exactly one of token and secretRef has to be provided.
	//
	// +kubebuilder:validation:Required
	Authorization Authorization `json:"authorization"`
}

// Authorization contains the authorization settings for Dash0.
//
// +kubebuilder:validation:MinProperties=1
// +kubebuilder:validation:MaxProperties=1
type Authorization struct {
	// The Dash0 authorization token, see https://app.dash0.com/settings/auth-tokens.
	//
	// +kubebuilder:validation:Optional
	Token *string `json:"token,omitempty"` // either token or secret ref, with token taking precedence

	// A reference to a Kubernetes secret containing the Dash0 authorization token.
	//
	// +kubebuilder:validation:Optional
	SecretRef *SecretRef `json:"secretRef,omitempty"`
}

type SecretRef struct {
	// The name of the secret containing the Dash0 authorization token. Defaults to "dash0-authorization-secret".
	// +kubebuilder:default=dash0-authorization-secret
	Name string `json:"name"`

	// The key of the value which contains the Dash0 authorization token. Defaults to "token"
	// +kubebuilder:default=token
	Key string `json:"key"`
}

// HttpConfiguration describe the settings for an exporter to send telemetry to an arbitrary OTLP-compatible receiver
// via HTTP.
type HttpConfiguration struct {
	// The URL of the OTLP-compatible receiver to which telemetry data will be sent.
	//
	// +kubebuilder:validation:Required
	Endpoint string `json:"endpoint"`

	// Additional headers to be sent with each HTTP request, for example for authorization.
	//
	// +kubebuilder:validation:Optional
	Headers []Header `json:"headers,omitempty"`

	// The encoding of the OTLP data when sent via HTTP. Can be either proto or json, defaults to proto.
	//
	// +kubebuilder:default=proto
	Encoding OtlpEncoding `json:"encoding,omitempty"`

	// Whether verification of TLS certificates should be skipped. Ignored when the endpoint uses an insecure connection.
	//
	// +kubebuilder:validation:Optional
	InsecureSkipVerify *bool `json:"insecureSkipVerify,omitempty"`

	// Certificates for the TLS connection to the endpoint: a CA certificate to verify the server with, and a client
	// certificate and key for mutual TLS. Ignored when the endpoint uses an insecure connection.
	//
	// +kubebuilder:validation:Optional
	Tls *TlsConfiguration `json:"tls,omitempty"`
}

// GrpcConfiguration descibe the settings for an exporter to send telemetry to an arbitrary OTLP-compatible receiver
// via gRPC.
type GrpcConfiguration struct {
	// The URL of the OTLP-compatible receiver to which telemetry data will be sent.
	//
	// +kubebuilder:validation:Required
	Endpoint string `json:"endpoint"`

	// Additional headers to be sent with each gRPC request, for example for authorization.
	//
	// +kubebuilder:validation:Optional
	Headers []Header `json:"headers,omitempty"`

	// Whether to disable TLS. By default, TLS is used unless the endpoint starts with 'http://'.
	//
	// +kubebuilder:validation:Optional
	Insecure *bool `json:"insecure,omitempty"`

	// Whether to skip verifying the server's certificate chain. It is a validation error to combine this with
	// `insecure=true`, which disables TLS altogether.
	//
	// +kubebuilder:validation:Optional
	InsecureSkipVerify *bool `json:"insecureSkipVerify,omitempty"`

	// Certificates for the TLS connection to the endpoint: a CA certificate to verify the server with, and a client
	// certificate and key for mutual TLS. Cannot be combined with `insecure=true`. Ignored for an 'http://' endpoint
	// unless `insecure` is set to false.
	//
	// +kubebuilder:validation:Optional
	Tls *TlsConfiguration `json:"tls,omitempty"`

	// The client-side gRPC keepalive settings. There is usually no need to configure them.
	//
	// +kubebuilder:validation:Optional
	Keepalive *KeepaliveClientConfig `json:"keepalive,omitempty"`

	// The load balancer to use, round_robin or pick_first. When omitted, the collector's default (round_robin) is used.
	//
	// +kubebuilder:validation:Optional
	BalancerName BalancerName `json:"balancer_name,omitempty"`
}

// OtlpEncoding describes the encoding of the OTLP data when sent via HTTP.
//
// +kubebuilder:validation:Enum=proto;json
type OtlpEncoding string

const (
	Proto OtlpEncoding = "proto"
	Json  OtlpEncoding = "json"
)

// Header describes a single header to be sent with each request. Exactly one of value and valueFrom has to be provided.
//
// +kubebuilder:validation:XValidation:rule="has(self.value) != has(self.valueFrom)",message="exactly one of value or valueFrom has to be provided for a header"
type Header struct {
	// The name of the header.
	//
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// The value of the header as a literal string.
	//
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MinLength=1
	Value string `json:"value,omitempty"`

	// The value of the header, sourced from a Kubernetes secret. Use this for sensitive values like authorization tokens
	// or API keys.
	//
	// +kubebuilder:validation:Optional
	ValueFrom *HeaderValueFrom `json:"valueFrom,omitempty"`
}

// HeaderValueFrom describes a source for the value of a header.
type HeaderValueFrom struct {
	// A reference to a key in a Kubernetes secret containing the header value.
	//
	// +kubebuilder:validation:Required
	SecretKeyRef *SecretKeySelector `json:"secretKeyRef"`
}

// SecretKeySelector selects a key of a Kubernetes secret.
type SecretKeySelector struct {
	// The name of the secret containing the value.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// The key within the secret which contains the value.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Key string `json:"key"`
}

// ConfigMapKeySelector selects a key of a Kubernetes config map.
type ConfigMapKeySelector struct {
	// The name of the config map containing the value.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// The key within the config map which contains the value.
	//
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Key string `json:"key"`
}

// TlsConfiguration describes the certificates for the TLS connection of an exporter. The referenced secrets and config
// maps need to be in the namespace of the operator. A change of the CA certificate restarts the collectors, the client
// certificate and key are reloaded without a restart. Keep the client certificate and key in one secret and update both
// in one write, a certificate and key that do not belong together cannot be used.
//
// +kubebuilder:validation:MinProperties=1
// +kubebuilder:validation:XValidation:rule="has(self.cert) == has(self.key)",message="cert and key have to be provided together"
type TlsConfiguration struct {
	// The CA certificate(s) in PEM format to verify the server's certificate with, instead of the system's CA
	// certificates.
	//
	// +kubebuilder:validation:Optional
	Ca *CertificateSource `json:"ca,omitempty"`

	// The client certificate in PEM format for mutual TLS. Requires key.
	//
	// +kubebuilder:validation:Optional
	Cert *CertificateSource `json:"cert,omitempty"`

	// The private key of the client certificate in PEM format. Requires cert.
	//
	// +kubebuilder:validation:Optional
	Key *PrivateKeySource `json:"key,omitempty"`
}

// CertificateSource describes where a certificate is read from. Exactly one of secretKeyRef and configMapKeyRef has to
// be provided.
//
// +kubebuilder:validation:XValidation:rule="has(self.secretKeyRef) != has(self.configMapKeyRef)",message="exactly one of secretKeyRef or configMapKeyRef has to be provided"
type CertificateSource struct {
	// A reference to a key in a Kubernetes secret containing the certificate.
	//
	// +kubebuilder:validation:Optional
	SecretKeyRef *SecretKeySelector `json:"secretKeyRef,omitempty"`

	// A reference to a key in a Kubernetes config map containing the certificate.
	//
	// +kubebuilder:validation:Optional
	ConfigMapKeyRef *ConfigMapKeySelector `json:"configMapKeyRef,omitempty"`
}

// PrivateKeySource describes where a private key is read from.
type PrivateKeySource struct {
	// A reference to a key in a Kubernetes secret containing the private key.
	//
	// +kubebuilder:validation:Required
	SecretKeyRef *SecretKeySelector `json:"secretKeyRef"`
}

// KeepaliveClientConfig exposes the keepalive.ClientParameters for gRPC clients.
type KeepaliveClientConfig struct {
	// Period after which a keepalive ping is sent on the transport.
	// +kubebuilder:validation:Optional
	Time *string `json:"time,omitempty"`

	// Time to wait for a keepalive ping acknowledgement.
	// +kubebuilder:validation:Optional
	Timeout *string `json:"timeout,omitempty"`

	// Allow keepalive pings when there are no active streams.
	// +kubebuilder:validation:Optional
	PermitWithoutStream *bool `json:"permit_without_stream,omitempty"`
}

// BalancerName describes the load balancer used by the OTLP gRPC exporter.
// See https://github.com/grpc/grpc-go/blob/master/examples/features/load_balancing/README.md
//
// +kubebuilder:validation:Enum=round_robin;pick_first
type BalancerName string

const (
	RoundRobin BalancerName = "round_robin"
	PickFirst  BalancerName = "pick_first"
)

func (e *Export) HasDash0ExportConfigured() bool {
	return e != nil && e.Dash0 != nil
}

// EffectiveDash0ApiConfigurations returns dash0Api if it is not empty. Otherwise, it derives one Dash0 API
// configuration from each Dash0 export that has the deprecated apiEndpoint field set, using the dataset and the
// authorization of that export.
func EffectiveDash0ApiConfigurations(dash0Api []Dash0ApiConfiguration, exports []Export) []Dash0ApiConfiguration {
	if len(dash0Api) > 0 {
		return dash0Api
	}
	var derived []Dash0ApiConfiguration
	for _, export := range exports {
		//nolint:staticcheck
		if export.Dash0 == nil || export.Dash0.ApiEndpoint == "" {
			continue
		}
		derived = append(derived, Dash0ApiConfiguration{
			//nolint:staticcheck
			Endpoint:      export.Dash0.ApiEndpoint,
			Dataset:       export.Dash0.Dataset,
			Authorization: export.Dash0.Authorization,
		})
	}
	return derived
}

// UsesDeprecatedApiEndpoint returns true if at least one Dash0 export has the deprecated apiEndpoint field set.
func UsesDeprecatedApiEndpoint(exports []Export) bool {
	for _, export := range exports {
		//nolint:staticcheck
		if export.Dash0 != nil && export.Dash0.ApiEndpoint != "" {
			return true
		}
	}
	return false
}

// CountExports counts the total number of different exports (dash0, grpc, http) in the given slice of Export elements.
func CountExports(exports []Export) int {
	count := 0
	for _, export := range exports {
		if export.Dash0 != nil {
			count++
		}
		if export.Grpc != nil {
			count++
		}
		if export.Http != nil {
			count++
		}
	}
	return count
}

// ToExports is a small helper function to convert a single Export into Exports with a single element.
func (e *Export) ToExports() []Export {
	if e == nil {
		return nil
	}
	return []Export{
		*e,
	}
}

// Redact removes a literal authorization token, if any is set. The authorization is modified in place, make sure to
// only call it on a resource that is not intended to be used for actual exporting/authentication later.
func (a *Authorization) Redact() {
	if a.Token != nil && len(*a.Token) > 0 {
		a.Token = new(RedactedValue)
	}
}

// Redact removes the authorization token and header values from the export. The export is modified in place, make sure
// to only call it on exports that are not intended to be used for actual exporting later.
func (e *Export) Redact() {
	if e.Dash0 != nil {
		e.Dash0.Authorization.Redact()
	}
	if e.Http != nil {
		// Any header value can potentially be a secret, so we redact all values. Headers whose values are sourced from a
		// secret (valueFrom) carry are left untouched.
		for i := range e.Http.Headers {
			if e.Http.Headers[i].Value != "" {
				e.Http.Headers[i].Value = RedactedValue
			}
		}
	}
	if e.Grpc != nil {
		for i := range e.Grpc.Headers {
			if e.Grpc.Headers[i].Value != "" {
				e.Grpc.Headers[i].Value = RedactedValue
			}
		}
	}
}
