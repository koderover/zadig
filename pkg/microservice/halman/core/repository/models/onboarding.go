package models

import (
	"encoding/json"
	"maps"
)

func IsOnboardingSkill(id string) bool {
	return id == "project_onboarding" || id == "service_onboarding"
}

type GitConfig struct {
	CodehostID int    `json:"codehost_id,omitempty" jsonschema:"description=从代码源目录查询得到的标识"`
	Owner      string `json:"owner,omitempty" jsonschema:"description=仓库组织或拥有者"`
	Namespace  string `json:"namespace,omitempty" jsonschema:"description=GitLab 多级命名空间，不是 Kubernetes namespace"`
	Repo       string `json:"repo,omitempty" jsonschema:"description=仓库名称"`
	Branch     string `json:"branch,omitempty" jsonschema:"description=分支"`
	Path       string `json:"path,omitempty" jsonschema:"description=已有 YAML 或 Chart 路径"`
	IsDir      bool   `json:"is_dir,omitempty" jsonschema:"description=是否把目录配置归为同一个服务"`
}

type ServiceInput struct {
	Name                string            `json:"name" jsonschema:"description=新建服务名不能重名；为已有服务创建构建时可仅提供名称并省略来源"`
	Source              string            `json:"source,omitempty" jsonschema:"enum=yaml_git,enum=yaml_template,enum=helm_git,enum=helm_repository,enum=helm_template,description=新建服务的配置来源；已有服务仅创建构建时省略"`
	Git                 *GitConfig        `json:"git,omitempty"`
	TemplateID          string            `json:"template_id,omitempty" jsonschema:"description=已有 YAML 模板 ID 或 Chart 模板名称"`
	Variables           map[string]string `json:"variables,omitempty" jsonschema:"description=模板定义的变量，不接受脚本或原始 YAML"`
	ChartRepo           string            `json:"chart_repo,omitempty" jsonschema:"description=Chart 仓库名称，使用 helm_repositories 返回的 repo_name，不是内部 ID"`
	ChartName           string            `json:"chart_name,omitempty" jsonschema:"description=Chart 名称，须与导入的服务名称一致"`
	ChartVersion        string            `json:"chart_version,omitempty" jsonschema:"description=从 chart_versions 查询得到的具体版本；要求最新时选该 Chart 返回列表的首项，不填写 latest"`
	ValuesGit           *GitConfig        `json:"values_git,omitempty" jsonschema:"description=可选的已有 values Git 文件来源"`
	CredentialVariables []string          `json:"credential_variables,omitempty" jsonschema:"description=由后端根据模板生成，调用时省略"`
	TemplateFingerprint string            `json:"template_fingerprint,omitempty"`
}

type BuildInput struct {
	Name                string            `json:"name,omitempty" jsonschema:"description=新构建的名称。项目初始化时省略由后端按项目标识生成；续接时沿用草稿中的名称"`
	TemplateID          string            `json:"template_id,omitempty" jsonschema:"description=已有构建模板的 ID"`
	ServiceName         string            `json:"service_name,omitempty" jsonschema:"description=兼容单组件草稿，使用 targets 时省略"`
	ServiceModule       string            `json:"service_module,omitempty" jsonschema:"description=兼容单组件草稿，使用 targets 时省略"`
	Targets             []BuildTarget     `json:"targets,omitempty" jsonschema:"description=项目初始化默认覆盖本次所有服务组件；限制范围时填写目标。修改时提交完整列表，省略时保留草稿"`
	ExcludeTargets      []BuildTarget     `json:"exclude_targets,omitempty" jsonschema:"description=仅项目初始化使用，列出用户明确不需要构建的组件，省略组件名则排除整个服务"`
	Repositories        []GitConfig       `json:"repositories,omitempty" jsonschema:"description=各目标共用的构建源码，与服务配置来源分开"`
	Variables           map[string]string `json:"variables,omitempty"`
	CredentialVariables []string          `json:"credential_variables,omitempty" jsonschema:"description=由后端根据模板生成，调用时省略"`
	TemplateFingerprint string            `json:"template_fingerprint,omitempty"`
}

type BuildTarget struct {
	ServiceName   string `json:"service_name"`
	ServiceModule string `json:"service_module,omitempty" jsonschema:"description=指定服务组件。项目初始化省略时覆盖该服务的全部组件；已有服务只有一个组件时可省略"`
}

