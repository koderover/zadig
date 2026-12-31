package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	giteeservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/gitee"
	commonutil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	"github.com/koderover/zadig/v2/pkg/tool/log"
)

func TestUltimateWorkspace(t *testing.T) {
	log.Init(&log.Config{Level: "error"})
	const owner = "enterprise/guoshouqunzu"
	const branch = "release/v1"
	const base = "/api/v8/projects/enterprise%2Fguoshouqunzu%2Ftest1/repository/"
	const manifests = "kind: Service\n---\nkind: Deployment"
	const raw = `{"code":403,"data":null}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Private-Token") != "test" || r.Header.Get("enterprise") != "tenant" {
			t.Error("unexpected authentication or method")
		}
		q := r.URL.Query()
		if r.URL.EscapedPath() == base+"branches/release%2Fv1" {
			fmt.Fprint(w, `{"data":{"commit":{"id":"head"}}}`)
			return
		}
		if q.Get("ref") != branch {
			t.Errorf("unexpected ref %q", q.Get("ref"))
		}
		switch r.URL.EscapedPath() {
		case base + "file_tree":
			if q.Get("recursive") != "false" {
				t.Error("expected single directory")
			}
			switch q.Get("path") {
			case "":
				fmt.Fprint(w, `[{"type":"tree","path":"yaml","name":"yaml"}]`)
			case "yaml":
				fmt.Fprint(w, `[{"type":"blob","path":"yaml/a b.yaml","name":"a b.yaml"},{"type":"blob","path":"yaml/readme.json","name":"readme.json"}]`)
			case "empty":
				fmt.Fprint(w, `{"data":null}`)
			default:
				http.NotFound(w, r)
			}
		case base + "files/yaml%2Fa%20b.yaml/raw":
			fmt.Fprint(w, manifests)
		case base + "files/yaml%2Freadme.json/raw":
			fmt.Fprint(w, raw)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	host := &systemconfig.CodeHost{ID: 36, Type: setting.SourceFromGiteePrivate, Address: srv.URL, PrivateAccessToken: "test", Enterprise: "tenant"}
	files, err := listUltimateDir(host, owner, "test1", branch, "/")
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "/", files[0].Parent)
	require.True(t, files[0].Mode.IsDir() && files[0].IsDir)
	files, err = listUltimateDir(host, owner, "test1", branch, "/yaml/")
	require.NoError(t, err)
	require.Len(t, files, 2)
	require.Equal(t, "a b.yaml", files[0].Name)
	require.False(t, files[0].IsDir)
	files, err = listUltimateDir(host, owner, "test1", branch, "empty")
	require.NoError(t, err)
	require.NotNil(t, files)
	require.Empty(t, files)
	loader, err := commonutil.GetYAMLLoader(host)
	require.NoError(t, err)
	docs, err := loader.GetYAMLContents(owner, "test1", "/yaml", branch, true, true)
	require.NoError(t, err)
	require.Equal(t, []string{"kind: Service", "kind: Deployment"}, docs)
	commit, err := loader.GetLatestRepositoryCommit(owner, "test1", "yaml", branch)
	require.NoError(t, err)
	require.Equal(t, "head", commit.SHA)
	api, err := giteeservice.NewUltimate(host)
	require.NoError(t, err)
	data, err := api.GetFileContent(owner, "test1", "yaml/readme.json", branch)
	require.NoError(t, err)
	require.Equal(t, raw, string(data))
	_, err = api.GetFileContent(owner, "test1", "missing", branch)
	require.ErrorContains(t, err, "404")
	_, err = api.GetFileContent(owner, "test1", "../invalid", branch)
	require.ErrorContains(t, err, "invalid")
}
