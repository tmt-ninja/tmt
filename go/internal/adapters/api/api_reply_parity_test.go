//go:build darwin || linux

package api

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestAPIRepliedRequestAnswersMatchNativeBytes pairs the request answers
// that need a real reply: a talk delivered into the live member's pane,
// the member's `tmt reply` with the exact receipt it was given (read from
// the delivered text, never retyped), then requests.list, requests.show
// and responses.recent from outside. Only ids, times and the state root
// are normalized.
func TestAPIRepliedRequestAnswersMatchNativeBytes(t *testing.T) {
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	receiptLine := regexp.MustCompile(`reply (\S+) --receipt (\S+)`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		var ids []string
		normalize := func(text string) string {
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>").Replace(text)
			for _, id := range uuid.FindAllString(text, -1) {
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
		record := func(label string, res string) { got = append(got, label+" -> "+normalize(res)) }
		// The member's pane keeps every delivered byte in a file instead of
		// running it as shell input.
		delivered := filepath.Join(w.sandbox, "delivered")
		w.server.Run("send-keys", "-t", w.pane, "-l", "exec cat > "+delivered)
		w.server.Run("send-keys", "-t", w.pane, "Enter")
		waitFor := func(label string, ready func() bool) {
			t.Helper()
			deadline := time.Now().Add(20 * time.Second)
			for !ready() {
				if time.Now().After(deadline) {
					t.Fatalf("%s: timed out waiting for %s", w.rt.name, label)
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
		waitFor("the pane's cat", func() bool {
			return strings.TrimSpace(w.server.Run("display-message", "-p", "-t", w.pane, "#{pane_current_command}")) == "cat"
		})
		asker := w.run(w.outside, nil, "identity", "create", "Asker", "--json")
		askerID := uuid.FindString(string(asker.Stdout))
		if asker.ExitCode != 0 || askerID == "" {
			t.Fatalf("identity create = %d %s %s", asker.ExitCode, asker.Stdout, asker.Stderr)
		}
		talk := w.run(w.outside, nil, "talk", "Peer", "Which branch is green?", "--detach", "--identity", "Asker")
		got = append(got, fmt.Sprintf("talk -> %d %s|%s", talk.ExitCode, normalize(string(talk.Stdout)), normalize(string(talk.Stderr))))
		var match []string
		waitFor("the delivered reply line", func() bool {
			body, _ := os.ReadFile(delivered)
			match = receiptLine.FindStringSubmatch(string(body))
			return match != nil
		})
		reply := w.run(w.inPane, nil, "reply", match[1], "--receipt", match[2], "--message", "main is green")
		got = append(got, fmt.Sprintf("reply -> %d %s|%s", reply.ExitCode, normalize(string(reply.Stdout)), normalize(string(reply.Stderr))))
		for _, view := range []struct{ label, input string }{
			{"requests.list recipient", `{"recipientId":"` + w.memberID + `"}`},
			{"requests.list results", `{"originatorId":"` + askerID + `","view":"results"}`},
			{"requests.list answers", `{"originatorId":"` + askerID + `","view":"answers"}`},
			{"requests.list conversation", `{"memberId":"` + w.memberID + `","view":"conversation"}`},
		} {
			_, answer := w.api("requests.list", view.input)
			record(view.label, answer)
		}
		_, show := w.api("requests.show", `{"requestId":"`+match[1]+`"}`)
		record("requests.show", show)
		_, recent := w.api("responses.recent", `{"identityId":"`+w.memberID+`"}`)
		record("responses.recent", recent)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("replied request answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}
