package carrier

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// The route-owned upgrade. Remote offers it on an extension's owner-only
// socket; the extension accepts it. Both ends parse strictly: exactly the
// fields below, each once, with the exact values, and nothing pipelined
// before the reply.
//
//	GET /.tmt/remote/object-channel-v1 HTTP/1.1      HTTP/1.1 101 Switching Protocols
//	Host: <the admitted mount host>                   Connection: Upgrade
//	Connection: Upgrade                               Upgrade: tmt-object-channel-v1
//	Upgrade: tmt-object-channel-v1                    tmt-object-generation: <same>
//	Content-Length: 0
//	tmt-mount: <the selected mount>
//	tmt-object-channel: <1, 2, 3, 4 or 5>
//	tmt-object-generation: <lowercase UUIDv4>

const (
	// headBytes and headFields bound the head either end reads.
	headBytes  = 8 * 1024
	headFields = 32
	// valueBytes is the longest Host or mount value an offer may carry.
	valueBytes = 255
)

var (
	requestFields = []string{"host", "connection", "upgrade", "content-length", "tmt-mount",
		"tmt-object-channel", "tmt-object-generation"}
	replyFields = []string{"connection", "upgrade", "tmt-object-generation"}
)

// Offer is what the initiator offers: the mount it selected and a generation
// it just made.
type Offer struct {
	Host, Mount string
	Generation  extobjects.Uuid4
}

// Expect is what the acceptor requires of an offer. The generation is the
// offer's to choose.
type Expect struct{ Host, Mount string }

// Opener opens a fresh stream for one attempt with its offer.
type Opener func() (net.Conn, Offer, error)

func within(budget time.Duration, outer time.Time) time.Time {
	if deadline := time.Now().Add(budget); deadline.Before(outer) {
		return deadline
	}
	return outer
}

// plain is a header value that can sit in one line without ambiguity.
func plain(value string) bool {
	if value == "" || len(value) > valueBytes || strings.TrimSpace(value) != value {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] != ' ' && (value[i] < 0x21 || value[i] > 0x7e) {
			return false
		}
	}
	return true
}

// fields is a parsed head's headers as lowercase name and value, every one of
// allowed present exactly once and nothing else.
func fields(headers []header, allowed []string) (map[string]string, *Fault) {
	seen := map[string]string{}
	for _, h := range headers {
		name := strings.ToLower(h.name)
		known := false
		for _, candidate := range allowed {
			known = known || candidate == name
		}
		if !known {
			return nil, handshake(RefusedUnknownHeader, "")
		}
		if _, ok := seen[name]; ok {
			return nil, handshake(RefusedDuplicateHeader, "")
		}
		if !utf8.Valid(h.value) {
			return nil, handshake(RefusedBadValue, name)
		}
		seen[name] = string(h.value)
	}
	for _, name := range allowed {
		if _, ok := seen[name]; !ok {
			return nil, handshake(RefusedMissingHeader, name)
		}
	}
	return seen, nil
}

func requireValue(seen map[string]string, name, expected string) *Fault {
	if seen[name] != expected {
		return handshake(RefusedBadValue, name)
	}
	return nil
}

