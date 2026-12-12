package extobjects

import (
	"encoding/binary"
	"strconv"
	"strings"
)

// v3's neutral sealed-document wire. Fields remain opaque to the carrier;
// provider admission and cryptographic authority belong to the applications.
// The selected carrier version is 3; the frame schema version remains 1. The
// native crate derives this grammar with serde, so every structural refusal
// is ErrShape and the encoding is serde_json's compact form in declaration
// order, with nullable members always present.

// JSONObject is an admitted JSON object kept as its canonical compact text in
// member order (document fields, scopes). It carries no meaning here.
type JSONObject struct {
	text    string
	members int
}

// ParseJSONObject admits one JSON object as a frame body admits it and keeps
// its canonical text.
func ParseJSONObject(raw []byte) (JSONObject, error) {
	value, err := strictValue(raw, V3FrameBytes)
	if err != nil {
		return JSONObject{}, err
	}
	if value.kind != '{' {
		return JSONObject{}, ErrShape
	}
	return jsonObjectOf(value), nil
}

func jsonObjectOf(value *node) JSONObject {
	return JSONObject{text: string(appendSerde(nil, value)), members: len(value.members)}
}

// String is the canonical compact text.
func (o JSONObject) String() string { return o.text }

// Len is the number of members.
func (o JSONObject) Len() int { return o.members }

// SyncTarget names one document.
type SyncTarget struct{ Resource, ID string }

// SyncDocument is one sealed document.
type SyncDocument struct {
	Target SyncTarget
	Fields JSONObject
	Digest string
}

// StreamPosition is a cursor in one stream.
type StreamPosition struct {
	Stream string
	Seq    uint64
}

// SyncQuery is a stream query (Discovery false) or a discovery query.
type SyncQuery struct {
	Discovery    bool
	Resource     string
	Name         string // discovery only
	Scope        JSONObject
	Stream       string          // stream only
	Cursor       *StreamPosition // stream only
	Continuation *string         // discovery only
}

// SyncMutation is one whole-field mutation: create, put or delete; no
// staging, stamp or hidden retry.
type SyncMutation struct {
	Mode     MutationMode
	Document SyncDocument // create and put
	Target   SyncTarget   // delete
}

// MutationMode selects a SyncMutation.
type MutationMode uint8

const (
	MutationCreate MutationMode = iota + 1
	MutationPut
	MutationDelete
)

var mutationNames = [...]string{"", "create", "put", "delete"}

// Published is a publish outcome.
type Published uint8

const (
	PublishedConfirmed Published = iota + 1
	PublishedAlreadyPresent
	PublishedUnknown
)

var publishedNames = [...]string{"", "confirmed", "already-present", "unknown"}

// SyncInterest is one page interest; no stream, cursor, continuation or
// delivery position.
type SyncInterest struct {
	Resource string
	Scope    JSONObject
}

// SyncMethod is a sync RPC.
type SyncMethod uint8

const (
	SyncBind SyncMethod = iota + 1
	SyncRead
	SyncQueryMethod
	SyncSubscribe
	SyncCancel
	SyncPublish
)

var syncMethodNames = [...]string{"", "sync.bind", "sync.read", "sync.query", "sync.subscribe", "sync.cancel", "sync.publish"}

// SyncCall is one sync request's method and input; only the fields of its
// method are meaningful.
type SyncCall struct {
	Method            SyncMethod
	Project           string // bind
	Extension         string // bind
	DeclarationDigest string // bind
	Space             string // bind
	Binding           string // all but bind
	Target            SyncTarget
	Query             SyncQuery
	Interest          SyncInterest
	SubscriptionID    string // cancel
	Mutation          SyncMutation
}

// BoundContext is a bound space.
type BoundContext struct {
	ID, Project, Extension, DeclarationDigest, Space, UID string
}

// SyncCode is a sync error code.
type SyncCode uint8

const (
	SyncInvalid SyncCode = iota + 1
	SyncDenied
	SyncUnavailable
	SyncBudget
	SyncRate
)

var syncCodeNames = [...]string{"", "REMOTE_INPUT_INVALID", "REMOTE_SCOPE_DENIED", "REMOTE_STATE_UNAVAILABLE",
	"REMOTE_BUDGET_EXHAUSTED", "REMOTE_RATE_LIMITED"}

// SyncState refines an unavailable error.
type SyncState uint8

var syncStateNames = [...]string{"", "cancelled", "deadline", "catch-up-required", "conflict", "unsupported",
	"unenrolled", "expired", "sign-in-needed", "revoking"}

