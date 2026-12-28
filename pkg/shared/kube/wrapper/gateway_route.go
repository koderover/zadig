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
	"fmt"
	"strings"

	"github.com/samber/lo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/kube/resource"
	"github.com/koderover/zadig/v2/pkg/util"
)

// GatewayInfo holds the extracted listener and address metadata from a K8s Gateway object.
type GatewayInfo struct {
	Namespace string
	Name      string
	Addresses []string
	Listeners []GatewayListenerInfo
}

type GatewayListenerInfo struct {
	Name     string `json:"name"`
	Hostname string `json:"hostname"`
	Protocol string `json:"protocol"`
	Port     int32  `json:"port"`
}

type rawRouteParentStatus struct {
	Conditions []metav1.Condition `json:"conditions"`
}

type rawGatewayRoute struct {
	Spec struct {
		Hostnames  []string `json:"hostnames"`
		ParentRefs []struct {
			Group       string `json:"group"`
			Kind        string `json:"kind"`
			Namespace   string `json:"namespace"`
			Name        string `json:"name"`
			SectionName string `json:"sectionName"`
			Port        int32  `json:"port"`
		} `json:"parentRefs"`
		Rules []struct {
			Matches []struct {
				Path *struct {
					Type  string `json:"type"`
					Value string `json:"value"`
				} `json:"path"`
				Method      interface{}                      `json:"method"`
				Headers     []resource.GatewayRouteNameValue `json:"headers"`
				QueryParams []resource.GatewayRouteNameValue `json:"queryParams"`
			} `json:"matches"`
			BackendRefs []struct {
				Group     string `json:"group"`
				Kind      string `json:"kind"`
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
				Port      int32  `json:"port"`
				Weight    *int32 `json:"weight"`
			} `json:"backendRefs"`
		} `json:"rules"`
	} `json:"spec"`
	Status struct {
		Parents []rawRouteParentStatus `json:"parents"`
	} `json:"status"`
}

type rawGateway struct {
	Spec struct {
		Listeners []GatewayListenerInfo `json:"listeners"`
	} `json:"spec"`
	Status struct {
		Addresses []struct {
			Value string `json:"value"`
		} `json:"addresses"`
	} `json:"status"`
}

