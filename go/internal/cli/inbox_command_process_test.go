package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Ported from typescript/test/native/inbox.test.ts: the durable identity inbox
// through the built executable of each arm, with no host driver and no tmux
// call (forEachOfflineRuntime), request rows read through SQL.

var regexpQueued = regexp.MustCompile(`Queued request (req_[\w-]+) for Receiver`)

func (w *cliProcessWorld) documentOf(result ports.Bounded, err error) map[string]any {
	w.t.Helper()
	var doc map[string]any
	if err != nil || json.Unmarshal(result.Stdout, &doc) != nil {
		w.t.Fatalf("%+v stdout %q stderr %q (%v)", result, result.Stdout, result.Stderr, err)
	}
	return doc
}

// requireSubset requires every dotted path in want to equal its value in doc.
func requireSubset(t *testing.T, doc map[string]any, want map[string]any) {
	t.Helper()
	for path, value := range want {
		if got := field(doc, path); !reflect.DeepEqual(got, value) {
			t.Fatalf("%s = %#v, want %#v in %v", path, got, value, doc)
		}
	}
}

func onlyItem(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	items, _ := doc["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items %v", doc)
	}
	return items[0].(map[string]any)
}

func (w *cliProcessWorld) attemptState(requestID string) map[string]any {
	w.t.Helper()
	rows := w.rows("SELECT wait_active, status, wake_state FROM request_attempts WHERE request_id = '" + requestID + "'")
	if len(rows) != 1 {
		w.t.Fatalf("attempts %v", rows)
	}
	return rows[0]
}

func (w *cliProcessWorld) requireNoObservers() {
	w.t.Helper()
	requireMissing(w.t, filepath.Join(w.root, "request-observers"))
}

func requireMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s exists (%v)", path, err)
	}
}

