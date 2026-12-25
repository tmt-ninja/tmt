//go:build darwin || linux

package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestPTYServePreservesReentryArguments(t *testing.T) {
	args := []string{"__pty-serve", "/private/root/pty", "pty_member", "80", "24",
		"/absolute/tmt", "resume", "--host", "pty", "--new", "--", "-member"}
	inv, failure := parse(args)
	if failure != nil || !slices.Equal(inv.operands, args[1:]) {
		t.Fatalf("operands = %q, failure = %v", inv.operands, failure)
	}
	for length := 1; length < 6; length++ {
		if _, failure := parse(args[:length]); failure == nil {
			t.Fatalf("accepted incomplete supervisor arguments %q", args[:length])
		}
	}
}

func TestPTYServeStartsOpaqueTailAtProgram(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	for _, tc := range []struct {
		name, program string
		between, tail []string
		options       map[string]string
	}{
		{name: "interleaved options", program: "/bin/false", between: []string{"--terminal-owner", owner},
			tail:    []string{"--created-ms", "42", "/bin/false", "--", "--member-pid=bad"},
			options: map[string]string{"terminal-owner": owner, "created-ms": "42"}},
		{name: "known option before program", program: "/bin/false",
			tail: []string{"--json", "/bin/false", "--terminal-owner"}, options: map[string]string{"json": ""}},
		{name: "unknown long program", program: "--command=value", tail: []string{"--command=value", "--json"}},
		{name: "unknown short program", program: "-q", tail: []string{"-q", "--json"}},
		{name: "mixed short program", program: "-hq", tail: []string{"-hq", "--json"}},
		{name: "single dash program", program: "-", tail: []string{"-", "--json"}},
		{name: "explicit delimiter", program: "--json", tail: []string{"--", "--json", "--"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"__pty-serve", "d"}, tc.between...)
			args = append(args, savedShellWorkerID, "80", "24")
			args = append(args, tc.tail...)
			programAt := slices.Index(tc.tail, tc.program)
			want := append([]string{"d", savedShellWorkerID, "80", "24"}, tc.tail[programAt:]...)
			inv, failure := parse(args)
			if failure != nil || !slices.Equal(inv.operands, want) || len(inv.options) != len(tc.options) {
				t.Fatalf("operands=%q options=%v failure=%v, want %q %v", inv.operands, inv.options, failure, want, tc.options)
			}
			for key, value := range tc.options {
				if got, ok := inv.options[key]; !ok || got != value {
					t.Errorf("option %q = %q, present=%v, want %q", key, got, ok, value)
				}
			}
		})
	}
	for _, unknown := range []string{"--command", "-q"} {
		if _, failure := parse([]string{"__pty-serve", "d", unknown, savedShellWorkerID, "80", "24", "/bin/false"}); failure == nil ||
			!strings.Contains(failure.Message, "unexpected argument '"+unknown+"'") {
			t.Errorf("unknown option before the program slot = %v, want refusal for %q", failure, unknown)
		}
	}
}

func TestPTYServeProgramBoundaryMatchesNative(t *testing.T) {
	bin := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if bin.err != nil {
		t.Fatal(bin.err)
	}
	const sizeRefusal = "A terminal is 1 to 1000 columns and rows"
	for _, tc := range []struct {
		name, cols, message string
		between, program    []string
	}{
		{"interleaved terminal owner and scoped option", "80", "A saved shell has no member owner",
			[]string{"--terminal-owner", "11111111-1111-4111-8111-111111111111"}, []string{"--member-pid", "42", "/bin/false"}},
		{"unknown long program", "1001", sizeRefusal, nil, []string{"--command=value", "--member-pid=bad"}},
		{"unknown short cluster program", "1001", sizeRefusal, nil, []string{"-hq", "--member-pid=bad"}},
		{"plain program preserves trailing flags", "1001", sizeRefusal, nil, []string{"/bin/false", "--", "--member-pid=bad"}},
		{"explicit delimiter starts program", "1001", sizeRefusal, nil, []string{"--", "--member-pid=bad"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkPTYWorkerRefusalPair(t, bin.path, 2, tc.message, func(_ *testing.T, _, directory, _ string) []string {
				args := append([]string{"__pty-serve", directory}, tc.between...)
				args = append(args, savedShellWorkerID, tc.cols, "24")
				return append(args, tc.program...)
			})
		})
	}
}

func TestPTYServeValidatesTypedSizeBeforeWorker(t *testing.T) {
	for _, tc := range []struct{ cols, rows, operand, value, reason string }{
		{"abc", "65536", "cols", "abc", "invalid digit found in string"},
		{"80", "", "rows", "", "cannot parse integer from empty string"},
		{"80", "65536", "rows", "65536", "65536 is not in 0..=65535"},
		{"9223372036854775808", "24", "cols", "9223372036854775808", "number too large to fit in target type"},
	} {
		args := []string{"__pty-serve", "--json", "d", "i", tc.cols, tc.rows, "/bin/false", "--opaque"}
		inv, failure := parse(args)
		want := fmt.Sprintf("error: invalid value '%s' for '<%s>': %s\n", tc.value, tc.operand, tc.reason)
		if failure == nil || failure.Code != "USAGE_ERROR" || failure.Status != 1 || failure.Message != want || !inv.json {
			t.Errorf("%q = %+v, json=%t, want %q", args, failure, inv.json, want)
		}
	}
	operands := []string{"d", "i", "+80", "024", "/bin/false", "--json", "-65536"}
	inv, failure := parse(append([]string{"__pty-serve"}, operands...))
	if failure != nil || inv.json || !slices.Equal(inv.operands, operands) {
		t.Fatalf("accepted size and opaque tail = %+v, %v", inv, failure)
	}
}

func TestPTYServeValidatesOptionalNumbersDuringScan(t *testing.T) {
	operands := []string{"d", savedShellWorkerID, "80", "24", "/bin/false"}
	for _, tc := range []struct{ option, value, reason string }{
		{"member-pid", "-1", "invalid digit found in string"},
		{"created-ms", "", "cannot parse integer from empty string"},
		{"created-ms", "18446744073709551616", "number too large to fit in target type"},
	} {
		args := append([]string{"__pty-serve", "--json", "--" + tc.option + "=" + tc.value}, operands...)
		inv, failure := parse(args)
		want := fmt.Sprintf("error: invalid value '%s' for '--%s <%s>': %s\n", tc.value, tc.option, tc.option, tc.reason)
		if failure == nil || failure.Code != "USAGE_ERROR" || failure.Status != 1 || failure.Message != want || !inv.json {
			t.Errorf("%q = %+v, json=%t, want %q", args, failure, inv.json, want)
		}
	}
	args := append([]string{"__pty-serve", "--terminal-owner", "11111111-1111-4111-8111-111111111111",
		"--member-pid", "+00", "--created-ms", "+18446744073709551615"}, operands...)
	inv, failure := parse(args)
	if failure != nil || !slices.Equal(inv.operands, operands) || savedShellHasMemberOwner(savedShellWorkerID, inv) {
		t.Fatalf("valid optional values rejected: %+v, %v", inv, failure)
	}
	if created, err := parsePTYUnsigned(inv.options["created-ms"], 64); err != nil || created != ^uint64(0) {
		t.Fatalf("creation timestamp = %d, %v", created, err)
	}
}

func TestPTYServeRefusesInvalidSizeBeforeStarting(t *testing.T) {
	inv, failure := parse([]string{"__pty-serve", "/private/root/pty", "pty_member", "1001", "24", "/absolute/tmt"})
	if failure != nil {
		t.Fatal(failure)
	}
	var stdout, stderr bytes.Buffer
	status := runPTYServe(t.Context(), home.Root{Dir: "/private/root"}, inv, &stdout, &stderr)
	if status != 2 || stdout.Len() != 0 || !bytes.Contains(stderr.Bytes(), []byte("A terminal is 1 to 1000 columns and rows")) {
		t.Fatalf("status %d, stdout %q, stderr %q", status, &stdout, &stderr)
	}
}

const savedShellWorkerID = "saved_0123456789abcdef0123456789abcdef"

func TestSavedShellMemberOwnerUsesNumericPID(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		options  []string
		refuse   bool
	}{
		{name: "omitted", id: savedShellWorkerID},
		{name: "zero", id: savedShellWorkerID, options: []string{"--member-pid", "0"}},
		{name: "padded zero", id: savedShellWorkerID, options: []string{"--member-pid", "000"}},
		{name: "nonzero", id: savedShellWorkerID, options: []string{"--member-pid", "42"}, refuse: true},
		{name: "nonempty start", id: savedShellWorkerID, options: []string{"--member-start", "member-start"}, refuse: true},
		{name: "auxiliary member", id: "term_0123456789abcdef0123456789abcdef",
			options: []string{"--member-pid", "42", "--member-start", "member-start"}},
		{name: "ordinary member", id: "pty_0123456789abcdef0123456789abcdef"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"__pty-serve"}
			if tc.name != "ordinary member" {
				args = append(args, "--terminal-owner", "11111111-1111-4111-8111-111111111111")
			}
			args = append(args, tc.options...)
			args = append(args, "/private/root/pty", tc.id, "80", "24", "/bin/sh")
			inv, failure := parse(args)
			if failure != nil {
				t.Fatal(failure)
			}
			if got := savedShellHasMemberOwner(tc.id, inv); got != tc.refuse {
				t.Fatalf("saved-shell owner refusal = %t, want %t", got, tc.refuse)
			}
		})
	}
}

func TestPTYServeSavedShellOwnerRefusalMatchesNative(t *testing.T) {
	bin := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if bin.err != nil {
		t.Fatal(bin.err)
	}
	for _, tc := range []struct {
		name       string
		options    []string
		missingCwd bool
	}{
		{name: "member PID", options: []string{"--member-pid", "42"}},
		{name: "member start", options: []string{"--member-start", "member-start"}},
		{name: "both precede missing cwd", options: []string{"--member-pid", "42", "--member-start", "member-start"}, missingCwd: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkPTYTerminalRefusalPair(t, bin.path, savedShellWorkerID, 2, "A saved shell has no member owner", func(_ *testing.T, world string) []string {
				cwd := world
				if tc.missingCwd {
					cwd = filepath.Join(world, "missing-cwd")
				}
				return append([]string{"--terminal-directory", cwd}, tc.options...)
			})
		})
	}
}

func TestResolveTerminalDirectoryPreservesRelativeComponents(t *testing.T) {
	world := t.TempDir()
	t.Chdir(world)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("target/nested", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target/nested", "link"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ path, want string }{
		{world, world},
		{"target", cwd + "/target"},
		{"link/..", cwd + "/link/.."},
	} {
		if got, err := resolveTerminalDirectory(tt.path); err != nil || got != tt.want {
			t.Errorf("resolve %q = %q, %v, want %q", tt.path, got, err, tt.want)
		}
	}
	for _, path := range []string{"", "missing", "missing/../target", filepath.Join(world, "missing")} {
		if got, err := resolveTerminalDirectory(path); err == nil || got != "" {
			t.Errorf("resolve %q = %q, %v, want refusal", path, got, err)
		}
	}
}

func TestResolveTerminalDirectoryChecksSearchPermission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("directory search permission fixture requires a non-root effective UID")
	}
	path := t.TempDir()
	setPTYFixtureDirectoryMode(t, path, 0600)
	if got, err := resolveTerminalDirectory(path); !errors.Is(err, os.ErrPermission) || got != "" {
		t.Fatalf("non-searchable directory = %q, %v, want permission refusal", got, err)
	}
	setPTYFixtureDirectoryMode(t, path, 0100)
	if got, err := resolveTerminalDirectory(path); err != nil || got != path {
		t.Fatalf("execute-only directory = %q, %v, want %q", got, err, path)
	}
}

func setPTYFixtureDirectoryMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0700); err != nil {
			t.Error(err)
		}
	})
}

