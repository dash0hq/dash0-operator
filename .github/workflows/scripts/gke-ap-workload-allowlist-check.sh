#!/usr/bin/env bash

# SPDX-FileCopyrightText: Copyright 2025 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# A smoke test to check whether the most recently published Helm chart has been modified in a way that would require
# updating the GKE Autopilot WorkloadAllowlists.
# The test tries to deploy the chart to a GKE Autopilot cluster.
#
# - By default, the most recent published Helm chart (dash0-operator/dash0-operator) will be tested.
# - Set USE_LOCAL_CHART=true to test a local Helm chart.
#   By default, the local chart directory helm-chart/dash0-operator will be used, set OPERATOR_HELM_CHART to override that.
#   When using a local Helm chart, the container image repositories ghcr.io/dash0hq/gke-ap-xxx will be used by default.
#   (These are allow-listed in addition to the official ghcr.io/dash0hq repositories in the Google GKE AutoPilot allowlists.
#   Testing with arbitrary container image repositories is not supported due to allowlist restrictions on the container images.)
#   IMPORTANT: Make sure the ghcr.io/dash0hq/gke-ap-xxx repositories have up-to-date images that represent your current
#   branch. This script does not build or push images.
#   With a local Helm chart, all images built in this repository are deployed with the image pull policy Always, so that
#   a node does not reuse an image it has cached for the same tag in an earlier run.
#   The Signal Control collector, Edge Proxy and synthetics-worker images are not built in this repository, they are
#   always pulled from the official ghcr.io/dash0hq repositories. The same applies to the eBPF profiler image
#   (ghcr.io/parca-dev/parca-agent).
# - Use IMAGE_REPOSITORY_PREFIX to control the prefix of the container image repositories used with a local Helm chart
#   (defaults to "ghcr.io/dash0hq/gke-ap-"). For example, set it to "ghcr.io/dash0hq/" to use the official image
#   repositories (both prefixes are allow-listed on the GKE Autopilot cluster).
# - Use IMAGE_TAG to control which tag is used for the container images (defaults to "latest").

set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"/../../..

# Prints a message prefixed with the current UTC time, so the duration of each step can be derived from the output.
log() {
  echo "[$(date -u +%Y-%m-%dT%H:%M:%SZ)] $*"
}

operator_namespace=gke-ap-workload-allowlist-check-operator
monitored_namespace=gke-ap-workload-allowlist-check-monitored
use_local_chart="${USE_LOCAL_CHART:-}"
if [[ "$use_local_chart" = "true" ]]; then
  chart="${OPERATOR_HELM_CHART:-helm-chart/dash0-operator}"
  image_tag="${IMAGE_TAG:-latest}"
  image_repository_prefix="${IMAGE_REPOSITORY_PREFIX:-ghcr.io/dash0hq/gke-ap-}"
  # Only the official ghcr.io/dash0hq repositories and the ghcr.io/dash0hq/gke-ap- repositories are allow-listed on the
  # GKE Autopilot cluster. Using any other prefix would make the operator pods unschedulable.
  if [[ "$image_repository_prefix" != "ghcr.io/dash0hq/" && "$image_repository_prefix" != "ghcr.io/dash0hq/gke-ap-" ]]; then
    log "ERROR: unsupported IMAGE_REPOSITORY_PREFIX '$image_repository_prefix'."
    log "Only 'ghcr.io/dash0hq/' and 'ghcr.io/dash0hq/gke-ap-' are allow-listed."
    exit 1
  fi
else
  chart="${OPERATOR_HELM_CHART:-dash0-operator/dash0-operator}"
fi
helm_release_name=dash0-operator
synthetics_worker_location_id=gke-ap-allowlist-check

# Directory used to collect cluster diagnostics when the check fails. The path is relative to the repository root (we cd
# into it above), which is also the working directory of the GitHub Actions job, so the workflow can upload the directory
# as an artifact. The upload-artifact action will automatically creates a zip archive.
diagnostics_dir=gke-ap-allowlist-check-diagnostics

# Set to "true" once all checks have passed. As long as this is not "true" when cleanup() runs, we assume the check has
# failed and collect cluster diagnostics before tearing everything down.
check_succeeded=false

