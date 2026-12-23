// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package grpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dash0hq/dash0-operator/images/kubectl-connector/kubectl"
	pb "github.com/dash0hq/dash0-operator/images/kubectl-connector/proto"
)

func TestResolveAuthToken(t *testing.T) {
	logger := discardLogger()
	t.Setenv(authTokenEnvVarName, "agent0-connector-auth-token")

	token := resolveAuthToken(logger)

	if token != "agent0-connector-auth-token" {
		t.Errorf("expected the auth token to be read from the environment variable, got %q", token)
	}
}

func TestResolveServerAddress(t *testing.T) {
	logger := discardLogger()

	tests := []struct {
		name     string
		value    string
		expected string
	}{
		{
			name:     "keeps a plain host and port",
			value:    "outbound-connector.eu-west-1.aws.dash0.com:4317",
			expected: "outbound-connector.eu-west-1.aws.dash0.com:4317",
		},
		{
			name:     "removes an https prefix",
			value:    "https://outbound-connector.eu-west-1.aws.dash0.com:4317",
			expected: "outbound-connector.eu-west-1.aws.dash0.com:4317",
		},
		{
			name:     "removes an http prefix",
			value:    "http://host.docker.internal:8022",
			expected: "host.docker.internal:8022",
		},
		{
			name:     "removes a prefix written in upper case",
			value:    "HTTPS://outbound-connector.eu-west-1.aws.dash0.com",
			expected: "outbound-connector.eu-west-1.aws.dash0.com",
		},
		{
			name:     "removes a trailing slash",
			value:    "https://outbound-connector.eu-west-1.aws.dash0.com:443/",
			expected: "outbound-connector.eu-west-1.aws.dash0.com:443",
		},
		{
			name:     "removes a path, a query and a fragment",
			value:    "https://outbound-connector.eu-west-1.aws.dash0.com:443/v1/commands?foo=bar#baz",
			expected: "outbound-connector.eu-west-1.aws.dash0.com:443",
		},
		{
			name:     "keeps a gRPC target with a scheme of its own",
			value:    "dns:///outbound-connector.eu-west-1.aws.dash0.com:443",
			expected: "dns:///outbound-connector.eu-west-1.aws.dash0.com:443",
		},
		{
			name:     "keeps a host that merely starts with the letters of a prefix",
			value:    "https-endpoint.dash0.com:443",
			expected: "https-endpoint.dash0.com:443",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(serverAddressEnvVarName, test.value)
			if serverAddress := resolveServerAddress(logger); serverAddress != test.expected {
				t.Errorf("expected the server address %q to resolve to %q, got %q", test.value, test.expected, serverAddress)
			}
		})
	}
}

func TestResolveClientID(t *testing.T) {
	logger := discardLogger()

	t.Run("uses the cluster UID environment variable when set", func(t *testing.T) {
		t.Setenv(clusterUidEnvVarName, "test-cluster-uid")
		if clientID := resolveClientID(logger); clientID != "test-cluster-uid" {
			t.Errorf("expected the client ID to be the cluster UID, got %q", clientID)
		}
	})
}

func TestGetEnv(t *testing.T) {
	t.Run("falls back to the name that operator versions before the rename use", func(t *testing.T) {
		t.Setenv("DASH0_AGENT0_CONNECTOR_AUTH_TOKEN", "legacy-token")
		if value := getEnv(authTokenEnvVarName); value != "legacy-token" {
			t.Errorf("expected the value of DASH0_AGENT0_CONNECTOR_AUTH_TOKEN, got %q", value)
		}
	})

	t.Run("prefers the new name when both are set", func(t *testing.T) {
		t.Setenv("DASH0_AGENT0_CONNECTOR_AUTH_TOKEN", "legacy-token")
		t.Setenv("DASH0_KUBECTL_CONNECTOR_AUTH_TOKEN", "token")
		if value := getEnv(authTokenEnvVarName); value != "token" {
			t.Errorf("expected the value of DASH0_KUBECTL_CONNECTOR_AUTH_TOKEN, got %q", value)
		}
	})
}

func TestResolveKubectlTmpDir(t *testing.T) {
	logger := discardLogger()
	t.Setenv(kubectl.KubectlTmpEnvVarName, "/var/cache/kubectl")

	if tmpDir := resolveKubectlTmpDir(logger); tmpDir != "/var/cache/kubectl" {
		t.Errorf("expected the tmp dir to be read from the environment variable, got %q", tmpDir)
	}
}

