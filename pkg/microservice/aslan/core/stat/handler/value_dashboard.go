package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/service"
	internalhandler "github.com/koderover/zadig/v2/pkg/shared/handler"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/types"
)

// authorizeValueDashboard 校验查看价值大盘的权限：系统管理员或具有查看数据概览权限。
func authorizeValueDashboard(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	if err != nil || !canViewValueDashboard(ctx) {
		c.AbortWithStatusJSON(e.ErrorMessage(e.ErrForbidden))
	}
}

func canViewValueDashboard(ctx *internalhandler.Context) bool {
	if ctx == nil || ctx.UserID == "" || ctx.Resources == nil {
		return false
	}
	if ctx.Resources.IsSystemAdmin {
		return true
	}
	actions := ctx.Resources.SystemActions
	return actions != nil && actions.DataCenter != nil && actions.DataCenter.ViewOverView
}

// canEditValueDashboardConfig 复用配置效能洞察权限：系统管理员或具有配置效能洞察权限。
func canEditValueDashboardConfig(ctx *internalhandler.Context) bool {
	if ctx == nil || ctx.UserID == "" || ctx.Resources == nil {
		return false
	}
	if ctx.Resources.IsSystemAdmin {
		return true
	}
	actions := ctx.Resources.SystemActions
	return actions != nil && actions.DataCenter != nil && actions.DataCenter.EditInsightConfig
}

func parseValueYear(c *gin.Context) (int, error) {
	raw := c.Query("year")
	if raw == "" {
		return 0, e.NewWithDesc(e.ErrInvalidParam, "year 不能为空")
	}
	year, err := strconv.Atoi(raw)
	if err != nil {
		return 0, e.NewWithDesc(e.ErrInvalidParam, "year 格式不正确")
	}
	return year, nil
}

// ValueConfigRequest 使用指针区分未传字段和数值 0，所有字段都必须提交。
type ValueConfigRequest struct {
	Delivery *ValueDeliveryRequest `json:"delivery" binding:"required"`
	Incident *ValueIncidentRequest `json:"incident" binding:"required"`
	Resource *ValueResourceRequest `json:"resource" binding:"required"`
	Labor    *ValueLaborRequest    `json:"labor"    binding:"required"`
}

type ValuePairRequest struct {
	Before  *float64 `json:"before"  binding:"required"`
	Current *float64 `json:"current" binding:"required"`
}

type ValueDeliveryRequest struct {
	Build          *ValuePairRequest `json:"build"           binding:"required"`
	NonProdDeploy  *ValuePairRequest `json:"non_prod_deploy" binding:"required"`
	Test           *ValuePairRequest `json:"test"            binding:"required"`
	ReleasePrepare *ValuePairRequest `json:"release_prepare" binding:"required"`
	Approval       *ValuePairRequest `json:"approval"        binding:"required"`
	ProdDeploy     *ValuePairRequest `json:"prod_deploy"     binding:"required"`
	Change         *ValuePairRequest `json:"change"          binding:"required"`
	FirstRelease   *ValuePairRequest `json:"first_release"   binding:"required"`
}

type ValueIncidentRequest struct {
	Count *ValuePairRequest `json:"count" binding:"required"`
	Loss  *ValuePairRequest `json:"loss"  binding:"required"`
}

type ValueResourceRequest struct {
	ServiceCost *ValuePairRequest `json:"service_cost" binding:"required"`
}

type ValueLaborRequest struct {
	AnnualSalary *float64 `json:"annual_salary" binding:"required"`
}

func (p *ValuePairRequest) toModel() models.ValuePair {
	return models.ValuePair{Before: *p.Before, Current: *p.Current}
}

