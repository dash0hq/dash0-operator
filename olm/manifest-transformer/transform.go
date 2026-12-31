// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	kubeversion "k8s.io/apimachinery/pkg/version"
	"sigs.k8s.io/yaml"

	"github.com/dash0hq/dash0-operator/internal/collectors/otelcolresources"
	"github.com/dash0hq/dash0-operator/internal/profiling/prresources"
	"github.com/dash0hq/dash0-operator/internal/startup"
)

const (
	// placeholder is the value olm/values-olm.yaml uses for settings the chart requires but the bundle must not contain.
	placeholder           = "olm-bundle-placeholder"
	placeholderAnnotation = "dash0.com/" + placeholder
	helmHookAnnotation    = "helm.sh/hook"
	versionLabel          = "app.kubernetes.io/version"

	kindClusterServiceVersion    = "ClusterServiceVersion"
	kindCustomResourceDefinition = "CustomResourceDefinition"
	kindDeployment               = "Deployment"
	managerContainerName         = "manager"
	containerImageAnnotation     = "containerImage"

	// OLM mounts the webhook serving certificate at the default path of the controller-runtime webhook server.
	webhookServingCertsPath = "/tmp/k8s-webhook-server/serving-certs"
	// OLM creates the webhook service as <deployment name>-service.
	olmWebhookServiceNameSuffix = "-service"

	// The env var names mirror the constants in internal/startup/operator_manager_startup.go.
	webhookServiceNameEnvVarName     = "DASH0_WEBHOOK_SERVICE_NAME"
	agent0ConnectorEnabledEnvVarName = "DASH0_KUBECTL_CONNECTOR_ENABLED"
	ebpfProfilerEnabledEnvVarName    = "DASH0_EBPF_PROFILER_ENABLED"
	// collectorOwnerClusterRoleEnvVarName names a cluster role that only the Helm chart renders, OLM generates the names
	// of the cluster roles in the bundle.
	collectorOwnerClusterRoleEnvVarName = "DASH0_COLLECTOR_OWNER_CLUSTER_ROLE"
	relatedImageEnvVarPrefix            = "RELATED_IMAGE_"

	// sccClusterRoleNameSuffix is appended to the name of an external service account to name its ClusterRole, which only
	// exists in the bundle input; operator-sdk turns the role into clusterPermissions.
	sccClusterRoleNameSuffix = "-scc"
	// privilegedScc is the built-in SecurityContextConstraints of OpenShift that the privileged workloads run with.
	privilegedScc = "privileged"
)

// externalServiceAccount is a service account that the bundle declares for a privileged workload the operator manages.
// OLM creates it from the CSV, and the operator uses it instead of a service account it manages itself.
type externalServiceAccount struct {
	name string
	// flag is the command-line flag of the operator manager that sets the service account of the workload.
	flag     string
	workload string
}

