// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"fmt"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util/pointers"
)

// TelemetryRelatedMonitoringSetting is a setting of a monitoring resource spec (or of the monitoring template in the
// operator configuration resource) that conflicts with telemetry collection being disabled.
type TelemetryRelatedMonitoringSetting struct {
	// Setting describes the conflicting value, e.g. "logCollection.enabled=true".
	Setting string
	// ResolutionFormat describes how to resolve the conflict; its single %s verb is the object holding the spec, e.g.
	// "the monitoring resource".
	ResolutionFormat string
	// IsSet reports whether the given spec has the conflicting value.
	IsSet func(*dash0v1beta1.Dash0MonitoringSpec) bool
}

// TelemetryRelatedMonitoringSettings lists the monitoring settings that conflict with telemetry collection being
// disabled. Unspecified values count as conflicting (except for Kubernetes object collection), since the mutating
// webhooks fill them in before validation. spec is only used to render the current instrumentWorkloads.mode into the
// description of that setting.
func TelemetryRelatedMonitoringSettings(spec *dash0v1beta1.Dash0MonitoringSpec) []TelemetryRelatedMonitoringSetting {
	return []TelemetryRelatedMonitoringSetting{
		{
			Setting:          fmt.Sprintf("instrumentWorkloads.mode=%s", spec.InstrumentWorkloads.Mode),
			ResolutionFormat: "set instrumentWorkloads.mode=none in %s (or leave it unspecified)",
			IsSet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return s.InstrumentWorkloads.Mode != dash0common.InstrumentWorkloadsModeNone
			},
		},
		{
			Setting:          "logCollection.enabled=true",
			ResolutionFormat: "set logCollection.enabled=false in %s (or leave it unspecified)",
			IsSet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return pointers.ReadBoolPointerWithDefault(s.LogCollection.Enabled, true)
			},
		},
		{
			Setting:          "eventCollection.enabled=true",
			ResolutionFormat: "set eventCollection.enabled=false in %s (or leave it unspecified)",
			IsSet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return pointers.ReadBoolPointerWithDefault(s.EventCollection.Enabled, true)
			},
		},
		{
			Setting:          "kubernetesObjectCollection.enabled=true",
			ResolutionFormat: "set kubernetesObjectCollection.enabled=false in %s (or leave it unspecified)",
			IsSet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				// Kubernetes object collection is opt-in, so unlike the other settings an unspecified value never
				// conflicts; the mutating webhooks do not derive it from telemetryCollection.enabled either.
				return pointers.ReadBoolPointerWithDefault(s.KubernetesObjectCollection.Enabled, false)
			},
		},
		{
			Setting:          "prometheusScraping.enabled=true",
			ResolutionFormat: "set prometheusScraping.enabled=false in %s (or leave it unspecified)",
			IsSet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return pointers.ReadBoolPointerWithDefault(s.PrometheusScraping.Enabled, true)
			},
		},
		{
			Setting:          "filter",
			ResolutionFormat: "remove the filter setting in %s",
			IsSet:            func(s *dash0v1beta1.Dash0MonitoringSpec) bool { return s.Filter != nil },
		},
		{
			Setting:          "transform",
			ResolutionFormat: "remove the transform setting in %s",
			IsSet:            func(s *dash0v1beta1.Dash0MonitoringSpec) bool { return s.Transform != nil },
		},
	}
}

// DisableTelemetryRelatedMonitoringSettings turns off every setting listed by TelemetryRelatedMonitoringSettings in the
// given spec, explicitly, so that the spec passes the monitoring validation webhook while telemetry collection is
// disabled.
func DisableTelemetryRelatedMonitoringSettings(spec *dash0v1beta1.Dash0MonitoringSpec) {
	spec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeNone
	spec.LogCollection.Enabled = new(false)
	spec.EventCollection.Enabled = new(false)
	spec.KubernetesObjectCollection.Enabled = new(false)
	spec.PrometheusScraping.Enabled = new(false)
	spec.Filter = nil
	spec.Transform = nil
	spec.NormalizedTransformSpec = nil
}
