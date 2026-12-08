package exthooks

import (
	"os"
	"path/filepath"
	"testing"
)

// Native tmt-adapters executable_trust.rs verify_ownership (:45-66) checks
// the file (:47-58) before its directory (:59-65), so the sentence names the
// file when both are wrong.
func TestExecutableIsVerifiedBeforeItsDirectoryAsNative(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	plain, loose, good := write("tmt-plain", 0600), write("tmt-loose", 0722), write("tmt-good", 0700)
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ line, path, want string }{
		{":47-52", plain, plain + " is not an executable file."},
		{":53-58", loose, loose + " must be owned by you and not writable by others."},
		{":59-65", good, dir + " must not be writable by others."},
	} {
		if _, err := verifiedFingerprint(row.path); err == nil || err.Error() != row.want {
			t.Errorf("executable_trust.rs %s\n   got %v\n  want %s", row.line, err, row.want)
		}
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := verifiedFingerprint(good); err != nil {
		t.Errorf("a private executable in a private directory = %v", err)
	}
}
