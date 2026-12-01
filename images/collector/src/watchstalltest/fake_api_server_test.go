// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package watchstalltest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

type stallMode string

const (
	// stallModeInBandInternalError answers a watch from the stale resourceVersion with an in-band ERROR event with
	// code 500, which is what an API server backed by k8s-dqlite returns for a compacted revision.
	stallModeInBandInternalError stallMode = "in-band-500"
	// stallModeSynchronousGone fails a watch from the stale resourceVersion with an HTTP 410 response before the watch
	// stream starts.
	stallModeSynchronousGone stallMode = "synchronous-410"

	initialListResourceVersion = "100"
	staleResourceVersion       = "200"
	relistResourceVersion      = "300"
	recoveryResourceVersion    = "301"

	beforeStallObjectName = "before-stall"
	recoveryObjectName    = "after-recovery"
)

// fakeAPIServer is a minimal Kubernetes API server for the core/v1 resources pods and events. For each resource and
// namespace, it puts a watch observer into the state from
// https://github.com/open-telemetry/opentelemetry-collector-contrib/issues/51982:
//   - A list returns initialListResourceVersion.
//   - A watch from any resourceVersion other than the ones below delivers one object with staleResourceVersion and
//     then ends the watch stream, so the watcher resumes from staleResourceVersion.
//   - A watch from staleResourceVersion fails according to the stall mode of the namespace, every time.
//   - After a watch from staleResourceVersion has failed, a list returns relistResourceVersion, and a watch from there
//     delivers one object with recoveryResourceVersion. So only a watcher that lists again recovers.
type fakeAPIServer struct {
	server *httptest.Server

	mu           sync.Mutex
	stallModes   map[string]stallMode
	staleWatches map[string]int
}

func newFakeAPIServer() *fakeAPIServer {
	f := &fakeAPIServer{
		stallModes:   map[string]stallMode{},
		staleWatches: map[string]int{},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	return f
}

func (f *fakeAPIServer) setStallMode(namespace string, mode stallMode) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stallModes[namespace] = mode
}

// staleWatchCount returns how often a watch from the stale resourceVersion has been rejected for the given resource
// and namespace.
func (f *fakeAPIServer) staleWatchCount(resource, namespace string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.staleWatches[resource+"/"+namespace]
}

func (f *fakeAPIServer) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api":
		writeJSON(w, http.StatusOK, map[string]any{
			"kind":     "APIVersions",
			"versions": []string{"v1"},
			"serverAddressByClientCIDRs": []map[string]any{
				{"clientCIDR": "0.0.0.0/0", "serverAddress": r.Host},
			},
		})
		return
	case "/apis":
		writeJSON(w, http.StatusOK, map[string]any{"kind": "APIGroupList", "apiVersion": "v1", "groups": []any{}})
		return
	case "/api/v1":
		writeJSON(w, http.StatusOK, map[string]any{
			"kind":         "APIResourceList",
			"apiVersion":   "v1",
			"groupVersion": "v1",
			"resources": []map[string]any{
				{"name": "pods", "singularName": "pod", "namespaced": true, "kind": "Pod",
					"verbs": []string{"get", "list", "watch"}},
				{"name": "events", "singularName": "event", "namespaced": true, "kind": "Event",
					"verbs": []string{"get", "list", "watch"}},
			},
		})
		return
	}

	// /api/v1/namespaces/<namespace>/<resource>
	segments := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/api/v1/namespaces/") || len(segments) != 2 ||
		(segments[1] != "pods" && segments[1] != "events") {
		writeStatus(w, http.StatusNotFound, "NotFound", fmt.Sprintf("unexpected path %s", r.URL.Path))
		return
	}
	namespace, resource := segments[0], segments[1]
	key := resource + "/" + namespace

	query := r.URL.Query()
	if query.Get("watch") != "true" && query.Get("watch") != "1" {
		f.mu.Lock()
		resourceVersion := initialListResourceVersion
		if f.staleWatches[key] > 0 {
			resourceVersion = relistResourceVersion
		}
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"kind":       listKind(resource),
			"apiVersion": "v1",
			"metadata":   map[string]any{"resourceVersion": resourceVersion},
			"items":      []any{},
		})
		return
	}

	switch query.Get("resourceVersion") {
	case staleResourceVersion:
		f.mu.Lock()
		f.staleWatches[key]++
		mode := f.stallModes[namespace]
		f.mu.Unlock()
		if mode == stallModeSynchronousGone {
			writeStatus(w, http.StatusGone, "Expired",
				fmt.Sprintf("too old resource version: %s (%s)", staleResourceVersion, relistResourceVersion))
			return
		}
		startWatchStream(w)
		writeWatchEvent(w, "ERROR", status(http.StatusInternalServerError, "InternalError",
			"Internal error occurred: rpc error: code = OutOfRange desc = etcdserver: mvcc: required revision has "+
				"been compacted"))
	case relistResourceVersion:
		startWatchStream(w)
		writeWatchEvent(w, "ADDED", object(resource, namespace, recoveryObjectName, recoveryResourceVersion))
		<-r.Context().Done()
	default:
		startWatchStream(w)
		writeWatchEvent(w, "ADDED", object(resource, namespace, beforeStallObjectName, staleResourceVersion))
	}
}

func listKind(resource string) string {
	if resource == "pods" {
		return "PodList"
	}
	return "EventList"
}

func object(resource, namespace, name, resourceVersion string) map[string]any {
	metadata := map[string]any{
		"name":            name,
		"namespace":       namespace,
		"uid":             fmt.Sprintf("%s-%s-%s", resource, namespace, name),
		"resourceVersion": resourceVersion,
	}
	if resource == "pods" {
		return map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": metadata}
	}
	return map[string]any{
		"apiVersion":         "v1",
		"kind":               "Event",
		"metadata":           metadata,
		"involvedObject":     map[string]any{"apiVersion": "v1", "kind": "Pod", "name": "pod", "namespace": namespace},
		"reason":             "Test",
		"message":            name,
		"type":               "Normal",
		"action":             "Test",
		"reportingComponent": "watchstalltest",
		"reportingInstance":  "watchstalltest",
		// The k8s_events receiver drops events that are older than the receiver.
		"eventTime": time.Now().UTC().Format("2006-01-02T15:04:05.000000Z07:00"),
	}
}

func status(code int, reason, message string) map[string]any {
	return map[string]any{
		"kind":       "Status",
		"apiVersion": "v1",
		"metadata":   map[string]any{},
		"status":     "Failure",
		"message":    message,
		"reason":     reason,
		"code":       code,
	}
}

func writeStatus(w http.ResponseWriter, code int, reason, message string) {
	writeJSON(w, code, status(code, reason, message))
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func startWatchStream(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()
}

func writeWatchEvent(w http.ResponseWriter, eventType string, obj map[string]any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"type": eventType, "object": obj})
	w.(http.Flusher).Flush()
}
