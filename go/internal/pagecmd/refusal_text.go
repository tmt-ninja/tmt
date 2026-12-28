package pagecmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// noPages answers a command that needs a page in a space that has none yet.
const noPages = "There are no pages here yet. Create one with tmt page create --title TITLE."

// lostKey answers a space that has pages and lost the key that opens them.
const lostKey = "The key of this space is gone (colab/owner.key in the TMT data folder), so its pages cannot be opened. Nothing was changed. Put the file back from a backup, and create no page before that."

// moved answers a write that met a newer page or space than it had read.
const moved = "The page or the space changed after it was read, so the command was not done. Read it again, then run the command again."

// unconfirmed says what an unanswered request to end something leaves open.
var unconfirmed = map[string]string{
	"share.end":  "It did not confirm that the address has ended, so it may still open. ",
	"share.stop": "It did not confirm that the sharing has ended, so addresses may still open. The page stays read-only here. ",
}

// unreachable follows the sentence that a share service does not answer.
const unreachable = notFinished + "Start the service, look at tmt page share ls PAGE, then run the command again. " + keepLocal

// unreachableHosted says the same of a service at Cloudflare, which nobody starts.
const unreachableHosted = notFinished + "A service that has used up its day at Cloudflare answers again after midnight UTC. One that no longer lets this computer in needs a new service token: tmt page share hosted access WORKSPACE. Look at tmt page share ls PAGE, then run the command again. " + keepLocal

const notFinished = "This was not finished. The page and its text stay where they are. "

const keepLocal = "If the service is gone for good, tmt page share stop PAGE --keep-local opens the page here without the shared text."

