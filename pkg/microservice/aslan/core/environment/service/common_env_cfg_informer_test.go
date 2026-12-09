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
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
)

func TestShouldHandleWorkloadUpdate(t *testing.T) {
	tests := []struct {
		name string
		old  *appsv1.Deployment
		new  *appsv1.Deployment
		want bool
	}{
		{
			name: "same resource version (resync)",
			old:  &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{ResourceVersion: "10", Generation: 2}},
			new:  &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{ResourceVersion: "10", Generation: 2}},
			want: false,
		},
		{
			name: "status only update with unchanged generation and service label",
			old: &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
				ResourceVersion: "10",
				Generation:      2,
				Labels:          map[string]string{setting.ServiceLabel: "svc-a"},
			}},
			new: &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
				ResourceVersion: "11",
				Generation:      2,
				Labels:          map[string]string{setting.ServiceLabel: "svc-a"},
			}},
			want: false,
		},
		{
			name: "spec update increments generation",
			old: &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
				ResourceVersion: "10",
				Generation:      2,
				Labels:          map[string]string{setting.ServiceLabel: "svc-a"},
			}},
			new: &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
				ResourceVersion: "11",
				Generation:      3,
				Labels:          map[string]string{setting.ServiceLabel: "svc-a"},
			}},
			want: true,
		},
		{
			name: "service label changed without generation bump",
			old: &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
				ResourceVersion: "10",
				Generation:      2,
				Labels:          map[string]string{setting.ServiceLabel: "svc-a"},
			}},
			new: &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
				ResourceVersion: "11",
				Generation:      2,
				Labels:          map[string]string{setting.ServiceLabel: "svc-b"},
			}},
			want: true,
		},
		{
			name: "zero generation fallback checks resource version",
			old:  &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{ResourceVersion: "10", Generation: 0}},
			new:  &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{ResourceVersion: "11", Generation: 0}},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldHandleWorkloadUpdate(tt.old, tt.new); got != tt.want {
				t.Fatalf("shouldHandleWorkloadUpdate() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMatchK8sProductService(t *testing.T) {
	helmProduct := &models.Product{
		ProductName: "test-helm",
		EnvName:     "test",
		Services: [][]*models.ProductService{
			{
				{ServiceName: "svc-01", Type: setting.HelmDeployType},
			},
		},
	}
	k8sProduct := &models.Product{
		ProductName: "test-k8s",
		EnvName:     "dev",
		Services: [][]*models.ProductService{
			{
				{ServiceName: "api-svc", Type: setting.K8SDeployType},
			},
		},
	}

	if matchK8sProductService(nil, "api-svc", "api-svc") {
		t.Fatal("expected nil product not to match")
	}
	if matchK8sProductService(helmProduct, "svc-01", "svc-01") {
		t.Fatal("expected helm product service not to match k8s informer filter")
	}
	if !matchK8sProductService(k8sProduct, "api-svc", "") {
		t.Fatal("expected k8s service to match by workloadName")
	}
	if !matchK8sProductService(k8sProduct, "api-deploy", "api-svc") {
		t.Fatal("expected k8s service to match by service label")
	}
	if matchK8sProductService(k8sProduct, "other", "other") {
		t.Fatal("expected unrelated workload not to match")
	}
}