# Collects diagnostic information from the cluster (workloads, pods, their logs, events, config maps and the relevant
# custom resources) into $diagnostics_dir. This runs at the start of cleanup() when the check has failed, that is,
# before "helm uninstall" removes everything from the cluster.
collect_diagnostics() {
  set +e
  log "the check did not succeed, collecting cluster diagnostics into \"$diagnostics_dir\" before cleanup"
  mkdir -p "$diagnostics_dir"

  # Runs a command and stores its combined stdout/stderr in $diagnostics_dir/$1. Best effort: a failing command must
  # never abort the diagnostics collection or the cleanup.
  dump() {
    local file="$diagnostics_dir/$1"
    shift
    log "collecting $file"
    mkdir -p "$(dirname "$file")"
    {
      echo "\$ $*"
      echo
      "$@" 2>&1
    } > "$file" || echo "(command exited with a non-zero status)" >> "$file"
  }

  dump nodes-get.txt kubectl get nodes -o wide --show-labels
  dump nodes-describe.txt kubectl describe nodes

  # Cluster-scoped GKE Autopilot allowlist resources. A mismatch or a not-yet-ready AllowlistSynchronizer is the most
  # likely reason for this check to fail.
  dump allowlistsynchronizers-get.txt kubectl get allowlistsynchronizers.auto.gke.io -o wide
  dump allowlistsynchronizers-describe.txt kubectl describe allowlistsynchronizers.auto.gke.io
  dump workloadallowlists-get.txt kubectl get workloadallowlists.auto.gke.io -o wide
  dump workloadallowlists-describe.txt kubectl describe workloadallowlists.auto.gke.io

  # Dash0 custom resources.
  dump dash0monitorings-get.txt kubectl get dash0monitorings.operator.dash0.com --all-namespaces -o wide
  dump dash0monitorings-describe.txt kubectl describe dash0monitorings.operator.dash0.com --all-namespaces
  dump dash0operatorconfigurations-get.txt kubectl get dash0operatorconfigurations.operator.dash0.com -o wide
  dump dash0operatorconfigurations-describe.txt kubectl describe dash0operatorconfigurations.operator.dash0.com
  dump dash0signalcontrols-get.txt kubectl get dash0signalcontrols.operator.dash0.com -o wide
  dump dash0signalcontrols-describe.txt kubectl describe dash0signalcontrols.operator.dash0.com

  # Cluster-wide events (scheduling and allowlist rejections often show up here).
  dump events-all-namespaces.txt kubectl get events --all-namespaces --sort-by=.lastTimestamp

  local namespace
  for namespace in "$operator_namespace" "$monitored_namespace"; do
    dump "$namespace/workloads-get.txt" \
      kubectl get deployments,daemonsets,statefulsets,replicasets,jobs,pods,configmaps,services \
      --namespace "$namespace" -o wide
    dump "$namespace/workloads-describe.txt" \
      kubectl describe deployments,daemonsets,statefulsets,jobs --namespace "$namespace"
    dump "$namespace/pods-describe.txt" kubectl describe pods --namespace "$namespace"
    dump "$namespace/configmaps-describe.txt" kubectl describe configmaps --namespace "$namespace"
    dump "$namespace/events.txt" kubectl get events --namespace "$namespace" --sort-by=.lastTimestamp

    # Collect logs (all containers, current and previous) for every pod in the namespace.
    local pod
    while IFS= read -r pod; do
      [[ -z "$pod" ]] && continue
      dump "$namespace/logs-${pod}.txt" \
        kubectl logs --namespace "$namespace" "$pod" --all-containers=true --prefix=true
      # Previous logs only exist for containers that have restarted; ignore the file if there are none.
      log "collecting the previous logs of pod $pod in namespace $namespace, if any"
      if ! kubectl logs --namespace "$namespace" "$pod" --all-containers=true --prefix=true --previous \
        > "$diagnostics_dir/$namespace/logs-${pod}-previous.txt" 2>/dev/null; then
        rm -f "$diagnostics_dir/$namespace/logs-${pod}-previous.txt"
      fi
    done < <(kubectl get pods --namespace "$namespace" \
      -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null)
  done

  log "cluster diagnostics have been collected in \"$diagnostics_dir\""
  set -e
}

