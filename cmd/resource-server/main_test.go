package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupTestServer(t *testing.T) (http.Handler, *bytes.Buffer, string) {
	t.Helper()
	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "zadig-agent-linux-amd64-v1.0.0"), []byte("binary-content-0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "zadig-agent-v1.0.0.manifest.json"), []byte(`{"version":"1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".hidden"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "subdir", "nested"), []byte("nested"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "zadig-agent-linux-amd64-v1.0.0"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	var logBuf bytes.Buffer
	return newHandler(root, &logBuf), &logBuf, dir
}

func TestHealthz(t *testing.T) {
	h, logBuf, _ := setupTestServer(t)

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req := httptest.NewRequest(method, "/healthz", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s /healthz: got %d, want 200", method, rec.Code)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s /healthz: X-Content-Type-Options = %q", method, got)
		}
		if method == http.MethodGet && rec.Body.String() != "ok\n" {
			t.Fatalf("GET /healthz body = %q, want %q", rec.Body.String(), "ok\n")
		}
		if method == http.MethodHead && rec.Body.Len() != 0 {
			t.Fatalf("HEAD /healthz body = %q, want empty", rec.Body.String())
		}
	}

	if logBuf.Len() != 0 {
		t.Fatalf("expected healthy /healthz requests not to clutter access log, got %q", logBuf.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz: got %d, want 405", rec.Code)
	}
}

func TestServeResources(t *testing.T) {
	h, logBuf, _ := setupTestServer(t)

	tests := []struct {
		name            string
		method          string
		path            string
		rangeHeader     string
		wantStatus      int
		wantContentType string
		wantBody        string
	}{
		{
			name:            "binary download",
			method:          http.MethodGet,
			path:            "/agent-resources/zadig-agent-linux-amd64-v1.0.0",
			wantStatus:      http.StatusOK,
			wantContentType: "application/octet-stream",
			wantBody:        "binary-content-0123456789",
		},
		{
			name:            "binary head",
			method:          http.MethodHead,
			path:            "/agent-resources/zadig-agent-linux-amd64-v1.0.0",
			wantStatus:      http.StatusOK,
			wantContentType: "application/octet-stream",
			wantBody:        "",
		},
		{
			name:            "binary range request",
			method:          http.MethodGet,
			path:            "/agent-resources/zadig-agent-linux-amd64-v1.0.0",
			rangeHeader:     "bytes=0-5",
			wantStatus:      http.StatusPartialContent,
			wantContentType: "application/octet-stream",
			wantBody:        "binary",
		},
		{
			name:            "manifest json",
			method:          http.MethodGet,
			path:            "/agent-resources/zadig-agent-v1.0.0.manifest.json",
			wantStatus:      http.StatusOK,
			wantContentType: "application/json",
			wantBody:        `{"version":"1.0.0"}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.rangeHeader != "" {
				req.Header.Set("Range", tc.rangeHeader)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if got := rec.Header().Get("Content-Type"); got != tc.wantContentType {
				t.Fatalf("Content-Type = %q, want %q", got, tc.wantContentType)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
				t.Fatalf("Cache-Control = %q, want no-cache", got)
			}
			if rec.Body.String() != tc.wantBody {
				t.Fatalf("body = %q, want %q", rec.Body.String(), tc.wantBody)
			}
		})
	}

	if !strings.Contains(logBuf.String(), `path="/agent-resources/zadig-agent-linux-amd64-v1.0.0"`) {
		t.Fatalf("expected access log entry, got %q", logBuf.String())
	}
}

func TestSecurityAndNotFound(t *testing.T) {
	h, _, _ := setupTestServer(t)

	notFoundPaths := []string{
		"/",
		"/other",
		"/agent-resources/",
		"/agent-resources/does-not-exist",
		"/agent-resources/.hidden",
		"/agent-resources/subdir",
		"/agent-resources/subdir/nested",
		"/agent-resources/link",
		"/agent-resources/../etc/passwd",
		"/agent-resources/..%2fetc%2fpasswd",
		"/agent-resources/subdir%2fnested",
	}

	for _, p := range notFoundPaths {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %q: status = %d, want 404", p, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/agent-resources/zadig-agent-linux-amd64-v1.0.0", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST resource: status = %d, want 405", rec.Code)
	}
}
