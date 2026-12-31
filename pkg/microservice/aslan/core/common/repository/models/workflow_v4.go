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

package models

import (
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"gopkg.in/yaml.v3"
	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commontypes "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/types"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/blueking"
	"github.com/koderover/zadig/v2/pkg/tool/dingtalk"
	"github.com/koderover/zadig/v2/pkg/tool/guanceyun"
	"github.com/koderover/zadig/v2/pkg/tool/lark"
	"github.com/koderover/zadig/v2/pkg/tool/workwx"
	"github.com/koderover/zadig/v2/pkg/types"
	"github.com/koderover/zadig/v2/pkg/util"
)

// TODO: change note: add approval ticket ID
type WorkflowV4 struct {
	ID             primitive.ObjectID       `bson:"_id,omitempty"       yaml:"-"                   json:"id"`
	Name           string                   `bson:"name"                yaml:"name"                json:"name"`
	DisplayName    string                   `bson:"display_name"        yaml:"display_name"        json:"display_name"`
	TemplateName   string                   `bson:"-"                   yaml:"template_name,omitempty" json:"template_name,omitempty"`
	Disabled       bool                     `bson:"disabled"            yaml:"disabled"            json:"disabled"`
	Category       setting.WorkflowCategory `bson:"category"            yaml:"category"            json:"category"`
	Params         []*Param                 `bson:"params"              yaml:"params"              json:"params"`
	Stages         []*WorkflowStage         `bson:"stages"              yaml:"stages"              json:"stages"`
	Project        string                   `bson:"project"             yaml:"project"             json:"project"`
	Description    string                   `bson:"description"         yaml:"description"         json:"description"`
	CreatedBy      string                   `bson:"created_by"          yaml:"created_by"          json:"created_by"`
	CreateTime     int64                    `bson:"create_time"         yaml:"create_time"         json:"create_time"`
	UpdatedBy      string                   `bson:"updated_by"          yaml:"updated_by"          json:"updated_by"`
	UpdateTime     int64                    `bson:"update_time"         yaml:"update_time"         json:"update_time"`
	NotifyCtls     []*NotifyCtl             `bson:"notify_ctls"         yaml:"notify_ctls"         json:"notify_ctls"`
	Debug          bool                     `bson:"debug"               yaml:"-"                   json:"debug"`
	NotificationID string                   `bson:"notification_id"     yaml:"-"                   json:"notification_id"`
	HookPayload    *HookPayload             `bson:"hook_payload"        yaml:"-"                   json:"hook_payload,omitempty"`
	BaseName       string                   `bson:"base_name"           yaml:"-"                   json:"base_name"`
	Remark         string                   `bson:"remark"              yaml:"-"                   json:"remark"`
	RemarkRequired bool                     `bson:"remark_required"     yaml:"remark_required"     json:"remark_required"`
	IgnoreCache    bool                     `bson:"ignore_cache,omitempty" yaml:"ignore_cache,omitempty" json:"ignore_cache,omitempty"`
	ShareStorages  []*ShareStorage          `bson:"share_storages"      yaml:"share_storages"      json:"share_storages"`
	Hash           string                   `bson:"hash"                yaml:"hash"                json:"hash"`
	// ConcurrencyLimit is the max number of concurrent runs of this workflow
	// -1 means no limit
	ConcurrencyLimit     int                      `bson:"concurrency_limit"      yaml:"concurrency_limit"      json:"concurrency_limit"`
	CustomField          *CustomField             `bson:"custom_field"           yaml:"-"                      json:"custom_field"`
	EnableApprovalTicket bool                     `bson:"enable_approval_ticket" yaml:"enable_approval_ticket" json:"enable_approval_ticket"`
	ApprovalTicketID     string                   `bson:"approval_ticket_id"     yaml:"approval_ticket_id"     json:"approval_ticket_id"`
	TemplateBinding      *WorkflowTemplateBinding `bson:"template_binding,omitempty" yaml:"template_binding,omitempty" json:"template_binding,omitempty"`

	// all hookCtls are deprecated
	HookCtls        []*WorkflowV4Hook `bson:"hook_ctl"            yaml:"-"                   json:"hook_ctl"`
	JiraHookCtls    []*JiraHook       `bson:"jira_hook_ctls"      yaml:"-"                   json:"jira_hook_ctls"`
	MeegoHookCtls   []*MeegoHook      `bson:"meego_hook_ctls"     yaml:"-"                   json:"meego_hook_ctls"`
	GeneralHookCtls []*GeneralHook    `bson:"general_hook_ctls"   yaml:"-"                   json:"general_hook_ctls"`
}

type WorkflowTemplateBinding struct {
	Enabled        bool                  `bson:"enabled"                         yaml:"enabled"                         json:"enabled"`
	TemplateID     string                `bson:"template_id"                     yaml:"template_id"                     json:"template_id"`
	TemplateName   string                `bson:"template_name"                   yaml:"template_name"                   json:"template_name"`
	BaseVersion    int                   `bson:"base_version"                    yaml:"base_version"                    json:"base_version"`
	BaseVersionID  string                `bson:"base_version_id"                 yaml:"base_version_id"                 json:"base_version_id"`
	DeltaPatches   []*JSONPatchOperation `bson:"delta_patches"                   yaml:"delta_patches"                   json:"delta_patches"`
	ConflictCount  int                   `bson:"conflict_count"                  yaml:"conflict_count"                  json:"conflict_count"`
	InvalidPatches []*InvalidJSONPatch   `bson:"invalid_patches,omitempty"       yaml:"invalid_patches,omitempty"       json:"invalid_patches,omitempty"`
}

type JSONPatchOperation struct {
	Operation string      `bson:"op"              yaml:"op"              json:"op"`
	Path      string      `bson:"path"            yaml:"path"            json:"path"`
	From      string      `bson:"from,omitempty"  yaml:"from,omitempty"  json:"from,omitempty"`
	Value     interface{} `bson:"value,omitempty" yaml:"value,omitempty" json:"value"`
}

type InvalidJSONPatch struct {
	Patch *JSONPatchOperation `bson:"patch" json:"patch" yaml:"patch"`
	Error string              `bson:"error" json:"error" yaml:"error"`
}

func (w *WorkflowV4) UpdateHash() {
	w.Hash = fmt.Sprintf("%x", w.CalculateHash())
}

func (w *WorkflowV4) CalculateHash() [md5.Size]byte {
	fieldList := make(map[string]interface{})
	ignoringFieldList := []string{"CreatedBy", "CreateTime", "UpdatedBy", "UpdateTime", "Description", "Hash", "DisplayName", "HookCtls", "JiraHookCtls", "MeegoHookCtls", "GeneralHookCtls", "ConcurrencyLimit", "ShareStorages", "NotifyCtls"}
	ignoringFields := sets.NewString(ignoringFieldList...)

	val := reflect.ValueOf(*w)
	for i := 0; i < val.NumField(); i++ {
		fieldType := val.Type().Field(i)
		fieldName := fieldType.Name
		if !ignoringFields.Has(fieldName) {
			fieldValue := val.Field(i).Interface()
			if fieldName == "Stages" {
				fieldValue = stagesWithoutJobNotifyCtls(w.Stages)
			}
			fieldList[fieldName] = fieldValue
		}
	}

	jsonBytes, _ := json.Marshal(fieldList)
	return md5.Sum(jsonBytes)
}

func stagesWithoutJobNotifyCtls(stages []*WorkflowStage) []*WorkflowStage {
	stagesForHash := make([]*WorkflowStage, len(stages))
	for stageIndex, stage := range stages {
		if stage == nil {
			continue
		}

		stageForHash := *stage
		stageForHash.Jobs = make([]*Job, len(stage.Jobs))
		for jobIndex, job := range stage.Jobs {
			if job == nil {
				continue
			}

			jobForHash := *job
			jobForHash.NotifyCtls = nil
			stageForHash.Jobs[jobIndex] = &jobForHash
		}
		stagesForHash[stageIndex] = &stageForHash
	}
	return stagesForHash
}

// FindJob finds a job in a workflow, note that jobType is an optional parameter, simply pass empty string if you don't need to filter by type
func (w *WorkflowV4) FindJob(jobName string, jobType config.JobType) (*Job, error) {
	for _, stage := range w.Stages {
		for _, job := range stage.Jobs {
			// jobType == "" is how we make jobType parameter optional in this function
			if job.Name == jobName && (job.JobType == jobType || jobType == "") {
				return job, nil
			}
		}
	}
	return nil, fmt.Errorf("job [%s] of type [%s] not found in stages", jobName, jobType)
}

type ParameterSettingType string

const (
	StringType      ParameterSettingType = "string"
	ChoiceType      ParameterSettingType = "choice"
	MultiSelectType ParameterSettingType = "multi-select"
	ImageType       ParameterSettingType = "image"
	Script          ParameterSettingType = "script"
	FileType        ParameterSettingType = "file"
	// Deprecated
	ExternalType ParameterSettingType = "external"
)

type WorkflowStage struct {
	ID         string      `bson:"id,omitempty"         yaml:"id,omitempty"         json:"id,omitempty"`
	Name       string      `bson:"name"               yaml:"name"              json:"name"`
	Parallel   bool        `bson:"parallel"           yaml:"parallel"          json:"parallel"`
	Approval   *Approval   `bson:"approval"           yaml:"approval"          json:"approval"`
	ManualExec *ManualExec `bson:"manual_exec"        yaml:"manual_exec"       json:"manual_exec"`
	Jobs       []*Job      `bson:"jobs"               yaml:"jobs"              json:"jobs"`
}

type ManualExec struct {
	Enabled                      bool                          `bson:"enabled"                          yaml:"enabled"                          json:"enabled"`
	ModifyParams                 bool                          `bson:"modify_params"                    yaml:"modify_params"                    json:"modify_params"`
	Excuted                      bool                          `bson:"excuted,omitempty"                yaml:"excuted,omitempty"                json:"excuted,omitempty"`
	ManualExecUsers              []*User                       `bson:"manual_exec_users"                yaml:"manual_exec_users"                json:"manual_exec_users"`
	LarkPersonNotificationConfig *LarkPersonNotificationConfig `bson:"lark_person_notification_config,omitempty" yaml:"lark_person_notification_config,omitempty" json:"lark_person_notification_config,omitempty"`
	NotificationSent             bool                          `bson:"notification_sent,omitempty"      yaml:"notification_sent,omitempty"      json:"notification_sent,omitempty"`
	ManualExectorID              string                        `bson:"manual_exector_id,omitempty"      yaml:"manual_exector_id,omitempty"      json:"manual_exector_id,omitempty"`
	ManualExectorName            string                        `bson:"manual_exector_name,omitempty"    yaml:"manual_exector_name,omitempty"    json:"manual_exector_name,omitempty"`
}

type Approval struct {
	Enabled          bool                `bson:"enabled"                     yaml:"enabled"                       json:"enabled"`
	Status           config.Status       `bson:"status"                      yaml:"status"                        json:"status"`
	Type             config.ApprovalType `bson:"type"                        yaml:"type"                          json:"type"`
	Description      string              `bson:"description"                 yaml:"description"                   json:"description"`
	StartTime        int64               `bson:"start_time"                  yaml:"start_time,omitempty"          json:"start_time,omitempty"`
	EndTime          int64               `bson:"end_time"                    yaml:"end_time,omitempty"            json:"end_time,omitempty"`
	NativeApproval   *NativeApproval     `bson:"native_approval"             yaml:"native_approval,omitempty"     json:"native_approval,omitempty"`
	LarkApproval     *LarkApproval       `bson:"lark_approval"               yaml:"lark_approval,omitempty"       json:"lark_approval,omitempty"`
	DingTalkApproval *DingTalkApproval   `bson:"dingtalk_approval"           yaml:"dingtalk_approval,omitempty"   json:"dingtalk_approval,omitempty"`
	WorkWXApproval   *WorkWXApproval     `bson:"workwx_approval"             yaml:"workwx_approval,omitempty"     json:"workwx_approval,omitempty"`
}

type NativeApproval struct {
	Timeout           int                   `bson:"timeout"                     yaml:"timeout"                    json:"timeout"`
	ApproveUsers      []*User               `bson:"approve_users"               yaml:"approve_users"              json:"approve_users"`
	FloatApproveUsers []*User               `bson:"-"                           yaml:"flat_approve_users"         json:"flat_approve_users"`
	NeededApprovers   int                   `bson:"needed_approvers"            yaml:"needed_approvers"           json:"needed_approvers"`
	RejectOrApprove   config.ApprovalStatus `bson:"reject_or_approve"           yaml:"-"                          json:"reject_or_approve"`
	// InstanceCode: native approval instance code, save for working after restart aslan
	InstanceCode string `bson:"instance_code"               yaml:"instance_code"              json:"instance_code"`
}

type DingTalkApproval struct {
	Timeout int `bson:"timeout"                     yaml:"timeout"                    json:"timeout"`
	// ID: dintalk im app mongodb id
	ID string `bson:"approval_id"                 yaml:"approval_id"                json:"approval_id"`
	// DefaultApprovalInitiator if not set, use workflow task creator as approval initiator
	DefaultApprovalInitiator *DingTalkApprovalUser   `bson:"default_approval_initiator" yaml:"default_approval_initiator" json:"default_approval_initiator"`
	ApprovalNodes            []*DingTalkApprovalNode `bson:"approval_nodes"             yaml:"approval_nodes"             json:"approval_nodes"`
	// InstanceCode: dingtalk approval instance code
	InstanceCode string `bson:"instance_code"              yaml:"instance_code"              json:"instance_code"`
}

type DingTalkApprovalNode struct {
	ApproveUsers    []*DingTalkApprovalUser `bson:"approve_users"               yaml:"approve_users"              json:"approve_users"`
	Type            dingtalk.ApprovalAction `bson:"type"                        yaml:"type"                       json:"type"`
	RejectOrApprove config.ApprovalStatus   `bson:"reject_or_approve"           yaml:"-"                          json:"reject_or_approve"`
}

type DingTalkApprovalUser struct {
	ID              string                `bson:"id"                          yaml:"id"                         json:"id"`
	Name            string                `bson:"name"                        yaml:"name"                       json:"name"`
	Avatar          string                `bson:"avatar"                      yaml:"avatar"                     json:"avatar"`
	RejectOrApprove config.ApprovalStatus `bson:"reject_or_approve,omitempty"           yaml:"-"                          json:"reject_or_approve,omitempty"`
	Comment         string                `bson:"comment,omitempty"                     yaml:"-"                          json:"comment,omitempty"`
	OperationTime   int64                 `bson:"operation_time,omitempty"              yaml:"-"                          json:"operation_time,omitempty"`
}

type LarkApproval struct {
	Timeout int `bson:"timeout"                     yaml:"timeout"                    json:"timeout"`
	// ID: lark im app mongodb id
	ID string `bson:"approval_id"                 yaml:"approval_id"                json:"approval_id"`
	// DefaultApprovalInitiator if not set, use workflow task creator as approval initiator
	DefaultApprovalInitiator *LarkApprovalUser   `bson:"default_approval_initiator" yaml:"default_approval_initiator" json:"default_approval_initiator"`
	ApprovalInitiator        *LarkApprovalUser   `bson:"approval_initiator"           yaml:"approval_initiator"              json:"approval_initiator"`
	ApprovalNodes            []*LarkApprovalNode `bson:"approval_nodes"               yaml:"approval_nodes"              json:"approval_nodes"`
	// InstanceCode: lark approval instance code
	InstanceCode     string                     `bson:"instance_code"               yaml:"instance_code"                  json:"instance_code"`
	ApprovalInstance *lark.ApprovalInstanceData `bson:"approval_instance"           yaml:"approval_instance"              json:"approval_instance"`
	// Deprecated: use ApprovalNodes instead
	ApproveUsers []*LarkApprovalUser `bson:"approve_users"               yaml:"approve_users"              json:"approve_users"`
}

