// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package kubectl

import (
	"fmt"
	"strings"
	"testing"

	pb "github.com/dash0hq/dash0-operator/images/kubectl-connector/proto"
)

// The rejection reasons validateCommandAndParseArguments can reject a request with, one builder per check. A test case
// that expects a rejection has to declare the reason it expects, so that it cannot pass because an unrelated check
// rejected the request first.
//
// The messages are spelled out here instead of being shared with validation.go, so that a reworded message shows up as
// a failing test and has to be confirmed deliberately.

func commandNotAllowed(command string) string {
	return fmt.Sprintf("only the command \"kubectl\" is allowed, but got %q", command)
}

func emptyCommandNotAllowed() string {
	return fmt.Sprint("invalid command request without command, only the \"kubectl\" command is allowed")
}

func flagNotAllowedLongNameOnly(flag string) string {
	return fmt.Sprintf("the kubectl flag %q is not allowed", flag)
}

func flagNotAllowedWithLongNameAndShorthand(flag string, shorthand string) string {
	return fmt.Sprintf("the kubectl flag %q (%q) is not allowed", flag, shorthand)
}

func hiddenLogVerbosityNotAllowed(level string) string {
	return fmt.Sprintf(
		"the kubectl arguments set the log verbosity to %q, since kubectl also reads \"-v\" and \"--v\" from flag values; "+
			"change the argument that starts with \"-v\" or \"--v\"",
		level,
	)
}

func hiddenKubercNotAllowed(argument string) string {
	return fmt.Sprintf(
		"the kubectl arguments must not contain \"--kuberc\", since kubectl also reads it from flag values; "+
			"change the argument %q",
		argument,
	)
}

func argumentsNotParseable(reason string) string {
	return fmt.Sprintf("the kubectl arguments cannot be parsed: %s", reason)
}

func unknownKubectlCommand(kubectlCommand string) string {
	return fmt.Sprintf(
		"the arguments do not resolve to a kubectl command: unknown command %q for \"kubectl\", the only allowed "+
			"kubectl commands are \"api-resources\", \"api-versions\", \"auth\", \"cluster-info\", \"events\", "+
			"\"explain\", \"get\", \"logs\", \"top\" and \"version\"",
		kubectlCommand,
	)
}

func kubectlCommandNotAllowed(kubectlCommand string) string {
	return fmt.Sprintf(
		"the kubectl command %q is not an allowed read-only command, the only allowed kubectl commands are "+
			"\"api-resources\", \"api-versions\", \"auth\", \"cluster-info\", \"events\", \"explain\", "+
			"\"get\", \"logs\", \"top\" and \"version\"",
		kubectlCommand,
	)
}

//nolint:unparam
func kubectlCommandAllowedBareOnly(kubectlCommand string, requestedSubcommand string) string {
	return fmt.Sprintf(
		"the kubectl command %q may only be used without additional subcommands, but got %q",
		kubectlCommand,
		requestedSubcommand,
	)
}

func subcommandNotAllowed(kubectlCommand string, allowedSubcommands string, requestedSubcommand string) string {
	return fmt.Sprintf(
		"the kubectl command %q is only allowed with the subcommand %q, but the subcommand was %q",
		kubectlCommand,
		allowedSubcommands,
		requestedSubcommand,
	)
}

func subcommandMissing(kubectlCommand string, allowedSubcommands string) string {
	return fmt.Sprintf(
		"the kubectl command %q is only allowed with the subcommand %q, but no subcommand was given",
		kubectlCommand,
		allowedSubcommands,
	)
}

func outputFormatNotAllowed(format string) string {
	return fmt.Sprintf(
		"the kubectl output format %q is not allowed; reading a resource is supported with -o json/yaml/name/wide "+
			"(or without an output format)",
		format,
	)
}

const contentsNotReadable = "reading the contents of a secret is not allowed; listing secrets or checking for the " +
	"presence of a particular secret is supported, but serializing its data (e.g. via " +
	"-o yaml/json/jsonpath/go-template/custom-columns) is not"

func outputFormatNotRedactable(format string) string {
	return fmt.Sprintf(
		"the output format %q cannot be redacted reliably; reading a resource is supported with "+
			"-o json/yaml/name/wide (or without an output format)",
		format,
	)
}

func sortByNotAllowed(expression string) string {
	return fmt.Sprintf(
		"the --sort-by expression %q is not allowed; kubectl evaluates the expression against the resources "+
			"before the connector redacts them, so only a plain path below \"metadata\" or \"status\" may be sorted "+
			"by, except \"metadata.annotations\" (e.g. --sort-by=.metadata.name or --sort-by=.status.startTime)",
		expression,
	)
}

const describeNotSupported = "\"kubectl describe\" is not supported, because its output cannot be redacted reliably; " +
	"read the resource with \"kubectl get ... -o yaml\" or \"-o json\" instead"

