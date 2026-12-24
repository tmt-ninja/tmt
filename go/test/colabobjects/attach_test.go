package colabobjects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	client "github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

type scenario struct {
	Name                                         string
	EditBeforeProof, Replace, InterruptAfterList bool
	Events                                       []string
}
type page struct {
	client.Cut
	events             []string
	edits              int
	interrupt, crashed bool
	old, newID         string
}

func (p *page) ReadKey(ctx context.Context, id string, ref model.AttachmentSelector) (client.Asset, client.Check, error) {
	for _, d := range p.Listed {
		if d.AttachmentID != ref.AttachmentID {
			continue
		}
		secret := [32]byte{8}
		if d.Epoch == "2" {
			secret[0]++
		}
		return client.Asset{Context: d.Context(), Secret: secret, Public: model.SigningPublicKey(p.Writer.SigningSeed)}, func(ctx context.Context) error {
			if id != p.Writer.Context.Page || ref.ContentRevision != p.Writer.Revision {
				return client.ErrDenied
			}
			return ctx.Err()
		}, nil
	}
	return client.Asset{}, nil, client.ErrDenied
}
func (p *page) Repair(ctx context.Context, id, revision string, digest [32]byte, old, newID string, short bool) error {
	if p.Writer.Revision != revision || digest != p.Writer.SourceDigest {
		return client.ErrStale
	}
	if old != p.old || newID != p.Listed[0].AttachmentID {
		return client.ErrInvalid
	}
	p.newID = newID
	return ctx.Err()
}
func (p *page) Capture(ctx context.Context, id string) (client.Cut, error) {
	if p.crashed {
		return client.Cut{}, client.ErrUnavailable
	}
	if id != p.Writer.Context.Page {
		return client.Cut{}, client.ErrDenied
	}
	return p.Cut, ctx.Err()
}
func (p *page) advance(event string) {
	p.events = append(p.events, event)
	p.Writer.Revision = fmt.Sprintf("v1:%064x", len(p.events)+1)
}
func (p *page) PublishProof(ctx context.Context, base string, proofs ...model.AttachmentPublication) error {
	if p.edits > 0 {
		p.edits--
		p.Writer.Base = fmt.Sprintf("v1:%064x", 100+p.edits)
	}
	if p.Writer.Base != base {
		return client.ErrStale
	}
	for _, proof := range proofs {
		if proof.Validate() != nil {
			return client.ErrInvalid
		}
		p.Proofs = append(p.Proofs, client.Proof{Sequence: uint64(len(p.Proofs) + 1), Publication: proof})
	}
	p.advance("proof")
	return nil
}
func (p *page) PublishList(ctx context.Context, id, base string, digest [32]byte, change model.DocumentAttachmentChange) error {
	if base != p.Writer.Base || digest != p.Writer.SourceDigest {
		return client.ErrStale
	}
	if len(p.Proofs) == 0 || p.Proofs[len(p.Proofs)-1].Publication.Matches(change.Set[0]) != nil {
		return client.ErrDenied
	}
	listed, err := change.Apply(p.Listed)
	if err != nil {
		return err
	}
	p.Listed = listed
	p.Writer.Base = fmt.Sprintf("v1:%064x", 200+len(p.events))
	if len(change.Remove) > 0 {
		p.advance("swap")
	} else {
		p.advance("list")
	}
	p.crashed = p.interrupt
	return nil
}

func testWriter() client.Writer {
	return client.Writer{Revision: fmt.Sprintf("v1:%064x", 1), Base: fmt.Sprintf("v1:%064x", 2), SourceDigest: sha256.Sum256([]byte("page")), SigningSeed: [32]byte{7}, Secret: [32]byte{8},
		Context: model.ObjectContext{Space: "4kph3kmtxo7dinlvoixpw642ozfibd2w", Page: "00000000-0000-4000-8000-000000000002", AuthorDevice: "00000000-0000-4000-8000-000000000012", Kind: "asset", Namespace: "content", StreamSeq: "0", Epoch: "1", MembershipRevision: "2"}}
}

func TestUnsealedCaptureFailureDropsSource(t *testing.T) {
	layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
	check(t, err)
	slots, err := client.OpenSlots(layout)
	check(t, err)
	p := &page{Cut: client.Cut{Writer: testWriter()}, crashed: true}
	src := []byte("private")
	id, err := slots.Stage(p.Writer.Context.Page, "example.txt", "", src, 123)
	check(t, err)
	if _, err := slots.Attach(t.Context(), id, nil, p, nil); !errors.Is(err, client.ErrInvalid) {
		t.Fatal("retry without a digest must leave unsealed staging alone")
	}
	digest := sha256.Sum256(src)
	if _, err := slots.Attach(t.Context(), id, &digest, p, nil); !errors.Is(err, client.ErrUnavailable) {
		t.Fatal("unexpected page capture outcome", err)
	}
	if _, err := os.Lstat(filepath.Join(layout.Directory, "attach-slots", id)); !os.IsNotExist(err) {
		t.Fatal("unsealed plaintext survived capture failure")
	}
}

