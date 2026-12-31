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
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commontypes "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/types"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/blueking"
	"github.com/koderover/zadig/v2/pkg/tool/pingcode"
	"github.com/koderover/zadig/v2/pkg/types"
)

type WorkflowTask struct {
	ID                  primitive.ObjectID            `bson:"_id,omitempty"             json:"id,omitempty"`
	TaskID              int64                         `bson:"task_id"                   json:"task_id"`
	WorkflowName        string                        `bson:"workflow_name"             json:"workflow_name"`
	WorkflowDisplayName string                        `bson:"workflow_display_name"     json:"workflow_display_name"`
	Params              []*Param                      `bson:"params"                    json:"params"`
	WorkflowArgs        *WorkflowV4                   `bson:"workflow_args"             json:"workflow_args"`
	OriginWorkflowArgs  *WorkflowV4                   `bson:"origin_workflow_args"      json:"origin_workflow_args"`
	GlobalContext       map[string]string             `bson:"global_context"            json:"global_context"`
	ClusterIDMap        map[string]bool               `bson:"cluster_id_map"            json:"cluster_id_map"`
	Status              config.Status                 `bson:"status"                    json:"status,omitempty"`
	Reverted            bool                          `bson:"reverted"                  json:"reverted"`
	Remark              string                        `bson:"remark,omitempty"          json:"remark"`
	TaskCreator         string                        `bson:"task_creator"              json:"task_creator,omitempty"`
	TaskCreatorAccount  string                        `bson:"task_creator_account"      json:"task_creator_account,omitempty"`
	TaskCreatorID       string                        `bson:"task_creator_id"           json:"task_creator_id,omitempty"`
	TaskCreatorPhone    string                        `bson:"task_creator_phone"        json:"task_creator_phone"`
	TaskCreatorEmail    string                        `bson:"task_creator_email"        json:"task_creator_email"`
	TaskRevoker         string                        `bson:"task_revoker,omitempty"    json:"task_revoker,omitempty"`
	TaskRevokerID       string                        `bson:"task_revoker_id,omitempty" json:"task_revoker_id,omitempty"`
	CreateTime          int64                         `bson:"create_time"               json:"create_time,omitempty"`
	StartTime           int64                         `bson:"start_time"                json:"start_time,omitempty"`
	EndTime             int64                         `bson:"end_time"                  json:"end_time,omitempty"`
	Stages              []*StageTask                  `bson:"stages"                    json:"stages"`
	ProjectName         string                        `bson:"project_name,omitempty"    json:"project_name,omitempty"`
	ProjectDisplayName  string                        `bson:"project_display_name,omitempty"    json:"project_display_name,omitempty"`
	IsDeleted           bool                          `bson:"is_deleted"                json:"is_deleted"`
	IsArchived          bool                          `bson:"is_archived"               json:"is_archived"`
	Error               string                        `bson:"error,omitempty"           json:"error,omitempty"`
	IsRestart           bool                          `bson:"is_restart"                json:"is_restart"`
	RetryNum            int                           `bson:"retry_num"                 json:"retry_num"`
	IsDebug             bool                          `bson:"is_debug"                  json:"is_debug"`
	ShareStorages       []*ShareStorage               `bson:"share_storages"            json:"share_storages"`
	Type                config.CustomWorkflowTaskType `bson:"type"                      json:"type"`
	Hash                string                        `bson:"hash"                      json:"hash"`
	ApprovalTicketID    string                        `bson:"approval_ticket_id"        json:"approval_ticket_id"`
	ApprovalID          string                        `bson:"approval_id"               json:"approval_id"`
	ReleasePlan         *ReleasePlanRef               `bson:"release_plan,omitempty"    json:"release_plan,omitempty"`

	LarkProjectKey        string `bson:"lark_project_key"          json:"lark_project_key"`
	LarkProjectSimpleName string `bson:"lark_project_simple_name"  json:"lark_project_simple_name"`
	LarkWorkItemTypeKey   string `bson:"lark_workitem_type_key"    json:"lark_workitem_type_key"`
	LarkWorkItemAPIName   string `bson:"lark_workitem_api_name"    json:"lark_workitem_api_name"`
	LarkWorkItemID        string `bson:"lark_workitem_id"          json:"lark_workitem_id"`
}

func (WorkflowTask) TableName() string {
	return "workflow_task"
}

func (task *WorkflowTask) Finished() bool {
	status := task.Status
	return status == config.StatusPassed || status == config.StatusFailed || status == config.StatusTimeout || status == config.StatusCancelled
}

type StageTask struct {
	Name       string        `bson:"name"            json:"name"`
	Status     config.Status `bson:"status"          json:"status"`
	StartTime  int64         `bson:"start_time"      json:"start_time,omitempty"`
	EndTime    int64         `bson:"end_time"        json:"end_time,omitempty"`
	Parallel   bool          `bson:"parallel"        json:"parallel,omitempty"`
	ManualExec *ManualExec   `bson:"manual_exec"     json:"manual_exec,omitempty"`
	Jobs       []*JobTask    `bson:"jobs"            json:"jobs,omitempty"`
	Error      string        `bson:"error"           json:"error"`
}

type JobTask struct {
	ProjectKey  string `bson:"project_key"         json:"project_key"`
	WorkflowKey string `bson:"workflow_key"        json:"workflow_key"`
	// job key, used by variables in context
	Key string `bson:"key"                 json:"key"`
	// job name, and also the job id, unique in a workflow, also used in k8s job's container name
	Name string `bson:"name"                json:"name"`
	// job origin name in workflow
	OriginName string `bson:"origin_name"         json:"origin_name"`
	// job display name, used in frontend or in notification
	DisplayName string `bson:"display_name"        json:"display_name"`
	// k8s' job name for this job
	K8sJobName string `bson:"k8s_job_name"        json:"k8s_job_name"`
	// JobInfo contains the fields that make up the job task name, for frontend display
	JobInfo          interface{}              `bson:"job_info"            json:"job_info"`
	JobType          string                   `bson:"type"                json:"type"`
	Status           config.Status            `bson:"status"              json:"status"`
	StartTime        int64                    `bson:"start_time"          json:"start_time,omitempty"`
	EndTime          int64                    `bson:"end_time"            json:"end_time,omitempty"`
	Error            string                   `bson:"error"               json:"error"`
	Timeout          int64                    `bson:"timeout"             json:"timeout"`
	Spec             interface{}              `bson:"spec"                json:"spec"`
	Outputs          []*Output                `bson:"outputs"             json:"outputs"`
	BreakpointBefore bool                     `bson:"breakpoint_before"   json:"breakpoint_before"`
	BreakpointAfter  bool                     `bson:"breakpoint_after"    json:"breakpoint_after"`
	ServiceModules   []*WorkflowServiceModule `bson:"service_modules"     json:"service_modules"`
	Infrastructure   string                   `bson:"infrastructure"      json:"infrastructure"`
	VMLabels         []string                 `bson:"vm_labels"           json:"vm_labels"`

	ErrorPolicy   *JobErrorPolicy   `bson:"error_policy"         yaml:"error_policy"         json:"error_policy"`
	ExecutePolicy *JobExecutePolicy `bson:"execute_policy"       yaml:"execute_policy"       json:"execute_policy"`
	NotifyCtls    []*NotifyCtl      `bson:"notify_ctls,omitempty" yaml:"notify_ctls,omitempty" json:"notify_ctls,omitempty"`
	// ErrorHandler is the user ID who did the error handling
	ErrorHandlerUserID   string `bson:"error_handler_user_id"  yaml:"error_handler_user_id" json:"error_handler_user_id"`
	ErrorHandlerUserName string `bson:"error_handler_username"  yaml:"error_handler_username" json:"error_handler_username"`

	RetryCount int  `bson:"retry_count" json:"retry_count" yaml:"retry_count"`
	Reverted   bool `bson:"reverted"    json:"reverted"    yaml:"reverted"`
}

type TaskJobInfo struct {
	RandStr       string `bson:"rand_str"        json:"rand_str"`
	TestType      string `bson:"test_type"       json:"test_type"`
	TestingName   string `bson:"testing_name"    json:"testing_name"`
	JobName       string `bson:"job_name"        json:"job_name"`
	ServiceName   string `bson:"service_name"    json:"service_name"`
	ServiceModule string `bson:"service_module"  json:"service_module"`
}

type WorkflowTaskPreview struct {
	TaskID                int64           `bson:"task_id"                   json:"task_id"`
	TaskCreator           string          `bson:"task_creator"              json:"task_creator"`
	ProjectName           string          `bson:"project_name"              json:"project_name"`
	WorkflowName          string          `bson:"workflow_name"             json:"workflow_name"`
	WorkflowDisplayName   string          `bson:"workflow_display_name"     json:"workflow_display_name"`
	Remark                string          `bson:"remark"                    json:"remark"`
	Status                config.Status   `bson:"status"                    json:"status"`
	Reverted              bool            `bson:"reverted"                  json:"reverted"`
	CreateTime            int64           `bson:"create_time"               json:"create_time,omitempty"`
	StartTime             int64           `bson:"start_time"                json:"start_time,omitempty"`
	EndTime               int64           `bson:"end_time"                  json:"end_time,omitempty"`
	WorkflowArgs          *WorkflowV4     `bson:"workflow_args"             json:"-"`
	Stages                []*StagePreview `bson:"stages"                    json:"stages,omitempty"`
	LarkProjectSimpleName string          `bson:"lark_project_simple_name"  json:"lark_project_simple_name"`
	LarkWorkItemAPIName   string          `bson:"lark_workitem_api_name"    json:"lark_workitem_api_name"`
	LarkWorkItemID        string          `bson:"lark_workitem_id"          json:"lark_workitem_id"`
	Hash                  string          `bson:"hash"                      json:"hash"`
	ReleasePlan           *ReleasePlanRef `bson:"release_plan,omitempty"    json:"release_plan,omitempty"`
}

type ReleasePlanRef struct {
	ID    string `bson:"id"    json:"id"`
	Name  string `bson:"name"  json:"name"`
	Index int64  `bson:"index" json:"index"`
}