func TestResolveTransportCredentials(t *testing.T) {
	logger := discardLogger()

	t.Run("uses TLS by default", func(t *testing.T) {
		t.Setenv(insecureEnvVarName, "")
		creds := resolveTransportCredentials(logger)
		if proto := creds.Info().SecurityProtocol; proto != "tls" {
			t.Errorf("expected TLS transport credentials, got security protocol %q", proto)
		}
	})

	t.Run("uses plaintext when the insecure flag is set", func(t *testing.T) {
		t.Setenv(insecureEnvVarName, "true")
		creds := resolveTransportCredentials(logger)
		if proto := creds.Info().SecurityProtocol; proto != "insecure" {
			t.Errorf("expected insecure transport credentials, got security protocol %q", proto)
		}
	})
}

func TestNextReconnectDelay(t *testing.T) {
	if got := nextReconnectDelay(initialReconnectDelay); got != 2*initialReconnectDelay {
		t.Errorf("expected the delay to double, got %s", got)
	}
	if got := nextReconnectDelay(maxReconnectDelay); got != maxReconnectDelay {
		t.Errorf("expected the delay to be capped at %s, got %s", maxReconnectDelay, got)
	}
	if got := nextReconnectDelay(maxReconnectDelay / 2); got != maxReconnectDelay {
		t.Errorf("expected doubling past the cap to clamp to %s, got %s", maxReconnectDelay, got)
	}
}

func TestJitter(t *testing.T) {
	const d = 10 * time.Second
	for range 1000 {
		got := jitter(d)
		if got < d-d/5 || got > d {
			t.Fatalf("jittered delay %s is outside the expected range [%s, %s]", got, d-d/5, d)
		}
	}
	// A delay too small to jitter is returned unchanged.
	if got := jitter(2); got != 2 {
		t.Errorf("expected a sub-divisible delay to be returned unchanged, got %s", got)
	}
}

// fakeStream is an in-memory commandRequestStream for testing listenToCommandRequests. It yields the queued requests in
// order, then returns recvErr (defaulting to io.EOF), and records every response sent back.
type fakeStream struct {
	requests []*pb.CommandRequest
	recvErr  error
	sendErr  error

	// recvGate, when set, holds Recv once all queued requests have been yielded, until the channel is closed. This
	// keeps the receive loop running while a test inspects what has been sent so far.
	recvGate chan struct{}

	// sentSignal, when set, receives every response that was sent, so that a test can wait for one instead of polling.
	// It has to be buffered for as many responses as the test expects.
	sentSignal chan *pb.CommandResponse

	// sendDelay makes every Send take at least this long, which widens the window in which a concurrent Send call would
	// be detected.
	sendDelay time.Duration

	// sending is set while a Send call is in progress, concurrentSend is set when Send has been called while another
	// call was still in progress. A gRPC stream does not support that.
	sending        atomic.Bool
	concurrentSend atomic.Bool

	// idx is only accessed by Recv, which listenToCommandRequests calls from a single goroutine.
	idx int

	mu   sync.Mutex
	sent []*pb.CommandResponse
}

func (f *fakeStream) Recv() (*pb.CommandRequest, error) {
	if f.idx < len(f.requests) {
		req := f.requests[f.idx]
		f.idx++
		return req, nil
	}
	if f.recvGate != nil {
		<-f.recvGate
	}
	if f.recvErr != nil {
		return nil, f.recvErr
	}
	return nil, io.EOF
}

func (f *fakeStream) Send(resp *pb.CommandResponse) error {
	if !f.sending.CompareAndSwap(false, true) {
		f.concurrentSend.Store(true)
	}
	defer f.sending.Store(false)
	time.Sleep(f.sendDelay)

	if f.sendErr != nil {
		return f.sendErr
	}
	f.mu.Lock()
	f.sent = append(f.sent, resp)
	f.mu.Unlock()
	if f.sentSignal != nil {
		f.sentSignal <- resp
	}
	return nil
}

// sentResponses returns a copy of the responses sent so far, safe to read while the sender is still running.
func (f *fakeStream) sentResponses() []*pb.CommandResponse {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}

// awaitSend returns the next response that is sent, and fails the test if none is sent in time.
func (f *fakeStream) awaitSend(t *testing.T) *pb.CommandResponse {
	t.Helper()
	select {
	case resp := <-f.sentSignal:
		return resp
	case <-time.After(testTimeout):
		t.Fatal("timed out waiting for a response to be sent")
		return nil
	}
}

// testTimeout bounds every wait in the concurrency tests, so that a hang fails the test instead of the suite.
const testTimeout = 10 * time.Second

// awaitListenResult returns the error listenToCommandRequests returned, and fails the test if it does not return in
// time.
func awaitListenResult(t *testing.T, listenDone <-chan error) error {
	t.Helper()
	select {
	case err := <-listenDone:
		return err
	case <-time.After(testTimeout):
		t.Fatal("timed out waiting for listenToCommandRequests to return")
		return nil
	}
}

