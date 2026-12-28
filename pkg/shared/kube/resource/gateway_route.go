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

package resource

type GatewayRoute struct {
	Name         string              `json:"name"`
	Namespace    string              `json:"namespace"`
	Kind         string              `json:"kind"`
	APIVersion   string              `json:"api_version"`
	Labels       map[string]string   `json:"labels,omitempty"`
	Hostnames    []string            `json:"hostnames"`
	ParentRefs   []GatewayParentRef  `json:"parent_refs"`
	Rules        []GatewayRouteRule  `json:"rules"`
	Status       *GatewayRouteStatus `json:"status,omitempty"`
	Age          string              `json:"age"`
	CreationTime string              `json:"creation_time,omitempty"`
}

type GatewayParentRef struct {
	Group       string   `json:"group,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	Namespace   string   `json:"namespace,omitempty"`
	Name        string   `json:"name"`
	SectionName string   `json:"section_name,omitempty"`
	Port        int32    `json:"port,omitempty"`
	Addresses   []string `json:"addresses,omitempty"`
	Protocol    string   `json:"protocol,omitempty"`
	GatewayPort int32    `json:"gateway_port,omitempty"`
}

type GatewayRouteRule struct {
	Matches     []GatewayRouteMatch   `json:"matches,omitempty"`
	BackendRefs []GatewayRouteBackend `json:"backend_refs"`
}

type GatewayRouteMatch struct {
	// HTTPRoute match fields
	PathType string `json:"path_type,omitempty"`
	Path     string `json:"path,omitempty"`
	Method   string `json:"method,omitempty"`
	// GRPCRoute match fields
	GRPCMethodType string `json:"grpc_method_type,omitempty"`
	GRPCService    string `json:"grpc_service,omitempty"`
	GRPCMethod     string `json:"grpc_method,omitempty"`
	// Common match fields
	Headers     []GatewayRouteNameValue `json:"headers,omitempty"`
	QueryParams []GatewayRouteNameValue `json:"query_params,omitempty"`
}

type GatewayRouteNameValue struct {
	Type  string `json:"type,omitempty"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

type GatewayRouteBackend struct {
	Group       string `json:"group,omitempty"`
	Kind        string `json:"kind,omitempty"`
	ServiceName string `json:"service_name"`
	Namespace   string `json:"namespace,omitempty"`
	Port        int32  `json:"port,omitempty"`
	Weight      *int32 `json:"weight,omitempty"`
}

type GatewayRouteStatus struct {
	Accepted     bool   `json:"accepted"`
	ResolvedRefs bool   `json:"resolved_refs"`
	Reason       string `json:"reason,omitempty"`
	Message      string `json:"message,omitempty"`
}
