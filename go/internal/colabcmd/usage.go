package colabcmd

import (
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
page ls [--project NAME] [--state todo|in-progress|done] [--expiring] [--archived] [--work --json]
page show PAGE [--json]
page create --title TITLE [--project NAME] [--open] [--json]
page create --html --reason TEXT --title TITLE [--layout column|full|canvas] [--file FILE | --template NAME] [--creator NAME] [--project NAME] [--strict] [--open] [--json]
page read PAGE [--lines FIRST:LAST | --grep TEXT [--context LINES]] [--out FILE] [--json]
page patch PAGE --find TEXT --replace TEXT [--json]
page patch PAGE --lines FIRST:LAST --range-sha256 HASH --file FILE [--json]
page patch PAGE --diff FILE [--json]
page check FILE [--page PAGE] [--json]
page lock PAGE (--find TEXT | --whole) [--json]
page unlock PAGE [LOCK] [--stale] [--json]
page layout PAGE column|full
page layout PAGE canvas --reason TEXT
page title PAGE TITLE
page icon PAGE EMOJI|--clear
page state PAGE todo|in-progress|done
page creator PAGE NAME
page set PAGE [--priority VALUE] [--next TEXT] [--blocked TEXT] [--team NAME] [--owner NAME] [--agent NAME] [--clear-FIELD]
page convert PAGE --yes [--revert]
page compact PAGE
page reclaim PAGE [--dry-run]
page reclaim PAGE --discard-content-history --yes
threads PAGE [--thread THREAD] [--json]
threads resolve PAGE THREAD [--json]
threads reopen PAGE THREAD [--json]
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
// as in page delete PAGE.
func elsewhere(args []string) string {
	if len(args) == 0 {
		return ""
	}
	lines, words := usageOf(args)
	if words == 0 || len(commandWords(lines[0])) != words {
		return ""
	}
	return " Or use tmt colab " + lines[0]
}

// usageText is the next step for a command that was not understood: its own
// lines, or the names that go after the words that were.
func usageText(args []string) string {
	lines, words := usageOf(args)
	if words == 0 {
		return "Run tmt colab --help to see the commands."
	}
	complete := slices.ContainsFunc(lines, func(line string) bool { return len(commandWords(line)) == words })
	if !complete {
		var names []string
		for _, line := range lines {
			if name := commandWords(line)[words]; !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		return "Use tmt colab " + strings.Join(commandWords(lines[0])[:words], " ") + " with one of: " + strings.Join(names, ", ") + "." + elsewhere(args[words:])
	}
	for i, line := range lines {
		lines[i] = "tmt colab " + line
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
