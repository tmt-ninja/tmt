package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type talksReport struct{ view orchestration.TalksView }

func (r talksReport) JSON() any                  { return r.view }
func (r talksReport) HumanStream() output.Stream { return output.Stdout }
func (r talksReport) ExitStatus() int            { return 0 }

func (r talksReport) Human(w io.Writer) error {
	terminal := outputTerminal(w)
	if len(r.view.Pairs) == 0 {
		return clistyle.WriteHint(w, terminal, "No agent pair talked in the last hour.")
	}
	table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed)
	for _, pair := range r.view.Pairs {
		limit, last, state := "unlimited", "-", "✓ Open"
		if pair.Limit != nil {
			limit = strconv.FormatUint(uint64(*pair.Limit), 10)
		}
		if pair.LastAtMs != nil {
			last = journalStamp(*pair.LastAtMs)
		}
		if pair.State == "held" {
			state = fmt.Sprintf("◆ Held · needs a person (%d)", pair.HeldCount)
		}
		names := string(pair.Members[0].Name) + " ↔ " + string(pair.Members[1].Name)
		addOrchRow(table, names, fmt.Sprintf("%d/%s", pair.Count, limit), last, state)
	}
	return table.Write(w, terminal)
}

type routesReport struct{ view orchestration.RoutesView }

func (r routesReport) JSON() any                  { return r.view }
func (r routesReport) HumanStream() output.Stream { return output.Stdout }
func (r routesReport) ExitStatus() int            { return 0 }

func (r routesReport) Human(w io.Writer) error {
	table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnName, clistyle.ColumnFixed)
	for _, route := range r.view.Routes {
		verdict := "✓ Allowed"
		switch route.Verdict {
		case "blocked":
			verdict = "■ Blocked"
		case "needs_person":
			verdict = "◆ Needs a person"
		}
		addOrchRow(table, string(route.FromName), string(route.ToName), verdict)
	}
	return table.Write(w, outputTerminal(w))
}

func registerTalksGrammar(orch *commandSpec) {
	talks := orch.child("talks")
	talks.summary = "Read agent pairs with recent or held talk"
	talks.options = []string{"member", "limit", "after"}
	resume := talks.child("resume")
	resume.summary = "Preview releasing a pair's held requests and save only with consent"
	resume.operands = []operandSpec{required("member-name"), required("other-name")}
	resume.options = []string{"yes"}
	route := orch.child("route")
	route.summary = "Allow one route past its sending rule"
	allow := route.child("allow")
	allow.summary = "Preview allowing FROM to message TO and save only with consent"
	allow.operands = []operandSpec{required("from-name"), required("to-name")}
	allow.options = []string{"yes", "until"}
	options = append(options, optionSpec{name: "until", value: true, help: "Allow for a ms/s/m/h duration of at most 24 hours (default: until the restricting slot ends)"})
	routes := orch.child("routes")
	routes.summary = "Read the sending verdict for each ordered pair of members"
	routes.options = []string{"member", "limit", "after", "at"}
}

func orchTalkPage(inv invocation) (orchestration.TalkPageQuery, *output.Failure) {
	query := orchestration.TalkPageQuery{Limit: orchestration.TalkPageLimit}
	if inv.has("limit") {
		var failure *output.Failure
		query.Limit, failure = orchTalkLimit(inv.options["limit"])
		if failure != nil {
			return query, failure
		}
	}
	if inv.has("member") {
		member := inv.options["member"]
		query.MemberQuery = &member
	}
	if inv.has("after") {
		after := inv.options["after"]
		query.After = &after
	}
	if !query.Valid() {
		return query, bindingFailure("ORCH_INPUT_INVALID", "Not done: one of the values is not valid, such as a time, a date or a page. Add --help to the same command to see what each value takes.", 1)
	}
	return query, nil
}

func orchTalkLimit(value string) (uint16, *output.Failure) {
	n, err := strconv.ParseInt(value, 10, 64)
	var reason string
	switch {
	case value == "":
		reason = "cannot parse integer from empty string"
	case errors.Is(err, strconv.ErrRange) && strings.HasPrefix(value, "-"):
		reason = "number too small to fit in target type"
	case errors.Is(err, strconv.ErrRange):
		reason = "number too large to fit in target type"
	case err != nil:
		reason = "invalid digit found in string"
	case n < 1 || n > orchestration.TalkPageLimit:
		reason = fmt.Sprintf("%d is not in 1..=%d", n, orchestration.TalkPageLimit)
	default:
		return uint16(n), nil
	}
	return 0, bindingFailure("USAGE_ERROR", fmt.Sprintf("error: invalid value '%s' for '--limit <limit>': %s\n", value, reason), 1)
}

