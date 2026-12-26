package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// Settings → Channels → 钉钉 (yetone/alma-releases#960): the robot's
// Client ID and secret, the test's answer, the Stream connection's state,
// and a turned-away sender taken into the allowlist with one click.
func TestI960DingtalkPage(t *testing.T) {
	chIsolateLocal(t)
	var mu sync.Mutex
	connected := true
	var tested map[string]any
	restarts := 0
	sh := newSettingsHarnessWith(t, "channels", 1600, func(w http.ResponseWriter, r *http.Request) bool {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/dingtalk/status":
			last := time.Now().Add(-2 * time.Minute).UnixMilli()
			st := map[string]any{"running": true, "connected": connected, "startedAt": last, "lastEventTime": last, "lastError": nil,
				"recentSenders": []any{
					map[string]any{"unionId": "union-1", "nick": "Ann", "corpId": "acme", "lastSeenAt": last},
				},
				"blocked": []any{
					map[string]any{"kind": "user", "id": "staff-9", "preview": "hi", "at": last},
					map[string]any{"kind": "group", "id": "cidG==", "preview": "yo", "at": last},
					map[string]any{"kind": "union", "id": "union-1", "preview": "Ann", "at": last},
				}}
			if !connected {
				st["lastError"] = "DingTalk: the gateway refused the ticket"
			}
			_ = json.NewEncoder(w).Encode(st)
		case "/api/settings/test-dingtalk":
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &tested)
			_, _ = w.Write([]byte(`{"ok":false,"error":"invalid clientSecret"}`))
		case "/api/dingtalk/restart":
			restarts++
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			return false
		}
		return true
	})
	st := pageState[chState](&sh.a.sw, "channels")
	st.tab = "dingtalk"
	sh.frames(10)
	if !sh.tt.HasText("DingTalk Bot") || sh.tt.HasText("Client ID (AppKey)") {
		t.Fatalf("off: %q", sh.tt.Texts())
	}
	chUpdate(&sh.a.sw, "dingtalk", "enabled", true)
	chUpdate(&sh.a.sw, "dingtalk", "clientId", "dingTEST")
	chUpdate(&sh.a.sw, "dingtalk", "clientSecret", "s3cret")
	chUpdate(&sh.a.sw, "dingtalk", "allowlistOnly", true)
	waitText := func(text string) {
		t.Helper()
		for i := 0; i < 300 && !sh.tt.HasText(text); i++ {
			sh.frames(1)
		}
		if !sh.tt.HasText(text) {
			t.Fatalf("no %q on screen: %q", text, sh.tt.Texts())
		}
	}
	for _, want := range []string{"Client ID (AppKey)", "Client Secret (AppSecret)", "User Allowlist", "Group Allowlist", "Connected"} {
		waitText(want)
	}
	userChip, groupChip := "“hi” — staff-9", "“yo” — cidG=="
	waitText(userChip)
	waitText(groupChip)
	if !sh.tt.HasText("Last message 2m ago") {
		t.Errorf("no last message time: %q", sh.tt.Texts())
	}
	chShot(sh.tt, "dingtalk-connected.png")

	sh.click(t, "Test")
	waitText("invalid clientSecret")
	mu.Lock()
	if fmt.Sprint(tested["clientId"], "/", tested["clientSecret"]) != "dingTEST/s3cret" {
		t.Errorf("test sent %v", tested)
	}
	mu.Unlock()

	sh.click(t, userChip)
	sh.frames(5)
	if got := chStrList(sh.a.sw.get("dingtalk.allowedUserIds")); strings.Join(got, ",") != "staff-9" {
		t.Errorf("allowedUserIds = %v", got)
	}
	if got := chStrList(sh.a.sw.get("dingtalk.allowedChatIds")); len(got) != 0 {
		t.Errorf("a user chip went into the group list: %v", got)
	}
	sh.frames(5)
	if sh.tt.HasText(userChip) {
		t.Error("an allowlisted sender is still offered")
	}

	if sh.tt.HasText("union-1") || sh.tt.HasText("Allow chat") {
		t.Fatal("UnionID offered in the legacy list")
	}
	chUpdate(&sh.a.sw, "dingtalk", "strictAccess", true)
	for _, want := range []string{"Require UnionID", "Members and access", "Group Allowlist", "Ann", "union-1", "Not authorized", "Organization acme · Last contact 2m ago", "Allow chat"} {
		waitText(want)
	}
	if sh.tt.HasText("User Allowlist") || sh.tt.HasText(userChip) || sh.tt.HasText("Grant admin") {
		t.Fatal("legacy controls or direct promotion available for a blocked sender")
	}
	sh.click(t, "Allow chat")
	waitText("Chat only")
	if got := chStrList(sh.a.sw.get("dingtalk.allowedUnionIds")); strings.Join(got, ",") != "union-1" {
		t.Fatalf("member list %v", got)
	}
	if len(chStrList(sh.a.sw.get("dingtalk.adminUnionIds"))) != 0 || sh.tt.HasText("Allow chat") {
		t.Fatal("a blocked sender was granted admin access or offered twice")
	}
	sh.click(t, "Grant admin")
	waitText("Confirm administrator")
	st.dt.members.verify = "other-id"
	sh.frames(3)
	sh.click(t, "Confirm administrator")
	sh.frames(3)
	if len(chStrList(sh.a.sw.get("dingtalk.adminUnionIds"))) != 0 {
		t.Fatal("accepted a mismatched ID")
	}
	st.dt.members.verify = "union-1"
	sh.frames(3)
	sh.click(t, "Confirm administrator")
	waitText("Administrator")
	chShot(sh.tt, "dingtalk-members.png")
	sh.click(t, "Limit to chat")
	waitText("Chat only")
	sh.click(t, "Remove access")
	waitText("Confirm removal")
	sh.click(t, "Confirm removal")
	sh.frames(5)
	if len(chStrList(sh.a.sw.get("dingtalk.allowedUnionIds")))+len(chStrList(sh.a.sw.get("dingtalk.adminUnionIds"))) != 0 {
		t.Fatal("revoked principal still listed")
	}
	chUpdate(&sh.a.sw, "dingtalk", "strictAccess", false)
	waitText("User Allowlist")
	if got := chStrList(sh.a.sw.get("dingtalk.allowedUserIds")); strings.Join(got, ",") != "staff-9" {
		t.Fatalf("legacy IDs changed %v", got)
	}

	mu.Lock()
	connected = false
	mu.Unlock()
	for i := 0; i < 300 && st.dt.poll.busy; i++ {
		sh.frames(1)
	}
	st.dt.poll.at = time.Time{} // the next poll, not five seconds on
	waitText("Reconnect")
	waitText("DingTalk: the gateway refused the ticket")
	chShot(sh.tt, "dingtalk-down.png")
	sh.click(t, "Reconnect")
	for i := 0; i < 300; i++ {
		mu.Lock()
		n := restarts
		mu.Unlock()
		if n > 0 {
			break
		}
		sh.frames(1)
	}
	mu.Lock()
	defer mu.Unlock()
	if restarts != 1 {
		t.Errorf("restarts = %d", restarts)
	}
}

// Cron delivery offers DingTalk with the other bots.
func TestI960CronPlatform(t *testing.T) {
	found := false
	for _, p := range cronPlatforms {
		found = found || p == "dingtalk"
	}
	if !found || cronPlatformName("dingtalk") != "DingTalk" {
		t.Fatalf("cronPlatforms %v, name %q", cronPlatforms, cronPlatformName("dingtalk"))
	}
	if !a2ChannelAnchors["dingtalk"] {
		t.Error("no Settings anchor for dingtalk")
	}
}
