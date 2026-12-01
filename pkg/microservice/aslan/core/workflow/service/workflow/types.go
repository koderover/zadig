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

package workflow

import (
	"errors"
	"fmt"
	"strings"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonmongodb "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	commontypes "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/types"
	codehostmodels "github.com/koderover/zadig/v2/pkg/microservice/systemconfig/core/codehost/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/systemconfig/core/codehost/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/tapd"
	"github.com/koderover/zadig/v2/pkg/types"
	"github.com/koderover/zadig/v2/pkg/util"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"k8s.io/apimachinery/pkg/util/sets"
)

type Workflow struct {
	Name                 string                     `json:"name"`
	DisplayName          string                     `json:"display_name"`
	ProjectName          string                     `json:"projectName"`
	Disabled             bool                       `json:"disabled"`
	UpdateTime           int64                      `json:"updateTime"`
	CreateTime           int64                      `json:"createTime"`
	UpdateBy             string                     `json:"updateBy,omitempty"`
	Schedules            *commonmodels.ScheduleCtrl `json:"schedules,omitempty"`
	SchedulerEnabled     bool                       `json:"schedulerEnabled"`
	EnabledStages        []string                   `json:"enabledStages"`
	IsFavorite           bool                       `json:"isFavorite"`
	WorkflowType         string                     `json:"workflow_type"`
	RecentTask           *TaskInfo                  `json:"recentTask"`
	RecentTasks          []*TaskInfo                `json:"recentTasks"`
	RecentSuccessfulTask *TaskInfo                  `json:"recentSuccessfulTask"`
	RecentFailedTask     *TaskInfo                  `json:"recentFailedTask"`
	AverageExecutionTime float64                    `json:"averageExecutionTime"`
	SuccessRate          float64                    `json:"successRate"`
	Description          string                     `json:"description,omitempty"`
	BaseName             string                     `json:"base_name"`
	BaseRefs             []string                   `json:"base_refs"`
	NeverRun             bool                       `json:"never_run"`
	RemarkRequired       bool                       `json:"remark_required"`
	EnableApprovalTicket bool                       `json:"enable_approval_ticket"`
	TemplateBound        bool                       `json:"template_bound"`
	TemplateName         string                     `json:"template_name,omitempty"`
}

type TaskInfo struct {
	TaskID       int64  `json:"taskID"`
	PipelineName string `json:"pipelineName,omitempty"`
	Status       string `json:"status"`
	TaskCreator  string `json:"task_creator"`
	CreateTime   int64  `json:"create_time"`
	RunningTime  int64  `json:"running_time,omitempty"`
	StartTime    int64  `json:"start_time,omitempty"`
	EndTime      int64  `json:"end_time,omitempty"`
}

type EnvStatus struct {
	EnvName    string `json:"env_name,omitempty"`
	Status     string `json:"status"`
	ErrMessage string `json:"err_message"`
}

type WorkflowCopyItem struct {
	ProjectName    string `json:"project_name"`
	Old            string `json:"old"`
	New            string `json:"new"`
	NewDisplayName string `json:"new_display_name"`
	BaseName       string `json:"base_name"`
}

type BulkCopyWorkflowArgs struct {
	Items []WorkflowCopyItem `json:"items"`
}

type workflowCreateArg struct {
	name              string
	envName           string
	buildStageEnabled bool
	dockerRegistryID  string
}

type workflowCreateArgs struct {
	productName string
	argsMap     map[string]*workflowCreateArg
}

func (args *workflowCreateArgs) addWorkflowArg(envName, dockerRegistryID string, buildStageEnabled bool) {
	wName := fmt.Sprintf("%s-workflow-%s", args.productName, envName)
	// The hosting env workflow name is not bound to the environment
	if envName == "" {
		wName = fmt.Sprintf("%s-workflow", args.productName)
	}
	if !buildStageEnabled {
		wName = fmt.Sprintf("%s-%s-workflow", args.productName, "ops")
	}
	args.argsMap[wName] = &workflowCreateArg{
		name:              wName,
		envName:           envName,
		buildStageEnabled: buildStageEnabled,
		dockerRegistryID:  dockerRegistryID,
	}
}

func (args *workflowCreateArgs) initDefaultWorkflows() {
	args.addWorkflowArg("dev", "", true)
	args.addWorkflowArg("qa", "", true)
	args.addWorkflowArg("", "", false)
}

func (args *workflowCreateArgs) clear() {
	args.argsMap = make(map[string]*workflowCreateArg)
}

type OpenAPICreateCustomWorkflowTaskArgs struct {
	WorkflowName string                         `json:"workflow_key"`
	ProjectName  string                         `json:"project_key"`
	Remark       string                         `json:"remark"`
	Params       []*CreateCustomTaskParam       `json:"parameters"`
	Inputs       []*CreateCustomTaskJobInput    `json:"inputs"`
	NotifyInputs []*CreateCustomTaskNotifyInput `json:"notify_inputs"`
}

type CreateCustomTaskNotifyInput struct {
	// 工作流配置中第几个通知，从 0 开始
	ID int `json:"id"`
	// 通知类型，支持：feishu 飞书群组通知（自定义机器人）、feishu_app 飞书群组通知（自建应用）、feishu_person 飞书成员通知、dingding 钉钉，wechat 企业微信、msteams Teams、mail 邮件
	Type setting.NotifyWebHookType `json:"type"`
	// 运行时是否启用该通知；为空时保持原有配置
	Enabled *bool `json:"enabled,omitempty"`
	// 飞书群组通知（自定义机器人）配置
	LarkHookNotificationConfig *CreateCustomTaskLarkHookNotificationConfig `json:"lark_hook_notification_config"`
	// 飞书群通知（自建应用）配置
	LarkGroupNotificationConfig *CreateCustomTaskLarkGroupNotificationConfig `json:"lark_group_notification_config"`
	// 飞书成员通知配置
	LarkPersonNotificationConfig *CreateCustomTaskLarkPersonNotificationConfig `json:"lark_person_notification_config"`
	// 钉钉通知配置
	DingDingNotificationConfig *CreateCustomTaskDingDingNotificationConfig `json:"dingding_notification_config"`
	// 企业微信通知配置
	WechatNotificationConfig *CreateCustomTaskWechatNotificationConfig `json:"wechat_notification_config"`
	// MSTeams通知配置
	MSTeamsNotificationConfig *CreateCustomTaskMSTeamsNotificationConfig `json:"msteams_notification_config"`
	// 邮件通知配置
	MailNotificationConfig *CreateCustomTaskMailNotificationConfig `json:"mail_notification_config"`
}

type CreateCustomTaskLarkUserInfo struct {
	ID string `json:"id"`
	// 支持 open_id、user_id
	IDType string `json:"id_type"`
	// 标记该成员是否为工作流执行人
	IsExecutor bool `json:"is_executor,omitempty"`
	// 标记该成员是否为当前阶段执行人
	IsStageExecutor bool `json:"is_stage_executor,omitempty"`
}

type CreateCustomTaskLarkGroupNotificationConfig struct {
	ChatID            string                         `json:"chat_id"`
	AtUsers           []CreateCustomTaskLarkUserInfo `json:"at_users"`
	DynamicRecipients []string                       `json:"dynamic_recipients"`
}

type CreateCustomTaskLarkPersonNotificationConfig struct {
	Users             []CreateCustomTaskLarkUserInfo `json:"users"`
	DynamicRecipients []string                       `json:"dynamic_recipients"`
}

type CreateCustomTaskLarkHookNotificationConfig struct {
	AtUsers           []string `json:"at_users"`
	DynamicRecipients []string `json:"dynamic_recipients"`
	IsAtAll           bool     `json:"is_at_all"`
}

type CreateCustomTaskWechatNotificationConfig struct {
	AtUsers []string `json:"at_users"`
	IsAtAll bool     `json:"is_at_all"`
}

type CreateCustomTaskDingDingNotificationConfig struct {
	AtMobiles         []string `json:"at_mobiles"`
	DynamicRecipients []string `json:"dynamic_recipients"`
	IsAtAll           bool     `json:"is_at_all"`
}

type CreateCustomTaskMSTeamsNotificationConfig struct {
	AtEmails          []string `json:"at_emails"`
	DynamicRecipients []string `json:"dynamic_recipients"`
}

type CreateCustomTaskMailNotificationConfig struct {
	UserIDs           []string             `json:"user_ids"`
	Users             []*commonmodels.User `json:"users"`
	DynamicRecipients []string             `json:"dynamic_recipients"`
}

type CreateCustomTaskParam struct {
	Name        string                   `bson:"name"          json:"name"                  yaml:"name"`
	ParamsType  config.WorkflowParamType `bson:"type"          json:"type"                  yaml:"type"`
	Value       string                   `bson:"value"         json:"value"                 yaml:"value,omitempty"`
	ChoiceValue []string                 `bson:"choice_value"  json:"choice_value"          yaml:"choice_value,omitempty"`
	Repo        *CreateCustomTaskRepoArg `bson:"repo"          json:"repo"                  yaml:"repo,omitempty"`
	FileID      string                   `bson:"file_id"       json:"file_id"               yaml:"file_id,omitempty"`
	FileName    string                   `bson:"file_name"     json:"file_name"             yaml:"file_name,omitempty"`
	FilePath    string                   `bson:"file_path"     json:"file_path"             yaml:"file_path,omitempty"`
}

type CreateCustomTaskRepoArg struct {
	CodeHostName  string `bson:"codehost_name"      json:"codehost_name"        yaml:"codehost_name"`
	RepoNamespace string `bson:"repo_namespace"     json:"repo_namespace"       yaml:"repo_namespace"`
	RepoName      string `bson:"repo_name"          json:"repo_name"            yaml:"repo_name"`
	Branch        string `bson:"branch"             json:"branch"               yaml:"branch"`
	Tag           string `bson:"tag"                json:"tag"                  yaml:"tag"`
	PRs           []int  `bson:"prs"                json:"prs"                  yaml:"prs"`
	EnableCommit  bool   `bson:"enable_commit"      json:"enable_commit"        yaml:"enable_commit"`
	CommitID      string `bson:"commit_id"          json:"commit_id"            yaml:"commit_id"`
}

