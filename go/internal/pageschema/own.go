package pageschema

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

const (
	commentBodyBytes     = 16 * 1024
	commentContextBytes  = 128
	commentContextPoints = 32
	maxSequence          = 9_007_199_254_740_991
	statusRecipients     = 1000
	editLockHolders      = 1000
	editLockBlocks       = 256
	maxThreads           = 1000
	askInputBytes        = 16 * 1024
	askMessageBytes      = 64 * 1024
	askReplyBytes        = 16 * 1024
	editSourceBytes      = 128 * 1024
	editHunkBytes        = 64 * 1024
	editHunks            = 64
)

// OwnRoots are a writer's discussion roots, in their projection order.
var OwnRoots = []string{"threads", "messages", "intents", "replies"}

// ValidateOwn admits an own projection: the four discussion roots, at most
// maxThreads threads, every record valid where it is, the edit-lock holder
// limit, and comment bodies within their size.
func ValidateOwn(roots map[string]any) error {
	if len(roots) != len(OwnRoots) {
		return ErrInvalid
	}
	for _, name := range OwnRoots {
		if _, ok := roots[name].(map[string]any); !ok {
			return ErrInvalid
		}
	}
	if len(roots["threads"].(map[string]any)) > maxThreads {
		return ErrInvalid
	}
	for _, root := range []string{"threads", "intents", "messages", "replies"} {
		for key, value := range roots[root].(map[string]any) {
			if ValidateOwnRecord(root, key, value) != nil {
				return ErrInvalid
			}
		}
	}
	locks := 0
	for key, value := range roots["messages"].(map[string]any) {
		if kindOf(value) == "edit-lock" {
			if _, ok := editLock("messages", key, value); !ok {
				return ErrInvalid
			}
			locks++
		}
		if message, ok := value.(map[string]any); ok {
			if body, found := message["body"]; found {
				text, ok := body.(string)
				if !ok || len(text) > commentBodyBytes {
					return ErrInvalid
				}
			}
		}
	}
	if locks > editLockHolders {
		return ErrInvalid
	}
	return nil
}

// ValidateOwnRecord checks one record of a typed kind where it is stored;
// a record of no typed kind is inert data.
func ValidateOwnRecord(root, key string, value any) error {
	valid := true
	switch kindOf(value) {
	case "thread-status", "thread-notification":
		valid = validStatusRecord(root, key, value)
	case "thread":
		valid = validThread(root, key, value)
	case "comment":
		valid = validComment(root, key, value)
	case "ask", "ask-state", "ask-reply":
		valid = validAskRecord(root, key, value)
	case "attachment-publication":
		raw, ok := marshalProjection(value)
		if ok {
			publication, err := pagemodel.ParseAttachmentPublication(raw)
			valid = err == nil && root == "intents" && key == publication.AttachmentID
		} else {
			valid = false
		}
	case "edit-result":
		valid = validEditResult(root, key, value)
	case "edit-request":
		valid = validEditRequest(root, key, value)
	case "edit-lock":
		_, valid = editLock(root, key, value)
	}
	if !valid {
		return ErrInvalid
	}
	return nil
}

// RetiredRecord is a retired proposal record: kept in the own document, never projected.
func RetiredRecord(root string, value any) bool {
	switch kindOf(value) {
	case "thread":
		return root == "threads" && has(value.(map[string]any), "proposal")
	case "proposal-decision":
		return root == "messages"
	}
	return false
}

// ProtectedOwnKinds are the immutable own record kinds; only an edit lock advances.
var ProtectedOwnKinds = []string{"thread", "comment", "thread-status", "thread-notification",
	"proposal-decision", "needs-you-handled", "attachment-publication", "edit-request",
	"edit-result", "edit-lock"}

// KnownOwnRecord reports a record whose kind this version reads. A record of
// another kind is kept as it is, and may hold what this version cannot see.
func KnownOwnRecord(value any) bool {
	kind := kindOf(value)
	return slices.Contains(ProtectedOwnKinds, kind) || kind == "ask" || kind == "ask-state" || kind == "ask-reply"
}

func kindOf(value any) string {
	object, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	kind, _ := object["kind"].(string)
	return kind
}

