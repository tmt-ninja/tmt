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

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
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

func TestRetiredMemberSharingCannotAdvanceTheHead(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Review", "--no-open")["pageId"].(string)
	s := serveLocalCommand(t, c)
	before, err := s.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Use a complete former selection so a malformed key cannot cause the refusal.
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	member, sign, enc := newID(), encode(pub), encode(key.PublicKey().Bytes())
	for _, args := range [][]string{
		{"add", id, member, "viewer", "--sign-key", sign, "--enc-key", enc, "--yes"},
		{"role", id, member, "editor", "--yes"},
		{"remove", id, member},
	} {
		if err := c.local(t.Context(), append([]string{"share", "member"}, args...)); err == nil {
			t.Fatalf("accepted retired member command %s", args[0])
		}
	}
	body, err := json.Marshal(object{"memberId": member, "signKey": sign, "encKey": enc, "role": "viewer", "pages": []string{id}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = serve.Manage(t.Context(), c.root, c.exe, serve.Management{
		Space: s.Space(), Page: id, Operation: "member.add", ID: newID(), Revision: before.Revision, Payload: encode(body),
	})
	if err == nil {
		t.Fatal("accepted retired member operation over owner IPC")
	}
	after, err := s.Catalog(t.Context())
	if err != nil || before.Revision != after.Revision {
		t.Fatalf("owner head %s became %s: %v", before.Revision, after.Revision, err)
	}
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
		{"page", "title", id, "Forbidden"}, {"share", "mode", id, "link", "--yes"}, {"share", "history", id, "current"},
		{"unarchive", id, "--operation-id", op, "--expected-revision", rev},
		{"unarchive", id, "--operation-id", newID(), "--expected-revision", rev},
	} {
		if err := c.local(t.Context(), bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	// Archiving once more has nothing to do, as restoring has (#8835).
	if again := run("archive", id); again["changed"] != false {
		t.Fatal(again)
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
