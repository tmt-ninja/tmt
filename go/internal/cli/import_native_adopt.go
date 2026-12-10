package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// importedMember is one imported binding: adopted when tmt-go now owns its
// live tmux pane, else the reason it stays with native.
type importedMember struct {
	Name    string `json:"name"`
	Pane    string `json:"pane"`
	Adopted bool   `json:"adopted"`
	Reason  string `json:"reason,omitempty"`
}

// importAdoptionHost is the tmux side of adoption: tmt-go's own @tmt-go.
// options only; native's @tmt. options are never read or written.
type importAdoptionHost interface {
	PaneListed(context.Context, ports.PaneRef) (bool, error)
	// SnapshotPane keeps or creates the server's @tmt-go.server-id, which
	// a probe needs, then observes the pane as whoami does.
	SnapshotPane(context.Context, ports.PaneRef) (core.EndpointProbe, error)
	PublishBinding(context.Context, core.Binding, core.Identity) (bool, error)
}

type importAdoption struct {
	host    importAdoptionHost // nil when tmux is unavailable
	process func(context.Context, int) (runtime.Observation, error)
	rekey   func(context.Context, core.ServerEvidence, string) error
	// nativeRoot holds native's channel enrollments, only ever Lstat'ed.
	nativeRoot string
}

// adoptImportedBindings gives each imported live tmux binding tmt-go's own
// pane binding, as tmt-go add would write it, when its pane still runs the
// recorded agent process.
func adoptImportedBindings(ctx context.Context, root home.Root, nativeRoot string) ([]importedMember, error) {
	store, err := storage.Open(ctx, root)
	if err != nil {
		return nil, err
	}
	adoption := importAdoption{nativeRoot: nativeRoot, rekey: store.RekeyImportedTmuxServer}
	if client, err := newTmuxClient(); err == nil {
		adoption.host = client
	}
	observer := runtime.Observer{Process: process.Runner{}}
	adoption.process = observer.Observe
	members, err := adoption.adopt(ctx, store)
	if closeErr := store.Close(); err == nil {
		err = closeErr
	}
	return members, err
}

func (a importAdoption) adopt(ctx context.Context, store ports.Store) ([]importedMember, error) {
	var bindings []core.Binding
	identities := map[core.IdentityID]core.Identity{}
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if bindings, err = tx.Bindings().List(); err != nil {
			return err
		}
		listed, err := tx.Identities().List()
		for _, identity := range listed {
			identities[identity.ID] = identity
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(bindings, func(a, b core.Binding) int {
		return strings.Compare(string(identities[a.IdentityID].Name), string(identities[b.IdentityID].Name))
	})
	rekeyed := map[core.ServerEvidence]string{}
	members := []importedMember{}
	for _, binding := range bindings {
		identity, ok := identities[binding.IdentityID]
		if !ok {
			continue
		}
		if id, done := rekeyed[binding.Server]; done {
			binding.Server.ID = id
		}
		member := importedMember{Name: string(identity.Name), Pane: binding.PaneID}
		reason, err := a.adoptOne(ctx, identity, binding, rekeyed)
		if err != nil {
			return nil, err
		}
		member.Adopted, member.Reason = reason == "", reason
		members = append(members, member)
	}
	return members, nil
}

// adoptOne returns the reason a binding is skipped, or "" once adopted. An
// error is a store failure; tmux failures are reasons.
func (a importAdoption) adoptOne(ctx context.Context, identity core.Identity, binding core.Binding,
	rekeyed map[core.ServerEvidence]string,
) (string, error) {
	if binding.Server.Host != "tmux" {
		return fmt.Sprintf("it runs in native's %s host; only tmux panes are adopted", binding.Server.Host), nil
	}
	if enrolled, err := nativeChannelEnrolled(a.nativeRoot, binding.ID); err != nil || enrolled {
		return "it is enrolled in a native message channel, which tmt-go does not adopt; talk to it with native tmt", nil
	}
	if a.host == nil {
		return "tmux is not available to check its pane", nil
	}
	ref := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	// Only a listed pane gives the server a tmt-go identity.
	listed, err := a.host.PaneListed(ctx, ref)
	if err != nil {
		return fmt.Sprintf("its pane %s on %s is gone or its server could not be reached: %v", binding.PaneID, binding.Server.Socket, err), nil
	}
	if !listed {
		return fmt.Sprintf("its pane %s on %s is gone", binding.PaneID, binding.Server.Socket), nil
	}
	probe, err := a.host.SnapshotPane(ctx, ref)
	if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 {
		detail := "its process is not alive"
		if err != nil {
			detail = err.Error()
		}
		return fmt.Sprintf("its pane %s on %s could not be observed: %s", binding.PaneID, binding.Server.Socket, detail), nil
	}
	if probe.Server.PID != binding.Server.PID || probe.Server.StartTime != binding.Server.StartTime {
		return fmt.Sprintf("its tmux server %s was restarted, so its pane %s is gone", binding.Server.Socket, binding.PaneID), nil
	}
	pane := probe.Panes[0]
	if pane.PID != binding.PanePID || binding.PaneIncarnation == nil || pane.Incarnation == nil ||
		*pane.Incarnation != *binding.PaneIncarnation {
		return fmt.Sprintf("its pane %s now runs another process (%d, recorded %d)", binding.PaneID, pane.PID, binding.PanePID), nil
	}
	if recorded := binding.Session.Runtime; recorded != nil {
		alive := false
		if recorded.PID > 0 && recorded.PID <= math.MaxInt32 && a.process != nil {
			pid := int(recorded.PID)
			observed, err := a.process(ctx, pid)
			alive = err == nil && observed.Match(runtime.Incarnation{PID: pid, Start: recorded.StartIdentity}) == runtime.Alive
		}
		if !alive {
			return fmt.Sprintf("its recorded agent process %d no longer runs in its pane", recorded.PID), nil
		}
	}
	if id := probe.Server.ID; id != binding.Server.ID {
		if err := a.rekey(ctx, binding.Server, id); err != nil {
			return "", err
		}
		rekeyed[binding.Server] = id
		binding.Server.ID = id
	}
	published, err := a.host.PublishBinding(ctx, binding, identity)
	switch {
	case err != nil:
		return fmt.Sprintf("its pane %s could not be bound: %v", binding.PaneID, err), nil
	case !published:
		return fmt.Sprintf("its pane %s changed or already carries another tmt-go binding", binding.PaneID), nil
	}
	return "", nil
}

// nativeChannelEnrolled reports a native channel record for the binding:
// Claude's and Pi's under channels, Codex's under channels/codex. Only
// Lstat reaches the native root.
func nativeChannelEnrolled(nativeRoot string, binding core.BindingID) (bool, error) {
	if !core.ValidUUID(string(binding)) {
		return false, errors.New("invalid binding ID")
	}
	for _, dir := range []string{"channels", filepath.Join("channels", "codex"), filepath.Join("channels", "pi")} {
		_, err := os.Lstat(filepath.Join(nativeRoot, dir, string(binding)+".json"))
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}