type CreateCustomTaskJobInput struct {
	JobName    string         `json:"job_name"`
	JobType    config.JobType `json:"job_type"`
	Parameters interface{}    `json:"parameters"`
}

type OpenAPICreateProductWorkflowTaskArgs struct {
	WorkflowName string                     `json:"workflow_key"`
	ProjectName  string                     `json:"project_key"`
	Input        *CreateProductTaskJobInput `json:"input"`
}

func (c *OpenAPICreateProductWorkflowTaskArgs) Validate() (bool, error) {
	if c.WorkflowName == "" {
		return false, fmt.Errorf("workflowKey cannot be empty")
	}
	if c.ProjectName == "" {
		return false, fmt.Errorf("projectKey cannot be empty")
	}

	if c.Input == nil {
		return false, fmt.Errorf("input cannot be empty")
	}
	return true, nil
}

type OpenAPIBasicInfo struct {
	workflow            *commonmodels.WorkflowV4
	useProjectCodehosts bool
}

func (p *OpenAPIBasicInfo) codeHostInfoMap(repoInputs []*types.OpenAPIRepoInput) (map[string]*codehostmodels.CodeHost, error) {
	if p.useProjectCodehosts {
		return getProjectCodeHostInfoMap(repoInputs, p.workflow.Project)
	}
	return getCodeHostInfoMap(repoInputs)
}

func (p *OpenAPIBasicInfo) repositories(originalRepos []*types.Repository, repoInputs []*types.OpenAPIRepoInput) ([]*types.Repository, error) {
	if !p.useProjectCodehosts {
		return OpenAPIRepoInputToRepository(originalRepos, repoInputs)
	}
	if len(repoInputs) == 0 {
		return originalRepos, nil
	}
	codehosts, err := getProjectCodeHostInfoMap(repoInputs, p.workflow.Project)
	if err != nil {
		return nil, err
	}
	return openAPIRepoInputToRepository(originalRepos, repoInputs, codehosts, true)
}

func (p *OpenAPIBasicInfo) freestyleRepositories(originalRepos []*types.Repository, repoInputs []*types.OpenAPIRepoInput) ([]*types.Repository, error) {
	if len(repoInputs) == 0 {
		return originalRepos, nil
	}
	if p.useProjectCodehosts {
		return p.repositories(originalRepos, repoInputs)
	}
	codehosts, err := p.codeHostInfoMap(repoInputs)
	if err != nil {
		return nil, err
	}
	return openAPIFreestyleRepoInputToRepository(repoInputs, codehosts), nil
}

type CreateProductTaskJobInput struct {
	TargetEnv  string            `json:"target_env"`
	BuildArgs  WorkflowBuildArg  `json:"build"`
	DeployArgs WorkflowDeployArg `json:"deploy"`
}

type WorkflowBuildArg struct {
	Enabled     bool                             `json:"enabled"`
	ServiceList []*types.OpenAPIServiceBuildArgs `json:"service_list"`
}

type WorkflowDeployArg struct {
	Enabled     bool                 `json:"enabled"`
	Source      string               `json:"source"`
	ServiceList []*ServiceDeployArgs `json:"service_list"`
}

type CustomJobInput interface {
	UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error)
}

type PluginJobInput struct {
	KVs []*types.KV `json:"kv"`
}

func (p *PluginJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.PluginJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.PluginJobSpec")
	}
	kvMap := make(map[string]string)
	for _, kv := range p.KVs {
		kvMap[kv.Key] = kv.Value
	}

	for _, param := range newSpec.Plugin.Inputs {
		if val, ok := kvMap[param.Name]; ok {
			param.Value = val
		}
	}

	job.Spec = newSpec

	return job, nil
}

type FreestyleJobServiceInfo struct {
	ServiceName   string                    `json:"service_name"`
	ServiceModule string                    `json:"service_module"`
	RepoInfo      []*types.OpenAPIRepoInput `json:"repo_info"`
	Inputs        []*types.KV               `json:"inputs"`
}

type FreestyleJobInput struct {
	*OpenAPIBasicInfo

	// for service freestyle job
	Services []*FreestyleJobServiceInfo `json:"services"`
	// for variable-group freestyle job
	VariableGroups []*commonmodels.FreestyleVariableGroup `json:"variable_groups"`

	// for non-service freestyle job
	KVs      []*types.KV               `json:"kv"`
	RepoInfo []*types.OpenAPIRepoInput `json:"repo_info"`
}

func OpenAPIKVInputToKeyValList(originalKvs commonmodels.RuntimeKeyValList, kvInputs []*types.KV) commonmodels.RuntimeKeyValList {
	newKVs := make(commonmodels.RuntimeKeyValList, len(originalKvs))
	for i, kv := range originalKvs {
		util.DeepCopy(&newKVs[i], kv)
	}

	for _, kv := range newKVs {
		kvMap := make(map[string]*types.KV, len(kvInputs))
		for _, kv := range kvInputs {
			kvMap[kv.Key] = kv
		}

		if kvInput, ok := kvMap[kv.Key]; ok {
			kv.Value = kvInput.Value
			if kv.Type == commonmodels.MultiSelectType {
				// OpenAPI only sends Value, so keep ChoiceValue in sync for multi-select consumers.
				kv.ChoiceValue = nil
				if kvInput.Value != "" {
					kv.ChoiceValue = strings.Split(kvInput.Value, ",")
				}
			} else if kv.Type == commonmodels.FileType {
				kv.FileID = kvInput.FileID
				kv.FileName = kvInput.FileName
				kv.FilePath = kvInput.FilePath
			}
		}
	}

	return newKVs
}

func getCodeHostInfoMapByNames(codehostNames []string, projectKey string) (map[string]*codehostmodels.CodeHost, error) {
	if len(codehostNames) == 0 {
		return nil, nil
	}
	codehosts, err := mongodb.NewCodehostColl().AvailableCodeHost(projectKey)
	if err != nil {
		return nil, err
	}
	wanted := make(map[string]struct{}, len(codehostNames))
	for _, name := range codehostNames {
		wanted[name] = struct{}{}
	}
	result := make(map[string]*codehostmodels.CodeHost, len(wanted))
	for _, codehost := range codehosts {
		if _, ok := wanted[codehost.Alias]; !ok {
			continue
		}
		if _, ok := result[codehost.Alias]; ok {
			return nil, fmt.Errorf("multiple code hosts named %s are available in project %s", codehost.Alias, projectKey)
		}
		result[codehost.Alias] = codehost
	}
	for name := range wanted {
		if _, ok := result[name]; !ok {
			return nil, errors.New("failed to find code host with name:" + name)
		}
	}
	return result, nil
}

func validateOpenAPIRepositoryRef(branch, tag string, pr int, prs []int, enableCommit bool, commitID string) error {
	if pr < 0 {
		return errors.New("pull request ID cannot be negative")
	}
	for _, id := range prs {
		if id <= 0 {
			return errors.New("pull request IDs must be greater than zero")
		}
	}

	if pr > 0 && len(prs) > 0 {
		return errors.New("pr and prs cannot be specified together")
	}
	if (pr > 0 || len(prs) > 0) && branch == "" {
		return errors.New("branch is required when pull request IDs are specified")
	}
	if enableCommit != (commitID != "") {
		return errors.New("enable_commit and commit_id must be specified together")
	}

	modeCount := 0
	if branch != "" || pr > 0 || len(prs) > 0 {
		modeCount++
	}
	if tag != "" {
		modeCount++
	}
	if enableCommit {
		modeCount++
	}
	if modeCount != 1 {
		return errors.New("branch, tag, pull request and commit modes are mutually exclusive")
	}
	return nil
}

func normalizeOpenAPIRepositoryInput(input *types.OpenAPIRepoInput) error {
	if input.PR <= 0 {
		return nil
	}
	if len(input.PRs) > 0 {
		return errors.New("pr and prs cannot be specified together")
	}
	input.PRs = []int{input.PR}
	input.PR = 0
	return nil
}

func updateOpenAPIRepositoryRef(repo *types.Repository, branch, tag string, pr int, prs []int, enableCommit bool, commitID string) {
	repo.Branch = branch
	repo.Tag = tag
	repo.PR = pr
	repo.PRs = prs
	repo.EnableCommit = enableCommit
	repo.CommitID = commitID
	repo.MergeBranches = nil
	repo.TargetBranch = ""
	repo.CheckoutRef = ""
}

// clearWorkflowRepoCommitIDs drops commit_id saved in a workflow definition; it is never a default.
func clearWorkflowRepoCommitIDs(workflow *commonmodels.WorkflowV4) {
	for _, param := range workflow.Params {
		if param != nil && param.Repo != nil {
			param.Repo.CommitID = ""
		}
	}
	for _, stage := range workflow.Stages {
		if stage == nil {
			continue
		}
		for _, job := range stage.Jobs {
			if job != nil {
				clearRepoCommitIDs(job.Spec)
			}
		}
	}
}

func clearRepoCommitIDs(value interface{}) {
	switch value := value.(type) {
	case map[string]interface{}:
		clearRepoCommitIDsInMap(value)
	case primitive.M:
		clearRepoCommitIDsInMap(value)
	case []interface{}:
		for _, child := range value {
			clearRepoCommitIDs(child)
		}
	case primitive.A:
		for _, child := range value {
			clearRepoCommitIDs(child)
		}
	}
}

func clearRepoCommitIDsInMap(value map[string]interface{}) {
	_, isRepo := value["enable_commit"]
	if _, ok := value["commit_id"]; ok && isRepo {
		value["commit_id"] = ""
	}
	for _, child := range value {
		clearRepoCommitIDs(child)
	}
}

func getCodeHostInfoMap(repoInputs []*types.OpenAPIRepoInput) (map[string]*codehostmodels.CodeHost, error) {
	repoInfoMap := make(map[string]*codehostmodels.CodeHost)
	for _, inputRepo := range repoInputs {
		if _, exists := repoInfoMap[inputRepo.CodeHostName]; exists {
			continue
		}
		repoInfo, err := mongodb.NewCodehostColl().GetSystemCodeHostByAlias(inputRepo.CodeHostName)
		if err != nil {
			return nil, errors.New("failed to find code host with name:" + inputRepo.CodeHostName)
		}
		repoInfoMap[inputRepo.CodeHostName] = repoInfo
	}
	return repoInfoMap, nil
}

