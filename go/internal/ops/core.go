package ops

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Core reaches TMT only through the tmt executable: its argv commands with
// --json and versioned `tmt api` requests (core.rs). Core owns authoritative
// state; Ops never opens Core's store.
type Core struct {
	executable string
	// stop, when set, cancels a call (a superseded board load).
	stop func() bool
	// between, when set, refuses the next request without cutting one in
	// flight: a read whose selection moved on stops at its next call and
	// the board API session stays open.
	between func() bool
	// The reminder hook owns a single deadline and process group for all calls.
	deadline time.Time
	reader   *boardAPIReader
	// heard, on a read job's Core, sums what it asked Core and heard back.
	heard *readEcho
}

const (
	coreTimeout     = 15 * time.Second
	coreOutputLimit = 16 * 1024 * 1024
	configLookupEnv = "TMT_OPS_CONFIG_LOOKUP"
)

func unavailable(message string) *SquadError { return newError("SQUAD_CORE_UNAVAILABLE", message) }

// superseded is a call the caller's cancellation interrupted.
func superseded() *SquadError {
	err := unavailable("The board load was superseded.")
	err.Cancelled = true
	return err
}

// Cancellable is this Core whose calls stop once stop reports true.
// Between is a copy whose requests stop starting once gone reports true.
func (c *Core) Between(gone func() bool) *Core {
	copied := *c
	copied.between = gone
	return &copied
}

func (c *Core) Cancellable(stop func() bool) *Core {
	copied := *c
	copied.stop = stop
	return &copied
}

// DiscoverCore is discoverCore for internal/ops/run.
func DiscoverCore() (*Core, *SquadError) { return discoverCore() }

// discoverCore: extension dispatch supplies TMT_EXECUTABLE; a direct run
// falls back to the first executable tmt on PATH.
func discoverCore() (*Core, *SquadError) {
	supplied, given := invoke.LookupEnv("TMT_EXECUTABLE")
	path, _ := invoke.LookupEnv("PATH")
	return discoverCoreWith(supplied, given, path)
}

func discoverCoreWith(supplied string, given bool, search string) (*Core, *SquadError) {
	executable := ""
	switch {
	case given && filepath.IsAbs(supplied):
		executable = supplied
	case given:
		return nil, unavailable("TMT_EXECUTABLE must be an absolute path.")
	default:
		for _, directory := range filepath.SplitList(search) {
			candidate := filepath.Join(directory, "tmt")
			if directory == "" {
				candidate = "tmt"
			}
			if invoke.IsExecutable(candidate) {
				executable = candidate
				break
			}
		}
	}
	if executable == "" {
		return nil, unavailable("Could not find the tmt executable; run through `tmt ops squad`.")
	}
	if err := rejectSelf(executable); err != nil {
		return nil, err
	}
	return &Core{executable: executable}, nil
}

// rejectSelf refuses an executable that is this program: config loading
// would otherwise call itself recursively.
func rejectSelf(selected string) *SquadError {
	current, err := os.Executable()
	if err != nil {
		return unavailable("Could not identify Squad's executable to verify TMT_EXECUTABLE.")
	}
	a, errA := filepath.EvalSymlinks(selected)
	b, errB := filepath.EvalSymlinks(current)
	samePath := errA == nil && errB == nil && a == b
	sameFile := false
	if x, err := os.Stat(selected); err == nil {
		if y, err := os.Stat(current); err == nil {
			sameFile = os.SameFile(x, y)
		}
	}
	if samePath || sameFile {
		return unavailable("TMT_EXECUTABLE (or tmt on PATH) selects Squad itself; select the Core tmt executable.")
	}
	return nil
}

// Executable is the tmt this invocation reaches.
func (c *Core) Executable() string { return c.executable }

type finished struct {
	success bool
	code    int
	stdout  []byte
	stderr  []byte
}

func invocationError(err *invoke.Error) *SquadError {
	switch err.Kind {
	case invoke.FailureSpawn:
		return unavailable("Could not start tmt.")
	case invoke.FailureDeadline:
		return unavailable("tmt did not finish in time; the outcome is unknown.")
	case invoke.FailureOutputLimit:
		return unavailable("tmt output exceeded squad's bound.")
	case invoke.FailureInterrupted:
		return superseded()
	}
	return unavailable("Could not read tmt output; the outcome is unknown.")
}

func (c *Core) callDeadline(timeout time.Duration) time.Time {
	if !c.deadline.IsZero() {
		return c.deadline
	}
	return time.Now().Add(timeout)
}

// A failed exchange or close can leave a child in the hook's group.
// Never disarm the group watchdog with an unsupervised child.
func stopInheritedChild(err *invoke.Error) {
	if err != nil && err.Cleanup == invoke.CleanupCallerOwned && sys.OwnsProcessGroup() {
		_ = sys.KillChildGroup(os.Getpid())
	}
}

