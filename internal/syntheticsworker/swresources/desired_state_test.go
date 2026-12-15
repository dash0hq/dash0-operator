// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package swresources

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/selfmonitoringapiaccess"
	"github.com/dash0hq/dash0-operator/internal/util"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

const (
	testOperatorNamespace = "dash0-system"
	testNamePrefix        = "dash0-operator-test"
	testImage             = "ghcr.io/dash0hq/dash0-synthetics-worker:1.2.3"
)

var (
	testAuthTokenEnvVar = &corev1.EnvVar{
		Name:  authTokenEnvVarName,
		Value: "dummy-token",
	}

	testSpec = dash0v1alpha1.SyntheticsWorkerInstance{
		LocationID: "test-location",
	}
)

func testConfig() *util.SyntheticsWorkerConfig {
	return &util.SyntheticsWorkerConfig{
		OperatorNamespace: testOperatorNamespace,
		NamePrefix:        testNamePrefix,
		ServerAddress:     SyntheticsWorkerServerAddress,
		Images: util.Images{
			SyntheticsWorkerImage:           testImage,
			SyntheticsWorkerImagePullPolicy: corev1.PullAlways,
		},
	}
}

var _ = Describe("The desired state of the synthetics-worker resources", func() {
	It("renders exactly the expected set of resources with the expected names", func() {
		desiredState := assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar)

		Expect(getServiceAccount(desiredState).Name).To(Equal(testNamePrefix + "-synthetics-worker-sa"))
		Expect(getDeployment(desiredState).Name).To(Equal(testNamePrefix + "-synthetics-worker-test-location"))
	})

	It("uses one service account for all instances, without a location ID label", func() {
		other := testSpec
		other.LocationID = "other-location"
		first := assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar)
		second := assembleDesiredStateOrFail(testConfig(), other, testAuthTokenEnvVar)

		Expect(getDeployment(first).Spec.Template.Spec.ServiceAccountName).To(
			Equal(getDeployment(second).Spec.Template.Spec.ServiceAccountName))
		Expect(getServiceAccount(first).Labels).ToNot(HaveKey(locationIDLabel))
		Expect(getServiceAccount(first).Labels).To(HaveKeyWithValue(util.AppKubernetesIoNameLabel, syntheticsWorker))
	})

	It("deploys the resources into the operator namespace", func() {
		desiredState := assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar)

		Expect(getServiceAccount(desiredState).Namespace).To(Equal(testOperatorNamespace))
		Expect(getDeployment(desiredState).Namespace).To(Equal(testOperatorNamespace))
	})

	It("excludes the managed-by label from the deployment's selector, since selector labels must never change", func() {
		deployment := getDeployment(assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar))
		Expect(deployment.Spec.Selector.MatchLabels).ToNot(HaveKey(util.AppKubernetesIoManagedByLabel))
		Expect(deployment.Spec.Template.Labels).To(HaveKey(util.AppKubernetesIoManagedByLabel))
	})

	DescribeTable(
		"adds the GKE Autopilot allowlist match label to the pod template on GKE Autopilot, but never to the selector",
		func(isGkeAutopilot bool) {
			config := testConfig()
			config.IsGkeAutopilot = isGkeAutopilot
			deployment := getDeployment(assembleDesiredStateOrFail(config, testSpec, testAuthTokenEnvVar))
			if isGkeAutopilot {
				Expect(deployment.Spec.Template.Labels).To(
					HaveKeyWithValue("cloud.google.com/matching-allowlist", "dash0-synthetics-worker-v1.0.5"))
			} else {
				Expect(deployment.Spec.Template.Labels).ToNot(HaveKey("cloud.google.com/matching-allowlist"))
			}
			Expect(deployment.Spec.Selector.MatchLabels).ToNot(HaveKey("cloud.google.com/matching-allowlist"))
		},
		Entry("on GKE Autopilot", true),
		Entry("not on GKE Autopilot", false),
	)

	Describe("the deployment", func() {
		It("passes the configured priority class name through to the pod spec", func() {
			config := testConfig()
			config.PriorityClassName = "test-priority-class"
			podSpec := getDeployment(
				assembleDesiredStateOrFail(config, testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec
			Expect(podSpec.PriorityClassName).To(Equal("test-priority-class"))
		})

		It("leaves the pod spec's priority class name unset when not configured", func() {
			podSpec := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec
			Expect(podSpec.PriorityClassName).To(BeEmpty())
		})

		It("uses the configured image, pull policy, and service account", func() {
			desiredState := assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar)
			deployment := getDeployment(desiredState)

			Expect(*deployment.Spec.Replicas).To(Equal(int32(1)))
			Expect(deployment.Spec.Template.Spec.ServiceAccountName).To(Equal(getServiceAccount(desiredState).Name))
			Expect(deployment.Spec.Template.Spec.Containers).To(HaveLen(1))
			container := deployment.Spec.Template.Spec.Containers[0]
			Expect(container.Image).To(Equal(testImage))
			Expect(container.ImagePullPolicy).To(Equal(corev1.PullAlways))
		})

		It("uses the configured number of replicas", func() {
			spec := testSpec
			spec.Replicas = ptr.To(int32(3))
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), spec, testAuthTokenEnvVar),
			)
			Expect(*container.Spec.Replicas).To(Equal(int32(3)))
		})

		It("passes the server address as the SYNTHETICS_ADDRESS environment variable", func() {
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: "SYNTHETICS_ADDRESS", Value: SyntheticsWorkerServerAddress}))
		})

		It("passes the private location ID as the SYNTHETICS_LOCATIONID environment variable", func() {
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: "SYNTHETICS_LOCATIONID", Value: "test-location"}))
		})

		It("sets LISTENADDRESS to the fixed probe port", func() {
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]
			Expect(container.Env).To(ContainElement(corev1.EnvVar{Name: "LISTENADDRESS", Value: ":8011"}))
		})

		It("sets LOGLEVEL to info when development mode is disabled", func() {
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]
			Expect(container.Env).To(ContainElement(corev1.EnvVar{Name: "LOGLEVEL", Value: "info"}))
		})

		It("sets LOGLEVEL to debug when development mode is enabled", func() {
			config := testConfig()
			config.DevelopmentMode = true
			container := getDeployment(
				assembleDesiredStateOrFail(config, testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]
			Expect(container.Env).To(ContainElement(corev1.EnvVar{Name: "LOGLEVEL", Value: "debug"}))
		})

		It("does not set SYNTHETICS_INSECURE by default", func() {
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]
			for _, envVar := range container.Env {
				Expect(envVar.Name).ToNot(Equal("SYNTHETICS_INSECURE"))
			}
		})

		It("sets SYNTHETICS_INSECURE when TLS is disabled", func() {
			config := testConfig()
			config.Insecure = true
			container := getDeployment(
				assembleDesiredStateOrFail(config, testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]
			Expect(container.Env).To(ContainElement(corev1.EnvVar{Name: "SYNTHETICS_INSECURE", Value: "true"}))
		})

		It("builds SYNTHETICS_HEADERS from the auth token env var, referencing it via $(VAR_NAME)", func() {
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]
			Expect(container.Env).To(ContainElement(*testAuthTokenEnvVar))
			Expect(container.Env).To(ContainElement(
				corev1.EnvVar{Name: headersEnvVarName, Value: "authorization=Bearer $(DASH0_SYNTHETICS_WORKER_AUTH_TOKEN)"}))

			// The auth token env var must be defined before SYNTHETICS_HEADERS references it, otherwise Kubernetes
			// cannot expand the "$(VAR_NAME)" reference.
			tokenIdx := indexOfEnvVar(container.Env, authTokenEnvVarName)
			headersIdx := indexOfEnvVar(container.Env, headersEnvVarName)
			Expect(tokenIdx).To(BeNumerically(">=", 0))
			Expect(headersIdx).To(BeNumerically(">", tokenIdx))
		})

		It("does not set DASH0_SYNTHETICS_WORKER_AUTH_TOKEN or SYNTHETICS_HEADERS when no authorization is configured", func() {
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, nil),
			).Spec.Template.Spec.Containers[0]
			for _, envVar := range container.Env {
				Expect(envVar.Name).ToNot(Equal(authTokenEnvVarName))
				Expect(envVar.Name).ToNot(Equal(headersEnvVarName))
			}
		})

		It("renders the gRPC liveness and readiness probes on the fixed probe port", func() {
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]

			Expect(container.LivenessProbe).ToNot(BeNil())
			Expect(container.LivenessProbe.GRPC).ToNot(BeNil())
			Expect(container.LivenessProbe.GRPC.Port).To(Equal(int32(8011)))
			Expect(*container.LivenessProbe.GRPC.Service).To(Equal("liveness"))

			Expect(container.ReadinessProbe).ToNot(BeNil())
			Expect(container.ReadinessProbe.GRPC).ToNot(BeNil())
			Expect(container.ReadinessProbe.GRPC.Port).To(Equal(int32(8011)))
			Expect(*container.ReadinessProbe.GRPC.Service).To(Equal("readiness"))
		})

		It("applies the resource requirements from the CRD resource, if set", func() {
			spec := testSpec
			spec.Resources = &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("32Mi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("256Mi"),
				},
			}
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), spec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]

			Expect(container.Resources.Requests.Memory().String()).To(Equal("32Mi"))
			Expect(container.Resources.Limits.Cpu().String()).To(Equal("500m"))
			Expect(container.Resources.Limits.Memory().String()).To(Equal("256Mi"))
		})

		It("leaves the container resources unset when the CRD resource does not configure any", func() {
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]
			Expect(container.Resources).To(Equal(corev1.ResourceRequirements{}))
		})

		It("applies a restrictive container security context", func() {
			container := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.Containers[0]
			sc := container.SecurityContext
			Expect(sc).ToNot(BeNil())
			Expect(*sc.AllowPrivilegeEscalation).To(BeFalse())
			Expect(*sc.ReadOnlyRootFilesystem).To(BeTrue())
			Expect(*sc.RunAsNonRoot).To(BeTrue())
			Expect(sc.Capabilities.Drop).To(ConsistOf(corev1.Capability("ALL")))
			Expect(sc.SeccompProfile.Type).To(Equal(corev1.SeccompProfileTypeRuntimeDefault))
		})

		It("applies a restrictive pod security context", func() {
			podSpec := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec
			sc := podSpec.SecurityContext
			Expect(sc).ToNot(BeNil())
			Expect(*sc.RunAsNonRoot).To(BeTrue())
			Expect(*sc.RunAsUser).To(Equal(int64(65532)))
			Expect(*sc.RunAsGroup).To(Equal(int64(65532)))
			Expect(sc.SeccompProfile.Type).To(Equal(corev1.SeccompProfileTypeRuntimeDefault))
		})

		It("omits the pod-level runAsUser on OpenShift so the SCC can assign an in-range UID, but pins runAsGroup", func() {
			cfg := testConfig()
			cfg.IsOpenShift = true
			sc := getDeployment(
				assembleDesiredStateOrFail(cfg, testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec.SecurityContext
			Expect(sc).ToNot(BeNil())
			Expect(*sc.RunAsNonRoot).To(BeTrue())
			Expect(sc.RunAsUser).To(BeNil())
			Expect(*sc.RunAsGroup).To(Equal(int64(65532)))
		})

		It("does not automount the service account token, since the worker has no RBAC and never calls the API", func() {
			podSpec := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec
			Expect(podSpec.AutomountServiceAccountToken).ToNot(BeNil())
			Expect(*podSpec.AutomountServiceAccountToken).To(BeFalse())
		})

		It("does not mount any volume", func() {
			podSpec := getDeployment(
				assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar),
			).Spec.Template.Spec
			Expect(podSpec.Volumes).To(BeEmpty())
			Expect(podSpec.Containers[0].VolumeMounts).To(BeEmpty())
		})

		It("runs the worker as PID 1, with no init container, sidecar or shared process namespace", func() {
			// An init process or a shared process namespace would expose the container environment, which holds the
			// authorization token, to the browser check scripts via /proc.
			podSpec := getDeployment(
				assembleDesiredStateOrFail(testConfig(), browserSpec(2), testAuthTokenEnvVar, withBrowserChecks),
			).Spec.Template.Spec
			Expect(podSpec.InitContainers).To(BeEmpty())
			Expect(podSpec.Containers).To(HaveLen(1))
			Expect(podSpec.ShareProcessNamespace).To(BeNil())
		})

		Describe("browser checks", func() {
			It("adds exactly the capabilities, environment and volumes browser checks need", func() {
				podSpec := getDeployment(
					assembleDesiredStateOrFail(testConfig(), browserSpec(3), testAuthTokenEnvVar, withBrowserChecks),
				).Spec.Template.Spec
				container := podSpec.Containers[0]

				sc := container.SecurityContext
				Expect(sc.Capabilities.Drop).To(ConsistOf(corev1.Capability("ALL")))
				Expect(sc.Capabilities.Add).To(ConsistOf(
					corev1.Capability("SETUID"), corev1.Capability("SETGID"), corev1.Capability("KILL")))
				Expect(*sc.AllowPrivilegeEscalation).To(BeFalse())
				Expect(*sc.ReadOnlyRootFilesystem).To(BeTrue())

				Expect(container.Env).To(ContainElements(
					corev1.EnvVar{Name: "DASH0_SYNTHETICS_TASKKINDS", Value: "http,browser"},
					corev1.EnvVar{Name: "DASH0_SYNTHETICS_BROWSERSLOTS", Value: "3"},
				))
				Expect(container.VolumeMounts).To(ConsistOf(
					corev1.VolumeMount{Name: "tmp", MountPath: "/tmp"},
					corev1.VolumeMount{Name: "dshm", MountPath: "/dev/shm"},
				))
				Expect(podSpec.Volumes).To(ConsistOf(
					memoryVolume("tmp", "768Mi"),
					memoryVolume("dshm", "1Gi"),
				))
			})

			It("runs the worker as a user outside the uids of the browser (1002) and the browser slots (20000-20063)", func() {
				sc := getDeployment(
					assembleDesiredStateOrFail(testConfig(), browserSpec(64), testAuthTokenEnvVar, withBrowserChecks),
				).Spec.Template.Spec.SecurityContext
				Expect(*sc.RunAsUser).ToNot(Equal(int64(1002)))
				Expect(*sc.RunAsUser).To(Or(BeNumerically("<", 20000), BeNumerically(">", 20063)))
			})

			It("uses the default of 2 slots when the instance sets none", func() {
				spec := testSpec
				spec.BrowserChecks = &dash0v1alpha1.SyntheticsWorkerBrowserChecks{Enabled: ptr.To(true)}
				container := getDeployment(
					assembleDesiredStateOrFail(testConfig(), spec, testAuthTokenEnvVar, withBrowserChecks),
				).Spec.Template.Spec.Containers[0]
				Expect(container.Env).To(ContainElement(corev1.EnvVar{Name: "DASH0_SYNTHETICS_BROWSERSLOTS", Value: "2"}))
			})

			DescribeTable("derives the resources from the number of slots when the instance sets none",
				func(slots int32, cpu string, memory string) {
					resources := getDeployment(
						assembleDesiredStateOrFail(testConfig(), browserSpec(slots), testAuthTokenEnvVar, withBrowserChecks),
					).Spec.Template.Spec.Containers[0].Resources
					Expect(resources.Requests.Cpu().Equal(resource.MustParse(cpu))).To(BeTrue(),
						"cpu request %s", resources.Requests.Cpu())
					Expect(resources.Requests.Memory().Equal(resource.MustParse(memory))).To(BeTrue(),
						"memory request %s", resources.Requests.Memory())
					Expect(resources.Limits.Memory().Equal(resource.MustParse(memory))).To(BeTrue(),
						"memory limit %s", resources.Limits.Memory())
					Expect(resources.Limits).ToNot(HaveKey(corev1.ResourceCPU))
				},
				Entry("1 slot", int32(1), "1600m", "2292Mi"),
				Entry("2 slots", int32(2), "3100m", "2592Mi"),
				Entry("4 slots", int32(4), "6100m", "3192Mi"),
			)

			DescribeTable("merges the resources of the instance into the defaults per resource name",
				func(requests corev1.ResourceList, limits corev1.ResourceList, expected corev1.ResourceRequirements) {
					spec := browserSpec(2)
					spec.Resources = &corev1.ResourceRequirements{Requests: requests, Limits: limits}
					resources := getDeployment(
						assembleDesiredStateOrFail(testConfig(), spec, testAuthTokenEnvVar, withBrowserChecks),
					).Spec.Template.Spec.Containers[0].Resources
					Expect(resources.Requests).To(HaveLen(len(expected.Requests)))
					for name, quantity := range expected.Requests {
						Expect(resources.Requests[name].Equal(quantity)).To(BeTrue(), "request %s", name)
					}
					Expect(resources.Limits).To(HaveLen(len(expected.Limits)))
					for name, quantity := range expected.Limits {
						Expect(resources.Limits[name].Equal(quantity)).To(BeTrue(), "limit %s", name)
					}
				},
				Entry("a CPU request keeps the memory defaults",
					corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")}, nil,
					corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("2"),
							corev1.ResourceMemory: resource.MustParse("2592Mi"),
						},
						Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2592Mi")},
					}),
				Entry("a memory limit below the default request lowers the request to it",
					nil, corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")},
					corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("3100m"),
							corev1.ResourceMemory: resource.MustParse("2Gi"),
						},
						Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")},
					}),
				Entry("a memory request above the default limit raises the limit to it",
					corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi")}, nil,
					corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("3100m"),
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
						Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi")},
					}),
				Entry("-1 removes a default",
					nil, corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("-1")},
					corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("3100m"),
							corev1.ResourceMemory: resource.MustParse("2592Mi"),
						},
					}),
			)

			It("deploys an HTTP-only worker when browser checks are not enabled via Helm", func() {
				withoutHelm := getDeployment(
					assembleDesiredStateOrFail(testConfig(), browserSpec(2), testAuthTokenEnvVar),
				)
				httpOnly := getDeployment(assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar))
				Expect(withoutHelm.Spec.Template).To(Equal(httpOnly.Spec.Template))
			})

			It("leaves an instance without browser checks unchanged when browser checks are enabled via Helm", func() {
				withHelm := getDeployment(
					assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar, withBrowserChecks),
				)
				httpOnly := getDeployment(assembleDesiredStateOrFail(testConfig(), testSpec, testAuthTokenEnvVar))
				Expect(withHelm).To(Equal(httpOnly))
			})

			It("pins the browser checks SCC on OpenShift, and leaves runAsUser to the SCC", func() {
				cfg := testConfig()
				cfg.IsOpenShift = true
				template := getDeployment(
					assembleDesiredStateOrFail(cfg, browserSpec(2), testAuthTokenEnvVar, withBrowserChecks),
				).Spec.Template
				Expect(template.Annotations).To(
					HaveKeyWithValue("openshift.io/required-scc", testNamePrefix+"-synthetics-worker"))
				Expect(template.Spec.SecurityContext.RunAsUser).To(BeNil())
				Expect(template.Spec.Containers[0].SecurityContext.Capabilities.Add).To(HaveLen(3))
			})

			It("does not pin an SCC for an instance without browser checks on OpenShift", func() {
				cfg := testConfig()
				cfg.IsOpenShift = true
				cfg.BrowserChecksEnabled = true
				template := getDeployment(assembleDesiredStateOrFail(cfg, testSpec, testAuthTokenEnvVar)).Spec.Template
				Expect(template.Annotations).ToNot(HaveKey("openshift.io/required-scc"))
			})

			It("does not pin an SCC outside of OpenShift", func() {
				template := getDeployment(
					assembleDesiredStateOrFail(testConfig(), browserSpec(2), testAuthTokenEnvVar, withBrowserChecks),
				).Spec.Template
				Expect(template.Annotations).ToNot(HaveKey("openshift.io/required-scc"))
			})
		})

		Describe("self-monitoring", func() {
			It("sets the OTLP export environment variables when self-monitoring is enabled", func() {
				container := deploymentContainer(selfMonitoringInputWithDash0Export())

				Expect(container.Env).To(ContainElement(corev1.EnvVar{
					Name:  "SELF_MONITORING_AUTH_TOKEN",
					Value: AuthorizationTokenTest,
				}))
				Expect(container.Env).To(ContainElement(corev1.EnvVar{
					Name:  "OTEL_EXPORTER_OTLP_ENDPOINT",
					Value: EndpointDash0WithProtocolTest,
				}))
				Expect(container.Env).To(ContainElement(corev1.EnvVar{Name: "OTEL_EXPORTER_OTLP_PROTOCOL", Value: "grpc"}))
			})

			It("keeps a secret ref for the self-monitoring auth token instead of resolving it into the pod spec", func() {
				container := deploymentContainer(selfMonitoringInputWithDash0SecretRefExport())

				tokenEnvVar := util.GetEnvVar(&container, "SELF_MONITORING_AUTH_TOKEN")
				Expect(tokenEnvVar).ToNot(BeNil())
				Expect(tokenEnvVar.Value).To(BeEmpty())
				Expect(tokenEnvVar.ValueFrom).ToNot(BeNil())
				Expect(tokenEnvVar.ValueFrom.SecretKeyRef).ToNot(BeNil())
				Expect(tokenEnvVar.ValueFrom.SecretKeyRef.Name).To(Equal(SecretRefTest.Name))
				Expect(tokenEnvVar.ValueFrom.SecretKeyRef.Key).To(Equal(SecretRefTest.Key))
			})

			It("does not set the OTLP export environment variables when self-monitoring is disabled", func() {
				container := deploymentContainer(selfMonitoringInput{})

				for _, envVar := range container.Env {
					Expect(envVar.Name).ToNot(HavePrefix("OTEL_"))
					Expect(envVar.Name).ToNot(Equal("SELF_MONITORING_AUTH_TOKEN"))
				}
			})
		})
	})
})

