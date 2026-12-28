package service

import (
	"github.com/koderover/zadig/v2/pkg/microservice/systemconfig/core/codehost/repository/models"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	"github.com/koderover/zadig/v2/pkg/types"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestGiteePrivateConfiguration(t *testing.T) {
	old := &models.CodeHost{Address: "https://example.org", PrivateAccessToken: "token", Enterprise: "tenant"}
	h := &models.CodeHost{Address: old.Address + "/", AccessToken: "stale", RefreshToken: "stale"}
	require.NoError(t, PrepareGiteePrivate(h, old))
	require.Equal(t, "token", h.PrivateAccessToken)
	require.Empty(t, h.AccessToken)
	require.Empty(t, h.RefreshToken)
	require.Empty(t, h.Enterprise)
	require.Equal(t, types.PrivateAccessTokenAuthType, h.AuthType)
	require.Error(t, PrepareGiteePrivate(&models.CodeHost{Address: "https://other.example"}, old))
	h.PrivateAccessToken = "new"
	require.NoError(t, PrepareGiteePrivate(h, old))
	require.Equal(t, "new", h.PrivateAccessToken)
}

func init() { log.Init(&log.Config{Level: "error"}) }