func (r *ValueConfigRequest) toModel() *models.ValueConfig {
	return &models.ValueConfig{
		Delivery: models.ValueDeliveryConfig{
			Build:          r.Delivery.Build.toModel(),
			NonProdDeploy:  r.Delivery.NonProdDeploy.toModel(),
			Test:           r.Delivery.Test.toModel(),
			ReleasePrepare: r.Delivery.ReleasePrepare.toModel(),
			Approval:       r.Delivery.Approval.toModel(),
			ProdDeploy:     r.Delivery.ProdDeploy.toModel(),
			Change:         r.Delivery.Change.toModel(),
			FirstRelease:   r.Delivery.FirstRelease.toModel(),
		},
		Incident: models.ValueIncidentConfig{
			Count: r.Incident.Count.toModel(),
			Loss:  r.Incident.Loss.toModel(),
		},
		Resource: models.ValueResourceConfig{
			ServiceCost: r.Resource.ServiceCost.toModel(),
		},
		Labor: models.ValueLaborConfig{AnnualSalary: *r.Labor.AnnualSalary},
	}
}

// GetValueDashboardConfig godoc
// @Summary 获取价值模型配置
// @Description 用户须为系统管理员或具有查看数据概览权限。该年保存过配置时 config 为保存的值，否则为系统默认值；default 始终为系统默认值，用于重置和恢复系统默认。
// @Tags stat
// @Produce json
// @Param Authorization header string true "Bearer 用户登录令牌"
// @Param year query int true "统计年份，不早于 2000，不晚于今年"
// @Success 200 {object} service.ValueConfigResponse
// @Failure 400 {object} e.ErrorResponse "参数错误"
// @Failure 401 {object} e.ErrorResponse "登录态无效或已失效"
// @Failure 403 {object} e.ErrorResponse "缺少查看数据概览权限或登录态无效"
// @Failure 500 {object} e.ErrorResponse "配置读取失败"
// @Router /api/aslan/stat/v2/value/config [get]
func GetValueDashboardConfig(c *gin.Context) {
	year, err := parseValueYear(c)
	if err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}

	resp, err := service.GetValueDashboardConfig(c.Request.Context(), year)
	if err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}
	c.JSON(http.StatusOK, resp)
}

// UpdateValueDashboardConfig godoc
// @Summary 保存价值模型配置
// @Description 用户须为系统管理员或具有配置效能洞察权限。每次提交完整配置，整体覆盖该年已保存的配置；所有值不能为负数，年故障次数必须为整数，研发综合年薪必须大于 0。
// @Tags stat
// @Accept json
// @Produce json
// @Param Authorization header string true "Bearer 用户登录令牌"
// @Param year query int true "统计年份，不早于 2000，不晚于今年"
// @Param body body ValueConfigRequest true "完整价值模型配置"
// @Success 200
// @Failure 400 {object} e.ErrorResponse "参数错误"
// @Failure 401 {object} e.ErrorResponse "登录态无效或已失效"
// @Failure 403 {object} e.ErrorResponse "缺少配置效能洞察权限或登录态无效"
// @Failure 500 {object} e.ErrorResponse "配置保存失败"
// @Router /api/aslan/stat/v2/value/config [put]
func UpdateValueDashboardConfig(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	if err != nil || !canEditValueDashboardConfig(ctx) {
		c.AbortWithStatusJSON(e.ErrorMessage(e.ErrForbidden))
		return
	}

	year, err := parseValueYear(c)
	if err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}

	args := new(ValueConfigRequest)
	if err := c.ShouldBindJSON(args); err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(e.NewWithDesc(e.ErrInvalidParam, "价值模型配置格式不正确，所有字段都必须填写")))
		return
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "更新", "数据视图-价值大盘配置", strconv.Itoa(year), "", "", types.RequestBodyTypeJSON, ctx.Logger)
	if err := service.UpdateValueDashboardConfig(c.Request.Context(), year, args.toModel(), ctx.UserName); err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "success"})
}

