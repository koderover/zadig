package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/koderover/zadig/v2/pkg/tool/agentupgrade"
)

func TestValidAgentResourceFilename(t *testing.T) {
	valid := []string{
		"zadig-agent-linux-amd64-v5.2.0",
		"zadig-agent-v5.2.0.manifest.json",
		"zadig-agent-windows-amd64-v5.2.0.exe",
	}
	for _, name := range valid {
		if !ValidAgentResourceFilename(name) {
			t.Errorf("expected %q to be valid", name)
		}
	}

	invalid := []string{"", ".", "..", ".hidden", "../etc/passwd", "sub/file", `sub\file`}
	for _, name := range invalid {
		if ValidAgentResourceFilename(name) {
			t.Errorf("expected %q to be invalid", name)
		}
	}
}

func TestProxyAgentResource(t *testing.T) {
	var gotPath, gotToken, gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get(agentupgrade.AgentTokenHeader)
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("agent-binary-bytes"))
	}))
	defer upstream.Close()

	t.Setenv(resourceServerURLEnv, upstream.URL)

	req := httptest.NewRequest(http.MethodGet, "/api/vm/agents/resources/zadig-agent-linux-amd64-v5.2.0?foo=bar", nil)
	req.Header.Set(agentupgrade.AgentTokenHeader, "secret-agent-token")
	req.Header.Set("Authorization", "Bearer user-jwt")
	rec := httptest.NewRecorder()

	ProxyAgentResource(rec, req, "zadig-agent-linux-amd64-v5.2.0", nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != "agent-binary-bytes" {
		t.Fatalf("body = %q, want %q", rec.Body.String(), "agent-binary-bytes")
	}
	if gotPath != "/agent-resources/zadig-agent-linux-amd64-v5.2.0" {
		t.Fatalf("upstream path = %q", gotPath)
	}
	if gotToken != "" || gotAuth != "" {
		t.Fatalf("expected auth headers stripped upstream, got token=%q auth=%q", gotToken, gotAuth)
	}

	// Invalid filename must return 404 without hitting upstream.
	rec = httptest.NewRecorder()
	ProxyAgentResource(rec, req, "../etc/passwd", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("invalid filename status = %d, want 404", rec.Code)
	}
}
