package dingtalk

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func trustedConfig(extra string) string {
	return i960Settings(strictLists + `,"trustedMembers":[{"unionId":"alice","robotKey":"` + robotKey(i960ID) + `"` + extra + `}]`)
}

func TestDingtalkTrustPolicy(t *testing.T) {
	read := func(raw string) Settings { return ReadSettings(i960Parse(t, []byte(raw))) }
	m := &Message{SenderStaffID: "staff1", SenderUnionID: "alice", ConversationType: "1"}
	for _, raw := range []string{trustedConfig(``), trustedConfig(`,"images":"true","read":true`), trustedConfig(`,"webSearch":1,"create":true`), trustedConfig(`,"skills":[{"id":"*","name":"*"}]`), strings.Replace(trustedConfig(`,"images":true`), robotKey(i960ID), robotKey("other"), 1), trustedConfig(`,"images":true},{"unionId":"alice","images":true`)} {
		if read(raw).role(m) != member {
			t.Fatal("invalid capability granted access")
		}
	}
	s := read(trustedConfig(`,"webSearch":true`))
	if s.role(m) != trusted {
		t.Fatal("trusted role")
	}
	m.ConversationType = "2"
	m.ConversationID = "other"
	if s.role(m) != denied {
		t.Fatal("unlisted group")
	}
	m.ConversationID = "cidOK"
	if s.role(m) != trusted {
		t.Fatal("listed group")
	}
	m.SenderUnionID = "bob"
	if s.role(m) != member {
		t.Fatal("grant crossed identity")
	}
	m.SenderUnionID = "alice"
	s.AdminUnionIDs = append(s.AdminUnionIDs, "alice")
	if s.role(m) != agent {
		t.Fatal("admin precedence")
	}
	s.AllowedUnionIDs = nil
	if s.role(m) != denied {
		t.Fatal("membership required")
	}
}

func TestDingtalkTrustedStream(t *testing.T) {
	r := newI960Rig(t, trustedConfig(`,"webSearch":true,"skills":[{"name":"review","id":"approved"}],"workspaceId":"local","read":true,"create":true`))
	var searches, skills, texts atomic.Int32
	r.s.cfg.MemberSearch = func(_ context.Context, q string) (string, error) {
		searches.Add(1)
		if q != "Go test" {
			t.Error("wrong search query")
		}
		return "search result", nil
	}
	r.s.cfg.MemberSkill = func(_ context.Context, id, name string) (string, error) {
		skills.Add(1)
		if id != "approved" || name != "review" {
			t.Error("wrong skill")
		}
		return "review instructions", nil
	}
	r.s.cfg.MemberText = func(_ context.Context, _ string, h []Exchange, text string) (string, error) {
		texts.Add(1)
		if len(h) > 0 {
			t.Error("privileged request in ordinary history")
		}
		if strings.Contains(text, "review instructions") {
			return "reviewed", nil
		}
		return "/save injected.txt\nnever run this", nil
	}
	dir := t.TempDir()
	if _, err := r.db.Exec(`INSERT INTO workspaces(id,path,name,is_temporary,created_at,updated_at) VALUES('local',?,'Local',0,'c','u')`, dir); err != nil {
		t.Fatal(err)
	}
	share := filepath.Join(dir, "dingtalk-share")
	if err := os.Mkdir(share, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, "guide.md"), []byte("shared text"), 0600); err != nil {
		t.Fatal(err)
	}
	r.s.Boot()
	i960Wait(t, "stream", r.ding.connected)
	push := func(uid, kind, text, want string) {
		t.Helper()
		n := len(r.ding.hookTexts())
		id := fmt.Sprint(n + 1)
		m := r.msg(id, "cidOK", kind, text)
		m["senderUnionId"] = uid
		r.ding.push(t, "f"+id, m)
		i960Wait(t, "reply "+id, func() bool { return len(r.ding.hookTexts()) > n })
		if got := r.ding.hookTexts()[n]; !strings.Contains(got, want) {
			t.Fatalf("%s: %q", id, got)
		}
	}
	push("bob", "1", "/search Go test", "未获授权")
	push("alice", "2", "/search Go test", "search result")
	push("alice", "2", "/read guide.md", "未获授权")
	push("alice", "2", "/skill review code", "未获授权")
	push("alice", "2", "/save file.txt\nshould fail", "未获授权")
	push("alice", "1", "/skill other code", "未获授权")
	push("alice", "1", "/skill review code", "reviewed")
	push("alice", "1", "/read guide.md", "shared text")
	push("alice", "1", "/save 记录.txt\n第一版", "已新建")
	push("alice", "1", "/save 记录.txt\n第二版", "未能完成")
	push("alice", "1", "/bash pwd", "未获授权")
	push("alice", "1", "normal chat", "never run this")
	if searches.Load() != 1 || skills.Load() != 1 || texts.Load() != 2 || len(r.ws.sent("generate_response"))+len(r.ws.sent("steer_generation")) != 0 {
		t.Fatal("crossed execution boundary")
	}
	inbox := filepath.Join(dir, "dingtalk-inbox")
	b, err := os.ReadFile(filepath.Join(inbox, "记录.txt"))
	if err != nil || string(b) != "第一版" {
		t.Fatal("file not created once")
	}
	if items, err := os.ReadDir(inbox); err != nil || len(items) != 1 {
		t.Fatal("executed an unauthorized write")
	}
}

