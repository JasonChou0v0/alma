package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestDingtalkStatusScope(t *testing.T) {
	st := &api.CHDingtalkStatus{DirectoryKey: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}
	if !dtMatchesRobot(" abc ", st) || dtMatchesRobot("xyz", st) || dtMatchesRobot("", st) || dtMatchesRobot("abc", nil) {
		t.Fatal("accepted another robot or rejected a matching snapshot")
	}
	if !dtMatchesRobot("abc", &api.CHDingtalkStatus{}) {
		t.Fatal("lost support for older servers")
	}
}

func TestDingtalkMemberDirectory(t *testing.T) {
	var s settingsWindow
	chUpdateFields(&s, "dingtalk", map[string]any{
		"strictAccess":    true,
		"allowedUnionIds": "ann，bob ann\nunknown",
		"adminUnionIds":   []any{"ann", "stale", 17.0, "nick:ignored"},
	})
	status := &api.CHDingtalkStatus{
		RecentSenders: []api.CHDingtalkSender{
			{UnionID: "bob", Nick: "小明", CorpID: "corp-acme", LastSeenAt: 1700000000000},
			{UnionID: "ann", Nick: "小明", CorpID: "corp-other"},
			{UnionID: "gone", Nick: "Revoked"},
		},
		Blocked: []api.CHBlocked{
			{Kind: "user", ID: "staff1"}, {Kind: "group", ID: "cid1"},
			{Kind: "union", ID: "ann"}, {Kind: "union", ID: "nick:bad"},
			{Kind: "union", ID: "pending", Preview: "Recent", At: 1700000001000},
		},
	}
	rows := dtPeople(&s, status, "")
	want := []dtAccess{dtAdmin, dtMember, dtMember, dtInactive, dtInactive, dtBlocked}
	if len(rows) != len(want) {
		t.Fatalf("unexpected directory %+v", rows)
	}
	for i, role := range want {
		if rows[i].role != role {
			t.Errorf("role %d = %d", i, rows[i].role)
		}
	}
	if rows[2].Nick != "" || rows[5].Nick != "Recent" {
		t.Fatal("missing or fallback metadata")
	}
	for query, ids := range map[string]string{"小明": "ann,bob", "cOrP-ACME": "bob", " ANN ": "ann", "unknown": "unknown", "Revoked": "", "staff": ""} {
		var got []string
		for _, row := range dtPeople(&s, status, query) {
			got = append(got, row.UnionID)
		}
		if strings.Join(got, ",") != ids {
			t.Errorf("search %q returned %v", query, got)
		}
	}
	if got := dtPeople(&s, nil, ""); len(got) != 5 || got[0].role != dtAdmin {
		t.Fatal("offline directory lost configured roles")
	}
}

func TestDingtalkRevokeAndRejoin(t *testing.T) {
	var s settingsWindow
	chUpdateFields(&s, "dingtalk", map[string]any{
		"strictAccess": true, "allowedUnionIds": []any{"owner", "alice", "alice"},
		"adminUnionIds": []any{"owner", "alice", "orphan"}, "allowedUserIds": []any{"staff1"},
		"allowedChatIds": []any{"cidA"}, "customKey": "preserved",
	})
	if !dtChangeRole(&s, "alice", dtBlocked, "") || !dtChangeRole(&s, "alice", dtMember, "") || !dtChangeRole(&s, "orphan", dtMember, "") {
		t.Fatal("role transition failed")
	}
	if !slices.Equal(dtIDs(s.get("dingtalk.adminUnionIds")), []string{"owner"}) || !slices.Equal(dtIDs(s.get("dingtalk.allowedUnionIds")), []string{"owner", "alice", "orphan"}) {
		t.Fatal("removing then re-adding restored administrator access")
	}
	if dtChangeRole(&s, "stranger", dtAdmin, "stranger") || dtChangeRole(&s, "alice", dtAdmin, "Alice") {
		t.Fatal("promoted without membership or exact confirmation")
	}
	for _, id := range []string{"nick:fake", "Nick:fake", "", "invalid id", strings.Repeat("x", 257)} {
		if dtChangeRole(&s, id, dtMember, "") {
			t.Errorf("accepted invalid id %q", id)
		}
	}
	if !dtChangeRole(&s, "alice", dtAdmin, "alice") || !dtChangeRole(&s, "alice", dtMember, "") {
		t.Fatal("cannot promote and demote")
	}
	if s.str("dingtalk.customKey") != "preserved" || dtIDs(s.get("dingtalk.allowedUserIds"))[0] != "staff1" || dtIDs(s.get("dingtalk.allowedChatIds"))[0] != "cidA" {
		t.Fatal("overwrote unrelated settings")
	}
	chUpdate(&s, "dingtalk", "strictAccess", false)
	if dtChangeRole(&s, "alice", dtAdmin, "alice") {
		t.Fatal("changed a strict role in legacy mode")
	}
}

func TestDingtalkRoleSave(t *testing.T) {
	chIsolateLocal(t)
	sh := newSettingsHarness(t, "channels", 1600)
	st := pageState[chState](&sh.a.sw, "channels")
	st.tab = "dingtalk"
	sh.a.sw.seed("dingtalk", map[string]any{
		"enabled": true, "strictAccess": true, "allowedUnionIds": []any{"owner", "alice"},
		"adminUnionIds": []any{"owner", "alice"}, "allowedChatIds": []any{"cidA"},
	})
	sh.frames(5)
	start := sh.putCount()
	if !dtChangeRole(&sh.a.sw, "alice", dtBlocked, "") {
		t.Fatal("revoke")
	}
	sh.waitPut(t, start+1)
	sh.frames(8)
	if sh.putCount() != start+1 {
		t.Fatal("role change sent multiple writes")
	}
	patch := lastPut(sh, "dingtalk")
	for _, key := range []string{"allowedUnionIds", "adminUnionIds"} {
		if !slices.Equal(dtIDs(patch[key]), []string{"owner"}) {
			t.Fatalf("inconsistent %s", key)
		}
	}
	if !slices.Equal(dtIDs(patch["allowedChatIds"]), []string{"cidA"}) {
		t.Fatal("lost group membership")
	}
}
