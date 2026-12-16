// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"encoding/json"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var _ = Describe("The auto-namespace-monitoring controller", Ordered, func() {
	ctx := context.Background()

	Context("starting and stopping the namespace watch", func() {
		var (
			autoNamespaceMonitoringReconciler *AutoNamespaceMonitoringReconciler
		)

		BeforeEach(func() {
			// Bypass SetupWithManager to avoid registering a controller with the manager (which would fail with duplicate
			// name errors across tests). We only need the reconciler's Reconcile method and the namespaceWatcher state.
			autoNamespaceMonitoringReconciler = &AutoNamespaceMonitoringReconciler{
				Client:           k8sClient,
				manager:          mgr,
				namespaceWatcher: NewNamespaceWatcher(k8sClient, k8sClient, OperatorNamespace, time.Time{}, true, true),
			}
		})

		AfterEach(func() {
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)

			// Stop the namespace watch if it was started, to clean up the background goroutine.
			autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunctionLock.Lock()
			if autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunction != nil {
				(*autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunction)()
				autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunction = nil
			}
			autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunctionLock.Unlock()
		})

		It("starts the namespace watch when the operator configuration has auto-monitoring enabled", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeTrue())
		})

		It("does not start the namespace watch when auto-monitoring is disabled", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(false), "", nil)
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeFalse())
		})

		It("does not start the namespace watch when auto-monitoring is not explicitly set", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, nil, "", nil)
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeFalse())
		})

		It("does not start the namespace watch when the operator configuration does not exist", func() {
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeFalse())
		})

		It("does not start the namespace watch when the operator configuration is not available", func() {
			operatorConfigurationResource := &dash0v1alpha1.Dash0OperatorConfiguration{
				ObjectMeta: metav1.ObjectMeta{
					Name: OperatorConfigurationResourceName,
				},
				Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
					SelfMonitoring: dash0v1alpha1.SelfMonitoring{
						Enabled: ptr.To(false),
					},
					AutoMonitorNamespaces: dash0v1alpha1.AutoMonitorNamespaces{
						Enabled: ptr.To(true),
					},
					MonitoringTemplate: &dash0v1alpha1.MonitoringTemplate{},
				},
			}
			Expect(k8sClient.Create(ctx, operatorConfigurationResource)).To(Succeed())
			// deliberately not calling EnsureResourceIsMarkedAsAvailable
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeFalse())
		})

		It("is idempotent: reconciling multiple times while enabled does not start multiple namespace controllers", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeTrue())
			firstStopFunction := autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunction

			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeTrue())
			// The stop function pointer should be unchanged — no new controller was started.
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunction).To(BeIdenticalTo(firstStopFunction))
		})

		It("stops the namespace watch when auto-monitoring is disabled after being enabled", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeTrue())

			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(false), "", nil)
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeFalse())
		})

		It("stops the namespace watch when the operator configuration is deleted", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeTrue())

			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeFalse())
		})

		It("stops the namespace watch when the operator configuration becomes unavailable", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeTrue())

			opConfig := &dash0v1alpha1.Dash0OperatorConfiguration{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: OperatorConfigurationResourceName}, opConfig)).To(Succeed())
			opConfig.SetAvailableConditionToUnknown()
			Expect(k8sClient.Status().Update(ctx, opConfig)).To(Succeed())
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
			Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeFalse())
		})
	})

	Context("when instrumenting namespaces", func() {
		const (
			testAutoNamespace1 = "auto-monitor-test-ns-01"
			testAutoNamespace2 = "auto-monitor-test-ns-02"
		)

		var (
			namespaceWatcher *NamespaceWatcher

			testAutoNamespaces = []string{
				testAutoNamespace1,
				testAutoNamespace2,
			}

			manualMonitoringResourceName = types.NamespacedName{
				Name:      "existing-manual-monitoring-resource",
				Namespace: testAutoNamespace1,
			}
		)

		BeforeAll(func() {
			EnsureNamespaceExists(ctx, k8sClient, testAutoNamespace1)
			EnsureNamespaceExists(ctx, k8sClient, testAutoNamespace2)
		})

		BeforeEach(func() {
			namespaceWatcher = NewNamespaceWatcher(k8sClient, k8sClient, OperatorNamespace, time.Time{}, true, true)
		})

		AfterEach(func() {
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
			for _, namespaceName := range testAutoNamespaces {
				// delete monitoring resources
				Expect(
					k8sClient.DeleteAllOf(
						ctx,
						&dash0v1beta1.Dash0Monitoring{},
						client.InNamespace(namespaceName))).
					To(Succeed())
				// reset namespace labels
				namespace := &corev1.Namespace{}
				Expect(k8sClient.Get(ctx, types.NamespacedName{Name: namespaceName}, namespace)).To(Succeed())
				namespace.Labels = nil
				Expect(k8sClient.Update(ctx, namespace)).To(Succeed())
			}
			DeleteMonitoringResourceByName(ctx, k8sClient, manualMonitoringResourceName, false)
		})

		It("creates a Dash0Monitoring resource when autoMonitorNamespaces is enabled and the namespace labels match the default selector", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)
		})

		It("creates a Dash0Monitoring resources for multiple namespaces", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace2)
			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)
			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace2)
		})

		It("creates a Dash0Monitoring resource when autoMonitorNamespaces is enabled and the namespace labels match a custom selector", func() {
			// add a label to the namespace so it matches the selector
			ns := &corev1.Namespace{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: testAutoNamespace1}, ns)).To(Succeed())
			ns.Labels = map[string]string{"dash0.com/monitor-this-namespace": "true"}
			Expect(k8sClient.Update(ctx, ns)).To(Succeed())

			createOperatorConfigurationResourceWithAutoMonitorNamespaces(
				ctx,
				new(true),
				"dash0.com/monitor-this-namespace=true",
				nil,
			)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)
		})

		It("does not create a Dash0Monitoring resource when autoMonitorNamespaces is disabled", func() {
			ns := &corev1.Namespace{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: testAutoNamespace1}, ns)).To(Succeed())
			Expect(k8sClient.Update(ctx, ns)).To(Succeed())

			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(false), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())
		})

		It("does not create a Dash0Monitoring resource when the autoMonitorNamespaces is not enabled", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, nil, "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())
		})

		It("does not create a Dash0Monitoring resource when namespace labels do not match the default selector", func() {
			ns := &corev1.Namespace{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: testAutoNamespace1}, ns)).To(Succeed())
			ns.Labels = map[string]string{"dash0.com/enable": "false"}
			Expect(k8sClient.Update(ctx, ns)).To(Succeed())

			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())
		})

		It("does not create a Dash0Monitoring resource when namespace labels do not match a custom selector", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "dash0.com/monitor-this-namespace=true", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())
		})

		It("does not create a Dash0Monitoring resource for a restricted namespace", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, "kube-system")
			Expect(listMonitoringResources(ctx, Default, "kube-system")).To(BeEmpty())
		})

		It("does not create a Dash0Monitoring resource for the operator namespace", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, OperatorNamespace)
			Expect(listMonitoringResources(ctx, Default, OperatorNamespace)).To(BeEmpty())
		})

		It("does not create a Dash0Monitoring resource when no OperatorConfiguration exists", func() {
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())
		})

		It("does not create a Dash0Monitoring resource when the OperatorConfiguration resource is not in status available", func() {
			operatorConfiguration := createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			operatorConfiguration.EnsureResourceIsMarkedAsDegraded("reason", "message")
			Expect(k8sClient.Status().Update(ctx, operatorConfiguration)).To(Succeed())

			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			autoMonitoringResources := listMonitoringResources(ctx, Default, testAutoNamespace1)
			Expect(autoMonitoringResources).To(BeEmpty())
		})

		It("is idempotent: reconciling twice creates only one Dash0Monitoring resource", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)
		})

		It("does not create a Dash0Monitoring resource with dash0.com/auto-monitored-namespace when the namespace already contains a non-auto monitoring resource", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			EnsureMonitoringResourceWithSpecExistsInNamespace(
				ctx,
				k8sClient,
				MonitoringResourceDefaultSpec,
				manualMonitoringResourceName,
			)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			monitoringResources := listMonitoringResources(ctx, Default, testAutoNamespace1)
			Expect(monitoringResources).To(HaveLen(1))
			monitoringResource := monitoringResources[0]
			Expect(monitoringResource.Name).To(Equal(manualMonitoringResourceName.Name))
			_, hasAutoMonitoredLabel := monitoringResource.Labels[util.AutoMonitoredNamespaceLabel]
			Expect(hasAutoMonitoredLabel).To(BeFalse())
		})

		It("creates the auto-monitoring resource when a manually managed monitoring resource is deleted", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			EnsureMonitoringResourceWithSpecExistsInNamespace(
				ctx,
				k8sClient,
				MonitoringResourceDefaultSpec,
				manualMonitoringResourceName,
			)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			// While the manual resource is in place, no auto-monitoring resource is created.
			monitoringResources := listMonitoringResources(ctx, Default, testAutoNamespace1)
			Expect(monitoringResources).To(HaveLen(1))
			Expect(monitoringResources[0].Name).To(Equal(manualMonitoringResourceName.Name))

			// Simulate the user deleting the manually managed monitoring resource. Once the watch on Dash0Monitoring
			// deletions observes this, it enqueues a reconcile for the namespace; this test exercises that reconcile
			// directly.
			DeleteMonitoringResourceByName(ctx, k8sClient, manualMonitoringResourceName, false)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)
		})

		It("recreates the auto-monitoring resource when the auto-managed resource is deleted by the user", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)

			// Simulate the user deleting the auto-managed monitoring resource. The monitoringResourceDeletePredicate
			// triggers a namespace reconcile, which should recreate the auto-managed resource.
			autoMonitoringResourceName := types.NamespacedName{
				Name:      util.MonitoringAutoResourceDefaultName,
				Namespace: testAutoNamespace1,
			}
			DeleteMonitoringResourceByName(ctx, k8sClient, autoMonitoringResourceName, false)
			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())

			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)
		})

		It("does not recreate the auto-monitoring resource while the pre-delete hook job is running", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)

			preDeleteHookJob := createPreDeleteHookJob(ctx)
			defer deletePreDeleteHookJob(ctx, preDeleteHookJob)
			DeleteMonitoringResourceByName(ctx, k8sClient, types.NamespacedName{
				Name:      util.MonitoringAutoResourceDefaultName,
				Namespace: testAutoNamespace1,
			}, false)

			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())
		})

		It("ignores a pre-delete hook job that has been created before the operator", func() {
			namespaceWatcher = NewNamespaceWatcher(k8sClient, k8sClient, OperatorNamespace, time.Now().Add(time.Hour), true, true)
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			preDeleteHookJob := createPreDeleteHookJob(ctx)
			defer deletePreDeleteHookJob(ctx, preDeleteHookJob)

			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)
		})

		It("creates auto-monitoring resources again once the pre-delete hook job is gone", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			preDeleteHookJob := createPreDeleteHookJob(ctx)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())

			deletePreDeleteHookJob(ctx, preDeleteHookJob)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)
		})

		It("does not create an auto-monitoring resource if the operator configuration resource is gone in the API server", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			namespaceWatcher = NewNamespaceWatcher(
				k8sClient,
				fake.NewClientBuilder().WithScheme(k8sClient.Scheme()).Build(),
				OperatorNamespace,
				time.Time{},
				true,
				true,
			)

			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())
		})

		It("does not create an auto-monitoring resource if auto-namespace monitoring is disabled in the API server", func() {
			operatorConfiguration := createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			disabledOperatorConfiguration := operatorConfiguration.DeepCopy()
			disabledOperatorConfiguration.ResourceVersion = ""
			disabledOperatorConfiguration.Spec.AutoMonitorNamespaces.Enabled = new(false)
			namespaceWatcher = NewNamespaceWatcher(
				k8sClient,
				fake.NewClientBuilder().WithScheme(k8sClient.Scheme()).WithObjects(disabledOperatorConfiguration).Build(),
				OperatorNamespace,
				time.Time{},
				true,
				true,
			)

			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())
		})

		It("does not create an auto-monitoring resource if the operator configuration resource is not available in the API server", func() {
			operatorConfiguration := createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			unavailableOperatorConfiguration := operatorConfiguration.DeepCopy()
			unavailableOperatorConfiguration.ResourceVersion = ""
			unavailableOperatorConfiguration.Status = dash0v1alpha1.Dash0OperatorConfigurationStatus{}
			namespaceWatcher = NewNamespaceWatcher(
				k8sClient,
				fake.NewClientBuilder().WithScheme(k8sClient.Scheme()).WithObjects(unavailableOperatorConfiguration).Build(),
				OperatorNamespace,
				time.Time{},
				true,
				true,
			)

			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())
		})

		It("uses custom settings from the MonitoringTemplate when set", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(
				ctx,
				new(true),
				"",
				&dash0v1alpha1.MonitoringTemplate{
					ObjectMeta: metav1.ObjectMeta{
						Name: "custom-auto-monitoring-resource-name",
					},
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode:          dash0common.InstrumentWorkloadsModeAll,
							LabelSelector: "dash0.com/monitor-namespace=true",
							TraceContext: dash0v1beta1.TraceContext{
								Propagators: new("tracecontext,xray"),
							},
						},
						LogCollection: dash0common.LogCollection{
							Enabled: new(false),
						},
						EventCollection: dash0common.EventCollection{
							Enabled: new(false),
						},
						PrometheusScraping: dash0common.PrometheusScraping{
							Enabled: new(false),
						},
						Filter: &dash0common.Filter{
							Traces: &dash0common.TraceFilter{
								SpanFilter: []string{"span filter"},
							},
						},
						Transform: &dash0common.Transform{
							Traces: []json.RawMessage{
								[]byte(`"truncate_all(span.attributes, 1024)"`),
							},
						},
						SynchronizePersesDashboards: new(true),
						SynchronizePrometheusRules:  new(true),
					},
				},
			)

			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			autoMonitoringResources := listMonitoringResources(ctx, Default, testAutoNamespace1)
			Expect(autoMonitoringResources).To(HaveLen(1))
			autoMonitoringResource := autoMonitoringResources[0]
			Expect(autoMonitoringResource.Name).To(Equal("custom-auto-monitoring-resource-name"))
			Expect(autoMonitoringResource.Spec.Export).To(BeNil())
			Expect(autoMonitoringResource.Spec.Exports).To(BeNil())
			Expect(autoMonitoringResource.Spec.InstrumentWorkloads.Mode).To(Equal(dash0common.InstrumentWorkloadsModeAll))
			Expect(autoMonitoringResource.Spec.InstrumentWorkloads.LabelSelector).To(Equal("dash0.com/monitor-namespace=true"))
			Expect(*autoMonitoringResource.Spec.InstrumentWorkloads.TraceContext.Propagators).To(Equal("tracecontext,xray"))
			Expect(*autoMonitoringResource.Spec.EventCollection.Enabled).To(BeFalse())
			Expect(*autoMonitoringResource.Spec.LogCollection.Enabled).To(BeFalse())
			Expect(*autoMonitoringResource.Spec.PrometheusScraping.Enabled).To(BeFalse())
			Expect(autoMonitoringResource.Spec.Filter.Traces.SpanFilter).To(Equal([]string{"span filter"}))
			Expect(autoMonitoringResource.Spec.Transform.Traces[0]).To(
				Equal(json.RawMessage(`"truncate_all(span.attributes, 1024)"`)))
			Expect(*autoMonitoringResource.Spec.SynchronizePersesDashboards).To(BeTrue())
			Expect(*autoMonitoringResource.Spec.SynchronizePrometheusRules).To(BeTrue())
		})

		It("updates the existing auto-monitoring resource if the monitoring template has changed", func() {
			operatorConfiguration := createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			operatorConfiguration.Spec.MonitoringTemplate.Labels = make(map[string]string)
			operatorConfiguration.Spec.MonitoringTemplate.Labels["old-label-1"] = "label-value-1"
			operatorConfiguration.Spec.MonitoringTemplate.Labels["old-label-2"] = "label-value-2"
			operatorConfiguration.Spec.MonitoringTemplate.Annotations = make(map[string]string)
			operatorConfiguration.Spec.MonitoringTemplate.Annotations["old-annotation-1"] = "annotation value 1"
			operatorConfiguration.Spec.MonitoringTemplate.Annotations["old-annotation-2"] = "annotation value 2"
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			operatorConfiguration.Spec.MonitoringTemplate.Labels["new-label"] = "new-label-value"
			delete(operatorConfiguration.Spec.MonitoringTemplate.Labels, "old-label-2")
			operatorConfiguration.Spec.MonitoringTemplate.Annotations["new-annotation"] = "new annotation value"
			delete(operatorConfiguration.Spec.MonitoringTemplate.Annotations, "old-annotation-2")
			operatorConfiguration.Spec.MonitoringTemplate.Spec.EventCollection.Enabled = new(false)
			operatorConfiguration.Spec.MonitoringTemplate.Spec.Filter = &dash0common.Filter{
				Traces: &dash0common.TraceFilter{
					SpanFilter: []string{"span filter"},
				},
			}
			operatorConfiguration.Spec.MonitoringTemplate.Spec.InstrumentWorkloads.Mode =
				dash0common.InstrumentWorkloadsModeNone
			operatorConfiguration.Spec.MonitoringTemplate.Spec.InstrumentWorkloads.LabelSelector =
				"dash0com/instrument-workloads=true"
			operatorConfiguration.Spec.MonitoringTemplate.Spec.InstrumentWorkloads.TraceContext.Propagators =
				new("tracecontext,xray")
			operatorConfiguration.Spec.MonitoringTemplate.Spec.LogCollection.Enabled = new(false)
			operatorConfiguration.Spec.MonitoringTemplate.Spec.SynchronizePersesDashboards = new(false)
			operatorConfiguration.Spec.MonitoringTemplate.Spec.SynchronizePrometheusRules = new(false)
			operatorConfiguration.Spec.MonitoringTemplate.Spec.Transform = &dash0common.Transform{
				Traces: []json.RawMessage{
					[]byte(`"truncate_all(span.attributes, 1024)"`),
				},
			}
			operatorConfiguration.Spec.MonitoringTemplate.Spec.PrometheusScraping.Enabled = new(false)

			Expect(k8sClient.Update(ctx, operatorConfiguration)).To(Succeed())

			// reconcile again and verify the monitoring resource reflects the new monitoring template
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			monitoringResources := listMonitoringResources(ctx, Default, testAutoNamespace1)
			Expect(monitoringResources).To(HaveLen(1))
			monitoringResource := monitoringResources[0]
			Expect(monitoringResource.Labels).To(HaveLen(3))
			Expect(monitoringResource.Labels[util.AutoMonitoredNamespaceLabel]).To(Equal("true"))
			Expect(monitoringResource.Labels["old-label-1"]).To(Equal("label-value-1"))
			Expect(monitoringResource.Labels["new-label"]).To(Equal("new-label-value"))
			Expect(monitoringResource.Annotations).To(HaveLen(2))
			Expect(monitoringResource.Annotations["old-annotation-1"]).To(Equal("annotation value 1"))
			Expect(monitoringResource.Annotations["new-annotation"]).To(Equal("new annotation value"))
			Expect(*monitoringResource.Spec.EventCollection.Enabled).To(BeFalse())
			Expect(*monitoringResource.Spec.Filter).To(Equal(dash0common.Filter{
				ErrorMode: dash0common.FilterTransformErrorModeIgnore,
				Traces: &dash0common.TraceFilter{
					SpanFilter: []string{"span filter"},
				},
			}))
			Expect(monitoringResource.Spec.InstrumentWorkloads.Mode).To(Equal(dash0common.InstrumentWorkloadsModeNone))
			Expect(monitoringResource.Spec.InstrumentWorkloads.LabelSelector).To(Equal("dash0com/instrument-workloads=true"))
			Expect(*monitoringResource.Spec.InstrumentWorkloads.TraceContext.Propagators).To(Equal("tracecontext,xray"))
			Expect(*monitoringResource.Spec.LogCollection.Enabled).To(BeFalse())
			Expect(*monitoringResource.Spec.SynchronizePersesDashboards).To(BeFalse())
			Expect(*monitoringResource.Spec.SynchronizePrometheusRules).To(BeFalse())
			Expect(*monitoringResource.Spec.Transform).To(Equal(dash0common.Transform{
				ErrorMode: new(dash0common.FilterTransformErrorModeIgnore),
				Traces: []json.RawMessage{
					[]byte(`"truncate_all(span.attributes, 1024)"`),
				},
			}))
			Expect(*monitoringResource.Spec.PrometheusScraping.Enabled).To(BeFalse())
		})

		Describe("when telemetry collection is disabled", func() {
			templateWithTelemetryRelatedSettings := func() *dash0v1alpha1.MonitoringTemplate {
				return &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeAll,
						},
						LogCollection:              dash0common.LogCollection{Enabled: new(true)},
						EventCollection:            dash0common.EventCollection{Enabled: new(true)},
						KubernetesObjectCollection: dash0common.KubernetesObjectCollection{Enabled: new(true)},
						PrometheusScraping:         dash0common.PrometheusScraping{Enabled: new(true)},
						Filter: &dash0common.Filter{
							Traces: &dash0common.TraceFilter{
								SpanFilter: []string{"span filter"},
							},
						},
						Transform: &dash0common.Transform{
							Traces: []json.RawMessage{
								[]byte(`"truncate_all(span.attributes, 1024)"`),
							},
						},
					},
				}
			}

			disableTelemetryCollection := func(operatorConfiguration *dash0v1alpha1.Dash0OperatorConfiguration) {
				operatorConfiguration.Spec.TelemetryCollection.Enabled = new(false)
				Expect(k8sClient.Update(ctx, operatorConfiguration)).To(Succeed())
			}

			verifyTelemetryRelatedSettingsAreTurnedOff := func(g Gomega) {
				monitoringResources := listMonitoringResources(ctx, g, testAutoNamespace1)
				g.Expect(monitoringResources).To(HaveLen(1))
				spec := monitoringResources[0].Spec
				g.Expect(spec.InstrumentWorkloads.Mode).To(Equal(dash0common.InstrumentWorkloadsModeNone))
				g.Expect(*spec.LogCollection.Enabled).To(BeFalse())
				g.Expect(*spec.EventCollection.Enabled).To(BeFalse())
				g.Expect(*spec.KubernetesObjectCollection.Enabled).To(BeFalse())
				g.Expect(*spec.PrometheusScraping.Enabled).To(BeFalse())
				g.Expect(spec.Filter).To(BeNil())
				g.Expect(spec.Transform).To(BeNil())
			}

			verifyTelemetryRelatedSettingsAreTurnedOn := func(g Gomega) {
				monitoringResources := listMonitoringResources(ctx, g, testAutoNamespace1)
				g.Expect(monitoringResources).To(HaveLen(1))
				spec := monitoringResources[0].Spec
				g.Expect(spec.InstrumentWorkloads.Mode).To(Equal(dash0common.InstrumentWorkloadsModeAll))
				g.Expect(*spec.LogCollection.Enabled).To(BeTrue())
				g.Expect(*spec.EventCollection.Enabled).To(BeTrue())
				g.Expect(*spec.KubernetesObjectCollection.Enabled).To(BeTrue())
				g.Expect(*spec.PrometheusScraping.Enabled).To(BeTrue())
				g.Expect(spec.Filter).ToNot(BeNil())
				g.Expect(spec.Transform).ToNot(BeNil())
			}

			setTelemetryCollectionEnabled := func(enabled bool) {
				operatorConfiguration := &dash0v1alpha1.Dash0OperatorConfiguration{}
				Expect(k8sClient.Get(
					ctx,
					types.NamespacedName{Name: OperatorConfigurationResourceName},
					operatorConfiguration,
				)).To(Succeed())
				operatorConfiguration.Spec.TelemetryCollection.Enabled = new(enabled)
				Expect(k8sClient.Update(ctx, operatorConfiguration)).To(Succeed())
			}

			verifyStoredMonitoringTemplateHasLogCollectionEnabled := func(expected bool) {
				operatorConfiguration := &dash0v1alpha1.Dash0OperatorConfiguration{}
				Expect(k8sClient.Get(
					ctx,
					types.NamespacedName{Name: OperatorConfigurationResourceName},
					operatorConfiguration,
				)).To(Succeed())
				Expect(operatorConfiguration.Status.PreviousMonitoringTemplate).ToNot(BeNil())
				Expect(*operatorConfiguration.Status.PreviousMonitoringTemplate.Spec.LogCollection.Enabled).To(
					Equal(expected))
			}

			It("creates the auto-monitoring resource with telemetry-related settings turned off when telemetry "+
				"collection is disabled in the operator configuration resource", func() {
				operatorConfiguration := createOperatorConfigurationResourceWithAutoMonitorNamespaces(
					ctx,
					new(true),
					"",
					templateWithTelemetryRelatedSettings(),
				)
				disableTelemetryCollection(operatorConfiguration)

				triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

				verifyTelemetryRelatedSettingsAreTurnedOff(Default)
			})

			It("creates the auto-monitoring resource with telemetry-related settings turned off when telemetry "+
				"collection is disabled via Helm", func() {
				createOperatorConfigurationResourceWithAutoMonitorNamespaces(
					ctx,
					new(true),
					"",
					templateWithTelemetryRelatedSettings(),
				)
				namespaceWatcher = NewNamespaceWatcher(k8sClient, k8sClient, OperatorNamespace, time.Time{}, false, false)

				triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

				verifyTelemetryRelatedSettingsAreTurnedOff(Default)
			})

			It("turns off the telemetry-related settings of an existing auto-monitoring resource", func() {
				operatorConfiguration := createOperatorConfigurationResourceWithAutoMonitorNamespaces(
					ctx,
					new(true),
					"",
					templateWithTelemetryRelatedSettings(),
				)
				triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
				monitoringResources := listMonitoringResources(ctx, Default, testAutoNamespace1)
				Expect(monitoringResources).To(HaveLen(1))
				Expect(*monitoringResources[0].Spec.LogCollection.Enabled).To(BeTrue())
				Expect(monitoringResources[0].Spec.Filter).ToNot(BeNil())

				disableTelemetryCollection(operatorConfiguration)
				triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

				verifyTelemetryRelatedSettingsAreTurnedOff(Default)
			})

			It("updates existing auto-monitoring resources when telemetry collection is disabled and enabled again "+
				"while the monitoring template stays unchanged", func() {
				createOperatorConfigurationResourceWithAutoMonitorNamespaces(
					ctx,
					new(true),
					"",
					templateWithTelemetryRelatedSettings(),
				)
				// The suite's manager is never started, so the namespace watch does not reconcile any namespace. The
				// existing auto-monitoring resource can only be updated because the reconciler detects the change of the
				// effective monitoring template.
				autoNamespaceMonitoringReconciler := &AutoNamespaceMonitoringReconciler{
					Client:           k8sClient,
					manager:          mgr,
					namespaceWatcher: namespaceWatcher,
				}
				DeferCleanup(func() {
					autoNamespaceMonitoringReconciler.ensureNamespaceWatchIsStopped(ctx, logd.Discard())
				})
				triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
				verifyStoredMonitoringTemplateHasLogCollectionEnabled(true)
				triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
				verifyTelemetryRelatedSettingsAreTurnedOn(Default)

				setTelemetryCollectionEnabled(false)
				triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
				verifyStoredMonitoringTemplateHasLogCollectionEnabled(false)
				Eventually(verifyTelemetryRelatedSettingsAreTurnedOff, timeout, pollingInterval).Should(Succeed())

				setTelemetryCollectionEnabled(true)
				triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
				verifyStoredMonitoringTemplateHasLogCollectionEnabled(true)
				Eventually(verifyTelemetryRelatedSettingsAreTurnedOn, timeout, pollingInterval).Should(Succeed())
			})

			It("applies the defaults for the current telemetry collection state to a monitoring template that "+
				"leaves the telemetry-related settings unspecified", func() {
				createOperatorConfigurationResourceWithAutoMonitorNamespaces(
					ctx,
					new(true),
					"",
					&dash0v1alpha1.MonitoringTemplate{},
				)
				setTelemetryCollectionEnabled(false)
				autoNamespaceMonitoringReconciler := &AutoNamespaceMonitoringReconciler{
					Client:           k8sClient,
					manager:          mgr,
					namespaceWatcher: namespaceWatcher,
				}
				DeferCleanup(func() {
					autoNamespaceMonitoringReconciler.ensureNamespaceWatchIsStopped(ctx, logd.Discard())
				})
				triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
				triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
				verifyTelemetryRelatedSettingsAreTurnedOff(Default)

				setTelemetryCollectionEnabled(true)
				triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
				Eventually(func(g Gomega) {
					monitoringResources := listMonitoringResources(ctx, g, testAutoNamespace1)
					g.Expect(monitoringResources).To(HaveLen(1))
					spec := monitoringResources[0].Spec
					g.Expect(spec.InstrumentWorkloads.Mode).To(Equal(dash0common.InstrumentWorkloadsModeCreatedAndUpdated))
					g.Expect(*spec.LogCollection.Enabled).To(BeTrue())
					g.Expect(*spec.EventCollection.Enabled).To(BeTrue())
					g.Expect(*spec.PrometheusScraping.Enabled).To(BeTrue())
				}, timeout, pollingInterval).Should(Succeed())

				operatorConfiguration := &dash0v1alpha1.Dash0OperatorConfiguration{}
				Expect(k8sClient.Get(
					ctx,
					types.NamespacedName{Name: OperatorConfigurationResourceName},
					operatorConfiguration,
				)).To(Succeed())
				storedTemplateSpec := operatorConfiguration.Spec.MonitoringTemplate.Spec
				Expect(storedTemplateSpec.InstrumentWorkloads.Mode).To(BeEmpty())
				Expect(storedTemplateSpec.LogCollection.Enabled).To(BeNil())
				Expect(storedTemplateSpec.EventCollection.Enabled).To(BeNil())
				Expect(storedTemplateSpec.PrometheusScraping.Enabled).To(BeNil())
			})
		})

		Describe("when workload instrumentation is disabled", func() {
			templateWithModeAll := func() *dash0v1alpha1.MonitoringTemplate {
				return &dash0v1alpha1.MonitoringTemplate{
					Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							Mode: dash0common.InstrumentWorkloadsModeAll,
						},
					},
				}
			}

			It("creates the auto-monitoring resource with instrumentWorkloads.mode=none", func() {
				createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", templateWithModeAll())
				namespaceWatcher = NewNamespaceWatcher(k8sClient, k8sClient, OperatorNamespace, time.Time{}, true, false)
				triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

				monitoringResources := listMonitoringResources(ctx, Default, testAutoNamespace1)
				Expect(monitoringResources).To(HaveLen(1))
				Expect(monitoringResources[0].Spec.InstrumentWorkloads.Mode).To(
					Equal(dash0common.InstrumentWorkloadsModeNone))
			})

			It("updates an existing auto-monitoring resource to instrumentWorkloads.mode=none", func() {
				createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", templateWithModeAll())
				triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
				monitoringResources := listMonitoringResources(ctx, Default, testAutoNamespace1)
				Expect(monitoringResources).To(HaveLen(1))
				Expect(monitoringResources[0].Spec.InstrumentWorkloads.Mode).To(
					Equal(dash0common.InstrumentWorkloadsModeAll))

				namespaceWatcher = NewNamespaceWatcher(k8sClient, k8sClient, OperatorNamespace, time.Time{}, true, false)
				triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

				monitoringResources = listMonitoringResources(ctx, Default, testAutoNamespace1)
				Expect(monitoringResources).To(HaveLen(1))
				Expect(monitoringResources[0].Spec.InstrumentWorkloads.Mode).To(
					Equal(dash0common.InstrumentWorkloadsModeNone))
			})

			It("switches all existing auto-monitoring resources to instrumentWorkloads.mode=none at startup", func() {
				// The custom label selector keeps the namespace watch away from the namespaces used by other tests.
				const startupTestLabel = "dash0.com/auto-monitoring-startup-test"
				labelSelector := startupTestLabel + "=true"
				for _, namespaceName := range testAutoNamespaces {
					namespace := &corev1.Namespace{}
					Expect(k8sClient.Get(ctx, types.NamespacedName{Name: namespaceName}, namespace)).To(Succeed())
					namespace.Labels = map[string]string{startupTestLabel: "true"}
					Expect(k8sClient.Update(ctx, namespace)).To(Succeed())
				}

				operatorConfigurationResource := createOperatorConfigurationResourceWithAutoMonitorNamespaces(
					ctx,
					new(true),
					labelSelector,
					templateWithModeAll(),
				)
				// Simulate a restart of the operator after workload instrumentation has been disabled via Helm: The status
				// holds the effective monitoring template of the last reconcile, from before the restart, when workload
				// instrumentation was still enabled.
				operatorConfigurationResource.Status.PreviousAutoMonitorNamespacesLabelSelector = labelSelector
				operatorConfigurationResource.Status.PreviousMonitoringTemplate = templateWithModeAll()
				Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())

				for _, namespaceName := range testAutoNamespaces {
					triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, namespaceName)
					monitoringResources := listMonitoringResources(ctx, Default, namespaceName)
					Expect(monitoringResources).To(HaveLen(1))
					Expect(monitoringResources[0].Spec.InstrumentWorkloads.Mode).To(
						Equal(dash0common.InstrumentWorkloadsModeAll))
				}

				// The suite's manager is never started, the namespace watch needs a manager with a running cache.
				startupManager, err := ctrl.NewManager(cfg, ctrl.Options{
					Scheme:  scheme.Scheme,
					Metrics: metricsserver.Options{BindAddress: "0"},
				})
				Expect(err).NotTo(HaveOccurred())
				managerCtx, stopManager := context.WithCancel(ctx)
				DeferCleanup(stopManager)
				go func() {
					defer GinkgoRecover()
					Expect(startupManager.Start(managerCtx)).To(Succeed())
				}()
				Expect(startupManager.GetCache().WaitForCacheSync(managerCtx)).To(BeTrue())

				autoNamespaceMonitoringReconciler := &AutoNamespaceMonitoringReconciler{
					Client:  k8sClient,
					manager: startupManager,
					namespaceWatcher: NewNamespaceWatcher(
						k8sClient,
						k8sClient,
						OperatorNamespace,
						time.Time{},
						true,
						false,
					),
				}
				DeferCleanup(func() {
					autoNamespaceMonitoringReconciler.ensureNamespaceWatchIsStopped(ctx, logd.Discard())
				})
				triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)
				Expect(autoNamespaceMonitoringReconciler.namespaceWatcher.isWatching()).To(BeTrue())

				Eventually(func(g Gomega) {
					for _, namespaceName := range testAutoNamespaces {
						monitoringResources := listMonitoringResources(ctx, g, namespaceName)
						g.Expect(monitoringResources).To(HaveLen(1))
						g.Expect(monitoringResources[0].Spec.InstrumentWorkloads.Mode).To(
							Equal(dash0common.InstrumentWorkloadsModeNone))
					}
				}, timeout, pollingInterval).Should(Succeed())
			})
		})

		It("falls back to MonitoringAutoResourceName when MonitoringTemplate has no name", func() {
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			autoMonitoringResources := listMonitoringResources(ctx, Default, testAutoNamespace1)
			Expect(autoMonitoringResources).To(HaveLen(1))
			Expect(autoMonitoringResources[0].Name).To(Equal(util.MonitoringAutoResourceDefaultName))
		})

		It("deletes the auto-monitoring resource when the namespace opt-out label is added", func() {
			// first: namespace does not have the opt-out label, hence the monitoring resource is created
			createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(HaveLen(1))

			ns := &corev1.Namespace{}
			// now set the opt-out label so namespace no longer matches the label selector
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: testAutoNamespace1}, ns)).To(Succeed())
			ns.Labels = map[string]string{"dash0.com/enable": "false"}
			Expect(k8sClient.Update(ctx, ns)).To(Succeed())

			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)

			Expect(listMonitoringResources(ctx, Default, testAutoNamespace1)).To(BeEmpty())
		})
	})

	Context("cleaning up auto-monitoring resources when auto-monitoring is disabled", func() {
		const (
			testAutoNamespace1 = "auto-cleanup-test-ns-01"
			testAutoNamespace2 = "auto-cleanup-test-ns-02"
		)

		var (
			autoNamespaceMonitoringReconciler *AutoNamespaceMonitoringReconciler
			namespaceWatcher                  *NamespaceWatcher
			testAutoNamespaces                = []string{testAutoNamespace1, testAutoNamespace2}
		)

		BeforeAll(func() {
			EnsureNamespaceExists(ctx, k8sClient, testAutoNamespace1)
			EnsureNamespaceExists(ctx, k8sClient, testAutoNamespace2)
		})

		BeforeEach(func() {
			namespaceWatcher = NewNamespaceWatcher(k8sClient, k8sClient, OperatorNamespace, time.Time{}, true, true)
			autoNamespaceMonitoringReconciler = &AutoNamespaceMonitoringReconciler{
				Client:           k8sClient,
				manager:          mgr,
				namespaceWatcher: namespaceWatcher,
			}
		})

		AfterEach(func() {
			DeleteAllOperatorConfigurationResources(ctx, k8sClient)
			for _, namespaceName := range testAutoNamespaces {
				Expect(
					k8sClient.DeleteAllOf(
						ctx,
						&dash0v1beta1.Dash0Monitoring{},
						client.InNamespace(namespaceName))).
					To(Succeed())
			}

			// Stop the namespace watch if it was started, to clean up the background goroutine.
			autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunctionLock.Lock()
			if autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunction != nil {
				(*autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunction)()
				autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunction = nil
			}
			autoNamespaceMonitoringReconciler.namespaceWatcher.controllerStopFunctionLock.Unlock()
		})

		It("deletes all auto-monitoring resources across multiple namespaces when auto-monitoring is disabled", func() {
			operatorConfiguration := createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace2)
			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)
			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace2)

			disableAutoNamespaceMonitoring(ctx, operatorConfiguration)
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)

			Eventually(func(g Gomega) {
				g.Expect(listMonitoringResources(ctx, g, testAutoNamespace1)).To(BeEmpty())
				g.Expect(listMonitoringResources(ctx, g, testAutoNamespace2)).To(BeEmpty())
			}).Should(Succeed())
		})

		It("deletes all auto-monitoring resources when the operator configuration is deleted", func() {
			operatorConfiguration := createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace2)
			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)
			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace2)

			Expect(k8sClient.Delete(ctx, operatorConfiguration)).To(Succeed())
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)

			Eventually(func(g Gomega) {
				Expect(listMonitoringResources(ctx, g, testAutoNamespace1)).To(BeEmpty())
				Expect(listMonitoringResources(ctx, g, testAutoNamespace2)).To(BeEmpty())
			})
		})

		It("does not delete manually-created Dash0Monitoring resources when auto-monitoring is disabled", func() {
			createManualMonitoringResource(ctx, testAutoNamespace2)
			operatorConfiguration := createOperatorConfigurationResourceWithAutoMonitorNamespaces(ctx, new(true), "", nil)
			triggerNamespaceWatcherReconcile(ctx, namespaceWatcher, testAutoNamespace1)
			verifyNamespaceHasAutoMonitoringResource(ctx, Default, testAutoNamespace1)
			verifyNamespaceHasManualMonitoringResource(ctx, Default, testAutoNamespace2)

			disableAutoNamespaceMonitoring(ctx, operatorConfiguration)
			triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(ctx, autoNamespaceMonitoringReconciler)

			Eventually(func(g Gomega) {
				g.Expect(listMonitoringResources(ctx, g, testAutoNamespace1)).To(BeEmpty())
			}).Should(Succeed())
			Consistently(func(g Gomega) {
				verifyNamespaceHasManualMonitoringResource(ctx, g, testAutoNamespace2)
			}, 300*time.Millisecond, 30*time.Millisecond).Should(Succeed())
		})
	})

	Context("comparing monitoring resource monitoring templates", func() {
		type compareMonitoringResourceAndMonitoringTemplateTest struct {
			template dash0v1alpha1.MonitoringTemplate
			resource *dash0v1beta1.Dash0Monitoring
			verify   func(hasBeenUpdated bool, resource *dash0v1beta1.Dash0Monitoring)
		}
		autoLabel := map[string]string{util.AutoMonitoredNamespaceLabel: util.TrueString}

		DescribeTable("compareMonitoringResourceAndMonitoringTemplate",
			func(t compareMonitoringResourceAndMonitoringTemplateTest) {
				result := compareMonitoringResourceToMonitoringTemplateAndUpdate(t.template, t.resource)
				t.verify(result, t.resource)
			},
			Entry("returns false when resource already matches the template",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						ObjectMeta: metav1.ObjectMeta{
							Labels:      map[string]string{"label-key": "label-value"},
							Annotations: map[string]string{"annotation-key": "annotation-value"},
						},
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
								Mode: dash0common.InstrumentWorkloadsModeAll,
							},
							LogCollection: dash0common.LogCollection{Enabled: ptr.To(false)},
						},
					},
					resource: &dash0v1beta1.Dash0Monitoring{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{
								"label-key":                      "label-value",
								util.AutoMonitoredNamespaceLabel: util.TrueString,
							},
							Annotations: map[string]string{"annotation-key": "annotation-value"},
						},
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
								Mode: dash0common.InstrumentWorkloadsModeAll,
							},
							LogCollection: dash0common.LogCollection{Enabled: ptr.To(false)},
						},
					},
					verify: func(hasBeenUpdated bool, _ *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeFalse())
					},
				}),
			Entry("returns true and adds the auto-monitored-namespace label when it is missing",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{},
					resource: &dash0v1beta1.Dash0Monitoring{},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(r.Labels[util.AutoMonitoredNamespaceLabel]).To(Equal(util.TrueString))
					},
				}),
			Entry("returns true and updates labels when they differ",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{"new-label": "new-value"},
						},
					},
					resource: &dash0v1beta1.Dash0Monitoring{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{
								util.AutoMonitoredNamespaceLabel: util.TrueString,
								"old-label":                      "old-value",
							},
						},
					},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(r.Labels).To(Equal(map[string]string{
							"new-label":                      "new-value",
							util.AutoMonitoredNamespaceLabel: util.TrueString,
						}))
					},
				}),
			Entry("returns true and updates annotations when they differ",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						ObjectMeta: metav1.ObjectMeta{
							Annotations: map[string]string{"new-annotation": "new-value"},
						},
					},
					resource: &dash0v1beta1.Dash0Monitoring{
						ObjectMeta: metav1.ObjectMeta{
							Labels:      autoLabel,
							Annotations: map[string]string{"old-annotation": "old-value"},
						},
					},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(r.Annotations).To(Equal(map[string]string{"new-annotation": "new-value"}))
					},
				}),
			Entry("returns true and updates InstrumentWorkloads.Mode when it differs",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{Mode: dash0common.InstrumentWorkloadsModeNone},
						},
					},
					resource: &dash0v1beta1.Dash0Monitoring{
						ObjectMeta: metav1.ObjectMeta{Labels: autoLabel},
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{Mode: dash0common.InstrumentWorkloadsModeAll},
						},
					},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(r.Spec.InstrumentWorkloads.Mode).To(Equal(dash0common.InstrumentWorkloadsModeNone))
					},
				}),
			Entry("returns true and updates InstrumentWorkloads.LabelSelector when it differs",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{LabelSelector: "app=new-selector"},
						},
					},
					resource: &dash0v1beta1.Dash0Monitoring{
						ObjectMeta: metav1.ObjectMeta{Labels: autoLabel},
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{LabelSelector: "app=old-selector"},
						},
					},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(r.Spec.InstrumentWorkloads.LabelSelector).To(Equal("app=new-selector"))
					},
				}),
			Entry("returns true and updates InstrumentWorkloads.TraceContext.Propagators when they differ",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
								TraceContext: dash0v1beta1.TraceContext{Propagators: ptr.To("tracecontext,xray")},
							},
						},
					},
					resource: &dash0v1beta1.Dash0Monitoring{ObjectMeta: metav1.ObjectMeta{Labels: autoLabel}},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(*r.Spec.InstrumentWorkloads.TraceContext.Propagators).To(Equal("tracecontext,xray"))
					},
				}),
			Entry("returns true and updates InstrumentWorkloads.CaptureSqlQueryParameters when it differs",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
								CaptureSqlQueryParameters: ptr.To(true),
							},
						},
					},
					resource: &dash0v1beta1.Dash0Monitoring{ObjectMeta: metav1.ObjectMeta{Labels: autoLabel}},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(*r.Spec.InstrumentWorkloads.CaptureSqlQueryParameters).To(BeTrue())
					},
				}),
			Entry("returns true and updates LogCollection.Enabled when it differs",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{LogCollection: dash0common.LogCollection{Enabled: ptr.To(false)}},
					},
					resource: &dash0v1beta1.Dash0Monitoring{
						ObjectMeta: metav1.ObjectMeta{Labels: autoLabel},
						Spec:       dash0v1beta1.Dash0MonitoringSpec{LogCollection: dash0common.LogCollection{Enabled: ptr.To(true)}},
					},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(*r.Spec.LogCollection.Enabled).To(BeFalse())
					},
				}),
			Entry("returns true and updates EventCollection.Enabled when it differs",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{EventCollection: dash0common.EventCollection{Enabled: ptr.To(false)}},
					},
					resource: &dash0v1beta1.Dash0Monitoring{
						ObjectMeta: metav1.ObjectMeta{Labels: autoLabel},
						Spec:       dash0v1beta1.Dash0MonitoringSpec{EventCollection: dash0common.EventCollection{Enabled: ptr.To(true)}},
					},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(*r.Spec.EventCollection.Enabled).To(BeFalse())
					},
				}),
			Entry("returns true and updates KubernetesObjectCollection.Enabled when it differs",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							KubernetesObjectCollection: dash0common.KubernetesObjectCollection{Enabled: ptr.To(true)},
						},
					},
					resource: &dash0v1beta1.Dash0Monitoring{ObjectMeta: metav1.ObjectMeta{Labels: autoLabel}},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(*r.Spec.KubernetesObjectCollection.Enabled).To(BeTrue())
					},
				}),
			Entry("returns true and updates PrometheusScraping.Enabled when it differs",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{PrometheusScraping: dash0common.PrometheusScraping{Enabled: ptr.To(false)}},
					},
					resource: &dash0v1beta1.Dash0Monitoring{
						ObjectMeta: metav1.ObjectMeta{Labels: autoLabel},
						Spec:       dash0v1beta1.Dash0MonitoringSpec{PrometheusScraping: dash0common.PrometheusScraping{Enabled: ptr.To(true)}},
					},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(*r.Spec.PrometheusScraping.Enabled).To(BeFalse())
					},
				}),
			Entry("returns true and updates Filter when it differs",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							Filter: &dash0common.Filter{Traces: &dash0common.TraceFilter{SpanFilter: []string{"span filter"}}},
						},
					},
					resource: &dash0v1beta1.Dash0Monitoring{ObjectMeta: metav1.ObjectMeta{Labels: autoLabel}},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(r.Spec.Filter.Traces.SpanFilter).To(Equal([]string{"span filter"}))
					},
				}),
			Entry("returns true and updates Transform when it differs",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							Transform: &dash0common.Transform{
								Traces: []json.RawMessage{[]byte(`"truncate_all(span.attributes, 1024)"`)},
							},
						},
					},
					resource: &dash0v1beta1.Dash0Monitoring{ObjectMeta: metav1.ObjectMeta{Labels: autoLabel}},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(r.Spec.Transform.Traces[0]).To(Equal(json.RawMessage(`"truncate_all(span.attributes, 1024)"`)))
					},
				}),
			Entry("returns true and updates SynchronizePersesDashboards when it differs",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{SynchronizePersesDashboards: ptr.To(false)},
					},
					resource: &dash0v1beta1.Dash0Monitoring{
						ObjectMeta: metav1.ObjectMeta{Labels: autoLabel},
						Spec:       dash0v1beta1.Dash0MonitoringSpec{SynchronizePersesDashboards: ptr.To(true)},
					},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(*r.Spec.SynchronizePersesDashboards).To(BeFalse())
					},
				}),
			Entry("returns true and updates SynchronizePrometheusRules when it differs",
				compareMonitoringResourceAndMonitoringTemplateTest{
					template: dash0v1alpha1.MonitoringTemplate{
						Spec: dash0v1beta1.Dash0MonitoringSpec{SynchronizePrometheusRules: ptr.To(false)},
					},
					resource: &dash0v1beta1.Dash0Monitoring{
						ObjectMeta: metav1.ObjectMeta{Labels: autoLabel},
						Spec:       dash0v1beta1.Dash0MonitoringSpec{SynchronizePrometheusRules: ptr.To(true)},
					},
					verify: func(hasBeenUpdated bool, r *dash0v1beta1.Dash0Monitoring) {
						Expect(hasBeenUpdated).To(BeTrue())
						Expect(*r.Spec.SynchronizePrometheusRules).To(BeFalse())
					},
				}),
		)
	})

	Context("comparing monitoring templates", func() {
		type compareMonitoringTemplatesTest struct {
			t1     *dash0v1alpha1.MonitoringTemplate
			t2     *dash0v1alpha1.MonitoringTemplate
			expect bool
		}

		DescribeTable("compareMonitoringTemplates",
			func(t compareMonitoringTemplatesTest) {
				Expect(compareMonitoringTemplates(t.t1, t.t2)).To(Equal(t.expect))
			},
			Entry("both nil → not changed", compareMonitoringTemplatesTest{t1: nil, t2: nil, expect: false}),
			Entry("t1 nil, t2 non-nil → changed",
				compareMonitoringTemplatesTest{t1: nil, t2: &dash0v1alpha1.MonitoringTemplate{}, expect: true}),
			Entry("t1 non-nil, t2 nil → changed",
				compareMonitoringTemplatesTest{t1: &dash0v1alpha1.MonitoringTemplate{}, t2: nil, expect: true}),
			Entry("both empty → not changed", compareMonitoringTemplatesTest{
				t1:     &dash0v1alpha1.MonitoringTemplate{},
				t2:     &dash0v1alpha1.MonitoringTemplate{},
				expect: false,
			}),
			Entry("both identical (labels + annotations + spec) → not changed",
				compareMonitoringTemplatesTest{
					t1: &dash0v1alpha1.MonitoringTemplate{
						ObjectMeta: metav1.ObjectMeta{
							Labels:      map[string]string{"label-key": "label-value"},
							Annotations: map[string]string{"annotation-key": "annotation-value"},
						},
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{Mode: dash0common.InstrumentWorkloadsModeAll},
							LogCollection:       dash0common.LogCollection{Enabled: ptr.To(false)},
						},
					},
					t2: &dash0v1alpha1.MonitoringTemplate{
						ObjectMeta: metav1.ObjectMeta{
							Labels:      map[string]string{"label-key": "label-value"},
							Annotations: map[string]string{"annotation-key": "annotation-value"},
						},
						Spec: dash0v1beta1.Dash0MonitoringSpec{
							InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{Mode: dash0common.InstrumentWorkloadsModeAll},
							LogCollection:       dash0common.LogCollection{Enabled: ptr.To(false)},
						},
					},
					expect: false,
				}),
			Entry("labels differ → changed",
				compareMonitoringTemplatesTest{
					t1:     &dash0v1alpha1.MonitoringTemplate{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"key": "value-1"}}},
					t2:     &dash0v1alpha1.MonitoringTemplate{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"key": "value-2"}}},
					expect: true,
				}),
			Entry("annotations differ → changed",
				compareMonitoringTemplatesTest{
					t1:     &dash0v1alpha1.MonitoringTemplate{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"key": "value-1"}}},
					t2:     &dash0v1alpha1.MonitoringTemplate{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"key": "value-2"}}},
					expect: true,
				}),
			Entry("InstrumentWorkloads.Mode differs → changed",
				compareMonitoringTemplatesTest{
					t1: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{Mode: dash0common.InstrumentWorkloadsModeAll},
					}},
					t2: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{Mode: dash0common.InstrumentWorkloadsModeNone},
					}},
					expect: true,
				}),
			Entry("InstrumentWorkloads.LabelSelector differs → changed",
				compareMonitoringTemplatesTest{
					t1: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{LabelSelector: "app=selector-1"},
					}},
					t2: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{LabelSelector: "app=selector-2"},
					}},
					expect: true,
				}),
			Entry("InstrumentWorkloads.TraceContext.Propagators differ → changed",
				compareMonitoringTemplatesTest{
					t1: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							TraceContext: dash0v1beta1.TraceContext{Propagators: ptr.To("tracecontext")},
						},
					}},
					t2: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							TraceContext: dash0v1beta1.TraceContext{Propagators: ptr.To("tracecontext,xray")},
						},
					}},
					expect: true,
				}),
			Entry("InstrumentWorkloads.CaptureSqlQueryParameters differs → changed",
				compareMonitoringTemplatesTest{
					t1: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							CaptureSqlQueryParameters: ptr.To(false),
						},
					}},
					t2: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
							CaptureSqlQueryParameters: ptr.To(true),
						},
					}},
					expect: true,
				}),
			Entry("LogCollection.Enabled differs → changed",
				compareMonitoringTemplatesTest{
					t1: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						LogCollection: dash0common.LogCollection{Enabled: ptr.To(true)},
					}},
					t2: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						LogCollection: dash0common.LogCollection{Enabled: ptr.To(false)},
					}},
					expect: true,
				}),
			Entry("EventCollection.Enabled differs → changed",
				compareMonitoringTemplatesTest{
					t1: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						EventCollection: dash0common.EventCollection{Enabled: ptr.To(true)},
					}},
					t2: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						EventCollection: dash0common.EventCollection{Enabled: ptr.To(false)},
					}},
					expect: true,
				}),
			Entry("KubernetesObjectCollection.Enabled differs → changed",
				compareMonitoringTemplatesTest{
					t1: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						KubernetesObjectCollection: dash0common.KubernetesObjectCollection{Enabled: ptr.To(true)},
					}},
					t2: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						KubernetesObjectCollection: dash0common.KubernetesObjectCollection{Enabled: ptr.To(false)},
					}},
					expect: true,
				}),
			Entry("PrometheusScraping.Enabled differs → changed",
				compareMonitoringTemplatesTest{
					t1: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						PrometheusScraping: dash0common.PrometheusScraping{Enabled: ptr.To(true)},
					}},
					t2: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						PrometheusScraping: dash0common.PrometheusScraping{Enabled: ptr.To(false)},
					}},
					expect: true,
				}),
			Entry("Filter differs → changed",
				compareMonitoringTemplatesTest{
					t1: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						Filter: &dash0common.Filter{Traces: &dash0common.TraceFilter{SpanFilter: []string{"filter-1"}}},
					}},
					t2: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						Filter: &dash0common.Filter{Traces: &dash0common.TraceFilter{SpanFilter: []string{"filter-2"}}},
					}},
					expect: true,
				}),
			Entry("Transform differs → changed",
				compareMonitoringTemplatesTest{
					t1: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						Transform: &dash0common.Transform{Traces: []json.RawMessage{[]byte(`"transform-1"`)}},
					}},
					t2: &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{
						Transform: &dash0common.Transform{Traces: []json.RawMessage{[]byte(`"transform-2"`)}},
					}},
					expect: true,
				}),
			Entry("SynchronizePersesDashboards differs → changed",
				compareMonitoringTemplatesTest{
					t1:     &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{SynchronizePersesDashboards: ptr.To(true)}},
					t2:     &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{SynchronizePersesDashboards: ptr.To(false)}},
					expect: true,
				}),
			Entry("SynchronizePrometheusRules differs → changed",
				compareMonitoringTemplatesTest{
					t1:     &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{SynchronizePrometheusRules: ptr.To(true)}},
					t2:     &dash0v1alpha1.MonitoringTemplate{Spec: dash0v1beta1.Dash0MonitoringSpec{SynchronizePrometheusRules: ptr.To(false)}},
					expect: true,
				}),
		)

		It("does not mutate the input templates", func() {
			t1 := &dash0v1alpha1.MonitoringTemplate{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"key": "value-1"}},
			}
			t2 := &dash0v1alpha1.MonitoringTemplate{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"key": "value-2"}},
			}
			compareMonitoringTemplates(t1, t2)
			Expect(t1.Labels).To(Equal(map[string]string{"key": "value-1"}))
			Expect(t2.Labels).To(Equal(map[string]string{"key": "value-2"}))
		})
	})

	Context("indicatesUninstallation", func() {
		operatorCreatedAt := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

		DescribeTable("detects pre-delete hook jobs of an ongoing uninstallation",
			func(createdAt time.Time, conditions []batchv1.JobCondition, expected bool) {
				job := &batchv1.Job{
					ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(createdAt)},
					Status:     batchv1.JobStatus{Conditions: conditions},
				}
				Expect(indicatesUninstallation(job, operatorCreatedAt)).To(Equal(expected))
			},
			Entry("running", operatorCreatedAt.Add(time.Hour), nil, true),
			Entry("complete", operatorCreatedAt.Add(time.Hour), []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
			}, true),
			Entry("failed", operatorCreatedAt.Add(time.Hour), []batchv1.JobCondition{
				{Type: batchv1.JobFailed, Status: corev1.ConditionTrue},
			}, false),
			Entry("failed condition not true", operatorCreatedAt.Add(time.Hour), []batchv1.JobCondition{
				{Type: batchv1.JobFailed, Status: corev1.ConditionFalse},
			}, true),
			Entry("created in the same second as the operator", operatorCreatedAt, nil, true),
			Entry("created before the operator", operatorCreatedAt.Add(-time.Second), []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
			}, false),
		)
	})

	Context("monitoringResourceDeletePredicate", func() {
		var p monitoringResourceDeletePredicate

		It("ignores Create events", func() {
			Expect(p.Create(event.TypedCreateEvent[*dash0v1beta1.Dash0Monitoring]{
				Object: &dash0v1beta1.Dash0Monitoring{},
			})).To(BeFalse())
		})

		It("ignores Update events", func() {
			Expect(p.Update(event.TypedUpdateEvent[*dash0v1beta1.Dash0Monitoring]{
				ObjectOld: &dash0v1beta1.Dash0Monitoring{},
				ObjectNew: &dash0v1beta1.Dash0Monitoring{},
			})).To(BeFalse())
		})

		It("ignores Generic events", func() {
			Expect(p.Generic(event.TypedGenericEvent[*dash0v1beta1.Dash0Monitoring]{
				Object: &dash0v1beta1.Dash0Monitoring{},
			})).To(BeFalse())
		})

		It("fires on Delete of a manually managed monitoring resource (no auto-monitored label)", func() {
			Expect(p.Delete(event.TypedDeleteEvent[*dash0v1beta1.Dash0Monitoring]{
				Object: &dash0v1beta1.Dash0Monitoring{},
			})).To(BeTrue())
		})

		It("fires on Delete of a monitoring resource with unrelated labels", func() {
			Expect(p.Delete(event.TypedDeleteEvent[*dash0v1beta1.Dash0Monitoring]{
				Object: &dash0v1beta1.Dash0Monitoring{
					ObjectMeta: metav1.ObjectMeta{
						Labels: map[string]string{"some": "label"},
					},
				},
			})).To(BeTrue())
		})

		It("fires on Delete of an auto-managed monitoring resource", func() {
			Expect(p.Delete(event.TypedDeleteEvent[*dash0v1beta1.Dash0Monitoring]{
				Object: &dash0v1beta1.Dash0Monitoring{
					ObjectMeta: metav1.ObjectMeta{
						Labels: map[string]string{util.AutoMonitoredNamespaceLabel: util.TrueString},
					},
				},
			})).To(BeTrue())
		})
	})
})