func TestInboxCommandProcess(t *testing.T) {
	// Ported: waits by default for a listener-pulled reply without any host
	// driver.
	t.Run("default wait", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.createdIdentity("Sender")
			recipient := w.createdIdentity("Receiver")["id"].(string)
			writeFixture(t, w.config, `{"defaults":{"timeout":5,"pollInterval":0.01}}`)
			type outcome struct {
				result ports.Bounded
				err    error
			}
			listening, sending := make(chan outcome, 1), make(chan outcome, 1)
			go func() {
				result, err := w.start(w.sandbox, nil, nil, "x", "listen", "--identity", recipient, "--timeout", "4s", "--debounce", "1ms", "--json")
				listening <- outcome{result, err}
			}()
			go func() {
				// No --timeout: ordinary talk uses the configured foreground
				// waiter instead of returning queued at once.
				result, err := w.start(w.sandbox, nil, nil, "talk", "Receiver", "reply through inbox", "--identity", "Sender", "--json")
				sending <- outcome{result, err}
			}()
			heard := <-listening
			incoming := w.documentOf(heard.result, heard.err)
			item := onlyItem(t, incoming)
			if incoming["reason"] != "messages" || item["delivery"] != "queued" || item["kind"] != "request" {
				t.Fatalf("incoming %v", incoming)
			}
			requestID := item["requestId"].(string)
			if state := w.attemptState(requestID); !reflect.DeepEqual(state, map[string]any{"wait_active": int64(1), "status": "queued", "wake_state": "not_attempted"}) {
				t.Fatalf("attempt %v", state)
			}
			detail := w.jsonCommand("x", "show", requestID, "--incoming", "--identity", recipient)
			w.jsonCommand("reply", requestID, "--receipt", field(detail, "exchange.reply.receipt").(string), "--message", "exact reply\n")
			sent := <-sending
			if sent.err != nil || sent.result.ExitCode != 0 || len(sent.result.Stderr) != 0 {
				t.Fatalf("talk %+v stderr %q (%v)", sent.result, sent.result.Stderr, sent.err)
			}
			requireSubset(t, w.documentOf(sent.result, nil), map[string]any{"status": "completed", "requestId": requestID,
				"response": "exact reply\n", "recipientIdentityId": recipient})
			requireSubset(t, w.jsonCommand("result", requestID), map[string]any{"status": "completed", "response": "exact reply\n"})
			w.jsonCommand("x", "ack", requestID, "--incoming", "--revision", "1", "--identity", recipient)
			// Re-arming after the exact revision does not return the request:
			// neither listen nor inspection acknowledged it.
			idle := w.jsonCommand("x", "listen", "--identity", recipient, "--timeout", "20ms", "--debounce", "1ms")
			if idle["reason"] != "timeout" || len(idle["items"].([]any)) != 0 {
				t.Fatalf("idle %v", idle)
			}
			w.requireNoObservers()
		})
	})
	// Ported: times out without a driver, gives runnable inspection commands
	// and accepts a late reply.
	t.Run("timeout and late reply", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.createdIdentity("Sender")
			recipient := w.createdIdentity("Receiver")["id"].(string)
			result := w.run("talk", "Receiver", "answer after timeout", "--identity", "Sender", "--timeout", "20ms", "--json")
			if result.ExitCode != 4 || len(result.Stderr) != 0 {
				t.Fatalf("talk %+v stderr %q", result, result.Stderr)
			}
			timed := w.documentOf(result, nil)
			requireSubset(t, timed, map[string]any{"status": "timeout", "target": "Receiver", "identity.name": "Receiver",
				"identity.canonicalName": "receiver", "error.code": "TIMEOUT"})
			if message, _ := field(timed, "error.message").(string); !strings.Contains(message, "has not responded within 0.02s") {
				t.Fatalf("message %q", message)
			}
			if _, pane := timed["pane"]; pane {
				t.Fatalf("pane in %v", timed)
			}
			requestID := timed["requestId"].(string)
			suggestion, _ := field(timed, "error.suggestion").(string)
			for _, part := range []string{
				w.binary + " result " + requestID + " --json",
				w.binary + " inbox --identity '" + recipient + "' --json",
				w.binary + " x show " + requestID + " --incoming --identity '" + recipient + "' --json",
			} {
				if !strings.Contains(suggestion, part) {
					t.Fatalf("suggestion %q lacks %q", suggestion, part)
				}
			}
			if strings.Contains(suggestion, w.binary+" resume") {
				t.Fatalf("suggestion %q offers resume", suggestion)
			}
			if item := onlyItem(t, w.jsonCommand("inbox", "--identity", recipient)); item["requestId"] != requestID || item["delivery"] != "queued" {
				t.Fatalf("inbox item %v", item)
			}
			if state := w.attemptState(requestID); !reflect.DeepEqual(state, map[string]any{"wait_active": int64(0), "status": "queued", "wake_state": "not_attempted"}) {
				t.Fatalf("attempt %v", state)
			}
			if rows := w.rows("SELECT COUNT(*) AS count FROM request_attempts"); rows[0]["count"] != int64(1) {
				t.Fatalf("attempts %v", rows)
			}
			detail := w.jsonCommand("x", "show", requestID, "--incoming", "--identity", recipient)
			w.jsonCommand("reply", requestID, "--receipt", field(detail, "exchange.reply.receipt").(string), "--message", "late reply")
			requireSubset(t, w.jsonCommand("result", requestID), map[string]any{"status": "completed", "requestId": requestID, "response": "late reply"})
			if items := w.jsonCommand("inbox", "--identity", recipient)["items"].([]any); len(items) != 0 {
				t.Fatalf("inbox %v", items)
			}
			w.requireNoObservers()
		})
	})
	// Ported: keeps detach immediate and rejects missing or retired identities
	// without another request.
	t.Run("detach and missing recipients", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.createdIdentity("Sender")
			recipient := w.createdIdentity("Receiver")["id"].(string)
			queued := w.jsonCommand("talk", "Receiver", "detached inbox request", "--identity", "Sender", "--detach")
			requireSubset(t, queued, map[string]any{"status": "queued", "recipientIdentityId": recipient,
				"notification": "not_attempted", "waitingFor": "recipient_inbox_pull"})
			if _, pane := queued["pane"]; pane {
				t.Fatalf("pane in %v", queued)
			}
			w.jsonCommand("rm", "Receiver", "--force")
			for _, target := range []string{"Receiver", "Missing"} {
				w.errorOf(w.run("talk", target, "no request", "--identity", "Sender", "--timeout", "20ms", "--json"), 3, "NAME_NOT_FOUND")
			}
			if rows := w.rows("SELECT wait_active FROM request_attempts"); !reflect.DeepEqual(rows, []map[string]any{{"wait_active": int64(0)}}) {
				t.Fatalf("attempts %v", rows)
			}
		})
	})
	// Ported: refuses --inbox for talk and room send, stores nothing, and
	// still queues for an identity without a pane (#4302).
	t.Run("no inbox flag", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.createdIdentity("Sender")
			w.createdIdentity("Receiver")
			for _, args := range [][]string{
				{"talk", "Receiver", "queue-only please", "--inbox", "--identity", "Sender", "--detach"},
				{"room", "send", "Design", "hello", "--inbox", "--identity", "Sender"},
			} {
				if message, _ := w.errorOf(w.run(append(args, "--json")...), 1, "USAGE_ERROR")["message"].(string); !strings.Contains(message, "unexpected argument '--inbox'") {
					t.Fatalf("%q: %q", args, message)
				}
			}
			if rows := w.rows("SELECT COUNT(*) AS count FROM request_attempts"); rows[0]["count"] != int64(0) {
				t.Fatalf("attempts %v", rows)
			}
			requireSubset(t, w.jsonCommand("talk", "Receiver", "plain talk queues", "--identity", "Sender", "--detach"),
				map[string]any{"status": "queued", "notification": "not_attempted", "waitingFor": "recipient_inbox_pull"})
		})
	})
	// Ported: explains queueing for an identity without a pane and gives
	// recipient pull and correlated inspection.
	t.Run("human queue explanation", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			w.createdIdentity("Sender")
			recipient := w.createdIdentity("Receiver")["id"].(string)
			result := w.run("talk", "Receiver", "pull this request", "--identity", "Sender", "--detach")
			match := regexpQueued.FindSubmatch(result.Stdout)
			if result.ExitCode != 0 || len(result.Stderr) != 0 || match == nil {
				t.Fatalf("talk %+v stdout %q stderr %q", result, result.Stdout, result.Stderr)
			}
			requestID := string(match[1])
			for _, part := range []string{
				"no live notification was attempted; waiting for the recipient's inbox pull",
				w.binary + " inbox --identity '" + recipient + "' --json",
				w.binary + " x show " + requestID + " --incoming --identity '" + recipient + "' --json",
				w.binary + " result " + requestID,
			} {
				if !strings.Contains(string(result.Stdout), part) {
					t.Fatalf("stdout %q lacks %q", result.Stdout, part)
				}
			}
			if item := onlyItem(t, w.jsonCommand("inbox", "--identity", recipient)); item["requestId"] != requestID || item["delivery"] != "queued" {
				t.Fatalf("inbox item %v", item)
			}
			requireSubset(t, w.jsonCommand("x", "show", requestID, "--incoming", "--identity", recipient),
				map[string]any{"exchange.requestId": requestID, "exchange.prompt.message": "pull this request"})
		})
	})
	// Ported: queues, listens, inspects, replies and preserves
	// participant-scoped attention.
	t.Run("participant attention", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			sender, receiver := w.createdIdentity("Sender"), w.createdIdentity("Receiver")
			queued := w.jsonCommand("talk", "receiver", "review the durable request", "--identity", "sender", "--detach")
			requireSubset(t, queued, map[string]any{"status": "queued", "target": "receiver", "notification": "not_attempted", "waitingFor": "recipient_inbox_pull"})
			if _, pane := queued["pane"]; pane {
				t.Fatalf("pane in %v", queued)
			}
			requestID := queued["requestId"].(string)
			listen := func(name, timeout string) map[string]any {
				return w.jsonCommand("x", "listen", "--identity", name, "--timeout", timeout, "--debounce", "1ms")
			}
			incoming := listen("receiver", "1s")
			item := onlyItem(t, incoming)
			requireSubset(t, incoming, map[string]any{"reason": "messages", "identityId": receiver["id"]})
			requireSubset(t, item, map[string]any{"requestId": requestID, "revision": 1.0, "kind": "request", "direction": "incoming",
				"delivery": "queued", "acknowledged": false, "settled": false,
				"inspectCommand":    w.binary + " x show " + requestID + " --incoming --identity receiver",
				"ackCommand":        w.binary + " x ack " + requestID + " --incoming --revision 1 --identity receiver",
				"sender.identityId": sender["id"], "sender.name": "Sender", "sender.canonicalName": "sender",
				"recipient.identityId": receiver["id"], "recipient.name": "Receiver", "recipient.canonicalName": "receiver"})
			if text := encode(incoming); strings.Contains(text, "receipt") || strings.Contains(text, "review the durable request") {
				t.Fatalf("listen leaked %s", text)
			}
			detail := w.jsonCommand("x", "show", requestID, "--incoming", "--identity", "receiver")
			requireSubset(t, detail, map[string]any{"exchange.requestId": requestID, "exchange.prompt.status": "retained",
				"exchange.prompt.message": "review the durable request"})
			receipt, _ := field(detail, "exchange.reply.receipt").(string)
			if !strings.HasPrefix(receipt, "v2_") {
				t.Fatalf("receipt %q", receipt)
			}
			w.jsonCommand("reply", requestID, "--receipt", receipt, "--message", "review complete")
			requireSubset(t, w.jsonCommand("result", requestID), map[string]any{"status": "completed", "requestId": requestID, "response": "review complete"})
			notice := listen("sender", "1s")
			requireSubset(t, notice, map[string]any{"reason": "messages", "identityId": sender["id"]})
			requireSubset(t, onlyItem(t, notice), map[string]any{"requestId": requestID, "revision": 2.0, "kind": "response", "direction": "incoming",
				"inspectCommand": w.binary + " x show " + requestID + " --identity sender",
				"ackCommand":     w.binary + " x ack " + requestID + " --revision 2 --identity sender"})
			if text := encode(notice); strings.Contains(text, "review complete") || strings.Contains(text, "receipt") {
				t.Fatalf("notice leaked %s", text)
			}
			w.jsonCommand("x", "ack", requestID, "--incoming", "--identity", "receiver", "--revision", "1")
			// The recipient's acknowledgement cannot consume the originator's
			// response attention.
			requireSubset(t, onlyItem(t, w.jsonCommand("x", "list", "--identity", "sender")),
				map[string]any{"requestId": requestID, "revision": 2.0, "acknowledged": false})
			idle := listen("receiver", "20ms")
			if idle["reason"] != "timeout" || len(idle["items"].([]any)) != 0 || idle["nextAfter"] != nil {
				t.Fatalf("idle %v", idle)
			}
			if _, present := idle["nextAfter"]; !present {
				t.Fatalf("idle without nextAfter %v", idle)
			}
			timed := w.run("talk", "receiver", "keep this queued after foreground timeout", "--identity", "sender", "--timeout", "20ms", "--json")
			if timed.ExitCode != 4 {
				t.Fatalf("talk %+v", timed)
			}
			doc := w.documentOf(timed, nil)
			requireSubset(t, doc, map[string]any{"status": "timeout", "error.code": "TIMEOUT"})
			if _, pane := doc["pane"]; pane {
				t.Fatalf("pane in %v", doc)
			}
			requireSubset(t, onlyItem(t, listen("receiver", "1s")), map[string]any{"requestId": doc["requestId"], "kind": "request", "delivery": "queued"})
			requireMissing(t, filepath.Join(w.root, "office", "service.json"))
		})
	})
}

