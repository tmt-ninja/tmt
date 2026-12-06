package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func (app application) runAdapterCommand(ctx context.Context, args []string, stdout, stderr io.Writer) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	if args[0] == "api" {
		return app.runAPI(args[1:], stdout, stderr), true
	}
	if slices.Equal(args, []string{"help", "api"}) {
		return app.runAPI([]string{"--help"}, stdout, stderr), true
	}
	searchPath := os.Getenv("PATH")
	if name, asJSON := prefixedExtensionCandidate(args); name != "" {
		path, err := extcmd.Resolve(name, searchPath)
		if err != nil {
			return 0, false
		}
		if path == "" {
			return app.runMissingExtension(ctx, stdout, stderr, name, args, false, searchPath), true
		}
		failure := bindingFailure("USAGE_ERROR",
			fmt.Sprintf("Put options after the extension name: %s <name> [options].", flavor.Binary), 1)
		return publish(stdout, stderr, failure, asJSON), true
	}
	name, help := externalHelpCandidate(args)
	tail := args[1:]
	if help {
		tail = append(slices.Clip(args[2:]), "--help")
	} else {
		name = args[0]
		if grammar.child(name) != nil {
			return 0, false
		}
	}
	if !extcmd.ValidName(name) {
		return 0, false
	}
	path, err := extcmd.Resolve(name, searchPath)
	if err == nil && path == "" {
		return app.runMissingExtension(ctx, stdout, stderr, name, args, help, searchPath), true
	}
	asJSON := !help && slices.Contains(tail, "--json")
	if err == nil {
		root, failure := adapterRoot()
		if failure != nil {
			return publish(stdout, stderr, failure, asJSON), true
		}
		var failed func()
		if !help {
			failed = app.prepareExtensionWorkspaceMarker(ctx, root, name, tail)
		}
		err = extcmd.Execute(path, tail, root)
		if failed != nil {
			failed()
		}
		// Native extension_command.rs reports a failed exec as a plain
		// error line naming the executable, whatever the tail asked for.
		failure = &output.Failure{Code: "EXTENSION_EXEC_FAILED", Status: 1,
			Message: extcmd.ExecFailure(path, err)}
		return publish(stdout, stderr, failure, false), true
	}
	failure := &output.Failure{Code: "EXTENSION_EXEC_FAILED", Message: err.Error(), Status: 1}
	return publish(stdout, stderr, failure, asJSON), true
}

func missingOfficialExtension(name string) *output.Failure {
	failure := bindingFailure("EXTENSION_NOT_INSTALLED",
		fmt.Sprintf("%s %s needs the official extension %q, which is not installed.", flavor.Binary, name, name), 3)
	failure.Suggestion = fmt.Sprintf("%s extension install %s --yes", flavor.Binary, name)
	return failure
}

// The unresolved tail uses Core option arities, unlike the opaque installed tail.
func (app application) runMissingExtension(ctx context.Context, stdout, stderr io.Writer, name string, args []string, help bool, searchPath string) int {
	for _, product := range officialExtensions {
		if product.name == name {
			return app.runMissingOfficialExtension(ctx, name, args, help, stdout, stderr, defaultInstallPrefix)
		}
	}
	scan, _ := scanArguments(args)
	message := ""
	if help {
		_, err := publicPath(args[1:])
		message = err.Error()
	} else {
		message = missingExtensionUsage(name)
	}
	if name == "squad" || name == "sq" {
		message += fmt.Sprintf("\nrenamed to %s ops %s\n", flavor.Binary, name)
	}
	if !help {
		discovered, err := extcmd.Discover(searchPath)
		if err != nil {
			return publish(stdout, stderr, bindingFailure("USAGE_ERROR", err.Error(), 1), scan.json)
		}
		var names []string
		for _, candidate := range slices.Sorted(maps.Keys(discovered)) {
			if extcmd.ValidName(candidate) && grammar.child(candidate) == nil && candidate != "api" {
				names = append(names, candidate)
			}
		}
		if matches := similarSubcommands(name, names); len(matches) > 0 {
			message += "\nSimilar command: " + strings.Join(matches, ", ") + "\n"
		}
	}
	return publish(stdout, stderr, bindingFailure("USAGE_ERROR", message, 1), scan.json)
}

