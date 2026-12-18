package service

import (
	"context"
	"errors"
	"math"
	"time"

	"golang.org/x/sync/errgroup"

	aslanconfig "github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/repository/models"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/tool/log"
)

const (
	// 日薪 = 研发综合年薪 ÷ 250，250 为一年的工作日数，与期间工作日的估算保持一致。
	valueWorkdaysPerSalaryYear = 250.0
	valueHoursPerDay           = 8.0
	minutesPerHour             = 60.0
	// Zadig AI 的使用数据只保留最近 365 天，包含今天。
	aiAssistantRetentionDays = 365
	aiCategoryTroubleshoot   = "故障排查"
	aiCategoryInspection     = "巡检诊断"
)

type ValueOverview struct {
	Year       int                     `json:"year"`
	StartDate  string                  `json:"start_date"`
	EndDate    string                  `json:"end_date"`
	Workdays   float64                 `json:"workdays"`
	Stats      *ValueStats             `json:"stats"`
	Total      ValueTotalResult        `json:"total"`
	Automation ValueLaborResult        `json:"automation"`
	AI         ValueAIResult           `json:"ai"`
	Incident   ValueIncidentResult     `json:"incident"`
	Resource   ValueResourceSaveResult `json:"resource"`
}

type ValueTotalResult struct {
	SavedCost      int64   `json:"saved_cost"`
	LaborSavedCost int64   `json:"labor_saved_cost"`
	FTE            float64 `json:"fte"`
}

type ValueLaborResult struct {
	SavedPersonDays float64 `json:"saved_person_days"`
	SavedCost       int64   `json:"saved_cost"`
	FTE             float64 `json:"fte"`
}

type ValueAIResult struct {
	ValueLaborResult
	CodeReviewPersonDays      float64 `json:"code_review_person_days"`
	TroubleshootingPersonDays float64 `json:"troubleshooting_person_days"`
	InspectionPersonDays      float64 `json:"inspection_person_days"`
	// Complete 为 false 表示统计期间的开始时间早于 Zadig AI 使用数据的保留范围，AI 辅助的数值偏小。
	Complete bool `json:"complete"`
}

type ValueIncidentResult struct {
	SavedCost    int64   `json:"saved_cost"`
	BeforeCount  float64 `json:"before_count"`
	CurrentCount float64 `json:"current_count"`
	BeforeLoss   float64 `json:"before_loss"`
	CurrentLoss  float64 `json:"current_loss"`
}

type ValueResourceSaveResult struct {
	SavedCost    int64   `json:"saved_cost"`
	BeforeCost   float64 `json:"before_cost"`
	CurrentCost  float64 `json:"current_cost"`
	ServiceCount int64   `json:"service_count"`
}

// aiSavedDays 是 AI 辅助节省的人天，未舍入。
type aiSavedDays struct {
	codeReview, troubleshooting, inspection float64
	complete                                bool
}

// GetValueOverview 按某一年生效的配置计算价值测算结果，该年没有保存过配置时使用系统默认值。
func GetValueOverview(ctx context.Context, year int) (*ValueOverview, error) {
	period, err := newValuePeriod(year, time.Now())
	if err != nil {
		return nil, err
	}

	saved, err := loadSavedValueConfig(ctx, year)
	if err != nil {
		return nil, err
	}
	cfg := saved
	if cfg == nil {
		if cfg, err = buildDefaultValueConfig(ctx, period); err != nil {
			log.Errorf("计算 %d 年价值模型默认配置失败: %v", year, err)
			return nil, e.NewWithDesc(e.ErrInternalError, "价值模型默认配置计算失败，请稍后重试")
		}
	}
	return computeValueOverview(ctx, period, cfg)
}

// PreviewValueOverview 按传入的配置计算价值测算结果，不保存配置。
func PreviewValueOverview(ctx context.Context, year int, cfg *models.ValueConfig) (*ValueOverview, error) {
	period, err := newValuePeriod(year, time.Now())
	if err != nil {
		return nil, err
	}
	if err := validateValueConfig(cfg); err != nil {
		return nil, e.NewWithDesc(e.ErrInvalidParam, err.Error())
	}
	return computeValueOverview(ctx, period, cfg)
}

