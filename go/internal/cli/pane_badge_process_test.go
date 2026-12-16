//go:build darwin || linux

package cli

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const userBorderFormat = "#[align=left]#{window_index}.#{pane_index}#[align=right]repo/branch"

// badgeWorld is a cat caller pane whose window carries a user appearance.
type badgeWorld struct {
	*cliProcessWorld
	caller *cliProcessWorld
	server *tmuxtest.Server
	pane   string
}

func (w *cliProcessWorld) newBadgeWorld(appearance bool) badgeWorld {
	w.t.Helper()
	caller, server := w.catCaller()
	b := badgeWorld{w, caller, server, caller.env["TMUX_PANE"]}
	if appearance {
		server.Run("select-pane", "-t", b.pane, "-T", "original application title")
		server.Run("set-option", "-w", "-t", b.pane, "pane-border-status", "bottom")
		server.Run("set-option", "-w", "-t", b.pane, "pane-border-format", userBorderFormat)
		server.Run("set-option", "-w", "-t", b.pane, "pane-border-style", "fg=green")
	}
	return b
}

func (b badgeWorld) badgeFragment() string {
	option := b.badgeOption()
	return "#{?" + option + ", [#{" + option + "}],}"
}

func (b badgeWorld) borderOwner() string {
	return strings.TrimSuffix(b.badgeOption(), "badge") + "border"
}

func (b badgeWorld) local(option string, pane ...string) string {
	target := b.pane
	if len(pane) > 0 {
		target = pane[0]
	}
	return b.server.Run("show-options", "-p", "-qv", "-t", target, option)
}

// badge reads the label with UTF-8 output requested.
func (b badgeWorld) badge(pane ...string) string {
	target := b.pane
	if len(pane) > 0 {
		target = pane[0]
	}
	return strings.TrimSpace(b.server.Run("-u", "show-options", "-p", "-qv", "-t", target, b.badgeOption()))
}

func (b badgeWorld) appearance() map[string]string {
	return map[string]string{
		"globalFormat": b.server.Run("show-options", "-gw", "-v", "pane-border-format"),
		"title":        b.server.Run("display-message", "-p", "-t", b.pane, "#{pane_title}"),
		"position":     b.server.Run("show-options", "-w", "-v", "-t", b.pane, "pane-border-status"),
		"format":       b.server.Run("show-options", "-w", "-v", "-t", b.pane, "pane-border-format"),
		"style":        b.server.Run("show-options", "-w", "-v", "-t", b.pane, "pane-border-style"),
	}
}

func (b badgeWorld) requireAppearance(label string, want map[string]string) {
	b.t.Helper()
	if got := b.appearance(); !maps.Equal(got, want) {
		b.t.Fatalf("%s: appearance %q, want %q", label, got, want)
	}
}

func (b badgeWorld) render(format string) string {
	return strings.TrimSpace(b.server.Run("-u", "display-message", "-p", "-t", b.pane, format))
}

func (b badgeWorld) bindings() int {
	return len(b.rows("SELECT id FROM bindings"))
}

// denying is the caller with tmux calls naming word refused (only for
// command, when given); the returned path logs each refusal.
func (b badgeWorld) denying(word, command string) (*cliProcessWorld, string) {
	b.t.Helper()
	traced, _ := traceTmux(b.t, b.caller)
	log := filepath.Join(b.t.TempDir(), "denied.log")
	traced.env["TMT_TEST_DENY_WORD"], traced.env["TMT_TEST_DENY_LOG"] = word, log
	if command != "" {
		traced.env["TMT_TEST_DENY_COMMAND"] = command
	}
	return traced, log
}

