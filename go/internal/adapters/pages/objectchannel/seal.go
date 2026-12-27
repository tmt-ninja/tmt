package objectchannel

import (
	"crypto/rand"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagefile"
	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

func freshID() string {
	var id wire.Uuid4
	rand.Read(id[:])
	id[6] = id[6]&15 | 64
	id[8] = id[8]&63 | 128
	return id.String()
}

type Writer struct {
	Context             model.ObjectContext
	Secret, SigningSeed [32]byte
	Revision            string // the page as a whole
	Base                string // its content alone: a file is sealed for this
	SourceDigest        [32]byte
}

func (w Writer) seal(filename string, plain []byte) (Upload, []byte, error) {
	d, raw, err := w.Seal(freshID(), filename, plain)
	if err != nil {
		return Upload{}, nil, err
	}
	u, err := Freeze(d, w.Base, freshID())
	return u, raw, err
}

// Seal makes a file of a page: its descriptor under id, and its sealed bytes.
func (w Writer) Seal(id, filename string, plain []byte) (model.AttachmentDescriptor, []byte, error) {
	d, raw, err := pagefile.Sealer{Context: w.Context, Secret: w.Secret, SigningSeed: w.SigningSeed, SourceDigest: w.SourceDigest}.Seal(id, filename, plain)
	if err == model.ErrInvalid {
		err = ErrInvalid
	}
	return d, raw, err
}
