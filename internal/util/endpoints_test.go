// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"testing"

	dash0common "github.com/dash0hq/dash0-operator/api/operator/common"
)

func TestDeriveDecisionMakerEndpoint(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "standard Dash0 ingress endpoint",
			input:    "ingress.eu-central-1.aws.dash0.com:4317",
			expected: "decision-maker.eu-central-1.aws.dash0.com:443",
		},
		{
			name:     "no ingress prefix",
			input:    "custom-endpoint.example.com:4317",
			expected: "custom-endpoint.example.com:443",
		},
		{
			name:     "no port 4317",
			input:    "ingress.dash0.com:443",
			expected: "decision-maker.dash0.com:443",
		},
		{
			name:     "neither ingress prefix nor port 4317",
			input:    "some-host.example.com:9090",
			expected: "some-host.example.com:9090",
		},
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := DeriveDecisionMakerEndpoint(tt.input)
			if result != tt.expected {
				t.Errorf("DeriveDecisionMakerEndpoint(%q) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}

func TestDeriveDash0ApiEndpoint(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "standard Dash0 ingress endpoint",
			input:    "ingress.eu-central-1.aws.dash0.com:4317",
			expected: "https://api.eu-central-1.aws.dash0.com",
		},
		{
			name:     "ingress endpoint with scheme",
			input:    "https://ingress.eu-west-1.aws.dash0.com:4317",
			expected: "https://api.eu-west-1.aws.dash0.com",
		},
		{
			name:     "ingress endpoint with dns resolver scheme",
			input:    "dns:///ingress.eu-west-1.aws.dash0.com:4317",
			expected: "https://api.eu-west-1.aws.dash0.com",
		},
		{
			name:     "ingress endpoint without port",
			input:    "ingress.us-west-2.aws.dash0.com",
			expected: "https://api.us-west-2.aws.dash0.com",
		},
		{
			name:     "ingress endpoint with path",
			input:    "https://ingress.dash0.com:443/v1/traces",
			expected: "https://api.dash0.com",
		},
		{
			name:     "no ingress prefix",
			input:    "custom-endpoint.example.com:4317",
			expected: "",
		},
		{
			name:     "ingress in the middle of the host",
			input:    "my-ingress.example.com:4317",
			expected: "",
		},
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := DeriveDash0ApiEndpoint(tt.input)
			if result != tt.expected {
				t.Errorf("DeriveDash0ApiEndpoint(%q) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}

func TestDash0ApiEndpointForExport(t *testing.T) {
	tests := []struct {
		name        string
		dash0Export *dash0common.Dash0Configuration
		expected    string
	}{
		{
			name:        "nil export",
			dash0Export: nil,
			expected:    "",
		},
		{
			name: "deprecated apiEndpoint takes precedence over the derived endpoint",
			dash0Export: &dash0common.Dash0Configuration{
				Endpoint:    "ingress.eu-west-1.aws.dash0.com:4317",
				ApiEndpoint: "https://api.custom.example.com/",
			},
			expected: "https://api.custom.example.com",
		},
		{
			name: "derived from the ingress endpoint",
			dash0Export: &dash0common.Dash0Configuration{
				Endpoint: "ingress.eu-west-1.aws.dash0.com:4317",
			},
			expected: "https://api.eu-west-1.aws.dash0.com",
		},
		{
			name: "non-standard ingress endpoint",
			dash0Export: &dash0common.Dash0Configuration{
				Endpoint: "otlp-proxy.example.com:4317",
			},
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Dash0ApiEndpointForExport(tt.dash0Export)
			if result != tt.expected {
				t.Errorf("Dash0ApiEndpointForExport(%+v) = %q, want %q", tt.dash0Export, result, tt.expected)
			}
		})
	}
}
