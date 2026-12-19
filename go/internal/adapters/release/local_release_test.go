package release

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every key in this file is a throwaway made by the test (test-only).

const localVersion = "5.0.0-alpha.9"

type localFixture struct {
	dir                       string
	product, target           string
	manifest, archive, record []byte
	keys                      indexKeySet
	private                   ed25519.PrivateKey
}

func newLocalFixture(t *testing.T, product string) *localFixture {
	t.Helper()
	public, private := testIndexKey(t)
	f := &localFixture{dir: t.TempDir(), product: product, target: "aarch64-apple-darwin",
		manifest: []byte(`{"manifest":true}`), archive: []byte("archive bytes"), private: private,
		keys: indexKeySet{keys: []indexKey{{indexKeyActive, public}}}}
	f.writeRecord(t)
	return f
}

func (f *localFixture) archiveName() string { return "tmt-" + f.product + "-" + f.target + ".tar.gz" }

func (f *localFixture) asset(name string, body []byte) nativeAsset {
	sum := sha256.Sum256(body)
	return nativeAsset{Name: name, URL: nativeReleaseURL(repository, nativeProductTag(f.product, localVersion)+"/"+name),
		Size: len(body), SHA256: hex.EncodeToString(sum[:])}
}

func (f *localFixture) writeRecord(t *testing.T) {
	t.Helper()
	tag := nativeProductTag(f.product, localVersion)
	record := nativeRecord{nativeIdentity: nativeIdentity{SchemaVersion: 1, Product: f.product, Tag: tag, Version: localVersion},
		ReleaseID: 7, SourceSHA: strings.Repeat("c", 40), Manifest: f.asset(nativeManifestName, f.manifest),
		Archives: map[string]nativeAsset{}}
	for _, target := range nativeTargets {
		name := "tmt-" + f.product + "-" + target + ".tar.gz"
		record.Archives[target] = f.asset(name, []byte(name))
	}
	record.Archives[f.target] = f.asset(f.archiveName(), f.archive)
	body, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	f.record = body
	f.put(t, LocalRecordName, body)
	f.put(t, LocalSidecarName, infraSidecar(t, f.private, indexRecord, body))
}

func (f *localFixture) put(t *testing.T, name string, body []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *localFixture) check() error {
	return authenticateLocalRelease(f.keys, f.product, localVersion, f.target,
		filepath.Join(f.dir, f.archiveName()), f.manifest, f.archive)
}

func TestLocalReleaseAcceptsASignedRecordForTheCLIAndExtensions(t *testing.T) {
	for _, product := range []string{"cli", "ops", "colab"} {
		if err := newLocalFixture(t, product).check(); err != nil {
			t.Errorf("%s: %v", product, err)
		}
	}
}

func TestLocalReleaseRefusesWithoutAValidSignedRecord(t *testing.T) {
	flip := func(body []byte) []byte { out := append([]byte(nil), body...); out[len(out)/2] ^= 1; return out }
	otherPublic, otherPrivate := testIndexKey(t)
	cases := []struct {
		name   string
		break_ func(*testing.T, *localFixture)
		code   string
	}{
		{"missing record", func(t *testing.T, f *localFixture) { os.Remove(filepath.Join(f.dir, LocalRecordName)) }, CodeReleaseSignatureMissing},
		{"missing sidecar", func(t *testing.T, f *localFixture) { os.Remove(filepath.Join(f.dir, LocalSidecarName)) }, CodeReleaseSignatureMissing},
		{"empty sidecar", func(t *testing.T, f *localFixture) { f.put(t, LocalSidecarName, nil) }, CodeReleaseSignatureMissing},
		{"oversize sidecar", func(t *testing.T, f *localFixture) { f.put(t, LocalSidecarName, make([]byte, 1025)) }, CodeReleaseSignatureMissing},
		{"sidecar is a directory", func(t *testing.T, f *localFixture) {
			os.Remove(filepath.Join(f.dir, LocalSidecarName))
			os.Mkdir(filepath.Join(f.dir, LocalSidecarName), 0o700)
		}, CodeReleaseSignatureMissing},
		{"flipped record byte", func(t *testing.T, f *localFixture) { f.put(t, LocalRecordName, flip(f.record)) }, CodeReleaseSignatureInvalid},
		{"corrupted signature", func(t *testing.T, f *localFixture) {
			f.put(t, LocalSidecarName, []byte(`{"schemaVersion":1,"keyId":"`+indexKeyID([32]byte(f.private.Public().(ed25519.PublicKey)))+`","signature":"AAAA"}`))
		}, CodeReleaseSignatureInvalid},
		{"pointer signature as a record", func(t *testing.T, f *localFixture) {
			f.put(t, LocalSidecarName, infraSidecar(t, f.private, indexPointer, f.record))
		}, CodeReleaseSignatureInvalid},
		{"unknown key", func(t *testing.T, f *localFixture) {
			f.put(t, LocalSidecarName, infraSidecar(t, otherPrivate, indexRecord, f.record))
		}, CodeReleaseKeyUntrusted},
		{"revoked key", func(t *testing.T, f *localFixture) {
			f.keys.revoked = []string{indexKeyID(f.keys.keys[0].public)}
		}, CodeReleaseKeyUntrusted},
	}
	_ = otherPublic
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newLocalFixture(t, "cli")
			c.break_(t, f)
			err := f.check()
			var refusal *IndexAuthenticationError
			if !asRefusal(err, &refusal) || refusal.Code != c.code {
				t.Fatalf("got %v, want %s", err, c.code)
			}
			message := strings.ToLower(err.Error())
			if !strings.Contains(message, "nothing was installed") || strings.Contains(message, "skip") || strings.Contains(message, "--") {
				t.Fatalf("refusal wording %q", err)
			}
			if c.code == CodeReleaseSignatureMissing && !strings.Contains(err.Error(), "tmt-release-record.json.sig") {
				t.Fatalf("recovery text does not name the sidecar: %q", err)
			}
		})
	}
}

