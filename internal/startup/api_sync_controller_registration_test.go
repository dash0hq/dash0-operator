// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package startup

import (
	"os"
	"path/filepath"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/yaml"

	"github.com/dash0hq/dash0-operator/internal/controller"
	"github.com/dash0hq/dash0-operator/internal/util"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("API sync controller registration", func() {
	It("registers one controller for every resource type that is synchronized to the Dash0 API", func() {
		apiSyncControllers := newApiSyncControllers(
			k8sClient,
			k8sClient,
			types.UID("cluster-uid"),
			util.NewLeaderElectionAwareRunnable(),
			nil,
			nil,
			nil,
			true,
			controller.NewPersesDashboardCrdReconciler(
				k8sClient,
				k8sClient,
				util.NewLeaderElectionAwareRunnable(),
				nil,
				controller.PersesDashboardConversionWebhookSettings{},
			),
		)
		registeredKinds := make([]string, 0, len(apiSyncControllers))
		for _, apiSyncController := range apiSyncControllers {
			registeredKinds = append(registeredKinds, apiSyncController.Kind())
		}

		Expect(registeredKinds).To(ConsistOf(
			append(kindsWithSynchronizationResultsInStatus(), "PersesDashboard", "PrometheusRule"),
		))
	})
})

func kindsWithSynchronizationResultsInStatus() []string {
	GinkgoHelper()
	crdFiles, err := filepath.Glob(filepath.Join("..", "..", "config", "crd", "bases", "*.yaml"))
	Expect(err).NotTo(HaveOccurred())
	Expect(crdFiles).NotTo(BeEmpty())

	kinds := make([]string, 0)
	for _, crdFile := range crdFiles {
		content, err := os.ReadFile(crdFile)
		Expect(err).NotTo(HaveOccurred())
		crd := &apiextensionsv1.CustomResourceDefinition{}
		Expect(yaml.Unmarshal(content, crd)).To(Succeed(), crdFile)
		for _, version := range crd.Spec.Versions {
			if version.Schema == nil || version.Schema.OpenAPIV3Schema == nil {
				continue
			}
			status, hasStatus := version.Schema.OpenAPIV3Schema.Properties["status"]
			if !hasStatus {
				continue
			}
			if _, hasSynchronizationResults := status.Properties["synchronizationResults"]; hasSynchronizationResults {
				kinds = append(kinds, crd.Spec.Names.Kind)
				break
			}
		}
	}
	return kinds
}