func TestPTYServeTerminalDirectoryRefusalMatchesNative(t *testing.T) {
	bin := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if bin.err != nil {
		t.Fatal(bin.err)
	}
	observer := runtime.Observer{Process: process.Runner{}}
	owner, err := observer.Observe(t.Context(), os.Getpid())
	if err != nil || owner.State != runtime.Alive || !owner.Incarnation.Valid() {
		t.Fatalf("private fixture member = %+v, %v", owner, err)
	}
	for _, terminal := range []struct{ name, id string }{
		{"auxiliary", "term_0123456789abcdef0123456789abcdef"},
		{"saved shell", savedShellWorkerID},
	} {
		t.Run(terminal.name, func(t *testing.T) {
			for _, cwd := range []string{"omitted", "missing", "missing relative", "regular file", "dangling link", "non-searchable directory"} {
				t.Run(cwd, func(t *testing.T) {
					if cwd == "non-searchable directory" && os.Geteuid() == 0 {
						t.Fatal("directory search permission fixture requires a non-root effective UID")
					}
					checkPTYTerminalRefusalPair(t, bin.path, terminal.id, 1, "The member's launch directory could not be entered", func(t *testing.T, world string) []string {
						var options []string
						if terminal.id != savedShellWorkerID {
							options = append(options, "--member-pid", strconv.Itoa(owner.Incarnation.PID), "--member-start", owner.Incarnation.Start)
						}
						if cwd == "omitted" {
							return options
						}
						path := filepath.Join(world, "requested-cwd")
						switch cwd {
						case "missing relative":
							path = "requested-cwd"
						case "non-searchable directory":
							if err := os.Mkdir(path, 0700); err != nil {
								t.Fatal(err)
							}
							setPTYFixtureDirectoryMode(t, path, 0600)
						case "regular file":
							if err := os.WriteFile(path, nil, 0600); err != nil {
								t.Fatal(err)
							}
						case "dangling link":
							if err := os.Symlink("absent", path); err != nil {
								t.Fatal(err)
							}
						}
						return append(options, "--terminal-directory", path)
					})
				})
			}
		})
	}
}

func checkPTYTerminalRefusalPair(t *testing.T, goBinary, terminalID string, status int, message string, options func(*testing.T, string) []string) {
	t.Helper()
	checkPTYWorkerRefusalPair(t, goBinary, status, message, func(t *testing.T, world, directory, marker string) []string {
		args := []string{"__pty-serve", "--terminal-owner", "11111111-1111-4111-8111-111111111111", "--created-ms", "42"}
		args = append(args, options(t, world)...)
		return append(args, directory, terminalID, "80", "24", "/bin/sh", "-c",
			"printf started > \"$1\"", "fixture", marker)
	})
}

func checkPTYWorkerRefusalPair(t *testing.T, goBinary string, status int, message string, arguments func(*testing.T, string, string, string) []string) {
	t.Helper()
	run := func(executable, rootKey string) string {
		t.Helper()
		world := t.TempDir()
		root := filepath.Join(world, "state")
		directory := filepath.Join(root, "pty")
		marker := filepath.Join(world, "child-started")
		args := arguments(t, world, directory, marker)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir = world
		cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(world, "home"),
			"XDG_CONFIG_HOME="+filepath.Join(world, "config"), rootKey+"="+root,
			"PATH="+clitest.ToolPath, "TMUX=", "TMUX_PANE=", "NO_COLOR=1")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, err := clitest.Output(cmd)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != status || len(stdout) != 0 ||
			!strings.Contains(stderr.String(), message) {
			t.Fatalf("exit=%v stdout=%q stderr=%q, want exit %d and %q", err, stdout, &stderr, status, message)
		}
		for _, path := range []string{marker, root} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Errorf("refusal touched %s: %v", path, err)
			}
		}
		return stderr.String()
	}
	run(goBinary, flavor.EnvHome)
}

func TestPTYServeAuxiliaryCreatedTimeMatchesNative(t *testing.T) {
	bin := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if bin.err != nil {
		t.Fatal(bin.err)
	}
	observer := runtime.Observer{Process: process.Runner{}}
	ownerProcess, err := observer.Observe(t.Context(), os.Getpid())
	if err != nil || ownerProcess.State != runtime.Alive || !ownerProcess.Incarnation.Valid() {
		t.Fatalf("private fixture owner = %+v, %v", ownerProcess, err)
	}
	for _, tc := range []struct {
		name, value string
		want        uint64
	}{
		{name: "omitted"},
		{name: "explicit zero", value: "0"},
		{name: "explicit creation time", value: "42", want: 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("Go", func(t *testing.T) {
				verifyPTYTerminalWorker(t, bin.path, flavor.EnvHome, ownerProcess.Incarnation, tc.value, tc.want, "", 0)
			})
		})
	}
}

func TestPTYServeRelativeTerminalDirectoryMatchesNative(t *testing.T) {
	bin := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if bin.err != nil {
		t.Fatal(bin.err)
	}
	observer := runtime.Observer{Process: process.Runner{}}
	member, err := observer.Observe(t.Context(), os.Getpid())
	if err != nil || member.State != runtime.Alive || !member.Incarnation.Valid() {
		t.Fatalf("private fixture owner = %+v, %v", member, err)
	}
	for _, terminal := range []struct {
		name  string
		owner runtime.Incarnation
	}{
		{"auxiliary", member.Incarnation},
		{"saved shell", runtime.Incarnation{}},
	} {
		for _, tc := range []struct {
			name, relative string
			mode           os.FileMode
		}{
			{name: "relative directory", relative: "target"},
			{name: "symlink then dot-dot", relative: "link/.."},
			{name: "execute-only directory", relative: "target", mode: 0100},
		} {
			t.Run(terminal.name+"/"+tc.name, func(t *testing.T) {
				if tc.mode != 0 && os.Geteuid() == 0 {
					t.Fatal("directory search permission fixture requires a non-root effective UID")
				}
				t.Run("Go", func(t *testing.T) {
					verifyPTYTerminalWorker(t, bin.path, flavor.EnvHome, terminal.owner, "42", 42, tc.relative, tc.mode)
				})
			})
		}
	}
}

func verifyPTYTerminalWorker(t *testing.T, executable, rootKey string, ownerProcess runtime.Incarnation, value string, want uint64, relative string, cwdMode os.FileMode) {
	t.Helper()
	// Keep the built-in socket below the native AF_UNIX path limit.
	world, err := os.MkdirTemp("/tmp", "g1-at-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(world); err != nil {
			t.Error(err)
		}
	})
	// Give an existing ancestor a distinct mode inside the private fixture.
	ancestor := filepath.Join(world, "base")
	if err := os.Mkdir(ancestor, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ancestor, 0750); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(ancestor, "new")
	root := home.Root{Dir: filepath.Join(parent, "state")}
	if _, err := os.Lstat(parent); !os.IsNotExist(err) {
		t.Fatalf("expected an absent state parent before startup, got %v", err)
	}
	directory := filepath.Join(root.Dir, "pty")
	id := savedShellWorkerID
	const owner core.IdentityID = "11111111-1111-4111-8111-111111111111"
	args := []string{"__pty-serve", "--terminal-owner", string(owner)}
	if ownerProcess.Valid() {
		id = "term_0123456789abcdef0123456789abcdef"
		args = append(args, "--member-pid", strconv.Itoa(ownerProcess.PID), "--member-start", ownerProcess.Start)
	}
	launchDirectory := world
	program := []string{"/bin/cat"}
	var cwdFile, wantCwd string
	if relative != "" {
		target := filepath.Join(world, "target")
		if err := os.MkdirAll(filepath.Join(target, "nested"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("target/nested", filepath.Join(world, "link")); err != nil {
			t.Fatal(err)
		}
		launchDirectory = relative
		if cwdMode != 0 {
			setPTYFixtureDirectoryMode(t, target, cwdMode)
		} else {
			wantCwd, err = filepath.EvalSymlinks(target)
			if err != nil {
				t.Fatal(err)
			}
			cwdFile = filepath.Join(world, "child-cwd")
			program = []string{"/bin/sh", "-c",
				"/bin/pwd -P > \"$1.tmp\" && /bin/mv \"$1.tmp\" \"$1\" && exec /bin/cat", "fixture", cwdFile}
		}
	}
	args = append(args, "--terminal-directory", launchDirectory)
	if value != "" {
		args = append(args, "--created-ms", value)
	}
	args = append(args, directory, id, "80", "24")
	args = append(args, program...)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = world
	cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(world, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(world, "config"), rootKey+"="+root.Dir,
		"PATH="+clitest.ToolPath, "TMUX=", "TMUX_PANE=", "NO_COLOR=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	deadline, _ := ctx.Deadline()
	if err := stdout.(*os.File).SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var stderr focusTerminalOutput
	cmd.Stderr = &stderr
	if err := clitest.Start(cmd); err != nil {
		t.Fatal(err)
	}
	closeTerminal := func(ctx context.Context, force bool) error {
		if id == savedShellWorkerID {
			return pty.CloseSavedShell(ctx, root, string(owner), id, nil, force)
		}
		return pty.CloseAuxiliary(ctx, root, id, force)
	}
	defer func() {
		if cmd.ProcessState != nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := closeTerminal(cleanup, true); err != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()
	reader := bufio.NewReader(stdout)
	ready, err := reader.ReadString('\n')
	var pid int
	if _, scan := fmt.Sscanf(ready, "ready %d", &pid); err != nil || scan != nil || pid <= 0 ||
		ready != fmt.Sprintf("ready %d\n", pid) {
		t.Fatalf("auxiliary readiness = %q, %v, stderr=%s", ready, err, stderr.String())
	}
	if cwdFile != "" {
		checkPTYWorkerCwd(t, ctx, cwdFile, wantCwd)
	}
	for _, path := range []string{ancestor, parent, root.Dir, directory} {
		wantMode := os.FileMode(0700)
		if path == ancestor {
			wantMode = 0750
		}
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !info.IsDir() || info.Mode().Perm() != wantMode {
			t.Errorf("%s mode = %v, want directory with permissions %04o", path, info.Mode(), wantMode)
		}
	}
	observer := runtime.Observer{Process: process.Runner{}}
	child, err := observer.Observe(ctx, pid)
	if err != nil || child.State != runtime.Alive || !child.Incarnation.Valid() {
		t.Fatalf("ready child = %+v, %v", child, err)
	}
	owned, err := ownedBySupervisor(ctx, observer, pid, cmd.Process.Pid)
	if err != nil || !owned {
		t.Fatalf("ready child is not owned by the private supervisor: %v, %v", owned, err)
	}
	socket := filepath.Join(directory, id+".sock")
	if id == savedShellWorkerID {
		view, err := pty.ObserveSavedShell(ctx, root, string(owner), id, nil)
		if err != nil || view == nil || view.ID != id || view.Socket != socket || view.Process.PID != cmd.Process.Pid {
			t.Errorf("saved shell = %+v, %v, want %s from supervisor %d", view, err, id, cmd.Process.Pid)
		}
	} else {
		terminals := pty.ListAuxiliary(ctx, root, []core.IdentityID{owner})[owner]
		if len(terminals) != 1 || terminals[0].ID != id || terminals[0].Socket != socket || terminals[0].CreatedMs != want {
			t.Errorf("auxiliary terminal record = %+v, want %s at %d", terminals, id, want)
		}
	}
	// In the cwd cases the marker can arrive just before the shell execs cat.
	if err := closeTerminal(ctx, cwdFile != ""); err != nil {
		t.Fatal(err)
	}
	if extra, err := io.ReadAll(reader); err != nil || len(extra) != 0 {
		t.Errorf("output after readiness = %q, %v", extra, err)
	}
	if err := cmd.Wait(); err != nil || stderr.String() != "" {
		t.Fatalf("auxiliary supervisor exit = %v, stderr=%q", err, stderr.String())
	}
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Errorf("auxiliary socket remains after confirmed close: %v", err)
	}
	if seen, err := observer.Observe(ctx, pid); err != nil || seen.Match(child.Incarnation) != runtime.Gone {
		t.Errorf("auxiliary child did not reap: %+v, %v", seen, err)
	}
}

func checkPTYWorkerCwd(t *testing.T, ctx context.Context, path, want string) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		raw, err := os.ReadFile(path)
		if err == nil {
			if string(raw) != want+"\n" {
				t.Fatalf("terminal child cwd = %q, want %q", raw, want+"\n")
			}
			return
		}
		if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("terminal child did not publish its cwd: %v", ctx.Err())
		case <-ticker.C:
		}
	}
}

