// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/dash0hq/dash0-operator/internal/util"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	k8sAttributesShareProcessorFeatureGate = "processor.k8sattributes.ShareProcessorBetweenPipelines"

	operatorManagedResourcesSelector = util.AppKubernetesIoManagedByLabel + "=dash0-operator"
)

var (
	collectorDaemonSetName = fmt.Sprintf(
		"%s-opentelemetry-collector-agent-daemonset",
		operatorHelmReleaseName,
	)
	collectorDaemonSetNameQualified = fmt.Sprintf(
		"daemonset/%s",
		collectorDaemonSetName,
	)
	collectorDeploymentName = fmt.Sprintf(
		"%s-cluster-metrics-collector-deployment",
		operatorHelmReleaseName,
	)
	collectorDeploymentNameQualified = fmt.Sprintf(
		"deployment/%s",
		collectorDeploymentName,
	)
	collectorDaemonSetConfigMapName = fmt.Sprintf(
		"%s-opentelemetry-collector-agent-cm",
		operatorHelmReleaseName,
	)
	collectorDaemonSetConfigMapNameQualified = fmt.Sprintf(
		"configmap/%s",
		collectorDaemonSetConfigMapName,
	)
	collectorDeploymentConfigMapName = fmt.Sprintf(
		"%s-cluster-metrics-collector-cm",
		operatorHelmReleaseName,
	)
	collectorDeploymentConfigMapNameQualified = fmt.Sprintf(
		"configmap/%s",
		collectorDeploymentConfigMapName,
	)
	signalControlCollectorName = fmt.Sprintf(
		"%s-signal-control-collector-deployment",
		operatorHelmReleaseName,
	)
	signalControlCollectorNameQualified = fmt.Sprintf(
		"deployment/%s",
		signalControlCollectorName,
	)
	signalControlCollectorConfigMapName = fmt.Sprintf(
		"%s-signal-control-collector-cm",
		operatorHelmReleaseName,
	)
	signalControlCollectorConfigMapNameQualified = fmt.Sprintf(
		"configmap/%s",
		signalControlCollectorConfigMapName,
	)
	signalControlCollectorServiceName = fmt.Sprintf(
		"%s-signal-control-collector-service",
		operatorHelmReleaseName,
	)
	signalControlCollectorServiceNameQualified = fmt.Sprintf(
		"service/%s",
		signalControlCollectorServiceName,
	)

	collectorReadyLogMessage = "Everything is ready. Begin running and processing data."

	// signalControlCollectorExpectedReplicas mirrors the chart default
	// operator.collectors.signalControlCollectorReplicas.
	signalControlCollectorExpectedReplicas = 2

	// signalControlComponentSnippets are the SignalControl components that must appear in the SignalControl
	// collector's config map, and in none of the other two collectors' config maps.
	signalControlComponentSnippets = []string{
		"dash0settingsonedgeextension",
		"dash0sampling:",
		"dash0redmetrics:",
		"dash0signaltometrics:",
		"dash0filter/ingress:",
		"dash0filter/egress:",
		"dash0transform:",
		"dash0resource:",
		"dash0operation:",
		"dash0metricrecorder:",
		"dash0metering:",
		"metrics/signal-control-counters:",
		"traces/sampled:",
		"forward/traces-to-sampling",
	}
)

func waitForCollectorToStart(operatorNamespace string, operatorHelmChart string) {
	By("validating that the OpenTelemetry collector has been created and is running as expected")
	verifyCollectorIsUp := func(g Gomega) {
		// Even though this command comes with its own timeout, we still have to wrap it in an Eventually block, since
		// it will fail outright if the daemonset has not been created yet.
		g.Expect(runAndIgnoreOutput(
			exec.Command("kubectl",
				"rollout",
				"status",
				"daemonset",
				collectorDaemonSetName,
				"--namespace",
				operatorNamespace,
				"--timeout",
				"20s",
			))).To(Succeed())
		g.Expect(runAndIgnoreOutput(
			exec.Command("kubectl",
				"rollout",
				"status",
				"deployment",
				collectorDeploymentName,
				"--namespace",
				operatorNamespace,
				"--timeout",
				"20s",
			))).To(Succeed())
	}

	Eventually(verifyCollectorIsUp, 60*time.Second, time.Second).Should(Succeed())

	verifyCollectorHasOwnerReference(operatorNamespace, operatorHelmChart)
}