// An announcement waits beside a request until its own printed command
// acknowledges it; the request leaves with its answer alone.
func TestInboxListsUnreadAnnouncementsProcess(t *testing.T) {
	forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		for _, name := range []string{"Sender", "Receiver"} {
			w.jsonCommand("identity", "create", name)
		}
		news := w.jsonCommand("talk", "Receiver", "backup until 02:00\nsecond line", "--no-reply", "--identity", "Sender")["requestId"]
		inbox := func() (requests, announcements []any) {
			doc := w.jsonCommand("inbox", "--identity", "Receiver")
			return doc["items"].([]any), doc["announcements"].([]any)
		}
		requests, announcements := inbox()
		if len(requests) != 0 || len(announcements) != 1 {
			t.Fatalf("requests %v, announcements %v", requests, announcements)
		}
		text := string(w.run("inbox", "--identity", "Receiver").Stdout)
		if strings.Contains(text, "Nothing is waiting") || !strings.Contains(text, "backup until 02:00") || strings.Contains(text, "second line") {
			t.Fatalf("text %q", text)
		}
		item := announcements[0].(map[string]any)
		requireSubset(t, item, map[string]any{"requestId": news, "from.canonicalName": "sender", "preview": "backup until 02:00\nsecond line"})
		run := func(command any) {
			t.Helper()
			args := strings.Fields(command.(string))
			if args[0] != w.binary {
				t.Fatalf("command %v", command)
			}
			if result := w.run(args[1:]...); result.ExitCode != 0 {
				t.Fatalf("%v: %+v", command, result)
			}
		}
		run(item["inspectCommand"])
		if _, left := inbox(); len(left) != 1 {
			t.Fatal("reading acknowledged the announcement")
		}
		w.jsonCommand("talk", "Receiver", "which port?", "--detach", "--identity", "Sender")
		w.jsonCommand("answer", "Sender", "4173", "--identity", "Receiver")
		if requests, announcements = inbox(); len(requests) != 0 || len(announcements) != 1 {
			t.Fatalf("after the answer: requests %v, announcements %v", requests, announcements)
		}
		run(item["ackCommand"])
		if _, left := inbox(); len(left) != 0 {
			t.Fatalf("after the acknowledgment: %v", left)
		}
	})
}
