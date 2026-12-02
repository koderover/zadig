/*
Copyright 2023 The KodeRover Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package handler

import (
	"context"
	"fmt"

	"github.com/gin-gonic/gin"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/system/service"
	internalhandler "github.com/koderover/zadig/v2/pkg/shared/handler"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/tool/llm"
	"github.com/koderover/zadig/v2/pkg/types"
)

type CreateLLMIntegrationRequest struct {
	Name         string       `json:"name"`
	ProviderName llm.Provider `json:"provider_name"`
	Protocol     llm.Protocol `json:"protocol"`
	Token        string       `json:"token"`
	BaseURL      string       `json:"base_url"`
	Model        string       `json:"model"`
	EnableProxy  bool         `json:"enable_proxy"`
	IsDefault    bool         `json:"is_default"`

	// Omit to keep the current list on update. An empty list disables explicit selection.
	ReasoningEffortOptions []string `json:"reasoning_effort_options"`
	llm.ModelParameters
}

type ValidateLLMIntegrationRequest struct {
	ID string `json:"id"`
	CreateLLMIntegrationRequest
}

// @Summary Create a llm integration
// @Description Create a llm integration
// @Description 需要 AI 能力编辑权限。
// @Tags 	system
// @Accept 	json
// @Produce json
// @Param 	body 			body 		CreateLLMIntegrationRequest 			true 	"body"
// @Success 200
// @Router /api/aslan/system/llm/integration [post]
func CreateLLMIntegration(c *gin.Context) {
	ctx, allowed := newAIManagementContext(c, true)
	if !allowed {
		return
	}
	defer internalhandler.JSONResponse(c, ctx)

	args := new(CreateLLMIntegrationRequest)
	if err := c.BindJSON(args); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc("invalid create llm Integration json args")
		return
	}

	llmProvider := convertLLMArgToModel(args)
	llmProvider.UpdatedBy = ctx.UserName
	internalhandler.InsertOperationLog(c, ctx.UserName, "", "新增", "模型管理", args.Name, args.Name, "", types.RequestBodyTypeJSON, ctx.Logger)
	ctx.RespErr = service.CreateLLMIntegration(context.TODO(), llmProvider)
}

// @Summary 验证 LLM 集成
// @Description
// @Description 需要 AI 能力编辑权限。
// @Tags 	system
// @Accept 	json
// @Produce json
// @Param 	body 			body 		ValidateLLMIntegrationRequest 			true 	"body"
// @Success 200
// @Router /api/aslan/system/llm/integration/validate [post]
func ValidateLLMIntegration(c *gin.Context) {
	ctx, allowed := newAIManagementContext(c, true)
	if !allowed {
		return
	}
	defer internalhandler.JSONResponse(c, ctx)

	args := new(ValidateLLMIntegrationRequest)
	if err := c.BindJSON(args); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc("invalid validate llm Integration json args")
		return
	}

	llmProvider := convertLLMArgToModel(&args.CreateLLMIntegrationRequest)
	llmProvider.UpdatedBy = ctx.UserName
	ctx.RespErr = service.ValidateLLMIntegration(context.TODO(), args.ID, llmProvider)
}

type GetLLMIntegrationRespone struct {
	Name    string `json:"name"`
	Token   string `json:"token"`
	BaseURL string `json:"base_url"`
}

// @Summary Get a llm integration
// @Description Get a llm integration
// @Description 需要 AI 能力查看或编辑权限。
// @Tags 	system
// @Accept 	json
// @Produce json
// @Param 	id				path		string								true	"id"
// @Success 200 		{object} 	commonmodels.LLMIntegration
// @Router /api/aslan/system/llm/integration/{id} [get]
func GetLLMIntegration(c *gin.Context) {
	ctx, allowed := newAIManagementContext(c, false)
	if !allowed {
		return
	}
	defer internalhandler.JSONResponse(c, ctx)

	id := c.Param("id")
	if len(id) == 0 {
		ctx.RespErr = e.ErrInvalidParam.AddDesc("invalid llm id")
		return
	}

	integration, err := service.GetLLMIntegration(context.TODO(), id)
	if err == nil {
		integration.ReasoningEffortOptions = integration.AvailableReasoningEffortOptions()
		if !hasAIManagementPermission(ctx, true) {
			maskLLMIntegrationTokens(integration)
		}
	}
	ctx.Resp, ctx.RespErr = integration, err
}

// @Summary List llm integrations
// @Description List llm integrations
// @Description 需要 AI 能力查看或编辑权限。
// @Tags 	system
// @Accept 	json
// @Produce json
// @Success 200 		{array} 	commonmodels.LLMIntegration
// @Router /api/aslan/system/llm/integration [get]
func ListLLMIntegration(c *gin.Context) {
	ctx, allowed := newAIManagementContext(c, false)
	if !allowed {
		return
	}
	defer internalhandler.JSONResponse(c, ctx)

	integrations, err := service.ListLLMIntegration(context.TODO())
	if err == nil {
		for _, integration := range integrations {
			integration.ReasoningEffortOptions = integration.AvailableReasoningEffortOptions()
		}
		if !hasAIManagementPermission(ctx, true) {
			maskLLMIntegrationTokens(integrations...)
		}
	}
	ctx.Resp, ctx.RespErr = integrations, err
}

// @Summary List llm integration briefs
// @Description List llm integration briefs (id and name only) for the workflow AI task selector
// @Tags 	system
// @Accept 	json
// @Produce json
// @Success 200 		{array} 	service.LLMIntegrationBrief
// @Router /api/aslan/system/llm/integrations [get]
func ListLLMIntegrationBriefs(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// the response only carries model id and name, never endpoints or
	// credentials, so any logged-in user may read it
	if !isLogin(ctx) {
		return
	}
	ctx.Resp, ctx.RespErr = service.ListLLMIntegrationBriefs(context.TODO())
}

type checkLLMIntegrationResponse struct {
	Check bool `json:"check"`
}

// @Summary Check llm integrations
// @Description Check llm integrations
// @Tags 	system
// @Accept 	json
// @Produce json
// @Success 200 		{object} 		checkLLMIntegrationResponse
// @Router /api/aslan/system/llm/integration/check [get]
func CheckLLMIntegration(c *gin.Context) {
	ctx := internalhandler.NewContext(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	resp := &checkLLMIntegrationResponse{}
	resp.Check, ctx.RespErr = service.CheckLLMIntegration(context.TODO())
	ctx.Resp = resp
}

// @Summary Update a llm integration
// @Description reasoning_effort_options 为当前模型允许的思考强度。省略时保留已保存的列表，传 [] 时清除可选项，用户侧沿用模型集成的默认强度。
// @Description 需要 AI 能力编辑权限。
// @Tags 	system
// @Accept 	json
// @Produce json
// @Param 	id				path		string							true	"id"
// @Param 	body 			body 		CreateLLMIntegrationRequest 	true 	"body"
// @Success 200
// @Router /api/aslan/system/llm/integration/{id} [put]
func UpdateLLMIntegration(c *gin.Context) {
	ctx, allowed := newAIManagementContext(c, true)
	if !allowed {
		return
	}
	defer internalhandler.JSONResponse(c, ctx)

	id := c.Param("id")
	if len(id) == 0 {
		ctx.RespErr = e.ErrInvalidParam.AddDesc("invalid llm id")
		return
	}

	args := new(CreateLLMIntegrationRequest)
	if err := c.BindJSON(args); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddDesc("invalid update llm integration json args")
		return
	}

	llmProvider := convertLLMArgToModel(args)
	llmProvider.UpdatedBy = ctx.UserName
	internalhandler.InsertOperationLog(c, ctx.UserName, "", "更新", "模型管理", c.Param("id"), c.Param("id"), "", types.RequestBodyTypeJSON, ctx.Logger)
	ctx.RespErr = service.UpdateLLMIntegration(context.TODO(), c.Param("id"), llmProvider)
}

// @Summary Delete a llm integration
// @Description Delete a llm integration
// @Description 需要 AI 能力编辑权限。
// @Tags 	system
// @Accept 	json
// @Produce json
// @Param 	id				path		string							true	"id"
// @Success 200
// @Router /api/aslan/system/llm/integration/{id} [delete]
func DeleteLLMIntegration(c *gin.Context) {
	ctx, allowed := newAIManagementContext(c, true)
	if !allowed {
		return
	}
	defer internalhandler.JSONResponse(c, ctx)

	id := c.Param("id")
	if len(id) == 0 {
		ctx.RespErr = e.ErrInvalidParam.AddDesc("invalid llm id")
		return
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "删除", "模型管理", c.Param("id"), c.Param("id"), "", types.RequestBodyTypeJSON, ctx.Logger)
	ctx.RespErr = service.DeleteLLMIntegration(context.TODO(), id)
}

func convertLLMArgToModel(args *CreateLLMIntegrationRequest) *commonmodels.LLMIntegration {
	return &commonmodels.LLMIntegration{
		Name:         args.Name,
		ProviderName: args.ProviderName,
		Protocol:     args.Protocol,
		Token:        args.Token,
		BaseURL:      args.BaseURL,
		EnableProxy:  args.EnableProxy,
		Model:        args.Model,
		IsDefault:    args.IsDefault,

		ModelParameters:        args.ModelParameters,
		ReasoningEffortOptions: args.ReasoningEffortOptions,
	}
}
