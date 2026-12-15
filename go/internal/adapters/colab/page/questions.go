package page

import (
	"context"
	legacy "encoding/json"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"maps"
	"slices"
	"strings"
)

// Form is the compact question tuple shared with the app. The first round
// retains the v1 digest. Identical wording in another round is a new form.
type Form struct {
	Round        uint64
	Prompt, Kind string
	Choices      [][2]*string
}

func (f Form) Encode() ([]byte, error) {
	if f.Round == 0 {
		return nil, ErrInvalid
	}
	fields := []any{1}
	if f.Round > 1 {
		fields = []any{2, f.Round}
	}
	return json.Marshal(append(fields, f.Prompt, f.Kind, f.Choices))
}
func ParseForm(raw []byte) (Form, error) {
	var fields []jsontext.Value
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 4 && len(fields) != 5 {
		return Form{}, ErrInvalid
	}
	f := Form{Round: 1}
	if len(fields) == 5 {
		if string(fields[0]) != "2" || json.Unmarshal(fields[1], &f.Round) != nil || f.Round < 2 {
			return Form{}, ErrInvalid
		}
		fields = fields[1:]
	} else if string(fields[0]) != "1" {
		return Form{}, ErrInvalid
	}
	if fields[1].Kind() != '"' || fields[2].Kind() != '"' || fields[3].Kind() != '[' || json.Unmarshal(fields[1], &f.Prompt) != nil || json.Unmarshal(fields[2], &f.Kind) != nil || json.Unmarshal(fields[3], &f.Choices) != nil {
		return Form{}, ErrInvalid
	}
	for _, choice := range f.Choices {
		if choice[0] == nil {
			return Form{}, ErrInvalid
		}
	}
	return f, nil
}
func FormApplies(recorded, current *string) bool {
	return current == nil || recorded != nil && *recorded == *current
}

func (f Form) selection(body string) string {
	prefix := "Answer to “" + f.Prompt + "”"
	if f.Round > 1 {
		prefix += " (round " + number(f.Round) + ")"
	}
	text, ok := strings.CutPrefix(body, prefix+": ")
	if !ok {
		return body
	}
	if i := strings.LastIndex(text, "\nPage: "); i >= 0 {
		return text[:i]
	}
	return text
}

func (o *Owner) QuestionStates(ctx context.Context, v *View, bind bool) ([]any, error) {
	registry, _ := object(v.Content["meta"])["questions"].([]any)
	if len(registry) == 0 {
		return []any{}, nil
	}
	c, owners := v.conversations()
	forms := map[string]Form{}
	blocks := object(v.Content["blocks"])
	if blocks != nil {
		var err error
		forms, err = BlockForms(blocks)
		if err != nil {
			return nil, err
		}
	}
	current := map[string]*string{}
	for id, f := range forms {
		raw, err := f.Encode()
		if err != nil {
			return nil, err
		}
		value := string(raw)
		current[id] = &value
	}
	recorded, err := o.Store.AnswerForms(ctx, o.Key, c.PageID, v.Revision, nil)
	if err != nil {
		return nil, err
	}
	if bind && blocks != nil {
		missing := map[colabstore.AnswerKey]*string{}
		c.eachAnswer(owners, func(comment Comment) {
			key := colabstore.AnswerKey{Writer: comment.Writer, Message: comment.Id}
			if _, ok := recorded[key]; !ok {
				missing[key] = current[comment.QuestionID]
			}
		})
		if len(missing) > 0 {
			recorded, err = o.Store.AnswerForms(ctx, o.Key, c.PageID, v.Revision, missing)
			if err != nil {
				return nil, err
			}
		}
	}
	rows, _, err := c.questionRows(registry, owners, current, recorded)
	for _, item := range rows {
		q := object(item)
		if f, ok := forms[str(q["id"])]; ok {
			q["title"] = f.Prompt
		}
	}
	return rows, err
}

func BlockForms(blocks Object) (map[string]Form, error) {
	if colabschema.ValidateBlocks(blocks) != nil {
		return nil, ErrInvalid
	}
	forms := map[string]Form{}
	for id, value := range blocks {
		b := object(value)
		if b["type"] != "question" || b["deleted"] != nil || object(blocks[str(b["parent"])])["deleted"] != nil {
			continue
		}
		p := object(b["props"])
		round := uint64(1)
		if p["round"] != nil {
			literal, ok := p["round"].(legacy.Number)
			if !ok {
				return nil, ErrInvalid
			}
			n, err := literal.Int64()
			if err != nil {
				return nil, err
			}
			round = uint64(n)
		}
		f := Form{Round: round, Prompt: str(object(b["text"])["s"]), Kind: str(p["kind"])}
		if f.Kind == "" {
			f.Kind = "single"
		}
		if f.Kind != "short" {
			choices, _ := p["choices"].([]any)
			for _, item := range choices {
				label := str(item)
				f.Choices = append(f.Choices, [2]*string{&label, nil})
			}
		}
		forms[id] = f
	}
	return forms, nil
}

// Template freezes a user template at the exact source digest. The renderer
// owns rewriting author markup for the new creator.
type Template struct{ Name, Description, Revision, Source, Page string }

func (v *View) Template() (Template, error) {
	mark := object(object(v.Content["meta"])["template"])
	if mark == nil || !v.snapshot.Authority.Policy.Writable() {
		return Template{}, ErrInvalid
	}
	source := str(v.Content["html"])
	return Template{str(mark["name"]), str(mark["description"]), "v1:" + sha([]byte(source)), source, v.snapshot.Authority.Page}, nil
}
func (o *Owner) Templates(ctx context.Context, pages []string) ([]Template, error) {
	var result []Template
	for _, page := range slices.Compact(slices.Sorted(slices.Values(pages))) {
		v, err := o.Read(ctx, page)
		if err != nil {
			return nil, err
		}
		if object(v.Content["meta"])["template"] == nil || !v.snapshot.Authority.Policy.Writable() {
			continue
		}
		template, err := v.Template()
		if err != nil {
			return nil, err
		}
		result = append(result, template)
	}
	return result, nil
}

func (o *Owner) Instantiate(ctx context.Context, template Template, page string, writer Writer, meta Object, rewrite func(string, Object) (string, error)) error {
	v, err := o.Read(ctx, template.Page)
	if err != nil {
		return err
	}
	current, err := v.Template()
	if err != nil || current != template || rewrite == nil || meta == nil || meta["template"] != nil {
		return ErrInvalid
	}
	source, err := rewrite(current.Source, object(meta["creator"]))
	if err != nil {
		return err
	}
	creation := maps.Clone(meta)
	creation["fromTemplate"] = Object{"name": current.Name, "revision": current.Revision}
	return o.Create(ctx, page, writer, Object{"html": source, "meta": creation})
}
