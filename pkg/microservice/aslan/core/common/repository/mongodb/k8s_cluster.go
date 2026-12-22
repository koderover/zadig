/*
Copyright 2021 The KodeRover Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package mongodb

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/koderover/zadig/v2/pkg/tool/crypto"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
	mongotool "github.com/koderover/zadig/v2/pkg/tool/mongo"
)

type ClusterListOpts struct {
	IDs []string
}

type K8SClusterColl struct {
	*mongo.Collection

	coll string
}

func NewK8SClusterColl() *K8SClusterColl {
	name := models.K8SCluster{}.TableName()
	return &K8SClusterColl{
		Collection: mongotool.Database(config.MongoDatabase()).Collection(name),
		coll:       name,
	}
}

func (c *K8SClusterColl) GetCollectionName() string {
	return c.coll
}

func (c *K8SClusterColl) EnsureIndex(_ context.Context) error {
	return nil
}

func (c *K8SClusterColl) Delete(id string) error {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return err
	}

	query := bson.M{"_id": oid}
	_, err = c.DeleteOne(context.TODO(), query)
	return err
}

func (c *K8SClusterColl) RemoveWorkflowProject(projectName string) error {
	_, err := c.UpdateMany(context.TODO(),
		bson.M{"advanced_config.workflow_project_names": projectName},
		bson.M{"$pull": bson.M{"advanced_config.workflow_project_names": projectName}},
	)
	return err
}

func (c *K8SClusterColl) Create(cluster *models.K8SCluster, id string) error {
	if id != "" {
		cluster.ID, _ = primitive.ObjectIDFromHex(id)
		// If the local cluster already exists, do not insert，and return nil
		if _, err := c.Get(id); err == nil {
			return nil
		}
	}
	if cluster.ID.IsZero() {
		cluster.ID = primitive.NewObjectID()
	}
	if err := protectKubeConfig(cluster); err != nil {
		return err
	}
	res, err := c.InsertOne(context.TODO(), cluster)
	if err != nil {
		return err
	}
	if oid, ok := res.InsertedID.(primitive.ObjectID); ok {
		cluster.ID = oid
	}

	return err
}

// Update ...
func (c *K8SClusterColl) Update(cluster *models.K8SCluster) error {
	if err := protectKubeConfig(cluster); err != nil {
		return err
	}
	_, err := c.UpdateOne(context.TODO(), bson.M{"_id": cluster.ID}, bson.M{"$set": cluster})
	return err
}

func (c *K8SClusterColl) UpdateScheduleStrategy(cluster *models.K8SCluster) error {
	_, err := c.UpdateOne(context.TODO(), bson.M{"_id": cluster.ID}, bson.M{"$set": bson.M{
		"advanced_config.schedule_strategy": cluster.AdvancedConfig.ScheduleStrategy,
	}})
	return err
}

// Get ...
func (c *K8SClusterColl) Get(id string) (*models.K8SCluster, error) {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return nil, err
	}

	query := bson.M{"_id": oid}
	res := &models.K8SCluster{}
	err = c.FindOne(context.TODO(), query).Decode(res)

	return res, err
}

func (c *K8SClusterColl) EnsureAgentToken(id, encToken, hash string) (string, error) {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return "", err
	}

	res := &models.K8SCluster{}
	err = c.FindOneAndUpdate(
		context.TODO(),
		bson.M{
			"_id": oid,
			"$or": []bson.M{
				{"agent_token_hash": bson.M{"$exists": false}},
				{"agent_token_hash": ""},
			},
		},
		bson.M{"$set": bson.M{
			"agent_token_enc":  encToken,
			"agent_token_hash": hash,
		}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(res)
	if err == nil {
		return res.AgentTokenEnc, nil
	}
	if err != mongo.ErrNoDocuments {
		return "", err
	}

	res, err = c.Get(id)
	if err != nil {
		return "", err
	}
	return res.AgentTokenEnc, nil
}

func (c *K8SClusterColl) HasDuplicateName(id, name string) (bool, error) {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return false, err
	}

	query := bson.M{"_id": bson.M{"$ne": oid}, "name": name}

	count, err := c.CountDocuments(context.TODO(), query)
	if err != nil {
		return false, err
	}

	return count > 0, nil
}

func (c *K8SClusterColl) Count() (int64, error) {
	query := bson.M{}

	ctx := context.Background()
	count, err := c.Collection.CountDocuments(ctx, query)
	if err != nil {
		return 0, err
	}

	return count, nil
}

func (c *K8SClusterColl) List(opts *ClusterListOpts) ([]*models.K8SCluster, error) {
	var clusters []*models.K8SCluster

	if opts == nil {
		opts = &ClusterListOpts{}
	}

	query := bson.M{}
	if len(opts.IDs) > 0 {
		var ids []primitive.ObjectID
		for _, id := range opts.IDs {
			oid, err := primitive.ObjectIDFromHex(id)
			if err != nil {
				return nil, err
			}
			ids = append(ids, oid)
		}

		query["_id"] = bson.M{"$in": ids}
	}

	cursor, err := c.Collection.Find(context.TODO(), query)
	if err != nil {
		return nil, err
	}
	err = cursor.All(context.TODO(), &clusters)
	if err != nil {
		return nil, err
	}

	return clusters, err
}

func (c *K8SClusterColl) Find(clusterType string) ([]*models.K8SCluster, error) {
	var clusters []*models.K8SCluster

	query := bson.M{}
	if clusterType != "" {
		switch clusterType {
		case setting.ProdENV:
			query["production"] = true
		default:
			query["production"] = false
		}
	}

	cursor, err := c.Collection.Find(context.TODO(), query)
	if err != nil {
		return nil, err
	}
	err = cursor.All(context.TODO(), &clusters)
	if err != nil {
		return nil, err
	}

	return clusters, err
}

func (c *K8SClusterColl) FindByName(name string) (*models.K8SCluster, error) {
	res := &models.K8SCluster{}
	err := c.FindOne(context.TODO(), bson.M{"name": name}).Decode(res)

	return res, err
}

func (c *K8SClusterColl) FindByID(ID string) (*models.K8SCluster, error) {
	clusterID, err := primitive.ObjectIDFromHex(ID)
	if err != nil {
		return nil, err
	}
	res := &models.K8SCluster{}
	err = c.FindOne(context.TODO(), bson.M{"_id": clusterID}).Decode(res)

	return res, err
}

// Metadata-only edits must never write a possibly stale copy of the credential.
func mutableClusterFields(cluster *models.K8SCluster, previous *string) (bson.M, bson.M, error) {
	filter := bson.M{"_id": cluster.ID}
	fields := bson.M{
		"name":            cluster.Name,
		"description":     cluster.Description,
		"tags":            cluster.Tags,
		"namespace":       cluster.Namespace,
		"production":      cluster.Production,
		"advanced_config": cluster.AdvancedConfig,
		"cache":           cluster.Cache,
		"dind_cfg":        cluster.DindCfg,
		"type":            cluster.Type,
		"share_storage":   cluster.ShareStorage,
		"provider":        cluster.Provider,
	}
	if previous != nil {
		if err := protectKubeConfig(cluster); err != nil {
			return nil, nil, err
		}
		if *previous == "" {
			filter["$or"] = bson.A{bson.M{"kube_config": ""}, bson.M{"kube_config": nil}}
		} else {
			filter["kube_config"] = *previous
		}
		fields["kube_config"] = cluster.KubeConfig
	}
	return filter, fields, nil
}

func (c *K8SClusterColl) UpdateMutableFields(cluster *models.K8SCluster, id string, previous *string) error {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return err
	}
	cluster.ID = oid
	filter, fields, err := mutableClusterFields(cluster, previous)
	if err != nil {
		return err
	}
	var saved struct {
		Config string `bson:"kube_config"`
	}
	err = c.FindOneAndUpdate(context.TODO(), filter, bson.M{"$set": fields}, options.FindOneAndUpdate().SetReturnDocument(options.After).SetProjection(bson.M{"kube_config": 1})).Decode(&saved)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return errors.New("cluster or credential changed, reload before saving")
	}
	if err != nil {
		return err
	}
	cluster.KubeConfig = saved.Config
	return nil
}

func (c *K8SClusterColl) UpdateStatus(cluster *models.K8SCluster) error {
	_, err := c.UpdateOne(context.TODO(),
		bson.M{"_id": cluster.ID}, bson.M{"$set": bson.M{
			"status": cluster.Status,
		}},
	)

	return err
}

func (c *K8SClusterColl) UpdateUpgradeAgentInfo(id, updateHubagentErrorMsg string) error {
	clusterID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return err
	}
	_, err = c.UpdateOne(context.TODO(),
		bson.M{"_id": clusterID}, bson.M{"$set": bson.M{
			"update_hubagent_error_msg": updateHubagentErrorMsg,
		}},
	)
	return err
}

func (c *K8SClusterColl) FindConnectedClusters() ([]*models.K8SCluster, error) {
	var clusters []*models.K8SCluster
	cursor, err := c.Collection.Find(context.TODO(), bson.M{"disconnected": false})
	if err != nil {
		return nil, err
	}
	err = cursor.All(context.TODO(), &clusters)

	return clusters, err
}

func (c *K8SClusterColl) UpdateConnectState(id string, disconnected bool) error {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return err
	}

	newState := bson.M{"disconnected": disconnected}

	if disconnected {
		newState["status"] = string(setting.Disconnected)
	} else {
		newState["status"] = string(setting.Pending)
	}

	_, err = c.UpdateMany(context.TODO(), bson.M{"_id": oid}, bson.M{"$set": newState})
	return err
}

func (c *K8SClusterColl) GetByToken(token string) (*models.K8SCluster, error) {
	id, err := crypto.AesDecrypt(token)
	if err != nil {
		return nil, err
	}

	return c.Get(id)
}

func (c *K8SClusterColl) GetByAgentToken(token string) (*models.K8SCluster, error) {
	if token == "" {
		return nil, mongo.ErrNoDocuments
	}

	res := &models.K8SCluster{}
	err := c.FindOne(context.TODO(), bson.M{"agent_token_hash": crypto.Sha256([]byte(token))}).Decode(res)
	return res, err
}

func (c *K8SClusterColl) FindActiveClusters() ([]*models.K8SCluster, error) {
	connectedClusters, err := c.FindConnectedClusters()
	if err != nil {
		return nil, err
	}

	activeClusters := []*models.K8SCluster{}
	for _, cluster := range connectedClusters {
		if cluster.Status != setting.Normal {
			continue
		}

		activeClusters = append(activeClusters, cluster)
	}

	return activeClusters, nil
}

var kubeConfigWritesBlocked atomic.Bool

func protectKubeConfig(cluster *models.K8SCluster) error {
	if cluster.KubeConfig != "" && kubeConfigWritesBlocked.Load() {
		return errors.New("kubeconfig writes disabled: check the migration log and restart Aslan")
	}
	sealed, err := crypto.SealKubeConfig(cluster.ID.Hex(), cluster.KubeConfig)
	if err != nil {
		return err
	}
	cluster.KubeConfig = sealed
	return nil
}

// Verify all existing ciphertext before the first write. Keep only plaintext
// candidates in memory. A failed preflight leaves the database unchanged.
func (c *K8SClusterColl) EncryptKubeConfigs(ctx context.Context) error {
	kubeConfigWritesBlocked.Store(true)
	cur, err := c.Collection.Find(ctx, bson.M{"kube_config": bson.M{"$type": "string", "$ne": ""}}, options.Find().SetProjection(bson.M{"kube_config": 1}))
	if err != nil {
		return err
	}
	defer cur.Close(ctx)
	var pending []credentialRecord
	var invalid []string
	for cur.Next(ctx) {
		var row credentialRecord
		if err := cur.Decode(&row); err != nil {
			return err
		}
		if !strings.HasPrefix(row.Value, "ENC(") {
			pending = append(pending, row)
			continue
		}
		if _, err := crypto.OpenKubeConfig(row.ID.Hex(), row.Value); err != nil {
			invalid = append(invalid, row.ID.Hex())
		}
	}
	if err := cur.Err(); err != nil {
		return err
	}
	// Never pin a new key if any ciphertext failed verification. An existing
	// key check can still authenticate the key and permit an explicit repair.
	if len(invalid) > 0 {
		if err := c.verifyKubeConfigKey(ctx, false); err != nil {
			return fmt.Errorf("kubeconfig validation failed for clusters %v; writes blocked: %w", invalid, err)
		}
		kubeConfigWritesBlocked.Store(false)
		return fmt.Errorf("repair kubeconfigs for clusters %v and restart to finish migration", invalid)
	}
	if err := c.verifyKubeConfigKey(ctx, true); err != nil {
		return err
	}
	for _, row := range pending {
		sealed, err := crypto.SealKubeConfig(row.ID.Hex(), row.Value)
		if err != nil {
			return err
		}
		result, err := c.UpdateOne(ctx, bson.M{"_id": row.ID, "kube_config": row.Value}, bson.M{"$set": bson.M{"kube_config": sealed}})
		if err != nil {
			return fmt.Errorf("failed to migrate kubeconfig for cluster %s", row.ID.Hex())
		}
		if result.MatchedCount == 0 {
			return errors.New("cluster changed during migration; retry verification")
		}
	}
	kubeConfigWritesBlocked.Store(false)
	return nil
}

type credentialRecord struct {
	ID    primitive.ObjectID `bson:"_id"`
	Value string             `bson:"kube_config"`
}

func (c *K8SClusterColl) verifyKubeConfigKey(ctx context.Context, initialize bool) error {
	const id = "kubeconfig-v1"
	var check struct {
		Proof string `bson:"proof"`
	}
	checks := c.Database().Collection("kubeconfig_key_check")
	filter := bson.M{"_id": id}
	if initialize {
		// Atomic first-use key binding across concurrently starting replicas.
		proof, err := crypto.SealKubeConfig(id, id)
		if err != nil {
			return err
		}
		err = checks.FindOneAndUpdate(ctx, filter, bson.M{"$setOnInsert": bson.M{"proof": proof}}, options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)).Decode(&check)
		if err != nil {
			return err
		}
	} else if err := checks.FindOne(ctx, filter).Decode(&check); err != nil {
		return err
	}
	if !strings.HasPrefix(check.Proof, "ENC(") {
		return errors.New("invalid kubeconfig key check")
	}
	value, err := crypto.OpenKubeConfig(id, check.Proof)
	if err != nil || value != id {
		return errors.New("kubeconfig key does not match database")
	}
	return nil
}
