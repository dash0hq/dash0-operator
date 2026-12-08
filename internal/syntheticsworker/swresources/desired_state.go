// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package swresources

import (
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/resources"
)

const (
	syntheticsWorker           = "dash0-synthetics-worker"
	syntheticsWorkerNameSuffix = "synthetics-worker"

	containerName = "synthetics-worker"

	// authTokenEnvVarName is the environment variable through which the synthetics-worker workload receives the
	// Dash0 authorization token (either a literal token value or resolved from a Kubernetes secret reference). It is
	// never read directly by the synthetics-worker binary; headersEnvVarName references it via a Kubernetes
	// "$(VAR_NAME)" substitution, since Kubernetes cannot template a secret's value into a larger string via
	// valueFrom.
	authTokenEnvVarName = "DASH0_SYNTHETICS_WORKER_AUTH_TOKEN"

	// headersEnvVarName carries the comma-separated headers the synthetics-worker attaches to its outbound stream to
	// the Dash0 backend, which must include an "authorization=Bearer <token>" entry.
	headersEnvVarName = "SYNTHETICS_HEADERS"

	// probePort is the fixed port the synthetics-worker serves its gRPC health checks on, see
	// components/synthetics-worker/internal/health/health.go in the main Dash0 repository.
	probePort = 8011

	livenessServiceName  = "liveness"
	readinessServiceName = "readiness"

	appKubernetesIoNameValue      = syntheticsWorker
	appKubernetesIoInstanceValue  = "dash0-operator"
	appKubernetesIoManagedByValue = "dash0-operator"
	gkeAutopilotAllowlistKey      = "cloud.google.com/matching-allowlist"
	gkeAutopilotAllowlistValue    = "dash0-synthetics-worker-v1.0.5"

	// locationIDLabel identifies which synthetics-worker instance (that is, which Dash0 private location) a
	// Deployment/ServiceAccount belongs to. It is part of matchLabels() so that each instance's Deployment gets its
	// own, non-overlapping pod selector.
	locationIDLabel = "synthetics-worker.dash0.com/location-id"

	defaultReplicas int32 = 1

	// defaultUser must stay outside the uids the synthetics-worker image runs the browser (1002) and the browser slots
	// (20000-20063) as; the worker refuses to start browser checks otherwise.
	defaultUser  int64 = 65532
	defaultGroup int64 = 65532

	// The worker reads every environment variable also with the DASH0_ prefix, which GKE Autopilot's workload
	// allowlist admits; new variables are only set under that name.
	taskKindsEnvVarName    = "DASH0_SYNTHETICS_TASKKINDS"
	browserSlotsEnvVarName = "DASH0_SYNTHETICS_BROWSERSLOTS"
	taskKindsWithBrowser   = "http,browser"

	tmpVolumeName = "tmp"
	tmpMountPath  = "/tmp"
	shmVolumeName = "dshm"
	shmMountPath  = "/dev/shm"

	// openShiftRequiredSccAnnotation pins the SecurityContextConstraints a pod is admitted with (OpenShift 4.14 and
	// later), so that admission cannot pick a different SCC the service account may also use.
	openShiftRequiredSccAnnotation = "openshift.io/required-scc"
	// browserChecksSccNameSuffix must match the name of the SCC in
	// helm-chart/dash0-operator/templates/operator/openshift-synthetics-worker-scc.yaml.
	browserChecksSccNameSuffix = "synthetics-worker"
)

// browserCheckCapabilities let the worker run the browser and every browser slot as a Linux user of its own, and kill
// the processes of a slot user. The image grants them to the worker binary as file capabilities, which only take
// effect when they are also in the container's bounding set.
var browserCheckCapabilities = []corev1.Capability{"SETUID", "SETGID", "KILL"}

// Both volumes are memory-backed: only a tmpfs root has the sticky bit (mode 1777), a disk-backed emptyDir is 0777
// and would let one slot user rename or replace another slot's files. Their contents count against the memory
// limit. /tmp also holds the browser runs directory (the image default /tmp/synthetics-runs).
var (
	tmpSizeLimit = resource.MustParse("768Mi")
	// Chromium crashes with the 64 MB /dev/shm a container gets by default.
	shmSizeLimit = resource.MustParse("1Gi")
)