cleanup() {
  if [[ "$check_succeeded" != "true" ]]; then
    collect_diagnostics
  fi

  set +e
  set -x
  log "running cleanup"

  log "uninstalling the helm release $helm_release_name"
  helm uninstall \
    --namespace "$operator_namespace" \
    --ignore-not-found \
    --wait \
    "$helm_release_name"

  # The post-delete hook removes the AllowlistSynchronizer and the WorkloadAllowlists it has installed. Keep checking for a
  # while, since GKE might recreate allowlists shortly after they have been removed.
  log "checking that no GKE Autopilot WorkloadAllowlists are left after uninstalling the helm release"
  local leftover_allowlists=""
  local leftover_allowlists_found=false
  for _ in {1..12}; do
    leftover_allowlists=$(kubectl get workloadallowlists.auto.gke.io --no-headers --show-labels --ignore-not-found 2>/dev/null || true)
    if [[ -n "$leftover_allowlists" ]]; then
      log "ERROR: WorkloadAllowlists are left after uninstalling the helm release:"
      echo "$leftover_allowlists"
      log "AllowlistSynchronizers:"
      kubectl get allowlistsynchronizers.auto.gke.io -o yaml || true
      # The post-delete job is deleted when it succeeds, its logs are only available if it has failed.
      log "logs of the post-delete job, if it still exists:"
      kubectl logs --namespace "$operator_namespace" job/dash0-operator-post-delete-remove-allowlist-synchronizer || true
      leftover_allowlists_found=true
      break
    fi
    sleep 5
  done

  # If the workload allow list for the pre-delete hook does not match, it might stick around as a Zombie job, force-delete it.
  log "deleting the pre-delete job"
  kubectl delete job --namespace "$operator_namespace" --ignore-not-found "${helm_release_name}-pre-delete" --wait --grace-period=0 --force

  log "deleting namespace $operator_namespace"
  kubectl delete namespace "$operator_namespace" --ignore-not-found --grace-period=0 --force

  log "deleting namespace $monitored_namespace"
  kubectl delete namespace "$monitored_namespace" --ignore-not-found --grace-period=0 --force

  log "uninstalling podinfo and deleting the namespace ensure-at-least-one-node"
  helm uninstall --namespace ensure-at-least-one-node podinfo
  kubectl delete namespace ensure-at-least-one-node --ignore-not-found --grace-period=0 --force

  set +x
  set -e
  if [[ "$leftover_allowlists_found" == "true" ]]; then
    exit 1
  fi
  return 0
}

retry_command() {
  local max_retries=10
  local retry_delay=5
  local attempt=1

  while [[ $attempt -le $max_retries ]]; do
    if "$@"; then
      return 0
    fi

    if [[ $attempt -eq $max_retries ]]; then
      log "Command failed after $max_retries attempts: $*"
      return 1
    fi

    log "Attempt $attempt failed, retrying in ${retry_delay} seconds..."
    sleep $retry_delay
    attempt=$((attempt + 1))
  done
}

# Verifies that the running pods in the operator namespace that match the label selector $1 carry the GKE Autopilot
# WorkloadAllowlist match label. $2 is the name of the workload used in log messages.
verify_matching_allowlist() {
  local selector=$1
  local workload=$2
  local all_matching_allowlists
  local matching_allowlist
  all_matching_allowlists=$(kubectl get pods \
    --namespace "$operator_namespace" \
    --selector "$selector" \
    --field-selector status.phase=Running \
    -o jsonpath="{.items[*].metadata.labels['cloud\.google\.com/matching-allowlist']}")
  read -r matching_allowlist _ <<< "$all_matching_allowlists"
  if [[ -z "$matching_allowlist" ]]; then
    log "ERROR: the $workload pods did not match any GKE Autopilot WorkloadAllowlist,"
    log "the WorkloadAllowlists probably need to be updated for the current Helm chart."
    exit 1
  fi
  log "the $workload pods matched the WorkloadAllowlist \"$matching_allowlist\""
}

log "kubectl version:"
kubectl version
echo
log "current kubectx: $(kubectl config current-context)"
echo

# Install a trap to make sure we clean up after ourselves, no matter the outcome of the check.
trap cleanup HUP INT TERM EXIT

