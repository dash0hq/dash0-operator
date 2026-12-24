# Dash0 SignalControl Edge

SignalControl Edge (SCE) processes observability data inside your own Kubernetes cluster to cut egress cost.
In order to achieve that, the operator wires a set of custom Dash0 components into the OpenTelemetry collector pipelines:
- tail-sampling drops ordinary/repetitive traces while keeping the ones that matter e.g., errors, fixed percentage, or based on custom criteria via OTTL
- RED (Rate, Errors, Duration) metrics are generated from spans before sampling so your dashboards stay accurate
- signal-to-metrics derives metrics from logs and traces - like RED metrics, this happens before sampling to keep metrics accurate
- spam filters that are evaluated in-cluster to reduce egress costs
- the transformation rules configured in Dash0 are applied in-cluster, before telemetry leaves the cluster
- the metric recorder emits operational counters from in-cluster components - currently the volume dropped by the spam filter - so you keep visibility into filtered data without shipping the raw signals.
  It also carries the SignalControl metering counters, which are classified internal: they are not billed at ingest and do not appear in your telemetry
- the operation processor derives useful attributes and normalizes high-cardinality attributes
- log enrichment applies centrally learned log patterns, setting the OTLP severity, a normalized message and the matched pattern on each log record (opt-in)
- cardholder data redaction masks payment card numbers and removes card verification codes, track data and PIN blocks before telemetry leaves the cluster (opt-in)
- load reporting tells an ORCA-aware load balancer in front of the SignalControl collector, such as Envoy, how busy each collector pod is, so it sends less telemetry to the busier ones (opt-in)

Tail-sampling decisions that require cross-collector coordination are made by the Dash0 Decision Maker (SaaS-side).
Sampling rules, spam filters, and signal-to-metrics rules are configured in Dash0, either in the Dash0 UI, through the API, the CLI or Terraform, or as Kubernetes custom resources that the operator syncs to the Dash0 backend.
The SignalControl Edge components receive the rules of the datasets that the auth token of the first Dash0 export of the operator configuration resource can access.

## Quickstart

Enabling SignalControl Edge takes two steps: turning the feature flag on in the Helm chart, and creating a `Dash0SignalControl` resource to configure it.

The Helm flag controls whether the operator is given the SCE collector image, and whether the `Dash0SignalControl` and `Dash0SamplingRule` CRDs will be installed in the cluster.
It is set to `false` by default to ensure that without explicitly enabling it, there are zero changes to clusters of customers not using SCE.

