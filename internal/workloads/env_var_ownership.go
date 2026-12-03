// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package workloads

import (
	"encoding/json"
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/dash0hq/dash0-operator/internal/util"
)

const envVarOwnershipAnnotationName = "dash0.com/env-var-ownership"

/*
envVarOwnership records the environment variables the operator has written on top of a value that might have been set
by the user. It is stored as JSON in the pod template annotation dash0.com/env-var-ownership, with one entry per
container and environment variable, for example:

	{"app":{"OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED":{"original":"jvm","applied":"dotnet,jvm"}}}

original is the value from the user's manifest (null if the variable was not set), applied is the value the operator
has written. If the current value of the variable still equals applied, the user has not changed it since, and original
is the user's value. Otherwise, the user has set a new value, and the current value is the user's value.
*/
type envVarOwnership map[string]map[string]envVarOwnershipEntry

type envVarOwnershipEntry struct {
	Original *string `json:"original"`
	Applied  string  `json:"applied"`
}

// updateEnvVarOwnership reads the dash0.com/env-var-ownership annotation from the pod metadata, applies the update and
// writes the result back.
func (m *ResourceModifier) updateEnvVarOwnership(podMeta *metav1.ObjectMeta, update func(envVarOwnership)) {
	ownership, err := readEnvVarOwnership(podMeta)
	if err != nil {
		m.logger.ErrorAsWarn(err, "cannot parse the annotation, ignoring its content", "annotation",
			envVarOwnershipAnnotationName)
	}
	update(ownership)
	if err = writeEnvVarOwnership(podMeta, ownership); err != nil {
		m.logger.ErrorAsWarn(err, "cannot write the annotation", "annotation", envVarOwnershipAnnotationName)
	}
}

// readEnvVarOwnership reads the dash0.com/env-var-ownership annotation. A missing, null or unparseable annotation
// yields an empty result, that is, every current value is treated as a value set by the user.
func readEnvVarOwnership(podMeta *metav1.ObjectMeta) (envVarOwnership, error) {
	ownership := envVarOwnership{}
	value, ok := podMeta.Annotations[envVarOwnershipAnnotationName]
	if !ok || value == "" {
		return ownership, nil
	}
	if err := json.Unmarshal([]byte(value), &ownership); err != nil {
		return envVarOwnership{}, err
	}
	if ownership == nil {
		return envVarOwnership{}, nil
	}
	return ownership, nil
}

// writeEnvVarOwnership writes the dash0.com/env-var-ownership annotation, or removes it if there are no entries.
func writeEnvVarOwnership(podMeta *metav1.ObjectMeta, ownership envVarOwnership) error {
	for containerName, entries := range ownership {
		if len(entries) == 0 {
			delete(ownership, containerName)
		}
	}
	if len(ownership) == 0 {
		delete(podMeta.Annotations, envVarOwnershipAnnotationName)
		return nil
	}
	value, err := json.Marshal(ownership)
	if err != nil {
		return err
	}
	if podMeta.Annotations == nil {
		podMeta.Annotations = map[string]string{}
	}
	podMeta.Annotations[envVarOwnershipAnnotationName] = string(value)
	return nil
}

// retainContainers removes the entries of containers that are no longer part of the pod spec.
func (o envVarOwnership) retainContainers(containers []corev1.Container) {
	for containerName := range o {
		if !slices.ContainsFunc(containers, func(c corev1.Container) bool { return c.Name == containerName }) {
			delete(o, containerName)
		}
	}
}

// userValue returns the value of the environment variable from the user's manifest, nil if the user has not set it.
// The environment variable must not use ValueFrom.
func (o envVarOwnership) userValue(container *corev1.Container, envVarName string) *string {
	envVar := util.GetEnvVar(container, envVarName)
	var currentValue *string
	if envVar != nil {
		currentValue = ptr.To(envVar.Value)
	}
	entry, ok := o[container.Name][envVarName]
	if ok && currentValue != nil && *currentValue == entry.Applied {
		return entry.Original
	}
	return currentValue
}

// apply sets the environment variable to desiredValue, or removes it if desiredValue is nil, and records whether the
// operator owns the value. The operator owns the value if it differs from the user's value.
func (o envVarOwnership) apply(
	container *corev1.Container,
	envVarName string,
	userValue *string,
	desiredValue *string,
) {
	if desiredValue == nil {
		removeEnvironmentVariable(container, envVarName)
	} else {
		setEnvironmentVariableValue(container, envVarName, *desiredValue)
	}
	if ptr.Equal(desiredValue, userValue) {
		o.remove(container.Name, envVarName)
		return
	}
	if o[container.Name] == nil {
		o[container.Name] = map[string]envVarOwnershipEntry{}
	}
	o[container.Name][envVarName] = envVarOwnershipEntry{
		Original: userValue,
		Applied:  *desiredValue,
	}
}

// revert restores the user's value of the environment variable, if the variable still has the value the operator has
// written. Otherwise, the user has changed the variable since, and it is left alone.
func (o envVarOwnership) revert(container *corev1.Container, envVarName string) {
	entry, ok := o[container.Name][envVarName]
	if !ok {
		return
	}
	o.remove(container.Name, envVarName)
	envVar := util.GetEnvVar(container, envVarName)
	if envVar == nil || envVar.ValueFrom != nil || envVar.Value != entry.Applied {
		return
	}
	if entry.Original == nil {
		removeEnvironmentVariable(container, envVarName)
	} else {
		setEnvironmentVariableValue(container, envVarName, *entry.Original)
	}
}

func (o envVarOwnership) remove(containerName string, envVarName string) {
	delete(o[containerName], envVarName)
	if len(o[containerName]) == 0 {
		delete(o, containerName)
	}
}

// setEnvironmentVariableValue sets the value of the environment variable, also if the value is empty.
// addOrReplaceEnvironmentVariable cannot be used for that, since it treats an empty value as "use ValueFrom".
func setEnvironmentVariableValue(container *corev1.Container, envVarName string, value string) {
	idx := findEnvVarIdx(container, envVarName)
	if idx < 0 {
		container.Env = append(container.Env, corev1.EnvVar{Name: envVarName, Value: value})
		return
	}
	container.Env[idx].Value = value
	container.Env[idx].ValueFrom = nil
}
