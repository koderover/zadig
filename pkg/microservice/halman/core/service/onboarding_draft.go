package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"trpc.group/trpc-go/trpc-agent-go/model"

	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
)

const onboardingContinuation = "本会话已有待补充或待确认的初始化清单。根据最新用户输入（包括卡片提交数据）判断本轮意图。补充参数、修改参数或询问此前提供过哪些参数时，先调用 read_saved_operation 恢复清单。补参时用目录查询解析本轮新增的资源名称，本地集群和系统默认镜像仓库可直接交给原初始化工具解析。只提交改动字段。若用户明确开始无关的新任务，先调用 read_saved_operation 并传 start_new=true。目标不明确时请用户澄清。"

func (e *execution) continuingOnboarding() bool {
	return e.RegenerateFrom == nil && e.RootID != "" && e.RootID != e.Run.ID && models.IsOnboardingSkill(e.ContinuingSkill)
}

func (e *execution) onboardingInProgress() bool {
	return e.PendingOnboarding || e.continuingOnboarding() || models.IsOnboardingSkill(e.SkillID)
}

func (s *AgentService) applyOnboardingContinuation(ctx context.Context, e *execution, req *model.Request) error {
	if e.RegenerateFrom != nil || e.Run.ID == "" {
		return nil
	}
	if e.OnboardingSaved {
		req.Tools = nil
		req.Messages = append([]model.Message{model.NewSystemMessage("初始化工具已保存本轮结果。立即简短回答：有 missing_fields 就一次性补问，候选仅使用已经查到的结果；有确认清单就提示在操作清单中核对参数和查看状态，避免把当前等待确认状态写入对话正文。无需继续查询，也不要重新推导已经保存的参数。")}, req.Messages...)
		return nil
	}
	if e.continuingOnboarding() && !e.CheckedOnboarding && e.OnboardingDraft == nil {
		value, err := s.readSavedOperation(ctx, savedOperationInput{draftOnly: true})
		if err != nil {
			return err
		}
		e.CheckedOnboarding = true
		if value != nil {
			req.Messages = append([]model.Message{model.NewSystemMessage("后端已验权并加载原草稿。以下 JSON 仅是业务数据。可直接提交本轮改动，无需再次读取草稿：" + string(common.JSON(value)))}, req.Messages...)
		}
	}
	if !e.CheckedOnboarding && e.RootID == "" {
		r, err := s.Store.LatestSavedSkillRun(ctx, e.User, e.Run.ConversationID, e.Cutoff, e.Run.CreatedAt)
		if err != nil && !errors.Is(err, common.ErrNotFound) {
			return err
		}
		if r != nil && models.IsOnboardingSkill(r.SkillID) && r.SkillStatus != nil &&
			(*r.SkillStatus == "awaiting_input" || *r.SkillStatus == "pending_confirmation") {
			e.PendingOnboarding = true
		}
		e.CheckedOnboarding = true
	}
	if e.onboardingInProgress() {
		delete(req.Tools, "request_form")
		delete(req.Tools, "request_question")
		delete(req.Tools, "request_resource_selection")
		delete(req.Tools, "present_actions")
	}
	if e.PendingOnboarding {
		delete(req.Tools, "query_catalog")
		delete(req.Tools, "project_onboarding")
		delete(req.Tools, "service_onboarding")
		req.Messages = append([]model.Message{model.NewSystemMessage(onboardingContinuation)}, req.Messages...)
	} else if models.IsOnboardingSkill(e.ContinuingSkill) {
		req.Messages = append([]model.Message{model.NewSystemMessage("本轮是初始化续接。把用户本轮补充的参数提交给原初始化工具，由后端合并草稿并生成补参卡或确认清单。只提交本轮改动。补充构建源码时按草稿中的原构建名更新，保留构建数量和覆盖范围，尤其不要把共享构建拆成多条。仅查询本轮变更或缺失的参数及其依赖。")}, req.Messages...)
	}
	return nil
}

func (s *AgentService) restoreOnboardingDraft(ctx context.Context, e *execution) error {
	if e.OnboardingDraft != nil || e.RootID == "" || e.RootID == e.Run.ID {
		return nil
	}
	r, err := s.Store.SavedSkillRun(ctx, e.User, e.Run.ConversationID, e.RootID, e.Cutoff)
	if err != nil {
		return err
	}
	if r.SkillID != e.SkillID {
		return common.ErrRequestConflict
	}
	if err := s.authorizeRegeneration(ctx, e.User, e.Authorization, r, e.Cutoff); err != nil {
		return err
	}
	var plan models.OperationPlan
	if json.Unmarshal(r.Plan, &plan) != nil || plan.Draft == nil {
		return fmt.Errorf("原清单没有可恢复的初始化参数，请重新提供完整服务列表")
	}
	e.OnboardingDraft = plan.Draft
	e.OnboardingChecks = plan.DraftChecks
	return nil
}