func (b BuildInput) ComponentTargets() []BuildTarget {
	if len(b.Targets) > 0 {
		return b.Targets
	}
	return []BuildTarget{{ServiceName: b.ServiceName, ServiceModule: b.ServiceModule}}
}

type EnvironmentInput struct {
	Name       string            `json:"name,omitempty"`
	ClusterID  string            `json:"cluster_id,omitempty" jsonschema:"description=集群 ID、完整名称或本地集群，后端按权限解析"`
	Namespace  string            `json:"namespace,omitempty" jsonschema:"description=项目初始化时省略即使用系统建议的 namespace，仅在用户指定其他名称或默认名称不合法时填写"`
	RegistryID string            `json:"registry_id,omitempty" jsonschema:"description=镜像仓库 ID 或系统默认，后端按权限解析"`
	Services   []string          `json:"services,omitempty" jsonschema:"description=要部署的服务名；只创建环境不部署服务时传空列表，不自动选择全部服务"`
	Variables  map[string]string `json:"variables,omitempty"`
}

type OnboardingInput struct {
	ExpectedServiceCount int               `json:"expected_service_count,omitempty" jsonschema:"description=用户明确要求的服务总数，一到二十；只说三个服务时也必须记录，未提供时沿用草稿"`
	RemoveServices       []string          `json:"remove_services,omitempty" jsonschema:"description=仅在用户明确要求移除或替换服务时提供已有服务名；省略服务不会删除"`
	ProjectKey           string            `json:"project_key,omitempty" jsonschema:"description=项目标识，小写字母数字及短横线，最长三十二位"`
	ProjectName          string            `json:"project_name,omitempty" jsonschema:"description=新项目展示名称"`
	ProjectType          string            `json:"project_type,omitempty" jsonschema:"enum=k8s,enum=helm,description=项目部署类型"`
	Description          string            `json:"description,omitempty"`
	GroupName            string            `json:"group_name,omitempty"`
	Admins               []string          `json:"admins,omitempty" jsonschema:"description=管理员用户标识，默认当前用户"`
	Public               bool              `json:"public,omitempty" jsonschema:"description=默认私有，只有用户明确要求时才设为公开"`
	Services             []ServiceInput    `json:"services,omitempty"`
	Builds               []BuildInput      `json:"builds,omitempty" jsonschema:"description=要求构建时必须填写，缺参数也先录入构建模板。只有明确跳过构建时传空列表；续接时省略则保留草稿"`
	AddBuilds            bool              `json:"add_builds,omitempty" jsonschema:"description=已有构建草稿时，仅在用户明确要求新增构建记录时设为 true，并在 builds 填写新增项"`
	RemoveBuilds         []string          `json:"remove_builds,omitempty" jsonschema:"description=仅在用户明确要求时，按名称移除当前草稿中的构建"`
	Environment          *EnvironmentInput `json:"environment,omitempty"`
	SkipEnvironment      bool              `json:"skip_environment,omitempty" jsonschema:"description=仅在用户明确选择不创建环境时设为 true；只创建环境不部署服务时填写 environment 并将 services 设为空列表；未提供 environment 时必须先询问"`
	CreateWorkflow       bool              `json:"create_workflow,omitempty" jsonschema:"description=项目初始化默认创建工作流但不执行，仅用户明确拒绝时设为 false；服务初始化不支持，须省略或设为 false"`
	providedFields       map[string]json.RawMessage
}

// 草稿必须保存 false，工具 schema 仍允许省略开关以使用默认值。
func (a OnboardingInput) MarshalJSON() ([]byte, error) {
	type plain OnboardingInput
	var builds *[]BuildInput
	if a.Builds != nil {
		builds = &a.Builds
	}
	return json.Marshal(struct {
		plain
		Builds         *[]BuildInput `json:"builds,omitempty"`
		CreateWorkflow bool          `json:"create_workflow"`
	}{plain: plain(a), Builds: builds, CreateWorkflow: a.CreateWorkflow})
}

// 保留实际提供的字段，区分局部修改中的省略、false、空字符串及 null。
func (a *OnboardingInput) UnmarshalJSON(data []byte) error {
	type plain OnboardingInput
	var value plain
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*a = OnboardingInput(value)
	a.providedFields = fields
	return nil
}

func (a OnboardingInput) ProvidedFields() map[string]json.RawMessage {
	if a.providedFields != nil {
		return maps.Clone(a.providedFields)
	}
	data, _ := json.Marshal(a)
	var fields map[string]json.RawMessage
	json.Unmarshal(data, &fields)
	return fields
}