var (
	// supportedKinds lists the kinds the chart renders for the bundle, plus the CSV base; anything else (for example the
	// OpenShift SecurityContextConstraints or the Secret with the generated webhook certificate) means that
	// olm/values-olm.yaml no longer matches the chart.
	supportedKinds = []string{
		"ClusterRole",
		"ClusterRoleBinding",
		kindClusterServiceVersion,
		"ConfigMap",
		kindCustomResourceDefinition,
		kindDeployment,
		"MutatingWebhookConfiguration",
		"Role",
		"RoleBinding",
		"Service",
		"ServiceAccount",
		"ValidatingWebhookConfiguration",
	}

	removedLabels = []string{"helm.sh/chart", "app.kubernetes.io/managed-by"}

	// fixedArgs stay container args, a Subscription must not change them: the bind addresses have to match the probes of
	// the Deployment, and leader election has to stay enabled. All other args are converted to environment variables,
	// which a Subscription can override via spec.config.env.
	fixedArgs = []string{"health-probe-bind-address", "metrics-bind-address", "leader-elect"}

	// operatorConfigurationArgPrefix marks the args for the operator configuration resource the operator creates for
	// Helm installs. Under OLM, users create the Dash0OperatorConfiguration resource themselves.
	operatorConfigurationArgPrefix = "operator-configuration-"

	// agent0ConnectorSettingEnvVarNames are all kubectl connector settings the chart can render; olm/values-olm.yaml
	// fills the mandatory ones with placeholders. They are set via the Subscription together with
	// DASH0_KUBECTL_CONNECTOR_ENABLED=true. A mandatory setting missing here fails the placeholder check, an optional one
	// keeps its chart value in the bundle. DASH0_KUBECTL_CONNECTOR_OWNER_CLUSTER_ROLE names a cluster role that only the
	// Helm chart renders; OLM installations have no such cluster role.
	agent0ConnectorSettingEnvVarNames = []string{
		"DASH0_KUBECTL_CONNECTOR_SERVER_ADDRESS",
		"DASH0_KUBECTL_CONNECTOR_TOKEN",
		"DASH0_KUBECTL_CONNECTOR_SECRET_REF_NAME",
		"DASH0_KUBECTL_CONNECTOR_SECRET_REF_KEY",
		"DASH0_KUBECTL_CONNECTOR_INSECURE",
		"DASH0_KUBECTL_CONNECTOR_OWNER_CLUSTER_ROLE",
	}

	// ebpfProfilerImageEnvVarNames are the images of the eBPF profiler, which the chart only renders with
	// operator.ebpfProfilerEnabled=true.
	ebpfProfilerImageEnvVarNames = []string{"DASH0_EBPF_PROFILER_IMAGE", "DASH0_DEBUGINFO_PROXY_IMAGE"}

	// externalServiceAccounts get the use of the privileged SCC on OpenShift; generate-bundle.sh passes their names to
	// operator-sdk via --extra-service-accounts. On clusters without OpenShift, the rule has no effect.
	externalServiceAccounts = []externalServiceAccount{
		{
			name:     otelcolresources.OlmDaemonSetServiceAccountName,
			flag:     "dash0-otel-collector-daemonset-service-account-name",
			workload: "collector daemonset",
		},
		{
			name:     prresources.OlmEbpfProfilerServiceAccountName,
			flag:     "dash0-ebpf-profiler-service-account-name",
			workload: "eBPF profiler",
		},
	}

	imageEnvVarNamePattern = regexp.MustCompile(`^DASH0_([A-Z0-9_]+)_IMAGE$`)
)

// transform reads the multi-document output of helm template from in and writes the manifests for operator-sdk generate
// bundle to out. Every change is reported on log. It fails on any input it does not expect, so that a change to the
// chart cannot silently produce a broken bundle.
func transform(in io.Reader, out io.Writer, log io.Writer, version string) error {
	docs, err := readDocuments(in)
	if err != nil {
		return err
	}
	kept := make([]*unstructured.Unstructured, 0, len(docs))
	var csvs []*unstructured.Unstructured
	deployments := 0
	managerImage := ""
	namespace := ""
	for _, doc := range docs {
		if _, isHook := doc.GetAnnotations()[helmHookAnnotation]; isHook {
			fmt.Fprintf(log, "dropped the Helm hook %s %s\n", doc.GetKind(), doc.GetName())
			continue
		}
		if !slices.Contains(supportedKinds, doc.GetKind()) {
			return fmt.Errorf(
				"%s %s: the kind %s is not expected in the bundle, check olm/values-olm.yaml",
				doc.GetKind(), doc.GetName(), doc.GetKind())
		}
		removePlaceholderAnnotation(doc)
		doc.SetLabels(updateLabels(doc.GetLabels(), version))
		if doc.GetKind() == "MutatingWebhookConfiguration" || doc.GetKind() == "ValidatingWebhookConfiguration" {
			reportIgnoredNamespaceSelectors(doc, log)
		}
		if doc.GetKind() == kindCustomResourceDefinition {
			if err = serveOnlyStorageVersion(doc, log); err != nil {
				return fmt.Errorf("the CustomResourceDefinition %s: %w", doc.GetName(), err)
			}
		}
		if doc.GetKind() == kindDeployment {
			deployments++
			if managerImage, err = transformDeployment(doc, version, log); err != nil {
				return fmt.Errorf("the Deployment %s: %w", doc.GetName(), err)
			}
			namespace = doc.GetNamespace()
		}
		if doc.GetKind() == kindClusterServiceVersion {
			csvs = append(csvs, doc)
		}
		kept = append(kept, doc)
	}
	if deployments != 1 {
		return fmt.Errorf("expected exactly one Deployment, found %d", deployments)
	}
	if len(csvs) > 1 {
		return fmt.Errorf("expected at most one ClusterServiceVersion, found %d", len(csvs))
	}
	for _, csv := range csvs {
		setContainerImage(csv, managerImage, log)
	}
	for _, account := range externalServiceAccounts {
		docs, err := externalServiceAccountDocuments(account, namespace)
		if err != nil {
			return err
		}
		kept = append(kept, docs...)
		fmt.Fprintf(log, "added the service account %s for the %s with the use of the %s SecurityContextConstraints\n",
			account.name, account.workload, privilegedScc)
	}
	return writeDocuments(out, kept)
}