func getProjectCodeHostInfoMap(repoInputs []*types.OpenAPIRepoInput, projectKey string) (map[string]*codehostmodels.CodeHost, error) {
	codehostNames := make([]string, 0, len(repoInputs))
	for i, inputRepo := range repoInputs {
		if inputRepo == nil {
			return nil, fmt.Errorf("repo_info[%d] cannot be empty", i)
		}
		codehostNames = append(codehostNames, inputRepo.CodeHostName)
	}
	result, err := getCodeHostInfoMapByNames(codehostNames, projectKey)
	if err != nil {
		return nil, err
	}
	for _, inputRepo := range repoInputs {
		if result[inputRepo.CodeHostName].Type != "perforce" {
			if err := normalizeOpenAPIRepositoryInput(inputRepo); err != nil {
				return nil, err
			}
			if strings.TrimSpace(inputRepo.RepoNamespace) == "" || strings.TrimSpace(inputRepo.RepoName) == "" {
				return nil, errors.New("repo_namespace and repo_name are required")
			}
			if err := validateOpenAPIRepositoryRef(inputRepo.Branch, inputRepo.Tag, inputRepo.PR, inputRepo.PRs, inputRepo.EnableCommit, inputRepo.CommitID); err != nil {
				return nil, fmt.Errorf("invalid repository %s/%s: %w", inputRepo.RepoNamespace, inputRepo.RepoName, err)
			}
		}
	}
	return result, nil
}

func OpenAPIRepoInputToRepository(originalRepos []*types.Repository, repoInpus []*types.OpenAPIRepoInput) ([]*types.Repository, error) {
	if len(repoInpus) == 0 {
		return originalRepos, nil
	}

	// 批量获取并缓存 CodeHost 信息，避免重复查询
	repoInfoMap, err := getCodeHostInfoMap(repoInpus)
	if err != nil {
		return nil, err
	}

	return openAPIRepoInputToRepository(originalRepos, repoInpus, repoInfoMap, false)
}

func openAPIRepoInputToRepository(originalRepos []*types.Repository, repoInpus []*types.OpenAPIRepoInput, repoInfoMap map[string]*codehostmodels.CodeHost, projectScoped bool) ([]*types.Repository, error) {
	newRepo := make([]*types.Repository, 0)
	matched := make([]bool, len(repoInpus))

	for _, repo := range originalRepos {
		for i, inputRepo := range repoInpus {
			repoInfo := repoInfoMap[inputRepo.CodeHostName]
			if repo.CodehostID != repoInfo.ID {
				continue
			}

			if repoInfo.Type != "perforce" {
				if repo.GetRepoNamespace() == inputRepo.RepoNamespace && repo.RepoName == inputRepo.RepoName {
					if projectScoped {
						updateOpenAPIRepositoryRef(repo, inputRepo.Branch, inputRepo.Tag, inputRepo.PR, inputRepo.PRs, inputRepo.EnableCommit, inputRepo.CommitID)
					} else {
						// Release-plan and standalone testing APIs retain their existing override semantics.
						repo.Branch = inputRepo.Branch
						repo.Tag = inputRepo.Tag
						repo.PR = inputRepo.PR
						repo.PRs = inputRepo.PRs
						repo.EnableCommit = inputRepo.EnableCommit
						repo.CommitID = inputRepo.CommitID
					}
					newRepo = append(newRepo, repo)
					matched[i] = true
				}
			} else {
				var depotType string
				if inputRepo.Stream != "" {
					depotType = "stream"
				} else {
					depotType = "local"
				}
				newRepo = append(newRepo, &types.Repository{
					Source:       repoInfo.Type,
					CodehostID:   repoInfo.ID,
					Username:     repoInfo.Username,
					Password:     repoInfo.Password,
					PerforceHost: repoInfo.P4Host,
					PerforcePort: repoInfo.P4Port,
					DepotType:    depotType,
					Stream:       inputRepo.Stream,
					ViewMapping:  inputRepo.ViewMapping,
					ChangeListID: inputRepo.ChangelistID,
					ShelveID:     inputRepo.ShelveID,
				})
				matched[i] = true
			}
		}
	}
	for i, ok := range matched {
		if !ok && projectScoped {
			inputRepo := repoInpus[i]
			return nil, fmt.Errorf("repository %s/%s from codehost %s not found in job", inputRepo.RepoNamespace, inputRepo.RepoName, inputRepo.CodeHostName)
		}
	}

	return newRepo, nil
}

func openAPIFreestyleRepoInputToRepository(repoInpus []*types.OpenAPIRepoInput, repoInfoMap map[string]*codehostmodels.CodeHost) []*types.Repository {
	newRepo := make([]*types.Repository, 0)
	for _, inputRepo := range repoInpus {
		repoInfo := repoInfoMap[inputRepo.CodeHostName]

		if repoInfo.Type != "perforce" {
			remoteName := inputRepo.RemoteName
			if remoteName == "" {
				remoteName = "origin"
			}
			newRepo = append(newRepo, &types.Repository{
				Source:        repoInfo.Type,
				RepoOwner:     inputRepo.RepoNamespace,
				RepoNamespace: inputRepo.RepoNamespace,
				RepoName:      inputRepo.RepoName,
				Branch:        inputRepo.Branch,
				PR:            inputRepo.PR,
				PRs:           inputRepo.PRs,
				EnableCommit:  inputRepo.EnableCommit,
				CommitID:      inputRepo.CommitID,
				CodehostID:    repoInfo.ID,
				RemoteName:    remoteName,
				CheckoutPath:  inputRepo.CheckoutPath,
				SubModules:    inputRepo.SubModules,
			})
		} else {
			var depotType string
			if inputRepo.Stream != "" {
				depotType = "stream"
			} else {
				depotType = "local"
			}
			newRepo = append(newRepo, &types.Repository{
				Source:       repoInfo.Type,
				CodehostID:   repoInfo.ID,
				Username:     repoInfo.Username,
				Password:     repoInfo.Password,
				PerforceHost: repoInfo.P4Host,
				PerforcePort: repoInfo.P4Port,
				DepotType:    depotType,
				Stream:       inputRepo.Stream,
				ViewMapping:  inputRepo.ViewMapping,
				ChangeListID: inputRepo.ChangelistID,
				ShelveID:     inputRepo.ShelveID,
			})
		}
	}

	return newRepo
}

func (p *FreestyleJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.FreestyleJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.FreestyleJobSpec")
	}
	if p.useProjectCodehosts && newSpec.FreestyleJobType == config.ServiceFreeStyleJobType {
		for _, service := range p.Services {
			if service == nil {
				return nil, errors.New("services contains an empty target")
			}
		}
	}

	if newSpec.FreestyleJobType == config.ServiceFreeStyleJobType {
		if newSpec.ServiceSource == config.SourceFromJob {
			err := p.getReferredJobTargets(newSpec)
			if err != nil {
				return nil, err
			}
		} else {
			services := make([]*commonmodels.FreeStyleServiceInfo, 0)
			for _, service := range p.Services {
				newRepos, err := p.freestyleRepositories(newSpec.Repos, service.RepoInfo)
				if err != nil {
					return nil, err
				}
				newKvs := OpenAPIKVInputToKeyValList(newSpec.Envs, service.Inputs)
				services = append(services, &commonmodels.FreeStyleServiceInfo{
					ServiceWithModule: commonmodels.ServiceWithModule{
						ServiceName:   service.ServiceName,
						ServiceModule: service.ServiceModule,
					},
					Repos:   newRepos,
					KeyVals: newKvs,
				})
			}
			newSpec.Services = services
		}
		if p.useProjectCodehosts {
			configured := make(map[string]bool, len(newSpec.Services))
			for _, service := range newSpec.Services {
				configured[service.GetKey()] = true
			}
			if newSpec.ServiceSource != config.SourceFromJob {
				configured = make(map[string]bool, len(newSpec.DefaultServices))
				for _, service := range newSpec.DefaultServices {
					configured[service.GetKey()] = true
				}
			}
			for _, service := range p.Services {
				if !configured[service.ServiceName+"-"+service.ServiceModule] {
					return nil, errors.New("services contains a target not configured in freestyle job")
				}
			}
		}
	} else if newSpec.FreestyleJobType == config.VariableGroupFreeStyleJobType {
		newSpec.VariableGroups = p.VariableGroups
	} else if newSpec.FreestyleJobType == config.NormalFreeStyleJobType {
		newSpec.Envs = OpenAPIKVInputToKeyValList(newSpec.Envs, p.KVs)

		newRepos, err := p.freestyleRepositories(newSpec.Repos, p.RepoInfo)
		if err != nil {
			return nil, err
		}
		newSpec.Repos = newRepos
	} else {
		return nil, fmt.Errorf("freestyle job type %s not supported", newSpec.FreestyleJobType)
	}

	job.Spec = newSpec

	return job, nil
}

