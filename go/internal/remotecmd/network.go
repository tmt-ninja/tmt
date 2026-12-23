package remotecmd

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/edsig"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

var loginFailed = remoteprotocol.NewError("REMOTE_LOGIN_FAILED", "This device was not enrolled or signed in, because the other side did not confirm it. If the invitation was used or is older than its time, ask the owner for a new one, then run tmt remote login <address>/join again.")

func loginInput(why string) error {
	return remoteprotocol.NewError("REMOTE_LOGIN_FAILED", "This device was not enrolled: "+why+". Run tmt remote login <address>/join and give the part after # of the invitation on standard input or in TMT_REMOTE_INVITE.")
}

func networkCommand(args []string) bool {
	return args[0] == "login" || args[0] == "rotate" || len(args) > 1 && (args[0] == "members" && (args[1] == "invite" || slices.Contains([]string{"confirm", "manage", "guests"}, args[1])) || args[0] == "agents" && args[1] == "create")
}

func runNetwork(args []string, out, stderr *os.File) error {
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--json" })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if args[0] == "login" || args[0] == "rotate" {
		var address, secret string
		if args[0] == "login" {
			if len(args) != 2 {
				return loginInput("the command takes one address")
			}
			address = strings.TrimSuffix(args[1], "/join")
			if !validNetworkAddress(address) {
				return loginInput("the address is not the HTTPS address of an invitation, without the part after #")
			}
			secret, _ = invoke.LookupEnv("TMT_REMOTE_INVITE")
			if secret == "" {
				line, err := bufio.NewReader(io.LimitReader(os.Stdin, 129)).ReadBytes(10)
				if err != nil && err != io.EOF || len(line) > 128 {
					return loginInput("the invitation on standard input could not be read")
				}
				secret = strings.TrimSpace(string(line))
			}
			if _, err := remoteprotocol.ParsePairingCode(secret); err != nil {
				return loginInput("the invitation is missing or incomplete")
			}
		} else if len(args) != 1 {
			return inputError("Nothing was changed: run tmt remote rotate without other words.")
		}
		root, err := discoveryRoot()
		if err != nil {
			return err
		}
		return remotestore.WithDeviceKey(root, func(raw []byte, save func([]byte) error) error {
			return login(ctx, raw, save, address, secret, out, stderr, nil)
		})
	}
	root, err := discoveryRoot()
	if err != nil {
		return err
	}
	client := control.Client{Directory: filepath.Join(root, "remote")}
	request := map[string]any{}
	if args[1] == "confirm" {
		if len(args) != 7 || !remoteprotocol.ValidRemoteID(args[2]) {
			return inputError("No device was confirmed. Run tmt remote members confirm <invite-id> <four words>: the ID that the invitation printed and the four words that the device shows.")
		}
		request = map[string]any{"op": "network.confirm", "inviteId": args[2], "words": strings.Join(args[3:], " ")}
	} else if args[1] == "manage" {
		if len(args) != 4 || !remoteprotocol.ValidRemoteID(args[2]) || args[3] != "on" && args[3] != "off" {
			return invalidMember()
		}
		request = map[string]any{"op": "network.manage", "clientId": args[2], "manages": args[3] == "on"}
	} else if args[1] == "guests" {
		if len(args) != 2 {
			return invalidMember()
		}
		request = map[string]any{"op": "network.guests"}
	} else {
		var in remotestore.InviteRequest
		usage := inputError("Nobody was invited. Run tmt remote members invite <name> [--role owner|user] [--confirm].")
		if args[0] == "agents" {
			usage = inputError("No agent was invited. Run tmt remote agents create <name> [--owner <member-id>] [--confirm].")
			in.Owner = "@owner"
		}
		for i := 2; i < len(args); i++ {
			switch args[i] {
			case "--role", "--owner", "--by":
				flag := args[i]
				i++
				if i == len(args) {
					return usage
				}
				if flag == "--role" && args[0] == "members" && in.Role == "" {
					in.Role = args[i]
				} else if flag == "--owner" && args[0] == "agents" && remoteprotocol.ValidRemoteID(args[i]) {
					in.Owner = args[i]
				} else if flag == "--by" && args[0] == "members" && remoteprotocol.ValidRemoteID(args[i]) {
					in.By = args[i]
				} else {
					return usage
				}
			case "--confirm":
				in.Confirm = true
			default:
				if strings.HasPrefix(args[i], "-") || in.Name != "" {
					return usage
				}
				in.Name = args[i]
			}
		}
		if !remoteprotocol.ValidDeviceName(in.Name) {
			return usage
		}
		request = map[string]any{"op": "network.invite", "input": in}
	}
	reply, err := client.Request(ctx, request)
	if err != nil {
		return err
	}
	if reply == nil {
		return remoteprotocol.NewError("REMOTE_NOT_RUNNING", "Nothing was changed, because Remote is not running. "+control.NetworkStart)
	}
	return writeJSON(out, reply)
}

