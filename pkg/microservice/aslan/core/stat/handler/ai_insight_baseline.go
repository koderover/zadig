package handler

import (
	"net/http"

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

// authorizeAIInsightBaseline 写法与 Zadig AI 报告一致；配置由 AI 审查分析共用，而 AI 审查分析不校验 AI 许可证，所以这里只校验查看权限。
func authorizeAIInsightBaseline(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	if err != nil || !canViewAIInsightBaseline(ctx) {
		c.AbortWithStatusJSON(e.ErrorMessage(e.ErrForbidden))
	}
}

func canViewAIInsightBaseline(ctx *internalhandler.Context) bool {
	if ctx == nil || ctx.UserID == "" || ctx.Resources == nil {
		return false
	}
	if ctx.Resources.IsSystemAdmin {
		return true
	}
	actions := ctx.Resources.SystemActions
	return actions != nil && actions.DataCenter != nil && (actions.DataCenter.ViewAIAssistantReport || actions.DataCenter.ViewAIReviewInsight)
}

// canEditAIInsightBaseline 与系统 AI 配置的编辑权限一致：系统管理员或具有 AI 管理编辑权限。
func canEditAIInsightBaseline(ctx *internalhandler.Context) bool {
	if ctx == nil || ctx.UserID == "" || ctx.Resources == nil {
		return false
	}
	if ctx.Resources.IsSystemAdmin {
		return true
	}
	actions := ctx.Resources.SystemActions
	return actions != nil && actions.AIManagement != nil && actions.AIManagement.Edit
}

// GetAIInsightBaseline godoc
// @Summary 获取人工基准配置
// @Description 用户须为系统管理员或具有查看 AI 助手报告、查看 AI 审查洞察任一权限。未保存过配置时返回推荐值。
// @Tags stat
// @Produce json
// @Param Authorization header string true "Bearer 用户登录令牌"
// @Success 200 {object} commonmodels.AIInsightBaseline
// @Failure 401 {object} e.ErrorResponse "登录态无效或已失效"
// @Failure 403 {object} e.ErrorResponse "缺少查看权限或登录态无效"
// @Failure 500 {object} e.ErrorResponse "配置读取失败"
// @Router /api/aslan/stat/v2/ai_insight/baseline [get]
func GetAIInsightBaseline(c *gin.Context) {
	baseline, err := service.GetAIInsightBaseline(c.Request.Context())
	if err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}
	c.JSON(http.StatusOK, baseline)
}

// GetAIInsightBaselineDefault godoc
// @Summary 获取人工基准推荐值
// @Description 权限同获取人工基准配置。返回系统推荐值，不读取已保存的配置，用于恢复推荐值。
// @Tags stat
// @Produce json
// @Param Authorization header string true "Bearer 用户登录令牌"
// @Success 200 {object} commonmodels.AIInsightBaseline
// @Failure 401 {object} e.ErrorResponse "登录态无效或已失效"
// @Failure 403 {object} e.ErrorResponse "缺少查看权限或登录态无效"
// @Router /api/aslan/stat/v2/ai_insight/baseline/default [get]
func GetAIInsightBaselineDefault(c *gin.Context) {
	c.JSON(http.StatusOK, commonmodels.DefaultAIInsightBaseline())
}

// UpdateAIInsightBaseline godoc
// @Summary 更新人工基准配置
// @Description 用户须为系统管理员或具有 AI 管理编辑权限。每次提交完整配置，整体覆盖原配置；AI 辅助后耗时不能高于完全人工耗时，所有数值不能小于 0。
// @Tags stat
// @Accept json
// @Produce json
// @Param Authorization header string true "Bearer 用户登录令牌"
// @Param body body AIInsightBaselineRequest true "完整人工基准配置"
// @Success 200
// @Failure 400 {object} e.ErrorResponse "参数错误"
// @Failure 401 {object} e.ErrorResponse "登录态无效或已失效"
// @Failure 403 {object} e.ErrorResponse "缺少编辑权限或登录态无效"
// @Failure 500 {object} e.ErrorResponse "配置保存失败"
// @Router /api/aslan/stat/v2/ai_insight/baseline [put]
func UpdateAIInsightBaseline(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	if err != nil || !canEditAIInsightBaseline(ctx) {
		c.AbortWithStatusJSON(e.ErrorMessage(e.ErrForbidden))
		return
	}

	args := new(AIInsightBaselineRequest)
	if err := c.ShouldBindJSON(args); err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(e.NewWithDesc(e.ErrInvalidParam, "人工基准配置格式不正确")))
		return
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "更新", "数据视图-AI 洞察报告", "", "", "", types.RequestBodyTypeJSON, ctx.Logger)
	if err := service.UpdateAIInsightBaseline(c.Request.Context(), args.toModel()); err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "success"})
}
