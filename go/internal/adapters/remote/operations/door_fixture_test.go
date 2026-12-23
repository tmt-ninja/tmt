package operations

import (
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	_ "modernc.org/sqlite"
)

const testDoor = "http://127.0.0.1:32100"

var supportedScopes = []string{"agents.read", "check.read", "results.read", "status.read", "talk"}

type machineKey struct{ key ed25519.PrivateKey }

func (k machineKey) Public() [32]byte             { return [32]byte(k.key.Public().(ed25519.PublicKey)) }
func (k machineKey) Sign(message []byte) [64]byte { return [64]byte(ed25519.Sign(k.key, message)) }

// ownerDoor is one door, one paired device and real private storage, with
// strict signatures (native tests/admission.rs OwnerDoor).
type ownerDoor struct {
	t        *testing.T
	root     string
	store    *remotestore.Store
	sessions *session.Sessions
	key      ed25519.PrivateKey
	grant    remoteprotocol.Grant
	machine  machineKey
	window   string
	id       string
}

type doorOptions struct {
	root   string
	store  *remotestore.Store // an open serving store its owner closes
	scopes []string
	mode   string
	kind   string
	agents string
	limit  *int
	clock  session.Clock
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
	if options.agents == "" {
		options.agents = "all"
	}
	ctx := t.Context()
	root := options.root
	if root == "" {
		root = filepath.Join(t.TempDir(), "data")
	}
	store := options.store
	if store == nil {
		var err error
		if store, err = remotestore.OpenServing(ctx, root); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
	}
	machine, err := store.Machine(ctx)
	if err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{47}, ed25519.SeedSize))
	kind, origin := options.kind, "cli"
	switch options.kind {
	case "browser":
		origin = testDoor
	case "addon":
		origin = "chrome-extension://pppppppppppppppppppppppppppppppp"
	}
	grant := remoteprotocol.Grant{ClientID: remoteprotocol.NewID(), PublicKey: [32]byte(key.Public().(ed25519.PublicKey)),
		Kind: kind, Origin: origin, Name: "Test device", Agents: options.agents, Scopes: options.scopes, Mode: options.mode,
		IssuedAtMs: uint64(time.Now().UnixMilli()), Revision: 1}
	if _, err := store.CommitGrant(ctx, grant, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	door := &ownerDoor{t: t, root: root, store: store, key: key, grant: grant, window: remoteprotocol.NewID(), id: machine.ID,
		machine: machineKey{ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))}}
	door.sessions = session.New(session.Config{MachineID: machine.ID, WindowID: door.window, DoorOrigin: testDoor,
		CookiePath: machine.RoutePrefix + "/x/", Key: door.machine, Store: store, Idle: session.Idle, Clock: options.clock,
		SessionLimit: func() *int { return options.limit }})
	return door
}

func (d *ownerDoor) wire(session string, sequence int, operation string, payload []byte) map[string]any {
	kind := "request"
	switch operation {
	case "session.open", "subscribe", "ack":
		kind = "control"
	}
	wire := map[string]any{"version": 1, "profile": "local-v1", "kind": kind, "id": remoteprotocol.NewID(),
		"correlationId": nil, "machineId": d.id, "windowId": d.window, "clientId": d.grant.ClientID,
		"sessionId": session, "sequence": strconv.Itoa(sequence), "timestampMs": uint64(time.Now().UnixMilli()),
		"origin": d.grant.Origin, "operation": operation, "payload": remoteprotocol.EncodeBase64URL(payload)}
	d.resign(wire)
	return wire
}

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

func (d *ownerDoor) open() string {
	d.t.Helper()
	id := remoteprotocol.NewID()
	nonce := []byte(`{"clientNonce":"` + id[:8] + id[9:13] + id[14:18] + id[19:23] + id[24:] + `"}`)
	wire := d.wire("new", 0, "session.open", nonce)
	opened, ok := d.sessions.Open(d.t.Context(), d.requestOrigin(), encode(d.t, wire))
	if !ok {
		d.t.Fatal("session.open refused")
	}
	return d.verifyReply(d.reply(opened.Response), wire)["sessionId"].(string)
}

func (d *ownerDoor) reply(response []byte) map[string]any {
	d.t.Helper()
	var reply map[string]any
	if err := json.Unmarshal(response, &reply); err != nil {
		d.t.Fatalf("reply %s: %v", response, err)
	}
	return reply
}

