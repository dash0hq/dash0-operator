// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	"github.com/dash0hq/dash0-operator/internal/startup"
	"github.com/dash0hq/dash0-operator/internal/syntheticsworker/swresources"
	"github.com/dash0hq/dash0-operator/internal/util"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegaformat "github.com/onsi/gomega/format"

	"github.com/dash0hq/dash0-operator/test/e2e/pkg/shared"
	testUtil "github.com/dash0hq/dash0-operator/test/util"
)

const (
	dotEnvFile          = "test-resources/.env"
	rootCaConfigMapName = "kube-root-ca.crt"

	// The config map the agent0-connector custom cluster role test reads to verify that the connector redacts the
	// credentials it finds in the content of a config map. Its content has the shape of an operator-rendered collector
	// configuration, where the export header value is the credential.
	credentialConfigMapName         = "agent0-connector-e2e-credentials"
	configMapCredentialValue        = "e2e-config-map-credential"
	configMapWithCredentialManifest = `apiVersion: v1
kind: ConfigMap
metadata:
  name: ` + credentialConfigMapName + `
  namespace: default
data:
  config.yaml: |
    exporters:
      otlp/example:
        endpoint: example.com:4317
        headers:
          Authorization: Bearer ` + configMapCredentialValue + `
`
)

var (
	stopPodCrashOrOOMKillDetection chan bool

	cleanupSteps = neccessaryCleanupSteps{}
)

