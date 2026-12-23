package kube

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"
	hc "github.com/mittwald/go-helm-client"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chartutil"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
	helmtool "github.com/koderover/zadig/v2/pkg/tool/helmclient"
)

func makeTestParams(count int) []*ReleaseInstallParam {
	params := make([]*ReleaseInstallParam, 0, count)
	for i := 0; i < count; i++ {
		params = append(params, &ReleaseInstallParam{
			ServiceObj: &commonmodels.Service{
				ServiceName: fmt.Sprintf("svc-%d", i),
			},
		})
	}
	return params
}

func TestBatchExecutorWithRetryConcurrent_BoundedParallelism(t *testing.T) {
	const (
		totalTasks  = 9
		concurrency = 3
		taskDelay   = 60 * time.Millisecond
	)

	var (
		inFlight    int32
		maxInFlight int32
		completed   int32
	)

	params := makeTestParams(totalTasks)
	start := time.Now()
	errs := BatchExecutorWithRetryConcurrent(0, concurrency, params, func(param *ReleaseInstallParam, isRetry bool, log *zap.SugaredLogger) error {
		cur := atomic.AddInt32(&inFlight, 1)
		for {
			prev := atomic.LoadInt32(&maxInFlight)
			if cur <= prev || atomic.CompareAndSwapInt32(&maxInFlight, prev, cur) {
				break
			}
		}
		time.Sleep(taskDelay)
		atomic.AddInt32(&inFlight, -1)
		atomic.AddInt32(&completed, 1)
		return nil
	}, zap.NewNop().Sugar())
	elapsed := time.Since(start)

	if len(errs) != 0 {
		t.Fatalf("expected no errors, got %v", errs)
	}
	if got := atomic.LoadInt32(&completed); got != totalTasks {
		t.Fatalf("expected %d completed tasks, got %d", totalTasks, got)
	}
	if got := atomic.LoadInt32(&maxInFlight); got > concurrency {
		t.Fatalf("expected max concurrency <= %d, got %d", concurrency, got)
	}
	if got := atomic.LoadInt32(&maxInFlight); got < 2 {
		t.Fatalf("expected parallel execution (maxInFlight >= 2), got %d", got)
	}
	// Serial would take >= 9 * 60ms = 540ms; with concurrency 3 it should finish well under 450ms.
	if elapsed >= 450*time.Millisecond {
		t.Fatalf("expected concurrent execution under 450ms, took %s", elapsed)
	}
}

func TestBatchExecutorWithRetryConcurrent_RetryOnlyFailed(t *testing.T) {
	params := makeTestParams(5)
	var (
		mu       sync.Mutex
		attempts = make(map[string]int)
		retrySet = make(map[string]bool)
	)

	errs := BatchExecutorWithRetryConcurrent(1, 3, params, func(param *ReleaseInstallParam, isRetry bool, log *zap.SugaredLogger) error {
		name := param.ServiceObj.ServiceName
		mu.Lock()
		attempts[name]++
		count := attempts[name]
		if isRetry {
			retrySet[name] = true
		}
		mu.Unlock()

		// Fail svc-1 and svc-3 on first attempt, succeed on retry.
		if (name == "svc-1" || name == "svc-3") && count == 1 {
			return errors.New("transient error")
		}
		return nil
	}, zap.NewNop().Sugar())

	if len(errs) != 0 {
		t.Fatalf("expected all services to succeed after retry, got %v", errs)
	}
	for _, p := range params {
		name := p.ServiceObj.ServiceName
		expectedAttempts := 1
		if name == "svc-1" || name == "svc-3" {
			expectedAttempts = 2
			if !retrySet[name] {
				t.Fatalf("expected %s to receive isRetry=true on retry", name)
			}
		} else if retrySet[name] {
			t.Fatalf("expected %s not to be retried", name)
		}
		if attempts[name] != expectedAttempts {
			t.Fatalf("expected %s attempts=%d, got %d", name, expectedAttempts, attempts[name])
		}
	}
}

