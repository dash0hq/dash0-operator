// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"regexp"

	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

var (
	gkeIssuerPattern = regexp.MustCompile(
		`^https://container\.googleapis\.com/v1/projects/([a-z0-9.:-]+)/locations/([a-z0-9-]+)/clusters/([a-z0-9-]+)$`)
	// gcpLocationPattern matches a region like europe-west1 and a zone like europe-west1-b, and captures the region.
	gcpLocationPattern = regexp.MustCompile(`^([a-z]+-[a-z]+[0-9]+)(?:-[a-z0-9]+)?$`)
)

// GkeCluster holds the Google Cloud facts about the GKE cluster the operator runs in.
type GkeCluster struct {
	// ProjectId is the ID of the Google Cloud project of the cluster.
	ProjectId string
	// Region is the region of the cluster, empty if the location of the cluster is neither a region nor a zone.
	Region string
	// Name is the name of the cluster.
	Name string
}

// DetectGkeCluster checks whether the operator runs on GKE, by reading the issuer from the operator's own service
// account token at tokenPath. Reading the token needs neither an API call nor RBAC permissions. It returns nil if the
// cluster is not a GKE cluster or the token cannot be read.
func DetectGkeCluster(tokenPath string, logger logd.Logger) *GkeCluster {
	gke := gkeClusterFromIssuer(readServiceAccountTokenIssuer(tokenPath, logger))
	if gke != nil {
		logger.Info("The operator is running on GKE.",
			"project ID", gke.ProjectId, "region", gke.Region, "cluster name", gke.Name)
	}
	return gke
}

// gkeClusterFromIssuer returns the cluster from a GKE issuer like
// https://container.googleapis.com/v1/projects/<project-id>/locations/<location>/clusters/<name>, or nil if issuer is
// not a GKE issuer.
func gkeClusterFromIssuer(issuer string) *GkeCluster {
	matches := gkeIssuerPattern.FindStringSubmatch(issuer)
	if matches == nil {
		return nil
	}
	return &GkeCluster{
		ProjectId: matches[1],
		Region:    regionFromGcpLocation(matches[2]),
		Name:      matches[3],
	}
}

// regionFromGcpLocation returns the region of location, which is the location of a GKE cluster: a zone for a zonal
// cluster and a region for a regional cluster. It returns an empty string if location is neither.
func regionFromGcpLocation(location string) string {
	matches := gcpLocationPattern.FindStringSubmatch(location)
	if matches == nil {
		return ""
	}
	return matches[1]
}