//nolint:lll
func TestValidateCommandRequest(t *testing.T) {
	tests := []struct {
		name      string
		command   string
		arguments []string
		allowed   bool
		// rejectionReason is the error message the request must be rejected with. It is required for every case with
		// allowed: false, and must be empty otherwise.
		rejectionReason string
	}{
		{name: "bare kubectl without command is allowed", command: "kubectl", arguments: nil, allowed: true},
		{name: "bare kubectl without command (empty arguments) is allowed", command: "kubectl", arguments: []string{}, allowed: true},
		{name: "global help flag without kubectl command is allowed", command: "kubectl", arguments: []string{"--help"}, allowed: true},

		{name: "read-only get is allowed", command: "kubectl", arguments: []string{"get", "pods"}, allowed: true},
		{name: "get with -n flag is allowed", command: "kubectl", arguments: []string{"get", "po", "-n", "x"}, allowed: true},
		{name: "describe is rejected", command: "kubectl", arguments: []string{"describe", "node", "x"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "logs is allowed", command: "kubectl", arguments: []string{"logs", "x"}, allowed: true},
		{name: "version is allowed", command: "kubectl", arguments: []string{"version"}, allowed: true},
		{name: "explain is allowed", command: "kubectl", arguments: []string{"explain", "pods"}, allowed: true},
		{name: "api-resources is allowed", command: "kubectl", arguments: []string{"api-resources"}, allowed: true},
		{name: "api-versions is allowed", command: "kubectl", arguments: []string{"api-versions"}, allowed: true},
		{name: "cluster-info is allowed", command: "kubectl", arguments: []string{"cluster-info"}, allowed: true},
		// "kubectl cluster-info dump" writes the full JSON of the workloads of a namespace (or of the whole cluster)
		// plus the raw logs of every container to stdout. Redaction does not run for a kubectl command other than "get",
		// and the response is not a document that could be parsed anyway, so the pod specs of the operator's own workloads
		// would hand out the Dash0 auth token they carry as a literal env var value.
		{name: "cluster-info dump is rejected", command: "kubectl", arguments: []string{"cluster-info", "dump"}, allowed: false,
			rejectionReason: kubectlCommandAllowedBareOnly("cluster-info", "dump")},
		{name: "cluster-info dump for all namespaces is rejected", command: "kubectl", arguments: []string{"cluster-info", "dump", "-A"}, allowed: false,
			rejectionReason: kubectlCommandAllowedBareOnly("cluster-info", "dump")},
		{name: "cluster-info dump with a leading flag is rejected", command: "kubectl", arguments: []string{"-n", "dash0-system", "cluster-info", "dump"}, allowed: false,
			rejectionReason: kubectlCommandAllowedBareOnly("cluster-info", "dump")},
		{name: "cluster-info dump with an output format is rejected", command: "kubectl", arguments: []string{"cluster-info", "dump", "-o", "json"}, allowed: false,
			rejectionReason: kubectlCommandAllowedBareOnly("cluster-info", "dump")},
		// An argument that kubectl's command tree does not resolve to a subcommand is a positional argument, which
		// "kubectl cluster-info" ignores.
		{name: "cluster-info with a positional argument is allowed", command: "kubectl", arguments: []string{"cluster-info", "somethingelse"}, allowed: true},
		{name: "cluster-info with only flags stays allowed", command: "kubectl", arguments: []string{"cluster-info", "--help"}, allowed: true},
		{name: "top is allowed", command: "kubectl", arguments: []string{"top", "pods"}, allowed: true},
		{name: "auth can-i is allowed", command: "kubectl", arguments: []string{"auth", "can-i", "get", "pods"},
			allowed: true},
		{name: "auth can-i --list is allowed", command: "kubectl", arguments: []string{"auth", "can-i", "--list"},
			allowed: true},
		{name: "auth reconcile is rejected",
			command: "kubectl", arguments: []string{"auth", "reconcile"}, allowed: false,
			rejectionReason: subcommandNotAllowed("auth", "can-i", "reconcile")},
		{name: "auth whoami is rejected", command: "kubectl", arguments: []string{"auth", "whoami"}, allowed: false,
			rejectionReason: subcommandNotAllowed("auth", "can-i", "whoami")},
		{name: "bare auth is rejected", command: "kubectl", arguments: []string{"auth"}, allowed: false,
			rejectionReason: subcommandMissing("auth", "can-i")},
		{name: "auth with a positional argument instead of a subcommand is rejected", command: "kubectl", arguments: []string{"auth", "somethingelse"}, allowed: false,
			rejectionReason: subcommandMissing("auth", "can-i")},
		{name: "events is allowed", command: "kubectl", arguments: []string{"events"}, allowed: true},

		{name: "non-kubectl command is rejected", command: "helm", arguments: []string{"list"}, allowed: false,
			rejectionReason: commandNotAllowed("helm")},
		{name: "empty command is rejected", command: "", arguments: []string{"get", "pods"}, allowed: false,
			rejectionReason: emptyCommandNotAllowed()},
		{name: "mutating delete is rejected", command: "kubectl", arguments: []string{"delete", "pod", "x"}, allowed: false,
			rejectionReason: kubectlCommandNotAllowed("delete")},
		{name: "an unknown kubectl command is rejected", command: "kubectl", arguments: []string{"foo", "bar"}, allowed: false,
			rejectionReason: unknownKubectlCommand("foo")},
		{name: "mutating apply is rejected", command: "kubectl", arguments: []string{"apply"}, allowed: false,
			rejectionReason: kubectlCommandNotAllowed("apply")},
		// The flags are checked before the kubectl command, so this is rejected for the "-f" flag rather than for "apply".
		{name: "the file flag of a mutating kubectl command is rejected as well", command: "kubectl", arguments: []string{"apply", "-f", "x"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--filename", "-f")},
		{name: "mutating edit is rejected", command: "kubectl", arguments: []string{"edit", "deploy", "x"}, allowed: false,
			rejectionReason: kubectlCommandNotAllowed("edit")},
		{name: "leading value-taking flag before the kubectl command is allowed", command: "kubectl", arguments: []string{"-n", "x", "get", "po"}, allowed: true},
		{name: "leading flag in --flag=value form before the kubectl command is allowed", command: "kubectl", arguments: []string{"--namespace=x", "get", "po"}, allowed: true},
		{name: "leading boolean flag before the kubectl command is allowed", command: "kubectl", arguments: []string{"--no-headers=true", "get", "po"}, allowed: true},
		{name: "leading flags before a mutating the kubectl command are still rejected", command: "kubectl", arguments: []string{"-n", "x", "delete", "pod", "y"}, allowed: false,
			rejectionReason: kubectlCommandNotAllowed("delete")},
		{name: "sensitive flag before the kubectl command is still rejected", command: "kubectl", arguments: []string{"--kubeconfig=/x", "get", "po"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--kubeconfig")},
		{name: "watch flag (-w) is rejected", command: "kubectl", arguments: []string{"get", "pods", "-w"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--watch", "-w")},
		{name: "--watch is rejected", command: "kubectl", arguments: []string{"get", "po", "--watch"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--watch", "-w")},
		{name: "--watch-only is rejected", command: "kubectl", arguments: []string{"get", "pods", "--watch-only"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--watch-only")},
		{name: "--watch=true is rejected", command: "kubectl", arguments: []string{"get", "--watch=true"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--watch", "-w")},
		{name: "--watch-only=true is rejected", command: "kubectl", arguments: []string{"get", "--watch-only=true"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--watch-only")},

		{name: "follow flag (-f) is rejected", command: "kubectl", arguments: []string{"logs", "x", "-f"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--follow", "-f")},
		{name: "--follow is rejected", command: "kubectl", arguments: []string{"logs", "x", "--follow"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--follow", "-f")},
		{name: "--follow=true is rejected", command: "kubectl", arguments: []string{"logs", "x", "--follow=true"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--follow", "-f")},

		// The kubectl binary knows these commands, since cobra adds them right before resolving the argument list, but the
		// connector does not. The completion commands disable flag parsing, so their flags can not be validated.
		{name: "help is rejected", command: "kubectl", arguments: []string{"help", "get"}, allowed: false,
			rejectionReason: unknownKubectlCommand("help")},
		{name: "__complete is rejected", command: "kubectl", arguments: []string{"__complete", "get", "secrets", ""}, allowed: false,
			rejectionReason: unknownKubectlCommand("__complete")},
		{name: "__complete with a flag it would not parse is rejected", command: "kubectl", arguments: []string{"__complete", "get", "--kubeconfig=/x", ""}, allowed: false,
			rejectionReason: unknownKubectlCommand("__complete")},
		{name: "__completeNoDesc is rejected", command: "kubectl", arguments: []string{"__completeNoDesc", "get", ""}, allowed: false,
			rejectionReason: unknownKubectlCommand("__completeNoDesc")},

		// Flags outside the allowlist are rejected, whatever they are for; --raw would otherwise turn "get" into an
		// arbitrary API request, bypassing the resource-based secret check below.
		{name: "--raw is rejected", command: "kubectl", arguments: []string{"get", "--raw", "/api/v1/namespaces/default/secrets/my-secret"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--raw")},
		{name: "--raw is rejected for any type", command: "kubectl", arguments: []string{"get", "--raw", "/api/v1/namespaces/default/pods/my-pod"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--raw")},
		{name: "--raw=value is rejected", command: "kubectl", arguments: []string{"get", "--raw=/api/v1/namespaces/default/secrets/my-secret"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--raw")},
		{name: "--raw for a cluster-wide collection is rejected", command: "kubectl", arguments: []string{"get", "--raw", "/api/v1/secrets"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--raw")},
		{name: "--raw for a configmap is rejected", command: "kubectl", arguments: []string{"get", "--raw", "/api/v1/namespaces/default/configmaps/my-cm"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--raw")},
		{name: "an unknown flag is rejected", command: "kubectl", arguments: []string{"get", "pods", "--show-managed-fields-typo"}, allowed: false,
			rejectionReason: argumentsNotParseable("unknown flag: --show-managed-fields-typo")},
		// -v=8 and above make kubectl log the HTTP response bodies, exposing the contents of any resource on stderr.
		{name: "verbosity flag is rejected", command: "kubectl", arguments: []string{"get", "secret", "my-secret", "-v=9"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--v", "-v")},
		{name: "verbosity flag with a separate value is rejected", command: "kubectl", arguments: []string{"get", "cm", "-v", "8"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--v", "-v")},
		{name: "long verbosity flag is rejected", command: "kubectl", arguments: []string{"get", "pods", "--v=9"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--v", "-v")},
		// The kubectl binary takes the log verbosity from any argument that starts with "-v=" or "--v=", or that follows an
		// argument equal to "-v" or "--v", before it parses any flags.
		{name: "verbosity hidden in a label selector is rejected", command: "kubectl", arguments: []string{"get", "secrets", "-o", "name", "-l", "--v=10"}, allowed: false,
			rejectionReason: hiddenLogVerbosityNotAllowed("10")},
		{name: "verbosity hidden in a label selector with the default output is rejected", command: "kubectl", arguments: []string{"get", "configmaps", "-l", "-v=8"}, allowed: false,
			rejectionReason: hiddenLogVerbosityNotAllowed("8")},
		{name: "verbosity hidden in a label selector with json output is rejected", command: "kubectl", arguments: []string{"get", "pods", "-o", "json", "-l", "--v=9"}, allowed: false,
			rejectionReason: hiddenLogVerbosityNotAllowed("9")},
		{name: "verbosity hidden in a label selector with a separate value is rejected", command: "kubectl", arguments: []string{"get", "configmaps", "-l", "-v", "10"}, allowed: false,
			rejectionReason: hiddenLogVerbosityNotAllowed("10")},
		{name: "verbosity hidden in a container name is rejected", command: "kubectl", arguments: []string{"logs", "p", "-c", "--v=10"}, allowed: false,
			rejectionReason: hiddenLogVerbosityNotAllowed("10")},
		{name: "a hidden verbosity of zero is allowed", command: "kubectl", arguments: []string{"get", "pods", "-l", "--v=0"}, allowed: true},
		{name: "a label selector that contains -v= is allowed", command: "kubectl", arguments: []string{"get", "secrets", "-o", "name", "-l", "x-v=10"}, allowed: true},
		{name: "a label selector that contains -v= with the default output is allowed", command: "kubectl", arguments: []string{"get", "configmaps", "-l", "x-v=8"}, allowed: true},
		{name: "a label selector that contains -v= with json output is allowed", command: "kubectl", arguments: []string{"get", "pods", "-o", "json", "-l", "app-v=9"}, allowed: true},
		{name: "a positional argument that contains -v= is allowed", command: "kubectl", arguments: []string{"get", "configmaps", "x-v=10", "-o", "name"}, allowed: true},
		{name: "a container name that contains -v= is allowed", command: "kubectl", arguments: []string{"logs", "p", "-c", "c-v=10"}, allowed: true},
		// The kubectl binary takes the kuberc file from any argument that starts with "--kuberc=" or equals "--kuberc", before
		// it parses any flags. The connector is stricter and rejects any argument that contains "--kuberc=".
		{name: "kuberc hidden in a label selector is rejected", command: "kubectl", arguments: []string{"get", "secrets", "-o", "name", "-l", "--kuberc=/x"}, allowed: false,
			rejectionReason: hiddenKubercNotAllowed("--kuberc=/x")},
		{name: "kuberc hidden in a label selector with a separate value is rejected", command: "kubectl", arguments: []string{"get", "-l", "--kuberc", "pods"}, allowed: false,
			rejectionReason: hiddenKubercNotAllowed("--kuberc")},
		{name: "kuberc hidden in a positional argument is rejected", command: "kubectl", arguments: []string{"get", "configmaps", "x--kuberc=/x", "-o", "name"}, allowed: false,
			rejectionReason: hiddenKubercNotAllowed("x--kuberc=/x")},
		{name: "kuberc hidden in a container name is rejected", command: "kubectl", arguments: []string{"logs", "p", "-c", "c--kuberc=/x"}, allowed: false,
			rejectionReason: hiddenKubercNotAllowed("c--kuberc=/x")},
		{name: "kuberc hidden after an end-of-flags separator that is a flag value is rejected", command: "kubectl", arguments: []string{"get", "pods", "-l", "--", "-l", "--kuberc=/x"}, allowed: false,
			rejectionReason: hiddenKubercNotAllowed("--kuberc=/x")},
		{name: "a grouped shorthand with an unknown member is rejected", command: "kubectl", arguments: []string{"get", "pods", "-Az"}, allowed: false,
			rejectionReason: argumentsNotParseable("unknown shorthand flag: 'z' in -z")},
		{name: "--filename is rejected", command: "kubectl", arguments: []string{"get", "--filename", "pod.yaml"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--filename", "-f")},
		{name: "the kustomize shorthand (-k) is rejected", command: "kubectl", arguments: []string{"get", "-k", "dir"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--kustomize", "-k")},
		{name: "the end-of-flags separator is rejected", command: "kubectl", arguments: []string{"get", "pods", "--"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--")},
		{name: "the end-of-flags separator before the kubectl command is rejected", command: "kubectl", arguments: []string{"--", "get", "pods"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--")},
		{name: "the end-of-flags separator between a flag and the kubectl command is rejected", command: "kubectl", arguments: []string{"-n", "x", "--", "get", "pods"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--")},
		// kubectl takes a bare dash as a positional argument, here the name of a pod.
		{name: "a bare dash is a positional argument", command: "kubectl", arguments: []string{"get", "pods", "-"}, allowed: true},

		{name: "impersonation (--as) is rejected", command: "kubectl", arguments: []string{"get", "pods", "--as", "system:admin"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--as")},
		{name: "--as-group is rejected", command: "kubectl", arguments: []string{"get", "pods", "--as-group=system:masters"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--as-group")},
		{name: "--server is rejected", command: "kubectl", arguments: []string{"get", "pods", "--server", "https://evil"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--server", "-s")},
		{name: "-s (server short flag) is rejected", command: "kubectl", arguments: []string{"get", "pods", "-s", "https://evil"}, allowed: false,
			rejectionReason: flagNotAllowedWithLongNameAndShorthand("--server", "-s")},
		{name: "--kubeconfig is rejected", command: "kubectl", arguments: []string{"get", "pods", "--kubeconfig=/x"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--kubeconfig")},
		{name: "--context is rejected", command: "kubectl", arguments: []string{"get", "pods", "--context", "other"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--context")},
		{name: "--context=value is rejected", command: "kubectl", arguments: []string{"get", "pods", "--context=other"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--context")},
		{name: "--token is rejected", command: "kubectl", arguments: []string{"get", "pods", "--token", "abc"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--token")},
		{name: "--insecure-skip-tls-verify is rejected", command: "kubectl", arguments: []string{"get", "pods", "--insecure-skip-tls-verify"}, allowed: false,
			rejectionReason: flagNotAllowedLongNameOnly("--insecure-skip-tls-verify")},

		// Output formats: the value of -o/--output is checked against an allowlist. The formats that take their
		// template from a file render that file, so they would read an arbitrary file from the connector's own
		// container; they are rejected for every resource type, sensitive or not.
		{name: "-o go-template-file is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "go-template-file=/etc/passwd"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("go-template-file")},
		{name: "-o go-template-file with an attached value is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "-ogo-template-file=/etc/passwd"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("go-template-file")},
		{name: "-o go-template-file taking its path from --template is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "go-template-file", "--template", "/etc/passwd"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("go-template-file")},
		{name: "-o templatefile is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "templatefile", "--template=/etc/passwd"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("templatefile")},
		{name: "-o jsonpath-file is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "jsonpath-file=/etc/passwd"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("jsonpath-file")},
		{name: "--output=jsonpath-file is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "--output=jsonpath-file=/etc/passwd"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("jsonpath-file")},
		{name: "-o custom-columns-file is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "custom-columns-file=/etc/passwd"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("custom-columns-file")},
		{name: "a file output format in a grouped shorthand is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "-Aocustom-columns-file=/etc/passwd"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("custom-columns-file")},
		{name: "a file output format reading the service account token is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "go-template-file=/var/run/secrets/kubernetes.io/serviceaccount/token"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("go-template-file")},
		// kubectl applies the last occurrence of a repeated flag, which is the one validation checks.
		{name: "an ignored file output format overridden by an allowed format is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "jsonpath-file=/etc/passwd", "-o", "name"}, allowed: true},
		{name: "a file output format is rejected even when it overrides an allowed one",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "name", "-o", "jsonpath-file=/etc/passwd"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("jsonpath-file")},
		{name: "a shorthand swallows the rest of its token as its value",
			command: "kubectl", arguments: []string{"get", "pods", "-oA"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("a")},
		{name: "an unknown output format is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "bogusformat"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("bogusformat")},

		// The subject is a resource type without secrets, so that these cases exercise the general output format
		// allowlist rather than the restrictions for the resource types whose response has to be redacted.
		{name: "-o json is allowed", command: "kubectl", arguments: []string{"get", "services", "-o", "json"}, allowed: true},
		{name: "-o yaml is allowed", command: "kubectl", arguments: []string{"get", "services", "-o", "yaml"}, allowed: true},
		{name: "-o kyaml is rejected", command: "kubectl", arguments: []string{"get", "services", "-o", "kyaml"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("kyaml")},
		{name: "-o name is allowed", command: "kubectl", arguments: []string{"get", "services", "-o", "name"}, allowed: true},
		{name: "-o wide is allowed", command: "kubectl", arguments: []string{"get", "services", "-o", "wide"}, allowed: true},
		{name: "-o jsonpath is rejected",
			command: "kubectl", arguments: []string{"get", "services", "-o", "jsonpath={.items[*].metadata.name}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "-o jsonpath-as-json is rejected",
			command: "kubectl", arguments: []string{"get", "services", "-o", "jsonpath-as-json={.items[*].metadata.name}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath-as-json")},
		{name: "-o go-template is rejected",
			command: "kubectl", arguments: []string{"get", "services", "-o", "go-template={{.metadata.name}}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "-o template is rejected",
			command: "kubectl", arguments: []string{"get", "services", "-o", "template", "--template={{.metadata.name}}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("template")},
		{name: "-o custom-columns is rejected",
			command: "kubectl", arguments: []string{"get", "services", "-o", "custom-columns=NAME:.metadata.name"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("custom-columns")},
		{name: "an output format is matched case-insensitively",
			command: "kubectl", arguments: []string{"get", "services", "-o", "YAML"}, allowed: true},
		{name: "a file output format is rejected case-insensitively",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "JSONPath-File=/etc/passwd"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("jsonpath-file")},

		// Dash0 custom resources that can contain secrets: the formats that can reshape a value are rejected, because a
		// reshaped secret no longer contains its literal value and can therefore not be redacted.
		{name: "a Dash0 resource with -o go-template is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", "go-template={{.spec}}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "a Dash0 resource with -o template is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", "template", "--template={{.spec}}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("template")},
		{name: "a Dash0 resource with -o jsonpath is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", "jsonpath={.items[*].spec}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a Dash0 resource with -o jsonpath-as-json is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", "jsonpath-as-json={.items[*].spec}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath-as-json")},
		{name: "a Dash0 resource with -o custom-columns is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", "custom-columns=T:.spec"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("custom-columns")},
		{name: "a Dash0 resource with --template but no output format is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "--template={{.spec}}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "a Dash0 resource with a truncating go-template is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", `go-template={{printf "%.6s" .spec.export.dash0.authorization.token}}`}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "a Dash0 resource with a comparing go-template is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", `go-template={{if lt .spec.export.dash0.authorization.token "m"}}A{{else}}B{{end}}`}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "a Dash0 resource with kyaml is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", "kyaml"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("kyaml")},
		{name: "a Dash0 resource with an attached reshaping format is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-ojsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a Dash0 resource with a reshaping format in a grouped shorthand is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-Aojsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a Dash0 resource with an ignored reshaping format overridden by an allowed format is allowed",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", "jsonpath={.items}", "-o", "yaml"}, allowed: true},
		{name: "a Dash0 resource with an allowed format overridden by a reshaping one is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", "yaml", "-o", "jsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},

		// Every spelling of the resource type is covered, in every positional slot.
		{name: "the singular Dash0 resource type is covered",
			command: "kubectl", arguments: []string{"get", "dash0monitoring", "my-resource", "-o", "jsonpath={.spec}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "the kind of a Dash0 resource type is covered",
			command: "kubectl", arguments: []string{"get", "Dash0Monitoring", "-o", "jsonpath={.spec}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "the fully qualified Dash0 resource type is covered",
			command: "kubectl", arguments: []string{"get", "dash0monitorings.operator.dash0.com", "-o", "jsonpath={.spec}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a Dash0 resource type in a comma-separated list is covered",
			command: "kubectl", arguments: []string{"get", "services,dash0monitorings", "-o", "jsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a Dash0 resource type in a type/name pair in a later slot is covered",
			command: "kubectl", arguments: []string{"get", "service/a", "dash0monitoring/b", "-o", "jsonpath={.spec}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "the operator configuration is covered",
			command: "kubectl", arguments: []string{"get", "dash0operatorconfigurations", "-o", "jsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "notification channels are covered",
			command: "kubectl", arguments: []string{"get", "dash0notificationchannels", "-o", "go-template={{.items}}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "synthetic checks are covered",
			command: "kubectl", arguments: []string{"get", "dash0syntheticchecks", "-o", "custom-columns=T:.spec"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("custom-columns")},

		// The formats the connector can redact stay available for Dash0 resources.
		{name: "a Dash0 resource with -o yaml is allowed",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", "yaml"}, allowed: true},
		{name: "a Dash0 resource with -o json is allowed",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-A", "-o", "json"}, allowed: true},
		{name: "a Dash0 resource with -o name is allowed",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", "name"}, allowed: true},
		{name: "a Dash0 resource with -o wide is allowed",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "-o", "wide"}, allowed: true},
		{name: "a Dash0 resource without an output format is allowed",
			command: "kubectl", arguments: []string{"get", "dash0monitorings"}, allowed: true},
		// describe renders a text format that cannot be parsed, so the credentials cannot be located in its output.
		{name: "describe of a Dash0 resource is rejected",
			command: "kubectl", arguments: []string{"describe", "dash0monitoring", "my-resource"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe of Dash0 resources in all namespaces is rejected",
			command: "kubectl", arguments: []string{"describe", "dash0monitorings", "-A"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe of a Dash0 resource via type/name is rejected",
			command: "kubectl", arguments: []string{"describe", "dash0notificationchannel/my-channel"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe of a Dash0 resource type without a credential field is rejected as well",
			command: "kubectl", arguments: []string{"describe", "dash0views"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe of a resource type that carries no pod spec is rejected as well",
			command: "kubectl", arguments: []string{"describe", "node", "my-node"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "events of a Dash0 resource are allowed",
			command: "kubectl", arguments: []string{"events", "--for", "dash0monitoring/my-resource"}, allowed: true},
		{name: "explain for a Dash0 resource is allowed",
			command: "kubectl", arguments: []string{"explain", "dash0monitorings"}, allowed: true},

		// Workload resource types carry a pod spec, so the literal values of their environment variables can hold a
		// credential. They are restricted exactly like the Dash0 custom resources that can contain secrets.
		{name: "a workload with -o go-template is rejected",
			command: "kubectl", arguments: []string{"get", "deployments", "-o", "go-template={{.items}}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "a workload with -o jsonpath is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "jsonpath={.items[*].spec.containers[*].env}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a workload with -o jsonpath-as-json is rejected",
			command: "kubectl", arguments: []string{"get", "daemonsets", "-o", "jsonpath-as-json={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath-as-json")},
		{name: "a workload with -o custom-columns is rejected",
			command: "kubectl", arguments: []string{"get", "statefulsets", "-o", "custom-columns=E:.spec.template.spec.containers[*].env"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("custom-columns")},
		{name: "a workload with --template but no output format is rejected",
			command: "kubectl", arguments: []string{"get", "jobs", "--template={{.items}}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "a workload with a truncating go-template is rejected",
			command: "kubectl", arguments: []string{"get", "ds", "-o", `go-template={{printf "%.6s" (index .spec.template.spec.containers 0).env}}`}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "a workload with kyaml is rejected",
			command: "kubectl", arguments: []string{"get", "deploy", "-o", "kyaml"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("kyaml")},
		{name: "the all shorthand with a reshaping format is rejected",
			command: "kubectl", arguments: []string{"get", "all", "-o", "jsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		// A controller revision holds a copy of the pod template of the daemon set or stateful set it belongs to.
		{name: "a controller revision with a reshaping format is rejected",
			command: "kubectl", arguments: []string{"get", "controllerrevisions", "-o", "jsonpath={.items[*].data}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a cron job with a reshaping format is rejected",
			command: "kubectl", arguments: []string{"get", "cj", "-o", "jsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a pod template with a reshaping format is rejected",
			command: "kubectl", arguments: []string{"get", "podtemplates", "-o", "jsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a replication controller with a reshaping format is rejected",
			command: "kubectl", arguments: []string{"get", "rc", "-o", "jsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a replica set with a reshaping format is rejected",
			command: "kubectl", arguments: []string{"get", "rs", "-o", "jsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "the workload kind form is covered",
			command: "kubectl", arguments: []string{"get", "Deployment", "-o", "jsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "the fully qualified workload resource type is covered",
			command: "kubectl", arguments: []string{"get", "deployments.v1.apps", "-o", "jsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a workload in a type/name pair in a later slot is covered",
			command: "kubectl", arguments: []string{"get", "service/a", "pod/b", "-o", "jsonpath={.spec}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "describe of a workload is rejected",
			command: "kubectl", arguments: []string{"describe", "pod", "my-pod"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe of workloads in all namespaces is rejected",
			command: "kubectl", arguments: []string{"describe", "deployments", "-A"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe of a workload via type/name is rejected",
			command: "kubectl", arguments: []string{"describe", "ds/my-daemonset"}, allowed: false,
			rejectionReason: describeNotSupported},

		// The formats the connector can redact stay available for workloads, and the commands that do not render a pod
		// spec are unaffected.
		{name: "a workload with -o yaml is allowed",
			command: "kubectl", arguments: []string{"get", "deployments", "-o", "yaml"}, allowed: true},
		{name: "a workload with -o json is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-A", "-o", "json"}, allowed: true},
		{name: "a workload with -o name is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "name"}, allowed: true},
		{name: "a workload with -o wide is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "wide"}, allowed: true},
		{name: "a workload without an output format is allowed",
			command: "kubectl", arguments: []string{"get", "pods"}, allowed: true},
		{name: "logs of a workload are allowed",
			command: "kubectl", arguments: []string{"logs", "pod/my-pod"}, allowed: true},
		{name: "events of a workload are allowed",
			command: "kubectl", arguments: []string{"events", "--for", "pod/my-pod"}, allowed: true},
		{name: "top of a workload is allowed",
			command: "kubectl", arguments: []string{"top", "pods"}, allowed: true},
		{name: "explain for a workload is allowed",
			command: "kubectl", arguments: []string{"explain", "pods"}, allowed: true},

		// No resource type keeps a format the connector cannot walk: a credential can sit in any resource, so a format
		// that reshapes the response is rejected for all of them.
		{name: "a reshaping format is rejected for a resource type without a credential field",
			command: "kubectl", arguments: []string{"get", "services", "-o", "jsonpath={.items[*].metadata.name}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "a go-template is rejected for a resource type without a credential field",
			command: "kubectl", arguments: []string{"get", "services", "-o", "go-template={{.items}}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "--template is rejected for a resource type without a credential field",
			command: "kubectl", arguments: []string{"get", "services", "--template={{.items}}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "kyaml is rejected for a resource type without a credential field",
			command: "kubectl", arguments: []string{"get", "services", "-o", "kyaml"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("kyaml")},
		{name: "a third-party custom resource is rejected the same way",
			command: "kubectl", arguments: []string{"get", "persesdashboards", "-o", "jsonpath={.items}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},

		// Secrets: listing and presence checks are allowed, reading their contents is not.
		{name: "listing secrets is allowed",
			command: "kubectl", arguments: []string{"get", "secrets"}, allowed: true},
		{name: "listing secrets in a namespace is allowed",
			command: "kubectl", arguments: []string{"get", "secrets", "-n", "x"}, allowed: true},
		{name: "listing secrets with an empty namespace is allowed",
			command: "kubectl", arguments: []string{"get", "secrets", "--namespace="}, allowed: true},
		// -n swallows the rest of its token, so "oyaml" is the namespace and the output format is the default table.
		{name: "listing secrets with a namespace that looks like an output format is allowed",
			command: "kubectl", arguments: []string{"get", "secrets", "-noyaml"}, allowed: true},
		{name: "presence check of a secret is allowed",
			command: "kubectl", arguments: []string{"get", "secret", "my-secret"}, allowed: true},
		{name: "presence check via type/name is allowed",
			command: "kubectl", arguments: []string{"get", "secret/my-secret"}, allowed: true},
		{name: "secret with -o name is allowed",
			command: "kubectl", arguments: []string{"get", "secret", "-o", "name"}, allowed: true},
		{name: "secret with -o wide is allowed",
			command: "kubectl", arguments: []string{"get", "secret", "-o", "wide"}, allowed: true},

		{name: "secret with -o yaml is rejected",
			command: "kubectl", arguments: []string{"get", "secret", "my-secret", "-o", "yaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret with -o json is rejected",
			command: "kubectl", arguments: []string{"get", "secret", "-o", "json"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret with -ojson (combined) is rejected",
			command: "kubectl", arguments: []string{"get", "secret", "-ojson"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret with --output=yaml is rejected",
			command: "kubectl", arguments: []string{"get", "secret", "--output=yaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret with -o jsonpath is rejected",
			command: "kubectl", arguments: []string{"get", "secret", "my-secret", "-o", "jsonpath={.data}"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret with -o go-template is rejected",
			command: "kubectl", arguments: []string{"get", "secret", "-o", "go-template={{.data}}"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret with -o custom-columns is rejected",
			command: "kubectl", arguments: []string{"get", "secret", "-o", "custom-columns=D:.data"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret with --template is rejected",
			command: "kubectl", arguments: []string{"get", "secret", "--template={{.data}}"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "listing secrets as yaml is rejected",
			command: "kubectl", arguments: []string{"get", "secrets", "-o", "yaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret via type/name as yaml is rejected",
			command: "kubectl", arguments: []string{"get", "secret/my-secret", "-o", "yaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "fully qualified secret as yaml is rejected",
			command: "kubectl", arguments: []string{"get", "secrets.v1.", "-o", "yaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "an empty namespace does not hide the secret resource type",
			command: "kubectl", arguments: []string{"get", "--namespace=", "secrets", "-o", "yaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "an empty namespace before the kubectl command does not hide the secret resource type",
			command: "kubectl", arguments: []string{"--namespace=", "get", "secrets", "-o", "yaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "output flag before resource is rejected",
			command: "kubectl", arguments: []string{"get", "-o", "yaml", "secret", "my-secret"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "multi-resource list including secrets as yaml is rejected",
			command: "kubectl", arguments: []string{"get", "secret,pods", "-o", "yaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "padded secret resource type as yaml is rejected",
			command: "kubectl", arguments: []string{"get", " secret", "-o", "yaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret as yaml with a leading flag is rejected",
			command: "kubectl", arguments: []string{"-n", "x", "get", "secret", "my-secret", "-o", "yaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "presence check of a secret with a leading flag is allowed",
			command: "kubectl", arguments: []string{"-n", "x", "get", "secret", "my-secret"}, allowed: true},

		{name: "secret with the output format in a grouped shorthand is rejected",
			command: "kubectl", arguments: []string{"get", "secret", "-Aoyaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret with an allowed output format overridden by yaml is rejected",
			command: "kubectl", arguments: []string{"get", "secret", "-o", "name", "-o", "yaml"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret with yaml overridden by an allowed output format is allowed",
			command: "kubectl", arguments: []string{"get", "secret", "-o", "yaml", "-o", "name"}, allowed: true},
		{name: "secret with --template in front of the resource is rejected",
			command: "kubectl", arguments: []string{"get", "--template", "{{.data}}", "secret"}, allowed: false,
			rejectionReason: contentsNotReadable},
		// The secret is checked before the output format, so that the rejection names what makes the secret special
		// rather than the format, whatever format the request asks for.
		{name: "secret with an unknown output format is rejected as a secret",
			command: "kubectl", arguments: []string{"get", "secret", "-o", "bogusformat"}, allowed: false,
			rejectionReason: contentsNotReadable},
		{name: "secret with a file output format is rejected as a secret",
			command: "kubectl", arguments: []string{"get", "secret", "-o", "jsonpath-file=/etc/passwd"}, allowed: false,
			rejectionReason: contentsNotReadable},

		{name: "describe of a secret is rejected",
			command: "kubectl", arguments: []string{"describe", "secret", "my-secret"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe of secrets in all namespaces is rejected",
			command: "kubectl", arguments: []string{"describe", "secrets", "-A"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe of a secret via type/name is rejected",
			command: "kubectl", arguments: []string{"describe", "secret/my-secret"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "the secret kind form is covered by describe",
			command: "kubectl", arguments: []string{"describe", "Secret", "my-secret"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "the fully qualified secret resource type is covered by describe",
			command: "kubectl", arguments: []string{"describe", "secrets.v1."}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe of a secret with a leading flag is rejected",
			command: "kubectl", arguments: []string{"-n", "x", "describe", "secret", "my-secret"}, allowed: false,
			rejectionReason: describeNotSupported},
		// The secret restriction takes precedence over the one for resource types that can contain secrets, so that the
		// rejection names the stronger of the two.
		{name: "describe of a secret in a later slot is rejected as a secret",
			command: "kubectl", arguments: []string{"describe", "pod/a", "secret/b"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe of a multi-resource list including secrets is rejected as a secret",
			command: "kubectl", arguments: []string{"describe", "configmap,secret"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe of a padded secret resource type is rejected",
			command: "kubectl", arguments: []string{"describe", " secret ", "my-secret"}, allowed: false,
			rejectionReason: describeNotSupported},

		// Config maps: whether they can be read at all is decided by RBAC alone, but the connector walks their content
		// for credentials (see redactConfigMapData), so they are restricted to the output formats it can redact,
		// exactly like a Dash0 custom resource or a workload.
		{name: "config map with -o yaml is allowed",
			command: "kubectl", arguments: []string{"get", "configmap", "my-cm", "-o", "yaml"}, allowed: true},
		{name: "config map shortname with -o json is allowed",
			command: "kubectl", arguments: []string{"get", "cm/my-cm", "-o", "json"}, allowed: true},
		{name: "fully qualified config map as yaml is allowed",
			command: "kubectl", arguments: []string{"get", "configmaps.v1.", "-o", "yaml"}, allowed: true},
		{name: "listing config maps is allowed",
			command: "kubectl", arguments: []string{"get", "configmaps"}, allowed: true},
		{name: "config map with -o name is allowed",
			command: "kubectl", arguments: []string{"get", "cm", "-o", "name"}, allowed: true},
		{name: "sort-by a metadata field of config maps is allowed",
			command: "kubectl", arguments: []string{"get", "configmaps", "--sort-by", ".metadata.name"}, allowed: true},
		{name: "multi-resource list including config maps as yaml is allowed",
			command: "kubectl", arguments: []string{"get", "pods,cm", "-o", "yaml"}, allowed: true},

		{name: "config map with -o jsonpath is rejected",
			command: "kubectl", arguments: []string{"get", "cm", "my-cm", "-o", "jsonpath={.data}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("jsonpath")},
		{name: "config map with -o custom-columns is rejected",
			command: "kubectl", arguments: []string{"get", "cm", "-o", "custom-columns=D:.data"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("custom-columns")},
		{name: "config map with --template is rejected",
			command: "kubectl", arguments: []string{"get", "cm", "--template={{.data}}"}, allowed: false,
			rejectionReason: outputFormatNotRedactable("go-template")},
		{name: "config map with -o kyaml is rejected",
			command: "kubectl", arguments: []string{"get", "cm", "-o", "kyaml"}, allowed: false,
			rejectionReason: outputFormatNotAllowed("kyaml")},
		{name: "describe configmap is rejected",
			command: "kubectl", arguments: []string{"describe", "configmap", "my-cm"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "describe config map via type/name is rejected",
			command: "kubectl", arguments: []string{"describe", "cm/my-cm"}, allowed: false,
			rejectionReason: describeNotSupported},
		{name: "sort-by a data field of config maps is rejected",
			command: "kubectl", arguments: []string{"get", "cm", "--sort-by", ".data.config"}, allowed: false,
			rejectionReason: sortByNotAllowed(".data.config")},

		// Non-sensitive resources are unaffected by the content check.
		{name: "non-secret resource as yaml is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "yaml"}, allowed: true},
		{name: "pod named secret as yaml is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "secret", "-o", "yaml"}, allowed: true},
		{name: "namespace named secret as yaml is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-n", "secret", "-o", "yaml"}, allowed: true},
		{name: "label selector value named secret is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-l", "app=secret", "-o", "yaml"}, allowed: true},
		{name: "namespace named cm as yaml is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-n", "cm", "-o", "yaml"}, allowed: true},
		{name: "pod named cm as yaml is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "cm", "-o", "yaml"}, allowed: true},
		{name: "describe node named cm is rejected like every other describe",
			command: "kubectl", arguments: []string{"describe", "node", "cm"}, allowed: false,
			rejectionReason: describeNotSupported},

		// Allowlisted flags keep working, in every spelling and combination.
		{name: "all-namespaces and output shaping flags are allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-A", "--no-headers", "--show-labels", "-L", "app"}, allowed: true},
		{name: "selector, field selector and sort-by are allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-l", "app=x", "--field-selector", "status.phase=Running", "--sort-by", ".metadata.name"}, allowed: true},
		// --sort-by is evaluated by kubectl against the resources before the connector redacts them, so for a resource
		// type that can contain secrets it may only address metadata and status.
		{name: "sort-by a metadata field of a workload is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "--sort-by", ".metadata.creationTimestamp"}, allowed: true},
		{name: "sort-by a status field of a workload is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "--sort-by", "{.status.startTime}"}, allowed: true},
		{name: "sort-by an indexed status field of a workload is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "--sort-by", ".status.containerStatuses[0].restartCount"}, allowed: true},
		{name: "sort-by cpu of top is allowed",
			command: "kubectl", arguments: []string{"top", "nodes", "--sort-by", "cpu"}, allowed: true},
		{name: "sort-by memory of top is allowed",
			command: "kubectl", arguments: []string{"top", "pods", "--sort-by=memory"}, allowed: true},
		{name: "sort-by a spec field of a workload is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "--sort-by", ".spec.containers[0].env[0].value"}, allowed: false,
			rejectionReason: sortByNotAllowed(".spec.containers[0].env[0].value")},
		{name: "sort-by a filter expression over a workload is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "-o", "name", "--sort-by", "{.spec.containers[0].env[?(@.value>\"S\")].name}"}, allowed: false,
			rejectionReason: sortByNotAllowed("{.spec.containers[0].env[?(@.value>\"S\")].name}")},
		{name: "sort-by the last-applied-configuration annotation of a workload is rejected",
			command: "kubectl", arguments: []string{"get", "deploy", "--sort-by", ".metadata.annotations"}, allowed: false,
			rejectionReason: sortByNotAllowed(".metadata.annotations")},
		{name: "sort-by a wildcard over a workload is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "--sort-by", ".spec.containers[*].env"}, allowed: false,
			rejectionReason: sortByNotAllowed(".spec.containers[*].env")},
		{name: "sort-by a recursive descent over a workload is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "--sort-by", ".metadata..value"}, allowed: false,
			rejectionReason: sortByNotAllowed(".metadata..value")},
		{name: "sort-by the annotations in bracket notation is rejected",
			command: "kubectl", arguments: []string{"get", "pods", "--sort-by", "{.metadata['annotations']['kubectl.kubernetes.io/last-applied-configuration']}"}, allowed: false,
			rejectionReason: sortByNotAllowed("{.metadata['annotations']['kubectl.kubernetes.io/last-applied-configuration']}")},
		{name: "sort-by a spec field of a Dash0 custom resource is rejected",
			command: "kubectl", arguments: []string{"get", "dash0monitorings", "--sort-by", ".spec.export.dash0.authorization.token"}, allowed: false,
			rejectionReason: sortByNotAllowed(".spec.export.dash0.authorization.token")},
		{name: "sort-by a spec field is rejected for a resource type without a credential field as well",
			command: "kubectl", arguments: []string{"get", "services", "--sort-by", ".spec.clusterIP"}, allowed: false,
			rejectionReason: sortByNotAllowed(".spec.clusterIP")},
		// kubectl evaluates --sort-by before the connector sees the response, so for secrets, whose content the
		// connector never serializes, the expression must not be able to address that content either.
		{name: "sort-by a metadata field of secrets is allowed",
			command: "kubectl", arguments: []string{"get", "secrets", "--sort-by", ".metadata.creationTimestamp"}, allowed: true},
		{name: "sort-by a data field of secrets is rejected",
			command: "kubectl", arguments: []string{"get", "secrets", "--sort-by", ".data.password"}, allowed: false,
			rejectionReason: sortByNotAllowed(".data.password")},
		{name: "sort-by a filter expression over secrets is rejected",
			command: "kubectl", arguments: []string{"get", "secrets", "--sort-by", "{.data[?(@>\"S\")]}"}, allowed: false,
			rejectionReason: sortByNotAllowed("{.data[?(@>\"S\")]}")},
		{name: "sort-by the last-applied-configuration annotation of secrets is rejected",
			command: "kubectl", arguments: []string{"get", "secret", "my-secret", "--sort-by", ".metadata.annotations"}, allowed: false,
			rejectionReason: sortByNotAllowed(".metadata.annotations")},
		{name: "sort-by a wildcard over secrets is rejected",
			command: "kubectl", arguments: []string{"get", "secrets", "--sort-by", ".data[*]"}, allowed: false,
			rejectionReason: sortByNotAllowed(".data[*]")},
		{name: "a value starting with a dash is not mistaken for a flag",
			command: "kubectl", arguments: []string{"logs", "my-pod", "--tail", "-1"}, allowed: true},
		{name: "logs flags are allowed",
			command: "kubectl", arguments: []string{"logs", "my-pod", "-c", "c1", "--since", "5m", "--previous", "--timestamps"}, allowed: true},
		{name: "grouped shorthands of allowed flags are allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-Ao", "wide"}, allowed: true},
		{name: "output format attached to a shorthand is allowed",
			command: "kubectl", arguments: []string{"get", "pods", "-owide"}, allowed: true},
		{name: "top and events flags are allowed",
			command: "kubectl", arguments: []string{"events", "--for", "pod/my-pod", "--types", "Warning"}, allowed: true},
		{name: "api-resources flags are allowed",
			command: "kubectl", arguments: []string{"api-resources", "--api-group", "apps", "--namespaced=false", "-o", "name"}, allowed: true},
		{name: "explain flags are allowed",
			command: "kubectl", arguments: []string{"explain", "pods", "--recursive", "--api-version", "v1"}, allowed: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &pb.CommandRequest{Command: tt.command, Arguments: tt.arguments}
			_, err := validateCommandAndParseArguments(req, everySupportedKubectlCommandAllowed())

			if tt.allowed {
				if tt.rejectionReason != "" {
					t.Fatalf("invalid test case %q: expects allowed, but also declares a rejection reason (%q)", tt.name, tt.rejectionReason)
				}
				if err != nil {
					t.Errorf("expected request to be allowed, but it was rejected: %v", err)
				}
				return
			}

			if tt.rejectionReason == "" {
				t.Fatalf(
					"invalid test case %q: expects the request to be rejected, but it does not declare the expected reason",
					tt.name,
				)
			}
			if err == nil {
				t.Fatal("expected request to be rejected, but it was allowed")
			}
			// The reason is compared, not only the fact that the request is rejected: otherwise a case can pass because
			// an earlier check rejected the request, and the restriction it means to cover is never exercised.
			if err.Error() != tt.rejectionReason {
				t.Errorf(
					"expected the request to be rejected with\n\t%s\nbut it was rejected with\n\t%s",
					tt.rejectionReason,
					err,
				)
			}
		})
	}
}

// viaAllowedKubectlCommands is the part of the rejection reasons that names the settings for the allowed commands.
const viaAllowedKubectlCommands = `(via the Helm value operator.kubectlConnector.allowedKubectlCommands, or ` +
	`spec.components.kubectlConnector.allowedKubectlCommands of the Dash0OperatorConfiguration resource)`

// getEventsDisabled is the reason with which "kubectl get events" is rejected while "kubectl events" is disabled.
const getEventsDisabled = `reading events via "kubectl get" is not allowed, because the kubectl command "events" has ` +
	`been disabled in the configuration of the kubectl connector ` + viaAllowedKubectlCommands

// sortByTerminationMessage is the reason with which a --sort-by expression that addresses the termination messages of
// containers is rejected while "kubectl logs" is disabled.
func sortByTerminationMessage(expression string) string {
	return fmt.Sprintf(
		"the --sort-by expression %q is not allowed, because it addresses the termination messages of containers, "+
			"which can hold log output, and the kubectl command \"logs\" has been disabled in the configuration of "+
			"the kubectl connector %s",
		expression,
		viaAllowedKubectlCommands,
	)
}

func TestValidationHonorsTheAllowedKubectlCommands(t *testing.T) {
	defaults := defaultKubectlCommands
	onlyGet := mustParseAllowedKubectlCommands("get")
	logsAndEvents := mustParseAllowedKubectlCommands("logs,events")

	withoutClusterInfo := mustParseAllowedKubectlCommands("api-resources,api-versions,auth,explain,get,logs,top,version")
	clusterInfoDisabled := `the kubectl command "cluster-info" has been disabled in the configuration of the ` +
		`kubectl connector ` + viaAllowedKubectlCommands + `, the only allowed kubectl commands are "api-resources", ` +
		`"api-versions", "auth", "explain", "get", "logs", "top" and "version"`
	eventsDisabled := `the kubectl command "events" has been disabled in the configuration of the ` +
		`kubectl connector ` + viaAllowedKubectlCommands + `, the only allowed kubectl commands are "api-resources", ` +
		`"api-versions", "auth", "cluster-info", "explain", "get", "top" and "version"`

	tests := []struct {
		name            string
		allowed         AllowedKubectlCommands
		arguments       []string
		rejectionReason string
	}{
		{name: "logs is rejected by default", allowed: defaults, arguments: []string{"logs", "my-pod"},
			rejectionReason: `the kubectl command "logs" has been disabled in the configuration of the ` +
				`kubectl connector ` + viaAllowedKubectlCommands + `, the only allowed kubectl commands are ` +
				`"api-resources", "api-versions", "auth", "cluster-info", "explain", "get", "top" and "version"`},
		{name: "events is rejected by default", allowed: defaults, arguments: []string{"events"},
			rejectionReason: `the kubectl command "events" has been disabled in the configuration of the ` +
				`kubectl connector ` + viaAllowedKubectlCommands + `, the only allowed kubectl commands are ` +
				`"api-resources", "api-versions", "auth", "cluster-info", "explain", "get", "top" and "version"`},
		{name: "get is allowed by default", allowed: defaults, arguments: []string{"get", "pods"}},
		{name: "logs is allowed when enabled", allowed: logsAndEvents, arguments: []string{"logs", "my-pod"}},
		{name: "events is allowed when enabled", allowed: logsAndEvents, arguments: []string{"events"}},
		{name: "get is rejected when disabled", allowed: logsAndEvents, arguments: []string{"get", "pods"},
			rejectionReason: `the kubectl command "get" has been disabled in the configuration of the ` +
				`kubectl connector ` + viaAllowedKubectlCommands + `, the only allowed kubectl commands are "events" ` +
				`and "logs"`},
		{name: "a restricted configuration only advertises the allowed commands", allowed: onlyGet,
			arguments: []string{"delete", "pod", "x"},
			rejectionReason: `the kubectl command "delete" is not an allowed read-only command, the only allowed ` +
				`kubectl command is "get"`},
		{name: "bare kubectl is allowed with a restricted configuration", allowed: onlyGet,
			arguments: []string{"--help"}},
		{name: "describe keeps its specific rejection reason", allowed: onlyGet, arguments: []string{"describe", "pods"},
			rejectionReason: describeNotSupported},
		// nolint:lll
		{name: "enabling a command keeps the checks of its flags", allowed: logsAndEvents,
			arguments: []string{"logs", "my-pod", "-f"}, rejectionReason: flagNotAllowedWithLongNameAndShorthand("--follow", "-f")},
		{name: "get events is rejected by default", allowed: defaults, arguments: []string{"get", "events"},
			rejectionReason: getEventsDisabled},
		{name: "get event is rejected by default", allowed: defaults, arguments: []string{"get", "event", "x"},
			rejectionReason: getEventsDisabled},
		{name: "get ev is rejected by default", allowed: defaults, arguments: []string{"get", "ev", "-A"},
			rejectionReason: getEventsDisabled},
		{name: "get events with -o name is rejected by default", allowed: defaults,
			arguments: []string{"get", "events", "-o", "name"}, rejectionReason: getEventsDisabled},
		{name: "get events.events.k8s.io is rejected by default", allowed: defaults,
			arguments: []string{"get", "events.events.k8s.io", "-o", "yaml"}, rejectionReason: getEventsDisabled},
		{name: "get events.v1.events.k8s.io is rejected by default", allowed: defaults,
			arguments: []string{"get", "Events.v1.events.k8s.io"}, rejectionReason: getEventsDisabled},
		{name: "get events in a list of resource types is rejected by default", allowed: defaults,
			arguments: []string{"get", "pods,events"}, rejectionReason: getEventsDisabled},
		{name: "get events in a type/name pair is rejected by default", allowed: defaults,
			arguments: []string{"get", "pod/a", "event/b"}, rejectionReason: getEventsDisabled},
		{name: "get of a resource named events is allowed by default", allowed: defaults,
			arguments: []string{"get", "configmap", "events"}},
		{name: "get events is allowed when events is enabled", allowed: everySupportedKubectlCommandAllowed(),
			arguments: []string{"get", "events", "-o", "yaml"}},
		{name: "sort-by a termination message is rejected by default", allowed: defaults,
			arguments:       []string{"get", "pods", "--sort-by", ".status.containerStatuses[0].lastState.terminated.message"},
			rejectionReason: sortByTerminationMessage(".status.containerStatuses[0].lastState.terminated.message")},
		{name: "sort-by a termination message of an init container is rejected by default", allowed: defaults,
			arguments:       []string{"get", "pods", "--sort-by={.status.initContainerStatuses[1].state.terminated.message}"},
			rejectionReason: sortByTerminationMessage("{.status.initContainerStatuses[1].state.terminated.message}")},
		{name: "sort-by a termination message of an ephemeral container is rejected by default", allowed: defaults,
			arguments: []string{
				"get", "pods", "--sort-by", ".status.ephemeralContainerStatuses[0].state.terminated.message",
			},
			rejectionReason: sortByTerminationMessage(".status.ephemeralContainerStatuses[0].state.terminated.message")},
		{name: "sort-by a termination message in bracket notation is rejected by default", allowed: defaults,
			arguments: []string{
				"get", "pods", "--sort-by", "{.status['containerStatuses'][0]['state']['terminated']['message']}",
			},
			rejectionReason: sortByTerminationMessage(
				"{.status['containerStatuses'][0]['state']['terminated']['message']}",
			)},
		{name: "sort-by a field that contains a termination message is rejected by default", allowed: defaults,
			arguments:       []string{"get", "pods", "--sort-by", ".status.containerStatuses[0].state.terminated"},
			rejectionReason: sortByTerminationMessage(".status.containerStatuses[0].state.terminated")},
		{name: "sort-by a termination message with a backslash in a field name is rejected by default", allowed: defaults,
			arguments:       []string{"get", "pods", "--sort-by", `.status.containerStatuses[0].state.terminated.mes\sage`},
			rejectionReason: sortByTerminationMessage(`.status.containerStatuses[0].state.terminated.mes\sage`)},
		{name: "sort-by a termination message with a backslash in bracket notation is rejected by default",
			allowed: defaults,
			arguments: []string{
				"get", "pods", "--sort-by", `{.status.containerStatuses[0].state.terminated['mes\sage']}`,
			},
			rejectionReason: sortByTerminationMessage(`{.status.containerStatuses[0].state.terminated['mes\sage']}`)},
		{name: "sort-by a termination message with a space before a field is rejected by default", allowed: defaults,
			arguments:       []string{"get", "pods", "--sort-by", "{.status.containerStatuses[0].state.terminated .message}"},
			rejectionReason: sortByTerminationMessage("{.status.containerStatuses[0].state.terminated .message}")},
		{name: "sort-by a termination message with $ before a field is rejected by default", allowed: defaults,
			arguments:       []string{"get", "pods", "--sort-by", "{.status.containerStatuses[0].state.terminated$.message}"},
			rejectionReason: sortByTerminationMessage("{.status.containerStatuses[0].state.terminated$.message}")},
		{name: "sort-by a termination message with @ before a field is rejected by default", allowed: defaults,
			arguments:       []string{"get", "pods", "--sort-by", "{.status.containerStatuses[0].state@.terminated.message}"},
			rejectionReason: sortByTerminationMessage("{.status.containerStatuses[0].state@.terminated.message}")},
		{name: "sort-by the whole status is rejected by default", allowed: defaults,
			arguments: []string{"get", "pods", "--sort-by", ".status"}, rejectionReason: sortByTerminationMessage(".status")},
		{name: "sort-by another field of a terminated state is allowed by default", allowed: defaults,
			arguments: []string{"get", "pods", "--sort-by", ".status.containerStatuses[0].lastState.terminated.exitCode"}},
		{name: "sort-by a termination message is allowed when logs is enabled",
			allowed:   everySupportedKubectlCommandAllowed(),
			arguments: []string{"get", "pods", "--sort-by", ".status.containerStatuses[0].lastState.terminated.message"}},

		// Regression tests for inconsistencies between kubectl's cobra based parsing and our parsing.
		{name: "a disabled command hidden behind -A and an allowed command is rejected", allowed: withoutClusterInfo,
			arguments: []string{"-A", "version", "cluster-info", "dump"}, rejectionReason: clusterInfoDisabled},
		{name: "a disabled command hidden behind --all-namespaces and an allowed command is rejected",
			allowed:   withoutClusterInfo,
			arguments: []string{"--all-namespaces", "version", "cluster-info", "dump"}, rejectionReason: clusterInfoDisabled},
		{name: "a disallowed subcommand hidden behind -A and an allowed command is rejected", allowed: defaults,
			arguments:       []string{"-A", "version", "cluster-info", "dump"},
			rejectionReason: kubectlCommandAllowedBareOnly("cluster-info", "dump")},
		{name: "events hidden behind -A and an allowed command is rejected by default", allowed: defaults,
			arguments: []string{"-A", "version", "events"}, rejectionReason: eventsDisabled},
		{name: "describe hidden behind a grouped shorthand is rejected", allowed: defaults,
			arguments: []string{"-An", "describe", "version", "configmaps"}, rejectionReason: describeNotSupported},
		{name: "events hidden behind a grouped shorthand is rejected by default", allowed: defaults,
			arguments: []string{"-An", "events", "version"}, rejectionReason: eventsDisabled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &pb.CommandRequest{Command: "kubectl", Arguments: tt.arguments}
			_, err := validateCommandAndParseArguments(req, tt.allowed)
			if tt.rejectionReason == "" {
				if err != nil {
					t.Errorf("expected request to be allowed, but it was rejected: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected request to be rejected, but it was allowed")
			}
			if err.Error() != tt.rejectionReason {
				t.Errorf(
					"expected the request to be rejected with\n\t%s\nbut it was rejected with\n\t%s",
					tt.rejectionReason,
					err,
				)
			}
		})
	}
}

// TestHiddenGetIsRedacted covers a "kubectl get" hidden behind a grouped shorthand ending in a value-taking flag
// ("-An"). kubectl executes "get configmaps -A -n version -o yaml", which validation may either reject or allow, but
// if it allows the request, the response has to be routed through redaction.
func TestHiddenGetIsRedacted(t *testing.T) {
	req := &pb.CommandRequest{
		Command:   "kubectl",
		Arguments: []string{"-An", "get", "version", "configmaps", "-o", "yaml"},
	}
	parsed, err := validateCommandAndParseArguments(req, defaultKubectlCommands)
	if err != nil {
		return
	}
	if !responseHasToBeRedacted(parsed) {
		t.Errorf(
			"the request was allowed, but its response would not be redacted (kubectl command: %q)",
			parsed.kubectlCommand,
		)
	}
}

// TestDisallowedSubcommandHiddenBehindTheHelpFlagIsRejected covers "-h" followed by an allowed command: while
// resolving the command, kubectl does not know the help flag yet and takes "version" as its value, so it executes
// "cluster-info dump" ("--help=false" cancels printing the help text). The earlier "--help" request must not change
// how the connector resolves the argument list.
func TestDisallowedSubcommandHiddenBehindTheHelpFlagIsRejected(t *testing.T) {
	earlierReq := &pb.CommandRequest{Command: "kubectl", Arguments: []string{"--help"}}
	if _, err := validateCommandAndParseArguments(earlierReq, defaultKubectlCommands); err != nil {
		t.Fatalf("expected the earlier request to be allowed, but it was rejected: %v", err)
	}

	req := &pb.CommandRequest{
		Command:   "kubectl",
		Arguments: []string{"-h", "version", "cluster-info", "dump", "--help=false"},
	}
	_, err := validateCommandAndParseArguments(req, defaultKubectlCommands)
	if err == nil {
		t.Fatal("expected request to be rejected, but it was allowed")
	}
	if expected := kubectlCommandAllowedBareOnly("cluster-info", "dump"); err.Error() != expected {
		t.Errorf("expected the request to be rejected with\n\t%s\nbut it was rejected with\n\t%s", expected, err)
	}
}

// kubectlCommandRedactionRationale records, for every kubectl command in supportedKubectlCommands, why its response
// cannot be used to exfiltrate secrets. Only "get" is routed through redaction (see responseHasToBeRedacted, which
// returns false for every other kubectl command). Therefor every other entry has to justify itself by not rendering the
// content of a resource at all. Adding a kubectl command to the allowlist without recording a rationale here fails
// TestEveryAllowedKubectlCommandHasARedactionRationale.
var kubectlCommandRedactionRationale = map[string]string{
	"get": "the only kubectl command whose response is redacted, see redactSecretsInResponse",
	"describe": "renders resource content in a text format that cannot be parsed, and is therefore rejected for " +
		"every resource type, see unconditionallyRejectedKubectlCommands",
	"cluster-info": "the bare form only prints the addresses of the control plane and of the cluster's services; its " +
		"subcommands are rejected, see allowedSubcommandsPerKubectlCommand",
	"api-resources": "prints the known resource types and their metadata, never the content of an instance",
	"api-versions":  "prints the available API group/versions only",
	"explain":       "prints the schema of a resource type, not the content of an instance",
	"events": "Renders Event objects, whose messages are emitted by the kubelet and by controllers rather than " +
		"copied from the content of a resource. Allowing access to events is a judgement: an admission webhook is free " +
		"to quote what was submitted to it into a rejection message, which the connector cannot reliably redact. Events " +
		"are supported, but disabled by default (see operator.kubectlConnector.allowedKubectlCommands in the Helm " +
		"chart's values.yaml). Users have to explicitly opt-in.",
	"top": "prints a CPU/memory usage table only",
	"auth": "restricted to \"can-i\", see allowedSubcommandsPerKubectlCommand; it answers with yes/no or with the rule " +
		"list of the kubectl connector's own service account, never with the content of a resource",
	"version": "prints the client and server version only",
	"logs": "Streams the raw log output of a container. Logs cannot be reliably redacted. Logs are supported, but " +
		"disabled by default (see operator.kubectlConnector.allowedKubectlCommands in the Helm chart's values.yaml). " +
		"Users have to explicitly opt-in.",
}

// TestEveryAllowedKubectlCommandHasARedactionRationale guards against the drift that would for example let
// "kubectl cluster-info dump" hand out pod specs etc. unredacted. This checks for the kubectl command that are on the
// allowlist without their response being redacted. Whenever supportedKubectlCommands grows, the new command has to be
// classified deliberately.
func TestEveryAllowedKubectlCommandHasARedactionRationale(t *testing.T) {
	for kubectlCmd := range supportedKubectlCommands {
		if _, hasRationale := kubectlCommandRedactionRationale[kubectlCmd]; !hasRationale {
			t.Errorf(
				"the kubectl command %q is allowed, but no rationale records why its response cannot expose a credential; "+
					"redaction only runs for \"get\" (see responseHasToBeRedacted), so either confirm that this command "+
					"cannot render resource content and add a rationale to kubectlCommandRedactionRationale, or restrict it in "+
					"validation.go",
				kubectlCmd,
			)
		}
	}
	for kubectlCmd := range kubectlCommandRedactionRationale {
		if _, supported := supportedKubectlCommands[kubectlCmd]; !supported {
			t.Errorf(
				"kubectlCommandRedactionRationale has a stale entry for %q, which is not an allowed kubectl command any more",
				kubectlCmd,
			)
		}
	}
}

// TestAdvertisedKubectlCommandsAreNotRejectedUnconditionally pins that the list of allowed kubectl commands, which
// rejection messages hand to the calling agent as the list of commands it may use, names no command that a later check
// rejects for every invocation, even when the configuration lists it. Advertising such a command sends the agent into
// a retry that cannot succeed.
func TestAdvertisedKubectlCommandsAreNotRejectedUnconditionally(t *testing.T) {
	allowed := everySupportedKubectlCommandAllowed()
	for kubectlCmd := range unconditionallyRejectedKubectlCommands {
		if _, supported := supportedKubectlCommands[kubectlCmd]; !supported {
			t.Errorf(
				"unconditionallyRejectedKubectlCommands has a stale entry for %q, which is not on the allowlist any more",
				kubectlCmd,
			)
		}
		if allowed.Allows(kubectlCmd) {
			t.Errorf("the kubectl command %q is rejected for every invocation, but the configuration can enable it", kubectlCmd)
		}
		if strings.Contains(allowed.humanReadable, fmt.Sprintf("%q", kubectlCmd)) {
			t.Errorf(
				"the kubectl command %q is rejected for every invocation, but rejection messages advertise it as allowed",
				kubectlCmd,
			)
		}
	}
}

// TestOnlyGetIsRoutedThroughRedaction pins the invariant the rationales above rely on: responseHasToBeRedacted
// redacts the response of "get" only.
func TestOnlyGetIsRoutedThroughRedaction(t *testing.T) {
	for kubectlCmd := range supportedKubectlCommands {
		parsed, err := parseKubectlArguments([]string{kubectlCmd, "dash0monitorings", "-o", "yaml"})
		if err != nil {
			// Not every kubectl command defines -o/--output.
			parsed, err = parseKubectlArguments([]string{kubectlCmd, "dash0monitorings"})
		}
		if err != nil {
			t.Fatalf("expected the arguments for %q to be parsed, but got an error: %v", kubectlCmd, err)
		}
		canContainSecrets := responseHasToBeRedacted(parsed)
		if kubectlCmd == "get" && !canContainSecrets {
			t.Errorf("expected the response of %q to be routed through redaction", kubectlCmd)
		}
		if kubectlCmd != "get" && canContainSecrets {
			t.Errorf(
				"the response of %q is now routed through redaction; update kubectlCommandRedactionRationale, which "+
					"records that only \"get\" is",
				kubectlCmd,
			)
		}
	}
}

func TestLookupSensitiveResourceType(t *testing.T) {
	tests := []struct {
		resourceType string
		isSensitive  bool
		displayName  string
	}{
		{resourceType: "secret", isSensitive: true, displayName: "secret"},
		{resourceType: "secrets", isSensitive: true, displayName: "secret"},
		{resourceType: "Secrets", isSensitive: true, displayName: "secret"},
		{resourceType: "secrets.v1.", isSensitive: true, displayName: "secret"},
		{resourceType: "configmap", isSensitive: false},
		{resourceType: "configmaps", isSensitive: false},
		{resourceType: "cm", isSensitive: false},
		{resourceType: "pods", isSensitive: false},
		{resourceType: "sealedsecrets", isSensitive: false},
		{resourceType: "", isSensitive: false},
	}

	for _, tt := range tests {
		t.Run(tt.resourceType, func(t *testing.T) {
			resource, isSensitive := lookupSensitiveResourceType(tt.resourceType)
			if isSensitive != tt.isSensitive {
				t.Fatalf("expected isSensitive=%t, got %t", tt.isSensitive, isSensitive)
			}
			if resource.displayName != tt.displayName {
				t.Errorf("expected display name %q, got %q", tt.displayName, resource.displayName)
			}
		})
	}
}

// TestSortByExpressionIsSafe covers the --sort-by guard directly, in particular the JSONPath notations kubectl accepts
// for the same path. kubectl hands the expression to client-go's JSONPath parser, which treats ['annotations'] and
// .annotations as the same step, removes backslashes from field names and skips spaces, "$" and "@" between fields, so
// the guard has to see the expression the way that parser does.
func TestSortByExpressionIsSafe(t *testing.T) {
	tests := []struct {
		expression string
		safe       bool
	}{
		{expression: ".metadata.name", safe: true},
		{expression: "{.metadata.name}", safe: true},
		{expression: "metadata.name", safe: true},
		{expression: ".status.startTime", safe: true},
		{expression: ".status.containerStatuses[0].name", safe: true},
		{expression: ".metadata['name']", safe: true},
		{expression: "metadata['labels']", safe: true},
		{expression: `{.metadata.labels.app\.kubernetes\.io/name}`, safe: true},
		{expression: ".status.containerStatuses[-1].name", safe: true},

		// The annotations hold the verbatim copy of the applied manifest, credentials included, in every notation.
		{expression: ".metadata.annotations", safe: false},
		{expression: ".metadata.annotations.foo", safe: false},
		{expression: ".metadata['annotations']", safe: false},
		{expression: ".metadata[\"annotations\"]", safe: false},
		{expression: ".metadata[ 'annotations' ]", safe: false},
		{expression: "{.metadata['annotations']['kubectl.kubernetes.io/last-applied-configuration']}", safe: false},
		{expression: "{['metadata']['annotations']}", safe: false},
		{expression: `.metadata.annot\ations`, safe: false},
		{expression: `{.metadata.annot\ations.secret}`, safe: false},
		{expression: `{.metadata['annot\ations']}`, safe: false},
		{expression: `{.metadata.\annotations}`, safe: false},
		{expression: "{.metadata .annotations}", safe: false},
		{expression: "{.metadata$.annotations}", safe: false},
		{expression: "{.metadata@.annotations}", safe: false},
		{expression: "{.metadata $ @ .annotations}", safe: false},

		// Anything outside metadata and status, and anything that can address more than one plain field.
		{expression: ".spec.export.dash0.authorization.token", safe: false},
		{expression: ".spec['containers']", safe: false},
		{expression: ".data", safe: false},
		{expression: ".metadata..name", safe: false},
		{expression: ".metadata.*", safe: false},
		{expression: "{.spec.containers[?(@.name=='x')].image}", safe: false},
		// A bracket segment that is neither a quoted key nor a numeric index is not resolvable, so it fails closed
		// rather than matching the "metadata" prefix through its opening bracket.
		{expression: ".metadata[annotations]", safe: false},
		{expression: ".metadata[*]", safe: false},
		{expression: ".status.containerStatuses[0:2].name", safe: false},
		{expression: ".status.containerStatuses[0,1].name", safe: false},
		{expression: "{.metadata.@name}", safe: false},
		{expression: "", safe: false},

		// kubectl cannot sort by these either: client-go's JSONPath parser only accepts single quotes in a bracket
		// segment, and a bracket segment directly after the leading dot yields an empty field name, which matches nothing.
		{expression: "{.metadata[\"name\"]}", safe: false},
		{expression: "{['metadata']['name']}", safe: false},
		{expression: "{.metadata.$.name}", safe: false},
	}

	for _, tt := range tests {
		t.Run(tt.expression, func(t *testing.T) {
			if got := sortByExpressionIsSafe(tt.expression); got != tt.safe {
				t.Errorf("expected sortByExpressionIsSafe(%q)=%t, got %t", tt.expression, tt.safe, got)
			}
		})
	}
}