// GetNodeTypeKey get node type key for deduplication
func (l LarkApproval) GetNodeTypeKey() string {
	var keys []string
	for _, node := range l.ApprovalNodes {
		// skip cc node if user or group is not set
		if (node.Type == lark.ApproveTypeStart || node.Type == lark.ApproveTypeEnd) && len(node.CcUsers) == 0 && len(node.CcGroups) == 0 {
			continue
		}
		keys = append(keys, string(node.Type))
	}
	return strings.Join(keys, "-")
}

func (l LarkApproval) GetNodeTypeTitleKey(title string) string {
	nodeTypeKey := l.GetNodeTypeKey()
	title = strings.TrimSpace(title)
	if title == "" {
		return nodeTypeKey
	}

	return fmt.Sprintf("%s-%s", nodeTypeKey, title)
}

// GetLarkApprovalNode convert approval node to lark sdk approval node
func (l LarkApproval) GetLarkApprovalNode() (resp []*lark.ApprovalNode) {
	for _, node := range l.ApprovalNodes {
		if node.Type == lark.ApproveTypeStart || node.Type == lark.ApproveTypeEnd {
			resp = append(resp, &lark.ApprovalNode{
				CcerIDList: func() (re []string) {
					for _, user := range node.CcUsers {
						re = append(re, user.ID)
					}
					return
				}(),
				Type: node.Type,
			})
		} else {
			resp = append(resp, &lark.ApprovalNode{
				ApproverIDList: func() (re []string) {
					for _, user := range node.ApproveUsers {
						re = append(re, user.ID)
					}
					return
				}(),
				Type: node.Type,
			})
		}
	}
	return
}

type LarkApprovalNode struct {
	Type            lark.ApproveType      `bson:"type"                        yaml:"type"                       json:"type"`
	ApproveNodeType lark.ApproveNodeType  `bson:"approve_node_type"           yaml:"approve_node_type"          json:"approve_node_type"`
	ApproveGroups   []*LarkApprovalGroup  `bson:"approve_groups"              yaml:"approve_groups"             json:"approve_groups"`
	ApproveUsers    []*LarkApprovalUser   `bson:"approve_users"               yaml:"approve_users"              json:"approve_users"`
	CcUsers         []*lark.UserInfo      `bson:"cc_users"                    yaml:"cc_users"                   json:"cc_users"`
	CcGroups        []*LarkApprovalGroup  `bson:"cc_groups"                   yaml:"cc_groups"                  json:"cc_groups"`
	RejectOrApprove config.ApprovalStatus `bson:"reject_or_approve"           yaml:"-"                          json:"reject_or_approve"`
}

type LarkApprovalUser struct {
	lark.UserInfo   `bson:",inline"  yaml:",inline"  json:",inline"`
	RejectOrApprove config.ApprovalStatus `bson:"reject_or_approve,omitempty"           yaml:"-"                          json:"reject_or_approve,omitempty"`
	Comment         string                `bson:"comment,omitempty"                     yaml:"-"                          json:"comment,omitempty"`
	OperationTime   int64                 `bson:"operation_time,omitempty"              yaml:"-"                          json:"operation_time,omitempty"`
}

type LarkApprovalGroup struct {
	GroupID   string `bson:"group_id"           yaml:"group_id"          json:"group_id"`
	GroupName string `bson:"group_name"         yaml:"group_name"        json:"group_name"`
}

type WorkWXApproval struct {
	Timeout int `bson:"timeout"                     yaml:"timeout"                    json:"timeout"`
	// ID: workwx im app mongodb id
	ID                  string                 `bson:"approval_id"                  yaml:"approval_id"                 json:"approval_id"`
	CreatorUser         *workwx.ApprovalUser   `bson:"creator_user"                 yaml:"creator_user"                json:"creator_user"`
	ApprovalNodes       []*workwx.ApprovalNode `bson:"approval_nodes"               yaml:"approval_nodes"              json:"approval_nodes"`
	ApprovalNodeDetails []*workwx.ApprovalNode `bson:"approval_node_details"        yaml:"approval_node_details"       json:"approval_node_details"`

	InstanceID string `bson:"instance_id" yaml:"instance_id" json:"instance_id"`
}

type User struct {
	Type            string                `bson:"type"                        yaml:"type"                       json:"type"`
	UserID          string                `bson:"user_id,omitempty"           yaml:"user_id,omitempty"          json:"user_id,omitempty"`
	UserName        string                `bson:"user_name,omitempty"         yaml:"user_name,omitempty"        json:"user_name,omitempty"`
	GroupID         string                `bson:"group_id,omitempty"          yaml:"group_id,omitempty"         json:"group_id,omitempty"`
	GroupName       string                `bson:"group_name,omitempty"        yaml:"group_name,omitempty"       json:"group_name,omitempty"`
	RejectOrApprove config.ApprovalStatus `bson:"reject_or_approve,omitempty" yaml:"-"                          json:"reject_or_approve,omitempty"`
	Comment         string                `bson:"comment,omitempty"           yaml:"-"                          json:"comment,omitempty"`
	OperationTime   int64                 `bson:"operation_time,omitempty"    yaml:"-"                          json:"operation_time,omitempty"`
}

type Job struct {
	ID      string         `bson:"id,omitempty"   yaml:"id,omitempty" json:"id,omitempty"`
	Name    string         `bson:"name"           yaml:"name"         json:"name"`
	JobType config.JobType `bson:"type"           yaml:"type"         json:"type"`
	// only for webhook workflow args to skip some tasks.
	Skipped        bool                     `bson:"skipped"              yaml:"skipped"              json:"skipped"`
	Spec           interface{}              `bson:"spec"                 yaml:"spec"                 json:"spec"`
	RunPolicy      config.JobRunPolicy      `bson:"run_policy"           yaml:"run_policy"           json:"run_policy"`
	ErrorPolicy    *JobErrorPolicy          `bson:"error_policy"         yaml:"error_policy"         json:"error_policy"`
	ExecutePolicy  *JobExecutePolicy        `bson:"execute_policy"       yaml:"execute_policy"       json:"execute_policy"`
	ServiceModules []*WorkflowServiceModule `bson:"service_modules"                                  json:"service_modules"`
	NotifyCtls     []*NotifyCtl             `bson:"notify_ctls,omitempty" yaml:"notify_ctls,omitempty" json:"notify_ctls,omitempty"`
}

type JobErrorPolicy struct {
	Policy        config.JobErrorPolicy `bson:"policy"         yaml:"policy"         json:"policy"`
	MaximumRetry  int                   `bson:"maximum_retry"  yaml:"maximum_retry"  json:"maximum_retry"`
	ApprovalUsers []*User               `bson:"approval_users" yaml:"approval_users" json:"approval_users"`
}

type JobExecuteRule struct {
	Field string `bson:"field" json:"field"`
	Verb  string `bson:"verb"  json:"verb"`
	Value string `bson:"value" json:"value"`
}

type JobExecutePolicy struct {
	Type      config.JobExecutePolicyType      `bson:"type"       json:"type"       yaml:"type"`
	MatchRule config.JobExecutePolicyMatchRule `bson:"match_rule" json:"match_rule" yaml:"match_rule"`
	Rules     []*JobExecuteRule                `bson:"rules"      json:"rules"      yaml:"rules"`
}

type WorkflowServiceModule struct {
	ServiceWithModule `bson:",inline" json:",inline"`
	CodeInfo          []*types.Repository `bson:"code_info"      json:"code_info"`
	Artifacts         []string            `bson:"artifacts"      json:"artifacts"`
}

func (s *WorkflowServiceModule) GetKey() string {
	return fmt.Sprintf("%s-%s", s.ServiceName, s.ServiceModule)
}

type CustomDeployJobSpec struct {
	Namespace          string `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	ClusterID          string `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	ClusterSource      string `bson:"cluster_source"         json:"cluster_source"        yaml:"cluster_source"`
	DockerRegistryID   string `bson:"docker_registry_id"     json:"docker_registry_id"    yaml:"docker_registry_id"`
	SkipCheckRunStatus bool   `bson:"skip_check_run_status"  json:"skip_check_run_status" yaml:"skip_check_run_status"`
	// support two sources, runtime/fixed.
	Source string `bson:"source"                 json:"source"                yaml:"source"`
	// unit is minute.
	Timeout       int64            `bson:"timeout"                json:"timeout"               yaml:"timeout"`
	Targets       []*DeployTargets `bson:"targets"                json:"targets"               yaml:"targets"`
	TargetOptions []*DeployTargets `bson:"target_options"         json:"target_options"        yaml:"target_options"`
}

type DeployTargets struct {
	// workload_type/workload_name/container_name.
	Target    string `bson:"target"           json:"target"            yaml:"target"`
	Image     string `bson:"image,omitempty"  json:"image,omitempty"   yaml:"image,omitempty"`
	ImageName string `bson:"image_name,omitempty"  json:"image_name,omitempty"   yaml:"image_name,omitempty"`
}

type PluginJobSpec struct {
	Plugin          *PluginTemplate      `bson:"plugin"                   yaml:"plugin"                  json:"plugin"`
	AdvancedSetting *JobAdvancedSettings `bson:"advanced_setting"         yaml:"advanced_setting"        json:"advanced_setting"`
	// Deprecated
	Properties *JobProperties `bson:"properties"               yaml:"properties"              json:"properties"`
}

type FreestyleVariableGroup struct {
	Name    string              `bson:"name"     yaml:"name"     json:"name"`
	Repos   []*types.Repository `bson:"repos"    yaml:"repos"    json:"repos"`
	KeyVals RuntimeKeyValList   `bson:"key_vals" yaml:"key_vals" json:"key_vals"`
}

type FreestyleJobSpec struct {
	FreestyleJobType config.FreeStyleJobType `bson:"freestyle_type"       yaml:"freestyle_type"      json:"freestyle_type"`
	ServiceSource    config.DeploySourceType `bson:"source"               yaml:"source"              json:"source"`
	// 当 ServiceSource 为 fromjob 时需要，指定部署镜像来源是上游哪一个构建任务
	JobName string `bson:"job_name"             yaml:"job_name"             json:"job_name"`
	// 代码信息
	RefRepos bool                `bson:"ref_repos"            yaml:"ref_repos"           json:"ref_repos"`
	Repos    []*types.Repository `bson:"repos"                yaml:"repos"               json:"repos"`
	// 自定义变量
	Envs           RuntimeKeyValList         `bson:"envs"                   json:"envs"                  yaml:"envs"`
	VariableGroups []*FreestyleVariableGroup `bson:"variable_groups,omitempty" yaml:"variable_groups,omitempty" json:"variable_groups,omitempty"`
	// 脚本
	Script     string           `bson:"script"         yaml:"script"       json:"script"`
	ScriptType types.ScriptType `bson:"script_type"    yaml:"script_type"  json:"script_type"`
	// 文件存储
	ObjectStorageUpload *ObjectStorageUpload `bson:"object_storage_upload"  yaml:"object_storage_upload" json:"object_storage_upload"`

	DefaultServices []*ServiceWithModule    `bson:"default_services"     yaml:"default_services"    json:"default_services"`
	Services        []*FreeStyleServiceInfo `bson:"services"             yaml:"services"            json:"services"`
	// save the origin quoted job name
	OriginJobName string `bson:"origin_job_name"      yaml:"origin_job_name"     json:"origin_job_name"`

	Runtime         *RuntimeInfo                  `bson:"runtime"              yaml:"runtime"             json:"runtime"`
	AdvancedSetting *FreestyleJobAdvancedSettings `bson:"advanced_setting"     yaml:"advanced_setting"    json:"advanced_setting"`

	// Deprecated
	Steps []*Step `bson:"steps"                yaml:"steps"               json:"steps"`
	// Deprecated
	Properties *JobProperties `bson:"properties"           yaml:"properties"          json:"properties"`
	// Deprecated
	Outputs []*Output `bson:"outputs"              yaml:"outputs"             json:"outputs"`
}

type RuntimeInfo struct {
	// 基础设施
	Infrastructure string `bson:"infrastructure"         json:"infrastructure"        yaml:"infrastructure"`
	// 操作系统 （基础设施为集群时）
	BuildOS   string `bson:"build_os"               json:"build_os"              yaml:"build_os,omitempty"`
	ImageFrom string `bson:"image_from"             json:"image_from"            yaml:"image_from,omitempty"`
	ImageID   string `bson:"image_id"               json:"image_id"              yaml:"image_id,omitempty"`
	// 依赖的软件包
	Installs []*Item `bson:"installs" json:"installs" yaml:"installs"`
	// 执行主机
	VMLabels []string `bson:"vm_labels" json:"vm_labels" yaml:"vm_labels"`
}

type FreestyleJobAdvancedSettings struct {
	*JobAdvancedSettings `bson:",inline" json:",inline" yaml:",inline"`

	Outputs []*Output `bson:"outputs" yaml:"outputs" json:"outputs"`
}

type FreeStyleServiceInfo struct {
	ServiceWithModule `bson:",inline"                   yaml:",inline"               json:",inline"`
	Repos             []*types.Repository `bson:"repos"                     yaml:"repos"                 json:"repos"`
	KeyVals           RuntimeKeyValList   `bson:"key_vals"                  yaml:"key_vals"              json:"key_vals"`
}

func (i *FreeStyleServiceInfo) GetKey() string {
	if i == nil {
		return ""
	}
	return i.ServiceName + "-" + i.ServiceModule
}

type ZadigBuildJobSpec struct {
	Source                  config.DeploySourceType `bson:"source"                     yaml:"source"                      json:"source"`
	JobName                 string                  `bson:"job_name"                   yaml:"job_name"                    json:"job_name"`
	OriginJobName           string                  `bson:"origin_job_name"            yaml:"origin_job_name"             json:"origin_job_name"`
	RefRepos                bool                    `bson:"ref_repos"                  yaml:"ref_repos"                   json:"ref_repos"`
	DockerRegistryID        string                  `bson:"docker_registry_id"         yaml:"docker_registry_id"          json:"docker_registry_id"`
	DefaultServiceAndBuilds []*ServiceAndBuild      `bson:"default_service_and_builds" yaml:"default_service_and_builds"  json:"default_service_and_builds"`
	ServiceAndBuilds        []*ServiceAndBuild      `bson:"service_and_builds"         yaml:"service_and_builds"          json:"service_and_builds"`
	ServiceAndBuildsOptions []*ServiceAndBuild      `bson:"service_and_builds_options" yaml:"service_and_builds_options"  json:"service_and_builds_options"`
	ServiceWithModule       `bson:",inline"                    yaml:",inline"                     json:",inline"`
}

type ServiceAndBuild struct {
	ServiceName      string              `bson:"service_name"        yaml:"service_name"         json:"service_name"`
	ServiceModule    string              `bson:"service_module"      yaml:"service_module"       json:"service_module"`
	BuildName        string              `bson:"build_name"          yaml:"build_name"           json:"build_name"`
	Image            string              `bson:"image"               yaml:"-"                    json:"image"`
	Package          string              `bson:"package"             yaml:"-"                    json:"package"`
	ImageName        string              `bson:"image_name"          yaml:"image_name"           json:"image_name"`
	KeyVals          RuntimeKeyValList   `bson:"key_vals"            yaml:"key_vals"             json:"key_vals"`
	Repos            []*types.Repository `bson:"repos"               yaml:"repos"                json:"repos"`
	ShareStorageInfo *ShareStorageInfo   `bson:"share_storage_info"  yaml:"share_storage_info"   json:"share_storage_info"`
}

