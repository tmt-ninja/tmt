package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/check"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// builtInEvaluators joins the driver table to each driver's declarations: the
// table's own package cannot import them. A test holds the two together.
var builtInEvaluators = map[string]*drivers.Evaluator{
	string(core.DriverClaude): &claude.Evaluator,
	string(core.DriverCodex):  &codex.Evaluator,
	string(core.DriverAgy):    &agy.Evaluator,
}

const noEvaluatorName = "none" // what a check without an evaluator shows

func registerEvaluatorGrammar() {
	group := grammar.child("evaluator") // from the help pages
	for name, spec := range map[string]commandSpec{
		"ls":      {summary: "List evaluators, whether each can run now, and the default; asks no model", aliases: []string{"list"}},
		"add":     {summary: "Add your own command as an evaluator (you, in your own terminal)", operands: []operandSpec{required("name"), required("argv")}, variadic: true},
		"rm":      {summary: "Remove your own evaluator (you, in your own terminal)", operands: []operandSpec{required("name")}},
		"default": {summary: "Choose what a new check uses when it names no evaluator (you, in your own terminal)", options: []string{"model", "effort"}, operands: []operandSpec{required("name")}},
	} {
		spec.name = name
		*group.child(name) = spec
	}
}

type evaluatorRow struct {
	Name    string      `json:"name"`
	Kind    string      `json:"kind"` // builtin or custom
	State   check.State `json:"state"`
	Reason  string      `json:"reason,omitempty"`
	Path    string      `json:"path,omitempty"`
	Version string      `json:"version,omitempty"`
	// SignIn is the method the CLI reports, never its account.
	SignIn string `json:"signIn,omitempty"`
	// Null: TMT makes no claim about the user's own command.
	ReportsCost           *bool    `json:"reportsCost"`
	ReadsFiles            *bool    `json:"readsFiles"`
	LoadsUserInstructions *bool    `json:"loadsUserInstructions"`
	KeepsRuns             *bool    `json:"keepsRuns"`
	ShowsInput            *bool    `json:"showsInput"`
	Limits                []string `json:"limits"`
	Argv                  []string `json:"argv,omitempty"`
}

type evaluatorDefault struct {
	Name   string `json:"name"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

type evaluatorListReport struct {
	SchemaVersion int               `json:"schemaVersion"`
	Evaluators    []evaluatorRow    `json:"evaluators"`
	Default       *evaluatorDefault `json:"default"`
}

func (r evaluatorListReport) JSON() any                { return r }
func (evaluatorListReport) HumanStream() output.Stream { return output.Stdout }
func (evaluatorListReport) ExitStatus() int            { return 0 }
func (r evaluatorListReport) Human(w io.Writer) error {
	table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnDetail)
	for _, row := range r.Evaluators {
		mark := clistyle.MarkRunning
		if row.State != check.Ready {
			mark = clistyle.MarkOffline
		}
		table.AddRow(clistyle.Cell{Text: mark.Glyph(clistyle.CurrentGlyphs()), Token: mark.Token()}, clistyle.Cell{Text: row.Name},
			clistyle.Cell{Text: evaluatorStateText(row)}, clistyle.Cell{Text: evaluatorDetail(row)})
	}
	count, chosen := len(r.Evaluators), "no default: a new check must name its evaluator"
	if d := r.Default; d != nil {
		chosen = "default: " + strings.Join(slices.DeleteFunc([]string{d.Name, d.Model, d.Effort}, func(part string) bool { return part == "" }), " · ")
	}
	terminal := outputTerminal(w)
	if err := clistyle.WriteList(w, terminal, []clistyle.ListSection{{Title: "evaluators", Count: &count, Rows: table, Note: chosen}}); err != nil {
		return err
	}
	for _, row := range r.Evaluators {
		for _, limit := range row.Limits {
			if _, err := fmt.Fprintln(w, "  "+row.Name+": "+limit); err != nil {
				return err
			}
		}
	}
	return nil
}

func evaluatorStateText(row evaluatorRow) string {
	if row.State == check.TooOld && row.Version == "" {
		return "version unknown"
	}
	return strings.ReplaceAll(string(row.State), "_", " ")
}

func evaluatorDetail(row evaluatorRow) string {
	if row.State != check.Ready {
		return row.Reason
	}
	if row.Kind == "custom" {
		return approvalText(quoteArgv(row.Argv))
	}
	cost := "cost unknown"
	if *row.ReportsCost {
		cost = "reports cost"
	}
	return row.Version + " · " + row.SignIn + " · " + cost
}

// evaluatorLimits says in plain words what TMT cannot promise.
func evaluatorLimits(name string, builtIn *drivers.Evaluator) []string {
	if builtIn == nil {
		return []string{"This is your own command. TMT does not check its sign-in, its cost or what it can do."}
	}
	var limits []string
	if builtIn.LoadsUserInstructions {
		limits = append(limits, "Your own global instructions for "+name+" are always loaded and can influence the verdict.")
	}
	if builtIn.ReadsFiles {
		limits = append(limits, "One of its tools can look at files, so text in a script's output could make it do that.")
	}
	if builtIn.KeepsRuns {
		limits = append(limits, "It saves each run, with the script's output, in your own "+name+" folder. TMT does not remove that.")
	}
	if builtIn.ShowsInput {
		limits = append(limits, "While it runs, other programs on this computer can read the instruction and the script's output in its arguments.")
	}
	if builtIn.ToolsSeenAfter {
		limits = append(limits, "TMT sees only after a run which tools it used. It refuses the answer if there was any other than the answer itself.")
	}
	return limits
}

func quoteArgv(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = arg
		if arg == "" || strings.ContainsFunc(arg, func(char rune) bool { return unicode.IsSpace(char) || strings.ContainsRune(`"'\`, char) }) {
			quoted[i] = strconv.Quote(arg)
		}
	}
	return strings.Join(quoted, " ")
}