// computeValueOverview 统计价值测算数据并计算结果。各项次数和 AI 辅助数据互不依赖，同时查询。
func computeValueOverview(ctx context.Context, period *ValuePeriod, cfg *models.ValueConfig) (*ValueOverview, error) {
	var (
		stats *ValueStats
		ai    *aiSavedDays
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		if stats, err = collectValueStats(gctx, period); err != nil {
			log.Errorf("统计 %d 年价值测算数据失败: %v", period.Year, err)
			return e.NewWithDesc(e.ErrInternalError, "价值测算数据统计失败，请稍后重试")
		}
		return nil
	})
	g.Go(func() error {
		var err error
		ai, err = collectAISavedDays(gctx, period)
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return calculateValueOverview(period, valueWorkdays(period), stats, ai, cfg), nil
}

// calculateValueOverview 按设计文档中的公式计算五张价值卡片，任何一项差值为负数时记为 0。
func calculateValueOverview(period *ValuePeriod, workdays float64, stats *ValueStats, ai *aiSavedDays, cfg *models.ValueConfig) *ValueOverview {
	dayCost := cfg.Labor.AnnualSalary / valueWorkdaysPerSalaryYear
	d := cfg.Delivery

	// 自动化流程提效释放产能
	nonProdHours := (savedDiff(d.Build)*float64(stats.BuildCount) + savedDiff(d.NonProdDeploy)*float64(stats.NonProdDeployCount)) / minutesPerHour
	testHours := savedDiff(d.Test) * float64(stats.TestCount) / minutesPerHour
	releaseHours := (savedDiff(d.Approval) + savedDiff(d.ProdDeploy) + savedDiff(d.ReleasePrepare) + savedDiff(d.Change)) * float64(stats.ReleaseCount)
	newProjectDays := savedDiff(d.FirstRelease) * float64(stats.NewProjectCount)
	automationDays := (nonProdHours+releaseHours+testHours)/valueHoursPerDay + newProjectDays

	// AI 辅助释放产能
	aiDays := ai.codeReview + ai.troubleshooting + ai.inspection

	// 故障损失减少
	incidentSaved := math.Max(0, cfg.Incident.Count.Before*cfg.Incident.Loss.Before-cfg.Incident.Count.Current*cfg.Incident.Loss.Current)

	// 资源消耗节省
	resourceSaved := savedDiff(cfg.Resource.ServiceCost) * float64(stats.ServiceCount)

	automation := laborResult(automationDays, dayCost, workdays)
	aiResult := laborResult(aiDays, dayCost, workdays)
	incidentCost := int64(math.Round(incidentSaved))
	resourceCost := int64(math.Round(resourceSaved))
	// 累计金额用各卡片舍入后的金额相加，保证页面上的数字能对上。
	laborCost := automation.SavedCost + aiResult.SavedCost

	return &ValueOverview{
		Year:      period.Year,
		StartDate: period.Start.Format("2006-01-02"),
		// End 不包含在统计期间内，减 1 秒得到最后一天。
		EndDate:  period.End.Add(-time.Second).Format("2006-01-02"),
		Workdays: roundOneDecimal(workdays),
		Stats:    stats,
		Total: ValueTotalResult{
			SavedCost:      laborCost + incidentCost + resourceCost,
			LaborSavedCost: laborCost,
			FTE:            roundOneDecimal(fte(automationDays+aiDays, workdays)),
		},
		Automation: automation,
		AI: ValueAIResult{
			ValueLaborResult:          aiResult,
			CodeReviewPersonDays:      roundOneDecimal(ai.codeReview),
			TroubleshootingPersonDays: roundOneDecimal(ai.troubleshooting),
			InspectionPersonDays:      roundOneDecimal(ai.inspection),
			Complete:                  ai.complete,
		},
		Incident: ValueIncidentResult{
			SavedCost:    incidentCost,
			BeforeCount:  cfg.Incident.Count.Before,
			CurrentCount: cfg.Incident.Count.Current,
			BeforeLoss:   cfg.Incident.Loss.Before,
			CurrentLoss:  cfg.Incident.Loss.Current,
		},
		Resource: ValueResourceSaveResult{
			SavedCost:    resourceCost,
			BeforeCost:   cfg.Resource.ServiceCost.Before,
			CurrentCost:  cfg.Resource.ServiceCost.Current,
			ServiceCount: stats.ServiceCount,
		},
	}
}

// collectAISavedDays 统计 AI 辅助节省的人天：
//   - 代码审查：沿用 AI 审查分析的节省工时算法，节省工时 ÷ 8。
//   - 故障排查、巡检诊断：沿用 Zadig AI 报告的算法，场景节省分钟数 × 整体采纳率，再换算为人天。发布辅助和实施辅助不计入。
//
// 人工基准取自 AI 洞察报告的配置。
func collectAISavedDays(ctx context.Context, period *ValuePeriod) (*aiSavedDays, error) {
	baseline, err := GetAIInsightBaseline(ctx)
	if err != nil {
		return nil, err
	}

	result := &aiSavedDays{}
	metrics, effort, err := loadAIReviewComparisonMetrics(ctx, period.Start.Unix(), period.End.Unix(), aiReviewQueryScope{})
	if err != nil {
		log.Errorf("统计 %d 年 AI 代码审查数据失败: %v", period.Year, err)
		return nil, e.NewWithDesc(e.ErrInternalError, "AI 代码审查数据统计失败，请稍后重试")
	}
	if hours := aiReviewSavedHours(metrics, effort, baseline); hours != nil {
		result.codeReview = *hours / valueHoursPerDay
	}

	result.troubleshooting, result.inspection, result.complete = collectAIAssistantSavedDays(ctx, period, baseline)
	return result, nil
}

// collectAIAssistantSavedDays 返回故障排查、巡检诊断节省的人天，以及数据是否完整。
// Zadig AI 的使用数据只保留最近 365 天，只能统计期间内与保留范围重叠的部分。
// 是否完整按统计期间的开始时间判断，而不是按是否往年判断：闰年的 12 月 31 日查看当年时，开始时间也已超出保留范围。
// 数据暂时不可用（例如未配置 AI 统计数据库）时不影响其他卡片，故障排查和巡检诊断按 0 计算。
// complete 只表示保留范围，不因数据不可用而变化，避免未使用 Zadig AI 的环境一直提示数据不完整。
func collectAIAssistantSavedDays(ctx context.Context, period *ValuePeriod, baseline *commonmodels.AIInsightBaseline) (troubleshooting, inspection float64, complete bool) {
	now := time.Now().In(time.Local)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	retentionStart := today.AddDate(0, 0, -(aiAssistantRetentionDays - 1))
	complete = !period.Start.Before(retentionStart)

	from := period.Start
	if from.Before(retentionStart) {
		from = retentionStart
	}
	to := period.End.Add(-time.Second)
	if to.Before(from) {
		return 0, 0, false
	}

	ctx, cancel := context.WithTimeout(ctx, aslanconfig.AIAssistantStatsTimeout())
	defer cancel()
	report, err := queryAIAssistantStats(ctx, "overview", from.Format("2006-01-02"), to.Format("2006-01-02"))
	if err != nil {
		if !errors.Is(err, ErrAIAssistantStatsUnavailable) {
			log.Errorf("统计 Zadig AI 使用数据失败: %v", err)
		} else {
			log.Warnf("Zadig AI 使用数据暂时不可用，故障排查和巡检诊断按 0 计算: %v", err)
		}
		return 0, 0, complete
	}
	// 没有反馈时采纳率为空，与 Zadig AI 报告一致，不估算节省人天。
	if len(report.rows) == 0 || report.rows[0].AdoptionRate == nil {
		return 0, 0, complete
	}
	rate := *report.rows[0].AdoptionRate

	for _, item := range report.categories {
		if item.Key != aiCategoryTroubleshoot && item.Key != aiCategoryInspection {
			continue
		}
		saved, ok := baseline.ScenarioSavedMinutes(item.Key)
		if !ok {
			continue
		}
		days := saved * float64(item.Completed) * rate / minutesPerHour / valueHoursPerDay
		if item.Key == aiCategoryTroubleshoot {
			troubleshooting = days
		} else {
			inspection = days
		}
	}
	return troubleshooting, inspection, complete
}

func laborResult(days, dayCost, workdays float64) ValueLaborResult {
	return ValueLaborResult{
		SavedPersonDays: roundOneDecimal(days),
		SavedCost:       int64(math.Round(days * dayCost)),
		FTE:             roundOneDecimal(fte(days, workdays)),
	}
}

// fte 返回人天折合的 FTE；期间工作日为 0 时（例如 1 月 1 日恰好是周末）返回 0。
func fte(days, workdays float64) float64 {
	if workdays <= 0 {
		return 0
	}
	return days / workdays
}

// savedDiff 返回引入 Zadig 前与当前的差值，负数记为 0。
func savedDiff(pair models.ValuePair) float64 {
	return math.Max(0, pair.Before-pair.Current)
}

func roundOneDecimal(v float64) float64 {
	return math.Round(v*10) / 10
}
