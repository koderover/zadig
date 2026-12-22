package handler

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/multicluster/service"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/crypto"
	fsutil "github.com/koderover/zadig/v2/pkg/util/fs"
)

func setupClusterKey(t *testing.T) {
	root := t.TempDir()
	fsutil.Chroot(root)
	t.Cleanup(func() { fsutil.Chroot("/") })
	key := filepath.Join(root, "etc/zadig/kubeconfig/key")
	require.NoError(t, os.MkdirAll(filepath.Dir(key), 0700))
	require.NoError(t, os.WriteFile(key, []byte(base64.StdEncoding.EncodeToString(make([]byte, 32))), 0600))
}
func TestClusterListResponse(t *testing.T) {
	setupClusterKey(t)
	core, logs := observer.New(zap.WarnLevel)
	logger := zap.New(core).Sugar()
	const plain = "apiVersion: v1\nkind: Config"
	sealed, err := crypto.SealKubeConfig("a", plain)
	require.NoError(t, err)
	for _, value := range []string{sealed, plain} {
		for _, allowed := range []bool{true, false} {
			items := clusterListResponse(logger, []*service.K8SCluster{{ID: "a", Type: setting.KubeConfigClusterType, KubeConfig: value}}, allowed)
			if allowed {
				require.Equal(t, plain, items[0].KubeConfig)
			} else {
				require.Empty(t, items[0].KubeConfig)
			}
		}
	}
	items := clusterListResponse(logger, []*service.K8SCluster{{ID: "b", Type: setting.KubeConfigClusterType, KubeConfig: sealed}, {ID: "a", Type: setting.KubeConfigClusterType, KubeConfig: sealed}}, true)
	require.Empty(t, items[0].KubeConfig)
	require.Equal(t, plain, items[1].KubeConfig)
	require.Equal(t, 1, logs.Len())
	require.Contains(t, logs.All()[0].Message, "cluster b")
	require.NotContains(t, logs.All()[0].Message, sealed)
}

func TestClusterResponse(t *testing.T) {
	setupClusterKey(t)
	cluster := &commonmodels.K8SCluster{ID: primitive.NewObjectID(), Type: setting.KubeConfigClusterType}
	const plain = "apiVersion: v1"
	sealed, err := crypto.SealKubeConfig(cluster.ID.Hex(), plain)
	require.NoError(t, err)
	cluster.KubeConfig = sealed
	result, err := clusterResponse(cluster, true)
	require.NoError(t, err)
	require.Equal(t, plain, result.KubeConfig)
	require.Equal(t, sealed, cluster.KubeConfig)
	result, err = clusterResponse(cluster, false)
	require.NoError(t, err)
	require.Empty(t, result.KubeConfig)
	cluster.ID = primitive.NewObjectID()
	result, err = clusterResponse(cluster, true)
	require.Error(t, err)
	require.Nil(t, result)
	cluster.Type = setting.AgentClusterType
	result, err = clusterResponse(cluster, true)
	require.NoError(t, err)
	require.Empty(t, result.KubeConfig)
}
