// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package webhooks

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"

	"go.uber.org/multierr"
	admissionv1 "k8s.io/api/admission/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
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

const ErrorMessageTelemetryCollectionDisabledViaHelm = "Telemetry collection has been disabled via the Helm chart " +
	"(operator.telemetryCollectionEnabled: false), but the provided Dash0 operator configuration resource has " +
	"telemetryCollection.enabled=true. Telemetry collection cannot be enabled via the operator configuration resource " +
	"when it has been disabled via the Helm chart. Instead, run helm upgrade --install to set " +
	"operator.telemetryCollectionEnabled: true via the Helm chart."

const ErrorMessageKubectlConnectorDisabledViaHelm = "The kubectl connector has been disabled via the Helm chart " +
	"(operator.kubectlConnector.enabled: false), but the provided Dash0 operator configuration resource has " +
	"kubectlConnector.enabled=true (or the deprecated agent0Connector.enabled=true). The kubectl connector cannot be " +
	"enabled via the operator configuration resource when it has been disabled via the Helm chart. Instead, run helm " +
	"upgrade --install to set operator.kubectlConnector.enabled: true via the Helm chart."

const ErrorMessageSyntheticsWorkerDisabledViaHelm = "The synthetics-worker has been disabled via the Helm chart " +
	"(operator.syntheticsWorker.enabled: false), but the provided Dash0 operator configuration resource has " +
	"syntheticsWorker.enabled=true. The synthetics-worker cannot be enabled via the operator configuration resource " +
	"when it has been disabled via the Helm chart. Instead, run helm upgrade --install to set " +
	"operator.syntheticsWorker.enabled: true via the Helm chart."

const ErrorMessageSyntheticsWorkerEnabledWithoutInstances = "The synthetics-worker is enabled, but " +
	"spec.syntheticsWorker.instances is empty. Configure at least one instance (locationId and authorization), or " +
	"disable the synthetics-worker."

const ErrorMessageSyntheticsWorkerBrowserChecksDisabledViaHelm = "Browser checks for the synthetics-worker have " +
	"not been enabled via the Helm chart (operator.syntheticsWorker.browserChecks.enabled: false), but the provided " +
	"Dash0 operator configuration resource enables browserChecks for the instance with locationId %s. Set " +
	"operator.syntheticsWorker.browserChecks.enabled: true via the Helm chart first."

const ErrorMessageEbpfProfilerDisabledViaHelm = "The eBPF profiler has been disabled via the Helm chart " +
	"(operator.ebpfProfilerEnabled: false). Set operator.ebpfProfilerEnabled: true via Helm before enabling " +
	"spec.profiling.ebpfProfiler.enabled."

const ErrorMessageEbpfProfilerRequiresProfiling = "The eBPF profiler cannot be combined with " +
	"spec.profiling.enabled=false. Set spec.profiling.enabled to true, remove it, or set " +
	"spec.profiling.ebpfProfiler.enabled=false."

const ErrorMessageEbpfProfilerRequiresTelemetry = "The eBPF profiler requires telemetry collection to be enabled " +
	"both via Helm and spec.telemetryCollection.enabled. Enable telemetry collection or set " +
	"spec.profiling.ebpfProfiler.enabled=false."

const ErrorMessageEbpfProfilerTooManyDash0Exports = "Debug information uploads support at most 64 Dash0 exports. " +
	"Remove Dash0 exports or set spec.profiling.ebpfProfiler.debuginfo.uploadEnabled=false."

const ErrorMessageOperatorConfigurationPrometheusCrdSupportInvalid = "The provided Dash0 operator configuration resource has Prometheus CRD support " +
	"explicitly enabled, although telemetry collection is disabled. This is an invalid combination. " +
	"Please either set telemetryCollection.enabled=true or " +
	"prometheusCrdSupport.enabled=false."

const ErrorMessageOperatorConfigurationGrpcExportInvalidInsecure = "The provided Dash0 operator configuration resource has both insecure and insecureSkipVerify " +
	"explicitly enabled for the GRPC export. This is an invalid combination. " +
	"Please set at most one of these two flags to true."

const ErrorMessageOperatorConfigurationGrpcExportInsecureWithTls = "The provided Dash0 operator configuration resource " +
	"has both insecure=true and tls settings for the GRPC export. This is an invalid combination. " +
	"Please either remove insecure=true or the tls settings."

const ErrorMessageOperatorConfigurationExportAndExportsAreMutuallyExclusive = "The provided Dash0 operator configuration resource has both the " +
	"deprecated `export` and the `exports` field set. These fields are mutually exclusive. Please use only the " +
	"`exports` field and remove the `export` field."

const ErrorMessageOperatorConfigurationMonitoringTemplateWithDash0Api = "The provided Dash0 operator configuration " +
	"resource has a monitoring template with `dash0Api`. Please use the `dash0Api` field in the operator configuration " +
	"and remove the `dash0Api` from the monitoringTemplate.spec."

const ErrorMessageOperatorConfigurationDash0ApiAndApiEndpointAreMutuallyExclusive = "The provided Dash0 operator " +
	"configuration resource has both the `dash0Api` field and the deprecated `exports[].dash0.apiEndpoint` field set. " +
	"These fields are mutually exclusive. Please use only `dash0Api` and remove `apiEndpoint` from the exports."

const WarningOperatorConfigurationDeprecatedApiEndpoint = "spec.exports[].dash0.apiEndpoint is deprecated, use " +
	"spec.dash0Api instead."

const WarningOperatorConfigurationTelemetryCollectionWithoutExports = "Telemetry collection is enabled, but the " +
	"operator configuration resource has no exports, so no telemetry is collected and Dash0 monitoring resources " +
	"cannot be created. Add an export, or, to only manage Dash0 resources via the Dash0 API, set " +
	"spec.telemetryCollection.enabled to false."

