// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package kcresources

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/dash0hq/dash0-operator/images/pkg/common"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/resources"
)

// The names of the kubectl connector resources are defined here and nowhere else: the deployment, the service account,
// the cluster role and the cluster role binding are named "<namePrefix>-kubectl-connector" plus a suffix, see
// DeploymentName, ServiceAccountName, ClusterRoleName and ClusterRoleBindingName.
const (
	kubectlConnectorNameSuffix = "kubectl-connector"

	// containerName keeps the name from before the rename, as does the image ghcr.io/dash0hq/agent0-connector: the GKE
	// Autopilot WorkloadAllowlist the connector pod matches (gkeAutopilotAllowlistValue) only accepts this container name
	// and image. Both are renamed together with the switch to an allowlist version that accepts kubectl-connector. The
	// container name is also the service.name of the connector's self-monitoring telemetry.
	containerName = "agent0-connector"

	// legacyNameSuffix is the name under which operator versions before the rename (0.159.0 up to the last release with
	// the name agent0-connector) created the kubectl connector resources, for example "<namePrefix>-agent0-connector". The
	// operator deletes resources with these names before it creates the resources with the new names, see
	// KubectlConnectorResourceManager.deleteLegacyResources.
	legacyNameSuffix = "agent0-connector"

	// authTokenEnvVarName is the environment variable through which the kubectl connector workload receives the Dash0
	// authorization token (either a literal token value or resolved from a Kubernetes secret reference).
	authTokenEnvVarName = "DASH0_KUBECTL_CONNECTOR_AUTH_TOKEN"

	// maxConcurrentCommandsEnvVarName is the environment variable through which the kubectl connector workload receives
	// how many command requests it may execute at the same time.
	maxConcurrentCommandsEnvVarName = "DASH0_KUBECTL_CONNECTOR_MAX_CONCURRENT_COMMANDS"

	// allowedKubectlCommandsEnvVarName is the environment variable through which the kubectl connector workload
	// receives the comma-separated list of kubectl commands it may execute (see the Helm value
	// operator.kubectlConnector.allowedKubectlCommands or spec.components.kubectlConnector.allowedKubectlCommands). The
	// variable is required, the kubectl connector terminates with an error if it is absent, empty, cannot be parsed, or
	// contains a kubectl command the kubectl connector does not support.
	allowedKubectlCommandsEnvVarName = "DASH0_KUBECTL_CONNECTOR_ALLOWED_KUBECTL_COMMANDS"

	// defaultMaxConcurrentCommands is the number of command requests the kubectl connector executes at the same time when
	// the extra config specifies a value below 1. It is bounded by memory: a request that returns the maximum output
	// size costs about 90 MiB, most of it in the kubectl child process and in parsing the output in order to redact
	// credentials from it. Raising it requires raising the container's memory limit and GOMEMLIMIT as well, which is why
	// it is configurable via the Helm value operator.kubectlConnector.maxConcurrentCommands (or
	// spec.components.kubectlConnector.maxConcurrentCommands). It mirrors defaultMaxConcurrentCommands in
	// images/kubectl-connector/src/grpc/grpcclient.go, the fallback within the workload itself.
	defaultMaxConcurrentCommands int32 = 2

	// pprofPort is the port on which the kubectl connector serves pprof on the loopback address, if pprof is enabled via
	// the Helm value operator.kubectlConnector.enablePprof or spec.components.kubectlConnector.enablePprof.
	pprofPort = "1777"

	// label values
	appKubernetesIoNameValue       = "dash0-kubectl-connector"
	legacyAppKubernetesIoNameValue = "dash0-agent0-connector"
	appKubernetesIoInstanceValue   = "dash0-operator"
	appKubernetesIoManagedByValue  = "dash0-operator"
	gkeAutopilotAllowlistKey       = "cloud.google.com/matching-allowlist"
	gkeAutopilotAllowlistValue     = "dash0-agent0-connector-v1.0.5"

	defaultUser  int64 = 65532
	defaultGroup int64 = 65532
)