type StagePreview struct {
	Name       string        `bson:"name"          json:"name"`
	Status     config.Status `bson:"status"        json:"status"`
	StartTime  int64         `bson:"start_time"    json:"start_time,omitempty"`
	EndTime    int64         `bson:"end_time"      json:"end_time,omitempty"`
	Parallel   bool          `bson:"parallel"      json:"parallel,omitempty"`
	ManualExec *ManualExec   `bson:"manual_exec"   json:"manual_exec,omitempty"`
	Jobs       []*JobPreview `bson:"jobs"          json:"jobs,omitempty"`
	Error      string        `bson:"error"         json:"error"`
}

type JobPreview struct {
	Name           string                   `bson:"name"                json:"name"`
	JobType        string                   `bson:"type"                json:"type"`
	Status         config.Status            `bson:"status"              json:"status"`
	StartTime      int64                    `bson:"start_time"          json:"start_time,omitempty"`
	EndTime        int64                    `bson:"end_time"            json:"end_time,omitempty"`
	Error          string                   `bson:"error"               json:"error"`
	Timeout        int64                    `bson:"timeout"             json:"timeout"`
	ServiceModules []*WorkflowServiceModule `bson:"-"                   json:"service_modules"`
	TestModules    []*WorkflowTestModule    `bson:"-"                   json:"test_modules"`
	Envs           *WorkflowEnv             `bson:"-"                   json:"envs"`
}

type WorkflowTestModule struct {
	JobName        string  `json:"job_name"`
	JobTaskName    string  `json:"job_task_name"`
	Type           string  `json:"type"`
	TestName       string  `json:"name"`
	TestCaseNum    int     `json:"total_case_num"`
	SuccessCaseNum int     `json:"success_case_num"`
	TestTime       float64 `json:"time"`
	Error          string  `json:"error"`
}

type WorkflowEnv struct {
	EnvName    string `json:"env_name"`
	Production bool   `json:"production"`
	EnvAlias   string `json:"env_alias"`
}

type JobTaskCustomDeploySpec struct {
	Namespace          string     `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	ClusterID          string     `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	Timeout            int64      `bson:"timeout"                json:"timeout"               yaml:"timeout"`
	WorkloadType       string     `bson:"workload_type"          json:"workload_type"         yaml:"workload_type"`
	WorkloadName       string     `bson:"workload_name"          json:"workload_name"         yaml:"workload_name"`
	ContainerName      string     `bson:"container_name"         json:"container_name"        yaml:"container_name"`
	Image              string     `bson:"image"                  json:"image"                 yaml:"image"`
	SkipCheckRunStatus bool       `bson:"skip_check_run_status"  json:"skip_check_run_status" yaml:"skip_check_run_status"`
	ReplaceResources   []Resource `bson:"replace_resources"      json:"replace_resources"     yaml:"replace_resources"`
}

type JobTaskDeploySpec struct {
	Env                string                          `bson:"env"                              json:"env"                                 yaml:"env"`
	ServiceName        string                          `bson:"service_name"                     json:"service_name"                        yaml:"service_name"`
	Production         bool                            `bson:"production"                       json:"production"                          yaml:"production"`
	DeployContents     []config.DeployContent          `bson:"deploy_contents"                  json:"deploy_contents"                     yaml:"deploy_contents"`
	KeyVals            []*ServiceKeyVal                `bson:"key_vals"                         json:"key_vals"                            yaml:"key_vals"`     // deprecated since 1.18.0
	VariableKVs        []*commontypes.RenderVariableKV `bson:"variable_kvs"                     json:"variable_kvs"                        yaml:"variable_kvs"` // new since 1.18.0, only used for k8s
	UpdateConfig       bool                            `bson:"update_config"                    json:"update_config"                       yaml:"update_config"`
	IsImportToDeploy   bool                            `bson:"is_import_to_deploy"                    json:"is_import_to_deploy"                       yaml:"is_import_to_deploy"`
	YamlContent        string                          `bson:"yaml_content"                     json:"yaml_content"                        yaml:"yaml_content"`
	ServiceAndImages   []*DeployServiceModule          `bson:"service_and_images"               json:"service_and_images"                  yaml:"service_and_images"`
	ServiceType        string                          `bson:"service_type"                     json:"service_type"                        yaml:"service_type"`
	CreateEnvType      string                          `bson:"env_type"                         json:"env_type"                            yaml:"env_type"`
	SkipCheckRunStatus bool                            `bson:"skip_check_run_status"            json:"skip_check_run_status"               yaml:"skip_check_run_status"`
	ClusterID          string                          `bson:"cluster_id"                       json:"cluster_id"                          yaml:"cluster_id"`
	VersionName        string                          `bson:"version_name"                     json:"version_name"                        yaml:"version_name"`
	Timeout            int                             `bson:"timeout"                          json:"timeout"                             yaml:"timeout"`
	ReplaceResources   []Resource                      `bson:"replace_resources"                json:"replace_resources"                   yaml:"replace_resources"`
	RelatedPodLabels   []map[string]string             `bson:"-"                                json:"-"                                   yaml:"-"`
	// overrideResource is used to do a full yaml override instead of a 2-way merge patching for all the resources
	OverrideResource bool `bson:"override_resource"                json:"override_resource"                   yaml:"override_resource"`
	// for compatibility
	ServiceModule string `bson:"service_module"                   json:"service_module"                      yaml:"-"`
	Image         string `bson:"image"                            json:"image"                               yaml:"-"`
	// for revert
	OriginRevision int64 `bson:"origin_revision"                   json:"origin_revision"                      yaml:"origin_revision"`
}

type JobTaskRestartSpec struct {
	Env                string              `bson:"env"                              json:"env"                                 yaml:"env"`
	ServiceName        string              `bson:"service_name"                     json:"service_name"                        yaml:"service_name"`
	Production         bool                `bson:"production"                       json:"production"                          yaml:"production"`
	DeployType         string              `bson:"deploy_type"                      json:"deploy_type"                         yaml:"deploy_type"`
	SkipCheckRunStatus bool                `bson:"skip_check_run_status"            json:"skip_check_run_status"               yaml:"skip_check_run_status"`
	ClusterID          string              `bson:"cluster_id"                       json:"cluster_id"                          yaml:"cluster_id"`
	Timeout            int                 `bson:"timeout"                          json:"timeout"                             yaml:"timeout"`
	ReplaceResources   []Resource          `bson:"replace_resources"                json:"replace_resources"                   yaml:"replace_resources"`
	RelatedPodLabels   []map[string]string `bson:"-"                                json:"-"                                   yaml:"-"`
}

type JobTaskDeployRevertSpec struct {
	JobTaskCommonRevertSpec `bson:",inline"          json:",inline"          yaml:",inline"`
	Env                     string       `bson:"env"                              json:"env"                                 yaml:"env"`
	ServiceName             string       `bson:"service_name"                     json:"service_name"                        yaml:"service_name"`
	Production              bool         `bson:"production"                       json:"production"                          yaml:"production"`
	ServiceType             string       `bson:"service_type"                     json:"service_type"                        yaml:"service_type"`
	Containers              []*Container `bson:"containers"                       json:"containers"                          yaml:"containers"`
	Yaml                    string       `bson:"yaml"                             json:"yaml"                                yaml:"yaml"`
	VariableYaml            string       `bson:"variable_yaml"                    json:"variable_yaml"                       yaml:"variable_yaml"`
	OverrideKVs             string       `bson:"override_kvs"                     json:"override_kvs"                        yaml:"override_kvs"`
	Revision                int64        `bson:"revision"                         json:"revision"                            yaml:"revision"`
	RevisionCreateTime      int64        `bson:"revision_create_time"             json:"revision_create_time"                yaml:"revision_create_time"`
	OverrideResource        bool         `bson:"override_resource"                json:"override_resource"                   yaml:"override_resource"`
}

type DeployServiceModule struct {
	ServiceModule string `bson:"service_module"                   json:"service_module"                      yaml:"service_module"`
	Image         string `bson:"image"                            json:"image"                               yaml:"image"`
	ImageName     string `bson:"image_name"                       json:"image_name"                          yaml:"image_name"`
}

type Resource struct {
	Name        string `bson:"name"                              json:"name"                                 yaml:"name"`
	Kind        string `bson:"kind"                              json:"kind"                                 yaml:"kind"`
	Container   string `bson:"container"                         json:"container"                            yaml:"container"`
	Origin      string `bson:"origin"                            json:"origin"                               yaml:"origin"`
	PodOwnerUID string `bson:"pod_owner_uid"                     json:"pod_owner_uid"                        yaml:"pod_owner_uid"`
}

type JobTaskHelmDeploySpec struct {
	Env            string                  `bson:"env"                              json:"env"                                 yaml:"env"`
	Source         config.DeploySourceType `bson:"source"                           json:"source"                   yaml:"source" `
	ServiceName    string                  `bson:"service_name"                     json:"service_name"                        yaml:"service_name"`
	ServiceType    string                  `bson:"service_type"                     json:"service_type"                        yaml:"service_type"`
	DeployContents []config.DeployContent  `bson:"deploy_contents"                  json:"deploy_contents"                     yaml:"deploy_contents"`
	KeyVals        []*ServiceKeyVal        `bson:"key_vals"                         json:"key_vals"                            yaml:"key_vals"`
	// VariableYaml stores the variable YAML provided by user
	VariableYaml string `bson:"variable_yaml"                    json:"variable_yaml"                       yaml:"variable_yaml"`
	// OverrideKVs stores the effective Helm kv values applied during deployment
	// for task detail display.
	OverrideKVs string `bson:"override_kvs"                     json:"override_kvs"                        yaml:"override_kvs"`
	// OverrideKVPatch stores only workflow-scoped Helm override changes
	// (allowed runtime inputs and source=other expressions) to be merged onto
	// the live environment OverrideValues at execution time.
	OverrideKVPatch string `bson:"override_kv_patch,omitempty"      json:"override_kv_patch,omitempty"         yaml:"override_kv_patch,omitempty"`
	// IsProduction added since 1.18, indicator of production environment deployment job
	IsProduction bool   `bson:"is_production" yaml:"is_production" json:"is_production"`
	YamlContent  string `bson:"yaml_content"                     json:"yaml_content"                        yaml:"yaml_content"`
	// UserSuppliedValue added since 1.18, the values that users gives.
	UserSuppliedValue            string                    `bson:"user_supplied_value" json:"user_supplied_value" yaml:"user_supplied_value"`
	UpdateConfig                 bool                      `bson:"update_config"                    json:"update_config"                       yaml:"update_config"`
	SkipCheckRunStatus           bool                      `bson:"skip_check_run_status"            json:"skip_check_run_status"               yaml:"skip_check_run_status"`
	SkipCheckHelmWorkfloadStatus bool                      `bson:"skip_check_helm_workload_status"  json:"skip_check_helm_workload_status"     yaml:"skip_check_helm_workload_status"`
	ImageAndModules              []*ImageAndServiceModule  `bson:"image_and_service_modules"        json:"image_and_service_modules"           yaml:"image_and_service_modules"`
	ClusterID                    string                    `bson:"cluster_id"                       json:"cluster_id"                          yaml:"cluster_id"`
	ReleaseName                  string                    `bson:"release_name"                     json:"release_name"                        yaml:"release_name"`
	VersionName                  string                    `bson:"version_name"                     json:"version_name"                        yaml:"version_name"`
	Timeout                      int                       `bson:"timeout"                          json:"timeout"                             yaml:"timeout"`
	MaxHistory                   int                       `bson:"max_history"                      json:"max_history"                         yaml:"max_history"`
	ReplaceResources             []Resource                `bson:"replace_resources"                json:"replace_resources"                   yaml:"replace_resources"`
	OriginRevision               int64                     `bson:"origin_revision"                  json:"origin_revision"                     yaml:"origin_revision"`
	ValueMergeStrategy           config.ValueMergeStrategy `bson:"value_merge_strategy"             json:"value_merge_strategy"                yaml:"value_merge_strategy"`
	SkipUpgradeCRDs              bool                      `bson:"skip_upgrade_crds"                json:"skip_upgrade_crds"                   yaml:"skip_upgrade_crds"`
}

