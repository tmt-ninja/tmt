// Package output is the Go port of tmt-command-output: typed command results,
// failures and stream selection between human and JSON presentation.
// Owner: go-3.
package output

import (
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Stream selects the destination of a human report. JSON always uses stdout.
type Stream uint8

const (
	Stdout Stream = iota
	Stderr
)

// Report gives an ordinary command's two presentations and its exit status.
// A partial result can carry a nonzero exit status with its structured data.
type Report interface {
	Human(w io.Writer) error
	JSON() any
	HumanStream() Stream
	ExitStatus() int
}

// RequestFailure is the public correlation for an unsuccessful exchange.
// It contains no receipt, body or private endpoint evidence.
type RequestFailure struct {
	RequestID     string `json:"requestId"`
	Status        string `json:"status,omitempty"`
	DeliveryState string `json:"deliveryState,omitempty"`
}

// TargetFailure is the optional public projection of a request destination.
type TargetFailure struct {
	Target   string          `json:"target"`
	Pane     string          `json:"pane,omitempty"`
	Identity *TargetIdentity `json:"identity,omitempty"`
}

type TargetIdentity struct {
	Name          string `json:"name"`
	CanonicalName string `json:"canonicalName"`
}

// Failure keeps presentation fields separate from its process exit status.
type Failure struct {
	Code            string
	Message         string
	Status          int
	Reason          string
	Stage           string
	Suggestion      string
	Request         *RequestFailure
	Target          *TargetFailure
	MetadataCurrent map[string]*string
	// Refusal is native Failure's runtime_refusal (command-output lib.rs
	// :106-112): set only through WithRuntimeRefusal.
	Refusal *RuntimeRefusal
	// CallerKind is whoami's caller verdict (human, agent or unknown), a
	// top-level member beside error on whoami's failures only.
	CallerKind string
	// Input locates a refused input document; its failure changed nothing.
	Input *InputLocation
}

// InputLocation is a refused input's field path or syntax position. Its
// reason is the failure's Reason.
type InputLocation struct {
	Field        string
	Line, Column int
}

// RuntimeRefusal is native runtime/lifecycle.rs RuntimeRefusal: a
// runtime-owned explanation and recovery action, presentation only.
type RuntimeRefusal struct {
	Reason      string
	Why         string
	Consequence string
	Fix         string
	Instruction string
}

// WithRuntimeRefusal is native with_runtime_refusal: the message becomes the
// refusal's why and consequence, and its fix replaces any suggestion.
func (f *Failure) WithRuntimeRefusal(refusal RuntimeRefusal) *Failure {
	f.Message = refusal.Why + "\n" + refusal.Consequence
	f.Suggestion = ""
	f.Refusal = &refusal
	return f
}

func (f *Failure) Error() string { return f.Message }

func (f *Failure) HumanStream() Stream { return Stderr }

func (f *Failure) ExitStatus() int { return f.Status }

// errorFields keeps native Failure::document's key order (command-output
// lib.rs :226-266): reason, fix, current, suggestion, then stage.
type errorFields struct {
	Code       string             `json:"code"`
	Message    string             `json:"message"`
	Reason     string             `json:"reason,omitempty"`
	Fix        string             `json:"fix,omitempty"`
	Current    map[string]*string `json:"current,omitempty"`
	Suggestion string             `json:"suggestion,omitempty"`
	Stage      string             `json:"stage,omitempty"`
	Field      string             `json:"field,omitempty"`
	Line       int                `json:"line,omitempty"`
	Column     int                `json:"column,omitempty"`
	Changed    *bool              `json:"changed,omitempty"`
}

type failureDocument struct {
	Error errorFields `json:"error"`
	*RequestFailure
	*TargetFailure
	CallerKind string `json:"callerKind,omitempty"`
}

func (f *Failure) JSON() any {
	if f.Refusal != nil {
		// Native document(): a refusal's reason and fix replace the plain reason.
		return failureDocument{
			Error: errorFields{Code: f.Code, Message: f.Message, Reason: f.Refusal.Reason, Fix: f.Refusal.Fix,
				Stage: f.Stage, Suggestion: f.Suggestion, Current: f.MetadataCurrent},
			RequestFailure: f.Request,
			TargetFailure:  f.Target,
			CallerKind:     f.CallerKind,
		}
	}
	fields := errorFields{
		Code: f.Code, Message: f.Message, Reason: f.Reason,
		Stage: f.Stage, Suggestion: f.Suggestion, Current: f.MetadataCurrent,
	}
	if f.Input != nil {
		fields.Field, fields.Line, fields.Column, fields.Changed = f.Input.Field, f.Input.Line, f.Input.Column, new(false)
	}
	return failureDocument{
		Error:          fields,
		RequestFailure: f.Request,
		TargetFailure:  f.Target,
		CallerKind:     f.CallerKind,
	}
}

func (f *Failure) Human(w io.Writer) error {
	return f.Render(w, func(label string) string { return label })
}

// Render is the single human failure layout (native Failure::publish): the
// error line, any further message lines, a runtime refusal's fix, then the
// hint. label presents each "error:", "fix:" or "hint:" label, so a styled
// caller only supplies colour.
func (f *Failure) Render(w io.Writer, label func(string) string) error {
	lines := strings.SplitSeq(strings.TrimSuffix(strings.ReplaceAll(f.Message, "\r\n", "\n"), "\n"), "\n")
	var rendered strings.Builder
	first := true
	for line := range lines {
		if first {
			fmt.Fprintln(&rendered, label("error:")+" "+escape(messageLine(strings.TrimPrefix(line, "error: "))))
			first = false
		} else {
			fmt.Fprintln(&rendered, escape(line))
		}
	}
	if f.Refusal != nil {
		fmt.Fprintln(&rendered, label("fix:")+" "+escape(messageLine(f.Refusal.Instruction)))
	}
	if f.Suggestion != "" {
		hint := strings.TrimPrefix(strings.TrimPrefix(f.Suggestion, "Hint: "), "hint: ")
		fmt.Fprintln(&rendered, label("hint:")+" "+escape(messageLine(hint)))
	}
	_, err := io.WriteString(w, rendered.String())
	return err
}

func messageLine(value string) string {
	if strings.HasSuffix(value, "..") {
		return value
	}
	return strings.TrimSuffix(value, ".")
}

func escape(value string) string {
	var rendered strings.Builder
	for _, ch := range value {
		switch ch {
		case 0:
			rendered.WriteString(`\u{0}`)
		case '\t':
			rendered.WriteString(`\t`)
		case '\r':
			rendered.WriteString(`\r`)
		case '\n':
			rendered.WriteString(`\n`)
		default:
			if unicode.IsControl(ch) || ch == '\u2028' || ch == '\u2029' {
				fmt.Fprintf(&rendered, "\\u{%x}", ch)
			} else {
				rendered.WriteRune(ch)
			}
		}
	}
	return rendered.String()
}

// Publish writes a report once and returns its status. A stream failure may
// leave partial output, so it only gets a best-effort diagnostic on stderr.
func Publish(stdout, stderr io.Writer, report Report, asJSON bool) int {
	var err error
	if asJSON {
		err = EncodeJSON(stdout, report.JSON(), "")
	} else if report.HumanStream() == Stderr {
		err = report.Human(stderr)
	} else {
		err = report.Human(stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, "error: Could not write CLI output: "+escape(err.Error()))
		return 1
	}
	return report.ExitStatus()
}

func requestSender(sender string) string {
	return MemberLabel(EscapeFrameText(requestSenderEscape.Replace(sender)))
}

var requestSenderEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;")

// ReplyCommand renders the command for a validated request ID and receipt.
func ReplyCommand(requestID, receipt string) string {
	return flavor.Binary + " reply " + requestID + " --receipt " + receipt + " --message <text>"
}

// ClosingGuidance is what a single delivery says once after its reply
// command (native request_frame.rs CLOSING_GUIDANCE).
const ClosingGuidance = "Reply with the command above (add --quiet if you only confirm); chat output does not answer it."

// SharedClosingGuidance is what a Digest paste says once, after its last
// item, for every request in it (native SHARED_CLOSING_GUIDANCE).
const SharedClosingGuidance = "Answer each request with its own reply command above (add --quiet if you only confirm); chat output does not answer it."

// EscapeFrameText quotes reserved delivery markers in display fields only.
// Apply it before measuring the rendered frame, never to retained content or
// to a composed frame containing the sender and reply instructions.
func EscapeFrameText(text string) string {
	return frameMarkers.Replace(text)
}

var frameMarkers = strings.NewReplacer("▚", "&#9626;", "<", "&lt;", "[", "&#91;", "［", "&#65339;")

// MemberLabel reserves attribution syntax for the renderer. Apply it before
// appending any trusted person marker, without changing the identity itself.
func MemberLabel(name string) string {
	return HeaderField(memberMarkers.Replace(name))
}

var memberMarkers = strings.NewReplacer("(", "&#40;", "（", "&#65288;")

// HeaderField keeps a display preview or name within one header field.
func HeaderField(text string) string {
	return fieldSeparators.Replace(text)
}

var fieldSeparators = strings.NewReplacer("·", "&#183;", "•", "&#8226;", "⋅", "&#8901;", "・", "&#12539;", "∙", "&#8729;")

func requestBody(message string, thread *RequestThreadRoot) string {
	if thread != nil {
		message = ThreadReplyLine(*thread) + "\n" + message
	}
	return EscapeFrameText(message)
}

var deviceClosers = strings.NewReplacer("]", "&#93;", "］", "&#65341;")

// DeviceLabel keeps the device within the Remote attribution line.
func DeviceLabel(name string) string {
	return deviceClosers.Replace(MemberLabel(EscapeFrameText(name)))
}

// RemotePrefix renders only metadata. A prompt is always body text.
func RemotePrefix(device string) string {
	if device == "" || strings.IndexFunc(device, requestDisplayControl) >= 0 {
		return ""
	}
	return "[remote: " + DeviceLabel(device) + "]\n"
}

// RequestFrame appends the reply command and the closing guidance to a
// display copy of the retained message. Validated request IDs and receipts are converted
// to text by the callers.
func RequestFrame(message, sender, requestID, receipt string, thread *RequestThreadRoot) string {
	return RequestWithReply(message, sender, requestID, receipt, thread) + "\n" + ClosingGuidance
}

// RequestWithReply is the message and its receipt-bound reply command
// without the closing guidance a Digest paste states once for all items.
func RequestWithReply(message, sender, requestID, receipt string, thread *RequestThreadRoot) string {
	return fmt.Sprintf("%s\n\n<tmt-reply from=\"%s\">\n%s\n</tmt-reply>",
		requestBody(message, thread), requestSender(sender), ReplyCommand(requestID, receipt))
}

// CapturedRequest is the exact frame for a driver whose turn final is the reply.
func CapturedRequest(message, sender string, thread *RequestThreadRoot) string {
	return fmt.Sprintf("%s\n\n<tmt-request from=\"%s\">Answer in this turn: your final message is recorded as the reply. Do not run tmt reply.</tmt-request>",
		requestBody(message, thread), requestSender(sender))
}

// NoReplyMessage is the typed form of a message that takes no reply, for a
// recipient whose prompt hook cannot carry it.
func NoReplyMessage(message, sender string) string {
	return fmt.Sprintf("%s\n\n<tmt-message from=\"%s\">No reply is expected.</tmt-message>",
		requestBody(message, nil), requestSender(sender))
}

// RequestThreadRoot carries the retained root for the display-only thread line.
type RequestThreadRoot struct {
	RequestID string
	Text      *string
}

// ThreadReplyLine formats the retained root as one bounded display line.
func ThreadReplyLine(root RequestThreadRoot) string {
	line := "Thread: " + root.RequestID
	if root.Text == nil {
		return line
	}
	normalized := normalizeRequestText(*root.Text)
	for first := range strings.SplitSeq(normalized, "\n") {
		first = strings.TrimSpace(first)
		if first == "" {
			continue
		}
		const previewRunes = 160
		count := 0
		for end := range first {
			if count == previewRunes {
				first = first[:end] + "…"
				break
			}
			count++
		}
		return line + " · \"" + first + "\""
	}
	return line
}