func verifyCollectorHasOwnerReference(operatorNamespace string, operatorHelmChart string) {
	chartNameParts := strings.Split(operatorHelmChart, "/")
	chartName := chartNameParts[len(chartNameParts)-1]
	controllerDeploymentName := fmt.Sprintf("%s-controller", chartName)

	output, err := run(
		exec.Command(
			"kubectl",
			"get",
			"--namespace",
			operatorNamespace,
			collectorDaemonSetNameQualified,
			"-o",
			"jsonpath={.metadata.ownerReferences[0].name}",
		))
	Expect(err).NotTo(HaveOccurred())
	Expect(output).To(Equal(controllerDeploymentName))

	output, err = run(
		exec.Command(
			"kubectl",
			"get",
			"--namespace",
			operatorNamespace,
			collectorDeploymentNameQualified,
			"-o",
			"jsonpath={.metadata.ownerReferences[0].name}",
		))
	Expect(err).NotTo(HaveOccurred())
	Expect(output).To(Equal(controllerDeploymentName))
}

func readCollectorDaemonSetField(g Gomega, operatorNamespace string, jsonPath string) string {
	output, err := run(exec.Command(
		"kubectl",
		"get",
		"daemonset",
		collectorDaemonSetName,
		"--namespace",
		operatorNamespace,
		"-o",
		"jsonpath="+jsonPath,
	), false)
	g.Expect(err).ToNot(HaveOccurred())
	return output
}

// verifyThatCollectorIsRemovedEventually assumes that the collector definitely has been deployed before this function
// is called, otherwise the way the verification is implemented is not valid.
func verifyThatCollectorIsRemovedEventually() {
	By("validating that the OpenTelemetry collector is removed eventually")
	Eventually(verifyCollectorDaemonSetIsNotPresent, 60*time.Second, time.Second).Should(Succeed())
	Eventually(verifyCollectorDeploymentIsNotPresent, 60*time.Second, time.Second).Should(Succeed())
}

func verifyThatOperatorManagedClusterScopedResourcesAreRemovedEventually() {
	By("validating that the cluster roles and cluster role bindings managed by the operator are removed eventually")
	Eventually(func(g Gomega) {
		output, err := run(exec.Command(
			"kubectl",
			"get",
			"clusterroles,clusterrolebindings",
			"--selector",
			operatorManagedResourcesSelector,
			"--output",
			"name",
		), false)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(strings.TrimSpace(output)).To(BeEmpty())
	}, 60*time.Second, time.Second).Should(Succeed())
}

func verifyThatCollectorIsNotPresentConsistently() {
	By("validating that the OpenTelemetry collector is not present consistently")
	Consistently(verifyCollectorDaemonSetIsNotPresent, 30*time.Second, time.Second).Should(Succeed())
	Consistently(verifyCollectorDeploymentIsNotPresent, 30*time.Second, time.Second).Should(Succeed())
}

func verifyCollectorDaemonSetIsNotPresent(g Gomega) {
	g.Expect(runAndIgnoreOutput(
		exec.Command(
			"kubectl",
			"get",
			"daemonset",
			"--namespace",
			operatorNamespace,
			collectorDaemonSetName,
		), false, false, false)).ToNot(Succeed())
}

func verifyCollectorDeploymentIsNotPresent(g Gomega) {
	g.Expect(runAndIgnoreOutput(
		exec.Command(
			"kubectl",
			"get",
			"deployment",
			"--namespace",
			operatorNamespace,
			collectorDeploymentName,
		), false, false, false)).ToNot(Succeed())
}

func verifyDaemonSetCollectorConfigMapContainsString(operatorNamespace string, s string) {
	verifyConfigMapContainsString(operatorNamespace, collectorDaemonSetConfigMapNameQualified, s)
}

// nolint:unused
func verifyDeploymentCollectorConfigMapContainsString(operatorNamespace string, s string) {
	verifyConfigMapContainsString(operatorNamespace, collectorDeploymentConfigMapNameQualified, s)
}

func verifyDaemonSetCollectorConfigMapDoesNotContainStrings(operatorNamespace string, s string) {
	verifyConfigMapDoesNotContainStrings(operatorNamespace, collectorDaemonSetConfigMapNameQualified, s)
}

func verifyDeploymentCollectorConfigMapDoesNotContainStrings(operatorNamespace string, s string) {
	verifyConfigMapDoesNotContainStrings(operatorNamespace, collectorDeploymentConfigMapNameQualified, s)
}

func verifyConfigMapContainsString(operatorNamespace string, configMapNameQualified, s string) {
	verifyCommandOutputContainsStrings(
		exec.Command(
			"kubectl",
			"get",
			"-n",
			operatorNamespace,
			configMapNameQualified,
			"-o",
			`jsonpath="{.data.config\.yaml}"`,
		),
		20*time.Second,
		s,
	)
}