var (
	deploymentMatchLabels = map[string]string{
		util.AppKubernetesIoNameLabel:     appKubernetesIoNameValue,
		util.AppKubernetesIoInstanceLabel: appKubernetesIoInstanceValue,
	}

	// The environment variables from which the OpenTelemetry Go SDK of the kubectl connector workload derives the
	// Kubernetes resource attributes of its self-monitoring telemetry, see images/pkg/common/otel.go#assembleResource.
	// They are set no matter whether self-monitoring is enabled.
	k8sNodeNameEnvVar = corev1.EnvVar{
		Name: "K8S_NODE_NAME",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"},
		},
	}
	operatorNamespaceEnvVar = corev1.EnvVar{
		Name: "DASH0_OPERATOR_NAMESPACE",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.namespace"},
		},
	}
	k8sPodUidEnvVar = corev1.EnvVar{
		Name: "K8S_POD_UID",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.uid"},
		},
	}
	k8sPodNameEnvVar = corev1.EnvVar{
		Name: "K8S_POD_NAME",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"},
		},
	}
)

// This type just exists to ensure all created objects go through addCommonMetadata.
type clientObject struct {
	object client.Object
}

// selfMonitoringInput carries everything the self-monitoring of the kubectl connector workload is derived from. In
// contrast to util.Agent0ConnectorConfig, which is fixed when the operator manager starts, it comes from the
// Dash0OperatorConfiguration resource and is therefore read again for every reconciliation.
type selfMonitoringInput struct {
	configuration selfmonitoringapiaccess.SelfMonitoringConfiguration
	clusterName   string
}

func assembleDesiredState(
	config *util.Agent0ConnectorConfig,
	authTokenEnvVar *corev1.EnvVar,
	extraConfig util.ExtraConfig,
	selfMonitoring selfMonitoringInput,
) ([]clientObject, error) {
	deployment, err := assembleDeployment(config, authTokenEnvVar, extraConfig, selfMonitoring)
	if err != nil {
		return nil, err
	}
	desiredState := make([]clientObject, 0, 4)
	desiredState = append(desiredState, addCommonMetadata(assembleServiceAccount(config)))
	desiredState = append(desiredState, addCommonMetadata(assembleClusterRole(config, extraConfig)))
	desiredState = append(desiredState, addCommonMetadata(assembleClusterRoleBinding(config)))
	desiredState = append(desiredState, addCommonMetadata(deployment))
	return desiredState, nil
}

func assembleServiceAccount(c *util.Agent0ConnectorConfig) *corev1.ServiceAccount {
	return &corev1.ServiceAccount{
		TypeMeta: metav1.TypeMeta{
			APIVersion: util.K8sApiVersionCoreV1,
			Kind:       "ServiceAccount",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServiceAccountName(c.NamePrefix),
			Namespace: c.OperatorNamespace,
			Labels:    labels(),
		},
	}
}

// allowedVerbs are the only verbs the kubectl connector's cluster role grants. The role is restricted to read-only
// verbs. The verb "watch" would be read-only as well, but streaming commands are not supported.
var allowedVerbs = []string{"get", "list"}

// selfSubjectReviewVerbs are the verbs granted for the self subject review API, the only exception from allowedVerbs.
// Creating a SelfSubjectAccessReview or a SelfSubjectRulesReview does not persist an object: the API server evaluates
// the request and answers it, so this "create" reads the kubectl connector's own permissions and cannot modify any
// cluster state. Both reviews always report on the caller's own service account, they cannot be used to inspect the
// permissions of another identity.
var selfSubjectReviewVerbs = []string{"create"}

// selfSubjectReviewApiGroup and selfSubjectReviewResources identify the self subject review API, the only place where
// selfSubjectReviewVerbs may be granted.
const selfSubjectReviewApiGroup = "authorization.k8s.io"

var selfSubjectReviewResources = []string{"selfsubjectaccessreviews", "selfsubjectrulesreviews"}