// listen runs listenToCommandRequests and returns its error, failing the test if it does not return within testTimeout
// rather than hanging the whole suite on a deadlock.
func listen(
	t *testing.T,
	logger *slog.Logger,
	stream commandRequestStream,
	maxConcurrentCommands int,
	execute commandExecutor,
) error {
	t.Helper()
	listenDone := startListening(logger, stream, maxConcurrentCommands, execute)
	return awaitListenResult(t, listenDone)
}

// startListening runs listenToCommandRequests in the background and returns the channel on which it reports its error,
// for the tests that have to interact with the stream while it is running.
func startListening(
	logger *slog.Logger,
	stream commandRequestStream,
	maxConcurrentCommands int,
	execute commandExecutor,
) <-chan error {
	return startListeningWithContext(context.Background(), logger, stream, maxConcurrentCommands, execute)
}

// startListeningWithContext is startListening for the tests that have to cancel the context of
// listenToCommandRequests.
func startListeningWithContext(
	ctx context.Context,
	logger *slog.Logger,
	stream commandRequestStream,
	maxConcurrentCommands int,
	execute commandExecutor,
) <-chan error {
	return startListeningWithHeartbeatInterval(
		ctx,
		logger,
		stream,
		maxConcurrentCommands,
		execute,
		defaultHeartbeatInterval,
	)
}

// startListeningWithHeartbeatInterval is startListeningWithContext for the tests that need heartbeats to be sent
// within the test's runtime.
func startListeningWithHeartbeatInterval(
	ctx context.Context,
	logger *slog.Logger,
	stream commandRequestStream,
	maxConcurrentCommands int,
	execute commandExecutor,
	heartbeatInterval time.Duration,
) <-chan error {
	listenDone := make(chan error, 1)
	go func() {
		subscriber := &Subscriber{
			kubectlTmpDir:          "/tmp",
			maxConcurrentCommands:  maxConcurrentCommands,
			allowedKubectlCommands: allowOnlyGet(),
			execute:                execute,
			heartbeatInterval:      heartbeatInterval,
		}
		listenDone <- subscriber.listenToCommandRequests(ctx, logger, stream)
	}()
	return listenDone
}

// requestIDs returns the request IDs of the given responses, sorted, so that a test can assert on them without
// depending on the order in which the workers finished.
func requestIDs(responses []*pb.CommandResponse) []string {
	ids := make([]string, 0, len(responses))
	for _, resp := range responses {
		ids = append(ids, resp.GetRequestId())
	}
	slices.Sort(ids)
	return ids
}

