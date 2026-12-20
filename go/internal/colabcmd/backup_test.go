package colabcmd

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
)

func decoded(t *testing.T, raw []byte) (out object) {
	t.Helper()
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return out
}

func TestOffReportsRecoveryPagesOnlyToTheLocalCaller(t *testing.T) {
	was := pageowner.ForTests
	pageowner.ForTests = nil
	t.Cleanup(func() { pageowner.ForTests = was })
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Keep this page", "--no-open")["pageId"].(string)
	run("block", "insert", id, "--type", "paragraph", "--text", "Keep these words")
	dashboard := run("dashboard", "create", "--title", "Never moved")["pageId"].(string)
	out := c.out.(*bytes.Buffer)
	set := func(action string) object {
		t.Helper()
		out.Reset()
		if err := c.settings(t.Context(), []string{"page-store", action}); err != nil {
			t.Fatal(err)
		}
		return decoded(t, out.Bytes())
	}
	set("on")
	db, err := sql.Open("sqlite", filepath.Join(c.root, "colab", "space.db")+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), "UPDATE receipts SET payload=zeroblob(length(payload)) WHERE page IN (?,?) AND payload IS NOT NULL", id, dashboard)
	if err = errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	off := set("off")
	ids, _ := off["recoveryPages"].([]any)
	unreadable, _ := off["unreadablePages"].([]any)
	if len(ids) != 1 || ids[0] != id || len(unreadable) != 1 || unreadable[0] != dashboard || off["pageStore"].(object)["state"] != "off" {
		t.Fatal(off)
	}
	warning := off["warning"].(string)
	if !strings.Contains(warning, "only readable block copies") || !strings.Contains(warning, "Keep pages.db") || !strings.Contains(warning, "no copy in pages.db") {
		t.Fatal(warning)
	}
	dry := set("dry-run")
	for _, page := range []string{id, dashboard} {
		if dry["ready"] != false || strings.Contains(out.String(), page) || bytes.Contains(readSettings(c.root), []byte(page)) {
			t.Fatal("expected an incomplete check without page IDs", dry)
		}
	}
}

func TestBackupAndPageStoreCommands(t *testing.T) {
	was := pageowner.ForTests
	pageowner.ForTests = nil
	t.Cleanup(func() { pageowner.ForTests = was })
	c, run := testLocalCommand(t)
	out := c.out.(*bytes.Buffer)
	setting := func(args ...string) object {
		t.Helper()
		out.Reset()
		if err := c.settings(t.Context(), args); err != nil {
			t.Fatal(err)
		}
		return decoded(t, out.Bytes())["pageStore"].(object)
	}
	if err := c.settings(t.Context(), []string{"page-store", "on"}); err == nil || !strings.Contains(err.Error(), "run tmt colab serve once") {
		t.Fatal(err)
	}
	before := run("page", "create", "--title", "Before", "--no-open")["pageId"].(string)
	run("block", "insert", before, "--type", "question", "--text", "Which day?", "--props", `{"kind":"short","description":"For the meeting."}`)
	run("archive", before, "--yes")
	dashboard := run("dashboard", "create", "--title", "Reading list")["pageId"].(string)
	out.Reset()
	if err := c.settings(t.Context(), []string{"page-store", "dry-run"}); err != nil {
		t.Fatal(err)
	}
	dry := decoded(t, out.Bytes())
	kinds := dry["kinds"].(object)
	if dry["ready"] != true || kinds["blocks"].(object)["archived"] != 1.0 || kinds["shell"].(object)["active"] != 1.0 {
		t.Fatal(dry)
	}
	if got := setting(); len(got) != 1 || got["state"] != "off" {
		t.Fatal(got)
	}
	on := setting("page-store", "on")
	if on["move"].(object)["check"].(object)["contentHash"] != dry["contentHash"] || on["backup"] == nil || on["removeBackupAt"] == nil {
		t.Fatal(on)
	}
	if !strings.Contains(out.String(), "Start Colab with tmt colab serve") {
		t.Fatal(out)
	}
	key, _ := on["keyFile"].(string)
	if on["state"] != "on" || on["sinceMs"] == nil || key != filepath.Join(c.root+".keys", filepath.Base(key)) {
		t.Fatal(on)
	}
	if info, err := os.Stat(key); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info, err)
	}
	if again := setting("page-store", "on"); again["sinceMs"] != on["sinceMs"] {
		t.Fatal("turning it on again replaced a verified switch", again)
	}
	run("page", "create", "--title", "After", "--no-open")

	saved := filepath.Join(t.TempDir(), "saved")
	for _, args := range [][]string{{}, {"a", "b"}, {"--all"}, {""}} {
		if err := c.backup(t.Context(), args); !errors.Is(err, errInputInvalid) {
			t.Fatal(args, err)
		}
	}
	out.Reset()
	if err := c.backup(t.Context(), []string{saved}); err != nil {
		t.Fatal(err)
	}
	report := decoded(t, out.Bytes())
	if filepath.Base(report["folder"].(string)) != "saved" || report["pages"] != 3.0 || report["keyFile"] != key || !strings.Contains(report["warning"].(string), "as secret as") {
		t.Fatal(report)
	}
	c.json = false
	out.Reset()
	if err := c.backup(t.Context(), []string{saved + "2"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"pages", key, "The key file is not in the backup", "Never sync it to cloud storage unencrypted", "Browsers that you paired are not in it"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("%q is not in:\n%s", want, out)
		}
	}
	c.json = true
	if off := setting("page-store", "off"); off["state"] != "off" || !strings.Contains(out.String(), "Earlier texts and removed blocks") {
		t.Fatal(off)
	}
	if run("dashboard", "read", dashboard)["title"] != "Reading list" || len(run("page", "read", before)["questionStates"].([]any)) != 1 {
		t.Fatal("shell or archived question lost")
	}
	if err := c.settings(t.Context(), []string{"page-store", "maybe"}); !errors.Is(err, errInputInvalid) {
		t.Fatal(err)
	}
	// With the key gone its pages are safe in space.db, and it stays off.
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if err := c.settings(t.Context(), []string{"page-store", "on"}); err == nil || !strings.Contains(err.Error(), "is missing") {
		t.Fatal(err)
	}
	if got := setting(); got["state"] != "off" {
		t.Fatal(got)
	}
}

// A space that people used before November 2026 can be backed up and edited (#8424).
func TestBackupOfAnOldSpace(t *testing.T) {
	c, run := testLocalCommand(t)
	recorded := filepath.Join("..", "adapters", "colab", "page", "testdata", "october-store")
	file, err := os.Open(filepath.Join(recorded, "space-30.db.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	space, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(filepath.Join(recorded, "owner.test-key"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(c.root, "colab"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"space.db": space, "owner.key": key} {
		if err := os.WriteFile(filepath.Join(c.root, "colab", name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := c.out.(*bytes.Buffer)
	out.Reset()
	if err := c.backup(t.Context(), []string{filepath.Join(t.TempDir(), "saved")}); err != nil {
		t.Fatal(err)
	}
	if report := decoded(t, out.Bytes()); report["pages"] != 2.0 {
		t.Fatal(report)
	}
	const page = "36d3cbb2-38af-4081-8bd6-34ceda57300b"
	run("page", "patch", page, "--find", "Written in October", "--replace", "Edited in December")
	run("page", "compact", page)
	if got := run("page", "read", page); !strings.Contains(got["source"].(string), "Edited in December") {
		t.Fatal(got)
	}
}
