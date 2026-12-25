package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// freshOnScreen is how many members the screen names one by one.
const freshOnScreen = 8

// tellFresh says, before a restore starts anybody, who begins a new
// conversation and how to go back to the one before. It answers the file that
// holds the commands, nil when there are none.
func (app application) tellFresh(ctx context.Context, root home.Root, inv invocation, members []workspace.SourceMember, stderr io.Writer) *string {
	if !inv.has("fresh") {
		return nil
	}
	if _, err := os.Stat(root.Database); err != nil {
		return nil // A restore creates no store, and nobody starts without one.
	}
	var names []string
	var left []workspace.EarlierConversation
	commands := make(map[string]string)
	_ = app.withLaunchStore(ctx, root, func(store ports.Store) *output.Failure {
		seen := make(map[string]bool)
		for _, member := range members {
			if seen[member.ID] || app.held[core.IdentityID(member.ID)] ||
				!member.StartsAnew(ctx, root, func(ctx context.Context, identity core.Identity, binding core.Binding) (bool, error) {
					return app.observeWorkspaceRestoreBinding(ctx, root, identity, binding)
				}) {
				continue
			}
			seen[member.ID] = true
			id := member.ID
			snapshot, failure := readResumeSnapshot(ctx, store, identitySelection{explicit: &id}, false)
			if failure != nil {
				continue
			}
			if driver := freshDriver(snapshot); driver == nil || !freshRelaunchable(*driver) {
				continue // Its start refuses, and says so.
			}
			name := string(snapshot.Identity.Name)
			names = append(names, name)
			if command, known := app.earlierCommand(ctx, root, store, snapshot, member.Folder); known {
				commands[name] = command
				left = append(left, workspace.EarlierConversation{Name: name, Command: command})
			}
		}
		return nil
	})
	if len(names) == 0 {
		return nil
	}
	var kept *string
	if len(left) > 0 {
		if path, err := workspace.KeepEarlierConversations(root, left); err == nil {
			kept = &path
		}
	}
	if !inv.json {
		_, _ = io.WriteString(stderr, freshText(names, commands, kept))
	}
	return kept
}

func freshText(names []string, commands map[string]string, kept *string) string {
	var text strings.Builder
	fmt.Fprintf(&text, "%s in a new conversation. Members that run stay as they are.\n", counted(len(names), "member starts", "members start"))
	if len(commands) > 0 {
		fmt.Fprintf(&text, "The earlier conversations are not lost. To go back to one, stop the member (%s stop <name>), then run its command", flavor.Binary)
		if len(names) > freshOnScreen && kept != nil {
			fmt.Fprintf(&text, " from %s", *kept)
		}
		text.WriteString(".\n")
	}
	var unknown []string
	for _, name := range names {
		command, known := commands[name]
		switch {
		case !known:
			unknown = append(unknown, clistyle.Escape(name))
		case len(names) <= freshOnScreen || kept == nil:
			fmt.Fprintf(&text, "  %s: %s\n", clistyle.Escape(name), command)
		}
	}
	if len(unknown) > 0 {
		fmt.Fprintf(&text, "No earlier conversation is known for: %s\n", strings.Join(unknown, ", "))
	}
	return text.String()
}

// earlierCommand opens the remembered conversation with the options that the
// member's own resume would give.
func (app application) earlierCommand(ctx context.Context, root home.Root, store ports.Store, snapshot *core.ResumeSnapshot, folder *string) (string, bool) {
	session := snapshot.Selected
	if session == nil || !drivers.ExactSession(session.ProviderSession) {
		return "", false
	}
	dir := string(os.PathSeparator)
	if folder != nil {
		dir = *folder
	}
	compared, failure := app.compareStartOptions(ctx, root, store, memberStart{id: snapshot.Identity.ID, driver: session.Driver, profile: snapshot.Profile(), dir: dir})
	if failure != nil {
		return "", false
	}
	model, effort := resumeSettings(invocation{}, snapshot, string(session.Driver))
	args, err := conversationArguments(session.Driver, session.ProviderSession, model, effort)
	if err != nil {
		return "", false
	}
	args, ok := compared.plan.give(dir, args)
	if !ok {
		return "", false
	}
	words := []string{flavor.Binary, "run"}
	if profile := snapshot.Profile(); profile != "" {
		words = append(words, "--profile", profile)
	}
	words = append(append(words, "--", string(snapshot.Identity.Name), string(session.Driver)), args...)
	command := shownWords(words)
	if folder != nil {
		command = "cd " + core.CommandWord(dir) + " && " + command
	}
	return command, true
}

// conversationArguments are the words with which a person opens a conversation.
func conversationArguments(driver core.DriverName, session, model, effort string) ([]string, error) {
	var args []string
	setting := func(flag, value string) {
		if value != "" {
			args = append(args, flag, value)
		}
	}
	switch driver {
	case core.DriverClaude:
		args = []string{"--resume", session}
		setting("--model", model)
		setting("--effort", effort)
	case core.DriverCodex:
		args = []string{"resume"}
		setting("-m", model)
		if effort != "" {
			quoted, err := output.Marshal(effort)
			if err != nil {
				return nil, err
			}
			setting("-c", "model_reasoning_effort="+string(quoted))
		}
		args = append(args, session)
	case core.DriverAgy:
		args = agy.WithLaunchModel([]string{"--conversation", session}, model)
	case "pi":
		args = []string{"--session", session}
		setting("--model", model)
		setting("--thinking", effort)
	default:
		return nil, errors.New("no command opens a conversation of this tool")
	}
	return args, nil
}
