package step

import (
	"github.com/koderover/zadig/v2/pkg/types"
	"github.com/stretchr/testify/require"
	"net/url"
	"testing"
)

func TestGiteePrivateGitAuth(t *testing.T) {
	require.Equal(t, "gitee-ultimate", types.ProviderGiteePrivate)
	r := &types.Repository{Source: types.ProviderGiteePrivate, Address: "https://git.example.org", OauthToken: "a@b"}
	raw := HTTPSCloneURL(r.Source, r.OauthToken, "team/sub", "demo", r.Address)
	u, e := url.Parse(raw)
	require.NoError(t, e)
	require.Equal(t, "/team/sub/demo.git", u.Path)
	require.Equal(t, "oauth2", u.User.Username())
	for _, tc := range []struct {
		base string
		auth bool
	}{{r.Address, true}, {r.Address + ".evil", false}, {"http://git.example.org", false}} {
		result, err := convertToOAuthURL(raw, tc.base+"/org/lib.git", r, nil)
		require.NoError(t, err)
		sub, err := url.Parse(result)
		require.NoError(t, err)
		require.Equal(t, tc.auth, sub.User != nil)
	}
}
