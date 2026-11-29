package exthooks

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestConsentInventoryRefusesInvalidAndLinkedRecords(t *testing.T) {
	root := home.Root{Dir: filepath.Join(t.TempDir(), "state")}
	if rows, err := List(root); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("absent consent: %v, %v", rows, err)
	}
	if _, err := os.Stat(root.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("list provisioned consent root: %v", err)
	}
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root.Dir, consentName)
	for _, tt := range []struct {
		name, body, code string
	}{
		{"missing extensions", `{"version":1}`, "EXTENSION_HOOKS_INVALID"},
		{"explicit null extensions", `{"version":1,"extensions":null}`, "EXTENSION_HOOKS_INVALID"},
		{"future schema", `{"version":2,"extensions":[]}`, "EXTENSION_HOOKS_INVALID"},
		{"truncated record", `{"version":1,"extensions":[{"name":"ops"}]}`, "EXTENSION_HOOKS_INVALID"},
		{"oversized", strings.Repeat(" ", consentLimit+1), "EXTENSION_HOOKS_UNAVAILABLE"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tt.body), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := List(root)
			var fault *Fault
			if !errors.As(err, &fault) || fault.Code != tt.code {
				t.Fatalf("unexpected fault: %v", err)
			}
		})
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "linked-consent")
	if err := os.WriteFile(target, []byte(`{"version":1,"extensions":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	_, err := List(root)
	var fault *Fault
	if !errors.As(err, &fault) || fault.Code != "EXTENSION_HOOKS_UNAVAILABLE" {
		t.Fatalf("linked record: %v", err)
	}
}

func TestConsentAdmitsOnlyUnchangedOwnedExecutable(t *testing.T) {
	bin := t.TempDir()
	path := filepath.Join(bin, "tmt-fixture")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 90\n"), 0700); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := verifiedFingerprint(path)
	if err != nil {
		t.Fatal(err)
	}
	row := Consent{
		Name: "fixture", Path: path, Digest: strings.Repeat("0", 64),
		Fingerprint: fingerprint, Protocol: ProtocolVersion,
		Capabilities: []string{LifecycleCapability, ContextCapability}, ConsentedAtMs: 42,
	}
	body, err := json.Marshal(map[string]any{"version": 1, "extensions": []Consent{row}})
	if err != nil {
		t.Fatal(err)
	}
	root := home.Root{Dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(root.Dir, consentName), body, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := List(root)
	if err != nil || len(got) != 1 || got[0].Name != row.Name || got[0].Path != path ||
		got[0].Digest != row.Digest || got[0].Fingerprint != fingerprint || got[0].ConsentedAtMs != 42 ||
		!slices.Equal(got[0].Capabilities, row.Capabilities) {
		t.Fatalf("native consent roundtrip: %v, %v", got, err)
	}
	if !got[0].Verified(LifecycleCapability) || got[0].Verified("unknown") {
		t.Fatal("capability admission diverged")
	}
	if err := os.Chmod(bin, 0770); err != nil {
		t.Fatal(err)
	}
	if got[0].Verified(LifecycleCapability) {
		t.Fatal("accepted a writable executable directory")
	}
	if err := os.Chmod(bin, 0700); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(bin, "replacement")
	if err := os.WriteFile(replacement, []byte("#!/bin/sh\nexit 90\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if got[0].Verified(LifecycleCapability) {
		t.Fatal("accepted a replaced executable")
	}
}