func (p *FreestyleJobInput) getReferredJobTargets(jobSpec *commonmodels.FreestyleJobSpec) error {
	if jobSpec.ServiceSource != config.SourceFromJob || jobSpec.FreestyleJobType != config.ServiceFreeStyleJobType {
		return nil
	}

	serviceInputMap := make(map[string]*FreestyleJobServiceInfo)
	for _, service := range p.Services {
		serviceInputMap[service.ServiceName+"-"+service.ServiceModule] = service
	}

	for _, stage := range p.workflow.Stages {
		for _, referredJob := range stage.Jobs {
			if referredJob.Name != jobSpec.JobName {
				continue
			}

			if referredJob.JobType == config.JobZadigBuild {
				buildSpec := &commonmodels.ZadigBuildJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, buildSpec); err != nil {
					return err
				}

				serviceTargets := make([]*commonmodels.FreeStyleServiceInfo, 0)
				for _, build := range buildSpec.ServiceAndBuilds {
					target := &commonmodels.FreeStyleServiceInfo{
						ServiceWithModule: commonmodels.ServiceWithModule{
							ServiceName:   build.ServiceName,
							ServiceModule: build.ServiceModule,
						},
					}

					if _, ok := serviceInputMap[target.GetKey()]; ok {
						newRepos, err := p.freestyleRepositories(jobSpec.Repos, serviceInputMap[target.GetKey()].RepoInfo)
						if err != nil {
							return err
						}
						target.Repos = newRepos

						target.KeyVals = OpenAPIKVInputToKeyValList(jobSpec.Envs, serviceInputMap[target.GetKey()].Inputs)
					}

					serviceTargets = append(serviceTargets, target)
				}

				jobSpec.Services = serviceTargets
				return nil
			}

			if referredJob.JobType == config.JobZadigTesting {
				testingSpec := &commonmodels.ZadigTestingJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, testingSpec); err != nil {
					return err
				}

				serviceTargets := make([]*commonmodels.FreeStyleServiceInfo, 0)
				for _, testing := range testingSpec.ServiceAndTests {
					target := &commonmodels.FreeStyleServiceInfo{
						ServiceWithModule: commonmodels.ServiceWithModule{
							ServiceName:   testing.ServiceName,
							ServiceModule: testing.ServiceModule,
						},
					}

					if _, ok := serviceInputMap[target.GetKey()]; ok {
						newRepos, err := p.freestyleRepositories(jobSpec.Repos, serviceInputMap[target.GetKey()].RepoInfo)
						if err != nil {
							return err
						}
						target.Repos = newRepos

						target.KeyVals = OpenAPIKVInputToKeyValList(jobSpec.Envs, serviceInputMap[target.GetKey()].Inputs)
					}

					serviceTargets = append(serviceTargets, target)
				}

				jobSpec.Services = serviceTargets
				return nil
			}

			if referredJob.JobType == config.JobZadigScanning {
				scanningSpec := &commonmodels.ZadigScanningJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, scanningSpec); err != nil {
					return err
				}

				serviceTargets := make([]*commonmodels.FreeStyleServiceInfo, 0)
				for _, scanning := range scanningSpec.ServiceAndScannings {
					target := &commonmodels.FreeStyleServiceInfo{
						ServiceWithModule: commonmodels.ServiceWithModule{
							ServiceName:   scanning.ServiceName,
							ServiceModule: scanning.ServiceModule,
						},
					}

					if _, ok := serviceInputMap[target.GetKey()]; ok {
						newRepos, err := p.freestyleRepositories(jobSpec.Repos, serviceInputMap[target.GetKey()].RepoInfo)
						if err != nil {
							return err
						}
						target.Repos = newRepos

						target.KeyVals = OpenAPIKVInputToKeyValList(jobSpec.Envs, serviceInputMap[target.GetKey()].Inputs)
					}

					serviceTargets = append(serviceTargets, target)
				}

				jobSpec.Services = serviceTargets
				return nil
			}

			if referredJob.JobType == config.JobFreestyle {
				freestyleSpec := &commonmodels.FreestyleJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, freestyleSpec); err != nil {
					return err
				}

				serviceTargets := make([]*commonmodels.FreeStyleServiceInfo, 0)
				for _, service := range freestyleSpec.Services {
					target := &commonmodels.FreeStyleServiceInfo{
						ServiceWithModule: commonmodels.ServiceWithModule{
							ServiceName:   service.ServiceName,
							ServiceModule: service.ServiceModule,
						},
					}

					if _, ok := serviceInputMap[target.GetKey()]; ok {
						newRepos, err := p.freestyleRepositories(jobSpec.Repos, serviceInputMap[target.GetKey()].RepoInfo)
						if err != nil {
							return err
						}
						target.Repos = newRepos

						target.KeyVals = OpenAPIKVInputToKeyValList(jobSpec.Envs, serviceInputMap[target.GetKey()].Inputs)
					}

					serviceTargets = append(serviceTargets, target)
				}

				jobSpec.Services = serviceTargets
				return nil
			}
		}
	}
	return fmt.Errorf("FreeStyleJob: refered job %s not found", jobSpec.JobName)
}

type ZadigBuildJobInput struct {
	*OpenAPIBasicInfo

	Registry    string                           `json:"registry"`
	ServiceList []*types.OpenAPIServiceBuildArgs `json:"service_list"`
}

func (p *ZadigBuildJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.ZadigBuildJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.ZadigBuildJobSpec")
	}
	if p.useProjectCodehosts {
		configured := make(map[string]bool, len(newSpec.ServiceAndBuildsOptions))
		for _, service := range newSpec.ServiceAndBuildsOptions {
			configured[service.GetKey()] = true
		}
		for _, service := range p.ServiceList {
			if service == nil || !configured[service.ServiceName+"-"+service.ServiceModule] {
				return nil, errors.New("service_list contains a target not configured in build job")
			}
		}
	}

	// first convert registry name into registry id
	registryList, err := commonrepo.NewRegistryNamespaceColl().FindAll(&commonrepo.FindRegOps{})
	if err != nil {
		return nil, errors.New("failed to list registries")
	}

	regID := ""
	for _, registry := range registryList {
		regName := fmt.Sprintf("%s/%s", registry.RegAddr, registry.Namespace)
		if regName == p.Registry {
			regID = registry.ID.Hex()
			break
		}
	}
	if regID == "" {
		return nil, errors.New("didn't find the specified image registry")
	}

	// set the id to the spec
	newSpec.DockerRegistryID = regID

	buildSvcList := make([]*commonmodels.ServiceAndBuild, 0)
	for _, svcBuild := range newSpec.ServiceAndBuildsOptions {
		for _, inputSvc := range p.ServiceList {
			// if the service & service module match, we do the update logic
			if inputSvc.ServiceName == svcBuild.ServiceName && inputSvc.ServiceModule == svcBuild.ServiceModule {
				repoInfoMap, err := p.codeHostInfoMap(inputSvc.RepoInfo)
				if err != nil {
					return nil, err
				}
				// update build repo info with input build info
				for _, inputRepo := range inputSvc.RepoInfo {
					repoInfo := repoInfoMap[inputRepo.CodeHostName]

					matched := false
					for _, buildRepo := range svcBuild.Repos {
						repoNamespace := buildRepo.RepoNamespace
						if p.useProjectCodehosts {
							repoNamespace = buildRepo.GetRepoNamespace()
						}
						if buildRepo.CodehostID != repoInfo.ID || repoNamespace != inputRepo.RepoNamespace || buildRepo.RepoName != inputRepo.RepoName {
							continue
						}
						if !p.useProjectCodehosts {
							buildRepo.Branch = inputRepo.Branch
							buildRepo.PR = inputRepo.PR
							buildRepo.PRs = inputRepo.PRs
							buildRepo.EnableCommit = inputRepo.EnableCommit
							buildRepo.CommitID = inputRepo.CommitID
						} else {
							updateOpenAPIRepositoryRef(buildRepo, inputRepo.Branch, inputRepo.Tag, inputRepo.PR, inputRepo.PRs, inputRepo.EnableCommit, inputRepo.CommitID)
						}
						matched = true
						break
					}
					if !matched && p.useProjectCodehosts {
						return nil, fmt.Errorf("repository %s/%s from codehost %s not found in build", inputRepo.RepoNamespace, inputRepo.RepoName, inputRepo.CodeHostName)
					}
				}

				// update the build kv
				kvMap := make(map[string]string)
				for _, kv := range inputSvc.Inputs {
					kvMap[kv.Key] = kv.Value
				}

				for _, buildParam := range svcBuild.KeyVals {
					if val, ok := kvMap[buildParam.Key]; ok {
						buildParam.Value = val
					}
				}

				buildSvcList = append(buildSvcList, svcBuild)
			}
		}
	}

	newSpec.ServiceAndBuilds = buildSvcList
	job.Spec = newSpec

	return job, nil
}

type ZadigDeployJobInput struct {
	EnvName     string               `json:"env_name"` // required
	ServiceList []*ServiceDeployArgs `json:"service_list"`
}

type ServiceDeployArgs struct {
	ServiceModule      string                          `json:"service_module"`
	ServiceName        string                          `json:"service_name"`
	ImageName          string                          `json:"image_name"`
	UpdateConfig       bool                            `json:"update_config"`
	VariableKVs        []*commontypes.RenderVariableKV `json:"variable_kvs"`
	OverrideKVs        string                          `json:"override_kvs"`
	VariableYaml       string                          `json:"variable_yaml"`
	ValueMergeStrategy config.ValueMergeStrategy       `json:"value_merge_strategy,omitempty"`
}

func (p *ZadigDeployJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.ZadigDeployJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.ZadigDeployJobSpec")
	}

	newSpec.Env = p.EnvName
	newSpec.Services = make([]*commonmodels.DeployServiceInfo, 0)
	serviceMap := map[string]*commonmodels.DeployServiceInfo{}
	for _, inputSvc := range p.ServiceList {
		if service, ok := serviceMap[inputSvc.ServiceName]; ok {
			service.Modules = append(service.Modules, &commonmodels.DeployModuleInfo{
				Image:         inputSvc.ImageName,
				ServiceModule: inputSvc.ServiceModule,
			})
			service.ValueMergeStrategy = inputSvc.ValueMergeStrategy
		} else {
			basicInfo := commonmodels.DeployBasicInfo{
				ServiceName:  inputSvc.ServiceName,
				UpdateConfig: inputSvc.UpdateConfig,
				Modules: append([]*commonmodels.DeployModuleInfo{}, &commonmodels.DeployModuleInfo{
					Image:         inputSvc.ImageName,
					ServiceModule: inputSvc.ServiceModule,
				}),
			}
			serviceMap[inputSvc.ServiceName] = &commonmodels.DeployServiceInfo{
				DeployBasicInfo: basicInfo,
				DeployVariableInfo: commonmodels.DeployVariableInfo{
					VariableKVs:        inputSvc.VariableKVs,
					OverrideKVs:        inputSvc.OverrideKVs,
					VariableYaml:       inputSvc.VariableYaml,
					ValueMergeStrategy: inputSvc.ValueMergeStrategy,
				},
			}
			newSpec.Services = append(newSpec.Services, serviceMap[inputSvc.ServiceName])
		}
	}

	job.Spec = newSpec

	return job, nil
}

