package ops

import (
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// `layout validate` (layout.rs): an offline check of a board markup file
// against Squad's projected row schema and sources. No Core, config or data.

type layoutSource struct {
	source *ColumnSource
	format Format
}

type layoutRegistry struct{}

func (layoutRegistry) Compile(from, format string, scopes map[string]*tui.Schema) (layoutSource, error) {
	row := scopes["row"]
	if row == nil || row.Kind != tui.SchemaObject || row.Fields["id"].Kind != tui.SchemaStableID || !hasKey(row.Fields, "id") {
		return layoutSource{}, errors.New("Squad sources require lexical row.id: StableId")
	}
	source, ok := parseColumnSource(from, configFieldName, func(name string) bool {
		return configFieldName(name) && !containsString(ownFields, name)
	})
	if !ok {
		return layoutSource{}, errors.New("unknown Squad source " + Encode(from))
	}
	parsed, ok := parseFormat(format)
	if !ok {
		return layoutSource{}, errors.New("unknown Squad format " + Encode(format))
	}
	return layoutSource{source, parsed}, nil
}

func (layoutRegistry) Resolve(layoutSource, map[string]any) (*string, error) {
	return nil, errors.New("offline validation never acquires or materializes data")
}

func hasKey[V any](items map[string]V, key string) bool { _, ok := items[key]; return ok }

func layoutSchema(element *tui.MarkupElement) tui.Schema {
	fields := map[string]tui.Schema{}
	pending := []*tui.MarkupElement{element}
	for len(pending) > 0 {
		element := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for i := range element.Children {
			pending = append(pending, &element.Children[i])
		}
		for key, path := range element.Attributes {
			parts := strings.Split(path, ".")
			if len(parts) == 3 && (parts[1] == "fields" || parts[1] == "colors") && (key == "bind" || key == "token-bind") && configFieldName(parts[2]) {
				fields[parts[2]] = tui.ScalarSchema()
			}
		}
	}
	colors := map[string]tui.Schema{}
	for key, value := range fields {
		colors[key] = value
	}
	row := map[string]tui.Schema{"id": tui.StableIDSchema(), "fields": tui.ObjectSchema(fields), "colors": tui.ObjectSchema(colors)}
	for _, name := range []string{"name", "presence", "pending"} {
		row[name] = tui.ScalarSchema()
	}
	return tui.ObjectSchema(map[string]tui.Schema{
		"rows":  tui.CollectionSchema(tui.ObjectSchema(row)),
		"squad": tui.ObjectSchema(map[string]tui.Schema{"name": tui.ScalarSchema()}),
	})
}

func validateLayout(file, xml string) *SquadError {
	element, err := tui.Parse(file, xml)
	if err == nil {
		schema := layoutSchema(element)
		_, err = tui.CompileTemplate[layoutSource](file, element, &schema, layoutRegistry{})
	}
	if err != nil {
		return newError("LAYOUT_INVALID", err.Error())
	}
	return nil
}

// rustUTF8Error is std's Utf8Error Display.
func rustUTF8Error(data []byte) string {
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		if r != utf8.RuneError || size != 1 {
			i += size
			continue
		}
		// Count the bytes of the maximal invalid prefix Rust reports.
		width := 1
		if lead := data[i]; lead >= 0xC2 && lead <= 0xF4 {
			need := 2
			if lead >= 0xE0 {
				need = 3
			}
			if lead >= 0xF0 {
				need = 4
			}
			j := i + 1
			for j < len(data) && j < i+need && data[j]&0xC0 == 0x80 && validSecond(lead, data[j], j == i+1) {
				j++
			}
			if j == len(data) && j < i+need {
				return "incomplete utf-8 byte sequence from index " + strconv.Itoa(i)
			}
			width = j - i
		}
		return "invalid utf-8 sequence of " + strconv.Itoa(width) + " bytes from index " + strconv.Itoa(i)
	}
	return ""
}

func validSecond(lead, b byte, second bool) bool {
	if !second {
		return true
	}
	switch lead {
	case 0xE0:
		return b >= 0xA0
	case 0xED:
		return b <= 0x9F
	case 0xF0:
		return b >= 0x90
	case 0xF4:
		return b <= 0x8F
	}
	return true
}

// LayoutValidate reads a markup file (bounded) and checks it offline.
func LayoutValidate(path string) (*Object, *SquadError) {
	ioError := func(text string) *SquadError { return newError("LAYOUT_IO", path+": "+text) }
	file, err := os.Open(path)
	if err != nil {
		return nil, ioError(rustIOError(err))
	}
	data, err := io.ReadAll(io.LimitReader(file, tui.MaxBytes+1))
	file.Close()
	if err != nil {
		return nil, ioError(rustIOError(err))
	}
	if !utf8.Valid(data) {
		return nil, ioError(rustUTF8Error(data))
	}
	if err := validateLayout(path, string(data)); err != nil {
		return nil, err
	}
	return Obj("valid", true, "file", path, "version", Num(1), "schema", "squad-projected-v1"), nil
}

func (a *app) runLayout(sub *Matches) int {
	path, _ := sub.Sub.Value("file")
	document, err := LayoutValidate(path)
	return a.finish(document, err, func(term clistyle.Terminal) string {
		var b strings.Builder
		clistyle.WriteSuccess(&b, term, "Valid layout: "+path)
		return b.String()
	})
}