func (i *ServiceAndBuild) GetKey() string {
	if i == nil {
		return ""
	}
	return i.ServiceName + "-" + i.ServiceModule
}

type ZadigDeployJobSpec struct {
	Env                         string                       `bson:"env"                      yaml:"env"                         json:"env"`
	EnvOptions                  []*ZadigDeployEnvInformation `bson:"-"                        yaml:"env_options"                 json:"env_options"`
	Production                  bool                         `bson:"production"               yaml:"production"                  json:"production"`
	DeployType                  string                       `bson:"deploy_type"              yaml:"deploy_type,omitempty"       json:"deploy_type"`
	SkipCheckRunStatus          bool                         `bson:"skip_check_run_status"    yaml:"skip_check_run_status"       json:"skip_check_run_status"`
	SkipCheckHelmWorkloadStatus bool                         `bson:"skip_check_helm_workload_status" yaml:"skip_check_helm_workload_status" json:"skip_check_helm_workload_status"`
	// fromjob/runtime, runtime 表示运行时输入，fromjob 表示从上游构建任务中获取
	Source         config.DeploySourceType `bson:"source"     yaml:"source"     json:"source"`
	EnvSource      config.ParamSourceType  `bson:"env_source" yaml:"env_source" json:"env_source"`
	DeployContents []config.DeployContent  `bson:"deploy_contents"     yaml:"deploy_contents"     json:"deploy_contents"`
	// 当 source 为 fromjob 时需要，指定部署镜像来源是上游哪一个构建任务
	JobName string `bson:"job_name"             yaml:"job_name"             json:"job_name"`
	// save the origin quoted job name
	OriginJobName string               `bson:"origin_job_name"      yaml:"origin_job_name"      json:"origin_job_name"`
	VersionName   string               `bson:"version_name"         yaml:"version_name"         json:"version_name"`
	Services      []*DeployServiceInfo `bson:"services"             yaml:"services"             json:"services"`
	// k8s type service only configuration, this is the field to save variable config for each service. The logic is:
	// 1. if the service is not in the config, use the variable info in the env/service definition
	// 2. if the service is in the config, but the VariableConfigs field is empty, still use everything in the env/service
	// 3. if the VariableConfigs is not empty, only show the variables defined in the DeployServiceVariableConfig field
	ServiceVariableConfig DeployServiceVariableConfigList `bson:"service_variable_config"             yaml:"service_variable_config"             json:"service_variable_config"`

	// helm only field
	ValueMergeStrategy  config.ValueMergeStrategy `bson:"value_merge_strategy"             json:"value_merge_strategy"                yaml:"value_merge_strategy"`
	ValueSyncStrategy   config.ValueSyncStrategy  `bson:"value_sync_strategy"              json:"value_sync_strategy"                 yaml:"value_sync_strategy"`
	MergeStrategySource config.ParamSourceType    `bson:"merge_strategy_source"            json:"merge_strategy_source"               yaml:"merge_strategy_source"`

	// YAML deploy only field
	YAMLMergeStrategy config.YAMLMergeStrategy `bson:"yaml_merge_strategy"            json:"yaml_merge_strategy"               yaml:"yaml_merge_strategy"`

	// TODO: Deprecated in 2.3.0, this field is now used for saving the default service module info for deployment.
	DefaultServices []*ServiceAndImage `bson:"service_and_images" yaml:"service_and_images" json:"service_and_images"`
}

type ServiceAndVMDeploy struct {
	Repos              []*types.Repository        `bson:"repos"                 yaml:"repos"                     json:"repos"`
	ServiceName        string                     `bson:"service_name"          yaml:"service_name"              json:"service_name"`
	ServiceModule      string                     `bson:"service_module"        yaml:"service_module"            json:"service_module"`
	DeployName         string                     `bson:"deploy_name"           yaml:"deploy_name"               json:"deploy_name"`
	DeployArtifactType types.VMDeployArtifactType `bson:"deploy_artifact_type"  yaml:"deploy_artifact_type"      json:"deploy_artifact_type"`
	ArtifactURL        string                     `bson:"artifact_url"          yaml:"artifact_url"              json:"artifact_url"`
	FileName           string                     `bson:"file_name"             yaml:"file_name"                 json:"file_name"`
	Image              string                     `bson:"image"                 yaml:"image"                     json:"image"`
	KeyVals            RuntimeKeyValList          `bson:"key_vals"              yaml:"key_vals"                  json:"key_vals"`
	TaskID             int                        `bson:"task_id"               yaml:"task_id"                   json:"task_id"`
	WorkflowType       config.PipelineType        `bson:"workflow_type"         yaml:"workflow_type"             json:"workflow_type"`
	WorkflowName       string                     `bson:"workflow_name"         yaml:"workflow_name"             json:"workflow_name"`
	JobTaskName        string                     `bson:"job_task_name"         yaml:"job_task_name"             json:"job_task_name"`
}

type ZadigVMDeployJobSpec struct {
	Env                        string                         `bson:"env"                    yaml:"env"                    json:"env"`
	Production                 bool                           `bson:"-"                      yaml:"-"                      json:"production"`
	EnvAlias                   string                         `bson:"-"                      yaml:"-"                      json:"env_alias"`
	EnvSource                  config.ParamSourceType         `bson:"env_source"             yaml:"env_source"             json:"env_source"`
	RefRepos                   bool                           `bson:"ref_repos"              yaml:"ref_repos"                   json:"ref_repos"`
	EnvOptions                 []*ZadigVMDeployEnvInformation `bson:"-"                      yaml:"env_options"            json:"env_options"`
	S3StorageID                string                         `bson:"s3_storage_id"          yaml:"s3_storage_id"          json:"s3_storage_id"`
	DockerRegistryID           string                         `bson:"docker_registry_id"     yaml:"docker_registry_id"          json:"docker_registry_id"`
	DefaultServiceAndVMDeploys []*ServiceAndVMDeploy          `bson:"default_service_and_vm_deploys" yaml:"default_service_and_vm_deploys" json:"default_service_and_vm_deploys"`
	ServiceAndVMDeploys        []*ServiceAndVMDeploy          `bson:"service_and_vm_deploys" yaml:"service_and_vm_deploys" json:"service_and_vm_deploys"`
	ServiceAndVMDeploysOptions []*ServiceAndVMDeploy          `bson:"service_and_vm_deploys_options" yaml:"service_and_vm_deploys_options" json:"service_and_vm_deploys_options"`
	// fromjob/runtime, runtime 表示运行时输入，fromjob 表示从上游构建任务中获取
	Source config.DeploySourceType `bson:"source"     yaml:"source"     json:"source"`
	// 当 source 为 fromjob 时需要，指定部署镜像来源是上游哪一个构建任务
	JobName string `bson:"job_name"             yaml:"job_name"             json:"job_name"`
	// save the origin quoted job name
	OriginJobName string `bson:"origin_job_name"      yaml:"origin_job_name"      json:"origin_job_name"`
}

type ZadigHelmChartDeployJobSpec struct {
	Env                string                           `bson:"env"                      yaml:"env"                         json:"env"`
	Production         bool                             `bson:"production"               yaml:"production"                  json:"production"`
	EnvAlias           string                           `bson:"-"                        yaml:"-"                           json:"env_alias"`
	EnvOptions         []*ZadigHelmDeployEnvInformation `bson:"-"                        yaml:"env_options"                 json:"env_options"`
	EnvSource          string                           `bson:"env_source"               yaml:"env_source"                  json:"env_source"`
	SkipCheckRunStatus bool                             `bson:"skip_check_run_status"    yaml:"skip_check_run_status"       json:"skip_check_run_status"`
	DeployHelmCharts   []*DeployHelmChart               `bson:"deploy_helm_charts"       yaml:"deploy_helm_charts"          json:"deploy_helm_charts"`
}

type DeployHelmChart struct {
	ReleaseName  string `bson:"release_name"          yaml:"release_name"             json:"release_name"`
	ChartRepo    string `bson:"chart_repo"            yaml:"chart_repo"               json:"chart_repo"`
	ChartName    string `bson:"chart_name"            yaml:"chart_name"               json:"chart_name"`
	ChartVersion string `bson:"chart_version"         yaml:"chart_version"            json:"chart_version"`
	ValuesYaml   string `bson:"values_yaml"           yaml:"values_yaml"              json:"values_yaml"`
	OverrideKVs  string `bson:"override_kvs"          yaml:"override_kvs"             json:"override_kvs"` // used for helm services, json-encoded string of kv value
}

type DeployBasicInfo struct {
	ServiceName    string                        `bson:"service_name"                     yaml:"service_name"                        json:"service_name"`
	DeployStrategy setting.ServiceDeployStrategy `bson:"deploy_strategy"                     yaml:"deploy_strategy"                        json:"deploy_strategy"`
	Modules        []*DeployModuleInfo           `bson:"modules"                          yaml:"modules"                             json:"modules"`
	Deployed       bool                          `bson:"deployed"                         yaml:"deployed"                            json:"deployed"`
	AutoSync       bool                          `bson:"-"                                yaml:"auto_sync"                           json:"auto_sync"`
	UpdateConfig   bool                          `bson:"update_config"                    yaml:"update_config"                       json:"update_config"`
	Updatable      bool                          `bson:"-"                                yaml:"updatable"                           json:"updatable"`
}

type DeployOptionInfo struct {
	DeployBasicInfo `bson:",inline"  yaml:",inline"  json:",inline"`

	NewModules         []string `bson:"-" yaml:"new_modules,omitempty" json:"new_modules,omitempty"`
	CurrentReleaseName string   `bson:"current_release_name"          yaml:"current_release_name"             json:"current_release_name"`
	LatestReleaseName  string   `bson:"latest_release_name"           yaml:"latest_release_name"              json:"latest_release_name"`

	EnvVariable     *DeployVariableInfo `bson:"env_variable"            yaml:"env_variable"              json:"env_variable"`
	ServiceVariable *DeployVariableInfo `bson:"service_variable"        yaml:"service_variable"          json:"service_variable"`
}

type DeployServiceInfo struct {
	DeployBasicInfo `bson:",inline"  yaml:",inline"  json:",inline"`

	DeployVariableInfo `bson:",inline"  yaml:",inline"  json:",inline"`
}

type DeployServiceVariableConfig struct {
	DeployBasicInfo `bson:",inline"  yaml:",inline"  json:",inline"`

	// VariableConfigs used to determine if a variable is visible to the workflow user.
	VariableConfigs []*DeployVariableConfig `bson:"variable_configs"                 yaml:"variable_configs,omitempty"          json:"variable_configs,omitempty"`
	// UpgradeCRD controls whether CRDs in the helm chart are upgraded, nil means true
	UpgradeCRD *bool `bson:"upgrade_crd,omitempty"              yaml:"upgrade_crd,omitempty"               json:"upgrade_crd,omitempty"`
}

type DeployServiceVariableConfigList []*DeployServiceVariableConfig

type DeployVariableInfo struct {
	ValueMergeStrategy config.ValueMergeStrategy `bson:"value_merge_strategy,omitempty" json:"value_merge_strategy,omitempty" yaml:"value_merge_strategy,omitempty"`
	YAMLMergeStrategy  config.YAMLMergeStrategy  `bson:"yaml_merge_strategy,omitempty" json:"yaml_merge_strategy,omitempty" yaml:"yaml_merge_strategy,omitempty"`

	VariableKVs []*commontypes.RenderVariableKV `bson:"variable_kvs"                     yaml:"variable_kvs"              json:"variable_kvs"`
	OverrideKVs string                          `bson:"override_kvs"                     yaml:"override_kvs"              json:"override_kvs"` // used for helm services, json-encoded string of kv value

	SourceGitRepo *CreateFromRepo `bson:"source_git_repo,omitempty" json:"source_git_repo,omitempty" yaml:"source_git_repo,omitempty"`

	// final yaml for both helm and k8s service to deploy
	VariableYaml string `bson:"variable_yaml"                    yaml:"variable_yaml"                       json:"variable_yaml"`
}

type DeployModuleInfo struct {
	ServiceModule string `bson:"service_module"      yaml:"service_module"   json:"service_module"`
	Image         string `bson:"image"               yaml:"image"            json:"image"`
	ImageName     string `bson:"image_name"          yaml:"image_name"       json:"image_name"`
}

type DeployVariableConfig struct {
	VariableKey string `bson:"variable_key"                     json:"variable_key"                        yaml:"variable_key"`
	Source      string `bson:"source"                           json:"source"                              yaml:"source"`
	Value       string `bson:"value"                            json:"value"                               yaml:"value"`
}

type ServiceKeyVal struct {
	Key          string               `bson:"key"                       json:"key"                         yaml:"key"`
	Value        interface{}          `bson:"value"                     json:"value"                       yaml:"value"`
	Type         ParameterSettingType `bson:"type,omitempty"            json:"type,omitempty"              yaml:"type"`
	ChoiceOption []string             `bson:"choice_option,omitempty"   json:"choice_option,omitempty"     yaml:"choice_option,omitempty"`
	ChoiceValue  []string             `bson:"choice_value,omitempty"    json:"choice_value,omitempty"      yaml:"choice_value,omitempty"`
	IsCredential bool                 `bson:"is_credential"             json:"is_credential"               yaml:"is_credential"`
}

type ServiceAndImage struct {
	ServiceName   string `bson:"service_name"        yaml:"service_name"     json:"service_name"`
	ServiceModule string `bson:"service_module"      yaml:"service_module"   json:"service_module"`
	Image         string `bson:"image"               yaml:"image"            json:"image"`
	ImageName     string `bson:"image_name"          yaml:"image_name"       json:"image_name"`
}

type ServiceWithModuleAndImage struct {
	ServiceName    string              `bson:"service_name"        yaml:"service_name"     json:"service_name"`
	ServiceModules []*DeployModuleInfo `bson:"service_modules"     yaml:"service_modules"  json:"service_modules"`
}

type ZadigRestartJobSpec struct {
	Env string `bson:"env"                      yaml:"env"                         json:"env"`
	// fromjob/runtime/fixed, runtime 表示运行时输入，fromjob 表示从上游构建任务中获取
	EnvSource config.DeploySourceType `bson:"env_source" yaml:"env_source" json:"env_source"`
	// 当 source 为 fromjob 时需要，指定部署镜像来源是上游哪一个构建任务
	EnvJobName         string                        `bson:"env_job_name"             yaml:"env_job_name"             json:"env_job_name"`
	EnvOptions         []*ZadigRestartEnvInformation `bson:"-"                        yaml:"env_options"                 json:"env_options"`
	Production         bool                          `bson:"production"               yaml:"production"                  json:"production"`
	DeployType         string                        `bson:"deploy_type"              yaml:"deploy_type,omitempty"       json:"deploy_type"`
	SkipCheckRunStatus bool                          `bson:"skip_check_run_status"    yaml:"skip_check_run_status"       json:"skip_check_run_status"`
	// fromjob/runtime, runtime 表示运行时输入，fromjob 表示从上游构建任务中获取
	Source config.DeploySourceType `bson:"source"     yaml:"source"     json:"source"`
	// 当 source 为 fromjob 时需要，指定部署镜像来源是上游哪一个构建任务
	JobName string `bson:"job_name"             yaml:"job_name"             json:"job_name"`
	// save the origin quoted job name
	OriginJobName string   `bson:"origin_job_name"      yaml:"origin_job_name"      json:"origin_job_name"`
	Services      []string `bson:"services"             yaml:"services"             json:"services"`
}

