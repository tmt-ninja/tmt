// Package colabcmd implements the Colab extension's public command surface.
package colabcmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/term"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

var Version = "0.1.0-dev"

// shareService runs a Colab share service. A released build has none.
var shareService func(args []string, stdout, stderr io.Writer, app fs.FS) int

type object = map[string]any
type command struct {
	root, core, exe string
	stdin           io.Reader
	out, stderr     io.Writer
	app             fs.FS
	json            bool
	stop            atomic.Bool
	// caller is who the running block command acts for.
	caller blockCaller
	// start replaces the background start in a test.
	start func(serveOptions) (object, error)
	// ask puts a yes or no question to the person at the terminal; nil when
	// an agent or a script runs the command.
	ask func(question string) (bool, error)
	// reads puts a question whose answer is a word, under the same rule.
	reads func(question string) (string, error)
	// hidden is reads for a secret: nothing of the answer is shown.
	hidden func(question string) (string, error)
	// person tells whether a person runs the command; nil asks Core.
	person func() bool
}

// humanRequired refuses an agent what only a person decides. command is what
// the agent shows them.
type humanRequired struct{ command string }

func (e *humanRequired) Error() string {
	return "Only a person can do this, so nothing was changed. Show them this command to run in their own terminal: tmt page " + e.command
}

// terminalReads returns the reads of a command that a person runs at a terminal.
func terminalReads(json bool, stdin io.Reader, stderr io.Writer) func(string) (string, error) {
	in, _ := stdin.(*os.File)
	errs, _ := stderr.(*os.File)
	if os.Getenv("TMT_AGENT") != "" || clistyle.DetectInteraction(json, in, nil, errs).Prompt() != clistyle.Interactive {
		return nil
	}
	return func(question string) (string, error) {
		if err := process.WriteQuestion(in, errs, question); err != nil {
			return "", err
		}
		line, err := bufio.NewReader(io.LimitReader(in, 512)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimSpace(line), nil
	}
}

func Run(args []string, stdin io.Reader, stdout, stderr io.Writer, app fs.FS) int {
	if len(args) > 0 && args[0] == "__tmt-hooks" {
		return agentHook(args[1:], stdin, stdout)
	}

	if len(args) > 0 && args[0] == "share-service" && shareService != nil {
		return shareService(args[1:], stdout, stderr, app)
	}
	if len(args) > 0 && args[0] == "__decoder" {
		return colabdecoder.RunChild(args[1:], stdin, stdout, stderr)
	}
	if len(args) == 1 && (args[0] == "--version" || args[0] == "-V") {
		fmt.Fprintln(stdout, "page", Version)
		return 0
	}
	if len(args) > 0 && args[0] == "skill" && !slices.Contains(args, "--help") && !slices.Contains(args, "-h") {
		if err := printSkill(stdout, app, args[1:]); err != nil {
			fmt.Fprintln(stderr, "COLAB_ERROR:", (&command{}).refusalText(args, "COLAB_ERROR", err, err.Error()))
			return 1
		}
		return 0
	}
	if len(args) == 0 || slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		asked := slices.DeleteFunc(withoutJSON(args), func(arg string) bool { return arg == "--help" || arg == "-h" })
		text, ok := helpText(asked)
		if !ok {
			fmt.Fprintln(stderr, text)
			return 1
		}
		fmt.Fprintln(stdout, text)
		return 0
	}
	if app != nil {
		app = commandAssets{app}
	}
	c := &command{stdin: stdin, out: stdout, stderr: stderr, app: app, json: slices.Contains(args, "--json")}
	if c.reads = terminalReads(c.json, stdin, stderr); c.reads != nil {
		c.ask = func(question string) (bool, error) {
			answer, err := c.reads(question)
			answer = strings.ToLower(answer)
			return answer == "y" || answer == "yes", err
		}
		c.hidden = func(question string) (string, error) {
			if err := process.WriteQuestion(stdin, stderr, question); err != nil {
				return "", err
			}
			raw, err := term.ReadPassword(int(stdin.(*os.File).Fd()))
			_, _ = io.WriteString(stderr, "\n")
			return strings.TrimSpace(string(raw)), err
		}
	}
	if err := c.execute(args); err != nil {
		code, msg := c.refusal(args, err)
		var diagrams *colabschema.DiagramRefused
		errors.As(err, &diagrams)
		// A page check refusal carries its whole report, on stdout as Rust
		// prints it, so a script reads the findings with the error.
		var cleanup *releaseFailure
		errors.As(err, &cleanup)
		var checked *checkRefusal
		if errors.As(err, &checked) {
			if c.json {
				checked.report["error"] = object{"code": checked.code, "message": checked.message}
				if cleanup != nil {
					checked.report["lockRelease"] = cleanup.report
				}
				json.NewEncoder(stdout).Encode(checked.report)
			} else {
				fmt.Fprintln(stderr, checked.code+":", checked.message)
				if cleanup != nil {
					fmt.Fprintln(stderr, cleanup.report["warning"])
				}
			}
			return 1
		}
		var reclaim *cleanupFailure
		if errors.As(err, &reclaim) {
			code = "COLAB_UNAVAILABLE"
			if c.json {
				json.NewEncoder(stderr).Encode(reclaim.report)
				return 1
			}
		}
		var conflict *orderConflict
		if errors.As(err, &conflict) {
			code = "COLAB_ORDER_CONFLICT"
			if c.json {
				json.NewEncoder(stderr).Encode(object{"error": object{"code": code, "message": msg, "current": conflict.current}})
				return 1
			}
		}
		if c.json {
			failure := object{"code": code, "message": msg}
			var check *serve.PageCheckError
			if errors.As(err, &check) {
				failure["check"] = check.Report
			}
			if cleanup != nil {
				failure["lockRelease"] = cleanup.report
			}
			var link *serve.LinkRefused
			if errors.As(err, &link) && link.Reason != "" {
				failure["reason"] = link.Reason
			}
			if diagrams != nil {
				failure["findings"] = diagrams.Findings
			}
			json.NewEncoder(stderr).Encode(failure)
		} else {
			fmt.Fprintln(stderr, code+":", msg)
		}
		return 1
	}
	return 0
}

