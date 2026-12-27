package colabschema

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

var ErrAttachment = errors.New("unresolved Colab block attachment")

func references(blocks fieldsMap, includeDeleted bool) map[string]bool {
	result := map[string]bool{}
	for _, raw := range blocks {
		block := obj(raw)
		if !includeDeleted && has(block, "deleted") {
			continue
		}
		props := obj(block["props"])
		if stringOf(block["type"]) == "mockup" {
			mockupReferences(props, result)
		}
		for _, key := range [][2]string{{"images", "src"}, {"files", "href"}} {
			list, _ := props[key[0]].([]any)
			for _, item := range list {
				if token, ok := strings.CutPrefix(stringOf(obj(item)[key[1]]), "colab-attachment:"); ok {
					result[token] = true
				}
			}
		}
	}
	return result
}

// mockupReferences adds the tokens a mockup's markup and each of its screens'
// markup name (#8036): the well-formed `<img src="colab-attachment:…">` the
// page check's bounded parser finds, which are what its frame resolves.
func mockupReferences(props fieldsMap, result map[string]bool) {
	sources := []any{props["markup"]}
	screens, _ := props["screens"].([]any)
	for _, screen := range screens {
		sources = append(sources, obj(screen)["markup"])
	}
	for _, source := range sources {
		markup, ok := source.(string)
		if !ok || !strings.Contains(markup, "colab-attachment:") {
			continue
		}
		report, err := pagecheck.Check(markup)
		if err != nil {
			continue
		}
		for _, reference := range report.References {
			result[reference.Token] = true
		}
	}
}

var attachmentName = regexp.MustCompile(`colab-attachment:([0-9a-f]{8})(-[0-9a-f-]{27})?`)

// RenameFiles returns the blocks with other IDs for their files, which names has
// by the old ones. Whatever names a file by the start of its ID still does.
func RenameFiles(blocks map[string]any, names map[string]string) map[string]any {
	if len(names) == 0 {
		return blocks
	}
	var walk func(value any) any
	walk = func(value any) any {
		switch v := value.(type) {
		case string:
			return attachmentName.ReplaceAllStringFunc(v, func(token string) string {
				id := strings.TrimPrefix(token, "colab-attachment:")
				for old, now := range names {
					if matches(id, old) {
						return "colab-attachment:" + now[:len(id)]
					}
				}
				return token
			})
		case []any:
			out := make([]any, len(v))
			for i := range v {
				out[i] = walk(v[i])
			}
			return out
		case map[string]any:
			out := make(map[string]any, len(v))
			for key := range v {
				out[key] = walk(v[key])
			}
			return out
		}
		return value
	}
	out := maps.Clone(blocks)
	for id, raw := range blocks {
		block := maps.Clone(obj(raw))
		if props := obj(block["props"]); props != nil {
			block["props"] = walk(map[string]any(props))
			out[id] = map[string]any(block)
		}
	}
	return out
}

func matches(token, id string) bool {
	return token == id || len(token) == 8 && strings.HasPrefix(id, token)
}

// KeptAttachments includes tombstones until the undo window closes. Legacy
// HTML can name any descriptor, so a converted page keeps all of them.
func KeptAttachments(blocks fieldsMap, source string, ids []string) []string {
	if source != "" {
		return slices.Clone(ids)
	}
	refs := references(blocks, true)
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
		for token := range refs {
			if matches(token, id) {
				return false
			}
		}
		return true
	})
}

var shortAttachment = regexp.MustCompile(`colab-attachment:([a-f0-9]{8})(?:["'[:space:]>]|/?>|$)`)

func admitAttachments(before, after fieldsMap, current []colabmodel.AttachmentDescriptor, change colabmodel.DocumentAttachmentChange, source string) ([]colabmodel.AttachmentDescriptor, error) {
	next := current
	changed := len(change.Set)+len(change.Remove) > 0
	if changed {
		if change.Validate(sha256.Sum256([]byte(source))) != nil {
			return nil, ErrInvalid
		}
		var err error
		next, err = change.Apply(current)
		if err != nil {
			return nil, ErrInvalid
		}
	}
	resolve := func(token string, list []colabmodel.AttachmentDescriptor) (int, string) {
		count, id := 0, ""
		for _, d := range list {
			if matches(token, d.AttachmentID) {
				count++
				id = d.AttachmentID
			}
		}
		return count, id
	}
	if before == nil && after == nil {
		// An existing short reference must not become ambiguous on save.
		shared := map[string]bool{}
		for _, d := range change.Set {
			prefix := d.AttachmentID[:8]
			old, _ := resolve(prefix, current)
			now, _ := resolve(prefix, next)
			if old == 1 && now > 1 {
				shared[prefix] = true
			}
		}
		if len(shared) > 0 {
			for _, m := range shortAttachment.FindAllStringSubmatch(source, -1) {
				if shared[m[1]] {
					return nil, ErrAttachment
				}
			}
		}
	}
	previous := references(before, false)
	for token := range references(after, false) {
		old, id := resolve(token, current)
		now, _ := resolve(token, next)
		if !previous[token] && (!attachmentToken("colab-attachment:"+token) || now != 1) || old == 1 && (now > 1 || slices.Contains(change.Remove, id)) {
			return nil, ErrAttachment
		}
	}
	if !changed {
		return nil, nil
	}
	if next == nil {
		next = []colabmodel.AttachmentDescriptor{}
	}
	return next, nil
}

func editAttachments(before, after, meta fieldsMap, value any, source string) error {
	var current []colabmodel.AttachmentDescriptor
	if list := meta["attachments"]; list != nil {
		raw, err := json.Marshal(list)
		if err != nil || json.Unmarshal(raw, &current) != nil {
			return ErrInvalid
		}
	}
	var change colabmodel.DocumentAttachmentChange
	if value != nil {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		change, err = colabmodel.ParseDocumentAttachmentChange(raw)
		if err != nil {
			return err
		}
	}
	next, err := admitAttachments(before, after, current, change, source)
	if err != nil || next == nil {
		return err
	}
	if len(next) == 0 {
		delete(meta, "attachments")
		return nil
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var values []any
	if err = d.Decode(&values); err != nil {
		return err
	}
	meta["attachments"] = values
	return nil
}

// MissingFiles names the files that a block shows and that ids does not have:
// by the name the block gives, or else by the reference.
func MissingFiles(blocks map[string]any, ids []string) []string {
	names := map[string]string{}
	for _, raw := range blocks {
		list, _ := obj(obj(raw)["props"])["files"].([]any)
		for _, item := range list {
			if token, ok := strings.CutPrefix(stringOf(obj(item)["href"]), "colab-attachment:"); ok {
				names[token] = stringOf(obj(item)["name"])
			}
		}
	}
	missing := []string{}
	for token := range references(blocks, false) {
		if !slices.ContainsFunc(ids, func(id string) bool { return matches(token, id) }) {
			missing = append(missing, cmp.Or(names[token], token))
		}
	}
	slices.Sort(missing)
	return missing
}