const WarningOperatorConfigurationNoExportsButMonitoringResourcesWithExports = "The operator configuration resource " +
	"has no exports, so the operator does not deploy any OpenTelemetry collectors. At least one Dash0 monitoring " +
	"resource has exports of its own, which have no effect without an export in the operator configuration resource."

const ErrorMessageOperatorConfigurationMonitoringTemplateWithExports = "The provided Dash0 operator configuration resource has a monitoring template with `exports`. Please use the " +
	"`exports` field in the operator configuration and remove the `exports` from the monitoringTemplate.spec."

// ErrorMessageOperatorConfigurationMonitoringTemplateInstrumentationDisabled is the message for rejecting a monitoring
// template with instrumentWorkloads.mode other than none while workload instrumentation is disabled.
const ErrorMessageOperatorConfigurationMonitoringTemplateInstrumentationDisabled = "The provided Dash0 operator " +
	"configuration resource has a monitoring template with instrumentWorkloads.mode=%s, but workload instrumentation " +
	"is disabled via the Helm value %s. Please set " +
	"monitoringTemplate.spec.instrumentWorkloads.mode to none."

// ErrorMessageOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled is the message for rejecting a
// monitoring template with a setting that collects telemetry while telemetry collection is disabled.
const ErrorMessageOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled = "The provided Dash0 operator " +
	"configuration resource has telemetry collection disabled (telemetryCollection.enabled=false), and yet its " +
	"monitoring template has the setting %s. This is an invalid combination. Please either set " +
	"telemetryCollection.enabled=true or %s."

// WarningOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled is the admission warning for a setting of
// the monitoring template that collects telemetry, which an update carries over from the stored resource while
// telemetry collection is disabled.
const WarningOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled = "Telemetry collection is disabled " +
	"(telemetryCollection.enabled=false), but the monitoring template has the setting %s. Monitoring resources " +
	"created via automatic namespace monitoring will have this setting turned off. Please %s."

const ErrorMessageOperatorConfigurationMonitoringTemplateWithExport = "The provided Dash0 operator configuration resource has a monitoring template with `export`. Please use the " +
	"`exports` field in the operator configuration and remove the `export` from the monitoringTemplate.spec."

const ErrorMessageOperatorConfigurationDash0ExportRequiredBySignalControl = "The provided Dash0 operator configuration resource has no Dash0 export, but Signal Control is " +
	"enabled. Signal Control requires a Dash0 export with an auth token for the Decision Maker connection. " +
	"Either keep a Dash0 export in the operator configuration, or disable/remove the Dash0 Signal Control " +
	"resource before removing the Dash0 export."

type OperatorConfigurationValidationWebhookHandler struct {
	Client                                      client.Client
	EbpfProfilerEnabledViaHelm                  bool
	SyntheticsWorkerBrowserChecksEnabledViaHelm bool
	telemetryCollectionEnabledViaHelm           bool
	instrumentationEnabledViaHelm               bool
	agent0ConnectorEnabledViaHelm               bool
	syntheticsWorkerEnabledViaHelm              bool
	extraConfig                                 atomic.Pointer[util.ExtraConfig]
	extraConfigDefaults                         util.ExtraConfig
}

// NewOperatorConfigurationValidationWebhookHandler creates the validation webhook handler for operator configuration
// resources. The extra configuration and its defaults are used to warn about settings in spec.components that override
// a value provided via the Helm chart. If instrumentationEnabledViaHelm is false, monitoring templates with
// instrumentWorkloads.mode other than none are rejected.
func NewOperatorConfigurationValidationWebhookHandler(
	k8sClient client.Client,
	telemetryCollectionEnabledViaHelm bool,
	instrumentationEnabledViaHelm bool,
	agent0ConnectorEnabledViaHelm bool,
	syntheticsWorkerEnabledViaHelm bool,
	extraConfig util.ExtraConfig,
	extraConfigDefaults util.ExtraConfig,
) *OperatorConfigurationValidationWebhookHandler {
	h := &OperatorConfigurationValidationWebhookHandler{
		Client:                            k8sClient,
		telemetryCollectionEnabledViaHelm: telemetryCollectionEnabledViaHelm,
		instrumentationEnabledViaHelm:     instrumentationEnabledViaHelm,
		agent0ConnectorEnabledViaHelm:     agent0ConnectorEnabledViaHelm,
		syntheticsWorkerEnabledViaHelm:    syntheticsWorkerEnabledViaHelm,
		extraConfigDefaults:               extraConfigDefaults,
	}
	h.extraConfig.Store(&extraConfig)
	return h
}

// UpdateExtraConfig stores the updated extra config map, which spec.components is checked against.
func (h *OperatorConfigurationValidationWebhookHandler) UpdateExtraConfig(
	_ context.Context,
	extraConfig util.ExtraConfig,
	_ logd.Logger,
) {
	h.extraConfig.Store(&extraConfig)
}

func (h *OperatorConfigurationValidationWebhookHandler) SetupWebhookWithManager(mgr ctrl.Manager) error {
	webhook := &admission.Webhook{
		Handler: h,
	}

	handler, err := admission.StandaloneWebhook(webhook, admission.StandaloneOptions{})
	if err != nil {
		return err
	}
	mgr.GetWebhookServer().Register("/operator-configuration/validate", handler)

	return nil
}

