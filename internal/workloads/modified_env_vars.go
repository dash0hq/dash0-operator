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

const modifiedEnvVarsAnnotationName = "dash0.com/modified-env-vars"

/*
modifiedEnvVars records the environment variables the operator manages and that might also have been set by the user.
It is stored as JSON in the pod template annotation dash0.com/modified-env-vars, with one entry per container and
environment variable, for example:

	{"app":{"OTEL_INJECTOR_AUTO_INSTRUMENTATION_DISABLED":{"original":"jvm","applied":"dotnet,jvm"}}}

original is the value from the user's manifest (null if the variable was not set), applied is the value the operator
has written. If the current value of the variable still equals applied, the user has not changed it since, and original
is the user's value. Otherwise, the user has set a new value, and the current value is the user's value.

There is an entry for every managed variable that is set, also if the operator has kept the user's value. If the
workload has been instrumented before, a missing entry for a variable that is set means that an operator version that
did not track this variable yet has instrumented the workload. In that case, a legacyUserValueFunc derives the user's
value from the current value.
*/
type modifiedEnvVars struct {
	entries modifiedEnvVarEntries

	// legacyFallback is true if the workload has been instrumented before, so that the current value of a variable
	// without an entry might have been set by the operator.
	legacyFallback bool
}

type modifiedEnvVarEntries map[string]map[string]modifiedEnvVarEntry

type modifiedEnvVarEntry struct {
	Original *string `json:"original"`
	Applied  string  `json:"applied"`
}

// legacyUserValueFunc derives the user's value of an environment variable from its current value (nil if it is not
// set), for workloads without an entry for this variable. It returns nil if the operator has set the variable.
type legacyUserValueFunc func(currentValue *string) *string

// operatorHasSetValue is a legacyUserValueFunc for a variable that the operator has set.
func operatorHasSetValue(*string) *string {
	return nil
}

// updateModifiedEnvVars reads the dash0.com/modified-env-vars annotation from the pod metadata, applies the update and
// writes the result back.
func (m *ResourceModifier) updateModifiedEnvVars(podMeta *metav1.ObjectMeta, update func(modifiedEnvVars)) {
	modified, err := readModifiedEnvVars(podMeta)
	if err != nil {
		m.logger.ErrorAsWarn(err, "cannot parse the annotation, ignoring its content", "annotation",
			modifiedEnvVarsAnnotationName)
	}
	update(modified)
	if err = writeModifiedEnvVars(podMeta, modified); err != nil {
		m.logger.ErrorAsWarn(err, "cannot write the annotation", "annotation", modifiedEnvVarsAnnotationName)
	}
}

// readModifiedEnvVars reads the dash0.com/modified-env-vars annotation. A missing, null or unparseable annotation
// yields no entries.
func readModifiedEnvVars(podMeta *metav1.ObjectMeta) (modifiedEnvVars, error) {
	modified := modifiedEnvVars{
		entries:        modifiedEnvVarEntries{},
		legacyFallback: util.HasBeenInstrumentedSuccessfully(podMeta),
	}
	value, ok := podMeta.Annotations[modifiedEnvVarsAnnotationName]
	if !ok || value == "" {
		return modified, nil
	}
	if err := json.Unmarshal([]byte(value), &modified.entries); err != nil {
		modified.entries = modifiedEnvVarEntries{}
		return modified, err
	}
	if modified.entries == nil {
		modified.entries = modifiedEnvVarEntries{}
	}
	return modified, nil
}

// writeModifiedEnvVars writes the dash0.com/modified-env-vars annotation, or removes it if there are no entries.
func writeModifiedEnvVars(podMeta *metav1.ObjectMeta, modified modifiedEnvVars) error {
	for containerName, entries := range modified.entries {
		if len(entries) == 0 {
			delete(modified.entries, containerName)
		}
	}
	if len(modified.entries) == 0 {
		delete(podMeta.Annotations, modifiedEnvVarsAnnotationName)
		return nil
	}
	value, err := json.Marshal(modified.entries)
	if err != nil {
		return err
	}
	if podMeta.Annotations == nil {
		podMeta.Annotations = map[string]string{}
	}
	podMeta.Annotations[modifiedEnvVarsAnnotationName] = string(value)
	return nil
}

