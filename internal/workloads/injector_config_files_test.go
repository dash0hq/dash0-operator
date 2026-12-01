// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package workloads

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/dash0hq/dash0-operator/internal/util"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	injectorConfigDirectoryInRepository = "../../images/instrumentation/opentelemetry-injector"
	autoInstrumentationDisabledKey      = "auto_instrumentation_disabled="
)

var _ = Describe("the injector config files generated for the instrumentation image", func() {
	var generatedConfigDirectory string

	BeforeEach(func() {
		generatedConfigDirectory = GinkgoT().TempDir()
		output, err := exec.Command(
			"sh",
			filepath.Join(injectorConfigDirectoryInRepository, "generate-injector-configs.sh"),
			filepath.Join(injectorConfigDirectoryInRepository, "injector-base.conf"),
			generatedConfigDirectory,
		).CombinedOutput()
		Expect(err).ToNot(HaveOccurred(), string(output))
	})

	It("should contain the file the operator selects for every combination of disabled runtimes", func() {
		allRuntimes := []util.AutoInstrumentationRuntime{
			util.AutoInstrumentationRuntimeDotnet,
			util.AutoInstrumentationRuntimeJvm,
			util.AutoInstrumentationRuntimeNodeJs,
			util.AutoInstrumentationRuntimePython,
			util.AutoInstrumentationRuntimeRuby,
		}
		numberOfCombinations := 1 << len(allRuntimes)

		entries, err := os.ReadDir(generatedConfigDirectory)
		Expect(err).ToNot(HaveOccurred())
		Expect(entries).To(HaveLen(numberOfCombinations))

		for combination := range numberOfCombinations {
			var disabledRuntimes []util.AutoInstrumentationRuntime
			var disabledRuntimeNames []string
			for i, runtime := range allRuntimes {
				if combination&(1<<i) != 0 {
					disabledRuntimes = append(disabledRuntimes, runtime)
					disabledRuntimeNames = append(disabledRuntimeNames, string(runtime))
				}
			}

			configFileInContainer := otelInjectorConfigFileFor(
				clusterInstrumentationConfigWithDisabledRuntimes(disabledRuntimes...),
			)
			Expect(configFileInContainer).To(HavePrefix(otelInjectorDirectory + "/"))
			content, err := os.ReadFile(
				filepath.Join(generatedConfigDirectory, strings.TrimPrefix(configFileInContainer, otelInjectorDirectory)),
			)
			Expect(err).ToNot(HaveOccurred(), "disabled runtimes: %v", disabledRuntimeNames)

			var disabledLines []string
			for line := range strings.Lines(string(content)) {
				if strings.HasPrefix(line, autoInstrumentationDisabledKey) {
					disabledLines = append(disabledLines, strings.TrimSpace(line))
				}
			}
			if len(disabledRuntimeNames) == 0 {
				Expect(disabledLines).To(BeEmpty(), configFileInContainer)
				for _, runtime := range allRuntimes {
					Expect(string(content)).To(
						MatchRegexp(`(?m)^%s_auto_instrumentation_agent_path(_prefix)?=\S+$`, runtime),
						"%s has no agent path for %s", configFileInContainer, runtime,
					)
				}
			} else {
				Expect(disabledLines).To(
					ConsistOf(autoInstrumentationDisabledKey+strings.Join(disabledRuntimeNames, ",")),
					configFileInContainer,
				)
			}
		}
	})
})
