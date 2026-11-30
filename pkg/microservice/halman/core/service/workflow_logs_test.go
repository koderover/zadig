package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestWorkflowDiagnosisCardSavesDraftAndContinuesWithSubmittedFields(t *testing.T) {
	store, mock := mockStore(t)
	source := reportExecution("workflow_diagnosis")
	source.UICardsEnabled = true
	source.Run.Context = models.PageContext{}
	source.Run.SkillID = source.SkillID
	events := make(chan StreamEvent, 1)
	s := &AgentService{
		Store:  store,
		active: map[string]*activeRun{source.Run.ID: {subscribers: map[chan StreamEvent]struct{}{events: {}}}},
		Platform: testPlatform(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/workflow/v4/workflowtask/workflow/release/task/123" {
				t.Errorf("unexpected workflow target: %s", r.URL)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Write([]byte(`{"project_key":"yaml","workflow_key":"release","task_id":123,"status":"failed"}`))
		}),
	}
	expectSkillInputSave(mock, source, "awaiting_input")
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT user_id FROM ai_conversation").WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow("user"))
	mock.ExpectQuery("SELECT status FROM ai_run").WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("running"))
	mock.ExpectQuery("SELECT EXISTS").WillReturnRows(sqlmock.NewRows([]string{"pending_confirmation"}).AddRow(false))
	mock.ExpectQuery("SELECT payload FROM ai_ui_card").WillReturnRows(sqlmock.NewRows([]string{"payload"}))
	mock.ExpectQuery("SELECT COUNT").WillReturnRows(sqlmock.NewRows([]string{"count", "pending"}).AddRow(0, 0))
	mock.ExpectExec("INSERT INTO ai_ui_card").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if _, err := s.diagnoseWorkflow(context.WithValue(context.Background(), executionKey{}, source), models.WorkflowTarget{ProjectKey: "yaml"}); err != nil {
		t.Fatal(err)
	}
	var card models.UICard
	select {
	case event := <-events:
		card = *event.Data.(*models.UICard)
		if event.Type != "ui_card" || !source.UIPending || !card.DraftFields || card.Type != "form" {
			t.Fatalf("unexpected card event: %#v", event)
		}
	default:
		t.Fatal("saved workflow draft did not publish a card")
	}
	data, err := common.UIDataOf(card)
	if err != nil || len(data.Fields) != 2 || data.Fields[0].ID != "workflow_name" || data.Fields[1].ID != "task_id" || data.Fields[1].Type != "number" {
		t.Fatalf("expected a form for only the workflow and task number: %+v, %v", data, err)
	}

	source.Run.Plan = common.JSON(models.OperationPlan{Input: source.SkillInput})
	card.Status = "pending"
	u := &models.UIContinuation{Card: card, SourceRun: source.Run, Revision: card.Revision, ActionID: "submit",
		Values: map[string]any{"workflow_name": "release", "task_id": 123.5}}
	if err := s.prepareUICardRun(context.Background(), "", u); err == nil {
		t.Fatal("fractional task number was accepted")
	}
	u.Values["task_id"] = float64(123)
	if err := s.prepareUICardRun(context.Background(), "", u); err != nil {
		t.Fatal(err)
	}
	next := reportExecution("workflow_diagnosis")
	next.Run.ID, next.RootID, next.UIContinuation = "next", source.Run.ID, u
	next.Run.Context = models.PageContext{ProjectKey: "unrelated"}
	mock.ExpectQuery("SELECT id,context,resource_scopes FROM ai_run").
		WillReturnRows(sqlmock.NewRows([]string{"id", "context", "scopes"}).AddRow("run", "{}", "[]"))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT resource_scopes FROM ai_run").WillReturnRows(sqlmock.NewRows([]string{"scopes"}).AddRow("[]"))
	mock.ExpectExec("UPDATE ai_run SET context=.*resource_scopes=").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	expectSkillInputSave(mock, next, nil)
	req := &model.Request{Messages: []model.Message{model.NewUserMessage("提交")}}
	if _, err := s.prepareUIModelRequest(context.WithValue(context.Background(), executionKey{}, next), next, req); err != nil {
		t.Fatal(err)
	}
	if !next.EvidenceRead.Load() || !strings.Contains(req.Messages[len(req.Messages)-1].Content, `"status":"failed"`) {
		t.Fatalf("model did not receive evidence for the submitted workflow: %+v", req.Messages)
	}
}

func TestWorkflowDiagnosisCardFailureKeepsDraftAndAsksFirstMissingField(t *testing.T) {
	store, mock := mockStore(t)
	e := reportExecution("workflow_diagnosis")
	e.UICardsEnabled = true
	expectSkillInputSave(mock, e, "awaiting_input")
	mock.ExpectBegin().WillReturnError(context.DeadlineExceeded)

	s := &AgentService{Store: store}
	ctx := context.WithValue(context.Background(), executionKey{}, e)
	if _, err := s.diagnoseWorkflow(ctx, models.WorkflowTarget{}); err != nil {
		t.Fatal(err)
	}
	reply, err := s.prepareUIModelRequest(ctx, e, &model.Request{})
	if err != nil || reply == nil || reply.Choices[0].Message.Content != "请补充工作流。" || e.Outcome != "awaiting_input" || e.UIPending {
		t.Fatalf("expected a short text prompt with a saved draft, got %+v, %v", reply, err)
	}
}