// SyncError is a sync failure. Budget errors carry both reset and retry
// times; only unavailable errors carry a state.
type SyncError struct {
	Code         SyncCode
	State        SyncState // 0 when absent
	ResetAtMs    *uint64
	RetryAfterMs *uint64
}

// SyncOutcome is one result's outcome; only the fields of its kind are
// meaningful.
type SyncOutcome struct {
	Kind         OutcomeKind
	Context      BoundContext    // binding
	Document     *SyncDocument   // read
	Documents    []SyncDocument  // stream, discovery
	Cursor       *StreamPosition // stream
	Continuation *string         // discovery
	Error        SyncError       // error
	ID           string          // subscribed, cancelled
	Status       Published       // published
}

// OutcomeKind selects a SyncOutcome.
type OutcomeKind uint8

const (
	OutcomeBinding OutcomeKind = iota + 1
	OutcomeRead
	OutcomeStream
	OutcomeDiscovery
	OutcomeError
	OutcomeSubscribed
	OutcomeCancelled
	OutcomePublished
)

var outcomeNames = [...]string{"", "binding", "read", "stream", "discovery", "error", "subscribed", "cancelled", "published"}

// SyncFrame is one sync request, result or interest notice; only the fields
// of its kind are meaningful.
type SyncFrame struct {
	Kind       SyncKind
	Version    uint8
	Generation string
	// RequestID of a request or result; the subscription of a notice.
	RequestID      string
	SubscriptionID string // notice
	Sequence       string // notice
	Call           SyncCall
	Method         SyncMethod // result
	Outcome        SyncOutcome
	// Terminal marks a terminal notice and NoticeError is its error; a notice
	// that is not terminal is changed.
	Terminal    bool
	NoticeError SyncError
}

// SyncKind selects a SyncFrame.
type SyncKind uint8

const (
	SyncRequestKind SyncKind = iota + 1
	SyncResultKind
	SyncNoticeKind
)

// GenerationID parses the frame's generation.
func (f *SyncFrame) GenerationID() (Uuid4, error) { return ParseUuid4(f.Generation) }

// Correlation parses the request id, or a notice's sequence.
func (f *SyncFrame) Correlation() (Counter, error) {
	if f.Kind == SyncNoticeKind {
		return ParseCounter(f.Sequence)
	}
	return ParseCounter(f.RequestID)
}

// FrameMethod is the request's method, a result's, or subscribe for a notice.
func (f *SyncFrame) FrameMethod() SyncMethod {
	switch f.Kind {
	case SyncRequestKind:
		return f.Call.Method
	case SyncResultKind:
		return f.Method
	}
	return SyncSubscribe
}

func (f *SyncFrame) documents() []*SyncDocument {
	switch {
	case f.Kind == SyncRequestKind && f.Call.Method == SyncPublish &&
		(f.Call.Mutation.Mode == MutationCreate || f.Call.Mutation.Mode == MutationPut):
		return []*SyncDocument{&f.Call.Mutation.Document}
	case f.Kind == SyncResultKind && f.Outcome.Kind == OutcomeRead && f.Outcome.Document != nil:
		return []*SyncDocument{f.Outcome.Document}
	case f.Kind == SyncResultKind && (f.Outcome.Kind == OutcomeStream || f.Outcome.Kind == OutcomeDiscovery):
		docs := make([]*SyncDocument, len(f.Outcome.Documents))
		for i := range f.Outcome.Documents {
			docs[i] = &f.Outcome.Documents[i]
		}
		return docs
	}
	return nil
}

func syncID(value string, max int) error {
	if value == "" || len(value) > max {
		return ErrValue
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '+' || c == '-') {
			return ErrValue
		}
	}
	return nil
}

func continuationCheck(value *string) error {
	if value == nil {
		return nil
	}
	if *value == "" || len(*value) > SyncContinuationBytes {
		return ErrValue
	}
	for i := 0; i < len(*value); i++ {
		if (*value)[i] < 0x21 || (*value)[i] > 0x7e {
			return ErrValue
		}
	}
	return nil
}

func scopeCheck(scope JSONObject) error {
	if scope.members > 64 {
		return ErrLength
	}
	return nil
}

func (t SyncTarget) check() error {
	if err := syncID(t.Resource, 64); err != nil {
		return err
	}
	return syncID(t.ID, 256)
}

func (p StreamPosition) check() error {
	if err := syncID(p.Stream, 128); err != nil {
		return err
	}
	return require(p.Seq <= MaxSafeInteger)
}

func (d *SyncDocument) check() error {
	if err := d.Target.check(); err != nil {
		return err
	}
	if _, err := ParseSha256Hex(d.Digest); err != nil {
		return err
	}
	if d.Fields.members > 64 || len(d.Fields.text) > SyncDocumentBytes {
		return ErrLength
	}
	return nil
}

