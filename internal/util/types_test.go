// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/util/cluster"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the cluster instrumentation config", func() {

	Describe("resolving the instrumentation delivery mechanism", func() {

		It("should resolve auto to init container while the minimum kubelet version is unknown", func() {
			config := newTestClusterInstrumentationConfig(
				dash0v1alpha1.InstrumentationDeliveryAuto,
				cluster.KubernetesVersion{Major: 1, Minor: 36},
				cluster.NewMinimumKubeletVersionDetector(),
			)
			Expect(config.ResolveInstrumentationDelivery()).
				To(Equal(cluster.ResolvedInstrumentationDeliveryInitContainer))
		})

		It("should resolve auto to image volume once all kubelets have been seen to be recent enough", func() {
			config := newTestClusterInstrumentationConfig(
				dash0v1alpha1.InstrumentationDeliveryAuto,
				cluster.KubernetesVersion{Major: 1, Minor: 36},
				startDetection("v1.36.0", "v1.37.1"),
			)
			Eventually(config.ResolveInstrumentationDelivery).
				Should(Equal(cluster.ResolvedInstrumentationDeliveryImageVolume))
		})

		It("should keep resolving auto to init container when one kubelet lags behind", func() {
			config := newTestClusterInstrumentationConfig(
				dash0v1alpha1.InstrumentationDeliveryAuto,
				cluster.KubernetesVersion{Major: 1, Minor: 36},
				startDetection("v1.36.0", "v1.35.4"),
			)
			Consistently(config.ResolveInstrumentationDelivery).
				Should(Equal(cluster.ResolvedInstrumentationDeliveryInitContainer))
		})

		It("should keep resolving auto to init container when the Kubernetes API server version is too old", func() {
			config := newTestClusterInstrumentationConfig(
				dash0v1alpha1.InstrumentationDeliveryAuto,
				cluster.KubernetesVersion{Major: 1, Minor: 35},
				startDetection("v1.36.0"),
			)
			Consistently(config.ResolveInstrumentationDelivery).
				Should(Equal(cluster.ResolvedInstrumentationDeliveryInitContainer))
		})

		It("should resolve auto to image volume on GKE Autopilot once all kubelets have the minimum GKE version", func() {
			config := newTestGkeAutopilotClusterInstrumentationConfig(
				cluster.GkeVersion{Major: 1, Minor: 37, Patch: 2, Build: 1042000},
				startDetection("v1.37.2-gke.1042000", "v1.37.3-gke.1000"),
			)
			Eventually(config.ResolveInstrumentationDelivery).
				Should(Equal(cluster.ResolvedInstrumentationDeliveryImageVolume))
		})

		It("should keep resolving auto to init container on GKE Autopilot when one kubelet is below the minimum GKE "+
			"version", func() {
			config := newTestGkeAutopilotClusterInstrumentationConfig(
				cluster.GkeVersion{Major: 1, Minor: 37, Patch: 2, Build: 1042000},
				startDetection("v1.37.2-gke.1042000", "v1.37.2-gke.1041999"),
			)
			Consistently(config.ResolveInstrumentationDelivery).
				Should(Equal(cluster.ResolvedInstrumentationDeliveryInitContainer))
		})

		It("should keep resolving auto to init container on GKE Autopilot when the API server is below the minimum "+
			"GKE version", func() {
			config := newTestGkeAutopilotClusterInstrumentationConfig(
				cluster.GkeVersion{Major: 1, Minor: 36, Patch: 6, Build: 1000},
				startDetection("v1.37.2-gke.1042000"),
			)
			Consistently(config.ResolveInstrumentationDelivery).
				Should(Equal(cluster.ResolvedInstrumentationDeliveryInitContainer))
		})

		It("should resolve an explicitly requested image volume delivery immediately", func() {
			config := newTestClusterInstrumentationConfig(
				dash0v1alpha1.InstrumentationDeliveryImageVolume,
				cluster.KubernetesVersion{Major: 1, Minor: 31},
				cluster.NewMinimumKubeletVersionDetector(),
			)
			Expect(config.ResolveInstrumentationDelivery()).
				To(Equal(cluster.ResolvedInstrumentationDeliveryImageVolume))
		})

		It("should report the previous and the current delivery mechanism when the setting changes", func() {
			config := newTestClusterInstrumentationConfig(
				dash0v1alpha1.InstrumentationDeliveryInitContainer,
				cluster.KubernetesVersion{Major: 1, Minor: 36},
				cluster.NewMinimumKubeletVersionDetector(),
			)
			previous, current := config.UpdateRequestedInstrumentationDelivery(
				dash0v1alpha1.InstrumentationDeliveryImageVolume,
				logd.Discard(),
			)
			Expect(previous).To(Equal(cluster.ResolvedInstrumentationDeliveryInitContainer))
			Expect(current).To(Equal(cluster.ResolvedInstrumentationDeliveryImageVolume))
			Expect(config.ResolveInstrumentationDelivery()).
				To(Equal(cluster.ResolvedInstrumentationDeliveryImageVolume))
		})
	})

	Describe("waiting for the instrumentation delivery mechanism to settle", func() {

		It("should wait for the minimum kubelet version detection when auto is requested", func() {
			config := newTestClusterInstrumentationConfig(
				dash0v1alpha1.InstrumentationDeliveryAuto,
				cluster.KubernetesVersion{Major: 1, Minor: 36},
				startDetection("v1.36.0", "v1.37.1"),
			)

			Expect(config.WaitForInstrumentationDeliveryAutoToBeResolved(context.Background(), time.Minute)).
				To(Equal(cluster.ResolvedInstrumentationDeliveryImageVolume))
		})

		It("should wait for the minimum kubelet version detection when no delivery has been requested", func() {
			config := newTestClusterInstrumentationConfig(
				"",
				cluster.KubernetesVersion{Major: 1, Minor: 36},
				startDetection("v1.36.0", "v1.37.1"),
			)

			Expect(config.WaitForInstrumentationDeliveryAutoToBeResolved(context.Background(), time.Minute)).
				To(Equal(cluster.ResolvedInstrumentationDeliveryImageVolume))
		})

		DescribeTable("should not wait for the detection when the mechanism has been requested explicitly",
			func(
				requested dash0v1alpha1.InstrumentationDelivery,
				expected cluster.ResolvedInstrumentationDelivery,
			) {
				// The detection is never started, so it never settles. Passing a timeout far beyond the test's own
				// budget means the call can only return by skipping the wait altogether.
				config := newTestClusterInstrumentationConfig(
					requested,
					cluster.KubernetesVersion{Major: 1, Minor: 36},
					cluster.NewMinimumKubeletVersionDetector(),
				)

				Expect(config.WaitForInstrumentationDeliveryAutoToBeResolved(context.Background(), time.Hour)).
					To(Equal(expected))
			},
			Entry("init container",
				dash0v1alpha1.InstrumentationDeliveryInitContainer,
				cluster.ResolvedInstrumentationDeliveryInitContainer),
			Entry("image volume",
				dash0v1alpha1.InstrumentationDeliveryImageVolume,
				cluster.ResolvedInstrumentationDeliveryImageVolume),
		)
	})

	Describe("the resources of the instrumentation init container", func() {

		newConfig := func(extraConfigResources ResourceRequirementsWithGoMemLimit) *ClusterInstrumentationConfig {
			extraConfig := ExtraConfigDefaults
			extraConfig.InstrumentationInitContainerResources = extraConfigResources
			return NewClusterInstrumentationConfig(
				Images{}, PossibleCollectorUrls{}, "", extraConfig, dash0v1alpha1.InstrumentationDeliveryAuto,
				nil, false, false, false, true, true,
			)
		}

		extraConfigResources := ResourceRequirementsWithGoMemLimit{
			Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")},
		}

		It("should use the resources from the extra config map without a setting in the operator configuration", func() {
			config := newConfig(extraConfigResources)
			Expect(config.InstrumentationInitContainerResources()).To(Equal(corev1.ResourceRequirements{
				Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")},
			}))
		})

		It("should use the resources from the operator configuration instead of the ones from the extra config map", func() {
			config := newConfig(extraConfigResources)
			override := &corev1.ResourceRequirements{
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")},
				Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")},
			}
			config.UpdateInstrumentationInitContainerResources(override)
			// Modifying the setting afterwards has no effect, the config holds a copy.
			override.Limits[corev1.ResourceCPU] = resource.MustParse("2")

			resources := config.InstrumentationInitContainerResources()
			Expect(resources.Limits.Cpu().String()).To(Equal("100m"))
			Expect(resources.Limits).ToNot(HaveKey(corev1.ResourceMemory))
			Expect(resources.Requests.Memory().String()).To(Equal("64Mi"))
			Expect(extraConfigResources.Limits).To(HaveLen(1))
		})

		It("should fall back to the resources from the extra config map when the setting is removed", func() {
			config := newConfig(extraConfigResources)
			config.UpdateInstrumentationInitContainerResources(&corev1.ResourceRequirements{
				Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
			})
			config.UpdateInstrumentationInitContainerResources(nil)
			resources := config.InstrumentationInitContainerResources()
			Expect(resources.Limits.Memory().String()).To(Equal("128Mi"))
		})
	})
})

