// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package exporters

import (
	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"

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

	Describe("TlsReferences", func() {
		It("should collect the referenced keys of gRPC and HTTP exports", func() {
			references := NewTlsReferences([]dash0common.Export{
				{
					Grpc: &dash0common.GrpcConfiguration{
						Tls: &dash0common.TlsConfiguration{
							Ca: &dash0common.CertificateSource{
								ConfigMapKeyRef: &dash0common.ConfigMapKeySelector{Name: "ca-bundle", Key: "ca.crt"},
							},
							Cert: &dash0common.CertificateSource{
								SecretKeyRef: &dash0common.SecretKeySelector{Name: "client-cert", Key: "tls.crt"},
							},
							Key: &dash0common.PrivateKeySource{
								SecretKeyRef: &dash0common.SecretKeySelector{Name: "client-cert", Key: "tls.key"},
							},
						},
					},
				},
				{
					Http: &dash0common.HttpConfiguration{
						Tls: &dash0common.TlsConfiguration{
							Ca: &dash0common.CertificateSource{
								SecretKeyRef: &dash0common.SecretKeySelector{Name: "client-cert", Key: "ca.crt"},
							},
						},
					},
				},
				{
					Http: &dash0common.HttpConfiguration{},
				},
			})

			Expect(references.ReferencedKeys("ca-bundle", false)).To(ConsistOf("ca.crt"))
			Expect(references.ReferencedKeys("client-cert", true)).To(ConsistOf("tls.crt", "tls.key", "ca.crt"))
			Expect(references.ReferencedKeys("ca-bundle", true)).To(BeEmpty())
			Expect(references.ReferencedKeys("client-cert", false)).To(BeEmpty())
		})

		It("should not reference anything if there are no references", func() {
			var references *TlsReferences
			Expect(references.ReferencedKeys("client-cert", true)).To(BeNil())
		})
	})
})