func evaluatorRunner(root home.Root) check.Runner {
	return check.Runner{Process: process.Runner{}, Getenv: invoke.Getenv,
		Folder: func(ctx context.Context) (string, func(), error) { return userstate.RunFolder(ctx, root) }}
}

// readEvaluators asks every CLI at the same time. No model is called.
func readEvaluators(ctx context.Context, evaluators []check.Evaluator, searchPath string) []evaluatorRow {
	asker := check.Runner{Process: process.Runner{}, Getenv: invoke.Getenv}
	rows := make([]evaluatorRow, len(evaluators))
	var wait sync.WaitGroup
	for i, evaluator := range evaluators {
		wait.Go(func() {
			ready := asker.Ready(ctx, evaluator, searchPath)
			row := evaluatorRow{Name: evaluator.Name, Kind: "custom", State: ready.State, Reason: ready.Detail, Path: ready.Path,
				Version: ready.Version, SignIn: ready.Method, Limits: evaluatorLimits(evaluator.Name, evaluator.BuiltIn), Argv: evaluator.Argv}
			if builtIn := evaluator.BuiltIn; builtIn != nil {
				row.Kind = "builtin"
				row.ReportsCost, row.ReadsFiles = &builtIn.ReportsCost, &builtIn.ReadsFiles
				row.LoadsUserInstructions, row.KeepsRuns, row.ShowsInput = &builtIn.LoadsUserInstructions, &builtIn.KeepsRuns, &builtIn.ShowsInput
			}
			if row.Limits == nil {
				row.Limits = []string{}
			}
			rows[i] = row
		})
	}
	wait.Wait()
	return rows
}

// detectedEvaluatorLines states for each installed driver whether it has an
// evaluator. Install and setup never run an agent, so the lines name what it needs
// and do not say that it is ready; tmt evaluator ls checks that.
func detectedEvaluatorLines(searchPath string) []string {
	var able, unable []string
	for _, name := range drivers.NativeExecutables() {
		if _, installed := invoke.FindExecutable(name, searchPath); !installed {
			continue
		}
		if builtIn := builtInEvaluators[name]; builtIn != nil && builtIn.Unsupported == "" {
			able = append(able, name+": has an evaluator (needs version "+builtIn.MinVersion+" or later and a sign-in)")
		} else {
			unable = append(unable, name+": no evaluator")
		}
	}
	return append(able, unable...)
}

