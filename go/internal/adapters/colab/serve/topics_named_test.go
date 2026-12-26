//go:build colabshare

package serve

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
)

// A topic is found by its code in the whole space, by the start of its ID too,
// and whoever may not ask learns nothing from the answer.
func TestATopicIsFoundByItsCode(t *testing.T) {
	f := typedFixture(t)
	named := func(selector string) (out namedTopics) {
		t.Helper()
		must(t, json.Unmarshal(f.request(t, "GET", namedTopicsPath+selector, nil, device(t, 4), 200), &out))
		return out
	}
	is := func(selector string, want ...namedTopic) {
		t.Helper()
		if want == nil {
			want = []namedTopic{}
		}
		if got := named(selector); !reflect.DeepEqual(got, namedTopics{Topics: want}) {
			t.Fatal(selector, got, want)
		}
	}
	first, second, third := "8f4a1000-0000-4000-8000-000000000001", "8f4a1010-0000-4000-8000-000000000002", "8f4a3000-0000-4000-8000-000000000003"
	must(t, f.try(t, object{"op": "insert", "id": first, "type": "heading", "text": "Launch"}))
	is("T-8F4A10")
	must(t, f.try(t, object{"op": "topic", "id": first}))
	launch := namedTopic{Page: id(1), ID: first, Code: "T-8F4A10", Title: "Launch"}
	is("T-8F4A10", launch)
	is("t-8f4a10", launch)
	is("T-8F4A100", launch) // the start of its ID, longer than its code

	// Two more topics, on another page: one took the same short code there.
	topic := func(title, code string) object {
		return object{"type": "topic", "parent": "root", "pos": "a1", "props": object{"code": code}, "text": object{"s": title, "marks": []any{}}}
	}
	billing, plan := topic("Billing", "T-8F4A10"), topic("Plan", "T-8F4A3")
	plan["pos"] = "a2"
	must(t, f.owner.Create(t.Context(), id(2), f.local, object{"html": "", "meta": object{"title": "Other", "pageType": "blocks"}, "blocks": object{second: billing, third: plan}}))
	other := namedTopic{Page: id(2), ID: second, Code: "T-8F4A10", Title: "Billing"}
	is("T-8F4A10", launch, other)
	is("T-8F4A101", other)
	is("T-8F4A3", namedTopic{Page: id(2), ID: third, Code: "T-8F4A3", Title: "Plan"})

	must(t, f.try(t, object{"op": "text", "id": first, "set": "Launch week", "base": "Launch"}))
	launch.Title = "Launch week"
	is("T-8F4A100", launch)
	must(t, f.try(t, object{"op": "delete", "id": first}))
	is("T-8F4A100")
	is("T-8F4A10", other)

	for _, nothing := range []string{"T-0000", "T-8F4", "T-XYZW", "W-1", strings.Repeat("T", 200)} {
		is(nothing)
	}
	// Known or not, the refusal is the same.
	known := string(f.request(t, "GET", namedTopicsPath+"T-8F4A10", nil, nil, 403))
	if unknown := string(f.request(t, "GET", namedTopicsPath+"T-0000", nil, nil, 403)); known != unknown {
		t.Fatal(known, unknown)
	}
}

// An archived topic is a page of its own with its ID; the line it left is not
// it. Nothing writes either yet, so the pages here are read and not made.
func TestAnArchivedTopicIsItsOwnPage(t *testing.T) {
	topic := "8f4a1000-0000-4000-8000-000000000001"
	line := object{"type": "topic", "parent": "root", "pos": "a1", "props": object{"code": "T-8F4A", "archived": object{"at": json.Number("1"), "by": "Ada"}}, "text": object{"s": "Launch", "marks": []any{}}}
	if got := topicsOf(id(2), &page.View{Content: object{"meta": object{"title": "Plan", "pageType": "blocks"}, "blocks": object{topic: line}}}); len(got) != 0 {
		t.Fatal("the line alone:", got)
	}
	own := object{"meta": object{"title": "Launch", "pageType": "blocks", "topicOf": object{"page": id(2), "code": "T-8F4A"}}, "blocks": object{}}
	if got := topicsOf(topic, &page.View{Content: own}); !reflect.DeepEqual(got, []namedTopic{{Page: topic, ID: topic, Code: "T-8F4A", Title: "Launch", Archived: true}}) {
		t.Fatal(got)
	}
}
