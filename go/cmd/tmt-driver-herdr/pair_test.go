package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }

type fixtureState struct {
	Version   string
	Tokens    map[string]string
	Name      *string
	Input     []string
	EnterGone bool
}

type fixtureReceipt struct {
	Status                 int
	Out, Err, Calls, Focus string
	State                  fixtureState
}

func assertResult(t *testing.T, receipt fixtureReceipt, status int, out string) {
	t.Helper()
	if receipt.Status != status || receipt.Err != "" || receipt.Out != out {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want exit=%d stdout=%q", receipt.Status, receipt.Out, receipt.Err, status, out)
	}
}

func TestHerdrCompanionMatchesNative(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "tmt-herdr-pair-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	binary := filepath.Join(root, "go-herdr")
	build := clitest.FixtureBuild(t.Context(), "-p=1", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build Go driver: %v\n%s", err, out)
	}
	oracle := os.Getenv("TMT_GO_HERDR_ORACLE")
	if oracle == "" && os.Getenv("TMT_GO_PARITY_NATIVE") != "" {
		t.Fatal("the paired suite must supply TMT_GO_HERDR_ORACLE")
	}
	world := filepath.Join(root, "world")
	tools := filepath.Join(world, "tools")
	if err := os.MkdirAll(tools, 0700); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(root, "fake-herdr")
	build = clitest.FixtureBuild(t.Context(), "-p=1", "-o", fake, "./testdata/fake-herdr")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build Herdr fixture: %v\n%s", err, out)
	}
	for _, name := range []string{"herdr", "ps"} {
		if err := os.Symlink(fake, filepath.Join(tools, name)); err != nil {
			t.Fatal(err)
		}
	}

	socket := filepath.Join(world, "socket")
	const published = `{"name":"Worker","canonicalName":"worker","identityId":"identity","bindingId":"binding","serverId":"server","panePid":20}`
	const body = `"paneId":"term_worker"`
	request := func(t *testing.T, fields string) string {
		t.Helper()
		return fmt.Sprintf(`{"deadlineMs":3000,"socket":%q,%s}`, socket, fields)
	}
	type row struct {
		name, op, fields, want string
		state                  func(*fixtureState)
		check                  func(*testing.T, fixtureReceipt)
		focus                  string
	}
	rows := []row{
		{name: "server", op: "server", fields: " ", want: fmt.Sprintf(`{"ok":{"server":{"socket":%q,"pid":10,"startTime":"Wed Dec 9 12:00:00 2026"}}}`, socket)},
		{name: "caller", op: "caller", fields: fmt.Sprintf(`"env":{"HERDR_SOCKET_PATH":%q,"HERDR_PANE_ID":"w1:p2E"}`, socket),
			want: fmt.Sprintf(`{"ok":{"pane":{"id":"term_worker","socket":%q,"shellPid":20}}}`, socket)},
		{name: "old server", op: "server", fields: " ", state: func(s *fixtureState) { s.Version = "0.9.1-rc.1" },
			want: `{"error":{"code":"unavailable","message":"Herdr 0.9.1 or later is needed (found 0.9.1-rc.1)"}}`},
		{name: "resolve", op: "resolve-target", fields: `"target":"w1:p2E"`, want: `{"ok":{"paneId":"term_worker"}}`},
		{name: "missing target", op: "resolve-target", fields: `"target":"w9:p9"`, want: `{"ok":{"paneId":null}}`},
		{name: "snapshot", op: "snapshot", fields: `"panes":["term_worker"]`,
			want: `{"ok":{"panes":[{"id":"term_worker","target":"w1:p2E","cwd":"/fixture","command":"sh","panePid":20,"suggestedName":null,"agentName":"old","marker":` + published + `}]}}`},
		{name: "empty snapshot", op: "snapshot", fields: `"panes":[]`, want: `{"ok":{"panes":[]}}`},
		{name: "publish", op: "publish", fields: body + `,"panePid":20,"marker":` + published, want: `{"ok":{}}`,
			state: func(s *fixtureState) { s.Tokens["tmt_name_2"] = "stale" },
			check: func(t *testing.T, r fixtureReceipt) {
				if _, ok := r.State.Tokens["tmt_name_2"]; ok || r.State.Tokens["tmt_name"] != "Worker" {
					t.Fatalf("published tokens = %v", r.State.Tokens)
				}
			}},
		{name: "stale shell", op: "publish", fields: body + `,"panePid":21,"marker":` + published,
			want: `{"error":{"code":"not_found","message":"the pane no longer runs that shell"}}`,
			check: func(t *testing.T, r fixtureReceipt) {
				if strings.Contains(r.Calls, "report-metadata") {
					t.Fatal("stale publication wrote metadata")
				}
			}},
		{name: "clear", op: "clear", fields: body + `,"bindingId":"binding"`, want: `{"ok":{"cleared":true}}`,
			check: func(t *testing.T, r fixtureReceipt) {
				if !reflect.DeepEqual(r.State.Tokens, map[string]string{"other": "untouched"}) {
					t.Fatalf("cleared tokens = %v", r.State.Tokens)
				}
			}},
		{name: "foreign clear", op: "clear", fields: body + `,"bindingId":"foreign"`, want: `{"ok":{"cleared":false}}`,
			check: func(t *testing.T, r fixtureReceipt) {
				if strings.Contains(r.Calls, "report-metadata") {
					t.Fatal("foreign clear wrote metadata")
				}
			}},
		{name: "capture", op: "capture", fields: body + `,"lines":2`, want: `{"ok":{"text":"one\ntwo\n"}}`},
		{name: "input", op: "input", fields: body + `,"text":"--literal <&","enter":true`, want: `{"ok":{}}`,
			check: func(t *testing.T, r fixtureReceipt) {
				if !slices.Equal(r.State.Input, []string{"--literal <&", "Enter"}) {
					t.Fatalf("input = %v", r.State.Input)
				}
			}},
		{name: "no early enter", op: "input", fields: body + `,"text":"line\nline","enter":true`,
			want: `{"error":{"code":"bad_request","message":"Herdr input takes one line of text"}}`,
			check: func(t *testing.T, r fixtureReceipt) {
				if r.Calls != "" {
					t.Fatalf("input refusal called Herdr: %s", r.Calls)
				}
			}},
		{name: "uncertain enter", op: "input", fields: body + `,"text":"typed","enter":true`, state: func(s *fixtureState) { s.EnterGone = true },
			want: `{"error":{"code":"failed","message":"Herdr: pane closed (pane_not_found)"}}`},
		{name: "prompt", op: "prompt", fields: body + `,"text":"first\nsecond"`, want: `{"ok":{}}`,
			check: func(t *testing.T, r fixtureReceipt) {
				if !slices.Equal(r.State.Input, []string{"first\nsecond"}) {
					t.Fatalf("prompt = %v", r.State.Input)
				}
			}},
		{name: "prompt refusal", op: "prompt", fields: body + `,"text":"blocked"`, want: `{"error":{"code":"blocked","message":"Herdr: waiting (agent_blocked)"}}`},
		{name: "focus", op: "focus", fields: body, focus: `{"id":"tmt-driver-herdr","result":{}}`, want: `{"ok":{"previous":"term_worker"}}`},
		{name: "missing focus socket", op: "focus", fields: body,
			want: `{"error":{"code":"unavailable","message":"Herdr: could not reach the Herdr socket: entity not found (server_not_running)"}}`},
		{name: "unsupported focus", op: "focus", fields: body, focus: `{"id":"tmt-driver-herdr","error":{"code":"unknown_method","message":"unsupported"}}`,
			want: `{"error":{"code":"unsupported","message":"this Herdr server cannot focus a pane by name"}}`},
		{name: "rename", op: "name-agent", fields: body + `,"panePid":20,"bindingId":"binding","name":"chosen"`, want: `{"ok":{}}`,
			check: func(t *testing.T, r fixtureReceipt) {
				if r.State.Name == nil || *r.State.Name != "chosen" {
					t.Fatalf("agent name = %v", r.State.Name)
				}
			}},
		{name: "foreign rename", op: "name-agent", fields: body + `,"panePid":20,"bindingId":"foreign","name":"chosen"`,
			want: `{"error":{"code":"not_found","message":"the pane no longer holds that binding"}}`},
		{name: "clear name", op: "name-agent", fields: body + `,"panePid":20,"bindingId":"binding","name":null,"expected":"old"`, want: `{"ok":{}}`,
			check: func(t *testing.T, r fixtureReceipt) {
				if r.State.Name != nil {
					t.Fatal("old name remained")
				}
			}},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			state := fixtureState{Version: "0.9.1", Name: new("old"), Tokens: map[string]string{
				"tmt_identity": "identity", "tmt_binding": "binding", "tmt_server": "server", "tmt_pid": "20", "tmt_name": "Worker", "tmt_cname": "worker", "other": "untouched",
			}}
			if tc.state != nil {
				tc.state(&state)
			}
			input := request(t, tc.fields)
			if tc.fields == " " {
				input = fmt.Sprintf(`{"deadlineMs":3000,"socket":%q}`, socket)
			}
			actual := runCompanion(t, binary, world, tools, tc.op, input, tc.focus, state)
			if oracle != "" {
				native := runCompanion(t, oracle, world, tools, tc.op, input, tc.focus, state)
				if !reflect.DeepEqual(actual, native) {
					t.Fatalf("Go receipt: %+v\nRust receipt: %+v", actual, native)
				}
			}
			assertResult(t, actual, 0, tc.want)
			if tc.check != nil {
				tc.check(t, actual)
			}
		})
	}
	t.Run("existing_marker_round_trip", func(t *testing.T) {
		publisher := binary
		if oracle != "" {
			publisher = oracle
		}
		// The 81st rune must live in the continuation key. The reader
		// uses the actual state the publisher left on disk.
		firstPart := strings.Repeat("界", 80)
		name := firstPart + "A"
		marker := fmt.Sprintf(`{"name":%q,"canonicalName":"worker","identityId":"identity","bindingId":"binding","serverId":"server","panePid":20}`, name)
		state := fixtureState{Version: "0.9.1", Name: new("old"), Tokens: map[string]string{"other": "untouched"}}
		published := runCompanion(t, publisher, world, tools, "publish", request(t, body+`,"panePid":20,"marker":`+marker), "", state)
		assertResult(t, published, 0, `{"ok":{}}`)
		if published.State.Tokens["tmt_name"] != firstPart || published.State.Tokens["tmt_name_2"] != "A" ||
			published.State.Tokens["other"] != "untouched" {
			t.Fatalf("unexpected on-disk marker keys: %v", published.State.Tokens)
		}

		statePath := filepath.Join(world, "herdr.json")
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"__tmt-driver", "1", "snapshot"}
		input := request(t, `"panes":["term_worker"]`)
		got := runDriverCommand(t, binary, world, tools, input, args)
		want := `{"ok":{"panes":[{"id":"term_worker","target":"w1:p2E","cwd":"/fixture","command":"sh","panePid":20,"suggestedName":null,"agentName":"old","marker":` + marker + `}]}}`
		assertResult(t, fixtureReceipt{Status: got.Status, Out: got.Out, Err: got.Err}, 0, want)
		if oracle != "" {
			native := runDriverCommand(t, oracle, world, tools, input, args)
			if got != native {
				t.Fatalf("Go result %+v, native %+v", got, native)
			}
			t.Log("Rust-published multi-part marker read unchanged by both companions")
		}
		after, err := os.ReadFile(statePath)
		if err != nil || !bytes.Equal(after, before) {
			t.Fatalf("snapshot changed marker state: %v", err)
		}
	})

	for _, row := range []struct {
		name   string
		args   []string
		status int
	}{
		{"capabilities", []string{"__tmt-driver", "1", "capabilities"}, 0},
		{"unknown operation", []string{"__tmt-driver", "1", "no-such-operation"}, 0},
		{"signed protocol", []string{"__tmt-driver", "+1", "capabilities"}, 0},
		{"wrong protocol", []string{"__tmt-driver", "2", "capabilities"}, 2},
		{"wrong argv", []string{"--help"}, 2},
	} {
		t.Run(row.name, func(t *testing.T) {
			got := runDriverCommand(t, binary, world, tools, "", row.args)
			if got.Status != row.status || got.Err != "" || !json.Valid([]byte(got.Out)) {
				t.Fatalf("unexpected command result: %+v", got)
			}
			if oracle != "" {
				want := runDriverCommand(t, oracle, world, tools, "", row.args)
				if got != want {
					t.Fatalf("Go result %+v, native %+v", got, want)
				}
			}
		})
	}
}

