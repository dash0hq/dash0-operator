// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/dash0hq/dash0-operator/internal/startup"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type helmSearchResult struct {
	Version string `json:"version"`
}

const (
	localHelmChart          = "helm-chart/dash0-operator"
	operatorHelmReleaseName = "e2e-tests-operator-hr"

	publishedChart    = "dash0-operator/dash0-operator"
	publishedChartUrl = "https://dash0hq.github.io/dash0-operator"

	// agent0ConnectorDummyToken is the auth token configured for the agent0-connector in the corresponding test.
	agent0ConnectorDummyToken = "auth_e2e-agent0-connector-dummy-token"

	// operatorManagerMetricsPort is the port of the --metrics-bind-address argument of the operator manager.
	operatorManagerMetricsPort = 8080

	operatorManagerLiveHeapMetricName = "go_gc_heap_live_bytes"
)

var (
	operatorManagerHeapMetricNames = []string{
		operatorManagerLiveHeapMetricName,
		"go_memstats_heap_alloc_bytes",
		"go_memstats_heap_inuse_bytes",
		"go_memstats_heap_idle_bytes",
		"go_memstats_heap_released_bytes",
		"process_resident_memory_bytes",
	}
	portForwardLocalPortRegex = regexp.MustCompile(`^Forwarding from 127\.0\.0\.1:(\d+) -> `)
)

// secretsThatMustNeverAppearInLogs enumerates every plaintext secret value the e2e suite configures. The operator
// manager must never write any of them to its logs; they must be redacted. Extend this list when adding new secrets.
var secretsThatMustNeverAppearInLogs = []string{
	defaultToken,
	agent0ConnectorDummyToken,
}

var (
	operatorHelmChart    = localHelmChart
	operatorHelmChartUrl = ""
	operatorNamespace    = "e2e-operator-namespace"
)

func determineOperatorHelmChart() {
	operatorHelmChart = getEnvOrDefault("OPERATOR_HELM_CHART", operatorHelmChart)
	operatorHelmChartUrl = getEnvOrDefault("OPERATOR_HELM_CHART_URL", operatorHelmChartUrl)
}

func isLocalHelmChart(chart string) bool {
	return chart == localHelmChart
}

func deployOperatorWithDefaultAutoOperationConfiguration(
	operatorNamespace string,
	operatorHelmChart string,
	operatorHelmChartUrl string,
	operatorHelmChartVersion string,
	images *Images,
	selfMonitoringEnabled bool,
	additionalHelmParameters map[string]string,
) {
	err := deployOperator(
		operatorNamespace,
		operatorHelmChart,
		operatorHelmChartUrl,
		operatorHelmChartVersion,
		images,
		defaultAutoOperatorConfigurationValues(selfMonitoringEnabled),
		additionalHelmParameters,
	)
	Expect(err).ToNot(HaveOccurred())
}

func defaultAutoOperatorConfigurationValues(selfMonitoringEnabled bool) *startup.OperatorConfigurationValues {
	return &startup.OperatorConfigurationValues{
		Endpoint:              defaultEndpoint,
		ApiEndpoint:           dash0ApiMockServiceBaseUrl,
		Token:                 defaultToken,
		SelfMonitoringEnabled: selfMonitoringEnabled,
		KubernetesInfrastructureMetricsCollectionEnabled: true,
		CollectPodLabelsAndAnnotationsEnabled:            true,
		PrometheusCrdSupportEnabled:                      false,
		TelemetryCollectionEnabled:                       true,
	}
}

//nolint:unparam
func deployOperatorWithoutAutoOperationConfiguration(
	operatorNamespace string,
	operatorHelmChart string,
	operatorHelmChartUrl string,
	operatorHelmChartVersion string,
	images *Images,
	additionalHelmParameters map[string]string,
) {
	err := deployOperator(
		operatorNamespace,
		operatorHelmChart,
		operatorHelmChartUrl,
		operatorHelmChartVersion,
		images,
		nil,
		additionalHelmParameters,
	)
	Expect(err).ToNot(HaveOccurred())
}

func deployOperator(
	operatorNamespace string,
	operatorHelmChart string,
	operatorHelmChartUrl string,
	operatorHelmChartVersion string,
	images *Images,
	operatorConfigurationValues *startup.OperatorConfigurationValues,
	additionalHelmParameters map[string]string,
) error {
	return executeOperatorHelmChart(
		"install",
		operatorNamespace,
		operatorHelmChart,
		operatorHelmChartUrl,
		operatorHelmChartVersion,
		images,
		operatorConfigurationValues,
		additionalHelmParameters,
	)
}

