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

package scheduler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jasonlvhit/gocron"
	"go.uber.org/zap"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	templatemodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models/template"
	"github.com/koderover/zadig/v2/pkg/microservice/cron/core/service"
	"github.com/koderover/zadig/v2/pkg/microservice/cron/core/service/client"
	"github.com/koderover/zadig/v2/pkg/setting"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newTestCronClient(rt http.RoundTripper) *CronClient {
	return &CronClient{
		AslanCli: &client.Client{
			APIBase: "http://aslan.local",
			Conn:    &http.Client{Transport: rt},
		},
		Schedulers:                   make(map[string]*gocron.Scheduler),
		SchedulerController:          make(map[string]chan bool),
		lastHelmProductRevisions:     make([]*service.ProductRevision, 0),
		lastPMProductRevisions:       make([]*service.ProductRevision, 0),
		lastSchedulers:               make(map[string][]*service.Schedule),
		lastServiceSchedulers:        make(map[string]*service.SvcRevision),
		lastEnvResourceSchedulerData: make(map[string]*service.EnvResource),
		enabledMap:                   make(map[string]bool),
		log:                          zap.NewNop().Sugar(),
	}
}

func makeGitValuesProductResp(productName, envName string, updateTime int64, source string) *service.ProductResp {
	return &service.ProductResp{
		ProductName: productName,
		EnvName:     envName,
		UpdateTime:  updateTime,
		Services: [][]*commonmodels.ProductService{
			{
				{
					ServiceName: "apisix-3-1-0",
					Render: &templatemodels.ServiceRender{
						ServiceName: "apisix-3-1-0",
						OverrideYaml: &templatemodels.CustomYaml{
							Source:   source,
							AutoSync: true,
							SourceDetail: map[string]interface{}{
								"git_repo_config": map[string]interface{}{
									"codehost_id": 1,
									"owner":       "infra",
									"repo":        "kubernetes",
									"branch":      "master",
								},
								"load_path": "apisix-3.1.0/sz-ack-test/apisix.yaml",
							},
						},
					},
				},
			},
		},
	}
}

func TestUpsertEnvValueSyncSchedulerLifecycle(t *testing.T) {
	var (
		mu       sync.Mutex
		revs     []*service.ProductRevision
		envResp  *service.ProductResp
		envKey   = buildEnvNameKey(&service.ProductRevision{ProductName: "apisix", EnvName: "sz-ack-test"})
		log      = zap.NewNop().Sugar()
	)

	c := newTestCronClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()

		var payload interface{}
		switch r.URL.Path {
		case "/environment/revision/productsnaps":
			payload = revs
		case "/environment/environments/sz-ack-test":
			payload = envResp
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(nil)),
				Header:     make(http.Header),
			}, nil
		}

		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("failed to marshal test payload: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(body)),
			Header:     make(http.Header),
		}, nil
	}))
	defer c.stopHelmEnvValueSyncScheduler(envKey)

	// 1. Initial registration creates the scheduler.
	mu.Lock()
	revs = []*service.ProductRevision{{ProductName: "apisix", EnvName: "sz-ack-test"}}
	envResp = makeGitValuesProductResp("apisix", "sz-ack-test", 1000, setting.SourceFromGitRepo)
	mu.Unlock()

	c.UpsertEnvValueSyncScheduler(log)
	firstSched, ok := c.Schedulers[envKey]
	if !ok || firstSched == nil {
		t.Fatalf("expected scheduler to be registered initially")
	}

	// 2. UpdateTime changes while env still needs sync: existing scheduler must be reused (no timer starvation).
	mu.Lock()
	envResp = makeGitValuesProductResp("apisix", "sz-ack-test", 1005, setting.SourceFromGitRepo)
	mu.Unlock()

	c.UpsertEnvValueSyncScheduler(log)
	if c.Schedulers[envKey] != firstSched {
		t.Fatalf("expected existing scheduler to be reused when UpdateTime changes")
	}

	// 3. Env temporarily disappears from ListEnvs: scheduler and controller must both be cleaned.
	mu.Lock()
	revs = []*service.ProductRevision{}
	mu.Unlock()

	c.UpsertEnvValueSyncScheduler(log)
	if _, ok := c.Schedulers[envKey]; ok {
		t.Fatalf("expected scheduler to be removed when env disappears")
	}
	if _, ok := c.SchedulerController[envKey]; ok {
		t.Fatalf("expected scheduler controller to be removed when env disappears")
	}

	// 4. Env returns with the exact same UpdateTime: scheduler must be recreated immediately.
	mu.Lock()
	revs = []*service.ProductRevision{{ProductName: "apisix", EnvName: "sz-ack-test"}}
	mu.Unlock()

	c.UpsertEnvValueSyncScheduler(log)
	if _, ok := c.Schedulers[envKey]; !ok {
		t.Fatalf("expected scheduler to be recreated when env returns with unchanged UpdateTime")
	}

	// 5. Disable git values source, then update env again: must not deadlock on stale SchedulerController.
	mu.Lock()
	envResp = &service.ProductResp{
		ProductName: "apisix",
		EnvName:     "sz-ack-test",
		UpdateTime:  1010,
	}
	mu.Unlock()

	c.UpsertEnvValueSyncScheduler(log)
	if _, ok := c.Schedulers[envKey]; ok {
		t.Fatalf("expected scheduler to be removed when git values source is disabled")
	}
	if _, ok := c.SchedulerController[envKey]; ok {
		t.Fatalf("expected scheduler controller to be deleted when scheduler is stopped")
	}

	mu.Lock()
	envResp = &service.ProductResp{
		ProductName: "apisix",
		EnvName:     "sz-ack-test",
		UpdateTime:  1020,
	}
	mu.Unlock()
	c.UpsertEnvValueSyncScheduler(log)

	// Re-enable git values source and verify scheduler is created again.
	mu.Lock()
	envResp = makeGitValuesProductResp("apisix", "sz-ack-test", 1030, setting.SourceFromGitRepo)
	mu.Unlock()
	c.UpsertEnvValueSyncScheduler(log)
	if _, ok := c.Schedulers[envKey]; !ok {
		t.Fatalf("expected scheduler to be recreated when git values source is re-enabled")
	}
}