// refusals says, for each code that is returned without a text of its own, what
// did not happen, why, and the next step. PAGE becomes the page the command named.
var refusals = map[string]string{
	"COLAB_AGENT_PAGE_KEPT":              "The sync leaves this agent page as it is, because somebody used it or decided about it. Archive it with tmt page archive PAGE, or bring it back with tmt page unarchive PAGE.",
	"COLAB_AGENT_TAKEN":                  "Another page is already the Work page of this agent. Find it with tmt page ls --work --json, and take the agent off it with tmt page set ID --clear-agent.",
	"COLAB_ATTACHMENT_NOT_FOUND":         "The page has no such file now. tmt page show PAGE --json lists its attachments.",
	"COLAB_ATTACHMENT_SLOTS_FULL":        "Too many file uploads are unfinished, so this file was not added. See them with tmt page attachment pending, and give one up with tmt page attachment cancel SLOT.",
	"COLAB_BLOCK_NOT_FOUND":              "The page has no such block, or it is deleted. tmt page block ls PAGE --json lists the blocks.",
	"COLAB_CAPACITY":                     "This would go over a size or number limit, so it was not done. tmt page show PAGE --json shows how full the page is.",
	"COLAB_CONFIRMATION_REQUIRED":        "This needs your confirmation, so it was not done. Run the same command again with --yes.",
	"COLAB_CONFLICT":                     moved,
	"COLAB_DENIED":                       "Colab on this machine did not allow this, so nothing was changed. This happens while Colab stops, or when the page takes no changes now. Run the command again in a moment. If it is refused again, tell the person who runs this machine.",
	"COLAB_DESIGN_RELEASE_INVALID":       "This release of the design system is damaged and was not used. tmt page design ls lists the releases; choose another one.",
	"COLAB_DESIGN_RELEASE_NOT_FOUND":     "The design system has no such release. tmt page design ls lists the released versions.",
	"COLAB_DESIGN_SYSTEM_NOT_FOUND":      "There is no design system with this name. tmt page design ls lists them.",
	"COLAB_IDENTITIES_UNAVAILABLE":       "The list of agents could not be read, so nothing was changed. Check that tmt ls works, then run the command again.",
	"COLAB_IDENTITY_REQUIRED":            "TMT cannot tell which agent runs this command, so nobody could be named on the page and nothing was changed. Run it in the agent's own pane. For blocks, you can also add --as NAME.",
	"COLAB_IDENTITY_UNKNOWN":             "TMT has no agent with this name or ID, so nothing was changed. tmt ls lists the agents.",
	"COLAB_IDENTITY_UNVERIFIED":          "The agent could not be checked, so nothing was changed. Check that tmt ls works, then run the command again.",
	"COLAB_NO_HISTORY":                   "The page has no earlier content to remove. Nothing was changed.",
	"COLAB_LOCK_HELD":                    "Another agent holds this lock, so it was not given up. Wait until that agent is done. If it is gone, add --stale; TMT counts an agent as present while its pane is open.",
	"COLAB_NOT_STRUCTURED":               "This page has no blocks: it is an HTML page or a dashboard. Read an HTML page with tmt page read PAGE, and change it with tmt page patch PAGE.",
	"COLAB_OUTCOME_UNKNOWN":              "Colab could not confirm the result: the change may or may not have been made. Check with tmt page show PAGE --json before you run the command again.",
	"COLAB_PAGE_AMBIGUOUS":               "More than one page fits this name. Use the full page ID from tmt page ls --json.",
	"COLAB_PAGE_ARCHIVED":                "This page is archived, so it cannot be changed. Bring it back first with tmt page unarchive PAGE.",
	"COLAB_PAGE_DELETED":                 "This page is deleted and cannot be brought back. tmt page ls lists the pages there are.",
	"COLAB_PAGE_INACTIVE":                "This page is archived or deleted, so it cannot be changed. An archived page comes back with tmt page unarchive PAGE.",
	"COLAB_PAGE_NOT_FOUND":               "This space has no such page. Use a work number such as W-12, or at least the first 8 characters of the page ID. tmt page ls lists the pages, and tmt page ls --archived the archived ones.",
	"COLAB_PAGE_READ_ONLY":               "The page needs a new key before it can change, and Colab could not make one, so nothing was changed. Run the command again in a moment. If it is refused again, tell the person who runs this machine.",
	"COLAB_PROJECT_NOT_FOUND":            "There is no project with this name. tmt page project ls lists them, and tmt page project create NAME makes one.",
	"COLAB_PROJECT_PREFIX_ISSUED":        "Pages already have numbers with the present prefix, so it cannot change. Nothing was changed. Create another project to use another prefix.",
	"COLAB_QUESTION_AGENT_MISMATCH":      "A question in the page source names another agent than the page has registered, so nothing was written. See the registered agents with tmt page question ls PAGE.",
	"COLAB_QUESTION_AGENT_UNKNOWN":       "TMT has no agent with this name or ID, so nothing was changed. tmt ls lists the agents.",
	"COLAB_QUESTION_UNREGISTERED":        "The page source has a question that is not registered, so nothing was written. Create the page without the question, register it with tmt page question add, then add it to the page.",
	"COLAB_READ_RANGE":                   "The page does not have these lines. Read it whole with tmt page read PAGE.",
	"COLAB_READ_TOO_LARGE":               "This part of the page is too long to print. Ask for fewer lines with --lines FIRST:LAST, or write the page to a file with --out FILE.",
	"COLAB_TOPIC_ARCHIVED":               "This page holds an archived topic, so it was not changed. Bring the topic back with tmt page topic unarchive PAGE TOPIC, and change it on its page.",
	"COLAB_TOPIC_BUSY":                   "Somebody is writing in this topic, so it stayed as it is. Run the command again in a moment.",
	"COLAB_TOPIC_DELETED":                "The page that held what this topic had was deleted, so nothing can be brought back from it. To archive a topic that is open, copy it and archive the copy.",
	"COLAB_TOPIC_FILES":                  "The topic's files, or the record of its comments, could not be moved, so nothing was changed. This needs tmt remote: start it with tmt remote up, then run the command again.",
	"COLAB_TOPICS_DIFFER":                "The page would not have been the same afterwards, so its topics were not changed. Please report this with the output of tmt page topic convert PAGE --check --json.",
	"COLAB_TOPICS_UNSURE":                "The topics were changed, but something else on the page is not as it was. Look at the page before you go on. If this was topic convert, the folder that you gave with --backup has the page as it was.",
	"COLAB_TOPIC_LOCKED":                 "An agent is at work here, so nothing was changed. tmt page show PAGE --json shows who, in locks. Run the command again when that is done.",
	"COLAB_TOPIC_UNFINISHED":             "Not all files are moved yet, so the topic is as it was. Run the command again: it goes on from there.",
	"COLAB_TOPIC_UNKNOWN":                "The page has no such topic. tmt page block ls PAGE --topics lists them.",
	"COLAB_SHARED":                       "This page is shared, so it was not changed here: its text is on the share service now. Change it there. tmt page share stop PAGE ends the sharing and brings the text back into this page.",
	"COLAB_SHARE_ADDRESS_UNKNOWN":        "The page has no such address, or its secret is not known here any more, so nothing was changed. tmt page share ls PAGE lists the open addresses; tmt page share address PAGE makes a new one.",
	"COLAB_SHARE_BLOCKS_ONLY":            "Only a page of blocks that is not archived can be shared. Nothing was shared.",
	"COLAB_SHARE_BOARD":                  "This page is a whiteboard, and a whiteboard cannot be shared yet. Nothing was shared.",
	"COLAB_SHARE_EXISTS":                 "The page is shared already, so nothing was changed. tmt page share ls PAGE shows where, and tmt page share address PAGE makes another address.",
	"COLAB_SHARE_FILE_MISSING":           "A file that the page shows is not here, so nothing was shared. Add the file again or delete its block, then share the page.",
	"COLAB_SHARE_HOSTED_FAILED":          "Cloudflare's tool ended with an error, so this was not finished. Run the command again when its reason is gone.",
	"COLAB_SHARE_HOSTED_UNCONFIRMED":     "Nothing confirmed that this was done. Run the command again.",
	"COLAB_SHARE_LOST":                   "The service at this address does not have the page, or is another service, so its text cannot come back from there. Nothing was changed. If the right one is gone for good, tmt page share stop PAGE --keep-local opens the page here without the shared text.",
	"COLAB_SHARE_STILL_THERE":            "The service has the page and its text, so nothing was given up. Run tmt page share stop PAGE, which brings the text back.",
	"COLAB_SHARE_CLOSED":                 "The share service is shut down, so nothing new was shared there and the page here is as it was. Its shared pages can still be brought home with tmt page share stop PAGE.",
	"COLAB_SHARE_DAILY":                  "The share service has reached its limit for today, so this was not done. The limit ends at midnight UTC; run the command again then. A shared page can still be brought home with tmt page share stop PAGE.",
	"COLAB_SHARE_DISK":                   "The disk of the share service is full or read-only, so this was not finished. Free some space there, look at tmt page share ls PAGE, then run the command again.",
	"COLAB_SHARE_NO_ROOM":                "The files of the shared page do not fit into Colab's file store here, so it was not taken home yet. Its text and files are still on the service. Delete files or pages here that you no longer need, then run the command again.",
	"COLAB_SHARE_UNFINISHED":             "Not everything is home yet, and nothing is lost. Run the command again: it goes on from there.",
	"COLAB_SHARE_NONE":                   "The page is not shared, so nothing was changed. tmt page share start PAGE shares it.",
	"COLAB_SHARE_TOO_LARGE":              "The page is too large to be shared, so nothing was shared. Move a part of it to another page, then share it.",
	"COLAB_SHARE_SERVICE_OLD":            "The page has topics, and the program that runs the share service is too old to read them, so nothing was shared. Update that program, then share the page again.",
	"COLAB_SHARE_REFUSED":                "The share service did not take this. tmt page share ls PAGE shows how the page stands now.",
	"COLAB_SHARE_UNREACHABLE":            "The share service does not answer. " + unreachable,
	"COLAB_SHARE_NO_PERSON":              "Nothing was shared, and nothing was sent: this hosted workspace was made before pages there opened by signing in, and does not know who may. Run tmt page share hosted access WORKSPACE, which asks for that person.",
	"COLAB_SHARE_REPLACED":               "Nothing was changed: the hosted service does not take this computer. Either another computer took its place, or a change of the service was cut off here. Run its tmt page share hosted deploy command again: it finishes such a change, or asks whether this computer takes the service back. If the page stays with the other one, tmt page share stop PAGE --keep-local opens it here without the shared text.",
	"COLAB_SHARE_SIGN_IN_ONLY":           "No address was made: a page in a hosted workspace has no links. You open it by signing in, and nobody else can. To give somebody a link, take it home with tmt page share stop PAGE and share it in a workspace on this computer.",
	"COLAB_SHARE_WORKSPACE_UNFINISHED":   "The hosted share service was not finished, so nothing was changed. Run its tmt page share hosted deploy command again: it goes on from there.",
	"COLAB_SHARE_WORKSPACE_UNKNOWN":      "There is no such share workspace, so nothing was shared. tmt page share workspace ls lists them.",
	"COLAB_SPACE_FULL":                   "The space holds as many pages as it can, archived ones included, so nothing was created. Delete a page you no longer need with tmt page delete PAGE --yes.",
	"COLAB_STALE_BASE":                   moved,
	"COLAB_STATE_MISSING":                "The page has no such conversation or file now. tmt page threads PAGE lists the conversations, and tmt page show PAGE --json the files.",
	"COLAB_STREAM_GAP":                   moved,
	"COLAB_STRUCTURED_PAGE":              "This is a page of blocks; only an HTML page has a layout to choose. Nothing was changed.",
	"COLAB_TEAM_TAKEN":                   "Another page is already the Work page of this team. Find it with tmt page ls --work --json, and take the team off it with tmt page set ID --clear-team.",
	"COLAB_TEMPLATE_AMBIGUOUS":           "More than one template has this name. Use the page ID from tmt page template ls --json.",
	"COLAB_TEMPLATE_BUILT_IN":            "This template comes with Colab and cannot be removed. To start pages from another one, run tmt page template default NAME.",
	"COLAB_TEMPLATE_CHANGED":             "The template changed while the page was being made, so no page was created. Run the command again.",
	"COLAB_TEMPLATE_DESCRIPTION_INVALID": "The template was not saved: its description must be one line of text, and shorter. Change --description.",
	"COLAB_TEMPLATE_NAME_INVALID":        "The template was not saved: use 1 to 40 lowercase letters, digits and hyphens for --name.",
	"COLAB_TEMPLATE_NAME_RESERVED":       "The template was not saved: a template that comes with Colab has this name. Choose another --name.",
	"COLAB_TEMPLATE_NAME_TAKEN":          "The template was not saved: another page is the template with this name. Choose another --name, or run tmt page template remove NAME first.",
	"COLAB_TEMPLATE_NEEDS_LAYOUT":        "The template was not saved: its page has no layout yet. Set one with tmt page layout PAGE column.",
	"COLAB_TEMPLATE_UNKNOWN":             "There is no template with this name. tmt page template ls lists them.",
	"COLAB_TEMPLATE_UNREADABLE":          "The template page could not be read, so nothing was done. Open the page and check its content, or choose another template from tmt page template ls.",
	"COLAB_TEMPLATE_UNSUPPORTED":         "Only an HTML page can be a template, so nothing was saved. Make one with tmt page create --html --reason TEXT --title TITLE.",
	"COLAB_THREAD_INACTIVE":              "This conversation was changed or removed, so nothing was changed. tmt page threads PAGE lists the conversations.",
	"COLAB_THREAD_NOT_FOUND":             "The page has no such conversation. tmt page threads PAGE lists them with their IDs.",
	"COLAB_UNAVAILABLE":                  "Colab is not running, or it did not answer, so this was not done. Start it with tmt page serve, then run the command again.",
	"COLAB_WORK_ITEM_NOT_FOUND":          "The project has no such page in its order. tmt page work order show PROJECT lists them.",
}