// deployPreviousOperatorRelease deploys the "previous" chart release from the published Helm chart and returns the
// version it has deployed. The term "previous" has a slightly different meaning, depending on whether the test suite as
// a whole is running with the local Helm chart or the published Helm chart.
//   - When running the test suite with the local Helm chart, it will install the most recent release. For the
//     "operator upgrade" test suite, this verifies that users running the currently published release can upgrade
//     to the next release, which will be built from the current state of local source code.
//   - When running the test suite with the published Helm chart, it will install the release before the most recent
//     release. For the "operator upgrade" test suite, this verifies that users running the previous release can upgrade
//     to the current release.
//
// The version of the installed release is returned as a string.
func deployPreviousOperatorRelease() string {
	version := ""
	// check whether the test suite generally runs with the local Helm chart the published Helm chart
	if isLocalHelmChart(operatorHelmChart) {
		// The test suite is running against a local Helm chart. The "previous release" is the most recently
		// published chart happens to be.
		version = readLatestPublishedChartVersion(publishedChart, publishedChartUrl)
	} else {
		// The test suite is already running against the published chart. We need to install the version before the most
		// recently published version.
		version = readPreviousPublishedChartVersion(publishedChart, publishedChartUrl)
	}

	By("installing version " + version + " of the operator Helm chart")
	deployOperatorWithDefaultAutoOperationConfiguration(
		operatorNamespace,
		publishedChart,
		publishedChartUrl,
		version,
		nil, // no image overrides, use the images from the published Helm chart
		true,
		nil,
	)
	return version
}

func readLatestPublishedChartVersion(chart string, chartUrl string) string {
	return readHelmChartVersion(chart, chartUrl, 0)
}

func readPreviousPublishedChartVersion(chart string, chartUrl string) string {
	return readHelmChartVersion(chart, chartUrl, 1)
}

func readHelmChartVersion(chart string, chartUrl string, index int64) string {
	// "helm search repo" searches local repositories; and "helm search repo $chart --versions --output json" will
	// return process exit code 0 and simply output "[]" if the repository is not installed locally. We need to make
	// sure the dash0-operator repository has been installed locally.
	ensureDash0OperatorHelmRepoIsInstalledAndUpToDate(chart, chartUrl)
	output, err := run(exec.Command("helm", "search", "repo", chart, "--versions", "--output", "json"))
	Expect(err).ToNot(HaveOccurred())
	var results []helmSearchResult
	Expect(json.Unmarshal([]byte(output), &results)).To(
		Succeed(),
		"cannot parse helm search repo output for %s\n%s",
		chart,
		output,
	)
	Expect(len(results)).To(
		BeNumerically(">=", index+1),
		"expected at least %d published version(s) of %s to be available, but found only %d; full output of helm "+
			"repository search command: %s",
		index+1,
		chart,
		len(results),
		output,
	)

	// helm search repo returns versions sorted by semver descending; index 0 is the latest, index 1 is the previous.
	version := results[index].Version
	e2ePrint("found helm chart version %s.\n", version)
	Expect(version).ToNot(BeEmpty())
	Expect(version).To(MatchRegexp("\\d+\\.\\d+\\.\\d+"))
	return version
}

//nolint:unparam
func upgradeOperator(
	operatorNamespace string,
	operatorHelmChart string,
	operatorHelmChartUrl string,
	operatorHelmChartVersion string,
	images *Images,
	operatorConfigurationValues *startup.OperatorConfigurationValues,
	additionalHelmParameters map[string]string,
) error {
	return executeOperatorHelmChart(
		"upgrade",
		operatorNamespace,
		operatorHelmChart,
		operatorHelmChartUrl,
		operatorHelmChartVersion,
		images,
		operatorConfigurationValues,
		additionalHelmParameters,
	)
}

