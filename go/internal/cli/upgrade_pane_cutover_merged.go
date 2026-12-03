//go:build (darwin || linux) && nativecompat && !trial

package cli

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	paneCutoverStorageBudget = 3 * time.Second
	paneCutoverPaneBudget    = 3 * time.Second
	paneCutoverOverallBudget = 180 * time.Second
)

func (app application) upgradePaneRenameHints(ctx context.Context) []string {
	root, failure := adapterRoot()
	if failure != nil {
		return []string{"Pane option cutover unavailable: " + failure.Message + "; rebind each affected pane with tmt this <name>"}
	}
	if _, err := os.Stat(root.Database); err != nil {
		return nil
	}
	openCtx, cancel := context.WithTimeout(ctx, paneCutoverStorageBudget)
	store, err := openExistingHookStore(openCtx, root)
	cancel()
	if storage.IsNewerSchema(err) {
		return nil
	}
	if err != nil {
		return paneCutoverUnavailable(err)
	}
	if store == nil {
		return nil
	}
	defer store.Close()
	entries, err := store.ListOptionRenameBindings(ctx)
	if err != nil {
		return paneCutoverUnavailable(err)
	}
	if len(entries) == 0 {
		return nil
	}
	var claim string
	if app.caller.lookup != nil {
		claim, _ = app.caller.lookup("TMUX")
	}
	socket, _, _, ok := parseTmuxClaim(claim)
	if !ok {
		return []string{"No verified selected tmux server for option cutover; rebind affected panes with tmt this <name>"}
	}
	overall, cancel := context.WithTimeout(ctx, paneCutoverOverallBudget)
	defer cancel()
	var client tmux.Client
	if app.tmux != nil {
		client, _ = app.tmux()
	}
	var hints []string
	converted, unchanged := 0, 0
	for _, entry := range entries {
		if entry.Binding.Server.Socket != socket {
			continue
		}
		paneCtx, stop := context.WithTimeout(overall, paneCutoverPaneBudget)
		migrated, needsHint := cutoverUpgradePane(paneCtx, store, client, entry)
		stop()
		if migrated {
			converted++
		} else {
			unchanged++
		}
		if needsHint {
			hints = append(hints, fmt.Sprintf("Pane option cutover left %s unchanged; run tmt this %s in that pane",
				entry.Binding.PaneID, core.CommandWord(string(entry.Identity.Name))))
		}
	}
	if converted > 0 {
		hints = append(hints, fmt.Sprintf("Pane option cutover: %d converted, %d left unchanged", converted, unchanged))
	}
	return hints
}

func cutoverUpgradePane(ctx context.Context, store *storage.Storage, client tmux.Client, entry storage.OptionRenameBinding) (migrated, needsHint bool) {
	if ctx.Err() != nil {
		return false, true
	}
	proof, err := client.PrepareOptionRename(ctx, entry.Identity, entry.Binding)
	if err != nil || proof == nil {
		return false, err != nil
	}
	admitted, err := store.VerifyOptionRenameBinding(ctx, entry)
	if err != nil || !admitted {
		return false, true
	}
	committed, err := client.CommitOptionRename(ctx, proof)
	if err != nil || !committed {
		return false, true
	}
	current, err := store.VerifyOptionRenameBinding(ctx, entry)
	return current && err == nil, !current || err != nil
}

func paneCutoverUnavailable(err error) []string {
	return []string{"Pane option cutover unavailable: " + err.Error() + "; rebind affected panes with tmt this <name>"}
}
