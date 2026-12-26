package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const strictLists = `,"strictAccess":true,"allowlistOnly":false,"allowedUserIds":["staff1","sender"],"allowedChatIds":["cidOK"],"allowedUnionIds":["alice","bob","admin","owner","nick:forged"],"adminUnionIds":["admin","owner","admin-only"]`

func TestDingtalkStrictAccess(t *testing.T) {
	set := ReadSettings(i960Parse(t, []byte(i960Settings(strictLists))))
	for _, tc := range []struct {
		kind, chat, uid string
		want            accessRole
	}{
		{"1", "dm", "alice", member}, {"1", "dm", "admin", agent}, {"1", "dm", "admin-only", denied},
		{"1", "dm", "", denied}, {"1", "dm", "nick:forged", denied}, {"1", "dm", " Alice ", denied},
		{"2", "cidOK", "", denied}, {"2", "cidOK", "unknown", denied}, {"2", "cidNO", "admin", denied},
		{"2", "cidOK", "bob", member}, {"2", "cidOK", "owner", agent}, {"3", "cidOK", "admin", denied},
	} {
		m := &Message{ConversationType: tc.kind, ConversationID: tc.chat, SenderStaffID: "staff1", SenderID: "sender", SenderUnionID: tc.uid}
		if role := set.role(m); role != tc.want {
			t.Errorf("%+v: got role %v", tc, role)
		}
	}
	m := &Message{ConversationType: "2", ConversationID: "cidOK", SenderUnionID: "admin", RobotCode: "different"}
	if set.role(m) != denied {
		t.Fatal("accepted a different robot")
	}
	m.RobotCode = i960ID
	set.AllowedChatIDs = nil
	if set.role(m) != denied {
		t.Fatal("empty group list allowed a group")
	}
	for _, raw := range []string{"true", "null", `"false"`, `[]`, `{}`} {
		s := ReadSettings(i960Parse(t, []byte(i960Settings(`,"strictAccess":`+raw))))
		if !s.StrictAccess || s.role(m) != denied {
			t.Fatalf("unsafe default for %s", raw)
		}
	}
}

func TestDingtalkPrivateLookup(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]string
		if r.URL.Path != "/topapi/v2/user/get" || r.Method != http.MethodPost || r.URL.Query().Get("access_token") == "" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("unexpected lookup")
			w.WriteHeader(400)
			return
		}
		switch body["userid"] {
		case "staff":
			io.WriteString(w, `{"errcode":0,"result":{"userid":"staff","unionid":"alice"}}`)
		case "redirect":
			http.Redirect(w, r, "/should-not-follow", http.StatusTemporaryRedirect)
		case "wrong":
			io.WriteString(w, `{"errcode":0,"result":{"userid":"someone-else","unionid":"admin"}}`)
		case "error":
			io.WriteString(w, `{"errcode":400,"result":{"userid":"error","unionid":"admin"}}`)
		case "missing":
			io.WriteString(w, `{"result":{"userid":"missing","unionid":"admin"}}`)
		case "nick":
			io.WriteString(w, `{"errcode":0,"result":{"userid":"nick","unionid":"nick:forged"}}`)
		default:
			t.Error("unexpected staff ID")
		}
	}))
	defer srv.Close()
	a := &API{ClientID: i960ID, OAPIBase: srv.URL, HTTP: srv.Client(), token: "fixture", expires: time.Now().Add(time.Hour)}
	msg := Message{ConversationType: "1", SenderStaffID: "staff", SenderCorpID: "acme", ChatbotCorpID: "acme", RobotCode: i960ID}
	for _, change := range []func(*Message){
		func(m *Message) { m.ConversationType = "2" }, func(m *Message) { m.SenderCorpID = "other" },
		func(m *Message) { m.RobotCode = "other" }, func(m *Message) { m.SenderUnionID = "bob" },
		func(m *Message) { m.SenderCorpID, m.ChatbotCorpID = "", "" }, func(m *Message) { m.SenderStaffID = "" },
	} {
		m := msg
		change(&m)
		if id := a.resolveUnionID(t.Context(), &m); id != "" {
			t.Fatal("unexpected identity")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("ineligible lookup reached the network")
	}
	if got := a.resolveUnionID(t.Context(), &msg); got != "alice" {
		t.Fatal("failed same-org lookup")
	}
	for _, staff := range []string{"redirect", "wrong", "error", "missing", "nick"} {
		msg.SenderStaffID = staff
		if got := a.resolveUnionID(t.Context(), &msg); got != "" {
			t.Fatalf("accepted %q", staff)
		}
	}
	if calls.Load() != 6 {
		t.Fatal("followed a redirect or retried a rejected request")
	}
}

