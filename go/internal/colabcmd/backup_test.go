package colabcmd

import (
	"bytes"
	"encoding/json"
	"errors"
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
	run("page", "create", "--title", "Before", "--no-open")
	if got := setting(); len(got) != 1 || got["state"] != "off" {
		t.Fatal(got)
	}
	on := setting("page-store", "on")
	if !strings.Contains(out.String(), "tmt colab stop, then tmt colab serve") {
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
		t.Fatal("turning it on again leaves out the pages made since", again)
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
	if filepath.Base(report["folder"].(string)) != "saved" || report["pages"] != 2.0 || report["keyFile"] != key || !strings.Contains(report["warning"].(string), "as secret as") {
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
	if off := setting("page-store", "off"); off["state"] != "off" {
		t.Fatal(off)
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
