# Profiling

This document covers profiling support in the Dash0 operator.

## Table of Contents

- [Enabling Profiling Support](#enabling-profiling-support)
- [Operator-managed eBPF profiler](#operator-managed-ebpf-profiler)
- [Collecting Profiles with the OpenTelemetry eBPF Profiler](#collecting-profiles-with-the-opentelemetry-ebpf-profiler)

## Enabling Profiling Support

The Dash0 operator can be configured to accept, process, and export [profiling data](https://opentelemetry.io/docs/specs/otel/profiles/) via OTLP.

To collect profiles, opt in to the [operator-managed eBPF profiler](#operator-managed-ebpf-profiler), which also enables
the profiling pipelines, or deploy the
[OpenTelemetry eBPF profiler](#collecting-profiles-with-the-opentelemetry-ebpf-profiler) separately.

To enable profiling support without the operator-managed eBPF profiler, set the `operator.profilingEnabled` Helm value
to `true`:

```console
helm install \
  --set operator.profilingEnabled=true \
  ... \
  dash0-operator \
  dash0-operator/dash0-operator
```

Alternatively, you can set `spec.profiling.enabled: true` directly on the `Dash0OperatorConfiguration` custom resource:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0OperatorConfiguration
metadata:
  name: dash0-operator-configuration-resource
spec:
  profiling:
    enabled: true
  # ... other settings
```

When profiling is enabled, you can use the same `spec.filter` and `spec.transform` settings on your `Dash0Monitoring` resources to filter and transform profiling data, just like for traces, metrics, and logs.
See [Filtering and Transforming Telemetry](configuration.md#filtering-and-transforming-telemetry) for details.

**Note:** [Namespace-specific exports](configuration.md#namespace-specific-exports-and-api-sync-overrides) (`spec.export` or `spec.exports` on a `Dash0Monitoring` resource) do not apply to profiling data.
Profiles from all namespaces are sent to the default export of the operator configuration (for example via the `operator.dash0Export` or `operator.exports` Helm values), including profiles from namespaces that have a namespace-specific export.
The reason is that the operator sends telemetry to namespace-specific exports via the routing connector of the OpenTelemetry collector, which does not support profiles.
When Signal Control is enabled, profiles are also exported directly from the collector DaemonSet, not via the Signal Control collector.

## Operator-managed eBPF profiler

Set `operator.ebpfProfilerEnabled: true` to let the operator deploy a Parca agent DaemonSet in the operator namespace.
Unless `operator.profilingEnabled` is set explicitly, the opt-in also enables the profiling pipelines. The chart
rejects this opt-in together with `operator.telemetryCollectionEnabled: false` or `operator.profilingEnabled: false`.
For a Helm-managed `Dash0OperatorConfiguration`, the opt-in sets `spec.profiling.ebpfProfiler.enabled: true`. If you
manage that resource yourself, set `spec.profiling.ebpfProfiler.enabled: true` there. If `spec.profiling.enabled` is
not set, the profiling pipelines follow that setting. Setting it together with `spec.profiling.enabled: false` is a
validation error.

### Agent image

The profiler defaults to `ghcr.io/parca-dev/parca-agent:v0.51.5`. This version is independent of the operator's
`appVersion`; enabling the profiler does not require an image override.

[Parca agent v0.51.2](https://github.com/parca-dev/parca-agent/releases/tag/v0.51.2) supports the separate
`--debuginfo-address` connection, multiple upload instructions through `supports_multiple_uploads`, and retries
indicated by `retry_required`. It also includes the startup and Go-label fixes from
[PR #3257](https://github.com/parca-dev/parca-agent/pull/3257): an unavailable debuginfo proxy does not prevent profile
sampling from starting, and Go labels remain available when Go symbolization is disabled. Version `v0.51.1` adds local
pod-UID discovery, retention of GPU/NVTX process identity until export, and external-label propagation across all OTLP
signals. Earlier versions do not provide the source marker needed by the collector's profiler routing. Version
`v0.51.2` also exposes PID namespace translation for environments with nested PID namespaces. Version `v0.51.4` links
samples to trace contexts from custom labels and prefers Go build IDs over debuginfo hashes. Starting with `v0.51.5`, the
agent uses the process resource attribution of the upstream OpenTelemetry eBPF profiler: it no longer derives
`service.name` from the process name, and `process.executable.name` is the executable's base name, such as `java`.

The image repository defaults to `ghcr.io/parca-dev/parca-agent`. The debuginfo proxy defaults to
`ghcr.io/dash0hq/debuginfo-proxy` with the chart's `appVersion`. Both `operator.ebpfProfilerImage` and
`operator.debuginfoProxyImage` accept `repository`, `tag`, `digest`, and `pullPolicy`; a digest takes precedence over a tag.
On GKE Autopilot, the workload allowlists only accept the default repositories, so only the tag or digest can be
changed there.
When `global.image.registry` is set, it replaces the leading `ghcr.io` of both repositories, see
[Using a Container Image Registry Mirror](advanced-configuration.md#using-a-container-image-registry-mirror).

### Out-of-memory profiles

The profiler can record the heap profile of a Go process when the kernel's out-of-memory killer is about to end it, and
export it with the other profiles. Only Go processes are covered. This is off by default. To switch it on, set
`operator.ebpfProfiler.enableOOMProfiling: true` in the Helm values, or set
`spec.profiling.ebpfProfiler.enableOOMProfiling: true` if you manage the operator configuration resource yourself.

With this setting, the agent runs as a supervised child of a small parent process, which reports an out-of-memory kill
of the agent itself. The parent and the agent each load their own eBPF maps for this, which together need about 80 MiB
of kernel memory. This memory is charged to the profiler container, but it is not part of the Go heap that `GOMEMLIMIT`
limits. The operator therefore adds 96Mi to the memory request and the memory limit of the profiler container, where
they are set, and derives `GOMEMLIMIT` from the configured limit without this addition. This applies to the default
resources (a request of 256Mi and a limit of 640Mi, which become 352Mi and 736Mi) and to resources you configure via
`operator.ebpfProfiler.containerResources` or `spec.components.ebpfProfiler.containerResources`.

An out-of-memory kill of the agent itself is only reported on nodes with cgroup v1, on cgroup v2 with Kubernetes before
1.28, or on cgroup v2 with Kubernetes 1.32 or later and the kubelet setting `singleProcessOOMKill: true`. Otherwise the
kubelet sets `memory.oom.group` on the profiler container, and the kernel ends the parent process together with the
agent. Profiles of other Go processes that the out-of-memory killer ends are reported either way.

The profiler's eBPF maps are kernel memory outside the Go heap, also without out-of-memory profiles, so the operator
derives `GOMEMLIMIT` for the profiler at about 60% of the memory limit, instead of the 80% it uses for most other
containers. The size of these maps doubles with each increment of `mapScaleFactor`; when you raise it, raise the memory
limit of the profiler as well.

### Node-local delivery

The profiler sends all its OTLP signals to the shared gRPC receiver on port 4317 of the collector DaemonSet instance
on its own node. The collector's existing Service uses `internalTrafficPolicy: Local`. The operator sets
`--metadata-external-labels=parca.agent=true`, which adds the string resource attribute `parca.agent: "true"` to the
profiler's exports. Before Kubernetes enrichment, the collector routes marked metrics, logs, and traces to a
resource-only pod-association pipeline. It associates workload telemetry using attributes such as `container.id` and
`k8s.pod.uid`, never the profiler's connection IP. Profiles already use resource-only pod association. Host/GPU
telemetry without a pod identity remains host-level and uses the default exports. Unmarked application telemetry
retains its existing pod association. No additional receiver or port is required.

The source-routing and eBPF processing pipelines are rendered only when the Helm opt-in and
`spec.profiling.ebpfProfiler.enabled` are true and `spec.profiling.enabled` is not `false`. The common processing
pipelines always drop marked profiler metrics, logs, and traces before Kubernetes enrichment. During collector enablement lag or agent shutdown, a
collector without the eBPF pipelines drops these signals instead of associating them with the profiler Pod.

The `parca.agent` attribute is reserved for profiler source routing, not authentication. Do not set a conflicting
value on workload resources; the agent preserves existing resource attributes over external-label defaults.

When debuginfo uploads are enabled, the operator also deploys the proxy as a DaemonSet and creates a Service with the
same policy. There is no proxy replica count to tune as the cluster grows.

The Services do not fall back to other nodes when a local endpoint is unavailable. Keep collector, profiler, and proxy
scheduling settings aligned so every profiled node has both local receivers, including any required tolerations. The
tolerations of the DaemonSet collector (`operator.collectors.daemonSetTolerations`) are not applied to the profiler and
the proxy; set them in `operator.ebpfProfiler.tolerations` and `operator.debuginfoProxy.tolerations` as well.

### Security and namespace ownership

The agent runs as root in a privileged container with `hostPID: true` and read-only host mounts of `/proc` and `/sys`.
Use a Linux kernel supported by the selected agent release. This gives the agent access to processes visible from the
node's PID namespace, not only to Kubernetes namespaces monitored by Dash0.

For nested PID namespaces, such as kind nodes, set the Helm value `operator.ebpfProfiler.pidNamespaceTranslationMode` to
`auto` (`spec.profiling.ebpfProfiler.pidNamespaceTranslationMode` if you manage the operator configuration resource
yourself). The operator passes this as `--pid-namespace-translation-mode=auto`; an image upgrade alone does not enable
translation. When the setting is omitted, the operator leaves the flag unset and the agent retains its `none` default.

The allowed modes are `none`, `auto`, `exact`, and `recursive`. `exact` collects processes in the agent's PID namespace;
`recursive` also includes descendant PID namespaces and requires kernel BTF. `auto` chooses recursive when supported,
otherwise exact. Workloads in descendant namespaces may therefore be absent when auto falls back to exact.

Create the operator namespace yourself. If your cluster enforces Pod Security Admission, its policy must permit these
privileges. For example, a cluster administrator can apply this label to an existing namespace:

```console
kubectl label namespace dash0-system pod-security.kubernetes.io/enforce=privileged --overwrite
```

The namespace and its labels are user-owned. The chart neither creates a namespace nor changes its security labels,
and installs no namespace-relabeling hooks. Review this policy with your cluster administrator before enabling profiling.

On OpenShift, also set `operator.openShift.enabled: true`. The chart creates a separate profiler SCC and a namespaced
SCC-use binding only when both options are enabled. Only the `<name-prefix>-ebpf-profiler` service account receives that
binding (`<name-prefix>` is `operator.managedResourceNamePrefix`, or the Helm release name if that is not set). The
collector SCC does not gain privileged-container or host-PID permissions.

### Debuginfo uploads

The debuginfo proxy is a trusted-network service, not a public endpoint. The operator manages a NetworkPolicy to restrict
access. Your cluster's CNI must enforce NetworkPolicy; creating the policy alone does not provide isolation on a CNI
that ignores it. Do not expose the proxy through an Ingress, LoadBalancer, or another untrusted network route.

Only Dash0 exports from the operator configuration receive debuginfo uploads. Other OTLP exports still receive profile
samples, but are not debuginfo upload destinations. With zero Dash0 exports, uploads and the proxy are disabled while
profile sampling continues. Set `spec.profiling.ebpfProfiler.debuginfo.uploadEnabled: false` globally on the
`Dash0OperatorConfiguration` to disable uploads and the proxy even when Dash0 exports exist.

The operator skips debuginfo destinations with malformed endpoints or missing authorization and logs a warning with
the export index. Valid destinations still receive uploads. If no valid destinations remain, it disables uploads and
removes the proxy while profile sampling continues.

The proxy DaemonSet rolls one node at a time with `maxSurge: 0` so old and new configurations do not serve requests on
the same node concurrently. Credential and mode changes invalidate upload routes. Updates can interrupt in-flight
uploads, which the agent can retry. Proxy updates are not zero-downtime updates on the affected node.

When removing the proxy, the operator waits for its DaemonSet and Pods to disappear before removing its NetworkPolicy
and other dependencies. A stuck terminating Pod keeps this protection in place until termination completes.

### Sampling and workload customization

The default CPU sampling frequency is 19 Hz. `offCPUThreshold` defaults to the fraction `0`,
`probabilisticSampling.interval` to `1m`, `probabilisticSampling.threshold` to the integer `100`, and
`enableErrorFrames` to `false`. Native tracing is always enabled. The default `tracers` list is
`python,hotspot,php,ruby,perl,v8,dotnet,beam,luajit,labels,cuda`, including CUDA GPU tracing. An explicit list replaces
these defaults; `all` is also allowed as an explicit choice. The agent always uses local metadata and OTLP profile
export, with Go symbolization disabled. Its service account does not need Kubernetes API permissions, and its pod
disables service account token automounting.

The operator leaves OTLP logging, GPU metrics, and GPU NVTX at the agent's enabled defaults. The default image is
`ghcr.io/parca-dev/parca-agent`, which includes GPU metrics support, not `parca-agent-static`. GPU metrics require
NVIDIA hardware, its driver, and the NVML library `libnvidia-ml` inside the agent container. The profiler container sets
`NVIDIA_VISIBLE_DEVICES=all` and `NVIDIA_DRIVER_CAPABILITIES=utility`, which the
[NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/) runtime uses to
mount the node's driver libraries into the container. The managed Pod does not request GPU devices or select a
RuntimeClass, so this requires the NVIDIA runtime to be the node's default container runtime; other runtimes ignore
these variables, and the agent then starts without GPU metrics. While it runs, the agent keeps the GPU device files
open, which prevents the NVIDIA kernel module from being unloaded. Driver upgrades that unload the module on a running
node, such as those of the [NVIDIA GPU Operator](https://docs.nvidia.com/datacenter/cloud-native/gpu-operator/latest/)
with a containerized driver, evict only Pods that request GPU devices, so they do not evict the profiler and the
upgrade blocks. Remove the profiler from a node before you upgrade its driver, for example with a `nodeAffinity` on
`operator.ebpfProfiler`. CUDA tracing does not depend on the library. To exclude CUDA tracing, configure a non-empty
`tracers` list without `cuda` or `all`. When `offCPUThreshold` is unset or zero, the operator omits
`--off-cpu-threshold` entirely.

Configure these settings under `spec.profiling.ebpfProfiler` on the `Dash0OperatorConfiguration`. Customize resources,
scheduling and metadata of the profiler and the proxy separately with the Helm values `operator.ebpfProfiler` and
`operator.debuginfoProxy`, rather than changing the operator manager's resources or scheduling settings. Both accept
`containerResources` (including `gomemlimit`), `labels`, `annotations`, `podLabels`, `podAnnotations`, `tolerations`,
`nodeAffinity` and `priorityClassName`. A setting in `spec.components.ebpfProfiler` or `spec.components.debuginfoProxy`
of the `Dash0OperatorConfiguration` replaces the respective Helm value as a whole. Empty labels, annotations,
tolerations or priority class names keep the Helm value.

### Configuration example

For persistent customization, manage the operator configuration yourself. Do not set `operator.exports`, and leave
`operator.dash0Export.enabled: false`. Helm-managed operator configurations are overwritten from Helm settings on
operator startup, so manual sampling changes to that resource would not persist.

Use these Helm values. The default agent image is `ghcr.io/parca-dev/parca-agent:v0.51.5`:

```yaml
operator:
  ebpfProfilerEnabled: true
  dash0Export:
    enabled: false
  exports: []
  # On OpenShift, also set openShift.enabled: true.

  # Optional: resources and scheduling of the profiler and the proxy, for example for nodes with a taint.
  ebpfProfiler:
    containerResources:
      limits:
        memory: 1Gi
    tolerations:
      - key: dedicated
        operator: Exists
        effect: NoSchedule
  debuginfoProxy:
    tolerations:
      - key: dedicated
        operator: Exists
        effect: NoSchedule
```

Create this operator configuration and provision `dash0-authorization` in the operator namespace. Replace the Dash0
endpoint and dataset with your own values. The generic gRPC export illustrates a destination that receives samples
but never debuginfo; omit it if you only export to Dash0.

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0OperatorConfiguration
metadata:
  name: dash0-configuration
spec:
  exports:
    - dash0:
        endpoint: ingress.YOUR_REGION.dash0.com:4317
        dataset: default
        authorization:
          secretRef:
            name: dash0-authorization
            key: token
    - grpc:
        endpoint: another-collector.example.com:4317
  profiling:
    enabled: true
    ebpfProfiler:
      enabled: true
      cpuSamplingFrequency: 19
      offCPUThreshold: 0.1
      tracers: [python, hotspot, php, ruby, perl, v8, dotnet, beam, luajit, labels, cuda]
      probabilisticSampling:
        interval: 1m
        threshold: 25
      enableErrorFrames: false
      mapScaleFactor: 0
      logLevel: info
      debuginfo:
        uploadEnabled: true
        maxConcurrentUploads: 25
        queueSize: 4096
```

The integer `threshold` accepts values from 1 to 100 and passes directly to the agent's
`--profiling-probabilistic-threshold` flag. At each interval, the profiler draws a random integer from 0 to 99 and
samples when it is less than `threshold`. Setting `threshold: 25` enables CPU sampling in 25% of intervals on average;
`threshold: 100` keeps it always active. This setting does not affect off-CPU sampling. `offCPUThreshold` is a separate
fraction from 0 to 1; set it to 0 to disable off-CPU sampling.

Disabling the Helm opt-in sets `DASH0_EBPF_PROFILER_ENABLED=false` explicitly so the operator can remove its managed
profiler resources. Namespace-scoped management permissions remain available for cleanup, including NetworkPolicies.

## Collecting Profiles with the OpenTelemetry eBPF Profiler

Since the standard OpenTelemetry auto-instrumentation agents do not yet emit OTLP profiles, a separate profiling agent is needed to generate profiling data, like the [OpenTelemetry eBPF profiler](https://github.com/open-telemetry/opentelemetry-ebpf-profiler).

The eBPF profiler is distributed as a specialized OpenTelemetry Collector (`otelcol-ebpf-profiler`) that includes a `profiling` receiver.
It runs as a privileged DaemonSet with host PID access, since it relies on eBPF to collect stack traces from all processes on the node.

Below is an example of deploying the eBPF profiler to send profiles to the Dash0 operator's collector:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: ebpf-profiler-config
  namespace: dash0-system  # same namespace as the operator
data:
  config.yaml: |
    receivers:
      profiling:

    exporters:
      otlp/collector:
        endpoint: ${name-prefix}-opentelemetry-collector-service.${namespace-of-the-dash0-operator}.svc.cluster.local:4317
        # The operator's OTLP receiver listens on plain-text gRPC (no TLS), so the exporter must
        # be configured accordingly. Without this, the gRPC exporter defaults to requiring TLS.
        tls:
          insecure: true

    service:
      telemetry:
        logs:
          level: info
      pipelines:
        profiles:
          receivers: [profiling]
          exporters: [otlp/collector]
---
apiVersion: apps/v1
kind: DaemonSet
metadata:
  name: ebpf-profiler
  namespace: dash0-system  # same namespace as the operator
  labels:
    app: ebpf-profiler
spec:
  selector:
    matchLabels:
      app: ebpf-profiler
  template:
    metadata:
      labels:
        app: ebpf-profiler
    spec:
      hostPID: true
      containers:
        - name: ebpf-profiler
          image: otel/opentelemetry-collector-ebpf-profiler:0.148.0
          args:
            - --config=file:/etc/otelcol/config.yaml
            - --feature-gates=service.profilesSupport
          securityContext:
            privileged: true
          volumeMounts:
            - name: config
              mountPath: /etc/otelcol
            - name: proc
              mountPath: /proc
              readOnly: true
            - name: sys
              mountPath: /sys
              readOnly: true
      volumes:
        - name: config
          configMap:
            name: ebpf-profiler-config
        - name: proc
          hostPath:
            path: /proc
        - name: sys
          hostPath:
            path: /sys
```

Replace `${name-prefix}` with the value of `operator.managedResourceNamePrefix`, or with the Helm release name if that
is not set, and `${namespace-of-the-dash0-operator}` with the namespace of the operator.

The eBPF profiler requires:

* Linux kernel 5.4 or later.
* The container must run as privileged (or with `CAP_SYS_ADMIN`, `CAP_PERFMON`, and `CAP_BPF` capabilities).
* `hostPID: true` to observe processes running on the node.
* Access to `/proc` and `/sys` from the host.

Once both profiling support in the operator and the eBPF profiler DaemonSet are deployed, profiling data will flow from the eBPF profiler through the operator's collector pipelines (including processors like `k8s_attributes` for Kubernetes metadata enrichment) and on to the configured backend.

## Related Documentation

- [Configuration](configuration.md) - Configuration options including filtering and transforming telemetry
- [Installation](installation.md) - Installation guide