// ParseGatewayRoute converts an unstructured HTTPRoute or GRPCRoute into a resource.GatewayRoute.
func ParseGatewayRoute(u *unstructured.Unstructured) (*resource.GatewayRoute, error) {
	if u == nil {
		return nil, fmt.Errorf("nil unstructured gateway route")
	}

	var raw rawGatewayRoute
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &raw); err != nil {
		return nil, err
	}

	kind := u.GetKind()
	route := &resource.GatewayRoute{
		Name:       u.GetName(),
		Namespace:  u.GetNamespace(),
		Kind:       kind,
		APIVersion: u.GetAPIVersion(),
		Labels:     u.GetLabels(),
		Hostnames:  lo.Filter(raw.Spec.Hostnames, func(h string, _ int) bool { return h != "" }),
		ParentRefs: make([]resource.GatewayParentRef, 0, len(raw.Spec.ParentRefs)),
		Rules:      make([]resource.GatewayRouteRule, 0, len(raw.Spec.Rules)),
	}
	if ts := u.GetCreationTimestamp(); !ts.IsZero() {
		route.Age = util.Age(ts.Unix())
		route.CreationTime = ts.Time.Format("2006-01-02 15:04:05")
	}

	for _, pr := range raw.Spec.ParentRefs {
		if pr.Name == "" {
			continue
		}
		ref := resource.GatewayParentRef{
			Group:       pr.Group,
			Kind:        pr.Kind,
			Namespace:   pr.Namespace,
			Name:        pr.Name,
			SectionName: pr.SectionName,
			Port:        pr.Port,
		}
		if ref.Kind == "" {
			ref.Kind = setting.Gateway
		}
		if ref.Namespace == "" {
			ref.Namespace = route.Namespace
		}
		route.ParentRefs = append(route.ParentRefs, ref)
	}

	for _, r := range raw.Spec.Rules {
		rule := resource.GatewayRouteRule{
			Matches:     make([]resource.GatewayRouteMatch, 0, len(r.Matches)),
			BackendRefs: make([]resource.GatewayRouteBackend, 0, len(r.BackendRefs)),
		}
		for _, m := range r.Matches {
			match := resource.GatewayRouteMatch{
				Headers:     lo.Filter(m.Headers, func(h resource.GatewayRouteNameValue, _ int) bool { return h.Name != "" }),
				QueryParams: lo.Filter(m.QueryParams, func(q resource.GatewayRouteNameValue, _ int) bool { return q.Name != "" }),
			}
			if kind == setting.GRPCRoute {
				if mm, ok := m.Method.(map[string]interface{}); ok {
					match.GRPCMethodType, _ = mm["type"].(string)
					match.GRPCService, _ = mm["service"].(string)
					match.GRPCMethod, _ = mm["method"].(string)
				}
			} else {
				if m.Path != nil {
					match.PathType = m.Path.Type
					match.Path = m.Path.Value
				}
				match.Method, _ = m.Method.(string)
			}
			rule.Matches = append(rule.Matches, match)
		}
		for _, b := range r.BackendRefs {
			if b.Name == "" {
				continue
			}
			backend := resource.GatewayRouteBackend{
				Group:       b.Group,
				Kind:        b.Kind,
				ServiceName: b.Name,
				Namespace:   b.Namespace,
				Port:        b.Port,
				Weight:      b.Weight,
			}
			if backend.Kind == "" {
				backend.Kind = setting.Service
			}
			if backend.Namespace == "" {
				backend.Namespace = route.Namespace
			}
			rule.BackendRefs = append(rule.BackendRefs, backend)
		}
		route.Rules = append(route.Rules, rule)
	}

	route.Status = parseGatewayRouteStatus(raw.Status.Parents)
	return route, nil
}

func parseGatewayRouteStatus(parents []rawRouteParentStatus) *resource.GatewayRouteStatus {
	if len(parents) == 0 {
		return nil
	}

	status := &resource.GatewayRouteStatus{
		Accepted:     true,
		ResolvedRefs: true,
	}
	var hasAccepted, hasResolvedRefs bool
	var reasons, messages []string

	for _, p := range parents {
		for _, c := range p.Conditions {
			ok := c.Status == metav1.ConditionTrue
			switch c.Type {
			case "Accepted":
				hasAccepted = true
				status.Accepted = status.Accepted && ok
			case "ResolvedRefs":
				hasResolvedRefs = true
				status.ResolvedRefs = status.ResolvedRefs && ok
			default:
				continue
			}
			if !ok {
				if c.Reason != "" {
					reasons = append(reasons, c.Reason)
				}
				if c.Message != "" {
					messages = append(messages, c.Message)
				}
			}
		}
	}

	if !hasAccepted && !hasResolvedRefs {
		return nil
	}
	status.Accepted = status.Accepted && hasAccepted
	status.ResolvedRefs = status.ResolvedRefs && hasResolvedRefs
	status.Reason = strings.Join(lo.Uniq(reasons), "; ")
	status.Message = strings.Join(lo.Uniq(messages), "; ")
	return status
}

// ParseGatewayInfo extracts address and listener metadata from an unstructured Gateway.
func ParseGatewayInfo(u *unstructured.Unstructured) (*GatewayInfo, error) {
	if u == nil {
		return nil, fmt.Errorf("nil unstructured gateway")
	}
	var raw rawGateway
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &raw); err != nil {
		return nil, err
	}
	addresses := make([]string, 0, len(raw.Status.Addresses))
	for _, a := range raw.Status.Addresses {
		if a.Value != "" {
			addresses = append(addresses, a.Value)
		}
	}
	return &GatewayInfo{
		Namespace: u.GetNamespace(),
		Name:      u.GetName(),
		Addresses: addresses,
		Listeners: raw.Spec.Listeners,
	}, nil
}