// defaultKubectlConnectorRbacRules is the default list of RBAC policy rules the kubectl connector's cluster role grants.
//
// The Helm chart keeps its own copy of these rules in
// helm-chart/dash0-operator/files/kubectl-connector-default-cluster-role-rules.yaml, from which it renders the
// -manager-kubectl-connector-ro cluster role. Kubernetes' privilege escalation prevention only allows the operator to
// grant permissions it holds itself, so both lists always need to be changed together.
var defaultKubectlConnectorRbacRules = []rbacv1.PolicyRule{
	{
		APIGroups: []string{""},
		Resources: []string{
			"componentstatuses",
			"endpoints",
			"limitranges",
			"namespaces",
			"nodes",
			"persistentvolumeclaims",
			"persistentvolumes",
			"podtemplates",
			"pods",
			"replicationcontrollers",
			"resourcequotas",
			"serviceaccounts",
			"services",
		},
		Verbs: allowedVerbs,
	},
	{
		APIGroups: []string{"apps"},
		Resources: []string{
			"controllerrevisions",
			"daemonsets",
			"deployments",
			"replicasets",
			"statefulsets",
		},
		Verbs: allowedVerbs,
	},
	{
		APIGroups: []string{"batch"},
		Resources: []string{
			"cronjobs",
			"jobs",
		},
		Verbs: allowedVerbs,
	},
	{
		APIGroups: []string{"autoscaling"},
		Resources: []string{"horizontalpodautoscalers"},
		Verbs:     allowedVerbs,
	},
	{
		APIGroups: []string{"policy"},
		Resources: []string{"poddisruptionbudgets"},
		Verbs:     allowedVerbs,
	},
	{
		APIGroups: []string{"networking.k8s.io"},
		Resources: []string{
			"ingressclasses",
			"ingresses",
			"ipaddresses",
			"networkpolicies",
			"servicecidrs",
		},
		Verbs: allowedVerbs,
	},
	{
		APIGroups: []string{"discovery.k8s.io"},
		Resources: []string{"endpointslices"},
		Verbs:     allowedVerbs,
	},
	{
		APIGroups: []string{"storage.k8s.io"},
		Resources: []string{
			"csidrivers",
			"csinodes",
			"csistoragecapacities",
			"storageclasses",
			"volumeattachments",
			"volumeattributesclasses",
		},
		Verbs: allowedVerbs,
	},
	{
		APIGroups: []string{"scheduling.k8s.io"},
		Resources: []string{"priorityclasses"},
		Verbs:     allowedVerbs,
	},
	{
		APIGroups: []string{"node.k8s.io"},
		Resources: []string{"runtimeclasses"},
		Verbs:     allowedVerbs,
	},
	{
		APIGroups: []string{"coordination.k8s.io"},
		Resources: []string{"leases"},
		Verbs:     allowedVerbs,
	},
	{
		APIGroups: []string{"certificates.k8s.io"},
		Resources: []string{"certificatesigningrequests"},
		Verbs:     allowedVerbs,
	},
	{
		APIGroups: []string{"flowcontrol.apiserver.k8s.io"},
		Resources: []string{
			"flowschemas",
			"prioritylevelconfigurations",
		},
		Verbs: allowedVerbs,
	},
	{
		// the dynamic resource allocation types
		APIGroups: []string{"resource.k8s.io"},
		Resources: []string{
			"deviceclasses",
			"resourceclaims",
			"resourceclaimtemplates",
			"resourceslices",
		},
		Verbs: allowedVerbs,
	},
	{
		// required by "kubectl top"
		APIGroups: []string{"metrics.k8s.io"},
		Resources: []string{
			"nodes",
			"pods",
		},
		Verbs: allowedVerbs,
	},
	{
		APIGroups: []string{"apiextensions.k8s.io"},
		Resources: []string{"customresourcedefinitions"},
		Verbs:     allowedVerbs,
	},
	{
		APIGroups: []string{"apiregistration.k8s.io"},
		Resources: []string{"apiservices"},
		Verbs:     allowedVerbs,
	},
	{
		APIGroups: []string{"admissionregistration.k8s.io"},
		Resources: []string{
			"mutatingadmissionpolicies",
			"mutatingadmissionpolicybindings",
			"mutatingwebhookconfigurations",
			"validatingadmissionpolicies",
			"validatingadmissionpolicybindings",
			"validatingwebhookconfigurations",
		},
		Verbs: allowedVerbs,
	},
	{
		// Reading the RBAC objects contains no credentials, but it allows to explain why a request has been rejected
		// with a "forbidden" error.
		APIGroups: []string{"rbac.authorization.k8s.io"},
		Resources: []string{
			"clusterrolebindings",
			"clusterroles",
			"rolebindings",
			"roles",
		},
		Verbs: allowedVerbs,
	},
	{
		// required by "kubectl auth can-i" and "kubectl auth can-i --list", which let the kubectl connector report its
		// own permissions.
		APIGroups: []string{"authorization.k8s.io"},
		Resources: []string{
			"selfsubjectaccessreviews",
			"selfsubjectrulesreviews",
		},
		Verbs: selfSubjectReviewVerbs,
	},
	{
		// Dash0 CRDs
		APIGroups: []string{"dash0.com"},
		Resources: []string{"dash0datasets", "dash0generativeaievaluations", "dash0teams"},
		Verbs:     allowedVerbs,
	},
	{
		// Dash0 CRDs
		APIGroups: []string{"operator.dash0.com"},
		Resources: []string{
			"dash0monitorings",
			"dash0notificationchannels",
			"dash0operatorconfigurations",
			"dash0samplingrules",
			"dash0signalcontrols",
			"dash0signaltometrics",
			"dash0spamfilters",
			"dash0syntheticchecks",
			"dash0telemetrytransformationrules",
			"dash0timeseriesaggregations",
			"dash0views",
		},
		Verbs: allowedVerbs,
	},
	{
		// Dash0 CRDs
		APIGroups: []string{"openslo.com"},
		Resources: []string{"slos"},
		Verbs:     allowedVerbs,
	},
	{
		// The third-party resource types the operator itself reconciles, so that the kubectl connector can diagnose the
		// corresponding operator features.
		APIGroups: []string{"monitoring.coreos.com"},
		Resources: []string{
			"podmonitors",
			"probes",
			"prometheusrules",
			"scrapeconfigs",
			"servicemonitors",
		},
		Verbs: allowedVerbs,
	},
	{
		APIGroups: []string{"perses.dev"},
		Resources: []string{"persesdashboards"},
		Verbs:     allowedVerbs,
	},

	// Read access to the non-resource URLs kubectl uses:
	//  - /api, /apis, /apis/<group> - API discovery, which kubectl performs on essentially every command
	//  - /openapi/v2, /openapi/v3 - the OpenAPI schema describing every resource type, used by "kubectl explain"
	//  - /version - server version info
	//  - /healthz, /livez, /readyz - health endpoints
	//
	// The list is identical to the system:discovery cluster role, which Kubernetes binds to the group
	// system:authenticated. Every service account is a member of that group - that is, these are permissions anyone has
	// per default anyway. They are spelled out here to keep the kubectl connector working in clusters where that default
	// binding has been revoked.
	{
		NonResourceURLs: []string{
			"/api",
			"/api/*",
			"/apis",
			"/apis/*",
			"/healthz",
			"/livez",
			"/openapi",
			"/openapi/*",
			"/readyz",
			"/version",
			"/version/",
		},
		Verbs: []string{"get"},
	},
}