func TestListenToCommandRequests(t *testing.T) {
	logger := discardLogger()

	t.Run("executes a request and sends back the response, then returns nil on a clean close", func(t *testing.T) {
		// A non-kubectl command is rejected by validation, so no kubectl binary is needed for this test.
		stream := &fakeStream{requests: []*pb.CommandRequest{
			{RequestId: "req-1", Command: "not-kubectl", Arguments: []string{"get"}},
		}}

		if err := listen(t, logger, stream, defaultMaxConcurrentCommands, kubectl.ExecuteCommandRequest); err != nil {
			t.Fatalf("expected a nil error on clean stream close, got %v", err)
		}
		sent := stream.sentResponses()
		if len(sent) != 1 {
			t.Fatalf("expected exactly one response to be sent, got %d", len(sent))
		}
		if sent[0].GetRequestId() != "req-1" {
			t.Errorf("expected the response to echo the request ID, got %q", sent[0].GetRequestId())
		}
		if sent[0].GetExitCode() != 1 {
			t.Errorf("expected the rejected exit code %d, got %d", 1, sent[0].GetExitCode())
		}
	})

	t.Run("returns a wrapped error on a non-EOF receive failure", func(t *testing.T) {
		recvErr := errors.New("connection reset")
		stream := &fakeStream{recvErr: recvErr}

		err := listen(t, logger, stream, defaultMaxConcurrentCommands, kubectl.ExecuteCommandRequest)
		if err == nil {
			t.Fatal("expected an error on a receive failure, got nil")
		}
		if !errors.Is(err, recvErr) {
			t.Errorf("expected the receive error to be wrapped, got %v", err)
		}
	})

	t.Run("returns a wrapped error when sending the response fails", func(t *testing.T) {
		sendErr := errors.New("broken pipe")
		stream := &fakeStream{
			requests: []*pb.CommandRequest{{RequestId: "req-1", Command: "not-kubectl"}},
			sendErr:  sendErr,
		}

		err := listen(t, logger, stream, defaultMaxConcurrentCommands, kubectl.ExecuteCommandRequest)
		if err == nil {
			t.Fatal("expected an error on a send failure, got nil")
		}
		if !errors.Is(err, sendErr) {
			t.Errorf("expected the send error to be wrapped, got %v", err)
		}
	})

	t.Run("answers the requests behind a slow command while it is still running", func(t *testing.T) {
		slowStarted := make(chan struct{})
		releaseSlow := make(chan struct{})
		recvGate := make(chan struct{})
		stream := &fakeStream{
			requests: []*pb.CommandRequest{
				{RequestId: "slow-1", Command: "kubectl", Arguments: []string{"get", "pods", "-A"}},
				{RequestId: "fast-2", Command: "kubectl", Arguments: []string{"version"}},
			},
			recvGate:   recvGate,
			sentSignal: make(chan *pb.CommandResponse, 2),
		}
		execute := func(
			ctx context.Context,
			_ *slog.Logger,
			_ string,
			_ kubectl.AllowedKubectlCommands,
			req *pb.CommandRequest,
		) *pb.CommandResponse {
			if req.GetRequestId() == "slow-1" {
				close(slowStarted)
				select {
				case <-releaseSlow:
				case <-ctx.Done():
				}
			}
			return &pb.CommandResponse{RequestId: req.GetRequestId()}
		}

		listenDone := startListening(logger, stream, 2, execute)

		<-slowStarted
		// The slow command still occupies its worker, so this response can only have been produced concurrently.
		if resp := stream.awaitSend(t); resp.GetRequestId() != "fast-2" {
			t.Errorf("expected the fast request to be answered first, got %q", resp.GetRequestId())
		}

		close(releaseSlow)
		close(recvGate)
		if err := awaitListenResult(t, listenDone); err != nil {
			t.Fatalf("expected a nil error on clean stream close, got %v", err)
		}
		if ids := requestIDs(stream.sentResponses()); !slices.Equal(ids, []string{"fast-2", "slow-1"}) {
			t.Errorf("expected both requests to be answered, got %v", ids)
		}
	})

	t.Run("executes at most maxConcurrentCommands commands at the same time", func(t *testing.T) {
		const maxConcurrentCommands = 2
		const numberOfRequests = maxConcurrentCommands + 3

		requests := make([]*pb.CommandRequest, 0, numberOfRequests)
		for i := range numberOfRequests {
			requests = append(requests, &pb.CommandRequest{
				RequestId: fmt.Sprintf("req-%d", i),
				Command:   "kubectl",
				Arguments: []string{"version"},
			})
		}
		recvGate := make(chan struct{})
		stream := &fakeStream{
			requests:   requests,
			recvGate:   recvGate,
			sentSignal: make(chan *pb.CommandResponse, numberOfRequests),
		}

		release := make(chan struct{})
		started := make(chan struct{}, numberOfRequests)
		var running atomic.Int32
		var peak atomic.Int32
		execute := func(
			_ context.Context,
			_ *slog.Logger,
			_ string,
			_ kubectl.AllowedKubectlCommands,
			req *pb.CommandRequest,
		) *pb.CommandResponse {
			current := running.Add(1)
			for {
				observed := peak.Load()
				if current <= observed || peak.CompareAndSwap(observed, current) {
					break
				}
			}
			started <- struct{}{}
			<-release
			running.Add(-1)
			return &pb.CommandResponse{RequestId: req.GetRequestId()}
		}

		listenDone := startListening(logger, stream, maxConcurrentCommands, execute)

		for range maxConcurrentCommands {
			select {
			case <-started:
			case <-time.After(testTimeout):
				t.Fatal("timed out waiting for the workers to start executing")
			}
		}
		// Every worker is now blocked in execute. Give the pool the chance to start a command it must not start.
		time.Sleep(100 * time.Millisecond)
		if observed := peak.Load(); observed != maxConcurrentCommands {
			t.Errorf("expected exactly %d commands to run at the same time, got %d", maxConcurrentCommands, observed)
		}

		close(release)
		close(recvGate)
		if err := awaitListenResult(t, listenDone); err != nil {
			t.Fatalf("expected a nil error on clean stream close, got %v", err)
		}
		if sent := stream.sentResponses(); len(sent) != numberOfRequests {
			t.Errorf("expected all %d requests to be answered, got %d", numberOfRequests, len(sent))
		}
		if observed := peak.Load(); observed > maxConcurrentCommands {
			t.Errorf("expected at most %d commands to run at the same time, got %d", maxConcurrentCommands, observed)
		}
	})
}

// heartbeatTestInterval is the heartbeat interval for the tests that need heartbeats to be sent.
const heartbeatTestInterval = 5 * time.Millisecond

// splitHeartbeats separates the heartbeats from the command responses among the given sent messages.
func splitHeartbeats(sent []*pb.CommandResponse) (heartbeats int, responses []*pb.CommandResponse) {
	for _, resp := range sent {
		if resp.GetHeartbeat() {
			heartbeats++
		} else {
			responses = append(responses, resp)
		}
	}
	return heartbeats, responses
}