# Deploy a dummy pod, to ensure the cluster is scaled up to at least one node. GKE AP has the infuriating UX problem
# that for example a namespace can be in state terminating forever if it is scaled down to zero nodes.
log "deploying podinfo to make sure the cluster is scaled up to at least one node"
helm repo add podinfo https://stefanprodan.github.io/podinfo
kubectl create namespace ensure-at-least-one-node || true
helm install --namespace ensure-at-least-one-node podinfo podinfo/podinfo || true

if [[ "$chart" != "helm-chart/dash0-operator" ]]; then
  log "installing the operator helm repo"
  helm repo add dash0-operator https://dash0hq.github.io/dash0-operator
  helm repo update dash0-operator
fi

# Verify that the cluster does not already contain leftover GKE Autopilot allowlist resources from a previous run. This might
# make the test invalid. We want to verify that the Helm chart correctly installs the AllowlistSynchronizer before deploying
# the operator, and that cleanup works correctly when removing the Helm chart. A manually installed AllowlistSynchronizer
# or WorkloadAllowlist might hide issues.
log "checking that no GKE Autopilot allowlist resources exist before the check starts"
existing_synchronizers=$(kubectl get allowlistsynchronizers.auto.gke.io --no-headers --ignore-not-found 2>/dev/null || true)
existing_allowlists=$(kubectl get workloadallowlists.auto.gke.io --no-headers --ignore-not-found 2>/dev/null || true)
if [[ -n "$existing_synchronizers" || -n "$existing_allowlists" ]]; then
  log "ERROR: the cluster already contains GKE Autopilot allowlist resources, please clean them up before running the check."
  if [[ -n "$existing_synchronizers" ]]; then
    log "Existing AllowlistSynchronizers:"
    echo "$existing_synchronizers"
  fi
  if [[ -n "$existing_allowlists" ]]; then
    log "Existing WorkloadAllowlists:"
    echo "$existing_allowlists"
  fi
  exit 1
fi

# Create the namespace and a dummy auth token secret.
log "creating operator namespace $operator_namespace and auth token secret"
kubectl create namespace "$operator_namespace"
kubectl create secret \
  generic \
  dash0-authorization-secret \
  --namespace "$operator_namespace" \
  --from-literal=token=dummy-token

