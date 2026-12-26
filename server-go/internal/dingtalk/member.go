package dingtalk

import (
	"context"
	"slices"
	"strings"
	"time"
)

// MemberText receives only this sender's text. It has no thread, workspace,
// attachment, tool or Agent callback to fall back to.
type MemberText func(ctx context.Context, model string, history []Exchange, text string) (string, error)

type Exchange struct{ Question, Answer string }

type memberKey struct {
	group       bool
	chat, union string
}

type memberRequest struct {
	text   string
	target Target
	action memberAction
}

type memberSession struct {
	last    time.Time
	history []Exchange
	queue   []memberRequest
	cancel  context.CancelFunc // non-nil while a worker owns this session
}

const (
	maxMemberSessions = 100
	maxMemberQueue    = 8
	maxMemberHistory  = 10
	maxMemberText     = 8000
)

func (b *bridge) handleMember(m *Message) {
	key := memberKey{m.IsGroup(), m.ChatID(), m.SenderUnionID}
	target := m.Target()
	text, attachments := m.Body()
	cmd := strings.ToLower(strings.TrimSpace(text))
	switch cmd {
	case "/help", "/start":
		if g, ok := b.set.grants[key.union]; ok {
			b.reply(target, g.help(key.group))
		} else {
			b.reply(target, "纯文字聊天，不使用工具。/new 清空你在这里的对话，/stop 取消正在生成和排队的消息。")
		}
		return
	case "/new", "/reset", "/clear", "/stop":
		b.mu.Lock()
		s := b.members[key]
		busy := s != nil && s.cancel != nil
		if busy {
			s.cancel()
		}
		if cmd != "/stop" {
			delete(b.members, key)
		} else if busy {
			// Detach the old worker even if the provider ignores cancellation.
			b.members[key] = &memberSession{history: s.history, last: b.s.cfg.Now()}
		}
		b.mu.Unlock()
		switch {
		case cmd != "/stop":
			b.reply(target, "已清空你在这里的纯聊天记录。")
		case busy:
			b.reply(target, "已取消你正在生成和排队的消息。")
		default:
			b.reply(target, "你没有正在生成的消息。")
		}
		return
	}
	action, valid := memberCommand(m, text, attachments)
	if !valid || (action.kind != "" && !b.set.grants[key.union].allows(key, action)) {
		b.reply(target, "不支持该消息或未获授权，请发送 /help 查看可用功能。")
		return
	}
	if cut16(text, maxMemberText) != text {
		b.reply(target, "消息过长，请分段发送。")
		return
	}
	if !b.enqueueMember(key, memberRequest{text: text, target: target, action: action}) {
		b.reply(target, "当前消息较多，请稍后再试。")
	}
}

func (b *bridge) enqueueMember(key memberKey, req memberRequest) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil {
		return false
	}
	s := b.members[key]
	if s == nil {
		if len(b.members) >= maxMemberSessions {
			var oldest memberKey
			for k, session := range b.members {
				if session.cancel == nil && (oldest.union == "" || session.last.Before(b.members[oldest].last)) {
					oldest = k
				}
			}
			if oldest.union == "" {
				return false
			}
			delete(b.members, oldest)
		}
		s = &memberSession{}
		b.members[key] = s
	}
	if len(s.queue) >= maxMemberQueue {
		return false
	}
	s.last = b.s.cfg.Now()
	s.queue = append(s.queue, req)
	if s.cancel == nil {
		ctx, cancel := context.WithCancel(b.ctx)
		s.cancel = cancel
		go b.runMember(ctx, key, s)
	}
	return true
}

// Each sender has one FIFO worker. Neither model calls nor webhook delivery
// block another sender, /new or /stop. History is kept only in memory.
func (b *bridge) runMember(ctx context.Context, key memberKey, s *memberSession) {
	for {
		b.mu.Lock()
		if ctx.Err() != nil || b.members[key] != s {
			b.mu.Unlock()
			return
		}
		if len(s.queue) == 0 {
			s.cancel()
			s.cancel = nil
			b.mu.Unlock()
			return
		}
		req := s.queue[0]
		s.queue[0] = memberRequest{}
		s.queue = s.queue[1:]
		history := slices.Clone(s.history)
		b.mu.Unlock()

		if !b.policyCurrent() {
			continue
		}
		model := b.set.DefaultModel
		if model == "" {
			read, cancel := context.WithTimeout(ctx, 5*time.Second)
			if chat := sub(b.s.settings(read), "chat"); chat != nil {
				model = str(chat.Val("defaultModel"))
			}
			cancel()
		}
		var answer string
		if req.action.kind != "" {
			answer = b.runAction(ctx, key, req.action, model)
		} else if generate := b.s.cfg.MemberText; generate != nil && model != "" && ctx.Err() == nil {
			call, cancel := context.WithTimeout(ctx, 2*time.Minute)
			result, err := generate(call, model, history, req.text)
			if err == nil && call.Err() == nil {
				answer = strings.TrimSpace(result)
			}
			cancel()
		}
		if ctx.Err() != nil {
			return
		}
		if !b.policyCurrent() {
			continue
		}
		ok := answer != ""
		if !ok && req.action.kind != "" {
			answer = "操作未能完成，请检查授权、输入和服务配置。"
		} else if !ok {
			answer = "纯聊天模型暂不可用，请联系管理员检查模型配置。"
		} else if short := cut16(answer, maxMemberText); short != answer {
			answer = short + "…"
		}
		// No path expansion, file upload or parsing of assistant commands.
		send, cancel := context.WithTimeout(ctx, time.Minute)
		err := b.api.SendText(send, req.target, answer)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				b.logf("member reply delivery failed")
			}
			continue
		}
		b.mu.Lock()
		// Never put privileged inputs or results into ordinary chat memory.
		if ok && req.action.kind == "" && ctx.Err() == nil && b.members[key] == s {
			s.history = append(s.history, Exchange{req.text, answer})
			if len(s.history) > maxMemberHistory {
				s.history = slices.Delete(s.history, 0, 1)
			}
		}
		b.mu.Unlock()
	}
}
