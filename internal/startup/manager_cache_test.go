// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package startup

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/dash0hq/dash0-operator/test/util"
)

var _ = Describe("The cache of the operator manager", func() {
	ctx := context.Background()

	It("should read secrets and config maps with permissions in the operator namespace only", func() {
		EnsureOperatorNamespaceExists(ctx, k8sClient)
		userName := UniqueName("operator-manager-cache")
		user, err := testEnv.AddUser(envtest.User{Name: userName}, cfg)
		Expect(err).ToNot(HaveOccurred())
		role := &rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Name: userName, Namespace: OperatorNamespace},
			Rules: []rbacv1.PolicyRule{{
				APIGroups: []string{""},
				Resources: []string{"secrets", "configmaps"},
				Verbs:     []string{"get", "list", "watch"},
			}},
		}
		roleBinding := &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: userName, Namespace: OperatorNamespace},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: role.Name},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.UserKind, Name: userName}},
		}
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: UniqueName("secret"), Namespace: OperatorNamespace},
		}
		configMap := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: UniqueName("config-map"), Namespace: OperatorNamespace},
		}
		createdObjects := []client.Object{role, roleBinding, secret, configMap}
		for _, object := range createdObjects {
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
		}
		DeferCleanup(func() {
			DeleteAllCreatedObjects(ctx, k8sClient, createdObjects)
		})

		mgr, err := ctrl.NewManager(user.Config(), ctrl.Options{
			Scheme:  scheme.Scheme,
			Metrics: metricsserver.Options{BindAddress: "0"},
			Cache:   newManagerCacheOptions(OperatorNamespace),
		})
		Expect(err).ToNot(HaveOccurred())
		managerCtx, cancelManager := context.WithCancel(ctx)
		DeferCleanup(cancelManager)
		go func() {
			defer GinkgoRecover()
			Expect(mgr.Start(managerCtx)).To(Succeed())
		}()
		Expect(mgr.GetCache().WaitForCacheSync(managerCtx)).To(BeTrue())

		// A cached Get waits until the informer has synced, which never happens if listing the objects is forbidden.
		readCtx, cancelRead := context.WithTimeout(ctx, 10*time.Second)
		DeferCleanup(cancelRead)
		Expect(mgr.GetClient().Get(readCtx, client.ObjectKeyFromObject(secret), &corev1.Secret{})).To(Succeed())
		Expect(mgr.GetClient().Get(readCtx, client.ObjectKeyFromObject(configMap), &corev1.ConfigMap{})).To(Succeed())
	})
})
