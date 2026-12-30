// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("AllKubeletsAuthorizePodsViaNodesPods", func() {
	DescribeTable("should report whether all kubelets authorize /pods against nodes/pods",
		func(minimumKubeletVersionInfo KubernetesVersionInfo, expected bool) {
			Expect(AllKubeletsAuthorizePodsViaNodesPods(minimumKubeletVersionInfo)).To(Equal(expected))
		},
		Entry("not while the minimum kubelet version is unknown", KubernetesVersionInfo{}, false),
		Entry("not for kubelet 1.33, where KubeletFineGrainedAuthz can be switched off",
			KubernetesVersionInfo{Version: KubernetesVersion{Major: 1, Minor: 33}, Detected: true}, false),
		Entry("not for kubelet 1.35, where KubeletFineGrainedAuthz can be switched off",
			KubernetesVersionInfo{Version: KubernetesVersion{Major: 1, Minor: 35}, Detected: true}, false),
		Entry("for kubelet 1.36, where KubeletFineGrainedAuthz is locked to true",
			KubernetesVersionInfo{Version: KubernetesVersion{Major: 1, Minor: 36}, Detected: true}, true),
		Entry("for kubelet 1.37",
			KubernetesVersionInfo{Version: KubernetesVersion{Major: 1, Minor: 37}, Detected: true}, true),
		Entry("for a hypothetical kubelet 2.0",
			KubernetesVersionInfo{Version: KubernetesVersion{Major: 2, Minor: 0}, Detected: true}, true),
	)
})
