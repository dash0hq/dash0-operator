#!/usr/bin/env bash

# SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

project_root="$(dirname "${BASH_SOURCE[0]}")"/../..
scripts_lib="test-resources/bin/lib"

cd "$project_root"

# shellcheck source=./lib/constants
source "$scripts_lib/constants"

operator_namespace="${OPERATOR_NAMESPACE:-$default_operator_ns}"
target_namespace="${1:-$default_target_ns}"
delete_namespaces=${2:-true}

# shellcheck source=./lib/util
source "$scripts_lib/util"

load_env_file
verify_kubectx

# uninstall test applications
helm uninstall --namespace "$target_namespace" test-app-nodejs --ignore-not-found || true
helm uninstall --namespace test-namespace-2 test-app-nodejs-2 --ignore-not-found || true
helm uninstall --namespace test-namespace-3 test-app-nodejs-3 --ignore-not-found || true

helm uninstall --namespace "$target_namespace" test-app-jvm --ignore-not-found || true
helm uninstall --namespace test-namespace-2 test-app-jvm-ns2 --ignore-not-found || true
helm uninstall --namespace test-namespace-3 test-app-jvm-ns3 --ignore-not-found || true

helm uninstall --namespace "$target_namespace" test-app-dotnet --ignore-not-found || true
helm uninstall --namespace test-namespace-2 test-app-dotnet-ns2 --ignore-not-found || true
helm uninstall --namespace test-namespace-3 test-app-dotnet-ns3 --ignore-not-found || true

helm uninstall --namespace "$target_namespace" test-app-python --ignore-not-found || true
helm uninstall --namespace test-namespace-2 test-app-python-ns2 --ignore-not-found || true
helm uninstall --namespace test-namespace-3 test-app-python-ns3 --ignore-not-found || true
helm uninstall --namespace "$target_namespace" test-app-ruby --ignore-not-found || true
helm uninstall --namespace test-namespace-2 test-app-ruby-ns2 --ignore-not-found || true
helm uninstall --namespace test-namespace-3 test-app-ruby-ns3 --ignore-not-found || true

wait_for_third_party_resource_deletion="false"
if kubectl delete -n "$target_namespace" -f test-resources/customresources/dash0syntheticcheck/dash0syntheticcheck.yaml; then
  wait_for_third_party_resource_deletion="true"
fi
if kubectl delete -n "$target_namespace" -f test-resources/customresources/dash0slo/dash0slo.yaml; then
  wait_for_third_party_resource_deletion="true"
fi
if kubectl delete -n "$target_namespace" -f test-resources/customresources/dash0view/; then
  wait_for_third_party_resource_deletion="true"
fi
if kubectl delete -n "$target_namespace" -f test-resources/customresources/dash0spamfilter/dash0spamfilter.yaml; then
  wait_for_third_party_resource_deletion="true"
fi
if kubectl delete -n "$target_namespace" -f test-resources/customresources/dash0telemetrytransformationrule/dash0telemetrytransformationrule.yaml; then
  wait_for_third_party_resource_deletion="true"
fi
if kubectl delete -n "$target_namespace" -f test-resources/customresources/dash0timeseriesaggregation/dash0timeseriesaggregation.yaml; then
  wait_for_third_party_resource_deletion="true"
fi
if kubectl delete -n "$target_namespace" -f test-resources/customresources/persesdashboard/v1alpha2/persesdashboard.yaml; then
  wait_for_third_party_resource_deletion="true"
fi
if kubectl delete -n "$target_namespace" -f test-resources/customresources/prometheusrule/prometheusrule.yaml; then
  wait_for_third_party_resource_deletion="true"
