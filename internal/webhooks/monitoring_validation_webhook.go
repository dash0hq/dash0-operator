// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package webhooks

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"go.uber.org/multierr"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/collectors/otelcolresources"
	"github.com/dash0hq/dash0-operator/internal/util"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	"github.com/dash0hq/dash0-operator/internal/util/pointers"
)

// ErrorMessageMonitoringDash0ApiAndApiEndpointAreMutuallyExclusive is the message for rejecting a monitoring resource
// that combines dash0Api with the deprecated exports[].dash0.apiEndpoint field.
const ErrorMessageMonitoringDash0ApiAndApiEndpointAreMutuallyExclusive = "The provided Dash0 monitoring resource has " +
	"both the `dash0Api` field and the deprecated `exports[].dash0.apiEndpoint` field set. These fields are mutually " +
	"exclusive. Please use only `dash0Api` and remove `apiEndpoint` from the exports."

// ErrorMessageMonitoringExportsWithoutDefaultExport is the message for rejecting a monitoring resource with exports
// while the operator configuration resource has none.
const ErrorMessageMonitoringExportsWithoutDefaultExport = "The provided Dash0 monitoring resource has an export " +
	"configuration, but the Dash0 operator configuration resource does not have one. The operator only deploys " +
	"OpenTelemetry collectors if the operator configuration resource has an export, so the exports of this monitoring " +
	"resource would have no effect. Please add an export to the operator configuration resource, or remove the " +
	"exports from this monitoring resource."

// WarningMonitoringDeprecatedApiEndpoint is the admission warning for a monitoring resource that uses the deprecated
// exports[].dash0.apiEndpoint field.
const WarningMonitoringDeprecatedApiEndpoint = "spec.exports[].dash0.apiEndpoint is deprecated, use spec.dash0Api " +
	"instead."

// WarningMonitoringExportsWithTelemetryCollectionDisabled is the admission warning for a monitoring resource with
// exports while telemetry collection is disabled.
const WarningMonitoringExportsWithTelemetryCollectionDisabled = "Telemetry collection is disabled, the exports of " +
	"this monitoring resource are not used for sending telemetry. Use spec.dash0Api to configure the Dash0 API " +
	"connection for this namespace."

// WarningMonitoringNonDash0ExportsInSceOnlyMode is the admission warning for a monitoring resource with gRPC or HTTP
// exports while SCE-only mode is active, in which the SignalControl collector only sends telemetry to Dash0 exports.
const WarningMonitoringNonDash0ExportsInSceOnlyMode = "SCE-only mode is active, the gRPC and HTTP exports of this " +
	"monitoring resource are not used for sending telemetry. Only Dash0 exports are used in this mode. Without a Dash0 " +
	"export in this monitoring resource, the telemetry of this namespace is sent to the Dash0 exports of the operator " +
	"configuration resource."

// WarningMonitoringExportsWithoutSignalControlCollectorInSceOnlyMode is the admission warning for a monitoring resource
// with exports while SCE-only mode is active, but the SignalControl collector is not deployed, since there is no
// operator configuration resource with a Dash0 export or no enabled Dash0SignalControl resource.
const WarningMonitoringExportsWithoutSignalControlCollectorInSceOnlyMode = "Telemetry collection is disabled. The " +
	"Dash0 exports of this monitoring resource are only used for sending telemetry once the operator configuration " +
	"resource has a Dash0 export and an enabled Dash0SignalControl resource exists. gRPC and HTTP exports are not " +
	"used. Use spec.dash0Api to configure the Dash0 API connection for this namespace."

const ErrorMessageMonitoringGrpcExportInvalidInsecure = "The provided Dash0 monitoring resource has both insecure and insecureSkipVerify " +
	"explicitly enabled for the GRPC export. This is an invalid combination. " +
	"Please set at most one of these two flags to true."

const ErrorMessageMonitoringGrpcExportInsecureWithTls = "The provided Dash0 monitoring resource has both insecure=true " +
	"and tls settings for the GRPC export. This is an invalid combination. " +
	"Please either remove insecure=true or the tls settings."

// ErrorMessageMonitoringInstrumentationDisabled is the message for rejecting a monitoring resource with
// instrumentWorkloads.mode other than none while workload instrumentation is disabled.
const ErrorMessageMonitoringInstrumentationDisabled = "Rejecting the Dash0 monitoring resource \"%s\" in the " +
	"namespace \"%s\" with instrumentWorkloads.mode=%s, since workload instrumentation is disabled via the Helm " +
	"value %s. Use instrumentWorkloads.mode=none instead."