func validNetworkAddress(address string) bool {
	origin, path, ok := strings.Cut(address, "/r/")
	return ok && remoteprotocol.NetworkOrigin(origin) && remotestore.ValidRoutePrefix("/r/"+path)
}

type deviceKey struct {
	Address, Machine, Window, Client string
	MachineKey                       []byte
	Seed                             []byte
	transport                        http.RoundTripper
}

type deviceFile struct {
	Current *deviceKey
	Pending *deviceKey
}

func (d *deviceKey) origin() string { origin, _, _ := strings.Cut(d.Address, "/r/"); return origin }

func (d *deviceKey) post(ctx context.Context, path string, value any) ([]byte, int, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, 0, loginFailed
	}
	req, err := http.NewRequestWithContext(ctx, "POST", d.Address+path, strings.NewReader(string(raw)))
	if err != nil {
		return nil, 0, loginFailed
	}
	req.Header.Set("Origin", d.origin())
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: d.transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, loginFailed
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, remoteprotocol.PairBodyBytes+1))
	if err != nil || len(body) > remoteprotocol.PairBodyBytes || resp.StatusCode != 200 && resp.StatusCode != 202 {
		return nil, 0, loginFailed
	}
	return body, resp.StatusCode, nil
}

func nonce() string { var b [16]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }

func (d *deviceKey) signed(ctx context.Context, session, operation string, payload any) (remoteprotocol.Envelope, error) {
	var empty remoteprotocol.Envelope
	if !validNetworkAddress(d.Address) || len(d.Seed) != ed25519.SeedSize || len(d.MachineKey) != ed25519.PublicKeySize {
		return empty, loginFailed
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return empty, err
	}
	e := remoteprotocol.Envelope{Kind: "request", ID: remoteprotocol.NewID(), MachineID: d.Machine, WindowID: d.Window, ClientID: d.Client, Origin: d.origin(), SessionID: session, Sequence: "1", TimestampMs: uint64(time.Now().UnixMilli()), Operation: operation, Payload: body}
	if session == "new" {
		e.Kind = "control"
		e.Sequence = "0"
	}
	frame, err := e.CanonicalBytes()
	if err != nil {
		return empty, loginFailed
	}
	signature := ed25519.Sign(ed25519.NewKeyFromSeed(d.Seed), frame)
	request := map[string]any{"version": 1, "profile": "local-v1", "kind": e.Kind, "id": e.ID, "correlationId": nil, "machineId": d.Machine, "windowId": d.Window, "clientId": d.Client, "sessionId": session, "sequence": e.Sequence, "timestampMs": e.TimestampMs, "origin": e.Origin, "operation": operation, "payload": remoteprotocol.EncodeBase64URL(body), "signature": remoteprotocol.EncodeBase64URL(signature)}
	raw, _, err := d.post(ctx, "/append", request)
	if err != nil {
		return empty, err
	}
	msg, ok := remoteprotocol.DecodeAnySignedMessage(raw, remoteprotocol.PairBodyBytes)
	if !ok || !edsig.Verify(d.MachineKey, msg.SigningBytes(), msg.Signature[:]) {
		return empty, loginFailed
	}
	reply := msg.Envelope()
	if reply.Kind != "response" || reply.CorrelationID == nil || *reply.CorrelationID != e.ID || reply.MachineID != d.Machine || reply.ClientID != d.Client || reply.WindowID != d.Window || reply.Origin != e.Origin || reply.Operation != operation || !(session == "new" && reply.SessionID == "new") && !remoteprotocol.ValidRemoteID(reply.SessionID) || session != "new" && reply.SessionID != session {
		return empty, loginFailed
	}
	return reply, nil
}

