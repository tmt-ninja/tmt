package ops

import (
	"regexp"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Ports of checklist_command/tests.rs.

func parsedChecklist(t *testing.T, words ...string) (*checklistInvocation, *ChecklistError) {
	t.Helper()
	matches, err := Grammar(Version).Parse(append([]string{"squad", "checklist"}, words...))
	if err != nil {
		t.Fatalf("%v: %v", words, err)
	}
	return parseChecklist(matches.Sub.Sub)
}

func checklistArgs(action string, extra ...string) []string {
	return append([]string{action, "--room", clRoom, "--checklist", clChecklist, "--item", clItem}, extra...)
}

func invokeChecklist(t *testing.T, f *checklistFixture, words ...string) Outcome {
	t.Helper()
	invocation, err := parsedChecklist(t, words...)
	if err != nil {
		t.Fatal(err)
	}
	return checklistOutcomeOf(runChecklist(f.core, invocation))
}

// stamps hides the wall clock: the service stamps its own time.
var stamps = regexp.MustCompile(`("(?:addedAtMs|lastChangedAtMs)":)\d+`)

func withoutTimes(document any) string { return stamps.ReplaceAllString(Encode(document), "${1}T") }

func TestChecklistListingAliasAndFiltersShareTheRealGrammar(t *testing.T) {
	for _, name := range []string{"ls", "list"} {
		input, err := parsedChecklist(t, name, "--room", clRoom, "--include-archived", "--completion", "complete", "--assignee", clWorker)
		if err != nil || input.action != "list" || *input.roomID != clRoom || !input.filter.IncludeArchived || input.filter.Completion != "complete" || *input.filter.Assignee != clWorker {
			t.Fatal(input, err)
		}
	}
}

func TestChecklistOperationInputsAreTypedErrorsAndGrammarErrorsStayUsageErrors(t *testing.T) {
	deleting := func(item, revision string) []string {
		return checklistArgs("delete", "--expect-revision", "1", "--expect-inventory", "1", "--confirm-item", item, "--confirm-revision", revision)
	}
	reorder := func(order string) []string {
		return []string{"reorder", "--room", clRoom, "--checklist", clChecklist, "--expect-inventory", "1", "--order", order}
	}
	for _, words := range [][]string{
		{"ls", "--room", "product"},
		{"ls", "--room", clRoom, "--assignee", "Worker"},
		checklistArgs("complete", "--expect-revision", "0"),
		checklistArgs("complete", "--expect-revision", "-1"),
		checklistArgs("complete", "--expect-revision", "+1"),
		checklistArgs("complete", "--expect-revision", "1.0"),
		checklistArgs("complete", "--expect-revision", "18446744073709551616"),
		checklistArgs("create", " ", "--expect-inventory", "absent"),
		checklistArgs("create", "Title", "--expect-inventory", "absent", "--reference", ""),
		checklistArgs("create", "Title", "--expect-inventory", "absent", "--reference", "file:///tmp/secret"),
		checklistArgs("edit", "--expect-revision", "1", "--body", "\x1b"),
		deleting(clOther, "1"),
		deleting(clItem, "2"),
		reorder("not JSON"),
		reorder("[1]"),
	} {
		if _, err := parsedChecklist(t, words...); err == nil || err.Code != ChecklistInputInvalid || err.Current != nil {
			t.Fatal(words, err)
		}
	}
	for _, words := range [][]string{
		{"ls", "--member", "Worker"},
		{"unknown"},
		{"ls", "--room", clRoom, "--identity", clWorker},
		{"ls", "--room", clRoom, "--completion", "closed"},
		checklistArgs("edit", "--expect-revision", "1"),
		checklistArgs("edit", "--expect-revision", "1", "--body", "x", "--clear-body"),
		checklistArgs("edit", "--expect-revision", "1", "--reference", "https://example.org", "--clear-reference"),
	} {
		_, err := Grammar(Version).Parse(append([]string{"squad", "checklist"}, words...))
		if err == nil || err.Kind == ErrDisplayHelp || err.Kind == ErrDisplayVersion {
			t.Fatal(words, err)
		}
	}
}

func TestChecklistAdmittedResultHasLiteralNullsCurrentLabelsAndDistinctEmptyStates(t *testing.T) {
	f := newChecklistFixture(t)
	t.Parallel()
	absent := invokeChecklist(t, f, "ls", "--room", clRoom)
	room := `{"id":"` + clRoom + `","name":"product","available":true,"manager":false}`
	if !absent.Complete || Encode(absent.Document) != `{"action":"list","current":{"room":`+room+`,"checklistId":null,"inventoryRevision":null,"items":[],"deletion":null},"totalCount":0,"matchedCount":0}` || f.opsExists() {
		t.Fatal(Encode(absent.Document))
	}
	assigned := invokeChecklist(t, f, checklistArgs("create", "Title", "--expect-inventory", "absent", "--assignee", clWorker)...)
	if assigned.Complete || Path(assigned.Document, "error", "code") != "CHECKLIST_FORBIDDEN" || Path(assigned.Document, "error").(*Object).Has("current") || f.opsExists() {
		t.Fatal(Encode(assigned.Document))
	}
	created := invokeChecklist(t, f, checklistArgs("create", "Title", "--expect-inventory", "absent")...)
	want := `{"action":"create","current":{"room":` + room + `,"checklistId":"` + clChecklist + `","inventoryRevision":1,"items":[{"id":"` + clItem +
		`","revision":1,"title":"Title","body":null,"reference":null,"assignee":null,"completion":"open","archived":false,"addedBy":"` + clWorker +
		`","addedAtMs":T,"lastChangedBy":"` + clWorker + `","lastChangedAtMs":T}],"deletion":null},"changed":true,"itemId":"` + clItem + `","itemRevision":1}`
	if !created.Complete || withoutTimes(created.Document) != want {
		t.Fatal(withoutTimes(created.Document))
	}
	filtered := invokeChecklist(t, f, "list", "--room", clRoom, "--completion", "complete")
	if Encode(Path(filtered.Document, "totalCount")) != "1" || Encode(Path(filtered.Document, "matchedCount")) != "0" {
		t.Fatal(Encode(filtered.Document))
	}
	plain := clistyle.Terminal{}
	if !strings.Contains(checklistText(filtered.Document, plain), "not empty") || !strings.Contains(checklistText(absent.Document, plain), "No checklist exists") {
		t.Fatal(checklistText(filtered.Document, plain))
	}
	f.manager()
	assignedNow := invokeChecklist(t, f, checklistArgs("assign", "--expect-revision", "1", "--assignee", clWorker)...)
	item := firstOf(Path(assignedNow.Document, "current", "items"))
	if Encode(Path(item, "assignee")) != `{"id":"`+clWorker+`","label":"Worker","available":true}` || Path(item, "addedBy") != clWorker || Path(item, "lastChangedBy") != clLead {
		t.Fatal(Encode(item))
	}
	f.change(func(m *Object) { m.Set("retired", []any{clWorker}) })
	listed := invokeChecklist(t, f, "ls", "--room", clRoom)
	if got := Encode(Path(firstOf(Path(listed.Document, "current", "items")), "assignee")); got != `{"id":"`+clWorker+`","label":"Worker","available":false}` {
		t.Fatal(got)
	}
}

func TestChecklistAnAgentAddsListsAndCompletesOnItsOwnListWithoutAnyUUID(t *testing.T) {
	f := newChecklistFixture(t)
	t.Parallel()
	first := invokeChecklist(t, f, "add", "Rerun P02 on the final head").Document
	if Path(first, "action") != "add" || Path(first, "changed") != true || Path(first, "current", "member", "id") != clWorker ||
		Path(firstOf(Path(first, "current", "items")), "addedBy") != clWorker {
		t.Fatal(Encode(first))
	}
	reference, _ := Str(Path(first, "reference"))
	firstID, _ := Str(Path(first, "itemId"))
	short, ok := strings.CutPrefix(reference, "#Rerun P02 on the final head (")
	short, closed := strings.CutSuffix(short, ")")
	if !ok || !closed || len(short) < 4 || !strings.HasPrefix(firstID, short) {
		t.Fatal(reference)
	}
	second := invokeChecklist(t, f, "add", "Read the design", "--body", "Before Friday", "--reference", "https://example.org/design").Document
	items, _ := Arr(Path(second, "current", "items"))
	if len(items) != 2 || Path(items[1], "body") != "Before Friday" || Path(items[1], "reference") != "https://example.org/design" || Path(second, "itemId") == firstID {
		t.Fatal(Encode(second))
	}
	listed := invokeChecklist(t, f, "ls").Document
	if listedItems, _ := Arr(Path(listed, "current", "items")); Path(listed, "action") != "list" || Path(listed, "current", "member", "id") != clWorker || len(listedItems) != 2 {
		t.Fatal(Encode(listed))
	}
	done := invokeChecklist(t, f, "done", short).Document
	doneItems, _ := Arr(Path(done, "current", "items"))
	if Path(done, "changed") != true || Path(done, "reference") != reference || Path(doneItems[0], "completion") != "complete" || Path(doneItems[1], "completion") != "open" {
		t.Fatal(Encode(done))
	}
	if again := invokeChecklist(t, f, "done", short).Document; Path(again, "changed") != false {
		t.Fatal(Encode(again))
	}
	secondID, _ := Str(Path(second, "itemId"))
	exact := invokeChecklist(t, f, "done", secondID).Document
	if exactItems, _ := Arr(Path(exact, "current", "items")); Path(exactItems[1], "completion") != "complete" {
		t.Fatal(Encode(exact))
	}
	text := checklistText(done, clistyle.Terminal{})
	if !strings.Contains(text, "Done "+reference) || strings.Contains(text, "CHECKLIST") {
		t.Fatal(text)
	}
}

func TestChecklistShowResolvesAUniqueItemPrefixAndNamesAmbiguousMissingAndShortOnes(t *testing.T) {
	const sibling = "66667777-7777-4777-8777-777777777777"
	f := newChecklistFixture(t)
	t.Parallel()
	for _, c := range [][3]string{{clItem, "absent", "First"}, {sibling, "1", "Second"}} {
		created := invokeChecklist(t, f, "create", "--room", clRoom, "--member", "Worker", "--item", c[0], "--expect-inventory", c[1], c[2]).Document
		if Path(created, "action") != "create" {
			t.Fatal(Encode(created))
		}
	}
	shown := func(item string) any {
		return invokeChecklist(t, f, "show", "--room", clRoom, "--member", "Worker", "--item", item).Document
	}
	for _, c := range [][2]string{{"66666", clItem}, {"66667", sibling}, {"66666666-6", clItem}, {"66667777-7777-4777-8777-77777777777", sibling}, {strings.ToUpper("66666"), clItem}, {clItem, clItem}} {
		document := shown(c[0])
		items, _ := Arr(Path(document, "current", "items"))
		if Path(document, "action") != "show" || len(items) != 1 || Path(items[0], "id") != c[1] {
			t.Fatal(c[0], Encode(document))
		}
	}
	ambiguous := shown("6666")
	message, _ := Str(Path(ambiguous, "error", "message"))
	if Path(ambiguous, "error", "code") != "CHECKLIST_INPUT_INVALID" || !strings.Contains(message, clItem) || !strings.Contains(message, sibling) || !strings.Contains(message, `"First"`) {
		t.Fatal(Encode(ambiguous))
	}
	if missing := shown("7777"); Path(missing, "error", "code") != "CHECKLIST_NOT_FOUND" {
		t.Fatal(Encode(missing))
	}
	for _, bad := range []string{"666", "", "zzzz", "6666-", "66666666-6666-4666-8666-66666666666g"} {
		if _, err := parsedChecklist(t, "show", "--room", clRoom, "--member", "Worker", "--item", bad); err == nil || err.Code != ChecklistInputInvalid {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}