// Default resources of a browser instance that sets none, per pod: a base for the worker and the browser host, plus
// one share per browser slot, plus the memory-backed volumes when they are full. The worker's README (section Sizing)
// measured 0.1 core and 200 MiB per worker and up to 1.5 cores and 300 MiB per browser slot.
var (
	browserBaseCPU    = resource.MustParse("100m")
	browserSlotCPU    = resource.MustParse("1500m")
	browserBaseMemory = resource.MustParse("200Mi")
	browserSlotMemory = resource.MustParse("300Mi")
)

// This type just exists to ensure all created objects go through addCommonMetadata.
type clientObject struct {
	object client.Object
}

// selfMonitoringInput carries everything the self-monitoring of the synthetics-worker workload is derived from. In
// contrast to util.SyntheticsWorkerConfig, which is fixed when the operator manager starts, it comes from the
// Dash0OperatorConfiguration resource and is therefore read again for every reconciliation.
type selfMonitoringInput struct {
	configuration selfmonitoringapiaccess.SelfMonitoringConfiguration
	clusterName   string
}

// assembleServiceAccount assembles the one ServiceAccount every synthetics-worker instance runs with. It has a fixed
// name, so that the Helm chart can grant it the SecurityContextConstraints for browser checks on OpenShift. The worker
// needs no Kubernetes API permissions, so sharing it between instances does not widen what an instance may do.
func assembleServiceAccount(c *util.SyntheticsWorkerConfig) clientObject {
	return addCommonMetadata(&corev1.ServiceAccount{
		TypeMeta: metav1.TypeMeta{
			APIVersion: util.K8sApiVersionCoreV1,
			Kind:       "ServiceAccount",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServiceAccountName(c.NamePrefix),
			Namespace: c.OperatorNamespace,
			Labels:    featureLabels(),
		},
	})
}

