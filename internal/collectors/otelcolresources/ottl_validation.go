// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	"encoding/json"
	"fmt"

	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/filterprocessor"
	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/transformprocessor"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

// ValidateFilter checks filter conditions by rendering them into the configuration of the collector's filter processor
// and running that processor's own validation.
func ValidateFilter(filter *dash0common.Filter) error {
	return unmarshalAndValidateProcessorConfig(
		filterprocessor.NewFactory().CreateDefaultConfig(),
		renderFilterProcessorConfig(filter),
	)
}

// ValidateTransform checks transform statements by rendering them into the configuration of the collector's transform
// processor and running that processor's own validation.
func ValidateTransform(transform *dash0common.NormalizedTransformSpec) error {
	return unmarshalAndValidateProcessorConfig(
		transformprocessor.NewFactory().CreateDefaultConfig(),
		renderTransformProcessorConfig(transform),
	)
}

// ottlValidationResults holds the results of ValidateFilter and ValidateTransform, keyed by the JSON representation of
// the validated filter or transform.
type ottlValidationResults struct {
	filters    map[string]error
	transforms map[string]error
}

// withoutInvalidFiltersAndTransforms returns copies of the monitoring resources without the filters and transforms that
// fail ValidateFilter or ValidateTransform. The collector configuration scopes the conditions of each namespace by
// string concatenation, so a condition that does not parse on its own, like `true) or (true`, would apply to the
// telemetry of all namespaces. Results from previousResults (which may be nil) are reused, the returned results only
// contain the filters and transforms of the given monitoring resources.
func withoutInvalidFiltersAndTransforms(
	allMonitoringResources []dash0v1beta1.Dash0Monitoring,
	previousResults *ottlValidationResults,
	logger logd.Logger,
) ([]dash0v1beta1.Dash0Monitoring, *ottlValidationResults) {
	// Each validation takes milliseconds, and the collector resources are reconciled whenever any monitoring resource is
	// reconciled. Hence, a filter or transform is only validated when it shows up for the first time. The monitoring
	// resources of automatically monitored namespaces share the filter and transform of the monitoring template.
	if previousResults == nil {
		previousResults = &ottlValidationResults{}
	}
	results := &ottlValidationResults{filters: map[string]error{}, transforms: map[string]error{}}
	validatedMonitoringResources := make([]dash0v1beta1.Dash0Monitoring, 0, len(allMonitoringResources))
	for _, monitoringResource := range allMonitoringResources {
		namespace := monitoringResource.Namespace
		if monitoringResource.Spec.Filter != nil {
			if err := validateOnce(
				previousResults.filters,
				results.filters,
				monitoringResource.Spec.Filter,
				ValidateFilter,
			); err != nil {
				logger.ErrorTelemetryCollectionIssue(err, fmt.Sprintf("The filter of the Dash0 monitoring resource in "+
					"namespace %s is invalid and could not be applied. Telemetry from this namespace will not be "+
					"filtered.", namespace))
				monitoringResource.Spec.Filter = nil
			}
		}
		if monitoringResource.Spec.NormalizedTransformSpec != nil {
			if err := validateOnce(
				previousResults.transforms,
				results.transforms,
				monitoringResource.Spec.NormalizedTransformSpec,
				ValidateTransform,
			); err != nil {
				logger.ErrorTelemetryCollectionIssue(err, fmt.Sprintf("The transform of the Dash0 monitoring resource "+
					"in namespace %s is invalid and could not be applied. Telemetry from this namespace will not be "+
					"transformed.", namespace))
				monitoringResource.Spec.NormalizedTransformSpec = nil
			}
		}
		validatedMonitoringResources = append(validatedMonitoringResources, monitoringResource)
	}
	return validatedMonitoringResources, results
}

// validateOnce returns the result of validate for value and stores it in results. The result for an equal value is
// taken from results or previousResults instead of validating value again.
func validateOnce[T any](
	previousResults map[string]error,
	results map[string]error,
	value *T,
	validate func(*T) error,
) error {
	key, err := json.Marshal(value)
	if err != nil {
		return validate(value)
	}
	result, found := results[string(key)]
	if !found {
		result, found = previousResults[string(key)]
	}
	if !found {
		result = validate(value)
	}
	results[string(key)] = result
	return result
}

