#!/usr/bin/env bash

# SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

project_root="$(dirname "${BASH_SOURCE[0]}")"/../..

cd "$project_root"

# This script runs the end-to-end test suite in shards which run in parallel, each against its own kind cluster on the
# same machine. All clusters pull the images from one local registry. It is used by .github/workflows/e2e.yaml.
#
# Usage:
#   test-resources/bin/e2e-shards.sh create-clusters <kind config template>
#     Creates the local registry and one kind cluster per shard. The template is a kind config with the placeholders
#     __HTTP_HOST_PORT__ and __HTTPS_HOST_PORT__ for the host ports of the ingress.
#   test-resources/bin/e2e-shards.sh run
#     Compiles the test suite once, then runs all shards in parallel and waits for them. The images need to be in the
#     local registry already.
#
# When GINKGO_FOCUS is set, there is only one shard, which runs the focus without a label filter.

# The label filters partition the suite: every spec matches exactly one of them, and specs without a shard label run in
# the third shard. The labels are set in test/e2e/e2e_test.go.
shard_label_filters=(
  "e2e-shard-1"
  "!e2e-shard-1 && e2e-shard-2 && !e2e-shard-3"
  "!e2e-shard-1 && (!e2e-shard-2 || e2e-shard-3)"
)
shard_http_host_ports=(8080 8081 8082)
shard_https_host_ports=(4443 4444 4445)

shards_dir="${RUNNER_TEMP:-/tmp}/e2e-shards"
logs_dir="test-resources/e2e/logs"
shard_output_dir="$logs_dir/shard-output"
resource_usage_log="$shard_output_dir/resource-usage.log"
resource_usage_sampler_pid=""

if [[ -n "${GINKGO_FOCUS:-}" ]]; then
  shard_count=1
else
  shard_count="${#shard_label_filters[@]}"
fi

cluster_name() {
  echo "dash0-operator-ci-$1"
}

shard_dir() {
  echo "$shards_dir/shard-$1"
}

create_clusters() {
  local kind_config_template_file="${1:-}"
  if [[ -z "$kind_config_template_file" ]]; then
    echo "error: usage: ${BASH_SOURCE[0]} create-clusters <kind config template>" >&2
    exit 1
  fi
  local kind_config_template
  kind_config_template="$(<"$kind_config_template_file")"

  echo "Creating $shard_count kind cluster(s), one per shard."
  # The clusters are created one after another, whether concurrent kind create cluster calls work has not been tried.
  local shard dir kind_config
  for ((shard = 1; shard <= shard_count; shard++)); do
    dir="$(shard_dir "$shard")"
    mkdir -p "$dir"
    kind_config="${kind_config_template//__HTTP_HOST_PORT__/${shard_http_host_ports[shard - 1]}}"
    kind_config="${kind_config//__HTTPS_HOST_PORT__/${shard_https_host_ports[shard - 1]}}"
    printf '%s\n' "$kind_config" > "$dir/kind-config.yaml"

    echo "Creating the kind cluster $(cluster_name "$shard") for shard $shard."
    KUBECONFIG="$dir/kubeconfig" \
      DASH0_KIND_CLUSTER="$(cluster_name "$shard")" \
      DASH0_KIND_CONFIG="$dir/kind-config.yaml" \
      test-resources/bin/create_cluster_and_registry.sh
    echo "Nodes of the kind cluster $(cluster_name "$shard"):"
    KUBECONFIG="$dir/kubeconfig" kubectl get nodes
  done
}

sample_resource_usage() {
  while true; do
    {
      echo "--- $(date -u '+%H:%M:%S')"
      uptime
      free -m
      df -h -l -x overlay -x tmpfs -x squashfs
      docker stats --no-stream --format 'table {{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}'
    } || true
    sleep 60
  done
}

stop_resource_usage_sampler() {
  if [[ -n "$resource_usage_sampler_pid" ]]; then
    kill "$resource_usage_sampler_pid" 2> /dev/null || true
    resource_usage_sampler_pid=""
  fi
}

prefix_lines() {
  awk -v prefix="$1" '{ print prefix $0; fflush() }'
}

run_shard() {
  local shard="$1"
  local dir
  dir="$(shard_dir "$shard")"
  # The report path is relative to test/e2e, where Ginkgo runs. Ginkgo would join even an absolute path onto that
  # directory for its intermediate report, which leaves an empty directory tree behind.
  local make_variables=(
    "GINKGO_SUITE=e2e.test"
    "GINKGO_JSON_REPORT=../../$shard_output_dir/shard-$shard.json"
  )
  if [[ "$shard_count" -gt 1 ]]; then
    make_variables+=("GINKGO_LABEL_FILTER=${shard_label_filters[shard - 1]}")
  fi
  # The suite switches the current context of the kubeconfig, and runs helm repo add and helm repo update. Hence each
  # shard gets its own kubeconfig and Helm configuration.
  KUBECONFIG="$dir/kubeconfig" \
    E2E_KUBECTX="kind-$(cluster_name "$shard")" \
    INGRESS_PORT="${shard_http_host_ports[shard - 1]}" \
    HELM_CONFIG_HOME="$dir/helm/config" \
    HELM_CACHE_HOME="$dir/helm/cache" \
    E2E_LOGS_DIR="$logs_dir/shard-$shard" \
    make test-e2e "${make_variables[@]}"
}

