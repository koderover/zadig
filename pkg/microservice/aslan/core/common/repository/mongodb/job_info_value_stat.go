package mongodb

import (
	"context"
	"errors"
	"maps"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
)

type MonthlyJobStat struct {
	Date    string `bson:"_id"`
	Total   int    `bson:"total"`
	Success int    `bson:"success"`
	Failed  int    `bson:"failed"`
	Timeout int    `bson:"timeout"`
}

type MonthlyJobStatOption struct {
	Types, Projects      []string
	StartTime, EndTime   int64 // 总数的范围。未传完整范围时统计全部历史。
	TrendStart, TrendEnd int64 // 趋势的范围。未传开始时间时从最早的 Job 开始。
}

// GetMonthlyJobStats 按服务端时区的自然月聚合 Job。趋势范围外的计数归入 Date 为空的一组，只计入总数。
func (c *JobInfoColl) GetMonthlyJobStats(ctx context.Context, opt MonthlyJobStatOption) ([]MonthlyJobStat, error) {
	query := bson.M{"type": bson.M{"$in": opt.Types}}
	if len(opt.Projects) > 0 {
		query["product_name"] = bson.M{"$in": opt.Projects}
	}
	if opt.StartTime > 0 && opt.EndTime > 0 {
		query["start_time"] = bson.M{"$gte": opt.StartTime, "$lt": opt.EndTime}
	}
	if opt.TrendStart <= 0 && opt.TrendEnd > 0 {
		firstQuery := maps.Clone(query)
		firstQuery["start_time"] = bson.M{"$gt": int64(0), "$lt": opt.TrendEnd}
		var first struct {
			StartTime int64 `bson:"start_time"`
		}
		err := c.FindOne(ctx, firstQuery, options.FindOne().SetSort(bson.D{{Key: "start_time", Value: 1}}).
			SetProjection(bson.M{"_id": 0, "start_time": 1})).Decode(&first)
		if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
			return nil, err
		}
		opt.TrendStart = first.StartTime
	}

	statusCount := func(status config.Status) bson.M {
		return bson.M{"$sum": bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{"$status", status}}, 1, 0}}}
	}
	return aggregateStats[MonthlyJobStat](ctx, c.Collection, []bson.M{
		{"$match": query},
		{"$group": bson.M{
			"_id": monthGroupExpression("$start_time", opt.TrendStart, opt.TrendEnd), "total": bson.M{"$sum": 1},
			"success": statusCount(config.StatusPassed), "failed": statusCount(config.StatusFailed), "timeout": statusCount(config.StatusTimeout),
		}},
		{"$sort": bson.M{"_id": 1}},
	})
}

// monthGroupExpression 用本地日历生成边界，以兼容 MongoDB 3.4 和 DocumentDB。
// 按中点构造 $cond，避免查询多年数据时线性增加表达式的嵌套深度。
func monthGroupExpression(field string, start, end int64) interface{} {
	if start <= 0 || start >= end {
		return ""
	}
	type boundary struct {
		start int64
		date  string
	}
	localStart := time.Unix(start, 0)
	month := time.Date(localStart.Year(), localStart.Month(), 1, 0, 0, 0, 0, localStart.Location())
	boundaries := []boundary{{}, {start: start, date: month.Format("2006-01-02")}}
	for month = month.AddDate(0, 1, 0); month.Unix() < end; month = month.AddDate(0, 1, 0) {
		boundaries = append(boundaries, boundary{start: month.Unix(), date: month.Format("2006-01-02")})
	}
	boundaries = append(boundaries, boundary{start: end})
	var group func([]boundary) interface{}
	group = func(months []boundary) interface{} {
		if len(months) == 1 {
			return months[0].date
		}
		mid := len(months) / 2
		return bson.M{"$cond": bson.A{
			bson.M{"$lt": bson.A{field, months[mid].start}},
			group(months[:mid]), group(months[mid:]),
		}}
	}
	return group(boundaries)
}

type JobStatFilter struct {
	Types      []string
	Production *bool // nil 时不按是否为生产环境过滤。
	PassedOnly bool
}

type JobTypeStat struct {
	Key struct {
		Type       string `bson:"type"`
		Production bool   `bson:"production"`
	} `bson:"_id"`
	Count         int64 `bson:"count"`
	Success       int64 `bson:"success"`
	TotalDuration int64 `bson:"total_duration"`
}

// GetJobTypeStats 统计各类非跳过的 Job。需要耗时时，同时统计成功次数和成功任务的总耗时（秒）。
func (c *JobInfoColl) GetJobTypeStats(ctx context.Context, start, end int64, filters []JobStatFilter, includeDuration bool) ([]JobTypeStat, error) {
	conditions := make([]bson.M, 0, len(filters))
	for _, filter := range filters {
		condition := bson.M{"type": bson.M{"$in": filter.Types}}
		if filter.Production != nil {
			condition["production"] = *filter.Production
		}
		if filter.PassedOnly {
			condition["status"] = config.StatusPassed
		}
		conditions = append(conditions, condition)
	}
	group := bson.M{
		"_id":   bson.M{"type": "$type", "production": "$production"},
		"count": bson.M{"$sum": 1},
	}
	if includeDuration {
		passed := bson.M{"$eq": bson.A{"$status", config.StatusPassed}}
		group["success"] = bson.M{"$sum": bson.M{"$cond": bson.A{passed, 1, 0}}}
		group["total_duration"] = bson.M{"$sum": bson.M{"$cond": bson.A{passed, "$duration", 0}}}
	}
	return aggregateStats[JobTypeStat](ctx, c.Collection, []bson.M{
		{"$match": bson.M{"start_time": bson.M{"$gte": start, "$lt": end}, "status": bson.M{"$ne": config.StatusSkipped}, "$or": conditions}},
		{"$group": group},
	})
}

func aggregateStats[T any](ctx context.Context, c *mongo.Collection, pipeline []bson.M) ([]T, error) {
	cursor, err := c.Aggregate(ctx, pipeline)
	if err != nil {
		return nil, err
	}
	var stats []T
	if err := cursor.All(ctx, &stats); err != nil {
		return nil, err
	}
	return stats, nil
}
