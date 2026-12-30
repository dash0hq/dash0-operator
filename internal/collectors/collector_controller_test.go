// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package collectors

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/event"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/dash0hq/dash0-operator/internal/collectors/otelcolresources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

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

	Describe("reconciliation requests", func() {
		It("should keep at most one request pending for the collector controller", func() {
			collectorManager := NewCollectorManager(
				k8sClient,
				nodeMetadataClient,
				util.ExtraConfigDefaults,
				util.ExtraConfigDefaults,
				false,
				false,
				nil,
			)
			collectorManager.RequestReconciliation("for a test", logd.Discard())
			Expect(collectorManager.reconcileRequests).To(HaveLen(1))
			collectorManager.RequestReconciliation("for a test", logd.Discard())
			Expect(collectorManager.reconcileRequests).To(HaveLen(1), "pending requests must be coalesced")
		})

		It("should grant nodes/pods via the reconciliation that the minimum kubelet version detection requests", func() {
			ctx := context.Background()
			EnsureOperatorNamespaceExists(ctx, k8sClient)
			CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
			DeferCleanup(func() {
				DeleteAllOperatorConfigurationResources(ctx, k8sClient)
			})

			minimumKubeletVersionDetector := cluster.NewMinimumKubeletVersionDetector()
			oTelColResourceManager := otelcolresources.NewOTelColResourceManager(
				k8sClient,
				nil,
				k8sClient.Scheme(),
				OperatorManagerDeployment,
				util.CollectorConfig{
					Images:            TestImages,
					OperatorNamespace: OperatorNamespace,
					NamePrefix:        ManagedResourceNamePrefixTest,
					KubeletStatsReceiverConfig: &util.KubeletStatsReceiverConfig{
						Endpoint: "https://${env:K8S_NODE_IP}:10250",
						AuthType: "serviceAccount",
					},
					MinimumKubeletVersionDetector: minimumKubeletVersionDetector,
				},
				NewLeaderElectionAwareMock(true),
			)
			collectorManager := NewCollectorManager(
				k8sClient,
				nodeMetadataClient,
				util.ExtraConfigDefaults,
				util.ExtraConfigDefaults,
				false,
				false,
				oTelColResourceManager,
			)
			deleteCollectorResources := func() {
				_, err := oTelColResourceManager.DeleteResources(ctx, util.ExtraConfigDefaults, logd.Discard())
				Expect(err).ToNot(HaveOccurred())
			}
			// Without existing collector resources, starting the controller triggers no reconciliation, so only the
			// requested one can create the cluster role.
			deleteCollectorResources()
			DeferCleanup(deleteCollectorResources)

			mgr, err := ctrl.NewManager(cfg, ctrl.Options{
				Scheme:     k8sClient.Scheme(),
				Metrics:    metricsserver.Options{BindAddress: "0"},
				Controller: config.Controller{SkipNameValidation: new(true)},
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(NewCollectorReconciler(
				k8sClient,
				collectorManager,
				OperatorNamespace,
				ManagedResourceNamePrefixTest,
			).SetupWithManager(mgr)).To(Succeed())
			managerCtx, stopManager := context.WithCancel(ctx)
			managerStopped := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(managerStopped)
				Expect(mgr.Start(managerCtx)).To(Succeed())
			}()
			DeferCleanup(func() {
				stopManager()
				Eventually(managerStopped, 10*time.Second).Should(BeClosed())
			})

			minimumKubeletVersionDetector.StartDetection(
				ctx,
				fake.NewClientset(&corev1.Node{
					ObjectMeta: metav1.ObjectMeta{Name: "node-1"},
					Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{KubeletVersion: "v1.36.2"}},
				}),
				func() {
					collectorManager.RequestReconciliation("for a test", logd.Discard())
				},
				logd.Discard(),
			)

			Eventually(func(g Gomega) {
				clusterRole := &rbacv1.ClusterRole{}
				g.Expect(k8sClient.Get(
					ctx,
					client.ObjectKey{Name: otelcolresources.DaemonSetClusterRoleName(ManagedResourceNamePrefixTest)},
					clusterRole,
				)).To(Succeed())
				g.Expect(clusterRole.Rules).To(ContainElement(rbacv1.PolicyRule{
					APIGroups: []string{""},
					Resources: []string{"nodes/pods"},
					Verbs:     []string{"get"},
				}))
			}, 20*time.Second, 100*time.Millisecond).Should(Succeed())
		})
	})
})
