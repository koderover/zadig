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
	"time"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
	mongotool "github.com/koderover/zadig/v2/pkg/tool/mongo"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type PrivateKeyArgs struct {
	Name        string
	ProjectName string
	SystemOnly  bool
}

type PrivateKeyColl struct {
	*mongo.Collection

	coll string
}

func NewPrivateKeyColl() *PrivateKeyColl {
	name := models.PrivateKey{}.TableName()
	return &PrivateKeyColl{
		Collection: mongotool.Database(config.MongoDatabase()).Collection(name),
		coll:       name,
	}
}

func (c *PrivateKeyColl) GetCollectionName() string {
	return c.coll
}

func (c *PrivateKeyColl) EnsureIndex(ctx context.Context) error {
	mods := []mongo.IndexModel{
		{
			Keys:    bson.M{"label": 1},
			Options: options.Index().SetUnique(false),
		},
		{
			Keys:    bson.M{"name": 1},
			Options: options.Index().SetUnique(true),
		},
	}

	_, err := c.Indexes().CreateMany(ctx, mods, mongotool.CreateIndexOptions(ctx))
	return err
}

type FindPrivateKeyOption struct {
	ID      string
	Address string
	Token   string
	Labels  []string
	Status  string
}

func (c *PrivateKeyColl) Find(option FindPrivateKeyOption) (*models.PrivateKey, error) {
	privateKey := new(models.PrivateKey)
	query := bson.M{}
	if option.ID != "" {
		oid, err := primitive.ObjectIDFromHex(option.ID)
		if err != nil {
			return nil, err
		}
		query["_id"] = oid
	}
	if option.Address != "" {
		query["ip"] = option.Address
	}
	if option.Token != "" {
		query["agent.token"] = option.Token
	}
	if len(option.Labels) > 0 {
		query["label"] = bson.M{"$in": option.Labels}
	}
	if option.Status != "" {
		query["status"] = option.Status
	}

	err := c.FindOne(context.TODO(), query).Decode(privateKey)
	return privateKey, err
}

func (c *PrivateKeyColl) List(args *PrivateKeyArgs) ([]*models.PrivateKey, error) {
	query := bson.M{}
	if args.SystemOnly {
		query = systemHostFilter(args.ProjectName)
	} else if args.ProjectName != "" {
		query["project_name"] = args.ProjectName
	}
	if args.Name != "" {
		query["name"] = args.Name
	}
	return c.list(query, options.Find())
}

func systemHostFilter(projectName string) bson.M {
	query := bson.M{"project_name": bson.M{"$exists": false}}
	if projectName != "" {
		query["$or"] = bson.A{
			bson.M{"projects": nil},
			bson.M{"projects": bson.M{"$in": bson.A{projectName, setting.AllProjects}}},
		}
	}
	return query
}

func availableHostFilter(projectName string) bson.M {
	system := systemHostFilter(projectName)
	if projectName == "" {
		return system
	}
	return bson.M{"$or": bson.A{bson.M{"project_name": projectName}, system}}
}

func (c *PrivateKeyColl) ListHostSummaries(projectName string) ([]*models.PrivateKey, error) {
	projection := bson.M{
		"_id": 1, "name": 1, "ip": 1, "label": 1, "status": 1,
		"schedule_workflow": 1, "project_name": 1, "projects": 1,
	}
	return c.list(availableHostFilter(projectName), options.Find().SetProjection(projection))
}

func (c *PrivateKeyColl) list(query bson.M, opt *options.FindOptions) ([]*models.PrivateKey, error) {
	resp := make([]*models.PrivateKey, 0)
	ctx := context.Background()

	cursor, err := c.Collection.Find(ctx, query, opt)
	if err != nil {
		return nil, err
	}

	err = cursor.All(ctx, &resp)
	if err != nil {
		return nil, err
	}

	return resp, err
}

