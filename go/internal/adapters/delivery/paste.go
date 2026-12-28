package delivery

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/gemini"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ErrChannelEvidence identifies a channel fence refusal without requiring callers to expose record paths.
var ErrChannelEvidence = errors.New("pane channel evidence prevents paste")

var paneInput = strings.NewReplacer("\x1b[200~", "␛[200~", "\x1b[201~", "␛[201~", "!", "！")

// PaneInputText makes paste delimiters visible and disables the ASCII bang
// shortcut in pane input. Callers retain the original request text.
func PaneInputText(text string) string {
	return paneInput.Replace(text)
}

// PasteHost supplies the exact tmux probe and the terminal transport.
type PasteHost interface {
	ProbeBinding(context.Context, ports.PaneRef) (core.EndpointProbe, error)
	Deliver(context.Context, ports.PaneRef, ports.DeliveryInput) (ports.DeliveryOutcome, error)
}

// UnboundPasteFence pins the server, pane process and any retained marker
// observed when the pane was resolved without a current binding.
type UnboundPasteFence struct {
	Server  core.ServerEvidence
	Process core.ProcessIncarnation
	Marker  *core.BindingMarker
}

// PasteTarget carries the binding or exact unbound evidence selected by the caller.
type PasteTarget struct {
	Unbound  *UnboundPasteFence
	Pane     ports.PaneRef
	Binding  *core.Binding
	Identity core.Identity
}

// GuardedPaste is the last boundary before tmux input. Allow only a fresh
// pane that is free of channel evidence. Skipped unattributable records are
// returned for diagnostics on both permitted and refused routes.
func GuardedPaste(ctx context.Context, host PasteHost, runner ports.Process, root home.Root,
	target PasteTarget, input ports.DeliveryInput,
) (ports.DeliveryOutcome, []string, error) {
	skipped, err := CheckPasteTarget(ctx, host, runner, root, target)
	if err != nil {
		return ports.DeliveryNotStarted, skipped, err
	}
	if err := ctx.Err(); err != nil {
		return ports.DeliveryNotStarted, skipped, err
	}
	outcome, err := host.Deliver(ctx, target.Pane, input)
	return outcome, skipped, err
}

// CheckPasteTarget verifies the exact attachment and its current pane channel
// evidence without submitting input.
func CheckPasteTarget(ctx context.Context, host PasteHost, runner ports.Process, root home.Root, target PasteTarget) ([]string, error) {
	probe, err := host.ProbeBinding(ctx, target.Pane)
	if err != nil {
		return nil, err
	}
	if probe.State != core.EndpointProbeLive || probe.Server.Socket != target.Pane.Server ||
		len(probe.Panes) != 1 || probe.Panes[0].ID != target.Pane.PaneID ||
		probe.Panes[0].PID == 0 || probe.Panes[0].Incarnation == nil {
		return nil, errors.New("could not verify the exact pane before paste")
	}
	pane := probe.Panes[0]
	if expected := target.Unbound; expected != nil {
		sameMarker := pane.Marker == expected.Marker || pane.Marker != nil && expected.Marker != nil && *pane.Marker == *expected.Marker
		if target.Binding != nil || probe.Server != expected.Server || pane.PID != expected.Process.PID ||
			*pane.Incarnation != expected.Process.StartIdentity || !sameMarker {
			return nil, errors.New("unbound pane changed before paste")
		}
	}
	var bindingID core.BindingID
	if target.Binding != nil {
		state, _ := core.EvaluateBinding(target.Identity, target.Binding, probe)
		if state != core.BindingActive || target.Binding.PaneIncarnation == nil {
			return nil, errors.New("binding changed before paste")
		}
		bindingID = target.Binding.ID
	} else if target.Unbound == nil && pane.Marker != nil {
		// Without an unbound observation, a marked pane requires bound delivery.
		return nil, errors.New("the pane has a binding and must use bound delivery")
	}
	return CheckChannelEvidence(ctx, runner, root, channel.PaneAddress{
		Server: probe.Server, PaneID: pane.ID, PanePID: pane.PID,
	}, bindingID)
}

// CheckChannelEvidence is the shared final fence before a terminal prompt
// or raw input. The address comes from the current exact endpoint proof.
func CheckChannelEvidence(ctx context.Context, runner ports.Process, root home.Root, address channel.PaneAddress,
	bindingID core.BindingID,
) ([]string, error) {
	evidence, err := channel.CheckPaneEvidence(ctx, runner, root, address, bindingID)
	if err != nil {
		return evidence.Skipped, errors.Join(ErrChannelEvidence, err)
	}
	if evidence.Enrolled {
		// Native pane_evidence: an enrolled session is ChannelFault::Inactive.
		return evidence.Skipped, errors.Join(ErrChannelEvidence, &channel.EvidenceError{Fault: channel.ChannelInactive})
	}
	return evidence.Skipped, nil
}

// The delivery context follows the selected member through channel fallback
// and staged host input. A check is a fresh read, never a cached clearance.
var ErrMemberQuestion = channel.ErrMemberQuestion
var ErrInputLine = fmt.Errorf("%w: waiting for the input line", ErrMemberQuestion)

func ForMember(ctx context.Context, reader ports.MemberQuestions, id core.IdentityID) context.Context {
	if reader == nil || id == "" {
		return ctx
	}
	return channel.WithInputCheck(ctx, func(c context.Context, capture func() (string, error)) error {
		input, err := reader.MemberQuestion(c, id)
		if err != nil {
			return err
		}
		// A channel or preliminary check reads no terminal.
		if capture == nil {
			if input.Question {
				return ErrMemberQuestion
			}
			return c.Err()
		}
		// The same run must own both sides of the reading, even when the
		// member was unbound at the first look.
		text, readErr := capture()
		current, err := reader.MemberQuestion(c, id)
		if err != nil {
			return err
		}
		if input.Question || current.Question {
			return ErrMemberQuestion
		}
		if current.Run != input.Run || current.Driver != input.Driver {
			return ErrInputLine
		}
		var screen ports.Screen
		if readErr == nil {
			screen.Text = text
		}
		state := InputState(current.Driver, screen)
		if state == ports.DriverPrompt || current.NamedPane && namedPaneQuestion(screen) {
			return ErrMemberQuestion
		}
		if current.RememberEmpty != nil {
			if state != ports.DriverIdle {
				return ErrInputLine
			}
			return current.RememberEmpty(c)
		}
		return c.Err()
	})
}

// A name alone gives no driver. Only a question matters here. An idle
// reading for another driver cannot establish readiness or identity.
func namedPaneQuestion(screen ports.Screen) bool {
	for _, driver := range core.BuiltinDriverNames() {
		if InputState(core.DriverName(driver), screen) == ports.DriverPrompt {
			return true
		}
	}
	return false
}

// InputState is the same screen reading at the clock tick and before input.
func InputState(name core.DriverName, screen ports.Screen) ports.DriverState {
	switch name {
	case core.DriverClaude:
		return claude.Driver{}.Classify(screen)
	case core.DriverCodex:
		return codex.Driver{}.Classify(screen)
	case core.DriverGemini:
		return gemini.Driver{}.Classify(screen)
	default:
		return drivers.InputState(name, screen)
	}
}