func executeOperatorHelmChart(
	helmCommand string,
	operatorNamespace string,
	operatorHelmChart string,
	operatorHelmChartUrl string,
	operatorHelmChartVersion string,
	images *Images,
	operatorConfigurationValues *startup.OperatorConfigurationValues,
	additionalHelmParameters map[string]string,
) error {
	ensureDash0OperatorHelmRepoIsInstalledAndUpToDate(operatorHelmChart, operatorHelmChartUrl)

	By(
		fmt.Sprintf(
			"running helm %s for the operator helm chart, deploying to namespace %s",
			helmCommand,
			operatorNamespace,
		))
	arguments := []string{
		helmCommand,
		"--wait",
		"--namespace",
		operatorNamespace,
	}
	if helmCommand == "install" {
		arguments = append(arguments, "--create-namespace")
	}
	arguments = append(arguments, "--set", "operator.developmentMode=true")
	if images != nil {
		arguments = addHelmParametersForImages(arguments, *images)
	}

	if operatorConfigurationValues != nil {
		arguments = setHelmParameter(arguments, "operator.dash0Export.enabled", "true")
		arguments = setIfNotEmpty(arguments, "operator.dash0Export.endpoint", operatorConfigurationValues.Endpoint)
		arguments = setIfNotEmpty(arguments, "operator.dash0Export.token", operatorConfigurationValues.Token)
		arguments = setIfNotEmpty(arguments, "operator.dash0Export.apiEndpoint", operatorConfigurationValues.ApiEndpoint)
		arguments = setIfNotEmpty(
			arguments,
			"operator.dash0Export.secretRef.name",
			operatorConfigurationValues.SecretRef.Name,
		)
		arguments = setIfNotEmpty(
			arguments,
			"operator.dash0Export.secretRef.key",
			operatorConfigurationValues.SecretRef.Key,
		)
		arguments = setHelmParameter(arguments, "operator.clusterName", e2eKubernetesContext)
		arguments = setHelmParameter(arguments, "operator.selfMonitoringEnabled",
			operatorConfigurationValues.SelfMonitoringEnabled)
		arguments = setHelmParameter(arguments, "operator.telemetryCollectionEnabled",
			operatorConfigurationValues.TelemetryCollectionEnabled)
		if operatorConfigurationValues.ProfilingEnabled {
			arguments = setHelmParameter(arguments, "operator.profilingEnabled", "true")
		}
	}

	if additionalHelmParameters != nil {
		arguments = setAdditionalHelmParameters(arguments, additionalHelmParameters)
	}
	arguments = append(arguments, operatorHelmReleaseName)
	arguments = append(arguments, operatorHelmChart)
	if operatorHelmChartVersion != "" {
		arguments = append(arguments, "--version", operatorHelmChartVersion)
	}

	output, err := run(exec.Command("helm", arguments...))
	if err != nil {
		return err
	}

	e2ePrint("output of helm %s:\n%s\n", helmCommand, output)

	if (operatorConfigurationValues != nil && operatorConfigurationValues.TelemetryCollectionEnabled) ||
		helmCommand == "upgrade" {
		// If an operatorConfigurationValues has been provided with telemetry collection enabled, collectors will be
		// deployed, and we should wait until they are ready. If this is a helm upgrade, the collectors should already
		// be running anyway.
		waitForCollectorToStart(operatorNamespace, operatorHelmChart)
	}

	return nil
}