// deploymentContainer assembles the desired state for the given self-monitoring input and returns the
// synthetics-worker container of the deployment.
func deploymentContainer(selfMonitoring selfMonitoringInput) corev1.Container {
	GinkgoHelper()
	config := testConfig()
	config.Images.OperatorImage = OperatorImageTest
	deployment, err := assembleDeployment(config, testSpec, testAuthTokenEnvVar, selfMonitoring)
	Expect(err).ToNot(HaveOccurred())
	containers := deployment.Spec.Template.Spec.Containers
	Expect(containers).To(HaveLen(1))
	return containers[0]
}

func selfMonitoringInputWithDash0Export() selfMonitoringInput {
	return selfMonitoringInput{
		configuration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
			SelfMonitoringEnabled: true,
			Export: dash0common.Export{
				Dash0: &dash0common.Dash0Configuration{
					Endpoint:      EndpointDash0Test,
					Authorization: dash0common.Authorization{Token: &AuthorizationTokenTest},
				},
			},
		},
	}
}

func selfMonitoringInputWithDash0SecretRefExport() selfMonitoringInput {
	return selfMonitoringInput{
		configuration: selfmonitoringapiaccess.SelfMonitoringConfiguration{
			SelfMonitoringEnabled: true,
			Export: dash0common.Export{
				Dash0: &dash0common.Dash0Configuration{
					Endpoint:      EndpointDash0Test,
					Authorization: dash0common.Authorization{SecretRef: &SecretRefTest},
				},
			},
		},
	}
}

