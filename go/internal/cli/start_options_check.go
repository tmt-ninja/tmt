package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Every start of a member's agent passes checkStartOptions before anything is
// stopped or started, and launchForeground refuses a plan that did not.

const acceptMissingOptions = "accept-missing-options"

// memberStart is a start that is about to happen.
type memberStart struct {
	id     core.IdentityID
	driver core.DriverName
	// typed: words are what somebody typed for this start. Otherwise TMT starts
	// the member again, and what was typed before counts.
	typed bool
	words []string
	// usesPreset: the person's launch preset is the command line when no words
	// are given, as for a plain run.
	usesPreset bool
	profile    string
	dir        string
	// again is the command with which a person agrees to what is missing.
	again string
	// accept is that person's word in this command, and accepted what a person
	// accepted when they asked for this restart.
	accept   bool
	accepted string
	// unattended: nobody can answer a question here.
	unattended bool
}

// startOptionsPlan is what a checked start gives to the tool and records.
type startOptionsPlan struct {
	driver       core.DriverName
	kept, preset []string
	from         string
	record       *core.StartOptions
	// missing names what a person agreed to start without, "" for nothing.
	missing string
	// folder is where an exact resume starts.
	folder conversationFolder
}

// give puts the options into the command line of the start.
func (p *startOptionsPlan) give(dir string, args []string) ([]string, bool) {
	return giveStartOptions(p.driver, p.kept, p.preset, p.from, dir, args)
}

// missingOptions are the options that a start would not have.
type missingOptions struct {
	kept    []string
	names   []string
	unknown int
	// unread are the tools for which no options are known.
	unread []core.DriverName
}

func (m missingOptions) none() bool {
	return len(m.kept) == 0 && len(m.names) == 0 && m.unknown == 0 && len(m.unread) == 0
}

// digest stands for exactly these options in what a person agreed to.
func (m missingOptions) digest() string {
	names, unread := slices.Clone(m.names), slices.Clone(m.unread)
	slices.Sort(names)
	slices.Sort(unread)
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %d %q", m.kept, names, m.unknown, unread))
	return hex.EncodeToString(sum[:])
}

func (m *missingOptions) add(options core.StartOptions) {
	m.kept = append(m.kept, options.Kept...)
	for _, name := range options.Names {
		if !slices.Contains(m.names, name) {
			m.names = append(m.names, name)
		}
	}
	m.unknown += options.Unknown
}

// String is one or two sentences about the member's next start. It goes to the
// board and into reports, so it names the kept options without their values.
func (m missingOptions) String() string {
	var names []string
	for _, word := range m.kept {
		if name, _, _ := strings.Cut(word, "="); strings.HasPrefix(name, "-") && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return m.text(names)
}

// shown is the same for the person's own terminal, in their words.
func (m missingOptions) shown() string {
	if len(m.kept) == 0 {
		return m.text(nil)
	}
	return m.text([]string{shownWords(m.kept)})
}

func (m missingOptions) text(missing []string) string {
	var text []string
	missing = append(missing, m.names...)
	if m.unknown > 0 {
		missing = append(missing, fmt.Sprintf("%d that %s does not know", m.unknown, flavor.Binary))
	}
	if len(missing) > 0 {
		text = append(text, "It would start without these options: "+strings.Join(missing, ", ")+".")
	}
	if len(m.names)+m.unknown > 0 {
		text = append(text, flavor.Binary+" does not keep their values, because a value can hold a secret.")
	}
	for _, driver := range m.unread {
		text = append(text, fmt.Sprintf("The options with which %s was started are not known.", driver))
	}
	return strings.Join(text, " ")
}

func shownWords(words []string) string {
	shown := make([]string, len(words))
	for i, word := range words {
		shown[i] = core.CommandWord(word)
	}
	return strings.Join(shown, " ")
}

// recordedStart is what is stored about a member's earlier starts.
type recordedStart struct {
	identity *core.Identity
	resume   core.ResumeSnapshot
	current  core.DriverName
	// options has a record for the current tool and for the one that starts.
	options map[core.DriverName]core.StartOptionsRecord
	// seen: the member ran this tool before.
	seen bool
}

func readRecordedStart(ctx context.Context, store ports.Store, id core.IdentityID, driver core.DriverName) (recordedStart, error) {
	read := recordedStart{options: map[core.DriverName]core.StartOptionsRecord{}}
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if read.identity, err = tx.Identities().FindByID(id); err != nil || read.identity == nil {
			return err
		}
		snapshot, err := tx.Bindings().ReadResume(id)
		if err != nil {
			return err
		}
		if snapshot != nil {
			read.resume = *snapshot
			read.current = restartView{resume: *snapshot}.current()
		}
		read.seen = read.current == driver
		if !read.seen && driver.HasNativeResumeRuntime() {
			choice, err := tx.Bindings().ReadResumeDriver(id, driver)
			if err != nil {
				return err
			}
			read.seen = choice != nil && choice.Selected != nil
		}
		for _, tool := range []core.DriverName{read.current, driver} {
			if tool == "" {
				continue
			}
			if read.options[tool], err = tx.Bindings().ReadStartOptions(id, tool); err != nil {
				return err
			}
		}
		return nil
	})
	return read, err
}

