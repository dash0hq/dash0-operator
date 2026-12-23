// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"reflect"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	. "github.com/onsi/ginkgo/v2"
)

type namedCrdSchemaDriftCheck struct {
	name  string
	check crdSchemaDriftCheck
}

const (
	notSupportedByDash0SyntheticCheckYet = "not supported by Dash0SyntheticCheck yet"
	onlyHttpSyntheticChecksReason        = "the custom resource only supports http checks"
	errorAssertionValueReason            = "the custom resource has one value field for all assertion kinds, the " +
		"values of error assertions are restricted by a CEL validation rule"
	valuelessAssertionsReason = "only the tls_certificate_key, tls_key_exchange_group_support and " +
		"tls_version_support assertions have no value, the custom resource does not support them yet"
	movedToConfigReason        = "assembled into spec.config by prepareNotificationChannelApiPayload"
	sloMetricSourceSpecReason  = "an untyped map in the API client, see slo_definition_roundtrip_test.go"
	sloNotSupportedByApiReason = "accepted for OpenSLO compatibility, but ignored or rejected by the Dash0 API"
	sloInlineIndicatorReason   = "the custom resource only supports an inline indicator, the only kind of " +
		"indicator the API client documents as supported"
	sloPrometheusOnlyReason = "the API client documents Prometheus as the only supported metric source"
	sloTimeWindowReason     = "the API client documents a rolling 28d (4w) window as the only supported time window"
	sloTimeSliceReason      = "the API client documents 1m as the only supported time slice size"
)