func createOperatorConfigurationResourceWithAutoMonitorNamespaces(
	ctx context.Context,
	autoMonitorNamespacesEnabled *bool,
	labelSelector string,
	monitoringTemplate *dash0v1alpha1.MonitoringTemplate,
) *dash0v1alpha1.Dash0OperatorConfiguration {
	operatorConfigurationResource := &dash0v1alpha1.Dash0OperatorConfiguration{
		ObjectMeta: metav1.ObjectMeta{
			Name: OperatorConfigurationResourceName,
		},
		Spec: dash0v1alpha1.Dash0OperatorConfigurationSpec{
			SelfMonitoring: dash0v1alpha1.SelfMonitoring{
				Enabled: ptr.To(false),
			},
		},
	}

	if autoMonitorNamespacesEnabled != nil {
		operatorConfigurationResource.Spec.AutoMonitorNamespaces = dash0v1alpha1.AutoMonitorNamespaces{
			Enabled: autoMonitorNamespacesEnabled,
		}
	}
	if labelSelector != "" {
		operatorConfigurationResource.Spec.AutoMonitorNamespaces.LabelSelector = labelSelector
	}
	if monitoringTemplate != nil {
		operatorConfigurationResource.Spec.MonitoringTemplate = monitoringTemplate
	} else {
		operatorConfigurationResource.Spec.MonitoringTemplate = &dash0v1alpha1.MonitoringTemplate{}
	}

	Expect(k8sClient.Create(ctx, operatorConfigurationResource)).To(Succeed())
	operatorConfigurationResource.EnsureResourceIsMarkedAsAvailable()
	Expect(k8sClient.Status().Update(ctx, operatorConfigurationResource)).To(Succeed())
	return operatorConfigurationResource
}

