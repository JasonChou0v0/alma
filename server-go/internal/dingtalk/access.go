package dingtalk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

type accessRole uint8

const (
	denied accessRole = iota
	member
	agent
)

var unionIDFormat = lazyre.New(`^[A-Za-z0-9_$:+/=.-]{1,256}$`)

func validUnionID(id string) bool {
	return unionIDFormat.MatchString(id) && !strings.HasPrefix(strings.ToLower(id), "nick:")
}

// role is evaluated before commands, attachments and thread dispatch. Staff
// and sender IDs remain transport addresses in strict mode, never principals.
func (s Settings) role(m *Message) accessRole {
	if m.ConversationType != "1" && m.ConversationType != "2" || strings.TrimSpace(m.ChatID()) == "" {
		return denied
	}
	if !s.StrictAccess {
		if !s.AllowlistOnly || (m.IsGroup() && slices.Contains(s.AllowedChatIDs, m.ConversationID)) ||
			(!m.IsGroup() && (slices.Contains(s.AllowedUserIDs, m.SenderStaffID) || slices.Contains(s.AllowedUserIDs, m.SenderID))) {
			return agent
		}
		return denied
	}
	if m.RobotCode != "" && m.RobotCode != s.ClientID {
		return denied
	}
	if m.IsGroup() && !slices.Contains(s.AllowedChatIDs, m.ConversationID) {
		return denied
	}
	if !validUnionID(m.SenderUnionID) || !slices.Contains(s.AllowedUnionIDs, m.SenderUnionID) {
		return denied
	}
	if slices.Contains(s.AdminUnionIDs, m.SenderUnionID) {
		return agent
	}
	return member
}

// resolveUnionID is only a same-organization DM fallback for callbacks
// missing senderUnionId. No lookup errors or request URLs leave this method.
func (a *API) resolveUnionID(ctx context.Context, m *Message) string {
	if m.SenderUnionID != "" || m.ConversationType != "1" || strings.TrimSpace(m.SenderStaffID) == "" ||
		strings.TrimSpace(m.SenderCorpID) == "" || m.SenderCorpID != m.ChatbotCorpID ||
		(m.RobotCode != "" && m.RobotCode != a.robot()) {
		return ""
	}
	token, err := a.Token(ctx)
	if err != nil || token == "" {
		return ""
	}
	endpoint := base(a.OAPIBase, DefaultOAPIBase) + "/topapi/v2/user/get?access_token=" + url.QueryEscape(token)
	body, _ := json.Marshal(map[string]string{"userid": m.SenderStaffID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/json")
	client := *a.http()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var data struct {
		Code   *int `json:"errcode"`
		Result struct {
			UserID  string `json:"userid"`
			UnionID string `json:"unionid"`
		} `json:"result"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK || len(raw) >= 1<<20 || json.Unmarshal(raw, &data) != nil ||
		data.Code == nil || *data.Code != 0 || data.Result.UserID != m.SenderStaffID || !validUnionID(data.Result.UnionID) {
		return ""
	}
	return data.Result.UnionID
}

// The settings transaction commits before the Node notification and the
// bridge restart. Check the stored policy across that window as well.
func (b *bridge) policyCurrent() bool {
	if b.ctx.Err() != nil {
		return false
	}
	ctx, cancel := b.opCtx()
	defer cancel()
	latest := ReadSettings(b.s.settings(ctx))
	return ctx.Err() == nil && latest.Enabled && reflect.DeepEqual(latest, b.set)
}

// Retire the caller's own mapping before asking the host to stop. A late
// WebSocket event can then never complete a new turn on that same thread.
func (b *bridge) resetAgent(m *Message, stopOnly bool) error {
	chat, owner := m.ChatID(), b.threadOwner(m)
	var thread string
	b.mu.Lock()
	for id, t := range b.pending {
		if t.chatID == chat && t.owner == owner {
			thread = id
			break
		}
	}
	b.mu.Unlock()
	if stopOnly && thread == "" {
		b.reply(m.Target(), "你没有正在生成的消息。")
		return nil
	}
	if err := b.endMapping(chat, owner); err != nil {
		return err
	}
	if thread != "" && b.take(thread) != nil {
		if err := b.wsSend("stop_generation", obj("threadId", thread)); err != nil {
			b.reply(m.Target(), "已切换到新对话，但停止请求未能发送。")
			return nil
		}
		b.reply(m.Target(), "已请求停止并切换到新对话。已执行的操作无法撤销。")
		return nil
	}
	b.reply(m.Target(), "✅ New conversation started (已开始新对话)")
	return nil
}

func (b *bridge) blockedSender(m *Message) {
	if b.set.StrictAccess {
		// Never offer legacy IDs for the UnionID list or expose message bodies.
		if m.RobotCode != "" && m.RobotCode != b.set.ClientID {
			return
		}
		if m.IsGroup() && !slices.Contains(b.set.AllowedChatIDs, m.ConversationID) {
			b.s.noteBlocked("group", m.ConversationID, cut16(m.ConversationName, 60), b.nowMS())
		} else if validUnionID(m.SenderUnionID) {
			b.s.noteBlocked("union", m.SenderUnionID, cut16(m.SenderNick, 60), b.nowMS())
		} else {
			b.logf("no verified UnionID; check address book read permission and visibility for same-organization DMs")
		}
		return
	}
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
	b.s.noteBlocked(kind, id, cut16(preview, 60), b.nowMS())
}

// Keep the real external_chat_id for delivery and workspace bindings. A
// legacy shared thread must never become a privileged admin's context.
func (b *bridge) threadOwner(m *Message) string {
	if !b.set.StrictAccess {
		return m.ChatID()
	}
	return fmt.Sprintf("strict:%x", sha256.Sum256([]byte(b.set.ClientID+"\x00"+m.ConversationType+"\x00"+m.SenderUnionID)))
}
