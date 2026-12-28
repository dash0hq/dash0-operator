// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

// ServiceAccountTokenPath is the path of the service account token that Kubernetes mounts into the operator manager.
const ServiceAccountTokenPath = "/var/run/secrets/kubernetes.io/serviceaccount/token" //nolint:gosec // a path, not a credential

// readServiceAccountTokenIssuer returns the issuer of the service account token at tokenPath, or an empty string if the
// token cannot be read.
func readServiceAccountTokenIssuer(tokenPath string, logger logd.Logger) string {
	token, err := os.ReadFile(tokenPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			logger.ErrorAsWarn(err, "cannot read the service account token to detect the managed Kubernetes service")
		}
		return ""
	}
	issuer, err := issuerFromServiceAccountToken(string(token))
	if err != nil {
		logger.ErrorAsWarn(err, "cannot read the issuer from the service account token to detect the managed "+
			"Kubernetes service")
		return ""
	}
	return issuer
}

// issuerFromServiceAccountToken returns the iss claim of a service account token. The signature is not verified,
// the token is the one Kubernetes mounted into this container.
func issuerFromServiceAccountToken(token string) (string, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("the service account token is not a JWT, it has %d parts instead of 3", len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", fmt.Errorf("cannot decode the payload of the service account token: %w", err)
	}
	var claims struct {
		Issuer string `json:"iss"`
	}
	if err = json.Unmarshal(payload, &claims); err != nil {
		return "", fmt.Errorf("cannot parse the payload of the service account token: %w", err)
	}
	return claims.Issuer, nil
}