// awaitHeartbeats waits until at least the given number of heartbeats has been sent on the stream, and fails the test
// if that does not happen in time.
func awaitHeartbeats(t *testing.T, stream *fakeStream, count int) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		if heartbeats, _ := splitHeartbeats(stream.sentResponses()); heartbeats >= count {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d heartbeats to be sent", count)
}

func TestListenToCommandRequestsHeartbeats(t *testing.T) {
	logger := discardLogger()

	t.Run("sends heartbeats while the stream is idle", func(t *testing.T) {
		recvGate := make(chan struct{})
		stream := &fakeStream{recvGate: recvGate}

		listenDone := startListeningWithHeartbeatInterval(
			context.Background(),
			logger,
			stream,
			defaultMaxConcurrentCommands,
			kubectl.ExecuteCommandRequest,
			heartbeatTestInterval,
		)
		awaitHeartbeats(t, stream, 3)

		close(recvGate)
		if err := awaitListenResult(t, listenDone); err != nil {
			t.Fatalf("expected a nil error on clean stream close, got %v", err)
		}
		for _, sent := range stream.sentResponses() {
			if !sent.GetHeartbeat() {
				t.Errorf("expected only heartbeats to be sent, got %v", sent)
			}
			if sent.GetRequestId() != "" {
				t.Errorf("expected heartbeats without a request ID, got %q", sent.GetRequestId())
			}
		}
	})

	t.Run("sends heartbeats and command responses without concurrent Send calls", func(t *testing.T) {
		const numberOfRequests = 20
		requests := make([]*pb.CommandRequest, 0, numberOfRequests)
		for i := range numberOfRequests {
			requests = append(requests, &pb.CommandRequest{RequestId: fmt.Sprintf("req-%02d", i), Command: "kubectl"})
		}
		recvGate := make(chan struct{})
		stream := &fakeStream{
			requests:  requests,
			recvGate:  recvGate,
			sendDelay: 2 * time.Millisecond,
		}
		execute := func(
			_ context.Context,
			_ *slog.Logger,
			_ string,
			_ kubectl.AllowedKubectlCommands,
			req *pb.CommandRequest,
		) *pb.CommandResponse {
			time.Sleep(heartbeatTestInterval)
			return &pb.CommandResponse{RequestId: req.GetRequestId()}
		}

		listenDone := startListeningWithHeartbeatInterval(
			context.Background(),
			logger,
			stream,
			4,
			execute,
			heartbeatTestInterval,
		)
		deadline := time.Now().Add(testTimeout)
		for {
			if _, responses := splitHeartbeats(stream.sentResponses()); len(responses) == numberOfRequests {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for all requests to be answered")
			}
			time.Sleep(time.Millisecond)
		}
		awaitHeartbeats(t, stream, 1)

		close(recvGate)
		if err := awaitListenResult(t, listenDone); err != nil {
			t.Fatalf("expected a nil error on clean stream close, got %v", err)
		}
		if stream.concurrentSend.Load() {
			t.Error("expected Send to never be called concurrently")
		}
		_, responses := splitHeartbeats(stream.sentResponses())
		if ids := requestIDs(responses); len(ids) != numberOfRequests {
			t.Errorf("expected all %d requests to be answered, got %v", numberOfRequests, ids)
		}
	})

	t.Run("stops sending heartbeats when the backend closes the stream", func(t *testing.T) {
		recvGate := make(chan struct{})
		commandStarted := make(chan struct{})
		releaseCommand := make(chan struct{})
		stream := &fakeStream{
			requests: []*pb.CommandRequest{{RequestId: "req-1", Command: "kubectl"}},
			recvGate: recvGate,
		}
		execute := func(
			_ context.Context,
			_ *slog.Logger,
			_ string,
			_ kubectl.AllowedKubectlCommands,
			req *pb.CommandRequest,
		) *pb.CommandResponse {
			close(commandStarted)
			<-releaseCommand
			return &pb.CommandResponse{RequestId: req.GetRequestId()}
		}

		listenDone := startListeningWithHeartbeatInterval(
			context.Background(),
			logger,
			stream,
			defaultMaxConcurrentCommands,
			execute,
			heartbeatTestInterval,
		)
		<-commandStarted
		awaitHeartbeats(t, stream, 1)

		// A clean close lets the running command finish, but no heartbeat is sent after the receive loop has returned.
		close(recvGate)
		time.Sleep(10 * heartbeatTestInterval)
		heartbeatsAfterClose, _ := splitHeartbeats(stream.sentResponses())
		time.Sleep(10 * heartbeatTestInterval)
		if heartbeats, _ := splitHeartbeats(stream.sentResponses()); heartbeats != heartbeatsAfterClose {
			t.Errorf(
				"expected no heartbeats after the stream was closed, got %d more",
				heartbeats-heartbeatsAfterClose,
			)
		}

		close(releaseCommand)
		if err := awaitListenResult(t, listenDone); err != nil {
			t.Fatalf("expected a nil error on clean stream close, got %v", err)
		}
		if _, responses := splitHeartbeats(stream.sentResponses()); len(responses) != 1 {
			t.Errorf("expected the running command to be answered after the clean close, got %v", responses)
		}
	})

	t.Run("aborts the running commands and returns a wrapped error when sending a heartbeat fails", func(t *testing.T) {
		sendErr := errors.New("broken pipe")
		recvGate := make(chan struct{})
		commandCancelled := make(chan struct{})
		stream := &fakeStream{
			requests: []*pb.CommandRequest{{RequestId: "req-1", Command: "kubectl"}},
			recvGate: recvGate,
			sendErr:  sendErr,
		}
		execute := func(
			ctx context.Context,
			_ *slog.Logger,
			_ string,
			_ kubectl.AllowedKubectlCommands,
			req *pb.CommandRequest,
		) *pb.CommandResponse {
			<-ctx.Done()
			close(commandCancelled)
			return &pb.CommandResponse{RequestId: req.GetRequestId()}
		}

		listenDone := startListeningWithHeartbeatInterval(
			context.Background(),
			logger,
			stream,
			defaultMaxConcurrentCommands,
			execute,
			heartbeatTestInterval,
		)
		select {
		case <-commandCancelled:
		case <-time.After(testTimeout):
			t.Fatal("timed out waiting for the running command to be aborted after the heartbeat failure")
		}

		// With a real stream, Recv fails as well once the stream is broken.
		close(recvGate)
		err := awaitListenResult(t, listenDone)
		if err == nil {
			t.Fatal("expected an error on a heartbeat failure, got nil")
		}
		if !errors.Is(err, sendErr) {
			t.Errorf("expected the send error to be wrapped, got %v", err)
		}
	})
}

