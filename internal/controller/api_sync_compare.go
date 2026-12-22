// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	dash0apiclient "github.com/dash0hq/dash0-api-client-go"

	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

// apiObjectAccess bundles the operations that putUnlessUpToDate needs for one Dash0 API object.
type apiObjectAccess[T any] struct {
	get        func() (*T, error)
	isUpToDate func(existing *T) (bool, error)
	put        func() (*T, error)
}

// putUnlessUpToDate writes an object to the Dash0 API, unless the object that exists there is already up to date. It is
// used for object types for which the Dash0 API records every PUT request in the audit log or the version history, even
// if the request does not change anything. It returns the object as it exists in Dash0 afterwards.
//
// If reading the object fails with an error that is not retried, for example because the object does not exist or
// because the auth token does not permit reading it, the object is written without a comparison.
func putUnlessUpToDate[T any](access apiObjectAccess[T], displayName string, logger logd.Logger) (*T, error) {
	existing, err := access.get()
	if err != nil {
		err = convertApiClientError(err, fmt.Sprintf("read the current state of the %s", displayName), false)
		var httpErr *apiSyncHttpError
		if errors.As(err, &httpErr) && !isRetryableHttpStatusCode(httpErr.statusCode) {
			return access.put()
		}
		return nil, err
	}
	if existing != nil {
		upToDate, err := access.isUpToDate(existing)
		if err != nil {
			logger.Warn(
				fmt.Sprintf("Cannot compare the %s with its current state in Dash0, updating it.", displayName),
				"error",
				err.Error(),
			)
		} else if upToDate {
			logger.Info(fmt.Sprintf("The %s is already up to date in Dash0, not updating it.", displayName))
			return existing, nil
		}
	}
	return access.put()
}

// isNotificationChannelUpToDate compares everything the operator can set. Two properties are not compared: the read-only
// back-reference spec.routing.assets, and the routing as a whole if the resource has none, since the Dash0 API then
// leaves the existing routing unchanged.
func isNotificationChannelUpToDate(
	existing *dash0apiclient.NotificationChannelDefinition,
	desired *dash0apiclient.NotificationChannelDefinition,
) (bool, error) {
	if existing.Metadata.Name != desired.Metadata.Name || existing.Spec.Type != desired.Spec.Type {
		return false, nil
	}
	existingFrequency, err := notificationChannelFrequency(existing.Spec)
	if err != nil {
		return false, err
	}
	desiredFrequency, err := notificationChannelFrequency(desired.Spec)
	if err != nil {
		return false, err
	}
	if existingFrequency != desiredFrequency {
		return false, nil
	}
	if desired.Spec.Routing != nil {
		var existingFilters []dash0apiclient.FilterCriteria
		if existing.Spec.Routing != nil {
			existingFilters = existing.Spec.Routing.Filters
		}
		if filtersAreEqual, err := isEqualAsJson(existingFilters, desired.Spec.Routing.Filters); err != nil || !filtersAreEqual {
			return false, err
		}
	}
	return isEqualAsJson(existing.Spec.Config, desired.Spec.Config)
}

// notificationChannelFrequency returns the frequency of a notification channel, or the default of the Dash0 API for its
// type.
func notificationChannelFrequency(spec dash0apiclient.NotificationChannelSpec) (time.Duration, error) {
	if spec.Frequency != nil {
		return time.ParseDuration(*spec.Frequency)
	}
	switch spec.Type {
	case dash0apiclient.NotificationChannelTypePrometheusAlertmanager:
		return 3 * time.Minute, nil
	case dash0apiclient.NotificationChannelTypePagerduty:
		return 0, nil
	default:
		return 10 * time.Minute, nil
	}
}

