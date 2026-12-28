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
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/koderover/zadig/v2/pkg/setting"
)

func TestParseGatewayRoute_HTTPRouteAndZeroWeight(t *testing.T) {
	u := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "HTTPRoute",
			"metadata": map[string]interface{}{
				"name":              "order-http-route",
				"namespace":         "prod-env",
				"creationTimestamp": "2026-12-20T10:00:00Z",
				"labels":            map[string]interface{}{"app": "order"},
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
						"matches": []interface{}{
							map[string]interface{}{
								"path":   map[string]interface{}{"type": "PathPrefix", "value": "/api/v1/orders"},
								"method": "GET",
								"headers": []interface{}{
									map[string]interface{}{"type": "Exact", "name": "x-env", "value": "canary"},
								},
							},
						},
						"backendRefs": []interface{}{
							map[string]interface{}{"name": "order-svc", "port": int64(8080), "weight": int64(100)},
							map[string]interface{}{"name": "order-drained", "port": int64(8080), "weight": int64(0)},
						},
					},
				},
			},
			"status": map[string]interface{}{
				"parents": []interface{}{
					map[string]interface{}{
						"conditions": []interface{}{
							map[string]interface{}{"type": "Accepted", "status": "True", "reason": "Accepted"},
							map[string]interface{}{"type": "ResolvedRefs", "status": "False", "reason": "BackendNotFound", "message": "Service order-drained not found"},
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
	if len(route.Rules) != 1 || len(route.Rules[0].BackendRefs) != 2 {
		t.Fatalf("unexpected rules: %+v", route.Rules)
	}
	b0, b1 := route.Rules[0].BackendRefs[0], route.Rules[0].BackendRefs[1]
	if b0.Weight == nil || *b0.Weight != 100 {
		t.Fatalf("expected weight 100, got %+v", b0.Weight)
	}
	if b1.Weight == nil || *b1.Weight != 0 {
		t.Fatalf("expected explicit weight 0 to be preserved, got %+v", b1.Weight)
	}
	bs, err := json.Marshal(b1)
	if err != nil || !strings.Contains(string(bs), `"weight":0`) {
		t.Fatalf("expected JSON to preserve explicit weight:0, got %s (err=%v)", string(bs), err)
	}
	if route.Status == nil || !route.Status.Accepted || route.Status.ResolvedRefs || route.Status.Reason != "BackendNotFound" {
		t.Fatalf("unexpected status: %+v", route.Status)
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

	// Non-Gateway API group parentRef must NOT be enriched
	ref1 := route.ParentRefs[1]
	if ref1.Protocol != "" || ref1.GatewayPort != 0 || len(ref1.Addresses) != 0 {
		t.Fatalf("expected non-gateway-api group parentRef to be skipped, got %+v", ref1)
	}
}

func TestParseGatewayRoute_GRPCRouteFallbackHostname(t *testing.T) {
	u := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "gateway.networking.k8s.io/v1",
			"kind":       "GRPCRoute",
			"metadata":   map[string]interface{}{"name": "order-grpc", "namespace": "prod-env"},
			"spec": map[string]interface{}{
				"parentRefs": []interface{}{
					map[string]interface{}{"name": "shared-gw", "namespace": "gateway-system", "sectionName": "grpc"},
				},
				"rules": []interface{}{
					map[string]interface{}{
						"matches": []interface{}{
							map[string]interface{}{
								"method": map[string]interface{}{"type": "Exact", "service": "order.OrderService", "method": "CreateOrder"},
							},
						},
						"backendRefs": []interface{}{
							map[string]interface{}{"name": "order-grpc-svc", "port": int64(9090)},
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
				{Name: "grpc", Hostname: "grpc.example.com", Protocol: "HTTPS", Port: 443},
			},
		},
	})

	gm := route.Rules[0].Matches[0]
	if gm.GRPCService != "order.OrderService" || gm.GRPCMethod != "CreateOrder" || gm.GRPCMethodType != "Exact" {
		t.Fatalf("unexpected grpc match: %+v", gm)
	}
	if len(route.Hostnames) != 1 || route.Hostnames[0] != "grpc.example.com" {
		t.Fatalf("expected fallback hostname from gateway listener, got %+v", route.Hostnames)
	}
}