func (c *PrivateKeyColl) Create(args *models.PrivateKey) error {
	if args == nil {
		return errors.New("nil PrivateKey info")
	}

	args.CreateTime = time.Now().Unix()
	args.UpdateTime = time.Now().Unix()

	result, err := c.InsertOne(context.TODO(), args)
	if err != nil {
		return err
	}
	insertedID, ok := result.InsertedID.(primitive.ObjectID)
	if !ok {
		return errors.New("Failed to convert inserted ID to ObjectID")
	}

	args.ID = insertedID
	return nil
}

func (c *PrivateKeyColl) Update(id string, args *models.PrivateKey) error {
	if args == nil {
		return errors.New("nil PrivateKey info")
	}

	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return err
	}

	query := bson.M{"_id": oid}
	change := bson.M{}
	if args.UpdateStatus {
		change = bson.M{"$set": bson.M{
			"status": args.Status,
			"error":  args.Error,
		}}
	} else {
		data, err := bson.Marshal(args)
		if err != nil {
			return err
		}
		fields := bson.M{}
		if err := bson.Unmarshal(data, &fields); err != nil {
			return err
		}
		delete(fields, "_id")
		// Agent runtime and upgrade state are owned by registration/heartbeat.
		agent, ok := fields["agent"].(bson.M)
		delete(fields, "agent")
		if ok {
			for key, value := range agent {
				switch key {
				case "disconnected", "upgrade", "upgrade_supported", "upgrade_error", "last_heartbeat_time", "agent_version", "zadig_version", "need_update":
					continue
				}
				fields["agent."+key] = value
			}
		}
		change = bson.M{"$set": fields}
	}

	_, err = c.UpdateOne(context.TODO(), query, change)
	return err
}

// Agent updates must leave project scopes untouched, including missing and explicitly empty scopes.
func (c *PrivateKeyColl) UpdateAgentFields(id primitive.ObjectID, fields bson.M) error {
	_, err := c.UpdateOne(context.TODO(), bson.M{"_id": id}, bson.M{"$set": fields})
	return err
}

func (c *PrivateKeyColl) Delete(id string) error {
	oid, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		return err
	}

	query := bson.M{"_id": oid}

	_, err = c.DeleteOne(context.TODO(), query)
	return err
}

func (c *PrivateKeyColl) BulkDelete(projectName string) error {
	query := bson.M{}
	query["project_name"] = projectName

	_, err := c.DeleteMany(context.TODO(), query)
	return err
}

func (c *PrivateKeyColl) DeleteAll() error {
	_, err := c.DeleteMany(context.TODO(), bson.M{})
	return err
}

type ListHostIPArgs struct {
	IDs         []string `json:"ids"`
	Labels      []string `json:"labels"`
	ProjectName string   `json:"project_name"`
}

func (c *PrivateKeyColl) ListHostIPByArgs(args *ListHostIPArgs) ([]*models.PrivateKey, error) {
	query := bson.M{}
	if len(args.IDs) == 0 && len(args.Labels) == 0 {
		return []*models.PrivateKey{}, nil
	}
	if args.ProjectName != "" {
		query = availableHostFilter(args.ProjectName)
	}

	if len(args.IDs) > 0 {
		var oids []primitive.ObjectID
		for _, id := range args.IDs {
			oid, err := primitive.ObjectIDFromHex(id)
			if err != nil {
				return nil, err
			}
			oids = append(oids, oid)
		}
		query["_id"] = bson.M{"$in": oids}
	} else if len(args.Labels) > 0 {
		query["label"] = bson.M{"$in": args.Labels}
	}

	selector := bson.D{
		{"_id", 1},
		{"ip", 1},
		{"port", 1},
		{"name", 1},
		{"user_name", 1},
		{"private_key", 1},
	}
	return c.list(query, options.Find().SetProjection(selector))
}

// DistinctLabels returns distinct label
func (c *PrivateKeyColl) DistinctLabels() ([]string, error) {
	var resp []string
	query := bson.M{}
	ctx := context.Background()
	labels, err := c.Collection.Distinct(ctx, "label", query)

	for _, labelInter := range labels {
		if label, ok := labelInter.(string); ok {
			if label == "" {
				continue
			}
			resp = append(resp, label)
		}
	}

	return resp, err
}
