package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func validateGuardedAdd(inv invocation) string {
	expect := inv.options["expect"]
	if len(expect) != 64 {
		return "--expect requires a lowercase SHA-256 digest."
	}
	for _, char := range expect {
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'f') {
			return "--expect requires a lowercase SHA-256 digest."
		}
	}
	pane := inv.operands[0]
	if name, _ := (core.HostTargets{}).PaneIDHost(pane); name != "tmux" && !hostgrammar.HasPaneIDShape(pane) {
		return "Guarded add requires an exact pane ID."
	}
	if inv.has("identity") && !core.ValidUUID(inv.options["identity"]) {
		return "--identity requires a canonical UUID."
	}
	if len(inv.operands) == 2 {
		if _, err := core.ValidateName(inv.operands[1]); err != nil {
			return err.Error()
		}
	}
	return ""
}

type guardedAddRefusal struct {
	styledFailure
	pane string
}

func (r guardedAddRefusal) JSON() any {
	errorFields := map[string]string{"code": r.Code, "message": r.Message}
	if r.Suggestion != "" {
		errorFields["suggestion"] = r.Suggestion
	}
	return map[string]any{"pane": r.pane, "status": "refused", "error": errorFields}
}

func (app application) runGuardedAdd(ctx context.Context, root home.Root, inv invocation) output.Report {
	pane := inv.operands[0]
	b := newBindingCLI(nil, app.caller.lookup)
	_, failure := b.guardedTmuxCandidate(ctx, root, pane, inv.options["socket"], inv.options["expect"])
	if failure == nil {
		// NOT PORTED (CLI-05): guarded reservation and publication.
		failure = bindingUnavailable("--expect/--identity")
	}
	return guardedAddRefusal{styledFailure{failure}, pane}
}

// guardedTmuxCandidate mirrors native discovery::guarded_candidate: it reads
// one exact pane and a bounded ownership snapshot, before opening any writer
// or initializing a server or pane marker.
func (b bindingCLI) guardedTmuxCandidate(ctx context.Context, root home.Root, pane, explicit, expect string) (*tmux.PaneSnapshot, *output.Failure) {
	if name, _ := (core.HostTargets{}).PaneIDHost(pane); name != "tmux" {
		// NOT PORTED (CLI-05): exact external pane selection and server registration.
		return nil, bindingUnavailable("--expect/--identity for this host")
	}
	host, ok := b.host.(markedHost)
	if !ok {
		return nil, bindingUnverified()
	}
	ctx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	socket := b.socket(explicit)
	var expectedPID uint64
	if explicit == "" {
		claim, _ := b.lookup("TMUX")
		_, pid, _, valid := parseTmuxClaim(claim)
		if claim != "" && !valid {
			return nil, bindingUnverified()
		}
		expectedPID = pid
	}
	if !filepath.IsAbs(socket) {
		return nil, bindingUnverified()
	}
	observed, err := host.Discover(ctx, socket, pane)
	if err != nil {
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return nil, bindingFailure("CLEANUP_ERROR", err.Error(), 1)
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, bindingFailure("TMUX_PERMISSION_DENIED", "TMT cannot access the tmux socket. An agent sandbox may be blocking it: rerun this same command with the provider's escalation, or allow the socket. No pane input occurred.", 1)
		}
		return nil, bindingFailure("RECONCILIATION_FAILED", err.Error(), 1)
	}
	if observed.Truncated || len(observed.Candidates) != 1 {
		return nil, guardedPaneChanged()
	}
	frozen := observed.Candidates[0]
	if frozen.Pane.PaneID != pane || frozen.Pane.Server != socket ||
		expectedPID != 0 && frozen.Server.PID != expectedPID {
		return nil, guardedPaneChanged()
	}
	page, err := storage.ReadDiscovery(ctx, root, "tmux", socket)
	if ctx.Err() != nil {
		return nil, guardedPaneChanged()
	}
	if err != nil {
		return nil, bindingFailure("RECONCILIATION_FAILED", err.Error(), 1)
	}
	var owners []storage.DiscoveryEntry
	for _, owner := range page.Entries {
		if owner.Binding.PaneID == pane {
			owners = append(owners, owner)
		}
	}
	row := classifyDiscovery(tmuxDiscoveryCandidate(frozen), owners)
	if page.Truncated || !row.Adoptable || row.Expect == nil || *row.Expect != expect {
		return nil, guardedPaneChanged()
	}
	return &frozen, nil
}

func guardedPaneChanged() *output.Failure {
	return bindingFailure("PANE_CHANGED", "Host driver tmux: discovery target changed or cannot be verified.", 3)
}