func addHelmParametersForImages(arguments []string, images Images) []string {
	arguments = setImageRepository(arguments, "operator.image", images.operator.repository)
	arguments = setIfNotEmpty(arguments, "operator.image.tag", images.operator.tag)
	arguments = setIfNotEmpty(arguments, "operator.image.digest", images.operator.digest)
	arguments = setIfNotEmpty(arguments, "operator.image.pullPolicy", images.operator.pullPolicy)

	arguments = setImageRepository(arguments, "operator.instrumentationImage", images.instrumentation.repository)
	arguments = setIfNotEmpty(arguments, "operator.instrumentationImage.tag", images.instrumentation.tag)
	arguments = setIfNotEmpty(arguments, "operator.instrumentationImage.digest", images.instrumentation.digest)
	arguments = setIfNotEmpty(arguments, "operator.instrumentationImage.pullPolicy", images.instrumentation.pullPolicy)

	arguments = setImageRepository(arguments, "operator.collectorImage", images.collector.repository)
	arguments = setIfNotEmpty(arguments, "operator.collectorImage.tag", images.collector.tag)
	arguments = setIfNotEmpty(arguments, "operator.collectorImage.digest", images.collector.digest)
	arguments = setIfNotEmpty(arguments, "operator.collectorImage.pullPolicy", images.collector.pullPolicy)

	arguments = setImageRepository(arguments, "operator.configurationReloaderImage",
		images.configurationReloader.repository)
	arguments = setIfNotEmpty(arguments, "operator.configurationReloaderImage.tag", images.configurationReloader.tag)
	arguments = setIfNotEmpty(arguments, "operator.configurationReloaderImage.digest",
		images.configurationReloader.digest)
	arguments = setIfNotEmpty(arguments, "operator.configurationReloaderImage.pullPolicy",
		images.configurationReloader.pullPolicy)

	arguments = setImageRepository(arguments, "operator.filelogOffsetSyncImage",
		images.fileLogOffsetSync.repository)
	arguments = setIfNotEmpty(arguments, "operator.filelogOffsetSyncImage.tag", images.fileLogOffsetSync.tag)
	arguments = setIfNotEmpty(arguments, "operator.filelogOffsetSyncImage.digest",
		images.fileLogOffsetSync.digest)
	arguments = setIfNotEmpty(arguments, "operator.filelogOffsetSyncImage.pullPolicy",
		images.fileLogOffsetSync.pullPolicy)

	arguments = setImageRepository(arguments, "operator.filelogOffsetVolumeOwnershipImage",
		images.fileLogOffsetVolumeOwnership.repository)
	arguments = setIfNotEmpty(arguments, "operator.filelogOffsetVolumeOwnershipImage.tag",
		images.fileLogOffsetVolumeOwnership.tag)
	arguments = setIfNotEmpty(arguments, "operator.filelogOffsetVolumeOwnershipImage.digest",
		images.fileLogOffsetVolumeOwnership.digest)
	arguments = setIfNotEmpty(arguments, "operator.filelogOffsetVolumeOwnershipImage.pullPolicy",
		images.fileLogOffsetVolumeOwnership.pullPolicy)

	arguments = setImageRepository(arguments, "operator.targetAllocatorImage", images.targetAllocator.repository)
	arguments = setIfNotEmpty(arguments, "operator.targetAllocatorImage.tag", images.targetAllocator.tag)
	arguments = setIfNotEmpty(arguments, "operator.targetAllocatorImage.digest", images.targetAllocator.digest)
	arguments = setIfNotEmpty(arguments, "operator.targetAllocatorImage.pullPolicy", images.targetAllocator.pullPolicy)

	arguments = setImageRepository(arguments, "operator.signalControlCollectorImage",
		images.signalControlCollector.repository)
	arguments = setIfNotEmpty(arguments, "operator.signalControlCollectorImage.tag",
		images.signalControlCollector.tag)
	arguments = setIfNotEmpty(arguments, "operator.signalControlCollectorImage.digest",
		images.signalControlCollector.digest)
	arguments = setIfNotEmpty(arguments, "operator.signalControlCollectorImage.pullPolicy",
		images.signalControlCollector.pullPolicy)

	arguments = setImageRepository(arguments, "operator.edgeProxyImage", images.edgeProxy.repository)
	arguments = setIfNotEmpty(arguments, "operator.edgeProxyImage.tag", images.edgeProxy.tag)
	arguments = setIfNotEmpty(arguments, "operator.edgeProxyImage.digest", images.edgeProxy.digest)
	arguments = setIfNotEmpty(arguments, "operator.edgeProxyImage.pullPolicy", images.edgeProxy.pullPolicy)

	arguments = setImageRepository(arguments, "operator.agent0ConnectorImage", images.agent0Connector.repository)
	arguments = setIfNotEmpty(arguments, "operator.agent0ConnectorImage.tag", images.agent0Connector.tag)
	arguments = setIfNotEmpty(arguments, "operator.agent0ConnectorImage.digest", images.agent0Connector.digest)
	arguments = setIfNotEmpty(arguments, "operator.agent0ConnectorImage.pullPolicy", images.agent0Connector.pullPolicy)

	arguments = setImageRepository(arguments, "operator.syntheticsWorkerImage", images.syntheticsWorker.repository)
	arguments = setIfNotEmpty(arguments, "operator.syntheticsWorkerImage.tag", images.syntheticsWorker.tag)
	arguments = setIfNotEmpty(arguments, "operator.syntheticsWorkerImage.digest", images.syntheticsWorker.digest)
	arguments = setIfNotEmpty(arguments, "operator.syntheticsWorkerImage.pullPolicy", images.syntheticsWorker.pullPolicy)

	arguments = setImageRepository(arguments, "operator.debuginfoProxyImage", images.debuginfoProxy.repository)
	arguments = setIfNotEmpty(arguments, "operator.debuginfoProxyImage.tag", images.debuginfoProxy.tag)
	arguments = setIfNotEmpty(arguments, "operator.debuginfoProxyImage.digest", images.debuginfoProxy.digest)
	arguments = setIfNotEmpty(arguments, "operator.debuginfoProxyImage.pullPolicy", images.debuginfoProxy.pullPolicy)

	return arguments
}

