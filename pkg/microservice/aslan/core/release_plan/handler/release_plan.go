/*
 * Copyright 2023 The KodeRover Authors.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package handler

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonutil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/release_plan/service"
	internalhandler "github.com/koderover/zadig/v2/pkg/shared/handler"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
)

func GetReleasePlan(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.View {
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	ctx.Resp, ctx.RespErr = service.GetReleasePlan(c.Param("id"))
}

// @summary List Release Plan Audit Logs
// @description Return all audit logs for a release plan, newest first. Requires release plan view permission or system administrator access.
// @tags OpenAPI
// @produce json
// @Param id path string true "Release plan ID"
// @success 200 {object} service.GetReleasePlanLogsResponse
// @router /openapi/release_plan/v1/{id}/logs [get]
func GetReleasePlanLogs(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.Logger.Errorf("failed to generate authorization info for user: %s, error: %s", ctx.UserID, err)
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.View {
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	ctx.Resp, ctx.RespErr = service.GetReleasePlanLogs(c.Param("id"))
}

func GetReleasePlanCollaborationSnapshot(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.Logger.Errorf("failed to generate authorization info for user: %s, error: %s", ctx.UserID, err)
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.View {
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	ctx.Resp, ctx.RespErr = service.GetReleasePlanCollaborationSnapshot(c.Param("id"))
}

func ReleasePlanCollaborationWS(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.Logger.Errorf("failed to generate authorization info for user: %s, error: %s", ctx.UserID, err)
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.View {
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	ctx.RespErr = service.OpenReleasePlanCollaborationWS(c, ctx, c.Param("id"))
}

func CreateReleasePlan(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {

		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.Create {
		ctx.UnAuthorized = true
		return
	}

	req := new(models.ReleasePlan)
	if err := c.ShouldBindJSON(req); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc(err.Error())
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	ctx.RespErr = service.CreateReleasePlan(ctx, req, false)
}

func CopyReleasePlan(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.Create {
		ctx.UnAuthorized = true
		return
	}

	req := new(service.CopyReleasePlanArgs)
	if err := c.ShouldBindJSON(req); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc(err.Error())
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		ctx.RespErr = e.ErrInvalidParam.AddDesc("name is required")
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	ctx.RespErr = service.CopyReleasePlan(ctx, c.Param("id"), req)
}

func UpdateReleasePlan(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	req := new(service.UpdateReleasePlanArgs)
	if err := c.ShouldBindJSON(req); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc(err.Error())
		return
	}

	permitted, err := hasReleasePlanEditPermission(ctx, req.Verb)
	if err != nil {
		ctx.RespErr = err
		return
	}
	if !permitted {
		ctx.UnAuthorized = true
		return
	}

	ctx.RespErr = service.UpdateReleasePlan(ctx, c.Param("id"), req)
}

func hasReleasePlanEditPermission(ctx *internalhandler.Context, verb service.UpdateReleasePlanVerb) (bool, error) {
	if ctx.Resources.IsSystemAdmin {
		return true, nil
	}

	switch verb {
	case service.ActionUpdateName, service.ActionUpdateManager, service.ActionUpdateTimeRange,
		service.ActionUpdateScheduleExecuteTime, service.ActionUpdateDescription, service.ActionUpdateJiraSprint,
		service.ActionUpdateCustomFields:
		return ctx.Resources.SystemActions.ReleasePlan.EditMetadata, nil
	case service.ActionUpdateApproval, service.ActionDeleteApproval:
		return ctx.Resources.SystemActions.ReleasePlan.EditApproval, nil
	case service.ActionUpdateReleaseJob, service.ActionCreateReleaseJob, service.ActionDeleteReleaseJob, service.ActionReorderReleaseJob:
		return ctx.Resources.SystemActions.ReleasePlan.EditSubtasks, nil
	default:
		return false, e.ErrInvalidParam.AddDesc(fmt.Sprintf("unknown verb: %s", verb))
	}
}

func CheckReleasePlanUpdate(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.Logger.Errorf("failed to generate authorization info for user: %s, error: %s", ctx.UserID, err)
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	verb := service.UpdateReleasePlanVerb(c.Query("verb"))
	permitted, err := hasReleasePlanEditPermission(ctx, verb)
	if err != nil {
		ctx.RespErr = err
		return
	}
	if !permitted {
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	// This endpoint is called once immediately before saving, rather than polled while editing.
	versionStr := strings.TrimSpace(c.Query("version"))
	if versionStr == "" {
		ctx.RespErr = e.ErrInvalidParam.AddDesc("version is required")
		return
	}
	version, err := strconv.ParseInt(versionStr, 10, 64)
	if err != nil || version <= 0 {
		ctx.RespErr = e.ErrInvalidParam.AddDesc("version must be a positive integer")
		return
	}

	ctx.Resp, ctx.RespErr = service.CheckReleasePlanUpdate(c.Param("id"), version, verb, c.Query("section_key"))
}

func GetReleasePlanVersionDiff(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.View {
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	version, err := strconv.ParseInt(c.Param("version"), 10, 64)
	if err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc(err.Error())
		return
	}

	ctx.Resp, ctx.RespErr = service.GetReleasePlanVersionDiff(c.Param("id"), version)
}

func GetReleasePlanJobDetail(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.View {
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	ctx.Resp, ctx.RespErr = service.GetReleasePlanJobDetail(c.Request.Context(), c.Param("id"), c.Param("jobID"))
}

func DeleteReleasePlan(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.Delete {
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	ctx.RespErr = service.DeleteReleasePlan(c, ctx.UserName, c.Param("id"))
}

func ExecuteReleaseJob(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	req := new(service.ExecuteReleaseJobArgs)
	if err := c.ShouldBindJSON(req); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc(err.Error())
		return
	}

	// only release plan manager can execute release job
	// so no need to check authorization there
	ctx.RespErr = service.ExecuteReleaseJob(ctx, c.Param("id"), req, ctx.Resources.IsSystemAdmin)
}

func ScheduleExecuteReleasePlan(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	ctx.RespErr = service.ScheduleExecuteReleasePlan(ctx, c.Param("id"), c.Query("jobID"))
}

func RetryReleaseJob(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	req := new(service.RetryReleaseJobArgs)
	if err := c.ShouldBindJSON(req); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc(err.Error())
		return
	}

	ctx.RespErr = service.RetryReleaseJob(ctx, c.Param("id"), req, ctx.Resources.IsSystemAdmin)
}

func SkipReleaseJob(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	req := new(service.SkipReleaseJobArgs)
	if err := c.ShouldBindJSON(req); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc(err.Error())
		return
	}

	// only release plan manager can skip release job
	// so no need to check authorization there
	ctx.RespErr = service.SkipReleaseJob(ctx, c.Param("id"), req, ctx.Resources.IsSystemAdmin)
}

func UpdateReleaseJobStatus(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {

		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	// only release plan manager can execute release job
	// so no need to check authorization there
	ctx.RespErr = service.UpdateReleasePlanStatus(ctx, c.Param("id"), c.Param("status"), ctx.Resources.IsSystemAdmin)
}

func ApproveReleasePlan(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	req := new(service.ApproveRequest)
	if err := c.ShouldBindJSON(req); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc(err.Error())
		return
	}

	ctx.RespErr = service.ApproveReleasePlan(ctx, c.Param("id"), req)
}

// @Summary List Release Plans
// @Description List Release Plans
// @Tags 	releasePlan
// @Accept 	json
// @Produce json
// @Param 	pageNum 		query		int								true	"page num"
// @Param 	pageSize 		query		int								true	"page size"
// @Param 	type 			query		service.ListReleasePlanType 	true	"search type"
// @Param 	keyword 		query		string 							true	"search keyword, 当类型为success_time时，值应为'开始时间戳-结束时间戳'的形式"
// @Success 200 			{object} 	service.ListReleasePlanResp
// @Router /api/aslan/release_plan/v1 [get]
func ListReleasePlans(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.View {
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	opt := new(service.ListReleasePlanOption)
	if err := c.ShouldBindQuery(&opt); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc(err.Error())
		return
	}

	ctx.Resp, ctx.RespErr = service.ListReleasePlans(opt)
}

// @Summary Get Release Plan Hook Setting
// @Description Get Release Plan Hook Setting
// @Tags 	releasePlan
// @Accept 	json
// @Produce json
// @Success 200 {object} models.ReleasePlanHookSettings
// @Router /api/aslan/release_plan/v1/hook/setting [get]
func GetReleasePlanHookSetting(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	ctx.Resp, ctx.RespErr = service.GetReleasePlanHookSetting(ctx)
}

// @Summary Update Release Plan Hook Setting
// @Description Update Release Plan Hook Setting
// @Tags 	releasePlan
// @Accept 	json
// @Produce json
// @Param 	body 	body		models.ReleasePlanHookSettings 	        true	"release plan hook setting"
// @Success 200
// @Router /api/aslan/release_plan/v1/hook/setting [put]
func UpdateReleasePlanHookSetting(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.EditConfig {
		ctx.UnAuthorized = true
		return
	}

	req := new(models.ReleasePlanHookSettings)
	if err := c.ShouldBindJSON(req); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc(err.Error())
		return
	}

	ctx.RespErr = service.UpdateReleasePlanHookSetting(ctx, req)
}

func ListReleasePlanCustomFields(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}
	if err = commonutil.CheckZadigEnterpriseLicense(); err != nil {
		ctx.RespErr = err
		return
	}
	if !ctx.Resources.IsSystemAdmin && !ctx.Resources.SystemActions.ReleasePlan.View {
		ctx.UnAuthorized = true
		return
	}
	ctx.Resp, ctx.RespErr = service.ListReleasePlanCustomFields()
}

// @Summary Release Plan Hook Callback
// @Description Release Plan Hook Callback
// @Tags 	releasePlan
// @Accept 	json
// @Produce json
// @Param 	body 	body		service.ReleasePlanCallBackBody 	        true	"release plan hook callback"
// @Success 200
// @Router /api/callback/release_plan [post]
func ReleasePlanHookCallback(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	req := new(service.ReleasePlanCallBackBody)
	if err := c.ShouldBindJSON(req); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc(err.Error())
		return
	}

	ctx.RespErr = service.ReleasePlanHookCallback(ctx, req)
}

// @Summary Release Plan Swag Placeholder
// @Description Release Plan Swag Placeholder
// @Tags 	releasePlan
// @Accept 	json
// @Produce json
// @Param 	build 			body		webhooknotify.OpenAPIWorkflowBuildJobSpec 	true	"build job"
// @Param 	deploy 			body		webhooknotify.OpenAPIWorkflowDeployJobSpec 	true	"deploy job"
// @Param 	freestyle 		body		webhooknotify.OpenAPIWorkflowFreestyleJobSpec 	true	"freestyle job"
// @Param 	vm_deploy 		body		webhooknotify.OpenAPIWorkflowServiceAndVMDeploy 	true	"vm deploy job"
// @Param 	testing 		body		webhooknotify.OpenAPIWorkflowTestingJobSpec 	true	"testing job"
// @Param 	scanning 		body		webhooknotify.OpenAPIWorkflowScanningJobSpec 	true	"scanning job"
// @Param 	apollo 			body		webhooknotify.OpenAPIWorkflowApolloJobSpec 	true	"apollo job"
// @Param 	nacos 			body		webhooknotify.OpenAPIWorkflowNacosJobSpec 	true	"nacos job"
// @Param 	sql 			body		webhooknotify.OpenAPIWorkflowSQLJobSpec 	true	"sql job"
// @Param 	distribute 		body		webhooknotify.OpenAPIWorkflowDistributeImageJobSpec 	true	"distribute image job"
// @Success 200
// @Router /api/aslan/release_plan/v1/swag/placeholder [get]
func ReleasePlanSwagPlaceholder(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()
	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	err = commonutil.CheckZadigEnterpriseLicense()
	if err != nil {
		ctx.RespErr = err
		return
	}

	ctx.Resp, ctx.RespErr = service.GetReleasePlanHookSetting(ctx)
}