func verifyCollectorContainerArgsContainString(operatorNamespace string, workloadNameQualified string, s string) {
	verifyCommandOutputContainsStrings(
		exec.Command(
			"kubectl",
			"get",
			"-n",
			operatorNamespace,
			workloadNameQualified,
			"-o",
			`jsonpath={.spec.template.spec.containers[?(@.name=="opentelemetry-collector")].args}`,
		),
		60*time.Second,
		s,
	)
}

func verifyCollectorContainerArgsDoNotContainString(operatorNamespace string, workloadNameQualified string, s string) {
	// Guards against passing vacuously on empty output.
	verifyCollectorContainerArgsContainString(operatorNamespace, workloadNameQualified, "--config=")
	verifyCommandOutputDoesNotContainStrings(
		exec.Command(
			"kubectl",
			"get",
			"-n",
			operatorNamespace,
			workloadNameQualified,
			"-o",
			`jsonpath={.spec.template.spec.containers[?(@.name=="opentelemetry-collector")].args}`,
		),
		s,
	)
}

func verifyCollectorConfigMapsAreCompressed(operatorNamespace string) {
	verifyConfigMapIsCompressed(operatorNamespace, collectorDaemonSetConfigMapNameQualified)
	verifyConfigMapIsCompressed(operatorNamespace, collectorDeploymentConfigMapNameQualified)
}

func verifyConfigMapIsCompressed(operatorNamespace string, configMapNameQualified string) {
	output, err := run(
		exec.Command(
			"kubectl",
			"get",
			"-n",
			operatorNamespace,
			configMapNameQualified,
			"-o",
			"json",
		),
		false,
	)
	Expect(err).ToNot(HaveOccurred())

	var configMap struct {
		Data       map[string]string `json:"data"`
		BinaryData map[string]string `json:"binaryData"`
	}
	Expect(json.Unmarshal([]byte(output), &configMap)).To(Succeed())
	Expect(configMap.Data).NotTo(HaveKey("config.yaml"),
		"expected config map %s to use binaryData (compression enabled), but found config.yaml in data instead",
		configMapNameQualified,
	)
	Expect(configMap.BinaryData).To(HaveKey("config.yaml"),
		"expected config map %s to have a compressed config.yaml entry in binaryData",
		configMapNameQualified,
	)
	Expect(configMap.BinaryData["config.yaml"]).NotTo(BeEmpty(),
		"expected config map %s binaryData[\"config.yaml\"] to be non-empty",
		configMapNameQualified,
	)
}

func verifyConfigMapDoesNotContainStrings(operatorNamespace string, configMapNameQualified, s string) {
	verifyCommandOutputDoesNotContainStrings(
		exec.Command(
			"kubectl",
			"get",
			"-n",
			operatorNamespace,
			configMapNameQualified,
			"-o",
			`jsonpath="{.data.config\.yaml}"`,
		),
		s,
	)
}

func verifyCollectorHasReloadedItsConfiguration(collectorNameQualified string, minTimestamp time.Time) {
	// nolint:lll
	// Note: It can take up to a minute until the config change can be detected by the configreloader, due to the
	// default of 1 minute for kubelet's syncFrequency setting, see
	// https://kubernetes.io/docs/reference/config-api/kubelet-config.v1beta1/#kubelet-config-k8s-io-v1beta1-KubeletConfiguration.
	// And then it also takes a couple of seconds until the collector has actually reloaded its configuration after
	// receiving SIGHUB. Hence, we use a 2-minute timeout here.
	By(fmt.Sprintf("verify that %s has reloaded its configuration", collectorNameQualified))
	Eventually(func(g Gomega) {
		mostRecentCollectorReadyTimeStamp := findCollectorReadyLogTimestamp(g, collectorNameQualified)
		g.Expect(mostRecentCollectorReadyTimeStamp).To(BeTemporally(">", minTimestamp))
	}, 2*time.Minute, time.Second).Should(Succeed())
}

