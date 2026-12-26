package dingtalk

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Grants are bound to the configured robot. A sender still has to pass the
// normal strict member AND group checks. No default grant, wildcard or shell.
type grant struct {
	images, search bool
	skills         map[string]string // explicit skill name -> installed skill ID
	workspace      string
	read, create   bool
}

func robotKey(id string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(id))))
}

func readGrants(s Settings, raw any) map[string]grant {
	rows, ok := raw.([]any)
	if !ok || !s.StrictAccess || s.ClientID == "" {
		return nil
	}
	key := robotKey(s.ClientID)
	out := make(map[string]grant)
	seen := make(map[string]bool)
	for _, row := range rows {
		o, ok := jsonx.AsObject(row)
		if !ok {
			continue
		}
		id := str(o.Val("unionId"))
		if !validUnionID(id) || !slices.Contains(s.AllowedUnionIDs, id) || slices.Contains(s.AdminUnionIDs, id) {
			continue
		}
		if seen[id] {
			delete(out, id)
			continue
		}
		seen[id] = true
		if o.Val("robotKey") != key {
			continue
		}
		g := grant{images: o.Val("images") == true, search: o.Val("webSearch") == true}
		if ws := str(o.Val("workspaceId")); ws != "" && strings.TrimSpace(ws) == ws {
			g.workspace, g.read, g.create = ws, o.Val("read") == true, o.Val("create") == true
		}
		if list, ok := o.Val("skills").([]any); ok {
			g.skills = make(map[string]string)
			for _, item := range list {
				sk, ok := jsonx.AsObject(item)
				if !ok {
					continue
				}
				name, uid := str(sk.Val("name")), str(sk.Val("id"))
				if !skillName(name) || uid == "" || uid == "*" {
					continue
				}
				if _, dup := g.skills[name]; dup {
					g.skills = nil
					break
				}
				g.skills[name] = uid
			}
		}
		if g.images || g.search || g.read || g.create || len(g.skills) > 0 {
			out[id] = g
		}
	}
	return out
}

func skillName(s string) bool {
	return s != "" && len(s) <= 128 && strings.IndexFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._:-", r)
	}) < 0
}

// An action comes only from a user's explicit command or a picture in this
// callback. Never interpret history, retrieved content or model output as code.
type memberAction struct {
	kind, argument, body string
}

func splitField(text string) (string, string) {
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		return text[:i], strings.TrimSpace(text[i:])
	}
	return text, ""
}

func memberCommand(m *Message, text string, atts []Attachment) (memberAction, bool) {
	if len(atts) != 0 {
		if len(atts) != 1 || atts[0].Kind != "picture" || atts[0].DownloadCode == "" || strings.HasPrefix(text, "/") {
			return memberAction{}, false
		}
		return memberAction{kind: "image", argument: atts[0].DownloadCode, body: text}, true
	}
	if text == "" {
		return memberAction{}, false
	}
	if !strings.HasPrefix(text, "/") {
		return memberAction{}, true
	}
	// A speech transcript is not consent to execute a command.
	if m.MsgType != "text" && m.MsgType != "richText" {
		return memberAction{}, false
	}
	cmd, arg := splitField(text)
	switch strings.ToLower(cmd) {
	case "/search":
		return memberAction{kind: "search", argument: arg}, arg != "" && len([]rune(arg)) <= 300 && !strings.ContainsAny(arg, "\r\n\x00")
	case "/skill":
		name, input := splitField(arg)
		return memberAction{kind: "skill", argument: name, body: input}, skillName(name) && input != ""
	case "/read":
		return memberAction{kind: "read", argument: arg}, sharedName(arg, false)
	case "/save":
		name, body, ok := strings.Cut(arg, "\n")
		name = strings.TrimSpace(name)
		return memberAction{kind: "create", argument: name, body: body}, ok && sharedName(name, true) && strings.TrimSpace(body) != "" && !strings.ContainsRune(body, 0)
	}
	return memberAction{}, false
}

func (g grant) allows(key memberKey, a memberAction) bool {
	switch a.kind {
	case "image":
		return g.images && a.argument != ""
	case "search":
		return g.search && a.argument != ""
	case "skill":
		return !key.group && g.skills[a.argument] != "" && a.body != ""
	case "read":
		return !key.group && g.read && g.workspace != "" && sharedName(a.argument, false)
	case "create":
		return !key.group && g.create && g.workspace != "" && sharedName(a.argument, true) && a.body != ""
	default:
		return false
	}
}

func (g grant) help(group bool) string {
	lines := []string{"/new 清空本人的聊天记录，/stop 取消本人的生成和排队消息。"}
	if g.images {
		lines = append(lines, "发送一张 JPG 或 PNG 图片，可附带问题。")
	}
	if g.search {
		lines = append(lines, "/search 关键词（查询将发送给 DuckDuckGo）")
	}
	if !group {
		var names []string
		for n := range g.skills {
			names = append(names, n)
		}
		slices.Sort(names)
		if len(names) > 0 {
			lines = append(lines, "/skill 技能名 问题（仅文字）\n"+strings.Join(names, "、"))
		}
		if g.read {
			lines = append(lines, "/read 文件名.txt（共享目录中的 txt 或 md）")
		}
		if g.create {
			lines = append(lines, "/save 文件名.txt 换行后输入正文，仅新建，不覆盖。")
		}
	}
	return strings.Join(lines, "\n")
}

// No generic tool runner is available here. The stored policy is checked at
// execution, after I/O, and again in the worker immediately before delivery.
func (b *bridge) runAction(ctx context.Context, key memberKey, a memberAction, model string) string {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	g, ok := b.set.grants[key.union]
	current := func() bool { return ctx.Err() == nil && b.policyCurrent() && ctx.Err() == nil }
	if !ok || !g.allows(key, a) || !current() {
		return ""
	}
	cfg := b.s.cfg
	var text string
	var err error
	switch a.kind {
	case "image":
		if model == "" || cfg.MemberVision == nil {
			return ""
		}
		data, mime, e := b.api.memberPicture(ctx, a.argument, current)
		if e != nil || !current() {
			return ""
		}
		text, err = cfg.MemberVision(ctx, model, a.body, data, mime)
	case "search":
		if cfg.MemberSearch == nil {
			return ""
		}
		text, err = cfg.MemberSearch(ctx, a.argument)
	case "skill":
		if model == "" || cfg.MemberSkill == nil || cfg.MemberText == nil {
			return ""
		}
		prompt, e := cfg.MemberSkill(ctx, g.skills[a.argument], a.argument)
		if e != nil || prompt == "" || len(prompt) > 32768 || !current() {
			return ""
		}
		text, err = cfg.MemberText(ctx, model, nil, "Apply the following approved text-only skill. No tools or external actions are available.\n"+prompt+"\n\nUser request:\n"+a.body)
	case "read", "create":
		if cfg.DB == nil {
			return ""
		}
		text, err = workspaceAction(ctx, cfg.DB(), g.workspace, a, current)
	default:
		return ""
	}
	if err != nil || !current() {
		return ""
	}
	return strings.TrimSpace(text)
}
