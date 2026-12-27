package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// templateHost opens panes with the host's own launch template
// (contracts/driver-protocol-v1.md#launch-templates).
type templateHost struct {
	name   string
	launch []string
	// socket is the tmux server to open in; an external driver selects its own.
	socket string
	root   home.Root
}

const (
	openPaneWithin   = 15 * time.Second
	openPaneMaxBytes = 4 * 1024
)

func (h templateHost) Observe(ctx context.Context) (core.ProcessIncarnation, map[string]bool, bool, error) {
	if h.name == "tmux" {
		live, err := h.LiveTmux(ctx)
		if err != nil {
			return core.ProcessIncarnation{}, nil, false, err
		}
		return live.Process(), live.LivePanes(), true, nil
	}
	seen, err := host.DiscoverExternal(ctx, h.root, process.Runner{}, h.name, "", "")
	if err != nil {
		return core.ProcessIncarnation{}, nil, false, fmt.Errorf("%s did not answer: %w", h.name, err)
	}
	if seen.Source != "ok" {
		return core.ProcessIncarnation{}, nil, false, fmt.Errorf("%s is not running; start it, then run this command again", h.name)
	}
	panes := make(map[string]bool, len(seen.Candidates))
	for _, pane := range seen.Candidates {
		panes[pane.ID] = true
	}
	return seen.Server, panes, !seen.Truncated, nil
}

// LiveTmux reads the tmux server to open in, which may not run yet.
func (h templateHost) LiveTmux(ctx context.Context) (*tmux.WorkspaceRestoreHost, error) {
	client, err := newTmuxClient()
	if err != nil {
		return nil, err
	}
	live, err := client.BeginWorkspaceRestore(ctx, h.socket)
	if err == nil {
		_, err = live.RestoreSessions(ctx)
	}
	return live, err
}

func (h templateHost) Open(ctx context.Context, session, directory, command string) (string, error) {
	if h.name == "tmux" {
		// tmux rewrites these two, and the template would then miss the session.
		session = strings.NewReplacer(".", "_", ":", "_").Replace(session)
	}
	argv := make([]string, len(h.launch))
	for i, word := range h.launch {
		switch word {
		case "{session}":
			word = session
		case "{command}":
			word = command
		}
		argv[i] = word
	}
	program, err := exec.LookPath(argv[0])
	if err != nil {
		return "", err
	}
	if program, err = filepath.Abs(program); err != nil {
		return "", err
	}
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, "PWD=") || h.socket != "" && strings.HasPrefix(entry, "TMUX")
	})
	env = append(env, "PWD="+directory)
	if h.socket != "" {
		env = append(env, "TMUX="+h.socket+",0,0")
	}
	result, err := (process.Runner{}).Run(ctx, ports.ProcessSpec{Path: program, Args: argv[1:], Dir: directory, Env: env,
		Timeout: openPaneWithin, MaxOut: openPaneMaxBytes})
	if err != nil {
		return "", err
	}
	pane := strings.TrimSpace(string(result.Stdout))
	if result.ExitCode != 0 || pane == "" || strings.ContainsAny(pane, " \t\r\n") {
		reason := strings.TrimSpace(strings.ToValidUTF8(string(result.Stderr), "\uFFFD"))
		if reason == "" {
			reason = fmt.Sprintf("%s answered no pane (exit %d)", h.name, result.ExitCode)
		}
		return "", errors.New(reason)
	}
	return pane, nil
}

// SameServer uses the host's own server.
func (h templateHost) SameServer(ctx context.Context, saved workspace.SnapshotServer) bool {
	if h.name == "tmux" || h.name == "pty" || saved.ID == nil {
		return false
	}
	seen, err := host.DiscoverExternal(ctx, h.root, process.Runner{}, h.name, "", "")
	if err != nil || seen.Source != "ok" || seen.Socket != saved.Socket {
		return false
	}
	reader, err := host.OpenExternalLayout(ctx, h.root, process.Runner{}, h.name)
	if err != nil {
		return false
	}
	found, err := reader.Read(ctx, saved.Socket)
	return err == nil && found != nil && found.ID != nil && *found.ID == *saved.ID
}

