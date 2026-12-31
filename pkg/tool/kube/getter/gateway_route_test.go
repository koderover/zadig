/*
Copyright 2026 The KodeRover Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package getter

import (
	"context"
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/koderover/zadig/v2/pkg/setting"
)

type trackingReader struct {
	client.Reader
	forbiddenKind string
	listedKinds   []string
}

func (r *trackingReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if u, ok := list.(*unstructured.UnstructuredList); ok {
		r.listedKinds = append(r.listedKinds, u.GetKind())
		if r.forbiddenKind != "" && u.GetKind() == r.forbiddenKind+"List" {
			return apierrors.NewForbidden(schema.GroupResource{Group: setting.GatewayAPIGroup, Resource: "httproutes"}, "", nil)
		}
	}
	return r.Reader.List(ctx, list, opts...)
}

type flakyDiscovery struct {
	*fakediscovery.FakeDiscovery
	err error
}

func (f *flakyDiscovery) ServerResourcesForGroupVersion(groupVersion string) (*metav1.APIResourceList, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.FakeDiscovery.ServerResourcesForGroupVersion(groupVersion)
}

func newFakeDiscovery(resources ...*metav1.APIResourceList) *fakediscovery.FakeDiscovery {
	return &fakediscovery.FakeDiscovery{
		Fake: &k8stesting.Fake{Resources: resources},
	}
}

func TestDiscoverGatewayAPIGVKs_AndTransientErrorNotCached(t *testing.T) {
	gatewayAPIDiscoveryCache.Flush()

	// Explicit NotFound -> cached as empty
	notFoundDisc := &flakyDiscovery{
		FakeDiscovery: newFakeDiscovery(),
		err:           apierrors.NewNotFound(schema.GroupResource{Group: setting.GatewayAPIGroup}, "v1"),
	}
	gvks, err := DiscoverGatewayAPIGVKs("cluster-notfound", notFoundDisc)
	if err != nil {
		t.Fatalf("expected nil error on 404 NotFound, got %v", err)
	}
	if len(gvks) != 0 {
		t.Fatalf("expected empty GVKs, got %+v", gvks)
	}
	if _, cached := gatewayAPIDiscoveryCache.Get("cluster-notfound"); !cached {
		t.Fatal("expected explicit 404 NotFound to be cached")
	}

	// Transient timeout/network error -> MUST NOT be cached
	transientDisc := &flakyDiscovery{
		FakeDiscovery: newFakeDiscovery(),
		err:           errors.New("i/o timeout"),
	}
	if _, err = DiscoverGatewayAPIGVKs("cluster-flaky", transientDisc); err == nil {
		t.Fatal("expected transient discovery error to be returned")
	}
	if _, cached := gatewayAPIDiscoveryCache.Get("cluster-flaky"); cached {
		t.Fatal("transient discovery error must not be cached")
	}

	// v1beta1 fallback
	betaDisc := newFakeDiscovery(&metav1.APIResourceList{
		GroupVersion: "gateway.networking.k8s.io/v1beta1",
		APIResources: []metav1.APIResource{{Kind: setting.Gateway}, {Kind: setting.HTTPRoute}},
	})
	gvks, err = DiscoverGatewayAPIGVKs("cluster-beta", betaDisc)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gvks[setting.HTTPRoute].Version != GatewayAPIV1Beta1 || gvks[setting.Gateway].Version != GatewayAPIV1Beta1 {
		t.Fatalf("unexpected v1beta1 discovery result: %+v", gvks)
	}
}

func TestListUnstructuredGatewayRoutes_SuccessAndForbidden(t *testing.T) {
	gatewayAPIDiscoveryCache.Flush()

	disc := newFakeDiscovery(&metav1.APIResourceList{
		GroupVersion: "gateway.networking.k8s.io/v1",
		APIResources: []metav1.APIResource{{Kind: setting.HTTPRoute}},
	})

	httpRoute := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "HTTPRoute",
			"metadata":   map[string]interface{}{"name": "web-route", "namespace": "dev"},
		},
	}

	baseClient := fake.NewClientBuilder().WithScheme(runtime.NewScheme()).WithObjects(httpRoute).Build()

	routes, gvks, err := ListUnstructuredGatewayRoutes("cluster-v1", "dev", baseClient, disc)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gvks[setting.HTTPRoute].Version != GatewayAPIVersionV1 {
		t.Fatalf("expected discovered GVKs to be returned, got %+v", gvks)
	}
	if len(routes) != 1 || routes[0].GetName() != "web-route" {
		t.Fatalf("expected web-route, got %+v", routes)
	}

	forbiddenReader := &trackingReader{Reader: baseClient, forbiddenKind: setting.HTTPRoute}
	routes, _, err = ListUnstructuredGatewayRoutes("cluster-v1", "dev", forbiddenReader, disc)
	if err == nil {
		t.Fatal("expected forbidden error")
	}
	if len(routes) != 0 {
		t.Fatalf("expected empty routes on forbidden, got %+v", routes)
	}
}

func TestListUnstructuredGateways(t *testing.T) {
	gatewayAPIDiscoveryCache.Flush()

	disc := newFakeDiscovery(&metav1.APIResourceList{
		GroupVersion: "gateway.networking.k8s.io/v1",
		APIResources: []metav1.APIResource{{Kind: setting.Gateway}},
	})
	gw := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "Gateway",
			"metadata":   map[string]interface{}{"name": "env-gw", "namespace": "dev"},
		},
	}
	baseClient := fake.NewClientBuilder().WithScheme(runtime.NewScheme()).WithObjects(gw).Build()

	items, err := ListUnstructuredGateways("cluster-gw", "dev", baseClient, disc)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 || items[0].GetName() != "env-gw" {
		t.Fatalf("expected env-gw, got %+v", items)
	}
}