// externalServiceAccountDocuments returns the service account and its binding to the use of the privileged
// SecurityContextConstraints. generate-bundle.sh passes the service account to operator-sdk via
// --extra-service-accounts, so it ends up in clusterPermissions.
func externalServiceAccountDocuments(
	account externalServiceAccount,
	namespace string,
) ([]*unstructured.Unstructured, error) {
	clusterRoleName := account.name + sccClusterRoleNameSuffix
	serviceAccount := &corev1.ServiceAccount{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceAccount"},
		ObjectMeta: metav1.ObjectMeta{Name: account.name, Namespace: namespace},
	}
	clusterRole := &rbacv1.ClusterRole{
		TypeMeta:   metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: "ClusterRole"},
		ObjectMeta: metav1.ObjectMeta{Name: clusterRoleName},
		Rules: []rbacv1.PolicyRule{{
			APIGroups:     []string{"security.openshift.io"},
			Resources:     []string{"securitycontextconstraints"},
			ResourceNames: []string{privilegedScc},
			Verbs:         []string{"use"},
		}},
	}
	clusterRoleBinding := &rbacv1.ClusterRoleBinding{
		TypeMeta:   metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: "ClusterRoleBinding"},
		ObjectMeta: metav1.ObjectMeta{Name: clusterRoleName},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     clusterRoleName,
		},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Name:      account.name,
			Namespace: namespace,
		}},
	}
	docs := make([]*unstructured.Unstructured, 0, 3)
	for _, object := range []runtime.Object{serviceAccount, clusterRole, clusterRoleBinding} {
		content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(object)
		if err != nil {
			return nil, fmt.Errorf("cannot convert the %s: %w", object.GetObjectKind().GroupVersionKind().Kind, err)
		}
		docs = append(docs, &unstructured.Unstructured{Object: content})
	}
	return docs, nil
}

// setContainerImage sets the containerImage annotation of the CSV base to the image of the manager container, since the
// image tag changes with every release.
func setContainerImage(csv *unstructured.Unstructured, image string, log io.Writer) {
	annotations := csv.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[containerImageAnnotation] = image
	csv.SetAnnotations(annotations)
	fmt.Fprintf(log, "set the annotation %s of the ClusterServiceVersion %s to %s\n",
		containerImageAnnotation, csv.GetName(), image)
}

