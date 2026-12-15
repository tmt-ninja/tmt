//go:build tmuxbudgetfixture

package tmux

import "time"

// A process test that holds one tmux command at a barrier, while it observes
// the held state through other CLI runs, raises the per-command budget past
// that hold, so a slow runner (the race build) cannot cut the held command.
// Only such test builds set the tag; the shipped build keeps the 1 s budget.
func init() { operationTimeout = 10 * time.Second }