func assembleDeployment(
	c *util.SyntheticsWorkerConfig,
	spec dash0v1alpha1.SyntheticsWorkerInstance,
	authTokenEnvVar *corev1.EnvVar,
	selfMonitoring selfMonitoringInput,
) (*appsv1.Deployment, error) {
	deploymentName := DeploymentName(c.NamePrefix, spec.LocationID)
	runsBrowserChecks := c.BrowserChecksEnabled && spec.RunsBrowserChecks()

	replicas := ptr.Deref(spec.Replicas, defaultReplicas)

	logLevel := "info"
	if c.DevelopmentMode {
		logLevel = "debug"
	}

	container := corev1.Container{
		Name:  containerName,
		Image: c.Images.SyntheticsWorkerImage,
		Env: []corev1.EnvVar{
			{
				Name:  "SYNTHETICS_ADDRESS",
				Value: c.ServerAddress,
			},
			{
				Name:  "SYNTHETICS_LOCATIONID",
				Value: spec.LocationID,
			},
			{
				// Fixed; matches the port the health probes below target.
				Name:  "LISTENADDRESS",
				Value: fmt.Sprintf(":%d", probePort),
			},
			{
				Name:  "LOGLEVEL",
				Value: logLevel,
			},
		},
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: ptr.To(false),
			ReadOnlyRootFilesystem:   ptr.To(true),
			RunAsNonRoot:             ptr.To(true),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		},
		LivenessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{
				GRPC: &corev1.GRPCAction{
					Port:    probePort,
					Service: ptr.To(livenessServiceName),
				},
			},
		},
		ReadinessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{
				GRPC: &corev1.GRPCAction{
					Port:    probePort,
					Service: ptr.To(readinessServiceName),
				},
			},
		},
	}

	if spec.Resources != nil {
		container.Resources = *spec.Resources
	} else if runsBrowserChecks {
		container.Resources = defaultBrowserResources(spec.BrowserSlots())
	}

	if authTokenEnvVar != nil {
		// A missing authorization token is tolerated here so the desired state can still be assembled for
		// DeleteResources (where the token is irrelevant). Kubernetes expands "$(VAR_NAME)" references in a
		// container's env "value" field against previously-defined env vars in the same list (including ones sourced
		// via valueFrom), which is how a secret-backed token ends up in SYNTHETICS_HEADERS without the operator ever
		// reading the secret itself; authTokenEnvVar must therefore be appended before SYNTHETICS_HEADERS.
		container.Env = append(container.Env, *authTokenEnvVar)
		container.Env = append(container.Env, corev1.EnvVar{
			Name:  headersEnvVarName,
			Value: fmt.Sprintf("authorization=Bearer $(%s)", authTokenEnvVarName),
		})
	}

	if c.Insecure {
		container.Env = append(container.Env, corev1.EnvVar{
			Name:  "SYNTHETICS_INSECURE",
			Value: "true",
		})
	}

	if c.Images.SyntheticsWorkerImagePullPolicy != "" {
		container.ImagePullPolicy = c.Images.SyntheticsWorkerImagePullPolicy
	}

	var volumes []corev1.Volume
	if runsBrowserChecks {
		volumes = enableBrowserChecks(&container, spec.BrowserSlots())
	}

	podSpec := corev1.PodSpec{
		ServiceAccountName:           ServiceAccountName(c.NamePrefix),
		AutomountServiceAccountToken: ptr.To(false),
		Containers: []corev1.Container{
			container,
		},
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot: ptr.To(true),
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
			RunAsUser:  util.RunAsID(c.IsOpenShift, defaultUser),
			RunAsGroup: ptr.To(defaultGroup),
		},
		Tolerations: spec.Tolerations,
		Volumes:     volumes,
	}

	if spec.NodeAffinity != nil {
		podSpec.Affinity = &corev1.Affinity{
			NodeAffinity: spec.NodeAffinity,
		}
	}

	if priorityClassName := strings.TrimSpace(c.PriorityClassName); priorityClassName != "" {
		podSpec.PriorityClassName = priorityClassName
	}

	templateLabels := labels(spec.LocationID)
	if c.IsGkeAutopilot {
		templateLabels[gkeAutopilotAllowlistKey] = gkeAutopilotAllowlistValue
	}
	var templateAnnotations map[string]string
	if runsBrowserChecks && c.IsOpenShift {
		templateAnnotations = map[string]string{
			openShiftRequiredSccAnnotation: BrowserChecksSccName(c.NamePrefix),
		}
	}

	deployment := &appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "apps/v1",
			Kind:       "Deployment",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      deploymentName,
			Namespace: c.OperatorNamespace,
			Labels:    labels(spec.LocationID),
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To(replicas),
			Selector: &metav1.LabelSelector{
				MatchLabels: matchLabels(spec.LocationID),
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      templateLabels,
					Annotations: templateAnnotations,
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

// enableBrowserChecks adds what browser checks need to the worker container, and returns the volumes the pod must
// provide for it.
func enableBrowserChecks(container *corev1.Container, slots int32) []corev1.Volume {
	container.SecurityContext.Capabilities.Add = browserCheckCapabilities
	container.Env = append(container.Env,
		corev1.EnvVar{Name: taskKindsEnvVarName, Value: taskKindsWithBrowser},
		corev1.EnvVar{Name: browserSlotsEnvVarName, Value: fmt.Sprintf("%d", slots)},
	)
	container.VolumeMounts = append(container.VolumeMounts,
		corev1.VolumeMount{Name: tmpVolumeName, MountPath: tmpMountPath},
		corev1.VolumeMount{Name: shmVolumeName, MountPath: shmMountPath},
	)
	return []corev1.Volume{
		memoryBackedVolume(tmpVolumeName, tmpSizeLimit),
		memoryBackedVolume(shmVolumeName, shmSizeLimit),
	}
}

func memoryBackedVolume(name string, sizeLimit resource.Quantity) corev1.Volume {
	return corev1.Volume{
		Name: name,
		VolumeSource: corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{
				Medium:    corev1.StorageMediumMemory,
				SizeLimit: ptr.To(sizeLimit),
			},
		},
	}
}

