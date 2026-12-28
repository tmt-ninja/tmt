package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func withIdentityStore(ctx context.Context, root home.Root, store ports.Store, unavailable *output.Failure, run func(ports.Store) output.Report) output.Report {
	return withIdentityStoreError(ctx, root, store, func(err error) *output.Failure { return storeOpenFailure(err, unavailable) }, run)
}

func withIdentityStoreError(ctx context.Context, root home.Root, store ports.Store, unavailable func(error) *output.Failure, run func(ports.Store) output.Report) (report output.Report) {
	if store != nil {
		return run(store)
	}
	opened, err := storage.Open(ctx, root)
	if err != nil {
		return updateFailure(err, unavailable(err))
	}
	defer func() {
		if err := opened.Close(); err != nil {
			if _, failed := report.(*output.Failure); !failed {
				report = bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1)
			}
		}
	}()
	return run(opened)
}

func identityStorageNotWritable(root home.Root, effect string) *output.Failure {
	return commandStorageNotWritable(root, "", effect, nil)
}

func commandStorageNotWritable(root home.Root, command, effect string, managed func() bool) *output.Failure {
	if refusal, refused := codex.StorageRefusal(invoke.LookupEnv, root.Dir, command, managed); refused {
		failure := (&output.Failure{Code: "STORAGE_NOT_WRITABLE", Status: 1}).WithRuntimeRefusal(refusal)
		failure.Message = refusal.Why
		return failure
	}
	return bindingFailure("STORAGE_NOT_WRITABLE", fmt.Sprintf(
		"TMT cannot write its data directory %s. An agent sandbox may be blocking it: use the provider's escalation for the next authorized command. %s", root.Dir, effect), 1)
}

func storageAccessFailure(root home.Root, err error, effect string, fallback *output.Failure) *output.Failure {
	if storage.IsNotWritable(err) {
		return identityStorageNotWritable(root, effect)
	}
	return storeOpenFailure(err, fallback)
}

// requestStorageFailure is for an error of a request's own state in an open store.
func requestStorageFailure(root home.Root, err error, effect string, fallback *output.Failure) *output.Failure {
	if storage.IsNotWritable(err) {
		return identityStorageNotWritable(root, effect)
	}
	return updateFailure(err, fallback)
}

// storeOpenFailure says why a store did not open or refused a write, so that a person knows what to do.
// The code and the exit status stay those of the command.
func storeOpenFailure(err error, fallback *output.Failure) *output.Failure {
	if _, ok := storage.UpdateProblem(err); ok {
		return updateFailure(err, fallback)
	}
	failure := *fallback
	cause, locked := storage.Problem(err)
	failure.Message += " " + cause
	if locked && failure.Suggestion == "" {
		failure.Suggestion = "Run the same command again. If the store stays locked, type fg in the terminal where a command or an agent was stopped."
	}
	return &failure
}

// updateFailure says it when a store did not open because of its version, or
// refused because another process holds it.
func updateFailure(err error, fallback *output.Failure) *output.Failure {
	message, ok := storage.UpdateProblem(err)
	if !ok {
		if storage.IsBusy(err) {
			return storeOpenFailure(err, fallback)
		}
		return fallback
	}
	failure := *fallback
	failure.Message = message
	return &failure
}

func identityOperationFailure() *output.Failure {
	return bindingFailure("IDENTITY_ERROR", "Could not complete the identity operation.", 1)
}

func (app application) presentIdentity(ctx context.Context, root home.Root, stdout, stderr io.Writer, inv invocation) int {
	report := app.runIdentity(ctx, root, inv)
	status := app.presentBinding(ctx, root, stdout, stderr, report, inv.json)
	created, ok := report.(identityCreatedReport)
	if status == 0 && !inv.json && ok && created.created && !strings.EqualFold(os.Getenv("TMT_HINTS"), "off") {
		command := flavor.Binary + " x listen --identity=" + core.CommandWord(string(created.identity.Name))
		_ = clistyle.WriteHint(stderr, outputTerminal(stderr), "receive work for this saved identity with "+command)
	}
	return status
}