func TestBatchExecutorWithRetryConcurrent_EmptyAndSerialFallback(t *testing.T) {
	if errs := BatchExecutorWithRetryConcurrent(3, 8, nil, func(param *ReleaseInstallParam, isRetry bool, log *zap.SugaredLogger) error {
		t.Fatal("handler should not be called for empty list")
		return nil
	}, zap.NewNop().Sugar()); len(errs) != 0 {
		t.Fatalf("expected nil errors for empty list, got %v", errs)
	}

	params := makeTestParams(3)
	errs := BatchExecutorWithRetryConcurrent(0, 1, params, func(param *ReleaseInstallParam, isRetry bool, log *zap.SugaredLogger) error {
		if param.ServiceObj.ServiceName == "svc-2" {
			return errors.New("permanent error")
		}
		return nil
	}, zap.NewNop().Sugar())
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %v", errs)
	}
}

func TestHelmWorkerClientPool_BoundedCloningAndIsolation(t *testing.T) {
	base := &helmtool.HelmClient{Namespace: "ns-base"}
	var cloneCalls int32
	pool := newHelmWorkerClientPool(base, func(src *helmtool.HelmClient) (*helmtool.HelmClient, error) {
		n := atomic.AddInt32(&cloneCalls, 1)
		return &helmtool.HelmClient{Namespace: fmt.Sprintf("%s-worker-%d", src.Namespace, n)}, nil
	})

	// Single worker reuses base without cloning.
	if err := pool.ensureWorkers(1); err != nil {
		t.Fatalf("ensureWorkers(1) failed: %v", err)
	}
	if got := atomic.LoadInt32(&cloneCalls); got != 0 {
		t.Fatalf("expected 0 clones for 1 worker, got %d", got)
	}
	if pool.client(0) != base {
		t.Fatal("expected worker 0 to reuse base client")
	}

	// Expanding to 5 workers clones exactly 4 times; calling again reuses existing clones.
	if err := pool.ensureWorkers(5); err != nil {
		t.Fatalf("ensureWorkers(5) failed: %v", err)
	}
	if err := pool.ensureWorkers(5); err != nil {
		t.Fatalf("second ensureWorkers(5) failed: %v", err)
	}
	if got := atomic.LoadInt32(&cloneCalls); got != 4 {
		t.Fatalf("expected 4 clones for 5 workers across groups, got %d", got)
	}

	// Verify 20 services across 5 concurrent workers never share a client concurrently.
	params := makeTestParams(20)
	seenByWorker := make([]*helmtool.HelmClient, 5)
	errs := batchExecutorWithRetryConcurrentWorkers(0, 5, params, func(workerID int, data *ReleaseInstallParam, isRetry bool, log *zap.SugaredLogger) error {
		c := pool.client(workerID)
		if seenByWorker[workerID] == nil {
			seenByWorker[workerID] = c
		} else if seenByWorker[workerID] != c {
			return fmt.Errorf("worker %d received inconsistent client", workerID)
		}
		time.Sleep(5 * time.Millisecond)
		return nil
	}, nil, zap.NewNop().Sugar())
	if len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}

	distinct := make(map[*helmtool.HelmClient]bool)
	for id, c := range seenByWorker {
		if c == nil {
			continue
		}
		if distinct[c] {
			t.Fatalf("worker %d shared HelmClient %p with another worker", id, c)
		}
		distinct[c] = true
	}
}

func TestBatchExecutorWithRetryConcurrent_PanicIsolation(t *testing.T) {
	params := makeTestParams(4)
	for _, p := range params {
		p.ProdService = &commonmodels.ProductService{ServiceName: p.ServiceObj.ServiceName}
	}

	var completed int32
	errs := BatchExecutorWithRetryConcurrent(0, 3, params, func(param *ReleaseInstallParam, isRetry bool, log *zap.SugaredLogger) error {
		if param.ServiceObj.ServiceName == "svc-2" {
			panic("boom-nil-deref")
		}
		atomic.AddInt32(&completed, 1)
		return nil
	}, zap.NewNop().Sugar())

	if len(errs) != 1 {
		t.Fatalf("expected 1 recovered panic error, got %v", errs)
	}
	if got := atomic.LoadInt32(&completed); got != 3 {
		t.Fatalf("expected 3 sibling services to complete despite panic, got %d", got)
	}
	if params[2].ProdService.Error == "" {
		t.Fatal("expected panicked service ProdService.Error to be populated")
	}
}

