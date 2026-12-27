package objectstore

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
)

// Every turn reads the whole page, and rows are what is counted. So the blocks
// share a fixed number of rows. A block above ownRow bytes has a row of its own,
// which keeps the shared ones small. The page's secret chooses the shared row, so
// nobody can send all blocks to the same one.
const (
	packs  = 64
	ownRow = 64 << 10
	own    = "block "
)

var errPack = errors.New("a row of blocks is damaged")

func packOf(seed [32]byte, id string) string {
	m := hmac.New(sha256.New, seed[:])
	m.Write([]byte(id))
	return fmt.Sprintf("pack %02d", m.Sum(nil)[0]%packs)
}

// pack writes each block as the lengths of its ID and value, and then both.
func pack(blocks map[string][]byte) string {
	var b strings.Builder
	size := 0
	for id, raw := range blocks {
		size += len(id) + len(raw) + 16
	}
	b.Grow(size)
	for _, id := range slices.Sorted(maps.Keys(blocks)) {
		fmt.Fprintf(&b, "%d %d %s%s", len(id), len(blocks[id]), id, blocks[id])
	}
	return b.String()
}

func unpack(raw string, into map[string][]byte) error {
	for raw != "" {
		var sizes [2]int
		for i := range sizes {
			n, rest, ok := strings.Cut(raw, " ")
			size, err := strconv.Atoi(n)
			if !ok || err != nil || size < 0 || size > len(rest) {
				return errPack
			}
			sizes[i], raw = size, rest
		}
		id, end := sizes[0], sizes[0]+sizes[1]
		if end > len(raw) {
			return errPack
		}
		into[raw[:id]] = []byte(raw[id:end])
		raw = raw[end:]
	}
	return nil
}

func (t *tx) parts() map[string][]byte {
	m := map[string][]byte{}
	for _, r := range t.query("SELECT id,value FROM packs") {
		if id, found := strings.CutPrefix(r[0], own); found {
			m[id] = []byte(r[1])
		} else if r[0] == "meta" || r[0] == "html" {
			m[r[0]] = []byte(r[1])
		} else if err := unpack(r[1], m); err != nil {
			t.err = err
		}
	}
	return m
}

// put stores the parts that changed. One without a value goes.
func (t *tx) put(parts map[string][]byte) {
	shared := map[string][]string{}
	for id, raw := range parts {
		if id == "meta" || id == "html" {
			size := 0
			if raw != nil {
				size = t.partSize(id, raw)
			}
			t.row(id, size, 0, string(raw))
			continue
		}
		key := packOf(t.seed, id)
		shared[key] = append(shared[key], id)
	}
	for key, ids := range shared {
		blocks := map[string][]byte{}
		for _, r := range t.query("SELECT value FROM packs WHERE id=?", key) {
			if err := unpack(r[0], blocks); err != nil {
				t.err = err
			}
		}
		changed := false
		for _, id := range ids {
			raw, alone := parts[id], len(parts[id]) > ownRow
			if _, was := blocks[id]; was || raw != nil && !alone {
				changed = true
			}
			delete(blocks, id)
			if alone {
				t.row(own+id, t.partSize(id, raw), 1, string(raw))
				continue
			}
			t.row(own+id, 0, 0, "")
			if raw != nil {
				blocks[id] = raw
			}
		}
		if changed {
			size := 0
			for id, raw := range blocks {
				size += sharepage.HostedBlockBytes(id, raw)
			}
			t.row(key, size, len(blocks), pack(blocks))
		}
	}
}

// row stores one row, or removes it if it has nothing.
func (t *tx) row(id string, size, blocks int, value string) {
	if value == "" {
		t.query("DELETE FROM packs WHERE id=?", id)
		return
	}
	t.query("INSERT INTO packs VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET size=excluded.size,blocks=excluded.blocks,value=excluded.value", id, size, blocks, value)
}
