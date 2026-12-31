// SPDX-FileCopyrightText: Copyright 2025 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
)

const (
	// maxCollectedLogsDirNameBytes is the maximum length of a file name on Linux and macOS.
	maxCollectedLogsDirNameBytes = 255
	// charactersReplacedInCollectedLogsPaths are the path separator and the characters that actions/upload-artifact
	// rejects in file paths, which would fail the upload of all collected logs.
	charactersReplacedInCollectedLogsPaths = "/\":<>|*?\r\n"
)

var (
	// collectedLogsBaseDir is relative to the root of the repository, E2E_LOGS_DIR overrides it.
	collectedLogsBaseDir = "test-resources/e2e/logs"
	collectionIssueLog   = "_collection-issues.log"
)

func createDirAndDeleteOldCollectedLogs() {
	By("deleting old collected Kubernetes logs")
	_ = os.RemoveAll(collectedLogsBaseDir)
	_ = os.MkdirAll(collectedLogsBaseDir, 0755)
}

// collectedLogsDirName returns the texts of the spec and all its containers, with "_" in place of characters that a
// file name or an artifact upload does not allow. A name that is too long for a file name starts with a hash of the
// full name instead of its beginning, which keeps it unique.
func collectedLogsDirName(specReport SpecReport) string {
	allTestNodeTexts := append(specReport.ContainerHierarchyTexts, specReport.LeafNodeText)
	fullyQualifiedTestName := strings.Join(allTestNodeTexts, " - ")
	dirName := replaceCharactersNotAllowedInCollectedLogsPaths(fullyQualifiedTestName)
	if len(dirName) <= maxCollectedLogsDirNameBytes {
		return dirName
	}

	hash := fnv.New32a()
	_, _ = hash.Write([]byte(fullyQualifiedTestName))
	prefix := fmt.Sprintf("%08x - ", hash.Sum32())
	tail := dirName[len(dirName)-(maxCollectedLogsDirNameBytes-len(prefix)):]
	if separatorIndex := strings.Index(tail, " - "); separatorIndex >= 0 {
		tail = tail[separatorIndex+len(" - "):]
	}
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return prefix + tail
}

// replaceCharactersNotAllowedInCollectedLogsPaths returns s with "_" in place of characters that a file name or an
// artifact upload does not allow.
func replaceCharactersNotAllowedInCollectedLogsPaths(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(charactersReplacedInCollectedLogsPaths, r) {
			return '_'
		}
		return r
	}, s)
}

