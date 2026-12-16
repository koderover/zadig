package service

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/repository/mongodb"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/tool/log"
)

// 系统统计不到数据时使用的「当前」值，取自价值大盘原型。
// 发布审批平均耗时和年故障次数统计不到时为 0，不在这里。
const (
	defaultBuildMinutes         = 0.3
	defaultNonProdDeployMinutes = 1
	defaultTestMinutes          = 60
	defaultReleasePrepareHours  = 2
	defaultProdDeployHours      = 1.5
	defaultChangeHours          = 1
	defaultFirstReleaseDays     = 1
	defaultIncidentLoss         = 10000
	defaultServiceCostBefore    = 30000
	defaultServiceCostCurrent   = 15000
	defaultAnnualSalary         = 375000
	valueBeforeIncreaseRate     = 1.3
	valueConfigDecimalPlaces    = 2
	secondsPerMinute            = 60.0
	secondsPerHour              = 3600.0
)

// valueDeployJobTypes 与 job_info 中部署任务的统计口径一致。
var valueDeployJobTypes = []string{
	string(config.JobZadigDeploy),
	string(config.JobZadigHelmDeploy),
	string(config.JobZadigHelmChartDeploy),
	string(config.JobDeploy),
	string(config.JobZadigVMDeploy),
	string(config.JobCustomDeploy),
}

var valueChangeJobTypes = []string{
	string(config.JobSQL),
	string(config.JobDMS),
	string(config.JobNacos),
	string(config.JobApollo),
}

type ValueConfigResponse struct {
	Year    int                `json:"year"`
	Saved   bool               `json:"saved"`
	Config  models.ValueConfig `json:"config"`
	Default models.ValueConfig `json:"default"`
}

// GetValueDashboardConfig 返回某一年生效的价值模型配置和系统默认值。
func GetValueDashboardConfig(ctx context.Context, year int) (*ValueConfigResponse, error) {
	period, err := newValuePeriod(year, time.Now())
	if err != nil {
		return nil, err
	}

	defaults, err := buildDefaultValueConfig(ctx, period)
	if err != nil {
		log.Errorf("计算 %d 年价值模型默认配置失败: %v", year, err)
		return nil, e.NewWithDesc(e.ErrInternalError, "价值模型默认配置计算失败，请稍后重试")
	}

	saved, err := loadSavedValueConfig(ctx, year)
	if err != nil {
		return nil, err
	}

	resp := &ValueConfigResponse{Year: year, Config: *defaults, Default: *defaults}
	if saved != nil {
		resp.Saved = true
		resp.Config = *saved
	}
	return resp, nil
}

// loadSavedValueConfig 读取某一年保存的配置，没有保存过时返回 nil。
func loadSavedValueConfig(ctx context.Context, year int) (*models.ValueConfig, error) {
	saved, err := mongodb.NewValueDashboardConfigColl().GetByYear(ctx, year)
	if err != nil {
		log.Errorf("读取 %d 年价值模型配置失败: %v", year, err)
		return nil, e.NewWithDesc(e.ErrInternalError, "价值模型配置读取失败，请稍后重试")
	}
	if saved == nil {
		return nil, nil
	}
	return &saved.Config, nil
}

// UpdateValueDashboardConfig 整体覆盖保存某一年的价值模型配置。
func UpdateValueDashboardConfig(ctx context.Context, year int, cfg *models.ValueConfig, userName string) error {
	if _, err := newValuePeriod(year, time.Now()); err != nil {
		return err
	}
	if err := validateValueConfig(cfg); err != nil {
		return e.NewWithDesc(e.ErrInvalidParam, err.Error())
	}

	err := mongodb.NewValueDashboardConfigColl().Upsert(ctx, &models.ValueDashboardConfig{
		Year:       year,
		Config:     *cfg,
		UpdateBy:   userName,
		UpdateTime: time.Now().Unix(),
	})
	if err != nil {
		log.Errorf("保存 %d 年价值模型配置失败: %v", year, err)
		return e.NewWithDesc(e.ErrInternalError, "价值模型配置保存失败，请稍后重试")
	}
	return nil
}