// retainContainers removes the entries of containers that are no longer part of the pod spec.
func (o modifiedEnvVars) retainContainers(containers []corev1.Container) {
	for containerName := range o.entries {
		if !slices.ContainsFunc(containers, func(c corev1.Container) bool { return c.Name == containerName }) {
			delete(o.entries, containerName)
		}
	}
}

// userValue returns the value of the environment variable from the user's manifest, nil if the user has not set it.
// Without an entry for the variable, legacyUserValue derives the user's value from the current value if the workload
// has been instrumented before; otherwise, the current value is the user's value. The environment variable must not
// use ValueFrom.
func (o modifiedEnvVars) userValue(
	container *corev1.Container,
	envVarName string,
	legacyUserValue legacyUserValueFunc,
) *string {
	currentValue := envVarValue(container, envVarName)
	entry, ok := o.entries[container.Name][envVarName]
	if !ok {
		if o.legacyFallback && legacyUserValue != nil {
			return legacyUserValue(currentValue)
		}
		return currentValue
	}
	if currentValue != nil && *currentValue == entry.Applied {
		return entry.Original
	}
	return currentValue
}

// apply sets the environment variable to desiredValue, or removes it if desiredValue is nil, and records the user's
// value. desiredValue must not be nil if userValue is not nil.
func (o modifiedEnvVars) apply(
	container *corev1.Container,
	envVarName string,
	userValue *string,
	desiredValue *string,
) {
	if desiredValue == nil {
		removeEnvironmentVariable(container, envVarName)
		o.remove(container.Name, envVarName)
		return
	}
	setEnvironmentVariableValue(container, envVarName, *desiredValue)
	if o.entries[container.Name] == nil {
		o.entries[container.Name] = map[string]modifiedEnvVarEntry{}
	}
	o.entries[container.Name][envVarName] = modifiedEnvVarEntry{
		Original: userValue,
		Applied:  *desiredValue,
	}
}

// revert restores the user's value of the environment variable (see userValue) and removes its entry. A variable that
// uses ValueFrom is left alone.
func (o modifiedEnvVars) revert(
	container *corev1.Container,
	envVarName string,
	legacyUserValue legacyUserValueFunc,
) {
	if !usesValueFrom(container, envVarName) {
		restoreEnvironmentVariable(container, envVarName, o.userValue(container, envVarName, legacyUserValue))
	}
	o.remove(container.Name, envVarName)
}

func (o modifiedEnvVars) remove(containerName string, envVarName string) {
	delete(o.entries[containerName], envVarName)
	if len(o.entries[containerName]) == 0 {
		delete(o.entries, containerName)
	}
}

// envVarValue returns the value of the environment variable, nil if it is not set. The environment variable must not
// use ValueFrom.
func envVarValue(container *corev1.Container, envVarName string) *string {
	if envVar := util.GetEnvVar(container, envVarName); envVar != nil {
		return ptr.To(envVar.Value)
	}
	return nil
}

// usesValueFrom reports whether the environment variable is set via ValueFrom.
func usesValueFrom(container *corev1.Container, envVarName string) bool {
	envVar := util.GetEnvVar(container, envVarName)
	return envVar != nil && envVar.ValueFrom != nil
}

// envVarDiffersFrom reports whether the environment variable does not have the desired value. Variables that use
// ValueFrom are never updated, so they never differ.
func envVarDiffersFrom(container *corev1.Container, envVarName string, desiredValue *string) bool {
	return !usesValueFrom(container, envVarName) && !ptr.Equal(envVarValue(container, envVarName), desiredValue)
}

// restoreEnvironmentVariable sets the environment variable to the user's value, or removes it if userValue is nil.
func restoreEnvironmentVariable(container *corev1.Container, envVarName string, userValue *string) {
	if userValue == nil {
		removeEnvironmentVariable(container, envVarName)
	} else if !ptr.Equal(envVarValue(container, envVarName), userValue) {
		setEnvironmentVariableValue(container, envVarName, *userValue)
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

func modifiedEnvVarsAnnotationHasChanged(podMeta *metav1.ObjectMeta, originalValue string, hadAnnotation bool) bool {
	value, hasAnnotation := podMeta.Annotations[modifiedEnvVarsAnnotationName]
	return hasAnnotation != hadAnnotation || value != originalValue
}