type ZadigDistributeImageJobSpec struct {
	// fromjob/runtime, `runtime` means runtime input, `fromjob` means that it is obtained from the upstream build job
	Source config.DeploySourceType `bson:"source"     yaml:"source"     json:"source"`
	// required when source is `fromjob`, specify which upstream build job the distribution image source is
	JobName          string                       `bson:"job_name"                       json:"job_name"                      yaml:"job_name"`
	DistributeMethod config.DistributeImageMethod `bson:"distribute_method"              json:"distribute_method"             yaml:"distribute_method"`
	// not required when source is fromjob, directly obtained from upstream build job information
	SourceRegistryID string              `bson:"source_registry_id"             json:"source_registry_id"            yaml:"source_registry_id"`
	TargetRegistryID string              `bson:"target_registry_id"             json:"target_registry_id"            yaml:"target_registry_id"`
	Targets          []*DistributeTarget `bson:"targets"                        json:"targets"                       yaml:"targets"`
	TargetOptions    []*DistributeTarget `bson:"target_options"                 json:"target_options"                yaml:"target_options"`
	// unit is minute.
	Timeout                  int64  `bson:"timeout"                        json:"timeout"                       yaml:"timeout"`
	ClusterID                string `bson:"cluster_id"                     json:"cluster_id"                    yaml:"cluster_id"`
	ClusterSource            string `bson:"cluster_source"                 json:"cluster_source"                yaml:"cluster_source"`
	StrategyID               string `bson:"strategy_id"                    json:"strategy_id"                   yaml:"strategy_id"`
	EnableTargetImageTagRule bool   `bson:"enable_target_image_tag_rule" json:"enable_target_image_tag_rule" yaml:"enable_target_image_tag_rule"`
	TargetImageTagRule       string `bson:"target_image_tag_rule"        json:"target_image_tag_rule"        yaml:"target_image_tag_rule"`

	CustomAnnotations []*util.KeyValue `bson:"custom_annotations" json:"custom_annotations" yaml:"custom_annotations"`
	CustomLabels      []*util.KeyValue `bson:"custom_labels"      json:"custom_labels"      yaml:"custom_labels"`
	Architecture      string           `bson:"architecture"               json:"architecture"               yaml:"architecture"`
	// ImageConcurrencyLimit limits concurrent images within this job; zero means unlimited.
	ImageConcurrencyLimit int `bson:"image_concurrency_limit" json:"image_concurrency_limit" yaml:"image_concurrency_limit"`
}

type DistributeTarget struct {
	ServiceName   string `bson:"service_name"              yaml:"service_name"               json:"service_name"`
	ServiceModule string `bson:"service_module"            yaml:"service_module"             json:"service_module"`
	SourceTag     string `bson:"source_tag,omitempty"      yaml:"source_tag,omitempty"       json:"source_tag,omitempty"`
	TargetTag     string `bson:"target_tag,omitempty"      yaml:"target_tag,omitempty"       json:"target_tag,omitempty"`
	ImageName     string `bson:"image_name,omitempty"      yaml:"image_name,omitempty"       json:"image_name,omitempty"`
	SourceImage   string `bson:"source_image,omitempty"    yaml:"source_image,omitempty"     json:"source_image,omitempty"`
	TargetImage   string `bson:"target_image,omitempty"    yaml:"target_image,omitempty"     json:"target_image,omitempty"`
	// if UpdateTag was false, use SourceTag as TargetTag.
	UpdateTag bool `bson:"update_tag"                yaml:"update_tag"                json:"update_tag"`
}

type ZadigTestingJobSpec struct {
	TestType      config.TestModuleType   `bson:"test_type"         yaml:"test_type"         json:"test_type"`
	Source        config.DeploySourceType `bson:"source"            yaml:"source"            json:"source"`
	JobName       string                  `bson:"job_name"          yaml:"job_name"          json:"job_name"`
	OriginJobName string                  `bson:"origin_job_name"   yaml:"origin_job_name"   json:"origin_job_name"`
	RefRepos      bool                    `bson:"ref_repos"         yaml:"ref_repos"         json:"ref_repos"`
	// selected service in service testing
	DefaultServices []*ServiceTestTarget `bson:"target_services"   yaml:"target_services"   json:"target_services"`
	// field for non-service tests.
	TestModules       []*TestModule `bson:"test_modules"        yaml:"test_modules"        json:"test_modules"`
	TestModuleOptions []*TestModule `bson:"test_module_options" yaml:"test_module_options" json:"test_module_options"`
	// in config: this is the test infos for all the services
	ServiceAndTests    []*ServiceAndTest `bson:"service_and_tests"    yaml:"service_and_tests"    json:"service_and_tests"`
	ServiceTestOptions []*ServiceAndTest `bson:"service_test_options" yaml:"service_test_options" json:"service_test_options"`
}

type ServiceAndTest struct {
	ServiceName   string `bson:"service_name"        yaml:"service_name"     json:"service_name"`
	ServiceModule string `bson:"service_module"      yaml:"service_module"   json:"service_module"`
	*TestModule   `bson:",inline"  yaml:",inline"  json:",inline"`
}

func (s *ServiceAndTest) GetKey() string {
	if s == nil {
		return ""
	}
	return s.ServiceName + "-" + s.ServiceModule
}

type ServiceTestTarget struct {
	ServiceName   string `bson:"service_name"        yaml:"service_name"     json:"service_name"`
	ServiceModule string `bson:"service_module"      yaml:"service_module"   json:"service_module"`

	Repos []*types.Repository `bson:"repos,omitempty" yaml:"repos,omitempty" json:"repos,omitempty"`
}

func (s *ServiceTestTarget) GetKey() string {
	if s == nil {
		return ""
	}
	return s.ServiceName + "-" + s.ServiceModule
}

type TestModule struct {
	Name             string              `bson:"name"                yaml:"name"             json:"name"`
	ProjectName      string              `bson:"project_name"        yaml:"project_name"     json:"project_name"`
	KeyVals          RuntimeKeyValList   `bson:"key_vals"            yaml:"key_vals"         json:"key_vals"`
	Repos            []*types.Repository `bson:"repos"               yaml:"repos"            json:"repos"`
	ShareStorageInfo *ShareStorageInfo   `bson:"share_storage_info"   yaml:"share_storage_info"   json:"share_storage_info"`
}

type ZadigScanningJobSpec struct {
	ScanningType  config.ScanningModuleType `bson:"scanning_type"    yaml:"scanning_type"    json:"scanning_type"`
	Source        config.DeploySourceType   `bson:"source"           yaml:"source"           json:"source"`
	JobName       string                    `bson:"job_name"         yaml:"job_name"         json:"job_name"`
	OriginJobName string                    `bson:"origin_job_name"  yaml:"origin_job_name"  json:"origin_job_name"`
	RefRepos      bool                      `bson:"ref_repos"        yaml:"ref_repos"        json:"ref_repos"`
	// Scannings used only for normal scanning. for service scanning we use
	Scannings       []*ScanningModule `bson:"scannings"        yaml:"scannings"        json:"scannings"`
	ScanningOptions []*ScanningModule `bson:"scanning_options" yaml:"scanning_options" json:"scanning_options"`
	// ServiceAndScannings is the configured field for this job. It includes all the services along with its configured scanning.
	ServiceAndScannings    []*ServiceAndScannings `bson:"service_and_scannings"    yaml:"service_and_scannings"    json:"service_and_scannings"`
	ServiceScanningOptions []*ServiceAndScannings `bson:"service_scanning_options" yaml:"service_scanning_options" json:"service_scanning_options"`
	// selected service in service scanning
	DefaultServices []*ServiceTestTarget `bson:"target_services"   yaml:"target_services"   json:"target_services"`
}

type ServiceAndScannings struct {
	ServiceName     string `bson:"service_name"        yaml:"service_name"     json:"service_name"`
	ServiceModule   string `bson:"service_module"      yaml:"service_module"   json:"service_module"`
	*ScanningModule `bson:",inline"  yaml:",inline"  json:",inline"`
}

func (s *ServiceAndScannings) GetKey() string {
	if s == nil {
		return ""
	}
	return s.ServiceName + "-" + s.ServiceModule
}

type ScanningModule struct {
	Name             string              `bson:"name"                yaml:"name"             json:"name"`
	ProjectName      string              `bson:"project_name"        yaml:"project_name"     json:"project_name"`
	Repos            []*types.Repository `bson:"repos"               yaml:"repos"            json:"repos"`
	KeyVals          RuntimeKeyValList   `bson:"key_vals"            yaml:"key_vals"         json:"key_vals"`
	ShareStorageInfo *ShareStorageInfo   `bson:"share_storage_info"   yaml:"share_storage_info"   json:"share_storage_info"`
}

func (s *ScanningModule) GetReposWithoutCredentials() []*types.Repository {
	if s == nil {
		return []*types.Repository{}
	}
	resp := make([]*types.Repository, 0, len(s.Repos))
	for _, repo := range s.Repos {
		if repo == nil {
			continue
		}
		sanitized := *repo
		sanitized.OauthToken = ""
		sanitized.Username = ""
		sanitized.Password = ""
		sanitized.SSHKey = ""
		sanitized.PrivateAccessToken = ""
		resp = append(resp, &sanitized)
	}
	return resp
}

type BlueGreenDeployJobSpec struct {
	ClusterID        string             `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	Namespace        string             `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	DockerRegistryID string             `bson:"docker_registry_id"     json:"docker_registry_id"    yaml:"docker_registry_id"`
	Targets          []*BlueGreenTarget `bson:"targets"                json:"targets"               yaml:"targets"`
}

type BlueGreenDeployV2JobSpec struct {
	Version        string                                `bson:"version"               json:"version"              yaml:"version"`
	Production     bool                                  `bson:"production"            json:"production"           yaml:"production"`
	Env            string                                `bson:"env"                   json:"env"                  yaml:"env"`
	EnvOptions     []*ZadigBlueGreenDeployEnvInformation `bson:"-"                     json:"env_options"          yaml:"env_options"`
	Source         string                                `bson:"source"                json:"source"               yaml:"source"`
	Services       []*BlueGreenDeployV2Service           `bson:"services"              json:"services"             yaml:"services"`
	ServiceOptions []*BlueGreenDeployV2Service           `bson:"service_options"       json:"service_options"      yaml:"service_options"`
}

type BlueGreenDeployV2ServiceModuleAndImage struct {
	ServiceModule string `bson:"service_module" json:"service_module" yaml:"service_module"`
	Image         string `bson:"image"          json:"image"          yaml:"image"`
	// Following fields only save for frontend
	ImageName string `bson:"image_name"     json:"image_name"     yaml:"image_name"`
	// Name is the service module name for the sake of old data.
	Name        string `bson:"name"           json:"name"           yaml:"name"`
	ServiceName string `bson:"service_name"   json:"service_name"   yaml:"service_name"`
	Value       string `bson:"value"          json:"value"          yaml:"value"`
}

type BlueGreenDeployV2Service struct {
	// ServiceName is zadig service name
	ServiceName         string                                    `bson:"service_name" json:"service_name" yaml:"service_name"`
	BlueServiceYaml     string                                    `bson:"blue_service_yaml" json:"blue_service_yaml" yaml:"blue_service_yaml"`
	BlueServiceName     string                                    `bson:"blue_service_name,omitempty" json:"blue_service_name,omitempty" yaml:"blue_service_name,omitempty"`
	BlueDeploymentYaml  string                                    `bson:"blue_deployment_yaml,omitempty" json:"blue_deployment_yaml,omitempty" yaml:"blue_deployment_yaml,omitempty"`
	BlueDeploymentName  string                                    `bson:"blue_deployment_name,omitempty" json:"blue_deployment_name,omitempty" yaml:"blue_deployment_name,omitempty"`
	GreenDeploymentName string                                    `bson:"green_deployment_name,omitempty" json:"green_deployment_name,omitempty" yaml:"green_deployment_name,omitempty"`
	GreenServiceName    string                                    `bson:"green_service_name,omitempty" json:"green_service_name,omitempty" yaml:"green_service_name,omitempty"`
	ServiceAndImage     []*BlueGreenDeployV2ServiceModuleAndImage `bson:"service_and_image" json:"service_and_image" yaml:"service_and_image"`
}

type BlueGreenReleaseJobSpec struct {
	FromJob string `bson:"from_job"               json:"from_job"              yaml:"from_job"`
}

type BlueGreenReleaseV2JobSpec struct {
	FromJob string `bson:"from_job"               json:"from_job"              yaml:"from_job"`
}

type BlueGreenTarget struct {
	K8sServiceName     string `bson:"k8s_service_name"       json:"k8s_service_name"      yaml:"k8s_service_name"`
	BlueK8sServiceName string `bson:"blue_k8s_service_name"  json:"blue_k8s_service_name" yaml:"-"`
	ContainerName      string `bson:"container_name"         json:"container_name"        yaml:"container_name"`
	Image              string `bson:"image"                  json:"image"                 yaml:"image"`
	// unit is minute.
	DeployTimeout    int64  `bson:"deploy_timeout"         json:"deploy_timeout"        yaml:"deploy_timeout"`
	WorkloadName     string `bson:"workload_name"          json:"workload_name"         yaml:"workload_name"`
	BlueWorkloadName string `bson:"blue_workload_name"     json:"blue_workload_name"    yaml:"-"`
	WorkloadType     string `bson:"workload_type"          json:"workload_type"         yaml:"workload_type"`
	Version          string `bson:"version"                json:"version"               yaml:"-"`
}

type CanaryDeployJobSpec struct {
	ClusterID        string          `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	Namespace        string          `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	DockerRegistryID string          `bson:"docker_registry_id"     json:"docker_registry_id"    yaml:"docker_registry_id"`
	Targets          []*CanaryTarget `bson:"targets"                json:"targets"               yaml:"targets"`
	TargetOptions    []*CanaryTarget `bson:"target_options"         json:"target_options"        yaml:"target_options"`
}

type CanaryReleaseJobSpec struct {
	FromJob string `bson:"from_job"               json:"from_job"              yaml:"from_job"`
	// unit is minute.
	ReleaseTimeout int64 `bson:"release_timeout"        json:"release_timeout"       yaml:"release_timeout"`
}

type CanaryTarget struct {
	K8sServiceName   string `bson:"k8s_service_name"       json:"k8s_service_name"      yaml:"k8s_service_name"`
	ContainerName    string `bson:"container_name"         json:"container_name"        yaml:"container_name"`
	Image            string `bson:"image"                  json:"image"                 yaml:"image"`
	CanaryPercentage int    `bson:"canary_percentage"      json:"canary_percentage"     yaml:"canary_percentage"`
	// unit is minute.
	DeployTimeout int64  `bson:"deploy_timeout"         json:"deploy_timeout"        yaml:"deploy_timeout"`
	WorkloadName  string `bson:"workload_name"          json:"workload_name"         yaml:"workload_name"`
	WorkloadType  string `bson:"workload_type"          json:"workload_type"         yaml:"workload_type"`
}

type GrayReleaseJobSpec struct {
	ClusterID        string `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	Namespace        string `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	DockerRegistryID string `bson:"docker_registry_id"     json:"docker_registry_id"    yaml:"docker_registry_id"`
	FromJob          string `bson:"from_job"               json:"from_job"              yaml:"from_job"`
	// unit is minute.
	DeployTimeout int64                `bson:"deploy_timeout"         json:"deploy_timeout"        yaml:"deploy_timeout"`
	GrayScale     int                  `bson:"gray_scale"             json:"gray_scale"            yaml:"gray_scale"`
	Targets       []*GrayReleaseTarget `bson:"targets"                json:"targets"               yaml:"targets"`
	TargetOptions []*GrayReleaseTarget `bson:"target_options"         json:"target_options"        yaml:"target_options"`
}