func TestPTYLaunchArgumentsMatchNativeReentry(t *testing.T) {
	for _, tc := range []struct {
		inv    invocation
		resume bool
		want   []string
	}{
		{
			inv: invocation{operands: []string{"-member", "claude", "--setting", "x"},
				options: map[string]string{"save": "", "effort": "high", "channel": ""}},
			want: []string{"run", "--host", "pty", "--channel", "--save", "--effort", "high", "--", "-member", "claude", "--setting", "x"},
		},
		{
			inv:  invocation{operands: []string{"-member", "claude"}, options: map[string]string{"isolated": ""}},
			want: []string{"run", "--host", "pty", "--isolated", "--", "-member", "claude"},
		},
		{
			inv:  invocation{operands: []string{"-member", "claude"}, options: map[string]string{"profile": "team"}},
			want: []string{"run", "--host", "pty", "--profile", "team", "--", "-member", "claude"},
		},
		{
			inv:    invocation{options: map[string]string{"no-channel": "", "move": "", "retry": "", "new": "", "driver": "codex", "model": "example"}},
			resume: true,
			want:   []string{"resume", "--host", "pty", "--no-channel", "--move", "--retry", "--new", "--driver", "codex", "--model", "example", "--", "-member"},
		},
	} {
		if got := ptyLaunchArguments(tc.inv, tc.resume, "-member"); !slices.Equal(got, tc.want) {
			t.Fatalf("arguments = %q, want %q", got, tc.want)
		}
	}
}

func TestPTYStartReportsReentryFailureAndClosesPrivateSocket(t *testing.T) {
	world, err := os.MkdirTemp("/tmp", "g3-pty-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(world) })
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	bin := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, bin, "../../cmd/tmt")
	cmd := exec.CommandContext(ctx, bin, "run", "--host", "pty", "--", "Member", filepath.Join(world, "nonexistent"))
	root := filepath.Join(world, "state")
	cmd.Dir = world
	cmd.Env = invoke.OverlayEnv(tmuxtest.GuardEnv(), []string{
		"HOME=" + filepath.Join(world, "home"), flavor.EnvHome + "=" + root,
		"TMT_PTY_PANE=", "TMT_PTY_SOCKET=",
	})
	data, err := clitest.CombinedOutput(cmd)
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 1 ||
		!strings.Contains(string(data), "The requested command ended during startup (exit status 1)") ||
		!strings.Contains(string(data), "Could not find the requested executable") {
		t.Fatalf("startup outcome: %v %s", err, data)
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		entries, err := os.ReadDir(filepath.Join(root, "pty"))
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".sock") || strings.HasSuffix(entry.Name(), ".startup.log") {
				return false, nil
			}
		}
		return true, nil
	})
}

func TestPTYServeReentryConfirmsCommittedRuntime(t *testing.T) {
	for _, resume := range []string{"run", "run detached", "resume", "resume detached", "new", "kept", "send-now", "talk", "direct-talk", "unbound-talk", "channel-drift", "focus", "pi", "pi-channel", "check", "bare"} {
		t.Run(resume, func(t *testing.T) {
			verifyPTYReentry(t, resume)
		})
	}
}

func TestNamedPTYRunReconcilesTemporaryNameMatchesNative(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	bin := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if bin.err != nil {
		t.Fatal(bin.err)
	}
	for _, tc := range []struct {
		name                 string
		lost, save, occupied bool
	}{
		{name: "contested name"},
		{name: "lost temporary replacement", lost: true},
		{name: "lost saved replacement", lost: true, save: true},
		{name: "occupied temporary", occupied: true},
		{name: "occupied saved replacement", lost: true, save: true, occupied: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("Go", func(t *testing.T) {
				verifyNamedPTYTemporaryRun(t, bin.path, bin.path, tc.lost, tc.save, tc.occupied)
			})
		})
	}
}

func verifyNamedPTYTemporaryRun(t *testing.T, goBinary, executable string, lost, save, occupied bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	world, err := os.MkdirTemp("/tmp", "g1-pr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(world); err != nil {
			t.Error(err)
		}
	})
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	tmuxBinary, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxBinary, filepath.Join(world, "tmux")); err != nil {
		t.Fatal(err)
	}
	const oldID core.IdentityID = "60000000-0000-4000-8000-000000000010"
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	insertErr := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: oldID, Name: "Member", CanonicalName: "member", Lifetime: core.LifetimeTemporary}, 1000)
	})
	if err := errors.Join(insertErr, store.Close()); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "INSERT INTO role_profiles(identity_id,content,updated_at) VALUES(?,'private role','2000')", oldID); err != nil {
		t.Fatal(err)
	}
	if !occupied || lost {
		seedUnmarkedPriorForPTYRun(t, ctx, root, oldID, lost)
	}

	const pane = "pty_0123456789abcdef0123456789abcdef"
	const finish = "IFS= read -r line && [ \"$line\" = quit ]"
	launch := []string{executable, "run", "--host", "pty", "--no-channel"}
	if save {
		launch = append(launch, "--save")
	}
	if occupied {
		nested := append(launch, "--", "Member", "/bin/sh", "-c", ": > \"$1\"", "fixture", filepath.Join(world, "nested-launch"))
		const occupiedProgram = `work=$1
shift
IFS= read -r gate || exit 2
[ "$gate" = bind ] || exit 2
"$@" > "$work/nested.stdout" 2> "$work/nested.stderr"
printf '%s\n' "$?" > "$work/nested.status.tmp" && /bin/mv "$work/nested.status.tmp" "$work/nested.status"
` + finish
		launch = append([]string{goBinary, "run", "--host", "pty", "--no-channel", "--save",
			"--", "Occupant", "/bin/sh", "-c", occupiedProgram, "fixture", world}, nested...)
	} else {
		launch = append(launch, "--", "Member", "/bin/sh", "-c", finish)
	}
	args := append([]string{"__pty-serve", filepath.Join(root.Dir, "pty"), pane, "80", "24"}, launch...)
	deadline, _ := ctx.Deadline()
	supervisorCtx, cancelSupervisor := context.WithDeadline(context.WithoutCancel(ctx), deadline.Add(6*time.Second))
	defer cancelSupervisor()
	cmd := exec.CommandContext(supervisorCtx, goBinary, args...)
	cmd.Dir = world
	cmd.Env = invoke.OverlayEnv(tmuxtest.GuardEnv(), []string{
		"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "config"),
		"TMT_HOME=" + filepath.Join(world, "native-unused"), "TMT_GO_HOME=" + filepath.Join(world, "isolated-unused"),
		flavor.EnvHome + "=" + root.Dir, "PATH=" + world + ":" + clitest.ToolPath,
		"TMT_EXECUTABLE=" + executable, "TMUX=", "TMUX_PANE=", "TMT_PTY_PANE=", "TMT_PTY_SOCKET=",
	})
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := stdout.(*os.File).SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var diagnostics focusTerminalOutput
	cmd.Stderr = &diagnostics
	if err := clitest.Start(cmd); err != nil {
		t.Fatal(err)
	}
	var launcherPID int
	defer func() {
		cleanupManagedAgyPTYLauncher(t, root, pane, cmd.Process.Pid, launcherPID)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	ready, err := bufio.NewReader(stdout).ReadString('\n')
	if _, scanErr := fmt.Sscanf(ready, "ready %d", &launcherPID); err != nil || scanErr != nil || launcherPID <= 0 {
		t.Fatalf("supervisor readiness %q: %v, stderr=%s", ready, err, diagnostics.String())
	}
	result, err := pty.AwaitMemberLaunch(ctx, root, pane, uint64(cmd.Process.Pid))
	if !lost && !occupied {
		// The recorded pane still runs without the mark, so the member may be
		// there: it is not started a second time, and its record stays (#8844).
		if err != nil || result.Exited == nil || result.Marker != "" ||
			!strings.Contains(result.Output, "whose process still runs, though the pane lost its mark. Nothing was changed") ||
			!strings.Contains(result.Output, flavor.Binary+" unbind") {
			t.Fatalf("run with a contested name: %+v, %v, stderr=%s", result, err, diagnostics.String())
		}
		var kept, bindings int
		if err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM bindings b JOIN identities i ON i.id = b.identity_id
			WHERE b.id = '44444444-4444-4444-8444-444444444444' AND i.id = ? AND i.retired_at_ms IS NULL), (SELECT count(*) FROM bindings)`,
			oldID).Scan(&kept, &bindings); err != nil || kept != 1 || bindings != 1 {
			t.Fatalf("contested record kept=%d of %d bindings, %v", kept, bindings, err)
		}
		return
	}
	if err != nil || result.Exited != nil || result.Marker == "" {
		t.Fatalf("temporary PTY launch: %+v, %v, stderr=%s", result, err, diagnostics.String())
	}
	evidence, err := pty.ObservePane(ctx, root, pane)
	if err != nil || !evidence.Running || evidence.Marker == nil || evidence.Supervisor.PID != uint64(cmd.Process.Pid) {
		t.Fatalf("private temporary PTY evidence: %+v, %v", evidence, err)
	}
	store, err = storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	callerName := "Member"
	if occupied {
		callerName = "Occupant"
	}
	readCaller := func() bindingEntry {
		t.Helper()
		var entry bindingEntry
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			entry, err = readBindingEntry(tx, callerName, core.HostTargets{})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	entry := readCaller()
	if entry.identity == nil || entry.binding == nil || entry.binding.ID == "44444444-4444-4444-8444-444444444444" ||
		entry.binding.Server.Host != "pty" || entry.binding.PaneID != pane || entry.binding.Session.Runtime == nil ||
		entry.binding.Session.RuntimeState != "running" || *evidence.Marker != entry.binding.Marker(*entry.identity) {
		t.Fatalf("temporary PTY caller binding = %+v, marker=%+v", entry, evidence.Marker)
	}
	member := entry
	if occupied {
		checkNestedPTYRunOpensItsOwnTerminal(t, ctx, root, world, evidence)
		if current := readCaller(); !reflect.DeepEqual(current, entry) {
			t.Fatalf("occupied destination row changed: before=%+v after=%+v", entry, current)
		}
		member = readPrivatePTYEntry(t, ctx, store)
		if member.binding != nil && member.binding.PaneID == pane {
			t.Fatalf("the named member took this terminal: %+v", member.binding)
		}
	}
	lifetime := core.LifetimeTemporary
	if save {
		lifetime = core.LifetimeSaved
	}
	if member.identity == nil || member.identity.Lifetime != lifetime || (member.identity.ID != oldID) != lost {
		t.Fatalf("temporary PTY identity = %+v, lost=%t, lifetime=%s", member.identity, lost, lifetime)
	}
	var retired bool
	var role string
	var oldBindings, reservations int
	if err := db.QueryRowContext(ctx, "SELECT retired_at_ms IS NOT NULL FROM identities WHERE id=?", oldID).Scan(&retired); err != nil || retired != lost {
		t.Fatalf("prior retirement=%t, %v, want %t", retired, err, lost)
	}
	if err := db.QueryRowContext(ctx, "SELECT content FROM role_profiles WHERE identity_id=?", oldID).Scan(&role); err != nil || role != "private role" {
		t.Fatalf("prior role=%q, %v", role, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM bindings WHERE id='44444444-4444-4444-8444-444444444444'").Scan(&oldBindings); err != nil || oldBindings != 0 {
		t.Fatalf("prior binding count=%d, %v", oldBindings, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM binding_reservations").Scan(&reservations); err != nil || reservations != 0 {
		t.Fatalf("temporary PTY launch reservations=%d, %v", reservations, err)
	}
	child := runtime.Incarnation{PID: int(entry.binding.Session.Runtime.PID), Start: entry.binding.Session.Runtime.StartIdentity}
	launcher := runtime.Incarnation{PID: launcherPID, Start: evidence.Pane.StartIdentity}
	if evidence.Pane.PID != uint64(launcherPID) || !launcher.Valid() || !child.Valid() {
		t.Fatalf("unverified fixture launcher or child: %+v, %+v, pane=%+v", launcher, child, evidence.Pane)
	}
	if outcome, err := pty.DeliverPane(ctx, root, evidence, "quit", 0, false); err != nil || outcome != ports.DeliveryDelivered {
		t.Fatalf("finish private PTY child: %v, %v", outcome, err)
	}
	observer := runtime.Observer{Process: process.Runner{}}
	if !waitManagedAgyPTYLauncher(ctx, observer, child) || !waitManagedAgyPTYLauncher(ctx, observer, launcher) {
		t.Fatal("temporary PTY child or launcher did not reap")
	}
}

// A run that names another member inside a member's terminal starts it in a
// terminal of its own, and leaves this one alone (#9080).
func checkNestedPTYRunOpensItsOwnTerminal(t *testing.T, ctx context.Context, root home.Root, world string, before pty.PaneEvidence) {
	t.Helper()
	if outcome, err := pty.DeliverPane(ctx, root, before, "bind", 0, false); err != nil || outcome != ports.DeliveryDelivered {
		t.Fatalf("invoke private occupied PTY run: %v, %v", outcome, err)
	}
	statusPath := filepath.Join(world, "nested.status")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		_, err := os.Stat(statusPath)
		if os.IsNotExist(err) {
			return false, nil
		}
		return err == nil, err
	})
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(world, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if status, stdout, stderr := read("nested.status"), read("nested.stdout"), read("nested.stderr"); status != "0\n" || stdout != "" || !strings.Contains(stderr, "The requested command ended during startup (exit status 0)") {
		t.Fatalf("nested run: status=%q stdout=%q stderr=%q", status, stdout, stderr)
	}
	if _, err := os.Lstat(filepath.Join(world, "nested-launch")); err != nil {
		t.Fatalf("the named member did not start: %v", err)
	}
	if after, err := pty.ObservePane(ctx, root, before.PaneID); err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("occupied pane evidence changed: before=%+v after=%+v err=%v", before, after, err)
	}
}

func TestPTYCallerContextProcess(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("requires the merged nativecompat build")
	}
	// Keep the AF_UNIX name short on both platforms.
	t.Setenv("TMPDIR", "/tmp")
	world, err := os.MkdirTemp("", "g1-ctx-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(world); err != nil {
			t.Error(err)
		}
	})
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	bin := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, bin, "../../cmd/tmt")

	writeScript := func(name, body string) string {
		t.Helper()
		path := filepath.Join(world, name)
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	writeScript("tmt-contextfixture", `#!/bin/sh
[ "$1 $2" = "__tmt-hooks 1" ] || exit 2
case "$3" in
capabilities) printf 'TMT-HOOKS/1\ncontext_v1\n' ;;
context)
    case "$CONTEXT_OUTPUT" in "$CONTEXT_WORLD/"*) ;; *) exit 2 ;; esac
    /bin/cat > "$CONTEXT_OUTPUT.contributed" || exit 2
    printf '{"summary":"private context"}\n'
    ;;