// EnrichGatewayRouteWithGateways populates ParentRef address/protocol/port from resolved Gateways
// and falls back to matched Gateway listener hostnames when the route itself specifies no hostnames.
func EnrichGatewayRouteWithGateways(route *resource.GatewayRoute, gateways map[types.NamespacedName]*GatewayInfo) {
	if route == nil || len(gateways) == 0 {
		return
	}

	var fallbackHosts []string
	for i := range route.ParentRefs {
		ref := &route.ParentRefs[i]
		if !IsGatewayParentRef(*ref) {
			continue
		}
		ns := ref.Namespace
		if ns == "" {
			ns = route.Namespace
		}
		gw := gateways[types.NamespacedName{Namespace: ns, Name: ref.Name}]
		if gw == nil {
			continue
		}
		if len(gw.Addresses) > 0 {
			ref.Addresses = append([]string(nil), gw.Addresses...)
		}

		matched := selectMatchingListeners(route.Kind, route.Hostnames, *ref, gw.Listeners)
		for _, l := range matched {
			if l.Hostname != "" {
				fallbackHosts = append(fallbackHosts, l.Hostname)
			}
		}
		if best := pickPrimaryListener(matched); best != nil {
			ref.Protocol = best.Protocol
			ref.GatewayPort = best.Port
		}
	}

	if len(route.Hostnames) == 0 && len(fallbackHosts) > 0 {
		route.Hostnames = lo.Uniq(fallbackHosts)
	}
}

// IsGatewayParentRef checks whether a ParentRef targets a Gateway API Gateway resource.
func IsGatewayParentRef(ref resource.GatewayParentRef) bool {
	if ref.Group != "" && ref.Group != setting.GatewayAPIGroup {
		return false
	}
	return ref.Kind == "" || ref.Kind == setting.Gateway
}

func selectMatchingListeners(routeKind string, routeHostnames []string, ref resource.GatewayParentRef, listeners []GatewayListenerInfo) []GatewayListenerInfo {
	var matched []GatewayListenerInfo
	for _, l := range listeners {
		if ref.SectionName != "" && l.Name != ref.SectionName {
			continue
		}
		if ref.Port != 0 && l.Port != ref.Port {
			continue
		}
		if !listenerCompatibleWithRoute(routeKind, l.Protocol) {
			continue
		}
		if len(routeHostnames) > 0 && l.Hostname != "" && !hostnamesIntersect(l.Hostname, routeHostnames) {
			continue
		}
		matched = append(matched, l)
	}
	return matched
}

func listenerCompatibleWithRoute(routeKind, protocol string) bool {
	switch routeKind {
	case setting.HTTPRoute, setting.GRPCRoute:
		p := strings.ToUpper(protocol)
		return p == "HTTP" || p == "HTTPS"
	default:
		return true
	}
}

func hostnamesIntersect(listenerHost string, routeHosts []string) bool {
	for _, rh := range routeHosts {
		if hostnameMatches(listenerHost, rh) || hostnameMatches(rh, listenerHost) {
			return true
		}
	}
	return false
}

func hostnameMatches(pattern, host string) bool {
	pattern = strings.ToLower(strings.TrimSuffix(pattern, "."))
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if pattern == "" || pattern == "*" || pattern == host {
		return true
	}
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:]
		return len(host) > len(suffix) && strings.HasSuffix(host, suffix)
	}
	return false
}

// pickPrimaryListener prefers HTTPS over HTTP when multiple listeners match a ParentRef.
func pickPrimaryListener(listeners []GatewayListenerInfo) *GatewayListenerInfo {
	if len(listeners) == 0 {
		return nil
	}
	for i := range listeners {
		if strings.EqualFold(listeners[i].Protocol, "HTTPS") {
			return &listeners[i]
		}
	}
	return &listeners[0]
}