// Ported: non-invasive pane badge presentation (pane-badge.e2e). The
// provider-runtime case ("keeps hook and talk recovery refreshes silent when
// window borders are off") stays in TypeScript.
func TestPaneBadgeProcess(t *testing.T) {
	t.Parallel()
	// Ported: prefixes only the bound pane, preserves shared formats, and
	// renames without stacking.
	t.Run("prefix rename and restore", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(true)
			peer := strings.TrimSpace(b.server.Run("split-window", "-d", "-t", b.pane, "-P", "-F", "#{pane_id}", "/bin/sh", "-c", "exec cat"))
			before := b.appearance()
			if b.local("pane-border-format") != "" {
				t.Fatal("pane already has a local format")
			}
			b.caller.jsonCommand("name", "alice")
			installed := b.badgeFragment() + userBorderFormat + "\n"
			if b.local("pane-border-format") != installed || b.local(b.borderOwner()) != installed ||
				b.local("pane-border-format", peer) != "" || b.local(b.borderOwner(), peer) != "" {
				t.Fatalf("installed %q owner %q", b.local("pane-border-format"), b.local(b.borderOwner()))
			}
			b.requireAppearance("after bind", before)
			rendered := func() string { return b.render("#{E:pane-border-format}") }
			if !strings.Contains(rendered(), "[alice (tmt)]") || !strings.Contains(rendered(), "repo/branch") {
				t.Fatalf("rendered %q", rendered())
			}
			b.caller.jsonCommand("this", "alice")
			b.caller.jsonCommand("identity", "rename", "alice", "bob")
			if b.badge() != "bob (tmt)" || !strings.Contains(rendered(), "[bob (tmt)]") || b.local("pane-border-format") != installed {
				t.Fatalf("after rename: badge %q rendered %q", b.badge(), rendered())
			}
			b.caller.jsonCommand("unbind")
			if b.local("pane-border-format") != "" || b.local(b.borderOwner()) != "" {
				t.Fatal("unbind kept the override")
			}
			b.requireAppearance("after unbind", before)
		})
	})

	// Ported: preserves a local user override, including an explicitly empty
	// one.
	for _, value := range []string{"", "user-local #{pane_index}"} {
		t.Run("local override "+value, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				b := w.newBadgeWorld(true)
				b.server.Run("set-option", "-p", "-t", b.pane, "pane-border-format", value)
				before := b.appearance()
				b.caller.jsonCommand("name", "alice")
				if b.local("pane-border-format") != value+"\n" || b.local(b.borderOwner()) != "" {
					t.Fatalf("override %q owner %q", b.local("pane-border-format"), b.local(b.borderOwner()))
				}
				b.caller.jsonCommand("unbind")
				if b.local("pane-border-format") != value+"\n" {
					t.Fatalf("override after unbind %q", b.local("pane-border-format"))
				}
				b.requireAppearance("after unbind", before)
			})
		})
	}

	// Ported: does not duplicate an inherited badge reference or claim a user
	// theme.
	t.Run("inherited badge reference", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(true)
			b.server.Run("set-option", "-w", "-t", b.pane, "pane-border-format", "user-left "+b.badgeFragment()+" user-right")
			before := b.appearance()
			b.caller.jsonCommand("name", "alice")
			if b.local("pane-border-format") != "" || b.local(b.borderOwner()) != "" {
				t.Fatal("bind claimed an integrated theme")
			}
			b.caller.jsonCommand("unbind")
			b.requireAppearance("after unbind", before)
		})
	})

	// Ported: clears its exact override on off, but retains a later user edit
	// on cleanup.
	t.Run("off clears, user edit survives", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(true)
			before := b.appearance()
			b.caller.jsonCommand("name", "alice")
			if b.local(b.borderOwner()) == "" {
				t.Fatal("no owner after bind")
			}
			w.jsonCommand("config", "set", "ui.paneBadge", "off", "--global")
			b.caller.jsonCommand("this", "alice")
			if b.local("pane-border-format") != "" || b.local(b.borderOwner()) != "" {
				t.Fatal("off kept the override")
			}
			w.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
			b.caller.jsonCommand("this", "alice")
			b.server.Run("set-option", "-p", "-t", b.pane, "pane-border-format", "user edited after bind")
			b.caller.jsonCommand("unbind")
			if b.local("pane-border-format") != "user edited after bind\n" || b.badge() != "" {
				t.Fatalf("after unbind: format %q badge %q", b.local("pane-border-format"), b.badge())
			}
			b.requireAppearance("after unbind", before)
		})
	})

	// Ported: keeps the committed binding successful when border publication
	// is denied.
	t.Run("border publication denied", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(true)
			before := b.appearance()
			denying, log := b.denying("pane-border-format", "set-option")
			denying.jsonCommand("name", "alice")
			if b.bindings() != 1 || b.badge() != "alice (tmt)" || b.local("pane-border-format") != "" || b.local(b.borderOwner()) != "" {
				t.Fatalf("after denied bind: badge %q format %q", b.badge(), b.local("pane-border-format"))
			}
			denying.jsonCommand("unbind")
			if b.bindings() != 0 || string(mustRead(t, log)) != "denied\n" {
				t.Fatalf("denials %q", mustRead(t, log))
			}
			b.requireAppearance("after unbind", before)
		})
	})

	// Ported: prints one enable-command hint when window borders are off
	// without enabling them.
	t.Run("borders off hint", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(true)
			b.server.Run("set-option", "-w", "-t", b.pane, "pane-border-status", "off")
			before := b.appearance()
			result := b.caller.run("name", "alice", "--json")
			stderr := string(result.Stderr)
			if result.ExitCode != 0 || w.documentOf(result, nil)["name"] != "alice" || len(strings.Split(strings.TrimSpace(stderr), "\n")) != 1 ||
				!strings.Contains(stderr, "hint: pane borders are off; enable them with tmux") ||
				!strings.Contains(stderr, "set-option -w -t "+b.pane+" pane-border-status top") {
				t.Fatalf("name exit %d stderr %q", result.ExitCode, stderr)
			}
			if b.badge() != "alice (tmt)" || b.local("pane-border-format") != b.badgeFragment()+userBorderFormat+"\n" {
				t.Fatalf("badge %q format %q", b.badge(), b.local("pane-border-format"))
			}
			b.requireAppearance("after bind", before)
			b.caller.jsonCommand("unbind")
			b.requireAppearance("after unbind", before)
		})
	})

	// Ported: updates recorded run state without changing the theme and
	// clears on the next transition when off.
	t.Run("run state badge", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(false)
			format := "left " + b.badgeFragment() + " right"
			pane, steps := w.runLoopPane(b.caller, b.server, nil)
			b.server.Run("set-option", "-w", "-t", pane, "pane-border-format", format)
			w.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
			b.caller.jsonCommand("add", pane, "State", "-s")
			if b.badge(pane) != "State (tmt)" {
				t.Fatalf("badge %q", b.badge(pane))
			}
			const running = "#[push-default]#[fg=green]●#[default]#[pop-default] State (tmt)"
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("pane:\n%s\nbadge %q runtime %v", b.server.Run("capture-pane", "-p", "-t", pane), b.badge(pane),
						w.rows("SELECT runtime_state, runtime_pid FROM bindings"))
				}
			})
			for _, disable := range []bool{false, true} {
				step := steps.start("run", "State", "/bin/sleep", "300")
				waitForPrivateFake(t, t.Context(), func() (bool, error) {
					if code, ended := step.ended(); ended {
						t.Fatalf("run ended with %q before the running badge", code)
					}
					return b.badge(pane) == running, nil
				})
				if disable {
					w.jsonCommand("config", "set", "ui.paneBadge", "off", "--global")
				}
				b.server.Run("send-keys", "-t", pane, "C-c")
				if code := step.wait(); code != "130" {
					t.Fatalf("run exit %q", code)
				}
				want := "#[push-default]#[dim]○ State (tmt)#[default]#[pop-default]"
				if disable {
					want = ""
				}
				states := w.rows("SELECT runtime_state FROM bindings WHERE pane_id = '" + pane + "'")
				if b.badge(pane) != want || len(states) != 1 || states[0]["runtime_state"] != "ended" ||
					strings.TrimSpace(b.server.Run("show-options", "-w", "-v", "-t", pane, "pane-border-format")) != format {
					t.Fatalf("after run: badge %q states %v", b.badge(pane), states)
				}
			}
		})
	})

	// Ported: publishes the label by default without changing titles or
	// shared window layout.
	t.Run("default label with a grouped session", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(true)
			b.server.Run("new-session", "-d", "-t", "t", "-s", "grouped")
			before := b.appearance()
			b.caller.jsonCommand("name", "alice")
			if b.badge() != "alice (tmt)" {
				t.Fatalf("badge %q", b.badge())
			}
			b.requireAppearance("after bind", before)
			b.caller.jsonCommand("unbind")
			if b.badge() != "" {
				t.Fatalf("badge after unbind %q", b.badge())
			}
			b.requireAppearance("after unbind", before)
		})
	})

	// Ported: preserves titles and shared window layout with the badge turned
	// off.
	t.Run("badge off with a grouped session", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(true)
			w.jsonCommand("config", "set", "ui.paneBadge", "off", "--global")
			b.server.Run("new-session", "-d", "-t", "t", "-s", "grouped")
			before := b.appearance()
			b.caller.jsonCommand("name", "alice")
			if b.badge() != "" {
				t.Fatalf("badge %q", b.badge())
			}
			b.requireAppearance("after bind", before)
			b.caller.jsonCommand("this", "alice")
			b.caller.jsonCommand("unbind")
			b.requireAppearance("after unbind", before)
			if b.badge() != "" || b.bindings() != 0 || len(w.rows("SELECT id FROM identities")) != 1 {
				t.Fatal("badge, binding or identity count wrong")
			}
		})
	})

	// Ported: publishes only an opted-in label and applies config changes on
	// the next binding.
	t.Run("opted-in label and config changes", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(true)
			// An existing user fragment takes precedence over composition.
			integrated := strings.Replace(userBorderFormat, "#[align=right]", b.badgeFragment()+"#[align=right]", 1)
			b.server.Run("set-option", "-w", "-t", b.pane, "pane-border-format", integrated)
			b.server.Run("new-session", "-d", "-s", "independent", "/bin/sh", "-c", "exec cat")
			target := paneTarget(b.server, b.pane)
			b.server.Run("link-window", "-s", target[:strings.LastIndex(target, ".")], "-t", "independent:")
			before := b.appearance()
			w.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
			if b.badge() != "" {
				t.Fatal("badge before bind")
			}
			b.caller.jsonCommand("add", b.pane, "alice")
			rendered := b.render(integrated)
			if b.badge() != "alice (tmt)" || !strings.Contains(rendered, " [alice (tmt)]") || !strings.Contains(rendered, "repo/branch") {
				t.Fatalf("badge %q rendered %q", b.badge(), rendered)
			}
			b.requireAppearance("after bind", before)
			marker, bindings := w.paneMarker(b.server, b.pane), w.rows("SELECT * FROM bindings")
			b.caller.preflightError(5, "PANE_ALREADY_BOUND", "add", b.pane, "other")
			if b.badge() != "alice (tmt)" || w.paneMarker(b.server, b.pane) != marker {
				t.Fatal("conflict changed the badge or marker")
			}
			requireJSONEqual(t, "bindings", w.rows("SELECT * FROM bindings"), bindings)
			w.jsonCommand("config", "set", "ui.paneBadge", "off", "--global")
			if b.badge() != "alice (tmt)" {
				t.Fatal("config change applied before the next binding")
			}
			b.caller.jsonCommand("this", "alice")
			if b.badge() != "" || b.render(b.badgeFragment()) != "" {
				t.Fatalf("badge after off %q", b.badge())
			}
			w.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
			b.caller.jsonCommand("name", "alice")
			if b.badge() != "alice (tmt)" {
				t.Fatalf("badge after on %q", b.badge())
			}
			b.caller.jsonCommand("unbind")
			if b.badge() != "" {
				t.Fatal("badge after unbind")
			}
			b.requireAppearance("after unbind", before)
		})
	})

	// Ported: keeps format-like identity names literal in the cosmetic label.
	t.Run("format-like names stay literal", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(false)
			w.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
			const name = "#[fg=red]#{pane_title}#(false)"
			b.caller.jsonCommand("name", name)
			rows := w.rows("SELECT id, lifetime FROM identities")
			if len(rows) != 1 || rows[0]["lifetime"] != "temporary" {
				t.Fatalf("identities %v", rows)
			}
			const label = "＃[fg=red]＃{pane_title}＃(false) (tmt)"
			if b.badge() != label || b.render(b.badgeFragment()) != "["+label+"]" {
				t.Fatalf("badge %q rendered %q", b.badge(), b.render(b.badgeFragment()))
			}
			code, doc := w.humanWhoami(b.caller)
			requireJSONEqual(t, "whoami", map[string]any{"code": code, "doc": doc}, map[string]any{"code": 0, "doc": map[string]any{
				"interfaceKind": "container", "sessionState": "unknown", "bound": true, "session": map[string]any{"unbound": nil},
				"id": rows[0]["id"], "name": name, "pane": b.pane, "lifetime": "temporary"}})
		})
	})

	// Ported: expands the documented width-limited fragment only for a bound,
	// wide pane.
	t.Run("width-limited fragment", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(true)
			before := b.appearance()
			option := b.badgeOption()
			narrow := "#{?#{&&:#{" + option + "},#{e|>=:#{pane_width},80}}, [#{" + option + "}],}"
			w.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
			b.caller.jsonCommand("name", "alice")
			b.server.Run("resize-window", "-t", b.pane, "-x", "120")
			if got := b.render(narrow); got != "[alice (tmt)]" {
				t.Fatalf("wide %q", got)
			}
			b.server.Run("resize-window", "-t", b.pane, "-x", "60")
			if got := b.render(narrow); got != "" {
				t.Fatalf("narrow %q", got)
			}
			b.server.Run("resize-window", "-t", b.pane, "-x", "120")
			b.caller.jsonCommand("unbind")
			if got := b.render(narrow); got != "" {
				t.Fatalf("unbound %q", got)
			}
			b.requireAppearance("after unbind", before)
		})
	})

	// Ported: preserves successful binding and unbinding when badge writes
	// are denied.
	t.Run("badge writes denied", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(true)
			before := b.appearance()
			w.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
			denying, log := b.denying(b.badgeOption(), "")
			denying.jsonCommand("name", "alice")
			rows := w.rows("SELECT id, lifetime FROM identities")
			if len(rows) != 1 || rows[0]["lifetime"] != "temporary" {
				t.Fatalf("identities %v", rows)
			}
			code, doc := w.humanWhoami(denying)
			requireJSONEqual(t, "whoami", map[string]any{"code": code, "doc": doc}, map[string]any{"code": 0, "doc": map[string]any{
				"interfaceKind": "container", "sessionState": "unknown", "bound": true, "session": map[string]any{"unbound": nil},
				"id": rows[0]["id"], "name": "alice", "pane": b.pane, "lifetime": "temporary"}})
			if b.bindings() != 1 {
				t.Fatal("binding not committed")
			}
			denying.jsonCommand("unbind")
			if b.bindings() != 0 || strings.TrimSpace(string(mustRead(t, log))) != "denied\ndenied" {
				t.Fatalf("denials %q", mustRead(t, log))
			}
			b.requireAppearance("after unbind", before)
		})
	})

	// Ported: rejects invalid badge settings before binding but still permits
	// unbinding.
	t.Run("invalid badge settings", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			b := w.newBadgeWorld(true)
			before := b.appearance()
			w.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
			b.caller.jsonCommand("name", "alice")
			committed, marker := w.durableIdentityState(), w.paneMarker(b.server, b.pane)
			writeFixture(t, w.config, `{"ui":{"paneBadge":"invalid"}}`)
			for _, args := range [][]string{{"name", "alice"}, {"this", "alice"}, {"add", b.pane, "alice"}} {
				b.caller.preflightError(1, "CONFIG_ERROR", args...)
				requireJSONEqual(t, strings.Join(args, " "), w.durableIdentityState(), committed)
				if w.paneMarker(b.server, b.pane) != marker || b.badge() != "alice (tmt)" {
					t.Fatalf("%q changed the pane", args)
				}
			}
			b.caller.jsonCommand("unbind")
			if b.bindings() != 0 || b.badge() != "" {
				t.Fatal("unbind failed under invalid settings")
			}
			b.requireAppearance("after unbind", before)
		})
	})
}