func (app application) runIdentity(ctx context.Context, root home.Root, inv invocation) output.Report {
	// The parser refuses a missing subcommand (clap MissingSubcommand).
	switch inv.path[1] {
	case "mv":
		inv.path = []string{"mv"}
		return app.runBinding(ctx, root, inv)
	case "meta":
		return app.runMetadata(ctx, root, inv)
	case "status":
		return app.runIdentityStatus(ctx, root, inv)
	}
	var selection identitySelection
	if inv.path[1] == "show" && !inv.has("expect-name") {
		if len(inv.operands) == 1 {
			selection.explicit = &inv.operands[0]
		} else {
			var failed *output.Failure
			selection, failed = app.caller.selectIdentity(ctx, inv)
			if failed != nil {
				return identityShowFailure(failed)
			}
		}
	}
	var targets core.HostTargets
	if inv.path[1] == "create" || selection.explicit != nil {
		targets = host.ReadExternalApprovals(root).Targets()
	}
	return withIdentityStoreError(ctx, root, app.store, func(err error) *output.Failure {
		return storageAccessFailure(root, err, "No identity was changed.", identityOperationFailure())
	}, func(store ports.Store) output.Report {
		app.store = store
		switch inv.path[1] {
		case "create":
			return createIdentity(ctx, store, inv.operands[0], targets)
		case "show":
			if inv.has("expect-name") {
				return app.showPinnedIdentity(ctx, root, inv.operands[0], inv.options["expect-name"])
			}
			return app.showIdentity(ctx, selection, targets)
		case "ls":
			filters, failed := metadataFilters(inv)
			if failed != nil {
				return failed
			}
			var rows []core.Identity
			err := store.Read(ctx, func(tx ports.StoreTx) error {
				var err error
				if len(filters) > 0 {
					rows, err = tx.Identities().ListMatchingMetadata(filters)
				} else {
					rows, err = tx.Identities().List()
				}
				return err
			})
			if err != nil {
				return metadataFailure(err)
			}
			return identityListReport(rows)
		default:
			return talkUsage("An identity subcommand is required.")
		}
	})
}

func identityShowFailure(failure *output.Failure) *output.Failure {
	if failure.Code == "IDENTITY_REQUIRED" {
		return bindingFailure("IDENTITY_REQUIRED", "An identity is required; use identity show <name> or run from a verified bound pane.", 1)
	}
	if failure.Code == "IDENTITY_ERROR" {
		return identityOperationFailure()
	}
	return failure
}

func (app application) showIdentity(ctx context.Context, selected identitySelection, targets core.HostTargets) output.Report {
	var member *core.Identity
	var display *core.RuntimeDisplay
	var learning *core.SessionLearningDisplay
	err := reconciled(app.store, selected).Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if selected.explicit != nil {
			member, err = targets.ResolveIdentity(tx.Identities(), *selected.explicit)
		} else {
			member, err = verifiedCaller(tx, selected.claim, selected.probe)
		}
		if err != nil || member == nil {
			return err
		}
		display, err = tx.Bindings().ReadRuntimeDisplay(member.ID)
		if err != nil {
			return err
		}
		binding, err := tx.Bindings().FindByIdentity(member.ID)
		if err != nil {
			return err
		}
		learning, err = readBindingLearning(tx.Bindings(), binding, uint64(wallClock{}.NowMs()))
		return err
	})
	if err != nil {
		failure := bindingRejected(err)
		if selected.explicit != nil && failure.Code == "INVALID_NAME" {
			return failure
		}
		return identityOperationFailure()
	}
	if member == nil {
		if selected.explicit == nil {
			return identityShowFailure(identityRequired())
		}
		return identityMissing(*selected.explicit)
	}
	return identityDetailReport{identity: *member, resume: bindingResumeJSON(display), learning: projectBindingLearning(learning, *member, display)}
}

func createIdentity(ctx context.Context, store ports.Store, raw string, targets core.HostTargets) output.Report {
	name, err := targets.ValidateName(raw)
	if err != nil {
		return bindingRejected(err)
	}
	var report identityCreatedReport
	err = store.Write(ctx, func(tx ports.StoreTx) error {
		repo := tx.Identities()
		current, err := repo.FindByCanonicalName(name.CanonicalName())
		if err != nil {
			return err
		}
		now := uint64(wallClock{}.NowMs())
		switch {
		case current == nil:
			report.identity = core.Identity{ID: core.IdentityID(talkUUID()), Name: name.DisplayName(), CanonicalName: name.CanonicalName(), Lifetime: core.LifetimeSaved}
			report.created = true
			return repo.Insert(report.identity, now)
		case current.Lifetime == core.LifetimeTemporary:
			if err := repo.Promote(current.ID, now); err != nil {
				return err
			}
			current.Lifetime = core.LifetimeSaved
		}
		report.identity = *current
		return nil
	})
	if err != nil {
		return identityOperationFailure()
	}
	return report
}

func readPinnedIdentity(records ports.IdentityRepo, id core.IdentityID, expected string) (*core.Identity, error) {
	identity, err := records.FindByID(id)
	if err != nil {
		return nil, err
	}
	if identity == nil {
		retired, err := records.IsRetired(id)
		if err != nil {
			return nil, err
		}
		if retired {
			return nil, bindingFailure("IDENTITY_CHANGED", fmt.Sprintf("The identity %s has been retired.", id), 5)
		}
		return nil, identityMissing(string(id))
	}
	if identity.CanonicalName != core.NormalizeName(expected) {
		return nil, bindingFailure("IDENTITY_CHANGED", fmt.Sprintf("The identity %s is now named '%s', not '%s'.", id, identity.Name, expected), 5)
	}
	return identity, nil
}