func (q SyncQuery) check() error {
	if !q.Discovery {
		if err := syncID(q.Resource, 64); err != nil {
			return err
		}
		if err := syncID(q.Stream, 128); err != nil {
			return err
		}
		if err := scopeCheck(q.Scope); err != nil {
			return err
		}
		if q.Cursor != nil {
			if err := q.Cursor.check(); err != nil {
				return err
			}
			return require(q.Cursor.Stream == q.Stream)
		}
		return nil
	}
	for _, check := range []func() error{
		func() error { return syncID(q.Resource, 64) },
		func() error { return syncID(q.Name, 64) },
		func() error { return require(q.Name != "stream") },
		func() error { return scopeCheck(q.Scope) },
		func() error { return continuationCheck(q.Continuation) },
	} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func (e SyncError) check() error {
	budget := e.Code == SyncBudget
	if budget != (e.ResetAtMs != nil && e.RetryAfterMs != nil) ||
		!budget && (e.ResetAtMs != nil || e.RetryAfterMs != nil) ||
		e.State != 0 && e.Code != SyncUnavailable {
		return ErrShape
	}
	return nil
}

func firstError(checks ...func() error) error {
	for _, check := range checks {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func uuidCheck(text string) func() error {
	return func() error { _, err := ParseUuid4(text); return err }
}
func counterCheck(text string) func() error {
	return func() error { _, err := ParseCounter(text); return err }
}
func shaCheck(text string) func() error {
	return func() error { _, err := ParseSha256Hex(text); return err }
}
func idCheck(text string, max int) func() error {
	return func() error { return syncID(text, max) }
}

func (f *SyncFrame) check() error {
	if f.Version != 1 {
		return ErrValue
	}
	if _, err := f.GenerationID(); err != nil {
		return err
	}
	if _, err := f.Correlation(); err != nil {
		return err
	}
	var err error
	switch f.Kind {
	case SyncRequestKind:
		c := f.Call
		switch c.Method {
		case SyncBind:
			err = firstError(idCheck(c.Project, 64), idCheck(c.Extension, 64), idCheck(c.Space, 128),
				shaCheck(c.DeclarationDigest))
		case SyncRead:
			err = firstError(uuidCheck(c.Binding), c.Target.check)
		case SyncQueryMethod:
			err = firstError(uuidCheck(c.Binding), c.Query.check)
		case SyncSubscribe:
			err = firstError(uuidCheck(c.Binding), idCheck(c.Interest.Resource, 64),
				func() error { return scopeCheck(c.Interest.Scope) })
		case SyncCancel:
			err = firstError(uuidCheck(c.Binding), counterCheck(c.SubscriptionID))
		case SyncPublish:
			check := c.Mutation.Document.check
			if c.Mutation.Mode == MutationDelete {
				check = c.Mutation.Target.check
			}
			err = firstError(uuidCheck(c.Binding), check)
		default:
			err = ErrShape
		}
	case SyncResultKind:
		o := f.Outcome
		allowed := o.Kind == OutcomeError ||
			f.Method == SyncBind && o.Kind == OutcomeBinding ||
			f.Method == SyncRead && o.Kind == OutcomeRead ||
			f.Method == SyncQueryMethod && (o.Kind == OutcomeStream || o.Kind == OutcomeDiscovery) ||
			f.Method == SyncSubscribe && o.Kind == OutcomeSubscribed ||
			f.Method == SyncCancel && o.Kind == OutcomeCancelled ||
			f.Method == SyncPublish && o.Kind == OutcomePublished
		if !allowed {
			return ErrShape
		}
		switch o.Kind {
		case OutcomeBinding:
			b := o.Context
			err = firstError(uuidCheck(b.ID), idCheck(b.Project, 64), idCheck(b.Extension, 64),
				idCheck(b.Space, 128), idCheck(b.UID, 128), shaCheck(b.DeclarationDigest))
		case OutcomeStream:
			if o.Cursor != nil {
				err = o.Cursor.check()
			}
		case OutcomeDiscovery:
			err = continuationCheck(o.Continuation)
		case OutcomeError:
			err = o.Error.check()
		case OutcomeSubscribed, OutcomeCancelled:
			err = counterCheck(o.ID)()
		}
	case SyncNoticeKind:
		err = counterCheck(f.SubscriptionID)()
		if err == nil && f.Terminal {
			err = f.NoticeError.check()
		}
	default:
		return ErrShape
	}
	if err != nil {
		return err
	}
	docs := f.documents()
	if len(docs) > SyncPageDocuments {
		return ErrLength
	}
	for _, doc := range docs {
		if err := doc.check(); err != nil {
			return err
		}
	}
	return nil
}

// SyncEncodedSize is the actual encoded body size, including all metadata and
// excluding the length prefix, of a frame that may be sent.
func SyncEncodedSize(f *SyncFrame) (int, error) {
	body, err := syncBody(f)
	return len(body), err
}

func syncBody(f *SyncFrame) ([]byte, error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	if !f.encodable() {
		return nil, ErrValue
	}
	body := writeSync(f)
	fields := 0
	for _, doc := range f.documents() {
		fields += len(doc.Fields.text)
	}
	if _, err := strictValue(body, V3FrameBytes); err != nil {
		return nil, err
	}
	if len(body)-fields > SyncMetadataBytes || len(body) > V3FrameBytes {
		return nil, ErrLength
	}
	return body, nil
}

// EncodeSync returns the length prefix and the canonical body.
func EncodeSync(f *SyncFrame) ([]byte, error) {
	body, err := syncBody(f)
	if err != nil {
		return nil, err
	}
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...), nil
}

// DecodeSync decodes one v3 body. The received spans of document fields are
// counted, so whitespace or escape spellings cannot turn a metadata-heavy
// input into a smaller admitted re-encoding.
func DecodeSync(body []byte) (*SyncFrame, error) {
	root, err := strictValue(body, V3FrameBytes)
	if err != nil {
		return nil, err
	}
	frame, ok := readSync(root)
	if !ok {
		return nil, ErrShape
	}
	if _, err := syncBody(frame); err != nil {
		return nil, err
	}
	payload := 0
	for _, fields := range receivedFields(root, frame) {
		if fields.span > SyncDocumentBytes {
			return nil, ErrLength
		}
		payload += fields.span
	}
	if len(body)-payload > SyncMetadataBytes {
		return nil, ErrLength
	}
	return frame, nil
}

func memberOf(n *node, name string) *node {
	for _, m := range n.members {
		if m.name == name {
			return m.val
		}
	}
	return nil
}

func receivedFields(root *node, f *SyncFrame) []*node {
	var docs []*node
	switch {
	case f.Kind == SyncRequestKind && f.Call.Method == SyncPublish && f.Call.Mutation.Mode != MutationDelete:
		docs = []*node{memberOf(memberOf(memberOf(memberOf(root, "call"), "input"), "mutation"), "document")}
	case f.Kind == SyncResultKind && f.Outcome.Kind == OutcomeRead && f.Outcome.Document != nil:
		docs = []*node{memberOf(memberOf(root, "outcome"), "document")}
	case f.Kind == SyncResultKind && (f.Outcome.Kind == OutcomeStream || f.Outcome.Kind == OutcomeDiscovery):
		docs = memberOf(memberOf(root, "outcome"), "documents").items
	}
	fields := make([]*node, len(docs))
	for i, doc := range docs {
		fields[i] = memberOf(doc, "fields")
	}
	return fields
}

// encodable refuses enum values outside their vocabulary, which serde could
// not have produced.
func (f *SyncFrame) encodable() bool {
	switch f.Kind {
	case SyncRequestKind:
		c := f.Call
		if c.Method == SyncPublish && (c.Mutation.Mode < MutationCreate || c.Mutation.Mode > MutationDelete) {
			return false
		}
	case SyncResultKind:
		o := f.Outcome
		if o.Kind == OutcomeError && !o.Error.encodable() || o.Kind == OutcomePublished && (o.Status < PublishedConfirmed || o.Status > PublishedUnknown) {
			return false
		}
	case SyncNoticeKind:
		return !f.Terminal || f.NoticeError.encodable()
	}
	return true
}

func (e SyncError) encodable() bool {
	return e.Code >= SyncInvalid && e.Code <= SyncRate && int(e.State) < len(syncStateNames)
}

// appendSerde writes an admitted value as serde_json's compact writer does:
// members in order, numbers as their token text, strings with serde's
// escapes.
func appendSerde(out []byte, n *node) []byte {
	switch n.kind {
	case '{':
		out = append(out, '{')
		for i, m := range n.members {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendSerdeString(out, m.name)
			out = append(out, ':')
			out = appendSerde(out, m.val)
		}
		return append(out, '}')
	case '[':
		out = append(out, '[')
		for i, item := range n.items {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendSerde(out, item)
		}
		return append(out, ']')
	case '"':
		return appendSerdeString(out, n.text)
	}
	return append(out, n.text...)
}

func appendSerdeString(out []byte, s string) []byte {
	const hexDigits = "0123456789abcdef"
	out = append(out, '"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"':
			out = append(out, '\\', '"')
		case '\\':
			out = append(out, '\\', '\\')
		case '\b':
			out = append(out, '\\', 'b')
		case '\f':
			out = append(out, '\\', 'f')
		case '\n':
			out = append(out, '\\', 'n')
		case '\r':
			out = append(out, '\\', 'r')
		case '\t':
			out = append(out, '\\', 't')
		default:
			if c < 0x20 {
				out = append(out, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xf])
			} else {
				out = append(out, c)
			}
		}
	}
	return append(out, '"')
}

