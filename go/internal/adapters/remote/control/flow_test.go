package control

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objecthub"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/operations"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNamedRestartPhasesMatchAdapterBound(t *testing.T) {
	if StopWait+ServeStartup+StopWait+2*operations.CoreCall+2*RequestWait != 155*time.Second {
		t.Fatal("restart budget drift")
	}
}
func TestLiveDiscoveryRestartAndStopUseOneOwner(t *testing.T) {
	f := fresh(t)
	ctx := t.Context()
	hub, err := objecthub.Open(ctx, f.store, strings.TrimPrefix(origin, "http://"), f.cfg.Prefix)
	check(t, err)
	t.Cleanup(func() {
		if err := hub.Close(); err != nil {
			t.Error(err)
		}
	})
	f.cfg.Objects = hub
	f.cfg.Restart.Registrations = mount.Registrations()
	f.cfg.Diagnostics = func(ms uint64) any { return row{"sinceMs": ms} }
	f.start()
	info, err := os.Lstat(filepath.Join(f.dir, Socket))
	check(t, err)
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	for _, p := range []Projection{Ordinary, Machine, Objects} {
		v, err := f.client.Status(ctx, p)
		check(t, err)
		d := document(v)
		if d.text("origin") != origin || d.text("path") != f.cfg.Prefix {
			t.Fatal(d)
		}
		switch p {
		case Ordinary:
			if len(d) != 3 {
				t.Fatal(d)
			}
		case Machine:
			if d.text("machineId") != f.machine {
				t.Fatal(d)
			}
		case Objects:
			var status []objecthub.Status
			check(t, json.Unmarshal(d["objectChannels"], &status))
			if len(status) != 1 || status[0] != (objecthub.Status{Extension: "colab", State: "unavailable", Reason: "setup"}) || hub.Snapshot()[0] != status[0] {
				t.Fatal(status)
			}
		}
	}
	diag, err := f.client.Diagnostics(ctx, 86400000)
	check(t, err)
	if string(diag["sinceMs"]) != "86400000" {
		t.Fatal(diag)
	}
	snap, err := f.client.RestartSnapshot(ctx)
	check(t, err)
	if snap.WindowID != f.window || !snap.Background || snap.Origin != origin || snap.Path != f.cfg.Prefix {
		t.Fatal(snap)
	}
	var registrations []document
	check(t, json.Unmarshal(snap.Registrations, &registrations))
	if len(registrations) != 1 {
		t.Fatal(registrations)
	}
	ext := registrations[0]
	if len(ext) != 6 || ext.text("name") != "colab" || ext.text("objects") != "local" || string(ext["tunnels"]) != "16" || string(ext["bodyBytes"]) != "65536" || string(ext["replyBytes"]) != "16777216" || string(ext["tunnelIdleMs"]) != "120000" {
		t.Fatal(ext)
	}
	stopped, err := f.client.RestartStop(ctx, f.window)
	check(t, err)
	if !stopped || !f.cfg.Stop.Load() {
		t.Fatal("idle restart not published")
	}
	check(t, f.server.Close())
	check(t, f.server.Close())
	if v, err := f.client.Stop(ctx); v || err != nil {
		t.Fatal(v, err)
	}
	if _, err := os.Lstat(filepath.Join(f.dir, Socket)); !os.IsNotExist(err) {
		t.Fatal("socket retained")
	}
}
func TestStaleBindAndShutdownPreserveReplacement(t *testing.T) {
	f := fresh(t)
	path := filepath.Join(f.dir, Socket)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	check(t, err)
	stale.SetUnlinkOnClose(false)
	check(t, stale.Close())
	check(t, os.Chmod(path, 0600))
	if v, err := f.client.Status(t.Context(), Ordinary); v != nil || err != nil {
		t.Fatal(v, err)
	}
	f.start()
	check(t, os.Rename(path, path+".old"))
	check(t, os.WriteFile(path, []byte("replacement"), 0600))
	check(t, f.server.Close())
	b, err := os.ReadFile(path)
	check(t, err)
	if string(b) != "replacement" {
		t.Fatal("replaced endpoint was unlinked")
	}
}
func (f *fixture) manual() (net.Conn, *bufio.Reader, map[string]any) {
	c := f.connect()
	r := bufio.NewReader(c)
	send(f.t, c, `{"op":"pair"}`)
	offer := receive(f.t, r)
	if offer["event"] != "offer" || offer["ownerPolicyVersion"] != float64(remoteprotocol.OwnerPolicyVersion) || offer["link"] != origin+"/remote/pair#"+strings.ReplaceAll(offer["code"].(string), "-", "") {
		f.t.Fatal("bad owner descriptor")
	}
	return c, r, offer
}
func TestPairingReplacementDisconnectAndStop(t *testing.T) {
	for _, kind := range []string{"replace", "disconnect", "shutdown", "stop"} {
		t.Run(kind, func(t *testing.T) {
			f := fresh(t)
			f.start()
			c, r, _ := f.manual()
			switch kind {
			case "replace":
				_, _, next := f.manual()
				if receive(t, r)["reason"] != "replaced" || f.cfg.Pairing.Descriptor("").OfferID != next["descriptor"].(map[string]any)["offerId"] {
					t.Fatal("stale owner")
				}
			case "disconnect":
				check(t, c.(*net.UnixConn).CloseWrite())
				if receive(t, r)["reason"] != "cancelled" || f.cfg.Pairing.Descriptor("") != nil {
					t.Fatal("orphaned offer")
				}
			default:
				if kind == "stop" {
					ok, err := f.client.Stop(t.Context())
					check(t, err)
					if !ok || !f.cfg.Stop.Load() {
						t.Fatal("stop not published")
					}
				}
				check(t, f.server.Close())
				if e := receive(t, r); e["reason"] != "cancelled" {
					t.Fatal(e)
				}
			}
		})
	}
}
func TestAutomaticOfferReplacesOnlyPriorAutomatic(t *testing.T) {
	f := fresh(t)
	f.start()
	const op = `{"op":"auto-pair","target":"/colab"}`
	a, b := f.call(op), f.call(op)
	if a["offerId"] == b["offerId"] || !strings.HasPrefix(b["link"].(string), origin+"/remote/pair#auto=") {
		t.Fatal("invalid offer")
	}
	for _, x := range []map[string]any{a, b} {
		got := f.call(fmt.Sprintf(`{"op":"auto-cancel","offerId":%q}`, x["offerId"]))
		if got["cancelled"] != true || (f.cfg.Pairing.Descriptor("") == nil) != (x["offerId"] == b["offerId"]) {
			t.Fatal("stale cancellation")
		}
	}
	for _, target := range []string{"//evil/", "/p/a?code=secret", "/p/a#secret", "/../", "/r/secret", "/sdk/pair-offer"} {
		f.refuse(fmt.Sprintf(`{"op":"auto-pair","target":%q}`, target), "REMOTE_INPUT_INVALID")
	}
}