func validateValueConfig(cfg *models.ValueConfig) error {
	pairs := []struct {
		name string
		pair models.ValuePair
	}{
		{"delivery.build", cfg.Delivery.Build},
		{"delivery.non_prod_deploy", cfg.Delivery.NonProdDeploy},
		{"delivery.test", cfg.Delivery.Test},
		{"delivery.release_prepare", cfg.Delivery.ReleasePrepare},
		{"delivery.approval", cfg.Delivery.Approval},
		{"delivery.prod_deploy", cfg.Delivery.ProdDeploy},
		{"delivery.change", cfg.Delivery.Change},
		{"delivery.first_release", cfg.Delivery.FirstRelease},
		{"incident.count", cfg.Incident.Count},
		{"incident.loss", cfg.Incident.Loss},
		{"resource.service_cost", cfg.Resource.ServiceCost},
	}
	for _, p := range pairs {
		if p.pair.Before < 0 {
			return fmt.Errorf("%s.before 不能为负数", p.name)
		}
		if p.pair.Current < 0 {
			return fmt.Errorf("%s.current 不能为负数", p.name)
		}
	}

	if cfg.Incident.Count.Before != math.Trunc(cfg.Incident.Count.Before) {
		return fmt.Errorf("incident.count.before 必须为整数")
	}
	if cfg.Incident.Count.Current != math.Trunc(cfg.Incident.Count.Current) {
		return fmt.Errorf("incident.count.current 必须为整数")
	}
	if cfg.Labor.AnnualSalary <= 0 {
		return fmt.Errorf("labor.annual_salary 必须大于 0")
	}
	return nil
}

// buildDefaultValueConfig 计算某一年的系统默认值：
//   - 「当前」值尽量从该年的数据统计，统计不到时使用原型默认值；发布审批平均耗时和年故障次数统计不到时为 0。
//   - 「引入 Zadig 前」值为「当前」值增加 30%，年故障次数四舍五入取整。
//   - 从建项到首次上线周期、单次故障损失、研发综合年薪无法统计，「当前」使用固定值。
//   - 单服务资源消耗没有资源价格和用量历史，不按增加 30% 计算，前后都使用固定值。
func buildDefaultValueConfig(ctx context.Context, period *ValuePeriod) (*models.ValueConfig, error) {
	start, end := period.Start.Unix(), period.End.Unix()
	production, nonProduction := true, false
	passed := []string{string(config.StatusPassed)}

	build, err := averageJobDuration(ctx, start, end, []string{string(config.JobZadigBuild)}, passed, nil, secondsPerMinute, defaultBuildMinutes)
	if err != nil {
		return nil, fmt.Errorf("统计构建耗时失败: %w", err)
	}
	nonProdDeploy, err := averageJobDuration(ctx, start, end, valueDeployJobTypes, passed, &nonProduction, secondsPerMinute, defaultNonProdDeployMinutes)
	if err != nil {
		return nil, fmt.Errorf("统计非生产部署耗时失败: %w", err)
	}
	// 单独执行的测试也会创建工作流任务，记录为 zadig-test 任务，这里一并统计。
	test, err := averageJobDuration(ctx, start, end, []string{string(config.JobZadigTesting)}, passed, nil, secondsPerMinute, defaultTestMinutes)
	if err != nil {
		return nil, fmt.Errorf("统计测试耗时失败: %w", err)
	}
	prodDeploy, err := averageJobDuration(ctx, start, end, valueDeployJobTypes, passed, &production, secondsPerHour, defaultProdDeployHours)
	if err != nil {
		return nil, fmt.Errorf("统计生产部署耗时失败: %w", err)
	}
	change, err := averageJobDuration(ctx, start, end, valueChangeJobTypes, passed, nil, secondsPerHour, defaultChangeHours)
	if err != nil {
		return nil, fmt.Errorf("统计配置/数据变更耗时失败: %w", err)
	}
	releasePrepare, approval, err := releasePlanDurations(ctx, start, end)
	if err != nil {
		return nil, err
	}
	incidentCount, err := productionRollbackCount(ctx, start, end)
	if err != nil {
		return nil, err
	}

	return &models.ValueConfig{
		Delivery: models.ValueDeliveryConfig{
			Build:          increasedPair(build),
			NonProdDeploy:  increasedPair(nonProdDeploy),
			Test:           increasedPair(test),
			ReleasePrepare: increasedPair(releasePrepare),
			Approval:       increasedPair(approval),
			ProdDeploy:     increasedPair(prodDeploy),
			Change:         increasedPair(change),
			FirstRelease:   increasedPair(defaultFirstReleaseDays),
		},
		Incident: models.ValueIncidentConfig{
			Count: models.ValuePair{Before: math.Round(incidentCount * valueBeforeIncreaseRate), Current: incidentCount},
			Loss:  increasedPair(defaultIncidentLoss),
		},
		Resource: models.ValueResourceConfig{
			ServiceCost: models.ValuePair{Before: defaultServiceCostBefore, Current: defaultServiceCostCurrent},
		},
		Labor: models.ValueLaborConfig{AnnualSalary: defaultAnnualSalary},
	}, nil
}

