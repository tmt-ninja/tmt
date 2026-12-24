package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Claude finds a conversation only from the folder it began in. So TMT starts
// the agent there, and not where the person stands. The folder comes from the
// member's record, and counts only when Claude keeps this conversation with it.

// conversationFolder is what is known about the folder of an exact resume.
type conversationFolder struct {
	// path is the folder to start in, or "" to start in the current one.
	path string
	// elsewhere: Claude does not keep the conversation with the current folder,
	// and it is not known which one it is.
	elsewhere bool
}

// findConversationFolder looks from the folder here, or from nowhere when it is
// "". It refuses when the conversation's folder is known and cannot be used.
func (app application) findConversationFolder(ctx context.Context, root home.Root, store ports.Store, snapshot *core.ResumeSnapshot, here string,
) (found conversationFolder, _ *output.Failure) {
	session := snapshot.Selected
	if session == nil || session.Driver != core.DriverClaude || snapshot.Identity.ID == "" {
		return found, nil
	}
	if preset := snapshot.ReplayPreset; preset != nil && filepath.Base(preset.Executable) != string(session.Driver) {
		return found, nil // A wrapper can keep its conversations in another place.
	}
	lookup := app.caller.lookup
	if lookup == nil {
		lookup = invoke.LookupEnv
	}
	lookup = providerProbeLookup(lookup, resumeProbeEntries(root, snapshot, app.providers, lookup))
	holds := func(folder string) runtime.SessionPresence {
		return runtime.SessionFolder(ctx, session.Driver, session.ProviderSession, folder, lookup)
	}
	if here != "" {
		current := holds(here)
		if current == runtime.SessionPresent {
			return found, nil
		}
		found.elsewhere = current == runtime.SessionMissing
	}
	var record core.StartOptionsRecord
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		record, err = tx.Bindings().ReadStartOptions(snapshot.Identity.ID, session.Driver)
		return err
	}); err != nil {
		return found, startOptionsUnavailable()
	}
	if record.Options == nil || record.Options.Folder == "" || holds(record.Options.Folder) != runtime.SessionPresent {
		return found, nil
	}
	folder := record.Options.Folder
	// Only a folder that can be entered has an entry of its own to look at.
	if info, err := os.Stat(folder + string(filepath.Separator) + "."); err != nil || !info.IsDir() {
		return found, folderUnusable(snapshot.Identity.Name, folder)
	}
	return conversationFolder{path: folder}, nil
}

func folderUnusable(name core.Name, folder string) *output.Failure {
	failure := bindingFailure("RESUME_UNAVAILABLE", fmt.Sprintf(
		"%s was not started and nothing was stopped: Claude finds its conversation only from the folder %s, which is missing or cannot be entered.",
		name, core.CommandWord(folder)), 1)
	failure.Reason = "folder_unusable"
	failure.Suggestion = "Bring that folder back, then run: " + resumeCommand(name)
	return failure
}

// exactConversation is the conversation that a start with this tool opens
// again, or nil when it begins a new one.
func exactConversation(ctx context.Context, store ports.Store, snapshot *core.ResumeSnapshot, driver core.DriverName) (*core.ResumeSnapshot, error) {
	if snapshot.Selected != nil && snapshot.Selected.Driver == driver {
		return snapshot, nil
	}
	if !driver.HasNativeResumeRuntime() || snapshot.Identity.ID == "" {
		return nil, nil
	}
	var choice *core.ResumeSnapshot
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		choice, err = tx.Bindings().ReadResumeDriver(snapshot.Identity.ID, driver)
		return err
	})
	if err != nil || choice == nil || choice.Selected == nil {
		return nil, err
	}
	return choice, nil
}

func startsInText(name core.Name, folder string) string {
	return fmt.Sprintf("%s: %s starts in its own folder %s, where Claude keeps its conversation.", flavor.Binary, name, core.CommandWord(folder))
}

// enter moves this launcher into the folder, so that the agent, its terminal
// and a workspace save all have the same one.
func (f conversationFolder) enter(command *ports.ProcessSpec) error {
	if f.path == "" {
		return nil
	}
	if err := os.Chdir(f.path); err != nil {
		return err
	}
	command.Dir = f.path
	if command.Env != nil {
		command.Env = invoke.OverlayEnv(command.Env, []string{"PWD=" + f.path})
	}
	return os.Setenv("PWD", f.path)
}
