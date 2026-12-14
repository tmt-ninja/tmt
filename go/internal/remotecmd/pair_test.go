package remotecmd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// Drive a real owner subprocess and the opposite door in the hosted paired
// arms. Only the enrolling device is a fixture. No real browser is involved.
func enrollDevice(t *testing.T, ctx context.Context, client string, configure func(*exec.Cmd), first descriptor, explicit bool, run runCommand) (string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	args := []string{"pair", "--json"}
	agent := "11111111-1111-4111-8111-111111111111"
	name := "Other machine"
	if explicit {
		name = "Owner tablet"
		args = append(args, "--talk", "--hold", "--agents", agent, "--expires", "1h", "--name", name)
	}
	proc := exec.CommandContext(ctx, client, args...)
	configure(proc)
	var stderr bytes.Buffer
	proc.Stderr = &stderr
	in, err := proc.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := proc.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := clitest.Start(proc); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			cancel()
			_ = proc.Wait()
		}
	}()
	reader := bufio.NewReader(out)
	next := func(kind string) fields {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		d := checkDocument(t, line)
		if d.text("event") != kind {
			t.Fatalf("expected %s, received %s (%s)", kind, d.text("event"), d.object("error").text("code"))
		}
		return d
	}
	offer := next("offer")
	d := offer.object("descriptor")
	if string(offer["ownerPolicyVersion"]) != "2" || d.text("address") != first.Address || d.text("machineId") != first.Machine || d.text("windowId") != first.Window {
		t.Fatal("wrong pairing owner")
	}
	code, err := remoteprotocol.ParsePairingCode(offer.text("code"))
	if err != nil {
		t.Fatal(err)
	}
	challenge, err := hex.DecodeString(d.text("serverChallenge"))
	if err != nil || len(challenge) != 16 {
		t.Fatal("invalid challenge")
	}
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	e := remoteprotocol.Enrollment{MachineID: first.Machine, WindowID: first.Window, OfferID: d.text("offerId"), ServerChallenge: [16]byte(challenge), ClientNonce: [16]byte{1}, Kind: "cli", Origin: "cli", Name: "Other machine", PublicKey: [32]byte(public)}
	transcript, err := e.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	mac := remoteprotocol.EnrollmentMAC(code, transcript)
	proof, err := remoteprotocol.PossessionBytes(transcript, mac)
	if err != nil {
		t.Fatal(err)
	}
	enc := remoteprotocol.EncodeBase64URL
	body, err := json.Marshal(map[string]any{"profile": "local-v1", "machineId": first.Machine, "windowId": first.Window, "offerId": e.OfferID, "serverChallenge": d.text("serverChallenge"), "clientNonce": hex.EncodeToString(e.ClientNonce[:]), "kind": "cli", "origin": "cli", "name": e.Name, "publicKey": enc(public), "mac": enc(mac[:]), "signature": enc(ed25519.Sign(key, proof))})
	if err != nil {
		t.Fatal(err)
	}
	origin, path, _ := strings.Cut(first.Address, "/r/")
	host := strings.TrimPrefix(origin, "http://")
	conn, err := net.DialTimeout("tcp4", host, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(conn, "POST /r/%s/pair HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", path, host, len(body), body); err != nil {
		t.Fatal(err)
	}
	candidate := next("candidate")
	words, err := remoteprotocol.FingerprintWords(e.PublicKey)
	var got []string
	if err != nil || json.Unmarshal(candidate["words"], &got) != nil || !slices.Equal(got, words[:]) || candidate.text("name") != name {
		t.Fatal("wrong owner preview")
	}
	if explicit {
		until, ok := candidate.number("expiresAtMs")
		left := time.Until(time.UnixMilli(int64(until)))
		if !ok || left < 59*time.Minute || left > time.Hour || candidate.text("proposedName") != e.Name {
			t.Fatal("wrong selected expiry or proposed name")
		}
	} else if string(candidate["expiresAtMs"]) != "null" {
		t.Fatal("default expiry")
	}
	if _, err := io.WriteString(in, "confirm\n"); err != nil {
		t.Fatal(err)
	}
	ended := next("ended")
	err = proc.Wait()
	waited = true
	if err != nil || stderr.Len() != 0 || ended.text("reason") != "paired" {
		t.Fatalf("owner failed: %v, %s", err, ended.text("reason"))
	}
	response, err := io.ReadAll(conn)
	if err != nil || !bytes.HasPrefix(response, []byte("HTTP/1.1 200")) {
		t.Fatalf("enrollment response: %v", err)
	}
	_, payload, _ := strings.Cut(string(response), "\r\n\r\n")
	reply := checkDocument(t, payload)
	receipt, err := base64.RawURLEncoding.Strict().DecodeString(reply.text("receipt"))
	if err != nil {
		t.Fatal(err)
	}
	responseKey, err := remoteprotocol.ResponseKey(code, transcript)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := remoteprotocol.ServerProof(responseKey, receipt)
	if err != nil || enc(expected[:]) != reply.text("serverProof") {
		t.Fatal("receipt proof mismatch")
	}
	grant := checkDocument(t, string(receipt)).object("grant")
	for _, key := range []string{"name", "expiresAtMs"} {
		if !bytes.Equal(ended[key], candidate[key]) || !bytes.Equal(grant[key], candidate[key]) {
			t.Fatalf("changed %s between preview and commit", key)
		}
	}
	member, id := ended.text("memberId"), ended.text("clientId")
	if member == "" || id == "" {
		t.Fatal("missing committed identity")
	}
	m := machineRow(t, run, member)
	delivery := "direct"
	if explicit {
		delivery = "hold"
	}
	if m.text("clientId") != id || m.text("kind") != "cli" || m.text("name") != name || m.text("delivery") != delivery || string(m["sendingScope"]) != strconv.FormatBool(explicit) || !bytes.Equal(m["expiresAtMs"], candidate["expiresAtMs"]) {
		t.Fatal("wrong persisted machine policy")
	}
	return member, id
}

