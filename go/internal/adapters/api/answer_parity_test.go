package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// TestAnswerSelectionAndRefusalsMatchNative pairs `tmt answer`, the
// recipient's reply selected by identity instead of a receipt: native
// cli/src/answer_command.rs run_selected :150-185 and answer_failure :61-93
// over tmt-core request/service/answers.rs answer_target :117-160
// (ANSWER_NOT_WAITING, ANSWER_AMBIGUOUS, X_NOT_FOUND, ANSWER_INPUT_INVALID).
// Storage only: every sender is named, so no command needs a pane.
//
// Each row is the whole JSON document with its exit status, IDs and clocks
// masked; the two rejections whose text carries lines are also compared in
// human form. After every refusal the stored attempts are compared too, so a
// refusal that stored or answered something differs.
//
// Not paired here: an expired attempt (the CLI takes no clock) and a prompt
// that is no longer retained ("(prompt no longer retained)").
func TestAnswerSelectionAndRefusalsMatchNative(t *testing.T) {
	answers := map[string][]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		worker, lead, other := w.identity("Worker"), w.identity("Lead"), w.identity("Other")
		d := &digestPairWorld{w: w, names: strings.NewReplacer(worker, "<worker>", lead, "<lead>", other, "<other>", w.root, "<root>")}
		talk := func(to, from, text string) string {
			t.Helper()
			sent := w.runCli(nil, "talk", to, text, "--identity", from, "--detach", "--json")
			var queued struct{ RequestID string }
			if sent.ExitCode != 0 || json.Unmarshal(sent.Stdout, &queued) != nil || queued.RequestID == "" {
				t.Fatalf("talk %s -> %s = %d %q %q", from, to, sent.ExitCode, sent.Stdout, sent.Stderr)
			}
			return queued.RequestID
		}
		// Every attempt with its status and whether a response is stored
		// for it: what a refusal must leave as it was.
		stored := func() string {
			tables := w.everyTable()
			answered := map[any]bool{}
			for _, response := range tables["request_responses"] {
				answered[response["request_id"]] = true
			}
			var rows []string
			for _, row := range tables["request_attempts"] {
				text, _, _ := strings.Cut(fmt.Sprint(row["message_text"]), "\r")
				rows = append(rows, fmt.Sprintf("%q %v answered=%t", strings.TrimSpace(text), row["status"], answered[row["request_id"]]))
			}
			return strings.Join(rows, "; ")
		}
		row := func(label, wantCode string, args ...string) {
			t.Helper()
			result := w.runCli(nil, append([]string{"answer", "--identity", "Worker"}, args...)...)
			d.got = append(d.got, fmt.Sprintf("%s -> %d stdout=%s stderr=%s", label, result.ExitCode,
				d.mask(string(result.Stdout)), d.mask(string(result.Stderr))), label+" stored -> "+stored())
			if wantCode != "" && !strings.Contains(string(result.Stdout)+string(result.Stderr), wantCode) {
				t.Errorf("%s: %s lacks %s: %d %q %q", w.rt.name, label, wantCode, result.ExitCode, result.Stdout, result.Stderr)
			}
		}

		// (a) Nobody is waiting.
		row("not waiting", `"code":"ANSWER_NOT_WAITING"`, "Lead", "nothing to answer", "--json")
		row("not waiting, human", "is not waiting on you", "Lead", "nothing to answer")

		// (b) Two open requests from one originator: a prompt whose first
		// line ends in CRLF, and one that starts with an empty line.
		crlf := talk("Worker", "Lead", "first line\r\nsecond line")
		talk("Worker", "Lead", "\nstarts with an empty line")
		row("ambiguous", `"code":"ANSWER_AMBIGUOUS"`, "Lead", "which one", "--json")
		row("ambiguous, human", "requests; nothing was sent", "Lead", "which one")

		// (c) --request selects one of them; the other stays open.
		row("selected by request", `"`+crlf+`"`, "--request", crlf, "answer to the first", "--json")
		inbox := w.runCli(nil, "inbox", "--identity", "Worker", "--json")
		d.got = append(d.got, fmt.Sprintf("inbox after selection -> %d %s", inbox.ExitCode, d.mask(string(inbox.Stdout))))

		// (d), (e) A request that is not this recipient's, and one another
		// originator sent: not found, without and with the named originator.
		foreign := talk("Other", "Lead", "addressed to Other")
		fromOther := talk("Worker", "Other", "sent by Other")
		row("not addressed to you", `"code":"X_NOT_FOUND"`, "--request", foreign, "not mine", "--json")
		row("not one the named originator sent", `"code":"X_NOT_FOUND"`, "Lead", "--request", fromOther, "wrong sender", "--json")

		// (f) Neither an originator nor a request: observed, each arm's own.
		row("neither originator nor request", "", "--json")

		// (h) An originator that does not exist.
		row("unknown originator", "", "Nobody", "to nobody", "--json")

		// (g) One open request from the originator, answered by name.
		row("answered by name", `"status"`, "Lead", "answer by name", "--json")

		// The originator given as its UUID: the single open request is
		// answered, and then the refusal shows which label a UUID gets.
		row("answered by originator UUID", `"status"`, other, "answer by UUID", "--json")
		row("not waiting, originator UUID", `"code":"ANSWER_NOT_WAITING"`, other, "again", "--json")
		row("not waiting, originator UUID, human", "is not waiting on you", other, "again")
		answers[w.rt.name] = d.got
	})
	compareDigestPair(t, "tmt answer", answers)
}
