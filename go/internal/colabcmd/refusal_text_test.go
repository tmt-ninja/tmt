package colabcmd

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// A code that is returned as a bare error has a sentence, so no command prints
// only the code.
func TestEveryBareCodeHasASentence(t *testing.T) {
	bare := regexp.MustCompile(`errors\.New\("(COLAB_[A-Z_]+)"\)`)
	// These always come with a text of their own.
	worded := []string{"COLAB_INPUT_INVALID", "COLAB_LOCK_REQUIRED", "COLAB_REGION_LOCKED", "COLAB_PATCH_CONFLICT"}
	seen := 0
	for _, dir := range []string{".", "../adapters/colab/serve", "../adapters/colab/page", "../adapters/colab/pagecheck", "../adapters/colab/objectchannel", "../adapters/storage/colabstore"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, found := range bare.FindAllStringSubmatch(string(raw), -1) {
				seen++
				if refusals[found[1]] == "" && !slices.Contains(worded, found[1]) {
					t.Errorf("%s returns %s without a sentence", file, found[1])
				}
			}
		}
	}
	if seen < 50 {
		t.Fatalf("found only %d codes", seen)
	}
	for code, text := range refusals {
		if strings.Contains(text, "COLAB_") || !strings.HasSuffix(text, ".") {
			t.Errorf("%s: %q", code, text)
		}
		// An agent follows a text literally, and a person may be working in this Colab.
		if strings.Contains(text, "tmt colab stop") {
			t.Errorf("%s sends the reader to stop Colab: %q", code, text)
		}
	}
}

func TestHelpListsEachCommandOnce(t *testing.T) {
	for _, line := range usages {
		names := commandWords(line)
		if len(names) < 2 {
			continue
		}
		group, ok := helpText(names[:1])
		command := "tmt colab " + strings.Join(names, " ")
		count := 0
		for _, row := range strings.Split(group, "\n") {
			form := strings.TrimSpace(strings.TrimPrefix(row, "Usage: "))
			if form == command || strings.HasPrefix(form, command+" ") {
				count++
			}
		}
		if !ok || count != 1 {
			t.Errorf("%s appears %d times in group help", command, count)
		}
		if text, ok := helpText(names); !ok || !strings.Contains(text, "tmt colab "+line) {
			t.Errorf("missing form %q in %s", line, text)
		}
	}
}

func TestUsageNamesEachCommandForm(t *testing.T) {
	for _, line := range usages {
		names := commandWords(line)
		if len(names) == 0 {
			t.Fatalf("no command in %q", line)
		}
		if text := usageText(names); !strings.Contains(text, "tmt colab "+line) {
			t.Errorf("%v: %s", names, text)
		}
	}
	for args, want := range map[string]string{
		"nope":            "tmt colab --help",
		"page":            "tmt colab page with one of: ls, show, create",
		"page nope":       "tmt colab page with one of: ls, show, create",
		"page delete x":   "Or use tmt colab delete PAGE",
		"share link nope": "tmt colab share link with one of: ls, add, remove, reset",
	} {
		if text := usageText(strings.Fields(args)); !strings.Contains(text, want) {
			t.Errorf("%s: %s", args, text)
		}
	}
	var out, stderr bytes.Buffer
	if code := Run([]string{"page", "title", "--help"}, nil, &out, &stderr, nil); code != 0 || out.String() != "Usage: tmt colab page title PAGE TITLE\n" {
		t.Fatal(code, out.String(), stderr.String())
	}
	out.Reset()
	if code := Run([]string{"block", "--help"}, nil, &out, &stderr, nil); code != 0 || !strings.Contains(out.String(), "retype") {
		t.Fatal(code, out.String())
	}
}

