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

package service

import (
	"fmt"

	"go.mongodb.org/mongo-driver/mongo"
	"go.uber.org/zap"
	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/collaboration/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/collaboration/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/collaboration/repository/mongodb"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	templaterepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb/template"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/collaboration"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/user"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/types"
)

func OpenAPICreateCollaborationMode(userName string, collaborationMode *models.CollaborationMode, logger *zap.SugaredLogger) error {
	if !validateMemberInfo(collaborationMode) {
		return fmt.Errorf("members and member_info not match")
	}
	err := mongodb.NewCollaborationModeColl().Create(userName, collaborationMode)
	if err != nil {
		logger.Errorf("CreateCollaborationMode error, err msg:%s", err)
		return err
	}
	return nil
}

func OpenAPIUpdateCollaborationMode(userName string, collaborationMode *models.CollaborationMode, logger *zap.SugaredLogger) error {
	if !validateMemberInfo(collaborationMode) {
		return fmt.Errorf("members and member_info not match")
	}
	err := mongodb.NewCollaborationModeColl().Update(userName, collaborationMode)
	if err != nil {
		logger.Errorf("UpdateCollaborationMode error, err msg:%s", err)
		return err
	}
	return nil
}

func OpenAPIDeleteCollaborationMode(username, projectName, name string, logger *zap.SugaredLogger) error {
	err := mongodb.NewCollaborationModeColl().Delete(username, projectName, name)
	if err != nil {
		logger.Errorf("UpdateCollaborationMode error, err msg:%s", err)
		return err
	}
	return mongodb.NewCollaborationInstanceColl().ResetRevision(name, projectName)
}

type OpenAPICollaborationModeWorkflow struct {
	// 工作流标识
	Name string `json:"name"`
	// 工作流显示名称，只读
	DisplayName string `json:"display_name"`
	// 协作类型，share 或 new
	CollaborationType config.CollaborationType `json:"collaboration_type"`
	// 操作权限
	Verbs []string `json:"verbs"`
}

type OpenAPICollaborationModeEnv struct {
	// 环境标识
	Name string `json:"name"`
	// 协作类型，share 或 new
	CollaborationType config.CollaborationType `json:"collaboration_type"`
	// 操作权限
	Verbs []string `json:"verbs"`
}

type OpenAPICollaborationMode struct {
	Name       string                              `json:"name"`
	ProjectKey string                              `json:"project_key"`
	Revision   int64                               `json:"revision"`
	RecycleDay int64                               `json:"recycle_day"`
	UserIDs    []string                            `json:"user_ids"`
	GroupIDs   []string                            `json:"group_ids"`
	Workflows  []*OpenAPICollaborationModeWorkflow `json:"workflows"`
	Envs       []*OpenAPICollaborationModeEnv      `json:"envs"`
	CreateBy   string                              `json:"create_by"`
	CreateTime int64                               `json:"create_time"`
	UpdateBy   string                              `json:"update_by"`
	UpdateTime int64                               `json:"update_time"`
}

type OpenAPIListCollaborationModesResp struct {
	Collaborations []*OpenAPICollaborationMode `json:"collaborations"`
}

// OpenAPICollaborationModeWorkflowItem is shared by the create and update OpenAPI requests.
type OpenAPICollaborationModeWorkflowItem struct {
	// 工作流标识
	Name string `json:"name"`
	// 协作类型，share或new
	CollaborationType config.CollaborationType `json:"collaboration_type"`
	// 操作权限，get_workflow、edit_workflow、run_workflow、rollback_workflow、debug_workflow
	Verbs []string `json:"verbs"`
}

// OpenAPICollaborationModeEnvItem is shared by the create and update OpenAPI requests.
type OpenAPICollaborationModeEnvItem struct {
	// 环境名称
	Name string `json:"name"`
	// 协作类型，share或new
	CollaborationType config.CollaborationType `json:"collaboration_type"`
	// 操作权限，get_environment、config_environment、manage_environment、restart_environment、rollback_environment、get_production_environment、config_production_environment、edit_production_environment、restart_production_environment、rollback_production_environment、debug_pod、production_debug_pod
	Verbs []string `json:"verbs"`
}

