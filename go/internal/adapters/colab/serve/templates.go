package serve

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

type TemplateRow struct {
	Name    string `json:"name"`
	ID      string `json:"id,omitempty"`
	Layout  string `json:"layout"`
	Summary string `json:"summary"`
	Source  string `json:"source"`
	Default bool   `json:"default"`
	UsedBy  int    `json:"usedBy"`
	Author  string `json:"author,omitempty"`
	// What template show adds, from the same read. Text is nil for a page
	// that no longer offers its template.
	Text    *string `json:"-"`
	Short   string  `json:"-"`
	Updated *int64  `json:"-"`
}
type TemplateListing struct {
	pages     []string
	Default   string        `json:"default"`
	Gone      string        `json:"defaultGone,omitempty"`
	Templates []TemplateRow `json:"templates"`
}

func defaultTemplate(root string) string {
	layout, err := extstate.ExistingLayout(root, "colab", []string{"settings.json"})
	if err != nil || layout == nil {
		return ""
	}
	doc, err := extstate.New(root, filepath.Join(layout.Directory, "settings.json"), 4096, "tmt colab template ls")
	if err != nil {
		return ""
	}
	raw, err := doc.Read()
	var settings struct {
		Default string `json:"defaultTemplate"`
	}
	if err != nil || json.Unmarshal(raw, &settings) != nil || !colabschema.TemplateSelector(settings.Default) {
		return ""
	}
	return settings.Default
}

// ListTemplates opens an independent read-only fold so a long catalog scan
// never holds the service writer lock. Only display metadata leaves the fold.
func ListTemplates(ctx context.Context, root, exe string) (TemplateListing, error) {
	return listTemplates(ctx, defaultTemplate(root), true, func(list func(*colabstore.Catalog, pageReader) error) error {
		return ReadSpace(ctx, root, exe, func(r *Reading) error { return list(r.Catalog, r.Read) })
	})
}

var (
	errTemplateUnknown   = errors.New("COLAB_TEMPLATE_UNKNOWN")
	errTemplateAmbiguous = errors.New("COLAB_TEMPLATE_AMBIGUOUS")
)

// Explicit selections can repair a missing or ambiguous configured default.
func FindTemplate(ctx context.Context, root, exe, selector string) (TemplateRow, error) {
	list, err := templateCatalog(ctx, root, exe, selector, false)
	if err != nil {
		return TemplateRow{}, err
	}
	return list.Selected(), nil
}

func (l TemplateListing) Selected() TemplateRow {
	for _, r := range l.Templates {
		if r.Default {
			return r
		}
	}
	return TemplateRow{}
}

// A CLI read owns a temporary reader for the callback. Browser creation
// already has the live owner and must not settle edits through its own socket.
type templateReader func(func(*page.Owner) error) error

func templateCatalog(ctx context.Context, root, exe, selector string, fallback bool) (TemplateListing, error) {
	return readTemplateCatalog(ctx, selector, fallback, func(f func(*page.Owner) error) error {
		return ReadLocal(ctx, root, exe, f)
	})
}

// readTemplateCatalog takes each page as it is when its turn comes: a write
// that starts from a template checks that template again.
func readTemplateCatalog(ctx context.Context, selector string, fallback bool, read templateReader) (TemplateListing, error) {
	return listTemplates(ctx, selector, fallback, func(list func(*colabstore.Catalog, pageReader) error) error {
		return read(func(o *page.Owner) error {
			catalog, err := o.Store.Catalog(ctx, o.Key)
			if err != nil {
				return err
			}
			return list(catalog, o.Read)
		})
	})
}

type pageReader func(context.Context, string) (*page.View, error)

