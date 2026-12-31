package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/mcp"

	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
)

const environmentMCPName = "zadig_environment_crud"
const projectMCPName = "zadig_project_crud"
const prepareMCPName = "zadig_workflow_runner_prepare"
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

type readMCPClient struct {
	set   *mcp.ToolSet
	tools map[string]tool.CallableTool
}

func (c *readMCPClient) close() {
	if c.set != nil {
		c.set.Close()
	}
}

func (s *AgentService) callReadMCP(ctx context.Context, e *execution, name string, args any) (json.RawMessage, error) {
	client := &e.readMCP
	if client.set == nil {
		client.set = mcp.NewMCPToolSet(mcp.ConnectionConfig{
			Transport: "streamable",
			ServerURL: s.mcpServerURL,
			Headers:   map[string]string{"Authorization": e.Authorization},
			Timeout:   15 * time.Second,
		})
		client.tools = make(map[string]tool.CallableTool)
		for _, t := range client.set.Tools(ctx) {
			toolName := t.Declaration().Name
			switch toolName {
			case workflowMCPName, projectMCPName, environmentMCPName, prepareMCPName:
				client.tools[toolName] = t.(tool.CallableTool)
			}
		}
	}
	remote := client.tools[name]
	if remote == nil {
		return nil, fmt.Errorf("MCP 工具 %s 不可用", name)
	}
	result, err := remote.Call(ctx, common.JSON(args))
	status, ok := result.(interface{ RetryResultError() bool })
	if err != nil || !ok {
		return nil, fmt.Errorf("MCP 查询失败")
	}
	// tRPC ToolSet 将 MCP Content 序列化为数组，Zadig MCP 将结构化结果放在首个文本块中。
	var blocks []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(common.JSON(result), &blocks) != nil || len(blocks) != 1 {
		return nil, fmt.Errorf("MCP 响应无效")
	}
	if status.RetryResultError() {
		// 旧版环境工具不支持生产查询，不能将工具能力限制归因于用户权限。
		if name == environmentMCPName && strings.Contains(blocks[0].Text, "production=true is not supported yet for environment tool") {
			return nil, fmt.Errorf("当前 MCP 版本不支持查询生产环境")
		}
		return nil, fmt.Errorf("MCP 查询失败")
	}
	return json.RawMessage(blocks[0].Text), nil
}

type projectQuery struct {
	Project string `json:"project_key"`
}

func (s *AgentService) queryProject(ctx context.Context, q projectQuery) (any, error) {
	e, ok := ctx.Value(executionKey{}).(*execution)
	if !ok {
		return nil, fmt.Errorf("运行上下文缺失")
	}
	if q.Project == "" {
		return nil, fmt.Errorf("请提供 project_key")
	}
	target := models.PageContext{ProjectKey: q.Project}
	if err := s.Platform.authorizeContext(ctx, e.Authorization, target); err != nil {
		return nil, err
	}
	value, err := s.projectDetail(ctx, e, q.Project)
	if err != nil {
		return nil, err
	}
	if err := s.recordScope(ctx, e, target); err != nil {
		return nil, err
	}
	return value, nil
}

