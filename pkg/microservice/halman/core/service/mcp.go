package service

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/mcp"

	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
)

const workflowMCPName = "zadig_workflow_crud"

// 只将查询参数重新编码给 MCP，身份来自本轮运行。
type workflowQuery struct {
	Action   string `json:"action" jsonschema:"enum=list,enum=get,enum=task_list,enum=task_get"`
	Project  string `json:"project_key"`
	Workflow string `json:"workflow_key,omitempty"`
	View     string `json:"view_name,omitempty"`
	TaskID   int64  `json:"task_id,omitempty"`
	Page     int    `json:"pageNum,omitempty"`
	Size     int    `json:"pageSize,omitempty"`
}

type workflowMCPClient struct {
	set    *mcp.ToolSet
	remote tool.CallableTool
}

func (c *workflowMCPClient) close() {
	if c.set != nil {
		c.set.Close()
	}
}

func (s *AgentService) queryWorkflow(ctx context.Context, q workflowQuery) (any, error) {
	e, ok := ctx.Value(executionKey{}).(*execution)
	if !ok {
		return nil, fmt.Errorf("运行上下文缺失")
	}
	switch q.Action {
	case "list":
		// MCP 在传入 workflow_key 时会将列表查询改为详情查询。
		if q.Workflow != "" {
			return nil, fmt.Errorf("list 不接受 workflow_key")
		}
	case "get", "task_list", "task_get":
		if q.Workflow == "" {
			return nil, fmt.Errorf("请提供 workflow_key")
		}
		if q.Action == "task_get" && q.TaskID <= 0 {
			return nil, fmt.Errorf("请提供有效的 task_id")
		}
	default:
		return nil, fmt.Errorf("不支持该工作流操作")
	}
	if q.Project == "" {
		return nil, fmt.Errorf("请提供 project_key")
	}
	target := models.PageContext{ProjectKey: q.Project, WorkflowName: q.Workflow, TaskID: q.TaskID}
	if err := s.Platform.authorizeContext(ctx, e.Authorization, target); err != nil {
		return nil, err
	}
	client := &e.workflowMCP
	if client.set == nil {
		client.set = mcp.NewMCPToolSet(mcp.ConnectionConfig{
			Transport: "streamable",
			ServerURL: s.mcpServerURL,
			Headers:   map[string]string{"Authorization": e.Authorization},
			Timeout:   15 * time.Second,
		})
		for _, t := range client.set.Tools(ctx) {
			if t.Declaration().Name == workflowMCPName {
				client.remote = t.(tool.CallableTool)
				break
			}
		}
	}
	if client.remote == nil {
		return nil, fmt.Errorf("MCP 工作流工具不可用")
	}
	result, err := client.remote.Call(ctx, common.JSON(q))
	status, ok := result.(interface{ RetryResultError() bool })
	if err != nil || !ok || status.RetryResultError() {
		return nil, fmt.Errorf("MCP 工作流查询失败")
	}
	// tRPC ToolSet 将 MCP Content 序列化为数组，Zadig MCP 将结构化结果放在首个文本块中。
	var blocks []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(common.JSON(result), &blocks) != nil || len(blocks) != 1 {
		return nil, fmt.Errorf("MCP 工作流响应无效")
	}
	value, err := q.summary([]byte(blocks[0].Text))
	if err != nil {
		return nil, err
	}
	if err := s.recordScope(ctx, e, target); err != nil {
		return nil, err
	}
	return value, nil
}

// 只向模型返回标识、类型、时间和阶段摘要，排除变量、脚本及任务 spec。
type workflowSummary struct {
	Project  string `json:"project_key,omitempty"`
	Workflow string `json:"workflow_key"`
	Name     string `json:"workflow_name,omitempty"`
	Type     string `json:"type,omitempty"`
	TaskID   int64  `json:"task_id,omitempty"`
	Status   string `json:"status,omitempty"`
	Created  int64  `json:"create_time,omitempty"`
	Started  int64  `json:"start_time,omitempty"`
	Ended    int64  `json:"end_time,omitempty"`
	Stages   []struct {
		Name   string `json:"name"`
		Status string `json:"status,omitempty"`
		Jobs   []struct {
			Name   string `json:"name"`
			Type   string `json:"type"`
			Status string `json:"status,omitempty"`
		} `json:"jobs"`
	} `json:"stages,omitempty"`
}

func (q workflowQuery) summary(raw []byte) (any, error) {
	invalid := fmt.Errorf("工作流查询结果与目标不符")
	var value any
	switch q.Action {
	case "list":
		var list struct {
			Workflows []workflowSummary `json:"workflows"`
		}
		if json.Unmarshal(raw, &list) != nil || list.Workflows == nil {
			return nil, invalid
		}
		value = list
	case "task_list":
		var list struct {
			Total int               `json:"total"`
			Tasks []workflowSummary `json:"workflow_tasks"`
		}
		if json.Unmarshal(raw, &list) != nil || list.Tasks == nil {
			return nil, invalid
		}
		for _, task := range list.Tasks {
			if task.Project != q.Project || task.Workflow != q.Workflow {
				return nil, invalid
			}
		}
		value = list
	default:
		var detail workflowSummary
		if json.Unmarshal(raw, &detail) != nil || detail.Project != q.Project || detail.Workflow != q.Workflow || detail.TaskID != q.TaskID {
			return nil, invalid
		}
		value = detail
	}
	return safeJSON(common.JSON(value))
}
