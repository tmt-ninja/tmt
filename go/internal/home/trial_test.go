package home

import (
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestResolveMarksTrialOnlyInTrialBuild(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "root")
	env := func(key string) (string, bool) {
		if key == EnvHome {
			return dir, true
		}
		return "", false
	}
	root, err := Resolve(env, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if root.TrialNative != flavor.Trial {
		t.Fatalf("TrialNative = %t, want flavor.Trial = %t", root.TrialNative, flavor.Trial)
	}
}
