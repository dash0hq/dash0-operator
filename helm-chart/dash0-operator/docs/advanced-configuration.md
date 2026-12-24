# Advanced Configuration

This guide covers advanced configuration topics for the Dash0 operator, including exporting to other backends, certificate management, collector pod scheduling, and performance tuning.

## Table of Contents

- [Filelog Offset Storage](#filelog-offset-storage)
  - [The hostPath Volume for Filelog Offsets](#the-hostpath-volume-for-filelog-offsets)
  - [Switching Between the Config Map and a Volume](#switching-between-the-config-map-and-a-volume)
  - [Providing a Filelog Offset Volume](#providing-a-filelog-offset-volume)
  - [When to Avoid the Config Map for Filelog Offsets](#when-to-avoid-the-config-map-for-filelog-offsets)
- [Webhook Certificates](#webhook-certificates)
- [Using cert-manager](#using-cert-manager)
- [Tuning Resource Requests and Limits](#tuning-resource-requests-and-limits)
  - [Exporter Sending Queues](#exporter-sending-queues)
- [Controlling On Which Nodes the Operator's Collector Pods Are Scheduled](#controlling-on-which-nodes-the-operators-collector-pods-are-scheduled)
  - [Allow Scheduling on Tainted Nodes](#allow-scheduling-on-tainted-nodes)
  - [Preventing Operator Scheduling on Specific Nodes](#preventing-operator-scheduling-on-specific-nodes)
  - [Custom Node Affinity](#custom-node-affinity)
  - [Adding Custom Labels and Annotations to the Collector Resources](#adding-custom-labels-and-annotations-to-the-collector-resources)
- [Running the Cluster Metrics Collector With Multiple Replicas](#running-the-cluster-metrics-collector-with-multiple-replicas)
- [Configuring Collector Host Ports](#configuring-collector-host-ports)
- [Configuring Pod-Level sysctls for the Collector Pods (TCP Keepalive)](#configuring-pod-level-sysctls-for-the-collector-pods-tcp-keepalive)
- [Configuring SELinux Options for the Collector DaemonSet](#configuring-selinux-options-for-the-collector-daemonset)
- [Disable Self-Monitoring](#disable-self-monitoring)
- [Exporting Data to Other Observability Backends](#exporting-data-to-other-observability-backends)
  - [Note regarding TLS when using arbitrary OTLP-compatible backends](#note-regarding-tls-when-using-arbitrary-otlp-compatible-backends)
- [Using a Container Image Registry Mirror](#using-a-container-image-registry-mirror)

## Filelog Offset Storage

The operator's collector uses the filelog receiver to read pod log files for monitored workloads.
When the collector is restarted (which can happen for various reasons, for example to apply configuration changes), it is important that the filelog receiver can continue reading the log files from where it left off.
For that purpose, the filelog receiver stores the log file offsets in persistent storage.
Without stored offsets, a restarted collector reads each log file from its beginning, and with outdated offsets from an earlier position, so log records that it has already sent are sent again.

The Helm value `operator.collectors.filelogOffsetStorageMode` controls where the offsets are stored:

* `auto` (the default): In a [`hostPath` volume](#the-hostpath-volume-for-filelog-offsets) on each node, if the cluster admits a collector pod with a writable `hostPath` volume, otherwise in a config map in the operator's namespace.
  The operator decides as follows:
  * On GKE Autopilot, it uses the config map, since GKE Autopilot does not admit writable `hostPath` volumes.
  * Unless the collector DaemonSet pods run with the SELinux type `spc_t`, it uses the config map on OpenShift and on clusters whose nodes likely confine containers with SELinux.
    The default container type `container_t` cannot write to `hostPath` directories, since the kubelet does not relabel them.
    On OpenShift, the operator sets `spc_t` by default (see [Notes on OpenShift](platform-specific.md#notes-on-openshift)).
    Outside of OpenShift, the operator treats nodes with the container runtime CRI-O and nodes of the Kubernetes distributions RKE2, K3s and k0s as likely SELinux-enforcing, see [Notes on SELinux-Enforcing Clusters](platform-specific.md#notes-on-selinux-enforcing-clusters).
  * Otherwise, it checks via a server-side dry run of a collector pod with the `hostPath` volume whether the cluster admits it.
    The dry run goes through the cluster's pod security admission, validating admission policies and admission webhooks (for example the OPA gatekeeper or Kyverno), without creating a pod.
    If one of them denies the pod, the operator uses the config map.
    The operator keeps the outcome of the dry run until it is restarted.
  * If the dry run fails for another reason, for example because of an API server timeout, an exceeded resource quota or an admission webhook that does not support dry runs, the collector DaemonSet keeps the storage it currently uses; a new installation starts with the config map.
    The operator repeats the dry run on the next reconciliation of the collector resources.

  The operator logs which storage it has chosen, and why, when it creates or updates the collector resources.
* `hostPath`: The offsets are always stored in the `hostPath` volume, without any of these checks.
  Use this for example on RKE2, K3s or k0s clusters without SELinux, or with a custom SELinux type after labelling the host directory with the SELinux type `container_file_t` on all nodes.
* `configMap`: The offsets are always stored in a config map.
  A sidecar container in each collector pod synchronizes the offsets to the config map every few seconds.
  This is only intended for small clusters, for example local development or test clusters, see [When to Avoid the Config Map for Filelog Offsets](#when-to-avoid-the-config-map-for-filelog-offsets).

### The hostPath Volume for Filelog Offsets

With the `hostPath` volume, each collector pod stores its offsets on its node in the directory `<filelogOffsetHostPath>/<operator namespace>/<node name>`, for example `/var/lib/dash0-operator/filelog-offsets/dash0-system/node-1` for the default `operator.collectors.filelogOffsetHostPath=/var/lib/dash0-operator/filelog-offsets` and an operator installed into the namespace `dash0-system`.

The collector DaemonSet gets an init container that runs as root with the `CHOWN` capability, to create the directory on the node and hand it over to the user the collector runs as.
Restrictive admission policies reject that, see [Kyverno Policies and the Collector DaemonSet](platform-specific.md#kyverno-policies-and-the-collector-daemonset).
In `auto` mode, the operator then falls back to the config map; after adding a policy exception for the collector DaemonSet, restart the operator to let it check again.

Uninstalling the operator does not remove the offsets from the nodes.
To clean up, delete the directory `<filelogOffsetHostPath>/<operator namespace>` (by default `/var/lib/dash0-operator/filelog-offsets/<operator namespace>`) on each node after uninstalling the operator.

### Switching Between the Config Map and a Volume

When the collector DaemonSet switches from the config map to a volume (the `hostPath` volume or a [volume you provide](#providing-a-filelog-offset-volume)), for example when upgrading from an operator version that only had the config map based storage, an init container in each collector pod copies the offsets from the config map into the volume, unless the volume already holds offsets that are at least as recent as the ones in the config map.
Outdated offsets in the volume, for example from a time before the collector DaemonSet was switched from the volume to the config map, are replaced.
On GKE Autopilot, the offsets are not copied into a [volume you provide](#providing-a-filelog-offset-volume), since the GKE Autopilot workload allowlist does not permit the init container, so log records may be sent twice while the collector pods are replaced.
The config map is kept until the DaemonSet has been rolled out completely with the volume, so that collector pods that still use the config map keep updating it until they are replaced.
The operator deletes the config map on the next reconciliation of the collector resources after the rollout has finished.
A rollout itself does not trigger that reconciliation; other changes do, for example to the operator configuration resource, to a monitoring resource, to the Helm values, or a restart of the operator.
The init container remains in the DaemonSet and does nothing once the config map is gone.

The offsets are not carried over in the other direction.
When the collector DaemonSet switches from a volume back to the config map (via `operator.collectors.filelogOffsetStorageMode=configMap`, by removing a volume you provided, or in `auto` mode when an admission policy rejects the `hostPath` volume after the operator has been restarted), and when rolling back to an older operator version that only has the config map based storage, the collector pods start with an empty or outdated config map, so log records may be sent twice while the collector pods are replaced.
After a rollback to such a version, log records may also be lost, since these versions start reading each log file at its end when they have no stored offsets.

### Providing a Filelog Offset Volume

Instead of the operator-managed `hostPath` volume or the config map selected via `operator.collectors.filelogOffsetStorageMode`, any persistent volume that is accessible from the collector pods can be used via `operator.collectors.filelogOffsetSyncStorageVolume`.
This setting takes precedence over `operator.collectors.filelogOffsetStorageMode`, which must be left at `auto` when using it.

Here is an example with a user-provided `hostPath` volume (see also https://kubernetes.io/docs/concepts/storage/volumes/#hostpath for considerations around using `hostPath` volumes):

```yaml
operator:
  collectors:
   filelogOffsetSyncStorageVolume:
     name: filelogreceiver-offsets
     hostPath:
       path: /data/dash0-operator/offset-storage
       type: DirectoryOrCreate
```

The directory in the hostPath volume will automatically be created with the correct permissions so that the OpenTelemetry collector container can write to it.

Here is another example based on persistent volume claims.
(This assumes that a PersistentVolumeClaim named `offset-storage-claim` exists.) See also https://kubernetes.io/docs/concepts/storage/persistent-volumes/#persistentvolumeclaims and https://kubernetes.io/docs/concepts/storage/persistent-volumes/#reclaiming.

```yaml
operator:
  collectors:
    filelogOffsetSyncStorageVolume:
      name: filelogreceiver-offsets
      persistentVolumeClaim:
        claimName: offset-storage-claim
```

> **Important:** Since this volume is needed by a Daemonset run by the Dash0 operator, the PersistentVolumeClaim needs to be set with the `ReadWriteMany` access mode.

The volume can also be configured via `spec.components.daemonSetCollector.filelogOffsetStorageVolume` of the Dash0OperatorConfiguration resource.

### When to Avoid the Config Map for Filelog Offsets

The config map storage is only intended for small clusters, for example local development or test clusters.
For production clusters, larger staging clusters, or clusters with many short-lived pods, we strongly recommend storing the offsets in the `hostPath` volume or in a [volume you provide](#providing-a-filelog-offset-volume).

All collector pods share one config map, with one entry per node.
Config maps are limited to 1 MB in size, which clusters with around 100 pods or more can exceed.
The config map is deleted together with the collectors, for example when the operator is uninstalled or when telemetry collection is disabled, so the collector pods that are deployed afterwards read all log files from their beginning, and log records that have already been sent are sent again.

> **Warning:** The config map storage puts a significant write load on the Kubernetes API server and on etcd.
> Each collector pod updates its entry every few seconds while log files are being written.
> etcd stores a complete copy of the config map for every update and keeps these copies until the next compaction, so the disk space used by etcd grows with the square of the number of nodes.
> In larger clusters, this can exhaust the etcd storage quota.
> etcd then rejects all writes, which makes the cluster unusable.
> This risk is highest in clusters with a self-managed control plane (for example on-premises clusters), where etcd often runs with the default storage quota of 2 GiB and without regular defragmentation.
> Managed Kubernetes services usually provide more headroom, but the write load still applies.

Because of the frequent updates, admission webhooks that process every config map update can consume a lot of CPU and memory resources, potentially even leading to OOMKills of the admission controller.
Known examples are:

* The [Open Policy Agent](https://www.openpolicyagent.org/), in particular the [OPA gatekeeeper](https://github.com/open-policy-agent/gatekeeper).
* [AKS](https://azure.microsoft.com/products/kubernetes-service) clusters with the [Azure Policy add-on](https://learn.microsoft.com/azure/aks/use-azure-policy), which installs a managed instance of the OPA gatekeeper.
* The [Kyverno admission controller](https://kyverno.io/docs/introduction/how-kyverno-works/#kubernetes-admission-controls).
  Alternatively, [exclude](https://kyverno.io/docs/installation/customization/#resource-filters) ConfigMaps (or all resource types) in the Dash0 operator's namespace from Kyverno's processing.

In all of these clusters, make sure that the offsets are stored in the `hostPath` volume or in a volume you provide.
With the default `operator.collectors.filelogOffsetStorageMode=auto`, check the operator's log for the storage it has chosen; if the admission policies of the cluster reject the `hostPath` volume, add a policy exception for the collector DaemonSet (see [Kyverno Policies and the Collector DaemonSet](platform-specific.md#kyverno-policies-and-the-collector-daemonset)) or [provide a volume](#providing-a-filelog-offset-volume).

For more details on OPA, Kyverno, and other platform-specific considerations, see [Platform Specific](platform-specific.md).

## Webhook Certificates

By default, the operator manages the TLS certificates for its webhooks itself, without the need for a third-party solution.
It stores them in the Secret `dash0-operator-webhook-server-cert` in the operator's namespace, writes the CA into the `caBundle` fields of its webhook configurations and of the `dash0monitorings.operator.dash0.com` CRD, and renews the certificates before they expire.
Applying the Helm chart again, for example via `helm upgrade` or an ArgoCD sync, does not change the certificates.

Things to be aware of:

* If an admission policy (for example Kyverno or OPA Gatekeeper) prevents the operator from updating the Secret or from patching its webhook configurations or the CRD, requests to the webhooks fail, and the operator pods might not become ready.
  The operator logs errors in this case.
* To replace the CA, for example after its key has been leaked, delete the Secret and run `helm upgrade` or an ArgoCD sync right after it, which creates the Secret again.
  New operator pods do not become ready until the Secret exists again.
  Requests to the webhooks fail briefly until the operator has written the new CA.
* With Flux drift detection, add the ignore rules from [Operator Version 0.158.0: Operator-Managed Webhook Certificates](upgrading.md#operator-version-01580-operator-managed-webhook-certificates) to the `HelmRelease`, also for new installations.
  Otherwise, Flux resets the `caBundle` values whenever the operator changes them, and requests to the webhooks fail briefly each time.
* Do not apply the operator's resources with options that replace objects instead of updating them, like `helm upgrade --force`, Flux's `upgrade.force`, or ArgoCD's `Replace=true` or `Force=true` sync options.
  They remove the certificates or the `caBundle` values, and requests to the webhooks fail until the operator has written them again.

For upgrading from a version before 0.158.0, see [Operator Version 0.158.0: Operator-Managed Webhook Certificates](upgrading.md#operator-version-01580-operator-managed-webhook-certificates).

## Using cert-manager

As an alternative to the operator-managed certificates, you can use [`cert-manager`](https://cert-manager.io/) to manage the certificates.
To let `cert-manager` handle TLS certificates, provide the following additional settings when applying the Helm chart:

```yaml
operator:

  # Settings for using cert-manager instead of auto-generating TLS certificates.
  certManager:

    # This disables the certificates managed by the operator.
    # If this is set to true, the assumption is that certificates are managed by
    # cert-manager (see https://cert-manager.io/), and the other settings shown in this
    # snippet (certManager.secretName, certManager.certManagerAnnotations) become
    # required settings. It is recommended to set webhookService.name as well.
    useCertManager: true

    # The name of the secret used by cert-manager for the certificate.
    # The provided name must match the `secretName` in the `cert-manager.io/v1.Certificate`
    # resource's spec (see below).
    # Note: This secret is created and managed by cert-manager, you do not need to create
    # it manually.
    secretName: dash0-operator-certificate-secret

    # A map of additional annotations that are added to all Kubernetes resources that need
    # the certificate.
    # Usually this will be a single `cert-manager.io/inject-ca-from` annotation with the
    # namespace and name of the Certificate resource (see below), but other annotations
    # are possible, see https://cert-manager.io/docs/reference/annotations/.
    certManagerAnnotations:
      cert-manager.io/inject-ca-from: "dash0-system/dash0-operator-serving-certificate"

  webhookService:
    # A name override for the webhook service, defaults to dash0-operator-webhook-service.
    # The name of the webhook service must match the DNS names provided in the
    # cert-manager's Certificate resource.
    # For that reason it is recommended to set this value when using cert-manager, as it
    # guarantees that the names match, even if the Dash0 operator helm chart would change
    # the default name of the webhook service in a future release.
    name: dash0-operator-webhook-service-name
```

You will also need to provide `cert-manager` resources, for example a `Certificate` and an `Issuer`.
Explaining all configuration options of `cert-manager` is out of scope for this documentation.
Please refer to the [cert-manager documentation](https://cert-manager.io/docs/) for details on how to install and configure `cert-manager` in your cluster.

The following annotated example is a minimal configuration that matches the Dash0 operator configuration snippet shown above.
Both configuration snippets assume that the Dash0 operator is installed in the default `dash0-system` namespace, and the Certificate and Issuer resource are also deployed into that namespace.

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:

  # NOTE: This value, together with the namespace this resource is deployed into, must
  # match the value of the cert-manager.io/inject-ca-from annotation provided in the
  # certManager.certManagerAnnotations setting, i.e. this matches the following annotation:
  #   cert-manager.io/inject-ca-from: "dash0-system/dash0-operator-serving-certificate"
  name: dash0-operator-serving-certificate

  labels:
    app.kubernetes.io/name: certificate
    app.kubernetes.io/instance: serving-cert
    app.kubernetes.io/component: certificate

spec:

  # NOTE: Provide all DNS names that are used to access the webhook service.
  # The service names usually follow the patterns <service-name>.<namespace>.svc and
  # <service-name>.<namespace>.svc.cluster.local.
  # If you use a custom name for the Dash0 operator's webhook service (recommended), the
  # first part of the DNS names must match that name.
  # If you use the default name for the webhook service, the first part of the DNS names
  # must match the default name (dash0-operator-webhook-service).
  # If the Dash0 operator is installed into a different namespace, you need to change the
  # ".dash0-system." part of the DNS names accordingly.
  dnsNames:
  - dash0-operator-webhook-service-name.dash0-system.svc
  - dash0-operator-webhook-service-name.dash0-system.svc.cluster.local

  issuerRef:
    kind: Issuer

    # NOTE: Must match the name of the Issuer resource provided below.
    name: dash0-operator-selfsigned-issuer

  # NOTE: The secret name must match the operator.certManager.secretName setting above
  # provided to the Dash0 operator Helm chart. This secret is created and managed by
  # cert-manager, you do not need to create it manually.
  secretName: dash0-operator-certificate-secret

---
apiVersion: cert-manager.io/v1
kind: Issuer
metadata:

  # NOTE: This issuer's name must match the issuerRef.name in the Certificate resource above.
  name: dash0-operator-selfsigned-issuer

  labels:
    app.kubernetes.io/name: certificate
    app.kubernetes.io/instance: serving-cert
    app.kubernetes.io/component: certificate
spec:

  # There are many options for configuring an Issuer, this example uses a simple self-signed
  # issuer. Make sure to configure the issuer according to your requirements.
  selfSigned: {}
```

## Tuning Resource Requests and Limits

The operator sets [resource requests and limits](https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/) on the workloads it deploys, including the operator manager, the DaemonSet collector pods (one per node), the cluster-metrics-collector Deployment and, when SignalControl Edge is enabled, the SignalControl collector Deployment.
Each of these ships with default requests and limits that are a reasonable starting point for many clusters.

However, these defaults are not guaranteed to be optimal for every use case.
The amount of CPU and memory a component actually needs depends heavily on the specifics of your cluster, for example the number of nodes, the number and size of monitored workloads, the volume of telemetry (logs, metrics, traces) being processed, and how frequently Kubernetes resources (workloads, pods etc.) are created and destroyed.
You should therefore treat the defaults as a baseline and tune them according to what is required in your particular Kubernetes cluster.

A good strategy is to start with relatively low limits and increase them if they turn out to be insufficient.
Signs that a limit is too low include the container being `OOMKilled` (memory limit too low) or being CPU-throttled and lagging behind (CPU limit too low).
Conversely, if a component consistently uses far less than its requests reserve, you can lower the requests to avoid needlessly reserving capacity on your nodes.
Dash0's self-monitoring can help you observe the actual resource usage of the operator's components over time, which makes it easier to find appropriate values.

The following Helm values control the resource settings, all nested under the top-level `operator` key:

| Helm value | Workload / container | Default requests | Default limits |
| --- | --- | --- | --- |
| `managerContainerResources` | operator manager | `cpu: 50m`, `memory: 128Mi`, `ephemeral-storage: 500Mi` | `cpu: 500m`, `memory: 256Mi`, `ephemeral-storage: 500Mi` |
| `initContainerResources` | auto-instrumentation init container | none | none |
| `collectors.daemonSetCollectorContainerResources` | DaemonSet collector container | `memory: 500Mi` | `memory: 500Mi` |
| `collectors.daemonSetConfigurationReloaderContainerResources` | DaemonSet configuration reloader | `memory: 12Mi` | `memory: 26Mi` |
| `collectors.daemonSetFileLogOffsetSyncContainerResources` | DaemonSet filelog offset sync | `memory: 32Mi` | `memory: 32Mi` |
| `collectors.deploymentCollectorContainerResources` | cluster-metrics-collector container | `memory: 500Mi` | `memory: 500Mi` |
| `collectors.deploymentConfigurationReloaderContainerResources` | cluster-metrics-collector configuration reloader | `memory: 12Mi` | `memory: 26Mi` |
| `collectors.signalControlCollectorContainerResources` | SignalControl collector container | `memory: 1Gi` | `memory: 1Gi` |
| `collectors.signalControlCollectorConfigurationReloaderContainerResources` | SignalControl collector configuration reloader | `memory: 12Mi` | `memory: 26Mi` |
| `targetAllocator.containerResources` | target-allocator container | `cpu: 200m`, `memory: 128Mi` | `cpu: 200m`, `memory: 500Mi` |
| `kubectlConnector.containerResources` | kubectl connector container | `memory: 64Mi` | `memory: 256Mi` |
| `ebpfProfiler.containerResources` | eBPF profiler container | `cpu: 100m`, `memory: 256Mi`; 96Mi more with [OOM profiling](profiling.md#out-of-memory-profiles) | `memory: 640Mi`; 96Mi more with OOM profiling |
| `debuginfoProxy.containerResources` | debuginfo proxy container | `cpu: 10m`, `memory: 32Mi` | `memory: 128Mi` |

For every container above except the operator manager, `gomemlimit` is left empty by default and the operator derives it from the container's memory limit (about 80%, or about 60% for the kubectl connector, which also runs `kubectl` as a child process, and for the eBPF profiler, whose eBPF maps take kernel memory outside the Go heap).
For the three collector containers it additionally derives the internal `memory_limiter` thresholds, keeping `GOMEMLIMIT < memory_limiter soft limit < memory_limiter hard limit < memory limit`; keep their memory limit at or above the `500Mi` default to leave enough off-heap headroom.
Set `gomemlimit` explicitly only to override the derived value; for a collector it must stay below the derived soft limit, or the operator logs a warning.

The SignalControl collector only exists when SignalControl Edge is enabled.
Unlike the other two collectors it processes the Dash0-bound telemetry of the whole cluster, so its memory requirement scales with total telemetry volume rather than with per-node volume.
Its replica count is configured separately via `operator.collectors.signalControlCollectorReplicas` (default `2`).
When the tail-sampling reservoir of the Dash0SignalControl resource uses the disk type, the operator derives an `ephemeral-storage` request from its `maxDiskBytes` (unless an `ephemeral-storage` request is set explicitly).
The `ephemeral-storage` limit of the SignalControl collector container must be at least that derived value, even with an explicit request, since the reservoir counts towards the limit.
Otherwise, creating a Dash0SignalControl resource or changing its `sampling` or `components` is rejected.

Its replicas are distributed as evenly as possible over the cluster's availability zones and nodes: the operator sets `topologySpreadConstraints` with `maxSkew: 1` on `topology.kubernetes.io/zone` and on `kubernetes.io/hostname`.
Since `maxSkew` bounds the difference between the per-zone pod counts rather than the count itself, more replicas than zones simply means several replicas per zone, spread evenly; fewer replicas than zones means each replica gets its own zone.
Both constraints use `whenUnsatisfiable: ScheduleAnyway`, so they are a scheduling preference and never leave a replica unschedulable — in particular on clusters whose nodes carry no `topology.kubernetes.io/zone` label.
The operator also creates a `PodDisruptionBudget` with `maxUnavailable: 1` for this collector, so a node drain or cluster upgrade cannot take down more than one replica at a time.

**Set the replica count to at least the number of availability zones that run monitored workloads.**
The SignalControl collector's service is configured for zone-aware routing (see [SignalControl Edge](signal-control-edge.md#zone-aware-routing)), which only keeps traffic inside a zone that actually has a SignalControl collector pod.
With fewer replicas than zones, the uncovered zones keep sending across zone boundaries.
The operator logs a warning when it detects this.

The settings for `managerContainerResources`, `collectors.daemonSetCollectorContainerResources` and `collectors.deploymentCollectorContainerResources` are the ones that are most likely to require tuning.

Here is an example that overrides the resource settings for the operator manager and the DaemonSet collector:

```yaml
operator:
  managerContainerResources:
    requests:
      cpu: 100m
      memory: 192Mi
      ephemeral-storage: 500Mi
    limits:
      cpu: 1000m
      memory: 512Mi
      ephemeral-storage: 1Gi
    # approximately 80% of managerContainerResources.limits.memory; use MiB or GiB here (see https://pkg.go.dev/runtime#hdr-Environment_Variables).
    gomemlimit: 410MiB

  collectors:
    daemonSetCollectorContainerResources:
      requests:
        memory: 768Mi
      limits:
        memory: 768Mi
      # gomemlimit is left empty: the operator derives GOMEMLIMIT and the memory_limiter thresholds from the limit above.
```

> **Note:** Most of the operator's containers are Go processes whose `GOMEMLIMIT` ([the environment variable](https://pkg.go.dev/runtime#hdr-Environment_Variables), a soft memory limit for the Go runtime's garbage collector) is derived automatically from the container's memory limit when `gomemlimit` is left empty: the three collectors (which also derive their `memory_limiter` thresholds), the target-allocator, edge-proxy, agent0-connector, eBPF profiler, debuginfo proxy, configuration reloaders and filelog offset sync container.
> For these you normally adjust only the memory limit.
> The one exception is the operator manager (`managerContainerResources`), whose `gomemlimit` is set statically — whenever you raise or lower its memory limit, adjust its `gomemlimit` as well (about 80% of the limit).
> Note that `gomemlimit` uses different units than Kubernetes resource settings (`MiB`/`GiB` rather than `Mi`/`Gi`).

Changing Helm settings while the operator is already running requires a `helm upgrade`/`helm upgrade --reset-then-reuse-values`, or a sync of the changed values in ArgoCD or Flux, to take effect.

### Exporter Sending Queues

Every exporter of the collectors buffers telemetry in a sending queue while its export destination is slow or unavailable, and retries failed exports for up to five minutes.
By default, the capacity of each queue is 20% of the collector's `memory_limiter` soft limit, measured in protobuf-encoded bytes (for example 74 MiB for the default memory limit of `500Mi`).
When the queue of an exporter is full, the exporter rejects new data: OTLP clients receive a retryable error (`Unavailable: sending queue is full`) and resend the data later as far as their retry settings and buffers allow, the filelog receiver pauses reading log files and resends the data later, and other receivers (for example Prometheus scraping) drop it.

Each exporter has a separate queue per signal (traces, metrics, logs and profiles).
While Dash0 is unavailable, the queues of all signals fill at the same time, so the collector can reach its `memory_limiter` soft limit before the queues are full.
The `memory_limiter` then refuses incoming data for all exporters, and the receivers react to that in the same way as to a full queue.

To buffer longer outages, raise the memory limit of the collector containers; the queue capacity grows with it.
To set the queue capacity explicitly, use `operator.collectors.sendingQueueSizeMiB`, and make sure the memory limit leaves room for it: the in-memory representation of the queued telemetry is about 1.5 to 3.5 times larger than its encoded size.

The queue capacity also limits the size of a single request to the OTLP gRPC receivers (port 4317): a larger request would typically not fit into the queue, so the receiver rejects it (`ResourceExhausted`) before decoding it.
The receiver checks the request as it arrives, before processors drop parts of it (for example, telemetry from namespaces that are not monitored), so a request that would only fit after filtering is rejected as well.
The OTLP HTTP receivers (port 4318) accept requests of up to 20 MiB.

The queue capacity of the daemonset collector also limits the length of the log lines that the filelog receiver collects as one log record.
The container runtime writes long log lines to the log file in chunks of 16 KiB, which the filelog receiver joins again up to the maximum log record size; a longer log line is split into several log records.
The maximum log record size is 1/256 of the queue capacity, at least 100 KiB and at most 1 MiB, so that the requests of the filelog receiver fit into the queue.
With the default memory limit of `500Mi`, log lines of up to about 296 KiB are collected as one log record; from a memory limit of `1.5Gi` (or with `operator.collectors.sendingQueueSizeMiB` set to 256 or more), log lines of up to 1 MiB are collected as one log record, which is also the maximum size of a log record body that Dash0 accepts without truncating it.

This limit is a very conservative estimate: even a request with the maximum number of log records (about 200), all of them of the maximum size, fits into the queue.
There are two exceptions: queue capacities below about 25 MiB, for which the minimum of 100 KiB applies, and [custom transforms](configuration.md#monitoringresource.spec.transform) that enlarge log records considerably, for example by copying the parsed log body into attributes.
If such transforms process bursts of very long log lines, raise the memory limit of the daemonset collector, or set `operator.collectors.file_log.max_log_size` to a value below the derived limit.

If some log lines are longer than the derived limit, but such lines only occur occasionally, set `operator.collectors.file_log.max_log_size` instead of raising the memory limit:

```yaml
operator:
  collectors:
    file_log:
      max_log_size: 1MiB
```

The value is a number of bytes, optionally with a unit such as `KiB` or `MiB` (but not `Mi` or `M`).
Values above `1MiB` are reduced to `1MiB`.

> **Warning:** With a value above the derived limit, a burst of very long log lines can produce a request that is larger than the queue capacity.
> The filelog receiver retries such a request for up to five minutes and then drops it; in the meantime, it does not read any other pod logs on that node.
> If long log lines occur frequently or in bursts, raise the memory limit of the daemonset collector instead.

Exporters to backends other than Dash0 (`grpc` and `http` exports) do not retry failed exports, and drop exports that take longer than five seconds, see [Exporting to Multiple Backends](#exporting-to-multiple-backends).

The collectors report the state of their queues in their self-monitoring metrics: `otelcol_exporter_queue_size` and `otelcol_exporter_queue_capacity` (the fill level of the queue), `otelcol_exporter_enqueue_failed_*` (data rejected because the queue was full), `otelcol_exporter_send_failed_*` (data dropped after the retries were exhausted) and `otelcol_receiver_refused_*` (data that receivers could not hand over to the pipeline).

## Controlling On Which Nodes the Operator's Collector Pods Are Scheduled

### Allow Scheduling on Tainted Nodes

The operator uses a Kubernetes daemonset to deploy the OpenTelemetry collector on each node; to collect telemetry from that node and workloads running on that node.
If you use [taints](https://kubernetes.io/docs/concepts/scheduling-eviction/taint-and-toleration/) on certain nodes, Kubernetes will not schedule any pods there, preventing the daemonset collector pods to be present on these nodes.
You can allow the daemonset collector pods to be scheduled there by configuring tolerations matching your taints for the collector pods.
Tolerations can be configured as follows:

```yaml
operator:
  collectors:
    daemonSetTolerations:
    - key: key1
      operator: Equal
      value: value1
      effect: NoSchedule
    - key: key2
      operator: Exists
      effect: NoSchedule
```

In the same fashion, tolerations can also be configured for the Dash0 operator manager (Helm value `operator.tolerations`), the OpenTelemetry collector deployment for collecting cluster metrics (Helm value `operator.collectors.deploymentTolerations`), the SignalControl collector deployment (Helm value `operator.collectors.signalControlCollectorTolerations`), the OpenTelemetry target-allocator deployment (Helm value `operator.targetAllocator.tolerations`), the kubectl connector deployment (Helm value `operator.kubectlConnector.tolerations`), the eBPF profiler daemonset (Helm value `operator.ebpfProfiler.tolerations`) and the debuginfo proxy daemonset (Helm value `operator.debuginfoProxy.tolerations`).

Changing Helm settings while the operator is already running requires a `helm upgrade`/`helm upgrade --reset-then-reuse-values`, or a sync of the changed values in ArgoCD or Flux, to take effect.

### Preventing Operator Scheduling on Specific Nodes

All the pods deployed by the operator have a default node anti-affinity for the `dash0.com/enable=false` node label.
That is, if you add the `dash0.com/enable=false` label to a node, none of the pods owned by the operator will be scheduled on that node.

> **IMPORTANT:** This includes the daemonset that the operator will set up to receive telemetry from the pods, which might lead to situations in which instrumented pods cannot send telemetry because the local node does not have a daemonset collector pod.
> In other words, if you want to monitor workloads with the Dash0 operator and use the `dash0.com/enable=false` node anti-affinity, make sure that the workloads you want to monitor have the same anti-affinity:

```yaml
# Add this to your workloads
spec:
  affinity:
    nodeAffinity:
      requiredDuringSchedulingIgnoredDuringExecution:
        nodeSelectorTerms:
        - matchExpressions:
          - key: "dash0.com/enable"
            operator: "NotIn"
            values: ["false"]
```

### Custom Node Affinity

The node affinity for all pods deployed by the operator can be customized by setting the `nodeAffinity` field for the respective component.

```yaml
operator:
  nodeAffinity:
    requiredDuringSchedulingIgnoredDuringExecution:
      nodeSelectorTerms:
        - matchExpressions:
            - key: "a-custom-label"
              operator: "In"
              values: ["custom_value"]

  collectors:
    daemonSetNodeAffinity: <custom_node_affinity>
    deploymentNodeAffinity: <custom_node_affinity>
    signalControlCollectorNodeAffinity: <custom_node_affinity>

  targetAllocator:
    nodeAffinity: <custom_node_affinity>

  kubectlConnector:
    nodeAffinity: <custom_node_affinity>

  ebpfProfiler:
    nodeAffinity: <custom_node_affinity>

  debuginfoProxy:
    nodeAffinity: <custom_node_affinity>
```

### Adding Custom Labels and Annotations to the Collector Resources

Additional labels and annotations can be added to the collector resources, the target-allocator resource, the kubectl connector resource, and the eBPF profiler and debuginfo proxy resources managed by the operator, both to the workload objects (the daemonsets and the deployments) and to their pods.
These are merged with the labels and annotations the operator sets itself; the operator-managed entries always take precedence, so they cannot be overridden.

```yaml
operator:
  collectors:
    # labels/annotations for the daemonset collector
    daemonSetLabels:
      my-label: my-value
    daemonSetAnnotations:
      my-annotation: my-value
    daemonSetPodLabels:
      my-pod-label: my-value
    daemonSetPodAnnotations:
      my-pod-annotation: my-value

    # labels/annotations for the cluster-metrics-collector deployment
    deploymentLabels:
      my-label: my-value
    deploymentAnnotations:
      my-annotation: my-value
    deploymentPodLabels:
      my-pod-label: my-value
    deploymentPodAnnotations:
      my-pod-annotation: my-value

    # labels/annotations for the SignalControl collector deployment
    signalControlCollectorLabels:
      my-label: my-value
    signalControlCollectorAnnotations:
      my-annotation: my-value
    signalControlCollectorPodLabels:
      my-pod-label: my-value
    signalControlCollectorPodAnnotations:
      my-pod-annotation: my-value

  targetAllocator:
    # labels/annotations for the target-allocator deployment
    labels:
      my-label: my-value
    annotations:
      my-annotation: my-value
    podLabels:
      my-pod-label: my-value
    podAnnotations:
      my-pod-annotation: my-value

  kubectlConnector:
    enabled: true
    # [... other settings like serverAddress etc.]
    labels:
      my-label: my-value
    annotations:
      my-annotation: my-value
    podLabels:
      my-pod-label: my-value
    podAnnotations:
      my-pod-annotation: my-value

  ebpfProfiler:
    labels:
      my-label: my-value
    annotations:
      my-annotation: my-value
    podLabels:
      my-pod-label: my-value
    podAnnotations:
      my-pod-annotation: my-value

  debuginfoProxy:
    labels:
      my-label: my-value
    annotations:
      my-annotation: my-value
    podLabels:
      my-pod-label: my-value
    podAnnotations:
      my-pod-annotation: my-value
```

## Running the Cluster Metrics Collector With Multiple Replicas

The cluster-metrics-collector Deployment collects cluster-wide telemetry: Kubernetes infrastructure metrics, Kubernetes events and Kubernetes objects.
This telemetry must only be collected once per cluster, which is why the Deployment runs a single replica by default.
While that replica is unavailable, for example because its node is drained or removed by the cluster autoscaler and no other node has capacity for it yet, no cluster-wide telemetry is collected.

To keep collecting while a replica is unavailable, run more than one replica:

```yaml
operator:
  collectors:
    deploymentReplicas: 2
```

The same setting is available as `spec.components.deploymentCollector.replicas` in the `Dash0OperatorConfiguration` resource.

With more than one replica, the replicas elect a leader via a [Kubernetes lease](https://kubernetes.io/docs/concepts/architecture/leases/) in the operator namespace.
Only the leader collects, the other replicas are on standby and take over the lease when the leader becomes unavailable.
The operator also creates

- a role that allows the cluster-metrics-collector to manage its lease,
- a pod disruption budget that allows at most one replica to be unavailable at a time due to voluntary disruptions, like node drains, and
- topology spread constraints that prefer spreading the replicas across zones and nodes.

Things to consider before running more than one replica:

- Every replica, including the replicas on standby, requests the resources configured in `operator.collectors.deploymentCollectorContainerResources`.
- Taking over the lease takes up to 15 seconds after the leader has stopped.
  The leader also gives up its lease when it reloads its configuration, for example when monitoring is enabled for another namespace.
  No cluster-wide telemetry is collected while no replica holds the lease.
- A replica that takes over the lease sends the Kubernetes events that occurred since that replica has been started and that are still stored in the cluster, including events the previous leader has already sent.
- Due to a bug in the Kubernetes cluster receiver of the OpenTelemetry collector, a replica can keep collecting Kubernetes infrastructure metrics after it has lost the lease, which duplicates these metrics until that replica restarts.
  This can only affect a replica that acquired the lease right after starting, while no lease existed yet, for example when switching to more than one replica for the first time.
  To avoid this, restart the cluster-metrics-collector once after switching to more than one replica:

  ```console
  kubectl rollout restart deployment -n <operator-namespace> dash0-operator-cluster-metrics-collector-deployment
  ```

  The name of the Deployment depends on `operator.managedResourceNamePrefix`, or on the Helm release name if that is not set.

## Configuring Collector Host Ports

The OpenTelemetry collector DaemonSet managed by the operator uses the host ports 40317 for gRPC and 40318 for HTTP, for node-local traffic.
Different host ports can be configured via Helm by setting `operator.collectors.otlpGrpcHostPort` and `operator.collectors.otlpHttpHostPort`.

## Configuring Pod-Level sysctls for the Collector Pods (TCP Keepalive)

Pod-level [sysctls](https://kubernetes.io/docs/tasks/administer-cluster/sysctl-cluster/) can be applied to the collector pods via `operator.collectors.daemonSetSysctls` (for the daemonset collector), `operator.collectors.deploymentSysctls` (for the cluster-metrics-collector deployment) and `operator.collectors.signalControlCollectorSysctls` (for the SignalControl collector deployment).
All three default to being unset, so no sysctls are applied unless you configure them.

The primary use case is forcing TCP keepalive on the collector's network namespace.
On some environments the connection-tracking layer reaps idle established TCP connections after a relatively short timeout (for example, AWS Nitro v6 instance types such as `m8i`, `m8i-flex`, `r8i` and `c8i` reap them after 350 seconds).
The collector's self-monitoring connection is sparse and can idle longer than that; once the conntrack entry is reaped, the next config reload blocks on the export deadline and the collector pod is restarted.
Lowering the TCP keepalive interval below the conntrack idle timeout keeps the connection alive and avoids these restarts:

```yaml
operator:
  collectors:
    daemonSetSysctls:
      - name: net.ipv4.tcp_keepalive_time
        value: "240"
      - name: net.ipv4.tcp_keepalive_intvl
        value: "60"
      - name: net.ipv4.tcp_keepalive_probes
        value: "3"
    deploymentSysctls:
      - name: net.ipv4.tcp_keepalive_time
        value: "240"
      - name: net.ipv4.tcp_keepalive_intvl
        value: "60"
      - name: net.ipv4.tcp_keepalive_probes
        value: "3"
```

`net.ipv4.tcp_keepalive_time` is the idle time before the first keepalive probe is sent and must be lower than the environment's conntrack idle timeout (for example, below 350 seconds on AWS Nitro v6); `tcp_keepalive_intvl` and `tcp_keepalive_probes` only govern dead-peer detection.

This setting is opt-in for two reasons:

* The `net.ipv4.tcp_keepalive_*` sysctls are only considered _safe_ sysctls on Kubernetes 1.29 and later.
  On older clusters, or on clusters where the kubelet's `forbiddenSysctls` / a strict Pod Security Admission policy disallows them, the kubelet rejects these sysctls and the collector pods will fail to be scheduled.
* It changes the collector pod spec, which triggers a rollout of the collector pods.

Changing Helm settings while the operator is already running requires a `helm upgrade`/`helm upgrade --reset-then-reuse-values`, or a sync of the changed values in ArgoCD or Flux, to take effect.

## Configuring SELinux Options for the Collector DaemonSet

Pod-level [SELinux options](https://kubernetes.io/docs/tasks/configure-pod-container/security-context/) for the collector DaemonSet pods can be set via `operator.collectors.daemonSetSeLinuxOptions`.
The value is used as is for the pod's `spec.securityContext.seLinuxOptions`.
It is unset by default.
On OpenShift (`operator.openShift.enabled=true`), the operator uses the type `spc_t` unless this value is set, see [Notes on OpenShift](platform-specific.md#notes-on-openshift).
Setting it to `{}` removes the SELinux options.
Changing it changes the collector pod spec, which triggers a rollout of the collector DaemonSet pods.

```yaml
operator:
  collectors:
    daemonSetSeLinuxOptions:
      type: <selinux-type>
```

Changing Helm settings while the operator is already running requires a `helm upgrade`/`helm upgrade --reset-then-reuse-values`, or a sync of the changed values in ArgoCD or Flux, to take effect.

## Disable Self-Monitoring

By default, self-monitoring is enabled for the Dash0 operator as soon as you deploy a Dash0 operator configuration resource with exports.
That means, the operator will send self-monitoring telemetry to the configured Dash0 backend.
Disabling self-monitoring is available as a setting on the Dash0 operator configuration resource.
Dash0 does not recommend to disable the operator's self-monitoring.

Here is an example with self-monitoring disabled:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0OperatorConfiguration
metadata:
  name: dash0-operator-configuration-resource
spec:
  selfMonitoring:
    enabled: false
  exports:
    - # ... see configuration.md for details on the exports settings
```

For more details on self-monitoring, see [Self-Monitoring](configuration.md#self-monitoring).

## Exporting Data to Other Observability Backends

Instead of `spec.exports[].dash0` in the Dash0 operator configuration resource, you can also provide `spec.exports[].http` or `spec.exports[].grpc` to export telemetry data to arbitrary OTLP-compatible backends, or to another local OpenTelemetry collector.

Here is an example for HTTP:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0OperatorConfiguration
metadata:
  name: dash0-operator-configuration
spec:
  exports:
    - http:
        endpoint: ... # provide the OTLP HTTP endpoint of your observability backend here
        headers: # you can optionally provide additional headers, for example for authorization
          - name: X-My-Header
            value: my-value
        encoding: json # optional, can be "json" or "proto", defaults to "proto"
```

Here is an example for gRPC:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0OperatorConfiguration
metadata:
  name: dash0-operator-configuration
spec:
  exports:
    - grpc:
        endpoint: ... # provide the OTLP gRPC endpoint of your observability backend here
        headers: # you can optionally provide additional headers, for example for authorization
          - name: X-My-Header
            value: my-value
```

### Endpoint Formats for gRPC Exports

The `endpoint` of a `grpc` export can have one of the following formats:

| Format                  | Example                                     |
|-------------------------|---------------------------------------------|
| `host:port` (no scheme) | `otel-collector.observability:4317`         |
| `https://host:port`     | `https://otel-collector.observability:4317` |
| `http://host:port`      | `http://otel-collector.observability:4317`  |
| `dns:///host:port`      | `dns:///otel-collector.observability:4317`  |

### Configuring Other Backends Via Helm

The same exports can be configured via the Helm value `operator.exports`, which lets the operator create the operator configuration resource for you instead of applying it with `kubectl`.
The value is a list with exactly the structure of `spec.exports` shown above:

```yaml
operator:
  exports:
    - grpc:
        endpoint: ... # provide the OTLP gRPC endpoint of your observability backend here
        headers:
          - name: X-My-Header
            value: my-value
```

Setting `operator.exports` to a non-empty list makes the operator create the operator configuration resource at startup, just like `operator.dash0Export.enabled=true` does; see [Notes on Creating the Operator Configuration Resource Via Helm](configuration.md#notes-on-creating-the-operator-configuration-resource-via-helm).
For any setup with more than one export, we recommend configuring all exports via `operator.exports`, including the `dash0` export(s), so that all exports are defined in one place:

```yaml
operator:
  exports:
    - dash0:
        endpoint: ... # provide the OTLP gRPC endpoint of your Dash0 organization here
        authorization:
          secretRef:
            name: dash0-authorization-secret
            key: token
        apiEndpoint: ... # provide the API endpoint of your Dash0 organization here (becomes an entry of spec.dash0Api)
    - grpc:
        endpoint: ... # provide the OTLP gRPC endpoint of your observability backend here
```

Combining `operator.dash0Export.*` with `operator.exports` is also possible: the Dash0 export configured via `operator.dash0Export.*` comes first, followed by the exports listed in `operator.exports`.
Configuring a `dash0` export in `operator.exports` while `operator.dash0Export.enabled` is `true` is an error; use one of the two, not both.

The order matters for the operator's self-monitoring telemetry, which is only sent to the first export.
Self-monitoring is not supported for an `http` export with `encoding: json` and is silently disabled in that case.

Note that the values of `operator.exports` are rendered verbatim into a Kubernetes ConfigMap.
For header values that contain sensitive data, use `valueFrom.secretKeyRef` (see the next section) instead of a literal `value`.

SignalControl requires a Dash0 export with an auth token and is therefore not available with `http` or `grpc` exports alone.
Synchronizing dashboards, check rules, synthetic checks, views, notification channels, spam filters and signal-to-metrics rules does not depend on the exports, it needs a connection to the Dash0 API (`operator.dash0Export.apiEndpoint`, or `spec.dash0Api` in the operator configuration resource).

### Providing Header Values via a Kubernetes Secret

Header values often contain sensitive data, such as authorization tokens or API keys.
Instead of providing such a value directly via the `value` property, you can source it from a [Kubernetes secret](https://kubernetes.io/docs/concepts/configuration/secret/) by using the `valueFrom` property.
This way, the sensitive value does not have to be stored in plain text in the operator configuration (or monitoring) resource.

For each header, you have to provide exactly one of `value` or `valueFrom` (providing both, or neither, is a validation error).

The following example sources the value of the `Authorization` header from the key `api-key` of the secret `my-export-secret`:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0OperatorConfiguration
metadata:
  name: dash0-operator-configuration
spec:
  exports:
    - grpc:
        endpoint: ... # provide the OTLP gRPC endpoint of your observability backend here
        headers:
          - name: Authorization
            valueFrom:
              secretKeyRef:
                name: my-export-secret # the name of the Kubernetes secret
                key: api-key           # the key within the secret holding the header value
```

The secret has to exist in the namespace of the Dash0 operator (that is, the namespace the operator has been deployed to).
The `valueFrom.secretKeyRef` mechanism is supported for both `grpc` and `http` exports, and works the same way for header values provided via a Dash0 monitoring resource.
As a consequence, users who can write Dash0Monitoring resources can obtain the value of every secret in the operator namespace, see [Write Access to Dash0 Monitoring Resources](configuration.md#write-access-to-dash0-monitoring-resources).

### Exporting to Multiple Backends

Export to multiple backends is also supported.
The supplied backends can be either of the same type or of different types.
In the following example the telemetry would be sent to two different datasets in Dash0 (referenced by their dataset identifiers) and in addition to a gRPC endpoint:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0OperatorConfiguration
metadata:
  name: dash0-operator-configuration
spec:
  exports:
    - dash0:
        dataset: dataset-one
        endpoint: ingress... # TODO needs to be replaced with the actual value
        authorization:
          token: auth_... # TODO needs to be replaced with the actual value
    - dash0:
        dataset: dataset-two
        endpoint: ingress... # TODO needs to be replaced with the actual value
        authorization:
          token: auth_... # TODO needs to be replaced with the actual value
    - grpc:
        endpoint: ... # provide the OTLP gRPC endpoint of your observability backend here
```

For more details on configuring exports, see [Configuring the Dash0 Backend Connection](configuration.md#configuring-the-dash0-backend-connection).

The collectors hand the same telemetry to all exporters at once.
If one exporter rejects data because its queue is full, the collector reports the data as failed to its sender, although the other exporters have already accepted it.
OTLP clients and the filelog receiver then resend the data, so the export to Dash0 is held up and the other exporters receive the data again.
For that reason, exporters to backends other than Dash0 (`grpc` and `http` exports) do not retry failed exports: while such a backend is unavailable, the telemetry for it is dropped, and the export to Dash0 and to other backends continues unaffected.
This also applies when no Dash0 export is configured.

A backend that does not respond at all, instead of returning an error, still holds up each export until it times out.
To keep their queues draining in that case as well, exporters to backends other than Dash0 send 20 to 100 batches concurrently, depending on the queue capacity, and drop a batch that the backend has not accepted within five seconds.
A backend that is slow but healthy also loses the batches it takes longer than five seconds to accept.

While Dash0 is unavailable and the queues of the Dash0 exporters are full, the resent data can reach other backends more than once.

### Note regarding TLS when using arbitrary OTLP-compatible backends

#### gRPC

- By default, a secure connection is assumed, unless explicitly setting `insecure: true`, or when the `insecure` field is omitted and the endpoint URL starts with `http://`
- When using TLS, you can set `insecureSkipVerify: true` to disable the verification of the server's certificate chain, which can be useful when using self-signed certificates.

Here's an example using `insecureSkipVerify`:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0OperatorConfiguration
metadata:
  name: dash0-operator-configuration
spec:
  exports:
    - grpc:
        endpoint: ...             # provide the secure OTLP gRPC endpoint of your observability backend here
        insecureSkipVerify: true  # disables the verification of the server's certificate chain
```

Please note that it is a validation error to set both `insecure` and `insecureSkipVerify` explicitly to true at the same time, since `insecureSkipVerify` is only applicable when using TLS.

#### HTTP

- For HTTP, the connection security is automatically detected based on whether the endpoint URL starts with `http://` or `https://`
- When using TLS, you can set `insecureSkipVerify: true` to disable the verification of the server's certificate chain, which can be useful when using self-signed certificates.

#### Custom CA Certificates and Mutual TLS

If the certificate of the endpoint is signed by a private certificate authority, you can provide the CA certificate via `tls.ca`, so that the collectors verify the endpoint's certificate with it.
If the endpoint requires mutual TLS, provide a client certificate via `tls.cert` and its private key via `tls.key`; `cert` and `key` have to be provided together.
The CA certificate and the client certificate can be sourced from a secret (`secretKeyRef`) or a config map (`configMapKeyRef`), the private key only from a secret (`secretKeyRef`):

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0OperatorConfiguration
metadata:
  name: dash0-operator-configuration
spec:
  exports:
    - grpc:
        endpoint: ... # provide the OTLP gRPC endpoint of your observability backend here
        tls:
          ca:
            configMapKeyRef:
              name: my-ca-bundle # a config map holding the PEM-encoded CA certificate(s)
              key: ca.crt
          cert:
            secretKeyRef:
              name: my-client-cert # a secret holding the PEM-encoded client certificate and key
              key: tls.crt
          key:
            secretKeyRef:
              name: my-client-cert
              key: tls.key
```

The `tls` settings are available for `grpc` and `http` exports, both in the operator configuration resource (and the Helm value `operator.exports`) and in Dash0 monitoring resources.
The referenced secrets and config maps have to exist in the namespace of the Dash0 operator, also when they are referenced from a Dash0 monitoring resource in another namespace.

The `tls` settings are ignored for endpoints starting with `http://`, except for a `grpc` export with `insecure: false`, which uses TLS for such an endpoint.
For a `grpc` export, it is a validation error to combine `tls` with `insecure: true`.

The collectors read the CA certificate only when they start or apply a changed configuration.
When a referenced CA certificate changes, the operator restarts the collector pods of the daemonset and the cluster metrics collector deployment.
A changed client certificate and key are used without a restart: the collectors read them again for a new connection if they have last read them more than five minutes ago, connections that are already established keep using the previous client certificate.
This does not apply to the export that receives the self-monitoring telemetry, see [Self-Monitoring Telemetry](#self-monitoring-telemetry).
In both cases, the kubelet takes a while to update the files in the collector pods, see [Mounted ConfigMaps are updated automatically](https://kubernetes.io/docs/concepts/configuration/configmap/#mounted-configmaps-are-updated-automatically).
When `tls` settings are added or changed, or when exports with `tls` settings are reordered or removed, the operator replaces the collector pods.
Until a pod has been replaced, it sends the telemetry of an export either without certificates or with the certificates that it has mounted for the export at the same position before.

If a referenced secret or config map, or the referenced key in it, does not exist or is empty, if a CA certificate or client certificate is not PEM-encoded, or if the client certificate and the private key do not belong together, the operator logs an error.
For an export of the operator configuration resource, the operator does not apply any changes to the collectors until the problem has been fixed.
Collector pods that are created in the meantime, for example on a new node, do not start while a referenced secret, config map or key is missing.
Since the kubelet also updates the files in running collector pods, a collector that starts or restarts while a certificate or key is invalid fails to start, and running collectors fail to open new connections once they read an invalid client certificate and key.
For an export of a Dash0 monitoring resource, the telemetry of that namespace is sent to the exports of the operator configuration resource instead.

Keep the client certificate and its private key in one secret, for example a secret of type `kubernetes.io/tls`, and update both keys in one write.
When they are updated one after the other, the certificate and the key do not belong together in between, with the consequences described above.
For an export of a Dash0 monitoring resource, the operator additionally replaces the collector pods twice, once for each update.

#### Self-Monitoring Telemetry

For self-monitoring telemetry, `insecureSkipVerify` is only applied by the operator manager, for both `grpc` and `http` exports.
The OpenTelemetry collectors and other operator components send their self-monitoring telemetry with certificate verification, which fails if the certificate of the endpoint cannot be verified.

Self-monitoring telemetry uses the `tls` settings of the export it is sent to, that is, the first export of the operator configuration resource, with the same rules for endpoints starting with `http://` as described above.
The operator manager, the OpenTelemetry collectors and other operator components verify the certificate of the endpoint with the configured CA certificate and send the configured client certificate.

The OpenTelemetry collectors and other operator components read the certificates and the key for their self-monitoring telemetry only when they start.
When a referenced certificate or key changes, for example when the client certificate is renewed, the operator restarts all of them.
The operator manager applies the change without a restart.

If a certificate or the key cannot be used, for one of the reasons listed above, the operator logs an error, and the operator manager and the operator components other than the collectors do not send self-monitoring telemetry until the problem has been fixed.
The collectors are not updated in the meantime, as described above.

## Using a Container Image Registry Mirror

The chart pulls its images from `ghcr.io` by default.
If you mirror those images into a private registry or a pull-through cache, set `global.image.registry` once instead of overriding every `operator.*Image.repository` value:

```yaml
global:
  image:
    registry: "123456789012.dkr.ecr.eu-west-1.amazonaws.com/ghcr"
```

The chart replaces the leading `ghcr.io` of every image repository with that value and keeps the rest of the path, including the organization segment.
The example above yields images such as `123456789012.dkr.ecr.eu-west-1.amazonaws.com/ghcr/dash0hq/operator-controller:<tag>` and `123456789012.dkr.ecr.eu-west-1.amazonaws.com/ghcr/parca-dev/parca-agent:<tag>`.

Notes:

* An `operator.*Image.repository` that does not start with `ghcr.io` (for example `myreg.example.com/org/collector`) is used as is and is not affected by `global.image.registry`.
* Setting a repository explicitly to its default `ghcr.io/...` value cannot be told apart from leaving it unset, so it is not supported as a way to keep a single image on `ghcr.io` while a global registry is set.
* `global.image.registry` cannot be used on GKE Autopilot.
  The GKE Autopilot workload allowlists for the Dash0 workloads only accept the default `ghcr.io` image repositories, so GKE Autopilot would reject workloads pulled from another registry.
  The chart fails to render if both `global.image.registry` and `operator.gke.autopilot.enabled` are set.

## Related Documentation

* [Configuration](configuration.md) - Backend connections and namespace monitoring
* [Platform Specific](platform-specific.md) - Platform-specific notes including OPA and Kyverno compatibility
* [Installation](installation.md) - Installation guide
