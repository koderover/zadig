package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
)

type projectGroupQuery struct {
	Action  string `json:"action" jsonschema:"enum=list,enum=get"`
	GroupID string `json:"group_id,omitempty"`
}

func (s *AgentService) queryProjectGroup(ctx context.Context, q projectGroupQuery) (any, error) {
	e, ok := ctx.Value(executionKey{}).(*execution)
	if !ok {
		return nil, fmt.Errorf("运行上下文缺失")
	}
	q.GroupID = strings.TrimSpace(q.GroupID)
	switch q.Action {
	case "list":
		if q.GroupID != "" {
			return nil, fmt.Errorf("list 不接受 group_id")
		}
	case "get":
		if q.GroupID == "" {
			return nil, fmt.Errorf("请使用 list 返回的 group_id 查询项目分组")
		}
	default:
		return nil, fmt.Errorf("仅支持 list 和 get 查询项目分组")
	}
	raw, err := s.callReadMCP(ctx, e, projectGroupMCPName, q)
	if err != nil {
		return nil, err
	}
	invalid := fmt.Errorf("项目分组查询结果与目标不符")
	var result any
	if q.Action == "list" {
		var list struct {
			Groups []struct {
				ID    string `json:"group_id"`
				Name  string `json:"group_name"`
				Count int    `json:"project_count"`
			} `json:"groups"`
		}
		if json.Unmarshal(raw, &list) != nil || list.Groups == nil {
			return nil, invalid
		}
		for _, group := range list.Groups {
			if group.ID == "" || group.Name == "" || group.Count < 0 {
				return nil, invalid
			}
		}
		result = list
	} else {
		var detail struct {
			ID       string `json:"group_id"`
			Name     string `json:"group_name"`
			Projects []struct {
				Key        string `json:"project_key"`
				Name       string `json:"project_name"`
				DeployType string `json:"deploy_type"`
			} `json:"projects"`
		}
		if json.Unmarshal(raw, &detail) != nil || !strings.EqualFold(detail.ID, q.GroupID) || detail.Name == "" || detail.Projects == nil {
			return nil, invalid
		}
		// 分组详情由 OpenAPI 按当前用户过滤，不能用可见项目数替代分组总数。
		result = map[string]any{"group_id": detail.ID, "group_name": detail.Name, "visible_projects": detail.Projects, "visible_count": len(detail.Projects)}
	}
	if err := s.Store.RecordCatalogScope(ctx, e.User, e.Run.ID, "project_groups"); err != nil {
		return nil, err
	}
	return safeJSON(common.JSON(result))
}
