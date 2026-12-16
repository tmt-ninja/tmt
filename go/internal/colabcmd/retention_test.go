package colabcmd

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestRetentionReadSetAndReplay(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Keep", "--no-open")["pageId"].(string)
	if err := c.settings(t.Context(), []string{"page-expiry", "11"}); err != nil {
		t.Fatal(err)
	}
	read := func() object { return run("retention", id[:8]) }
	before := read()
	p := before["page"].(object)
	if len(before) != 2 || len(p) != 8 || p["pageId"] != id || p["archiveAfterDays"] != float64(11) || p["retentionDays"] == nil || p["expiresAtMs"] != nil {
		t.Fatal(before)
	}
	for _, days := range []string{"0", "-1", "01", "+2", "1.5", "9007199254740992", "Forever", ""} {
		if err := c.local(t.Context(), []string{"retention", id, days}); !errors.Is(err, errInputInvalid) {
			t.Fatal(days, err)
		}
	}
	if got := read(); !reflect.DeepEqual(got, before) {
		t.Fatal(got)
	}
	first := run("retention", id, "7")
	got := read()
	p = got["page"].(object)
	if p["retentionDays"] != float64(7) || p["archiveAfterDays"] != float64(7) || !reflect.DeepEqual(first["membershipHead"], got["membershipHead"]) || first["expectedRevision"] != before["membershipHead"].(object)["revision"] {
		t.Fatal(first, got)
	}
	replay := []string{"retention", id, "7", "--expected-revision", first["expectedRevision"].(string), "--operation-id", first["operationId"].(string)}
	if again := run(replay...); !reflect.DeepEqual(first, again) {
		t.Fatal(again)
	}
	replay[2] = "8"
	if err := c.local(t.Context(), replay); !errors.Is(err, colabstore.ErrConflict) {
		t.Fatal(err)
	}
	if after := read(); !reflect.DeepEqual(after, got) {
		t.Fatal(after)
	}
	serveLocalCommand(t, c)
	run("archive", id)
	run("retention", id, "forever")
	if err := c.settings(t.Context(), []string{"page-expiry", "5"}); err != nil {
		t.Fatal(err)
	}
	p = read()["page"].(object)
	if p["retentionDays"] != nil || p["archiveAtMs"] != nil || p["archiveAfterDays"] != nil {
		t.Fatal(p)
	}
	replay[2] = "7"
	if again := run(replay...); !reflect.DeepEqual(again, first) {
		t.Fatal(again)
	}
	run("unarchive", id)
	if p = read()["page"].(object); p["archiveAfterDays"] != nil {
		t.Fatal(p)
	}
	run("retention", id, "9007199254740991")
	if p = read()["page"].(object); p["retentionDays"] != float64(colabmodel.MaxTimestamp) || p["archiveAtMs"] != nil {
		t.Fatal(p)
	}
}

func TestRetentionHumanSeparatesCloudFromArchive(t *testing.T) {
	var out, stderr bytes.Buffer
	c := command{out: &out, stderr: &stderr}
	now := int64(90 * dayMS)
	expires := now + dayMS
	r := listedPage{CatalogPage: colabstore.CatalogPage{ID: "page", Expires: &expires, Warnings: []string{"expires-soon"}}}
	if err := c.printRetention(r, colabmodel.PublicationHead{Revision: "3"}, now); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"kept forever here · ◷ cloud copy expires in 1 day", "auto-archive", "never", "Expiry never deletes your local copy."} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
	if !strings.Contains(stderr.String(), "page: kept forever here") {
		t.Fatal(stderr.String())
	}
}
