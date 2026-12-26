package app

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The live Stream may lag behind edits in the settings window. A missing
// key is supported for older servers and legacy mode.
func dtMatchesRobot(id string, status *api.CHDingtalkStatus) bool {
	return status != nil && (status.DirectoryKey == "" || status.DirectoryKey == fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(id)))))
}

// dtIDs follows the Go channel's ids parser. Do not promote numbers to
// strings or silently drop a list supplied through the CLI as a string.
func dtIDs(value any) []string {
	var ids []string
	switch v := value.(type) {
	case []any:
		for _, x := range v {
			if id, ok := x.(string); ok {
				ids = append(ids, id)
			}
		}
	case []string:
		ids = slices.Clone(v)
	case string:
		ids = strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '，' || r == '\n' || r == ' ' })
	}
	out := ids[:0]
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

var dtUnionFormat = lazyre.New(`^[A-Za-z0-9_$:+/=.-]{1,256}$`)

func dtValidUnion(id string) bool {
	return dtUnionFormat.MatchString(id) && !strings.HasPrefix(strings.ToLower(id), "nick:")
}

type dtAccess uint8

const (
	dtBlocked dtAccess = iota
	dtMember
	dtTrusted
	dtAdmin
	dtInactive // administrator-only or malformed legacy entry, no access
)

type dtPerson struct {
	api.CHDingtalkSender
	role dtAccess
}

type dtMemberState struct {
	query, addID      string
	page              int
	pendingID, verify string
	from, to          dtAccess
	editor            *dtGrantEditor
}

func dtText(key, fallback string, args ...any) string {
	return i18n.T("settings.dingtalk."+key, fallback, args...)
}

// The current editable lists determine access. Status is only a source of
// display details and suggestions, including on an older server.
func dtPeople(s *settingsWindow, status *api.CHDingtalkStatus, query string) []dtPerson {
	members := dtIDs(s.get("dingtalk.allowedUnionIds"))
	admins := dtIDs(s.get("dingtalk.adminUnionIds"))
	info := make(map[string]api.CHDingtalkSender)
	if status != nil {
		for _, row := range status.RecentSenders {
			if dtValidUnion(row.UnionID) {
				info[row.UnionID] = row
			}
		}
	}
	query = strings.ToLower(strings.TrimSpace(query))
	seen := make(map[string]bool)
	var rows []dtPerson
	add := func(id string, role dtAccess) {
		if seen[id] || id == "" {
			return
		}
		seen[id] = true
		row := info[id]
		row.UnionID = id
		if query != "" && !strings.Contains(strings.ToLower(id+"\n"+row.Nick+"\n"+row.CorpID), query) {
			return
		}
		rows = append(rows, dtPerson{row, role})
	}
	grants := dtGrants(s)
	adminSet := make(map[string]bool, len(admins))
	for _, id := range admins {
		adminSet[id] = true
	}
	for _, id := range members {
		switch {
		case !dtValidUnion(id):
			add(id, dtInactive)
		case adminSet[id]:
			add(id, dtAdmin)
		case grants[id].active():
			add(id, dtTrusted)
		default:
			add(id, dtMember)
		}
	}
	for _, id := range admins {
		add(id, dtInactive)
	}
	if status != nil {
		for _, v := range status.Blocked {
			if v.Kind != "union" || !dtValidUnion(v.ID) {
				continue
			}
			if _, ok := info[v.ID]; !ok {
				info[v.ID] = api.CHDingtalkSender{UnionID: v.ID, Nick: v.Preview, LastSeenAt: v.At}
			}
			add(v.ID, dtBlocked)
		}
	}
	return rows
}

// dtChangeRole always updates both lists in the same save. A revoked or
// stale administrator entry can never grant Agent access on a later add.
func dtChangeRole(s *settingsWindow, id string, to dtAccess, verify string) bool {
	if !s.on("dingtalk.strictAccess") || id == "" || (to != dtBlocked && !dtValidUnion(id)) {
		return false
	}
	members := dtIDs(s.get("dingtalk.allowedUnionIds"))
	admins := dtIDs(s.get("dingtalk.adminUnionIds"))
	has := slices.Contains(members, id)
	remove := func(v string) bool { return v == id }
	switch to {
	case dtAdmin:
		if !has || verify != id || slices.Contains(admins, id) {
			return false
		}
		admins = append(admins, id)
	case dtMember:
		if !has {
			members = append(members, id)
		}
		admins = slices.DeleteFunc(admins, remove)
	case dtBlocked:
		members = slices.DeleteFunc(members, remove)
		admins = slices.DeleteFunc(admins, remove)
	default:
		return false
	}
	chUpdateFields(s, "dingtalk", map[string]any{"allowedUnionIds": chAnyList(members), "adminUnionIds": chAnyList(admins), "trustedMembers": dtWithoutGrant(s, id)})
	return true
}

