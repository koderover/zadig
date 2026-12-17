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
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jasonlvhit/gocron"
	"go.uber.org/zap"

	"github.com/koderover/zadig/v2/pkg/microservice/cron/core/service"
	"github.com/koderover/zadig/v2/pkg/microservice/cron/core/service/client"
	"github.com/koderover/zadig/v2/pkg/tool/log"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
}

// Every round after the first sees the same, unchanged env resources. Such rounds used to `continue`
// while still holding lastEnvResourceSchedulerDataRWMutex, so the round itself (or the next one)
// blocked forever and env resources whose auto sync was turned on later never got a scheduler.
func TestUpsertEnvResourceSyncSchedulerReturnsWhenResourcesAreUnchanged(t *testing.T) {
	// deleteEnvResourceScheduler logs through the global logger
	log.Init(&log.Config{Level: "error"})

	aslanCli := &client.Client{
		APIBase: "http://aslan.local/api",
		Conn: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/api/environment/revision/productsnaps":
					return jsonResponse(`[{"product_name":"demo","env_name":"dev"}]`), nil
				case "/api/environment/envcfgs":
					return jsonResponse(`[
						{"product_name":"demo","env_name":"dev","type":"ConfigMap","name":"cm-a","create_time":1},
						{"product_name":"demo","env_name":"dev","type":"ConfigMap","name":"cm-b","create_time":1}
					]`), nil
				}
				return nil, fmt.Errorf("unexpected request path: %s", req.URL.Path)
			}),
		},
	}

	cronClient := &CronClient{
		AslanCli:                     aslanCli,
		Schedulers:                   make(map[string]*gocron.Scheduler),
		SchedulerController:          make(map[string]chan bool),
		lastEnvResourceSchedulerData: make(map[string]*service.EnvResource),
	}
	defer func() {
		for _, envResource := range cronClient.lastEnvResourceSchedulerData {
			cronClient.deleteEnvResourceScheduler(buildEnvResourceCronKey(envResource))
		}
	}()

	logger := zap.NewNop().Sugar()
	for round := 1; round <= 3; round++ {
		roundFinished := make(chan struct{})
		go func() {
			cronClient.UpsertEnvResourceSyncScheduler(logger)
			close(roundFinished)
		}()

		select {
		case <-roundFinished:
		case <-time.After(5 * time.Second):
			t.Fatalf("round %d of UpsertEnvResourceSyncScheduler did not return within 5s", round)
		}
	}

	if len(cronClient.Schedulers) != 2 {
		t.Fatalf("expected 2 env resource schedulers, got %d", len(cronClient.Schedulers))
	}
}
