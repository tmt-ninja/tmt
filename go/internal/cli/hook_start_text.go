package cli

import (
	"context"
	"encoding/json"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// startText is the identity text of one exact session: rendered by the start
// that admitted it, or late, still to render for a prompt of that session.
type startText struct {
	root    home.Root
	binding core.Binding
	session string
	probe   core.EndpointProbe
	late    bool
}

// oweStartText finishes the write that admits a start. The start's own text, or
// the next prompt, settles it.
func oweStartText(tx ports.StoreTx, id core.BindingID, runtime core.ProcessIncarnation, admitted bool, err error) error {
	if err != nil || !admitted {
		return err
	}
	return tx.Bindings().OweStartText(id, runtime)
}

func noteStartText(ctx context.Context, text startText) {
	if state, ok := ctx.Value(hookBudgetKey{}).(*hookBudgetState); ok {
		state.start = &text
	}
}

// noteOwedStartText keeps what a prompt's binding still owes. A value of
// another session is only cleared.
func noteOwedStartText(ctx context.Context, root home.Root, snapshot core.CallerContextSnapshot, probe core.EndpointProbe, session string) {
	if snapshot.StartTextOwed != nil {
		noteStartText(ctx, startText{root: root, binding: snapshot.Binding, session: session, probe: probe, late: true})
	}
}

// settleStartText is the last step of a callback whose result is settled. It
// clears the owed text before the report is printed, so no text is sent twice;
// a callback killed between the two loses it. A start that cannot clear in
// time prints nothing and its text comes with the next prompt. A prompt
// that cannot keeps its own report.
func (app application) settleStartText(ctx context.Context, provider string, body []byte, budget *hookBudgetState, run hookRun) hookRun {
	start := budget.start
	if start == nil || run.failed {
		return run
	}
	report, driver := hookReportContext(run.report), core.DriverName(provider)
	if !start.late {
		if report == "" || report == "{}" {
			return run
		}
		if _, err := start.settle(ctx, driver); err != nil {
			run.report, run.failed = app.hookFailed(provider, body, ctx.Err() != nil), true
		}
		return run
	}
	last := start.binding.Session.LastTransition
	text, _, ok := renderStartText(ctx, start.root, start.binding, start.session, start.probe,
		last != nil && *last == string(core.LaunchTransitionCompacted), nil)
	if !ok {
		return run
	}
	combined, ok := withStartText(driver, text, report)
	if !ok {
		return run
	}
	if owed, err := start.settle(ctx, driver); err != nil || !owed {
		return run
	}
	run.report = combined
	return run
}

func (start startText) settle(ctx context.Context, driver core.DriverName) (bool, error) {
	deadline, _ := ctx.Deadline()
	store, err := storage.OpenExistingCapture(ctx, start.root, max(0, time.Until(deadline)))
	if err != nil || store == nil {
		return false, err
	}
	defer store.Close()
	return store.SettleStartText(ctx, start.binding, driver, start.session, start.late)
}

// withStartText puts the identity text before a prompt's own context, as each
// provider takes it, or refuses when the provider would cut the two.
func withStartText(driver core.DriverName, text, prompt string) (output.Report, bool) {
	switch driver {
	case core.DriverClaude, core.DriverCodex:
		return hookReport{context: text + prompt}, digest.PromptContextFits(driver, text+prompt)
	case core.DriverAgy:
		encoded := encodeAgyContext("systemMessage", map[string]string{"systemMessage": text}, text)
		var first, rest struct {
			Steps []json.RawMessage `json:"injectSteps"`
		}
		if json.Unmarshal([]byte(encoded), &first) != nil || prompt != "" && json.Unmarshal([]byte(prompt), &rest) != nil {
			return nil, false
		}
		first.Steps = append(first.Steps, rest.Steps...)
		joined, err := json.Marshal(first)
		return hookReport{context: string(joined)}, err == nil
	}
	encoded := encodeHookEventContext("BeforeAgentStart", text)
	return piHookReport{hookReport: hookReport{context: encoded}}, encoded != "" && prompt == ""
}