// setImageRepository sets the Helm repository to a full image path and clears the per-image registry so the chart does
// not prepend its default ghcr.io. Old chart versions ignore the unknown registry value.
func setImageRepository(arguments []string, imageValuePrefix string, repository string) []string {
	if repository == "" {
		return arguments
	}
	arguments = setHelmParameter(arguments, imageValuePrefix+".registry", "")
	return setHelmParameter(arguments, imageValuePrefix+".repository", repository)
}

func setAdditionalHelmParameters(arguments []string, additionalHelmParameters map[string]string) []string {
	for key, value := range additionalHelmParameters {
		arguments = setHelmParameter(arguments, key, value)
	}
	return arguments
}

func setIfNotEmpty(arguments []string, key string, value string) []string {
	if value != "" {
		return setHelmParameter(arguments, key, value)
	}
	return arguments
}

func setHelmParameter(arguments []string, key string, value interface{}) []string {
	arguments = append(arguments, "--set")
	arguments = append(arguments, fmt.Sprintf("%s=%v", key, value))
	return arguments
}

func ensureDash0OperatorHelmRepoIsInstalledAndUpToDate(
	chart string,
	chartUrl string,
) {
	isLocal := isLocalHelmChart(chart)
	if isLocal && chartUrl == "" {
		// local Helm chart sources, no further action required
		return
	} else if isLocal {
		Fail("Invalid test setup: When setting a URL for the Helm chart (OPERATOR_HELM_CHART_URL), you also need to " +
			"provide a custom name (OPERATOR_HELM_CHART).")
	} else if chartUrl == "" {
		Fail("Invalid test setup: When setting a non-standard name for the operator Helm chart " +
			"(OPERATOR_HELM_CHART), you also need to provide a URL from where to install it (OPERATOR_HELM_CHART_URL).")
	} else if !strings.Contains(chart, "/") {
		Fail("Invalid test setup: When using a Helm chart URL (OPERATOR_HELM_CHART_URL), the provided Helm chart " +
			"name (OPERATOR_HELM_CHART) needs to have the format ${repository}/${chart_name}.")
	}

	repositoryName := chart[:strings.LastIndex(chart, "/")]
	By(fmt.Sprintf("checking whether the operator Helm chart repo %s (%s) has been installed",
		repositoryName, chartUrl))
	repoList, err := run(exec.Command("helm", "repo", "list"))
	Expect(err).To(Or(Not(HaveOccurred()), MatchError(ContainSubstring("no repositories to show"))))
	if !regexp.MustCompile(
		fmt.Sprintf("%s\\s+%s", repositoryName, chartUrl)).MatchString(repoList) {
		e2ePrint(
			"The helm repo %s (%s) has not been found, adding it now.\n",
			repositoryName,
			chartUrl,
		)
		Expect(runAndIgnoreOutput(
			exec.Command(
				"helm",
				"repo",
				"add",
				repositoryName,
				chartUrl,
				"--force-update",
			))).To(Succeed())
		Expect(runAndIgnoreOutput(exec.Command("helm", "repo", "update"))).To(Succeed())
	} else {
		e2ePrint(
			"The helm repo %s (%s) is already installed, updating it now.\n",
			repositoryName,
			chartUrl,
		)
		Expect(runAndIgnoreOutput(
			exec.Command(
				"helm",
				"repo",
				"update",
			))).To(Succeed())
	}
}

// leakedSecretLogFileCounter makes the artifact file names written on a detected leak unique across deployments.
var leakedSecretLogFileCounter int

// getOperatorManagerLogsIfDeployed returns the operator manager's logs, or "" when it is not deployed (some teardown
// paths run after it has been removed) or its logs cannot be retrieved.
func getOperatorManagerLogsIfDeployed() string {
	deployment, err := run(exec.Command(
		"kubectl",
		"-n",
		operatorNamespace,
		"get",
		"deployment",
		"dash0-operator-controller",
		"--ignore-not-found",
		"--output=name",
	))
	if err != nil || strings.TrimSpace(deployment) == "" {
		return ""
	}
	logs, err := getOperatorManagerLogs()
	if err != nil {
		return ""
	}
	return logs
}

