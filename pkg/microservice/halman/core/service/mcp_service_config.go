package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
)

type serviceConfigQuery struct {
	Action     string `json:"action" jsonschema:"enum=list,enum=get"`
	Project    string `json:"project_key"`
	Service    string `json:"service_name,omitempty"`
	Production *bool  `json:"production"`
}

type mcpServiceConfig struct {
	Name       string `json:"service_name"`
	Type       string `json:"type"`
	Source     string `json:"source"`
	Containers []struct {
		Name  string `json:"name"`
		Image string `json:"image"`
	} `json:"containers"`
}

func (s *AgentService) queryServiceConfig(ctx context.Context, q serviceConfigQuery) (any, error) {
	e, ok := ctx.Value(executionKey{}).(*execution)
	if !ok {
		return nil, fmt.Errorf("运行上下文缺失")
	}
	if q.Project == "" || q.Production == nil {
		return nil, fmt.Errorf("请指定项目标识和服务配置类型")
	}
	if *q.Production {
		return nil, fmt.Errorf("暂不支持查询生产服务配置")
	}
	q.Service = strings.TrimSpace(q.Service)
	if q.Action != "list" && q.Action != "get" {
		return nil, fmt.Errorf("仅支持 list 和 get 查询服务配置")
	}
	if (q.Action == "get") != (q.Service != "") {
		return nil, fmt.Errorf("get 需要提供 service_name，list 请省略该字段")
	}
	scope := models.ResourceScope{PageContext: models.PageContext{ProjectKey: q.Project}}
	if q.Action == "get" {
		scope.ProjectAction = serviceViewAction
	}
	if err := s.Platform.authorizeScope(ctx, e.Authorization, scope); err != nil {
		return nil, err
	}
	raw, err := s.callReadMCP(ctx, e, serviceConfigMCPName, q)
	if err != nil {
		return nil, err
	}
	invalid := fmt.Errorf("服务配置查询结果与目标不符")
	var result any
	if q.Action == "list" {
		var list struct {
			Action     string             `json:"action"`
			Project    string             `json:"project_key"`
			Production *bool              `json:"production"`
			Services   []mcpServiceConfig `json:"services"`
		}
		if json.Unmarshal(raw, &list) != nil || list.Action != q.Action || list.Project != q.Project || list.Production == nil || *list.Production || list.Services == nil {
			return nil, invalid
		}
		for _, svc := range list.Services {
			if svc.Name == "" {
				return nil, invalid
			}
		}
		scope = models.ResourceScope{Catalog: "services"}
		result = list
	} else {
		// 详情接口不返回项目标识，仅提取服务元数据，不传递 YAML 和变量值。
		var detail struct {
			mcpServiceConfig
			Template  string `json:"template_name,omitempty"`
			Variables []struct {
				Key  string `json:"key"`
				Type string `json:"type"`
			} `json:"service_variable_kvs"`
		}
		if json.Unmarshal(raw, &detail) != nil || detail.Name != q.Service {
			return nil, invalid
		}
		result = detail
	}
	if err := s.Store.RecordResourceScope(ctx, e.User, e.Run.ID, scope); err != nil {
		return nil, err
	}
	return safeJSON(common.JSON(result))
}
