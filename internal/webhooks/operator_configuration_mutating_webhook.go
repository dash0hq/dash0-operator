// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package webhooks

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	"github.com/dash0hq/dash0-operator/internal/util/pointers"
)

var (
	monitoringTemplateDefaults = dash0v1beta1.Dash0MonitoringSpec{
		InstrumentWorkloads: dash0v1beta1.InstrumentWorkloads{
			Mode:          dash0common.InstrumentWorkloadsModeCreatedAndUpdated,
			LabelSelector: "dash0.com/enable!=false",
		},
		LogCollection: dash0common.LogCollection{
			Enabled: new(true),
		},
		EventCollection: dash0common.EventCollection{
			Enabled: new(true),
		},
		PrometheusScraping: dash0common.PrometheusScraping{
			Enabled: new(true),
		},
	}
)

type OperatorConfigurationMutatingWebhookHandler struct {
	Client                        client.Client
	instrumentationEnabledViaHelm bool
}

// NewOperatorConfigurationMutatingWebhookHandler creates the mutating webhook handler for operator configuration
// resources, which sets defaults for unset fields. If instrumentationEnabledViaHelm is false, instrumentWorkloads.mode
// of the monitoring template defaults to none.
func NewOperatorConfigurationMutatingWebhookHandler(
	k8sClient client.Client,
	instrumentationEnabledViaHelm bool,
) *OperatorConfigurationMutatingWebhookHandler {
	return &OperatorConfigurationMutatingWebhookHandler{
		Client:                        k8sClient,
		instrumentationEnabledViaHelm: instrumentationEnabledViaHelm,
	}
}

func (h *OperatorConfigurationMutatingWebhookHandler) SetupWebhookWithManager(mgr ctrl.Manager) error {
	webhook := &admission.Webhook{
		Handler: h,
	}

	handler, err := admission.StandaloneWebhook(webhook, admission.StandaloneOptions{})
	if err != nil {
		return err
	}
	mgr.GetWebhookServer().Register("/operator-configuration/mutate", handler)

	return nil
}

func (h *OperatorConfigurationMutatingWebhookHandler) Handle(ctx context.Context, request admission.Request) admission.Response {
	// Note: The mutating webhook is called before the validating webhook, so we can normalize the resource here and
	// verify that it is valid (after having been normalized) in the validating webhook.
	// Note that default values from // +kubebuilder:default comments from
	// api/operator/v1alpha1/operator_configuration_types.go have already been applied by the time this webhook
	// is called.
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

	patchRequired, errorResponse := h.normalizeOperatorConfigurationResourceSpec(
		request,
		&operatorConfigurationResource.Spec,
		logger,
	)
	if errorResponse != nil {
		return *errorResponse
	}

	if !patchRequired {
		return admission.Allowed("no changes")
	}

	marshalled, err := json.Marshal(operatorConfigurationResource)
	if err != nil {
		wrappedErr := fmt.Errorf("error when marshalling modfied operator configuration resource to JSON: %w", err)
		logger.Error(wrappedErr, "error when marshalling modified operator configuration resource to JSON")
		return admission.Errored(http.StatusInternalServerError, wrappedErr)
	}

	return admission.PatchResponseFromRaw(request.Object.Raw, marshalled)
}

