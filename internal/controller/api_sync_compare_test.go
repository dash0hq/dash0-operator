// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

func parseApiObject[T any](definition string) *T {
	GinkgoHelper()
	object := new(T)
	Expect(json.Unmarshal([]byte(definition), object)).To(Succeed())
	return object
}

var _ = Describe("The comparison with the current state in Dash0", func() {
	logger := logd.FromContext(context.Background())

	type object struct{ value string }

	DescribeTable("decides whether to send a PUT request",
		func(existing *object, getErr error, compareErr error, expectPut bool, expectError bool) {
			puts := 0
			result, err := putUnlessUpToDate(apiObjectAccess[object]{
				get:        func() (*object, error) { return existing, getErr },
				isUpToDate: func(existing *object) (bool, error) { return existing.value == "desired", compareErr },
				put: func() (*object, error) {
					puts++
					return &object{value: "written"}, nil
				},
			}, "test object", logger)
			if expectError {
				Expect(err).To(HaveOccurred())
				Expect(puts).To(BeZero())
				return
			}
			Expect(err).ToNot(HaveOccurred())
			if expectPut {
				Expect(puts).To(Equal(1))
				Expect(result.value).To(Equal("written"))
			} else {
				Expect(puts).To(BeZero())
				Expect(result).To(BeIdenticalTo(existing))
			}
		},
		Entry("up to date", &object{value: "desired"}, nil, nil, false, false),
		Entry("drifted", &object{value: "drifted"}, nil, nil, true, false),
		Entry("does not exist", nil, &dash0apiclient.APIError{StatusCode: http.StatusNotFound}, nil, true, false),
		Entry("not readable", nil, &dash0apiclient.APIError{StatusCode: http.StatusForbidden}, nil, true, false),
		Entry("server error", nil, &dash0apiclient.APIError{StatusCode: http.StatusBadGateway}, nil, false, true),
		Entry("rate limited", nil, &dash0apiclient.APIError{StatusCode: http.StatusTooManyRequests}, nil, false, true),
		Entry("network error", nil, errors.New("connection reset"), nil, false, true),
		Entry("not comparable", &object{value: "desired"}, nil, errors.New("test failure"), true, false),
	)

	const channel = `{"kind":"Dash0NotificationChannel","metadata":{"name":"alerts"},
		"spec":{"type":"slack","config":{"webhookURL":"https://hooks.example.com/1","channel":"#alerts"}}}`

	DescribeTable("compares notification channels",
		func(existing string, desired string, expected bool) {
			Expect(isNotificationChannelUpToDate(
				parseApiObject[dash0apiclient.NotificationChannelDefinition](existing),
				parseApiObject[dash0apiclient.NotificationChannelDefinition](desired),
			)).To(Equal(expected))
		},
		Entry("with server-side labels, default frequency and assets",
			`{"kind":"Dash0NotificationChannel","metadata":{"name":"alerts","labels":{"dash0.com/id":"id"}},
			  "spec":{"type":"slack","frequency":"10m0s","routing":{"assets":[{"kind":"check_rule","id":"1"}],"filters":[]},
			  "config":{"channel":"#alerts","webhookURL":"https://hooks.example.com/1"}}}`, channel, true),
		Entry("with another name",
			`{"kind":"Dash0NotificationChannel","metadata":{"name":"renamed"},
			  "spec":{"type":"slack","config":{"webhookURL":"https://hooks.example.com/1","channel":"#alerts"}}}`, channel, false),
		Entry("with another frequency",
			`{"kind":"Dash0NotificationChannel","metadata":{"name":"alerts"},"spec":{"type":"slack","frequency":"5m0s",
			  "config":{"webhookURL":"https://hooks.example.com/1","channel":"#alerts"}}}`, channel, false),
		Entry("with another config",
			`{"kind":"Dash0NotificationChannel","metadata":{"name":"alerts"},
			  "spec":{"type":"slack","config":{"webhookURL":"https://hooks.example.com/1","channel":"#other"}}}`, channel, false),
		Entry("with routing filters that the resource does not set",
			`{"kind":"Dash0NotificationChannel","metadata":{"name":"alerts"},"spec":{"type":"slack",
			  "routing":{"assets":[],"filters":[[{"key":"a","operator":"is","value":"b"}]]},
			  "config":{"webhookURL":"https://hooks.example.com/1","channel":"#alerts"}}}`, channel, true),
		Entry("with different routing filters", channel,
			`{"kind":"Dash0NotificationChannel","metadata":{"name":"alerts"},"spec":{"type":"slack",
			  "routing":{"assets":[],"filters":[[{"key":"a","operator":"is","value":"b"}]]},
			  "config":{"webhookURL":"https://hooks.example.com/1","channel":"#alerts"}}}`, false),
	)

	DescribeTable("knows the default frequency of notification channels",
		func(channelType dash0apiclient.NotificationChannelType, expected string) {
			frequency, err := notificationChannelFrequency(dash0apiclient.NotificationChannelSpec{Type: channelType})
			Expect(err).ToNot(HaveOccurred())
			Expect(frequency.String()).To(Equal(expected))
		},
		Entry(nil, dash0apiclient.NotificationChannelTypeSlack, "10m0s"),
		Entry(nil, dash0apiclient.NotificationChannelTypePrometheusAlertmanager, "3m0s"),
		Entry(nil, dash0apiclient.NotificationChannelTypePagerduty, "0s"),
	)

	const signalToMetrics = `{"kind":"Dash0SignalToMetrics","metadata":{"name":"rule"},"spec":{"enabled":true,
		"display":{"name":"Rule"},"match":{"signal":"spans","filters":[]},"output":{"name":"metric","interval":"60s"}}}`

	DescribeTable("compares signal-to-metrics rules",
		func(existing string, expected bool) {
			Expect(isSignalToMetricsUpToDate(
				parseApiObject[dash0apiclient.SignalToMetricsDefinition](existing),
				parseApiObject[dash0apiclient.SignalToMetricsDefinition](signalToMetrics),
			)).To(Equal(expected))
		},
		Entry("equal", signalToMetrics, true),
		Entry("with server-side metadata",
			`{"kind":"Dash0SignalToMetrics","metadata":{"name":"rule","labels":{"dash0.com/id":"id"},
			  "annotations":{"dash0.com/created-at":"2026-01-15T10:00:00Z"}},"spec":{"enabled":true,
			  "display":{"name":"Rule"},"match":{"signal":"spans","filters":[]},"output":{"name":"metric","interval":"60s"}}}`,
			true),
		Entry("disabled in Dash0",
			`{"kind":"Dash0SignalToMetrics","metadata":{"name":"rule"},"spec":{"enabled":false,
			  "display":{"name":"Rule"},"match":{"signal":"spans","filters":[]},"output":{"name":"metric","interval":"60s"}}}`,
			false),
		Entry("deleted in Dash0",
			`{"kind":"Dash0SignalToMetrics","metadata":{"name":"rule",
			  "annotations":{"dash0.com/deleted-at":"2026-01-15T10:00:00Z"}},"spec":{"enabled":true,
			  "display":{"name":"Rule"},"match":{"signal":"spans","filters":[]},"output":{"name":"metric","interval":"60s"}}}`,
			false),
	)

	Describe("of teams", func() {
		members := []dash0apiclient.MemberDefinition{
			*newTestMember("member-1", "user-1", "Alice@example.com"),
			*newTestMember("member-2", "user-2", "bob@example.com"),
		}

		team := func(description *string, members ...string) *dash0apiclient.TeamDefinitionV1Alpha1 {
			return &dash0apiclient.TeamDefinitionV1Alpha1{
				Metadata: dash0apiclient.TeamMetadata{Name: "team"},
				Spec: dash0apiclient.TeamSpec{
					Display: dash0apiclient.TeamDisplay{
						Name: "Team", Description: description, Color: dash0apiclient.Gradient{From: "#111111", To: "#222222"},
					},
					Members: members,
				},
			}
		}

		DescribeTable("compares the members",
			func(desiredMembers []string, expected bool) {
				existing := team(new(""), "member-1", "member-2")
				Expect(isTeamUpToDate(existing, members, team(nil, desiredMembers...))).To(Equal(expected))
			},
			Entry("member IDs", []string{"member-2", "member-1"}, true),
			Entry("user IDs", []string{"user-1", "user-2"}, true),
			Entry("email addresses", []string{"alice@example.com", " BOB@example.com "}, true),
			Entry("the same member twice", []string{"member-1", "user-1", "bob@example.com"}, true),
			Entry("member added in Dash0", []string{"alice@example.com"}, false),
			Entry("member removed in Dash0", []string{"member-1", "member-2", "carol@example.com"}, false),
			Entry("no members", nil, false),
		)

		It("compares the name and the display settings", func() {
			existing := team(new("description"))
			Expect(isTeamUpToDate(existing, nil, team(new("description")))).To(BeTrue())
			Expect(isTeamUpToDate(existing, nil, team(new("other")))).To(BeFalse())
			Expect(isTeamUpToDate(existing, nil, team(nil))).To(BeFalse())

			differentColor := team(new("description"))
			differentColor.Spec.Display.Color.To = "#333333"
			Expect(isTeamUpToDate(existing, nil, differentColor)).To(BeFalse())
		})
	})
})

func newTestMember(memberId string, userId string, email string) *dash0apiclient.MemberDefinition {
	return &dash0apiclient.MemberDefinition{
		Metadata: dash0apiclient.MemberMetadata{
			Labels: &dash0apiclient.MemberLabels{Dash0Comid: &memberId, Dash0ComuserId: &userId},
		},
		Spec: dash0apiclient.MemberSpec{Display: dash0apiclient.MemberDisplay{Email: &email}},
	}
}
