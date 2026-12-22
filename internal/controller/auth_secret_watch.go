// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"reflect"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
)

// authSecretPredicate matches secrets in the operator namespace, where all auth tokens for the Dash0 API are looked up,
// that have been created or whose data has changed. Deletions do not match: the token that has been read from the secret
// remains in use, so that replacing a secret by deleting and recreating it does not interrupt the synchronization.
func authSecretPredicate(operatorNamespace string) predicate.Funcs {
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return e.Object.GetNamespace() == operatorNamespace
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldSecret, oldIsSecret := e.ObjectOld.(*corev1.Secret)
			newSecret, newIsSecret := e.ObjectNew.(*corev1.Secret)
			return oldIsSecret && newIsSecret &&
				newSecret.Namespace == operatorNamespace &&
				!reflect.DeepEqual(oldSecret.Data, newSecret.Data)
		},
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
	}
}

// usesAuthSecret reports whether one of the Dash0 API connections reads its auth token from the secret with the given
// name.
func usesAuthSecret(apiConfigurations []dash0common.Dash0ApiConfiguration, secretName string) bool {
	return slices.ContainsFunc(apiConfigurations, func(apiConfiguration dash0common.Dash0ApiConfiguration) bool {
		secretRef := apiConfiguration.Authorization.SecretRef
		return secretRef != nil && secretRef.Name == secretName
	})
}
