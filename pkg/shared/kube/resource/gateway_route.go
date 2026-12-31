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
	Name         string                `json:"name"`
	Namespace    string                `json:"-"`
	Kind         string                `json:"kind"`
	Hostnames    []string              `json:"hostnames"`
	ParentRefs   []GatewayParentRef    `json:"parent_refs"`
	BackendRefs  []GatewayRouteBackend `json:"-"`
	CreationTime string                `json:"creation_time,omitempty"`
}

type GatewayParentRef struct {
	Group       string   `json:"-"`
	Kind        string   `json:"-"`
	Namespace   string   `json:"namespace,omitempty"`
	Name        string   `json:"name"`
	SectionName string   `json:"-"`
	Port        int32    `json:"-"`
	Addresses   []string `json:"addresses,omitempty"`
	Protocol    string   `json:"protocol,omitempty"`
	GatewayPort int32    `json:"gateway_port,omitempty"`
}

type GatewayRouteBackend struct {
	Group       string
	Kind        string
	ServiceName string
	Namespace   string
}
