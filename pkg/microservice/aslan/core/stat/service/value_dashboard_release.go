package service

import (
	"context"
	"fmt"
	"math"
	"time"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/tool/log"
)

// valueRelease 是一次生产环境发布：一次工作流执行或一个发布计划。
type valueRelease struct {
	// Time 是发布时间，决定发布属于哪一年、哪个月：工作流取第一次生产部署的开始时间，发布计划取执行成功的时间。
	Time int64
	// Duration 是执行耗时，单位秒：工作流取整次执行的耗时，发布计划取从开始执行到执行成功的耗时。
	Duration int64
}

type ValueReleaseOverview struct {
	// Total 是发布次数，口径与价值测算中的发布次数一致。
	Total int64 `json:"total"`
	// AverageDuration 是平均执行耗时，单位秒；没有发布时为 0。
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

	releases, err := listValueReleases(ctx, period)
	if err != nil {
		log.Errorf("统计 %d 年发布概况失败: %v", year, err)
		return nil, e.NewWithDesc(e.ErrInternalError, "发布概况统计失败，请稍后重试")
	}
	return summarizeValueReleases(period, releases), nil
}

// summarizeValueReleases 汇总发布次数、平均执行耗时和每月发布次数。
//   - 平均执行耗时只取耗时大于 0 的发布，缺少起止时间的记录不参与平均。
//   - 每月发布次数包含统计期间内的每个月，没有发布的月份为 0，按月份从早到晚排列；当年只到当前月份。
func summarizeValueReleases(period *ValuePeriod, releases []*valueRelease) *ValueReleaseOverview {
	monthly := make([]*ValueReleaseMonth, 0, 12)
	monthIndex := make(map[string]*ValueReleaseMonth, 12)
	lastDay := period.End.Add(-time.Second)
	for month := period.Start; !month.After(lastDay); month = month.AddDate(0, 1, 0) {
		item := &ValueReleaseMonth{Month: month.Format("2006-01")}
		monthly = append(monthly, item)
		monthIndex[item.Month] = item
	}

	var durationCount, totalDuration int64
	for _, release := range releases {
		if item, ok := monthIndex[time.Unix(release.Time, 0).In(period.Start.Location()).Format("2006-01")]; ok {
			item.Count++
		}
		if release.Duration > 0 {
			durationCount++
			totalDuration += release.Duration
		}
	}

	resp := &ValueReleaseOverview{Total: int64(len(releases)), Monthly: monthly}
	if durationCount > 0 {
		resp.AverageDuration = int64(math.Round(float64(totalDuration) / float64(durationCount)))
	}
	return resp
}

// 统计期间内的生产环境发布包括两部分：
//   - 包含生产环境部署任务（跳过的不算）且执行成功的工作流执行。由发布计划触发的执行会关联发布计划，这里扣除，避免和发布计划重复计算。
//   - 执行成功的发布计划。
//
// 一次工作流执行的生产部署可能跨年，例如 12 月 31 日部署服务 A、1 月 1 日部署服务 B。
// 发布时间统一取第一次生产部署的开始时间，只算在这一年，避免两年各算一次。

// releaseQueryBatchSize 是一次查询工作流执行记录时包含的执行数，避免单条查询条件过大。
const releaseQueryBatchSize = 1000

// batchReleaseTaskIDs 把候选执行按 releaseQueryBatchSize 条分批，每批内按工作流分组，便于用 task_id $in 查询。
func batchReleaseTaskIDs(tasks []*commonrepo.ProductionDeployTask) [][]commonrepo.WorkflowTaskIDs {
	batches := make([][]commonrepo.WorkflowTaskIDs, 0, len(tasks)/releaseQueryBatchSize+1)
	for i := 0; i < len(tasks); i += releaseQueryBatchSize {
		end := i + releaseQueryBatchSize
		if end > len(tasks) {
			end = len(tasks)
		}
		index := make(map[string]int)
		batch := make([]commonrepo.WorkflowTaskIDs, 0)
		for _, task := range tasks[i:end] {
			pos, ok := index[task.WorkflowName]
			if !ok {
				pos = len(batch)
				index[task.WorkflowName] = pos
				batch = append(batch, commonrepo.WorkflowTaskIDs{WorkflowName: task.WorkflowName})
			}
			batch[pos].TaskIDs = append(batch[pos].TaskIDs, task.TaskID)
		}
		batches = append(batches, batch)
	}
	return batches
}

