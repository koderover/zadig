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

package client

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"go.uber.org/zap"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestListEnvsPreservesProductionFlag(t *testing.T) {
	c := &Client{
		APIBase: "http://aslan.local/api",
		Conn: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/api/environment/revision/productsnaps" {
					t.Fatalf("unexpected path: %s", req.URL.Path)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(`[
						{"product_name":"demo","env_name":"dev","production":false},
						{"product_name":"demo","env_name":"prod","production":true}
					]`)),
					Header: make(http.Header),
				}, nil
			}),
		},
	}

	envs, err := c.ListEnvs(zap.NewNop().Sugar(), &EvnListOption{DeployType: []string{"helm"}})
	if err != nil {
		t.Fatalf("ListEnvs returned unexpected error: %v", err)
	}
	if len(envs) != 2 {
		t.Fatalf("expected 2 envs, got %d", len(envs))
	}
	if envs[0].EnvName != "dev" || envs[0].Production {
		t.Fatalf("expected dev with production=false, got %+v", envs[0])
	}
	if envs[1].EnvName != "prod" || !envs[1].Production {
		t.Fatalf("expected prod with production=true, got %+v", envs[1])
	}
}

func TestGetEnvServicePassesProductionQueryParam(t *testing.T) {
	for _, tc := range []struct {
		name       string
		production bool
		wantQuery  string
	}{
		{name: "testing env", production: false, wantQuery: "false"},
		{name: "production env", production: true, wantQuery: "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotProject, gotProduction string
			c := &Client{
				APIBase: "http://aslan.local/api",
				Conn: &http.Client{
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						gotProject = req.URL.Query().Get("projectName")
						gotProduction = req.URL.Query().Get("production")
						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(strings.NewReader(`{"product_name":"demo","env_name":"prod","update_time":12345}`)),
							Header:     make(http.Header),
						}, nil
					}),
				},
			}

			resp, err := c.GetEnvService("demo", "prod", tc.production, zap.NewNop().Sugar())
			if err != nil {
				t.Fatalf("GetEnvService returned unexpected error: %v", err)
			}
			if gotProject != "demo" {
				t.Fatalf("expected projectName=demo, got %q", gotProject)
			}
			if gotProduction != tc.wantQuery {
				t.Fatalf("expected production=%s, got %q", tc.wantQuery, gotProduction)
			}
			if resp.EnvName != "prod" || resp.UpdateTime != 12345 {
				t.Fatalf("unexpected response: %+v", resp)
			}
		})
	}
}

func TestGetEnvServiceReturnsErrorOnNon2xxStatus(t *testing.T) {
	c := &Client{
		APIBase: "http://aslan.local/api",
		Conn: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Body:       io.NopCloser(strings.NewReader(`{"code":6078,"message":"获取环境失败"}`)),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	resp, err := c.GetEnvService("demo", "prod", true, zap.NewNop().Sugar())
	if err == nil {
		t.Fatalf("expected error on 400 status, got nil (resp=%+v)", resp)
	}
	if resp != nil {
		t.Fatalf("expected nil resp on error, got %+v", resp)
	}
	if !strings.Contains(err.Error(), "status=400") || !strings.Contains(err.Error(), "6078") {
		t.Fatalf("expected status and body in error, got: %v", err)
	}
}