// learnStartOptions reads the options of a running agent from its process when
// they are not known, or when somebody started it by hand with other ones.
func learnStartOptions(ctx context.Context, root home.Root, store ports.Store, read *recordedStart) error {
	binding := read.resume.PriorBinding
	if read.current == "" || binding == nil || binding.Session.Runtime == nil {
		return nil
	}
	record := read.options[read.current]
	if record.Options != nil && processAlive(ctx, binding.Session.LaunchOwner) {
		return nil // TMT started it and wrote this record
	}
	found, ok := processStartOptions(ctx, root, read.current, *binding.Session.Runtime)
	if !ok || record.Options != nil && !learnsFrom(read.current, *record.Options, found) {
		return nil
	}
	if _, err := found.Document(); err != nil {
		return nil // too long to keep, so not known
	}
	return store.Write(ctx, func(tx ports.StoreTx) error {
		current, err := tx.Bindings().FindByIdentity(read.identity.ID)
		if err != nil {
			return err
		}
		stored, err := tx.Bindings().ReadStartOptions(read.identity.ID, read.current)
		if err != nil {
			return err
		}
		if current == nil || current.Session.Runtime == nil || *current.Session.Runtime != *binding.Session.Runtime ||
			!reflect.DeepEqual(stored, record) {
			// Another start came between, and wrote its own record. That happens
			// before its agent runs, so the old process can still be bound.
			read.options[read.current] = stored
			return nil
		}
		read.options[read.current] = core.StartOptionsRecord{Options: &found}
		return tx.Bindings().RecordStartOptions(read.identity.ID, read.current, found)
	})
}

// sameKept compares what the kept words mean, wherever they were typed. Their
// order counts: of two options for the same thing the last one can decide.
func sameKept(driver core.DriverName, a, b core.StartOptions) bool {
	meaning := func(options core.StartOptions) ([]string, bool) {
		words, ok := giveStartOptions(driver, options.Kept, nil, options.Folder, "", nil)
		var found []string
		for _, option := range startOptionTables[driver].split(words) {
			found = append(found, strings.Join(option.words, "\x00"))
		}
		return found, ok
	}
	left, known := meaning(a)
	right, alsoKnown := meaning(b)
	return known && alsoKnown && slices.Equal(left, right)
}

func sameOptions(driver core.DriverName, a, b core.StartOptions) bool {
	return sameKept(driver, a, b) && slices.Equal(a.Names, b.Names) && a.Unknown == b.Unknown
}

func startOptionsUnavailable() *output.Failure {
	return bindingFailure("IDENTITY_ERROR", "Could not access the member's start options. No agent was launched.", 1)
}

// startComparison is a start beside what is recorded for its member.
type startComparison struct {
	plan    *startOptionsPlan
	name    string
	read    recordedStart
	given   core.StartOptions
	missing missingOptions
	// changed: the typed words limit the member in another way than before.
	changed bool
}

