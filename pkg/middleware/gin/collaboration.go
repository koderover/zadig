/*
Copyright 2022 The KodeRover Authors.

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

package gin

import (
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/collaboration/service"
	internalhandler "github.com/koderover/zadig/v2/pkg/shared/handler"
)

// TouchCollaborationVisitTime refreshes the collaboration visit time of OpenAPI callers. OpenAPI
// requests use projectKey instead of projectName, so they skip GetCollaborationNew, which refreshes
// the visit time for web requests. Failures are logged only and never block the request.
func TouchCollaborationVisitTime() gin.HandlerFunc {
	return func(c *gin.Context) {
		projectKey := c.Query("projectKey")
		if projectKey == "" || !strings.HasPrefix(c.Request.URL.Path, "/openapi/") {
			c.Next()
			return
		}
		ctx := internalhandler.NewContext(c)
		if ctx.UserID != "" {
			if err := service.TouchCollaborationVisitTime(projectKey, ctx.UserID); err != nil {
				ctx.Logger.Warnf("failed to refresh collaboration visit time of user %s in project %s, err: %s", ctx.UserID, projectKey, err)
			}
		}
		c.Next()
	}
}

func GetCollaborationNew() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := internalhandler.NewContext(c)
		defer func() { internalhandler.JSONResponse(c, ctx) }()

		projectName := c.Query("projectName")
		ifPassFilter := c.Query("ifPassFilter")
		if ifPassFilter == "true" ||
			projectName == "" ||
			c.Request.URL.Path == "/api/collaboration/collaborations/sync" ||
			strings.Contains(c.Request.URL.Path, "/estimated-values") ||
			c.Request.URL.Path == "/api/aslan/environment/rendersets/default-values" {
			c.Next()
			return
		}
		newResp, err := service.GetCollaborationNew(projectName, ctx.UserID, ctx.IdentityType, ctx.Account, ctx.Logger)
		if err != nil {
			ctx.RespErr = err
			c.Abort()
			return
		}
		if newResp == nil {
			c.Next()
			return
		}
		if newResp.IfSync {
			err := service.SyncCollaborationInstance(nil, projectName, ctx.UserID, ctx.IdentityType, ctx.Account, ctx.RequestID, ctx.Logger)
			if err != nil {
				ctx.RespErr = err
				c.Abort()
				return
			}
		}
		if len(newResp.Product) == 0 && len(newResp.Workflow) == 0 {
			c.Next()
			return
		} else {
			ctx.Resp = newResp
			c.Abort()
			return
		}
	}
}
