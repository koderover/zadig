package giteeprivate

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/code/client"
	v8 "github.com/koderover/zadig/v2/pkg/tool/giteeprivate"
	"github.com/koderover/zadig/v2/pkg/tool/log"
)

func TestListPrsMetadata(t *testing.T) {
	log.Init(&log.Config{Level: "error"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"data":[{"iid":1,"author":{"user_name":"alice","name":"Alice Wang"},
 "created_at":"2026-12-29T15:13:14.826679+08:00","updated_at":"2026-12-29T15:14:14+08:00"},{"iid":2,"updated_at":null}]}`))
	}))
	defer server.Close()
	api, err := v8.New(v8.Config{Address: server.URL, PrivateAccessToken: "test"}, "")
	if err != nil {
		t.Fatal(err)
	}
	prs, err := (&Client{api}).ListPrs(client.ListOpt{Namespace: "group", ProjectName: "test1"})
	if err != nil || len(prs) != 2 {
		t.Fatalf("got %d PRs, err=%v", len(prs), err)
	}
	if p := prs[0]; p.User != "alice" || p.AuthorUsername != "alice" || p.CreatedAt != 1798528394 || p.UpdatedAt != 1798528454 {
		t.Fatalf("unexpected metadata: %+v", p)
	}
	if p := prs[1]; p.CreatedAt != 0 || p.UpdatedAt != 0 {
		t.Fatalf("missing timestamps: %+v", p)
	}
}
