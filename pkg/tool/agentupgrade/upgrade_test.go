package agentupgrade

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchManifestSendsAgentToken(t *testing.T) {
	var gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get(AgentTokenHeader)
		_, _ = w.Write([]byte(`{"version":"1.0.0","assets":[]}`))
	}))
	defer srv.Close()

	client, err := HTTPClient()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := FetchManifest(context.Background(), client, srv.URL+"/manifest.json", "1.0.0", "tok-123"); err != nil {
		t.Fatalf("fetch failed: %v", err)
	}
	if gotToken != "tok-123" {
		t.Fatalf("token = %q, want %q", gotToken, "tok-123")
	}
}