type OpenAPIUpdateCollaborationModeRequest struct {
	// 用户 ID 列表
	UserIDs []string `json:"user_ids"`
	// 用户组 ID 列表
	GroupIDs []string `json:"group_ids"`
	// 工作流权限列表
	Workflows []OpenAPICollaborationModeWorkflowItem `json:"workflows"`
	// 环境权限列表
	Envs []OpenAPICollaborationModeEnvItem `json:"envs"`
	// 资源回收天数，0 表示不回收
	RecycleDay int64 `json:"recycle_day"`
}

var (
	collaborationWorkflowVerbs = sets.NewString(
		types.WorkflowActionView,
		types.WorkflowActionEdit,
		types.WorkflowActionRun,
		types.WorkflowActionRollback,
		types.WorkflowActionDebug,
	)
	collaborationEnvVerbs = sets.NewString(
		types.EnvActionView,
		types.EnvActionEditConfig,
		types.EnvActionScale,
		types.EnvActionManagePod,
		types.EnvActionRestart,
		types.EnvActionRollback,
		types.EnvActionDebug,
		types.EnvActionSSH,
	)
	collaborationProductionEnvVerbs = sets.NewString(
		types.ProductionEnvActionView,
		types.ProductionEnvActionEditConfig,
		types.ProductionEnvActionScale,
		types.ProductionEnvActionManagePod,
		types.ProductionEnvActionRestart,
		types.ProductionEnvActionRollback,
		types.ProductionEnvActionDebug,
	)
)