// scope is the common envelope of a discussion record.
func validScope(version uint8, space, page, epoch, sender, revision, name string) bool {
	_, epochOK := pagemodel.Decimal(epoch, false)
	_, revisionOK := pagemodel.Decimal(revision, false)
	return version == 1 && len(name) <= 128 && pagemodel.ValidSpaceID(space) &&
		pagemodel.ValidGeneratedID(page) && pagemodel.ValidGeneratedID(sender) && epochOK && revisionOK
}

func validTimestamp(at string) bool {
	n, ok := pagemodel.Decimal(at, true)
	return ok && n <= 8_640_000_000_000_000
}

var scopeFields = []string{"version", "kind", "spaceId", "pageId", "epoch", "senderDevice",
	"revision", "deleted", "deviceName", "at"}

// envelope reads the scope members of a typed record.
func envelope(m map[string]any) (kind, revision string, deleted, ok bool) {
	version, versionOK := u8Field(m["version"])
	text, textOK := texts(m, "kind", "spaceId", "pageId", "epoch", "senderDevice", "revision", "deviceName", "at")
	deleted, deletedOK := m["deleted"].(bool)
	if !versionOK || !textOK || !deletedOK ||
		!validScope(version, text[1], text[2], text[3], text[4], text[5], text[6]) || !validTimestamp(text[7]) {
		return "", "", false, false
	}
	return text[0], text[5], deleted, true
}

func quoteOf(value any) ([]string, bool) {
	m, ok := record(value, fieldsOf(required, "exact", "prefix", "suffix"))
	if !ok {
		return nil, false
	}
	return texts(m, "exact", "prefix", "suffix")
}

func validQuote(value any) bool {
	text, ok := quoteOf(value)
	return ok && validQuoteText(text)
}

func validQuoteText(text []string) bool {
	if text[0] == "" || len(text[0]) > commentBodyBytes {
		return false
	}
	for _, context := range text[1:] {
		if len(context) > commentContextBytes || utf8.RuneCountInString(context) > commentContextPoints {
			return false
		}
	}
	return true
}

// validAnchor is serde's untagged ThreadAnchor: a quote, else a block anchor.
func validAnchor(value any) bool {
	if text, ok := quoteOf(value); ok {
		return validQuoteText(text)
	}
	m, ok := record(value, []field{{"block", required}, {"quote", defaulted}})
	if !ok {
		return false
	}
	block, ok := m["block"].(string)
	if !ok || !pagemodel.ValidGeneratedID(block) {
		return false
	}
	quote, found := m["quote"]
	return !found || validQuote(quote)
}

func validThread(root, key string, value any) bool {
	object := value.(map[string]any)
	// An optional quote may be absent, never an explicit null.
	if anchor, ok := object["anchor"].(map[string]any); ok && has(anchor, "block") {
		if quote, found := anchor["quote"]; found {
			if _, ok := quote.(map[string]any); !ok {
				return false
			}
		}
	}
	if len(object) != 13 || !has(object, "anchor") {
		return false
	}
	fields := append(fieldsOf(required, scopeFields...), field{"threadId", required},
		field{"anchor", option}, field{"resolved", required})
	m, ok := record(value, fields)
	if !ok {
		return false
	}
	kind, revision, deleted, ok := envelope(m)
	thread, threadOK := m["threadId"].(string)
	_, resolvedOK := m["resolved"].(bool)
	if !ok || !threadOK || !resolvedOK || root != "threads" || kind != "thread" ||
		key != thread+":"+revision || !pagemodel.ValidGeneratedID(thread) {
		return false
	}
	anchor, anchored := m["anchor"]
	if anchored && !validAnchor(anchor) {
		return false
	}
	return !deleted || !anchored
}