type BlueGreenDeployJobInput struct {
	ServiceList []*BlueGreenDeployArgs `json:"service_list"`
}

type BlueGreenDeployArgs struct {
	ServiceName string `json:"service_name"`
	ImageName   string `json:"image_name"`
}

func (p *BlueGreenDeployJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.BlueGreenDeployJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.BlueGreenDeployJobSpec")
	}

	for _, svcDeploy := range newSpec.Targets {
		for _, inputSvc := range p.ServiceList {
			if inputSvc.ServiceName == svcDeploy.K8sServiceName {
				svcDeploy.Image = inputSvc.ImageName
			}
		}
	}

	job.Spec = newSpec

	return job, nil
}

type CanaryDeployJobInput struct {
	ServiceList []*BlueGreenDeployArgs `json:"service_list"`
}

type CanaryDeployArgs struct {
	ServiceName string `json:"service_name"`
	ImageName   string `json:"image_name"`
}

func (p *CanaryDeployJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.CanaryDeployJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.CanaryDeployJobSpec")
	}

	for _, svcDeploy := range newSpec.Targets {
		for _, inputSvc := range p.ServiceList {
			if inputSvc.ServiceName == svcDeploy.K8sServiceName {
				svcDeploy.Image = inputSvc.ImageName
			}
		}
	}

	job.Spec = newSpec

	return job, nil
}

type CustomDeployJobInput struct {
	TargetList []*CustomDeployTarget `json:"target_list"`
}

type CustomDeployTarget struct {
	WorkloadType  string `json:"workload_type"`
	WorkloadName  string `json:"workload_name"`
	ContainerName string `json:"container_name"`
	ImageName     string `json:"image_name"`
}

func (p *CustomDeployJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.CustomDeployJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.CustomDeployJobSpec")
	}

	newTargets := make([]*commonmodels.DeployTargets, 0)

	for _, target := range p.TargetList {
		newTargets = append(newTargets, &commonmodels.DeployTargets{
			Target: fmt.Sprintf("%s/%s/%s", target.WorkloadType, target.WorkloadName, target.ContainerName),
			Image:  target.ImageName,
		})
	}

	newSpec.Targets = newTargets

	job.Spec = newSpec

	return job, nil
}

type EmptyInput struct{}

func (p *EmptyInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	return job, nil
}

type ZadigTestingJobInput struct {
	*OpenAPIBasicInfo

	ServiceList []*TestingJobServiceInfo `json:"service_list"`
	TestingList []*TestingArgs           `json:"testing_list"`
}

type TestingArgs struct {
	TestingName string                    `json:"testing_name"`
	RepoInfo    []*types.OpenAPIRepoInput `json:"repo_info"`
	Inputs      []*types.KV               `json:"inputs"`
}

type TestingJobServiceInfo struct {
	ServiceName   string                    `json:"service_name"`
	ServiceModule string                    `json:"service_module"`
	RepoInfo      []*types.OpenAPIRepoInput `json:"repo_info"`
	Inputs        []*types.KV               `json:"inputs"`
}

func (s *TestingJobServiceInfo) GetKey() string {
	if s == nil {
		return ""
	}
	return s.ServiceName + "-" + s.ServiceModule
}

func (p *ZadigTestingJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.ZadigTestingJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.ZadigTestingJobSpec")
	}
	if p.useProjectCodehosts {
		configured := make(map[string]bool)
		if newSpec.TestType == config.ServiceTestType {
			services := newSpec.ServiceAndTests
			if newSpec.Source == config.SourceFromJob {
				services = newSpec.ServiceTestOptions
			}
			for _, service := range services {
				configured[service.GetKey()] = true
			}
			for _, service := range p.ServiceList {
				if !configured[service.GetKey()] {
					return nil, errors.New("service_list contains a target not configured in testing job")
				}
			}
		} else {
			for _, testing := range newSpec.TestModuleOptions {
				if testing != nil {
					configured[testing.Name] = true
				}
			}
			for _, testing := range p.TestingList {
				if testing == nil || !configured[testing.TestingName] {
					return nil, errors.New("testing_list contains a target not configured in testing job")
				}
			}
		}
	}

	if newSpec.TestType == config.ServiceTestType {
		if newSpec.Source == config.SourceFromJob {
			err := p.getReferredJobTargets(newSpec)
			if err != nil {
				return nil, err
			}
		} else {
			newServices := make([]*commonmodels.ServiceAndTest, 0)
			for _, inputService := range p.ServiceList {
				for _, configService := range newSpec.ServiceAndTests {
					if configService.ServiceName == inputService.ServiceName && configService.ServiceModule == inputService.ServiceModule {
						newRepos, err := p.repositories(configService.Repos, inputService.RepoInfo)
						if err != nil {
							return nil, err
						}
						configService.Repos = newRepos
						configService.KeyVals = OpenAPIKVInputToKeyValList(configService.KeyVals, inputService.Inputs)
						newServices = append(newServices, configService)
					}
				}
			}
			newSpec.ServiceAndTests = newServices
		}
	} else if newSpec.TestType == config.ProductTestType {
		for _, testing := range newSpec.TestModules {
			for _, inputTesting := range p.TestingList {
				// if the testing name match, we do the update logic
				if inputTesting.TestingName == testing.Name {
					testing.KeyVals = OpenAPIKVInputToKeyValList(testing.KeyVals, inputTesting.Inputs)

					newRepos, err := p.repositories(testing.Repos, inputTesting.RepoInfo)
					if err != nil {
						return nil, err
					}
					testing.Repos = newRepos
				}
			}
		}
	}
	job.Spec = newSpec

	return job, nil
}

func (p *ZadigTestingJobInput) getReferredJobTargets(jobSpec *commonmodels.ZadigTestingJobSpec) error {
	if jobSpec.Source != config.SourceFromJob || jobSpec.TestType != config.ServiceTestType {
		return nil
	}

	serviceInputMap := make(map[string]*TestingJobServiceInfo)
	for _, service := range p.ServiceList {
		serviceInputMap[service.GetKey()] = service
	}

	serviceConfigMap := make(map[string]*commonmodels.ServiceAndTest)
	for _, service := range jobSpec.ServiceTestOptions {
		serviceConfigMap[service.GetKey()] = service
	}

	for _, stage := range p.workflow.Stages {
		for _, referredJob := range stage.Jobs {
			if referredJob.Name != jobSpec.JobName {
				continue
			}

			if referredJob.JobType == config.JobZadigBuild {
				buildSpec := &commonmodels.ZadigBuildJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, buildSpec); err != nil {
					return err
				}

				serviceAndTests := make([]*commonmodels.ServiceAndTest, 0)
				for _, build := range buildSpec.ServiceAndBuilds {
					if inputService, ok := serviceInputMap[build.GetKey()]; ok {
						if configService, ok := serviceConfigMap[build.GetKey()]; ok {
							configService.KeyVals = OpenAPIKVInputToKeyValList(configService.KeyVals, inputService.Inputs)

							newRepos, err := p.repositories(configService.Repos, inputService.RepoInfo)
							if err != nil {
								return err
							}
							configService.Repos = newRepos

							serviceAndTests = append(serviceAndTests, configService)
						}
					}
				}

				jobSpec.ServiceAndTests = serviceAndTests
				return nil
			}

			if referredJob.JobType == config.JobZadigTesting {
				testingSpec := &commonmodels.ZadigTestingJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, testingSpec); err != nil {
					return err
				}

				newServiceAndTests := make([]*commonmodels.ServiceAndTest, 0)
				for _, serviceAndTest := range testingSpec.ServiceAndTests {
					if inputService, ok := serviceInputMap[serviceAndTest.GetKey()]; ok {
						if configService, ok := serviceConfigMap[serviceAndTest.GetKey()]; ok {
							configService.KeyVals = OpenAPIKVInputToKeyValList(configService.KeyVals, inputService.Inputs)

							newRepos, err := p.repositories(configService.Repos, inputService.RepoInfo)
							if err != nil {
								return err
							}
							configService.Repos = newRepos

							newServiceAndTests = append(newServiceAndTests, configService)
						}
					}
				}

				jobSpec.ServiceAndTests = newServiceAndTests
				return nil
			}

			if referredJob.JobType == config.JobZadigScanning {
				scanningSpec := &commonmodels.ZadigScanningJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, scanningSpec); err != nil {
					return err
				}

				newServiceAndTestings := make([]*commonmodels.ServiceAndTest, 0)
				for _, serviceAndScanning := range scanningSpec.ServiceAndScannings {
					if inputService, ok := serviceInputMap[serviceAndScanning.GetKey()]; ok {
						if configService, ok := serviceConfigMap[serviceAndScanning.GetKey()]; ok {
							configService.KeyVals = OpenAPIKVInputToKeyValList(configService.KeyVals, inputService.Inputs)

							newRepos, err := p.repositories(configService.Repos, inputService.RepoInfo)
							if err != nil {
								return err
							}
							configService.Repos = newRepos

							newServiceAndTestings = append(newServiceAndTestings, configService)
						}
					}
				}

				jobSpec.ServiceAndTests = newServiceAndTestings
				return nil
			}

			if referredJob.JobType == config.JobFreestyle {
				freestyleJobSpec := &commonmodels.FreestyleJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, freestyleJobSpec); err != nil {
					return err
				}

				newServiceAndTestings := make([]*commonmodels.ServiceAndTest, 0)
				for _, service := range freestyleJobSpec.Services {
					if inputService, ok := serviceInputMap[service.GetKey()]; ok {
						if configService, ok := serviceConfigMap[service.GetKey()]; ok {
							configService.KeyVals = OpenAPIKVInputToKeyValList(configService.KeyVals, inputService.Inputs)

							newRepos, err := p.repositories(configService.Repos, inputService.RepoInfo)
							if err != nil {
								return err
							}
							configService.Repos = newRepos

							newServiceAndTestings = append(newServiceAndTestings, configService)
						}
					}
				}

				jobSpec.ServiceAndTests = newServiceAndTestings
				return nil
			}
		}
	}
	return fmt.Errorf("ZadigTestingJob: refered job %s not found", jobSpec.JobName)
}

