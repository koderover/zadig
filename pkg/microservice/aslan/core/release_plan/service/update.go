/*
 * Copyright 2023 The KodeRover Authors.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package service

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/pkg/errors"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	larkservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/lark"
	"github.com/koderover/zadig/v2/pkg/shared/client/user"
	"github.com/koderover/zadig/v2/pkg/tool/lark"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	"github.com/koderover/zadig/v2/pkg/types"
)

const (
	VerbUpdateName                = "update_name"
	VerbUpdateDesc                = "update_description"
	VerbUpdateTimeRange           = "update_time_range"
	VerbUpdateScheduleExecuteTime = "update_schedule_execute_time"
	VerbUpdateManager             = "update_manager"
	VerbUpdateJiraSprint          = "update_jira_sprint"
	VerbUpdateCustomFields        = "update_custom_fields"

	VerbCreateReleaseJob  = "create_release_job"
	VerbUpdateReleaseJob  = "update_release_job"
	VerbDeleteReleaseJob  = "delete_release_job"
	VerbReorderReleaseJob = "reorder_release_job"

	VerbUpdateApproval = "update_approval"
	VerbDeleteApproval = "delete_approval"

	TargetTypeReleasePlan       = "release_plan"
	TargetTypeReleasePlanStatus = "release_plan_status"
	TargetTypeMetadata          = "metadata"
	TargetTypeReleaseJob        = "release_job"
	TargetTypeApproval          = "approval"
	TargetTypeDescription       = "description"

	VerbCreate  = "新建"
	VerbUpdate  = "更新"
	VerbDelete  = "删除"
	VerbExecute = "执行"
	VerbRetry   = "重试"
	VerbSkip    = "跳过"

	DetailApprovalReject = "审批被拒绝"
	DetailApprovalPass   = "审批通过"

	UserNameSystem = "系统"
)

var TargetTypeI18nMap = map[string]string{
	TargetTypeReleasePlan:       "发布计划",
	TargetTypeReleasePlanStatus: "发布计划状态",
	TargetTypeMetadata:          "元数据",
	TargetTypeReleaseJob:        "发布内容",
	TargetTypeApproval:          "审批",
	TargetTypeDescription:       "需求关联",
}

var legacyReleasePlanTargetTypeMap = map[string]string{
	"发布计划":   TargetTypeReleasePlan,
	"发布计划状态": TargetTypeReleasePlanStatus,
	"元数据":    TargetTypeMetadata,
	"发布内容":   TargetTypeReleaseJob,
	"审批":     TargetTypeApproval,
	"需求关联":   TargetTypeDescription,
}

func normalizeReleasePlanTargetType(targetType string) string {
	if normalized, ok := legacyReleasePlanTargetTypeMap[targetType]; ok {
		return normalized
	}
	return targetType
}

func releasePlanTargetTypeDisplayName(targetType string) string {
	targetType = normalizeReleasePlanTargetType(targetType)
	if displayName, ok := TargetTypeI18nMap[targetType]; ok {
		return displayName
	}
	return targetType
}

var VerbI18nMap = map[string]string{
	VerbCreate:  "Create",
	VerbUpdate:  "Update",
	VerbDelete:  "Delete",
	VerbExecute: "Execute",
	VerbRetry:   "Retry",
	VerbSkip:    "Skip",
}

var DetailI18nMap = map[string]string{
	DetailApprovalReject: "Approval Rejected",
	DetailApprovalPass:   "Approval Passed",
}

var UserNameI18nMap = map[string]string{
	UserNameSystem: "System",
}

type PlanUpdater interface {
	Update(plan *models.ReleasePlan) error
	Verb() string
	TargetName() string
	TargetType() string
	// Lint is used to lint the data before updating, now there are 2 special cases:
	// for VerbUpdateReleaseJob and VerbCreateReleaseJob, we will lint the data when we finish planning, not saving the draft.
	Lint() error
}

func NewPlanUpdater(args *UpdateReleasePlanArgs) (PlanUpdater, error) {
	switch args.Verb {
	case VerbUpdateName:
		return NewNameUpdater(args)
	case VerbUpdateDesc:
		return NewDescUpdater(args)
	case VerbUpdateTimeRange:
		return NewTimeRangeUpdater(args)
	case VerbUpdateScheduleExecuteTime:
		return NewScheduleExecuteTimeUpdater(args)
	case VerbUpdateManager:
		return NewManagerUpdater(args)
	case VerbCreateReleaseJob:
		return NewCreateReleaseJobUpdater(args)
	case VerbUpdateReleaseJob:
		return NewUpdateReleaseJobUpdater(args)
	case VerbDeleteReleaseJob:
		return NewDeleteReleaseJobUpdater(args)
	case VerbReorderReleaseJob:
		return NewReorderReleaseJobUpdater(args)
	case VerbUpdateApproval:
		return NewUpdateApprovalUpdater(args)
	case VerbDeleteApproval:
		return NewDeleteApprovalUpdater(args)
	case VerbUpdateJiraSprint:
		return NewJiraSprintUpdater(args)
	case VerbUpdateCustomFields:
		return NewCustomFieldsUpdater(args)
	default:
		return nil, fmt.Errorf("invalid verb: %s", args.Verb)
	}
}

type CustomFieldsUpdater struct {
	CustomFields map[string]interface{} `json:"custom_fields"`
	// Partial updates only the submitted fields and keeps the others unchanged.
	Partial bool `json:"partial"`
}

func NewCustomFieldsUpdater(args *UpdateReleasePlanArgs) (*CustomFieldsUpdater, error) {
	var updater CustomFieldsUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *CustomFieldsUpdater) Update(plan *models.ReleasePlan) error {
	if u.CustomFields == nil {
		return errors.New("custom_fields cannot be nil")
	}
	if err := validateReleasePlanCustomFieldValues(plan.CustomFieldDefinitions, u.CustomFields, false); err != nil {
		return err
	}
	if !u.Partial {
		plan.CustomFields = u.CustomFields
		return nil
	}
	if plan.CustomFields == nil {
		plan.CustomFields = make(map[string]interface{}, len(u.CustomFields))
	}
	for key, value := range u.CustomFields {
		plan.CustomFields[key] = value
	}
	return nil
}

func (u *CustomFieldsUpdater) Lint() error {
	return nil
}

func (u *CustomFieldsUpdater) TargetName() string {
	return "自定义字段"
}

func (u *CustomFieldsUpdater) TargetType() string {
	return TargetTypeMetadata
}

func (u *CustomFieldsUpdater) Verb() string {
	return VerbUpdate
}

type NameUpdater struct {
	Name string `json:"name"`
}

func NewNameUpdater(args *UpdateReleasePlanArgs) (*NameUpdater, error) {
	var updater NameUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *NameUpdater) Update(plan *models.ReleasePlan) error {
	plan.Name = u.Name
	return nil
}

func (u *NameUpdater) Lint() error {
	if u.Name == "" {
		return fmt.Errorf("name cannot be empty")
	}
	return nil
}

func (u *NameUpdater) TargetName() string {
	return "发布计划名称"
}

func (u *NameUpdater) TargetType() string {
	return TargetTypeMetadata
}

func (u *NameUpdater) Verb() string {
	return VerbUpdate
}

type DescUpdater struct {
	Description string `json:"description"`
}

func NewDescUpdater(args *UpdateReleasePlanArgs) (*DescUpdater, error) {
	var updater DescUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *DescUpdater) Update(plan *models.ReleasePlan) error {
	plan.Description = u.Description
	return nil
}

func (u *DescUpdater) Lint() error {
	return nil
}

func (u *DescUpdater) TargetName() string {
	return "需求关联"
}

func (u *DescUpdater) TargetType() string {
	return TargetTypeDescription
}

func (u *DescUpdater) Verb() string {
	return VerbUpdate
}

type TimeRangeUpdater struct {
	StartTime int64 `json:"start_time"`
	EndTime   int64 `json:"end_time"`
}

func NewTimeRangeUpdater(args *UpdateReleasePlanArgs) (*TimeRangeUpdater, error) {
	var updater TimeRangeUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *TimeRangeUpdater) Update(plan *models.ReleasePlan) error {
	plan.StartTime = u.StartTime
	plan.EndTime = u.EndTime
	return nil
}

func (u *TimeRangeUpdater) Lint() error {
	return lintReleaseTimeRange(u.StartTime, u.EndTime)
}

func (u *TimeRangeUpdater) TargetName() string {
	return "发布窗口期"
}

func (u *TimeRangeUpdater) TargetType() string {
	return TargetTypeMetadata
}

func (u *TimeRangeUpdater) Verb() string {
	return VerbUpdate
}

type ManagerUpdater struct {
	ManagerID string `json:"manager_id"`
	Manager   string `json:"manager"`
}

func NewManagerUpdater(args *UpdateReleasePlanArgs) (*ManagerUpdater, error) {
	var updater ManagerUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *ManagerUpdater) Update(plan *models.ReleasePlan) error {
	plan.ManagerID = u.ManagerID
	plan.Manager = u.Manager
	return nil
}

func (u *ManagerUpdater) Lint() error {
	if u.ManagerID == "" {
		return fmt.Errorf("manager_id cannot be empty")
	}
	userInfo, err := user.New().GetUserByID(u.ManagerID)
	if err != nil {
		return fmt.Errorf("user not found")
	}
	if u.Manager != userInfo.Name {
		return fmt.Errorf("name not match")
	}
	return nil
}

func (u *ManagerUpdater) TargetName() string {
	return "发布负责人"
}

func (u *ManagerUpdater) TargetType() string {
	return TargetTypeMetadata
}

func (u *ManagerUpdater) Verb() string {
	return VerbUpdate
}

type CreateReleaseJobUpdater struct {
	Name      string                    `json:"name"`
	Type      config.ReleasePlanJobType `json:"type"`
	Manager   string                    `json:"manager"`
	ManagerID string                    `json:"manager_id"`
	Managers  []*types.Identity         `json:"managers"`
	Spec      interface{}               `json:"spec"`
}

func NewCreateReleaseJobUpdater(args *UpdateReleasePlanArgs) (*CreateReleaseJobUpdater, error) {
	var updater CreateReleaseJobUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *CreateReleaseJobUpdater) Update(plan *models.ReleasePlan) error {
	job := &models.ReleaseJob{
		ID:       uuid.New().String(),
		Name:     u.Name,
		Managers: u.Managers,
		Type:     u.Type,
		Spec:     u.Spec,
	}
	plan.Jobs = append(plan.Jobs, job)
	return nil
}

func (u *CreateReleaseJobUpdater) Lint() error {
	if u.Name == "" {
		return fmt.Errorf("name cannot be empty")
	}

	// note that the real linting process is when we finish planning, not saving the draft.
	return nil
}

func (u *CreateReleaseJobUpdater) TargetName() string {
	return u.Name
}

func (u *CreateReleaseJobUpdater) TargetType() string {
	return TargetTypeReleaseJob
}

func (u *CreateReleaseJobUpdater) Verb() string {
	return VerbCreate
}

type UpdateReleaseJobUpdater struct {
	ID        string                    `json:"id"`
	Name      string                    `json:"name"`
	Manager   string                    `json:"manager"`
	ManagerID string                    `json:"manager_id"`
	Managers  []*types.Identity         `json:"managers"`
	Type      config.ReleasePlanJobType `json:"type"`
	Spec      interface{}               `json:"spec"`
}

func NewUpdateReleaseJobUpdater(args *UpdateReleasePlanArgs) (*UpdateReleaseJobUpdater, error) {
	var updater UpdateReleaseJobUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *UpdateReleaseJobUpdater) Update(plan *models.ReleasePlan) error {
	for _, job := range plan.Jobs {
		if job.ID == u.ID {
			if job.Type != u.Type {
				return fmt.Errorf("job type cannot be changed")
			}
			job.Name = u.Name
			if u.Managers != nil {
				job.Managers = u.Managers
				job.Manager = ""
				job.ManagerID = ""
			}
			job.Spec = u.Spec
			job.Updated = true
			return nil
		}
	}
	return fmt.Errorf("job %s-%s not found", u.Name, u.ID)
}

// note that the real linting process is when we finish planning, not saving the draft.
func (u *UpdateReleaseJobUpdater) Lint() error {
	if u.ID == "" {
		return fmt.Errorf("id cannot be empty")
	}
	if u.Name == "" {
		return fmt.Errorf("name cannot be empty")
	}
	return nil
}

func (u *UpdateReleaseJobUpdater) TargetName() string {
	return u.Name
}

func (u *UpdateReleaseJobUpdater) TargetType() string {
	return TargetTypeReleaseJob
}

func (u *UpdateReleaseJobUpdater) Verb() string {
	return VerbUpdate
}

type DeleteReleaseJobUpdater struct {
	ID   string `json:"id"`
	name string
}

func NewDeleteReleaseJobUpdater(args *UpdateReleasePlanArgs) (*DeleteReleaseJobUpdater, error) {
	var updater DeleteReleaseJobUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *DeleteReleaseJobUpdater) Update(plan *models.ReleasePlan) error {
	for i, job := range plan.Jobs {
		if job.ID == u.ID {
			u.name = job.Name
			plan.Jobs = append(plan.Jobs[:i], plan.Jobs[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("job %s not found", u.ID)
}

func (u *DeleteReleaseJobUpdater) Lint() error {
	if u.ID == "" {
		return fmt.Errorf("id cannot be empty")
	}
	return nil
}

func (u *DeleteReleaseJobUpdater) TargetName() string {
	return u.name
}

func (u *DeleteReleaseJobUpdater) TargetType() string {
	return TargetTypeReleaseJob
}

func (u *DeleteReleaseJobUpdater) Verb() string {
	return VerbDelete
}

type ReorderReleaseJobUpdater struct {
	JobIDs []string `json:"job_ids"`
}

func NewReorderReleaseJobUpdater(args *UpdateReleasePlanArgs) (*ReorderReleaseJobUpdater, error) {
	var updater ReorderReleaseJobUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *ReorderReleaseJobUpdater) Update(plan *models.ReleasePlan) error {
	jobMap := make(map[string]*models.ReleaseJob, len(plan.Jobs))
	for _, job := range plan.Jobs {
		jobMap[job.ID] = job
	}

	newJobs := make([]*models.ReleaseJob, 0, len(u.JobIDs))
	for _, id := range u.JobIDs {
		job, ok := jobMap[id]
		if !ok {
			return fmt.Errorf("job %s not found", id)
		}
		newJobs = append(newJobs, job)
	}
	plan.Jobs = newJobs
	return nil
}

func (u *ReorderReleaseJobUpdater) Lint() error {
	if len(u.JobIDs) == 0 {
		return fmt.Errorf("job_ids cannot be empty")
	}
	return nil
}

func (u *ReorderReleaseJobUpdater) TargetName() string {
	return "发布内容"
}

func (u *ReorderReleaseJobUpdater) TargetType() string {
	return TargetTypeReleaseJob
}

func (u *ReorderReleaseJobUpdater) Verb() string {
	return VerbUpdate
}

type UpdateApprovalUpdater struct {
	Approval *models.Approval `json:"approval"`
}

func NewUpdateApprovalUpdater(args *UpdateReleasePlanArgs) (*UpdateApprovalUpdater, error) {
	var updater UpdateApprovalUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *UpdateApprovalUpdater) Update(plan *models.ReleasePlan) error {
	if err := clearApprovalData(u.Approval); err != nil {
		return errors.Wrap(err, "clear approval data")
	}
	plan.Approval = u.Approval
	return nil
}

func (u *UpdateApprovalUpdater) Lint() error {
	if u.Approval == nil {
		return fmt.Errorf("approval cannot be empty")
	}
	if err := lintApproval(u.Approval); err != nil {
		return errors.Wrap(err, "lint")
	}
	if u.Approval.Type == config.LarkApproval || u.Approval.Type == config.LarkApprovalIntl {
		if err := createLarkApprovalDefinition(u.Approval.LarkApproval); err != nil {
			return errors.Wrap(err, "create lark approval definition")
		}
	}
	return nil
}

func (u *UpdateApprovalUpdater) TargetName() string {
	return "审批"
}

func (u *UpdateApprovalUpdater) TargetType() string {
	return TargetTypeApproval
}

func (u *UpdateApprovalUpdater) Verb() string {
	return VerbUpdate
}

type DeleteApprovalUpdater struct {
}

func NewDeleteApprovalUpdater(args *UpdateReleasePlanArgs) (*DeleteApprovalUpdater, error) {
	return &DeleteApprovalUpdater{}, nil
}

func (u *DeleteApprovalUpdater) Update(plan *models.ReleasePlan) error {
	plan.Approval = nil
	return nil
}

func (u *DeleteApprovalUpdater) Lint() error {
	return nil
}

func (u *DeleteApprovalUpdater) TargetName() string {
	return "审批"
}

func (u *DeleteApprovalUpdater) TargetType() string {
	return TargetTypeApproval
}

func (u *DeleteApprovalUpdater) Verb() string {
	return VerbDelete
}

func createLarkApprovalDefinition(approval *models.LarkApproval) error {
	if approval == nil {
		return errors.Errorf("lark approval is nil")
	}
	larkInfo, err := commonrepo.NewIMAppColl().GetByID(context.Background(), approval.ID)
	if err != nil {
		return errors.Wrapf(err, "get lark app %s", approval.ID)
	}
	if larkInfo.Type != string(config.LarkApproval) && larkInfo.Type != string(config.LarkApprovalIntl) {
		return errors.Errorf("lark app %s is not lark approval", approval.ID)
	}

	if larkInfo.LarkApprovalCodeListCommon == nil {
		larkInfo.LarkApprovalCodeListCommon = make(map[string]string)
	}
	// skip if this node type approval definition already created
	if approvalNodeTypeID := larkInfo.LarkApprovalCodeListCommon[approval.GetNodeTypeKey()]; approvalNodeTypeID != "" {
		return nil
	}

	// create this node type approval definition and save to db
	client, err := larkservice.GetLarkClientByIMAppID(approval.ID)
	if err != nil {
		return errors.Wrapf(err, "get lark client by im app id %s", approval.ID)
	}
	nodesArgs := make([]*lark.ApprovalNode, 0)
	for _, node := range approval.ApprovalNodes {
		nodesArgs = append(nodesArgs, &lark.ApprovalNode{
			Type: node.Type,
			ApproverIDList: func() (re []string) {
				for _, user := range node.ApproveUsers {
					re = append(re, user.ID)
				}
				return
			}(),
		})
	}

	approvalCode, err := client.CreateApprovalDefinition(&lark.CreateApprovalDefinitionArgs{
		Name:        "Zadig 审批",
		Description: "Zadig 审批-" + approval.GetNodeTypeKey(),
		Nodes:       nodesArgs,
	})
	if err != nil {
		return errors.Wrap(err, "create lark approval definition")
	}
	err = client.SubscribeApprovalDefinition(&lark.SubscribeApprovalDefinitionArgs{
		ApprovalID: approvalCode,
	})
	if err != nil {
		return errors.Wrap(err, "subscribe lark approval definition")
	}
	larkInfo.LarkApprovalCodeListCommon[approval.GetNodeTypeKey()] = approvalCode
	if err := commonrepo.NewIMAppColl().Update(context.Background(), approval.ID, larkInfo); err != nil {
		return errors.Wrap(err, "update lark approval data")
	}
	log.Infof("create lark approval common definition %s, key: %s", approvalCode, approval.GetNodeTypeKey())

	return nil
}

type ScheduleExecuteTimeUpdater struct {
	StartTime           int64 `json:"start_time"`
	EndTime             int64 `json:"end_time"`
	ScheduleExecuteTime int64 `json:"schedule_execute_time"`
}

func NewScheduleExecuteTimeUpdater(args *UpdateReleasePlanArgs) (*ScheduleExecuteTimeUpdater, error) {
	var updater ScheduleExecuteTimeUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *ScheduleExecuteTimeUpdater) Update(plan *models.ReleasePlan) error {
	plan.ScheduleExecuteTime = u.ScheduleExecuteTime
	return nil
}

func (u *ScheduleExecuteTimeUpdater) Lint() error {
	return lintScheduleExecuteTime(u.ScheduleExecuteTime, u.StartTime, u.EndTime)
}

func (u *ScheduleExecuteTimeUpdater) TargetName() string {
	return "定时执行"
}

func (u *ScheduleExecuteTimeUpdater) TargetType() string {
	return TargetTypeMetadata
}

func (u *ScheduleExecuteTimeUpdater) Verb() string {
	return VerbUpdate
}

type JiraSprintUpdater struct {
	JiraSprintAssociation *models.ReleasePlanJiraSprintAssociation `json:"jira_sprint_association"`
}

func NewJiraSprintUpdater(args *UpdateReleasePlanArgs) (*JiraSprintUpdater, error) {
	var updater JiraSprintUpdater
	if err := models.IToi(args.Spec, &updater); err != nil {
		return nil, errors.Wrap(err, "invalid spec")
	}
	return &updater, nil
}

func (u *JiraSprintUpdater) Update(plan *models.ReleasePlan) error {
	plan.JiraSprintAssociation = u.JiraSprintAssociation
	return nil
}

func (u *JiraSprintUpdater) Lint() error {
	return nil
}

func (u *JiraSprintUpdater) TargetName() string {
	return "需求关联"
}

func (u *JiraSprintUpdater) TargetType() string {
	return TargetTypeDescription
}

func (u *JiraSprintUpdater) Verb() string {
	return VerbUpdate
}
