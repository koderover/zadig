package kube

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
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
	}, zap.NewNop().Sugar())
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
