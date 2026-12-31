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

package wrapper

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/koderover/zadig/v2/pkg/setting"
)

func TestParseGatewayRoute_HTTPRoute(t *testing.T) {
	u := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "HTTPRoute",
			"metadata": map[string]interface{}{
				"name":              "order-http-route",
				"namespace":         "prod-env",
				"creationTimestamp": "2026-12-20T10:00:00Z",
			},
			"spec": map[string]interface{}{
				"hostnames": []interface{}{"api.example.com"},
				"parentRefs": []interface{}{
					map[string]interface{}{
						"name":        "shared-gw",
						"namespace":   "gateway-system",
						"sectionName": "https",
					},
				},
				"rules": []interface{}{
					map[string]interface{}{
						"backendRefs": []interface{}{
							map[string]interface{}{"name": "order-svc", "port": int64(8080)},
							map[string]interface{}{"name": "order-canary", "port": int64(8080)},
						},
					},
				},
			},
		},
	}

	route, err := ParseGatewayRoute(u)
	if err != nil || route == nil {
		t.Fatalf("expected non-nil GatewayRoute, err=%v", err)
	}
	if route.Kind != setting.HTTPRoute || route.Name != "order-http-route" || route.Namespace != "prod-env" {
		t.Fatalf("unexpected route identity: %+v", route)
	}
	if len(route.Hostnames) != 1 || route.Hostnames[0] != "api.example.com" {
		t.Fatalf("unexpected hostnames: %+v", route.Hostnames)
	}
	if len(route.BackendRefs) != 2 || route.BackendRefs[0].ServiceName != "order-svc" || route.BackendRefs[0].Kind != setting.Service || route.BackendRefs[0].Namespace != "prod-env" {
		t.Fatalf("unexpected backendRefs: %+v", route.BackendRefs)
	}
}

func TestEnrichGatewayRouteWithGateways_ListenerMatching(t *testing.T) {
	u := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "HTTPRoute",
			"metadata":   map[string]interface{}{"name": "api-route", "namespace": "prod-env"},
			"spec": map[string]interface{}{
				"hostnames": []interface{}{"api.example.com"},
				"parentRefs": []interface{}{
					map[string]interface{}{"name": "shared-gw", "namespace": "gateway-system"},
					map[string]interface{}{"group": "other.io", "kind": "Gateway", "name": "shared-gw", "namespace": "gateway-system"},
				},
			},
		},
	}

	gwUnstructured := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "Gateway",
			"metadata":   map[string]interface{}{"name": "shared-gw", "namespace": "gateway-system"},
			"spec": map[string]interface{}{
				"listeners": []interface{}{
					map[string]interface{}{"name": "tcp", "protocol": "TCP", "port": int64(9000)},
					map[string]interface{}{"name": "web", "protocol": "HTTP", "port": int64(80), "hostname": "web.example.com"},
					map[string]interface{}{"name": "api", "protocol": "HTTPS", "port": int64(443), "hostname": "*.example.com"},
				},
			},
			"status": map[string]interface{}{
				"addresses": []interface{}{map[string]interface{}{"type": "IPAddress", "value": "10.0.0.10"}},
			},
		},
	}

	route, err := ParseGatewayRoute(u)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	gwInfo, err := ParseGatewayInfo(gwUnstructured)
	if err != nil {
		t.Fatalf("unexpected gateway parse error: %v", err)
	}
	EnrichGatewayRouteWithGateways(route, map[types.NamespacedName]*GatewayInfo{
		{Namespace: "gateway-system", Name: "shared-gw"}: gwInfo,
	})

	ref0 := route.ParentRefs[0]
	if ref0.Protocol != "HTTPS" || ref0.GatewayPort != 443 {
		t.Fatalf("expected HTTPS:443 via wildcard hostname match (skipping TCP and web.example.com), got %s:%d", ref0.Protocol, ref0.GatewayPort)
	}
	if len(ref0.Addresses) != 1 || ref0.Addresses[0] != "10.0.0.10" {
		t.Fatalf("expected gateway address 10.0.0.10, got %+v", ref0.Addresses)
	}

	ref1 := route.ParentRefs[1]
	if ref1.Protocol != "" || ref1.GatewayPort != 0 || len(ref1.Addresses) != 0 {
		t.Fatalf("expected non-gateway-api group parentRef to be skipped, got %+v", ref1)
	}
}

func TestParseGatewayRoute_FallbackHostnameFromGateway(t *testing.T) {
	u := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "HTTPRoute",
			"metadata":   map[string]interface{}{"name": "order-http", "namespace": "prod-env"},
			"spec": map[string]interface{}{
				"parentRefs": []interface{}{
					map[string]interface{}{"name": "shared-gw", "namespace": "gateway-system", "sectionName": "https"},
				},
				"rules": []interface{}{
					map[string]interface{}{
						"backendRefs": []interface{}{
							map[string]interface{}{"name": "order-svc", "port": int64(8080)},
						},
					},
				},
			},
		},
	}

	route, err := ParseGatewayRoute(u)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	EnrichGatewayRouteWithGateways(route, map[types.NamespacedName]*GatewayInfo{
		{Namespace: "gateway-system", Name: "shared-gw"}: {
			Namespace: "gateway-system",
			Name:      "shared-gw",
			Addresses: []string{"10.0.0.10"},
			Listeners: []GatewayListenerInfo{
				{Name: "https", Hostname: "api.example.com", Protocol: "HTTPS", Port: 443},
			},
		},
	})

	if len(route.Hostnames) != 1 || route.Hostnames[0] != "api.example.com" {
		t.Fatalf("expected fallback hostname from gateway listener, got %+v", route.Hostnames)
	}
}
