package serve

import (
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
)

// The re-seal's repair moves an HTML page's image sources to the
// replacement, as the owner, and only on the page the swap saw.
func TestRekeyRepairMovesImageReferencesOnlyOnTheSeenPage(t *testing.T) {
	f := start(t)
	f.create(t)
	const source = `<p>é</p><img src="colab-attachment:0123abcd" alt="short">🦀`
	body := wire(t, Management{Space: f.Space(), Page: id(2), Revision: "2", ID: id(34), Operation: "page.create", Payload: encode(wire(t, Create{Page: id(2), Title: "Images", Source: source}))})
	if code, _, err := Post(t.Context(), f.root, ManagementPath, body); err != nil || code != 200 {
		t.Fatal(code, err)
	}
	page := nativePage{f.Server}
	read := func(n int) (string, string) {
		v, err := f.owner.Read(t.Context(), id(n))
		must(t, err)
		return v.Revision, v.Content["html"].(string)
	}
	revision, html := read(1)
	if err := page.Repair(t.Context(), id(1), revision, sha256.Sum256([]byte(html)), "0123abcd-0000-4000-8000-000000000001", id(77), true); err != nil {
		t.Fatal(err)
	}
	if err := page.Repair(t.Context(), id(1), "v1:"+revision, sha256.Sum256([]byte(html)), "", "", true); !errors.Is(err, objectchannel.ErrStale) {
		t.Fatal("a moved page was not stale", err)
	}
	revision, html = read(2)
	if err := page.Repair(t.Context(), id(2), revision, [32]byte{}, "0123abcd-0000-4000-8000-000000000001", id(77), true); !errors.Is(err, objectchannel.ErrStale) {
		t.Fatal("a changed source was not stale", err)
	}
	if err := page.Repair(t.Context(), id(2), revision, sha256.Sum256([]byte(html)), "0123abcd-0000-4000-8000-000000000001", id(77), true); err != nil {
		t.Fatal(err)
	}
	if _, got := read(2); got != `<p>é</p><img src="colab-attachment:`+id(77)+`" alt="short">🦀` {
		t.Fatal(got)
	}
}

// With no object channel a pass reads no page and asks for a short
// re-check, never the doubling backoff of a failed re-seal.
func TestARekeyPassWithNoChannelWaitsOnlyForTheChannel(t *testing.T) {
	f := start(t)
	f.create(t)
	if got := f.rekeyPass(t.Context()); got != rekeyNoChannel {
		t.Fatal(got)
	}
}
