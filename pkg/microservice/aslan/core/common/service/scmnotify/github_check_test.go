package scmnotify

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
)

func TestGitCheckProvider(t *testing.T) {
	host := &systemconfig.CodeHost{ID: 36, Type: setting.SourceFromGiteePrivate}
	calls := 0
	s := &Service{getCodeHost: func(id int) (*systemconfig.CodeHost, error) {
		calls++
		require.Equal(t, host.ID, id)
		return host, nil
	}}
	log := zap.NewNop().Sugar()
	args := &models.WorkflowV4{}
	args.HookPayload = &models.HookPayload{CodehostID: 36, Owner: "enterprise/team", Repo: "test1"}
	require.NoError(t, s.CreateGitCheckForWorkflowV4(args, 20, log))
	require.Zero(t, calls)
	args.HookPayload.IsPr = true
	for _, provider := range []string{setting.SourceFromGiteePrivate, setting.SourceFromGitee, setting.SourceFromGitlab} {
		host.Type = provider
		require.NoError(t, s.CreateGitCheckForWorkflowV4(args, 20, log))
		require.NoError(t, s.UpdateGitCheckForWorkflowV4(args, 20, log))
		require.NoError(t, s.CompleteGitCheckForWorkflowV4(args, 20, config.StatusPassed, log))
	}
	require.Equal(t, 9, calls)
	host.Type = setting.SourceFromGithub
	got, err := s.githubCheckHost(args.HookPayload)
	require.NoError(t, err)
	require.Same(t, host, got)
}
