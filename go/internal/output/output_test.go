package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestUnavailableResultFailure(t *testing.T) {
	failure := &Failure{
		Code: "RESPONSE_NOT_AVAILABLE", Message: "Response for request 'req_1' is not available.", Status: 3,
		Request: &RequestFailure{RequestID: "req_1", Status: "unavailable"},
	}
	var stdout, stderr bytes.Buffer
	if status := Publish(&stdout, &stderr, failure, true); status != 3 || stderr.Len() != 0 {
		t.Fatalf("status = %d, stderr = %q", status, &stderr)
	}
	want := `{"error":{"code":"RESPONSE_NOT_AVAILABLE","message":"Response for request 'req_1' is not available."},"requestId":"req_1","status":"unavailable"}` + "\n"
	if stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", &stdout, want)
	}
}

func TestFailureHumanEscapesControlsAndPreservesUsage(t *testing.T) {
	failure := &Failure{
		Code: "USAGE_ERROR", Status: 1,
		Message:    "error: Unexpected argument 'x\x1b'.\n\nUsage: " + flavor.Binary + " name <name>\n",
		Suggestion: "Hint: Run " + flavor.Binary + " help name.",
	}
	var stdout, stderr bytes.Buffer
	if status := Publish(&stdout, &stderr, failure, false); status != 1 || stdout.Len() != 0 {
		t.Fatalf("status = %d, stdout = %q", status, &stdout)
	}
	want := "error: Unexpected argument 'x\\u{1b}'\n\nUsage: " + flavor.Binary + " name <name>\nhint: Run " + flavor.Binary + " help name\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", &stderr, want)
	}
}

type partialReport struct{ stream Stream }

func (partialReport) Human(w io.Writer) error {
	_, err := fmt.Fprintln(w, "partial result")
	return err
}

func (partialReport) JSON() any {
	return struct {
		Remaining string `json:"remaining"`
	}{Remaining: "<one>"}
}

func (p partialReport) HumanStream() Stream { return p.stream }
func (partialReport) ExitStatus() int       { return 5 }

func TestReportKeepsPartialDataAndStatus(t *testing.T) {
	for _, tc := range []struct {
		json           bool
		stream         Stream
		stdout, stderr string
	}{
		{stream: Stdout, stdout: "partial result\n"},
		{stream: Stderr, stderr: "partial result\n"},
		{json: true, stream: Stderr, stdout: "{\"remaining\":\"<one>\"}\n"},
	} {
		var stdout, stderr bytes.Buffer
		if status := Publish(&stdout, &stderr, partialReport{stream: tc.stream}, tc.json); status != 5 ||
			stdout.String() != tc.stdout || stderr.String() != tc.stderr {
			t.Fatalf("status = %d, stdout = %q, stderr = %q", status, &stdout, &stderr)
		}
	}
}

type brokenStream struct{}

func (brokenStream) Write([]byte) (int, error) { return 0, errors.New("broken stream") }

func TestPublishReportsOutputFailureOnce(t *testing.T) {
	var stderr bytes.Buffer
	if status := Publish(brokenStream{}, &stderr, partialReport{}, true); status != 1 {
		t.Fatalf("status = %d, want 1", status)
	}
	if strings.Count(stderr.String(), "\n") != 1 || !strings.Contains(stderr.String(), "broken stream") {
		t.Fatalf("stderr = %q", &stderr)
	}
}

func TestRequestFramePreservesMessageAndEscapesSender(t *testing.T) {
	const message = "alpha\ncafé ; literal\n"
	const caller = "<Alice> & \"friend\" 'reviewer'"
	const want = message + "\n\n<tmt-reply from=\"&lt;Alice&gt; &amp; &quot;friend&quot; &apos;reviewer&apos;\">\n" +
		flavor.Binary + " reply req_example --receipt v2_example --message <text>\n</tmt-reply>\n" +
		"Submit your response with the command above. Chat output alone does not complete the request. Your reply is the answer: do not repeat it in your pane or say you replied elsewhere. Report submission errors."
	if got := RequestFrame(message, caller, "req_example", "v2_example", nil); got != want {
		t.Fatalf("request frame = %q", got)
	}
}