func (a *App) chDingtalkMembers(c *ui.Context, p *theme.Palette, st *chState) {
	dt := &st.dt
	s, form := &a.sw, &dt.members
	chCard(c, p, sgStackY, func() {
		sLabel(c, p, dtText("memberList", "Members and access"))
		sDesc(c, p, dtText("memberHint", "An empty list blocks everyone. For missing UnionIDs in private chats, grant read access to member information."), 0)
		ui.Row(c).AlignItems(ui.Center).Gap(sgIconX).Children(func() {
			in := chMonoInput(c.Key("add-member"), p, &form.addID, "UnionID")
			id := strings.TrimSpace(form.addID)
			valid := dtValidUnion(id)
			exists := slices.Contains(dtIDs(s.get("dingtalk.allowedUnionIds")), id)
			add := chSmallButton(c, p, dtText("addMember", "Add member"), !valid || exists, false)
			if valid && !exists && (in.Submitted() || add.Clicked()) && dtChangeRole(s, id, dtMember, "") {
				*form = dtMemberState{query: id}
			}
		})
		if id := strings.TrimSpace(form.addID); id != "" && !dtValidUnion(id) {
			sDesc(c, p, dtText("invalidUnion", "Enter one valid UnionID."), 0).TextColor(p.Destructive)
		}
		if g2Input(c.Key("find-member"), p, &form.query, dtText("findMember", "Search nickname, UnionID or organization ID"), 256).Changed() {
			*form = dtMemberState{query: form.query, addID: form.addID}
		}
		rows := dtPeople(s, dt.status, form.query)
		if len(rows) == 0 {
			sDesc(c, p, dtText("noMembers", "No matching members or recent requests."), 0)
			return
		}
		const pageSize = 6
		last := (len(rows) - 1) / pageSize
		form.page = min(form.page, last)
		start := form.page * pageSize
		for _, person := range rows[start:min(start+pageSize, len(rows))] {
			a.dtMemberRow(c.Key("person-"+person.UnionID), p, st, person)
		}
		if last > 0 {
			ui.Row(c).AlignItems(ui.Center).Gap(sgIconX).Children(func() {
				if chSmallButton(c, p, dtText("prevPage", "Previous"), form.page == 0, false).Clicked() {
					form.editor = nil
					form.page--
					form.pendingID, form.verify = "", ""
				}
				sDesc(c, p, fmt.Sprintf("%d / %d", form.page+1, last+1), 0)
				if chSmallButton(c, p, dtText("nextPage", "Next"), form.page == last, false).Clicked() {
					form.editor = nil
					form.page++
					form.pendingID, form.verify = "", ""
				}
			})
		}
	})
}

func (a *App) dtMemberRow(c *ui.Context, p *theme.Palette, st *chState, person dtPerson) {
	s, form := &a.sw, &st.dt.members
	id := person.UnionID
	label := dtText("pendingRole", "Not authorized")
	switch person.role {
	case dtMember:
		label = dtText("chatRole", "Chat only")
	case dtTrusted:
		label = dtText("trustedRole", "Trusted member")
	case dtAdmin:
		label = dtText("adminRole", "Administrator")
	case dtInactive:
		label = dtText("inactiveRole", "Inactive entry")
	}
	ui.Column(c).Gap(sgTextY).Padding(sgIconX).Background(p.Muted.Alpha(0.48)).Radius(radiusMd).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(sgIconX).Children(func() {
			name := person.Nick
			if name == "" {
				name = dtText("unknownName", "Unknown nickname")
			}
			sLabel(c, p, name).Grow(1).MinWidth(0).MaxLines(1).Ellipsis("…")
			sDesc(c, p, label, 0).Shrink(0).TextColor(p.Foreground)
		})
		ui.Text(c, id).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground)
		org, seen := "—", "—"
		if person.CorpID != "" && person.CorpID != "-" {
			org = person.CorpID
		}
		if person.LastSeenAt > 0 {
			seen = chAgo(person.LastSeenAt, true)
		}
		sDesc(c, p, dtText("senderDetails", "Organization {{org}} · Last contact {{ago}}", "org", org, "ago", seen), 0)
		if form.editor != nil && form.editor.id == id && (person.role == dtMember || person.role == dtTrusted) {
			dtGrantPanel(c.Key("grant"), p, s, st)
			return
		}
		if form.pendingID == id && form.from == person.role {
			if form.to == dtAdmin {
				sDesc(c, p, dtText("adminHint", "Admins have full Agent and file access. Group replies are public to the group. Re-enter the UnionID to confirm."), 0)
				chMonoInput(c.Key("verify"), p, &form.verify, "UnionID")
			}
			ui.Row(c).Wrap().Gap(sgIconX).Children(func() {
				text := dtText("confirmRevoke", "Confirm removal")
				if form.to == dtAdmin {
					text = dtText("confirmAdmin", "Confirm administrator")
				}
				if chDangerButton(c, p, text, 24, form.to == dtAdmin && form.verify != id, false, nil).Clicked() {
					dtChangeRole(s, id, form.to, form.verify)
					form.pendingID, form.verify = "", ""
				}
				if chSmallButton(c, p, i18n.T("common.cancel", "Cancel"), false, false).Clicked() {
					form.pendingID, form.verify = "", ""
				}
			})
			return
		}
		ui.Row(c).Wrap().Gap(sgIconX).Children(func() {
			switch person.role {
			case dtBlocked:
				if chSmallButton(c, p, dtText("allowMember", "Allow chat"), false, false).Clicked() {
					dtChangeRole(s, id, dtMember, "")
				}
				return
			case dtMember, dtTrusted:
				if chSmallButton(c, p, dtText("trustEdit", "Permissions"), dtRobot(s) == "", false).Clicked() {
					a.openDTGrant(st, id)
				}
				if person.role == dtTrusted && chSmallButton(c, p, dtText("demote", "Limit to chat"), false, false).Clicked() {
					dtChangeRole(s, id, dtMember, "")
				}
				if chSmallButton(c, p, dtText("makeAdmin", "Grant admin"), false, false).Clicked() {
					form.editor = nil
					form.pendingID, form.from, form.to, form.verify = id, person.role, dtAdmin, ""
				}
			case dtAdmin:
				if chSmallButton(c, p, dtText("demote", "Limit to chat"), false, false).Clicked() {
					dtChangeRole(s, id, dtMember, "")
				}
			}
			if chDangerButton(c, p, dtText("revoke", "Remove"), 24, false, false, nil).Clicked() {
				form.editor = nil
				form.pendingID, form.from, form.to, form.verify = id, person.role, dtBlocked, ""
			}
		})
	})
}
