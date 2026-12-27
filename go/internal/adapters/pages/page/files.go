package page

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// ErrFilesUnknown reports a page where something that can name a file cannot be read.
var ErrFilesUnknown = errors.New("not everything that can name a file could be read")

const filesEpochs = 64

// NamedFiles are a page's files by what names them.
type NamedFiles struct {
	// InUse holds the stored size of each stored object that the page's own list
	// or a message names. A message counts in each of its revisions.
	InUse map[string]uint64
	// TakenOff counts the files that left the page's list since its last new key.
	// An earlier version of the page can still name them.
	TakenOff int
}

// Stored is the page as space.db holds it, read without writing anything: text
// that so far only the page store has stays there. A page's file list and its
// messages are changed in space.db alone.
func (o *Owner) Stored(ctx context.Context, page string) (*View, error) {
	p, err := o.Store.Snapshot(ctx, o.Key, page)
	if err != nil {
		return nil, err
	}
	return o.foldSnapshot(ctx, p)
}

// NamedFiles reads v, which Stored gave, and the page's messages under every
// earlier key. It answers in full or with an error: a part would make a file
// look unused.
func (o *Owner) NamedFiles(ctx context.Context, page string, v *View) (*NamedFiles, error) {
	epoch := v.snapshot.Authority.Policy.Epoch
	if epoch > filesEpochs {
		return nil, ErrFilesUnknown
	}
	files := &NamedFiles{InUse: map[string]uint64{}}
	listed := map[string]bool{}
	if value, ok := object(v.Content["meta"])["attachments"]; ok {
		list, err := parsed(value, pagemodel.ParseDocumentAttachments)
		if err != nil {
			return nil, ErrFilesUnknown
		}
		for _, d := range list {
			if err := files.use(d, listed); err != nil {
				return nil, err
			}
		}
	}
	if err := files.messages(v, listed); err != nil {
		return nil, err
	}
	// The list of an earlier key is no reference: a file on it that is still in
	// use has its copy, and its place on the list, under the newest key.
	for _, roots := range v.Own {
		for _, value := range object(roots["intents"]) {
			if object(value)["kind"] != "attachment-publication" {
				continue
			}
			proof, err := parsed(value, pagemodel.ParseAttachmentPublication)
			if err != nil {
				return nil, ErrFilesUnknown
			}
			if !listed[proof.DescriptorHash] {
				files.TakenOff++
			}
		}
	}
	for earlier := epoch - 1; earlier > 0; earlier-- {
		p, err := o.Store.EarlierPage(ctx, o.Key, page, earlier)
		if err != nil {
			return nil, errors.Join(ErrFilesUnknown, err)
		}
		v, err := o.foldSnapshot(ctx, p)
		if err != nil {
			return nil, errors.Join(ErrFilesUnknown, err)
		}
		if err = files.messages(v, listed); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func (f *NamedFiles) use(d pagemodel.AttachmentDescriptor, named map[string]bool) error {
	size, ok := pagemodel.Decimal(d.PayloadBytes, false)
	hash, err := d.Hash()
	if !ok || err != nil {
		return ErrFilesUnknown
	}
	f.InUse[d.ObjectID] = size
	named[hex.EncodeToString(hash[:])] = true
	return nil
}

func (f *NamedFiles) messages(v *View, named map[string]bool) error {
	for _, roots := range v.Own {
		for _, root := range pageschema.OwnRoots {
			for _, value := range object(roots[root]) {
				if !pageschema.KnownOwnRecord(value) {
					return ErrFilesUnknown
				}
				if object(value)["kind"] != "comment" {
					continue
				}
				for _, file := range anyList(object(value)["attachments"]) {
					d, err := parsed(file, pagemodel.ParseAttachmentDescriptor)
					if err != nil {
						return ErrFilesUnknown
					}
					if err = f.use(d, named); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func parsed[T any](value any, parse func([]byte) (T, error)) (T, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		var none T
		return none, err
	}
	return parse(raw)
}
