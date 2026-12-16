package colabcmd

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestShareRequiresConfirmationAtObservedRevision(t *testing.T) {
	c, run := testLocalCommand(t)
	buf := c.out.(*bytes.Buffer)
	id := run("page", "create", "--title", "Review", "--no-open")["pageId"].(string)
	refuse := func(kind, mode string) {
		t.Helper()
		buf.Reset()
		err := c.local(t.Context(), []string{"share", kind, id, mode})
		if err == nil || err.Error() != "COLAB_CONFIRMATION_REQUIRED" || buf.Len() != 0 {
			t.Fatalf("%s %s: %v", kind, mode, err)
		}
	}
	refuse("mode", "link")
	receipt := run("share", "mode", id[:8], "link", "--yes")
	if len(receipt) != 4 || receipt["pageId"] != id || receipt["membershipHead"].(object)["statementHash"] == nil {
		t.Fatal(receipt)
	}
	s := serveLocalCommand(t, c)
	verify := func(mode, history string) string {
		t.Helper()
		got, err := s.Catalog(t.Context())
		if err != nil || len(got.Pages) != 1 || got.Pages[0].Sharing != mode || got.Pages[0].History != history {
			t.Fatalf("%+v %v", got, err)
		}
		return got.Revision
	}
	rev := verify("link", "shared")
	refuse("mode", "public")
	if verify("link", "shared") != rev {
		t.Fatal("refused change advanced the head")
	}
	receipt = run("share", "mode", id, "private")
	if receipt["expectedRevision"] != rev || receipt["membershipHead"].(object)["revision"] != verify("private", "shared") {
		t.Fatal(receipt)
	}
	if _, _, err := serve.Manage(t.Context(), c.root, c.exe, serve.Management{Space: s.Space(), Page: id, Revision: rev, Operation: "page.share", ID: newID()}); !errors.Is(err, colabstore.ErrConflict) {
		t.Fatalf("stale selection: %v", err)
	}
	run("share", "history", id, "current")
	verify("private", "current")
	refuse("history", "shared")
	run("share", "history", id, "shared", "--yes")
	verify("private", "shared")
}