// findCollectorReadyLogTimestamp searches through the pod logs of all pods belonging to the given collector
// workload. For each pod, it looks for the most recent timestamp of the log line
// "Everything is ready. Begin running and processing data."
// It then returns the oldest of all these timestamps. By returning the oldest of the per-pod most-recent timestamps,
// callers can use this function to wait until every pod has reported readiness (for example after the initial start, or
// after a hot-reloaded of the collector configuration).
func findCollectorReadyLogTimestamp(g Gomega, collectorNameQualified string) time.Time {
	podNames := getCollectorPodNames(g, collectorNameQualified)
	g.Expect(podNames).ToNot(BeEmpty(),
		"Expected to find at least one pod for collector %s, but found none.", collectorNameQualified)

	mostRecentPerPod := map[string]time.Time{}
	for _, podName := range podNames {
		allCollectorReadyLogLines := getMatchingLogLinesFomCollectorContainerLog(
			g,
			operatorNamespace,
			podName,
			"opentelemetry-collector",
			collectorReadyLogMessage,
		)
		g.Expect(allCollectorReadyLogLines).ToNot(BeEmpty(),
			"Expected to find a log line containing the string \"%s\" in pod %s, but no such line has been found.",
			collectorReadyLogMessage, podName)

		mostRecentCollectorReadyLogLine := allCollectorReadyLogLines[len(allCollectorReadyLogLines)-1]
		timeStampRaw := strings.Split(mostRecentCollectorReadyLogLine, "\t")[0]
		timeStamp, err := time.Parse(time.RFC3339, timeStampRaw)
		g.Expect(err).ToNot(HaveOccurred(), "could not parse time stamp from collector startup log line")
		mostRecentPerPod[podName] = timeStamp
	}

	var oldestTimestampAcrossAllPods time.Time
	first := true
	for _, ts := range mostRecentPerPod {
		if first || ts.Before(oldestTimestampAcrossAllPods) {
			oldestTimestampAcrossAllPods = ts
			first = false
		}
	}
	return oldestTimestampAcrossAllPods
}

func getCollectorPodNames(g Gomega, collectorNameQualified string) []string {
	labelSelector := labelSelectorForCollector(collectorNameQualified)
	g.Expect(labelSelector).ToNot(BeEmpty(),
		"no label selector known for collector workload %q", collectorNameQualified)

	output, err := run(
		exec.Command(
			"kubectl",
			"get",
			"pods",
			"--namespace",
			operatorNamespace,
			"-l",
			labelSelector,
			"-o",
			"jsonpath={.items[*].metadata.name}",
		),
		false,
	)
	g.Expect(err).ToNot(HaveOccurred())
	return strings.Fields(strings.TrimSpace(output))
}

// findClusterMetricsCollectorLeader returns the name of the cluster metrics collector pod that holds the leader
// election lease. The lease holder identity is a random UUID that the k8s_leader_elector extension logs on startup, so
// the leader is the pod whose collector container log contains that UUID.
func findClusterMetricsCollectorLeader(g Gomega) string {
	holderIdentity, err := run(exec.Command(
		"kubectl",
		"get",
		"lease",
		"--namespace", operatorNamespace,
		fmt.Sprintf("%s-cluster-metrics-collector-lease", operatorHelmReleaseName),
		"-o", "jsonpath={.spec.holderIdentity}",
	), false)
	g.Expect(err).NotTo(HaveOccurred())
	holderIdentity = strings.TrimSpace(holderIdentity)
	g.Expect(holderIdentity).NotTo(BeEmpty())

	var leaders []string
	for _, podName := range getCollectorPodNames(g, collectorDeploymentNameQualified) {
		if len(getMatchingLogLinesFomCollectorContainerLog(
			g, operatorNamespace, podName, "opentelemetry-collector", holderIdentity)) > 0 {
			leaders = append(leaders, podName)
		}
	}
	g.Expect(leaders).To(HaveLen(1), "expected exactly one pod to hold the lease %s", holderIdentity)
	return leaders[0]
}

func labelSelectorForCollector(collectorNameQualified string) string {
	switch collectorNameQualified {
	case collectorDaemonSetNameQualified:
		return "app.kubernetes.io/name=opentelemetry-collector,app.kubernetes.io/component=agent-collector"
	case collectorDeploymentNameQualified:
		return "app.kubernetes.io/name=opentelemetry-collector,app.kubernetes.io/component=cluster-metrics-collector"
	case signalControlCollectorNameQualified:
		return "app.kubernetes.io/name=opentelemetry-collector,app.kubernetes.io/component=signal-control-collector"
	}
	return ""
}

func getMatchingLogLinesFomCollectorContainerLog(
	g Gomega,
	operatorNamespace string,
	collectorName string,
	containerName string,
	needle string,
) []string {
	matchingLines := []string{}
	command := getLogsViaKubectl(operatorNamespace, collectorName, containerName)
	logs, err := run(command, false)
	g.Expect(err).ToNot(HaveOccurred())
	lines := strings.Split(logs, "\n")
	for _, line := range lines {
		if strings.Contains(line, needle) {
			matchingLines = append(matchingLines, line)
		}
	}
	return matchingLines
}

func getLogsViaKubectl(namespace string, workloadName string, containerName string) *exec.Cmd {
	return exec.Command(
		"kubectl",
		"logs",
		"-n",
		namespace,
		workloadName,
		"-c",
		containerName,
	)
}

