package serve

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// Built-ins are staged from the same HTML sources as Rust. The generated
// starter supplies style, but the layout owns the frame and examples.
func BuiltInSource(tree fs.FS, name, creator string, generate func() string, supplied string) (string, error) {
	if !colabschema.TemplateSelector(name) {
		return "", colabstore.ErrInvalid
	}
	if tree == nil {
		return "", ErrUnavailable
	}
	raw, err := fs.ReadFile(tree, "templates/"+name+".html")
	if err != nil {
		return "", err
	}
	guide, err := fs.ReadFile(tree, "skills/tmt-colab/references/page-style.md")
	if err != nil {
		return "", err
	}
	const frame = "  body {\n    max-width: 1280px;\n    margin: 0 auto;\n    padding: 16px;\n  }\n"
	_, region, marked := strings.Cut(string(guide), "<!-- BEGIN generated page style -->")
	_, block, opened := strings.Cut(region, "```html\n")
	starter, _, closed := strings.Cut(block, "```")
	style, _, examples := strings.Cut(starter, "<!-- Examples to copy")
	if !marked || !opened || !closed || !examples || !strings.Contains(style, frame) {
		return "", ErrUnavailable
	}
	source := strings.ReplaceAll(string(raw), "{{style}}", strings.TrimRightFunc(strings.Replace(style, frame, "", 1), unicode.IsSpace))
	var b strings.Builder
	replace := func(part string) string {
		if creator == "" {
			return strings.ReplaceAll(part, ` data-agent="Your agent name"`, "")
		}
		return strings.ReplaceAll(part, `data-agent="Your agent name"`, `data-agent="`+pagecheck.EscapeTemplateAgent(creator)+`"`)
	}
	ids := map[string]string{}
	for {
		part, rest, ok := strings.Cut(source, "{{uuid:")
		b.WriteString(replace(part))
		if !ok {
			return b.String(), nil
		}
		key, after, ok := strings.Cut(rest, "}}")
		if !ok || key == "" {
			return "", ErrUnavailable
		}
		if ids[key] == "" {
			if generate != nil {
				ids[key] = generate()
			} else {
				if len(supplied) < b.Len()+36 {
					return "", colabstore.ErrInvalid
				}
				id := supplied[b.Len() : b.Len()+36]
				if !colabmodel.ValidGeneratedID(id) {
					return "", colabstore.ErrInvalid
				}
				ids[key] = id
			}
		}
		b.WriteString(ids[key])
		source = after
	}
}

func (c Create) CreatorName() string {
	agent, _ := c.Creator["agent"].(object)
	name, _ := agent["name"].(string)
	return name
}

var errTemplateChanged = errors.New("COLAB_TEMPLATE_CHANGED")

// CopyTemplate prepares the same HTML and layout for CLI and browser creates.
// The catalog's source field identifies the origin, never the page contents.
// ReadLocal can settle pending writes, so do this before taking the writer lock.
func (c *Create) CopyTemplate(ctx context.Context, root, exe string, tree fs.FS, row TemplateRow) error {
	c.Template, c.TemplatePage = row.Name, row.ID
	c.Layout = object{"kind": row.Layout}
	if row.ID == "" {
		source, err := BuiltInSource(tree, row.Name, c.CreatorName(), colabmodel.NewGeneratedID, "")
		c.Source = source
		return err
	}
	return ReadLocal(ctx, root, exe, func(o *page.Owner) error {
		v, err := o.Read(ctx, row.ID)
		if err != nil {
			return err
		}
		tpl, err := v.Template()
		if err != nil || tpl.Name != row.Name {
			return errTemplateChanged
		}
		meta, _ := v.Content["meta"].(object)
		if meta["layout"] == nil {
			return errors.New("COLAB_TEMPLATE_NEEDS_LAYOUT")
		}
		c.Layout["kind"] = meta["layout"]
		if reason := meta["layoutReason"]; reason != nil {
			c.Layout["reason"] = reason
		}
		c.Source, err = pagecheck.RewriteTemplateAgents(tpl.Source, c.CreatorName())
		return err
	})
}

// The caller supplies source for preflight. Derive the registry and provenance
// from the owner's template under the writer lock, never from client metadata.
func (s *Server) admitTemplate(ctx context.Context, c Create, meta object) error {
	if c.PageType != "" || c.Template == "" {
		return colabstore.ErrInvalid
	}
	from := object{"name": c.Template}
	var entries []any
	if c.TemplatePage == "" {
		row, ok := builtin(c.Template)
		if s.app == nil || !ok || row.Layout != meta["layout"] {
			return colabstore.ErrInvalid
		}
		expected, err := BuiltInSource(s.app.embedded, c.Template, c.CreatorName(), nil, c.Source)
		if err != nil || expected != c.Source {
			return colabstore.ErrInvalid
		}
		report, err := pagecheck.Check(c.Source)
		if err != nil || len(report.QuestionSources) != len(report.Questions) {
			return colabstore.ErrInvalid
		}
		for _, q := range report.Questions {
			entry := object{"id": q.ID, "title": q.Title}
			if q.Group != nil {
				entry["group"] = *q.Group
			}
			entries = append(entries, entry)
		}
	} else {
		if !colabmodel.ValidGeneratedID(c.TemplatePage) {
			return colabstore.ErrInvalid
		}
		v, err := s.owner.Read(ctx, c.TemplatePage)
		if err != nil {
			return err
		}
		tpl, err := v.Template()
		orig, _ := v.Content["meta"].(object)
		if err != nil || tpl.Name != c.Template || orig["pageType"] != nil || orig["layout"] != meta["layout"] || orig["layoutReason"] != meta["layoutReason"] {
			return errTemplateChanged
		}
		expected, err := pagecheck.RewriteTemplateAgents(tpl.Source, c.CreatorName())
		if err != nil || expected != c.Source {
			return errTemplateChanged
		}
		from["revision"] = tpl.Revision
		entries, _ = orig["questions"].([]any)
	}
	meta["fromTemplate"] = from
	var questions []any
	for _, raw := range entries {
		original, _ := raw.(object)
		q := object{"id": original["id"], "state": "open"}
		for _, k := range []string{"title", "group"} {
			if val, ok := original[k]; ok {
				q[k] = val
			}
		}
		if agent := c.Creator["agent"]; agent != nil {
			q["agent"] = agent
		}
		attribute(q, s.local.ID)
		questions = append(questions, q)
	}
	if len(questions) > 0 {
		meta["questions"] = questions
	}
	return templateQuestions(c.Source, meta)
}

func builtin(name string) (TemplateRow, bool) {
	for _, b := range colabschema.BuiltInTemplates() {
		if b.Name == name {
			return TemplateRow{Name: b.Name, Layout: b.Layout, Summary: b.Summary, Source: "builtIn"}, true
		}
	}
	return TemplateRow{}, false
}

// StartTemplate skips the full page catalog for packaged templates, including
// the first create in a new space.
func StartTemplate(ctx context.Context, root, exe, selector string) (TemplateRow, string, error) {
	fallback := selector == ""
	if fallback {
		selector = defaultTemplate(root)
		if selector == "" {
			selector = "starter"
		}
	}
	if row, ok := builtin(selector); ok {
		return row, "", nil
	}
	list, err := templateCatalog(ctx, root, exe, selector, fallback)
	return list.Selected(), list.Gone, err
}