func toOpenAPICollaborationMode(mode *models.CollaborationMode) *OpenAPICollaborationMode {
	resp := &OpenAPICollaborationMode{
		Name:       mode.Name,
		ProjectKey: mode.ProjectName,
		Revision:   mode.Revision,
		RecycleDay: mode.RecycleDay,
		UserIDs:    make([]string, 0),
		GroupIDs:   make([]string, 0),
		Workflows:  make([]*OpenAPICollaborationModeWorkflow, 0),
		Envs:       make([]*OpenAPICollaborationModeEnv, 0),
		CreateBy:   mode.CreateBy,
		CreateTime: mode.CreateTime,
		UpdateBy:   mode.UpdateBy,
		UpdateTime: mode.UpdateTime,
	}
	for _, member := range mode.MemberInfo {
		if member == nil {
			continue
		}
		if member.IdentityType == "group" {
			resp.GroupIDs = append(resp.GroupIDs, member.GID)
		} else {
			resp.UserIDs = append(resp.UserIDs, member.UID)
		}
	}
	for _, workflow := range mode.Workflows {
		resp.Workflows = append(resp.Workflows, &OpenAPICollaborationModeWorkflow{
			Name:              workflow.Name,
			DisplayName:       workflow.DisplayName,
			CollaborationType: workflow.CollaborationType,
			Verbs:             nonNilStrings(workflow.Verbs),
		})
	}
	for _, env := range mode.Products {
		resp.Envs = append(resp.Envs, &OpenAPICollaborationModeEnv{
			Name:              env.Name,
			CollaborationType: env.CollaborationType,
			Verbs:             nonNilStrings(env.Verbs),
		})
	}
	return resp
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func OpenAPIListCollaborationModes(projectKey string, logger *zap.SugaredLogger) (*OpenAPIListCollaborationModesResp, error) {
	if _, err := templaterepo.NewProductColl().Find(projectKey); err != nil {
		return nil, e.NewWithDesc(e.ErrNotFound, fmt.Sprintf("project %s not found", projectKey))
	}

	modes, err := collaboration.GetCollaborationModes([]string{projectKey}, logger)
	if err != nil {
		return nil, e.NewWithDesc(e.ErrInternalError, err.Error())
	}

	resp := &OpenAPIListCollaborationModesResp{Collaborations: make([]*OpenAPICollaborationMode, 0)}
	for _, mode := range modes.Collaborations {
		resp.Collaborations = append(resp.Collaborations, toOpenAPICollaborationMode(mode))
	}
	return resp, nil
}

func OpenAPIGetCollaborationMode(projectKey, name string, logger *zap.SugaredLogger) (*OpenAPICollaborationMode, error) {
	modes, err := OpenAPIListCollaborationModes(projectKey, logger)
	if err != nil {
		return nil, err
	}
	for _, mode := range modes.Collaborations {
		if mode.Name == name {
			return mode, nil
		}
	}
	return nil, e.NewWithDesc(e.ErrNotFound, fmt.Sprintf("collaboration mode %s not found in project %s", name, projectKey))
}

// ToCollaborationMode validates the update request and converts it into a collaboration mode.
// It is only used by the update OpenAPI, the create OpenAPI keeps its own conversion.
func (r *OpenAPIUpdateCollaborationModeRequest) ToCollaborationMode(projectKey, name string) (*models.CollaborationMode, error) {
	if r.RecycleDay < 0 {
		return nil, fmt.Errorf("recycle_day can not be negative")
	}

	memberInfo := make([]*types.Identity, 0)
	memberIDs := make([]string, 0)
	userSet := sets.NewString()
	for _, uid := range r.UserIDs {
		if uid == "" {
			return nil, fmt.Errorf("user_ids contains empty value")
		}
		if userSet.Has(uid) {
			return nil, fmt.Errorf("user %s is duplicated in user_ids", uid)
		}
		userSet.Insert(uid)
		memberInfo = append(memberInfo, &types.Identity{IdentityType: "user", UID: uid})
		memberIDs = append(memberIDs, uid)
	}
	groupSet := sets.NewString()
	for _, gid := range r.GroupIDs {
		if gid == "" {
			return nil, fmt.Errorf("group_ids contains empty value")
		}
		if groupSet.Has(gid) {
			return nil, fmt.Errorf("group %s is duplicated in group_ids", gid)
		}
		groupSet.Insert(gid)
		memberInfo = append(memberInfo, &types.Identity{IdentityType: "group", GID: gid})
		memberIDs = append(memberIDs, gid)
	}

	workflows, err := r.toWorkflowItems(projectKey)
	if err != nil {
		return nil, err
	}
	envs, err := r.toEnvItems(projectKey)
	if err != nil {
		return nil, err
	}

	return &models.CollaborationMode{
		ProjectName: projectKey,
		Name:        name,
		Members:     memberIDs,
		MemberInfo:  memberInfo,
		RecycleDay:  r.RecycleDay,
		Workflows:   workflows,
		Products:    envs,
	}, nil
}

func validateCollaborationType(t config.CollaborationType) error {
	if t != config.CollaborationShare && t != config.CollaborationNew {
		return fmt.Errorf("invalid collaboration_type %q, must be share or new", t)
	}
	return nil
}

func validateVerbs(kind, name string, verbs []string, allowed sets.String) error {
	if len(verbs) == 0 {
		return fmt.Errorf("verbs of %s %s can not be empty", kind, name)
	}
	seen := sets.NewString()
	for _, verb := range verbs {
		if !allowed.Has(verb) {
			return fmt.Errorf("invalid verb %q for %s %s, allowed: %v", verb, kind, name, allowed.List())
		}
		if seen.Has(verb) {
			return fmt.Errorf("verb %q is duplicated for %s %s", verb, kind, name)
		}
		seen.Insert(verb)
	}
	return nil
}

func (r *OpenAPIUpdateCollaborationModeRequest) toWorkflowItems(projectKey string) ([]models.WorkflowCMItem, error) {
	items := make([]models.WorkflowCMItem, 0)
	if len(r.Workflows) == 0 {
		return items, nil
	}

	names := make([]string, 0, len(r.Workflows))
	nameSet := sets.NewString()
	for _, workflow := range r.Workflows {
		if workflow.Name == "" {
			return nil, fmt.Errorf("workflow name can not be empty")
		}
		if nameSet.Has(workflow.Name) {
			return nil, fmt.Errorf("workflow %s is duplicated", workflow.Name)
		}
		nameSet.Insert(workflow.Name)
		if err := validateCollaborationType(workflow.CollaborationType); err != nil {
			return nil, fmt.Errorf("workflow %s: %v", workflow.Name, err)
		}
		if err := validateVerbs("workflow", workflow.Name, workflow.Verbs, collaborationWorkflowVerbs); err != nil {
			return nil, err
		}
		names = append(names, workflow.Name)
	}

	existing, _, err := commonrepo.NewWorkflowV4Coll().List(&commonrepo.ListWorkflowV4Option{
		ProjectName: projectKey,
		Names:       names,
	}, 0, 0)
	if err != nil {
		return nil, e.NewWithDesc(e.ErrInternalError, fmt.Sprintf("failed to list workflows %v: %v", names, err))
	}
	existingSet := sets.NewString()
	for _, workflow := range existing {
		existingSet.Insert(workflow.Name)
	}

	for _, workflow := range r.Workflows {
		if !existingSet.Has(workflow.Name) {
			return nil, fmt.Errorf("workflow %s not found in project %s", workflow.Name, projectKey)
		}
		items = append(items, models.WorkflowCMItem{
			WorkflowType:      setting.CustomWorkflowType,
			Name:              workflow.Name,
			CollaborationType: workflow.CollaborationType,
			Verbs:             workflow.Verbs,
		})
	}
	return items, nil
}

func (r *OpenAPIUpdateCollaborationModeRequest) toEnvItems(projectKey string) ([]models.ProductCMItem, error) {
	items := make([]models.ProductCMItem, 0)
	nameSet := sets.NewString()
	for _, env := range r.Envs {
		if env.Name == "" {
			return nil, fmt.Errorf("env name can not be empty")
		}
		if nameSet.Has(env.Name) {
			return nil, fmt.Errorf("env %s is duplicated", env.Name)
		}
		nameSet.Insert(env.Name)
		if err := validateCollaborationType(env.CollaborationType); err != nil {
			return nil, fmt.Errorf("env %s: %v", env.Name, err)
		}

		product, err := commonrepo.NewProductColl().Find(&commonrepo.ProductFindOptions{
			Name:    projectKey,
			EnvName: env.Name,
		})
		if err != nil {
			if err == mongo.ErrNoDocuments {
				return nil, fmt.Errorf("env %s not found in project %s", env.Name, projectKey)
			}
			return nil, e.NewWithDesc(e.ErrInternalError, fmt.Sprintf("failed to find env %s: %v", env.Name, err))
		}

		allowed := collaborationEnvVerbs
		if product.Production {
			allowed = collaborationProductionEnvVerbs
		}
		if err := validateVerbs("env", env.Name, env.Verbs, allowed); err != nil {
			return nil, err
		}

		items = append(items, models.ProductCMItem{
			Name:              env.Name,
			CollaborationType: env.CollaborationType,
			Verbs:             env.Verbs,
		})
	}
	return items, nil
}

// OpenAPIUpdateCollaborationModeAndSync replaces the collaboration mode and then syncs the
// collaboration instances of its existing members, so that permission changes take effect
// without waiting for the members to open the web console.
func OpenAPIUpdateCollaborationModeAndSync(userName, requestID string, collaborationMode *models.CollaborationMode, logger *zap.SugaredLogger) error {
	existing, err := mongodb.NewCollaborationModeColl().Find(&mongodb.CollaborationModeFindOptions{
		ProjectName: collaborationMode.ProjectName,
		Name:        collaborationMode.Name,
	})
	if err != nil {
		if err == mongo.ErrNoDocuments {
			return e.NewWithDesc(e.ErrNotFound, fmt.Sprintf("collaboration mode %s not found in project %s", collaborationMode.Name, collaborationMode.ProjectName))
		}
		return e.NewWithDesc(e.ErrInternalError, err.Error())
	}
	collaborationMode.DeployType = existing.DeployType

	if err := OpenAPIUpdateCollaborationMode(userName, collaborationMode, logger); err != nil {
		return e.NewWithDesc(e.ErrInternalError, err.Error())
	}

	syncCollaborationModeMembers(collaborationMode.ProjectName, collaborationMode.Name, requestID, logger)
	return nil
}

// OpenAPIDeleteCollaborationModeAndSync deletes the collaboration mode and then syncs its existing
// members, so that the permissions granted by the mode are revoked immediately. Members that only
// use OpenAPI never open the web console, which is where the instances are cleaned up otherwise.
func OpenAPIDeleteCollaborationModeAndSync(userName, requestID, projectName, name string, logger *zap.SugaredLogger) error {
	if err := OpenAPIDeleteCollaborationMode(userName, projectName, name, logger); err != nil {
		return err
	}

	syncCollaborationModeMembers(projectName, name, requestID, logger)
	return nil
}

// syncCollaborationModeMembers syncs every user that already has an instance of the mode.
// Users without an instance have never accepted the mode, they still go through the web
// console to confirm it. Failures are logged only, the mode itself has been saved.
func syncCollaborationModeMembers(projectName, modeName, requestID string, logger *zap.SugaredLogger) {
	instances, err := mongodb.NewCollaborationInstanceColl().List(&mongodb.CollaborationInstanceFindOptions{
		ProjectName: projectName,
	})
	if err != nil {
		logger.Errorf("failed to list collaboration instances of project %s, err: %s", projectName, err)
		return
	}

	uids := sets.NewString()
	for _, instance := range instances {
		if instance.CollaborationName == modeName && instance.UserUID != "" {
			uids.Insert(instance.UserUID)
		}
	}

	for _, uid := range uids.List() {
		userInfo, err := user.New().GetUserByID(uid)
		if err != nil {
			logger.Warnf("skip syncing collaboration mode %s for user %s, failed to get user: %s", modeName, uid, err)
			continue
		}
		synced, err := syncMemberForMode(projectName, modeName, uid, userInfo.IdentityType, userInfo.Account, requestID, logger)
		if err != nil {
			logger.Warnf("failed to sync collaboration mode %s for user %s, err: %s", modeName, uid, err)
			continue
		}
		if !synced {
			logger.Infof("skip syncing collaboration mode %s for user %s, it requires new resources, waiting for the user to confirm in web console", modeName, uid)
		}
	}
}

// syncMemberForMode applies the pending collaboration changes of a user for the given mode only.
// Pending changes of other modes are left untouched, they are still confirmed in web console.
// The sync is skipped when an independent copy (collaboration_type new) needs to be created for
// the mode, which requires the user to choose the base env values in web console.
func syncMemberForMode(projectName, modeName, uid, identityType, account, requestID string, logger *zap.SugaredLogger) (bool, error) {
	fullResp, err := getCollaborationUpdate(projectName, uid, identityType, account, false, logger)
	if err != nil {
		return false, err
	}
	updateResp := filterUpdateForMode(fullResp, modeName)
	if len(updateResp.Update) == 0 && len(updateResp.UpdateInstance) == 0 && len(updateResp.New) == 0 && len(updateResp.Delete) == 0 {
		return true, nil
	}

	newResp, err := getCollaborationNew(updateResp, projectName, identityType, uid, account, logger)
	if err != nil {
		return false, err
	}
	for _, workflow := range newResp.Workflow {
		if workflow.CollaborationType == config.CollaborationNew {
			return false, nil
		}
	}
	for _, product := range newResp.Product {
		if product.CollaborationType == config.CollaborationNew {
			return false, nil
		}
	}

	if err := syncInstance(updateResp, projectName, identityType, account, uid, logger); err != nil {
		return false, err
	}
	if err := syncResource(&SyncCollaborationInstanceArgs{}, updateResp, projectName, identityType, uid, account, requestID, logger); err != nil {
		return false, err
	}
	return true, nil
}

// filterUpdateForMode keeps only the changes that belong to the given mode.
func filterUpdateForMode(resp *GetCollaborationUpdateResp, modeName string) *GetCollaborationUpdateResp {
	filtered := &GetCollaborationUpdateResp{}
	for _, mode := range resp.New {
		if mode.Name == modeName {
			filtered.New = append(filtered.New, mode)
		}
	}
	for _, item := range resp.Update {
		if item.CollaborationMode == modeName {
			filtered.Update = append(filtered.Update, item)
		}
	}
	for _, instance := range resp.UpdateInstance {
		if instance.CollaborationName == modeName {
			filtered.UpdateInstance = append(filtered.UpdateInstance, instance)
		}
	}
	for _, instance := range resp.Delete {
		if instance.CollaborationName == modeName {
			filtered.Delete = append(filtered.Delete, instance)
		}
	}
	return filtered
}
