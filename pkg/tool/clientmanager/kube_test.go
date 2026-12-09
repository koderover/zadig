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

package clientmanager

import (
	"testing"

	"github.com/spf13/viper"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/flowcontrol"

	"github.com/koderover/zadig/v2/pkg/setting"
)

func TestConfigureRestConfigRateLimits(t *testing.T) {
	viper.AutomaticEnv()

	tests := []struct {
		name      string
		qps       string
		burst     string
		wantQPS   float32
		wantBurst int
	}{
		{name: "defaults", wantQPS: defaultKubeClientQPS, wantBurst: defaultKubeClientBurst},
		{name: "configured", qps: "80", burst: "400", wantQPS: 80, wantBurst: 400},
		{name: "invalid", qps: "abc", burst: "xyz", wantQPS: defaultKubeClientQPS, wantBurst: defaultKubeClientBurst},
		{name: "non-positive", qps: "0", burst: "-5", wantQPS: defaultKubeClientQPS, wantBurst: defaultKubeClientBurst},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(setting.ENVKubeClientQPS, tt.qps)
			t.Setenv(setting.ENVKubeClientBurst, tt.burst)

			cfg := &rest.Config{
				Host:        "https://127.0.0.1:6443",
				QPS:         5,
				Burst:       10,
				RateLimiter: flowcontrol.NewTokenBucketRateLimiter(5, 10),
			}
			configureRestConfig(cfg)

			if cfg.QPS != tt.wantQPS || cfg.Burst != tt.wantBurst {
				t.Fatalf("unexpected rate limits: QPS=%v Burst=%v, want QPS=%v Burst=%v", cfg.QPS, cfg.Burst, tt.wantQPS, tt.wantBurst)
			}
			if cfg.RateLimiter != nil {
				t.Fatalf("expected RateLimiter to be reset to nil, got %v", cfg.RateLimiter)
			}
		})
	}

	// Ensure nil config does not panic.
	configureRestConfig(nil)
}
