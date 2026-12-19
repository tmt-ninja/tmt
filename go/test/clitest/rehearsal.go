package clitest

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

// An archive install needs a signed release record beside the archive (#8127).
// The CLIs these tests launch are rehearsal builds that also trust one
// throwaway key made here, once per test process and never written anywhere;
// before a command that names an archive and its manifest runs, the record
// and sidecar for exactly those bytes are written beside them. Nothing but a
// test package can reach this key, and a rehearsal build is never shipped.

var rehearsalKey = sync.OnceValues(func() (ed25519.PublicKey, ed25519.PrivateKey) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		panic(err)
	}
	return public, private
})

// rehearsalBuildFlags rewrites the flags of a build of the CLI so that it
// trusts the process key: the extra tag, the key and a plain --version.
func rehearsalBuildFlags(pkg string, flags []string) []string {
	if filepath.Base(pkg) != "tmt" || !strings.HasSuffix(filepath.ToSlash(filepath.Dir(pkg)), "cmd") {
		return flags
	}
	out := slices.Clone(flags)
	tagged := false
	for i, flag := range out {
		if tags, ok := strings.CutPrefix(flag, "-tags="); ok {
			out[i] = "-tags=" + tags + ",releaserehearsal"
			tagged = true
		}
	}
	if !tagged {
		out = append(out, "-tags=nativecompat,releaserehearsal")
	}
	public, _ := rehearsalKey()
	const pkgPath = "github.com/tmt-ninja/tmt/go/internal/adapters/release."
	return append(out, fmt.Sprintf("-ldflags=-X %srehearsalIndexKey=%s -X %srehearsalPlainVersion=1",
		pkgPath, base64.RawURLEncoding.EncodeToString(public), pkgPath))
}

type fixtureAsset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

// signArchiveRecord writes the signed record of the archive and manifest that
// argv names, beside the archive. It does nothing when argv names no readable
// pair, or the pair is not a release a record can carry: the command then
// refuses or fails on its own terms, as it did before the gate.
func signArchiveRecord(args []string) {
	var archive, manifest string
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--archive":
			archive = args[i+1]
		case "--manifest":
			manifest = args[i+1]
		}
	}
	if archive == "" || manifest == "" {
		return
	}
	manifestBytes, err1 := os.ReadFile(manifest)
	archiveBytes, err2 := os.ReadFile(archive)
	if err1 != nil || err2 != nil {
		return
	}
	var parsed struct {
		Releases []struct {
			AppName    string `json:"app_name"`
			AppVersion string `json:"app_version"`
		} `json:"releases"`
	}
	if json.Unmarshal(manifestBytes, &parsed) != nil || len(parsed.Releases) != 1 {
		return
	}
	product := strings.TrimPrefix(parsed.Releases[0].AppName, "tmt-")
	version := parsed.Releases[0].AppVersion
	tag := "v" + version
	if product != "cli" {
		tag = "tmt-" + product + "-v" + version
	}
	asset := func(name string, body []byte) fixtureAsset {
		sum := sha256.Sum256(body)
		return fixtureAsset{Name: name, Size: len(body), SHA256: hex.EncodeToString(sum[:]),
			URL: "https://github.com/tmt-ninja/tmt/releases/download/" + tag + "/" + name}
	}
	host, supported := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !supported {
		return
	}
	archives := map[string]fixtureAsset{}
	for _, target := range []string{"aarch64-apple-darwin", "aarch64-unknown-linux-musl", "x86_64-unknown-linux-musl"} {
		name := "tmt-" + product + "-" + target + ".tar.gz"
		body := []byte(name)
		if target == host {
			body = archiveBytes
		}
		archives[target] = asset(name, body)
	}
	record, err := json.Marshal(map[string]any{
		"schemaVersion": 1, "product": product, "version": version, "tag": tag, "releaseId": 1,
		"sourceSha": strings.Repeat("a", 40), "manifest": asset("dist-manifest.json", manifestBytes), "archives": archives,
	})
	if err != nil {
		return
	}
	public, private := rehearsalKey()
	sum := sha256.Sum256(public)
	message := append([]byte("tmt-release-index-v1\x00record\x00"), record...)
	sidecar, err := json.Marshal(map[string]any{"schemaVersion": 1, "keyId": hex.EncodeToString(sum[:8]),
		"signature": base64.RawURLEncoding.EncodeToString(ed25519.Sign(private, message))})
	if err != nil {
		return
	}
	dir := filepath.Dir(archive)
	if os.WriteFile(filepath.Join(dir, release.LocalRecordName), record, 0o600) == nil {
		_ = os.WriteFile(filepath.Join(dir, release.LocalSidecarName), sidecar, 0o600)
	}
}
