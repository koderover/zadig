package handler

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/multicluster/service"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/crypto"
	fsutil "github.com/koderover/zadig/v2/pkg/util/fs"
	"github.com/stretchr/testify/require"
)

func TestClusterListResponse(t *testing.T) {
	root := t.TempDir()
	fsutil.Chroot(root)
	t.Cleanup(func() { fsutil.Chroot("/") })
	key := filepath.Join(root, "etc/zadig/kubeconfig/key")
	require.NoError(t, os.MkdirAll(filepath.Dir(key), 0700))
	require.NoError(t, os.WriteFile(key, []byte(base64.StdEncoding.EncodeToString(make([]byte, 32))), 0600))
	const plain = "apiVersion: v1\nkind: Config"
	sealed, err := crypto.SealKubeConfig("a", plain)
	require.NoError(t, err)
	for _, value := range []string{sealed, plain} {
		for _, allowed := range []bool{true, false} {
			items, err := clusterListResponse([]*service.K8SCluster{{ID: "a", Type: setting.KubeConfigClusterType, KubeConfig: value}}, allowed)
			require.NoError(t, err)
			if allowed {
				require.Equal(t, plain, items[0].KubeConfig)
			} else {
				require.Empty(t, items[0].KubeConfig)
			}
		}
	}
	items, err := clusterListResponse([]*service.K8SCluster{{ID: "b", Type: setting.KubeConfigClusterType, KubeConfig: sealed}}, true)
	require.Error(t, err)
	require.Nil(t, items)
}