func writeEvaluatorLines(w io.Writer, terminal clistyle.Terminal, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, "Evaluator "+line); err != nil {
			return err
		}
	}
	return clistyle.WriteHint(w, terminal, "to see their state and limits, add your own command or choose a default, run "+flavor.Binary+" evaluator ls")
}

func (app application) runEvaluator(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	store, err := storage.Open(ctx, root)
	if err != nil {
		return publish(stdout, stderr, storageAccessFailure(root, err, "Nothing changed.",
			bindingFailure("EVALUATOR_STORAGE_UNAVAILABLE", "Could not open TMT's storage.", 1)), inv.json)
	}
	report := app.evaluatorCommand(ctx, store, inv, stdout, stderr)
	if err := store.Close(); err != nil {
		if _, failed := report.(*output.Failure); !failed {
			report = bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1)
		}
	}
	return publish(stdout, stderr, report, inv.json)
}

func (app application) evaluatorCommand(ctx context.Context, store *storage.Storage, inv invocation, stdout, stderr io.Writer) output.Report {
	switch inv.path[1] {
	case "ls":
		return listEvaluators(ctx, store)
	case "add":
		return app.addEvaluator(ctx, store, inv, stdout, stderr)
	case "rm":
		return app.removeEvaluator(ctx, store, inv, stdout, stderr)
	default:
		return app.chooseEvaluator(ctx, store, inv, stdout, stderr)
	}
}

func listEvaluators(ctx context.Context, store *storage.Storage) output.Report {
	custom, chosen, err := store.ReadEvaluators(ctx)
	if err != nil {
		return evaluatorFailure(err)
	}
	report := evaluatorListReport{SchemaVersion: 1, Evaluators: readEvaluators(ctx, allEvaluators(custom), invoke.Getenv("PATH"))}
	if chosen != nil {
		report.Default = &evaluatorDefault{chosen.Name, chosen.Model, chosen.Effort}
	}
	return report
}

func (app application) addEvaluator(ctx context.Context, store *storage.Storage, inv invocation, stdout, stderr io.Writer) output.Report {
	if refused := app.requireHumanTerminal(ctx, inv, stdout, stderr); refused != nil {
		return refused
	}
	added := core.CustomEvaluator{Name: inv.operands[0], Argv: slices.Clone(inv.operands[1:])}
	if names := drivers.NativeExecutables(); added.Name == noEvaluatorName || slices.Contains(names[:], added.Name) {
		return bindingFailure("EVALUATOR_INVALID", "The name "+added.Name+" is reserved. Use another name.", 1)
	}
	path, found := invoke.FindExecutable(added.Argv[0], invoke.Getenv("PATH"))
	if strings.ContainsRune(added.Argv[0], os.PathSeparator) {
		path, found = added.Argv[0], invoke.IsExecutable(added.Argv[0])
	}
	if found {
		absolute, err := filepath.Abs(path)
		path, found = absolute, err == nil
	}
	if !found {
		return bindingFailure("EVALUATOR_INVALID", "Could not find the program "+strconv.Quote(added.Argv[0])+".", 1)
	}
	added.Argv[0] = path
	if reason := core.InvalidCustomEvaluator(added); reason != "" {
		return bindingFailure("EVALUATOR_INVALID", reason, 1)
	}
	var text strings.Builder
	fmt.Fprintf(&text, "New evaluator %s\n\nIt runs this program as you, without a sandbox:\n", added.Name)
	for i, arg := range added.Argv {
		label := "program"
		if i > 0 {
			label = "argument"
		}
		fmt.Fprintf(&text, "  %s: %s\n", label, approvalText(strconv.Quote(arg)))
	}
	text.WriteString("\n" + evaluatorLimits(added.Name, nil)[0] + "\nEach check's instruction and script output go to it. The program can change later without asking you again.\n\n")
	return app.confirmed(stdout, stderr, text.String(), "add exactly this command", added.Name, "Evaluator added", func() error {
		return store.AddEvaluator(ctx, added)
	})
}