type GrayReleaseTarget struct {
	WorkloadType  string `bson:"workload_type"             json:"workload_type"            yaml:"workload_type"`
	WorkloadName  string `bson:"workload_name"             json:"workload_name"            yaml:"workload_name"`
	Replica       int    `bson:"replica,omitempty"         json:"replica,omitempty"        yaml:"replica,omitempty"`
	ContainerName string `bson:"container_name"            json:"container_name"           yaml:"container_name"`
	Image         string `bson:"image,omitempty"           json:"image,omitempty"          yaml:"image,omitempty"`
}

type K8sPatchJobSpec struct {
	ClusterID        string       `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	ClusterSource    string       `bson:"cluster_source"         json:"cluster_source"        yaml:"cluster_source"`
	Namespace        string       `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	PatchItems       []*PatchItem `bson:"patch_items"            json:"patch_items"           yaml:"patch_items"`
	PatchItemOptions []*PatchItem `bson:"patch_item_options"     json:"patch_item_options"    yaml:"patch_item_options"`
}

type ZadigDeployEnvInformation struct {
	Env        string              `json:"env"         yaml:"env"`
	EnvAlias   string              `json:"env_alias"   yaml:"env_alias"`
	Production bool                `json:"production"  yaml:"production"`
	RegistryID string              `json:"registry_id" yaml:"registry_id"`
	Services   []*DeployOptionInfo `json:"services"    yaml:"services"`
}

type ZadigRestartEnvInformation struct {
	Env        string   `json:"env"         yaml:"env"`
	EnvAlias   string   `json:"env_alias"   yaml:"env_alias"`
	Production bool     `json:"production"  yaml:"production"`
	Services   []string `json:"services"    yaml:"services"`
}

type ZadigHelmDeployEnvInformation struct {
	Env      string             `json:"env"      yaml:"env"`
	Services []*DeployHelmChart `json:"services" yaml:"services"`
}

type ZadigBlueGreenDeployEnvInformation struct {
	Env        string                      `json:"env"         yaml:"env"`
	RegistryID string                      `json:"registry_id" yaml:"registry_id"`
	Services   []*BlueGreenDeployV2Service `json:"services"    yaml:"services"`
}

type ZadigVMDeployEnvInformation struct {
	Env      string                `json:"env"      yaml:"env"`
	Alias    string                `json:"alias"    yaml:"alias"`
	Services []*ServiceAndVMDeploy `json:"services" yaml:"services"`
}

type ClusterBrief struct {
	ClusterID   string                  `json:"cluster_id"   yaml:"cluster_id"`
	ClusterName string                  `json:"cluster_name" yaml:"cluster_name"`
	Strategies  []*ClusterStrategyBrief `json:"strategies"   yaml:"strategies"`
}

type ClusterStrategyBrief struct {
	StrategyID   string `json:"strategy_id"`
	StrategyName string `json:"strategy_name"`
}

type RegistryBrief struct {
	RegistryID   string `json:"registry_id"   yaml:"registry_id"`
	RegistryName string `json:"registry_name" yaml:"registry_name"`
}

type PatchItem struct {
	ResourceName    string   `bson:"resource_name"                json:"resource_name"               yaml:"resource_name"`
	ResourceKind    string   `bson:"resource_kind"                json:"resource_kind"               yaml:"resource_kind"`
	ResourceGroup   string   `bson:"resource_group"               json:"resource_group"              yaml:"resource_group"`
	ResourceVersion string   `bson:"resource_version"             json:"resource_version"            yaml:"resource_version"`
	PatchContent    string   `bson:"patch_content"                json:"patch_content"               yaml:"patch_content"`
	Params          []*Param `bson:"params"                       json:"params"                      yaml:"params"`
	// support strategic-merge/merge/json
	PatchStrategy string `bson:"patch_strategy"          json:"patch_strategy"         yaml:"patch_strategy"`
}

type GrayRollbackJobSpec struct {
	ClusterID     string `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	ClusterSource string `bson:"cluster_source"         json:"cluster_source"        yaml:"cluster_source"`
	Namespace     string `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	// unit is minute.
	RollbackTimeout int64                 `bson:"rollback_timeout"       json:"rollback_timeout"      yaml:"rollback_timeout"`
	Targets         []*GrayRollbackTarget `bson:"targets"                json:"targets"               yaml:"targets"`
	TargetOptions   []*GrayRollbackTarget `bson:"-"                      json:"target_options"        yaml:"target_options"`
}

type GrayRollbackTarget struct {
	WorkloadType  string `bson:"workload_type"             json:"workload_type"            yaml:"workload_type"`
	WorkloadName  string `bson:"workload_name"             json:"workload_name"            yaml:"workload_name"`
	OriginImage   string `bson:"-"                         json:"origin_image"             yaml:"origin_image,omitempty"`
	OriginReplica int    `bson:"-"                         json:"origin_replica"           yaml:"origin_replica,omitempty"`
}

type JiraJobSpec struct {
	ProjectID          string `bson:"project_id"  json:"project_id"  yaml:"project_id"`
	JiraID             string `bson:"jira_id" json:"jira_id" yaml:"jira_id"`
	JiraSystemIdentity string `bson:"jira_system_identity" json:"jira_system_identity" yaml:"jira_system_identity"`
	JiraURL            string `bson:"jira_url" json:"jira_url" yaml:"jira_url"`
	// QueryType: "" means common, "advanced" means use custom jql
	QueryType string `bson:"query_type" json:"query_type" yaml:"query_type"`
	// JQL: when query type is advanced, use this
	JQL string `bson:"jql" json:"jql" yaml:"jql"`

	IssueType     string              `bson:"issue_type"  json:"issue_type"  yaml:"issue_type"`
	Issues        []*IssueID          `bson:"issues" json:"issues" yaml:"issues"`
	TargetStatus  string              `bson:"target_status" json:"target_status" yaml:"target_status"`
	FieldMappings []*JiraFieldMapping `bson:"field_mappings" json:"field_mappings" yaml:"field_mappings"`
}

type JiraFieldMapping struct {
	JiraFieldID string `bson:"jira_field_id" json:"jira_field_id" yaml:"jira_field_id"`
	ValueSource string `bson:"value_source" json:"value_source" yaml:"value_source"`
}

type IstioJobSpec struct {
	First             bool              `bson:"first"              json:"first"              yaml:"first"`
	ClusterID         string            `bson:"cluster_id"         json:"cluster_id"         yaml:"cluster_id"`
	ClusterSource     string            `bson:"cluster_source"     json:"cluster_source"     yaml:"cluster_source"`
	FromJob           string            `bson:"from_job"           json:"from_job"           yaml:"from_job"`
	RegistryID        string            `bson:"registry_id"        json:"registry_id"        yaml:"registry_id"`
	Namespace         string            `bson:"namespace"          json:"namespace"          yaml:"namespace"`
	Timeout           int64             `bson:"timeout"            json:"timeout"            yaml:"timeout"`
	ReplicaPercentage int64             `bson:"replica_percentage" json:"replica_percentage" yaml:"replica_percentage"`
	Weight            int64             `bson:"weight"             json:"weight"             yaml:"weight"`
	Targets           []*IstioJobTarget `bson:"targets"            json:"targets"            yaml:"targets"`
	TargetOptions     []*IstioJobTarget `bson:"-"                  json:"target_options"     yaml:"target_options"`
}

type IstioRollBackJobSpec struct {
	ClusterID     string            `bson:"cluster_id"     json:"cluster_id"        yaml:"cluster_id"`
	ClusterSource string            `bson:"cluster_source" json:"cluster_source"    yaml:"cluster_source"`
	Namespace     string            `bson:"namespace"      json:"namespace"         yaml:"namespace"`
	Timeout       int64             `bson:"timeout"        json:"timeout"           yaml:"timeout"`
	Targets       []*IstioJobTarget `bson:"targets"        json:"targets"           yaml:"targets"`
	TargetOptions []*IstioJobTarget `bson:"-"              json:"target_options"    yaml:"target_options"`
}

type UpdateEnvIstioConfigJobSpec struct {
	Production         bool                     `bson:"production"            json:"production"             yaml:"production"`
	BaseEnv            string                   `bson:"base_env"              json:"base_env"               yaml:"base_env"`
	Source             string                   `bson:"source"                json:"source"                 yaml:"source"`
	GrayscaleStrategy  GrayscaleStrategyType    `bson:"grayscale_strategy"    json:"grayscale_strategy"     yaml:"grayscale_strategy"`
	WeightConfigs      []IstioWeightConfig      `bson:"weight_configs"        json:"weight_configs"         yaml:"weight_configs"`
	HeaderMatchConfigs []IstioHeaderMatchConfig `bson:"header_match_configs"  json:"header_match_configs"   yaml:"header_match_configs"`
}

type SQLJobSpec struct {
	// ID db instance id
	ID     string                `bson:"id" json:"id" yaml:"id"`
	Type   config.DBInstanceType `bson:"type" json:"type" yaml:"type"`
	SQL    string                `bson:"sql" json:"sql" yaml:"sql"`
	Source string                `bson:"source" json:"source" yaml:"source"`
}

type DMSJobSpec struct {
	ID             string      `bson:"id" json:"id" yaml:"id"`
	RemarkTemplate string      `bson:"remark_template" json:"remark_template" yaml:"remark_template"`
	ExecuteMode    string      `bson:"execute_mode" json:"execute_mode" yaml:"execute_mode"`
	Orders         []*DMSOrder `bson:"orders" json:"orders" yaml:"orders"`
}

type DMSOrder struct {
	ID         int64  `bson:"id" json:"id" yaml:"id"`
	Comment    string `bson:"comment" json:"comment" yaml:"comment"`
	StatusCode string `bson:"status_code" json:"status_code" yaml:"status_code"`
	StatusDesc string `bson:"status_desc" json:"status_desc" yaml:"status_desc"`
	Committer  string `bson:"committer" json:"committer" yaml:"committer"`
	CreateTime string `bson:"create_time" json:"create_time" yaml:"create_time"`
	Remark     string `bson:"remark" json:"remark" yaml:"remark"`
}

type ApolloJobSpec struct {
	ApolloID            string             `bson:"apolloID"                    json:"apolloID"                     yaml:"apolloID"`
	DisableConfigRange  bool               `bson:"disable_config_range"        json:"disable_config_range"         yaml:"disable_config_range"`
	NamespaceList       []*ApolloNamespace `bson:"namespaceList"               json:"namespaceList"                yaml:"namespaceList"`
	NamespaceListOption []*ApolloNamespace `bson:"namespaceListOption"         json:"namespaceListOption"          yaml:"namespaceListOption"`
}

type ApolloActionType string

const (
	ApolloActionCreate ApolloActionType = "create"
	ApolloActionUpdate ApolloActionType = "update"
)

type ApolloNamespace struct {
	Action         ApolloActionType `bson:"action"            json:"action"                      yaml:"action"`
	AppID          string           `bson:"appID"             json:"appID"                       yaml:"appID"`
	CreateApp      bool             `bson:"create_app"        json:"create_app,omitempty"        yaml:"create_app,omitempty"`
	AppInfo        *ApolloAppInfo   `bson:"app_info"          json:"app_info,omitempty"          yaml:"app_info,omitempty"`
	ClusterID      string           `bson:"clusterID"         json:"clusterID"                   yaml:"clusterID"`
	Env            string           `bson:"env"               json:"env"                         yaml:"env"`
	Namespace      string           `bson:"namespace"         json:"namespace"                   yaml:"namespace"`
	Type           string           `bson:"type"              json:"type"                        yaml:"type"`
	OriginalConfig []*ApolloKV      `bson:"original_config"   json:"original_config,omitempty"   yaml:"original_config"`
	KeyValList     []*ApolloKV      `bson:"kv"                json:"kv"                          yaml:"kv"`
}

type ApolloAppInfo struct {
	Name    string `bson:"name"     json:"name"     yaml:"name"`
	OrgID   string `bson:"org_id"   json:"org_id"   yaml:"org_id"`
	OrgName string `bson:"org_name" json:"org_name" yaml:"org_name"`
}

type MeegoTransitionJobSpec struct {
	Source              string                      `bson:"source"                json:"source"`
	ProjectKey          string                      `bson:"project_key"           json:"project_key"           yaml:"project_key"`
	ProjectName         string                      `bson:"project_name"          json:"project_name"          yaml:"project_name"`
	MeegoID             string                      `bson:"meego_id"              json:"meego_id"              yaml:"meego_id"`
	MeegoSystemIdentity string                      `bson:"meego_system_identity" json:"meego_system_identity" yaml:"meego_system_identity"`
	MeegoURL            string                      `bson:"meego_url"             json:"meego_url"             yaml:"meego_url"`
	WorkItemType        string                      `bson:"work_item_type"        json:"work_item_type"        yaml:"work_item_type"`
	WorkItemTypeKey     string                      `bson:"work_item_type_key"    json:"work_item_type_key"    yaml:"work_item_type_key"`
	Link                string                      `bson:"link"                  json:"link"                  yaml:"link"`
	StatusWorkItems     []*MeegoWorkItemTransition  `bson:"work_items"            json:"work_items"            yaml:"work_items"`
	NodeWorkItems       []*MeegoWorkItemNodeOperate `bson:"node_work_items"       json:"node_work_items"       yaml:"node_work_items"`
}

type MeegoWorkItemTransition struct {
	ID              int    `bson:"id"                json:"id"                yaml:"id"`
	Name            string `bson:"name"              json:"name"              yaml:"name"`
	TransitionID    int64  `bson:"transition_id"     json:"transition_id"     yaml:"transition_id"`
	TargetStateKey  string `bson:"target_state_key"  json:"target_state_key"  yaml:"target_state_key"`
	TargetStateName string `bson:"target_state_name" json:"target_state_name" yaml:"target_state_name"`
	Status          string `bson:"status"            json:"status"            yaml:"status,omitempty"`
}

type MeegoWorkItemNodeOperate struct {
	ID       int    `bson:"id"                json:"id"                yaml:"id"`
	Name     string `bson:"name"              json:"name"              yaml:"name"`
	NodeID   string `bson:"node_id"           json:"node_id"           yaml:"node_id"`
	NodeName string `bson:"node_name"         json:"node_name"         yaml:"node_name"`
	Status   string `bson:"status"            json:"status"            yaml:"status,omitempty"`
}

type IstioJobTarget struct {
	WorkloadName       string `bson:"workload_name"             json:"workload_name"             yaml:"workload_name"`
	ContainerName      string `bson:"container_name"            json:"container_name"            yaml:"container_name"`
	VirtualServiceName string `bson:"virtual_service_name"      json:"virtual_service_name"      yaml:"virtual_service_name"`
	Host               string `bson:"host"                      json:"host"                      yaml:"host"`
	Image              string `bson:"image"                     json:"image"                     yaml:"image,omitempty"`
	CurrentReplica     int    `bson:"current_replica,omitempty" json:"current_replica,omitempty" yaml:"current_replica,omitempty"`
	TargetReplica      int    `bson:"target_replica,omitempty"  json:"target_replica,omitempty"  yaml:"target_replica,omitempty"`
}

type GrafanaJobSpec struct {
	ID   string `bson:"id" json:"id" yaml:"id"`
	Name string `bson:"name" json:"name" yaml:"name"`
	// CheckTime minute
	CheckTime    int64           `bson:"check_time"    json:"check_time"    yaml:"check_time"`
	CheckMode    string          `bson:"check_mode"    json:"check_mode"    yaml:"check_mode"`
	Alerts       []*GrafanaAlert `bson:"alerts"        json:"alerts"        yaml:"alerts"`
	AlertOptions []*GrafanaAlert `bson:"alert_options" json:"alert_options" yaml:"alert_options"`
}

