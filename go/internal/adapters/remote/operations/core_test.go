package operations

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Native src/core_tests.rs. The two serving-lease rows are in lease_test.go.

// scriptCore is a shell-script tmt in its own directory.
func scriptCore(t *testing.T, script string) (*CoreClient, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "tmt"), []byte("#!/bin/sh\ncd '"+root+"'\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	client, err := CoreAt(filepath.Join(root, "tmt"))
	if err != nil {
		t.Fatal(err)
	}
	return client, root
}

func never() bool { return false }

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func TestStorageRootLookupObeysItsCallersDeadlineAndReapsTheProbe(t *testing.T) {
	client, root := scriptCore(t, "printf started > started; exec /bin/sleep 10")
	began := time.Now()
	_, err := client.StorageRoot(never, began.Add(500*time.Millisecond))
	if errorCode(err) != "REMOTE_CORE_UNAVAILABLE" || time.Since(began) >= 3*time.Second || readFile(t, filepath.Join(root, "started")) != "started" {
		t.Fatalf("storage root: %v after %v", err, time.Since(began))
	}
}

func TestFixedPublicArgvInputAndCoreErrors(t *testing.T) {
	client, root := scriptCore(t, `printf '%s\n' "$@" > argv; cat > input; printf '{"ok":true}'`)
	if reply, err := client.Capabilities(never); err != nil || string(reply) != `{"ok":true}` {
		t.Fatalf("capabilities = %s, %v", reply, err)
	}
	if argv, input := readFile(t, filepath.Join(root, "argv")), readFile(t, filepath.Join(root, "input")); argv != "api\n" ||
		input != `{"version":1,"operation":"capabilities","input":{}}` {
		t.Fatalf("argv %q input %q", argv, input)
	}
	storage, storageDir := scriptCore(t, `printf '%s\n' "$@" > argv; cat > input; printf '{"dataRoot":"/tmp/tmt-root"}'`)
	if dataRoot, err := storage.StorageRoot(never, time.Now().Add(CoreCall)); err != nil || dataRoot != "/tmp/tmt-root" ||
		readFile(t, filepath.Join(storageDir, "input")) != `{"version":1,"operation":"storage.root","input":{}}` {
		t.Fatalf("storage root = %q, %v", dataRoot, err)
	}
	for _, reply := range []string{"{}", `{"dataRoot":"relative"}`, `{"dataRoot":""}`} {
		bad, _ := scriptCore(t, "printf '"+reply+"'")
		if _, err := bad.StorageRoot(never, time.Now().Add(CoreCall)); errorCode(err) != "REMOTE_CORE_UNAVAILABLE" {
			t.Fatalf("%s: %v", reply, err)
		}
	}
	if _, err := client.Agents(never); err != nil {
		t.Fatal(err)
	}
	if argv, input := readFile(t, filepath.Join(root, "argv")), readFile(t, filepath.Join(root, "input")); argv != "list\n--json\n" || input != "" {
		t.Fatalf("list argv %q input %q", argv, input)
	}
	failing, _ := scriptCore(t, `printf '{"error":{"code":"CORE_CODE","message":"kept"}}'; exit 1`)
	var coded *remoteprotocol.Error
	if _, err := failing.Capabilities(never); !errors.As(err, &coded) || coded.Code != "CORE_CODE" || coded.Message != "kept" {
		t.Fatalf("Core error = %v", err)
	}
	for _, script := range []string{"printf nope", "printf '{}'; exit 2"} {
		bad, _ := scriptCore(t, script)
		if _, err := bad.Capabilities(never); errorCode(err) != "REMOTE_CORE_UNAVAILABLE" {
			t.Fatalf("%s: %v", script, err)
		}
	}
	if _, err := CoreAt("relative"); err == nil {
		t.Fatal("relative executable accepted")
	}
	absent, _ := CoreAt(filepath.Join(root, "absent"))
	if _, err := absent.Capabilities(never); err == nil {
		t.Fatal("absent executable answered")
	}
}

func alive(pid int) bool {
	output, failure := invoke.Run(invoke.Request{Program: "/bin/kill", Args: []string{"-0", strconv.Itoa(pid)},
		Deadline: time.Now().Add(5 * time.Second), MaxStreamBytes: 4096}, never)
	return failure == nil && output.Status.Success()
}

