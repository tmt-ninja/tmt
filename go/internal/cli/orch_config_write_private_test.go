package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

var (
	orchWriteInstant = regexp.MustCompile(`\b1[0-9]{12}\b`)
	orchWriteDigest  = regexp.MustCompile(`"previewDigest":"[^"]*"`)
	orchWriteClock   = regexp.MustCompile(`\d{4}-\d\d-\d\dT[0-9:.]+[+-]\d\d:\d\d\[[^\]]+\]`)
)

// TestOrchConfigWriteMatchesNative pins native orch_command/write.rs for orch
// focus and orch leads set (CLI-33), and the CLI rows of the earlier route
// allow and talks resume ports, step by step on one private world each: the
// preview, the consented apply, the human output and the refusals. Instants
// and digests are masked; identity IDs are replaced by their names.
func TestOrchConfigWriteMatchesNative(t *testing.T) {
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
	steps := [][]string{
		{"orch", "focus", "Alice", "2h", "--json"},
		{"orch", "focus", "Alice", "2h", "--yes", "--json"},
		// The Digest tick publishes its receiving settings (seeded).
		{"<publish digest>"},
		{"orch", "focus", "Alice", "2h", "--yes", "--json"},
		{"orch", "focus", "Alice", "2h", "--yes", "--json"},
		{"orch", "focus", "Alice", "off", "--yes", "--json"},
		{"orch", "focus", "Alice", "off", "--yes", "--json"},
		{"orch", "focus", "Alice", "31d", "--json"},
		{"orch", "focus", "Alice", "1.0001ms", "--json"},
		{"orch", "focus", "Nobody", "2h", "--json"},
		{"orch", "focus", "Bob", "90m", "--yes"},
		{"orch", "focus", "Bob", "1h"},
		{"orch", "leads", "set", "Alice", "Bob", "--yes", "--json"},
		{"orch", "leads", "set", "Alice", "Alice", "--json"},
		{"orch", "leads", "set", "Nobody", "--json"},
		{"orch", "leads", "set", "--yes", "--json"},
		{"orch", "leads", "set", "Bob", "--yes"},
		{"orch", "route", "allow", "Alice", "Bob", "--until", "30m", "--json"},
		{"orch", "route", "allow", "Alice", "Bob", "--until", "30m", "--yes", "--json"},
		{"orch", "route", "allow", "Alice", "Nobody", "--json"},
		{"orch", "talks", "resume", "Alice", "Bob", "--json"},
		{"orch", "talks", "resume", "Alice", "Bob", "--yes", "--json"},
		{"orch", "talks", "resume", "Alice", "Alice", "--json"},
		{"orch", "talks", "resume", "Alice", "Alice", "--yes", "--json"},
		{"orch", "route", "allow", "Bob", "Alice", "--until", "1h"},
	}
	results := map[string][]string{}
	for _, rt := range runtimes {
		world := t.TempDir()
		root := storagetest.Seed(t, filepath.Join(world, "state"))
		// The guard keeps caller discovery off the default tmux namespace:
		// without TMUX these commands resolve no caller, so the actor is a
		// person (native identity_context::optional).
		env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
			rt.rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath))
		run := func(args ...string) (int, string) {
			cmd := exec.CommandContext(ctx, rt.executable, args...)
			cmd.Env, cmd.Dir = env, world
			out, err := clitest.CombinedOutput(cmd)
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return exit.ExitCode(), string(out)
			} else if err != nil {
				t.Fatal(err)
			}
			return 0, string(out)
		}
		names := map[string]string{}
		for _, name := range []string{"Alice", "Bob"} {
			status, out := run("identity", "create", name, "--json")
			var created struct {
				Identity struct {
					ID string `json:"id"`
				} `json:"identity"`
			}
			if err := json.Unmarshal([]byte(out), &created); status != 0 || err != nil || created.Identity.ID == "" {
				t.Fatalf("%s identity create %s: %d %s", rt.name, name, status, out)
			}
			names[created.Identity.ID] = name
		}
		for _, step := range steps {
			if step[0] == "<publish digest>" {
				db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: root.Database,
					RawQuery: url.Values{"_pragma": {"busy_timeout(5000)"}}.Encode()}).String())
				if err == nil {
					_, err = db.ExecContext(ctx, `INSERT INTO digest_receiving_settings VALUES
						(1,1,'{"enabled":true,"defaultReceiving":{"mode":"auto"},"members":[]}')`)
					err = errors.Join(err, db.Close())
				}
				if err != nil {
					t.Fatal(err)
				}
				results[rt.name] = append(results[rt.name], "published")
				continue
			}
			status, out := run(step...)
			text := strings.ReplaceAll(strings.TrimSpace(out), filepath.Base(rt.executable)+" ", "<tmt> ")
			for id, name := range names {
				text = strings.ReplaceAll(text, id, "<"+name+">")
			}
			text = orchWriteDigest.ReplaceAllString(text, `"previewDigest":"<digest>"`)
			text = orchWriteInstant.ReplaceAllString(text, "<t>")
			text = orchWriteClock.ReplaceAllString(text, "<clock>")
			results[rt.name] = append(results[rt.name], "status="+strconv.Itoa(status)+" "+text)
		}
	}
	for i, step := range steps {
		got := results["go"][i]
		t.Logf("go %v: %s", step, got)
		if native, ok := results["native"]; ok && native[i] != got {
			at := 0
			for at < len(got) && at < len(native[i]) && got[at] == native[i][at] {
				at++
			}
			from := max(at-200, 0)
			t.Fatalf("%v differs at %d\nGo:     %s\nnative: %s", step, at, got[from:min(at+300, len(got))],
				native[i][from:min(at+300, len(native[i]))])
		}
	}
	// No row may attribute an actor: every one ran as a person.
	for i, got := range results["go"] {
		if strings.Contains(got, `"actorId"`) || strings.Contains(got, "PANE_NOT_FOUND") {
			t.Fatalf("Go %v resolved a caller: %s", steps[i], got)
		}
	}
	for i, want := range map[int]string{
		1: "ORCH_RECEIVING_UNAVAILABLE", 3: `"changed":true`, 4: `"changed":true`, 5: `"changed":true`,
		6: `"changed":false`, 7: "status=1 ", 9: "status=3 ", 12: `"changed":true`, 15: `"identityIds":[]`,
	} {
		if !strings.Contains(results["go"][i], want) {
			t.Fatalf("Go %v = %s; missing %q", steps[i], results["go"][i], want)
		}
	}
}