func TestUpsertEnvValueSyncSchedulerSkipsConcurrentRun(t *testing.T) {
	var (
		listCalls int32
		entered   = make(chan struct{})
		release   = make(chan struct{})
		envKey    = buildEnvNameKey(&service.ProductRevision{ProductName: "apisix", EnvName: "sz-ack-test"})
		log       = zap.NewNop().Sugar()
	)

	c := newTestCronClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var payload interface{}
		switch r.URL.Path {
		case "/environment/revision/productsnaps":
			if atomic.AddInt32(&listCalls, 1) == 1 {
				close(entered)
				<-release
			}
			payload = []*service.ProductRevision{{ProductName: "apisix", EnvName: "sz-ack-test"}}
		case "/environment/environments/sz-ack-test":
			payload = makeGitValuesProductResp("apisix", "sz-ack-test", 1000, setting.SourceFromGitRepo)
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(nil)),
				Header:     make(http.Header),
			}, nil
		}

		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("failed to marshal test payload: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(body)),
			Header:     make(http.Header),
		}, nil
	}))
	defer c.stopHelmEnvValueSyncScheduler(envKey)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.UpsertEnvValueSyncScheduler(log)
	}()

	<-entered
	// Second overlapping run must be skipped immediately without entering ListEnvs.
	c.UpsertEnvValueSyncScheduler(log)
	close(release)
	wg.Wait()

	if got := atomic.LoadInt32(&listCalls); got != 1 {
		t.Fatalf("expected overlapping run to be skipped (1 ListEnvs call), got %d", got)
	}
	if _, ok := c.Schedulers[envKey]; !ok {
		t.Fatalf("expected scheduler to be created by the first run")
	}
}

func TestBuildEnvNameKeyNoCollision(t *testing.T) {
	k1 := buildEnvNameKey(&service.ProductRevision{ProductName: "foo-bar", EnvName: "dev"})
	k2 := buildEnvNameKey(&service.ProductRevision{ProductName: "foo", EnvName: "bar-dev"})
	if k1 == k2 {
		t.Fatalf("expected distinct keys for foo-bar/dev and foo/bar-dev, got %q", k1)
	}

	kTest := buildEnvNameKey(&service.ProductRevision{ProductName: "foo", EnvName: "prod", Production: false})
	kProd := buildEnvNameKey(&service.ProductRevision{ProductName: "foo", EnvName: "prod", Production: true})
	if kTest == kProd {
		t.Fatalf("expected distinct keys for testing and production envs with same name, got %q", kTest)
	}
}
