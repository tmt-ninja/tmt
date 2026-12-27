package colabcmd

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// usages has one line for each command form. Lowercase words that start a line
// name the command; the first PAGE is the page the command works on.
var usages = strings.Split(strings.TrimSpace(`
skill [NAME]
serve [--foreground | --background] [--app-dir DIR] [--json]
stop [--json]
settings [open on|off | agent-pages on|off | page-expiry DAYS|off|default | page-store on|off|dry-run|remove-backup] [--json]
agents sync
spaces
open [PAGE] [--block BLOCK] [--open | --no-open]
ls [--project NAME] [--state todo|in-progress|done] [--expiring] [--archived] [--work --json]
ls --deleted --json [--after <revision>]
show PAGE [--json]
create --title TITLE [--project NAME] [--open] [--json]
create --html --reason TEXT --title TITLE [--layout column|full|canvas] [--file FILE | --template NAME] [--creator NAME] [--project NAME] [--strict] [--open] [--json]
read PAGE [--legacy] [--lines FIRST:LAST | --grep TEXT [--context LINES]] [--out FILE] [--json]
patch PAGE --find TEXT --replace TEXT [--expected-revision TOKEN] [--strict] [--json]
patch PAGE --find-file FILE --replace-file FILE [--expected-revision TOKEN] [--strict] [--json]
patch PAGE --lines FIRST:LAST --range-sha256 HASH --file FILE [--expected-revision TOKEN] [--strict] [--json]
patch PAGE --diff FILE [--expected-revision TOKEN] [--strict] [--json]
write PAGE --file FILE [--expected-revision TOKEN] [--strict] [--json]
check FILE [--page PAGE] [--json]
lock PAGE (--find TEXT | --whole) [--json]
unlock PAGE [LOCK] [--stale] [--json]
layout PAGE column|full
layout PAGE canvas --reason TEXT
title PAGE TITLE
icon PAGE EMOJI|--clear
state PAGE todo|in-progress|done
creator PAGE NAME
set PAGE [--priority VALUE] [--next TEXT] [--blocked TEXT] [--team NAME] [--owner NAME] [--agent NAME] [--clear-FIELD]
convert PAGE --yes [--revert]
compact PAGE
reclaim PAGE [--dry-run]
reclaim PAGE --discard-content-history --yes
links [--dry-run] [--json]
threads PAGE [--thread THREAD] [--json]
threads resolve PAGE THREAD [--json]
threads reopen PAGE THREAD [--json]
board show PAGE [--thread THREAD] [--as NAME] [--json]
board draw PAGE [--thread THREAD] --file FILE [--as NAME] [--json]
work order show PROJECT [--json]
work order move PROJECT ITEM (--before ITEM | --last | --unrank) --revision REVISION [--json]
project ls [--json]
project create NAME
project rename NAME NEW-NAME
project delete NAME
project set NAME (--repo OWNER/REPO | --prefix PREFIX | --release-tag-prefix PREFIX | --clear-repo | --clear-release-tag-prefix)
project add PAGE NAME...
project remove PAGE NAME...
project pin NAME [--position NUMBER]
project unpin NAME
subpage ls PAGE [--json]
subpage create PAGE --title TITLE [--html] [--json]
subpage attach PAGE CHILD [--before SUBPAGE] [--json]
subpage move PAGE CHILD [--before SUBPAGE] [--json]
subpage detach PAGE CHILD [--json]
summary set PAGE --line1 TEXT --line2 TEXT [--json]
summary clear PAGE [--json]
dashboard create --title TITLE
dashboard read PAGE --json
dashboard item-add PAGE --expected-revision REVISION --file FILE
dashboard item-remove PAGE --expected-revision REVISION --file FILE
dashboard item-move PAGE --expected-revision REVISION --file FILE
dashboard item-set PAGE --expected-revision REVISION --file FILE
dashboard summary-set PAGE --expected-revision REVISION --file FILE
dashboard summary-clear PAGE --expected-revision REVISION
dashboard reading-suggest PAGE --expected-revision REVISION --file FILE
block types
block ls PAGE [--topics] [--all] [--json]
block get PAGE BLOCK [--cell COLUMN] [--write-text FILE] [--json]
block link PAGE BLOCK [--json]
block insert PAGE --type TYPE [--text TEXT | --text-file FILE] [--props JSON] [--parent BLOCK] [--after BLOCK | --first] [--as NAME] [--json]
block text PAGE BLOCK --find TEXT --replace TEXT [--cell COLUMN] [--as NAME] [--json]
block text PAGE BLOCK --file FILE [--base-file FILE] [--cell COLUMN] [--as NAME] [--json]
block text PAGE BLOCK --mark MARK --from START --to END (--value VALUE | --clear) [--as NAME] [--json]
block props PAGE BLOCK [--set KEY=VALUE]... [--unset KEY]... [--as NAME] [--json]
block retype PAGE BLOCK --type TYPE [--level 2|3] [--as NAME] [--json]
block topic PAGE HEADING [--through BLOCK] [--as NAME] [--json]
block untopic PAGE TOPIC [--as NAME] [--json]
topic ls [--json]
topic archive PAGE TOPIC [--check] [--as NAME] [--json]
topic unarchive PAGE TOPIC [--check] [--json]
block move PAGE BLOCK [--parent BLOCK] [--after BLOCK | --first] [--as NAME] [--json]
block delete PAGE BLOCK [--as NAME] [--json]
block restore PAGE BLOCK [--as NAME] [--json]
block table PAGE BLOCK add-row|remove-row|set-cell|add-column|rename-column|move-column|remove-column [OPTIONS] [--as NAME] [--json]
block batch PAGE --file FILE [--as NAME] [--json]
block detach PAGE ATTACHMENT [--as NAME] [--json]
block lock PAGE BLOCK... [--as NAME] [--json]
block unlock PAGE [LOCK] [--stale] [--as NAME] [--json]
question ls PAGE [--json]
question add PAGE --id ID [--agent NAME] [--title TEXT] [--group NAME] [--json]
question handle PAGE QUESTION [--json]
question reopen PAGE QUESTION [--json]
question reask PAGE BLOCK --file FILE [--as NAME] [--json]
resource ls PAGE [--json]
resource update PAGE KEY [--title TITLE] [--status STATUS] [--json]
resource rename PAGE KEY TITLE [--json]
resource pin PAGE KEY [--json]
resource unpin PAGE KEY [--json]
resource remove PAGE KEY [--json]
resource restore PAGE KEY [--json]
attachment attach PAGE FILE [--json]
attachment attach PAGE --resume SLOT [--json]
attachment read PAGE ATTACHMENT [--output DIR] [--json]
attachment read PAGE --reference FILE [--output DIR] [--json]
attachment pending
attachment cancel SLOT
pin PAGE [--json]
unpin PAGE [--json]
archive PAGE [--json]
unarchive PAGE [--json]
delete PAGE --yes [--json]
retention PAGE [DAYS|forever] [--json]
share mode PAGE private|link|public [--yes] [--json]
share history PAGE current|shared [--yes] [--json]
share link ls PAGE [--json]
share link add PAGE [--role viewer|commenter|editor] --yes [--json]
share link remove PAGE LINK [--json]
share link reset PAGE LINK --yes [--json]
design ls [--json]
design show SYSTEM[@VERSION] [--json]
design library propose SYSTEM PACKAGE@VERSION [--alias ALIAS] [--json]
design library proposals SYSTEM [--json]
template ls [--json]
template show NAME [--json]
template save PAGE --name NAME [--description TEXT] [--json]
template default [NAME|--reset] [--json]
template remove NAME [--json]
export PAGE [--dir EXISTING_DIRECTORY] [--json]
storage [--json]
storage reclaim [--dry-run] [--json]
backup FOLDER
`), "\n")

