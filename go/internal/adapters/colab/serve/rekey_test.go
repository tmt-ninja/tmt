package serve

import (
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
)

func TestRekeySkipsPagesThatNameAttachmentsAndRepairsOnlyTheSeenPage(t *testing.T) {
	f := start(t)
	f.create(t)
	body := wire(t, Management{Space: f.Space(), Page: id(2), Revision: "2", ID: id(34), Operation: "page.create", Payload: encode(wire(t, Create{Page: id(2), Title: "Images", Source: `<img src="colab-attachment:0123abcd">`}))})
	if code, _, err := Post(t.Context(), f.root, ManagementPath, body); err != nil || code != 200 {
		t.Fatal(code, err)
	}
	// A page naming an attachment never reaches the slots (nil here).
	if more, err := f.rekeyPage(t.Context(), nil, nil, id(2)); more || err != nil {
		t.Fatal(more, err)
	}
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	page := nativePage{f.Server}
	if err := page.Repair(t.Context(), id(1), v.Revision, [32]byte{}, "", "", true); err != nil {
		t.Fatal(err)
	}
	if err := page.Repair(t.Context(), id(1), "v1:"+v.Revision, [32]byte{}, "", "", true); !errors.Is(err, objectchannel.ErrStale) {
		t.Fatal("a moved page was not stale", err)
	}
	other, err := f.owner.Read(t.Context(), id(2))
	must(t, err)
	if err := page.Repair(t.Context(), id(2), other.Revision, [32]byte{}, "", "", true); !errors.Is(err, objectchannel.ErrUnavailable) {
		t.Fatal("a referencing page was repaired", err)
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
