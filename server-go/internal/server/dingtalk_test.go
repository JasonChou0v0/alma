package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yetone/alma/server-go/internal/dingtalk"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

func TestDingtalkMemberWire(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		calls.Add(1)
		var request map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for key := range request {
			switch key {
			case "model", "messages", "max_tokens", "max_completion_tokens":
			default:
				t.Errorf("unexpected field on member request: %s", key)
			}
		}
		var messages []map[string]string
		if err := json.Unmarshal(request["messages"], &messages); err != nil || len(messages) != 4 {
			t.Errorf("unexpected messages %s", request["messages"])
		} else {
			for i, role := range []string{"system", "user", "assistant", "user"} {
				if len(messages[i]) != 2 || messages[i]["role"] != role {
					t.Errorf("unexpected message %v", messages[i])
				}
			}
			if messages[1]["content"] != "first" || messages[2]["content"] != "response" || messages[3]["content"] != "follow-up" {
				t.Error("member history out of order")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(request["model"]), "tool-request") {
			io.WriteString(w, `{"id":"c2","object":"chat.completion","created":1,"model":"tool-request","choices":[{"index":0,"message":{"role":"assistant","content":"do not forward","tool_calls":[{"id":"x","type":"function","function":{"name":"example","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		io.WriteString(w, `{"id":"c1","object":"chat.completion","created":1,"model":"chat","choices":[{"index":0,"message":{"role":"assistant","content":"text only"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	db, _ := openBotsServerTestDB(t)
	if _, err := db.Exec(`INSERT INTO providers (id, name, type, models, available_models, api_key, base_url, enabled, created_at, updated_at) VALUES ('local-test', 'Local test', 'custom', '[]', '[]', 'fixture', ?, 1, 'c', 'u')`, srv.URL+"/v1"); err != nil {
		t.Fatal(err)
	}
	getDB := func() *sql.DB { return db }
	generate := dingtalkMemberText(&toolgen.Service{DB: getDB, Net: &providers.Streamer{DB: getDB}})
	history := []dingtalk.Exchange{{Question: "first", Answer: "response"}}
	got, err := generate(context.Background(), "local-test:chat", history, "follow-up")
	if err != nil || got != "text only" {
		t.Fatal(got, err)
	}
	for _, model := range []string{"local-test:tool-request", "plugin:foo:bar", "acp:local", "invalid", "missing:model"} {
		if got, err := generate(t.Context(), model, history, "follow-up"); err == nil || got != "" {
			t.Errorf("unexpected response for %s: %q", model, got)
		}
	}
	if calls.Load() != 2 {
		t.Errorf("unexpected model calls: %d", calls.Load())
	}
}