// refusalText is what a person or an agent reads for a refused command. A text
// that says it already is kept, without the code that is printed before it.
func (c *command) refusalText(args []string, code string, err error, text string) string {
	for strings.HasPrefix(text, code+": ") {
		text = strings.TrimPrefix(text, code+": ")
	}
	for _, vague := range []error{spacestore.ErrInvalid, spacestore.ErrCapacity} {
		text = strings.TrimPrefix(text, vague.Error()+": ")
	}
	args = withoutJSON(args)
	if c.newSpace(err) {
		return noPages
	}
	if missingKey(err) {
		return lostKey
	}
	if said, ok := refusals[text]; ok {
		return strings.ReplaceAll(said, "PAGE", pageOperand(args))
	}
	switch text {
	case errInputInvalid.Error(), spacestore.ErrInvalid.Error(), pagemodel.ErrInvalid.Error(), pageschema.ErrInvalid.Error(), errUsage.Error():
		return "The command was not done: an argument is missing or wrong, or it does not fit this page. " + usageText(args)
	case spacestore.ErrConflict.Error(), serve.ErrStaleBase.Error(), spacestore.ErrStaleEpoch.Error():
		return moved
	case spacestore.ErrCapacity.Error():
		return strings.ReplaceAll(refusals["COLAB_CAPACITY"], "PAGE", pageOperand(args))
	case spacestore.ErrDenied.Error():
		return strings.ReplaceAll(refusals["COLAB_DENIED"], "PAGE", pageOperand(args))
	case serve.ErrUnavailable.Error():
		return refusals["COLAB_UNAVAILABLE"]
	}
	var said *worded
	if errors.As(err, &said) {
		return strings.ReplaceAll(text, " PAGE", " "+pageOperand(args))
	}
	var block *pageschema.BlockRefused
	if errors.As(err, &block) && code == "COLAB_BLOCK_NOT_FOUND" {
		return text + " tmt page block ls " + pageOperand(args) + " --json lists the blocks with their IDs."
	}
	if errors.As(err, &block) && code == "COLAB_INPUT_INVALID" && len(args) > 1 && args[1] != "batch" {
		return text + " " + usageText(args)
	}
	return text
}