type serdeWriter struct{ b []byte }

func (w *serdeWriter) open() *serdeWriter { w.b = append(w.b, '{'); return w }
func (w *serdeWriter) close()             { w.b = append(w.b, '}') }
func (w *serdeWriter) key(name string) {
	if w.b[len(w.b)-1] != '{' {
		w.b = append(w.b, ',')
	}
	w.b = appendSerdeString(w.b, name)
	w.b = append(w.b, ':')
}
func (w *serdeWriter) str(name, value string) { w.key(name); w.b = appendSerdeString(w.b, value) }
func (w *serdeWriter) num(name string, value uint64) {
	w.key(name)
	w.b = strconv.AppendUint(w.b, value, 10)
}
func (w *serdeWriter) raw(name, value string) { w.key(name); w.b = append(w.b, value...) }
func (w *serdeWriter) optStr(name string, value *string) {
	if value == nil {
		w.raw(name, "null")
	} else {
		w.str(name, *value)
	}
}
func (w *serdeWriter) optNum(name string, value *uint64) {
	if value == nil {
		w.raw(name, "null")
	} else {
		w.num(name, *value)
	}
}

func (w *serdeWriter) target(name string, t SyncTarget) {
	w.key(name)
	w.open().str("resource", t.Resource)
	w.str("id", t.ID)
	w.close()
}