func (d *deviceKey) open(ctx context.Context) (string, error) {
	reply, err := d.signed(ctx, "new", "session.open", map[string]string{"clientNonce": nonce()})
	if err != nil {
		return "", err
	}
	var result fields
	if reply.SessionID == "new" && json.Unmarshal(reply.Payload, &result) == nil {
		reason := result.object("error")
		if reason.text("code") != "REMOTE_WINDOW_CHANGED" || !remoteprotocol.ValidRemoteID(reason.text("windowId")) {
			return "", loginFailed
		}
		d.Window = reason.text("windowId")
		reply, err = d.signed(ctx, "new", "session.open", map[string]string{"clientNonce": nonce()})
		if err != nil || reply.SessionID == "new" {
			return "", loginFailed
		}
	}
	if json.Unmarshal(reply.Payload, &result) != nil || result.text("sessionId") != reply.SessionID || reply.Sequence != "1" {
		return "", loginFailed
	}
	return reply.SessionID, nil
}

func login(ctx context.Context, raw []byte, save func([]byte) error, address, secret string, out, stderr *os.File, transport http.RoundTripper) error {
	var file deviceFile
	if len(raw) > 0 && json.Unmarshal(raw, &file, json.RejectUnknownMembers(true)) != nil {
		return loginFailed
	}
	if file.Current != nil {
		file.Current.transport = transport
	}
	if file.Pending != nil {
		file.Pending.transport = transport
	}
	persist := func() error {
		b, err := json.Marshal(file)
		if err != nil {
			return err
		}
		return save(b)
	}
	publish := func() error {
		file.Current, file.Pending = file.Pending, nil
		if err := persist(); err != nil {
			return err
		}
		return writeJSON(out, map[string]string{"deviceId": file.Current.Client, "address": file.Current.Address})
	}
	if file.Pending != nil {
		if _, err := file.Pending.open(ctx); err == nil {
			return publish()
		}
	}
	if address == "" {
		old := file.Current
		if old == nil {
			return remoteprotocol.NewError("REMOTE_LOGIN_FAILED", "No key was replaced, because this device is not enrolled anywhere. Ask an owner for an invitation, then run tmt remote login <address>/join.")
		}
		session, err := old.open(ctx)
		if err != nil {
			return err
		}
		reply, err := old.signed(ctx, session, "network.invite", remotestore.InviteRequest{Self: true, Rotate: true})
		var result fields
		if err != nil || json.Unmarshal(reply.Payload, &result) != nil {
			return loginFailed
		}
		link, code, ok := strings.Cut(result.text("url"), "#")
		if !ok || link != old.Address+"/join" {
			return loginFailed
		}
		address, secret = old.Address, code
	} else if file.Current != nil {
		return inputError("Nothing was changed, because this device is already enrolled at " + file.Current.Address + ". To replace its key there, run tmt remote rotate.")
	}
	d := &deviceKey{transport: transport, Address: address, Seed: make([]byte, ed25519.SeedSize)}
	rand.Read(d.Seed)
	pending := func() error { file.Pending = d; return persist() }
	if err := d.enrol(ctx, secret, stderr, pending, file.Current); err != nil {
		return err
	}
	if _, err := d.open(ctx); err != nil {
		return err
	}
	return publish()
}