func TestCreateEnvServiceVersionWithRetry(t *testing.T) {
	attempts := 0
	err := createEnvServiceVersionWithRetry(func() error {
		attempts++
		if attempts < 3 {
			return errors.New("transient db error")
		}
		return nil
	}, 2, time.Millisecond)
	if err != nil {
		t.Fatalf("expected eventual success, got %v", err)
	}
	if attempts != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts)
	}

	failAttempts := 0
	err = createEnvServiceVersionWithRetry(func() error {
		failAttempts++
		return errors.New("permanent db error")
	}, 2, time.Millisecond)
	if err == nil {
		t.Fatal("expected error after exhausting retries")
	}
	if failAttempts != 3 {
		t.Fatalf("expected 3 attempts on failure, got %d", failAttempts)
	}
}

func TestHelmWorkerClientPool_SyncCapabilitiesFromBase(t *testing.T) {
	newStubClient := func(apiVersions chartutil.VersionSet) *helmtool.HelmClient {
		return &helmtool.HelmClient{
			HelmClient: &hc.HelmClient{
				ActionConfig: &action.Configuration{
					Capabilities: &chartutil.Capabilities{
						APIVersions: apiVersions,
					},
				},
			},
		}
	}

	base := newStubClient(chartutil.VersionSet{"v1"})
	w1 := newStubClient(chartutil.VersionSet{"v1"})
	w2 := newStubClient(chartutil.VersionSet{"v1"})
	pool := &helmWorkerClientPool{clients: []*helmtool.HelmClient{base, w1, w2}}

	// Simulate CRD refresh updating base capabilities between groups.
	base.ActionConfig.Capabilities = &chartutil.Capabilities{
		APIVersions: chartutil.VersionSet{"v1", "example.io/v1alpha1"},
	}
	pool.syncCapabilitiesFromBase()

	for idx, c := range []*helmtool.HelmClient{w1, w2} {
		if c.ActionConfig.Capabilities == base.ActionConfig.Capabilities {
			t.Fatalf("worker %d must receive a copied Capabilities struct", idx+1)
		}
		if !c.ActionConfig.Capabilities.APIVersions.Has("example.io/v1alpha1") {
			t.Fatalf("worker %d missing refreshed CRD apiVersion", idx+1)
		}
	}

	// If refresh cleared base capabilities, workers must not retain stale capabilities.
	base.ActionConfig.Capabilities = nil
	pool.syncCapabilitiesFromBase()
	if w1.ActionConfig.Capabilities != nil || w2.ActionConfig.Capabilities != nil {
		t.Fatal("expected workers to clear stale Capabilities when base is nil")
	}
}

func TestBatchExecutorWithRetryConcurrentWorkers_BeforeRetryHook(t *testing.T) {
	params := makeTestParams(2)
	var beforeRetryCalls int32
	errs := batchExecutorWithRetryConcurrentWorkers(1, 2, params, func(workerID int, data *ReleaseInstallParam, isRetry bool, log *zap.SugaredLogger) error {
		if data.ServiceObj.ServiceName == "svc-1" && !isRetry {
			return errors.New("waiting for CRD from sibling service")
		}
		return nil
	}, func() {
		atomic.AddInt32(&beforeRetryCalls, 1)
	}, zap.NewNop().Sugar())
	if len(errs) != 0 {
		t.Fatalf("expected retry to succeed, got %v", errs)
	}
	if got := atomic.LoadInt32(&beforeRetryCalls); got != 1 {
		t.Fatalf("expected beforeRetry to be called exactly once before retry round, got %d", got)
	}
}

func TestHelmDeployConcurrencyConfig(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want int
	}{
		{name: "default", env: "", want: defaultHelmDeployConcurrency},
		{name: "configured", env: "8", want: 8},
		{name: "serial override", env: "1", want: 1},
		{name: "invalid", env: "abc", want: defaultHelmDeployConcurrency},
		{name: "non-positive", env: "0", want: defaultHelmDeployConcurrency},
		{name: "negative", env: "-3", want: defaultHelmDeployConcurrency},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(setting.ENVHelmDeployConcurrency, tt.env)
			if got := helmDeployConcurrency(); got != tt.want {
				t.Fatalf("helmDeployConcurrency() = %d, want %d", got, tt.want)
			}
		})
	}
}
