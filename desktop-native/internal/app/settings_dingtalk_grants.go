package app

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A draft is detached from the persisted settings tree until Save. No
// checkbox click alone should elevate anyone or interrupt a current turn.
type dtGrant struct {
	images, search, read, create bool
	workspace                    string
	skills                       map[string]string
}

type dtGrantEditor struct {
	id, robot       string
	draft           dtGrant
	options         []api.SKSkill
	loading, failed bool
}

func dtRobot(s *settingsWindow) string {
	id := strings.TrimSpace(s.str("dingtalk.clientId"))
	if id == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
}

func (g dtGrant) active() bool {
	return g.images || g.search || len(g.skills) != 0 || (g.workspace != "" && (g.read || g.create))
}

func dtSkillName(name string) bool {
	return name != "" && len(name) <= 128 && strings.IndexFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._:-", r)
	}) < 0
}

func dtGrants(s *settingsWindow) map[string]dtGrant {
	out := make(map[string]dtGrant)
	robot := dtRobot(s)
	if robot == "" || !s.on("dingtalk.strictAccess") {
		return out
	}
	rows, _ := s.get("dingtalk.trustedMembers").([]any)
	seen := map[string]bool{}
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		id, _ := row["unionId"].(string)
		if !dtValidUnion(id) {
			continue
		}
		if seen[id] {
			delete(out, id)
			continue
		}
		seen[id] = true
		if row["robotKey"] != robot {
			continue
		}
		g := dtGrant{images: row["images"] == true, search: row["webSearch"] == true, skills: map[string]string{}}
		if ws, ok := row["workspaceId"].(string); ok && ws != "" && ws == strings.TrimSpace(ws) {
			g.workspace, g.read, g.create = ws, row["read"] == true, row["create"] == true
		}
		list, _ := row["skills"].([]any)
		for _, v := range list {
			entry, _ := v.(map[string]any)
			name, _ := entry["name"].(string)
			uid, _ := entry["id"].(string)
			if !dtSkillName(name) || uid == "" || uid == "*" {
				continue
			}
			if _, dup := g.skills[name]; dup {
				g.skills = nil
				break
			}
			g.skills[name] = uid
		}
		if g.active() {
			out[id] = g
		}
	}
	return out
}

// Settings merges objects by key. Use a replacement array so a removed
// member, skill or switch cannot be resurrected by a deep merge.
func dtWithoutGrant(s *settingsWindow, id string) []any {
	rows, _ := s.get("dingtalk.trustedMembers").([]any)
	out := make([]any, 0, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		if row["unionId"] != id {
			out = append(out, raw)
		}
	}
	return out
}

func (e *dtGrantEditor) save(s *settingsWindow) bool {
	if e == nil || !dtValidUnion(e.id) || e.robot == "" || dtRobot(s) != e.robot || !s.on("dingtalk.strictAccess") ||
		!slices.Contains(dtIDs(s.get("dingtalk.allowedUnionIds")), e.id) || slices.Contains(dtIDs(s.get("dingtalk.adminUnionIds")), e.id) {
		return false
	}
	rows := dtWithoutGrant(s, e.id)
	g := e.draft
	if g.active() {
		var names []string
		for n := range g.skills {
			names = append(names, n)
		}
		slices.Sort(names)
		items := make([]any, 0, len(names))
		for _, n := range names {
			if !dtSkillName(n) || g.skills[n] == "" || g.skills[n] == "*" {
				return false
			}
			items = append(items, map[string]any{"name": n, "id": g.skills[n]})
		}
		if !g.read && !g.create {
			g.workspace = ""
		}
		rows = append(rows, map[string]any{"unionId": e.id, "robotKey": e.robot, "images": g.images, "webSearch": g.search, "skills": items,
			"workspaceId": g.workspace, "read": g.workspace != "" && g.read, "create": g.workspace != "" && g.create})
	}
	chUpdate(s, "dingtalk", "trustedMembers", rows)
	return true
}

func (a *App) openDTGrant(st *chState, id string) {
	a.chLoadWorkspaces(st)
	e := &dtGrantEditor{id: id, robot: dtRobot(&a.sw), draft: dtGrants(&a.sw)[id]}
	if e.draft.skills == nil {
		e.draft.skills = map[string]string{}
	}
	form := &st.dt.members
	form.pendingID, form.verify, form.editor = "", "", e
	client := a.client
	if client == nil {
		e.failed = true
		return
	}
	e.loading = true
	go func() {
		list, err := client.SKSkills(a.ctx)
		a.update(func() {
			if form.editor != e {
				return
			}
			e.loading, e.failed = false, err != nil
			if err == nil {
				for _, sk := range list {
					if sk.Enabled && dtSkillName(sk.Name) && sk.ID != "" {
						e.options = append(e.options, api.SKSkill{ID: sk.ID, Name: sk.Name, Description: sk.Description})
					}
				}
			}
		})
	}()
}

