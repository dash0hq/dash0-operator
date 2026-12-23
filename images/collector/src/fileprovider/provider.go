// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Package dash0fileprovider provides a replacement for the collector's file provider
// (go.opentelemetry.io/collector/confmap/provider/fileprovider) that only serves the collector configuration file.
//
// The operator renders strings from Dash0Monitoring resources and from the operator configuration (export headers,
// endpoints, datasets, filters, transforms etc.) into the collector configuration, and the collector expands
// ${file:...} references in all of them. With the upstream provider, such a reference reads any file the collector can
// read, for example the collector's service account token. This provider resolves every path other than the collector
// configuration file to an empty string instead. As a side effect, a reference to a file that does not exist no longer
// aborts the resolution of the whole configuration.
//
// This provider is wired into the collector build via the "providers" section of the OpenTelemetry Collector Builder
// config (images/collector/src/builder/config.yaml).
package dash0fileprovider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.opentelemetry.io/collector/confmap"
	"go.uber.org/zap"
)

const schemeName = "file"

// collectorConfigurationFilePath is the only file this provider serves. It has to match the --config argument that
// the operator passes to the collector (collectorConfigurationFilePath in
// internal/collectors/otelcolresources/desired_state.go), otherwise the collector cannot load its configuration.
// It is a variable so that tests can replace it.
var collectorConfigurationFilePath = "/etc/otelcol/conf/config.yaml"

type provider struct {
	logger *zap.Logger
}

// NewFactory returns a factory for a confmap.Provider with the scheme "file", which reads the collector configuration
// file and resolves every other path to an empty string.
func NewFactory() confmap.ProviderFactory {
	return confmap.NewProviderFactory(newProvider)
}

func newProvider(settings confmap.ProviderSettings) confmap.Provider {
	return &provider{
		logger: settings.Logger,
	}
}

func (p *provider) Retrieve(_ context.Context, uri string, _ confmap.WatcherFunc) (*confmap.Retrieved, error) {
	if !strings.HasPrefix(uri, schemeName+":") {
		return nil, fmt.Errorf("%q uri is not supported by %q provider", uri, schemeName)
	}

	path := uri[len(schemeName)+1:]
	if filepath.Clean(path) != collectorConfigurationFilePath {
		p.logger.Warn(
			"The file provider only reads the collector configuration file, the file URI resolves to an empty string.",
			zap.String("path", path),
		)
		return confmap.NewRetrieved("")
	}

	content, err := os.ReadFile(collectorConfigurationFilePath)
	if err != nil {
		return nil, fmt.Errorf("unable to read the file %v: %w", uri, err)
	}
	return confmap.NewRetrievedFromYAML(content)
}

func (*provider) Scheme() string {
	return schemeName
}

func (*provider) Shutdown(context.Context) error {
	return nil
}