func (c startComparison) target(driver core.DriverName) core.StartOptionsRecord {
	return c.read.options[driver]
}

// lasting: one agreement also counts for later starts that miss the same. A
// kept option that cannot be given is asked about at every start.
func (c startComparison) lasting() bool { return len(c.missing.kept) == 0 && !c.changed }

// open: somebody still has to agree to this start.
func (c startComparison) open(start memberStart) bool {
	if c.missing.none() && !c.changed {
		return false
	}
	digest := c.missing.digest()
	return digest != start.accepted && !(c.lasting() && digest == c.target(start.driver).Agreed)
}

// compareStartOptions finds what a start gives to the tool, and what it would
// not have. It asks nobody.
func (app application) compareStartOptions(ctx context.Context, root home.Root, store ports.Store, start memberStart,
) (compared startComparison, _ *output.Failure) {
	var preset []string
	if start.profile == "" {
		_, preset, _ = app.providers.ApplyCommand(string(start.driver), string(start.driver), nil)
	}
	words := start.words
	if len(words) == 0 && (start.typed || start.usesPreset) {
		words = preset
	}
	given, listed := readStartOptions(start.driver, words)
	if !listed {
		given.Unknown = len(words)
	}
	given.Folder = start.dir
	plan := &startOptionsPlan{driver: start.driver}
	if start.typed {
		if _, err := given.Document(); err != nil {
			failure := bindingFailure("START_OPTIONS_INVALID", "Could not keep the options of this start. No agent was launched.", 1)
			if errors.Is(err, core.ErrStartOptionsTooLong) {
				failure.Message = fmt.Sprintf("The options of this start are longer than the %d KiB that %s keeps for a later start. No agent was launched.",
					core.MaxStartOptionsBytes/1024, flavor.Binary)
				failure.Suggestion = "Put them in a settings file of the tool and give its path."
			}
			return compared, failure
		}
		plan.record = &given
	}
	compared.plan = plan
	if start.id == "" {
		return compared, nil
	}
	read, err := readRecordedStart(ctx, store, start.id, start.driver)
	if err == nil && read.identity != nil {
		err = learnStartOptions(ctx, root, store, &read)
	}
	if err != nil {
		return compared, startOptionsUnavailable()
	}
	if read.identity == nil {
		return compared, nil
	}
	var missing missingOptions
	if read.current != "" && read.current != start.driver {
		if options := read.options[read.current].Options; options != nil {
			missing.add(*options)
		} else {
			missing.unread = append(missing.unread, read.current)
		}
	}
	target := read.options[start.driver]
	switch {
	case target.Options == nil && read.seen:
		missing.unread = append(missing.unread, start.driver)
	case target.Options == nil:
	case start.typed:
		if !sameKept(start.driver, *target.Options, given) {
			missing.kept = append(missing.kept, target.Options.Kept...)
		}
		for _, option := range target.Options.Names {
			if !slices.Contains(given.Names, option) && !slices.Contains(missing.names, option) {
				missing.names = append(missing.names, option)
			}
		}
		missing.unknown += max(0, target.Options.Unknown-given.Unknown)
	case start.usesPreset && sameOptions(start.driver, *target.Options, given):
		// It was started with the launch preset, which this start uses too.
	default:
		plan.kept, plan.from = target.Options.Kept, target.Options.Folder
		var found []string
		if !start.usesPreset || len(target.Options.Kept)+len(target.Options.Names)+target.Options.Unknown > 0 {
			plan.preset, found = presetOptions(start.driver, preset, target.Options.Names, start.usesPreset)
			given = core.StartOptions{}
		}
		lost := core.StartOptions{Unknown: target.Options.Unknown}
		for _, option := range target.Options.Names {
			if !slices.Contains(found, option) {
				lost.Names = append(lost.Names, option)
			}
		}
		if _, ok := plan.give(start.dir, nil); !ok {
			lost.Kept, plan.kept = target.Options.Kept, nil
		}
		missing.add(lost)
	}
	if !start.typed && (target.Options == nil || len(given.Kept)+len(given.Names)+given.Unknown > 0) {
		plan.record = &given
	}
	compared.name, compared.read, compared.given, compared.missing = string(read.identity.Name), read, given, missing
	compared.changed = start.typed && target.Options != nil && !sameKept(start.driver, *target.Options, given)
	return compared, nil
}

