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

package service

import (
	"context"
	"testing"

	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/sets"
	fakediscovery "k8s.io/client-go/discovery/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/koderover/zadig/v2/pkg/setting"
)

type countingReader struct {
	client.Reader
	getCalls int
}

func (c *countingReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	c.getCalls++
	return c.Reader.Get(ctx, key, obj, opts...)
}

func TestGatewayRoutes_PodTemplateMatchingAndOnDemandGatewayCache(t *testing.T) {
	disc := &fakediscovery.FakeDiscovery{
		Fake: &k8stesting.Fake{
			Resources: []*metav1.APIResourceList{
				{
					GroupVersion: "gateway.networking.k8s.io/v1",
					APIResources: []metav1.APIResource{
						{Kind: setting.Gateway},
						{Kind: setting.HTTPRoute},
						{Kind: setting.GRPCRoute},
					},
				},
			},
		},
	}

	sharedGW := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "Gateway",
			"metadata":   map[string]interface{}{"name": "public-gw", "namespace": "gateway-system"},
			"spec": map[string]interface{}{
				"listeners": []interface{}{
					map[string]interface{}{"name": "https", "protocol": "HTTPS", "port": int64(443)},
				},
			},
			"status": map[string]interface{}{
				"addresses": []interface{}{map[string]interface{}{"type": "IPAddress", "value": "203.0.113.10"}},
			},
		},
	}

	httpRoute := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "HTTPRoute",
			"metadata":   map[string]interface{}{"name": "app-http", "namespace": "biz-env"},
			"spec": map[string]interface{}{
				"hostnames":  []interface{}{"app.example.com"},
				"parentRefs": []interface{}{map[string]interface{}{"name": "public-gw", "namespace": "gateway-system", "sectionName": "https"}},
				"rules": []interface{}{
					map[string]interface{}{
						"backendRefs": []interface{}{map[string]interface{}{"name": "app-v1-svc", "port": int64(80)}},
					},
				},
			},
		},
	}

	grpcRoute := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "GRPCRoute",
			"metadata":   map[string]interface{}{"name": "app-grpc", "namespace": "biz-env"},
			"spec": map[string]interface{}{
				"hostnames":  []interface{}{"grpc.example.com"},
				"parentRefs": []interface{}{map[string]interface{}{"name": "public-gw", "namespace": "gateway-system", "sectionName": "https"}},
				"rules": []interface{}{
					map[string]interface{}{
						"backendRefs": []interface{}{map[string]interface{}{"name": "app-grpc-svc", "port": int64(9090)}},
					},
				},
			},
		},
	}

	reader := &countingReader{
		Reader: fake.NewClientBuilder().
			WithScheme(runtime.NewScheme()).
			WithObjects(sharedGW, httpRoute, grpcRoute).
			Build(),
	}

	routes := ListEnrichedGatewayRoutes("cluster-svc-test", "biz-env", "", reader, disc, zap.NewNop().Sugar())
	if len(routes) != 2 {
		t.Fatalf("expected 2 enriched routes, got %d", len(routes))
	}
	// Both routes reference the same cross-ns Gateway; it should be fetched exactly ONCE.
	if reader.getCalls != 1 {
		t.Fatalf("expected shared Gateway to be fetched once via request cache, got %d calls", reader.getCalls)
	}

	// Workload whose Pod template has extra label "version: v1" not present in Selector.MatchLabels
	workload := &Workload{
		Name:     "app",
		Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "demo"}},
		Spec: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels: map[string]string{"app": "demo", "version": "v1"},
			},
		},
	}
	allServices := []*corev1.Service{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "app-v1-svc", Namespace: "biz-env"},
			Spec:       corev1.ServiceSpec{Selector: map[string]string{"version": "v1"}},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "app-grpc-svc", Namespace: "biz-env"},
			Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "demo"}},
		},
		{
			// Selectorless service must NOT match
			ObjectMeta: metav1.ObjectMeta{Name: "headless-no-selector", Namespace: "biz-env"},
			Spec:       corev1.ServiceSpec{},
		},
	}

	matchedSvcs := MatchWorkloadServiceNames([]*Workload{workload}, allServices)
	if !matchedSvcs.Equal(sets.New("app-v1-svc", "app-grpc-svc")) {
		t.Fatalf("expected both app-v1-svc and app-grpc-svc (and not selectorless svc), got %+v", matchedSvcs.UnsortedList())
	}

	// FilterGatewayRoutes deduplicates declared + service-matched routes and preserves Kind/Name order
	filtered := FilterGatewayRoutes(routes, "biz-env", matchedSvcs, sets.New("HTTPRoute/app-http"))
	if len(filtered) != 2 || filtered[0].Kind != setting.GRPCRoute || filtered[1].Kind != setting.HTTPRoute {
		t.Fatalf("expected 2 sorted deduplicated routes, got %+v", filtered)
	}
}