func collectPodInfoAndLogs(specReport SpecReport) {
	outputPath := path.Join(collectedLogsBaseDir, collectedLogsDirName(specReport))
	By(
		fmt.Sprintf(
			"!! A failure has occurred. Collecting information about pods and their logs in \"%s\"",
			outputPath,
		))
	if err := os.MkdirAll(outputPath, 0755); err != nil {
		e2ePrint(
			"Error in collectPodInfoAndLogs, cannot create directory \"%s\": %s\n",
			outputPath,
			err.Error(),
		)
		return
	}

	writeToFile([]byte(specReport.Failure.Message), outputPath, "_failure-message.txt")
	serializeToFile(specReport.Failure.Location, outputPath, "_failure-location.txt")
	serializeToFile(specReport.Failure.FailureNodeLocation, outputPath, "_failure-node-location.txt")

	executeCommandAndStoreOutput(
		fmt.Sprintf("kubectl -n %s describe deployment dash0-operator-controller",
			operatorNamespace), outputPath)
	executeCommandAndStoreOutput(
		fmt.Sprintf("kubectl -n %s describe daemonset e2e-tests-operator-hr-opentelemetry-collector-agent-daemonset",
			operatorNamespace), outputPath)
	executeCommandAndStoreOutput(
		fmt.Sprintf("kubectl -n %s describe deployment e2e-tests-operator-hr-cluster-metrics-collector-deployment",
			operatorNamespace), outputPath)
	executeCommandAndStoreOutput(
		fmt.Sprintf("kubectl -n %s describe deployment e2e-tests-operator-hr-signal-control-collector-deployment",
			operatorNamespace), outputPath)
	executeCommandAndStoreOutput(
		fmt.Sprintf("kubectl -n %s describe deployment e2e-tests-operator-hr-opentelemetry-target-allocator-deployment",
			operatorNamespace), outputPath)
	executeCommandAndStoreOutput(
		fmt.Sprintf("kubectl -n %s describe daemonset %s",
			operatorNamespace, ebpfProfilerDaemonSetName), outputPath)

	e2eTestNamespaces := getNamespacesWithPrefix("e2e-test-ns", outputPath)
	for _, namespace := range append([]string{
		certManagerNamespace,
		controlPlaneMockNamespace,
		dash0ApiMockNamespace,
		decisionMakerMockNamespace,
		ingressNginxNamespace,
		operatorNamespace,
		otlpSinkNamespace,
		outboundConnectorMockNamespace,
	}, e2eTestNamespaces...) {
		executeCommandAndStoreOutput(fmt.Sprintf("kubectl -n %s get pods", namespace), outputPath)
		executeCommandAndStoreOutput(fmt.Sprintf("kubectl -n %s describe pods", namespace), outputPath)
		getPodLogs(namespace, outputPath)
		executeCommandAndStoreOutput(fmt.Sprintf("kubectl -n %s get configmaps", namespace), outputPath)
		executeCommandAndStoreOutput(fmt.Sprintf("kubectl -n %s describe configmaps", namespace), outputPath)
	}
	executeCommandAndStoreOutput("kubectl get --all-namespaces dash0monitorings.operator.dash0.com", outputPath)
	executeCommandAndStoreOutput("kubectl describe --all-namespaces dash0monitorings.operator.dash0.com", outputPath)
	executeCommandAndStoreOutput("kubectl get dash0operatorconfigurations.operator.dash0.com", outputPath)
	executeCommandAndStoreOutput("kubectl describe dash0operatorconfigurations.operator.dash0.com", outputPath)
	executeCommandAndStoreOutput(
		fmt.Sprintf(
			"kubectl get clusterroles,clusterrolebindings --selector %s --output yaml --show-managed-fields",
			operatorManagedResourcesSelector,
		),
		outputPath,
	)
	By(fmt.Sprintf(
		"!! Information about pods and their logs have been collected in \"%s\"\n",
		outputPath,
	))
}

// getOperatorManagerLogs returns the full accumulated stdout of the operator-manager deployment.
func getOperatorManagerLogs() (string, error) {
	return run(exec.Command(
		"kubectl",
		"-n",
		operatorNamespace,
		"logs",
		"deployment/dash0-operator-controller",
		"--all-containers=true",
		"--tail=-1",
	))
}

func getPodLogs(namespace string, outputPath string) {
	podNames := getPodNames(namespace, outputPath)
	for _, podName := range podNames {
		executeCommandAndStoreOutput(
			fmt.Sprintf(
				"kubectl -n %s logs %s --all-containers=true",
				namespace,
				podName,
			),
			outputPath,
		)
	}
}

func getPodNames(namespace string, outputPath string) []string {
	podsJson, err := run(exec.Command("kubectl", "-n", namespace, "get", "pods", "--output=json"))
	if err != nil {
		logCollectionIssue(
			"Error in collectPodInfoAndLogs when running kubectl get pods to fetch pod names: %s",
			outputPath,
			err.Error(),
		)
		return nil
	}
	var parsedOutput map[string]interface{}
	if err = json.Unmarshal([]byte(podsJson), &parsedOutput); err != nil {
		logCollectionIssue(
			"Error in collectPodInfoAndLogs when parsing the output of kubectl get pods to fetch pod names: %s",
			outputPath,
			err.Error(),
		)
		return nil
	}
	podItems, ok := parsedOutput["items"].([]interface{})
	if !ok {
		logCollectionIssue(
			"Unexpected JSON structure for output of kubectl get pods to fetch pod names:\n%s",
			outputPath,
			podsJson,
		)
		return nil
	}

	podNames := make([]string, 0, len(podItems))
	for podIdx, podItemRaw := range podItems {
		podItem, ok := podItemRaw.(map[string]interface{})
		if !ok {
			logCollectionIssue(
				"Unexpected JSON structure for pod item %d when fetching pod names:\n%s",
				outputPath,
				podIdx,
				podsJson,
			)
			continue
		}
		podMetadata, ok := podItem["metadata"].(map[string]interface{})
		if !ok {
			logCollectionIssue(
				"Unexpected JSON structure for pod metadata at index %d when fetching pod names:\n%s",
				outputPath,
				podIdx,
				podsJson,
			)
			continue
		}
		podNameRaw := podMetadata["name"]
		if podNameRaw == nil {
			logCollectionIssue(
				"Pod metadata for item %d does not have a name attribute:\n%s",
				outputPath,
				podIdx,
				podsJson,
			)
			continue
		}
		podName, ok := podNameRaw.(string)
		if !ok {
			logCollectionIssue(
				"Pod name for item %d is not a string:\n%s",
				outputPath,
				podIdx,
				podsJson,
			)
			continue
		}
		podNames = append(podNames, podName)
	}
	return podNames
}

