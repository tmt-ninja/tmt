package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// heldStarts looks at every member that a restore is about to start, before it
// opens anything. A person is asked once, for all members whose start would
// miss an option. The answer is the members that do not start: the restore
// names each one with its command, and starts the others.
func (app application) heldStarts(ctx context.Context, root home.Root, inv invocation, members []workspace.SourceMember, stderr io.Writer) map[core.IdentityID]bool {
	if app.held != nil {
		return app.held
	}
	held := make(map[core.IdentityID]bool)
	if _, err := os.Stat(root.Database); app.store == nil && errors.Is(err, fs.ErrNotExist) {
		return held // A restore creates no store.
	}
	providers, failure := readLaunchProviders(root)
	if failure != nil {
		return held // Each start says this itself, and starts nothing.
	}
	app.providers = providers
	_ = app.withLaunchStore(ctx, root, func(store ports.Store) *output.Failure {
		var asked []openStart
		for _, member := range members {
			start, open := app.openStart(ctx, root, store, core.IdentityID(member.ID), inv.has("fresh"))
			if !open {
				continue
			}
			held[start.id] = true
			if start.lasting {
				asked = append(asked, start)
			}
		}
		if inv.json || len(asked) == 0 || !app.caller.isPerson(ctx) || !app.askMissingForAll(asked, stderr) {
			return nil
		}
		var agreed []core.IdentityID
		if err := store.Write(ctx, func(tx ports.StoreTx) error {
			for _, start := range asked {
				if ok, err := start.read.agree(ctx, tx, start.driver, start.missing.digest()); err != nil {
					return err
				} else if ok {
					agreed = append(agreed, start.id)
				}
			}
			return nil
		}); err != nil {
			return startOptionsUnavailable()
		}
		for _, id := range agreed {
			delete(held, id)
		}
		return nil
	})
	return held
}

// openStart is a member's start that waits for a person's agreement.
type openStart struct {
	id      core.IdentityID
	driver  core.DriverName
	name    string
	read    recordedStart
	missing missingOptions
	lasting bool
}

func (app application) openStart(ctx context.Context, root home.Root, store ports.Store, id core.IdentityID, fresh bool) (openStart, bool) {
	name := string(id)
	snapshot, failure := readResumeSnapshot(ctx, store, identitySelection{explicit: &name}, false)
	if failure != nil {
		return openStart{}, false
	}
	driver := freshDriver(snapshot)
	if driver == nil || !freshRelaunchable(*driver) || !fresh && snapshot.Selected == nil {
		return openStart{}, false
	}
	// The start itself knows its folder, as for a restart.
	start := memberStart{id: id, driver: *driver, profile: snapshot.Profile(), dir: string(os.PathSeparator)}
	compared, failure := app.compareStartOptions(ctx, root, store, start)
	if failure != nil || !compared.open(start) {
		return openStart{}, false
	}
	if binding := snapshot.PriorBinding; binding != nil && binding.Session.RuntimeState == "running" {
		if runs, err := app.observeWorkspaceRestoreBinding(ctx, root, snapshot.Identity, *binding); err == nil && runs {
			return openStart{}, false
		}
	}
	return openStart{id: id, driver: *driver, name: string(snapshot.Identity.Name), read: compared.read, missing: compared.missing, lasting: compared.lasting()}, true
}

// askMissingForAll shows the members that would miss the same in one line.
func (app application) askMissingForAll(starts []openStart, stderr io.Writer) bool {
	diagnostic, ok := stderr.(*os.File)
	if app.stdin == nil || !ok || clistyle.DetectInteraction(false, app.stdin, nil, diagnostic).Prompt() != clistyle.Interactive {
		return false
	}
	if _, err := io.WriteString(stderr, missingForAllText(starts)); err != nil {
		return false
	}
	if askYesOrNo(app.stdin, stderr, fmt.Sprintf("Start %s like this? The others start anyway.", counted(len(starts), "member", "members"))) {
		return true
	}
	if app.declined != nil {
		for _, start := range starts {
			*app.declined = append(*app.declined, clistyle.Escape(start.name))
		}
		slices.Sort(*app.declined)
	}
	return false
}

// declinedRestore ends a restore with the members that a person did not want
// to start, and the one command that brings back all of them.
type declinedRestore struct {
	output.Report
	names []string
}

func (r declinedRestore) Human(w io.Writer) error {
	if err := r.Report.Human(w); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "Not started, as you answered no: %s. To start %s after all, run %s workspace restore and answer y.\n",
		strings.Join(r.names, ", "), map[bool]string{true: "it", false: "all of them"}[len(r.names) == 1], flavor.Binary)
	return err
}

func missingForAllText(starts []openStart) string {
	var texts []string
	names := make(map[string][]string)
	for _, start := range starts {
		text := start.missing.shown()
		if len(names[text]) == 0 {
			texts = append(texts, text)
		}
		names[text] = append(names[text], clistyle.Escape(start.name))
	}
	var question strings.Builder
	question.WriteString("Not every start option is known for:\n")
	for _, text := range texts {
		slices.Sort(names[text])
		fmt.Fprintf(&question, "  %s: %s\n", strings.Join(names[text], ", "), text)
	}
	return question.String()
}

// learnRunningOptions reads the start options of every member that runs and
// has none recorded, as an older release did not keep them. What cannot be
// read stays not known.
func learnRunningOptions(ctx context.Context, root home.Root, store ports.Store) {
	var bindings []core.Binding
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		bindings, err = tx.Bindings().List()
		return err
	}); err != nil {
		return
	}
	for _, binding := range bindings {
		if ctx.Err() != nil {
			return
		}
		if binding.Session.Runtime == nil || binding.Session.RuntimeState == "ended" {
			continue
		}
		learnOptionsOf(ctx, root, store, binding.IdentityID)
	}
}

// learnStartedOptions reads them when a session starts that TMT did not start
// itself, or through a program that starts the tool, within the hook's time.
func learnStartedOptions(ctx context.Context, root home.Root, id core.IdentityID, deadline time.Time) {
	ctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()
	store, err := storage.Open(ctx, root)
	if err != nil {
		return
	}
	defer store.Close()
	learnOptionsOf(ctx, root, store, id)
}

func learnOptionsOf(ctx context.Context, root home.Root, store ports.Store, id core.IdentityID) {
	if read, err := readRecordedStart(ctx, store, id, ""); err == nil && read.identity != nil {
		_ = learnStartOptions(ctx, root, store, &read)
	}
}

// learnAfterUpgrade does it at once, as not every home has a clock.
func learnAfterUpgrade(ctx context.Context, root home.Root) {
	if _, err := os.Stat(root.Database); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	store, err := storage.Open(ctx, root)
	if err != nil {
		return // The next use of the store says why.
	}
	defer store.Close()
	learnRunningOptions(ctx, root, store)
}
