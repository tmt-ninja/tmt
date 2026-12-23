package remotestore

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func accessCode(t *testing.T, root string) string {
	t.Helper()
	err := CheckAccess(root)
	if err == nil {
		return ""
	}
	var refusal *remoteprotocol.Error
	if !errors.As(err, &refusal) {
		t.Fatalf("access error = %v", err)
	}
	return refusal.Code
}

func TestAccessIsOffOnlyByChoiceOrDamage(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	if code := accessCode(t, root); code != "" {
		t.Fatalf("new home = %s", code)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("a check created state: %v", err)
	}
	if err := SetAccess(root, true); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "remote", settingsLeaf)
	for body, want := range map[string]string{
		`{}`:                               "",
		`{"open":false,"future":1}`:        "",
		`{"open":1,"sessionsPerDevice":0}`: "",
		`{"enabled":true}`:                 "",
		`{"enabled":false}`:                AccessOff,
		`{"enabled":null}`:                 AccessDamaged,
		`{"enabled":"false"}`:              AccessDamaged,
		`{"enabled":0}`:                    AccessDamaged,
		`{"enabled":true`:                  AccessDamaged,
		``:                                 AccessDamaged,
		`[]`:                               AccessDamaged,
	} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if got := accessCode(t, root); got != want {
			t.Errorf("%s = %q; want %q", body, got, want)
		}
	}
	if err := errors.Join(os.WriteFile(file, []byte(`{}`), 0600), os.Chmod(file, 0644)); err != nil {
		t.Fatal(err)
	}
	if got := accessCode(t, root); got != AccessDamaged {
		t.Errorf("unsafe file = %q", got)
	}
	if err := errors.Join(os.Remove(file), os.Symlink(filepath.Join(root, "elsewhere"), file)); err != nil {
		t.Fatal(err)
	}
	if got := accessCode(t, root); got != AccessDamaged {
		t.Errorf("symlink = %q", got)
	}
}

func TestOnlyAccessRepairsADamagedFile(t *testing.T) {
	root := t.TempDir()
	if err := SetAccess(root, false); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "remote", settingsLeaf)
	body := func() string {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	limit := uint64(3)
	others := map[string]func() error{
		"open":     func() error { _, err := SetOpen(root, false); return err },
		"sessions": func() error { _, err := SetSessionsPerDevice(root, &limit); return err },
		"name":     func() error { _, err := SetRemoteName(root, "Studio"); return err },
	}
	for name, write := range others {
		if err := write(); err != nil || accessCode(t, root) != AccessOff {
			t.Fatalf("%s changed off: %v, %s", name, err, body())
		}
	}
	if want := `"sessionsPerDevice":3`; len(body()) < len(want) {
		t.Fatalf("settings = %s", body())
	}
	for _, damaged := range []string{"", `{"enabled":false`} {
		for name, write := range others {
			if err := os.WriteFile(file, []byte(damaged), 0600); err != nil {
				t.Fatal(err)
			}
			if err := write(); err == nil || body() != damaged {
				t.Fatalf("%s repaired %q: %v, %s", name, damaged, err, body())
			}
		}
	}
	for _, on := range []bool{false, true} {
		if err := os.WriteFile(file, []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := SetAccess(root, on); err != nil || (accessCode(t, root) == "") != on {
			t.Fatalf("repair to %t: %v, %s", on, err, body())
		}
	}
}
