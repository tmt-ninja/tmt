package api

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestUnmanagedBuiltInMemberHeldDigestCheckMatchesNative is the CLI-14
// row for an unmanaged built-in member: `tmt name Worker` from the shell of
// a built-in terminal binds Worker on the pty host with no provider. Held
// Digest work for Worker (a non-owner dispatch, marked due) stays held on
// `check --capture-only`; a plain `check` runs native digest.rs flush,
// whose ordinary fallback (a recipient that cannot report idle) needs only
// delivery readiness. The rows record each check, the checklist history and
// whether the held message reached the member's screen, on both runtimes.
func TestUnmanagedBuiltInMemberHeldDigestCheckMatchesNative(t *testing.T) {
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	const message = "tmt-held-builtin-item"
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var terminals, ids []string
		normalize := func(text string) string {
			for _, id := range liveTerminalID.FindAllString(text, -1) {
				if !slices.Contains(terminals, id) {
					terminals = append(terminals, id)
				}
			}
			for i, id := range terminals {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<terminal-%d>", i+1))
			}
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>").Replace(text)
			for _, id := range liveUUID.FindAllString(text, -1) {
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
			for i, id := range ids {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<id-%d>", i+1))
			}
			return clock.ReplaceAllString(text, `$1:0`)
		}
		var got []string
		record := func(label string, status int, answer string) {
			got = append(got, fmt.Sprintf("%s -> %d %s", label, status, normalize(answer)))
		}
		as := func(identity, operation string, input any) (int, string) {
			t.Helper()
			envelope := map[string]any{"version": 1, "operation": operation, "input": input}
			if identity != "" {
				envelope["identity"] = identity
			}
			data, err := json.Marshal(envelope)
			if err != nil {
				t.Fatal(err)
			}
			res := w.run(w.outside, data, "api")
			return res.ExitCode, strings.TrimSpace(string(res.Stdout)) + "|" + string(res.Stderr)
		}
		call := func(label, identity, operation string, input any) {
			t.Helper()
			status, answer := as(identity, operation, input)
			record(label, status, answer)
		}
		cli := func(args ...string) (int, string) {
			res := w.run(w.outside, nil, args...)
			return res.ExitCode, strings.TrimSpace(string(res.Stdout)) + "|" + strings.TrimSpace(string(res.Stderr))
		}
		deadline := time.Now().Add(20 * time.Second)
		waitFor := func(what string, done func() bool) {
			t.Helper()
			for !done() {
				if time.Now().After(deadline) {
					t.Fatalf("%s: %s never happened", w.rt.name, what)
				}
				time.Sleep(50 * time.Millisecond)
			}
		}

		_, opened := w.api("terminal.open", `{"identityId":"`+w.memberID+`"}`)
		terminal := liveTerminalID.FindString(opened)
		if terminal == "" {
			t.Fatalf("%s terminal.open answered no terminal: %s", w.rt.name, opened)
		}
		read := func() string {
			_, answer := w.api("terminal.read", `{"terminalId":"`+terminal+`"}`)
			return answer
		}
		// The terminal is ready once its member lists it idle, as in the
		// typed and pending pair.
		waitFor("idle terminal", func() bool {
			_, listed := w.api("terminal.list", `{"identityId":"`+w.memberID+`"}`)
			return regexp.MustCompile(`"terminalId":"` + terminal + `"[^}]*"busy":false`).MatchString(listed)
		})
		// The shell of the built-in terminal names Worker on its own pane.
		named := filepath.Join(w.sandbox, "worker-named")
		line := fmt.Sprintf("%q name Worker --json > %q 2>&1; printf '%%s' \"$?\" > %q.status", w.rt.executable, named, named)
		run, _ := json.Marshal(map[string]string{"identityId": w.memberID, "terminalId": terminal, "command": line})
		if status, answer := w.api("terminal.run", string(run)); status != 0 {
			t.Fatalf("%s terminal.run name Worker = %d %s", w.rt.name, status, answer)
		}
		waitFor("name Worker", func() bool { data, err := os.ReadFile(named + ".status"); return err == nil && len(data) != 0 })
		if data, _ := os.ReadFile(named + ".status"); string(data) != "0" {
			out, _ := os.ReadFile(named)
			t.Fatalf("%s name Worker in the built-in terminal exited %s: %s", w.rt.name, data, out)
		}
		var worker struct{ ID string }
		if out, _ := os.ReadFile(named); json.Unmarshal(out, &worker) != nil || worker.ID == "" {
			t.Fatalf("%s name Worker output %s", w.rt.name, out)
		}
		status, listed := cli("ls", "Worker", "--json")
		record("ls Worker", status, listed)
		lead := w.run(w.outside, nil, "identity", "create", "Lead", "--json")
		var owner struct{ Identity struct{ ID string } }
		if lead.ExitCode != 0 || json.Unmarshal(lead.Stdout, &owner) != nil || owner.Identity.ID == "" {
			t.Fatalf("%s identity create Lead = %d %s", w.rt.name, lead.ExitCode, lead.Stdout)
		}
		until := time.Now().Add(time.Minute).UnixMilli()
		call("policy", "", "digest.policy.set", map[string]any{"identityId": worker.ID, "ownerIdentityId": owner.Identity.ID,
			"setterIdentityId": owner.Identity.ID, "expectedRevision": 0, "untilMs": until})
		call("dispatch", w.memberID, "dispatch.create", map[string]any{"operationId": "77777777-7777-4777-8777-777777777777",
			"recipientIds": []string{worker.ID}, "message": message})
		call("due", "", "digest.checklist.dueNow", map[string]any{"identityId": worker.ID})
		history := func(label string) {
			call(label+" history", "", "digest.checklist.history", map[string]any{"identityId": worker.ID})
		}
		status, out := cli("check", "Worker", "--lines", "1", "--capture-only", "--json")
		record("check capture-only", status, out)
		history("capture-only")
		status, out = cli("check", "Worker", "--lines", "1", "--json")
		record("check", status, out)
		history("check")
		// Delivery types into the member's shell; the screen shows it or not.
		shown := false
		until2 := time.Now().Add(3 * time.Second)
		for !shown && time.Now().Before(until2) {
			shown = strings.Contains(read(), message)
			time.Sleep(50 * time.Millisecond)
		}
		got = append(got, fmt.Sprintf("screen shows the held message: %t", shown))
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		if len(native) != len(answers["go"]) {
			t.Fatalf("row counts differ: go %d, native %d\nnative: %q", len(answers["go"]), len(native), native)
		}
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("unmanaged built-in held check differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}