func validComment(root, key string, value any) bool {
	object := value.(map[string]any)
	// An explicit null is not an absent member.
	for _, name := range []string{"sequence", "questionId"} {
		if member, found := object[name]; found {
			if _, ok := member.(string); !ok {
				return false
			}
		}
	}
	if from, found := object["fromPage"]; found {
		page, ok := from.(map[string]any)
		if !ok {
			return false
		}
		if block, found := page["blockId"]; found {
			if _, ok := block.(string); !ok {
				return false
			}
		}
	}
	fields := append(fieldsOf(required, scopeFields...), field{"messageId", required},
		field{"questionId", defaulted}, field{"thread", required}, field{"body", required},
		field{"sequence", defaulted}, field{"attachments", defaulted}, field{"fromPage", defaulted})
	m, ok := record(value, fields)
	if !ok {
		return false
	}
	// `attachments` is read without the Option rule: null is not a list.
	if member, found := object["attachments"]; found && member == nil {
		return false
	}
	kind, revision, deleted, ok := envelope(m)
	text, textOK := texts(m, "messageId", "questionId", "body", "sequence", "spaceId", "pageId")
	if !ok || !textOK || root != "messages" || kind != "comment" || key != text[0]+":"+revision ||
		!pagemodel.ValidGeneratedID(text[0]) {
		return false
	}
	if has(m, "questionId") && !questionID(text[1]) {
		return false
	}
	thread, ok := record(m["thread"], fieldsOf(required, "writer", "id"))
	if !ok {
		return false
	}
	ref, ok := texts(thread, "writer", "id")
	if !ok || !pagemodel.ValidGeneratedID(ref[0]) || !pagemodel.ValidGeneratedID(ref[1]) {
		return false
	}
	if has(m, "sequence") {
		if n, ok := pagemodel.Decimal(text[3], false); !ok || n > maxSequence {
			return false
		}
	}
	body := text[2]
	if len(body) > commentBodyBytes {
		return false
	}
	// Said on another page of the space: never the record's own page.
	if from, found := m["fromPage"]; found {
		page, ok := record(from, []field{{"pageId", required}, {"blockId", defaulted}})
		if !ok {
			return false
		}
		ids, ok := texts(page, "pageId", "blockId")
		if !ok || !pagemodel.ValidGeneratedID(ids[0]) || ids[0] == text[5] ||
			has(page, "blockId") && !pagemodel.ValidGeneratedID(ids[1]) {
			return false
		}
	}
	attachments := 0
	if list, found := m["attachments"]; found {
		items, ok := list.([]any)
		raw, encoded := marshalProjection(list)
		if !ok || !encoded || !pagemodel.ValidMessageAttachments(raw, text[4], text[5]) {
			return false
		}
		attachments = len(items)
	}
	if deleted {
		return body == "" && attachments == 0
	}
	return body != "" || attachments != 0
}

func validReference(value any) bool {
	m, ok := record(value, fieldsOf(required, "writer", "id"))
	if !ok {
		return false
	}
	ref, ok := texts(m, "writer", "id")
	return ok && pagemodel.ValidGeneratedID(ref[0]) && pagemodel.ValidGeneratedID(ref[1])
}