// assembleClusterRole creates a cluster-wide, strictly read-only role. By default, it grants get & list on the
// well-known resource types listed in defaultKubectlConnectorRbacRules, which is what read-only kubectl commands
// (kubectl get, kubectl describe, kubectl logs, ...) require for those resource types, plus read access to the
// non-resource URLs kubectl uses.
// The default RBAC rules can be overridden with custom rules via the Helm chart to replace the default rules. Either
// way, the role contains no verbs (update, patch, delete, deletecollection, and create only for self subject review
// API), that would allow modifying cluster state.
func assembleClusterRole(c *util.Agent0ConnectorConfig, extraConfig util.ExtraConfig) *rbacv1.ClusterRole {
	return &rbacv1.ClusterRole{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "rbac.authorization.k8s.io/v1",
			Kind:       "ClusterRole",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:   ClusterRoleName(c.NamePrefix),
			Labels: labels(),
		},
		Rules: clusterRoleRules(extraConfig),
	}
}

// clusterRoleRules returns the rules for the kubectl connector's cluster role: the rules from the extra config map if
// there are any, the default RBAC rules (defaultKubectlConnectorRbacRules) otherwise. The Helm chart renders rules into
// the extra config map when either operator.kubectlConnector.clusterRole.rules (which replace the default rules) or
// operator.kubectlConnector.clusterRole.additionalRules (which the chart merges with its copy of the default rules) is
// set.
func clusterRoleRules(extraConfig util.ExtraConfig) []rbacv1.PolicyRule {
	if len(extraConfig.KubectlConnectorClusterRoleRules) > 0 {
		return cloneRbacRules(extraConfig.KubectlConnectorClusterRoleRules)
	}
	return cloneRbacRules(defaultKubectlConnectorRbacRules)
}

