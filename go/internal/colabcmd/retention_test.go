package colabcmd

import (
	"bytes"
	"database/sql"
	"errors"
	"path/filepath"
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
	if len(before) != 2 || len(p) != 6 || p["pageId"] != id || p["archiveAfterDays"] != float64(11) || p["retentionDays"] == nil {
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

func TestRetiredCloudRowsDoNotChangeListOrRetention(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Formerly synced", "--no-open")["pageId"].(string)
	run("page", "create", "--title", "Local", "--no-open")
	run("retention", id, "7")
	list := func() []any { return run("ls")["pages"].([]any) }
	before, retention := list(), run("retention", id)["page"].(object)
	for _, field := range []string{"expiresAtMs", "warnings"} {
		if _, ok := retention[field]; ok {
			t.Fatal(field, retention)
		}
	}
	for _, item := range before {
		row := item.(object)
		if _, ok := row["expiresAtMs"]; ok || !reflect.DeepEqual(row["warnings"], []any{}) {
			t.Fatal(row)
		}
	}
	db, err := sql.Open("sqlite", filepath.Join(c.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO cloud_page_rows VALUES (?,'1',0)", id); err != nil {
		t.Fatal(err)
	}
	if got := list(); !reflect.DeepEqual(got, before) {
		t.Fatal(got, before)
	}
	if got := run("retention", id)["page"]; !reflect.DeepEqual(got, retention) {
		t.Fatal(got, retention)
	}
	shown := run("show", id)["page"].(object)
	for _, field := range []string{"expiresAtMs", "warnings"} {
		if _, ok := shown[field]; ok {
			t.Fatal(field, shown)
		}
	}
	if shown["retentionDays"] != float64(7) || shown["lastUpdateAtMs"] != retention["lastUpdateAtMs"] {
		t.Fatal(shown)
	}
	var expires int64
	if err := db.QueryRow("SELECT expires_at_ms FROM cloud_page_rows WHERE page=?", id).Scan(&expires); err != nil || expires != 0 {
		t.Fatal("historical row changed", expires, err)
	}
}

func TestRetentionHumanKeepsTheArchiveDeadline(t *testing.T) {
	var out, stderr bytes.Buffer
	c := command{out: &out, stderr: &stderr}
	now := int64(90 * dayMS)
	due, days := now+dayMS, uint64(7)
	r := listedPage{CatalogPage: colabstore.CatalogPage{ID: "page", Retention: &days}, Days: &days, Due: &due}
	if err := c.printRetention(r, colabmodel.PublicationHead{Revision: "3"}, now); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"retention", "7 days", "auto-archive", "◷ in 1 day", "Expiry never deletes your local copy."} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
	if stderr.Len() != 0 || strings.Contains(out.String(), "cloud") || strings.Contains(out.String(), "local only") {
		t.Fatal(out.String(), stderr.String())
	}
	out.Reset()
	if err := c.printRetention(listedPage{}, colabmodel.PublicationHead{Revision: "3"}, now); err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 0 || !strings.Contains(out.String(), "forever") || !strings.Contains(out.String(), "never") {
		t.Fatal(out.String(), stderr.String())
	}
}