func validStatusRecord(root, key string, value any) bool {
	if root != "messages" {
		return false
	}
	object := value.(map[string]any)
	if object["kind"] == "thread-status" {
		if len(object) != 17 || !has(object, "previous") || !has(object, "agentName") {
			return false
		}
		fields := append(fieldsOf(required, scopeFields...), field{"actionId", required},
			field{"thread", required}, field{"previous", option}, field{"resolved", required},
			field{"actor", required}, field{"agentName", option}, field{"recipients", required})
		m, ok := record(value, fields)
		if !ok {
			return false
		}
		kind, revision, deleted, ok := envelope(m)
		text, textOK := texts(m, "actionId", "actor", "agentName")
		resolved, resolvedOK := m["resolved"].(bool)
		recipients, listOK := m["recipients"].([]any)
		if !ok || !textOK || !resolvedOK || !listOK || !pagemodel.ValidGeneratedID(text[0]) ||
			!validReference(m["thread"]) || has(m, "previous") && !validReference(m["previous"]) ||
			kind != "thread-status" || revision != "1" || deleted ||
			text[1] != "person" && text[1] != "agent" {
			return false
		}
		if has(m, "agentName") {
			name := text[2]
			if text[1] != "agent" || name == "" || len(name) > 128 || strings.IndexFunc(name, unicode.IsControl) != -1 {
				return false
			}
		}
		if len(recipients) > statusRecipients || !(text[1] == "person" && resolved) && len(recipients) != 0 {
			return false
		}
		agents := make(map[[2]string]bool)
		operations := make(map[string]bool)
		for _, value := range recipients {
			r, ok := record(value, fieldsOf(required, "machine", "agent", "agentName", "operationId"))
			if !ok {
				return false
			}
			f, ok := texts(r, "machine", "agent", "agentName", "operationId")
			pair := [2]string{f[0], f[1]}
			if !ok || !pagemodel.ValidGeneratedID(f[0]) || !pagemodel.ValidCoreID(f[1]) ||
				!pagemodel.ValidGeneratedID(f[3]) || len(f[2]) > 128 || agents[pair] || operations[f[3]] {
				return false
			}
			agents[pair] = true
			operations[f[3]] = true
		}
		return key == text[0]+":thread-status"
	}
	fields := append(fieldsOf(required, scopeFields...), field{"operationId", required},
		field{"status", required}, field{"reason", required})
	m, ok := record(value, fields)
	if !ok {
		return false
	}
	kind, revision, deleted, ok := envelope(m)
	text, textOK := texts(m, "operationId", "reason", "senderDevice")
	status, statusOK := record(m["status"], fieldsOf(required, "writer", "id"))
	if !ok || !textOK || !statusOK || !validReference(m["status"]) || !pagemodel.ValidGeneratedID(text[0]) {
		return false
	}
	writer, _ := texts(status, "writer")
	return kind == "thread-notification" && revision == "1" && !deleted && writer[0] == text[2] &&
		(text[1] == "RECIPIENT_UNAVAILABLE" || text[1] == "PREPARATION_FAILED") &&
		key == text[0]+":thread-notification"
}

func validAskRecord(root, key string, value any) bool {
	object := value.(map[string]any)
	switch object["kind"] {
	case "ask":
		m, ok := record(value, fieldsOf(required, "version", "kind", "signed", "agentName", "deviceName"))
		if !ok {
			return false
		}
		version, versionOK := u8Field(m["version"])
		text, textOK := texts(m, "kind", "agentName", "deviceName")
		signed, signedOK := record(m["signed"], fieldsOf(required, "operationId", "senderDevice", "input", "signature", "finalBytes"))
		if !versionOK || !textOK || !signedOK {
			return false
		}
		ask, ok := texts(signed, "operationId", "senderDevice", "input", "signature", "finalBytes")
		return ok && root == "intents" && version == 1 && text[0] == "ask" && ask[0] == key &&
			len(text[1]) <= 128 && len(text[2]) <= 128 && validSignedAsk(ask)
	case "ask-state":
		if len(object) != 7 || !has(object, "requestId") || !has(object, "reason") {
			return false
		}
		m, ok := record(value, []field{{"version", required}, {"kind", required}, {"operationId", required},
			{"revision", required}, {"state", required}, {"requestId", option}, {"reason", option}})
		if !ok {
			return false
		}
		version, versionOK := u8Field(m["version"])
		text, textOK := texts(m, "kind", "operationId", "revision", "state", "requestId", "reason")
		if !versionOK || !textOK || root != "messages" || version != 1 || text[0] != "ask-state" ||
			key != text[1]+":"+text[2] || !pagemodel.ValidGeneratedID(text[1]) {
			return false
		}
		if _, ok := pagemodel.Decimal(text[2], false); !ok {
			return false
		}
		if !slices.Contains([]string{"dispatching", "held", "accepted", "uncertain", "failed",
			"refused", "cancelled", "expired", "abandoned"}, text[3]) ||
			text[3] == "accepted" && !has(m, "requestId") ||
			has(m, "requestId") && !validRequestID(text[4]) {
			return false
		}
		if has(m, "reason") {
			reason := text[5]
			if reason == "" || len(reason) > 64 || reason[0] < 'A' || reason[0] > 'Z' {
				return false
			}
			for i := range len(reason) {
				b := reason[i]
				if !(b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_') {
					return false
				}
			}
		}
		return true
	default: // ask-reply
		m, ok := record(value, fieldsOf(required, "version", "kind", "operationId", "requestId", "agentId", "body"))
		if !ok {
			return false
		}
		version, versionOK := u8Field(m["version"])
		text, textOK := texts(m, "kind", "operationId", "requestId", "agentId", "body")
		return versionOK && textOK && root == "replies" && version == 1 && text[0] == "ask-reply" &&
			key == text[1] && len(text[4]) <= askReplyBytes && pagemodel.ValidGeneratedID(text[1]) &&
			pagemodel.ValidCoreID(text[3]) && validRequestID(text[2])
	}
}

