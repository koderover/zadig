package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"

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

type valueJobStat struct {
	count, success, duration int64
}

// averageDuration 按成功任务计算平均耗时，耗时为 0 也计入平均值。
func (s valueJobStat) averageDuration(unitSeconds, fallback float64) float64 {
	if s.success == 0 {
		return fallback
	}
	return float64(s.duration) / float64(s.success) / unitSeconds
}

type valueJobStats struct {
	build, nonProdDeploy, test, prodDeploy, change valueJobStat
}

// collectValueJobStats 一次查询获得用于测算的次数和用于默认配置的成功任务耗时。
// 测算次数排除跳过的任务，构建和部署概况的总数仍按全部 Job 统计。
func collectValueJobStats(ctx context.Context, period *ValuePeriod, needCounts, needDefaults bool) (valueJobStats, error) {
	production, nonProduction := true, false
	filters := []commonrepo.JobStatFilter{
		{Types: []string{string(config.JobZadigBuild), string(config.JobZadigTesting)}, PassedOnly: !needCounts},
		{Types: valueDeployJobTypes, Production: &nonProduction, PassedOnly: !needCounts},
	}
	if needDefaults {
		filters = append(filters,
			commonrepo.JobStatFilter{Types: valueDeployJobTypes, Production: &production, PassedOnly: true},
			commonrepo.JobStatFilter{Types: valueChangeJobTypes, PassedOnly: true},
		)
	}
	rows, err := commonrepo.NewJobInfoColl().GetJobTypeStats(ctx, period.Start.Unix(), period.End.Unix(), filters, needDefaults)
	if err != nil {
		return valueJobStats{}, fmt.Errorf("统计价值测算任务失败: %w", err)
	}
	var stats valueJobStats
	for _, row := range rows {
		var stat *valueJobStat
		switch {
		case row.Key.Type == string(config.JobZadigBuild):
			stat = &stats.build
		case row.Key.Type == string(config.JobZadigTesting):
			stat = &stats.test
		case slices.Contains(valueDeployJobTypes, row.Key.Type):
			// 部署任务已按 production 为 true 或 false 过滤。
			stat = &stats.nonProdDeploy
			if row.Key.Production {
				stat = &stats.prodDeploy
			}
		default:
			stat = &stats.change
		}
		stat.count += row.Count
		stat.success += row.Success
		stat.duration += row.TotalDuration
	}
	return stats, nil
}

// collectValueStats 补齐价值测算需要的发布次数、项目数和服务数。
func collectValueStats(ctx context.Context, period *ValuePeriod, jobs valueJobStats) (*ValueStats, error) {
	start, end := period.Start.Unix(), period.End.Unix()
	stats := &ValueStats{
		BuildCount: jobs.build.count, NonProdDeployCount: jobs.nonProdDeploy.count, TestCount: jobs.test.count,
	}
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		releases, err := collectValueReleaseStats(ctx, period)
		if err != nil {
			return err
		}
		stats.ReleaseCount = releases.Total
		return nil
	})
	g.Go(func() (err error) {
		if stats.NewProjectCount, err = templaterepo.NewProductColl().CountByCreateTime(ctx, start, end); err != nil {
			return fmt.Errorf("统计新增项目数失败: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		serviceCount, err := commonrepo.NewServiceColl().Count("")
		if err != nil {
			return fmt.Errorf("统计服务数失败: %w", err)
		}
		stats.ServiceCount = int64(serviceCount)
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return stats, nil
}