func TestLocalReleaseRefusesWhatTheSignedRecordDoesNotName(t *testing.T) {
	cases := []struct {
		name   string
		break_ func(*localFixture)
	}{
		{"another manifest", func(f *localFixture) { f.manifest = []byte(`{"manifest":false}`) }},
		{"another archive", func(f *localFixture) { f.archive = []byte("other archive bytes") }},
		{"another target", func(f *localFixture) { f.target = "x86_64-unknown-linux-musl" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newLocalFixture(t, "cli")
			c.break_(f)
			if err := f.check(); err == nil || !strings.Contains(err.Error(), "does not match its signed release record") {
				t.Fatalf("got %v", err)
			} else if code, _ := IndexRefusalCode(err); code != CodeReleaseRecordMismatch {
				t.Fatalf("code %s", code)
			}
		})
	}
	t.Run("another product", func(t *testing.T) {
		f := newLocalFixture(t, "ops")
		f.product = "cli"
		os.Rename(filepath.Join(f.dir, "tmt-ops-"+f.target+".tar.gz"), filepath.Join(f.dir, f.archiveName()))
		if code, _ := IndexRefusalCode(f.check()); code != CodeReleaseRecordMismatch {
			t.Fatalf("code %s", code)
		}
	})
	t.Run("another version", func(t *testing.T) {
		f := newLocalFixture(t, "cli")
		err := authenticateLocalRelease(f.keys, "cli", "5.0.0-alpha.10", f.target, filepath.Join(f.dir, f.archiveName()), f.manifest, f.archive)
		if code, _ := IndexRefusalCode(err); code != CodeReleaseRecordMismatch {
			t.Fatalf("code %s: %v", code, err)
		}
	})
}

func TestLocalReleaseAcceptsTheArchiveUnderAnotherFileName(t *testing.T) {
	f := newLocalFixture(t, "cli")
	renamed := filepath.Join(f.dir, "download (1).tar.gz")
	if err := authenticateLocalRelease(f.keys, f.product, localVersion, f.target, renamed, f.manifest, f.archive); err != nil {
		t.Fatalf("the bytes name the archive, not its file name: %v", err)
	}
}

func TestLocalReleaseDoesNotFollowALinkedRecord(t *testing.T) {
	f := newLocalFixture(t, "cli")
	real := filepath.Join(t.TempDir(), "elsewhere.json")
	os.WriteFile(real, f.record, 0o600)
	os.Remove(filepath.Join(f.dir, LocalRecordName))
	if err := os.Symlink(real, filepath.Join(f.dir, LocalRecordName)); err != nil {
		t.Fatal(err)
	}
	if code, _ := IndexRefusalCode(f.check()); code != CodeReleaseSignatureMissing {
		t.Fatalf("code %s", code)
	}
}

func asRefusal(err error, target **IndexAuthenticationError) bool {
	refusal, ok := err.(*IndexAuthenticationError)
	*target = refusal
	return ok
}

func TestShippedLocalReleaseUsesThePinnedProductionKeys(t *testing.T) {
	// The production entry point reads only the pinned set: a record signed by
	// a throwaway key never verifies.
	f := newLocalFixture(t, "cli")
	err := AuthenticateLocalRelease("cli", localVersion, f.target, filepath.Join(f.dir, f.archiveName()), f.manifest, f.archive)
	if code, _ := IndexRefusalCode(err); code != CodeReleaseKeyUntrusted {
		t.Fatalf("got %v", err)
	}
}
