package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestApprovedCatalogReadOnly(t *testing.T) {
	e := setup(t)
	dir := write(t, e.bundled, "review", md("review", "example", "", "approved"))
	copyDir := write(t, filepath.Join(e.home, ".agents", "skills"), "review", string(markedSkillMd([]byte(md("review", "example", "", "old copy")))))
	copyPath := filepath.Join(copyDir, "SKILL.md")
	before, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.Exec(`INSERT INTO app_settings VALUES ('default','{}')`); err != nil {
		t.Fatal(err)
	}
	id := skillID(dir)
	call := func() (string, error) { return e.svc.ApprovedText(t.Context(), id, "review") }
	if got, err := call(); err != nil || got != "approved" {
		t.Fatal(got, err)
	}
	after, err := os.ReadFile(copyPath)
	if err != nil || string(after) != string(before) || e.svc.everLoaded || len(e.br.effects) > 0 {
		t.Fatal("lookup changed agent copy or global cache")
	}
	if _, err = e.db.Exec(`INSERT INTO skills VALUES (?,?,0,1,'u')`, id, dir); err != nil {
		t.Fatal(err)
	}
	if _, err = call(); err == nil {
		t.Fatal("accepted disabled skill")
	}
	if _, err = e.db.Exec(`ALTER TABLE skills RENAME TO unavailable_skills`); err != nil {
		t.Fatal(err)
	}
	if _, err = call(); err == nil {
		t.Fatal("missing state treated as enabled")
	}
}

func TestApprovedTextOnly(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "SKILL.md")
	id := skillID(dir)
	sk := jsonx.NewObject()
	sk.Set("id", id)
	sk.Set("path", dir)
	sk.Set("name", "review")
	sk.Set("enabled", true)
	all := []*jsonx.Object{sk}
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("---\nname: review\ndescription: Example\n---\nRead carefully.")
	if body, err := approvedBody(all, id, "review"); err != nil || body != "Read carefully." {
		t.Fatal(body, err)
	}
	reject := func(uid, n string) {
		t.Helper()
		if body, err := approvedBody(all, uid, n); err == nil || body != "" {
			t.Error("accepted unapproved skill")
		}
	}
	reject("other", "review")
	reject(id, "another")
	sk.Set("enabled", false)
	reject(id, "review")
	sk.Set("enabled", true)
	write("---\nname: different\ndescription: Example\n---\nRenamed")
	reject(id, "review")
	write(strings.Repeat("x", 32769))
	reject(id, "review")
	if err := os.Rename(name, name+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("SKILL.md.bak", name); err != nil {
		t.Fatal(err)
	}
	reject(id, "review")
}