// TestListenToCommandRequestsAbortsRunningCommands covers the two paths that abort the commands which are still
// running, because their responses cannot be delivered any more.
func TestListenToCommandRequestsAbortsRunningCommands(t *testing.T) {
	logger := discardLogger()

	t.Run("aborts the running commands when sending a response fails", func(t *testing.T) {
		sendErr := errors.New("broken pipe")
		blockedStarted := make(chan struct{})
		blockedCancelled := make(chan struct{})
		stream := &fakeStream{
			requests: []*pb.CommandRequest{
				{RequestId: "blocked-1", Command: "kubectl", Arguments: []string{"get", "pods", "-A"}},
				{RequestId: "quick-2", Command: "kubectl", Arguments: []string{"version"}},
			},
			sendErr: sendErr,
		}
		execute := func(
			ctx context.Context,
			_ *slog.Logger,
			_ string,
			_ kubectl.AllowedKubectlCommands,
			req *pb.CommandRequest,
		) *pb.CommandResponse {
			if req.GetRequestId() == "blocked-1" {
				close(blockedStarted)
				<-ctx.Done()
				close(blockedCancelled)
			} else {
				// Hand the response over only once the other worker is parked, so that the send failure happens while
				// a command is still running.
				<-blockedStarted
			}
			return &pb.CommandResponse{RequestId: req.GetRequestId()}
		}

		listenDone := startListening(logger, stream, 2, execute)

		select {
		case <-blockedCancelled:
		case <-time.After(testTimeout):
			t.Fatal("timed out waiting for the running command to be aborted after the send failure")
		}
		err := awaitListenResult(t, listenDone)
		if err == nil {
			t.Fatal("expected an error on a send failure, got nil")
		}
		if !errors.Is(err, sendErr) {
			t.Errorf("expected the send error to be wrapped, got %v", err)
		}
	})

	t.Run("aborts the running commands when the context is cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		longStarted := make(chan struct{})
		longCancelled := make(chan struct{})
		stream := &fakeStream{requests: []*pb.CommandRequest{
			{RequestId: "long-1", Command: "kubectl", Arguments: []string{"get", "pods", "-A"}},
		}}
		execute := func(
			execCtx context.Context,
			_ *slog.Logger,
			_ string,
			_ kubectl.AllowedKubectlCommands,
			req *pb.CommandRequest,
		) *pb.CommandResponse {
			close(longStarted)
			<-execCtx.Done()
			close(longCancelled)
			return &pb.CommandResponse{RequestId: req.GetRequestId()}
		}

		listenDone := startListeningWithContext(ctx, logger, stream, defaultMaxConcurrentCommands, execute)

		select {
		case <-longStarted:
		case <-time.After(testTimeout):
			t.Fatal("timed out waiting for the command to start executing")
		}
		cancel()

		select {
		case <-longCancelled:
		case <-time.After(testTimeout):
			t.Fatal("timed out waiting for the running command to be aborted after the context was cancelled")
		}
		if err := awaitListenResult(t, listenDone); err != nil {
			t.Fatalf("expected a nil error on clean stream close, got %v", err)
		}
	})
}