var _ = Describe("Dash0 Operator", Ordered, ContinueOnFailure, func() {

	BeforeAll(func() {
		By("running BeforeAll hook of test suite root")
		// Do not truncate string diff output.
		gomegaformat.MaxLength = 0

		// make sure the working dir for shell commands is the root of the repository
		projectDir, err := getProjectDir()
		Expect(err).ToNot(HaveOccurred())
		e2ePrint("chdir: %s\n", projectDir)
		Expect(os.Chdir(projectDir)).To(Succeed())

		if _, err := os.Stat(dotEnvFile); err == nil {
			Expect(godotenv.Load(dotEnvFile)).To(Succeed())
		} else {
			e2ePrint("%s not found, assuming required environment variables are set via other means\n", dotEnvFile)
		}

		if logsDir := os.Getenv("E2E_LOGS_DIR"); logsDir != "" {
			collectedLogsBaseDir = logsDir
		}
		createDirAndDeleteOldCollectedLogs()

		e2eKubernetesContext = os.Getenv("E2E_KUBECTX")
		verboseHttp = strings.ToLower(os.Getenv("E2E_VERBOSE_HTTP")) == "true"
		if e2eKubernetesContext == "" {
			Fail(
				fmt.Sprintf(
					"The mandatory environment variable E2E_KUBECTX is not set, add it to %s or set it explicitly.",
					dotEnvFile,
				))
		}
		kubeContextHasBeenChanged, originalKubeContext = setKubernetesContext(e2eKubernetesContext)
		readKubernetesServerVersion()

		// Cleans up the test namespace, otlp sink and the operator. Usually this is cleaned up in AfterAll/AfterEach
		// steps, but for cases where we want to troubleshoot failing e2e tests and have disabled cleanup in After steps
		// we clean up here at the beginning as well.
		cleanupAll()

		ensureNginxIngressControllerIsInstalled(&cleanupSteps)
		ensureMetricsServerIsInstalled(&cleanupSteps)

		setAutoMonitoringOptOutLabelForStandardNamespaces(&cleanupSteps)

		recreateNamespaceWithLabel(applicationUnderTestNamespace, map[string]string{"dash0.com/enable": "\"false\""})
		cleanupSteps.removeTestApplicationNamespace = true

		determineOperatorHelmChart()
		determineContainerImages()
		determineTestAppImages()
		determineDash0ApiMockImage()
		determineDecisionMakerMockImage()
		determineControlPlaneMockImage()
		determineOutboundConnectorMockImage()
		determineTelemetryMatcherImage()
		determineUrls()

		deployOtlpSink(&cleanupSteps)
		deployThirdPartyCrds(&cleanupSteps)
		deployPrometheusCrds(&cleanupSteps)

		stopPodCrashOrOOMKillDetection = failOnPodCrashOrOOMKill(&cleanupSteps)

		// If BeforeAll does not complete successfully, we will not have deployed any test applications. Once BeforeAll
		// has finished we do not keep track of test applications in detail, but just assume that a test might have
		// deployed some of them, so we make sure to remove all of them in the AfterEach cleanup hook.
		cleanupSteps.removeTestApplications = true
		By("finished BeforeAll hook of test suite root")
	})

	AfterAll(func() {
		By("running AfterAll hook of test suite root")
		if cleanupSteps.stopOOMDetection {
			stopPodCrashOrOOMKillDetection <- true
		}
		uninstallOtlpSink(&cleanupSteps)
		removeAutoMonitoringOptOutLabelFromStandardNamespaces(&cleanupSteps)
		undeployNginxIngressController(&cleanupSteps)

		if cleanupSteps.removeTestApplicationNamespace {
			By("removing namespace for application under test")
			_ = runAndIgnoreOutput(exec.Command("kubectl", "delete", "ns", applicationUnderTestNamespace))
		}
		uninstallMetricsServerIfApplicable(&cleanupSteps)

		removeThirdPartyCrds(&cleanupSteps)
		removePrometheusCrds(&cleanupSteps)

		if kubeContextHasBeenChanged {
			revertKubernetesContext(originalKubeContext)
		}
		By("finished AfterAll hook of test suite root")
	})

	JustAfterEach(func() {
		currentSpecReport := CurrentSpecReport()
		if currentSpecReport.Failed() {
			collectPodInfoAndLogs(currentSpecReport)
		}
	})

	AfterEach(func() {
		if !cleanupSteps.removeTestApplications {
			return
		}
		By("running AfterEach hook of test suite root")
		removeAllTestApplications(applicationUnderTestNamespace)
	})

	// MAINTENANCE NOTE: The test suites (`Describe`) are not necessarily grouped by topics, but they are grouped by the
	// setup they require. I.e. all tests that work with a pre-existing operator deployment with the same standard
	// configuration are grouped together etc. This helps with the test execution speed.
	// Specs without a shard label (e2eShard1Label etc.) on any of their containers run in the third shard in CI (see
	// test-resources/bin/e2e-shards.sh), so a large new top-level container should get a label that keeps the shards
	// balanced.

	Context("with an existing operator deployment and operation configuration resource", Label(e2eShard1Label), func() {
		var operatorStartupTimeLowerBound time.Time
		BeforeAll(func() {
			operatorStartupTimeLowerBound = time.Now()
			By("deploying the Dash0 operator")
			deployOperatorWithDefaultAutoOperationConfiguration(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				true,
				map[string]string{
					"operator.iac.periodicRetry.interval": iacPeriodicRetryInterval.String(),
				},
			)
		})

		AfterAll(func() {
			undeployOperator(operatorNamespace)
		})

		Context("with a deployed Dash0 monitoring resource", func() {
			BeforeAll(func() {
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)
			})

			AfterAll(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
			})

			Describe("webhook", func() {
				DescribeTable(
					"when instrumenting new workloads",
					func(workloadType workloadType, runtime runtimeType) {
						testId := generateNewTestId(runtime, workloadType)
						By(fmt.Sprintf("installing the %s %s", runtime.runtimeTypeLabel, workloadType.workloadTypeString))
						Expect(installTestAppWorkload(
							runtime,
							workloadType,
							applicationUnderTestNamespace,
							testId,
							nil,
							nil)).To(Succeed())
						By(fmt.Sprintf("verifying that the %s %s has been instrumented by the webhook",
							runtime.runtimeTypeLabel, workloadType.workloadTypeString))
						verifyThatWorkloadHasBeenInstrumented(
							applicationUnderTestNamespace,
							runtime,
							workloadType,
							testId,
							images,
							"webhook",
						)
					},
					Entry("should instrument new Node.js daemon sets", workloadTypeDaemonSet, runtimeTypeNodeJs),
					Entry("should instrument new JVM daemon sets", workloadTypeDaemonSet, runtimeTypeJvm),
					Entry("should instrument new .NET daemon sets", workloadTypeDaemonSet, runtimeTypeDotnet),
					Entry("should instrument new Node.js deployments", workloadTypeDeployment, runtimeTypeNodeJs),
					Entry("should instrument new JVM deployments", workloadTypeDeployment, runtimeTypeJvm),
					Entry("should instrument new .NET deployments", workloadTypeDeployment, runtimeTypeDotnet),
					Entry("should instrument new .NET 6 deployments", workloadTypeDeployment, runtimeTypeDotnet6),
					Entry("should instrument new .NET 8 deployments", workloadTypeDeployment, runtimeTypeDotnet8),
					Entry("should instrument new Python deployments", workloadTypeDeployment, runtimeTypePython),
					Entry("should instrument new Ruby deployments", workloadTypeDeployment, runtimeTypeRuby),
					Entry("should instrument new Node.js jobs", workloadTypeJob, runtimeTypeNodeJs),
					Entry("should instrument new Node.js pods", workloadTypePod, runtimeTypeNodeJs),
					Entry("should instrument new JVM pods", workloadTypePod, runtimeTypeJvm),
					Entry("should instrument new .NET pods", workloadTypePod, runtimeTypeDotnet),
					Entry("should instrument new Node.js replica sets", workloadTypeReplicaSet, runtimeTypeNodeJs),
					Entry("should instrument new JVM replica sets", workloadTypeReplicaSet, runtimeTypeJvm),
					Entry("should instrument new .NET replica sets", workloadTypeReplicaSet, runtimeTypeDotnet),
					Entry("should instrument new Node.js stateful sets", workloadTypeStatefulSet, runtimeTypeNodeJs),
					Entry("should instrument new JVM stateful sets", workloadTypeStatefulSet, runtimeTypeJvm),
					Entry("should instrument new .NET stateful sets", workloadTypeStatefulSet, runtimeTypeDotnet),
					Entry("should instrument new Node.js cron jobs", workloadTypeCronjob, runtimeTypeNodeJs),
				)

				It("should revert an instrumented workload when the opt-out label is added after the fact", func() {
					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)
					By("installing the Node.js deployment")
					Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
					By("verifying that the Node.js deployment has been instrumented by the webhook")
					verifyThatWorkloadHasBeenInstrumented(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						testId,
						images,
						"webhook",
					)

					By("adding the opt-out label to the deployment")
					Expect(addOptOutLabel(
						applicationUnderTestNamespace,
						"deployment",
						"dash0-operator-nodejs-20-express-test-deployment",
					)).To(Succeed())

					verifyThatInstrumentationHasBeenRevertedAfterAddingOptOutLabel(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						testId,
						"webhook",
					)
				})

				It("should instrument a workload when the opt-out label is removed from it", func() {
					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDaemonSet)
					By("installing the Node.js daemon set with dash0.com/enable=false")
					Expect(installNodeJsDaemonSetWithOptOutLabel(applicationUnderTestNamespace)).To(Succeed())
					By("verifying that the Node.js daemon set has not been instrumented by the webhook")
					Consistently(func(g Gomega) {
						verifyNoDash0LabelsOrOnlyOptOut(
							g,
							applicationUnderTestNamespace,
							runtimeTypeNodeJs,
							workloadTypeDaemonSet,
							true,
						)
					}, 10*time.Second, pollingInterval).Should(Succeed())

					By("removing the opt-out label from the daemon set")
					Expect(removeOptOutLabel(
						applicationUnderTestNamespace,
						"daemonset",
						"dash0-operator-nodejs-20-express-test-daemonset",
					)).To(Succeed())

					By("verifying that the Node.js daemon set has been instrumented by the webhook")
					verifyThatWorkloadHasBeenInstrumented(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeDaemonSet,
						testId,
						images,
						"webhook",
					)
				})

				It("should revert/repair invalid workload changes", func() {
					By("installing the Node.js deployment")
					Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())

					// Verify that it is stil possible to make changes to the workload that would (as a side effect)
					// make the workload invalid in combination with our workload modifications. This ensures that we
					// are not blocking legitimate modifications accidentally.
					By("attempt to remove the dash0-instrumentation volume")
					jsonPatch := `
[{
  "op": "replace",
  "path": "/spec/template/spec/volumes",
  "value": null
}]
`
					Expect(
						runAndIgnoreOutput(
							exec.Command(
								"kubectl",
								"patch",
								"--namespace",
								applicationUnderTestNamespace,
								workloadTypeDeployment.workloadTypeString,
								workloadName(runtimeTypeNodeJs, workloadTypeDeployment),
								"--type=json",
								"-p",
								jsonPatch,
							))).To(Succeed())

					// Verify the dash0-instrumentation volume is actually still there, that is, that the webhook brings
					// the workload back into a valid state by applying the (otherwise idempotent) workload
					// modifications again.
					volumeName, err := run(
						exec.Command(
							"kubectl",
							"get",
							"--namespace",
							applicationUnderTestNamespace,
							workloadTypeDeployment.workloadTypeString,
							workloadName(runtimeTypeNodeJs, workloadTypeDeployment),
							"-o=jsonpath='{.spec.template.spec.volumes[0].name}'",
						))
					Expect(err).ToNot(HaveOccurred())
					Expect(volumeName).To(Equal("'dash0-instrumentation'"))
				})
			})

			Describe("self-monitoring log collection", func() {
				It("has operator manager logs", func() {
					By("checking for the log record from the operator manager start")
					Eventually(func(g Gomega) {
						verifyAtLeastOneSelfMonitoringLogRecord(
							g,
							shared.LogResourceMatcherSelfMonitoringLogsOperatorManager,
							"",
							operatorStartupTimeLowerBound,
							"operator manager configuration:",
							"",
						)
					}, 15*time.Second, pollingInterval).Should(Succeed())
				})

				It("has collector logs", func() {
					By("checking for a log record from the collector")
					Eventually(func(g Gomega) {
						verifyAtLeastOneSelfMonitoringLogRecord(
							g,
							shared.LogResourceMatcherSelfMonitoringLogsCollector,
							"",
							operatorStartupTimeLowerBound,
							collectorReadyLogMessage,
							"",
						)
					}, 45*time.Second, pollingInterval).Should(Succeed())
				})

			})

			Describe("log collection", func() {
				It("toggles OTEL_LOGS_EXPORTER=none with the log collection setting", func() {
					Expect(installTestAppWorkload(
						runtimeTypeJvm,
						workloadTypeDeployment,
						applicationUnderTestNamespace,
						"",
						nil,
						nil,
					)).To(Succeed())

					By("verifying that the JVM deployment has been instrumented by the controller")
					Eventually(func(g Gomega) {
						verifyLabels(
							g,
							applicationUnderTestNamespace,
							runtimeTypeJvm,
							workloadTypeDeployment,
							true,
							images,
							"webhook",
						)
					}).Should(Succeed())

					noneValue := "none"
					By("verifying that OTEL_LOGS_EXPORTER=none has been added to the instrumented workload")
					Eventually(func(g Gomega) {
						verifyPodEnvVar(
							g,
							applicationUnderTestNamespace,
							runtimeTypeJvm,
							workloadTypeDeployment,
							"app",
							"OTEL_LOGS_EXPORTER",
							&noneValue,
						)
					}, 30*time.Second, pollingInterval).Should(Succeed())

					By("disabling log collection for the namespace")
					updateLogCollectionEnabledOfDash0MonitoringResource(applicationUnderTestNamespace, false)

					By("verifying that OTEL_LOGS_EXPORTER has been removed from the re-instrumented workload")
					Eventually(func(g Gomega) {
						verifyPodEnvVar(
							g,
							applicationUnderTestNamespace,
							runtimeTypeJvm,
							workloadTypeDeployment,
							"app",
							"OTEL_LOGS_EXPORTER",
							nil,
						)
					}, 60*time.Second, pollingInterval).Should(Succeed())

					By("re-enabling log collection for the namespace")
					updateLogCollectionEnabledOfDash0MonitoringResource(applicationUnderTestNamespace, true)

					By("verifying that OTEL_LOGS_EXPORTER=none is added back")
					Eventually(func(g Gomega) {
						verifyPodEnvVar(
							g,
							applicationUnderTestNamespace,
							runtimeTypeJvm,
							workloadTypeDeployment,
							"app",
							"OTEL_LOGS_EXPORTER",
							&noneValue,
						)
					}, 60*time.Second, pollingInterval).Should(Succeed())
				})

				It("collects pod logs, but does not collect the same logs twice when the collector pod is restarted", func() {
					Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())

					By("verifying that the Node.js deployment has been instrumented by the controller")
					Eventually(func(g Gomega) {
						verifyLabels(
							g,
							applicationUnderTestNamespace,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							true,
							images,
							"webhook",
						)
					}).Should(Succeed())

					By("waiting for the application under test to become ready")
					Eventually(func(g Gomega) {
						sendReadyProbe(g, runtimeTypeNodeJs, workloadTypeDeployment)
					}, 30*time.Second, 300*time.Millisecond).Should(Succeed())

					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)
					timestampLowerBound := time.Now()
					expectedLogMessagePart := fmt.Sprintf("processing request %s", testId)
					By(
						fmt.Sprintf(
							"waiting for a log message with body \"%s\" to appear after min timestamp %v",
							expectedLogMessagePart,
							timestampLowerBound,
						))
					// Repeatedly send a request that will trigger writing a log message, then verify that the log
					// record has been collected.
					Eventually(func(g Gomega) {
						verifyWorkloadLogRecords(
							g,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							testEndpoint,
							fmt.Sprintf("id=%s", testId),
							timestampLowerBound,
							"",
							expectedLogMessagePart,
						)
					}, 30*time.Second, 300*time.Millisecond).Should(Succeed())

					// The preceding steps verify that log collection works in general. The rest of the test verifies
					// that log records are not duplicated when the collector pod is restarted. This could be a separate
					// test case, but it requires the same setup and initial steps, so we might as well verify it in
					// this test case.
					logRecordUniquenessTestId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)
					timestampLowerBound = time.Now()
					sendRequest(
						Default,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						testEndpoint,
						fmt.Sprintf("id=%s", logRecordUniquenessTestId),
					)

					expectedLogMessagePart = fmt.Sprintf("processing request %s", logRecordUniquenessTestId)
					By(
						fmt.Sprintf(
							"waiting for a log message with body \"%s\" to appear after min timestamp %v",
							expectedLogMessagePart,
							timestampLowerBound,
						))
					Eventually(func(g Gomega) {
						verifyExactlyOneWorkloadLogRecord(
							g,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							timestampLowerBound,
							"",
							expectedLogMessagePart,
						)
					}, 30*time.Second, pollingInterval).Should(Succeed())

					By("churning collector pods")
					Expect(
						runAndIgnoreOutput(
							exec.Command(
								"kubectl",
								"--namespace",
								operatorNamespace,
								"delete",
								"pods",
								"-l",
								"app.kubernetes.io/component=agent-collector",
							))).To(Succeed())

					waitForCollectorToStart(operatorNamespace, operatorHelmChart)

					By("verifying that the previous log message is not reported again (checking for 30 seconds)")
					Consistently(func(g Gomega) {
						verifyExactlyOneWorkloadLogRecord(
							g,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							timestampLowerBound,
							"",
							expectedLogMessagePart,
						)
					}, 30*time.Second, pollingInterval).Should(Succeed())
				})
			})

			Describe("collector shutdown", func() {
				It("shuts down the collectors gracefully when their pods are stopped", func() {
					for _, collectorNameQualified := range []string{
						collectorDaemonSetNameQualified,
						collectorDeploymentNameQualified,
					} {
						By(fmt.Sprintf("deleting a pod of %s", collectorNameQualified))
						terminatedState := deleteCollectorPodAndGetCollectorContainerTerminatedState(collectorNameQualified)
						Expect(terminatedState).ToNot(BeNil(),
							"the pod of %s was removed without reporting a terminated state for the collector container",
							collectorNameQualified)
						// An unhandled SIGTERM results in exit code 143 (128 + 15).
						Expect(terminatedState.ExitCode).To(BeZero(),
							"the collector container of %s terminated with exit code %d (%s) instead of shutting down "+
								"gracefully",
							collectorNameQualified, terminatedState.ExitCode, terminatedState.Reason)
					}
					waitForCollectorToStart(operatorNamespace, operatorHelmChart)
				})
			})

			Describe("event collection", func() {
				It("collects Kubernetes events", func() {
					timestampLowerBound := time.Now()

					expectedEventNamePart := "dash0-operator-nodejs-20-express-test-deployment-"
					expectedLogBodyPart := fmt.Sprintf("Created pod: %s", expectedEventNamePart)
					By(
						fmt.Sprintf(
							"waiting for a Kubernetes event with body %s... to be collected after min timestamp %v",
							expectedLogBodyPart,
							timestampLowerBound,
						))

					// The k8s_events receiver is somewhat sluggish to start watching the configured namespaces, and if
					// the K8s event happened the receiver started, it will be missed. We repeatedly install and
					// uninstall a test workload to make sure we have an event happening _after_ the receiver has
					// started up.
					Eventually(func(g Gomega) {
						Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
						time.Sleep(5 * time.Second)
						Expect(uninstallNodeJsRelease(applicationUnderTestNamespace)).To(Succeed())
						verifyExactlyOneWorkloadKubernetesEvent(
							g,
							timestampLowerBound,
							expectedLogBodyPart,
							"SuccessfulCreate",
							expectedEventNamePart,
						)
					}, 2*time.Minute, 1*time.Second).Should(Succeed())
				})

				It("collects Kubernetes events for involved objects that are not workloads", func() {
					timestampLowerBound := time.Now()
					hpaName := "dash0-operator-e2e-test-hpa"

					By("deploying a horizontal pod autoscaler with a scale target that does not exist")
					// The horizontal pod autoscaler controller emits a FailedGetScale warning event on every sync, since
					// the scale target does not exist.
					hpaYaml := fmt.Sprintf(`apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: %s
  namespace: %s
spec:
  scaleTargetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: %s-does-not-exist
  minReplicas: 1
  maxReplicas: 2
`,
						hpaName,
						applicationUnderTestNamespace,
						hpaName,
					)
					applyCmd := exec.Command("kubectl", "apply", "-f", "-")
					applyCmd.Stdin = strings.NewReader(hpaYaml)
					Expect(runAndIgnoreOutput(applyCmd)).To(Succeed())
					DeferCleanup(func() {
						_ = runAndIgnoreOutput(exec.Command(
							"kubectl",
							"-n", applicationUnderTestNamespace,
							"delete", "horizontalpodautoscaler", hpaName,
							"--ignore-not-found",
						))
					})

					By("waiting for a Kubernetes event for the horizontal pod autoscaler")
					Eventually(func(g Gomega) {
						verifyAtLeastOneKubernetesEventForInvolvedObject(
							g,
							timestampLowerBound,
							"FailedGetScale",
							"k8s.hpa.name",
							hpaName,
						)
					}, 2*time.Minute, 1*time.Second).Should(Succeed())
				})
			})

			Context("synchronizing Dash0 API resources", func() {
				BeforeAll(func() {
					installDash0ApiMock()
				})

				AfterEach(func() {
					removeDash0ApiSyncResources(applicationUnderTestNamespace)
					waitForCapturedApiRequestsToSettle()
					cleanupStoredApiRequests()
				})

				AfterAll(func() {
					uninstallDash0ApiMock()
				})

				//nolint:dupl
				It("should synchronize a synthetic check to the Dash0 API", func() {
					deploySyntheticCheckResource(
						applicationUnderTestNamespace,
					)

					//nolint:lll
					routeRegex := "/api/synthetic-checks/dash0-operator_.*_default_e2e-test-ns_synthetic-check-e2e-test\\?dataset=default"

					By("verifying the synthetic check has been synchronized to the Dash0 API via PUT")
					req := fetchCapturedApiRequest(routeRegex, 0)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(req.Body).ToNot(BeNil())
					Expect(*req.Body).To(ContainSubstring("This is a test synthetic check."))
					verifyApiSyncRequest(req)

					setOptOutLabelInSyntheticCheck(applicationUnderTestNamespace, "false")
					By("verifying the synthetic check has been deleted via the Dash0 API (after setting dash0.com/enable=false)\"")
					req = fetchCapturedApiRequest(routeRegex, 1)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))

					setOptOutLabelInSyntheticCheck(applicationUnderTestNamespace, "true")
					//nolint:lll
					By("verifying the synthetic check has been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
					req = fetchCapturedApiRequest(routeRegex, 2)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(*req.Body).To(ContainSubstring("This is a test synthetic check."))
					verifyApiSyncRequest(req)

					removeSyntheticCheckResource(applicationUnderTestNamespace)
					By("verifying the synthetic check has been deleted via the Dash0 API (after removing the resource)")
					req = fetchCapturedApiRequest(routeRegex, 3)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
				})

				//nolint:dupl
				It("should synchronize an SLO to the Dash0 API", func() {
					deploySLOResource(
						applicationUnderTestNamespace,
					)

					//nolint:lll
					routeRegex := "/api/slos/dash0-operator_.*_default_e2e-test-ns_slo-e2e-test\\?dataset=default"

					By("verifying the SLO has been synchronized to the Dash0 API via PUT")
					req := fetchCapturedApiRequest(routeRegex, 0)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(req.Body).ToNot(BeNil())
					Expect(*req.Body).To(ContainSubstring("E2E test SLO for synchronizing SLOs with the Dash0 Operator."))
					verifyApiSyncRequest(req)

					setOptOutLabelInSLO(applicationUnderTestNamespace, "false")
					By("verifying the SLO has been deleted via the Dash0 API (after setting dash0.com/enable=false)\"")
					req = fetchCapturedApiRequest(routeRegex, 1)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))

					setOptOutLabelInSLO(applicationUnderTestNamespace, "true")
					//nolint:lll
					By("verifying the SLO has been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
					req = fetchCapturedApiRequest(routeRegex, 2)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(*req.Body).To(ContainSubstring("E2E test SLO for synchronizing SLOs with the Dash0 Operator."))
					verifyApiSyncRequest(req)

					removeSLOResource(applicationUnderTestNamespace)
					By("verifying the SLO has been deleted via the Dash0 API (after removing the resource)")
					req = fetchCapturedApiRequest(routeRegex, 3)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
				})

				//nolint:dupl
				It("should synchronize a Dash0SignalToMetrics to the Dash0 API", func() {
					deploySignalToMetricsResource(
						applicationUnderTestNamespace,
					)

					//nolint:lll
					routeRegex := "/api/signal-to-metrics/dash0-operator_.*_default_e2e-test-ns_signal-to-metrics-e2e-test\\?dataset=default"

					By("verifying the signal-to-metrics rule has been synchronized to the Dash0 API via PUT")
					req := fetchCapturedApiRequest(routeRegex, 0)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(req.Body).ToNot(BeNil())
					Expect(*req.Body).To(ContainSubstring("E2E test signal-to-metrics rule"))
					verifyApiSyncRequest(req)

					setOptOutLabelInSignalToMetrics(applicationUnderTestNamespace, "false")
					//nolint:lll
					By("verifying the signal-to-metrics rule has been deleted via the Dash0 API (after setting dash0.com/enable=false)")
					req = fetchCapturedApiRequest(routeRegex, 1)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))

					setOptOutLabelInSignalToMetrics(applicationUnderTestNamespace, "true")
					//nolint:lll
					By("verifying the signal-to-metrics rule has been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
					req = fetchCapturedApiRequest(routeRegex, 2)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(*req.Body).To(ContainSubstring("E2E test signal-to-metrics rule"))
					verifyApiSyncRequest(req)

					removeSignalToMetricsResource(applicationUnderTestNamespace)
					By("verifying the signal-to-metrics rule has been deleted via the Dash0 API (after removing the resource)")
					req = fetchCapturedApiRequest(routeRegex, 3)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
				})

				//nolint:dupl
				It("should synchronize a view to the Dash0 API", func() {
					deployViewResource(
						applicationUnderTestNamespace,
					)

					//nolint:lll
					routeRegex := "/api/views/dash0-operator_.*_default_e2e-test-ns_view-e2e-test\\?dataset=default"

					By("verifying the view has been synchronized to the Dash0 API via PUT")
					req := fetchCapturedApiRequest(routeRegex, 0)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(req.Body).ToNot(BeNil())
					Expect(*req.Body).To(ContainSubstring("\"name\":\"E2E test view\""))
					verifyApiSyncRequest(req)

					setOptOutLabelInView(applicationUnderTestNamespace, "false")
					By("verifying the view has been deleted via the Dash0 API (after setting dash0.com/enable=false)\"")
					req = fetchCapturedApiRequest(routeRegex, 1)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))

					setOptOutLabelInView(applicationUnderTestNamespace, "true")
					//nolint:lll
					By("verifying the view has been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
					req = fetchCapturedApiRequest(routeRegex, 2)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(*req.Body).To(ContainSubstring("\"name\":\"E2E test view\""))
					verifyApiSyncRequest(req)

					removeViewResource(applicationUnderTestNamespace)
					By("verifying the view has been deleted via the Dash0 API (after removing the resource)")
					req = fetchCapturedApiRequest(routeRegex, 3)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
				})

				//nolint:dupl
				It("should synchronize a notification channel to the Dash0 API", func() {
					deployNotificationChannelResource(
						applicationUnderTestNamespace,
					)

					// Notification channels are org-level, so the URL has no dataset query parameter.
					//nolint:lll
					routeRegex := "/api/notification-channels/dash0-operator_.*_e2e-test-ns_notification-channel-e2e-test"

					By("verifying the notification channel has been synchronized to the Dash0 API via PUT")
					req := fetchCapturedApiRequest(routeRegex, 0)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(req.Body).ToNot(BeNil())
					Expect(*req.Body).To(ContainSubstring("E2E test notification channel"))
					verifyApiSyncRequest(req)

					setOptOutLabelInNotificationChannel(applicationUnderTestNamespace, "false")
					//nolint:lll
					By("verifying the notification channel has been deleted via the Dash0 API (after setting dash0.com/enable=false)")
					req = fetchCapturedApiRequest(routeRegex, 1)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))

					setOptOutLabelInNotificationChannel(applicationUnderTestNamespace, "true")
					//nolint:lll
					By("verifying the notification channel has been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
					req = fetchCapturedApiRequest(routeRegex, 2)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(*req.Body).To(ContainSubstring("E2E test notification channel"))
					verifyApiSyncRequest(req)

					removeNotificationChannelResource(applicationUnderTestNamespace)
					By("verifying the notification channel has been deleted via the Dash0 API (after removing the resource)")
					req = fetchCapturedApiRequest(routeRegex, 3)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
				})

				//nolint:dupl
				It("should synchronize a team to the Dash0 API", func() {
					deployTeamResource(
						applicationUnderTestNamespace,
					)

					// Teams are org-level, so the URL has no dataset query parameter.
					routeRegex := "/api/teams/dash0-operator_.*_e2e-test-ns_team-e2e-test"

					By("verifying the team has been synchronized to the Dash0 API via PUT")
					req := fetchCapturedApiRequest(routeRegex, 0)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(req.Body).ToNot(BeNil())
					Expect(*req.Body).To(ContainSubstring("E2E test team"))
					verifyApiSyncRequest(req)

					setOptOutLabelInTeam(applicationUnderTestNamespace, "false")
					By("verifying the team has been deleted via the Dash0 API (after setting dash0.com/enable=false)")
					req = fetchCapturedApiRequest(routeRegex, 1)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))

					setOptOutLabelInTeam(applicationUnderTestNamespace, "true")
					//nolint:lll
					By("verifying the team has been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
					req = fetchCapturedApiRequest(routeRegex, 2)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(*req.Body).To(ContainSubstring("E2E test team"))
					verifyApiSyncRequest(req)

					removeTeamResource(applicationUnderTestNamespace)
					By("verifying the team has been deleted via the Dash0 API (after removing the resource)")
					req = fetchCapturedApiRequest(routeRegex, 3)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
				})

				//nolint:dupl
				It("should synchronize a spam filter to the Dash0 API", func() {
					deploySpamFilterResource(
						applicationUnderTestNamespace,
					)

					//nolint:lll
					routeRegex := "/api/spam-filters/dash0-operator_.*_default_e2e-test-ns_spam-filter-e2e-test\\?dataset=default"

					By("verifying the spam filter has been synchronized to the Dash0 API via PUT")
					req := fetchCapturedApiRequest(routeRegex, 0)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(req.Body).ToNot(BeNil())
					Expect(*req.Body).To(ContainSubstring("k8s.namespace.name"))
					verifyApiSyncRequest(req)

					setOptOutLabelInSpamFilter(applicationUnderTestNamespace, "false")
					By("verifying the spam filter has been deleted via the Dash0 API (after setting dash0.com/enable=false)\"")
					req = fetchCapturedApiRequest(routeRegex, 1)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))

					setOptOutLabelInSpamFilter(applicationUnderTestNamespace, "true")
					//nolint:lll
					By("verifying the spam filter has been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
					req = fetchCapturedApiRequest(routeRegex, 2)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(*req.Body).To(ContainSubstring("k8s.namespace.name"))
					verifyApiSyncRequest(req)

					removeSpamFilterResource(applicationUnderTestNamespace)
					By("verifying the spam filter has been deleted via the Dash0 API (after removing the resource)")
					req = fetchCapturedApiRequest(routeRegex, 3)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
				})

				//nolint:dupl
				It("should synchronize a time series aggregation to the Dash0 API", func() {
					deployTimeSeriesAggregationResource(
						applicationUnderTestNamespace,
					)

					//nolint:lll
					routeRegex := "/api/time-series-aggregations/dash0-operator_.*_default_e2e-test-ns_time-series-aggregation-e2e-test\\?dataset=default"

					By("verifying the time series aggregation has been synchronized to the Dash0 API via PUT")
					req := fetchCapturedApiRequest(routeRegex, 0)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(req.Body).ToNot(BeNil())
					Expect(*req.Body).To(ContainSubstring("http.server.duration"))
					verifyApiSyncRequest(req)

					setOptOutLabelInTimeSeriesAggregation(applicationUnderTestNamespace, "false")
					//nolint:lll
					By("verifying the time series aggregation has been deleted via the Dash0 API (after setting dash0.com/enable=false)\"")
					req = fetchCapturedApiRequest(routeRegex, 1)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))

					setOptOutLabelInTimeSeriesAggregation(applicationUnderTestNamespace, "true")
					//nolint:lll
					By("verifying the time series aggregation has been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
					req = fetchCapturedApiRequest(routeRegex, 2)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(*req.Body).To(ContainSubstring("http.server.duration"))
					verifyApiSyncRequest(req)

					removeTimeSeriesAggregationResource(applicationUnderTestNamespace)
					//nolint:lll
					By("verifying the time series aggregation has been deleted via the Dash0 API (after removing the resource)")
					req = fetchCapturedApiRequest(routeRegex, 3)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
				})

				//nolint:dupl
				It("should synchronize a generative AI evaluation to the Dash0 API", func() {
					deployGenerativeAiEvaluationResource(applicationUnderTestNamespace)

					//nolint:lll
					routeRegex := "/api/generative-ai-evaluations/dash0-operator_.*_default_e2e-test-ns_generative-ai-evaluation-e2e-test\\?dataset=default"

					By("verifying the generative AI evaluation has been synchronized to the Dash0 API via PUT")
					req := fetchCapturedApiRequest(routeRegex, 0)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(req.Body).ToNot(BeNil())
					Expect(*req.Body).To(ContainSubstring("Was the answer polite?"))
					verifyApiSyncRequest(req)

					setOptOutLabelInGenerativeAiEvaluation(applicationUnderTestNamespace, "false")
					//nolint:lll
					By("verifying the generative AI evaluation has been deleted via the Dash0 API (after setting dash0.com/enable=false)")
					req = fetchCapturedApiRequest(routeRegex, 1)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))

					setOptOutLabelInGenerativeAiEvaluation(applicationUnderTestNamespace, "true")
					//nolint:lll
					By("verifying the generative AI evaluation has been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
					req = fetchCapturedApiRequest(routeRegex, 2)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(*req.Body).To(ContainSubstring("Was the answer polite?"))
					verifyApiSyncRequest(req)

					removeGenerativeAiEvaluationResource(applicationUnderTestNamespace)
					//nolint:lll
					By("verifying the generative AI evaluation has been deleted via the Dash0 API (after removing the resource)")
					req = fetchCapturedApiRequest(routeRegex, 3)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
				})

				runPersesDashboardSyncTest := func(persesDashboardCrdVersion string) {
					verifyPersesDashboardCrdConversionWebhookConfigured(operatorNamespace)

					deployPersesDashboardResource(
						applicationUnderTestNamespace,
						persesDashboardCrdVersion,
					)

					routeRegex := fmt.Sprintf(
						"/api/dashboards/dash0-operator_.*_default_e2e-test-ns_%s\\?dataset=default",
						persesDashboardName(persesDashboardCrdVersion),
					)

					By("verifying the dashboard has been synchronized to the Dash0 API via PUT")
					req := fetchCapturedApiRequest(routeRegex, 0)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(req.Body).ToNot(BeNil())
					Expect(*req.Body).To(ContainSubstring("This is a test dashboard."))
					verifyApiSyncRequest(req)

					setOptOutLabelInPersesDashboard(applicationUnderTestNamespace, persesDashboardCrdVersion, "false")
					By("verifying the dashboard has been deleted via the Dash0 API (after setting dash0.com/enable=false)\"")
					req = fetchCapturedApiRequest(routeRegex, 1)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))

					setOptOutLabelInPersesDashboard(applicationUnderTestNamespace, persesDashboardCrdVersion, "true")
					By("verifying the dashboard has been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
					req = fetchCapturedApiRequest(routeRegex, 2)
					Expect(req.Method).To(Equal("PUT"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
					Expect(*req.Body).To(ContainSubstring("This is a test dashboard."))
					verifyApiSyncRequest(req)

					removePersesDashboardResource(applicationUnderTestNamespace, persesDashboardCrdVersion)
					By("verifying the dashboard has been deleted via the Dash0 API (after removing the resource)")
					req = fetchCapturedApiRequest(routeRegex, 3)
					Expect(req.Method).To(Equal("DELETE"))
					Expect(req.Url).To(MatchRegexp(routeRegex))
				}

				It("should synchronize Perses v1alpha1 dashboards to the Dash0 API", func() {
					runPersesDashboardSyncTest(persesDashboardV1Alpha1)
				})

				It("should synchronize Perses v1alpha2 dashboards to the Dash0 API", func() {
					runPersesDashboardSyncTest(persesDashboardV1Alpha2)
				})

				prometheusRuleRequestsRegex := "^/api/(alerting/check-rules|recording-rules)[/?]"

				//nolint:lll
				It("should synchronize Prometheus rules to the Dash0 API", func() {
					deployPrometheusRuleResource(
						applicationUnderTestNamespace,
					)

					listRouteRegexes := []string{
						"/api/alerting/check-rules\\?dataset=default&originPrefix=dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_",
						"/api/recording-rules\\?dataset=default&originPrefix=dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_",
					}
					ruleRouteRegexes := []string{
						"/api/alerting/check-rules/dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_dash0%7Ck8s_K8s%20Deployment%20replicas%20mismatch\\?dataset=default",
						"/api/alerting/check-rules/dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_dash0%7Ck8s_K8s%20pod%20crash%20looping\\?dataset=default",
						"/api/recording-rules/dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_dash0%7Ck8s_job%7Chttp_requests%7Crate5m\\?dataset=default",
						"/api/alerting/check-rules/dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_dash0%7Ccollector_exporter%20send%20failed%20spans\\?dataset=default",
					}
					substrings := []string{
						"dash0/k8s - K8s Deployment replicas mismatch",
						"dash0/k8s - K8s pod crash looping",
						"dash0/k8s - job:http_requests:rate5m",
						"dash0/collector - exporter send failed spans",
					}

					By("verifying the rules have been synchronized to the Dash0 API via PUT")
					requests := fetchCapturedApiRequests(prometheusRuleRequestsRegex, 0, 6)
					Expect(requests).To(HaveLen(6))
					for i := 0; i < 2; i++ {
						Expect(requests[i].Method).To(Equal("GET"))
						Expect(requests[i].Url).To(MatchRegexp(listRouteRegexes[i]))
					}
					for i := 0; i < 4; i++ {
						req := requests[i+2]
						Expect(req.Method).To(Equal("PUT"))
						Expect(req.Url).To(MatchRegexp(ruleRouteRegexes[i]))
						Expect(req.Body).ToNot(BeNil())
						Expect(*req.Body).To(ContainSubstring(substrings[i]))
						verifyApiSyncRequest(req)
					}

					setOptOutLabelInPrometheusRule(applicationUnderTestNamespace, "false")
					By("verifying the rules have been deleted via the Dash0 API (after setting dash0.com/enable=false)")
					requests = fetchCapturedApiRequests(prometheusRuleRequestsRegex, 6, 6)
					Expect(requests).To(HaveLen(6))
					for i := 0; i < 2; i++ {
						Expect(requests[i].Method).To(Equal("GET"))
						Expect(requests[i].Url).To(MatchRegexp(listRouteRegexes[i]))
					}
					for i := 0; i < 4; i++ {
						req := requests[i+2]
						Expect(req.Method).To(Equal("DELETE"))
						Expect(req.Url).To(MatchRegexp(ruleRouteRegexes[i]))
					}

					addLabelToPrometheusRule(applicationUnderTestNamespace, "e2e-test/trigger-update=1")
					//nolint:lll
					By("verifying no DELETE requests are sent for rules that do not exist in Dash0 (after updating the resource while dash0.com/enable=false is set)")
					requests = fetchCapturedApiRequests(prometheusRuleRequestsRegex, 12, 2)
					Expect(requests).To(HaveLen(2))
					for i := 0; i < 2; i++ {
						Expect(requests[i].Method).To(Equal("GET"))
						Expect(requests[i].Url).To(MatchRegexp(listRouteRegexes[i]))
					}
					Consistently(func(g Gomega) {
						g.Expect(getStoredApiRequestsMatching(g, prometheusRuleRequestsRegex)).To(HaveLen(14))
					}, 5*time.Second, 1*time.Second).Should(Succeed())

					setOptOutLabelInPrometheusRule(applicationUnderTestNamespace, "true")
					By("verifying the rules have been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
					requests = fetchCapturedApiRequests(prometheusRuleRequestsRegex, 14, 6)
					Expect(requests).To(HaveLen(6))
					for i := 0; i < 2; i++ {
						Expect(requests[i].Method).To(Equal("GET"))
						Expect(requests[i].Url).To(MatchRegexp(listRouteRegexes[i]))
					}
					for i := 0; i < 4; i++ {
						req := requests[i+2]
						Expect(req.Method).To(Equal("PUT"))
						Expect(req.Url).To(MatchRegexp(ruleRouteRegexes[i]))
						Expect(*req.Body).To(ContainSubstring(substrings[i]))
						verifyApiSyncRequest(req)
					}

					removePrometheusRuleResource(applicationUnderTestNamespace)
					By("verifying the rules have been deleted via the Dash0 API (after removing the resource)")
					requests = fetchCapturedApiRequests(prometheusRuleRequestsRegex, 20, 6)
					Expect(requests).To(HaveLen(6))
					for i := 0; i < 2; i++ {
						Expect(requests[i].Method).To(Equal("GET"))
						Expect(requests[i].Url).To(MatchRegexp(listRouteRegexes[i]))
					}
					for i := 0; i < 4; i++ {
						req := requests[i+2]
						Expect(req.Method).To(Equal("DELETE"))
						Expect(req.Url).To(MatchRegexp(ruleRouteRegexes[i]))
					}
				})

				//nolint:lll
				It("should resync Prometheus rules when synchronizePrometheusRules transitions from false to true", func() {
					// A namespace-wide resync fetches the existing origins once for the whole namespace.
					listRouteRegexes := []string{
						"/api/alerting/check-rules\\?dataset=default&originPrefix=dash0-operator_.*_default_e2e-test-ns_$",
						"/api/recording-rules\\?dataset=default&originPrefix=dash0-operator_.*_default_e2e-test-ns_$",
					}
					ruleRouteRegexes := []string{
						"/api/alerting/check-rules/dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_dash0%7Ck8s_K8s%20Deployment%20replicas%20mismatch\\?dataset=default",
						"/api/alerting/check-rules/dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_dash0%7Ck8s_K8s%20pod%20crash%20looping\\?dataset=default",
						"/api/recording-rules/dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_dash0%7Ck8s_job%7Chttp_requests%7Crate5m\\?dataset=default",
						"/api/alerting/check-rules/dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_dash0%7Ccollector_exporter%20send%20failed%20spans\\?dataset=default",
					}
					substrings := []string{
						"dash0/k8s - K8s Deployment replicas mismatch",
						"dash0/k8s - K8s pod crash looping",
						"dash0/k8s - job:http_requests:rate5m",
						"dash0/collector - exporter send failed spans",
					}

					By("disabling synchronization of Prometheus rules")
					updateDash0MonitoringResource(
						applicationUnderTestNamespace,
						`{"spec":{"synchronizePrometheusRules":false}}`,
					)
					time.Sleep(5 * time.Second)

					By("deploying a PrometheusRule resource while sync is disabled")
					deployPrometheusRuleResource(
						applicationUnderTestNamespace,
					)

					By("verifying no API requests are made while sync is disabled")
					Consistently(func(g Gomega) {
						g.Expect(getStoredApiRequestsMatching(g, prometheusRuleRequestsRegex)).To(BeEmpty())
					}, 10*time.Second, 1*time.Second).Should(Succeed())

					By("re-enabling synchronization of Prometheus rules")
					updateDash0MonitoringResource(
						applicationUnderTestNamespace,
						`{"spec":{"synchronizePrometheusRules":true}}`,
					)

					By("verifying the rules have been synchronized after re-enabling sync")
					requests := fetchCapturedApiRequests(prometheusRuleRequestsRegex, 0, 6)
					Expect(requests).To(HaveLen(6))
					for i := 0; i < 2; i++ {
						Expect(requests[i].Method).To(Equal("GET"))
						Expect(requests[i].Url).To(MatchRegexp(listRouteRegexes[i]))
					}
					for i := 0; i < 4; i++ {
						req := requests[i+2]
						Expect(req.Method).To(Equal("PUT"))
						Expect(req.Url).To(MatchRegexp(ruleRouteRegexes[i]))
						Expect(req.Body).ToNot(BeNil())
						Expect(*req.Body).To(ContainSubstring(substrings[i]))
						verifyApiSyncRequest(req)
					}
				})

			})

			//nolint:lll
			It("config maps should not contain empty lines with space characters (that is, config maps should render correctly via kubectl edit)", func() {
				// See comment at the top of internal/collectors/otelcolresources/daemonset.config.yaml.template
				// This test looks for the problematic pattern which breaks "kubectl edit configmap" (space character
				// before line break) in the rendered config maps.
				verifyDaemonSetCollectorConfigMapDoesNotContainStrings(operatorNamespace, " \n")
				verifyDeploymentCollectorConfigMapDoesNotContainStrings(operatorNamespace, " \n")
			})

			//nolint:lll
			It("should not deploy the OpenTelemetry target-allocator since the default for prometheusCrdSupport.enabled is `false`", func() {
				verifyThatTargetAllocatorIsNotDeployed(operatorNamespace)
			})

			Describe("metrics collection", func() {
				var timestampLowerBound time.Time

				BeforeAll(func() {
					timestampLowerBound = time.Now()
				})

				BeforeEach(func() {
					Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
				})

				It("should produce node-based metrics via the kubeletstats receiver", func() {
					By("waiting for kubeletstats receiver metrics")
					Eventually(func(g Gomega) {
						verifyKubeletStatsMetrics(g, timestampLowerBound)
					}, 120*time.Second, time.Second).Should(Succeed())
				})

				It("should produce cluster metrics via the k8s_cluster receiver", func() {
					By("waiting for k8s_cluster receiver metrics")
					Eventually(func(g Gomega) {
						verifyK8skClusterReceiverMetrics(g, timestampLowerBound)
					}, 120*time.Second, time.Second).Should(Succeed())
				})

				It("should produce Prometheus metrics via the prometheus receiver", func() {
					By("waiting for prometheus receiver metrics")
					Eventually(func(g Gomega) {
						verifyPrometheusMetrics(g, timestampLowerBound)
					}, 120*time.Second, time.Second).Should(Succeed())
				})
			})

			It("should not deploy the agent0-connector since the default for kubectlConnector.enabled is `false`", func() {
				agent0ConnectorDeployment := operatorHelmReleaseName + "-agent0-connector"
				By("verifying that the agent0-connector deployment does not exist")
				Expect(runAndIgnoreOutput(
					exec.Command(
						"kubectl",
						"get",
						"deployment",
						"--namespace",
						operatorNamespace,
						agent0ConnectorDeployment,
					), false, false, false)).ToNot(Succeed())

				// A disabled agent0-connector is reported nowhere: neither the status entry nor an event exists.
				verifyNoAgent0ConnectorStatusOrEvent(dash0OperatorConfigurationResourceAutomaticallyManagedName)
			})

			It("should not deploy the synthetics-worker since the default for syntheticsWorker.enabled is `false`",
				func() {
					syntheticsWorkerDeployment :=
						swresources.DeploymentName(operatorHelmReleaseName, syntheticsWorkerLocationId)
					By("verifying that the synthetics-worker deployment does not exist")
					Expect(runAndIgnoreOutput(
						exec.Command(
							"kubectl",
							"get",
							"deployment",
							"--namespace",
							operatorNamespace,
							syntheticsWorkerDeployment,
						), false, false, false)).ToNot(Succeed())
				})

			It("should share the k8s_attributes processor between pipelines by default", func() {
				verifyCollectorContainerArgsContainString(
					operatorNamespace,
					collectorDaemonSetNameQualified,
					k8sAttributesShareProcessorFeatureGate,
				)
				verifyCollectorContainerArgsContainString(
					operatorNamespace,
					collectorDeploymentNameQualified,
					k8sAttributesShareProcessorFeatureGate,
				)
			})

		}) // end of suite "with an existing operator deployment and operation configuration resource::with a deployed
		// Dash0 monitoring resource"

		Describe("without a deployed Dash0 monitoring resource", func() {
			AfterEach(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
			})

			Describe("when instrumenting existing workloads", func() {

				It("should instrument and uninstrument all workload types", func() {
					testIds := make(testIdMap)
					workloadTestConfigs := []runtimeWorkloadTestConfig{
						{namespace: applicationUnderTestNamespace, workloadType: workloadTypeCronjob, runtime: runtimeTypeNodeJs},
						{namespace: applicationUnderTestNamespace, workloadType: workloadTypeDaemonSet, runtime: runtimeTypeNodeJs},
						{namespace: applicationUnderTestNamespace, workloadType: workloadTypeDeployment, runtime: runtimeTypeNodeJs},
						{namespace: applicationUnderTestNamespace, workloadType: workloadTypeDeployment, runtime: runtimeTypeJvm},
						{namespace: applicationUnderTestNamespace, workloadType: workloadTypeDeployment, runtime: runtimeTypeDotnet},
						{namespace: applicationUnderTestNamespace, workloadType: workloadTypeDeployment, runtime: runtimeTypePython},
						{namespace: applicationUnderTestNamespace, workloadType: workloadTypeDeployment, runtime: runtimeTypeRuby},
						{namespace: applicationUnderTestNamespace, workloadType: workloadTypeReplicaSet, runtime: runtimeTypeNodeJs},
						{namespace: applicationUnderTestNamespace, workloadType: workloadTypeStatefulSet, runtime: runtimeTypeNodeJs},
					}

					for _, c := range workloadTestConfigs {
						mapKey := getTestIdMapKey(c.runtime, c.workloadType, applicationUnderTestNamespace)
						testIds[mapKey] = generateNewTestId(c.runtime, c.workloadType)
					}

					deployWorkloadsInParallel(workloadTestConfigs, testIds)

					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesDefault,
						operatorNamespace,
					)

					runInParallel(workloadTestConfigs, func(c runtimeWorkloadTestConfig) {
						By(fmt.Sprintf("verifying that the %s %s has been instrumented by the controller",
							c.runtime.runtimeTypeLabel,
							c.workloadType.workloadTypeString,
						))
						verifyThatWorkloadHasBeenInstrumented(
							applicationUnderTestNamespace,
							c.runtime,
							c.workloadType,
							getTestIdFromMap(testIds, c.runtime, c.workloadType, applicationUnderTestNamespace),
							images,
							"controller",
						)
					})
					By("all workloads have been instrumented")

					undeployDash0MonitoringResource(applicationUnderTestNamespace)

					// Deliberately kill any running cronjob or job pods, plus jobs spawned by a cronjob: There
					// could be old job/cronjob pods still running, those do not get restarted automatically, and
					// they could still produce spans, because instrumentation was active at the time they were
					// created.
					killBatchJobsAndPods(applicationUnderTestNamespace)

					runInParallel(workloadTestConfigs, func(c runtimeWorkloadTestConfig) {
						verifyThatInstrumentationHasBeenReverted(
							applicationUnderTestNamespace,
							c.runtime,
							c.workloadType,
							getTestIdFromMap(testIds, c.runtime, c.workloadType, applicationUnderTestNamespace),
							"controller",
						)
					})
					By("all workloads have been reverted")
				})
			})

			Describe("when it detects existing jobs or ownerless pods", func() {
				It("should label immutable jobs accordingly", func() {
					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeJob)
					By("installing the Node.js job")
					Expect(installNodeJsJob(applicationUnderTestNamespace, testId)).To(Succeed())
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesDefault,
						operatorNamespace,
					)
					By("verifying that the Node.js job has been labelled by the controller and that an event has been emitted")
					Eventually(func(g Gomega) {
						verifyLabels(g, applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeJob, false, images, "controller")
						verifyFailedInstrumentationEvent(
							g,
							applicationUnderTestNamespace,
							runtimeTypeNodeJs,
							workloadTypeJob,
							"Dash0 instrumentation of this workload by the controller has not been successful. "+
								"Error message: Dash0 cannot instrument the existing job "+
								"e2e-test-ns/dash0-operator-nodejs-20-express-test-job, since "+
								"this type of workload is immutable.",
						)
					}, labelChangeTimeout, pollingInterval).Should(Succeed())

					undeployDash0MonitoringResource(applicationUnderTestNamespace)

					verifyThatFailedInstrumentationAttemptLabelsHaveBeenRemoved(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeJob,
					)
				})

				It("should ignore existing pods", func() {
					By("installing the Node.js pod")
					Expect(installNodeJsPod(applicationUnderTestNamespace)).To(Succeed())
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesDefault,
						operatorNamespace,
					)
					By("verifying that the Node.js pod has not been labelled")
					Eventually(func(g Gomega) {
						verifyNoDash0Labels(g, applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypePod)
					}, labelChangeTimeout, pollingInterval).Should(Succeed())
				})
			})

			Describe("when attempting to revert the instrumentation for jobs", func() {
				// For all other workload types, reverting the instrumentation is tested by the controller test
				// suite. But the controller cannot instrument jobs, so we cannot test the (failing)
				// uninstrumentation procedure there. Thus, for jobs, we test the failing uninstrumentation and
				// its effects here separately.

				BeforeAll(func() {
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesDefault,
						operatorNamespace,
					)
				})

				It("when instrumenting a job via webhook and then trying to uninstrument it via the controller", func() {
					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeJob)
					By(fmt.Sprintf("installing the %s %s", runtimeTypeNodeJs.runtimeTypeLabel, workloadTypeJob.workloadTypeString))
					Expect(
						installTestAppWorkload(runtimeTypeNodeJs, workloadTypeJob, applicationUnderTestNamespace, testId, nil, nil),
					).To(Succeed())
					By(fmt.Sprintf("verifying that the %s %s has been instrumented by the webhook",
						runtimeTypeNodeJs.runtimeTypeLabel, workloadTypeJob.workloadTypeString))
					verifyThatWorkloadHasBeenInstrumented(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeJob,
						testId,
						images,
						"webhook",
					)

					By("verifying that removing the Dash0 monitoring resource attempts to uninstruments the job")
					undeployDash0MonitoringResource(applicationUnderTestNamespace)

					Eventually(func(g Gomega) {
						// Verify that the instrumentation labels are still in place -- since we cannot undo the
						// instrumentation, the labels must also not be removed.
						By("verifying that the job still has labels")
						verifyLabels(g, applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeJob, true, images, "webhook")

						By("verifying failed uninstrumentation event")
						verifyFailedUninstrumentationEvent(
							g,
							applicationUnderTestNamespace,
							runtimeTypeNodeJs,
							workloadTypeJob,
							fmt.Sprintf("The controller's attempt to remove the Dash0 instrumentation from this "+
								"workload has not been successful. Error message: Dash0 cannot remove the "+
								"instrumentation from the existing job e2e-test-ns/%s-job, "+
								"since this type of workload is immutable.", runtimeTypeNodeJs.workloadName),
						)
					}, labelChangeTimeout, pollingInterval).Should(Succeed())
				})
			})

			Describe("when updating the Dash0Monitoring resource", func() {
				It("should instrument workloads when the Dash0Monitoring resource is switched from instrumentWorkloads.mode=none to instrumentWorkloads.mode=all", func() { //nolint
					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeStatefulSet)
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValues{
							Endpoint:                defaultEndpoint,
							Token:                   defaultToken,
							InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeNone,
						},
						operatorNamespace,
					)

					By("installing the Node.js stateful set")
					Expect(installNodeJsStatefulSet(applicationUnderTestNamespace)).To(Succeed())
					By("verifying that the Node.js stateful set has not been instrumented by the webhook (due to " +
						"namespace-level opt-out via the Dash0Monitoring resource)")
					Consistently(func(g Gomega) {
						verifyNoDash0Labels(g, applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeStatefulSet)
					}, 10*time.Second, pollingInterval).Should(Succeed())

					updateInstrumentWorkloadsModeOfDash0MonitoringResource(
						applicationUnderTestNamespace,
						dash0common.InstrumentWorkloadsModeAll,
					)

					By("verifying that the Node.js stateful set has been instrumented by the controller")
					verifyThatWorkloadHasBeenInstrumented(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeStatefulSet,
						testId,
						images,
						"controller",
					)
				})

				It("should revert an instrumented workload when the Dash0Monitoring resource is switched from instrumentWorkloads.mode=all to instrumentWorkloads.mode=none", func() { //nolint
					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesDefault,
						operatorNamespace,
					)

					By("installing the Node.js deployment")
					Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
					By("verifying that the Node.js deployment has been instrumented by the webhook")
					verifyThatWorkloadHasBeenInstrumented(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						testId,
						images,
						"webhook",
					)

					By("updating the Dash0Monitoring resource to instrumentWorkloads.mode=none")
					updateInstrumentWorkloadsModeOfDash0MonitoringResource(
						applicationUnderTestNamespace,
						dash0common.InstrumentWorkloadsModeNone,
					)

					verifyThatInstrumentationHasBeenReverted(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						testId,
						"controller",
					)
				})
			})

			Describe("with a custom auto-instrumentation label selector", func() {

				BeforeAll(func() {
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValues{
							InstrumentWorkloadsLabelSelector: "instrument-with-dash0=yes",
						},
						operatorNamespace,
					)
				})

				AfterAll(func() {
					undeployDash0MonitoringResource(applicationUnderTestNamespace)
				})

				It("should instrument workloads that match the label selector", func() {
					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeStatefulSet)

					By("installing the Node.js daemon set with label instrument-with-dash0: yes")
					Expect(installNodeJsDaemonSetWithExtraLabels(
						applicationUnderTestNamespace,
						map[string]string{
							"instrument-with-dash0": "yes",
						},
					)).To(Succeed())
					By("verifying that the Node.js daemon set has been instrumented by the webhook")
					verifyThatWorkloadHasBeenInstrumented(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeDaemonSet,
						testId,
						images,
						"webhook",
					)
				})

				It("should not instrument workloads that do not match the label selector", func() {
					By("installing the Node.js daemon set")
					Expect(installNodeJsDaemonSet(applicationUnderTestNamespace)).To(Succeed())
					By("verifying that the Node.js daemon set has not been instrumented")
					Consistently(func(g Gomega) {
						verifyNoDash0Labels(g, applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeDaemonSet)
					}, 10*time.Second, pollingInterval).Should(Succeed())
				})
			})

			Describe("self-monitoring telemetry", func() {

				It("should produce self-monitoring telemetry", func() {
					// Deploying the Dash0 monitoring resource  will trigger a metric data point for
					// dash0.operator.manager.monitoring.reconcile_requests to be produced.
					timestampLowerBound := time.Now()
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesDefault,
						operatorNamespace,
					)

					By("waiting for self-monitoring metrics")
					Eventually(func(g Gomega) {
						verifyOperatorSelfMonitoringMetrics(g, timestampLowerBound)
						verifyCollectorSelfMonitoringMetrics(g, timestampLowerBound)
					}, 90*time.Second, time.Second).Should(Succeed())
				})
			})

			Describe("when using the v1alpha1 version of the monitoring resource", func() {

				It("should instrument and uninstrument workloads", func() {
					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)

					By("installing the Node.js deployment")
					Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())

					By("deploying the v1alpha1 Dash0 monitoring resource")
					deployDash0MonitoringResourceV1Alpha1WithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesDefault,
						operatorNamespace,
					)

					By("verifying that the Node.js workload has been instrumented by the controller")
					verifyThatWorkloadHasBeenInstrumented(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						testId,
						images,
						"controller",
					)
					By("removing the Dash0 monitoring resource")
					undeployDash0MonitoringResource(applicationUnderTestNamespace)
					By("verifying that the Node.js deployment has been uninstrumented")
					verifyThatInstrumentationHasBeenReverted(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						testId,
						"controller",
					)
				})
			})

			Describe("operator manager memory consumption / memory leak test", func() {
				It("verify operator manager memory consumption is reasonable", func() {
					// This test's validity hinges to some degree on the fact that other tests have been executed
					// previously, using the same operator manager pod without restarting/redeploying it. Thus, a
					// memory leak would be visible by now. If an OOMKill had occurred before getting here, the
					// failOnPodCrashOrOOMKill check would have caught it.
					verifyOperatorManagerPodMemoryUsageIsReasonable()
				})
			})

			Describe("telemetry filtering", func() {

				BeforeEach(func() {
					Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
				})

				AfterEach(func() {
					undeployDash0MonitoringResource(applicationUnderTestNamespace)
				})

				It("emits health check spans without filter", func() {
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesWithExport,
						operatorNamespace,
					)

					testId := uuid.New().String()
					timestampLowerBound := time.Now()
					By("verifying that the Node.js deployment emits spans")
					Eventually(func(g Gomega) {
						verifySpans(
							g,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							testEndpoint,
							fmt.Sprintf("id=%s", testId),
							timestampLowerBound,
							false,
						)
					}, verifyTelemetryTimeout, pollingInterval).Should(Succeed())
					By("Node.js deployment: matching spans have been received")
					By("now searching collected spans for health checks...")
					askTelemetryMatcherForMatchingSpans(
						Default,
						shared.ExpectAtLeastOne,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						false,
						false,
						timestampLowerBound,
						"/ready",
						"", // health check spans have no query parameter
						"",
					)
				})

				It("does not emit health check spans when filter is active", func() {
					filter :=
						`
traces:
  span:
  - 'attributes["http.route"] == "/ready"'
`
					minTimestampCollectorConfigReload := time.Now()
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValues{
							InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
							Endpoint:                defaultEndpoint,
							Token:                   defaultToken,
							Filter:                  filter,
						},
						operatorNamespace,
					)
					verifyDaemonSetCollectorConfigMapContainsString(
						operatorNamespace,
						// nolint:lll
						`- 'resource.attributes["k8s.namespace.name"] == "e2e-test-ns" and (attributes["http.route"] == "/ready")'`,
					)
					verifyCollectorHasReloadedItsConfiguration(collectorDaemonSetNameQualified, minTimestampCollectorConfigReload)

					testId := uuid.New().String()
					timestampLowerBound := time.Now()
					By("verifying that the Node.js deployment emits spans")
					Eventually(func(g Gomega) {
						verifySpans(
							g,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							testEndpoint,
							fmt.Sprintf("id=%s", testId),
							timestampLowerBound,
							false,
						)
					}, verifyTelemetryTimeout, pollingInterval).Should(Succeed())
					By("Node.js deployment: matching spans have been received")
					By("now searching collected spans for health checks...")
					askTelemetryMatcherForMatchingSpans(
						Default,
						shared.ExpectNoMatches,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						false,
						false,
						timestampLowerBound,
						"/ready",
						"", // health check spans have no query parameter
						"",
					)
				})

				It("does not emit health check spans when a cluster-wide filter is active", func() {
					minTimestampCollectorConfigReload := time.Now()
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesWithExport,
						operatorNamespace,
					)
					setOperatorConfigurationFilter(
						`{"traces":{"span":["attributes[\"http.route\"] == \"/ready\""]}}`)
					DeferCleanup(removeOperatorConfigurationFilterAndTransform)

					// The condition of a cluster-wide filter is not scoped to a namespace.
					verifyDaemonSetCollectorConfigMapContainsString(
						operatorNamespace,
						`- 'attributes["http.route"] == "/ready"'`,
					)
					verifyDaemonSetCollectorConfigMapDoesNotContainStrings(
						operatorNamespace,
						// nolint:lll
						`- 'resource.attributes["k8s.namespace.name"] == "e2e-test-ns" and (attributes["http.route"] == "/ready")'`,
					)
					verifyCollectorHasReloadedItsConfiguration(collectorDaemonSetNameQualified, minTimestampCollectorConfigReload)

					testId := uuid.New().String()
					timestampLowerBound := time.Now()
					By("verifying that the Node.js deployment emits spans")
					Eventually(func(g Gomega) {
						verifySpans(
							g,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							testEndpoint,
							fmt.Sprintf("id=%s", testId),
							timestampLowerBound,
							false,
						)
					}, verifyTelemetryTimeout, pollingInterval).Should(Succeed())
					By("Node.js deployment: matching spans have been received")
					By("now searching collected spans for health checks...")
					askTelemetryMatcherForMatchingSpans(
						Default,
						shared.ExpectNoMatches,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						false,
						false,
						timestampLowerBound,
						"/ready",
						"", // health check spans have no query parameter
						"",
					)
				})

				It("rejects an operator configuration resource with an undefined function in a cluster-wide filter",
					func() {
						setOperatorConfigurationFilterExpectingRejection(
							`{"logs":{"log_records":["NoSuchFunction(body)"]}}`,
							`unable to parse OTTL condition "NoSuchFunction(body)"`,
							`undefined function "NoSuchFunction"`,
						)
					})

				It("rejects a monitoring resource with a syntactically invalid span filter", func() {
					filter :=
						`
traces:
  span:
  - 'invalid_syntax(...'
`
					deployDash0MonitoringResourceExpectingRejection(
						applicationUnderTestNamespace,
						dash0MonitoringValues{
							InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
							Endpoint:                defaultEndpoint,
							Token:                   defaultToken,
							Filter:                  filter,
						},
						`unable to parse OTTL condition "invalid_syntax(..."`,
						"condition has invalid syntax",
					)
				})

				It("rejects a monitoring resource with an undefined function in a log record filter", func() {
					filter :=
						`
logs:
  log_record:
  - 'NoSuchFunction(body)'
`
					deployDash0MonitoringResourceExpectingRejection(
						applicationUnderTestNamespace,
						dash0MonitoringValues{
							InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
							Endpoint:                defaultEndpoint,
							Token:                   defaultToken,
							Filter:                  filter,
						},
						`unable to parse OTTL condition "NoSuchFunction(body)"`,
						`undefined function "NoSuchFunction"`,
					)
				})
			})

			Describe("telemetry transformation", func() {

				BeforeEach(func() {
					Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
				})

				AfterEach(func() {
					undeployDash0MonitoringResource(applicationUnderTestNamespace)
				})

				It("truncates attributes when the transform is active", func() {
					transform :=
						`
trace_statements:
- truncate_all(span.attributes, 10)
`
					minTimestampCollectorConfigReload := time.Now()
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValues{
							InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
							Endpoint:                defaultEndpoint,
							Token:                   defaultToken,
							Transform:               transform,
						},
						operatorNamespace,
					)
					verifyDaemonSetCollectorConfigMapContainsString(
						operatorNamespace,
						`- 'truncate_all(span.attributes, 10)'`,
					)
					verifyDaemonSetCollectorConfigMapContainsString(
						operatorNamespace,
						`- 'resource.attributes["k8s.namespace.name"] == "e2e-test-ns"'`,
					)
					verifyCollectorHasReloadedItsConfiguration(collectorDaemonSetNameQualified, minTimestampCollectorConfigReload)

					testId := uuid.New().String()
					timestampLowerBound := time.Now()
					By("verifying that span attributes have been transformed")
					Eventually(func(g Gomega) {
						route := testEndpoint
						query := fmt.Sprintf("id=%s", testId)

						// send an HTTP request using the full URL and query
						sendRequest(g, runtimeTypeNodeJs, workloadTypeDeployment, route, query)

						// check whether the produced span has been truncated according to the transformation rules which
						// have been configured above
						truncatedRoute := route[0:10]
						truncatedQuery := query[0:10]
						askTelemetryMatcherForMatchingSpans(
							g,
							shared.ExpectAtLeastOne,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							false,
							false,
							timestampLowerBound,
							truncatedRoute,
							truncatedQuery,
							// This is the expected http.target attribute. Since the route "/dash0-k8s-operator-test" is
							// already > 10 chars, so the target (which is route + query) will only contain the truncated
							// route.
							truncatedRoute,
						)
					}, verifyTelemetryTimeout, pollingInterval).Should(Succeed())
				})

				It("truncates attributes when a cluster-wide transform is active", func() {
					minTimestampCollectorConfigReload := time.Now()
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesWithExport,
						operatorNamespace,
					)
					setOperatorConfigurationTransform(
						`{"trace_statements":["truncate_all(span.attributes, 10)"]}`)
					DeferCleanup(removeOperatorConfigurationFilterAndTransform)

					verifyDaemonSetCollectorConfigMapContainsString(
						operatorNamespace,
						`- 'truncate_all(span.attributes, 10)'`,
					)
					// A cluster-wide transform group has no namespace condition.
					verifyDaemonSetCollectorConfigMapDoesNotContainStrings(
						operatorNamespace,
						`- 'resource.attributes["k8s.namespace.name"] == "e2e-test-ns"'`,
					)
					verifyCollectorHasReloadedItsConfiguration(collectorDaemonSetNameQualified, minTimestampCollectorConfigReload)

					testId := uuid.New().String()
					timestampLowerBound := time.Now()
					By("verifying that span attributes have been transformed")
					Eventually(func(g Gomega) {
						route := testEndpoint
						query := fmt.Sprintf("id=%s", testId)

						sendRequest(g, runtimeTypeNodeJs, workloadTypeDeployment, route, query)

						truncatedRoute := route[0:10]
						truncatedQuery := query[0:10]
						askTelemetryMatcherForMatchingSpans(
							g,
							shared.ExpectAtLeastOne,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							false,
							false,
							timestampLowerBound,
							truncatedRoute,
							truncatedQuery,
							truncatedRoute,
						)
					}, verifyTelemetryTimeout, pollingInterval).Should(Succeed())
				})

				It("resolves a file reference in a transform to an empty string", func() {
					// The file provider of the collector image resolves every file other than the collector configuration
					// file to an empty string. With a provider that reads any file, the attributes would end with the token.
					fileReference := "${file:/var/run/secrets/kubernetes.io/serviceaccount/token}"
					transform := "\ntrace_statements:\n"
					for _, attribute := range []string{"http.target", "url.query"} {
						transform += fmt.Sprintf(
							`- 'set(span.attributes[%[1]q], Concat([span.attributes[%[1]q], "&file=", %[2]q], ""))`+
								` where span.attributes[%[1]q] != nil'`+"\n",
							attribute,
							fileReference,
						)
					}
					minTimestampCollectorConfigReload := time.Now()
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValues{
							InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
							Endpoint:                defaultEndpoint,
							Token:                   defaultToken,
							Transform:               transform,
						},
						operatorNamespace,
					)
					verifyDaemonSetCollectorConfigMapContainsString(operatorNamespace, fmt.Sprintf("%q", fileReference))
					verifyCollectorHasReloadedItsConfiguration(collectorDaemonSetNameQualified, minTimestampCollectorConfigReload)

					testId := uuid.New().String()
					timestampLowerBound := time.Now()
					By("verifying that the file reference has been resolved to an empty string")
					Eventually(func(g Gomega) {
						route := testEndpoint
						query := fmt.Sprintf("id=%s", testId)

						sendRequest(g, runtimeTypeNodeJs, workloadTypeDeployment, route, query)

						askTelemetryMatcherForMatchingSpans(
							g,
							shared.ExpectAtLeastOne,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							false,
							false,
							timestampLowerBound,
							route,
							query+"&file=",
							"",
						)
					}, verifyTelemetryTimeout, pollingInterval).Should(Succeed())
				})

				It("rejects a monitoring resource with an invalid transform in the basic configuration style", func() {
					transform :=
						`
trace_statements:
- 'invalid_syntax(...'
`
					deployDash0MonitoringResourceExpectingRejection(
						applicationUnderTestNamespace,
						dash0MonitoringValues{
							InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
							Endpoint:                defaultEndpoint,
							Token:                   defaultToken,
							Transform:               transform,
						},
						`from statements ["invalid_syntax(..."]`,
						"statement has invalid syntax",
					)
				})

				It("rejects a monitoring resource with an invalid transform in the advanced configuration style", func() {
					transform :=
						`
metric_statements:
- context: datapoint
  conditions:
  - 'invalid_syntax(...'
  statements:
  - 'truncate_all(datapoint.attributes, 10)'
`
					deployDash0MonitoringResourceExpectingRejection(
						applicationUnderTestNamespace,
						dash0MonitoringValues{
							InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
							Endpoint:                defaultEndpoint,
							Token:                   defaultToken,
							Transform:               transform,
						},
						`unable to parse OTTL condition "invalid_syntax(..."`,
						"condition has invalid syntax",
					)
				})

				It("accepts a transform that mixes the basic and the advanced configuration style", func() {
					// The transform processor rejects a signal that mixes a bare statement with a statement group. The
					// operator normalizes every bare statement into its own group before validation, so the mix stays
					// valid here and ends up as two separate groups in the collector configuration.
					transform :=
						`
log_statements:
- 'truncate_all(log.attributes, 128)'
- context: log
  conditions:
  - 'log.severity_number >= SEVERITY_NUMBER_WARN'
  statements:
  - 'set(log.attributes["mixed_style"], "yes")'
`
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValues{
							InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
							Endpoint:                defaultEndpoint,
							Token:                   defaultToken,
							Transform:               transform,
						},
						operatorNamespace,
					)

					By("verifying that the bare statement became its own group, scoped to the namespace")
					verifyDaemonSetCollectorConfigMapContainsString(
						operatorNamespace,
						`- 'truncate_all(log.attributes, 128)'`,
					)
					verifyDaemonSetCollectorConfigMapContainsString(
						operatorNamespace,
						`- 'resource.attributes["k8s.namespace.name"] == "e2e-test-ns"'`,
					)

					By("verifying that the statement group kept its context and condition")
					verifyDaemonSetCollectorConfigMapContainsString(
						operatorNamespace,
						`- 'set(log.attributes["mixed_style"], "yes")'`,
					)
					verifyDaemonSetCollectorConfigMapContainsString(
						operatorNamespace,
						// nolint:lll
						`- 'resource.attributes["k8s.namespace.name"] == "e2e-test-ns" and (log.severity_number >= SEVERITY_NUMBER_WARN)'`,
					)
					verifyDaemonSetCollectorConfigMapContainsString(operatorNamespace, "context: log")
				})
			})

		}) // end of suite "with an existing operator deployment and operation configuration resource::without a
		// deployed Dash0 monitoring resource"

	}) // end of suite "with an existing operator deployment and operation configuration resource"

	// Signal Control (Signal Control) tests need their own operator install since Signal Control swaps out the
	// collector image.
	Context("with the Signal Control feature enabled", Ordered, func() {
		BeforeAll(func() {
			By("deploying the Dash0 operator with the signal-control feature flag")
			deployOperatorWithDefaultAutoOperationConfiguration(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				false,
				map[string]string{
					"operator.signalControl.enabled": "true",
				},
			)

			installDash0ApiMock()
			installControlPlaneMock()
			installDecisionMakerMock()
		})

		AfterEach(func() {
			cleanupStoredApiRequests()
		})

		AfterAll(func() {
			uninstallDecisionMakerMock()
			uninstallControlPlaneMock()
			uninstallDash0ApiMock()
			undeployOperator(operatorNamespace)
		})

		//nolint:dupl
		It("should synchronize a Dash0SamplingRule to the Dash0 API", func() {
			// Dash0SamplingRule is namespaced and synchronizes to the dataset/token of the Dash0 monitoring
			// resource in its namespace (falling back to the operator configuration), so a monitoring resource
			// needs to exist in the namespace.
			deployDash0MonitoringResourceWithRetry(
				applicationUnderTestNamespace,
				dash0MonitoringValuesDefault,
				operatorNamespace,
			)
			defer undeployDash0MonitoringResource(applicationUnderTestNamespace)

			deploySamplingRuleResource(applicationUnderTestNamespace)
			defer removeSamplingRuleResource(applicationUnderTestNamespace)

			//nolint:lll
			routeRegex := "/api/sampling-rules/dash0-operator_.*_default_e2e-test-ns_sampling-rule-e2e-test\\?dataset=default"

			By("verifying the sampling rule has been synchronized to the Dash0 API via PUT")
			req := fetchCapturedApiRequest(routeRegex, 0)
			Expect(req.Method).To(Equal("PUT"))
			Expect(req.Url).To(MatchRegexp(routeRegex))
			Expect(req.Body).ToNot(BeNil())
			Expect(*req.Body).To(ContainSubstring("\"kind\":\"Dash0Sampling\""))
			Expect(*req.Body).To(ContainSubstring("E2E test sampling rule"))
			Expect(*req.Body).To(ContainSubstring("\"rate\":0.1"))
			Expect(*req.Body).To(ContainSubstring("\"dash0.com/dataset\":\"default\""))
			verifySamplingRuleApiSyncRequest(req)

			setOptOutLabelInSamplingRule(applicationUnderTestNamespace, "false")
			By("verifying the sampling rule has been deleted via the Dash0 API (after setting dash0.com/enable=false)")
			req = fetchCapturedApiRequest(routeRegex, 1)
			Expect(req.Method).To(Equal("DELETE"))
			Expect(req.Url).To(MatchRegexp(routeRegex))

			setOptOutLabelInSamplingRule(applicationUnderTestNamespace, "true")
			//nolint:lll
			By("verifying the sampling rule has been synchronized to the Dash0 API via PUT (after setting dash0.com/enable=true)")
			req = fetchCapturedApiRequest(routeRegex, 2)
			Expect(req.Method).To(Equal("PUT"))
			Expect(req.Url).To(MatchRegexp(routeRegex))
			Expect(*req.Body).To(ContainSubstring("E2E test sampling rule"))
			Expect(*req.Body).To(ContainSubstring("\"rate\":0.1"))
			verifySamplingRuleApiSyncRequest(req)

			removeSamplingRuleResource(applicationUnderTestNamespace)
			By("verifying the sampling rule has been deleted via the Dash0 API (after removing the resource)")
			req = fetchCapturedApiRequest(routeRegex, 3)
			Expect(req.Method).To(Equal("DELETE"))
			Expect(req.Url).To(MatchRegexp(routeRegex))
		})

		Describe("with a deployed Dash0SignalControl resource", Ordered, func() {
			BeforeAll(func() {
				deploySignalControlResource(signalControlValues{
					DecisionMakerEndpoint:   decisionMakerMockGrpcEndpoint,
					ControlPlaneApiEndpoint: controlPlaneMockServiceBaseUrl,
				})
			})

			AfterAll(func() {
				removeSignalControlResource()
			})

			It("deploys the Edge Proxy wired to the configured Decision Maker endpoint", func() {
				edgeProxyDeployment := operatorHelmReleaseName + "-edge-proxy"

				By("waiting for the Edge Proxy deployment to become available")
				Eventually(func(g Gomega) {
					g.Expect(runAndIgnoreOutput(exec.Command(
						"kubectl",
						"-n", operatorNamespace,
						"wait", "--for=condition=Available",
						"deployment/"+edgeProxyDeployment,
						"--timeout=30s",
					))).To(Succeed())
				}, 120*time.Second, 2*time.Second).Should(Succeed())

				By("verifying the Edge Proxy service exists")
				Expect(runAndIgnoreOutput(exec.Command(
					"kubectl", "-n", operatorNamespace, "get", "service", edgeProxyDeployment,
				))).To(Succeed())

				By("verifying zone-aware routing is configured on the Edge Proxy service")
				// The Edge Proxy ships two replicas by default; on a multi-zone cluster the topology spread lands one
				// per zone, which is what the per-zone endpoint hints below rely on.
				edgeProxyExpectedReplicas := 2
				if kubernetesMajor == 1 && kubernetesMinor < 31 {
					GinkgoWriter.Printf(
						"skipping the spec.trafficDistribution assertions, the field is only enabled by default from "+
							"Kubernetes 1.31 on, server is %d.%d\n", kubernetesMajor, kubernetesMinor)
				} else {
					Eventually(func(g Gomega) {
						trafficDistribution, err := run(exec.Command(
							"kubectl",
							"-n", operatorNamespace,
							"get", "service", edgeProxyDeployment,
							"-o", "jsonpath={.spec.trafficDistribution}",
						), false)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(strings.TrimSpace(trafficDistribution)).To(Equal("PreferClose"))
					}, 30*time.Second, pollingInterval).Should(Succeed())

					// The endpoint slice controller writes the zone hints kube-proxy needs only for ready endpoints,
					// so this has to be eventually-consistent even though the deployment is already available.
					By("verifying every ready Edge Proxy endpoint is hinted for its own zone")
					Eventually(func(g Gomega) {
						endpoints, err := run(exec.Command(
							"kubectl",
							"-n", operatorNamespace,
							"get", "endpointslice",
							"-l", "kubernetes.io/service-name="+edgeProxyDeployment,
							"-o", "jsonpath={range .items[*].endpoints[?(@.conditions.ready==true)]}"+
								"{.zone}={.hints.forZones[0].name}{\"\\n\"}{end}",
						), false)
						g.Expect(err).ToNot(HaveOccurred())
						pairs := strings.Fields(strings.TrimSpace(endpoints))
						g.Expect(pairs).To(
							HaveLen(edgeProxyExpectedReplicas),
							"expected one ready endpoint per replica, got %q", endpoints)
						for _, pair := range pairs {
							zone, hint, found := strings.Cut(pair, "=")
							g.Expect(found).To(BeTrue(), "malformed endpoint entry %q", pair)
							g.Expect(zone).ToNot(BeEmpty(), "endpoint has no zone, is the kind node labelled?")
							g.Expect(hint).To(
								Equal(zone),
								"endpoint in zone %s must be hinted for its own zone, got %q", zone, hint)
						}
					}, 60*time.Second, pollingInterval).Should(Succeed())
				}

				By("verifying the Edge Proxy container is configured with the Decision Maker mock endpoint")
				upstream, err := run(exec.Command(
					"kubectl",
					"-n", operatorNamespace,
					"get", "deployment", edgeProxyDeployment,
					"-o", `jsonpath={.spec.template.spec.containers[?(@.name=="edge-proxy")].env`+
						`[?(@.name=="UPSTREAM_ADDRESS")].value}`,
				), false)
				Expect(err).ToNot(HaveOccurred())
				Expect(strings.TrimSpace(upstream)).To(Equal(decisionMakerMockGrpcEndpoint))

				By("verifying that the Edge Proxy actually connects upstream to the Decision Maker mock")
				Eventually(func(g Gomega) {
					counts := fetchDecisionMakerGrpcCallCounts(g)
					g.Expect(counts).NotTo(BeEmpty())
					// The Edge Proxy opens both subscription streams (server-info + sampling-rules)
					// on connect; either is sufficient signal that the upstream wiring
					// works end-to-end.
					g.Expect(counts["SubscribeServerInfo"]+counts["SubscribeSamplingRules"]).To(
						BeNumerically(">", 0),
						"expected at least one subscription RPC, got %v", counts)
				}, 60*time.Second, pollingInterval).Should(Succeed())
			})

			It("deploys the Signal Control collector and reconfigures the daemonset to forward to it", func() {
				By("verifying the Signal Control collector deployment and service have been created")
				Eventually(func(g Gomega) {
					g.Expect(runAndIgnoreOutput(exec.Command(
						"kubectl", "-n", operatorNamespace, "get", signalControlCollectorNameQualified,
					))).To(Succeed())
					g.Expect(runAndIgnoreOutput(exec.Command(
						"kubectl", "-n", operatorNamespace, "get", signalControlCollectorServiceNameQualified,
					))).To(Succeed())
				}, 60*time.Second, pollingInterval).Should(Succeed())

				By("verifying the Signal Control collector configmap contains the Signal Control components")
				for _, snippet := range signalControlComponentSnippets {
					verifyConfigMapContainsString(
						operatorNamespace, signalControlCollectorConfigMapNameQualified, snippet)
				}

				By("verifying the two producer collectors forward to the Signal Control collector instead")
				verifyDaemonSetCollectorConfigMapContainsString(operatorNamespace, "otlp/signal-control-collector")
				verifyDeploymentCollectorConfigMapContainsString(operatorNamespace, "otlp/signal-control-collector")
				for _, snippet := range signalControlComponentSnippets {
					verifyConfigMapDoesNotContainStrings(
						operatorNamespace, collectorDaemonSetConfigMapNameQualified, snippet)
					verifyConfigMapDoesNotContainStrings(
						operatorNamespace, collectorDeploymentConfigMapNameQualified, snippet)
				}

				By("verifying the Signal Control collector rolls out cleanly")
				Expect(runAndIgnoreOutput(exec.Command(
					"kubectl",
					"-n", operatorNamespace,
					"rollout", "status", signalControlCollectorNameQualified,
					"--timeout=120s",
				))).To(Succeed())

				By("verifying the collector daemonset rolls out cleanly after the Signal Control config change")
				Expect(runAndIgnoreOutput(exec.Command(
					"kubectl",
					"-n", operatorNamespace,
					"rollout", "status", collectorDaemonSetNameQualified,
					"--timeout=120s",
				))).To(Succeed())

				By("verifying zone-aware routing is configured on the Signal Control collector service")
				if kubernetesMajor == 1 && kubernetesMinor < 31 {
					GinkgoWriter.Printf(
						"skipping the spec.trafficDistribution assertions, the field is only enabled by default from "+
							"Kubernetes 1.31 on, server is %d.%d\n", kubernetesMajor, kubernetesMinor)
				} else {
					Eventually(func(g Gomega) {
						trafficDistribution, err := run(exec.Command(
							"kubectl",
							"-n", operatorNamespace,
							"get", signalControlCollectorServiceNameQualified,
							"-o", "jsonpath={.spec.trafficDistribution}",
						), false)
						g.Expect(err).ToNot(HaveOccurred())
						g.Expect(strings.TrimSpace(trafficDistribution)).To(Equal("PreferClose"))
					}, 30*time.Second, pollingInterval).Should(Succeed())

					// The endpoint slice controller writes the zone hints kube-proxy needs only for ready endpoints,
					// so this has to be eventually-consistent even though the rollout has already completed.
					By("verifying every ready endpoint is hinted for its own zone")
					Eventually(func(g Gomega) {
						endpoints, err := run(exec.Command(
							"kubectl",
							"-n", operatorNamespace,
							"get", "endpointslice",
							"-l", "kubernetes.io/service-name="+signalControlCollectorServiceName,
							"-o", "jsonpath={range .items[*].endpoints[?(@.conditions.ready==true)]}"+
								"{.zone}={.hints.forZones[0].name}{\"\\n\"}{end}",
						), false)
						g.Expect(err).ToNot(HaveOccurred())
						pairs := strings.Fields(strings.TrimSpace(endpoints))
						g.Expect(pairs).To(
							HaveLen(signalControlCollectorExpectedReplicas),
							"expected one ready endpoint per replica, got %q", endpoints)
						for _, pair := range pairs {
							zone, hint, found := strings.Cut(pair, "=")
							g.Expect(found).To(BeTrue(), "malformed endpoint entry %q", pair)
							g.Expect(zone).ToNot(BeEmpty(), "endpoint has no zone, is the kind node labelled?")
							g.Expect(hint).To(
								Equal(zone),
								"endpoint in zone %s must be hinted for its own zone, got %q", zone, hint)
						}
					}, 60*time.Second, pollingInterval).Should(Succeed())
				}

				By("verifying the dash0settingsonedgeextension polled the control-plane mock")
				Eventually(func(g Gomega) {
					stored := getStoredControlPlaneRequests(g)
					g.Expect(stored).NotTo(BeNil())
					hasSettingsCall := false
					for _, r := range stored.Requests {
						if r.Method == http.MethodGet && strings.Contains(r.Url, "/api/edge/settings") {
							hasSettingsCall = true
							break
						}
					}
					g.Expect(hasSettingsCall).To(
						BeTrue(),
						"expected at least one GET /api/edge/settings on the control-plane mock, got %v",
						stored.Requests,
					)
				}, 60*time.Second, pollingInterval).Should(Succeed())
			})

			It("applies the component settings of the Dash0SignalControl resource to the Edge Proxy", func() {
				edgeProxyDeployment := operatorHelmReleaseName + "-edge-proxy"
				patchComponents := func(components string) {
					Expect(runAndIgnoreOutput(exec.Command(
						"kubectl",
						"patch",
						"Dash0SignalControl",
						signalControlName,
						"--type",
						"merge",
						"-p",
						`{"spec":{"components":`+components+`}}`,
					))).To(Succeed())
				}
				readEdgeProxyLabel := func(g Gomega) string {
					label, err := run(exec.Command(
						"kubectl",
						"-n", operatorNamespace,
						"get", "deployment", edgeProxyDeployment,
						"-o", "jsonpath={.metadata.labels.e2e-component-label}",
					), false)
					g.Expect(err).ToNot(HaveOccurred())
					return strings.TrimSpace(label)
				}

				By("adding a label for the Edge Proxy deployment to the Dash0SignalControl resource")
				// A label of the deployment (as opposed to a pod label) does not roll out the Edge Proxy pods, which the
				// subsequent specs rely on.
				patchComponents(`{"edgeProxy":{"labels":{"e2e-component-label":"from-resource"}}}`)
				// Removes the settings also if this spec fails, so that they do not leak into the subsequent specs.
				DeferCleanup(func() {
					patchComponents("null")
				})
				Eventually(func(g Gomega) {
					g.Expect(readEdgeProxyLabel(g)).To(Equal("from-resource"))
				}, 60*time.Second, pollingInterval).Should(Succeed())

				By("removing the component settings from the Dash0SignalControl resource")
				patchComponents("null")
				Eventually(func(g Gomega) {
					g.Expect(readEdgeProxyLabel(g)).To(BeEmpty())
				}, 60*time.Second, pollingInterval).Should(Succeed())
			})

			Describe("with a workload sending traces", Ordered, func() {
				BeforeAll(func() {
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesDefault,
						operatorNamespace,
					)
					By("verifying the collector daemonset rolls out cleanly after the Dash0Monitoring config change")
					Expect(runAndIgnoreOutput(exec.Command(
						"kubectl",
						"-n", operatorNamespace,
						"rollout", "status", collectorDaemonSetNameQualified,
						"--timeout=120s",
					))).To(Succeed())
					Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
				})

				AfterAll(func() {
					removeAllTestApplications(applicationUnderTestNamespace)
					undeployDash0MonitoringResource(applicationUnderTestNamespace)
				})

				// One spec, three assertions on the same traffic: the suite-root AfterEach removes all test
				// applications after every spec, so a second It here would find the workload installed by BeforeAll
				// gone. Reinstalling it would cost another full rollout and span-verification cycle for assertions
				// that need exactly the traffic this one already drives.
				It("emits RED metrics, meters the Signal Control pipelines, and marks everything the capabilities see", func() {
					timestampLowerBound := time.Now()
					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)

					By("driving trace activity through the test app")
					verifyThatWorkloadHasBeenInstrumented(
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						testId,
						images,
						"webhook",
					)

					By("verifying the dash0redmetrics connector emitted dash0.spans.red_services")
					// The connector aggregates in memory and exports only on its flush interval, which defaults to
					// 60 seconds. The budget has to cover a full interval plus the lag until the first spans reach
					// the Signal Control collector, whose ticker starts when its pod starts.
					Eventually(func(g Gomega) {
						askTelemetryMatcherForMetricNames(
							g,
							shared.ExpectAtLeastOne,
							[]string{"dash0.spans.red_services"},
							timestampLowerBound,
						)
					}, 180*time.Second, pollingInterval).Should(Succeed())

					// The two halves of metering, neither of which a rendered-config test can cover: that the recorder
					// resolves and its drain pipeline actually exports (the counters), and that every gated component
					// received marked resources (the gate's skip counter staying absent). Neither suffices alone - a
					// misplaced metering processor still counts and still emits, and a pipeline that never ran
					// produces no skips either.
					By("verifying the metering counters and the liveness metric reach the exporter")
					// The recorder holds counters until its flush interval elapses, so this needs a budget comparable
					// to the RED metrics connector's.
					Eventually(func(g Gomega) {
						askTelemetryMatcherForMetricNames(
							g,
							shared.ExpectAtLeastOne,
							[]string{
								"dash0.metering.signal_control.spans",
								"dash0.metering.signal_control.evaluations",
							},
							timestampLowerBound,
						)
					}, 180*time.Second, pollingInterval).Should(Succeed())

					By("verifying no Signal Control component acted on an unmarked resource")
					// The gate publishes this counter only once it has skipped something, so its absence is the pass
					// condition. It is only meaningful after the assertion above, which proves the pipelines ran and
					// exported at all.
					askTelemetryMatcherForMetricNames(
						Default,
						shared.ExpectNoMatches,
						[]string{"otelcol_dash0_edge_gate_skipped_resources"},
						timestampLowerBound,
					)
				})
			})

			It("tears down the Edge Proxy and reverts the collector when the resource is deleted", func() {
				edgeProxyDeployment := operatorHelmReleaseName + "-edge-proxy"

				removeSignalControlResource()

				By("verifying the Edge Proxy deployment is removed")
				Expect(runAndIgnoreOutput(exec.Command(
					"kubectl",
					"-n", operatorNamespace,
					"wait", "--for=delete",
					"deployment/"+edgeProxyDeployment,
					"--timeout=60s",
				))).To(Succeed())

				By("verifying the Edge Proxy service is removed")
				Eventually(func(g Gomega) {
					_, err := run(exec.Command(
						"kubectl", "-n", operatorNamespace, "get", "service", edgeProxyDeployment,
					), false)
					g.Expect(err).To(HaveOccurred())
				}, 30*time.Second, pollingInterval).Should(Succeed())

				By("verifying the Signal Control collector is removed")
				Eventually(func(g Gomega) {
					_, err := run(exec.Command(
						"kubectl", "-n", operatorNamespace, "get", signalControlCollectorNameQualified,
					), false)
					g.Expect(err).To(HaveOccurred())
					_, err = run(exec.Command(
						"kubectl", "-n", operatorNamespace, "get", signalControlCollectorServiceNameQualified,
					), false)
					g.Expect(err).To(HaveOccurred())
				}, 60*time.Second, pollingInterval).Should(Succeed())

				By("verifying the daemonset collector configmap no longer forwards to the Signal Control collector")
				Eventually(func(g Gomega) {
					verifyConfigMapDoesNotContainStrings(operatorNamespace,
						collectorDaemonSetConfigMapNameQualified, "otlp/signal-control-collector")
				}, 60*time.Second, pollingInterval).Should(Succeed())
			})
		})

	}) // end of suite "with the Signal Control feature enabled"

	Context("with Signal Control-only mode enabled", Ordered, func() {
		BeforeAll(func() {
			By("deploying the Dash0 operator in SCE-only mode")
			Expect(deployOperator(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				&startup.OperatorConfigurationValues{
					Endpoint:                   defaultEndpoint,
					ApiEndpoint:                dash0ApiMockServiceBaseUrl,
					Token:                      defaultToken,
					TelemetryCollectionEnabled: false,
				},
				map[string]string{
					"operator.signalControl.enabled": "true",
				},
			)).To(Succeed())

			installDash0ApiMock()
			installControlPlaneMock()
			installDecisionMakerMock()

			deploySignalControlResource(signalControlValues{
				DecisionMakerEndpoint:   decisionMakerMockGrpcEndpoint,
				ControlPlaneApiEndpoint: controlPlaneMockServiceBaseUrl,
			})
		})

		AfterEach(func() {
			cleanupStoredApiRequests()
		})

		AfterAll(func() {
			removeSignalControlResource()
			uninstallDecisionMakerMock()
			uninstallControlPlaneMock()
			uninstallDash0ApiMock()
			undeployOperator(operatorNamespace)
		})

		It("deploys only the Signal Control collector and the Edge Proxy", func() {
			By("verifying the Signal Control collector deployment and service have been created")
			Eventually(func(g Gomega) {
				g.Expect(runAndIgnoreOutput(exec.Command(
					"kubectl", "-n", operatorNamespace, "get", signalControlCollectorNameQualified,
				))).To(Succeed())
				g.Expect(runAndIgnoreOutput(exec.Command(
					"kubectl", "-n", operatorNamespace, "get", signalControlCollectorServiceNameQualified,
				))).To(Succeed())
			}, 60*time.Second, pollingInterval).Should(Succeed())
			Expect(runAndIgnoreOutput(exec.Command(
				"kubectl",
				"-n", operatorNamespace,
				"rollout", "status", signalControlCollectorNameQualified,
				"--timeout=120s",
			))).To(Succeed())

			By("waiting for the Edge Proxy deployment to become available")
			Eventually(func(g Gomega) {
				g.Expect(runAndIgnoreOutput(exec.Command(
					"kubectl",
					"-n", operatorNamespace,
					"wait", "--for=condition=Available",
					"deployment/"+operatorHelmReleaseName+"-edge-proxy",
					"--timeout=30s",
				))).To(Succeed())
			}, 120*time.Second, 2*time.Second).Should(Succeed())

			By("validating that the daemonset collector, the deployment collector and the target allocator do not exist")
			Consistently(func(g Gomega) {
				verifyCollectorDaemonSetIsNotPresent(g)
				verifyCollectorDeploymentIsNotPresent(g)
			}, 20*time.Second, pollingInterval).Should(Succeed())
			verifyThatTargetAllocatorIsNotDeployed(operatorNamespace)
		})

		It("exports telemetry that is sent directly to the Signal Control collector service", func() {
			timestampLowerBound := time.Now()
			metricName := "e2e.sce_only.test_gauge"

			By("sending a metric via OTLP/HTTP to the Signal Control collector service")
			Eventually(func(g Gomega) {
				g.Expect(sendMetricToSignalControlCollector(applicationUnderTestNamespace, metricName)).To(Succeed())
			}, 120*time.Second, 2*time.Second).Should(Succeed())

			By("verifying the metric has been exported")
			Eventually(func(g Gomega) {
				askTelemetryMatcherForMetricNames(
					g,
					shared.ExpectAtLeastOne,
					[]string{metricName},
					timestampLowerBound,
				)
			}, 60*time.Second, pollingInterval).Should(Succeed())
		})

		It("should synchronize a Perses dashboard to the Dash0 API", func() {
			deployDash0MonitoringResourceWithRetry(
				applicationUnderTestNamespace,
				// The monitoring validation webhook rejects instrumentWorkloads.mode=all when telemetry collection is
				// disabled.
				dash0MonitoringValues{
					InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeNone,
				},
				operatorNamespace,
			)
			defer undeployDash0MonitoringResource(applicationUnderTestNamespace)

			deployPersesDashboardResource(applicationUnderTestNamespace, persesDashboardV1Alpha2)
			defer removePersesDashboardResource(applicationUnderTestNamespace, persesDashboardV1Alpha2)

			//nolint:lll
			routeRegex := "/api/dashboards/dash0-operator_.*_default_e2e-test-ns_perses-dashboard-e2e-test-v1alpha2\\?dataset=default"

			By("verifying the dashboard has been synchronized to the Dash0 API via PUT")
			req := fetchCapturedApiRequest(routeRegex, 0)
			Expect(req.Method).To(Equal("PUT"))
			Expect(req.Url).To(MatchRegexp(routeRegex))
			Expect(req.Body).ToNot(BeNil())
			Expect(*req.Body).To(ContainSubstring("This is a test dashboard."))
			verifyApiSyncRequest(req)
		})
	}) // end of suite "with Signal Control-only mode enabled"

	Context("with the agent0-connector enabled", Ordered, func() {
		var pseudoClusterUid string

		BeforeAll(func() {
			By("installing the outbound-connector mock")
			installOutboundConnectorMock()

			pseudoClusterUid = determinePseudoClusterUid()

			By("deploying the Dash0 operator with the agent0-connector enabled")
			deployOperatorWithDefaultAutoOperationConfiguration(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				false,
				map[string]string{
					"operator.kubectlConnector.enabled":       "true",
					"operator.kubectlConnector.serverAddress": outboundConnectorMockGrpcEndpoint,
					"operator.kubectlConnector.token":         agent0ConnectorDummyToken,
					"operator.kubectlConnector.insecure":      "true",
				},
			)
		})

		AfterAll(func() {
			undeployOperator(operatorNamespace)
			uninstallOutboundConnectorMock()
		})

		It("establishes the command request stream and executes a kubectl command", func() {
			waitForAgent0ConnectorDeploymentToBecomeAvailable()

			verifyAgent0ConnectorIsReportedAsDeployed(dash0OperatorConfigurationResourceAutomaticallyManagedName)

			By("verifying the agent0-connector subscribes with the expected client ID and authorization token")
			Eventually(func(g Gomega) {
				clients := fetchOutboundConnectorMockClients(g)
				g.Expect(clients).To(HaveLen(1), "expected exactly one connected client, got %v", clients)
				g.Expect(clients[0].ClientID).To(
					Equal(pseudoClusterUid),
					"client ID should be the pseudo cluster UID (kube-system namespace UID)")
				g.Expect(clients[0].Authorization).To(
					Equal("Bearer "+agent0ConnectorDummyToken),
					"authorization should be the Helm-configured token, prefixed with \"Bearer \"")
			}, 90*time.Second, pollingInterval).Should(Succeed())

			By("triggering a \"kubectl get namespaces\" command request")
			var requestId string
			Eventually(func(g Gomega) {
				requestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"get", "namespaces"},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())

			By("verifying the expected command response is received by the outbound-connector mock")
			Eventually(func(g Gomega) {
				response := findOutboundConnectorMockCommandResponse(g, requestId)
				g.Expect(response.Timeout).To(BeFalse())
				g.Expect(response.ExitCode).To(
					BeEquivalentTo(0),
					"kubectl get namespaces should succeed; stderr was: %s", response.Stderr)
				g.Expect(response.Stdout).To(
					ContainSubstring("kube-system"),
					"stdout should list the kube-system namespace")
				g.Expect(response.Stdout).To(
					ContainSubstring("default"),
					"stdout should list the default namespace")
				g.Expect(response.Stdout).To(
					ContainSubstring(operatorNamespace),
					"stdout should list the operator namespace")
			}, 90*time.Second, pollingInterval).Should(Succeed())
		})

		It("redacts the Dash0 auth token from a command response containing a Dash0 custom resource", func() {
			By("triggering a \"kubectl get dash0operatorconfigurations -o yaml\" command request")
			var requestId string
			Eventually(func(g Gomega) {
				requestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"get", "dash0operatorconfigurations", "-o", "yaml"},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())

			By("verifying the auth token has been redacted from the command response")
			Eventually(func(g Gomega) {
				response := findOutboundConnectorMockCommandResponse(g, requestId)
				g.Expect(response.ExitCode).To(
					BeEquivalentTo(0),
					"kubectl get dash0operatorconfigurations should succeed; stderr was: %s", response.Stderr)
				g.Expect(response.Stdout).To(
					ContainSubstring("kind: Dash0OperatorConfiguration"),
					"stdout should contain the operator configuration resource")
				g.Expect(response.Stdout).To(
					ContainSubstring("token: (redacted)"),
					"the auth token should have been replaced with the redaction placeholder")
				g.Expect(response.Stdout).ToNot(
					ContainSubstring(defaultToken),
					"the auth token should not occur anywhere in the response")
			}, 90*time.Second, pollingInterval).Should(Succeed())
		})

		It("redacts the environment variable values from a command response containing a workload resource", func() {
			deploymentName := "env-var-redaction-test"
			literalValues := []string{
				"a-plain-value",
				"super-secret-token-value",
				"https://example.com/webhook?auth=secret",
			}

			By("deploying a deployment with environment variables")
			deploymentYaml := fmt.Sprintf(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: %s
  namespace: %s
spec:
  replicas: 1
  selector:
    matchLabels:
      app: %s
  template:
    metadata:
      labels:
        app: %s
    spec:
      containers:
      - name: test-container
        image: does-not-need-to-start:latest
        env:
        - name: PLAIN_VALUE
          value: "%s"
        - name: SECRET_TOKEN
          value: "%s"
        - name: WEBHOOK_URL
          value: "%s"
        - name: EMPTY_VALUE
          value: ""
        - name: FROM_FIELD_REF
          valueFrom:
            fieldRef:
              fieldPath: metadata.name
`,
				deploymentName,
				applicationUnderTestNamespace,
				deploymentName,
				deploymentName,
				literalValues[0],
				literalValues[1],
				literalValues[2],
			)
			applyCmd := exec.Command("kubectl", "apply", "-f", "-")
			applyCmd.Stdin = strings.NewReader(deploymentYaml)
			Expect(runAndIgnoreOutput(applyCmd)).To(Succeed())
			DeferCleanup(func() {
				_ = runAndIgnoreOutput(exec.Command(
					"kubectl",
					"-n", applicationUnderTestNamespace,
					"delete", "deployment", deploymentName,
					"--ignore-not-found",
				))
			})

			By("triggering a \"kubectl get deployments -o yaml\" command request")
			var requestId string
			Eventually(func(g Gomega) {
				requestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"get", "deployments", "-n", applicationUnderTestNamespace, "-o", "yaml"},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())

			var response *outboundConnectorMockCommandResponse
			By("verifying the environment variable values have been redacted from the command response")
			Eventually(func(g Gomega) {
				response = findOutboundConnectorMockCommandResponse(g, requestId)
				g.Expect(response).ToNot(BeNil())
				g.Expect(response.ExitCode).To(
					BeEquivalentTo(0),
					"kubectl get deployments should succeed; stderr was: %s", response.Stderr)
			}, 90*time.Second, pollingInterval).Should(Succeed())

			expectedRedactedEnvVars := func(fieldRefApiVersion string) []corev1.EnvVar {
				return []corev1.EnvVar{
					{Name: "PLAIN_VALUE", Value: "(redacted)"},
					{Name: "SECRET_TOKEN", Value: "(redacted)"},
					{Name: "WEBHOOK_URL", Value: "(redacted)"},
					// an empty value holds no credential and is left as it is
					{Name: "EMPTY_VALUE", Value: ""},
					// a value sourced via valueFrom is left untouched
					{Name: "FROM_FIELD_REF", ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							APIVersion: fieldRefApiVersion,
							FieldPath:  "metadata.name",
						},
					}},
				}
			}

			var deploymentList appsv1.DeploymentList
			Expect(yaml.Unmarshal([]byte(response.Stdout), &deploymentList)).To(
				Succeed(),
				"the response should be parsable as a deployment list; stdout was: %s", response.Stdout)
			deploymentIdx := slices.IndexFunc(deploymentList.Items, func(deployment appsv1.Deployment) bool {
				return deployment.Name == deploymentName
			})
			Expect(deploymentIdx).ToNot(
				BeNumerically("<", 0),
				"the response should contain the deployment %s", deploymentName)
			deployment := deploymentList.Items[deploymentIdx]
			Expect(deployment.Spec.Template.Spec.Containers).To(HaveLen(1))
			Expect(deployment.Spec.Template.Spec.Containers[0].Env).To(Equal(expectedRedactedEnvVars("v1")))

			// kubectl apply stores a full copy of the resource in this annotation, which carries the environment
			// variable values a second time.
			lastAppliedConfiguration, hasAnnotation :=
				deployment.Annotations["kubectl.kubernetes.io/last-applied-configuration"]
			Expect(hasAnnotation).To(
				BeTrue(),
				"the embedded copy of the resource should be part of the response")
			var embeddedDeployment appsv1.Deployment
			Expect(json.Unmarshal([]byte(lastAppliedConfiguration), &embeddedDeployment)).To(
				Succeed(),
				"the embedded copy should be parsable as a deployment; it was: %s", lastAppliedConfiguration)
			Expect(embeddedDeployment.Spec.Template.Spec.Containers).To(HaveLen(1))
			Expect(embeddedDeployment.Spec.Template.Spec.Containers[0].Env).To(Equal(expectedRedactedEnvVars("")))

			for _, literalValue := range literalValues {
				Expect(response.Stdout).ToNot(
					ContainSubstring(literalValue),
					"the value %s should not occur anywhere in the response", literalValue)
			}
		})

		DescribeTable("denies/allows access to resource types depending on agent0-connector's cluster role",
			// A non-empty forbiddenResourceType means the request must be rejected by RBAC, and names the resource type
			// the rejection has to refer to.
			func(arguments []string, forbiddenResourceType string) {
				expectAllowed := forbiddenResourceType == ""
				commandLine := "kubectl " + strings.Join(arguments, " ")
				By(fmt.Sprintf("triggering a command request with \"%s\"", commandLine))
				var requestId string
				Eventually(func(g Gomega) {
					requestId = triggerOutboundConnectorMockCommandRequest(
						g,
						pseudoClusterUid,
						"kubectl",
						arguments,
					)
				}, 30*time.Second, pollingInterval).Should(Succeed())

				if expectAllowed {
					By("verifying the Kubernetes API server accepted the request")
					Eventually(func(g Gomega) {
						response := findOutboundConnectorMockCommandResponse(g, requestId)
						g.Expect(response.ExitCode).To(
							BeEquivalentTo(0),
							"\"%s\" should have succeeded; stderr was: %s", commandLine, response.Stderr)
						g.Expect(response.Stderr).ToNot(ContainSubstring("is forbidden"))
					}, 90*time.Second, pollingInterval).Should(Succeed())
				} else {
					By("verifying the Kubernetes API server rejected the request")
					Eventually(func(g Gomega) {
						response := findOutboundConnectorMockCommandResponse(g, requestId)
						g.Expect(response.ExitCode).ToNot(
							BeEquivalentTo(0),
							"\"%s\" should have failed; stdout was: %s", commandLine, response.Stdout)
						g.Expect(response.Stderr).To(
							ContainSubstring("%s is forbidden", forbiddenResourceType),
							"the request for %s should have been rejected by RBAC; stderr was: %s",
							forbiddenResourceType,
							response.Stderr)
					}, 90*time.Second, pollingInterval).Should(Succeed())
				}
			},
			Entry("denies secrets", []string{"get", "secrets", "--all-namespaces"}, "secrets"),
			Entry("denies config maps", []string{"get", "configmaps", "--all-namespaces"}, "configmaps"),
			Entry("allows pods", []string{"get", "pods", "--all-namespaces"}, ""),
			Entry("allows deployments", []string{"get", "deployments", "--all-namespaces"}, ""),
			Entry("allows auth can-i", []string{"auth", "can-i", "get", "pods"}, ""),
			Entry("allows auth can-i --list", []string{"auth", "can-i", "--list"}, ""),
		)
	}) // end of suite "with the agent0-connector enabled"

	Context("with the agent0-connector enabled, a manually managed operator configuration resource, and additional "+
		"cluster role rules", Ordered, func() {
		var pseudoClusterUid string

		BeforeAll(func() {
			By("installing the outbound-connector mock")
			installOutboundConnectorMock()

			pseudoClusterUid = determinePseudoClusterUid()

			By("deploying the Dash0 operator with the agent0-connector enabled and additional cluster role rules, " +
				"but without an operator configuration resource")
			deployOperatorWithoutAutoOperationConfiguration(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				map[string]string{
					"operator.kubectlConnector.enabled":       "true",
					"operator.kubectlConnector.serverAddress": outboundConnectorMockGrpcEndpoint,
					"operator.kubectlConnector.token":         agent0ConnectorDummyToken,
					"operator.kubectlConnector.insecure":      "true",

					// The additional rules are added to the default rules: they grant read access to config maps,
					// which the default rules deliberately exclude.
					"operator.kubectlConnector.clusterRole.additionalRules[0].apiGroups[0]": "",
					"operator.kubectlConnector.clusterRole.additionalRules[0].resources":    "{configmaps}",
					"operator.kubectlConnector.clusterRole.additionalRules[0].verbs":        "{get,list}",
				},
			)

			// The agent0-connector is independent of telemetry collection, so this suite does not deploy collectors.
			By("deploying the Dash0 operator configuration resource manually")
			deployDash0OperatorConfigurationResource(dash0OperatorConfigurationValues{
				SelfMonitoringEnabled:      false,
				Endpoint:                   defaultEndpoint,
				Token:                      defaultToken,
				ApiEndpoint:                dash0ApiMockServiceBaseUrl,
				ClusterName:                e2eKubernetesContext,
				TelemetryCollectionEnabled: false,
			}, operatorNamespace, operatorHelmChart)
		})

		AfterAll(func() {
			undeployDash0OperatorConfigurationResource()
			undeployOperator(operatorNamespace)
			uninstallOutboundConnectorMock()
		})

		verifyDefaultAndAdditionalRulesAreGranted := func() {
			// namespaces are granted by the default rules, config maps by the additional rules.
			verifyAgent0ConnectorCommandIsAllowedByRbac(
				pseudoClusterUid, []string{"get", "namespaces"}, "kube-system")
			verifyAgent0ConnectorCommandIsAllowedByRbac(
				pseudoClusterUid, []string{"get", "configmaps", "--all-namespaces"}, rootCaConfigMapName)
			verifyAgent0ConnectorCommandIsForbiddenByRbac(
				pseudoClusterUid, []string{"get", "secrets", "--all-namespaces"}, "secrets")
		}

		It("grants the default rules plus the additional rules, removes the agent0-connector when the operator "+
			"configuration resource opts out, and redeploys it when the opt-out is revoked", func() {
			waitForAgent0ConnectorDeploymentToBecomeAvailable()
			verifyAgent0ConnectorIsReportedAsDeployed(dash0OperatorConfigurationResourceManuallyManagedName)
			verifyDefaultAndAdditionalRulesAreGranted()

			By("opting out of the agent0-connector via the operator configuration resource")
			updateOperatorConfigurationAgent0ConnectorEnabled(
				dash0OperatorConfigurationResourceManuallyManagedName, false)

			verifyAgent0ConnectorResourcesDoNotExist()
			verifyAgent0ConnectorIsReportedAsDisabled(dash0OperatorConfigurationResourceManuallyManagedName)

			By("revoking the opt-out via the operator configuration resource")
			updateOperatorConfigurationAgent0ConnectorEnabled(
				dash0OperatorConfigurationResourceManuallyManagedName, true)

			waitForAgent0ConnectorDeploymentToBecomeAvailable()
			verifyAgent0ConnectorIsReportedAsDeployed(dash0OperatorConfigurationResourceManuallyManagedName)
			verifyDefaultAndAdditionalRulesAreGranted()
		})
	}) // end of suite "with the agent0-connector enabled, a manually managed operator configuration resource, and
	// additional cluster role rules"

	Context("with the synthetics-worker enabled and a manually managed operator configuration resource", Ordered, func() {
		BeforeAll(func() {
			By("installing the outbound-connector mock")
			installOutboundConnectorMock()

			By("deploying the Dash0 operator with the synthetics-worker enabled, but without an operator " +
				"configuration resource")
			deployOperatorWithoutAutoOperationConfiguration(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				map[string]string{
					"operator.syntheticsWorker.enabled":       "true",
					"operator.syntheticsWorker.serverAddress": outboundConnectorMockGrpcEndpoint,
					"operator.syntheticsWorker.insecure":      "true",
				},
			)

			// This suite configures the instances directly on a manually managed operator configuration resource; the
			// synthetics-worker is also independent of telemetry collection, so this suite does not deploy collectors.
			By("deploying the Dash0 operator configuration resource manually")
			deployDash0OperatorConfigurationResource(dash0OperatorConfigurationValues{
				SelfMonitoringEnabled:      false,
				Endpoint:                   defaultEndpoint,
				Token:                      defaultToken,
				ApiEndpoint:                dash0ApiMockServiceBaseUrl,
				ClusterName:                e2eKubernetesContext,
				TelemetryCollectionEnabled: false,
				SyntheticsWorkerLocationId: syntheticsWorkerLocationId,
				SyntheticsWorkerToken:      syntheticsWorkerToken,
			}, operatorNamespace, operatorHelmChart)
		})

		AfterAll(func() {
			undeployDash0OperatorConfigurationResource()
			undeployOperator(operatorNamespace)
			uninstallOutboundConnectorMock()
		})

		It("deploys the synthetics-worker, and removes/redeploys it as the operator configuration resource opts "+
			"out and back in", func() {
			waitForSyntheticsWorkerDeploymentToBecomeAvailable(syntheticsWorkerLocationId)
			verifySyntheticsWorkerIsReportedAsDeployed(dash0OperatorConfigurationResourceManuallyManagedName)
			workerId := verifySyntheticsWorkerIsConnectedToOutboundConnectorMock(
				syntheticsWorkerLocationId, syntheticsWorkerToken, "")
			verifySyntheticsWorkerExecutesHttpCheck(syntheticsWorkerLocationId, workerId)

			By("opting out of the synthetics-worker via the operator configuration resource")
			updateOperatorConfigurationSyntheticsWorkerEnabled(
				dash0OperatorConfigurationResourceManuallyManagedName, false)

			verifySyntheticsWorkerResourcesDoNotExist(syntheticsWorkerLocationId)
			verifySyntheticsWorkerIsReportedAsDisabled(dash0OperatorConfigurationResourceManuallyManagedName)
			verifySyntheticsWorkerIsNotConnectedToOutboundConnectorMock(syntheticsWorkerLocationId)

			By("revoking the opt-out via the operator configuration resource")
			updateOperatorConfigurationSyntheticsWorkerEnabled(
				dash0OperatorConfigurationResourceManuallyManagedName, true)

			waitForSyntheticsWorkerDeploymentToBecomeAvailable(syntheticsWorkerLocationId)
			verifySyntheticsWorkerIsReportedAsDeployed(dash0OperatorConfigurationResourceManuallyManagedName)
			redeployedWorkerId := verifySyntheticsWorkerIsConnectedToOutboundConnectorMock(
				syntheticsWorkerLocationId, syntheticsWorkerToken, workerId)
			verifySyntheticsWorkerExecutesHttpCheck(syntheticsWorkerLocationId, redeployedWorkerId)
		})
	}) // end of suite "with the synthetics-worker enabled and a manually managed operator configuration resource"

	Context("with synthetics-worker browser checks enabled", Ordered, func() {
		BeforeAll(func() {
			By("installing the outbound-connector mock")
			installOutboundConnectorMock()

			By("deploying the Dash0 operator with synthetics-worker browser checks enabled")
			deployOperatorWithoutAutoOperationConfiguration(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				map[string]string{
					"operator.syntheticsWorker.enabled":               "true",
					"operator.syntheticsWorker.serverAddress":         outboundConnectorMockGrpcEndpoint,
					"operator.syntheticsWorker.insecure":              "true",
					"operator.syntheticsWorker.browserChecks.enabled": "true",
				},
			)

			By("deploying the Dash0 operator configuration resource with a browser checks instance")
			deployDash0OperatorConfigurationResource(dash0OperatorConfigurationValues{
				SelfMonitoringEnabled:        false,
				Endpoint:                     defaultEndpoint,
				Token:                        defaultToken,
				ApiEndpoint:                  dash0ApiMockServiceBaseUrl,
				ClusterName:                  e2eKubernetesContext,
				TelemetryCollectionEnabled:   false,
				SyntheticsWorkerLocationId:   syntheticsWorkerLocationId,
				SyntheticsWorkerToken:        syntheticsWorkerToken,
				SyntheticsWorkerBrowserSlots: 1,
			}, operatorNamespace, operatorHelmChart)
		})

		AfterAll(func() {
			undeployDash0OperatorConfigurationResource()
			undeployOperator(operatorNamespace)
			uninstallOutboundConnectorMock()
		})

		It("deploys a synthetics-worker that starts its browser host without privilege escalation, and still "+
			"executes HTTP checks", func() {
			waitForSyntheticsWorkerDeploymentToBecomeAvailable(syntheticsWorkerLocationId)
			verifySyntheticsWorkerRunsWithBrowserCheckPrivileges(syntheticsWorkerLocationId)
			verifySyntheticsWorkerBrowserHostIsUp(syntheticsWorkerLocationId)
			workerId := verifySyntheticsWorkerIsConnectedToOutboundConnectorMock(
				syntheticsWorkerLocationId, syntheticsWorkerToken, "")
			verifySyntheticsWorkerExecutesHttpCheck(syntheticsWorkerLocationId, workerId)
		})
	}) // end of suite "with synthetics-worker browser checks enabled"

	Context("with the agent0-connector, a custom cluster role and command allowlist", Ordered, func() {
		var pseudoClusterUid string

		BeforeAll(func() {
			By("installing the outbound-connector mock")
			installOutboundConnectorMock()

			pseudoClusterUid = determinePseudoClusterUid()

			By("deploying a config map holding a credential")
			applyConfigMapCmd := exec.Command("kubectl", "apply", "-f", "-")
			applyConfigMapCmd.Stdin = strings.NewReader(configMapWithCredentialManifest)
			Expect(runAndIgnoreOutput(applyConfigMapCmd)).To(Succeed())

			By("deploying the Dash0 operator with a custom cluster role and a custom command allowlist for the " +
				"agent0-connector")
			deployOperatorWithDefaultAutoOperationConfiguration(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				false,
				map[string]string{
					"operator.kubectlConnector.enabled":       "true",
					"operator.kubectlConnector.serverAddress": outboundConnectorMockGrpcEndpoint,
					"operator.kubectlConnector.token":         agent0ConnectorDummyToken,
					"operator.kubectlConnector.insecure":      "true",

					// The custom rules replace the operator's default rules entirely: they grant read access to config
					// maps and pod logs, which the default rules deliberately exclude, and they do not grant access to
					// namespaces, which the default rules do cover.
					"operator.kubectlConnector.clusterRole.rules[0].apiGroups[0]": "",
					"operator.kubectlConnector.clusterRole.rules[0].resources":    "{configmaps}",
					"operator.kubectlConnector.clusterRole.rules[0].verbs":        "{get,list}",
					// "get" for the required API discovery URLs (/api, /apis, /openapi/v3, ...) is usually granted automatically
					// via the group system:authenticated/cluster role binding system:discovery cluster, so this is not necessary
					// in most clusters, but it also does not hurt to set this anyway.
					"operator.kubectlConnector.clusterRole.rules[1].nonResourceURLs": "{/api,/api/*,/apis,/apis/*," +
						"/healthz,/livez,/openapi,/openapi/*,/readyz,/version,/version/}",
					"operator.kubectlConnector.clusterRole.rules[1].verbs":        "{get}",
					"operator.kubectlConnector.clusterRole.rules[2].apiGroups[0]": "",
					"operator.kubectlConnector.clusterRole.rules[2].resources":    "{pods}",
					"operator.kubectlConnector.clusterRole.rules[2].verbs":        "{get,list}",
					"operator.kubectlConnector.clusterRole.rules[3].apiGroups[0]": "",
					"operator.kubectlConnector.clusterRole.rules[3].resources":    "{pods/log}",
					"operator.kubectlConnector.clusterRole.rules[3].verbs":        "{get}",
					// Events are granted so that the allowlist, not RBAC, is what keeps "kubectl events" from being executed.
					"operator.kubectlConnector.clusterRole.rules[4].apiGroups[0]": "",
					"operator.kubectlConnector.clusterRole.rules[4].resources":    "{events}",
					"operator.kubectlConnector.clusterRole.rules[4].verbs":        "{get,list}",

					// Helm merges these values into the default allowlist, all other kubectl commands keep their
					// default setting.
					"operator.kubectlConnector.allowedKubectlCommands.logs":         "true",
					"operator.kubectlConnector.allowedKubectlCommands.cluster-info": "false",
				},
			)
		})

		AfterAll(func() {
			undeployOperator(operatorNamespace)
			uninstallOutboundConnectorMock()
			Expect(runAndIgnoreOutput(exec.Command(
				"kubectl",
				"delete", "configmap", credentialConfigMapName,
				"-n", "default",
				"--ignore-not-found",
			))).To(Succeed())
		})

		It("grants the custom rules and not the default rules, and only allows the configured kubectl commands", func() {
			waitForAgent0ConnectorDeploymentToBecomeAvailable()

			verifyAgent0ConnectorIsReportedAsDeployed(dash0OperatorConfigurationResourceAutomaticallyManagedName)

			By("verifying the agent0-connector has connected to the outbound-connector mock")
			Eventually(func(g Gomega) {
				clients := fetchOutboundConnectorMockClients(g)
				g.Expect(clients).To(HaveLen(1), "expected exactly one connected client, got %v", clients)
				g.Expect(clients[0].ClientID).To(Equal(pseudoClusterUid))
			}, 90*time.Second, pollingInterval).Should(Succeed())

			By("triggering a command request for the resource type the custom cluster role grants access to")
			var allowedRequestId string
			Eventually(func(g Gomega) {
				allowedRequestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"get", "configmaps", "--all-namespaces"},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())

			By("verifying the custom cluster role widened the agent0-connector's access to that resource type")
			Eventually(func(g Gomega) {
				response := findOutboundConnectorMockCommandResponse(g, allowedRequestId)
				g.Expect(response.ExitCode).To(
					BeEquivalentTo(0),
					"\"kubectl get configmaps\" should have succeeded; stderr was: %s",
					response.Stderr,
				)
				g.Expect(response.Stderr).ToNot(ContainSubstring("is forbidden"))
				g.Expect(response.Stdout).To(
					ContainSubstring(rootCaConfigMapName),
					"stdout should list the root CA config map, which the API server creates in every namespace")
			}, 90*time.Second, pollingInterval).Should(Succeed())

			By("triggering a command request for the content of a config map")
			var contentRequestId string
			Eventually(func(g Gomega) {
				contentRequestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"get", "configmap", rootCaConfigMapName, "-n", "kube-system", "-o", "yaml"},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())

			By("verifying the agent0-connector returned the content of the config map")
			Eventually(func(g Gomega) {
				response := findOutboundConnectorMockCommandResponse(g, contentRequestId)
				g.Expect(response.ExitCode).To(
					BeEquivalentTo(0),
					"\"kubectl get configmap %s -o yaml\" should have succeeded; stderr was: %s",
					rootCaConfigMapName,
					response.Stderr,
				)
				g.Expect(response.Stdout).To(
					ContainSubstring("BEGIN CERTIFICATE"),
					"stdout should contain the content of the config map, not only its metadata")
			}, 90*time.Second, pollingInterval).Should(Succeed())

			By("triggering a command request for the content of a config map holding a credential")
			var credentialRequestId string
			Eventually(func(g Gomega) {
				credentialRequestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"get", "configmap", credentialConfigMapName, "-n", "default", "-o", "yaml"},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())

			By("verifying the agent0-connector redacted the credential from the config map")
			Eventually(func(g Gomega) {
				response := findOutboundConnectorMockCommandResponse(g, credentialRequestId)
				g.Expect(response.ExitCode).To(
					BeEquivalentTo(0),
					"\"kubectl get configmap %s -o yaml\" should have succeeded; stderr was: %s",
					credentialConfigMapName,
					response.Stderr,
				)
				// The config map was applied, so the response carries the credential twice: in the data and in the
				// copy of the config map that kubectl leaves in the last-applied-configuration annotation. Neither may
				// survive.
				g.Expect(response.Stdout).ToNot(
					ContainSubstring(configMapCredentialValue),
					"the export header value of the config map should have been redacted, in its data as well as in "+
						"the copy of it in the last-applied-configuration annotation")
				g.Expect(response.Stdout).To(
					ContainSubstring("last-applied-configuration"),
					"stdout should carry the annotation, otherwise the assertion above proves nothing about it")
				g.Expect(response.Stdout).To(
					ContainSubstring("(redacted)"),
					"stdout should carry the redaction placeholder in place of the header value")
				g.Expect(response.Stdout).To(
					ContainSubstring("example.com:4317"),
					"the rest of the config map should stay readable")
			}, 90*time.Second, pollingInterval).Should(Succeed())

			By("triggering a command request for namespaces, which the default rules would have allowed but the custom " +
				"rules do not")
			var forbiddenRequestId string
			Eventually(func(g Gomega) {
				forbiddenRequestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"get", "namespaces"},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())

			By("verifying the custom cluster role replaced the default rules instead of extending them")
			Eventually(func(g Gomega) {
				response := findOutboundConnectorMockCommandResponse(g, forbiddenRequestId)
				g.Expect(response.ExitCode).ToNot(
					BeEquivalentTo(0),
					"\"kubectl get namespaces\" should have failed; stdout was: %s", response.Stdout)
				g.Expect(response.Stderr).To(
					ContainSubstring("namespaces is forbidden"),
					"the request for namespaces should have been rejected by RBAC; stderr was: %s", response.Stderr)
			}, 90*time.Second, pollingInterval).Should(Succeed())

			By("determining the name of the outbound-connector mock pod")
			outboundConnectorMockPodName, err := run(exec.Command(
				"kubectl",
				"get", "pods",
				"-n", outboundConnectorMockNamespace,
				"-l", "app=outbound-connector-mock-app",
				"-o", "jsonpath={.items[0].metadata.name}",
			), false)
			Expect(err).ToNot(HaveOccurred())
			outboundConnectorMockPodName = strings.TrimSpace(outboundConnectorMockPodName)
			Expect(outboundConnectorMockPodName).ToNot(BeEmpty())

			By("triggering a \"kubectl logs\" command request, which the custom command allowlist enables")
			var logsRequestId string
			Eventually(func(g Gomega) {
				logsRequestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"logs", outboundConnectorMockPodName, "-n", outboundConnectorMockNamespace},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())

			By("verifying the agent0-connector returned the logs of the pod")
			Eventually(func(g Gomega) {
				response := findOutboundConnectorMockCommandResponse(g, logsRequestId)
				g.Expect(response.ExitCode).To(
					BeEquivalentTo(0),
					"\"kubectl logs %s\" should have succeeded; stderr was: %s",
					outboundConnectorMockPodName,
					response.Stderr,
				)
				g.Expect(response.Stdout).To(
					ContainSubstring("outbound-connector-mock gRPC server listening on"),
					"stdout should contain the startup log line of the outbound-connector mock")
			}, 90*time.Second, pollingInterval).Should(Succeed())

			By("triggering a \"kubectl cluster-info\" command request, which the custom command allowlist disables")
			var clusterInfoRequestId string
			Eventually(func(g Gomega) {
				clusterInfoRequestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"cluster-info"},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())

			By("verifying the agent0-connector rejected the disabled kubectl command")
			Eventually(func(g Gomega) {
				response := findOutboundConnectorMockCommandResponse(g, clusterInfoRequestId)
				g.Expect(response.ExitCode).ToNot(
					BeEquivalentTo(0),
					"\"kubectl cluster-info\" should have been rejected; stdout was: %s", response.Stdout)
				g.Expect(response.Stdout).To(BeEmpty())
				g.Expect(response.Stderr).To(Equal(
					"dash0 agent0-connector rejected the command: the kubectl command \"cluster-info\" has been " +
						"disabled in the configuration of the agent0-connector (via the Helm value " +
						"operator.kubectlConnector.allowedKubectlCommands, or " +
						"spec.components.kubectlConnector.allowedKubectlCommands of the Dash0OperatorConfiguration " +
						"resource), the only allowed kubectl commands are " +
						"\"api-resources\", \"api-versions\", \"auth\", \"explain\", \"get\", \"logs\", \"top\" " +
						"and \"version\"",
				))
			}, 90*time.Second, pollingInterval).Should(Succeed())

			// Regression tests for inconsistencies between kubectl's cobra based parsing and agent0-connector's parsing.
			By("triggering a \"kubectl describe\" command request hidden behind a grouped shorthand")
			var hiddenDescribeRequestId string
			Eventually(func(g Gomega) {
				hiddenDescribeRequestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"-An", "describe", "version", "configmaps"},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())
			By("verifying the agent0-connector rejects the hidden \"kubectl describe\"")
			Eventually(func(g Gomega) {
				response := findOutboundConnectorMockCommandResponse(g, hiddenDescribeRequestId)
				g.Expect(response.Stdout).ToNot(
					ContainSubstring(configMapCredentialValue),
					"the unredacted output of \"kubectl describe\" must not be returned")
				g.Expect(response.ExitCode).ToNot(
					BeEquivalentTo(0),
					"\"kubectl -An describe version configmaps\" should have been rejected; stdout was: %s",
					response.Stdout,
				)
				g.Expect(response.Stdout).To(BeEmpty())
				g.Expect(response.Stderr).To(Equal(
					"dash0 agent0-connector rejected the command: \"kubectl describe\" is not supported, because its " +
						"output cannot be redacted reliably; read the resource with \"kubectl get ... -o yaml\" or " +
						"\"-o json\" instead",
				))
			}, 90*time.Second, pollingInterval).Should(Succeed())
			By("triggering a \"kubectl get\" command request hidden behind a grouped shorthand")
			var hiddenGetRequestId string
			Eventually(func(g Gomega) {
				hiddenGetRequestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"-An", "get", "version", "configmaps", "-o", "yaml"},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())
			By("verifying the agent0-connector detected the hidden configmap get and redacted its response")
			Eventually(func(g Gomega) {
				response := findOutboundConnectorMockCommandResponse(g, hiddenGetRequestId)
				g.Expect(response.ExitCode).To(
					BeEquivalentTo(0),
					"\"kubectl -An get version configmaps -o yaml\" should have succeeded; stderr was: %s",
					response.Stderr,
				)
				g.Expect(response.Stdout).ToNot(
					ContainSubstring(configMapCredentialValue),
					"the credential in the config map should have been redacted")
				g.Expect(response.Stderr).ToNot(ContainSubstring(configMapCredentialValue))
				g.Expect(response.Stdout).To(
					ContainSubstring("(redacted)"),
					"stdout should carry the redaction placeholder in place of the header value")
				g.Expect(response.Stdout).To(
					ContainSubstring("example.com:4317"),
					"the rest of the config map should stay readable")
			}, 90*time.Second, pollingInterval).Should(Succeed())
			By("triggering a \"kubectl events\" command request hidden behind a grouped shorthand")
			var hiddenEventsRequestId string
			Eventually(func(g Gomega) {
				hiddenEventsRequestId = triggerOutboundConnectorMockCommandRequest(
					g,
					pseudoClusterUid,
					"kubectl",
					[]string{"-An", "events", "version"},
				)
			}, 30*time.Second, pollingInterval).Should(Succeed())
			By("verifying the agent0-connector rejected the hidden \"kubectl events\"")
			Eventually(func(g Gomega) {
				response := findOutboundConnectorMockCommandResponse(g, hiddenEventsRequestId)
				g.Expect(response.ExitCode).ToNot(
					BeEquivalentTo(0),
					"\"kubectl -An events version\" should have been rejected; stdout was: %s", response.Stdout)
				g.Expect(response.Stdout).To(BeEmpty())
				g.Expect(response.Stderr).To(Equal(
					"dash0 agent0-connector rejected the command: the kubectl command \"events\" has been " +
						"disabled in the configuration of the agent0-connector (via the Helm value " +
						"operator.kubectlConnector.allowedKubectlCommands, or " +
						"spec.components.kubectlConnector.allowedKubectlCommands of the Dash0OperatorConfiguration " +
						"resource), the only allowed kubectl commands are " +
						"\"api-resources\", \"api-versions\", \"auth\", \"explain\", \"get\", \"logs\", \"top\" " +
						"and \"version\"",
				))
			}, 90*time.Second, pollingInterval).Should(Succeed())
		})
	}) // end of suite "with the agent0-connector, a custom cluster role and a custom command allowlist"

	Context("with an existing operator deployment without an operation configuration resource", func() {
		BeforeAll(func() {
			By("deploying the Dash0 operator")
			deployOperatorWithoutAutoOperationConfiguration(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				nil,
			)
		})

		AfterAll(func() {
			undeployDash0MonitoringResource(applicationUnderTestNamespace)
			undeployOperator(operatorNamespace)
		})

		It("should not deploy the collectors even if there's a monitoring resource", func() {

			deployDash0MonitoringResourceWithRetry(
				applicationUnderTestNamespace,
				dash0MonitoringValuesWithExport,
				operatorNamespace,
			)

			verifyThatCollectorIsNotPresentConsistently()
		})
	}) // end of suite "with an existing operator deployment without an operation configuration resource"

	Context("without an existing operator deployment", Label(e2eShard2Label), func() {

		Describe("collect basic metrics without having a Dash0 monitoring resource", func() {

			var timestampLowerBound time.Time

			BeforeAll(func() {
				By("deploying the Dash0 operator and let it create an operator configuration resource")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					// We are verifying that no namespaced metrics are collected later on in this test, but
					// self-monitoring metrics are namespaced, so we are deliberately disabling self-monitoring for this
					// test.
					false,
					nil,
				)
				Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
				time.Sleep(10 * time.Second)
				timestampLowerBound = time.Now()
			})

			AfterAll(func() {
				undeployOperator(operatorNamespace)
			})

			It("should collect metrics without deploying a Dash0 monitoring resource", func() {
				By("waiting for metrics")
				Eventually(func(g Gomega) {
					verifyNonNamespaceScopedKubeletStatsMetricsOnly(g, timestampLowerBound)
				}, 50*time.Second, time.Second).Should(Succeed())
			})
		})

		Describe("with a gRPC export provided via the Helm value operator.exports", func() {

			var timestampLowerBound time.Time

			BeforeAll(func() {
				By("deploying the Dash0 operator with a gRPC export instead of a Dash0 export")
				Expect(deployOperator(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					// no operator.dash0Export.* values, the export is provided via operator.exports only
					nil,
					map[string]string{
						"operator.exports[0].grpc.endpoint": defaultEndpoint,
						"operator.exports[0].grpc.insecure": "true",
						"operator.clusterName":              e2eKubernetesContext,
						// Self-monitoring would send the operator's own, namespace-scoped metrics to the same
						// gRPC endpoint, which would break the assertion that only non-namespace-scoped metrics
						// arrive.
						"operator.selfMonitoringEnabled": "false",
					},
				)).To(Succeed())
				waitForCollectorToStart(operatorNamespace, operatorHelmChart)
				waitForAutoOperatorConfigurationResourceToBecomeAvailable()
				time.Sleep(10 * time.Second)
				timestampLowerBound = time.Now()
			})

			AfterAll(func() {
				undeployOperator(operatorNamespace)
			})

			It("should create an operator configuration resource with the gRPC export and send telemetry to it", func() {
				By("verifying the exports of the automatically created operator configuration resource")
				Eventually(func(g Gomega) {
					operatorConfiguration := loadOperatorConfigurationResource(g, util.OperatorConfigurationAutoResourceName)
					exports := operatorConfiguration.Spec.Exports
					g.Expect(exports).To(HaveLen(1))
					g.Expect(exports[0].Dash0).To(BeNil())
					g.Expect(exports[0].Http).To(BeNil())
					g.Expect(exports[0].Grpc).ToNot(BeNil())
					g.Expect(exports[0].Grpc.Endpoint).To(Equal(defaultEndpoint))
					g.Expect(exports[0].Grpc.Insecure).ToNot(BeNil())
					g.Expect(*exports[0].Grpc.Insecure).To(BeTrue())
				}, 30*time.Second, pollingInterval).Should(Succeed())

				By("waiting for metrics")
				Eventually(func(g Gomega) {
					verifyNonNamespaceScopedKubeletStatsMetricsOnly(g, timestampLowerBound)
				}, 50*time.Second, time.Second).Should(Succeed())
			})
		})

		Describe("with operatorConfiguration.telemetryCollection.enabled=false", func() {

			var timestampLowerBound time.Time

			BeforeAll(func() {
				By("deploying the Dash0 operator")
				deployOperatorWithoutAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					nil,
				)
				By("create an operator configuration resource with telemetryCollection.enabled=false")
				deployDash0OperatorConfigurationResource(dash0OperatorConfigurationValues{
					SelfMonitoringEnabled:      false,
					Endpoint:                   defaultEndpoint,
					Token:                      defaultToken,
					ApiEndpoint:                dash0ApiMockServiceBaseUrl,
					ClusterName:                e2eKubernetesContext,
					TelemetryCollectionEnabled: false,
				}, operatorNamespace, operatorHelmChart)
				time.Sleep(5 * time.Second)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValues{
						InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeNone,
					},
					operatorNamespace,
				)
				time.Sleep(5 * time.Second)
				timestampLowerBound = time.Now()
			})

			AfterAll(func() {
				undeployOperator(operatorNamespace)
			})

			It("should not collect any telemetry", func() {
				By("verifying that no metrics are collected")
				Consistently(func(g Gomega) {
					verifyNoMetricsAtAll(g, timestampLowerBound)
					// Here we want to verify that the collector is never even deployed, hence we deliberately do not
					// use verifyThatCollectorIsRemovedEventually, but instead verify that the collector is not present
					// in a Consistently block (instead of Eventually).
					verifyCollectorDaemonSetIsNotPresent(g)
					verifyCollectorDeploymentIsNotPresent(g)
				}, 10*time.Second, pollingInterval).Should(Succeed())
			})
		})

		Describe("with operator.telemetryCollectionEnabled=false via Helm values", func() {

			AfterAll(func() {
				undeployOperator(operatorNamespace)
			})

			It("should not deploy collectors or the target allocator", func() {
				By("deploying the Dash0 operator with telemetryCollectionEnabled=false via Helm values")
				Expect(deployOperator(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					&startup.OperatorConfigurationValues{
						Endpoint:                   defaultEndpoint,
						ApiEndpoint:                dash0ApiMockServiceBaseUrl,
						Token:                      defaultToken,
						TelemetryCollectionEnabled: false,
					},
					nil,
				)).To(Succeed())

				waitForAutoOperatorConfigurationResourceToBecomeAvailable()

				// Deploy a monitoring resource for the sole purpose of verifying that it can be deployed successfully and
				// becomes ready.
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValues{
						InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeNone,
					},
					operatorNamespace,
				)

				By("verifying that all telemetry-collection-related settings are disabled")
				Eventually(func(g Gomega) {
					operatorConfiguration := loadOperatorConfigurationResource(g, util.OperatorConfigurationAutoResourceName)
					verifyThatAllTelemetrySettingsAreDisabledInOperatorConfiguration(g, operatorConfiguration)
				}, 30*time.Second, pollingInterval).Should(Succeed())

				// Verify that neither the collector daemon set, the collector deployment, nor the target allocator are created
				// when telemetryCollectionEnabled is false.
				By("validating that the OpenTelemetry collectors do not exist")
				Consistently(func(g Gomega) {
					verifyCollectorDaemonSetIsNotPresent(g)
					verifyCollectorDeploymentIsNotPresent(g)
				}, 20*time.Second, pollingInterval).Should(Succeed())
				verifyThatTargetAllocatorIsNotDeployed(operatorNamespace)
				verifyInstrumentationWebhookIsNotRegistered()
			})
		})

		Describe("with operator.telemetryCollectionEnabled=false and automatic namespace monitoring via Helm values", func() {
			const autoMonitoredNamespace = "e2e-test-ns-iac-auto-monitoring"

			BeforeAll(func() {
				installDash0ApiMock()
			})

			AfterAll(func() {
				removePersesDashboardResource(autoMonitoredNamespace, persesDashboardV1Alpha2)
				undeployOperator(operatorNamespace)
				uninstallDash0ApiMock()
				By("removing the test namespace")
				_ = runAndIgnoreOutput(
					exec.Command("kubectl", "delete", "ns", autoMonitoredNamespace, "--ignore-not-found"))
			})

			It("should create monitoring resources without telemetry collection and synchronize Dash0 resources", func() {
				recreateNamespaceWithLabel(
					autoMonitoredNamespace,
					map[string]string{"dash0.com/e2e-iac-auto-opt-in": "\"true\""},
				)

				By("deploying the Dash0 operator with telemetryCollectionEnabled=false and automatic namespace monitoring")
				Expect(deployOperator(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					&startup.OperatorConfigurationValues{
						Endpoint:                   defaultEndpoint,
						ApiEndpoint:                dash0ApiMockServiceBaseUrl,
						Token:                      defaultToken,
						TelemetryCollectionEnabled: false,
					},
					map[string]string{
						"operator.autoMonitorNamespaces.enabled":       "true",
						"operator.autoMonitorNamespaces.labelSelector": "dash0.com/e2e-iac-auto-opt-in==true",
					},
				)).To(Succeed())

				waitForAutoOperatorConfigurationResourceToBecomeAvailable()
				waitForMonitoringResourceToBecomeAvailable(autoMonitoredNamespace, util.MonitoringAutoResourceDefaultName)

				By("verifying that the automatically created monitoring resource has telemetry collection turned off")
				output, err := run(exec.Command(
					"kubectl",
					"get",
					"--namespace",
					autoMonitoredNamespace,
					fmt.Sprintf("dash0monitorings.operator.dash0.com/%s", util.MonitoringAutoResourceDefaultName),
					"-o",
					"jsonpath={.spec.instrumentWorkloads.mode} {.spec.logCollection.enabled} "+
						"{.spec.eventCollection.enabled} {.spec.prometheusScraping.enabled}",
				))
				Expect(err).NotTo(HaveOccurred())
				Expect(output).To(Equal("none false false false"))

				deployPersesDashboardResource(autoMonitoredNamespace, persesDashboardV1Alpha2)
				routeRegex := fmt.Sprintf(
					"/api/dashboards/dash0-operator_.*_default_%s_%s\\?dataset=default",
					autoMonitoredNamespace,
					persesDashboardName(persesDashboardV1Alpha2),
				)
				By("verifying the dashboard has been synchronized to the Dash0 API via PUT")
				req := fetchCapturedApiRequest(routeRegex, 0)
				Expect(req.Method).To(Equal("PUT"))
				Expect(req.Body).ToNot(BeNil())
				Expect(*req.Body).To(ContainSubstring("This is a test dashboard."))
				verifyApiSyncRequest(req)

				By("validating that the OpenTelemetry collectors do not exist")
				Consistently(func(g Gomega) {
					verifyCollectorDaemonSetIsNotPresent(g)
					verifyCollectorDeploymentIsNotPresent(g)
				}, 10*time.Second, pollingInterval).Should(Succeed())
			})
		})

		Describe("with operator.instrumentation.enabled=false via Helm values", func() {

			BeforeAll(func() {
				By("deploying the Dash0 operator with instrumentation.enabled=false via Helm values")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					map[string]string{
						"operator.instrumentation.enabled": "false",
					},
				)
			})

			AfterAll(func() {
				removeAllTestApplications(applicationUnderTestNamespace)
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
				undeployOperator(operatorNamespace)
			})

			It("should not register the instrumentation webhook and not instrument workloads", func() {
				verifyInstrumentationWebhookIsNotRegistered()

				deployDash0MonitoringResourceExpectingRejection(
					applicationUnderTestNamespace,
					dash0MonitoringValues{
						InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
						Endpoint:                defaultEndpoint,
						Token:                   defaultToken,
					},
					"operator.instrumentation.enabled=false",
				)

				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValues{
						InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeNone,
						Endpoint:                defaultEndpoint,
						Token:                   defaultToken,
					},
					operatorNamespace,
				)

				By("installing the Node.js deployment")
				Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
				By("verifying that the Node.js deployment has not been instrumented")
				Consistently(func(g Gomega) {
					verifyNoDash0Labels(g, applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeDeployment)
				}, 10*time.Second, pollingInterval).Should(Succeed())
			})
		})

		Describe("when switching an instrumented cluster to operator.instrumentation.enabled=false", func() {

			BeforeAll(func() {
				By("deploying the Dash0 operator with workload instrumentation enabled")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					nil,
				)
			})

			AfterAll(func() {
				removeAllTestApplications(applicationUnderTestNamespace)
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
				undeployOperator(operatorNamespace)
			})

			It("should keep existing instrumentations until the mode is set to none, and then remove them", func() {
				testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)

				By("installing the Node.js deployment")
				Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
				By("verifying that the Node.js deployment has been instrumented by the webhook")
				verifyThatWorkloadHasBeenInstrumented(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					testId,
					images,
					"webhook",
				)

				By("upgrading the operator with operator.instrumentation.enabled=false")
				Expect(upgradeOperator(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					defaultAutoOperatorConfigurationValues(true),
					map[string]string{
						"operator.instrumentation.enabled": "false",
					},
				)).To(Succeed())
				verifyInstrumentationWebhookIsNotRegistered()

				By("verifying that the operator reports the monitoring resource with instrumentWorkloads.mode=all")
				Eventually(func(g Gomega) {
					output, err := run(exec.Command(
						"kubectl",
						"get",
						"events",
						"--namespace",
						applicationUnderTestNamespace,
						"--field-selector",
						"involvedObject.kind=Dash0Monitoring,reason="+
							string(util.ReasonInstrumentationDisabledButModeIsNotNone),
						"-o",
						"name",
					), false)
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(strings.TrimSpace(output)).ToNot(BeEmpty())
				}, 60*time.Second, pollingInterval).Should(Succeed())

				By("verifying that the Node.js deployment keeps its instrumentation")
				Consistently(func(g Gomega) {
					verifyLabels(
						g,
						applicationUnderTestNamespace,
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						true,
						images,
						"webhook",
					)
				}, 10*time.Second, pollingInterval).Should(Succeed())

				By("verifying that an update that keeps instrumentWorkloads.mode=all is accepted")
				Eventually(func(g Gomega) {
					g.Expect(runAndIgnoreOutput(exec.Command(
						"kubectl",
						"patch",
						"--namespace",
						applicationUnderTestNamespace,
						"Dash0Monitoring",
						dash0MonitoringResourceName,
						"--type",
						"merge",
						"-p",
						fmt.Sprintf(`{"metadata":{"annotations":{"e2e.dash0.com/updated-at":"%d"}}}`, time.Now().UnixNano()),
					))).To(Succeed())
				}, 30*time.Second, time.Second).Should(Succeed())

				By("updating the Dash0Monitoring resource to instrumentWorkloads.mode=none")
				updateInstrumentWorkloadsModeOfDash0MonitoringResource(
					applicationUnderTestNamespace,
					dash0common.InstrumentWorkloadsModeNone,
				)
				verifyThatInstrumentationHasBeenReverted(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					testId,
					"controller",
				)
			})
		})

		Describe("when using cert-manager instead of auto-generated certs", func() {

			BeforeAll(func() {
				ensureCertManagerIsInstalled()
				ensureNamespaceExists(operatorNamespace)
				deployCertificateAndIssuer(operatorNamespace)

				By("deploying the Dash0 operator with useCertManager enabled")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					map[string]string{
						"operator.certManager.useCertManager": "true",
						"operator.certManager.secretName":     "e2e-certificate-secret",
						//nolint:lll
						"operator.certManager.certManagerAnnotations.cert-manager\\.io/inject-ca-from": operatorNamespace + "/e2e-serving-certificate",
						"operator.webhookService.name": "e2e-webhook-service-name",
					},
				)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)
			})

			AfterAll(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
				undeployOperator(operatorNamespace)
				removeCertificateAndIssuer(operatorNamespace)
				uninstallCertManagerIfApplicable()
			})

			It("should instrument and uninstrument workloads via the webhook", func() {
				testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)

				By("installing the Node.js deployment")
				Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())

				By("verifying that the Node.js workload has been instrumented by the webhook")
				verifyThatWorkloadHasBeenInstrumented(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					testId,
					images,
					"webhook",
				)

				By("removing the Dash0 monitoring resource")
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
				By("verifying that the Node.js deployment has been uninstrumented")
				verifyThatInstrumentationHasBeenReverted(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					testId,
					"controller",
				)
			})

			It("should not use the operator-managed webhook certificates", func() {
				verifyOperatorManagedCertificatesAreNotUsed(operatorNamespace)
			})
		})

		Describe("with operator-managed webhook certificates", func() {

			BeforeAll(func() {
				By("deploying the Dash0 operator")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					nil,
				)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)
			})

			AfterAll(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
				undeployOperator(operatorNamespace)
			})

			It("should keep the certificates when the Helm chart is applied again", func() {
				caBundle := verifyCaBundlesCarryOperatorManagedBundle(operatorNamespace)
				servingCertificate := readWebhookCertificatesSecretField(Default, operatorNamespace, "tls.crt")

				probe := startWebhookProbe(operatorNamespace, false)
				By("applying the Helm chart again with identical values")
				Expect(upgradeOperator(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					defaultAutoOperatorConfigurationValues(true),
					nil,
				)).To(Succeed())
				By("applying the Helm chart again with two operator manager replicas")
				Expect(upgradeOperator(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					defaultAutoOperatorConfigurationValues(true),
					map[string]string{"operator.replicaCount": "2"},
				)).To(Succeed())
				probe.stopAndVerifyNoFailures()

				Expect(verifyCaBundlesCarryOperatorManagedBundle(operatorNamespace)).To(Equal(caBundle))
				Expect(readWebhookCertificatesSecretField(Default, operatorNamespace, "tls.crt")).To(Equal(servingCertificate))

				By("updating the Dash0 monitoring resource without retrying")
				updateDash0MonitoringResource(
					applicationUnderTestNamespace,
					fmt.Sprintf(`{"metadata":{"annotations":{"e2e.dash0.com/updated-at":"%d"}}}`, time.Now().UnixNano()),
				)
			})

			It("should restore removed CA bundles and certificate data", func() {
				caBundle := verifyCaBundlesCarryOperatorManagedBundle(operatorNamespace)

				removeCaBundleFromMonitoringValidator()
				removeWebhookCertificatesSecretData(operatorNamespace)

				Expect(verifyCaBundlesCarryOperatorManagedBundle(operatorNamespace)).To(Equal(caBundle))
			})
		})

		//nolint:dupl
		Describe("with Python auto-instrumentation disabled", func() {
			BeforeAll(func() {
				By("deploying the Dash0 operator")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					map[string]string{
						"operator.instrumentation.enablePythonAutoInstrumentation": "false",
					},
				)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)
			})

			AfterAll(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
				undeployOperator(operatorNamespace)
			})

			It("should not instrument Python if Python auto-instrumentation is disabled", func() {
				testId := generateNewTestId(runtimeTypePython, workloadTypeDeployment)
				query := fmt.Sprintf("id=%s", testId)
				By("installing the Python deployment")
				Expect(installPythonDeployment(applicationUnderTestNamespace)).To(Succeed())

				By("waiting for the Python deployment to get modified (polling its labels and events to check)")
				Eventually(func(g Gomega) {
					verifyLabels(
						g,
						applicationUnderTestNamespace,
						runtimeTypePython,
						workloadTypeDeployment,
						true,
						images,
						"webhook",
					)
					verifySuccessfulInstrumentationEvent(
						g,
						applicationUnderTestNamespace,
						runtimeTypePython,
						workloadTypeDeployment,
						"webhook",
					)
				}, labelChangeTimeout, pollingInterval).Should(Succeed())

				waitForApplicationToBecomeResponsive(
					runtimeTypePython,
					workloadTypeDeployment,
					testEndpoint,
					query,
				)
				secondsToCheckForSpans := 20
				By(
					fmt.Sprintf("verifying that no spans are produced (checking for %d seconds)",
						secondsToCheckForSpans,
					))
				timestampLowerBound := time.Now()
				Consistently(func(g Gomega) {
					verifyNoSpans(g, runtimeTypePython, workloadTypeDeployment, testEndpoint, query, timestampLowerBound)
				}, time.Duration(secondsToCheckForSpans)*time.Second, 1*time.Second).Should(Succeed())
			})
		})

		Describe("with two cluster metrics collector replicas", func() {
			BeforeAll(func() {
				By("deploying the Dash0 operator")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					map[string]string{
						"operator.collectors.deploymentReplicas": "2",
					},
				)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)
			})

			AfterAll(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
				undeployOperator(operatorNamespace)
			})

			It("should keep collecting cluster metrics when the replica holding the lease is deleted", func() {
				timestampLowerBound := time.Now()
				Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())

				By("waiting for both cluster metrics collector replicas to become ready")
				Expect(runAndIgnoreOutput(exec.Command(
					"kubectl",
					"-n", operatorNamespace,
					"rollout", "status", collectorDeploymentNameQualified,
					"--timeout=120s",
				))).To(Succeed())
				Eventually(func(g Gomega) {
					g.Expect(getCollectorPodNames(g, collectorDeploymentNameQualified)).To(HaveLen(2))
				}, 60*time.Second, time.Second).Should(Succeed())

				By("waiting for k8s_cluster receiver metrics")
				Eventually(func(g Gomega) {
					verifyK8skClusterReceiverMetrics(g, timestampLowerBound)
				}, 120*time.Second, time.Second).Should(Succeed())

				By("finding the replica that holds the lease")
				var leader string
				Eventually(func(g Gomega) {
					leader = findClusterMetricsCollectorLeader(g)
				}, 60*time.Second, time.Second).Should(Succeed())

				By(fmt.Sprintf("deleting the replica %s that holds the lease", leader))
				leaderDeletedAt := time.Now()
				Expect(runAndIgnoreOutput(exec.Command(
					"kubectl",
					"-n", operatorNamespace,
					"delete", "pod", leader,
					"--wait=false",
				))).To(Succeed())

				By("waiting for another replica to take over the lease")
				Eventually(func(g Gomega) {
					g.Expect(findClusterMetricsCollectorLeader(g)).ToNot(Equal(leader))
				}, 90*time.Second, time.Second).Should(Succeed())

				By("waiting for k8s_cluster receiver metrics collected by the new leader")
				Eventually(func(g Gomega) {
					verifyK8skClusterReceiverMetrics(g, leaderDeletedAt)
				}, 120*time.Second, time.Second).Should(Succeed())
			})
		})

		//nolint:dupl
		Describe("with Ruby auto-instrumentation disabled", func() {
			BeforeAll(func() {
				By("deploying the Dash0 operator")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					map[string]string{
						"operator.instrumentation.enableRubyAutoInstrumentation": "false",
					},
				)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)
			})

			AfterAll(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
				undeployOperator(operatorNamespace)
			})

			It("should not instrument Ruby if Ruby auto-instrumentation is disabled", func() {
				testId := generateNewTestId(runtimeTypeRuby, workloadTypeDeployment)
				query := fmt.Sprintf("id=%s", testId)
				By("installing the Ruby deployment")
				Expect(installRubyDeployment(applicationUnderTestNamespace)).To(Succeed())

				By("waiting for the Ruby deployment to get modified (polling its labels and events to check)")
				Eventually(func(g Gomega) {
					verifyLabels(
						g,
						applicationUnderTestNamespace,
						runtimeTypeRuby,
						workloadTypeDeployment,
						true,
						images,
						"webhook",
					)
					verifySuccessfulInstrumentationEvent(
						g,
						applicationUnderTestNamespace,
						runtimeTypeRuby,
						workloadTypeDeployment,
						"webhook",
					)
				}, labelChangeTimeout, pollingInterval).Should(Succeed())

				waitForApplicationToBecomeResponsive(
					runtimeTypeRuby,
					workloadTypeDeployment,
					testEndpoint,
					query,
				)
				secondsToCheckForSpans := 20
				By(
					fmt.Sprintf("verifying that no spans are produced (checking for %d seconds)",
						secondsToCheckForSpans,
					))
				timestampLowerBound := time.Now()
				Consistently(func(g Gomega) {
					verifyNoSpans(g, runtimeTypeRuby, workloadTypeDeployment, testEndpoint, query, timestampLowerBound)
				}, time.Duration(secondsToCheckForSpans)*time.Second, 1*time.Second).Should(Succeed())
			})
		})

		Describe("with instrumentWorkloads.mode=pods", func() {
			dash0MonitoringValuesPodsMode := dash0MonitoringValues{
				InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModePods,
			}

			BeforeAll(func() {
				By("deploying the Dash0 operator")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					nil,
				)
			})

			AfterEach(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
			})

			AfterAll(func() {
				undeployOperator(operatorNamespace)
			})

			It("should not restart existing pods, and instrument them when they are recreated", func() {
				timestampLowerBound := time.Now()
				c := runtimeWorkloadTestConfig{
					namespace:    applicationUnderTestNamespace,
					workloadType: workloadTypeDeployment,
					runtime:      runtimeTypeNodeJs,
				}
				testIds := testIdMap{c.GetMapKey(): generateNewTestId(c.runtime, c.workloadType)}
				deployWorkloadsInParallel([]runtimeWorkloadTestConfig{c}, testIds)
				podUids := readPodUids(c.namespace, c.runtime, c.workloadType)

				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesPodsMode,
					operatorNamespace,
				)
				verifyThatPodsHaveNeitherBeenRestartedNorInstrumented(c.namespace, c.runtime, c.workloadType, podUids)

				restartWorkload(c.namespace, c.runtime, c.workloadType)
				verifyThatPodsHaveBeenInstrumentedByTheWebhook(
					c.namespace,
					c.runtime,
					c.workloadType,
					testIds[c.GetMapKey()],
					images,
					podUids,
					timestampLowerBound,
				)
			})

			It("should not instrument the pods of a deployment that has opted out on its own metadata, unless its pod "+
				"template opts in", func() {
				testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)
				By("installing the Node.js deployment with dash0.com/enable=false on the deployment, not on the pod template")
				Expect(installTestAppWorkload(
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					applicationUnderTestNamespace,
					testId,
					map[string]string{"dash0.com/enable": "false"},
					nil,
				)).To(Succeed())
				podUids := readPodUids(applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeDeployment)

				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesPodsMode,
					operatorNamespace,
				)

				restartWorkload(applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeDeployment)
				verifyThatNewPodsAreNotInstrumented(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					podUids,
				)

				podUids = readPodUids(applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeDeployment)
				timestampLowerBound := time.Now()
				optInOnPodTemplate(applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeDeployment)
				verifyThatPodsOfOptedOutWorkloadHaveBeenInstrumentedByTheWebhook(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					testId,
					images,
					podUids,
					timestampLowerBound,
				)
			})

			It("should not restart pods after switching from mode all to mode pods, and remove the instrumentation "+
				"from the pod template on the next rollout", func() {
				timestampLowerBound := time.Now()
				c := runtimeWorkloadTestConfig{
					namespace:    applicationUnderTestNamespace,
					workloadType: workloadTypeDeployment,
					runtime:      runtimeTypeNodeJs,
				}
				testIds := testIdMap{c.GetMapKey(): generateNewTestId(c.runtime, c.workloadType)}
				deployWorkloadsInParallel([]runtimeWorkloadTestConfig{c}, testIds)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)
				verifyThatWorkloadHasBeenInstrumented(
					c.namespace,
					c.runtime,
					c.workloadType,
					testIds[c.GetMapKey()],
					images,
					"controller",
				)
				waitForRollout(c.namespace, c.runtime, c.workloadType)
				podUids := readPodUids(c.namespace, c.runtime, c.workloadType)

				updateInstrumentWorkloadsModeOfDash0MonitoringResource(
					c.namespace,
					dash0common.InstrumentWorkloadsModePods,
				)
				verifyThatPodsHaveNotBeenRestarted(c.namespace, c.runtime, c.workloadType, podUids)

				restartWorkload(c.namespace, c.runtime, c.workloadType)
				verifyThatPodsHaveBeenInstrumentedByTheWebhook(
					c.namespace,
					c.runtime,
					c.workloadType,
					testIds[c.GetMapKey()],
					images,
					podUids,
					timestampLowerBound,
				)
			})

			It("should instrument the workload via its pod template after switching from mode pods to mode all",
				func() {
					timestampLowerBound := time.Now()
					c := runtimeWorkloadTestConfig{
						namespace:    applicationUnderTestNamespace,
						workloadType: workloadTypeDeployment,
						runtime:      runtimeTypeNodeJs,
					}
					testIds := testIdMap{c.GetMapKey(): generateNewTestId(c.runtime, c.workloadType)}
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesPodsMode,
						operatorNamespace,
					)
					deployWorkloadsInParallel([]runtimeWorkloadTestConfig{c}, testIds)
					verifyThatPodsHaveBeenInstrumentedByTheWebhook(
						c.namespace,
						c.runtime,
						c.workloadType,
						testIds[c.GetMapKey()],
						images,
						nil,
						timestampLowerBound,
					)
					podUids := readPodUids(c.namespace, c.runtime, c.workloadType)

					updateInstrumentWorkloadsModeOfDash0MonitoringResource(
						c.namespace,
						dash0common.InstrumentWorkloadsModeAll,
					)
					verifyThatWorkloadHasBeenInstrumented(
						c.namespace,
						c.runtime,
						c.workloadType,
						testIds[c.GetMapKey()],
						images,
						"controller",
					)
					verifyThatPodsHaveBeenReplacedWithPodsFromTheInstrumentedPodTemplate(
						c.namespace,
						c.runtime,
						c.workloadType,
						podUids,
					)
				})

			It("should neither restart nor uninstrument pods instrumented by the webhook after switching from mode pods "+
				"to mode none, and revert workloads with instrumentation in their pod template", func() {
				deployment := runtimeWorkloadTestConfig{
					namespace:    applicationUnderTestNamespace,
					workloadType: workloadTypeDeployment,
					runtime:      runtimeTypeNodeJs,
				}
				daemonSet := runtimeWorkloadTestConfig{
					namespace:    applicationUnderTestNamespace,
					workloadType: workloadTypeDaemonSet,
					runtime:      runtimeTypeNodeJs,
				}
				workloadTestConfigs := []runtimeWorkloadTestConfig{deployment, daemonSet}
				testIds := make(testIdMap)
				for _, c := range workloadTestConfigs {
					testIds[c.GetMapKey()] = generateNewTestId(c.runtime, c.workloadType)
				}
				deployWorkloadsInParallel(workloadTestConfigs, testIds)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)
				runInParallel(workloadTestConfigs, func(c runtimeWorkloadTestConfig) {
					verifyThatWorkloadHasBeenInstrumented(
						c.namespace,
						c.runtime,
						c.workloadType,
						testIds[c.GetMapKey()],
						images,
						"controller",
					)
					waitForRollout(c.namespace, c.runtime, c.workloadType)
				})

				By("switching to mode pods and restarting the daemon set, which removes the instrumentation from its pod " +
					"template and lets the webhook instrument its pods")
				updateInstrumentWorkloadsModeOfDash0MonitoringResource(
					applicationUnderTestNamespace,
					dash0common.InstrumentWorkloadsModePods,
				)
				daemonSetPodUids := readPodUids(daemonSet.namespace, daemonSet.runtime, daemonSet.workloadType)
				timestampLowerBound := time.Now()
				restartWorkload(daemonSet.namespace, daemonSet.runtime, daemonSet.workloadType)
				verifyThatPodsHaveBeenInstrumentedByTheWebhook(
					daemonSet.namespace,
					daemonSet.runtime,
					daemonSet.workloadType,
					testIds[daemonSet.GetMapKey()],
					images,
					daemonSetPodUids,
					timestampLowerBound,
				)
				daemonSetPodUids = readPodUids(daemonSet.namespace, daemonSet.runtime, daemonSet.workloadType)
				deploymentPodUids := readPodUids(deployment.namespace, deployment.runtime, deployment.workloadType)

				updateInstrumentWorkloadsModeOfDash0MonitoringResource(
					applicationUnderTestNamespace,
					dash0common.InstrumentWorkloadsModeNone,
				)
				verifyThatInstrumentationHasBeenReverted(
					deployment.namespace,
					deployment.runtime,
					deployment.workloadType,
					testIds[deployment.GetMapKey()],
					"controller",
				)
				verifyThatNewPodsAreNotInstrumented(
					deployment.namespace,
					deployment.runtime,
					deployment.workloadType,
					deploymentPodUids,
				)
				verifyThatPodsHaveNeitherBeenRestartedNorUninstrumented(
					daemonSet.namespace,
					daemonSet.runtime,
					daemonSet.workloadType,
					daemonSetPodUids,
					images,
				)
			})

			It("should instrument new pods of all workload types without modifying the workloads", func() {
				timestampLowerBound := time.Now()
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesPodsMode,
					operatorNamespace,
				)
				workloadTestConfigs := []runtimeWorkloadTestConfig{
					{namespace: applicationUnderTestNamespace, workloadType: workloadTypeCronjob, runtime: runtimeTypeNodeJs},
					{namespace: applicationUnderTestNamespace, workloadType: workloadTypeDaemonSet, runtime: runtimeTypeNodeJs},
					{namespace: applicationUnderTestNamespace, workloadType: workloadTypeDeployment, runtime: runtimeTypeNodeJs},
					{namespace: applicationUnderTestNamespace, workloadType: workloadTypeJob, runtime: runtimeTypeNodeJs},
					{namespace: applicationUnderTestNamespace, workloadType: workloadTypePod, runtime: runtimeTypeNodeJs},
					{namespace: applicationUnderTestNamespace, workloadType: workloadTypeReplicaSet, runtime: runtimeTypeNodeJs},
					{namespace: applicationUnderTestNamespace, workloadType: workloadTypeStatefulSet, runtime: runtimeTypeNodeJs},
				}
				testIds := make(testIdMap)
				for _, c := range workloadTestConfigs {
					testIds[c.GetMapKey()] = generateNewTestId(c.runtime, c.workloadType)
				}
				deployWorkloadsInParallel(workloadTestConfigs, testIds)

				runInParallel(workloadTestConfigs, func(c runtimeWorkloadTestConfig) {
					verifyThatPodsHaveBeenInstrumentedByTheWebhook(
						c.namespace,
						c.runtime,
						c.workloadType,
						testIds[c.GetMapKey()],
						images,
						nil,
						timestampLowerBound,
					)
				})
			})
		})

		Describe("with instrumentWorkloads.mode=pods and two operator manager replicas", func() {
			dash0MonitoringValuesPodsMode := dash0MonitoringValues{
				InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModePods,
			}

			BeforeAll(func() {
				By("deploying the Dash0 operator with two replicas")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					map[string]string{
						"operator.replicaCount": "2",
					},
				)
				waitForOperatorManagerRollout()
			})

			AfterEach(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
			})

			AfterAll(func() {
				undeployOperator(operatorNamespace)
			})

			It("should serve the webhook on every replica and run the controllers only on the leader", func() {
				verifyOperatorManagerPodDisruptionBudget()
				var leader string
				var replicas []string
				Eventually(func(g Gomega) {
					leader = readOperatorManagerLeader(g)
					replicas = readOperatorManagerPods(g)
					g.Expect(replicas).To(HaveLen(2))
					g.Expect(replicas).To(ContainElement(leader))
				}, operatorManagerRolloutTimeout, pollingInterval).Should(Succeed())
				nonLeader := replicas[0]
				if nonLeader == leader {
					nonLeader = replicas[1]
				}
				verifyThatLogsShowLeaderElection(leader)
				verifyThatLogsShowNoLeaderElection(nonLeader)

				detachOperatorManagerPod(leader)
				waitForOperatorManagerRollout()

				timestampLowerBound := time.Now()
				testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesPodsMode,
					operatorNamespace,
				)
				By("installing the Node.js deployment, its pods can only be instrumented by a replica that is not the leader")
				Expect(installTestAppWorkload(
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					applicationUnderTestNamespace,
					testId,
					nil,
					nil,
				)).To(Succeed())
				verifyThatPodsHaveBeenInstrumentedByTheWebhook(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					testId,
					images,
					nil,
					timestampLowerBound,
				)

				By("verifying that the detached pod is still the leader")
				Expect(readOperatorManagerLeader(Default)).To(Equal(leader))
				verifyThatLogsShowNoLeaderElection(nonLeader)
			})

			It("should not block rolling out a workload while the webhook is not available, and instrument its pods "+
				"once they are restarted", func() {
				timestampLowerBound := time.Now()
				testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesPodsMode,
					operatorNamespace,
				)
				restoreWebhook := makeInstrumentationWebhookUnavailable()
				By("verifying that the Node.js deployment rolls out while the webhook is not available")
				Expect(installTestAppWorkload(
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					applicationUnderTestNamespace,
					testId,
					nil,
					nil,
				)).To(Succeed())
				podUids := readPodUids(applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeDeployment)

				restoreWebhook()
				verifyThatPodsHaveNeitherBeenRestartedNorInstrumented(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					podUids,
				)

				restartWorkload(applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeDeployment)
				verifyThatPodsHaveBeenInstrumentedByTheWebhook(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					testId,
					images,
					podUids,
					timestampLowerBound,
				)
			})
		})

		Context("with instrumentation delivery", func() {
			Context("image volume", func() {
				BeforeAll(func() {
					if kubernetesMajor == 1 && kubernetesMinor < 35 {
						Skip(fmt.Sprintf(
							"image volumes require Kubernetes 1.35+, server is %d.%d",
							kubernetesMajor, kubernetesMinor,
						))
					}
					By("deploying the Dash0 operator")
					deployOperatorWithDefaultAutoOperationConfiguration(
						operatorNamespace,
						operatorHelmChart,
						operatorHelmChartUrl,
						"",
						&images,
						true,
						map[string]string{
							"operator.instrumentation.delivery": "image-volume",
						},
					)
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesDefault,
						operatorNamespace,
					)
				})

				AfterAll(func() {
					undeployDash0MonitoringResource(applicationUnderTestNamespace)
					undeployOperator(operatorNamespace)
				})

				//nolint:dupl
				It("should instrument a workload with an image volume", func() {
					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)
					query := fmt.Sprintf("id=%s", testId)
					By("installing the Node.js deployment")
					Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())

					By("waiting for the Node.js deployment to get instrumented")
					Eventually(func(g Gomega) {
						verifyLabels(
							g,
							applicationUnderTestNamespace,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							true,
							images,
							"webhook",
						)
						instrumentationDeliveryAnnotation := readAnnotation(
							g,
							applicationUnderTestNamespace,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							"dash0.com/instrumentation-delivery",
						)
						g.Expect(instrumentationDeliveryAnnotation).To(Equal("image-volume"))
						verifySuccessfulInstrumentationEvent(
							g,
							applicationUnderTestNamespace,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							"webhook",
						)
					}, labelChangeTimeout, pollingInterval).Should(Succeed())
					waitForRollout(applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeDeployment)
					waitForApplicationToBecomeResponsive(
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						testEndpoint,
						"",
					)

					By("verifying that the deployment's pod spec has a dash0-instrumentation image volume, " +
						"no init container, and no emptyDir volume")
					deploymentName := workloadName(runtimeTypeNodeJs, workloadTypeDeployment)
					imageReference, err := run(exec.Command(
						"kubectl",
						"get",
						"--namespace",
						applicationUnderTestNamespace,
						workloadTypeDeployment.workloadTypeString,
						deploymentName,
						"-o=jsonpath={.spec.template.spec.volumes[?(@.name=='dash0-instrumentation')].image.reference}",
					))
					Expect(err).ToNot(HaveOccurred())
					Expect(imageReference).ToNot(BeEmpty(), "the instrumented pod has no image volume")

					initContainers, err := run(exec.Command(
						"kubectl",
						"get",
						"--namespace",
						applicationUnderTestNamespace,
						workloadTypeDeployment.workloadTypeString,
						deploymentName,
						"-o=jsonpath={.spec.template.spec.initContainers}",
					))
					Expect(err).ToNot(HaveOccurred())
					Expect(initContainers).To(
						BeEmpty(),
						"the instrumented pod has an init container, it should have been instrumented with an image volume instead",
					)

					emptyDirVolumes, err := run(exec.Command(
						"kubectl",
						"get",
						"--namespace",
						applicationUnderTestNamespace,
						workloadTypeDeployment.workloadTypeString,
						deploymentName,
						"-o=jsonpath={.spec.template.spec.volumes[?(@.emptyDir)].name}",
					))
					Expect(err).ToNot(HaveOccurred())
					Expect(emptyDirVolumes).To(
						BeEmpty(),
						"the instrumented pod has an emptydir volume, it should have been instrumented with an image volume instead",
					)

					By("waiting for spans to be captured")
					spanTimeout := verifyTelemetryTimeout
					timestampLowerBound := time.Now()
					Eventually(func(g Gomega) {
						verifySpans(
							g,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							testEndpoint,
							query,
							timestampLowerBound,
							true,
						)
					}, spanTimeout, pollingInterval).Should(Succeed())
				})
			})

			Context("init container", func() {
				BeforeAll(func() {
					By("deploying the Dash0 operator")
					deployOperatorWithDefaultAutoOperationConfiguration(
						operatorNamespace,
						operatorHelmChart,
						operatorHelmChartUrl,
						"",
						&images,
						true,
						map[string]string{
							"operator.instrumentation.delivery": "init-container",
						},
					)
					deployDash0MonitoringResourceWithRetry(
						applicationUnderTestNamespace,
						dash0MonitoringValuesDefault,
						operatorNamespace,
					)
				})

				AfterAll(func() {
					undeployDash0MonitoringResource(applicationUnderTestNamespace)
					undeployOperator(operatorNamespace)
				})

				//nolint:dupl
				It("should instrument a workload with an init container and emptydir volume", func() {
					testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)
					query := fmt.Sprintf("id=%s", testId)
					By("installing the Node.js deployment")
					Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())

					By("waiting for the Node.js deployment to get instrumented")
					Eventually(func(g Gomega) {
						verifyLabels(
							g,
							applicationUnderTestNamespace,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							true,
							images,
							"webhook",
						)
						instrumentationDeliveryAnnotation := readAnnotation(
							g,
							applicationUnderTestNamespace,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							"dash0.com/instrumentation-delivery",
						)
						g.Expect(instrumentationDeliveryAnnotation).To(Equal("init-container"))
						verifySuccessfulInstrumentationEvent(
							g,
							applicationUnderTestNamespace,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							"webhook",
						)
					}, labelChangeTimeout, pollingInterval).Should(Succeed())
					waitForRollout(applicationUnderTestNamespace, runtimeTypeNodeJs, workloadTypeDeployment)
					waitForApplicationToBecomeResponsive(
						runtimeTypeNodeJs,
						workloadTypeDeployment,
						testEndpoint,
						"",
					)

					By("verifying that the deployment's pod spec has the the dash0-instrumentation init container, " +
						"a dash0-instrumentation emptydir volume, and no image volume")
					deploymentName := workloadName(runtimeTypeNodeJs, workloadTypeDeployment)
					initContainer, err := run(exec.Command(
						"kubectl",
						"get",
						"--namespace",
						applicationUnderTestNamespace,
						workloadTypeDeployment.workloadTypeString,
						deploymentName,
						"-o=jsonpath={.spec.template.spec.initContainers[?(@.name=='dash0-instrumentation')].name}",
					))
					Expect(err).ToNot(HaveOccurred())
					Expect(initContainer).ToNot(
						BeEmpty(),
						"the instrumented pod did not have the dash0-instrumentation init container",
					)

					emptyDirVolume, err := run(exec.Command(
						"kubectl",
						"get",
						"--namespace",
						applicationUnderTestNamespace,
						workloadTypeDeployment.workloadTypeString,
						deploymentName,
						"-o=jsonpath={.spec.template.spec.volumes[?(@.emptyDir)].name}",
					))
					Expect(err).ToNot(HaveOccurred())
					Expect(emptyDirVolume).To(Equal("dash0-instrumentation"))

					imageVolumes, err := run(exec.Command(
						"kubectl",
						"get",
						"--namespace",
						applicationUnderTestNamespace,
						workloadTypeDeployment.workloadTypeString,
						deploymentName,
						"-o=jsonpath={.spec.template.spec.volumes[?(@.image)].name}",
					))
					Expect(err).ToNot(HaveOccurred())
					Expect(imageVolumes).To(
						BeEmpty(),
						"the instrumented pod has an image volume, it should have been instrumented with an init container",
					)

					By("waiting for spans to be captured")
					spanTimeout := verifyTelemetryTimeout
					timestampLowerBound := time.Now()
					Eventually(func(g Gomega) {
						verifySpans(
							g,
							runtimeTypeNodeJs,
							workloadTypeDeployment,
							testEndpoint,
							query,
							timestampLowerBound,
							true,
						)
					}, spanTimeout, pollingInterval).Should(Succeed())
				})
			})
		})

		Describe("with configmap compression", func() {
			BeforeAll(func() {
				By("deploying the Dash0 operator with configmap compression enabled")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					map[string]string{
						"operator.collectors.compressConfigMaps": "true",
					},
				)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)
			})

			AfterAll(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
				undeployOperator(operatorNamespace)
			})

			It("should produce telemetry when the collector config map is compressed", func() {
				By("verifying that the collector config maps use binary data (compression)")
				verifyCollectorConfigMapsAreCompressed(operatorNamespace)

				testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)

				By("installing the Node.js deployment")
				Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())

				By("verifying that the Node.js workload has been instrumented by the webhook")
				verifyThatWorkloadHasBeenInstrumented(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					testId,
					images,
					"webhook",
				)
			})
		})

		Describe("with the shared k8s_attributes processor disabled", func() {
			BeforeAll(func() {
				By("deploying the Dash0 operator with the shared k8s_attributes processor disabled")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					map[string]string{
						"operator.collectors.k8s_attributes.shareProcessorBetweenPipelines": "false",
					},
				)
			})

			AfterAll(func() {
				undeployOperator(operatorNamespace)
			})

			It("should not enable the feature gate for the daemonset and deployment collectors", func() {
				verifyCollectorContainerArgsDoNotContainString(
					operatorNamespace,
					collectorDaemonSetNameQualified,
					k8sAttributesShareProcessorFeatureGate,
				)
				verifyCollectorContainerArgsDoNotContainString(
					operatorNamespace,
					collectorDeploymentNameQualified,
					k8sAttributesShareProcessorFeatureGate,
				)
			})
		})

		Describe("operator upgrade", Label(e2eShard3Label), func() {
			AfterAll(func() {
				undeployOperator(operatorNamespace)
			})

			// This test initially deploys the most recently published Helm chart (unless that is what this test suite run
			// tests, then it will install the previous version). Then, in a second step we upgrade the operator with the
			// chart and image names that are used throughout the whole test suite. That is usually the chart and images built
			// from local sources, or alternatively the most recently published release. This simulates updating the operator
			// to a new release.
			It("should update instrumentations of workloads at startup", func() {
				testId := generateNewTestId(runtimeTypeNodeJs, workloadTypeDeployment)
				By("installing the Node.js deployment")
				Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())

				By("installing the previous operator release")
				previousChartVersion := deployPreviousOperatorRelease()

				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)

				By("verifying that the Node.js deployment has been instrumented by the previous operator release")
				verifyThatWorkloadHasBeenInstrumentedByPreviousRelease(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					testId,
					createContainerImagesForHelmChartVersion(previousChartVersion),
				)

				// The published chart versions used when the test suite runs against the published Helm chart might both
				// still generate the webhook certificates while rendering the chart, which changes them on every upgrade.
				// Operator pods stop serving their webhooks while they shut down, so requests routed to the pods of the
				// previous release while they terminate can fail; only certificate failures are counted.
				var probe *webhookProbe
				if isLocalHelmChart(operatorHelmChart) {
					probe = startWebhookProbe(operatorNamespace, true)
				}

				// Now upgrade the operator.
				Expect(upgradeOperator(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					nil,
					nil,
				)).To(Succeed())

				if probe != nil {
					probe.stopAndVerifyNoFailures()
					verifyCaBundlesCarryOperatorManagedBundle(operatorNamespace)
				}

				By("verifying that the Node.js deployment's instrumentation has been updated by the controller")
				verifyThatWorkloadHasBeenInstrumented(
					applicationUnderTestNamespace,
					runtimeTypeNodeJs,
					workloadTypeDeployment,
					testId,
					// check that the new image tags have been applied to the workload
					images,
					"controller",
				)
			})

			It("should keep the webhooks working after a rollback to the previous release", func() {
				rollbackOperator(operatorNamespace)

				By("updating the Dash0 monitoring resource and reading it via the conversion webhook")
				Eventually(func(g Gomega) {
					g.Expect(runAndIgnoreOutput(exec.Command(
						"kubectl",
						"patch",
						"--namespace",
						applicationUnderTestNamespace,
						"Dash0Monitoring",
						dash0MonitoringResourceName,
						"--type",
						"merge",
						"-p",
						fmt.Sprintf(`{"metadata":{"annotations":{"e2e.dash0.com/updated-at":"%d"}}}`, time.Now().UnixNano()),
					))).To(Succeed())
					readDash0MonitoringResourceAsV1Alpha1(g, applicationUnderTestNamespace)
				}, 30*time.Second, time.Second).Should(Succeed())
			})
		})

		Describe("when updating the Dash0OperatorConfiguration resource", func() {
			BeforeAll(func() {
				By("deploy the Dash0 operator")
				deployOperatorWithoutAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					nil,
				)
				time.Sleep(10 * time.Second)
			})

			AfterAll(func() {
				undeployOperator(operatorNamespace)
			})

			AfterEach(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
				undeployDash0OperatorConfigurationResource()
			})

			//nolint:lll
			It("should update and reload the collector configuration when updating the Dash0 endpoint in the operator configuration resource", func() {
				deployDash0OperatorConfigurationResource(dash0OperatorConfigurationValues{
					SelfMonitoringEnabled:      false,
					Endpoint:                   defaultEndpoint,
					Token:                      defaultToken,
					ApiEndpoint:                dash0ApiMockServiceBaseUrl,
					ClusterName:                e2eKubernetesContext,
					TelemetryCollectionEnabled: true,
				}, operatorNamespace, operatorHelmChart)
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValues{
						InstrumentWorkloadsMode: dash0common.InstrumentWorkloadsModeAll,
						Endpoint:                "",
						Token:                   "",
					},
					operatorNamespace,
				)

				By("waiting for the collectors to be ready")
				var firstDaemonSetCollectorReadyTimeStamp time.Time
				var firstDeploymentCollectorReadyTimeStamp time.Time
				Eventually(func(g Gomega) {
					firstDaemonSetCollectorReadyTimeStamp = findCollectorReadyLogTimestamp(g, collectorDaemonSetNameQualified)
				}, 30*time.Second, time.Second).Should(Succeed())
				Eventually(func(g Gomega) {
					firstDeploymentCollectorReadyTimeStamp = findCollectorReadyLogTimestamp(g, collectorDeploymentNameQualified)
				}, 30*time.Second, time.Second).Should(Succeed())

				daemonSetRestartCountsBeforeConfigChange := getDaemonSetCollectorPodRestartCounts(operatorNamespace)
				deploymentRestartCountsBeforeConfigChange := getDeploymentCollectorPodRestartCounts(operatorNamespace)

				By("updating the Dash0 operator configuration endpoint setting")
				newEndpoint := "ingress.eu-east-1.aws.dash0-dev.com:4317"
				updateOperatorConfigurationExportEndpoint(newEndpoint)

				By("verify that the config maps have been updated by the controller")
				verifyDaemonSetCollectorConfigMapContainsString(operatorNamespace, newEndpoint)
				verifyDeploymentCollectorConfigMapContainsString(operatorNamespace, newEndpoint)

				verifyCollectorHasReloadedItsConfiguration(
					collectorDaemonSetNameQualified,
					firstDaemonSetCollectorReadyTimeStamp,
				)
				verifyCollectorHasReloadedItsConfiguration(
					collectorDeploymentNameQualified,
					firstDeploymentCollectorReadyTimeStamp,
				)

				// Verify that the collector has reloaded the configuration in-process, instead of restarting the process.
				By("verify that the collectors have not restarted")
				daemonSetRestartCountsAfterConfigChange := getDaemonSetCollectorPodRestartCounts(operatorNamespace)
				Expect(daemonSetRestartCountsAfterConfigChange).To(HaveLen(len(daemonSetRestartCountsBeforeConfigChange)))
				for podName, restartCountBefore := range daemonSetRestartCountsBeforeConfigChange {
					restartCountAfter, ok := daemonSetRestartCountsAfterConfigChange[podName]
					Expect(ok).To(BeTrue(), "daemonset collector pod is missing after config change")
					Expect(restartCountAfter).To(
						Equal(restartCountBefore),
						fmt.Sprintf(
							"Pod %s had a restart count of %d before the config change, and now has a restart count of %d,",
							podName,
							restartCountBefore,
							restartCountAfter,
						)+". This means it has been restarted due to the config change. This is unexpected, it should have "+
							"reloaded the configuration in-process.",
					)
				}
				deploymentRestartCountsAfterConfigChange := getDeploymentCollectorPodRestartCounts(operatorNamespace)
				Expect(deploymentRestartCountsAfterConfigChange).To(HaveLen(len(deploymentRestartCountsBeforeConfigChange)))
				for podName, restartCountBefore := range deploymentRestartCountsBeforeConfigChange {
					restartCountAfter, ok := deploymentRestartCountsAfterConfigChange[podName]
					Expect(ok).To(BeTrue(), "deployment collector pod is missing after config change")
					Expect(restartCountAfter).To(
						Equal(restartCountBefore),
						fmt.Sprintf(
							"Pod %s had a restart count of %d before the config change, and now has a restart count of %d,",
							podName,
							restartCountBefore,
							restartCountAfter,
						)+". This means it has been restarted due to the config change. This is unexpected, it should have "+
							"reloaded the configuration in-process.",
					)
				}
			})
		})

		Describe("when component settings are configured via Helm and in the operator configuration resource", func() {
			BeforeAll(func() {
				By("deploy the Dash0 operator with a DaemonSet toleration")
				deployOperatorWithoutAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					map[string]string{
						"operator.collectors.daemonSetTolerations[0].key":      "e2e-helm-toleration",
						"operator.collectors.daemonSetTolerations[0].operator": "Exists",
					},
				)
				time.Sleep(10 * time.Second)
			})

			AfterAll(func() {
				undeployOperator(operatorNamespace)
			})

			AfterEach(func() {
				undeployDash0OperatorConfigurationResource()
			})

			It("should apply the settings of the resource and warn about the Helm value it overrides", func() {
				deployDash0OperatorConfigurationResource(dash0OperatorConfigurationValues{
					SelfMonitoringEnabled:      false,
					Endpoint:                   defaultEndpoint,
					Token:                      defaultToken,
					ApiEndpoint:                dash0ApiMockServiceBaseUrl,
					ClusterName:                e2eKubernetesContext,
					TelemetryCollectionEnabled: true,
				}, operatorNamespace, operatorHelmChart)

				By("verifying that the DaemonSet uses the toleration provided via Helm")
				Eventually(func(g Gomega) {
					g.Expect(readCollectorDaemonSetField(g, operatorNamespace, "{.spec.template.spec.tolerations[*].key}")).
						To(Equal("e2e-helm-toleration"))
				}, 60*time.Second, time.Second).Should(Succeed())

				By("adding component settings to the Dash0 operator configuration resource")
				output, err := run(exec.Command(
					"kubectl",
					"patch",
					"Dash0OperatorConfiguration",
					dash0OperatorConfigurationResourceManuallyManagedName,
					"--type",
					"merge",
					"-p",
					`{"spec":{"components":{"daemonSetCollector":{`+
						`"tolerations":[{"key":"e2e-resource-toleration","operator":"Exists"}],`+
						`"labels":{"e2e-component-label":"from-resource"},`+
						`"collectorContainerResources":{"limits":{"memory":"550Mi"},"gomemlimit":"400MiB"}}}}}`,
				))
				Expect(err).ToNot(HaveOccurred())
				Expect(output).To(ContainSubstring(
					"spec.components.daemonSetCollector.tolerations overrides the custom Helm value " +
						"operator.collectors.daemonSetTolerations"))

				By("verifying that the DaemonSet uses the settings of the resource")
				Eventually(func(g Gomega) {
					g.Expect(readCollectorDaemonSetField(g, operatorNamespace, "{.spec.template.spec.tolerations[*].key}")).
						To(Equal("e2e-resource-toleration"))
					g.Expect(readCollectorDaemonSetField(g, operatorNamespace, "{.metadata.labels.e2e-component-label}")).
						To(Equal("from-resource"))
					collector := `{.spec.template.spec.containers[?(@.name=="opentelemetry-collector")]`
					g.Expect(readCollectorDaemonSetField(g, operatorNamespace, collector+".resources.limits.memory}")).
						To(Equal("550Mi"))
					// The request is not set in the resource and keeps its default.
					g.Expect(readCollectorDaemonSetField(g, operatorNamespace, collector+".resources.requests.memory}")).
						To(Equal("500Mi"))
					g.Expect(readCollectorDaemonSetField(g, operatorNamespace,
						collector+`.env[?(@.name=="GOMEMLIMIT")].value}`)).To(Equal("400MiB"))
				}, 60*time.Second, time.Second).Should(Succeed())
			})
		})

		Describe("when deleting the Dash0OperatorConfiguration resource", func() {
			BeforeAll(func() {
				By("deploy the Dash0 operator")
				deployOperatorWithoutAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					nil,
				)
				time.Sleep(10 * time.Second)
			})

			AfterAll(func() {
				undeployDash0OperatorConfigurationResource()
				undeployOperator(operatorNamespace)
			})

			//nolint:lll
			It("should remove the OpenTelemetry collector", func() {
				deployDash0OperatorConfigurationResource(dash0OperatorConfigurationValues{
					SelfMonitoringEnabled:      false,
					Endpoint:                   defaultEndpoint,
					Token:                      defaultToken,
					ApiEndpoint:                dash0ApiMockServiceBaseUrl,
					ClusterName:                e2eKubernetesContext,
					TelemetryCollectionEnabled: true,
				}, operatorNamespace, operatorHelmChart)

				undeployDash0OperatorConfigurationResource()

				verifyThatCollectorIsRemovedEventually()
			})
		})

		Describe("operator installation", func() {

			It("should fail if asked to create an operator configuration resource with invalid settings", func() {
				err := deployOperator(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					&startup.OperatorConfigurationValues{
						Endpoint: testUtil.EndpointDash0Test,
						// no token, no secret ref
						TelemetryCollectionEnabled: true,
					},
					nil,
				)
				Expect(err).To(
					MatchError(
						ContainSubstring("operator.dash0Export.enabled is set to true, but neither " +
							"operator.dash0Export.token nor operator.dash0Export.secretRef.name & " +
							"operator.dash0Export.secretRef.key have been provided.")))
			})
		})

		Describe("operator removal", Label(e2eShard3Label), func() {

			const (
				namespace1 = "e2e-test-ns-removal-1"
				namespace2 = "e2e-test-ns-removal-2"
			)

			BeforeAll(func() {
				By("creating test namespaces")
				recreateNamespace(namespace1)
				recreateNamespace(namespace2)
			})

			AfterEach(func() {
				undeployDash0MonitoringResource(namespace1)
				undeployDash0MonitoringResource(namespace2)
				undeployOperator(operatorNamespace)
			})

			AfterAll(func() {
				By("removing test namespaces")
				_ = runAndIgnoreOutput(exec.Command("kubectl", "delete", "ns", namespace1))
				_ = runAndIgnoreOutput(exec.Command("kubectl", "delete", "ns", namespace2))
				undeployOperator(operatorNamespace)
			})

			configs := []removalTestNamespaceConfig{
				{
					namespace:    "e2e-test-ns-removal-1",
					workloadType: workloadTypeDaemonSet,
					runtime:      runtimeTypeNodeJs,
				},
				{
					namespace:    "e2e-test-ns-removal-2",
					workloadType: workloadTypeDeployment,
					runtime:      runtimeTypeJvm,
				},
			}

			deployWorkloadsAndOperatorThenUninstallAndVerify := func(autoNamespaceMonitoring bool) {
				monitoringResourceName := dash0MonitoringResourceName
				var additionalHelmParameters map[string]string
				if autoNamespaceMonitoring {
					monitoringResourceName = util.MonitoringAutoResourceDefaultName
					additionalHelmParameters = map[string]string{
						"operator.autoMonitorNamespaces.enabled":                    "true",
						"operator.autoMonitorNamespaces.labelSelector":              "dash0.com/e2e-removal-auto-opt-in==true",
						"operator.monitoringTemplate.spec.instrumentWorkloads.mode": "all",
					}
					for _, config := range configs {
						recreateNamespaceWithLabel(
							config.namespace,
							map[string]string{"dash0.com/e2e-removal-auto-opt-in": "\"true\""},
						)
					}
				}

				By("deploying workloads")
				testIds := make(map[string]string)
				for _, config := range configs {
					testIds[config.workloadType.workloadTypeString] =
						generateNewTestId(config.runtime, config.workloadType)
				}

				runInParallel(configs, func(config removalTestNamespaceConfig) {
					By(fmt.Sprintf("deploying the %s %s to namespace %s",
						config.runtime.runtimeTypeLabel,
						config.workloadType.workloadTypeString,
						config.namespace,
					))
					Expect(installTestAppWorkload(
						config.runtime,
						config.workloadType,
						config.namespace,
						testIds[config.workloadType.workloadTypeString],
						nil,
						nil,
					)).To(Succeed())
				})

				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					additionalHelmParameters,
				)
				runInParallel(configs, func(config removalTestNamespaceConfig) {
					if autoNamespaceMonitoring {
						waitForMonitoringResourceToBecomeAvailable(config.namespace, monitoringResourceName)
					} else {
						deployDash0MonitoringResourceWithRetry(
							config.namespace,
							dash0MonitoringValuesDefault,
							operatorNamespace,
						)
					}
				})

				runInParallel(configs, func(config removalTestNamespaceConfig) {
					By(fmt.Sprintf("verifying that the %s %s has been instrumented by the controller",
						config.runtime.runtimeTypeLabel,
						config.workloadType.workloadTypeString,
					))
					verifyThatWorkloadHasBeenInstrumented(
						config.namespace,
						config.runtime,
						config.workloadType,
						testIds[config.workloadType.workloadTypeString],
						images,
						"controller",
					)
				})

				undeployOperator(operatorNamespace)

				runInParallel(configs, func(config removalTestNamespaceConfig) {
					verifyThatInstrumentationHasBeenReverted(
						config.namespace,
						config.runtime,
						config.workloadType,
						testIds[config.workloadType.workloadTypeString],
						"controller",
					)
				})

				Eventually(func(g Gomega) {
					for _, config := range configs {
						verifyDash0MonitoringResourceDoesNotExist(g, config.namespace, monitoringResourceName)
					}
					verifyDash0OperatorReleaseIsNotInstalled(g, operatorNamespace)
				}).Should(Succeed())

				verifyThatCollectorIsRemovedEventually()
				verifyThatOperatorManagedClusterScopedResourcesAreRemovedEventually()
			}

			Describe("when uninstalling the operator via helm", func() {
				It("should remove all Dash0 monitoring resources and uninstrument all workloads", func() {
					deployWorkloadsAndOperatorThenUninstallAndVerify(false)
				})

				It("should remove all auto-monitoring resources and uninstrument all workloads when automatic "+
					"namespace monitoring is enabled", func() {
					deployWorkloadsAndOperatorThenUninstallAndVerify(true)
				})
			})
		})

		Context("auto-namespace monitoring", Label(e2eShard3Label), func() {

			const (
				namespaceExisting              = "e2e-test-ns-existing"
				namespaceExistingAlwaysOptIn   = "e2e-test-ns-existing-opt-in"
				namespaceExistingDefaultOptOut = "e2e-test-ns-existing-opt-out"
				namespaceNew                   = "e2e-test-ns-new"
				namespaceNewAlwaysOptIn        = "e2e-test-ns-new-opt-in"
				namespaceNewDefaultOptOut      = "e2e-test-ns-new-opt-out"
			)

			var (
				workloadTestConfigExisting = runtimeWorkloadTestConfig{
					namespace:    namespaceExisting,
					workloadType: workloadTypeDeployment,
					runtime:      runtimeTypeNodeJs,
				}
				workloadTestConfigExistingAlwaysOptIn = runtimeWorkloadTestConfig{
					namespace:    namespaceExistingAlwaysOptIn,
					workloadType: workloadTypeReplicaSet,
					runtime:      runtimeTypeNodeJs,
				}
				workloadTestConfigExistingDefaultOptOut = runtimeWorkloadTestConfig{
					namespace:    namespaceExistingDefaultOptOut,
					workloadType: workloadTypeStatefulSet,
					runtime:      runtimeTypeNodeJs,
				}
				workloadTestConfigNew = runtimeWorkloadTestConfig{
					namespace:    namespaceNew,
					workloadType: workloadTypeDeployment,
					runtime:      runtimeTypeDotnet,
				}
				workloadTestConfigNewAlwaysOptIn = runtimeWorkloadTestConfig{
					namespace:    namespaceNewAlwaysOptIn,
					workloadType: workloadTypeReplicaSet,
					runtime:      runtimeTypeDotnet,
				}
				workloadTestConfigNewDefaultOptOut = runtimeWorkloadTestConfig{
					namespace:    namespaceNewDefaultOptOut,
					workloadType: workloadTypeStatefulSet,
					runtime:      runtimeTypeDotnet,
				}

				allWorkloadTestConfigs = []runtimeWorkloadTestConfig{
					workloadTestConfigExisting,
					workloadTestConfigExistingAlwaysOptIn,
					workloadTestConfigExistingDefaultOptOut,
					workloadTestConfigNew,
					workloadTestConfigNewAlwaysOptIn,
					workloadTestConfigNewDefaultOptOut,
				}
			)

			AfterEach(func() {
				undeployDash0MonitoringResource(namespaceExisting)
				undeployDash0MonitoringResource(namespaceExistingAlwaysOptIn)
				undeployDash0MonitoringResource(namespaceExistingDefaultOptOut)
				undeployDash0MonitoringResource(namespaceNew)
				undeployDash0MonitoringResource(namespaceNewAlwaysOptIn)
				undeployDash0MonitoringResource(namespaceNewDefaultOptOut)
				removeAllTestApplications(namespaceExisting)
				removeAllTestApplications(namespaceExistingAlwaysOptIn)
				removeAllTestApplications(namespaceExistingDefaultOptOut)
				removeAllTestApplications(namespaceNew)
				removeAllTestApplications(namespaceNewAlwaysOptIn)
				removeAllTestApplications(namespaceNewDefaultOptOut)
				_ = runAndIgnoreOutput(
					exec.Command("kubectl", "delete", "ns", namespaceExisting, "--ignore-not-found"))
				_ = runAndIgnoreOutput(
					exec.Command("kubectl", "delete", "ns", namespaceExistingAlwaysOptIn, "--ignore-not-found"))
				_ = runAndIgnoreOutput(
					exec.Command("kubectl", "delete", "ns", namespaceExistingDefaultOptOut, "--ignore-not-found"))
				_ = runAndIgnoreOutput(
					exec.Command("kubectl", "delete", "ns", namespaceNew, "--ignore-not-found"))
				_ = runAndIgnoreOutput(
					exec.Command("kubectl", "delete", "ns", namespaceNewAlwaysOptIn, "--ignore-not-found"))
				_ = runAndIgnoreOutput(
					exec.Command("kubectl", "delete", "ns", namespaceNewDefaultOptOut, "--ignore-not-found"))
				undeployOperator(operatorNamespace)
			})

			It("automatically monitors namespaces when managing the operator configuration resource manually", func() {
				By("deploying the Dash0 operator")
				deployOperatorWithoutAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					nil,
				)

				testIds := make(testIdMap)

				for _, c := range allWorkloadTestConfigs {
					mapKey := getTestIdMapKey(c.runtime, c.workloadType, applicationUnderTestNamespace)
					testIds[mapKey] = generateNewTestId(c.runtime, c.workloadType)
				}

				// Part One: Verify that existing namespaces as well as newly created namespaces are auto-monitored according
				// to the default label selector.

				By("auto-monitoring test, part I: automatically monitor with the default label selector")

				recreateNamespace(namespaceExisting)
				recreateNamespaceWithLabel(
					namespaceExistingAlwaysOptIn,
					map[string]string{"dash0.com/custom-auto-opt-in": "\"true\""},
				)
				recreateNamespaceWithLabel(
					namespaceExistingDefaultOptOut,
					map[string]string{
						"dash0.com/enable":             "\"false\"",
						"dash0.com/custom-auto-opt-in": "\"true\"",
					})

				deployDash0OperatorConfigurationResource(dash0OperatorConfigurationValues{
					SelfMonitoringEnabled:          false,
					Endpoint:                       defaultEndpoint,
					Token:                          defaultToken,
					ApiEndpoint:                    dash0ApiMockServiceBaseUrl,
					ClusterName:                    e2eKubernetesContext,
					TelemetryCollectionEnabled:     true,
					AutoNamespaceMonitoringEnabled: true,
				}, operatorNamespace, operatorHelmChart)

				waitForMonitoringResourceToBecomeAvailable(namespaceExisting, util.MonitoringAutoResourceDefaultName)
				waitForMonitoringResourceToBecomeAvailable(
					namespaceExistingAlwaysOptIn,
					util.MonitoringAutoResourceDefaultName,
				)
				verifyDash0MonitoringResourceDoesNotExist(
					Default,
					namespaceExistingDefaultOptOut,
					util.MonitoringAutoResourceDefaultName,
				)

				recreateNamespace(namespaceNew)
				recreateNamespaceWithLabel(
					namespaceNewAlwaysOptIn,
					map[string]string{"dash0.com/custom-auto-opt-in": "\"true\""},
				)
				recreateNamespaceWithLabel(
					namespaceNewDefaultOptOut,
					map[string]string{
						"dash0.com/enable":             "\"false\"",
						"dash0.com/custom-auto-opt-in": "\"true\"",
					},
				)

				waitForMonitoringResourceToBecomeAvailable(namespaceNew, util.MonitoringAutoResourceDefaultName)
				waitForMonitoringResourceToBecomeAvailable(namespaceNewAlwaysOptIn, util.MonitoringAutoResourceDefaultName)
				verifyDash0MonitoringResourceDoesNotExist(
					Default,
					namespaceNewDefaultOptOut,
					util.MonitoringAutoResourceDefaultName,
				)

				deployWorkloadsInParallel(allWorkloadTestConfigs, testIds)

				runInParallel([]runtimeWorkloadTestConfig{
					workloadTestConfigExisting,
					workloadTestConfigExistingAlwaysOptIn,
					workloadTestConfigNew,
					workloadTestConfigNewAlwaysOptIn,
				}, func(c runtimeWorkloadTestConfig) {
					By(fmt.Sprintf("verifying that the %s %s in namespace %s has been instrumented",
						c.runtime.runtimeTypeLabel,
						c.workloadType.workloadTypeString,
						c.namespace,
					))
					verifyThatWorkloadHasBeenInstrumented(
						c.namespace,
						c.runtime,
						c.workloadType,
						getTestIdFromMap(testIds, c.runtime, c.workloadType, c.namespace),
						images,
						"webhook",
					)
				})
				By("the workloads in all four namespaces have been instrumented")

				runInParallel([]runtimeWorkloadTestConfig{
					workloadTestConfigExistingDefaultOptOut,
					workloadTestConfigNewDefaultOptOut,
				}, func(c runtimeWorkloadTestConfig) {
					By(fmt.Sprintf("verifying that the %s %s in namespace %s has not been instrumented",
						c.runtime.runtimeTypeLabel,
						c.workloadType.workloadTypeString,
						c.namespace,
					))
					verifyNoDash0LabelsOrOnlyOptOut(
						Default,
						c.namespace,
						c.runtime,
						c.workloadType,
						false,
					)
				})

				// Part Two: Change the label selector in the operator configuration and verifying that this change is applied
				// correctly.

				By("auto-monitoring test, part II: changing the auto-namespace-monitoring label selector")
				updateOperatorConfigurationAutoNamespaceMonitoringLabelSelector("dash0.com/custom-auto-opt-in==true")

				// The two namespaces that had opted out via the default opt-out label should now be monitored, since they
				// also have the custom opt-in label.
				waitForMonitoringResourceToBecomeAvailable(
					namespaceExistingDefaultOptOut,
					util.MonitoringAutoResourceDefaultName,
				)
				waitForMonitoringResourceToBecomeAvailable(
					namespaceNewDefaultOptOut,
					util.MonitoringAutoResourceDefaultName,
				)

				// The two namespaces that have not opted out via the default selector but also have not opted in via the
				// custom selector should now be unmonitored.
				Eventually(func(g Gomega) {
					verifyDash0MonitoringResourceDoesNotExist(
						g,
						namespaceExisting,
						util.MonitoringAutoResourceDefaultName,
					)
					verifyDash0MonitoringResourceDoesNotExist(
						g,
						namespaceNew,
						util.MonitoringAutoResourceDefaultName,
					)
				}, 30*time.Second, time.Second)

				// Check that for the two namespaces that don't opt out via the default selector and _also_ opt-in via the
				// custom selector, the monitoring resource is still there.
				waitForMonitoringResourceToBecomeAvailable(
					namespaceExistingAlwaysOptIn,
					util.MonitoringAutoResourceDefaultName,
				)
				waitForMonitoringResourceToBecomeAvailable(
					namespaceNewAlwaysOptIn,
					util.MonitoringAutoResourceDefaultName,
				)

				// Trivially modify the workloads - we run with instrumentWorkloads.mode=created-and-updated, simulate
				// a change so that the instrumentation webhook will instrument the workloads.
				runInParallel([]runtimeWorkloadTestConfig{
					workloadTestConfigExistingAlwaysOptIn,
					workloadTestConfigExistingDefaultOptOut,
					workloadTestConfigNewAlwaysOptIn,
					workloadTestConfigNewDefaultOptOut,
				}, func(c runtimeWorkloadTestConfig) {
					Expect(addLabel(
						c.namespace,
						c.workloadType.workloadTypeString,
						workloadName(c.runtime, c.workloadType),
						"dummy-label=value",
					)).To(Succeed())
				})

				// Verify that we receive telemetry from the apps in the namespaces that are now auto-monitored.
				// (workloadTestConfigExistingDefaultOptOut and workloadTestConfigNewDefaultOptOut were initially not monitored
				// before changing the label selector).
				runInParallel([]runtimeWorkloadTestConfig{
					workloadTestConfigExistingAlwaysOptIn,
					workloadTestConfigExistingDefaultOptOut,
					workloadTestConfigNewAlwaysOptIn,
					workloadTestConfigNewDefaultOptOut,
				}, func(c runtimeWorkloadTestConfig) {
					By(fmt.Sprintf("verifying that the %s %s in namespace %s has been instrumented",
						c.runtime.runtimeTypeLabel,
						c.workloadType.workloadTypeString,
						c.namespace,
					))
					verifyThatWorkloadHasBeenInstrumented(
						c.namespace,
						c.runtime,
						c.workloadType,
						getTestIdFromMap(testIds, c.runtime, c.workloadType, c.namespace),
						images,
						"webhook",
					)
				})
				By("the workloads in all four namespaces have been instrumented")

				// Verify that the apps in the namespaces that are now no longer auto-monitored have been uninstrumented. Both
				// were initially auto-monitored/instrumented.
				runInParallel([]runtimeWorkloadTestConfig{
					workloadTestConfigExisting,
					workloadTestConfigNew,
				}, func(c runtimeWorkloadTestConfig) {
					By(fmt.Sprintf("verifying that the %s %s in namespace %s has not been instrumented",
						c.runtime.runtimeTypeLabel,
						c.workloadType.workloadTypeString,
						c.namespace,
					))
					verifyNoDash0LabelsOrOnlyOptOut(
						Default,
						c.namespace,
						c.runtime,
						c.workloadType,
						false,
					)
				})

				// Part Three: Update the monitoring template and verify that all monitoring resources are updated accordingly.

				By("auto-monitoring test, part III: update the monitoring template")
				updateOperatorConfigurationMonitoringTemplateInstrumentWorkloadsMode(dash0common.InstrumentWorkloadsModeAll)
				Eventually(func(g Gomega) {
					for _, ns := range []string{
						namespaceExistingDefaultOptOut,
						namespaceNewDefaultOptOut,
						namespaceExistingAlwaysOptIn,
						namespaceNewAlwaysOptIn,
					} {
						verifyDash0MonitoringResourceInstrumentWorkloadsMode(
							g,
							ns,
							util.MonitoringAutoResourceDefaultName,
							dash0common.InstrumentWorkloadsModeAll,
						)
					}
				}, 30*time.Second, time.Second).Should(Succeed())

				// Part Four: Change the labels of two namespaces so that one previousyl unmonitored namespaces now becomes
				// monitored, and a previously monitored becomes unmonitored.

				By("auto-monitoring test, part IV: changing the labels on two namespaces now")
				// namespaceExistingAlwaysOptIn no longer opts in.
				Expect(runAndIgnoreOutput(
					exec.Command(
						"kubectl",
						"label",
						"--overwrite",
						"namespace",
						namespaceExistingAlwaysOptIn,
						"dash0.com/custom-auto-opt-in=false",
					))).To(Succeed())
				// namespaceExisting is currently unmonitored, it opts in now.
				Expect(runAndIgnoreOutput(
					exec.Command(
						"kubectl",
						"label",
						"namespace",
						namespaceExisting,
						"dash0.com/custom-auto-opt-in=true",
					))).To(Succeed())

				waitForMonitoringResourceToBecomeAvailable(namespaceExisting, util.MonitoringAutoResourceDefaultName)
				// The new resource also should have been created according to the template set in part III.
				verifyDash0MonitoringResourceInstrumentWorkloadsMode(
					Default,
					namespaceExisting,
					util.MonitoringAutoResourceDefaultName,
					dash0common.InstrumentWorkloadsModeAll,
				)
				Eventually(func(g Gomega) {
					verifyDash0MonitoringResourceDoesNotExist(
						g,
						namespaceExistingAlwaysOptIn,
						util.MonitoringAutoResourceDefaultName,
					)
				}, 30*time.Second, time.Second)

				// Since we changed the instrument workloads mode to "all" previously, the workload in namespaceExisting should
				// now be automatically instrumented.
				verifyThatWorkloadHasBeenInstrumented(
					namespaceExisting,
					workloadTestConfigExisting.runtime,
					workloadTestConfigExisting.workloadType,
					getTestIdFromMap(
						testIds,
						workloadTestConfigExisting.runtime,
						workloadTestConfigExisting.workloadType,
						namespaceExisting,
					),
					images,
					"controller",
				)
				verifyNoDash0LabelsOrOnlyOptOut(
					Default,
					namespaceExistingAlwaysOptIn,
					workloadTestConfigExistingAlwaysOptIn.runtime,
					workloadTestConfigExistingAlwaysOptIn.workloadType,
					false,
				)

				// Part Five: Delete the auto-monitoring resource in a namespace and verify that it is recreated automatically.

				By("auto-monitoring test, part V: deleting the auto-monitoring resource in namespaceExisting")
				Expect(runAndIgnoreOutput(
					exec.Command(
						"kubectl",
						"delete",
						"--namespace",
						namespaceExisting,
						"dash0monitoring",
						util.MonitoringAutoResourceDefaultName,
						"--wait",
					))).To(Succeed())

				waitForMonitoringResourceToBecomeAvailable(namespaceExisting, util.MonitoringAutoResourceDefaultName)

				// Part Six: Disable automatic namespace monitoring entirely. This deletes all remaining auto-monitoring
				// resources, and the workloads in those namespaces will be uninstrumented.

				By("auto-monitoring test, part VI: disabling automatic namespace monitoring")
				updateOperatorConfigurationAutoNamespaceMonitoringEnabled(false)

				// Namespaces that still had auto-monitoring resources at the end of part IV, which now should become unmonitored.
				namespaces := []string{
					namespaceExisting,
					namespaceExistingDefaultOptOut,
					namespaceNewDefaultOptOut,
					namespaceNewAlwaysOptIn,
				}
				wlConfigs := []runtimeWorkloadTestConfig{
					workloadTestConfigExisting,
					workloadTestConfigExistingDefaultOptOut,
					workloadTestConfigNewDefaultOptOut,
					workloadTestConfigNewAlwaysOptIn,
				}

				Eventually(func(g Gomega) {
					for _, ns := range namespaces {
						verifyDash0MonitoringResourceDoesNotExist(g, ns, util.MonitoringAutoResourceDefaultName)
					}
				}, 60*time.Second, time.Second).Should(Succeed())

				runInParallel(wlConfigs, func(c runtimeWorkloadTestConfig) {
					By(fmt.Sprintf("verifying that the %s %s in namespace %s is no longer instrumented",
						c.runtime.runtimeTypeLabel,
						c.workloadType.workloadTypeString,
						c.namespace,
					))
					Eventually(func(g Gomega) {
						verifyNoDash0LabelsOrOnlyOptOut(g, c.namespace, c.runtime, c.workloadType, false)
					}, labelChangeTimeout, pollingInterval).Should(Succeed())
				})
			})

			It("automatically monitors namespaces when managing the operator configuration resource via Helm", func() {
				testIds := make(testIdMap)

				for _, c := range allWorkloadTestConfigs {
					mapKey := getTestIdMapKey(c.runtime, c.workloadType, applicationUnderTestNamespace)
					testIds[mapKey] = generateNewTestId(c.runtime, c.workloadType)
				}

				recreateNamespaceWithLabel(
					namespaceExistingAlwaysOptIn,
					map[string]string{"dash0.com/custom-auto-opt-in": "\"true\""},
				)

				By("deploying the Dash0 operator")
				customResourceName := "auto-monitoring-resource"
				operatorConfigurationValues := startup.OperatorConfigurationValues{
					Endpoint:              defaultEndpoint,
					ApiEndpoint:           dash0ApiMockServiceBaseUrl,
					Token:                 defaultToken,
					SelfMonitoringEnabled: false,
					KubernetesInfrastructureMetricsCollectionEnabled: true,
					CollectPodLabelsAndAnnotationsEnabled:            true,
					PrometheusCrdSupportEnabled:                      false,
					TelemetryCollectionEnabled:                       true,
				}
				Expect(deployOperator(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					&operatorConfigurationValues,
					map[string]string{
						"operator.autoMonitorNamespaces.enabled":       "true",
						"operator.autoMonitorNamespaces.labelSelector": "dash0.com/custom-auto-opt-in==true",
						"operator.monitoringTemplate.metadata.name":    customResourceName,
					},
				)).To(Succeed())

				waitForMonitoringResourceToBecomeAvailable(namespaceExistingAlwaysOptIn, customResourceName)
				recreateNamespaceWithLabel(
					namespaceNewAlwaysOptIn,
					map[string]string{"dash0.com/custom-auto-opt-in": "\"true\""},
				)
				waitForMonitoringResourceToBecomeAvailable(namespaceNewAlwaysOptIn, customResourceName)

				deployWorkloadsInParallel([]runtimeWorkloadTestConfig{
					workloadTestConfigExistingAlwaysOptIn,
					workloadTestConfigNewAlwaysOptIn,
				}, testIds)
				runInParallel([]runtimeWorkloadTestConfig{
					workloadTestConfigExistingAlwaysOptIn,
					workloadTestConfigNewAlwaysOptIn,
				}, func(c runtimeWorkloadTestConfig) {
					By(fmt.Sprintf("verifying that the %s %s in namespace %s has been instrumented",
						c.runtime.runtimeTypeLabel,
						c.workloadType.workloadTypeString,
						c.namespace,
					))
					verifyThatWorkloadHasBeenInstrumented(
						c.namespace,
						c.runtime,
						c.workloadType,
						getTestIdFromMap(testIds, c.runtime, c.workloadType, c.namespace),
						images,
						"webhook",
					)
				})
				By("the workloads have been instrumented")

				By("update the monitoring template via Helm")
				Expect(upgradeOperator(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					&operatorConfigurationValues,
					map[string]string{
						"operator.autoMonitorNamespaces.enabled":                    "true",
						"operator.autoMonitorNamespaces.labelSelector":              "dash0.com/custom-auto-opt-in==true",
						"operator.monitoringTemplate.metadata.name":                 customResourceName,
						"operator.monitoringTemplate.spec.instrumentWorkloads.mode": "all",
					},
				)).To(Succeed())
				Eventually(func(g Gomega) {
					for _, ns := range []string{
						namespaceExistingAlwaysOptIn,
						namespaceNewAlwaysOptIn,
					} {
						verifyDash0MonitoringResourceInstrumentWorkloadsMode(
							g,
							ns,
							customResourceName,
							dash0common.InstrumentWorkloadsModeAll,
						)
					}
				}, 2*time.Minute, time.Second).Should(Succeed())
			})
		})

		Context("iac periodic retry", Ordered, Label(e2eShard3Label), func() {
			BeforeAll(func() {
				installDash0ApiMock()

				By("deploying the Dash0 operator with a short iac periodic retry interval")
				deployOperatorWithDefaultAutoOperationConfiguration(
					operatorNamespace,
					operatorHelmChart,
					operatorHelmChartUrl,
					"",
					&images,
					true,
					map[string]string{
						"operator.iac.periodicRetry.interval": "20s",
					},
				)

				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)
			})

			AfterEach(func() {
				clearApiMockResponseOverrides()
				cleanupStoredApiRequests()
				removeDash0ApiSyncResources(applicationUnderTestNamespace)
			})

			AfterAll(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
				uninstallDash0ApiMock()
				undeployOperator(operatorNamespace)
			})

			// Note on the magic numbers below: the operator's API client transport retries a failed request up to
			// WithTransportMaxRetries(2) times, i.e. one synchronization attempt issues up to 3 HTTP requests before it
			// is considered failed. By failing exactly apiMockFailTimesForOneSyncAttempt (= 3) requests we make the first
			// synchronization attempt fail entirely; the next request (the first request of the periodic retry attempt)
			// then succeeds. A failing item therefore receives 3 (failed) + at least 1 (successful retry) = at least 4
			// PUT requests. Without the periodic retry it would receive only 3.

			It("retries a Prometheus rule synchronization after a transient server error (HTTP 503)", func() {
				By("configuring the API mock to fail one alerting rule with HTTP 503 for the first sync attempt")
				configureApiMockResponseOverrides(apiMockResponseOverride{
					Method:         "PUT",
					RouteSubstring: "crash",
					StatusCode:     503,
					Times:          apiMockFailTimesForOneSyncAttempt,
				})

				deployPrometheusRuleResource(applicationUnderTestNamespace)

				//nolint:lll
				crashRulePutRegex := "^/api/alerting/check-rules/dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_.*crash.*\\?dataset=default$"
				//nolint:lll
				checkRuleListGetRegex := "^/api/alerting/check-rules\\?dataset=default&originPrefix=dash0-operator_.*_default_e2e-test-ns_prometheus-rules-e2e-test_"

				By("verifying the operator performs a second synchronization attempt and the rule is synchronized")
				Eventually(func(g Gomega) {
					// A second full sync attempt re-issues the GET against the check-rules list endpoint; transport-level
					// retries do not, so >= 2 list GETs proves a periodic retry happened.
					g.Expect(countCapturedApiRequests(g, "GET", checkRuleListGetRegex)).To(
						BeNumerically(">=", 2),
						"expected at least two synchronization attempts (GET check-rules list)",
					)
					// The previously failing rule must have been PUT again after the first attempt failed.
					g.Expect(countCapturedApiRequests(g, "PUT", crashRulePutRegex)).To(
						BeNumerically(">=", apiMockFailTimesForOneSyncAttempt+1),
						"expected the failing rule to be re-synchronized by the periodic retry",
					)
				}, 90*time.Second, 2*time.Second).Should(Succeed())
			})

			It("retries a Perses dashboard synchronization after rate limiting (HTTP 429)", func() {
				verifyPersesDashboardCrdConversionWebhookConfigured(operatorNamespace)

				By("configuring the API mock to fail the dashboard with HTTP 429 for the first sync attempt")
				configureApiMockResponseOverrides(apiMockResponseOverride{
					Method:         "PUT",
					RouteSubstring: "perses-dashboard-e2e-test",
					StatusCode:     429,
					Times:          apiMockFailTimesForOneSyncAttempt,
				})

				deployPersesDashboardResource(applicationUnderTestNamespace, persesDashboardV1Alpha2)

				//nolint:lll
				dashboardPutRegex := "^/api/dashboards/dash0-operator_.*_default_e2e-test-ns_perses-dashboard-e2e-test-v1alpha2\\?dataset=default$"

				By("verifying the operator performs a second synchronization attempt and the dashboard is synchronized")
				Eventually(func(g Gomega) {
					g.Expect(countCapturedApiRequests(g, "PUT", dashboardPutRegex)).To(
						BeNumerically(">=", apiMockFailTimesForOneSyncAttempt+1),
						"expected the dashboard to be re-synchronized by the periodic retry",
					)
				}, 90*time.Second, 2*time.Second).Should(Succeed())
			})

			It("retries a Dash0 spam filter synchronization after a transient server error (HTTP 503)", func() {
				By("configuring the API mock to fail the spam filter with HTTP 503 for the first sync attempt")
				configureApiMockResponseOverrides(apiMockResponseOverride{
					Method:         "PUT",
					RouteSubstring: "spam-filter-e2e-test",
					StatusCode:     503,
					Times:          apiMockFailTimesForOneSyncAttempt,
				})

				deploySpamFilterResource(applicationUnderTestNamespace)

				//nolint:lll
				spamFilterPutRegex := "^/api/spam-filters/dash0-operator_.*_default_e2e-test-ns_spam-filter-e2e-test\\?dataset=default$"

				By("verifying the operator performs a second synchronization attempt and the spam filter is synchronized")
				Eventually(func(g Gomega) {
					g.Expect(countCapturedApiRequests(g, "PUT", spamFilterPutRegex)).To(
						BeNumerically(">=", apiMockFailTimesForOneSyncAttempt+1),
						"expected the spam filter to be re-synchronized by the periodic retry",
					)
				}, 90*time.Second, 2*time.Second).Should(Succeed())
			})

			It("retries a Dash0 time series aggregation synchronization after a transient server error (HTTP 503)", func() {
				By("configuring the API mock to fail the time series aggregation with HTTP 503 for the first sync attempt")
				configureApiMockResponseOverrides(apiMockResponseOverride{
					Method:         "PUT",
					RouteSubstring: "time-series-aggregation-e2e-test",
					StatusCode:     503,
					Times:          apiMockFailTimesForOneSyncAttempt,
				})

				deployTimeSeriesAggregationResource(applicationUnderTestNamespace)

				//nolint:lll
				timeSeriesAggregationPutRegex := "^/api/time-series-aggregations/dash0-operator_.*_default_e2e-test-ns_time-series-aggregation-e2e-test\\?dataset=default$"

				//nolint:lll
				By("verifying the operator performs a second synchronization attempt and the time series aggregation is synchronized")
				Eventually(func(g Gomega) {
					g.Expect(countCapturedApiRequests(g, "PUT", timeSeriesAggregationPutRegex)).To(
						BeNumerically(">=", apiMockFailTimesForOneSyncAttempt+1),
						"expected the time series aggregation to be re-synchronized by the periodic retry",
					)
				}, 90*time.Second, 2*time.Second).Should(Succeed())
			})

			It("retries a Dash0 generative AI evaluation synchronization after a transient server error (HTTP 503)", func() {
				By("configuring the API mock to fail the generative AI evaluation with HTTP 503 for the first sync attempt")
				configureApiMockResponseOverrides(apiMockResponseOverride{
					Method:         "PUT",
					RouteSubstring: "generative-ai-evaluation-e2e-test",
					StatusCode:     503,
					Times:          apiMockFailTimesForOneSyncAttempt,
				})

				deployGenerativeAiEvaluationResource(applicationUnderTestNamespace)

				//nolint:lll
				generativeAiEvaluationPutRegex := "^/api/generative-ai-evaluations/dash0-operator_.*_default_e2e-test-ns_generative-ai-evaluation-e2e-test\\?dataset=default$"

				//nolint:lll
				By("verifying the operator performs a second synchronization attempt and the generative AI evaluation is synchronized")
				Eventually(func(g Gomega) {
					g.Expect(countCapturedApiRequests(g, "PUT", generativeAiEvaluationPutRegex)).To(
						BeNumerically(">=", apiMockFailTimesForOneSyncAttempt+1),
						"expected the generative AI evaluation to be re-synchronized by the periodic retry",
					)
				}, 90*time.Second, 2*time.Second).Should(Succeed())
			})
		})

	}) // end of suite "without an existing operator deployment"

	// Prometheus CRD tests
	Context("with an existing operator deployment and prometheusCrdSupport enabled", func() {
		BeforeAll(func() {
			By("deploying the Dash0 operator")
			deployOperatorWithDefaultAutoOperationConfiguration(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				true,
				map[string]string{
					"operator.prometheusCrdSupportEnabled": "true",
				},
			)
		})

		AfterAll(func() {
			undeployOperator(operatorNamespace)
		})

		Describe("without any Dash0 monitoring resources", func() {
			It("should not deploy the OpenTelemetry target-allocator", func() {
				verifyThatTargetAllocatorIsNotDeployed(operatorNamespace)
			})
		})

		Describe("with a deployed Dash0 monitoring resource but prometheusScraping.enabled=false", func() {
			BeforeAll(func() {
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringWithScrapingDisabled,
					operatorNamespace,
				)
			})

			AfterAll(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
			})

			It("should not deploy the OpenTelemetry target-allocator", func() {
				verifyThatTargetAllocatorIsNotDeployed(operatorNamespace)
			})
		})

		Describe("with a deployed Dash0 monitoring resource and prometheusScraping.enabled=true", func() {
			BeforeAll(func() {
				deployDash0MonitoringResourceWithRetry(
					applicationUnderTestNamespace,
					dash0MonitoringValuesDefault,
					operatorNamespace,
				)
			})

			AfterAll(func() {
				undeployDash0MonitoringResource(applicationUnderTestNamespace)
			})

			It("should deploy the OpenTelemetry target-allocator", func() {
				waitForTargetAllocatorToStart(operatorNamespace)
			})

			Describe("with a deployed test application and ServiceMonitor", func() {
				var timestampLowerBound time.Time

				BeforeAll(func() {
					timestampLowerBound = time.Now()
					By("installing the Node.js deployment")
					Expect(installNodeJsDeploymentWithServiceMonitor(applicationUnderTestNamespace)).To(Succeed())
				})

				It("should collect metrics from the app's /metrics endpoint", func() {
					By("waiting for prometheus receiver metrics")
					Eventually(func(g Gomega) {
						verifyPrometheusMetricsIgnoreNamespaceChecks(g, timestampLowerBound)
					}, 90*time.Second, time.Second).Should(Succeed())
				})

			})

			Describe("with a deployed test application and PodMonitor", func() {
				var timestampLowerBound time.Time

				BeforeAll(func() {
					timestampLowerBound = time.Now()
					By("installing the Node.js deployment")
					Expect(installNodeJsDeploymentWithPodMonitor(applicationUnderTestNamespace)).To(Succeed())
				})

				It("should collect metrics from the app's /metrics endpoint", func() {
					By("waiting for prometheus receiver metrics")
					Eventually(func(g Gomega) {
						verifyPrometheusMetricsIgnoreNamespaceChecks(g, timestampLowerBound)
					}, 90*time.Second, time.Second).Should(Succeed())
				})

			})
		})
	})

	Context("with an existing operator deployment and Kubernetes object collection enabled", func() {
		BeforeAll(func() {
			By("deploying the Dash0 operator with Kubernetes object collection enabled")
			deployOperatorWithDefaultAutoOperationConfiguration(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				false,
				map[string]string{
					"operator.kubernetesObjectCollection.enabled": "true",
				},
			)
		})

		AfterAll(func() {
			undeployOperator(operatorNamespace)
		})

		AfterEach(func() {
			undeployDash0MonitoringResource(applicationUnderTestNamespace)
		})

		It("collects Kubernetes object manifests with environment variable values masked", func() {
			timestampLowerBound := time.Now()

			// Kubernetes object collection requires both switches: the cluster-wide one on the operator configuration
			// resource (enabled via the Helm value above) and the per-namespace opt-in on the monitoring resource.
			deployDash0MonitoringResourceWithRetry(
				applicationUnderTestNamespace,
				dash0MonitoringValuesWithKubernetesObjectCollection,
				operatorNamespace,
			)

			By(
				fmt.Sprintf(
					"waiting for a Kubernetes object record for the test deployment with masked env values to be "+
						"collected after min timestamp %v",
					timestampLowerBound,
				))

			// The k8s_objects receiver only starts watching after the operator has rendered the collector
			// configuration and the collector has loaded it. We repeatedly install and uninstall a test workload to
			// make sure an object change happens _after_ the watch has been established.
			Eventually(func(g Gomega) {
				g.Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
				g.Expect(uninstallNodeJsRelease(applicationUnderTestNamespace)).To(Succeed())
				verifyAtLeastOneKubernetesObjectRecord(
					g,
					timestampLowerBound,
					"deployments",
					"dash0-operator-nodejs-20-express-test-deployment",
					// The deployment sets the PORT env var; the collector's redaction processor must mask its
					// value before the manifest leaves the cluster.
					`"name":"PORT","value":"****"`,
					`"value":"1207"`,
				)
			}, 3*time.Minute, 1*time.Second).Should(Succeed())
		})
	})

	Context("with an existing operator deployment and profiling enabled", func() {
		BeforeAll(func() {
			By("deploying the Dash0 operator with the eBPF profiler enabled")
			deployOperatorWithDefaultAutoOperationConfiguration(
				operatorNamespace,
				operatorHelmChart,
				operatorHelmChartUrl,
				"",
				&images,
				false,
				map[string]string{
					"operator.ebpfProfilerEnabled": "true",
					// kind nodes run in their own PID namespace, see helm-chart/dash0-operator/docs/profiling.md.
					"operator.ebpfProfiler.pidNamespaceTranslationMode": "auto",
				},
			)
			minTimestampCollectorConfigReload := time.Now()
			deployDash0MonitoringResourceWithRetry(
				applicationUnderTestNamespace,
				dash0MonitoringValuesDefault,
				operatorNamespace,
			)
			Expect(installNodeJsDeployment(applicationUnderTestNamespace)).To(Succeed())
			waitForEbpfProfilerToStart(operatorNamespace)
			// The daemonset collectors drop profiles from namespaces that are not monitored. Each collector pod picks up
			// the updated config map with a delay of up to a minute, so polling for profiles before every pod has
			// reloaded its configuration can miss the profiles from the application under test.
			verifyDaemonSetCollectorConfigMapContainsString(
				operatorNamespace,
				fmt.Sprintf(`and resource.attributes["k8s.namespace.name"] != "%s"`, applicationUnderTestNamespace),
			)
			verifyCollectorHasReloadedItsConfiguration(collectorDaemonSetNameQualified, minTimestampCollectorConfigReload)
		})

		AfterAll(func() {
			removeAllTestApplications(applicationUnderTestNamespace)
			undeployDash0MonitoringResource(applicationUnderTestNamespace)
			undeployOperator(operatorNamespace)
		})

		// Note: This does currently not test whether undesired profiles (e.g. from the operator namespace) are dropped,
		// but we have good coverage via the unit tests for that.
		Describe("profiling data collection", func() {
			It("should collect profiles", func() {
				By("waiting for profiles to be captured")
				timestampLowerBound := time.Now()
				Eventually(func(g Gomega) {
					// The profiler only samples processes that are on CPU. A single request per poll is too cheap to be
					// sampled reliably, hence the burst.
					for range 100 {
						sendRequest(g, runtimeTypeNodeJs, workloadTypeDeployment, "/dash0-k8s-operator-test", "")
					}
					verifyProfiles(g, timestampLowerBound, applicationUnderTestNamespace)
				}, 120*time.Second, 5*time.Second).Should(Succeed())
				By("matching profiles have been received")
			})
		})
	})
})

type runtimeWorkloadTestConfig struct {
	runtime      runtimeType
	workloadType workloadType
	namespace    string
}

func (c runtimeWorkloadTestConfig) GetMapKey() string {
	return getTestIdMapKey(c.runtime, c.workloadType, c.namespace)
}

func (c runtimeWorkloadTestConfig) GetLabel() string {
	return fmt.Sprintf("%s %s %s", c.runtime.runtimeTypeLabel, c.workloadType.workloadTypeString, c.namespace)
}

type deployHelmChartConfig struct {
	runtime       runtimeType
	workloadTypes []workloadType
	namespace     string
}

func (c deployHelmChartConfig) GetMapKey() string {
	return fmt.Sprintf("%s:%s", c.runtime.runtimeTypeLabel, c.namespace)
}

func (c deployHelmChartConfig) GetLabel() string {
	workloadTypeStrings := make([]string, 0, len(c.workloadTypes))
	for _, wt := range c.workloadTypes {
		workloadTypeStrings = append(workloadTypeStrings, wt.workloadTypeString)
	}
	return fmt.Sprintf(
		"deploy %s test app (workload types: %s) to namespace %s",
		c.runtime.runtimeTypeLabel,
		strings.Join(workloadTypeStrings, ", "),
		c.namespace,
	)
}

func deployWorkloadsInParallel(workloadTestConfigs []runtimeWorkloadTestConfig, testIds testIdMap) {
	// group test config workloads by runtime
	deployConfigMap := make(map[string]deployHelmChartConfig)
	for _, testCfg := range workloadTestConfigs {
		key := testCfg.runtime.runtimeTypeLabel + ":" + testCfg.namespace
		if deployConfig, ok := deployConfigMap[key]; ok {
			deployConfig.workloadTypes = append(deployConfig.workloadTypes, testCfg.workloadType)
			deployConfigMap[key] = deployConfig
		} else {
			deployConfigMap[key] = deployHelmChartConfig{
				runtime:       testCfg.runtime,
				workloadTypes: []workloadType{testCfg.workloadType},
				namespace:     testCfg.namespace,
			}
		}
	}

	By("deploying all workloads")
	runInParallel(slices.Collect(maps.Values(deployConfigMap)), func(deployConfig deployHelmChartConfig) {
		Expect(installTestAppWorkloads(
			deployConfig.runtime,
			deployConfig.workloadTypes,
			deployConfig.namespace,
			testIds,
		)).To(Succeed())
	})
	By("all workloads have been deployed")
}

type removalTestNamespaceConfig struct {
	namespace    string
	workloadType workloadType
	runtime      runtimeType
}

func (c removalTestNamespaceConfig) GetMapKey() string {
	return getTestIdMapKey(c.runtime, c.workloadType, c.namespace)
}

func (c removalTestNamespaceConfig) GetLabel() string {
	return fmt.Sprintf("%s %s (%s)", c.runtime.runtimeTypeLabel, c.workloadType.workloadTypeString, c.namespace)
}

func cleanupAll() {
	if applicationUnderTestNamespace != "default" {
		By("removing namespace for application under test")
		_ = runAndIgnoreOutput(exec.Command("kubectl", "delete", "ns", applicationUnderTestNamespace, "--ignore-not-found"))
	}
	uninstallDecisionMakerMock()
	uninstallControlPlaneMock()
	uninstallDash0ApiMock()
	undeployOperator(operatorNamespace)
	uninstallOtlpSink(&cleanupSteps)
}

func determineUrls() {
	port := defaultIngressPort
	if portEnvVarValue := os.Getenv("INGRESS_PORT"); portEnvVarValue != "" {
		port = portEnvVarValue
	}
	determineTestAppBaseUrl(port)
	determineTelemetryMatcherUrl(port)
	determineDash0ApiMockBaseUrl(port)
	determineControlPlaneMockBaseUrl(port)
	determineDecisionMakerMockBaseUrl(port)
	determineOutboundConnectorMockBaseUrl(port)
}
