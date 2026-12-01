// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package exporters

import "fmt"

const tlsFileEnvVarPrefix = "DASH0_EXPORT_TLS"

// TlsFileEnvVarName derives the name of the environment variable that holds the path of a certificate or key file of an
// exporter's tls settings. The path of the file relative to the volume with the certificate files (e.g.
// "grpc/ns/some-namespace_0/ca.crt") is unique per collector pod, and so is the derived name.
func TlsFileEnvVarName(relativePath string) string {
	return fmt.Sprintf("%s_%s", tlsFileEnvVarPrefix, sanitizeForEnvVarName(relativePath))
}