*) exit 2 ;;
esac
`)
	member := writeScript("context-member", `#!/bin/sh
run_context() (
    if [ "$scenario" = stale ] || [ "$scenario" = competing-stale ]; then
        TMT_PTY_SOCKET="$CONTEXT_WORLD/stale.sock"
        export TMT_PTY_SOCKET
    fi
    case "$scenario" in
    tmux-only) unset TMT_PTY_PANE TMT_PTY_SOCKET ;;
    esac
    case "$scenario" in
    tmux-only|competing|competing-stale)
        export TMUX="$CONTEXT_TMUX" TMUX_PANE="$CONTEXT_TMUX_PANE"
        ;;
    esac
    output=$1
    export CONTEXT_OUTPUT="$output"
    shift
    "$GO_CONTEXT_BIN" whoami --context "$@" > "$output.out" 2> "$output.err"
    printf '%s\n' "$?" > "$output.status"
)
# Diagnostics only (#7400): the private database files as they stand after
# each command, so a byte difference names the command it followed.
keep_database() {
    for suffix in "" -wal -journal; do
        [ -e "$CONTEXT_DATABASE$suffix" ] && /bin/cp "$CONTEXT_DATABASE$suffix" "$CONTEXT_WORLD/$1.db$suffix"
    done
    return 0
}
while IFS= read -r scenario; do
    case "$scenario" in
    quit) exit 0 ;;
    marked|stale|unmarked|tmux-only|competing|competing-stale) ;;
    *) exit 2 ;;
    esac
    run_context "$CONTEXT_WORLD/$scenario-json" --json
    keep_database "$scenario-1-json"
    run_context "$CONTEXT_WORLD/$scenario-human"
    keep_database "$scenario-2-human"
    : > "$CONTEXT_WORLD/$scenario.done"