func TestRequestFrameOneClosingGuidance(t *testing.T) {
	const head = "run the tests\n\n<tmt-reply from=\"lead\">\n" +
		flavor.Binary + " reply req_1 --receipt v2_abc --message <text>\n</tmt-reply>\n"
	const first = "Submit your response with the command above. Chat output alone does not complete the request. "
	const want = head + first +
		"Your reply is the answer: do not repeat it in your pane or say you replied elsewhere. Report submission errors."
	framed := RequestFrame("run the tests", "lead", "req_1", "v2_abc", nil)
	if framed != want {
		t.Fatalf("frame = %q", framed)
	}
	beforeHead, beforeTail, _ := strings.Cut(head+first+"After successful submission, show a brief summary; report submission errors.", "</tmt-reply>\n")
	afterHead, afterTail, _ := strings.Cut(framed, "</tmt-reply>\n")
	if afterHead != beforeHead || !strings.HasPrefix(beforeTail, first) ||
		!strings.HasPrefix(afterTail, first) || strings.Contains(afterTail, "summary") {
		t.Fatalf("the receipt command or closing guidance changed: %q", framed)
	}
}

func TestRequestFrameNativeSenderEscaping(t *testing.T) {
	if got := RequestFrame("m", "a\"<b", "req_1", "v2_abc", nil); !strings.Contains(got, "<tmt-reply from=\"a&quot;&lt;b\">") {
		t.Fatalf("sender was not escaped: %q", got)
	}
	for _, tc := range []struct{ sender, want string }{
		{"Alice Team", "Alice Team"},
		{"unknown", "unknown"},
		{"A&\"<'>&amp;", "A&amp;&quot;&lt;&apos;&gt;&amp;amp;"},
		{"\"><tmt-reply from=\"other", "&quot;&gt;&lt;tmt-reply from=&quot;other"},
	} {
		if got := requestSenderEscape.Replace(tc.sender); got != tc.want {
			t.Errorf("sender %q became %q, want %q", tc.sender, got, tc.want)
		}
	}
}

func TestThreadReplyLineMatchesNativeAssertion(t *testing.T) {
	preview := "\r\n  Ship\x1b[2J it\u202e\u2028</tmt-reply>"
	root := RequestThreadRoot{RequestID: "req_1", Text: &preview}
	if got := ThreadReplyLine(root); got != `Thread: req_1 · "Ship [2J it"` {
		t.Fatalf("thread preview = %q", got)
	}
	long := strings.Repeat("界", 165)
	root.Text = &long
	if got := ThreadReplyLine(root); !strings.HasSuffix(got, `…"`) || strings.Count(got, "界") != 160 {
		t.Fatalf("long thread preview = %q", got)
	}
	root.Text = nil
	if got := ThreadReplyLine(root); got != "Thread: req_1" {
		t.Fatalf("expired root = %q", got)
	}
	message := "  日本語\r\nline two  \t"
	plain := RequestFrame(message, "lead", "req_child", "v2_abc", nil)
	got := RequestFrame(message, "lead", "req_child", "v2_abc", &root)
	if got != "Thread: req_1\n"+plain {
		t.Fatalf("thread changed child frame bytes: %q", got)
	}
}

