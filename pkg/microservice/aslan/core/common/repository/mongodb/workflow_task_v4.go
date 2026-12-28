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
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	mongotool "github.com/koderover/zadig/v2/pkg/tool/mongo"
)

type ListWorkflowTaskV4Option struct {
	WorkflowName    string
	ProjectName     string
	ProjectNames    []string
	WorkflowNames   []string
	Type            config.CustomWorkflowTaskType
	CreateTime      int64
	BeforeCreatTime bool
	Limit           int
	Skip            int
	IsSort          bool
	ExcludeDebug    bool
	Projection      bson.M
	BatchSize       int32

	LarkProjectKey      string
	LarkWorkItemTypeKey string
	LarkWorkItemID      string
}

type WorkflowNameAndID struct {
	WorkflowName string `bson:"workflow_name"`
	TaskID       int64  `bson:"task_id"`
}

type ListWorkflowTaskV4ByNameAndIDsOption struct {
	WorkflowNameAndIDs []WorkflowNameAndID
}

type WorkflowTaskv4Coll struct {
	*mongo.Collection

	coll string
}

func NewworkflowTaskv4Coll() *WorkflowTaskv4Coll {
	name := models.WorkflowTask{}.TableName()
	return &WorkflowTaskv4Coll{Collection: mongotool.Database(config.MongoDatabase()).Collection(name), coll: name}
}

func (c *WorkflowTaskv4Coll) GetCollectionName() string {
	return c.coll
}

func (c *WorkflowTaskv4Coll) EnsureIndex(ctx context.Context) error {
	mod := []mongo.IndexModel{
		{
			Keys: bson.D{
				bson.E{Key: "task_id", Value: 1},
				bson.E{Key: "workflow_name", Value: 1},
				bson.E{Key: "is_deleted", Value: 1},
				bson.E{Key: "status", Value: 1},
			},
			Options: options.Index().SetUnique(false),
		},
		{
			Keys:    bson.M{"create_time": 1},
			Options: options.Index().SetUnique(false),
		},
		{
			Keys: bson.D{
				bson.E{Key: "workflow_name", Value: 1},
				bson.E{Key: "is_archived", Value: 1},
				bson.E{Key: "is_deleted", Value: 1},
				bson.E{Key: "create_time", Value: 1},
				bson.E{Key: "project_name", Value: 1},
			},
			Options: options.Index().SetUnique(false),
		},
		{
			Keys: bson.D{
				bson.E{Key: "workflow_name", Value: 1},
				bson.E{Key: "task_id", Value: 1},
				bson.E{Key: "lark_workitem_type_key", Value: 1},
				bson.E{Key: "lark_workitem_id", Value: 1},
				bson.E{Key: "is_deleted", Value: 1},
			},
			Options: options.Index().SetUnique(false).SetName("lark_workitem_task_index"),
		},
	}

	if _, err := c.Indexes().CreateMany(ctx, mod, mongotool.CreateIndexOptions(ctx)); err != nil {
		return err
	}

	for _, name := range []string{
		"workflow_name_1_is_archived_1_is_deleted_1",
		"workflow_name_1_is_archived_1_is_deleted_1_create_time_1",
	} {
		if _, err := c.Indexes().DropOne(ctx, name); err != nil && !isIndexNotFound(err) {
			log.Warnf("failed to drop workflow_task index %s: %v", name, err)
		}
	}
	return nil
}

func isIndexNotFound(err error) bool {
	var cmdErr mongo.CommandError
	return errors.As(err, &cmdErr) && cmdErr.Code == 27
}

func (c *WorkflowTaskv4Coll) Create(obj *models.WorkflowTask) (string, error) {
	if obj == nil {
		return "", fmt.Errorf("nil object")
	}

	res, err := c.InsertOne(context.TODO(), obj)
	if err != nil {
		return "", err
	}
	ID, ok := res.InsertedID.(primitive.ObjectID)
	if !ok {
		return "", errors.New("failed to get object id from create")
	}
	return ID.Hex(), err
}