done
`)
	env := append(tmuxtest.GuardEnv(),
		"HOME="+filepath.Join(world, "home"), "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		"TMT_HOME="+root.Dir, "TMT_GO_HOME="+filepath.Join(world, "isolated-unused"),
		"PATH="+world+":"+clitest.ToolPath, "NO_COLOR=1",
		"TMUX=", "TMUX_PANE=", "TMT_PTY_PANE=", "TMT_PTY_SOCKET=",
		"TMT_EXECUTABLE="+bin, "CONTEXT_WORLD="+world, "CONTEXT_DATABASE="+root.Database, "GO_CONTEXT_BIN="+bin)
	enable := exec.CommandContext(ctx, bin, "extension", "hooks", "enable", "contextfixture", "--json")
	enable.Dir, enable.Env = world, env
	if out, err := clitest.CombinedOutput(enable); err != nil {
		t.Fatalf("enable private context contribution: %v, %s", err, out)
	}
	tmuxServer := tmuxtest.Start(t)
	tmuxPane := strings.TrimSpace(tmuxServer.Run("display-message", "-p", "#{pane_id}"))
	tmuxPID := strings.TrimSpace(tmuxServer.Run("display-message", "-p", "#{pid}"))
	if !validCallerPane(tmuxPane) || tmuxPID == "" {
		t.Fatalf("private tmux locator: pane=%q, PID=%q", tmuxPane, tmuxPID)
	}
	if err := invoke.CheckTmuxTestObservedSocket(tmuxServer.Socket, env); err != nil {
		t.Fatalf("private tmux locator: %v", err)
	}
	locator := tmuxServer.Socket + "," + tmuxPID + ",0"
	bind := exec.CommandContext(ctx, bin, "name", "--save", "--json", "--", "Competing Tmux")
	bind.Dir = world
	bind.Env = invoke.OverlayEnv(env, []string{"TMUX=" + locator, "TMUX_PANE=" + tmuxPane})
	if out, err := clitest.CombinedOutput(bind); err != nil {
		t.Fatalf("bind private competing tmux identity: %v, %s", err, out)
	}
	tmuxClient, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	tmuxEvidence := func(t *testing.T) tmux.PaneSnapshot {
		t.Helper()
		page, err := tmuxClient.Discover(ctx, tmuxServer.Socket, tmuxPane)
		if err != nil || page.Truncated || len(page.Candidates) != 1 {
			t.Fatalf("observe competing private tmux pane: %+v, %v", page, err)
		}
		pane := page.Candidates[0]
		if pane.Marker == nil || pane.Marker.Name != "Competing Tmux" || pane.Server.ID == "" {
			t.Fatalf("expected the private competing tmux binding: %+v", pane)
		}
		return pane
	}
	tmuxBefore := tmuxEvidence(t)
	env = append(env, "CONTEXT_TMUX="+locator, "CONTEXT_TMUX_PANE="+tmuxPane)

	const pane = "pty_0123456789abcdef0123456789abcdef"
	deadline, _ := ctx.Deadline()
	supervisorCtx, cancelSupervisor := context.WithDeadline(context.WithoutCancel(ctx), deadline.Add(6*time.Second))
	defer cancelSupervisor()
	supervisor := exec.CommandContext(supervisorCtx, bin, "__pty-serve", filepath.Join(root.Dir, "pty"), pane, "80", "24", bin,
		"run", "--host", "pty", "--no-channel", "--save", "--", "Member", member)
	supervisor.Dir, supervisor.Env = world, env
	stdout, err := supervisor.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := stdout.(*os.File).SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var diagnostics focusTerminalOutput
	supervisor.Stderr = &diagnostics
	// Both commands inherit guarded roots and sockets from the supervisor.
	// Only the targeted fixture subshells set the competing tmux locator.
	if err := clitest.Start(supervisor); err != nil {
		t.Fatal(err)
	}
	var programPID int
	defer func() {
		cleanupManagedAgyPTYLauncher(t, root, pane, supervisor.Process.Pid, programPID)
		_ = supervisor.Process.Kill()
		_ = supervisor.Wait()
	}()
	ready, err := bufio.NewReader(stdout).ReadString('\n')
	if _, scan := fmt.Sscanf(ready, "ready %d", &programPID); err != nil || scan != nil || programPID <= 0 {
		t.Fatalf("supervisor readiness = %q: %v, stderr: %s", ready, err, diagnostics.String())
	}
	result, err := pty.AwaitMemberLaunch(ctx, root, pane, uint64(supervisor.Process.Pid))
	if err != nil || result.Exited != nil || result.Marker == "" {
		t.Fatalf("context member launch = %+v: %v, stderr: %s", result, err, diagnostics.String())
	}
	// The launcher's close is one no-wait TRUNCATE checkpoint (#7400): any
	// reader open at that instant makes it give up, and nothing checkpoints
	// again. So this fixture reads nothing from the database until the WAL
	// is empty: the stat-only wait below keeps the fixture's own reads that
	// follow (ReadExternalDiscovery and ReadCallerContext) clear of that
	// checkpoint, whatever observing the pane costs.
	walReady, cancelWALReady := context.WithTimeout(ctx, 5*time.Second)
	defer cancelWALReady()
	for {
		walSize := int64(0)
		info, err := os.Stat(root.Database + "-wal")
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err == nil {
			walSize = info.Size()
		}
		if walSize == 0 {
			break
		}
		select {
		case <-walReady.Done():
			t.Fatalf("fixture readiness wait (#7400), not a product fault: the launcher's closing checkpoint did not leave "+
				"an empty WAL with an admitted foreground within 5 s; WAL size %d bytes, session %s. "+
				"Look for another reader of %s at the launcher's close; do not rerun.", walSize, "not read (the WAL was not empty)", root.Database)
		case <-time.After(10 * time.Millisecond):
		}
	}

	observe := func(t *testing.T) pty.PaneEvidence {
		t.Helper()
		current, err := pty.ObservePane(ctx, root, pane)
		if err != nil || !current.Running || current.Supervisor.PID != uint64(supervisor.Process.Pid) {
			t.Fatalf("private PTY evidence = %+v, %v", current, err)
		}
		return current
	}
	marked := observe(t)
	server := core.ServerEvidence{Host: "pty", Socket: marked.Socket, PID: marked.Supervisor.PID, StartTime: marked.Supervisor.StartIdentity}
	discovery, err := storage.ReadExternalDiscovery(ctx, root, server)
	if err != nil || discovery.ServerID == nil || marked.Marker == nil || marked.Marker.ServerID != *discovery.ServerID {
		t.Fatalf("private PTY has no exact recorded server and marker: %+v, %v", marked, err)
	}
	server.ID = *discovery.ServerID
	endpoint := core.EndpointKey{Host: server.Host, ServerID: server.ID, PaneID: pane}
	stored, err := storage.ReadCallerContext(ctx, root, endpoint, hookNowMs())
	if err != nil || stored == nil {
		t.Fatalf("private PTY has no stored caller context: %+v, %v", stored, err)
	}
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
		ID: pane, PID: marked.Pane.PID, Incarnation: &marked.Pane.StartIdentity, Marker: marked.Marker,
	}}}
	if state, _ := core.EvaluateBinding(stored.Identity, &stored.Binding, probe); state != core.BindingActive {
		t.Fatalf("fixture caller binding is %v, want active", state)
	}
	// AwaitMemberLaunch returns on the published binding, but the launcher is
	// not finished (#7400): it still admits its foreground, associates the
	// launch preset (its last write) and then closes the launch store before
	// waiting on the member (launchPlainForeground, native run.rs:954-965).
	// That close checkpoints and truncates the WAL, so a byte snapshot taken
	// earlier is compared across the launcher's own checkpoint. The launch
	// store stays open from the bind to that close, so its writes keep the
	// WAL non-empty until then: an empty WAL together with the admitted
	// foreground is the state the launcher's last close produces. The WAL is
	// read with stat alone until it is empty, here and in the wait right
	// after AwaitMemberLaunch, so neither wait nor the reads between them is
	// the reader that makes that zero-wait checkpoint give up.
	// The wait has waitForPrivateFake's bound and pace, with its own failure
	// text: reaching the bound is a fixture readiness failure, not a product
	// fault, and the text says what was still missing.
	readiness, cancelReady := context.WithTimeout(ctx, 5*time.Second)
	defer cancelReady()
	for {
		walSize, session := int64(0), "not read (the WAL was not empty)"
		info, err := os.Stat(root.Database + "-wal")
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err == nil {
			walSize = info.Size()
		}
		if walSize == 0 {
			settled, err := storage.ReadCallerContext(ctx, root, endpoint, hookNowMs())
			if err != nil {
				t.Fatal(err)
			}
			session = "no stored caller context"
			if settled != nil {
				state := settled.Binding.Session
				session = fmt.Sprintf("state=%q runtime=%t plain=%t", state.RuntimeState, state.Runtime != nil, state.PlainProgram != nil)
				if state.RuntimeState == "running" && state.Runtime != nil {
					stored = settled
					break
				}
			}
		}
		select {
		case <-readiness.Done():
			t.Fatalf("fixture readiness wait (#7400), not a product fault: the launcher's closing checkpoint did not leave "+
				"an empty WAL with an admitted foreground within 5 s; WAL size %d bytes, session %s. "+
				"Look for another reader of %s at the launcher's close; do not rerun.", walSize, session, root.Database)
		case <-time.After(10 * time.Millisecond):
		}
	}

	for _, scenario := range []string{"marked", "stale", "tmux-only", "competing", "competing-stale", "unmarked"} {
		t.Run(scenario, func(t *testing.T) {
			if scenario == "unmarked" {
				clearPTYContextFixtureBinding(t, ctx, root, *stored)
			}
			before := observe(t)
			if (before.Marker == nil) != (scenario == "unmarked") {
				t.Fatalf("unexpected marker before %s: %+v", scenario, before.Marker)
			}
			dbBefore := ptyContextDatabaseFiles(t, root.Database)
			if outcome, err := pty.DeliverPane(ctx, root, before, scenario, 0, false); err != nil || outcome != ports.DeliveryDelivered {
				t.Fatalf("trigger %s: %v, %v", scenario, outcome, err)
			}
			waitForPrivateFake(t, ctx, func() (bool, error) {
				_, err := os.Stat(filepath.Join(world, scenario+".done"))
				if os.IsNotExist(err) {
					return false, nil
				}
				return err == nil, err
			})
			if after := observe(t); !reflect.DeepEqual(after, before) {
				t.Errorf("PTY evidence changed: before %+v, after %+v", before, after)
			}
			if dbAfter := ptyContextDatabaseFiles(t, root.Database); !reflect.DeepEqual(dbAfter, dbBefore) {
				t.Error("context command changed private SQLite bytes or file presence")
				// The two commands share one database (#7400): say what
				// differs and after which command it first did.
				previous, step := dbBefore, "before the commands"
				for _, name := range []string{"1-json", "2-human"} {
					kept := ptyContextKeptDatabase(filepath.Join(world, scenario+"-"+name+".db"))
					t.Logf("%s -> after %s: %s", step, name, ptyContextDatabaseDifference(t, previous, kept))
					previous, step = kept, "after "+name
				}
				t.Logf("%s -> at the check: %s", step, ptyContextDatabaseDifference(t, previous, dbAfter))
			}
			if after := tmuxEvidence(t); !reflect.DeepEqual(after, tmuxBefore) {
				t.Errorf("competing tmux evidence changed: before %+v, after %+v", tmuxBefore, after)
			}
			for _, mode := range []string{"json", "human"} {
				checkPTYContextOutput(t, world, scenario, mode, tmuxBefore.Marker.IdentityID)
			}
		})
	}
}

func clearPTYContextFixtureBinding(t *testing.T, ctx context.Context, root home.Root, stored core.CallerContextSnapshot) {
	t.Helper()
	if cleared, err := pty.ClearMemberBinding(ctx, root, stored.Identity, stored.Binding); err != nil || !cleared {
		t.Fatalf("clear private PTY marker: %t, %v", cleared, err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	result, err := db.ExecContext(ctx, "DELETE FROM bindings WHERE id=?", stored.Binding.ID)
	closeErr := db.Close()
	if err := errors.Join(err, closeErr); err != nil {
		t.Fatal(err)
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		t.Fatalf("remove fixture binding: %d rows, %v", count, err)
	}
}

func ptyContextDatabaseFiles(t *testing.T, database string) map[string][]byte {
	t.Helper()
	files := make(map[string][]byte)
	for _, suffix := range []string{"", "-wal", "-journal"} {
		data, err := os.ReadFile(database + suffix)
		if err == nil {
			files[suffix] = data
		} else if suffix == "" || !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	return files
}

// ptyContextKeptDatabase reads the copies the member script kept after one
// command; a missing main file leaves the map empty.
func ptyContextKeptDatabase(path string) map[string][]byte {
	files := make(map[string][]byte)
	for _, suffix := range []string{"", "-wal", "-journal"} {
		if data, err := os.ReadFile(path + suffix); err == nil {
			files[suffix] = data
		}
	}
	return files
}

// ptyContextDatabaseDifference names what differs between two snapshots of
// the database files: a file that appeared, went or changed, and for the
// main database the tables whose rows changed. Diagnostics only.
func ptyContextDatabaseDifference(t *testing.T, before, after map[string][]byte) string {
	t.Helper()
	var parts []string
	for _, suffix := range []string{"", "-wal", "-journal"} {
		old, had := before[suffix]
		current, has := after[suffix]
		name := "database" + suffix
		switch {
		case had && !has:
			parts = append(parts, name+" gone")
		case !had && has:
			parts = append(parts, fmt.Sprintf("%s appeared (%d bytes)", name, len(current)))
		case had && !bytes.Equal(old, current):
			parts = append(parts, fmt.Sprintf("%s bytes changed (%d -> %d)", name, len(old), len(current)))
		}
	}
	if len(parts) == 0 {
		return "no difference"
	}
	oldTables, newTables := ptyContextTableDigests(t, before[""]), ptyContextTableDigests(t, after[""])
	var tables []string
	for name, digest := range newTables {
		if oldTables[name] != digest {
			tables = append(tables, name)
		}
	}
	for name := range oldTables {
		if _, ok := newTables[name]; !ok {
			tables = append(tables, name+" (dropped)")
		}
	}
	slices.Sort(tables)
	return strings.Join(parts, "; ") + fmt.Sprintf("; tables with changed rows: %v", tables)
}

// ptyContextTableDigests hashes every table's rows in a private copy of the
// main database bytes. An unreadable copy gives one entry that says so.
func ptyContextTableDigests(t *testing.T, data []byte) map[string]string {
	t.Helper()
	digests := make(map[string]string)
	if len(data) == 0 {
		return digests
	}
	path := filepath.Join(t.TempDir(), "copy.sqlite3")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String())
	if err != nil {
		return map[string]string{"<unreadable>": err.Error()}
	}
	defer db.Close()
	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type='table' ORDER BY name")
	if err != nil {
		return map[string]string{"<unreadable>": err.Error()}
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil {
			names = append(names, name)
		}
	}
	_ = rows.Close()
	for _, name := range names {
		content, err := db.Query(`SELECT * FROM "` + name + `" ORDER BY rowid`)
		if err != nil {
			content, err = db.Query(`SELECT * FROM "` + name + `"`)
		}
		if err != nil {
			digests[name] = "unreadable: " + err.Error()
			continue
		}
		columns, _ := content.Columns()
		hash := sha256.New()
		for content.Next() {
			values := make([]any, len(columns))
			targets := make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			if err := content.Scan(targets...); err == nil {
				fmt.Fprintf(hash, "%q\n", values)
			}
		}
		_ = content.Close()
		digests[name] = fmt.Sprintf("%x", hash.Sum(nil))
	}
	return digests
}

func checkPTYContextOutput(t *testing.T, world, scenario, mode string, tmuxID core.IdentityID) {
	t.Helper()
	type result struct{ status, stdout, stderr string }
	prefix := filepath.Join(world, scenario+"-"+mode)
	readFile := func(suffix string) string {
		t.Helper()
		data, err := os.ReadFile(prefix + suffix)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	got := result{readFile(".status"), readFile(".out"), readFile(".err")}
	wantUnavailable := result{status: "0\n"}
	if mode == "json" {
		wantUnavailable.stdout = "{\"bound\":false,\"status\":\"unavailable\"}\n"
	}
	switch scenario {
	case "tmux-only", "competing-stale":
		if got.status != "0\n" || got.stderr != "" {
			t.Errorf("tmux control failed: %+q", got)
		}
		if mode == "json" {
			var doc callerContextDocument
			if err := json.Unmarshal([]byte(got.stdout), &doc); err != nil || !doc.Bound ||
				doc.ID != tmuxID || doc.Name != "Competing Tmux" {
				t.Errorf("tmux control = %q, %v, want bound competing identity %s", got.stdout, err, tmuxID)
			}
		} else if !strings.HasPrefix(got.stdout, "TMT identity: \"Competing Tmux\" (saved)\n") {
			t.Errorf("tmux control = %q, want saved competing identity", got.stdout)
		}
	default:
		if got != wantUnavailable {
			t.Errorf("PTY context result = %+q, want %+q", got, wantUnavailable)
		}
	}

	input, err := os.ReadFile(prefix + ".contributed")
	if scenario == "tmux-only" || scenario == "competing-stale" {
		var request struct {
			IdentityID core.IdentityID `json:"identityId"`
			Version    int             `json:"version"`
		}
		if err != nil || json.Unmarshal(input, &request) != nil || request.IdentityID != tmuxID || request.Version != 1 {
			t.Errorf("contribution input = %q, %v, want identity %s version 1", input, err, tmuxID)
		}
	} else if !os.IsNotExist(err) {
		t.Errorf("context contribution ran or could not be checked: %q, %v", input, err)
	}
}

func verifyPTYReentry(t *testing.T, launch string) {
	t.Helper()
	// The in-process setup for existing identities and Pi needs a migrated
	// database. Seed uses process-wide TMPDIR to validate the short socket root.
	seed := launch == "pi" || launch == "run detached" || launch == "resume" || launch == "resume detached" || launch == "new"
	if !seed {
		t.Parallel()
	}
	world, err := os.MkdirTemp("/tmp", "g3-pty-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(world) })
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	bin, provider := filepath.Join(world, flavor.Binary), filepath.Join(world, "codex")
	providerFixture := "../../test/fixtures/fakeprovider"
	if launch == "pi" {
		provider, providerFixture = filepath.Join(world, "pi"), "../../test/fixtures/fakepi"
	}
	var flags []string
	if flavor.NativeCompatible {
		flags = append(flags, "-tags=nativecompat")
	}
	if err := clitest.LinkBuild(ctx, bin, "../../cmd/tmt", flags...); err != nil {
		t.Fatal(err)
	}
	if launch == "pi-channel" {
		provider = installPrivatePiChannelFake(t, ctx, world)
	} else {
		if err := clitest.LinkBuild(ctx, provider, providerFixture, flags...); err != nil {
			t.Fatal(err)
		}
	}
	root, err := home.Resolve(func(key string) (string, bool) {
		if key == flavor.EnvHome {
			return filepath.Join(world, "state"), true
		}
		return "", false
	}, filepath.Join(world, "home"))
	if err != nil {
		t.Fatal(err)
	}
	if seed {
		t.Setenv("TMPDIR", filepath.Dir(world))
		storagetest.Seed(t, root.Dir)
	} else if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	const session = "ed3e0815-19b0-468f-897d-c4217150d2df"
	reentry := []string{"run", "--host", "pty", "--save", "--", "Member", provider}
	if launch == "channel-drift" {
		if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
			t.Fatal(err)
		}
		reentry = []string{"run", "--host", "pty", "--channel", "--save", "--", "Member", provider}
	}
	if launch == "pi-channel" {
		if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
			t.Fatal(err)
		}
		reentry = []string{"run", "--host", "pty", "--channel", "--save", "--", "Member", provider}
	}
	if launch == "bare" {
		// CLI-26: a bare registered provider (the fake named codex on PATH).
		reentry = []string{"run", "--host", "pty", "--save", "--", "codex"}
	}
	if launch == "run detached" || launch == "resume detached" {
		tmux, err := exec.LookPath("tmux")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(tmux, filepath.Join(world, "tmux")); err != nil {
			t.Fatal(err)
		}
	}
	if launch == "run detached" {
		identity := privatePTYResumeIdentity(t, ctx, root, session)
		seedUnmarkedPriorForPTYRun(t, ctx, root, identity, true)
	}
	if launch == "resume" || launch == "resume detached" || launch == "new" {
		identity := privatePTYResumeIdentity(t, ctx, root, session)
		if launch == "resume detached" {
			seedUnmarkedPriorForPTYRun(t, ctx, root, identity, true)
		}
		reentry = []string{"resume", "--host", "pty"}
		if launch == "new" {
			reentry = append(reentry, "--new")
		}
		reentry = append(reentry, "--", string(identity))
	}
	const id = "pty_0123456789abcdef0123456789abcdef"
	args := []string{"__pty-serve", filepath.Join(root.Dir, "pty"), id, "80", "24", bin}
	cmd := exec.CommandContext(ctx, bin, append(args, reentry...)...)
	cmd.Dir = world
	cmd.Env = invoke.OverlayEnv(tmuxtest.GuardEnv(), []string{
		"HOME=" + filepath.Join(world, "home"), flavor.EnvHome + "=" + root.Dir,
		"PATH=" + world + ":/usr/bin:/bin",
		"XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"),
		"CODEX_HOME=" + filepath.Join(world, "codex-home"),
		"CLAUDE_CONFIG_DIR=" + filepath.Join(world, "claude-home"),
		"GEMINI_CLI_HOME=" + filepath.Join(world, "gemini-home"),
		"TMT_EXECUTABLE=" + bin, "TMT_PTY_PANE=", "TMT_PTY_SOCKET=",
	})
	if launch == "check" {
		cmd.Env = invoke.OverlayEnv(cmd.Env, []string{"TMT_GO_CHECK_INPUT_TRACE=" + filepath.Join(world, "check-input")})
	}
	if launch == "channel-drift" {
		cmd.Env = invoke.OverlayEnv(cmd.Env, []string{"TMT_GO_CODEX_FIXTURE=" + world})
	}
	if launch == "pi" {
		cmd.Env = invoke.OverlayEnv(cmd.Env, []string{
			"TMT_PI_FIXTURE_DIR=" + world, "TMT_PI_FIXTURE_SCOPE=" + hookLaunchEnv,
			"TMT_PI_FIXTURE_NODE=" + os.Getenv("TMT_GO_PI_BRIDGE_NODE"),
			"PI_CODING_AGENT_DIR=" + filepath.Join(world, "pi-home"),
		})
	}
	if launch == "pi-channel" {
		cmd.Env = invoke.OverlayEnv(cmd.Env, []string{
			"TMT_TEST_ROOT=" + world, "PI_CODING_AGENT_DIR=" + filepath.Join(world, "pi-home"),
		})
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	if err := clitest.Start(cmd); err != nil {
		t.Fatal(err)
	}
	done := false
	defer func() {
		if !done {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	ready, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.HasPrefix(ready, "ready ") {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		done = true
		t.Fatalf("supervisor readiness %q: %v %s", ready, err, &diagnostic)
	}
	result, err := pty.AwaitMemberLaunch(ctx, root, id, uint64(cmd.Process.Pid))
	if err != nil || result.Exited != nil || result.Marker == "" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		done = true
		t.Fatalf("launch result %+v: %v %s", result, err, &diagnostic)
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var entry bindingEntry
	if launch == "bare" {
		entry = verifyBarePTYLaunch(t, ctx, root, store, id)
		// Native PtyDriver::probe: the live member is active, with the
		// built-in pane document and address.
		listing := exec.CommandContext(ctx, bin, "ls", string(entry.identity.Name), "--json")
		listing.Dir, listing.Env = cmd.Dir, cmd.Env
		listed, err := clitest.CombinedOutput(listing)
		if err != nil || !strings.Contains(string(listed), `"presence":"active","pane":{"id":"`+id+`","command":"",`) ||
			!strings.Contains(string(listed), `"cwd":"`) ||
			!strings.Contains(string(listed), `"location":{"host":"pty"}}`) || !strings.Contains(string(listed), `"address":"pty:`+id+`","driver":"pty"`) {
			t.Fatalf("Go ls of the bare member: %v %s", err, listed)
		}
		const learning = `"learning":{"step":"input","reason":"in_progress","nextStep":"Waiting for the first verified provider event."}`
		if strings.Count(string(listed), learning) != 1 {
			t.Fatalf("missing bare provider learning state: %s", listed)
		}
	} else {
		entry = readPrivatePTYEntry(t, ctx, store)
	}
	if entry.binding == nil || entry.binding.PaneID != id || entry.binding.Server.Host != "pty" ||
		entry.binding.Session.RuntimeState != "running" || entry.binding.Session.Runtime == nil {
		t.Fatalf("launch did not confirm an admitted binding: %+v", entry.binding)
	}
	// Native host/pty.rs resolve: the server ID is the host_servers row for
	// this supervisor incarnation, shared by every bind on it.
	registryID := func(binding core.Binding) string {
		t.Helper()
		id, err := store.HostServerID(ctx, storage.HostServerIncarnation{Host: "pty", SocketPath: binding.Server.Socket,
			ServerPID: binding.Server.PID, ServerStartTime: binding.Server.StartTime}, hookNowMs())
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if id := registryID(*entry.binding); id != entry.binding.Server.ID {
		t.Fatalf("pty server ID %s, registry %s", entry.binding.Server.ID, id)
	}
	if launch == "pi-channel" {
		// The single session_start must read the committed launch. An earlier
		// binding snapshot becomes stale when foreground admission commits.
		if entry.binding.Session.LaunchOwner == nil || entry.binding.Session.ProviderSessionID != nil {
			t.Fatalf("expected a managed Pi runtime awaiting startup: %+v", entry.binding.Session)
		}
		publishFixtureFile(t, filepath.Join(world, "pi-admitted"), []byte(fmt.Sprint(entry.binding.Session.Runtime.PID)))
		entry = awaitPrivatePiSession(t, ctx, store, root, world, cmd, &diagnostic)
	}
	boundSession := entry.binding.Session.ProviderSessionID
	switch launch {
	case "pi-channel":
		if boundSession == nil || *boundSession != "ace3e386-fa75-4420-a4fd-e377545441c7" {
			t.Fatalf("unexpected Pi channel session: %+v", entry.binding.Session)
		}
	case "resume", "resume detached":
		if boundSession == nil || *boundSession != session {
			t.Fatalf("resume bound session %v, want %s", boundSession, session)
		}
	case "channel-drift":
		if boundSession == nil || *boundSession != "60000000-0000-4000-8000-000000000001" {
			t.Fatalf("channel startup bound session %v", boundSession)
		}
	default:
		if boundSession != nil {
			t.Fatalf("fresh run unexpectedly admitted session %s", *boundSession)
		}
	}
	connection, err := pty.OpenTerminal(ctx, root, *entry.identity, *entry.binding)
	if err != nil {
		t.Fatal(err)
	}
	_ = connection.Close()
	if launch == "pi-channel" {
		verifyPTYPiChannelSendNow(t, ctx, store, cmd, bin, root, world, *entry.identity, *entry.binding)
	}
	if launch == "send-now" {
		verifyPTYSendNow(t, ctx, store, cmd, bin, root, *entry.identity, *entry.binding)
	}
	if talker, target, ok := strings.Cut(launch, "talk"); ok && target == "" {
		recipient := "Member"
		unbound := strings.HasSuffix(talker, "unbound-")
		if strings.HasSuffix(talker, "direct-") || unbound {
			// A built-in pane ID addresses its live bound member (CLI-14).
			recipient = entry.binding.PaneID
		}
		if unbound {
			// The supervisor stays live with no active binding: native's Pane route.
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, "DELETE FROM bindings WHERE id=?", entry.binding.ID); err != nil {
				t.Fatal(err)
			}
			_ = db.Close()
		}
		verifyPTYTalk(t, ctx, store, cmd, bin, recipient, unbound, root, *entry.identity, *entry.binding)
	}
	if launch == "check" {
		verifyPTYCheck(t, ctx, cmd, bin, launch, root, store, *entry.identity, *entry.binding)
	}
	if launch == "channel-drift" {
		verifyPTYChannelRefresh(t, ctx, root, world, store, *entry.identity, *entry.binding)
	}
	if launch == "pi" {
		verifyPTYManagedPiCallbacks(t, ctx, world, store, entry)
	}
	if launch == "kept" {
		first := *entry.binding
		entry = verifyKeptPTYRelaunch(t, ctx, root, store, cmd, entry)
		if entry.binding.ID == first.ID || entry.binding.Server != first.Server || registryID(*entry.binding) != first.Server.ID {
			t.Fatalf("relaunch rebind on one supervisor: %+v then %+v", first.Server, entry.binding.Server)
		}
	}
	if launch == "focus" {
		verifyPTYFocus(t, ctx, cmd, *entry.binding)
	} else {
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
	}
	_ = cmd.Wait()
	done = true
	observer := runtime.Observer{Process: process.Runner{}}
	providerRuntime := entry.binding.Session.Runtime
	expected := runtime.Incarnation{PID: int(providerRuntime.PID), Start: providerRuntime.StartIdentity}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		observation, err := observer.Observe(ctx, expected.PID)
		return observation.Match(expected) == runtime.Gone, err
	})
}