func TestRekeyStaleSwap(t *testing.T) {
	for _, edits := range []int{1, 4} {
		t.Run(fmt.Sprintf("edits-%d", edits), func(t *testing.T) {
			c, _ := paired(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
			check(t, err)
			slots, err := client.OpenSlots(layout)
			check(t, err)
			p := &page{Cut: client.Cut{Writer: testWriter()}}
			src := []byte("example")
			digest := sha256.Sum256(src)
			id, err := slots.Stage(p.Writer.Context.Page, "example.txt", "", src, 123)
			check(t, err)
			answer, err := slots.Attach(ctx, id, &digest, p, c)
			check(t, err)
			p.old = answer.Descriptor.AttachmentID
			p.Writer.Context.Epoch = "2"
			p.Writer.Secret[0]++
			p.edits = edits
			more, err := slots.Rekey(ctx, c, p, p.Writer.Context.Page, 124)
			if edits == 1 {
				check(t, err)
				if more || p.edits != 0 || len(p.Listed) != 1 || p.newID != p.Listed[0].AttachmentID || p.newID == p.old || !slices.Equal(p.events, []string{"proof", "list", "proof", "swap"}) {
					t.Fatal("stale swap did not settle exactly once")
				}
			} else if !more || !errors.Is(err, client.ErrStale) || p.edits != 1 || len(p.Listed) != 1 || p.Listed[0] != answer.Descriptor || len(p.events) != 2 {
				t.Fatal("stale retry budget or original list changed")
			}
			pending, err := slots.Pending()
			check(t, err)
			if len(pending) != 0 {
				t.Fatal("stale transfer survived")
			}
		})
	}
}

func TestAttach(t *testing.T) {
	body, err := os.ReadFile("testdata/attach.json")
	check(t, err)
	var rows []scenario
	check(t, json.Unmarshal(body, &rows))
	if len(rows) != 3 {
		t.Fatal("missing attach oracle")
	}
	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			c, _ := paired(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
			check(t, err)
			slots, err := client.OpenSlots(layout)
			check(t, err)
			p := &page{}
			if row.EditBeforeProof {
				p.edits = 1
			}
			p.Writer = testWriter()
			src := bytes.Repeat([]byte("example"), 10000)
			expected := sha256.Sum256(src)
			stage := func(old string) string {
				id, err := slots.Stage(p.Writer.Context.Page, "private label.txt", old, src, 123)
				check(t, err)
				return id
			}
			id := stage("")
			if result, err := slots.Cancel(ctx, id, nil, p, 123); err != nil || result != "cancelled" {
				t.Fatalf("cancel %s: %v", result, err)
			}
			if result, err := slots.Cancel(ctx, id, nil, p, 123); err != nil || result != "absent" {
				t.Fatalf("cancel retry %s: %v", result, err)
			}
			id = stage("")
			answer, err := slots.Attach(ctx, id, &expected, p, c)
			if row.EditBeforeProof {
				if !errors.Is(err, client.ErrStale) {
					t.Fatalf("expected stale, got %v", err)
				}
				if _, err = os.Lstat(filepath.Join(layout.Directory, "attach-slots", id)); !os.IsNotExist(err) {
					t.Fatal("stale slot retained")
				}
			} else {
				check(t, err)
				if row.Replace {
					p.old = answer.Descriptor.AttachmentID
					p.Writer.Context.Epoch = "2"
					p.Writer.Secret[0]++
					p.interrupt = row.InterruptAfterList
					_, err = slots.Rekey(ctx, c, p, p.Writer.Context.Page, 124)
					if !errors.Is(err, client.ErrUnavailable) || !p.crashed {
						t.Fatalf("swap not interrupted: %v", err)
					}
					if len(p.Listed) != 1 || p.Listed[0].AttachmentID == p.old || p.Listed[0].Epoch != "2" {
						t.Fatal("non-atomic swap")
					}
					pending, err := slots.Pending()
					check(t, err)
					if len(pending) != 1 || pending[0].State != "sealed" {
						t.Fatal("lost repair slot")
					}
					id = pending[0].Slot
					if result, err := slots.Cancel(ctx, id, nil, p, 125); err != nil || result != "pendingRepair" {
						t.Fatalf("cancel swap %s: %v", result, err)
					}
					p.crashed = false
				}
				// Reopen the slot and withhold the channel entirely. Recovery must
				// recognize a committed swap, even when finish never reached disk.
				slots, err = client.OpenSlots(layout)
				check(t, err)
				if row.Replace {
					check(t, slots.Sweep(ctx, nil, p, 100000000))
					more, err := slots.Rekey(ctx, nil, p, p.Writer.Context.Page, 100000001)
					check(t, err)
					if more || p.newID != p.Listed[0].AttachmentID {
						t.Fatal("mapping not repaired")
					}
					pending, err := slots.Pending()
					check(t, err)
					if len(pending) != 0 {
						t.Fatal("repair did not release slot")
					}
				}
				retry, err := slots.Attach(ctx, id, nil, p, nil)
				check(t, err)
				if result, err := slots.Cancel(ctx, id, nil, p, 126); err != nil || result != "alreadyPublished" {
					t.Fatalf("cancel published %s: %v", result, err)
				}
				if len(p.Listed) != 1 || p.Listed[0] != retry.Descriptor || retry.Revision != p.Writer.Revision {
					t.Fatal("retry changed answer")
				}
				if !row.Replace && retry != answer {
					t.Fatal("duplicate attachment")
				}
				for _, file := range []string{"source", "object"} {
					if _, err = os.Lstat(filepath.Join(layout.Directory, "attach-slots", id, file)); !os.IsNotExist(err) {
						t.Fatal("finished slot retained", file)
					}
				}
			}
			if !slices.Equal(p.events, row.Events) {
				t.Fatalf("commits %v, want %v", p.events, row.Events)
			}
		})
	}
}

