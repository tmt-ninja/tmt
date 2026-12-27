package colabcmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
)

// A person who deletes a page hears how many archived topics stay, and where.
func TestADeleteSaysWhichTopicsStay(t *testing.T) {
	for _, c := range []struct {
		topics, unread int
		want           string
	}{
		{0, 0, ""},
		{1, 0, " 1 archived topic stays: tmt colab topic ls."},
		{3, 0, " 3 archived topics stay: tmt colab topic ls."},
		{0, 1, " Archived topics stay: tmt colab topic ls."},
		{2, 1, " Archived topics stay: tmt colab topic ls."},
	} {
		if got := topicsStay(&serve.Topics{Topics: make([]serve.ArchivedTopic, c.topics), Unread: c.unread}); got != c.want {
			t.Error(c, got)
		}
	}
}

func TestTopicLsNamesTheWayBack(t *testing.T) {
	_, run := testLocalCommand(t)
	run("page", "create", "--title", "Plan", "--no-open")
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
