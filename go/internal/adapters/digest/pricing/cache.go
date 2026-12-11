package pricing

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const cachePath = "fetched-v1.json"
const maxCacheBytes = 64 * 1024

type Resolved struct {
	Table       *Table
	origin      string
	fetchedAtMs *uint64
}

type Document struct {
	Version     string     `json:"version"`
	AsOf        string     `json:"asOf"`
	Basis       string     `json:"basis"`
	Models      []priceRow `json:"models"`
	Origin      string     `json:"origin"`
	FetchedAtMs *uint64    `json:"fetchedAtMs,omitempty"`
}

func (r Resolved) Document() Document {
	document := Document{Version: r.Table.version, Basis: "standard-list", Origin: r.origin,
		Models: append([]priceRow{}, r.Table.rows...), FetchedAtMs: r.fetchedAtMs}
	hasFree := false
	for _, row := range document.Models {
		document.AsOf = max(document.AsOf, row.AsOf)
		hasFree = hasFree || row.Model == unbilledModel
	}
	if !hasFree {
		document.Models = append(document.Models, priceRow{Model: unbilledModel, Rates: zeroRates(),
			Source: unbilledSource, AsOf: document.Version})
	}
	return document
}

type cacheState struct {
	Version   int             `json:"version"`
	Attempted *uint64         `json:"attemptedAtMs"`
	Fetched   *uint64         `json:"fetchedAtMs"`
	File      json.RawMessage `json:"file"`
	table     *Table
}

func (state cacheState) resolve() Resolved {
	builtin := BuiltIn()
	if state.table != nil && state.table.follows(builtin) {
		return Resolved{Table: state.table, origin: "cached", fetchedAtMs: state.Fetched}
	}
	return Resolved{Table: builtin, origin: "built-in"}
}

func (table *Table) follows(known *Table) bool {
	return table.version > known.version || reflect.DeepEqual(table, known)
}

// ReadOnly reads a validated cache. It never fetches, creates a directory
// or advances the cache's attempt watermark.
func ReadOnly(dataRoot string) Resolved { return readCache(dataRoot).resolve() }

func readCache(dataRoot string) cacheState {
	if !filepath.IsAbs(dataRoot) {
		return cacheState{}
	}
	digest := filepath.Join(dataRoot, "digest")
	directory := filepath.Join(digest, "pricing")
	for _, path := range []string{digest, directory} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return cacheState{}
		}
	}
	file, err := sys.OpenReadOnlyNoFollow(filepath.Join(directory, cachePath))
	if err != nil {
		return cacheState{}
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return cacheState{}
	}
	data, err := io.ReadAll(io.LimitReader(file, maxCacheBytes+1))
	if err != nil || len(data) > maxCacheBytes {
		return cacheState{}
	}
	var state cacheState
	if jsonv2.Unmarshal(data, &state, jsonv2.RejectUnknownMembers(true)) != nil || state.Version != 2 ||
		state.Attempted == nil || !core.ValidJSSafeInteger(*state.Attempted) {
		return cacheState{}
	}
	if bytes.Equal(state.File, []byte("null")) {
		state.File = nil
	}
	if state.File != nil {
		state.table = Parse(state.File)
		if state.table == nil || state.Fetched == nil || !core.ValidJSSafeInteger(*state.Fetched) {
			return cacheState{}
		}
	} else if state.Fetched != nil {
		return cacheState{}
	}
	return state
}
