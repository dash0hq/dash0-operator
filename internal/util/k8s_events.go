// SPDX-FileCopyrightText: Copyright 2024 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dash0hq/dash0-operator/internal/util/logd"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// EventSubject names what an instrumentation event is about, relative to the object that the event is recorded for.
type EventSubject string

const (
	// EventSubjectWorkload is the subject of events about the object they are recorded for.
	EventSubjectWorkload EventSubject = "this workload"
	// EventSubjectPodOfWorkload is the subject of events about a pod that are recorded for the workload owning the pod,
	// since a pod created by a workload has no name yet when the webhook instruments it.
	EventSubjectPodOfWorkload EventSubject = "a pod of this workload"
)

func HandlePotentiallySuccessfulInstrumentationEvent(
	eventRecorder events.EventRecorder,
	resource runtime.Object,
	subject EventSubject,
	eventSource WorkloadModifierActor,
	containersTotal int,
	instrumentationIssuesPerContainer map[string][]string,
	logger logd.Logger,
) {
	if len(instrumentationIssuesPerContainer) == 0 {
		// All containers have been instrumented, no container had instrumentation issues.
		logger.Info(fmt.Sprintf("The %s has added Dash0 instrumentation to the workload.", eventSource))
		queueSuccessfulInstrumentationEvent(eventRecorder, resource, subject, eventSource)
		return
	}

	// The action has been partially unsuccessful, i.e. some containers have been instrumented, some (or all) had
	// instrumentation issues. Even if all containers have issues, this is reported as a partial success, since an issue
	// does not necessarily mean that no telmetry is collected (i.e. a manually set OTEL_EXPORT_OTLP_ENDPOINT that we do
	// not override).
	queuePartiallyUnsuccessfulInstrumentationEvent(
		eventRecorder,
		resource,
		subject,
		eventSource,
		containersTotal,
		instrumentationIssuesPerContainer,
	)
}

func queueSuccessfulInstrumentationEvent(
	eventRecorder events.EventRecorder,
	resource runtime.Object,
	subject EventSubject,
	eventSource WorkloadModifierActor,
) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeNormal,
		string(ReasonSuccessfulInstrumentation),
		string(ActionInstrumentation),
		fmt.Sprintf("Dash0 instrumentation of %s by the %s has been successful.", subject, eventSource),
	)
}

func queuePartiallyUnsuccessfulInstrumentationEvent(
	eventRecorder events.EventRecorder,
	resource runtime.Object,
	subject EventSubject,
	eventSource WorkloadModifierActor,
	containersTotal int,
	instrumentationIssuesPerContainer map[string][]string,
) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeWarning,
		string(ReasonPartiallyUnsuccessfulInstrumentation),
		string(ActionInstrumentation),
		fmt.Sprintf(
			"Dash0 instrumentation of %s by the %s has been partially unsuccessful, %d out of %d containers have instrumentation issues. %s",
			subject,
			eventSource,
			len(instrumentationIssuesPerContainer),
			containersTotal,
			stringifyContainerInstrumentationIssues(instrumentationIssuesPerContainer),
		),
	)
}

func QueueNoInstrumentationNecessaryEvent(eventRecorder events.EventRecorder, resource runtime.Object, note string) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeNormal,
		string(ReasonNoInstrumentationNecessary),
		string(ActionInstrumentation),
		note,
	)
}

func QueueFailedInstrumentationEvent(
	eventRecorder events.EventRecorder,
	resource runtime.Object,
	subject EventSubject,
	eventSource WorkloadModifierActor,
	err error,
) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeWarning,
		string(ReasonFailedInstrumentation),
		string(ActionInstrumentation),
		fmt.Sprintf(
			"Dash0 instrumentation of %s by the %s has not been successful. Error message: %s",
			subject,
			eventSource,
			err.Error(),
		),
	)
}

func QueueSuccessfulUninstrumentationEvent(
	eventRecorder events.EventRecorder,
	resource runtime.Object,
	subject EventSubject,
	eventSource WorkloadModifierActor,
) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeNormal,
		string(ReasonSuccessfulUninstrumentation),
		string(ActionUninstrumentation),
		fmt.Sprintf("The %s successfully removed the Dash0 instrumentation from %s.", eventSource, subject),
	)
}

func QueueNoUninstrumentationNecessaryEvent(
	eventRecorder events.EventRecorder,
	resource runtime.Object,
	subject EventSubject,
	eventSource WorkloadModifierActor,
) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeNormal,
		string(ReasonNoUninstrumentationNecessary),
		string(ActionUninstrumentation),
		fmt.Sprintf(
			"Dash0 instrumentation was not present on %s, no modification by the %s has been necessary.",
			subject,
			eventSource,
		),
	)
}

func QueueFailedUninstrumentationEvent(
	eventRecorder events.EventRecorder,
	resource runtime.Object,
	subject EventSubject,
	eventSource WorkloadModifierActor,
	err error,
) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeWarning,
		string(ReasonFailedUninstrumentation),
		string(ActionUninstrumentation),
		fmt.Sprintf(
			"The %s's attempt to remove the Dash0 instrumentation from %s has not been successful. Error message: %s",
			eventSource,
			subject,
			err.Error(),
		),
	)
}

// QueueKubectlConnectorDeployedEvent queues the event reporting that the operator has created or updated the
// agent0-connector resources. It should only be queued when the agent0-connector was not deployed before, see
// Dash0OperatorConfiguration#SetKubectlConnectorStatus.
func QueueKubectlConnectorDeployedEvent(eventRecorder events.EventRecorder, resource runtime.Object) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeNormal,
		string(ReasonKubectlConnectorDeployed),
		string(ActionKubectlConnectorDeploy),
		"The operator has deployed the kubectl connector.",
	)
}

