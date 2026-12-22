# Kubectl Connector

The kubectl connector is a component of the Dash0 operator that runs **read-only** `kubectl` commands in your cluster on demand, on behalf of Dash0.
It is the one workload the operator deploys that Dash0 reaches from the outside, and it does so over an outbound connection that the connector opens itself.

Two use cases are built on the kubectl connector:

* **Agent0.**
  [Agent0](https://www.dash0.com/agent0) is Dash0's observability and SRE assistant.
  It investigates incidents, analyzes telemetry across signals, and answers questions about your systems.
  Sometimes telemetry alone does not tell the full story though: when a pod is restarting, a workload is not receiving traffic, or a rollout is stuck, the answer is in the state of the cluster, such as resource limits, readiness probes, node conditions or service selectors.
  With the kubectl connector, Agent0 can run the same **read-only** `kubectl` commands you would run yourself while an investigation is running, executed from inside the cluster and returned to Agent0 as if it had a terminal attached to it.
* **Reading the YAML of Kubernetes resources on demand.**
  Dash0 can show the current YAML of a Kubernetes resource of your cluster by reading it through the kubectl connector when it is requested.
  The YAML is not collected or stored up front, it is read from the cluster at the time it is asked for.
  This works from operator version 0.159.0 on.

Both use cases share the same deployment, the same permissions, and the same security mechanisms, which are described below.

> **Note:** The kubectl connector is currently in beta.
> It is disabled by default.

## Table of Contents

- [How It Works](#how-it-works)
- [Benefits](#benefits)
- [Security](#security)
- [Enabling the Kubectl Connector](#enabling-the-kubectl-connector)
- [Opting Out via the Dash0OperatorConfiguration Resource](#opting-out-via-the-dash0operatorconfiguration-resource)
- [Verifying the Setup](#verifying-the-setup)
- [Disabling the Kubectl Connector Again](#disabling-the-kubectl-connector-again)
- [Names and Operator Versions](#names-and-operator-versions)
- [Renamed Helm Values and Operator Configuration Fields](#renamed-helm-values-and-operator-configuration-fields)

## How It Works

When the kubectl connector is enabled, the operator deploys one additional workload into the operator's namespace.
It is a small deployment plus a dedicated service account, cluster role and cluster role binding.

The kubectl connector opens a single **outbound**, TLS-secured connection to the Dash0 backend.
It uses this connection to wait for incoming `kubectl` command requests.
The kubectl connector does not listen on any port, it does not need an ingress, and it does not require you to open your Kubernetes API server to the internet or hand any cluster credentials to Dash0.
Clusters behind a firewall or NAT work without extra network configuration.

When Dash0 needs to look at your cluster, for example because Agent0 is running an investigation, or because someone asks for the YAML of a resource, it sends a `kubectl` command over that connection.
The kubectl connector validates the command, runs it inside the cluster with its own restricted read-only service account, and returns the output and exit code.
Every cluster with a connected kubectl connector shows up to Agent0 as a `kubectl` context it can switch to, so Agent0 can work across several clusters in one investigation.

Nothing is executed proactively or on a schedule: the connector is idle until a request arrives.

## Benefits

* **The desired state, not just the observed state.**
  The operator's collectors already report that a pod was OOM-killed, that a rollout happened, or that a node went `NotReady`, as metrics and as Kubernetes events.
  What no telemetry signal carries is the manifest behind it: the memory limit that is too low, the readiness probe with a one-second timeout, the image tag that changed, the node selector that nothing matches.
  That is what turns a symptom into a root cause, and being able to read it is what the kubectl connector adds.
* **Resource types that emit no telemetry at all.**
  Services and their selectors, endpoint slices, ingresses, network policies, persistent volume claims and storage classes, resource quotas and limit ranges, horizontal pod autoscalers, pod disruption budgets, RBAC objects, admission webhook configurations, node taints and allocatable capacity.
  A service whose selector matches nothing, or a network policy that drops the traffic, produces no telemetry saying so, it is only visible in the resources themselves.
* **No manual copy-and-paste.**
  No more pasting `kubectl` output into a chat window to get help interpreting it.
* **No inbound access to your cluster.**
  The connection is established from inside your cluster, outbound only.
  Your API server stays private and no kubeconfig or API server credential ever leaves the cluster.
* **Namespaces without telemetry.**
  Log and event collection are enabled per namespace, so a namespace nobody has onboarded yet is exactly the one with nothing to look at in Dash0.
  Agent0 can still inspect it if you ask it to, which also makes "why is this namespace not sending any data" a question it can answer.
* **You stay in control of the level of access.**
  The permissions the kubectl connector effectively has in your cluster are Kubernetes RBAC rules that you can inspect, and narrow (or widen) at any time.
* **Multi-cluster investigations.**
  Each cluster running a kubectl connector is available to Agent0 as a separate context.
* **Diagnostics for the operator itself.**
  The default permissions include the Dash0 custom resources and the third-party resources the operator reconciles, so Agent0 can also help troubleshoot your Dash0 operator setup.

## Security

Giving an AI assistant access to a production cluster is a decision that deserves scrutiny.
The kubectl connector is therefore built in layers:
* the RBAC rules bound what is possible at the Kubernetes level,
* the built-in command validation bounds what the kubectl connector will even attempt, and
* the built-in secret redaction bounds what can leave the cluster, preventing secret exfiltration via the kubectl connector, whichever Dash0 feature requests the data.

### Read-Only by Design

The service account of the kubectl connector is granted the verbs `get` and `list` only.
There is no `create`, `update`, `patch`, `delete`, `watch`, `exec`, or `port-forward`, and no wildcard verb.
Neither Agent0 nor any other client can change anything in your cluster through the kubectl connector, and none can get a shell into any of your containers.

This read-only restriction is enforced, not merely documented: if you configure custom RBAC rules (see below) that contain any other verb, this is considered a validation error and the Helm installation fails.

By default, the connector has **no access to Kubernetes secrets and no access to ConfigMaps** at all.

The kubectl connector uses a dedicated service account with a restricted ClusterRole.
The restricted permissions that it grant apply to every namespace.
The kubectl connector is not restricted to the namespaces with a Dash0Monitoring resource.

### Customizable RBAC Rules

By default, the operator grants read-only access to a fixed set of well-known resource types: pods, the workload resource types, namespaces, nodes, services and other core resources, the networking and storage resource types, RBAC objects, resource metrics for `kubectl top`, the Dash0 custom resources, and the Prometheus and Perses custom resources the operator reconciles.
You can review the default resource types it has access to [here](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/files/kubectl-connector-default-cluster-role-rules.yaml).

You can replace that list entirely with the Helm value `operator.kubectlConnector.clusterRole.rules`, either to grant access to fewer resource types, or to add a resource type the defaults do not cover.
See [Restricting or Widening the Permissions](#restricting-or-widening-the-permissions) below.

`kubectl`'s API discovery is normally covered by the `system:discovery` cluster role, which is bound to the group `system:authenticated`.
On a cluster where that binding has been removed (a common hardening step), API discovery fails and no command works at all.
The default rules therefore grant `get` on exactly the non-resource URLs that `system:discovery` covers:

```yaml
- nonResourceURLs:
    ["/api", "/api/*", "/apis", "/apis/*", "/healthz", "/livez", "/openapi", "/openapi/*", "/readyz", "/version",
     "/version/"]
  verbs: ["get"]
```

Custom rules replace the default rules entirely, so they have to carry that rule as well.
Prefer the explicit list over the wildcard `nonResourceURLs: ["*"]`: the wildcard also grants the API server's own `/metrics` and `/debug/pprof` endpoints, and a heap profile of the API server exposes whatever it holds in memory, secret material included.

> **Note:** The default rules allow read-only access to RBAC-related resources, such as `Clusterroles`, `ClusterRoleBindings`, `Roles`, `RoleBindings`, and `ServiceAccounts`.
> This allows Agent0 to reason about its own permissions and also investigate permission issues of other workloads.

### Command Validation

On top of RBAC, the kubectl connector validates every incoming command before executing it.
This is defense in depth: even a request that RBAC would permit is rejected when it does not fit the read-only contract.

* **Only `kubectl`.**
  No other executable can be invoked.
  There is no shell, no pipe, no redirection.
* **Only read-only `kubectl` commands.**
  The allowlist is `api-resources`, `api-versions`, `auth`, `cluster-info`, `explain`, `get`, `top` and `version`.
  `logs` and `events` are supported as well, but are disabled by default, because their output cannot be redacted (see [Allowed kubectl Commands](#allowed-kubectl-commands)).
  When `events` is disabled, reading events via `kubectl get events` is rejected as well.
  Everything else — `apply`, `delete`, `edit`, `exec`, `port-forward`, `scale`, `patch`, and any command a future `kubectl` release might add — is rejected.
  `kubectl describe` is rejected as well, although it only reads: it renders a resource in a text format that cannot be parsed, so the credentials the resource may hold cannot be removed from its output.
  Agent0 reads a resource with `kubectl get -o yaml` instead, which returns the same content with its credentials redacted.
* **Subcommands are restricted where needed.**
  `auth` is only allowed as `auth can-i`, never as `auth reconcile`, which would write roles and role bindings.
  `cluster-info` is only allowed bare, never as `cluster-info dump`.
* **Flags are allowlisted.**
  Rejected are flags that would redirect the request (`--raw`), select a different cluster or identity (`--server`, `--kubeconfig`, `--context`, `--as`, `--token`), weaken transport security, read local files (`-f`, `-k`), stream (`-w`, `--follow`), or log full HTTP request and response bodies (`-v`, which would expose resource contents at verbosity 8 and above; it is rejected at every level).
* **Output formats are allowlisted.**
  The file-based template formats (`go-template-file`, `jsonpath-file`, `custom-columns-file`) are rejected outright.
  So are the formats that can reshape a response and thereby hide a credential from the redaction (`-o go-template`, `-o template`, `-o jsonpath`, `-o jsonpath-as-json`, `-o custom-columns` and `--template`), as well as `-o kyaml`, which the connector does not redact yet.
  What remains is `-o json` and `-o yaml`, whose response is redacted, and the formats that expose no resource content at all (`-o name`, `-o wide`, the default table output).
* **Sorting cannot be used to read a credential.**
  `kubectl` evaluates a `--sort-by` expression against the resources before the connector sees them, so sorting by a field that is redacted would leak the order of its values.
  Only a plain path below `metadata` or `status` may be sorted by, and not `metadata.annotations`.
* **Secret contents are refused by the connector itself**, independent of your RBAC rules.
  Listing secrets and checking whether a particular one exists is possible if you grant access to secrets; serializing their data is not.
* **Commands are bounded.**
  Each invocation has a timeout, and the captured output is capped, so a single command cannot exhaust the pod's memory.

### Secret Redaction

The connector parses every response that renders resource content and removes the credentials before it is sent back.
This is not limited to the resource types that are known to carry credentials: any resource can hold one, a third-party custom resource just as well as a Dash0 one, so every `kubectl get -o json` and `kubectl get -o yaml` response is inspected, whatever resource type it renders.
Redacted are:

* the literal values of the environment variables of every container of any workload (pods, deployments, daemon sets, stateful sets, replica sets, jobs, cron jobs, controller revisions, …),
* the command line of every container — `command` and `args` — where a credential is passed as routinely as it is in an environment variable,
* the header values of HTTP probes and lifecycle hooks of any workload,
* all credential fields of the Dash0 custom resources — the Dash0 authorization token, exporter headers, the credentials of notification channel integrations, and the credentials a synthetic check sends with its request,
* the credentials of the Prometheus operator and Perses custom resources the default rules grant access to — for example proxy URLs, OAuth2 token URLs and parameters, the query parameters of scrape and probe configurations, and the access keys of service discovery configurations in `ScrapeConfig` resources,
* the fields `token` and `password`, and header and query parameter values, wherever they occur — which is what covers a resource type the connector has no specific knowledge of,
* the termination messages of containers with `terminationMessagePolicy: FallbackToLogsOnError`, while `kubectl logs` is disabled, since these messages can contain the last lines of the container's log,
* the `kubectl.kubernetes.io/last-applied-configuration` annotation, which holds a verbatim copy of the applied manifest, and the equivalent copies other tools embed in annotations, wherever in the resource they sit,
* the JSON and YAML content of ConfigMaps, if you granted access to ConfigMaps via custom RBAC rules (best effort, see the caveats below).

Redaction is fail-closed.
The connector only returns output it can inspect: the output formats and the `kubectl` commands whose result cannot be redacted are rejected for every resource type (see [Command Validation](#command-validation) above).
A response that turns out not to be parseable — for example because it hit the output size cap and was truncated — is withheld entirely rather than handed out unredacted.

The redaction of ConfigMap content is best-effort.
The connector inspects every `data` and `binaryData` value that parses as a JSON or YAML object or list and replaces the values of the key names it knows (`token`, `password`, `headers`, `queryParameters`, `httpHeaders`, `env`, `command`, `args`).
A credential in a format it cannot parse — a properties file, a shell script — or under a key name it does not know is returned unredacted.
Only grant access to ConfigMaps if they do not contain secrets, or if this redaction is sufficient for your setup.

#### What Is Not Redacted

Redaction matches credentials by field name, so a credential a resource keeps under a name the connector does not know is returned as-is.
This is the limit of what it can do for a resource type it has no specific knowledge of: the fields listed above are covered everywhere, but a custom resource that stores an API key in a field of its own is not.

**Pod logs and Kubernetes events** are not redacted at all.
The output of `kubectl logs` is whatever your application wrote, and the message of an event is whatever a controller put into it — neither is a resource document that could be parsed and inspected.
For that reason, `kubectl logs` and `kubectl events` are disabled by default, and the default RBAC rules do not grant access to pod logs or events.
If you enable them (see [Allowed kubectl Commands](#allowed-kubectl-commands)) and your applications log credentials, or a controller quotes one into an event, these log lines and events are visible to Agent0.

Likewise, if you grant access to additional resource types via custom RBAC rules, consider whether those resources can hold sensitive values — anything that leaves the cluster is accessible to everyone who has access to your Dash0 organization and can use Agent0.

### Workload Hardening

The kubectl connector pod runs as a non-root user, with a read-only root filesystem, without privilege escalation, and with all Linux capabilities dropped.
It has a memory limit and does not request or use persistent storage.

## Enabling the Kubectl Connector

The kubectl connector needs to be enabled via the Helm values of the operator.
Add the following settings to the values of your installation and apply them with `helm upgrade`:

```yaml
operator:
  kubectlConnector:
    enabled: true
    serverAddress: REPLACE THIS WITH THE OUTBOUND-CONNECTOR ENDPOINT, SEE BELOW
    token: REPLACE THIS WITH YOUR DASH0 AUTH TOKEN
```

Both `serverAddress` and a token are mandatory when `operator.kubectlConnector.enabled` is `true`.
The `serverAddress` can be copied from https://app.dash0.com/goto/settings/endpoints?endpoint_type=outbound_connector.
The authorization token is the same kind of token used for the configuration and telemetry export.
Auth tokens can be managed and copied from https://app.dash0.com/settings/auth-tokens.

### Helm Values

All values live under `operator.kubectlConnector` and are ignored when `operator.kubectlConnector.enabled` is `false`.
With operator versions up to 0.166.0, and as a deprecated alias in later versions, they live under `operator.agent0Connector`, see [Renamed Helm Values and Operator Configuration Fields](#renamed-helm-values-and-operator-configuration-fields).

| Value                         | Default                      | Description                                          |
|-------------------------------|------------------------------|------------------------------------------------------|
| `enabled`                     | `false`                      | Deploys the kubectl connector, enables the feature    |
| `serverAddress`               | `""`                         | The Dash0 Outbound Connector endpoint, see above     |
| `token`                       |                              | Dash0 auth token; alternatively use `secretRef`      |
| `secretRef.name`              |                              | Name of the secret holding the auth token            |
| `secretRef.key`               |                              | Key within that secret, ignored when `token` is set  |
| `maxConcurrentCommands`       | `2`                          | How many commands run at the same time               |
| `containerResources`          | 256Mi limit / 64Mi request   | Resource settings for the kubectl connector container |
| `clusterRole.rules`           | `[]` (the built-in defaults) | Custom read-only RBAC rules, replacing the defaults  |
| `allowedKubectlCommands`      | all except `logs`, `events`  | The `kubectl` commands the connector may run, see below     |
| `labels`, `annotations`       | `{}`                         | Additional labels and annotations for the deployment |
| `podLabels`, `podAnnotations` | `{}`                         | Additional labels and annotations for the pod        |
| `tolerations`                 | `[]`                         | Tolerations for the kubectl connector pod             |
| `nodeAffinity`                | Linux nodes not opted out    | Node affinity for the kubectl connector pod           |

### Providing the Authorization Token via a Secret

Instead of passing the token as a Helm value, you can reference a Kubernetes secret.
Create the secret in the operator's namespace:

```console
kubectl create secret generic \
  dash0-kubectl-connector-authorization-secret \
  --namespace dash0-system \
  --from-literal=token=auth_...your-token-here...
```

Then reference it:

```yaml
operator:
  kubectlConnector:
    enabled: true
    serverAddress: <the address provided by Dash0>
    secretRef:
      name: dash0-kubectl-connector-authorization-secret
      key: token
```

If both `token` and `secretRef` are provided, `token` has priority and `secretRef` is ignored.

### Using the Operator Only for the Kubectl Connector

You can also deploy the operator only to manage the kubectl connector, without collecting telemetry or using any of its other capabilities.

The operator only deploys the kubectl connector while a `Dash0OperatorConfiguration` resource exists, so the `Dash0OperatorConfiguration` needs to be created manually, or you can let the Helm chart create it.
The latter requires `operator.dash0Export` to be enabled, with an endpoint and a token.

The following values deploy only the kubectl connector, and keep the operator's self-monitoring enabled, that is, the operator still sends its own telemetry to Dash0 (but does not collect any other telemetry in the cluster):

```yaml
operator:
  dash0Export:
    enabled: true
    endpoint: REPLACE THIS WITH YOUR DASH0 INGRESS ENDPOINT
    token: REPLACE THIS WITH YOUR DASH0 AUTH TOKEN
    # omitting the apiEndpoint setting disables the Dash0 API synchronization feature
  telemetryCollectionEnabled: false
  kubectlConnector:
    enabled: true
    serverAddress: REPLACE THIS WITH THE OUTBOUND-CONNECTOR ENDPOINT
    token: REPLACE THIS WITH YOUR DASH0 AUTH TOKEN
```

To switch off self-monitoring as well, add `selfMonitoringEnabled: false`.

Refer to [Configuring the Dash0 Backend Connection](configuration.md#configuring-the-dash0-backend-connection) for more information on managing the `Dash0OperatorConfiguration` directly (without letting the Helm manage that resource).

### Restricting or Widening the Permissions

The Helm value `operator.kubectlConnector.clusterRole.rules` **replaces** the [default rules](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/files/kubectl-connector-default-cluster-role-rules.yaml), it is not merged with the default rules.
To start from the current defaults, read them from the cluster and edit the copy:

```console
kubectl get clusterrole dash0-operator-manager-kubectl-connector-ro -o yaml
```

A minimal, deliberately narrow example that only allows looking at pods, the workload resources, and a few core resource types (namespaces, nodes, services):

```yaml
operator:
  kubectlConnector:
    clusterRole:
      rules:
        - apiGroups: [""]
          resources: ["pods", "namespaces", "nodes", "services"]
          verbs: ["get", "list"]
        - apiGroups: ["apps"]
          resources: ["daemonsets", "deployments", "replicasets", "statefulsets"]
          verbs: ["get", "list"]
        - apiGroups: ["authorization.k8s.io"]
          resources: ["selfsubjectaccessreviews", "selfsubjectrulesreviews"]
          verbs: ["create"]
        - nonResourceURLs:
            ["/api", "/api/*", "/apis", "/apis/*", "/healthz", "/livez", "/openapi", "/openapi/*", "/readyz",
             "/version", "/version/"]
          verbs: ["get"]
```

> **Important:** Allowing access to additional resources can have security implications.
When you set up custom rules here, it becomes your responsibility to make sure they still match your security needs.
Only grant access to additional resources types when you are confident that it cannot be used to access sensitive data (auth tokens, credentials, API secrets, PII etc.) in the cluster.
Failure to do so makes that sensitive data accessible to anyone who has access to your Dash0 organization.
If in doubt, prefer to leave the default rules in place.

A few things to keep in mind:

* Only read-only rules are accepted: `get` and `list` for any resource (exception: `create` for `selfsubjectaccessreviews`/`selfsubjectrulesreviews`).
  Any other verb, including the wildcard `*`, makes the Helm installation fail.
* Prefer naming resource types explicitly over granting a wildcard.
* Widening access can have security implications.
  Only grant access to a resource type when you are confident that it cannot be used to read credentials out of the cluster; see [Secret Redaction](#secret-redaction) for what the connector does and does not redact.
* Custom rules replace the default rules entirely, which includes the rule for the non-resource URLs `kubectl` needs for API discovery.
  Carry that rule over, listing the URLs explicitly rather than granting `nonResourceURLs: ["*"]`.
  See [Customizable RBAC Rules](#customizable-rbac-rules) above.

### Allowed kubectl Commands

The Helm value `operator.kubectlConnector.allowedKubectlCommands` controls which `kubectl` commands the kubectl connector executes on behalf of Dash0.
The defaults are:

```yaml
operator:
  kubectlConnector:
    allowedKubectlCommands:
      api-resources: true
      api-versions: true
      auth: true
      cluster-info: true
      events: false
      explain: true
      get: true
      logs: false
      top: true
      version: true
```

Helm merges the map you provide with these defaults.
To disable a command that is enabled by default, set it to `false` explicitly; commands you do not list keep their default value.
This setting can only restrict the set of commands, it cannot add new ones: commands the kubectl connector always rejects (like `kubectl describe`, or any command that modifies the cluster) cannot be enabled here.
Listing a key that is not in the list above, or disabling all commands, makes the Helm installation fail.
Disabling `get` is not recommended, it is the command that Agent0 and the YAML read rely on most; to switch off the kubectl connector, set `operator.kubectlConnector.enabled=false` instead.

`kubectl logs` and `kubectl events` are disabled by default, because their output is not redacted (see [What Is Not Redacted](#what-is-not-redacted)).
Only enable them if you are sure that no credentials, API tokens, secrets or customer PII end up in the logs or events in your cluster.
Note that pod logs and Kubernetes events can also be collected as telemetry by the operator, which makes them available to Agent0 without enabling these commands.

Allowing a command does not grant the RBAC permissions it needs, and the default rules do not include access to pod logs or events.
To enable both commands, set the respective flags and add the required rules to your custom rules, on top of the [default rules](https://github.com/dash0hq/dash0-operator/blob/main/helm-chart/dash0-operator/files/kubectl-connector-default-cluster-role-rules.yaml) (or whichever rules you start from):

```yaml
operator:
  kubectlConnector:
    allowedKubectlCommands:
      logs: true
      events: true
    clusterRole:
      rules:
        # ... the default rules or your own custom rules ...
        - apiGroups: [""]
          resources: ["pods/log", "events"]
          verbs: ["get", "list"]
        - apiGroups: ["events.k8s.io"]
          resources: ["events"]
          verbs: ["get", "list"]
```

### Concurrency and Sizing

`operator.kubectlConnector.maxConcurrentCommands` (default: `2`) controls how many commands run at the same time.
The limit is memory-bound, not CPU-bound: a single command can peak at roughly 90 MiB, which is what the default memory limit of 256Mi accommodates for two concurrent commands.

Raising `maxConcurrentCommands` therefore requires raising `containerResources.limits.memory` and `containerResources.gomemlimit` accordingly, otherwise the pod can be OOM-killed when several large responses coincide.
Consider raising it when several clients, for example several Agent0 sessions, routinely work with the same cluster at the same time.
Lowering it to `1` is not recommended: one slow command then blocks every request behind it until it times out.

### Scheduling the Pod

By default, the kubectl connector pod is scheduled on any Linux node that is not labelled `dash0.com/enable=false`.
Use `operator.kubectlConnector.tolerations` and `operator.kubectlConnector.nodeAffinity` to change that, for example to keep it off tainted nodes or to pin it to a specific node pool.

## Opting Out via the Dash0OperatorConfiguration Resource

The Helm value is the master switch.
In addition, the `Dash0OperatorConfiguration` resource has an **opt-out** switch, which is useful to disable the kubectl connector temporarily without running `helm`.

```yaml
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0OperatorConfiguration
metadata:
  name: dash0-operator-configuration-resource
spec:
  kubectlConnector:
    enabled: false
```

The semantics are:

* The setting is optional.
  When it is absent, the Helm value decides.
* Setting it to `false` prevents the operator from deploying the kubectl connector, even when the kubectl connector is enabled via Helm.
* Setting it to `true` while the kubectl connector is disabled via Helm is a validation error.
  This resource can only opt out of the Helm value, it cannot enable the kubectl connector on its own — the connector needs configuration (the server address, the token, the RBAC permissions) that only the Helm chart provides, plus RBAC permissions that are only granted when the Helm flag is enabled.
* Using this setting is not supported when the Helm chart manages the `Dash0OperatorConfiguration` resource, that is, when `operator.dash0Export.enabled=true`.
  In that case, use the Helm value instead.

## Verifying the Setup

The operator records the outcome of its last attempt to deploy the kubectl connector in the status of the `Dash0OperatorConfiguration` resource:

```console
kubectl get dash0operatorconfiguration \
  dash0-operator-configuration-resource \
  -o jsonpath='{.status.kubectlConnector}'
```

`status.agent0Connector` holds the same value as long as it is deprecated, see [Renamed Helm Values and Operator Configuration Fields](#renamed-helm-values-and-operator-configuration-fields).

`deployed: true` means the operator successfully created the kubectl connector's service account, cluster role, cluster role binding and deployment.
If the kubectl connector is disabled via the `Dash0OperatorConfiguration` resource, it is reported as `deployed: false` with `reason: Disabled`.
If the kubectl connector is enabled but deploying it failed, this is reported with a corresponding reason and a human-readable message.
If the kubectl connector is disabled via Helm, the operator will not attempt to install it and will not add anything about it to the `Dash0OperatorConfiguration` resource's status.

Note that the status reports the deployment, not the pod: a successfully created deployment can still fail to start.
Check the workload itself and its logs for that:

```console
kubectl get deployment --namespace dash0-system dash0-operator-kubectl-connector
kubectl logs --namespace dash0-system deployment/dash0-operator-kubectl-connector
```

(If you have set `operator.managedResourceNamePrefix`, substitute its value for the `dash0-operator` prefix.
Otherwise, substitute the Helm release name.
Operator versions that use the old resource names call the deployment `dash0-operator-agent0-connector`, see [Names and Operator Versions](#names-and-operator-versions).)

## Disabling the Kubectl Connector Again

Setting `spec.kubectlConnector.enabled: false` (or the deprecated `spec.agent0Connector.enabled: false`) in the `Dash0OperatorConfiguration` resource makes the operator remove the kubectl connector and its resources again.
(This is only available in clusters where the Dash0OperatorConfiguration resource is not automatically managed by the operator via the Helm chart.)

Flipping the Helm value `operator.kubectlConnector.enabled` from `true` to `false` via `helm upgrade` removes the kubectl connector deployment, its service account, cluster role and cluster role binding as well.
The operator cannot delete them itself, because `operator.kubectlConnector.enabled=false` also removes the RBAC permissions it would need for that.
Instead, Kubernetes' garbage collection removes them: they are owned by the cluster role `dash0-operator-manager-kubectl-connector`, which the Helm chart only renders while the kubectl connector is enabled.
With operator versions that use the old resource names, and with installations via OLM, the resources stay in the cluster; uninstall the operator and re-install it with the kubectl connector disabled to remove them.

## Names and Operator Versions

Until operator version 0.166.0, this component was called the agent0-connector, because Agent0 was its only user.
Now that more than Agent0 uses the component, it is being renamed to "kubectl connector" in two steps.
The first step renamed the Helm values and the fields of the `Dash0OperatorConfiguration` resource, the second step renamed the Kubernetes resources the operator creates for the connector and its container image.

| Operator version                             | Helm values and `Dash0OperatorConfiguration` fields                                                          | Kubernetes resources and image                                                                                                                                  |
|----------------------------------------------|--------------------------------------------------------------------------------------------------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------|
| 0.159.0 to 0.166.0                           | `operator.agent0Connector.*`, `operator.agent0ConnectorImage`, `spec.agent0Connector`, `status.agent0Connector` | deployment `dash0-operator-agent0-connector`, service account `-agent0-connector-sa`, cluster role `-agent0-connector-cr`, image `ghcr.io/dash0hq/agent0-connector` |
| first step (TODO: version)                   | `operator.kubectlConnector.*`, `operator.kubectlConnectorImage`, `spec.kubectlConnector`, `status.kubectlConnector` (old names as deprecated aliases) | unchanged: `agent0-connector`                                                                                                                                    |
| second step (TODO: version) and later        | unchanged: `kubectlConnector` (old names as deprecated aliases)                                                | deployment `dash0-operator-kubectl-connector`, service account `-kubectl-connector-sa`, cluster role `-kubectl-connector-cr`, image `ghcr.io/dash0hq/kubectl-connector` |

The prefix `dash0-operator` stands for the Helm release name or `operator.managedResourceNamePrefix`.
The cluster roles the Helm chart renders for the operator manager follow the same pattern: `dash0-operator-manager-agent0-connector` and `dash0-operator-manager-agent0-connector-ro` before the second step, `dash0-operator-manager-kubectl-connector` and `dash0-operator-manager-kubectl-connector-ro` from the second step on.
The pod label `app.kubernetes.io/name` changes from `dash0-agent0-connector` to `dash0-kubectl-connector`, the container name from `agent0-connector` to `kubectl-connector`, and the environment variables of the container from `DASH0_AGENT0_CONNECTOR_*` to `DASH0_KUBECTL_CONNECTOR_*`.
The Kubernetes events the operator records for the connector on the `Dash0OperatorConfiguration` resource change their reasons from `Agent0ConnectorDeployed`, `Agent0ConnectorNotDeployed` and `Agent0ConnectorDisabled` to `KubectlConnectorDeployed`, `KubectlConnectorNotDeployed` and `KubectlConnectorDisabled`, and their reporting controller from `dash0-agent0-connector` to `dash0-kubectl-connector`.
The connector's self-monitoring metrics change their prefix from `dash0.operator.agent0_connector.` to `dash0.operator.kubectl_connector.`, for example `dash0.operator.kubectl_connector.command.requests`.

Reading the YAML of Kubernetes resources works from operator version 0.159.0 on, under either set of names.
The names of the Helm values only matter for configuring the connector, they have no influence on which use cases are available.

### Upgrading to the Renamed Kubectl Connector Resources

When an operator version with the new resource names starts, it deletes the deployment, the service account, the cluster role and the cluster role binding with the old names, and creates them with the new names.
This works from every earlier operator version, including the versions before the first step; you do not need to install the releases in between.

The operator only creates the new deployment once the old deployment and its pod are gone, since two connectors that connect to Dash0 for the same cluster would keep replacing each other's connection.
The kubectl connector is therefore unavailable for a few seconds during the upgrade: the time the old pod needs to terminate plus the time the new pod needs to start.
Only resources with the old names that carry the labels the operator has set on them are deleted.

If you filter or alert on the event reasons or the metrics of the connector, switch them to the new names, see [Names and Operator Versions](#names-and-operator-versions).
Metrics recorded before the upgrade keep their old names.

If you mirror the operator's images into a private registry, mirror `ghcr.io/dash0hq/kubectl-connector` before you upgrade.
With `global.image.registry`, the chart pulls `<registry>/dash0hq/kubectl-connector`; a pull-through cache needs no change.
If you set `operator.kubectlConnectorImage.repository` (or the deprecated `operator.agent0ConnectorImage.repository`) to a repository in your registry, the chart keeps using that repository, so make sure it holds the image of the new version, copied from `ghcr.io/dash0hq/kubectl-connector`.
New versions are no longer published to `ghcr.io/dash0hq/agent0-connector`.

### Rolling Back to an Operator Version With the Old Resource Names

When you roll back with Helm (`helm rollback`, or a GitOps tool that applies the older chart and prunes resources that are no longer part of it), no manual step is needed.
The resources with the new names are owned by the cluster role `dash0-operator-manager-kubectl-connector`, which the older chart does not contain, so Kubernetes' garbage collection removes them together with that cluster role.
The older operator version then creates the resources with the old names again.

If the deployment with the new name is still there after the rollback (for example because the operator was not installed via Helm, or because a tool restored the cluster role), delete the resources with the new names yourself, so that only one kubectl connector connects to Dash0:

```console
kubectl delete deployment --namespace dash0-system dash0-operator-kubectl-connector
kubectl delete serviceaccount --namespace dash0-system dash0-operator-kubectl-connector-sa
kubectl delete clusterrolebinding dash0-operator-kubectl-connector-crb
kubectl delete clusterrole dash0-operator-kubectl-connector-cr
```

## Renamed Helm Values and Operator Configuration Fields

Starting with the first step of the rename (see [Names and Operator Versions](#names-and-operator-versions)), the settings of the kubectl connector live under `operator.kubectlConnector` instead of `operator.agent0Connector`, and the image settings under `operator.kubectlConnectorImage` instead of `operator.agent0ConnectorImage`.
All sub-values have kept their names, for example `operator.agent0Connector.serverAddress` is now `operator.kubectlConnector.serverAddress`.

### The Old Names Still Work

The old Helm values are deprecated, but they keep working, so that upgrading the operator does not require any change to your values:

* Every value that you set under `operator.agent0Connector` or `operator.agent0ConnectorImage` is applied.
* Values that you do not set keep the defaults of `operator.kubectlConnector` and `operator.kubectlConnectorImage`.
* When a value is set under both names, **the old name wins**.
  This also holds when the old value equals the default, or is `false`, `0` or empty: `operator.agent0Connector.enabled=false` overrules `operator.kubectlConnector.enabled=true`.
  The chart cannot distinguish a value you set under the new name from a default, hence the deprecated name takes precedence for as long as it is present.
  Remove `operator.agent0Connector` (and `operator.agent0ConnectorImage`) to make the new values effective.
* Maps and nested values are merged key by key, lists replace the other list as a whole.
* `helm install` and `helm upgrade` print a deprecation notice when one of the old values is set.

To migrate, move your settings from `operator.agent0Connector` to `operator.kubectlConnector` and remove the old key in the same `helm upgrade`.

For the `Dash0OperatorConfiguration` resource:

* `spec.agent0Connector`, `spec.components.agent0Connector` and `status.agent0Connector` are deprecated, but still part of the schema, so that existing resources and manifests that are applied again by a GitOps tool are accepted unchanged.
* The operator reads `spec.agent0Connector.enabled` when `spec.kubectlConnector.enabled` is not set.
  An opt-out in an existing resource (`spec.agent0Connector.enabled: false`) therefore survives the upgrade.
  When `spec.kubectlConnector.enabled` is set, it wins.
* The operator reads `spec.components.agent0Connector` when `spec.components.kubectlConnector` is not set.
  When `spec.components.kubectlConnector` is set, the deprecated field is ignored as a whole, the settings of the two are not merged.
* The operator writes its status to `status.kubectlConnector`, and writes the same value to `status.agent0Connector` as well, so that tools that read the old field keep working.
* The schema of the deprecated fields does not list their sub-fields, but the operator validates the content like the one of the new fields.
* When you create or change a resource that sets `spec.agent0Connector` or `spec.components.agent0Connector`, the operator's admission webhook accepts it and returns a warning that names the deprecated field and the field to use instead, which `kubectl apply` prints.
  The operator also writes one warning line to its log for every generation of such a resource.

Use the new field names when you create or change a `Dash0OperatorConfiguration` resource.

### Rolling Back to an Older Operator Version

When you roll back to an operator version that uses the old names (0.166.0 or earlier), set the renamed Helm values under their old names again: an older chart does not know `operator.kubectlConnector`, so values set there are silently ignored, and the kubectl connector falls back to its defaults (that is, it is disabled).
The same applies to `spec.kubectlConnector` and `spec.components.kubectlConnector` in the `Dash0OperatorConfiguration` resource, which older operator versions do not read: use `spec.agent0Connector` and `spec.components.agent0Connector` there.
