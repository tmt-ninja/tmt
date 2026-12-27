//go:build darwin || linux

package api

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	opsPaneGlance = "pane.glance"
	opsPaneChoose = "pane.choose"

	paneChooseBudget = 6 * time.Second
	paneChooseSettle = 120 * time.Millisecond
)

type opsPaneGlanceDocument struct {
	IdentityID core.IdentityID `json:"identityId"`
	// Answerable: this host takes keys for the menu.
	Answerable bool `json:"answerable"`
	paneGlance
}

// opsPaneSeat is one live member terminal, checked again by each use.
type opsPaneSeat struct {
	session  *requestSession
	identity core.Identity
	binding  core.Binding
}

func (s *requestSession) opsPaneSeat(ctx context.Context, id core.IdentityID) (*opsPaneSeat, *Fault) {
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	identity, binding, err := readOpsIdentityBinding(ctx, s.store, id)
	if err != nil {
		return nil, unavailable()
	}
	if identity == nil {
		return nil, &Fault{Code: "NAME_NOT_FOUND", Message: "The selected identity was not found."}
	}
	if binding == nil {
		return nil, opsPaneNotFound()
	}
	return &opsPaneSeat{session: s, identity: *identity, binding: *binding}, nil
}

func (p *opsPaneSeat) glance(ctx context.Context) (paneGlance, *Fault) {
	evidence, _, text, err := observeOpsPaneScreen(ctx, p.session.root, p.identity, p.binding)
	switch {
	case err != nil:
		return paneGlance{}, unavailable()
	case evidence == core.BindingEndpointLost:
		return paneGlance{}, opsPaneNotFound()
	case evidence != core.BindingActive:
		return paneGlance{}, unavailable()
	}
	headless := false
	if err := p.session.store.Read(ctx, func(tx ports.StoreTx) error {
		pane, err := headlessPaneOf(tx, p.identity.ID)
		headless = pane != ""
		return err
	}); err != nil {
		return paneGlance{}, unavailable()
	}
	if headless {
		// Its terminal shows the agent's own text and takes no key. A menu or a
		// status there is only written like one; member.stream has the true ones.
		return paneGlance{}, nil
	}
	view := glancePane(text)
	session := p.binding.Session
	if session.RuntimeState == "running" && session.ProviderSessionID == nil && session.PlainProgram == nil {
		view.Asks = glanceStart(text)
	}
	return view, nil
}

func (p *opsPaneSeat) answerable() bool {
	return p.binding.Server.Host == "tmux" || p.binding.Server.Host == "pty"
}

func (p *opsPaneSeat) send(ctx context.Context, keys []ports.KeyStep) error {
	if p.binding.Server.Host == "pty" {
		return pty.SendMemberKeys(ctx, p.session.root, p.identity, p.binding, keys)
	}
	path, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	client := tmux.Client{Path: path, Process: process.Runner{}}
	return client.SendFormKeys(ctx, ports.PaneRef{Server: p.binding.Server.Socket, PaneID: p.binding.PaneID}, keys)
}

func (s *requestSession) respondOpsPaneGlance(ctx context.Context, request Request) (any, *Fault) {
	if request.Operation == opsPaneChoose {
		return s.respondOpsPaneChoose(ctx, request)
	}
	var input struct {
		IdentityID core.IdentityID `json:"identityId"`
	}
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.IdentityID)) {
		return nil, invalid()
	}
	seat, fault := s.opsPaneSeat(ctx, input.IdentityID)
	if fault != nil {
		return nil, fault
	}
	glance, fault := seat.glance(ctx)
	if fault != nil {
		return nil, fault
	}
	return opsPaneGlanceDocument{seat.identity.ID, seat.answerable() && (glance.Menu == nil || glance.Menu.Scope != "terminal"), glance}, nil
}