func requireToken(seen map[string]string, name, expected string) *Fault {
	if !strings.EqualFold(seen[name], expected) || !isASCII(seen[name]) {
		return handshake(RefusedBadValue, name)
	}
	return nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func offeredGeneration(seen map[string]string) (extobjects.Uuid4, *Fault) {
	id, err := extobjects.ParseUuid4(seen["tmt-object-generation"])
	if err != nil {
		return id, handshake(RefusedBadValue, "tmt-object-generation")
	}
	return id, nil
}

func isFault(err error, kind RefusalKind) bool {
	f, ok := err.(*Fault)
	return ok && f.Kind == FaultHandshake && f.Refusal.Kind == kind
}

// Negotiate opens a fresh stream for each attempt; a pre-reply failure
// permits one version-1 fallback within the same absolute setup budget.
// Nothing is cached or replayed.
func Negotiate(setup time.Time, open Opener) (*Link, error) {
	if !time.Now().Before(setup) {
		return nil, timeout(StageHead)
	}
	for _, version := range []uint8{2, 1} {
		conn, offer, err := open()
		complete := false
		var link *Link
		if err == nil {
			link, complete, err = initiate(conn, offer, setup, version)
		}
		if err == nil {
			return link, nil
		}
		if complete || version == 1 || !time.Now().Before(setup) {
			return nil, err
		}
	}
	panic("unreachable")
}

// NegotiateHTTP is for local mounted delivery only. An explicit unsupported
// response permits the existing local negotiation; any I/O or malformed
// response stays a failure.
func NegotiateHTTP(setup time.Time, open Opener) (*Link, error) {
	conn, offer, err := open()
	if err != nil {
		return nil, err
	}
	link, complete, err := initiate(conn, offer, setup, 5)
	switch {
	case err == nil && link.version == 5:
		return link, nil
	case err == nil:
		return nil, handshake(RefusedUnsupportedVersion, "")
	case complete && isFault(err, RefusedUnsupportedVersion):
		return Negotiate(setup, open)
	}
	return nil, err
}

// NegotiateSync is for native activation only: offer the highest version,
// and offer version 3 once on a fresh stream only when the extension answered
// the typed unsupported-version refusal. Any other fault never re-offers.
func NegotiateSync(setup time.Time, open Opener) (*Link, error) {
	for _, version := range []uint8{4, 3} {
		if !time.Now().Before(setup) {
			return nil, timeout(StageHead)
		}
		conn, offer, err := open()
		if err != nil {
			return nil, err
		}
		link, complete, err := initiate(conn, offer, setup, version)
		if err == nil {
			return link, nil
		}
		if !(complete && isFault(err, RefusedUnsupportedVersion) && version > 3) {
			return nil, err
		}
	}
	return nil, handshake(RefusedUnsupportedVersion, "")
}

// initiate offers one version and reads the reply; complete reports that a
// whole reply head was seen.
func initiate(conn net.Conn, offer Offer, setup time.Time, version uint8) (*Link, bool, error) {
	if !plain(offer.Host) || !plain(offer.Mount) {
		conn.Close()
		return nil, true, handshake(RefusedBadValue, "host")
	}
	r, w := newReader(conn, nil), &writer{conn: conn}
	request := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: %s\r\nContent-Length: 0\r\n"+
		"tmt-mount: %s\r\ntmt-object-channel: %d\r\ntmt-object-generation: %s\r\n\r\n",
		route, offer.Host, protocol, offer.Mount, version, offer.Generation)
	if err := w.sendBy([]byte(request), setup, StageReply); err != nil {
		conn.Close()
		return nil, false, err
	}
	link, complete, err := readReply(r, w, offer, setup, version)
	if err != nil {
		conn.Close()
	}
	return link, complete, err
}

func readReply(r *reader, w *writer, offer Offer, setup time.Time, version uint8) (*Link, bool, error) {
	head, first, complete, err := r.head(headBytes, setup)
	if err != nil {
		return nil, complete, err
	}
	reply, perr := parseResponse(head)
	if perr != nil {
		return nil, true, handshake(RefusedHead, "")
	}
	if reply.version != 1 {
		return nil, true, handshake(RefusedVersion, "")
	}
	switching := reply.code == 101 && reply.reason == "Switching Protocols"
	// Legacy refusal precedence is part of the existing outcome contract.
	if version < 3 && !switching {
		return nil, true, handshake(RefusedStatus, "")
	}
	if version >= 3 && reply.code == 426 {
		if reply.reason != "Upgrade Required" || len(first) != 0 {
			return nil, true, handshake(RefusedStatus, "")
		}
		seen, f := fields(reply.headers, []string{"tmt-object-channel-error", "tmt-object-generation", "content-length"})
		if f == nil {
			f = requireValue(seen, "tmt-object-channel-error", "unsupported-version")
		}
		if f == nil {
			f = requireValue(seen, "content-length", "0")
		}
		if f != nil {
			return nil, true, f
		}
		generation, f := offeredGeneration(seen)
		if f != nil {
			return nil, true, f
		}
		if generation != offer.Generation {
			return nil, true, handshake(RefusedGeneration, "")
		}
		return nil, true, handshake(RefusedUnsupportedVersion, "")
	}
	allowed := replyFields
	if version >= 3 {
		allowed = []string{"connection", "upgrade", "tmt-object-channel", "tmt-object-generation"}
	}
	seen, f := fields(reply.headers, allowed)
	if f != nil {
		return nil, true, f
	}
	selected := version
	if version >= 3 {
		// The extension selects at most what was offered.
		switch v := seen["tmt-object-channel"]; {
		case v == "1", v == "2", v == "3":
			selected = v[0] - '0'
		case v == "4" && version == 4, v == "5" && version == 5:
			selected = v[0] - '0'
		default:
			return nil, true, handshake(RefusedBadValue, "tmt-object-channel")
		}
	}
	if !switching {
		return nil, true, handshake(RefusedStatus, "")
	}
	if f := requireToken(seen, "connection", "upgrade"); f != nil {
		return nil, true, f
	}
	if f := requireValue(seen, "upgrade", protocol); f != nil {
		return nil, true, f
	}
	generation, f := offeredGeneration(seen)
	if f != nil {
		return nil, true, f
	}
	if generation != offer.Generation {
		return nil, true, handshake(RefusedGeneration, "")
	}
	// The extension may start sending frames right after its reply.
	r.version = selected
	r.first = first
	return &Link{generation: offer.Generation, role: RoleRemote, version: selected, reader: r, writer: w}, true, nil
}