var commandWord = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// commandWords are the words that name a usage line's command.
func commandWords(line string) []string {
	words := strings.Fields(line)
	for i, word := range words {
		if !commandWord.MatchString(word) {
			return words[:i]
		}
	}
	return words
}

// usageOf returns the lines that share the most command words with args, and
// how many words those are. A list verb is the same as ls, an rm as remove.
func usageOf(args []string) (lines []string, words int) {
	args = slices.Clone(args)
	for i, arg := range args {
		if arg == "list" {
			args[i] = "ls"
		} else if arg == "rm" {
			args[i] = "remove"
		}
	}
	for _, line := range usages {
		names, same := commandWords(line), 0
		for same < len(names) && same < len(args) && names[same] == args[same] {
			same++
		}
		if same == 0 || same < words {
			continue
		}
		if same > words {
			lines, words = nil, same
		}
		lines = append(lines, line)
	}
	return lines, words
}

// elsewhere names the command for a word that was tried in the wrong group,
// as in block archive PAGE.
func elsewhere(args []string) string {
	if len(args) == 0 {
		return ""
	}
	lines, words := usageOf(args)
	if words == 0 || len(commandWords(lines[0])) != words {
		return ""
	}
	return " Or use tmt page " + lines[0]
}

// helpText uses the same forms as refusals. A group shows one form per
// command. A command shows every form, including alternatives for HTML.
func helpText(args []string) (string, bool) {
	if len(args) == 0 {
		names := commandNames(usages, 0)
		return "Usage: tmt page <COMMAND>\n\nCommands: " + strings.Join(names, ", ") + "\n\nRun tmt page <COMMAND> --help for its form.\n\n" + usageText([]string{"serve"}), true
	}
	lines, words := usageOf(args)
	if words == 0 {
		return fmt.Sprintf("Unknown page command %q. %s", args[0], usageText(args)), false
	}
	name := strings.Join(commandWords(lines[0])[:words], " ")
	if len(args) > words && !hasForm(lines, words) {
		return unknownCommand(args, words), false
	}
	var forms []string
	seen := make(map[string]bool)
	group := false
	for _, line := range lines {
		command := strings.Join(commandWords(line), " ")
		if seen[command] {
			continue
		}
		seen[command] = true
		group = group || command != name
		forms = append(forms, "tmt page "+line)
	}
	if group {
		text := "Usage: " + strings.Join(forms, "\n       ") + "\n\nRun tmt page " + name + " <COMMAND> --help for all forms."
		if name == "block" {
			text += fmt.Sprintf("\n\nAn agent locks the blocks it changes: tmt page block lock PAGE BLOCK... [--as NAME]. The change releases the lock; block unlock PAGE [--as NAME] gives it up. For an insert, lock the block it goes after.\n\nTypes: %s. Run tmt page block types for props and insert examples.", strings.Join(blockTypeNames(), ", "))
		}
		return text, true
	}
	text := usageText(args)
	switch name {
	case "links":
		text += "\nUse --dry-run first to count old links to listed pages in this space. Check the reported origin. unresolvedByPage counts foreign or ambiguous address tokens left unchanged on each page. Without a running door only relative paths match. Omit --dry-run to back up the space before editing block text and link targets. Keep that backup private and any key file separate. Archived, locked and legacy HTML pages are listed and skipped. Old HTML links still work through redirects. Run again to check for zero remaining changes."
	case "read":
		text += "\nExample: tmt page read PAGE --grep '09:00' --context 2"
	case "patch":
		text += "\nExample: tmt page patch PAGE --find '09:00' --replace '10:00'"
	case "write":
		text += "\n" + writeHelp
	case "lock", "unlock":
		text += "\nAn agent patch respects active and unknown locks. A successful patch releases the agent’s lock. A failed patch keeps an explicit lock."
	}
	return text, true
}