func (s *AgentService) projectDetail(ctx context.Context, e *execution, key string) (any, error) {
	raw, err := s.callReadMCP(ctx, e, projectMCPName, map[string]string{"action": "get", "project_key": key})
	if err != nil {
		return nil, fmt.Errorf("无法核实项目，请检查项目标识、访问权限和 MCP 服务状态")
	}
	var project struct {
		Key        string `json:"project_key"`
		Name       string `json:"project_name"`
		DeployType string `json:"deploy_type"`
		Created    int64  `json:"create_time,omitempty"`
	}
	if json.Unmarshal(raw, &project) != nil || project.Key != key {
		return nil, fmt.Errorf("项目查询结果与目标不符")
	}
	return safeJSON(common.JSON(project))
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
	raw, err := s.callReadMCP(ctx, e, workflowMCPName, q)
	if err != nil {
		return nil, err
	}
	value, err := s.workflowSummary(ctx, e, q, raw)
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

func (s *AgentService) workflowSummary(ctx context.Context, e *execution, q workflowQuery, raw []byte) (any, error) {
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
		// 无效项目也可能返回空数组，只在空列表时核实项目。
		if len(list.Workflows) == 0 {
			project, err := s.projectDetail(ctx, e, q.Project)
			if err != nil {
				return nil, err
			}
			return map[string]any{"project": project, "workflows": list.Workflows, "note": "项目可访问，本次查询范围内未查到工作流，不代表项目工作流总数为零。"}, nil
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

type environmentQuery struct {
	Action     string `json:"action" jsonschema:"enum=list,enum=get"`
	Project    string `json:"project_key"`
	Env        string `json:"env_name,omitempty"`
	Production *bool  `json:"production"`
}

type mcpEnvironment struct {
	Env        string `json:"env_key"`
	Namespace  string `json:"namespace,omitempty"`
	Status     string `json:"status,omitempty"`
	Production *bool  `json:"production"`
}

func (s *AgentService) queryEnvironment(ctx context.Context, q environmentQuery) (any, error) {
	e, ok := ctx.Value(executionKey{}).(*execution)
	if !ok {
		return nil, fmt.Errorf("运行上下文缺失")
	}
	if q.Project == "" || q.Production == nil {
		return nil, fmt.Errorf("请指定项目标识和环境类型")
	}
	switch q.Action {
	case "list":
		if q.Env != "" {
			return nil, fmt.Errorf("查询单个环境请使用 get")
		}
	case "get":
		if q.Env == "" {
			return nil, fmt.Errorf("请提供环境标识 env_name")
		}
	default:
		return nil, fmt.Errorf("仅支持 list 和 get 查询环境")
	}
	target := models.PageContext{ProjectKey: q.Project, EnvName: q.Env, Production: *q.Production}
	if err := s.Platform.authorizeContext(ctx, e.Authorization, target); err != nil {
		return nil, err
	}
	raw, err := s.callReadMCP(ctx, e, environmentMCPName, q)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Action string          `json:"action"`
		Data   json.RawMessage `json:"data"`
	}
	invalid := fmt.Errorf("环境查询结果与目标不符")
	if json.Unmarshal(raw, &resp) != nil || resp.Action != q.Action {
		return nil, invalid
	}
	if q.Action == "list" {
		var list []mcpEnvironment
		if json.Unmarshal(resp.Data, &list) != nil || list == nil {
			return nil, invalid
		}
		for _, env := range list {
			if env.Env == "" || env.Production == nil || *env.Production != target.Production {
				return nil, invalid
			}
		}
		// 列表由 OpenAPI 按用户权限过滤，不在后续对话中复用目录快照。
		if err := s.Store.RecordCatalogScope(ctx, e.User, e.Run.ID, "environments"); err != nil {
			return nil, err
		}
		return safeJSON(common.JSON(map[string]any{"project_key": q.Project, "production": target.Production, "count": len(list), "environments": list}))
	}
	var detail struct {
		mcpEnvironment
		Project  string `json:"project_key"`
		Services []struct {
			Name       string `json:"service_name"`
			Status     string `json:"status,omitempty"`
			Containers []struct {
				Name  string `json:"name"`
				Image string `json:"image"`
			} `json:"containers"`
		} `json:"services"`
	}
	if json.Unmarshal(resp.Data, &detail) != nil || detail.Project != q.Project || detail.Env != q.Env || (detail.Production != nil && *detail.Production != target.Production) {
		return nil, invalid
	}
	// 详情通过不同的测试、生产接口获取，当前 OpenAPI 不回传 production。
	detail.Production = q.Production
	if err := s.recordScope(ctx, e, target); err != nil {
		return nil, err
	}
	return safeJSON(common.JSON(detail))
}

type workflowPrepareQuery struct {
	Project  string `json:"project_key"`
	Workflow string `json:"workflow_key"`
	JobNames string `json:"job_names,omitempty" jsonschema:"description=仅为指定任务生成模板，多个任务名用英文逗号分隔，省略时返回全部可选任务模板"`
}

func (s *AgentService) prepareWorkflowRun(ctx context.Context, q workflowPrepareQuery) (any, error) {
	// preset 按工作流名称读取，MCP 返回的项目标识来自请求。先用详情核实归属并记录权限范围。
	if _, err := s.queryWorkflow(ctx, workflowQuery{Action: "get", Project: q.Project, Workflow: q.Workflow}); err != nil {
		return nil, err
	}
	e := ctx.Value(executionKey{}).(*execution)
	raw, err := s.callReadMCP(ctx, e, prepareMCPName, q)
	if err != nil {
		return nil, err
	}

	// 不向模型透传 params_json、变量默认值或 recommended_flow 中的执行指令。
	var result struct {
		Project  string `json:"project_key"`
		Workflow string `json:"workflow_key"`
		Jobs     []struct {
			Name             string `json:"name"`
			Type             string `json:"type"`
			ForceRun         bool   `json:"force_run"`
			SkippedByDefault bool   `json:"skipped_by_default"`
			AdapterSupported bool   `json:"adapter_supported"`
			Hint             string `json:"hint,omitempty"`
		} `json:"jobs"`
		Params []struct {
			Name        string `json:"name"`
			Type        string `json:"type,omitempty"`
			Source      string `json:"source,omitempty"`
			Overridable bool   `json:"overridable"`
		} `json:"params"`
		Warnings []string `json:"warnings,omitempty"`
		JobsJSON string   `json:"jobs_json,omitempty"`
	}
	if json.Unmarshal(raw, &result) != nil || result.Project != q.Project || result.Workflow != q.Workflow || result.Jobs == nil || result.Params == nil {
		return nil, fmt.Errorf("工作流执行参数响应无效或与目标不符")
	}
	var templates []struct {
		Name string `json:"job_name"`
		Type string `json:"job_type"`
		Spec *struct {
			Services []struct {
				Name   string `json:"service_name"`
				Module string `json:"service_module"`
				Repos  []struct {
					Name      string `json:"repo_name"`
					Namespace string `json:"repo_namespace,omitempty"`
					Ref       *struct {
						Type string `json:"type"`
						Name string `json:"name"`
					} `json:"branchOrTag,omitempty"`
				} `json:"repos,omitempty"`
			} `json:"service_and_builds"`
		} `json:"spec,omitempty"`
	}
	if json.Unmarshal([]byte(result.JobsJSON), &templates) != nil || templates == nil {
		return nil, fmt.Errorf("工作流任务模板无效")
	}
	return safeJSON(common.JSON(map[string]any{
		"project_key": q.Project, "workflow_key": q.Workflow, "jobs": result.Jobs,
		"params": result.Params, "job_templates": templates, "warnings": result.Warnings,
	}))
}