// StartAgain is for tmux alone: another host cannot prove that a shell in which
// a command ran waits at its prompt.
func (h templateHost) StartAgain(ctx context.Context, pane, directory, command string, ready func(context.Context) bool) (bool, error) {
	if h.name != "tmux" {
		return false, nil
	}
	live, err := h.LiveTmux(ctx)
	if err != nil {
		return false, err
	}
	target, idle := live.IdlePaneAt(ctx, pane)
	if !idle || !ready(ctx) {
		return false, nil
	}
	// The outcome of a start that was asked for is read from the record.
	_, err = live.StartRevival(ctx, target, "", directory, []string{"/bin/sh", "-c", command})
	return err == nil, err
}

// restoreHosts are the hosts a snapshot can open in on this machine, in the
// order tmt host templates lists them. The built-in host is always one.
//
// Unusable says for every other host why not, and what to do.
func (app application) restoreHosts(ctx context.Context, root home.Root) (hosts []templateHost, caller string, unusable map[string]string, _ *output.Failure) {
	lookup := app.caller.lookup
	if lookup == nil {
		lookup = invoke.LookupEnv
	}
	report := listHostTemplates(ctx, root, lookup)
	if failure, failed := report.(*output.Failure); failed {
		return nil, "", nil, failure
	}
	listed := report.(hostListReport)
	unusable = make(map[string]string)
	for _, row := range listed.Hosts {
		if row.Launch == nil {
			unusable[row.Host] = "its driver cannot open panes for " + flavor.Binary + " yet"
			if row.State != "ok" {
				unusable[row.Host] = fmt.Sprintf("its driver is not approved in its present form; run %s driver install %s, then this command again", flavor.Binary, row.Host)
			}
			continue
		}
		found := templateHost{name: row.Host, launch: row.Launch.Argv, root: root}
		switch row.Host {
		case "pty":
		case "tmux":
			if _, err := exec.LookPath("tmux"); err != nil {
				unusable[row.Host] = "the tmux program was not found; install it, then run this command again"
				continue
			}
			found.socket = callerTmuxSocket(lookup)
		default:
			if _, _, _, err := found.Observe(ctx); err != nil {
				unusable[row.Host] = err.Error()
				continue
			}
		}
		hosts = append(hosts, found)
	}
	if listed.CallerHost != nil {
		caller = *listed.CallerHost
	}
	return hosts, caller, unusable, nil
}

// callerTmuxSocket is the caller's tmux server, or the one a plain tmux command
// uses outside tmux.
func callerTmuxSocket(lookup func(string) (string, bool)) string {
	if claim, _ := lookup("TMUX"); claim != "" {
		if socket, _, _, ok := parseTmuxClaim(claim); ok {
			return socket
		}
	}
	base, _ := lookup("TMUX_TMPDIR")
	if base == "" {
		base = "/tmp"
	}
	return filepath.Join(base, fmt.Sprintf("tmux-%d", os.Getuid()), "default")
}

// hostChoices is the exact command for each host, one a line.
func hostChoices(hosts []templateHost, inv invocation) string {
	var lines strings.Builder
	for _, host := range hosts {
		fmt.Fprintf(&lines, "\n  %s", restoreCommand(inv, "--host "+host.name))
	}
	return lines.String()
}

// restoreCommand is the person's own restore with one more choice made.
func restoreCommand(inv invocation, choice string) string {
	words := []string{flavor.Binary, "workspace restore"}
	if selector := inv.selector(); selector != "" {
		words = append(words, core.CommandWord(selector))
	}
	for _, name := range []string{"expect", "socket", "host"} {
		if value, set := inv.options[name]; set && !strings.HasPrefix(choice, "--"+name+" ") {
			words = append(words, "--"+name, core.CommandWord(value))
		}
	}
	for _, name := range []string{"layout-only", "json"} {
		if inv.has(name) || name == "json" && inv.json {
			words = append(words, "--"+name)
		}
	}
	return strings.Join(append(words, choice), " ")
}

