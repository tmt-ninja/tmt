package codex

import "github.com/tmt-ninja/tmt/go/internal/adapters/drivers"

// Evaluator is refused: Codex 0.179.0 sends the user's global AGENTS.md with
// every headless run, and only another CODEX_HOME would leave it out.
var Evaluator = drivers.Evaluator{
	Unsupported: "Codex always reads your global AGENTS.md, so it cannot judge without your personal instructions",
}