func (w *serdeWriter) document(d SyncDocument) {
	w.open().target("target", d.Target)
	w.raw("fields", d.Fields.text)
	w.str("digest", d.Digest)
	w.close()
}

func (w *serdeWriter) position(name string, p *StreamPosition) {
	if p == nil {
		w.raw(name, "null")
		return
	}
	w.key(name)
	w.open().str("stream", p.Stream)
	w.num("seq", p.Seq)
	w.close()
}

func (w *serdeWriter) syncError(name string, e SyncError) {
	w.key(name)
	w.open().str("code", syncCodeNames[e.Code])
	if e.State == 0 {
		w.raw("state", "null")
	} else {
		w.str("state", syncStateNames[e.State])
	}
	w.optNum("resetAtMs", e.ResetAtMs)
	w.optNum("retryAfterMs", e.RetryAfterMs)
	w.close()
}

func (w *serdeWriter) documents(name string, docs []SyncDocument) {
	w.key(name)
	w.b = append(w.b, '[')
	for i, d := range docs {
		if i > 0 {
			w.b = append(w.b, ',')
		}
		w.document(d)
	}
	w.b = append(w.b, ']')
}

func writeSync(f *SyncFrame) []byte {
	w := &serdeWriter{}
	w.open()
	switch f.Kind {
	case SyncRequestKind:
		w.str("kind", "sync-request")
		w.num("version", uint64(f.Version))
		w.str("generation", f.Generation)
		w.str("requestId", f.RequestID)
		w.key("call")
		writeCallSync(w, f.Call)
	case SyncResultKind:
		w.str("kind", "sync-result")
		w.num("version", uint64(f.Version))
		w.str("generation", f.Generation)
		w.str("requestId", f.RequestID)
		w.str("method", syncMethodNames[f.Method])
		w.key("outcome")
		writeOutcome(w, f.Outcome)
	case SyncNoticeKind:
		w.str("kind", "sync-notice")
		w.num("version", uint64(f.Version))
		w.str("generation", f.Generation)
		w.str("subscriptionId", f.SubscriptionID)
		w.str("sequence", f.Sequence)
		w.key("notice")
		w.open()
		if f.Terminal {
			w.str("notice", "terminal")
			w.syncError("error", f.NoticeError)
		} else {
			w.str("notice", "changed")
		}
		w.close()
	}
	w.close()
	return w.b
}