func validRequestID(id string) bool {
	core, found := strings.CutPrefix(id, "req_")
	return found && pagemodel.ValidCoreID(core)
}

// validSignedAsk decodes a signed Ask's framed input and checks its syntax
// and digest, not its signature or live authority.
func validSignedAsk(ask []string) bool {
	operation, sender, input, signature, final := ask[0], ask[1], ask[2], ask[3], ask[4]
	if !pagemodel.ValidGeneratedID(operation) || !pagemodel.ValidGeneratedID(sender) {
		return false
	}
	if raw, ok := pagemodel.Binary(signature, 64); !ok || len(raw) != 64 {
		return false
	}
	raw, ok := pagemodel.Binary(input, askInputBytes)
	if !ok {
		return false
	}
	f, ok := pagemodel.Fields(raw, 15, askInputBytes)
	if !ok || string(f[0]) != "tmt-colab-send-v1" || string(f[1]) != "1" {
		return false
	}
	for _, i := range []int{2, 3, 4, 6, 7, 8, 9, 10, 11, 12, 13, 14} {
		if i != 9 && !utf8.Valid(f[i]) {
			return false
		}
	}
	at := func(i int) string { return string(f[i]) }
	if !pagemodel.ValidSpaceID(at(2)) || !pagemodel.ValidCoreID(at(7)) {
		return false
	}
	for _, i := range []int{3, 4, 6, 8, 10} {
		if !pagemodel.ValidGeneratedID(at(i)) {
			return false
		}
	}
	if _, ok := pagemodel.Decimal(at(11), false); !ok {
		return false
	}
	if at(12) != "none" {
		if expiry, ok := pagemodel.Decimal(at(12), true); !ok || expiry > maxSequence {
			return false
		}
	}
	issued, issuedOK := pagemodel.Decimal(at(13), true)
	expires, expiresOK := pagemodel.Decimal(at(14), true)
	if !issuedOK || !expiresOK || issued > maxSequence || expires > maxSequence ||
		expires <= issued || expires-issued > 86_400_000 || at(8) != operation || at(10) != sender {
		return false
	}
	if len(f[5]) < 4 {
		return false
	}
	count := int(binary.BigEndian.Uint32(f[5]))
	idFields, ok := pagemodel.Fields(f[5][4:], count, 10_240)
	if !ok {
		return false
	}
	ids := make([]string, len(idFields))
	for i, id := range idFields {
		if !utf8.Valid(id) {
			return false
		}
		ids[i] = string(id)
	}
	list, ok := pagemodel.IDList(ids, false)
	if !ok || !bytes.Equal(list, f[5]) {
		return false
	}
	message, ok := pagemodel.Binary(final, askMessageBytes)
	digest := sha256.Sum256(message)
	return ok && bytes.Equal(f[9], digest[:]) && utf8.Valid(message)
}