func TestResolveMaxConcurrentCommands(t *testing.T) {
	logger := discardLogger()

	t.Run("uses the value from the environment", func(t *testing.T) {
		t.Setenv(maxConcurrentCommandsEnvVarName, "7")
		if got := resolveMaxConcurrentCommands(logger); got != 7 {
			t.Errorf("expected the value from the environment variable, got %d", got)
		}
	})

	t.Run("falls back to the default", func(t *testing.T) {
		for _, value := range []string{"", "0", "-1", "not-a-number", "2.5"} {
			t.Setenv(maxConcurrentCommandsEnvVarName, value)
			if got := resolveMaxConcurrentCommands(logger); got != defaultMaxConcurrentCommands {
				t.Errorf("expected the default %d for the value %q, got %d", defaultMaxConcurrentCommands, value, got)
			}
		}
	})
}

// TestWorkerSurvivesAPanickingExecutor pins the boundary around the command executor: the workers run in goroutines of
// their own, where an unrecovered panic would end the process and every command in flight with it.
func TestWorkerSurvivesAPanickingExecutor(t *testing.T) {
	logger := discardLogger()

	t.Run("answers the request that panicked and keeps taking the next one", func(t *testing.T) {
		stream := &fakeStream{requests: []*pb.CommandRequest{
			{RequestId: "req-panics", Command: "kubectl", Arguments: []string{"get", "pods"}},
			{RequestId: "req-succeeds", Command: "kubectl", Arguments: []string{"get", "pods"}},
		}}
		execute := func(
			_ context.Context,
			_ *slog.Logger,
			_ string,
			_ kubectl.AllowedKubectlCommands,
			req *pb.CommandRequest,
		) *pb.CommandResponse {
			if req.GetRequestId() == "req-panics" {
				panic("the redaction walk fell over")
			}
			return &pb.CommandResponse{RequestId: req.GetRequestId(), Stdout: "fine"}
		}

		// A single worker, so that the second request is necessarily handled by the one that just panicked.
		if err := listen(t, logger, stream, 1, execute); err != nil {
			t.Fatalf("expected a nil error on clean stream close, got %v", err)
		}

		sent := stream.sentResponses()
		if !slices.Equal(requestIDs(sent), []string{"req-panics", "req-succeeds"}) {
			t.Fatalf("expected both requests to be answered, got %v", requestIDs(sent))
		}
		for _, resp := range sent {
			if resp.GetRequestId() != "req-panics" {
				continue
			}
			if resp.GetStdout() != "" {
				t.Errorf("expected no output for the request that panicked, got %q", resp.GetStdout())
			}
			if resp.GetExitCode() != exitCodePanicked {
				t.Errorf("expected exit code %d, got %d", exitCodePanicked, resp.GetExitCode())
			}
			if !strings.Contains(resp.GetStderr(), "could not execute the command") {
				t.Errorf("expected an explanation on stderr, got %q", resp.GetStderr())
			}
		}
	})

	t.Run("does not hand out the output the executor had produced before it panicked", func(t *testing.T) {
		stream := &fakeStream{requests: []*pb.CommandRequest{
			{RequestId: "req-half-redacted", Command: "kubectl", Arguments: []string{"get", "pods", "-o", "json"}},
		}}
		execute := func(
			_ context.Context,
			_ *slog.Logger,
			_ string,
			_ kubectl.AllowedKubectlCommands,
			resp *pb.CommandRequest,
		) *pb.CommandResponse {
			// What a panic in the middle of the redaction walk leaves behind: a response that still holds the
			// credential the walk had not reached yet.
			_ = resp
			panic("panicked while holding my-unredacted-token")
		}

		if err := listen(t, logger, stream, 1, execute); err != nil {
			t.Fatalf("expected a nil error on clean stream close, got %v", err)
		}

		sent := stream.sentResponses()
		if len(sent) != 1 {
			t.Fatalf("expected one response, got %d", len(sent))
		}
		if strings.Contains(sent[0].GetStdout(), "my-unredacted-token") ||
			strings.Contains(sent[0].GetStderr(), "my-unredacted-token") {
			t.Errorf("expected the panic value to be kept out of the response, got %v", sent[0])
		}
	})
}

func TestResolveAllowedKubectlCommands(t *testing.T) {
	exitRecorder := mockExit(t)
	t.Setenv(kubectl.AllowedKubectlCommandsEnvVarName, " logs, get ")
	if got := resolveAllowedKubectlCommands(discardLogger()).String(); got != "get,logs" {
		t.Errorf("expected the allowed kubectl commands from the environment variable, got %q", got)
	}
	exitRecorder.assertNotExited(t)
}