// validateClusterRoleRules verifies that the given custom cluster role rules grant only read access. It returns an
// error describing every violation otherwise. The Helm chart applies the same check, before the rules ever reach the
// cluster; the check here also covers an extra config map that has been edited directly.
//
// The allowed verbs and the self subject review carve-out are duplicated in the named template
// dash0-operator.kubectlConnectorCustomClusterRoleRules in helm-chart/dash0-operator/templates/_helpers.tpl. Both need
// to be changed together: a verb that only the Helm chart rejects fails the installation, while a verb that only this
// function rejects makes the operator skip the kubectl connector without surfacing an error, see ErrMisconfigured.
func validateClusterRoleRules(rules []rbacv1.PolicyRule) error {
	if len(rules) == 0 {
		// No custom rules, the default rules apply.
		return nil
	}

	var allErrors []error
	for ruleIdx, rule := range rules {
		allErrors = append(allErrors, validateRuleShape(ruleIdx, rule)...)

		allowedVerbsForRule := allowedVerbs
		if grantsSelfSubjectReviewsOnly(rule) {
			allowedVerbsForRule = append(slices.Clone(allowedVerbs), selfSubjectReviewVerbs...)
		}
		for _, verb := range rule.Verbs {
			if !slices.Contains(allowedVerbsForRule, verb) {
				allErrors = append(allErrors, fmt.Errorf(
					"rules[%d]: the verb %q is not allowed, the kubectl connector's cluster role must be read-only: only "+
						"the verbs %s are allowed, plus %s for the resources %s in the API group %q",
					ruleIdx,
					verb,
					quoteAndJoin(allowedVerbs),
					quoteAndJoin(selfSubjectReviewVerbs),
					quoteAndJoin(selfSubjectReviewResources),
					selfSubjectReviewApiGroup,
				))
			}
		}
	}

	return errors.Join(allErrors...)
}

// validateRuleShape verifies that a rule is a well-formed RBAC policy rule, mirroring the API server's own
// ValidatePolicyRule. Without this check a malformed rule passes the operator's validation, and the API server rejects
// the cluster role when the operator applies it. That error is not a misconfiguration the operator recognizes, so it
// requeues the reconcile request and retries forever.
func validateRuleShape(ruleIdx int, rule rbacv1.PolicyRule) []error {
	var ruleErrors []error
	if len(rule.Verbs) == 0 {
		ruleErrors = append(ruleErrors, fmt.Errorf("rules[%d]: verbs must contain at least one value", ruleIdx))
	}
	if len(rule.NonResourceURLs) > 0 {
		if len(rule.APIGroups) > 0 || len(rule.Resources) > 0 || len(rule.ResourceNames) > 0 {
			ruleErrors = append(ruleErrors, fmt.Errorf(
				"rules[%d]: a rule cannot apply to both regular resources and non-resource URLs, use one rule for "+
					"nonResourceURLs and another one for apiGroups & resources",
				ruleIdx,
			))
		}
		return ruleErrors
	}
	if len(rule.APIGroups) == 0 {
		ruleErrors = append(ruleErrors, fmt.Errorf(
			"rules[%d]: a rule for regular resources must supply at least one apiGroup, use \"\" for the core API group",
			ruleIdx,
		))
	}
	if len(rule.Resources) == 0 {
		ruleErrors = append(ruleErrors, fmt.Errorf(
			"rules[%d]: a rule for regular resources must supply at least one resource",
			ruleIdx,
		))
	}
	return ruleErrors
}