The `Dash0SignalControl` resource configures the individual SCE components.
Please refer to [dash0signalcontrol_types.go](https://github.com/dash0hq/dash0-operator/blob/main/api/operator/v1alpha1/dash0signalcontrol_types.go) for all available configuration fields and their defaults.

SignalControl Edge builds on top of the standard operator setup, so if you are new to the Dash0 operator, please read the [Helm chart README](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/README.md) first.

SignalControl Edge only acts on telemetry destined for Dash0, so the operator must have a default Dash0 exporter configured; without one, SCE has no effect.
A few export constraints apply in the current beta: multi-organization exporters are not supported, and tail-sampling is applied only to the first Dash0 exporter/dataset of each namespace — configuring multiple Dash0 exporters/datasets within a single namespace is not supported for sampling.

Because tail-sampling makes a single keep-or-drop decision for an entire trace, we recommend to ensure all spans of a given trace are routed to the same dataset.
When the spans of a trace are split across multiple namespaces and sampling is only applied to some of them, it might result in orphaned spans in Dash0.

To enable SignalControl Edge, the only additional required Helm setting is `operator.signalControl.enabled`:

```yaml
operator:
  signalControl:
    enabled: true
```

The SCE components do not run in the per-node collector.
Instead, the operator deploys a dedicated **SignalControl collector** (a Deployment plus a Service in the operator namespace) that receives the Dash0-bound telemetry of the other two collectors, applies SignalControl Edge and exports to Dash0.
Sizing therefore applies to that workload rather than to every node: it defaults to two replicas with 1Gi of memory each (`operator.collectors.signalControlCollectorReplicas` and `operator.collectors.signalControlCollectorContainerResources`).
Because tail-sampling buffers traces in memory while decisions are pending, raise the memory limit for clusters with high trace volume.

Once the helm install or upgrade has completed, the next step is to create a `Dash0SignalControl` resource.
Note that this resource is a singleton: only one instance may exist per cluster.

Since every component except log enrichment, cardholder data redaction and load reporting (including its out-of-band stream) defaults to enabled, a minimal resource with an empty spec turns on the full SCE pipeline, including the Edge Proxy (recommended whenever you run more than one collector instance):

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SignalControl
metadata:
  name: dash0-signal-control
spec: {}
```

After creating this resource, you should now see two new components in the operator namespace — the SignalControl collector and the edge proxy — and if you inspect the SignalControl collector's config map, you will see the SCE components.
The per-node collector's config map instead contains an `otlp/signal-control-collector` exporter.

As a test, you can define a `Dash0SamplingRule` resource.
Sampling rules are namespaced, and the operator only synchronizes a rule if its namespace has a `Dash0Monitoring` resource.
The namespace selects the Dash0 dataset the rule is synchronized to, and the rule then applies to that whole dataset, not only to the traces from its namespace.
The probabilistic rule below keeps 10% of all traces and is evaluated locally in the collector, without involving the Decision Maker:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SamplingRule
metadata:
  name: sample-10-percent
spec:
  enabled: true
  display:
    name: Sample 10% of all traces
  conditions:
    kind: probabilistic
    spec:
      rate: "0.1"
```

## How it works

SignalControl Edge does not replace the collector's normal processing — it runs after it.
Telemetry first passes through the standard collector processors (resource detection, Kubernetes attributes, and so on) in the per-node collector, which then forwards everything destined for Dash0 to the SignalControl collector over OTLP.
That collector applies the SignalControl Edge components and exports to Dash0.
Telemetry destined for a non-Dash0 exporter never leaves the per-node collector and is unaffected.
The regular collection behavior stays unchanged; the egress-reduction logic is layered on top.

Concentrating the SCE components in one workload means the tail-sampling reservoir, the RED-metrics pre-aggregation and the settings polling happen once per cluster rather than once per node.

### Metering

SignalControl usage is metered inside your cluster.
The operator wires a `dash0metering` processor into every SignalControl collector pipeline that runs a SignalControl component, ahead of that component, and drains the counters to Dash0 on their own pipeline.
There is nothing to configure.

Two consequences are worth knowing:

- **Once Dash0 enables enforcement for your organization, a SignalControl component only acts on telemetry that metering marked.**
  Until then the components act on unmarked telemetry too.
  Enforcement governs the components, not the counting — metering counts in both states.
- **The usage of a namespace that exports to several Dash0 datasets is attributed to its first dataset.**
  The collector duplicates that namespace's telemetry across the dataset branches but counts it in one of them only, which is what keeps the same telemetry from being billed twice.

The collector checks its own metering configuration at startup and logs a warning per problem it finds, each naming a rule such as `capability-without-metering`.
If you are using namespaced exporters, two of them are expected here and can be ignored.
The first is `duplicate-counting-instance`, naming the counting pipelines that share a routing connector — the default branch and the first dataset branch of each namespace.
It appears once per signal whose SignalControl pipelines carry metering: traces always, metrics with the spam filter or transformation rules on, logs with the spam filter, signal-to-metrics or transformation rules on.

It is a false positive.
The rule groups pipelines by the receiver they share and assumes each of them receives a copy of everything that receiver emits.
The pipelines it names here sit on *different routes* of that connector, and the routes are mutually exclusive: a resource is routed by its namespace, or to the default branch when no namespace matches, never both.
Nothing is counted twice. (Within a single route the connector does deliver to every pipeline of that route, which is how a namespace with several datasets gets a copy per dataset — and why only the first of those branches counts.)

The second is `transform-dataset-mismatch`, which appears with tail sampling and transformation rules on, when a namespace exports to a different dataset than the default branch.
It names a `dash0transform` processor whose dataset differs from the dataset of an exporter its telemetry reaches.
This is a false positive for the same reason: all sampled traces pass one routing connector, and the rule follows each of its routes, although every trace takes only the route of its own branch and reaches only that branch's exporters.

### Log enrichment

Log enrichment applies centrally learned log patterns in-cluster.
Two processors run in the SignalControl collector's logs pipeline: `dash0logparser` applies the learned patterns to set the OTLP severity and a normalized `dash0.log.message`, and `dash0loggrouping` tags each record with the `dash0.log.pattern` it matched and the values it extracted as `dash0.log.attribute.*`.
As in Dash0, both run after signal-to-metrics and before the post-filter step of the spam filter: spam-filter rules can match on the pattern and severity that enrichment adds, while signal-to-metrics rules cannot use them.

The patterns are learned by Dash0 and polled back into the cluster at runtime: in direct mode the `dash0settingsonedge` extension fetches them; when the Edge Proxy is enabled they ride the proxy's settings stream instead.
Either way, pattern changes take effect without redeploying the collector.

Log enrichment is off by default.
To turn it on, set `spec.logEnrichment.enabled: true` on the `Dash0SignalControl` resource:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SignalControl
metadata:
  name: dash0-signal-control
spec:
  logEnrichment:
    enabled: true
  # ... other settings
```

The pattern refresh interval and the two cache expirations under `spec.logEnrichment` are optional; they are listed with all other fields and their defaults in the field reference linked in the [Quickstart](#quickstart).

### Transformation rules

The `dash0transform` processor applies the transformation rules configured in Dash0 to spans, metric data points and log records inside the cluster.
You can create the rules in Dash0 or as [`Dash0TelemetryTransformationRule` resources](managing-dash0-resources.md#managing-telemetry-transformation-rules), which the operator syncs to Dash0.
The collector fetches them at runtime together with the other settings, so rule changes take effect without redeploying the collector.
Each dataset branch applies the rules of the dataset it exports to.
When the exports of the operator configuration go to more than one dataset, the collector does not apply transformation rules to telemetry from namespaces without their own export.
Dash0 applies each dataset's rules to that telemetry after ingestion.

Telemetry that the processor handled is marked as such, and Dash0 does not apply the rules a second time.

The processor runs where Dash0 runs it: after the pre-filter step of the spam filter and redaction, and before signal-to-metrics and RED metrics are derived.
The traces and logs pipelines of the SignalControl collector run the processors in this order:

1. `dash0metering`
2. `dash0filter`, pre-filter step (with the spam filter on)
3. `dash0redaction` (with cardholder data redaction on)
4. `dash0transform`
5. `dash0resource`
6. `dash0operation` (traces only)
7. signal-to-metrics are derived
8. `dash0logparser` and `dash0loggrouping` (logs only, with log enrichment on)
9. `dash0filter`, post-filter step (with the spam filter on)
10. RED metrics are derived (traces only)

The metrics pipeline runs steps 1 to 5, then `dash0operation` and the post-filter step.
This is the order Dash0 uses, with two differences.
Dash0 runs `dash0resource` after the metrics are derived.
In the cluster it runs before, because it marks the telemetry as processed in the cluster, and the derived metrics take this mark from the telemetry they are derived from.
Dash0 also runs `dash0operation` after signal-to-metrics.
In the cluster it runs before, so signal-to-metrics rules can match on the `dash0.operation.*` and `dash0.span.*` attributes it adds.

The pre-filter step only applies spam filter rules that match positively.
Rules with a negative match, rules on what log enrichment adds and rules on attributes a transformation rule sets take effect in the post-filter step.

Transformation rules are applied by default.
To turn them off, set `spec.transform.enabled: false` on the `Dash0SignalControl` resource.
Dash0 then applies the rules after ingestion:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SignalControl
metadata:
  name: dash0-signal-control
spec:
  transform:
    enabled: false
  # ... other settings
```

### Rule selection

By default, the SignalControl collector runs every spam filter, signal-to-metrics rule and transformation rule of your Dash0 organization.
When several clusters send telemetry to the same organization, most rules are usually meant for one of them only, and checking every signal against all rules costs CPU in every cluster.
With a rule selection, the collector runs only the rules meant for its cluster.

Rule selection works with labels.
Every rule has an optional list of labels (`spec.labels`), which you set in Dash0 or on the rule resource, for example on a `Dash0SignalToMetrics` resource:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SignalToMetrics
metadata:
  name: checkout-requests
spec:
  labels:
    - cluster:small-a
  # ... other settings
```

A label is 1 to 128 characters of letters, digits, `.`, `_`, `:`, `/`, `=` and `-`, and starts and ends with a letter or digit.
Labels are case-sensitive, and `key:value` is a convention only.
A rule has at most 32 labels.

The `spec.ruleSelection` of the `Dash0SignalControl` resource selects the rules by their labels.
It lists groups of labels in `matchAny`, and the collector keeps a rule when the rule carries every label of at least one group:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SignalControl
metadata:
  name: dash0-signal-control
spec:
  ruleSelection:
    matchAny:
      - all: ["cluster:small-a"]
      - all: ["shared"]
  # ... other settings
```

The collector keeps rules without labels too, unless you set `includeRulesWithoutLabels: false`, which requires at least one group in `matchAny`.
Adding a label to a rule therefore removes it from every collector whose selection does not match it.
To keep a rule on every collector, give it a label that every selection matches, like `shared` in the example above.
When `includeRulesWithoutLabels` is `false` and a rule type has rules but none of them carries labels, the collector keeps every rule of that type and logs a warning, so that rules that lost their labels do not stop running everywhere.

The selection applies to spam filters, signal-to-metrics rules and transformation rules alike.
To select one rule type differently, add an override for it under `overrides`, with the keys `filterRules`, `signalToMetricsRules` and `transformationRules`.
An override replaces the selection for its rule type as a whole, and an empty override (`{}`) keeps every rule of its type:

```yaml
spec:
  ruleSelection:
    matchAny:
      - all: ["cluster:small-a"]
    overrides:
      filterRules:
        matchAny:
          - all: ["env:prod"]
        includeRulesWithoutLabels: false
      transformationRules: {}
```

A few rules are never excluded: sampling rules, the signal-to-metrics rules the collector defines itself, and enabled signal-to-metrics rules for logs with `dropMatched`.
Labels on sampling rules and time series aggregations only organize these rules in Dash0.

The selection decides which rules run in this cluster, not which telemetry they apply to.
Dash0 does not run signal-to-metrics rules or transformation rules a second time for telemetry the SignalControl collector has processed, so an excluded rule of these types is applied to none of the telemetry that passes through this collector.
An excluded spam filter drops the telemetry in Dash0 instead, after the collector has derived signal-to-metrics and RED metrics from it.
If the SignalControl collector receives telemetry from more than one source, for example from other clusters, select the rules of all of them.

The collector reports how many rules the selection excluded with the gauge `dash0.edge_settings.rules_excluded`, by rule type.
It logs a warning when a label group matches no rule, which usually is a typo in a label.

### Cardholder data redaction

Cardholder data redaction removes payment card data from telemetry inside the cluster, so it never reaches Dash0 unredacted.
The `dash0redaction` processor scans log bodies, the attributes of log records, spans, span events, span links and metric data points, span names and span event names.
Resource attributes are only checked by key, e.g. `card_number` or `cvv`.
A primary account number is masked to its first six and last four digits (`411111******1111`); card verification codes, track data and PIN blocks are replaced with `<REDACTED>`.
Matching values are redacted in place, signals are never dropped.
Detection is pattern-based and cannot catch encoded, encrypted, or split card numbers, so not emitting cardholder data at the source remains the primary safeguard.

The processor runs in each of the SignalControl collector's traces, metrics and logs pipelines, directly after the pre-filter step of the spam filter, as in Dash0.
Transformation rules, RED metrics, signal-to-metrics and log enrichment work on the redacted telemetry.
Card data that a transformation rule adds is not redacted.
Telemetry that the per-node collector sends to a non-Dash0 exporter does not pass through the SignalControl collector and is not redacted.

Telemetry redacted in the cluster is marked as such, and Dash0 does not redact it a second time.
The processor reports the number of scanned and redacted items as `dash0.redaction.items_scanned` and `dash0.redaction.items_redacted`.

Cardholder data redaction is off by default.
To turn it on, set `spec.redaction.cardholderData.enabled: true` on the `Dash0SignalControl` resource:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SignalControl
metadata:
  name: dash0-signal-control
spec:
  redaction:
    cardholderData:
      enabled: true
  # ... other settings
```

### Load reporting

When your own load balancer sits in front of the SignalControl collector pods, it typically spreads OTLP/gRPC requests by count, and a request with five spans weighs as much as one with five thousand.
Load reporting lets the collector report its actual load with [ORCA](https://github.com/cncf/xds/blob/main/xds/data/orca/v3/orca_load_report.proto) (Open Request Cost Aggregation), so a load balancer that reads ORCA reports, such as Envoy with the `client_side_weighted_round_robin` policy, sends less telemetry to the busier pods.
The reported application utilization is the number of spans, metric data points and log records received per second divided by `targetItemsPerSecond`, or the heap usage relative to the memory limit, whichever is higher.
Set `targetItemsPerSecond` to the rate one collector pod handles at its resource limits, not to its peak.

The collector reports its load in the `endpoint-load-metrics-bin` trailer of every OTLP/gRPC response.
With `outOfBand.enabled: true`, it additionally serves the out-of-band ORCA stream on port 4320, which pushes the load every second, also while a pod receives no requests.
Envoy reads the out-of-band stream from version 1.39 on, with `enable_oob_load_report: true` and `oob_reporting_config.port_value: 4320`.

Only senders that read ORCA reports benefit.
The operator's own collectors send through the Kubernetes service and ignore the reports, so load reporting only makes sense with a load balancer of your own.

Load reporting is off by default.
To turn it on, set `spec.loadReporting` on the `Dash0SignalControl` resource:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SignalControl
metadata:
  name: dash0-signal-control
spec:
  loadReporting:
    enabled: true
    targetItemsPerSecond: 20000
    outOfBand:
      enabled: true
  # ... other settings
```

Envoy has to see every collector pod, so point it at a headless service of your own that selects the SignalControl collector pods; the operator's service has a virtual IP, behind which Envoy would see a single endpoint.
A minimal Envoy cluster that uses the reports:

```yaml
clusters:
  - name: signal-control-collector
    type: STRICT_DNS
    typed_extension_protocol_options:
      envoy.extensions.upstreams.http.v3.HttpProtocolOptions:
        "@type": type.googleapis.com/envoy.extensions.upstreams.http.v3.HttpProtocolOptions
        explicit_http_config:
          http2_protocol_options: {}
    load_balancing_policy:
      policies:
        - typed_extension_config:
            name: envoy.load_balancing_policies.client_side_weighted_round_robin
            typed_config:
              "@type": type.googleapis.com/envoy.extensions.load_balancing_policies.client_side_weighted_round_robin.v3.ClientSideWeightedRoundRobin
              enable_oob_load_report: true
              oob_reporting_period: 1s
              oob_reporting_config:
                port_value: 4320
              blackout_period: 1s
              weight_update_period: 1s
    load_assignment:
      cluster_name: signal-control-collector
      endpoints:
        - lb_endpoints:
            - endpoint:
                address:
                  socket_address:
                    # a headless service of your own that selects the SignalControl collector pods
                    address: my-signal-control-collector-headless.dash0-system.svc.cluster.local
                    port_value: 4317
```

### Zone-aware routing

The hop from the per-node collector to the SignalControl collector carries the cluster's entire Dash0-bound telemetry volume, so on multi-zone clusters it is worth keeping inside the sending pod's availability zone.
The operator sets `spec.trafficDistribution: PreferClose` on the SignalControl collector's service, which makes Kubernetes prefer endpoints in the sender's own zone.
The field is only set on Kubernetes 1.31 or newer, the first version that enables it by default; on older clusters, and on clusters whose Kubernetes version the operator could not determine, it is omitted and routing stays zone-agnostic.

A few things to be aware of:

- **Sizing is per zone.**
  Kubernetes can only route within a zone that has a ready SignalControl collector pod.
  Set `operator.collectors.signalControlCollectorReplicas` to at least the number of zones that run monitored workloads; the operator logs a warning when there are fewer replicas than zones.
- **Uncovered zones fall back, they do not fail.**
  A zone without a ready endpoint simply sends to a collector in another zone.
  This costs cross-zone traffic, it never drops telemetry.
- **All nodes need the `topology.kubernetes.io/zone` label.**
  Kubernetes ignores the zone hints entirely for a service as soon as a ready endpoint sits on a node without that label.
  Managed cloud providers set it automatically.
- **Cilium users** need `loadBalancer.serviceTopology=true`, otherwise the hints are ignored by the data plane.
- **Do not add the `service.kubernetes.io/topology-mode` annotation** to the service.
  That annotation takes precedence over `spec.trafficDistribution` and would replace the behavior described here with the older, heuristic mode.

To check that it is working, confirm that every ready endpoint is hinted for its own zone:

```console
kubectl get endpointslice \
  -n dash0-system \
  -l kubernetes.io/service-name=dash0-operator-signal-control-collector-service \
  -o yaml
```

The rules that drive these components (sampling rules, spam filters, signal-to-metrics rules) can be authored in the Dash0 UI, through the API, the CLI or Terraform, or as Kubernetes custom resources.
The operator reconciles each such resource and syncs it to the Dash0 backend via the Dash0 API.
The SignalControl Edge components receive the rules of the datasets that the auth token of the first Dash0 export of the operator configuration resource can access, however each rule was created.
Independently, the collector pulls the effective, merged settings back down at runtime and feeds them to the SignalControl Edge components, so rule changes take effect without redeploying the collector.

Most rules are evaluated locally in the SignalControl collector.
Tail-sampling decisions that require coordination across collector instances are instead delegated to the Dash0 Decision Maker on the SaaS side; when the Edge Proxy is enabled, collectors reach the Decision Maker through it rather than connecting individually.
A trace whose spans are spread over several SignalControl collector replicas is still sampled correctly: the Decision Maker broadcasts each decision to every connected collector.

## SCE-only mode

In SCE-only mode, the operator deploys only the SignalControl collector and the Edge Proxy.
It does not deploy the per-node collector daemonset, the cluster metrics collector deployment or the target allocator, and it does not instrument workloads.
Applications send OTLP directly to the SignalControl collector service `<name-prefix>-signal-control-collector-service.<operator-namespace>.svc.cluster.local`, port 4317 (OTLP/gRPC) or 4318 (OTLP/HTTP).
`<name-prefix>` is the value of `operator.managedResourceNamePrefix`, or the Helm release name if that is not set.

Synchronizing Dash0 resources (dashboards, check rules, synthetic checks, views, sampling rules etc.) keeps working as usual, see [Managing Dash0 Resources](managing-dash0-resources.md).

To enable SCE-only mode, install the operator with the following Helm values:

```yaml
operator:
  signalControl:
    enabled: true
  telemetryCollectionEnabled: false
```

The SignalControl collector is only deployed once an enabled `Dash0SignalControl` resource exists and the operator configuration has a default Dash0 export.
Until then, telemetry sent to the service is lost.
A `Dash0OperatorConfiguration` resource that is managed manually instead of via Helm has to set `spec.telemetryCollection.enabled=false`.

### What is not available

All processing that the per-node collector and the cluster metrics collector add is missing in SCE-only mode:

- Kubernetes metadata enrichment (`k8s_attributes`), resource detection and the `k8s.cluster.name`/`k8s.cluster.uid` resource attributes
- custom filters and transforms configured in the `Dash0OperatorConfiguration` or `Dash0Monitoring` resources
- non-Dash0 exports
- profiles
- log collection (including the logs of the operator's own pods), Kubernetes event collection, Prometheus scraping and infrastructure metrics (kubelet stats, cluster metrics)

As with `operator.telemetryCollectionEnabled=false` without SignalControl, most settings of the `Dash0OperatorConfiguration` and `Dash0Monitoring` resources that enable these features are rejected.
The others have no effect.

Automatic namespace monitoring (`operator.autoMonitorNamespaces.enabled`) is available in SCE-only mode, but the Dash0Monitoring resources it creates do not collect telemetry; they only synchronize Dash0 resources like dashboards, check rules, views or synthetic checks, see [Automatic Namespace Monitoring](configuration.md#automatic-namespace-monitoring).

The Edge Proxy sends its self-monitoring telemetry directly to the export of the operator configuration, unless that export is not a Dash0 export.
On GKE Autopilot, the Edge Proxy does not send self-monitoring telemetry until its GKE Autopilot allowlist has been updated.

### Namespaced exports

If `Dash0Monitoring` resources define their own Dash0 exports, the SignalControl collector routes telemetry to the export of a namespace based on the `k8s.namespace.name` resource attribute.
Since no collector adds this attribute in SCE-only mode, applications have to set it themselves, for example via the Kubernetes downward API:

```yaml
env:
  - name: K8S_NAMESPACE_NAME
    valueFrom:
      fieldRef:
        fieldPath: metadata.namespace
  - name: K8S_POD_NAME
    valueFrom:
      fieldRef:
        fieldPath: metadata.name
  - name: K8S_POD_UID
    valueFrom:
      fieldRef:
        fieldPath: metadata.uid
  - name: OTEL_RESOURCE_ATTRIBUTES
    value: k8s.namespace.name=$(K8S_NAMESPACE_NAME),k8s.pod.name=$(K8S_POD_NAME),k8s.pod.uid=$(K8S_POD_UID)
```

Set `k8s.pod.name` and `k8s.pod.uid` together with the namespace.
With the pod attributes, Dash0 keeps each pod as its own resource.
With only `k8s.namespace.name`, Dash0 groups all applications of the namespace into one namespace resource.

Telemetry without `k8s.namespace.name` is sent to the default export of the operator configuration.

A namespace whose `Dash0Monitoring` resource has a Dash0 export of its own does not fall back to the Dash0 API connection of the operator configuration for synchronizing its Dash0 resources.
Set `spec.dash0Api` in that `Dash0Monitoring` resource as well, see [Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

### Sizing and load balancing

The SignalControl collector receives the telemetry of every application process directly, instead of from a few collector pods that batch it.
Its exporters batch the telemetry before sending it to Dash0, in batches of 2 MiB to 32 MiB, or by number of items if `operator.collectors.sendBatchSize` or `operator.collectors.sendBatchMaxSize` is set.
Size `operator.collectors.signalControlCollectorReplicas` and `operator.collectors.signalControlCollectorContainerResources` for the cluster's full telemetry volume.

The collector closes OTLP/gRPC connections after five minutes, so gRPC clients spread across new replicas after scaling up.
OTLP/HTTP connections are not recycled and can stay unevenly distributed, so OTLP/gRPC is preferable.
When a load balancer of your own sits in front of the SignalControl collector, [load reporting](#load-reporting) lets it balance by the actual load of each pod.

### Switching an existing installation

Switching an existing installation to SCE-only mode via `helm upgrade` is not supported: previously instrumented workloads would keep sending telemetry to the removed per-node collector, and the target allocator resources would not be removed.
Instead:

1. If `operator.telemetryCollectionEnabled=false` has already been applied via `helm upgrade`, set it back to `true` via `helm upgrade` and wait for the operator to be rolled out.
   The operator only removes the instrumentation on uninstall when it is not running in SCE-only mode.
2. Uninstall the operator, which removes the instrumentation from all workloads.
3. Re-install it with `operator.telemetryCollectionEnabled=false`.

In SCE-only mode, the operator stores `instrumentWorkloads.mode=none` and disabled log collection, event collection and Prometheus scraping as defaults in `Dash0Monitoring` resources that are created or updated manually.
These values are kept when switching back to the regular mode, so set them explicitly in these resources to instrument workloads and collect telemetry again.
The operator does not store these defaults in the monitoring template for [automatic namespace monitoring](configuration.md#automatic-namespace-monitoring), it applies them whenever it creates or updates `Dash0Monitoring` resources from the template.
Automatically monitored namespaces therefore follow the switch back to the regular mode without changes, unless the monitoring template sets these values explicitly.