func (j *JobTaskHelmDeploySpec) GetDeployImages() []string {
	images := make([]string, 0)
	for _, imageAndModule := range j.ImageAndModules {
		images = append(images, imageAndModule.Image)
	}
	return images
}

type JobTaskHelmChartDeploySpec struct {
	Env                string           `bson:"env"                              json:"env"                                 yaml:"env"`
	Production         bool             `bson:"production"                      json:"production"                         yaml:"production"`
	DeployHelmChart    *DeployHelmChart `bson:"deploy_helm_chart"       yaml:"deploy_helm_chart"          json:"deploy_helm_chart"`
	SkipCheckRunStatus bool             `bson:"skip_check_run_status"            json:"skip_check_run_status"               yaml:"skip_check_run_status"`
	ClusterID          string           `bson:"cluster_id"                       json:"cluster_id"                          yaml:"cluster_id"`
	Timeout            int              `bson:"timeout"                          json:"timeout"                             yaml:"timeout"`
	MaxHistory         int              `bson:"max_history"                      json:"max_history"                         yaml:"max_history"`
}

type ImageAndServiceModule struct {
	ServiceModule string `bson:"service_module"                     json:"service_module"                        yaml:"service_module"`
	Image         string `bson:"image"                              json:"image"                                 yaml:"image"`
}

type JobTaskFreestyleSpec struct {
	Properties JobProperties `bson:"properties"          json:"properties"        yaml:"properties"`
	Steps      []*StepTask   `bson:"steps"               json:"steps"             yaml:"steps"`
}

type JobTaskPluginSpec struct {
	Properties JobProperties   `bson:"properties"          json:"properties"        yaml:"properties"`
	Plugin     *PluginTemplate `bson:"plugin"              json:"plugin"            yaml:"plugin"`
}

type JobTaskBlueGreenDeploySpec struct {
	ClusterID        string `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	Namespace        string `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	DockerRegistryID string `bson:"docker_registry_id"     json:"docker_registry_id"    yaml:"docker_registry_id"`
	// unit is minute.
	DeployTimeout      int64   `bson:"deploy_timeout"              json:"deploy_timeout"             yaml:"deploy_timeout"`
	K8sServiceName     string  `bson:"k8s_service_name"            json:"k8s_service_name"           yaml:"k8s_service_name"`
	BlueK8sServiceName string  `bson:"blue_k8s_service_name"       json:"blue_k8s_service_name"      yaml:"blue_k8s_service_name"`
	WorkloadType       string  `bson:"workload_type"               json:"workload_type"              yaml:"workload_type"`
	WorkloadName       string  `bson:"workload_name"               json:"workload_name"              yaml:"workload_name"`
	BlueWorkloadName   string  `bson:"blue_workload_name"          json:"blue_workload_name"         yaml:"blue_workload_name"`
	ContainerName      string  `bson:"container_name"              json:"container_name"             yaml:"container_name"`
	Version            string  `bson:"version"                     json:"version"                    yaml:"version"`
	Image              string  `bson:"image"                       json:"image"                      yaml:"image"`
	FirstDeploy        bool    `bson:"first_deploy"                json:"first_deploy"               yaml:"first_deploy"`
	Events             *Events `bson:"events"                      json:"events"                     yaml:"events"`
}

type JobTaskBlueGreenDeployV2Spec struct {
	Production    bool                      `bson:"production"               json:"production"              yaml:"production"`
	Env           string                    `bson:"env"               json:"env"              yaml:"env"`
	Service       *BlueGreenDeployV2Service `bson:"service"                      json:"service"                     yaml:"service"`
	Events        *Events                   `bson:"events"                      json:"events"                     yaml:"events"`
	DeployTimeout int                       `bson:"deploy_timeout"              json:"deploy_timeout"             yaml:"deploy_timeout"`
}

type JobTaskBlueGreenReleaseSpec struct {
	ClusterID          string  `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	Namespace          string  `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	K8sServiceName     string  `bson:"k8s_service_name"       json:"k8s_service_name"      yaml:"k8s_service_name"`
	BlueK8sServiceName string  `bson:"blue_k8s_service_name"  json:"blue_k8s_service_name" yaml:"blue_k8s_service_name"`
	WorkloadType       string  `bson:"workload_type"          json:"workload_type"         yaml:"workload_type"`
	WorkloadName       string  `bson:"workload_name"          json:"workload_name"         yaml:"workload_name"`
	BlueWorkloadName   string  `bson:"blue_workload_name"     json:"blue_workload_name"    yaml:"blue_workload_name"`
	Version            string  `bson:"version"                json:"version"               yaml:"version"`
	Image              string  `bson:"image"                  json:"image"                 yaml:"image"`
	ContainerName      string  `bson:"container_name"         json:"container_name"        yaml:"container_name"`
	Events             *Events `bson:"events"                 json:"events"                yaml:"events"`
}