func (h *OperatorConfigurationValidationWebhookHandler) Handle(ctx context.Context, request admission.Request) admission.Response {
	// Note: The mutating webhook is called before the validating webhook, so we can assume the resource has already
	// been normalized by the mutating webhook.
	// See https://kubernetes.io/docs/reference/access-authn-authz/admission-controllers/#admission-control-phases.
	if isReachabilityCheck(request) {
		return admission.Allowed("")
	}
	logger := logd.FromContext(ctx)
	operatorConfigurationResource := &dash0v1alpha1.Dash0OperatorConfiguration{}
	if _, _, err := decoder.Decode(request.Object.Raw, nil, operatorConfigurationResource); err != nil {
		logger.Warn("rejecting invalid operator configuration resource", "error", err)
		return admission.Errored(http.StatusBadRequest, err)
	}

	spec := operatorConfigurationResource.Spec

	if response, denied := h.validateTelemetryCollectionEnabledConsistency(spec, request, logger); denied {
		return response
	}

	if response, denied := h.validateKubectlConnectorEnabledConsistency(spec, request, logger); denied {
		return response
	}

	if response, denied := h.validateSyntheticsWorker(spec, request, logger); denied {
		return response
	}

	if response, denied := h.validateEbpfProfiler(spec, request, logger); denied {
		return response
	}

	// Reject if both the deprecated export and the new exports field are set.
	//nolint:staticcheck
	if spec.Export != nil && len(spec.Exports) > 0 {
		logger.Warn(ErrorMessageOperatorConfigurationExportAndExportsAreMutuallyExclusive)
		return admission.Denied(ErrorMessageOperatorConfigurationExportAndExportsAreMutuallyExclusive)
	}

	if len(spec.Dash0Api) > 0 &&
		dash0common.UsesDeprecatedApiEndpoint(operatorConfigurationResource.EffectiveExports()) {
		logger.Warn(ErrorMessageOperatorConfigurationDash0ApiAndApiEndpointAreMutuallyExclusive)
		return admission.Denied(ErrorMessageOperatorConfigurationDash0ApiAndApiEndpointAreMutuallyExclusive)
	}

	//nolint:staticcheck
	if spec.KubernetesInfrastructureMetricsCollectionEnabled != nil &&
		//nolint:staticcheck
		!*spec.KubernetesInfrastructureMetricsCollectionEnabled &&
		// if spec.TelemetryCollection.Enabled=false, we actually set
		// spec.KubernetesInfrastructureMetricsCollectionEnabled = false ourselves in the mutating webhook.
		*spec.TelemetryCollection.Enabled {
		// The deprecated option has been explicitly set to false, log warning to ask users to switch to the new option.
		logger.Warn("The setting Dash0OperatorConfiguration.spec.kubernetesInfrastructureMetricsCollectionEnabled is deprecated: Please use Dash0OperatorConfiguration.spec.kubernetesInfrastructureMetricsCollection.enabled instead.")
	}

	if pointers.ReadBoolPointerWithDefault(spec.SelfMonitoring.Enabled, true) &&
		len(spec.Exports) == 0 {
		msg := "The provided Dash0 operator configuration resource has self-monitoring enabled, but it does not have an " +
			"export configuration. Either disable self-monitoring or provide an export configuration for self-" +
			"monitoring telemetry."
		logger.Warn(msg)
		return admission.Denied(msg)
	}

	if response, denied := validateTelemetryCollectionDisabledConsistency(spec, logger); denied {
		return response
	}

	if response, denied := validateGrpcExportsOfOperatorConfiguration(spec.Exports, logger); denied {
		return response
	}

	if response, denied := h.validateMonitoringTemplate(spec.MonitoringTemplate, request, logger); denied {
		return response
	}

	monitoringTemplateWarnings, response, denied :=
		validateMonitoringTemplateWithTelemetryCollectionDisabled(spec, request, logger)
	if denied {
		return response
	}

	if !operatorConfigurationResource.HasDash0ExportConfigured() {
		enabled, name, err := h.hasEnabledSignalControl(ctx)
		if err != nil {
			return admission.Errored(http.StatusInternalServerError, err)
		}
		if enabled {
			logger.Warn(ErrorMessageOperatorConfigurationDash0ExportRequiredBySignalControl, "signalControl", name)
			return admission.Denied(ErrorMessageOperatorConfigurationDash0ExportRequiredBySignalControl)
		}
	}

	if response, denied := validateOttlOfOperatorConfiguration(&spec); denied {
		logger.Warn(response.Result.Message)
		return response
	}

	if request.Operation == admissionv1.Create {
		allOperatorConfigurationResources := &dash0v1alpha1.Dash0OperatorConfigurationList{}
		if err := h.Client.List(ctx, allOperatorConfigurationResources); err != nil {
			wrappedErr := fmt.Errorf("failed to list all Dash0 operator configuration resources: %w", err)
			logger.Error(wrappedErr, "failed to list all Dash0 operator configuration resources")
			return admission.Errored(http.StatusInternalServerError, wrappedErr)
		}
		if len(allOperatorConfigurationResources.Items) > 0 {
			msg := fmt.Sprintf("At least one Dash0 operator configuration resource (%s) already exists in this cluster. "+
				"Only one operator configuration resource is allowed per cluster.",
				allOperatorConfigurationResources.Items[0].Name,
			)
			logger.Warn(msg)
			return admission.Denied(msg)
		}
	}

	warnings := deprecatedLogRecordsFilterWarnings(spec.Filter, "spec.filter")
	warnings = append(warnings, monitoringTemplateWarnings...)
	if spec.MonitoringTemplate != nil {
		warnings = append(
			warnings,
			deprecatedLogRecordsFilterWarnings(spec.MonitoringTemplate.Spec.Filter, "spec.monitoringTemplate.spec.filter")...,
		)
	}
	exportWarnings, err := h.exportWarnings(ctx, operatorConfigurationResource)
	if err != nil {
		return admission.Errored(http.StatusInternalServerError, err)
	}
	warnings = append(warnings, exportWarnings...)
	warnings = append(warnings, deprecatedKubectlConnectorFieldWarnings(&spec)...)
	return h.validateComponentSettings(request, spec, logger).WithWarnings(warnings...)
}

