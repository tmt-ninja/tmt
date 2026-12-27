// Package pagefile makes and opens the sealed files of a page. It knows no
// store and no network.
package pagefile

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"unicode/utf8"

	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// Sealer is what a page's files are sealed with.
type Sealer struct {
	Context             model.ObjectContext
	Secret, SigningSeed [32]byte
	SourceDigest        [32]byte
}

// Seal makes a file of a page: its descriptor under id, and its sealed bytes.
func (w Sealer) Seal(id, filename string, plain []byte) (model.AttachmentDescriptor, []byte, error) {
	var none model.AttachmentDescriptor
	ctx := w.Context
	if len(plain) > model.AttachmentPlaintextBytes || ctx.Kind != "asset" || ctx.Namespace != "content" || ctx.StreamSeq != "0" || ctx.PrevHash != [32]byte{} {
		return none, nil, model.ErrInvalid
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

// PageBytes is what the store of Remote keeps for one page. It counts the
// sealed form of each file in blocks, and a record.
const PageBytes = 64 << 20

// Room reports whether a page that lists these files takes more, of these sizes,
// within a limit of bytes as that store counts them.
func Room(listed []model.AttachmentDescriptor, limit uint64, more ...uint64) (bool, error) {
	const block, record, sealing = 4 << 10, 8 << 10, 1 << 10
	for _, d := range listed {
		size, err := strconv.ParseUint(d.PlaintextBytes, 10, 64)
		if err != nil {
			return false, err
		}
		more = append(more, size)
	}
	used := uint64(0)
	for _, size := range more {
		used += (size+sealing+block-1)/block*block + record
	}
	return len(more) <= model.DocumentAttachments && used <= limit, nil
}