func TestWorkflowDiagnosisSkipsJobsWithoutLogs(t *testing.T) {
	for _, jobName := range []string{"", "监控", "job-0-0-0-监控"} {
		t.Run(jobName, func(t *testing.T) {
			store, mock := mockStore(t)
			e := reportExecution("workflow_diagnosis")
			e.RootID = e.Run.ID
			e.Run.Context = models.PageContext{ProjectKey: "p", WorkflowName: "wf", TaskID: 128}
			logReads := 0
			platform := testPlatform(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/workflow/v4/workflowtask/workflow/wf/task/128":
					w.Write([]byte(`{
						"project_key":"p","workflow_key":"wf","task_id":128,"status":"failed",
						"stages":[{"name":"监控","jobs":[
							{"name":"job-0-0-0-监控","display_name":"监控","origin_name":"monitor","type":"grafana","status":"failed",
							 "spec":{"check_time":5,"check_mode":"trigger","alerts":[{"id":"alert-1","name":"High CPU","status":"abnormal","url":"https://grafana.example/hidden-secret"}],"grafana_token":"hidden-secret"}},
							{"name":"approval","type":"approval","status":"failed"},
							{"name":"notification","type":"notification","status":"failed"},
							{"name":"build","type":"zadig-build","status":"failed"}
						]}]
					}`))
				case "/api/logs/log/v4/workflow/wf/tasks/128/jobs/build":
					logReads++
					w.Write([]byte(`{"text":"build failed","total_lines":1}`))
				default:
					t.Fatalf("must not query logs for Grafana or approval jobs: %s", r.URL)
				}
			})
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT resource_scopes FROM ai_run").WithArgs("run", "user").WillReturnRows(sqlmock.NewRows([]string{"scopes"}).AddRow("[]"))
			mock.ExpectExec("UPDATE ai_run SET context=.*resource_scopes=").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "run", "user").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			expectSkillInputSave(mock, e, nil)
			s := &AgentService{Store: store, Platform: platform}
			value, err := s.diagnoseWorkflow(context.WithValue(context.Background(), executionKey{}, e), models.WorkflowTarget{JobName: jobName})
			if err != nil {
				t.Fatal(err)
			}
			result := value.(map[string]any)
			task := result["task"].(*workflowEvidence)
			grafana := task.Stages[0].Jobs[0]
			raw := string(grafana.Spec)
			if !e.EvidenceRead.Load() || grafana.LogSupported || !strings.Contains(raw, `"check_mode":"trigger"`) ||
				!strings.Contains(raw, `"status":"abnormal"`) || strings.Contains(raw, "hidden-secret") {
				t.Fatalf("must retain historical alert results without credentials: %s", raw)
			}
			logs := result["logs"].(map[string]any)
			if jobName == "" {
				if logReads != 1 || len(logs) != 1 || !strings.Contains(string(common.JSON(logs["build"])), "build failed") {
					t.Fatalf("mixed workflows should only read the build log: %+v, reads=%d", logs, logReads)
				}
			} else if logReads != 0 || len(logs) != 0 || task.SelectedJobName != grafana.Name {
				t.Fatalf("a selected Grafana job should use its canonical name and skip logs: %+v, reads=%d", task, logReads)
			}
		})
	}
}

func TestWorkflowJobNameResolutionRejectsAmbiguity(t *testing.T) {
	e := workflowEvidence{Stages: []stageEvidence{{Name: "stage", Jobs: []jobEvidence{
		{Name: "build-1", DisplayName: "构建", OriginName: "build"},
		{Name: "build-2", DisplayName: "构建", OriginName: "build"},
	}}}}
	if name, err := e.resolveJobName("build-1"); err != nil || name != "build-1" {
		t.Fatalf("canonical names should resolve directly: %s %v", name, err)
	}
	for _, name := range []string{"构建", "build", "stage", "missing"} {
		if _, err := e.resolveJobName(name); err == nil {
			t.Fatalf("missing or ambiguous names must not silently select a job: %s", name)
		}
	}
}

func TestGrafanaSpecKeepsBoundedHistoricalResults(t *testing.T) {
	alerts := make([]map[string]string, 21)
	for i := range alerts {
		alerts[i] = map[string]string{"id": "alert", "name": "High CPU", "status": "abnormal", "password": "hidden-secret"}
	}
	raw := common.JSON(map[string]any{"check_time": 0, "check_mode": "alert", "alerts": alerts, "token": "hidden-secret"})
	spec, note := workflowJobSpec(raw, "grafana")
	var result struct {
		CheckTime *int64 `json:"check_time"`
		Alerts    []any  `json:"alerts"`
	}
	if err := json.Unmarshal(spec, &result); err != nil || result.CheckTime == nil || *result.CheckTime != 0 || len(result.Alerts) != 20 || note == "" || strings.Contains(string(spec), "hidden-secret") {
		t.Fatalf("must preserve explicit zero and bounded alerts, strip credentials, and mark truncation: %s %s %v", spec, note, err)
	}
	if spec, _ := workflowJobSpec(raw, "zadig-build"); len(spec) != 0 {
		t.Fatalf("Grafana fields must only be used for Grafana jobs: %s", spec)
	}
	if spec, note := workflowJobSpec(json.RawMessage(`{}`), "grafana"); len(spec) != 0 || note == "" {
		t.Fatalf("missing Grafana results must not be invented: %s %s", spec, note)
	}
}