type GrayReleaseJobInput struct {
	TargetList []*GrayReleaseTarget `json:"target_list"`
}

type GrayReleaseTarget struct {
	WorkloadType  string `json:"workload_type"`
	WorkloadName  string `json:"workload_name"`
	ContainerName string `json:"container_name"`
	ImageName     string `json:"image_name"`
}

func (p *GrayReleaseJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.GrayReleaseJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.GrayReleaseJobSpec")
	}

	newTargets := []*commonmodels.GrayReleaseTarget{}

	for _, target := range newSpec.Targets {
		for _, inputTarget := range p.TargetList {
			if target.WorkloadName != inputTarget.WorkloadName {
				continue
			}
			target.Image = inputTarget.ImageName
			newTargets = append(newTargets, target)
		}
	}

	newSpec.Targets = newTargets

	job.Spec = newSpec

	return job, nil
}

type GrayRollbackJobInput struct {
	TargetList []*GrayReleaseTarget `json:"target_list"`
}

type GrayRollbackTarget struct {
	WorkloadType string `json:"workload_type"`
	WorkloadName string `json:"workload_name"`
}

func (p *GrayRollbackJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.GrayRollbackJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.GrayRollbackJobSpec")
	}

	newTargets := []*commonmodels.GrayRollbackTarget{}

	for _, target := range newSpec.Targets {
		for _, inputTarget := range p.TargetList {
			if target.WorkloadName != inputTarget.WorkloadName {
				continue
			}
			newTargets = append(newTargets, target)
		}
	}

	newSpec.Targets = newTargets

	job.Spec = newSpec

	return job, nil
}

type K8sPatchJobInput struct {
	TargetList []*K8sPatchTarget `json:"target_list"`
}

type K8sPatchTarget struct {
	ResourceName    string      `json:"resource_name"`
	ResourceKind    string      `json:"resource_kind"`
	ResourceGroup   string      `json:"resource_group"`
	ResourceVersion string      `json:"resource_version"`
	Inputs          []*types.KV `json:"inputs"`
}

func (p *K8sPatchJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.K8sPatchJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.K8sPatchJobSpec")
	}

	newItems := []*commonmodels.PatchItem{}

	for _, target := range newSpec.PatchItems {
		for _, inputTarget := range p.TargetList {
			if target.ResourceName == inputTarget.ResourceName && target.ResourceGroup == inputTarget.ResourceGroup && target.ResourceVersion == inputTarget.ResourceVersion && target.ResourceKind == inputTarget.ResourceKind {
				// update the render kv
				kvMap := make(map[string]string)
				for _, kv := range inputTarget.Inputs {
					kvMap[kv.Key] = kv.Value
				}

				for _, param := range target.Params {
					if val, ok := kvMap[param.Name]; ok {
						param.Value = val
					}
				}
				newItems = append(newItems, target)
			}
		}
	}

	newSpec.PatchItems = newItems

	job.Spec = newSpec

	return job, nil
}

type ZadigScanningJobInput struct {
	*OpenAPIBasicInfo

	ServiceList  []*ZadigScanningJobServiceInfo `json:"service_list"`
	ScanningList []*ScanningArg                 `json:"scanning_list"`
}

type ZadigScanningJobServiceInfo struct {
	ServiceName   string                    `json:"service_name"`
	ServiceModule string                    `json:"service_module"`
	RepoInfo      []*types.OpenAPIRepoInput `json:"repo_info"`
	Inputs        []*types.KV               `json:"inputs"`
}

func (s *ZadigScanningJobServiceInfo) GetKey() string {
	if s == nil {
		return ""
	}
	return s.ServiceName + "-" + s.ServiceModule
}

type ScanningArg struct {
	ScanningName string                    `json:"scanning_name"`
	RepoInfo     []*types.OpenAPIRepoInput `json:"repo_info"`
	Inputs       []*types.KV               `json:"inputs"`
}

func (p *ZadigScanningJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.ZadigScanningJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.ZadigScanningJobSpec")
	}
	if p.useProjectCodehosts {
		configured := make(map[string]bool)
		if newSpec.ScanningType == config.ServiceScanningType {
			services := newSpec.ServiceAndScannings
			if newSpec.Source == config.SourceFromJob {
				services = newSpec.ServiceScanningOptions
			}
			for _, service := range services {
				configured[service.GetKey()] = true
			}
			for _, service := range p.ServiceList {
				if !configured[service.GetKey()] {
					return nil, errors.New("service_list contains a target not configured in scanning job")
				}
			}
		} else {
			for _, scanning := range newSpec.ScanningOptions {
				if scanning != nil {
					configured[scanning.Name] = true
				}
			}
			for _, scanning := range p.ScanningList {
				if scanning == nil || !configured[scanning.ScanningName] {
					return nil, errors.New("scanning_list contains a target not configured in scanning job")
				}
			}
		}
	}

	if newSpec.ScanningType == config.ServiceScanningType {
		if newSpec.Source == config.SourceFromJob {
			err := p.getReferredJobTargets(newSpec)
			if err != nil {
				return nil, err
			}
		} else {
			newServiceAndScannings := make([]*commonmodels.ServiceAndScannings, 0)
			for _, inputService := range p.ServiceList {
				for _, configService := range newSpec.ServiceAndScannings {
					if configService.ServiceName == inputService.ServiceName && configService.ServiceModule == inputService.ServiceModule {
						newRepos, err := p.repositories(configService.Repos, inputService.RepoInfo)
						if err != nil {
							return nil, err
						}
						configService.Repos = newRepos
						configService.KeyVals = OpenAPIKVInputToKeyValList(configService.KeyVals, inputService.Inputs)
						newServiceAndScannings = append(newServiceAndScannings, configService)
					}
				}
			}
			newSpec.ServiceAndScannings = newServiceAndScannings

		}
	} else if newSpec.ScanningType == config.NormalScanningType {
		for _, scanning := range newSpec.Scannings {
			for _, inputScanning := range p.ScanningList {
				// if the scanning name match, we do the update logic
				if inputScanning.ScanningName == scanning.Name {
					scanning.KeyVals = OpenAPIKVInputToKeyValList(scanning.KeyVals, inputScanning.Inputs)

					newRepos, err := p.repositories(scanning.Repos, inputScanning.RepoInfo)
					if err != nil {
						return nil, err
					}
					scanning.Repos = newRepos
				}
			}
		}
	}
	job.Spec = newSpec

	return job, nil
}

func (p *ZadigScanningJobInput) getReferredJobTargets(jobSpec *commonmodels.ZadigScanningJobSpec) error {
	if jobSpec.Source != config.SourceFromJob || jobSpec.ScanningType != config.ServiceScanningType {
		return nil
	}

	serviceInputMap := make(map[string]*ZadigScanningJobServiceInfo)
	for _, service := range p.ServiceList {
		serviceInputMap[service.GetKey()] = service
	}

	serviceConfigMap := make(map[string]*commonmodels.ServiceAndScannings)
	for _, service := range jobSpec.ServiceScanningOptions {
		serviceConfigMap[service.GetKey()] = service
	}

	for _, stage := range p.workflow.Stages {
		for _, referredJob := range stage.Jobs {
			if referredJob.Name != jobSpec.JobName {
				continue
			}

			if referredJob.JobType == config.JobZadigBuild {
				buildSpec := &commonmodels.ZadigBuildJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, buildSpec); err != nil {
					return err
				}

				newServiceAndScannings := make([]*commonmodels.ServiceAndScannings, 0)
				for _, build := range buildSpec.ServiceAndBuilds {
					if inputService, ok := serviceInputMap[build.GetKey()]; ok {
						if configService, ok := serviceConfigMap[build.GetKey()]; ok {
							configService.KeyVals = OpenAPIKVInputToKeyValList(configService.KeyVals, inputService.Inputs)

							newRepos, err := p.repositories(configService.Repos, inputService.RepoInfo)
							if err != nil {
								return err
							}
							configService.Repos = newRepos

							newServiceAndScannings = append(newServiceAndScannings, configService)
						}
					}
				}

				jobSpec.ServiceAndScannings = newServiceAndScannings
				return nil
			}

			if referredJob.JobType == config.JobZadigTesting {
				testingSpec := &commonmodels.ZadigTestingJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, testingSpec); err != nil {
					return err
				}

				newServiceAndScannings := make([]*commonmodels.ServiceAndScannings, 0)
				for _, serviceAndTest := range testingSpec.ServiceAndTests {

					if inputService, ok := serviceInputMap[serviceAndTest.GetKey()]; ok {
						if configService, ok := serviceConfigMap[serviceAndTest.GetKey()]; ok {
							configService.KeyVals = OpenAPIKVInputToKeyValList(configService.KeyVals, inputService.Inputs)

							newRepos, err := p.repositories(configService.Repos, inputService.RepoInfo)
							if err != nil {
								return err
							}
							configService.Repos = newRepos

							newServiceAndScannings = append(newServiceAndScannings, configService)
						}
					}
				}

				jobSpec.ServiceAndScannings = newServiceAndScannings
				return nil
			}

			if referredJob.JobType == config.JobZadigScanning {
				scanningSpec := &commonmodels.ZadigScanningJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, scanningSpec); err != nil {
					return err
				}

				newServiceAndScannings := make([]*commonmodels.ServiceAndScannings, 0)
				for _, serviceAndScanning := range scanningSpec.ServiceAndScannings {
					if inputService, ok := serviceInputMap[serviceAndScanning.GetKey()]; ok {
						if configService, ok := serviceConfigMap[serviceAndScanning.GetKey()]; ok {
							configService.KeyVals = OpenAPIKVInputToKeyValList(configService.KeyVals, inputService.Inputs)

							newRepos, err := p.repositories(configService.Repos, inputService.RepoInfo)
							if err != nil {
								return err
							}
							configService.Repos = newRepos

							newServiceAndScannings = append(newServiceAndScannings, configService)
						}
					}
				}

				jobSpec.ServiceAndScannings = newServiceAndScannings
				return nil
			}

			if referredJob.JobType == config.JobFreestyle {
				freestyleJobSpec := &commonmodels.FreestyleJobSpec{}
				if err := commonmodels.IToi(referredJob.Spec, freestyleJobSpec); err != nil {
					return err
				}

				newServiceAndScannings := make([]*commonmodels.ServiceAndScannings, 0)
				for _, service := range freestyleJobSpec.Services {
					if inputService, ok := serviceInputMap[service.GetKey()]; ok {
						if configService, ok := serviceConfigMap[service.GetKey()]; ok {
							configService.KeyVals = OpenAPIKVInputToKeyValList(configService.KeyVals, inputService.Inputs)

							newRepos, err := p.repositories(configService.Repos, inputService.RepoInfo)
							if err != nil {
								return err
							}
							configService.Repos = newRepos

							newServiceAndScannings = append(newServiceAndScannings, configService)
						}
					}
				}

				jobSpec.ServiceAndScannings = newServiceAndScannings
				return nil
			}
		}
	}

	return fmt.Errorf("ZadigScanningJob: refered job %s not found", jobSpec.JobName)
}

