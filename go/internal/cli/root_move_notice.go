package cli

import (
	"fmt"
	"io"

	"github.com/tmt-ninja/tmt/go/internal/output"
)

// writeRootMoveNotice is native's report of a successful move of the former
// default data directory (tmt-adapters config/paths.rs :119-123,
// ConfigPaths::discover): one stderr line with both paths in Rust's Debug.
// The commands that own their output pass no writer and stay silent, as
// native's discover_with_move_report callers do (database rename and
// compaction, the skill refresh, the setup refresh).
func writeRootMoveNotice(w io.Writer, former, current string) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "tmt: moved Core data directory %s to %s\n", output.RustDebug(former), output.RustDebug(current))
}

// quietCutover is the application for a command that reports a move in its
// own document or not at all.
func (app application) quietCutover() application {
	app.cutoverNotice = nil
	return app
}