func (app application) showPinnedIdentity(ctx context.Context, root home.Root, selector, expected string) output.Report {
	var entry bindingEntry
	var display *core.RuntimeDisplay
	var learning *core.SessionLearningDisplay
	err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		entry.identity, err = readPinnedIdentity(tx.Identities(), core.IdentityID(selector), expected)
		if err != nil {
			return err
		}
		entry.binding, err = tx.Bindings().FindByIdentity(entry.identity.ID)
		if err != nil {
			return err
		}
		display, err = tx.Bindings().ReadRuntimeDisplay(entry.identity.ID)
		if err != nil {
			return err
		}
		learning, err = readBindingLearning(tx.Bindings(), entry.binding, uint64(wallClock{}.NowMs()))
		return err
	})
	if err != nil {
		var failure *output.Failure
		if errors.As(err, &failure) {
			return failure
		}
		return identityOperationFailure()
	}
	cli := newBindingCLI(app.store, app.caller.lookup)
	cli.root = root
	return identityDetailReport{identity: *entry.identity, presence: cli.presence(ctx, entry).presence, resume: bindingResumeJSON(display), learning: projectBindingLearning(learning, *entry.identity, display)}
}

type identityCreatedReport struct {
	identity core.Identity
	created  bool
}

func (r identityCreatedReport) HumanStream() output.Stream { return output.Stdout }
func (r identityCreatedReport) ExitStatus() int            { return 0 }
func (r identityCreatedReport) JSON() any {
	return struct {
		Identity identityDocument `json:"identity"`
		Created  bool             `json:"created"`
	}{identityJSON(&r.identity), r.created}
}
func (r identityCreatedReport) Human(w io.Writer) error {
	if r.created {
		return success(w, fmt.Sprintf("Created saved identity '%s' (%s)", r.identity.Name, r.identity.ID))
	}
	_, err := fmt.Fprintf(w, "Saved identity '%s' already exists (%s)\n", clistyle.Escape(string(r.identity.Name)), r.identity.ID)
	return err
}

type identityDetailReport struct {
	identity core.Identity
	presence string
	resume   *bindingResumeDocument
	learning *bindingLearningDocument
}

func (r identityDetailReport) HumanStream() output.Stream { return output.Stdout }
func (r identityDetailReport) ExitStatus() int            { return 0 }
func (r identityDetailReport) JSON() any {
	type detail struct {
		identityDocument
		Presence string `json:"presence,omitempty"`
	}
	type session struct {
		Unbound  bool                     `json:"unbound"`
		Learning *bindingLearningDocument `json:"learning"`
	}
	var observed *session
	if r.learning != nil {
		observed = &session{Unbound: r.learning.unbound, Learning: r.learning}
	}
	return struct {
		Identity detail                 `json:"identity"`
		Resume   *bindingResumeDocument `json:"resume,omitempty"`
		Session  *session               `json:"session,omitempty"`
	}{detail{identityJSON(&r.identity), r.presence}, r.resume, observed}
}
func (r identityDetailReport) Human(w io.Writer) error {
	fields := []clistyle.DetailField{
		{Label: "lifetime", Value: string(r.identity.Lifetime)},
		{Label: "canonical", Value: r.identity.CanonicalName},
		{Label: "id", Value: string(r.identity.ID)},
	}
	if r.presence != "" {
		fields = append(fields, clistyle.DetailField{Label: "presence", Value: r.presence})
	}
	term := outputTerminal(w)
	if err := clistyle.WriteDetail(w, term, string(r.identity.Name), fields); err != nil {
		return err
	}
	return r.learning.writeWarning(w, term, "")
}

type identityListReport []core.Identity

func (r identityListReport) HumanStream() output.Stream { return output.Stdout }
func (r identityListReport) ExitStatus() int            { return 0 }
func (r identityListReport) JSON() any {
	rows := make([]identityDocument, 0, len(r))
	for _, identity := range r {
		rows = append(rows, identityJSON(&identity))
	}
	return struct {
		Identities []identityDocument `json:"identities"`
	}{rows}
}
func (r identityListReport) Human(w io.Writer) error {
	term := outputTerminal(w)
	if len(r) == 0 {
		if _, err := fmt.Fprintln(w, "No identities found."); err != nil {
			return err
		}
		return clistyle.WriteHint(w, term, flavor.Binary+" name <name>")
	}
	sorted := slices.Clone(r)
	slices.SortFunc(sorted, func(a, b core.Identity) int { return strings.Compare(a.CanonicalName, b.CanonicalName) })
	var sections []clistyle.ListSection
	for _, lifetime := range []core.Lifetime{core.LifetimeSaved, core.LifetimeTemporary} {
		rows := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnFixed)
		count := 0
		for _, identity := range sorted {
			if identity.Lifetime == lifetime {
				rows.AddRow(clistyle.Cell{Text: string(identity.Name)}, clistyle.Cell{Text: clistyle.ShortID(string(identity.ID)), Token: clistyle.TokenDim})
				count++
			}
		}
		if count > 0 {
			sections = append(sections, clistyle.ListSection{Title: string(lifetime), Count: &count, Rows: rows})
		}
	}
	return clistyle.WriteList(w, term, sections)
}