func (f *fixture) packet(offer map[string]any) ([]byte, remoteprotocol.Candidate, [16]byte) {
	t := f.t
	d := offer["descriptor"].(map[string]any)
	if d["address"] != origin+f.cfg.Prefix || d["machineId"] != f.machine || d["windowId"] != f.window {
		t.Fatal("descriptor binding")
	}
	challenge, err := hex.DecodeString(d["serverChallenge"].(string))
	check(t, err)
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{11}, 32))
	e := remoteprotocol.Enrollment{MachineID: f.machine, WindowID: f.window, OfferID: d["offerId"].(string), ServerChallenge: [16]byte(challenge), ClientNonce: [16]byte{3}, Kind: "browser", Origin: origin, Name: "Tablet", PublicKey: [32]byte(key.Public().(ed25519.PublicKey))}
	code, err := remoteprotocol.ParsePairingCode(offer["code"].(string))
	check(t, err)
	transcript, err := e.CanonicalBytes()
	check(t, err)
	mac := remoteprotocol.EnrollmentMAC(code, transcript)
	proof, err := remoteprotocol.PossessionBytes(transcript, mac)
	check(t, err)
	enc := remoteprotocol.EncodeBase64URL
	body, err := json.Marshal(row{"profile": "local-v1", "machineId": f.machine, "windowId": f.window, "offerId": e.OfferID, "serverChallenge": d["serverChallenge"], "clientNonce": hex.EncodeToString(e.ClientNonce[:]), "kind": "browser", "origin": origin, "name": e.Name, "publicKey": enc(e.PublicKey[:]), "mac": enc(mac[:]), "signature": enc(ed25519.Sign(key, proof))})
	check(t, err)
	site := origin
	candidate, err := remoteprotocol.ParseCandidate(body, remoteprotocol.ActiveOffer{MachineID: f.machine, WindowID: f.window, OfferID: e.OfferID, Challenge: e.ServerChallenge, DoorOrigin: origin}, &site)
	check(t, err)
	return body, candidate, code
}
func TestManualConfirmationPersistsExactPolicyAndReceipt(t *testing.T) {
	for _, kind := range []string{"default", "policy", "refuse", "disconnect", "shutdown", "failed commit"} {
		t.Run(kind, func(t *testing.T) {
			f := fresh(t)
			f.start()
			c, r, offer := f.manual()
			body, candidate, code := f.packet(offer)
			site := origin
			result := make(chan pairing.Result, 1)
			go func() { result <- f.cfg.Pairing.Submit(t.Context(), body, &site, false) }()
			v := receive(t, r)
			if v["event"] != "candidate" || v["origin"] != origin || v["kind"] != "browser" || v["name"] != "Tablet" || len(v["words"].([]any)) != 4 {
				t.Fatal(v)
			}
			agent := remoteprotocol.NewID()
			expiry := uint64(time.Now().Add(time.Minute).UnixMilli())
			reason := "paired"
			switch kind {
			case "policy":
				send(t, c, fmt.Sprintf(`{"op":"confirm","policy":{"talk":true,"hold":true,"name":"Owner tablet","agents":[%q],"expiresAtMs":%d}}`, agent, expiry))
			case "refuse":
				send(t, c, `{"op":"refuse"}`)
				reason = "refused"
			case "disconnect":
				check(t, c.(*net.UnixConn).CloseWrite())
				reason = "cancelled"
			case "shutdown":
				check(t, f.server.Close())
				reason = "cancelled"
			case "failed commit":
				check(t, f.store.Close())
				send(t, c, `{"op":"confirm"}`)
				reason = "failed"
			default:
				send(t, c, `{"op":"confirm"}`)
			}
			ended := receive(t, r)
			if ended["reason"] != reason {
				t.Fatal(ended)
			}
			var got pairing.Result
			select {
			case got = <-result:
			case <-time.After(3 * time.Second):
				t.Fatal("waiting device not released")
			}
			if reason != "paired" {
				if got.Outcome != pairing.Refused {
					t.Fatal(got.Outcome)
				}
				if kind != "failed commit" {
					grants, err := f.store.Grants(t.Context())
					check(t, err)
					if len(grants) != 0 {
						t.Fatal("unconfirmed grant")
					}
				}
				return
			}
			id := ended["clientId"].(string)
			grant, ok, err := f.store.Grant(t.Context(), id)
			check(t, err)
			if !ok || ended["memberId"] == nil || got.Outcome != pairing.Receipt {
				t.Fatal(ended)
			}
			proof, err := candidate.ReceiptProof(code, got.Receipt)
			check(t, err)
			if proof != got.Proof {
				t.Fatal("wrong receipt proof")
			}
			replay := f.cfg.Pairing.Submit(t.Context(), body, &site, false)
			if !bytes.Equal(got.Receipt, replay.Receipt) || got.Proof != replay.Proof {
				t.Fatal("lost committed receipt")
			}
			if kind == "policy" {
				if grant.Name != "Owner tablet" || grant.Agents != fmt.Sprintf(`["%s"]`, agent) || grant.Mode != "hold" || *grant.ExpiresAtMs != expiry || len(grant.Scopes) != 5 {
					t.Fatal("incorrect policy")
				}
			} else if grant.Mode != "direct" || len(grant.Scopes) != 4 {
				t.Fatal("bad default")
			}
		})
	}
}