func (app application) removeEvaluator(ctx context.Context, store *storage.Storage, inv invocation, stdout, stderr io.Writer) output.Report {
	if refused := app.requireHumanTerminal(ctx, inv, stdout, stderr); refused != nil {
		return refused
	}
	users, err := store.CheckJobsUsing(ctx, inv.operands[0])
	if err != nil {
		return evaluatorFailure(err)
	}
	wasDefault, err := store.RemoveEvaluator(ctx, inv.operands[0])
	if err != nil {
		return evaluatorFailure(err)
	}
	fields := []clistyle.DetailField{{Label: "name", Value: inv.operands[0]}}
	if len(users) != 0 {
		names := make([]string, len(users))
		for i, job := range users {
			names[i] = core.JobLabel(job.Number, nil)
		}
		fields = append(fields, clistyle.DetailField{Label: "still used by", Value: strings.Join(names, ", ") + ". Their next runs are errors until you change these jobs or add it again."})
	}
	if wasDefault {
		fields = append(fields, clistyle.DetailField{Label: "note", Value: "It was the default. There is no default now, and TMT does not choose another one."})
	}
	return checkControlReport{title: "Evaluator removed", fields: fields}
}

func (app application) chooseEvaluator(ctx context.Context, store *storage.Storage, inv invocation, stdout, stderr io.Writer) output.Report {
	if refused := app.requireHumanTerminal(ctx, inv, stdout, stderr); refused != nil {
		return refused
	}
	choice := core.EvaluatorChoice{Name: inv.operands[0], Model: inv.options["model"], Effort: inv.options["effort"]}
	evaluator := check.Evaluator{Name: choice.Name, BuiltIn: builtInEvaluators[choice.Name]}
	if evaluator.BuiltIn == nil {
		custom, _, err := store.ReadEvaluators(ctx)
		if err != nil {
			return evaluatorFailure(err)
		}
		i := slices.IndexFunc(custom, func(one core.CustomEvaluator) bool { return one.Name == choice.Name })
		if i < 0 {
			return bindingFailure("EVALUATOR_NOT_FOUND", "No evaluator has this name. To see them, run: "+flavor.Binary+" evaluator ls", 3)
		}
		evaluator.Argv = custom[i].Argv
	}
	if setting, reason := settleEvaluatorChoice(evaluator.BuiltIn, &choice); setting != "" {
		if setting == "model" && choice.Model == "" {
			return bindingFailure("EVALUATOR_INVALID", "Choose a model too: "+flavor.Binary+" evaluator default "+choice.Name+" --model <model>", 1)
		}
		if setting != "name" {
			setting = "--" + setting
		}
		return bindingFailure("EVALUATOR_INVALID", "The evaluator's "+setting+" "+reason+".", 1)
	}
	row := readEvaluators(ctx, []check.Evaluator{evaluator}, invoke.Getenv("PATH"))[0]
	var text strings.Builder
	fmt.Fprintf(&text, "Default evaluator %s\n\n", choice.Name)
	if choice.Model != "" {
		text.WriteString("  model: " + choice.Model + "\n")
	}
	if choice.Effort != "" {
		text.WriteString("  effort: " + choice.Effort + "\n")
	}
	if row.State != check.Ready {
		text.WriteString("  It cannot run now: " + approvalText(row.Reason) + "\n")
	}
	for _, limit := range row.Limits {
		text.WriteString("  " + limit + "\n")
	}
	text.WriteString("\nA new check takes it when it names no evaluator. Checks that exist do not change.\n\n")
	return app.confirmed(stdout, stderr, text.String(), "make it the default", choice.Name, "Default saved", func() error {
		return store.SetDefaultEvaluator(ctx, choice, evaluator.BuiltIn != nil)
	})
}