func TestOutputDeadlineInterruptionAndReaping(t *testing.T) {
	if !alive(os.Getpid()) {
		t.Fatal("the liveness probe cannot see a live process")
	}
	for _, script := range []string{"yes | head -c 4096", "yes >&2 | head -c 4096 >&2"} {
		client, _ := scriptCore(t, script)
		if _, err := client.call([]string{"api"}, nil, never, time.Now().Add(2*time.Second), 64); err == nil {
			t.Fatalf("%s: over-bound output accepted", script)
		}
	}
	client, _ := scriptCore(t, "exec 1>&- 2>&-; sleep 30")
	started := time.Now()
	_, err := client.call([]string{"api"}, nil, never, time.Now().Add(100*time.Millisecond), 64)
	if err == nil || !strings.Contains(err.Error(), "timed out") || time.Since(started) >= 3*time.Second {
		t.Fatalf("expected timeout, got %v after %v", err, time.Since(started))
	}
	// The rename makes the number visible only when it is complete.
	client, root := scriptCore(t, "echo $$ > pid; sleep 30 & echo $! > child.new; mv child.new child; wait")
	childRuns := func() bool { return exists(filepath.Join(root, "child")) }
	if _, err := client.Capabilities(childRuns); err == nil {
		t.Fatal("an interrupted call answered")
	}
	for _, name := range []string{"pid", "child"} {
		pid, err := strconv.Atoi(strings.TrimSpace(readFile(t, filepath.Join(root, name))))
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for alive(pid) {
			if time.Now().After(deadline) {
				t.Fatalf("owned %s leaked", name)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestInvocationErrorsKeepPublicMappingsAndCleanupUncertainty(t *testing.T) {
	for _, phase := range []invoke.Phase{invoke.PhaseOpenPipes, invoke.PhaseWait} {
		if err := invocationError(&invoke.Error{Kind: invoke.FailureIO, Phase: phase, Cleanup: invoke.CleanupConfirmed}); *err !=
			*remoteprotocol.NewError("REMOTE_IO", "Remote I/O failed; the door is closed.") {
			t.Fatalf("%v: %v", phase, err)
		}
	}
	for _, row := range []struct {
		failure invoke.Error
		want    *remoteprotocol.Error
	}{
		{invoke.Error{Kind: invoke.FailureDeadline, Cleanup: invoke.CleanupUnconfirmed},
			remoteprotocol.NewError("REMOTE_CORE_UNCERTAIN", "Core cleanup could not be confirmed; outcome is unknown.")},
		{invoke.Error{Kind: invoke.FailureInterrupted, Cleanup: invoke.CleanupNotStarted}, coreFailure("Core observation interrupted.")},
		{invoke.Error{Kind: invoke.FailureIO, Phase: invoke.PhaseCommunicate, Cleanup: invoke.CleanupConfirmed},
			coreFailure("Core output could not be read within its bound.")},
	} {
		if got := invocationError(&row.failure); *got != *row.want {
			t.Fatalf("%+v: %v", row.failure, got)
		}
	}
}

const checkID = "11111111-1111-4111-8111-111111111111"

func TestCheckPinsPermittedUUIDAndPreservesCapture(t *testing.T) {
	for _, row := range []struct {
		name  string
		lines *uint64
	}{{"Current", nil}, {"Renamed", new(uint64(10))}, {"--json", new(uint64(0))}} {
		count := uint64(20)
		if row.lines != nil {
			count = *row.lines
		}
		capture := `{"target":"` + checkID + `","pane":"%9","lines":` + strconv.FormatUint(count, 10) +
			`,"output":"actual capture\n","identity":{"name":"` + row.name + `","canonicalName":"` + strings.ToLower(row.name) + `"}}`
		client, root := scriptCore(t, `printf '%s\n' "$@" > argv; cat > input; case "$1" in check) printf '%s' '`+capture+`';; *) exit 9;; esac`)
		if reply, err := client.Check(checkID, row.lines, never); err != nil || string(reply) != capture {
			t.Fatalf("%s: %s, %v", row.name, reply, err)
		}
		lines := ""
		if row.lines != nil {
			lines = "--lines\n" + strconv.FormatUint(*row.lines, 10) + "\n"
		}
		if argv := readFile(t, filepath.Join(root, "argv")); argv != "check\n--capture-only\n--json\n"+lines+"--\n"+checkID+"\n" ||
			readFile(t, filepath.Join(root, "input")) != "" {
			t.Fatalf("%s: argv %q", row.name, argv)
		}
	}
}

func assertAtomicCheckRefusal(t *testing.T, coreCode string, exit int, remoteCode string) {
	t.Helper()
	answer := `{"error":{"code":"` + coreCode + `","message":"Capture refused."}}`
	client, root := scriptCore(t, `printf '%s\n' "$*" >> calls; cat > input; if [ "$*" != 'check --capture-only --json -- `+checkID+
		`' ]; then touch captured; fi; printf '%s' '`+answer+`'; exit `+strconv.Itoa(exit))
	if _, err := client.Check(checkID, nil, never); errorCode(err) != remoteCode {
		t.Fatalf("%s: %v", coreCode, err)
	}
	if calls := readFile(t, filepath.Join(root, "calls")); calls != "check --capture-only --json -- "+checkID+"\n" || exists(filepath.Join(root, "captured")) {
		t.Fatalf("%s: calls %q", coreCode, calls)
	}
}

func TestCheckUnknownUUIDReturnsNotFoundWithoutNameLookupOrCapture(t *testing.T) {
	assertAtomicCheckRefusal(t, "NAME_NOT_FOUND", 3, "REMOTE_AGENT_NOT_FOUND")
}

// Core's UUID-only retired-identity refusal is NAME_NOT_FOUND too; Core's
// external-host test owns that fence.
func TestCheckRetiredUUIDReturnsNotFoundWithoutNameLookupOrCapture(t *testing.T) {
	assertAtomicCheckRefusal(t, "NAME_NOT_FOUND", 3, "REMOTE_AGENT_NOT_FOUND")
}

func TestCheckMapsChangedIdentityAndPreservesOtherCoreErrors(t *testing.T) {
	assertAtomicCheckRefusal(t, "IDENTITY_CHANGED", 5, "REMOTE_AGENT_STALE")
	assertAtomicCheckRefusal(t, "RECONCILIATION_FAILED", 1, "RECONCILIATION_FAILED")
	client, _ := scriptCore(t, "printf 'not-json'")
	if _, err := client.Check(checkID, nil, never); errorCode(err) != "REMOTE_CORE_UNAVAILABLE" {
		t.Fatalf("not-json: %v", err)
	}
}

func TestCheckRejectsNonUUIDSelectorsWithoutInvokingCore(t *testing.T) {
	for _, selector := range []string{"Current", "--json", "11111111-1111-4111-8111-11111111111G", "%9"} {
		client, root := scriptCore(t, "touch captured; printf '{}'")
		if _, err := client.Check(selector, nil, never); errorCode(err) != "REMOTE_CORE_UNAVAILABLE" || exists(filepath.Join(root, "captured")) {
			t.Fatalf("%s: %v", selector, err)
		}
	}
}

func TestCheckObeysOneDeadlineAndCancellationWithoutAnotherCall(t *testing.T) {
	client, root := scriptCore(t, `printf '%s\n' "$*" >> calls; touch started; exec /bin/sleep 10`)
	began := time.Now()
	if _, err := client.checkUntil(checkID, nil, never, began.Add(700*time.Millisecond)); err == nil || time.Since(began) >= 3*time.Second ||
		!exists(filepath.Join(root, "started")) {
		t.Fatalf("deadline: %v after %v", err, time.Since(began))
	}
	once := "check --capture-only --json -- " + checkID + "\n"
	if calls := readFile(t, filepath.Join(root, "calls")); calls != once {
		t.Fatalf("calls %q", calls)
	}
	os.Remove(filepath.Join(root, "started"))
	if _, err := client.Check(checkID, nil, func() bool { return true }); err == nil || exists(filepath.Join(root, "started")) ||
		readFile(t, filepath.Join(root, "calls")) != once {
		t.Fatalf("a stopped check ran: %v", err)
	}
}

func TestEnsureClockAsksCore(t *testing.T) {
	client, root := scriptCore(t, `printf '%s\n' "$@" > argv; cat > input; printf '{"schemaVersion":1}'`)
	client.EnsureClock(func() bool { return false })
	argv, _ := os.ReadFile(filepath.Join(root, "argv"))
	input, _ := os.ReadFile(filepath.Join(root, "input"))
	if string(argv) != "api\n" || !strings.Contains(string(input), `"operation":"service.ensure"`) {
		t.Fatalf("argv %q, input %q", argv, input)
	}
}