// ErrorMessageMonitoringInstrumentationDisabledUpdate is the message for rejecting an update of a monitoring resource
// that changes instrumentWorkloads.mode to a value other than none while workload instrumentation is disabled.
const ErrorMessageMonitoringInstrumentationDisabledUpdate = "Rejecting the update of the Dash0 monitoring resource " +
	"\"%s\" in the namespace \"%s\", which changes instrumentWorkloads.mode to %s, since workload instrumentation is " +
	"disabled via the Helm value %s. While workload instrumentation is disabled, instrumentWorkloads.mode can only " +
	"be changed to none."

const ErrorMessageMonitoringExportAndExportsAreMutuallyExclusive = "The provided Dash0 monitoring resource has both the " +
	"deprecated `export` and the `exports` field set. These fields are mutually exclusive. Please use only the " +
	"`exports` field and remove the `export` field."

type MonitoringValidationWebhookHandler struct {
	Client                            client.Client
	operatorNamespace                 string
	telemetryCollectionEnabledViaHelm bool
	instrumentationEnabledViaHelm     bool
	signalControlSceOnlyMode          bool
}

// NewMonitoringValidationWebhookHandler creates the validation webhook handler for monitoring resources. If
// telemetryCollectionEnabledViaHelm is false, monitoring resources that enable instrumentation or telemetry collection
// are rejected. If instrumentationEnabledViaHelm is false, monitoring resources with instrumentWorkloads.mode other
// than none are rejected. If signalControlSceOnlyMode is true, Dash0 exports of monitoring resources get no warning
// while an available operator configuration resource with a Dash0 export and an enabled Dash0SignalControl resource
// exist, since the SignalControl collector uses them, and gRPC and HTTP exports get a warning that they are not used.
func NewMonitoringValidationWebhookHandler(
	k8sClient client.Client,
	operatorNamespace string,
	telemetryCollectionEnabledViaHelm bool,
	instrumentationEnabledViaHelm bool,
	signalControlSceOnlyMode bool,
) *MonitoringValidationWebhookHandler {
	return &MonitoringValidationWebhookHandler{
		Client:                            k8sClient,
		operatorNamespace:                 operatorNamespace,
		telemetryCollectionEnabledViaHelm: telemetryCollectionEnabledViaHelm,
		instrumentationEnabledViaHelm:     instrumentationEnabledViaHelm,
		signalControlSceOnlyMode:          signalControlSceOnlyMode,
	}
}

var (
	// See https://opentelemetry.io/docs/languages/sdk-configuration/general/#otel_propagators.
	validTraceContextPropagators = []string{
		"tracecontext",
		"baggage",
		"b3",
		"b3multi",
		"jaeger",
		"xray",
		"ottrace",
		"none",
	}
)

func (h *MonitoringValidationWebhookHandler) SetupWebhookWithManager(mgr ctrl.Manager) error {
	webhook := &admission.Webhook{
		Handler: h,
	}

	handler, err := admission.StandaloneWebhook(webhook, admission.StandaloneOptions{})
	if err != nil {
		return err
	}
	mgr.GetWebhookServer().Register("/monitoring/validate", handler)

	return nil
}

