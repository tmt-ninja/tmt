package colabcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// Match the entire address. An embedded path is never a second candidate.
var oldPageAddress = regexp.MustCompile(`^((?:https?://[^/[:space:]?#]+)?)(/colab/(?:pages|short|p)/|/p/)([a-zA-Z0-9-]+)(?:[?#][^[:space:]<>]*)?$`)
var legacyPath = regexp.MustCompile(`/colab/(?:pages|short)/|/p/`)

// ShortLength also accounts for deleted IDs, which must never resolve to a new page.
type linkSpace struct {
	origin, space string
	numbers       map[string]int
	ids           map[string]int
}

func pageTargets(catalog *colabstore.Catalog, origin string) linkSpace {
	s := linkSpace{origin: origin, space: catalog.Space, numbers: map[string]int{}, ids: map[string]int{}}
	for _, p := range catalog.Pages {
		if p.Topic {
			continue
		}
		if p.WorkNumber != "" {
			s.numbers[p.WorkNumber]++
		}
		for n := max(8, p.ShortLength); n <= len(p.ID); n++ {
			s.ids[p.ID[:n]]++
		}
	}
	return s
}

// Only peel a matching pair around a complete prose token. Never strip
// punctuation from a structured link target.
func proseAddress(token string) (string, int) {
	token = strings.TrimRight(token, ".,;:!。，、！？")
	for _, pair := range [][2]string{{"(", ")"}, {"<", ">"}, {"「", "」"}, {"『", "』"}, {"【", "】"}} {
		if strings.HasPrefix(token, pair[0]) && strings.HasSuffix(token, pair[1]) {
			return token[len(pair[0]) : len(token)-len(pair[1])], len(pair[0])
		}
	}
	return token, 0
}

// A fragment may select a different space or override the addressed page.
func (s linkSpace) localHints(suffix string) bool {
	query, fragment, _ := strings.Cut(suffix, "#")
	for _, part := range []string{strings.TrimPrefix(query, "?"), fragment} {
		if part == "" {
			continue
		}
		values, err := url.ParseQuery(part)
		if err != nil || values.Has("path") || strings.HasPrefix(part, "/") {
			return false
		}
		for _, space := range values["space"] {
			if space != s.space {
				return false
			}
		}
	}
	return true
}

type linkSpan struct {
	start, end  int
	replacement string
}

func (s linkSpace) spans(value string, whole bool, marks []any) ([]linkSpan, int) {
	var spans []linkSpan
	var unresolved, offset int
	visit := func(token string) {
		start := offset + strings.Index(value[offset:], token)
		offset = start + len(token)
		if !legacyPath.MatchString(token) {
			return
		}
		if !whole {
			address, skip := proseAddress(token)
			token = address
			start += skip
			if len(marks) > 0 && markedAddress(value, start, start+len(token), marks) {
				return
			}
		}
		m := oldPageAddress.FindStringSubmatchIndex(token)
		if m == nil {
			unresolved++
			return
		}
		origin, selector := token[m[2]:m[3]], token[m[6]:m[7]]
		if (origin != "" && origin != s.origin) || !s.localHints(token[m[7]:]) ||
			(s.ids[selector] != 1 && s.numbers[colabstore.WorkNumber(selector)] != 1) {
			unresolved++
			return
		}
		spans = append(spans, linkSpan{start + m[4], start + m[7], pageAddress(publicPageHome, selector, "")})
	}
	if whole {
		visit(value)
	} else {
		for token := range strings.FieldsSeq(value) {
			visit(token)
		}
	}
	return spans, unresolved
}

func markedAddress(text string, start, end int, marks []any) bool {
	from := utf8.RuneCountInString(text[:start])
	to := from + utf8.RuneCountInString(text[start:end])
	for _, raw := range marks {
		mark, _ := raw.(object)
		a, errA := strconv.Atoi(fmt.Sprint(mark["from"]))
		b, errB := strconv.Atoi(fmt.Sprint(mark["to"]))
		if errA != nil || errB != nil || a < to && from < b {
			return true
		}
	}
	return false
}

type linkEdit struct {
	id, revision string
	ops          []any
	count        int
	batchBytes   int
	unresolved   int
}

