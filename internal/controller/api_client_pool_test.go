// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/dash0hq/dash0-operator/internal/util/logd"
	. "github.com/dash0hq/dash0-operator/test/util"
)

func testApiClientPool() *ApiClientPool {
	return NewApiClientPool(TestTransport(), "dash0-operator-test")
}

type urlRecordingRoundTripper struct {
	urls   []*url.URL
	bodies []string
}

func (r *urlRecordingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	r.urls = append(r.urls, req.URL)
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	r.bodies = append(r.bodies, string(body))
	return nil, errors.New("request recorded")
}

func urlRecordingApiClientPool() (*ApiClientPool, *urlRecordingRoundTripper) {
	recorder := &urlRecordingRoundTripper{}
	return NewApiClientPool(
		dash0apiclient.NewTransport(dash0apiclient.WithBaseTransport(recorder), dash0apiclient.WithTransportMaxRetries(0)),
		"test",
	), recorder
}

/*
expectApiClientCallsToAddressUrl maps the resource to an upsert and a delete API client call, executes both against
the given recorder (which must back the reconciler's API client pool), and expects that both requests address the
same host, path and query as the hand-built URL.
*/
func expectApiClientCallsToAddressUrl(
	reconciler ApiSyncReconciler,
	recorder *urlRecordingRoundTripper,
	preconditionChecksResult *preconditionValidationResult,
	resource func() map[string]any,
	apiConfig ApiConfig,
	handBuiltUrl string,
) {
	GinkgoHelper()
	expected, err := url.Parse(handBuiltUrl)
	Expect(err).ToNot(HaveOccurred())
	ctx := context.Background()
	logger := logd.FromContext(ctx)
	for _, action := range []apiAction{upsertAction, deleteAction} {
		preconditionChecksResult.resource = resource()
		result := reconciler.MapResourceToApiCalls(preconditionChecksResult, apiConfig, action, logger)
		Expect(result.ApiRequests).To(HaveLen(1))
		_, _ = result.ApiRequests[0].ApiClientCall.Execute(ctx)
	}
	Expect(recorder.urls).To(HaveLen(2))
	for _, actual := range recorder.urls {
		Expect(actual.Host).To(Equal(expected.Host))
		Expect(actual.Path).To(Equal(expected.Path))
		Expect(actual.Query()).To(Equal(expected.Query()))
	}
}

var _ = Describe("The API client pool", func() {
	It("returns the same client for the same endpoint and token", func() {
		pool := testApiClientPool()
		first, err := pool.Get(ApiEndpointStandardizedTest, AuthorizationTokenTest)
		Expect(err).ToNot(HaveOccurred())
		second, err := pool.Get(ApiEndpointStandardizedTest, AuthorizationTokenTest)
		Expect(err).ToNot(HaveOccurred())
		Expect(second).To(BeIdenticalTo(first))
	})

	It("returns different clients for different endpoints or tokens", func() {
		pool := testApiClientPool()
		base, err := pool.Get(ApiEndpointStandardizedTest, AuthorizationTokenTest)
		Expect(err).ToNot(HaveOccurred())
		otherEndpoint, err := pool.Get(ApiEndpointStandardizedTestAlternative, AuthorizationTokenTest)
		Expect(err).ToNot(HaveOccurred())
		otherToken, err := pool.Get(ApiEndpointStandardizedTest, AuthorizationTokenTestAlternative)
		Expect(err).ToNot(HaveOccurred())
		Expect(otherEndpoint).ToNot(BeIdenticalTo(base))
		Expect(otherToken).ToNot(BeIdenticalTo(base))
	})

	DescribeTable("accepts any token that is not a public token, the Dash0 API decides on unknown prefixes",
		func(token string) {
			pool := testApiClientPool()
			apiClient, err := pool.Get(ApiEndpointStandardizedTest, token)
			Expect(err).ToNot(HaveOccurred())
			Expect(apiClient).ToNot(BeNil())
		},
		Entry("legacy organization token", "auth_abc123"),
		Entry("OAuth access token", "dash0_at_abc123"),
		Entry("secret organization token", "dash0_sk_abc123"),
		Entry("OAuth refresh token", "dash0_rt_abc123"),
		Entry("future Dash0 token type", "dash0_xx_abc123"),
		Entry("upper-case secret token prefix", "DASH0_SK_abc123"),
		Entry("token without a Dash0 prefix", "not-a-dash0-token"),
	)

	It("rejects a public token with the API client's error and does not cache it", func() {
		pool := testApiClientPool()
		_, err := pool.Get(ApiEndpointStandardizedTest, "dash0_pk_abc123")
		Expect(err).To(MatchError(dash0apiclient.ErrPublicAuthToken))
		var invalidTokenErr *invalidAuthTokenError
		Expect(errors.As(err, &invalidTokenErr)).To(BeTrue())
		Expect(pool.clients).To(BeEmpty())
		Expect(pool.lru.Len()).To(BeZero())
	})

	DescribeTable("rejects a malformed token with the API client's error and does not cache it",
		func(token string) {
			pool := testApiClientPool()
			_, err := pool.Get(ApiEndpointStandardizedTest, token)
			Expect(err).To(MatchError(dash0apiclient.ErrInvalidAuthToken))
			var invalidTokenErr *invalidAuthTokenError
			Expect(errors.As(err, &invalidTokenErr)).To(BeTrue())
			Expect(pool.clients).To(BeEmpty())
			Expect(pool.lru.Len()).To(BeZero())
		},
		Entry("empty token", ""),
		Entry("token with a trailing newline", "dash0_sk_abc123\n"),
		Entry("token with leading whitespace", " dash0_sk_abc123"),
		Entry("token with a Bearer scheme", "Bearer dash0_sk_abc123"),
	)

	It("evicts the least recently used client when the pool is full", func() {
		pool := testApiClientPool()
		first, err := pool.Get(ApiEndpointStandardizedTest, AuthorizationTokenTest)
		Expect(err).ToNot(HaveOccurred())
		second, err := pool.Get(ApiEndpointStandardizedTest, AuthorizationTokenTestAlternative)
		Expect(err).ToNot(HaveOccurred())
		for i := range maxPooledApiClients - 2 {
			_, err = pool.Get(ApiEndpointStandardizedTest, fmt.Sprintf("auth_token-%d", i))
			Expect(err).ToNot(HaveOccurred())
		}
		Expect(pool.clients).To(HaveLen(maxPooledApiClients))

		_, err = pool.Get(ApiEndpointStandardizedTest, AuthorizationTokenTest)
		Expect(err).ToNot(HaveOccurred())
		_, err = pool.Get(ApiEndpointStandardizedTest, "auth_one-too-many")
		Expect(err).ToNot(HaveOccurred())
		Expect(pool.clients).To(HaveLen(maxPooledApiClients))
		Expect(pool.lru.Len()).To(Equal(maxPooledApiClients))

		firstAgain, err := pool.Get(ApiEndpointStandardizedTest, AuthorizationTokenTest)
		Expect(err).ToNot(HaveOccurred())
		Expect(firstAgain).To(BeIdenticalTo(first))
		Expect(pool.clients).ToNot(HaveKey(apiClientKey{
			endpoint: ApiEndpointStandardizedTest,
			token:    AuthorizationTokenTestAlternative,
		}))
		secondAgain, err := pool.Get(ApiEndpointStandardizedTest, AuthorizationTokenTestAlternative)
		Expect(err).ToNot(HaveOccurred())
		Expect(secondAgain).ToNot(BeIdenticalTo(second))
	})
})