func (h *MonitoringValidationWebhookHandler) Handle(ctx context.Context, request admission.Request) admission.Response {
	// Note: The mutating webhook is called before the validating webhook, so we can assume the resource has already
	// been normalized by the mutating webhook.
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

	instrumentWorkloadsMode := monitoringResource.Spec.InstrumentWorkloads.Mode
	if request.Operation == admissionv1.Update &&
		!slices.Contains(monitoringResource.Finalizers, dash0common.MonitoringFinalizerId) {
		// Allow requests without the finalizer that leave the spec unchanged, so that removing the finalizer is never
		// blocked by a check that the stored spec does not pass (anymore), for example a monitoring resource without
		// exports after the operator configuration resource has been deleted. All other requests are fully validated.
		specUnchanged, errorResponse :=
			h.specUnchangedByUpdate(request, availableOperatorConfigurations, monitoringResource, logger)
		if errorResponse != nil {
			logger.Warn("rejecting monitoring resource update", "error", errorResponse.Result.Message)
			return *errorResponse
		}
		if specUnchanged {
			return admission.Allowed("")
		}
	}

	if slices.Contains(util.RestrictedNamespaces, request.Namespace) && instrumentWorkloadsMode != dash0common.InstrumentWorkloadsModeNone {
		msg := fmt.Sprintf(
			"Rejecting the deployment of Dash0 monitoring resource \"%s\" to the Kubernetes system namespace "+
				"\"%s\" with instrumentWorkloads.mode=%s, use instrumentWorkloads.mode=none instead.",
			request.Name,
			request.Namespace,
			instrumentWorkloadsMode,
		)
		logger.Warn(msg)
		return admission.Denied(msg)
	}
	if request.Namespace == h.operatorNamespace && instrumentWorkloadsMode != dash0common.InstrumentWorkloadsModeNone {
		msg := fmt.Sprintf(
			"Rejecting the deployment of Dash0 monitoring resource \"%s\" to the Dash0 operator namespace "+
				"\"%s\" with instrumentWorkloads.mode=%s, use instrumentWorkloads.mode=none instead.",
			request.Name,
			request.Namespace,
			instrumentWorkloadsMode,
		)
		logger.Warn(msg)
		return admission.Denied(msg)
	}
	if !h.instrumentationEnabledViaHelm && instrumentWorkloadsMode != dash0common.InstrumentWorkloadsModeNone {
		rejectMode := true
		messageTemplate := ErrorMessageMonitoringInstrumentationDisabled
		if request.Operation == admissionv1.Update {
			// Unrelated settings in a monitoring resource that has a mode other than none (from before workload
			// instrumentation had been disabled) can still be updated, as long as the update keeps the mode as it is.
			modeChanged, errorResponse := instrumentWorkloadsModeChanged(request, monitoringResource)
			if errorResponse != nil {
				return *errorResponse
			}
			rejectMode = modeChanged
			messageTemplate = ErrorMessageMonitoringInstrumentationDisabledUpdate
		}
		if rejectMode {
			msg := fmt.Sprintf(
				messageTemplate,
				request.Name,
				request.Namespace,
				instrumentWorkloadsMode,
				util.InstrumentationDisabledHelmValue(h.telemetryCollectionEnabledViaHelm),
			)
			logger.Warn(msg)
			return admission.Denied(msg)
		}
	}

	admissionResponse, done :=
		h.rejectCustomMonitoringResourceInAutomaticallyMonitoredNamespace(
			ctx,
			request.Operation,
			availableOperatorConfigurations,
			monitoringResource,
			logger,
		)
	if done {
		logger.Info(admissionResponse.Result.Message)
		return admissionResponse
	}
	admissionResponse, done = h.validateExport(request, availableOperatorConfigurations, monitoringResource)
	if done {
		logger.Info(admissionResponse.Result.Message)
		return admissionResponse
	}
	admissionResponse, done = h.validateTelemetryRelatedSettingsIfTelemetryCollectionIsDisabled(
		request,
		availableOperatorConfigurations,
		monitoringResource,
	)
	if done {
		logger.Info(admissionResponse.Result.Message)
		return admissionResponse
	}
	admissionResponse, done = h.validateLabelSelector(monitoringResource)
	if done {
		logger.Info(admissionResponse.Result.Message)
		return admissionResponse
	}
	admissionResponse, done = h.validateTraceContextPropagators(monitoringResource)
	if done {
		logger.Info(admissionResponse.Result.Message)
		return admissionResponse
	}
	admissionResponse, done = h.validateOttl(monitoringResource)
	if done {
		logger.Info(admissionResponse.Result.Message)
		return admissionResponse
	}

	warnings := deprecatedLogRecordsFilterWarnings(monitoringResource.Spec.Filter, "spec.filter")
	warnings = append(warnings, h.exportWarnings(ctx, availableOperatorConfigurations, monitoringResource, logger)...)
	return admission.Allowed("").WithWarnings(warnings...)
}