func machineRow(t *testing.T, run runCommand, member string) fields {
	t.Helper()
	d := checkDocument(t, run(true, "members", "machines", member, "--json"))
	var rows []fields
	if json.Unmarshal(d["machines"], &rows) != nil || len(rows) != 1 {
		t.Fatal("expected one machine")
	}
	return rows[0]
}

func verifyLiveMutations(t *testing.T, run runCommand, member, id string) {
	t.Helper()
	change := func(words ...string) fields {
		return checkDocument(t, run(true, append([]string{"members", "--json"}, words...)...))
	}
	renamed := change("rename-machine", id, "Travel laptop")
	if renamed.object("machine").text("name") != "Travel laptop" || string(renamed.object("machine")["revision"]) != "1" {
		t.Fatal("rename failed")
	}
	if string(change("rename-machine", id, "Travel laptop")["changed"]) != "false" {
		t.Fatal("unchanged rename changed state")
	}
	for _, bad := range []string{"", " \ufeff", "a\nb", strings.Repeat("é", 33)} {
		if !strings.Contains(run(false, "members", "rename-machine", id, bad, "--json"), "REMOTE_INPUT_INVALID") {
			t.Error("invalid machine name")
		}
	}
	revision := string(change("rename", member, "Traveler").object("member")["revision"])
	if revision == "" {
		t.Fatal("missing member revision")
	}
	if string(change("sending", member, "on", "--member-revision", revision).object("member")["sendingEnabled"]) != "true" {
		t.Fatal("sending not enabled")
	}
	if !strings.Contains(run(false, "members", "sending", member, "off", "--member-revision", revision, "--json"), "REMOTE_MEMBER_CONFLICT") {
		t.Fatal("stale member effect")
	}
	if !strings.Contains(run(false, "members", "remove-machine", id, "--grant-revision", "0", "--json"), "REMOTE_MEMBER_CONFLICT") {
		t.Fatal("stale grant effect")
	}
	if m := machineRow(t, run, "Traveler"); m.text("name") != "Travel laptop" || string(m["revoked"]) != "false" {
		t.Error("unexpected durable change")
	}
}

func verifyOfflineMutations(t *testing.T, run runCommand, member, id, other, second string) {
	t.Helper()
	if machineRow(t, run, member).text("name") != "Travel laptop" {
		t.Fatal("offline reader lost rename")
	}
	if !strings.Contains(run(true, "members", "remove-machine", id, "--json"), `"revoked":true`) {
		t.Fatal("offline machine removal")
	}
	if !strings.Contains(run(true, "members", "revoke", other, "--json"), `"state":"committed"`) {
		t.Fatal("offline member revocation")
	}
	if m := machineRow(t, run, other); m.text("clientId") != second || string(m["revoked"]) != "true" {
		t.Fatal("offline revocation lost")
	}
	if !strings.Contains(run(true, "members", "undesignate", "--json"), `"designatedClientId":null`) {
		t.Fatal("offline browser recovery")
	}
}
