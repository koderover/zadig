package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
	"github.com/koderover/zadig/v2/pkg/types"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestEfficiencyProjectPickerPreservesDraftAndRunsReport(t *testing.T) {
	store, mock := mockStore(t)
	source := reportExecution("efficiency_diagnosis")
	source.UICardsEnabled, source.Run.SkillID = true, source.SkillID
	events := make(chan StreamEvent, 1)
	next := reportExecution(source.SkillID)
	next.Run.ID, next.RootID = "next", source.Run.ID
	source.Run.Context = models.PageContext{ProjectKey: "page-project"}
	requested := models.EfficiencyDiagnosisInput{StartTime: source.Run.CreatedAt.AddDate(0, 0, -30).Unix(), EndTime: source.Run.CreatedAt.Unix(), Question: "分析交付瓶颈"}
	posts := 0
	s := &AgentService{
		Store:  store,
		active: map[string]*activeRun{source.Run.ID: {subscribers: map[chan StreamEvent]struct{}{events: {}}}},
		Platform: testPlatform(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/authorization/auth-info":
				w.Write([]byte(`{"project_auth_info":{"demo":{},"second":{}},"system_actions":{"data_center":{"ViewInsight":true}}}`))
			case "/api/v1/picket/projects":
				w.Write([]byte(`[{"project_name":"demo"},{"project_name":"second"},{"project_name":"revoked"}]`))
			case "/api/stat/v2/ai/analysis":
				posts++
				var body struct {
					models.EfficiencyDiagnosisInput
					Prompt string `json:"prompt"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.Join(body.Projects, ",") != "demo,second" ||
					body.StartTime != requested.StartTime || body.EndTime != requested.EndTime || body.Prompt != requested.Question || r.Method != http.MethodPost {
					t.Errorf("wrong report target or dates: %+v, %v", body, err)
				}
				w.Write([]byte(`{"answer":"发布耗时较长"}`))
			default:
				t.Errorf("unexpected call %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}),
	}
	expectReportScope(mock, true)
	expectSkillInputSave(mock, source, "awaiting_input")
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT user_id FROM ai_conversation").WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow("user"))
	mock.ExpectQuery("SELECT status FROM ai_run").WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("running"))
	mock.ExpectQuery("SELECT EXISTS").WillReturnRows(sqlmock.NewRows([]string{"pending_confirmation"}).AddRow(false))
	mock.ExpectQuery("SELECT payload FROM ai_ui_card").WillReturnRows(sqlmock.NewRows([]string{"payload"}))
	mock.ExpectQuery("SELECT COUNT").WillReturnRows(sqlmock.NewRows([]string{"count", "pending"}).AddRow(0, 0))
	mock.ExpectExec("INSERT INTO ai_ui_card").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if _, err := s.diagnoseEfficiency(context.WithValue(context.Background(), executionKey{}, source), requested); err != nil {
		t.Fatal(err)
	}
	var card models.UICard
	select {
	case event := <-events:
		card = *event.Data.(*models.UICard)
	default:
		t.Fatal("expected the project picker after saving the draft")
	}
	data, err := common.UIDataOf(card)
	if err != nil || !card.DraftFields || card.Type != "resource_selector" || len(data.Fields) != 1 ||
		data.Fields[0].ResourceType != "project" || !data.Fields[0].Multiple || !data.Fields[0].Required || posts != 0 {
		t.Fatalf("unexpected project picker: %+v, %v", data, err)
	}
	card.Status = "pending"
	source.Run.Plan = common.JSON(models.OperationPlan{Input: source.SkillInput})
	u := &models.UIContinuation{Card: card, SourceRun: source.Run, Revision: card.Revision, ActionID: "submit",
		Values: map[string]any{}}
	tooMany := make([]any, maxEfficiencyProjects+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"project_key": "demo"}
	}
	u.Values["project_list"] = tooMany
	if err := s.prepareUICardRun(context.Background(), source.Authorization, u); !errors.Is(err, common.ErrInvalidRequest) {
		t.Fatalf("too many selections should be rejected: %v", err)
	}
	u.Values["project_list"] = []any{map[string]any{"project_key": "revoked"}}
	if err := s.prepareUICardRun(context.Background(), source.Authorization, u); err == nil {
		t.Fatal("unauthorized projects must not be accepted")
	}
	u.Values["project_list"] = []any{map[string]any{"project_key": "demo"}, map[string]any{"project_key": "second"}}
	if err := s.prepareUICardRun(context.Background(), source.Authorization, u); err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT id,context,resource_scopes FROM ai_run").
		WillReturnRows(sqlmock.NewRows([]string{"id", "context", "scopes"}).AddRow("run", "{}", `[{"system_action":"efficiency_over"}]`))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT resource_scopes FROM ai_run").WithArgs("next", "user").WillReturnRows(sqlmock.NewRows([]string{"scopes"}).AddRow("[]"))
	mock.ExpectExec("UPDATE ai_run SET context=.*resource_scopes=").WithArgs(sqlmock.AnyArg(), reportScopeArgument{true}, "next", "user").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	expectSkillInputSave(mock, next, nil)
	next.UIContinuation = u
	req := &model.Request{Messages: []model.Message{model.NewUserMessage("提交")}}
	if _, err := s.prepareUIModelRequest(context.WithValue(context.Background(), executionKey{}, next), next, req); err != nil {
		t.Fatal(err)
	}
	if posts != 1 || !next.EvidenceRead.Load() || !strings.Contains(req.Messages[len(req.Messages)-1].Content, "发布耗时较长") {
		t.Fatalf("expected one report for the selected projects, got %d: %+v", posts, req.Messages)
	}
}

func TestUIOptionsApplyParentAndCurrentPermissions(t *testing.T) {
	store, mock := mockStore(t)
	now := time.Now().UTC()
	cutoff := now.Add(-time.Hour)
	expires := now.Add(time.Hour)
	card := models.UICard{
		SchemaVersion: 1, ID: "card", RunID: "run", ConversationID: "conversation", Type: "resource_selector", Title: "选择环境", ExpiresAt: &expires,
		Data: common.JSON(models.UIData{Fields: []models.UIField{
			{ID: "project", Label: "项目", ResourceType: "project", Required: true},
			{ID: "env", Label: "环境", ResourceType: "environment", ParentFieldID: "project", Required: true},
		}}),
	}
	expectCard := func() {
		mock.ExpectQuery("SELECT c.payload,c.status,c.revision").WithArgs("user", "user", cutoff, cutoff, "run", 51).WillReturnRows(
			sqlmock.NewRows([]string{"payload", "status", "revision", "draft_fields", "run_status", "submission_id", "action_id", "first_run", "attempt_run", "attempt_status", "selected", "latest"}).
				AddRow(string(common.JSON(card)), "pending", 2, false, "awaiting_input", nil, nil, nil, nil, "", nil, "run"))
		mock.ExpectQuery("SELECT id,context,resource_scopes FROM ai_run").WithArgs("user", "conversation", cutoff, "run").
			WillReturnRows(sqlmock.NewRows([]string{"id", "context", "scopes"}).AddRow("run", "{}", "[]"))
	}
	allowed := true
	environmentReads := 0
	platform := testPlatform(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/authorization/auth-info":
			if allowed {
				w.Write([]byte(`{"project_auth_info":{"demo":{"is_system_admin":true}}}`))
			} else {
				w.Write([]byte(`{}`))
			}
		case "/api/environment/environments":
			environmentReads++
			if r.URL.Query().Get("projectName") != "demo" {
				t.Error("child query did not use the selected project")
			}
			w.Write([]byte(`[{"env_name":"dev"},{"env_name":"qa"}]`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	service := &AgentService{Store: store, Platform: platform}
	ctx := context.Background()
	expectCard()
	options, _, err := service.UIResourceOptions(ctx, "user", token("user"), "run", "card", "env", "dev", "", nil, cutoff)
	if err != nil || len(options) != 0 || environmentReads != 0 {
		t.Fatalf("query without parent returned %v or called upstream: %v", options, err)
	}

	parents := map[string]any{"project": models.UIResource{ProjectKey: "demo"}}
	expectCard()
	options, _, err = service.UIResourceOptions(ctx, "user", token("user"), "run", "card", "env", "dev", "", parents, cutoff)
	if err != nil || len(options) != 1 || options[0].Resource.EnvName != "dev" || options[0].Resource.ProjectKey != "demo" {
		t.Fatalf("wrong scoped options: %v %v", options, err)
	}
	allowed = false
	expectCard()
	_, _, err = service.UIResourceOptions(ctx, "user", token("user"), "run", "card", "env", "", "", parents, cutoff)
	var denied *PlatformError
	if !errors.As(err, &denied) || denied.Status != http.StatusForbidden || environmentReads != 1 {
		t.Fatalf("revoked project had access: %v", err)
	}
}

func TestCardTextReplyRecoversChildDraftUsingRootStatus(t *testing.T) {
	store, mock := mockStore(t)
	now := time.Now().UTC()
	cutoff := now.Add(-time.Hour)
	plan := string(common.JSON(models.OperationPlan{Draft: &models.OnboardingInput{ProjectKey: "demo"}}))
	mock.ExpectQuery("SELECT r.id, r.request_id,").WithArgs("child", "user", "user", cutoff).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "request_id", "conversation_id", "status", "context", "created_at", "finished_at", "error",
			"input_tokens", "output_tokens", "skill_id", "skill_execution_id", "skill_status", "plan",
			"plan_version", "plan_status", "plan_expires_at", "answer_version", "question_source_run_id", "answer_available",
		}).AddRow("child", "request", "conversation", "awaiting_input", "{}", now, now, "", 0, 0, "project_onboarding", "root", nil, plan, 0, "awaiting_input", nil, 1, nil, false))
	mock.ExpectQuery("SELECT r.id,r.conversation_id,r.created_at").WithArgs("root", "user", "user", cutoff).
		WillReturnRows(sqlmock.NewRows([]string{"id", "conversation_id", "created_at", "skill_id", "skill_execution_id", "skill_status"}).
			AddRow("root", "conversation", now, "project_onboarding", "root", "awaiting_input"))
	service := &AgentService{Store: store}
	source, err := service.readCardReplySource(context.Background(), &execution{
		User: "user", Cutoff: cutoff, Run: &models.Run{ConversationID: "conversation", RepliedCardRunID: "child"},
	})
	if err != nil || source.ID != "child" || source.SkillStatus == nil || *source.SkillStatus != "awaiting_input" {
		t.Fatalf("text reply could not continue the child draft: %#v, %v", source, err)
	}
}

func TestCardTextReplyRecoversOnboardingDraftBehindLegacyCard(t *testing.T) {
	store, mock := mockStore(t)
	now := time.Now().UTC()
	cutoff := now.Add(-time.Hour)
	runRows := func(id, skill string, root, plan any) *sqlmock.Rows {
		return sqlmock.NewRows([]string{
			"id", "request_id", "conversation_id", "status", "context", "created_at", "finished_at", "error",
			"input_tokens", "output_tokens", "skill_id", "skill_execution_id", "skill_status", "plan",
			"plan_version", "plan_status", "plan_expires_at", "answer_version", "question_source_run_id", "answer_available",
		}).AddRow(id, "request", "conversation", "awaiting_input", "{}", now, now, "", 0, 0, skill, root, nil, plan, 0, nil, nil, 1, nil, false)
	}
	mock.ExpectQuery("SELECT r.id, r.request_id,").WithArgs("legacy-card-run", "user", "user", cutoff).
		WillReturnRows(runRows("legacy-card-run", "", nil, nil))
	mock.ExpectQuery("SELECT r.id FROM ai_run r JOIN ai_conversation").WithArgs("user", "user", "conversation", cutoff, now).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("saved"))
	plan := common.JSON(models.OperationPlan{Draft: &models.OnboardingInput{
		ProjectKey: "demo", Environment: &models.EnvironmentInput{Name: "dev"},
	}})
	mock.ExpectQuery("SELECT r.id, r.request_id,").WithArgs("saved", "user", "user", cutoff).
		WillReturnRows(runRows("saved", "project_onboarding", "root", []byte(plan)))
	mock.ExpectQuery("SELECT r.id,r.conversation_id,r.created_at").WithArgs("root", "user", "user", cutoff).
		WillReturnRows(sqlmock.NewRows([]string{"id", "conversation_id", "created_at", "skill_id", "skill_execution_id", "skill_status"}).
			AddRow("root", "conversation", now, "project_onboarding", "root", "awaiting_input"))

	service := &AgentService{Store: store}
	source, err := service.readCardReplySource(context.Background(), &execution{
		User: "user", Cutoff: cutoff, Run: &models.Run{ConversationID: "conversation", RepliedCardRunID: "legacy-card-run"},
	})
	if err != nil || source.ID != "saved" || source.SkillStatus == nil || *source.SkillStatus != "awaiting_input" ||
		!strings.Contains(string(source.Plan), `"name":"dev"`) {
		t.Fatalf("text reply should recover the previous onboarding draft: %+v, %v", source, err)
	}
}

func TestResourceSubmissionLoadsEachFieldAndPermissionsOnce(t *testing.T) {
	counts := map[string]int{}
	service := &AgentService{Platform: testPlatform(t, func(w http.ResponseWriter, r *http.Request) {
		counts[r.URL.Path]++
		switch r.URL.Path {
		case "/api/v1/authorization/auth-info":
			w.Write([]byte(`{"project_auth_info":{"demo":{"is_system_admin":true}}}`))
		case "/api/v1/picket/projects":
			w.Write([]byte(`[{"project_name":"demo"}]`))
		case "/api/environment/environments":
			w.Write([]byte(`[{"env_name":"dev"},{"env_name":"qa"}]`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	u := models.UIContinuation{
		Card: models.UICard{
			SchemaVersion: 1, Type: "resource_selector", Title: "选择环境", Status: "pending", Revision: 2,
			Actions: []models.UIAction{{ID: "submit", Label: "提交", Type: "submit"}},
			Data: common.JSON(models.UIData{Fields: []models.UIField{
				{ID: "project", Label: "项目", ResourceType: "project", Required: true},
				{ID: "env", Label: "环境", ResourceType: "environment", Required: true, Multiple: true, ParentFieldID: "project"},
				{ID: "optional", Label: "其他环境", ResourceType: "environment", ParentFieldID: "project"},
			}}),
		},
		Revision: 2, ActionID: "submit", Values: map[string]any{
			"project": map[string]any{"project_key": "demo"},
			"env": []any{
				map[string]any{"project_key": "demo", "env_name": "dev"},
				map[string]any{"project_key": "demo", "env_name": "qa"},
			},
			"optional": nil,
		},
	}
	if err := service.prepareUICardRun(context.Background(), token("user"), &u); err != nil {
		t.Fatal(err)
	}
	if _, exists := u.Values["optional"]; exists || len(u.ResourceScopes) != 3 {
		t.Fatalf("expected only three actual choices, got values=%v scopes=%v", u.Values, u.ResourceScopes)
	}
	if len(counts) != 3 {
		t.Fatalf("unexpected upstream requests: %v", counts)
	}
	for path, calls := range counts {
		if calls != 1 {
			t.Errorf("%s called %d times, want 1", path, calls)
		}
	}
}

func TestLegacyEmptyResourceValuesKeepSubmittedCardVisible(t *testing.T) {
	store, mock := mockStore(t)
	cutoff := time.Now().Add(-time.Hour)
	mock.ExpectQuery("SELECT id,context,resource_scopes FROM ai_run").WithArgs("user", "conversation", cutoff, "run").
		WillReturnRows(sqlmock.NewRows([]string{"id", "context", "scopes"}).AddRow("run", "{}", "[]"))
	service := &AgentService{Store: store}
	cards, err := service.FilterUICards(context.Background(), "user", "", []models.UICard{{
		ID: "card", RunID: "run", ConversationID: "conversation", Type: "resource_selector", Status: "submitted",
		Submission:      &models.UISubmissionResult{SubmissionID: "submission"},
		SubmittedValues: map[string]any{"unset": nil, "empty": "", "empty_list": []any{}},
	}}, cutoff)
	if err != nil || len(cards) != 1 || cards[0].Submission == nil {
		t.Fatalf("card hidden by empty selections: %v %v", cards, err)
	}
}

func TestAuthorizedUICardsShowSubmittedValuesAndHideRevokedResources(t *testing.T) {
	store, mock := mockStore(t)
	cutoff := time.Now().Add(-time.Hour)
	rows := sqlmock.NewRows([]string{"payload", "status", "revision", "draft_fields", "run_status", "submission_id", "action_id", "first_run", "attempt_run", "attempt_status", "submitted", "latest"})
	for _, test := range []struct {
		id, cardType, values string
	}{
		{"form", "form", `{"enabled":false,"attempts":0,"services":[],"note":"token=hidden-value"}`},
		{"question", "question", `{"workflow":"release"}`},
		{"allowed", "resource_selector", `{"project":{"project_key":"demo"}}`},
		{"revoked", "resource_selector", `{"project":{"project_key":"revoked-project"}}`},
	} {
		card := models.UICard{ID: test.id, RunID: "run", ConversationID: "conversation", Type: test.cardType}
		rows.AddRow(string(common.JSON(card)), "submitted", 3, false, "awaiting_input", "sub-"+test.id, "submit", "first", "next", "completed", test.values, "next")
	}
	mock.ExpectQuery("SELECT c.payload,c.status,c.revision").WithArgs("user", "user", cutoff, cutoff, "run", 51).WillReturnRows(rows)
	mock.ExpectQuery("SELECT id,context,resource_scopes FROM ai_run").WithArgs("user", "conversation", cutoff, "run").
		WillReturnRows(sqlmock.NewRows([]string{"id", "context", "scopes"}).AddRow("run", "{}", "[]"))
	service := &AgentService{Store: store, Platform: testPlatform(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/authorization/auth-info" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Write([]byte(`{"project_auth_info":{"demo":{}}}`))
	})}
	cards, err := service.AuthorizedUICards(context.Background(), "user", token("user"), "run", cutoff)
	if err != nil || len(cards) != 3 {
		t.Fatalf("expected three authorized submitted cards, got %#v, %v", cards, err)
	}
	for i, expected := range []string{
		`"values":{"attempts":0,"enabled":false,"note":"token=[已隐藏]","services":[]}`,
		`"values":{"workflow":"release"}`,
		`"values":{"project":{"project_key":"demo"}}`,
	} {
		wire := string(common.JSON(cards[i]))
		if !strings.Contains(wire, expected) || strings.Contains(wire, "hidden-value") {
			t.Errorf("expected %s in authorized card, got %s", expected, wire)
		}
	}
}

func TestCardSubmissionReplayOnlyLooksUpRequestOnce(t *testing.T) {
	store, mock := mockStore(t)
	now := time.Now().UTC()
	cutoff := now.Add(-time.Hour)
	card := models.UICard{ID: "card", RunID: "source", ConversationID: "conversation-1", Title: "补参", Status: "submitted", Revision: 3}
	req := models.UISubmissionRequest{RequestID: "req-1", ActionID: "submit", Revision: 2, Values: map[string]any{}}
	fingerprint := common.RequestFingerprint(card.ConversationID, models.RunRequest{
		RequestID: req.RequestID, Message: card.Title,
		UIContinuation: &models.UIContinuation{Card: card, Hash: submissionHash(req)},
	})
	mock.ExpectQuery("SELECT r.id, r.request_id,").WithArgs("source", "user", "user", cutoff).WillReturnRows(runRows("source", now))
	mock.ExpectQuery("SELECT r.id,r.request_hash,r.created_at").WithArgs("user", "req-1", "user").
		WillReturnRows(sqlmock.NewRows([]string{"id", "request_hash", "created_at"}).AddRow("existing", fingerprint, now))
	mock.ExpectQuery("SELECT r.id, r.request_id,").WithArgs("existing", "user", "user", sqlmock.AnyArg()).WillReturnRows(runRows("existing", now))
	mock.ExpectQuery("SELECT c.payload,c.status,c.revision").WithArgs("user", "user", cutoff, cutoff, "source", 51).
		WillReturnRows(sqlmock.NewRows([]string{"payload", "status", "revision", "draft_fields", "run_status", "submission_id", "action_id", "first_run", "attempt_run", "attempt_status", "selected", "latest"}).
			AddRow(string(common.JSON(card)), "submitted", 3, false, "awaiting_input", "submission", "submit", "existing", "existing", "running", nil, "existing"))
	mock.ExpectQuery("SELECT id,context,resource_scopes FROM ai_run").WithArgs("user", "conversation-1", cutoff, "source").
		WillReturnRows(sqlmock.NewRows([]string{"id", "context", "scopes"}).AddRow("source", "{}", "[]"))
	service := &AgentService{Store: store}
	cfg := &types.AIAssistantRuntime{AIAssistantConfig: types.AIAssistantConfig{HistoryRetentionDays: 90}}
	result, err := service.startUICardRun(context.Background(), "user", "", card, req, "", cfg, cutoff)
	if err != nil || result == nil || result.CurrentAttemptRunID != "existing" {
		t.Fatalf("replay should return the committed run from a single lookup: %v, %v", result, err)
	}
}
