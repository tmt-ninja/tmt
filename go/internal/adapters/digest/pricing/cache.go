package pricing

import (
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

// ReadOnly reads a validated cache if it follows the built-in table. It never
// fetches, creates a directory or advances the cache's attempt watermark.
func ReadOnly(dataRoot string) Resolved {
	fallback := Resolved{Table: BuiltIn(), origin: "built-in"}
	if !filepath.IsAbs(dataRoot) {
		return fallback
	}
	digest := filepath.Join(dataRoot, "digest")
	directory := filepath.Join(digest, "pricing")
	for _, path := range []string{digest, directory} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return fallback
		}
	}
	file, err := sys.OpenReadOnlyNoFollow(filepath.Join(directory, cachePath))
	if err != nil {
		return fallback
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return fallback
	}
	data, err := io.ReadAll(io.LimitReader(file, maxCacheBytes+1))
	if err != nil || len(data) > maxCacheBytes {
		return fallback
	}
	var document struct {
		Version   int             `json:"version"`
		Attempted *uint64         `json:"attemptedAtMs"`
		Fetched   *uint64         `json:"fetchedAtMs"`
		File      json.RawMessage `json:"file"`
	}
	if jsonv2.Unmarshal(data, &document, jsonv2.RejectUnknownMembers(true)) != nil || document.Version != 2 ||
		document.Attempted == nil || !core.ValidJSSafeInteger(*document.Attempted) ||
		document.Fetched == nil || !core.ValidJSSafeInteger(*document.Fetched) {
		return fallback
	}
	table := Parse(document.File)
	if table == nil || !(table.version > fallback.Table.version || reflect.DeepEqual(table, fallback.Table)) {
		return fallback
	}
	return Resolved{Table: table, origin: "cached", fetchedAtMs: document.Fetched}
}