// checkStartOptions decides what a start gives to the tool. It refuses a start
// that would miss an option, or have other limits than before, unless a person
// agreed to it.
func (app application) checkStartOptions(ctx context.Context, root home.Root, store ports.Store, start memberStart, stderr io.Writer,
) (*startOptionsPlan, *output.Failure) {
	compared, failure := app.compareStartOptions(ctx, root, store, start)
	if failure != nil {
		return nil, failure
	}
	plan, name, missing := compared.plan, compared.name, compared.missing
	if start.typed && app.caller.isPerson(ctx) {
		// A person decides, and sees what their words change.
		if len(missing.kept) > 0 || compared.changed {
			before, tool := missing.kept, start.driver
			if compared.read.current != "" {
				tool = compared.read.current
			}
			_ = warn(stderr, fmt.Sprintf("%s: the start options of %s change from `%s` to `%s`", flavor.Binary, name,
				strings.TrimSpace(string(tool)+" "+shownWords(before)), strings.TrimSpace(string(start.driver)+" "+shownWords(compared.given.Kept))))
		}
		return plan, nil
	}
	if missing.none() && !compared.changed {
		return plan, nil
	}
	plan.missing = missing.digest()
	if !compared.open(start) {
		return plan, nil
	}
	if start.typed {
		return nil, typedOptionsRefused(name, missing, compared.changed)
	}
	// This reads the environment and the parent processes, so it stops a
	// mistake. It does not prove who calls.
	person := app.caller.isPerson(ctx)
	if !person || !start.accept {
		if !person || start.unattended || !app.askMissingOptions(name, missing, stderr) {
			return nil, missingOptionsRefused(name, missing, start.again, person)
		}
		personAnswered(ctx)
	}
	if compared.lasting() {
		var agreed bool
		if err := store.Write(ctx, func(tx ports.StoreTx) (err error) {
			agreed, err = compared.read.agree(ctx, tx, start.driver, plan.missing)
			return err
		}); err != nil {
			return nil, calledOff(ctx, startOptionsUnavailable())
		}
		if !agreed {
			failure := bindingFailure("RUNTIME_CONFLICT", name+" was not started: its start options changed after they were shown.", 1)
			failure.Suggestion = "Run the same command again to see them."
			return nil, calledOff(ctx, failure)
		}
	}
	return plan, nil
}

// agree keeps a person's agreement for later starts, if the start is still
// wanted and the records are the ones that the person was asked about.
func (r recordedStart) agree(ctx context.Context, tx ports.StoreTx, driver core.DriverName, missing string) (bool, error) {
	snapshot, err := tx.Bindings().ReadResume(r.identity.ID)
	if err != nil {
		return false, err
	}
	if snapshot == nil {
		snapshot = new(core.ResumeSnapshot)
	}
	if (restartView{resume: *snapshot}).current() != r.current {
		return false, nil
	}
	for tool, shown := range r.options {
		stored, err := tx.Bindings().ReadStartOptions(r.identity.ID, tool)
		if err != nil || !reflect.DeepEqual(stored.Options, shown.Options) {
			return false, err
		}
	}
	if !storage.StillWanted(ctx) {
		return false, nil
	}
	return true, tx.Bindings().AgreeStartOptions(r.identity.ID, driver, missing)
}

func (app application) askMissingOptions(name string, missing missingOptions, stderr io.Writer) bool {
	return app.askAboutStart(fmt.Sprintf("%s: %s\n", name, missing.shown()), "Start it like this?", stderr)
}

// askAboutStart shows a person at this terminal what a start would miss, and
// asks. Without a terminal the answer is no.
func (app application) askAboutStart(shown, question string, stderr io.Writer) bool {
	diagnostic, ok := stderr.(*os.File)
	if app.stdin == nil || !ok || clistyle.DetectInteraction(false, app.stdin, nil, diagnostic).Prompt() != clistyle.Interactive {
		return false
	}
	if _, err := io.WriteString(stderr, shown); err != nil {
		return false
	}
	return askYesOrNo(app.stdin, stderr, question)
}