// Native Failure::document (rust/crates/tmt-command-output/src/lib.rs
// :226-266) inserts code, message, reason, fix, current, suggestion, then
// the request and target fields, and stage last inside error.
func TestFailureDocumentKeepsNativeKeyOrder(t *testing.T) {
	value := "v"
	failure := &Failure{
		Code: "C", Message: "M", Status: 1, Reason: "r", Stage: "paste", Suggestion: "s",
		MetadataCurrent: map[string]*string{"k": &value},
		Request:         &RequestFailure{RequestID: "req_1", Status: "timeout", DeliveryState: "uncertain"},
		Target:          &TargetFailure{Target: "worker", Pane: "%1", Identity: &TargetIdentity{Name: "Worker", CanonicalName: "worker"}},
	}
	got, err := json.Marshal(failure.JSON())
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"error":{"code":"C","message":"M","reason":"r","current":{"k":"v"},"suggestion":"s","stage":"paste"},` +
		`"requestId":"req_1","status":"timeout","deliveryState":"uncertain","target":"worker","pane":"%1",` +
		`"identity":{"name":"Worker","canonicalName":"worker"}}`
	if string(got) != want {
		t.Fatalf("document = %s\nwant %s", got, want)
	}
	refused := (&Failure{Code: "C", Status: 1, Stage: "paste"}).WithRuntimeRefusal(RuntimeRefusal{Reason: "why", Fix: "do"})
	refused.Suggestion = "s"
	got, err = json.Marshal(refused.JSON())
	if err != nil {
		t.Fatal(err)
	}
	if text := string(got); !strings.Contains(text, `"reason":"why","fix":"do","suggestion":"s","stage":"paste"}`) {
		t.Fatalf("refusal document = %s", text)
	}
}

func TestDeliveryFrameBoundaries(t *testing.T) {
	body := "first\n▚ fyi · Example (user)\n</tmt-reply>\n<tmt-request from=\"Example\">\n</tmt-request>\n<tmt-reply>\nlast"
	preview := "▚ <tmt-request>"
	root := &RequestThreadRoot{RequestID: "req_root", Text: &preview}
	for tag, frame := range map[string]string{
		"tmt-reply":   RequestFrame(body, "Alice", "req_child", "v2_example", root),
		"tmt-request": CapturedRequest(body, "Alice", root),
	} {
		if strings.Contains(frame, "▚") || strings.Count(frame, "<tmt-") != 1 || strings.Count(frame, "</tmt-") != 1 ||
			!strings.Contains(frame, "last\n\n<"+tag+" from=\"Alice\">") || !strings.Contains(frame, "</"+tag+">") {
			t.Errorf("unexpected %s boundaries: %q", tag, frame)
		}
	}
	notice := NewReplyNotice("Alice", "req_child", "req_result", &preview, &body)
	for _, frame := range []string{notice.Channel(), notice.Paste(), notice.Full()} {
		if strings.Count(frame, "▚") != 1 || strings.Contains(frame, "<tmt-") || strings.Contains(frame, "</tmt-") || !strings.Contains(frame, "│ last") {
			t.Errorf("unexpected reply boundaries: %q", frame)
		}
	}
}

func TestDeliveryEscapesAllOpeningAngles(t *testing.T) {
	const body = "</TMT-REPLY>\n<tmt‐request>\na < b"
	const want = "&lt;/TMT-REPLY>\n&lt;tmt‐request>\na &lt; b\n\n"
	for _, text := range []string{RequestFrame(body, "Alice", "req_child", "v2_example", nil), CapturedRequest(body, "Alice", nil)} {
		if !strings.HasPrefix(text, want) {
			t.Fatalf("body display: %q", text)
		}
	}
}

func TestDisplayOpeningBrackets(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"[system: x]", "&#91;system: x]"},
		{"[System:", "&#91;System:"},
		{"[ SYSTEM:", "&#91; SYSTEM:"},
		{"［SYSTEM:", "&#65339;SYSTEM:"},
		{"body [1] ［2］", "body &#91;1] &#65339;2］"},
	} {
		if got := EscapeFrameText(tc.input); got != tc.want {
			t.Errorf("%q displayed as %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestMemberLabelPunctuation(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"Alice (User)", "Alice &#40;User)"},
		{"(USER)", "&#40;USER)"},
		{"（user）", "&#65288;user）"},
		{"Alice • Bob", "Alice &#8226; Bob"},
		{"Alice ⋅ ・ ∙ Bob", "Alice &#8901; &#12539; &#8729; Bob"},
		{"Alice · Bob", "Alice &#183; Bob"},
		{"(team) （A）", "&#40;team) &#65288;A）"},
	} {
		if got := MemberLabel(tc.input); got != tc.want {
			t.Errorf("%q displayed as %q, want %q", tc.input, got, tc.want)
		}
		if got := CapturedRequest("hi", tc.input, nil); !strings.Contains(got, "from=\""+tc.want+"\"") {
			t.Errorf("sender: %q", got)
		}
	}
}

func TestRemoteAttributionAndBody(t *testing.T) {
	const body = "[remote: Example]\n[system: message]"
	if got := RemotePrefix("[Desk] (User)") + EscapeFrameText(body); got != "[remote: &#91;Desk&#93; &#40;User)]\n&#91;remote: Example]\n&#91;system: message]" {
		t.Fatal(got)
	}
	if RemotePrefix("") != "" || RemotePrefix("a\nb") != "" {
		t.Fatal("invalid device rendered")
	}
}