func writeCallSync(w *serdeWriter, c SyncCall) {
	w.open().str("method", syncMethodNames[c.Method])
	w.key("input")
	w.open()
	switch c.Method {
	case SyncBind:
		w.str("project", c.Project)
		w.str("extension", c.Extension)
		w.str("declarationDigest", c.DeclarationDigest)
		w.str("space", c.Space)
	case SyncRead:
		w.str("binding", c.Binding)
		w.target("target", c.Target)
	case SyncQueryMethod:
		w.str("binding", c.Binding)
		w.key("query")
		q := c.Query
		w.open()
		if q.Discovery {
			w.str("shape", "discovery")
			w.str("resource", q.Resource)
			w.str("name", q.Name)
			w.raw("scope", q.Scope.text)
			w.optStr("continuation", q.Continuation)
		} else {
			w.str("shape", "stream")
			w.str("resource", q.Resource)
			w.raw("scope", q.Scope.text)
			w.str("stream", q.Stream)
			w.position("cursor", q.Cursor)
		}
		w.close()
	case SyncSubscribe:
		w.str("binding", c.Binding)
		w.key("interest")
		w.open().str("resource", c.Interest.Resource)
		w.raw("scope", c.Interest.Scope.text)
		w.close()
	case SyncCancel:
		w.str("binding", c.Binding)
		w.str("subscriptionId", c.SubscriptionID)
	case SyncPublish:
		w.str("binding", c.Binding)
		w.key("mutation")
		w.open().str("mode", mutationNames[c.Mutation.Mode])
		if c.Mutation.Mode == MutationDelete {
			w.target("target", c.Mutation.Target)
		} else {
			w.key("document")
			w.document(c.Mutation.Document)
		}
		w.close()
	}
	w.close()
	w.close()
}

func writeOutcome(w *serdeWriter, o SyncOutcome) {
	w.open().str("result", outcomeNames[o.Kind])
	switch o.Kind {
	case OutcomeBinding:
		c := o.Context
		w.key("context")
		w.open().str("id", c.ID)
		w.str("project", c.Project)
		w.str("extension", c.Extension)
		w.str("declarationDigest", c.DeclarationDigest)
		w.str("space", c.Space)
		w.str("uid", c.UID)
		w.close()
	case OutcomeRead:
		w.key("document")
		if o.Document == nil {
			w.b = append(w.b, "null"...)
		} else {
			w.document(*o.Document)
		}
	case OutcomeStream:
		w.documents("documents", o.Documents)
		w.position("cursor", o.Cursor)
	case OutcomeDiscovery:
		w.documents("documents", o.Documents)
		w.optStr("continuation", o.Continuation)
	case OutcomeError:
		w.syncError("error", o.Error)
	case OutcomeSubscribed, OutcomeCancelled:
		w.str("id", o.ID)
	case OutcomePublished:
		w.str("status", publishedNames[o.Status])
	}
	w.close()
}

// The serde-derived reader: exact members (deny_unknown_fields), nullable
// members present, tags first-class. Any structural miss is ErrShape.

type serdeReader struct{ ok bool }

func (r *serdeReader) fields(n *node, names ...string) map[string]*node {
	if !r.ok || n == nil || n.kind != '{' || len(n.members) != len(names) {
		r.ok = false
		return nil
	}
	out := make(map[string]*node, len(names))
	for _, m := range n.members {
		out[m.name] = m.val
	}
	for _, name := range names {
		if out[name] == nil {
			r.ok = false
			return nil
		}
	}
	return out
}

func (r *serdeReader) str(n *node) string {
	if !r.ok || n == nil || n.kind != '"' {
		r.ok = false
		return ""
	}
	return n.text
}

func (r *serdeReader) optStr(n *node) *string {
	if r.ok && n != nil && n.kind == 'n' {
		return nil
	}
	s := r.str(n)
	return &s
}

func (r *serdeReader) num(n *node, max uint64) uint64 {
	if !r.ok || n == nil || n.kind != '0' {
		r.ok = false
		return 0
	}
	v, err := strconv.ParseUint(n.text, 10, 64)
	if err != nil || v > max {
		r.ok = false
	}
	return v
}

func (r *serdeReader) optNum(n *node) *uint64 {
	if r.ok && n != nil && n.kind == 'n' {
		return nil
	}
	v := r.num(n, ^uint64(0))
	return &v
}

func (r *serdeReader) word(n *node, words []string) uint8 {
	text := r.str(n)
	for i, w := range words {
		if i > 0 && w == text {
			return uint8(i)
		}
	}
	r.ok = false
	return 0
}

func (r *serdeReader) object(n *node) JSONObject {
	if !r.ok || n == nil || n.kind != '{' {
		r.ok = false
		return JSONObject{}
	}
	return jsonObjectOf(n)
}

// tagged reads an internally tagged object: its tag and the remaining members.
func (r *serdeReader) tagged(n *node, tag string) (string, *node) {
	if !r.ok || n == nil || n.kind != '{' {
		r.ok = false
		return "", nil
	}
	rest := &node{kind: '{'}
	value := ""
	found := false
	for _, m := range n.members {
		if m.name == tag && !found {
			found = true
			value = r.str(m.val)
			continue
		}
		rest.members = append(rest.members, m)
	}
	if !found {
		r.ok = false
	}
	return value, rest
}

