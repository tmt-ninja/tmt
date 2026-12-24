package cli

import (
	"context"
	"io"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type routeAllowReport struct {
	preview orchestration.RouteAllowPreview
	result  *orchestration.RouteAllowResult
}

func (r routeAllowReport) JSON() any {
	if r.result != nil {
		return *r.result
	}
	return r.preview
}
func (r routeAllowReport) HumanStream() output.Stream { return output.Stdout }
func (r routeAllowReport) ExitStatus() int            { return 0 }
func (r routeAllowReport) Human(w io.Writer) error {
	if r.result == nil {
		return nil
	}
	return writeSaved(w, r.result.Changed, "")
}

func (app application) runOrchRouteAllow(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	var duration uint64
	if inv.has("until") {
		duration = orchDuration(inv.options["until"], core.OrchMaxGrantMs)
		if duration == 0 {
			return publish(stdout, stderr, talkUsage(durationProblem(inv.options["until"], "Use for example --until 30m or 2h, at most 24h.")), inv.json)
		}
	}
	report := withOrchStore(ctx, root, func(store orchStore, now uint64) output.Report {
		ids, actor, failure := app.orchWritePair(ctx, root, store, inv)
		if failure != nil {
			return failure
		}
		if ids[0] == ids[1] {
			return bindingFailure("ORCH_INPUT_INVALID", "Nothing changed: choose two different agents.", 1)
		}
		until := now + duration
		if duration == 0 {
			var problem *core.RequestFailure
			until, problem = orchestration.DefaultRouteAllowUntil(ctx, store, ids[0], now)
			if problem != nil {
				return bindingFailure(problem.Code, problem.Message, problem.Status)
			}
		}
		mutation := orchestration.RouteAllow{Kind: "route.allow", FromID: ids[0], ToID: ids[1], UntilMs: until, ActorID: actor}
		preview, problem := orchestration.PreviewRouteAllow(ctx, store, mutation, now)
		if problem != nil {
			return bindingFailure(problem.Code, problem.Message, problem.Status)
		}
		approved := inv.has("yes")
		if !inv.json {
			line := inv.operands[0] + " may message " + inv.operands[1] + " until " + orchTime(preview.After, until) + ", also when a plan does not allow it."
			if err := writeOrchLine(stdout, line); err != nil {
				return bindingFailure("OUTPUT_ERROR", "Could not print orchestration preview.", 1)
			}
			if !approved {
				var err error
				approved, err = askOrchWriteConsent(app.stdin, stderr, "Save this orchestration change", "Not saved.")
				if err != nil {
					return bindingFailure("OUTPUT_ERROR", "Could not read orchestration consent.", 1)
				}
			}
		}
		result := routeAllowReport{preview: preview}
		if approved {
			applied, problem := orchestration.ApplyRouteAllow(ctx, store, mutation, preview.Approval(), func() uint64 { return uint64(time.Now().UnixMilli()) })
			if problem != nil {
				return bindingFailure(problem.Code, problem.Message, problem.Status)
			}
			result.result = &applied
		}
		return result
	})
	return publish(stdout, stderr, report, inv.json)
}
