package webhook

import (
	"fmt"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	"github.com/koderover/zadig/v2/pkg/tool/gitee"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGiteePrivateTokenFailureLog(t *testing.T) {
	for _, token := range []string{"", "wrong-secret"} {
		core, logs := observer.New(zap.ErrorLevel)
		req := httptest.NewRequest("POST", "/webhook?codehostID=36", nil)
		req.Header.Set("X-Gitee-Event", "Push Hook")
		req.Header.Set("X-Gitee-Token", token)
		err := ProcessGiteeHook([]byte("private-body"), req, "test", zap.New(core).Sugar())
		require.EqualError(t, err, "invalid Gitee webhook token")
		require.Equal(t, 1, logs.Len())
		fields := logs.All()[0].ContextMap()
		require.EqualValues(t, 36, fields["codehostID"])
		require.Equal(t, gitee.EventTypePush, fields["gitee_event"])
		require.Equal(t, token != "", fields["token_present"])
		require.Equal(t, err.Error(), fields["error"])
		require.NotContains(t, fmt.Sprint(fields), "wrong-secret")
		require.NotContains(t, fmt.Sprint(fields), "private-body")
	}
}

func TestGiteePrivateRoute(t *testing.T) {
	require.Equal(t, "gitee-ultimate", setting.SourceFromGiteePrivate)
	id, e := privateHostID("other=1&codehostID=12")
	require.NoError(t, e)
	require.Equal(t, 12, id)
	id, e = privateHostID("")
	require.NoError(t, e)
	require.Zero(t, id)
	for _, q := range []string{"codehostID=", "codehostID=-1", "codehostID=0", "codehostID=x", "codehostID=1&codehostID=2"} {
		_, e = privateHostID(q)
		require.Error(t, e)
	}
	repo := &commonmodels.MainHookRepo{Source: setting.SourceFromGiteePrivate, CodehostID: 12, RepoOwner: "org", RepoNamespace: "org/team", RepoName: "demo"}
	var old *privateDelivery
	require.False(t, old.matches(repo))
	d := &privateDelivery{host: 12}
	require.True(t, d.matches(repo))
	require.Equal(t, "org/team/demo", giteeRepoPath(repo))
	repo.CodehostID = 9
	require.False(t, d.matches(repo))
	repo.Source = setting.SourceFromGitee
	require.True(t, old.matches(repo))
	require.False(t, d.matches(repo))
}
func TestGiteePrivateEvents(t *testing.T) {
	h := &systemconfig.CodeHost{ID: 7, Address: "https://git.example.org", Enterprise: "org"}
	for _, tc := range []struct {
		action   string
		kind     gitee.EventType
		accepted bool
	}{
		{"open", gitee.EventTypeMergeRequest, true}, {"update", gitee.EventTypeMergeRequest, false}, {"update_source_branch", gitee.EventTypeMergeRequest, true}, {"push_code", gitee.EventTypePush, true}, {"create", gitee.EventTypeTagPush, true},
	} {
		raw, e := os.ReadFile("testdata/giteeprivate/" + tc.action + ".json")
		require.NoError(t, e)
		ev, d, e := parsePrivateGitee(h, tc.kind, raw)
		require.NoError(t, e)
		require.Equal(t, tc.accepted, ev != nil, tc.action)
		if !tc.accepted {
			continue
		}
		require.Equal(t, 7, d.host)
		switch v := ev.(type) {
		case *gitee.PullRequestEvent:
			require.Equal(t, 12, v.PullRequest.Number)
			require.Equal(t, "main", v.PullRequest.Base.Ref)
			require.NotEmpty(t, v.PullRequest.Head.Sha)
		case *gitee.PushEvent:
			require.Equal(t, "after", v.After)
			require.Len(t, v.Commits, 1)
		case *gitee.TagPushEvent:
			require.Equal(t, "org/team/demo", v.Project.PathWithNamespace)
		default:
			t.Fatal("incorrect event type")
		}
	}
	raw, e := os.ReadFile("testdata/giteeprivate/update.json")
	require.NoError(t, e)
	for _, replace := range [][2]string{{"source_branch_changed", "target_branch_changed"}, {"source_branch_changed", "title_changed"}, {"update", "close"}, {"update", "merge"}} {
		ev, _, e := parsePrivateGitee(h, gitee.EventTypeMergeRequest, []byte(strings.ReplaceAll(string(raw), replace[0], replace[1])))
		require.NoError(t, e)
		require.Nil(t, ev)
	}
	for _, bad := range []string{"{", strings.ReplaceAll(string(raw), "git.example.org", "git.example.org.evil"), strings.ReplaceAll(string(raw), `"uuid": "org"`, `"uuid": "other"`)} {
		_, _, e := parsePrivateGitee(h, gitee.EventTypeMergeRequest, []byte(bad))
		require.Error(t, e)
	}
}

type fakeDeliveries struct{ sync.Map }

func (s *fakeDeliveries) SetNX(key, v string, _ time.Duration) (bool, error) {
	_, exists := s.LoadOrStore(key, v)
	return !exists, nil
}
func (s *fakeDeliveries) CompareAndDelete(key, v string) (bool, error) {
	return s.Map.CompareAndDelete(key, v), nil
}
func TestGiteePrivateConcurrentDelivery(t *testing.T) {
	s := new(fakeDeliveries)
	var wg sync.WaitGroup
	var n atomic.Int32
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, _ := claimDelivery(s, "a", "request")
			if ok {
				n.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), n.Load())
	release, ok, e := claimDelivery(s, "b", "first")
	require.NoError(t, e)
	require.True(t, ok)
	release()
	_, ok, e = claimDelivery(s, "b", "retry")
	require.NoError(t, e)
	require.True(t, ok)
	release()
	_, ok, _ = claimDelivery(s, "b", "again")
	require.False(t, ok)
}