# Try to install the Helm chart. The operator.dash0Export.* values are not set, the script creates the operator
# configuration resource after the installation.
helm_command="helm install --namespace $operator_namespace"
helm_command+=" --set operator.gke.autopilot.enabled=true"
# Two replicas of the cluster metrics collector add the topology spread constraints, the pod disruption budget and the
# k8s_leader_elector extension (with its lease role) to the cluster metrics collector.
helm_command+=" --set operator.collectors.deploymentReplicas=2"
# Signal Control: the pull policies add optional env vars to the operator manager, enablePprof adds the optional pprof
# port to the Edge Proxy. A single replica is enough for the check and reduces the capacity GKE Autopilot has to add.
helm_command+=" --set operator.signalControl.enabled=true"
helm_command+=" --set operator.signalControl.edgeProxy.enablePprof=true"
helm_command+=" --set operator.signalControl.edgeProxy.replicas=1"
helm_command+=" --set operator.collectors.signalControlCollectorReplicas=1"
helm_command+=" --set operator.signalControlCollectorImage.pullPolicy=IfNotPresent"
helm_command+=" --set operator.edgeProxyImage.pullPolicy=IfNotPresent"
# agent0-connector: insecure adds the optional env var DASH0_AGENT0_CONNECTOR_INSECURE to the operator manager and the
# agent0-connector, enablePprof adds the optional env var DASH0_PPROF_PORT to the agent0-connector.
helm_command+=" --set operator.kubectlConnector.enabled=true"
helm_command+=" --set operator.kubectlConnector.enablePprof=true"
helm_command+=" --set operator.kubectlConnector.serverAddress=agent0.dummy-url.aws.dash0.com:4317"
helm_command+=" --set operator.kubectlConnector.secretRef.name=dash0-authorization-secret"
helm_command+=" --set operator.kubectlConnector.secretRef.key=token"
helm_command+=" --set operator.kubectlConnector.insecure=true"
# eBPF profiler: the Dash0 export in the operator configuration resource makes the operator deploy the debuginfo-proxy
# as well.
helm_command+=" --set operator.ebpfProfilerEnabled=true"
# synthetics-worker: insecure adds the optional env vars DASH0_SYNTHETICS_WORKER_INSECURE to the operator manager and
# SYNTHETICS_INSECURE to the synthetics-worker, the pull policy adds an optional env var to the operator manager. The
# instance is configured in the operator configuration resource.
helm_command+=" --set operator.syntheticsWorker.enabled=true"
helm_command+=" --set operator.syntheticsWorker.serverAddress=synthetics.dummy-url.aws.dash0.com:4317"
helm_command+=" --set operator.syntheticsWorker.insecure=true"
helm_command+=" --set operator.syntheticsWorkerImage.pullPolicy=IfNotPresent"
if [[ "$use_local_chart" = "true" ]]; then
  # Image tags of local builds are mutable, hence the pull policy Always, see the comment at the top of the file.
  helm_command+=" --set operator.image.repository=${image_repository_prefix}operator-controller"
  helm_command+=" --set operator.image.tag=$image_tag"
  helm_command+=" --set operator.image.pullPolicy=Always"
  helm_command+=" --set operator.instrumentationImage.repository=${image_repository_prefix}instrumentation"
  helm_command+=" --set operator.instrumentationImage.tag=$image_tag"
  helm_command+=" --set operator.instrumentationImage.pullPolicy=Always"
  helm_command+=" --set operator.collectorImage.repository=${image_repository_prefix}collector"
  helm_command+=" --set operator.collectorImage.tag=$image_tag"
  helm_command+=" --set operator.collectorImage.pullPolicy=Always"
  helm_command+=" --set operator.configurationReloaderImage.repository=${image_repository_prefix}configuration-reloader"
  helm_command+=" --set operator.configurationReloaderImage.tag=$image_tag"
  helm_command+=" --set operator.configurationReloaderImage.pullPolicy=Always"
  helm_command+=" --set operator.filelogOffsetSyncImage.repository=${image_repository_prefix}filelog-offset-sync"
  helm_command+=" --set operator.filelogOffsetSyncImage.tag=$image_tag"
  helm_command+=" --set operator.filelogOffsetSyncImage.pullPolicy=Always"
  helm_command+=" --set operator.filelogOffsetVolumeOwnershipImage.repository=${image_repository_prefix}filelog-offset-volume-ownership"
  helm_command+=" --set operator.filelogOffsetVolumeOwnershipImage.tag=$image_tag"
  helm_command+=" --set operator.filelogOffsetVolumeOwnershipImage.pullPolicy=Always"
  helm_command+=" --set operator.targetAllocatorImage.repository=${image_repository_prefix}target-allocator"
  helm_command+=" --set operator.targetAllocatorImage.tag=$image_tag"
  helm_command+=" --set operator.targetAllocatorImage.pullPolicy=Always"
  helm_command+=" --set operator.kubectlConnectorImage.repository=${image_repository_prefix}agent0-connector"
  helm_command+=" --set operator.kubectlConnectorImage.tag=$image_tag"
  helm_command+=" --set operator.kubectlConnectorImage.pullPolicy=Always"
  helm_command+=" --set operator.debuginfoProxyImage.repository=${image_repository_prefix}debuginfo-proxy"
  helm_command+=" --set operator.debuginfoProxyImage.tag=$image_tag"
  helm_command+=" --set operator.debuginfoProxyImage.pullPolicy=Always"
fi
helm_command+=" $helm_release_name"
helm_command+=" $chart"

log "running: $helm_command"
$helm_command

# The operator configuration resource is created here instead of via operator.dash0Export.*: the resource the operator
# creates from these Helm values has no synthetics-worker instances, and the validation webhook rejects an enabled
# synthetics-worker without instances. The post-install hook has already waited for the webhook to become reachable.
log "deploying the operator configuration resource"
kubectl create -f - <<EOF
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0OperatorConfiguration
metadata:
  name: dash0-operator-configuration-resource
spec:
  exports:
    - dash0:
        endpoint: ingress.dummy-url.aws.dash0.com:4317
        authorization:
          secretRef:
            name: dash0-authorization-secret
            key: token
        apiEndpoint: https://api.dummy-url.aws.dash0.com
  clusterName: dummy-cluster-name
  prometheusCrdSupport:
    enabled: true
  profiling:
    ebpfProfiler:
      enabled: true
  syntheticsWorker:
    instances:
      - locationId: $synthetics_worker_location_id
        authorization:
          secretRef:
            name: dash0-authorization-secret
            key: token
