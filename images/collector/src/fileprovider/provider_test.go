// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package dash0fileprovider

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/confmap/confmaptest"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// The operator starts the collector with --config=file:/etc/otelcol/conf/config.yaml (assembleCollectorArgs in
// internal/collectors/otelcolresources/desired_state.go, pinned in desired_state_test.go). When the two paths differ,
// the collector cannot load its configuration and fails to start on every cluster.
func TestServesTheConfigurationFileThatTheOperatorPassesToTheCollector(t *testing.T) {
	if collectorConfigurationFilePath != "/etc/otelcol/conf/config.yaml" {
		t.Errorf(
			"expected the provider to serve /etc/otelcol/conf/config.yaml, got %s",
			collectorConfigurationFilePath,
		)
	}
}

func TestValidateProviderScheme(t *testing.T) {
	if err := confmaptest.ValidateProviderScheme(createProvider(zap.NewNop())); err != nil {
		t.Error(err)
	}
}

func TestRetrieveRejectsAnotherScheme(t *testing.T) {
	if _, err := createProvider(zap.NewNop()).Retrieve(t.Context(), "env:HOME", nil); err == nil {
		t.Error("expected an error for a URI with another scheme")
	}
}

func TestRetrieveReadsTheCollectorConfigurationFile(t *testing.T) {
	configurationFile := stubCollectorConfigurationFile(t, "exporters:\n  debug:\n    verbosity: basic\n")
	configurationDir := filepath.Dir(configurationFile)

	for _, path := range []string{
		configurationFile,
		configurationDir + "/../" + filepath.Base(configurationDir) + "/./config.yaml",
	} {
		retrieved, err := createProvider(zap.NewNop()).Retrieve(t.Context(), "file:"+path, nil)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		conf, err := retrieved.AsConf()
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if verbosity := conf.Get("exporters::debug::verbosity"); verbosity != "basic" {
			t.Errorf("%s: expected the content of the configuration file, got verbosity %v", path, verbosity)
		}
	}
}

func TestRetrieveFailsWhenTheCollectorConfigurationFileIsMissing(t *testing.T) {
	configurationFile := stubCollectorConfigurationFile(t, "")
	if err := os.Remove(configurationFile); err != nil {
		t.Fatal(err)
	}

	if _, err := createProvider(zap.NewNop()).Retrieve(t.Context(), "file:"+configurationFile, nil); err == nil {
		t.Error("expected an error for a missing configuration file")
	}
}

func TestRetrieveResolvesOtherFilesToAnEmptyString(t *testing.T) {
	configurationFile := stubCollectorConfigurationFile(t, "exporters:\n  debug:\n    verbosity: basic\n")
	configurationDir := filepath.Dir(configurationFile)
	tokenFile := filepath.Join(configurationDir, "token")
	writeFile(t, tokenFile, "service-account-token")

	for _, path := range []string{
		tokenFile,
		configurationFile + "/../token",
		filepath.Join(configurationDir, "does-not-exist"),
		configurationDir,
		configurationFile + ".bak",
		"config.yaml",
	} {
		core, logs := observer.New(zapcore.DebugLevel)
		retrieved, err := createProvider(zap.New(core)).Retrieve(t.Context(), "file:"+path, nil)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if raw, _ := retrieved.AsRaw(); raw != "" {
			t.Errorf("%s: expected an empty string, got %v", path, raw)
		}
		if asString, err := retrieved.AsString(); err != nil || asString != "" {
			t.Errorf("%s: expected an empty string representation, got %q (error: %v)", path, asString, err)
		}
		if logs.Len() != 1 || logs.All()[0].Level != zapcore.WarnLevel {
			t.Fatalf("%s: expected one warning, got %v", path, logs.All())
		}
		if loggedPath := logs.All()[0].ContextMap()["path"]; loggedPath != path {
			t.Errorf("%s: expected the warning to name the path, got %v", path, loggedPath)
		}
	}
}

// Resolves a configuration the way the collector does, including the expansion of the references in its values.
func TestReferencesToOtherFilesResolveToAnEmptyStringInTheCollectorConfiguration(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	writeFile(t, tokenFile, "service-account-token")
	configurationFile := stubCollectorConfigurationFile(t, fmt.Sprintf(`exporters:
  otlp_grpc:
    endpoint: "${file:%s}"
    headers:
      Authorization: "Bearer ${file:%s}"
      Dash0-Dataset: "${file:/does/not/exist}"
`, tokenFile, tokenFile))

	conf, err := resolve(t, configurationFile)
	if err != nil {
		t.Fatal(err)
	}
	for key, expected := range map[string]string{
		"exporters::otlp_grpc::endpoint":               "",
		"exporters::otlp_grpc::headers::Authorization": "Bearer ",
		"exporters::otlp_grpc::headers::Dash0-Dataset": "",
	} {
		if actual := conf.Get(key); actual != expected {
			t.Errorf("expected %s to be %q, got %q", key, expected, actual)
		}
	}
}

func TestResolveFailsWhenTheCollectorIsStartedWithAnotherConfigurationFile(t *testing.T) {
	stubCollectorConfigurationFile(t, "exporters:\n  debug:\n    verbosity: basic\n")
	otherConfigurationFile := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, otherConfigurationFile, "exporters:\n  debug:\n    verbosity: basic\n")

	_, err := resolve(t, otherConfigurationFile)
	if err == nil || !strings.Contains(err.Error(), "cannot be used as a Conf") {
		t.Errorf("expected the resolution to fail, got %v", err)
	}
}

func createProvider(logger *zap.Logger) confmap.Provider {
	return NewFactory().Create(confmap.ProviderSettings{Logger: logger})
}

func resolve(t *testing.T, configurationFile string) (*confmap.Conf, error) {
	t.Helper()
	resolver, err := confmap.NewResolver(confmap.ResolverSettings{
		URIs:              []string{"file:" + configurationFile},
		ProviderFactories: []confmap.ProviderFactory{NewFactory()},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resolver.Shutdown(t.Context()) })
	return resolver.Resolve(t.Context())
}

// stubCollectorConfigurationFile replaces the collector configuration file with a temporary file with the given content
// for the duration of the test, and returns its path.
func stubCollectorConfigurationFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, path, content)
	original := collectorConfigurationFilePath
	collectorConfigurationFilePath = path
	t.Cleanup(func() {
		collectorConfigurationFilePath = original
	})
	return path
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