func TestNewSubscriberTerminatesOnMissingOrInvalidValues(t *testing.T) {
	tests := []struct {
		name          string
		envVarName    string
		value         *string
		expectedError string
	}{
		{name: "server address is not set", envVarName: serverAddressEnvVarName,
			expectedError: "the server address environment variable is not set"},
		{name: "server address has no host", envVarName: serverAddressEnvVarName, value: new("https://"),
			expectedError: "the server address environment variable has no host"},
		{name: "cluster UID is not set", envVarName: clusterUidEnvVarName,
			expectedError: "the cluster UID environment variable is not set"},
		{name: "auth token is not set", envVarName: authTokenEnvVarName,
			expectedError: "the authorization token environment variable is not set"},
		{name: "kubectl tmp directory is not set", envVarName: kubectl.KubectlTmpEnvVarName,
			expectedError: "the kubectl tmp directory environment variable is not set"},
		{name: "allowed kubectl commands are not set", envVarName: kubectl.AllowedKubectlCommandsEnvVarName,
			expectedError: "is not set or empty"},
		{name: "allowed kubectl commands are empty", envVarName: kubectl.AllowedKubectlCommandsEnvVarName,
			value: new(""), expectedError: "is not set or empty"},
		{name: "allowed kubectl commands contain an empty entry", envVarName: kubectl.AllowedKubectlCommandsEnvVarName,
			value: new("get,,logs"), expectedError: "contains an empty entry"},
		{name: "allowed kubectl commands contain unsupported commands",
			envVarName:    kubectl.AllowedKubectlCommandsEnvVarName,
			value:         new("get,describe,delete"),
			expectedError: "contains kubectl commands that the kubectl connector does not support: describe, delete"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setValidSubscriberEnvironment(t)
			if tt.value != nil {
				t.Setenv(tt.envVarName, *tt.value)
			} else if err := os.Unsetenv(tt.envVarName); err != nil {
				t.Fatal(err)
			}
			exitRecorder := mockExit(t)
			var logOutput strings.Builder

			NewSubscriber(slog.New(slog.NewTextHandler(&logOutput, nil)))

			exitRecorder.assertExitedOnce(t, 1)
			if !strings.Contains(logOutput.String(), "level=ERROR") ||
				!strings.Contains(logOutput.String(), tt.expectedError) {
				t.Errorf("expected an error log containing %q, got:\n%s", tt.expectedError, logOutput.String())
			}
		})
	}
}

func TestNewSubscriberDoesNotTerminateWithAValidEnvironment(t *testing.T) {
	setValidSubscriberEnvironment(t)
	exitRecorder := mockExit(t)

	NewSubscriber(discardLogger())

	exitRecorder.assertNotExited(t)
}

// setValidSubscriberEnvironment sets every environment variable that NewSubscriber requires to a valid value. t.Setenv
// restores the original values when the test ends, which also covers variables that the test unsets afterwards.
func setValidSubscriberEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv(serverAddressEnvVarName, "outbound-connector.eu-west-1.aws.dash0.com:4317")
	t.Setenv(clusterUidEnvVarName, "cluster-uid")
	t.Setenv(authTokenEnvVarName, "agent0-connector-auth-token")
	t.Setenv(kubectl.KubectlTmpEnvVarName, "/tmp")
	t.Setenv(kubectl.AllowedKubectlCommandsEnvVarName, "get")
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func allowOnlyGet() kubectl.AllowedKubectlCommands {
	allowed, err := kubectl.ParseAllowedKubectlCommands("get")
	if err != nil {
		panic(err)
	}
	return allowed
}

// exitRecorder records the calls of the exit function that mockExit installs.
type exitRecorder struct {
	exitCodes []int
}

// mockExit replaces exit with a function that records its calls instead of terminating the test process, and restores
// the original function when the test ends.
func mockExit(t *testing.T) *exitRecorder {
	t.Helper()
	recorder := &exitRecorder{}
	original := exit
	exit = func(exitCode int) {
		recorder.exitCodes = append(recorder.exitCodes, exitCode)
	}
	t.Cleanup(func() { exit = original })
	return recorder
}

func (r *exitRecorder) assertExitedOnce(t *testing.T, expectedExitCode int) {
	t.Helper()
	if !slices.Equal(r.exitCodes, []int{expectedExitCode}) {
		t.Errorf("expected the process to exit once with exit code %d, got the exit codes %v", expectedExitCode, r.exitCodes)
	}
}

func (r *exitRecorder) assertNotExited(t *testing.T) {
	t.Helper()
	if len(r.exitCodes) > 0 {
		t.Errorf("expected the process to not exit, but it exited with the exit codes %v", r.exitCodes)
	}
}