func (c *WorkflowTaskv4Coll) List(opt *ListWorkflowTaskV4Option) ([]*models.WorkflowTask, int64, error) {
	resp := make([]*models.WorkflowTask, 0)
	query := bson.M{}
	if opt.WorkflowName != "" {
		query["workflow_name"] = opt.WorkflowName
	}
	if opt.WorkflowNames != nil {
		query["workflow_name"] = bson.M{"$in": opt.WorkflowNames}
	}
	if opt.ProjectName != "" {
		query["project_name"] = opt.ProjectName
	}
	if len(opt.ProjectNames) > 0 {
		query["project_name"] = bson.M{"$in": opt.ProjectNames}
	}
	if opt.Type != "" {
		query["type"] = opt.Type
	}
	if opt.LarkProjectKey != "" {
		query["lark_project_key"] = opt.LarkProjectKey
	}
	if opt.LarkWorkItemTypeKey != "" {
		query["lark_workitem_type_key"] = opt.LarkWorkItemTypeKey
	}
	if opt.LarkWorkItemID != "" {
		query["lark_workitem_id"] = opt.LarkWorkItemID
	}

	query["is_archived"] = false
	query["is_deleted"] = false
	if opt.CreateTime > 0 {
		comparison := "$gte"
		if opt.BeforeCreatTime {
			comparison = "$lte"
		}
		query["create_time"] = bson.M{comparison: opt.CreateTime}
	}
	count, err := c.CountDocuments(context.TODO(), query)
	if err != nil {
		return nil, 0, err
	}

	findOption := options.Find()
	if opt.Limit > 0 {
		findOption.SetSort(bson.D{{"create_time", -1}})
		findOption.SetSkip(int64(opt.Skip))
		findOption.SetLimit(int64(opt.Limit))
	}
	if len(opt.Projection) > 0 {
		findOption.SetProjection(opt.Projection)
	}
	if opt.BatchSize > 0 {
		findOption.SetBatchSize(opt.BatchSize)
	}

	cursor, err := c.Collection.Find(context.TODO(), query, findOption)
	if err != nil {
		return nil, 0, err
	}
	defer cursor.Close(context.TODO())
	err = cursor.All(context.TODO(), &resp)
	if err != nil {
		return nil, 0, err
	}
	return resp, count, nil
}

type ScanningTaskStats struct {
	WorkflowName string `bson:"_id"`
	TimesRun     int64  `bson:"times_run"`
	TotalRuntime int64  `bson:"total_runtime"`
}

// singleArrayElement returns null unless the array contains exactly one element.
func singleArrayElement(array string) bson.M {
	size := bson.M{"$size": bson.M{"$ifNull": bson.A{array, bson.A{}}}}
	return bson.M{"$cond": bson.A{
		bson.M{"$eq": bson.A{size, 1}},
		bson.M{"$arrayElemAt": bson.A{array, 0}},
		nil,
	}}
}

func scanningTaskRuntime() bson.M {
	// Match ListScanningTask: only a sole job with a non-empty status overrides the task.
	jobStatus := bson.M{"$ifNull": bson.A{"$job.status", ""}}
	status := bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{jobStatus, ""}}, "$status", "$job.status"}}
	finished := bson.A{config.StatusPassed, config.StatusCancelled, config.StatusFailed}
	return bson.M{"$cond": bson.A{bson.M{"$in": bson.A{status, finished}}, "$duration", 0}}
}

