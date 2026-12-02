package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
	"github.com/koderover/zadig/v2/pkg/types"
)

func TestProjectCardClearsDeploymentsWithoutDiscardingOtherDraftValues(t *testing.T) {
	draft := &models.OnboardingInput{
		ProjectKey: "demo", ProjectName: "Demo", ProjectType: "k8s",
		Services:    []models.ServiceInput{{Name: "api", Source: "yaml_git"}},
		Environment: &models.EnvironmentInput{Name: "dev", Services: []string{"api"}},
	}
	source := &models.Run{Plan: common.JSON(models.OperationPlan{Draft: draft})}
	patch, err := onboardingCardPatch(source, map[string]any{"environment.choice": "empty"})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := mergeOnboardingDraft(draft, patch)
	if err != nil || saved.Environment == nil || saved.Environment.Name != "dev" || len(saved.Environment.Services) != 0 || saved.ProjectKey != "demo" || len(saved.Services) != 1 {
		t.Fatalf("incorrect merged draft: %#v, %v", saved, err)
	}
	if _, err := onboardingCardPatch(source, map[string]any{"environment.choice": "deploy"}); err == nil {
		t.Fatal("a deployment choice without selected services was accepted")
	}
}

func TestProjectCardFallbackAsksForAllMissingFields(t *testing.T) {
	service := &AgentService{}
	e := &execution{}
	draft := models.OnboardingInput{
		ProjectKey: "demo", ProjectName: "Demo", ProjectType: "k8s", SkipEnvironment: true,
		Services: []models.ServiceInput{{Name: "api", Source: "yaml_template"}},
	}
	service.presentProjectDraft(context.Background(), e, draft, []string{"构建模板", "服务模板"})
	if !strings.Contains(e.UIFallback, "\n- 构建模板\n- 服务模板") {
		t.Fatalf("fallback should include both missing fields: %q", e.UIFallback)
	}
}

func TestInvalidProjectKeyIsRejectedBeforeCreatingContinuation(t *testing.T) {
	store, mock := mockStore(t)
	mock.ExpectQuery("SELECT r.id,r.request_hash,r.created_at").WithArgs("user", "submit", "user").
		WillReturnRows(sqlmock.NewRows([]string{"id", "request_hash", "created_at"}))
	req := models.RunRequest{RequestID: "submit", Message: "项目标识", UIContinuation: &models.UIContinuation{
		Card: models.UICard{
			ID: "card", SchemaVersion: 1, Title: "项目标识", Type: "question", Status: "pending", Revision: 2, DraftFields: true,
			Data:    common.JSON(models.UIData{Questions: []models.UIQuestion{{ID: "project_key", Title: "项目标识", Type: "text", Required: true}}}),
			Actions: []models.UIAction{{ID: "submit", Label: "提交", Type: "submit"}},
		},
		SourceRun: &models.Run{Plan: common.JSON(models.OperationPlan{Draft: &models.OnboardingInput{}})},
		Revision:  2, ActionID: "submit", Values: map[string]any{"project_key": "Demo/QA"},
	}}
	service := &AgentService{Store: store}
	cfg := &types.AIAssistantRuntime{AIAssistantConfig: types.AIAssistantConfig{Enabled: true, HistoryRetentionDays: 90}}
	if _, err := service.Start(context.Background(), "user", "conversation-1", "", req, cfg); !errors.Is(err, common.ErrInvalidRequest) || !strings.Contains(err.Error(), "项目标识") {
		t.Fatalf("wanted a field validation error before opening a run transaction, got %v", err)
	}
}