func runOrchTalks(ctx context.Context, root home.Root, inv invocation) output.Report {
	query, failure := orchTalkPage(inv)
	if failure != nil {
		return failure
	}
	return withOrchStore(ctx, root, func(store orchStore, now uint64) output.Report {
		view, failure := orchestration.ReadTalks(ctx, store, query, now)
		if failure != nil {
			return bindingFailure(failure.Code, failure.Message, failure.Status)
		}
		return talksReport{view: view}
	})
}

func runOrchRoutes(ctx context.Context, root home.Root, inv invocation) output.Report {
	page, failure := orchTalkPage(inv)
	if failure != nil {
		return failure
	}
	query := orchestration.RoutesQuery{TalkPageQuery: page}
	if inv.has("at") {
		at := inv.options["at"]
		query.LocalAt = &at
	}
	return withOrchStore(ctx, root, func(store orchStore, now uint64) output.Report {
		view, failure := orchestration.ReadRoutes(ctx, store, query, now)
		if failure != nil {
			return bindingFailure(failure.Code, failure.Message, failure.Status)
		}
		return routesReport{view: view}
	})
}

type talkResumeReport struct {
	preview orchestration.TalkResumePreview
	result  *orchestration.TalkResumeResult
}

func (r talkResumeReport) JSON() any {
	if r.result != nil {
		return *r.result
	}
	return r.preview
}

func (r talkResumeReport) HumanStream() output.Stream { return output.Stdout }
func (r talkResumeReport) ExitStatus() int            { return 0 }

func (r talkResumeReport) Human(w io.Writer) error {
	if r.result == nil {
		return nil // The preview is printed before asking for consent.
	}
	// Changed counts released requests; the limit starts again in any case.
	return writeSaved(w, true, "")
}

func (app application) runOrchTalkResume(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	report := withOrchStore(ctx, root, func(store orchStore, now uint64) output.Report {
		ids, actor, failure := app.orchWritePair(ctx, root, store, inv)
		if failure != nil {
			return failure
		}
		mutation := orchestration.TalkResume{AID: ids[0], BID: ids[1], ActorID: actor}
		preview, problem := orchestration.PreviewTalkResume(ctx, store, mutation, now)
		if problem != nil {
			return bindingFailure(problem.Code, problem.Message, problem.Status)
		}
		approved := inv.has("yes")
		if !inv.json {
			line := "No message between " + inv.operands[0] + " and " + inv.operands[1] + " waits. Their talk limit starts again."
			if preview.Releases != 0 {
				line = "Messages between " + inv.operands[0] + " and " + inv.operands[1] + " that go out now: " +
					strconv.Itoa(preview.Releases) + ". Their talk limit starts again."
			}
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
		result := talkResumeReport{preview: preview}
		if approved {
			applied, problem := orchestration.ApplyTalkResume(ctx, store, mutation, preview.Approval(), uint64(time.Now().UnixMilli()))
			if problem != nil {
				return bindingFailure(problem.Code, problem.Message, problem.Status)
			}
			result.result = &applied
		}
		return result
	})
	return publish(stdout, stderr, report, inv.json)
}

// orchActor is the agent that asks for a lead's change, or nil for the user: a
// terminal without a claimed caller, or a pane that carries the recorded user's
// identity. An attributed caller must be verified.
func (app application) orchActor(ctx context.Context, root home.Root, store ports.Store) (*core.IdentityID, *output.Failure) {
	app.store = store
	actor, _, failure := app.talkOriginator(ctx, nil, false)
	if failure != nil || actor.IdentityID == nil {
		return nil, failure
	}
	setting, err := configuredUserNameResolver(root)()
	if err != nil {
		return nil, bindingFailure("CONFIG_ERROR", "Could not read the user's name from the settings. Nothing was changed.", 1)
	}
	person, err := api.ReadConfiguredPerson(ctx, store, setting)
	if err != nil {
		return nil, bindingFailure("ORCH_STORAGE_UNAVAILABLE", "Could not read orchestration storage.", 1)
	}
	if person != nil && person.ID == *actor.IdentityID {
		return nil, nil
	}
	return actor.IdentityID, nil
}

func (app application) orchWritePair(ctx context.Context, root home.Root, store ports.Store, inv invocation) ([2]core.IdentityID, *core.IdentityID, *output.Failure) {
	var ids [2]core.IdentityID
	actor, failure := app.orchActor(ctx, root, store)
	if failure != nil {
		return ids, nil, failure
	}
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		for i := range ids {
			member, err := resolveSelectedIdentity(tx, identitySelection{explicit: &inv.operands[i]})
			if err != nil {
				return err
			}
			ids[i] = member.ID
		}
		return nil
	})
	if err != nil {
		var typed *output.Failure
		if errors.As(err, &typed) {
			return ids, nil, typed
		}
		return ids, nil, bindingFailure("ORCH_STORAGE_UNAVAILABLE", "Could not read orchestration storage.", 1)
	}
	return ids, actor, nil
}