func (h *OperatorConfigurationMutatingWebhookHandler) normalizeOperatorConfigurationResourceSpec(
	request admission.Request,
	spec *dash0v1alpha1.Dash0OperatorConfigurationSpec,
	logger logd.Logger,
) (bool, *admission.Response) {
	patchRequired := false

	// Migrate deprecated export field to exports, or strip it if exports is already set.
	// - If only export is set: migrate export → exports (the common upgrade path).
	// - If both are set on UPDATE and exports matches the stored resource: kubectl's three-way merge carried over the
	//   old exports from the stored resource. The user's real change is in export, so we migrate export → exports.
	// - If both are set and exports differs from the stored resource (or this is a CREATE): the user intentionally
	//   changed exports directly (or is actively migrating). We honor exports and discard export.
	//nolint:staticcheck
	if spec.Export != nil {
		if len(spec.Exports) == 0 {
			//nolint:staticcheck
			spec.Exports = []dash0common.Export{*spec.Export}
		} else {
			unchanged, errorResponse := isExportsUnchangedFromOldOperatorConfigurationResource(request, spec.Exports, logger)
			if errorResponse != nil {
				return false, errorResponse
			}
			if unchanged {
				//nolint:staticcheck
				spec.Exports = []dash0common.Export{*spec.Export}
			}
		}
		//nolint:staticcheck
		spec.Export = nil
		patchRequired = true
	}

	if spec.TelemetryCollection.Enabled == nil {
		spec.TelemetryCollection.Enabled = ptr.To(true)
		patchRequired = true
	}
	telemetryCollectionEnabled := *spec.TelemetryCollection.Enabled
	if spec.SelfMonitoring.Enabled == nil {
		spec.SelfMonitoring.Enabled = ptr.To(true)
		patchRequired = true
	}
	if spec.KubernetesInfrastructureMetricsCollection.Enabled == nil {
		spec.KubernetesInfrastructureMetricsCollection.Enabled = ptr.To(telemetryCollectionEnabled)
		patchRequired = true
	}
	//nolint:staticcheck
	if spec.KubernetesInfrastructureMetricsCollectionEnabled == nil {
		//nolint:staticcheck
		spec.KubernetesInfrastructureMetricsCollectionEnabled = ptr.To(telemetryCollectionEnabled)
		patchRequired = true
	}
	if spec.CollectPodLabelsAndAnnotations.Enabled == nil {
		spec.CollectPodLabelsAndAnnotations.Enabled = ptr.To(telemetryCollectionEnabled)
		patchRequired = true
	}
	if spec.CollectNamespaceLabelsAndAnnotations.Enabled == nil {
		// collecting namespace labels and annotations is opt-in, so it defaults to false if unset
		spec.CollectNamespaceLabelsAndAnnotations.Enabled = ptr.To(false)
		patchRequired = true
	}
	if spec.CollectNodeLabelsAndAnnotations.Enabled == nil {
		// collecting node labels and annotations is opt-in, so it defaults to false if unset
		spec.CollectNodeLabelsAndAnnotations.Enabled = ptr.To(false)
		patchRequired = true
	}
	if spec.PrometheusCrdSupport.Enabled == nil {
		spec.PrometheusCrdSupport.Enabled = ptr.To(false)
		patchRequired = true
	}

	// spec.agent0Connector.enabled is deliberately not defaulted: an unset flag means "follow the Helm value", which
	// Agent0Connector#IsEnabled resolves against the Helm value the operator holds for the lifetime of the process.
	// Persisting that Helm value here would keep a later helm upgrade from changing it.

	patchRequiredForMonitoringTemplate := h.setMonitoringTemplateDefaults(spec)
	patchRequired = patchRequired || patchRequiredForMonitoringTemplate

	// Normalize spec.transform to the transform processors "advanced" config format.
	if spec.Transform != nil {
		normalizedTransformSpec, responseStatus, err := normalizeTransform(spec.Transform, logger)
		if err != nil {
			errorResponse := admission.Errored(responseStatus, err)
			return false, &errorResponse
		}
		spec.NormalizedTransformSpec = normalizedTransformSpec
		patchRequired = true
	} else if spec.NormalizedTransformSpec != nil {
		// The normalized spec is derived from spec.transform; a merge-style update that removes spec.transform leaves
		// it behind, so it has to be cleared explicitly.
		spec.NormalizedTransformSpec = nil
		patchRequired = true
	}

	patchRequiredForSyntheticsWorker := setSyntheticsWorkerInstanceDefaults(spec)
	patchRequired = patchRequired || patchRequiredForSyntheticsWorker

	return patchRequired, nil
}

// setSyntheticsWorkerInstanceDefaults defaults each synthetics-worker instance's NodeAffinity to the same
// dash0.com/enable=false exclusion and Linux-only node selection used by every other workload the operator manages
// (see values.yaml's deploymentNodeAffinity and friends). Instances reach the operator configuration resource either
// directly or, when the Helm chart manages the resource, via operator.syntheticsWorker.instances; applying the default
// here covers both paths.
func setSyntheticsWorkerInstanceDefaults(spec *dash0v1alpha1.Dash0OperatorConfigurationSpec) bool {
	patchRequired := false
	for i := range spec.SyntheticsWorker.Instances {
		instance := &spec.SyntheticsWorker.Instances[i]
		if instance.NodeAffinity == nil {
			instance.NodeAffinity = defaultSyntheticsWorkerNodeAffinity()
			patchRequired = true
		}
	}
	return patchRequired
}