// This uses the same private Pi process as the native tmux launch replay.
// Built-in hook coordinates are taken from the authenticated supervisor.
func verifyPTYManagedPiCallbacks(t *testing.T, ctx context.Context, world string, store *storage.Storage, entry bindingEntry) {
	t.Helper()
	path := func(name string) string { return filepath.Join(world, name) }
	wait := func(name string) {
		t.Helper()
		waitForPrivateFake(t, ctx, func() (bool, error) {
			_, err := os.Stat(path(name))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
	}
	trigger := func(name string) {
		t.Helper()
		if err := os.WriteFile(path(name), nil, 0600); err != nil {
			t.Fatal(err)
		}
		wait(name + ".done")
	}
	wait("ready")
	trigger("forged")
	if got := readPrivatePTYEntry(t, ctx, store); got.binding.Session.ProviderSessionID != nil {
		t.Fatalf("forged owner recorded a session: %+v", got.binding.Session)
	}
	trigger("startup")
	got := readPrivatePTYEntry(t, ctx, store).binding
	if got.ID != entry.binding.ID || got.Session.RuntimeState != "running" || got.Session.Runtime == nil || *got.Session.Runtime != *entry.binding.Session.Runtime ||
		got.Session.ProviderSessionID == nil || *got.Session.ProviderSessionID != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("built-in startup did not learn the exact running Pi session: %+v", got)
	}
	if err := os.WriteFile(path("stop"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		binding := readPrivatePTYEntry(t, ctx, store).binding
		return binding.Session.RuntimeState == "ended", nil
	})
}

// Native pty_host/attach.rs checks that focus forwards input and restores
// the viewing terminal after supervisor loss without claiming program exit.
func verifyPTYFocus(t *testing.T, ctx context.Context, supervisor *exec.Cmd, binding core.Binding) {
	t.Helper()
	script, err := exec.LookPath("script")
	if err != nil {
		t.Fatal(err)
	}
	// Keep the terminal session leader alive to compare settings after
	// focus returns. Darwin revokes the terminal when its leader exits.
	const viewer = `
stty rows 24 cols 80 || exit 125
before=$(stty -g) || exit 125
"$@"
status=$?
after=$(stty -g) || exit 125
printf 'VIEWER-BEFORE:%s\nVIEWER-AFTER:%s\nVIEWER-EXIT:%s\n' "$before" "$after" "$status"
`
	view := []string{"/bin/sh", "-c", viewer, "focus-viewer", supervisor.Path, "focus", binding.PaneID}
	args := append([]string{"-q", "/dev/null"}, view...)
	if goruntime.GOOS != "darwin" {
		for i, arg := range view {
			view[i] = core.CommandWord(arg)
		}
		args = []string{"-q", "-e", "-E", "never", "-c", strings.Join(view, " "), "/dev/null"}
	}
	cmd := exec.CommandContext(ctx, script, args...)
	cmd.Dir = supervisor.Dir
	cmd.Env = invoke.OverlayEnv(supervisor.Env, []string{"TERM=xterm-256color", "SHELL=/bin/sh"})
	var display focusTerminalOutput
	cmd.Stdout, cmd.Stderr = &display, &display
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = input.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	readUntil := func(want string) {
		t.Helper()
		deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for !strings.Contains(display.String(), want) {
			select {
			case <-deadline.Done():
				t.Fatalf("focus terminal did not show %q: %q", want, display.String())
			case <-ticker.C:
			}
		}
	}
	readUntil("for agents")
	// The viewing terminal is raw now. Only the member can echo this input.
	if _, err := input.Write([]byte("focused-input\r")); err != nil {
		t.Fatal(err)
	}
	readUntil("focused-input")
	if err := supervisor.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	readUntil("VIEWER-EXIT:")
	_ = input.Close()
	if err := cmd.Wait(); err != nil ||
		focusTerminalField(t, display.String(), "VIEWER-EXIT:") != "1" ||
		!strings.Contains(display.String(), "does not prove the agent ended") ||
		strings.Contains(display.String(), "resume with:") {
		t.Fatalf("focus ended with %v: %q", err, display.String())
	}
	before := focusTerminalModes(t, display.String(), "VIEWER-BEFORE:")
	after := focusTerminalModes(t, display.String(), "VIEWER-AFTER:")
	if before != after {
		t.Fatalf("terminal modes changed after focus: before %q, after %q", before, after)
	}
}

// personTerminal opens a private terminal for in-process commands. Text sent to
// input is typed there; display collects what it shows.
func personTerminal(t *testing.T) (terminal *os.File, input io.Writer, display *focusTerminalOutput) {
	t.Helper()
	script, err := exec.LookPath("script")
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "tty")
	hold := "stty -echo cols 200; tty > " + core.CommandWord(name+".new") + "; mv " + core.CommandWord(name+".new") + " " + core.CommandWord(name) + "; exec sleep 60"
	args := []string{"-q", "/dev/null", "/bin/sh", "-c", hold}
	if goruntime.GOOS != "darwin" {
		args = []string{"-q", "-c", hold, "/dev/null"}
	}
	cmd := exec.CommandContext(t.Context(), script, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "SHELL=/bin/sh", "TERM=xterm"}
	display = &focusTerminalOutput{}
	cmd.Stdout, cmd.Stderr = display, display
	pipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pipe.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	waitForPrivateFake(t, t.Context(), func() (bool, error) {
		path, err := os.ReadFile(name)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err == nil {
			terminal, err = os.OpenFile(strings.TrimSpace(string(path)), os.O_RDWR, 0)
		}
		return err == nil, err
	})
	t.Cleanup(func() { _ = terminal.Close() })
	return terminal, pipe, display
}

