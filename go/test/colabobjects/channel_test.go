// The harness starts both products. Colab itself has no Remote storage imports.
package colabobjects

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	client "github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objecthub"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }
func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func paired(t *testing.T) (*client.Client, *objecthub.Service) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "c4-")
	check(t, err)
	t.Cleanup(func() { check(t, os.RemoveAll(root)) })
	store, err := remotestore.OpenServing(t.Context(), root)
	check(t, err)
	t.Cleanup(func() { check(t, store.Close()) })
	const host = "127.0.0.1:51234"
	hub, err := objecthub.Open(t.Context(), store, host, "/r/fixture")
	check(t, err)
	t.Cleanup(func() { check(t, hub.Close()) })
	dir := filepath.Join(root, "colab")
	check(t, os.Mkdir(dir, 0700))
	path := filepath.Join(dir, "door.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	check(t, err)
	defer listener.Close()
	check(t, os.Chmod(path, 0600))
	deadline := time.Now().Add(5 * time.Second)
	check(t, listener.SetDeadline(deadline))
	done := make(chan error, 1)
	go func() { _, err := hub.Activate(t.Context(), "colab"); done <- err }()
	conn, err := listener.AcceptUnix()
	check(t, err)
	link, err := carrier.Accept(conn, carrier.Expect{Host: host, Mount: "/r/fixture/x/colab/"}, carrier.ContractBudgets(), deadline)
	check(t, err)
	check(t, <-done)
	c, err := client.New(link)
	check(t, err)
	go func() { done <- c.Run() }()
	t.Cleanup(func() { c.Close(); <-done })
	return c, hub
}