// withBrowserChecks enables browser checks via Helm in the config that assembleDesiredStateOrFail uses.
func withBrowserChecks(config *util.SyntheticsWorkerConfig) {
	config.BrowserChecksEnabled = true
}

func browserSpec(slots int32) dash0v1alpha1.SyntheticsWorkerInstance {
	spec := testSpec
	spec.BrowserChecks = &dash0v1alpha1.SyntheticsWorkerBrowserChecks{
		Enabled: ptr.To(true),
		Slots:   ptr.To(slots),
	}
	return spec
}

func memoryVolume(name string, sizeLimit string) corev1.Volume {
	return corev1.Volume{
		Name: name,
		VolumeSource: corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{
				Medium:    corev1.StorageMediumMemory,
				SizeLimit: ptr.To(resource.MustParse(sizeLimit)),
			},
		},
	}
}

func indexOfEnvVar(envVars []corev1.EnvVar, name string) int {
	for i, envVar := range envVars {
		if envVar.Name == name {
			return i
		}
	}
	return -1
}

// assembleDesiredStateOrFail assembles what the resource manager creates for one instance: the shared service account
// and the instance's deployment. Options adjust a copy of config.
func assembleDesiredStateOrFail(
	config *util.SyntheticsWorkerConfig,
	spec dash0v1alpha1.SyntheticsWorkerInstance,
	authTokenEnvVar *corev1.EnvVar,
	options ...func(*util.SyntheticsWorkerConfig),
) []clientObject {
	GinkgoHelper()
	adjusted := *config
	for _, option := range options {
		option(&adjusted)
	}
	deployment, err := assembleDeployment(&adjusted, spec, authTokenEnvVar, selfMonitoringInput{})
	Expect(err).ToNot(HaveOccurred())
	return []clientObject{assembleServiceAccount(&adjusted), addCommonMetadata(deployment)}
}

func findObject[T client.Object](desiredState []clientObject) T {
	GinkgoHelper()
	for _, wrapper := range desiredState {
		if typed, ok := wrapper.object.(T); ok {
			return typed
		}
	}
	Fail("could not find the expected object in the desired state")
	var zero T
	return zero
}

func getServiceAccount(desiredState []clientObject) *corev1.ServiceAccount {
	return findObject[*corev1.ServiceAccount](desiredState)
}

func getDeployment(desiredState []clientObject) *appsv1.Deployment {
	return findObject[*appsv1.Deployment](desiredState)
}
