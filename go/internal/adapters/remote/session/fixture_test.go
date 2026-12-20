package session

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	_ "modernc.org/sqlite"
)

const testDoor = "http://127.0.0.1:32100"

var supportedScopes = []string{"agents.read", "check.read", "results.read", "status.read", "talk"}

// machineKey is the fixture's machine Ed25519 key.
type machineKey struct{ key ed25519.PrivateKey }

func (k machineKey) Public() [32]byte { return [32]byte(k.key.Public().(ed25519.PublicKey)) }
func (k machineKey) Sign(message []byte) [64]byte {
	return [64]byte(ed25519.Sign(k.key, message))
}

// fakeClock is a monotonic idle clock the test advances.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(by time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(by)
}

// ownerDoor is one door with one paired device on real private storage and
// strict signatures; it reaches no Core.
type ownerDoor struct {
	t        *testing.T
	root     string
	store    *remotestore.Store
	sessions *Sessions
	key      ed25519.PrivateKey
	grant    remoteprotocol.Grant
	machine  machineKey
	clock    *fakeClock
	window   string
	id       string
}

type doorOptions struct {
	scopes []string
	mode   string
	kind   string
	expiry *uint64
}

func newOwnerDoor(t *testing.T, options doorOptions) *ownerDoor {
	t.Helper()
	if options.scopes == nil {
		options.scopes = supportedScopes
	}
	if options.mode == "" {
		options.mode = "direct"
	}
	if options.kind == "" {
		options.kind = "cli"
	}
	ctx := t.Context()
	root := filepath.Join(t.TempDir(), "data")
	store, err := remotestore.OpenServing(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	machine, err := store.Machine(ctx)
	if err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{47}, ed25519.SeedSize))
	kind, origin := options.kind, "cli"
	switch options.kind {
	case "browser":
		origin = testDoor
	case "foreign-browser":
		kind, origin = "browser", "http://127.0.0.1:40000"
	case "addon":
		origin = "chrome-extension://pppppppppppppppppppppppppppppppp"
	}
	grant := remoteprotocol.Grant{ClientID: remoteprotocol.NewID(), PublicKey: [32]byte(key.Public().(ed25519.PublicKey)),
		Kind: kind, Origin: origin, Name: "Test device", Agents: "all", Scopes: options.scopes, Mode: options.mode,
		IssuedAtMs: uint64(time.Now().UnixMilli()), ExpiresAtMs: options.expiry, Revision: 1}
	if _, err := store.CommitGrant(ctx, grant, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	door := &ownerDoor{t: t, root: root, store: store, key: key, grant: grant, clock: &fakeClock{now: time.Now()},
		machine: machineKey{ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))},
		window:  remoteprotocol.NewID(), id: machine.ID}
	door.sessions = New(Config{MachineID: machine.ID, WindowID: door.window, DoorOrigin: testDoor,
		CookiePath: machine.RoutePrefix + "/x/", Key: door.machine, Store: store, Idle: Idle, Clock: door.clock.Now,
		SessionLimit: func() *int { return remotestore.ReadSettingsOrDefault(root).SessionsPerDevice() }})
	return door
}

// wire builds and signs one envelope in the device's name.
func (d *ownerDoor) wire(session, sequence, operation string, payload []byte) map[string]any {
	kind := "request"
	switch operation {
	case "session.open", "subscribe", "ack":
		kind = "control"
	}
	wire := map[string]any{"version": 1, "profile": "local-v1", "kind": kind, "id": remoteprotocol.NewID(),
		"correlationId": nil, "machineId": d.id, "windowId": d.window, "clientId": d.grant.ClientID,
		"sessionId": session, "sequence": sequence, "timestampMs": uint64(time.Now().UnixMilli()), "origin": d.grant.Origin,
		"operation": operation, "payload": remoteprotocol.EncodeBase64URL(payload)}
	d.resign(wire)
	return wire
}

// resign signs the canonical framing of the wire fields, built
// independently of production decoding.
func (d *ownerDoor) resign(wire map[string]any) {
	signing, err := fixtureEnvelope(wire).CanonicalBytes()
	if err != nil {
		d.t.Fatal(err)
	}
	wire["signature"] = remoteprotocol.EncodeBase64URL(ed25519.Sign(d.key, signing))
}

func fixtureEnvelope(wire map[string]any) remoteprotocol.Envelope {
	text := func(key string) string { value, _ := wire[key].(string); return value }
	payload, _ := remoteprotocol.DecodeBinary(text("payload"), len(text("payload"))*3/4)
	var correlation *string
	if value, ok := wire["correlationId"].(string); ok {
		correlation = &value
	}
	var timestamp uint64
	switch value := wire["timestampMs"].(type) {
	case uint64:
		timestamp = value
	case float64:
		timestamp = uint64(value)
	case int:
		timestamp = uint64(value)
	}
	return remoteprotocol.Envelope{Kind: text("kind"), ID: text("id"), CorrelationID: correlation, MachineID: text("machineId"),
		WindowID: text("windowId"), ClientID: text("clientId"), SessionID: text("sessionId"), Sequence: text("sequence"),
		TimestampMs: timestamp, Origin: text("origin"), Operation: text("operation"), Payload: payload}
}

