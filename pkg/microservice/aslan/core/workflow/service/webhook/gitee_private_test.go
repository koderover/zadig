package webhook

import (
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	"github.com/koderover/zadig/v2/pkg/tool/gitee"
	"github.com/stretchr/testify/require"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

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