// runLoop drives a pane that runs one CLI command per start, each on the
// pane's own terminal, so the pane's C-c reaches it.
type runLoop struct {
	t          *testing.T
	dir        string
	executable string
	n          int
}

type runStep struct {
	t    *testing.T
	exit string
}

// runLoopPane opens a window whose shell runs the CLI, on its terminal and
// with the caller's private environment plus extra, each time start is
// called with arguments.
func (w *cliProcessWorld) runLoopPane(caller *cliProcessWorld, server *tmuxtest.Server, extra map[string]string) (string, *runLoop) {
	w.t.Helper()
	dir := w.t.TempDir()
	env := maps.Clone(caller.env)
	delete(env, "TMUX")
	delete(env, "TMUX_PANE")
	maps.Copy(env, extra)
	launcher := []string{"exec", "/usr/bin/env", "-i"}
	for _, key := range slices.Sorted(maps.Keys(env)) {
		launcher = append(launcher, shellWord(key+"="+env[key]))
	}
	// "$@" is the step's own KEY=VALUE settings, then the executable and
	// its arguments (startWith).
	launcher = append(launcher, `"TMUX=$TMUX"`, `"TMUX_PANE=$TMUX_PANE"`, `"$@"`)
	linkFixtureScript(w.t, filepath.Join(dir, "run-cli"), "#!/bin/sh\n"+strings.Join(launcher, " ")+"\n")
	// set -m: each run is its own foreground job and process group, as from
	// the e2e's interactive shell, so a signal to the CLI's group never
	// ends this loop, and the terminal's C-c reaches the CLI. Each go.N file
	// holds that run's arguments, one per line.
	const script = `set -m
n=1
while :; do
	waited=0
	while [ ! -e "go.$n" ]; do
		waited=$((waited + 1)); [ "$waited" -le 6000 ] || exit 124
		/bin/sleep 0.01
	done
	set --
	while IFS= read -r arg; do set -- "$@" "$arg"; done < "go.$n"
	./run-cli "$@"
	printf '%s' "$?" > exit.tmp && mv exit.tmp "exit.$n"
	n=$((n + 1))
done`
	pane := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:", "-c", dir, "/bin/sh", "-c", script))
	return pane, &runLoop{t: w.t, dir: dir, executable: w.executable}
}