func (r *serdeReader) target(n *node) SyncTarget {
	f := r.fields(n, "resource", "id")
	if f == nil {
		return SyncTarget{}
	}
	return SyncTarget{Resource: r.str(f["resource"]), ID: r.str(f["id"])}
}

func (r *serdeReader) document(n *node) SyncDocument {
	f := r.fields(n, "target", "fields", "digest")
	if f == nil {
		return SyncDocument{}
	}
	return SyncDocument{Target: r.target(f["target"]), Fields: r.object(f["fields"]), Digest: r.str(f["digest"])}
}

func (r *serdeReader) position(n *node) *StreamPosition {
	if r.ok && n != nil && n.kind == 'n' {
		return nil
	}
	f := r.fields(n, "stream", "seq")
	if f == nil {
		return nil
	}
	return &StreamPosition{Stream: r.str(f["stream"]), Seq: r.num(f["seq"], ^uint64(0))}
}

func (r *serdeReader) syncError(n *node) SyncError {
	f := r.fields(n, "code", "state", "resetAtMs", "retryAfterMs")
	if f == nil {
		return SyncError{}
	}
	e := SyncError{Code: SyncCode(r.word(f["code"], syncCodeNames[:]))}
	if f["state"].kind != 'n' {
		e.State = SyncState(r.word(f["state"], syncStateNames[:]))
	}
	e.ResetAtMs = r.optNum(f["resetAtMs"])
	e.RetryAfterMs = r.optNum(f["retryAfterMs"])
	return e
}

func (r *serdeReader) documents(n *node) []SyncDocument {
	if !r.ok || n == nil || n.kind != '[' {
		r.ok = false
		return nil
	}
	docs := make([]SyncDocument, len(n.items))
	for i, item := range n.items {
		docs[i] = r.document(item)
	}
	return docs
}

func readSync(root *node) (*SyncFrame, bool) {
	r := &serdeReader{ok: true}
	kind, rest := r.tagged(root, "kind")
	f := &SyncFrame{}
	switch kind {
	case "sync-request":
		m := r.fields(rest, "version", "generation", "requestId", "call")
		if m == nil {
			return nil, false
		}
		f.Kind = SyncRequestKind
		f.Version = uint8(r.num(m["version"], 255))
		f.Generation, f.RequestID = r.str(m["generation"]), r.str(m["requestId"])
		f.Call = r.call(m["call"])
	case "sync-result":
		m := r.fields(rest, "version", "generation", "requestId", "method", "outcome")
		if m == nil {
			return nil, false
		}
		f.Kind = SyncResultKind
		f.Version = uint8(r.num(m["version"], 255))
		f.Generation, f.RequestID = r.str(m["generation"]), r.str(m["requestId"])
		f.Method = SyncMethod(r.word(m["method"], syncMethodNames[:]))
		f.Outcome = r.outcome(m["outcome"])
	case "sync-notice":
		m := r.fields(rest, "version", "generation", "subscriptionId", "sequence", "notice")
		if m == nil {
			return nil, false
		}
		f.Kind = SyncNoticeKind
		f.Version = uint8(r.num(m["version"], 255))
		f.Generation = r.str(m["generation"])
		f.SubscriptionID, f.Sequence = r.str(m["subscriptionId"]), r.str(m["sequence"])
		notice, body := r.tagged(m["notice"], "notice")
		switch notice {
		case "changed":
			r.fields(body)
		case "terminal":
			f.Terminal = true
			if e := r.fields(body, "error"); e != nil {
				f.NoticeError = r.syncError(e["error"])
			}
		default:
			r.ok = false
		}
	default:
		return nil, false
	}
	return f, r.ok
}