func validEditRequest(root, key string, value any) bool {
	object := value.(map[string]any)
	if n, ok := jsonUint(object["version"]); ok && n == 2 {
		return validMetadataRequest(root, key, value)
	}
	// A request without hunks carries no `hunks` member, never a null one.
	if hunks, found := object["hunks"]; found && hunks == nil {
		return false
	}
	m, ok := record(value, []field{{"version", required}, {"kind", required}, {"operationId", required},
		{"baseSha256", required}, {"sourceSha256", required}, {"source", required}, {"hunks", option}})
	if !ok {
		return false
	}
	version, versionOK := u8Field(m["version"])
	text, textOK := texts(m, "kind", "operationId", "baseSha256", "sourceSha256", "source")
	if !versionOK || !textOK || root != "intents" || version != 1 || text[1] != key ||
		!pagemodel.ValidGeneratedID(text[1]) {
		return false
	}
	if base, ok := pagemodel.Binary(text[2], 32); !ok || len(base) != 32 {
		return false
	}
	digest := sha256.Sum256([]byte(text[4]))
	if sum, ok := pagemodel.Binary(text[3], 32); len(text[4]) > editSourceBytes || !ok || !bytes.Equal(sum, digest[:]) {
		return false
	}
	if list, found := m["hunks"]; found {
		hunks, ok := list.([]any)
		if !ok || len(hunks) == 0 || len(hunks) > editHunks {
			return false
		}
		total := 0
		for _, value := range hunks {
			h, ok := record(value, fieldsOf(required, "oldStart", "old", "new"))
			if !ok {
				return false
			}
			start, startOK := jsonUint(h["oldStart"])
			text, textOK := texts(h, "old", "new")
			if !startOK || !textOK || start == 0 || start > 1<<32-1 || text[0] == "" {
				return false
			}
			total += len(text[0]) + len(text[1])
		}
		return total <= editHunkBytes
	}
	return true
}

// validMetadataRequest is a version 2 editor request: a closed metadata action.
func validMetadataRequest(root, key string, value any) bool {
	m, ok := record(value, fieldsOf(required, "version", "kind", "operationId", "action", "body", "target"))
	if !ok {
		return false
	}
	version, versionOK := u8Field(m["version"])
	text, textOK := texts(m, "kind", "operationId", "action")
	if !versionOK || !textOK || !pagemodel.ValidGeneratedID(text[1]) || root != "intents" ||
		key != text[1] || version != 2 || text[0] != "edit-request" || !projectionWithinBytes(value, 8192) ||
		!fieldKeys(m["target"]) {
		return false
	}
	body, target := m["body"], m["target"]
	switch text[2] {
	case "creator.set":
		b, ok := closedObject(body, []string{"selector"}, nil)
		if !ok || !validSelector(b["selector"]) {
			return false
		}
		t, ok := target.(map[string]any)
		return ok && len(t) == 2 && has(t, "creator") && has(t, "creationRecipient")
	case "question.handle", "question.reopen", "question.agent":
		optional := []string(nil)
		if text[2] == "question.agent" {
			optional = []string{"selector"}
		}
		b, ok := closedObject(body, []string{"id"}, optional)
		if !ok {
			return false
		}
		id, ok := b["id"].(string)
		if !ok || !questionID(id) {
			return false
		}
		if selector, found := b["selector"]; found && !validSelector(selector) {
			return false
		}
		t, ok := target.(map[string]any)
		return ok && t["id"] == b["id"]
	}
	return false
}

// fieldKeys keeps metadata keys nonnumeric ASCII, so browser and native order agree.
func fieldKeys(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		for key, member := range value {
			numeric := key != "" && strings.IndexFunc(key, func(r rune) bool { return r < '0' || r > '9' }) == -1
			if !isASCII(key) || numeric || !fieldKeys(member) {
				return false
			}
		}
	case []any:
		for _, item := range value {
			if !fieldKeys(item) {
				return false
			}
		}
	}
	return true
}

