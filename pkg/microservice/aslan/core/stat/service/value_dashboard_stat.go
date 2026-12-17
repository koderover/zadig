package service

import (
	"context"
	"fmt"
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

// collectValueStats 统计价值测算用到的各类次数，各项互不依赖，同时查询。
// 统计不区分触发方式，通过页面、OpenAPI、zadig-cli、Webhook、定时器执行的任务都会写入执行记录。
func collectValueStats(ctx context.Context, period *ValuePeriod) (*ValueStats, error) {
	start, end := period.Start.Unix(), period.End.Unix()
	nonProduction := false

	// 次数按实际执行的任务统计：成功、失败、超时、取消的任务都计入。
	// 跳过的任务也会写入执行记录，但没有实际执行，不节省时间，因此不计入。
	// 构建概况、部署概况的总次数沿用原有口径，计入跳过的任务，两者会略有差异。
	// 调试运行不写入执行记录，不在统计范围内。
	countJobs := func(ctx context.Context, types []string, production *bool) (int64, error) {
		stat, err := commonrepo.NewJobInfoColl().GetJobDurationStat(ctx, &commonrepo.JobDurationStatOption{
			StartTime:      start,
			EndTime:        end,
			Types:          types,
			Production:     production,
			ExcludeSkipped: true,
		})
		if err != nil {
			return 0, err
		}
		return stat.Count, nil
	}

	stats := &ValueStats{}
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) {
		if stats.BuildCount, err = countJobs(ctx, []string{string(config.JobZadigBuild)}, nil); err != nil {
			return fmt.Errorf("统计构建次数失败: %w", err)
		}
		return nil
	})
	g.Go(func() (err error) {
		if stats.NonProdDeployCount, err = countJobs(ctx, valueDeployJobTypes, &nonProduction); err != nil {
			return fmt.Errorf("统计非生产部署次数失败: %w", err)
		}
		return nil
	})
	g.Go(func() (err error) {
		// 单独执行的测试也会创建工作流任务，记录为 zadig-test 任务，这里一并统计。
		if stats.TestCount, err = countJobs(ctx, []string{string(config.JobZadigTesting)}, nil); err != nil {
			return fmt.Errorf("统计测试次数失败: %w", err)
		}
		return nil
	})
	g.Go(func() (err error) {
		stats.ReleaseCount, err = countValueReleases(ctx, period)
		return err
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