// linkText is why a page cannot go under another one, and the command that helps.
func linkText(args []string, link *serve.LinkRefused) string {
	text := link.Error() + " Nothing was changed."
	switch link.Reason {
	case "second-parent":
		return fmt.Sprintf("The page is already a sub-page of %s, so nothing was changed. A page is under one page at a time. Take it out there first: tmt page subpage detach %[1]s %s", link.Parent, link.Child)
	case "cycle", "invalid-hierarchy":
		return text + " tmt page show " + pageOperand(args) + " --json shows where the page is."
	case "unavailable":
		return text + " tmt page ls lists the pages."
	}
	return text
}

// ownCode is the code a text starts with, for an error that only carries it there.
func ownCode(text string) string {
	code, _, found := strings.Cut(text, ": ")
	if found && codedRefusal.MatchString(code) {
		return code
	}
	return ""
}

// errUsage refuses arguments that no form of the command takes.
var errUsage = errors.New("invalid Colab command")

// says gives a refusal its own text, and keeps what it is for callers.
func says(cause error, format string, values ...any) error {
	return &worded{cause, fmt.Sprintf(format, values...)}
}

type worded struct {
	cause error
	text  string
}

func (e *worded) Error() string { return e.text }
func (e *worded) Unwrap() error { return e.cause }

// missingKey reports a space without its owner key.
func missingKey(err error) bool {
	var missing *fs.PathError
	return errors.As(err, &missing) && errors.Is(missing, fs.ErrNotExist) && missing.Path == "owner.key"
}

// newSpace reports that a read failed because nothing was stored here yet:
// there is no key and no database, so none of them is lost.
func (c *command) newSpace(err error) bool {
	if !missingKey(err) && err != fs.ErrNotExist {
		return false
	}
	for _, name := range []string{"owner.key", "space.db"} {
		if _, err := os.Lstat(filepath.Join(c.root, "colab", name)); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	return true
}
