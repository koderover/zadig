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
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestMatchProductCluster(t *testing.T) {
	if !matchProductCluster("", setting.LocalClusterID) {
		t.Fatal("expected empty legacy product clusterID to match local cluster")
	}
	if !matchProductCluster(setting.LocalClusterID, setting.LocalClusterID) {
		t.Fatal("expected local product clusterID to match local cluster")
	}
	if matchProductCluster("remote-cluster-1", setting.LocalClusterID) {
		t.Fatal("expected remote cluster not to match local cluster")
	}
	if !matchProductCluster("remote-cluster-1", "remote-cluster-1") {
		t.Fatal("expected identical remote clusterID to match")
	}
	if matchProductCluster("remote-cluster-1", "remote-cluster-2") {
		t.Fatal("expected different remote clusterIDs not to match")
	}
	if !matchProductCluster("remote-cluster-1", "") {
		t.Fatal("expected empty target clusterID to remain wildcard")
	}
}

func TestNamespaceLabelTTLCache_SingleflightAndEviction(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}

	c := newNamespaceLabelTTLCache(30*time.Second, time.Minute, 3)
	c.nowFn = getNow

	// Concurrent misses for the same key must coalesce into one fetch via singleflight.
	var fetchCalls int32
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			val, err := c.getOrLoad("cluster-a/ns-1", func() (bool, error) {
				atomic.AddInt32(&fetchCalls, 1)
				<-gate
				return true, nil
			})
			if err != nil || !val {
				t.Errorf("unexpected getOrLoad result: val=%v err=%v", val, err)
			}
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()
	if got := atomic.LoadInt32(&fetchCalls); got != 1 {
		t.Fatalf("expected singleflight to collapse 8 misses into 1 fetch, got %d", got)
	}

	// Fetch errors must not be cached.
	if _, err := c.getOrLoad("cluster-a/ns-err", func() (bool, error) {
		return false, errors.New("apiserver timeout")
	}); err == nil {
		t.Fatal("expected error from failing fetch")
	}
	if _, ok := c.get("cluster-a/ns-err", getNow()); ok {
		t.Fatal("expected fetch error not to be cached")
	}

	// Expired entries are cleaned up on write after cleanup interval.
	advance(2 * time.Minute)
	if _, err := c.getOrLoad("cluster-a/ns-2", func() (bool, error) { return false, nil }); err != nil {
		t.Fatal(err)
	}
	c.mu.RLock()
	_, oldStillPresent := c.entries["cluster-a/ns-1"]
	c.mu.RUnlock()
	if oldStillPresent {
		t.Fatal("expected expired entry cluster-a/ns-1 to be evicted")
	}

	// MaxEntries bound is enforced.
	for i := 0; i < 6; i++ {
		key := fmt.Sprintf("cluster-a/ns-cap-%d", i)
		if _, err := c.getOrLoad(key, func() (bool, error) { return true, nil }); err != nil {
			t.Fatal(err)
		}
	}
	c.mu.RLock()
	size := len(c.entries)
	c.mu.RUnlock()
	if size > 3 {
		t.Fatalf("expected cache size <= maxEntries (3), got %d", size)
	}
}