fi
for notification_channel_file in test-resources/customresources/dash0notificationchannel/*.yaml; do
  if kubectl delete -n "$target_namespace" -f "$notification_channel_file"; then
    wait_for_third_party_resource_deletion="true"
  fi
done
for team_file in test-resources/customresources/dash0team/*.yaml; do
  if kubectl delete -n "$target_namespace" -f "$team_file"; then
    wait_for_third_party_resource_deletion="true"
  fi
done
for dataset_file in test-resources/customresources/dash0dataset/*.yaml; do
  if kubectl delete -n "$target_namespace" -f "$dataset_file"; then
    wait_for_third_party_resource_deletion="true"
  fi
done
for signal_to_metrics_file in test-resources/customresources/dash0signaltometrics/*.yaml; do
  if kubectl delete -n "$target_namespace" -f "$signal_to_metrics_file"; then
    wait_for_third_party_resource_deletion="true"
  fi
done


if [[ "$wait_for_third_party_resource_deletion" = "true" ]]; then
  echo "Waiting for third party resource deletion to be synchronized to the Dash0 API."
  sleep 2
fi

helm uninstall --namespace "$operator_namespace" prometheus-crds --ignore-not-found || true

kubectl delete -n "$target_namespace" -f test-resources/customresources/dash0monitoring/dash0monitoring.yaml --wait=false || true
kubectl delete -n test-namespace-1 -f test-resources/customresources/dash0monitoring/dash0monitoring.yaml --wait=false || true
kubectl delete -n test-namespace-2 -f test-resources/customresources/dash0monitoring/dash0monitoring.yaml --wait=false || true
kubectl delete -n test-namespace-3 -f test-resources/customresources/dash0monitoring/dash0monitoring.yaml --wait=false || true
kubectl delete -n test-namespace-4 -f test-resources/customresources/dash0monitoring/dash0monitoring.yaml --wait=false || true
kubectl delete -n test-namespace-5 -f test-resources/customresources/dash0monitoring/dash0monitoring.yaml --wait=false || true
kubectl delete -n test-namespace-6 -f test-resources/customresources/dash0monitoring/dash0monitoring.yaml --wait=false || true
sleep 1
# If the cluster is in a bad state because an operator image has been deployed that terminates abruptly, the monitoring
# resource's finalizer will block the deletion of the monitoring resource, and thus also the deletion of the
# test-namespace. Also, we cannot remove the finalizer from the resource via kubectl patch if either the
# validatingwebhookconfiguration or the mutatingwebhookconfiguration for this resource type is not reachable due to the
# operator image being faulty or because it already has been removed (the edit made via kubectl patch is send to the
# webhooks first, and if the webhook service is not up, the patch never gets executed).
# To get out of this state, we remove the validatingwebhookconfiguration first and then remove the finalizer. All of
# this is only relevant for local development, a fully tested operator image from an official release cannot get into
# this state.
kubectl delete validatingwebhookconfiguration --ignore-not-found dash0-operator-monitoring-validator
kubectl delete mutatingwebhookconfiguration --ignore-not-found dash0-operator-monitoring-mutating
kubectl patch -n "${target_namespace}" -f test-resources/customresources/dash0monitoring/dash0monitoring.yaml -p '{"metadata":{"finalizers":null}}' --type=merge --request-timeout=1s || true
kubectl delete -f test-resources/customresources/dash0operatorconfiguration/dash0operatorconfiguration.token.yaml || true
kubectl delete dash0operatorconfigurations.operator.dash0.com/dash0-operator-configuration-auto-resource || true

if [[ "${target_namespace}" != "default" ]] && [[ "${delete_namespaces}" = "true" ]]; then
  kubectl delete ns "${target_namespace}" --ignore-not-found
fi
if [[ "${delete_namespaces}" = "true" ]]; then
  kubectl delete ns test-namespace-1 --ignore-not-found
  kubectl delete ns test-namespace-2 --ignore-not-found
  kubectl delete ns test-namespace-3 --ignore-not-found
  kubectl delete ns test-namespace-4 --ignore-not-found
  kubectl delete ns test-namespace-5 --ignore-not-found
  kubectl delete ns test-namespace-6 --ignore-not-found
fi

helm uninstall --namespace "$operator_namespace" dash0-operator --timeout 30s || true

# Kyverno (see deploy-kyverno.sh) is removed only after the operator has been uninstalled, so that Kyverno also
# validates the pre-delete hook.
if kubectl get namespace "$kyverno_namespace" > /dev/null 2>&1; then
  test-resources/bin/delete-kyverno.sh || true
fi

kubectl delete secret \
  --namespace "$operator_namespace" \
  dash0-authorization-secret \
  --ignore-not-found

kubectl delete ns "$operator_namespace" --ignore-not-found

helm uninstall --namespace otlp-sink otlp-sink --ignore-not-found || true

kubectl delete --ignore-not-found=true customresourcedefinition dash0monitorings.operator.dash0.com
kubectl delete --ignore-not-found=true customresourcedefinition dash0operatorconfigurations.operator.dash0.com
kubectl delete --ignore-not-found=true customresourcedefinition dash0operatorconfigurations.operator.dash0.com
kubectl delete --ignore-not-found=true customresourcedefinition persesdashboards.perses.dev
kubectl delete --ignore-not-found=true customresourcedefinition prometheusrules.monitoring.coreos.com
kubectl delete --ignore-not-found=true -f test-resources/customresources/priorityclass/priorityclasses.yaml
kubectl delete --ignore-not-found=true -f test-resources/cert-manager/certificate-and-issuer.yaml || true

# The following resources are deleted automatically with helm uninstall, unless for example when the operator manager
# crashes and the helm pre-delete helm hook cannot run, then they might be left behind.
kubectl delete clusterrole                  --ignore-not-found dash0-operator-agent0-connector-cr
kubectl delete clusterrole                  --ignore-not-found dash0-operator-kubectl-connector-cr
kubectl delete clusterrole                  --ignore-not-found dash0-operator-cluster-metrics-collector-cr
kubectl delete clusterrole                  --ignore-not-found dash0-operator-manager-agent0-connector
kubectl delete clusterrole                  --ignore-not-found dash0-operator-manager-kubectl-connector
kubectl delete clusterrole                  --ignore-not-found dash0-operator-manager-agent0-connector-ro
kubectl delete clusterrole                  --ignore-not-found dash0-operator-manager-kubectl-connector-ro
kubectl delete clusterrole                  --ignore-not-found dash0-operator-manager-role
kubectl delete clusterrole                  --ignore-not-found dash0-operator-metrics-reader
kubectl delete clusterrole                  --ignore-not-found dash0-operator-opentelemetry-collector-cr
kubectl delete clusterrole                  --ignore-not-found dash0-operator-proxy-role
kubectl delete clusterrolebinding           --ignore-not-found dash0-operator-agent0-connector-crb
kubectl delete clusterrolebinding           --ignore-not-found dash0-operator-kubectl-connector-crb
kubectl delete clusterrolebinding           --ignore-not-found dash0-operator-cluster-metrics-collector-crb
kubectl delete clusterrolebinding           --ignore-not-found dash0-operator-manager-agent0-connector
kubectl delete clusterrolebinding           --ignore-not-found dash0-operator-manager-kubectl-connector
kubectl delete clusterrolebinding           --ignore-not-found dash0-operator-manager-agent0-connector-ro
kubectl delete clusterrolebinding           --ignore-not-found dash0-operator-manager-kubectl-connector-ro
kubectl delete clusterrolebinding           --ignore-not-found dash0-operator-manager-rolebinding
kubectl delete clusterrolebinding           --ignore-not-found dash0-operator-opentelemetry-collector-crb
kubectl delete clusterrolebinding           --ignore-not-found dash0-operator-proxy-rolebinding
kubectl delete configmap                    --ignore-not-found dash0-operator-signal-control-collector-cm
kubectl delete service                      --ignore-not-found dash0-operator-signal-control-collector-service
kubectl delete poddisruptionbudget          --ignore-not-found dash0-operator-signal-control-collector-pdb
kubectl delete deployment                   --ignore-not-found dash0-operator-signal-control-collector-deployment
kubectl delete mutatingwebhookconfiguration --ignore-not-found dash0-operator-injector
kubectl delete mutatingwebhookconfiguration --ignore-not-found dash0-operator-operator-configuration-mutating
kubectl delete validatingwebhookconfiguration --ignore-not-found dash0-operator-operator-configuration-validator
kubectl delete validatingwebhookconfiguration --ignore-not-found dash0-operator-signal-control-validator
kubectl delete mutatingwebhookconfiguration --ignore-not-found dash0-operator-monitoring-mutating
kubectl delete validatingwebhookconfiguration --ignore-not-found dash0-operator-monitoring-validator

# Clean up the cadvisor ScrapeConfig helper resources (see deploy_cadvisor_scrapeconfig, both the default and the GKE
# Autopilot variant). The ClusterRole/ClusterRoleBinding are cluster-scoped and thus survive namespace deletion, the
# ServiceAccount/Secret survive when cleanup is invoked with delete_namespaces=false.
kubectl delete clusterrole        --ignore-not-found prometheus-cadvisor prometheus-cadvisor-autopilot
kubectl delete clusterrolebinding --ignore-not-found prometheus-cadvisor prometheus-cadvisor-autopilot
kubectl delete -n "$target_namespace" serviceaccount --ignore-not-found prometheus-cadvisor prometheus-cadvisor-autopilot
kubectl delete -n "$target_namespace" secret         --ignore-not-found prometheus-sa-token prometheus-sa-token-autopilot
# test scenario 14 also deploys the ScrapeConfig to test-namespace-2
kubectl delete -n test-namespace-2 serviceaccount --ignore-not-found prometheus-cadvisor prometheus-cadvisor-autopilot
kubectl delete -n test-namespace-2 secret         --ignore-not-found prometheus-sa-token prometheus-sa-token-autopilot
