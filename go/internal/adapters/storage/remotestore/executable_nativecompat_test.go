//go:build nativecompat && remotestoreparity

package remotestore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const (
	peerMarker    = "private-remote-store-pair"
	peerGrantID   = "11111111-1111-4111-8111-111111111111"
	peerPort      = 8765
	peerTimestamp = 1_700_000_000_000
	peerChallenge = "Remote store parity"
)

type peerSnapshot struct {
	Machine     string   `json:"machine"`
	Path        string   `json:"path"`
	Port        uint16   `json:"port"`
	Client      string   `json:"client"`
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Origin      string   `json:"origin"`
	Agents      string   `json:"agents"`
	Scopes      []string `json:"scopes"`
	Mode        string   `json:"mode"`
	IssuedAtMs  uint64   `json:"issuedAtMs"`
	Revision    uint64   `json:"revision"`
	Member      string   `json:"member"`
	Role        string   `json:"role"`
	SignatureOK bool     `json:"signatureOk"`
}

func TestRemoteStoreExecutableInterop(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_REMOTE_STORE_NATIVE")
	if !filepath.IsAbs(native) {
		t.Fatal("Remote store parity requires a verified absolute native peer path")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, foreignFirst := range []bool{false, true} {
		name := "Go_then_Rust"
		if foreignFirst {
			name = "Rust_then_Go"
		}
		t.Run(name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, peerMarker), []byte(peerMarker), 0600); err != nil {
				t.Fatal(err)
			}
			first := runStorePeer(t, dir, self, native, foreignFirst, "create")
			second := runStorePeer(t, dir, self, native, !foreignFirst, "reopen")
			again := runStorePeer(t, dir, self, native, foreignFirst, "reopen")
			if !reflect.DeepEqual(first, second) || !reflect.DeepEqual(first, again) {
				t.Fatalf("store changed across executable reopen:\nfirst: %+v\nother: %+v\nagain: %+v", first, second, again)
			}
			if !machineIDShape(first.Machine) || !routePrefixShape(first.Path) || first.Port != peerPort ||
				first.Client != peerGrantID || first.Member != peerGrantID || first.Role != "user" || !first.SignatureOK {
				t.Fatalf("invalid durable store snapshot: %+v", first)
			}
		})
	}
}

func runStorePeer(t *testing.T, dir, self, native string, rust bool, action string) peerSnapshot {
	t.Helper()
	result := filepath.Join(dir, "peer-result.json")
	if err := os.Remove(result); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	program := self
	args := []string{"-test.run=^TestRemoteStorePeer$"}
	if rust {
		program, args = native, nil
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "LC_ALL=C",
		"TMT_HOME=" + filepath.Join(dir, "native"), "TMT_GO_HOME=" + filepath.Join(dir, "go"),
		"TMT_REMOTE_STORE_PEER_ACTION=" + action}
	if output, err := clitest.CombinedOutput(cmd); err != nil {
		t.Fatalf("%s (%s): %v\n%s", program, action, err, output)
	}
	raw, err := os.ReadFile(result)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot peerSnapshot
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		t.Fatalf("peer returned invalid snapshot: %s: %v", raw, err)
	}
	return snapshot
}

// This test is invoked in a separate Go process by the parity parent.
func TestRemoteStorePeer(t *testing.T) {
	action := os.Getenv("TMT_REMOTE_STORE_PEER_ACTION")
	if action == "" {
		t.Skip("only used as a subprocess of TestRemoteStoreExecutableInterop")
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	marker, err := os.ReadFile(filepath.Join(dir, peerMarker))
	if dir != os.Getenv("TMPDIR") || err != nil || string(marker) != peerMarker ||
		(action != "create" && action != "reopen") {
		t.Fatal("Remote peer requires a private marked fixture directory")
	}
	root := filepath.Join(dir, "data")
	if action == "reopen" {
		if port, exists, err := StoppedPort(t.Context(), root); err != nil || !exists || port != peerPort {
			t.Fatalf("existing stopped port = %d, %t, %v", port, exists, err)
		}
	}
	store, err := OpenServing(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	expected, key := fixtureBrowserGrant()
	expected.IssuedAtMs = peerTimestamp
	if action == "create" {
		if err := store.RememberPort(t.Context(), peerPort); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CommitGrant(t.Context(), expected, pairingOffer, sha256.Sum256([]byte("fixture receipt"))); err != nil {
			t.Fatal(err)
		}
	}
	machine, err := store.Machine(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	grant, exists, err := store.Grant(t.Context(), peerGrantID)
	if err != nil || !exists || !reflect.DeepEqual(grant, expected) {
		t.Fatalf("stored grant = %+v, %t, %v; want %+v", grant, exists, err, expected)
	}
	port, exists, err := store.RememberedPort(t.Context())
	if err != nil || !exists || port != peerPort {
		t.Fatalf("stored port = %d, %t, %v", port, exists, err)
	}
	var member, role string
	if err := store.db.QueryRowContext(t.Context(), `SELECT mm.member_id,m.role FROM member_machines mm
		JOIN members m ON m.remote_id=mm.remote_id AND m.member_id=mm.member_id
		WHERE mm.remote_id=?1 AND mm.client_id=?2`, machine.ID, peerGrantID).Scan(&member, &role); err != nil {
		t.Fatal(err)
	}
	signature := ed25519.Sign(key, []byte(peerChallenge))
	snapshot := peerSnapshot{Machine: machine.ID, Path: machine.RoutePrefix, Port: port,
		Client: grant.ClientID, Key: hex.EncodeToString(grant.PublicKey[:]), Name: grant.Name, Origin: grant.Origin,
		Agents: grant.Agents, Scopes: grant.Scopes, Mode: grant.Mode, IssuedAtMs: grant.IssuedAtMs, Revision: grant.Revision,
		Member: member, Role: role, SignatureOK: remoteprotocol.VerifySignature(grant.PublicKey[:], []byte(peerChallenge), signature)}
	body, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "peer-result.json"), body, 0600); err != nil {
		t.Fatal(err)
	}
}