func newTestClusterInstrumentationConfig(
	requestedInstrumentationDelivery dash0v1alpha1.InstrumentationDelivery,
	apiServerVersion cluster.KubernetesVersion,
	minimumKubeletVersionDetector *cluster.MinimumKubeletVersionDetector,
) *ClusterInstrumentationConfig {
	config := NewClusterInstrumentationConfig(
		Images{},
		PossibleCollectorUrls{},
		"",
		ExtraConfigDefaults,
		requestedInstrumentationDelivery,
		nil,
		false,
		false,
		false,
		true,
		true,
	)
	config.SetKubernetesVersions(
		cluster.KubernetesVersionInfo{Version: apiServerVersion, Detected: true},
		minimumKubeletVersionDetector,
	)
	return config
}

func newTestGkeAutopilotClusterInstrumentationConfig(
	apiServerGkeVersion cluster.GkeVersion,
	minimumKubeletVersionDetector *cluster.MinimumKubeletVersionDetector,
) *ClusterInstrumentationConfig {
	config := newTestClusterInstrumentationConfig(
		dash0v1alpha1.InstrumentationDeliveryAuto,
		cluster.KubernetesVersion{Major: apiServerGkeVersion.Major, Minor: apiServerGkeVersion.Minor},
		minimumKubeletVersionDetector,
	)
	config.IsGkeAutopilot = true
	config.kubernetesApiServerVersion.GkeVersion = &apiServerGkeVersion
	return config
}

func startDetection(kubeletVersions ...string) *cluster.MinimumKubeletVersionDetector {
	nodes := make([]runtime.Object, 0, len(kubeletVersions))
	for i, kubeletVersion := range kubeletVersions {
		nodes = append(nodes, &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("node-%d", i)},
			Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{KubeletVersion: kubeletVersion}},
		})
	}
	detector := cluster.NewMinimumKubeletVersionDetector()
	detector.StartDetection(context.Background(), fake.NewClientset(nodes...), nil, logd.Discard())
	return detector
}