func runCompanion(t *testing.T, binary, world, tools, op, input, focus string, state fixtureState) fixtureReceipt {
	t.Helper()
	statePath, callsPath := filepath.Join(world, "herdr.json"), filepath.Join(world, "calls.jsonl")
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(callsPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var listener *net.UnixListener
	socketProof := make(chan string, 1)
	if focus != "" {
		listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(world, "socket"), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		if err := listener.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		go func() {
			conn, err := listener.AcceptUnix()
			if err != nil {
				socketProof <- err.Error()
				return
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
				socketProof <- err.Error()
				return
			}
			line, err := bufio.NewReader(conn).ReadString('\n')
			if err == nil {
				_, err = fmt.Fprintln(conn, focus)
			}
			if err != nil {
				socketProof <- err.Error()
				return
			}
			socketProof <- line
		}()
	}
	r := runDriverCommand(t, binary, world, tools, input, []string{"__tmt-driver", "1", op})
	receipt := fixtureReceipt{Status: r.Status, Out: r.Out, Err: r.Err}
	if focus != "" {
		receipt.Focus = <-socketProof
		if receipt.Focus != "{\"id\":\"tmt-driver-herdr\",\"method\":\"pane.focus\",\"params\":{\"pane_id\":\"w1:p2E\"}}\n" {
			t.Fatalf("focus socket request = %q", receipt.Focus)
		}
	}
	calls, err := os.ReadFile(callsPath)
	if err != nil {
		t.Fatal(err)
	}
	receipt.Calls = string(calls)
	raw, err = os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &receipt.State); err != nil {
		t.Fatal(err)
	}
	// Fail if the fixture call fell through to the operating system tools.
	if receipt.Status != 0 || !json.Valid([]byte(receipt.Out)) {
		t.Fatalf("driver returned %+v", receipt)
	}
	return receipt
}

type commandResult struct {
	Status   int
	Out, Err string
}

func runDriverCommand(t *testing.T, binary, world, tools, input string, args []string) commandResult {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, args...)
	cmd.Env = []string{"HOME=" + world, "TMT_HOME=" + filepath.Join(world, "state"), "PATH=" + tools,
		"TMT_DRIVER_CALL=1", "HERDR_SOCKET_PATH=" + filepath.Join(world, "socket")}
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	status := 0
	if err := clitest.Run(cmd); err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		status = exit.ExitCode()
	}
	return commandResult{Status: status, Out: stdout.String(), Err: stderr.String()}
}