// isSignalToMetricsUpToDate compares the name and the spec. The Dash0 API does not return the annotations that a client
// can set. It does return rules that have been deleted, these need a PUT to be restored.
func isSignalToMetricsUpToDate(
	existing *dash0apiclient.SignalToMetricsDefinition,
	desired *dash0apiclient.SignalToMetricsDefinition,
) (bool, error) {
	if existing.Metadata.Annotations != nil && existing.Metadata.Annotations.Dash0ComdeletedAt != nil {
		return false, nil
	}
	if existing.Metadata.Name != desired.Metadata.Name {
		return false, nil
	}
	return isEqualAsJson(existing.Spec, desired.Spec)
}

// isTeamUpToDate compares the name, the display settings and the members. The Dash0 API returns the members as member
// IDs, while the resource can also refer to them by user ID or email address; existingMembers is used to resolve these.
func isTeamUpToDate(
	existing *dash0apiclient.TeamDefinitionV1Alpha1,
	existingMembers []dash0apiclient.MemberDefinition,
	desired *dash0apiclient.TeamDefinitionV1Alpha1,
) bool {
	existingDisplay := existing.Spec.Display
	desiredDisplay := desired.Spec.Display
	if existing.Metadata.Name != desired.Metadata.Name ||
		existingDisplay.Name != desiredDisplay.Name ||
		existingDisplay.Color != desiredDisplay.Color ||
		dash0apiclient.StringValue(existingDisplay.Description) != dash0apiclient.StringValue(desiredDisplay.Description) {
		return false
	}

	memberIds := make(map[string]string)
	existingMemberIds := make(map[string]struct{})
	for _, memberId := range existing.Spec.Members {
		memberIds[memberId] = memberId
		existingMemberIds[memberId] = struct{}{}
	}
	for _, member := range existingMembers {
		if member.Metadata.Labels == nil || member.Metadata.Labels.Dash0Comid == nil {
			continue
		}
		memberId := *member.Metadata.Labels.Dash0Comid
		if userId := dash0apiclient.StringValue(member.Metadata.Labels.Dash0ComuserId); userId != "" {
			memberIds[userId] = memberId
		}
		if email := dash0apiclient.StringValue(member.Spec.Display.Email); email != "" {
			memberIds[strings.ToLower(email)] = memberId
		}
	}
	desiredMemberIds := make(map[string]struct{})
	for _, member := range desired.Spec.Members {
		member = strings.TrimSpace(member)
		if strings.Contains(member, "@") {
			member = strings.ToLower(member)
		}
		memberId, isExistingMember := memberIds[member]
		if !isExistingMember {
			return false
		}
		desiredMemberIds[memberId] = struct{}{}
	}
	return reflect.DeepEqual(existingMemberIds, desiredMemberIds)
}

// isEqualAsJson compares the JSON representations of two values. Object properties that are null, an empty list or an
// empty object are considered equal to absent properties.
func isEqualAsJson(a any, b any) (bool, error) {
	normalizedA, err := toNormalizedJson(a)
	if err != nil {
		return false, err
	}
	normalizedB, err := toNormalizedJson(b)
	if err != nil {
		return false, err
	}
	return reflect.DeepEqual(normalizedA, normalizedB), nil
}

func toNormalizedJson(value any) (any, error) {
	serialized, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(serialized))
	decoder.UseNumber()
	var decoded any
	if err = decoder.Decode(&decoded); err != nil {
		return nil, err
	}
	return withoutEmptyProperties(decoded), nil
}

// withoutEmptyProperties returns nil for null, empty lists and empty objects, and removes object properties with such
// a value recursively. List items are never removed.
func withoutEmptyProperties(value any) any {
	switch typedValue := value.(type) {
	case map[string]any:
		for key, property := range typedValue {
			if normalized := withoutEmptyProperties(property); normalized == nil {
				delete(typedValue, key)
			} else {
				typedValue[key] = normalized
			}
		}
		if len(typedValue) == 0 {
			return nil
		}
	case []any:
		if len(typedValue) == 0 {
			return nil
		}
		for i := range typedValue {
			typedValue[i] = withoutEmptyProperties(typedValue[i])
		}
	}
	return value
}
