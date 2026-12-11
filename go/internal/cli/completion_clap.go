package cli

import (
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native completion.rs puts clap_complete's static script for the public
// grammar ahead of its dynamic wrapper, renamed _tmt -> _tmt_static, and the
// wrapper answers a root word with that static function plus the extension
// names (completion.bash/zsh `root)`). Go keeps its own option table for
// later words, so only the root part is generated here, in clap_complete
// 4.6.9's shape (aot/shells/bash.rs, zsh.rs).

// clapStaticFunction is the generated root function the wrappers call.
var clapStaticFunction = clapStaticName()

// clapStaticName is clap's function stem for the binary ('-' -> "__"),
// renamed as native renames it.
func clapStaticName() string {
	return "_" + strings.ReplaceAll(flavor.Binary, "-", "__") + "_static"
}

// clapRootOptions is clap's argument order at the root: every short, then
// every long, of the public root arguments.
func clapRootOptions() (shorts, longs []*optionSpec) {
	for _, name := range clapRootOptionNames() {
		opt := findOption([]*commandSpec{&grammar}, name, 0)
		if opt == nil || opt.hidden || opt.shortOnly {
			continue
		}
		if opt.short != 0 {
			shorts = append(shorts, opt)
		}
		longs = append(longs, opt)
	}
	return shorts, longs
}

func clapRootOptionNames() []string {
	names := append([]string{}, grammar.options...)
	return append(names, "version", "json", "help")
}

// clapRootCommands lists each public child, then its visible alias.
func clapRootCommands() [][2]string {
	var commands [][2]string
	for i := range grammar.children {
		child := &grammar.children[i]
		if child.hidden {
			continue
		}
		commands = append(commands, [2]string{child.name, child.summary})
		if child.visibleAlias != "" {
			commands = append(commands, [2]string{child.visibleAlias, child.summary})
		}
	}
	return commands
}

func writeClapBashRoot(w *strings.Builder) {
	name := clapStaticName()
	cmd := strings.ReplaceAll(flavor.Binary, "-", "__")
	shorts, longs := clapRootOptions()
	var opts []string
	for _, opt := range shorts {
		opts = append(opts, "-"+string(opt.short))
	}
	for _, opt := range longs {
		opts = append(opts, "--"+opt.name)
	}
	for _, command := range clapRootCommands() {
		opts = append(opts, command[0])
	}
	var details strings.Builder
	for _, set := range []struct {
		options []*optionSpec
		short   bool
	}{{longs, false}, {shorts, true}} {
		for _, opt := range set.options {
			if !opt.value {
				continue
			}
			flag := "--" + opt.name
			if set.short {
				flag = "-" + string(opt.short)
			}
			fmt.Fprintf(&details, "\n                %s)\n                    COMPREPLY=($(compgen -f \"${cur}\"))\n                    return 0\n                    ;;", flag)
		}
	}
	fmt.Fprintf(w, `%[1]s() {
    local i cur prev opts cmd
    COMPREPLY=()
    if [[ "${BASH_VERSINFO[0]}" -ge 4 ]]; then
        cur="$2"
    else
        cur="${COMP_WORDS[COMP_CWORD]}"
    fi
    prev="$3"
    cmd=""
    opts=""

    for i in "${COMP_WORDS[@]:0:COMP_CWORD}"
    do
        case "${cmd},${i}" in
            ",$1")
                cmd="%[2]s"
                ;;
            *)
                ;;
        esac
    done

    case "${cmd}" in
        %[2]s)
            opts="%[3]s"
            if [[ ${cur} == -* || ${COMP_CWORD} -eq 1 ]] ; then
                COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
                return 0
            fi
            case "${prev}" in%[4]s
                *)
                    COMPREPLY=()
                    ;;
            esac
            COMPREPLY=( $(compgen -W "${opts}" -- "${cur}") )
            return 0
            ;;
    esac
}

`, name, cmd, strings.Join(opts, " "), details.String())
}

func writeClapZshRoot(w *strings.Builder) {
	name := clapStaticName()
	_, longs := clapRootOptions()
	// zsh.rs: options that take values (write_opts_of), then switches
	// (write_flags_of), each with its short spelling before its long one.
	var args strings.Builder
	for _, valued := range []bool{true, false} {
		for _, opt := range longs {
			if opt.value != valued {
				continue
			}
			if opt.short != 0 {
				args.WriteString(clapZshOption(opt, true))
			}
			args.WriteString(clapZshOption(opt, false))
		}
	}
	var commands strings.Builder
	for _, command := range clapRootCommands() {
		fmt.Fprintf(&commands, "\n'%s:%s' \\", command[0], clapZshEscape(command[1]))
	}
	fmt.Fprintf(w, `autoload -U is-at-least

%[1]s() {
    typeset -A opt_args
    typeset -a _arguments_options
    local ret=1

    if is-at-least 5.2; then
        _arguments_options=(-s -S -C)
    else
        _arguments_options=(-s -C)
    fi

    local context curcontext="$curcontext" state line
    _arguments "${_arguments_options[@]}" : \
%[2]s":: :%[1]s_commands" \
&& ret=0
}

(( $+functions[%[1]s_commands] )) ||
%[1]s_commands() {
    local commands; commands=(%[3]s
    )
    _describe -t commands '%[4]s commands' commands "$@"
}

`, name, args.String(), commands.String(), flavor.Binary)
}

// clapZshOption is zsh.rs write_opts_of for one spelling: a switch is
// '<flag>[help]', a valued option '<flag>=[help]:<name>:_default'.
func clapZshOption(opt *optionSpec, short bool) string {
	flag := "--" + opt.name
	if short {
		flag = "-" + string(opt.short)
	}
	help := clapZshEscape(opt.help)
	if opt.value {
		if short {
			return fmt.Sprintf("'%s+[%s]:%s:_default' \\\n", flag, help, opt.name)
		}
		return fmt.Sprintf("'%s=[%s]:%s:_default' \\\n", flag, help, opt.name)
	}
	return fmt.Sprintf("'%s[%s]' \\\n", flag, help)
}

// clapZshEscape is zsh.rs escape_help.
func clapZshEscape(text string) string {
	return strings.NewReplacer(`\`, `\\`, `'`, `'\''`, "[", `\[`, "]", `\]`, ":", `\:`, "$", `\$`, "`", "\\`", "\n", " ").Replace(text)
}