func (d *deviceKey) enrol(ctx context.Context, secret string, stderr *os.File, stage func() error, old *deviceKey) error {
	code, err := remoteprotocol.ParsePairingCode(secret)
	if err != nil {
		return loginFailed
	}
	raw, _, err := d.post(ctx, "/pair", map[string]string{"secret": secret})
	var desc pairing.Descriptor
	if err != nil || json.Unmarshal(raw, &desc, json.RejectUnknownMembers(true)) != nil || desc.Profile != "local-v1" || desc.Binding != "network-https" || desc.Address != d.Address {
		return loginFailed
	}
	challenge, err := hex.DecodeString(desc.ServerChallenge)
	if err != nil || len(challenge) != 16 {
		return loginFailed
	}
	d.Machine, d.Window, d.Client = desc.MachineID, desc.WindowID, desc.OfferID
	key := ed25519.NewKeyFromSeed(d.Seed)
	pub := [32]byte(key.Public().(ed25519.PublicKey))
	e := remoteprotocol.Enrollment{MachineID: d.Machine, WindowID: d.Window, OfferID: d.Client, ServerChallenge: [16]byte(challenge), Kind: "cli", Name: "CLI", Origin: d.origin(), PublicKey: pub}
	rand.Read(e.ClientNonce[:])
	transcript, err := e.CanonicalBytes()
	if err != nil {
		return loginFailed
	}
	mac := remoteprotocol.EnrollmentMAC(code, transcript)
	proof, err := remoteprotocol.PossessionBytes(transcript, mac)
	if err != nil {
		return loginFailed
	}
	enc := remoteprotocol.EncodeBase64URL
	candidate := map[string]string{"profile": "local-v1", "machineId": d.Machine, "windowId": d.Window, "offerId": d.Client, "serverChallenge": desc.ServerChallenge, "clientNonce": hex.EncodeToString(e.ClientNonce[:]), "kind": e.Kind, "origin": e.Origin, "name": e.Name, "publicKey": enc(pub[:]), "mac": enc(mac[:]), "signature": enc(ed25519.Sign(key, proof))}
	if old != nil {
		if old.Machine != d.Machine {
			return loginFailed
		}
		d.MachineKey = old.MachineKey
		if err := stage(); err != nil {
			return err
		}
	}
	words, err := remoteprotocol.FingerprintWords(pub)
	if err != nil {
		return loginFailed
	}
	fmt.Fprintln(stderr, "Device comparison words", strings.Join(words[:], " "))
	for {
		body, status, err := d.post(ctx, "/pair", map[string]any{"secret": secret, "candidate": candidate})
		if err != nil {
			return err
		}
		if status == 202 {
			continue
		}
		var answer fields
		if json.Unmarshal(body, &answer) != nil {
			return loginFailed
		}
		receipt, err := base64.RawURLEncoding.Strict().DecodeString(answer.text("receipt"))
		if err != nil {
			return loginFailed
		}
		serverProof, err := remoteprotocol.DecodeBinary(answer.text("serverProof"), 32)
		responseKey, keyErr := remoteprotocol.ResponseKey(code, transcript)
		if err != nil || keyErr != nil || !remoteprotocol.VerifyServerProof(responseKey, receipt, serverProof) {
			return loginFailed
		}
		var record fields
		if json.Unmarshal(receipt, &record) != nil {
			return loginFailed
		}
		grant := record.object("grant")
		if grant.text("machineId") != d.Machine || grant.text("profile") != "local-v1" || grant.text("clientId") != d.Client || grant.text("origin") != e.Origin || grant.text("kind") != "cli" || grant.text("publicKey") != enc(pub[:]) || string(grant["disabled"]) != "false" || string(grant["scopes"]) != "[\"ext.use\"]" || string(grant["agents"]) != "[]" {
			return loginFailed
		}
		if old != nil && record.text("machinePublicKey") != enc(old.MachineKey) {
			return loginFailed
		}
		d.MachineKey, err = remoteprotocol.DecodeBinary(record.text("machinePublicKey"), 32)
		if err != nil {
			return loginFailed
		}
		return stage()
	}
}