type ZadigVMDeployJobInput struct {
	EnvName     string                 `json:"env_name"` // required
	ServiceList []*VMServiceDeployArgs `json:"service_list"`
}

type VMServiceDeployArgs struct {
	ServiceName string `json:"service_name"`
	FileName    string `json:"file_name"`
}

func (p *ZadigVMDeployJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.ZadigVMDeployJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, errors.New("unable to cast job.Spec into commonmodels.ZadigVMDeployJobSpec")
	}

	newSpec.Env = p.EnvName
	newSpec.ServiceAndVMDeploys = make([]*commonmodels.ServiceAndVMDeploy, 0)
	serviceMap := map[string]*commonmodels.ServiceAndVMDeploy{}
	for _, inputSvc := range p.ServiceList {
		if _, ok := serviceMap[inputSvc.ServiceName]; ok {
			// previously added, return error since there are 2 services, which is not allowed in the vm deploy
			return nil, fmt.Errorf("cannot deploy 2 same service")
		}

		// register the service but not using it just in case someone decide to deploy the same service more than 1 time.
		serviceMap[inputSvc.ServiceName] = &commonmodels.ServiceAndVMDeploy{
			ServiceName: inputSvc.ServiceName,
		}

		artifacts, err := commonservice.ListTars(newSpec.S3StorageID, "file", []string{inputSvc.ServiceName})
		if err != nil {
			return nil, fmt.Errorf("failed to validate given file: %s, error: %s", inputSvc.FileName, err)
		}

		found := false
		var taskID int64
		workflowType := ""
		workflowName := ""
		jobTaskName := ""

		for _, artifact := range artifacts {
			if artifact.FileName == inputSvc.FileName {
				taskID = artifact.TaskID
				workflowType = artifact.WorkflowType
				workflowName = artifact.WorkflowName
				jobTaskName = artifact.JobTaskName
				found = true
				break
			}
		}

		if !found {
			return nil, fmt.Errorf("failed to validate given file: %s, error: artifact not found in zadig artifact list", inputSvc.FileName)
		}

		newSpec.ServiceAndVMDeploys = append(newSpec.ServiceAndVMDeploys, &commonmodels.ServiceAndVMDeploy{
			ServiceName:  inputSvc.ServiceName,
			FileName:     inputSvc.FileName,
			TaskID:       int(taskID),
			WorkflowType: config.PipelineType(workflowType),
			WorkflowName: workflowName,
			JobTaskName:  jobTaskName,
		})
	}

	job.Spec = newSpec

	return job, nil
}

type SQLJobInput struct {
	DatabaseName string `json:"database_name"`
	SQL          string `json:"sql"`
}

func (p *SQLJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.SQLJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, fmt.Errorf("failed to convert job.Spec to commonmodels.SQLJobSpec, err: %w", err)
	}

	if newSpec.Source == string(config.SourceRuntime) {
		dbInstance, err := commonrepo.NewDBInstanceColl().Find(&commonrepo.DBInstanceCollFindOption{
			Name: p.DatabaseName,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to find database instance %s, error: %w", p.DatabaseName, err)
		}

		newSpec.ID = dbInstance.ID.Hex()
		newSpec.Type = dbInstance.Type
	}

	newSpec.SQL = p.SQL

	job.Spec = newSpec

	return job, nil
}

type TapdJobInput struct {
	ProjectID    string                     `json:"project_id"`
	ProjectName  string                     `json:"project_name"`
	Status       config.TapdIterationStatus `json:"status"`
	IterationIDs []string                   `json:"iteration_ids"`
}

type TapdJobIterationInput struct {
	IterationID   string `json:"iteration_id"`
	IterationName string `json:"iteration_name"`
	StartDate     string `json:"start_date"`
	EndDate       string `json:"end_date"`
}

func (p *TapdJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.TapdJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, fmt.Errorf("failed to convert job.Spec to commonmodels.SQLJobSpec, err: %w", err)
	}

	spec, err := commonmongodb.NewProjectManagementColl().GetTapdSpec(newSpec.TapdID)
	if err != nil {
		return nil, fmt.Errorf("failed to get tapd info, error: %s", err)
	}

	client, err := tapd.NewClient(spec.TapdAddress, spec.TapdClientID, spec.TapdClientSecret, spec.TapdCompanyID)
	if err != nil {
		return nil, fmt.Errorf("failed to create tapd client, error: %s", err)
	}

	projectInfo, err := client.GetProject(p.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("failed to get project info: %w", err)
	}

	iterations, err := client.GetIterations(p.ProjectID, p.IterationIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to get iterations: %w", err)
	}
	iterationMap := make(map[string]*tapd.Iteration)
	for _, iteration := range iterations {
		iterationMap[iteration.ID] = iteration
	}

	newSpec.ProjectID = p.ProjectID
	newSpec.ProjectName = projectInfo.Name
	newSpec.Status = p.Status
	for _, iterationID := range p.IterationIDs {
		iterationInfo, ok := iterationMap[iterationID]
		if !ok {
			return nil, fmt.Errorf("failed to get iteration %s info", iterationID)
		}

		newSpec.Iterations = append(newSpec.Iterations, &commonmodels.TapdIteration{
			IterationID:   iterationID,
			IterationName: iterationInfo.Name,
			StartDate:     iterationInfo.StartDate,
			EndDate:       iterationInfo.EndDate,
		})
	}

	job.Spec = newSpec

	return job, nil
}

type NacosJobInput struct {
	NamespaceID string               `json:"namespace_id"`
	NacosDatas  []*NacosJobDataInput `json:"nacos_datas"`
}

type NacosJobDataInput struct {
	Group   string  `json:"group"`
	DataID  string  `json:"data_id"`
	Content *string `json:"content"`
}

func (p *NacosJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	newSpec := new(commonmodels.NacosJobSpec)
	if err := commonmodels.IToi(job.Spec, newSpec); err != nil {
		return nil, fmt.Errorf("failed to convert job.Spec to commonmodels.NacosJobSpec, err: %w", err)
	}

	if err := setNacosJobNamespace(newSpec, p.NamespaceID); err != nil {
		return nil, err
	}

	inputs := make(map[string]*NacosJobDataInput, len(p.NacosDatas))
	selected := make([]types.NacosDataID, 0, len(p.NacosDatas))
	for _, input := range p.NacosDatas {
		if input == nil || input.Group == "" || input.DataID == "" {
			return nil, errors.New("group and data_id are required for each nacos config")
		}
		key := input.Group + "/" + input.DataID
		if _, ok := inputs[key]; ok {
			return nil, fmt.Errorf("duplicate nacos config: %s", key)
		}
		if err := checkNacosJobConfig(newSpec, input.Group, input.DataID); err != nil {
			return nil, err
		}
		inputs[key] = input
		selected = append(selected, types.NacosDataID{Group: input.Group, DataID: input.DataID})
	}

	// Fixed configs are always updated together, as in the UI; configs left out keep their content.
	if newSpec.DataFixed {
		selected = make([]types.NacosDataID, 0, len(newSpec.DefaultNacosDatas))
		for _, data := range newSpec.DefaultNacosDatas {
			selected = append(selected, types.NacosDataID{Group: data.Group, DataID: data.DataID})
		}
	}
	if len(selected) == 0 {
		return nil, errors.New("nacos_datas is required")
	}

	client, err := commonservice.GetNacosClient(newSpec.NacosID)
	if err != nil {
		return nil, fmt.Errorf("failed to get nacos client: %w", err)
	}
	namespaces, err := client.ListNamespaces()
	if err != nil {
		return nil, fmt.Errorf("failed to list nacos namespaces: %w", err)
	}
	namespaceName := ""
	for _, namespace := range namespaces {
		if namespace.NamespaceID == newSpec.NamespaceID {
			namespaceName = namespace.NamespacedName
			break
		}
	}

	newSpec.NacosDatas = make([]*types.NacosConfig, 0, len(selected))
	for _, id := range selected {
		key := id.Group + "/" + id.DataID
		// Listing configs does not return content or format, so read each selected config.
		current, err := client.GetConfig(id.DataID, id.Group, newSpec.NamespaceID)
		if err != nil {
			return nil, fmt.Errorf("failed to get nacos config %s in namespace %s: %w", key, newSpec.NamespaceID, err)
		}

		data := &types.NacosConfig{
			NacosDataID:     id,
			Format:          current.Format,
			Content:         current.Content,
			OriginalContent: current.Content,
			NamespaceID:     newSpec.NamespaceID,
			NamespaceName:   namespaceName,
		}
		if input, ok := inputs[key]; ok && input.Content != nil {
			data.Content = *input.Content
		}
		newSpec.NacosDatas = append(newSpec.NacosDatas, data)
	}

	job.Spec = newSpec

	return job, nil
}

// setNacosJobNamespace switches the job to namespaceID, unless the workflow fixes the namespace.
func setNacosJobNamespace(spec *commonmodels.NacosJobSpec, namespaceID string) error {
	if namespaceID == "" || namespaceID == spec.NamespaceID {
		return nil
	}
	if spec.Source == config.ParamSourceFixed {
		return fmt.Errorf("namespace_id is fixed to %s by the workflow", spec.NamespaceID)
	}
	spec.NamespaceID = namespaceID
	return nil
}