// deprecatedKubectlConnectorFieldWarnings returns one admission warning for each deprecated agent0Connector field that
// the given spec sets.
func deprecatedKubectlConnectorFieldWarnings(spec *dash0v1alpha1.Dash0OperatorConfigurationSpec) []string {
	deprecatedFields := spec.DeprecatedKubectlConnectorFields()
	warnings := make([]string, 0, len(deprecatedFields))
	for _, deprecatedField := range deprecatedFields {
		warnings = append(warnings, dash0v1alpha1.DeprecatedKubectlConnectorFieldMessage(deprecatedField))
	}
	return warnings
}

// exportWarnings returns admission warnings for export and Dash0 API settings which are valid, but either deprecated
// or without effect.
func (h *OperatorConfigurationValidationWebhookHandler) exportWarnings(
	ctx context.Context,
	operatorConfigurationResource *dash0v1alpha1.Dash0OperatorConfiguration,
) ([]string, error) {
	var warnings []string
	if dash0common.UsesDeprecatedApiEndpoint(operatorConfigurationResource.EffectiveExports()) {
		warnings = append(warnings, WarningOperatorConfigurationDeprecatedApiEndpoint)
	}
	if operatorConfigurationResource.HasExportsConfigured() ||
		!h.telemetryCollectionEnabledViaHelm ||
		!pointers.ReadBoolPointerWithDefault(operatorConfigurationResource.Spec.TelemetryCollection.Enabled, true) {
		return warnings, nil
	}
	warnings = append(warnings, WarningOperatorConfigurationTelemetryCollectionWithoutExports)
	allMonitoringResources := &dash0v1beta1.Dash0MonitoringList{}
	if err := h.Client.List(ctx, allMonitoringResources); err != nil {
		return nil, fmt.Errorf("failed to list all Dash0 monitoring resources: %w", err)
	}
	for _, monitoringResource := range allMonitoringResources.Items {
		if monitoringResource.HasExportsConfigured() {
			warnings = append(warnings, WarningOperatorConfigurationNoExportsButMonitoringResourcesWithExports)
			break
		}
	}
	return warnings, nil
}

// validateMonitoringTemplate rejects a monitoring template with an export, and, while workload instrumentation is
// disabled, a request that sets the instrumentWorkloads.mode of the monitoring template to a value other than none. An
// update that keeps a mode the stored resource already has is allowed, so that an operator configuration resource
// stored while instrumentation was enabled can still be updated.
func (h *OperatorConfigurationValidationWebhookHandler) validateMonitoringTemplate(
	monitoringTemplate *dash0v1alpha1.MonitoringTemplate,
	request admission.Request,
	logger logd.Logger,
) (admission.Response, bool) {
	if monitoringTemplate == nil {
		return admission.Response{}, false
	}

	// Defining an export in the monitoring template makes no sense, since all monitoring resources would have their
	// individual export then, but it is the same export target over and over. Users should put the export into the
	// operator configuration instead.
	//nolint:staticcheck
	if monitoringTemplate.Spec.Export != nil {
		logger.Warn(ErrorMessageOperatorConfigurationMonitoringTemplateWithExport)
		return admission.Denied(ErrorMessageOperatorConfigurationMonitoringTemplateWithExport), true
	}
	if len(monitoringTemplate.Spec.Exports) > 0 {
		logger.Warn(ErrorMessageOperatorConfigurationMonitoringTemplateWithExports)
		return admission.Denied(ErrorMessageOperatorConfigurationMonitoringTemplateWithExports), true
	}
	if len(monitoringTemplate.Spec.Dash0Api) > 0 {
		logger.Warn(ErrorMessageOperatorConfigurationMonitoringTemplateWithDash0Api)
		return admission.Denied(ErrorMessageOperatorConfigurationMonitoringTemplateWithDash0Api), true
	}

	templateMode := monitoringTemplate.Spec.InstrumentWorkloads.Mode
	if h.instrumentationEnabledViaHelm ||
		templateMode == "" ||
		templateMode == dash0common.InstrumentWorkloadsModeNone {
		return admission.Response{}, false
	}
	newlySet, errorResponse := isFeatureNewlyEnabled(request, logger, "monitoring template instrumentWorkloads.mode",
		func(r *dash0v1alpha1.Dash0OperatorConfiguration) bool {
			return r.Spec.MonitoringTemplate != nil && r.Spec.MonitoringTemplate.Spec.InstrumentWorkloads.Mode == templateMode
		})
	if errorResponse != nil {
		return *errorResponse, true
	}
	if !newlySet {
		return admission.Response{}, false
	}
	msg := fmt.Sprintf(
		ErrorMessageOperatorConfigurationMonitoringTemplateInstrumentationDisabled,
		templateMode,
		util.InstrumentationDisabledHelmValue(h.telemetryCollectionEnabledViaHelm),
	)
	logger.Warn(msg)
	return admission.Denied(msg), true
}

