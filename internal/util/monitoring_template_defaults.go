// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
)

// ApplyMonitoringTemplateDefaults fills in the unset fields of the given monitoring template spec. The defaults depend
// on whether telemetry collection and workload instrumentation are currently enabled: instrumentWorkloads.mode
// defaults to created-and-updated if both are enabled and to none otherwise, log collection, event collection and
// Prometheus scraping default to telemetryCollectionEnabled. Fields that are set are not changed.
//
// Defaults that depend on runtime state (like the state of telemetry collection) are applied here, when the template is
// applied, and must not be stored in the template; static defaults (like synchronizePersesDashboards and
// synchronizePrometheusRules) stay in the CRD schema. instrumentWorkloads.labelSelector is set here as well, because its
// schema default only applies when instrumentWorkloads is present in the stored template.
func ApplyMonitoringTemplateDefaults(
	spec *dash0v1beta1.Dash0MonitoringSpec,
	telemetryCollectionEnabled bool,
	instrumentationEnabled bool,
) {
	if spec.InstrumentWorkloads.Mode == "" {
		if telemetryCollectionEnabled && instrumentationEnabled {
			spec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeCreatedAndUpdated
		} else {
			spec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeNone
		}
	}
	if spec.InstrumentWorkloads.LabelSelector == "" {
		spec.InstrumentWorkloads.LabelSelector = dash0common.DefaultAutoInstrumentationLabelSelector
	}
	if spec.LogCollection.Enabled == nil {
		spec.LogCollection.Enabled = new(telemetryCollectionEnabled)
	}
	if spec.EventCollection.Enabled == nil {
		spec.EventCollection.Enabled = new(telemetryCollectionEnabled)
	}
	if spec.PrometheusScraping.Enabled == nil {
		spec.PrometheusScraping.Enabled = new(telemetryCollectionEnabled)
	}
}
