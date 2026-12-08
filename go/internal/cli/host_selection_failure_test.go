package cli

import (
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
)

// Native caller_context.rs selection_failed (:66-73): a host selection whose
// read could not clean up says what happened and that the command may be
// run again; every command that selects the caller's host shares it. The
// other failures of the selection keep their own documents.
func TestHostSelectionCleanupFailureSaysNativeSentence(t *testing.T) {
	const want = "Could not tell which host this command runs in: a process started to look for the caller's pane could not be stopped. Nothing was changed; run the command again."
	got := hostSelectionFailure(fmt.Errorf("probe: %w", process.ErrChildCleanupUnconfirmed))
	if got == nil || got.Code != "CLEANUP_ERROR" || got.Status != 1 || got.Message != want {
		t.Errorf("cleanup failure = %+v, want CLEANUP_ERROR, status 1 and %q", got, want)
	}
	if got := hostSelectionFailure(host.ErrExternalFocusUnsupported); got == nil || got.Code == "CLEANUP_ERROR" {
		t.Errorf("an unsupported host = %+v, want its own document", got)
	}
}