// snapshotMissing says what a restore looked for and where the others are.
func snapshotMissing(selector string) *output.Failure {
	if selector == "" {
		return bindingFailure("WORKSPACE_SNAPSHOT_NOT_FOUND", "No workspace has been saved yet, so nothing was restored. "+
			flavor.Binary+" saves one by itself while members run in tmux, Rex or the built-in host.", 3)
	}
	return bindingFailure("WORKSPACE_SNAPSHOT_NOT_FOUND", fmt.Sprintf(
		"No saved workspace is called %s, so nothing was restored. To pick one from the list, run %s workspace restore.", selector, flavor.Binary), 3)
}

// restoreSource finds the snapshot to open in a named host. A selector is looked
// up in every store, so nobody has to know which host or socket saved it.
func (app application) restoreSource(root home.Root, inv invocation) (workspace.Source, *output.Failure) {
	selector := ""
	if len(inv.operands) > 0 {
		selector = inv.operands[0]
	}
	expect := inv.options["expect"]
	socket, named := inv.options["socket"]
	if named && (!filepath.IsAbs(socket) || strings.ContainsRune(socket, 0)) {
		return workspace.Source{}, bindingFailure("USAGE_ERROR", "--socket needs the path of a terminal server's socket. Nothing was restored.", 1)
	}
	server := workspace.SavedServer(root, socket)
	if !named {
		servers, builtin := workspace.AllServers(root), true
		if selector != "" {
			var err error
			if servers, builtin, err = workspace.SelectorSources(root, selector); err != nil {
				return workspace.Source{}, workspaceSnapshotFailure(err, "WORKSPACE_RESTORE_UNAVAILABLE", false)
			}
			if strings.HasPrefix(selector, "g:") && len(servers) > 1 {
				servers = servers[:1]
			}
		}
		// A name that several stores know is that of the named host's own snapshot.
		if own := slices.DeleteFunc(slices.Clone(servers), func(server workspace.RecordedServer) bool { return server.Host != inv.options["host"] }); len(own) != 0 {
			servers = own
		}
		if builtin && (inv.options["host"] == "pty" || len(servers) == 0) {
			source, err := workspace.AcquireBuiltinSource(root, selector, expect)
			if err == nil {
				return source, nil
			}
			if errors.Is(err, fs.ErrNotExist) && len(servers) == 0 {
				return workspace.Source{}, snapshotMissing(selector)
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return workspace.Source{}, workspaceSnapshotFailure(err, "WORKSPACE_RESTORE_UNAVAILABLE", false)
			}
			builtin = false
		}
		if len(servers) == 0 {
			return workspace.Source{}, snapshotMissing(selector)
		}
		lookup := app.caller.lookup
		if lookup == nil {
			lookup = invoke.LookupEnv
		}
		server = servers[0]
		if own := (workspace.RecordedServer{Host: "tmux", Socket: callerTmuxSocket(lookup)}); slices.Contains(servers, own) {
			server = own
		} else if len(servers) > 1 {
			var choices strings.Builder
			for _, choice := range servers {
				fmt.Fprintf(&choices, "\n  %s", restoreCommand(inv, serverChoice(choice)))
			}
			return workspace.Source{}, bindingFailure("WORKSPACE_SELECTION_REQUIRED",
				"Several terminal servers have a saved workspace that fits. Nothing was restored. Run the one you want:"+choices.String(), 1)
		}
	}
	source, err := workspace.AcquireSource(root, server.Host, server.Socket, selector, expect)
	if errors.Is(err, fs.ErrNotExist) {
		return workspace.Source{}, snapshotMissing(selector)
	}
	if err != nil {
		return workspace.Source{}, workspaceSnapshotFailure(err, "WORKSPACE_RESTORE_UNAVAILABLE", false)
	}
	if selector != "" {
		source.Name = &selector
	}
	return source, nil
}

