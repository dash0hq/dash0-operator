// SPDX-FileCopyrightText: Copyright 2025 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package webhooks

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"

	admissionv1 "k8s.io/api/admission/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	"github.com/dash0hq/dash0-operator/internal/util/pointers"
)

type MonitoringMutatingWebhookHandler struct {
	Client                            client.Client
	operatorNamespace                 string
	telemetryCollectionEnabledViaHelm bool
	instrumentationEnabledViaHelm     bool
}

// NewMonitoringMutatingWebhookHandler creates the mutating webhook handler for monitoring resources, which sets
// defaults for unset fields. If telemetryCollectionEnabledViaHelm is false, instrumentation and telemetry collection
// default to disabled. If instrumentationEnabledViaHelm is false, instrumentWorkloads.mode defaults to none.
func NewMonitoringMutatingWebhookHandler(
	k8sClient client.Client,
	OperatorNamespace string,
	telemetryCollectionEnabledViaHelm bool,
	instrumentationEnabledViaHelm bool,
) *MonitoringMutatingWebhookHandler {
	return &MonitoringMutatingWebhookHandler{
		Client:                            k8sClient,
		operatorNamespace:                 OperatorNamespace,
		telemetryCollectionEnabledViaHelm: telemetryCollectionEnabledViaHelm,
		instrumentationEnabledViaHelm:     instrumentationEnabledViaHelm,
	}
}

func (h *MonitoringMutatingWebhookHandler) SetupWebhookWithManager(mgr ctrl.Manager) error {
	webhook := &admission.Webhook{
		Handler: h,
	}

	handler, err := admission.StandaloneWebhook(webhook, admission.StandaloneOptions{})
	if err != nil {
		return err
	}
	mgr.GetWebhookServer().Register("/monitoring/mutate", handler)

	return nil
}

func (h *MonitoringMutatingWebhookHandler) Handle(ctx context.Context, request admission.Request) admission.Response {
	// Note: The mutating webhook is called before the validating webhook, so we can normalize the resource here and
	// verify that it is valid (after having been normalized) in the validating webhook.
	// Note that default values from // +kubebuilder:default comments from
	// api/operator/v1alpha1/dash0monitoring_types.go have already been applied by the time this webhook
	// is called.
	// See https://kubernetes.io/docs/reference/access-authn-authz/admission-controllers/#admission-control-phases.
	if isReachabilityCheck(request) {
		return admission.Allowed("")
	}
	logger := logd.FromContext(ctx)

	monitoringResource := &dash0v1beta1.Dash0Monitoring{}
	if _, _, err := decoder.Decode(request.Object.Raw, nil, monitoringResource); err != nil {
		logger.Warn("rejecting invalid monitoring resource", "error", err)
		return admission.Errored(http.StatusBadRequest, err)
	}

	availableOperatorConfigurations, errorResponse := loadAvailableOperatorConfigurationResources(ctx, h.Client)
	if errorResponse != nil {
		return *errorResponse
	}
	var operatorConfigurationSpec *dash0v1alpha1.Dash0OperatorConfigurationSpec
	if len(availableOperatorConfigurations) > 0 {
		operatorConfigurationSpec = &availableOperatorConfigurations[0].Spec
	}

	patchRequired, errorResponse :=
		h.normalizeMonitoringResourceSpec(request, operatorConfigurationSpec, &monitoringResource.Spec, logger)

	if errorResponse != nil {
		return *errorResponse
	}

	if !patchRequired {
		return admission.Allowed("no changes")
	}

	marshalled, err := json.Marshal(monitoringResource)
	if err != nil {
		wrappedErr := fmt.Errorf("error when marshalling modfied monitoring resource to JSON: %w", err)
		logger.Error(wrappedErr, "JSON marshalling error")
		return admission.Errored(http.StatusInternalServerError, wrappedErr)
	}

	return admission.PatchResponseFromRaw(request.Object.Raw, marshalled)
}