// findLeakedSecretLogLines returns each log line containing a configured secret, with the secret masked. The masked
// line (its message and field key) identifies the offending call site without re-printing the secret.
func findLeakedSecretLogLines(logs string) []string {
	var offendingLines []string
	for _, line := range strings.Split(logs, "\n") {
		masked := line
		containsSecret := false
		for _, secret := range secretsThatMustNeverAppearInLogs {
			if secret != "" && strings.Contains(masked, secret) {
				containsSecret = true
				masked = strings.ReplaceAll(masked, secret, "<redacted>")
			}
		}
		if containsSecret {
			// Truncate very long lines (e.g. patch dumps) but keep the identifying prefix (timestamp, level, message).
			if len(masked) > 1500 {
				masked = masked[:1500] + "…(truncated)"
			}
			offendingLines = append(offendingLines, masked)
		}
	}
	return offendingLines
}

func undeployOperator(operatorNamespace string) {
	// Capture logs before teardown but assert only after uninstalling below, so a detected leak never aborts teardown
	// and leaves the release installed. undeployOperator is the teardown funnel for every deployment, covering all paths.
	operatorManagerLogs := getOperatorManagerLogsIfDeployed()
	leakedSecretLogLines := findLeakedSecretLogLines(operatorManagerLogs)

	By("undeploying the operator")
	Expect(
		runAndIgnoreOutput(
			exec.Command(
				"helm",
				"uninstall",
				"--namespace",
				operatorNamespace,
				"--ignore-not-found",
				operatorHelmReleaseName,
			))).To(Succeed())

	// We need to delete the operator namespace and wait until the namespace is really gone, otherwise the next test
	// case/suite that tries to create the operator will run into issues when trying to recreate the namespace which is
	// still in the process of being deleted.
	Expect(
		runAndIgnoreOutput(
			exec.Command(
				"kubectl",
				"delete",
				"ns",
				"--ignore-not-found",
				operatorNamespace,
			))).To(Succeed())

	verifyDash0OperatorReleaseIsNotInstalled(Default, operatorNamespace)

	if len(leakedSecretLogLines) > 0 {
		// The operator is already torn down, so the standard on-failure collection can no longer capture its logs;
		// persist them as a CI artifact (their only secret is the dummy e2e token).
		writeToFile(
			[]byte(operatorManagerLogs),
			collectedLogsBaseDir,
			fmt.Sprintf("leaked-secret-operator-manager-logs-%d.log", leakedSecretLogFileCounter),
		)
		leakedSecretLogFileCounter++
	}

	Expect(leakedSecretLogLines).To(
		BeEmpty(),
		"the operator manager logged plaintext secret(s); each of the following lines (secret masked here) must be "+
			"redacted at its source:\n%s",
		strings.Join(leakedSecretLogLines, "\n"),
	)
}

func verifyDash0OperatorReleaseIsNotInstalled(g Gomega, operatorNamespace string) {
	g.Expect(runAndIgnoreOutput(exec.Command(
		"kubectl",
		"wait",
		"--for=delete",
		fmt.Sprintf("namespace/%s", operatorNamespace),
		"--timeout=60s",
	))).To(Succeed())
}

// verifyOperatorManagerPodMemoryUsageIsReasonable checks the working set of the operator manager pod and the live heap
// of the operator manager. The working set includes garbage that has not been collected yet and varies with the timing
// of the GC, hence its generous threshold. The live heap only counts what survived the last GC, so real memory growth
// fails its tight threshold.
func verifyOperatorManagerPodMemoryUsageIsReasonable() {
	var memoryUsage int64
	Eventually(func(g Gomega) {
		memoryUsage = readOperatorManagerMemoryUsage(g)
	}, 60*time.Second, 1*time.Second).Should(Succeed())
	e2ePrint("operator manager pod memory usage: %d\n", memoryUsage)

	var metrics string
	var liveHeapBytes float64
	Eventually(func(g Gomega) {
		By("getting operator manager metrics")
		var err error
		metrics, err = readOperatorManagerMetrics()
		g.Expect(err).NotTo(HaveOccurred(), "could not read the operator manager metrics")
		liveHeapBytes = parseOperatorManagerLiveHeapBytes(g, metrics)
	}, 60*time.Second, 1*time.Second).Should(Succeed())
	printOperatorManagerHeapMetrics(metrics)

	Expect(memoryUsage).Should(
		BeNumerically("<=", int64(160_000_000)),
		"The operator manager pod is using more memory than expected. Check for a potential memory leak.",
	)
	Expect(liveHeapBytes).Should(
		BeNumerically("<=", float64(40_000_000)),
		"The live heap of the operator manager is larger than expected. Check for a potential memory leak.",
	)
}