func TestGoHubOwnerAndReader(t *testing.T) {
	c, hub := paired(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	device, err := wire.ParseUuid4("11111111-1111-4111-8111-111111111111")
	check(t, err)
	owner := &objecthub.OwnerBinding{DeviceID: device, GrantRevision: 1, Current: func() (bool, error) { return true, nil }}
	tab := hub.Pending("colab", owner)
	if tab == nil {
		t.Fatal("no origin")
	}
	tab.Establish()
	check(t, c.WaitOrigin(ctx, tab.ID()))
	binding := client.Binding{Context: wire.Context{Kind: wire.ContextOwnerSession, OriginID: tab.ID(), DeviceID: device, GrantRevision: 1}}
	raw, err := os.ReadFile("../../../extensions/tmt-colab/contracts/vectors/attachment-v1.json")
	check(t, err)
	var corpus struct {
		Secret, PublicKey, Plaintext string
		Cases                        []struct{ Name, Input, Payload string }
		ChannelPolicies              []struct {
			Name, PeerEpoch string
			Reference       json.RawMessage
		}
	}
	check(t, json.Unmarshal(raw, &corpus))
	decode := func(s string) []byte { b, err := base64.RawURLEncoding.DecodeString(s); check(t, err); return b }
	var seen int
	for _, policy := range corpus.ChannelPolicies {
		for _, row := range corpus.Cases {
			if row.Name != policy.Name+"-asset" {
				continue
			}
			seen++
			d, err := model.ParseAttachmentDescriptor([]byte(row.Input))
			check(t, err)
			base := "v1:" + strings.Repeat("ab", 32)
			id := device
			id[0] = byte(seen)
			u, err := client.Freeze(d, base, id.String())
			check(t, err)
			target := client.Target{Binding: binding, Current: func(ctx context.Context, got model.AttachmentDescriptor, revision string) error {
				if got != d || revision != base {
					return client.ErrDenied
				}
				return ctx.Err()
			}}
			payload := decode(row.Payload)
			peer, err := c.Peer(client.PeerScope{Binding: binding, Principal: d.AuthorDevice, Space: d.Space, Page: d.Page, Epoch: d.Epoch, Authorize: func(ctx context.Context, method wire.Method, got model.AttachmentDescriptor, revision string) ([32]byte, error) {
				if method == wire.MethodConfig {
					return [32]byte{1}, nil
				}
				return [32]byte{1}, target.Current(ctx, got, revision)
			}})
			check(t, err)
			cfg, err := peer.Config(ctx)
			check(t, err)
			if cfg.Limits.Local {
				t.Fatal("leaked installation quota")
			}
			_, err = peer.Begin(ctx, u)
			check(t, err)
			_, err = peer.Part(ctx, id, 0, payload)
			check(t, err)
			receipt, err := peer.Commit(ctx, id)
			check(t, err)
			if _, err = peer.Part(ctx, id, 0, payload); !errors.Is(err, client.ErrDenied) {
				t.Fatal("committed transfer retained")
			}
			again, err := peer.Status(ctx, u)
			check(t, err)
			if receipt != again {
				t.Fatal("status moved original")
			}
			verified, err := peer.Verify(ctx, u, 0, uint32(len(payload)))
			check(t, err)
			if !bytes.Equal(verified.Bytes.Bytes(), payload) {
				t.Fatal("wrong committed range")
			}
			check(t, c.Resume(ctx, target, u, payload))
			sel, err := model.ParseAttachmentSelector(policy.Reference)
			check(t, err)
			key := client.Asset{Context: d.Context(), Secret: [32]byte(decode(corpus.Secret)), Public: [32]byte(decode(corpus.PublicKey))}
			reader := hub.Pending("colab", nil)
			if reader == nil {
				t.Fatal("no reader")
			}
			reader.Establish()
			check(t, c.WaitOrigin(ctx, reader.ID()))
			b := client.Binding{Reader: true, Context: wire.Context{Kind: wire.ContextMounted, OriginID: reader.ID()}}
			plain, err := c.Read(ctx, b, d, policy.PeerEpoch, sel, key, func(ctx context.Context) error { return ctx.Err() })
			check(t, err)
			if !bytes.Equal(plain, decode(corpus.Plaintext)) {
				t.Fatal("decrypted bytes changed")
			}
			valid := true
			current := func(ctx context.Context) error {
				if !valid {
					return client.ErrDenied
				}
				return ctx.Err()
			}
			mounted, err := c.Peer(client.PeerScope{Binding: b, Space: d.Space, Page: d.Page, Epoch: policy.PeerEpoch,
				Authorize: func(context.Context, wire.Method, model.AttachmentDescriptor, string) ([32]byte, error) {
					return [32]byte{}, client.ErrDenied
				},
				Reference: func(ctx context.Context, got model.AttachmentSelector) (model.AttachmentDescriptor, client.Check, error) {
					if got != sel {
						return model.AttachmentDescriptor{}, nil, client.ErrDenied
					}
					return d, current, current(ctx)
				}})
			check(t, err)
			part, fence, err := mounted.Read(ctx, sel, 1, 3)
			check(t, err)
			if !bytes.Equal(part.Bytes.Bytes(), payload[1:4]) || fence(ctx) != nil {
				t.Fatal("incorrect reader range")
			}
			permit, err := mounted.Mint(ctx, sel)
			check(t, err)
			if c.Confirm(ctx, permit.ID.String(), permit.Proof.String()) != nil || !errors.Is(c.Confirm(ctx, permit.ID.String(), id.String()), client.ErrDenied) {
				t.Fatal("proof not bound")
			}
			valid = false
			if !errors.Is(fence(ctx), client.ErrDenied) {
				t.Fatal("queued read survived revocation")
			}
			if !errors.Is(c.Confirm(ctx, permit.ID.String(), permit.Proof.String()), client.ErrDenied) {
				t.Fatal("stale permit")
			}
			target.Binding = b
			if !errors.Is(c.Resume(ctx, target, u, payload), client.ErrDenied) {
				t.Fatal("reader could upload")
			}
			reader.Close()
		}
	}
	if seen != 2 {
		t.Fatal("missing vectors")
	}
	space, page := "4kph3kmtxo7dinlvoixpw642ozfibd2w", "00000000-0000-4000-8000-000000000002"
	policy := client.Policy{Space: space}
	source := func(ctx context.Context, id string) (client.Policy, error) {
		if id != page {
			return client.Policy{}, client.ErrDenied
		}
		return policy, ctx.Err()
	}
	usage, err := c.Usage(ctx, page, source)
	check(t, err)
	if usage.Entries != 2 {
		t.Fatalf("unexpected usage %+v", usage)
	}
	if !errors.Is(c.RemoveNamespace(ctx, page, source), client.ErrDenied) {
		t.Fatal("missing tombstone admitted")
	}
	policy.Deleted = true
	check(t, c.RemoveNamespace(ctx, page, source))
	after, err := c.Usage(ctx, page, source)
	check(t, err)
	if after.Entries != 0 || after.RetainedIdentities != usage.RetainedIdentities {
		t.Fatal("removal lost identity or leaked charge")
	}
	tab.Close()
}
