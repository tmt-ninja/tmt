package colabdecoder

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// TestDeadlineConfirmsCleanupBeforeOwnerReuse: a child that never answers
// ends at the owner's deadline with its group's cleanup confirmed, and the
// same owner decodes with the next child.
func TestDeadlineConfirmsCleanupBeforeOwnerReuse(t *testing.T) {
	fixture := newChildFixture(t, "exec /bin/sleep 3600")
	owner, err := NewOwner(fixture.program)
	if err != nil {
		t.Fatal(err)
	}
	descriptors := openDescriptors(t)
	_, err = owner.Decode(Batch{Namespace: "content"}, nil)
	var failure *invoke.Error
	if !errors.As(err, &failure) || failure.Kind != invoke.FailureDeadline || failure.Cleanup != invoke.CleanupConfirmed {
		t.Fatalf("blocked child = %v; want a deadline with confirmed cleanup", err)
	}
	if !strings.Contains(err.Error(), "Try again") || strings.Contains(err.Error(), "Invocation failed") {
		t.Fatal(err)
	}
	if pid := fixture.recordedPID(t); pid != 0 {
		assertGone(t, pid)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	actual := "#!/bin/sh\nexec " + shellQuote(executable) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(fixture.dir, "child"), []byte(actual), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := owner.SetDeadline(time.Minute); err != nil {
		t.Fatal(err)
	}
	reply, err := owner.Decode(Batch{Namespace: "content"}, nil)
	if err != nil {
		t.Fatalf("owner not reusable after the deadline: %v", err)
	}
	assertGone(t, reply.ChildPID)
	if after := openDescriptors(t); after != descriptors {
		t.Fatalf("descriptors leaked: %d before, %d after", descriptors, after)
	}
}

// A child whose end is not confirmed blocks the next one, and only until it has
// ended: one slow second must not close every page until a restart (#9075).
func TestAChildThatEndsLateBlocksOnlyUntilThen(t *testing.T) {
	owner := contentOwner(t, newChildFixture(t, ""))
	read := func() error {
		_, err := owner.Decode(Batch{Namespace: "content"}, nil)
		return err
	}
	var ended [2]bool
	for i := range ended {
		owner.fence(&invoke.Error{Kind: invoke.FailureDeadline, Cleanup: invoke.CleanupUnconfirmed, Ended: func() bool { return ended[i] }})
	}
	for i := range ended {
		if err := read(); !errors.Is(err, ErrCleanupBlocked) {
			t.Fatalf("a read beside %d children that may still run = %v", len(ended)-i, err)
		}
		ended[i] = true
	}
	if err := read(); err != nil {
		t.Fatalf("the owner stays closed after its children ended: %v", err)
	}
	owner.fence(&invoke.Error{Kind: invoke.FailureDeadline, Cleanup: invoke.CleanupUnconfirmed})
	if _, err := owner.Merge("content", nil, nil); !errors.Is(err, ErrCleanupBlocked) {
		t.Fatalf("a child nobody can ask about no longer blocks: %v", err)
	}
}

// TestOwnerAdmitsTheChildReply runs the native source rows through a real
// child and the owner's reply checks: decode, merge and the pending rebuild.
func TestOwnerAdmitsTheChildReply(t *testing.T) {
	fixture := newChildFixture(t, "")
	owner, err := NewOwner(fixture.program)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetDeadline(60 * Deadline); err != nil {
		t.Fatal(err)
	}
	rows := nativeRows(t)
	frame := rows["source: decode baseline and three updates"]
	request, err := readRequest(stringsReader(frame.Frame))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := owner.Decode(Batch{Namespace: "content", Baseline: request.Baseline, Updates: request.Updates}, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertGone(t, decoded.ChildPID)
	if html := decoded.Projection.(map[string]any)["html"]; html != "ello! world" {
		t.Fatalf("html = %v", html)
	}
	merged, err := owner.Merge("content", request.Updates, nil)
	if err != nil || base64URL(merged) != rows["source: merge the updates"].Merged {
		t.Fatalf("merge = %x, %v", merged, err)
	}
	rebuilt, err := owner.RebuildContent(request.Updates, nil)
	if err != nil || rebuilt.Projection != pendingProjection || base64URL(rebuilt.Merged) != rows["source: rebuild keeps pending structs raw"].Merged {
		t.Fatalf("pending rebuild = %+v, %v", rebuilt, err)
	}
	complete := rows["complete rebuild: rebuild"]
	request, err = readRequest(stringsReader(complete.Frame))
	if err != nil {
		t.Fatal(err)
	}
	rebuilt, err = owner.RebuildContent(request.Updates, nil)
	if err != nil || rebuilt.Projection != nil || base64URL(rebuilt.Merged) != complete.Merged {
		t.Fatalf("complete rebuild = %v, %v", rebuilt.Projection, err)
	}
	if _, err := owner.Decode(Batch{Namespace: "content", Updates: [][]byte{request.Updates[1]}}, nil); !errors.Is(err, ErrRejected) {
		t.Fatalf("an incomplete page = %v; want rejected", err)
	}
}

// TestInBudgetInputDecodesUnderTheLimit is gate 1's in-budget control: the
// over-budget row's input shape at a size the limit admits decodes in a
// fresh child, which reports the platform's memory boundary.
func TestInBudgetInputDecodesUnderTheLimit(t *testing.T) {
	fixture := newChildFixture(t, "")
	owner, err := NewOwner(fixture.program)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetDeadline(time.Minute); err != nil {
		t.Fatal(err)
	}
	reply, err := owner.Decode(Batch{Namespace: "content", Updates: [][]byte{interleavedText(100_000)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertGone(t, reply.ChildPID)
	if html := reply.Projection.(map[string]any)["html"].(string); html != strings.Repeat("x", 100_000) {
		t.Fatalf("html has %d bytes", len(html))
	}
	want := memoryUnavailable
	if memoryEnforcedHere() {
		want = memoryEnforced
	}
	if reply.MemoryLimit != want {
		t.Fatalf("memory limit = %q; want %q", reply.MemoryLimit, want)
	}
	if _, err := owner.Decode(Batch{Namespace: "content", Updates: [][]byte{nestedMaps(1000)}}, nil); !errors.Is(err, ErrRejected) {
		t.Fatalf("nested maps in the page source = %v; want rejected", err)
	}
}
