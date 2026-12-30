# Platform-Specific Notes and Compatibility

This document provides platform-specific guidance, compatibility notes, and workarounds for running the Dash0 operator on various Kubernetes distributions and environments.

## Table of Contents

- [AWS EKS](#notes-on-aws-eks)
- [GKE](#notes-on-gke)
- [GKE Autopilot](#notes-on-gke-autopilot)
  - [Managing the AllowlistSynchronizer Manually](#managing-the-allowlistsynchronizer-manually)
- [OpenShift](#notes-on-openshift)
- [SELinux-Enforcing Clusters](#notes-on-selinux-enforcing-clusters)
- [Azure AKS](#notes-on-azure-aks)
- [Open Policy Agent (OPA Gatekeeper)](#notes-on-the-open-policy-agent)
- [Kyverno Admission Controller](#notes-on-kyverno-admission-controller)
  - [Kyverno Policies and the Collector DaemonSet](#kyverno-policies-and-the-collector-daemonset)
- [GitOps Deployments](#notes-on-gitops)
  - [Long Release Names](#long-release-names)
- [ArgoCD](#notes-on-argocd)
- [Local Development Environments](#local-development-environments)
  - [Apple Silicon](#notes-on-running-the-operator-on-apple-silicon)
  - [Docker Desktop](#notes-on-running-the-operator-on-docker-desktop)
  - [Minikube](#notes-on-running-the-operator-on-minikube)

## Notes on AWS EKS

On EKS, the collectors add the resource attributes `cloud.provider` (`aws`), `cloud.platform` (`aws_eks`) and `cloud.region` to the telemetry they process.
The operator reads the region from the OIDC issuer of the cluster (`https://oidc.eks.<region>.amazonaws.com/id/<id>`) in its own service account token, which needs no AWS permissions.
The collector DaemonSet also adds `cloud.availability_zone` from the `topology.kubernetes.io/zone` label of the node.
The cluster metrics collector does not add it, since cluster metrics and Kubernetes events do not belong to a single node.

To add `cloud.account.id` as well, set `operator.aws.accountId` to the AWS account ID of the cluster:

```yaml
operator:
  aws:
    accountId: "123456789012"
```

The account ID needs to be a quoted string; on the command line, use `--set-string operator.aws.accountId=123456789012` instead of `--set`.
If `operator.aws.accountId` is not set and the service account of the operator manager has an IAM role ([IRSA](https://docs.aws.amazon.com/eks/latest/userguide/iam-roles-for-service-accounts.html)), the operator uses the account ID of that role.

These attributes only fill in what the [resource detection processor](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/processor/resourcedetectionprocessor/README.md#amazon-eks) has not detected.
On nodes where the collector pods can reach [IMDS](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/ec2-instance-metadata.html), the resource detection processor adds the `cloud.*` attributes and the `host.*` attributes of the node.
On nodes with an IMDS hop limit of 1, for example on EKS Auto Mode, the collector pods cannot reach IMDS, since they do not use the host network.

## Notes on GKE

On GKE, the collectors add the resource attributes `cloud.provider` (`gcp`), `cloud.platform` (`gcp_kubernetes_engine`), `cloud.account.id` (the project ID), `cloud.region` and `k8s.cluster.name` to the telemetry they process.
The [resource detection processor](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/processor/resourcedetectionprocessor/README.md) reads them from the GKE metadata server; the collector DaemonSet also adds the `host.id` and `host.name` of the node.
If the collector pods cannot reach the metadata server, for example because of a network policy, they use the values from the issuer of the operator's own service account token (`https://container.googleapis.com/v1/projects/<project-id>/locations/<location>/clusters/<name>`), except for `host.id` and `host.name`.
This needs no configuration and no Google Cloud permissions.

The collector DaemonSet also adds attributes from the labels of the node:
- `cloud.availability_zone` from `topology.kubernetes.io/zone`, that is, the zone of the node, not the location of the cluster
- `host.type` from `node.kubernetes.io/instance-type`

The cluster metrics collector does not add them, since cluster metrics and Kubernetes events do not belong to a single node.

If a cluster name is [configured](configuration.md#operatorconfigurationresource.spec.clusterName), the name from the metadata server still takes precedence for `k8s.cluster.name`; the configured name is only used if the metadata server does not provide one.

## Notes on GKE Autopilot

When deploying the Dash0 operator to a GKE Autopilot cluster, provide the following additional setting when applying the Helm chart:

```yaml
operator:
  gke:
    autopilot:
      enabled: true
```

GKE Autopilot [restricts](https://cloud.google.com/kubernetes-engine/docs/concepts/autopilot-security) what workloads in an autopilot clusters can do.
With `operator.gke.autopilot.enabled` set to `true`, the Dash0 operator Helm chart deploys an `auto.gke.io/AllowlistSynchronizer` resource into the target cluster, which in turn will add the required `auto.gke.io/WorkloadAllowlist` resources for Dash0 workloads (the operator and the workloads it manages).
This allows the Dash0 operator to work on GKE Autopilot clusters.

Not all restrictions can be lifted via workload allowlist, the following features are not available on GKE Autopilot clusters:
- collecting utilization metrics with the `kubeletstats` receiver is disabled; collecting these requires access to the `/pod` endpoint of the kubelet API which is not available in GKE autopilot due to the lack of the `nodes/proxy` permission:
    - `k8s.pod.cpu_limit_utilization`,
    - `k8s.pod.cpu_request_utilization`,
    - `k8s.pod.memory_limit_utilization`, and
    - `k8s.pod.memory_request_utilization`
- collecting the extra metadata labels `container.id` and `k8s.volume.type` for the `kubeletstats` receiver metrics is disabled, collecting these requires access to the `/pod` endpoint of the kubelet API which is not available in GKE autopilot due to the lack of the `nodes/proxy` permission
- pulling images from other repositories by setting any of the `operator.*Image.repository` values.
  The workload allowlists only accept the default image repositories.
  GKE Autopilot rejects workloads that need an allowlist if they use an image from any other repository.
- pulling images from a registry mirror via `global.image.registry` (see [Using a Container Image Registry Mirror](advanced-configuration.md#using-a-container-image-registry-mirror))
- image volumes for the auto-instrumentation files on GKE versions older than 1.37.2-gke.1042000 (see [Using Image Volumes for Auto-Instrumentation Files](auto-instrumentation.md#using-image-volumes-for-auto-instrumentation-files)).
  GKE Autopilot allows image volumes only from GKE version 1.37.2-gke.1042000 on, the operator uses the init container approach on older versions.

GKE Autopilot [adjusts](https://cloud.google.com/kubernetes-engine/docs/concepts/autopilot-resource-requests) the resource requests and limits of all workloads, including the OpenTelemetry collectors and the other workloads managed by the operator.
The adjustment is recorded in the `autopilot.gke.io/resource-adjustment` annotation of the workload.
The operator accepts the adjusted values and does not revert them.
When the resource settings in the Helm values are changed, the operator applies the new values, which GKE Autopilot then adjusts again.

When the Dash0 operator Helm chart is uninstalled, a post-delete hook removes the `AllowlistSynchronizer` deployed by the Helm chart, as well as the `WorkloadAllowlist` resources it has installed.
If `WorkloadAllowlist` resources are still left after a timeout of a few minutes, the hook logs a warning and terminates without an error.
Leftover `WorkloadAllowlist` resources of the Dash0 `AllowlistSynchronizer` can be removed manually once the `AllowlistSynchronizer` is gone:
```
kubectl delete workloadallowlists.auto.gke.io -l auto.gke.io/managed-by-synchronizer-dash0-allowlist-synchronizer=true
```

Refer to <https://cloud.google.com/kubernetes-engine/docs/how-to/run-autopilot-partner-workloads> for more information on `AllowlistSynchronizer`, `WorkloadAllowlist`, and related concepts.

### Managing the AllowlistSynchronizer Manually

As an alternative to letting the Helm chart install the `AllowlistSynchronizer`, you can also choose to manage this manually, if you prefer:

```yaml
operator:
  gke:
    autopilot:
      enabled: true
      deployAllowlistSynchronizer: false
```

With these settings, the Dash0 operator Helm chart will not deploy the `AllowlistSynchronizer`.
Using these settings requires that you deploy the Dash0 `AllowlistSynchronizer` before installing the Dash0 operator.
To do that, create the following file `dash0-gke-autopilot-allowlist-synchronizer.yaml`:
```yaml
apiVersion: auto.gke.io/v1
kind: AllowlistSynchronizer
metadata:
  name: dash0-allowlist-synchronizer
spec:
  allowlistPaths:
    - Dash0/operator/*
```

Then deploy it as follows:
```
kubectl apply -f dash0-gke-autopilot-allowlist-synchronizer.yaml
```

When managing the `AllowlistSynchronizer` manually, you might need to update it from time to time for future Dash0 operator releases.

## Notes on OpenShift

When deploying the Dash0 operator to a Red Hat OpenShift cluster, provide the following additional setting when applying the Helm chart:

```yaml
operator:
  openShift:
    enabled: true
```

OpenShift enforces [Security Context Constraints](https://docs.openshift.com/container-platform/latest/authentication/managing-security-context-constraints.html) (SCCs) on every pod.
The default `restricted-v2` SCC assigns each pod a random, in-range UID from the namespace's `openshift.io/sa.scc.uid-range` and rejects pods that pin a UID outside that range.
With `operator.openShift.enabled` set to `true`, the Dash0 operator Helm chart and operator:

- create a custom `SecurityContextConstraints` resource plus the RBAC that binds it to the OpenTelemetry collector DaemonSet's service account, so the DaemonSet may use the host access it requires (host log directories via `hostPath` and the OTLP host ports),
- drop the hard-coded pod-level `runAsUser` from the kubectl connector, the target-allocator, the synthetics-worker, the cluster-metrics collector, the SignalControl collector, the SignalControl edge-proxy and the debuginfo-proxy, and the `runAsUser`/`runAsGroup` from the injected instrumentation init container, so that the namespace's SCC assigns an in-range UID instead of a pinned one that `restricted-v2` would reject (SCCs do not constrain `runAsGroup`, so these workloads keep their pinned non-root group), and
- set the SELinux type `spc_t` on the collector DaemonSet pods.
  OpenShift nodes enforce SELinux, and the default container type `container_t` is not allowed to read the pod log files in `/var/log/pods`, nor to write the [filelog offsets](advanced-configuration.md#filelog-offset-storage) to a `hostPath` volume.
  A value set via `operator.collectors.daemonSetSeLinuxOptions` replaces this default, `{}` removes it (see [Configuring SELinux Options for the Collector DaemonSet](advanced-configuration.md#configuring-selinux-options-for-the-collector-daemonset)); without `spc_t`, the operator stores the filelog offsets in a config map instead of the `hostPath` volume.

## Notes on SELinux-Enforcing Clusters

For clusters that enforce SELinux, the SELinux options of the collector DaemonSet pods can be configured (see [Configuring SELinux Options for the Collector DaemonSet](advanced-configuration.md#configuring-selinux-options-for-the-collector-daemonset)).

With the default container type `container_t`, the collector cannot write the [filelog offsets](advanced-configuration.md#filelog-offset-storage) to a `hostPath` volume on SELinux-enforcing nodes, since the kubelet does not relabel `hostPath` volumes.
The dry run with which the operator checks whether the cluster admits the `hostPath` volume does not detect this, the collector pods would fail at runtime instead.
Therefore, with `operator.collectors.filelogOffsetStorageMode=auto` (the default), the operator stores the offsets in a config map on clusters whose nodes likely enforce SELinux, unless the collector DaemonSet pods run with the SELinux type `spc_t`.
Besides OpenShift, these are clusters with nodes that run the container runtime CRI-O, and clusters of the Kubernetes distributions RKE2, K3s and k0s, which support SELinux-enforcing nodes.
The operator inspects up to 100 nodes when it starts, via `status.nodeInfo` of the node resources (a `cri-o://` container runtime version, or a kubelet version containing `+rke2`, `+k3s` or `+k0s`).
This is a heuristic: whether SELinux is actually enforcing cannot be read from the Kubernetes API.
On such clusters without SELinux enforcement, set `operator.collectors.filelogOffsetStorageMode` to `hostPath` to store the offsets in the `hostPath` volume anyway.
Alternatively, set `operator.collectors.daemonSetSeLinuxOptions` to `{type: spc_t}`, if the cluster's policies allow that type.

## Notes on Azure AKS

In [AKS](https://azure.microsoft.com/products/kubernetes-service) clusters that have the [Azure Policy add-on](https://learn.microsoft.com/azure/aks/use-azure-policy) enabled, make sure that the filelog offsets are [stored in a volume](advanced-configuration.md#filelog-offset-storage) instead of the filelog offset config map.
By default, the operator stores the offsets in a `hostPath` volume if the cluster admits it; check the operator's log for the storage it has chosen.

Using the default config map filelog offset storage in AKS clusters with this add-on can lead to severe performance issues.

## Notes on the Open Policy Agent

In clusters that have the [OPA gatekeeper](https://github.com/open-policy-agent/gatekeeper) deployed, make sure that the filelog offsets are [stored in a volume](advanced-configuration.md#filelog-offset-storage) instead of the filelog offset config map.
By default, the operator stores the offsets in a `hostPath` volume if the cluster admits it; check the operator's log for the storage it has chosen.
If the gatekeeper constraints reject the collector pod with the writable `hostPath` volume, exempt the collector DaemonSet and its pods from them and restart the operator, so that it checks again, or [provide a volume](advanced-configuration.md#providing-a-filelog-offset-volume) that the constraints admit.

Using the default config map filelog offset storage in clusters with this component can lead to severe performance issues.

## Notes on Kyverno Admission Controller

In clusters that have the [Kyverno admission controller](https://kyverno.io/docs/introduction/how-kyverno-works/#kubernetes-admission-controls) deployed, it is highly recommended to either:

1. [Exclude](https://kyverno.io/docs/installation/customization/#resource-filters) ConfigMaps (or all resource types) in the Dash0 operator's namespace from Kyverno's processing, or
2. Make sure that the filelog offsets are [stored in a volume](advanced-configuration.md#filelog-offset-storage) instead of the filelog offset config map.
   By default, the operator stores the offsets in a `hostPath` volume if the cluster admits it.
   The volume adds an init container to the collector DaemonSet that runs as root with the `CHOWN` capability, to hand the volume over to the collector's user, and a `hostPath` or `persistentVolumeClaim` volume.
   Kyverno policies that restrict users, capabilities or volume types reject that, unless the DaemonSet is exempted from them (see [below](#kyverno-policies-and-the-collector-daemonset)); the operator then falls back to the config map.
   Restart the operator after creating the policy exception, so that it checks again whether the cluster admits the `hostPath` volume.

Leaving Kyverno processing in place and using the config map filelog offset storage can lead to severe performance issues, since the default config map for filelog offsets is updated very frequently.
This can cause Kyverno to consume a lot of CPU and memory resources, potentially even leading to OOMKills of the Kyverno admission controller.

### Kyverno Policies and the Collector DaemonSet

The workloads of the Dash0 operator run as a non-root user and group, with a read-only root file system, without privilege escalation, with all capabilities dropped and with the `RuntimeDefault` seccomp profile.
The exceptions are the optional eBPF profiler DaemonSet, which runs privileged, and the OpenTelemetry collector DaemonSet, which needs access to the nodes for collecting logs and host metrics.
Policies like `disallow-host-path`, `restrict-volume-types` and `require-non-root-groups` reject the collector DaemonSet.

The DaemonSet mounts the following `hostPath` volumes, all of them read-only:

| Host path                    | Mounted at                   | Purpose                                                                                                                                                         |
|------------------------------|------------------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `/var/log/pods`              | `/var/log/pods`              | Reading the pod logs. Always mounted.                                                                                                                           |
| `/var/lib/docker/containers` | `/var/lib/docker/containers` | Reading the pod logs on nodes with the Docker container runtime, where the files in `/var/log/pods` are symbolic links to this directory. Not mounted on GKE Autopilot. |
| `/`                          | `/hostfs`                    | Collecting host metrics. Only mounted when `operator.kubernetesInfrastructureMetricsCollectionEnabled` is `true` (the default), and not in clusters with the Docker container runtime. |

The DaemonSet pods run with the user ID 65532 and the group ID 0 (`runAsGroup: 0`).
Container runtimes create the pod log files with the mode `0640`, owned by `root:root`, so the collector can only read them via the root group.
Adding the group 0 via `supplementalGroups` instead violates the same policies.

The DaemonSet also uses host ports for the OTLP receivers, which the `disallow-host-ports` policy rejects, unless `operator.collectors.disableHostPorts` is set to `true`.

To deploy the DaemonSet in a cluster that enforces these policies, create a Kyverno `PolicyException` for it.
Kyverno only applies policy exceptions if the feature is enabled, for example via the Kyverno Helm chart values `features.policyExceptions.enabled=true` and `features.policyExceptions.namespace` set to the namespace of the exception (or `*`).
The following example assumes that the Dash0 operator has been installed with the Helm release name `dash0-operator` into the namespace `dash0-operator`.
The name of the DaemonSet is `<name-prefix>-opentelemetry-collector-agent-daemonset`, where `<name-prefix>` is the value of `operator.managedResourceNamePrefix`, or the Helm release name if that is not set.
The policy and rule names in the example are those of the [upstream Kyverno policies](https://github.com/kyverno/policies), they need to match the names of the policies that are enforced in the cluster.
Kyverno [automatically generates](https://kyverno.io/docs/policy-types/cluster-policy/autogen/) rules for workload resources like DaemonSets, with the prefix `autogen-`; the exception needs to list both rules, and match both the DaemonSet and its pods.
The pod name pattern also matches the pod `<name-prefix>-opentelemetry-collector-agent-daemonset-filelog-offset-probe-*` of the server-side dry run with which the operator checks whether the cluster admits the `hostPath` volume for the [filelog offsets](advanced-configuration.md#filelog-offset-storage).

```yaml
apiVersion: kyverno.io/v2
kind: PolicyException
metadata:
  name: dash0-collector-agent
  namespace: dash0-operator
spec:
  exceptions:
    - policyName: disallow-host-path
      ruleNames: [host-path, autogen-host-path]
    - policyName: restrict-volume-types
      ruleNames: [restricted-volumes, autogen-restricted-volumes]
    - policyName: require-non-root-groups
      ruleNames: [check-runasgroup, autogen-check-runasgroup]
  match:
    any:
      - resources:
          kinds: [DaemonSet]
          namespaces: [dash0-operator]
          names: [dash0-operator-opentelemetry-collector-agent-daemonset]
      - resources:
          kinds: [Pod]
          namespaces: [dash0-operator]
          names: [dash0-operator-opentelemetry-collector-agent-daemonset-*]
```

Add the `disallow-host-ports` policy (rules `host-ports-none` and `autogen-host-ports-none`) to the exception if the cluster enforces it and the host ports are not disabled.
On OpenShift, the DaemonSet pods run with the SELinux type `spc_t` (see [OpenShift](#notes-on-openshift)), which the `disallow-selinux` policy rejects; add it to the exception as well (rules `selinux-type` and `autogen-selinux-type`).
With a [filelog offset volume](advanced-configuration.md#filelog-offset-storage) (the default, if the cluster admits it), the init container that runs as root with the `CHOWN` capability additionally requires the policies `require-run-as-nonroot` (rules `run-as-non-root` and `autogen-run-as-non-root`), `require-run-as-non-root-user` (rules `run-as-non-root-user` and `autogen-run-as-non-root-user`) and `disallow-capabilities-strict` (rules `adding-capabilities-strict` and `autogen-adding-capabilities-strict`) in the exception.

## Notes on GitOps

When deploying workloads via GitOps tools like ArgoCD or Flux in a cluster where the Dash0 operator is installed, some care needs to be exercised to not create conflicts between the workload definition in the GitOps repository and the [workload modifications](auto-instrumentation.md#how-automatic-workload-instrumentation-works) that are applied automatically by the Dash0 operator.

Otherwise, workload settings might flip-flop between what the GitOps system wants to apply and what the Dash0 operator does, or the GitOps system might overwrite the Dash0 operator's settings, thereby breaking telemetry collection for the workload.

### Environment Variables to Avoid in GitOps

Environment variable definitions in pod spec templates are the most likely source of conflict.
To avoid conflicts, it is recommended to not define the following environment variables via GitOps:

* `OTEL_EXPORTER_OTLP_ENDPOINT`
* `OTEL_EXPORTER_OTLP_PROTOCOL`
* `OTEL_PROPAGATORS`
* `LD_PRELOAD`
* `DASH0_NODE_IP`
* `DASH0_OTEL_COLLECTOR_BASE_URL`
* `OTEL_INJECTOR_CONFIG_FILE`
* `OTEL_INJECTOR_K8S_NAMESPACE_NAME`
* `OTEL_INJECTOR_K8S_POD_NAME`
* `OTEL_INJECTOR_K8S_POD_UID`
* `OTEL_INJECTOR_K8S_CONTAINER_NAME`
* `OTEL_INJECTOR_SERVICE_NAME`
* `OTEL_INJECTOR_SERVICE_NAMESPACE`
* `OTEL_INJECTOR_SERVICE_VERSION`
* `OTEL_INJECTOR_RESOURCE_ATTRIBUTES`

If auto-instrumentation has been [disabled for a runtime in the whole cluster](auto-instrumentation.md#disabling-auto-instrumentation-for-a-runtime-in-the-whole-cluster), the operator also adds this runtime to `OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED`.
If you define this environment variable via GitOps, list the runtimes that are disabled in the whole cluster in its value, so that the operator does not need to change it.

This recommendation does not apply to workloads that are [excluded from workload instrumentation](auto-instrumentation.md#disabling-auto-instrumentation-for-specific-workloads) or workloads in namespaces without a [Dash0 monitoring resource](configuration.md#enable-dash0-monitoring-for-a-namespace) or a monitoring resource with instrumentation disabled.

### Long Release Names

By default, the operator uses the Helm release name as the name prefix for the resources it creates, for example `<release-name>-opentelemetry-collector-service`.
GitOps tools often use long release names.
ArgoCD uses the name of the ArgoCD application, and Flux uses `<targetNamespace>-<name>` if the HelmRelease sets a target namespace.
Kubernetes limits service names to 63 characters, so the prefix must not be longer than
* 24 characters if `operator.prometheusCrdSupportEnabled` is `true`,
* 30 characters if `operator.signalControl.enabled` is `true`, and
* 31 characters otherwise.

Rendering the chart fails with an error message if the prefix is too long for the enabled features.
The chart only checks the limit of 24 characters if it creates the operator configuration resource (`operator.dash0Export.enabled` is `true` or `operator.exports` is not empty).
If the operator configuration resource is managed outside the chart, make sure the prefix is not longer than 24 characters before enabling Prometheus CRD support.

To use a shorter prefix, set it independently of the release name:

```yaml
operator:
  managedResourceNamePrefix: dash0-operator
```

Alternatively, set a shorter release name explicitly (`spec.source.helm.releaseName` in an ArgoCD application, `spec.releaseName` in a Flux HelmRelease).

Set `operator.managedResourceNamePrefix` when installing the operator and do not change it afterwards.
The operator does not remove the resources it has created with the previous prefix, so the collectors with the old names would keep running next to the new ones.
To change the prefix of an existing installation, uninstall and reinstall the operator.

## Notes on ArgoCD

Applications that have been installed with version 0.158.0 or later do not need any `ignoreDifferences` entries for the certificates.

### Upgrading to Version 0.158.0

Up to version 0.157.0, the Helm chart generated new certificates every time it was rendered.
When upgrading from such a version, ArgoCD removes the `caBundle` values from the webhook configurations and from the `dash0monitorings.operator.dash0.com` CRD.
Until the new operator pod has written its own CA bundle, requests to the operator's webhooks fail: changes to `Dash0OperatorConfiguration`, `Dash0Monitoring` and `Dash0SignalControl` resources are rejected, and workloads that are created in this time might not be instrumented.
With the instrumentation mode `all`, these workloads are instrumented once the new operator pod has started, otherwise at their next update.
Jobs and pods without an owner that are created in this time need to be created again.

To avoid this, add the following settings to the ArgoCD application together with the upgrade or shortly before it, and keep them afterwards.
Once they have been applied, ArgoCD stores the `caBundle` values as part of the applied manifests, and removing the settings later makes ArgoCD remove these values once.
Do not add them months before the upgrade, since they stop ArgoCD from replacing the certificate of the old version, which expires 365 days after it has been generated.

```yaml
---
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: dash0-operator
  namespace: argocd
spec:

  # ... your current spec for the dash0-operator ArgoCD application

  syncPolicy:
    syncOptions:
      # Without this option, ArgoCD removes the caBundle values despite ignoreDifferences.
      - RespectIgnoreDifferences=true

  ignoreDifferences:
    - kind: Secret
      name: dash0-operator-certificates
      jsonPointers:
        - /data
    - group: admissionregistration.k8s.io
      kind: MutatingWebhookConfiguration
      name: dash0-operator-injector
      jsonPointers:
        - /webhooks/0/clientConfig/caBundle
    - group: admissionregistration.k8s.io
      kind: MutatingWebhookConfiguration
      name: dash0-operator-monitoring-mutating
      jsonPointers:
        - /webhooks/0/clientConfig/caBundle
    - group: admissionregistration.k8s.io
      kind: MutatingWebhookConfiguration
      name: dash0-operator-operator-configuration-mutating
      jsonPointers:
        - /webhooks/0/clientConfig/caBundle
    - group: admissionregistration.k8s.io
      kind: ValidatingWebhookConfiguration
      name: dash0-operator-monitoring-validator
      jsonPointers:
        - /webhooks/0/clientConfig/caBundle
    - group: admissionregistration.k8s.io
      kind: ValidatingWebhookConfiguration
      name: dash0-operator-operator-configuration-validator
      jsonPointers:
        - /webhooks/0/clientConfig/caBundle
    - group: admissionregistration.k8s.io
      kind: ValidatingWebhookConfiguration
      name: dash0-operator-signal-control-validator
      jsonPointers:
        - /webhooks/0/clientConfig/caBundle
    - group: apiextensions.k8s.io
      kind: CustomResourceDefinition
      name: dash0monitorings.operator.dash0.com
      jsonPointers:
        - /spec/conversion/webhook/clientConfig/caBundle
```

If the application already contains the `ignoreDifferences` entries from earlier versions of this documentation, add `RespectIgnoreDifferences=true` and the entries for `dash0-operator-signal-control-validator` and the `dash0monitorings.operator.dash0.com` CRD.
If pruning is enabled, ArgoCD deletes the Secret `dash0-operator-certificates` during the upgrade.
Should the new operator version not become ready, operator pods of the old version that are re-created then cannot start, and requests to the webhooks fail until the application is synced back.
Once the upgrade has finished, you can delete the Secret `dash0-operator-certificates`.

Before syncing back to a version before 0.158.0, remove the `ignoreDifferences` entries listed above.

### Dash0 Resources in the Same Application

If the ArgoCD application also contains Dash0 resources, like a `Dash0Monitoring` resource in a wrapper chart, ArgoCD can apply them before the operator's webhooks are ready, for example during the first installation, and the API server rejects them.
To avoid this, assign the Dash0 resources to later sync waves and configure retries:

```yaml
# Dash0OperatorConfiguration resources
metadata:
  annotations:
    argocd.argoproj.io/sync-wave: "1"
---
# Dash0Monitoring resources and other Dash0 resources
metadata:
  annotations:
    argocd.argoproj.io/sync-wave: "2"
```

```yaml
spec:
  syncPolicy:
    retry:
      limit: 10
      backoff:
        duration: 10s
        factor: 2
        maxDuration: 3m
```

### Unsupported Sync Options

Do not use the sync options `Replace=true` or `Force=true` for the operator's resources, see [Webhook Certificates](advanced-configuration.md#webhook-certificates).

## Local Development Environments

### Notes on Running The Operator on Apple Silicon

When running the operator on an Apple Silicon host (M1, M3 etc.), for example via Docker Desktop, some attention needs to be paid to the CPU architecture of images.
The architecture of the Kubernetes node for this scenario will be `arm64`.

When running a single-architecture `amd64` image (as opposed to a single-architecture `arm64` image or a [multi-platform build](https://docs.docker.com/build/building/multi-platform/) containing `amd64` as well as `arm64`), the operator will prevent the container from starting.

#### Why This Happens

The reason for this is the interaction between Rosetta emulation and how the operator works:

1. The Dash0 instrumentation image (which contains the OpenTelemetry injector and is added to the pod either as an image volume or as an init container) is a multi-platform image, supporting both `amd64` and `arm64`.
2. When this image is pulled from an Apple Silicon machine, it automatically pulls the `arm64` variant.
3. That is, the injector binary that is provided to the application container is compiled for `arm64`.
4. Now, when the application from your `amd64` application image is started, the injector and the application will be incompatible, as they have been built for two different CPU architectures.

Under normal circumstances, an `amd64` image would not work on an `arm64` Kubernetes node anyway, but in the case of Docker Desktop on MacOS, this combination is enabled due to Docker Desktop automatically running `amd64` images via Rosetta2 emulation.

#### Workarounds

You can work around this issue by one of the following methods:

- Using an `amd64` Kubernetes node
- By building a multi-platform image for your application
- By building the application as an `arm64` image (e.g. by using `--platform=linux/arm64` when building the image)

### Notes on Running The Operator on Docker Desktop

The `hostmetrics` receiver will be disabled when using Docker as the container runtime.

### Notes on Running The Operator on Minikube

The `hostmetrics` receiver will be disabled when using Docker as the container runtime.

## See Also

- [Advanced Configuration](advanced-configuration.md) - For filelog offset volumes, cert-manager, and other advanced topics
- [Auto-Instrumentation](auto-instrumentation.md) - For workload instrumentation details
- [Configuration](configuration.md) - For general operator configuration
- [Troubleshooting](troubleshooting.md) - For debugging issues