// getDaemonSetCollectorPodRestartCounts returns the restart counts of the opentelemetry-collector container
// for all pods belonging to the collector daemonset, with the pod name as the key.
func getDaemonSetCollectorPodRestartCounts(operatorNamespace string) map[string]int {
	return getCollectorPodRestartCounts(
		operatorNamespace,
		"app.kubernetes.io/name=opentelemetry-collector,app.kubernetes.io/component=agent-collector",
	)
}

// getDeploymentCollectorPodRestartCounts returns the restart counts of the opentelemetry-collector container
// for all pods belonging to the collector deployment, with the pod name as the key.
func getDeploymentCollectorPodRestartCounts(operatorNamespace string) map[string]int {
	return getCollectorPodRestartCounts(
		operatorNamespace,
		"app.kubernetes.io/name=opentelemetry-collector,app.kubernetes.io/component=cluster-metrics-collector",
	)
}

func getCollectorPodRestartCounts(operatorNamespace string, labelSelector string) map[string]int {
	output, err := run(
		exec.Command(
			"kubectl",
			"get",
			"pods",
			"--namespace",
			operatorNamespace,
			"-l",
			labelSelector,
			"-o",
			"json",
		),
		false,
	)
	Expect(err).ToNot(HaveOccurred())

	var podList struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Status struct {
				ContainerStatuses []struct {
					Name         string `json:"name"`
					RestartCount int    `json:"restartCount"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	Expect(json.Unmarshal([]byte(output), &podList)).To(Succeed())

	restartCounts := map[string]int{}
	for _, pod := range podList.Items {
		for _, containerStatus := range pod.Status.ContainerStatuses {
			if containerStatus.Name == "opentelemetry-collector" {
				restartCounts[pod.Metadata.Name] = containerStatus.RestartCount
				break
			}
		}
	}
	return restartCounts
}

// deleteCollectorPodAndGetCollectorContainerTerminatedState deletes one pod of the given collector workload and returns
// the terminated state of its opentelemetry-collector container. The state is read from a watch, since the pod is
// removed right after its containers have terminated.
func deleteCollectorPodAndGetCollectorContainerTerminatedState(
	collectorNameQualified string,
) *corev1.ContainerStateTerminated {
	podNames := getCollectorPodNames(Default, collectorNameQualified)
	Expect(podNames).ToNot(BeEmpty(),
		"Expected to find at least one pod for collector %s, but found none.", collectorNameQualified)
	podName := podNames[0]

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// Watching a list (via the field selector) instead of the named pod starts the watch at the resource version of the
	// initial list, so no event after the initial ADDED event is missed.
	watchPod := exec.CommandContext(
		ctx,
		"kubectl",
		"get",
		"pods",
		"--namespace",
		operatorNamespace,
		"--field-selector",
		fmt.Sprintf("metadata.name=%s", podName),
		"--watch",
		"--output-watch-events",
		"--output",
		"json",
	)
	e2ePrint("running: %s\n", strings.Join(watchPod.Args, " "))
	stdout, err := watchPod.StdoutPipe()
	Expect(err).ToNot(HaveOccurred())
	var stderr bytes.Buffer
	watchPod.Stderr = &stderr
	Expect(watchPod.Start()).To(Succeed())
	stopWatch := sync.OnceFunc(func() {
		cancel()
		_ = watchPod.Wait()
	})
	defer stopWatch()

	decoder := json.NewDecoder(stdout)
	podDeletionRequested := false
	var terminatedState *corev1.ContainerStateTerminated
	for {
		var event struct {
			Type   string     `json:"type"`
			Object corev1.Pod `json:"object"`
		}
		if err = decoder.Decode(&event); err != nil {
			// stderr must only be read after the process has terminated.
			stopWatch()
			Expect(err).ToNot(HaveOccurred(),
				"watching pod %s did not report its deletion, kubectl stderr: %s", podName, stderr.String())
		}
		for _, containerStatus := range event.Object.Status.ContainerStatuses {
			if containerStatus.Name == "opentelemetry-collector" && containerStatus.State.Terminated != nil {
				terminatedState = containerStatus.State.Terminated
			}
		}
		if event.Type == "DELETED" {
			return terminatedState
		}
		if !podDeletionRequested {
			Expect(runAndIgnoreOutput(exec.Command(
				"kubectl",
				"delete",
				"pod",
				"--namespace",
				operatorNamespace,
				podName,
				"--wait=false",
			))).To(Succeed())
			podDeletionRequested = true
		}
	}
}