// settleEvaluatorChoice completes a choice, or names the setting that cannot be
// used and why. A setting that does not apply is refused, not ignored.
func settleEvaluatorChoice(builtIn *drivers.Evaluator, choice *core.EvaluatorChoice) (setting, reason string) {
	const own = "does not apply to your own command; put it in the command's arguments"
	switch {
	case builtIn == nil && choice.Model != "":
		return "model", own
	case builtIn == nil && choice.Effort != "":
		return "effort", own
	case builtIn == nil:
		return "", ""
	case builtIn.Unsupported != "":
		return "name", "cannot be used: " + builtIn.Unsupported
	case choice.Model == "":
		return "model", "is needed, because TMT does not choose a model"
	case !core.ValidEvaluatorModel(choice.Model):
		return "model", "must be a model name"
	case !builtIn.TakesEffort && choice.Effort != "":
		return "effort", "does not apply to " + choice.Name + ": its model name states it"
	case builtIn.TakesEffort && choice.Effort == "":
		choice.Effort = "low"
	case builtIn.TakesEffort && !slices.Contains([]string{"low", "medium", "high"}, choice.Effort):
		return "effort", "must be low, medium or high"
	}
	return "", ""
}

// builtInOrGone never returns nil: a name that this TMT does not know must not
// be run as the user's own command.
func builtInOrGone(name string) *drivers.Evaluator {
	if builtIn := builtInEvaluators[name]; builtIn != nil {
		return builtIn
	}
	return &drivers.Evaluator{Unsupported: "This TMT has no built-in evaluator " + name}
}

type evaluatorReader interface {
	ReadEvaluators(context.Context) ([]core.CustomEvaluator, *core.EvaluatorChoice, error)
}

// jobEvaluators decides for the CLI and the API who judges a job. It asks no
// model, and it never picks an evaluator that the user did not name.
func jobEvaluators(store evaluatorReader) orchestration.EvaluatorResolver {
	return func(ctx context.Context, e core.JobCheckEvaluator) (core.JobCheckEvaluator, *core.RequestFailure) {
		custom, chosen, err := store.ReadEvaluators(ctx)
		if err != nil {
			return e, orchestration.JobFailure(err)
		}
		if e.Name == "" {
			if e.Model != "" || e.Effort != "" {
				return e, orchestration.InvalidEvaluatorField("name", "is needed when you name a model or an effort")
			}
			if chosen == nil {
				return e, orchestration.InvalidEvaluatorField("name", "is needed, because there is no default. "+readyEvaluatorText(ctx, custom))
			}
			e.EvaluatorChoice = *chosen
		}
		builtIn := builtInEvaluators[e.Name]
		if builtIn == nil && !slices.ContainsFunc(custom, func(one core.CustomEvaluator) bool { return one.Name == e.Name }) {
			return e, orchestration.InvalidEvaluatorField("name", "names no evaluator. "+readyEvaluatorText(ctx, custom))
		}
		if setting, reason := settleEvaluatorChoice(builtIn, &e.EvaluatorChoice); setting != "" {
			return e, orchestration.InvalidEvaluatorField(setting, reason)
		}
		switch enforces := builtIn != nil && builtIn.EnforcesBudget; {
		case enforces && e.MaxBudgetMicro == 0:
			return e, orchestration.InvalidEvaluatorField("maxBudgetUsd", "is needed for "+e.Name+": the most one run may cost")
		case !enforces && e.MaxBudgetMicro != 0:
			return e, orchestration.InvalidEvaluatorField("maxBudgetUsd", "does not apply to "+e.Name+": it enforces no cost limit")
		}
		return e, nil
	}
}

func readyEvaluatorText(ctx context.Context, custom []core.CustomEvaluator) string {
	var names []string
	for _, row := range readEvaluators(ctx, allEvaluators(custom), invoke.Getenv("PATH")) {
		if row.State == check.Ready {
			names = append(names, row.Name)
		}
	}
	if len(names) == 0 {
		return "No evaluator is ready now"
	}
	return "Ready now: " + strings.Join(names, ", ")
}

