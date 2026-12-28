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
	"sort"

	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/kube/resource"
	"github.com/koderover/zadig/v2/pkg/shared/kube/wrapper"
	"github.com/koderover/zadig/v2/pkg/tool/kube/getter"
)

// ListGatewayRoutes lists and parses HTTPRoute and/or GRPCRoute objects in namespace (sorted by Kind, Name)
// and returns the discovered GVK map so callers can enrich only filtered/paginated routes without re-running discovery.
func ListGatewayRoutes(clusterID, namespace, routeKind string, reader client.Reader, disc discovery.DiscoveryInterface, log *zap.SugaredLogger) ([]*resource.GatewayRoute, getter.GatewayAPIGVKs) {
	if reader == nil || disc == nil {
		return make([]*resource.GatewayRoute, 0), nil
	}

	rawRoutes, gvks, err := getter.ListUnstructuredGatewayRoutes(clusterID, namespace, routeKind, reader, disc)
	if err != nil && log != nil {
		log.Warnf("Failed to list gateway routes in namespace %s (cluster %s): %s", namespace, clusterID, err)
	}
	routes := make([]*resource.GatewayRoute, 0, len(rawRoutes))
	for _, raw := range rawRoutes {
		parsed, parseErr := wrapper.ParseGatewayRoute(raw)
		if parseErr != nil {
			if log != nil && raw != nil {
				log.Warnf("Failed to parse %s %s/%s: %v", raw.GetKind(), raw.GetNamespace(), raw.GetName(), parseErr)
			}
			continue
		}
		routes = append(routes, parsed)
	}

	sort.SliceStable(routes, func(i, j int) bool {
		if routes[i].Kind != routes[j].Kind {
			return routes[i].Kind < routes[j].Kind
		}
		return routes[i].Name < routes[j].Name
	})
	return routes, gvks
}

// EnrichGatewayRoutes resolves referenced Gateways (including cross-namespace parentRefs) on demand
// using an already-discovered Gateway GVK and per-call caching so each Gateway is fetched at most once.
func EnrichGatewayRoutes(clusterID string, routes []*resource.GatewayRoute, gatewayGVK schema.GroupVersionKind, reader client.Reader, log *zap.SugaredLogger) {
	if len(routes) == 0 || gatewayGVK.Kind == "" || reader == nil {
		return
	}

	cache := make(map[types.NamespacedName]*wrapper.GatewayInfo)
	for _, route := range routes {
		if route == nil {
			continue
		}
		for _, ref := range route.ParentRefs {
			if !wrapper.IsGatewayParentRef(ref) {
				continue
			}
			ns := ref.Namespace
			if ns == "" {
				ns = route.Namespace
			}
			key := types.NamespacedName{Namespace: ns, Name: ref.Name}
			if _, loaded := cache[key]; loaded {
				continue
			}
			rawGW, found, err := getter.GetUnstructuredGatewayByGVK(key.Namespace, key.Name, gatewayGVK, reader)
			if err != nil {
				if log != nil {
					log.Warnf("Failed to get gateway %s in cluster %s: %s", key.String(), clusterID, err)
				}
				cache[key] = nil
				continue
			}
			if !found || rawGW == nil {
				cache[key] = nil
				continue
			}
			gwInfo, parseErr := wrapper.ParseGatewayInfo(rawGW)
			if parseErr != nil {
				if log != nil {
					log.Warnf("Failed to parse Gateway %s: %v", key.String(), parseErr)
				}
				cache[key] = nil
				continue
			}
			cache[key] = gwInfo
		}
		wrapper.EnrichGatewayRouteWithGateways(route, cache)
	}
}

// ListEnrichedGatewayRoutes lists, parses, and enriches HTTPRoute/GRPCRoute objects in namespace.
func ListEnrichedGatewayRoutes(clusterID, namespace, routeKind string, reader client.Reader, disc discovery.DiscoveryInterface, log *zap.SugaredLogger) []*resource.GatewayRoute {
	routes, gvks := ListGatewayRoutes(clusterID, namespace, routeKind, reader, disc, log)
	EnrichGatewayRoutes(clusterID, routes, gvks[setting.Gateway], reader, log)
	return routes
}

// MatchWorkloadServiceNames returns all K8s Service names in allServices whose non-empty selector matches
// any workload's Pod template labels (falling back to Selector.MatchLabels if template labels are empty).
func MatchWorkloadServiceNames(workloads []*Workload, allServices []*corev1.Service) sets.Set[string] {
	matched := sets.New[string]()
	if len(workloads) == 0 || len(allServices) == 0 {
		return matched
	}

	for _, w := range workloads {
		if w == nil {
			continue
		}
		podLabelMap := w.Spec.Labels
		if len(podLabelMap) == 0 && w.Selector != nil {
			podLabelMap = w.Selector.MatchLabels
		}
		if len(podLabelMap) == 0 {
			continue
		}
		podLabels := labels.Set(podLabelMap)
		for _, svc := range allServices {
			if len(svc.Spec.Selector) == 0 {
				continue
			}
			if labels.SelectorFromValidatedSet(svc.Spec.Selector).Matches(podLabels) {
				matched.Insert(svc.Name)
			}
		}
	}
	return matched
}

// FilterGatewayRoutes filters an already-sorted slice of GatewayRoutes by declared route keys ("Kind/Name")
// or targeted K8s Service names in namespace, preserving sort order without duplicates.
func FilterGatewayRoutes(routes []*resource.GatewayRoute, namespace string, services, declared sets.Set[string]) []*resource.GatewayRoute {
	result := make([]*resource.GatewayRoute, 0)
	if len(routes) == 0 || (services.Len() == 0 && declared.Len() == 0) {
		return result
	}

	for _, route := range routes {
		if route == nil {
			continue
		}
		if declared.Has(route.Kind+"/"+route.Name) || routeMatchesServices(route, namespace, services) {
			result = append(result, route)
		}
	}
	return result
}

func routeMatchesServices(route *resource.GatewayRoute, namespace string, services sets.Set[string]) bool {
	if services.Len() == 0 {
		return false
	}
	for _, rule := range route.Rules {
		for _, backend := range rule.BackendRefs {
			if backend.Group != "" || (backend.Kind != "" && backend.Kind != setting.Service) {
				continue
			}
			if namespace != "" && backend.Namespace != "" && backend.Namespace != namespace {
				continue
			}
			if services.Has(backend.ServiceName) {
				return true
			}
		}
	}
	return false
}