// validateMonitoringTemplateWithTelemetryCollectionDisabled rejects a monitoring template with a setting that collects
// telemetry while telemetry collection is disabled, since the monitoring validation webhook would reject every
// monitoring resource created from it. An update that keeps such a setting from the stored resource is allowed with a
// warning, so that an operator configuration resource stored while telemetry collection was enabled can still be
// updated; automatic namespace monitoring turns these settings off when creating monitoring resources from it.
func validateMonitoringTemplateWithTelemetryCollectionDisabled(
	spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	request admission.Request,
	logger logd.Logger,
) ([]string, admission.Response, bool) {
	if spec.MonitoringTemplate == nil || pointers.ReadBoolPointerWithDefault(spec.TelemetryCollection.Enabled, true) {
		return nil, admission.Response{}, false
	}
	templateSpec := &spec.MonitoringTemplate.Spec
	var warnings []string
	for _, telemetryRelatedSetting := range util.TelemetryRelatedMonitoringSettings(templateSpec) {
		if !telemetryRelatedSetting.IsExplicitlySet(templateSpec) {
			continue
		}
		resolution := fmt.Sprintf(telemetryRelatedSetting.ResolutionFormat, "the monitoring template")
		newlySet, errorResponse := isFeatureNewlyEnabled(
			request,
			logger,
			fmt.Sprintf("monitoring template %s", telemetryRelatedSetting.Setting),
			func(r *dash0v1alpha1.Dash0OperatorConfiguration) bool {
				return r.Spec.MonitoringTemplate != nil &&
					telemetryRelatedSetting.IsExplicitlySet(&r.Spec.MonitoringTemplate.Spec)
			},
		)
		if errorResponse != nil {
			return nil, *errorResponse, true
		}
		if newlySet {
			msg := fmt.Sprintf(
				ErrorMessageOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled,
				telemetryRelatedSetting.Setting,
				resolution,
			)
			logger.Warn(msg)
			return nil, admission.Denied(msg), true
		}
		warnings = append(warnings, fmt.Sprintf(
			WarningOperatorConfigurationMonitoringTemplateTelemetryCollectionDisabled,
			telemetryRelatedSetting.Setting,
			resolution,
		))
	}
	return warnings, admission.Response{}, false
}

// validateComponentSettings checks spec.components, unless an UPDATE leaves it unchanged.
func (h *OperatorConfigurationValidationWebhookHandler) validateComponentSettings(
	request admission.Request,
	spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	logger logd.Logger,
) admission.Response {
	unchanged, errorResponse := componentSettingsAreUnchanged(
		request,
		&dash0v1alpha1.Dash0OperatorConfiguration{},
		func(oldResource *dash0v1alpha1.Dash0OperatorConfiguration) *dash0v1alpha1.OperatorConfigurationComponents {
			return oldResource.Spec.Components
		},
		spec.Components,
		logger,
	)
	if errorResponse != nil {
		return *errorResponse
	}
	if unchanged {
		return admission.Allowed("")
	}
	return componentSettingsCheckResponse(
		"Dash0 operator configuration resource",
		util.CheckComponentSettings(*h.extraConfig.Load(), h.extraConfigDefaults, spec.Components, nil),
		logger,
	)
}

// isFeatureNewlyEnabled reports whether the request itself sets the given feature's enabled flag to true, as opposed
// to carrying over a value the resource already had. Returns true for CREATE operations and for UPDATE operations
// where wasEnabled reports false for the stored resource. Without this distinction, a resource that was stored with
// the feature enabled before it was disabled via the Helm chart could no longer be updated at all, not even to change
// unrelated fields. Returns an error response if the OldObject cannot be decoded.
func isFeatureNewlyEnabled(
	request admission.Request,
	logger logd.Logger,
	featureName string,
	wasEnabled func(*dash0v1alpha1.Dash0OperatorConfiguration) bool,
) (bool, *admission.Response) {
	if request.Operation != admissionv1.Update {
		return true, nil
	}
	if request.OldObject.Raw == nil {
		return true, nil
	}
	oldResource := &dash0v1alpha1.Dash0OperatorConfiguration{}
	if _, _, err := decoder.Decode(request.OldObject.Raw, nil, oldResource); err != nil {
		msg := fmt.Sprintf("could not decode OldObject for the %s validation", featureName)
		logger.Error(err, msg)
		errResponse := admission.Errored(
			http.StatusBadRequest,
			fmt.Errorf("%s: %w", msg, err),
		)
		return false, &errResponse
	}
	return !wasEnabled(oldResource), nil
}

// validateTelemetryCollectionEnabledConsistency rejects enabling telemetry collection via the operator configuration
// resource when it has been disabled via the Helm chart. It returns denied=true together with the denial response when
// that is the case.
func (h *OperatorConfigurationValidationWebhookHandler) validateTelemetryCollectionEnabledConsistency(
	spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	request admission.Request,
	logger logd.Logger,
) (admission.Response, bool) {
	if h.telemetryCollectionEnabledViaHelm || !pointers.ReadBoolPointerWithDefault(spec.TelemetryCollection.Enabled, false) {
		return admission.Response{}, false
	}
	newlyEnabled, errorResponse := isFeatureNewlyEnabled(request, logger, "telemetry collection",
		func(r *dash0v1alpha1.Dash0OperatorConfiguration) bool {
			return pointers.ReadBoolPointerWithDefault(r.Spec.TelemetryCollection.Enabled, true)
		})
	if errorResponse != nil {
		return *errorResponse, true
	}
	if !newlyEnabled {
		return admission.Response{}, false
	}
	logger.Warn(ErrorMessageTelemetryCollectionDisabledViaHelm)
	return admission.Denied(ErrorMessageTelemetryCollectionDisabledViaHelm), true
}

