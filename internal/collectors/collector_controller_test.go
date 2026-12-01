// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package collectors

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var _ = Describe("The collector reconciler", func() {
	Describe("the target-allocator mTLS client cert secret predicate", func() {
		var collectorManager *CollectorManager
		var reconciler *CollectorReconciler

		BeforeEach(func() {
			collectorManager = NewCollectorManager(
				k8sClient,
				nodeMetadataClient,
				util.ExtraConfigDefaults,
				util.ExtraConfigDefaults,
				false,
				false,
				nil,
			)
			reconciler = NewCollectorReconciler(k8sClient, collectorManager, OperatorNamespace, ManagedResourceNamePrefixTest)
		})

		secret := func(namespace string, name string) *corev1.Secret {
			return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
		}

		secretWithCerts := func(caCert string, clientCert string) *corev1.Secret {
			s := secret(OperatorNamespace, "client-cert")
			s.Data = map[string][]byte{"ca.crt": []byte(caCert), "tls.crt": []byte(clientCert)}
			return s
		}

		enableMtls := func(clientCertSecretName string) {
			extraConfig := util.ExtraConfigDefaults
			extraConfig.TargetAllocatorMtlsEnabled = true
			extraConfig.TargetAllocatorMtlsServerCertSecretName = "server-cert"
			extraConfig.TargetAllocatorMtlsClientCertSecretName = clientCertSecretName
			collectorManager.storeTargetAllocatorMtlsClientCertSecretName(extraConfig)
		}

		It("should not match any secret before the first reconciliation", func() {
			p := reconciler.targetAllocatorMtlsClientCertSecretPredicate()
			Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "")})).To(BeFalse())
			Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "client-cert")})).To(BeFalse())
		})

		It("should not match any secret if mTLS is disabled", func() {
			collectorManager.storeTargetAllocatorMtlsClientCertSecretName(util.ExtraConfigDefaults)
			p := reconciler.targetAllocatorMtlsClientCertSecretPredicate()
			Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "")})).To(BeFalse())
		})

		It("should only match the client cert secret in the operator namespace", func() {
			enableMtls("client-cert")
			p := reconciler.targetAllocatorMtlsClientCertSecretPredicate()

			clientCertSecret := secret(OperatorNamespace, "client-cert")
			Expect(p.Create(event.CreateEvent{Object: clientCertSecret})).To(BeTrue())
			Expect(p.Delete(event.DeleteEvent{Object: clientCertSecret})).To(BeTrue())

			Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "server-cert")})).To(BeFalse())
			Expect(p.Create(event.CreateEvent{Object: secret("other-namespace", "client-cert")})).To(BeFalse())
		})

		It("should only match updates of the client cert secret that change the CA certificate", func() {
			enableMtls("client-cert")
			p := reconciler.targetAllocatorMtlsClientCertSecretPredicate()

			Expect(p.Update(event.UpdateEvent{
				ObjectOld: secretWithCerts("ca-1", "client-cert-1"),
				ObjectNew: secretWithCerts("ca-2", "client-cert-2"),
			})).To(BeTrue())
			Expect(p.Update(event.UpdateEvent{
				ObjectOld: secretWithCerts("", "client-cert-1"),
				ObjectNew: secretWithCerts("ca-1", "client-cert-1"),
			})).To(BeTrue())
			Expect(p.Update(event.UpdateEvent{
				ObjectOld: secretWithCerts("ca-1", "client-cert-1"),
				ObjectNew: secretWithCerts("ca-1", "client-cert-2"),
			})).To(BeFalse())
			Expect(p.Update(event.UpdateEvent{
				ObjectOld: secretWithCerts("ca-1", "client-cert-1"),
				ObjectNew: secretWithCerts("ca-1", "client-cert-1"),
			})).To(BeFalse())
		})

		It("should follow a change of the client cert secret name", func() {
			enableMtls("client-cert")
			p := reconciler.targetAllocatorMtlsClientCertSecretPredicate()
			Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "client-cert")})).To(BeTrue())

			enableMtls("renamed-client-cert")
			Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "client-cert")})).To(BeFalse())
			Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "renamed-client-cert")})).To(BeTrue())
		})
	})

	Describe("the export tls reference predicate", func() {
		var collectorManager *CollectorManager
		var reconciler *CollectorReconciler

		BeforeEach(func() {
			collectorManager = NewCollectorManager(
				k8sClient,
				nodeMetadataClient,
				util.ExtraConfigDefaults,
				util.ExtraConfigDefaults,
				false,
				false,
				nil,
			)
			reconciler = NewCollectorReconciler(k8sClient, collectorManager, OperatorNamespace, ManagedResourceNamePrefixTest)
		})

		secret := func(namespace string, name string, data map[string]string) *corev1.Secret {
			s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
			for key, value := range data {
				if s.Data == nil {
					s.Data = map[string][]byte{}
				}
				s.Data[key] = []byte(value)
			}
			return s
		}

		configMap := func(namespace string, name string, data map[string]string) *corev1.ConfigMap {
			return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Data: data}
		}

		storeReferences := func() {
			operatorConfiguration := DefaultOperatorConfigurationResource()
			operatorConfiguration.Spec.Exports = []dash0common.Export{{
				Grpc: &dash0common.GrpcConfiguration{
					Endpoint: EndpointGrpcTest,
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
			}}
			monitoringResource := dash0v1beta1.Dash0Monitoring{
				ObjectMeta: metav1.ObjectMeta{Namespace: TestNamespaceName, Name: MonitoringResourceName},
				Spec: dash0v1beta1.Dash0MonitoringSpec{
					Exports: []dash0common.Export{{
						Http: &dash0common.HttpConfiguration{
							Endpoint: EndpointHttpTest,
							Encoding: dash0common.Proto,
							Tls: &dash0common.TlsConfiguration{
								Ca: &dash0common.CertificateSource{
									SecretKeyRef: &dash0common.SecretKeySelector{Name: "namespace-ca", Key: "ca.crt"},
								},
							},
						},
					}},
				},
			}
			collectorManager.storeExportTlsReferences(
				operatorConfiguration,
				[]dash0v1beta1.Dash0Monitoring{monitoringResource},
			)
		}

		It("should not match any secret or config map before the first reconciliation", func() {
			p := reconciler.exportTlsReferencePredicate()
			Expect(p.Create(event.CreateEvent{Object: configMap(OperatorNamespace, "ca-bundle", nil)})).To(BeFalse())
			Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "client-cert", nil)})).To(BeFalse())
		})

		It("should match the referenced secrets and config maps in the operator namespace", func() {
			storeReferences()
			p := reconciler.exportTlsReferencePredicate()

			Expect(p.Create(event.CreateEvent{Object: configMap(OperatorNamespace, "ca-bundle", nil)})).To(BeTrue())
			Expect(p.Delete(event.DeleteEvent{Object: configMap(OperatorNamespace, "ca-bundle", nil)})).To(BeTrue())
			Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "client-cert", nil)})).To(BeTrue())
			Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "namespace-ca", nil)})).To(BeTrue())

			Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "ca-bundle", nil)})).To(BeFalse())
			Expect(p.Create(event.CreateEvent{Object: configMap(OperatorNamespace, "client-cert", nil)})).To(BeFalse())
			Expect(p.Create(event.CreateEvent{Object: configMap(OperatorNamespace, "other", nil)})).To(BeFalse())
			Expect(p.Create(event.CreateEvent{Object: configMap(TestNamespaceName, "ca-bundle", nil)})).To(BeFalse())
			Expect(p.Create(event.CreateEvent{Object: secret(TestNamespaceName, "namespace-ca", nil)})).To(BeFalse())
		})

		It("should only match updates that change the value of a referenced key", func() {
			storeReferences()
			p := reconciler.exportTlsReferencePredicate()

			Expect(p.Update(event.UpdateEvent{
				ObjectOld: configMap(OperatorNamespace, "ca-bundle", map[string]string{"ca.crt": "ca-1"}),
				ObjectNew: configMap(OperatorNamespace, "ca-bundle", map[string]string{"ca.crt": "ca-2"}),
			})).To(BeTrue())
			Expect(p.Update(event.UpdateEvent{
				ObjectOld: configMap(OperatorNamespace, "ca-bundle", nil),
				ObjectNew: configMap(OperatorNamespace, "ca-bundle", map[string]string{"ca.crt": "ca-1"}),
			})).To(BeTrue())
			Expect(p.Update(event.UpdateEvent{
				ObjectOld: secret(OperatorNamespace, "client-cert", map[string]string{"tls.crt": "c1", "tls.key": "k1"}),
				ObjectNew: secret(OperatorNamespace, "client-cert", map[string]string{"tls.crt": "c1", "tls.key": "k2"}),
			})).To(BeTrue())

			Expect(p.Update(event.UpdateEvent{
				ObjectOld: configMap(OperatorNamespace, "ca-bundle", map[string]string{"ca.crt": "ca-1", "other": "1"}),
				ObjectNew: configMap(OperatorNamespace, "ca-bundle", map[string]string{"ca.crt": "ca-1", "other": "2"}),
			})).To(BeFalse())
			Expect(p.Update(event.UpdateEvent{
				ObjectOld: secret(OperatorNamespace, "client-cert", map[string]string{"tls.crt": "c1", "tls.key": "k1"}),
				ObjectNew: secret(OperatorNamespace, "client-cert", map[string]string{"tls.crt": "c1", "tls.key": "k1"}),
			})).To(BeFalse())
		})
	})
})