func TestArchiveAndRetryAcrossServe(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Review", "--no-open")["pageId"].(string)
	original := run("unarchive", id)
	if original["changed"] != false {
		t.Fatal(original)
	}
	rev := original["membershipHead"].(object)["revision"].(string)
	op := newID()
	args := []string{"archive", id[:8], "--operation-id", op, "--expected-revision", rev}
	first := run(args...)
	if first["operationId"] != op || first["pageId"] != id {
		t.Fatal(first)
	}
	s := serveLocalCommand(t, c)
	verify := func(archived bool, ack object) {
		t.Helper()
		catalog, err := s.Catalog(t.Context())
		if err != nil || len(catalog.Pages) != 1 || catalog.Pages[0].Archived != archived || catalog.Revision != ack["membershipHead"].(object)["revision"] {
			t.Fatal(catalog, err)
		}
	}
	verify(true, first)
	if got := run("page", "read", id); got["meta"].(object)["title"] != "Review" {
		t.Fatal(got)
	}
	for _, bad := range [][]string{
		{"archive", id}, {"page", "title", id, "Forbidden"}, {"share", "mode", id, "link", "--yes"}, {"share", "history", id, "current"},
		{"unarchive", id, "--operation-id", op, "--expected-revision", rev},
		{"unarchive", id, "--operation-id", newID(), "--expected-revision", rev},
	} {
		if err := c.local(t.Context(), bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	verify(true, first)
	restored := run("unarchive", id)
	verify(false, restored)
	replay := run(args...)
	if !reflect.DeepEqual(first, replay) {
		t.Fatal(first, replay)
	}
	verify(false, restored)
	if run("unarchive", id)["changed"] != false {
		t.Fatal("unarchive repeated")
	}
	run("page", "title", id, "Restored")
	if run("page", "read", id)["meta"].(object)["title"] != "Restored" {
		t.Fatal("not writable after unarchive")
	}
}

func serveLocalCommand(t *testing.T, c *command) *serve.Server {
	t.Helper()
	s, err := serve.Bind(t.Context(), c.root, c.exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Run(t.Context(), "attached") }()
	t.Cleanup(func() {
		s.Stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return s
}

func memberKeys(t *testing.T) (string, string) {
	t.Helper()
	sign, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(sign), base64.RawURLEncoding.EncodeToString(enc.PublicKey().Bytes())
}

func memberAuthority(t *testing.T, c *command, id string) *colabmodel.Authority {
	t.Helper()
	var a *colabmodel.Authority
	err := serve.ReadLocal(t.Context(), c.root, c.exe, func(o *page.Owner) error {
		snap, err := o.Store.Snapshot(t.Context(), o.Key, id)
		if err == nil {
			a = snap.Authority
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestShareMemberConfirmationRotationAndReplay(t *testing.T) {
	for _, mode := range []string{"offline", "served"} {
		t.Run(mode, func(t *testing.T) {
			c, run := testLocalCommand(t)
			id := run("page", "create", "--title", "Review", "--no-open")["pageId"].(string)
			run("share", "history", id, "current")
			if mode == "served" {
				serveLocalCommand(t, c)
			}
			member, operation := newID(), newID()
			sign, enc := memberKeys(t)
			head := func() *colabmodel.Authority { return memberAuthority(t, c, id) }
			before := head()
			add := []string{"share", "member", "add", id[:8], member, "viewer", "--sign-key", sign, "--enc-key", enc, "--operation-id", operation, "--expected-revision", before.PublicationHead().Revision}
			refuse := func(args []string, code string) {
				t.Helper()
				prev := head().PublicationHead()
				if err := c.local(t.Context(), args); err == nil || err.Error() != code {
					t.Fatal(code, err)
				}
				if !reflect.DeepEqual(prev, head().PublicationHead()) {
					t.Fatal("refusal changed head")
				}
			}
			refuse(add, "COLAB_CONFIRMATION_REQUIRED")
			// The first two base64url digits of a public key can both be hyphens.
			dashed := append([]string{}, add...)
			dashed[9] = "--" + enc[2:]
			refuse(dashed, "COLAB_CONFIRMATION_REQUIRED")
			bad := append([]string{}, add...)
			bad[9] = base64.RawURLEncoding.EncodeToString(make([]byte, 32))
			if err := c.local(t.Context(), append(bad, "--yes")); !errors.Is(err, errInputInvalid) {
				t.Fatal(err)
			}
			added := run(append(add, "--yes")...)
			got := head()
			g, ok := got.Principal("member", member)
			if !ok || g.Role != "viewer" || g.Revoked || got.Policy.Epoch != before.Policy.Epoch+1 || added["operationId"] != operation || added["membershipHead"].(object)["revision"] != got.PublicationHead().Revision {
				t.Fatal(added, g)
			}
			if again := run(append(add, "--yes")...); !reflect.DeepEqual(added, again) {
				t.Fatal(again)
			}
			bad = append([]string{}, add...)
			bad[5] = "editor"
			if err := c.local(t.Context(), append(bad, "--yes")); !errors.Is(err, colabstore.ErrConflict) {
				t.Fatal("changed retry accepted")
			}
			role := []string{"share", "member", "role", id, member, "editor"}
			refuse(role, "COLAB_CONFIRMATION_REQUIRED")
			run(append(role, "--yes")...)
			if g, _ := head().Principal("member", member); g.Role != "editor" {
				t.Fatal(g)
			}
			run("share", "member", "role", id, member, "commenter")
			prior := head()
			if g, _ := prior.Principal("member", member); g.Role != "commenter" || prior.Policy.Epoch != got.Policy.Epoch {
				t.Fatal(g)
			}
			remove := []string{"share", "member", "remove", id, member, "--operation-id", newID(), "--expected-revision", prior.PublicationHead().Revision}
			removed := run(remove...)
			if again := run(remove...); !reflect.DeepEqual(removed, again) {
				t.Fatal(again)
			}
			final := head()
			if g, _ := final.Principal("member", member); !g.Revoked || final.Policy.Epoch != prior.Policy.Epoch+1 {
				t.Fatal(g)
			}
		})
	}
}

func TestShareMemberUsesFullAssignment(t *testing.T) {
	c, run := testLocalCommand(t)
	first := run("page", "create", "--title", "A", "--no-open")["pageId"].(string)
	second := run("page", "create", "--title", "B", "--no-open")["pageId"].(string)
	sign, enc := memberKeys(t)
	member := newID()
	a := memberAuthority(t, c, first)
	// Signed assignments use strictly increasing page IDs, independent of creation order.
	if first > second {
		first, second = second, first
	}
	add := func(pages []string) error {
		t.Helper()
		payload, err := json.Marshal(object{"memberId": member, "role": "viewer", "pages": pages, "signKey": sign, "encKey": enc})
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = serve.Manage(t.Context(), c.root, c.exe, serve.Management{Space: a.Space, Page: first, ID: newID(), Operation: "member.add", Revision: a.PublicationHead().Revision, Payload: base64.RawURLEncoding.EncodeToString(payload)})
		return err
	}
	if err := add([]string{second, first}); !errors.Is(err, colabmodel.ErrInvalid) {
		t.Fatalf("noncanonical assignment: %v", err)
	}
	if err := add([]string{first, second}); err != nil {
		t.Fatal(err)
	}
	serveLocalCommand(t, c)
	run("share", "member", "role", second, member, "editor", "--yes")
	if g, _ := memberAuthority(t, c, first).Principal("member", member); g.Role != "editor" || !reflect.DeepEqual(g.Pages, []string{first, second}) {
		t.Fatal(g)
	}
	partial, err := json.Marshal(object{"memberId": member, "pages": []string{first}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = serve.Manage(t.Context(), c.root, c.exe, serve.Management{Space: a.Space, Page: first, ID: newID(), Operation: "member.remove", Revision: memberAuthority(t, c, first).PublicationHead().Revision, Payload: base64.RawURLEncoding.EncodeToString(partial)})
	if !errors.Is(err, colabstore.ErrDenied) {
		t.Fatalf("partial removal: %v", err)
	}
	run("share", "member", "remove", first, member)
	for _, id := range []string{first, second} {
		got := memberAuthority(t, c, id)
		if g, _ := got.Principal("member", member); !g.Revoked || got.Policy.Epoch != 2 {
			t.Fatal(g, got.Policy.Epoch)
		}
	}
}
