package cli

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestImplicitExternalCallerAttributesSenderMatchesNative: with no tmux
// locator, an approved external host's caller pane is the implicit caller of
// identity_context (native caller_context::host, Host::for_caller with the
// approved drivers). An unmarked pane sends anonymously; once the pane is
// bound, whoami and talk attribute the caller on both runtimes.
func TestImplicitExternalCallerAttributesSenderMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	results := map[string]string{}
	type shape struct {
		name, capabilities string
		args               [][]string
	}
	shapes := []shape{
		{"conditional", `{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear"],"paneId":{"prefix":"herdr-"},"target":"h{n}","callerEnv":["FIXTURE_HERDR_PANE"],"conditionalPublish":true}}`,
			[][]string{
				{"talk", "Receiver", "from an unmarked external pane", "--detach", "--json"},
				{"workspace", "ls", "--json"},
				{"name", "Member", "--json"},
				{"whoami", "--json"},
				{"talk", "Receiver", "from the bound external pane", "--detach", "--json"},
			}},
		// check-routing.e2e :381's driver: no conditional publication, so
		// the pane can be observed but not adopted.
		{"observe-only", `{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.0.0-test","ops":["caller","server","resolve-target","snapshot","publish","clear"],"paneId":{"prefix":"herdr-"},"target":"h{n}","callerEnv":["FIXTURE_HERDR_PANE"]}}`,
			[][]string{{"talk", "Receiver", "from an unmarked external pane", "--detach", "--json"}}},
	}
	for _, rt := range runtimes {
		for _, sh := range shapes {
			world := t.TempDir()
			state := filepath.Join(world, "state")
			if err := os.Mkdir(state, 0o700); err != nil {
				t.Fatal(err)
			}
			write := func(name, content string, mode os.FileMode) {
				if err := os.WriteFile(filepath.Join(world, name), []byte(content), mode); err != nil {
					t.Fatal(err)
				}
			}
			driver := filepath.Join(world, "tmt-driver-herdr")
			write("tmt-driver-herdr", herdrFixtureDriver, 0o700)
			write("capabilities", sh.capabilities, 0o600)
			socket := filepath.Join(world, "herdr.sock")
			write("caller", fmt.Sprintf(`{"ok":{"pane":{"id":"herdr-1","socket":%q,"shellPid":%d}}}`, socket, os.Getpid()), 0o600)
			write("server", fmt.Sprintf(`{"ok":{"server":{"socket":%q,"pid":%d,"startTime":"opaque"}}}`, socket, os.Getpid()), 0o600)
			write("snapshot", fmt.Sprintf(`{"ok":{"panes":[{"id":"herdr-1","panePid":%d,"command":"sh","target":"h1","cwd":null,"agentName":null,"suggestedName":null,"marker":__MARKER__}]}}`, os.Getpid()), 0o600)
			write("marker", "null", 0o600)
			base := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(world, "home"), "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
				rt.rootKey+"="+state, "PATH="+clitest.ToolPath, "TMT_PTY_PANE=", "TMT_PTY_SOCKET=")
			run := func(env []string, args ...string) string {
				res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: rt.executable, Args: args, Env: env, Dir: world,
					Timeout: 20 * time.Second, MaxOut: 1 << 16})
				if err != nil {
					t.Fatalf("%s %q: %v", rt.name, args, err)
				}
				text := strings.ReplaceAll(string(res.Stdout)+"|"+string(res.Stderr), filepath.Base(rt.executable), "<tmt>")
				text = herdrOpaque.ReplaceAllString(strings.ReplaceAll(text, world, "<world>"), "<id>")
				return fmt.Sprintf("%q -> %d %s", strings.Join(args, " "), res.ExitCode, text)
			}
			if out := run(base, "driver", "install", driver, "--yes"); !strings.Contains(out, "-> 0 ") {
				t.Fatalf("%s driver install: %s", rt.name, out)
			}
			if out := run(base, "identity", "create", "Receiver", "--json"); !strings.Contains(out, "-> 0 ") {
				t.Fatalf("%s identity create: %s", rt.name, out)
			}
			inPane := append(append([]string{}, base...), "FIXTURE_HERDR_PANE=herdr-1")
			rows := []string{"shape " + sh.name}
			for _, args := range sh.args {
				rows = append(rows, run(inPane, args...))
			}
			rows = append(rows, implicitExternalOriginators(t, state)...)
			results[rt.name] += strings.Join(rows, "\n") + "\n"
		}
		t.Logf("%s:\n%s", rt.name, results[rt.name])
	}
	for _, want := range []string{
		"unmarked external pane: unknown",
		"shape observe-only\n\"talk Receiver from an unmarked external pane --detach --json\" -> 0 ",
		"bound external pane: verified Member",
		`"workspace ls --json" -> 1 {"error":{"code":"WORKSPACE_HOST_UNSUPPORTED"`,
		`"whoami --json" -> 0 {"bound":true,"id":"<id>","name":"Member"`,
	} {
		if !strings.Contains(results["go"], want) {
			t.Fatalf("Go implicit external caller, missing %s:\n%s", want, results["go"])
		}
	}
	if native, ok := results["native"]; ok && native != withoutCallerKind(results["go"]) {
		t.Fatalf("implicit external caller\nGo:\n%s\nnative:\n%s", results["go"], native)
	}
}

// implicitExternalOriginators reads each request's durable originator from
// the runtime's Core database, read-only.
func implicitExternalOriginators(t *testing.T, state string) []string {
	t.Helper()
	var database string
	for _, name := range []string{"tmt.db", "tmt-go.db"} {
		if _, err := os.Stat(filepath.Join(state, name)); err == nil {
			database = filepath.Join(state, name)
		}
	}
	if database == "" {
		t.Fatalf("no Core database under %s", state)
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: database, RawQuery: "mode=ro"}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(t.Context(), `SELECT a.originator_kind, COALESCE(i.name, '')
		FROM request_attempts a LEFT JOIN identities i ON i.id = a.originator_identity_id
		ORDER BY a.prepared_at_ms, a.rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	labels := []string{"unmarked external pane", "bound external pane"}
	var got []string
	for rows.Next() {
		var kind, name string
		if err := rows.Scan(&kind, &name); err != nil {
			t.Fatal(err)
		}
		label := fmt.Sprintf("request %d", len(got)+1)
		if len(got) < len(labels) {
			label = labels[len(got)]
		}
		got = append(got, strings.TrimSpace(label+": "+kind+" "+name))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}