func encode(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (d *ownerDoor) requestOrigin() *string {
	if d.grant.Kind == "cli" {
		return nil
	}
	origin := d.grant.Origin
	return &origin
}

func (d *ownerDoor) nonce() []byte {
	id := remoteprotocol.NewID()
	return []byte(`{"clientNonce":"` + id[:8] + id[9:13] + id[14:18] + id[19:23] + id[24:] + `"}`)
}

// open opens a session and verifies its signed response.
func (d *ownerDoor) open() string {
	d.t.Helper()
	wire := d.wire("new", "0", "session.open", d.nonce())
	opened, ok := d.sessions.Open(d.t.Context(), d.requestOrigin(), encode(d.t, wire))
	if !ok {
		d.t.Fatal("session.open refused")
	}
	if (opened.Cookie != "") != (d.grant.Kind == "browser") {
		d.t.Fatalf("cookie %q for a %s device", opened.Cookie, d.grant.Kind)
	}
	reply := d.reply(opened.Response)
	d.verifyReply(reply, wire)
	if reply["sequence"] != "1" {
		d.t.Fatalf("open sequence = %v", reply["sequence"])
	}
	return reply["sessionId"].(string)
}

func (d *ownerDoor) reply(response []byte) map[string]any {
	d.t.Helper()
	var reply map[string]any
	if err := json.Unmarshal(response, &reply); err != nil {
		d.t.Fatalf("reply %s: %v", response, err)
	}
	return reply
}

// verifyReply checks the response's binding to request and the machine
// signature, and returns its strict payload.
func (d *ownerDoor) verifyReply(reply, request map[string]any) map[string]any {
	d.t.Helper()
	for _, key := range []string{"operation", "clientId"} {
		if reply[key] != request[key] {
			d.t.Fatalf("reply %s = %v; want %v", key, reply[key], request[key])
		}
	}
	if reply["correlationId"] != request["id"] || reply["machineId"] != d.id {
		d.t.Fatalf("reply correlation %v, machine %v", reply["correlationId"], reply["machineId"])
	}
	envelope := fixtureEnvelope(reply)
	signing, err := envelope.CanonicalBytes()
	signature, signatureErr := remoteprotocol.DecodeBinary(reply["signature"].(string), 64)
	public := d.machine.Public()
	if err != nil || signatureErr != nil || !ed25519.Verify(public[:], signing, signature) {
		d.t.Fatalf("reply signature does not verify: %v %v", err, signatureErr)
	}
	if _, ok := remoteprotocol.StrictJSON(envelope.Payload); !ok {
		d.t.Fatalf("reply payload is not strict JSON: %s", envelope.Payload)
	}
	var payload map[string]any
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		d.t.Fatal(err)
	}
	return payload
}

func (d *ownerDoor) admit(wire map[string]any) (*Permit, *Refusal) {
	return d.sessions.Admit(d.t.Context(), Append, d.requestOrigin(), encode(d.t, wire), 1024)
}

// admitted requires an admission and releases it at cleanup.
func (d *ownerDoor) admitted(wire map[string]any) *Permit {
	d.t.Helper()
	permit, refusal := d.admit(wire)
	if refusal != nil {
		d.t.Fatalf("refused %v: %s", wire["operation"], refusal.Signed)
	}
	d.t.Cleanup(permit.Release)
	return permit
}

// admitOnce requires an admission and releases it at once.
func (d *ownerDoor) admitOnce(wire map[string]any) {
	d.t.Helper()
	d.admitted(wire).Release()
}

// signedCode requires a signed refusal and returns its error code.
func (d *ownerDoor) signedCode(permit *Permit, refusal *Refusal) string {
	d.t.Helper()
	if permit != nil {
		permit.Release()
		d.t.Fatal("admitted; want a signed refusal")
	}
	if refusal.Signed == nil {
		d.t.Fatal("unauthenticated; want a signed refusal")
	}
	envelope := fixtureEnvelope(d.reply(refusal.Signed))
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		d.t.Fatal(err)
	}
	return payload.Error.Code
}

// unauthenticated requires an unanswered refusal.
func (d *ownerDoor) unauthenticated(permit *Permit, refusal *Refusal) bool {
	if permit != nil {
		permit.Release()
		return false
	}
	return refusal.Signed == nil
}

// oracle is test-only state preparation beside the store, which stays the
// only product opener.
func (d *ownerDoor) oracle(query string, values ...any) {
	d.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(d.root, "remote", "remote.db"))
	if err != nil {
		d.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, values...); err != nil {
		d.t.Fatal(err)
	}
}

func remoteCode(err error) string {
	var coded *remoteprotocol.Error
	if errors.As(err, &coded) {
		return coded.Code
	}
	return ""
}

func setLimit(t *testing.T, root string, limit *int) {
	t.Helper()
	var setting *uint64
	if limit != nil {
		if *limit < 0 {
			t.Fatal("invalid fixture limit")
		}
		n := uint64(*limit)
		setting = &n
	}
	if _, err := remotestore.SetSessionsPerDevice(root, setting); err != nil {
		t.Fatal(err)
	}
}

func intPointer(value int) *int { return &value }

func sequenceText(value uint64) string { return strconv.FormatUint(value, 10) }

var (
	_ = context.Background
	_ = jsontext.Value(nil)
)

func TestNetworkGrantDeniesEveryLocalOperation(t *testing.T) {
	g := remoteprotocol.Grant{Origin: "https://door.example", Scopes: []string{"ext.use"}}
	// Local extension operations must stay outside the Remote registry too.
	const counts = "digest.rules.counts"
	if _, ok := remoteprotocol.LookupOperation(counts); ok {
		t.Fatal("Digest counts became remotely callable")
	}
	if code, _ := messagePolicy(Append, g, remoteprotocol.Envelope{Kind: "request", Operation: counts}); code != "REMOTE_SCOPE_DENIED" {
		t.Fatalf("network member with ext.use: %s", code)
	}
	for _, op := range remoteprotocol.Operations {
		e := remoteprotocol.Envelope{Kind: "request", Operation: op.Name}
		if code, _ := messagePolicy(Append, g, e); code != "REMOTE_SCOPE_DENIED" {
			t.Errorf("%s: %s", op.Name, code)
		}
	}
}