func TestDingtalkMemberIsolation(t *testing.T) {
	r := newI960Rig(t, i960Settings(strictLists))
	localFile := filepath.Join(r.data, "sample.png")
	if err := os.WriteFile(localFile, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	r.s.cfg.MemberText = func(ctx context.Context, model string, history []Exchange, text string) (string, error) {
		calls.Add(1)
		if model != "p:chat-model" {
			t.Errorf("unexpected model %q", model)
		}
		if text == "fail" {
			return "", errors.New("private provider detail")
		}
		return fmt.Sprintf("%s|%d|%s", text, len(history), localFile), nil
	}
	r.s.Boot()
	i960Wait(t, "stream", r.ding.connected)
	push := func(id, uid, group, text string, picture bool) {
		m := r.msg(id, group, "2", text)
		m["senderUnionId"] = uid
		if picture {
			m["msgtype"] = "picture"
			m["content"] = map[string]string{"downloadCode": "example"}
		}
		r.ding.push(t, "f"+id, m)
	}
	push("1", "admin", "cidNO", "/help", false)
	push("2", "someone", "cidOK", "hidden message", false)
	push("3", "alice", "cidOK", "first", false)
	push("4", "alice", "cidOK", "second", false)
	push("4", "alice", "cidOK", "duplicate", false)
	i960Wait(t, "two FIFO replies", func() bool { return len(r.ding.hookTexts()) == 2 })
	push("5", "bob", "cidOK", "other", false)
	i960Wait(t, "separate user", func() bool { return len(r.ding.hookTexts()) == 3 })
	for i, prefix := range []string{"first|0|", "second|1|", "other|0|"} {
		if got := r.ding.hookTexts()[i]; got != prefix+localFile {
			t.Errorf("reply %d: %q", i, got)
		}
	}
	push("6", "alice", "cidOK", "/new", false)
	push("7", "alice", "cidOK", "", true)
	push("8", "alice", "cidOK", "reset", false)
	push("9", "alice", "cidOK", "fail", false)
	i960Wait(t, "reset, media rejection and provider error", func() bool { return len(r.ding.hookTexts()) == 7 })
	got := r.ding.hookTexts()
	if !strings.HasPrefix(got[5], "reset|0|") || strings.Contains(got[6], "private provider detail") || calls.Load() != 5 {
		t.Fatalf("unexpected responses %v", got)
	}
	if _, err := os.Stat(filepath.Join(r.data, "dingtalk-media")); !os.IsNotExist(err) {
		t.Fatal("downloaded member media")
	}
	if len(r.ding.robotSends()) != 0 || len(r.ws.sent("generate_response"))+len(r.ws.sent("steer_generation")) != 0 {
		t.Fatal("member entered attachment or agent path")
	}
	var count int
	if err := r.db.QueryRow(`SELECT count(*) FROM channel_mappings`).Scan(&count); err != nil || count != 0 {
		t.Fatal("member created a mapping", err)
	}
	blocked, _ := r.s.Status().Val("blocked").([]any)
	if len(blocked) != 2 {
		t.Fatal("missing rejected identities")
	}
	push("10", "admin", "cidOK", "do work", false)
	i960Wait(t, "admin thread", func() bool { return len(r.ws.sent("generate_response")) == 1 })
	push("11", "alice", "cidOK", "/new", false)
	push("12", "owner", "cidOK", "another admin", false)
	i960Wait(t, "admin isolation", func() bool { return len(r.ws.sent("generate_response")) == 2 })
	push("13", "admin", "cidOK", "continue", false)
	i960Wait(t, "admin retains original turn", func() bool { return len(r.ws.sent("steer_generation")) == 1 })
	a, b := r.ws.sent("generate_response")[0], r.ws.sent("generate_response")[1]
	if a.Val("threadId") == b.Val("threadId") || r.ws.sent("steer_generation")[0].Val("threadId") != a.Val("threadId") {
		t.Fatal("crossed admin mappings")
	}
	push("14", "bob", "cidOK", "/stop", false)
	push("15", "admin", "cidOK", "/stop", false)
	push("16", "admin", "cidOK", "fresh", false)
	push("17", "owner", "cidOK", "continue", false)
	i960Wait(t, "new and existing admin turns", func() bool {
		return len(r.ws.sent("generate_response")) == 3 && len(r.ws.sent("steer_generation")) == 2
	})
	stops := r.ws.sent("stop_generation")
	if len(stops) != 1 || stops[0].Val("threadId") != a.Val("threadId") || r.ws.sent("steer_generation")[1].Val("threadId") != b.Val("threadId") || r.ws.sent("generate_response")[2].Val("threadId") == a.Val("threadId") {
		t.Fatal("stop affected another member or reused a retired thread")
	}
}

func TestDingtalkRevokeBeforeRestart(t *testing.T) {
	r := newI960Rig(t, i960Settings(strictLists))
	started, release := make(chan struct{}), make(chan struct{})
	r.s.cfg.MemberText = func(ctx context.Context, _ string, _ []Exchange, _ string) (string, error) {
		close(started)
		select {
		case <-ctx.Done():
		case <-release:
		}
		return "late reply", nil
	}
	r.s.Boot()
	r.s.mu.Lock()
	b := r.s.b
	r.s.mu.Unlock()
	m := r.msg("m", "cidOK", "2", "first")
	m["senderUnionId"] = "alice"
	raw, _ := json.Marshal(m)
	msg, err := ParseMessage(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.handle(msg); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not start")
	}
	// Persist the new settings without firing the bridge restart callback yet.
	r.mu.Lock()
	r.st = i960Settings(`,"strictAccess":true,"allowedUnionIds":[],"allowedChatIds":["cidOK"]`)
	r.mu.Unlock()
	close(release)
	i960Wait(t, "revoked member worker to drain", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		s := b.members[memberKey{true, "cidOK", "alice"}]
		return s != nil && s.cancel == nil && len(s.history) == 0
	})
	msg.SenderUnionID, msg.MsgID = "admin", "after"
	if err := b.handle(msg); err != nil {
		t.Fatal(err)
	}
	if len(r.ding.hookTexts()) != 0 || len(r.ws.sent("generate_response")) != 0 {
		t.Fatal("used revoked policy")
	}
}