// unmarshalAndValidateProcessorConfig populates a processor configuration created by its factory from rawConfig and
// then validates it. Unmarshalling rejects unknown keys and invalid enum values, validation parses the OTTL
// expressions, hence both steps need to pass.
func unmarshalAndValidateProcessorConfig(processorConfig component.Config, rawConfig map[string]any) error {
	if err := confmap.NewFromStringMap(rawConfig).Unmarshal(processorConfig); err != nil {
		return err
	}
	return confmap.Validate(processorConfig)
}

// renderFilterProcessorConfig converts filter settings to the configuration of the collector's filter processor. The
// keys need to match
// https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/processor/filterprocessor/config.go and
// the filter processor sections of daemonset.config.yaml.template and deployment.config.yaml.template.
func renderFilterProcessorConfig(filter *dash0common.Filter) map[string]any {
	rawConfig := map[string]any{}
	if filter.ErrorMode != "" {
		rawConfig["error_mode"] = string(filter.ErrorMode)
	}
	if filter.Traces != nil {
		traces := map[string]any{}
		addConditions(traces, "span", filter.Traces.SpanFilter)
		addConditions(traces, "spanevent", filter.Traces.SpanEventFilter)
		if len(traces) > 0 {
			rawConfig["traces"] = traces
		}
	}
	if filter.Metrics != nil {
		metrics := map[string]any{}
		addConditions(metrics, "metric", filter.Metrics.MetricFilter)
		addConditions(metrics, "datapoint", filter.Metrics.DataPointFilter)
		if len(metrics) > 0 {
			rawConfig["metrics"] = metrics
		}
	}
	if filter.Logs != nil {
		logs := map[string]any{}
		addConditions(logs, "log_record", filter.Logs.EffectiveLogRecordFilter())
		if len(logs) > 0 {
			rawConfig["logs"] = logs
		}
	}
	if filter.Profiles != nil {
		profiles := map[string]any{}
		addConditions(profiles, "profile", filter.Profiles.ProfileFilter)
		if len(profiles) > 0 {
			rawConfig["profiles"] = profiles
		}
	}
	return rawConfig
}

func addConditions(signalConfig map[string]any, key string, conditions []string) {
	if len(conditions) == 0 {
		return
	}
	signalConfig[key] = toAnySlice(conditions)
}

// renderTransformProcessorConfig converts normalized transform settings to the configuration of the collector's
// transform processor. The keys need to match
// https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/processor/transformprocessor/config.go
// and the transform processor sections of daemonset.config.yaml.template and deployment.config.yaml.template.
func renderTransformProcessorConfig(transform *dash0common.NormalizedTransformSpec) map[string]any {
	rawConfig := map[string]any{}
	if transform.ErrorMode != nil {
		rawConfig["error_mode"] = string(*transform.ErrorMode)
	}
	addTransformGroups(rawConfig, "trace_statements", transform.Traces)
	addTransformGroups(rawConfig, "metric_statements", transform.Metrics)
	addTransformGroups(rawConfig, "log_statements", transform.Logs)
	addTransformGroups(rawConfig, "profile_statements", transform.Profiles)
	return rawConfig
}

func addTransformGroups(rawConfig map[string]any, key string, groups []dash0common.NormalizedTransformGroup) {
	if len(groups) == 0 {
		return
	}
	renderedGroups := make([]any, 0, len(groups))
	for _, group := range groups {
		renderedGroup := map[string]any{
			"statements": toAnySlice(group.Statements),
		}
		if group.Context != nil {
			renderedGroup["context"] = *group.Context
		}
		if group.ErrorMode != nil {
			renderedGroup["error_mode"] = string(*group.ErrorMode)
		}
		if len(group.Conditions) > 0 {
			renderedGroup["conditions"] = toAnySlice(group.Conditions)
		}
		renderedGroups = append(renderedGroups, renderedGroup)
	}
	rawConfig[key] = renderedGroups
}

func toAnySlice(values []string) []any {
	converted := make([]any, 0, len(values))
	for _, value := range values {
		converted = append(converted, value)
	}
	return converted
}