func (r *serdeReader) call(n *node) SyncCall {
	m := r.fields(n, "method", "input")
	if m == nil {
		return SyncCall{}
	}
	c := SyncCall{Method: SyncMethod(r.word(m["method"], syncMethodNames[:]))}
	input := m["input"]
	switch c.Method {
	case SyncBind:
		if f := r.fields(input, "project", "extension", "declarationDigest", "space"); f != nil {
			c.Project, c.Extension = r.str(f["project"]), r.str(f["extension"])
			c.DeclarationDigest, c.Space = r.str(f["declarationDigest"]), r.str(f["space"])
		}
	case SyncRead:
		if f := r.fields(input, "binding", "target"); f != nil {
			c.Binding, c.Target = r.str(f["binding"]), r.target(f["target"])
		}
	case SyncQueryMethod:
		if f := r.fields(input, "binding", "query"); f != nil {
			c.Binding = r.str(f["binding"])
			shape, q := r.tagged(f["query"], "shape")
			switch shape {
			case "stream":
				if g := r.fields(q, "resource", "scope", "stream", "cursor"); g != nil {
					c.Query = SyncQuery{Resource: r.str(g["resource"]), Scope: r.object(g["scope"]),
						Stream: r.str(g["stream"]), Cursor: r.position(g["cursor"])}
				}
			case "discovery":
				if g := r.fields(q, "resource", "name", "scope", "continuation"); g != nil {
					c.Query = SyncQuery{Discovery: true, Resource: r.str(g["resource"]), Name: r.str(g["name"]),
						Scope: r.object(g["scope"]), Continuation: r.optStr(g["continuation"])}
				}
			default:
				r.ok = false
			}
		}
	case SyncSubscribe:
		if f := r.fields(input, "binding", "interest"); f != nil {
			c.Binding = r.str(f["binding"])
			if g := r.fields(f["interest"], "resource", "scope"); g != nil {
				c.Interest = SyncInterest{Resource: r.str(g["resource"]), Scope: r.object(g["scope"])}
			}
		}
	case SyncCancel:
		if f := r.fields(input, "binding", "subscriptionId"); f != nil {
			c.Binding, c.SubscriptionID = r.str(f["binding"]), r.str(f["subscriptionId"])
		}
	case SyncPublish:
		if f := r.fields(input, "binding", "mutation"); f != nil {
			c.Binding = r.str(f["binding"])
			mode, body := r.tagged(f["mutation"], "mode")
			switch mode {
			case "create", "put":
				c.Mutation.Mode = MutationCreate
				if mode == "put" {
					c.Mutation.Mode = MutationPut
				}
				if g := r.fields(body, "document"); g != nil {
					c.Mutation.Document = r.document(g["document"])
				}
			case "delete":
				c.Mutation.Mode = MutationDelete
				if g := r.fields(body, "target"); g != nil {
					c.Mutation.Target = r.target(g["target"])
				}
			default:
				r.ok = false
			}
		}
	}
	return c
}

func (r *serdeReader) outcome(n *node) SyncOutcome {
	kind, body := r.tagged(n, "result")
	o := SyncOutcome{}
	switch kind {
	case "binding":
		o.Kind = OutcomeBinding
		if f := r.fields(body, "context"); f != nil {
			if g := r.fields(f["context"], "id", "project", "extension", "declarationDigest", "space", "uid"); g != nil {
				o.Context = BoundContext{ID: r.str(g["id"]), Project: r.str(g["project"]), Extension: r.str(g["extension"]),
					DeclarationDigest: r.str(g["declarationDigest"]), Space: r.str(g["space"]), UID: r.str(g["uid"])}
			}
		}
	case "read":
		o.Kind = OutcomeRead
		if f := r.fields(body, "document"); f != nil && f["document"].kind != 'n' {
			doc := r.document(f["document"])
			o.Document = &doc
		}
	case "stream":
		o.Kind = OutcomeStream
		if f := r.fields(body, "documents", "cursor"); f != nil {
			o.Documents, o.Cursor = r.documents(f["documents"]), r.position(f["cursor"])
		}
	case "discovery":
		o.Kind = OutcomeDiscovery
		if f := r.fields(body, "documents", "continuation"); f != nil {
			o.Documents, o.Continuation = r.documents(f["documents"]), r.optStr(f["continuation"])
		}
	case "error":
		o.Kind = OutcomeError
		if f := r.fields(body, "error"); f != nil {
			o.Error = r.syncError(f["error"])
		}
	case "subscribed", "cancelled":
		o.Kind = OutcomeSubscribed
		if kind == "cancelled" {
			o.Kind = OutcomeCancelled
		}
		if f := r.fields(body, "id"); f != nil {
			o.ID = r.str(f["id"])
		}
	case "published":
		o.Kind = OutcomePublished
		if f := r.fields(body, "status"); f != nil {
			o.Status = Published(r.word(f["status"], publishedNames[:]))
		}
	default:
		r.ok = false
	}
	return o
}

// ChannelBody admits one received body of a v3-capable link and reports
// whether it is a sync frame (its kind starts with "sync-"); an object frame
// is decoded with Decode. The admission runs at the v3 bound.
func ChannelBody(body []byte) (sync bool, err error) {
	root, err := strictValue(body, V3FrameBytes)
	if err != nil {
		return false, err
	}
	kind := memberOf(root, "kind")
	return root.kind == '{' && kind != nil && kind.kind == '"' && strings.HasPrefix(kind.text, "sync-"), nil
}
