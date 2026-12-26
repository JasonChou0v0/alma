package dingtalk

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

var errMemberFile = errors.New("member file unavailable")

// Single local filename. No dotfiles, alternate streams, subdirectories,
// executable suffixes, or names interpreted specially on Windows.
func sharedName(name string, create bool) bool {
	if !filepath.IsLocal(name) || len(name) > 160 {
		return false
	}
	ext := filepath.Ext(name)
	if ext != ".txt" && (create || ext != ".md") {
		return false
	}
	stem := strings.TrimSuffix(name, ext)
	if stem == "" || strings.TrimSpace(stem) != stem {
		return false
	}
	for _, r := range stem {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" _-", r) {
			return false
		}
	}
	return true
}

// Never resolve an absent binding to the personal default workspace.
func workspaceAction(ctx context.Context, db *sql.DB, id string, a memberAction, current func() bool) (string, error) {
	if db == nil || id == "" || (a.kind != "read" && a.kind != "create") || !sharedName(a.argument, a.kind == "create") {
		return "", errMemberFile
	}
	var path string
	if err := db.QueryRowContext(ctx, `SELECT path FROM workspaces WHERE id=? AND COALESCE(remote_host_id,'')='' AND is_temporary=0`, id).Scan(&path); err != nil || !filepath.IsAbs(path) || filepath.Dir(path) == path {
		return "", errMemberFile
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || !current() {
		return "", errMemberFile
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return "", errMemberFile
	}
	defer root.Close()
	folder := "dingtalk-share"
	if a.kind == "create" {
		if len(a.body) > 32768 || !utf8.ValidString(a.body) || strings.ContainsRune(a.body, 0) || !current() {
			return "", errMemberFile
		}
		folder = "dingtalk-inbox"
		if err := root.Mkdir(folder, 0700); err != nil && !os.IsExist(err) {
			return "", errMemberFile
		}
	}
	before, err := root.Lstat(folder)
	if err != nil || !before.IsDir() {
		return "", errMemberFile
	}
	dir, err := root.OpenRoot(folder)
	if err != nil {
		return "", errMemberFile
	}
	defer dir.Close()
	after, err := dir.Stat(".")
	if err != nil || !os.SameFile(before, after) || !current() {
		return "", errMemberFile
	}
	if a.kind == "create" {
		f, err := dir.OpenFile(a.argument, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return "", errMemberFile
		}
		_, writeErr := io.WriteString(f, a.body)
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil {
			return "", errMemberFile
		}
		return "已新建 " + a.argument, nil
	}
	const maxBytes = 8000
	before, err = dir.Lstat(a.argument)
	if err != nil || !before.Mode().IsRegular() || before.Size() > maxBytes {
		return "", errMemberFile
	}
	f, err := dir.Open(a.argument)
	if err != nil {
		return "", errMemberFile
	}
	defer f.Close()
	after, err = f.Stat()
	if err != nil || !os.SameFile(before, after) || !after.Mode().IsRegular() || !current() {
		return "", errMemberFile
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(data) > maxBytes || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return "", errMemberFile
	}
	return string(data), nil
}