func missingExtensionUsage(name string) string {
	// The embedded native help lists visible Core commands in Clap's declaration
	// order, which is also its tie order for equally similar candidates.
	page := helpStyleCodes.Replace(helpPages[""])
	_, rows, _ := strings.Cut(page, "\nCommands:\n")
	rows, _, _ = strings.Cut(rows, "\n\n")
	var names []string
	for line := range strings.SplitSeq(rows, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		names = append(names, fields[0])
		if child := grammar.child(fields[0]); child != nil {
			names = append(names, child.aliases...)
			if child.visibleAlias != "" {
				names = append(names, child.visibleAlias)
			}
		}
	}
	matches := similarSubcommands(name, names)
	message := fmt.Sprintf("error: unrecognized subcommand '%s'\n", name)
	switch len(matches) {
	case 0:
	case 1:
		message += "\n  tip: a similar subcommand exists: '" + matches[0] + "'\n"
	default:
		message += "\n  tip: some similar subcommands exist: '" + strings.Join(matches, "', '") + "'\n"
	}
	return message + "\nUsage: " + flavor.Binary + " [OPTIONS] [COMMAND]\n"
}

// Clap retains every candidate above its Jaro threshold, in ascending score
// order, retaining input order on a tie.
func similarSubcommands(name string, names []string) []string {
	type match struct {
		name  string
		score float64
	}
	var matches []match
	text := []rune(name)
	for _, candidate := range names {
		if score := jaroSimilarity(text, []rune(candidate)); score > 0.7 {
			matches = append(matches, match{candidate, score})
		}
	}
	slices.SortStableFunc(matches, func(a, b match) int { return cmp.Compare(a.score, b.score) })
	ordered := make([]string, 0, len(matches))
	for _, candidate := range matches {
		ordered = append(ordered, candidate.name)
	}
	return ordered
}

// prefixedExtensionCandidate uses the root scanner's option boundaries so
// an option value is never interpreted as an executable name.
func prefixedExtensionCandidate(args []string) (string, bool) {
	if len(args) < 2 || !strings.HasPrefix(args[0], "-") {
		return "", false
	}
	scan, _ := scanArguments(args)
	if scan.rootExternalAt == 0 {
		return "", false
	}
	name := args[scan.rootExternalAt]
	if !extcmd.ValidName(name) {
		return "", false
	}
	return name, scan.rootExternalJSON
}

func externalHelpCandidate(args []string) (string, bool) {
	if len(args) < 2 || args[0] != "help" {
		return "", false
	}
	name := args[1]
	return name, grammar.child(name) == nil && extcmd.ValidName(name)
}

func (app application) prepareExtensionWorkspaceMarker(ctx context.Context, root home.Root, name string, args []string) func() {
	if app.caller.lookup == nil || app.tmux == nil {
		return nil
	}
	raw, _ := app.caller.lookup("TMUX")
	pane, _ := app.caller.lookup("TMUX_PANE")
	claim, ok := parseCallerClaim(raw, pane)
	if !ok {
		return nil
	}
	client, err := app.tmux()
	if err != nil {
		return nil
	}
	return workspace.PrepareDispatchMarker(ctx, root, claim.pane, os.Getpid(), name, args, client)
}

// defaultInstallPrefix is native native_install::default_install_prefix.
func defaultInstallPrefix() (string, error) {
	dir, present := invoke.LookupEnv("HOME")
	if !present {
		account, err := user.Current()
		if err != nil || account.HomeDir == "" {
			return "", errors.New("cannot determine the native installation home directory")
		}
		dir = account.HomeDir
	}
	return filepath.Abs(filepath.Join(dir, ".local"))
}
