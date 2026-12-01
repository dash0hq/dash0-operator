// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"net"
	"strings"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
)

// DeriveDecisionMakerEndpoint transforms a Dash0 ingress endpoint into the corresponding Decision Maker endpoint.
func DeriveDecisionMakerEndpoint(ingressEndpoint string) string {
	endpoint := strings.Replace(ingressEndpoint, "ingress.", "decision-maker.", 1)
	endpoint = strings.Replace(endpoint, ":4317", ":443", 1)
	return endpoint
}

// DeriveDash0ApiEndpoint transforms a Dash0 ingress endpoint (e.g. ingress.eu-west-1.aws.dash0.com:4317) into the
// corresponding Dash0 API endpoint (e.g. https://api.eu-west-1.aws.dash0.com). It returns an empty string if the host
// of the ingress endpoint does not start with "ingress.".
func DeriveDash0ApiEndpoint(ingressEndpoint string) string {
	host := ingressEndpoint
	if _, afterScheme, found := strings.Cut(host, "://"); found {
		host = afterScheme
	}
	host = strings.TrimLeft(host, "/")
	host, _, _ = strings.Cut(host, "/")
	if hostWithoutPort, _, err := net.SplitHostPort(host); err == nil {
		host = hostWithoutPort
	}
	regionalDomain, found := strings.CutPrefix(host, "ingress.")
	if !found || regionalDomain == "" {
		return ""
	}
	return "https://api." + regionalDomain
}

// Dash0ApiEndpointForExport returns the Dash0 API endpoint that belongs to the given Dash0 export, that is, the API
// endpoint of the same Dash0 organization and region, to be used with the export's authorization: the deprecated
// apiEndpoint of the export if it is set, otherwise the endpoint derived from the export's ingress endpoint (see
// DeriveDash0ApiEndpoint). The result has no trailing slash.
func Dash0ApiEndpointForExport(dash0Export *dash0common.Dash0Configuration) string {
	if dash0Export == nil {
		return ""
	}
	//nolint:staticcheck
	if dash0Export.ApiEndpoint != "" {
		//nolint:staticcheck
		return strings.TrimSuffix(dash0Export.ApiEndpoint, "/")
	}
	return DeriveDash0ApiEndpoint(dash0Export.Endpoint)
}