// serverChoice names one saved server in a command.
func serverChoice(server workspace.RecordedServer) string {
	return "--socket " + core.CommandWord(server.Socket)
}

// openSource is where the opened snapshot was saved.
type openSource struct {
	Host   string `json:"host"`
	Socket string `json:"socket,omitempty"`
}

type workspaceOpenReport struct {
	Version    int                    `json:"version"`
	Host       string                 `json:"host"`
	From       openSource             `json:"from"`
	Name       *string                `json:"name"`
	Generation *string                `json:"generation"`
	Digest     string                 `json:"digest"`
	Status     string                 `json:"status"`
	Panes      []workspace.OpenedPane `json:"panes"`
	Failures   []string               `json:"failures"`
	NotOpened  int                    `json:"notOpened,omitzero"`
	Stopped    bool                   `json:"stopped,omitempty"`
	Report     *string                `json:"report"`
	told       bool
	named      map[string]bool
}

func (r workspaceOpenReport) JSON() any                  { return r }
func (r workspaceOpenReport) HumanStream() output.Stream { return output.Stdout }
func (r workspaceOpenReport) ExitStatus() int {
	if r.Stopped {
		return restoreStopped
	}
	if r.Status == "partial" {
		return 1
	}
	return 0
}

// oldPanesText is for a host that keeps its panes over a restart.
func oldPanesText(host string) string {
	return "In " + host + " members open in new tabs. The old panes stay as they are; close one when nothing in it is needed."
}

func (r workspaceOpenReport) Human(w io.Writer) error {
	var text strings.Builder
	counts := make(map[string]int)
	for _, pane := range r.Panes {
		counts[pane.Status]++
	}
	fmt.Fprintf(&text, "Workspace opened in %s, one tab for each saved pane: %d resumed", r.Host, counts["started"])
	for _, count := range []struct{ status, text string }{
		{"unconfirmed", "still starting"}, {"relaunched", "TMT commands started"}, {"opened", "plain shells"},
		{"skipped", "skipped"}, {"needs_you", "need you"}, {"failed", "failed"},
	} {
		if n := counts[count.status]; n != 0 {
			fmt.Fprintf(&text, ", %d %s", n, count.text)
		}
	}
	text.WriteString(".\n")
	if r.NotOpened != 0 {
		fmt.Fprintf(&text, "  Not opened: %s of %s, which a restore there would not open now either.\n", countedPlain(r.NotOpened), hostOrigin(r.From.Host, r.From.Socket))
	}
	if r.Host == r.From.Host && counts["started"]+counts["unconfirmed"] != 0 {
		fmt.Fprintf(&text, "  %s\n", oldPanesText(r.Host))
	}
	session := ""
	for _, pane := range r.Panes {
		if pane.Status == "opened" || r.named[pane.Name] || r.told && (pane.Status == "started" || pane.Status == "skipped") {
			continue
		}
		if pane.Session != session {
			session = pane.Session
			fmt.Fprintf(&text, "  %s\n", session)
		}
		fmt.Fprintf(&text, "    %s: %s\n", pane.Name, pane.Message)
	}
	for _, failure := range r.Failures {
		fmt.Fprintf(&text, "  %s\n", failure)
	}
	if r.Status == "partial" && r.Report != nil {
		fmt.Fprintf(&text, "  Full report: %s\n", *r.Report)
	}
	_, err := io.WriteString(w, text.String())
	return err
}