// refusal is the stable code of a failed command, and what a reader is told.
func (c *command) refusal(args []string, err error) (string, string) {
	code := "COLAB_ERROR"
	msg := err.Error()
	if errors.Is(err, colabstore.ErrCapacity) {
		code = "COLAB_CAPACITY"
	}
	if errors.Is(err, colabstore.ErrSpaceFull) {
		code = "COLAB_SPACE_FULL"
	}
	if errors.Is(err, page.ErrSourcePublication) {
		code = "COLAB_EXPORT_FAILED"
	}
	if errors.Is(err, errInputInvalid) {
		code = "COLAB_INPUT_INVALID"
	}
	for _, cause := range []error{errLockHeld, errRegionLocked, errNoHolder, errLockRequired} {
		if errors.Is(err, cause) {
			code = cause.Error()
		}
	}
	if errors.Is(err, errPatchConflict) {
		code = "COLAB_PATCH_CONFLICT"
	}
	if errors.Is(err, serve.ErrBackup) {
		code = "COLAB_BACKUP_FAILED"
	}
	if errors.Is(err, serve.ErrNotServing) {
		code = "COLAB_UNAVAILABLE"
	}
	if errors.Is(err, colabstore.ErrDenied) {
		code = "COLAB_DENIED"
	}
	if errors.Is(err, colabstore.ErrUnsigned) {
		code = "COLAB_LINK_STOPPED"
	}
	if errors.Is(err, page.ErrKeyStuck) {
		code = page.ErrKeyStuck.Error()
	}
	if codedRefusal.MatchString(msg) {
		code = msg
	}
	var said *worded
	if errors.As(err, &said) && codedRefusal.MatchString(said.cause.Error()) {
		code = said.cause.Error()
	}
	if errors.Is(err, colabstore.ErrConflict) && code == "COLAB_ERROR" {
		code = "COLAB_STALE_BASE"
	}
	if own := ownCode(msg); own != "" && code == "COLAB_ERROR" {
		code = own
	}
	var start *extserve.StartupError
	if errors.As(err, &start) {
		code, msg = start.Code, start.Message
	}
	var diagrams *colabschema.DiagramRefused
	if errors.As(err, &diagrams) {
		code = "COLAB_INPUT_INVALID"
	}
	var refused *colabschema.BlockRefused
	if errors.As(err, &refused) {
		code = refused.Code
	}
	var link *serve.LinkRefused
	if errors.As(err, &link) {
		code = serve.ErrLinkRefused.Error()
		if said == nil {
			msg = linkText(args, link)
		}
	}
	var person *humanRequired
	if errors.As(err, &person) {
		return "HUMAN_REQUIRED", msg
	}
	return code, c.refusalText(args, code, err, msg)
}