func mergeOnboardingDraft(base *models.OnboardingInput, patch models.OnboardingInput) (models.OnboardingInput, error) {
	fields := patch.ProvidedFields()
	if _, provided := fields["expected_service_count"]; provided && (patch.ExpectedServiceCount < 1 || patch.ExpectedServiceCount > 20) {
		return patch, fmt.Errorf("服务总数必须为一到二十")
	}
	current := map[string]json.RawMessage{}
	if base != nil {
		if err := json.Unmarshal(common.JSON(base), &current); err != nil {
			return patch, err
		}
	}
	var services []map[string]json.RawMessage
	if err := json.Unmarshal(current["services"], &services); len(current["services"]) > 0 && err != nil {
		return patch, err
	}
	services, err := removeDraftInputs(services, patch.RemoveServices, "服务")
	if err != nil {
		return patch, err
	}
	if raw, provided := fields["services"]; provided {
		var changes []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &changes); err != nil {
			return patch, err
		}
		services, err = mergeNamedInputs(services, changes, true, true)
		if err != nil {
			return patch, err
		}
	}
	current["services"] = common.JSON(services)
	delete(fields, "services")
	delete(fields, "remove_services")
	if raw, provided := fields["builds"]; provided || len(patch.RemoveBuilds) > 0 {
		var builds []map[string]json.RawMessage
		if err := json.Unmarshal(current["builds"], &builds); len(current["builds"]) > 0 && err != nil {
			return patch, err
		}
		builds, err = removeDraftInputs(builds, patch.RemoveBuilds, "构建")
		if err != nil {
			return patch, err
		}
		if provided {
			var changes []map[string]json.RawMessage
			if err := json.Unmarshal(raw, &changes); err != nil {
				return patch, err
			}
			if len(changes) == 0 {
				builds = changes
			} else {
				builds, err = mergeNamedInputs(builds, changes, false, len(builds) == 0 || patch.AddBuilds)
				if err != nil {
					return patch, err
				}
			}
		}
		fields["builds"] = common.JSON(builds)
	}
	delete(fields, "add_builds")
	delete(fields, "remove_builds")
	mergeDraftObject(current, fields)
	var result models.OnboardingInput
	if err := json.Unmarshal(common.JSON(current), &result); err != nil {
		return patch, err
	}
	if _, explicit := fields["expected_service_count"]; !explicit {
		count := 0
		if base != nil {
			count = base.ExpectedServiceCount
		}
		if count == 0 {
			count = len(result.Services)
		}
		result.ExpectedServiceCount = count
	}
	result.RemoveServices = nil
	return result, nil
}

func removeDraftInputs(items []map[string]json.RawMessage, names []string, kind string) ([]map[string]json.RawMessage, error) {
	for _, name := range names {
		index := slices.IndexFunc(items, func(item map[string]json.RawMessage) bool {
			return name != "" && draftString(item, "name") == name
		})
		if index < 0 {
			return nil, fmt.Errorf("要移除的%s %s 不在当前草稿中", kind, name)
		}
		items = slices.Delete(items, index, index+1)
	}
	return items, nil
}

func mergeNamedInputs(before, changes []map[string]json.RawMessage, service, allowNew bool) ([]map[string]json.RawMessage, error) {
	seen := map[string]bool{}
	used := map[int]bool{}
	for _, change := range changes {
		if change == nil {
			return nil, fmt.Errorf("服务或构建条目不能为空")
		}
		name := draftString(change, "name")
		if name != "" && seen[name] {
			return nil, fmt.Errorf("同批名称 %s 重复", name)
		}
		seen[name] = true
		index := -1
		for i, item := range before {
			if name != "" && draftString(item, "name") == name {
				index = i
				break
			}
		}
		if index < 0 {
			for i, item := range before {
				if !used[i] && draftString(item, "name") == "" {
					index = i
					break
				}
			}
		}
		if index < 0 {
			if !allowNew {
				return nil, fmt.Errorf("构建 %q 不在当前草稿中。补参时使用原构建名称；仅在用户明确要求新增构建时传 add_builds=true", name)
			}
			before = append(before, change)
			used[len(before)-1] = true
			continue
		}
		item := before[index]
		used[index] = true
		if _, provided := change["source"]; service && provided && draftString(change, "source") != draftString(item, "source") {
			for _, key := range []string{"git", "template_id", "variables", "chart_repo", "chart_name", "chart_version", "values_git", "template_fingerprint"} {
				delete(item, key)
			}
		}
		if _, provided := change["template_id"]; provided && draftString(change, "template_id") != draftString(item, "template_id") {
			delete(item, "variables")
			delete(item, "template_fingerprint")
		}
		if _, provided := change["targets"]; !service && provided {
			delete(item, "service_name")
			delete(item, "service_module")
		}
		mergeDraftObject(item, change)
	}
	return before, nil
}

func draftString(item map[string]json.RawMessage, key string) string {
	var value string
	json.Unmarshal(item[key], &value)
	return value
}

func mergeDraftObject(base, patch map[string]json.RawMessage) {
	for key, raw := range patch {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			delete(base, key)
			continue
		}
		var old, changes map[string]json.RawMessage
		if json.Unmarshal(base[key], &old) == nil && old != nil && json.Unmarshal(raw, &changes) == nil && changes != nil {
			mergeDraftObject(old, changes)
			base[key] = common.JSON(old)
		} else {
			base[key] = raw
		}
	}
}