// askYesOrNo asks until a person types one of both, as an Enter pressed in a
// hurry is no answer. An input that ends is a no.
func askYesOrNo(input io.Reader, out io.Writer, question string) bool {
	for {
		if err := process.WriteQuestion(input, out, question+" [y/n] "); err != nil {
			return false
		}
		answer, enter, err := readAnswerLine(input)
		if err != nil {
			return false
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "y", "yes":
			return true
		case "n", "no":
			return false
		}
		if !enter {
			return false
		}
		question = "Type y or n, then Enter."
	}
}

func missingOptionsRefused(name string, missing missingOptions, again string, person bool) *output.Failure {
	failure := bindingFailure("START_OPTIONS_MISSING", fmt.Sprintf("%s was not started, and nothing was stopped. %s", name, missing), 5)
	failure.Suggestion = "To start it like this, run: " + again
	if !person {
		failure.Suggestion = "Only a person can agree to this. They can run: " + again
	}
	return failure
}

func typedOptionsRefused(name string, missing missingOptions, changed bool) *output.Failure {
	reason := missing.String()
	if changed && len(missing.kept) == 0 {
		reason = "It was started with other options for what it may do."
	}
	failure := bindingFailure("START_OPTIONS_CHANGED", fmt.Sprintf("%s was not started. %s Only a person changes the start options of a member.", name, reason), 5)
	failure.Suggestion = "Start it with its own options: " + flavor.Binary + " resume -- " + core.CommandWord(name)
	return failure
}

// recordStartOptions writes what this start gives, just before the agent starts.
// A start that another one has replaced writes nothing: stillThisStart refuses it.
func recordStartOptions(ctx context.Context, store ports.Store, binding core.Binding, owner core.ProcessIncarnation, plan *startOptionsPlan, nowMs uint64) error {
	if plan.record == nil {
		return nil
	}
	return store.Write(ctx, func(tx ports.StoreTx) error {
		owns, err := ownsStart(tx, binding, &owner, nowMs)
		if err != nil || !owns {
			return err
		}
		return tx.Bindings().RecordStartOptions(binding.IdentityID, plan.driver, *plan.record)
	})
}

// checkRunOptions checks what `run` is about to start. typed: the command gave
// the tool; otherwise it starts the member again with the tool it had.
func (app application) checkRunOptions(ctx context.Context, root home.Root, inv invocation, typed, unattended bool, stderr io.Writer,
) (*startOptionsPlan, *output.Failure) {
	driver := core.DriverName(filepath.Base(inv.operands[1]))
	if !freshRelaunchable(driver) {
		return nil, nil
	}
	profile, failure := launchProfile(inv)
	if failure != nil {
		return nil, failure
	}
	dir, err := os.Getwd()
	if err != nil {
		return nil, bindingFailure("RUN_LAUNCH_FAILED", "Could not resolve the working directory. No agent was launched.", 1)
	}
	start := memberStart{driver: driver, typed: typed, words: inv.operands[2:], usesPreset: true, profile: profile, dir: dir,
		accept: inv.has(acceptMissingOptions), unattended: unattended,
		again: flavor.Binary + " run --" + acceptMissingOptions + " -- " + core.CommandWord(inv.operands[0])}
	var plan *startOptionsPlan
	failure = app.withLaunchStore(ctx, root, func(store ports.Store) *output.Failure {
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			identity, err := core.ResolveIdentity(tx.Identities(), inv.operands[0])
			if err == nil && identity != nil {
				start.id = identity.ID
			}
			var refused *output.Failure
			if errors.As(err, &refused) {
				return nil // the bind says why the name cannot be used
			}
			return err
		}); err != nil {
			return bindingRejected(err)
		}
		var failure *output.Failure
		plan, failure = app.checkStartOptions(ctx, root, store, start, stderr)
		return failure
	})
	return plan, failure
}