// checkNacosJobConfig reports whether the job lets users select the config, as the UI does.
func checkNacosJobConfig(spec *commonmodels.NacosJobSpec, group, dataID string) error {
	key := group + "/" + dataID
	if spec.DataFixed {
		fixed := false
		for _, data := range spec.DefaultNacosDatas {
			if data.Group == group && data.DataID == dataID {
				fixed = true
				break
			}
		}
		if !fixed {
			return fmt.Errorf("nacos config %s is not one of the configs fixed by the workflow", key)
		}
	}
	rangeSet := sets.NewString(spec.NacosDataRange...)
	if rangeSet.Len() > 0 && !rangeSet.Has("*") && !rangeSet.Has(key) {
		return fmt.Errorf("nacos config %s is outside the config range of the workflow", key)
	}
	return nil
}

type GetHelmValuesDifferenceResp struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
}

type OpenAPIWorkflowV4ListReq struct {
	ProjectKey string `form:"projectKey"`
	ViewName   string `form:"viewName"`
}

type OpenAPIWorkflowListResp struct {
	Workflows []*WorkflowBrief `json:"workflows"`
}

type WorkflowBrief struct {
	WorkflowName string `json:"workflow_key"`
	DisplayName  string `json:"workflow_name"`
	UpdateBy     string `json:"update_by"`
	UpdateTime   int64  `json:"update_time"`
	Type         string `json:"type"`
}

type OpenAPIWorkflowV4Detail struct {
	Name             string                                `json:"workflow_key"`
	DisplayName      string                                `json:"workflow_name"`
	ProjectName      string                                `json:"project_key"`
	Description      string                                `json:"description"`
	CreatedBy        string                                `json:"created_by"`
	CreateTime       int64                                 `json:"create_time"`
	UpdatedBy        string                                `json:"updated_by"`
	UpdateTime       int64                                 `json:"update_time"`
	Params           []*commonmodels.Param                 `json:"params"`
	Stages           []*OpenAPIStage                       `json:"stages"`
	NotifyCtls       []*commonmodels.NotifyCtl             `json:"notify_ctls"`
	ShareStorages    []*commonmodels.ShareStorage          `json:"share_storages"`
	ConcurrencyLimit int                                   `json:"concurrency_limit"`
	TemplateBinding  *commonmodels.WorkflowTemplateBinding `json:"template_binding,omitempty"`
}

type OpenAPIUpdateWorkflowTemplateBindingReq struct {
	DeltaPatches []*commonmodels.JSONPatchOperation `json:"delta_patches"`
}

type Param struct {
	Name        string `bson:"name"             json:"name"             yaml:"name"`
	Description string `bson:"description"      json:"description"      yaml:"description"`
	// support string/text/choice/repo type
	ParamsType   string                 `bson:"type"                      json:"type"                        yaml:"type"`
	Value        string                 `bson:"value"                     json:"value"                       yaml:"value,omitempty"`
	Repo         *types.Repository      `bson:"repo"                     json:"repo"                         yaml:"repo,omitempty"`
	ChoiceOption []string               `bson:"choice_option,omitempty"   json:"choice_option,omitempty"     yaml:"choice_option,omitempty"`
	ChoiceValue  []string               `bson:"choice_value,omitempty"    json:"choice_value,omitempty"      yaml:"choice_value,omitempty"`
	Script       string                 `bson:"script,omitempty"          json:"script,omitempty"            yaml:"script,omitempty"`
	CallFunction string                 `bson:"call_function,omitempty"   json:"call_function,omitempty"     yaml:"call_function,omitempty"`
	Default      string                 `bson:"default"                   json:"default"                     yaml:"default"`
	IsCredential bool                   `bson:"is_credential"             json:"is_credential"               yaml:"is_credential"`
	Source       config.ParamSourceType `bson:"source,omitempty" json:"source,omitempty" yaml:"source,omitempty"`
}

type OpenAPIStage struct {
	ID       string              `json:"id,omitempty"`
	Name     string              `json:"name"`
	Parallel bool                `json:"parallel,omitempty"`
	Jobs     []*commonmodels.Job `json:"jobs,omitempty"`
}

type OpenAPIServiceModule struct {
	ServiceModule string `json:"service_module"`
	ServiceName   string `json:"service_name"`
}

type OpenAPIWorkflowV4TaskListResp struct {
	Total         int64                    `json:"total"`
	WorkflowTasks []*OpenAPIWorkflowV4Task `json:"workflow_tasks"`
}

type OpenAPIWorkflowV4Task struct {
	WorkflowName string          `json:"workflow_key"`
	DisplayName  string          `json:"workflow_name"`
	ProjectName  string          `json:"project_key"`
	TaskID       int64           `json:"task_id"`
	CreateTime   int64           `json:"create_time"`
	TaskCreator  string          `json:"task_creator"`
	StartTime    int64           `json:"start_time"`
	EndTime      int64           `json:"end_time"`
	Stages       []*OpenAPIStage `json:"stages,omitempty"`
	Status       config.Status   `json:"status"`
}

type OpenAPIProductWorkflowTaskBrief struct {
	WorkflowName string        `json:"workflow_key"`
	ProjectName  string        `json:"project_key"`
	TaskID       int64         `json:"task_id"`
	CreateTime   int64         `json:"create_time"`
	TaskCreator  string        `json:"task_creator"`
	StartTime    int64         `json:"start_time"`
	EndTime      int64         `json:"end_time"`
	Status       config.Status `json:"status"`
}

type OpenAPIProductWorkflowTaskDetail struct {
	WorkflowName string        `json:"workflow_key"`
	DisplayName  string        `json:"workflow_name,omitempty"`
	ProjectName  string        `json:"project_key"`
	TaskID       int64         `json:"task_id"`
	CreateTime   int64         `json:"create_time"`
	TaskCreator  string        `json:"task_creator"`
	StartTime    int64         `json:"start_time"`
	EndTime      int64         `json:"end_time"`
	Status       config.Status `json:"status"`
}

type OpenAPIWorkflowTaskStage struct {
	Name      string                    `json:"name"`
	Parallel  bool                      `json:"parallel"`
	Approval  *OpenAPIWorkflowApproval  `json:"approval,omitempty"`
	Jobs      []*OpenAPIWorkflowTaskJob `json:"jobs,omitempty"`
	Status    config.Status             `json:"status"`
	Error     string                    `json:"error"`
	StartTime int64                     `json:"start_time"`
	EndTime   int64                     `json:"end_time"`
}

type OpenAPIWorkflowApproval struct {
	Enabled          bool                `json:"enabled"`
	Type             config.ApprovalType `json:"type"`
	Description      string              `json:"description"`
	NativeApproval   *NativeApproval     `json:"native_approval,omitempty"`
	LarkApproval     *LarkApproval       `json:"lark_approval,omitempty"`
	DingTalkApproval *DingTalkApproval   `json:"dingtalk_approval,omitempty"`
}

type NativeApproval struct {
	Timeout         int64          `bson:"timeout"`
	ApproveUsers    []*ApproveUser `json:"approve_users"`
	NeededApprovers int            `bson:"needed_approvers"`
}

type LarkApproval struct {
	Timeout      int64          `bson:"timeout"`
	ApproveUsers []*ApproveUser `json:"approve_users"`
}

type DingTalkApproval struct {
	Timeout int64 `bson:"timeout"`
}

type ApproveUser struct {
	UserName string `json:"user_name"`
	UserID   string `json:"user_id"`
}

type OpenAPIWorkflowTaskJob struct {
	Name           string                  `json:"name"`
	JobType        config.JobType          `json:"job_type"`
	Skipped        bool                    `json:"skipped"`
	RunPolicy      config.JobRunPolicy     `json:"run_policy"`
	ServiceModules []*OpenAPIServiceModule `json:"service_modules"`
	Status         config.Status           `json:"status"`
	Error          string                  `json:"error"`
	StartTime      int64                   `json:"start_time"`
	EndTime        int64                   `json:"end_time"`
}

type OpenAPIPageParamsFromReq struct {
	ProjectKey string `form:"projectKey"`
	PageNum    int64  `form:"pageNum,default=1"`
	PageSize   int64  `form:"pageSize,default=10"`
}

type OpenAPIWorkflowViewBrief struct {
	Name        string          `json:"name"`
	ProjectName string          `json:"project_key"`
	UpdateTime  int64           `json:"update_time"`
	UpdateBy    string          `json:"update_by"`
	Workflows   []*ViewWorkflow `json:"workflows"`
}

type ViewWorkflow struct {
	WorkflowName string `json:"workflow_key"`
	WorkflowType string `json:"workflow_type"`
}

type OpenAPIApproveRequest struct {
	StageName    string `json:"stage_name"`
	WorkflowName string `json:"workflow_key"`
	TaskID       int64  `json:"task_id"`
	Approve      bool   `json:"approve"`
	Comment      string `json:"comment"`
}

type OpenAPICreateWorkflowViewReq struct {
	ProjectName  string                       `json:"project_key"`
	Name         string                       `json:"name"`
	WorkflowList []*OpenAPIWorkflowViewDetail `json:"workflow_list"`
}

type OpenAPIWorkflowViewDetail struct {
	WorkflowName        string `json:"workflow_key"`
	WorkflowDisplayName string `json:"workflow_name"`
	WorkflowType        string `json:"workflow_type"`
	Enabled             bool   `json:"enabled"`
}

func (req *OpenAPICreateWorkflowViewReq) Validate() (bool, error) {
	if req.ProjectName == "" {
		return false, fmt.Errorf("projectKey cannot be empty")
	}
	if req.Name == "" {
		return false, fmt.Errorf("view name cannot be empty")
	}

	for _, workflow := range req.WorkflowList {
		if workflow.WorkflowType != "product" && workflow.WorkflowType != "custom" {
			return false, fmt.Errorf("workflow type must be custom or product")
		}
	}
	return true, nil
}

type ApprovalJobInput struct {
}

func (p *ApprovalJobInput) UpdateJobSpec(job *commonmodels.Job) (*commonmodels.Job, error) {
	return job, nil
}
