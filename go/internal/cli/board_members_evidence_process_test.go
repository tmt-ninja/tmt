//go:build darwin || linux

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// boardMembersMatchListing reads board.members, requires that the read left
// every stored row unchanged, then requires the whole document to equal the
// ls --json that follows it: the same host and session evidence per member.
func (w *cliProcessWorld) boardMembersMatchListing(label string, env map[string]string) map[string]any {
	w.t.Helper()
	before := w.everyTable()
	read := w.must(w.start(w.sandbox, env, []byte(apiLine("board.members", map[string]any{})+"\n"), "api"))
	if !reflect.DeepEqual(before, w.everyTable()) {
		w.t.Fatalf("%s: board.members changed stored rows", label)
	}
	frames := ndjsonFrames(w.t, read.Stdout)
	listed := w.must(w.start(w.sandbox, env, nil, "ls", "--json"))
	if read.ExitCode != 0 || len(read.Stderr) != 0 || len(frames) != 1 || listed.ExitCode != 0 || len(listed.Stderr) != 0 {
		w.t.Fatalf("%s: board %+v %q, ls %d %q", label, frames, read.Stderr, listed.ExitCode, listed.Stderr)
	}
	requireJSONEqual(w.t, label, frames[0], jsonObject(w.t, string(listed.Stdout)))
	return frames[0]
}

func boardRow(t *testing.T, doc map[string]any, name string) map[string]any {
	t.Helper()
	for _, item := range doc["identities"].([]any) {
		if row := item.(map[string]any); row["name"] == name {
			return row
		}
	}
	t.Fatalf("no %q in %v", name, doc)
	return nil
}

// board.members carries the per-member host and session evidence of
// ls --json, read-only (#7868), for the members the Ops Session panel shows.
func TestBoardMembersMatchListingEvidence(t *testing.T) {
	t.Parallel()
	t.Run("tmux", func(t *testing.T) {
		t.Parallel()
		runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
			scenario := w.providerScenario()
			scenario.owner().jsonCommand("name", "Board Owner", "-s")
			w.createdIdentity("Board Offline")
			env := map[string]string{"PATH": clitest.ToolPath}
			home := filepath.Join(w.sandbox, "home")
			hook := func(provider, event, session string) map[string]any {
				return map[string]any{"args": []string{"__hook", provider},
					"input": map[string]any{"hook_event_name": event, "session_id": session, "source": "startup"}}
			}
			const session = "11111111-1111-4111-8111-111111111111"
			live := filepath.Join(w.sandbox, "live")
			stop := hook("claude", "Stop", session)
			stop["checkpoint"] = live
			results := scenario.run("claude", home, []map[string]any{
				{"args": []string{"name", "Board Live", "-s", "--json"}},
				hook("claude", "SessionStart", session), hook("claude", "UserPromptSubmit", session), stop,
			}, map[string]func(){live: func() {
				doc := w.boardMembersMatchListing("live tmux member", env)
				requireSubset(t, boardRow(t, doc, "Board Live"), map[string]any{
					"presence": "active", "location.host": "tmux", "runningDriver": "claude", "driverSupport": "full",
					"resume.session": session, "session.unbound": false, "session.activity.state": "working",
				})
				requireSubset(t, boardRow(t, doc, "Board Offline"), map[string]any{"presence": "offline", "pane": nil, "session.unbound": nil})
				if _, has := boardRow(t, doc, "Board Offline")["location"]; has {
					t.Fatalf("offline member has a location: %v", doc)
				}
			}})
			requireCleanResults(t, results, 4)

			// A provider started by hand under another driver in a bound pane
			// is not bound to the identity: Ops shows Session unbound.
			pane := scenario.shell()
			first := filepath.Join(w.sandbox, "first")
			second := filepath.Join(w.sandbox, "second")
			unbound := filepath.Join(w.sandbox, "unbound")
			old, firstReport := scenario.writeScenario("first", []map[string]any{
				handCommand("name", "Board Unbound", "-s"), handStart("claude", probeOldSession)})
			requireHandResults(t, scenario.launchIn(pane, first, firstReport, nil, scenario.runtime["claude"], w.executable, old, firstReport), 2)
			ls := handCommand("ls")
			ls["checkpoint"] = unbound
			next, secondReport := scenario.writeScenario("second", []map[string]any{handStart("codex", probeNewSession), ls})
			requireHandResults(t, scenario.launchIn(pane, second, secondReport, map[string]func(){unbound: func() {
				doc := w.boardMembersMatchListing("unbound tmux member", env)
				requireSubset(t, boardRow(t, doc, "Board Unbound"), map[string]any{
					"presence": "active", "location.host": "tmux", "session.unbound": true, "resume.session": probeOldSession,
				})
			}}, scenario.runtime["codex"], w.executable, next, secondReport), 2)
			w.boardMembersMatchListing("after the runtimes exit", env)
		})
	})
	t.Run("herdr", func(t *testing.T) {
		t.Parallel()
		runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
			dir := filepath.Join(w.sandbox, "herdr-driver")
			mkdirFixture(t, dir)
			write := func(name, content string) { writeFixture(t, filepath.Join(dir, name), content) }
			socket := filepath.Join(dir, "herdr.sock")
			write("capabilities", `{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear"],"paneId":{"prefix":"herdr-"},"target":"h{n}","callerEnv":["FIXTURE_HERDR_PANE"],"conditionalPublish":true}}`)
			write("caller", fmt.Sprintf(`{"ok":{"pane":{"id":"herdr-1","socket":%q,"shellPid":%d}}}`, socket, os.Getpid()))
			write("server", fmt.Sprintf(`{"ok":{"server":{"socket":%q,"pid":%d,"startTime":"opaque"}}}`, socket, os.Getpid()))
			write("snapshot", fmt.Sprintf(`{"ok":{"panes":[{"id":"herdr-1","panePid":%d,"command":"sh","target":"h1","cwd":null,"agentName":null,"suggestedName":null,"marker":__MARKER__}]}}`, os.Getpid()))
			write("marker", "null")
			driver := filepath.Join(dir, "tmt-driver-herdr")
			linkFixtureScript(t, driver, herdrFixtureDriver+"\n# "+driver+"\n")
			w.jsonCommand("driver", "install", driver, "--yes")
			member := w.outside()
			member.env["FIXTURE_HERDR_PANE"] = "herdr-1"
			member.jsonCommand("name", "Board Herdr")
			doc := w.boardMembersMatchListing("herdr member", nil)
			requireSubset(t, boardRow(t, doc, "Board Herdr"), map[string]any{
				"presence": "active", "pane": "herdr-1", "location.host": "herdr", "driver": "herdr", "address": "herdr:h1",
			})
			w.requireNoTmux()
		})
	})
}