// specUnchangedByUpdate checks whether an update request leaves the spec of the monitoring resource unchanged. The
// mutating webhook normalizes the spec of the request (except in the namespaces that it excludes on GKE Autopilot),
// hence the spec also counts as unchanged if it equals the normalized stored spec, which differs from the stored spec
// if the resource has been stored before a default existed.
func (h *MonitoringValidationWebhookHandler) specUnchangedByUpdate(
	request admission.Request,
	availableOperatorConfigurations []dash0v1alpha1.Dash0OperatorConfiguration,
	monitoringResource *dash0v1beta1.Dash0Monitoring,
	logger logd.Logger,
) (bool, *admission.Response) {
	oldMonitoringResource, errorResponse := decodeOldMonitoringResource(request)
	if errorResponse != nil {
		return false, errorResponse
	}
	if apiequality.Semantic.DeepEqual(oldMonitoringResource.Spec, monitoringResource.Spec) {
		return true, nil
	}

	var operatorConfigurationSpec *dash0v1alpha1.Dash0OperatorConfigurationSpec
	if len(availableOperatorConfigurations) > 0 {
		operatorConfigurationSpec = &availableOperatorConfigurations[0].Spec
	}
	mutatingWebhookHandler := NewMonitoringMutatingWebhookHandler(
		h.Client,
		h.operatorNamespace,
		h.telemetryCollectionEnabledViaHelm,
		h.instrumentationEnabledViaHelm,
	)
	if _, errorResponse = mutatingWebhookHandler.normalizeMonitoringResourceSpec(
		request,
		operatorConfigurationSpec,
		&oldMonitoringResource.Spec,
		logger,
	); errorResponse != nil {
		// The spec of the request differs from the stored spec, and a stored spec that cannot be normalized cannot be
		// equal to it after normalization either.
		return false, nil
	}
	return apiequality.Semantic.DeepEqual(oldMonitoringResource.Spec, monitoringResource.Spec), nil
}

// instrumentWorkloadsModeChanged checks whether an update request changes the effective instrumentWorkloads.mode.
func instrumentWorkloadsModeChanged(
	request admission.Request,
	monitoringResource *dash0v1beta1.Dash0Monitoring,
) (bool, *admission.Response) {
	oldMonitoringResource, errorResponse := decodeOldMonitoringResource(request)
	if errorResponse != nil {
		return false, errorResponse
	}
	return oldMonitoringResource.ReadInstrumentWorkloadsMode() != monitoringResource.ReadInstrumentWorkloadsMode(), nil
}

// decodeOldMonitoringResource decodes the previous version of the monitoring resource from an update request.
func decodeOldMonitoringResource(request admission.Request) (*dash0v1beta1.Dash0Monitoring, *admission.Response) {
	oldMonitoringResource := &dash0v1beta1.Dash0Monitoring{}
	if _, _, err := decoder.Decode(request.OldObject.Raw, nil, oldMonitoringResource); err != nil {
		response := admission.Errored(
			http.StatusBadRequest,
			fmt.Errorf("cannot decode the previous version of the monitoring resource: %w", err),
		)
		return nil, &response
	}
	return oldMonitoringResource, nil
}

func (h *MonitoringValidationWebhookHandler) rejectCustomMonitoringResourceInAutomaticallyMonitoredNamespace(
	ctx context.Context,
	operation admissionv1.Operation,
	availableOperatorConfigurations []dash0v1alpha1.Dash0OperatorConfiguration,
	monitoringResource *dash0v1beta1.Dash0Monitoring,
	logger logd.Logger,
) (admission.Response, bool) {
	if len(availableOperatorConfigurations) == 0 {
		// If we cannot check whether autoMonitorNamespaces is enabled on the operator configuration resource, allow the
		// request.
		return admission.Response{}, false
	}
	autoMonitorNamespaces := availableOperatorConfigurations[0].Spec.AutoMonitorNamespaces
	if !autoMonitorNamespaces.IsEnabled() {
		return admission.Response{}, false
	}
	if monitoringResource.Labels[util.AutoMonitoredNamespaceLabel] == "true" {
		// This is a monitoring resource created by the auto_namespace_monitoring_controller, allow it.
		return admission.Response{}, false
	}
	if monitoringResource.Namespace == h.operatorNamespace {
		// Do not reject manually managed monitoring resource in the operator namespace,
		// auto_namespace_monitoring_controller will not install auto-monitoring resources there.
		return admission.Response{}, false
	}
	if slices.Contains(util.RestrictedNamespaces, monitoringResource.Namespace) {
		// Do not reject manually managed monitoring resource in the restricted namespaces,
		// auto_namespace_monitoring_controller will not install auto-monitoring resources there.
		return admission.Response{}, false
	}

	if operation != admissionv1.Create {
		// Allow deleting or updating manually managed resources in auto-monitoring-enabled namespaces, only disallow
		// creating a new manually managed monitoring resource.
		return admission.Response{}, false
	}

	selector, err := labels.Parse(autoMonitorNamespaces.LabelSelector)
	if err != nil {
		// Invalid label selector – be permissive rather than blocking all resources.
		return admission.Response{}, false
	}
	namespace := &corev1.Namespace{}
	if err = h.Client.Get(ctx, client.ObjectKey{Name: monitoringResource.Namespace}, namespace); err != nil {
		logger.Error(
			err,
			fmt.Sprintf("Cannot load namespace %s to validate monitoring resource request.", monitoringResource.Namespace),
		)
		return admission.Response{}, false
	}

	if selector.Matches(labels.Set(namespace.Labels)) {
		return admission.Denied(
			fmt.Sprintf(
				"Namespace \"%s\" is automatically managed by Dash0. Adding a custom Dash0 monitoring resource "+
					"to an automatically managed namespace is not allowed.",
				monitoringResource.Namespace,
			),
		), true
	}

	// Namespace is not subject to automatic monitoring, allow.
	return admission.Response{}, false
}

