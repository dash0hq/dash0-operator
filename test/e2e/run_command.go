// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	. "github.com/onsi/gomega"
)

func runAndIgnoreOutput(cmd *exec.Cmd, logCommandArgs ...bool) error {
	_, err := run(cmd, logCommandArgs...)
	return err
}

// run executes the provided command and returns the combined output from stdout and stderr.
//
// The command takes optional boolean flags that control what is logged while executing the command:
//   - argument 1 is the command to be executed
//   - argument 2 determines whether the command is logged (default: true)
//   - argument 3 determines whether the output is logged when the command has been successful (default: false);
//     even when this is set to false, the output will still be logged in case the command has failed
//     (but see argument 4)
//   - argument 4 determines whether the command is logged when the command has failed (default: true)
func run(cmd *exec.Cmd, logCommandArgs ...bool) (string, error) {
	logCommand := true
	logOutputOnSuccess := false
	logOutputOnError := true
	if len(logCommandArgs) >= 1 {
		logCommand = logCommandArgs[0]
	}
	if len(logCommandArgs) >= 2 {
		logOutputOnSuccess = logCommandArgs[1]
	}
	if len(logCommandArgs) >= 3 {
		logOutputOnError = logCommandArgs[2]
	}

	command := strings.Join(cmd.Args, " ")
	if logCommand {
		e2ePrint("running: %s\n", command)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		if logOutputOnError {
			e2ePrint("%s failed with error: (%v) %s\n", command, err, strings.TrimSuffix(string(output), "\n"))
		}
		return string(output), fmt.Errorf("%s failed with error: (%v) %s", command, err, string(output))
	} else if logOutputOnSuccess {
		e2ePrint("output: %s\n", string(output))
	}
	return string(output), nil
}

// runAndReturnStdoutStderr executes the provided command, similar to the run function, but it returns stdout and stderr
// as separate strings.
//
// The command takes optional boolean flags that control what is logged while executing the command:
//   - argument 1 is the command to be executed
//   - argument 2 determines whether the command is logged (default: true)
//   - argument 3 determines whether the output is logged when the command has been successful (default: false);
//     even when this is set to false, the output will still be logged in case the command has failed
//     (but see argument 4)
//   - argument 4 determines whether the command is logged when the command has failed (default: true)
func runAndReturnStdoutStderr(cmd *exec.Cmd, logCommandArgs ...bool) (string, string, error) {
	logCommand := true
	logOutputOnSuccess := false
	logOutputOnError := true
	if len(logCommandArgs) >= 1 {
		logCommand = logCommandArgs[0]
	}
	if len(logCommandArgs) >= 2 {
		logOutputOnSuccess = logCommandArgs[1]
	}
	if len(logCommandArgs) >= 3 {
		logOutputOnError = logCommandArgs[2]
	}

	command := strings.Join(cmd.Args, " ")
	if logCommand {
		e2ePrint("running: %s\n", command)
	}

	if cmd.Stdout != nil {
		return "", "", errors.New("exec: Stdout already set")
	}
	if cmd.Stderr != nil {
		return "", "", errors.New("exec: Stderr already set")
	}
	var o bytes.Buffer
	cmd.Stdout = &o
	var e bytes.Buffer
	cmd.Stderr = &e
	err := cmd.Run()

	stdout := string(o.Bytes())
	stderr := string(e.Bytes())

	if err != nil {
		if logOutputOnError {
			e2ePrint(
				"%s failed with error: (%v), stdout: %s, stderr: %s\n",
				command,
				err,
				stdout,
				strings.TrimSuffix(stderr, "\n"),
			)
		}
		return stdout, stderr, fmt.Errorf("%s failed with error: (%v), stdout: %s, stderr: %s", command, err, stdout, stderr)
	} else if logOutputOnSuccess {
		e2ePrint("stdout: %s; stderr: %s\n", stdout, stderr)
	}
	return stdout, stderr, nil
}

// getNonEmptyLines converts given command output string into individual objects
// according to line breakers, and ignores the empty elements in it.
func getNonEmptyLines(output string) []string {
	var res []string
	elements := strings.Split(output, "\n")
	for _, element := range elements {
		if element != "" {
			res = append(res, element)
		}
	}

	return res
}

func verifyCommandOutputContainsStrings(command *exec.Cmd, timeout time.Duration, needles ...string) {
	Eventually(func(g Gomega) {
		// We cannot run the same exec.Command multiple times, thus we create a new instance on each attempt instead.
		haystack, err := run(exec.Command(command.Args[0], command.Args[1:]...), false)
		g.Expect(err).ToNot(HaveOccurred())
		for _, needle := range needles {
			g.Expect(haystack).To(ContainSubstring(needle))
		}
	}, timeout, time.Second).Should(Succeed())
}

func verifyCommandOutputDoesNotContainStrings(command *exec.Cmd, needles ...string) {
	haystack, err := run(exec.Command(command.Args[0], command.Args[1:]...), false)
	Expect(err).ToNot(HaveOccurred())
	for _, needle := range needles {
		needleIdx := strings.Index(haystack, needle)
		Expect(haystack).ToNot(
			ContainSubstring(needle),
			fmt.Sprintf("offending substring found at index %d", needleIdx),
		)
	}
}