func disableAutoNamespaceMonitoring(
	ctx context.Context,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
) {
	operatorConfigurationResource.Spec.AutoMonitorNamespaces.Enabled = new(false)
	Expect(k8sClient.Update(ctx, operatorConfigurationResource)).To(Succeed())
}

func triggerAutoNamespaceMonitoringReconcilerForOperatorConfiguration(
	ctx context.Context,
	autoNamespaceMonitoringReconciler *AutoNamespaceMonitoringReconciler,
) {
	_, err := autoNamespaceMonitoringReconciler.Reconcile(ctx, reconcile.Request{
		NamespacedName: types.NamespacedName{Name: OperatorConfigurationResourceName},
	})
	Expect(err).NotTo(HaveOccurred())
}

func triggerNamespaceWatcherReconcile(
	ctx context.Context,
	namespaceWatcher *NamespaceWatcher,
	namespaceName string,
) {
	_, err := namespaceWatcher.Reconcile(ctx, reconcile.Request{
		NamespacedName: types.NamespacedName{Name: namespaceName},
	})
	Expect(err).NotTo(HaveOccurred())
}

func verifyNamespaceHasAutoMonitoringResource(ctx context.Context, g Gomega, namespace string) {
	monitoringResources := listMonitoringResources(ctx, g, namespace)
	g.Expect(monitoringResources).To(HaveLen(1))
	monitoringResource := monitoringResources[0]
	g.Expect(monitoringResource.Name).To(Equal(util.MonitoringAutoResourceDefaultName))
	g.Expect(monitoringResource.Labels[util.AutoMonitoredNamespaceLabel]).To(Equal("true"))
}