EOF
log "waiting for the operator configuration resource to become available"
kubectl wait dash0operatorconfigurations.operator.dash0.com/dash0-operator-configuration-resource \
  --for condition=Available --timeout 60s

# Wait for the OTel collector workloads to become ready, this ensures that the WorkloadAllowlists for those also match.
log "helm install has been successful, waiting for the collectors to be deployed and become ready"

log "waiting for the daemonset collector to be created"
set -x
kubectl wait \
  --for=create \
  daemonset "${helm_release_name}-opentelemetry-collector-agent-daemonset" \
  --namespace "$operator_namespace" \
  --timeout=60s
set +x
# Wait for one ready pod instead of using "kubectl rollout status", which requires a ready pod on every node: GKE
# Autopilot inflates a gke-system-balloon-pod to park the spare capacity of an under-utilized node, and that pod runs
# with the priority class system-node-critical, which a daemonset pod (priority 0) can neither fit alongside nor
# preempt. A daemonset pod pinned to such a node stays pending no matter how long we wait.
log "waiting for at least one pod of the daemonset collector to become ready"
deadline=$((SECONDS + 90))
until [[ "$(kubectl get daemonset "${helm_release_name}-opentelemetry-collector-agent-daemonset" \
  --namespace "$operator_namespace" -o jsonpath='{.status.numberReady}')" -ge 1 ]]; do
  if (( SECONDS >= deadline )); then
    log "ERROR: no pod of the daemonset collector became ready within 90 seconds"
    exit 1
  fi
  sleep 5
done
log "at least one daemonset collector pod is ready now"
# Verify that the GKE Autopilot warden has added the WorkloadAllowlist match label to the daemonset pod.
verify_matching_allowlist app.kubernetes.io/component=agent-collector "daemonset collector"

log "waiting for the deployment collector to be created"
set -x
kubectl wait \
  --for=create \
  deployment "${helm_release_name}-cluster-metrics-collector-deployment" \
  --namespace "$operator_namespace" \
  --timeout=30s
set +x
log "waiting for the deployment collector rollout to finish"
set -x
kubectl \
  rollout status \
  deployment "${helm_release_name}-cluster-metrics-collector-deployment" \
  --namespace "$operator_namespace" \
  --timeout 60s
set +x

log "the deployment collector is ready now"

log "deploying a monitoring resource to trigger deploying the target-allocator"

kubectl create namespace "$monitored_namespace"
kubectl apply --namespace "$monitored_namespace" -f - <<EOF
apiVersion: operator.dash0.com/v1beta1
kind: Dash0Monitoring
metadata:
  name: dash0-monitoring-resource
EOF
log "waiting for the monitoring resource to show up"
retry_command kubectl get --namespace "$monitored_namespace" dash0monitorings.operator.dash0.com/dash0-monitoring-resource
log "waiting for the monitoring resource to become available"
kubectl wait --namespace "$monitored_namespace" dash0monitorings.operator.dash0.com/dash0-monitoring-resource --for condition=Available --timeout 30s

log "waiting for the target-allocator to be created"
set -x
kubectl wait \
  --for=create \
  deployment "${helm_release_name}-opentelemetry-target-allocator-deployment" \
  --namespace "$operator_namespace" \
  --timeout=60s
set +x
log "waiting for the target-allocator rollout to finish"
set -x
kubectl \
  rollout status \
  deployment "${helm_release_name}-opentelemetry-target-allocator-deployment" \
  --namespace "$operator_namespace" \
  --timeout 60s
set +x

log "the target-allocator is ready now"

# The operator instruments workloads in the monitored namespace via its mutating webhook, and GKE Autopilot validates
# the modified pod spec (before GKE version 1.37.2-gke.1042000, it rejects volumes of type image). The pod might need a
# new node, and pulling an image has taken almost two minutes on a GKE Autopilot node before, hence the timeout.
log "deploying podinfo to the monitored namespace to check that GKE Autopilot admits an instrumented workload"
helm install --namespace "$monitored_namespace" --wait --timeout 300s podinfo podinfo/podinfo
instrumentation_volume=$(kubectl get pods \
  --namespace "$monitored_namespace" \
  --field-selector status.phase=Running \
  -o jsonpath='{.items[*].spec.volumes[?(@.name=="dash0-instrumentation")].name}')