// runWorkspaceOpen restores into a named host. The host says where, never whose:
// only a snapshot that the caller names is restored by itself.
func (app application) runWorkspaceOpen(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	name := inv.options["host"]
	if inv.has("fresh") && name != "pty" {
		return bindingFailure("USAGE_ERROR", "--fresh starts members without their conversations, which only the built-in host does. Nothing was restored. Run "+restoreCommand(inv, "--host pty --fresh"), 1)
	}
	if inv.selector() == "" && !inv.has("expect") {
		return app.restoreEverybodyIn(ctx, root, inv, name, stderr)
	}
	source, failure := app.restoreSource(root, inv)
	if failure != nil {
		return failure
	}
	// Selecting a snapshot alone does not select a terminal.
	if name == "" {
		name = source.Host
	}
	if !inv.json {
		describeHeadless(stderr, source.Members(), inv.options["host"])
	}
	if source.Host == name {
		switch name {
		case "pty":
			choice, _ := source.BuiltinMembers()
			return app.runBuiltinWorkspaceRestore(ctx, root, inv, choice, stderr)
		case "tmux":
			return app.runTmuxSource(ctx, root, inv, source, stderr)
		}
	}
	target, failure := app.restoreTarget(ctx, root, inv, name)
	if failure != nil {
		return failure
	}
	if source.Document.RequiresConfirmation {
		if failure := app.confirmSmallerWorkspace(inv, source.Document, inv.selector(), source.Socket, stderr); failure != nil {
			return failure
		}
	}
	return app.openSource(ctx, root, inv, source, *target, stderr)
}

// restoreTarget is the named host, or why nothing can open there.
func (app application) restoreTarget(ctx context.Context, root home.Root, inv invocation, name string) (*templateHost, *output.Failure) {
	hosts, _, unusable, failure := app.restoreHosts(ctx, root)
	if failure != nil {
		return nil, failure
	}
	index := slices.IndexFunc(hosts, func(host templateHost) bool { return host.name == name })
	if index >= 0 {
		return &hosts[index], nil
	}
	return nil, hostUnusable(name, unusable[name], hosts, inv)
}

// restoreEverybodyIn opens in one host what a restore without options brings
// back, or of one saved server when the caller names its socket.
func (app application) restoreEverybodyIn(ctx context.Context, root home.Root, inv invocation, name string, stderr io.Writer) output.Report {
	ask, interactive := app.guideFor(inv, stderr)
	var found everybody
	if _, one := inv.options["socket"]; one {
		source, failure := app.restoreSource(root, inv)
		if failure != nil {
			return failure
		}
		found.parts = []restorePart{{source: source}}
		found.withRest(root)
	} else {
		found = app.findEverybody(root, interactive)
	}
	for i := range found.later {
		found.later[i].where = name
	}
	if len(found.parts) == 0 {
		return app.nothingToRestore(ctx, root, found)
	}
	var target *templateHost
	if slices.ContainsFunc(found.parts, func(part restorePart) bool { return part.failure == nil && part.source.Host != name }) {
		var failure *output.Failure
		if target, failure = app.restoreTarget(ctx, root, inv, name); failure != nil {
			return failure
		}
	}
	if target != nil && name != "pty" {
		app.lookClosed(ctx, root, &found)
	}
	if !interactive {
		return app.restoreEverybody(ctx, root, inv, found, target, nil, stderr)
	}
	app.describe(ctx, root, stderr, &found, name)
	if ask.confirm("\nOpen them in "+hostLabel(name)+"?") != nil {
		return restoreDeclined()
	}
	fmt.Fprintln(stderr)
	found.seen()
	return app.restoreEverybody(ctx, root, inv, found, target, restoreProgress(stderr), stderr)
}

// restoreProgress prints each member as it starts.
func restoreProgress(stderr io.Writer) func(name, message string) {
	return func(name, message string) { fmt.Fprintf(stderr, "  %s: %s\n", name, message) }
}

