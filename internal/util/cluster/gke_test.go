// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"

	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The GKE cluster detection", func() {
	logger := logd.FromContext(context.Background())

	writeToken := func(payload string) string {
		encode := base64.RawURLEncoding.EncodeToString
		tokenPath := filepath.Join(GinkgoT().TempDir(), "token")
		token := encode([]byte(`{"alg":"RS256","kid":"test"}`)) + "." + encode([]byte(payload)) + ".c2lnbmF0dXJl"
		Expect(os.WriteFile(tokenPath, []byte(token), 0o600)).To(Succeed())
		return tokenPath
	}

	DescribeTable("should read the cluster from the issuer",
		func(issuer string, expected *GkeCluster) {
			Expect(gkeClusterFromIssuer(issuer)).To(Equal(expected))
		},
		Entry("regional cluster",
			"https://container.googleapis.com/v1/projects/my-project/locations/europe-west1/clusters/my-cluster",
			&GkeCluster{ProjectId: "my-project", Region: "europe-west1", Name: "my-cluster"}),
		Entry("zonal cluster",
			"https://container.googleapis.com/v1/projects/my-project/locations/europe-west1-b/clusters/my-cluster",
			&GkeCluster{ProjectId: "my-project", Region: "europe-west1", Name: "my-cluster"}),
		Entry("domain-scoped project",
			"https://container.googleapis.com/v1/projects/example.com:my-project/locations/us-east4/clusters/c1",
			&GkeCluster{ProjectId: "example.com:my-project", Region: "us-east4", Name: "c1"}),
		Entry("unknown location format",
			"https://container.googleapis.com/v1/projects/my-project/locations/somewhere/clusters/my-cluster",
			&GkeCluster{ProjectId: "my-project", Name: "my-cluster"}),
		Entry("no cluster name",
			"https://container.googleapis.com/v1/projects/my-project/locations/europe-west1/clusters/", nil),
		Entry("trailing path segment",
			"https://container.googleapis.com/v1/projects/my-project/locations/europe-west1/clusters/c/d", nil),
		Entry("GKE-like issuer on another domain",
			"https://container.googleapis.com.example.com/v1/projects/p/locations/europe-west1/clusters/c", nil),
		Entry("plain http",
			"http://container.googleapis.com/v1/projects/p/locations/europe-west1/clusters/c", nil),
		Entry("EKS issuer", eksIssuer, nil),
		Entry("the default issuer of a cluster that is not managed", "https://kubernetes.default.svc.cluster.local", nil),
		Entry("empty issuer", "", nil),
	)

	DescribeTable("should derive the region from the location of the cluster",
		func(location string, expectedRegion string) {
			Expect(regionFromGcpLocation(location)).To(Equal(expectedRegion))
		},
		Entry("region", "us-central1", "us-central1"),
		Entry("region with a two-digit number", "europe-west12", "europe-west12"),
		Entry("zone", "northamerica-northeast1-a", "northamerica-northeast1"),
		Entry("AI zone", "us-central1-ai1a", "us-central1"),
		Entry("multi-region", "us", ""),
		Entry("too many segments", "us-central1-a-b", ""),
		Entry("empty", "", ""),
	)

	It("should detect a GKE cluster", func() {
		tokenPath := writeToken(
			`{"iss":"https://container.googleapis.com/v1/projects/my-project/locations/us-east4-c/clusters/my-cluster"}`)
		Expect(DetectGkeCluster(tokenPath, logger)).To(Equal(
			&GkeCluster{ProjectId: "my-project", Region: "us-east4", Name: "my-cluster"},
		))
	})

	It("should not detect GKE when the issuer is an EKS issuer", func() {
		Expect(DetectGkeCluster(writeToken(`{"iss":"`+eksIssuer+`"}`), logger)).To(BeNil())
	})

	It("should not detect GKE when there is no token", func() {
		Expect(DetectGkeCluster(filepath.Join(GinkgoT().TempDir(), "does-not-exist"), logger)).To(BeNil())
	})

	It("should not detect GKE when the token cannot be parsed", func() {
		Expect(DetectGkeCluster(writeToken("not-json"), logger)).To(BeNil())
	})
})
