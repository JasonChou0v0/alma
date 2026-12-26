package dingtalk

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// senderDirectory is display-only. Policy decisions always use Settings.role.
// It belongs to the service so a settings-driven Stream restart does not
// erase nicknames. Never store callback bodies, webhooks or transport IDs here.
type senderDirectory struct {
	clientID string
	strict   bool
	recent   []senderInfo // newest first, one entry per UnionID
	blocked  []*jsonx.Object
}

type senderInfo struct {
	unionID, nick, corpID string
	seen                  time.Time
}

const (
	maxRecentSenders = 100
	senderLifetime   = 24 * time.Hour
	blockedMax       = 10
)

// All directory operations run under Service.mu. No reference to a member
// record escapes to the authorization, model or message delivery paths.
func (d *senderDirectory) bind(set Settings) {
	if !set.Enabled || set.ClientID != d.clientID || set.StrictAccess != d.strict {
		*d = senderDirectory{clientID: set.ClientID, strict: set.StrictAccess}
	}
	if !set.StrictAccess {
		return
	}
	// An accepted applicant must not reappear as a pending request if a
	// subsequent edit removes them. A fresh callback can request access again.
	d.blocked = slices.DeleteFunc(d.blocked, func(v *jsonx.Object) bool {
		return v.Val("kind") == "union" && slices.Contains(set.AllowedUnionIDs, str(v.Val("id")))
	})
}

func displayField(s string, limit int) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
	return cut16(strings.Join(strings.Fields(clean), " "), limit)
}

func (d *senderDirectory) prune(now time.Time) {
	before := now.Add(-senderLifetime)
	d.recent = slices.DeleteFunc(d.recent, func(row senderInfo) bool { return !row.seen.After(before) })
	d.blocked = slices.DeleteFunc(d.blocked, func(row *jsonx.Object) bool {
		at, _ := row.Val("at").(float64)
		return int64(at) <= before.UnixMilli()
	})
}

func (d *senderDirectory) observe(m *Message, now time.Time) {
	d.prune(now)
	id := m.SenderUnionID
	d.recent = slices.DeleteFunc(d.recent, func(row senderInfo) bool { return row.unionID == id })
	if len(d.recent) == maxRecentSenders {
		d.recent = d.recent[:maxRecentSenders-1]
	}
	d.recent = slices.Insert(d.recent, 0, senderInfo{
		unionID: id, nick: displayField(m.SenderNick, 60), corpID: displayField(m.SenderCorpID, 128), seen: now,
	})
}

func (d *senderDirectory) block(kind, id, preview string, now time.Time) {
	if id == "" {
		return
	}
	d.prune(now)
	d.blocked = slices.DeleteFunc(d.blocked, func(row *jsonx.Object) bool {
		return row.Val("kind") == kind && row.Val("id") == id
	})
	if len(d.blocked) == blockedMax {
		d.blocked = d.blocked[:blockedMax-1]
	}
	d.blocked = slices.Insert(d.blocked, 0, obj("kind", kind, "id", id, "preview", preview, "at", float64(now.UnixMilli())))
}

// recordSender runs after identity resolution and before any command. Never
// offer a member from an unlisted group, another bot, or a retired bridge.
func (b *bridge) recordSender(m *Message, role accessRole) {
	s := b.s
	now := s.cfg.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.b != b || b.ctx.Err() != nil {
		return
	}
	d := &s.directory
	if b.set.StrictAccess {
		if m.RobotCode != "" && m.RobotCode != b.set.ClientID {
			return
		}
		if m.IsGroup() && !slices.Contains(b.set.AllowedChatIDs, m.ConversationID) {
			d.block("group", m.ConversationID, displayField(m.ConversationName, 60), now)
			return
		}
		if validUnionID(m.SenderUnionID) {
			d.observe(m, now)
			if role == denied {
				d.block("union", m.SenderUnionID, displayField(m.SenderNick, 60), now)
			}
		}
		return
	}
	if role != denied {
		return
	}
	// Preserve the original preview in legacy mode only.
	kind, id, name := "user", m.UserID(), m.SenderNick
	if m.IsGroup() {
		kind, id, name = "group", m.ConversationID, m.ConversationName
	}
	preview, _ := m.Body()
	if preview == "" {
		preview = "[" + m.MsgType + "]"
	}
	if name != "" {
		preview = name + ": " + preview
	}
	d.block(kind, id, cut16(preview, 60), now)
}

func (d *senderDirectory) snapshot(now time.Time) (blocked, senders []any) {
	d.prune(now)
	blocked = make([]any, 0, len(d.blocked))
	for _, row := range d.blocked {
		blocked = append(blocked, row.Clone())
	}
	senders = make([]any, 0, len(d.recent))
	for _, row := range d.recent {
		senders = append(senders, obj("unionId", row.unionID, "nick", row.nick, "corpId", row.corpID, "lastSeenAt", float64(row.seen.UnixMilli())))
	}
	return blocked, senders
}
