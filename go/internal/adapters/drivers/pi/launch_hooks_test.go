//go:build darwin || linux

package pi

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type versionProbe func(ports.ProcessSpec) (ports.Bounded, error)

func (probe versionProbe) Run(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return probe(spec)
}

func TestManagedPiLaunchUsesPrivateBridgeAndNativeStartupEvidence(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "state")}
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(world, "tmt")
	version := versionProbe(func(spec ports.ProcessSpec) (ports.Bounded, error) {
		if !slices.Equal(spec.Env, []string{"HOME=" + world}) || !slices.Equal(spec.Args, []string{"--version"}) || spec.MaxOut != 1024 || spec.Timeout != 3*time.Second {
			t.Fatalf("probe = %+v", spec)
		}
		return ports.Bounded{Stdout: []byte("pi v1.5.2\n")}, nil
	})
	render := func(binary string, ready bool) ([]byte, error) {
		if binary != launcher {
			t.Fatalf("bridge launcher = %q", binary)
		}
		if ready {
			return []byte("ready"), nil
		}
		return []byte("ordinary"), nil
	}
	for _, tc := range []struct {
		name       string
		args       []string
		ready      bool
		file, body string
	}{
		{"empty", []string{"--model", "fixture"}, true, "tmt-pi-extension-ready.mjs", "ready"},
		{"prompt", []string{"--model=fixture", "--", "prompt"}, false, "tmt-pi-extension.mjs", "ordinary"},
		{"unknown", []string{"--unexpected"}, false, "tmt-pi-extension.mjs", "ordinary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := ports.ProcessSpec{Path: filepath.Join(world, "pi"), Args: tc.args, Env: []string{"HOME=" + world}}
			startup := StartsAtPrompt(command)
			if startup != tc.ready {
				t.Fatalf("startup input = %t", startup)
			}
			got, err := PrepareLaunchHooks(t.Context(), root, version, command, launcher, startup, render)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root.Dir, "pi", tc.file)
			want := []string{"--extension", path}
			boundary := slices.Index(tc.args, "--")
			if boundary < 0 {
				boundary = len(tc.args)
			}
			want = slices.Insert(slices.Clone(tc.args), boundary, want...)
			if !slices.Equal(got.Args, want) {
				t.Fatalf("args = %q, want %q", got.Args, want)
			}
			body, err := os.ReadFile(path)
			if err != nil || string(body) != tc.body {
				t.Fatalf("bridge = %q, %v", body, err)
			}
			info, err := os.Lstat(path)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("bridge mode = %v, %v", info, err)
			}
			again, err := PrepareLaunchHooks(t.Context(), root, version, got, launcher, startup, render)
			if err != nil || !slices.Equal(again.Args, want) {
				t.Fatalf("deduplication = %q, %v", again.Args, err)
			}
		})
	}
}

func TestManagedPiVersionGatesNativeReadinessFloor(t *testing.T) {
	for _, tc := range []struct {
		version        string
		ready, refused bool
	}{
		{"1.2.99", false, true},
		{"unrecognized", false, true},
		{"1.3", false, false},
		{"v1.5.2-alpha+metadata", false, false},
		{"Pi v1.5.2+metadata", true, false},
		{"1.5.3-rc", true, false},
	} {
		got, err := managedVersion(ports.Bounded{Stdout: []byte(tc.version)})
		if got != tc.ready || (err != nil) != tc.refused {
			t.Fatalf("%q = %v, %v", tc.version, got, err)
		}
	}
}
