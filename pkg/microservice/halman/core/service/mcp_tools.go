package service

import (
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

const (
	buildMCPName         = "zadig_build_crud"
	environmentMCPName   = "zadig_environment_crud"
	logsMCPName          = "zadig_logs_crud"
	projectMCPName       = "zadig_project_crud"
	prepareMCPName       = "zadig_workflow_runner_prepare"
	serviceConfigMCPName = "zadig_service_config_crud"
	workflowMCPName      = "zadig_workflow_crud"
)

// 本地工具声明同时决定模型可见的参数和远端允许调用的工具。
func (s *AgentService) readMCPTools() []tool.Tool {
	outputSchema := function.WithOutputSchema(&tool.Schema{})
	return []tool.Tool{
		function.NewFunctionTool(s.queryProject, outputSchema,
			function.WithName(projectMCPName),
			function.WithDescription("按项目标识只读查询项目名称、标识、部署类型和创建时间。仅知道显示名称时先用 query_catalog 的 projects 搜索。")),
		function.NewFunctionTool(s.queryEnvironment, outputSchema,
			function.WithName(environmentMCPName),
			function.WithDescription("只读查询环境和服务配置镜像。list 按项目列出可见环境，get 按 env_name（列表中的 env_key）查看服务与容器。production 必填，测试为 false，生产为 true。列出全部环境时分别查询两类。查询成功直接列出环境，count 为 0 时只说“暂无测试环境”或“暂无生产环境”。查询失败时只简述已知原因，原因不明只说查询失败，不猜测权限，不添加免责声明。对比环境时分别 get，按服务名和容器名对齐，列出完整镜像差异及单边服务，不推断 Pod 实际运行版本。未返回镜像须注明，不能当成版本一致。")),
		function.NewFunctionTool(s.queryContainerLogs, outputSchema,
			function.WithName(logsMCPName),
			function.WithDescription("只读查询测试环境指定 Pod 和容器的当前日志片段。production 必填且仅支持 false。tails 默认 100，范围 1 到 200。名称不明确时先确认，不猜测。空结果仅表示本次未取得日志，不推断运行正常或资源不存在。")),
		function.NewFunctionTool(s.queryServiceConfig, outputSchema,
			function.WithName(serviceConfigMCPName),
			function.WithDescription("只读查询项目服务配置。list 列出服务、来源、容器及配置镜像，get 按 service_name 查看 YAML 服务的模板和变量名、类型。production 必填，默认查询非生产配置用 false，生产配置暂不支持，不可用非生产结果代替。指定环境的镜像请查环境，不能从服务配置推断运行版本。查询失败不报零。")),
		function.NewFunctionTool(s.queryBuild, outputSchema,
			function.WithName(buildMCPName),
			function.WithDescription("只读查询项目构建配置。list 分页返回配置摘要和总数，get 按 build_name 查询详情。查询关联服务、模块、仓库、构建镜像或参数名时需逐项 get。未返回的字段不推断，查询失败不计为零。执行记录请查工作流任务。")),
		function.NewFunctionTool(s.prepareWorkflowRun, outputSchema,
			function.WithName(prepareMCPName),
			function.WithDescription("只读准备自定义工作流执行参数，不触发执行。查看可选及强制任务、可覆盖变量和构建仓库。job_names 仅筛选任务模板，jobs 是全部任务。结合用户指定的分支、服务和环境给出参数建议，区分预设和用户选择，标明缺项及警告。可覆盖不等于必填，不推断未返回的默认值或可用环境，不索要凭据。")),
		function.NewFunctionTool(s.queryWorkflow, outputSchema,
			function.WithName(workflowMCPName),
			function.WithDescription("只读查询工作流。list 按项目列出自定义工作流（custom）和产品工作流（product），按 type 区分。列表为空时工具会核实项目。核实失败时提示检查标识和权限，不报告数量；只有项目名称时先用 query_catalog 搜索项目。以下操作仅支持自定义工作流，均需 workflow_key：get 查看阶段和任务配置，task_list 分页查询执行历史，task_get 查看指定执行的阶段和任务状态（还需 task_id）。错误诊断使用 workflow_diagnosis。")),
	}
}