func readDocuments(in io.Reader) ([]*unstructured.Unstructured, error) {
	reader := utilyaml.NewYAMLReader(bufio.NewReader(in))
	var docs []*unstructured.Unstructured
	for {
		raw, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return docs, nil
		}
		if err != nil {
			return nil, fmt.Errorf("cannot read the input: %w", err)
		}
		jsonDoc, err := yaml.YAMLToJSON(raw)
		if err != nil {
			return nil, fmt.Errorf("cannot parse a document: %w", err)
		}
		if trimmed := bytes.TrimSpace(jsonDoc); len(trimmed) == 0 || string(trimmed) == "null" {
			// a template that renders nothing but the "# Source:" comment
			continue
		}
		doc := &unstructured.Unstructured{}
		if err = doc.UnmarshalJSON(jsonDoc); err != nil {
			return nil, fmt.Errorf("cannot parse a document: %w", err)
		}
		docs = append(docs, doc)
	}
}

func writeDocuments(out io.Writer, docs []*unstructured.Unstructured) error {
	for _, doc := range docs {
		data, err := yaml.Marshal(doc.Object)
		if err != nil {
			return fmt.Errorf("%s %s: cannot serialize the document: %w", doc.GetKind(), doc.GetName(), err)
		}
		if bytes.Contains(data, []byte(placeholder)) {
			return fmt.Errorf("%s %s still contains the placeholder %q", doc.GetKind(), doc.GetName(), placeholder)
		}
		if _, err = fmt.Fprintf(out, "---\n%s", data); err != nil {
			return err
		}
	}
	return nil
}

func removePlaceholderAnnotation(doc *unstructured.Unstructured) {
	annotations := doc.GetAnnotations()
	if _, ok := annotations[placeholderAnnotation]; !ok {
		return
	}
	delete(annotations, placeholderAnnotation)
	if len(annotations) == 0 {
		annotations = nil
	}
	doc.SetAnnotations(annotations)
}

// reportIgnoredNamespaceSelectors warns about webhooks with a namespaceSelector. The webhookdefinitions of a CSV have
// no namespaceSelector, OLM sets the selector of the OperatorGroup instead (none for AllNamespaces).
func reportIgnoredNamespaceSelectors(doc *unstructured.Unstructured, log io.Writer) {
	webhooks, _, _ := unstructured.NestedSlice(doc.Object, "webhooks")
	for _, item := range webhooks {
		webhook, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if _, hasNamespaceSelector := webhook["namespaceSelector"]; hasNamespaceSelector {
			fmt.Fprintf(log, "warning: OLM does not apply the namespaceSelector of the webhook %v in %s %s\n",
				webhook["name"], doc.GetKind(), doc.GetName())
		}
	}
}

// serveOnlyStorageVersion removes the conversion webhook and all older versions from a CRD with a conversion webhook.
// The conversion config would have to name the namespace of the webhook service, and OLM replaces the CRD on every
// upgrade before it sets its own conversion config.
func serveOnlyStorageVersion(doc *unstructured.Unstructured, log io.Writer) error {
	strategy, _, _ := unstructured.NestedString(doc.Object, "spec", "conversion", "strategy")
	if strategy != "Webhook" {
		return nil
	}
	versions, _, err := unstructured.NestedSlice(doc.Object, "spec", "versions")
	if err != nil {
		return fmt.Errorf("cannot read the versions: %w", err)
	}
	var storageVersion map[string]any
	var otherVersionNames []string
	for _, item := range versions {
		entry, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("unexpected entry in the versions: %v", item)
		}
		if entry["storage"] == true {
			storageVersion = entry
		} else {
			otherVersionNames = append(otherVersionNames, fmt.Sprint(entry["name"]))
		}
	}
	if storageVersion == nil {
		return errors.New("there is no storage version")
	}
	storageVersionName := fmt.Sprint(storageVersion["name"])
	if storageVersion["served"] != true {
		return fmt.Errorf("the storage version %s is not served", storageVersionName)
	}
	for _, name := range otherVersionNames {
		if kubeversion.CompareKubeAwareVersionStrings(name, storageVersionName) > 0 {
			return fmt.Errorf("the version %s is newer than the storage version %s and would not be served", name,
				storageVersionName)
		}
	}
	if err = unstructured.SetNestedSlice(doc.Object, []any{storageVersion}, "spec", "versions"); err != nil {
		return fmt.Errorf("cannot set the versions: %w", err)
	}
	unstructured.RemoveNestedField(doc.Object, "spec", "conversion")
	fmt.Fprintf(log, "removed the conversion webhook and all versions but the storage version %s from the "+
		"CustomResourceDefinition %s\n", storageVersionName, doc.GetName())
	return nil
}