const writeHelp = "This command refuses existing pages. Use tmt page patch instead."

func commandNames(lines []string, at int) []string {
	var names []string
	for _, line := range lines {
		if name := commandWords(line)[at]; !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

func hasForm(lines []string, words int) bool {
	return slices.ContainsFunc(lines, func(line string) bool { return len(commandWords(line)) == words })
}

func unknownCommand(args []string, words int) string {
	return fmt.Sprintf("Unknown %s command %q. %s", strings.Join(args[:words], " "), args[words], usageText(args))
}

// usageText is the next step for a command that was not understood: its own
// lines, or the names that go after the words that were.
func usageText(args []string) string {
	lines, words := usageOf(args)
	if words == 0 {
		return "Run tmt page --help to see the commands."
	}
	if !hasForm(lines, words) {
		names := commandNames(lines, words)
		return "Use tmt page " + strings.Join(commandWords(lines[0])[:words], " ") + " with one of: " + strings.Join(names, ", ") + "." + elsewhere(args[words:])
	}
	for i, line := range lines {
		lines[i] = "tmt page " + line
	}
	return "Usage: " + strings.Join(lines, "\n       ")
}

var plainOperand = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9/-]*$`)

// pageOperand is the page args name, or PAGE where they name none that can be
// put in a command as it is.
func pageOperand(args []string) string {
	lines, _ := usageOf(args)
	for _, line := range lines {
		if at := slices.Index(strings.Fields(line), "PAGE"); at > 0 && at < len(args) && at == len(commandWords(line)) && plainOperand.MatchString(args[at]) {
			return args[at]
		}
	}
	return "PAGE"
}
