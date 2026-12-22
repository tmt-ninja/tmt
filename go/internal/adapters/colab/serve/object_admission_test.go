package serve

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// A browser gives up on a file that is denied, so only a real refusal may say
// so. A check the store could not finish is unavailable, and lets nothing pass.
func TestOnlyARealRefusalDeniesAFile(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	p := &peer{server: f.Server}
	must(t, json.Unmarshal([]byte(device(t, 4).Get("Tmt-Device-Context")), &p.device))
	page := scope{f.Space(), id(1), "1"}
	must(t, p.admitObject(t.Context(), page))

	unfinished, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.admitObject(unfinished, page); !errors.Is(err, objectchannel.ErrUnavailable) || errors.Is(err, objectchannel.ErrDenied) {
		t.Fatal("a check that could not finish", err)
	}
	if err := p.admitObject(t.Context(), scope{f.Space(), id(1), "2"}); !errors.Is(err, objectchannel.ErrDenied) {
		t.Fatal("another epoch", err)
	}

	// A link reader's session, on a page that no link opens.
	f.readers.m = map[string]*readerSession{"reader": {active: true, scope: page, expires: readerNow() + 60_000}}
	reader := &peer{server: f.Server, reader: "reader"}
	if err := reader.admitObject(unfinished, page); !errors.Is(err, objectchannel.ErrUnavailable) || errors.Is(err, objectchannel.ErrDenied) {
		t.Fatal("a reader's check that could not finish", err)
	}
	if err := reader.admitObject(t.Context(), page); !errors.Is(err, objectchannel.ErrDenied) {
		t.Fatal("a reader without access", err)
	}

	f.revoke(t, 4)
	if err := p.admitObject(t.Context(), page); !errors.Is(err, objectchannel.ErrDenied) {
		t.Fatal("a revoked device", err)
	}
}

// Remote asks again only after a 503, so a lasting answer must never be one.
func TestAReadConfirmationKeepsUnfinishedApartFromRefused(t *testing.T) {
	busy := errors.New("the store is busy")
	for _, tc := range []struct{ err, want error }{
		{nil, nil}, {busy, busy}, {objectchannel.ErrUnavailable, objectchannel.ErrUnavailable},
		{page.ErrStaleAttachment, objectchannel.ErrStale}, {objectchannel.ErrStale, objectchannel.ErrStale},
		{page.ErrAttachmentMissing, objectchannel.ErrDenied}, {colabstore.ErrDenied, objectchannel.ErrDenied},
		{colabstore.ErrStaleEpoch, objectchannel.ErrDenied}, {objectchannel.ErrDenied, objectchannel.ErrDenied},
	} {
		if got := checked(tc.err); !errors.Is(got, tc.want) {
			t.Errorf("%v became %v, want %v", tc.err, got, tc.want)
		}
	}
	for status, err := range map[int]error{204: nil, 503: objectchannel.ErrUnavailable, 404: objectchannel.ErrDenied} {
		if got := confirmation(err); got != status {
			t.Errorf("%v answers %d, want %d", err, got, status)
		}
	}
}