type GrafanaAlert struct {
	ID     string `bson:"id" json:"id" yaml:"id"`
	Name   string `bson:"name" json:"name" yaml:"name"`
	Status string `bson:"status,omitempty" json:"status,omitempty" yaml:"status,omitempty"`
	Url    string `bson:"url,omitempty" json:"url,omitempty" yaml:"url,omitempty"`
}

type GuanceyunCheckJobSpec struct {
	ID   string `bson:"id" json:"id" yaml:"id"`
	Name string `bson:"name" json:"name" yaml:"name"`
	// CheckTime minute
	CheckTime int64               `bson:"check_time" json:"check_time" yaml:"check_time"`
	CheckMode string              `bson:"check_mode" json:"check_mode" yaml:"check_mode"`
	Monitors  []*GuanceyunMonitor `bson:"monitors" json:"monitors" yaml:"monitors"`
}

type GuanceyunMonitor struct {
	ID   string `bson:"id" json:"id" yaml:"id"`
	Name string `bson:"name" json:"name" yaml:"name"`
	// Level is the lowest level to trigger alarm
	Level  guanceyun.Level `bson:"level" json:"level" yaml:"level"`
	Status string          `bson:"status,omitempty" json:"status,omitempty" yaml:"status,omitempty"`
	Url    string          `bson:"url,omitempty" json:"url,omitempty" yaml:"url,omitempty"`
}

type JenkinsJobSpec struct {
	ID         string            `bson:"id"          json:"id"          yaml:"id"`
	Jobs       []*JenkinsJobInfo `bson:"jobs"        json:"jobs"        yaml:"jobs"`
	JobOptions []*JenkinsJobInfo `bson:"job_options" json:"job_options" yaml:"job_options"`
}

type BlueKingJobSpec struct {
	// configured parameters
	ToolID          string `bson:"tool_id"             json:"tool_id"             yaml:"tool_id"`
	BusinessID      int64  `bson:"business_id"         json:"business_id"         yaml:"business_id"`
	ExecutionPlanID int64  `bson:"execution_plan_id"   json:"execution_plan_id"   yaml:"execution_plan_id"`
	Source          string `bson:"source"     json:"source"     yaml:"source"`

	// execution parameters
	Parameters []*blueking.GlobalVariable `bson:"parameters" json:"parameters" yaml:"parameters"`
}

type ApprovalJobSpec struct {
	Timeout               int64                   `bson:"timeout"                     yaml:"timeout"                           json:"timeout"`
	Type                  config.ApprovalType     `bson:"type"                        yaml:"type"                              json:"type"`
	JobName               string                  `bson:"job_name"                    yaml:"job_name"                          json:"job_name"`
	OriginJobName         string                  `bson:"origin_job_name"             yaml:"origin_job_name"                   json:"origin_job_name"`
	Source                config.DeploySourceType `bson:"source"                      yaml:"source"                            json:"source"`
	Description           string                  `bson:"description"                 yaml:"description"                       json:"description"`
	NativeApproval        *NativeApproval         `bson:"native_approval"             yaml:"native_approval,omitempty"         json:"native_approval,omitempty"`
	LarkApproval          *LarkApproval           `bson:"lark_approval"               yaml:"lark_approval,omitempty"           json:"lark_approval,omitempty"`
	DingTalkApproval      *DingTalkApproval       `bson:"dingtalk_approval"           yaml:"dingtalk_approval,omitempty"       json:"dingtalk_approval,omitempty"`
	WorkWXApproval        *WorkWXApproval         `bson:"workwx_approval"             yaml:"workwx_approval,omitempty"         json:"workwx_approval,omitempty"`
	ApprovalMessage       string                  `bson:"approval_message"            yaml:"approval_message,omitempty"        json:"approval_message,omitempty"`
	ApprovalMessageSource config.DeploySourceType `bson:"approval_message_source"     yaml:"approval_message_source,omitempty" json:"approval_message_source,omitempty"`
	ApprovalTitle         string                  `bson:"approval_title"              yaml:"approval_title,omitempty"          json:"approval_title,omitempty"`
}

type NotificationJobSpec struct {
	Source      string                    `bson:"source"                        yaml:"source"                        json:"source"`
	WebHookType setting.NotifyWebHookType `bson:"webhook_type"                  yaml:"webhook_type"                  json:"webhook_type"`

	LarkGroupNotificationConfig  *LarkGroupNotificationConfig  `bson:"lark_group_notification_config,omitempty"  yaml:"lark_group_notification_config,omitempty"  json:"lark_group_notification_config,omitempty"`
	LarkPersonNotificationConfig *LarkPersonNotificationConfig `bson:"lark_person_notification_config,omitempty" yaml:"lark_person_notification_config,omitempty" json:"lark_person_notification_config,omitempty"`
	LarkHookNotificationConfig   *LarkHookNotificationConfig   `bson:"lark_hook_notification_config,omitempty"   yaml:"lark_hook_notification_config,omitempty"   json:"lark_hook_notification_config,omitempty"`
	WechatNotificationConfig     *WechatNotificationConfig     `bson:"wechat_notification_config,omitempty"      yaml:"wechat_notification_config,omitempty"      json:"wechat_notification_config,omitempty"`
	DingDingNotificationConfig   *DingDingNotificationConfig   `bson:"dingding_notification_config,omitempty"    yaml:"dingding_notification_config,omitempty"    json:"dingding_notification_config,omitempty"`
	MSTeamsNotificationConfig    *MSTeamsNotificationConfig    `bson:"msteams_notification_config,omitempty"     yaml:"msteams_notification_config,omitempty"     json:"msteams_notification_config,omitempty"`
	MailNotificationConfig       *MailNotificationConfig       `bson:"mail_notification_config,omitempty"        yaml:"mail_notification_config,omitempty"        json:"mail_notification_config,omitempty"`
	WebhookNotificationConfig    *WebhookNotificationConfig    `bson:"webhook_notification_config,omitempty"     yaml:"webhook_notification_config,omitempty"     json:"webhook_notification_config,omitempty"`

	Content string `bson:"content"                       yaml:"content"                       json:"content"`
	Title   string `bson:"title"                         yaml:"title"                         json:"title"`

	// below is the deprecated field. the value of those will be empty if the data is created after version 3.3.0. These
	// field will only be used for data compatibility. USE WITH CAUTION!!!
	WeChatWebHook   string                    `bson:"weChat_webHook,omitempty"      yaml:"weChat_webHook,omitempty"      json:"weChat_webHook,omitempty"`
	DingDingWebHook string                    `bson:"dingding_webhook,omitempty"    yaml:"dingding_webhook,omitempty"    json:"dingding_webhook,omitempty"`
	FeiShuAppID     string                    `bson:"feishu_app_id,omitempty"       yaml:"feishu_app_id,omitempty"       json:"feishu_app_id,omitempty"`
	FeishuChat      *LarkChat                 `bson:"feishu_chat,omitempty"         yaml:"feishu_chat,omitempty"         json:"feishu_chat,omitempty"`
	MailUsers       []*User                   `bson:"mail_users,omitempty"          yaml:"mail_users,omitempty"          json:"mail_users,omitempty"`
	WebHookNotify   WebhookNotificationConfig `bson:"webhook_notify,omitempty"      yaml:"webhook_notify,omitempty"      json:"webhook_notify,omitempty"`
	AtMobiles       []string                  `bson:"at_mobiles,omitempty"          yaml:"at_mobiles,omitempty"          json:"at_mobiles,omitempty"`
	WechatUserIDs   []string                  `bson:"wechat_user_ids,omitempty"     yaml:"wechat_user_ids,omitempty"     json:"wechat_user_ids,omitempty"`
	LarkAtUsers     []*lark.UserInfo          `bson:"lark_at_users"                 yaml:"lark_at_users"                 json:"lark_at_users"`
	IsAtAll         bool                      `bson:"is_at_all"                     yaml:"is_at_all"                     json:"is_at_all"`
}

type AIReleaseSpecialistJobSpec struct {
	Timeout              int64                                   `bson:"timeout" json:"timeout" yaml:"timeout"`
	PromptTemplate       string                                  `bson:"prompt_template" json:"prompt_template" yaml:"prompt_template"`
	RulePlans            map[string]*AIReleaseSpecialistRulePlan `bson:"rule_plans,omitempty" json:"rule_plans,omitempty" yaml:"-"`
	RequireManualConfirm bool                                    `bson:"require_manual_confirm" json:"require_manual_confirm" yaml:"require_manual_confirm"`
	ConfirmUsers         []*User                                 `bson:"confirm_users" json:"confirm_users" yaml:"confirm_users"`
	SystemPrompt         string                                  `bson:"system_prompt,omitempty" json:"system_prompt,omitempty" yaml:"system_prompt,omitempty"`
}

type AIReleaseSpecialistRulePlan struct {
	Version                 int                                `bson:"version" json:"version" yaml:"version"`
	SourceRuleHash          string                             `bson:"source_rule_hash" json:"source_rule_hash" yaml:"source_rule_hash"`
	ContextHash             string                             `bson:"context_hash" json:"context_hash" yaml:"context_hash"`
	Contexts                []string                           `bson:"contexts" json:"contexts" yaml:"contexts"`
	Rules                   []*AIReleaseSpecialistRulePlanRule `bson:"rules" json:"rules" yaml:"rules"`
	UnsupportedRequirements []string                           `bson:"unsupported_requirements,omitempty" json:"unsupported_requirements,omitempty" yaml:"unsupported_requirements,omitempty"`
}

type AIReleaseSpecialistRulePlanRule struct {
	Dimension string                            `bson:"dimension" json:"dimension" yaml:"dimension"`
	Metric    string                            `bson:"metric" json:"metric" yaml:"metric"`
	Operator  string                            `bson:"operator" json:"operator" yaml:"operator"`
	Value     string                            `bson:"value" json:"value" yaml:"value"`
	Result    string                            `bson:"result" json:"result" yaml:"result"`
	Scope     *AIReleaseSpecialistRulePlanScope `bson:"scope,omitempty" json:"scope,omitempty" yaml:"scope,omitempty"`
}

type AIReleaseSpecialistRulePlanScope struct {
	EnvNames     []string `bson:"env_names,omitempty" json:"env_names,omitempty" yaml:"env_names,omitempty"`
	ServiceNames []string `bson:"service_names,omitempty" json:"service_names,omitempty" yaml:"service_names,omitempty"`
	JobNames     []string `bson:"job_names,omitempty" json:"job_names,omitempty" yaml:"job_names,omitempty"`
}

type AIJobSpec struct {
	TargetType string `bson:"target_type" json:"target_type" yaml:"target_type"`
	TargetID   string `bson:"target_id" json:"target_id" yaml:"target_id"`
	// TargetName and TargetProjectAlias are response-only display fields resolved
	// when rendering the workflow preset; they are never persisted.
	TargetName           string  `bson:"-" json:"target_name,omitempty" yaml:"-"`
	TargetProjectAlias   string  `bson:"-" json:"target_project_alias,omitempty" yaml:"-"`
	Prompt               string  `bson:"prompt" json:"prompt" yaml:"prompt"`
	RequireManualConfirm bool    `bson:"require_manual_confirm" json:"require_manual_confirm" yaml:"require_manual_confirm"`
	ConfirmUsers         []*User `bson:"confirm_users" json:"confirm_users" yaml:"confirm_users"`
	Timeout              int64   `bson:"timeout" json:"timeout" yaml:"timeout"`
}

// GenerateNewNotifyConfigWithOldData use the data before 3.3.0 in notifyCtl and generate the new config data based on the deprecated data.
func (n *NotificationJobSpec) GenerateNewNotifyConfigWithOldData() error {
	switch n.WebHookType {
	case setting.NotifyWebHookTypeDingDing:
		if n.DingDingNotificationConfig != nil {
			return nil
		} else {
			if len(n.DingDingWebHook) == 0 {
				return fmt.Errorf("failed to parse old notification data: dingding_webhook field is empty")
			}
			n.DingDingNotificationConfig = &DingDingNotificationConfig{
				HookAddress: n.DingDingWebHook,
				AtMobiles:   n.AtMobiles,
				IsAtAll:     n.IsAtAll,
			}
		}
	case setting.NotifyWebHookTypeWechatWork:
		if n.WechatNotificationConfig != nil {
			return nil
		} else {
			if len(n.WeChatWebHook) == 0 {
				return fmt.Errorf("failed to parse old notification data: weChat_webHook field is empty")
			}
			n.WechatNotificationConfig = &WechatNotificationConfig{
				HookAddress: n.WeChatWebHook,
				AtUsers:     n.WechatUserIDs,
				IsAtAll:     n.IsAtAll,
			}
		}
	case setting.NotifyWebHookTypeMail:
		if n.MailNotificationConfig != nil {
			return nil
		} else {
			if len(n.MailUsers) == 0 {
				return fmt.Errorf("failed to parse old notification data: mail_users field is empty")
			}
			n.MailNotificationConfig = &MailNotificationConfig{TargetUsers: n.MailUsers}
		}
	case setting.NotifyWebhookTypeFeishuApp:
		if n.LarkGroupNotificationConfig != nil {
			return nil
		} else {
			if len(n.FeiShuAppID) == 0 || n.FeishuChat == nil {
				return fmt.Errorf("failed to parse old notification data: either feishu_app field is empty or feishu_chat field is empty")
			}
			n.LarkGroupNotificationConfig = &LarkGroupNotificationConfig{
				AppID:   n.FeiShuAppID,
				Chat:    n.FeishuChat,
				AtUsers: n.LarkAtUsers,
				IsAtAll: n.IsAtAll,
			}
		}
	case setting.NotifyWebHookTypeWebook:
		if n.WebhookNotificationConfig != nil {
			return nil
		} else {
			if len(n.WebHookNotify.Address) == 0 && len(n.WebHookNotify.Token) == 0 {
				return fmt.Errorf("failed to parse old notification data: webhook_notify field is nil")
			}
			n.WebhookNotificationConfig = &n.WebHookNotify
		}
	case setting.NotifyWebHookTypeFeishuPerson:
		if n.LarkPersonNotificationConfig == nil {
			return fmt.Errorf("lark_person_notification_config cannot be empty for type feishu_person notification")
		}
	case setting.NotifyWebHookTypeFeishu:
		if n.LarkHookNotificationConfig == nil {
			return fmt.Errorf("lark_hook_notification_config cannot be empty for type feishu notification")
		}
	default:
		// TODO: this code is commented because of chagee old data. uncomment it if possible
		//return fmt.Errorf("unsupported notification type: %s", n.WebHookType)
	}

	return nil
}

// TODO: why is_at_all? it could be done in backend
type LarkGroupNotificationConfig struct {
	AppID             string            `bson:"app_id"              json:"app_id"              yaml:"app_id"`
	Chat              *LarkChat         `bson:"chat"                json:"chat"                yaml:"chat"`
	AtUsers           []*lark.UserInfo  `bson:"at_users"            json:"at_users"            yaml:"at_users"`
	DynamicRecipients DynamicRecipients `bson:"dynamic_recipients"  json:"dynamic_recipients"  yaml:"dynamic_recipients"`
	IsAtAll           bool              `bson:"is_at_all"           json:"is_at_all"           yaml:"is_at_all"`
}

type LarkPersonNotificationConfig struct {
	AppID             string            `bson:"app_id"              json:"app_id"              yaml:"app_id"`
	TargetUsers       []*lark.UserInfo  `bson:"target_users"        json:"target_users"        yaml:"target_users"`
	DynamicRecipients DynamicRecipients `bson:"dynamic_recipients"  json:"dynamic_recipients"  yaml:"dynamic_recipients"`
}

