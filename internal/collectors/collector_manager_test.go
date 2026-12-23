// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package collectors

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr/funcr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/collectors/otelcolresources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var (
	operatorNamespace = OperatorNamespace
)

var _ = Describe("The collector manager", Ordered, func() {
	ctx := context.Background()
	logger := logd.FromContext(ctx)

	var createdObjectsCollectorManagerTest []client.Object

	var collectorManager *CollectorManager
	var leaderElectionAware *LeaderElectionAwareMock

	BeforeAll(func() {
		EnsureOperatorNamespaceExists(ctx, k8sClient)
		EnsureTestNamespaceExists(ctx, k8sClient)
	})

	BeforeEach(func() {
		createdObjectsCollectorManagerTest = make([]client.Object, 0)
		leaderElectionAware = NewLeaderElectionAwareMock(true)
		oTelColResourceManager := otelcolresources.NewOTelColResourceManager(
			k8sClient,
			nil,
			k8sClient.Scheme(),
			OperatorManagerDeployment,
			util.CollectorConfig{
				Images:            TestImages,
				OperatorNamespace: operatorNamespace,
				NamePrefix:        ManagedResourceNamePrefixTest,
			},
			leaderElectionAware,
		)
		collectorManager = NewCollectorManager(
			k8sClient,
			nodeMetadataClient,
			util.ExtraConfigDefaults,
			util.ExtraConfigDefaults,
			false,
			false,
			oTelColResourceManager,
		)
	})

	AfterEach(func() {
		createdObjectsCollectorManagerTest = DeleteAllCreatedObjects(ctx, k8sClient, createdObjectsCollectorManagerTest)
		DeleteAllEvents(ctx, clientset, operatorNamespace)
		err := k8sClient.DeleteAllOf(ctx, &corev1.ConfigMap{}, client.InNamespace(operatorNamespace))
		Expect(err).ToNot(HaveOccurred())
	})

	Describe("when validation checks fail", func() {
		BeforeEach(func() {
			CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		})

		AfterEach(func() {
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		It("should fail if no endpoint is provided", func() {
			operatorConfig := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
			operatorConfig.Spec.Exports = []dash0common.Export{
				{
					Dash0: &dash0common.Dash0Configuration{
						Authorization: dash0common.Authorization{
							Token: &AuthorizationTokenTest,
						},
					},
				},
			}
			Expect(k8sClient.Update(ctx, operatorConfig)).To(HaveOccurred())
		})

		It("should fail if neither authorization token nor secret ref are provided for Dash0 exporter", func() {
			operatorConfig := LoadOperatorConfigurationResourceOrFail(ctx, k8sClient, Default)
			operatorConfig.Spec.Exports = []dash0common.Export{
				{
					Dash0: &dash0common.Dash0Configuration{
						Endpoint:      EndpointDash0Test,
						Authorization: dash0common.Authorization{},
					},
				},
			}
			Expect(k8sClient.Update(ctx, operatorConfig)).To(HaveOccurred())
		})
	})

	Describe("when creating OpenTelemetry collector resources", func() {

		AfterEach(func() {
			_, err := collectorManager.oTelColResourceManager.DeleteResources(
				ctx,
				util.ExtraConfigDefaults,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())

			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		It("should do nothing if there is no operator configuration resource and also no monitoring resource", func() {
			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
		})

		It("should create the Dash0 collectors based on the operator configuration's export settings", func() {
			CreateDefaultOperatorConfigurationResource(
				ctx,
				k8sClient,
			)
			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)
		})

		It("should leave the collectors unchanged without an error if the tls settings of a default export reference a missing secret", func() {
			CreateOperatorConfigurationResourceWithSpec(
				ctx,
				k8sClient,
				dash0v1alpha1.Dash0OperatorConfigurationSpec{
					Exports: []dash0common.Export{{
						Grpc: &dash0common.GrpcConfiguration{
							Endpoint: EndpointGrpcTest,
							Tls: &dash0common.TlsConfiguration{
								Ca: &dash0common.CertificateSource{
									SecretKeyRef: &dash0common.SecretKeySelector{Name: "missing-ca", Key: "ca.crt"},
								},
							},
						},
					}},
				},
			)
			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
		})

		It("should do nothing if there is no operator configuration resource even if there is a monitoring resource with export", func() {
			// With the new implementation, an operator configuration is required for default exporters.
			// Monitoring resources only provide namespaced exporters.
			monitoringResource := EnsureMonitoringResourceWithSpecExistsAndIsAvailable(
				ctx,
				k8sClient,
				dash0v1beta1.Dash0MonitoringSpec{
					Exports: []dash0common.Export{
						{
							Dash0: &dash0common.Dash0Configuration{
								Endpoint: EndpointDash0TestAlternative,
								Authorization: dash0common.Authorization{
									Token: &AuthorizationTokenTestAlternative,
								},
							},
						},
					},
				},
			)
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, monitoringResource)

			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			// No collector resources should be created without an operator configuration
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
		})

		It("should do nothing if the operator configuration resource has telemetryCollection.enabled=false", func() {
			CreateOperatorConfigurationResourceWithSpec(
				ctx,
				k8sClient,
				dash0v1alpha1.Dash0OperatorConfigurationSpec{
					TelemetryCollection: dash0v1alpha1.TelemetryCollection{
						Enabled: new(false),
					},
				},
			)
			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
		})

		It("should do nothing if the operator configuration resource has no export", func() {
			CreateOperatorConfigurationResourceWithSpec(
				ctx,
				k8sClient,
				dash0v1alpha1.Dash0OperatorConfigurationSpec{},
			)
			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
		})
	})

	Describe("when updating OpenTelemetry collector resources", func() {

		BeforeEach(func() {
			// Create operator configuration resource - required for collector creation
			CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
			// creating a valid monitoring resource beforehand, just so we get past the
			// m.findAllMonitoringResources step.
			resource := EnsureMonitoringResourceExistsAndIsAvailable(
				ctx,
				k8sClient,
			)
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, resource)
		})

		AfterEach(func() {
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		It("should update the resources", func() {
			err := k8sClient.Create(ctx, &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      ExpectedDaemonSetCollectorConfigMapName,
					Namespace: operatorNamespace,
					Labels: map[string]string{
						"wrong-key": "value",
					},
					Annotations: map[string]string{
						"wrong-key": "value",
					},
				},
				Data: map[string]string{
					"wrong-key": "{}",
				},
			})
			Expect(err).ToNot(HaveOccurred())

			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)

			// verify that all wrong properties that we have set up initially have been removed
			cm := GetOTelColDaemonSetConfigMap(ctx, k8sClient, operatorNamespace)
			Expect(cm.Data).To(HaveKey("config.yaml"))
			Expect(cm.Data).ToNot(HaveKey("wrong-key"))
			Expect(cm.Labels).ToNot(HaveKey("wrong-key"))
			Expect(cm.Annotations).ToNot(HaveKey("wrong-key"))
		})
	})

	Describe("when deciding whether to delete the OpenTelemetry collector resources", func() {

		AfterEach(func() {
			_, err := collectorManager.oTelColResourceManager.DeleteResources(
				ctx,
				util.ExtraConfigDefaults,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())

			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		It("should not delete the collector if there is an operator configuration and the Dash0 monitoring resource that is being deleted is the only one left", func() {
			CreateDefaultOperatorConfigurationResource(
				ctx,
				k8sClient,
			)

			resourceName := types.NamespacedName{Namespace: TestNamespaceName, Name: "dash0-monitoring-test-resource-1"}
			monitoringResource := EnsureMonitoringResourceExistsInNamespaceAndIsAvailable(ctx, k8sClient, resourceName)
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, monitoringResource)

			// Let the manager create the collector so there is something to delete.
			_, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)

			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			// verify the collector is not deleted even if the monitoring resource provided as a parameter is the only
			// one left, when there is still an operator configuration left,
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)
		})

		It("should not delete the collector if there is an operator configuration resource and no monitoring resource exists", func() {
			CreateDefaultOperatorConfigurationResource(
				ctx,
				k8sClient,
			)

			// Let the manager create the collector so there is something to delete.
			monitoringResource := EnsureMonitoringResourceExistsAndIsAvailable(
				ctx,
				k8sClient,
			)
			_, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)

			Expect(k8sClient.Delete(ctx, monitoringResource)).To(Succeed())

			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			// verify the collector is not deleted even if the last monitoring resource has been deleted, but there is
			// still an operator configuration left,
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)
		})

		It("should not delete the collector if there is an operator configuration resource and multiple monitoring resources exist", func() {
			CreateDefaultOperatorConfigurationResource(
				ctx,
				k8sClient,
			)

			// create multiple monitoring resources
			firstName := types.NamespacedName{Namespace: TestNamespaceName, Name: "dash0-monitoring-test-resource-1"}
			firstDash0MonitoringResource := EnsureMonitoringResourceExistsInNamespaceAndIsAvailable(ctx, k8sClient, firstName)
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, firstDash0MonitoringResource)

			secondName := types.NamespacedName{Namespace: TestNamespaceName, Name: "dash0-monitoring-test-resource-2"}
			secondDash0MonitoringResource := EnsureMonitoringResourceExistsInNamespaceAndIsAvailable(ctx, k8sClient, secondName)
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, secondDash0MonitoringResource)

			thirdName := types.NamespacedName{Namespace: TestNamespaceName, Name: "dash0-monitoring-test-resource-3"}
			thirdDash0MonitoringResource := EnsureMonitoringResourceExistsInNamespaceAndIsAvailable(ctx, k8sClient, thirdName)
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, thirdDash0MonitoringResource)

			// Let the manager create the collector so there is something to delete.
			_, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)

			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			// since operator configuration exists, the collector resources should not be deleted
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)
		})

		It("should delete the Dash0 collectors if operator configuration has telemetryCollection.enabled=false ", func() {
			operatorConfiguration := CreateDefaultOperatorConfigurationResource(
				ctx,
				k8sClient,
			)
			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)

			operatorConfiguration.Spec.TelemetryCollection.Enabled = new(false)
			Expect(k8sClient.Update(ctx, operatorConfiguration)).To(Succeed())

			hasBeenReconciled, err = collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
		})

		It("should delete the collector if the operator configuration is deleted", func() {
			operatorConfigurationResource := CreateDefaultOperatorConfigurationResource(
				ctx,
				k8sClient,
			)

			_, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)

			Expect(k8sClient.Delete(ctx, operatorConfigurationResource)).To(Succeed())

			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
		})

		It("should delete the collector if the operator configuration is deleted even if monitoring resources with export exist", func() {
			operatorConfigurationResource := CreateDefaultOperatorConfigurationResource(
				ctx,
				k8sClient,
			)

			resourceName := types.NamespacedName{Namespace: TestNamespaceName, Name: "dash0-monitoring-test-resource-1"}
			monitoringResource := EnsureMonitoringResourceExistsInNamespaceAndIsAvailable(ctx, k8sClient, resourceName)
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, monitoringResource)

			// Let the manager create the collector so there is something to delete.
			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)

			// Delete the operator configuration
			Expect(k8sClient.Delete(ctx, operatorConfigurationResource)).To(Succeed())

			hasBeenReconciled, err = collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			// verify the collector is deleted when operator config is removed,
			// even if monitoring resources with export still exist
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
		})
	})

	Describe("when checking availability zone coverage of the Signal Control collector", func() {
		var warnings []string
		var recordingLogger logd.Logger

		BeforeEach(func() {
			warnings = nil
			recordingLogger = logd.NewLogger(funcr.New(func(prefix string, args string) {
				warnings = append(warnings, args)
			}, funcr.Options{}))
		})

		It("warns with the Signal Control collector wording, lists nodes at most once per interval, and re-checks on a "+
			"replica change", func() {
			for _, zone := range []string{"zone-a", "zone-b", "zone-c"} {
				node := &corev1.Node{
					ObjectMeta: metav1.ObjectMeta{
						Name:   "zone-coverage-test-" + zone,
						Labels: map[string]string{corev1.LabelTopologyZone: zone},
					},
				}
				Expect(k8sClient.Create(ctx, node)).To(Succeed())
				DeferCleanup(func() {
					Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, node))).To(Succeed())
				})
			}

			currentTime := time.Unix(0, 0)
			manager := &CollectorManager{}
			twoReplicas := util.ExtraConfig{SignalControlCollectorReplicas: 2}
			threeReplicas := util.ExtraConfig{SignalControlCollectorReplicas: 3}

			// The node list is served from the API server's watch cache, which may not have caught up with the nodes
			// created above yet. A fresh reporter on every attempt makes each one a first check that lists the nodes.
			Eventually(func(g Gomega) {
				warnings = nil
				manager.zoneCoverageReporter = cluster.NewZoneCoverageReporter(
					nodeMetadataClient, cluster.WithClock(func() time.Time { return currentTime }))
				manager.warnAboutInsufficientZoneCoverage(ctx, twoReplicas, recordingLogger)
				g.Expect(warnings).To(HaveLen(1))
				g.Expect(warnings[0]).To(ContainSubstring("3 availability zones"))
				g.Expect(warnings[0]).To(ContainSubstring("2 replicas"))
				g.Expect(warnings[0]).To(ContainSubstring("signalControlCollectorReplicas"))
			}).Should(Succeed())

			// Within the interval and with an unchanged replica count, the node list is skipped and nothing is logged.
			warnings = nil
			manager.warnAboutInsufficientZoneCoverage(ctx, twoReplicas, recordingLogger)
			Expect(warnings).To(BeEmpty())

			// A replica change bypasses the interval: the check runs again and, now sufficient, logs the info.
			warnings = nil
			manager.warnAboutInsufficientZoneCoverage(ctx, threeReplicas, recordingLogger)
			Expect(warnings).To(HaveLen(1))
			Expect(warnings[0]).To(ContainSubstring("cross-zone traffic is avoided"))

			// Once the interval has elapsed the periodic check runs again; back to two replicas, it warns once more.
			currentTime = currentTime.Add(cluster.ZoneCoverageCheckInterval)
			warnings = nil
			manager.warnAboutInsufficientZoneCoverage(ctx, twoReplicas, recordingLogger)
			Expect(warnings).To(HaveLen(1))
			Expect(warnings[0]).To(ContainSubstring("incurs cross-zone traffic cost"))

			// A further periodic check in the same state does not warn again.
			currentTime = currentTime.Add(cluster.ZoneCoverageCheckInterval)
			warnings = nil
			manager.warnAboutInsufficientZoneCoverage(ctx, twoReplicas, recordingLogger)
			Expect(warnings).To(BeEmpty())
		})
	})

	Describe("when Signal Control is enabled", func() {
		BeforeEach(func() {
			CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
			scResource := &dash0v1alpha1.Dash0SignalControl{
				ObjectMeta: metav1.ObjectMeta{Name: "dash0-signal-control-test"},
				Spec:       dash0v1alpha1.Dash0SignalControlSpec{Enabled: ptr.To(true)},
			}
			Expect(k8sClient.Create(ctx, scResource)).To(Succeed())
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, scResource)
		})

		AfterEach(func() {
			_, err := collectorManager.oTelColResourceManager.DeleteResources(ctx, util.ExtraConfigDefaults, logger)
			Expect(err).ToNot(HaveOccurred())
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		It("deploys the Signal Control collector when enabled", func() {
			collectorManager = newCollectorManagerWithSignalControlEnabled()

			_, err := collectorManager.ReconcileOpenTelemetryCollector(ctx)
			Expect(err).ToNot(HaveOccurred())

			cm := GetSignalControlCollectorConfigMap(ctx, k8sClient, operatorNamespace)
			Expect(cm.Data["config.yaml"]).To(ContainSubstring("dash0settingsonedgeextension"))

			// The daemonset forwards to the Signal Control collector instead of applying Signal Control itself.
			daemonSetConfig := GetOTelColDaemonSetConfigMap(ctx, k8sClient, operatorNamespace).Data["config.yaml"]
			Expect(daemonSetConfig).ToNot(ContainSubstring("dash0settingsonedgeextension"))
			Expect(daemonSetConfig).To(ContainSubstring("otlp/signal-control-collector"))
		})

		It("deploys no Signal Control collector when the operator configuration has no Dash0 export", func() {
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
			CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, dash0v1alpha1.Dash0OperatorConfigurationSpec{
				SelfMonitoring: dash0v1alpha1.SelfMonitoring{Enabled: ptr.To(false)},
				Exports:        []dash0common.Export{*HttpExportTest()},
			})
			collectorManager = newCollectorManagerWithSignalControlEnabled()

			_, err := collectorManager.ReconcileOpenTelemetryCollector(ctx)
			Expect(err).ToNot(HaveOccurred())

			VerifySignalControlCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
			daemonSetConfig := GetOTelColDaemonSetConfigMap(ctx, k8sClient, operatorNamespace).Data["config.yaml"]
			Expect(daemonSetConfig).ToNot(ContainSubstring("dash0settingsonedgeextension"))
			Expect(daemonSetConfig).ToNot(ContainSubstring("otlp/signal-control-collector"))
		})
	})

	Describe("in SCE-only mode", func() {
		var warnings []string
		var recordingLogger logd.Logger
		var operatorConfiguration *dash0v1alpha1.Dash0OperatorConfiguration

		BeforeEach(func() {
			warnings = nil
			recordingLogger = logd.NewLogger(funcr.New(func(_ string, args string) {
				warnings = append(warnings, args)
			}, funcr.Options{}))
			operatorConfiguration = CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
		})

		// SCE-only mode is active when telemetry collection is disabled via Helm, which also disables it in the operator
		// configuration resource.
		disableTelemetryCollection := func() {
			operatorConfiguration.Spec.TelemetryCollection.Enabled = new(false)
			Expect(k8sClient.Update(ctx, operatorConfiguration)).To(Succeed())
		}

		AfterEach(func() {
			_, err := collectorManager.oTelColResourceManager.DeleteResources(ctx, util.ExtraConfigDefaults, logger)
			Expect(err).ToNot(HaveOccurred())
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		createSignalControlResource := func() {
			scResource := &dash0v1alpha1.Dash0SignalControl{
				ObjectMeta: metav1.ObjectMeta{Name: "dash0-signal-control-test"},
				Spec:       dash0v1alpha1.Dash0SignalControlSpec{Enabled: ptr.To(true)},
			}
			Expect(k8sClient.Create(ctx, scResource)).To(Succeed())
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, scResource)
		}

		It("removes the daemonset and deployment collectors and keeps the Signal Control collector", func() {
			createSignalControlResource()
			collectorManager = newCollectorManagerWithSignalControlEnabled()
			_, err := collectorManager.ReconcileOpenTelemetryCollector(ctx)
			Expect(err).ToNot(HaveOccurred())
			VerifyResourceExists(ctx, k8sClient, operatorNamespace, ExpectedDaemonSetName, &appsv1.DaemonSet{})
			VerifyResourceExists(ctx, k8sClient, operatorNamespace, ExpectedDeploymentName, &appsv1.Deployment{})

			disableTelemetryCollection()
			collectorManager = newCollectorManagerWithSceOnlyMode()
			_, err = collectorManager.ReconcileOpenTelemetryCollector(ctx)
			Expect(err).ToNot(HaveOccurred())

			VerifyResourceDoesNotExist(ctx, k8sClient, operatorNamespace, ExpectedDaemonSetName, &appsv1.DaemonSet{})
			VerifyResourceDoesNotExist(ctx, k8sClient, operatorNamespace, ExpectedDeploymentName, &appsv1.Deployment{})
			VerifyResourceExists(
				ctx, k8sClient, operatorNamespace, ExpectedSignalControlCollectorName, &appsv1.Deployment{})
			cm := GetSignalControlCollectorConfigMap(ctx, k8sClient, operatorNamespace)
			Expect(cm.Data["config.yaml"]).To(ContainSubstring("dash0settingsonedgeextension"))
		})

		It("deploys no collector and warns when there is no Signal Control resource", func() {
			disableTelemetryCollection()
			collectorManager = newCollectorManagerWithSceOnlyMode()
			_, err := collectorManager.reconcileOpenTelemetryCollector(ctx, recordingLogger)
			Expect(err).ToNot(HaveOccurred())

			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
			VerifySignalControlCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
			Expect(warnings).To(ContainElement(ContainSubstring("SCE-only mode is active")))
		})

		It("does not warn when the Signal Control collector is deployed", func() {
			createSignalControlResource()
			disableTelemetryCollection()
			collectorManager = newCollectorManagerWithSceOnlyMode()
			_, err := collectorManager.reconcileOpenTelemetryCollector(ctx, recordingLogger)
			Expect(err).ToNot(HaveOccurred())

			Expect(warnings).ToNot(ContainElement(ContainSubstring("SCE-only mode is active")))
		})
	})

	Describe("when component settings are configured in the custom resources", func() {
		helmToleration := corev1.Toleration{Key: "helm", Operator: corev1.TolerationOpExists}
		resourceToleration := corev1.Toleration{Key: "resource", Operator: corev1.TolerationOpExists}

		BeforeEach(func() {
			spec := OperatorConfigurationResourceDefaultSpec
			spec.Components = &dash0v1alpha1.OperatorConfigurationComponents{
				DaemonSetCollector: &dash0v1alpha1.DaemonSetCollectorSettings{
					CollectorContainerResources: &dash0v1alpha1.ContainerResourcesWithGoMemLimit{
						ContainerResources: dash0v1alpha1.ContainerResources{
							Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("700Mi")},
						},
					},
					WorkloadSettings: dash0v1alpha1.WorkloadSettings{
						Labels:      map[string]string{"daemonset-label": "resource"},
						Tolerations: []corev1.Toleration{resourceToleration},
					},
				},
				DeploymentCollector: &dash0v1alpha1.DeploymentCollectorSettings{
					WorkloadSettings: dash0v1alpha1.WorkloadSettings{
						PodLabels: map[string]string{"deployment-pod-label": "resource"},
					},
				},
			}
			CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, spec)
			scResource := &dash0v1alpha1.Dash0SignalControl{
				ObjectMeta: metav1.ObjectMeta{Name: "dash0-signal-control-test"},
				Spec: dash0v1alpha1.Dash0SignalControlSpec{
					Enabled: ptr.To(true),
					Components: &dash0v1alpha1.SignalControlComponents{
						Collector: &dash0v1alpha1.SignalControlCollectorSettings{
							Replicas: ptr.To(int32(3)),
							WorkloadSettings: dash0v1alpha1.WorkloadSettings{
								PodAnnotations: map[string]string{"signal-control-annotation": "resource"},
							},
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, scResource)).To(Succeed())
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, scResource)
			monitoringResource := EnsureMonitoringResourceExistsAndIsAvailable(ctx, k8sClient)
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, monitoringResource)
		})

		AfterEach(func() {
			_, err := collectorManager.oTelColResourceManager.DeleteResources(ctx, util.ExtraConfigDefaults, logger)
			Expect(err).ToNot(HaveOccurred())
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		It("should apply the settings of the custom resources instead of the Helm values", func() {
			collectorManager = newCollectorManagerWithSignalControlEnabled()
			fileConfig := util.ExtraConfigDefaults
			fileConfig.DaemonSetTolerations = []corev1.Toleration{helmToleration}
			fileConfig.CollectorDaemonSetLabels = map[string]string{"helm-label": "helm"}
			fileConfig.CollectorDaemonSetPodLabels = map[string]string{"helm-pod-label": "helm"}
			fileConfig.SignalControlCollectorReplicas = 4
			collectorManager.extraConfig.Store(&fileConfig)

			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())

			ds := VerifyResourceExists(
				ctx, k8sClient, operatorNamespace, ExpectedDaemonSetName, &appsv1.DaemonSet{},
			).(*appsv1.DaemonSet)
			Expect(ds.Labels).To(HaveKeyWithValue("daemonset-label", "resource"))
			Expect(ds.Labels).ToNot(HaveKey("helm-label"))
			Expect(ds.Spec.Template.Labels).To(HaveKeyWithValue("helm-pod-label", "helm"))
			Expect(ds.Spec.Template.Spec.Tolerations).To(Equal([]corev1.Toleration{resourceToleration}))
			collectorContainerIdx := slices.IndexFunc(ds.Spec.Template.Spec.Containers, func(c corev1.Container) bool {
				return c.Name == "opentelemetry-collector"
			})
			collectorContainer := ds.Spec.Template.Spec.Containers[collectorContainerIdx]
			Expect(collectorContainer.Resources.Limits.Memory().String()).To(Equal("700Mi"))
			Expect(collectorContainer.Resources.Requests.Memory().String()).To(Equal("500Mi"))

			deployment := VerifyResourceExists(
				ctx, k8sClient, operatorNamespace, ExpectedDeploymentName, &appsv1.Deployment{},
			).(*appsv1.Deployment)
			Expect(deployment.Spec.Template.Labels).To(HaveKeyWithValue("deployment-pod-label", "resource"))

			signalControlCollector := VerifyResourceExists(
				ctx, k8sClient, operatorNamespace, ExpectedSignalControlCollectorName, &appsv1.Deployment{},
			).(*appsv1.Deployment)
			Expect(signalControlCollector.Spec.Replicas).To(Equal(ptr.To(int32(3))))
			Expect(signalControlCollector.Spec.Template.Annotations).To(
				HaveKeyWithValue("signal-control-annotation", "resource"))
		})
	})

	Describe("when tracking the target-allocator mTLS client cert secret", func() {
		AfterEach(func() {
			_, err := collectorManager.oTelColResourceManager.DeleteResources(ctx, util.ExtraConfigDefaults, logger)
			Expect(err).ToNot(HaveOccurred())
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		reconcile := func() {
			GinkgoHelper()
			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
		}

		It("should not track a secret before the first reconciliation or if mTLS is disabled", func() {
			Expect(collectorManager.TargetAllocatorMtlsClientCertSecretName()).To(BeEmpty())
			CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
			reconcile()
			Expect(collectorManager.TargetAllocatorMtlsClientCertSecretName()).To(BeEmpty())
		})

		It("should track the client cert secret from the Helm values", func() {
			CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
			fileConfig := util.ExtraConfigDefaults
			fileConfig.TargetAllocatorMtlsEnabled = true
			fileConfig.TargetAllocatorMtlsServerCertSecretName = "helm-server-cert"
			fileConfig.TargetAllocatorMtlsClientCertSecretName = "helm-client-cert"
			collectorManager.extraConfig.Store(&fileConfig)

			reconcile()
			Expect(collectorManager.TargetAllocatorMtlsClientCertSecretName()).To(Equal("helm-client-cert"))
		})

		It("should track the client cert secret from the operator configuration resource", func() {
			spec := OperatorConfigurationResourceDefaultSpec
			spec.Components = &dash0v1alpha1.OperatorConfigurationComponents{
				TargetAllocator: &dash0v1alpha1.TargetAllocatorSettings{
					MTls: &dash0v1alpha1.TargetAllocatorMTls{
						Enabled:              ptr.To(true),
						ServerCertSecretName: "resource-server-cert",
						ClientCertSecretName: "resource-client-cert",
					},
				},
			}
			CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, spec)
			fileConfig := util.ExtraConfigDefaults
			fileConfig.TargetAllocatorMtlsEnabled = true
			fileConfig.TargetAllocatorMtlsServerCertSecretName = "helm-server-cert"
			fileConfig.TargetAllocatorMtlsClientCertSecretName = "helm-client-cert"
			collectorManager.extraConfig.Store(&fileConfig)

			reconcile()
			Expect(collectorManager.TargetAllocatorMtlsClientCertSecretName()).To(Equal("resource-client-cert"))
		})
	})

	Describe("when this replica becomes leader", func() {
		const goMemLimitWarning = "the configured GOMEMLIMIT is not below the memory_limiter soft limit"
		// the final log message of createOrUpdateOpenTelemetryCollector, whether resources have changed or not
		const reconciliationFinished = `"msg"="OpenTelemetry collector Kubernetes resources `

		var mutex sync.Mutex
		var logged []string
		var recordingCtx context.Context

		countLogged := func(substring string) int {
			mutex.Lock()
			defer mutex.Unlock()
			count := 0
			for _, entry := range logged {
				if strings.Contains(entry, substring) {
					count++
				}
			}
			return count
		}

		BeforeEach(func() {
			monitoringResource := EnsureMonitoringResourceExistsAndIsAvailable(ctx, k8sClient)
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, monitoringResource)

			logged = nil
			recordingCtx = log.IntoContext(ctx, funcr.New(func(_ string, args string) {
				mutex.Lock()
				defer mutex.Unlock()
				logged = append(logged, args)
			}, funcr.Options{Verbosity: 1}))
		})

		createOperatorConfigurationWithGoMemLimitInversion := func() {
			spec := OperatorConfigurationResourceDefaultSpec
			spec.Components = &dash0v1alpha1.OperatorConfigurationComponents{
				DaemonSetCollector: &dash0v1alpha1.DaemonSetCollectorSettings{
					CollectorContainerResources: &dash0v1alpha1.ContainerResourcesWithGoMemLimit{
						ContainerResources: dash0v1alpha1.ContainerResources{
							Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("500Mi")},
						},
						GoMemLimit: "450MiB",
					},
				},
			}
			CreateOperatorConfigurationResourceWithSpec(ctx, k8sClient, spec)
		}

		AfterEach(func() {
			_, err := collectorManager.oTelColResourceManager.DeleteResources(ctx, util.ExtraConfigDefaults, logger)
			Expect(err).ToNot(HaveOccurred())
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		It("should reconcile again to log the warnings that have been skipped before", func() {
			createOperatorConfigurationWithGoMemLimitInversion()
			leaderElectionAware.SetLeader(false)
			_, err := collectorManager.ReconcileOpenTelemetryCollector(recordingCtx)
			Expect(err).ToNot(HaveOccurred())
			Expect(countLogged(goMemLimitWarning)).To(Equal(0))

			leaderElectionAware.SetLeader(true)
			collectorManager.NotifyOperatorManagerJustBecameLeader(recordingCtx, logd.FromContext(recordingCtx))
			Eventually(func() int {
				return countLogged(reconciliationFinished)
			}, 5*time.Second, 20*time.Millisecond).Should(Equal(2))
			Expect(countLogged(goMemLimitWarning)).To(Equal(1))
		})

		It("should not reconcile again if no warnings have been skipped", func() {
			createOperatorConfigurationWithGoMemLimitInversion()
			_, err := collectorManager.ReconcileOpenTelemetryCollector(recordingCtx)
			Expect(err).ToNot(HaveOccurred())
			Expect(countLogged(reconciliationFinished)).To(Equal(1))

			collectorManager.NotifyOperatorManagerJustBecameLeader(recordingCtx, logd.FromContext(recordingCtx))
			Consistently(func() int {
				return countLogged(reconciliationFinished)
			}, 500*time.Millisecond, 100*time.Millisecond).Should(Equal(1))
			Expect(countLogged(goMemLimitWarning)).To(Equal(1))
		})

		DescribeTable("an inversion in the Signal Control resource",
			func(enabled bool, expectedWarnings int) {
				CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
				scResource := &dash0v1alpha1.Dash0SignalControl{
					ObjectMeta: metav1.ObjectMeta{Name: "dash0-signal-control-test"},
					Spec: dash0v1alpha1.Dash0SignalControlSpec{
						Enabled: ptr.To(enabled),
						Components: &dash0v1alpha1.SignalControlComponents{
							Collector: &dash0v1alpha1.SignalControlCollectorSettings{
								CollectorContainerResources: &dash0v1alpha1.ContainerResourcesWithGoMemLimit{
									ContainerResources: dash0v1alpha1.ContainerResources{
										Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("500Mi")},
									},
									GoMemLimit: "450MiB",
								},
							},
						},
					},
				}
				Expect(k8sClient.Create(ctx, scResource)).To(Succeed())
				createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, scResource)
				collectorManager = newCollectorManagerWithSignalControlEnabled()

				_, err := collectorManager.ReconcileOpenTelemetryCollector(recordingCtx)
				Expect(err).ToNot(HaveOccurred())
				Expect(countLogged(goMemLimitWarning)).To(Equal(expectedWarnings))
			},
			Entry("should be logged if Signal Control is enabled", true, 1),
			Entry("should not be logged if Signal Control is disabled", false, 0),
		)

		It("should reconcile again for an inversion in the extra config map", func() {
			CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
			extraConfig := util.ExtraConfigDefaults
			extraConfig.CollectorDaemonSetCollectorContainerResources = util.ResourceRequirementsWithGoMemLimit{
				Limits:     corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("500Mi")},
				GoMemLimit: "450MiB",
			}
			collectorManager.extraConfig.Store(&extraConfig)
			leaderElectionAware.SetLeader(false)
			_, err := collectorManager.ReconcileOpenTelemetryCollector(recordingCtx)
			Expect(err).ToNot(HaveOccurred())
			Expect(countLogged(goMemLimitWarning)).To(Equal(0))

			leaderElectionAware.SetLeader(true)
			collectorManager.NotifyOperatorManagerJustBecameLeader(recordingCtx, logd.FromContext(recordingCtx))
			Eventually(func() int {
				return countLogged(reconciliationFinished)
			}, 5*time.Second, 20*time.Millisecond).Should(Equal(2))
			Expect(countLogged(goMemLimitWarning)).To(Equal(1))
		})

		It("should not log an inversion in the extra config map that spec.components replaces", func() {
			createOperatorConfigurationWithGoMemLimitInversion()
			extraConfig := util.ExtraConfigDefaults
			extraConfig.CollectorDaemonSetCollectorContainerResources = util.ResourceRequirementsWithGoMemLimit{
				Limits:     corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("500Mi")},
				GoMemLimit: "400MiB",
			}
			collectorManager.extraConfig.Store(&extraConfig)
			_, err := collectorManager.ReconcileOpenTelemetryCollector(recordingCtx)
			Expect(err).ToNot(HaveOccurred())
			Expect(countLogged(goMemLimitWarning)).To(Equal(1))
			Expect(countLogged(`"gomemlimit"="450MiB"`)).To(Equal(1))
			Expect(countLogged(`"gomemlimit"="400MiB"`)).To(Equal(0))
		})
	})

	Describe("when handling concurrent reconciliation requests", func() {
		BeforeEach(func() {
			CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
			resource := EnsureMonitoringResourceExistsAndIsAvailable(
				ctx,
				k8sClient,
			)
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, resource)
		})

		AfterEach(func() {
			_, err := collectorManager.oTelColResourceManager.DeleteResources(
				ctx,
				util.ExtraConfigDefaults,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())

			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		It("does not reconcile when a reconciliation is already in progress, but does not lose the trigger", func() {
			// Occupy the manager's reconcile guard and trigger a reconciliation from within it, the way a watch event
			// or an extra config map update would arrive while a reconciliation is running.
			executions := 0
			var skippedHasBeenReconciled bool
			var skippedErr error
			_, err := collectorManager.reconcileGuard.Run(func() (bool, error) {
				executions++
				if executions == 1 {
					skippedHasBeenReconciled, skippedErr = collectorManager.ReconcileOpenTelemetryCollector(ctx)
				}
				return true, nil
			}, nil, nil)

			Expect(err).ToNot(HaveOccurred())
			Expect(skippedErr).ToNot(HaveOccurred())
			Expect(skippedHasBeenReconciled).To(BeFalse())
			// The reconciliation was not executed, so no resources were created ...
			VerifyCollectorResourcesDoNotExist(ctx, k8sClient, operatorNamespace)
			// ... but the trigger was recorded and the guard repeated the reconciliation once, instead of dropping it.
			Expect(executions).To(Equal(2))

			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(ctx)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)
		})
	})

	Describe("when updating the extra config map", func() {
		BeforeEach(func() {
			// Create operator configuration resource - required for collector creation
			CreateDefaultOperatorConfigurationResource(ctx, k8sClient)
			// creating a valid monitoring resource beforehand, just so we get past the
			// m.findAllMonitoringResources step.
			resource := EnsureMonitoringResourceExistsAndIsAvailable(
				ctx,
				k8sClient,
			)
			createdObjectsCollectorManagerTest = append(createdObjectsCollectorManagerTest, resource)
		})

		AfterEach(func() {
			_, err := collectorManager.oTelColResourceManager.DeleteResources(
				ctx,
				util.ExtraConfigDefaults,
				logger,
			)
			Expect(err).ToNot(HaveOccurred())

			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
		})

		It("should ignore updates if extra config map content has not changed", func() {
			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)

			collectorManager.UpdateExtraConfig(ctx, util.ExtraConfigDefaults, logger)
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)
		})

		It("should apply updates if extra config map content has changed", func() {
			hasBeenReconciled, err := collectorManager.ReconcileOpenTelemetryCollector(
				ctx,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(hasBeenReconciled).To(BeTrue())
			VerifyCollectorResources(ctx, k8sClient, operatorNamespace, EndpointDash0Test, AuthorizationDefaultEnvVar, AuthorizationTokenTest)

			changedConfig := util.ExtraConfigDefaults
			changedConfig.CollectorDaemonSetCollectorContainerResources = util.ResourceRequirementsWithGoMemLimit{
				Limits: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("600Mi"),
				},
				GoMemLimit: "500MiB",
				Requests: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("600Mi"),
				},
			}
			changedConfig.CollectorFilelogOffsetStorageVolume = &corev1.Volume{
				Name: "filelogreceiver-offsets",
				VolumeSource: corev1.VolumeSource{
					HostPath: &corev1.HostPathVolumeSource{
						Path: "/data/dash0-operator/offset-storage",
						Type: ptr.To(corev1.HostPathDirectoryOrCreate),
					},
				},
			}
			changedConfig.DaemonSetTolerations = []corev1.Toleration{
				{
					Key:      "test-key",
					Operator: corev1.TolerationOpEqual,
					Value:    "test-value",
					Effect:   corev1.TaintEffectNoSchedule,
				},
			}
			collectorManager.UpdateExtraConfig(ctx, changedConfig, logger)

			ds_ := VerifyResourceExists(
				ctx,
				k8sClient,
				operatorNamespace,
				ExpectedDaemonSetName,
				&appsv1.DaemonSet{},
			)
			ds := ds_.(*appsv1.DaemonSet)
			podSpec := ds.Spec.Template.Spec
			initContainers := podSpec.InitContainers
			Expect(initContainers).To(HaveLen(1))
			Expect(initContainers[0].Name).To(Equal("filelog-offset-volume-ownership"))
			Expect(initContainers[0].Image).To(Equal(TestImages.FilelogOffsetVolumeOwnershipImage))
			containers := podSpec.Containers
			Expect(containers).To(HaveLen(2))

			collectorContainerIdx := slices.IndexFunc(containers, func(c corev1.Container) bool {
				return c.Name == "opentelemetry-collector"
			})
			collectorContainer := containers[collectorContainerIdx]
			Expect(collectorContainer.Resources.Limits.Memory().String()).To(Equal("600Mi"))
			Expect(collectorContainer.Resources.Requests.Memory().String()).To(Equal("600Mi"))
			Expect(collectorContainer.Env).To(ContainElement(MatchEnvVar("GOMEMLIMIT", "500MiB")))

			Expect(podSpec.Volumes).To(ContainElement(MatchVolume("filelogreceiver-offsets")))
			offsetStorageVolumeIdx := slices.IndexFunc(podSpec.Volumes, func(c corev1.Volume) bool {
				return c.Name == "filelogreceiver-offsets"
			})
			offsetStorageVolume := podSpec.Volumes[offsetStorageVolumeIdx]
			Expect(offsetStorageVolume.HostPath).ToNot(BeNil())
			Expect(offsetStorageVolume.HostPath.Path).To(Equal("/data/dash0-operator/offset-storage"))
			Expect(offsetStorageVolume.HostPath.Type).ToNot(BeNil())
			Expect(*offsetStorageVolume.HostPath.Type).To(Equal(corev1.HostPathDirectoryOrCreate))

			Expect(podSpec.Tolerations).To(HaveLen(1))
			toleration := podSpec.Tolerations[0]
			Expect(toleration.Key).To(Equal("test-key"))
			Expect(toleration.Operator).To(Equal(corev1.TolerationOpEqual))
			Expect(toleration.Value).To(Equal("test-value"))
			Expect(toleration.Effect).To(Equal(corev1.TaintEffectNoSchedule))
		})
	})
})

func newCollectorManagerWithSignalControlEnabled() *CollectorManager {
	return newSignalControlCollectorManager(false)
}

func newCollectorManagerWithSceOnlyMode() *CollectorManager {
	return newSignalControlCollectorManager(true)
}

func newSignalControlCollectorManager(sceOnlyMode bool) *CollectorManager {
	oTelColResourceManager := otelcolresources.NewOTelColResourceManager(
		k8sClient,
		nil,
		k8sClient.Scheme(),
		OperatorManagerDeployment,
		util.CollectorConfig{
			Images:                   TestImages,
			OperatorNamespace:        operatorNamespace,
			NamePrefix:               ManagedResourceNamePrefixTest,
			SignalControlSceOnlyMode: sceOnlyMode,
		},
		NewLeaderElectionAwareMock(true),
	)
	return NewCollectorManager(
		k8sClient,
		nodeMetadataClient,
		util.ExtraConfigDefaults,
		util.ExtraConfigDefaults,
		false,
		true,
		oTelColResourceManager,
	)
}
