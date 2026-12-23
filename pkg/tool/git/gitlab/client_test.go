package gitlab

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewClientDoesNotModifyDefaultHTTPClient(t *testing.T) {
	defaultTransport := &http.Transport{}
	previousTransport := http.DefaultClient.Transport
	http.DefaultClient.Transport = defaultTransport
	t.Cleanup(func() { http.DefaultClient.Transport = previousTransport })

	withoutVerification, err := NewClient(0, "https://gitlab.example.com/", "", "", false, true)
	require.NoError(t, err)
	withVerification, err := NewClient(0, "https://gitlab.example.com/", "", "", false, false)
	require.NoError(t, err)

	require.Same(t, defaultTransport, http.DefaultClient.Transport)
	require.NotNil(t, withoutVerification)
	require.NotNil(t, withVerification)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGitLabClientsSkipRootLimiterProbe(t *testing.T) {
	cases := []struct {
		name string
		new  func() (*Client, error)
	}{
		{
			name: "NewAccessTokenClient",
			new: func() (*Client, error) {
				return NewAccessTokenClient("https://gitlab.example.com", "token", "", false, false)
			},
		},
		{
			name: "NewOAuthTokenClient",
			new: func() (*Client, error) {
				return NewOAuthTokenClient("https://gitlab.example.com", "token", "", false, false)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cli, err := tc.new()
			if err != nil {
				t.Fatalf("create client: %v", err)
			}

			var paths []string
			cli.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				paths = append(paths, req.URL.Path)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"content":"aGVsbG8="}`)),
					Request:    req,
				}, nil
			})

			content, err := cli.GetFileContent("group", "repo", "values.yaml", "main")
			if err != nil {
				t.Fatalf("GetFileContent failed: %v", err)
			}
			if string(content) != "hello" {
				t.Fatalf("unexpected content: %q", string(content))
			}
			if len(paths) != 1 {
				t.Fatalf("expected exactly 1 request without /api/v4/ probe, got %d: %v", len(paths), paths)
			}
			if paths[0] == "/api/v4/" {
				t.Fatalf("unexpected root rate-limit probe request: %v", paths)
			}
		})
	}
}
