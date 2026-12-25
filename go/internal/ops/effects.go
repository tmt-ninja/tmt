package ops

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Host effects of member actions (effects.rs): opening links, copying text,
// tmux reads and focus moves.

const effectTimeout = 3 * time.Second

// StartDetached starts argv with null stdio in its own process group.
// The long-lived board reaps the process independently of its action lane.
func StartDetached(argv []string) (*exec.Cmd, error) {
	if len(argv) == 0 {
		return nil, errors.New("no program to run")
	}
	child := exec.Command(argv[0], argv[1:]...)
	sys.OwnProcessGroup(child)
	if err := child.Start(); err != nil {
		return nil, errors.New("Could not start " + argv[0] + ": " + rustIOError(err))
	}
	return child, nil
}

func spawnDetached(argv []string) error {
	child, err := StartDetached(argv)
	if err != nil {
		return err
	}
	return child.Process.Release()
}

func hasSpaceOrControl(text string) bool {
	return strings.IndexFunc(text, func(c rune) bool { return unicode.IsSpace(c) || isControl(c) }) >= 0
}

func webLink(link string) (string, error) {
	rest, ok := strings.CutPrefix(link, "https://")
	if !ok {
		if rest, ok = strings.CutPrefix(link, "http://"); !ok {
			return "", errors.New("Only http(s) links open; refused '" + link + "'.")
		}
	}
	host := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		host = rest[:i]
	}
	if host == "" || hasSpaceOrControl(link) {
		return "", errors.New("'" + link + "' is not a valid web link.")
	}
	return link, nil
}

func openableLink(link string) (string, error) {
	if address, ok := strings.CutPrefix(link, "mailto:"); ok && address != "" {
		if hasSpaceOrControl(link) {
			return "", errors.New("'" + link + "' is not a valid mail link.")
		}
		return link, nil
	}
	return webLink(link)
}

// defaultLink is pr_link, then link, then the first *_link field.
func defaultLink(row any) (string, bool) {
	fields, ok := Path(row, "fields").(*Object)
	if !ok {
		return "", false
	}
	for _, key := range []string{"pr_link", "link"} {
		if value, ok := Str(fields.Get(key)); ok {
			return value, true
		}
	}
	for _, key := range fields.Keys() {
		if strings.HasSuffix(key, "_link") {
			value, ok := Str(fields.Get(key))
			return value, ok
		}
	}
	return "", false
}

func openArgv(link string, opener []string) []string {
	if opener == nil {
		program := "xdg-open"
		if runtime.GOOS == "darwin" {
			program = "open"
		}
		return []string{program, link}
	}
	argv := make([]string, 0, len(opener)+1)
	placed := false
	for _, arg := range opener {
		placed = placed || strings.Contains(arg, "{url}")
	}
	for _, arg := range opener {
		if placed {
			arg = strings.ReplaceAll(arg, "{url}", link)
		}
		argv = append(argv, arg)
	}
	if !placed {
		argv = append(argv, link)
	}
	return argv
}

func cmdSafe(link string) bool { return !strings.ContainsAny(link, "&|<>^%\"()") }

func openLink(link string, opener []string) error {
	link, err := openableLink(link)
	if err != nil {
		return err
	}
	argv := openArgv(link, opener)
	if argv[0] == "cmd.exe" && !cmdSafe(link) {
		return errors.New("cmd.exe cannot open this link safely; copy it instead.")
	}
	return spawnDetached(argv)
}

// Copied is where copied text went.
type Copied uint8

const (
	CopiedProgram Copied = iota
	CopiedClipboard
	CopiedTmuxBuffer
)

func (c Copied) name() string {
	return [...]string{"program", "clipboard", "tmux-buffer"}[c]
}

func (c Copied) describe() string {
	return [...]string{"Copied with the configured clipboard program.", "Copied to the clipboard.",
		"Copied to a tmux buffer, not to the clipboard. Paste it in tmux with prefix ]."}[c]
}

func base64Text(data []byte) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var b strings.Builder
	for i := 0; i < len(data); i += 3 {
		chunk := data[i:min(i+3, len(data))]
		var n uint32
		for j, c := range chunk {
			n |= uint32(c) << (16 - 8*j)
		}
		for j := 0; j < 4; j++ {
			if j <= len(chunk) {
				b.WriteByte(alphabet[n>>(18-6*j)&63])
			} else {
				b.WriteByte('=')
			}
		}
	}
	return b.String()
}

func osc52(text string) string { return "\x1b]52;c;" + base64Text([]byte(text)) + "\a" }

type effectRun struct {
	success bool
	code    *int
	stdout  string
	stderr  []byte
}

func runEffect(program string, args []string, input []byte) (*effectRun, *invoke.Error) {
	return runBounded(program, args, input, effectTimeout, 64*1024)
}

