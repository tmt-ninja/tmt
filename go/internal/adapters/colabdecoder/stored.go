package colabdecoder

import (
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
)

// maxStoredView bounds what an unpacked copy may hold.
const maxStoredView = MaxFrameBytes

// PageCopy is a place that keeps one page's decoded inputs between processes.
// Load returns what was stored for this page under this name, or nil. Neither
// reports a failure: without a copy the page is decoded.
type PageCopy interface {
	Load(name string) []byte
	Store(name string, view []byte)
}

// DecodePage projects all the inputs of one page, its content last. When the
// content is not in memory it tries the stored copy, if there is one, before a
// child, and stores a new one when that lacked any of them.
//
// A copy is named by its content input, so another page's edit, or an answer
// on this one, does not waste it. It holds each projection under the digest of
// its input, so it answers only for the bytes it was decoded from.
func (o *Owner) DecodePage(batches []Batch, stored PageCopy, stop func() bool) ([]Decoded, error) {
	keys := make([][32]byte, len(batches))
	for i, batch := range batches {
		keys[i] = batch.digest()
	}
	content := keys[len(keys)-1]
	name, incomplete := "", false
	if stored != nil && !o.memo.has(content) {
		if name = o.copyName(content); name != "" {
			o.recall(batches, keys, stored.Load(name))
			incomplete = slices.ContainsFunc(keys, func(key [32]byte) bool { return !o.memo.has(key) })
		}
	}
	out := make([]Decoded, len(batches))
	for i, batch := range batches {
		var err error
		if out[i], err = o.read(batch, keys[i], stop); err != nil {
			return nil, err
		}
	}
	if incomplete {
		if view := packView(keys, out); view != nil {
			stored.Store(name, view)
		}
	}
	return out, nil
}

// copyName names a copy by its content input and the program whose child
// decodes, or is empty when that cannot be read. Another build may decode the
// same bytes differently, so neither uses the other's copies.
func (o *Owner) copyName(content [32]byte) string {
	program, err := o.build.hash(o.program)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x %x", content, program)
}

// build remembers the hash of the program file. Releases can have the same
// size, and a restored file its old time, so only the bytes tell them apart.
type build struct {
	mu   sync.Mutex
	file os.FileInfo // what was hashed
	sum  [32]byte
}

// hash reads the program once, and again if its file is another one or changed.
func (b *build) hash(program string) ([32]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	file, err := os.Open(program)
	if err != nil {
		return [32]byte{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return [32]byte{}, err
	}
	if b.file != nil && os.SameFile(b.file, info) && b.file.Size() == info.Size() && b.file.ModTime().Equal(info.ModTime()) {
		return b.sum, nil
	}
	h := sha256.New()
	if _, err = io.Copy(h, file); err != nil {
		return [32]byte{}, err
	}
	b.file, b.sum = info, [32]byte(h.Sum(nil))
	return b.sum, nil
}

func packView(keys [][32]byte, decoded []Decoded) []byte {
	out := []byte{'{'}
	for i, key := range keys {
		if slices.Contains(keys[:i], key) {
			continue // A page without edits since its baseline has it twice.
		}
		if i > 0 {
			out = append(out, ',')
		}
		out = appendJSONString(out, url64.EncodeToString(key[:]))
		out = append(out, ':')
		out = appendJSON(out, decoded[i].Projection)
	}
	out = append(out, '}')
	var packed bytes.Buffer
	w, err := flate.NewWriter(&packed, flate.BestSpeed)
	if err != nil {
		return nil
	}
	if _, err = w.Write(out); err != nil || w.Close() != nil {
		return nil
	}
	return packed.Bytes()
}

// recall remembers the projections a copy holds for these inputs. It ignores
// anything else in it, and one it cannot read changes nothing.
func (o *Owner) recall(batches []Batch, keys [][32]byte, view []byte) {
	if len(view) == 0 {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(view)), maxStoredView+1))
	if err != nil || len(raw) > maxStoredView {
		return
	}
	value, err := decodeProjectionJSON(raw)
	if err != nil {
		return
	}
	held := asObject(value)
	for i, key := range keys {
		if projection, ok := held[url64.EncodeToString(key[:])].(object); ok {
			o.memo.put(key, batches[i].size(), Decoded{Projection: projection, MemoryLimit: MemoryLimit()})
		}
	}
}
