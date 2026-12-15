# Dash0 Synthetics Worker (Private Locations)

The synthetics-worker runs Dash0 synthetic checks from inside your own Kubernetes cluster, so that checks can reach
internal services that Dash0's public locations cannot. It dials outbound only (no inbound ports are opened), polls
Dash0 for work, and executes synthetic checks against a Dash0-issued *private location*.

A cluster can shard checks across multiple Dash0 private locations: each private location is configured as one
*instance*, and the operator runs one Kubernetes Deployment per instance.

## Quickstart

Enabling the synthetics-worker takes two steps: turning the feature flag on in the Helm chart, and configuring at
least one instance in `spec.syntheticsWorker.instances` of the `Dash0OperatorConfiguration` resource.

1. Install or upgrade the Helm chart with the feature enabled and the Dash0 synthetics backend address set:

   ```shell
   helm upgrade --install dash0-operator dash0-operator/dash0-operator \
     --namespace dash0-system \
     --set operator.syntheticsWorker.enabled=true \
     --set operator.syntheticsWorker.serverAddress=ingress.<cell>.dash0.com:443
   ```

   The exact `serverAddress` for your organization is shown in the Dash0 UI when you create a private location.

   If the Helm chart manages the `Dash0OperatorConfiguration` resource (see step 2), this command fails without
   instances; provide `operator.syntheticsWorker.instances` in the same `helm upgrade` instead.