// runBounded is runner::run: one bounded child, stdin from input.
func runBounded(program string, args []string, input []byte, timeout time.Duration, limit int) (*effectRun, *invoke.Error) {
	output, err := invoke.Run(invoke.Request{Program: program, Args: args, Input: input,
		Deadline: time.Now().Add(timeout), MaxStreamBytes: limit}, nil)
	if err != nil {
		return nil, err
	}
	run := &effectRun{success: !output.Status.Signaled && output.Status.Code == 0, stdout: string(output.Stdout), stderr: output.Stderr}
	if !output.Status.Signaled {
		run.code = &output.Status.Code
	}
	return run, nil
}

func unfinishedCause(err *invoke.Error) (string, string) {
	switch err.Kind {
	case invoke.FailureSpawn:
		return "Could not start %s.", "won't start"
	case invoke.FailureDeadline:
		return "%s did not finish in time.", "timed out"
	case invoke.FailureOutputLimit:
		return "%s printed more than expected.", "too long"
	case invoke.FailureInterrupted:
		return "%s was cancelled.", "cancelled"
	}
	return "Could not talk to %s.", "I/O failed"
}

func tmuxRun(socket string, args []string, input []byte) (string, error) {
	program, ok := invoke.FindExecutable("tmux", invoke.Getenv("PATH"))
	if !ok {
		program = "tmux"
	}
	run, err := runEffect(program, append([]string{"-S", socket}, args...), input)
	if err != nil {
		format, _ := unfinishedCause(err)
		return "", errors.New(strings.Replace(format, "%s", "tmux", 1))
	}
	if !run.success {
		return "", errors.New("tmux refused the clipboard request.")
	}
	return strings.TrimSpace(run.stdout), nil
}

// BoardTerminalFeatures observes the host once. The terminal session owns
// requesting and releasing the modes, never changing server options.
func BoardTerminalFeatures() (shiftEnter, links bool) {
	socket := tmuxSocket()
	if socket != "" {
		mode, _ := tmuxRun(socket, []string{"show-options", "-sv", "extended-keys"}, nil)
		if mode == "on" || mode == "always" {
			format, _ := tmuxRun(socket, []string{"show-options", "-sv", "extended-keys-format"}, nil)
			shiftEnter = format == "csi-u"
		}
	}
	if force := invoke.Getenv("FORCE_HYPERLINK"); force != "" {
		return shiftEnter, force != "0"
	}
	if socket != "" {
		info, _ := tmuxRun(socket, []string{"display-message", "-p", "#{version} #{client_termfeatures}"}, nil)
		version, features, _ := strings.Cut(info, " ")
		major, minor, ok := tmuxVersion("tmux " + version)
		return shiftEnter, ok && (major > 3 || major == 3 && minor >= 4) && strings.Contains(","+features+",", ",hyperlinks,")
	}
	if invoke.Getenv("STY") != "" {
		return false, false
	}
	program, term := invoke.Getenv("TERM_PROGRAM"), invoke.Getenv("TERM")
	vte, _ := strconv.Atoi(invoke.Getenv("VTE_VERSION"))
	return false, program == "iTerm.app" || program == "WezTerm" || program == "ghostty" || program == "vscode" ||
		term == "xterm-kitty" || term == "xterm-ghostty" || term == "alacritty" || strings.HasPrefix(term, "foot") ||
		invoke.Getenv("KITTY_WINDOW_ID") != "" || invoke.Getenv("WT_SESSION") != "" || invoke.Getenv("KONSOLE_VERSION") != "" || vte >= 5000
}

func tmuxVersion(text string) (int, int, bool) {
	number, ok := strings.CutPrefix(strings.TrimSpace(text), "tmux ")
	if !ok {
		return 0, 0, false
	}
	for {
		rest, cut := strings.CutPrefix(number, "next-")
		if !cut {
			break
		}
		number = rest
	}
	parts := strings.SplitN(number, ".", 3)
	if len(parts) < 2 {
		return 0, 0, false
	}
	major, err := strconv.ParseUint(parts[0], 10, 32)
	if err != nil {
		return 0, 0, false
	}
	digits := parts[1]
	for i, c := range digits {
		if c < '0' || c > '9' {
			digits = digits[:i]
			break
		}
	}
	minor, err := strconv.ParseUint(digits, 10, 32)
	if err != nil {
		return 0, 0, false
	}
	return int(major), int(minor), true
}

func clipboardFailure(program, cause string) error {
	name := filepath.Base(program)
	if name == "" || name == "." || name == "/" {
		name = "clipboard"
	}
	return errors.New("Copy failed: " + cause + " (" + name + ")")
}

