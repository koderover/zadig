package handler

import (
	"github.com/gin-gonic/gin"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/service"
	internalhandler "github.com/koderover/zadig/v2/pkg/shared/handler"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/types"
)

// AIInsightBaselineRequest 使用指针区分未传字段和数值 0，所有字段都必须提交。
type AIInsightBaselineRequest struct {
	DayCost   *float64                           `json:"day_cost" binding:"required"`
	Assistant *AIInsightAssistantBaselineRequest `json:"assistant" binding:"required"`
	AIReview  *AIInsightReviewBaselineRequest    `json:"ai_review" binding:"required"`
}

type AIInsightAssistantBaselineRequest struct {
	Scenarios []AIInsightScenarioBaselineRequest `json:"scenarios" binding:"required,dive"`
}

type AIInsightScenarioBaselineRequest struct {
	Category        string   `json:"category" binding:"required"`
	ManualMinutes   *float64 `json:"manual_minutes" binding:"required"`
	AssistedMinutes *float64 `json:"assisted_minutes" binding:"required"`
}

type AIInsightReviewBaselineRequest struct {
	ManualMinutesPerLine   *float64 `json:"manual_minutes_per_line" binding:"required"`
	AssistedMinutesPerLine *float64 `json:"assisted_minutes_per_line" binding:"required"`
}

func (r *AIInsightBaselineRequest) toModel() *commonmodels.AIInsightBaseline {
	baseline := &commonmodels.AIInsightBaseline{
		DayCost: *r.DayCost,
		AIReview: commonmodels.AIInsightReviewBaseline{
			ManualMinutesPerLine:   *r.AIReview.ManualMinutesPerLine,
			AssistedMinutesPerLine: *r.AIReview.AssistedMinutesPerLine,
		},
	}
	for _, scenario := range r.Assistant.Scenarios {
		baseline.Assistant.Scenarios = append(baseline.Assistant.Scenarios, commonmodels.AIInsightScenarioBaseline{
			Category: scenario.Category, ManualMinutes: *scenario.ManualMinutes, AssistedMinutes: *scenario.AssistedMinutes,
		})
	}
	return baseline
}

func canViewAIInsightBaseline(ctx *internalhandler.Context) bool {
	if ctx.Resources == nil {
		return false
	}
	if ctx.Resources.IsSystemAdmin {
		return true
	}
	actions := ctx.Resources.SystemActions
	return actions != nil && actions.DataCenter != nil && (actions.DataCenter.ViewAIAssistantReport || actions.DataCenter.ViewAIReviewInsight)
}

// @Summary 获取人工基准配置
// @Description 系统管理员，或具有查看 AI 助手报告、查看 AI 审查洞察任一权限的用户可调用。未保存过配置时返回推荐值。
// @Tags stat
// @Produce json
// @Success 200 {object} commonmodels.AIInsightBaseline
// @Router /api/aslan/stat/v2/ai_insight/baseline [get]
func GetAIInsightBaseline(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr, ctx.UnAuthorized = err, true
		return
	}
	if !canViewAIInsightBaseline(ctx) {
		ctx.UnAuthorized = true
		return
	}

	ctx.Resp, ctx.RespErr = service.GetAIInsightBaseline(c.Request.Context())
}

// @Summary 获取人工基准推荐值
// @Description 权限同获取人工基准配置。返回系统推荐值，不读取已保存的配置，用于恢复推荐值。
// @Tags stat
// @Produce json
// @Success 200 {object} commonmodels.AIInsightBaseline
// @Router /api/aslan/stat/v2/ai_insight/baseline/default [get]
func GetAIInsightBaselineDefault(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr, ctx.UnAuthorized = err, true
		return
	}
	if !canViewAIInsightBaseline(ctx) {
		ctx.UnAuthorized = true
		return
	}

	ctx.Resp = commonmodels.DefaultAIInsightBaseline()
}

// @Summary 更新人工基准配置
// @Description 仅系统管理员可调用。每次提交完整配置，整体覆盖原配置；AI 辅助后耗时不能高于完全人工耗时，所有数值不能小于 0。
// @Tags stat
// @Accept json
// @Produce json
// @Param body body AIInsightBaselineRequest true "完整人工基准配置"
// @Success 200
// @Router /api/aslan/stat/v2/ai_insight/baseline [put]
func UpdateAIInsightBaseline(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr, ctx.UnAuthorized = err, true
		return
	}
	if ctx.Resources == nil || !ctx.Resources.IsSystemAdmin {
		ctx.UnAuthorized = true
		return
	}

	args := new(AIInsightBaselineRequest)
	if err := c.ShouldBindJSON(args); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddErr(err)
		return
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "更新", "数据视图-AI 洞察报告人工基准", "", "", "", types.RequestBodyTypeJSON, ctx.Logger)
	ctx.RespErr = service.UpdateAIInsightBaseline(c.Request.Context(), args.toModel())
}