func (h *MonitoringValidationWebhookHandler) validateExport(
	request admission.Request,
	availableOperatorConfigurations []dash0v1alpha1.Dash0OperatorConfiguration,
	monitoringResource *dash0v1beta1.Dash0Monitoring,
) (admission.Response, bool) {
	// Reject if both the deprecated export and the new exports field are set.
	//nolint:staticcheck
	if monitoringResource.Spec.Export != nil && len(monitoringResource.Spec.Exports) > 0 {
		return admission.Denied(ErrorMessageMonitoringExportAndExportsAreMutuallyExclusive), true
	}

	if len(monitoringResource.Spec.Dash0Api) > 0 &&
		dash0common.UsesDeprecatedApiEndpoint(monitoringResource.EffectiveExports()) {
		return admission.Denied(ErrorMessageMonitoringDash0ApiAndApiEndpointAreMutuallyExclusive), true
	}

	for _, export := range monitoringResource.Spec.Exports {
		if !validateGrpcExportInsecureFlags(&export) {
			return admission.Denied(ErrorMessageMonitoringGrpcExportInvalidInsecure), true
		}
		if !validateGrpcExportInsecureAndTls(&export) {
			return admission.Denied(ErrorMessageMonitoringGrpcExportInsecureWithTls), true
		}
	}

	if h.isTelemetryCollectionDisabled(availableOperatorConfigurations) {
		// Exports are not used for telemetry, except for Dash0 exports in SCE-only mode, which only take effect once the
		// SignalControl collector is deployed. A missing default export is not rejected.
		return admission.Response{}, false
	}

	if len(monitoringResource.Spec.Exports) == 0 {
		if len(availableOperatorConfigurations) == 0 {
			return admission.Denied(
				"The provided Dash0 monitoring resource does not have an export configuration, and no Dash0 operator " +
					"configuration resources are available."), true
		}
		if len(availableOperatorConfigurations) > 1 {
			return admission.Denied(
				"The provided Dash0 monitoring resource does not have an export configuration, and there is more than " +
					"one available Dash0 operator configuration, remove all but one Dash0 operator configuration resource."), true
		}

		operatorConfiguration := availableOperatorConfigurations[0]

		if len(operatorConfiguration.Spec.Exports) == 0 {
			return admission.Denied(
				"The provided Dash0 monitoring resource does not have an export configuration, and the existing Dash0 " +
					"operator configuration does not have an export configuration either."), true
		}
		return admission.Response{}, false
	}

	if len(availableOperatorConfigurations) == 1 && !availableOperatorConfigurations[0].HasExportsConfigured() {
		if request.Operation == admissionv1.Update {
			// Only reject an update that changes the exports, so that resources which have been created before the
			// exports have been removed from the operator configuration resource can still be updated.
			oldMonitoringResource, errorResponse := decodeOldMonitoringResource(request)
			if errorResponse != nil {
				return *errorResponse, true
			}
			if reflect.DeepEqual(oldMonitoringResource.EffectiveExports(), monitoringResource.EffectiveExports()) {
				return admission.Response{}, false
			}
		}
		return admission.Denied(ErrorMessageMonitoringExportsWithoutDefaultExport), true
	}

	return admission.Response{}, false
}

