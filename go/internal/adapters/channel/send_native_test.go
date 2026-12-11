package channel

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// liveRunner answers every process observation as alive with testStart.
func liveRunner() testRunner {
	return testRunner(func(_ context.Context, _ ports.ProcessSpec) (ports.Bounded, error) {
		return ports.Bounded{Stdout: []byte("Sat Jan  1 00:00:00 2000 S\n")}, nil
	})
}

// enrolledDelivery writes one Claude record for the fixture binding, whose
// launch owner and Claude are the live in.LaunchOwner and child.
func enrolledDelivery(t *testing.T, pane string) (ClaudeDelivery, claudeRecord) {
	t.Helper()
	in := fixtureEnrollment(t)
	dir, err := openChannelDir(in.Root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.close()
	child := core.ProcessIncarnation{PID: uint64(os.Getppid()), StartIdentity: testStart}
	claude := storedProcess(child)
	address := recordedPane(in.Binding)
	address.PaneID = pane
	record := claudeRecord{
		Version: 1, BindingID: testBinding, IdentityID: testIdentity, Generation: launchGeneration(),
		LaunchOwner: storedProcess(in.LaunchOwner), Pane: &address, Claude: &claude,
	}
	if err := dir.writeClaude(record); err != nil {
		t.Fatal(err)
	}
	send := ClaudeDelivery{Root: in.Root, Binding: in.Binding, Identity: in.Identity, Probe: in.Probe, Content: "hello"}
	send.Binding.Session = core.BindingSessionState{RuntimeState: "running", Runtime: &child, LaunchOwner: &in.LaunchOwner}
	return send, record
}

// A4. Native claude/channel.rs send_within (:569-641) never compares the
// record's pane with the binding: an exact live launch owner and Claude
// reach the endpoint, here absent, so the outcome is Unreachable.
func TestClaudeSendDoesNotCompareTheRecordedPane(t *testing.T) {
	send, _ := enrolledDelivery(t, "%8")
	if got := SendClaude(t.Context(), liveRunner(), send); got != denied(ChannelUnreachable) {
		t.Fatalf("record naming another pane = %+v, want native's Unreachable", got)
	}
}

// A3a. Native read_record (:1094-1114) reads the record by one no-follow
// open and checks only that it is a regular file: its mode is not
// evidence. A record of a different launch whose owner is proven live is
// then not applicable (:615-618): Unsupported, so the guarded paste route.
func TestClaudeSendReadsARecordWhateverItsFileMode(t *testing.T) {
	send, record := enrolledDelivery(t, "%7")
	file := filepath.Join(send.Root.Dir, channelDirectory, record.BindingID+".json")
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	other := core.ProcessIncarnation{PID: 999999, StartIdentity: testStart}
	send.Binding.Session.LaunchOwner = &other
	if got := SendClaude(t.Context(), liveRunner(), send); got.Outcome != SendUnsupported || got.Fault != "" {
		t.Fatalf("0644 record of an earlier launch = %+v, want native's Unsupported", got)
	}
}