func dtGrantPanel(c *ui.Context, p *theme.Palette, s *settingsWindow, st *chState) {
	form := &st.dt.members
	e := form.editor
	g := &e.draft
	sDesc(c, p, dtText("trustHint", "Only enabled actions are available. Skills and files are private-chat only. No terminal or MCP."), 0)
	if chSwitchRow(c, p, dtText("trustImages", "Understand images"), dtText("trustImageHint", "Send one JPEG or PNG up to 5 MB to the configured model."), g.images, nil) {
		g.images = !g.images
	}
	if chSwitchRow(c, p, dtText("trustSearch", "Web search"), dtText("trustSearchHint", "/search sends the query to DuckDuckGo, including in allowed groups."), g.search, nil) {
		g.search = !g.search
	}
	sLabel(c, p, dtText("trustSkills", "Text skills"))
	sDesc(c, p, dtText("trustSkillHint", "/skill uses approved instructions only. Share no skills containing private information. Scripts are disabled."), 0)
	var names []string
	for n := range g.skills {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		ui.Row(c.Key("selected-" + n)).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
			sDesc(c, p, n+" · "+g.skills[n], 0).Grow(1).MinWidth(0)
			if chSmallButton(c, p, i18n.T("common.remove", "Remove"), false, false).Clicked() {
				delete(g.skills, n)
			}
		})
		for _, sk := range e.options {
			if sk.Name == n && sk.ID == g.skills[n] && sk.Description != "" {
				sDesc(c, p, sk.Description, 0).MaxLines(4).Ellipsis("…")
				break
			}
		}
	}
	opts := []selOpt{{"", dtText("chooseSkill", "Select enabled skill")}}
	for _, sk := range e.options {
		if g.skills[sk.Name] == "" {
			opts = append(opts, selOpt{sk.ID, sk.Name + " · " + sk.ID})
		}
	}
	if len(opts) > 1 {
		if selected, ok := s.sSelect(c, p, "dt-skill-"+e.id, "", opts); ok && selected != "" {
			for _, sk := range e.options {
				if sk.ID == selected {
					g.skills[sk.Name] = sk.ID
					break
				}
			}
		}
	} else if !e.loading && (e.failed || len(e.options) == 0) {
		sDesc(c, p, dtText("noTrustSkills", "No enabled text skills available."), 0)
	}
	sLabel(c, p, dtText("trustWorkspace", "Local workspace"))
	ws := []selOpt{{"", dtText("noWorkspace", "No file access")}}
	available := false
	for _, w := range st.workspaces {
		if w.IsTemporary || w.ID == "" || (w.RemoteHostID != nil && *w.RemoteHostID != "") {
			continue
		}
		ws = append(ws, selOpt{w.ID, w.Name + " · " + w.Path})
		if g.workspace == w.ID {
			available = true
		}
	}
	if v, ok := s.sSelect(c, p, "dt-workspace-"+e.id, g.workspace, ws); ok && v != g.workspace {
		g.workspace, g.read, g.create = v, false, false
		available = v != ""
	}
	if g.workspace != "" {
		if !available {
			sDesc(c, p, dtText("missingWorkspace", "Workspace unavailable. Choose another workspace or disable file access."), 0).TextColor(p.Destructive)
		}
		if chSwitchRow(c, p, dtText("trustRead", "Read shared documents"), dtText("trustReadHint", "/read can view .txt and .md files in dingtalk-share only."), g.read, nil) {
			g.read = !g.read
		}
		if chSwitchRow(c, p, dtText("trustCreate", "Create text files"), dtText("trustCreateHint", "/save creates new .txt files in dingtalk-inbox. Existing files cannot be overwritten."), g.create, nil) {
			g.create = !g.create
		}
	}
	ui.Row(c).Gap(sgIconX).Wrap().Children(func() {
		disabled := e.robot == "" || (g.workspace != "" && (g.read || g.create) && !available)
		if chSmallButton(c, p, dtText("saveTrust", "Save permissions"), disabled, false).Clicked() && !disabled && e.save(s) {
			form.editor = nil
		}
		if chSmallButton(c, p, i18n.T("common.cancel", "Cancel"), false, false).Clicked() {
			form.editor = nil
		}
	})
}