func copyText(text string, program []string, socket string) (Copied, error) {
	if program != nil {
		run, err := runEffect(program[0], program[1:], []byte(text))
		if err != nil {
			_, cause := unfinishedCause(err)
			return 0, clipboardFailure(program[0], cause)
		}
		if run.success {
			return CopiedProgram, nil
		}
		cause := "terminated"
		if run.code != nil {
			cause = "exit " + strconv.Itoa(*run.code)
		}
		return 0, clipboardFailure(program[0], cause)
	}
	if socket != "" {
		version, _ := tmuxRun(socket, []string{"-V"}, nil)
		major, minor, ok := tmuxVersion(version)
		if ok && (major > 3 || major == 3 && minor >= 2) && tmuxForwardsClipboard(socket) {
			if _, err := tmuxRun(socket, []string{"load-buffer", "-w", "-"}, []byte(text)); err != nil {
				return 0, err
			}
			return CopiedClipboard, nil
		}
		// Over SSH a clipboard tool may reach only the remote machine.
		// Keep the text available to the attached user in tmux as well.
		if _, err := tmuxRun(socket, []string{"load-buffer", "-"}, []byte(text)); err != nil {
			return 0, err
		}
		for _, argv := range clipboardPrograms(true) {
			run, err := runEffect(argv[0], argv[1:], []byte(text))
			if err != nil {
				return CopiedTmuxBuffer, nil
			}
			if run.success {
				return CopiedClipboard, nil
			}
		}
		return CopiedTmuxBuffer, nil
	}
	terminal, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
	if err != nil {
		return 0, errors.New("No terminal to copy through: " + rustIOError(err))
	}
	defer terminal.Close()
	if _, err := terminal.WriteString(osc52(text)); err != nil {
		return 0, errors.New("Could not write to the terminal: " + rustIOError(err))
	}
	return CopiedClipboard, nil
}

func tmuxForwardsClipboard(socket string) bool {
	setting, _ := tmuxRun(socket, []string{"show", "-sv", "set-clipboard"}, nil)
	if setting != "on" && setting != "external" {
		return false
	}
	clients, _ := tmuxRun(socket, []string{"list-clients"}, nil)
	return clients != ""
}

func clipboardPrograms(write bool) [][]string {
	var programs [][]string
	for _, tool := range []struct {
		display     string
		read, write []string
	}{
		{"", []string{"pbpaste"}, []string{"pbcopy"}},
		{"WAYLAND_DISPLAY", []string{"wl-paste", "--no-newline"}, []string{"wl-copy"}},
		{"DISPLAY", []string{"xclip", "-selection", "clipboard", "-o"}, []string{"xclip", "-selection", "clipboard", "-i"}},
		{"DISPLAY", []string{"xsel", "--clipboard", "--output"}, []string{"xsel", "--clipboard", "--input"}},
	} {
		if tool.display != "" && invoke.Getenv(tool.display) == "" {
			continue
		}
		argv := tool.read
		if write {
			argv = tool.write
		}
		if path, ok := invoke.FindExecutable(argv[0], invoke.Getenv("PATH")); ok && (!write || filepath.IsAbs(path)) {
			argv[0] = path
			programs = append(programs, argv)
		}
	}
	return programs
}

// clipboardReadLimit bounds one paste; a composer takes no more anyway.
const clipboardReadLimit = 1 << 20

// readClipboard is the system clipboard's text, for a paste key that reached
// the board instead of the terminal. A terminal does not answer a clipboard
// query without asking, so the host's own tool reads it, and in tmux without
// one, the newest buffer.
func readClipboard(socket string) (string, error) {
	for _, argv := range clipboardPrograms(false) {
		run, err := runBounded(argv[0], argv[1:], nil, effectTimeout, clipboardReadLimit)
		if err != nil {
			_, cause := unfinishedCause(err)
			return "", errors.New("Paste failed: " + cause + " (" + filepath.Base(argv[0]) + ")")
		}
		if run.success {
			return run.stdout, nil
		}
	}
	if socket != "" {
		return tmuxRun(socket, []string{"save-buffer", "-"}, nil)
	}
	return "", errors.New("Cannot read the clipboard here. Use your terminal's paste key.")
}

// tmuxSocket is the socket of the tmux this process runs in, from $TMUX.
func tmuxSocket() string {
	socket, _, _ := strings.Cut(invoke.Getenv("TMUX"), ",")
	return socket
}

// focusResult is `tmt focus`'s answer.
type focusResult struct {
	pane   string
	from   *string
	client string
}

func focusPane(core *Core, target string) (focusResult, *SquadError) {
	focused, err := core.JSON("focus", target)
	if err != nil {
		return focusResult{}, err
	}
	result := focusResult{}
	result.pane, _ = Str(Path(focused, "focused", "pane"))
	result.client, _ = Str(Path(focused, "client"))
	if from, ok := Str(Path(focused, "from", "pane")); ok {
		result.from = &from
	}
	return result, nil
}
