package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
	userclient "github.com/koderover/zadig/v2/pkg/shared/client/user"
	"github.com/koderover/zadig/v2/pkg/types"
)

func (s *AgentService) Regenerate(ctx context.Context, user, authorization, id, requestID string, cfg *types.AIAssistantRuntime) (*models.Run, error) {
	cutoff := time.Now().UTC().AddDate(0, 0, -cfg.HistoryRetentionDays)
	source, err := s.Store.GetRun(ctx, user, id, cutoff)
	if err != nil {
		return nil, err
	}

	if !source.AnswerAvailable {
		return nil, common.ErrRequestConflict
	}

	if source.SkillExecutionID != nil {
		root, err := s.Store.GetRunReference(ctx, user, *source.SkillExecutionID, cutoff)
		if err != nil || root.ConversationID != source.ConversationID {
			return nil, common.ErrNotFound
		}
	}

	origin := source.ID
	if source.QuestionSourceRunID != nil {
		origin = *source.QuestionSourceRunID
	}

	original, err := s.Store.GetRunReference(ctx, user, origin, cutoff)
	if err != nil {
		return nil, err
	}

	if original.ConversationID != source.ConversationID {
		return nil, common.ErrNotFound
	}

	question, err := s.Store.UserQuestion(ctx, user, original)
	if err != nil {
		return nil, err
	}

	if err := s.authorizeRegeneration(ctx, user, authorization, source, cutoff); err != nil {
		return nil, err
	}

	req := models.RunRequest{
		RequestID:      requestID,
		Message:        question,
		Context:        source.Context,
		RegenerateFrom: source,
	}
	if source.SkillExecutionID != nil {
		req.SkillExecutionID = *source.SkillExecutionID
	}

	return s.Start(ctx, user, source.ConversationID, authorization, req, cfg)
}

func (s *AgentService) authorizeRegeneration(ctx context.Context, user, authorization string, source *models.Run, cutoff time.Time) error {
	metadata, err := s.Store.ContextScopes(ctx, user, source.ConversationID, cutoff, []string{source.ID})
	if err != nil {
		return err
	}

	if len(metadata) != 1 {
		return common.ErrNotFound
	}

	scopes := []models.ResourceScope{}
	for _, scope := range metadata[0].Scopes {
		if scope.Catalog != "" {
			continue
		}

		if scope.ProjectKey == "" && scope.SystemAction == "" {
			return common.ErrRequestConflict
		}

		scopes = append(scopes, scope)
	}

	if len(source.Plan) == 0 {
		return s.Platform.authorizeScopes(ctx, authorization, scopes)
	}

	var plan models.OperationPlan
	if json.Unmarshal(source.Plan, &plan) != nil {
		return common.ErrRequestConflict
	}

	pristine := source.PlanStatus != nil &&
		(*source.PlanStatus == "pending_confirmation" || *source.PlanStatus == "awaiting_input" || *source.PlanStatus == "cancelled" ||
			*source.PlanStatus == "failed")
	for _, item := range plan.Items {
		if item.Status == "succeeded" || item.Status == "unknown" || item.Status == "submitting" {
			pristine = false
		}
	}

	newProjects := map[string]bool{}
	if pristine {
		if source.SkillID == "project_onboarding" && plan.Draft != nil {
			newProjects[plan.Draft.ProjectKey] = true
		}

		for _, item := range plan.Items {
			if item.Action == "create_project" {
				newProjects[item.ProjectKey] = true
			}
		}
	}

	if plan.Draft != nil && source.SkillID == "service_onboarding" && plan.Draft.ProjectKey != "" {
		scopes = append(scopes, models.ResourceScope{PageContext: models.PageContext{ProjectKey: plan.Draft.ProjectKey}})
	}

	if len(newProjects) > 0 {
		raw, err := s.Platform.business(ctx, authorization, http.MethodGet, "/api/v1/authorization/auth-info", url.Values{"uid": {user}}, nil)
		if err != nil {
			return err
		}

		var permissions userclient.AuthorizedResources
		if json.Unmarshal(raw, &permissions) != nil {
			return common.ErrRequestConflict
		}

		if !permissions.IsSystemAdmin &&
			(permissions.SystemActions == nil || permissions.SystemActions.Project == nil || !permissions.SystemActions.Project.Create) {
			return &PlatformError{Status: http.StatusForbidden}
		}
	}

	checked := map[string]bool{}
	for _, item := range plan.Items {
		if item.Action == "restart_service" || item.Action == "rollback_environment" {
			var repair models.RepairInput
			if json.Unmarshal(item.Params, &repair) != nil {
				return common.ErrRequestConflict
			}

			scopes = append(scopes, models.ResourceScope{PageContext: models.PageContext{
				ProjectKey: repair.Target.ProjectKey, EnvName: repair.Target.EnvName, Production: repair.Target.Production,
			}})

			continue
		}

		if checked[item.ProjectKey] || newProjects[item.ProjectKey] {
			continue
		}

		scopes = append(scopes, models.ResourceScope{PageContext: models.PageContext{ProjectKey: item.ProjectKey}})

		checked[item.ProjectKey] = true
	}

	return s.Platform.authorizeScopes(ctx, authorization, scopes)
}

type savedOperationInput struct {
	draftOnly     bool
	StartNew      bool `json:"start_new,omitempty" jsonschema:"description=仅当用户明确开始与待补充或待确认清单无关的新任务时设为 true"`
	VerifyRestart bool `json:"verify_restart,omitempty" jsonschema:"description=用户询问上次重启是否失败或明确要求再次重启时设为 true，核实原重启记录"`
}

