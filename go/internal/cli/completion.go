package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const completionStartupLimit = 1024 * 1024

var completionShells = []string{"bash", "zsh", "fish"}

type completionReport struct {
	Shell     string   `json:"shell"`
	Detected  *string  `json:"detectedShell"`
	Installed bool     `json:"installed"`
	Evidence  string   `json:"evidence"`
	File      string   `json:"file"`
	Line      string   `json:"line"`
	Warnings  []string `json:"warnings"`
}

func (r completionReport) JSON() any                  { return r }
func (r completionReport) HumanStream() output.Stream { return output.Stdout }
func (r completionReport) ExitStatus() int            { return 0 }

func (r completionReport) Human(w io.Writer) error {
	term := outputTerminal(w)
	detected := "unknown"
	if r.Detected != nil {
		detected = *r.Detected
	}
	configured := "not installed (startup-file evidence)"
	if r.Installed {
		configured = "already installed (startup-file evidence)"
	}
	if err := clistyle.WriteDetail(w, term, "Shell completion", []clistyle.DetailField{
		{Label: "shell", Value: r.Shell}, {Label: "detected", Value: detected},
		{Label: "file", Value: r.File}, {Label: "line", Value: r.Line},
		{Label: "configured", Value: configured},
	}); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "This checks startup-file text, not functions loaded in your current shell."); err != nil {
		return err
	}
	if r.Shell == "zsh" {
		if _, err := fmt.Fprintln(w, "Place the line after zsh completion initialization (compinit or your shell framework)."); err != nil {
			return err
		}
	}
	for _, warning := range r.Warnings {
		if err := clistyle.WriteHint(w, term, warning); err != nil {
			return err
		}
	}
	return nil
}

func completionSetupLine(shell string) string {
	if shell == "fish" {
		return flavor.Binary + " __completion-script fish | source"
	}
	return "source <(" + flavor.Binary + " __completion-script " + shell + ")"
}

func inspectCompletion(inv invocation, lookup func(string) (string, bool)) output.Report {
	envShell, _ := lookup("SHELL")
	report := completionReport{Evidence: "startup-file", Warnings: []string{}}
	if detected := filepath.Base(envShell); slices.Contains(completionShells, detected) {
		report.Detected = &detected
		report.Shell = detected
	}
	if len(inv.operands) == 1 {
		report.Shell = inv.operands[0]
	}
	if report.Shell == "" {
		return bindingFailure("COMPLETION_SHELL_UNKNOWN", "Cannot detect a supported shell from SHELL; specify bash, zsh, or fish.", 1)
	}
	userHome, err := processHome()
	if err != nil {
		return bindingFailure("COMPLETION_ERROR", "Cannot determine the home directory", 1)
	}
	path, err := completionStartup(report.Shell, userHome, lookup)
	if err != nil {
		return bindingFailure("COMPLETION_ERROR", err.Error(), 1)
	}
	report.File, report.Line = path, completionSetupLine(report.Shell)
	data, err := process.ReadInputFile(path, completionStartupLimit)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return bindingFailure("COMPLETION_ERROR", fmt.Sprintf("Cannot inspect %s: %v", path, err), 1)
	}
	if len(data) > completionStartupLimit {
		return bindingFailure("COMPLETION_ERROR", fmt.Sprintf("Cannot inspect %s: startup file exceeds 1048576 bytes.", path), 1)
	}
	if !utf8.Valid(data) {
		return bindingFailure("COMPLETION_ERROR", fmt.Sprintf("Cannot inspect %s: startup file must be valid UTF-8.", path), 1)
	}
	report.inspectText(string(data))
	return report
}

