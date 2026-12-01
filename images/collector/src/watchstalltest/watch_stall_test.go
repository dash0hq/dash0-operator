// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Package watchstalltest checks that the k8s_events receiver and the k8s_objects receiver in watch mode recover from a
// watch that the API server keeps ending for a stale resourceVersion, see
// https://github.com/open-telemetry/opentelemetry-collector-contrib/issues/51982. The receivers are built against the
// patched copy of internal/k8sinventory in ../k8sinventory, the same way the collector image is.
package watchstalltest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-telemetry/opentelemetry-collector-contrib/receiver/k8seventsreceiver"
	"github.com/open-telemetry/opentelemetry-collector-contrib/receiver/k8sobjectsreceiver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver"
	"go.opentelemetry.io/collector/receiver/receivertest"
)

const (
	// The watch observer re-lists after 60 watch restarts without progress, and client-go's RetryWatcher restarts the
	// watch about once per second, so recovering from an in-band error takes a bit more than a minute.
	recoveryTimeout = 3 * time.Minute
)

var fakeServer *fakeAPIServer

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	fakeServer = newFakeAPIServer()
	defer fakeServer.server.Close()

	kubeconfigDir, err := os.MkdirTemp("", "watchstalltest")
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot create a directory for the kubeconfig: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(kubeconfigDir) }()
	kubeconfigPath := filepath.Join(kubeconfigDir, "kubeconfig")
	kubeconfig := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: fake
  cluster:
    server: %s
users:
- name: fake
  user: {}
contexts:
- name: fake
  context:
    cluster: fake
    user: fake
current-context: fake
`, fakeServer.server.URL)
	if err = os.WriteFile(kubeconfigPath, []byte(kubeconfig), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "cannot write the kubeconfig: %v\n", err)
		return 1
	}
	if err = os.Setenv("KUBECONFIG", kubeconfigPath); err != nil {
		fmt.Fprintf(os.Stderr, "cannot set KUBECONFIG: %v\n", err)
		return 1
	}
	return m.Run()
}

var stallModes = []stallMode{stallModeInBandInternalError, stallModeSynchronousGone}

func TestK8sEventsReceiverRecoversFromStalledWatch(t *testing.T) {
	t.Parallel()
	for _, mode := range stallModes {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			namespace := "events-" + string(mode)
			fakeServer.setStallMode(namespace, mode)
			sink := startReceiver(t, k8seventsreceiver.NewFactory(), map[string]any{
				"auth_type":  "kubeConfig",
				"namespaces": []any{namespace},
			})
			verifyRecovery(t, sink, "events", namespace)
		})
	}
}

func TestK8sObjectsReceiverRecoversFromStalledWatch(t *testing.T) {
	t.Parallel()
	for _, mode := range stallModes {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			namespace := "objects-" + string(mode)
			fakeServer.setStallMode(namespace, mode)
			sink := startReceiver(t, k8sobjectsreceiver.NewFactory(), map[string]any{
				"auth_type": "kubeConfig",
				"objects": []any{
					map[string]any{"name": "pods", "mode": "watch", "namespaces": []any{namespace}},
				},
			})
			verifyRecovery(t, sink, "pods", namespace)
		})
	}
}

func startReceiver(t *testing.T, factory receiver.Factory, config map[string]any) *consumertest.LogsSink {
	t.Helper()
	cfg := factory.CreateDefaultConfig()
	require.NoError(t, confmap.NewFromStringMap(config).Unmarshal(cfg))
	require.NoError(t, confmap.Validate(cfg))

	sink := new(consumertest.LogsSink)
	rcv, err := factory.CreateLogs(t.Context(), receivertest.NewNopSettings(factory.Type()), cfg, sink)
	require.NoError(t, err)
	require.NoError(t, rcv.Start(t.Context(), componenttest.NewNopHost()))
	t.Cleanup(func() {
		require.NoError(t, rcv.Shutdown(context.Background()))
	})
	return sink
}

func verifyRecovery(t *testing.T, sink *consumertest.LogsSink, resource, namespace string) {
	t.Helper()
	require.Eventually(t, func() bool {
		return sinkContains(sink, beforeStallObjectName)
	}, 30*time.Second, 100*time.Millisecond, "the receiver did not deliver the object from the first watch")
	require.Eventually(t, func() bool {
		return fakeServer.staleWatchCount(resource, namespace) > 0
	}, 30*time.Second, 100*time.Millisecond, "the receiver did not watch from the stale resourceVersion")

	if !assert.Eventually(t, func() bool {
		return sinkContains(sink, recoveryObjectName)
	}, recoveryTimeout, 500*time.Millisecond) {
		t.Fatalf("the receiver did not recover from the stalled watch: it tried to watch from the stale "+
			"resourceVersion %d times, but did not list again", fakeServer.staleWatchCount(resource, namespace))
	}
}

func sinkContains(sink *consumertest.LogsSink, name string) bool {
	for _, logs := range sink.AllLogs() {
		for _, resourceLogs := range logs.ResourceLogs().All() {
			for _, scopeLogs := range resourceLogs.ScopeLogs().All() {
				for _, record := range scopeLogs.LogRecords().All() {
					if strings.Contains(record.Body().AsString(), name) {
						return true
					}
				}
			}
		}
	}
	return false
}
