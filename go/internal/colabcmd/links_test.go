package colabcmd

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestShareLinkAddResetAndRemove(t *testing.T) {
	c, run := testLocalCommand(t)
	buf := c.out.(*bytes.Buffer)
	id := run("page", "create", "--title", "Shared", "--no-open")["pageId"].(string)
	run("share", "mode", id, "link", "--yes")
	buf.Reset()
	if err := c.local(t.Context(), []string{"share", "link", "add", id}); err == nil || err.Error() != "COLAB_CONFIRMATION_REQUIRED" || buf.Len() != 0 {
		t.Fatal("add without --yes", err)
	}
	snapshot := func() *colabmodel.Authority {
		t.Helper()
		var a *colabmodel.Authority
		if err := serve.ReadLocal(t.Context(), c.root, c.exe, func(o *page.Owner) error {
			snap, err := o.Store.Snapshot(t.Context(), o.Key, id)
			if snap != nil {
				a = snap.Authority
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return a
	}
	// The reader link's fragment carries everything a reader derives its device from.
	reader := func(out object) (*colabmodel.CertificateChain, string) {
		t.Helper()
		path := out["readerPath"].(string)
		link := out["linkId"].(string)
		if !strings.HasPrefix(path, "/read/"+link+"#") {
			t.Fatal(path)
		}
		f, err := url.ParseQuery(path[strings.Index(path, "#")+1:])
		if err != nil || f.Get("page") != id || f.Get("link") != link || f.Get("role") != "viewer" || f.Get("rev") != out["membershipHead"].(object)["revision"] {
			t.Fatal(path, err)
		}
		seed, ok := colabmodel.Binary(f.Get("seed"), 32)
		hash, valid := colabmodel.Binary(f.Get("st"), 32)
		if !ok || !valid {
			t.Fatal(path)
		}
		chain, err := colabmodel.LinkDeviceChain([32]byte(seed), f.Get("space"), link, f.Get("rev"), [32]byte(hash), colabmodel.LinkDoor)
		if err != nil {
			t.Fatal(err)
		}
		return chain, link
	}
	now := uint64(time.Now().UnixMilli())
	added := run("share", "link", "add", id[:8], "--yes")
	first, link := reader(added)
	a := snapshot()
	if _, _, err := a.LinkReader(first, now); err != nil {
		t.Fatal("added link does not admit its reader", err)
	}
	epoch := a.Policy.Epoch
	if added["readerUrl"] != nil {
		t.Fatal("a reader URL without a running door", added["readerUrl"])
	}
	// With a door running, the same link is printed under its origin.
	c.core = filepath.Join(t.TempDir(), "fixture-core")
	if err := os.WriteFile(c.core, []byte(`#!/bin/sh
[ "$*" = "remote status --machine --json" ] && echo '{"running":true,"origin":"http://127.0.0.1:8888","path":"/r/abcdefghijklmnop","machineId":"55555555-5555-4555-8555-555555555555"}'
`), 0o700); err != nil {
		t.Fatal(err)
	}
	reset := run("share", "link", "reset", id, link, "--yes")
	if reset["readerUrl"] != "http://127.0.0.1:8888"+reset["readerPath"].(string) {
		t.Fatal("reader URL", reset["readerUrl"])
	}
	second, next := reader(reset)
	a = snapshot()
	if next == link || a.Policy.Epoch != epoch {
		t.Fatal("reset kept the link or changed the key before a write", reset)
	}
	if _, _, err := a.LinkReader(first, now); err == nil {
		t.Fatal("reset link still reads")
	}
	if _, _, err := a.LinkReader(second, now); err != nil {
		t.Fatal("replacement does not read", err)
	}
	for _, verb := range []string{"ls", "list"} {
		listed := run("share", "link", verb, id[:8])
		rows := listed["links"].([]any)
		if len(listed) != 3 || listed["pageId"] != id || listed["membershipHead"].(object)["statementHash"] != reset["membershipHead"].(object)["statementHash"] || len(rows) != 2 {
			t.Fatal("wrong page or membership head")
		}
		seen := map[string]bool{}
		for _, raw := range rows {
			row := raw.(object)
			pages := row["pages"].([]any)
			if len(row) != 4 || row["role"] != "viewer" || len(pages) != 1 || pages[0] != id {
				t.Fatal("unexpected public link fields")
			}
			seen[row["id"].(string)] = row["revoked"].(bool)
		}
		if !seen[link] || seen[next] || len(seen) != 2 {
			t.Fatal("listing lost replacement or revocation")
		}
	}
	run("page", "title", id, "After the reset")
	if a = snapshot(); a.Policy.Epoch != epoch+1 {
		t.Fatal("the write kept the old key", a.Policy.Epoch)
	}
	if _, _, err := a.LinkReader(second, now); err != nil {
		t.Fatal("replacement does not read", err)
	}
	removed := run("share", "link", "remove", id, next, "--yes")
	if removed["readerPath"] != nil || removed["linkId"] != next {
		t.Fatal(removed)
	}
	a = snapshot()
	if _, _, err := a.LinkReader(second, now); err == nil {
		t.Fatal("a removed link was admitted")
	}
	run("page", "title", id, "After the removal")
	a = snapshot()
	if _, _, err := a.LinkReader(second, now); err == nil || a.Policy.Epoch != epoch+2 {
		t.Fatal("removed link still reads", err)
	}
	if err := c.local(t.Context(), []string{"share", "link", "remove", id, next}); err == nil {
		t.Fatal("removed a link twice")
	}
	// Narrowing to private revokes every live link on the page and advances
	// its epoch in the same change; widening again keeps the epoch.
	third, _ := reader(run("share", "link", "add", id, "--yes"))
	a = snapshot()
	if _, _, err := a.LinkReader(third, now); err != nil {
		t.Fatal("new link does not read", err)
	}
	run("share", "mode", id, "private", "--yes")
	a = snapshot()
	if a.Policy.Epoch != epoch+3 || a.Policy.Link {
		t.Fatal("narrowing kept the epoch", a.Policy.Epoch, epoch)
	}
	run("share", "mode", id, "link", "--yes")
	a = snapshot()
	if _, _, err := a.LinkReader(third, now); err == nil || a.Policy.Epoch != epoch+3 {
		t.Fatal("a narrowed link reads again or widening rotated", err, a.Policy.Epoch)
	}
}

func TestPrivateLinkSeedInput(t *testing.T) {
	c, _ := testLocalCommand(t)
	seed := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32))
	file := filepath.Join(t.TempDir(), "seed")
	if err := os.WriteFile(file, []byte(seed+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := c.linkSeed(file); err != nil || got != seed {
		t.Fatal("private seed rejected", err)
	}
	if err := os.Symlink(file, file+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.linkSeed(file + ".link"); !errors.Is(err, errInputInvalid) {
		t.Fatal("symlink admitted", err)
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.linkSeed(file); !errors.Is(err, errInputInvalid) {
		t.Fatal("public file admitted", err)
	}
	for _, value := range []string{seed + "=", seed + " ", seed[:40], seed + strings.Repeat("\n", 16384)} {
		c.stdin = strings.NewReader(value)
		if _, err := c.linkSeed("-"); !errors.Is(err, errInputInvalid) || strings.Contains(err.Error(), seed) {
			t.Fatal("invalid input was accepted or echoed")
		}
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err = w.WriteString(seed + "\n"); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	c.stdin = r
	if got, err := c.linkSeed("-"); err != nil || got != seed {
		t.Fatal("pipe input", err)
	}
}

func TestFrozenShareLink(t *testing.T) {
	for _, served := range []bool{false, true} {
		t.Run(fmt.Sprint(served), func(t *testing.T) {
			c, run := testLocalCommand(t)
			id := run("page", "create", "--title", "Shared", "--no-open")["pageId"].(string)
			run("share", "mode", id, "link", "--yes")
			if served {
				serveLocalCommand(t, c)
			}
			head := func() string { return run("share", "link", "ls", id)["membershipHead"].(object)["revision"].(string) }
			first, second := newID(), newID()
			seed := func(n byte) string { return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{n}, 32)) }
			exercise := func(args []string, n byte, want string) {
				t.Helper()
				before := head()
				args = append(args, "--operation-id", newID(), "--expected-revision", before)
				if n != 0 {
					args = append(args, "--seed-file", "-", "--yes")
				}
				c.stdin = strings.NewReader(seed(n))
				out := run(args...)
				if out["linkId"] != want || out["expectedRevision"] != before {
					t.Fatal("wrong grant or revision")
				}
				if n != 0 {
					path := out["readerPath"].(string)
					if !strings.Contains(path, "&seed="+seed(n)+"&") || !strings.HasSuffix(path, "&role=commenter") {
						t.Fatal("wrong reader seed or role")
					}
				}
				after := head()
				c.stdin = strings.NewReader(seed(n))
				if again := run(args...); !reflect.DeepEqual(out, again) || head() != after || before == after {
					t.Fatal("retry changed receipt or durable head")
				}
				if n != 0 {
					c.stdin = strings.NewReader(seed(n + 1))
					if err := c.local(t.Context(), args); err == nil || head() != after {
						t.Fatal("different seed replayed")
					}
				}
			}
			exercise([]string{"share", "link", "add", id, "--link-id", first, "--role", "commenter"}, 1, first)
			exercise([]string{"share", "link", "reset", id, first, "--link-id", second}, 2, second)
			exercise([]string{"share", "link", "remove", id, second}, 0, second)
		})
	}
}

func TestFrozenSharePolicy(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Policy", "--no-open")["pageId"].(string)
	head := func() string { return run("share", "link", "ls", id)["membershipHead"].(object)["revision"].(string) }
	history := []string{"share", "--operation-id", newID(), "history", id, "current", "--expected-revision", head()}
	h := run(history...)
	public := []string{"share", "mode", id, "public", "--yes", "--operation-id", newID(), "--expected-revision", head()}
	p := run(public...)
	serveLocalCommand(t, c)
	private := []string{"share", "mode", id, "private", "--operation-id", newID(), "--expected-revision", head()}
	narrowed := run(private...)
	after := head()
	if !reflect.DeepEqual(narrowed, run(private...)) || !reflect.DeepEqual(p, run(public...)) || !reflect.DeepEqual(h, run(history...)) || head() != after {
		t.Fatal("retry did not return original policy receipt")
	}
	for index, value := range map[int]string{3: "link", 6: newID(), 8: "1"} {
		wrong := append([]string(nil), public...)
		wrong[index] = value
		if err := c.local(t.Context(), wrong); err == nil || head() != after {
			t.Fatal("mismatched policy replay", index)
		}
	}
}
