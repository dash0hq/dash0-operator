// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package exporters

import (
	"fmt"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
)

const tlsFileEnvVarPrefix = "DASH0_EXPORT_TLS"

// TlsFileEnvVarName derives the name of the environment variable that holds the path of a certificate or key file of an
// exporter's tls settings. The path of the file relative to the volume with the certificate files (e.g.
// "grpc/ns/some-namespace_0/ca.crt") is unique per collector pod, and so is the derived name.
func TlsFileEnvVarName(relativePath string) string {
	return fmt.Sprintf("%s_%s", tlsFileEnvVarPrefix, sanitizeForEnvVarName(relativePath))
}

// TlsReferences maps the names of the secrets and config maps that the tls settings of exports reference to the
// referenced keys.
type TlsReferences struct {
	secretKeys    map[string][]string
	configMapKeys map[string][]string
}

// NewTlsReferences collects the secret and config map keys that the tls settings of the given exports reference.
func NewTlsReferences(exports []dash0common.Export) *TlsReferences {
	references := &TlsReferences{secretKeys: map[string][]string{}, configMapKeys: map[string][]string{}}
	addSecretKey := func(ref *dash0common.SecretKeySelector) {
		if ref != nil {
			references.secretKeys[ref.Name] = append(references.secretKeys[ref.Name], ref.Key)
		}
	}
	addCertificateSource := func(source *dash0common.CertificateSource) {
		if source == nil {
			return
		}
		addSecretKey(source.SecretKeyRef)
		if ref := source.ConfigMapKeyRef; ref != nil {
			references.configMapKeys[ref.Name] = append(references.configMapKeys[ref.Name], ref.Key)
		}
	}
	addTls := func(tlsConfig *dash0common.TlsConfiguration) {
		if tlsConfig == nil {
			return
		}
		addCertificateSource(tlsConfig.Ca)
		addCertificateSource(tlsConfig.Cert)
		if tlsConfig.Key != nil {
			addSecretKey(tlsConfig.Key.SecretKeyRef)
		}
	}
	for _, export := range exports {
		if export.Grpc != nil {
			addTls(export.Grpc.Tls)
		}
		if export.Http != nil {
			addTls(export.Http.Tls)
		}
	}
	return references
}

// ReferencedKeys returns the keys of the secret (isSecret=true) or config map with the given name that the tls settings
// reference, or nil if the object is not referenced or references is nil.
func (r *TlsReferences) ReferencedKeys(name string, isSecret bool) []string {
	if r == nil {
		return nil
	}
	if isSecret {
		return r.secretKeys[name]
	}
	return r.configMapKeys[name]
}