// moving is a page that somebody else writes to just before its nth capture.
type moving struct {
	*page
	captures, at int
	write        func(*client.Writer)
}

func (m *moving) Capture(ctx context.Context, id string) (client.Cut, error) {
	m.captures++
	if m.captures == m.at {
		m.write(&m.Writer)
	}
	return m.page.Capture(ctx, id)
}

func comment(w *client.Writer) { w.Revision = fmt.Sprintf("v1:%064x", 900) }
func edit(w *client.Writer)    { comment(w); w.Base = fmt.Sprintf("v1:%064x", 901) }

// attachMoving attaches one file while somebody writes just before the nth
// capture, and reports whether the attach got that far.
func attachMoving(t *testing.T, c *client.Client, at int, write func(*client.Writer)) (p *moving, left int, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	layout, e := extstate.OpenLayout(t.TempDir(), "colab", nil)
	check(t, e)
	slots, e := client.OpenSlots(layout)
	check(t, e)
	p = &moving{page: &page{Cut: client.Cut{Writer: testWriter()}}, at: at, write: write}
	src := []byte("example")
	digest := sha256.Sum256(src)
	id, e := slots.Stage(p.Writer.Context.Page, "example.txt", "", src, 123)
	check(t, e)
	_, err = slots.Attach(ctx, id, &digest, p, c)
	pending, e := slots.Pending()
	check(t, e)
	return p, len(pending), err
}

func attached(p *moving, err error) bool {
	return err == nil && len(p.Listed) == 1 && slices.Equal(p.events, []string{"proof", "list"})
}

// The first capture fixes the base. Whatever step of the upload a later edit
// lands in, the caller learns that the page moved, and nothing is left to
// resume. Once the file is listed, an edit no longer matters.
func TestAttachReportsAMovedPageAtEveryStep(t *testing.T) {
	c, _ := paired(t)
	stale := 0
	for at := 2; ; at++ {
		p, left, err := attachMoving(t, c, at, edit)
		if errors.Is(err, client.ErrStale) && len(p.Listed) == 0 && left == 0 {
			stale++
		} else if !attached(p, err) {
			t.Errorf("moved at capture %d: %v, events %v, %d slots left", at, err, p.events, left)
		}
		if p.captures < at {
			break // the page never moved: every step was covered
		}
	}
	if stale < 20 {
		t.Fatalf("only %d steps were refused", stale)
	}
}

// A comment or an agent's answer moves the page's revision and not its content.
func TestAttachIgnoresACommentAtEveryStep(t *testing.T) {
	c, _ := paired(t)
	for at := 1; ; at++ {
		p, _, err := attachMoving(t, c, at, comment)
		if !attached(p, err) {
			t.Errorf("commented at capture %d: %v, events %v", at, err, p.events)
		}
		if p.captures < at {
			return
		}
	}
}