// respondOpsPaneChoose answers the menu a person saw. Each step is confirmed
// on the screen before the next: the same menu is still open, the cursor
// stands on the chosen option, and only then one Enter. An Enter is never
// repeated, so an unclear end is reported and not retried.
func (s *requestSession) respondOpsPaneChoose(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		IdentityID core.IdentityID `json:"identityId"`
		State      string          `json:"state"`
		Option     *int            `json:"option"`
		Text       string          `json:"text"`
		// Cancel closes the menu with its own Escape key and chooses nothing.
		Cancel bool `json:"cancel"`
	}
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.IdentityID)) || input.State == "" ||
		input.Cancel != (input.Option == nil) || input.Cancel && input.Text != "" ||
		input.Option != nil && (*input.Option < 0 || *input.Option >= glanceMaxOptions) || len(input.Text) > core.FormMaxOtherBytes || strings.ContainsFunc(input.Text, unicode.IsControl) {
		return nil, invalid()
	}
	seat, fault := s.opsPaneSeat(ctx, input.IdentityID)
	if fault != nil {
		return nil, fault
	}
	if !seat.answerable() {
		return nil, formDeliveryUnsupported("This terminal host takes no answer from a client; answer in the member's terminal.")
	}
	ctx, cancel := context.WithTimeout(ctx, paneChooseBudget)
	defer cancel()
	settle := func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(paneChooseSettle):
			return true
		}
	}
	keys := []ports.KeyStep{{Key: "Escape"}}
	if input.Cancel {
		glance, fault := seat.glance(ctx)
		if fault != nil {
			return nil, fault
		}
		if glance.Menu == nil || glance.Menu.State != input.State {
			return nil, formClosed()
		}
		if !glance.Menu.cancels() {
			return nil, formDeliveryUnsupported("This menu does not say that Escape cancels it. Answer it in the member's terminal.")
		}
		return seat.finish(ctx, settle, input.State, keys)
	}
	target := *input.Option
	placed := false
	for range 4 {
		glance, fault := seat.glance(ctx)
		if fault != nil {
			return nil, fault
		}
		if glance.Menu == nil || glance.Menu.State != input.State {
			return nil, formClosed()
		}
		if glance.Menu.Scope == "terminal" {
			return nil, formDeliveryUnsupported("Review this permission in the terminal.")
		}
		options := glance.Menu.Options
		if target >= len(options) || input.Text != "" && !options[target].Text || input.Text == "" && options[target].Text {
			return nil, formAnswerInvalid("The option is not on the menu, or it does not take this answer.")
		}
		at := 0
		for i, option := range options {
			if option.Cursor {
				at = i
			}
		}
		if at == target {
			placed = true
			break
		}
		key := ports.KeyStep{Key: "Down"}
		if at > target {
			key.Key = "Up"
		}
		steps := max(target-at, at-target)
		if glance.Menu.Scope != "" {
			steps = 1
			if glance.Menu.tabOrder {
				key.Key = "Tab"
			}
		}
		var keys []ports.KeyStep
		for range steps {
			keys = append(keys, key)
		}
		if err := seat.send(ctx, keys); errors.Is(err, tmux.ErrPaneInMode) {
			return nil, formPaneInMode()
		} else if err != nil || !settle() {
			return nil, formUncertain()
		}
	}
	if !placed {
		return nil, formDeliveryUnsupported("The menu did not move to that option; nothing was chosen. Answer it in the member's terminal.")
	}
	keys = []ports.KeyStep{{Key: "Enter"}}
	if input.Text != "" {
		keys = []ports.KeyStep{{Literal: input.Text}, {Key: "Enter"}}
	}
	return seat.finish(ctx, settle, input.State, keys)
}

// finish sends the last keys once and waits until the menu has changed.
func (p *opsPaneSeat) finish(ctx context.Context, settle func() bool, state string, keys []ports.KeyStep) (any, *Fault) {
	if err := p.send(ctx, keys); errors.Is(err, tmux.ErrPaneInMode) {
		return nil, formPaneInMode()
	} else if errors.Is(err, runtime.ErrShellInFront) {
		return nil, formDeliveryUnsupported("Not answered: a shell is in front in its terminal.")
	} else if err != nil {
		return nil, formUncertain()
	}
	for settle() {
		glance, fault := p.glance(ctx)
		if fault != nil {
			break
		}
		if glance.Menu == nil || glance.Menu.State != state {
			return struct {
				Delivered bool `json:"delivered"`
				opsPaneGlanceDocument
			}{true, opsPaneGlanceDocument{p.identity.ID, true, glance}}, nil
		}
	}
	return nil, formUncertain()
}