func executeCommandAndStoreOutput(fullCommandLine string, outputPath string) {
	commandParts := strings.Split(fullCommandLine, " ")
	fileName := replaceCharactersNotAllowedInCollectedLogsPaths(strings.Join(commandParts, "_")) + ".txt"

	output, err := run(exec.Command(commandParts[0], commandParts[1:]...), false)
	if err != nil {
		logCollectionIssue(
			"Error in collectPodInfoAndLogs for command: \"%s\": %s",
			outputPath,
			fullCommandLine,
			err.Error(),
		)
		return
	}

	content := slices.Concat(
		[]byte(fmt.Sprintf("output of command \"%s\":\n\n", fullCommandLine)),
		[]byte(output),
	)
	writeToFile(content, outputPath, fileName)
}

func serializeToFile(value any, outputPath string, filename string) {
	if content, err := json.Marshal(value); err != nil {
		e2ePrint(
			"Error in collectPodInfoAndLogs when serializing content for file \"%s\": %s\n",
			filename,
			err.Error(),
		)
	} else {
		writeToFile(content, outputPath, filename)
	}
}

func logCollectionIssue(format string, outputPath string, a ...any) {
	appendToFile(
		[]byte(strings.TrimSuffix(fmt.Sprintf(format, a...), "\n")+"\n"),
		outputPath,
		collectionIssueLog,
	)
}

func writeToFile(content []byte, outputPath string, filename string) {
	fullFileName := path.Join(outputPath, filename)
	if err := os.WriteFile(fullFileName, content, 0644); err != nil {
		e2ePrint(
			"Error in collectPodInfoAndLogs when writing to file \"%s\": %s\n",
			fullFileName,
			err.Error(),
		)
	}
}

func appendToFile(content []byte, outputPath string, filename string) {
	fullFileName := path.Join(outputPath, filename)
	f, err := os.OpenFile(fullFileName, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		e2ePrint(
			"Error in collectPodInfoAndLogs when opening the file \"%s\" for appending: %s\n",
			fullFileName,
			err.Error(),
		)
		return
	}
	defer func() {
		if err := f.Close(); err != nil {
			e2ePrint(
				"Error in collectPodInfoAndLogs when closing the file \"%s\" after appending: %s\n",
				fullFileName,
				err.Error(),
			)
		}
	}()
	if _, err = f.Write(content); err != nil {
		e2ePrint(
			"Error in collectPodInfoAndLogs when appending to file \"%s\": %s\n",
			fullFileName,
			err.Error(),
		)
	}
}

func getNamespacesWithPrefix(prefix string, outputPath string) []string {
	namespacesOutput, err := run(
		exec.Command("kubectl", "get", "namespaces", "--output=jsonpath={.items[*].metadata.name}"))
	if err != nil {
		logCollectionIssue(
			"Error in collectPodInfoAndLogs when running kubectl get namespaces: %s",
			outputPath,
			err.Error(),
		)
		return nil
	}
	var result []string
	for _, ns := range strings.Fields(namespacesOutput) {
		if strings.HasPrefix(ns, prefix) {
			result = append(result, ns)
		}
	}
	return result
}