type LarkHookNotificationConfig struct {
	AppID             string            `bson:"app_id"              json:"app_id"              yaml:"app_id"`
	HookAddress       string            `bson:"hook_address"        json:"hook_address"        yaml:"hook_address"`
	AtUsers           []string          `bson:"at_users"            json:"at_users"            yaml:"at_users"`
	DynamicRecipients DynamicRecipients `bson:"dynamic_recipients"  json:"dynamic_recipients"  yaml:"dynamic_recipients"`
	IsAtAll           bool              `bson:"is_at_all"           json:"is_at_all"           yaml:"is_at_all"`
}

type WechatNotificationConfig struct {
	HookAddress string   `bson:"hook_address" json:"hook_address" yaml:"hook_address"`
	AtUsers     []string `bson:"at_users"     json:"at_users"     yaml:"at_users"`
	IsAtAll     bool     `bson:"is_at_all"    json:"is_at_all"    yaml:"is_at_all"`
}

type DingDingNotificationConfig struct {
	HookAddress       string            `bson:"hook_address"        json:"hook_address"        yaml:"hook_address"`
	AtMobiles         []string          `bson:"at_mobiles"          json:"at_mobiles"          yaml:"at_mobiles"`
	DynamicRecipients DynamicRecipients `bson:"dynamic_recipients"  json:"dynamic_recipients"  yaml:"dynamic_recipients"`
	IsAtAll           bool              `bson:"is_at_all"           json:"is_at_all"           yaml:"is_at_all"`
}

type MSTeamsNotificationConfig struct {
	HookAddress       string            `bson:"hook_address"        json:"hook_address"        yaml:"hook_address"`
	AtEmails          []string          `bson:"at_emails"          json:"at_emails"           yaml:"at_emails"`
	DynamicRecipients DynamicRecipients `bson:"dynamic_recipients" json:"dynamic_recipients"  yaml:"dynamic_recipients"`
}

type MailNotificationConfig struct {
	TargetUsers       []*User           `bson:"target_users"        json:"target_users"        yaml:"target_users"`
	DynamicRecipients DynamicRecipients `bson:"dynamic_recipients"  json:"dynamic_recipients"  yaml:"dynamic_recipients"`
}

type WebhookNotificationConfig struct {
	Address string `bson:"address"       yaml:"address"        json:"address"`
	Token   string `bson:"token"         yaml:"token"          json:"token"`
}

type SAEDeployJobSpec struct {
	DockerRegistryID string                  `bson:"docker_registry_id"       yaml:"docker_registry_id"          json:"docker_registry_id"`
	EnvConfig        *DeployEnvConfig        `bson:"env_config"               yaml:"env_config"                  json:"env_config"`
	EnvOptions       []*SAEEnvInfo           `bson:"-"                        yaml:"env_options"                 json:"env_options"`
	Production       bool                    `bson:"production"               yaml:"production"                  json:"production"`
	ServiceConfig    *SAEDeployServiceConfig `bson:"service_config"           yaml:"service_config"              json:"service_config"`

	// 当 source 为 fromjob 时需要，指定部署镜像来源是上游哪一个构建任务
	JobName string `bson:"job_name"             yaml:"job_name"             json:"job_name"`
	// save the origin quoted job name
	OriginJobName string `bson:"origin_job_name"      yaml:"origin_job_name"      json:"origin_job_name"`
}

type DeployEnvConfig struct {
	// supported value: runtime/fixed
	Source config.DeploySourceType `bson:"source" json:"source" yaml:"source"`
	Name   string                  `bson:"name"   json:"name"   yaml:"name"`
}

type SAEDeployServiceConfig struct {
	// supported value: runtime/fromjob
	Source          config.DeploySourceType `bson:"source"            json:"source"            yaml:"source"`
	Services        []*SAEDeployServiceInfo `bson:"services"          json:"services"          yaml:"services"`
	DefaultServices []*ServiceWithModule    `bson:"default_services"  json:"default_services"  yaml:"default_services"`
}

type SAEEnvInfo struct {
	Env      string            `bson:"-" json:"env" yaml:"env"`
	Services []*SAEServiceInfo `bson:"-" json:"services" yaml:"services"`
}

type SAEKV struct {
	Name        string `bson:"name"          json:"name"          yaml:"name"`
	Value       string `bson:"value"         json:"value"         yaml:"value"`
	ConfigMapID int    `bson:"config_map_id" json:"config_map_id" yaml:"config_map_id"`
	Key         string `bson:"key"           json:"key"           yaml:"key"`
}

// SAEServiceInfo is the service info in the SAE env, with its bound service
type SAEServiceInfo struct {
	AppID     string   `bson:"app_id"    json:"app_id"    yaml:"app_id"`
	AppName   string   `bson:"app_name"  json:"app_name"  yaml:"app_name"`
	Image     string   `bson:"image"     json:"image"     yaml:"image"`
	Instances int32    `bson:"instances" json:"instances" yaml:"instances"`
	Envs      []*SAEKV `bson:"envs"      json:"envs"      yaml:"envs"`

	ServiceName   string `bson:"service_name"   json:"service_name"   yaml:"service_name"`
	ServiceModule string `bson:"service_module" json:"service_module" yaml:"service_module"`
}

// SAEDeployServiceInfo is the deployment configuration for sae deployment job
type SAEDeployServiceInfo struct {
	AppID   string `bson:"app_id"   json:"app_id"   yaml:"app_id"`
	AppName string `bson:"app_name" json:"app_name" yaml:"app_name"`
	Image   string `bson:"image"    json:"image"    yaml:"image"`

	ServiceName   string `bson:"service_name"   json:"service_name"   yaml:"service_name"`
	ServiceModule string `bson:"service_module" json:"service_module" yaml:"service_module"`

	// sae instance count. used only for frontend to do rendering
	Instances int32 `bson:"instances" json:"instances" yaml:"instances"`

	// field description: https://api.aliyun.com/document/sae/2019-05-06/DeployApplication
	// note that the camelcase has been converted to snake case.
	UpdateStrategy        *SAEUpdateStrategy `bson:"update_strategy"          json:"update_strategy"          yaml:"update_strategy"`
	BatchWaitTime         int32              `bson:"batch_wait_time"          json:"batch_wait_time"          yaml:"batch_wait_time"`
	MinReadyInstances     int32              `bson:"min_ready_instances"      json:"min_ready_instances"      yaml:"min_ready_instances"`
	MinReadyInstanceRatio int32              `bson:"min_ready_instance_ratio" json:"min_ready_instance_ratio" yaml:"min_ready_instance_ratio"`
	Envs                  []*SAEKV           `bson:"envs"                     json:"envs"                     yaml:"envs"`
}

type SAEUpdateStrategy struct {
	Type        config.SAEUpdateStrategy `bson:"type"         json:"type"         yaml:"type"`
	BatchUpdate *SAEBatchUpdateConfig    `bson:"batch_update" json:"batch_update" yaml:"batch_update"`
	GrayUpdate  *SAEGrayUpdateConfig     `bson:"gray_update"  json:"gray_update"  yaml:"gray_update"`
}

type SAEBatchUpdateConfig struct {
	Batch         int                        `bson:"batch"           json:"batch"           yaml:"batch"`
	ReleaseType   config.SAEBatchReleaseType `bson:"release_type"    json:"release_type"    yaml:"release_type"`
	BatchWaitTime int                        `bson:"batch_wait_time" json:"batch_wait_time" yaml:"batch_wait_time"`
}

type SAEGrayUpdateConfig struct {
	Gray int `bson:"gray" json:"gray" yaml:"gray"`
}

type JenkinsJobInfo struct {
	JobName    string                 `bson:"job_name" json:"job_name" yaml:"job_name"`
	Parameters []*JenkinsJobParameter `bson:"parameters" json:"parameters" yaml:"parameters"`
}

type JenkinsJobParameter struct {
	Name    string           `bson:"name" json:"name" yaml:"name"`
	Value   string           `bson:"value" json:"value" yaml:"value"`
	Type    config.ParamType `bson:"type" json:"type" yaml:"type"`
	Choices []string         `bson:"choices,omitempty" json:"choices,omitempty" yaml:"choices,omitempty"`
	Source  string           `bson:"source" json:"source" yaml:"source"`
}

type MseGrayReleaseJobSpec struct {
	Production         bool                     `bson:"production" json:"production" yaml:"production"`
	GrayTag            string                   `bson:"gray_tag" json:"gray_tag" yaml:"gray_tag"`
	BaseEnv            string                   `bson:"base_env" json:"base_env" yaml:"base_env"`
	GrayEnv            string                   `bson:"gray_env" json:"gray_env" yaml:"gray_env"`
	GrayEnvSource      string                   `bson:"gray_env_source" json:"gray_env_source" yaml:"gray_env_source"`
	DockerRegistryID   string                   `bson:"docker_registry_id" json:"docker_registry_id" yaml:"docker_registry_id"`
	SkipCheckRunStatus bool                     `bson:"skip_check_run_status" json:"skip_check_run_status" yaml:"skip_check_run_status"`
	GrayServices       []*MseGrayReleaseService `bson:"gray_services" json:"gray_services" yaml:"gray_services"`
}

type MseGrayReleaseService struct {
	ServiceName     string                                 `bson:"service_name" json:"service_name" yaml:"service_name"`
	Replicas        int                                    `bson:"replicas"     json:"replicas"     yaml:"replicas"`
	YamlContent     string                                 `bson:"yaml" json:"yaml" yaml:"yaml"`
	ServiceAndImage []*MseGrayReleaseServiceModuleAndImage `bson:"service_and_image" json:"service_and_image" yaml:"service_and_image"`
}

type MseGrayReleaseServiceModuleAndImage struct {
	ServiceModule string `bson:"service_module" json:"service_module" yaml:"service_module"`
	Image         string `bson:"image"          json:"image"          yaml:"image"`
	// Following fields only save for frontend
	ImageName   string `bson:"image_name"     json:"image_name"     yaml:"image_name"`
	Name        string `bson:"name"           json:"name"           yaml:"name"`
	ServiceName string `bson:"service_name"   json:"service_name"   yaml:"service_name"`
	Value       string `bson:"value"          json:"value"          yaml:"value"`
}

type MseGrayOfflineJobSpec struct {
	Env        string `bson:"env" json:"env" yaml:"env"`
	Source     string `bson:"source" json:"source" yaml:"source"`
	GrayTag    string `bson:"gray_tag" json:"gray_tag" yaml:"gray_tag"`
	Production bool   `bson:"production" json:"production" yaml:"production"`
}

type NacosJobSpec struct {
	NacosID           string                 `bson:"nacos_id"            json:"nacos_id"            yaml:"nacos_id"`
	NamespaceID       string                 `bson:"namespace_id"        json:"namespace_id"        yaml:"namespace_id"`
	GroupName         string                 `bson:"group_name"          json:"group_name"          yaml:"group_name"`
	Source            config.ParamSourceType `bson:"source"              json:"source"              yaml:"source"`
	DefaultNacosDatas []*types.NacosDataID   `bson:"default_nacos_datas" json:"default_nacos_datas" yaml:"default_nacos_datas"`
	NacosDatas        []*types.NacosConfig   `bson:"nacos_datas"         json:"nacos_datas"         yaml:"nacos_datas"`
	NacosDataOptions  []*types.NacosConfig   `bson:"nacos_filtered_data" json:"nacos_filtered_data" yaml:"nacos_filtered_data"`
	NacosDataRange    []string               `bson:"nacos_data_range"    json:"nacos_data_range"    yaml:"nacos_data_range"`
	DataFixed         bool                   `bson:"data_fixed"          json:"data_fixed"          yaml:"data_fixed"`
}

type ApisixJobSpec struct {
	ApisixID string `bson:"apisix_id" json:"apisix_id" yaml:"apisix_id"`

	Tasks []*ApisixItemSpec `bson:"tasks" json:"tasks" yaml:"tasks"`
}

type ApisixItemSpec struct {
	Action config.ApisixActionType `bson:"action"        json:"action"        yaml:"action"`
	Type   config.ApisixItemType   `bson:"type"          json:"type"          yaml:"type"`
	Spec   interface{}             `bson:"spec"          json:"spec"          yaml:"spec"`
}

func (s *ApisixItemSpec) GetConfigName() (string, error) {
	if s == nil {
		return "", errors.New("ApisixItemSpec is nil")
	}
	return getApisixConfigName(s.Spec)
}

func getApisixConfigName(spec interface{}) (string, error) {
	if spec == nil {
		return "", errors.New("spec is nil")
	}
	if specMap, ok := spec.(map[string]interface{}); ok {
		name, ok := specMap["name"].(string)
		if ok {
			return strings.TrimSpace(name), nil
		}
		return "", errors.New("config name is empty from spec")
	}
	return "", errors.New("spec is not a map type")
}

type PingCodeJobSpec struct {
	PingCodeID       string                 `bson:"pingcode_id"         json:"pingcode_id"         yaml:"pingcode_id"`
	Source           config.ParamSourceType `bson:"source"              json:"source"              yaml:"source"`
	ProjectID        string                 `bson:"project_id"          json:"project_id"          yaml:"project_id"`
	ProjectName      string                 `bson:"project_name"        json:"project_name"        yaml:"project_name"`
	BoardID          string                 `bson:"board_id"            json:"board_id"            yaml:"board_id"`
	SprintID         string                 `bson:"sprint_id"           json:"sprint_id"           yaml:"sprint_id"`
	WorkItemTypeID   string                 `bson:"workitem_type_id"    json:"workitem_type_id"    yaml:"workitem_type_id"`
	WorkItemStateIDs []string               `bson:"workitem_state_ids"  json:"workitem_state_ids"  yaml:"workitem_state_ids"`
	WorkItems        []*PingCodeWorkItem    `bson:"workitems"           json:"workitems"           yaml:"workitems"`
	DataFixed        bool                   `bson:"data_fixed"          json:"data_fixed"          yaml:"data_fixed"`
}

type TapdJobSpec struct {
	TapdID       string                     `bson:"tapd_id"             json:"tapd_id"             yaml:"tapd_id"`
	Source       config.ParamSourceType     `bson:"source"              json:"source"              yaml:"source"`
	Type         string                     `bson:"type"                json:"type"                yaml:"type"`
	ProjectID    string                     `bson:"project_id"          json:"project_id"          yaml:"project_id"`
	ProjectName  string                     `bson:"project_name"        json:"project_name"        yaml:"project_name"`
	SourceStatus config.TapdIterationStatus `bson:"source_status"       json:"source_status"       yaml:"source_status"`
	Status       config.TapdIterationStatus `bson:"status"              json:"status"              yaml:"status"`
	Iterations   []*TapdIteration           `bson:"iterations"          json:"iterations"          yaml:"iterations"`
}

type WorkflowTriggerJobSpec struct {
	IsEnableCheck bool                       `bson:"is_enable_check" json:"is_enable_check" yaml:"is_enable_check"`
	TriggerType   config.WorkflowTriggerType `bson:"trigger_type" json:"trigger_type" yaml:"trigger_type"`
	// FixedWorkflowList is the only field used for trigger_type = fixed
	FixedWorkflowList []*ServiceTriggerWorkflowInfo `bson:"fixed_workflow_list" json:"fixed_workflow_list" yaml:"fixed_workflow_list"`

	// ServiceTriggerWorkflow and other fields are used for trigger_type = common
	ServiceTriggerWorkflow []*ServiceTriggerWorkflowInfo    `bson:"service_trigger_workflow" json:"service_trigger_workflow" yaml:"service_trigger_workflow"`
	Source                 config.TriggerWorkflowSourceType `bson:"source" json:"source" yaml:"source"`
	SourceJobName          string                           `bson:"source_job_name" json:"source_job_name" yaml:"source_job_name"`
	SourceService          []*ServiceWithModule             `bson:"source_service" json:"source_service" yaml:"source_service"`
}

