// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"encoding/json"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("telemetry-related monitoring settings", func() {

	specWithAllTelemetryRelatedSettings := func() dash0v1beta1.Dash0MonitoringSpec {
		return dash0v1beta1.Dash0MonitoringSpec{
			InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
				Mode:          dash0common.InstrumentWorkloadsModeAll,
				LabelSelector: "myapp.com/monitored=true",
			},
			LogCollection:              dash0common.LogCollection{Enabled: new(true)},
			EventCollection:            dash0common.EventCollection{Enabled: new(true)},
			KubernetesObjectCollection: dash0common.KubernetesObjectCollection{Enabled: new(true)},
			PrometheusScraping:         dash0common.PrometheusScraping{Enabled: new(true)},
			Filter: &dash0common.Filter{
				Traces: &dash0common.TraceFilter{SpanFilter: []string{"span filter"}},
			},
			Transform: &dash0common.Transform{
				Traces: []json.RawMessage{[]byte(`"truncate_all(span.attributes, 1024)"`)},
			},
			NormalizedTransformSpec:     &dash0common.NormalizedTransformSpec{},
			SynchronizePersesDashboards: new(false),
		}
	}

	It("should report every setting as set and explicitly set in a spec with all settings that collect telemetry", func() {
		spec := specWithAllTelemetryRelatedSettings()
		for _, setting := range TelemetryRelatedMonitoringSettings(&spec) {
			Expect(setting.IsSet(&spec)).To(BeTrue(), setting.Setting)
			Expect(setting.IsExplicitlySet(&spec)).To(BeTrue(), setting.Setting)
		}
	})

	It("should not report any setting as explicitly set in an empty spec", func() {
		spec := dash0v1beta1.Dash0MonitoringSpec{}
		for _, setting := range TelemetryRelatedMonitoringSettings(&spec) {
			Expect(setting.IsExplicitlySet(&spec)).To(BeFalse(), setting.Setting)
		}
	})

	It("should turn off every setting with DisableTelemetryRelatedMonitoringSettings", func() {
		spec := specWithAllTelemetryRelatedSettings()
		DisableTelemetryRelatedMonitoringSettings(&spec)
		for _, setting := range TelemetryRelatedMonitoringSettings(&spec) {
			Expect(setting.IsSet(&spec)).To(BeFalse(), setting.Setting)
			Expect(setting.IsExplicitlySet(&spec)).To(BeFalse(), setting.Setting)
		}
		Expect(spec.InstrumentWorkloads.Mode).To(Equal(dash0common.InstrumentWorkloadsModeNone))
		Expect(spec.LogCollection.Enabled).To(Equal(new(false)))
		Expect(spec.EventCollection.Enabled).To(Equal(new(false)))
		Expect(spec.KubernetesObjectCollection.Enabled).To(Equal(new(false)))
		Expect(spec.PrometheusScraping.Enabled).To(Equal(new(false)))
		Expect(spec.NormalizedTransformSpec).To(BeNil())
		Expect(spec.InstrumentWorkloads.LabelSelector).To(Equal("myapp.com/monitored=true"))
		Expect(spec.SynchronizePersesDashboards).To(Equal(new(false)))
	})

	It("should remove every setting with ClearTelemetryRelatedMonitoringSettings", func() {
		spec := specWithAllTelemetryRelatedSettings()
		ClearTelemetryRelatedMonitoringSettings(&spec)
		for _, setting := range TelemetryRelatedMonitoringSettings(&spec) {
			Expect(setting.IsExplicitlySet(&spec)).To(BeFalse(), setting.Setting)
		}
		Expect(spec).To(Equal(dash0v1beta1.Dash0MonitoringSpec{
			InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
				LabelSelector: "myapp.com/monitored=true",
			},
			SynchronizePersesDashboards: new(false),
		}))
	})

	It("should keep settings that are explicitly turned off with ClearTelemetryRelatedMonitoringSettings", func() {
		spec := dash0v1beta1.Dash0MonitoringSpec{
			InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
				Mode: dash0common.InstrumentWorkloadsModeNone,
			},
			LogCollection:              dash0common.LogCollection{Enabled: new(false)},
			EventCollection:            dash0common.EventCollection{Enabled: new(false)},
			KubernetesObjectCollection: dash0common.KubernetesObjectCollection{Enabled: new(false)},
			PrometheusScraping:         dash0common.PrometheusScraping{Enabled: new(false)},
		}
		expected := *spec.DeepCopy()
		ClearTelemetryRelatedMonitoringSettings(&spec)
		Expect(spec).To(Equal(expected))
	})
})

var _ = Describe("monitoring template defaults", func() {

	type defaultsTestConfig struct {
		telemetryCollectionEnabled bool
		instrumentationEnabled     bool
		expectedMode               dash0common.InstrumentWorkloadsMode
	}

	DescribeTable("should fill in the unset fields",
		func(testConfig defaultsTestConfig) {
			spec := dash0v1beta1.Dash0MonitoringSpec{}
			ApplyMonitoringTemplateDefaults(
				&spec,
				testConfig.telemetryCollectionEnabled,
				testConfig.instrumentationEnabled,
			)
			Expect(spec).To(Equal(dash0v1beta1.Dash0MonitoringSpec{
				InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
					Mode:          testConfig.expectedMode,
					LabelSelector: "dash0.com/enable!=false",
				},
				LogCollection:      dash0common.LogCollection{Enabled: new(testConfig.telemetryCollectionEnabled)},
				EventCollection:    dash0common.EventCollection{Enabled: new(testConfig.telemetryCollectionEnabled)},
				PrometheusScraping: dash0common.PrometheusScraping{Enabled: new(testConfig.telemetryCollectionEnabled)},
			}))
		},
		Entry("telemetry collection and instrumentation enabled", defaultsTestConfig{
			telemetryCollectionEnabled: true,
			instrumentationEnabled:     true,
			expectedMode:               dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
		}),
		Entry("telemetry collection enabled, instrumentation disabled", defaultsTestConfig{
			telemetryCollectionEnabled: true,
			instrumentationEnabled:     false,
			expectedMode:               dash0common.InstrumentWorkloadsModeNone,
		}),
		Entry("telemetry collection disabled, instrumentation enabled", defaultsTestConfig{
			telemetryCollectionEnabled: false,
			instrumentationEnabled:     true,
			expectedMode:               dash0common.InstrumentWorkloadsModeNone,
		}),
		Entry("telemetry collection and instrumentation disabled", defaultsTestConfig{
			telemetryCollectionEnabled: false,
			instrumentationEnabled:     false,
			expectedMode:               dash0common.InstrumentWorkloadsModeNone,
		}),
	)

	It("should not change fields that are set", func() {
		spec := dash0v1beta1.Dash0MonitoringSpec{
			InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
				Mode:          dash0common.InstrumentWorkloadsModeAll,
				LabelSelector: "myapp.com/monitored=true",
			},
			LogCollection:      dash0common.LogCollection{Enabled: new(false)},
			EventCollection:    dash0common.EventCollection{Enabled: new(true)},
			PrometheusScraping: dash0common.PrometheusScraping{Enabled: new(false)},
		}
		expected := *spec.DeepCopy()
		ApplyMonitoringTemplateDefaults(&spec, false, false)
		Expect(spec).To(Equal(expected))
	})
})
