package service

import (
	"context"
	"fmt"
	"time"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	templaterepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb/template"
)

// 期间工作日按比例估算，不精确扣除法定节假日，原因如下：
//   - 法定节假日和调休安排每年由国务院单独公布，无法用规则推算，未来年份的安排在公布前也无从得知。
//   - 精确计算需要在代码中维护逐年的节假日表。私有化部署的客户经常不升级版本，表过期后结果就会出错，且每年都要有人更新。
//   - 一年约有 261 个周一到周五，扣除法定节假日并加上调休补班后，实际工作日每年稳定在 250 天左右。
//     因此先数出统计期间内周一到周五的天数，再乘以 250/261，全年误差在 1% 左右，且不需要任何维护。
//   - 只统计年中某一段时，节假日分布不均匀（春节在 1 到 2 月，国庆在 10 月）会让结果略有偏差，可以接受。
const (
	valueWorkdaysPerYear = 250.0
	valueWeekdaysPerYear = 261.0
)

// releaseCheckBatchSize 是一次按工作流名称和任务 ID 查询执行记录的条数，避免单条查询条件过大。
const releaseCheckBatchSize = 500

// ValueStats 是价值测算用到的统计数据，除服务数外都按统计期间统计。
type ValueStats struct {
	BuildCount         int64 `json:"build_count"`
	NonProdDeployCount int64 `json:"non_prod_deploy_count"`
	TestCount          int64 `json:"test_count"`
	ReleaseCount       int64 `json:"release_count"`
	NewProjectCount    int64 `json:"new_project_count"`
	// ServiceCount 是当前系统中的服务总数，不按期间统计。
	ServiceCount int64 `json:"service_count"`
}

// valueRelease 是一次生产环境发布：一次工作流执行或一个发布计划。
type valueRelease struct {
	// Time 用于按月统计：工作流取生产部署任务的开始时间，发布计划取执行成功的时间。
	Time int64
	// Duration 是执行耗时，单位秒：工作流取任务的执行耗时，发布计划取从开始执行到执行成功的耗时。
	Duration int64
}

// valueWorkdays 返回统计期间的工作日数，算法和原因见上方常量的注释。
func valueWorkdays(period *ValuePeriod) float64 {
	weekdays := 0
	// 当年的结束时间是当前时间，今天还没过完也算一天。
	for day := period.Start; day.Before(period.End); day = day.AddDate(0, 0, 1) {
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
			weekdays++
		}
	}
	return float64(weekdays) * valueWorkdaysPerYear / valueWeekdaysPerYear
}

// collectValueStats 统计价值测算用到的各类次数。
// 统计不区分触发方式，通过页面、OpenAPI、zadig-cli、Webhook、定时器执行的任务都会写入执行记录。
func collectValueStats(ctx context.Context, period *ValuePeriod) (*ValueStats, error) {
	start, end := period.Start.Unix(), period.End.Unix()
	nonProduction := false

	// 次数与构建概况、部署概况卡片的总次数口径一致：统计所有执行记录，不区分状态，取消的任务也计入。
	// 跳过的任务和调试运行不会写入执行记录，因此不在统计范围内。
	countJobs := func(types []string, production *bool) (int64, error) {
		stat, err := commonrepo.NewJobInfoColl().GetJobDurationStat(ctx, &commonrepo.JobDurationStatOption{
			StartTime:  start,
			EndTime:    end,
			Types:      types,
			Production: production,
		})
		if err != nil {
			return 0, err
		}
		return stat.Count, nil
	}

	stats := &ValueStats{}
	var err error
	if stats.BuildCount, err = countJobs([]string{string(config.JobZadigBuild)}, nil); err != nil {
		return nil, fmt.Errorf("统计构建次数失败: %w", err)
	}
	if stats.NonProdDeployCount, err = countJobs(valueDeployJobTypes, &nonProduction); err != nil {
		return nil, fmt.Errorf("统计非生产部署次数失败: %w", err)
	}
	// 单独执行的测试也会创建工作流任务，记录为 zadig-test 任务，这里一并统计。
	if stats.TestCount, err = countJobs([]string{string(config.JobZadigTesting)}, nil); err != nil {
		return nil, fmt.Errorf("统计测试次数失败: %w", err)
	}

	releases, err := listValueReleases(ctx, period)
	if err != nil {
		return nil, err
	}
	stats.ReleaseCount = int64(len(releases))

	if stats.NewProjectCount, err = templaterepo.NewProductColl().CountByCreateTime(ctx, start, end); err != nil {
		return nil, fmt.Errorf("统计新增项目数失败: %w", err)
	}
	serviceCount, err := commonrepo.NewServiceColl().Count("")
	if err != nil {
		return nil, fmt.Errorf("统计服务数失败: %w", err)
	}
	stats.ServiceCount = int64(serviceCount)
	return stats, nil
}

// listValueReleases 列出统计期间内的生产环境发布：
//   - 包含生产环境部署任务且执行成功的工作流执行。由发布计划触发的执行会关联发布计划，这里扣除，避免和发布计划重复计算。
//   - 执行成功的发布计划。
func listValueReleases(ctx context.Context, period *ValuePeriod) ([]*valueRelease, error) {
	start, end := period.Start.Unix(), period.End.Unix()

	deployTasks, err := commonrepo.NewJobInfoColl().ListProductionDeployTasks(ctx, start, end, valueDeployJobTypes)
	if err != nil {
		return nil, fmt.Errorf("统计生产部署任务失败: %w", err)
	}
	deployTime := make(map[commonrepo.WorkflowNameAndID]int64, len(deployTasks))
	nameAndIDs := make([]commonrepo.WorkflowNameAndID, 0, len(deployTasks))
	for _, task := range deployTasks {
		key := commonrepo.WorkflowNameAndID{WorkflowName: task.WorkflowName, TaskID: task.TaskID}
		deployTime[key] = task.StartTime
		nameAndIDs = append(nameAndIDs, key)
	}

	releases := make([]*valueRelease, 0)
	for i := 0; i < len(nameAndIDs); i += releaseCheckBatchSize {
		batchEnd := i + releaseCheckBatchSize
		if batchEnd > len(nameAndIDs) {
			batchEnd = len(nameAndIDs)
		}
		tasks, err := commonrepo.NewworkflowTaskv4Coll().ListBriefByNameAndIDs(ctx, nameAndIDs[i:batchEnd])
		if err != nil {
			return nil, fmt.Errorf("查询工作流执行记录失败: %w", err)
		}
		for _, task := range tasks {
			if task.Status != config.StatusPassed || task.ReleasePlan != nil {
				continue
			}
			releases = append(releases, &valueRelease{
				Time:     deployTime[commonrepo.WorkflowNameAndID{WorkflowName: task.WorkflowName, TaskID: task.TaskID}],
				Duration: positiveDuration(task.StartTime, task.EndTime),
			})
		}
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

// positiveDuration 返回 end - start，时间缺失或异常时返回 0。
func positiveDuration(start, end int64) int64 {
	if start <= 0 || end <= start {
		return 0
	}
	return end - start
}