func (app application) withLaunchStore(ctx context.Context, root home.Root, run func(ports.Store) *output.Failure) *output.Failure {
	if app.store != nil {
		return run(app.store)
	}
	opened, err := storage.Open(ctx, root)
	if err != nil {
		return launchStorageFailure(root, err)
	}
	defer opened.Close()
	return run(opened)
}

// checkResumeOptions checks what a resume in any form is about to start. A
// person's yes also counts for a second look by the same command.
func (app application) checkResumeOptions(ctx context.Context, root home.Root, store ports.Store, inv invocation,
	snapshot *core.ResumeSnapshot, driver core.DriverName, unattended bool, stderr io.Writer,
) (*startOptionsPlan, *output.Failure) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, bindingFailure("RUN_LAUNCH_FAILED", "Could not resolve the working directory. No agent was launched.", 1)
	}
	var folder conversationFolder
	if !inv.has("new") {
		exact, err := exactConversation(ctx, store, snapshot, driver)
		if err != nil {
			return nil, startOptionsUnavailable()
		}
		if exact != nil {
			var failure *output.Failure
			if folder, failure = app.findConversationFolder(ctx, root, store, exact, dir); failure != nil {
				return nil, failure
			}
			if folder.path != "" {
				dir = folder.path
			}
		}
	}
	start := memberStart{id: snapshot.Identity.ID, driver: driver, profile: snapshot.Profile(), dir: dir,
		accept: inv.has(acceptMissingOptions), unattended: unattended, again: resumeAgain(inv, string(snapshot.Identity.Name))}
	if inv.has("operation") {
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			operation, err := readOperation(tx, snapshot.Identity.ID)
			if operation != nil && operation.ID == inv.options["operation"] {
				start.accepted = operation.Accepted
			}
			return err
		}); err != nil {
			return nil, startOptionsUnavailable()
		}
	}
	plan, failure := app.checkStartOptions(ctx, root, store, start, stderr)
	if failure != nil {
		return nil, failure
	}
	plan.folder = folder
	if plan.missing != "" && start.accepted == "" {
		inv.options[acceptMissingOptions] = ""
	}
	return plan, nil
}

// resumeAgain is the same resume with a person's agreement.
func resumeAgain(inv invocation, name string) string {
	return resumeWith(inv, acceptMissingOptions, name)
}

// resumeWith is the same resume with one more option.
func resumeWith(inv invocation, added, name string) string {
	command := flavor.Binary + " resume --" + added
	if inv.has("host") {
		host := inv.options["host"]
		if inv.headless {
			host = core.HeadlessHost
		}
		command += " --host " + core.CommandWord(host)
	}
	if inv.has("driver") {
		command += " --driver " + core.CommandWord(inv.options["driver"])
	}
	for _, option := range []string{"move", "now", "new", "no-channel", "channel", acceptMissingOptions} {
		if inv.has(option) && option != added {
			command += " --" + option
		}
	}
	for _, option := range []string{"model", "effort"} {
		if inv.has(option) {
			command += " --" + option + " " + core.CommandWord(inv.options[option])
		}
	}
	return command + " -- " + core.CommandWord(name)
}

// checkFreshOptions checks a resume that starts a new conversation, and returns
// the words that its launch gives after the tool.
func (app application) checkFreshOptions(ctx context.Context, root home.Root, store ports.Store, inv invocation,
	snapshot *core.ResumeSnapshot, driver core.DriverName, stderr io.Writer,
) (*startOptionsPlan, []string, *output.Failure) {
	plan, failure := app.checkResumeOptions(ctx, root, store, inv, snapshot, driver, inBuiltIn(app), stderr)
	if failure != nil {
		return nil, nil, failure
	}
	dir, _ := os.Getwd()
	words, ok := plan.give(dir, nil)
	if !ok {
		return nil, nil, startOptionsUnavailable()
	}
	return plan, words, nil
}

// inBuiltIn: whoever opened this terminal has answered, and may not look at it.
func inBuiltIn(app application) bool {
	pane, _ := app.caller.lookup("TMT_PTY_PANE")
	return pane != ""
}

