// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"regexp"

	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

var (
	eksOidcIssuerPattern = regexp.MustCompile(`^https://oidc\.eks\.([a-z0-9-]+)\.amazonaws\.com(?:\.cn)?/id/[0-9A-Za-z]+$`)
	awsAccountIdPattern  = regexp.MustCompile(`^[0-9]{12}$`)
	iamRoleArnPattern    = regexp.MustCompile(`^arn:aws(?:-[a-z]+)*:iam::([0-9]{12}):role/.+$`)
)

// EksCluster holds the AWS facts about the EKS cluster the operator runs in.
type EksCluster struct {
	// Region is the AWS region of the cluster, taken from its OIDC issuer.
	Region string
	// AccountId is the AWS account ID of the cluster, empty if it is unknown.
	AccountId string
}

// IsValidAwsAccountId reports whether accountId has the format of an AWS account ID, twelve digits.
func IsValidAwsAccountId(accountId string) bool {
	return awsAccountIdPattern.MatchString(accountId)
}

// DetectEksCluster checks whether the operator runs on EKS, by reading the OIDC issuer from the operator's own service
// account token at tokenPath. Reading the token needs neither an API call nor RBAC permissions. It returns nil if the
// cluster is not an EKS cluster or the token cannot be read. The account ID is accountIdSetting if set, otherwise it is
// taken from roleArn, the ARN of the IAM role of the operator manager (IRSA), if that is set.
func DetectEksCluster(tokenPath string, accountIdSetting string, roleArn string, logger logd.Logger) *EksCluster {
	region := eksRegionFromIssuer(readServiceAccountTokenIssuer(tokenPath, logger))
	if region == "" {
		if accountIdSetting != "" {
			logger.Warn("The AWS account ID setting is ignored, since the operator is not running on EKS.")
		}
		return nil
	}
	accountId := accountIdSetting
	if accountId == "" {
		accountId = accountIdFromIamRoleArn(roleArn)
	}
	logger.Info("The operator is running on EKS.", "region", region, "account ID", accountId)
	return &EksCluster{
		Region:    region,
		AccountId: accountId,
	}
}

// eksRegionFromIssuer returns the AWS region from an EKS OIDC issuer like
// https://oidc.eks.us-west-2.amazonaws.com/id/<id>, or an empty string if issuer is not an EKS OIDC issuer.
func eksRegionFromIssuer(issuer string) string {
	matches := eksOidcIssuerPattern.FindStringSubmatch(issuer)
	if matches == nil {
		return ""
	}
	return matches[1]
}

// accountIdFromIamRoleArn returns the account ID from the ARN of an IAM role, or an empty string if roleArn is not the
// ARN of an IAM role.
func accountIdFromIamRoleArn(roleArn string) string {
	matches := iamRoleArnPattern.FindStringSubmatch(roleArn)
	if matches == nil {
		return ""
	}
	return matches[1]
}