func (h *OperatorConfigurationValidationWebhookHandler) validateEbpfProfiler(
	spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	request admission.Request,
	logger logd.Logger,
) (admission.Response, bool) {
	if spec.Profiling == nil || spec.Profiling.EbpfProfiler == nil ||
		!pointers.ReadBoolPointerWithDefault(spec.Profiling.EbpfProfiler.Enabled, false) {
		return admission.Response{}, false
	}
	if !h.EbpfProfilerEnabledViaHelm {
		newlyEnabled, errorResponse := isFeatureNewlyEnabled(request, logger, "eBPF profiler",
			func(r *dash0v1alpha1.Dash0OperatorConfiguration) bool {
				return r.Spec.Profiling != nil && r.Spec.Profiling.EbpfProfiler != nil &&
					pointers.ReadBoolPointerWithDefault(r.Spec.Profiling.EbpfProfiler.Enabled, false)
			})
		if errorResponse != nil {
			return *errorResponse, true
		}
		if newlyEnabled {
			logger.Warn(ErrorMessageEbpfProfilerDisabledViaHelm)
			return admission.Denied(ErrorMessageEbpfProfilerDisabledViaHelm), true
		}
		return admission.Response{}, false
	}
	if !pointers.ReadBoolPointerWithDefault(spec.Profiling.Enabled, true) {
		logger.Warn(ErrorMessageEbpfProfilerRequiresProfiling)
		return admission.Denied(ErrorMessageEbpfProfilerRequiresProfiling), true
	}
	if !h.telemetryCollectionEnabledViaHelm ||
		!pointers.ReadBoolPointerWithDefault(spec.TelemetryCollection.Enabled, true) {
		logger.Warn(ErrorMessageEbpfProfilerRequiresTelemetry)
		return admission.Denied(ErrorMessageEbpfProfilerRequiresTelemetry), true
	}
	debuginfo := spec.Profiling.EbpfProfiler.Debuginfo
	if debuginfo != nil && !pointers.ReadBoolPointerWithDefault(debuginfo.UploadEnabled, true) {
		return admission.Response{}, false
	}
	dash0Exports := 0
	for _, export := range spec.Exports {
		if export.Dash0 != nil {
			dash0Exports++
		}
	}
	if dash0Exports > 64 {
		logger.Warn(ErrorMessageEbpfProfilerTooManyDash0Exports)
		return admission.Denied(ErrorMessageEbpfProfilerTooManyDash0Exports), true
	}
	return admission.Response{}, false
}

// validateKubectlConnectorEnabledConsistency rejects enabling the kubectl connector via the operator configuration
// resource when it has been disabled via the Helm chart. It returns denied=true together with the denial response
// when that is the case.
func (h *OperatorConfigurationValidationWebhookHandler) validateKubectlConnectorEnabledConsistency(
	spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	request admission.Request,
	logger logd.Logger,
) (admission.Response, bool) {
	if h.agent0ConnectorEnabledViaHelm ||
		!pointers.ReadBoolPointerWithDefault(spec.EffectiveKubectlConnector().Enabled, false) {
		return admission.Response{}, false
	}
	newlyEnabled, errorResponse := isFeatureNewlyEnabled(request, logger, "kubectl connector",
		func(r *dash0v1alpha1.Dash0OperatorConfiguration) bool {
			return pointers.ReadBoolPointerWithDefault(r.Spec.EffectiveKubectlConnector().Enabled, false)
		})
	if errorResponse != nil {
		return *errorResponse, true
	}
	if !newlyEnabled {
		return admission.Response{}, false
	}
	logger.Warn(ErrorMessageKubectlConnectorDisabledViaHelm)
	return admission.Denied(ErrorMessageKubectlConnectorDisabledViaHelm), true
}

// validateSyntheticsWorkerEnabledConsistency rejects enabling the synthetics-worker via the operator configuration
// resource when it has been disabled via the Helm chart. It returns denied=true together with the denial response
// when that is the case.
func (h *OperatorConfigurationValidationWebhookHandler) validateSyntheticsWorkerEnabledConsistency(
	spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	request admission.Request,
	logger logd.Logger,
) (admission.Response, bool) {
	if h.syntheticsWorkerEnabledViaHelm || !pointers.ReadBoolPointerWithDefault(spec.SyntheticsWorker.Enabled, false) {
		return admission.Response{}, false
	}
	newlyEnabled, errorResponse := isFeatureNewlyEnabled(request, logger, "synthetics-worker",
		func(r *dash0v1alpha1.Dash0OperatorConfiguration) bool {
			return pointers.ReadBoolPointerWithDefault(r.Spec.SyntheticsWorker.Enabled, false)
		})
	if errorResponse != nil {
		return *errorResponse, true
	}
	if !newlyEnabled {
		return admission.Response{}, false
	}
	logger.Warn(ErrorMessageSyntheticsWorkerDisabledViaHelm)
	return admission.Denied(ErrorMessageSyntheticsWorkerDisabledViaHelm), true
}

// validateSyntheticsWorker runs the validations of spec.syntheticsWorker and returns the first denial.
func (h *OperatorConfigurationValidationWebhookHandler) validateSyntheticsWorker(
	spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	request admission.Request,
	logger logd.Logger,
) (admission.Response, bool) {
	if response, denied := h.validateSyntheticsWorkerEnabledConsistency(spec, request, logger); denied {
		return response, true
	}
	if response, denied := h.validateSyntheticsWorkerHasInstances(spec, request, logger); denied {
		return response, true
	}
	return h.validateSyntheticsWorkerBrowserChecks(spec, request, logger)
}

