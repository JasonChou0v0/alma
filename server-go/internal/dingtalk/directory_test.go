package dingtalk

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestDingtalkDirectoryStream(t *testing.T) {
	r := newI960Rig(t, i960Settings(strictLists))
	r.s.Boot()
	i960Wait(t, "stream", r.ding.connected)
	push := func(id, who, group, nick, code string) {
		m := r.msg(id, group, "2", "/help")
		m["senderUnionId"], m["senderNick"], m["senderCorpId"], m["robotCode"] = who, nick, "acme", code
		m["senderStaffId"], m["senderId"] = "private-staff", "private-sender"
		r.ding.push(t, "frame"+id, m)
	}
	push("1", "foreign", "cidOTHER", "unapproved group", i960ID)
	push("2", "bob", "cidOK", "another robot", "other")
	push("3", "nick:bad", "cidOK", "bad sender", i960ID)
	push("4", "visitor", "cidOK", "Guest", i960ID)
	push("5", "alice", "cidOK", "Old name", i960ID)
	push("5", "alice", "cidOK", "Duplicate", i960ID)
	push("6", "admin", "cidOK", "Owner", i960ID)
	push("7", "alice", "cidOK", "Alice\n\u202e Team", i960ID)
	i960Wait(t, "directory updates", func() bool { return len(r.ding.hookTexts()) == 3 })
	st := r.s.Status()
	if len(str(st.Val("directoryKey"))) != 64 || strings.Contains(jsonx.MarshalString(st), i960ID) {
		t.Fatal("missing robot scope or leaked client ID")
	}
	rows, _ := st.Val("recentSenders").([]any)
	blocked, _ := st.Val("blocked").([]any)
	if len(rows) != 3 || len(blocked) != 2 {
		t.Fatalf("recent %d blocked %d", len(rows), len(blocked))
	}
	for i, want := range []string{"alice", "admin", "visitor"} {
		row, _ := jsonx.AsObject(rows[i])
		if row == nil || row.Val("unionId") != want || row.Val("corpId") != "acme" || row.Val("lastSeenAt").(float64) <= 0 {
			t.Fatalf("row %d", i)
		}
		if i == 0 && row.Val("nick") != "Alice Team" {
			t.Fatal("nickname was not refreshed and sanitized")
		}
	}
	encoded := jsonx.MarshalString(st)
	for _, leak := range []string{"/help", "private-staff", "private-sender", "unapproved group", "another robot", "bad sender", "Old name", "Duplicate", "sessionWebhook", r.ding.srv.URL} {
		if strings.Contains(encoded, leak) {
			t.Errorf("status leaked %q", leak)
		}
	}
	// Taking a snapshot or mutating it never grants a role or changes the cache.
	row, _ := jsonx.AsObject(rows[0])
	row.Set("nick", "mutated")
	if strings.Contains(jsonx.MarshalString(r.s.Status()), "mutated") {
		t.Fatal("shared directory state")
	}
}

func TestDingtalkDirectoryScope(t *testing.T) {
	var d senderDirectory
	set := Settings{Enabled: true, StrictAccess: true, ClientID: "a"}
	d.bind(set)
	now := time.Unix(1800000000, 0)
	for i := 0; i < maxRecentSenders+1; i++ {
		id := fmt.Sprint(i)
		d.observe(&Message{SenderUnionID: id}, now)
		d.block("union", id, "", now)
	}
	blocked, recent := d.snapshot(now)
	if len(blocked) != blockedMax || len(recent) != maxRecentSenders || d.recent[len(d.recent)-1].unionID != "1" {
		t.Fatal("wrong eviction order")
	}
	set.AllowedUnionIDs = []string{fmt.Sprint(maxRecentSenders)}
	d.bind(set)
	if len(d.recent) != maxRecentSenders || len(d.blocked) != blockedMax-1 {
		t.Fatal("same-bot policy update lost names or retained accepted suggestion")
	}
	blocked, recent = d.snapshot(now.Add(senderLifetime))
	if len(recent)+len(blocked) != 0 {
		t.Fatal("expired identities still visible")
	}
	for _, next := range []Settings{{Enabled: true, StrictAccess: true, ClientID: "b"}, {Enabled: true, ClientID: "a"}, {ClientID: "a", StrictAccess: true}} {
		d.bind(set)
		d.observe(&Message{SenderUnionID: "alice"}, now)
		d.block("group", "cid", "name", now)
		d.bind(next)
		if len(d.recent)+len(d.blocked) != 0 {
			t.Fatal("directory crossed account, mode or disable boundary")
		}
	}
}

func TestDingtalkDirectoryRetiredBridge(t *testing.T) {
	s := New(Config{})
	set := Settings{Enabled: true, ClientID: "one", StrictAccess: true}
	old, next := newBridge(s, set), newBridge(s, set)
	defer old.stop()
	defer next.stop()
	s.b = next
	s.directory.bind(set)
	m := &Message{ConversationType: "1", SenderStaffID: "staff", SenderUnionID: "old"}
	old.recordSender(m, denied)
	if len(s.directory.recent)+len(s.directory.blocked) != 0 {
		t.Fatal("retired callback published a suggestion")
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Go(func() {
			for j := 0; j < 30; j++ {
				next.recordSender(m, denied)
				_ = jsonx.Marshal(s.Status())
			}
		})
	}
	wg.Wait()
	if len(s.directory.recent) != 1 || len(s.directory.blocked) != 1 {
		t.Fatal("concurrent updates duplicated identity")
	}
	s.Close()
	if s.Status().Has("recentSenders") || len(s.directory.blocked) != 0 {
		t.Fatal("inactive service exposed identity data")
	}
}