if [[ -z "$instrumentation_volume" ]]; then
  log "ERROR: the podinfo pod has no dash0-instrumentation volume, the operator has not instrumented it"
  exit 1
fi
log "the operator has instrumented the podinfo pod, and GKE Autopilot has admitted it"

log "waiting for the agent0-connector to be created"
set -x
kubectl wait \
  --for=create \
  deployment "${helm_release_name}-agent0-connector" \
  --namespace "$operator_namespace" \
  --timeout=60s
set +x
# The agent0-connector cannot connect to the dummy server address, but it keeps reconnecting instead of exiting, and it
# has no readiness probe.
log "waiting for the agent0-connector rollout to finish"
set -x
kubectl \
  rollout status \
  deployment "${helm_release_name}-agent0-connector" \
  --namespace "$operator_namespace" \
  --timeout 120s
set +x
log "the agent0-connector is ready now"
verify_matching_allowlist app.kubernetes.io/name=dash0-agent0-connector "agent0-connector"

log "waiting for the synthetics-worker to be created"
set -x
kubectl wait \
  --for=create \
  deployment "${helm_release_name}-synthetics-worker-${synthetics_worker_location_id}" \
  --namespace "$operator_namespace" \
  --timeout=60s
set +x
# The synthetics-worker only becomes ready once it is connected to the Dash0 backend, which never happens with the dummy
# server address used here. A running pod is sufficient, it shows that GKE Autopilot has admitted it. No other workload
# of this check uses the synthetics-worker image, and pulling an image on a GKE Autopilot node has taken almost two
# minutes before, hence the longer timeout.
log "waiting for at least one pod of the synthetics-worker to be running"
deadline=$((SECONDS + 300))
until [[ -n "$(kubectl get pods \
  --namespace "$operator_namespace" \
  --selector app.kubernetes.io/name=dash0-synthetics-worker \
  --field-selector status.phase=Running \
  -o name)" ]]; do
  if (( SECONDS >= deadline )); then
    log "ERROR: no pod of the synthetics-worker was running within 300 seconds"
    exit 1
  fi
  sleep 5
done
log "at least one synthetics-worker pod is running now"
verify_matching_allowlist app.kubernetes.io/name=dash0-synthetics-worker "synthetics-worker"

# Like for the daemonset collector, wait for one ready pod per daemonset instead of using "kubectl rollout status".
for component in ebpf-profiler debuginfo-proxy; do
  log "waiting for the $component daemonset to be created"
  set -x
  kubectl wait \
    --for=create \
    daemonset "${helm_release_name}-${component}" \
    --namespace "$operator_namespace" \
    --timeout=60s
  set +x
  log "waiting for at least one pod of the $component daemonset to become ready"
  deadline=$((SECONDS + 120))
  until [[ "$(kubectl get daemonset "${helm_release_name}-${component}" \
    --namespace "$operator_namespace" -o jsonpath='{.status.numberReady}')" -ge 1 ]]; do
    if (( SECONDS >= deadline )); then
      log "ERROR: no pod of the $component daemonset became ready within 120 seconds"
      exit 1
    fi
    sleep 5
  done
  log "at least one $component pod is ready now"
  verify_matching_allowlist "app.kubernetes.io/component=$component" "$component"
done

# The optional settings make the operator render the optional env vars and volumes of the Signal Control collector and
# the Edge Proxy, so that they are checked against the WorkloadAllowlists as well. This uses create instead of apply, so
# that a leftover resource from an earlier run (e.g. with tail sampling disabled) fails the check instead of being reused.
log "deploying a Signal Control resource to trigger deploying the Signal Control collector and the Edge Proxy"
kubectl create -f - <<EOF
apiVersion: operator.dash0.com/v1alpha1
kind: Dash0SignalControl
metadata:
  name: dash0-signal-control-resource
spec:
  edgeProxy:
    logLevel: debug
    debug: true
    insecure: true
    settingsRefreshInterval: 30s
  sampling:
    reservoir:
      type: disk
  logEnrichment:
    enabled: true
    patternRefreshInterval: 30s
