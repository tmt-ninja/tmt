package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// A fresh managed agy member keeps an already due Digest item until its first
// turn ends, whether its SessionStart arrives before or after foreground
// admission (#6857). The only stage that blocks the handoff is the idle gate:
// agy documents SessionStart as a pre-model boundary, not as an input-ready
// prompt (contracts/identity-status-v1.md, initial activity). A provider
// signal that qualifies startup must change these expectations.
func TestManagedAgyStartupDigestWaitsForFirstTurn(t *testing.T) {
	for _, order := range []string{"foreground first", "hook first"} {
		t.Run(order, func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				agyStartupDigest(t, w, order == "hook first")
			})
		})
	}
}

func agyStartupDigest(t *testing.T, w *cliProcessWorld, hookFirst bool) {
	scenario := w.providerScenario()
	owner := scenario.owner()
	member := field(owner.jsonCommand("identity", "create", "Member"), "identity.id").(string)
	lead := field(owner.jsonCommand("identity", "create", "Lead"), "identity.id").(string)
	policy := owner.api("digest.policy.set", map[string]any{"identityId": member, "ownerIdentityId": lead,
		"setterIdentityId": lead, "expectedRevision": 0, "untilMs": time.Now().Add(10 * time.Minute).UnixMilli()}, "")
	if policy.status != 0 {
		t.Fatalf("digest policy: %d %v", policy.status, policy.body)
	}
	// An unbound member keeps a held request: it is due before the launch.
	// The sender is not the policy owner, whose messages are never held.
	owner.jsonCommand("identity", "create", "Peer")
	sent := owner.jsonCommand("talk", "Member", "startup brief", "--detach", "--identity", "Peer")
	request := field(sent, "requestId").(string)
	due := owner.api("digest.checklist.dueNow", map[string]any{"identityId": member}, "")
	if due.status != 0 || due.body["heldCount"] != float64(1) {
		t.Fatalf("held before launch: %d %v sent %v", due.status, due.body, sent)
	}

	const session = "55555555-5555-4555-8555-555555555555"
	hook := func(input map[string]any) map[string]any {
		input["conversationId"] = session
		return map[string]any{"args": []string{"__hook", "agy"}, "input": input}
	}
	held := filepath.Join(w.sandbox, "held")
	staged := filepath.Join(w.sandbox, "staged")
	ready := filepath.Join(w.sandbox, "ready")
	firstTurn := filepath.Join(w.sandbox, "first-turn")
	flush := func() apiReply {
		return owner.api("digest.checklist.flush", map[string]any{"identityId": member}, "")
	}
	blocked := func() {
		t.Helper()
		// Admission is complete and names the conversation, with no activity.
		rows := w.rows(`SELECT b.runtime_state, b.observed_provider_session_id,
			json_extract(p.driver_state,'$.activity') AS activity,
			json_extract(p.driver_state,'$.noStartupIdle.session') AS suppressed
			FROM bindings b JOIN identity_session_preferences p ON p.identity_id=b.identity_id
			WHERE b.identity_id=` + sqlText(member))
		if len(rows) != 1 || rows[0]["runtime_state"] != "running" || rows[0]["observed_provider_session_id"] != session ||
			rows[0]["activity"] != nil || rows[0]["suppressed"] != session {
			t.Fatalf("admitted startup = %v", rows)
		}
		if result := flush(); result.status != 0 || result.body["state"] != "not_idle" {
			t.Fatalf("startup flush = %d %v", result.status, result.body)
		}
		// Nothing was claimed or typed: the original item is still unassigned.
		item := w.rows("SELECT checklist_id FROM focus_items WHERE request_id=" + sqlText(request))
		if len(item) != 1 || item[0]["checklist_id"] != nil || len(w.rows("SELECT id FROM focus_checklists")) != 0 {
			t.Fatalf("held item before the first turn = %v", item)
		}
	}
	admitted := func() {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for len(w.rows(`SELECT 1 AS one FROM bindings WHERE identity_id=`+sqlText(member)+
			` AND runtime_state='running' AND launch_owner_pid IS NOT NULL`)) == 0 {
			if time.Now().After(deadline) {
				t.Fatal("foreground admission did not commit")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	start := hook(map[string]any{"hookEventName": "SessionStart"})
	var steps []map[string]any
	checkpoints := map[string]func(){}
	gate := t.TempDir()
	release := filepath.Join(gate, "release")
	if hookFirst {
		steps = []map[string]any{{"args": []string{"whoami", "--json"}, "checkpoint": held}, start,
			{"args": []string{"whoami", "--json"}, "checkpoint": staged}}
		checkpoints[held] = func() {
			// The launcher is held in its pane probe: nothing is admitted.
			waitForMarker(t, filepath.Join(gate, "entered"))
			if rows := w.rows(`SELECT runtime_state FROM bindings WHERE identity_id=` + sqlText(member)); len(rows) != 1 || rows[0]["runtime_state"] == "running" {
				t.Fatalf("launcher was not held before admission: %v", rows)
			}
		}
		checkpoints[staged] = func() {
			// The early start is staged on the pending launch, not admitted.
			rows := w.rows("SELECT status, provider_session FROM launch_observations")
			if len(rows) != 1 || rows[0]["status"] != "pending" || rows[0]["provider_session"] != session {
				t.Fatalf("early start = %v", rows)
			}
			writeFixture(t, release, "")
			admitted()
		}
		steps = append(steps, map[string]any{"args": []string{"whoami", "--json"}, "checkpoint": ready})
	} else {
		steps = []map[string]any{{"args": []string{"whoami", "--json"}, "checkpoint": held}, start,
			{"args": []string{"whoami", "--json"}, "checkpoint": ready}}
		checkpoints[held] = admitted
	}
	checkpoints[ready] = blocked
	// Positive control: the same held item is delivered after one turn.
	steps = append(steps,
		hook(map[string]any{"hookEventName": "PreInvocation", "invocationNum": 1, "lastUserInput": "first prompt"}),
		scenario.flushStep(hook(map[string]any{"hookEventName": "Stop", "terminationReason": "NO_TOOL_CALL",
			"executionNum": 1, "fullyIdle": true, "finalModelOutput": "done"})),
		map[string]any{"args": []string{"whoami", "--json"}, "checkpoint": firstTurn})
	checkpoints[firstTurn] = func() {
		if result := flush(); result.status != 0 || result.body["state"] != "delivered" {
			t.Fatalf("flush after the first turn = %d %v", result.status, result.body)
		}
		item := w.rows("SELECT c.state FROM focus_items i JOIN focus_checklists c ON c.id=i.checklist_id WHERE i.request_id=" + sqlText(request))
		if len(item) != 1 || item[0]["state"] != "delivered" {
			t.Fatalf("delivered checklist = %v", item)
		}
	}

	path, report := scenario.writeScenario("agy-startup", steps)
	argv := []string{w.executable, "run", "--host", "tmux", "--no-channel", "-s", "Member",
		scenario.runtime["agy"], w.executable, path, report}
	if hookFirst {
		// Hold only the launcher's tmux calls while it has a live agy child:
		// the pane probe that precedes foreground admission.
		linkFixtureScript(t, filepath.Join(gate, "tmux"), `#!/bin/sh
if [ ! -e "$GATE/release" ] && /usr/bin/pgrep -P $PPID -x agy >/dev/null; then
 : > "$GATE/entered"
 n=0
 while [ ! -e "$GATE/release" ]; do
  n=$((n+1)); [ "$n" -le 500 ] || exit 124
  /bin/sleep 0.01
 done
fi
PATH="$REAL_PATH" exec tmux "$@"
`)
		argv = append([]string{"/usr/bin/env", "GATE=" + gate, "REAL_PATH=" + clitest.ToolPath,
			"PATH=" + gate + string(os.PathListSeparator) + clitest.ToolPath}, argv...)
	}
	results := scenario.launch(filepath.Join(w.sandbox, "home"), report, checkpoints, argv...)
	requireCleanResults(t, results, len(steps))
	// The launcher is reaped before its private state is removed.
	if status := scenario.exitStatus(strings.TrimSuffix(report, ".json") + ".log"); status != "0" {
		t.Fatalf("tmt run exit = %s", status)
	}
}

func waitForMarker(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not appear", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