// isTelemetryCollectionDisabled returns true if telemetry collection has been disabled via Helm or via the operator
// configuration resource.
func (h *MonitoringValidationWebhookHandler) isTelemetryCollectionDisabled(
	availableOperatorConfigurations []dash0v1alpha1.Dash0OperatorConfiguration,
) bool {
	return !h.telemetryCollectionEnabledViaHelm ||
		(len(availableOperatorConfigurations) > 0 &&
			!pointers.ReadBoolPointerWithDefault(availableOperatorConfigurations[0].Spec.TelemetryCollection.Enabled, true))
}

// exportWarnings returns admission warnings for export and Dash0 API settings which are valid, but either deprecated
// or without effect.
func (h *MonitoringValidationWebhookHandler) exportWarnings(
	ctx context.Context,
	availableOperatorConfigurations []dash0v1alpha1.Dash0OperatorConfiguration,
	monitoringResource *dash0v1beta1.Dash0Monitoring,
	logger logd.Logger,
) []string {
	var warnings []string
	if dash0common.UsesDeprecatedApiEndpoint(monitoringResource.EffectiveExports()) {
		warnings = append(warnings, WarningMonitoringDeprecatedApiEndpoint)
	}
	if !monitoringResource.HasExportsConfigured() || !h.isTelemetryCollectionDisabled(availableOperatorConfigurations) {
		return warnings
	}
	if !h.signalControlSceOnlyMode {
		return append(warnings, WarningMonitoringExportsWithTelemetryCollectionDisabled)
	}
	// The SignalControl collector, which uses the Dash0 exports in SCE-only mode, is only deployed when the operator
	// configuration has a Dash0 export and an enabled Dash0SignalControl resource exists.
	if len(availableOperatorConfigurations) == 0 || !availableOperatorConfigurations[0].HasDash0ExportConfigured() {
		return append(warnings, WarningMonitoringExportsWithoutSignalControlCollectorInSceOnlyMode)
	}
	if signalControlEnabled, _, err := hasEnabledSignalControl(ctx, h.Client); err != nil {
		logger.Error(err, "Cannot check whether an enabled Dash0SignalControl resource exists to validate the "+
			"monitoring resource request.")
	} else if !signalControlEnabled {
		return append(warnings, WarningMonitoringExportsWithoutSignalControlCollectorInSceOnlyMode)
	}
	if slices.ContainsFunc(monitoringResource.EffectiveExports(), func(export dash0common.Export) bool {
		return export.Grpc != nil || export.Http != nil
	}) {
		warnings = append(warnings, WarningMonitoringNonDash0ExportsInSceOnlyMode)
	}
	return warnings
}

func (h *MonitoringValidationWebhookHandler) validateTelemetryRelatedSettingsIfTelemetryCollectionIsDisabled(
	request admission.Request,
	availableOperatorConfigurations []dash0v1alpha1.Dash0OperatorConfiguration,
	monitoringResource *dash0v1beta1.Dash0Monitoring,
) (admission.Response, bool) {
	var reason, remedy string
	var oldMonitoringResource *dash0v1beta1.Dash0Monitoring
	if !h.telemetryCollectionEnabledViaHelm {
		// The operator configuration resource might not exist yet, or it might be managed manually without having set
		// telemetryCollection.enabled=false. Telemetry collection cannot be enabled there anyway if it has been
		// disabled via Helm.
		reason = "Telemetry collection is disabled via the Helm value operator.telemetryCollectionEnabled=false"
		remedy = "set operator.telemetryCollectionEnabled=true via Helm"
		if request.Operation == admissionv1.Update {
			// Only reject settings that the update turns on, so that resources which have been created before telemetry
			// collection has been disabled via Helm can still be updated.
			var errorResponse *admission.Response
			oldMonitoringResource, errorResponse = decodeOldMonitoringResource(request)
			if errorResponse != nil {
				return *errorResponse, true
			}
		}
	} else if len(availableOperatorConfigurations) > 0 &&
		!pointers.ReadBoolPointerWithDefault(availableOperatorConfigurations[0].Spec.TelemetryCollection.Enabled, true) {
		reason = "The Dash0 operator configuration resource has telemetry collection disabled " +
			"(telemetryCollection.enabled=false)"
		remedy = "set telemetryCollection.enabled=true in the operator configuration resource"
	} else {
		return admission.Response{}, false
	}

	conflictingSetting := func(setting string, resolution string) (admission.Response, bool) {
		return admission.Denied(fmt.Sprintf(
			"%s, and yet the monitoring resource has the setting %s. This is an invalid combination. Please either "+
				"%s or %s.",
			reason,
			setting,
			remedy,
			resolution,
		)), true
	}

	for _, telemetryRelatedSetting := range util.TelemetryRelatedMonitoringSettings(&monitoringResource.Spec) {
		if telemetryRelatedSetting.IsSet(&monitoringResource.Spec) &&
			(oldMonitoringResource == nil || !telemetryRelatedSetting.IsSet(&oldMonitoringResource.Spec)) {
			return conflictingSetting(
				telemetryRelatedSetting.Setting,
				fmt.Sprintf(telemetryRelatedSetting.ResolutionFormat, "the monitoring resource"),
			)
		}
	}
	return admission.Response{}, false
}