func listTemplates(ctx context.Context, selector string, fallback bool, read func(func(*colabstore.Catalog, pageReader) error) error) (TemplateListing, error) {
	var out TemplateListing
	for _, b := range colabschema.BuiltInTemplates() {
		out.Templates = append(out.Templates, TemplateRow{Name: b.Name, Layout: b.Layout, Summary: b.Summary, Source: "builtIn"})
	}
	builtin := len(out.Templates)
	used := map[string]int{}
	var pages []string
	err := read(func(catalog *colabstore.Catalog, read pageReader) error {
		out.Templates, pages = out.Templates[:builtin], nil
		clear(used)
		for _, p := range catalog.Pages {
			pages = append(pages, p.ID)
			v, err := read(ctx, p.ID)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				continue
			}
			meta, _ := v.Content["meta"].(object)
			if meta["pageType"] == "shell" {
				continue
			}
			if from, ok := meta["fromTemplate"].(object); ok {
				if name, ok := from["name"].(string); ok {
					used[name]++
				}
			}
			mark, ok := meta["template"].(object)
			if !ok {
				continue
			}
			name, _ := mark["name"].(string)
			summary, _ := mark["description"].(string)
			layout, _ := meta["layout"].(string)
			author, _ := meta["originalAuthor"].(string)
			row := TemplateRow{Name: name, ID: p.ID, Source: "space", Layout: cmp.Or(layout, "freeform"), Summary: summary, Author: author, Short: catalog.ShortID(p.ID), Updated: p.Updated}
			if offered, err := v.Template(); err == nil {
				row.Text = &offered.Source
			}
			out.Templates = append(out.Templates, row)
		}
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return TemplateListing{}, err
	}
	slices.SortFunc(out.Templates[builtin:], func(a, b TemplateRow) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	for i, row := range out.Templates {
		out.Templates[i].UsedBy = used[row.Name]
	}
	out.pages = pages
	err = out.selectDefault(selector, fallback)
	return out, err
}

func (l *TemplateListing) selectDefault(selector string, fallback bool) error {
	selected, err := l.index(selector)
	if err != nil {
		return err
	}
	if selected < 0 {
		if !fallback {
			return errTemplateUnknown
		}
		selected = 0
		l.Gone = selector
	}
	l.Templates[selected].Default = true
	l.Default = l.Templates[selected].Name
	return nil
}

// Lookup uses the same name and unique page prefix rules without changing the configured default.
func (l TemplateListing) Lookup(selector string) (TemplateRow, error) {
	index, err := l.index(selector)
	if err != nil {
		return TemplateRow{}, err
	}
	if index < 0 {
		return TemplateRow{}, errTemplateUnknown
	}
	return l.Templates[index], nil
}
func (l TemplateListing) index(selector string) (int, error) {
	selected := -1
	for i, row := range l.Templates {
		if row.Name == selector {
			if selected >= 0 {
				return -1, errTemplateAmbiguous
			}
			selected = i
		}
	}
	if selected < 0 && len(selector) >= 8 {
		matches := 0
		for _, id := range l.pages {
			if strings.HasPrefix(id, selector) {
				matches++
			}
		}
		for i, row := range l.Templates {
			if strings.HasPrefix(row.ID, selector) {
				if selected >= 0 {
					return -1, errTemplateAmbiguous
				}
				selected = i
			}
		}
		if selected < 0 && matches > 1 {
			return -1, errTemplateAmbiguous
		}
	}

	return selected, nil
}

func (s *Server) setTemplateDefault(ctx context.Context, operation string, payload []byte) (object, error) {
	// An explicit null selects starter. A missing key must never clear the setting.
	var fields map[string]*string
	if strict(payload, &fields) != nil || len(fields) != 1 {
		return nil, colabstore.ErrInvalid
	}
	value, present := fields["template"]
	if !present || value != nil && !colabschema.TemplateSelector(*value) {
		return nil, colabstore.ErrInvalid
	}
	selector := "starter"
	if value != nil {
		selector = *value
	}
	row, err := FindTemplate(ctx, s.root, s.exe, selector)
	if errors.Is(err, errTemplateUnknown) || errors.Is(err, errTemplateAmbiguous) {
		return nil, colabstore.ErrInvalid
	}
	if err != nil {
		return nil, err
	}
	if _, err := SetDefaultTemplate(ctx, s.root, row, false); err != nil {
		return nil, err
	}
	return object{"operationId": operation, "default": row.Name}, nil
}

// A user default follows the page across renames. When clearing a removed
// template compare under the settings lock so a newer selection survives.
func SetDefaultTemplate(ctx context.Context, root string, row TemplateRow, remove bool) (bool, error) {
	if remove {
		if current := defaultTemplate(root); current == "" || current != row.ID && current != row.Name {
			return false, nil
		}
	}
	layout, err := extstate.OpenLayout(root, "colab", []string{"settings.json"})
	if err != nil {
		return false, err
	}
	doc, err := extstate.New(root, filepath.Join(layout.Directory, "settings.json"), 4096, "tmt colab template default")
	if err != nil {
		return false, err
	}
	changed := false
	err = doc.Update(ctx, func(raw []byte) ([]byte, error) {
		fields := map[string]json.RawMessage{}
		if len(raw) > 0 && (json.Unmarshal(raw, &fields) != nil || fields == nil) {
			return nil, errors.New("invalid Colab settings")
		}
		if remove {
			var current string
			if json.Unmarshal(fields["defaultTemplate"], &current) != nil || current == "" || current != row.Name && current != row.ID {
				return raw, nil
			}
		}
		if remove || row.Name == "starter" {
			delete(fields, "defaultTemplate")
		} else {
			value, err := json.Marshal(cmp.Or(row.ID, row.Name))
			if err != nil {
				return nil, err
			}
			fields["defaultTemplate"] = value
		}
		changed = true
		return json.Marshal(fields)
	})
	return changed, err
}

// TemplateRules returns nonempty HTML comments in source order.
func TemplateRules(source string) []string {
	rules := []string{}
	for {
		_, after, ok := strings.Cut(source, "<!--")
		if !ok {
			break
		}
		comment, rest, ok := strings.Cut(after, "-->")
		if !ok {
			break
		}
		if text := strings.Join(strings.Fields(comment), " "); text != "" {
			rules = append(rules, text)
		}
		source = rest
	}
	return rules
}

func templateDescription(title string) string {
	line := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, title)
	line = strings.Join(strings.Fields(line), " ")
	end := min(len(line), colabschema.TemplateDescriptionBytes)
	for end < len(line) && !utf8.RuneStart(line[end]) {
		end--
	}
	return strings.TrimSpace(line[:end])
}

