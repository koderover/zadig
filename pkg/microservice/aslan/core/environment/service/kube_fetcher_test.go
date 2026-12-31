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

import "testing"

func TestHandlePageFilter_ResourcesAndWorkloads(t *testing.T) {
	makeResp := func() *K8sResourceResp {
		return &K8sResourceResp{
			Count: 2,
			Resources: []SortableByCreationTime{
				&ResourceGatewayRoute{ResourceCommon: &ResourceCommon{Name: "r1"}},
				&ResourceGatewayRoute{ResourceCommon: &ResourceCommon{Name: "r2"}},
			},
		}
	}

	p1 := makeResp().handlePageFilter(1, 1)
	if len(p1.Resources) != 1 || p1.Resources[0].(*ResourceGatewayRoute).Name != "r1" {
		t.Fatalf("expected page 1 to return [r1], got %+v", p1.Resources)
	}

	p2 := makeResp().handlePageFilter(2, 1)
	if len(p2.Resources) != 1 || p2.Resources[0].(*ResourceGatewayRoute).Name != "r2" {
		t.Fatalf("expected page 2 to return [r2], got %+v", p2.Resources)
	}

	p3 := makeResp().handlePageFilter(3, 1)
	if len(p3.Resources) != 0 {
		t.Fatalf("expected page 3 to return empty slice, got %+v", p3.Resources)
	}

	all := makeResp().handlePageFilter(0, 0)
	if len(all.Resources) != 2 {
		t.Fatalf("expected page=0 to return all 2 resources, got %d", len(all.Resources))
	}
}
