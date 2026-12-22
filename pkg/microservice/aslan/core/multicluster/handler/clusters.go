/*
Copyright 2021 The KodeRover Authors.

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
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/multicluster/service"
	systemservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/system/service"
	userpermission "github.com/koderover/zadig/v2/pkg/microservice/user/core/service/permission"
	"github.com/koderover/zadig/v2/pkg/setting"
	internalhandler "github.com/koderover/zadig/v2/pkg/shared/handler"
	"github.com/koderover/zadig/v2/pkg/tool/crypto"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	"github.com/koderover/zadig/v2/pkg/types"
)

func ListClusters(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	clusters, found := internalhandler.GetResourcesInHeader(c)
	if found && len(clusters) == 0 {
		ctx.Resp = []*service.K8SCluster{}
		return
	}

	projectName := c.Query("projectName")
	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if projectName == "" {
			if ctx.Resources.SystemActions == nil || ctx.Resources.SystemActions.ClusterManagement == nil ||
				!ctx.Resources.SystemActions.ClusterManagement.View {
				ctx.UnAuthorized = true
				return
			}
		} else {
			if _, ok := ctx.Resources.ProjectAuthInfo[projectName]; !ok {
				ctx.UnAuthorized = true
				return
			}
		}
	}

	resourceType := c.DefaultQuery("resourceType", "environment")
	items, err := service.ListClustersByResource(clusters, projectName, resourceType, ctx.Logger)
	if err != nil {
		ctx.RespErr = err
		return
	}
	// Only the cluster editor needs credentials. Project and workflow selectors
	// share this endpoint and must not receive plaintext or stored ciphertext.
	c.Header("Cache-Control", "no-store")
	ctx.Resp = clusterListResponse(ctx.Logger, items, projectName == "" && resourceType == "environment" && canEditClusters(ctx))
}

func canEditClusters(ctx *internalhandler.Context) bool {
	actions := ctx.Resources.SystemActions
	return ctx.Resources.IsSystemAdmin || (actions != nil && actions.ClusterManagement != nil && actions.ClusterManagement.Edit)
}

func responseKubeConfig(id, clusterType, value string, allowed bool) (string, error) {
	if !allowed || clusterType != setting.KubeConfigClusterType {
		return "", nil
	}
	return crypto.OpenKubeConfig(id, value)
}

func clusterListResponse(logger *zap.SugaredLogger, items []*service.K8SCluster, includeConfig bool) []*service.K8SCluster {
	for _, item := range items {
		// Decryption errors yield an empty field without hiding healthy clusters.
		var err error
		item.KubeConfig, err = responseKubeConfig(item.ID, item.Type, item.KubeConfig, includeConfig)
		if err != nil {
			logger.Warnf("failed to decrypt kubeconfig for cluster %s: %v", item.ID, err)
		}
	}
	return items
}

func clusterResponse(cluster *commonmodels.K8SCluster, allowed bool) (*commonmodels.K8SCluster, error) {
	if cluster == nil {
		return nil, nil
	}
	result := *cluster
	plain, err := responseKubeConfig(cluster.ID.Hex(), cluster.Type, cluster.KubeConfig, allowed)
	if err != nil {
		return nil, err
	}
	result.KubeConfig = plain
	return &result, nil
}

func writeClusterResponse(c *gin.Context, ctx *internalhandler.Context, cluster *commonmodels.K8SCluster, err error) {
	if err != nil {
		ctx.RespErr = err
		return
	}
	c.Header("Cache-Control", "no-store")
	ctx.Resp, ctx.RespErr = clusterResponse(cluster, canEditClusters(ctx))
}

func GetCluster(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if ctx.Resources.SystemActions == nil || ctx.Resources.SystemActions.ClusterManagement == nil || !ctx.Resources.SystemActions.ClusterManagement.View {
			ctx.UnAuthorized = true
			return
		}
	}

	cluster, err := service.GetCluster(c.Param("id"), ctx.Logger)
	// Authenticated service clients decrypt locally.
	if ctx.UserID == "" {
		c.Header("Cache-Control", "no-store")
		ctx.Resp, ctx.RespErr = cluster, err
		return
	}
	writeClusterResponse(c, ctx, cluster, err)
}

func CreateCluster(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Create {
			ctx.UnAuthorized = true
			return
		}
	}

	args := new(service.K8SCluster)
	if err := c.BindJSON(args); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddErr(err)
		return
	}

	if err := args.Clean(); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddErr(err)
		return
	}

	args.CreatedAt = time.Now().Unix()
	args.CreatedBy = ctx.UserName
	err = args.Validate()
	if err != nil {
		ctx.RespErr = err
		return
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "新增", "资源配置-集群管理", args.Name, args.Name, "", types.RequestBodyTypeJSON, ctx.Logger)
	cluster, err := service.CreateCluster(args, ctx.Logger)
	writeClusterResponse(c, ctx, cluster, err)
}

func UpdateCluster(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Edit {
			ctx.UnAuthorized = true
			return
		}
	}

	args := new(service.K8SCluster)
	if err := c.BindJSON(args); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddErr(err)
		log.Errorf("Failed to bind data: %s", err)
		return
	}

	if err := args.Clean(); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddErr(err)
		log.Errorf("Failed to clean args: %s", err)
		return
	}

	err = args.Validate()
	if err != nil {
		ctx.RespErr = err
		return
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "更新", "资源配置-集群管理", c.Param("id"), c.Param("id"), "", types.RequestBodyTypeJSON, ctx.Logger)
	cluster, err := service.UpdateCluster(ctx, c.Param("id"), args)
	writeClusterResponse(c, ctx, cluster, err)
}

// @Summary 添加/更新集群调度策略
// @Description
// @Tags 	cluster
// @Accept 	json
// @Produce json
// @Param 	id				path		string								true	"集群ID"
// @Param 	body 			body 		service.ScheduleStrategy			true 	"body"
// @Success 200 			{object} 	commonmodels.K8SCluster
// @Router /api/aslan/cluster/clusters/{id}/strategy [put]
func AddOrUpdateClusterStrategy(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Edit {
			ctx.UnAuthorized = true
			return
		}
	}

	args := new(service.ScheduleStrategy)
	if err := c.BindJSON(args); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddErr(err)
		log.Errorf("Failed to bind data: %s", err)
		return
	}

	err = args.Validate()
	if err != nil {
		ctx.RespErr = err
		return
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "配置", "资源配置-集群管理", fmt.Sprintf("cluster:%s strategy:%s", c.Param("id"), args.StrategyName), fmt.Sprintf("cluster:%s strategy:%s", c.Param("id"), args.StrategyName), "", types.RequestBodyTypeJSON, ctx.Logger)
	cluster, err := service.AddOrUpdateClusterStrategy(ctx, c.Param("id"), args)
	writeClusterResponse(c, ctx, cluster, err)
}

// @Summary 删除集群调度策略
// @Description
// @Tags 	cluster
// @Accept 	json
// @Produce json
// @Param 	id				path		string								true	"集群ID"
// @Param 	strategyID		query		string								true	"调度策略ID"
// @Success 200 			{object} 	commonmodels.K8SCluster
// @Router /api/aslan/cluster/clusters/{id}/strategy [delete]
func DeleteClusterStrategy(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Edit {
			ctx.UnAuthorized = true
			return
		}
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "删除", "资源配置-集群管理", fmt.Sprintf("cluster:%s strategy:%s", c.Param("id"), c.Query("strategyID")), fmt.Sprintf("cluster:%s strategy:%s", c.Param("id"), c.Query("strategyID")), "", types.RequestBodyTypeJSON, ctx.Logger)
	cluster, err := service.DeleteClusterStrategy(ctx, c.Param("id"), c.Query("strategyID"))
	writeClusterResponse(c, ctx, cluster, err)
}

// @Summary 更新集群缓存
// @Description
// @Tags 	cluster
// @Accept 	json
// @Produce json
// @Param 	id				path		string								true	"集群ID"
// @Param 	body 			body 		types.Cache							true 	"body"
// @Success 200 			{object} 	commonmodels.K8SCluster
// @Router /api/aslan/cluster/clusters/{id}/cache [put]
func UpdateClusterCache(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Edit {
			ctx.UnAuthorized = true
			return
		}
	}

	args := new(types.Cache)
	if err := c.BindJSON(args); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddErr(err)
		log.Errorf("Failed to bind data: %s", err)
		return
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "更新", "资源配置-集群管理", fmt.Sprintf("cluster:%s cache", c.Param("id")), fmt.Sprintf("cluster:%s cache", c.Param("id")), "", types.RequestBodyTypeJSON, ctx.Logger)
	cluster, err := service.UpdateClusterCache(ctx, c.Param("id"), args)
	writeClusterResponse(c, ctx, cluster, err)
}

// @Summary 更新集群共享存储
// @Description
// @Tags 	cluster
// @Accept 	json
// @Produce json
// @Param 	id				path		string								true	"集群ID"
// @Param 	body 			body 		types.ShareStorage					true 	"body"
// @Success 200 			{object} 	commonmodels.K8SCluster
// @Router /api/aslan/cluster/clusters/{id}/storage [put]
func UpdateClusterStorage(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Edit {
			ctx.UnAuthorized = true
			return
		}
	}

	args := new(types.ShareStorage)
	if err := c.BindJSON(args); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddErr(err)
		log.Errorf("Failed to bind data: %s", err)
		return
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "更新", "资源配置-集群管理", fmt.Sprintf("cluster:%s shared storage", c.Param("id")), fmt.Sprintf("cluster:%s shared storage", c.Param("id")), "", types.RequestBodyTypeJSON, ctx.Logger)
	cluster, err := service.UpdateClusterStorage(ctx, c.Param("id"), args)
	writeClusterResponse(c, ctx, cluster, err)
}

// @Summary 更新集群Dind配置
// @Description
// @Tags 	cluster
// @Accept 	json
// @Produce json
// @Param 	id				path		string								true	"集群ID"
// @Param 	body 			body 		commonmodels.DindCfg				true 	"body"
// @Success 200 			{object} 	commonmodels.K8SCluster
// @Router /api/aslan/cluster/clusters/{id}/dind [put]
func UpdateClusterDind(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Edit {
			ctx.UnAuthorized = true
			return
		}
	}

	args := new(commonmodels.DindCfg)
	if err := c.BindJSON(args); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddErr(err)
		log.Errorf("Failed to bind data: %s", err)
		return
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "更新", "资源配置-集群管理", fmt.Sprintf("cluster:%s dind", c.Param("id")), fmt.Sprintf("cluster:%s dind", c.Param("id")), "", types.RequestBodyTypeJSON, ctx.Logger)
	cluster, err := service.UpdateClusterDind(ctx, c.Param("id"), args)
	writeClusterResponse(c, ctx, cluster, err)
}

func GetDeletionInfo(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Delete {
			ctx.UnAuthorized = true
			return
		}
	}

	ctx.Resp, ctx.RespErr = service.GetClusterDeletionInfo(c.Param("id"), ctx.Logger)
}

func DeleteCluster(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Delete {
			ctx.UnAuthorized = true
			return
		}
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "删除", "资源配置-集群管理", c.Param("id"), c.Param("id"), "", types.RequestBodyTypeJSON, ctx.Logger)
	ctx.RespErr = service.DeleteCluster(ctx.UserName, c.Param("id"), ctx.Logger)
}

func GetClusterStrategyReferences(c *gin.Context) {
	ctx := internalhandler.NewContext(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	clusterID := c.Param("id")
	if strings.TrimSpace(clusterID) == "" {
		ctx.RespErr = e.ErrInvalidParam.AddDesc("invalid clusterID")
		return
	}

	ctx.Resp, ctx.RespErr = service.GetClusterStrategyReferences(clusterID, ctx.Logger)
}

func DisconnectCluster(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Edit {
			ctx.UnAuthorized = true
			return
		}
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "断开连接", "资源配置-集群管理", c.Param("id"), c.Param("id"), "", types.RequestBodyTypeJSON, ctx.Logger)
	ctx.RespErr = service.DisconnectCluster(ctx.UserName, c.Param("id"), ctx.Logger)
}

func ReconnectCluster(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Edit {
			ctx.UnAuthorized = true
			return
		}
	}

	internalhandler.InsertOperationLog(c, ctx.UserName, "", "重新连接", "资源配置-集群管理", c.Param("id"), c.Param("id"), "", types.RequestBodyTypeJSON, ctx.Logger)
	ctx.RespErr = service.ReconnectCluster(ctx.UserName, c.Param("id"), ctx.Logger)
}

// @Summary 验证集群连接
// @Description
// @Tags 	cluster
// @Accept 	json
// @Produce json
// @Param 	body 			body 		service.K8SCluster			true 	"body"
// @Success 200
// @Router /api/aslan/cluster/clusters/validate [post]
func ValidateCluster(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Edit && !ctx.Resources.SystemActions.ClusterManagement.View && !ctx.Resources.SystemActions.ClusterManagement.Create {
			ctx.UnAuthorized = true
			return
		}
	}

	args := new(service.K8SCluster)
	if err := c.BindJSON(args); err != nil {
		ctx.RespErr = e.ErrInvalidParam.AddErr(err)
		return
	}

	ctx.RespErr = service.ValidateCluster(args, ctx.Logger)
}

func ClusterConnectFromAgent(c *gin.Context) {
	c.Request.URL.Path = strings.TrimPrefix(c.Request.URL.Path, "/api/hub")
	service.ProxyAgent(c.Writer, c.Request)
	c.Abort()
}

func GetClusterYaml(hubURI string) func(*gin.Context) {
	return func(c *gin.Context) {
		ctx := internalhandler.NewContext(c)
		defer func() {
			if ctx.RespErr != nil {
				c.JSON(e.ErrorMessage(ctx.RespErr))
				c.Abort()
			}
		}()

		downloadToken := c.Query(userpermission.ClusterAgentDownloadTokenQuery)
		if downloadToken == "" {
			var err error
			ctx, err = internalhandler.NewContextWithAuthorization(c)
			if err != nil {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			if !ctx.Resources.IsSystemAdmin {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
		} else {
			valid, err := userpermission.ValidateClusterAgentDownloadToken(c.Param("id"), downloadToken)
			if err != nil || !valid {
				c.AbortWithStatus(http.StatusUnauthorized)
				return
			}
		}

		yaml, err := service.GetYaml(
			c.Param("id"),
			hubURI,
			strings.HasPrefix(c.Query("type"), "deploy"),
			ctx.Logger,
		)

		if err != nil {
			ctx.RespErr = e.ErrInvalidParam.AddErr(err)
			return
		}

		if downloadToken != "" {
			valid, err := userpermission.ConsumeClusterAgentDownloadToken(c.Param("id"), downloadToken)
			if err != nil || !valid {
				c.AbortWithStatus(http.StatusUnauthorized)
				return
			}
		}

		c.Header("Cache-Control", "no-store")
		c.Data(200, "text/plain", yaml)
		c.Abort()
	}
}

type clusterYamlDownloadTokenResponse struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expires_at"`
	Command   string `json:"command"`
}

func CreateClusterYamlDownloadToken(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}
	if !ctx.Resources.IsSystemAdmin &&
		!ctx.Resources.SystemActions.ClusterManagement.Create &&
		!ctx.Resources.SystemActions.ClusterManagement.Edit {
		ctx.UnAuthorized = true
		return
	}

	if _, err := service.GetCluster(c.Param("id"), ctx.Logger); err != nil {
		ctx.RespErr = err
		return
	}

	serverURL, err := commonservice.GetSystemServerURL()
	if err != nil {
		ctx.RespErr = err
		return
	}
	token, expiresAt, err := userpermission.NewClusterAgentDownloadToken(c.Param("id"))
	if err != nil {
		ctx.RespErr = err
		return
	}
	command := fmt.Sprintf(`kubectl apply -f "%s/api/aslan/cluster/agent/%s/agent.yaml?type=deploy&%s=%s"`,
		serverURL, c.Param("id"), userpermission.ClusterAgentDownloadTokenQuery, url.QueryEscape(token))
	ctx.Resp = &clusterYamlDownloadTokenResponse{Token: token, ExpiresAt: expiresAt, Command: command}
}

func ListRegistriesForAgent(c *gin.Context) {
	ctx := internalhandler.NewContext(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	cluster, err := service.GetClusterByAgentToken(c.GetHeader(setting.Token), ctx.Logger)
	if err != nil || cluster.Disconnected || cluster.Status == setting.Disconnected {
		ctx.UnAuthorized = true
		return
	}

	ctx.Resp, ctx.RespErr = systemservice.ListRegistriesByProject("", ctx.Logger)
}

func UpgradeAgent(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.Edit {
			ctx.UnAuthorized = true
			return
		}
	}

	ctx.RespErr = service.UpgradeAgent(c.Param("id"), ctx.Logger)
}

func CheckEphemeralContainers(c *gin.Context) {
	ctx := internalhandler.NewContext(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	ctx.Resp, ctx.RespErr = service.CheckEphemeralContainers(c, c.Query("projectName"), c.Query("envName"))
}

func GetIRSAInfo(c *gin.Context) {
	ctx, err := internalhandler.NewContextWithAuthorization(c)
	defer func() { internalhandler.JSONResponse(c, ctx) }()

	if err != nil {
		ctx.RespErr = fmt.Errorf("authorization Info Generation failed: err %s", err)
		ctx.UnAuthorized = true
		return
	}

	// authorization check
	if !ctx.Resources.IsSystemAdmin {
		if !ctx.Resources.SystemActions.ClusterManagement.View {
			ctx.UnAuthorized = true
			return
		}
	}

	ctx.Resp, ctx.RespErr = service.GetClusterIRSAInfo(c.Query("id"), ctx.Logger)
}
