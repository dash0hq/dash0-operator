// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"fmt"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/dash0hq/dash0-operator/internal/util/logd"
)

// thirdPartyApiSync synchronizes third-party resources (Perses dashboards, Prometheus rules) via the workqueue of a
// controller, with the same guarantees and retries as apiSyncController provides for the resource types owned by the
// operator: a resource is never synchronized twice in parallel, and a synchronization that failed with a retryable
// error is retried with an exponentially growing delay.
//
// The watch of a third-party resource type is started and stopped at runtime, see
// maybeStartWatchingThirdPartyResources. Its event handlers keep the resource from the event as the pending job of the
// resource and enqueue a reconcile request for it. Reconcile synchronizes the pending job. Keeping the resource from the
// event preserves the last state of a deleted resource, which is needed to delete its Dash0 API objects.
type thirdPartyApiSync struct {
	syncType ThirdPartyResourceReconciler

	lock        sync.Mutex
	pendingJobs map[reconcile.Request]*thirdPartySyncJob

	triggers apiSyncTriggerSource
	retries  apiSyncRetries
}

// thirdPartySyncJob is the latest known state of a third-party resource that has not been synchronized yet.
type thirdPartySyncJob struct {
	resource *unstructured.Unstructured
	action   apiAction
	// originsInNamespace holds the origins of the Dash0 API objects in the namespace, shared by all resources of one
	// namespace-wide resynchronization. It is only used for the first attempt, a retry fetches the origins again.
	originsInNamespace *existingOriginsInNamespace
	// awaitingRetry is set when the last attempt failed with a retryable error.
	awaitingRetry bool
}

func (s *thirdPartyApiSync) initThirdPartyApiSync(syncType ThirdPartyResourceReconciler) {
	s.syncType = syncType
	s.retries.configure(DefaultSynchronizationRetrySettings())
}

// setupThirdPartyApiSyncController registers the controller that processes the synchronization requests with the
// manager.
func (s *thirdPartyApiSync) setupThirdPartyApiSyncController(
	mgr manager.Manager,
	controllerName string,
	skipNameValidation bool,
	retries SynchronizationRetrySettings,
) error {
	s.retries.configure(retries)
	controllerBuilder := ctrl.NewControllerManagedBy(mgr).
		Named(controllerName).
		WatchesRawSource(&s.triggers)
	if skipNameValidation {
		controllerBuilder = controllerBuilder.WithOptions(controller.Options{SkipNameValidation: new(true)})
	}
	return controllerBuilder.Complete(s)
}

// enqueue makes the given resource the pending job of its reconcile request, replacing a pending job that has not been
// processed yet, and adds the request to the workqueue after the given delay.
func (s *thirdPartyApiSync) enqueue(
	resource *unstructured.Unstructured,
	action apiAction,
	originsInNamespace *existingOriginsInNamespace,
	delay time.Duration,
) {
	request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(resource)}
	s.lock.Lock()
	if s.pendingJobs == nil {
		s.pendingJobs = make(map[reconcile.Request]*thirdPartySyncJob)
	}
	s.pendingJobs[request] = &thirdPartySyncJob{
		resource:           resource,
		action:             action,
		originsInNamespace: originsInNamespace,
	}
	s.lock.Unlock()
	s.triggers.add(request, delay)
}

// Reconcile synchronizes the pending job of the given request to the Dash0 API. The job is kept for the next attempt
// when the synchronization failed with a retryable error, unless a newer job has replaced it in the meantime. The next
// attempt synchronizes the current state of the resource, or drops the job if the resource no longer exists.
func (s *thirdPartyApiSync) Reconcile(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
	s.lock.Lock()
	job, found := s.pendingJobs[request]
	s.lock.Unlock()
	if !found {
		s.retries.forget(request)
		return reconcile.Result{}, nil
	}

	kindDisplayName := s.syncType.KindDisplayName()
	logger := logd.FromContext(ctx)
	resource := job.resource
	if job.awaitingRetry {
		currentResource, err := s.readCurrentState(ctx, job.resource)
		if err != nil {
			return reconcile.Result{}, err
		}
		if currentResource == nil {
			logger.Info(
				fmt.Sprintf(
					"The %s %s no longer exists, skipping the retry of its synchronization.",
					kindDisplayName,
					request,
				),
			)
			s.removePendingJob(request, job)
			s.retries.forget(request)
			return reconcile.Result{}, nil
		}
		resource = currentResource
	}

	logger.Info(
		fmt.Sprintf("starting to process Dash0 API resource synchronization for %s %s.", kindDisplayName, request),
	)
	syncResults := synchronizeViaApiAndUpdateStatusWithOriginsInNamespace(
		ctx,
		s.syncType,
		resource,
		nil,
		job.action,
		job.originsInNamespace,
		logger,
	)
	logger.Info(
		fmt.Sprintf("finished processing Dash0 API resource synchronization for %s %s.", kindDisplayName, request),
	)
	result := s.retries.resultAfterSynchronization(request, kindDisplayName, job.action, syncResults, logger)

	if result.RequeueAfter == 0 {
		s.removePendingJob(request, job)
		return result, nil
	}
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.pendingJobs[request] == job {
		job.originsInNamespace = nil
		job.awaitingRetry = true
	}
	return result, nil
}

// readCurrentState reads the resource of a job from the Kubernetes API server. A retry synchronizes the current state
// of the resource, the state from the watch event might be outdated: the watch might have been stopped and started
// again in the meantime. It returns nil if the resource no longer exists.
func (s *thirdPartyApiSync) readCurrentState(
	ctx context.Context,
	resource *unstructured.Unstructured,
) (*unstructured.Unstructured, error) {
	currentResource := &unstructured.Unstructured{}
	currentResource.SetGroupVersionKind(resource.GroupVersionKind())
	if err := s.syncType.ApiReader().Get(ctx, client.ObjectKeyFromObject(resource), currentResource); err != nil {
		if apierrors.IsNotFound(err) || apimeta.IsNoMatchError(err) {
			return nil, nil
		}
		return nil, err
	}
	return currentResource, nil
}

// removePendingJob removes the given job, unless a newer job for the same resource has replaced it in the meantime.
func (s *thirdPartyApiSync) removePendingJob(request reconcile.Request, job *thirdPartySyncJob) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.pendingJobs[request] == job {
		delete(s.pendingJobs, request)
	}
}
