package service

import (
	"context"
	"fmt"
	"math"
	"time"

	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/tool/log"
)

type ValueReleaseOverview struct {
	// Total 是发布次数，口径与价值测算中的发布次数一致。
	Total int64 `json:"total"`
	// AverageDuration 是统计期间内执行成功的生产部署任务的平均耗时，单位秒；没有任务时为 0。
	AverageDuration int64                `json:"average_duration"`
	Monthly         []*ValueReleaseMonth `json:"monthly"`
}

type ValueReleaseMonth struct {
	Month string `json:"month"`
	Count int64  `json:"count"`
}

// GetValueReleaseOverview 统计某一年的生产环境发布，供发布概况卡片使用。
func GetValueReleaseOverview(ctx context.Context, year int) (*ValueReleaseOverview, error) {
	period, err := newValuePeriod(year, time.Now())
	if err != nil {
		return nil, err
	}

	resp, err := collectValueReleaseStats(ctx, period)
	if err != nil {
		log.Errorf("统计 %d 年发布概况失败: %v", year, err)
		return nil, e.NewWithDesc(e.ErrInternalError, "发布概况统计失败，请稍后重试")
	}
	production := true
	jobs, err := commonrepo.NewJobInfoColl().GetJobTypeStats(ctx, period.Start.Unix(), period.End.Unix(), []commonrepo.JobStatFilter{
		{Types: valueDeployJobTypes, Production: &production, PassedOnly: true},
	}, true)
	if err != nil {
		log.Errorf("统计 %d 年生产部署耗时失败: %v", year, err)
		return nil, e.NewWithDesc(e.ErrInternalError, "发布概况统计失败，请稍后重试")
	}
	var stat valueJobStat
	for _, job := range jobs {
		stat.success += job.Success
		stat.duration += job.TotalDuration
	}
	resp.AverageDuration = int64(math.Round(stat.averageDuration(1, 0)))
	return resp, nil
}

// releaseQueryBatchSize 限制一次读取的发布候选数及查询条件的大小。
const releaseQueryBatchSize = 1000

// collectValueReleaseStats 同时统计发布总数和月趋势。工作流按首次生产部署归属月份，
// 发布计划按成功时间归属月份，计划触发的工作流由计划统一计数。
// 发布候选按工作流执行去重后分批处理，保留跨年去重所需的创建时间。
func collectValueReleaseStats(ctx context.Context, period *ValuePeriod) (*ValueReleaseOverview, error) {
	start, end := period.Start.Unix(), period.End.Unix()
	resp := &ValueReleaseOverview{Monthly: make([]*ValueReleaseMonth, 0, 12)}
	monthIndex := make(map[string]*ValueReleaseMonth, 12)
	lastDay := period.End.Add(-time.Second)
	for month := period.Start; !month.After(lastDay); month = month.AddDate(0, 1, 0) {
		item := &ValueReleaseMonth{Month: month.Format("2006-01")}
		resp.Monthly = append(resp.Monthly, item)
		monthIndex[item.Month+"-01"] = item
	}

	candidates, err := commonrepo.NewJobInfoColl().ListProductionDeployTasksByCursor(ctx, start, end, valueDeployJobTypes, releaseQueryBatchSize)
	if err != nil {
		return nil, fmt.Errorf("统计生产部署任务失败: %w", err)
	}
	defer candidates.Close(ctx)
	workflowColl := commonrepo.NewworkflowTaskv4Coll()
	for {
		ids := make(map[string][]int64)
		deployTimes := make(map[commonrepo.WorkflowNameAndID]int64)
		for len(deployTimes) < releaseQueryBatchSize && candidates.Next(ctx) {
			var candidate commonrepo.ProductionDeployTask
			if err := candidates.Decode(&candidate); err != nil {
				return nil, fmt.Errorf("读取生产部署任务失败: %w", err)
			}
			ids[candidate.WorkflowName] = append(ids[candidate.WorkflowName], candidate.TaskID)
			deployTimes[candidate.WorkflowNameAndID] = candidate.DeployTime
		}
		if err := candidates.Err(); err != nil {
			return nil, fmt.Errorf("读取生产部署任务失败: %w", err)
		}
		if len(deployTimes) == 0 {
			break
		}

		tasks, err := workflowColl.ListReleaseTasks(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("查询工作流执行记录失败: %w", err)
		}
		deployedBefore, err := productionDeployedBefore(ctx, tasks, start)
		if err != nil {
			return nil, err
		}
		for _, task := range tasks {
			if _, ok := deployedBefore[task.WorkflowNameAndID]; ok {
				continue
			}
			deployedAt := time.Unix(deployTimes[task.WorkflowNameAndID], 0).In(period.Start.Location())
			monthIndex[deployedAt.Format("2006-01")+"-01"].Count++
		}
	}

	plans, err := commonrepo.NewReleasePlanColl().SucceededMonthlyCounts(ctx, start, end)
	if err != nil {
		return nil, fmt.Errorf("统计发布计划失败: %w", err)
	}
	for _, plan := range plans {
		monthIndex[plan.Month].Count += plan.Count
	}
	for _, month := range resp.Monthly {
		resp.Total += month.Count
	}
	return resp, nil
}

// productionDeployedBefore 返回在 before 之前已有生产部署的工作流执行，这些执行的发布时间早于统计期间，不计入。
// tasks 是创建时间早于 before 的执行，通常只有跨年执行的少数几条。
// 按创建时间而不是开始时间筛选：重试会把开始时间重置为重试的时间，例如 12 月 31 日部署服务 A 成功、
// 部署服务 B 失败，1 月 1 日重试成功，开始时间变成 1 月 1 日，创建时间仍是 12 月 31 日。
func productionDeployedBefore(ctx context.Context, tasks []commonrepo.ReleaseWorkflowTask, before int64) (map[commonrepo.WorkflowNameAndID]struct{}, error) {
	// 执行创建之前不可能有部署，回查范围从这些执行中最早的创建时间开始。
	earliest := before
	var keys []commonrepo.WorkflowNameAndID
	for _, task := range tasks {
		if task.CreateTime <= 0 || task.CreateTime >= before {
			continue
		}
		earliest = min(earliest, task.CreateTime)
		keys = append(keys, task.WorkflowNameAndID)
	}
	if len(keys) == 0 {
		return nil, nil
	}

	deployed, err := commonrepo.NewJobInfoColl().ListProductionDeployedBefore(ctx, keys, earliest, before, valueDeployJobTypes)
	if err != nil {
		return nil, fmt.Errorf("查询更早的生产部署任务失败: %w", err)
	}
	resp := make(map[commonrepo.WorkflowNameAndID]struct{}, len(deployed))
	for _, key := range deployed {
		resp[key] = struct{}{}
	}
	return resp, nil
}
