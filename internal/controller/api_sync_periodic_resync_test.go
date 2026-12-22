// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

var _ = Describe("The periodic resync", func() {
	It("resynchronizes repeatedly until the context is done", func() {
		var resyncs atomic.Int32
		runnable := &periodicResyncRunnable{
			interval: 20 * time.Millisecond,
			resync:   func(context.Context) { resyncs.Add(1) },
		}
		ctx, cancel := context.WithCancel(context.Background())
		stopped := make(chan error, 1)
		go func() { stopped <- runnable.Start(ctx) }()

		Eventually(resyncs.Load).Should(BeNumerically(">=", 3))
		cancel()
		Eventually(stopped).Should(Receive(BeNil()))
		resyncsAfterStop := resyncs.Load()
		Consistently(resyncs.Load, 100*time.Millisecond).Should(Equal(resyncsAfterStop))
	})

	It("waits for one interval before the first resynchronization", func() {
		var resyncs atomic.Int32
		runnable := &periodicResyncRunnable{resync: func(context.Context) { resyncs.Add(1) }}
		ctx, cancel := context.WithCancel(context.Background())
		stopped := make(chan error, 1)
		go func() { stopped <- runnable.Start(ctx) }()

		Consistently(resyncs.Load, 100*time.Millisecond).Should(BeZero())
		cancel()
		Eventually(stopped).Should(Receive(BeNil()))
	})

	It("only runs on the leader", func() {
		var runnable manager.LeaderElectionRunnable = &periodicResyncRunnable{}
		Expect(runnable.NeedLeaderElection()).To(BeTrue())
	})

	It("deviates from the interval by at most ten percent", func() {
		delays := map[time.Duration]struct{}{}
		for range 1000 {
			delay := withPeriodicResyncJitter(time.Hour)
			Expect(delay).To(BeNumerically("~", time.Hour, 6*time.Minute))
			delays[delay] = struct{}{}
		}
		Expect(len(delays)).To(BeNumerically(">", 1))
	})
})
