// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	"context"
	"strings"

	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"

	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/util/logd"
	"github.com/dash0hq/dash0-operator/internal/util/pointers"
)

// CollectedCustomResource is a custom resource kind whose objects the deployment collector collects.
type CollectedCustomResource struct {
	Group          string
	Resource       string
	Namespaced     bool
	IncludeUpdates bool
}

// builtInCollectedResources are the kinds in a named API group that the deployment collector collects anyway; listing
// one of them as a custom resource would open a second watch and send every object twice.
var builtInCollectedResources = map[schema.GroupResource]bool{
	{Group: "apps", Resource: "daemonsets"}:                   true,
	{Group: "apps", Resource: "deployments"}:                  true,
	{Group: "apps", Resource: "replicasets"}:                  true,
	{Group: "apps", Resource: "statefulsets"}:                 true,
	{Group: "networking.k8s.io", Resource: "ingresses"}:       true,
	{Group: "networking.k8s.io", Resource: "networkpolicies"}: true,
}

// isDash0Group reports whether the group is one of the operator's own API groups. Their objects hold credentials, like
// the ingest token in the operator configuration resource, which the collector would send unredacted.
func isDash0Group(group string) bool {
	return group == "dash0.com" || strings.HasSuffix(group, ".dash0.com")
}

// resolveCollectedCustomResources returns the custom resource kinds from the operator configuration resource that
// exist in the cluster and that the operator can read, together with their scope. Every other kind is skipped with a
// warning: the collector would not start with a kind that does not exist, and the operator cannot grant the collector
// access to a kind it cannot read itself. Kinds are returned with the group and plural resource name the API server
// uses, since the receiver only matches those, whereas the RESTMapper also resolves singular and mixed-case names.
func (m *OTelColResourceManager) resolveCollectedCustomResources(
	ctx context.Context,
	customResources []dash0v1alpha1.KubernetesObjectCollectionCustomResource,
	logger logd.Logger,
) []CollectedCustomResource {
	var collected []CollectedCustomResource
	seen := map[schema.GroupResource]bool{}
	for _, customResource := range customResources {
		listed := schema.GroupResource{Group: customResource.Group, Resource: customResource.Resource}
		kindLogger := logger.WithValues("customResource", listed.String())
		mapping, err := m.restMappingFor(listed)
		if err != nil {
			if meta.IsNoMatchError(err) {
				kindLogger.WarnTelemetryCollectionIssue(kindDoesNotExistMessage)
			} else {
				kindLogger.ErrorAsWarnTelemetryCollectionIssue(err, "Skipping a custom resource entry in "+
					"kubernetesObjectCollection.customResources, its scope cannot be determined.")
			}
			continue
		}
		served, err := m.servesResource(mapping.Resource)
		if err != nil {
			kindLogger.ErrorAsWarnTelemetryCollectionIssue(err, "Skipping a custom resource entry in "+
				"kubernetesObjectCollection.customResources, the kinds the API server serves cannot be read.")
			continue
		}
		if !served {
			kindLogger.WarnTelemetryCollectionIssue(kindDoesNotExistMessage)
			continue
		}
		groupResource := mapping.Resource.GroupResource()
		if groupResource != listed {
			kindLogger = logger.WithValues("customResource", groupResource.String())
		}
		if builtInCollectedResources[groupResource] {
			kindLogger.WarnTelemetryCollectionIssue("Skipping a custom resource entry in " +
				"kubernetesObjectCollection.customResources, the operator collects this kind anyway.")
			continue
		}
		if isDash0Group(groupResource.Group) {
			kindLogger.WarnTelemetryCollectionIssue("Skipping a custom resource entry in " +
				"kubernetesObjectCollection.customResources, the operator does not collect its own resources.")
			continue
		}
		if seen[groupResource] {
			kindLogger.WarnTelemetryCollectionIssue("Skipping a custom resource entry in " +
				"kubernetesObjectCollection.customResources, the kind is already listed.")
			continue
		}
		allowed, err := m.canReadObjects(ctx, groupResource)
		if err != nil {
			kindLogger.ErrorAsWarnTelemetryCollectionIssue(err, "Skipping a custom resource entry in "+
				"kubernetesObjectCollection.customResources, the operator's access cannot be checked.")
			continue
		}
		if !allowed {
			kindLogger.WarnTelemetryCollectionIssue("Skipping a custom resource entry in " +
				"kubernetesObjectCollection.customResources, the operator cannot read this kind. Add it with its " +
				"plural resource name to operator.kubernetesObjectCollection.customResources in the Helm values to " +
				"grant the access.")
			continue
		}
		seen[groupResource] = true
		collected = append(collected, CollectedCustomResource{
			Group:          groupResource.Group,
			Resource:       groupResource.Resource,
			Namespaced:     mapping.Scope.Name() == meta.RESTScopeNameNamespace,
			IncludeUpdates: pointers.ReadBoolPointerWithDefault(customResource.IncludeUpdates, false),
		})
	}
	return collected
}

const kindDoesNotExistMessage = "Skipping a custom resource entry in kubernetesObjectCollection.customResources, " +
	"the kind does not exist in the cluster."

func (m *OTelColResourceManager) restMappingFor(groupResource schema.GroupResource) (*meta.RESTMapping, error) {
	restMapper := m.RESTMapper()
	gvk, err := restMapper.KindFor(groupResource.WithVersion(""))
	if err != nil {
		return nil, err
	}
	return restMapper.RESTMapping(gvk.GroupKind(), gvk.Version)
}

// servesResource reports whether the API server currently serves the resource. The RESTMapper keeps resolving a kind
// from its cache after its custom resource definition has been removed, and the k8sobjects receiver, which looks kinds
// up by their plural name, would then watch a kind with the same name in another group instead.
func (m *OTelColResourceManager) servesResource(resource schema.GroupVersionResource) (bool, error) {
	resources, err := m.discoveryClient.ServerResourcesForGroupVersion(resource.GroupVersion().String())
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, apiResource := range resources.APIResources {
		if apiResource.Name == resource.Resource {
			return true, nil
		}
	}
	return false, nil
}

// canReadObjects reports whether the operator may get, list and watch objects of the given kind in all namespaces.
func (m *OTelColResourceManager) canReadObjects(ctx context.Context, groupResource schema.GroupResource) (bool, error) {
	for _, verb := range []string{"get", "list", "watch"} {
		review := &authorizationv1.SelfSubjectAccessReview{
			Spec: authorizationv1.SelfSubjectAccessReviewSpec{
				ResourceAttributes: &authorizationv1.ResourceAttributes{
					Group:    groupResource.Group,
					Resource: groupResource.Resource,
					Verb:     verb,
				},
			},
		}
		if err := m.Create(ctx, review); err != nil {
			return false, err
		}
		if !review.Status.Allowed {
			return false, nil
		}
	}
	return true, nil
}