// grantsSelfSubjectReviewsOnly reports whether a rule addresses nothing but the self subject review API, which is the
// only API for which selfSubjectReviewVerbs may be granted. A rule that also addresses another API group or another
// resource type is not eligible, otherwise it could smuggle a "create" for that resource type.
func grantsSelfSubjectReviewsOnly(rule rbacv1.PolicyRule) bool {
	if len(rule.APIGroups) == 0 || len(rule.Resources) == 0 || len(rule.NonResourceURLs) > 0 {
		return false
	}
	for _, apiGroup := range rule.APIGroups {
		if apiGroup != selfSubjectReviewApiGroup {
			return false
		}
	}
	for _, resource := range rule.Resources {
		if !slices.Contains(selfSubjectReviewResources, resource) {
			return false
		}
	}
	return true
}

func quoteAndJoin(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, fmt.Sprintf("%q", value))
	}
	return strings.Join(quoted, ", ")
}

// cloneRbacRules returns a deep copy of the given rules. The rules must not be shared with the package-level slice or
// with the extra config: the Kubernetes client decodes the API server's response into the object it was given, and the
// JSON decoder writes into the existing backing arrays instead of allocating new ones. A shared rule would therefore be
// overwritten by whatever the API server returns, for every subsequent reconcile of the process.
func cloneRbacRules(source []rbacv1.PolicyRule) []rbacv1.PolicyRule {
	rules := make([]rbacv1.PolicyRule, 0, len(source))
	for _, rule := range source {
		rules = append(rules, *rule.DeepCopy())
	}
	return rules
}

func assembleClusterRoleBinding(c *util.Agent0ConnectorConfig) *rbacv1.ClusterRoleBinding {
	return &rbacv1.ClusterRoleBinding{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "rbac.authorization.k8s.io/v1",
			Kind:       "ClusterRoleBinding",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:   ClusterRoleBindingName(c.NamePrefix),
			Labels: labels(),
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "ClusterRole",
			Name:     ClusterRoleName(c.NamePrefix),
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      ServiceAccountName(c.NamePrefix),
				Namespace: c.OperatorNamespace,
			},
		},
	}
}

// joinAllowedKubectlCommands renders the enabled kubectl commands as a sorted, comma-separated list.
func joinAllowedKubectlCommands(allowedKubectlCommands map[string]bool) string {
	enabled := make([]string, 0, len(allowedKubectlCommands))
	for kubectlCommand, allowed := range allowedKubectlCommands {
		if allowed {
			enabled = append(enabled, kubectlCommand)
		}
	}
	slices.Sort(enabled)
	return strings.Join(enabled, ",")
}

