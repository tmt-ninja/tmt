//go:build colabshare

package colabcmd

import (
	"bytes"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
)

func TestOnlyAPersonChangesTheShareWorkspaces(t *testing.T) {
	c, run := testLocalCommand(t)
	key := strings.Repeat("A", 43)
	add := []string{"share", "workspace", "add", "home", "http://127.0.0.1:7420", "--key-file", "-"}
	refuse := func(code, want string, args ...string) {
		t.Helper()
		c.stdin = strings.NewReader(key + "\n")
		err := c.local(t.Context(), args)
		if err == nil {
			t.Fatalf("%v was not refused", args)
		}
		if got, text := c.refusal(args, err); got != code || !strings.Contains(text, want) || strings.Contains(text, key) {
			t.Errorf("%v: %s: %s", args, got, text)
		}
	}
	c.person = func() bool { return false }
	refuse("HUMAN_REQUIRED", "tmt page share workspace add home http://127.0.0.1:7420 --key-file -", add...)
	refuse("HUMAN_REQUIRED", "tmt page share workspace remove home", "share", "workspace", "rm", "home")
	refuse("HUMAN_REQUIRED", "tmt page share workspace default home", "share", "workspace", "default", "home")
	if got := run("share", "workspace", "ls")["workspaces"].([]any); len(got) != 0 {
		t.Fatal(got)
	}

	c.person = func() bool { return true }
	c.stdin = strings.NewReader(key + "\n")
	run(add...)
	if out := c.out.(*bytes.Buffer).String(); strings.Contains(out, key) || !strings.Contains(out, `"default":true`) {
		t.Fatal(out)
	}
	refuse("COLAB_INPUT_INVALID", "another one has this name", add...)
	refuse("COLAB_INPUT_INVALID", "on this computer only", "share", "workspace", "add", "far", "https://share.example", "--key-file=-")
	refuse("COLAB_INPUT_INVALID", "share workspace add NAME ADDRESS", "share", "workspace", "add", "far")
	refuse("COLAB_INPUT_INVALID", "tmt page share workspace ls", "share", "workspace", "default", "wrok")
	if got := run("share", "workspace", "remove", "home")["workspaces"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestAStopGoesOnWhileItIsUnfinished(t *testing.T) {
	unfinished, full := refusal{503, "COLAB_SHARE_UNFINISHED"}, refusal{409, "COLAB_SHARE_NO_ROOM"}
	for _, c := range []struct {
		answers []error
		asked   int
		last    error
	}{
		{[]error{nil}, 1, nil},
		{[]error{unfinished, unfinished, nil}, 3, nil},
		{[]error{unfinished, full}, 2, full},
		{slices.Repeat([]error{unfinished}, 10), 10, unfinished},
	} {
		asked := 0
		_, err := goOn("COLAB_SHARE_UNFINISHED", func() (sharing, error) { asked++; return sharing{}, c.answers[asked-1] })
		if asked != c.asked || !errors.Is(err, c.last) {
			t.Error(c.asked, asked, err)
		}
	}
}

// Every form of these commands in the usage, except the lists, is for a person.
func TestAnAgentIsRefusedEveryCommandThatShares(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("create", "--title", "Plan", "--no-open")["pageId"].(string)
	before := run("share", "workspace", "ls")
	c.person = func() bool { return false }
	optional := regexp.MustCompile(`\[(?:[^\[\]]|\[[^\[\]]*\])*\]`)
	tried := 0
	for _, usage := range usages {
		args := strings.Fields(optional.ReplaceAllString(usage, ""))
		if args[0] != "share" || len(args) < 2 || !slices.Contains([]string{"start", "address", "url", "end", "stop", "forget", "hosted", "workspace"}, args[1]) || slices.Contains(args, "ls") {
			continue
		}
		tried++
		for i, word := range args {
			switch word {
			case "PAGE":
				args[i] = id
			case "NAME":
				args[i] = "home"
			case "HOST":
				args[i] = "pages.example.com"
			case "DIR":
				args[i] = t.TempDir()
			case "FILE|-":
				args[i] = "-"
			case "ADDRESS":
				args[i] = "http://127.0.0.1:7420"
			}
		}
		c.stdin = strings.NewReader(strings.Repeat("A", 43) + "\n")
		err := c.local(t.Context(), args)
		if err == nil {
			t.Errorf("%v was not refused", args)
		} else if code, text := c.refusal(args, err); code != "HUMAN_REQUIRED" {
			t.Errorf("%v: %s: %s", args, code, text)
		}
	}
	if tried != 15 {
		t.Error("commands:", tried)
	}
	if after := run("share", "workspace", "ls"); !reflect.DeepEqual(before, after) {
		t.Error("changed:", after)
	}
}

func TestTheQuestionBeforeSharingNamesWhoCanOpenThePage(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("create", "--title", "Plan", "--no-open")["pageId"].(string)
	_, err := shares.Change(t.Context(), c.root, func(w *shares.Workspaces) error {
		return errors.Join(
			w.Add(shares.Workspace{Name: "here", Address: "http://127.0.0.1:7420", Key: shares.NewKey()}),
			w.Add(shares.Workspace{Name: "online", Address: "https://pages.example.invalid", Key: shares.NewKey(), Hosted: true, Access: &shares.Access{Name: "Robin"}}))
	})
	if err != nil {
		t.Fatal(err)
	}
	colabRuns(t, c)
	c.person = func() bool { return true }
	const everyone, you = "Everyone with the address can change it there", "Only you can open and change it there, after you sign in"
	for name, said := range map[string][2]string{"here": {everyone, you}, "online": {you, everyone}} {
		args := []string{"share", "start", id, "--workspace", name}
		err := c.local(t.Context(), args)
		if err == nil {
			t.Fatal(name, "was not asked about")
		}
		if code, text := c.refusal(args, err); code != "COLAB_CONFIRMATION_REQUIRED" || !strings.Contains(text, said[0]+", and the page here is read-only until you stop.") || strings.Contains(text, said[1]) {
			t.Errorf("%s: %s: %s", name, code, text)
		}
	}
}