func defaultSyntheticsWorkerNodeAffinity() *corev1.NodeAffinity {
	return &corev1.NodeAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{
				{
					MatchExpressions: []corev1.NodeSelectorRequirement{
						{
							Key:      "dash0.com/enable",
							Operator: corev1.NodeSelectorOpNotIn,
							Values:   []string{"false"},
						},
						{
							Key:      "kubernetes.io/os",
							Operator: corev1.NodeSelectorOpIn,
							Values:   []string{"linux"},
						},
					},
				},
			},
		},
	}
}

func (h *OperatorConfigurationMutatingWebhookHandler) setMonitoringTemplateDefaults(
	spec *dash0v1alpha1.Dash0OperatorConfigurationSpec,
) bool {
	if !spec.AutoMonitorNamespaces.IsEnabled() && spec.MonitoringTemplate == nil {
		// If AutoMonitorNamespaces is not enabled and there is no monitoring template at all, we do not need to set
		// defaults for the monitoring template. However, if at least a partial monitoring template has been provided,
		// defaults should be set, hence the " && spec.MonitoringTemplate == nil" in the condition.
		return false
	}

	patchRequired := false

	if spec.MonitoringTemplate == nil {
		spec.MonitoringTemplate = new(dash0v1alpha1.MonitoringTemplate{})
		patchRequired = true
	}
	// Settings that collect telemetry default to off while telemetry collection is disabled; the monitoring validation
	// webhook would reject the monitoring resources created from the template otherwise.
	telemetryCollectionEnabled := pointers.ReadBoolPointerWithDefault(spec.TelemetryCollection.Enabled, true)
	monitoringTemplateSpec := &spec.MonitoringTemplate.Spec
	if monitoringTemplateSpec.InstrumentWorkloads.Mode == "" {
		if h.instrumentationEnabledViaHelm && telemetryCollectionEnabled {
			monitoringTemplateSpec.InstrumentWorkloads.Mode = monitoringTemplateDefaults.InstrumentWorkloads.Mode
		} else {
			monitoringTemplateSpec.InstrumentWorkloads.Mode = dash0common.InstrumentWorkloadsModeNone
		}
		patchRequired = true
	}
	if monitoringTemplateSpec.InstrumentWorkloads.LabelSelector == "" {
		monitoringTemplateSpec.InstrumentWorkloads.LabelSelector = monitoringTemplateDefaults.InstrumentWorkloads.LabelSelector
		patchRequired = true
	}
	if monitoringTemplateSpec.LogCollection.Enabled == nil {
		monitoringTemplateSpec.LogCollection.Enabled =
			new(telemetryCollectionEnabled && *monitoringTemplateDefaults.LogCollection.Enabled)
		patchRequired = true
	}
	if monitoringTemplateSpec.EventCollection.Enabled == nil {
		monitoringTemplateSpec.EventCollection.Enabled =
			new(telemetryCollectionEnabled && *monitoringTemplateDefaults.EventCollection.Enabled)
		patchRequired = true
	}
	if monitoringTemplateSpec.PrometheusScraping.Enabled == nil {
		monitoringTemplateSpec.PrometheusScraping.Enabled =
			new(telemetryCollectionEnabled && *monitoringTemplateDefaults.PrometheusScraping.Enabled)
		patchRequired = true
	}
	return patchRequired
}

// isExportsUnchangedFromOldOperatorConfigurationResource checks whether the incoming exports slice matches the
// previously stored exports on an UPDATE operation. This detects when kubectl's three-way merge carried over the old
// exports field (set by a prior webhook migration), so the user's real intent is in the deprecated export field.
// Returns false for CREATE operations or when exports differ. Returns an error response if the OldObject cannot be
// decoded.
func isExportsUnchangedFromOldOperatorConfigurationResource(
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
	oldResource := &dash0v1alpha1.Dash0OperatorConfiguration{}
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