var namedCrdSchemaDriftChecks = []namedCrdSchemaDriftCheck{
	{"Dash0View", crdSchemaDriftCheck{
		crdFile:    "operator.dash0.com_dash0views.yaml",
		version:    "v1alpha1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.ViewSpec](),
		allowedDifferences: map[string]string{
			"only in CRD: display.folder": "ignored by the Dash0 API, folders are set via the dash0.com/folder-path " +
				"annotation",
			"only in client: serviceName": "legacy field of the profiling page, profiles views use a service.name " +
				"criterion in filter instead",
		},
	}},
	{"Dash0SyntheticCheck", crdSchemaDriftCheck{
		crdFile:    "operator.dash0.com_dash0syntheticchecks.yaml",
		version:    "v1alpha1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.SyntheticCheckSpec](),
		allowedDifferences: map[string]string{
			"only in client: annotations":                              notSupportedByDash0SyntheticCheckYet,
			"only in client: notifications.onlyCriticalChannels":       notSupportedByDash0SyntheticCheckYet,
			"only in client: permissions":                              notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.request.bearerAuthentication": notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.request.clientCertificate":    notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.request.oauth2Authentication": notSupportedByDash0SyntheticCheckYet,
			"required only in CRD: display": "stricter in the custom resource, every synthetic check managed by the " +
				"operator has a name",
			"enum only in some union variants: plugin.spec.assertions.criticalAssertions.spec.value": errorAssertionValueReason,
			"enum only in some union variants: plugin.spec.assertions.degradedAssertions.spec.value": errorAssertionValueReason,
			"enum value only in client: plugin.kind = browser":                                       onlyHttpSyntheticChecksReason,
			"only in client: plugin.spec.env":                                                        onlyHttpSyntheticChecksReason,
			"only in client: plugin.spec.script":                                                     onlyHttpSyntheticChecksReason,
			"required only in CRD: plugin.spec.assertions":                                           onlyHttpSyntheticChecksReason,
			"required only in CRD: plugin.spec.request":                                              onlyHttpSyntheticChecksReason,

			"enum value only in client: plugin.spec.assertions.criticalAssertions.kind = tls_certificate_issuer":         notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.criticalAssertions.kind = tls_certificate_key":            notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.criticalAssertions.kind = tls_cipher_suite":               notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.criticalAssertions.kind = tls_key_exchange_group":         notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.criticalAssertions.kind = tls_key_exchange_group_support": notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.criticalAssertions.kind = tls_version":                    notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.criticalAssertions.kind = tls_version_support":            notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.degradedAssertions.kind = tls_certificate_issuer":         notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.degradedAssertions.kind = tls_certificate_key":            notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.degradedAssertions.kind = tls_cipher_suite":               notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.degradedAssertions.kind = tls_key_exchange_group":         notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.degradedAssertions.kind = tls_key_exchange_group_support": notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.degradedAssertions.kind = tls_version":                    notSupportedByDash0SyntheticCheckYet,
			"enum value only in client: plugin.spec.assertions.degradedAssertions.kind = tls_version_support":            notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.assertions.criticalAssertions.spec.algorithm":                                   notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.assertions.criticalAssertions.spec.bits":                                        notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.assertions.criticalAssertions.spec.expect":                                      notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.assertions.criticalAssertions.spec.groups":                                      notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.assertions.criticalAssertions.spec.versions":                                    notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.assertions.degradedAssertions.spec.algorithm":                                   notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.assertions.degradedAssertions.spec.bits":                                        notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.assertions.degradedAssertions.spec.expect":                                      notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.assertions.degradedAssertions.spec.groups":                                      notSupportedByDash0SyntheticCheckYet,
			"only in client: plugin.spec.assertions.degradedAssertions.spec.versions":                                    notSupportedByDash0SyntheticCheckYet,
			"required only in CRD: plugin.spec.assertions.criticalAssertions.spec.value":                                 valuelessAssertionsReason,
			"required only in CRD: plugin.spec.assertions.degradedAssertions.spec.value":                                 valuelessAssertionsReason,
		},
	}},
	{"Dash0NotificationChannel", crdSchemaDriftCheck{
		crdFile:    "operator.dash0.com_dash0notificationchannels.yaml",
		version:    "v1beta1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.NotificationChannelSpec](),
		allowedDifferences: map[string]string{
			"only in CRD: display":                 "moved to metadata.name by prepareNotificationChannelApiPayload",
			"only in CRD: slackConfig":             movedToConfigReason,
			"only in CRD: slackBotConfig":          movedToConfigReason,
			"only in CRD: emailV2Config":           movedToConfigReason,
			"only in CRD: webhookConfig":           movedToConfigReason,
			"only in CRD: incidentioConfig":        movedToConfigReason,
			"only in CRD: opsgenieConfig":          movedToConfigReason,
			"only in CRD: pagerdutyConfig":         movedToConfigReason,
			"only in CRD: teamsWebhookConfig":      movedToConfigReason,
			"only in CRD: discordWebhookConfig":    movedToConfigReason,
			"only in CRD: googleChatWebhookConfig": movedToConfigReason,
			"only in CRD: ilertConfig":             movedToConfigReason,
			"only in CRD: allQuietConfig":          movedToConfigReason,
			"only in CRD: mattermostWebhookConfig": movedToConfigReason,
			"only in client: config": "assembled from the type-specific *Config field by " +
				"prepareNotificationChannelApiPayload, the config types are compared one by one",
		},
	}},
	notificationChannelConfigCheck("slackConfig", reflect.TypeFor[dash0apiclient.SlackConfig]()),
	notificationChannelConfigCheck("slackBotConfig", reflect.TypeFor[dash0apiclient.SlackBotConfig]()),
	notificationChannelConfigCheck("emailV2Config", reflect.TypeFor[dash0apiclient.EmailV2Config]()),
	notificationChannelConfigCheck("webhookConfig", reflect.TypeFor[dash0apiclient.WebhookConfig]()),
	notificationChannelConfigCheck("incidentioConfig", reflect.TypeFor[dash0apiclient.IncidentIOConfig]()),
	notificationChannelConfigCheck("opsgenieConfig", reflect.TypeFor[dash0apiclient.OpsgenieConfig]()),
	notificationChannelConfigCheck("pagerdutyConfig", reflect.TypeFor[dash0apiclient.PagerDutyConfig]()),
	notificationChannelConfigCheck("teamsWebhookConfig", reflect.TypeFor[dash0apiclient.TeamsWebhookConfig]()),
	notificationChannelConfigCheck("discordWebhookConfig", reflect.TypeFor[dash0apiclient.DiscordWebhookConfig]()),
	func() namedCrdSchemaDriftCheck {
		check := notificationChannelConfigCheck("googleChatWebhookConfig",
			reflect.TypeFor[dash0apiclient.GoogleChatWebhookConfig]())
		check.check.allowedDifferences = map[string]string{
			"only in client: threadByAlert": "not supported by Dash0NotificationChannel yet",
		}
		return check
	}(),
	notificationChannelConfigCheck("ilertConfig", reflect.TypeFor[dash0apiclient.IlertConfig]()),
	notificationChannelConfigCheck("allQuietConfig", reflect.TypeFor[dash0apiclient.AllQuietConfig]()),
	notificationChannelConfigCheck("mattermostWebhookConfig",
		reflect.TypeFor[dash0apiclient.MattermostWebhookConfig]()),
	{"Dash0SamplingRule", crdSchemaDriftCheck{
		crdFile:    "operator.dash0.com_dash0samplingrules.yaml",
		version:    "v1alpha1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.SamplingSpec](),
		allowedDifferences: map[string]string{
			"only in client: labels": "not supported by Dash0SamplingRule yet",
			"required only in client: conditions.spec": "the custom resource does not require a spec for error " +
				"conditions, which have no settings; transformToSamplingApiPayload adds an empty spec",
			"type: conditions.spec.rate: string in CRD, number in client": "custom resources avoid floating point " +
				"numbers, the rate is a string with a validation pattern",
		},
	}},
	{"Dash0SpamFilter", crdSchemaDriftCheck{
		crdFile:    "operator.dash0.com_dash0spamfilters.yaml",
		version:    "v1alpha1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.SpamFilterSpec](),
		allowedDifferences: map[string]string{
			"only in client: labels": "not supported by Dash0SpamFilter yet",
		},
	}},
	{"Dash0SignalToMetrics", crdSchemaDriftCheck{
		crdFile:    "operator.dash0.com_dash0signaltometrics.yaml",
		version:    "v1alpha1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.SignalToMetricsSpec](),
		allowedDifferences: map[string]string{
			"only in client: alternativeDatasetId": "not supported by Dash0SignalToMetrics yet",
			"only in client: labels":               "not supported by Dash0SignalToMetrics yet",
			"only in client: targetDatasetMode":    "not supported by Dash0SignalToMetrics yet",
		},
	}},
	{"Dash0TimeSeriesAggregation", crdSchemaDriftCheck{
		crdFile:    "operator.dash0.com_dash0timeseriesaggregations.yaml",
		version:    "v1alpha1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.TimeSeriesAggregationSpec](),
		allowedDifferences: map[string]string{
			"only in client: labels": "not supported by Dash0TimeSeriesAggregation yet",
		},
	}},
	{"Dash0TelemetryTransformationRule", crdSchemaDriftCheck{
		crdFile:    "operator.dash0.com_dash0telemetrytransformationrules.yaml",
		version:    "v1alpha1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.TelemetryTransformationRuleSpec](),
		allowedDifferences: map[string]string{
			"only in client: labels": "not supported by Dash0TelemetryTransformationRule yet",
		},
	}},
	{"Dash0Dataset", crdSchemaDriftCheck{
		crdFile:    "dash0.com_dash0datasets.yaml",
		version:    "v1alpha1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.DatasetSpec](),
		allowedDifferences: map[string]string{
			"only in CRD: display": "sent as metadata.name, like spec.display.name of Dash0Team",
			"required only in CRD: slug": "stricter in the custom resource, the slug identifies the dataset and " +
				"cannot change",
			"enum only in CRD: permissions.role": "stricter in the custom resource, basic_member is the only role the " +
				"Dash0 API accepts in a dataset grant",
			"only in client: processing.tracesSamplingFloor": "not supported by Dash0Dataset yet",
			"only in client: retention.sessionReplays":       "not supported by Dash0Dataset yet",
		},
	}},
	{"Dash0GenerativeAiEvaluation", crdSchemaDriftCheck{
		crdFile:    "dash0.com_dash0generativeaievaluations.yaml",
		version:    "v1alpha1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.GenerativeAiEvaluationSpec](),
	}},
	{"Dash0Team", crdSchemaDriftCheck{
		crdFile:    "dash0.com_dash0teams.yaml",
		version:    "v1alpha1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.TeamSpec](),
	}},
	{"SLO", crdSchemaDriftCheck{
		crdFile:    "openslo.com_slos.yaml",
		version:    "v1",
		schemaPath: "spec",
		clientType: reflect.TypeFor[dash0apiclient.SloSpec](),
		allowedDifferences: map[string]string{
			"only in CRD: indicator.spec.ratioMetric.good.metricSource.spec.query":          sloMetricSourceSpecReason,
			"only in CRD: indicator.spec.ratioMetric.bad.metricSource.spec.query":           sloMetricSourceSpecReason,
			"only in CRD: indicator.spec.ratioMetric.total.metricSource.spec.query":         sloMetricSourceSpecReason,
			"only in CRD: indicator.spec.ratioMetric.raw.metricSource.spec.query":           sloMetricSourceSpecReason,
			"only in CRD: indicator.spec.thresholdMetric.metricSource.spec.query":           sloMetricSourceSpecReason,
			"only in client: alertPolicies":                                                 sloNotSupportedByApiReason,
			"only in client: indicatorRef":                                                  sloNotSupportedByApiReason,
			"only in client: indicator.spec.ratioMetric.good.metricSource.metricSourceRef":  sloNotSupportedByApiReason,
			"only in client: indicator.spec.ratioMetric.bad.metricSource.metricSourceRef":   sloNotSupportedByApiReason,
			"only in client: indicator.spec.ratioMetric.total.metricSource.metricSourceRef": sloNotSupportedByApiReason,
			"only in client: indicator.spec.ratioMetric.raw.metricSource.metricSourceRef":   sloNotSupportedByApiReason,
			"only in client: indicator.spec.thresholdMetric.metricSource.metricSourceRef":   sloNotSupportedByApiReason,
			"only in client: objectives.compositeWeight":                                    sloNotSupportedByApiReason,
			"only in client: objectives.indicator":                                          sloNotSupportedByApiReason,
			"only in client: objectives.indicatorRef":                                       sloNotSupportedByApiReason,
			"only in client: timeWindow.calendar":                                           sloNotSupportedByApiReason,
			"enum value only in client: budgetingMethod = RatioTimeslices":                  sloNotSupportedByApiReason,
			"required only in CRD: indicator":                                               sloInlineIndicatorReason,
			"enum only in CRD: indicator.spec.ratioMetric.good.metricSource.type":           sloPrometheusOnlyReason,
			"enum only in CRD: indicator.spec.ratioMetric.bad.metricSource.type":            sloPrometheusOnlyReason,
			"enum only in CRD: indicator.spec.ratioMetric.total.metricSource.type":          sloPrometheusOnlyReason,
			"enum only in CRD: indicator.spec.ratioMetric.raw.metricSource.type":            sloPrometheusOnlyReason,
			"enum only in CRD: indicator.spec.thresholdMetric.metricSource.type":            sloPrometheusOnlyReason,
			"required only in CRD: indicator.spec.ratioMetric.good.metricSource.type":       sloPrometheusOnlyReason,
			"required only in CRD: indicator.spec.ratioMetric.bad.metricSource.type":        sloPrometheusOnlyReason,
			"required only in CRD: indicator.spec.ratioMetric.total.metricSource.type":      sloPrometheusOnlyReason,
			"required only in CRD: indicator.spec.ratioMetric.raw.metricSource.type":        sloPrometheusOnlyReason,
			"required only in CRD: indicator.spec.thresholdMetric.metricSource.type":        sloPrometheusOnlyReason,
			"enum only in CRD: timeWindow.duration":                                         sloTimeWindowReason,
			"enum only in CRD: timeWindow.isRolling":                                        sloTimeWindowReason,
			"required only in CRD: timeWindow.isRolling":                                    sloTimeWindowReason,
			"enum only in CRD: objectives.timeSliceWindow":                                  sloTimeSliceReason,
		},
	}},
}