// listValueReleases 列出统计期间内的生产环境发布，供发布概况使用。
func listValueReleases(ctx context.Context, period *ValuePeriod) ([]*valueRelease, error) {
	start, end := period.Start.Unix(), period.End.Unix()
	candidates, err := commonrepo.NewJobInfoColl().ListProductionDeployTasks(ctx, start, end, valueDeployJobTypes)
	if err != nil {
		return nil, fmt.Errorf("统计生产部署任务失败: %w", err)
	}

	tasks := make([]*commonmodels.WorkflowTask, 0)
	createdBefore := make([]*commonmodels.WorkflowTask, 0)
	for _, batch := range batchReleaseTaskIDs(candidates) {
		items, err := commonrepo.NewworkflowTaskv4Coll().ListReleaseTasks(ctx, batch, 0)
		if err != nil {
			return nil, fmt.Errorf("查询工作流执行记录失败: %w", err)
		}
		tasks = append(tasks, items...)
	}
	// 从已查询的执行中筛选创建时间早于统计期间的，判断条件与 countValueReleases 使用的数据库查询一致。
	for _, task := range tasks {
		if commonrepo.CreatedBefore(task, start) {
			createdBefore = append(createdBefore, task)
		}
	}
	deployedBefore, err := productionDeployedBefore(ctx, createdBefore, start)
	if err != nil {
		return nil, err
	}

	// 发布时间取统计期间内第一次生产部署的开始时间，只有列明细时需要。
	deployTime := make(map[commonrepo.WorkflowNameAndID]int64, len(candidates))
	for _, task := range candidates {
		deployTime[commonrepo.WorkflowNameAndID{WorkflowName: task.WorkflowName, TaskID: task.TaskID}] = task.DeployTime
	}

	releases := make([]*valueRelease, 0, len(tasks))
	for _, task := range tasks {
		key := commonrepo.WorkflowNameAndID{WorkflowName: task.WorkflowName, TaskID: task.TaskID}
		if _, ok := deployedBefore[key]; ok {
			continue
		}
		releases = append(releases, &valueRelease{
			Time:     deployTime[key],
			Duration: positiveDuration(task.StartTime, task.EndTime),
		})
	}

	plans, err := commonrepo.NewReleasePlanColl().ListSucceeded(ctx, start, end)
	if err != nil {
		return nil, fmt.Errorf("查询发布计划失败: %w", err)
	}
	for _, plan := range plans {
		releases = append(releases, &valueRelease{
			Time:     plan.SuccessTime,
			Duration: positiveDuration(plan.ExecutingTime, plan.SuccessTime),
		})
	}
	return releases, nil
}

// countValueReleases 统计期间内的生产环境发布次数，口径与 listValueReleases 一致。
// 价值测算只需要次数，工作流部分直接在数据库中计数，不读取每次发布的明细；
// 只读取创建时间早于统计期间的少数执行，检查是否更早已部署过。
func countValueReleases(ctx context.Context, period *ValuePeriod) (int64, error) {
	start, end := period.Start.Unix(), period.End.Unix()
	candidates, err := commonrepo.NewJobInfoColl().ListProductionDeployTasks(ctx, start, end, valueDeployJobTypes)
	if err != nil {
		return 0, fmt.Errorf("统计生产部署任务失败: %w", err)
	}

	var total int64
	createdBefore := make([]*commonmodels.WorkflowTask, 0)
	for _, batch := range batchReleaseTaskIDs(candidates) {
		count, err := commonrepo.NewworkflowTaskv4Coll().CountReleaseTasks(ctx, batch)
		if err != nil {
			return 0, fmt.Errorf("统计工作流执行记录失败: %w", err)
		}
		total += count
		items, err := commonrepo.NewworkflowTaskv4Coll().ListReleaseTasks(ctx, batch, start)
		if err != nil {
			return 0, fmt.Errorf("查询工作流执行记录失败: %w", err)
		}
		createdBefore = append(createdBefore, items...)
	}
	deployedBefore, err := productionDeployedBefore(ctx, createdBefore, start)
	if err != nil {
		return 0, err
	}

	// 发布计划每年数量不多，直接读取只投影了时间字段的记录。
	plans, err := commonrepo.NewReleasePlanColl().ListSucceeded(ctx, start, end)
	if err != nil {
		return 0, fmt.Errorf("查询发布计划失败: %w", err)
	}
	return total - int64(len(deployedBefore)) + int64(len(plans)), nil
}

// productionDeployedBefore 返回在 before 之前已有生产部署的工作流执行，这些执行的发布时间早于统计期间，不计入。
// tasks 是创建时间早于 before 的执行（判断条件见 commonrepo.CreatedBefore），通常只有跨年执行的少数几条。
// 按创建时间而不是开始时间筛选：重试会把开始时间重置为重试的时间，例如 12 月 31 日部署服务 A 成功、
// 部署服务 B 失败，1 月 1 日重试成功，开始时间变成 1 月 1 日，创建时间仍是 12 月 31 日。
func productionDeployedBefore(ctx context.Context, tasks []*commonmodels.WorkflowTask, before int64) (map[commonrepo.WorkflowNameAndID]struct{}, error) {
	resp := make(map[commonrepo.WorkflowNameAndID]struct{})
	if len(tasks) == 0 {
		return resp, nil
	}

	// 执行创建之前不可能有部署，回查范围从这些执行中最早的创建时间开始。
	earliest := before
	keys := make([]commonrepo.WorkflowNameAndID, 0, len(tasks))
	for _, task := range tasks {
		if task.CreateTime < earliest {
			earliest = task.CreateTime
		}
		keys = append(keys, commonrepo.WorkflowNameAndID{WorkflowName: task.WorkflowName, TaskID: task.TaskID})
	}

	deployed, err := commonrepo.NewJobInfoColl().ListProductionDeployedBefore(ctx, keys, earliest, before, valueDeployJobTypes)
	if err != nil {
		return nil, fmt.Errorf("查询更早的生产部署任务失败: %w", err)
	}
	for _, key := range deployed {
		resp[key] = struct{}{}
	}
	return resp, nil
}

// positiveDuration 返回 end - start，时间缺失或异常时返回 0。
func positiveDuration(start, end int64) int64 {
	if start <= 0 || end <= start {
		return 0
	}
	return end - start
}