func TestGiteePrivateYAMLSync(t *testing.T) {
	log.Init(&log.Config{Level: "error"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/branches/main"):
			fmt.Fprint(w, `{"commit":{"id":"snapshot"}}`)
		case r.URL.Query().Get("ref") != "snapshot":
			t.Error("expected sync to use the commit SHA")
			http.Error(w, "incorrect ref", 400)
		case strings.HasSuffix(r.URL.Path, "/file_tree") && r.URL.Query().Get("path") == "yaml":
			fmt.Fprint(w, `[{"name":"service.yaml","path":"yaml/service.yaml","type":"blob"}]`)
		case strings.HasSuffix(r.URL.Path, "/files/yaml/service.yaml/raw"):
			fmt.Fprint(w, "kind: Service")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	host := &systemconfig.CodeHost{Type: setting.SourceFromGiteePrivate, Address: srv.URL, PrivateAccessToken: "test"}
	tmpl := &commonmodels.YamlTemplate{RepoName: "test1", Path: "yaml", LoadFromDir: true, Commit: &commonmodels.Commit{SHA: "snapshot"}}
	content, err := giteeTemplateContent(host, tmpl, "org/team")
	require.NoError(t, err)
	require.Equal(t, "kind: Service", content)
	svc := &commonmodels.Service{RepoOwner: "org/team", RepoName: "test1", LoadPath: "yaml/service.yaml", Yaml: content, BranchName: "main"}
	require.NoError(t, syncUltimateYAMLService(host, svc, zap.NewNop().Sugar()))
	require.Nil(t, svc.Commit, "unchanged YAML should not create a revision")
}

func TestGiteePrivateChartChanges(t *testing.T) {
	push := &gitee.PushEvent{Commits: []gitee.PushEventCommit{
		{Modified: []string{"charts/app2/values.yaml"}},
		{Added: []string{"charts/web/Chart.yaml"}, Removed: []string{"charts/db/templates/svc.yaml"}},
	}}
	require.False(t, ultimateChartChanged(push, "charts/app"))
	for _, dir := range []string{"/", "charts/app2", "/charts/web/", "charts/db"} {
		require.True(t, ultimateChartChanged(push, dir), dir)
	}
	require.True(t, ultimateChartChanged(&gitee.PushEvent{}, "charts/app"))
}