func parseOperatorManagerLiveHeapBytes(g Gomega, metrics string) float64 {
	for line := range strings.SplitSeq(metrics, "\n") {
		if sample, ok := strings.CutPrefix(line, operatorManagerLiveHeapMetricName+" "); ok {
			fields := strings.Fields(sample)
			g.Expect(fields).NotTo(BeEmpty(), "the operator manager metrics line has no value: %s", line)
			liveHeapBytes, err := strconv.ParseFloat(fields[0], 64)
			g.Expect(err).NotTo(HaveOccurred(), "cannot parse the operator manager metrics line: %s", line)
			return liveHeapBytes
		}
	}
	g.Expect(false).To(BeTrue(), "the operator manager metrics contain no %s\n", operatorManagerLiveHeapMetricName)
	return -1
}

func readOperatorManagerMemoryUsage(g Gomega) int64 {
	By("getting operator manager memory usage")
	metricsOutput, err := run(exec.Command(
		"kubectl",
		"get",
		"--namespace",
		operatorNamespace,
		"pods.metrics.k8s.io",
		"--selector", "app.kubernetes.io/name=dash0-operator",
		"--selector", "app.kubernetes.io/component=controller",
		"--output",
		"json",
	))
	g.Expect(err).NotTo(HaveOccurred())
	var metrics map[string]interface{}
	g.Expect(
		json.Unmarshal([]byte(metricsOutput), &metrics)).To(
		Succeed(),
		"cannot parse metrics output\n%s",
		metricsOutput,
	)
	g.Expect(metrics).To(HaveKey("items"), "unexpected metrics output (no items)\n%s", metricsOutput)
	itemsRaw := metrics["items"]
	items, ok := itemsRaw.([]interface{})
	g.Expect(ok).To(BeTrue(), "unexpected metrics output (items is not an array)\n%s", metricsOutput)
	g.Expect(items).To(HaveLen(1), "unexpected metrics output (zero items or more than one item)\n%s", metricsOutput)

	itemRaw := items[0]
	item, ok := itemRaw.(map[string]interface{})
	g.Expect(ok).To(BeTrue(), "unexpected metrics output (items[0] is not a map)\n%s", metricsOutput)
	g.Expect(item).To(
		HaveKey("containers"), "unexpected metrics output (items[0] has no containers)\n%s", metricsOutput)
	containersRaw := item["containers"]
	containers, ok := containersRaw.([]interface{})
	g.Expect(ok).To(BeTrue(), "unexpected metrics output (items[0].containers is not an array)\n%s", metricsOutput)
	for i, containerRaw := range containers {
		container, ok := containerRaw.(map[string]interface{})
		g.Expect(ok).To(BeTrue(),
			"unexpected metrics output (items[0].containers[%d] is not a map)\n%s", i, metricsOutput)
		g.Expect(container).To(
			HaveKey("name"),
			"unexpected metrics output (items[0].containers[%d] has no name)\n%s", i, metricsOutput)
		if container["name"] == "manager" {
			g.Expect(container).To(
				HaveKey("usage"),
				"unexpected metrics output (items[0].containers[%d] has no usage)\n%s", i, metricsOutput)
			usage, ok := container["usage"].(map[string]interface{})
			g.Expect(ok).To(BeTrue(),
				"unexpected metrics output (items[0].containers[%d].usage is not a map)\n%s", i, metricsOutput)
			g.Expect(usage).To(
				HaveKey("memory"),
				"unexpected metrics output (items[0].containers[%d].usage has no memory)\n%s", i, metricsOutput)
			memoryUsageStr, ok := usage["memory"].(string)
			g.Expect(ok).To(
				BeTrue(),
				"unexpected metrics output (items[0].containers[%d].usage.memory is not a string)\n%s",
				i,
				metricsOutput,
			)
			memoryUsage, err := resource.ParseQuantity(memoryUsageStr)
			g.Expect(err).To(
				Succeed(),
				"unexpected metrics output (cannot parse operator manager pod memory usage: \"%s\")\n%s",
				memoryUsageStr,
				metricsOutput,
			)
			return memoryUsage.Value()
		}
	}
	g.Expect(false).To(BeTrue(), "could not read the operator manager pod's memory usage\n")
	return -1
}

