package giteeprivate

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func server(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	api, err := New(Config{Address: srv.URL + "/", PrivateAccessToken: "private", Enterprise: "team"}, "")
	require.NoError(t, err)
	return api
}
func TestGiteePrivateConnection(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		ok     bool
	}{{200, "[]", true}, {200, `{"data":[]}`, true}, {200, "<html>login", false}, {200, "null", false}, {401, "private", false}, {403, "private", false}, {500, "private", false}} {
		api := server(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Private-Token") != "private" || r.Header.Get("enterprise") != "team" || r.URL.Path != "/api/v8/groups" || strings.Contains(r.URL.String(), "private") {
				t.Error("wrong auth or path")
			}
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		})
		err := api.Validate()
		if tc.ok {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
			require.NotContains(t, err.Error(), "private")
		}
	}
	_, err := New(Config{Address: "https://example.org"}, "")
	require.Error(t, err)
	_, err = New(Config{Address: "https://u:p@example.org", PrivateAccessToken: "x"}, "")
	require.Error(t, err)
}
func TestGiteePrivateRedirect(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("credential forwarded") }))
	defer s.Close()
	api := server(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, s.URL, 302) })
	require.Error(t, api.Validate())
}
func TestGiteePrivateProjects(t *testing.T) {
	api := server(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v8/groups":
			fmt.Fprint(w, `{"data":[{"id":2,"full_path":"team/api"},{"id":3,"full_path":"me","group_type":"Individual"}]}`)
		case "/api/v8/projects":
			if r.URL.Query().Get("namespace_ids") != "2" {
				t.Error("missing group filter")
			}
			if r.URL.Query().Get("page") == "1" {
				rows := make([]Project, 100)
				for i := range rows {
					rows[i].Namespace.FullPath = "team/api/nested"
				}
				json.NewEncoder(w).Encode(rows)
				return
			}
			fmt.Fprint(w, `[{"id":42,"name":"A","path":"demo","path_with_namespace":"team/api/demo"}]`)
		default:
			t.Error(r.URL)
		}
	})
	groups, e := api.Groups("")
	require.NoError(t, e)
	require.Len(t, groups, 1)
	p, e := api.Projects("team/api", "")
	require.NoError(t, e)
	require.Len(t, p, 1)
	require.Equal(t, 42, p[0].ID)
}
func TestNullCollection(t *testing.T) {
	api := server(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":null,"meta":{}}`)
	})
	tags, err := api.Tags("/projects/test1")
	require.NoError(t, err)
	require.Empty(t, tags)

	_, err = api.Compare("/projects/test1", "master", "release")
	require.EqualError(t, err, "missing Gitee V8 result")

	denied := server(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"code":403,"data":null}`)
	})
	_, err = denied.Tags("/projects/test1")
	require.ErrorContains(t, err, "code 403")
}

func TestGiteePrivateRefs(t *testing.T) {
	project := ProjectPath("team/api", "demo")
	api := server(t, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v8/projects/team%2Fapi%2Fdemo")
		switch path {
		case "/repository/branches/release%2Fv1":
			fmt.Fprint(w, `{"commit":{"id":"branch"}}`)
		case "/repository/commits/refs%2Ftags%2Fv1":
			fmt.Fprint(w, `{"id":"tag"}`)
		case "/merge_requests/12/commits":
			fmt.Fprint(w, `[{"id":"a","created_at":"2024-01-01T00:00:00Z"},{"id":"b","created_at":"2025-01-01T00:00:00Z"}]`)
		case "/repository/commits/compare":
			if r.URL.Query().Get("from") != "main" {
				t.Error("wrong base")
			}
			if r.URL.Query().Get("to") == "timeout" {
				fmt.Fprint(w, `{"compare_timeout":true,"commits":[]}`)
				return
			}
			fmt.Fprint(w, `{"commits":[],"diffs":[{"old_path":"a","new_path":"b"}]}`)
		default:
			t.Error(path)
			w.WriteHeader(404)
		}
	})
	b, e := api.Branch(project, "release/v1")
	require.NoError(t, e)
	require.Equal(t, "branch", b.ID)
	v, e := api.Commit(project, "refs/tags/v1")
	require.NoError(t, e)
	require.Equal(t, "tag", v.ID)
	pr, e := api.LatestPRCommit(project, 12)
	require.NoError(t, e)
	require.Equal(t, "b", pr.ID)
	d, e := api.Compare(project, "main", "feature")
	require.NoError(t, e)
	require.Equal(t, []Diff{{Old: "a", New: "b"}}, d.Diffs)
	_, e = api.Compare(project, "main", "timeout")
	require.Error(t, e)
}
func TestGiteePrivateHooksAndComments(t *testing.T) {
	cb, e := Callback("https://zadig.example/api/aslan/webhook?x=1&codehostID=3", 7)
	require.NoError(t, e)
	require.Equal(t, "https://zadig.example/api/aslan/webhook?codehostID=7&x=1", cb)
	require.NotEqual(t, HookSecret("secret", 7), HookSecret("secret", 8))
	api := server(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Method == "POST" || r.Method == "PUT" {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
		}
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v8/projects/team/demo") {
		case "POST /hooks":
			if !reflect.DeepEqual(body["headers"], []any{map[string]any{"key": "X-Gitee-Token", "value": "secret", "encrypted": true}}) {
				t.Error("incorrect token header")
			}
			if body["token"] != "secret" {
				t.Error("missing or incorrect webhook token")
			}
			if body["url"] != cb || body["update_requests_source_branch_events"] != true || body["update_requests_events"] == true {
				t.Error("bad subscriptions")
			}
			fmt.Fprint(w, `{"id":5}`)
		case "GET /hooks":
			fmt.Fprint(w, `[{"id":5,"title":"old","push_events":true,"tag_push_events":true,"other_events":true,
				"headers":[{"key":"x-gitee-token","value":"old"},{"key":"X-Test","value":"keep"}]},
				{"id":6,"title":"old","push_events":true,"headers":null}]`)
		case "PUT /hooks/6":
			if !reflect.DeepEqual(body["headers"], []any{tokenHeader("new")}) {
				t.Error("missing token header on legacy hook")
			}
		case "PUT /hooks/5":
			if !reflect.DeepEqual(body["headers"], []any{tokenHeader("new"), map[string]any{"key": "X-Test", "value": "keep"}}) {
				t.Error("incorrect rotated headers")
			}
			if body["title"] != "old" || body["token"] != "new" || body["create_tag_events"] != true || body["other_events"] != true || body["url"] != cb {
				t.Error("lost hook options")
			}
		case "DELETE /hooks/5":
			w.WriteHeader(204)
		case "POST /merge_requests/12/notes":
			if body["note"] != "running" {
				t.Error("wrong request")
			}
			fmt.Fprint(w, `{"data":{"id":42}}`)
		case "PUT /merge_requests/12/notes/42":
			if fmt.Sprint(body["note"]) != "map[note:done]" {
				t.Error("wrong update")
			}
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	})
	ctx := context.Background()
	project := ProjectPath("team", "demo")
	h := Hooks{api, cb, "secret"}
	id, e := h.CreateWebHook("team", "demo")
	require.NoError(t, e)
	require.Equal(t, "5", id)
	require.NoError(t, api.Rotate(ctx, project, id, cb, "new"))
	require.NoError(t, api.Rotate(ctx, project, "6", cb, "new"))
	require.Error(t, api.Rotate(ctx, project, "99", cb, "new"))
	require.NoError(t, h.DeleteWebHook("team", "demo", id))
	note, e := api.Comment(ctx, project, 12, "", "running")
	require.NoError(t, e)
	require.Equal(t, "42", note)
	_, e = api.Comment(ctx, project, 12, note, "done")
	require.NoError(t, e)
}

func init() { log.Init(&log.Config{Level: "error"}) }

func TestGiteePrivateWriteError(t *testing.T) {
	api := server(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"code":403,"data":null}`) })
	_, err := api.Comment(context.Background(), ProjectPath("team", "demo"), 12, "42", "done")
	require.Error(t, err)
}
