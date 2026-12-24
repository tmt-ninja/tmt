//go:build darwin || linux

package sys

import (
	"encoding/binary"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func procargs(count int32, body string) []byte {
	raw := binary.NativeEndian.AppendUint32(nil, uint32(count))
	return append(raw, body...)
}

// Native tmt-sys procargs2_reads_exactly_argc_arguments_after_the_padded_exec_path
// and a_malformed_or_truncated_procargs2_buffer_is_unreadable (#7366).
func TestProcargs2ReadsExactlyArgcArgumentsAndRefusesMalformedBuffers(t *testing.T) {
	got, environment, ok := parseProcargs2(procargs(2, "/bin/sleep\x00\x00\x00\x00renamed\x0030\x00HOME=/x\x00"))
	if !ok || string(environment) != "HOME=/x\x00" || !slices.Equal(got, []string{"renamed", "30"}) {
		t.Fatalf("procargs2 = %q, %v", got, ok)
	}
	for _, raw := range [][]byte{
		nil,
		{1, 0},
		procargs(0, "/bin/sleep\x00\x00sleep\x00"),
		procargs(-1, "/bin/sleep\x00\x00sleep\x00"),
		procargs(5000, "/bin/sleep\x00\x00sleep\x00"),
		procargs(1, "/bin/sleep"),
		procargs(1, "/bin/sleep\x00\x00\x00\x00"),
		procargs(2, "/bin/sleep\x00\x00sleep\x00"),
		procargs(1, "/bin/sleep\x00\x00sleep"),
		procargs(1, "/bin/sleep\x00\x00\x00"),
	} {
		if got, _, ok := parseProcargs2(raw); ok {
			t.Fatalf("procargs2 %q = %q", raw, got)
		}
	}
}

// Native tmt-sys cmdline_splits_on_nul_and_refuses_empty_or_oversized_vectors.
func TestCmdlineSplitsOnNULAndRefusesEmptyOrOversizedVectors(t *testing.T) {
	for raw, want := range map[string][]string{
		"codex\x00exec\x00a b\x00": {"codex", "exec", "a b"},
		"retitled proc":            {"retitled proc"},
	} {
		if got, ok := parseCmdline([]byte(raw)); !ok || !slices.Equal(got, want) {
			t.Fatalf("cmdline %q = %q, %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"", "\x00", "\x00arg\x00", strings.Repeat("a", ArgsLimit+1)} {
		if got, ok := parseCmdline([]byte(raw)); ok {
			t.Fatalf("cmdline of %d bytes = %q", len(raw), got)
		}
	}
}

// Only the asked names leave the reader, here from this live process.
func TestProcessEnvironmentKeepsOnlyWhatIsAskedFor(t *testing.T) {
	keep := func(name string) bool { return name == "HOME" || name == "EMPTY" }
	got, status := ProcessEnvironment(os.Getpid(), keep)
	if status != ArgsRead || len(got) != 1 || got["HOME"] == "" {
		t.Fatalf("own environment %q, status %v", got, status)
	}
	got, status = parseEnvironment([]byte("SECRET=s\x00HOME=/a=b\x00\x00EMPTY=\x00HOME=/later\x00"), keep)
	if empty, set := got["EMPTY"]; status != ArgsRead || len(got) != 2 || got["HOME"] != "/a=b" || !set || empty != "" {
		t.Fatalf("environment %q, status %v", got, status)
	}
	if got, status := parseEnvironment(nil, keep); status != ArgsUnreadable {
		t.Fatalf("withheld environment = %q, %v", got, status)
	}
	if _, status := ProcessEnvironment(0, keep); status != ArgsGone {
		t.Fatalf("no process: %v", status)
	}
}

func psField(t *testing.T, field string, pid int) string {
	t.Helper()
	cmd := exec.Command("/bin/ps", "-ww", "-o", field, "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("ps %s %d: %v", field, pid, err)
	}
	return strings.TrimSpace(string(out))
}

// Native tmt-sys argv_matches_ps_on_a_live_chain_including_a_renamed_argv0: args=
// is the vector joined with spaces, and on macOS comm= is argv[0], here
// deliberately not the executable's path.
func TestProcessArgvMatchesPSOnALiveChainIncludingARenamedArgv0(t *testing.T) {
	child := exec.Command("/bin/sleep", "30")
	child.Args[0] = "renamed-zero"
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	renamed := child.Process.Pid
	deadline := time.Now().Add(10 * time.Second)
	for {
		if argv, status := ProcessArgv(renamed); status == ArgsRead && argv[0] == "renamed-zero" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child exec")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, pid := range []int{renamed, os.Getpid(), os.Getppid()} {
		argv, status := ProcessArgv(pid)
		if status != ArgsRead || strings.Join(argv, " ") != psField(t, "args=", pid) {
			t.Fatalf("%d argv = %q (%v), ps args %q", pid, argv, status, psField(t, "args=", pid))
		}
		if runtime.GOOS == "darwin" && argv[0] != psField(t, "comm=", pid) {
			t.Fatalf("%d argv[0] %q, ps comm %q", pid, argv[0], psField(t, "comm=", pid))
		}
	}
	_ = child.Process.Kill()
	_ = child.Wait()
	if _, status := ProcessArgv(renamed); status != ArgsGone {
		t.Fatalf("reaped argv status = %v", status)
	}
	for _, pid := range []int{0, -1} {
		if _, status := ProcessArgv(pid); status != ArgsGone {
			t.Fatalf("pid %d argv status = %v", pid, status)
		}
	}
}

// Native tmt-sys another_users_process_is_denied_not_read: on macOS only setuid
// ps may read it; it is never read some other way.
func TestProcessArgvDeniesAnotherUsersProcess(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Geteuid() == 0 {
		t.Skip("macOS non-root only")
	}
	if _, status := ProcessArgv(1); status != ArgsDenied {
		t.Fatalf("PID 1 argv status = %v", status)
	}
}

func TestProcargs2FailureAfterSuccessfulSignalProbe(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		state                   byte
		real, effective, caller uint32
		want                    ArgsStatus
	}{
		{"setuid login", 'S', 501, 0, 501, ArgsDenied},
		{"same user", 'S', 501, 501, 501, ArgsUnreadable},
		{"different real user", 'R', 502, 0, 501, ArgsUnreadable},
		{"root caller", 'R', 0, 0, 0, ArgsUnreadable},
		{"zombie", 'Z', 501, 0, 501, ArgsGone},
	} {
		if got := procargs2Failure(tc.state, tc.real, tc.effective, tc.caller); got != tc.want {
			t.Errorf("%s: status = %v, want %v", tc.name, got, tc.want)
		}
	}
}