func (e *linkEdit) text(s linkSpace, id, cell string, t object) error {
	base, _ := t["s"].(string)
	marks, _ := t["marks"].([]any)
	add := func(op object) error {
		op["op"], op["id"] = "text", id
		if cell != "" {
			op["cell"] = cell
		}
		// Check the batch limits during preview, before taking a backup.
		encoded, err := json.Marshal(op)
		if err != nil {
			return err
		}
		e.batchBytes += len(encoded) + 1
		if e.batchBytes+1 > colabschema.BlockBatchBytes || len(e.ops) >= colabschema.BlockBatchOps {
			return fmt.Errorf("page %s exceeds one block batch", e.id)
		}
		e.ops = append(e.ops, op)
		e.count++
		return nil
	}
	// Mark intervals use rune offsets. Change their targets in place, never their labels.
	for _, raw := range marks {
		mark, _ := raw.(object)
		if mark["mark"] != "link" {
			continue
		}
		href, _ := mark["value"].(string)
		spans, left := s.spans(href, true, nil)
		e.unresolved += left
		for _, r := range spans {
			next := href[:r.start] + r.replacement + href[r.end:]
			if err := add(object{"format": object{"mark": "link", "from": mark["from"], "to": mark["to"], "value": next}}); err != nil {
				return err
			}
		}
	}
	// Work backwards so all remaining byte offsets still refer to the original.
	spans, left := s.spans(base, false, marks)
	e.unresolved += left
	for _, r := range slices.Backward(spans) {
		replace := object{"at": uint64(utf8.RuneCountInString(base[:r.start])), "find": base[r.start:r.end], "with": r.replacement}
		if err := add(object{"replace": replace}); err != nil {
			return err
		}
	}
	return nil
}

func (c *command) pageLinks(ctx context.Context, args []string) error {
	dry := len(args) == 1 && args[0] == "--dry-run"
	if len(args) != 0 && !dry {
		return errInputInvalid
	}
	origin := serve.CreationDoor(c.core, c.stop.Load).Origin
	return c.rewriteLinks(ctx, origin, filepath.Join(filepath.Dir(c.root), "page-links-backup-"+newID()), dry)
}

func (c *command) rewriteLinks(ctx context.Context, origin, folder string, dry bool) error {
	var edits []linkEdit
	skipped := map[string]string{}
	unresolved := map[string]int{}
	var space string
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		space = catalog.Space
		targets := pageTargets(catalog, origin)
		for _, p := range catalog.Pages {
			if p.Topic {
				continue
			}
			if p.Archived {
				skipped[p.ID] = "archived"
				continue
			}
			v, err := o.Read(ctx, p.ID)
			if err != nil {
				return err
			}
			if v.Locked() {
				skipped[p.ID] = "locked"
				continue
			}
			blocks, ok := v.Content["blocks"].(object)
			if !ok {
				// Dashboards have no blocks either. Only legacy HTML lacks a page type.
				if meta, _ := v.Content["meta"].(object); meta["pageType"] == nil {
					skipped[p.ID] = "html"
				}
				continue
			}
			edit := linkEdit{id: p.ID, revision: v.Revision}
			for _, b := range pageops.List(blocks, false) {
				id := b["id"].(string)
				if b["type"] == "code" || b["type"] == "quote" || b["type"] == "diagram" || colabschema.BlockHidden(blocks, id) {
					continue
				}
				text, _ := b["text"].(object)
				if err := edit.text(targets, id, "", text); err != nil {
					return err
				}
				cells, _ := b["cells"].(object)
				for key, raw := range cells {
					cell, _ := raw.(object)
					if err := edit.text(targets, id, key, cell); err != nil {
						return err
					}
				}
			}
			if edit.unresolved > 0 {
				unresolved[p.ID] = edit.unresolved
			}
			if edit.count > 0 {
				edits = append(edits, edit)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	affected := map[string]int{}
	links := 0
	for _, edit := range edits {
		affected[edit.id] = edit.count
		links += edit.count
	}
	report := object{"origin": origin, "dryRun": dry, "spaceId": space, "skipped": skipped, "linksByPage": affected, "unresolvedByPage": unresolved}
	if !dry && len(edits) > 0 {
		backup, err := serve.Backup(ctx, c.root, c.exe, c.core, folder)
		if err != nil {
			return err
		}
		if backup.Space != space {
			return colabstore.ErrConflict
		}
		report["backup"], report["warning"] = backup, backupWarning
		if _, err := c.applyLinkEdits(ctx, edits, folder); err != nil {
			return err
		}
	}
	report["links"] = links
	report["pages"] = len(edits)
	return c.print(report)
}

func (c *command) applyLinkEdits(ctx context.Context, edits []linkEdit, folder string) (int, error) {
	links := 0
	for _, edit := range edits {
		var receipt *colabschema.BlockReceipt
		var release []string
		outcome, err := c.structuredOnce(ctx, edit.id, newID(), edit.revision, "blocks", "block.batch", object{"ops": edit.ops}, &receipt, &release)
		if err == nil && outcome.Status != "committed" {
			err = colabstore.ErrConflict
		}
		if err != nil {
			return links, fmt.Errorf("page %s after %d links (backup %s): %w", edit.id, links, folder, err)
		}
		links += edit.count
	}
	return links, nil
}