func completionStartup(shell, home string, lookup func(string) (string, bool)) (string, error) {
	switch shell {
	case "bash":
		return filepath.Abs(filepath.Join(home, ".bashrc"))
	case "zsh":
		base, _ := lookup("ZDOTDIR")
		if base == "" {
			base = home
		}
		return filepath.Abs(filepath.Join(base, ".zshrc"))
	case "fish":
		base, _ := lookup("XDG_CONFIG_HOME")
		if base == "" {
			base = filepath.Join(home, ".config")
		}
		return filepath.Abs(filepath.Join(base, "fish", "config.fish"))
	default:
		panic("completion shell not validated")
	}
}

func (r *completionReport) inspectText(text string) {
	lines := strings.Split(text, "\n")
	compinit := slices.IndexFunc(lines, isCompinitLine)
	candidates := 0
	for index, raw := range lines {
		line, _, _ := strings.Cut(raw, "#")
		tokens := strings.FieldsFunc(line, func(ch rune) bool {
			return unicode.IsSpace(ch) || strings.ContainsRune("();|<>", ch)
		})
		found := false
		for i := 1; i < len(tokens); i++ {
			if tokens[i] == "__completion-script" && filepath.Base(strings.Trim(tokens[i-1], "\"'")) == flavor.Binary {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		candidates++
		normalized := strings.Join(strings.Fields(line), " ")
		if normalized == r.Line || r.Shell != "fish" && normalized == strings.Replace(r.Line, "source ", ". ", 1) {
			r.Installed = true
			if r.Shell == "zsh" && compinit >= 0 && index < compinit {
				r.Warnings = append(r.Warnings, fmt.Sprintf("Line %d precedes any recognized compinit call; place completion after compinit.", index+1))
			}
		} else {
			r.Warnings = append(r.Warnings, fmt.Sprintf("Line %d mentions completion but is not a recognized setup line for this shell; inspect it manually.", index+1))
		}
	}
	if candidates > 1 {
		r.Warnings = append(r.Warnings, "Multiple completion lines found; remove duplicates manually.")
	}
	if r.Shell == "zsh" && compinit < 0 {
		r.Warnings = append(r.Warnings, "No literal compinit call recognized; your shell framework may initialize completion. Place the displayed line after completion initialization.")
	}
}

func isCompinitLine(raw string) bool {
	line, _, _ := strings.Cut(raw, "#")
	for _, command := range strings.FieldsFunc(line, func(ch rune) bool { return ch == ';' || ch == '&' }) {
		words := strings.Fields(command)
		if len(words) > 0 && words[0] == "compinit" || len(words) > 1 && words[0] == "command" && words[1] == "compinit" {
			return true
		}
	}
	return false
}

var bashCompletion = `# Dynamic identity discovery uses TMT's grammar; command arguments belong to the
# selected command's completion, never to a second provider list here.
_tmt_go_complete() {
    local line offset spec function_name command_name quoted before open_quote
    local -a result query_words
    local query_cword=$COMP_CWORD
    query_words=("${COMP_WORDS[@]}")
    if declare -F _get_comp_words_by_ref >/dev/null; then
        _get_comp_words_by_ref -n = -w query_words -i query_cword
    elif ((COMP_CWORD >= 2)) && [[ ${COMP_WORDS[COMP_CWORD-1]} == = && ${COMP_WORDS[COMP_CWORD-2]} == --identity ]]; then
        # Readline splits '=' even inside an option word. Only rejoin this
        # tokenization when the actual input has no separating whitespace.
        before=${COMP_LINE:0:COMP_POINT-${#COMP_WORDS[COMP_CWORD]}}
        if [[ $before == *--identity= ]]; then
            query_words=("${COMP_WORDS[@]:0:COMP_CWORD-2}" "--identity=${COMP_WORDS[COMP_CWORD]}")
            query_cword=$((COMP_CWORD-2))
        fi
    fi
    # Readline can retain an unfinished opening quote in the current token.
    # Remove only that prefix for identity lookup; earlier arguments stay exact.
    case ${query_words[query_cword]} in
        \"*|\'*)
            open_quote=${query_words[query_cword]:0:1}
            query_words[query_cword]=${query_words[query_cword]:1}
            ;;
    esac
    result=()
    while IFS= read -r line; do result+=("$line"); done < <(
        ` + flavor.Binary + ` __complete -- "${query_words[@]:1:query_cword}" 2>/dev/null
    )
    case "${result[0]}" in
        root) ` + clapStaticFunction + ` "$@"; COMPREPLY+=("${result[@]:1}") ;;
        static) _tmt_go_static "$query_cword" "${query_words[@]}";;
        files)
            COMPREPLY=()
            while IFS= read -r line; do
                printf -v quoted '%q' "$line"
                if [[ -n $open_quote ]]; then quoted=$line; fi
                COMPREPLY+=("$quoted")
            done < <(compgen -f -- "${query_words[query_cword]}")
            ;;
        identities|candidates)
            COMPREPLY=()
            for line in "${result[@]:1}"; do
                printf -v quoted '%q' "$line"
                if [[ -n $open_quote ]]; then quoted=$line; fi
                if [[ ${result[0]} == identities && ${COMP_WORDS[COMP_CWORD]} == --identity=* ]]; then
                    quoted="--identity=$quoted"
                fi
                COMPREPLY+=("$quoted")
            done
            ;;
        command)
            offset=$((${result[1]} + 1))
            if declare -F _comp_command_offset >/dev/null; then
                _comp_command_offset "$offset"
                return
            fi
            # Without bash-completion, already registered function completions
            # still work. Locals preserve the caller's completion context.
            local -a COMP_WORDS=("${COMP_WORDS[@]:offset}")
            local COMP_CWORD=$((COMP_CWORD - offset))
            command_name=${COMP_WORDS[0]}
            COMPREPLY=()
            if ((COMP_CWORD == 0)); then
                while IFS= read -r line; do COMPREPLY+=("$line"); done < <(compgen -c -- "$command_name")
                return
            fi
            spec=$(complete -p -- "$command_name" 2>/dev/null)
            if [[ $spec =~ ' -F '([^ ]+) ]]; then
                function_name=${BASH_REMATCH[1]}
                "$function_name" "$command_name" "${COMP_WORDS[COMP_CWORD]}" "${COMP_WORDS[COMP_CWORD-1]}"
            else
                while IFS= read -r line; do COMPREPLY+=("$line"); done < <(compgen -f -- "${COMP_WORDS[COMP_CWORD]}")
            fi
            ;;
        *) _tmt_go_static "$query_cword" "${query_words[@]}";;
    esac
}
if [[ ${BASH_VERSINFO[0]} -gt 4 || ${BASH_VERSINFO[0]} -eq 4 && ${BASH_VERSINFO[1]} -ge 4 ]]; then
    complete -F _tmt_go_complete -o nosort -o default ` + flavor.Binary + `
else
    complete -F _tmt_go_complete -o default ` + flavor.Binary + `
fi

_tmt_go_static() {
    local index=$1 candidate
    shift
    local -a query_words=("$@")
    COMPREPLY=()
    while IFS= read -r candidate; do
        COMPREPLY+=("$candidate")
    done < <(
        if ((index == 0)) || ! _tmt_go_options "${query_words[index]}" "${query_words[@]:1:index-1}"; then
            ` + flavor.Binary + ` __complete --literal -- "${query_words[@]:1:index}" 2>/dev/null
        fi
    )
}
`

var zshCompletion = `_tmt_go_complete() {
    local -a result
    local offset
    result=("${(@f)$(` + flavor.Binary + ` __complete -- "${(@Q)words[2,CURRENT]}" 2>/dev/null)}")
    case $result[1] in
        root)
            ` + clapStaticFunction + ` "$@"
            compadd -V extensions -- "${(@)result[2,-1]}"
            ;;
        static)
            _tmt_go_static
            ;;
        candidates) compadd -V extensions -- "${(@)result[2,-1]}" ;;
        files) _files ;;
        identities)
            compset -P '--identity='
            compadd -V identities -- "${(@)result[2,-1]}"
            ;;
        command)
            offset=$((result[2] + 1))
            shift offset words
            (( CURRENT -= offset ))
            _normal -p ` + flavor.Binary + `
            ;;
        *) _tmt_go_static ;;
    esac
}

_tmt_go_static() {
    local -a candidates
    candidates=("${(@f)$(
        _tmt_go_options "${(Q)words[CURRENT]}" "${(@Q)words[2,CURRENT-1]}" ||
            ` + flavor.Binary + ` __complete --literal --zsh-order -- "${(@Q)words[2,CURRENT]}" 2>/dev/null
    )}")
    if (( ${#candidates} )); then
        compadd -a candidates
    else
        _files
    fi
}
compdef _tmt_go_complete ` + flavor.Binary + `
`

const fishCompletion = `function __tmt_go_complete
    set -l prior (commandline -opc)
    set -l current (commandline -ct)
    set -l decoded (string unescape -- "$current")
    set -l result (` + flavor.Binary + ` __complete -- $prior[2..-1] "$decoded" 2>/dev/null)
    switch "$result[1]"
        case candidates
            printf '%s\n' $result[2..-1]
        case files
            __fish_complete_path "$decoded"
        case identities
            if string match -q -- '--identity=*' "$current"
                for candidate in $result[2..-1]
                    printf '%s\n' "--identity=$candidate"
                end
            else
                printf '%s\n' $result[2..-1]
            end
        case command
            set -l first (math $result[2] + 2)
            set -l line (string join ' ' -- (string escape -- $prior[$first..-1]))
            if test -n "$line"
                set line "$line "
            end
            complete -C "$line$current"
        case '*'
            ` + flavor.Binary + ` __complete --literal -- $prior[2..-1] "$decoded" 2>/dev/null
    end
end
complete -c ` + flavor.Binary + ` -f -k -a '(__tmt_go_complete)'
`

func writeCompletionScript(w io.Writer, shell string) error {
	scripts := map[string]string{"bash": bashCompletion, "zsh": zshCompletion, "fish": fishCompletion}
	script := scripts[shell]
	if shell == "bash" || shell == "zsh" {
		var generated strings.Builder
		if shell == "bash" {
			writeClapBashRoot(&generated)
		} else {
			writeClapZshRoot(&generated)
		}
		writeStaticCompletionOptions(&generated, shell == "zsh")
		script = generated.String() + script
		if flavor.NativeCompatible {
			script = strings.ReplaceAll(script, "_tmt_go_complete", "_tmt")
		}
	}
	_, err := io.WriteString(w, script)
	return err
}

// Bake options for bare public command paths into the script. The runtime
// query still handles words after operands, prior options and delegated input.
func writeStaticCompletionOptions(w *strings.Builder, zshOrder bool) {
	w.WriteString(`_tmt_go_options() {
    local prefix=$1 option
    shift
    [[ $prefix == -* ]] || return 1
    local -a options
    case "$#:$*" in
`)
	var writeCommand func(*commandSpec, string, int)
	writeCommand = func(command *commandSpec, path string, depth int) {
		fmt.Fprintf(w, "        '%d:%s') options=(%s) ;;\n", depth, path,
			strings.Join(staticOptionCandidates(command, zshOrder), " "))
		for i := range command.children {
			child := &command.children[i]
			if !child.hidden {
				writeCommand(child, strings.TrimSpace(path+" "+child.name), depth+1)
			}
		}
	}
	writeCommand(&grammar, "", 0)
	w.WriteString(`        *) return 1 ;;
    esac
    for option in "${options[@]}"; do
        if [[ $option == "$prefix"* ]]; then
            printf '%s\n' "$option"
        fi
    done
    return 0
}
`)
}

func writeCompletion(ctx context.Context, w io.Writer, inv invocation) error {
	words := inv.operands
	literal := inv.has("literal")
	if len(words) == 1 || len(words) == 2 && words[0] == "help" {
		prefix := words[len(words)-1]
		if !utf8.ValidString(prefix) {
			prefix = ""
		}
		names, err := extcmd.Discover(os.Getenv("PATH"))
		if err != nil {
			return err
		}
		var candidates []string
		for name := range names {
			if extensionCompletionName(name) && strings.HasPrefix(name, prefix) {
				candidates = append(candidates, name)
			}
		}
		slices.Sort(candidates)
		if literal {
			return writeCoreCompletion(w, []string{prefix}, candidates, inv.has("zsh-order"))
		}
		return writeCompletionLines(w, "root", candidates)
	}
	if len(words) >= 2 && extensionCompletionName(words[0]) {
		var candidates []string
		path, err := extcmd.Resolve(words[0], os.Getenv("PATH"))
		if err == nil && path != "" {
			if root, failure := adapterRoot(); failure == nil {
				candidates = extcmd.Complete(ctx, process.Runner{}, path, words[1:], root)
			}
		}
		mode := ""
		if !literal {
			mode = "files"
			if len(candidates) > 0 {
				mode = "candidates"
			}
		}
		return writeCompletionLines(w, mode, candidates)
	}
	selection, ok := identityCompletion(words)
	switch {
	case ok:
		return writeIdentityCompletion(ctx, w, selection, literal)
	case selection.commandOffset > 0:
		if literal {
			return nil
		}
		return writeCommandCompletion(ctx, w, selection)
	case literal:
		return writeCoreCompletion(w, words, nil, inv.has("zsh-order"))
	default:
		return writeCompletionLines(w, "static", nil)
	}
}

type identityCompletionSelection struct {
	prefix, inlineOption string
	remembered, launch   bool
	firstCommand         string
	commandOffset        int
}

func identityCompletion(words []string) (identityCompletionSelection, bool) {
	var selection identityCompletionSelection
	if len(words) < 2 {
		return selection, false
	}
	current := words[len(words)-1]
	if !utf8.ValidString(current) {
		return selection, false
	}
	marker := "tmt-completion-position"
	for slices.ContainsFunc(words, func(word string) bool { return strings.Contains(word, marker) }) {
		marker += "x"
	}
	selection.prefix = current
	replacement := marker
	if prefix, inline := strings.CutPrefix(current, "--identity="); inline {
		selection.prefix = prefix
		selection.inlineOption = "--identity="
		replacement = selection.inlineOption + marker
	}
	args := slices.Clone(words)
	args[len(args)-1] = replacement
	scan, command := scanArguments(args)
	if scan.problem != "" || scan.helpFound || command.hidden {
		return selection, false
	}
	if scan.options["identity"] == marker {
		return selection, true
	}
	if command.name == "run" && len(scan.operands) > 1 && !scan.has("resume") &&
		scan.operands[len(scan.operands)-1] == replacement {
		selection.firstCommand = scan.operands[0]
		selection.commandOffset = len(words) - len(scan.operands)
		return selection, false
	}
	if strings.HasPrefix(current, "-") || len(scan.operands) == 0 || scan.operands[len(scan.operands)-1] != marker {
		return selection, false
	}
	switch strings.Join(scan.path, " ") {
	case "run", "resume":
		selection.remembered = command.name == "resume" || scan.has("resume")
		selection.launch = !selection.remembered
		return selection, len(scan.operands) == 1
	case "add":
		return selection, len(scan.operands) == 2
	case "name", "marked", "rm", "stop", "restart", "talk", "check", "focus", "attach", "ls", "answer",
		"identity show", "terminal ls", "preamble show", "preamble set", "preamble rm":
		return selection, len(scan.operands) == 1
	default:
		return selection, false
	}
}

func writeCommandCompletion(ctx context.Context, w io.Writer, selection identityCompletionSelection) error {
	offset := selection.commandOffset
	first := selection.firstCommand
	nativeExecutables := drivers.NativeExecutables()
	if !slices.Contains(nativeExecutables[:], first) {
		offset++
	} else {
		root, failure := adapterRoot()
		if failure != nil {
			return writeCompletionLines(w, "static", nil)
		}
		identities, err := storage.ReadIdentityCandidates(ctx, root, first, false)
		if err != nil {
			return writeCompletionLines(w, "static", nil)
		}
		canonical := core.NormalizeName(first)
		if !core.DriverName(first).HasNativeResumeRuntime() || slices.ContainsFunc(identities, func(identity *core.Identity) bool {
			return identity.CanonicalName == canonical
		}) {
			offset++
		}
	}
	return writeCompletionLines(w, "command", []string{strconv.Itoa(offset)})
}

func writeIdentityCompletion(ctx context.Context, w io.Writer, selection identityCompletionSelection, literal bool) error {
	var names []string
	if root, failure := adapterRoot(); failure == nil {
		identities, err := storage.ReadIdentityCandidates(ctx, root, selection.prefix, selection.remembered)
		if err == nil {
			for _, identity := range identities {
				names = append(names, string(identity.Name))
			}
		}
	}
	if selection.launch {
		for _, name := range drivers.NativeExecutables() {
			if core.DriverName(name).HasNativeResumeRuntime() && strings.HasPrefix(name, selection.prefix) && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	if !literal {
		return writeCompletionLines(w, "identities", names)
	}
	for i := range names {
		names[i] = selection.inlineOption + names[i]
	}
	return writeCompletionLines(w, "", names)
}

func extensionCompletionName(name string) bool {
	return name != "api" && grammar.child(name) == nil && extcmd.ValidName(name)
}

// The hidden literal mode keeps protocol headers out of shell candidates.
func writeCompletionLines(w io.Writer, mode string, candidates []string) error {
	if mode != "" {
		if _, err := fmt.Fprintln(w, mode); err != nil {
			return err
		}
	}
	for _, candidate := range candidates {
		if _, err := fmt.Fprintln(w, candidate); err != nil {
			return err
		}
	}
	return nil
}

func writeCoreCompletion(w io.Writer, words, extensionNames []string, zshOrder bool) error {
	current := ""
	command := &grammar
	var scan argumentScan
	if len(words) > 0 {
		current = words[len(words)-1]
		scan, command = scanArguments(words[:len(words)-1])
	}
	if scan.problem != "" || command.hidden || len(scan.operands) > 0 && command.trailing {
		return nil
	}
	var candidates []string
	if !strings.HasPrefix(current, "-") && len(scan.operands) == 0 {
		for _, child := range command.children {
			if !child.hidden {
				candidates = append(candidates, child.name)
				if child.visibleAlias != "" {
					candidates = append(candidates, child.visibleAlias)
				}
			}
		}
	}
	if strings.HasPrefix(current, "-") {
		candidates = staticOptionCandidates(command, zshOrder)
	}
	candidates = append(candidates, extensionNames...)
	seen := make(map[string]bool)
	for _, candidate := range candidates {
		if strings.HasPrefix(candidate, current) && !seen[candidate] {
			seen[candidate] = true
			if _, err := fmt.Fprintln(w, candidate); err != nil {
				return err
			}
		}
	}
	return nil
}

func staticOptionCandidates(command *commandSpec, zshOrder bool) []string {
	names := slices.Clone(command.options)
	if command == &grammar {
		names = append(names, "version")
	}
	if !command.humanOnly {
		names = append(names, "json")
	}
	names = append(names, "help")

	var flags, valued []string
	for _, name := range names {
		opt := findOption([]*commandSpec{command}, name, 0)
		if opt == nil || opt.hidden || opt.shortOnly {
			continue
		}
		options := []string{"--" + opt.name}
		if opt.short != 0 {
			options = append(options, "-"+string(opt.short))
		}
		// Zsh's native _arguments adds switches before options that take values.
		if zshOrder && opt.value {
			valued = append(valued, options...)
		} else {
			flags = append(flags, options...)
		}
	}
	return append(flags, valued...)
}