func (c *WorkflowTaskv4Coll) GetScanningTaskStatistics(projectName string, workflowNames []string) ([]ScanningTaskStats, error) {
	if len(workflowNames) == 0 {
		return nil, nil
	}
	match := bson.M{
		"workflow_name": bson.M{"$in": workflowNames},
		"is_archived":   false,
		"is_deleted":    false,
	}
	if projectName != "" {
		match["project_name"] = projectName
	}

	duration := bson.M{"$subtract": bson.A{
		bson.M{"$ifNull": bson.A{"$end_time", 0}},
		bson.M{"$ifNull": bson.A{"$start_time", 0}},
	}}
	// Select each array element before accessing its fields for DocumentDB compatibility.
	pipeline := mongo.Pipeline{
		{{"$match", match}},
		{{"$project", bson.M{
			"workflow_name": 1, "status": 1,
			"duration": duration,
			"stage":    singleArrayElement("$stages"),
		}}},
		{{"$project", bson.M{
			"workflow_name": 1, "status": 1, "duration": 1,
			"job": singleArrayElement("$stage.jobs"),
		}}},
		{{"$group", bson.M{
			"_id":           "$workflow_name",
			"times_run":     bson.M{"$sum": 1},
			"total_runtime": bson.M{"$sum": scanningTaskRuntime()},
		}}},
	}
	ctx := context.Background()
	cursor, err := c.Aggregate(ctx, pipeline)
	if err != nil {
		return nil, err
	}
	var stats []ScanningTaskStats
	if err := cursor.All(ctx, &stats); err != nil {
		return nil, err
	}
	return stats, nil
}

func (c *WorkflowTaskv4Coll) ListByNameAndIDs(opt *ListWorkflowTaskV4ByNameAndIDsOption) ([]*models.WorkflowTask, error) {
	resp := make([]*models.WorkflowTask, 0)
	query := bson.M{}

	// 构建 $or 条件来查询多个 workflow_name 和 task_id 的组合
	orConditions := make([]bson.M, 0, len(opt.WorkflowNameAndIDs))
	for _, workflowNameAndID := range opt.WorkflowNameAndIDs {
		orConditions = append(orConditions, bson.M{
			"workflow_name": workflowNameAndID.WorkflowName,
			"task_id":       workflowNameAndID.TaskID,
		})
	}

	if len(orConditions) > 0 {
		query["$or"] = orConditions
	}

	query["is_archived"] = false
	query["is_deleted"] = false
	findOption := options.Find()

	cursor, err := c.Collection.Find(context.TODO(), query, findOption)
	if err != nil {
		return nil, err
	}
	err = cursor.All(context.TODO(), &resp)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *WorkflowTaskv4Coll) GetLatest(workflowName string) (*models.WorkflowTask, error) {
	resp := new(models.WorkflowTask)
	query := bson.M{}
	query["workflow_name"] = workflowName

	findOption := options.FindOne()
	findOption.SetSort(bson.D{{"create_time", -1}})

	err := c.FindOne(context.TODO(), query, findOption).Decode(resp)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *WorkflowTaskv4Coll) FindTodoTasksByWorkflowName(workflowName string) ([]*models.WorkflowTask, error) {
	ret := make([]*models.WorkflowTask, 0)
	query := bson.M{"status": bson.M{"$in": []string{"waiting", "queued", "created", "running", "blocked"}}}
	query["workflow_name"] = workflowName
	query["is_deleted"] = false
	query["is_archived"] = false

	opt := options.Find()
	opt.SetSort(bson.D{{"create_time", 1}})

	cursor, err := c.Collection.Find(context.TODO(), query, opt)
	if err != nil {
		return nil, err
	}
	err = cursor.All(context.TODO(), &ret)

	return ret, err
}

func (c *WorkflowTaskv4Coll) InCompletedTasks() ([]*models.WorkflowTask, error) {
	ret := make([]*models.WorkflowTask, 0)
	query := bson.M{"status": bson.M{"$in": config.InCompletedStatus()}}
	query["is_deleted"] = false

	opt := options.Find()
	opt.SetSort(bson.D{{"create_time", 1}})

	cursor, err := c.Collection.Find(context.TODO(), query, opt)
	if err != nil {
		return nil, err
	}
	err = cursor.All(context.TODO(), &ret)
	if err != nil {
		return nil, err
	}
	return ret, nil
}

