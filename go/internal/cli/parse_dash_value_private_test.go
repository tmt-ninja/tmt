//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// GO1-15 step 6 (PORTING (6)): a value option followed by a token that starts
// with '-'. Native clap parses that token as the next argument, so an unknown
// one is "unexpected argument", while a known flag leaves the option without
// its value ("a value is required for '--x <x>' but none was supplied", with
// the grammar's value_name). Options that allow hyphen values take the token.
// A user types these directly, so both runtimes must answer alike on several
// commands.
func TestOptionValueStartingWithDashMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	cases := map[string][]string{
		"inbox -1":      {"inbox", "--identity", "worker", "--limit", "-1"},
		"inbox -x":      {"inbox", "--identity", "worker", "--limit", "-x"},
		"inbox -h":      {"inbox", "--identity", "worker", "--limit", "-h"},
		"inbox --bogus": {"inbox", "--identity", "worker", "--limit", "--bogus"},
		"inbox --json":  {"inbox", "--identity", "worker", "--limit", "--json"},
		"inbox last":    {"inbox", "--identity", "worker", "--limit"},
		"inbox =-1":     {"inbox", "--identity", "worker", "--limit=-1"},
		"talk -5":       {"talk", "--timeout", "-5", "Worker", "hello"},
		"plain --bogus": {"inbox", "--identity", "worker", "--bogus"},
		"plain -x":      {"inbox", "--identity", "worker", "-x"},
		"bare --bogus":  {"inbox", "--bogus"},
		"talk last":     {"talk", "Worker", "hello", "--timeout"},
		"talk --detach": {"talk", "--timeout", "--detach", "Worker", "hello"},
		// Hyphen-accepting options (native grammar.rs option(): config,
		// delay, timeout, lines, team) take the token as their value.
		"talk delay -1": {"talk", "--delay", "-1", "Worker", "hello"},
		// Status --for is an ordinary value option in native (Go accepted a
		// hyphen value there before; same USAGE_ERROR and status, new text).
		"status for -5m": {"identity", "status", "set", "--identity", "worker", "--for", "-5m", "working"},
		"status for -s":  {"identity", "status", "set", "--identity", "worker", "--for", "-s", "working"},
		// clap value_name overrides in the native grammar.
		"discover host":    {"discover", "--host"},
		"discover socket":  {"discover", "--socket", "-q"},
		"ls socket":        {"ls", "--socket"},
		"add expect":       {"add", "%1", "--expect"},
		"resume driver":    {"resume", "--driver", "--json"},
		"run model -x":     {"run", "--model", "-x", "Worker", "claude"},
		"run model --save": {"run", "--model", "--save", "Worker", "claude"},
	}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		world := t.TempDir()
		root := storagetest.Seed(t, filepath.Join(world, "state"))
		env := clitest.RequireEnvironment(t, []string{"HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
			rt.rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir, "PATH=" + clitest.ToolPath})
		results[rt.name] = map[string]string{}
		for name, args := range cases {
			cmd := exec.CommandContext(ctx, rt.executable, args...)
			cmd.Env = env
			out, err := clitest.CombinedOutput(cmd)
			status := 0
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				status = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			text := strings.ReplaceAll(strings.TrimSpace(string(out)), filepath.Base(rt.executable)+" ", "<tmt> ")
			results[rt.name][name] = "status=" + strconv.Itoa(status) + " " + strings.ReplaceAll(text, "\n", "\\n")
			t.Logf("%s %s: %s", rt.name, name, results[rt.name][name])
		}
	}
	// PORTING (6) first push: the refusal line itself. Clap's usage line and
	// help hint, and its raw render in --json, follow in the second push.
	refusal := func(text string) string {
		text, _, _ = strings.Cut(text, "\\n")
		text = strings.Replace(text, `"message":"error: `, `"message":"`, 1)
		return strings.TrimSuffix(text, `"}}`)
	}
	for name, got := range results["go"] {
		if strings.HasPrefix(got, "status=0") {
			t.Fatalf("Go %s was accepted: %s", name, got)
		}
		if native, ok := results["native"]; ok && refusal(native[name]) != refusal(got) {
			t.Fatalf("%s\nGo:     %s\nnative: %s", name, got, native[name])
		}
	}
}