// Each refusal is reached through the command that a person or an agent runs.
func TestRefusalsSayWhatToDoNext(t *testing.T) {
	c, run := testLocalCommand(t)
	refuse := func(code, want string, args ...string) {
		t.Helper()
		err := c.local(t.Context(), args)
		if err == nil {
			t.Fatalf("%v was not refused", args)
		}
		gotCode, text := c.refusal(args, err)
		if gotCode != code || !strings.Contains(text, want) || strings.Contains(text, "COLAB_") || strings.Contains(text, "invalid Colab") {
			t.Errorf("%v\n got %s: %s\nwant %s: … %s", args, gotCode, text, code, want)
		}
	}

	// A new space has an empty list, and says how to begin.
	if pages := run("page", "ls")["pages"].([]any); len(pages) != 0 {
		t.Fatal(pages)
	}
	refuse("COLAB_ERROR", "tmt colab page create --title TITLE", "page", "show", "W-1")

	refuse("COLAB_INPUT_INVALID", "Add --title", "page", "create")
	refuse("COLAB_INPUT_INVALID", "add --html --reason TEXT", "page", "create", "--title", "X", "--template", "starter")
	file := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(file, []byte("<p>one</p>\n<p>two two</p>\n"), 0600); err != nil {
		t.Fatal(err)
	}
	made := run("page", "create", "--html", "--reason", "Test", "--title", "Html", "--file", file, "--no-open")
	html := made["pageId"].(string)
	if made["layout"] != "column" {
		t.Fatal(made)
	}
	id := run("page", "create", "--title", "Blocks", "--no-open")["pageId"].(string)
	block := run("block", "insert", id, "--type", "paragraph", "--text", "Text")["blockIds"].([]any)[0].(string)

	refuse("COLAB_PAGE_NOT_FOUND", "tmt colab ls lists the pages", "page", "show", "W-99")
	refuse("COLAB_ERROR", "tmt colab page with one of:", "page", "nope")
	refuse("COLAB_ERROR", "Usage: tmt colab page show PAGE", "page", "show")
	refuse("COLAB_PATCH_CONFLICT", "not on the page", "page", "patch", html, "--find", "zzz", "--replace", "a")
	refuse("COLAB_PATCH_CONFLICT", "more than once", "page", "patch", html, "--find", "two", "--replace", "a")
	refuse("COLAB_READ_RANGE", "its last line is 2", "page", "read", html, "--lines", "90:99")
	refuse("COLAB_INPUT_INVALID", `canvas page draws its own frame, so say why: --reason`, "page", "layout", html, "canvas")
	refuse("COLAB_INPUT_INVALID", "a page needs one", "page", "title", id, " ")
	refuse("COLAB_NOT_STRUCTURED", "tmt colab page read "+html, "block", "ls", html)
	refuse("COLAB_BLOCK_NOT_FOUND", "tmt colab block ls "+id, "block", "delete", id, "nosuch")
	refuse("COLAB_BLOCK_NOT_FOUND", "tmt colab block ls "+id, "block", "get", id, newID())
	refuse("COLAB_INPUT_INVALID", "paragraph", "block", "insert", id, "--type", "nosuch")
	refuse("COLAB_ERROR", "with one of: types, ls", "block", "set", id, block)
	refuse("COLAB_ERROR", "/no/such/file could not be read: no such file", "block", "batch", id, "--file", "/no/such/file")
	refuse("COLAB_INPUT_INVALID", "Usage: tmt colab block text PAGE BLOCK", "block", "text", id, block)
	// A page of blocks names its own limit, not that of an HTML page (#9237).
	most := filepath.Join(t.TempDir(), "over")
	if err := os.WriteFile(most, bytes.Repeat([]byte(" "), colabschema.BlockBatchBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	refuse("COLAB_CAPACITY", "larger than 4 MiB, which is all that a page holds", "block", "batch", id, "--file", most)
	refuse("COLAB_INPUT_INVALID", "1 day or more, or forever", "retention", id, "0")
	refuse("COLAB_LINK_REFUSED", "its own sub-page", "subpage", "attach", id, id)
	refuse("COLAB_PROJECT_NOT_FOUND", "tmt colab project ls", "project", "set", "Nope", "--prefix", "NP")
	refuse("COLAB_TEMPLATE_UNKNOWN", "tmt colab template ls", "template", "default", "nope")
	refuse("COLAB_INPUT_INVALID", "new UUID", "question", "add", id, "--id", "q1")
	refuse("COLAB_PAGE_NOT_FOUND", "tmt colab ls", "delete", "W-99")
	refuse("COLAB_CONFIRMATION_REQUIRED", "tmt colab delete "+id+" --yes", "delete", id)

	other := run("page", "create", "--title", "Other", "--no-open")["pageId"].(string)
	refuse("COLAB_BLOCK_NOT_FOUND", "tmt colab block ls "+other, "block", "move", other, block)
	refuse("COLAB_BLOCK_NOT_FOUND", "tmt colab block ls "+other, "block", "text", other, block, "--find", "a", "--replace", "b")
	refuse("COLAB_ERROR", "a file in a folder that is there", "block", "get", id, block, "--write-text", "/no/such/file")
	refuse("COLAB_LINK_REFUSED", "tmt colab ls lists the pages", "subpage", "attach", id, "W-99")
	refuse("COLAB_ERROR", "tmt colab share link ls "+id, "share", "link", "remove", id, newID())
	refuse("COLAB_INPUT_INVALID", "There is no file /no/such/file", "attachment", "attach", id, "/no/such/file")
	refuse("COLAB_INPUT_INVALID", "Give the file itself", "attachment", "attach", id, t.TempDir())

	// An archived page: the same command again changes nothing, a write names the way back.
	run("archive", id)
	if again := run("archive", id); again["changed"] != false {
		t.Fatal(again)
	}
	refuse("COLAB_PAGE_ARCHIVED", "tmt colab unarchive "+id, "block", "insert", id, "--type", "paragraph", "--text", "a")
	refuse("COLAB_PAGE_ARCHIVED", "tmt colab unarchive "+id, "share", "mode", id, "link", "--yes")
	refuse("COLAB_PAGE_ARCHIVED", "tmt colab unarchive "+id, "pin", id)
	// The sub-page is refused before a page is made that has no place.
	pages := len(run("page", "ls")["pages"].([]any))
	refuse("COLAB_PAGE_ARCHIVED", "tmt colab unarchive "+id, "subpage", "create", id, "--title", "Child")
	if now := len(run("page", "ls")["pages"].([]any)); now != pages {
		t.Fatalf("%d pages, want %d", now, pages)
	}
}

// A space with pages that lost its key is not called an empty one.
func TestALostKeyIsNotAnEmptySpace(t *testing.T) {
	c, run := testLocalCommand(t)
	run("page", "create", "--title", "Kept", "--no-open")
	if err := os.Rename(filepath.Join(c.root, "colab", "owner.key"), filepath.Join(c.root, "colab", "owner.key.away")); err != nil {
		t.Fatal(err)
	}
	err := c.local(t.Context(), []string{"page", "ls"})
	if _, text := c.refusal([]string{"page", "ls"}, err); !errors.Is(err, fs.ErrNotExist) || text != lostKey {
		t.Fatal(err, text)
	}
}

func TestRefusalTextKeepsItsOwnSentence(t *testing.T) {
	c := &command{root: t.TempDir()}
	for text, err := range map[string]error{
		"Name the blocks.":        says(errInputInvalid, "Name the blocks."),
		"a.txt is over the limit": errors.Join(errors.New("Colab page capacity exceeded: a.txt is over the limit"), nil),
	} {
		if _, got := c.refusal([]string{"block", "lock"}, err); got != text {
			t.Errorf("%q, want %q", got, text)
		}
	}
	if code, text := c.refusal([]string{"page", "show", "W-2"}, colabstore.ErrConflict); code != "COLAB_STALE_BASE" || text != moved {
		t.Error(code, text)
	}
}

// A sentence names the page of the command, and never as a part of another word.
func TestRefusalNamesThePageAsOneWord(t *testing.T) {
	c := &command{root: t.TempDir()}
	args := []string{"page", "set", "W-12", "--agent", "builder"}
	part := regexp.MustCompile(`[\w-]W-12|W-12[\w-]`)
	named := 0
	for code := range refusals {
		text := c.refusalText(args, code, errors.New(code), code)
		if part.MatchString(text) || strings.Contains(text, "PAGE") {
			t.Errorf("%s: %s", code, text)
		}
		if strings.Contains(text, "W-12") {
			named++
		}
	}
	if named < 10 {
		t.Fatal("the page was not named", named)
	}
	code, text := c.refusal(args, colabstore.ErrDenied)
	if code != "COLAB_DENIED" || !strings.Contains(text, "Run the command again in a moment.") {
		t.Fatal(code, text)
	}
}

// A busy serve is running, and a lost answer is not a refusal.
func TestABusyServeAndALostAnswerHaveTheirOwnCodes(t *testing.T) {
	c := &command{}
	args := []string{"block", "batch", "PAGE"}
	for want, err := range map[string]error{"COLAB_BUSY": serve.ErrBusy, "COLAB_OUTCOME_UNKNOWN": serve.ErrUncertain} {
		code, text := c.refusal(args, err)
		if code != want || strings.Contains(text, "COLAB_") || !strings.Contains(text, " the command again") {
			t.Errorf("%s: %q", code, text)
		}
	}
}