// Copies must not acquire questions that the source page never registered.
// Check ignored blocks too, using the same parsed source as page check.
func templateQuestions(source string, meta object) error {
	report, err := pagecheck.Check(source)
	if err != nil {
		return err
	}
	entries := map[string]object{}
	questions, _ := meta["questions"].([]any)
	for _, raw := range questions {
		q, _ := raw.(object)
		id, _ := q["id"].(string)
		entries[id] = q
	}
	creator, _ := meta["creator"].(object)
	agent, _ := creator["agent"].(object)
	if agent == nil {
		if recipient, ok := meta["creationRecipient"].(object); ok {
			agent = object{"id": recipient["agentId"], "name": meta["originalAuthor"]}
		}
	}
	for _, block := range report.QuestionSources {
		if !pagecheck.ValidQuestionID(block.ID) {
			continue
		}
		q := entries[block.ID]
		if q == nil {
			return errors.New("COLAB_QUESTION_UNREGISTERED")
		}
		target, _ := q["agent"].(object)
		if target == nil {
			target = agent
		}
		if who := strings.TrimSpace(block.Agent); who != "" && who != target["name"] && who != target["id"] {
			return errors.New("COLAB_QUESTION_AGENT_MISMATCH")
		}
	}
	return nil
}

// SaveTemplate serializes competing names across pages. Publish checks
// the edited revision again at the offline owner or the live socket.
func SaveTemplate(ctx context.Context, root, exe, id, op, name string, desc *string) (object, error) {
	lock, err := colabstore.AcquireTemplateLock(ctx, root)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	var description, layout string
	var rules int

	out, err := Publish(ctx, root, exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		meta, _ := v.Content["meta"].(object)
		if meta["pageType"] != nil {
			return nil, errors.New("COLAB_TEMPLATE_UNSUPPORTED")
		}
		if !colabschema.TemplateSelector(name) {
			return nil, errors.New("COLAB_TEMPLATE_NAME_INVALID")
		}
		for _, builtin := range colabschema.BuiltInTemplates() {
			if name == builtin.Name {
				return nil, errors.New("COLAB_TEMPLATE_NAME_RESERVED")
			}
		}
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return nil, err
		}
		for _, row := range catalog.Pages {
			if row.ID == id {
				continue
			}
			other, err := o.Read(ctx, row.ID)
			if err != nil {
				return nil, err
			}
			otherMeta, _ := other.Content["meta"].(object)
			mark, _ := otherMeta["template"].(object)
			if mark["name"] == name {
				return nil, errors.New("COLAB_TEMPLATE_NAME_TAKEN")
			}
		}
		src, _ := v.Content["html"].(string)
		if err := templateQuestions(src, meta); err != nil {
			return nil, err
		}
		layout, _ = meta["layout"].(string)
		if layout == "" {
			return nil, errors.New("COLAB_TEMPLATE_NEEDS_LAYOUT")
		}
		mark, _ := meta["template"].(object)
		switch {
		case desc != nil:
			description = *desc
		case mark != nil:
			description, _ = mark["description"].(string)
		default:
			title, _ := meta["title"].(string)
			description = templateDescription(title)
		}
		if !colabschema.ValidTemplateDescription(description) {
			return nil, errors.New("COLAB_TEMPLATE_DESCRIPTION_INVALID")
		}
		rules = len(TemplateRules(src))
		if current, err := v.Template(); err == nil && current.Name == name && current.Description == description {
			return nil, nil
		}
		edit := object{"kind": "template", "action": "template.set", "body": object{"name": name, "description": description}}
		attribute(edit, w.ID)
		return o.PrepareContent(ctx, v, w, op, colabdecoder.ContentEdit{Structured: edit})
	})
	if err != nil {
		return nil, err
	}
	return object{"pageId": id, "name": name, "description": description, "layout": layout, "rules": rules, "revision": out.Revision, "changed": out.Status == "committed"}, nil
}