func (c *WorkflowTaskv4Coll) Find(workflowName string, taskID int64) (*models.WorkflowTask, error) {
	resp := new(models.WorkflowTask)
	query := bson.M{"workflow_name": workflowName, "task_id": taskID}

	err := c.FindOne(context.TODO(), query).Decode(&resp)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *WorkflowTaskv4Coll) FindPreviousTask(workflowName, username string) (*models.WorkflowTask, error) {
	resp := new(models.WorkflowTask)
	query := bson.M{"workflow_name": workflowName, "task_creator": username}

	opt := options.FindOne()
	opt.SetSort(bson.D{{"create_time", -1}})

	err := c.FindOne(context.TODO(), query, opt).Decode(&resp)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *WorkflowTaskv4Coll) GetByID(idstring string) (*models.WorkflowTask, error) {
	resp := new(models.WorkflowTask)
	id, err := primitive.ObjectIDFromHex(idstring)
	if err != nil {
		return nil, err
	}
	query := bson.M{"_id": id}

	err = c.FindOne(context.TODO(), query).Decode(&resp)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *WorkflowTaskv4Coll) Update(idString string, obj *models.WorkflowTask) error {
	if obj == nil {
		return fmt.Errorf("nil object")
	}
	id, err := primitive.ObjectIDFromHex(idString)
	if err != nil {
		return fmt.Errorf("invalid id")
	}
	filter := bson.M{"_id": id}
	update := bson.M{"$set": obj}

	_, err = c.UpdateOne(context.TODO(), filter, update)
	return err
}

func (c *WorkflowTaskv4Coll) DeleteByWorkflowName(workflowName string) error {
	query := bson.M{"workflow_name": workflowName}
	change := bson.M{"$set": bson.M{
		"is_deleted":  true,
		"is_archived": true,
	}}

	_, err := c.UpdateMany(context.TODO(), query, change)
	return err
}

func (c *WorkflowTaskv4Coll) ArchiveHistoryWorkflowTask(workflowName string, taskID int64, remain, remainDays int) error {
	if remain == 0 && remainDays == 0 {
		return nil
	}
	query := bson.M{"workflow_name": workflowName, "is_deleted": false, "is_archived": false}
	if remain > 0 {
		query["task_id"] = bson.M{"$lt": taskID - int64(remain) + 1}
	}
	if remainDays > 0 {
		query["create_time"] = bson.M{"$lt": time.Now().AddDate(0, 0, -remainDays).Unix()}
	}
	change := bson.M{"$set": bson.M{
		"is_archived": true,
	}}
	_, err := c.UpdateMany(context.TODO(), query, change)

	return err
}

func (c *WorkflowTaskv4Coll) ListByCursor(opt *ListWorkflowTaskV4Option) (*mongo.Cursor, error) {
	query := bson.M{}
	if opt.WorkflowName != "" {
		query["workflow_name"] = opt.WorkflowName
	}
	if opt.WorkflowNames != nil {
		query["workflow_name"] = bson.M{"$in": opt.WorkflowNames}
	}
	if opt.ProjectName != "" {
		query["project_name"] = opt.ProjectName
	}
	if len(opt.ProjectNames) > 0 {
		query["project_name"] = bson.M{"$in": opt.ProjectNames}
	}
	query["is_archived"] = false
	query["is_deleted"] = false
	if opt.ExcludeDebug {
		query["is_debug"] = bson.M{"$ne": true}
	}
	if opt.CreateTime > 0 {
		comparison := "$gte"
		if opt.BeforeCreatTime {
			comparison = "$lte"
		}
		query["create_time"] = bson.M{comparison: opt.CreateTime}
	}

	opts := options.Find()
	if opt.IsSort {
		opts.SetSort(bson.D{{"create_time", -1}})
	}
	if len(opt.Projection) > 0 {
		opts.SetProjection(opt.Projection)
	}
	if opt.BatchSize > 0 {
		opts.SetBatchSize(opt.BatchSize)
	}

	return c.Collection.Find(context.TODO(), query, opts)
}

func (c *WorkflowTaskv4Coll) ListCreator(projectName, name string) ([]string, error) {
	creators := make([]string, 0)
	query := bson.M{"project_name": projectName, "workflow_name": name}
	names, err := c.Collection.Distinct(context.TODO(), "task_creator", query)
	if err != nil {
		return nil, err
	}

	for _, name := range names {
		if v, ok := name.(string); ok {
			if v == "" {
				continue
			}
			creators = append(creators, v)
		}
	}
	return creators, err
}