func (h *MonitoringValidationWebhookHandler) validateLabelSelector(monitoringResource *dash0v1beta1.Dash0Monitoring) (admission.Response, bool) {
	labelSelectorRaw := monitoringResource.Spec.InstrumentWorkloads.LabelSelector
	if strings.TrimSpace(labelSelectorRaw) == "" {
		return admission.Denied(
			"The instrumentWorkloads.labelSelector setting in the Dash0 monitoring resource is empty, which is " +
				"invalid. This is a bug in the Dash0 operator. Please report it to Dash0.",
		), true
	}
	_, err := labels.Parse(labelSelectorRaw)
	if err != nil {
		return admission.Denied(fmt.Sprintf(
			"The instrumentWorkloads.labelSelector setting (\"%s\") in the Dash0 monitoring resource is invalid and "+
				"cannot be parsed: %v.", labelSelectorRaw, err)), true
	}
	return admission.Response{}, false
}

func (h *MonitoringValidationWebhookHandler) validateTraceContextPropagators(monitoringResource *dash0v1beta1.Dash0Monitoring) (admission.Response, bool) {
	propagatorsRaw := monitoringResource.Spec.InstrumentWorkloads.TraceContext.Propagators
	if propagatorsRaw == nil || strings.TrimSpace(*propagatorsRaw) == "" {
		return admission.Response{}, false
	}
	propagators := strings.SplitSeq(*propagatorsRaw, ",")
	for propagatorRaw := range propagators {
		propagator := strings.TrimSpace(propagatorRaw)
		if propagator == "" {
			return admission.Denied(
					fmt.Sprintf(
						"The instrumentWorkloads.traceContext.propagators setting (\"%s\") in the Dash0 monitoring "+
							"resource contains an empty value. Please remove the empty value.",
						*propagatorsRaw,
					)),
				true
		}
		if !slices.Contains(validTraceContextPropagators, propagator) {
			return admission.Denied(
					fmt.Sprintf(
						"The instrumentWorkloads.traceContext.propagators setting (\"%s\") in the Dash0 monitoring "+
							"resource contains an unknown propagator value: \"%s\". Valid trace context propagators "+
							"are %s. Please remove the invalid propagator from the list.",
						*propagatorsRaw,
						propagator,
						strings.Join(validTraceContextPropagators, ", "),
					)),
				true
		}
	}
	return admission.Response{}, false
}

func (h *MonitoringValidationWebhookHandler) validateOttl(monitoringResource *dash0v1beta1.Dash0Monitoring) (admission.Response, bool) {
	var errors error

	filter := monitoringResource.Spec.Filter
	if filter != nil {
		errors = multierr.Append(errors, otelcolresources.ValidateFilter(filter))
	}

	normalizedTransformSpec := monitoringResource.Spec.NormalizedTransformSpec
	if normalizedTransformSpec != nil {
		errors = multierr.Append(errors, otelcolresources.ValidateTransform(normalizedTransformSpec))
	}

	if errors != nil {
		return admission.Denied(errors.Error()), true
	}
	return admission.Response{}, false
}

// deprecatedLogRecordsFilterWarnings returns an admission warning if the given filter uses the deprecated key
// logs.log_records instead of logs.log_record. The path is the location of the filter in the resource, e.g.
// "spec.filter".
func deprecatedLogRecordsFilterWarnings(filter *dash0common.Filter, path string) []string {
	//nolint:staticcheck
	if filter == nil || filter.Logs == nil || len(filter.Logs.DeprecatedLogRecordFilter) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%[1]s.logs.log_records is deprecated, use %[1]s.logs.log_record instead.", path)}
}