# Prints one line for a failed shard, with the number of failed specs and the names of the first three.
failure_summary_line() {
  local shard="$1"
  local report="$shard_output_dir/shard-$shard.json"
  if [[ ! -s "$report" ]]; then
    echo "shard $shard failed, no report"
    return
  fi
  jq -r --arg shard "$shard" '
    [
      .[].SpecReports[]
      | select(.State | IN("failed", "panicked", "timedout", "aborted", "interrupted"))
      | ((.ContainerHierarchyTexts // []) + [.LeafNodeText] | map(select(. != "")) | join(" "))
    ] as $failed
    | ($failed | length) as $count
    | if $count == 0 then
        "shard \($shard) failed, the report has no failed specs"
          + ([.[].SpecialSuiteFailureReasons[]?] | if length > 0 then ": " + join("; ") else "" end)
      else
        "shard \($shard) failed, \($count) failed spec(s): \($failed[:3] | join("; "))"
          + (if $count > 3 then "; +\($count - 3) more" else "" end)
      end
  ' "$report" || echo "shard $shard failed, the report cannot be parsed"
}

run_shards() {
  rm -rf "$shard_output_dir"
  mkdir -p "$shard_output_dir"

  echo "Compiling the e2e test suite once for all shards."
  (cd test/e2e && go run github.com/onsi/ginkgo/v2/ginkgo build .)

  echo "Sampling the resource usage every 60 seconds into $resource_usage_log."
  # Redirected as a whole, so that a sleep which outlives the killed sampler does not hold the output of the script open.
  sample_resource_usage >> "$resource_usage_log" 2>&1 &
  resource_usage_sampler_pid=$!
  trap stop_resource_usage_sampler EXIT

  local shard
  local shard_pids=()
  for ((shard = 1; shard <= shard_count; shard++)); do
    if [[ "$shard_count" -gt 1 ]]; then
      echo "Starting shard $shard with the label filter \"${shard_label_filters[shard - 1]}\"."
    else
      echo "Starting a single shard for the focus \"$GINKGO_FOCUS\"."
    fi
    (
      set +e
      run_shard "$shard" 2>&1 | tee "$shard_output_dir/shard-$shard.log" | prefix_lines "[shard-$shard] "
      exit "${PIPESTATUS[0]}"
    ) &
    shard_pids+=("$!")
  done

  local exit_code
  local shard_results=()
  local failed_shards=()
  for ((shard = 1; shard <= shard_count; shard++)); do
    exit_code=0
    wait "${shard_pids[shard - 1]}" || exit_code=$?
    if [[ "$exit_code" -eq 0 ]]; then
      shard_results+=("passed")
    else
      shard_results+=("failed with exit code $exit_code")
      failed_shards+=("$shard")
    fi
  done
  stop_resource_usage_sampler

  echo
  echo "Results of the shards (the full output of each shard is in $shard_output_dir):"
  local ran_specs
  for ((shard = 1; shard <= shard_count; shard++)); do
    ran_specs="$(grep -o -m 1 -E 'Ran [0-9]+ of [0-9]+ Specs in [0-9.]+ seconds' \
      "$shard_output_dir/shard-$shard.log" || echo "no summary of the specs")"
    echo "shard $shard: ${shard_results[shard - 1]}, $ran_specs"
  done

  echo "::group::Resource usage while the shards were running"
  cat "$resource_usage_log" || true
  echo "::endgroup::"

  if [[ "${#failed_shards[@]}" -eq 0 ]]; then
    return
  fi

  local failure_summary=()
  for shard in "${failed_shards[@]}"; do
    failure_summary+=("$(failure_summary_line "$shard")")
  done
  echo
  echo "Failure summary:"
  printf '%s\n' "${failure_summary[@]}"
  if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
    local delimiter="failure_summary_${RANDOM}${RANDOM}"
    {
      echo "failure_summary<<$delimiter"
      printf '%s\n' "${failure_summary[@]}"
      echo "$delimiter"
    } >> "$GITHUB_OUTPUT"
  fi
  exit 1
}

case "${1:-}" in
  create-clusters)
    create_clusters "${2:-}"
    ;;
  run)
    run_shards
    ;;
  *)
    echo "error: usage: ${BASH_SOURCE[0]} create-clusters <kind config template> | run" >&2
    exit 1
    ;;
esac