// averageJobDuration 返回任务的平均耗时，按 unitSeconds 换算单位；没有任务时返回 fallback。
func averageJobDuration(ctx context.Context, start, end int64, types, statuses []string, production *bool, unitSeconds, fallback float64) (float64, error) {
	stat, err := commonrepo.NewJobInfoColl().GetJobDurationStat(ctx, &commonrepo.JobDurationStatOption{
		StartTime:           start,
		EndTime:             end,
		Types:               types,
		Statuses:            statuses,
		Production:          production,
		ExcludeZeroDuration: true,
	})
	if err != nil {
		return 0, err
	}
	if stat.Count == 0 {
		return fallback, nil
	}
	return roundValue(float64(stat.TotalDuration) / float64(stat.Count) / unitSeconds), nil
}

// releasePlanDurations 返回上线前人工准备耗时和发布审批平均耗时，单位为小时。
//   - 上线前人工准备耗时：发布计划结束规划时间减去开始规划时间。
//   - 发布审批平均耗时：工作流中审批任务的耗时，加上发布计划从结束规划到审批完成的等待时长，合并求平均。
func releasePlanDurations(ctx context.Context, start, end int64) (prepare, approval float64, err error) {
	plans, err := commonrepo.NewReleasePlanColl().ListPlanningFinished(ctx, start, end)
	if err != nil {
		return 0, 0, fmt.Errorf("统计发布计划耗时失败: %w", err)
	}

	var prepareCount, prepareSeconds, approvalCount, approvalSeconds int64
	for _, plan := range plans {
		if plan.PlanningTime > 0 && plan.FinishPlanningTime > plan.PlanningTime {
			prepareCount++
			prepareSeconds += plan.FinishPlanningTime - plan.PlanningTime
		}
		if plan.Approval != nil && plan.Approval.Enabled && plan.ApprovalTime > plan.FinishPlanningTime {
			approvalCount++
			approvalSeconds += plan.ApprovalTime - plan.FinishPlanningTime
		}
	}

	// 审批通过和被拒绝都计入，两者都是等待审批的时长。
	jobStat, err := commonrepo.NewJobInfoColl().GetJobDurationStat(ctx, &commonrepo.JobDurationStatOption{
		StartTime: start,
		EndTime:   end,
		Types:     []string{string(config.JobApproval)},
		Statuses:  []string{string(config.StatusPassed), string(config.StatusReject)},
		// 耗时为 0 的记录没有实际等待，不计入平均值。
		ExcludeZeroDuration: true,
	})
	if err != nil {
		return 0, 0, fmt.Errorf("统计工作流审批耗时失败: %w", err)
	}
	approvalCount += jobStat.Count
	approvalSeconds += jobStat.TotalDuration

	prepare = defaultReleasePrepareHours
	if prepareCount > 0 {
		prepare = roundValue(float64(prepareSeconds) / float64(prepareCount) / secondsPerHour)
	}
	if approvalCount > 0 {
		approval = roundValue(float64(approvalSeconds) / float64(approvalCount) / secondsPerHour)
	}
	return prepare, approval, nil
}

// productionRollbackCount 以生产环境的回滚次数作为年故障次数，非生产环境的回滚不算故障。
func productionRollbackCount(ctx context.Context, start, end int64) (float64, error) {
	production := true
	// 只需要总数，分页取 1 条避免读出所有记录。
	_, total, err := commonrepo.NewEnvInfoColl().List(ctx, &commonrepo.ListEnvInfoOption{
		PageNum:    1,
		PageSize:   1,
		StartTime:  start,
		EndTime:    end - 1, // List 的结束时间包含在内，减 1 秒保持 [start, end)。
		Operation:  config.EnvOperationRollback,
		Production: &production,
	})
	if err != nil {
		return 0, fmt.Errorf("统计生产环境回滚次数失败: %w", err)
	}
	return float64(total), nil
}

func increasedPair(current float64) models.ValuePair {
	return models.ValuePair{Before: roundValue(current * valueBeforeIncreaseRate), Current: current}
}

func roundValue(v float64) float64 {
	scale := math.Pow(10, valueConfigDecimalPlaces)
	return math.Round(v*scale) / scale
}
