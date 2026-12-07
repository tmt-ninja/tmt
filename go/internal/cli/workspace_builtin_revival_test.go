package cli

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Native workspace_restore_command/builtin.rs
// a_failed_start_keeps_only_the_end_of_its_output: a failed start reports at
// most the last 2 KiB of its trimmed output, cut on a character boundary.
func TestWorkspaceBuiltinFailedStartKeepsOnlyTheEndOfItsOutput(t *testing.T) {
	long := strings.Repeat("é", 2048) + "end"
	kept := workspaceBuiltinStartFailure(long).FailureTail
	if kept == nil {
		t.Fatal("a failed start reported no output tail")
	}
	if len(*kept) > 2048 || !strings.HasSuffix(*kept, "end") || !utf8.ValidString(*kept) {
		t.Fatalf("tail has %d bytes, valid=%t, suffix=%q", len(*kept), utf8.ValidString(*kept), (*kept)[max(0, len(*kept)-3):])
	}
	// 2048 two-byte characters plus "end" leave an odd cut: native steps
	// forward to the next boundary, so the tail is one byte short of the bound.
	if len(*kept) != 2047 {
		t.Fatalf("tail has %d bytes, want 2047", len(*kept))
	}
	short := workspaceBuiltinStartFailure("  refused\n").FailureTail
	if short == nil || *short != "refused" {
		t.Fatalf("short output = %v, want the trimmed text", short)
	}
}
