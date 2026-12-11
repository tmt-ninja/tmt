package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/nativegolden"
)

func TestLearnReadsBundledGuidanceWithoutState(t *testing.T) {
	root := filepath.Join(t.TempDir(), "unused")
	t.Setenv(flavor.EnvHome, root)

	for _, tc := range []struct {
		skill  string
		option []string
	}{
		{"tmt", []string{"--skill"}},
		{"tmt", []string{"--skill=tmt"}},
		{"tmt-inbox", []string{"--skill", "tmt-inbox"}},
	} {
		var stdout, stderr bytes.Buffer
		args := append([]string{"learn"}, tc.option...)
		status := (application{}).run(t.Context(), args, &stdout, &stderr)
		want, err := skills.ReadGuide(tc.skill)
		if err != nil || status != 0 || stderr.Len() != 0 || !bytes.Equal(stdout.Bytes(), want) {
			t.Fatalf("%v exit %d, stderr %q, guide match %v, guide error %v", args, status, &stderr, bytes.Equal(stdout.Bytes(), want), err)
		}
	}
	for _, tc := range []struct {
		args           []string
		stdout, stderr string
		status         int
	}{
		{[]string{"--json"}, `{"error":{"code":"JSON_UNSUPPORTED","message":"This command does not support --json."}}` + "\n", "", 1},
		{[]string{"--skill", "tmt-inbox", "--topics"}, "", "The tmt-inbox skill has no reference topics", 1},
		{[]string{"--topics"}, "", "the following required arguments were not provided:", 1},
		{[]string{"--skill", "tmt", "--topics", "run"}, "", "the argument '--topics' cannot be used with '[TOPIC]'", 1},
	} {
		var stdout, stderr bytes.Buffer
		args := append([]string{"learn"}, tc.args...)
		if status := (application{}).run(t.Context(), args, &stdout, &stderr); status != tc.status || stdout.String() != tc.stdout || !strings.Contains(stderr.String(), tc.stderr) {
			t.Fatalf("%v exit %d, stdout %q, stderr %q", args, status, &stdout, &stderr)
		}
	}
	var quickStart, stderr bytes.Buffer
	if status := (application{}).run(t.Context(), []string{"learn"}, &quickStart, &stderr); status != 0 || stderr.Len() != 0 ||
		!strings.Contains(quickStart.String(), flavor.Binary+" learn --skill") {
		t.Fatalf("quick start: exit %d, stdout %q, stderr %q", status, &quickStart, &stderr)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("learn touched the data root: %v", err)
	}
}

// Native's side is recorded (nativegolden): the bundled skills changed after
// the pinned Rust release, so its binary no longer carries this tree's text.
func TestLearnMatchesNativeBundledGuidance(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("requires nativecompat")
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if nativegolden.Recording() && native == "" {
		t.Fatal("recording native output needs TMT_GO_PARITY_NATIVE")
	}
	world := t.TempDir()
	env := installProviderFixture(t, world)
	for key, value := range env {
		t.Setenv(key, value)
	}
	compare := func(t *testing.T, args ...string) {
		t.Helper()
		args = append([]string{"learn"}, args...)
		got := runSetupFixtureCommand(t, world, env, "", 0, args...)
		want := nativegolden.Bytes(t, strings.Join(args, " "), world, func() []byte {
			return runSetupFixtureCommand(t, world, env, native, 0, args...)
		})
		if !bytes.Equal(got, want) {
			t.Fatalf("%q differs from native (%d Go bytes, %d native bytes)", args, len(got), len(want))
		}
	}
	t.Run("quick start", func(t *testing.T) { compare(t) })
	t.Run("default skill", func(t *testing.T) { compare(t, "--skill") })
	for _, skill := range skills.Names() {
		t.Run(skill, func(t *testing.T) {
			compare(t, "--skill", skill)
			topics, err := skills.Topics(skill)
			if err != nil {
				t.Fatal(err)
			}
			if len(topics) > 0 {
				compare(t, "--skill", skill, "--topics")
			}
			for _, topic := range topics {
				t.Run(topic, func(t *testing.T) { compare(t, "--skill", skill, topic) })
			}
		})
	}
	for _, key := range []string{"TMT_HOME", "XDG_CONFIG_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		if _, err := os.Stat(env[key]); !os.IsNotExist(err) {
			t.Fatalf("learn provisioned %s: %v", key, err)
		}
	}
}
