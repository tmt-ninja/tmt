//go:build darwin || linux

package api

import (
	"context"
	"os/exec"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const opsPaneScreen = "pane.screen"

type opsPaneScreenDocument struct {
	IdentityID core.IdentityID `json:"identityId"`
	Host       string          `json:"host"`
	Format     string          `json:"format"`
	Text       string          `json:"text"`
}

func (s *requestSession) respondOpsPaneScreen(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		IdentityID core.IdentityID `json:"identityId"`
	}
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.IdentityID)) {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	identity, binding, err := readOpsIdentityBinding(ctx, s.store, input.IdentityID)
	if err != nil {
		return nil, unavailable()
	}
	if identity == nil {
		return nil, &Fault{Code: "NAME_NOT_FOUND", Message: "The selected identity was not found."}
	}
	if binding == nil {
		return nil, opsPaneNotFound()
	}
	evidence, format, text, err := observeOpsPaneScreen(ctx, s.root, *identity, *binding)
	if err != nil {
		return nil, unavailable()
	}
	if evidence == core.BindingEndpointLost {
		return nil, opsPaneNotFound()
	}
	if evidence != core.BindingActive {
		return nil, unavailable()
	}
	return opsPaneScreenResource(identity.ID, binding.Server.Host, format, text)
}

func readOpsIdentityBinding(ctx context.Context, store ports.Store, id core.IdentityID) (*core.Identity, *core.Binding, error) {
	var identity *core.Identity
	var binding *core.Binding
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = tx.Identities().FindByID(id)
		if err != nil || identity == nil {
			return err
		}
		binding, err = tx.Bindings().FindByIdentity(id)
		return err
	})
	return identity, binding, err
}

func opsPaneNotFound() *Fault {
	return &Fault{Code: "PANE_NOT_FOUND", Message: "The identity has no live pane."}
}

func opsPaneScreenResource(id core.IdentityID, host, format, text string) (opsPaneScreenDocument, *Fault) {
	if len(text) > tmux.VisibleScreenMaxBytes {
		return opsPaneScreenDocument{}, unavailable()
	}
	return opsPaneScreenDocument{IdentityID: id, Host: host, Format: format, Text: text}, nil
}

func observeOpsPaneScreen(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (core.BindingEvidence, string, string, error) {
	switch binding.Server.Host {
	case "tmux":
		path, err := exec.LookPath("tmux")
		if err != nil {
			return core.BindingUnknown, "", "", err
		}
		client := tmux.Client{Path: path, Process: process.Runner{}}
		return observeOpsTmuxPaneScreen(ctx, client, identity, binding)
	case "pty":
		evidence, text, err := pty.ReadMemberScreen(ctx, root, identity, binding)
		return evidence, "plain", text, err
	default:
		evidence, text, err := host.ExternalPaneScreen(ctx, root, process.Runner{}, identity, binding)
		return evidence, "plain", text, err
	}
}

func observeOpsTmuxPaneScreen(ctx context.Context, client tmux.Client, identity core.Identity, binding core.Binding) (core.BindingEvidence, string, string, error) {
	probe, err := client.ProbeBindings(ctx, binding.Server, []string{binding.PaneID})
	if err != nil {
		return core.BindingUnknown, "", "", err
	}
	evidence, _ := core.EvaluateBinding(identity, &binding, probe)
	if evidence != core.BindingActive {
		return evidence, "", "", nil
	}
	text, err := client.VisibleScreen(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
	return evidence, "ansi", text, err
}