// start runs the CLI with args in the loop pane.
func (l *runLoop) start(args ...string) runStep {
	l.t.Helper()
	return l.startWith(nil, args...)
}

// startWith is start with settings added to this run's environment.
func (l *runLoop) startWith(settings map[string]string, args ...string) runStep {
	l.t.Helper()
	l.n++
	var lines []string
	for _, key := range slices.Sorted(maps.Keys(settings)) {
		lines = append(lines, key+"="+settings[key])
	}
	lines = append(append(lines, l.executable), args...)
	writeFixture(l.t, filepath.Join(l.dir, "go.tmp"), strings.Join(lines, "\n")+"\n")
	if err := os.Rename(filepath.Join(l.dir, "go.tmp"), filepath.Join(l.dir, "go."+strconv.Itoa(l.n))); err != nil {
		l.t.Fatal(err)
	}
	return runStep{t: l.t, exit: filepath.Join(l.dir, "exit."+strconv.Itoa(l.n))}
}

// ended reports the run's exit status once it has one.
func (s runStep) ended() (string, bool) {
	data, err := os.ReadFile(s.exit)
	return string(data), err == nil
}

func (s runStep) wait() string {
	s.t.Helper()
	waitForPrivateFake(s.t, s.t.Context(), func() (bool, error) {
		_, err := os.Stat(s.exit)
		return err == nil, nil
	})
	return string(mustRead(s.t, s.exit))
}