func TestDingtalkMemberCancellation(t *testing.T) {
	for _, action := range []string{"/stop", "/new", "revoke"} {
		t.Run(action, func(t *testing.T) {
			r := newI960Rig(t, i960Settings(strictLists))
			started, ended := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			r.s.cfg.MemberText = func(ctx context.Context, _ string, _ []Exchange, _ string) (string, error) {
				if calls.Add(1) != 1 {
					return "unexpected queued message", nil
				}
				close(started)
				<-ctx.Done()
				close(ended)
				return "late result", nil
			}
			r.s.Boot()
			r.s.mu.Lock()
			bridge := r.s.b
			r.s.mu.Unlock()
			handle := func(text string) {
				m := r.msg(text, "cidOK", "2", text)
				m["senderUnionId"] = "alice"
				raw, _ := json.Marshal(m)
				msg, err := ParseMessage(string(raw))
				if err != nil {
					t.Fatal(err)
				}
				if err := bridge.handle(msg); err != nil {
					t.Fatal(err)
				}
			}
			handle("request")
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("generation did not start")
			}
			handle("queued")
			want := 1
			if action == "revoke" {
				want = 0
				prev := i960Parse(t, []byte(r.st))
				r.mu.Lock()
				r.st = `{"dingtalk":{"enabled":false}}`
				r.mu.Unlock()
				r.s.SettingsWritten(prev, i960Parse(t, []byte(r.st)))
				if bridge.ctx.Err() == nil {
					t.Fatal("old bridge survived config change")
				}
			} else {
				handle(action)
			}
			select {
			case <-ended:
			case <-time.After(3 * time.Second):
				t.Fatal("pending generation not canceled")
			}
			if replies := r.ding.hookTexts(); len(replies) != want || strings.Contains(strings.Join(replies, ""), "late result") || calls.Load() != 1 {
				t.Fatalf("stale replies %v", replies)
			}
		})
	}
}
