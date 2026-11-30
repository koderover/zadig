package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/session"

	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
)

func TestSessionHistoryDoesNotRequireMatchingPage(t *testing.T) {
	for _, tc := range []struct {
		name        string
		page        models.PageContext
		scopes      string
		permissions string
		keep        bool
		userOnly    bool
	}{
		{"service_to_environment", models.PageContext{ProjectKey: "p", EnvName: "dev"}, `[{"project_key":"p","env_name":"dev","service_name":"api"}]`, `{"project_auth_info":{"p":{"env":{"view":true}}}}`, true, false},
		{"different_environment", models.PageContext{ProjectKey: "p", EnvName: "other"}, `[{"project_key":"p","env_name":"dev","service_name":"api"}]`, `{"project_auth_info":{"p":{"env":{"view":true}}}}`, true, false},
		{"different_project", models.PageContext{ProjectKey: "other"}, `[{"project_key":"p","env_name":"dev","service_name":"api"}]`, `{"project_auth_info":{"p":{"env":{"view":true}}}}`, true, false},
		{"revoked_resource", models.PageContext{ProjectKey: "p", EnvName: "dev"}, `[{"project_key":"p","env_name":"dev","service_name":"api"}]`, `{}`, false, false},
		{"plain_chat_with_page", models.PageContext{ProjectKey: "p", EnvName: "dev"}, `[]`, "", true, false},
		{"catalog_keeps_user_question", models.PageContext{ProjectKey: "p", EnvName: "dev"}, `[{"catalog":"projects"}]`, "", true, true},
		{"catalog_with_project", models.PageContext{}, `[{"catalog":"chart_versions"},{"project_key":"p"}]`, `{"project_auth_info":{"p":{}}}`, true, true},
		{"catalog_with_revoked_project", models.PageContext{}, `[{"catalog":"projects"},{"project_key":"p"}]`, `{}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := mockStore(t)
			now := time.Now().UTC()
			mock.ExpectQuery("SELECT id,context,resource_scopes").WillReturnRows(sqlmock.NewRows([]string{"id", "context", "scopes"}).
				AddRow("past", `{"project_key":"p","env_name":"dev","service_name":"api"}`, tc.scopes))
			mock.ExpectQuery("SELECT r.id,COALESCE").WillReturnRows(sqlmock.NewRows([]string{"id", "origin", "version", "regenerated", "question_available", "latest", "answer_available", "helpful"}).
				AddRow("past", "past", 1, false, true, "past", true, nil))
			checks := 0
			platform := testPlatform(t, func(w http.ResponseWriter, r *http.Request) {
				checks++
				if r.URL.Path != "/api/v1/authorization/auth-info" || r.Header.Get("Authorization") != token("user") || tc.permissions == "" {
					t.Fatalf("历史权限只应按实际资源复查: %s", r.URL)
				}
				w.Write([]byte(tc.permissions))
			})
			state := session.NewSession("halman", "user", "conversation")
			state.Events = []event.Event{historyEvent("past", "user", "看下 api 日志", now)}
			if tc.scopes != "[]" {
				call := historyEvent("past", "assistant", "", now)
				call.Choices[0].Message.ToolCalls = []model.ToolCall{{ID: "call", Type: "function", Function: model.FunctionDefinitionParam{Name: "service_diagnosis", Arguments: []byte(`{}`)}}}
				result := historyEvent("past", "tool", "日志证据", now)
				result.Choices[0].Message.ToolID = "call"
				state.Events = append(state.Events, call, result)
			}
			answer := historyEvent("past", "assistant", "诊断回答", now)
			answer.Choices[0].Message.ReasoningContent = "模型的历史推理"
			state.Events = append(state.Events, answer)
			want := len(state.Events)
			if tc.userOnly {
				want = 1
			}
			if !tc.keep {
				want = 0
			}
			e := &execution{Run: &models.Run{ID: "current", ConversationID: "conversation", Context: tc.page}, User: "user", Authorization: token("user"), Cutoff: now.Add(-time.Hour)}
			e.MultipleModels = tc.name == "plain_chat_with_page"
			s := &AgentService{Store: store, Platform: platform}
			got, err := s.sessionContext(&session.GetSessionContext{Context: context.WithValue(context.Background(), executionKey{}, e)}, func() (*session.Session, error) { return state, nil })
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Events) != want {
				t.Fatalf("页面变化不应丢失已授权的完整对话: got=%d want=%d", len(got.Events), want)
			}
			if e.MultipleModels && (got.Events[want-1].Choices[0].Message.ReasoningContent != "" || answer.Choices[0].Message.ReasoningContent == "") {
				t.Fatal("多模型历史回放不得转发旧推理或修改历史快照")
			}
			if tc.keep && tc.userOnly && (!userEvent(got.Events[0]) || got.Events[0].Choices[0].Message.Content != "看下 api 日志") {
				t.Fatal("目录轮次只能保留用户原话，不能复用工具结果或助手转述")
			}
			if (len(e.HistoryRunIDs) == 1 && e.HistoryRunIDs[0] == "past") != tc.keep {
				t.Fatalf("仅保留的历史应进入每次模型调用前的权限复查: %v", e.HistoryRunIDs)
			}
			if (checks == 1) != (tc.permissions != "") {
				t.Fatalf("权限复查次数错误: %d", checks)
			}
		})
	}
}

func TestSessionHistoryZeroBudget(t *testing.T) {
	state := session.NewSession("halman", "user", "conversation")
	state.Events = []event.Event{historyEvent("old", "user", "earlier question", time.Now())}
	e := &execution{HistoryContextTokens: model.IntPtr(0)}
	s := &AgentService{}
	got, err := s.sessionContext(&session.GetSessionContext{Context: context.WithValue(context.Background(), executionKey{}, e)}, func() (*session.Session, error) {
		return state, nil
	})
	if err != nil || len(got.Events) != 0 || len(e.HistoryRunIDs) != 0 {
		t.Fatalf("zero history budget should skip prior turns: %v, %v", got, err)
	}
}
