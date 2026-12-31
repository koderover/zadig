package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
)

type buildQuery struct {
	Action  string `json:"action" jsonschema:"enum=list,enum=get"`
	Project string `json:"project_key"`
	Build   string `json:"build_name,omitempty"`
	Page    int    `json:"pageNum,omitempty"`
	Size    int    `json:"pageSize,omitempty"`
}

type mcpBuild struct {
	Project    string `json:"project_key"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	UpdateTime int64  `json:"update_time"`
	UpdateBy   string `json:"update_by"`
}

// 只保留配置摘要，排除构建脚本、参数值和凭据。
type mcpBuildDetail struct {
	mcpBuild
	Template string `json:"template_name,omitempty"`
	Services []struct {
		Name   string `json:"service_name"`
		Module string `json:"service_module"`
	} `json:"target_services"`
	Repos []struct {
		Owner  string `json:"repo_owner"`
		Name   string `json:"repo_name"`
		Branch string `json:"branch"`
	} `json:"repos"`
	Env *struct {
		Image string `json:"basic_image_label"`
	} `json:"build_env,omitempty"`
	Parameters []struct {
		Key  string `json:"key"`
		Type string `json:"type"`
	} `json:"parameters"`
}

func (s *AgentService) queryBuild(ctx context.Context, q buildQuery) (any, error) {
	e, ok := ctx.Value(executionKey{}).(*execution)
	if !ok {
		return nil, fmt.Errorf("运行上下文缺失")
	}
	q.Build = strings.TrimSpace(q.Build)
	if q.Project == "" {
		return nil, fmt.Errorf("请指定项目标识")
	}
	switch q.Action {
	case "list":
		if q.Build != "" {
			return nil, fmt.Errorf("查询单个构建配置请使用 get")
		}
	case "get":
		if q.Build == "" {
			return nil, fmt.Errorf("请提供构建名称 build_name")
		}
	default:
		return nil, fmt.Errorf("仅支持 list 和 get 查询构建配置")
	}
	scope := models.ResourceScope{PageContext: models.PageContext{ProjectKey: q.Project}}
	if q.Action == "get" {
		scope.ProjectAction = buildViewAction
	}
	if err := s.Platform.authorizeScope(ctx, e.Authorization, scope); err != nil {
		return nil, err
	}
	raw, err := s.callReadMCP(ctx, e, buildMCPName, q)
	if err != nil {
		return nil, err
	}
	invalid := fmt.Errorf("构建配置查询结果与目标不符")
	var result any
	if q.Action == "list" {
		var list struct {
			Total  *int       `json:"total"`
			Builds []mcpBuild `json:"builds"`
		}
		if json.Unmarshal(raw, &list) != nil || list.Total == nil {
			return nil, invalid
		}
		for _, b := range list.Builds {
			if b.Project != q.Project || b.Name == "" {
				return nil, invalid
			}
		}
		if list.Builds == nil {
			list.Builds = []mcpBuild{}
		}
		scope = models.ResourceScope{Catalog: "builds"}
		result = list
	} else {
		var detail mcpBuildDetail
		if json.Unmarshal(raw, &detail) != nil || detail.Project != q.Project || detail.Name != q.Build {
			return nil, invalid
		}
		result = detail
	}
	if err := s.Store.RecordResourceScope(ctx, e.User, e.Run.ID, scope); err != nil {
		return nil, err
	}
	return safeJSON(common.JSON(result))
}
