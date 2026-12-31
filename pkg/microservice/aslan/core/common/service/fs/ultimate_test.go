package fs

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/27149chen/afero"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	"github.com/stretchr/testify/require"
)

func TestUltimateChartArchive(t *testing.T) {
	log.Init(&log.Config{Level: "error"})
	for _, tc := range []struct {
		name, dir string
		files     []string
		fail      bool
	}{
		{"nested", "/apps/foo/", []string{"repo/apps/foo/Chart.yaml", "repo/apps/foo/templates/a.yaml", "repo/apps/foo2/extra", "repo/other"}, false},
		{"root", "/", []string{"repo/Chart.yaml", "repo/templates/a.yaml"}, false},
		{"missing", "apps/foo", []string{"repo/apps/foo2/Chart.yaml"}, true},
		{"unsafe", "apps/foo", []string{"repo/apps/foo/../Chart.yaml"}, true},
		{"link", "apps/foo", []string{"repo/apps/foo/link"}, true},
		{"duplicate", "apps/foo", []string{"repo/apps/foo/Chart.yaml", "repo/apps/foo/Chart.yaml"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			z := zip.NewWriter(&buf)
			for _, name := range tc.files {
				h := &zip.FileHeader{Name: name}
				if tc.name == "link" {
					h.SetMode(os.ModeSymlink | 0777)
				}
				w, err := z.CreateHeader(h)
				require.NoError(t, err)
				_, err = w.Write([]byte("name: app"))
				require.NoError(t, err)
			}
			require.NoError(t, z.Close())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.URL.EscapedPath() != "/api/v8/projects/org%2Fteam%2Frepo/repository/archive" || q.Get("format") != "zip" || q.Get("ref") != "heads/release/v1" || r.Header.Get("Private-Token") != "test" {
					t.Error("unexpected archive request")
				}
				if tc.dir == "/" && q.Has("path") || tc.dir != "/" && q.Get("path") != "apps/foo" {
					t.Error("incorrect archive directory")
				}
				w.Write(buf.Bytes())
			}))
			defer server.Close()
			getter, err := hostTreeGetter(&systemconfig.CodeHost{Type: setting.SourceFromGiteePrivate, Address: server.URL, PrivateAccessToken: "test"})
			require.NoError(t, err)
			tree, err := getter.GetTreeContents("org/team", "repo", tc.dir, "release/v1")
			if tc.fail {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			entries, err := fs.ReadDir(afero.NewIOFS(tree), "")
			require.NoError(t, err)
			if tc.dir == "/" {
				require.NoError(t, wrapRootChart(tree, "app", entries))
			} else {
				require.Len(t, entries, 1)
				require.Equal(t, "foo", entries[0].Name())
				require.NoError(t, tree.Rename("foo", "app"))
			}
			for _, name := range []string{"app/Chart.yaml", "app/templates/a.yaml"} {
				data, err := fs.ReadFile(afero.NewIOFS(tree), name)
				require.NoError(t, err)
				require.Equal(t, "name: app", string(data))
			}
		})
	}
}