//nolint:staticcheck
func (h *MonitoringMutatingWebhookHandler) normalizeMonitoringResourceSpec(
	request admission.Request,
	operatorConfigurationSpec *dash0v1alpha1.Dash0OperatorConfigurationSpec,
	monitoringSpec *dash0v1beta1.Dash0MonitoringSpec,
	logger logd.Logger,
) (bool, *admission.Response) {
	patchRequired := h.setTelemetryCollectionRelatedDefaults(request, operatorConfigurationSpec, monitoringSpec)
	patchRequiredForLogCollection := h.overrideLogCollectionDefault(request, monitoringSpec, logger)
	patchRequired = patchRequired || patchRequiredForLogCollection

	// Migrate deprecated export field to exports, or strip it if exports is already set.
	// - If only export is set: migrate export → exports (the common upgrade path).
	// - If both are set on UPDATE and exports matches the stored resource: kubectl's three-way merge carried over the
	//   old exports from the stored resource. The user's real change is in export, so we migrate export → exports.
	// - If both are set and exports differs from the stored resource (or this is a CREATE): the user intentionally
	//   changed exports directly (or is actively migrating). We honor exports and discard export.
	if monitoringSpec.Export != nil {
		if len(monitoringSpec.Exports) == 0 {
			monitoringSpec.Exports = []dash0common.Export{*monitoringSpec.Export}
		} else {
			unchanged, errorResponse := isExportsUnchangedFromOldMonitoringResource(request, monitoringSpec.Exports, logger)
			if errorResponse != nil {
				return false, errorResponse
			}
			if unchanged {
				monitoringSpec.Exports = []dash0common.Export{*monitoringSpec.Export}
			}
		}
		monitoringSpec.Export = nil
		patchRequired = true
	}

	// Normalize spec.transform to the transform processors "advanced" config format.
	transform := monitoringSpec.Transform
	if transform != nil {
		var responseStatus int32
		var err error
		monitoringSpec.NormalizedTransformSpec, responseStatus, err = normalizeTransform(transform, logger)
		if err != nil {
			errorResponse := admission.Errored(responseStatus, err)
			return false, &errorResponse
		}
		patchRequired = true
	} else if monitoringSpec.NormalizedTransformSpec != nil {
		// The normalized spec is derived from spec.transform; a merge-style update that removes spec.transform leaves
		// it behind, so it has to be cleared explicitly.
		monitoringSpec.NormalizedTransformSpec = nil
		patchRequired = true
	}

	return patchRequired, nil
}

func (h *MonitoringMutatingWebhookHandler) setTelemetryCollectionRelatedDefaults(
	request admission.Request,
	operatorConfigurationSpec *dash0v1alpha1.Dash0OperatorConfigurationSpec,
	monitoringSpec *dash0v1beta1.Dash0MonitoringSpec,
) bool {
	patchRequired := false
	telemetryCollectionEnabled := true
	if operatorConfigurationSpec != nil {
		telemetryCollectionEnabled = pointers.ReadBoolPointerWithDefault(operatorConfigurationSpec.TelemetryCollection.Enabled, true)
	}
	if !h.telemetryCollectionEnabledViaHelm {
		// The operator configuration resource might not exist yet, or it might be managed manually without having set
		// telemetryCollection.enabled=false. Telemetry collection cannot be enabled there anyway if it has been
		// disabled via Helm.
		telemetryCollectionEnabled = false
	}

	if monitoringSpec.InstrumentWorkloads.Mode == "" {
		if request.Namespace == h.operatorNamespace || !h.instrumentationEnabledViaHelm {
			monitoringSpec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeNone
		} else if telemetryCollectionEnabled {
			monitoringSpec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeAll
		} else {
			monitoringSpec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeNone
		}
		patchRequired = true
	}
	if monitoringSpec.LogCollection.Enabled == nil {
		if request.Namespace == h.operatorNamespace {
			monitoringSpec.LogCollection.Enabled = new(false)
		} else {
			monitoringSpec.LogCollection.Enabled = new(telemetryCollectionEnabled)
		}
		patchRequired = true
	}
	if monitoringSpec.EventCollection.Enabled == nil {
		monitoringSpec.EventCollection.Enabled = new(telemetryCollectionEnabled)
		patchRequired = true
	}
	if monitoringSpec.PrometheusScraping.Enabled == nil {
		monitoringSpec.PrometheusScraping.Enabled = new(telemetryCollectionEnabled)
		patchRequired = true
	}
	return patchRequired
}

