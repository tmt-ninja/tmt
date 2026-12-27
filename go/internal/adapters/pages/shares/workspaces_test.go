package shares

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var key = strings.Repeat("A", 43)

func TestAddressStaysOnThisComputer(t *testing.T) {
	for address, want := range map[string]string{
		"http://127.0.0.1:7420":      "http://127.0.0.1:7420",
		"http://127.0.0.1:7420/":     "http://127.0.0.1:7420",
		"http://[::1]:7420":          "http://[::1]:7420",
		"http://localhost:7420":      "",
		"http://192.168.0.4:7420":    "",
		"http://0.0.0.0:7420":        "",
		"https://127.0.0.1:7420":     "",
		"http://127.0.0.1":           "",
		"http://127.0.0.1:0":         "",
		"http://127.0.0.1:99999":     "",
		"http://a@127.0.0.1:7420":    "",
		"http://127.0.0.1:7420/x":    "",
		"http://127.0.0.1:7420?a=1":  "",
		"http://127.0.0.1:7420/#a":   "",
		"http://127.0.0.1.evil:7420": "",
		"127.0.0.1:7420":             "",
	} {
		got, err := loopback(address)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q %v", address, got, err)
		}
	}
}

func TestAShareNeverGoesToAnotherWorkspace(t *testing.T) {
	var w Workspaces
	if _, err := w.Find(""); !errors.Is(err, ErrNoWorkspace) {
		t.Fatal(err)
	}
	add := func(name, port string) {
		t.Helper()
		if err := w.Add(Workspace{Name: name, Address: "http://127.0.0.1:" + port, Key: key}); err != nil {
			t.Fatal(err)
		}
	}
	add("home", "7420")
	add("work", "7421")
	add("club", "7422")
	if got, err := w.Find(""); err != nil || got.Name != "home" {
		t.Fatal(got, err)
	}
	if got, err := w.Find("work"); err != nil || got.Address != "http://127.0.0.1:7421" {
		t.Fatal(got, err)
	}
	if got, err := w.Find("wrok"); !errors.Is(err, ErrUnknown) {
		t.Fatal(got, err)
	}
	// Nobody chose the next default, so there is none.
	if err := w.Remove("home"); err != nil {
		t.Fatal(err)
	}
	if got, err := w.Find(""); !errors.Is(err, ErrUnknown) {
		t.Fatal(got, err)
	}
	if err := w.Remove("club"); err != nil || w.Default != "" {
		t.Fatal(err, w.Default)
	}
	if err := w.SetDefault("work"); err != nil || w.Default != "work" {
		t.Fatal(err)
	}
	for want, x := range map[error]Workspace{
		ErrTaken: {Name: "work", Address: "http://127.0.0.1:1", Key: key},
		ErrName:  {Name: "Work", Address: "http://127.0.0.1:1", Key: key},
		ErrKey:   {Name: "next", Address: "http://127.0.0.1:1", Key: key[1:]},
	} {
		if err := w.Add(x); !errors.Is(err, want) {
			t.Errorf("%v: %v", want, err)
		}
	}
}

func TestAFailedChangeStoresNothingAndTheFileIsPrivate(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if w, err := Read(root); err != nil || len(w.List) != 0 {
		t.Fatal(w, err)
	}
	add := func(w *Workspaces) error {
		return w.Add(Workspace{Name: "home", Address: "http://127.0.0.1:7420", Key: key})
	}
	if _, err := Change(t.Context(), root, add); err != nil {
		t.Fatal(err)
	}
	if _, err := Change(t.Context(), root, add); !errors.Is(err, ErrTaken) {
		t.Fatal(err)
	}
	w, err := Read(root)
	if err != nil || len(w.List) != 1 || w.List[0].Key != key || w.Default != "home" {
		t.Fatal(w, err)
	}
	info, err := os.Stat(filepath.Join(root, "colab", fileName))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
}