func assembleDeployment(
	c *util.Agent0ConnectorConfig,
	authTokenEnvVar *corev1.EnvVar,
	extraConfig util.ExtraConfig,
	selfMonitoring selfMonitoringInput,
) (*appsv1.Deployment, error) {
	replicas := int32(1)
	deploymentName := DeploymentName(c.NamePrefix)

	maxConcurrentCommands := extraConfig.KubectlConnectorMaxConcurrentCommands
	if maxConcurrentCommands < 1 {
		maxConcurrentCommands = defaultMaxConcurrentCommands
	}

	container := corev1.Container{
		Name:  containerName,
		Image: c.Images.Agent0ConnectorImage,
		Env: []corev1.EnvVar{
			{
				Name:  util.EnvVarGoMemLimit,
				Value: extraConfig.KubectlConnectorContainerResources.EffectiveGoMemLimitPercent(util.Agent0ConnectorGoMemLimitPercent),
			},
			{
				// The kubectl connector workload uses the pseudo cluster UID as its client ID when connecting to the
				// Dash0 backend.
				Name:  "K8S_CLUSTER_UID",
				Value: string(c.PseudoClusterUid),
			},
			{
				// The address of the Dash0 backend service the kubectl connector workload connects to.
				Name:  "DASH0_KUBECTL_CONNECTOR_SERVER_ADDRESS",
				Value: c.ServerAddress,
			},
			{
				// kubectl writes its discovery cache below $HOME; point it at the writable tmp volume since the root
				// filesystem is read-only.
				Name:  "DASH0_KUBECTL_TMP",
				Value: "/tmp",
			},
			{
				// How many command requests the workload executes at the same time.
				Name:  maxConcurrentCommandsEnvVarName,
				Value: strconv.Itoa(int(maxConcurrentCommands)),
			},
			{
				Name:  "K8S_CLUSTER_NAME",
				Value: selfMonitoring.clusterName,
			},
			{
				Name:  "K8S_DEPLOYMENT_NAME",
				Value: deploymentName,
			},
			k8sNodeNameEnvVar,
			operatorNamespaceEnvVar,
			k8sPodUidEnvVar,
			k8sPodNameEnvVar,
		},
		VolumeMounts: []corev1.VolumeMount{
			{
				Name:      "tmp",
				MountPath: "/tmp",
			},
		},
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			ReadOnlyRootFilesystem:   new(true),
			RunAsNonRoot:             new(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		},
		Resources: extraConfig.KubectlConnectorContainerResources.ToResourceRequirements(),
	}

	if authTokenEnvVar != nil {
		// A missing authorization token is tolerated here so the desired state can still be assembled for DeleteResources
		// (where the token is irrelevant).
		container.Env = append(container.Env, *authTokenEnvVar)
	}

	container.Env = append(container.Env, corev1.EnvVar{
		Name:  allowedKubectlCommandsEnvVarName,
		Value: joinAllowedKubectlCommands(extraConfig.KubectlConnectorAllowedKubectlCommands),
	})

	if extraConfig.KubectlConnectorEnablePprof {
		container.Env = append(container.Env, corev1.EnvVar{
			Name:  common.PprofPortEnvVarName,
			Value: pprofPort,
		})
	}

	if c.Insecure {
		container.Env = append(container.Env, corev1.EnvVar{
			// Disables TLS for the connection to the Dash0 backend; only intended for local development.
			Name:  "DASH0_KUBECTL_CONNECTOR_INSECURE",
			Value: "true",
		})
	}

	if c.Images.Agent0ConnectorImagePullPolicy != "" {
		container.ImagePullPolicy = c.Images.Agent0ConnectorImagePullPolicy
	}

	podSpec := corev1.PodSpec{
		ServiceAccountName: ServiceAccountName(c.NamePrefix),
		Tolerations:        extraConfig.KubectlConnectorTolerations,
		Containers: []corev1.Container{
			container,
		},
		Volumes: []corev1.Volume{
			{
				// Writable scratch volume for kubectl's discovery cache, given the read-only root filesystem.
				Name: "tmp",
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
			},
		},
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot: new(true),
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
			RunAsUser:  util.RunAsID(c.IsOpenShift, defaultUser),
			RunAsGroup: new(defaultGroup),
		},
	}

	templateLabels := labels()
	if c.IsGkeAutopilot {
		templateLabels[gkeAutopilotAllowlistKey] = gkeAutopilotAllowlistValue
	}

	if extraConfig.KubectlConnectorNodeAffinity != nil {
		podSpec.Affinity = &corev1.Affinity{
			NodeAffinity: extraConfig.KubectlConnectorNodeAffinity,
		}
	}

	deployment := &appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "apps/v1",
			Kind:       "Deployment",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:        deploymentName,
			Namespace:   c.OperatorNamespace,
			Labels:      util.MergeMaps(labels(), extraConfig.KubectlConnectorLabels),
			Annotations: util.MergeMaps(nil, extraConfig.KubectlConnectorAnnotations),
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			// A rolling update would start the new pod while the old one is still connected to the Dash0 backend with the
			// same cluster UID, and the two would replace each other's connection until the old pod has terminated.
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
			Selector: &metav1.LabelSelector{
				MatchLabels: deploymentMatchLabels,
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      util.MergeMaps(templateLabels, extraConfig.KubectlConnectorPodLabels),
					Annotations: util.MergeMaps(nil, extraConfig.KubectlConnectorPodAnnotations),
				},
				Spec: podSpec,
			},
		},
	}

	if selfMonitoring.configuration.SelfMonitoringEnabled {
		if err := selfmonitoringapiaccess.EnableSelfMonitoringInDeployment(
			deployment,
			selfMonitoring.configuration,
			c.Images.GetOperatorVersion(),
			c.DevelopmentMode,
			"",
		); err != nil {
			return nil, err
		}
	}

	return deployment, nil
}

