// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"math/rand/v2"
	"time"
)

const (
	// DefaultPeriodicResyncInterval is the average time between two periodic resynchronizations of a resource type.
	DefaultPeriodicResyncInterval = 6 * time.Hour

	// periodicResyncJitter is the maximum deviation from the configured interval, as a fraction of the interval. It
	// keeps the resource types, and the operators of different clusters, from resynchronizing at the same time.
	periodicResyncJitter = 0.1
)

// PeriodicResyncSettings configures the periodic resynchronization of all resources of the types owned by the operator,
// which repairs differences between the Kubernetes resources and Dash0 that do not cause a watch event, for example
// when an object has been edited or deleted in Dash0.
type PeriodicResyncSettings struct {
	Enabled bool
	// Interval is the average time between two resynchronizations; values <= 0 select DefaultPeriodicResyncInterval.
	Interval time.Duration
}

// periodicResyncRunnable calls resync periodically while this replica is the leader. The first call happens after one
// interval, since all resources are synchronized when the replica becomes leader.
type periodicResyncRunnable struct {
	interval time.Duration
	resync   func(context.Context)
}

// NeedLeaderElection implements manager.LeaderElectionRunnable.
func (r *periodicResyncRunnable) NeedLeaderElection() bool {
	return true
}

// Start implements manager.Runnable.
func (r *periodicResyncRunnable) Start(ctx context.Context) error {
	interval := r.interval
	if interval <= 0 {
		interval = DefaultPeriodicResyncInterval
	}
	for {
		timer := time.NewTimer(withPeriodicResyncJitter(interval))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
			r.resync(ctx)
		}
	}
}

// withPeriodicResyncJitter returns a random duration that deviates from the interval by at most periodicResyncJitter.
func withPeriodicResyncJitter(interval time.Duration) time.Duration {
	deviation := periodicResyncJitter * (2*rand.Float64() - 1) //nolint:gosec // not security-relevant
	return time.Duration(float64(interval) * (1 + deviation))
}
