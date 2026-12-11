package colabdecoder

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const peerMode = "colab-decoder-boundary-peer"

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == peerMode {
		os.Exit(runBoundaryPeer())
	}
	os.Exit(clitest.RunGuarded(m, false))
}

// The boundary peer is a fresh Go process and executes no other test code.
// A sentinel update simulates a small input with a large expansion.
func runBoundaryPeer() int {
	request, err := ReadChildRequest(os.Stdin)
	if err != nil {
		if errors.Is(err, ErrInvalidInput) {
			fmt.Fprintln(os.Stderr, "decoder rejected")
			return 3
		}
		fmt.Fprintln(os.Stderr, err)
		return 4
	}
	if len(request.Updates) == 1 && bytes.Equal(request.Updates[0], []byte{1}) {
		if !request.MemoryLimited || debug.SetMemoryLimit(-1) != 384*1024*1024 {
			fmt.Fprintln(os.Stderr, "memory test did not reach the expected boundary")
			return 4
		}
		fmt.Fprintf(os.Stderr, "accepted pressure request pid=%d\n", os.Getpid())
		// Exceeds RLIMIT_DATA without faulting in hundreds of MiB of physical
		// pages should the kernel unexpectedly allow the allocation.
		allocated := make([]byte, 640*1024*1024)
		runtime.KeepAlive(allocated)
		fmt.Println("allocation unexpectedly admitted")
		return 5
	}
	total := len(request.Baseline)
	for _, update := range request.Updates {
		total += len(update)
	}
	fmt.Printf("ready limited=%t bytes=%d updates=%d input=%x\n",
		request.MemoryLimited, total, len(request.Updates), request.InputHash)
	return 0
}

func TestColabDecoderChildBoundary(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	run := func(input []byte) *invoke.Output {
		t.Helper()
		out, fault := invoke.Run(invoke.Request{
			Program: executable, Args: []string{peerMode}, Input: input,
			Deadline: time.Now().Add(2 * time.Second), MaxStreamBytes: 64 * 1024,
			Launch: invoke.LaunchOptions{
				Dir: dir, Group: invoke.NewGroup,
				Environment: invoke.Environment{Kind: invoke.ClearAllowlist},
			},
		}, nil)
		if fault != nil {
			t.Fatalf("decoder child failed to complete: %v", fault)
		}
		return out
	}
	valid := []byte(`{"version":1,"namespace":"content","baseline":"","updates":["AA"]}`)
	assertPositive := func(input []byte, total, updates int) {
		t.Helper()
		want := fmt.Sprintf("ready limited=%t bytes=%d updates=%d input=%x\n",
			runtime.GOOS == "linux", total, updates, sha256.Sum256(input))
		out := run(input)
		if !out.Status.Success() || string(out.Stdout) != want || len(out.Stderr) != 0 {
			t.Fatalf("positive child = %+v, %q, %q; want %q", out.Status, out.Stdout, out.Stderr, want)
		}
	}
	assertPositive(valid, 1, 1)
	assertRejected := func(row string, input []byte) {
		t.Helper()
		out := run(input)
		if out.Status.Signaled || out.Status.Code != 3 || len(out.Stdout) != 0 || string(out.Stderr) != "decoder rejected\n" {
			t.Fatalf("%s = %+v, %q, %q; want a clean input rejection", row, out.Status, out.Stdout, out.Stderr)
		}
	}
	tooMany := []byte(`{"version":1,"namespace":"content","baseline":"","updates":[` +
		strings.Repeat(`"",`, MaxUpdates) + `""]}`)
	assertRejected("5,001 updates", tooMany)
	// A valid baseline of exactly the state budget plus one decoded byte in
	// an update proves the cap is aggregate.
	maxBaseline := strings.Repeat("A", base64.RawURLEncoding.EncodedLen(MaxStateBytes))
	atLimits := []byte(`{"version":1,"namespace":"content","baseline":"` +
		maxBaseline + `","updates":[` + strings.Repeat(`"",`, MaxUpdates-1) + `""]}`)
	assertPositive(atLimits, MaxStateBytes, MaxUpdates)
	tooMuch := []byte(`{"version":1,"namespace":"content","baseline":"` + maxBaseline + `","updates":["AA"]}`)
	assertRejected("24 MiB plus one byte", tooMuch)
	assertRejected("bytes after JSON frame", append(bytes.Clone(valid), []byte(`{}`)...))
	assertRejected("duplicate frame member", []byte(`{"version":1,"version":1,"namespace":"content","baseline":"","updates":[]}`))
	if runtime.GOOS == "linux" {
		hostile := []byte(`{"version":1,"namespace":"content","baseline":"","updates":["AQ"]}`)
		out := run(hostile)
		marker := regexp.MustCompile(`accepted pressure request pid=(\d+)\n`).FindSubmatch(out.Stderr)
		if marker == nil || out.Status.Success() || len(out.Stdout) != 0 || !bytes.Contains(out.Stderr, []byte("out of memory")) {
			t.Fatalf("over-budget child = %+v, %q, %q; want a memory failure after admission", out.Status, out.Stdout, out.Stderr)
		}
		pid, err := strconv.Atoi(string(marker[1]))
		if err != nil || !sys.ProcessGone(pid) {
			t.Fatalf("over-budget child %q was not reaped: %v", marker[1], err)
		}
	}
	assertPositive(valid, 1, 1)
}