// Accept accepts the channel as the extension on conn, an accepted
// connection: it reads one head within the head bound, admits it with
// AcceptHead's checks and replies.
func Accept(conn net.Conn, expect Expect, budgets Budgets, setup time.Time) (*Link, error) {
	r := newReader(conn, nil)
	head, rest, _, err := r.head(headBytes, within(budgets.Head, setup))
	if err != nil {
		conn.Close()
		return nil, err
	}
	generation, version, f := admitted(head, rest, expect)
	if f != nil {
		conn.Close()
		return nil, f
	}
	return replied(r, &writer{conn: conn}, generation, version, budgets, setup)
}

// AcceptHead accepts the channel as the extension for a caller whose router
// already read one complete request head (through the blank line, within its
// own bound) and dispatched on its path. rest is whatever the caller read
// after the head; it must be empty. A valid unsupported version receives the
// typed refusal; malformed offers write nothing.
func AcceptHead(conn net.Conn, head, rest []byte, expect Expect, budgets Budgets, setup time.Time) (*Link, error) {
	generation, version, f := admitted(head, rest, expect)
	if f != nil {
		conn.Close()
		return nil, f
	}
	return replied(newReader(conn, nil), &writer{conn: conn}, generation, version, budgets, setup)
}

// admitted is the one validation of an offered head.
func admitted(head, rest []byte, expect Expect) (extobjects.Uuid4, uint8, *Fault) {
	var none extobjects.Uuid4
	if len(head) > headBytes {
		return none, 0, handshake(RefusedHead, "")
	}
	request, err := parseRequest(head)
	if err != nil {
		return none, 0, handshake(RefusedHead, "")
	}
	if request.method != "GET" {
		return none, 0, handshake(RefusedMethod, "")
	}
	if request.path != route {
		return none, 0, handshake(RefusedPath, "")
	}
	if request.version != 1 {
		return none, 0, handshake(RefusedVersion, "")
	}
	seen, f := fields(request.headers, requestFields)
	for _, check := range []func() *Fault{
		func() *Fault { return requireValue(seen, "host", expect.Host) },
		func() *Fault { return requireToken(seen, "connection", "upgrade") },
		func() *Fault { return requireValue(seen, "upgrade", protocol) },
		func() *Fault { return requireValue(seen, "content-length", "0") },
		func() *Fault { return requireValue(seen, "tmt-mount", expect.Mount) },
	} {
		if f == nil {
			f = check()
		}
	}
	if f != nil {
		return none, 0, f
	}
	var version uint8
	switch text := seen["tmt-object-channel"]; text {
	case "1", "2", "3", "4":
		version = text[0] - '0'
	default:
		n, err := strconv.ParseUint(text, 10, 8)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != text {
			return none, 0, handshake(RefusedBadValue, "tmt-object-channel")
		}
		version = uint8(n)
	}
	generation, f := offeredGeneration(seen)
	if f != nil {
		return none, 0, f
	}
	if len(rest) != 0 {
		return none, 0, handshake(RefusedPipelined, "")
	}
	return generation, version, nil
}

// replied writes the one reply within its bound and hands the link over.
func replied(r *reader, w *writer, generation extobjects.Uuid4, version uint8, budgets Budgets, setup time.Time) (*Link, error) {
	if version > versionMax {
		reply := fmt.Sprintf("HTTP/1.1 426 Upgrade Required\r\ntmt-object-channel-error: unsupported-version\r\n"+
			"tmt-object-generation: %s\r\nContent-Length: 0\r\n\r\n", generation)
		err := w.sendBy([]byte(reply), within(budgets.Reply, setup), StageReply)
		w.conn.Close()
		if err != nil {
			return nil, err
		}
		return nil, handshake(RefusedUnsupportedVersion, "")
	}
	selected := ""
	if version >= 3 {
		selected = fmt.Sprintf("tmt-object-channel: %d\r\n", version)
	}
	reply := fmt.Sprintf("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\n%s"+
		"tmt-object-generation: %s\r\n\r\n", protocol, selected, generation)
	if err := w.sendBy([]byte(reply), within(budgets.Reply, setup), StageReply); err != nil {
		w.conn.Close()
		return nil, err
	}
	r.version = version
	return &Link{generation: generation, role: RoleExtension, version: version, reader: r, writer: w}, nil
}