// ---utils---

// ServiceAccountName returns the name of the kubectl connector service account, "<namePrefix>-kubectl-connector-sa".
func ServiceAccountName(namePrefix string) string {
	return resources.RenderName(namePrefix, kubectlConnectorNameSuffix, "sa")
}

// ClusterRoleName returns the name of the kubectl connector cluster role, "<namePrefix>-kubectl-connector-cr".
func ClusterRoleName(namePrefix string) string {
	return resources.RenderName(namePrefix, kubectlConnectorNameSuffix, "cr")
}

// ClusterRoleBindingName returns the name of the kubectl connector cluster role binding,
// "<namePrefix>-kubectl-connector-crb".
func ClusterRoleBindingName(namePrefix string) string {
	return resources.RenderName(namePrefix, kubectlConnectorNameSuffix, "crb")
}

// DeploymentName returns the name of the kubectl connector deployment, which is "<namePrefix>-kubectl-connector".
func DeploymentName(namePrefix string) string {
	return resources.RenderName(namePrefix, kubectlConnectorNameSuffix)
}

// LegacyServiceAccountName returns the name of the service account that operator versions before the rename created,
// "<namePrefix>-agent0-connector-sa".
func LegacyServiceAccountName(namePrefix string) string {
	return resources.RenderName(namePrefix, legacyNameSuffix, "sa")
}

// LegacyClusterRoleName returns the name of the cluster role that operator versions before the rename created,
// "<namePrefix>-agent0-connector-cr".
func LegacyClusterRoleName(namePrefix string) string {
	return resources.RenderName(namePrefix, legacyNameSuffix, "cr")
}

// LegacyClusterRoleBindingName returns the name of the cluster role binding that operator versions before the rename
// created, "<namePrefix>-agent0-connector-crb".
func LegacyClusterRoleBindingName(namePrefix string) string {
	return resources.RenderName(namePrefix, legacyNameSuffix, "crb")
}

// LegacyDeploymentName returns the name of the deployment that operator versions before the rename created,
// "<namePrefix>-agent0-connector".
func LegacyDeploymentName(namePrefix string) string {
	return resources.RenderName(namePrefix, legacyNameSuffix)
}

func addCommonMetadata(object client.Object) clientObject {
	// For clusters managed by ArgoCD, we need to prevent ArgoCD to sync or prune resources that have no owner
	// reference, which are all cluster-scoped resources, like cluster roles & cluster role bindings. We could add the
	// annotation to achieve that only to the cluster-scoped resources, but instead we just apply it to all resources we
	// manage.
	// * https://github.com/argoproj/argo-cd/issues/4764#issuecomment-722661940 -- this is where they say that only top
	//   level resources are pruned (that is basically the same as resources without an owner reference).
	// * The docs for preventing this on a resource level are here:
	//   https://argo-cd.readthedocs.io/en/stable/user-guide/sync-options/#no-prune-resources
	//   https://argo-cd.readthedocs.io/en/stable/user-guide/compare-options/#ignoring-resources-that-are-extraneous
	if object.GetAnnotations() == nil {
		object.SetAnnotations(map[string]string{})
	}
	object.GetAnnotations()["argocd.argoproj.io/sync-options"] = "Prune=false"
	object.GetAnnotations()["argocd.argoproj.io/compare-options"] = "IgnoreExtraneous"
	return clientObject{
		object: object,
	}
}

func labels() map[string]string {
	return map[string]string{
		util.AppKubernetesIoNameLabel:      appKubernetesIoNameValue,
		util.AppKubernetesIoInstanceLabel:  appKubernetesIoInstanceValue,
		util.AppKubernetesIoManagedByLabel: appKubernetesIoManagedByValue,
	}
}