// validateSyntheticsWorkerBrowserChecks rejects a request that newly enables browser checks for a synthetics-worker
// instance while they have not been enabled via the Helm chart. Without the Helm value, the chart does not render the
// OpenShift SecurityContextConstraints, and the operator deploys such an instance as an HTTP-only worker. An instance
// that already had browser checks in the old resource is not rejected again, so that unrelated updates of an existing
// resource keep working.
func (h *OperatorConfigurationValidationWebhookHandler) validateSyntheticsWorkerBrowserChecks(
	spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	request admission.Request,
	logger logd.Logger,
) (admission.Response, bool) {
	if h.SyntheticsWorkerBrowserChecksEnabledViaHelm {
		return admission.Response{}, false
	}
	instances := spec.SyntheticsWorker.Instances
	if !slices.ContainsFunc(instances, dash0v1alpha1.SyntheticsWorkerInstance.RunsBrowserChecks) {
		return admission.Response{}, false
	}
	var oldInstances []dash0v1alpha1.SyntheticsWorkerInstance
	if _, errorResponse := isFeatureNewlyEnabled(request, logger, "synthetics-worker browser checks",
		func(old *dash0v1alpha1.Dash0OperatorConfiguration) bool {
			oldInstances = old.Spec.SyntheticsWorker.Instances
			return false
		}); errorResponse != nil {
		return *errorResponse, true
	}
	for _, instance := range instances {
		if instance.RunsBrowserChecks() && !hadBrowserChecks(oldInstances, instance.LocationID) {
			message := fmt.Sprintf(ErrorMessageSyntheticsWorkerBrowserChecksDisabledViaHelm, instance.LocationID)
			logger.Warn(message)
			return admission.Denied(message), true
		}
	}
	return admission.Response{}, false
}

func hadBrowserChecks(oldInstances []dash0v1alpha1.SyntheticsWorkerInstance, locationID string) bool {
	return slices.ContainsFunc(oldInstances, func(old dash0v1alpha1.SyntheticsWorkerInstance) bool {
		return old.LocationID == locationID && old.RunsBrowserChecks()
	})
}

// validateSyntheticsWorkerHasInstances rejects a request that newly enables the synthetics-worker, or newly clears
// its instances, without configuring at least one instance. It does not reject a request that merely carries over an
// already-enabled, instance-less configuration (e.g. the operator's auto-created resource), since that state already
// surfaces as NoInstancesConfigured in the resource's status.
func (h *OperatorConfigurationValidationWebhookHandler) validateSyntheticsWorkerHasInstances(
	spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	request admission.Request,
	logger logd.Logger,
) (admission.Response, bool) {
	if !spec.SyntheticsWorker.IsEnabled(h.syntheticsWorkerEnabledViaHelm) || len(spec.SyntheticsWorker.Instances) > 0 {
		return admission.Response{}, false
	}
	newlyEnabledWithoutInstances, errorResponse := isFeatureNewlyEnabled(request, logger, "synthetics-worker",
		func(r *dash0v1alpha1.Dash0OperatorConfiguration) bool {
			return r.Spec.SyntheticsWorker.IsEnabled(h.syntheticsWorkerEnabledViaHelm) &&
				len(r.Spec.SyntheticsWorker.Instances) == 0
		})
	if errorResponse != nil {
		return *errorResponse, true
	}
	if !newlyEnabledWithoutInstances {
		return admission.Response{}, false
	}
	logger.Warn(ErrorMessageSyntheticsWorkerEnabledWithoutInstances)
	return admission.Denied(ErrorMessageSyntheticsWorkerEnabledWithoutInstances), true
}

// validateGrpcExportsOfOperatorConfiguration rejects GRPC exports that combine insecure=true with
// insecureSkipVerify=true or with tls settings. It returns denied=true together with the denial response when such an
// invalid combination is detected.
func validateGrpcExportsOfOperatorConfiguration(
	exports []dash0common.Export,
	logger logd.Logger,
) (admission.Response, bool) {
	for _, export := range exports {
		if !validateGrpcExportInsecureFlags(&export) {
			logger.Warn(ErrorMessageOperatorConfigurationGrpcExportInvalidInsecure)
			return admission.Denied(ErrorMessageOperatorConfigurationGrpcExportInvalidInsecure), true
		}
		if !validateGrpcExportInsecureAndTls(&export) {
			logger.Warn(ErrorMessageOperatorConfigurationGrpcExportInsecureWithTls)
			return admission.Denied(ErrorMessageOperatorConfigurationGrpcExportInsecureWithTls), true
		}
	}
	return admission.Response{}, false
}

