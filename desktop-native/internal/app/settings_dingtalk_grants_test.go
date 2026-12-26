package app

import (
	"io"
	"net/http"
	"testing"
)

func TestDingtalkTrustSettings(t *testing.T) {
	var s settingsWindow
	chUpdateFields(&s, "dingtalk", map[string]any{"strictAccess": true, "clientId": "abc", "allowedUnionIds": []any{"owner", "alice", "bob"}, "adminUnionIds": []any{"owner"}})
	e := &dtGrantEditor{id: "alice", robot: dtRobot(&s), draft: dtGrant{search: true, read: true, create: true, workspace: "ws", skills: map[string]string{"review": "one"}}}
	if !e.save(&s) {
		t.Fatal("grant not saved")
	}
	e.id = "bob"
	e.draft = dtGrant{images: true}
	if !e.save(&s) {
		t.Fatal("second grant not saved")
	}
	rows := dtPeople(&s, nil, "")
	if len(rows) != 3 || rows[0].role != dtAdmin || rows[1].role != dtTrusted || rows[2].role != dtTrusted {
		t.Fatal("incorrect roles")
	}
	got := dtGrants(&s)["alice"]
	if !got.read || !got.create || got.workspace != "ws" || got.skills["review"] != "one" || got.images || !got.search {
		t.Fatal("incorrect saved policy")
	}
	delete(got.skills, "review")
	if dtGrants(&s)["alice"].skills["review"] != "one" {
		t.Fatal("draft edited live grant")
	}
	for _, id := range []string{"owner", "unknown", "nick:fake"} {
		e.id = id
		if e.save(&s) {
			t.Fatal("granted to admin or non-member")
		}
	}
	e.id = "alice"
	chUpdate(&s, "dingtalk", "clientId", "other")
	if len(dtGrants(&s)) != 0 || e.save(&s) {
		t.Fatal("grant crossed robot boundary")
	}
	chUpdate(&s, "dingtalk", "clientId", "abc")
	if !dtChangeRole(&s, "alice", dtBlocked, "") || e.save(&s) || !dtChangeRole(&s, "alice", dtMember, "") {
		t.Fatal("failed revoke")
	}
	if dtGrants(&s)["alice"].active() || !dtGrants(&s)["bob"].images {
		t.Fatal("restored revoked grant or lost another grant")
	}
	if !dtChangeRole(&s, "bob", dtAdmin, "bob") || !dtChangeRole(&s, "bob", dtMember, "") || len(dtGrants(&s)) != 0 {
		t.Fatal("admin downgrade retained old grant")
	}
}

func TestDingtalkGrantPage(t *testing.T) {
	chIsolateLocal(t)
	sh := newSettingsHarnessWith(t, "channels", 1950, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/workspaces" {
			io.WriteString(w, `[{"id":"ws1","name":"Docs","path":"/docs"},{"id":"ws2","name":"Remote","path":"/remote","remoteHostId":"host"},{"id":"ws3","name":"Temporary","path":"/scratch","isTemporary":true}]`)
			return true
		}
		if r.URL.Path != "/api/skills" {
			return false
		}
		io.WriteString(w, `{"skills":[{"id":"one","name":"review","enabled":true,"description":"Review a short text."},{"id":"two","name":"disabled","enabled":false}]}`)
		return true
	})
	st := pageState[chState](&sh.a.sw, "channels")
	st.tab = "dingtalk"
	sh.a.sw.seed("dingtalk", map[string]any{"enabled": true, "clientId": "abc", "strictAccess": true, "allowedUnionIds": []any{"alice"}})
	sh.frames(10)
	sh.click(t, "Permissions")
	sh.frames(8)
	if !sh.tt.HasText("Save permissions") || !sh.tt.HasText("No file access") || sh.tt.HasText("Create text files") {
		t.Fatal("missing capability editor or unsafe defaults")
	}
	sh.clickSwitch(t, "Web search")
	sh.frames(5)
	if !st.dt.members.editor.draft.search || len(dtGrants(&sh.a.sw)) != 0 {
		t.Fatal("draft not isolated")
	}
	sh.click(t, "Cancel")
	sh.frames(5)
	if st.dt.members.editor != nil || !sh.tt.HasText("Chat only") {
		t.Fatal("cancel changed role")
	}
	sh.click(t, "Permissions")
	sh.frames(5)
	sh.clickSwitch(t, "Understand images")
	sh.frames(5)
	for i := 0; i < 120 && st.dt.members.editor.loading; i++ {
		sh.frames(1)
	}
	if len(st.dt.members.editor.options) != 1 || st.dt.members.editor.options[0].Name != "review" {
		t.Fatal("disabled skill selectable")
	}
	sh.click(t, "Select enabled skill")
	sh.frames(10)
	sh.click(t, "review · one")
	sh.frames(8)
	if !sh.tt.HasText("Review a short text.") || st.dt.members.editor.draft.skills["review"] != "one" {
		t.Fatal("missing selected skill or description")
	}
	sh.click(t, "No file access")
	sh.frames(10)
	if sh.tt.HasText("Remote · /remote") || sh.tt.HasText("Temporary · /scratch") {
		t.Fatal("unsafe workspace choice")
	}
	sh.click(t, "Docs · /docs")
	sh.frames(8)
	sh.clickSwitch(t, "Read shared documents")
	sh.frames(6)
	if g := st.dt.members.editor.draft; g.workspace != "ws1" || !g.read || g.create {
		t.Fatal("file access switches not independent")
	}
	chShot(sh.tt, "dingtalk-trust.png")
	start := sh.putCount()
	sh.click(t, "Save permissions")
	sh.waitPut(t, start+1)
	sh.frames(8)
	rows, ok := lastPut(sh, "dingtalk")["trustedMembers"].([]any)
	if !ok || len(rows) != 1 || !sh.tt.HasText("Trusted member") {
		t.Fatal("missing saved grant")
	}
	grant := rows[0].(map[string]any)
	if grant["images"] != true || grant["webSearch"] != false || grant["unionId"] != "alice" || grant["robotKey"] != dtRobot(&sh.a.sw) {
		t.Fatal("incorrect outgoing grant")
	}
	skills, ok := grant["skills"].([]any)
	if !ok || len(skills) != 1 || skills[0].(map[string]any)["id"] != "one" || grant["workspaceId"] != "ws1" || grant["read"] != true || grant["create"] != false {
		t.Fatal("workspace and skill grants not saved together")
	}
	sh.click(t, "Limit to chat")
	sh.waitPut(t, start+2)
	sh.frames(8)
	rows, ok = lastPut(sh, "dingtalk")["trustedMembers"].([]any)
	if !ok || len(rows) != 0 || !sh.tt.HasText("Chat only") {
		t.Fatal("grant not removed by explicit empty array")
	}
}
