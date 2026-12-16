/*
Copyright 2026 The KodeRover Authors.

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

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/repository/models"
	mongotool "github.com/koderover/zadig/v2/pkg/tool/mongo"
)

type ValueDashboardConfigColl struct {
	*mongo.Collection

	coll string
}

func NewValueDashboardConfigColl() *ValueDashboardConfigColl {
	name := models.ValueDashboardConfig{}.TableName()
	return &ValueDashboardConfigColl{Collection: mongotool.Database(config.MongoDatabase()).Collection(name), coll: name}
}

func (c *ValueDashboardConfigColl) GetCollectionName() string {
	return c.coll
}

func (c *ValueDashboardConfigColl) EnsureIndex(ctx context.Context) error {
	mod := mongo.IndexModel{
		Keys:    bson.D{{Key: "year", Value: 1}},
		Options: options.Index().SetUnique(true),
	}
	_, err := c.Indexes().CreateOne(ctx, mod, mongotool.CreateIndexOptions(ctx))
	return err
}

// GetByYear 读取某一年保存的配置，没有保存过时返回 nil。
func (c *ValueDashboardConfigColl) GetByYear(ctx context.Context, year int) (*models.ValueDashboardConfig, error) {
	resp := new(models.ValueDashboardConfig)
	err := c.FindOne(ctx, bson.M{"year": year}).Decode(resp)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// Upsert 按年份整体覆盖保存配置。
func (c *ValueDashboardConfigColl) Upsert(ctx context.Context, args *models.ValueDashboardConfig) error {
	_, err := c.ReplaceOne(ctx, bson.M{"year": args.Year}, args, options.Replace().SetUpsert(true))
	return err
}