EOF
log "waiting for the Signal Control resource to show up"
retry_command kubectl get dash0signalcontrols.operator.dash0.com/dash0-signal-control-resource
log "waiting for the Signal Control resource to become available"
kubectl wait dash0signalcontrols.operator.dash0.com/dash0-signal-control-resource --for condition=Available --timeout 30s

log "waiting for the Signal Control collector to be created"
set -x
kubectl wait \
  --for=create \
  deployment "${helm_release_name}-signal-control-collector-deployment" \
  --namespace "$operator_namespace" \
  --timeout=60s
set +x
log "waiting for the Signal Control collector rollout to finish"
set -x
kubectl \
  rollout status \
  deployment "${helm_release_name}-signal-control-collector-deployment" \
  --namespace "$operator_namespace" \
  --timeout 120s
set +x
log "the Signal Control collector is ready now"
verify_matching_allowlist app.kubernetes.io/component=signal-control-collector "Signal Control collector"

log "waiting for the Edge Proxy to be created"
set -x
kubectl wait \
  --for=create \
  deployment "${helm_release_name}-edge-proxy" \
  --namespace "$operator_namespace" \
  --timeout=60s
set +x
# With tail sampling enabled, the Edge Proxy only becomes ready once it is connected to the Decision Maker, which never
# happens with the dummy endpoint used here. A running pod is sufficient, it shows that GKE Autopilot has admitted it.
log "waiting for at least one pod of the Edge Proxy to be running"
deadline=$((SECONDS + 120))
until [[ -n "$(kubectl get pods \
  --namespace "$operator_namespace" \
  --selector app.kubernetes.io/component=edge-proxy \
  --field-selector status.phase=Running \
  -o name)" ]]; do
  if (( SECONDS >= deadline )); then
    log "ERROR: no pod of the Edge Proxy was running within 120 seconds"
    exit 1
  fi
  sleep 5
done
log "at least one Edge Proxy pod is running now"
verify_matching_allowlist app.kubernetes.io/component=edge-proxy "Edge Proxy"

# Without tail sampling, the Edge Proxy runs with the alternative settings-only configuration and becomes ready without
# a Decision Maker connection.
log "disabling tail sampling to switch the Edge Proxy to its settings-only configuration"
kubectl patch dash0signalcontrols.operator.dash0.com/dash0-signal-control-resource \
  --type merge \
  --patch '{"spec":{"sampling":{"enabled":false}}}'
log "waiting for the operator to update the Edge Proxy deployment"
deadline=$((SECONDS + 60))
until [[ "$(kubectl get deployment "${helm_release_name}-edge-proxy" \
  --namespace "$operator_namespace" \
  -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="UPSTREAM_TAILSAMPLING_ENABLED")].value}')" == "false" ]]; do
  if (( SECONDS >= deadline )); then
    log "ERROR: the operator did not update the Edge Proxy deployment within 60 seconds"
    exit 1
  fi
  sleep 5
done
log "waiting for the Edge Proxy rollout to finish"
set -x
kubectl \
  rollout status \
  deployment "${helm_release_name}-edge-proxy" \
  --namespace "$operator_namespace" \
  --timeout 120s
set +x
log "the Edge Proxy is ready now"

# The patch also removes the trace reservoir volume from the Signal Control collector. Updating the deployment makes the
# operator add the env var K8S_DEPLOYMENT_UID, which it cannot set when creating the deployment.
log "waiting for the operator to update the Signal Control collector deployment"
deadline=$((SECONDS + 60))
until [[ -z "$(kubectl get deployment "${helm_release_name}-signal-control-collector-deployment" \
  --namespace "$operator_namespace" \
  -o jsonpath='{.spec.template.spec.volumes[?(@.name=="trace-reservoir")].name}')" ]]; do
  if (( SECONDS >= deadline )); then
    log "ERROR: the operator did not update the Signal Control collector deployment within 60 seconds"
    exit 1
  fi
  sleep 5
done
log "waiting for the Signal Control collector rollout to finish"
set -x
kubectl \
  rollout status \
  deployment "${helm_release_name}-signal-control-collector-deployment" \
  --namespace "$operator_namespace" \
  --timeout 120s
set +x
log "the Signal Control collector is ready now"

echo
log "success: all checks have passed"
echo

# Mark the check as successful so that cleanup() does not collect diagnostics.
check_succeeded=true