type JobTaskBlueGreenReleaseV2Spec struct {
	Production    bool                      `bson:"production"               json:"production"              yaml:"production"`
	Env           string                    `bson:"env"               json:"env"              yaml:"env"`
	Namespace     string                    `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	Service       *BlueGreenDeployV2Service `bson:"service"                      json:"service"                     yaml:"service"`
	Events        *Events                   `bson:"events"                 json:"events"                yaml:"events"`
	DeployTimeout int                       `bson:"deploy_timeout"              json:"deploy_timeout"             yaml:"deploy_timeout"`
}

type JobTaskCanaryDeploySpec struct {
	ClusterID        string `bson:"cluster_id"             json:"cluster_id"            yaml:"cluster_id"`
	Namespace        string `bson:"namespace"              json:"namespace"             yaml:"namespace"`
	DockerRegistryID string `bson:"docker_registry_id"     json:"docker_registry_id"    yaml:"docker_registry_id"`
	// unit is minute.
	DeployTimeout      int64   `bson:"deploy_timeout"                 json:"deploy_timeout"                yaml:"deploy_timeout"`
	K8sServiceName     string  `bson:"k8s_service_name"               json:"k8s_service_name"              yaml:"k8s_service_name"`
	WorkloadType       string  `bson:"workload_type"                  json:"workload_type"                 yaml:"workload_type"`
	WorkloadName       string  `bson:"workload_name"                  json:"workload_name"                 yaml:"workload_name"`
	ContainerName      string  `bson:"container_name"                 json:"container_name"                yaml:"container_name"`
	CanaryPercentage   int     `bson:"canary_percentage"              json:"canary_percentage"             yaml:"canary_percentage"`
	CanaryReplica      int     `bson:"canary_replica"                 json:"canary_replica"                yaml:"canary_replica"`
	CanaryWorkloadName string  `bson:"canary_workload_name"           json:"canary_workload_name"          yaml:"canary_workload_name"`
	Version            string  `bson:"version"                        json:"version"                       yaml:"version"`
	Image              string  `bson:"image"                          json:"image"                         yaml:"image"`
	Events             *Events `bson:"events"                         json:"events"                        yaml:"events"`
}

type JobTaskCanaryReleaseSpec struct {
	ClusterID          string `bson:"cluster_id"             json:"cluster_id"             yaml:"cluster_id"`
	Namespace          string `bson:"namespace"              json:"namespace"              yaml:"namespace"`
	K8sServiceName     string `bson:"k8s_service_name"       json:"k8s_service_name"       yaml:"k8s_service_name"`
	WorkloadType       string `bson:"workload_type"          json:"workload_type"          yaml:"workload_type"`
	WorkloadName       string `bson:"workload_name"          json:"workload_name"          yaml:"workload_name"`
	ContainerName      string `bson:"container_name"         json:"container_name"         yaml:"container_name"`
	Version            string `bson:"version"                json:"version"                yaml:"version"`
	Image              string `bson:"image"                  json:"image"                  yaml:"image"`
	CanaryWorkloadName string `bson:"canary_workload_name"   json:"canary_workload_name"   yaml:"canary_workload_name"`
	// unit is minute.
	ReleaseTimeout int64   `bson:"release_timeout"        json:"release_timeout"       yaml:"release_timeout"`
	Events         *Events `bson:"events"                 json:"events"                yaml:"events"`
}

type JobTaskGrayReleaseSpec struct {
	ClusterID        string `bson:"cluster_id"             json:"cluster_id"             yaml:"cluster_id"`
	ClusterName      string `bson:"cluster_name"           json:"cluster_name"           yaml:"cluster_name"`
	Namespace        string `bson:"namespace"              json:"namespace"              yaml:"namespace"`
	WorkloadType     string `bson:"workload_type"          json:"workload_type"          yaml:"workload_type"`
	WorkloadName     string `bson:"workload_name"          json:"workload_name"          yaml:"workload_name"`
	ContainerName    string `bson:"container_name"         json:"container_name"         yaml:"container_name"`
	FirstJob         bool   `bson:"first_job"              json:"first_job"              yaml:"first_job"`
	Image            string `bson:"image"                  json:"image"                  yaml:"image"`
	GrayWorkloadName string `bson:"gray_workload_name"     json:"gray_workload_name"     yaml:"gray_workload_name"`
	// unit is minute.
	DeployTimeout int64   `bson:"deploy_timeout"        json:"deploy_timeout"       yaml:"deploy_timeout"`
	GrayScale     int     `bson:"gray_scale"            json:"gray_scale"           yaml:"gray_scale"`
	TotalReplica  int     `bson:"total_replica"         json:"total_replica"        yaml:"total_replica"`
	GrayReplica   int     `bson:"gray_replica"          json:"gray_replica"         yaml:"gray_replica"`
	Events        *Events `bson:"events"                json:"events"               yaml:"events"`
}

type JobIstioReleaseSpec struct {
	FirstJob          bool            `bson:"first_job"          json:"first_job"          yaml:"first_job"`
	Timeout           int64           `bson:"timeout"            json:"timeout"            yaml:"timeout"`
	ClusterID         string          `bson:"cluster_id"         json:"cluster_id"         yaml:"cluster_id"`
	ClusterName       string          `bson:"cluster_name"       json:"cluster_name"       yaml:"cluster_name"`
	Namespace         string          `bson:"namespace"          json:"namespace"          yaml:"namespace"`
	Weight            int64           `bson:"weight"             json:"weight"             yaml:"weight"`
	ReplicaPercentage int64           `bson:"replica_percentage" json:"replica_percentage" yaml:"replica_percentage"`
	Replicas          int64           `bson:"replicas"           json:"replicas"           yaml:"replicas"`
	Targets           *IstioJobTarget `bson:"targets"            json:"targets"            yaml:"targets"`
	Event             []*Event        `bson:"event"              json:"event"              yaml:"event"`
}

type JobIstioRollbackSpec struct {
	Namespace   string          `json:"namespace"    bson:"namespace"    yaml:"namespace"`
	ClusterID   string          `json:"cluster_id"   bson:"cluster_id"   yaml:"cluster_id"`
	ClusterName string          `json:"cluster_name" bson:"cluster_name" yaml:"cluster_name"`
	Image       string          `json:"image"        bson:"image"        yaml:"image"`
	Replicas    int             `json:"replicas"     bson:"replicas"     yaml:"replicas"`
	Targets     *IstioJobTarget `json:"targets"      bson:"targets"      yaml:"targets"`
	Timeout     int64           `json:"timeout"      bson:"timeout"      yaml:"timeout"`
}

type MeegoTransitionSpec struct {
	Link                string                      `bson:"link"                     json:"link"                     yaml:"link"`
	Source              string                      `bson:"source"                   json:"source"                   yaml:"source"`
	ProjectKey          string                      `bson:"project_key"              json:"project_key"              yaml:"project_key"`
	ProjectName         string                      `bson:"project_name"             json:"project_name"             yaml:"project_name"`
	SimpleName          string                      `bson:"simple_name"              json:"simple_name"              yaml:"simple_name"`
	MeegoID             string                      `bson:"meego_id"                 json:"meego_id"                 yaml:"meego_id"`
	WorkItemType        string                      `bson:"work_item_type"           json:"work_item_type"           yaml:"work_item_type"`
	WorkItemTypeKey     string                      `bson:"work_item_type_key"       json:"work_item_type_key"       yaml:"work_item_type_key"`
	WorkItemTypeAPIName string                      `bson:"work_item_type_api_name"  json:"work_item_type_api_name" yaml:"work_item_type_api_name"`
	StatusWorkItems     []*MeegoWorkItemTransition  `bson:"work_items"               json:"work_items"               yaml:"work_items"`
	NodeWorkItems       []*MeegoWorkItemNodeOperate `bson:"node_work_items"          json:"node_work_items"          yaml:"node_work_items"`
}

type JobTaskGrayRollbackSpec struct {
	ClusterID        string `bson:"cluster_id"             json:"cluster_id"             yaml:"cluster_id"`
	ClusterName      string `bson:"cluster_name"           json:"cluster_name"           yaml:"cluster_name"`
	Namespace        string `bson:"namespace"              json:"namespace"              yaml:"namespace"`
	WorkloadType     string `bson:"workload_type"          json:"workload_type"          yaml:"workload_type"`
	WorkloadName     string `bson:"workload_name"          json:"workload_name"          yaml:"workload_name"`
	ContainerName    string `bson:"container_name"         json:"container_name"         yaml:"container_name"`
	Image            string `bson:"image"                  json:"image"                  yaml:"image"`
	GrayWorkloadName string `bson:"gray_workload_name"     json:"gray_workload_name"     yaml:"gray_workload_name"`
	// unit is minute.
	RollbackTimeout int64   `bson:"rollback_timeout"      json:"rollback_timeout"     yaml:"rollback_timeout"`
	TotalReplica    int     `bson:"total_replica"         json:"total_replica"        yaml:"total_replica"`
	Events          *Events `bson:"events"                json:"events"               yaml:"events"`
}

type JobTasK8sPatchSpec struct {
	ClusterID  string           `bson:"cluster_id"             json:"cluster_id"             yaml:"cluster_id"`
	Namespace  string           `bson:"namespace"              json:"namespace"              yaml:"namespace"`
	PatchItems []*PatchTaskItem `bson:"patch_items"            json:"patch_items"            yaml:"patch_items"`
}

type IssueID struct {
	Key           string `bson:"key" json:"key" yaml:"key"`
	Name          string `bson:"name" json:"name" yaml:"name"`
	CurrentStatus string `bson:"current_status,omitempty" json:"current_status,omitempty" yaml:"current_status,omitempty"`
	TargetStatus  string `bson:"target_status,omitempty" json:"target_status,omitempty" yaml:"target_status,omitempty"`
	Status        string `bson:"status,omitempty" json:"status,omitempty" yaml:"status,omitempty"`
	Link          string `bson:"link,omitempty" json:"link,omitempty" yaml:"link,omitempty"`
}

type JobTaskJiraSpec struct {
	ProjectID     string              `bson:"project_id"  json:"project_id"  yaml:"project_id"`
	JiraID        string              `bson:"jira_id"  json:"jira_id"  yaml:"jira_id"`
	IssueType     string              `bson:"issue_type"  json:"issue_type"  yaml:"issue_type"`
	Issues        []*IssueID          `bson:"issues" json:"issues" yaml:"issues"`
	TargetStatus  string              `bson:"target_status" json:"target_status" yaml:"target_status"`
	FieldMappings []*JiraFieldMapping `bson:"field_mappings" json:"field_mappings" yaml:"field_mappings"`
}

type JobTaskCommonRevertSpec struct {
	Detail string `bson:"detail"           json:"detail"           yaml:"detail"`
}
type JobTaskNacosSpec struct {
	JobTaskCommonRevertSpec `bson:",inline"          json:",inline"          yaml:",inline"`
	NacosID                 string       `bson:"nacos_id"         json:"nacos_id"         yaml:"nacos_id"`
	NamespaceID             string       `bson:"namespace_id"     json:"namespace_id"     yaml:"namespace_id"`
	NamespaceName           string       `bson:"namespace_name"   json:"namespace_name"   yaml:"namespace_name"`
	NacosAddr               string       `bson:"nacos_addr"       json:"nacos_addr"       yaml:"nacos_addr"`
	Type                    string       `bson:"type"             json:"type"             yaml:"type"`
	AuthConfig              interface{}  `bson:"auth_config"      json:"auth_config"      yaml:"auth_config"`
	NacosDatas              []*NacosData `bson:"nacos_datas"      json:"nacos_datas"      yaml:"nacos_datas"`
}

type JobTaskApisixSpec struct {
	ApisixID string `bson:"apisix_id" json:"apisix_id" yaml:"apisix_id"`

	Tasks []*ApisixItemUpdateSpec `bson:"tasks" json:"tasks" yaml:"tasks"`
}

type JobTaskApisixRevertSpec struct {
	JobTaskCommonRevertSpec `bson:",inline"          json:",inline"          yaml:",inline"`

	ApisixID string                  `bson:"apisix_id" json:"apisix_id" yaml:"apisix_id"`
	Tasks    []*ApisixItemUpdateSpec `bson:"tasks" json:"tasks" yaml:"tasks"`
}

type ApisixItemUpdateSpec struct {
	Action       config.ApisixActionType `bson:"action"        json:"action"        yaml:"action"`
	Type         config.ApisixItemType   `bson:"type"          json:"type"          yaml:"type"`
	UserSpec     interface{}             `bson:"user_spec"     json:"user_spec"     yaml:"user_spec"`
	OriginalSpec interface{}             `bson:"original_spec" json:"original_spec" yaml:"original_spec"`
	ItemID       string                  `bson:"item_id"       json:"item_id"       yaml:"item_id"`
	Status       string                  `bson:"status"        json:"status"        yaml:"status"`
	Error        string                  `bson:"error"         json:"error"         yaml:"error"`
}

func (s *ApisixItemUpdateSpec) GetConfigName() (string, error) {
	if s == nil {
		return "", errors.New("ApisixItemUpdateSpec is nil")
	}
	return getApisixConfigName(s.UserSpec)
}

type NacosData struct {
	types.NacosConfig `bson:",inline" json:",inline" yaml:",inline"`
	Error             string `bson:"error"      json:"error"      yaml:"error"`
}

type JobTaskPingCodeSpec struct {
	JobTaskCommonRevertSpec `bson:",inline"          json:",inline"          yaml:",inline"`
	PingCodeAddress         string              `bson:"pingcode_address"        json:"pingcode_address"        yaml:"pingcode_address"`
	PingCodeClientID        string              `bson:"pingcode_client_id"      json:"pingcode_client_id"      yaml:"pingcode_client_id"`
	PingCodeClientSecret    string              `bson:"pingcode_client_secret"  json:"pingcode_client_secret"  yaml:"pingcode_client_secret"`
	ProjectID               string              `bson:"project_id"              json:"project_id"              yaml:"project_id"`
	ProjectName             string              `bson:"project_name"            json:"project_name"            yaml:"project_name"`
	BoardID                 string              `bson:"board_id"                json:"board_id"                yaml:"board_id"`
	SprintID                string              `bson:"sprint_id"               json:"sprint_id"               yaml:"sprint_id"`
	WorkItemTypeID          string              `bson:"workitem_type_id"        json:"workitem_type_id"        yaml:"workitem_type_id"`
	WorkItemStateIDs        []string            `bson:"workitem_state_ids"      json:"workitem_state_ids"      yaml:"workitem_state_ids"`
	WorkItems               []*PingCodeWorkItem `bson:"workitems"               json:"workitems"               yaml:"workitems"`
}

type PingCodeWorkItem struct {
	pingcode.WorkItem `bson:",inline"          json:",inline"          yaml:",inline"`
	Error             string `bson:"error"      json:"error"      yaml:"error"`
	Status            string `bson:"status"     json:"status"     yaml:"status"`
}

type JobTaskTapdSpec struct {
	JobTaskCommonRevertSpec `bson:",inline"          json:",inline"          yaml:",inline"`
	TapdAddress             string                     `bson:"tapd_address"            json:"tapd_address"            yaml:"tapd_address"`
	TapdClientID            string                     `bson:"tapd_client_id"          json:"tapd_client_id"          yaml:"tapd_client_id"`
	TapdClientSecret        string                     `bson:"tapd_client_secret"      json:"tapd_client_secret"      yaml:"tapd_client_secret"`
	TapdCompanyID           string                     `bson:"tapd_company_id"         json:"tapd_company_id"         yaml:"tapd_company_id"`
	ProjectID               string                     `bson:"project_id"              json:"project_id"              yaml:"project_id"`
	ProjectName             string                     `bson:"project_name"            json:"project_name"            yaml:"project_name"`
	Status                  config.TapdIterationStatus `bson:"status"                  json:"status"                  yaml:"status"`
	Iterations              []*TapdIteration           `bson:"iterations"              json:"iterations"              yaml:"iterations"`
}

type TapdIteration struct {
	IterationID   string `bson:"iteration_id"            json:"iteration_id"            yaml:"iteration_id"`
	IterationName string `bson:"iteration_name"          json:"iteration_name"          yaml:"iteration_name"`
	StartDate     string `bson:"start_date"              json:"start_date"              yaml:"start_date"`
	EndDate       string `bson:"end_date"                json:"end_date"                yaml:"end_date"`
	Error         string `bson:"error"                   json:"error"                   yaml:"error"`
}

type JobTaskSQLSpec struct {
	JobTaskCommonRevertSpec `bson:",inline"          json:",inline"          yaml:",inline"`
	ID                      string                `bson:"id" json:"id" yaml:"id"`
	Type                    config.DBInstanceType `bson:"type" json:"type" yaml:"type"`
	SQL                     string                `bson:"sql" json:"sql" yaml:"sql"`
	Results                 []*SQLExecResult      `bson:"results" json:"results" yaml:"results"`
}

type SQLExecResult struct {
	SQL          string                `bson:"sql" json:"sql" yaml:"sql"`
	ElapsedTime  int64                 `bson:"elapsed_time" json:"elapsed_time" yaml:"elapsed_time"`
	RowsAffected int64                 `bson:"rows_affected" json:"rows_affected" yaml:"rows_affected"`
	Status       setting.SQLExecStatus `bson:"status" json:"status" yaml:"status"`
}

type JobTaskDMSSpec struct {
	ID          string          `bson:"id" json:"id" yaml:"id"`
	ExecuteMode string          `bson:"execute_mode" json:"execute_mode" yaml:"execute_mode"`
	Orders      []*DMSTaskOrder `bson:"orders" json:"orders" yaml:"orders"`
}

type DMSTaskOrder struct {
	DMSOrder  `bson:",inline"          json:",inline"          yaml:",inline"`
	JobStatus string `bson:"job_status" json:"job_status" yaml:"job_status"`
	Error     string `bson:"error" json:"error" yaml:"error"`
}

type JobTaskApolloSpec struct {
	JobTaskCommonRevertSpec `bson:",inline"          json:",inline"          yaml:",inline"`
	ApolloID                string                    `bson:"apolloID" json:"apolloID" yaml:"apolloID"`
	NamespaceList           []*JobTaskApolloNamespace `bson:"namespaceList" json:"namespaceList" yaml:"namespaceList"`
}

type JobTaskApolloNamespace struct {
	ApolloNamespace     `bson:",inline" json:",inline" yaml:",inline"`
	AppCreated          bool   `bson:"appCreated"          json:"appCreated,omitempty"          yaml:"appCreated,omitempty"`
	AppNamespaceCreated bool   `bson:"appNamespaceCreated" json:"appNamespaceCreated,omitempty" yaml:"appNamespaceCreated,omitempty"`
	Status              string `bson:"status"              json:"status"                        yaml:"status"`
	Error               string `bson:"error"               json:"error"                         yaml:"error"`
}

type ApolloKV struct {
	Key string `bson:"key" json:"key" yaml:"key"`
	Val string `bson:"val" json:"val" yaml:"val"`
}

type JobTaskJenkinsSpec struct {
	ID   string                `bson:"id" json:"id" yaml:"id"`
	Host string                `bson:"host" json:"host" yaml:"host"`
	Job  JobTaskJenkinsJobInfo `bson:"job" json:"job" yaml:"job"`
}

type JobTaskJenkinsJobInfo struct {
	JobName    string                 `bson:"job_name" json:"job_name" yaml:"job_name"`
	JobID      int                    `bson:"job_id" json:"job_id" yaml:"job_id"`
	JobOutput  string                 `bson:"job_output" json:"job_output" yaml:"job_output"`
	Parameters []*JenkinsJobParameter `bson:"parameters" json:"parameters" yaml:"parameters"`
}

type JobTaskBlueKingSpec struct {
	// Input Parameters
	ToolID          string                     `bson:"tool_id"             json:"tool_id"             yaml:"tool_id"`
	BusinessID      int64                      `bson:"business_id"         json:"business_id"         yaml:"business_id"`
	ExecutionPlanID int64                      `bson:"execution_plan_id"   json:"execution_plan_id"   yaml:"execution_plan_id"`
	Parameters      []*blueking.GlobalVariable `bson:"parameters"          json:"parameters"          yaml:"parameters"`

	// task data
	ToolName     string `bson:"tool_name"           json:"tool_name"           yaml:"tool_name"`
	BKJobStatus  int64  `bson:"bk_job_status"       json:"bk_job_status"       yaml:"bk_job_status"`
	Host         string `bson:"host"                json:"host"                yaml:"host"`
	InstanceID   int64  `bson:"instance_id"         json:"instance_id"         yaml:"instance_id"`
	InstanceName string `bson:"instance_name"       json:"instance_name"       yaml:"instance_name"`
}

type JobTaskApprovalSpec struct {
	Timeout          int64               `bson:"timeout"                     yaml:"timeout"                       json:"timeout"`
	Type             config.ApprovalType `bson:"type"                        yaml:"type"                          json:"type"`
	Description      string              `bson:"description"                 yaml:"description"                   json:"description"`
	NativeApproval   *NativeApproval     `bson:"native_approval"             yaml:"native_approval,omitempty"     json:"native_approval,omitempty"`
	LarkApproval     *LarkApproval       `bson:"lark_approval"               yaml:"lark_approval,omitempty"       json:"lark_approval,omitempty"`
	DingTalkApproval *DingTalkApproval   `bson:"dingtalk_approval"           yaml:"dingtalk_approval,omitempty"   json:"dingtalk_approval,omitempty"`
	WorkWXApproval   *WorkWXApproval     `bson:"workwx_approval"             yaml:"workwx_approval,omitempty"     json:"workwx_approval,omitempty"`
	ApprovalMessage  string              `bson:"approval_message"            yaml:"approval_message,omitempty"    json:"approval_message,omitempty"`
	ApprovalTitle    string              `bson:"approval_title"              yaml:"approval_title,omitempty"      json:"approval_title,omitempty"`
}

type JobTaskAIReleaseSpecialistSpec struct {
	Timeout              int64                        `bson:"timeout" json:"timeout" yaml:"timeout"`
	PromptTemplate       string                       `bson:"prompt_template" json:"prompt_template" yaml:"prompt_template"`
	RulePlan             *AIReleaseSpecialistRulePlan `bson:"rule_plan,omitempty" json:"rule_plan,omitempty" yaml:"rule_plan,omitempty"`
	RequireManualConfirm bool                         `bson:"require_manual_confirm" json:"require_manual_confirm" yaml:"require_manual_confirm"`
	ConfirmUsers         []*User                      `bson:"confirm_users" json:"confirm_users" yaml:"confirm_users"`
	NotificationSent     bool                         `bson:"notification_sent,omitempty" json:"notification_sent,omitempty" yaml:"notification_sent,omitempty"`
	SystemPrompt         string                       `bson:"system_prompt,omitempty" json:"system_prompt,omitempty" yaml:"system_prompt,omitempty"`
	NativeApproval       *NativeApproval              `bson:"native_approval,omitempty" json:"native_approval,omitempty" yaml:"native_approval,omitempty"`
	Input                *AIReleaseSpecialistInput    `bson:"input,omitempty" json:"input,omitempty" yaml:"input,omitempty"`
	Result               *AIReleaseSpecialistResult   `bson:"result,omitempty" json:"result,omitempty" yaml:"result,omitempty"`
	ChangeSummaryText    string                       `bson:"change_summary_text,omitempty" json:"change_summary_text,omitempty" yaml:"change_summary_text,omitempty"`
}

type AIReleaseSpecialistInput struct {
	ReleaseTargets       *AIReleaseTargetsSummary  `bson:"release_targets,omitempty" json:"release_targets,omitempty" yaml:"release_targets,omitempty"`
	ChangeSummary        *AIChangeSummary          `bson:"change_summary,omitempty" json:"change_summary,omitempty" yaml:"change_summary,omitempty"`
	BuildSummary         *AIJobSummary             `bson:"build_summary,omitempty" json:"build_summary,omitempty" yaml:"build_summary,omitempty"`
	ScanSummary          *AIJobSummary             `bson:"scan_summary,omitempty" json:"scan_summary,omitempty" yaml:"scan_summary,omitempty"`
	TestSummary          *AIJobSummary             `bson:"test_summary,omitempty" json:"test_summary,omitempty" yaml:"test_summary,omitempty"`
	ApprovalSummary      *AIJobSummary             `bson:"approval_summary,omitempty" json:"approval_summary,omitempty" yaml:"approval_summary,omitempty"`
	OtherTaskSummary     *AIJobSummary             `bson:"other_task_summary,omitempty" json:"other_task_summary,omitempty" yaml:"other_task_summary,omitempty"`
	ObservabilitySummary *AIObservabilitySummary   `bson:"observability_summary,omitempty" json:"observability_summary,omitempty" yaml:"observability_summary,omitempty"`
	RuntimeServices      *AIRuntimeServicesSummary `bson:"runtime_services,omitempty" json:"runtime_services,omitempty" yaml:"runtime_services,omitempty"`
}

type AIReleaseContextSource struct {
	JobName string `bson:"job_name,omitempty" json:"job_name,omitempty" yaml:"job_name,omitempty"`
	JobType string `bson:"job_type,omitempty" json:"job_type,omitempty" yaml:"job_type,omitempty"`
}

type AIReleaseSummaryItem struct {
	JobName        string                   `bson:"job_name,omitempty" json:"job_name,omitempty" yaml:"job_name,omitempty"`
	JobType        string                   `bson:"job_type,omitempty" json:"job_type,omitempty" yaml:"job_type,omitempty"`
	Status         string                   `bson:"status,omitempty" json:"status,omitempty" yaml:"status,omitempty"`
	Summary        string                   `bson:"summary,omitempty" json:"summary,omitempty" yaml:"summary,omitempty"`
	Details        []string                 `bson:"details,omitempty" json:"details,omitempty" yaml:"details,omitempty"`
	ScanMetrics    *AIScanMetrics           `bson:"scan_metrics,omitempty" json:"scan_metrics,omitempty" yaml:"scan_metrics,omitempty"`
	TestStatistics *AITestStatistics        `bson:"test_statistics,omitempty" json:"test_statistics,omitempty" yaml:"test_statistics,omitempty"`
	ConfigChanges  []*AIConfigChangeSummary `bson:"config_changes,omitempty" json:"config_changes,omitempty" yaml:"config_changes,omitempty"`
	SQLExecution   *AISQLExecutionSummary   `bson:"sql_execution,omitempty" json:"sql_execution,omitempty" yaml:"sql_execution,omitempty"`
}

type AIConfigChangeSummary struct {
	Action                 string   `bson:"action,omitempty" json:"action,omitempty" yaml:"action,omitempty"`
	NamespaceName          string   `bson:"namespace_name,omitempty" json:"namespace_name,omitempty" yaml:"namespace_name,omitempty"`
	DataID                 string   `bson:"data_id,omitempty" json:"data_id,omitempty" yaml:"data_id,omitempty"`
	Group                  string   `bson:"group,omitempty" json:"group,omitempty" yaml:"group,omitempty"`
	Format                 string   `bson:"format,omitempty" json:"format,omitempty" yaml:"format,omitempty"`
	ContentChanged         bool     `bson:"content_changed" json:"content_changed" yaml:"content_changed"`
	ChangedFieldsAvailable bool     `bson:"changed_fields_available" json:"changed_fields_available" yaml:"changed_fields_available"`
	ChangedFieldCount      int      `bson:"changed_field_count,omitempty" json:"changed_field_count,omitempty" yaml:"changed_field_count,omitempty"`
	ChangedFieldsHash      string   `bson:"changed_fields_hash,omitempty" json:"changed_fields_hash,omitempty" yaml:"changed_fields_hash,omitempty"`
	AddedFields            []string `bson:"added_fields,omitempty" json:"added_fields,omitempty" yaml:"added_fields,omitempty"`
	UpdatedFields          []string `bson:"updated_fields,omitempty" json:"updated_fields,omitempty" yaml:"updated_fields,omitempty"`
	RemovedFields          []string `bson:"removed_fields,omitempty" json:"removed_fields,omitempty" yaml:"removed_fields,omitempty"`
	FieldsTruncated        bool     `bson:"fields_truncated,omitempty" json:"fields_truncated,omitempty" yaml:"fields_truncated,omitempty"`
}

type AISQLExecutionSummary struct {
	StatementCount           int   `bson:"statement_count,omitempty" json:"statement_count,omitempty" yaml:"statement_count,omitempty"`
	SuccessfulStatementCount int   `bson:"successful_statement_count,omitempty" json:"successful_statement_count,omitempty" yaml:"successful_statement_count,omitempty"`
	FailedStatementCount     int   `bson:"failed_statement_count,omitempty" json:"failed_statement_count,omitempty" yaml:"failed_statement_count,omitempty"`
	PendingStatementCount    int   `bson:"pending_statement_count,omitempty" json:"pending_statement_count,omitempty" yaml:"pending_statement_count,omitempty"`
	RowsAffected             int64 `bson:"rows_affected,omitempty" json:"rows_affected,omitempty" yaml:"rows_affected,omitempty"`
}

type AIJobSummary struct {
	JobStatuses []string                `bson:"job_statuses,omitempty" json:"job_statuses,omitempty" yaml:"job_statuses,omitempty"`
	Summaries   []string                `bson:"summaries,omitempty" json:"summaries,omitempty" yaml:"summaries,omitempty"`
	Items       []*AIReleaseSummaryItem `bson:"items,omitempty" json:"items,omitempty" yaml:"items,omitempty"`
}

type AIScanMetrics struct {
	QualityGateStatus string `bson:"quality_gate_status,omitempty" json:"quality_gate_status,omitempty" yaml:"quality_gate_status,omitempty"`
	Ncloc             string `bson:"ncloc,omitempty" json:"ncloc,omitempty" yaml:"ncloc,omitempty"`
	Bugs              string `bson:"bugs,omitempty" json:"bugs,omitempty" yaml:"bugs,omitempty"`
	Vulnerabilities   string `bson:"vulnerabilities,omitempty" json:"vulnerabilities,omitempty" yaml:"vulnerabilities,omitempty"`
	CodeSmells        string `bson:"code_smells,omitempty" json:"code_smells,omitempty" yaml:"code_smells,omitempty"`
	Coverage          string `bson:"coverage,omitempty" json:"coverage,omitempty" yaml:"coverage,omitempty"`
	CheckQualityGate  bool   `bson:"check_quality_gate" json:"check_quality_gate" yaml:"check_quality_gate"`
}

type AITestStatistics struct {
	TestCaseNum    int                    `bson:"test_case_num,omitempty" json:"test_case_num,omitempty" yaml:"test_case_num,omitempty"`
	SuccessCaseNum int                    `bson:"success_case_num,omitempty" json:"success_case_num,omitempty" yaml:"success_case_num,omitempty"`
	SkipCaseNum    int                    `bson:"skip_case_num,omitempty" json:"skip_case_num,omitempty" yaml:"skip_case_num,omitempty"`
	FailedCaseNum  int                    `bson:"failed_case_num,omitempty" json:"failed_case_num,omitempty" yaml:"failed_case_num,omitempty"`
	ErrorCaseNum   int                    `bson:"error_case_num,omitempty" json:"error_case_num,omitempty" yaml:"error_case_num,omitempty"`
	PassRate       float64                `bson:"pass_rate,omitempty" json:"pass_rate,omitempty" yaml:"pass_rate,omitempty"`
	Reports        []*AITestReportSummary `bson:"reports,omitempty" json:"reports,omitempty" yaml:"reports,omitempty"`
}

type AITestReportSummary struct {
	JobTaskName    string  `bson:"job_task_name,omitempty" json:"job_task_name,omitempty" yaml:"job_task_name,omitempty"`
	TestName       string  `bson:"test_name,omitempty" json:"test_name,omitempty" yaml:"test_name,omitempty"`
	ZadigTestName  string  `bson:"zadig_test_name,omitempty" json:"zadig_test_name,omitempty" yaml:"zadig_test_name,omitempty"`
	ServiceName    string  `bson:"service_name,omitempty" json:"service_name,omitempty" yaml:"service_name,omitempty"`
	ServiceModule  string  `bson:"service_module,omitempty" json:"service_module,omitempty" yaml:"service_module,omitempty"`
	TestCaseNum    int     `bson:"test_case_num,omitempty" json:"test_case_num,omitempty" yaml:"test_case_num,omitempty"`
	SuccessCaseNum int     `bson:"success_case_num,omitempty" json:"success_case_num,omitempty" yaml:"success_case_num,omitempty"`
	SkipCaseNum    int     `bson:"skip_case_num,omitempty" json:"skip_case_num,omitempty" yaml:"skip_case_num,omitempty"`
	FailedCaseNum  int     `bson:"failed_case_num,omitempty" json:"failed_case_num,omitempty" yaml:"failed_case_num,omitempty"`
	ErrorCaseNum   int     `bson:"error_case_num,omitempty" json:"error_case_num,omitempty" yaml:"error_case_num,omitempty"`
	TestTime       float64 `bson:"test_time,omitempty" json:"test_time,omitempty" yaml:"test_time,omitempty"`
	PassRate       float64 `bson:"pass_rate,omitempty" json:"pass_rate,omitempty" yaml:"pass_rate,omitempty"`
}

type AIReleaseTargetItem struct {
	JobName       string   `bson:"job_name,omitempty" json:"job_name,omitempty" yaml:"job_name,omitempty"`
	JobType       string   `bson:"job_type,omitempty" json:"job_type,omitempty" yaml:"job_type,omitempty"`
	Status        string   `bson:"status,omitempty" json:"status,omitempty" yaml:"status,omitempty"`
	EnvName       string   `bson:"env_name,omitempty" json:"env_name,omitempty" yaml:"env_name,omitempty"`
	EnvAlias      string   `bson:"env_alias,omitempty" json:"env_alias,omitempty" yaml:"env_alias,omitempty"`
	Production    bool     `bson:"production,omitempty" json:"production,omitempty" yaml:"production,omitempty"`
	ServiceNames  []string `bson:"service_names,omitempty" json:"service_names,omitempty" yaml:"service_names,omitempty"`
	ImageVersions []string `bson:"image_versions,omitempty" json:"image_versions,omitempty" yaml:"image_versions,omitempty"`
	TargetCount   int      `bson:"target_count,omitempty" json:"target_count,omitempty" yaml:"target_count,omitempty"`
}

type AIReleaseTargetsSummary struct {
	EnvName       string                 `bson:"env_name,omitempty" json:"env_name,omitempty" yaml:"env_name,omitempty"`
	EnvAlias      string                 `bson:"env_alias,omitempty" json:"env_alias,omitempty" yaml:"env_alias,omitempty"`
	Production    bool                   `bson:"production,omitempty" json:"production,omitempty" yaml:"production,omitempty"`
	ServiceNames  []string               `bson:"service_names,omitempty" json:"service_names,omitempty" yaml:"service_names,omitempty"`
	ImageVersions []string               `bson:"image_versions,omitempty" json:"image_versions,omitempty" yaml:"image_versions,omitempty"`
	TargetCount   int                    `bson:"target_count,omitempty" json:"target_count,omitempty" yaml:"target_count,omitempty"`
	Items         []*AIReleaseTargetItem `bson:"items,omitempty" json:"items,omitempty" yaml:"items,omitempty"`
}

type AIChangeSummary struct {
	Remark         string                    `bson:"remark,omitempty" json:"remark,omitempty" yaml:"remark,omitempty"`
	Branches       []string                  `bson:"branches,omitempty" json:"branches,omitempty" yaml:"branches,omitempty"`
	Tags           []string                  `bson:"tags,omitempty" json:"tags,omitempty" yaml:"tags,omitempty"`
	CommitMessages []string                  `bson:"commit_messages,omitempty" json:"commit_messages,omitempty" yaml:"commit_messages,omitempty"`
	Services       []string                  `bson:"services,omitempty" json:"services,omitempty" yaml:"services,omitempty"`
	Sources        []*AIReleaseContextSource `bson:"sources,omitempty" json:"sources,omitempty" yaml:"sources,omitempty"`
}

type AIObservabilitySummary struct {
	JobStatuses []string               `bson:"job_statuses,omitempty" json:"job_statuses,omitempty" yaml:"job_statuses,omitempty"`
	Summaries   []string               `bson:"summaries,omitempty" json:"summaries,omitempty" yaml:"summaries,omitempty"`
	Items       []*AIObservabilityItem `bson:"items,omitempty" json:"items,omitempty" yaml:"items,omitempty"`
}

type AIObservabilityItem struct {
	JobName   string                  `bson:"job_name,omitempty" json:"job_name,omitempty" yaml:"job_name,omitempty"`
	JobType   string                  `bson:"job_type,omitempty" json:"job_type,omitempty" yaml:"job_type,omitempty"`
	Status    string                  `bson:"status,omitempty" json:"status,omitempty" yaml:"status,omitempty"`
	Provider  string                  `bson:"provider,omitempty" json:"provider,omitempty" yaml:"provider,omitempty"`
	Name      string                  `bson:"name,omitempty" json:"name,omitempty" yaml:"name,omitempty"`
	CheckMode string                  `bson:"check_mode,omitempty" json:"check_mode,omitempty" yaml:"check_mode,omitempty"`
	CheckTime int64                   `bson:"check_time,omitempty" json:"check_time,omitempty" yaml:"check_time,omitempty"`
	Events    []*AIObservabilityEvent `bson:"events,omitempty" json:"events,omitempty" yaml:"events,omitempty"`
}

type AIObservabilityEvent struct {
	ID     string `bson:"id,omitempty" json:"id,omitempty" yaml:"id,omitempty"`
	Name   string `bson:"name,omitempty" json:"name,omitempty" yaml:"name,omitempty"`
	Level  string `bson:"level,omitempty" json:"level,omitempty" yaml:"level,omitempty"`
	Status string `bson:"status,omitempty" json:"status,omitempty" yaml:"status,omitempty"`
	URL    string `bson:"url,omitempty" json:"url,omitempty" yaml:"url,omitempty"`
}

type AIRuntimeServicesSummary struct {
	Items       []*AIRuntimeServiceItem `bson:"items,omitempty" json:"items,omitempty" yaml:"items,omitempty"`
	QueryErrors []string                `bson:"query_errors,omitempty" json:"query_errors,omitempty" yaml:"query_errors,omitempty"`
}

type AIRuntimeServiceItem struct {
	EnvName      string                 `bson:"env_name,omitempty" json:"env_name,omitempty" yaml:"env_name,omitempty"`
	EnvAlias     string                 `bson:"env_alias,omitempty" json:"env_alias,omitempty" yaml:"env_alias,omitempty"`
	Production   bool                   `bson:"production,omitempty" json:"production,omitempty" yaml:"production,omitempty"`
	ServiceName  string                 `bson:"service_name,omitempty" json:"service_name,omitempty" yaml:"service_name,omitempty"`
	ServiceType  string                 `bson:"service_type,omitempty" json:"service_type,omitempty" yaml:"service_type,omitempty"`
	Revision     int64                  `bson:"revision,omitempty" json:"revision,omitempty" yaml:"revision,omitempty"`
	PodStatus    string                 `bson:"pod_status,omitempty" json:"pod_status,omitempty" yaml:"pod_status,omitempty"`
	Ready        string                 `bson:"ready,omitempty" json:"ready,omitempty" yaml:"ready,omitempty"`
	PodCount     int                    `bson:"pod_count,omitempty" json:"pod_count,omitempty" yaml:"pod_count,omitempty"`
	ReadyPods    int                    `bson:"ready_pods,omitempty" json:"ready_pods,omitempty" yaml:"ready_pods,omitempty"`
	HostCount    int                    `bson:"host_count,omitempty" json:"host_count,omitempty" yaml:"host_count,omitempty"`
	HealthyHosts int                    `bson:"healthy_hosts,omitempty" json:"healthy_hosts,omitempty" yaml:"healthy_hosts,omitempty"`
	HostStatuses []*AIRuntimeHostStatus `bson:"host_statuses,omitempty" json:"host_statuses,omitempty" yaml:"host_statuses,omitempty"`
	Error        string                 `bson:"error,omitempty" json:"error,omitempty" yaml:"error,omitempty"`
	UpdateTime   int64                  `bson:"update_time,omitempty" json:"update_time,omitempty" yaml:"update_time,omitempty"`
	Images       []string               `bson:"images,omitempty" json:"images,omitempty" yaml:"images,omitempty"`
	Workloads    []*AIRuntimeWorkload   `bson:"workloads,omitempty" json:"workloads,omitempty" yaml:"workloads,omitempty"`
	Resources    []*AIRuntimeResource   `bson:"resources,omitempty" json:"resources,omitempty" yaml:"resources,omitempty"`
}

type AIRuntimeHostStatus struct {
	Address string `bson:"address,omitempty" json:"address,omitempty" yaml:"address,omitempty"`
	Status  string `bson:"status,omitempty" json:"status,omitempty" yaml:"status,omitempty"`
}

type AIRuntimeWorkload struct {
	WorkloadType string `bson:"workload_type,omitempty" json:"workload_type,omitempty" yaml:"workload_type,omitempty"`
	WorkloadName string `bson:"workload_name,omitempty" json:"workload_name,omitempty" yaml:"workload_name,omitempty"`
	Replicas     int32  `bson:"replicas,omitempty" json:"replicas,omitempty" yaml:"replicas,omitempty"`
}

type AIRuntimeResource struct {
	Kind string `bson:"kind,omitempty" json:"kind,omitempty" yaml:"kind,omitempty"`
	Name string `bson:"name,omitempty" json:"name,omitempty" yaml:"name,omitempty"`
}

type AIReleaseSpecialistResult struct {
	Conclusion string                          `bson:"conclusion" json:"conclusion" yaml:"conclusion"`
	Summary    string                          `bson:"summary" json:"summary" yaml:"summary"`
	Checks     []*AIReleaseSpecialistCheckItem `bson:"checks" json:"checks" yaml:"checks"`
	Markdown   string                          `bson:"markdown,omitempty" json:"markdown,omitempty" yaml:"markdown,omitempty"`
	RawText    string                          `bson:"raw_text" json:"raw_text" yaml:"raw_text"`
}

type AIReleaseSpecialistCheckItem struct {
	Name       string `bson:"name" json:"name" yaml:"name"`
	Result     string `bson:"result" json:"result" yaml:"result"`
	Evidence   string `bson:"evidence" json:"evidence" yaml:"evidence"`
	Suggestion string `bson:"suggestion" json:"suggestion" yaml:"suggestion"`
}

type JobTaskAISpec struct {
	TargetType string `bson:"target_type" json:"target_type"`
	TargetID   string `bson:"target_id" json:"target_id"`
	// TargetName is a snapshot of the agent/model name taken when the task is
	// created, so the task detail still shows it after the integration is renamed
	// or deleted.
	TargetName           string          `bson:"target_name,omitempty" json:"target_name,omitempty"`
	Prompt               string          `bson:"prompt" json:"prompt"`
	Result               string          `bson:"result,omitempty" json:"result,omitempty"`
	RequireManualConfirm bool            `bson:"require_manual_confirm" json:"require_manual_confirm"`
	ConfirmUsers         []*User         `bson:"confirm_users" json:"confirm_users"`
	NativeApproval       *NativeApproval `bson:"native_approval,omitempty" json:"native_approval,omitempty"`
}

type JobTaskWorkflowTriggerSpec struct {
	TriggerType           config.WorkflowTriggerType `bson:"trigger_type" json:"trigger_type" yaml:"trigger_type"`
	IsEnableCheck         bool                       `bson:"is_enable_check" json:"is_enable_check" yaml:"is_enable_check"`
	WorkflowTriggerEvents []*WorkflowTriggerEvent    `bson:"workflow_trigger_events" json:"workflow_trigger_events" yaml:"workflow_trigger_events"`
}

type WorkflowTriggerEvent struct {
	ServiceName         string        `bson:"service_name" json:"service_name" yaml:"service_name"`
	ServiceModule       string        `bson:"service_module" json:"service_module" yaml:"service_module"`
	WorkflowName        string        `bson:"workflow_name" json:"workflow_name" yaml:"workflow_name"`
	WorkflowDisplayName string        `bson:"workflow_display_name" json:"workflow_display_name" yaml:"workflow_display_name"`
	TaskID              int64         `bson:"task_id" json:"task_id" yaml:"task_id"`
	Status              config.Status `bson:"status" json:"status" yaml:"status"`
	Params              []*Param      `bson:"params" json:"params" yaml:"params"`
	ProjectName         string        `bson:"project_name" json:"project_name" yaml:"project_name"`
}

type JobTaskOfflineServiceSpec struct {
	EnvType       config.EnvType                `bson:"env_type" json:"env_type" yaml:"env_type"`
	EnvName       string                        `bson:"env_name" json:"env_name" yaml:"env_name"`
	Namespace     string                        `bson:"namespace" json:"namespace" yaml:"namespace"`
	ServiceEvents []*JobTaskOfflineServiceEvent `bson:"service_events" json:"service_events" yaml:"service_events"`
}

type JobTaskOfflineServiceEvent struct {
	ServiceName string        `bson:"service_name" json:"service_name" yaml:"service_name"`
	Status      config.Status `bson:"status" json:"status" yaml:"status"`
	Error       string        `bson:"error" json:"error" yaml:"error"`
}

type JobTaskGrafanaSpec struct {
	ID   string `bson:"id" json:"id" yaml:"id"`
	Name string `bson:"name" json:"name" yaml:"name"`
	// CheckTime minute
	CheckTime int64           `bson:"check_time" json:"check_time" yaml:"check_time"`
	CheckMode string          `bson:"check_mode" json:"check_mode" yaml:"check_mode"`
	Alerts    []*GrafanaAlert `bson:"alerts" json:"alerts" yaml:"alerts"`
}

type JobTaskGuanceyunCheckSpec struct {
	ID   string `bson:"id" json:"id" yaml:"id"`
	Name string `bson:"name" json:"name" yaml:"name"`
	// CheckTime minute
	CheckTime int64               `bson:"check_time" json:"check_time" yaml:"check_time"`
	CheckMode string              `bson:"check_mode" json:"check_mode" yaml:"check_mode"`
	Monitors  []*GuanceyunMonitor `bson:"monitors" json:"monitors" yaml:"monitors"`
}

type JobTaskMseGrayReleaseSpec struct {
	Production         bool                  `bson:"production" json:"production" yaml:"production"`
	GrayTag            string                `bson:"gray_tag" json:"gray_tag" yaml:"gray_tag"`
	BaseEnv            string                `bson:"base_env" json:"base_env" yaml:"base_env"`
	GrayEnv            string                `bson:"gray_env" json:"gray_env" yaml:"gray_env"`
	SkipCheckRunStatus bool                  `bson:"skip_check_run_status" json:"skip_check_run_status" yaml:"skip_check_run_status"`
	GrayService        MseGrayReleaseService `bson:"gray_service" json:"gray_service" yaml:"gray_service"`
	Events             []*Event              `bson:"events" json:"events" yaml:"events"`
	Timeout            int                   `bson:"timeout" json:"timeout" yaml:"timeout"`
}

type JobTaskMseGrayOfflineSpec struct {
	Production      bool                     `bson:"production" json:"production" yaml:"production"`
	Env             string                   `bson:"env" json:"env" yaml:"env"`
	GrayTag         string                   `bson:"gray_tag" json:"gray_tag" yaml:"gray_tag"`
	Namespace       string                   `bson:"namespace" json:"namespace" yaml:"namespace"`
	OfflineServices []*MseGrayOfflineService `bson:"offline_services" json:"offline_services" yaml:"offline_services"`
	Events          []*Event                 `bson:"events" json:"events" yaml:"events"`
}

type MseGrayOfflineService struct {
	ServiceName string        `bson:"service_name" json:"service_name" yaml:"service_name"`
	Status      config.Status `bson:"status" json:"status" yaml:"status"`
	Error       string        `bson:"error" json:"error" yaml:"error"`
}

type PatchTaskItem struct {
	ResourceName    string   `bson:"resource_name"                json:"resource_name"               yaml:"resource_name"`
	ResourceKind    string   `bson:"resource_kind"                json:"resource_kind"               yaml:"resource_kind"`
	ResourceGroup   string   `bson:"resource_group"               json:"resource_group"              yaml:"resource_group"`
	ResourceVersion string   `bson:"resource_version"             json:"resource_version"            yaml:"resource_version"`
	PatchContent    string   `bson:"patch_content"                json:"patch_content"               yaml:"patch_content"`
	Params          []*Param `bson:"params"                       json:"params"                      yaml:"params"`
	// support strategic-merge/merge/json
	PatchStrategy string `bson:"patch_strategy"          json:"patch_strategy"         yaml:"patch_strategy"`
	Error         string `bson:"error"                   json:"error"                  yaml:"error"`
}

type LarkChat struct {
	ChatID   string `json:"chat_id"   bson:"chat_id"   yaml:"chat_id"`
	ChatName string `json:"chat_name" bson:"chat_name" yaml:"chat_name"`
}

type JobTaskNotificationSpec struct {
	WebHookType setting.NotifyWebHookType `bson:"webhook_type"                    yaml:"webhook_type"                     json:"webhook_type"`

	LarkHookNotificationConfig   *LarkHookNotificationConfig   `bson:"lark_hook_notification_config,omitempty"   yaml:"lark_hook_notification_config,omitempty"   json:"lark_hook_notification_config,omitempty"`
	LarkGroupNotificationConfig  *LarkGroupNotificationConfig  `bson:"lark_group_notification_config,omitempty"  yaml:"lark_group_notification_config,omitempty"  json:"lark_group_notification_config,omitempty"`
	LarkPersonNotificationConfig *LarkPersonNotificationConfig `bson:"lark_person_notification_config,omitempty" yaml:"lark_person_notification_config,omitempty" json:"lark_person_notification_config,omitempty"`
	WechatNotificationConfig     *WechatNotificationConfig     `bson:"wechat_notification_config,omitempty"      yaml:"wechat_notification_config,omitempty"      json:"wechat_notification_config,omitempty"`
	DingDingNotificationConfig   *DingDingNotificationConfig   `bson:"dingding_notification_config,omitempty"    yaml:"dingding_notification_config,omitempty"    json:"dingding_notification_config,omitempty"`
	MSTeamsNotificationConfig    *MSTeamsNotificationConfig    `bson:"msteams_notification_config,omitempty"     yaml:"msteams_notification_config,omitempty"     json:"msteams_notification_config,omitempty"`
	MailNotificationConfig       *MailNotificationConfig       `bson:"mail_notification_config,omitempty"        yaml:"mail_notification_config,omitempty"        json:"mail_notification_config,omitempty"`
	WebhookNotificationConfig    *WebhookNotificationConfig    `bson:"webhook_notification_config,omitempty"     yaml:"webhook_notification_config,omitempty"     json:"webhook_notification_config,omitempty"`

	Content string `bson:"content"                       yaml:"content"                       json:"content"`
	Title   string `bson:"title"                         yaml:"title"                         json:"title"`
}

type JobTaskSAEDeploySpec struct {
	// env info
	Env        string `bson:"env"             json:"env"             yaml:"env"`
	Production bool   `bson:"production"      json:"production"      yaml:"production"`

	// service info
	AppID         string `bson:"app_id"          json:"app_id"          yaml:"app_id"`
	AppName       string `bson:"app_name"        json:"app_name"        yaml:"app_name"`
	ServiceName   string `bson:"service_name"    json:"service_name"    yaml:"service_name"`
	ServiceModule string `bson:"service_module"  json:"service_module"  yaml:"service_module"`
	RegionID      string `bson:"region_id"       json:"region_id"       yaml:"region_id"`

	// deploy info
	Image                 string             `bson:"image"                    json:"image"                    yaml:"image"`
	UpdateStrategy        *SAEUpdateStrategy `bson:"update_strategy"          json:"update_strategy"          yaml:"update_strategy"`
	BatchWaitTime         int32              `bson:"batch_wait_time"          json:"batch_wait_time"          yaml:"batch_wait_time"`
	MinReadyInstances     int32              `bson:"min_ready_instances"      json:"min_ready_instances"      yaml:"min_ready_instances"`
	MinReadyInstanceRatio int32              `bson:"min_ready_instance_ratio" json:"min_ready_instance_ratio" yaml:"min_ready_instance_ratio"`
	Envs                  []*SAEKV           `bson:"envs"                     json:"envs"                     yaml:"envs"`
	ChangeOrderID         string             `bson:"change_order_id"          json:"change_order_id"          yaml:"change_order_id"`
}

type Event struct {
	EventType string `bson:"event_type"             json:"event_type"            yaml:"event_type"`
	Time      string `bson:"time"                   json:"time"                  yaml:"time"`
	Message   string `bson:"message"                json:"message"               yaml:"message"`
}

type Events []*Event

func (e *Events) Info(message string) {
	*e = append(*e, &Event{
		EventType: "info",
		Time:      time.Now().Format("2006-01-02 15:04:05"),
		Message:   message,
	})
}

func (e *Events) Error(message string) {
	*e = append(*e, &Event{
		EventType: "error",
		Time:      time.Now().Format("2006-01-02 15:04:05"),
		Message:   message,
	})
}

type StepTask struct {
	Name      string          `bson:"name"           json:"name"         yaml:"name"`
	JobName   string          `bson:"job_name"       json:"job_name"     yaml:"job_name"`
	JobKey    string          `bson:"job_key"        json:"job_key"      yaml:"job_key"`
	Error     string          `bson:"error"          json:"error"        yaml:"error"`
	StepType  config.StepType `bson:"type"           json:"type"         yaml:"type"`
	Onfailure bool            `bson:"on_failure"     json:"on_failure"   yaml:"on_failure"`
	// step input params,differ form steps
	Spec interface{} `bson:"spec"           json:"spec"   yaml:"spec"`
	// step output results,like testing results,differ form steps
	Result interface{} `bson:"result"         json:"result"  yaml:"result"`
}

type WorkflowTaskCtx struct {
	WorkflowName                 string
	WorkflowDisplayName          string
	ProjectName                  string
	ProjectDisplayName           string
	IsDebug                      bool
	TaskID                       int64
	Remark                       string
	RetryNum                     int
	DockerHost                   string
	Workspace                    string
	DistDir                      string
	DockerMountDir               string
	ConfigMapMountDir            string
	WorkflowTaskCreatorUsername  string
	WorkflowTaskCreatorUserID    string
	WorkflowTaskCreatorEmail     string
	WorkflowTaskCreatorMobile    string
	WorkflowKeyVals              []*KeyVal
	NotificationRecipientKeyVals []*KeyVal
	GlobalContextGetAll          func() map[string]string
	GlobalContextGet             func(key string) (string, bool)
	GlobalContextSet             func(key, value string)
	GlobalContextEach            func(f func(k, v string) bool)
	ClusterIDAdd                 func(clusterID string)
	StartTime                    time.Time
}
