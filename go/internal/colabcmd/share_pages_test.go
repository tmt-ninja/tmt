//go:build colabshare

package colabcmd

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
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
	refuse("HUMAN_REQUIRED", "tmt colab share workspace add home http://127.0.0.1:7420 --key-file -", add...)
	refuse("HUMAN_REQUIRED", "tmt colab share workspace remove home", "share", "workspace", "rm", "home")
	refuse("HUMAN_REQUIRED", "tmt colab share workspace default home", "share", "workspace", "default", "home")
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
	refuse("COLAB_INPUT_INVALID", "tmt colab share workspace ls", "share", "workspace", "default", "wrok")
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
