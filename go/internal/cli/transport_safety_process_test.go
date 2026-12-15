package cli

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// protectedMessage is Unicode transport data with shell, tmux-key and
// option-like words.
const protectedMessage = "! protected bang\n" +
	"Enter C-c --leading-dash \"double\" 'single' $dollar `backtick` 日本語\n" +
	"second line with ! and --another-dash"

// transportSteps is the trace reduced to transport commands, with
// send-keys split into literal input and the submit Enter.
func transportSteps(trace []string) []string {
	var steps []string
	for _, line := range trace {
		command, argv, _ := strings.Cut(line, "\t")
		switch command {
		case "set-buffer", "paste-buffer", "fault-before", "fault-after":
			steps = append(steps, command)
		case "send-keys":
			if strings.HasSuffix(argv, " Enter") && !strings.Contains(argv, " -l ") {
				steps = append(steps, "submit")
			} else {
				steps = append(steps, "literal-input")
			}
		}
	}
	return steps
}

var transportBuffer = regexp.MustCompile(`-b (tmt-\S+)`)

// requireTransportBufferGone checks that the buffer the trace loaded is
// gone and that the user's sentinel buffer kept its text.
func requireTransportBufferGone(t *testing.T, server *tmuxtest.Server, trace []string, sentinel, text string) {
	t.Helper()
	var name string
	for _, line := range trace {
		if match := transportBuffer.FindStringSubmatch(line); strings.HasPrefix(line, "set-buffer\t") && match != nil {
			name = match[1]
		}
	}
	buffers := strings.Fields(server.Run("list-buffers", "-F", "#{buffer_name}"))
	if name == "" || slices.Contains(buffers, name) {
		t.Fatalf("transport buffer %q left in %v (trace %q)", name, buffers, trace)
	}
	if got := strings.TrimRight(server.Run("show-buffer", "-b", sentinel), "\n"); got != text {
		t.Fatalf("sentinel buffer %q", got)
	}
}

func waitInput(t *testing.T, agent *mockAgent, line string) {
	t.Helper()
	waitForPrivateFake(t, t.Context(), func() (bool, error) { return agent.inputLines(line) > 0, nil })
}

