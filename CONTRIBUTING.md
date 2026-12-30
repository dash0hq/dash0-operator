Contributing
============

## Prerequisites

- Signing the [Contributor License Agreement](https://github.com/cla-assistant/cla-assistant)
- Go (version >= v1.26)
- Docker
- kubectl version v1.11.3+.
- Access to a Kubernetes v1.11.3+ cluster.
- [helm](https://helm.sh/docs/intro/install/)
- [helm unittest plug-in](https://github.com/helm-unittest/helm-unittest/tree/main)

## Make Targets

Run `make help` for more information on all potential `make` targets.
More information can be found via the [Kubebuilder Documentation](https://book.kubebuilder.io/introduction.html)

## Install Husky Hooks

When working on the operator code base with the intent of contributing changes, it is recommended to install the
pre-push git hooks via `make husky-setup-hooks`.
This will install a git pre-push hook that runs `make build`, `make lint` and `make test` before every `git push`,
thereby catching simple syntax, formatting or unit test issues before pushing changes.
Using this facility is optional, all checks will be run in CI anyway, the intent of the pre-push hooks is simply to
reduce the turnaround time.

## Markdown Formatting

Markdown files in this repository have one sentence per line: every sentence starts on a new line, and a sentence is never broken across lines.
This keeps diffs of documentation changes readable.
`make markdown-lint` (part of `make lint`) checks the formatting with [rumdl](https://github.com/rvben/rumdl), configured in `.rumdl.toml`.
To reflow markdown files, run `test-resources/bin/markdown-reflow.sh <file>...`, or `make markdown-reflow` for all files.
Both download the pinned rumdl version to `bin/` automatically.
Files in the `exclude` list of `.rumdl.toml` have not been converted yet and are neither checked nor reflowed.

## Setting Up a Kind Cluster for Local Testing

Note: When using Docker Desktop with its integrated Kubernetes support via `kubeadm`, you can skip this section.

This section describes the recommended way to set up a local [kind](https://kind.sigs.k8s.io/) cluster suitable for
testing the operator; that is, for using the [semi-manual test scenarios](#semi-manual-test-scenarios) as well as
running [end-to-end-tests](#end-to-end-tests).

In order to use the scripts mentioned below, it is required to set `LOCAL_REGISTRY_VOLUME_PATH` to a local directory
path that will be used as storage by the registry container. In addition, `DASH0_KIND_CLUSTER` and `DASH0_KIND_CONFIG`
can be used to customize the created cluster if needed. By default, the cluster's name will be `dash0-operator-lab` and
it will be configured using `test-resources/kind-config.yaml`.
Run `test-resources/bin/create_cluster_and_registry.sh` to create the cluster and the local registry.

The resulting cluster also has a port mapping for the ingress-nginx in the cluster, so that services in the cluster can
be reached via `http://localhost:8080/...`.

If you do no longer need the cluster, run `test-resources/bin/delete_cluster_and_registry.sh` to discard it.

## Using Minikube for Local Testing

In general, the instructions for Docker Desktop should work for Minikube as well.
There is one additional step though:
* Run `eval $(minikube docker-env)` before running any scripts from `test-resources/bin` or before running end-to-end
  tests.
  This makes container images you build locally available in the cluster.
  Be aware that this only takes effect in the current shell, that is, if you open a new shell, you need to execute this
  again.
  (You will run into `ErrImageNeverPull` when you build images in a shell where this has not been executed, or your
  tests will use outdated imgages.)
* To undo this, you might want to run `eval $(minikube docker-env -u)` when you are done testing, or alternatively close
  the current shell.

See https://minikube.sigs.k8s.io/docs/commands/docker-env/ for more information.

## Deploying to a Local Cluster for Testing Purposes

This approach is suitable for deploying the operator to a cluster running locally on your machine.

As an alternative to the steps outlined in this section, there is also a suite of scripts available that take care of
building and deploying everything required for a full local test, including the Dash0OperatorConfiguration resource,
Dash0Monitoring resources, test workloads, third-party CRDs etc.)
See section [Semi-Manual Test Scenarios](#semi-manual-test-scenarios) for more information on that.

In contrast to the semi-manual test scenarios, this section only describes the individual steps to build and deploy a
bare-bones Dash0 operator.

**With Docker Desktop:**

Run `make images deploy IMAGE_REPOSITORY_PREFIX="" PULL_POLICY=Never` to build all required container images locally and
deploy the Helm chart.
This will tag the image as `operator-controller:latest`, `collector:latest` etc.

Note: No Dash0OperatorConfiguration or Dash0Monitoring resource will be created automatically, so the operator will
not really do anything.

**With Kind and a Local Registry:**

Run `make images push-images deploy IMAGE_REPOSITORY_PREFIX="localhost:5001/" PULL_POLICY=Always` to build all
required container images locally, push them to the local registry and deploy the Helm chart.
This will tag the image as `localhost:5001/operator-controller:latest`, `localhost:5001/collector:latest` etc.

**Using images from a remote registry:**

Run `make deploy IMAGE_REPOSITORY_PREFIX=ghcr.io/dash0hq/ IMAGE_TAG=main-dev PULL_POLICY=""`

**NOTE**: If you encounter RBAC errors, you may need to grant yourself cluster-admin privileges or be logged in as
admin.

**Undeploy the controller from the cluster:**

```sh
make undeploy
```

This will also remove the custom resource definitions.

## Run Tests

```
make test
```

This will run the go unit tests as well as the helm chart tests.

## Semi-Manual Test Scenarios

The steps described in the section
[Deploying to a Local Cluster for Testing Purposes](#deploying-to-a-local-cluster-for-testing-purposes) can be used
as a basis for executing manual tests, but they would require a lot of repetitive manual steps to create the full
test scenario (deploy the operator, create a test namespace, deploy a Dash0Monitoring resource, deploy a test workload,
etc.)

On the other hand, the [end-to-end tests](#end-to-end-tests) automate all of that, but might sometimes not be the best
tool to troubleshoot the operator or experiment with new functionality, simply because the end-to-end tests remove
everything they deploy in their `AfterAll`/`AfterEach` hooks.

The scripts in `test-resources/bin` can be used for creating a specific scenario with one shell command, and then
inspecting its behavior.
They are also useful to actually report data to an actual Dash0 backend.

When using [kind](https://kind.sigs.k8s.io/) for local testing, make sure to follow the instructions in
[Setting Up a Kind Cluster for Local Testing](#setting-up-a-kind-cluster-for-local-testing) first.
When using Docker Desktop, no additional setup steps for the cluster are necessary.

If you haven't created `test-resources/.env` yet, you can copy the file `test-resources/.env.template` to
`test-resources/.env`, or set the environment variables listed in `test-resources/.env.template` via other means.
Make sure the comma-separated list `ALLOWED_KUBECTXS` contains the name of the kubernetes you want to use for the test
scripts.
If you want to report telemetry to a Dash0 backend, make sure that `DASH0_INGRESS_ENDPOINT` and
`DASH0_AUTHORIZATION_TOKEN` are set correctly.
Alternatively, instead of providing `test-resources/.env`, make sure that the environment variables mentioned in
`test-resources/.env.template` are set via other means.
Use `kubectx` or `kubectl config set-context` to switch to the desired Kubernetes context before running the scripts.

**Quickstart for Docker Desktop with kubeadm:**
```
IMAGE_REPOSITORY_PREFIX="" \
  PULL_POLICY="Never" \
  test-resources/bin/test-scenario-02-operator-cr-aum.sh
```

The test application can be called via `curl http://localhost/deployment/node.js/dash0-k8s-operator-test` (for
example to create spans and logs).
Run `test-resources/bin/test-cleanup.sh` to remove the operator and the test application afterward.
If you are using `test-resources/.env`, you can also add the environment variables (`IMAGE_REPOSITORY_PREFIX` etc.)
there to always have them set automatically instead of providing them with every script invocation.

**Quickstart for Kind with a [local container registry](#setting-up-a-kind-cluster-for-local-testing):**:
```
IMAGE_REPOSITORY_PREFIX="localhost:5001/" \
  PUSH_BUILT_IMAGES=true \
  test-resources/bin/test-scenario-02-operator-cr-aum.sh
```

The test application can be called via `curl http://localhost:8080/deployment/node.js/dash0-k8s-operator-test` (for
example to create spans and logs).
Run `test-resources/bin/test-cleanup.sh` to remove the operator and the test application afterward.
If you are using `test-resources/.env`, you can also add the environment variables (`IMAGE_REPOSITORY_PREFIX` etc.)
there to always have them set automatically instead of providing them with every script invocation.

For `test-resources/bin/test-olm-bundle.sh` with the local registry, also set `BUNDLE_REGISTRY_USE_HTTP=true`.
The script installs the bundle with `operator-sdk run bundle`, which pulls the bundle image on your machine, not in the
cluster, and uses HTTPS by default, but the local registry only serves plain HTTP.

Moving beyond the quickstart instructions, here are more details on the test scripts and all available parameters:

* `test-resources/bin/test-scenario-*.sh`: Not every single test scenario is listed here individually, consult the file
  names and comments to see what is available.
* `test-resources/bin/test-scenario-01-aum-operator-cr.sh`: Deploys an application under monitoring (this is
  abbreviated to "aum" in the name of the script) to the namespace `test-namespace`, then it deploys the operator to
  the namespace `operator-namespace`, and finally it deploys the Dash0 monitoring resource to `test-namespace`. This is a test
  scenario for instrumenting _existing_ workloads via the controller's reconcile loop.
* `test-resources/bin/test-scenario-02-operator-cr-aum.sh`: Deploys the operator to `operator-namespace`, then the
  Dash0 monitoring resource to namespace `test-namespace`, and finally an application under monitoring to the namespace
  `test-namespace`. This is a test scenario for instrumenting _new_ workloads at deploy time via the admission webhook.
* `test-resources/bin/test-scenario-10-signal-control.sh`: Deploys the operator with SignalControl
  (`FEATURE_SIGNAL_CONTROL_ENABLED=true`) and the SignalControl resource
  `test-resources/customresources/dash0signalcontrol/dash0signalcontrol.yaml`. Use `DEPLOY_SAMPLING_RULE` to also
  deploy one of the example sampling rules.
* `test-resources/bin/test-scenario-12-component-settings.sh`: Deploys the operator with SignalControl and the
  kubectl connector, then sets the component settings via `spec.components` of the operator configuration resource and
  of the SignalControl resource (see `test-resources/component-settings`). Some of them are also set to different
  values via Helm, which the operator reports with a warning ("overrides the custom Helm value").
* `test-resources/bin/test-scenario-15-signal-control-only.sh`: Deploys the operator with SignalControl in SCE-only
  mode (`FEATURE_SIGNAL_CONTROL_ENABLED=true` and `TELEMETRY_COLLECTION_ENABLED=false`), so that only the
  SignalControl collector and the Edge Proxy are deployed. By default, it deploys neither an application under
  monitoring nor a monitoring resource.
* `test-resources/bin/test-scenario-14-ta-allow-secret-access-in-namespaces.sh`: Deploys the operator with Prometheus
  CRD support and `operator.targetAllocator.allowSecretAccessInNamespaces` set to the target namespace (or to
  `TA_ALLOW_SECRET_ACCESS_IN_NAMESPACES`), plus ServiceMonitors and Dash0 monitoring resources in the target namespace
  and in `test-namespace-2` and `test-namespace-3`. The cadvisor ScrapeConfig, which references a secret, is deployed
  to the target namespace and to `test-namespace-2`. Expected outcome (with the default for
  `TA_ALLOW_SECRET_ACCESS_IN_NAMESPACES`): the ServiceMonitors in all three namespaces and the cadvisor ScrapeConfig in
  the target namespace are scraped, the target allocator rejects the cadvisor ScrapeConfig in `test-namespace-2`, the
  operator manager logs a debug message for `test-namespace-2` and `test-namespace-3` (the script always enables
  development mode), and neither the `dash0-operator-manager-collector` cluster role nor the cluster role that the
  operator creates for the target allocator grant access to secrets. Secrets are only granted via the
  `dash0-operator-target-allocator-secrets` role binding in the target namespace.
* `test-resources/bin/test-scenario-16-kyverno.sh`: Installs Kyverno with restrictive policies in Enforce mode and
  deploys the operator with the target-allocator, the kubectl connector and SignalControl enabled. The script fails
  unless Kyverno admits all of the operator's workloads (see [Testing with Kyverno](#testing-with-kyverno)).
* `test-resources/bin/test-cleanup.sh`: This script removes all resources created by the other scripts. **You should
  always run this script after running any of the scenario scripts, when you are done with your tests, otherwise the
  e2e tests will fail the next time you start them.** Note that all scenario scripts call the cleanup at the beginning,
  so there is no need to clean up between individual invocations of the scenario scripts.
* All scripts will, by default, use the target namespace `test-namespace` and the workload type `deployment`. They all
  accept the target namespace as the first command line parameter, most of them also the workload type and the
  runtime. For example, use
  `test-resources/bin/test-scenario-01-aum-operator-cr.sh another-namespace replicaset jvm` to run the scenario with
  the target namespace `another-namespace` and a JVM based replica set workload.
* Additional parameterization can be achieved via environment variables. Here is a full list of all available variables.
    * `ADDITIONAL_NAMESPACES`: Create two more test namespaces (in addition to the usual one test namespace) and deploy
      workloads there as well.
    * `KUBECTL_CONNECTOR_ENABLED`: Set this to "true" to enable the kubectl connector. The kubectl connector connects to
      `KUBECTL_CONNECTOR_SERVER_ADDRESS` and authenticates with the token from the secret `dash0-authorization-secret`.
      This defaults to "false", except in test scenario 12, and it is always enabled in scenario 13.
    * `KUBECTL_CONNECTOR_ENABLE_PPROF`: Set to "true" to enable pprof for the kubectl connector pod (only relevant with
      `KUBECTL_CONNECTOR_ENABLED=true`).
      See [Create Heap Profiles](helm-chart/dash0-operator/docs/troubleshooting.md#create-heap-profiles) for
      instructions on creating heap profiles.
    * `KUBECTL_CONNECTOR_INSECURE`: Set this to "true" to have the kubectl connector use a plaintext connection instead of
      TLS, for example for an outbound connector running locally.
      This defaults to "false".
    * `KUBECTL_CONNECTOR_SERVER_ADDRESS`: The server address of the kubectl connector, used with
      `KUBECTL_CONNECTOR_ENABLED=true`. It defaults to an unreachable address.
      Use the Outbound Connector endpoint of your Dash0 organization, see https://app.dash0.com/goto/settings/endpoints?endpoint_type=outbound_connector.
    * `ALLOWED_KUBECTXS`: A comma separated lists of Kubernetes contexts that the script are allowed to use. The scripts
      will refuse to deploy to/delete from any context not on this list. This is a protection against accidentally
      deploying something to or deleting something from a production Kubernetes context.
      It is recommended to set this in `test-resources/.env`.
    * `AUTO_MONITOR_NAMESPACES_ENABLED`: Set this to "true" to have the operator automatically monitor all namespaces.
      Using `test-scenario-08-auto-namespace-monitoring.sh` implies `AUTO_MONITOR_NAMESPACES_ENABLED=true`.
    * `COLLECT_POD_LABELS_AND_ANNOTATIONS_ENABLED`: Set this to "false" to disable collecting pod labels and annotations
      as resource attributes.
      This defaults to `$TELEMETRY_COLLECTION_ENABLED`, which in turn defaults to "true".
    * `COLLECTOR_ENABLE_PPROF`: Set to "true" to enable the pprof extension in all containers of the collector pods.
      See [Creatig Heap Profiles](helm-chart/dash0-operator/docs/troubleshooting.md#create-heap-profiles) for instructions on creating heap profiles.
    * `COMPONENT_SETTINGS_VIA_HELM`: Set this to "true" to add the Helm values from
      `test-resources/component-settings/helm-values.yaml`, which set some of the settings that test scenario 12 sets
      via `spec.components` to different values.
      This defaults to "false", except in test scenario 12, where it defaults to "true".
    * `EDGE_PROXY_ENABLE_PPROF`: Set to "true" to enable pprof for the Edge Proxy pods (only relevant when SignalControl
      is enabled).
      See [Creatig Heap Profiles](helm-chart/dash0-operator/docs/troubleshooting.md#create-heap-profiles) for instructions on creating heap profiles.
    * `DASH0_API_ENDPOINT`: The endpoint for API requests (for synchronizing Perses dashboards, Prometheus check rules,
      synthetic checks and views). It is recommended to set this in `test-resources/.env`.
    * `DASH0_AUTHORIZATION_TOKEN`: The authorization token for sending telemetry to the Dash0 ingress endpoint and
      making API requests to the Dash0 API endpoint.
      It is recommended to set this in `test-resources/.env`.
    * `DASH0_INGRESS_ENDPOINT`: The ingress endpoint where telemetry is sent.
      It is recommended to set this in `test-resources/.env`.
    * `DASH0_NAMESPACED_DATASET`: Dataset used exclusively by the test script for namespaced exporters. It will be
      placed in the monitoring resource of the test namespace to override the default config from the operator
      configuration resource.
    * `DASH0_NAMESPACED_AUTHORIZATION_TOKEN`: Token used exclusively by the test script for namespaced exporters. It
      will be placed in the monitoring resource of the test namespace to override the default config from the operator
      configuration resource.
    * `DEPLOY_APPLICATION_UNDER_MONITORING`: Set this to "false" to skip deploying a workload in the test namespace.
      This is assumed to be "true" by default.
    * `DEPLOY_NGINX_INGRESS`: Set this to "false" to skip deploying an nginx ingress to the cluster.
    * `DEPLOY_MONITORING_RESOURCE`: Set this to "false" to skip deploying the Dash0 monitoring resource to the test
      namespace.
      This is assumed to be "true" by default.
    * `DEPLOY_OPERATOR_CONFIGURATION_VIA_HELM`: Set this to "false" to omit the Helm settings which make the operator
      deploy the Dash0 operator configuration resource (aka auto configuration resource) automatically at startup.
      This defaults to "true", except in test scenario 12, where it is always "false".
    * `DEPLOY_PERSES_DASHBOARD`: Set to "v1alpha2" or "v1alpha1" to deploy a Perses dashboard resource that will be
      synchronized to Dash0 via the Dash0 API. This defaults to "false". Use "true" to deploy the latest version.
    * `DEPLOY_PROMETHEUS_RULE`: Set to "true" to deploy Prometheus rule resource that will be synchronized to Dash0 via
      the Dash0 API.
      This defaults to "false".
    * `DEPLOY_SYNTHETIC_CHECK`: Set to "true" to deploy a synthetic check resource that will be synchronized to Dash0
      via the Dash0 API.
      This defaults to "false".
    * `DEPLOY_SLO`: Set to "true" to deploy an SLO resource (openslo.com/v1) that will be synchronized to Dash0 via the
      Dash0 API.
      This defaults to "false".
    * `DEPLOY_VIEW`: Set to "true" to deploy a view resource that will be synchronized to Dash0 via the Dash0 API.
      This defaults to "false".
    * `DEPLOY_SPAM_FILTER`: Set to "true" to deploy a spam filter resource that will be synchronized to Dash0 via the Dash0 API.
      This defaults to "false".
    * `DEPLOY_TELEMETRY_TRANSFORMATION_RULE`: Set to "true" to deploy a telemetry transformation rule resource that will
      be synchronized to Dash0 via the Dash0 API.
      This defaults to "false".
    * `DEPLOY_NOTIFICATION_CHANNEL`: Set to the name of one of the example files in
    `test-resources/customresources/dash0notificationchannel` to deploy a notification channel resource that will be
    synchronized to Dash0 via the Dash0 API. E.g. `DEPLOY_NOTIFICATION_CHANNEL=slack` will deploy `slack.yaml`.
    This defaults to being empty, which means no resource will be deployed.
    * `DEPLOY_TEAM`: Set to the name of one of the example files in
    `test-resources/customresources/dash0team` to deploy a team resource that will be synchronized to Dash0 via
    the Dash0 API. E.g. `DEPLOY_TEAM=with-description` will deploy `with-description.yaml`.
    This defaults to being empty, which means no resource will be deployed.
    * `DEPLOY_SIGNAL_TO_METRICS`: Set to the name of one of the example files in
    `test-resources/customresources/dash0signaltometrics` to deploy a signal-to-metrics resource that will be
    synchronized to Dash0 via the Dash0 API. E.g. `DEPLOY_SIGNAL_TO_METRICS=spans` will deploy `spans.yaml`.
    This defaults to being empty, which means no resource will be deployed.
    * `DEPLOY_SAMPLING_RULE`: Set to the name of one of the example files in
      `test-resources/customresources/dash0samplingrule` to deploy a sampling rule resource. E.g.
      `DEPLOY_SAMPLING_RULE=probabilistic` will deploy `probabilistic.yaml`. This requires
      `FEATURE_SIGNAL_CONTROL_ENABLED=true`, since the sampling rule CRD is only installed when SignalControl is
      enabled.
      This defaults to being empty, which means no resource will be deployed.
    * `ENABLE_DOTNET_AUTO_INSTRUMENTATION`: Set this to "false" to disable .NET auto-instrumentation. This corresponds
      to the Helm setting `operator.instrumentation.enableDotnetAutoInstrumentation=false`. This defaults to "true".
    * `ENABLE_JVM_AUTO_INSTRUMENTATION`: Set this to "false" to disable JVM auto-instrumentation. This corresponds to
      the Helm setting `operator.instrumentation.enableJvmAutoInstrumentation=false`. This defaults to "true".
    * `ENABLE_NODEJS_AUTO_INSTRUMENTATION`: Set this to "false" to disable Node.js auto-instrumentation. This
      corresponds to the Helm setting `operator.instrumentation.enableNodeJsAutoInstrumentation=false`. This defaults
      to "true".
    * `ENABLE_PYTHON_AUTO_INSTRUMENTATION`: Set this to "false" to disable Python auto-instrumentation. This
      corresponds to the Helm setting `operator.instrumentation.enablePythonAutoInstrumentation=false`. This defaults
      to "true".
    * `ENABLE_RUBY_AUTO_INSTRUMENTATION`: Set this to "false" to disable Ruby auto-instrumentation. This corresponds to
      the Helm setting `operator.instrumentation.enableRubyAutoInstrumentation=false`. This defaults to "true".
    * `FEATURE_SIGNAL_CONTROL_ENABLED`: Set this to "true" to enable SignalControl. This corresponds to the Helm
      setting `operator.signalControl.enabled=true`. Test scenarios that deploy a SignalControl resource only do so
      when this is "true".
      This defaults to "false", except in test scenario 16, where it defaults to "true". Test scenarios 10, 12 and 15
      always set it to "true".
    * `FILELOG_OFFSETS_PVC`: Use a persistent volume claim to store filelog offsets, instead of letting the operator
      choose the storage. Possible values:
        * `FILELOG_OFFSETS_PVC=kind`: deploy a PersistentVolume and PersistentVolumeClaim suitable for kind clusters
          created via test-resources/bin/create_cluster_and_registry.sh or based on `test-resources/kind-config.yaml`
          (i.e. clusters that have the `offset-storage` extra mounts), then use this for filelog offset storage
        * `FILELOG_OFFSETS_PVC=gke`: deploy a PersistentVolumeClaim suitable for GCP GKE clusters, then use this for
          filelog offset storage
        * `FILELOG_OFFSETS_PVC=aws-efs-dp`: deploy a StorageClass and PersistentVolumeClaim suitable for an AWS EKS
          cluster, based on an AWS EFS file system, with dynamic provisioning (see
          https://docs.aws.amazon.com/eks/latest/userguide/efs-csi.html and
          https://github.com/kubernetes-sigs/aws-efs-csi-driver/tree/master/examples/kubernetes/dynamic_provisioning)
      Take a look at the files in `test-resources/filelog-offset-storage` for details.
      Test scenario 12 configures the volume via `spec.components` instead of via Helm.
    * `FILELOG_OFFSETS_HOST_PATH_VOLUME`: Use a user-provided `hostPath` volume to store filelog offsets
      (`operator.collectors.filelogOffsetSyncStorageVolume`), instead of letting the operator choose the storage.
    * `FILELOG_OFFSETS_STORAGE_MODE`: Set `operator.collectors.filelogOffsetStorageMode` (`auto`, `configMap` or
      `hostPath`). This defaults to being empty, which means the Helm chart default (`auto`) is used, that is, the
      operator uses a `hostPath` volume (`/var/lib/dash0-operator/filelog-offsets/<operator namespace>` on each node)
      if the cluster admits it, and the config map otherwise. To test the migration from the config map to the
      `hostPath` volume, deploy with `FILELOG_OFFSETS_STORAGE_MODE=configMap` first, then run
      `test-scenario-03-rebuild-update-operator-no-cleanup.sh` without it.
    * `INSTRUMENT_WORKLOADS_MODE`: Set this to "all", "created-and-updated" or "none" to control the
      `instrumentWorkloads.mode` setting of the monitoring resource that will be deployed.
      This defaults to "all", unless `$TELEMETRY_COLLECTION_ENABLED` is "false", then it defaults to "none".
    * `LOG_COLLECTION`: Set this to "false" to disable collecting logs in monitored namespaces.
      This defaults to `$TELEMETRY_COLLECTION_ENABLED`, which in turn defaults to "true".
    * `KUBERNETES_INFRASTRUCTURE_METRICS_COLLECTION_ENABLED`: Set this to "false" to disable K8s infra metrics
      collection.
      This defaults to `$TELEMETRY_COLLECTION_ENABLED`, which in turn defaults to "true".
    * `OPERATOR_CONFIGURATION_VIA_HELM_DATASET`: Use this to set a custom dataset in the auto operator configuration
      resource.
    * `OPERATOR_CONFIGURATION_VIA_HELM_GRPC_EXPORT_ENDPOINT`: Set this to an OTLP/gRPC endpoint to configure a gRPC
      export via the Helm value `operator.exports` instead of a Dash0 export via `operator.dash0Export.*`. Prefix the
      endpoint with `http://` for an insecure connection.
      Test scenario 11 defaults this to the OTLP sink (and sets `USE_OTLP_SINK=true`) if it is not set.
      This defaults to being empty, which means a Dash0 export is configured.
    * `OPERATOR_CONFIGURATION_VIA_HELM_GRPC_EXPORT_HEADERS`: A comma-separated list of `name=value` pairs, which are
      added as headers to the gRPC export configured via `OPERATOR_CONFIGURATION_VIA_HELM_GRPC_EXPORT_ENDPOINT`, e.g.
      `authorization=Bearer my-token,X-My-Header=my-value`. Header values must not contain commas.
    * `OPERATOR_HELM_CHART_VERSION`: Set this to use a specific version of the Helm chart. This is meant to be used
      together with `OPERATOR_HELM_CHART=dash0-operator/dash0-operator` or similar, where `OPERATOR_HELM_CHART` refers
      to an already installed remote Helm repository (e.g. https://dash0hq.github.io/dash0-operator) that contains the
      requested chart version.
    * `OPERATOR_HELM_CHART`: The name of the Helm chart to use for deploying the operator. Defaults to the local Helm
      chart sources in `helm-chart/dash0-operator`.
    * `OPERATOR_MANAGER_PPROF_PORT`: Set this to a numeric value to enable pprof in the operator manager container.
      See [Creating Heap Profiles](helm-chart/dash0-operator/docs/troubleshooting.md#create-heap-profiles) for instructions on creating heap profiles.
    * `OTEL_COLLECTOR_DEBUG_VERBOSITY_DETAILED`: Add a debug exporter to the OTel collectors with `verbosity: detailed`.
    * `OTEL_COLLECTOR_SEND_BATCH_SIZE`: Set the `sending_queue::batch::min_size` parameter of the exporters of the
      collectors managed by the operator, in items. There is usually no need to configure this. By default, batches are
      sized in bytes (2 MiB to 32 MiB); setting this or `OTEL_COLLECTOR_SEND_BATCH_MAX_SIZE` switches to batches sized in
      items.
    * `OTEL_COLLECTOR_SEND_BATCH_MAX_SIZE`: Set the `sending_queue::batch::max_size` parameter of the exporters of the
      collectors managed by the operator, in items. There is usually no need to configure this. The value must be greater
      than or equal to `OTEL_COLLECTOR_SEND_BATCH_SIZE`, which defaults to 8192 if only the maximum is set.
    * `OTEL_COLLECTOR_SENDING_QUEUE_SIZE_MIB`: Set the capacity (in MiB of protobuf-encoded telemetry) of the
      `sending_queue` of the exporters of the collectors managed by the operator. By default, the operator derives it
      from the memory limit of the respective collector container.
    * `OTEL_COLLECTOR_FILE_LOG_MAX_LOG_SIZE`: Set the maximum size of a log record (for example 512KiB, at most 1MiB) of
      the `file_log` receivers of the daemonset collector. By default, the operator derives it from the capacity of the
      `sending_queue`.
    * `PROFILING_ENABLED`: Set this to "true" to enable profiling data pipelines in the operator's OpenTelemetry
      collectors. When enabled, the daemonset collector will accept, process, and export OTLP profiles data.
      See [PROFILING](helm-chart/dash0-operator/docs/profiling.md) for more details.
      This defaults to "false".
    * `PROMETHEUS_SCRAPING_ENABLED`: Set this to "false" to disable Prometheus scraping in the test namespace via the
      monitoring resource.
      This defaults to `$TELEMETRY_COLLECTION_ENABLED`, which in turn defaults to "true".
    * `PROMETHEUS_CRD_SUPPORT_ENABLED`: Set this to `true` to enable support for Prometheus CRDs (e.g. ServiceMonitor).
      If at least one namespace has a monitoring resource with Prometheus scraping enabled, the OpenTelemetry
      target-allocator will be deployed.
    * `SELF_MONITORING_ENABLED`: Set this to "false" to disable the operator's self monitoring.
      This defaults to "true".
    * `SYNCHRONIZE_PERSES_DASHBOARDS`: Set this to "false" to disable synchronizing Perses dashboard resources via the
      Dash0 API.
      This defaults to "true".
    * `SYNCHRONIZE_PROMETHEUS_RULES`: Set this to "false" to disable synchronizing Prometheus rule resources via the
      Dash0 API.
      This defaults to "true".
    * `TA_ALLOW_INSECURE_AUTH_SECRETS`: Set this to "true" to have the target allocator serve the credentials for
      metrics endpoints which require authorization over plain HTTP, instead of over mTLS.
      This defaults to "false".
    * `TA_ALLOW_SECRET_ACCESS_IN_NAMESPACES`: Set this to a comma-separated list of namespaces to only let the target
      allocator read secrets in these namespaces (`operator.targetAllocator.allowSecretAccessInNamespaces`).
      This is unset by default, except in test scenario 14, where it defaults to the target namespace.
    * `TA_MTLS_ENABLED`: Set this to "true" to enable mTLS for the communication between the target allocator and the
      collectors. Requires `USE_CERT_MANAGER=true`, since the certificates are provisioned via cert-manager.
      This defaults to "false", except in test scenario 06, where it defaults to "true".
    * `TELEMETRY_COLLECTION_ENABLED`: Set this to "false" to instruct the operator to not deploy OpenTelemetry
      collectors and the target allocator. Together with `FEATURE_SIGNAL_CONTROL_ENABLED=true`, this installs the
      operator in SCE-only mode.
      This defaults to "true", except in test scenario 13, where it is always "false".
    * `USE_CERT_MANAGER`: Set this to "true" to have the operator use cert-manager to manage TLS certificates, instead
      of generating certificates on the fly during Helm install.
      If this is set to "true", the test scenario scripts will also make sure cert-manager is installed in the
      cert-manager namespace. (Note: After installing it once, it will not be automatically uninstalled again in
      `test-cleanup.sh`. This is deliberate since deploying cert-manager can take a while.)
    * `USE_OTLP_SINK`: Set this to "true" to deploy a local collector named OTLP sink and send telemetry there instead
      of sending it to an actual Dash0 backend.
      This defaults to "false".
    * `USE_TOKEN`: Set this to true to let use the auth token
      (`DASH0_AUTHORIZATION_TOKEN`) directly in the operator configuration resource instead of a secret ref.
      The default is to use the secret ref.
      This setting is used in both modes, that is, independent of whether `DEPLOY_OPERATOR_CONFIGURATION_VIA_HELM=false`
      has been provided.
    * `ALLOW_MORE_TIME_FOR_COLLECTOR_STARTUP` set to `true` increases the `failureThreshold` for the startup probes of
      collectors to support slower environments (e.g. running kind with limited resources).
    * `USE_MULTI_CAST` set to `true` to deploy
      `test-resources/customresources/dash0operatorconfiguration/dash0operatorconfiguration.multi.yaml.template`
      which has two Dash0 exports with different datasets and tokens. Note: Setting this only makes sense when also
      setting `DEPLOY_OPERATOR_CONFIGURATION_VIA_HELM="false"` and defining `DASH0_SECOND_DATASET` and
      `DASH0_SECOND_AUTHORIZATION_TOKEN`.
    * `DASH0_SECOND_DATASET` the dataset of the second Dash0 export (when using `USE_MULTI_CAST`)
    * `DASH0_SECOND_AUTHORIZATION_TOKEN` the auth token for the second Dash0 export (when using `USE_MULTI_CAST`)
    * Additional configuration for the Helm deployment can be put into `test-resources/bin/extra-values.yaml` (create
      the file if necessary).
* Last but not least, there are a couple of environment variables that control which images are built and used, and whether
  the built images are pushed automatically:
  * `IMAGE_REPOSITORY_PREFIX`: Set this to `registry.tld/path/` to build images as
    `registry.tld/path/operator-controller` instead of just `operator-controller`. (Default: `""`)
  * `IMAGE_TAG`: Set this to use a different image tag, i.e. set this to `some-tag` to use the images like
     `operator-controller:some-tag` instead of `operator-controller:latest`. (Default: `latest`)
  * `PULL_POLICY`: Set this to use a different default pull policy for all container images. The default is `NEVER`,
     which works with Docker Desktop when building images locally.
  * `SKIP_IMAGE_BUILDS`: Set this to `true` to skip all image builds for operator images (test app images will still be
     built, see `SKIP_TEST_APP_IMAGE_BUILDS`.)
  * `PUSH_BUILT_IMAGES`: when using a local registry, or when testing against a remote cluster, it can be convenient to
    automatically push the built images to the configured registry (defined by `IMAGE_REPOSITORY_PREFIX`)
* There are also sets of four variables for each of the container images to override the values provided by
  `IMAGE_REPOSITORY_PREFIX`, `IMAGE_TAG`, and `PULL_POLICY`. These can be used if you need a different
  container image registry, tag or pull policy per image. The `*_IMAGE_REPOSITORY` variables together
  with `*_IMAGE_TAG` will override the fully qualified name of the image. For example, setting
  `CONTROLLER_IMAGE_REPOSITORY=ghcr.io/dash0hq/operator-controller` and `CONTROLLER_IMAGE_TAG=0.45.1` will instruct the
  scripts to use `ghcr.io/dash0hq/operator-controller:0.45.1`.
  You can also use `*_IMAGE_DIGEST` to use a specific image digest instead of an image tag.
  Here is the full list of image related environment variables:
    * `CONTROLLER_IMAGE_REPOSITORY`
    * `CONTROLLER_IMAGE_TAG`
    * `CONTROLLER_IMAGE_DIGEST`
    * `CONTROLLER_IMAGE_PULL_POLICY`
    * `INSTRUMENTATION_IMAGE_REPOSITORY`
    * `INSTRUMENTATION_IMAGE_TAG`
    * `INSTRUMENTATION_IMAGE_DIGEST`
    * `INSTRUMENTATION_IMAGE_PULL_POLICY`
    * `COLLECTOR_IMAGE_REPOSITORY`
    * `COLLECTOR_IMAGE_TAG`
    * `COLLECTOR_IMAGE_DIGEST`
    * `COLLECTOR_IMAGE_PULL_POLICY`
    * `CONFIGURATION_RELOADER_IMAGE_REPOSITORY`
    * `CONFIGURATION_RELOADER_IMAGE_TAG`
    * `CONFIGURATION_RELOADER_IMAGE_DIGEST`
    * `CONFIGURATION_RELOADER_IMAGE_PULL_POLICY`
    * `FILELOG_OFFSET_SYNC_IMAGE_REPOSITORY`
    * `FILELOG_OFFSET_SYNC_IMAGE_TAG`
    * `FILELOG_OFFSET_SYNC_IMAGE_DIGEST`
    * `FILELOG_OFFSET_SYNC_IMAGE_PULL_POLICY`
    * `FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_REPOSITORY`
    * `FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_TAG`
    * `FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_DIGEST`
    * `FILELOG_OFFSET_VOLUME_OWNERSHIP_IMAGE_PULL_POLICY`
* The SignalControl collector and Edge Proxy images are not built in this repository, so `IMAGE_REPOSITORY_PREFIX`,
  `IMAGE_TAG` and `PULL_POLICY` do not apply to them. By default, the scripts use the published images that
  `helm-chart/dash0-operator/values.yaml` pins. Use these variables to override them:
    * `SIGNAL_CONTROL_COLLECTOR_IMAGE_REPOSITORY`
    * `SIGNAL_CONTROL_COLLECTOR_IMAGE_TAG`
    * `SIGNAL_CONTROL_COLLECTOR_IMAGE_DIGEST`
    * `SIGNAL_CONTROL_COLLECTOR_IMAGE_PULL_POLICY`
    * `EDGE_PROXY_IMAGE_REPOSITORY`
    * `EDGE_PROXY_IMAGE_TAG`
    * `EDGE_PROXY_IMAGE_DIGEST`
    * `EDGE_PROXY_IMAGE_PULL_POLICY`
* Similar environment variables are available for the test applications:
    * `TEST_IMAGE_REPOSITORY_PREFIX`: container registry for all test applications (defaults to "").
    * `TEST_IMAGE_TAG`: image tag for all test applications (defaults to "latest").
    * `TEST_IMAGE_PULL_POLICY`: pull policy for all test applications (defaults to "Never").
    * `SKIP_TEST_APP_IMAGE_BUILDS`: Set this to true to skip building the images for the test applications.
    * To override any of the previous three values for a specific test application image:
        * `TEST_APP_DOTNET_IMAGE_REPOSITORY`, `TEST_APP_DOTNET_IMAGE_TAG`, `TEST_APP_DOTNET_IMAGE`, and `TEST_APP_DOTNET_IMAGE_PULL_POLICY`.
        * `TEST_APP_JVM_IMAGE_REPOSITORY`, `TEST_APP_JVM_IMAGE_TAG`, `TEST_APP_JVM_IMAGE`, and `TEST_APP_JVM_IMAGE_PULL_POLICY`.
        * `TEST_APP_NODEJS_IMAGE_REPOSITORY`, `TEST_APP_NODEJS_IMAGE_TAG`, `TEST_APP_NODEJS_IMAGE`, and `TEST_APP_NODEJS_IMAGE_PULL_POLICY`.
* To run the scenario with the images that have been built from the main branch and pushed to ghcr.io most recently:
    ```
    IMAGE_REPOSITORY_PREFIX=ghcr.io/dash0hq/ \
      IMAGE_TAG=main-dev \
      PULL_POLICY="" \
      test-resources/bin/test-scenario-01-aum-operator-cr.sh
    ```
* To run the scenario with the helm chart from the official remote repository and the default images referenced in
  that chart (the Helm repository must have been installed beforehand):
  ```
  SKIP_IMAGE_BUILDS=true \
    OPERATOR_HELM_CHART=dash0-operator/dash0-operator \
    test-resources/bin/test-scenario-01-aum-operator-cr.sh
  ```
* You can add `OPERATOR_HELM_CHART_VERSION=x.y.z` to the command above to install a specific version of the
  Helm chart. This can be useful to test upgrade scenarios.

## End-to-End Tests

The end-to-end tests have been tested with
- [Docker Desktop](https://docs.docker.com/desktop/features/kubernetes/) on Mac (with its integrated Kubernetes support
  enabled with the default option `kubeadm`), and
- [kind](https://kind.sigs.k8s.io/).

Copy the file `test-resources/.env.template` to `test-resources/.env` and set `E2E_KUBECTX` to the name of the
Kubernetes context you want to use for the tests, or set `E2E_KUBECTX` via other means (e.g. export it in your shell,
via `direnv` etc.).

**Quickstart for Docker Desktop with kubeadm:** To run the end-to-end tests on Docker Desktop, run
```
E2E_KUBECTX=docker-desktop \
  IMAGE_REPOSITORY_PREFIX="" \
  PULL_POLICY="Never" \
  INGRESS_PORT=80 \
  make build-all-test-e2e
```

**Quickstart for Kind with a [local container registry](#setting-up-a-kind-cluster-for-local-testing):**: To run the
end-to-end tests on a kind cluster with a local registry, run
```
E2E_KUBECTX=kind-dash0-operator-lab \
  IMAGE_REPOSITORY_PREFIX="localhost:5001/" \
  make build-all-push-all-test-e2e
```

If you are using `test-resources/.env`, you can also add the environment variables (`IMAGE_REPOSITORY_PREFIX` etc.)
there to always have them set automatically instead of providing them with every end-to-end test run.

In general, the end-to-end tests can be run via `make test-e2e`.
The make target `test-e2e` assumes that all required images have been built beforehand and are available in the target
Kubernetes cluster (the one associated with the kubectl context determined by `E2E_KUBECTX`).

In CI, the end-to-end tests run in three shards in parallel, each shard against its own kind cluster, all clusters on the same runner (see `test-resources/bin/e2e-shards.sh`).
A run with a focus (for example `/run-e2e operator upgrade`) uses a single cluster instead.
The shards are defined by the Ginkgo labels `e2e-shard-1`, `e2e-shard-2` and `e2e-shard-3` on the containers in `test/e2e/e2e_test.go`.
Tests without a shard label on any of their containers run in the third shard.
`GINKGO_LABEL_FILTER` runs only the tests that match a Ginkgo label filter, for example `make test-e2e GINKGO_LABEL_FILTER=e2e-shard-1` runs the tests of the first shard.
The label filters of the other shards are defined in `test-resources/bin/e2e-shards.sh`.

The tests can also be run with images from any registry, like this:
```
IMAGE_REPOSITORY_PREFIX=ghcr.io/dash0hq/ \
  IMAGE_TAG=main-dev \
  PULL_POLICY="" \
  make test-e2e
```

Note that the `TEST_IMAGE_*` environment variables will also be used for auxiliary images like the Dash0 API mock.
`DASH0_API_MOCK_IMAGE_REPOSITORY`, `DASH0_API_MOCK_IMAGE_TAG`, and `DASH0_API_MOCK_IMAGE_PULL_POLICY` are supported for
individual control over this image.

All of the above use the local Helm chart from the directory `helm-chart/dash0-operator`.
The test suite can also be run with a Helm chart from a remote Helm repository:

```
OPERATOR_HELM_CHART=dash0-operator/dash0-operator \
  OPERATOR_HELM_CHART_URL=https://dash0hq.github.io/dash0-operator \
  make test-e2e
```

When running with a remote Helm chart like this, the images from the chart are used by default, instead of local images.
Running the end-to-end tests against a specific version of the Helm chart is not supported.

When an end-to-end test case fails, the test suite automatically collects pod descriptions, config maps and pod logs
from the Kubernetes cluster at the time of the failure.
The collected data can be found in `test-resources/e2e/logs`.
It is often helpful to understand why the test case has failed.
`E2E_LOGS_DIR` sets a different directory for the collected data, relative to the root of the repository.
The test suite deletes this directory when it starts.
In CI, each shard writes its collected data to `test-resources/e2e/logs/shard-<n>`, and its complete output to `test-resources/e2e/logs/shard-output`.
In addition, the data that the OpenTelemetry collectors emitted during the test suite can be reviewed in a couple of
places:
- While the test suite is running: Via the logs of the `otlp-sink` pod's `otelcol` container (the collector
  configuration has a debug exporter with detailed verbosity).
- While the test suite is running: In the `telemetry-files` volume of the `otlp-sink` pod.
  This volume is configured as `telemetryFilesVolume` in `test/e2e/otlp-sink/helm-chart/values.yaml`.
  (For systems that use a virtual machine to run containers like Docker Desktop on macOS, use
  `docker run -it --rm --privileged --pid=host justincormack/nsenter1` or a similar mechanism to get access.)
  The volume contains three files, `logs.jsonl`, `metrics.jsonl`, and `traces.jsonl`, which are newline delimited JSON
  files of the collected telemetry.
- After a failed test: In `test-resources/e2e/logs/<test name>/kubectl_-n_otlp-sink_logs_otlp-sink-.*_--all-containers=true.txt`.

### Installing Basic Infrastructure for End-to-End Tests

The end-to-end test suite installs a couple of basic infrastructure in the cluster on demand, if it is missing:
* ingress-nginx
* metrics-server
* cert-manager

If these do not exist in the cluster when starting the e2e test suite, the suite will install them on startup and remove
them once the suite is finished.
You can avoid this overhead by installing them once manually, ahead of time.
If these components do exist in the cluster when starting the e2e test suite, the suite will not install or change them,
and also not remove them once the suite is finished.

Execute the following commands to speed up the e2e test suite a bit:
```
test-resources/bin/deploy-ingress-nginx.sh
helm repo add metrics-server https://kubernetes-sigs.github.io/metrics-server/ &&
helm upgrade --install --set args={--kubelet-insecure-tls} metrics-server metrics-server/metrics-server --namespace kube-system
test-resources/cert-manager/deploy.sh
```

### Running End-to-End Tests against a Remote Cluster

Running end-to-end tests with a remote cluster requires network access from the machine running the end-to-end tests
to an ingress in the cluster.
Setting up the ingress in the cluster might depend on the specific cloud that is being used (for example, GKE
Autopilot will not allow deploying a regular ingress-nginx with port 80).
The script `test-resources/bin/deploy-ingress-nginx.sh` and the manifest `test-resources/nginx/kustomization.yaml` can
serve as a starting point, but YMMV.

Once an ingress has been set up, it needs to be made accessible from the machine running the tests.
For the ingress-nginx mentioned above, this could be achieved with port-forwarding:
```
# start this in a separate shell, leave the kubectl port-forward command running while the test suite is running
kubectl --namespace ingress-nginx port-forward $(kubectl get pods --namespace ingress-nginx -l app.kubernetes.io/component=controller -o jsonpath="{.items[0].metadata.name}") 8080:80
```

Note: The commands below assume that the remote cluster uses nodes with CPU architecture AMD64 (hence
`IMAGE_PLATFORMS=linux/amd64`), otherwise `IMAGE_PLATFORMS` might need to be set differently (in particular when the CPU
architecture of the machine running `make build-all-push-all-test-e2e` and the cluster nodes differ).

Assuming worloads in the cluster can be reached, running the end-to-end tests can be done as follows:

**With locally built images and the local Helm chart:**

These require a remote registry that you can push to, which is network-reachable from the test cluster.
If the registry requires authentication, additional steps are necessary.

```
E2E_KUBECTX=$kubectx_for_your_test_cluster \
  IMAGE_PLATFORMS=linux/amd64 \
  IMAGE_REPOSITORY_PREFIX="your-container-image-registry.com/base/path/to/repositories/" \
  make build-all-push-all-test-e2e
```

**With a published Helm chart and officially released images:**

```
E2E_KUBECTX=$kubectx_for_your_test_cluster \
  OPERATOR_HELM_CHART=dash0-operator/dash0-operator \
  OPERATOR_HELM_CHART_URL=https://dash0hq.github.io/dash0-operator \
  IMAGE_PLATFORMS=linux/amd64 \
  TEST_IMAGE_REPOSITORY_PREFIX="your-container-image-registry.com/base/path/to/repositories/" \
  make all-auxiliary-images push-all-auxiliary-images test-e2e
```

## Triggering CI Checks via Pull Request Comments

The end-to-end tests and the GKE Autopilot WorkloadAllowlist check do not run automatically for pull requests.
A comment on a pull request that starts with one of the following commands triggers them:

* `/run-e2e`: Runs the end-to-end tests on a kind cluster.
* `/run-e2e-then-review`: Runs the end-to-end tests, and marks the pull request as ready for review if they pass.
* `/run-e2e-then-merge`: Runs the end-to-end tests, and enables auto-merge if they pass.
  This is refused for draft pull requests, and when the head of the pull request has moved since the tests started.
* `/run-allowlist-check`: Deploys the Helm chart and the images built from the branch to a GKE Autopilot cluster, to
  check whether the change requires updating the GKE Autopilot WorkloadAllowlists.

`/run-e2e`, `/run-e2e-then-review` and `/run-e2e-then-merge` accept a Ginkgo focus on the same line to run a subset
of the tests, for example `/run-e2e operator upgrade`.
The focus is a case-insensitive regular expression, and a focus that matches no test fails the run.

Only users with write access to the repository can trigger the checks.
The commands only work for pull requests from branches of this repository, not for pull requests from forks.
Every comment starts a separate run of the end-to-end tests, a newer comment does not cancel a running one.
The GKE Autopilot WorkloadAllowlist check uses a shared cluster, so only one check runs at a time.
A check that is triggered while another one is already waiting replaces the waiting one, which then posts no result.

## Migration Strategy When Updating Instrumentation Values

When a new release of the operator changes the instrumentation values (new or changed environment variables, new labels,
new volumes etc.), we need to make sure that previously instrumented workloads are updated correctly. This should always
be accompanied by corresponding tests (for example new test cases in `workload_modifier_test.go`, see the test suite
`"when updating instrumentation from 0.5.1 to 0.6.0"` in commit 300a765a64a42d98dcc6d9a66dccc534b610ab65 for an
example).

## OLM Bundle

The OLM bundle in `bundle/` is generated from the Helm chart (including its CRD templates), the CSV base in
`config/manifests`, the samples in `config/samples`, the scorecard configuration in `config/scorecard`, the generation
code and `olm/values-olm.yaml` in `olm/`, the `PROJECT` file and the OLM settings in the `Makefile`
(`OPERATOR_SDK_VERSION`, `OLM_COMMITTED_BUNDLE_*`).
After changing any of them, run `make olm-bundle` and commit the changes in `bundle/`.
`make lint` fails if `bundle/` is not up to date.

The committed bundle references the image tag `0.0.0` and is not meant to be installed.
To install the operator via OLM in a test cluster, use a test bundle with your own images:

- [test-resources/bin/deploy-olm.sh](test-resources/bin/deploy-olm.sh) installs OLM into the cluster of the current
  kube context.
- [test-resources/bin/test-olm-bundle.sh](test-resources/bin/test-olm-bundle.sh) builds the images, generates a test
  bundle into `olm/build/test-bundle` via `make olm-test-bundle`, installs it with `operator-sdk run bundle` and creates
  a `Dash0OperatorConfiguration` and a `Dash0Monitoring` resource. The comment at the top of the script lists the
  required environment variables. OLM pulls the operator images and the bundle image from the registry of
  `IMAGE_REPOSITORY_PREFIX`, so they have to be pushed there, for example with `PUSH_BUILT_IMAGES=true`.
  `test-resources/bin/test-olm-bundle.sh cleanup` removes the operator again,
  [test-resources/bin/delete-olm.sh](test-resources/bin/delete-olm.sh) removes OLM.
- `make olm-scorecard BUNDLE_DIR=olm/build/test-bundle` runs the operator-sdk scorecard tests against the test bundle.

CI publishes a bundle image for every commit on `main`, which references the images built for that commit, and the
images with a pinned tag in `values.yaml` (e.g. the SignalControl collector):
`ghcr.io/dash0hq/dash0-operator-bundle:sha-<short commit sha>`, and `ghcr.io/dash0hq/dash0-operator-bundle:main-dev`
for the latest commit.
It can be installed with `operator-sdk run bundle <bundle image> --namespace <namespace> --install-mode AllNamespaces`,
without building any images.
CI generates this bundle via `make olm-release-bundle`, which tags all images of the chart that are built in this
repository with `BUNDLE_OPERATOR_IMAGE_TAG`.
Release builds publish the bundle as `ghcr.io/dash0hq/dash0-operator-bundle:<version>` (plus the other version tags of
the release and `latest`), with the release version as bundle version and image tag. They also overwrite the tag
`sha-<short commit sha>` of the tagged commit with the release bundle.

## OLM Catalog

CI also publishes an OLM catalog image (a file-based catalog with the package `dash0-operator` and the channel
`stable-v0`) for every commit on `main`, which holds the bundle image of that commit:
`ghcr.io/dash0hq/dash0-operator-catalog:main-dev`.
Pull requests and other branches build the catalog image from the bundle image `main-dev` without pushing it.
Both also hold the bundle of the latest release (from `OLM_CATALOG_FIRST_VERSION` on) in the history of the commit,
which the dev bundle `replaces`, so the upgrade from that release can be tested. The channel head stays the dev bundle.
The build for the highest release tag publishes the release catalog `ghcr.io/dash0hq/dash0-operator-catalog:<version>`,
which holds the bundles of all releases from `OLM_CATALOG_FIRST_VERSION` (`.github/workflows/ci.yaml`) on. It is also
tagged with the other version tags of the release, `latest` and `sha-<short commit sha>` (which overwrites the dev
catalog of that commit). Users install the operator from this catalog and receive upgrades through it if their
`CatalogSource` polls the image (`spec.updateStrategy.registryPoll`).

- A release tag whose bundle image is missing (e.g. its CI run failed or was cancelled) makes the catalog build of
  every later release fail. Re-run the CI workflow of that tag, then the catalog job of the highest release tag.
  Re-running the image builds of an older tag can move the tags `latest`, `<major>` and `<major>.<minor>` of the
  images back to that version, so re-run only the failed jobs where possible. A release tag on a commit from before
  bundle images were pushed for tags never gets one, not even by a re-run; raise `OLM_CATALOG_FIRST_VERSION` above it
  instead.
- Never delete a release tag: the next catalog would no longer contain that release, and installations of it would
  not be upgraded anymore.
- A new major version (e.g. `1.0.0`) gets its own channel (`stable-v1`) without an upgrade edge from `stable-v0`.
  The catalog build fails for it until such an edge (e.g. `skipRange: '<1.0.0'` on the `stable-v1` entries) has been
  added and the check in `olm/bin/resolve-catalog-bundles.sh` has been adjusted. Users then have to switch their
  `Subscription` to `stable-v1`.

To test a catalog:

- [test-resources/bin/test-olm-catalog.sh](test-resources/bin/test-olm-catalog.sh) installs the operator from a catalog
  image via a `CatalogSource`, an `OperatorGroup` and a `Subscription`, and creates a `Dash0OperatorConfiguration` and
  a `Dash0Monitoring` resource. It installs the catalog `main-dev` unless `CATALOG_IMAGE` is set, and does not build
  any images. With `CATALOG_POLL_INTERVAL` (e.g. `5m`), OLM polls the catalog image for updates, which is needed to
  test the upgrade to the next release with `CATALOG_IMAGE=ghcr.io/dash0hq/dash0-operator-catalog:latest`.
  `CATALOG_STARTING_CSV` (e.g. `dash0-operator.v0.162.0`) installs that version instead of the channel head, and
  every upgrade then waits for the approval of its `InstallPlan`, e.g. to test the upgrade from the latest release to
  `main-dev`. `test-resources/bin/test-olm-catalog.sh cleanup` removes the operator again; the CRDs remain, as after an
  uninstall via OLM.
- `make olm-catalog CATALOG_BUNDLE_IMAGES="<bundle image> ..."` renders and validates a catalog with the given bundle
  images into `olm/build/catalog` (`CATALOG_DIR`). Reference the bundle images by digest, a tag can be overwritten.
  With the local registry of the kind setup, also set `CATALOG_REGISTRY_USE_HTTP=true`. With
  `CATALOG_UPGRADE_FROM_BUNDLE_IMAGE="<bundle image>"`, the only bundle of `CATALOG_BUNDLE_IMAGES` replaces that bundle.
  `make olm-catalog-image push-olm-catalog-image` builds and pushes the catalog image
  `${IMAGE_REPOSITORY_PREFIX}dash0-operator-catalog:v0.0.1` (`CATALOG_IMAGE_REPOSITORY`, `CATALOG_IMAGE_TAG`), which
  `test-olm-catalog.sh` then installs with `CATALOG_IMAGE`.
- In CI, [olm/bin/resolve-catalog-bundles.sh](olm/bin/resolve-catalog-bundles.sh) determines the bundle images of the
  catalog and resolves them to digests.
- For every commit on `main`, CI installs the catalog `main-dev` on MicroShift, which runs in a container started by
  [minc](https://github.com/minc-org/minc) (workflow `.github/workflows/microshift-olm-catalog-check.yaml`). The check
  [.github/workflows/scripts/microshift-olm-catalog-check.sh](.github/workflows/scripts/microshift-olm-catalog-check.sh)
  runs `test-olm-catalog.sh` and waits until the collectors are ready. If the catalog has an upgrade edge from a
  release, a second run on its own cluster installs that release (`UPGRADE_FROM_CSV`), approves the upgrade to the dev
  bundle and runs the checks again. It also works with a local minc cluster: run
  `minc create`, add its kube context `microshift` to `ALLOWED_KUBECTXS` (in `test-resources/.env`, if it sets the
  variable), then run the script.

## OLM Community Catalog

Releases can also be published in the OpenShift community catalog (`community-operators` in the OperatorHub of the
OpenShift console) via pull requests to
[redhat-openshift-ecosystem/community-operators-prod](https://github.com/redhat-openshift-ecosystem/community-operators-prod).
The package `dash0-operator` there is a file-based catalog rendered from an `olm.semver` template with the channel
`stable-v0`, like the self-hosted catalog, and the submitted bundle is a copy of the release bundle image. After a pull
request has been merged, the release pipeline of `community-operators-prod` adds the bundle to
`operators/dash0-operator/catalog-templates/semver.yaml`, then opens and merges the pull request that updates the
catalogs. A release can be left out, every release in `stable-v0` upgrades directly to the newest one.

[olm/bin/prepare-community-bundle.sh](olm/bin/prepare-community-bundle.sh) (`make olm-community-bundle`) prepares the
content of such a pull request in a clone of `community-operators-prod`: it copies the bundle of the release from
`ghcr.io/dash0hq/dash0-operator-bundle:<version>` into `operators/dash0-operator/<version>/`, adds its
`release-config.yaml` and validates the bundle like the pipeline does. For the first submission, it also writes
`operators/dash0-operator/ci.yaml` and the catalog template `operators/dash0-operator/catalog-templates/semver.yaml`.

A merged bundle cannot be changed anymore, a defect has to be fixed in a new release. The pipeline is documented in
[Contributing via PR](https://redhat-openshift-ecosystem.github.io/operator-pipelines/users/contributing-via-pr/),
[File based catalog workflow](https://redhat-openshift-ecosystem.github.io/operator-pipelines/users/fbc_workflow/) and
[Troubleshooting for Community Operators](https://redhat-openshift-ecosystem.github.io/operator-pipelines/users/community-operators-troubleshooting/).

Releases can also be published on [operatorhub.io](https://operatorhub.io) via pull requests to
[k8s-operatorhub/community-operators](https://github.com/k8s-operatorhub/community-operators). This repository uses
the bundle format instead of a file-based catalog: `operators/dash0-operator/ci.yaml` sets `updateGraph: semver-mode`,
so every bundle replaces the next lower version, and the channel is `stable` from `metadata/annotations.yaml` of the
bundle, not `stable-v0`. `make olm-community-bundle COMMUNITY_CATALOG=operatorhub` prepares such a pull request in a
clone of `community-operators`, without `release-config.yaml` and catalog template. The first pull request of a new
operator, and every pull request whose author is listed in `reviewers` of `ci.yaml`, is merged automatically once its
tests have passed. Of a merged bundle, only the description, the display name, the icon and `alm-examples` can still be
changed. Since `stable` is not split by major version, `1.0.0` would upgrade existing installations with automatic
approval directly; decide on the channel of the `1.0.0` bundle before releasing it. The pipeline is documented in
[Submitting your Operator via Pull Requests](https://k8s-operatorhub.github.io/community-operators/contributing-via-pr/)
and [Troubleshooting](https://k8s-operatorhub.github.io/community-operators/troubleshooting/).

For every release tag, CI pushes a branch with the submission to the forks `dash0hq/community-operators-prod` and
`dash0hq/community-operators-operatorhub` (workflow `.github/workflows/push-community-operator-branch.yaml`), as soon
as the first submission to the catalog has been merged. The workflow posts the links for opening the pull requests to
the Slack channel that also receives the results of the end-to-end tests (secret `SLACK_CHANNEL_ID`), and the job
summaries have them as well. If a submission fails before its branch has been pushed, the workflow posts a failure
message to that channel instead.

Every day, the workflow `.github/workflows/community-catalogs-release-check.yaml` checks whether the catalogs that
clusters install from have the latest release, once it has been published on GitHub for 48 hours: the OpenShift
community catalog in each OpenShift version that `operators/dash0-operator/ci.yaml` of `community-operators-prod` lists
(read via the API of the Red Hat Ecosystem Catalog), and the catalog image `quay.io/operatorhubio/catalog:latest` of
operatorhub.io. A catalog that is behind is reported to the same Slack channel, on every run until it has caught up.
Typical causes are a pull request that has not been opened or merged yet, workflow runs of a pull request to
`k8s-operatorhub/community-operators` that wait for the approval of a maintainer of that repository (the first pull
request of each author), a run of the release workflow of `k8s-operatorhub/community-operators` after the merge that is
still waiting for other runs or has failed (see the Actions runs of that repository), and a failed pipeline in
`community-operators-prod`, e.g. of the catalog update pull request that `rh-operator-bundle-bot` opens after the
merge. In `community-operators-prod`, the comment `/pipeline restart operator-hosted-pipeline` restarts the
tests before the merge and `/pipeline restart operator-release-pipeline` the release after the merge (see
"Troubleshooting for Community Operators" above). In `k8s-operatorhub/community-operators`, the comment `/retest`
restarts failed tests. A release that is left out on purpose is reported as well, until a newer release is in that
catalog. A catalog that cannot be checked, e.g. because one of its sources is unavailable, is reported as not checked,
and the other catalog is checked anyway; the workflow run has the error. A failure message without any line for a
catalog means that the release to check could not be determined or that the job did not finish. A run that succeeds
after a failed one reports the resolution to the channel, except for manual runs with a `version`: their failure
messages are not followed by a resolution message. If the previous run cannot be determined, e.g. because the GitHub
API is unavailable, the resolution is reported anyway.

## Testing with Kyverno

[test-resources/bin/deploy-kyverno.sh](test-resources/bin/deploy-kyverno.sh) installs Kyverno and the upstream Kyverno
policies (Pod Security Standards "restricted", `require-non-root-groups` and `require-ro-rootfs`) in Enforce mode into
the cluster of the current kube context, for testing the operator's workloads against restrictive admission policies.
Kyverno only validates resources in the operator namespace (or in the namespaces listed in
`KYVERNO_ENFORCED_NAMESPACES`), so that other components in the test cluster are not affected.
The script also creates the `PolicyException` for the collector DaemonSet that is described in
[platform-specific.md](helm-chart/dash0-operator/docs/platform-specific.md#kyverno-policies-and-the-collector-daemonset),
unless `DEPLOY_KYVERNO_POLICY_EXCEPTION=false` is set.
The exception lives in the Kyverno namespace, since the test scenario scripts delete the operator namespace.
[test-resources/bin/test-scenario-16-kyverno.sh](test-resources/bin/test-scenario-16-kyverno.sh) runs
`deploy-kyverno.sh`, then deploys the operator with the target-allocator, the kubectl connector and SignalControl
enabled, and fails unless all of the operator's workloads are admitted and become ready.
Kyverno rejects workloads like Deployments and DaemonSets when they are created or updated, which shows up as an error
in the Helm output or in the operator manager's log, and it rejects pods, which shows up as events with the reason
`FailedCreate` (`kubectl get events --namespace operator-namespace --field-selector reason=FailedCreate`).
[test-resources/bin/delete-kyverno.sh](test-resources/bin/delete-kyverno.sh) removes Kyverno again.
`test-resources/bin/test-cleanup.sh` also removes Kyverno if it is installed, after uninstalling the operator, so that
Kyverno validates the operator's pre-delete hook as well. A rejected hook shows up as an error of `helm uninstall` in
the output of the cleanup script. All test scenario scripts except
`test-scenario-03-rebuild-update-operator-no-cleanup.sh` start with the cleanup and therefore remove Kyverno;
`test-olm-bundle.sh`, `test-olm-catalog.sh` and `test-env-var-fallback.sh` do not remove it.
