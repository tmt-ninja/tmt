package objectchannel

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"unicode/utf8"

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
	var none model.AttachmentDescriptor
	ctx := w.Context
	if len(plain) > model.AttachmentPlaintextBytes || ctx.Kind != "asset" || ctx.Namespace != "content" || ctx.StreamSeq != "0" || ctx.PrevHash != [32]byte{} {
		return none, nil, ErrInvalid
	}
	env, err := model.SealObject(ctx, w.Secret, w.SigningSeed, plain)
	if err != nil {
		return none, nil, err
	}
	header, err := env.Header()
	if err != nil {
		return none, nil, err
	}
	raw := env.Bytes()
	hash, err := env.Hash()
	if err != nil {
		return none, nil, err
	}
	digest := sha256.Sum256(raw)
	sig := env.Signature()
	d := model.AttachmentDescriptor{
		Version: 1, AttachmentID: id, Space: ctx.Space, Page: ctx.Page, Epoch: ctx.Epoch, Namespace: ctx.Namespace,
		ObjectID: header.ObjectID, AuthorDevice: ctx.AuthorDevice, MembershipRevision: ctx.MembershipRevision,
		Source:       model.AttachmentSource{Kind: "document", SourceDigest: hex.EncodeToString(w.SourceDigest[:])},
		EnvelopeHash: hex.EncodeToString(hash[:]), Signature: base64.RawURLEncoding.EncodeToString(sig[:]),
		PayloadSHA256: hex.EncodeToString(digest[:]), PayloadBytes: strconv.Itoa(len(raw)),
		PlaintextBytes: strconv.Itoa(len(plain)), Filename: filename, MediaType: mediaType(plain),
	}
	return d, raw, d.Validate()
}

// MediaType is the stored label for these bytes, from the same bounded header
// checks as the browser. It does not authorize a decoder or a preview.
func MediaType(b []byte) string { return mediaType(b) }

func mediaType(b []byte) string {
	kind, w, h := raster(b)
	if w > 0 && h > 0 && uint64(w)*uint64(h) <= 16_000_000 {
		return kind
	}
	if bytes.HasPrefix(b, []byte("%PDF-")) {
		return "application/pdf"
	}
	if len(b) > 0 && utf8.Valid(b) {
		for _, v := range b {
			if v < 32 && v != '\t' && v != '\n' && v != '\r' {
				return "application/octet-stream"
			}
		}
		return "text/plain"
	}
	return "application/octet-stream"
}

func raster(b []byte) (string, uint32, uint32) {
	be := binary.BigEndian
	le := binary.LittleEndian
	if len(b) >= 24 && bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) && string(b[12:16]) == "IHDR" {
		return "image/png", be.Uint32(b[16:]), be.Uint32(b[20:])
	}
	if bytes.HasPrefix(b, []byte{255, 216}) {
		for i := 2; i+4 <= len(b) && b[i] == 255; {
			m := b[i+1]
			switch {
			case m == 255:
				i++
				continue
			case m == 1 || m >= 0xd0 && m <= 0xd8:
				i += 2
				continue
			case m == 0xd9 || m == 0xda:
				return "", 0, 0
			}
			n := int(be.Uint16(b[i+2:]))
			if m >= 0xc0 && m <= 0xcf && m != 0xc4 && m != 0xc8 && m != 0xcc {
				if n < 8 || i+9 > len(b) {
					break
				}
				return "image/jpeg", uint32(be.Uint16(b[i+7:])), uint32(be.Uint16(b[i+5:]))
			}
			if n < 2 {
				break
			}
			i += n + 2
		}
	}
	if len(b) >= 25 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		switch string(b[12:16]) {
		case "VP8 ":
			if len(b) >= 30 && bytes.Equal(b[23:26], []byte{0x9d, 1, 0x2a}) {
				return "image/webp", uint32(le.Uint16(b[26:]) & 0x3fff), uint32(le.Uint16(b[28:]) & 0x3fff)
			}
		case "VP8L":
			if b[20] == 0x2f {
				bits := le.Uint32(b[21:])
				return "image/webp", (bits & 0x3fff) + 1, ((bits >> 14) & 0x3fff) + 1
			}
		case "VP8X":
			if len(b) >= 30 {
				return "image/webp", (le.Uint32(b[24:]) & 0xffffff) + 1, (le.Uint32(b[26:]) >> 8) + 1
			}
		}
	}
	return "", 0, 0
}
