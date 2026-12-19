package cli

import (
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

// Command tests build unsigned local archives, so they stand in for the
// signature gate. The gate is tested in the release package with throwaway
// keys, and the install package tests that every local archive path calls it.
func init() {
	install.VerifyLocalRelease = func(string, string, string, string, []byte, []byte) error { return nil }
}

func TestOfflineInstallRefusalCarriesTheReleaseCode(t *testing.T) {
	dir := t.TempDir()
	err := release.AuthenticateLocalRelease("cli", "5.0.0-alpha.1", "aarch64-apple-darwin",
		filepath.Join(dir, "tmt-cli-aarch64-apple-darwin.tar.gz"), []byte("{}"), []byte("x"))
	if got := releaseFailureCode("NATIVE_INSTALL_FAILED", err); got != release.CodeReleaseSignatureMissing {
		t.Fatalf("code %q for %v", got, err)
	}
}