func (h *MonitoringMutatingWebhookHandler) overrideLogCollectionDefault(
	request admission.Request,
	monitoringSpec *dash0v1beta1.Dash0MonitoringSpec,
	logger logd.Logger,
) bool {
	if request.Namespace == h.operatorNamespace &&
		pointers.ReadBoolPointerWithDefault(monitoringSpec.LogCollection.Enabled, true) {
		logger.Info(
			fmt.Sprintf(
				"Automatically disabling log collection in the operator namespace %s. Logs from the operator can be "+
					"collected via self monitoring, see "+
					"https://github.com/dash0hq/dash0-operator/tree/main/helm-chart/dash0-operator#operatorconfigurationresource.spec.selfMonitoring.enabled. "+
					"Collecting them via the file_log receiver is not supported. You can get rid of this log message "+
					"by explicitly disabling log collection for this namespace, see "+
					"https://github.com/dash0hq/dash0-operator/tree/main/helm-chart/dash0-operator#monitoringresource.spec.logCollection.enabled.",
				h.operatorNamespace))
		monitoringSpec.LogCollection.Enabled = new(false)
		return true
	}
	return false
}

// isExportsUnchangedFromOldMonitoringResource checks whether the incoming exports slice matches the previously stored
// exports on an UPDATE operation. This detects when kubectl's three-way merge carried over the old exports field (set
// by a prior webhook migration), so the user's real intent is in the deprecated export field.
// Returns false for CREATE operations or when exports differ. Returns an error response if the OldObject cannot be
// decoded.
func isExportsUnchangedFromOldMonitoringResource(
	request admission.Request,
	incomingExports []dash0common.Export,
	logger logd.Logger,
) (bool, *admission.Response) {
	if request.Operation != admissionv1.Update {
		return false, nil
	}
	if request.OldObject.Raw == nil {
		return false, nil
	}
	oldResource := &dash0v1beta1.Dash0Monitoring{}
	if _, _, err := decoder.Decode(request.OldObject.Raw, nil, oldResource); err != nil {
		msg := "could not decode OldObject for export migration"
		logger.Error(err, msg)
		errResponse := admission.Errored(
			http.StatusBadRequest,
			fmt.Errorf("%s: %w", msg, err),
		)
		return false, &errResponse
	}
	return reflect.DeepEqual(incomingExports, oldResource.Spec.Exports), nil
}

func normalizeTransform(transform *dash0common.Transform, logger logd.Logger) (*dash0common.NormalizedTransformSpec, int32, error) {
	traceTransformGroups, responseStatus, err :=
		normalizeTransformGroupsForOneSignal(transform.Traces, "trace_statements", logger)
	if err != nil {
		logger.Error(err, "error when normalizing transform.trace_statements")
		return nil, responseStatus, err
	}
	metricTransformGroups, responseStatus, err :=
		normalizeTransformGroupsForOneSignal(transform.Metrics, "metric_statements", logger)
	if err != nil {
		logger.Error(err, "error when normalizing transform.metric_statements")
		return nil, responseStatus, err
	}
	logTransformGroups, responseStatus, err :=
		normalizeTransformGroupsForOneSignal(transform.Logs, "log_statements", logger)
	if err != nil {
		logger.Error(err, "error when normalizing transform.log_statements")
		return nil, responseStatus, err
	}
	profileTransformGroups, responseStatus, err :=
		normalizeTransformGroupsForOneSignal(transform.Profiles, "profile_statements", logger)
	if err != nil {
		logger.Error(err, "error when normalizing transform.profile_statements")
		return nil, responseStatus, err
	}

	return &dash0common.NormalizedTransformSpec{
		ErrorMode: transform.ErrorMode,
		Traces:    traceTransformGroups,
		Metrics:   metricTransformGroups,
		Logs:      logTransformGroups,
		Profiles:  profileTransformGroups,
	}, 0, nil
}

