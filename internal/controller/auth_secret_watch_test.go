// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	dash0v1beta1 "github.com/dash0hq/dash0-operator/api/operator/v1beta1"
	. "github.com/dash0hq/dash0-operator/test/util"
)

var _ = Describe("The watch for auth token secrets", func() {
	ctx := context.Background()

	secret := func(namespace string, token string) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "dash0-token"},
			Data:       map[string][]byte{"token": []byte(token)},
		}
	}

	apiConfigurationWithSecret := func(name string) []dash0common.Dash0ApiConfiguration {
		return []dash0common.Dash0ApiConfiguration{{
			Endpoint:      ApiEndpointTest,
			Authorization: dash0common.Authorization{SecretRef: &dash0common.SecretRef{Name: name, Key: "token"}},
		}}
	}

	newClient := func(objects ...client.Object) client.Client {
		scheme := runtime.NewScheme()
		Expect(dash0v1alpha1.AddToScheme(scheme)).To(Succeed())
		Expect(dash0v1beta1.AddToScheme(scheme)).To(Succeed())
		return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	}

	It("matches new secrets and changed data in the operator namespace only", func() {
		p := authSecretPredicate(OperatorNamespace)
		Expect(p.Create(event.CreateEvent{Object: secret(OperatorNamespace, "1")})).To(BeTrue())
		Expect(p.Create(event.CreateEvent{Object: secret(TestNamespaceName, "1")})).To(BeFalse())
		Expect(p.Update(event.UpdateEvent{
			ObjectOld: secret(OperatorNamespace, "1"), ObjectNew: secret(OperatorNamespace, "2"),
		})).To(BeTrue())
		Expect(p.Update(event.UpdateEvent{
			ObjectOld: secret(OperatorNamespace, "1"), ObjectNew: secret(OperatorNamespace, "1"),
		})).To(BeFalse())
		Expect(p.Update(event.UpdateEvent{
			ObjectOld: secret(TestNamespaceName, "1"), ObjectNew: secret(TestNamespaceName, "2"),
		})).To(BeFalse())
		Expect(p.Delete(event.DeleteEvent{Object: secret(OperatorNamespace, "1")})).To(BeFalse())
	})

	It("reconciles the monitoring resources that use the secret", func() {
		monitoringResource := func(namespace string, secretName string) *dash0v1beta1.Dash0Monitoring {
			resource := &dash0v1beta1.Dash0Monitoring{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "monitoring"}}
			if secretName != "" {
				resource.Spec.Dash0Api = apiConfigurationWithSecret(secretName)
			}
			return resource
		}
		r := &MonitoringReconciler{Client: newClient(
			monitoringResource("a", "dash0-token"),
			monitoringResource("b", "other"),
			monitoringResource("c", ""),
			monitoringResource("d", "dash0-token"),
		)}
		Expect(r.dash0ApiAuthSecretRequests(ctx, secret(OperatorNamespace, "1"))).To(ConsistOf(
			reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "a", Name: "monitoring"}},
			reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "d", Name: "monitoring"}},
		))
	})

	DescribeTable("reconciles the operator configuration resource if it uses the secret",
		func(secretName string, expected int) {
			resource := &dash0v1alpha1.Dash0OperatorConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "configuration"}}
			resource.Spec.Dash0Api = apiConfigurationWithSecret(secretName)
			r := &OperatorConfigurationReconciler{Client: newClient(resource)}
			Expect(r.dash0ApiAuthSecretRequests(ctx, secret(OperatorNamespace, "1"))).To(HaveLen(expected))
		},
		Entry("used", "dash0-token", 1),
		Entry("not used", "other", 0),
	)

	It("does not reconcile anything without an operator configuration resource", func() {
		r := &OperatorConfigurationReconciler{Client: newClient()}
		Expect(r.dash0ApiAuthSecretRequests(ctx, secret(OperatorNamespace, "1"))).To(BeEmpty())
	})
})