func focusTerminalField(t *testing.T, display, label string) string {
	t.Helper()
	_, remainder, ok := strings.Cut(display, label)
	line, _, end := strings.Cut(remainder, "\n")
	if !ok || !end || line == "" {
		t.Fatalf("missing terminal field %q in %q", label, display)
	}
	return strings.TrimSpace(line)
}

func focusTerminalModes(t *testing.T, display, label string) string {
	t.Helper()
	line := focusTerminalField(t, display, label)
	if goruntime.GOOS != "darwin" {
		return line
	}
	// As in the native fixture, ignore Darwin's PENDIN kernel state
	// when comparing the restored modes and control characters.
	flags := strings.Split(line, ":")
	for i, flag := range flags {
		if raw, ok := strings.CutPrefix(flag, "lflag="); ok {
			value, err := strconv.ParseUint(raw, 16, 64)
			if err != nil {
				t.Fatal(err)
			}
			flags[i] = "lflag=" + strconv.FormatUint(value&^0x20000000, 16)
		}
	}
	return strings.Join(flags, ":")
}

type focusTerminalOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *focusTerminalOutput) Write(data []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(data)
}

func (o *focusTerminalOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

func readPrivatePTYEntry(t *testing.T, ctx context.Context, store ports.Store) bindingEntry {
	t.Helper()
	var entry bindingEntry
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		entry, err = readBindingEntry(tx, "Member", core.HostTargets{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return entry
}

func verifyKeptPTYRelaunch(t *testing.T, ctx context.Context, root home.Root, store *storage.Storage, supervisor *exec.Cmd, old bindingEntry) bindingEntry {
	t.Helper()
	const message = "finish original foreground"
	service, prepared := seedPrivateTerminalRequest(t, ctx, store, old.identity.ID, message)
	frame := output.RequestFrame(message, "Sender", string(prepared.RequestID), string(prepared.Receipt), nil)
	// The fake replies and exits only after reading a blank line beyond the
	// frame footer. The fixture's trailing newline leaves that last blank line
	// to the submit step, so exit cannot invalidate the between-step recheck.
	if outcome, err := pty.DeliverMember(ctx, root, *old.identity, *old.binding, frame+"\n", 0, false); err != nil || outcome != ports.DeliveryDelivered {
		t.Fatalf("fixture request outcome = %v, err = %v", outcome, err)
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		state, err := pty.ReadTerminalState(ctx, root, *old.identity, *old.binding)
		if errors.Is(err, pty.ErrTerminalUnverified) {
			return false, nil
		}
		return err == nil && state.Ended != nil && *state.Ended == (ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: 0}), err
	})
	result, err := service.Result(ctx, prepared.RequestID)
	if err != nil || result.Final == nil || result.Final.Body != "ack: "+message {
		t.Fatalf("fixture did not retain its terminal reply: %+v, %v", result, err)
	}
	relaunch := exec.CommandContext(ctx, supervisor.Path, "resume", "--host", "pty", "--new", "--", string(old.identity.ID))
	relaunch.Dir, relaunch.Env = supervisor.Dir, supervisor.Env
	if out, err := clitest.CombinedOutput(relaunch); err != nil || !strings.Contains(string(out), "started Member on host pty ("+old.binding.PaneID+")") {
		t.Fatalf("kept relaunch: %v %s", err, out)
	}
	fresh := readPrivatePTYEntry(t, ctx, store)
	if fresh.binding == nil || fresh.binding.ID == old.binding.ID || fresh.binding.IdentityID != old.binding.IdentityID ||
		fresh.binding.Server != old.binding.Server || fresh.binding.PaneID != old.binding.PaneID || fresh.binding.PanePID == old.binding.PanePID ||
		fresh.binding.Session.RuntimeState != "running" || fresh.binding.Session.Runtime == nil {
		t.Fatalf("kept relaunch did not confirm successor binding on the same terminal: %+v", fresh.binding)
	}
	return fresh
}

func seedPrivateTerminalRequest(t *testing.T, ctx context.Context, store *storage.Storage,
	recipient core.IdentityID, message string,
) (*storage.RequestService, core.PreparedRequest) {
	t.Helper()
	sender := core.IdentityID("60000000-0000-4000-8000-000000000011")
	now := hookNowMs()
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: sender, Name: "Sender", CanonicalName: "sender", Lifetime: core.LifetimeSaved}, now)
	}); err != nil {
		t.Fatal(err)
	}
	service := storage.NewRequestService(store, wallClock{})
	prepared, err := service.Enqueue(ctx, core.PrepareRequest{
		RequestID: "req_60000000-0000-4000-8000-000000000012",
		AttemptID: "60000000-0000-4000-8000-000000000013", Kind: core.RequestKindRequest,
		Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender},
		Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient}, Recipient: &recipient,
		Message: message, ExpiresAtMs: now + 60000, RetentionDays: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return service, prepared
}

func verifyPTYSendNow(t *testing.T, ctx context.Context, store *storage.Storage, supervisor *exec.Cmd, bin string,
	root home.Root, identity core.Identity, binding core.Binding,
) {
	t.Helper()
	const message = "private built-in wake!"
	_, prepared := seedPrivateTerminalRequest(t, ctx, store, identity.ID, message)
	request := prepared.RequestID
	send := func() sendNowReport {
		t.Helper()
		wake := exec.CommandContext(ctx, bin, "send-now", string(request), "--identity", "Sender", "--json")
		wake.Dir, wake.Env = supervisor.Dir, supervisor.Env
		got, err := clitest.CombinedOutput(wake)
		var report sendNowReport
		if decode := json.Unmarshal(got, &report); err != nil || decode != nil {
			t.Fatalf("send-now = %q, %v (decode %v)", got, err, decode)
		}
		return report
	}
	if report := send(); report != (sendNowReport{Status: "sent", RequestID: request, State: "delivered"}) {
		t.Fatalf("first send-now = %+v", report)
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		evidence, screen, err := pty.ReadMemberScreen(ctx, root, identity, binding)
		return evidence == core.BindingActive && strings.Contains(screen, "private built-in wake！") &&
			strings.Contains(screen, "add --quiet if you only confirm") && strings.Contains(screen, "chat output does not answer it."), err
	})
	if report := send(); report != (sendNowReport{Status: "already", RequestID: request, State: "delivered"}) {
		t.Fatalf("repeated send-now = %+v", report)
	}
}

// CLI-14: talk to a member on the built-in terminal routes through the
// binding's host (native delivery.rs send_messages with Host::for_server),
// keeps the durable receipt, and preserves the request bytes on screen.
func verifyPTYTalk(t *testing.T, ctx context.Context, store *storage.Storage, supervisor *exec.Cmd, bin, recipient string,
	unbound bool, root home.Root, identity core.Identity, binding core.Binding,
) {
	t.Helper()
	sender := core.IdentityID("60000000-0000-4000-8000-000000000011")
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: sender, Name: "Sender", CanonicalName: "sender", Lifetime: core.LifetimeSaved}, hookNowMs())
	}); err != nil {
		t.Fatal(err)
	}
	service := storage.NewRequestService(store, wallClock{})
	check := func(executable, message string) {
		t.Helper()
		talk := exec.CommandContext(ctx, executable, "talk", recipient, message+"!", "--detach", "--identity", "Sender", "--json")
		talk.Dir, talk.Env = supervisor.Dir, supervisor.Env
		got, err := clitest.CombinedOutput(talk)
		var report map[string]any
		if decode := json.Unmarshal(got, &report); err != nil || decode != nil {
			t.Fatalf("%s talk = %q, %v (decode %v)", executable, got, err, decode)
		}
		id, _ := report["requestId"].(string)
		if report["status"] != "sent" || report["pane"] != binding.PaneID || !strings.HasPrefix(id, "req_") {
			t.Fatalf("%s talk report %v", executable, report)
		}
		// The supervisor keeps the binding's marker after the row is gone, so
		// the same screen proof applies to both routes.
		waitForPrivateFake(t, ctx, func() (bool, error) {
			evidence, screen, err := pty.ReadMemberScreen(ctx, root, identity, binding)
			return evidence == core.BindingActive && strings.Contains(screen, message+"！") &&
				strings.Contains(screen, id), err
		})
		var attempt *core.RequestAttempt
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			attempt, err = tx.Requests().FindByID(core.RequestID(id))
			return err
		}); err != nil || attempt == nil || attempt.Originator.IdentityID == nil || *attempt.Originator.IdentityID != sender {
			t.Fatalf("%s retained attempt %+v: %v", executable, attempt, err)
		}
		if unbound {
			// A built-in pane ID with no supervisor socket is a missing pane.
			missing := exec.CommandContext(ctx, executable, "talk", "pty_ffffffffffffffffffffffffffffffff", "x", "--detach", "--identity", "Sender", "--json")
			missing.Dir, missing.Env = supervisor.Dir, supervisor.Env
			out, err := clitest.CombinedOutput(missing)
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 3 || !strings.Contains(string(out), `"code":"PANE_NOT_FOUND"`) {
				t.Fatalf("%s missing pane = %s, %v", executable, out, err)
			}
			pane := attempt.Route.Pane
			if attempt.Route.Kind != core.RequestRoutePane || attempt.Recipient != nil || attempt.Status != core.AttemptSent || pane == nil ||
				pane.PaneID != binding.PaneID || pane.Server.Host != "pty" || pane.Server.Socket != binding.Server.Socket ||
				pane.Server.PID != binding.Server.PID || pane.Server.ID != binding.Server.ID || pane.PanePID != binding.PanePID {
				t.Fatalf("%s unbound route %+v %+v", executable, attempt, pane)
			}
			return
		}
		if attempt.Route.Kind != core.RequestRouteInbox || attempt.Status != core.AttemptQueued || *attempt.Recipient != identity.ID {
			t.Fatalf("%s retained attempt %+v", executable, attempt)
		}
		if result, err := service.Result(ctx, core.RequestID(id)); err != nil || result.Final != nil {
			t.Fatalf("%s unanswered result %+v: %v", executable, result, err)
		}
	}
	// The fake provider answers one request and exits, so each launch takes one talk.
	check(bin, "private built-in talk")
}

