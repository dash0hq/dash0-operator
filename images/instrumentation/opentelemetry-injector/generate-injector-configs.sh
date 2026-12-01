#!/bin/sh

# SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Writes one injector configuration file per combination of runtimes that are disabled cluster-wide via the
# operator.instrumentation.enable*AutoInstrumentation Helm values. The file with all runtimes enabled is injector.conf,
# every other file is named injector-without-<disabled runtimes>.conf, with the disabled runtimes in alphabetical order,
# separated by dashes. The operator derives the same name in otelInjectorConfigFileFor
# (internal/workloads/workload_modifier.go).

set -eu

if [ "$#" -ne 2 ]; then
  >&2 echo "usage: $0 <base configuration file> <output directory>"
  exit 1
fi

base_config_file=$1
output_directory=$2

runtimes="dotnet jvm nodejs python ruby"
number_of_runtimes=$(echo "$runtimes" | wc -w)
number_of_combinations=$((1 << number_of_runtimes))

mkdir -p "$output_directory"

combination=0
while [ "$combination" -lt "$number_of_combinations" ]; do
  disabled_runtimes=""
  bit=1
  for runtime in $runtimes; do
    if [ $((combination & bit)) -ne 0 ]; then
      disabled_runtimes="${disabled_runtimes:+${disabled_runtimes},}${runtime}"
    fi
    bit=$((bit << 1))
  done

  if [ -z "$disabled_runtimes" ]; then
    cp "$base_config_file" "${output_directory}/injector.conf"
  else
    config_file="${output_directory}/injector-without-$(echo "$disabled_runtimes" | tr ',' '-').conf"
    {
      cat "$base_config_file"
      echo "auto_instrumentation_disabled=${disabled_runtimes}"
    } > "$config_file"
  fi

  combination=$((combination + 1))
done
