// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package exporters

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("exporter tls", func() {

	Describe("TlsFileEnvVarName", func() {
		It("should build a name from the relative path of a file", func() {
			Expect(TlsFileEnvVarName("grpc/default_0/ca.crt")).To(Equal("DASH0_EXPORT_TLS_GRPC_DEFAULT_0_CA_CRT"))
		})

		It("should sanitize namespaced paths", func() {
			Expect(TlsFileEnvVarName("http/ns/some-namespace_1/tls.key")).
				To(Equal("DASH0_EXPORT_TLS_HTTP_NS_SOME_NAMESPACE_1_TLS_KEY"))
		})

		It("should produce distinct names for different files of the same exporter", func() {
			Expect(TlsFileEnvVarName("grpc/default_0/tls.crt")).
				NotTo(Equal(TlsFileEnvVarName("grpc/default_0/tls.key")))
		})
	})
})