// QueueKubectlConnectorNotDeployedEvent queues the event reporting that the operator could not create or update the
// agent0-connector resources. It should only be queued when the outcome changed, see
// Dash0OperatorConfiguration#SetKubectlConnectorStatus.
func QueueKubectlConnectorNotDeployedEvent(eventRecorder events.EventRecorder, resource runtime.Object, message string) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeWarning,
		string(ReasonKubectlConnectorNotDeployed),
		string(ActionKubectlConnectorDeploy),
		"The operator has not deployed the kubectl connector: %s",
		message,
	)
}

// QueueKubectlConnectorDisabledEvent queues the event reporting that the operator has removed the agent0-connector
// because it is disabled. This is a normal event, not a warning: the agent0-connector is absent because it has been
// switched off, not because the operator failed to deploy it. It should only be queued when the outcome changed, see
// Dash0OperatorConfiguration#SetKubectlConnectorStatus.
func QueueKubectlConnectorDisabledEvent(eventRecorder events.EventRecorder, resource runtime.Object, message string) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeNormal,
		string(ReasonKubectlConnectorDisabled),
		string(ActionKubectlConnectorDeploy),
		"%s",
		message,
	)
}

// QueueSyntheticsWorkerDeployedEvent queues the event reporting that the operator has created or updated the
// synthetics-worker resources. It should only be queued when the synthetics-worker was not deployed before, see
// Dash0OperatorConfiguration#SetSyntheticsWorkerStatus.
func QueueSyntheticsWorkerDeployedEvent(eventRecorder events.EventRecorder, resource runtime.Object) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeNormal,
		string(ReasonSyntheticsWorkerDeployed),
		string(ActionSyntheticsWorkerDeploy),
		"The operator has deployed the synthetics-worker.",
	)
}

// QueueSyntheticsWorkerNotDeployedEvent queues the event reporting that the operator could not create or update the
// synthetics-worker resources. It should only be queued when the outcome changed, see
// Dash0OperatorConfiguration#SetSyntheticsWorkerStatus.
func QueueSyntheticsWorkerNotDeployedEvent(eventRecorder events.EventRecorder, resource runtime.Object, message string) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeWarning,
		string(ReasonSyntheticsWorkerNotDeployed),
		string(ActionSyntheticsWorkerDeploy),
		"The operator has not deployed the synthetics-worker: %s",
		message,
	)
}

// QueueSyntheticsWorkerDisabledEvent queues the event reporting that the operator has removed the synthetics-worker
// because it is disabled. This is a normal event, not a warning: the synthetics-worker is absent because it has been
// switched off, not because the operator failed to deploy it. It should only be queued when the outcome changed, see
// Dash0OperatorConfiguration#SetSyntheticsWorkerStatus.
func QueueSyntheticsWorkerDisabledEvent(eventRecorder events.EventRecorder, resource runtime.Object, message string) {
	eventRecorder.Eventf(
		resource,
		nil,
		corev1.EventTypeNormal,
		string(ReasonSyntheticsWorkerDisabled),
		string(ActionSyntheticsWorkerDeploy),
		"%s",
		message,
	)
}

func stringifyContainerInstrumentationIssues(instrumentationIssuesPerContainer map[string][]string) string {
	var sb strings.Builder
	for idx, containerName := range slices.Sorted(maps.Keys(instrumentationIssuesPerContainer)) {
		sb.WriteString(containerName)
		sb.WriteString(": ")
		sb.WriteString(strings.Join(instrumentationIssuesPerContainer[containerName], " "))
		if idx < len(instrumentationIssuesPerContainer)-1 {
			sb.WriteString(" ")
		}
	}
	return sb.String()
}

// AttachEventToInvolvedObject attaches an event that has been created by the webhook to its referenced object by
// setting the event's InvolvedObject.UID. This only works with the legacy event API from k8s.io/api/core/v1, since the
// equivalent field (Regarding.UID) is immutable in the new API from k8s.io/api/events/v1.
//
// Without doing this, the event will not show up in the event section of "kubectl describe" for the workload, because
// kubectl always searches for related events with the object's uid.
func AttachEventToInvolvedObject(
	ctx context.Context,
	k8sClient client.Client,
	legacyEventApi clientcorev1.EventInterface,
	legacyEvent *corev1.Event,
) error {
	if err := setUidAndResourceVersionForEvent(ctx, k8sClient, legacyEvent); err != nil {
		return fmt.Errorf("could not update event.Regarding: %w", err)
	}
	if _, err := legacyEventApi.Update(ctx, legacyEvent, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("could not update the dangling event %v: %w", legacyEvent.UID, err)
	}
	return nil
}

func setUidAndResourceVersionForEvent(
	ctx context.Context,
	k8sClient client.Client,
	legacyEvent *corev1.Event,
) error {
	involvedObject := &legacyEvent.InvolvedObject
	object, err := GetReceiverForWorkloadType(involvedObject.APIVersion, involvedObject.Kind)
	if err != nil {
		return err
	}

	if err = k8sClient.Get(
		ctx,
		client.ObjectKey{Namespace: involvedObject.Namespace, Name: involvedObject.Name},
		object,
	); err != nil {
		return fmt.Errorf(
			"could not load involved object %s %s/%s: %w",
			involvedObject.Kind,
			involvedObject.Namespace,
			involvedObject.Name,
			err,
		)
	}

	involvedObject.UID = object.GetUID()
	involvedObject.ResourceVersion = object.GetResourceVersion()

	return nil
}
