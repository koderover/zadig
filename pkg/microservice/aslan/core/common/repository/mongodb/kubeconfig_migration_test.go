package mongodb

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo/integration/mtest"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/tool/crypto"
	fsutil "github.com/koderover/zadig/v2/pkg/util/fs"
)

func TestKubeConfigMigration(t *testing.T) {
	root := t.TempDir()
	fsutil.Chroot(root)
	t.Cleanup(func() { fsutil.Chroot("/"); kubeConfigWritesBlocked.Store(false) })
	key := filepath.Join(root, "etc/zadig/kubeconfig/key")
	require.NoError(t, os.MkdirAll(filepath.Dir(key), 0700))
	require.NoError(t, os.WriteFile(key, []byte(base64.StdEncoding.EncodeToString(make([]byte, 32))), 0600))
	id := primitive.NewObjectID()
	const plain = "apiVersion: v1"
	sealed, err := crypto.SealKubeConfig(id.Hex(), plain)
	require.NoError(t, err)
	row := bson.D{{Key: "_id", Value: id}, {Key: "kube_config", Value: plain}}
	valid := bson.D{{Key: "_id", Value: id}, {Key: "kube_config", Value: sealed}}
	mt := mtest.New(t, mtest.NewOptions().ClientType(mtest.Mock))
	mt.Run("later invalid record prevents every migration write", func(mt *mtest.T) {
		ns := mt.DB.Name() + "." + mt.Coll.Name()
		mt.AddMockResponses(mtest.CreateCursorResponse(0, ns, mtest.FirstBatch, row, bson.D{{Key: "_id", Value: primitive.NewObjectID()}, {Key: "kube_config", Value: "ENC(bad)"}}))
		err := (&K8SClusterColl{Collection: mt.Coll}).EncryptKubeConfigs(mt.Context())
		require.Error(t, err)
		require.True(t, kubeConfigWritesBlocked.Load())
		for _, e := range mt.GetAllStartedEvents() {
			require.Equal(t, "find", e.CommandName)
		}
	})
	mt.Run("valid ciphertext allows repair without migrating anything", func(mt *mtest.T) {
		mt.AddMockResponses(mtest.CreateCursorResponse(0, mt.DB.Name()+"."+mt.Coll.Name(), mtest.FirstBatch, valid, bson.D{{Key: "_id", Value: primitive.NewObjectID()}, {Key: "kube_config", Value: sealed}}))
		require.Error(t, (&K8SClusterColl{Collection: mt.Coll}).EncryptKubeConfigs(mt.Context()))
		require.False(t, kubeConfigWritesBlocked.Load())
		require.Len(t, mt.GetAllStartedEvents(), 1)
	})
	mt.Run("already encrypted records require only one read", func(mt *mtest.T) {
		mt.AddMockResponses(mtest.CreateCursorResponse(0, mt.DB.Name()+"."+mt.Coll.Name(), mtest.FirstBatch, valid))
		require.NoError(t, (&K8SClusterColl{Collection: mt.Coll}).EncryptKubeConfigs(mt.Context()))
		require.Len(t, mt.GetAllStartedEvents(), 1)
	})
	mt.Run("write error preserves cluster and cause", func(mt *mtest.T) {
		mt.AddMockResponses(mtest.CreateCursorResponse(0, mt.DB.Name()+"."+mt.Coll.Name(), mtest.FirstBatch, row), mtest.CreateCommandErrorResponse(mtest.CommandError{Code: 13, Message: "write denied"}))
		err := (&K8SClusterColl{Collection: mt.Coll}).EncryptKubeConfigs(mt.Context())
		require.ErrorContains(t, err, id.Hex())
		require.ErrorContains(t, err, "write denied")
		require.True(t, kubeConfigWritesBlocked.Load())
	})
	mt.Run("verified migration compares original and seals value", func(mt *mtest.T) {
		mt.AddMockResponses(mtest.CreateCursorResponse(0, mt.DB.Name()+"."+mt.Coll.Name(), mtest.FirstBatch, row), mtest.CreateSuccessResponse(bson.E{Key: "n", Value: int32(1)}))
		require.NoError(t, (&K8SClusterColl{Collection: mt.Coll}).EncryptKubeConfigs(mt.Context()))
		require.False(t, kubeConfigWritesBlocked.Load())
		cmd := mt.GetAllStartedEvents()[1].Command.Lookup("updates").Array().Index(0).Value().Document()
		require.Equal(t, plain, cmd.Lookup("q", "kube_config").StringValue())
		encrypted := cmd.Lookup("u", "$set", "kube_config").StringValue()
		require.NotEqual(t, plain, encrypted)
		got, err := crypto.OpenKubeConfig(id.Hex(), encrypted)
		require.NoError(t, err)
		require.Equal(t, plain, got)
	})
	mt.Run("another replica wins repeated races without restarting migration", func(mt *mtest.T) {
		ns := mt.DB.Name() + "." + mt.Coll.Name()
		var records []bson.D
		for range 4 {
			records = append(records, bson.D{{Key: "_id", Value: primitive.NewObjectID()}, {Key: "kube_config", Value: plain}})
		}
		mt.AddMockResponses(mtest.CreateCursorResponse(0, ns, mtest.FirstBatch, records...))
		for _, record := range records {
			winner, err := crypto.SealKubeConfig(record[0].Value.(primitive.ObjectID).Hex(), plain)
			require.NoError(t, err)
			mt.AddMockResponses(mtest.CreateSuccessResponse(bson.E{Key: "n", Value: int32(0)}), mtest.CreateCursorResponse(0, ns, mtest.FirstBatch, bson.D{record[0], {Key: "kube_config", Value: winner}}))
		}
		require.NoError(t, (&K8SClusterColl{Collection: mt.Coll}).EncryptKubeConfigs(mt.Context()))
		require.False(t, kubeConfigWritesBlocked.Load())
		events := mt.GetAllStartedEvents()
		require.Len(t, events, 9)
		for i, record := range records {
			require.Equal(t, record[0].Value, events[2*i+2].Command.Lookup("filter", "_id").ObjectID())
		}
	})
	mt.Run("cannot authenticate concurrent write", func(mt *mtest.T) {
		ns := mt.DB.Name() + "." + mt.Coll.Name()
		mt.AddMockResponses(mtest.CreateCursorResponse(0, ns, mtest.FirstBatch, row), mtest.CreateSuccessResponse(bson.E{Key: "n", Value: int32(0)}), mtest.CreateCursorResponse(0, ns, mtest.FirstBatch, bson.D{row[0], {Key: "kube_config", Value: "ENC(bad)"}}))
		require.Error(t, (&K8SClusterColl{Collection: mt.Coll}).EncryptKubeConfigs(mt.Context()))
		require.True(t, kubeConfigWritesBlocked.Load())
	})
	mt.Run("metadata update cannot overwrite newer credentials", func(mt *mtest.T) {
		c := &models.K8SCluster{ID: id, KubeConfig: "stale"}
		mt.AddMockResponses(mtest.CreateSuccessResponse(bson.E{Key: "value", Value: bson.M{"kube_config": "new"}}))
		require.NoError(t, (&K8SClusterColl{Collection: mt.Coll}).UpdateMutableFields(c, id.Hex(), nil))
		require.Equal(t, "new", c.KubeConfig)
		_, err := mt.GetStartedEvent().Command.LookupErr("update", "$set", "kube_config")
		require.Error(t, err)
	})
	mt.Run("explicit credential change rejects concurrent edit", func(mt *mtest.T) {
		kubeConfigWritesBlocked.Store(false)
		old := "old"
		c := &models.K8SCluster{ID: id, KubeConfig: plain}
		mt.AddMockResponses(mtest.CreateSuccessResponse(bson.E{Key: "value", Value: nil}))
		require.Error(t, (&K8SClusterColl{Collection: mt.Coll}).UpdateMutableFields(c, id.Hex(), &old))
		require.Equal(t, old, mt.GetStartedEvent().Command.Lookup("query", "kube_config").StringValue())
	})
}
