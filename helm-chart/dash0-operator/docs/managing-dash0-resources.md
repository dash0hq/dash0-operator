# Managing Dash0 Resources

This guide covers managing Dash0 dashboards, check rules, synthetic checks, views, notification channels, spam filters, and signal-to-metrics via infrastructure-as-code.

## Managing Dash0 Configurations

The Dash0 operator offers capabilities to manage certain Dash0 configurations as infrastructure as code, by deploying
them as Kubernetes resources to a cluster and letting the operator synchronize them to the Dash0 API.

### Target Dataset of Synchronized Resources

The operator creates dashboards, check rules, synthetic checks, views, spam filters, evals, SLOs and the other
dataset-scoped resources in the dataset of the Dash0 API connection that applies to the namespace of the resource:

* If the Dash0 monitoring resource in that namespace has
  [`spec.dash0Api`](configuration.md#namespace-specific-exports-and-api-sync-overrides) set, the operator uses the
  connections defined there.
  A namespace whose Dash0 monitoring resource has a Dash0 export of its own, but no `spec.dash0Api` (and no deprecated
  `apiEndpoint` in its Dash0 exports), is not synchronized at all.
* Otherwise, the operator uses the connections from
  [`spec.dash0Api`](configuration.md#operatorconfigurationresource.spec.dash0Api[]) in the Dash0 operator
  configuration resource.
* Each connection's [`dataset`](configuration.md#operatorconfigurationresource.spec.dash0Api[].dataset) selects the
  dataset. A connection without a `dataset` uses the `default` dataset.
  If several connections apply, the operator synchronizes the resource to each of them.

If `spec.dash0Api` is not set, each Dash0 export that still sets the deprecated
[`apiEndpoint`](configuration.md#operatorconfigurationresource.spec.exports[].dash0.apiEndpoint) serves as a connection,
with the dataset of that export.
This applies to the Dash0 monitoring resource as well as to the operator configuration resource.
Use `spec.dash0Api` instead of `apiEndpoint`.

The dataset is never taken from the resource itself.
YAML downloaded from the Dash0 UI can contain the labels `dash0.com/dataset`, `dash0.com/id`, `dash0.com/source` and
`dash0.com/version`.
The operator ignores these labels and removes them before it sends the resource to the Dash0 API.
In particular, a `dash0.com/dataset` label does not change the dataset the resource is created in.
To manage a resource in a dataset other than the one of the operator configuration resource, deploy the resource in a
namespace whose Dash0 monitoring resource has `spec.dash0Api` with that dataset, see
[Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

### Managing Dash0 Dashboards

You can manage your Dash0 dashboards via the Dash0 operator.

**Pre-requisites for this feature:**

* A Dash0 operator configuration resource has to be installed in the cluster.
* The operator configuration resource must have at least one connection to the Dash0 API with authorization (either
  `token` or `secretRef`), see [`spec.dash0Api`](configuration.md#operatorconfigurationresource.spec.dash0Api[]).
* The operator will only pick up Perses dashboard resources in namespaces that have a Dash0 monitoring resource
  deployed.
* The operator will not synchronize Perses dashboard resources in namespaces where the Dash0 monitoring resource has the
  setting [`synchronizePersesDashboards`](configuration.md#monitoringresource.spec.synchronizePersesDashboards) set to `false`.
  (This setting is optional and defaults to `true` when omitted.)
* Optional: In addition to the global/default Dash0 API connections described above, it is possible to define
  namespace-specific overrides via `spec.dash0Api` in the Dash0 monitoring resource, see
  [Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

The custom resource definition for Perses dashboards needs to be installed in the cluster.
There are two ways to achieve this:

1. Install the Perses dashboard custom resource definition with the following command:
   ```console
   kubectl apply --server-side -f https://raw.githubusercontent.com/perses/perses-operator/refs/tags/v0.6.1/config/crd/bases/perses.dev_persesdashboards.yaml
   ```
2. Alternatively, install the full Perses operator: Go to <https://github.com/perses/perses-operator> and follow the
   installation instructions there.

With the prerequisites in place, you can manage Dash0 dashboards via the operator.
The Dash0 operator will watch for Perses dashboard resources in all namespaces that have a Dash0 monitoring resource
deployed, and synchronize the Perses dashboard resources with the Dash0 backend:

* When a new Perses dashboard resource is created, the operator will create a corresponding dashboard via Dash0's API.
* When a Perses dashboard resource is changed, the operator will update the corresponding dashboard via Dash0's API.
* When a Perses dashboard resource is deleted, the operator will delete the corresponding dashboard via Dash0's API.

The dashboards created by the operator will be in read-only mode in Dash0.

The operator creates the dashboards in the dataset of the Dash0 API connection that applies to their namespace,
see [Target Dataset of Synchronized Resources](#target-dataset-of-synchronized-resources).

You can remove a Perses dashboard resource from synchronization with Dash0 by adding the Kubernetes label
`dash0.com/enable: false` to it.
If this label is added to a dashboard which has previously been synchronized to Dash0, the operator will delete the
corresponding dashboard in Dash0.
Note that the `spec.instrumentWorkloads.labelSelector` in the monitoring resource does not affect the synchronization of
Perses dashboards, the label to remove a dashboard from synchronization is always `dash0.com/enable: false`, even if a
non-default label selector has been set in `spec.instrumentWorkloads.labelSelector`.

When a Perses dashboard resource has been synchronized to Dash0, the operator will write a summary of that
synchronization operation to the status of the Dash0 monitoring resource in the same namespace.
This summary will also show whether the dashboard had any validation issues or an error occurred during synchronization:

```yaml
Kind: Dash0Monitoring
...
Status:
  Perses Dashboard Synchronization Results:
    my-namespace/perses-dashboard-test:
      Synchronization Status:     successful
      Synchronized At:            2024-10-25T12:02:12Z
```

> **Note:** If you only want to manage dashboards, check rules, synthetic checks, views, notification channels, spam
> filters, signal-to-metrics rules and teams via the Dash0 operator, and you do not want it to collect telemetry, you can set
> `telemetryCollection.enabled` to `false` in the Dash0 operator configuration resource.
> This will disable the telemetry collection by the operator, and it will also instruct the operator to not deploy the
> OpenTelemetry collector in your cluster.

#### Conversion Webhook for the PersesDashboard CRD

Starting with version v0.3.0, the `persesdashboards.perses.dev` CRD manifest provides two CRD versions, `v1alpha1` and `v1alpha2`,
with `v1alpha2` as the storage version.
Converting between them requires a conversion webhook.
If you install only the standalone CRD without the Perses operator (the first option above), no conversion webhook is present in
the cluster.
The Kubernetes API server would silently prune fields when a `v1alpha1` resource is deployed, resulting in an empty dashboard.

To prevent this, the Dash0 operator can host the conversion webhook itself.
When the Dash0 operator discovers the PersesDashboard CRD, it will check if a conversion webhook is already configured.
If it is, the Dash0 operator will assume that the full Perses operator including its conversion webhook has been deployed,
and that no additional conversion webhook is required.
If there is no conversion webhook configured, the Dash0 operator patches the CRD's `spec.conversion` stanza to point at its own
webhook endpoint.
This can be disabled by setting the Helm value `operator.iac.persesDashboard.autoPatchConversionWebhook` to `false` (the default
is `true`).
If you manage the PersesDashboard CRD via GitOps (Argo CD, Flux, etc.), configure it to ignore `spec.conversion` in the
`persesdashboards.perses.dev` CRD.
Alternatively, set `operator.iac.persesDashboard.autoPatchConversionWebhook` to `false` and make sure to only deploy resources in
version `v1alpha2`, or add the conversion webhook to the CRD in your GitOps sources:

```
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: persesdashboards.perses.dev
  ...
spec:
  conversion:
    strategy: Webhook
    webhook:
      clientConfig:
        service:
          name: dash0-operator-webhook-service-name
          namespace: operator-namespace
          path: /convert-persesdashboard
          port: 443
      conversionReviewVersions:
      - v1
...
```

If you leave `operator.iac.persesDashboard.autoPatchConversionWebhook` enabled and your GitOps tooling removes
`spec.conversion` on every sync, the operator will re-apply the patch on each CRD update event and log a warning, so the
back-and-forth patching between the Dash0 operator and the GitOps system is observable.

### Managing Dash0 Check Rules

You can manage your Dash0 check rules via the Dash0 operator.

**Pre-requisites for this feature:**

* A Dash0 operator configuration resource has to be installed in the cluster.
* The operator configuration resource must have at least one connection to the Dash0 API with authorization (either
  `token` or `secretRef`), see [`spec.dash0Api`](configuration.md#operatorconfigurationresource.spec.dash0Api[]).
* The operator will only pick up Prometheus rule resources in namespaces that have a Dash0 monitoring resource deployed.
* The operator will not synchronize Prometheus rule resources in namespaces where the Dash0 monitoring resource has the
  setting [`synchronizePrometheusRules`](configuration.md#monitoringresource.spec.synchronizePrometheusRules) set to `false`.
  (This setting is optional and defaults to `true` when omitted.)
* Optional: In addition to the global/default Dash0 API connections described above, it is possible to define
  namespace-specific overrides via `spec.dash0Api` in the Dash0 monitoring resource, see
  [Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

The custom resource definition for Prometheus rules also needs to be installed in the cluster.
There are two ways to achieve this:

1. Install the PrometheusRule custom resource definition with the following command:
   ```console
   kubectl apply --server-side -f https://raw.githubusercontent.com/prometheus-operator/prometheus-operator/v0.95.2/example/prometheus-operator-crd/monitoring.coreos.com_prometheusrules.yaml
   ```
2. Alternatively, install the full kube-prometheus stack Helm chart: Go to
   <https://github.com/prometheus-community/helm-charts/tree/main/charts/kube-prometheus-stack> and follow the
   installation instructions there.

With the prerequisites in place, you can manage Dash0 check rules via the operator.
The Dash0 operator will watch for Prometheus rule resources in all namespaces that have a Dash0 monitoring resource
deployed, and synchronize the Prometheus rule resources with the Dash0 backend:

* When a new Prometheus rule resource is created, the operator will create corresponding check rules via Dash0's API.
* When a Prometheus rule resource is changed, the operator will update the corresponding check rules via Dash0's API.
* When a Prometheus rule resource is deleted, the operator will delete the corresponding check rules via Dash0's API.

Note that a Prometheus rule resource can contain multiple groups, and each of those groups can have multiple rules.
The Dash0 operator will create individual check rules for each rule in each group.

The operator creates the rules in the dataset of the Dash0 API connection that applies to their namespace,
see [Target Dataset of Synchronized Resources](#target-dataset-of-synchronized-resources).

#### Prometheus Rule to Dash0 Check Rule Mapping

Prometheus rules will be mapped to Dash0 check rules as follows:

* Each `rules` list item with an `alert` attribute in all `groups` will be converted to an individual check rule in
  Dash0.
* Rules that have the `record` attribute set instead of the `alert` attribute will be ignored.
* The name of the Dash0 check rule will be `"${group_name} - ${alert}"`, where `${group_name}` is the `name` attribute
  of the group in the Prometheus rule resource, and `${alert}` is value of the `alert` attribute.
* The `interval` attribute of the group will be used for the setting "Evaluate every" for each Dash0 check rule in that
  group.
* Other attributes in the Prometheus rule are converted to Dash0 check rule attributes as described in the table below.
* Top level Kubernetes annotations from the PrometheusRule metadata are added to each check rule's annotation map.
  If the same annotation appears in both the PrometheusRule metadata and an individual rule, the annotation value in
  the individual check rule takes priority and overrides the metadata annotation.
  This allows defining common annotations at the PrometheusRule level and selectively override them for specific rules
  as needed.
* Some rule annotations and labels are interpreted by Dash0, these are described in the conversion table below.
  For example, to set the summary of the Dash0 check rule, add an annotation `summary` to the `rules` item in the
  Prometheus rule resource.
* If `expr` contains the token `$__threshold`, and neither annotation `dash0-threshold-degraded` nor
  `dash0-threshold-critical` is present, the rule will be considered invalid and will not be synchronized to Dash0.
* If the rule has the annotation `dash0-enabled=false`, the check rule will be synchronized but disabled in Dash0.
  This Prometheus annotation is not to be confused with the Kubernetes label `dash0.com/enable: false`, which removes
  the entire PrometheusRule resource (and all its check rules) from synchronization to Dash0 (see below).
* The group attribute `limit` is not supported by Dash0 and will be ignored.
* The group attribute `partial_response_strategy` is not supported by Dash0 and will be ignored.
* All labels (except for the ones explicitly mentioned in the conversion table below) will be listed under "Additional
  labels".
* All annotations (except for the ones explicitly mentioned in the conversion table below) will be listed under
  "Annotations".

| Prometheus alerting rule attribute     | Dash0 Check rule field                                                                                            | Notes                                                                                                                                                      |
|----------------------------------------|-------------------------------------------------------------------------------------------------------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `alert`                                | Name of check rule, prefixed by the group name                                                                    | must be a non-empty string                                                                                                                                 |
| `expr`                                 | "Expression"                                                                                                      | must be a non-empty string                                                                                                                                 |
| `interval` (from group)                | "Evaluate every"                                                                                                  |                                                                                                                                                            |
| `for`                                  | "Grace periods"/"For"                                                                                             | default: "0s"                                                                                                                                              |
| `keep_firing_for`                      | "Grace periods"/"Keep firing for"                                                                                 | default: "0s"                                                                                                                                              |
| `annotations/summary`                  | "Summary"                                                                                                         |                                                                                                                                                            |
| `annotations/description`              | "Description"                                                                                                     |                                                                                                                                                            |
| `annotations/dash0-enabled`            | Denotes whether the check rule is enabled and should be evaluated.                                                | default: "true"; must be either "true" or "false"                                                                                                          |
| `annotations/dash0-threshold-degraded` | Will be used in place of the token `$__threshold` in the expression, to determine whether the check is degraded   | If present, it needs to be a string that can be parsed to a float value according to the syntax described in https://go.dev/ref/spec#Floating-point_literals.   |
| `annotations/dash0-threshold-critical` | Will be used in place of the token `$__threshold` in the expression, to determine whether the check is critical   | If present, it needs to be a string that can be parsed to a float value according to the syntax described in https://go.dev/ref/spec#Floating-point_literals.   |
| `annotations/dash0.com/on-no-data`     | "When no data"                                                                                                    | default: "ignored"; must be "ignored", "degraded" or "critical"; see [No Data](https://www.dash0.com/docs/dash0/monitoring/alerting/alerting-model#no-data) |
| `annotations/*`                        | "Annotations"                                                                                                     | |
| `labels/*`                             | "Additional labels"                                                                                               | |

You can remove a PrometheusRule resource from synchronization with Dash0 by adding the Kubernetes label
`dash0.com/enable: false` to it.
If this label is added to a PrometheusRule resource which has previously been synchronized to Dash0, the operator will
delete all corresponding check rules in Dash0.
Note that this refers to a _Kubernetes_ label on the Kubernetes resource, and it will affect all check rules contained
in this PrometheusRule resource.
This mechanism is not to be confused with the Prometheus annotation `dash0-enabled`, which can be applied to
individual rules in a PrometheusRule resource, and controls whether the check rule is enabled or disabled in Dash0.
Please also note that the `spec.instrumentWorkloads.labelSelector` in the monitoring resource does not affect the
synchronization of Prometheus rules, the label to remove Prometheus rules from synchronization is always
`dash0.com/enable: false`, even if a non-default label selector has been set in
`spec.instrumentWorkloads.labelSelector`.

When a PrometheusRule resource has been synchronized to Dash0, the operator will write a summary of that
synchronization operation to the status of the Dash0 monitoring resource in the same namespace.
This summary will also show whether any of the rules had validation issues or errors occurred during synchronization:

```yaml
Kind: Dash0Monitoring
...
Status:
  Prometheus Rule Synchronization Results:
    my-namespace/prometheus-example-rules:
      Synchronization Status:        successful
      Synchronized At:               2026-04-30T07:12:41Z
      Alerting Rules Total:          3
      Recording Rules Total:         1
      Invalid Rules Total:           0
      Synchronization Results:
        dash0ApiEndpoint:              https://api.$region.dash0.com/
        dash0Dataset:                  default
        Synchronization Errors Total:  0
        Synchronized Rules Attributes:
          dash0/collector - exporter send failed spans:
            dash0Origin:  dash0-operator_e70c4b03-7e8d-432d-b2cd-addff593076e_default_namespace_prometheus-example-rules_dash0|collector_exporter send failed spans
          dash0/k8s - K8s Deployment replicas mismatch:
            dash0Origin:  dash0-operator_e70c4b03-7e8d-432d-b2cd-addff593076e_default_namespace_prometheus-example-rules_dash0|k8s_K8s Deployment replicas mismatch
          dash0/k8s - K8s pod crash looping:
            dash0Origin:  dash0-operator_e70c4b03-7e8d-432d-b2cd-addff593076e_default_namespace_prometheus-example-rules_dash0|k8s_K8s pod crash looping
          dash0/k8s - job:http_requests:rate5m:
            dash0Origin:           dash0-operator_e70c4b03-7e8d-432d-b2cd-addff593076e_default_namespace_prometheus-example-rules_dash0|k8s_job|http_requests|rate5m
        Synchronized Rules Total:  4
```

> **Note:** If you only want to manage dashboards, check rules, synthetic checks, views, notification channels, spam
> filters, signal-to-metrics rules and teams via the Dash0 operator, and you do not want it to collect telemetry, you can set
> `telemetryCollection.enabled` to `false` in the Dash0 operator configuration resource.
> This will disable the telemetry collection by the operator, and it will also instruct the operator to not deploy the
> OpenTelemetry collector in your cluster.

### Managing Dash0 Synthetic Checks

You can manage your Dash0 synthetic checks via the Dash0 operator.

**Pre-requisites for this feature:**

* A Dash0 operator configuration resource has to be installed in the cluster.
* The operator configuration resource must have at least one connection to the Dash0 API with authorization (either
  `token` or `secretRef`), see [`spec.dash0Api`](configuration.md#operatorconfigurationresource.spec.dash0Api[]).
* The operator will only pick up synthetic check resources in namespaces that have a Dash0 monitoring resource
  deployed.
* Optional: In addition to the global/default Dash0 API connections described above, it is possible to define
  namespace-specific overrides via `spec.dash0Api` in the Dash0 monitoring resource, see
  [Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

With the prerequisites in place, you can manage Dash0 synthetic checks via the operator.
The Dash0 operator will watch for synthetic check resources in all namespaces that have a Dash0 monitoring resource
deployed, and synchronize the synthetic check resources with the Dash0 backend:

* When a new synthetic check resource is created, the operator will create a corresponding synthetic check via Dash0's
  API.
* When a synthetic check resource is changed, the operator will update the corresponding synthetic check via Dash0's
  API.
* When a synthetic check resource is deleted, the operator will delete the corresponding synthetic check via Dash0's
  API.

The synthetic checks created by the operator will be in read-only mode in Dash0.

The custom resource definition for Dash0 synthetic checks can be found
[here](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/templates/operator/custom-resource-definition-synthetic-checks.yaml).
An easy way to get started is to create a synthetic check in the Dash0 UI and then download the YAML representation of
that check with the button in the upper right corner.
The downloaded YAML can then be deployed as the manifest of a synthethic check in your Kubernetes cluster.
Once the check is managed via the operator, you might want to delete the synthetic check that has been created in the
Dash0 UI directly in the first step -- otherwise it would show up as a duplicate in the Dash0 UI, i.e. two synthetic
checks with the same name but different internal IDs.

The operator creates the synthetic checks in the dataset of the Dash0 API connection that applies to their namespace,
see [Target Dataset of Synchronized Resources](#target-dataset-of-synchronized-resources).

To place a synthetic check in a folder in Dash0, add the annotation `dash0.com/folder-path` to the synthetic check resource, for
example `dash0.com/folder-path: "/Shop/Checkout"` for the folder `Checkout` within the folder `Shop`.
The operator synchronizes changes to `dash0.com/*` annotations like any other change to the resource.
The resource is the source of truth: when the operator synchronizes the synthetic check, it replaces the folder in Dash0
with the value of the annotation (or removes it, if the annotation is not set).
The folder of a synthetic check managed by the operator cannot be changed in the Dash0 UI.

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SyntheticCheck
metadata:
  name: ...
  annotations:
    dash0.com/folder-path: "/Shop/Checkout"
```

You can opt out of synchronization for individual synthetic check resources by adding the Kubernetes label
`dash0.com/enable: false` to the synthetic check resource.
If this label is added to a synthetic check which has previously been synchronized to Dash0, the operator will delete
the corresponding synthetic check in Dash0.
Note that the `spec.instrumentWorkloads.labelSelector` in the monitoring resource does not affect the synchronization of
synthetic checks, the label to opt out of synchronization is always `dash0.com/enable: false`, even if a non-default
label selector has been set in `spec.instrumentWorkloads.labelSelector`.

When a synthetic check resource has been synchronized to Dash0, the operator will write a summary of that
synchronization operation to its status.
Note that in contrast to synchronizing Prometheus rules or Perses dashboards (which are third-party custom resources
from the perspective of the operator, i.e. they are potentially owned and managed by another Kubernetes operator), the
result of the synchronization operation will not be written to the status of the Dash0 monitoring resource in the same
namespace, but to the synthetic check resource status directly.
The status will also show whether the synthetic check had any validation issues or an error occurred during
synchronization.

```yaml
Kind: Dash0SyntheticCheck
...
Status:
  Observed Generation:    1
  Synchronization Status: successful
  Synchronized At:        2025-09-05T11:47:56Z
```

See [Synchronization Status of Dash0 Resources](#synchronization-status-of-dash0-resources) for the meaning of
the status fields.

> **Note:** If you only want to manage dashboards, check rules, synthetic checks, views, notification channels, spam
> filters, signal-to-metrics rules and teams via the Dash0 operator, and you do not want it to collect telemetry, you can set
> `telemetryCollection.enabled` to `false` in the Dash0 operator configuration resource.
> This will disable the telemetry collection by the operator, and it will also instruct the operator to not deploy the
> OpenTelemetry collector in your cluster.

### Managing Dash0 Views

You can manage your Dash0 views via the Dash0 operator.

**Pre-requisites for this feature:**

* A Dash0 operator configuration resource has to be installed in the cluster.
* The operator configuration resource must have at least one connection to the Dash0 API with authorization (either
  `token` or `secretRef`), see [`spec.dash0Api`](configuration.md#operatorconfigurationresource.spec.dash0Api[]).
* The operator will only pick up Dash0 view resources in namespaces that have a Dash0 monitoring resource
  deployed.
* Optional: In addition to the global/default Dash0 API connections described above, it is possible to define
  namespace-specific overrides via `spec.dash0Api` in the Dash0 monitoring resource, see
  [Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

With the prerequisites in place, you can manage Dash0 views via the operator.
The Dash0 operator will watch for view resources in all namespaces that have a Dash0 monitoring resource deployed, and
synchronize the view resources with the Dash0 backend:

* When a new view resource is created, the operator will create a corresponding view via Dash0's API.
* When a view resource is changed, the operator will update the corresponding view via Dash0's API.
* When a view resource is deleted, the operator will delete the corresponding view via Dash0's API.

The views created by the operator will be in read-only mode in Dash0.

The custom resource definition for Dash0 views can be found
[here](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/templates/operator/custom-resource-definition-views.yaml).
An easy way to get started is to create a view in the Dash0 UI and then download the YAML representation of that view by
using the "Download → YAML" action from the context menu of the view.
The downloaded YAML can then be deployed as the manifest of a view in your Kubernetes cluster.
Once the view is managed via the operator, you might want to delete the view that has been created in the Dash0 UI
directly in the first step -- otherwise it would show up as a duplicate in the Dash0 UI, i.e. two views with the same
name but different internal IDs.

The operator creates the views in the dataset of the Dash0 API connection that applies to their namespace,
see [Target Dataset of Synchronized Resources](#target-dataset-of-synchronized-resources).

To place a view in a folder in Dash0, add the annotation `dash0.com/folder-path` to the view resource, for
example `dash0.com/folder-path: "/Shop/Checkout"` for the folder `Checkout` within the folder `Shop`.
The operator synchronizes changes to `dash0.com/*` annotations like any other change to the resource.
The resource is the source of truth: when the operator synchronizes the view, it replaces the folder in Dash0
with the value of the annotation (or removes it, if the annotation is not set).
The folder of a view managed by the operator cannot be changed in the Dash0 UI.

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0View
metadata:
  name: ...
  annotations:
    dash0.com/folder-path: "/Shop/Checkout"
```

The field `spec.display.folder` is deprecated, Dash0 ignores it.
The operator logs a warning and queues a Kubernetes event of type `Warning` for views that still use it.

You can opt out of synchronization for individual view resources by adding the Kubernetes label
`dash0.com/enable: false` to the view resource.
If this label is added to a view which has previously been synchronized to Dash0, the operator will delete the
corresponding view in Dash0.
Note that the `spec.instrumentWorkloads.labelSelector` in the monitoring resource does not affect the synchronization of
views, the label to opt out of synchronization is always `dash0.com/enable: false`, even if a non-default label selector
has been set in `spec.instrumentWorkloads.labelSelector`.

When a view resource has been synchronized to Dash0, the operator will write a summary of that synchronization operation
to its status.
Note that in contrast to synchronizing Prometheus rules or Perses dashboards (which are third-party custom resources
from the perspective of the operator, i.e. they are potentially owned and managed by another Kubernetes operator), the
result of the synchronization operation will not be written to the status of the Dash0 monitoring resource in the same
namespace, but to the view resource status directly.
The status will also show whether the view had any validation issues or an error occurred during synchronization.

```yaml
Kind: Dash0View
...
Status:
  Observed Generation:    1
  Synchronization Status: successful
  Synchronized At:        2025-09-05T11:47:56Z
```

See [Synchronization Status of Dash0 Resources](#synchronization-status-of-dash0-resources) for the meaning of
the status fields.

> **Note:** If you only want to manage dashboards, check rules, synthetic checks, views, notification channels, spam
> filters, signal-to-metrics rules and teams via the Dash0 operator, and you do not want it to collect telemetry, you can set
> `telemetryCollection.enabled` to `false` in the Dash0 operator configuration resource.
> This will disable the telemetry collection by the operator, and it will also instruct the operator to not deploy the
> OpenTelemetry collector in your cluster.

### Managing Dash0 Notification Channels

You can manage your Dash0 notification channels via the Dash0 operator.

Pre-requisites for this feature:
* A Dash0 operator configuration resource has to be installed in the cluster.
* The operator configuration resource must have at least one connection to the Dash0 API with authorization (either
  `token` or `secretRef`), see [`spec.dash0Api`](configuration.md#operatorconfigurationresource.spec.dash0Api[]).
* The operator will only pick up notification channel resources in namespaces that have a Dash0 monitoring resource
  deployed.
* Optional: In addition to the global/default Dash0 API connections described above, it is possible to define
  namespace-specific overrides via `spec.dash0Api` in the Dash0 monitoring resource, see
  [Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

With the prerequisites in place, you can manage Dash0 notification channels via the operator.
The Dash0 operator will watch for notification channel resources in all namespaces that have a Dash0 monitoring resource
deployed, and synchronize the notification channel resources with the Dash0 backend:
* When a new notification channel resource is created, the operator will create a corresponding notification channel via
  Dash0's API.
* When a notification channel resource is changed, the operator will update the corresponding notification channel via
  Dash0's API.
* When a notification channel resource is deleted, the operator will delete the corresponding notification channel via
  Dash0's API.

Notification channels are organization-level resources. Unlike synthetic checks or views, they are not scoped to a
dataset.

The custom resource definition for Dash0 notification channels can be found
[here](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/templates/operator/custom-resource-definition-notification-channels.yaml).

You can opt out of synchronization for individual notification channel resources by adding the Kubernetes label
`dash0.com/enable: false` to the notification channel resource.
If this label is added to a notification channel which has previously been synchronized to Dash0, the operator will
delete the corresponding notification channel in Dash0.

When a notification channel resource has been synchronized to Dash0, the operator will write a summary of that
synchronization operation to its status.
The result of the synchronization operation will be written directly to the notification channel resource status (not to
the Dash0 monitoring resource).
The status will also show whether any error occurred during synchronization.

```yaml
Kind: Dash0NotificationChannel
...
Status:
  Observed Generation:    1
  Synchronization Status: successful
  Synchronized At:        2025-09-05T11:47:56Z
```

See [Synchronization Status of Dash0 Resources](#synchronization-status-of-dash0-resources) for the meaning of
the status fields.

#### Supported Notification Channel Types

The `type` field in the spec determines which type-specific config field must be set.
Exactly one config field must be provided, matching the `type`.

##### Slack Webhook

Sends notifications to a Slack channel via an [incoming webhook](https://api.slack.com/messaging/webhooks).
This is the simplest Slack integration and requires no OAuth flow.

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: slack-alerts
spec:
  display:
    name: Slack Alerts
  type: slack
  slackConfig:
    webhookURL: "https://hooks.slack.com/services/T00000000/B00000000/XXXXXXXXXXXXXXXXXXXXXXXX"
    channel: "#alerts"
```

##### Slack Bot

Sends notifications using the Dash0 Slack Bot, which is installed into a Slack workspace via OAuth.
The Slack Bot integration supports richer formatting and centralized channel management compared to the simpler
Slack Webhook integration.

**Prerequisites:**
* You must have **admin permissions** on the target Slack workspace.
* You need access to the **Dash0 UI** to initiate the OAuth authorization flow.

**Step 1: Install the Dash0 Slack App.**
In the Dash0 UI, navigate to **Settings > Notification Channels**, click **Add Notification Channel** and select
**Slack Bot**. Click **Authorize** to start the OAuth flow. You will be redirected to Slack to authorize the Dash0 bot
for your workspace. After authorization, Slack grants Dash0 a bot token scoped to your workspace. This is a
**one-time operation per workspace** -- once authorized, you can create multiple notification channels against different
Slack channels in that workspace without repeating the OAuth flow. Note the **Team ID** displayed after authorization
(e.g. `T012345`). You will need it for the `teamId` field.

**Step 2: Invite the bot to target channels.**
The Dash0 bot must be explicitly added to each Slack channel it will post to.
In Slack, open the target channel and run `/invite @Dash0`. Repeat this for every channel you want to receive
notifications in.

**Step 3: Create the notification channel.**
Once the bot is installed and invited to the target channel, create a `Dash0NotificationChannel` resource:

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: slack-bot-alerts
spec:
  display:
    name: Slack Bot Alerts
  type: slack_bot
  slackBotConfig:
    teamId: "T012345"
    channel: "#alerts"
```

You can also create notification channels programmatically using the
[Dash0 Go client library](https://github.com/dash0hq/dash0-api-client-go):

```go
var config dash0.NotificationChannelSpec_Config
config.FromSlackBotConfig(dash0.SlackBotConfig{
    Channel: "#alerts",
    TeamId:  "T012345",
})
```

**Multiple channels:** A single OAuth installation supports creating multiple notification channels across different
Slack channels in the same workspace. Create additional `Dash0NotificationChannel` resources with the same `teamId` but
different `channel` values:

```yaml
# Channel 1: production alerts
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: slack-bot-prod
spec:
  display:
    name: Production Alerts
  type: slack_bot
  slackBotConfig:
    teamId: "T012345"
    channel: "#prod-alerts"
---
# Channel 2: staging alerts
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: slack-bot-staging
spec:
  display:
    name: Staging Alerts
  type: slack_bot
  slackBotConfig:
    teamId: "T012345"
    channel: "#staging-alerts"
```

##### Email

Sends notifications to a list of email recipients.

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: email-alerts
spec:
  display:
    name: Email Alerts
  type: email_v2
  emailV2Config:
    recipients:
      - oncall@example.com
      - teamlead@example.com
    plaintext: false
```

##### Generic Webhook

Sends notifications to an arbitrary HTTP endpoint.

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: webhook-alerts
spec:
  display:
    name: Webhook Alerts
  type: webhook
  webhookConfig:
    url: "https://example.com/webhook"
    headers:
      X-Custom-Header: "my-value"
    followRedirects: false
    allowInsecure: false
```

##### Incident.io

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: incidentio-alerts
spec:
  display:
    name: Incident.io Alerts
  type: incidentio
  incidentioConfig:
    url: "https://api.incident.io/v2/alert_events/http/my-source"
    headers: "Bearer my-api-token"
```

##### OpsGenie

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: opsgenie-alerts
spec:
  display:
    name: OpsGenie Alerts
  type: opsgenie
  opsgenieConfig:
    instance: eu
    apiKey: "my-opsgenie-api-key"
```

##### PagerDuty

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: pagerduty-alerts
spec:
  display:
    name: PagerDuty Alerts
  type: pagerduty
  pagerdutyConfig:
    key: "my-integration-key"
    url: "https://events.pagerduty.com/v2/enqueue"
```

##### Microsoft Teams Webhook

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: teams-alerts
spec:
  display:
    name: Teams Alerts
  type: teams_webhook
  teamsWebhookConfig:
    url: "https://outlook.office.com/webhook/..."
```

##### Discord Webhook

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: discord-alerts
spec:
  display:
    name: Discord Alerts
  type: discord_webhook
  discordWebhookConfig:
    url: "https://discord.com/api/webhooks/..."
```

##### Google Chat Webhook

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: google-chat-alerts
spec:
  display:
    name: Google Chat Alerts
  type: google_chat_webhook
  googleChatWebhookConfig:
    url: "https://chat.googleapis.com/v1/spaces/.../messages?key=..."
```

##### iLert

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: ilert-alerts
spec:
  display:
    name: iLert Alerts
  type: ilert
  ilertConfig:
    url: "https://api.ilert.com/api/events/my-integration-key"
```

##### All Quiet

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: allquiet-alerts
spec:
  display:
    name: All Quiet Alerts
  type: all_quiet
  allQuietConfig:
    url: "https://allquiet.app/api/webhook/my-inbound-integration-id"
```

##### Mattermost Webhook

```yaml
apiVersion: operator.dash0.com/v1beta1
kind: Dash0NotificationChannel
metadata:
  name: mattermost-alerts
spec:
  display:
    name: Mattermost Alerts
  type: mattermost_webhook
  mattermostWebhookConfig:
    url: "https://mattermost.example.com/hooks/xxx-generatedkey-xxx"
    # optional, a channel name or a direct message target (@username); defaults to the channel of the webhook
    channel: town-square
```

#### Optional Fields

**`frequency`**: Controls the notification frequency (e.g. `10m`, `5m`, `1h`). Defaults to `10m` if omitted.

**`routing`**: Defines which assets and filters determine when this channel is notified.

`filters` is a list of filter groups. The conditions within a single group (the inner list) are combined with
**AND**, and the groups (the outer list) are combined with **OR**. This two-level structure is what allows
expressing rules like "(A and B) or (C and D)", which a flat list could not.

```yaml
spec:
  # ...type and config fields...
  frequency: 5m
  routing:
    assets:
      - kind: check_rule
        id: "rule-id"
        name: "My Check Rule"
        dataset: "default"
    filters:
      # Group 1: service.name is "checkout" AND severity is "error" or "critical"
      - - key: service.name
          operator: is
          value: checkout
        - key: severity
          operator: is_one_of
          values:
            - error
            - critical
      # Group 2: service.name is "payments" AND environment is "production"
      - - key: service.name
          operator: is
          value: payments
        - key: environment
          operator: is
          value: production
```

With the example above, the channel is notified when
`(service.name = checkout AND severity in [error, critical]) OR (service.name = payments AND environment = production)`.

### Managing Spam Filters

You can manage your [spam filters](https://www.dash0.com/docs/dash0/cost-control/spam-filters) via the Dash0 operator.
Spam filters allow you to drop unwanted telemetry data (logs, spans, or metrics) **in the Dash0 ingestion pipeline** based on attribute conditions before it
is stored in Dash0.

**Note:** For filtering telemetry before it leaves your cluster, use
[filter](configuration.md#monitoringresource.spec.filter) rules in your the monitoring resources.

Pre-requisites for this feature:
* A Dash0 operator configuration resource has to be installed in the cluster.
* The operator configuration resource must have at least one connection to the Dash0 API with authorization (either
  `token` or `secretRef`), see [`spec.dash0Api`](configuration.md#operatorconfigurationresource.spec.dash0Api[]).
* The operator will only pick up spam filter resources in namespaces that have a Dash0 monitoring resource
  deployed.
* Optional: In addition to the global/default Dash0 API connections described above, it is possible to define
  namespace-specific overrides via `spec.dash0Api` in the Dash0 monitoring resource, see
  [Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

With the prerequisites in place, you can manage Dash0 spam filters via the operator.
The Dash0 operator will watch for spam filter resources in all namespaces that have a Dash0 monitoring resource
deployed, and synchronize the spam filter resources with the Dash0 backend:
* When a new spam filter resource is created, the operator will create a corresponding spam filter via Dash0's API.
* When a spam filter resource is changed, the operator will update the corresponding spam filter via Dash0's API.
* When a spam filter resource is deleted, the operator will delete the corresponding spam filter via Dash0's API.

The custom resource definition for Dash0 spam filters can be found
[here](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/templates/operator/custom-resource-definition-spam-filters.yaml).

Here is an example of a spam filter that drops all log records from the `kube-system` namespace:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SpamFilter
metadata:
  name: drop-health-checks
spec:
  contexts:
    - log
  filter:
    - key: "k8s.namespace.name"
      operator: "is"
      value: "kube-system"
```

The `contexts` field specifies the signal type the filter applies to (`datapoint`, `log`, `profile_sample`, `span` or
`web_event`).
It must contain exactly one entry; to filter several signal types, create one spam filter per signal type.
The `filter` field contains one or more conditions. Each condition matches against an attribute `key` with an `operator`
(e.g. `is`, `is_not`, `contains`, `starts_with`) and a `value` to compare against.

The operator creates the spam filters in the dataset of the Dash0 API connection that applies to their namespace,
see [Target Dataset of Synchronized Resources](#target-dataset-of-synchronized-resources).

You can opt out of synchronization for individual spam filter resources by adding the Kubernetes label
`dash0.com/enable: false` to the spam filter resource.
If this label is added to a spam filter which has previously been synchronized to Dash0, the operator will delete the
corresponding spam filter in Dash0.
Note that the `spec.instrumentWorkloads.labelSelector` in the monitoring resource does not affect the synchronization of
spam filters, the label to opt out of synchronization is always `dash0.com/enable: false`, even if a non-default label
selector has been set in `spec.instrumentWorkloads.labelSelector`.

When a spam filter resource has been synchronized to Dash0, the operator will write a summary of that synchronization
operation to its status.
The result of the synchronization operation will be written directly to the spam filter resource status (not to the
Dash0 monitoring resource).
The status will also show whether the spam filter had any validation issues or an error occurred during synchronization.

```yaml
Kind: Dash0SpamFilter
...
Status:
  Observed Generation:    1
  Synchronization Status: successful
  Synchronized At:        2026-05-01T12:00:00Z
```

See [Synchronization Status of Dash0 Resources](#synchronization-status-of-dash0-resources) for the meaning of
the status fields.

### Managing Dash0 Evals

You can manage your evals (generative AI evaluations) via the Dash0 operator.
An eval is an LLM judge that scores a sample of the generative AI spans that match its filters.

Pre-requisites for this feature:
* A Dash0 operator configuration resource has to be installed in the cluster.
* The operator configuration resource must have at least one connection to the Dash0 API with authorization (either
  `token` or `secretRef`), see [`spec.dash0Api`](configuration.md#operatorconfigurationresource.spec.dash0Api[]).
* The operator will only pick up eval resources in namespaces that have a Dash0 monitoring resource deployed.
* Optional: In addition to the global/default Dash0 API connections described above, it is possible to define
  namespace-specific overrides via `spec.dash0Api` in the Dash0 monitoring resource, see
  [Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

With the prerequisites in place, you can manage Dash0 evals via the operator.
The Dash0 operator will watch for `Dash0GenerativeAiEvaluation` resources in all namespaces that have a Dash0 monitoring
resource deployed, and synchronize them with the Dash0 backend:
* When a new eval resource is created, the operator will create a corresponding eval via Dash0's API.
* When an eval resource is changed, the operator will update the corresponding eval via Dash0's API.
* When an eval resource is deleted, the operator will delete the corresponding eval via Dash0's API.

The custom resource definition for Dash0 evals can be found
[here](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/templates/operator/custom-resource-definition-generative-ai-evaluations.yaml).
You can use the short names `dash0eval` and `dash0evals` with `kubectl`, e.g. `kubectl get dash0evals`.

Here is an example of an eval that scores how well an answer addresses the question:

```yaml
apiVersion: dash0.com/v1alpha1
kind: Dash0GenerativeAiEvaluation
metadata:
  name: answer-relevance
spec:
  enabled: true
  display:
    name: Answer relevance
    description: Checks that the agent answers the question that was asked.
  match:
    filters:
      - key: gen_ai.operation.name
        operator: is_set
      - key: service.name
        operator: is
        value: checkout-agent
  sample:
    rate: 0.1
  judge:
    model: light
    systemPrompt: You review the answers of an AI assistant.
    userPrompt: |
      Score from 0 to 1 how well the answer addresses the question.
      Question: {{ gen_ai.input.messages }}
      Answer: {{ gen_ai.output.messages }}
    output:
      kind: numeric
      spec:
        threshold: 0.7
        levels:
          - value: 0
            label: The answer does not address the question.
          - value: 0.5
            label: The answer addresses only part of the question.
          - value: 1
            label: The answer fully addresses the question.
```

* The name of the resource (`metadata.name`) is the name of the eval in Dash0.
  It must be unique within the Dash0 dataset.
  If two eval resources with the same name (for example in different namespaces) are synchronized to the same dataset,
  Dash0 rejects the second one, and its status shows the error.
* `spec.match.filters` must contain an `is_set` filter for the attribute `gen_ai.operation.name`, without a value.
  Kubernetes rejects an eval without it.
  All filters must match.
* `spec.sample.rate` is the share of the matching traces that is judged, between 0 and 1.
* `spec.judge.model` is `light` (fast, low-cost). The value `standard` is deprecated.
* In `spec.judge.userPrompt`, an attribute key in double curly braces (like `{{ gen_ai.input.messages }}`) is replaced
  with the value of that span or resource attribute.
  A span is skipped when a referenced attribute is missing or empty, unless `spec.judge.allowPartialPrompt` is `true`.
* `spec.judge.output.kind` is `numeric` (a score between 0 and 1, with an optional `spec.threshold` and optional
  `spec.levels`), `boolean` (no `spec`) or `categorical` (a list of labels in `spec.options`, each with an optional
  `intent` of `positive`, `neutral` or `negative`).
  The output kind cannot change after the eval has been created: Kubernetes rejects such a change.
  To use a different output kind, create a new resource with a different name (and delete the old one, if it is no
  longer needed).
  Deleting the resource and creating it again with the same name does not work: Dash0 keeps the deleted eval under
  the same identifier, and rejects the new output kind.
* `spec.judge.output.spec.levels` describes what each score of a numeric output means, and the judge uses the levels
  as its scoring rubric.
  Each level has a `value` and a non-empty `label`.
  There are 2 to 9 levels in ascending order, and their values go from 0 to 1 in equal steps, for example 0, 0.5, 1
  or 0, 0.333, 0.667, 1.
  A value may be up to 0.001 off its exact step.
  Dash0 rejects other levels, and the status of the resource shows the error.
  Leave the levels out, or set an empty list, when the system prompt holds the rubric.
* Do not put secrets into the prompts.

The operator creates the evals in the dataset of the Dash0 API connection that applies to their namespace,
see [Target Dataset of Synchronized Resources](#target-dataset-of-synchronized-resources).

The annotations `dash0.com/folder-path` and `dash0.com/sharing` of the resource are synchronized to Dash0.

You can opt out of synchronization for individual eval resources by adding the Kubernetes label
`dash0.com/enable: false` to the eval resource.
If this label is added to an eval which has previously been synchronized to Dash0, the operator will delete the
corresponding eval in Dash0.
Note that the `spec.instrumentWorkloads.labelSelector` in the monitoring resource does not affect the synchronization of
evals, the label to opt out of synchronization is always `dash0.com/enable: false`, even if a non-default label
selector has been set in `spec.instrumentWorkloads.labelSelector`.
To keep an eval in Dash0 but stop it from judging spans, set `spec.enabled` to `false` instead.

When an eval resource has been synchronized to Dash0, the operator will write a summary of that synchronization
operation to the status of the eval resource.
The status also shows whether an error occurred during synchronization.

```yaml
Kind: Dash0GenerativeAiEvaluation
...
Status:
  Observed Generation:    1
  Synchronization Status: successful
  Synchronized At:        2026-11-10T12:00:00Z
```

See [Synchronization Status of Dash0 Resources](#synchronization-status-of-dash0-resources) for the meaning of
the status fields.

### Managing Dash0 Signal-to-Metrics

You can manage your Dash0 signal-to-metrics rules via the Dash0 operator.
Signal-to-metrics rules derive custom metrics from spans or log records based on user-defined filter criteria. By
default, span matches produce exponential histograms (latency distributions) and log record matches produce monotonic
counters. With `spec.output.type`, a rule can instead produce a sum, a gauge or an exponential histogram of a value that
an OTTL expression computes from each matching span or log record.

Pre-requisites for this feature:
* A Dash0 operator configuration resource has to be installed in the cluster.
* The operator configuration resource must have at least one connection to the Dash0 API with authorization (either
  `token` or `secretRef`), see [`spec.dash0Api`](configuration.md#operatorconfigurationresource.spec.dash0Api[]).
* The operator will only pick up signal-to-metrics resources in namespaces that have a Dash0 monitoring resource
  deployed.
* Optional: In addition to the global/default Dash0 API connections described above, it is possible to define
  namespace-specific overrides via `spec.dash0Api` in the Dash0 monitoring resource, see
  [Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

With the prerequisites in place, you can manage Dash0 signal-to-metrics rules via the operator.
The Dash0 operator will watch for signal-to-metrics resources in all namespaces that have a Dash0 monitoring resource
deployed, and synchronize the signal-to-metrics resources with the Dash0 backend:
* When a new signal-to-metrics resource is created, the operator will create a corresponding rule via Dash0's API.
* When a signal-to-metrics resource is changed, the operator will update the corresponding rule via Dash0's API.
* When a signal-to-metrics resource is deleted, the operator will delete the corresponding rule via Dash0's API.

The custom resource definition for Dash0 signal-to-metrics rules can be found
[here](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/templates/operator/custom-resource-definition-signal-to-metrics.yaml).

Here is an example of a signal-to-metrics rule that derives a latency histogram for requests to a specific HTTP route:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SignalToMetrics
metadata:
  name: checkout-latency
spec:
  enabled: true
  display:
    name: Checkout Service Latency
  match:
    signal: spans
    filters:
      - key: http.route
        operator: is
        value: /api/v1/checkout
  output:
    name: checkout.request.duration
    description: How long calls to our checkout API take
    interval: 60s
```

The following rule uses `spec.output.type` to sum up the response body sizes of the same requests:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SignalToMetrics
metadata:
  name: checkout-response-size
spec:
  enabled: true
  display:
    name: Checkout Response Size
  match:
    signal: spans
    filters:
      - key: http.route
        operator: is
        value: /api/v1/checkout
  output:
    name: checkout.response.size
    interval: 60s
    type: sum
    value: attributes["http.response.body.size"]
    monotonic: true
```

The `output.type` field accepts the following values:
* `sum`: a cumulative sum of `value`. Set `monotonic: true` if the sum only increases.
* `gauge`: the last observed `value` per series. The optional `gaugeAggregation` sets how the copies of the gauge
  reported by several collectors are merged into one time series: `last` (the default), `sum`, `avg`, `min` or `max`.
* `exponential-histogram`: an exponential histogram of `value`. The optional `maxSize` sets the maximum number of
  buckets per positive and negative range (1 to 160, defaults to 160). The optional OTTL expression `count` sets how
  many times `value` is recorded per matching span or log record (defaults to `"1"`).

`value` is required when `type` is set, and must not be set otherwise. It is an OTTL value expression that is evaluated
in the span context for `spans` rules and in the log context for `logs` rules. `monotonic` is only allowed for `sum`,
`maxSize` and `count` are only allowed for `exponential-histogram`, `gaugeAggregation` is only allowed for `gauge`.
Rules with `type` do not add the attribute `otel.span.status.code` automatically; use `keepSignalAttributes` to select
the metric attributes.
The Dash0 API validates the OTTL expressions when the rule is synchronized; an invalid expression is reported as a
synchronization error in the status of the signal-to-metrics resource.

Set `dropMatched: true` on a `logs` rule to drop the log records it matches once the metric is derived from them.
The dropped log records still count toward the metrics of every rule that matches them. `dropMatched` requires at least
one filter with an operator other than `is_any`; it is not allowed on `spans` rules.

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SignalToMetrics
metadata:
  name: health-check-logs
spec:
  enabled: true
  display:
    name: Health Check Logs
  match:
    signal: logs
    filters:
      - key: http.route
        operator: is
        value: /healthz
  output:
    name: health.check.logs
    interval: 60s
  dropMatched: true
```

You can opt out of synchronization for individual signal-to-metrics resources by adding the Kubernetes label
`dash0.com/enable: false` to the resource.
If this label is added to a signal-to-metrics resource which has previously been synchronized to Dash0, the operator
will delete the corresponding rule in Dash0.

When a signal-to-metrics resource has been synchronized to Dash0, the operator will write a summary of that
synchronization operation to its status.
The result of the synchronization operation will be written directly to the signal-to-metrics resource status (not to
the Dash0 monitoring resource).
The status will also show whether any error occurred during synchronization.

```yaml
Kind: Dash0SignalToMetrics
...
Status:
  Observed Generation:    1
  Synchronization Status: successful
  Synchronized At:        2026-05-16T12:00:00Z
```

See [Synchronization Status of Dash0 Resources](#synchronization-status-of-dash0-resources) for the meaning of
the status fields.

### Managing telemetry transformation rules

The CRD and reconciler do not require an in-cluster SignalControl deployment.

Create a rule in a namespace that already has a `Dash0Monitoring` resource. The operator creates the rule in the dataset
of the Dash0 API connection that applies to that namespace, see
[Target Dataset of Synchronized Resources](#target-dataset-of-synchronized-resources).
The namespace selects the API configuration. It does not restrict which telemetry the rule transforms in the target
dataset. Use `spec.conditions` to restrict matching telemetry when needed.

Here is an example rule. It is disabled and uses synthetic log data:

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0TelemetryTransformationRule
metadata:
  name: normalize-synthetic-logs
spec:
  enabled: false
  display:
    name: Normalize synthetic logs
    description: Sets a fixed severity on synthetic demo logs.
  signal: logs
  context: log
  priority: 200
  conditions:
    - 'attributes["demo.synthetic"] == true'
  transformations:
    - name: Normalize severity
      statements:
        - 'set(severity_text, "INFO")'
    - name: Mark normalized logs
      statements:
        - 'set(attributes["demo.transformation"], "normalized")'
  examples:
    - name: Synthetic log
      otlp:
        resourceLogs:
          - resource:
              attributes:
                - key: service.name
                  value:
                    stringValue: synthetic-transformation-demo
            scopeLogs:
              - scope:
                  name: synthetic-demo
                logRecords:
                  - timeUnixNano: "1793707200000000000"
                    severityText: info
                    body:
                      stringValue: Synthetic example log
                    attributes:
                      - key: demo.synthetic
                        value:
                          boolValue: true
```

`spec.enabled: false` still synchronizes the rule to Dash0, but keeps its transformations inactive. Its named
transformations and their OTTL statements run in list order. Conditions are optional. `spec.examples[].otlp` is a
nested OTLP/JSON export request object, not a JSON string.

`spec.priority` orders the rules for one signal: 0, 100, 200, 300 or 400, lowest first, 200 by default. Rules with the
same priority run in order of `metadata.name`, compared across all rules in the dataset, including those from other
namespaces.

`spec.display.name` is the rule's name in Dash0. The optional `spec.display.description` is a note on what the rule is
for, shown with its name.

Updates use PUT with full replacement semantics. Omitting `spec.examples` removes the rule's previously stored
examples in Dash0. Examples persist with the rule and do not expire according to telemetry retention settings.
Use only synthetic, non-secret data. Do not copy production telemetry, credentials, or personal data into examples.
Users with Kubernetes read access to the rule, including the kubectl connector under its default RBAC rules, can read
its examples. Credential redaction does not cover arbitrary values inside OTLP attributes or log bodies.

The operator derives a stable origin from the cluster identity, dataset, Kubernetes namespace, and resource name,
so updates address the same remote rule. Changing the selected dataset creates a separate rule in the new dataset;
it does not move or delete the previous rule. Delete the resource before changing its target configuration if the
previous rule must be removed.

Deleting the Kubernetes resource deletes its rule in the configured targets. The operator tries this once; if the
delete fails, the rule stays in Dash0. Keep the namespace's `Dash0Monitoring`, API configuration, and credentials in
place until the rule is deleted. Synchronization results and errors appear in the transformation rule's status.

### Managing Dash0 Teams

You can manage your Dash0 teams via the Dash0 operator.
Teams are an organization-scoped resource in Dash0.
They do not belong to a dataset.

Pre-requisites for this feature:

* A Dash0 operator configuration resource has to be installed in the cluster.
* The operator configuration resource must have at least one connection to the Dash0 API with authorization (either
  `token` or `secretRef`), see [`spec.dash0Api`](configuration.md#operatorconfigurationresource.spec.dash0Api[]).
* The operator will only pick up team resources in namespaces that have a Dash0 monitoring resource deployed.
* Optional: In addition to the global/default Dash0 API connections described above, it is possible to define
  namespace-specific overrides via `spec.dash0Api` in the Dash0 monitoring resource, see
  [Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

With the prerequisites in place, you can manage Dash0 teams via the operator.
The Dash0 operator will watch for team resources in all namespaces that have a Dash0 monitoring resource deployed, and
synchronize the team resources with the Dash0 backend:

* When a new team resource is created, the operator will create a corresponding team via Dash0's API.
* When a team resource is changed, the operator will update the corresponding team via Dash0's API.
* When a team resource is deleted, the operator will delete the corresponding team via Dash0's API.

The custom resource definition for Dash0 teams can be found
[here](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/templates/operator/custom-resource-definition-teams.yaml).

Here is an example of a team resource:

```yaml
apiVersion: dash0.com/v1alpha1
kind: Dash0Team
metadata:
  name: backend-team
spec:
  display:
    name: Backend Team
    description: Owns backend services and the data platform.
    color:
      from: "#6366F1"
      to: "#8B5CF6"
  members:
    - alice@example.com
    - bob@example.com
```

The CR's `metadata.name` is the team's technical name, distinct from `spec.display.name`, which is the human-facing
name shown in the Dash0 UI.
Each entry in `spec.members` is either an email address or an internal member ID (the `dash0.com/id` label value,
for example `user_01ABC...`).
The Dash0 API resolves emails case-insensitively against the organization's members during reconciliation, so no
client-side lookup is needed.
Unresolvable emails cause the synchronization to fail with the offending emails reported on
`status.synchronizationResults[i].synchronizationError`.

Because teams are organization-scoped, the `dataset` of the Dash0 API connection does not apply.

You can opt out of synchronization for individual team resources by adding the Kubernetes label
`dash0.com/enable: false` to the team resource.
If this label is added to a team which has previously been synchronized to Dash0, the operator will delete the
corresponding team in Dash0.

When a team resource has been synchronized to Dash0, the operator will write a summary of that synchronization
operation to its status.
The result of the synchronization operation will be written directly to the team resource status (not to the
Dash0 monitoring resource).
The status will also show whether an error occurred during synchronization.

```yaml
Kind: Dash0Team
...
Status:
  Observed Generation:    1
  Synchronization Status: successful
  Synchronized At:        2026-07-16T12:00:00Z
```

See [Synchronization Status of Dash0 Resources](#synchronization-status-of-dash0-resources) for the meaning of
the status fields.

### Managing Dash0 Datasets

You can manage your Dash0 datasets via the Dash0 operator.
Datasets are an organization-scoped resource in Dash0.

> [!WARNING]
> Deleting a Dash0Dataset resource deletes the dataset in Dash0.
> This also happens when the resource is deleted together with its namespace, for example via
> `kubectl delete namespace`, or when the label `dash0.com/enable: false` is added to the resource.
> See [Deleting a dataset](#deleting-a-dataset) for what is kept and how to restore it.

Pre-requisites for this feature:

* A Dash0 operator configuration resource has to be installed in the cluster.
* The operator configuration resource must have the `apiEndpoint` property.
* The operator configuration resource must have at least one Dash0 export configured with authorization
  (either `token` or `secret-ref`).
* The operator will only pick up dataset resources in namespaces that have a Dash0 monitoring resource deployed.
* Optional: In addition to the global/default API endpoint and authorization described above, it is possible to define
  namespace-specific overrides by providing one or more Dash0 export(s) with an API endpoint and token in the Dash0
  monitoring resource.

With the prerequisites in place, the operator synchronizes dataset resources with the Dash0 backend:

* When a dataset resource is created or changed, the operator creates the dataset in Dash0 if there is no dataset with
  that slug yet, and updates it otherwise.
* A dataset that already exists in Dash0 is only updated when it was created in the Dash0 UI or by this dataset
  resource. A dataset managed by another dataset resource, another cluster or another tool (for example Terraform) is
  left untouched, and the synchronization fails with an error in the status of the resource.
* When a dataset resource is deleted, the operator deletes the dataset in Dash0.

The custom resource definition for Dash0 datasets can be found
[here](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/templates/operator/custom-resource-definition-datasets.yaml).

Here is an example of a dataset resource:

```yaml
apiVersion: dash0.com/v1alpha1
kind: Dash0Dataset
metadata:
  name: staging
spec:
  slug: staging
  display:
    name: Staging
  retention:
    logs: 60d
    traces: 30d
  permissions:
    - role: basic_member
      actions:
        - dataset:read
    - teamId: <team-id>
      actions:
        - dataset:read
        - dataset:write
```

`spec.slug` is the identifier that telemetry and queries use for the dataset.
It is required and cannot be changed after the resource has been created.
`spec.display.name` is the name shown in the Dash0 UI.
All other fields are optional.
A field you omit takes the Dash0 default when the dataset is created, and keeps its current value in Dash0 when the
dataset is updated.

`spec.permissions` grants access to a role (`basic_member`), a team (`teamId`) or a user (`userId`).
The `actions` of each grant name one of the permission levels of the Dash0 UI:

| Level    | `actions`                                         |
|----------|---------------------------------------------------|
| View     | `[dataset:read]`                                  |
| Edit     | `[dataset:read, dataset:write]`                   |
| Maintain | `[dataset:read, dataset:write, dataset:delete]`   |

Dash0 stores a level as the full list of actions it grants.
On a dataset managed by the operator, Maintain is stored without `dataset:write`.
Any other list of actions is rejected when the resource is applied.

If a dataset with the same slug already exists in Dash0, for example because it was created in the Dash0 UI, the
operator takes it over and from then on manages it from the resource.
Do not manage the same slug from two resources, or from the operator and another tool at the same time.

Because datasets are organization-scoped, the `dataset` setting of the Dash0 operator configuration resource does not
apply.

The operator does not check periodically whether the dataset still exists in Dash0.
If the dataset is deleted in Dash0 while the resource still exists, the operator creates it again the next time it
synchronizes the resource, that is, when the resource changes or when the operator restarts.

#### Deleting a dataset

Deleting a dataset in Dash0 is a soft delete:

* Dashboards, views, check rules, synthetic checks, recording rules, SLOs, time series aggregations and
  signal-to-metrics rules of the dataset are kept for 30 days.
* Applying a dataset resource with the same slug within those 30 days restores the dataset together with these
  resources.
* Spam filters are not restored.
* Telemetry of the dataset is removed as its retention expires.

When a dataset resource is deleted while the operator is not running, or while there is no Dash0 API endpoint and token
for its namespace, the dataset stays in Dash0.
This happens, for example, when the Dash0 monitoring resource of the namespace is removed before the dataset resource.

When a dataset resource has been synchronized to Dash0, the operator writes a summary of that synchronization
operation to the status of the resource.
The status also shows whether an error occurred during synchronization, in
`status.synchronizationResults[i].synchronizationError`.

```yaml
Kind: Dash0Dataset
...
Status:
  Synchronization Status: successful
  Synchronized At:        2026-11-17T12:00:00Z
```

### Managing SLOs

You can manage your Dash0 service level objectives (SLOs) via the Dash0 operator.

**Pre-requisites for this feature:**

* A Dash0 operator configuration resource has to be installed in the cluster.
* The operator configuration resource must have at least one connection to the Dash0 API with authorization (either
  `token` or `secretRef`), see [`spec.dash0Api`](configuration.md#operatorconfigurationresource.spec.dash0Api[]).
* The operator will only pick up SLO resources in namespaces that have a Dash0 monitoring resource deployed.
* Optional: In addition to the global/default Dash0 API connections described above, it is possible to define
  namespace-specific overrides via `spec.dash0Api` in the Dash0 monitoring resource, see
  [Namespace-specific Exports and API-sync Overrides](configuration.md#namespace-specific-exports-and-api-sync-overrides).

With the prerequisites in place, the Dash0 operator will watch for SLO resources in all namespaces that have a Dash0
monitoring resource deployed, and synchronize them with the Dash0 backend:

* When a new SLO resource is created, the operator will create a corresponding SLO via Dash0's API.
* When an SLO resource is changed, the operator will update the corresponding SLO via Dash0's API.
* When an SLO resource is deleted, the operator will delete the corresponding SLO via Dash0's API.

The SLOs created by the operator will be in read-only mode in Dash0.

The custom resource definition for SLOs can be found
[here](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/templates/operator/custom-resource-definition-slos.yaml).
The operator supports the Dash0 subset of [OpenSLO](https://openslo.com) v1: a single objective, an inline indicator
over Prometheus sources, and a rolling `28d` window, which is also the default when `timeWindow` is omitted.
The indicator is either a `ratioMetric` or a `thresholdMetric`, and the CRD rejects an indicator that sets both or
neither.
Both kinds of indicator work with both budgeting methods:

* A `ratioMetric` with `budgetingMethod: Occurrences` counts good events against all events.
* A `ratioMetric` with `budgetingMethod: Timeslices` judges every minute by its share of good events, see
  [Ratio SLOs with Time Slices](#ratio-slos-with-time-slices).
* A `thresholdMetric` with `budgetingMethod: Timeslices` judges every minute against a limit, see
  [Threshold SLOs](#threshold-slos).
* A `thresholdMetric` with `budgetingMethod: Occurrences` works the same way and counts every minute as one check, see
  [Threshold SLOs](#threshold-slos).

The `ratioMetric` has exactly one of these shapes:

* `good` and `total`: the share of good events.
* `bad` and `total`: the share of bad events, which Dash0 turns into the share of good events.
* `raw` with `rawType`: a precomputed ratio. Set `rawType` to `success` if the query returns good/total, or to
  `failure` if it returns bad/total.

The CRD rejects any other combination, for example `raw` together with `total`, `raw` without `rawType`, or `rawType`
without `raw`.

With `good` or `bad` and `counter: true` (the default), queries must be bare PromQL vector selectors, so no `rate()`
and no `sum()`.
With `counter: false`, and always with `raw`, a query can be any PromQL expression that returns an instant vector.
A `raw` query must return a single series with a value between 0 and 1, so aggregate it in the query if needed:
Dash0 adds up the series, and a sum above 1 pins the SLI at 100%.
See [Create SLOs](https://dash0.com/docs/dash0/monitoring/alerting/create-slos) for the full document format and
[Manage SLOs as Code](https://dash0.com/docs/dash0/monitoring/alerting/manage-slos-as-code) for the other ways to
apply it.

The API group is `openslo.com`, not the bare `openslo` that OpenSLO documents use, because Kubernetes requires a dot in
custom resource definition groups.
The Dash0 API accepts both, so the same document also works with the Dash0 CLI (`dash0 slos`) and the
[Terraform provider](https://registry.terraform.io/providers/dash0hq/dash0/latest/docs/resources/slo).

```yaml
apiVersion: openslo.com/v1
kind: SLO
metadata:
  name: checkout-availability
  annotations:
    dash0.com/display-name: Checkout availability
    dash0.com/enabled: "true"
spec:
  description: 99 percent of checkout HTTP requests succeed over a rolling 28-day window.
  service: checkout
  budgetingMethod: Occurrences
  timeWindow:
    - duration: 28d
      isRolling: true
  indicator:
    metadata:
      name: checkout-success-ratio
    spec:
      ratioMetric:
        counter: true
        good:
          metricSource:
            type: Prometheus
            spec:
              query: 'http_server_request_duration_seconds_count{service_name="checkout",http_response_status_code!~"5.."}'
        total:
          metricSource:
            type: Prometheus
            spec:
              query: 'http_server_request_duration_seconds_count{service_name="checkout"}'
  objectives:
    - displayName: 99% availability
      target: 0.99
```

#### Threshold SLOs

A `thresholdMetric` indicator has a single query, which Dash0 evaluates once per minute (a time slice).
The objective sets `op` (`lt`, `lte`, `gt` or `gte`) and `value`, the limit in the unit of the query result.
A minute is good when the comparison of the query result with `value` holds, and `target` (or `targetPercent`) is the
share of good minutes in the window.
When the query returns several series, the worst one decides, which is the highest value for `lt` and `lte` and the
lowest value for `gt` and `gte`.
With `budgetingMethod: Timeslices`, `timeSliceWindow` and `timeSliceTarget` are optional, and if you set them, they
must be `1m` and `1`.
With `budgetingMethod: Occurrences`, Dash0 evaluates the SLO in the same way and counts every minute as one check, so
`target` is again the share of good minutes.
The CRD requires `op` and `value` with a `thresholdMetric`, and rejects `timeSliceWindow` and `timeSliceTarget` with
`Occurrences`.
The query has to return an instant vector and can read ranges of at most `1m`, such as `rate(...[1m])`.
See [Threshold SLIs with time slices](https://dash0.com/docs/dash0/monitoring/alerting/create-slos#threshold-slis-with-time-slices)
for all rules of the query, which the Dash0 API checks when the operator synchronizes the SLO.

```yaml
apiVersion: openslo.com/v1
kind: SLO
metadata:
  name: checkout-latency
  annotations:
    dash0.com/display-name: Checkout latency
spec:
  description: The p95 latency of checkout HTTP requests stays below 500 ms in 99 percent of all minutes.
  service: checkout
  budgetingMethod: Timeslices
  indicator:
    metadata:
      name: checkout-p95-latency
    spec:
      thresholdMetric:
        metricSource:
          type: Prometheus
          spec:
            query: 'histogram_quantile(0.95, sum by (le) (rate(http_server_request_duration_seconds_bucket{service_name="checkout"}[1m])))'
  objectives:
    - displayName: p95 latency below 500 ms
      op: lt
      value: 0.5
      target: 0.99
```

The histogram records seconds, so `value: 0.5` is 500 ms.

#### Ratio SLOs with Time Slices

A `ratioMetric` indicator with `budgetingMethod: Timeslices` judges every minute (a time slice) by the ratio of good
events in that minute.
A minute is good when its ratio is at least `timeSliceTarget`, and `target` (or `targetPercent`) is the share of good
minutes in the window.
A minute without events has no ratio and is not counted.
`timeSliceTarget` is required and must be greater than 0 and at most 1.
`timeSliceWindow` is optional, and if you set it, it must be `1m`.
The CRD rejects `op` and `value` with a `ratioMetric`, since `timeSliceTarget` sets the limit of a minute.
The queries follow the same rules as with `Occurrences`.
With `counter: true`, Dash0 counts the events of every minute itself.
With `counter: false`, and always with `raw`, Dash0 checks the query of every minute with the rules of a threshold
query, so a query can read ranges of at most `1m`.

```yaml
apiVersion: openslo.com/v1
kind: SLO
metadata:
  name: checkout-good-minutes
  annotations:
    dash0.com/display-name: Checkout good minutes
spec:
  description: At least 95 percent of checkout HTTP requests succeed in 99 percent of all minutes.
  service: checkout
  budgetingMethod: Timeslices
  indicator:
    metadata:
      name: checkout-success-ratio
    spec:
      ratioMetric:
        counter: true
        good:
          metricSource:
            type: Prometheus
            spec:
              query: 'http_server_request_duration_seconds_count{service_name="checkout",http_response_status_code!~"5.."}'
        total:
          metricSource:
            type: Prometheus
            spec:
              query: 'http_server_request_duration_seconds_count{service_name="checkout"}'
  objectives:
    - displayName: 99% good minutes
      timeSliceTarget: 0.95
      target: 0.99
```

The operator creates the SLOs in the dataset of the Dash0 API connection that applies to their namespace,
see [Target Dataset of Synchronized Resources](#target-dataset-of-synchronized-resources).

You can opt out of synchronization for individual SLO resources by adding the Kubernetes label `dash0.com/enable: false`
to the SLO resource.
If this label is added to an SLO which has previously been synchronized to Dash0, the operator will delete the
corresponding SLO in Dash0.

When an SLO resource has been synchronized to Dash0, the operator will write a summary of that synchronization operation
to the SLO resource status directly.
The status will also show whether an error occurred during synchronization.

```yaml
apiVersion: openslo.com/v1
kind: SLO
...
Status:
  Observed Generation:    1
  Synchronization Status: successful
  Synchronized At:        2026-01-15T10:00:00Z
```

See [Synchronization Status of Dash0 Resources](#synchronization-status-of-dash0-resources) for the meaning of
the status fields.

### Synchronization Status of Dash0 Resources

The operator writes the result of each reconciliation to the status of the resource types it owns (synthetic checks,
views, notification channels, spam filters, evals, signal-to-metrics, telemetry transformation rules, time series
aggregations, sampling rules, teams and SLOs).
The status has the following fields:

* `observedGeneration`: the `metadata.generation` of the resource that the operator has processed most recently.
  When it is equal to `metadata.generation`, the status reflects the current spec of the resource.
  Tools that evaluate the status of Kubernetes resources (for example `kstatus`-based tools like Flux, or
  `helm install --wait`) use this field to wait until the operator has processed a change.
* `synchronizationStatus`: one of
  * `successful`: the resource has been synchronized to all Dash0 API endpoints and datasets,
  * `partially-successful`: the synchronization failed for some endpoints or datasets,
  * `failed`: the synchronization failed for all endpoints and datasets, or the resource is invalid (see
    `validationIssues`),
  * `not-synchronized`: the operator has not attempted to synchronize the resource, because synchronization is not
    configured for it (for example, there is no Dash0 monitoring resource in the namespace), a precondition is not met
    (for example, no Dash0 API config is available), or the operator could not process the resource.
* `synchronizationSkippedReason`: the reason why the resource has not been synchronized.
  It is only set when `synchronizationStatus` is `not-synchronized`.
* `synchronizedAt`: the time of the most recent synchronization.
  It is absent when the resource has never been synchronized.
* `synchronizationResults`: the result per Dash0 API endpoint and dataset of the most recent synchronization.
* `validationIssues`: the reasons why the resource is invalid, if any.

When a synchronization is skipped, `synchronizedAt` and `synchronizationResults` keep the values of the most recent
synchronization, so they can describe an older generation of the resource than `observedGeneration`.
When the Dash0 API config is temporarily unavailable (for example, while the operator starts), a status that already
reflects a synchronization of the current generation is kept.

For example, a view in a namespace without a Dash0 monitoring resource has the following status:

```yaml
Kind: Dash0View
...
Status:
  Observed Generation:            1
  Synchronization Status:         not-synchronized
  Synchronization Skipped Reason: There is no Dash0 monitoring resource in namespace my-namespace.
  Synchronization Results:        []
```

### Alerting on Synchronization Failures

Besides writing synchronization results to the status of Kubernetes resources, the operator reports them in its
[self-monitoring](configuration.md#operatorconfigurationresource.spec.selfMonitoring.enabled) telemetry, so you can
alert on resources that cannot be synchronized:

* `dash0.operator.manager.api_sync.unsynchronized_resources` is a gauge with one time series per resource (and dataset)
  whose most recent synchronization was not successful. A resource is reported until it has been synchronized
  successfully, has been deleted, or is no longer subject to synchronization. This is the recommended metric for
  alerting, since it reflects the current state, also for errors that the operator does not retry (like an invalid
  resource rejected by the Dash0 API). The attributes describe the most recent synchronization attempt.
  The gauge also reports resources that cannot be synchronized because a precondition fails before a request is sent
  to the Dash0 API (see `error.type` below). A resource for which synchronization is not configured (no Dash0
  monitoring resource in the namespace, no `dash0Api`, synchronization disabled) is not reported. An auth token in
  the operator configuration resource that cannot be resolved is not reported either. In that case, PrometheusRule and
  PersesDashboard resources are no longer synchronized at all and are removed from the gauge.
* `dash0.operator.manager.api_sync.synchronizations` is a counter for synchronization attempts, by outcome.

Both metrics have the following attributes:

| Attribute                                | Description                                                                           |
|------------------------------------------|---------------------------------------------------------------------------------------|
| `dash0.operator.sync.resource.kind`      | The Kubernetes kind of the resource, for example `PrometheusRule` or `Dash0View`.     |
| `dash0.operator.sync.resource.namespace` | The namespace of the resource (empty for cluster-scoped resources).                   |
| `dash0.operator.sync.resource.name`      | The name of the resource (gauge only).                                                |
| `dash0.operator.sync.dataset`            | The Dash0 dataset the resource is synchronized to (not set for failed preconditions). |
| `dash0.operator.sync.status`             | `successful` (counter only), `partially-successful` or `failed`.                      |
| `dash0.operator.sync.action`             | `upsert` or `delete` (counter only).                                                  |
| `http.response.status_code`              | The highest HTTP status code returned by the Dash0 API, if any (gauge only).          |
| `error.type`                             | The precondition that failed, if no request has been sent (see below).                |

The log record the operator writes for each synchronization carries the same attributes, except that the log record for
a failed precondition has no `dash0.operator.sync.action` and no `dash0.operator.sync.dataset`.

`error.type` has one of the following values:

* `monitoring_resource_lookup_failed`: the Dash0 monitoring resource of the namespace could not be looked up. The
  operator does not retry this, the resource stays reported until it is synchronized again.
* `api_config_unavailable`: the Dash0 monitoring resource of the namespace configures API access (`dash0Api`), but
  the auth token of none of its Dash0 API connections can be resolved. Right after the operator has started, resources can be
  reported with this value (and counted as failed synchronization attempts) for a short time, until the operator has
  processed the Dash0 monitoring resource of the namespace. Use a `for` duration in the check rule, like in the example
  below, to not alert on that.

Here is an example of a check rule that fires for every resource that cannot be synchronized, with the namespace and
the name of the resource available as template variables:

```yaml
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: dash0-operator-sync-failures
spec:
  groups:
    - name: dash0-operator
      rules:
        - alert: Dash0OperatorSynchronizationFailed
          expr: |
            max by (k8s_cluster_name, dash0_operator_sync_resource_kind, dash0_operator_sync_resource_namespace, dash0_operator_sync_resource_name) (
              {otel_metric_name="dash0.operator.manager.api_sync.unsynchronized_resources"}
            ) > 0
          for: 5m
          annotations:
            summary: >-
              {{ $labels.dash0_operator_sync_resource_kind }}
              {{ $labels.dash0_operator_sync_resource_namespace }}/{{ $labels.dash0_operator_sync_resource_name }}
              cannot be synchronized to Dash0 in cluster {{ $labels.k8s_cluster_name }}
```

### Infrastructure-as-Code Only Mode (Disable Telemetry Collection)

If you use the Dash0 operator only for infrastructure-as-code purposes, and not to collect telemetry in the cluster,
you can set the Helm flag `operator.telemetryCollectionEnabled=false`.
In this mode, the operator will not deploy any OpenTelemetry collectors to the cluster (except in SCE-only mode, see
below), and no telemetry will be collected.

By default, the operator Helm chart will set up all necessary Kubernetes RBAC permissions to manage OpenTelemetry
collectors and the target allocator.
If set to false, these RBAC permissions will not be granted (except for the permissions to manage OpenTelemetry
collectors in SCE-only mode), and the operator will run with a reduced set of RBAC permissions.

If `operator.telemetryCollectionEnabled=false` is set, it will not be possible to set
[`spec.telemetryCollection.enabled`](configuration.md#operatorconfigurationresource.spec.telemetryCollection.enabled)
to `true` in the [Dash0OperatorConfiguration](configuration.md#configuring-the-dash0-backend-connection), since the required RBAC
permissions have not been granted.
To enable telemetry collection later on, it is required to change this Helm value to `true` and perform a
`helm upgrade --install` with the updated setting.

If the operator is installed with `telemetryCollectionEnabled=true`, and the flag is later flipped to false via
`helm upgrade`, the operator will not remove its managed OpenTelemetry collectors, nor the associated resources
(config maps, cluster roles, roles & bindings, services etc.) from the cluster.
It cannot, because `telemetryCollectionEnabled=false` implies that the necessary RBAC permissions for managing these
resources (including the permission to delete these resources) are not granted to the operator manger.
The recommended resolution is to uninstall the operator from the cluster entirely, then re-install with
`telemetryCollectionEnabled=false`.

If `operator.signalControl.enabled=true` is set as well, the operator runs in
[SCE-only mode](signal-control-edge.md#sce-only-mode) and deploys the SignalControl collector and the Edge Proxy.

Dash0 resources are only synchronized in namespaces that have a Dash0Monitoring resource.
Instead of deploying a Dash0Monitoring resource to each namespace, you can let the operator create them with
[automatic namespace monitoring](configuration.md#automatic-namespace-monitoring), by setting
`operator.autoMonitorNamespaces.enabled=true`.
With telemetry collection disabled, the automatically created Dash0Monitoring resources have workload instrumentation,
log collection, event collection and Prometheus scraping turned off.
For automatic namespace monitoring, the operator needs permissions to list and watch namespaces cluster-wide, and to
list jobs in its own namespace; the Helm chart grants them regardless of `operator.telemetryCollectionEnabled`.