func allEvaluators(custom []core.CustomEvaluator) (all []check.Evaluator) {
	for _, name := range drivers.NativeExecutables() {
		if builtIn := builtInEvaluators[name]; builtIn != nil {
			all = append(all, check.Evaluator{Name: name, BuiltIn: builtIn})
		}
	}
	for _, one := range custom {
		all = append(all, check.Evaluator{Name: one.Name, Argv: one.Argv})
	}
	return all
}

// confirmed shows text, wants the name typed, and then writes.
func (app application) confirmed(stdout, stderr io.Writer, text, action, name, title string, write func() error) output.Report {
	if _, err := io.WriteString(stdout, text); err != nil {
		return bindingFailure("OUTPUT_ERROR", "Could not print what you are asked to confirm.", 1)
	}
	approved, err := askTypedApproval(app.stdin, stderr, action, name)
	if err != nil {
		return bindingFailure("OUTPUT_ERROR", "Could not read the answer.", 1)
	}
	if !approved {
		title = "Nothing changed"
	} else if err := write(); err != nil {
		return evaluatorFailure(err)
	}
	return checkControlReport{title: title, fields: []clistyle.DetailField{{Label: "name", Value: name}}}
}

func evaluatorFailure(err error) *output.Failure {
	if failure, ok := errors.AsType[*core.RequestFailure](err); ok {
		return bindingFailure(failure.Code, failure.Message, failure.Status)
	}
	return bindingFailure("EVALUATOR_STORAGE_UNAVAILABLE", "Could not read or change the stored evaluators.", 1)
}

// checkControlReport is the result of a step that only the user can take.
type checkControlReport struct {
	value  any
	title  string
	fields []clistyle.DetailField
}

func (r checkControlReport) JSON() any                { return r.value }
func (checkControlReport) HumanStream() output.Stream { return output.Stdout }
func (checkControlReport) ExitStatus() int            { return 0 }
func (r checkControlReport) Human(w io.Writer) error {
	return clistyle.WriteDetail(w, outputTerminal(w), r.title, r.fields)
}

// requireHumanTerminal keeps an agent from deciding for the user by accident.
// It is no boundary against code that already runs as the user.
func (app application) requireHumanTerminal(ctx context.Context, inv invocation, stdout, stderr io.Writer) *output.Failure {
	shown, ok := stdout.(*os.File)
	diagnostic, asked := stderr.(*os.File)
	if !ok || !asked || app.stdin == nil {
		shown, diagnostic = nil, nil
	}
	// All three: redirected output would ask about text that nobody saw.
	terminal := clistyle.DetectInteraction(inv.json, app.stdin, shown, diagnostic)
	if !terminal.Stdout || terminal.Prompt() != clistyle.Interactive ||
		app.caller.callerKind(ctx, os.Getpid(), 3*time.Second) != callerHuman {
		return bindingFailure("HUMAN_REQUIRED", "Only the user can do this, in their own terminal and outside an agent. Nothing changed.", 5)
	}
	return nil
}

// askTypedApproval wants the name itself: a "y" typed ahead for something else
// must not approve text that nobody has read.
func askTypedApproval(stdin io.Reader, stderr io.Writer, action, name string) (bool, error) {
	if _, err := io.WriteString(stderr, "To "+action+", type "+name+" and press Enter: "); err != nil {
		return false, err
	}
	var answer []byte
	var one [1]byte
	for len(answer) < 256 {
		n, err := stdin.Read(one[:])
		if n == 1 && one[0] == '\n' || errors.Is(err, io.EOF) {
			return string(bytes.TrimSpace(answer)) == name, nil
		}
		if err != nil {
			return false, err
		}
		answer = append(answer, one[:n]...)
	}
	return false, nil
}

// approvalText shows controls and also invisible and direction-changing
// characters, so a text cannot hide anything from the person who approves it.
func approvalText(text string) string {
	var out strings.Builder
	for _, char := range clistyle.Escape(text) {
		if unicode.Is(unicode.Cf, char) {
			fmt.Fprintf(&out, `\u{%x}`, char)
		} else {
			out.WriteRune(char)
		}
	}
	return out.String()
}