// verifyReply checks the reply's binding and machine signature and returns
// its payload; for session.open it returns the envelope's session ID too.
func (d *ownerDoor) verifyReply(reply, request map[string]any) map[string]any {
	d.t.Helper()
	if reply["correlationId"] != request["id"] || reply["operation"] != request["operation"] ||
		reply["clientId"] != request["clientId"] || reply["machineId"] != d.id {
		d.t.Fatalf("reply binding = %v", reply)
	}
	envelope := fixtureEnvelope(reply)
	signing, err := envelope.CanonicalBytes()
	signature, signatureErr := remoteprotocol.DecodeBinary(reply["signature"].(string), 64)
	public := d.machine.Public()
	if err != nil || signatureErr != nil || !ed25519.Verify(public[:], signing, signature) {
		d.t.Fatalf("reply signature does not verify: %v %v", err, signatureErr)
	}
	var payload map[string]any
	if _, ok := remoteprotocol.StrictJSON(envelope.Payload); !ok || json.Unmarshal(envelope.Payload, &payload) != nil {
		d.t.Fatalf("reply payload %s", envelope.Payload)
	}
	if request["operation"] == "session.open" {
		payload["sessionId"] = reply["sessionId"]
	}
	return payload
}

// append sends one request through a message service with operations and
// returns the verified reply payload.
func (d *ownerDoor) append(operations *Operations, wire map[string]any) map[string]any {
	d.t.Helper()
	transport := session.NewMessageService(d.sessions, 65536, operations)
	response, err := transport.Append(d.t.Context(), d.requestOrigin(), encode(d.t, wire))
	if err != nil {
		d.t.Fatalf("%v closed: %v", wire["operation"], err)
	}
	return d.verifyReply(d.reply(response), wire)
}

// oracle is test-only state preparation beside the store.
func (d *ownerDoor) oracle(query string, values ...any) {
	d.t.Helper()
	db := d.raw()
	defer db.Close()
	if _, err := db.Exec(query, values...); err != nil {
		d.t.Fatal(err)
	}
}

func (d *ownerDoor) raw() *sql.DB {
	d.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(d.root, "remote", "remote.db"))
	if err != nil {
		d.t.Fatal(err)
	}
	return db
}

func (d *ownerDoor) count(query string, values ...any) int {
	d.t.Helper()
	db := d.raw()
	defer db.Close()
	var count int
	if err := db.QueryRow(query, values...).Scan(&count); err != nil {
		d.t.Fatal(err)
	}
	return count
}

func (d *ownerDoor) owned(id string) remotestore.Owned {
	d.t.Helper()
	var owned remotestore.Owned
	err := d.sessions.WithStoreOnly(func(store *remotestore.Store) error {
		var err error
		owned, err = store.OwnedRecord(d.t.Context(), d.grant, id, uint64(time.Now().UnixMilli()))
		return err
	})
	if err != nil {
		d.t.Fatal(err)
	}
	return owned
}

// sendInput is a client's dispatch.create payload.
func sendInput(id, recipient, message string) []byte {
	return mustJSON(map[string]any{"version": 1, "operation": "dispatch.create", "originator": "anonymous",
		"input": map[string]any{"operationId": id, "recipientIds": []string{recipient}, "message": message, "kind": "request"}})
}

// sendWire is a signed dispatch.create whose envelope ID is the operation ID.
func (d *ownerDoor) sendWire(session string, sequence int, id, recipient, message string) map[string]any {
	wire := d.wire(session, sequence, "dispatch.create", sendInput(id, recipient, message))
	wire["id"] = id
	d.resign(wire)
	return wire
}

func equalJSON(t *testing.T, a, b any) bool {
	t.Helper()
	return bytes.Equal(encode(t, a), encode(t, b))
}

func object_(pairs ...any) map[string]any {
	result := map[string]any{}
	for index := 0; index < len(pairs); index += 2 {
		result[pairs[index].(string)] = pairs[index+1]
	}
	return result
}

// journalTables is the rows of entries, streams, operations and audit, to
// prove a read wrote nothing.
func (d *ownerDoor) journalTables() [4][]string {
	d.t.Helper()
	db := d.raw()
	defer db.Close()
	var tables [4][]string
	for index, table := range []string{"entries", "streams", "operations", "audit"} {
		rows, err := db.Query("SELECT * FROM " + table + " ORDER BY rowid")
		if err != nil {
			d.t.Fatal(err)
		}
		columns, _ := rows.Columns()
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for index := range values {
				pointers[index] = &values[index]
			}
			if err := rows.Scan(pointers...); err != nil {
				d.t.Fatal(err)
			}
			tables[index] = append(tables[index], fmt.Sprintf("%#v", values))
		}
		if err := rows.Close(); err != nil {
			d.t.Fatal(err)
		}
	}
	return tables
}

func (d *ownerDoor) journalSnapshot() string {
	return fmt.Sprint(d.journalTables())
}

func sortedIDs(ids ...string) string {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	return string(mustJSON(sorted))
}
