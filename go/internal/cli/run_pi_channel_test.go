//go:build darwin || linux

package cli

import (
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native run_command/channel.rs prepare with PiChannel preflight: a startup
// prompt, a long socket path or any version but 1.6.1 refuses before launch.
func TestPiChannelPreflightRefusesBeforeLaunchingAnything(t *testing.T) {
	world, err := os.MkdirTemp("/tmp", "pich")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(world) })
	root := home.Root{Dir: world, Config: filepath.Join(world, "config.json")}
	t.Chdir(world)
	t.Setenv("HOME", world)
	if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(world, "pi")
	called := filepath.Join(world, "called")
	version := filepath.Join(world, "version")
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then cat " + core.CommandWord(version) + "; exit 0; fi\n: > " + core.CommandWord(called) + "\n"
	if err := os.WriteFile(fake, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	prepare := func(args ...string) (runPlan, string, string) {
		t.Helper()
		inv, failure := parse(append([]string{"run", "--channel", "Worker", fake}, args...))
		if failure != nil {
			t.Fatal(failure)
		}
		plan, failure := prepareRun(t.Context(), root, inv, runCallerHosts{}, providerconfig.Config{})
		if failure != nil {
			return plan, failure.Code, failure.Message
		}
		return plan, "", ""
	}
	for _, tc := range []struct{ found, code, message string }{
		{"1.6.0", "CHANNEL_PROVIDER_UNSUPPORTED", `The provider version "1.6.0" is outside the supported channel range.`},
		{"1.6.2", "CHANNEL_PROVIDER_UNSUPPORTED", `The provider version "1.6.2" is outside the supported channel range.`},
	} {
		if err := os.WriteFile(version, []byte(tc.found+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, code, message := prepare(); code != tc.code || message != tc.message {
			t.Fatalf("%s: %s %q", tc.found, code, message)
		}
	}
	if err := os.WriteFile(version, []byte("1.6.1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, code, message := prepare("a startup prompt"); code != "CHANNEL_UNAVAILABLE" ||
		message != "This command line cannot be launched with a channel: PiChannel requires an interactive launch without a startup prompt" {
		t.Fatalf("startup prompt: %s %q", code, message)
	}
	plan, code, _ := prepare("--model", "m")
	if code != "" || !plan.piChannel || plan.channelChoice == nil || !*plan.channelChoice ||
		plan.command.Path != fake || !slices.Contains(plan.command.Args, "--model") {
		t.Fatalf("supported Pi channel plan = %+v (%s)", plan, code)
	}
	if _, err := os.Stat(called); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preflight started Pi: %v", err)
	}
}