// printOperatorManagerHeapMetrics prints the Go heap metrics of the operator manager for analysis.
func printOperatorManagerHeapMetrics(metrics string) {
	for line := range strings.SplitSeq(metrics, "\n") {
		for _, name := range operatorManagerHeapMetricNames {
			if strings.HasPrefix(line, name+" ") {
				e2ePrint("operator manager %s\n", line)
			}
		}
	}
}

// readOperatorManagerMetrics reads the metrics endpoint of the operator manager via kubectl port-forward, since the
// endpoint only listens on 127.0.0.1.
func readOperatorManagerMetrics() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	portForward := exec.CommandContext(
		ctx,
		"kubectl",
		"port-forward",
		"--namespace",
		operatorNamespace,
		fmt.Sprintf("deployment/%s", operatorManagerDeploymentName),
		fmt.Sprintf(":%d", operatorManagerMetricsPort),
	)
	stdout, err := portForward.StdoutPipe()
	if err != nil {
		return "", err
	}
	var stderr bytes.Buffer
	portForward.Stderr = &stderr
	if err = portForward.Start(); err != nil {
		return "", err
	}
	stopPortForward := sync.OnceFunc(func() {
		cancel()
		_ = portForward.Wait()
	})
	defer stopPortForward()

	var localPort string
	scanner := bufio.NewScanner(stdout)
	for localPort == "" && scanner.Scan() {
		if match := portForwardLocalPortRegex.FindStringSubmatch(scanner.Text()); match != nil {
			localPort = match[1]
		}
	}
	if localPort == "" {
		err = errors.New("kubectl port-forward did not report a local port")
		if scanErr := scanner.Err(); scanErr != nil {
			err = fmt.Errorf("%w: %w", err, scanErr)
		}
	} else {
		var metrics string
		if metrics, err = fetchMetrics(ctx, localPort); err == nil {
			return metrics, nil
		}
	}
	// stderr must only be read after the process has terminated.
	stopPortForward()
	return "", fmt.Errorf("%w, kubectl port-forward stderr: %s", err, stderr.String())
}

func fetchMetrics(ctx context.Context, localPort string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%s/metrics", localPort), nil)
	if err != nil {
		return "", err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = res.Body.Close()
	}()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected status %d from the metrics endpoint, body: %s", res.StatusCode, string(body))
	}
	return string(body), nil
}

func failOnPodCrashOrOOMKill(cleanupSteps *neccessaryCleanupSteps) chan bool {
	ticker := time.NewTicker(100 * time.Millisecond)
	stop := make(chan bool, 1)
	e2ePrint("Starting pod crash/oom kill detection.\n")
	go func() {
		defer GinkgoRecover()
		for {
			select {
			case <-ticker.C:
				verifyNoPodCrashOrOOMKill()
			case <-stop:
				e2ePrint("Stopping pod crash/oom kill detection.\n")
				ticker.Stop()
				return
			}
		}
	}()
	cleanupSteps.stopOOMDetection = true
	return stop
}

func verifyNoPodCrashOrOOMKill() {
	output, err := run(exec.Command(
		"kubectl",
		"--namespace",
		operatorNamespace,
		"get",
		"pods",
	), false)
	Expect(err).ToNot(HaveOccurred())
	if strings.Contains(output, "OOMKilled") {
		Fail("A pod has been OOMKilled:\n" + output)
	}
	lines := getNonEmptyLines(output)
	for _, line := range lines {
		if strings.Contains(line, "CrashLoopBackOff") {
			podName := strings.Split(line, " ")[0]
			// The collector pods are deliberately restarted when a config change occurs, sometimes they show the status
			// CrashLoopBackOff for a short time due to that. We need to find a better way to detect actual collector
			// crashes, for example by inspecting the last exit code. If it is 0 (shut down gracefully after a SIGTERM),
			// it is probably fine, for other exit codes we still might want to fail the test suite.
			if !strings.Contains(podName, "collector") {
				Fail("Pod %s is in CrashLoopBackOff:\n" + output)
			}
		}
	}
}