func normalizeTransformGroupsForOneSignal(
	signalTransformSpec []json.RawMessage,
	signalTypeKey string,
	logger logd.Logger,
) ([]dash0common.NormalizedTransformGroup, int32, error) {
	var allGroups []dash0common.NormalizedTransformGroup
	for ctxIdx, transformGroup := range signalTransformSpec {
		jsonPayload, err := transformGroup.MarshalJSON()
		if err != nil {
			return nil, http.StatusInternalServerError, fmt.Errorf("extracting the JSON payload for spec.transform.%s[%d] failed: %w", signalTypeKey, ctxIdx, err)
		}

		var groupUnmarshalled any
		if err = json.Unmarshal(jsonPayload, &groupUnmarshalled); err != nil {
			return nil,
				http.StatusBadRequest,
				fmt.Errorf("parsing the JSON payload for spec.transform.%s[%d] failed: %w", signalTypeKey, ctxIdx, err)
		}
		flatStatement, isString := groupUnmarshalled.(string)
		if isString {
			allGroups = append(allGroups, dash0common.NormalizedTransformGroup{
				Statements: []string{flatStatement},
			})
			continue
		}

		groupAsMap, isMap := groupUnmarshalled.(map[string]any)
		if isMap {
			normalizedGroup := dash0common.NormalizedTransformGroup{}
			if contextSpec, hasContext := groupAsMap["context"]; hasContext && contextSpec != nil {
				ctxSpecString := contextSpec.(string)
				normalizedGroup.Context = &ctxSpecString
			}
			if errorModeRaw, hasErrorMode := groupAsMap["error_mode"]; hasErrorMode {
				if errorMode, ok := errorModeRaw.(string); ok {
					em := dash0common.FilterTransformErrorMode(errorMode)
					normalizedGroup.ErrorMode = &em
				} else {
					logger.ErrorAsWarn(
						err,
						fmt.Sprintf(
							"ignoring invalid error mode %v for spec.transform.%s[%d]: ",
							errorModeRaw,
							signalTypeKey,
							ctxIdx,
						))
				}
			}
			if conditionsRaw, hasConditions := groupAsMap["conditions"]; hasConditions {
				if conditionsI, listOk := conditionsRaw.([]any); listOk {
					conditions := make([]string, len(conditionsI))
					for conditionIdx, condition := range conditionsI {
						if conditionS, elemOk := condition.(string); elemOk {
							conditions[conditionIdx] = conditionS
						} else {
							return nil, http.StatusBadRequest, fmt.Errorf(
								"invalid condition %v for spec.transform.%s[%d][%d], not a string: %w",
								condition,
								signalTypeKey,
								ctxIdx,
								conditionIdx,
								err,
							)
						}
					}
					normalizedGroup.Conditions = conditions
				} else {
					return nil, http.StatusBadRequest, fmt.Errorf(
						"invalid conditions %v for spec.transform.%s[%d], not a list: %w",
						conditionsRaw,
						signalTypeKey,
						ctxIdx,
						err,
					)
				}
			}
			if statementsRaw, hasStatements := groupAsMap["statements"]; hasStatements {
				if statementsI, listOk := statementsRaw.([]any); listOk {
					statements := make([]string, len(statementsI))
					for statementIdx, statement := range statementsI {
						if statementS, elemOk := statement.(string); elemOk {
							statements[statementIdx] = statementS
						} else {
							return nil, http.StatusBadRequest, fmt.Errorf(
								"invalid statements %v for spec.transform.%s[%d][%d], not a string: %w",
								statement,
								signalTypeKey,
								ctxIdx,
								statementIdx,
								err,
							)
						}
					}
					normalizedGroup.Statements = statements
				} else {
					return nil, http.StatusBadRequest, fmt.Errorf(
						"invalid statements %v for spec.transform.%s[%d], not a list: %w",
						statementsRaw,
						signalTypeKey,
						ctxIdx,
						err,
					)
				}
			}
			allGroups = append(allGroups, normalizedGroup)
			continue
		}

		return nil, http.StatusBadRequest,
			fmt.Errorf("unsupported spec.transform.%s[%d] format: %s", signalTypeKey, ctxIdx, jsonPayload)
	}
	return allGroups, 0, nil
}

func loadAvailableOperatorConfigurationResources(
	ctx context.Context,
	k8sClient client.Client,
) ([]dash0v1alpha1.Dash0OperatorConfiguration, *admission.Response) {
	operatorConfigurationList := &dash0v1alpha1.Dash0OperatorConfigurationList{}
	if err := k8sClient.List(ctx, operatorConfigurationList, &client.ListOptions{}); err != nil {
		if !apierrors.IsNotFound(err) {
			logd.FromContext(ctx).Error(err, "failed to list operator configuration resources")
			errorResponse := admission.Errored(http.StatusInternalServerError, err)
			return nil, &errorResponse
		}
	}
	var availableOperatorConfigurations []dash0v1alpha1.Dash0OperatorConfiguration
	for _, operatorConfiguration := range operatorConfigurationList.Items {
		if operatorConfiguration.IsAvailable() {
			availableOperatorConfigurations = append(availableOperatorConfigurations, operatorConfiguration)
		}
	}
	return availableOperatorConfigurations, nil
}
