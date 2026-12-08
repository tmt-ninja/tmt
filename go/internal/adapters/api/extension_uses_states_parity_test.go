//go:build darwin || linux

package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

// extensionUsesRelease lays one managed release of an official extension
// under prefix by hand, as native_install leaves it after an install from a
// local archive: the release directory with its payload and receipt, the
// current link and the command link. Nothing is installed; both runtimes read
// it as a verified installation (TestExtensionListingUsesPrivatePrefixReceipts
// holds the same layout for `extension ls`).
func extensionUsesRelease(t *testing.T, prefix, name, id, version, uses string) (directory string) {
	t.Helper()
	binary := "tmt-" + name
	root := filepath.Join(prefix, "lib", binary)
	directory = filepath.Join(root, "releases", id)
	for _, made := range []string{directory, filepath.Join(prefix, "bin")} {
		if err := os.MkdirAll(made, 0700); err != nil {
			t.Fatal(err)
		}
	}
	hashes := map[string]string{}
	write := func(file string, body []byte, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(directory, file), body, mode); err != nil {
			t.Fatal(err)
		}
		hashes[file] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	// The stand-in command only fails: no row may run it.
	write(binary, []byte("#!/bin/sh\nexit 97\n"), 0700)
	for _, file := range []string{"LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
		write(file, []byte("private "+name+" fixture: "+file), 0600)
	}
	if uses != "" {
		write("TMT-USES.json", []byte(uses), 0600)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skip("no native artifact for this platform")
	}
	// A receipt's channel agrees with its version: alpha for an alpha
	// pre-release, stable for a plain version.
	channel := "stable"
	if strings.Contains(version, "-alpha") {
		channel = "alpha"
	}
	receipt, err := json.Marshal(map[string]any{
		"schema_version": 1, "release_id": id, "prefix": prefix, "version": version, "channel": channel, "pinned_version": version,
		"archive": binary + "-" + target + ".tar.gz", "archive_sha256": strings.Repeat("0", 64), "target": target,
		"source": "local-archive", "file_sha256": hashes,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "receipt.json"), receipt, 0600); err != nil {
		t.Fatal(err)
	}
	for destination, link := range map[string]string{
		filepath.Join("releases", id):                         filepath.Join(root, "current"),
		filepath.Join("..", "lib", binary, "current", binary): filepath.Join(prefix, "bin", binary),
	} {
		if err := os.Symlink(destination, link); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

// extensionUsesTree lists every entry under prefix with its kind, link text
// or size, so a row that wrote anything is seen.
func extensionUsesTree(t *testing.T, prefix string) []string {
	t.Helper()
	var entries []string
	err := filepath.WalkDir(prefix, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		detail := fmt.Sprint(info.Size())
		if info.Mode()&os.ModeSymlink != 0 {
			if detail, err = os.Readlink(path); err != nil {
				return err
			}
		} else if info.IsDir() {
			detail = "dir"
		}
		entries = append(entries, fmt.Sprintf("%s %s %s", strings.TrimPrefix(path, prefix), info.Mode(), detail))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// TestAPIExtensionUsesStatesMatchNative asks extensions.uses for every state
// an optional use can be in, on both runtimes, and compares the exact answer.
// The valid-input pair reaches this operation only on a world without any
// installation; here the caller is installed and the extension it needs is
// absent, current, too old, damaged or half removed. The operation only
// reads: after every answer the prefix is unchanged.
func TestAPIExtensionUsesStatesMatchNative(t *testing.T) {
	const declaration = `{"version":1,"uses":[` +
		`{"feature":"attention","label":"Board","extension":"digest","requires":">=1.0.0"},` +
		`{"feature":"preview","label":"Page preview","extension":"colab","requires":">=1.0.0"},` +
		`{"feature":"relay","label":"Remote relay","extension":"remote","requires":">=2.0.0"}]}`
	// One answer per row: stdout, stderr and exit status.
	want := []string{
		`needed extension never installed: {"feature":"attention","label":"Board","extension":"digest","requires":">=1.0.0","available":false,"installed":null,"reason":"missing","hint":"Board needs the Digest extension: tmt extension install digest --yes"}||0`,
		`needed extension current: {"feature":"preview","label":"Page preview","extension":"colab","requires":">=1.0.0","available":true,"installed":"1.5.0","reason":null,"hint":""}||0`,
		`needed extension older than the minimum: {"feature":"relay","label":"Remote relay","extension":"remote","requires":">=2.0.0","available":false,"installed":"1.9.0-alpha.2","reason":"tooOld","hint":"Remote relay needs Remote 2.0.0 or newer (installed 1.9.0-alpha.2): tmt extension upgrade remote --yes"}||0`,
		`feature the caller does not declare: {"error":{"code":"EXTENSION_USE_UNDECLARED","message":"ops declares no optional use named nothing."}}||1`,
		`caller without an installation: {"error":{"code":"EXTENSION_USE_UNDECLARED","message":"digest has no managed installation to read its optional uses from."}}||1`,
		`needed extension's payload edited: {"feature":"preview","label":"Page preview","extension":"colab","requires":">=1.0.0","available":false,"installed":null,"reason":"damaged","hint":"Page preview needs the Colab extension, which is installed but damaged: run tmt extension ls for its repair"}||0`,
		`needed extension's command link removed: {"feature":"relay","label":"Remote relay","extension":"remote","requires":">=2.0.0","available":false,"installed":null,"reason":"missing","hint":"Remote relay needs the Remote extension: tmt extension install remote --yes"}||0`,
		`command link with no installation behind it: {"feature":"attention","label":"Board","extension":"digest","requires":">=1.0.0","available":false,"installed":null,"reason":"missing","hint":"Board needs the Digest extension: tmt extension install digest --yes"}||0`,
		`installation directory without a current release: {"feature":"attention","label":"Board","extension":"digest","requires":">=1.0.0","available":false,"installed":null,"reason":"missing","hint":"Board needs the Digest extension: tmt extension install digest --yes"}||0`,
		`current release without a receipt: {"feature":"attention","label":"Board","extension":"digest","requires":">=1.0.0","available":false,"installed":null,"reason":"damaged","hint":"Board needs the Digest extension, which is installed but damaged: run tmt extension ls for its repair"}||0`,
		`caller's payload edited: {"error":{"code":"API_UNAVAILABLE","message":"Operation could not be confirmed. For a write, inspect its operation receipt or current revision before retrying."}}||1`,
	}
	answers := map[string][]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		// A receipt names its prefix by the resolved path.
		home, err := filepath.EvalSymlinks(w.env["HOME"])
		if err != nil {
			t.Fatal(err)
		}
		prefix := filepath.Join(home, ".local")
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		ops := extensionUsesRelease(t, prefix, "ops", "11111111-1111-4111-8111-111111111111", "1.0.0", declaration)
		colab := extensionUsesRelease(t, prefix, "colab", "22222222-2222-4222-8222-222222222222", "1.5.0", "")
		extensionUsesRelease(t, prefix, "remote", "33333333-3333-4333-8333-333333333333", "1.9.0-alpha.2", "")
		var got []string
		ask := func(row, extension, feature string) {
			t.Helper()
			before := extensionUsesTree(t, prefix)
			envelope := fmt.Sprintf(`{"version":1,"operation":"extensions.uses","input":{"extension":%q,"feature":%q}}`, extension, feature)
			res := w.runCli([]byte(envelope), "api")
			if after := extensionUsesTree(t, prefix); !slices.Equal(before, after) {
				t.Errorf("%s: the prefix changed\nbefore: %q\n after: %q", row, before, after)
			}
			answer := fmt.Sprintf("%s: %s|%s|%d", row, strings.TrimSpace(string(res.Stdout)), res.Stderr, res.ExitCode)
			t.Log(w.rt.name, answer)
			got = append(got, answer)
		}
		ask("needed extension never installed", "ops", "attention")
		ask("needed extension current", "ops", "preview")
		ask("needed extension older than the minimum", "ops", "relay")
		ask("feature the caller does not declare", "ops", "nothing")
		ask("caller without an installation", "digest", "attention")

		// The states between installed and absent, without a second install.
		must(os.WriteFile(filepath.Join(colab, "LICENSE"), []byte("edited after the receipt"), 0600))
		ask("needed extension's payload edited", "ops", "preview")
		must(os.Remove(filepath.Join(prefix, "bin", "tmt-remote")))
		ask("needed extension's command link removed", "ops", "relay")
		must(os.Symlink(filepath.Join("..", "lib", "tmt-digest", "current", "tmt-digest"), filepath.Join(prefix, "bin", "tmt-digest")))
		ask("command link with no installation behind it", "ops", "attention")
		must(os.Mkdir(filepath.Join(prefix, "lib", "tmt-digest"), 0700))
		ask("installation directory without a current release", "ops", "attention")
		must(os.MkdirAll(filepath.Join(prefix, "lib", "tmt-digest", "releases", "44444444-4444-4444-8444-444444444444"), 0700))
		must(os.Symlink(filepath.Join("releases", "44444444-4444-4444-8444-444444444444"), filepath.Join(prefix, "lib", "tmt-digest", "current")))
		ask("current release without a receipt", "ops", "attention")

		// The caller's own installation damaged: its uses cannot be read.
		must(os.WriteFile(filepath.Join(ops, "LICENSE"), []byte("edited after the receipt"), 0600))
		ask("caller's payload edited", "ops", "attention")
		answers[w.rt.name] = got
	})
	if got := answers["go"]; !slices.Equal(got, want) {
		t.Errorf("Go answers:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, answer := range answers["go"] {
		if i >= len(native) || answer != native[i] {
			t.Errorf("extensions.uses differs\n    go: %s\nnative: %s", answer, strings.Join(native[min(i, len(native)):min(i+1, len(native))], ""))
		}
	}
}