// Ported: TMT-24 safe transport (transport-safety.e2e).
func TestTransportSafetyProcess(t *testing.T) {
	t.Parallel()
	expected := strings.ReplaceAll(protectedMessage, "!", "！")

	// Ported: preserves protected multiline payloads across normal and
	// literal fallback sends.
	t.Run("normal and literal fallback", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.catCaller()
			normal, fallback := w.mockAgent(base, server, nil), w.mockAgent(base, server, nil)
			base.jsonCommand("add", normal.pane, "Normal")
			base.jsonCommand("add", fallback.pane, "Fallback")
			sent := base.jsonCommand("talk", "Normal", protectedMessage, "--no-preamble", "--timeout", "8")
			id, _ := sent["requestId"].(string)
			normal.waitEvent("submitted", id)
			if sent["status"] != "completed" || normal.file(id+".message") != expected {
				t.Fatalf("normal %v delivered %q", sent, normal.file(id+".message"))
			}
			server.Run("set-buffer", "-b", "tmt-e2e-transport-sentinel", "--", "keep-this-buffer")
			traced, trace := traceTmux(t, base)
			traced.env["TMT_TEST_TRANSPORT_FAULT"] = "set-buffer"
			sent = traced.jsonCommand("talk", "Fallback", protectedMessage, "--no-preamble", "--timeout", "8")
			id, _ = sent["requestId"].(string)
			fallback.waitEvent("submitted", id)
			if sent["status"] != "completed" || fallback.file(id+".message") != expected {
				t.Fatalf("fallback %v delivered %q", sent, fallback.file(id+".message"))
			}
			if steps := transportSteps(trace.invocations()); !slices.Equal(steps, []string{"set-buffer", "fault-before", "literal-input", "submit"}) {
				t.Fatalf("fallback steps %q", steps)
			}
			requireTransportBufferGone(t, server, trace.invocations(), "tmt-e2e-transport-sentinel", "keep-this-buffer")
		})
	})

	// Ported: reports uncertain paste and submit without replay in explicit
	// detach mode.
	t.Run("uncertain paste and submit", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.catCaller()
			silent := map[string]string{"MOCK_MODE": "silent"}
			for _, step := range []struct {
				name, fault, line string
				args              []string
				stage             string
				steps             []string
			}{
				{"LiteralFault", "set-buffer", "Enter", []string{"Enter"}, "",
					[]string{"set-buffer", "fault-before", "literal-input", "submit"}},
				{"PasteFault", "paste", "C-c", []string{"C-c"}, "paste",
					[]string{"set-buffer", "paste-buffer", "fault-after"}},
				{"SubmitFault", "submit", "--leading-dash", []string{"--", "--leading-dash"}, "submit",
					[]string{"set-buffer", "paste-buffer", "submit", "fault-after"}},
			} {
				peer := w.mockAgent(base, server, silent)
				base.jsonCommand("add", peer.pane, step.name)
				sentinel := "tmt-e2e-" + strings.ToLower(step.name) + "-sentinel"
				server.Run("set-buffer", "-b", sentinel, "--", "keep-"+step.fault)
				traced, trace := traceTmux(t, base)
				traced.env["TMT_TEST_TRANSPORT_FAULT"] = step.fault
				result := traced.run(append([]string{"--json", "talk", step.name, "--no-preamble", "--detach"}, step.args...)...)
				doc := w.documentOf(result, nil)
				if step.stage == "" {
					if result.ExitCode != 0 || doc["status"] != "sent" {
						t.Fatalf("%s: exit %d %v", step.name, result.ExitCode, doc)
					}
				} else if result.ExitCode != 1 || field(doc, "error.code") != "DELIVERY_UNCERTAIN" || field(doc, "error.stage") != step.stage {
					t.Fatalf("%s: exit %d %v", step.name, result.ExitCode, doc)
				}
				waitInput(t, peer, step.line)
				if steps := transportSteps(trace.invocations()); !slices.Equal(steps, step.steps) {
					t.Fatalf("%s steps %q", step.name, steps)
				}
				requireTransportBufferGone(t, server, trace.invocations(), sentinel, "keep-"+step.fault)
				if n := peer.inputLines(step.line); n != 1 {
					t.Fatalf("%s: %q delivered %d times", step.name, step.line, n)
				}
			}
		})
	})

	// Ported: preserves the single-receipt reply frame across protected
	// transport.
	t.Run("single-receipt frame", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, _ := w.agentWorld(map[string]string{"MOCK_MODE": "silent"})
			sent := caller.jsonCommand("talk", self.pane, protectedMessage, "--no-preamble", "--detach")
			if sent["status"] != "sent" {
				t.Fatalf("talk %v", sent)
			}
			waitInput(t, self, "</tmt-reply>")
			lines := strings.Split(self.file("input"), "\n")
			begin, end := slices.Index(lines, `<tmt-reply from="unknown">`), slices.Index(lines, "</tmt-reply>")
			if !slices.Contains(lines, "！ protected bang") || begin < 0 || end != begin+2 {
				t.Fatalf("input %q", lines)
			}
			command := regexp.MustCompile(`^` + regexp.QuoteMeta(w.binary) + ` reply req_[0-9a-f-]+ --receipt ([A-Za-z0-9_-]+) --message <text>$`).FindStringSubmatch(lines[begin+1])
			if command == nil {
				t.Fatalf("frame command %q", lines[begin+1])
			}
			n := 0
			for _, line := range lines {
				if strings.Contains(line, command[1]) {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("receipt appears %d times", n)
			}
		})
	})

	// Ported: clears wait request state after an uncertain submit.
	t.Run("wait state after uncertain submit", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.catCaller()
			peer := w.mockAgent(base, server, nil)
			base.jsonCommand("add", peer.pane, "WaitSubmitFault")
			traced, _ := traceTmux(t, base)
			traced.env["TMT_TEST_TRANSPORT_FAULT"] = "submit"
			result := traced.run("--json", "talk", "WaitSubmitFault", "state cleanup", "--no-preamble", "--timeout", "8")
			doc := w.documentOf(result, nil)
			if result.ExitCode != 1 || field(doc, "error.code") != "DELIVERY_UNCERTAIN" || field(doc, "error.stage") != "submit" {
				t.Fatalf("exit %d %v", result.ExitCode, doc)
			}
			attempts := w.rows("SELECT status, route_kind, wake_state, wait_active, recipient_identity_id FROM request_attempts")
			if len(attempts) != 1 {
				t.Fatalf("attempts %v", attempts)
			}
			requireSubset(t, attempts[0], map[string]any{"status": "queued", "route_kind": "inbox", "wake_state": "uncertain", "wait_active": int64(0)})
			if id, _ := attempts[0]["recipient_identity_id"].(string); id == "" {
				t.Fatalf("attempt %v", attempts[0])
			}
		})
	})
}