// CLI-14: check reads a built-in member by name and by its pty_ pane ID like
// native check_command.rs (target.rs resolve, then host/pty.rs capture: one
// Capture and the last lines of the screen), and a missing pty_ pane is
// PANE_NOT_FOUND. The native case runs native check on the same kind of
// Go-supervised member.
func verifyPTYCheck(t *testing.T, ctx context.Context, supervisor *exec.Cmd, executable, engine string, root home.Root,
	store ports.Store, identity core.Identity, binding core.Binding,
) {
	t.Helper()
	run := func(args ...string) (int, []byte) {
		t.Helper()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir, cmd.Env = supervisor.Dir, supervisor.Env
		out, err := clitest.CombinedOutput(cmd)
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), out
		} else if err != nil {
			t.Fatal(err)
		}
		return 0, out
	}
	for _, target := range []string{"Member", binding.PaneID} {
		// The screen settles once the fake provider has drawn; compare the
		// capture with the screen read around it.
		waitForPrivateFake(t, ctx, func() (bool, error) {
			_, before, err := pty.ReadMemberScreen(ctx, root, identity, binding)
			if err != nil {
				return false, err
			}
			status, out := run("check", target, "--lines", "3", "--capture-only", "--json")
			_, after, err := pty.ReadMemberScreen(ctx, root, identity, binding)
			if err != nil || before != after {
				return false, err
			}
			var report struct {
				Target, Pane, Output string
				Lines                uint64
				Identity             *struct{ Name, CanonicalName string }
			}
			if status != 0 || json.Unmarshal(out, &report) != nil {
				t.Fatalf("%s check %s = %d %s", executable, target, status, out)
			}
			if report.Target != target || report.Pane != binding.PaneID || report.Lines != 3 || report.Identity == nil ||
				report.Identity.Name != string(identity.Name) || report.Identity.CanonicalName != identity.CanonicalName {
				t.Fatalf("%s check %s report %s", executable, target, out)
			}
			return report.Output == pty.TailLines(before, 3), nil
		})
	}
	const missing = "pty_ffffffffffffffffffffffffffffffff"
	status, out := run("check", missing, "--json")
	if want := `{"error":{"code":"PANE_NOT_FOUND","message":"Pane target '` + missing + `' was not found."}}`; status != 3 ||
		strings.TrimSpace(string(out)) != want {
		t.Fatalf("%s check missing pty pane = %d %s, want %s", executable, status, out, want)
	}
	// CLI-14: a pinned capture of the member (native target.rs
	// resolve_capture), then a pin to another name.
	status, out = run("check", string(identity.ID), "--expect-name", "Member", "--lines", "3", "--capture-only", "--json")
	if status != 0 || !strings.Contains(string(out), `"target":"`+string(identity.ID)+`","pane":"`+binding.PaneID+`"`) ||
		!strings.Contains(string(out), `"identity":{"name":"Member","canonicalName":"member"}`) {
		t.Fatalf("%s pinned check = %d %s", executable, status, out)
	}
	status, out = run("check", string(identity.ID), "--expect-name", "Other", "--capture-only", "--json")
	if want := `{"error":{"code":"IDENTITY_CHANGED","message":"The identity ` + string(identity.ID) + ` is now named 'Member', not 'Other'."}}`; status != 5 ||
		strings.TrimSpace(string(out)) != want {
		t.Fatalf("%s pinned check of another name = %d %s, want %s", executable, status, out, want)
	}
	runtimeKey, ownerKey := binding.Session.Runtime, binding.Session.LaunchOwner
	if runtimeKey == nil || ownerKey == nil {
		t.Fatalf("missing exact idle check fixture processes: %+v", binding.Session)
	}
	verifyNamedNonTmuxIdleCheck(t, ctx, root, string(identity.ID),
		runtime.Incarnation{PID: int(runtimeKey.PID), Start: runtimeKey.StartIdentity},
		runtime.Incarnation{PID: int(ownerKey.PID), Start: ownerKey.StartIdentity}, engine, "idle",
		func(captureOnly bool) {
			args := []string{"check", "Member", "--lines", "3", "--json"}
			if captureOnly {
				args = append(args, "--capture-only")
			}
			status, out := run(args...)
			if status != 0 || !strings.Contains(string(out), `"target":"Member","pane":"`+binding.PaneID+`","lines":3`) {
				t.Fatalf("%s idle check %v = %d %s", executable, args, status, out)
			}
		}, func(message string) (int, error) {
			data, err := os.ReadFile(filepath.Join(supervisor.Dir, "check-input"))
			if os.IsNotExist(err) {
				return 0, nil
			}
			return strings.Count(string(data), message), err
		})
	// CLI-14: a live supervisor whose marker no longer names the member is
	// not active, but its terminal still runs: the binding stays, and the
	// answer names both ways out (#8844).
	// The marker is cleared through native conditional_clear on the member.
	if cleared, err := pty.ClearMemberBinding(ctx, root, identity, binding); err != nil || !cleared {
		t.Fatalf("clear the member marker: %v %v", cleared, err)
	}
	status, out = run("check", "Member", "--capture-only", "--json")
	after := readPrivatePTYEntry(t, ctx, store)
	if want := `{"error":{"code":"NAME_NOT_FOUND","message":"Identity 'Member' is not active.","suggestion":"If Member is still in pane ` + binding.PaneID +
		`, run in it: ` + flavor.Binary + ` name --save Member. If not, run in it: ` + flavor.Binary + ` unbind"}}`; status != 3 ||
		strings.TrimSpace(string(out)) != want || after.identity == nil || after.binding == nil || after.binding.ID != binding.ID {
		t.Fatalf("%s check of a member whose marker was cleared = %d %s, want %s; identity %+v binding %+v",
			executable, status, out, want, after.identity, after.binding)
	}
}

type privateWakeReadHook struct {
	ports.RequestService
	after func()
}

func (s privateWakeReadHook) ReadClaimedWake(ctx context.Context, proof core.ReleasedWakeProof) (*core.ReleasedWakePayload, error) {
	payload, err := s.RequestService.ReadClaimedWake(ctx, proof)
	if err == nil && payload != nil {
		s.after()
	}
	return payload, err
}

func verifyPTYChannelRefresh(t *testing.T, ctx context.Context, root home.Root, world string, store *storage.Storage,
	identity core.Identity, binding core.Binding,
) {
	t.Helper()
	const message = "private built-in channel wake!"
	service, prepared := seedPrivateTerminalRequest(t, ctx, store, identity.ID, message)
	evidence, err := pty.ObserveMemberCaller(ctx, root, binding.PaneID, binding.Server.Socket, int(binding.PanePID))
	if err != nil || evidence == nil {
		t.Fatalf("initial fixture terminal proof: %v", err)
	}
	replacement := binding
	replacement.ID = "60000000-0000-4000-8000-000000000014"
	changeMarker := func(to core.Binding, previous core.BindingID) {
		t.Helper()
		if ok, err := evidence.PublishBinding(ctx, root, to, identity, &previous); err != nil || !ok {
			t.Fatalf("fixture marker change = %t, %v", ok, err)
		}
	}
	app := systemApplication()
	app.store = store
	read := false
	app.requests = privateWakeReadHook{RequestService: service, after: func() {
		read = true
		changeMarker(replacement, binding.ID)
	}}
	sender := "Sender"
	selection := identitySelection{explicit: &sender}
	report := app.sendNow(ctx, root, selection, string(prepared.RequestID), 0)
	failure, refused := report.(*output.Failure)
	if !read || !refused || failure.Code != "DELIVERY_CHANNEL_UNAVAILABLE" {
		t.Fatalf("send-now after marker replacement = %+v, read = %t", report, read)
	}
	if _, err := os.Stat(filepath.Join(world, "queued")); !os.IsNotExist(err) {
		t.Fatalf("the provider received a frame after its marker changed: %v", err)
	}
	changeMarker(binding, replacement.ID)
	app.requests = service
	report = app.sendNow(ctx, root, selection, string(prepared.RequestID), 0)
	if report != (sendNowReport{Status: "sent", RequestID: prepared.RequestID, State: "delivered"}) {
		t.Fatalf("send-now after exact marker restoration = %+v", report)
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		result, err := service.Result(ctx, prepared.RequestID)
		return err == nil && result.Final != nil && result.Final.Body == "ack: "+message, err
	})
}

func seedUnmarkedPriorForPTYRun(t *testing.T, ctx context.Context, root home.Root, identity core.IdentityID, lost bool) {
	t.Helper()
	server := tmuxtest.Start(t)
	client, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.EnsureServerID(ctx, server.Socket); err != nil {
		t.Fatal(err)
	}
	ref := ports.PaneRef{Server: server.Socket, PaneID: strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))}
	probe, err := client.ProbeBinding(ctx, ref)
	if err != nil || len(probe.Panes) != 1 || probe.Panes[0].Incarnation == nil || probe.Panes[0].Marker != nil {
		t.Fatalf("unmarked private prior pane: %+v, %v", probe, err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pane := probe.Panes[0]
	if _, err := db.ExecContext(ctx, `INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
		pane_pid,pane_incarnation,bound_at,last_verified_at)
		VALUES ('44444444-4444-4444-8444-444444444444',?,'tmux',?,?,?,?,?,?,?,'2100','2100')`,
		identity, pane.ID, probe.Server.ID, probe.Server.Socket, probe.Server.PID, probe.Server.StartTime, pane.PID, *pane.Incarnation); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER require_reconciled_prior BEFORE INSERT ON binding_reservations
		WHEN NEW.old_binding_id IS NOT NULL OR EXISTS(SELECT 1 FROM bindings WHERE identity_id=NEW.identity_id)
		BEGIN SELECT RAISE(ABORT,'old attachment survived until reserve'); END`); err != nil {
		t.Fatal(err)
	}
	if lost {
		server.Run("new-window", "-d", "-t", "t:", "/bin/cat")
		server.Run("kill-pane", "-t", ref.PaneID)
	}
}

func privatePTYResumeIdentity(t *testing.T, ctx context.Context, root home.Root, session string) core.IdentityID {
	t.Helper()
	const id core.IdentityID = "60000000-0000-4000-8000-000000000010"
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	insertErr := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: id, Name: "Member", CanonicalName: "member", Lifetime: core.LifetimeSaved}, 1000)
	})
	if err := errors.Join(insertErr, store.Close()); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO identity_session_preferences
		(identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id, channel)
		VALUES (?, 'codex', 'codex', 'embedded', ?, 0)`, id, session)
	storagetest.KnowStartOptions(t, db)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	return id
}

// verifyBarePTYLaunch pins native run.rs naming on the built-in host: a bare
// registered provider binds a saved automatic identity <provider>-<12 hex>
// (bind_auto_identity) and reports the automatic-name line on the member's
// terminal before the agent starts (run.rs:688-695).
func verifyBarePTYLaunch(t *testing.T, ctx context.Context, root home.Root, store ports.Store, pane string) bindingEntry {
	t.Helper()
	var entry bindingEntry
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		entry, err = readPTYBindingEntry(tx, pane)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if entry.identity == nil || !regexp.MustCompile(`^codex-[0-9a-f]{12}$`).MatchString(string(entry.identity.Name)) ||
		entry.identity.Lifetime != core.LifetimeSaved {
		t.Fatalf("bare provider identity: %+v", entry.identity)
	}
	want := "Saved name: " + string(entry.identity.Name) + "; name this agent with " + flavor.Binary + " this <name>"
	waitForPrivateFake(t, ctx, func() (bool, error) {
		_, screen, err := pty.ReadMemberScreen(ctx, root, *entry.identity, *entry.binding)
		return strings.Contains(screen, want), err
	})
	return entry
}
