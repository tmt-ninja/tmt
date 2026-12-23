package remotecmd

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func TestNetworkLoginAndRecovery(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	err := remotestore.WithDoor(ctx, root, nil, func(store *remotestore.Store, key remotestore.MachineKey, _ *os.File) error {
		m, err := store.Machine(ctx)
		if err != nil {
			return err
		}
		window := remoteprotocol.NewID()
		routes, err := door.NewRoutes(4096, m.RoutePrefix)
		if err != nil {
			return err
		}
		var site *door.Site
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, refusal := site.Admit(r); refusal != nil {
				w.WriteHeader(refusal.Status)
				return
			}
			site.ServeHTTP(w, r)
		}))
		origin := "https://" + server.Listener.Addr().String()
		if err := store.BindOrigin(ctx, origin, false); err != nil {
			return err
		}
		sessions := session.New(session.Config{MachineID: m.ID, WindowID: window, DoorOrigin: origin, CookiePath: m.RoutePrefix + "/x/", Key: key, Store: store, Idle: session.Idle})
		invites := &pairing.Invites{Store: store, Machine: m.ID, Window: window, Origin: origin, Prefix: m.RoutePrefix, Key: key.Public(), EndDevice: sessions.EndDevice}
		routes.WithSessions(sessions).WithInvites(invites)
		site = door.NewSite(routes, mount.Config{Root: root, Origin: origin, Prefix: m.RoutePrefix, Sessions: sessions}, door.NewPages(origin, m.ID, window, m.RoutePrefix))
		defer site.Shutdown()
		server.StartTLS()
		defer server.Close()
		owner, err := store.Invite(ctx, origin, nil, remotestore.InviteRequest{Name: "Pat", Role: "owner"})
		if err != nil {
			return err
		}
		invite, err := store.Invite(ctx, origin, nil, remotestore.InviteRequest{Name: "Bot", Owner: owner.Member})
		if err != nil {
			return err
		}
		address := origin + m.RoutePrefix
		out, err := os.CreateTemp(root, "diagnostics")
		if err != nil {
			return err
		}
		defer out.Close()
		clientRoot := t.TempDir()
		run := func(address, secret string, lose bool) error {
			return remotestore.WithDeviceKey(clientRoot, func(raw []byte, save func([]byte) error) error {
				return login(ctx, raw, func(next []byte) error {
					if lose && bytes.Contains(next, []byte(`"Pending":null`)) {
						return io.ErrUnexpectedEOF
					}
					return save(next)
				}, address, secret, out, out, server.Client().Transport)
			})
		}
		if err := run(address, invite.Secret, false); err != nil {
			t.Fatal("login", err)
		}
		read := func() deviceFile {
			path := filepath.Join(clientRoot, "remote", "device.json")
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0600 || bytes.Contains(b, []byte(invite.Secret)) {
				t.Fatal("unsafe key file")
			}
			var file deviceFile
			if json.Unmarshal(b, &file) != nil || file.Current == nil {
				t.Fatal("missing credential")
			}
			file.Current.transport = server.Client().Transport
			return file
		}
		before := read().Current
		before.Window = remoteprotocol.NewID()
		id, err := before.open(ctx)
		if err != nil || before.Window != window {
			t.Fatal("window recovery", err)
		}
		status, err := before.signed(ctx, id, "network.status", map[string]any{})
		if err != nil || !bytes.Contains(status.Payload, []byte(invite.Member)) || !bytes.Contains(status.Payload, []byte("\"kind\":\"agent\"")) || bytes.Contains(status.Payload, []byte(strings.ReplaceAll(invite.Secret, "-", ""))) {
			t.Fatal("wrong agent status", err)
		}
		for _, path := range []string{"/subscribe", "/ack", "/x/colab/comments", "/x/colab/answers", "/x/colab/live"} {
			r := httptest.NewRequest(http.MethodPost, m.RoutePrefix+path, nil)
			r.Header.Set("Origin", origin)
			if strings.HasSuffix(path, "live") {
				r.Method = http.MethodGet
				r.Header.Set("Connection", "Upgrade")
				r.Header.Set("Upgrade", "websocket")
			}
			if _, refusal := site.Admit(r); refusal == nil {
				t.Fatal("network admitted mount", path)
			}
		}
		denied, err := before.signed(ctx, id, "agents.list", map[string]any{})
		if err != nil || !bytes.Contains(denied.Payload, []byte("REMOTE_SCOPE_DENIED")) {
			t.Fatal("missing signed scope refusal", err)
		}
		// Above its limit a member is told why, signed, instead of a bare 404.
		for i := range remotestore.OpenInvitesPerMember + 1 {
			session, err := before.open(ctx)
			if err != nil {
				t.Fatal(err)
			}
			reply, err := before.signed(ctx, session, "network.invite", remotestore.InviteRequest{Self: true})
			if err != nil {
				t.Fatal(err)
			}
			if refused := bytes.Contains(reply.Payload, []byte(remotestore.MemberLimit)) && bytes.Contains(reply.Payload, []byte("No invitation was made")); refused != (i == remotestore.OpenInvitesPerMember) {
				t.Fatalf("invitation %d = %s", i+1, reply.Payload)
			}
		}
		// On a hub a member brings nobody and no other device. The rotation
		// below still replaces this device's own key.
		invites.Hub = true
		for _, in := range []remotestore.InviteRequest{{Name: "Eve"}, {Name: "Eve", Role: "owner"}, {Name: "Eve", Owner: owner.Member}, {Self: true}, {Name: "Eve", By: before.Client}} {
			// The client sends one operation in a session.
			if id, err = before.open(ctx); err != nil {
				t.Fatal(err)
			}
			if reply, err := before.signed(ctx, id, "network.invite", in); err == nil {
				t.Fatalf("a hub answered %+v from the network: %s", in, reply.Payload)
			}
		}
		if err := run("", "", true); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal("rotation did not reach publication", err)
		}
		pending := read().Pending
		if pending == nil {
			t.Fatal("no durable retry")
		}
		if err := run("", "", false); err != nil {
			t.Fatal("recover", err)
		}
		after := read()
		if after.Pending != nil || after.Current.Client != pending.Client || after.Current.Client == before.Client {
			t.Fatal("lost rotation receipt")
		}
		old, ok, err := store.Grant(ctx, before.Client)
		if err != nil || !ok || !old.Disabled {
			t.Fatal("old grant live")
		}
		b, err := os.ReadFile(out.Name())
		if err != nil || bytes.Contains(b, []byte(invite.Secret)) || bytes.Contains(b, []byte(strings.ReplaceAll(invite.Secret, "-", ""))) {
			t.Fatal("invitation in diagnostics")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLoginRefusesASecretInArguments(t *testing.T) {
	root := t.TempDir()
	secret := "AAAAAAAAAAAAAAAAAAAAAAAAAA"
	out, err := os.CreateTemp(root, "result")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if Run([]string{"login", "https://door.example/r/abcdefghijklmnop/join#" + secret}, out, out) == 0 {
		t.Fatal("accepted fragment")
	}
	b, err := os.ReadFile(out.Name())
	if err != nil || bytes.Contains(b, []byte(secret)) {
		t.Fatal("fragment echoed")
	}
}