// GetValueOverview godoc
// @Summary 获取价值测算结果
// @Description 用户须为系统管理员或具有查看数据概览权限。按该年已生效的配置计算五张价值卡片，该年没有保存过配置时按系统默认值计算。
// @Tags stat
// @Produce json
// @Param Authorization header string true "Bearer 用户登录令牌"
// @Param year query int true "统计年份，不早于 2000，不晚于今年"
// @Success 200 {object} service.ValueOverview
// @Failure 400 {object} e.ErrorResponse "参数错误"
// @Failure 401 {object} e.ErrorResponse "登录态无效或已失效"
// @Failure 403 {object} e.ErrorResponse "缺少查看数据概览权限或登录态无效"
// @Failure 500 {object} e.ErrorResponse "统计数据读取失败"
// @Router /api/aslan/stat/v2/value/overview [get]
func GetValueOverview(c *gin.Context) {
	year, err := parseValueYear(c)
	if err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}

	resp, err := service.GetValueOverview(c.Request.Context(), year)
	if err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}
	c.JSON(http.StatusOK, resp)
}

// PreviewValueOverview godoc
// @Summary 预览价值测算结果
// @Description 用户须为系统管理员或具有查看数据概览权限。按传入的配置计算价值测算结果，不保存配置；body 与校验规则同保存价值模型配置。
// @Tags stat
// @Accept json
// @Produce json
// @Param Authorization header string true "Bearer 用户登录令牌"
// @Param year query int true "统计年份，不早于 2000，不晚于今年"
// @Param body body ValueConfigRequest true "完整价值模型配置"
// @Success 200 {object} service.ValueOverview
// @Failure 400 {object} e.ErrorResponse "参数错误"
// @Failure 401 {object} e.ErrorResponse "登录态无效或已失效"
// @Failure 403 {object} e.ErrorResponse "缺少查看数据概览权限或登录态无效"
// @Failure 500 {object} e.ErrorResponse "统计数据读取失败"
// @Router /api/aslan/stat/v2/value/overview/preview [post]
func PreviewValueOverview(c *gin.Context) {
	year, err := parseValueYear(c)
	if err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}

	args := new(ValueConfigRequest)
	if err := c.ShouldBindJSON(args); err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(e.NewWithDesc(e.ErrInvalidParam, "价值模型配置格式不正确，所有字段都必须填写")))
		return
	}

	resp, err := service.PreviewValueOverview(c.Request.Context(), year, args.toModel())
	if err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}
	c.JSON(http.StatusOK, resp)
}

// GetValueReleaseOverview godoc
// @Summary 获取发布概况
// @Description 用户须为系统管理员或具有查看数据概览权限。统计该年生产环境发布的次数、生产部署平均耗时（秒）和每月发布次数。发布次数为包含生产环境部署任务且执行成功的工作流次数，加上执行成功的发布计划次数，由发布计划触发的工作流不重复计算。平均耗时按该年执行成功的生产部署任务计算，包含发布计划触发的部署；没有任务时为 0。monthly 包含统计期间内的每个月，没有发布的月份为 0。
// @Tags stat
// @Produce json
// @Param Authorization header string true "Bearer 用户登录令牌"
// @Param year query int true "统计年份，不早于 2000，不晚于今年"
// @Success 200 {object} service.ValueReleaseOverview
// @Failure 400 {object} e.ErrorResponse "参数错误"
// @Failure 401 {object} e.ErrorResponse "登录态无效或已失效"
// @Failure 403 {object} e.ErrorResponse "缺少查看数据概览权限或登录态无效"
// @Failure 500 {object} e.ErrorResponse "统计数据读取失败"
// @Router /api/aslan/stat/v2/value/release [get]
func GetValueReleaseOverview(c *gin.Context) {
	year, err := parseValueYear(c)
	if err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}

	resp, err := service.GetValueReleaseOverview(c.Request.Context(), year)
	if err != nil {
		c.AbortWithStatusJSON(e.ErrorMessage(err))
		return
	}
	c.JSON(http.StatusOK, resp)
}