2. Configure at least one instance. Store the authorization token in a Kubernetes secret in the operator's namespace
   and reference it via `authorization.secretRef`; a literal `authorization.token` is also accepted.

   If you manage the `Dash0OperatorConfiguration` resource yourself, add the instances to it:

   ```yaml
   apiVersion: operator.dash0.com/v1alpha1
   kind: Dash0OperatorConfiguration
   metadata:
     name: dash0-operator-configuration-resource
   spec:
     # ... your existing exports, etc. ...
     syntheticsWorker:
       instances:
         - locationId: my-cluster-location
           authorization:
             secretRef:
               name: dash0-synthetics-worker-token
               key: token
   ```

   If the Helm chart manages the resource (`operator.dash0Export.enabled=true` or a non-empty `operator.exports`, see
   [Notes on Creating the Operator Configuration Resource Via Helm](configuration.md#notes-on-creating-the-operator-configuration-resource-via-helm)),
   provide the instances via the Helm value `operator.syntheticsWorker.instances` instead. The operator manager writes
   them to `spec.syntheticsWorker.instances` and applies changes on `helm upgrade` without a restart. The installation
   fails if the synthetics-worker is enabled without instances in this mode, and if `operator.syntheticsWorker.instances`
   is set while the chart does not manage the resource.

   ```yaml
   operator:
     syntheticsWorker:
       enabled: true
       serverAddress: ingress.<cell>.dash0.com:443
       instances:
         - locationId: my-cluster-location
           authorization:
             secretRef:
               name: dash0-synthetics-worker-token
               key: token
   ```

   `locationId` identifies which Dash0 private location this instance serves checks for, and is also used to derive
   the names of the Kubernetes resources the operator creates for it. It must be unique within `instances`.

Please refer to
[operator_configuration_types.go](https://github.com/dash0hq/dash0-operator/blob/main/api/operator/v1alpha1/operator_configuration_types.go)
for the full `SyntheticsWorker`/`SyntheticsWorkerInstance` schema, including per-instance `replicas`, `resources`,
`nodeAffinity` and `tolerations`.

## How it works

For each configured instance, the operator creates one Deployment in the operator's own namespace. All instances run
with one shared ServiceAccount, `<prefix>-synthetics-worker-sa`, which the operator creates as well. The
authorization token is passed to the pod as an environment variable, either from the literal `authorization.token`
value or, via `authorization.secretRef`, from a Kubernetes secret — the operator never reads that secret itself;
Kubernetes substitutes it into the pod's environment directly.

Every instance's NodeAffinity defaults to the same node selection used by the operator's other workloads (excluding
nodes labeled `dash0.com/enable=false`, and requiring `kubernetes.io/os=linux`) unless you set `nodeAffinity`
explicitly on that instance.

## Browser Checks

By default, an instance runs HTTP checks only. To let an instance run browser checks as well, enable them chart-wide
and then for each instance:

```shell
helm upgrade --install dash0-operator dash0-operator/dash0-operator \
  --namespace dash0-system \
  --set operator.syntheticsWorker.enabled=true \
  --set operator.syntheticsWorker.serverAddress=ingress.<cell>.dash0.com:443 \
  --set operator.syntheticsWorker.browserChecks.enabled=true
```

```yaml
spec:
  syntheticsWorker:
    instances:
      - locationId: my-cluster-location
        authorization:
          token: auth_...
        browserChecks:
          enabled: true
          slots: 2
```

`slots` is the number of browser checks one pod runs at the same time, from 1 to 63 (default 2). The operator rejects
`browserChecks.enabled: true` on an instance while `operator.syntheticsWorker.browserChecks.enabled` is `false`.

An instance with browser checks differs from an HTTP-only instance in these ways:

- **Capabilities.** The worker container adds `SETUID`, `SETGID` and `KILL` and still drops all other capabilities.
  The worker runs the browser and every concurrent check as a Linux user of its own, so that one check cannot read
  another check's data. `allowPrivilegeEscalation` stays `false`.
- **Memory-backed volumes.** The pod mounts `emptyDir` volumes with `medium: Memory` at `/tmp` (768 MiB) and
  `/dev/shm` (1 GiB). The root file system stays read-only. Memory-backed volumes count against the container's
  memory limit.
- **Default resources.** The operator derives default resources from `slots`: a CPU request of 100m plus 1500m per
  slot, and a memory request and limit of 200 MiB plus 300 MiB per slot plus the 1.75 GiB of the two volumes. It sets
  no CPU limit. If you set `resources`, the operator merges them into these defaults per resource: a value you set
  replaces the default, and `-1` removes the default. A default request above a limit you set is lowered to it, and a
  default limit below a request you set is raised to it. Leave room for the volumes in the memory limit.

On OpenShift (`operator.openShift.enabled=true`), the chart creates the SecurityContextConstraints
`<prefix>-synthetics-worker`. It is `restricted-v2` plus exactly the three capabilities above, and the chart grants it
to the shared ServiceAccount only. The operator pins pods with browser checks to it with the
`openshift.io/required-scc` annotation. OpenShift may admit HTTP-only instances with this SCC as well, since they
share the ServiceAccount; they request no capabilities and run with none.

On GKE Autopilot (`operator.gke.autopilot.enabled=true`), the workload allowlist of the synthetics-worker allows the
three capabilities and the two volumes above. GKE Autopilot raises the memory request and limit to its minimum ratio of
memory to CPU, for example from 2.5 GiB to 3.1 GiB for the default of 2 slots.

## Opting Out

Two independent opt-outs exist:

- **Per-cluster, at runtime:** set `spec.syntheticsWorker.enabled: false` on the `Dash0OperatorConfiguration`
  resource. The operator removes every synthetics-worker Deployment and ServiceAccount it manages. Re-enabling (or
  removing the field, since it defaults to `true`) redeploys them.
- **At the Helm level:** set `operator.syntheticsWorker.enabled=false` and run `helm upgrade`. This disables the
  feature chart-wide; note that the Helm chart does not remove already-deployed synthetics-worker resources on its
  own when you flip this flag — uninstall and reinstall the operator if you need them removed immediately.

## Status

The operator reports the aggregate and per-instance state on `Dash0OperatorConfiguration.status.syntheticsWorker`:
`deployed`/`reason`/`message` for whether every instance was successfully created or updated, and `ready`/`readyReason`
for whether every instance has all of its desired replicas ready. `status.syntheticsWorker.instances` breaks both down
per `locationId`.

## Limitations

- **Fixed image repository on GKE Autopilot.** The GKE Autopilot workload allowlist only accepts the default image
  repository `ghcr.io/dash0hq/dash0-synthetics-worker`, so only the tag or digest of `operator.syntheticsWorkerImage`
  can be changed there.

## Related Documentation

* [Configuration](configuration.md) - Backend connections and operator configuration basics
* [Advanced Configuration](advanced-configuration.md) - Node affinity, tolerations, and resource tuning
* [Platform Specific](platform-specific.md) - GKE Autopilot and other platform notes