// defaultBrowserResources sizes a browser instance that sets no resources itself. Memory request and limit are
// equal, so that a pod is not killed for memory it was scheduled without. CPU has no limit, since a throttled browser
// slows down every check of the pod.
func defaultBrowserResources(slots int32) corev1.ResourceRequirements {
	cpu := browserBaseCPU.DeepCopy()
	memory := browserBaseMemory.DeepCopy()
	for range slots {
		cpu.Add(browserSlotCPU)
		memory.Add(browserSlotMemory)
	}
	memory.Add(tmpSizeLimit)
	memory.Add(shmSizeLimit)
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: cpu, corev1.ResourceMemory: memory},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: memory},
	}
}

// ---utils---

// ServiceAccountName returns the name of the ServiceAccount all synthetics-worker instances share, which is
// "<namePrefix>-synthetics-worker-sa".
func ServiceAccountName(namePrefix string) string {
	return resources.RenderName(namePrefix, syntheticsWorkerNameSuffix, "sa")
}

// BrowserChecksSccName returns the name of the SecurityContextConstraints that the Helm chart creates on OpenShift for
// synthetics-worker instances with browser checks.
func BrowserChecksSccName(namePrefix string) string {
	return resources.RenderName(namePrefix, browserChecksSccNameSuffix)
}

// DeploymentName returns the name of a synthetics-worker instance's deployment, which is
// "<namePrefix>-synthetics-worker-<locationID>".
func DeploymentName(namePrefix string, locationID string) string {
	return resources.RenderName(namePrefix, syntheticsWorkerNameSuffix, locationID)
}

func addCommonMetadata(object client.Object) clientObject {
	// For clusters managed by ArgoCD, we need to prevent ArgoCD to sync or prune resources that have no owner
	// reference. See the identical comment in a0cresources.addCommonMetadata for the full rationale.
	if object.GetAnnotations() == nil {
		object.SetAnnotations(map[string]string{})
	}
	object.GetAnnotations()["argocd.argoproj.io/sync-options"] = "Prune=false"
	object.GetAnnotations()["argocd.argoproj.io/compare-options"] = "IgnoreExtraneous"
	return clientObject{
		object: object,
	}
}

// featureLabels are the labels of every synthetics-worker resource; FeatureLabelSelector selects them.
func featureLabels() map[string]string {
	return map[string]string{
		util.AppKubernetesIoNameLabel:      appKubernetesIoNameValue,
		util.AppKubernetesIoInstanceLabel:  appKubernetesIoInstanceValue,
		util.AppKubernetesIoManagedByLabel: appKubernetesIoManagedByValue,
	}
}

func labels(locationID string) map[string]string {
	l := featureLabels()
	l[locationIDLabel] = locationID
	return l
}

// matchLabels returns the subset of labels() that identifies one instance's synthetics-worker pods, for use in a
// selector. Selector labels must never change for an existing deployment, so this deliberately excludes
// AppKubernetesIoManagedByLabel even though it is currently also constant.
func matchLabels(locationID string) map[string]string {
	l := labels(locationID)
	delete(l, util.AppKubernetesIoManagedByLabel)
	return l
}

// FeatureLabelSelector selects every ServiceAccount/Deployment belonging to any synthetics-worker instance,
// regardless of which private location it runs. Used to watch for and clean up resources without needing to know the
// current set of instance names.
func FeatureLabelSelector() map[string]string {
	return map[string]string{
		util.AppKubernetesIoNameLabel: appKubernetesIoNameValue,
	}
}

// IsSyntheticsWorkerResource reports whether the given object is one of the resources the synthetics-worker feature
// manages.
func IsSyntheticsWorkerResource(object client.Object) bool {
	return object.GetLabels()[util.AppKubernetesIoNameLabel] == appKubernetesIoNameValue
}
