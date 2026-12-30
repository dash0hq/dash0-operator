// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package cluster

// AllKubeletsAuthorizePodsViaNodesPods reports whether every kubelet of the cluster is known to authorize its /pods
// endpoint against nodes/pods before nodes/proxy, which requires the feature gate KubeletFineGrainedAuthz to be locked
// to true in the minimum kubelet version (see kubeletFineGrainedAuthzLockedVersion).
func AllKubeletsAuthorizePodsViaNodesPods(minimumKubeletVersionInfo KubernetesVersionInfo) bool {
	return minimumKubeletVersionInfo.Detected &&
		minimumKubeletVersionInfo.IsAtLeast(kubeletFineGrainedAuthzLockedVersion)
}
