package pagecmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/serve"
)

// A person who deletes a page hears how many archived topics stay, and where.
func TestADeleteSaysWhichTopicsStay(t *testing.T) {
	for _, c := range []struct {
		topics, unread int
		want           string
	}{
		{0, 0, ""},
		{1, 0, " 1 archived topic stays: tmt page topic ls."},
		{3, 0, " 3 archived topics stay: tmt page topic ls."},
		{0, 1, " Archived topics stay: tmt page topic ls."},
		{2, 1, " Archived topics stay: tmt page topic ls."},
	} {
		if got := topicsStay(&serve.Topics{Topics: make([]serve.ArchivedTopic, c.topics), Unread: c.unread}); got != c.want {
			t.Error(c, got)
		}
	}
}

func TestTopicLsNamesTheWayBack(t *testing.T) {
	_, run := testLocalCommand(t)
	run("create", "--title", "Plan", "--no-open")
	if got := run("topic", "ls"); len(got["topics"].([]any)) != 0 || got["unread"] != 0.0 {
		t.Fatal(got)
	}
	var out bytes.Buffer
	err := tellTopics(&out, &serve.Topics{Unread: 1, Topics: []serve.ArchivedTopic{
		{Topic: "t1", Page: "p1", Code: "T-000001", Title: "Launch", PageTitle: "Plan"},
		{Topic: "t2", Page: "p2", Code: "T-000002", Title: "Old", Gone: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`T-000001  "Launch", on page "Plan"`, "topic unarchive p1 t1", `"Old", its page is deleted`, "1 archived topic cannot be read now"} {
		if !strings.Contains(out.String(), want) {
			t.Error(want, "is not in", out.String())
		}
	}
	for unread, want := range map[int]string{0: "No archived topics.\n", 2: "2 archived topics cannot be read now. Run the command again in a moment.\n"} {
		out.Reset()
		if err := tellTopics(&out, &serve.Topics{Unread: unread}); err != nil || out.String() != want {
			t.Error(unread, out.String(), err)
		}
	}
}

func TestAConversionNeedsACheckOrABackup(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("create", "--title", "Plan", "--no-open")["pageId"].(string)
	for _, args := range [][]string{{"convert", id}, {"convert"}, {"convert", id, "--backup"}, {"convert", id, "--backup", "--json"}, {"revert", id, "--backup", "x"}, {"revert"}} {
		if err := c.topic(t.Context(), args); err != errUsage {
			t.Error(args, err)
		}
	}
}

func TestAConversionSaysWhatItDid(t *testing.T) {
	list := strings.Repeat("ab", 32)
	for _, c := range []struct {
		convert, check bool
		saved          string
		did            serve.TopicsConverted
		want           string
	}{
		{true, true, "", serve.TopicsConverted{Changed: true, Topics: 2, Blocks: 9, Threads: 1, List: list, InCards: []string{"T-1234"}}, `Nothing was changed. This would turn 2 marked headings into topics.
The same before and after: 9 blocks, 1 comment threads, 0 questions and 0 files (list abababababab).
In cards, so they stay marked headings: T-1234.
`},
		{true, false, "/b", serve.TopicsConverted{Page: "p1", Changed: true, Topics: 2, List: list}, `Turned 2 marked headings into topics.
The same before and after: 0 blocks, 0 comment threads, 0 questions and 0 files (list abababababab).
Backup: /b
Back again: tmt page topic revert p1
`},
		{false, false, "", serve.TopicsConverted{Changed: true, Topics: 3, Owned: 1, Stay: 2, List: list}, `Turned 3 topics into marked headings.
The same before and after: 0 blocks, 0 comment threads, 0 questions and 0 files (list abababababab).
1 of them have an agent of their own, which a heading cannot have: the page's Owner gets what is new there.
2 archived or deleted topics stay as they are.
`},
		{true, false, "", serve.TopicsConverted{}, "Nothing to change: this page has no marked headings that can become topics.\n"},
	} {
		var out bytes.Buffer
		if err := tellConverted(&out, c.convert, c.check, c.saved, c.did); err != nil || out.String() != c.want {
			t.Error(out.String(), err)
		}
	}
}