// hostUnusable says why a workspace cannot open in this host, and what to do.
func hostUnusable(name, reason string, hosts []templateHost, inv invocation) *output.Failure {
	if reason == "" {
		reason = fmt.Sprintf("no approved driver knows it; run %s driver install %s, then this command again", flavor.Binary, name)
	}
	return bindingFailure("WORKSPACE_HOST_UNSUPPORTED", fmt.Sprintf(
		"The workspace cannot open in %s: %s. Nothing was restored. To open it in another host now, run:%s", name, reason, hostChoices(hosts, inv)), 1)
}

// openSource opens a frozen snapshot after every question was answered.
func (app application) openSource(ctx context.Context, root home.Root, inv invocation, source workspace.Source, target templateHost, stderr io.Writer) output.Report {
	name := target.name
	if source.Host == "tmux" && name == "tmux" {
		prepared, failure := prepareSavedLayout(source.Document)
		if failure != nil {
			return failure
		}
		prepared.Progress = source.Progress
		inv.operands = nil
		if source.Name != nil {
			inv.operands = []string{*source.Name}
		}
		return app.restorePrepared(ctx, root, inv, prepared, stderr)
	}
	if name == "pty" {
		choice, others := source.BuiltinMembers()
		choice.Progress = source.Progress
		return app.restoreBuiltinChoice(ctx, root, choice, inv, others, stderr)
	}
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", err.Error(), 1)
	}
	source.Held, source.Refuse = app.heldStarts(ctx, root, inv, source.Members(), stderr), refuseSavedCommand
	ctx, end, failure := beginRestore(ctx, root)
	if failure != nil {
		return failure
	}
	defer end()
	result, err := source.Open(ctx, root, name, target, executable, app.memberRunning(root))
	if errors.Is(err, workspace.ErrRestoreMembersUnknown) {
		return workspaceMembersUnknown()
	}
	if err != nil {
		return bindingFailure("WORKSPACE_RESTORE_UNAVAILABLE", "Nothing was restored: the workspace could not open in "+name+": "+err.Error(), 1)
	}
	report := workspaceOpenReport{Version: 1, Host: name, From: openSource{Host: source.Host, Socket: source.Socket},
		Name: source.Name, Digest: source.Document.Digest, Status: "completed", Panes: result.Panes, Failures: result.Failures, NotOpened: source.NotOpened, told: source.Progress != nil, Stopped: ctx.Err() != nil}
	if source.Document.Generation != nil {
		report.Generation = &source.Document.Generation.ID
	}
	if result.Partial() || report.Stopped {
		report.Status = "partial"
	}
	if path, err := workspace.WriteOpenReport(root, name, report); err == nil {
		report.Report = &path
	}
	return report
}

// runTmuxSource restores a tmux snapshot, layout and all, in tmux.
func (app application) runTmuxSource(ctx context.Context, root home.Root, inv invocation, source workspace.Source, stderr io.Writer) output.Report {
	inv.options["socket"] = source.Socket
	if source.Name != nil {
		inv.operands = []string{*source.Name}
	}
	return app.runWorkspaceRestore(ctx, root, inv, stderr)
}

// runLayoutOnlyRestore finds the tmux snapshot by itself: only tmux has layouts.
func (app application) runLayoutOnlyRestore(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	source, failure := app.restoreSource(root, inv)
	if failure != nil {
		return failure
	}
	if source.Host != "tmux" {
		return layoutOnlyElsewhere(inv, source.Host)
	}
	inv.options = maps.Clone(inv.options)
	if inv.options == nil {
		inv.options = make(map[string]string)
	}
	return app.runTmuxSource(ctx, root, inv, source, stderr)
}

func (inv invocation) selector() string {
	if len(inv.operands) == 0 {
		return ""
	}
	return inv.operands[0]
}

func workspaceMembersUnknown() *output.Failure {
	return bindingFailure("WORKSPACE_MEMBERS_UNKNOWN", "None of the saved members exist here, so nothing was restored. "+
		"The snapshot may come from another computer or data directory. To open only its windows in tmux, run "+
		flavor.Binary+" workspace restore --layout-only.", 1)
}
