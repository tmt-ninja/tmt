package main

import (
	"os"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

// The separate Rust release still owns the companion's version. Retire this
// pin when that release moves to Go.
func TestVersionMatchesRustCompanion(t *testing.T) {
	data, err := os.ReadFile("../../../drivers/herdr/rust/tmt-driver-herdr/Cargo.toml")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Package struct {
			Version string `toml:"version"`
		} `toml:"package"`
	}
	if err := toml.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if Version != manifest.Package.Version {
		t.Fatalf("Go companion version %q does not match Rust's %q", Version, manifest.Package.Version)
	}
}