func (c *Core) finish(argv []string, input []byte, timeout time.Duration, env invoke.Environment) (*finished, *SquadError) {
	deadline := c.callDeadline(timeout)
	launch := invoke.LaunchOptions{Environment: env}
	if !c.deadline.IsZero() {
		launch.Group = invoke.InheritCallerGroup
	}
	output, err := invoke.Run(invoke.Request{
		Program: c.executable, Args: argv, Input: input, Deadline: deadline,
		MaxStreamBytes: coreOutputLimit, Launch: launch,
	}, c.stop)
	if err == nil {
		c.heard.process(argv, input, output.Stdout, output.Stderr, output.Status.Code)
	} else {
		c.heard.exchange(nil, nil, false)
	}
	if err != nil {
		stopInheritedChild(err)
		return nil, invocationError(err)
	}
	return &finished{success: output.Status.Success(), code: output.Status.Code, stdout: output.Stdout, stderr: output.Stderr}, nil
}

// coreDocument is the JSON document a finished call printed, or its error.
func coreDocument(f *finished) (any, *SquadError) {
	document, err := Decode(f.stdout)
	if err != nil {
		return nil, unavailable("tmt returned no JSON document.")
	}
	if f.success {
		return document, nil
	}
	return nil, resourceError(document)
}

func resourceError(document any) *SquadError {
	code, okCode := Str(Path(document, "error", "code"))
	message, okMessage := Str(Path(document, "error", "message"))
	if !okCode || !okMessage {
		return unavailable("tmt failed without a structured error.")
	}
	failure := newError(code, message)
	if signalled, ok := Bool(Path(document, "error", "signalled")); ok {
		failure.Signalled = &signalled
	}
	failure.Current = Path(document, "error", "current")
	failure.Agent = Path(document, "error", "agent")
	failure.Seen = Path(document, "error", "seen")
	if programs, ok := Path(document, "error", "programs").([]any); ok {
		for _, program := range programs {
			if name, ok := Str(program); ok {
				failure.Programs = append(failure.Programs, name)
			}
		}
	}
	failure.Request, _ = Str(Path(document, "requestId"))
	failure.Suggestion, _ = Str(Path(document, "error", "suggestion"))
	failure.Fix, _ = Str(Path(document, "error", "fix"))
	return failure
}

// Succeeds runs `tmt <argv>` exactly as given and reports a zero exit.
func (c *Core) Succeeds(argv []string) (bool, *SquadError) {
	f, err := c.finish(argv, nil, coreTimeout, invoke.Environment{})
	if err != nil {
		return false, err
	}
	return f.success, nil
}

// Text runs `tmt <args>` in human mode; a failure is its first stderr line
// without the error: mark, under COMMAND_FAILED.
func (c *Core) Text(args ...string) (string, *SquadError) {
	f, err := c.finish(args, nil, coreTimeout, invoke.Environment{})
	if err != nil {
		return "", err
	}
	if f.success {
		return invoke.LossyUTF8(string(f.stdout)), nil
	}
	message := "tmt failed without a message."
	for _, line := range strings.Split(invoke.LossyUTF8(string(f.stderr)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			message = strings.TrimSpace(strings.TrimPrefix(line, "error:"))
			break
		}
	}
	return "", newError("COMMAND_FAILED", message)
}

// JSON runs `tmt <args> --json` and returns its document or Core's error.
func (c *Core) JSON(args ...string) (any, *SquadError) {
	f, err := c.finish(append(append([]string{}, args...), "--json"), nil, coreTimeout, invoke.Environment{})
	if err != nil {
		return nil, err
	}
	return coreDocument(f)
}

// ResumeShow is `tmt resume --show -- <identity>`: the recorded launch.
func (c *Core) ResumeShow(identity string) (any, *SquadError) {
	f, err := c.finish([]string{"resume", "--show", "--", identity}, nil, 5*time.Second, invoke.Environment{})
	if err != nil {
		return nil, err
	}
	return coreDocument(f)
}

// JSONFinished runs `tmt <args> --json` bounded by within and returns its
// document with whether it exited zero: a partial result still prints one.
// An error document is returned as the document.
func (c *Core) JSONFinished(args []string, within time.Duration) (any, bool, *SquadError) {
	return c.finishedDocument(append(append([]string{}, args...), "--json"), within)
}

func (c *Core) finishedDocument(argv []string, within time.Duration) (any, bool, *SquadError) {
	f, err := c.finish(argv, nil, within, invoke.Environment{})
	if err != nil {
		return nil, false, err
	}
	document, decodeErr := Decode(f.stdout)
	if decodeErr != nil {
		return nil, false, unavailable("tmt returned no JSON document.")
	}
	return document, f.success, nil
}

// JSONWithin is JSON bounded by within.
func (c *Core) JSONWithin(args []string, within time.Duration) (any, *SquadError) {
	f, err := c.finish(append(append([]string{}, args...), "--json"), nil, within, invoke.Environment{})
	if err != nil {
		return nil, err
	}
	return coreDocument(f)
}

// JSONWithOperands puts operands after -- so text starting with - is never
// read as an option.
func (c *Core) JSONWithOperands(args, operands []string) (any, *SquadError) {
	argv := append(append(append([]string{}, args...), "--json", "--"), operands...)
	f, err := c.finish(argv, nil, coreTimeout, invoke.Environment{})
	if err != nil {
		return nil, err
	}
	return coreDocument(f)
}