func TestProjectCardCollectsTemplateEnvironmentAndBuildInOneSubmission(t *testing.T) {
	for _, projectType := range []string{"k8s", "helm"} {
		t.Run(projectType, func(t *testing.T) {
			draft := &models.OnboardingInput{}
			card := models.UICard{
				SchemaVersion: 1, Type: "form", Title: "项目初始化", Status: "pending",
				Data: common.JSON(models.UIData{Fields: projectCardFields(*draft, map[string][]models.UIOption{
					"codehosts": {{Label: "GitLab", Value: "1"}},
				})}),
				Actions: []models.UIAction{{ID: "submit", Type: "submit", Label: "提交"}},
			}
			values := map[string]any{
				"project_name": "Demo", "project_key": "demo", "project_type": projectType,
				"service_names": "api\nweb", "services.source": "template", "services.template": "general",
				"environment.choice": "deploy_all", "environment.name": "dev", "environment.namespace": "使用系统建议值",
				"environment.cluster_id": "本地集群", "environment.registry_id": "系统默认",
				"build.choice": "template", "build.0.template_id": "general", "build.0.codehost_id": "1",
				"build.0.owner": "team", "build.0.repo": "app", "build.0.branch": "main",
			}
			if err := common.ValidateUIValues(card, "submit", values); err != nil {
				t.Fatalf("complete submission rejected: %v", err)
			}
			source := &models.Run{Plan: common.JSON(models.OperationPlan{Draft: draft})}
			patch, err := onboardingCardPatch(source, values)
			if err != nil {
				t.Fatal(err)
			}
			saved, err := mergeOnboardingDraft(draft, patch)
			if err != nil {
				t.Fatal(err)
			}
			wantSource := "yaml_template"
			if projectType == "helm" {
				wantSource = "helm_template"
			}
			if len(saved.Services) != 2 || saved.Services[0].Source != wantSource || saved.Services[1].TemplateID != "general" ||
				saved.Environment == nil || strings.Join(saved.Environment.Services, ",") != "api,web" ||
				saved.Environment.Namespace != "" || suggestedOnboardingNamespace(saved) != "demo-env-dev" ||
				len(saved.Builds) != 1 || len(saved.Builds[0].Repositories) != 1 || saved.Builds[0].Repositories[0].Branch != "main" {
				t.Fatalf("incomplete draft: %#v", saved)
			}
			values["environment.choice"] = "skip"
			values["build.choice"] = "skip"
			values["services.source"] = "individual"
			// The current portal shows all fields and may keep values entered before the choice changed.
			if err := common.ValidateUIValues(card, "submit", values); err != nil {
				t.Fatalf("the current form should accept a changed choice: %v", err)
			}
			patch, err = onboardingCardPatch(source, values)
			if err != nil {
				t.Fatal(err)
			}
			if !patch.SkipEnvironment || patch.Environment != nil || patch.Builds == nil || len(patch.Builds) != 0 || patch.Services[0].TemplateID != "" {
				t.Fatalf("inapplicable values survived the changed choices: %#v", patch)
			}
			for key := range values {
				if strings.HasPrefix(key, "environment.") && key != "environment.choice" ||
					strings.HasPrefix(key, "build.") && key != "build.choice" || key == "services.template" {
					delete(values, key)
				}
			}
			if err := common.ValidateUIValues(card, "submit", values); err != nil {
				t.Fatalf("skipping should work without optional fields: %v", err)
			}
		})
	}
}

func TestProjectCardNamespaceDefaultsAndCustomValidation(t *testing.T) {
	for _, tc := range []struct {
		name, input, previous, want string
		invalid                     bool
	}{
		{name: "blank", want: "demo-env-dev"},
		{name: "suggested value clears override", input: " 使用系统建议值 ", previous: "old-dev", want: "demo-env-dev"},
		{name: "system default", input: "系统默认值", want: "demo-env-dev"},
		{name: "custom", input: "custom-dev", want: "custom-dev"},
		{name: "Chinese custom name", input: "开发环境", invalid: true},
		{name: "invalid Kubernetes name", input: "dev_team", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft := &models.OnboardingInput{ProjectKey: "demo", Environment: &models.EnvironmentInput{Name: "dev", Namespace: tc.previous}}
			source := &models.Run{Plan: common.JSON(models.OperationPlan{Draft: draft})}
			patch, err := onboardingCardPatch(source, map[string]any{"environment.namespace": tc.input})
			if tc.invalid {
				if !errors.Is(err, common.ErrInvalidRequest) || !strings.Contains(err.Error(), "Kubernetes namespace") {
					t.Fatalf("want namespace validation error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			saved, err := mergeOnboardingDraft(draft, patch)
			if err != nil {
				t.Fatal(err)
			}
			got := saved.Environment.Namespace
			if got == "" {
				got = suggestedOnboardingNamespace(saved)
			}
			if got != tc.want {
				t.Fatalf("namespace = %q, want %q", got, tc.want)
			}
		})
	}
}