type ServiceTriggerWorkflowInfo struct {
	ServiceName   string   `bson:"service_name" json:"service_name" yaml:"service_name"`
	ServiceModule string   `bson:"service_module" json:"service_module" yaml:"service_module"`
	WorkflowName  string   `bson:"workflow_name" json:"workflow_name" yaml:"workflow_name"`
	ProjectName   string   `bson:"project_name" json:"project_name" yaml:"project_name"`
	Params        []*Param `bson:"params" json:"params" yaml:"params"`
}

type OfflineServiceJobSpec struct {
	EnvType  config.EnvType `bson:"env_type" json:"env_type" yaml:"env_type"`
	EnvName  string         `bson:"env_name" json:"env_name" yaml:"env_name"`
	Source   string         `bson:"source" json:"source" yaml:"source"`
	Services []string       `bson:"services" json:"services" yaml:"services"`
}

type JobAdvancedSettings struct {
	// 超时时间
	Timeout int64 `bson:"timeout"                json:"timeout"               yaml:"timeout"`
	// 集群选择
	ClusterID     string `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	ClusterSource string `bson:"cluster_source"         json:"cluster_source"        yaml:"cluster_source"`
	// 操作系统规格
	ResourceRequest setting.Request     `bson:"res_req"                json:"res_req"               yaml:"res_req"`
	ResReqSpec      setting.RequestSpec `bson:"res_req_spec"           json:"res_req_spec"          yaml:"res_req_spec"`
	// 调度策略
	StrategyID string `bson:"strategy_id"            json:"strategy_id"           yaml:"strategy_id"`
	// 使用宿主机 docker daemon
	UseHostDockerDaemon bool `bson:"use_host_docker_daemon,omitempty" json:"use_host_docker_daemon,omitempty" yaml:"use_host_docker_daemon"`
	// 任务标签
	CustomAnnotations []*util.KeyValue `bson:"custom_annotations" json:"custom_annotations" yaml:"custom_annotations"`
	// 任务注解
	CustomLabels []*util.KeyValue `bson:"custom_labels"      json:"custom_labels"      yaml:"custom_labels"`
	// 共享存储配置
	ShareStorageInfo *ShareStorageInfo `bson:"share_storage_info"     json:"share_storage_info"    yaml:"share_storage_info"`
	Storages         *Storages         `bson:"storages"      json:"storages"      yaml:"storages"`
}

type JobProperties struct {
	Timeout         int64               `bson:"timeout"                json:"timeout"               yaml:"timeout"`
	ResourceRequest setting.Request     `bson:"res_req"                json:"res_req"               yaml:"res_req"`
	ResReqSpec      setting.RequestSpec `bson:"res_req_spec"           json:"res_req_spec"          yaml:"res_req_spec"`
	Infrastructure  string              `bson:"infrastructure"         json:"infrastructure"        yaml:"infrastructure"`
	VMLabels        []string            `bson:"vm_labels"              json:"vm_labels"             yaml:"vm_labels"`
	ClusterID       string              `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	ClusterSource   string              `bson:"cluster_source"         json:"cluster_source"        yaml:"cluster_source"`
	StrategyID      string              `bson:"strategy_id"            json:"strategy_id"           yaml:"strategy_id"`
	BuildOS         string              `bson:"build_os"               json:"build_os"              yaml:"build_os,omitempty"`
	ImageFrom       string              `bson:"image_from"             json:"image_from"            yaml:"image_from,omitempty"`
	ImageID         string              `bson:"image_id"               json:"image_id"              yaml:"image_id,omitempty"`
	Namespace       string              `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	Envs            KeyValList          `bson:"envs"                   json:"envs"                  yaml:"envs"`
	// log user-defined variables, shows in workflow task detail.
	CustomEnvs          []*KeyVal              `bson:"custom_envs"            json:"custom_envs"           yaml:"custom_envs,omitempty"`
	Params              []*Param               `bson:"params"                 json:"params"                yaml:"params"`
	LogFileName         string                 `bson:"log_file_name"          json:"log_file_name"         yaml:"log_file_name"`
	DockerHost          string                 `bson:"-"                      json:"docker_host,omitempty" yaml:"docker_host,omitempty"`
	Registries          []*RegistryNamespace   `bson:"registries"             json:"registries"            yaml:"registries"`
	Cache               types.Cache            `bson:"cache"                  json:"cache"                 yaml:"cache"`
	CacheEnable         bool                   `bson:"cache_enable"           json:"cache_enable"          yaml:"cache_enable"`
	CacheDirType        types.CacheDirType     `bson:"cache_dir_type"         json:"cache_dir_type"        yaml:"cache_dir_type"`
	CacheUserDir        string                 `bson:"cache_user_dir"         json:"cache_user_dir"        yaml:"cache_user_dir"`
	IgnoreCache         bool                   `bson:"ignore_cache,omitempty" json:"ignore_cache,omitempty" yaml:"ignore_cache,omitempty"`
	ShareStorageDetails []*StorageDetail       `bson:"share_storage_details"  json:"share_storage_details" yaml:"-"`
	EnablePrivileged    bool                   `bson:"enable_privileged,omitempty" json:"enable_privileged,omitempty" yaml:"enable_privileged,omitempty"`
	UseHostDockerDaemon bool                   `bson:"use_host_docker_daemon,omitempty" json:"use_host_docker_daemon,omitempty" yaml:"use_host_docker_daemon"`
	Storages            []*types.NFSProperties `bson:"storages"                 json:"storages"                 yaml:"storages"`
	// for VM deploy to get service name to save
	ServiceName string `bson:"service_name" json:"service_name" yaml:"service_name"`

	CustomAnnotations []*util.KeyValue `bson:"custom_annotations" json:"custom_annotations" yaml:"custom_annotations"`
	CustomLabels      []*util.KeyValue `bson:"custom_labels"      json:"custom_labels"      yaml:"custom_labels"`

	// TODO: ???
	Paths string `bson:"-" json:"-" yaml:"-"`
	// Deprecated
	ShareStorageInfo *ShareStorageInfo `bson:"share_storage_info"     json:"share_storage_info"    yaml:"share_storage_info"`
}

func (j *JobProperties) DeepCopyEnvs() []*KeyVal {
	envs := make([]*KeyVal, 0)

	for _, env := range j.Envs {
		choiceOption := make([]string, 0)
		for _, choice := range env.ChoiceOption {
			choiceOption = append(choiceOption, choice)
		}
		envs = append(envs, &KeyVal{
			Key:          env.Key,
			Value:        env.Value,
			Type:         env.Type,
			RegistryID:   env.RegistryID,
			ChoiceOption: choiceOption,
			IsCredential: env.IsCredential,
			Description:  env.Description,
		})
	}
	return envs
}

type Step struct {
	Name     string          `bson:"name"           json:"name"             yaml:"name"`
	Timeout  int64           `bson:"timeout"        json:"timeout"          yaml:"timeout"`
	StepType config.StepType `bson:"type"           json:"type"             yaml:"type"`
	Spec     interface{}     `bson:"spec"           json:"spec"             yaml:"spec"`
}

type Output struct {
	Name        string `bson:"name"           json:"name"             yaml:"name"`
	Description string `bson:"description"    json:"description"      yaml:"description"`
}

type WorkflowV4Hook struct {
	Name                string              `bson:"name"                      json:"name"`
	AutoCancel          bool                `bson:"auto_cancel"               json:"auto_cancel"`
	CheckPatchSetChange bool                `bson:"check_patch_set_change"    json:"check_patch_set_change"`
	Enabled             bool                `bson:"enabled"                   json:"enabled"`
	MainRepo            *MainHookRepo       `bson:"main_repo"                 json:"main_repo"`
	Description         string              `bson:"description,omitempty"     json:"description,omitempty"`
	Repos               []*types.Repository `bson:"-"                         json:"repos,omitempty"`
	IsManual            bool                `bson:"is_manual"                 json:"is_manual"`
	WorkflowArg         *WorkflowV4         `bson:"workflow_arg"              json:"workflow_arg"`
}

type JiraHook struct {
	Name                     string         `bson:"name" json:"name"`
	Enabled                  bool           `bson:"enabled" json:"enabled"`
	Description              string         `bson:"description" json:"description"`
	JiraID                   string         `bson:"jira_id" json:"jira_id"`
	JiraSystemIdentity       string         `bson:"jira_system_identity" json:"jira_system_identity"`
	JiraURL                  string         `bson:"jira_url"             json:"jira_url"`
	EnabledIssueStatusChange bool           `bson:"enabled_issue_status_change" json:"enabled_issue_status_change"`
	FromStatus               JiraHookStatus `bson:"from_status" json:"from_status"`
	ToStatus                 JiraHookStatus `bson:"to_status" json:"to_status"`
	WorkflowArg              *WorkflowV4    `bson:"workflow_arg" json:"workflow_arg"`
}

type JiraHookStatus struct {
	ID   string `bson:"id,omitempty"                 json:"id,omitempty"`
	Name string `bson:"name,omitempty"               json:"name,omitempty"`
}

type MeegoHook struct {
	Name                string      `bson:"name" json:"name"`
	MeegoID             string      `bson:"meego_id" json:"meego_id"`
	MeegoSystemIdentity string      `bson:"meego_system_identity" json:"meego_system_identity"`
	MeegoURL            string      `bson:"meego_url"             json:"meego_url"`
	Enabled             bool        `bson:"enabled" json:"enabled"`
	Description         string      `bson:"description" json:"description"`
	WorkflowArg         *WorkflowV4 `bson:"workflow_arg" json:"workflow_arg"`
}

type GeneralHook struct {
	Name        string      `bson:"name" json:"name"`
	Enabled     bool        `bson:"enabled" json:"enabled"`
	Description string      `bson:"description" json:"description"`
	WorkflowArg *WorkflowV4 `bson:"workflow_arg" json:"workflow_arg"`
}

type Param struct {
	Name        string `bson:"name"             json:"name"             yaml:"name"`
	Description string `bson:"description"      json:"description"      yaml:"description"`
	// support string/text/choice/repo/file type
	ParamsType    string                 `bson:"type"                      json:"type"                        yaml:"type"`
	Value         string                 `bson:"value"                     json:"value"                       yaml:"value,omitempty"`
	Repo          *types.Repository      `bson:"repo"                      json:"repo"                        yaml:"repo,omitempty"`
	ChoiceOption  []string               `bson:"choice_option,omitempty"   json:"choice_option,omitempty"     yaml:"choice_option,omitempty"`
	ChoiceValue   []string               `bson:"choice_value,omitempty"    json:"choice_value,omitempty"      yaml:"choice_value,omitempty"`
	IsMultiSelect bool                   `bson:"is_multi_select,omitempty" json:"is_multi_select,omitempty"    yaml:"is_multi_select,omitempty"`
	Script        string                 `bson:"script,omitempty"          json:"script,omitempty"            yaml:"script,omitempty"`
	CallFunction  string                 `bson:"call_function,omitempty"   json:"call_function,omitempty"     yaml:"call_function,omitempty"`
	FileID        string                 `bson:"file_id,omitempty"         json:"file_id,omitempty"           yaml:"file_id,omitempty"`
	FileName      string                 `bson:"file_name,omitempty"       json:"file_name,omitempty"         yaml:"file_name,omitempty"`
	FilePath      string                 `bson:"file_path,omitempty"       json:"file_path,omitempty"         yaml:"file_path,omitempty"`
	Default       string                 `bson:"default"                   json:"default"                     yaml:"default"`
	IsCredential  bool                   `bson:"is_credential"             json:"is_credential"               yaml:"is_credential"`
	Source        config.ParamSourceType `bson:"source,omitempty"          json:"source,omitempty"            yaml:"source,omitempty"`
	Required      bool                   `bson:"required,omitempty"        json:"required,omitempty"          yaml:"required,omitempty"`
}

func (p *Param) GetValue() string {
	if p.IsMultiValue() {
		return strings.Join(p.ChoiceValue, ",")
	}
	if p.ParamsType == "file" {
		return p.GetFileValue()
	}
	return p.Value
}

func (p *Param) IsMultiValue() bool {
	return p.ParamsType == string(MultiSelectType) || (p.ParamsType == string(Script) && p.IsMultiSelect)
}

// GetFileValue returns the file path with /zadig_files/ prefix using the actual fileName
func (p *Param) GetFileValue() string {
	if p.FileID == "" {
		return ""
	}

	// Use the global resolver function if available
	if GetFileNameByID != nil {
		fileName, err := GetFileNameByID(p.FileID)
		if err == nil && fileName != "" {
			return fmt.Sprintf("%s/%s", p.FilePath, fileName)
		}
	}

	// Fallback: return empty string if we can't resolve the file name
	return ""
}

type ShareStorage struct {
	Name string `bson:"name"             json:"name"             yaml:"name"`
	Path string `bson:"path"             json:"path"             yaml:"path"`
}

type ShareStorageInfo struct {
	Enabled       bool            `bson:"enabled"             json:"enabled"             yaml:"enabled"`
	ShareStorages []*ShareStorage `bson:"share_storages"      json:"share_storages"      yaml:"share_storages"`
}

type StorageDetail struct {
	Type      types.MediumType `bson:"type"             json:"type"             yaml:"type"`
	Name      string           `bson:"name"             json:"name"             yaml:"name"`
	SubPath   string           `bson:"sub_path"         json:"sub_path"         yaml:"sub_path"`
	MountPath string           `bson:"mount_path"       json:"mount_path"       yaml:"mount_path"`
}

type TestStatsInProperties struct {
	RunningJobName string  `bson:"running_job_name" json:"running_job_name"`
	Type           string  `bson:"type" json:"type"`
	TestName       string  `bson:"name" json:"name"`
	TestCaseNum    int     `bson:"total_case_num" json:"total_case_num"`
	SuccessCaseNum int     `bson:"success_case_num" json:"success_case_num"`
	TestTime       float64 `bson:"time" json:"time"`
}

func IToiYaml(before interface{}, after interface{}) error {
	b, err := yaml.Marshal(before)
	if err != nil {
		return fmt.Errorf("marshal task error: %v", err)
	}

	if err := yaml.Unmarshal(b, after); err != nil {
		return fmt.Errorf("unmarshal task error: %v", err)
	}
	return nil
}

func (WorkflowV4) TableName() string {
	return "workflow_v4"
}

// CustomField use to display custom field of workflow history tasks
type CustomField struct {
	TaskID                 int            `bson:"task_id"                             json:"task_id"`
	Status                 int            `bson:"status"                              json:"status"`
	Duration               int            `bson:"duration"                            json:"duration"`
	Executor               int            `bson:"executor"                            json:"executor"`
	Remark                 int            `bson:"remark"                              json:"remark"`
	Branch                 int            `bson:"branch"                              json:"branch"`
	ReleasePlan            int            `bson:"release_plan"                        json:"release_plan"`
	LarkWorkItemLink       int            `bson:"lark_work_item_link"                 json:"lark_work_item_link"`
	BuildServiceComponent  map[string]int `bson:"build_service_component,omitempty"   json:"build_service_component,omitempty"`
	BuildCodeMsg           map[string]int `bson:"build_code_msg,omitempty"            json:"build_code_msg,omitempty"`
	DeployServiceComponent map[string]int `bson:"deploy_service_component,omitempty"  json:"deploy_service_component,omitempty"`
	DeployEnv              map[string]int `bson:"deploy_env,omitempty"                json:"deploy_env,omitempty"`
	TestResult             map[string]int `bson:"test_result,omitempty"               json:"test_result,omitempty"`
}