func notificationChannelConfigCheck(field string, clientType reflect.Type) namedCrdSchemaDriftCheck {
	return namedCrdSchemaDriftCheck{"Dash0NotificationChannel " + field, crdSchemaDriftCheck{
		crdFile:    "operator.dash0.com_dash0notificationchannels.yaml",
		version:    "v1beta1",
		schemaPath: "spec." + field,
		clientType: clientType,
	}}
}

var crdSchemaDriftChecks = func() []crdSchemaDriftCheck {
	checks := make([]crdSchemaDriftCheck, 0, len(namedCrdSchemaDriftChecks))
	for _, named := range namedCrdSchemaDriftChecks {
		checks = append(checks, named.check)
	}
	return checks
}()

func crdSchemaDriftCheckEntries() []TableEntry {
	entries := make([]TableEntry, 0, len(namedCrdSchemaDriftChecks))
	for _, named := range namedCrdSchemaDriftChecks {
		entries = append(entries, Entry(named.name, named.check))
	}
	return entries
}

// unsupportedApiClientUnionVariants lists the variants of Dash0 API client unions that the custom resources
// deliberately do not support, with the reason.
var unsupportedApiClientUnionVariants = map[reflect.Type]string{
	reflect.TypeFor[dash0apiclient.EmailConfig](): "deprecated in the Dash0 API, superseded by EmailV2Config",
}

// clientUnionVariantsRepresentedAsString lists the variants of Dash0 API client unions that the custom resources
// represent by the string variant of the same union, with the reason. The drift check only compares the other variants
// of such a union.
var clientUnionVariantsRepresentedAsString = map[reflect.Type]string{
	reflect.TypeFor[dash0apiclient.AnyValue](): "the custom resources represent attribute values as strings, the " +
		"API client accepts an AnyValue object as well",
}