type WorkFlowTaskFilter struct {
	WorkflowName string   `json:"workflow_name"`
	ProjectName  string   `json:"project_name"`
	JobName      string   `json:"job_name"`
	StartTime    int64    `json:"start_time"`
	EndTime      int64    `json:"end_time"`
	Creator      []string `json:"creator"`
	Service      []string `json:"service"`
	Env          []string `json:"env"`
	Status       []string `json:"status"`
}

func (c *WorkflowTaskv4Coll) ListByFilter(filter *WorkFlowTaskFilter, pageNum, pageSize int64) ([]*models.WorkflowTask, int64, error) {
	tasks := make([]*models.WorkflowTask, 0)
	query := bson.M{}
	if filter.StartTime > 0 {
		query["create_time"] = bson.M{"$gte": filter.StartTime}
		query["create_time"] = bson.M{"$lte": filter.EndTime}
	}
	query["project_name"] = filter.ProjectName
	query["workflow_name"] = filter.WorkflowName
	query["is_archived"] = false
	query["is_deleted"] = false

	if len(filter.Creator) > 0 {
		query["task_creator"] = bson.M{"$in": filter.Creator}
	}
	if len(filter.Status) > 0 {
		query["status"] = bson.M{"$in": filter.Status}
	}

	if len(filter.Service) > 0 {
		query["workflow_args.stages.jobs"] = bson.M{
			"$elemMatch": bson.M{
				"name":    filter.JobName,
				"skipped": false,
				"service_modules": bson.M{
					"$elemMatch": bson.M{
						"service_module": bson.M{"$in": filter.Service},
					},
				},
			},
		}
	}
	if len(filter.Env) > 0 {
		query["workflow_args.stages.jobs"] = bson.M{
			"$elemMatch": bson.M{
				"name":     filter.JobName,
				"skipped":  false,
				"spec.env": bson.M{"$in": filter.Env},
			},
		}
	}

	opt := options.Find()
	if pageNum > 0 {
		opt.SetSort(bson.D{{"create_time", -1}})
		opt.SetSkip((pageNum - 1) * pageSize).
			SetLimit(pageSize)
	}

	count, err := c.CountDocuments(context.TODO(), query)
	if err != nil {
		return nil, 0, err
	}

	cursor, err := c.Collection.Find(context.TODO(), query, opt)
	if err != nil {
		return nil, 0, err
	}
	err = cursor.All(context.TODO(), &tasks)
	if err != nil {
		return nil, 0, err
	}
	return tasks, count, nil
}

type ReleaseWorkflowTask struct {
	WorkflowNameAndID `bson:",inline"`
	CreateTime        int64 `bson:"create_time"`
}

// ListReleaseTasks 只查成功且未关联发布计划的执行。已归档、已删除的历史执行仍参与统计。
func (c *WorkflowTaskv4Coll) ListReleaseTasks(ctx context.Context, ids map[string][]int64) ([]ReleaseWorkflowTask, error) {
	// 按工作流分组，使用 workflow_name、task_id 上的索引。
	orConditions := make([]bson.M, 0, len(ids))
	for workflow, taskIDs := range ids {
		orConditions = append(orConditions, bson.M{"workflow_name": workflow, "task_id": bson.M{"$in": taskIDs}})
	}
	query := bson.M{"$or": orConditions, "status": config.StatusPassed, "release_plan": nil}
	opts := options.Find().SetProjection(bson.M{"_id": 0, "workflow_name": 1, "task_id": 1, "create_time": 1})
	cursor, err := c.Collection.Find(ctx, query, opts)
	if err != nil {
		return nil, err
	}
	var tasks []ReleaseWorkflowTask
	if err := cursor.All(ctx, &tasks); err != nil {
		return nil, err
	}
	return tasks, nil
}