// checkBuiltInStart asks before a built-in terminal opens. The command that runs
// in the terminal checks once more, and cannot ask there. folder is where the
// terminal opens, or "" for the current folder.
func (app application) checkBuiltInStart(ctx context.Context, root home.Root, inv invocation, resume bool, name string, stderr io.Writer) (folder string, _ *output.Failure) {
	if !resume {
		typed := len(inv.operands) > 1
		selected, autoNamed, failure := app.selectRunCommand(ctx, root, inv)
		if failure != nil || autoNamed {
			return "", nil // a new member, or the command in the terminal says why not
		}
		plan, failure := app.checkRunOptions(ctx, root, selected, typed, false, stderr)
		if failure == nil && plan != nil && plan.missing != "" {
			inv.options[acceptMissingOptions] = ""
		}
		return "", failure
	}
	failure := app.withLaunchStore(ctx, root, func(store ports.Store) *output.Failure {
		snapshot, failure := readResumeSnapshot(ctx, store, identitySelection{explicit: &name}, false)
		if failure != nil {
			return nil // the command in the terminal says why not
		}
		driver := freshDriver(snapshot)
		if inv.has("driver") {
			driver = new(core.DriverName(inv.options["driver"]))
		}
		if driver == nil || !freshRelaunchable(*driver) {
			return nil
		}
		plan, failure := app.checkResumeOptions(ctx, root, store, inv, snapshot, *driver, false, stderr)
		if failure == nil {
			failure = app.confirmMoveFirst(ctx, root, store, inv, *snapshot, stderr)
		}
		if failure == nil && plan.folder.path != "" {
			folder = plan.folder.path
			_, _ = fmt.Fprintln(stderr, startsInText(snapshot.Identity.Name, folder))
		}
		return failure
	})
	return folder, failure
}

// checkRestartOptions checks what a restart is about to start: when it is asked
// for, and by its worker before anything reaches the old agent.
func (app application) checkRestartOptions(ctx context.Context, root home.Root, view restartView, operation *core.MemberOperation,
	inv invocation, stderr io.Writer,
) (*startOptionsPlan, *output.Failure) {
	providers, failure := readLaunchProviders(root)
	if failure != nil {
		return nil, failure
	}
	app.providers = providers
	if failure := app.checkRestartSource(ctx, root, view, operation); failure != nil {
		return nil, failure
	}
	if operation.Worker == nil && (operation.Unstarted || view.resume.Selected == nil) {
		operation.Blank = app.nothingToHandOver(ctx, root, view)
	}
	if !operation.Fresh {
		exact, err := exactConversation(ctx, app.store, &view.resume, operation.Driver)
		if err != nil {
			return nil, startOptionsUnavailable()
		}
		if exact != nil {
			if _, failure := app.findConversationFolder(ctx, root, app.store, exact, ""); failure != nil {
				return nil, failure
			}
		}
	}
	again := restartAgain(operation)
	start := memberStart{id: view.identity.ID, driver: operation.Driver,
		// The start itself knows its folder. Here a kept folder only has to be
		// one that can be given anywhere.
		profile: view.resume.Profile(), dir: string(filepath.Separator), again: again + " -- " + core.CommandWord(string(view.identity.Name)),
		accept: inv.has(acceptMissingOptions), accepted: operation.Accepted}
	return app.checkStartOptions(ctx, root, app.store, start, stderr)
}

// restartAgain preserves the requested destination and timing when a start needs consent.
func restartAgain(operation *core.MemberOperation) string {
	again := flavor.Binary + " restart --" + acceptMissingOptions
	if operation.Moves() {
		again += " --host " + core.CommandWord(operation.Host)
		if !operation.WhenIdle {
			again += " --now"
		}
	} else if operation.WhenIdle {
		again += " --when-idle"
	}
	if operation.Driver != operation.From {
		again += " --driver " + core.CommandWord(string(operation.Driver))
	}
	for _, option := range [][2]string{{"--model", operation.Model}, {"--effort", operation.Effort}} {
		if option[1] != "" {
			again += " " + option[0] + " " + core.CommandWord(option[1])
		}
	}
	if operation.Fresh {
		again += " --new"
	}
	return again
}