func TestDingtalkRestrictedFiles(t *testing.T) {
	for _, name := range []string{"", "../x.txt", "./x.txt", ".env", "../../escape.txt", "/etc/passwd", "a/b.txt", `a\b.txt`, "a.txt:other", "file.sh", ".txt", "config.json", "a\x00.txt", "x.txt\n"} {
		if sharedName(name, false) || sharedName(name, true) {
			t.Errorf("accepted %q", name)
		}
	}
	db := i960DB(t)
	dir := t.TempDir()
	if _, err := db.Exec(`INSERT INTO workspaces(id,path,name,is_temporary,created_at,updated_at) VALUES('ws',?,'Local',0,'c','u')`, dir); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "file.txt"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	share := filepath.Join(dir, "dingtalk-share")
	if err := os.Mkdir(share, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "file.txt"), filepath.Join(share, "file.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "dingtalk-inbox")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, "big.txt"), bytes.Repeat([]byte("x"), 8001), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, "binary.txt"), []byte{1, 0, 2}, 0600); err != nil {
		t.Fatal(err)
	}
	for _, a := range []memberAction{{"read", "file.txt", ""}, {"read", "big.txt", ""}, {"read", "binary.txt", ""}, {"create", "new.txt", "data"}, {"create", "guide.md", "data"}} {
		if _, err := workspaceAction(t.Context(), db, "ws", a, func() bool { return true }); err == nil {
			t.Errorf("unsafe operation %s", a.argument)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("write escaped")
	}
	if err := os.WriteFile(filepath.Join(share, "ok.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	a := memberAction{kind: "read", argument: "ok.txt"}
	for _, id := range []string{"", "missing", "ws"} {
		if _, err := workspaceAction(t.Context(), db, id, a, func() bool { return id != "ws" }); err == nil {
			t.Fatal("fallback or revoked access")
		}
	}
	if _, err := db.Exec(`UPDATE workspaces SET is_temporary=1 WHERE id='ws'`); err != nil {
		t.Fatal(err)
	}
	if _, err := workspaceAction(t.Context(), db, "ws", a, func() bool { return true }); err == nil {
		t.Fatal("temporary workspace")
	}
}

func TestDingtalkTrustRevocation(t *testing.T) {
	r := newI960Rig(t, trustedConfig(`,"webSearch":true`))
	var called atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	r.s.cfg.MemberSearch = func(ctx context.Context, _ string) (string, error) {
		if called.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return "late result", nil
	}
	r.s.Boot()
	i960Wait(t, "connected", r.ding.connected)
	b := r.s.b
	key := memberKey{chat: "staff1", union: "alice"}
	req := memberRequest{action: memberAction{kind: "search", argument: "test"}, target: Target{Webhook: r.ding.srv.URL + "/hook", WebhookExpires: time.Now().Add(time.Hour)}}
	if !b.enqueueMember(key, req) {
		t.Fatal("enqueue")
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("search did not start")
	}
	if !b.enqueueMember(key, req) {
		t.Fatal("second enqueue")
	}
	// Change just the stored grant. Do not signal the running bridge, so
	// this specifically exercises execution-time and delivery-time checks.
	r.mu.Lock()
	r.st = i960Settings(strictLists)
	r.mu.Unlock()
	close(release)
	i960Wait(t, "drained", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.members[key].cancel == nil })
	if called.Load() != 1 || len(r.ding.hookTexts()) != 0 {
		t.Fatal("executed queued work or delivered a revoked result")
	}
}

type memberTransport func(*http.Request) (*http.Response, error)

func (f memberTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDingtalkTrustedPicture(t *testing.T) {
	for _, s := range []string{"http://files.dingtalk.com/x", "https://dingtalk.com.example.org/x", "https://localhost/x", "https://127.0.0.1/x", "https://cdn.alicdn.com:8080/x"} {
		u, _ := url.Parse(s)
		if memberCDN(u) {
			t.Fatal("accepted untrusted URL")
		}
	}
	for _, data := range [][]byte{[]byte("not image"), bytes.Repeat([]byte("x"), maxMemberPicture+1)} {
		if _, _, err := memberImageData(bytes.NewReader(data)); err == nil {
			t.Fatal("bad image")
		}
	}
	if _, ok := memberCommand(&Message{MsgType: "audio"}, "/search example", nil); ok {
		t.Fatal("speech issued command")
	}
	if _, ok := memberCommand(&Message{}, "", []Attachment{{Kind: "picture"}, {Kind: "picture"}}); ok {
		t.Fatal("accepted multiple images")
	}
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	r := newI960Rig(t, trustedConfig(`,"images":true`))
	var downloads, modelCalls atomic.Int32
	r.s.cfg.HTTP = func() *http.Client {
		return &http.Client{Transport: memberTransport(func(req *http.Request) (*http.Response, error) {
			body := ""
			switch {
			case req.URL.Host == "images.dingtalk.com":
				if req.Header.Get("Cookie") != "" || req.Header.Get("x-acs-dingtalk-access-token") != "" {
					t.Error("credentials on CDN")
				}
				downloads.Add(1)
				body = pic.String()
			case req.URL.Path == "/v1.0/robot/messageFiles/download":
				body = `{"downloadUrl":"https://images.dingtalk.com/picture"}`
			default:
				return r.ding.srv.Client().Transport.RoundTrip(req)
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
		})}
	}
	r.s.cfg.MemberVision = func(_ context.Context, model, text string, data []byte, mime string) (string, error) {
		modelCalls.Add(1)
		if model != "p:chat-model" || mime != "image/png" || !bytes.Equal(data, pic.Bytes()) {
			t.Error("unexpected picture payload")
		}
		return "picture accepted", nil
	}
	r.s.Boot()
	i960Wait(t, "stream", r.ding.connected)
	for i, uid := range []string{"bob", "alice"} {
		m := r.msg(uid, "cidOK", "2", "")
		m["senderUnionId"], m["msgtype"], m["content"] = uid, "picture", map[string]string{"downloadCode": "example"}
		r.ding.push(t, "f"+uid, m)
		i960Wait(t, "picture reply", func() bool { return len(r.ding.hookTexts()) == i+1 })
	}
	if downloads.Load() != 1 || modelCalls.Load() != 1 || r.ding.hookTexts()[1] != "picture accepted" {
		t.Fatal("wrong picture handling")
	}
	if _, err := os.Stat(filepath.Join(r.data, "dingtalk-media")); !os.IsNotExist(err) {
		t.Fatal("member media saved to disk")
	}
}
