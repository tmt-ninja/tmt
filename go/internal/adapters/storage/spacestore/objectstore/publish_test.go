//go:build !wasm

package objectstore

import (
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

type files map[string][]byte

func (f files) Get(id string) ([]byte, error)    { return f[id], nil }
func (f files) Put(id string, data []byte) error { f[id] = data; return nil }
func (f files) Delete(id string) error           { delete(f, id); return nil }
func (files) Commented(string)                   {}
func (files) DiskRefuses(error) bool             { return false }
func (files) Report(error)                       {}

func TestStagedFile(t *testing.T) {
	const file = "20000000-0000-4000-8000-000000000001"
	const block = "30000000-0000-4000-8000-000000000001"
	ctx := t.Context()
	f := fixture(t)
	s := f.Store.(*Store)
	seed := [32]byte{1}
	fresh, err := s.Staged(seed)
	if err != nil {
		t.Fatal(err)
	}
	d, data, err := sharepage.Stage(fresh, file, []byte("Here"))
	if err != nil {
		t.Fatal(err)
	}
	d.Filename = strings.Repeat("\"", 255)
	if raw, err := d.JSON(); err != nil || len(raw) > 2048 {
		t.Fatal(len(raw), err)
	}
	if ids, err := s.Pages(ctx); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = f.Reopen().(*Store)
	fresh, err = s.Staged(seed)
	if err != nil {
		t.Fatal(err)
	}
	disk := files{d.ObjectID: data}
	service := sharepage.New(s, disk, disk)
	defer service.Close()
	receipt := strings.Repeat("a", 64)
	if _, err = service.Stage(ctx, s.id, receipt); err != nil {
		t.Fatal(err)
	}
	type obj = map[string]any
	p := sharepage.Publication{Page: s.id, Receipt: receipt, Title: "One", Blocks: obj{}, Hashes: [][32]byte{{1}}, Addresses: []pagerecord.Address{{ID: block, Page: s.id, Kind: pagerecord.BrowserAddress, Made: 1}}}
	publish := func() error {
		return service.PublishStaged(ctx, fresh, p, []pagemodel.AttachmentDescriptor{d}, time.Now())
	}
	if err = publish(); err != sharepage.ErrInvalid {
		t.Fatal(err)
	}
	p.Blocks[block] = obj{"type": "image", "parent": "root", "pos": "m", "props": obj{"images": []any{obj{"src": "colab-attachment:" + file}}}}
	if err = publish(); err != nil {
		t.Fatal(err)
	}
	got, err := service.File(ctx, s.id, file, true)
	if err != nil || string(got) != "Here" {
		t.Fatal(string(got), err)
	}
}