func (s *AgentService) readSavedOperation(ctx context.Context, args savedOperationInput) (any, error) {
	e, ok := ctx.Value(executionKey{}).(*execution)
	if !ok {
		return nil, fmt.Errorf("运行上下文缺失")
	}
	if args.StartNew {
		if e.RegenerateFrom != nil || (e.RootID != "" && e.RootID != e.Run.ID) {
			return nil, common.ErrRequestConflict
		}
		e.CheckedOnboarding = true
		e.PendingOnboarding = false
		if e.Run != nil {
			e.Run.RepliedCardRunID = ""
		}
		return map[string]string{"status": "new_task"}, nil
	}

	var r *models.Run
	var err error
	if e.RegenerateFrom != nil {
		r, err = s.Store.GetRun(ctx, e.User, e.RegenerateFrom.ID, e.Cutoff)
	} else if e.Run.RepliedCardRunID != "" {
		r, err = s.readCardReplySource(ctx, e)
		if errors.Is(err, common.ErrNotFound) {
			e.Run.RepliedCardRunID = ""
		}
	} else {
		if e.RootID == "" || e.RootID == e.Run.ID {
			r, err = s.Store.LatestSavedSkillRun(ctx, e.User, e.Run.ConversationID, e.Cutoff, e.Run.CreatedAt)
		} else {
			r, err = s.Store.SavedSkillRun(ctx, e.User, e.Run.ConversationID, e.RootID, e.Cutoff)
		}
	}

	if err != nil {
		return nil, err
	}

	if err := s.authorizeRegeneration(ctx, e.User, e.Authorization, r, e.Cutoff); err != nil {
		return nil, err
	}

	e.Run.RepliedCardRunID = ""
	var publicPlan models.OperationPlan
	if err := json.Unmarshal(r.Plan, &publicPlan); err != nil {
		return nil, common.ErrRequestConflict
	}
	restart := len(publicPlan.Items) == 1 && publicPlan.Items[0].Action == "restart_service"
	if args.VerifyRestart && e.RegenerateFrom == nil && restart && r.Status == "unknown" {
		r, err = s.Reconcile(ctx, e.User, e.Authorization, r.ID, r.PlanVersion, e.Cutoff)
		if err != nil {
			return nil, err
		}
		publicPlan = models.OperationPlan{}
		if err := json.Unmarshal(r.Plan, &publicPlan); err != nil {
			return nil, common.ErrRequestConflict
		}
	}

	continuable := r.SkillStatus != nil && (*r.SkillStatus == "awaiting_input" || *r.SkillStatus == "pending_confirmation")
	if e.RegenerateFrom == nil {
		if continuable {
			if e.SkillID != "" && (e.SkillID != r.SkillID || e.RootID != *r.SkillExecutionID) {
				return nil, common.ErrRequestConflict
			}
			e.RootID = *r.SkillExecutionID
			e.ContinuingSkill = r.SkillID
			if _, err := s.skillExecution(ctx, r.SkillID); err != nil {
				return nil, err
			}
			e.SkillInput = publicPlan.Input
			if models.IsOnboardingSkill(r.SkillID) {
				e.OnboardingDraft = publicPlan.Draft
				e.OnboardingChecks = publicPlan.DraftChecks
			}
		}

		metadata, err := s.Store.ContextScopes(ctx, e.User, r.ConversationID, e.Cutoff, []string{r.ID})
		if err != nil {
			return nil, err
		}

		for _, source := range metadata {
			for _, scope := range source.Scopes {
				if scope.SystemAction != "" {
					err = s.Store.RecordSystemScope(ctx, e.User, e.Run.ID, scope.SystemAction)
					e.Run.Context = models.PageContext{PageType: "efficiency"}
				} else if scope.ProjectAction != "" || scope.Catalog != "" {
					err = s.Store.RecordResourceScope(ctx, e.User, e.Run.ID, scope)
				} else {
					err = s.recordScope(ctx, e, scope.PageContext)
				}

				if err != nil {
					return nil, err
				}
			}
		}

		if err := s.Store.RecordCatalogScope(ctx, e.User, e.Run.ID, "saved_operation"); err != nil {
			return nil, err
		}

		if continuable {
			e.Outcome = "awaiting_input"
		}
	} else {
		e.EvidenceRead.Store(true)
	}

	if args.draftOnly {
		e.PendingOnboarding = false
		redacted := (models.OperationPlan{Draft: publicPlan.Draft}).Redacted()
		data := common.JSON(map[string]any{"draft": redacted.Draft, "missing_fields": publicPlan.MissingFields})
		if redacted.Draft == nil || len(data) > 64<<10 {
			// The authoritative draft is still available to the onboarding tool.
			return nil, nil
		}
		return safeJSON(data)
	}

	value, err := safeJSON(common.JSON(map[string]any{
		"run_id":       r.ID,
		"status":       r.Status,
		"plan_status":  r.PlanStatus,
		"skill_status": r.SkillStatus,
		"can_continue": continuable,
		"plan":         publicPlan.Redacted(),
		"read_only":    true,
	}))
	if err != nil {
		return nil, err
	}
	e.PendingOnboarding = false

	return value, nil
}

func regenerationTool(name, skill string) bool {
	switch skill {
	case "workflow_diagnosis":
		return name == "workflow_diagnosis" || name == "workflow_log_window"
	case "service_diagnosis":
		return name == "service_diagnosis"
	case "environment_inspection":
		return name == "environment_inspection" || name == "environment_inspection_history" || name == "environment_service_evidence"
	case "efficiency_diagnosis":
		return name == "efficiency_diagnosis"
	case "project_onboarding", "service_onboarding":
		return name == "read_saved_operation"
	}

	return false
}
