// SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package otelcolresources

import (
	"context"
	"errors"
	"strings"

	"github.com/go-logr/logr/funcr"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	clienttesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	dash0v1alpha1 "github.com/dash0hq/dash0-operator/api/operator/v1alpha1"
	"github.com/dash0hq/dash0-operator/internal/util/logd"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The Kubernetes object collection of custom resources", func() {
	var (
		logged []string
		logger logd.Logger
		// readable lists the kinds the operator may read, keyed by group/resource.
		readable map[schema.GroupResource]bool
		// accessReviewError, if set, is returned for every SelfSubjectAccessReview.
		accessReviewError error
		// served lists the resources the API server serves, keyed by group version.
		served  map[string][]metav1.APIResource
		manager *OTelColResourceManager
	)

	BeforeEach(func() {
		logged = nil
		logger = logd.NewLogger(funcr.New(func(_ string, args string) {
			logged = append(logged, args)
		}, funcr.Options{}))
		readable = map[schema.GroupResource]bool{}
		accessReviewError = nil
		served = map[string][]metav1.APIResource{
			"cert-manager.io/v1":          {{Name: "certificates"}, {Name: "clusterissuers"}},
			"apps/v1":                     {{Name: "deployments"}},
			"operator.dash0.com/v1alpha1": {{Name: "dash0operatorconfigurations"}},
		}

		restMapper := meta.NewDefaultRESTMapper(nil)
		restMapper.Add(
			schema.GroupVersionKind{Group: "cert-manager.io", Version: "v1", Kind: "Certificate"},
			meta.RESTScopeNamespace,
		)
		restMapper.Add(
			schema.GroupVersionKind{Group: "cert-manager.io", Version: "v1", Kind: "ClusterIssuer"},
			meta.RESTScopeRoot,
		)
		restMapper.Add(schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}, meta.RESTScopeNamespace)
		restMapper.Add(
			schema.GroupVersionKind{Group: "operator.dash0.com", Version: "v1alpha1", Kind: "Dash0OperatorConfiguration"},
			meta.RESTScopeRoot,
		)

		k8sClient := fake.NewClientBuilder().
			WithScheme(clientgoscheme.Scheme).
			WithRESTMapper(restMapper).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(
					ctx context.Context,
					c client.WithWatch,
					obj client.Object,
					opts ...client.CreateOption,
				) error {
					review, isReview := obj.(*authorizationv1.SelfSubjectAccessReview)
					if !isReview {
						return c.Create(ctx, obj, opts...)
					}
					if accessReviewError != nil {
						return accessReviewError
					}
					attributes := review.Spec.ResourceAttributes
					Expect(attributes.Namespace).To(BeEmpty())
					review.Status.Allowed =
						readable[schema.GroupResource{Group: attributes.Group, Resource: attributes.Resource}]
					return nil
				},
			}).
			Build()
		manager = &OTelColResourceManager{Client: k8sClient}
	})

	resolve := func(customResources ...dash0v1alpha1.KubernetesObjectCollectionCustomResource) []CollectedCustomResource {
		fake := &clienttesting.Fake{}
		for groupVersion, resources := range served {
			fake.Resources = append(fake.Resources, &metav1.APIResourceList{
				GroupVersion: groupVersion,
				APIResources: resources,
			})
		}
		manager.discoveryClient = &fakediscovery.FakeDiscovery{Fake: fake}
		return manager.resolveCollectedCustomResources(context.Background(), customResources, logger)
	}

	It("should determine the scope of readable kinds and default to not collecting updates", func() {
		readable[schema.GroupResource{Group: "cert-manager.io", Resource: "certificates"}] = true
		readable[schema.GroupResource{Group: "cert-manager.io", Resource: "clusterissuers"}] = true

		Expect(resolve(
			dash0v1alpha1.KubernetesObjectCollectionCustomResource{Group: "cert-manager.io", Resource: "certificates"},
			dash0v1alpha1.KubernetesObjectCollectionCustomResource{
				Group:          "cert-manager.io",
				Resource:       "clusterissuers",
				IncludeUpdates: new(true),
			},
		)).To(Equal([]CollectedCustomResource{
			{Group: "cert-manager.io", Resource: "certificates", Namespaced: true},
			{Group: "cert-manager.io", Resource: "clusterissuers", IncludeUpdates: true},
		}))
		Expect(logged).To(BeEmpty())
	})

	It("should collect a kind listed with a singular or mixed-case name under its plural resource name", func() {
		readable[schema.GroupResource{Group: "cert-manager.io", Resource: "certificates"}] = true

		Expect(resolve(
			dash0v1alpha1.KubernetesObjectCollectionCustomResource{Group: "cert-manager.io", Resource: "Certificate"},
		)).To(Equal([]CollectedCustomResource{
			{Group: "cert-manager.io", Resource: "certificates", Namespaced: true},
		}))
		Expect(logged).To(BeEmpty())
	})

	It("should collect a kind that is listed twice only once", func() {
		readable[schema.GroupResource{Group: "cert-manager.io", Resource: "certificates"}] = true

		Expect(resolve(
			dash0v1alpha1.KubernetesObjectCollectionCustomResource{Group: "cert-manager.io", Resource: "certificates"},
			dash0v1alpha1.KubernetesObjectCollectionCustomResource{Group: "cert-manager.io", Resource: "certificate"},
		)).To(Equal([]CollectedCustomResource{
			{Group: "cert-manager.io", Resource: "certificates", Namespaced: true},
		}))
		Expect(strings.Join(logged, "\n")).To(ContainSubstring("the kind is already listed"))
	})

	DescribeTable("should skip a kind with a warning",
		func(customResource dash0v1alpha1.KubernetesObjectCollectionCustomResource, expectedLogMessage string) {
			readable[schema.GroupResource{Group: "apps", Resource: "deployments"}] = true
			readable[schema.GroupResource{Group: "operator.dash0.com", Resource: "dash0operatorconfigurations"}] = true
			readable[schema.GroupResource{Group: "example.com", Resource: "widgets"}] = true

			Expect(resolve(customResource)).To(BeEmpty())
			Expect(strings.Join(logged, "\n")).To(ContainSubstring(expectedLogMessage))
		},
		Entry("that is collected anyway",
			dash0v1alpha1.KubernetesObjectCollectionCustomResource{Group: "apps", Resource: "deployments"},
			"the operator collects this kind anyway"),
		Entry("that belongs to the operator itself",
			dash0v1alpha1.KubernetesObjectCollectionCustomResource{
				Group:    "operator.dash0.com",
				Resource: "dash0operatorconfigurations",
			},
			"the operator does not collect its own resources"),
		Entry("that does not exist",
			dash0v1alpha1.KubernetesObjectCollectionCustomResource{Group: "example.com", Resource: "widgets"},
			"the kind does not exist in the cluster"),
		Entry("that the operator cannot read",
			dash0v1alpha1.KubernetesObjectCollectionCustomResource{Group: "cert-manager.io", Resource: "certificates"},
			"the operator cannot read this kind"),
	)

	It("should skip a kind whose definition has been removed but that the RESTMapper still resolves", func() {
		manager.RESTMapper().(*meta.DefaultRESTMapper).Add(
			schema.GroupVersionKind{Group: "serving.knative.dev", Version: "v1", Kind: "Service"},
			meta.RESTScopeNamespace,
		)
		readable[schema.GroupResource{Group: "serving.knative.dev", Resource: "services"}] = true

		Expect(resolve(
			dash0v1alpha1.KubernetesObjectCollectionCustomResource{Group: "serving.knative.dev", Resource: "services"},
		)).To(BeEmpty())
		Expect(strings.Join(logged, "\n")).To(ContainSubstring("the kind does not exist in the cluster"))
	})

	It("should skip a kind if the kinds the API server serves cannot be read", func() {
		readable[schema.GroupResource{Group: "cert-manager.io", Resource: "certificates"}] = true
		fake := &clienttesting.Fake{}
		fake.AddReactor("get", "resource", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("connection refused")
		})
		manager.discoveryClient = &fakediscovery.FakeDiscovery{Fake: fake}

		Expect(manager.resolveCollectedCustomResources(context.Background(),
			[]dash0v1alpha1.KubernetesObjectCollectionCustomResource{
				{Group: "cert-manager.io", Resource: "certificates"},
			}, logger)).To(BeEmpty())
		Expect(strings.Join(logged, "\n")).To(ContainSubstring("the kinds the API server serves cannot be read"))
	})

	It("should skip a kind if the operator's access cannot be checked", func() {
		accessReviewError = errors.New("connection refused")

		Expect(resolve(
			dash0v1alpha1.KubernetesObjectCollectionCustomResource{Group: "cert-manager.io", Resource: "certificates"},
		)).To(BeEmpty())
		Expect(strings.Join(logged, "\n")).To(ContainSubstring("the operator's access cannot be checked"))
	})
})
