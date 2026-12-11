package install

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativegolden"
)

func TestGuidedSetupProviderDetectionMatchesNative(t *testing.T) {
	world := t.TempDir()
	home := filepath.Join(world, "home")
	first, second := filepath.Join(world, "first-bin"), filepath.Join(world, "second-bin")
	env := map[string]string{
		"HOME":                     home,
		"XDG_CONFIG_HOME":          filepath.Join(home, "xdg"),
		"CLAUDE_CONFIG_DIR":        filepath.Join(home, "claude"),
		"CODEX_HOME":               filepath.Join(home, ".agents"),
		"ANTIGRAVITY_APP_DATA_DIR": filepath.Join(home, "agy"),
		"PI_CODING_AGENT_DIR":      filepath.Join(home, "pi"),
		"OPENCODE_CONFIG_DIR":      "",
		"TMT_HOME":                 filepath.Join(home, "core"),
		"TMT_GO_HOME":              filepath.Join(home, "go-core"),
	}
	for _, path := range []string{first, second, filepath.Join(first, "pi"), env["CLAUDE_CONFIG_DIR"],
		env["CODEX_HOME"], env["ANTIGRAVITY_APP_DATA_DIR"], env["PI_CODING_AGENT_DIR"],
		filepath.Join(env["XDG_CONFIG_HOME"], "opencode"), filepath.Join(home, ".config", "muse")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".gemini"), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	const trap = "#!/bin/sh\n: > detection-executed\n"
	for _, path := range []string{filepath.Join(second, "claude"), filepath.Join(second, "pi"), filepath.Join(second, "cursor-agent")} {
		if err := os.WriteFile(path, []byte(trap), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(first, "claude"), []byte(trap), 0600); err != nil {
		t.Fatal(err)
	}
	before := snapshotExtensionPrefix(t, world)
	want := []GuidedSetupProvider{
		{Provider: "claude", State: GuidedSetupProviderBroken, Reason: "it is not executable"},
		{Provider: "codex", State: GuidedSetupProviderAbsent},
		{Provider: "gemini", State: GuidedSetupProviderAbsent},
		{Provider: "agy", State: GuidedSetupProviderConfigOnly},
		{Provider: "pi", State: GuidedSetupProviderPresent},
		{Provider: "opencode", State: GuidedSetupProviderConfigOnly},
		{Provider: "muse", State: GuidedSetupProviderConfigOnly},
		{Provider: "cursor-agent", State: GuidedSetupProviderPresent},
	}
	reversed := slices.Clone(want)
	reversed[0] = GuidedSetupProvider{Provider: "claude", State: GuidedSetupProviderPresent}
	for _, tc := range []struct {
		name string
		path []string
		want []GuidedSetupProvider
	}{
		{"non-executable-first", []string{first, second}, want},
		{"executable-first", []string{second, first}, reversed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := DetectGuidedSetupProviders(home, world, tc.path, func(key string) string { return env[key] })
			if !slices.Equal(rows, tc.want) {
				t.Fatalf("ordered detections = %#v, want %#v", rows, tc.want)
			}
			t.Run("native", func(t *testing.T) {
				if !flavor.NativeCompatible {
					t.Skip("native's recorded side is the nativecompat build's")
				}
				// Native's side is recorded (nativegolden): the peer links the
				// driver registry's filesystem-only detection.
				peer := nativegolden.Peer(t, "TMT_GO_GUIDED_DETECTION_ORACLE")
				got := nativegolden.Bytes(t, "rows", []string{world, "<world>"}, func() []byte {
					childEnv := []string{"PATH=" + strings.Join(tc.path, string(os.PathListSeparator))}
					for key, value := range env {
						childEnv = append(childEnv, key+"="+value)
					}
					result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
						Path: peer, Dir: world, Env: childEnv, Timeout: 8 * time.Second, MaxOut: 4096,
					})
					if err != nil || result.ExitCode != 0 || result.Truncated {
						t.Fatalf("native rows: exit=%d stdout=%q stderr=%q error=%v", result.ExitCode, result.Stdout, result.Stderr, err)
					}
					return result.Stdout
				})
				var expected strings.Builder
				for _, row := range rows {
					fmt.Fprintf(&expected, "%s\t%s\t%s\n", row.Provider, row.State, row.Reason)
				}
				if string(got) != expected.String() {
					t.Fatalf("native rows = %q, want %q", got, expected.String())
				}
			})
		})
	}
	if after := snapshotExtensionPrefix(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("detection changed the private provider fixture")
	}
}