func (c *command) execute(args []string) (err error) {
	if args[0] == "block" {
		plain := withoutJSON(args)
		if len(plain) > 1 && plain[1] == "types" {
			if len(plain) != 2 {
				return errInputInvalid
			}
			return c.blockTypes()
		}
	}
	var options serveOptions
	var h *extserve.Handoff
	if args[0] == "serve" {
		var err error
		options, err = parseServe(args[1:])
		if err != nil {
			return err
		}
	}
	signals := extserve.RegisterSignals(&c.stop, options.launch)
	defer signals.Close()
	if options.worker {
		var failure *extserve.StartupError
		h, failure = extserve.Adopt(&handshake, &c.stop)
		if failure != nil {
			return failure
		}
		defer h.Close()
	}
	if err := c.resolve(); err != nil {
		if h != nil {
			h.Fail(extserve.NewStartupError("COLAB_START_FAILED", err.Error()), true)
		}
		return err
	}
	ctx := signals.Context()
	if args[0] != "stop" && !options.worker && !options.upgrade {
		defer func() {
			// Nobody reads the output of a background serve. A failure in JSON
			// mode stays the only thing on stderr.
			if err != nil && c.json {
				return
			}
			if notice := serve.FailedRelease(ctx, c.root); notice != "" {
				fmt.Fprintln(c.stderr, notice)
			}
		}()
	}
	switch args[0] {
	case "serve":
		return c.serve(ctx, options, h)
	case "stop":
		if len(args) == 1 || len(args) == 2 && c.json {
			return c.stopServe(ctx)
		}
	case "agents":
		if slices.Equal(withoutJSON(args[1:]), []string{"sync"}) {
			report, err := serve.SyncAgents(ctx, c.root, c.exe, c.core)
			if err != nil {
				return err
			}
			return c.print(report)
		}
	case "settings":
		return c.settings(ctx, args[1:])
	case "backup":
		return c.backup(ctx, args[1:])
	default:
		return c.local(ctx, args)
	}
	return errUsage
}
func (c *command) resolve() error { return c.resolveWithin(5 * time.Second) }
func (c *command) resolveWithin(limit time.Duration) error {
	var err error
	c.exe, err = os.Executable()
	if err != nil {
		return err
	}
	c.core, err = invoke.InvokingTMT()
	if err != nil {
		return err
	}
	out, failure := invoke.Run(invoke.Request{Program: c.core, Args: []string{"api"}, Input: []byte(`{"version":1,"operation":"storage.root","input":{}}`), Deadline: time.Now().Add(limit), MaxStreamBytes: 64 << 10}, c.stop.Load)
	if failure != nil {
		return failure
	}
	var response struct {
		Root string `json:"dataRoot"`
	}
	if !out.Status.Success() || json.Unmarshal(out.Stdout, &response) != nil || !filepath.IsAbs(response.Root) {
		return errors.New("Core storage.root did not report an absolute dataRoot")
	}
	c.root = response.Root
	return nil
}
func (c *command) print(value any) error { return json.NewEncoder(c.out).Encode(value) }
func withoutJSON(args []string) []string {
	return slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
}

// codedRefusal is an error that is itself a stable refusal code.
var codedRefusal = regexp.MustCompile(`^COLAB_[A-Z_]+$`)

func agentHook(args []string, in io.Reader, out io.Writer) int {
	if slices.Equal(args, []string{"1", "capabilities"}) {
		if _, err := io.WriteString(out, "TMT-HOOKS/1\nlifecycle_observations_v1\n"); err != nil {
			return 1
		}
		return 0
	}
	if !slices.Equal(args, []string{"1", "observe"}) {
		return 2
	}
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	var batch struct {
		Version int
		Events  []struct{ Kind string }
	}
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &batch) != nil || batch.Version != 1 || batch.Events == nil {
		return 2
	}
	for _, e := range batch.Events {
		if strings.HasPrefix(e.Kind, "identity.") || strings.HasPrefix(e.Kind, "room.") {
			var c command
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			if c.resolveWithin(300*time.Millisecond) != nil || serve.MarkAgents(ctx, c.root) != nil {
				return 1
			}
			break
		}
	}
	return 0
}
