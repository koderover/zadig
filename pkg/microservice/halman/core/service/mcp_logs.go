package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
)

type containerLogQuery struct {
	Project    string `json:"project_key"`
	Env        string `json:"env_name"`
	Pod        string `json:"pod_name"`
	Container  string `json:"container_name"`
	Production *bool  `json:"production"`
	Tails      int    `json:"tails,omitempty"`
}

func (s *AgentService) queryContainerLogs(ctx context.Context, q containerLogQuery) (any, error) {
	e, ok := ctx.Value(executionKey{}).(*execution)
	if !ok || !modelSkillAllowed(e, "service_diagnosis") {
		return nil, fmt.Errorf("当前无法使用服务诊断")
	}
	if q.Production == nil || *q.Production {
		return nil, fmt.Errorf("指定 Pod 和容器查询日志仅支持测试环境")
	}
	if err := checkNames(q.Project, q.Env, q.Pod, q.Container); err != nil {
		return nil, err
	}
	if q.Tails == 0 {
		q.Tails = 100
	}
	if q.Tails < 1 || q.Tails > 200 {
		return nil, fmt.Errorf("日志行数应为 1 到 200")
	}
	target := models.PageContext{ProjectKey: q.Project, EnvName: q.Env}
	if err := s.Platform.authorizeContext(ctx, e.Authorization, target); err != nil {
		return nil, err
	}
	// Aslan 每条 SSE 消息包含事件名和数据，MCP 的行数限制包含事件名。
	raw, err := s.callReadMCP(ctx, e, logsMCPName, map[string]any{
		"action": "get", "project_key": q.Project, "env_name": q.Env, "pod_name": q.Pod, "container_name": q.Container,
		"tails": q.Tails, "line_limit": 2 * q.Tails,
	})
	if err != nil {
		return nil, err
	}
	var result struct {
		Project   string   `json:"project_key"`
		Env       string   `json:"env_name"`
		Pod       string   `json:"pod_name"`
		Container string   `json:"container_name"`
		Lines     []string `json:"lines"`
	}
	if json.Unmarshal(raw, &result) != nil || result.Project != q.Project || result.Env != q.Env || result.Pod != q.Pod || result.Container != q.Container || result.Lines == nil {
		return nil, fmt.Errorf("容器日志查询结果与目标不符")
	}
	lines := result.Lines[:0]
	for _, line := range result.Lines {
		if line == "event:message" {
			continue
		}
		lines = append(lines, line)
		if len(lines) == q.Tails {
			break
		}
	}
	result.Lines = lines
	if err := s.Store.RecordResourceScope(ctx, e.User, e.Run.ID, models.ResourceScope{PageContext: target}); err != nil {
		return nil, err
	}
	return safeJSON(common.JSON(result))
}
