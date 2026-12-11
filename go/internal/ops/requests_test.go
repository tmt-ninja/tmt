package ops

import (
	"strconv"
	"testing"
)

// Ports of requests.rs overlay tests.
func requestItem(id, from, to, preview string, done bool) *Object {
	status := "not_submitted"
	if done {
		status = "retained"
	}
	return Obj("requestId", id, "kind", "request", "recipientId", to, "sender", Obj("kind", "explicit", "identityId", from),
		"final", Obj("status", status), "preview", preview, "preparedAtMs", Num(1))
}

func mustDecode(t *testing.T, text string) *Object {
	t.Helper()
	value, err := Decode([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return value.(*Object)
}

func TestStoredNoteAnnotationsDecodeQuotesForTheCurrentLead(t *testing.T) {
	squad := "abcdefghijklmnopqrstuvwx"
	preview := `[abcdefghijklmnopqrstuvwx · notes L13 "\"] malicious ] \\"] message`
	withdrawn := requestItem("withdrawn", "ME", "L", preview, false)
	withdrawn.Set("final", Obj("status", "withdrawn"))
	room := &Window{Items: []any{requestItem("mine", "ME", "L", preview, false), withdrawn, requestItem("answered", "ME", "L", preview, true),
		requestItem("other", "OTHER", "L", preview, false), requestItem("foreign", "ME", "OTHER", preview, false),
		requestItem("broken", "ME", "L", "["+squad+" · notes L3 bad", false)}, Complete: true}
	inbox := &Window{Complete: true}
	document := mustDecode(t, `{"squad":{"lead":{"id":"L","name":"lead"}},"sections":[]}`)
	applyRequests(document, squad, "ME", room, inbox)
	if got := Encode(Path(document, "squad", "noteAnnotations")); got != `[{"requestId":"mine","line":12,"quote":"\"] malicious ] \\"}]` {
		t.Fatal(got)
	}
	Path(document, "squad", "lead").(*Object).Set("id", "replacement-lead")
	applyRequests(document, squad, "ME", room, inbox)
	if Path(document, "squad").(*Object).Has("noteAnnotations") {
		t.Fatal("other lead")
	}
	Path(document, "squad", "lead").(*Object).Set("id", "L")
	for _, malformed := range []string{squad + ` · notes L0 "quote"] message`, squad + ` · notes L184467440737095516160 "quote"] message`, squad + ` · notes L13 "unterminated] message`, squad + ` · notes L13 "quote" wrong terminator`, `other-squad · notes L13 "quote"] message`} {
		applyRequests(document, squad, "ME", &Window{Items: []any{requestItem("invalid", "ME", "L", "["+malformed, false)}, Complete: true}, inbox)
		if Path(document, "squad").(*Object).Has("noteAnnotations") {
			t.Fatal(malformed)
		}
	}
}

func TestRequestWindowIsBounded(t *testing.T) {
	var calls []*Object
	endless, _ := requestWindow(func(input *Object) (any, *SquadError) {
		calls = append(calls, input)
		return Obj("items", []any{Obj("requestId", "r")}, "nextBefore", "c"+strconv.Itoa(len(calls))), nil
	}, Obj("roomId", "room"))
	if endless.Complete || len(calls) != 4 || Encode(calls[0]) != `{"roomId":"room","limit":50}` || Path(calls[1], "before") != "c1" {
		t.Fatal(Encode(calls[0]))
	}
	short, _ := requestWindow(func(*Object) (any, *SquadError) { return Obj("items", []any{}, "nextBefore", nil), nil }, Obj())
	if !short.Complete {
		t.Fatal("short")
	}
}

func TestRowAnnotationsAndWaitingRequestsAttachToRows(t *testing.T) {
	for preview, want := range map[string]string{"[product · worker] old comment": "old comment", "[product · worker]\n> exact passage\n\ncomment": "> exact passage\n\ncomment", "[product · worker-other] another row": "", "[product · worker]not a tag separator": ""} {
		found := rowAnnotations(&Window{Items: []any{requestItem("n", "ME", "TO", preview, false)}}, "ME", "product", []string{"worker"}, map[string]string{})
		got := ""
		if found["worker"] != nil {
			got, _ = Str(found["worker"].Get("text"))
		}
		if got != want {
			t.Errorf("%q = %q", preview, got)
		}
	}
	document := mustDecode(t, `{"squad":{"name":"product","lead":{"id":"L","name":"sol"}},"sections":[{"title":null,"rows":[{"id":"A","name":"auth-fix"},{"id":"D","name":"docs"}]}]}`)
	withdrawn := requestItem("withdrawn", "ME", "L", "[product · auth-fix] obsolete", false)
	withdrawn.Set("final", Obj("status", "withdrawn"))
	room := &Window{Items: []any{withdrawn, requestItem("r3", "ME", "L", "[product · auth-fix] newest note", false), requestItem("r2", "ME", "A", "[product · auth-fix] older note", false),
		requestItem("r1", "ME", "L", "[product · docs] answered", true), requestItem("r0", "X", "L", "[product · docs] someone else", false), requestItem("r9", "ME", "D", "plain talk, untagged", false)}, Complete: true}
	waiting := func(id, from, preview string) any {
		return Obj("requestId", id, "from", Obj("identityId", from, "name", from), "preview", preview, "preparedAtMs", Num(1))
	}
	inbox := &Window{Items: []any{waiting("q1", "A", "which branch?"), waiting("q2", "A", "approve the plan?"), waiting("q3", "X", "from someone off the board")}}
	applyRequests(document, "product", "ME", room, inbox)
	want := `{"squad":{"name":"product","lead":{"id":"L","name":"sol","annotation":null,"waitingOnYou":[]}},"sections":[{"title":null,"rows":[{"id":"A","name":"auth-fix","annotation":{"requestId":"r3","to":"sol","text":"newest note"},"waitingOnYou":[{"requestId":"q1","preview":"which branch?","preparedAtMs":1},{"requestId":"q2","preview":"approve the plan?","preparedAtMs":1}]},{"id":"D","name":"docs","annotation":null,"waitingOnYou":[]}]}],"olderRequestsNotShown":true}`
	if got := Encode(document); got != want {
		t.Fatal(got)
	}
}
