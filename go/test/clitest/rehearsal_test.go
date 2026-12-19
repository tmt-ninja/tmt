package clitest

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRehearsalBuildFlagsOnlyTouchTheCLI(t *testing.T) {
	flags := []string{"-trimpath", "-tags=nativecompat"}
	got := rehearsalBuildFlags("../../cmd/tmt", flags)
	if !slices.Contains(got, "-tags=nativecompat,releaserehearsal") {
		t.Fatalf("flags %q lack the rehearsal tag", got)
	}
	public, _ := rehearsalKey()
	want := base64.RawURLEncoding.EncodeToString(public)
	if !strings.Contains(got[len(got)-1], "rehearsalIndexKey="+want) || !strings.Contains(got[len(got)-1], "rehearsalPlainVersion=1") {
		t.Fatalf("the process key is not injected: %q", got[len(got)-1])
	}
	// A build without tags (the isolated flavor) gets only the rehearsal tag: nativecompat would change the flavor.
	if plain := rehearsalBuildFlags("../../cmd/tmt", nil); !slices.Contains(plain, "-tags=releaserehearsal") {
		t.Fatalf("untagged build = %q", plain)
	}
	// A caller's own -ldflags (a version) survives: two -ldflags flags would drop the first.
	merged := rehearsalBuildFlags("../../cmd/tmt", []string{"-tags=nativecompat", "-ldflags=-X x.Version=1.2.3-alpha.4"})
	var withVersion []string
	for _, flag := range merged {
		if strings.HasPrefix(flag, "-ldflags") {
			withVersion = append(withVersion, flag)
		}
	}
	if len(withVersion) != 1 || !strings.Contains(withVersion[0], "x.Version=1.2.3-alpha.4") || !strings.Contains(withVersion[0], "rehearsalIndexKey=") {
		t.Fatalf("ldflags not merged: %q", merged)
	}
	for _, pkg := range []string{"../../cmd/tmt-ops", "./test/fixtures/runtime-caller-fixture", "../../cmd/tmt-driver-herdr"} {
		if other := rehearsalBuildFlags(pkg, flags); !slices.Equal(other, flags) {
			t.Fatalf("%s was rewritten: %q", pkg, other)
		}
	}
}

func TestSignArchiveRecordWritesAVerifiableRecordBesideTheArchive(t *testing.T) {
	dir := t.TempDir()
	archive, manifest := filepath.Join(dir, "private.tar.gz"), filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(archive, []byte("archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, []byte(`{"releases":[{"app_name":"tmt-ops","app_version":"1.2.3-alpha.4"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	signArchiveRecord([]string{"extension", "install", "ops", "--archive", archive, "--manifest", manifest})
	record, err := os.ReadFile(filepath.Join(dir, "tmt-release-record.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Product, Tag string
		Archives     map[string]struct{ Size int }
	}
	if err := json.Unmarshal(record, &parsed); err != nil || parsed.Product != "ops" || parsed.Tag != "tmt-ops-v1.2.3-alpha.4" || len(parsed.Archives) != 3 {
		t.Fatalf("record %s: %v", record, err)
	}
	sidecar, err := os.ReadFile(filepath.Join(dir, "tmt-release-record.json.sig"))
	if err != nil {
		t.Fatal(err)
	}
	var sig struct{ Signature string }
	if err := json.Unmarshal(sidecar, &sig); err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(sig.Signature)
	public, _ := rehearsalKey()
	message := append([]byte("tmt-release-index-v1\x00record\x00"), record...)
	if err != nil || !ed25519.Verify(public, message, raw) {
		t.Fatalf("the sidecar does not verify under the process key: %v", err)
	}
	// Argv that names no pair writes nothing.
	empty := t.TempDir()
	signArchiveRecord([]string{"--archive", filepath.Join(empty, "missing.tar.gz"), "--manifest", filepath.Join(empty, "m.json")})
	if entries, _ := os.ReadDir(empty); len(entries) != 0 {
		t.Fatalf("wrote %v for an absent pair", entries)
	}
}