func configLookupEnvironment() invoke.Environment {
	return invoke.Environment{Kind: invoke.InheritWith, Values: [][2]string{{configLookupEnv, "1"}}}
}

// ConfigShow is `tmt config show --json` with the reentry marker.
func (c *Core) ConfigShow() (any, *SquadError) {
	if _, set := invoke.LookupEnv(configLookupEnv); set {
		return nil, unavailable("Core configuration lookup reentered Ops; select the Core tmt executable.")
	}
	env := configLookupEnvironment()
	f, err := c.finish([]string{"config", "show", "--json"}, nil, coreTimeout, env)
	if err != nil {
		return nil, err
	}
	return coreDocument(f)
}

// API is one versioned `tmt api` request.
func (c *Core) API(operation string, input any) (any, *SquadError) {
	value, err := c.apiRequest(Obj("version", Num(1), "operation", operation, "input", input), coreTimeout)
	return value, c.boardRefusal(operation, err)
}

// The reader belongs to one board read lane. Its cancellable Core copy
// shares ownership with the caller that joins the lane.
type boardAPIReader struct {
	channel *invoke.LineChannel
	failure *SquadError
}

// BoardReader scopes a persistent public API session to the serial read lane.
func (c *Core) BoardReader() *Core { return &Core{executable: c.executable, reader: &boardAPIReader{}} }

// withReader runs one command's reads on one API session, so that a read of
// every squad starts one tmt process and not one for each request.
func withReader[T any](read func(*Core) (T, *SquadError)) (T, *SquadError) {
	core, err := discoverCore()
	if err != nil {
		var none T
		return none, err
	}
	return readSession(core, read)
}

// readSession is withReader for a Core that the command already has.
func readSession[T any](core *Core, read func(*Core) (T, *SquadError)) (T, *SquadError) {
	var none T
	reader := core.BoardReader()
	result, err := read(reader)
	if closeErr := reader.CloseReader(); closeErr != nil {
		return none, closeErr
	}
	if err != nil {
		return none, err
	}
	return result, nil
}

// CloseReader joins the session after the lane stops and before any exec.
func (c *Core) CloseReader() *SquadError {
	r := c.reader
	if r.channel != nil {
		_, err := r.channel.Close(c.callDeadline(coreTimeout), nil)
		r.channel = nil
		r.checkCleanup(err)
	}
	return r.failure
}

func (r *boardAPIReader) checkCleanup(err *invoke.Error) {
	stopInheritedChild(err)
	if err != nil && err.Cleanup == invoke.CleanupUnconfirmed {
		r.failure = unavailable("Could not confirm that the board API session stopped.")
	}
}

func (c *Core) readFrame(request *Object, timeout time.Duration) (any, *SquadError) {
	deadline := c.callDeadline(timeout)
	r := c.reader
	if r.failure != nil {
		return nil, r.failure
	}
	if r.channel == nil {
		channel, err := c.openAPIChannel(deadline, c.stop)
		if err != nil {
			return nil, invocationError(err)
		}
		r.channel = channel
	}
	sent := []byte(Encode(request))
	frame, err := r.channel.Exchange(sent, deadline, c.stop)
	c.heard.exchange(sent, frame, err == nil)
	if err != nil {
		r.checkCleanup(err)
		c.CloseReader()
		return nil, invocationError(err)
	}
	doc, failure := coreDocument(&finished{stdout: frame, success: true})
	if failure == nil && Path(doc, "error") != nil {
		return nil, resourceError(doc)
	}
	return doc, failure
}

// APIWithin is one versioned `tmt api` request bounded by within.
func (c *Core) APIWithin(operation string, input any, within time.Duration) (any, *SquadError) {
	value, err := c.apiRequest(Obj("version", Num(1), "operation", operation, "input", input), within)
	return value, c.boardRefusal(operation, err)
}

// APIWrite attributes its originator: an identity, or anonymous.
func (c *Core) APIWrite(operation string, input any, identity string) (any, *SquadError) {
	return c.APIWriteWithin(operation, input, identity, coreTimeout)
}

// APIWriteWithin is APIWrite bounded by within.
func (c *Core) APIWriteWithin(operation string, input any, identity string, within time.Duration) (any, *SquadError) {
	request := Obj("version", Num(1), "operation", operation, "input", input)
	if identity != "" {
		request.Set("identity", identity)
	} else {
		request.Set("originator", "anonymous")
	}
	return c.apiRequest(request, within)
}

func (c *Core) apiRequest(request *Object, timeout time.Duration) (any, *SquadError) {
	if c.stop != nil && c.stop() || c.between != nil && c.between() {
		return nil, superseded()
	}
	if !c.deadline.IsZero() && !time.Now().Before(c.deadline) || c.deadline.IsZero() && timeout <= 0 {
		return nil, unavailable("tmt did not finish in time; the outcome is unknown.")
	}
	if c.reader != nil {
		return c.readFrame(request, timeout)
	}
	f, err := c.finish([]string{"api"}, []byte(Encode(request)), timeout, invoke.Environment{})
	if err != nil {
		return nil, err
	}
	return coreDocument(f)
}