func updateLabels(labels map[string]string, version string) map[string]string {
	for _, label := range removedLabels {
		delete(labels, label)
	}
	if _, ok := labels[versionLabel]; ok {
		labels[versionLabel] = version
	}
	if len(labels) == 0 {
		return nil
	}
	return labels
}

// transformDeployment adapts the Deployment of the operator manager to OLM and returns the image of the manager
// container.
func transformDeployment(doc *unstructured.Unstructured, version string, log io.Writer) (string, error) {
	deployment := &appsv1.Deployment{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(doc.Object, deployment); err != nil {
		return "", fmt.Errorf("cannot parse the Deployment: %w", err)
	}
	deployment.Spec.Template.Labels = updateLabels(deployment.Spec.Template.Labels, version)

	podSpec := &deployment.Spec.Template.Spec
	containerIdx := slices.IndexFunc(podSpec.Containers, func(c corev1.Container) bool {
		return c.Name == managerContainerName
	})
	if containerIdx < 0 {
		return "", fmt.Errorf("there is no container named %s", managerContainerName)
	}
	container := &podSpec.Containers[containerIdx]
	if container.Image == "" {
		return "", fmt.Errorf("the container %s has no image", managerContainerName)
	}

	if err := convertArgsToEnvVars(container, log); err != nil {
		return "", err
	}
	webhookServiceName := deployment.Name + olmWebhookServiceNameSuffix
	if err := setEnvVar(container, webhookServiceNameEnvVarName, webhookServiceName); err != nil {
		return "", err
	}
	fmt.Fprintf(log, "set %s to %s, the name of the webhook service OLM creates\n",
		webhookServiceNameEnvVarName, webhookServiceName)
	if err := disableAgent0Connector(container, log); err != nil {
		return "", err
	}
	if err := disableEbpfProfiler(container, log); err != nil {
		return "", err
	}
	if err := removeCollectorOwnerClusterRole(container, log); err != nil {
		return "", err
	}
	if err := removeWebhookCertificateVolume(podSpec, container, log); err != nil {
		return "", err
	}
	for _, account := range externalServiceAccounts {
		if err := addExternalServiceAccountEnvVar(container, account, log); err != nil {
			return "", err
		}
	}
	if err := addRelatedImageEnvVars(container, log); err != nil {
		return "", err
	}
	image := container.Image

	transformed, err := runtime.DefaultUnstructuredConverter.ToUnstructured(deployment)
	if err != nil {
		return "", fmt.Errorf("cannot convert the Deployment: %w", err)
	}
	doc.Object = transformed
	return image, nil
}

// convertArgsToEnvVars replaces every container arg that is not in fixedArgs with the environment variable the operator
// manager reads as a fallback for the flag (see startup.EnvVarNameForFlag). Each arg is checked against the flags of
// the operator manager, since an environment variable for an unknown flag would be ignored silently at runtime. Args
// for the operator configuration resource and args with an empty value are rejected.
func convertArgsToEnvVars(container *corev1.Container, log io.Writer) error {
	flags := startup.NewOperatorManagerFlagSet()
	args := make([]string, 0, len(fixedArgs))
	for _, arg := range container.Args {
		name, value, err := parseArg(flags, arg)
		if err != nil {
			return err
		}
		if slices.Contains(fixedArgs, name) {
			args = append(args, arg)
			continue
		}
		if strings.HasPrefix(name, operatorConfigurationArgPrefix) {
			return fmt.Errorf(
				"the argument --%s is not supported in the bundle, render the chart without operator.dash0Export and "+
					"operator.exports", name)
		}
		if value == "" {
			// the operator treats an empty environment variable as unset
			return fmt.Errorf("the argument --%s has an empty value, which an environment variable cannot express", name)
		}
		envVarName := startup.EnvVarNameForFlag(name)
		if findEnvVar(container.Env, envVarName) != nil {
			return fmt.Errorf(
				"cannot convert the argument %s, the environment variable %s is already set", arg, envVarName)
		}
		container.Env = append(container.Env, corev1.EnvVar{Name: envVarName, Value: value})
		fmt.Fprintf(log, "converted the argument --%s to the environment variable %s\n", name, envVarName)
	}
	container.Args = args
	return nil
}

func parseArg(flags *flag.FlagSet, arg string) (string, string, error) {
	if !strings.HasPrefix(arg, "--") {
		return "", "", fmt.Errorf("cannot convert the argument %q, only --name and --name=value are supported", arg)
	}
	name, value, hasValue := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
	f := flags.Lookup(name)
	if f == nil {
		return "", "", fmt.Errorf("the argument %s is not a command-line flag of the operator manager", arg)
	}
	if !hasValue {
		if boolFlag, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !boolFlag.IsBoolFlag() {
			return "", "", fmt.Errorf("the argument %s has no value", arg)
		}
		value = "true"
	}
	if err := flags.Set(name, value); err != nil {
		return "", "", fmt.Errorf("the argument %s has an invalid value: %w", arg, err)
	}
	return name, value, nil
}

// disableAgent0Connector turns off the kubectl connector, which is rendered with enabled=true so that the bundle
// carries its RBAC rules. It is switched on via the Subscription.
func disableAgent0Connector(container *corev1.Container, log io.Writer) error {
	if err := setEnvVar(container, agent0ConnectorEnabledEnvVarName, "false"); err != nil {
		return fmt.Errorf("%w, render the chart with operator.kubectlConnector.enabled=true", err)
	}
	container.Env = slices.DeleteFunc(container.Env, func(envVar corev1.EnvVar) bool {
		return slices.Contains(agent0ConnectorSettingEnvVarNames, envVar.Name)
	})
	fmt.Fprintf(log, "set %s to false and removed the kubectl connector settings\n", agent0ConnectorEnabledEnvVarName)
	return nil
}

// disableEbpfProfiler turns off the eBPF profiler, which is rendered with enabled=true so that the bundle carries the
// images of the profiler and the debuginfo proxy. It is switched on via the Subscription.
func disableEbpfProfiler(container *corev1.Container, log io.Writer) error {
	for _, name := range ebpfProfilerImageEnvVarNames {
		if findEnvVar(container.Env, name) == nil {
			return fmt.Errorf(
				"the environment variable %s is missing, render the chart with operator.ebpfProfilerEnabled=true", name)
		}
	}
	if err := setEnvVar(container, ebpfProfilerEnabledEnvVarName, "false"); err != nil {
		return err
	}
	fmt.Fprintf(log, "set %s to false and kept the images of the eBPF profiler\n", ebpfProfilerEnabledEnvVarName)
	return nil
}

// removeCollectorOwnerClusterRole removes the name of the cluster role that owns the cluster roles and cluster role
// bindings of the collectors in Helm installations. Under OLM, the operator configuration resource owns them.
func removeCollectorOwnerClusterRole(container *corev1.Container, log io.Writer) error {
	if findEnvVar(container.Env, collectorOwnerClusterRoleEnvVarName) == nil {
		return fmt.Errorf("the environment variable %s is missing", collectorOwnerClusterRoleEnvVarName)
	}
	container.Env = slices.DeleteFunc(container.Env, func(envVar corev1.EnvVar) bool {
		return envVar.Name == collectorOwnerClusterRoleEnvVarName
	})
	fmt.Fprintf(log, "removed %s, the cluster role it names only exists in Helm installations\n",
		collectorOwnerClusterRoleEnvVarName)
	return nil
}

// removeWebhookCertificateVolume removes the volume the chart mounts at the path where OLM mounts the webhook serving
// certificate.
func removeWebhookCertificateVolume(podSpec *corev1.PodSpec, container *corev1.Container, log io.Writer) error {
	var removed []string
	container.VolumeMounts = slices.DeleteFunc(container.VolumeMounts, func(mount corev1.VolumeMount) bool {
		if mount.MountPath == webhookServingCertsPath {
			removed = append(removed, mount.Name)
			return true
		}
		return false
	})
	if len(removed) == 0 {
		return fmt.Errorf("no volume is mounted at %s", webhookServingCertsPath)
	}
	for _, c := range slices.Concat(podSpec.InitContainers, podSpec.Containers) {
		for _, mount := range c.VolumeMounts {
			if slices.Contains(removed, mount.Name) {
				return fmt.Errorf("the container %s also mounts the volume %s", c.Name, mount.Name)
			}
		}
	}
	podSpec.Volumes = slices.DeleteFunc(podSpec.Volumes, func(volume corev1.Volume) bool {
		return slices.Contains(removed, volume.Name)
	})
	fmt.Fprintf(log, "removed the volume %s, OLM mounts the webhook certificate at %s\n",
		strings.Join(removed, ", "), webhookServingCertsPath)
	return nil
}

// addExternalServiceAccountEnvVar makes the operator run the workload with the service account that OLM creates from
// the CSV, see externalServiceAccountDocuments.
func addExternalServiceAccountEnvVar(container *corev1.Container, account externalServiceAccount, log io.Writer) error {
	if startup.NewOperatorManagerFlagSet().Lookup(account.flag) == nil {
		return fmt.Errorf("--%s is not a command-line flag of the operator manager", account.flag)
	}
	name := startup.EnvVarNameForFlag(account.flag)
	if findEnvVar(container.Env, name) != nil {
		return fmt.Errorf("the environment variable %s is already set", name)
	}
	container.Env = append(container.Env, corev1.EnvVar{Name: name, Value: account.name})
	fmt.Fprintf(log, "set %s to %s\n", name, account.name)
	return nil
}

// addRelatedImageEnvVars adds a RELATED_IMAGE_* variable for every DASH0_*_IMAGE variable. operator-sdk derives
// spec.relatedImages of the CSV from these variables and discards the relatedImages of the CSV base.
func addRelatedImageEnvVars(container *corev1.Container, log io.Writer) error {
	var relatedImages []corev1.EnvVar
	for _, envVar := range container.Env {
		match := imageEnvVarNamePattern.FindStringSubmatch(envVar.Name)
		if match == nil {
			continue
		}
		if envVar.Value == "" {
			return fmt.Errorf("the environment variable %s has no literal value, which a related image needs", envVar.Name)
		}
		name := relatedImageEnvVarPrefix + match[1]
		if findEnvVar(container.Env, name) != nil {
			return fmt.Errorf("the environment variable %s is already set", name)
		}
		relatedImages = append(relatedImages, corev1.EnvVar{Name: name, Value: envVar.Value})
		fmt.Fprintf(log, "added %s for %s\n", name, envVar.Name)
	}
	container.Env = append(container.Env, relatedImages...)
	return nil
}

func setEnvVar(container *corev1.Container, name string, value string) error {
	envVar := findEnvVar(container.Env, name)
	if envVar == nil {
		return fmt.Errorf("the environment variable %s is missing", name)
	}
	envVar.Value = value
	envVar.ValueFrom = nil
	return nil
}

func findEnvVar(env []corev1.EnvVar, name string) *corev1.EnvVar {
	for i := range env {
		if env[i].Name == name {
			return &env[i]
		}
	}
	return nil
}