func verifyNamespaceHasManualMonitoringResource(ctx context.Context, g Gomega, namespace string) {
	monitoringResources := listMonitoringResources(ctx, g, namespace)
	g.Expect(monitoringResources).To(HaveLen(1))
	monitoringResource := monitoringResources[0]
	g.Expect(monitoringResource.Name).To(Equal("manual-monitoring-resource"))
	g.Expect(monitoringResource.Labels[util.AutoMonitoredNamespaceLabel]).To(BeEmpty())
}

func listMonitoringResources(ctx context.Context, g Gomega, namespaceName string) []dash0v1beta1.Dash0Monitoring {
	list := &dash0v1beta1.Dash0MonitoringList{}
	g.Expect(k8sClient.List(ctx, list,
		client.InNamespace(namespaceName),
	)).To(Succeed())
	return list.Items
}

func createManualMonitoringResource(ctx context.Context, namespaceName string) {
	resource := &dash0v1beta1.Dash0Monitoring{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "manual-monitoring-resource",
			Namespace: namespaceName,
		},
	}
	Expect(k8sClient.Create(ctx, resource)).To(Succeed())
}

func createPreDeleteHookJob(ctx context.Context) *batchv1.Job {
	EnsureOperatorNamespaceExists(ctx, k8sClient)
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "dash0-operator-pre-delete",
			Namespace: OperatorNamespace,
			Labels: map[string]string{
				util.AppKubernetesIoComponentLabel: util.UninstallationProcessComponent,
			},
		},
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyOnFailure,
					Containers: []corev1.Container{{
						Name:  "pre-delete-job",
						Image: "operator-controller:test",
					}},
				},
			},
		},
	}
	Expect(k8sClient.Create(ctx, job)).To(Succeed())
	return job
}

func deletePreDeleteHookJob(ctx context.Context, job *batchv1.Job) {
	Expect(client.IgnoreNotFound(
		k8sClient.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationBackground)),
	)).To(Succeed())
	Eventually(func(g Gomega) {
		g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(job), &batchv1.Job{})).ToNot(Succeed())
	}).Should(Succeed())
}
