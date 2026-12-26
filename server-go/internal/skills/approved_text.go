package skills

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

var errApprovedText = errors.New("approved text skill unavailable")

// ApprovedText loads only the enabled skill selected by its exact ID and
// name. The sender cannot choose a filesystem path or execute bundled code.
func (s *Service) ApprovedText(ctx context.Context, id, name string) (string, error) {
	db := s.db()
	if db == nil || ctx.Err() != nil {
		return "", errApprovedText
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || (!s.envOK && s.Bridge == nil) {
		return "", errApprovedText
	}
	all, err := s.catalog(ctx, db, wsKey{}, true, true)
	if err != nil || ctx.Err() != nil {
		return "", errApprovedText
	}
	return approvedBody(all, id, name)
}

func approvedBody(all []*jsonx.Object, id, name string) (string, error) {
	var dir string
	for _, sk := range all {
		if sk.Val("id") != id || sk.Val("name") != name || sk.Val("enabled") != true {
			continue
		}
		if dir != "" {
			return "", errApprovedText
		}
		dir, _ = sk.Val("path").(string)
	}
	if dir == "" || skillID(dir) != id {
		return "", errApprovedText
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", errApprovedText
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", errApprovedText
	}
	defer root.Close()
	info, err = root.Lstat("SKILL.md")
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32768 {
		return "", errApprovedText
	}
	f, err := root.Open("SKILL.md")
	if err != nil {
		return "", errApprovedText
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return "", errApprovedText
	}
	raw, err := io.ReadAll(io.LimitReader(f, 32769))
	if err != nil || len(raw) > 32768 {
		return "", errApprovedText
	}
	meta, body, ok := parseSkillMd(decodeUTF8(raw))
	if !ok || meta.Val("name") != name || body == "" {
		return "", errApprovedText
	}
	return body, nil
}