// validateTelemetryCollectionDisabledConsistency rejects operator configuration resources that keep individual
// collection features explicitly enabled while telemetry collection as a whole is disabled. It returns denied=true
// together with the denial response when such an invalid combination is detected.
func validateTelemetryCollectionDisabledConsistency(
	spec dash0v1alpha1.Dash0OperatorConfigurationSpec,
	logger logd.Logger,
) (admission.Response, bool) {
	if pointers.ReadBoolPointerWithDefault(spec.TelemetryCollection.Enabled, true) {
		return admission.Response{}, false
	}
	if pointers.ReadBoolPointerWithDefault(spec.KubernetesInfrastructureMetricsCollection.Enabled, true) {
		msg := "The provided Dash0 operator configuration resource has Kubernetes infrastructure metrics collection " +
			"explicitly enabled, although telemetry collection is disabled. This is an invalid combination. " +
			"Please either set telemetryCollection.enabled=true or " +
			"kubernetesInfrastructureMetricsCollection.enabled=false."
		logger.Warn(msg)
		return admission.Denied(msg), true
	}
	//nolint:staticcheck
	if pointers.ReadBoolPointerWithDefault(spec.KubernetesInfrastructureMetricsCollectionEnabled, true) {
		msg := "The provided Dash0 operator configuration resource has Kubernetes infrastructure metrics collection " +
			"explicitly enabled (via the deprecated legacy setting " +
			"kubernetesInfrastructureMetricsCollectionEnabled), although telemetry collection is disabled. " +
			"This is an invalid combination. Please either set telemetryCollection.enabled=true or " +
			"kubernetesInfrastructureMetricsCollection.enabled=false."
		logger.Warn(msg)
		return admission.Denied(msg), true
	}
	if pointers.ReadBoolPointerWithDefault(spec.CollectPodLabelsAndAnnotations.Enabled, true) {
		msg := "The provided Dash0 operator configuration resource has pod label and annotation collection " +
			"explicitly enabled, although telemetry collection is disabled. This is an invalid combination. " +
			"Please either set telemetryCollection.enabled=true or " +
			"collectPodLabelsAndAnnotations.enabled=false."
		logger.Warn(msg)
		return admission.Denied(msg), true
	}
	if pointers.ReadBoolPointerWithDefault(spec.CollectNamespaceLabelsAndAnnotations.Enabled, true) {
		msg := "The provided Dash0 operator configuration resource has namespace label and annotation collection " +
			"explicitly enabled, although telemetry collection is disabled. This is an invalid combination. " +
			"Please either set telemetryCollection.enabled=true or " +
			"collectNamespaceLabelsAndAnnotations.enabled=false."
		logger.Warn(msg)
		return admission.Denied(msg), true
	}
	if pointers.ReadBoolPointerWithDefault(spec.CollectNodeLabelsAndAnnotations.Enabled, true) {
		msg := "The provided Dash0 operator configuration resource has node label and annotation collection " +
			"explicitly enabled, although telemetry collection is disabled. This is an invalid combination. " +
			"Please either set telemetryCollection.enabled=true or " +
			"collectNodeLabelsAndAnnotations.enabled=false."
		logger.Warn(msg)
		return admission.Denied(msg), true
	}
	// Unlike the settings above, Kubernetes object collection is opt-in and the mutating webhook does not derive it
	// from telemetryCollection.enabled, so the default here is false: only an explicit opt-in conflicts.
	if pointers.ReadBoolPointerWithDefault(spec.KubernetesObjectCollection.Enabled, false) {
		msg := "The provided Dash0 operator configuration resource has Kubernetes object collection " +
			"explicitly enabled, although telemetry collection is disabled. This is an invalid combination. " +
			"Please either set telemetryCollection.enabled=true or " +
			"kubernetesObjectCollection.enabled=false."
		logger.Warn(msg)
		return admission.Denied(msg), true
	}
	if pointers.ReadBoolPointerWithDefault(spec.PrometheusCrdSupport.Enabled, true) {
		logger.Warn(ErrorMessageOperatorConfigurationPrometheusCrdSupportInvalid)
		return admission.Denied(ErrorMessageOperatorConfigurationPrometheusCrdSupportInvalid), true
	}
	if spec.Profiling != nil && pointers.ReadBoolPointerWithDefault(spec.Profiling.Enabled, false) {
		msg := "The provided Dash0 operator configuration resource has profiling " +
			"explicitly enabled, although telemetry collection is disabled. This is an invalid combination. " +
			"Please either set telemetryCollection.enabled=true or " +
			"profiling.enabled=false."
		logger.Warn(msg)
		return admission.Denied(msg), true
	}
	if spec.Filter != nil {
		msg := "The provided Dash0 operator configuration resource has telemetry filters, although telemetry " +
			"collection is disabled. This is an invalid combination. Please either set " +
			"telemetryCollection.enabled=true or remove the filters."
		logger.Warn(msg)
		return admission.Denied(msg), true
	}
	if spec.Transform != nil {
		msg := "The provided Dash0 operator configuration resource has telemetry transformations, although telemetry " +
			"collection is disabled. This is an invalid combination. Please either set " +
			"telemetryCollection.enabled=true or remove the transformations."
		logger.Warn(msg)
		return admission.Denied(msg), true
	}
	return admission.Response{}, false
}

// validateOttlOfOperatorConfiguration checks the cluster-wide filter conditions and transform statements of an operator
// configuration resource by rendering them into the configuration of the collector's filter and transform processor and
// running those processors' own validation.
func validateOttlOfOperatorConfiguration(
	spec *dash0v1alpha1.Dash0OperatorConfigurationSpec,
) (admission.Response, bool) {
	var errors error

	if spec.Filter != nil {
		errors = multierr.Append(errors, otelcolresources.ValidateFilter(spec.Filter))
	}
	if spec.NormalizedTransformSpec != nil {
		errors = multierr.Append(errors, otelcolresources.ValidateTransform(spec.NormalizedTransformSpec))
	}

	if errors != nil {
		return admission.Denied(errors.Error()), true
	}
	return admission.Response{}, false
}

// hasEnabledSignalControl reports whether an enabled Dash0SignalControl resource exists in the cluster. It returns the
// name of the first such resource for logging. Signal Control requires a Dash0 export, so the operator configuration
// must not drop its Dash0 export while Signal Control is enabled.
func (h *OperatorConfigurationValidationWebhookHandler) hasEnabledSignalControl(ctx context.Context) (bool, string, error) {
	allSignalControlResources := &dash0v1alpha1.Dash0SignalControlList{}
	if err := h.Client.List(ctx, allSignalControlResources); err != nil {
		// The Dash0SignalControl CRD is only installed when operator.signalControl.enabled is true. Without it, listing
		// fails with a no-match error, which means no Signal Control resource can exist, not that the check failed.
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return false, "", nil
		}
		return false, "", fmt.Errorf("failed to list all Dash0 Signal Control resources: %w", err)
	}
	for _, signalControlResource := range allSignalControlResources.Items {
		if pointers.ReadBoolPointerWithDefault(signalControlResource.Spec.Enabled, true) {
			return true, signalControlResource.Name, nil
		}
	}
	return false, "", nil
}