func isASCII(text string) bool {
	for i := range len(text) {
		if text[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func validSelector(value any) bool {
	text, ok := value.(string)
	return ok && text != "" && len(text) <= 256 && strings.TrimSpace(text) == text &&
		strings.IndexFunc(text, unicode.IsControl) == -1
}

func validEditResult(root, key string, value any) bool {
	m, ok := closedObject(value, []string{"version", "kind", "writer", "operationId", "requestSha256", "result"}, nil)
	if !ok {
		return false
	}
	writer, writerOK := m["writer"].(string)
	operation, operationOK := m["operationId"].(string)
	digest, digestOK := m["requestSha256"].(string)
	if !writerOK || !operationOK || !pagemodel.ValidGeneratedID(writer) || !pagemodel.ValidGeneratedID(operation) ||
		root != "messages" || m["kind"] != "edit-result" || !isOne(m["version"]) ||
		key != writer+":"+operation+":edit-result" || !digestOK {
		return false
	}
	if sum, ok := pagemodel.Binary(digest, 32); !ok || len(sum) != 32 {
		return false
	}
	r, ok := closedObject(m["result"], []string{"operationId", "state"}, []string{"revision", "code", "message"})
	if !ok || r["operationId"] != operation {
		return false
	}
	switch r["state"] {
	case "committed", "unchanged":
		revision, ok := r["revision"].(string)
		hex, prefixed := strings.CutPrefix(revision, "v1:")
		return ok && prefixed && pagemodel.ValidObjectID(hex) && !has(r, "code") && !has(r, "message")
	case "rejected":
		code, codeOK := r["code"].(string)
		message, messageOK := r["message"].(string)
		return !has(r, "revision") && codeOK && strings.HasPrefix(code, "COLAB_") && len(code) <= 80 &&
			messageOK && message != "" && len(message) <= 2048
	}
	return false
}

// EditLock is one holder's lock cell.
type EditLock struct {
	Space, Page, Epoch, Sender, Holder string
	Revision                           uint64
}

func editLock(root, key string, value any) (EditLock, bool) {
	if root != "messages" {
		return EditLock{}, false
	}
	m, ok := record(value, fieldsOf(required, "version", "kind", "spaceId", "pageId", "epoch",
		"senderDevice", "revision", "lockId", "holder", "target", "released"))
	if !ok {
		return EditLock{}, false
	}
	version, versionOK := u8Field(m["version"])
	text, textOK := texts(m, "kind", "spaceId", "pageId", "epoch", "senderDevice", "revision", "lockId")
	_, releasedOK := m["released"].(bool)
	holder, holderOK := record(m["holder"], fieldsOf(required, "id", "name"))
	if !versionOK || !textOK || !releasedOK || !holderOK || version != 1 || text[0] != "edit-lock" {
		return EditLock{}, false
	}
	who, ok := texts(holder, "id", "name")
	_, epochOK := pagemodel.Decimal(text[3], false)
	revision, revisionOK := pagemodel.Decimal(text[5], false)
	if !ok || !pagemodel.ValidSpaceID(text[1]) || !pagemodel.ValidGeneratedID(text[2]) || !epochOK ||
		!pagemodel.ValidGeneratedID(text[4]) || !pagemodel.ValidGeneratedID(text[6]) || !revisionOK ||
		revision > maxSequence || !pagemodel.ValidCoreID(who[0]) || who[1] == "" || len(who[1]) > 128 ||
		strings.IndexFunc(who[1], unicode.IsControl) != -1 || !validLockTarget(m["target"]) ||
		key != who[0]+":edit-lock" {
		return EditLock{}, false
	}
	return EditLock{text[1], text[2], text[3], text[4], who[0], revision}, true
}

// validLockTarget is the whole page, blocks of a page of blocks, else a quote.
func validLockTarget(value any) bool {
	if whole, ok := record(value, fieldsOf(required, "whole")); ok {
		if flag, ok := whole["whole"].(bool); ok {
			return flag
		}
	}
	if named, ok := record(value, fieldsOf(required, "blocks")); ok {
		return validLockBlocks(named["blocks"])
	}
	return validQuote(value)
}

func validLockBlocks(value any) bool {
	ids, ok := value.([]any)
	if !ok || len(ids) == 0 || len(ids) > editLockBlocks {
		return false
	}
	seen := make(map[string]bool, len(ids))
	for _, raw := range ids {
		id, ok := raw.(string)
		if !ok || !pagemodel.ValidGeneratedID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// EditLockAdvances is the only change an own record admits: the same lock
// cell, scope and holder at a greater revision.
func EditLockAdvances(previous, next any, root, key string) bool {
	old, okOld := editLock(root, key, previous)
	updated, okNew := editLock(root, key, next)
	return okOld && okNew && old.Space == updated.Space && old.Page == updated.Page &&
		old.Epoch == updated.Epoch && old.Sender == updated.Sender && old.Holder == updated.Holder &&
		updated.Revision > old.Revision
}

func isOne(value any) bool {
	n, ok := jsonUint(value)
	return ok && n == 1
}
