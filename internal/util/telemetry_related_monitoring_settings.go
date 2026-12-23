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
	// IsSet reports whether the given spec has the conflicting value. Unspecified values count as conflicting (except
	// for Kubernetes object collection), since the monitoring mutating webhook fills them in before validation.
	IsSet func(*dash0v1beta1.Dash0MonitoringSpec) bool
	// IsExplicitlySet reports whether the given spec has the conflicting value set explicitly. Unspecified values never
	// count as conflicting, since the defaults of the monitoring template are only applied when the template is applied.
	IsExplicitlySet func(*dash0v1beta1.Dash0MonitoringSpec) bool
	// disable sets the setting to the value that does not conflict with telemetry collection being disabled.
	disable func(*dash0v1beta1.Dash0MonitoringSpec)
	// clear removes the setting from the spec.
	clear func(*dash0v1beta1.Dash0MonitoringSpec)
}

// TelemetryRelatedMonitoringSettings lists the monitoring settings that conflict with telemetry collection being
// disabled. spec is only used to render the current instrumentWorkloads.mode into the description of that setting.
func TelemetryRelatedMonitoringSettings(spec *dash0v1beta1.Dash0MonitoringSpec) []TelemetryRelatedMonitoringSetting {
	return []TelemetryRelatedMonitoringSetting{
		{
			Setting:          fmt.Sprintf("instrumentWorkloads.mode=%s", spec.InstrumentWorkloads.Mode),
			ResolutionFormat: "set instrumentWorkloads.mode=none in %s (or leave it unspecified)",
			IsSet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return s.InstrumentWorkloads.Mode != dash0common.InstrumentWorkloadsModeNone
			},
			IsExplicitlySet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return s.InstrumentWorkloads.Mode != "" && s.InstrumentWorkloads.Mode != dash0common.InstrumentWorkloadsModeNone
			},
			disable: func(s *dash0v1beta1.Dash0MonitoringSpec) {
				s.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeNone
			},
			clear: func(s *dash0v1beta1.Dash0MonitoringSpec) { s.InstrumentWorkloads.Mode = "" },
		},
		{
			Setting:          "logCollection.enabled=true",
			ResolutionFormat: "set logCollection.enabled=false in %s (or leave it unspecified)",
			IsSet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return pointers.ReadBoolPointerWithDefault(s.LogCollection.Enabled, true)
			},
			IsExplicitlySet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return pointers.ReadBoolPointerWithDefault(s.LogCollection.Enabled, false)
			},
			disable: func(s *dash0v1beta1.Dash0MonitoringSpec) { s.LogCollection.Enabled = new(false) },
			clear:   func(s *dash0v1beta1.Dash0MonitoringSpec) { s.LogCollection.Enabled = nil },
		},
		{
			Setting:          "eventCollection.enabled=true",
			ResolutionFormat: "set eventCollection.enabled=false in %s (or leave it unspecified)",
			IsSet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return pointers.ReadBoolPointerWithDefault(s.EventCollection.Enabled, true)
			},
			IsExplicitlySet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return pointers.ReadBoolPointerWithDefault(s.EventCollection.Enabled, false)
			},
			disable: func(s *dash0v1beta1.Dash0MonitoringSpec) { s.EventCollection.Enabled = new(false) },
			clear:   func(s *dash0v1beta1.Dash0MonitoringSpec) { s.EventCollection.Enabled = nil },
		},
		{
			Setting:          "kubernetesObjectCollection.enabled=true",
			ResolutionFormat: "set kubernetesObjectCollection.enabled=false in %s (or leave it unspecified)",
			IsSet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				// Kubernetes object collection is opt-in, so unlike the other settings an unspecified value never
				// conflicts; the mutating webhooks do not derive it from telemetryCollection.enabled either.
				return pointers.ReadBoolPointerWithDefault(s.KubernetesObjectCollection.Enabled, false)
			},
			IsExplicitlySet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return pointers.ReadBoolPointerWithDefault(s.KubernetesObjectCollection.Enabled, false)
			},
			disable: func(s *dash0v1beta1.Dash0MonitoringSpec) { s.KubernetesObjectCollection.Enabled = new(false) },
			clear:   func(s *dash0v1beta1.Dash0MonitoringSpec) { s.KubernetesObjectCollection.Enabled = nil },
		},
		{
			Setting:          "prometheusScraping.enabled=true",
			ResolutionFormat: "set prometheusScraping.enabled=false in %s (or leave it unspecified)",
			IsSet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return pointers.ReadBoolPointerWithDefault(s.PrometheusScraping.Enabled, true)
			},
			IsExplicitlySet: func(s *dash0v1beta1.Dash0MonitoringSpec) bool {
				return pointers.ReadBoolPointerWithDefault(s.PrometheusScraping.Enabled, false)
			},
			disable: func(s *dash0v1beta1.Dash0MonitoringSpec) { s.PrometheusScraping.Enabled = new(false) },
			clear:   func(s *dash0v1beta1.Dash0MonitoringSpec) { s.PrometheusScraping.Enabled = nil },
		},
		{
			Setting:          "filter",
			ResolutionFormat: "remove the filter setting in %s",
			IsSet:            func(s *dash0v1beta1.Dash0MonitoringSpec) bool { return s.Filter != nil },
			IsExplicitlySet:  func(s *dash0v1beta1.Dash0MonitoringSpec) bool { return s.Filter != nil },
			disable:          func(s *dash0v1beta1.Dash0MonitoringSpec) { s.Filter = nil },
			clear:            func(s *dash0v1beta1.Dash0MonitoringSpec) { s.Filter = nil },
		},
		{
			Setting:          "transform",
			ResolutionFormat: "remove the transform setting in %s",
			IsSet:            func(s *dash0v1beta1.Dash0MonitoringSpec) bool { return s.Transform != nil },
			IsExplicitlySet:  func(s *dash0v1beta1.Dash0MonitoringSpec) bool { return s.Transform != nil },
			disable:          removeTransform,
			clear:            removeTransform,
		},
	}
}

func removeTransform(s *dash0v1beta1.Dash0MonitoringSpec) {
	s.Transform = nil
	s.NormalizedTransformSpec = nil
}

// DisableTelemetryRelatedMonitoringSettings turns off every setting listed by TelemetryRelatedMonitoringSettings in the
// given spec, explicitly, so that the spec passes the monitoring validation webhook while telemetry collection is
// disabled.
func DisableTelemetryRelatedMonitoringSettings(spec *dash0v1beta1.Dash0MonitoringSpec) {
	for _, setting := range TelemetryRelatedMonitoringSettings(spec) {
		setting.disable(spec)
	}
}

// ClearTelemetryRelatedMonitoringSettings removes every setting listed by TelemetryRelatedMonitoringSettings that is
// explicitly set to a conflicting value from the given monitoring template spec, so that the template passes the
// operator configuration validation webhook while telemetry collection is disabled. Settings that are explicitly set to
// a non-conflicting value are kept.
func ClearTelemetryRelatedMonitoringSettings(spec *dash0v1beta1.Dash0MonitoringSpec) {
	for _, setting := range TelemetryRelatedMonitoringSettings(spec) {
		if setting.IsExplicitlySet(spec) {
			setting.clear(spec)
		}
	}
}
