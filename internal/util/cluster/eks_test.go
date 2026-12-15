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

const (
	eksIssuer   = "https://oidc.eks.us-west-2.amazonaws.com/id/0123456789ABCDEF0123456789ABCDEF"
	operatorArn = "arn:aws:iam::210987654321:role/dash0-operator"
)

var _ = Describe("The EKS cluster detection", func() {
	ctx := context.Background()
	logger := logd.FromContext(ctx)

	jwt := func(payload string) string {
		encode := base64.RawURLEncoding.EncodeToString
		return encode([]byte(`{"alg":"RS256","kid":"test"}`)) + "." + encode([]byte(payload)) + ".c2lnbmF0dXJl"
	}

	writeToken := func(token string) string {
		tokenPath := filepath.Join(GinkgoT().TempDir(), "token")
		Expect(os.WriteFile(tokenPath, []byte(token), 0o600)).To(Succeed())
		return tokenPath
	}

	tokenWithIssuer := func(issuer string) string {
		return writeToken(jwt(`{"aud":["https://kubernetes.default.svc"],"iss":"` + issuer +
			`","sub":"system:serviceaccount:dash0-system:dash0-operator-controller"}`))
	}

	DescribeTable("should read the region from the OIDC issuer",
		func(issuer string, expectedRegion string) {
			Expect(eksRegionFromIssuer(issuer)).To(Equal(expectedRegion))
		},
		Entry("commercial partition", eksIssuer, "us-west-2"),
		Entry("China partition",
			"https://oidc.eks.cn-north-1.amazonaws.com.cn/id/0123456789ABCDEF0123456789ABCDEF", "cn-north-1"),
		Entry("GovCloud partition",
			"https://oidc.eks.us-gov-west-1.amazonaws.com/id/0123456789ABCDEF0123456789ABCDEF", "us-gov-west-1"),
		Entry("the default issuer of a cluster that is not EKS", "https://kubernetes.default.svc.cluster.local", ""),
		Entry("a GKE issuer",
			"https://container.googleapis.com/v1/projects/p/locations/europe-west1/clusters/c", ""),
		Entry("an EKS-like issuer on another domain",
			"https://oidc.eks.us-west-2.amazonaws.com.example.com/id/0123456789ABCDEF0123456789ABCDEF", ""),
		Entry("an EKS issuer without an ID", "https://oidc.eks.us-west-2.amazonaws.com/id/", ""),
		Entry("plain http", "http://oidc.eks.us-west-2.amazonaws.com/id/0123456789ABCDEF0123456789ABCDEF", ""),
		Entry("an empty issuer", "", ""),
	)

	DescribeTable("should read the account ID from an IAM role ARN",
		func(roleArn string, expectedAccountId string) {
			Expect(accountIdFromIamRoleArn(roleArn)).To(Equal(expectedAccountId))
		},
		Entry("commercial partition", operatorArn, "210987654321"),
		Entry("a role with a path", "arn:aws:iam::210987654321:role/path/to/role", "210987654321"),
		Entry("GovCloud partition", "arn:aws-us-gov:iam::210987654321:role/r", "210987654321"),
		Entry("China partition", "arn:aws-cn:iam::210987654321:role/r", "210987654321"),
		Entry("a user ARN", "arn:aws:iam::210987654321:user/u", ""),
		Entry("an account ID with eleven digits", "arn:aws:iam::21098765432:role/r", ""),
		Entry("no ARN", "", ""),
	)

	DescribeTable("should validate AWS account IDs",
		func(accountId string, expected bool) {
			Expect(IsValidAwsAccountId(accountId)).To(Equal(expected))
		},
		Entry("twelve digits", "123456789012", true),
		Entry("leading zero", "012345678901", true),
		Entry("eleven digits", "12345678901", false),
		Entry("thirteen digits", "1234567890123", false),
		Entry("number in scientific notation", "1.23456789012e+11", false),
		Entry("with dashes", "1234-5678-9012", false),
		Entry("empty", "", false),
	)

	It("should detect an EKS cluster and take the account ID from the setting", func() {
		Expect(DetectEksCluster(tokenWithIssuer(eksIssuer), "123456789012", operatorArn, logger)).To(Equal(
			&EksCluster{Region: "us-west-2", AccountId: "123456789012"},
		))
	})

	It("should take the account ID from the IAM role of the operator if there is no setting", func() {
		Expect(DetectEksCluster(tokenWithIssuer(eksIssuer), "", operatorArn, logger)).To(Equal(
			&EksCluster{Region: "us-west-2", AccountId: "210987654321"},
		))
	})

	It("should detect an EKS cluster without an account ID", func() {
		Expect(DetectEksCluster(tokenWithIssuer(eksIssuer), "", "", logger)).To(Equal(
			&EksCluster{Region: "us-west-2"},
		))
	})

	It("should accept a token with a trailing newline", func() {
		tokenPath := writeToken(jwt(`{"iss":"`+eksIssuer+`"}`) + "\n")
		Expect(DetectEksCluster(tokenPath, "", "", logger)).To(Equal(&EksCluster{Region: "us-west-2"}))
	})

	It("should not detect EKS when the issuer is not an EKS issuer", func() {
		tokenPath := tokenWithIssuer("https://kubernetes.default.svc.cluster.local")
		Expect(DetectEksCluster(tokenPath, "123456789012", operatorArn, logger)).To(BeNil())
	})

	It("should not detect EKS when there is no token", func() {
		tokenPath := filepath.Join(GinkgoT().TempDir(), "does-not-exist")
		Expect(DetectEksCluster(tokenPath, "123456789012", "", logger)).To(BeNil())
	})

	DescribeTable("should not detect EKS when the token cannot be parsed",
		func(token string) {
			Expect(DetectEksCluster(writeToken(token), "", "", logger)).To(BeNil())
		},
		Entry("empty token", ""),
		Entry("not a JWT", "not-a-jwt"),
		Entry("payload is not base64", "aGVhZGVy.!!!.c2ln"),
		Entry("payload is not JSON", "aGVhZGVy."+base64.RawURLEncoding.EncodeToString([]byte("iss"))+".c2ln"),
		Entry("payload without iss", jwt(`{"sub":"system:serviceaccount:dash0-system:dash0-operator-controller"}`)),
	)
})
