//go:build darwin || linux

package channel

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestReplyNoticeEnrollmentUsesPassiveClaudeEvidence(t *testing.T) {
	in := fixtureEnrollment(t)
	address := PaneAddress{Server: in.Binding.Server, PaneID: in.Binding.PaneID, PanePID: in.Binding.PanePID}
	_, record := fixtureChannelRecord(t, in)
	path := recordPath(in.Root, testBinding)
	if err := os.Chmod(ClaudeDirectory(in.Root), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	record.LaunchOwner.Start = "Sat Jan 1 00:00:00 2000"
	body, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0644); err != nil {
		t.Fatal(err)
	}
	calls := 0
	runner := testRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		return ports.Bounded{Stdout: []byte("Sat Jan 1 00:00:00 2000 S\n")}, nil
	})
	if found, err := ReplyNoticeEnrollment(t.Context(), runner, in.Root, address, testBinding); !found || err != nil || calls != 0 {
		t.Fatalf("addressed record: enrolled=%t err=%v process reads=%d", found, err, calls)
	}
	if found, err := ReplyNoticeEnrollment(t.Context(), runner, in.Root, address, otherBinding); found || err == nil || calls != 1 {
		t.Fatalf("plain start on matching pane: enrolled=%t err=%v process reads=%d", found, err, calls)
	}
	address.PanePID++
	if found, err := ReplyNoticeEnrollment(t.Context(), runner, in.Root, address, otherBinding); found || err != nil || calls != 1 {
		t.Fatalf("prior record on replaced pane: enrolled=%t err=%v process reads=%d", found, err, calls)
	}
	// The generic evidence is stricter than the notice's passive read. In
	// the isolated build it refuses the 0755 directory. The native-compatible
	// build takes that directory as native makes it and reads the 0644 record
	// as native read_record does (claude/channel.rs :760, :1094-1114: no
	// mode check); it is about another pane, so it is neither enrolled nor
	// skipped.
	generic, err := ClaudePaneEvidence(t.Context(), runner, in.Root, address, otherBinding)
	if !flavor.NativeCompatible {
		if err == nil {
			t.Fatal("generic channel evidence accepted the read-only notice directory modes")
		}
	} else if err != nil || generic.Enrolled || len(generic.Skipped) != 0 {
		t.Fatalf("generic channel evidence = %+v, %v, want the directory and the 0644 record read, nothing skipped", generic, err)
	}
}
