package colabcmd

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func propertySummary(p colabschema.BlockProperty) string {
	kind := p.Type
	switch p.Type {
	case "boolean":
		kind = "bool"
	case "enum":
		kind = strings.Join(p.Values, "|")
	case "integer":
		kind = fmt.Sprintf("%d..%d", *p.Min, p.Max)
	case "string":
		kind = fmt.Sprintf("text(<=%dB)", p.MaxBytes)
	case "date":
		kind = p.Format
	case "custom":
		kind = p.Shape
	}
	if p.Required {
		kind += ", required"
	}
	if p.Default != "" {
		kind += ", default " + p.Default
	}
	return p.Name + " (" + kind + ")"
}

func blockExample(spec colabschema.BlockSpec) object {
	cmd := "tmt colab block insert PAGE --type " + spec.Name
	example := object{}
	if spec.ExampleProps != "" {
		example["props"] = json.RawMessage(spec.ExampleProps)
		cmd += " --props '" + spec.ExampleProps + "'"
	}
	if spec.ExampleText != "" {
		example["text"] = spec.ExampleText
		if strings.Contains(spec.ExampleText, "\n") {
			cmd += " --text $'" + strings.ReplaceAll(spec.ExampleText, "\n", `\n`) + "'"
		} else {
			cmd += " --text '" + spec.ExampleText + "'"
		}
	}
	example["command"] = cmd + " --json"
	return example
}

// block types is local reference material, available before Core or a
// Colab store has been installed.
func (c *command) blockTypes() error {
	var types []object
	var text strings.Builder
	for i, spec := range colabschema.BlockCatalog() {
		example := blockExample(spec)
		if c.json {
			types = append(types, object{"type": spec.Name, "purpose": spec.Purpose, "hasText": spec.HasText,
				"richText": spec.RichText, "retypeable": colabschema.Retypeable(spec.Name), "props": spec.Props, "example": example})
			continue
		}
		if i != 0 {
			text.WriteByte('\n')
		}
		mode := "no text"
		if spec.RichText {
			mode = "rich text"
		} else if spec.HasText {
			mode = "plain text"
		}
		fmt.Fprintf(&text, "%s (%s) — %s\n", spec.Name, mode, spec.Purpose)
		if len(spec.Props) > 0 {
			props := make([]string, len(spec.Props))
			for j, p := range spec.Props {
				props[j] = propertySummary(p)
			}
			fmt.Fprintf(&text, "  props: %s\n", strings.Join(props, ", "))
		}
		fmt.Fprintf(&text, "  example: %s\n", example["command"])
	}
	if c.json {
		return c.print(object{"types": types})
	}
	_, err := fmt.Fprint(c.out, text.String())
	return err
}

func decodeInput(s string) (any, error) {
	if !jsontext.Value(s).IsValid() {
		return nil, says(colabstore.ErrInvalid, "The input is not valid JSON, so nothing was changed. Check its quotes and brackets.")
	}
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

func (c *command) blockOps(verb string, args []string) ([]any, error) {
	// Text writes read their Markdown unless --no-markdown says otherwise.
	markdown := true
	ops, err := c.blockOpList(verb, args, &markdown)
	if err != nil {
		return nil, err
	}
	return inlineWrites(ops, markdown), nil
}

// inlineWrites asks every op that writes text to link the bare URLs it
// writes and read the Markdown it writes, unless it says so itself: a
// block's text, a replace or set, and a table's new or set cells.
func inlineWrites(ops []any, markdown bool) []any {
	for _, raw := range ops {
		op, ok := raw.(object)
		if !ok {
			continue
		}
		writes := false
		switch op["op"] {
		case "insert":
			_, writes = op["text"]
		case "text":
			_, replace := op["replace"]
			_, set := op["set"]
			writes = replace || set
		case "table":
			_, cells := op["cells"]
			writes = op["action"] == "add-row" && cells || op["action"] == "set-cell"
		}
		if !writes {
			continue
		}
		if _, ok := op["autolink"]; !ok {
			op["autolink"] = true
		}
		if _, ok := op["markdown"]; !ok && markdown {
			op["markdown"] = true
		}
	}
	return ops
}

func (c *command) blockOpList(verb string, args []string, markdown *bool) ([]any, error) {
	if verb == "batch" {
		if len(args) != 2 || args[0] != "--file" {
			return nil, colabstore.ErrInvalid
		}
		raw, err := readSource(c.stdin, args[1])
		if err != nil {
			return nil, err
		}
		v, err := decodeInput(raw)
		if err != nil {
			return nil, err
		}
		if wrapper, ok := v.(object); ok && len(wrapper) == 1 {
			v = wrapper["ops"]
		}
		ops, ok := v.([]any)
		if !ok || len(ops) == 0 || len(ops) > 256 {
			return nil, says(colabstore.ErrInvalid, "A batch file is a JSON list of 1 to 256 operations, so nothing was changed. tmt colab skill blocks shows them.")
		}
		return ops, nil
	}
	op := object{"op": verb}
	switch verb {
	case "insert":
	case "table", "move", "delete", "restore", "text", "retype", "reask", "props":
		if len(args) == 0 {
			return nil, colabstore.ErrInvalid
		}
		if !colabmodel.ValidGeneratedID(args[0]) && !isReference(args[0]) {
			return nil, noBlock(args[0])
		}
		op["id"] = args[0]
		args = args[1:]
	default:
		return nil, colabstore.ErrInvalid
	}
	if verb == "table" {
		if len(args) == 0 {
			return nil, errInputInvalid
		}
		op["action"], args = args[0], args[1:]
	}
	for len(args) > 0 {
		// --key=value is the same as --key value, for a value that starts with --.
		if name, value, joined := strings.Cut(args[0], "="); joined && strings.HasPrefix(name, "--") {
			args = append([]string{name, value}, args[1:]...)
		}
		if args[0] == "--first" && (verb == "insert" || verb == "move" || verb == "table") {
			if _, dup := op["after"]; dup {
				return nil, errInputInvalid
			}
			op["after"], args = nil, args[1:]
			continue
		}
		if args[0] == "--hide-narrow" && verb == "table" {
			if op["hideNarrow"] != nil {
				return nil, errInputInvalid
			}
			op["hideNarrow"], args = true, args[1:]
			continue
		}
		if args[0] == "--clear" && verb == "text" {
			if _, dup := op["clear"]; dup {
				return nil, colabstore.ErrInvalid
			}
			op["clear"], args = true, args[1:]
			continue
		}
		if args[0] == "--no-markdown" && *markdown && (verb == "insert" || verb == "text" || verb == "table") {
			*markdown, args = false, args[1:]
			continue
		}
		if len(args) < 2 {
			return nil, colabstore.ErrInvalid
		}
		key, ok := strings.CutPrefix(args[0], "--")
		value := args[1]
		// Props take repeated --set KEY=VALUE and --unset KEY, as the native CLI does.
		if ok && verb == "props" && (key == "set" || key == "unset") && !strings.HasPrefix(strings.TrimSpace(value), "{") && !strings.HasPrefix(strings.TrimSpace(value), "[") {
			args = args[2:]
			if key == "unset" {
				list, _ := op["unset"].([]any)
				op["unset"] = append(list, value)
				continue
			}
			name, raw, found := strings.Cut(value, "=")
			if !found || name == "" {
				return nil, fmt.Errorf("%w: --set takes KEY=VALUE, not %s", colabstore.ErrInvalid, value)
			}
			set, _ := op["set"].(object)
			if set == nil {
				set = object{}
				op["set"] = set
			}
			if name == "progress" && raw == "" {
				list, _ := op["unset"].([]any)
				op["unset"] = append(list, name)
				continue
			}
			parsed, err := decodeInput(raw)
			if err != nil {
				parsed = raw
			}
			set[name] = parsed
			continue
		}
		if _, dup := op[key]; !ok || dup {
			return nil, colabstore.ErrInvalid
		}
		args = args[2:]
		switch key {
		case "row", "column", "name", "width":
			if verb != "table" || key == "width" && value != "auto" && value != "narrow" {
				return nil, errInputInvalid
			}
			op[key] = value
		case "cell":
			switch verb {
			case "text":
				op[key] = value
			case "table":
				name, text, ok := strings.Cut(value, "=")
				if !ok || name == "" {
					return nil, errInputInvalid
				}
				cells, _ := op["cells"].(object)
				if cells == nil {
					cells = object{}
					op["cells"] = cells
				}
				cells[name] = text
			default:
				return nil, errInputInvalid
			}
		case "level":
			if verb != "retype" || value != "2" && value != "3" {
				return nil, errInputInvalid
			}
			op[key] = json.Number(value)
		case "id", "type", "text", "parent", "after", "find", "replace":
			op[key] = value
		case "mark", "value", "from", "to":
			if verb != "text" {
				return nil, colabstore.ErrInvalid
			}
			op[key] = value
		case "props", "set", "unset":
			v, err := decodeInput(value)
			if err != nil {
				return nil, err
			}
			op[key] = v
		case "text-file", "file", "base-file":
			var k string
			switch {
			case verb == "insert" && key == "text-file":
				k = "text"
			case verb == "text" && key == "file":
				k = "set"
			case key == "base-file" && (verb == "text" || verb == "table" && op["action"] == "set-cell"):
				k = "base"
			default:
				return nil, errInputInvalid
			}
			if _, ok := op[k]; ok {
				return nil, colabstore.ErrInvalid
			}
			v, err := readSource(c.stdin, value)
			if err != nil {
				return nil, err
			}
			op[k] = v
		default:
			return nil, colabstore.ErrInvalid
		}
	}
	switch verb {
	case "table":
		if err := tableOperation(op); err != nil {
			return nil, err
		}
	case "insert":
		kind, _ := op["type"].(string)
		if !colabschema.InsertableBlock(kind) {
			return nil, says(errInputInvalid, "No block was inserted: --type is one of %s. tmt colab block types shows what each one takes.", strings.Join(blockTypeNames(), ", "))
		}
	case "retype":
		switch op["type"] {
		case "heading":
		case "paragraph", "list", "todo", "callout", "code":
			if op["level"] != nil {
				return nil, fmt.Errorf("%w: --level goes with --type heading.", errInputInvalid)
			}
		default:
			return nil, errInputInvalid
		}
	}
	if verb == "text" && (op["mark"] != nil || op["clear"] != nil) {
		if err := markFormat(op); err != nil {
			return nil, err
		}
	}
	if verb == "text" && op["find"] != nil {
		if op["replace"] == nil {
			return nil, colabstore.ErrInvalid
		}
		op["replace"] = object{"find": op["find"], "with": op["replace"]}
		delete(op, "find")
	}
	return []any{op}, nil
}

// The verified projection is a tree. Resolve equal sibling positions by ID
// so a batch and its replay always list the same order.
func blockTree(blocks object, all bool) []object {
	children := map[string][]object{}
	for id, value := range blocks {
		b := value.(object)
		if b["deleted"] != nil && !all {
			continue
		}
		row := maps.Clone(b)
		row["id"] = id
		if b["deleted"] == nil && colabschema.BlockHidden(blocks, id) {
			row["hidden"] = true
		}
		parent := row["parent"].(string)
		children[parent] = append(children[parent], row)
	}
	rows := []object{}
	var visit func(string, int)
	visit = func(parent string, depth int) {
		siblings := children[parent]
		slices.SortFunc(siblings, func(a, b object) int {
			return cmp.Or(cmp.Compare(a["pos"].(string), b["pos"].(string)), cmp.Compare(a["id"].(string), b["id"].(string)))
		})
		for _, row := range siblings {
			row["depth"] = depth
			rows = append(rows, row)
			visit(row["id"].(string), depth+1)
		}
	}
	visit("root", 0)
	return rows
}

func (c *command) block(ctx context.Context, args []string) error {
	if len(args) < 2 {
		return errBlockUsage
	}
	// A page operand resolves as every page command's does: a full ID or a unique prefix (#8039).
	verb := args[0]
	id, err := c.expandPageID(ctx, args[1])
	if err != nil {
		return err
	}
	if verb == "list" {
		verb = "ls"
	}
	if verb == "get" && len(args) >= 3 || verb == "link" && len(args) == 3 || verb == "ls" {
		opts := map[string]string{}
		if verb == "get" {
			for tail := args[3:]; len(tail) > 0; {
				key, value, joined := strings.Cut(tail[0], "=")
				tail = tail[1:]
				if _, dup := opts[key]; dup || key != "--cell" && key != "--write-text" {
					return errInputInvalid
				}
				if !joined {
					if len(tail) == 0 || strings.HasPrefix(tail[0], "--") {
						return errInputInvalid
					}
					value, tail = tail[0], tail[1:]
				}
				opts[key] = value
			}
		}
		all, topics := slices.Contains(args[2:], "--all"), slices.Contains(args[2:], "--topics")
		if verb == "ls" {
			for _, arg := range args[2:] {
				if arg != "--all" && arg != "--topics" {
					return colabstore.ErrInvalid
				}
			}
		}
		return serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
			v, err := o.Read(ctx, id)
			if err != nil {
				return err
			}
			blocks, ok := v.Content["blocks"].(object)
			if !ok {
				return errNotStructured
			}
			if verb == "ls" {
				meta, _ := v.Content["meta"].(object)
				rows := blockTree(blocks, all)
				if topics {
					codes := colabschema.TopicCodes(blocks)
					rows = slices.DeleteFunc(rows, func(row object) bool {
						code, ok := codes[row["id"].(string)]
						if ok {
							row["topicCode"] = code
						}
						return !ok
					})
				}
				return c.print(object{"pageId": id, "title": meta["title"], "revision": v.Revision, "blocks": rows})
			}
			key, err := resolveBlock(id, blocks, args[2])
			if err != nil {
				return err
			}
			if verb == "link" {
				if err := linkableBlock(blocks, key); err != nil {
					return err
				}
				ref := "colab://block/" + id + "/" + key
				if c.json {
					return c.print(object{"pageId": id, "blockId": key, "reference": ref})
				}
				_, err = fmt.Fprintln(c.out, ref)
				return err
			}
			b, ok := blocks[key].(object)
			if !ok {
				return noBlock(args[2])
			}
			shown := maps.Clone(b)
			text, _ := shown["text"].(object)
			if col, ok := opts["--cell"]; ok {
				cells, _ := shown["cells"].(object)
				text, _ = cells[col].(object)
			}
			base, _ := text["s"].(string)
			if path, ok := opts["--write-text"]; ok {
				if err := os.WriteFile(path, []byte(base), 0600); err != nil {
					return err
				}
			}
			shown["id"], shown["base"], shown["depth"] = key, base, 0
			if b["deleted"] == nil && colabschema.BlockHidden(blocks, key) {
				shown["hidden"] = true
			}
			return c.print(object{"pageId": id, "revision": v.Revision, "block": shown})
		})
	}
	switch verb {
	case "lock":
		return c.blockLock(ctx, id, args[2:])
	case "unlock":
		var rest []string
		if c.caller, rest, err = c.blockCaller(args[2:]); err != nil {
			return err
		}
		return c.pageLock(ctx, "unlock", id, rest)
	}
	if c.caller, args, err = c.blockCaller(args); err != nil {
		return err
	}
	// A detach is a batch of no ops that removes one descriptor.
	if verb == "detach" {
		if len(args) != 3 || !colabmodel.ValidGeneratedID(args[2]) {
			return errInputInvalid
		}
		return c.structured(ctx, id, "", "blocks", "block.batch", object{"ops": []any{}, "attachments": object{"remove": []any{args[2]}}}, object{"blockIds": []string{}})
	}
	ops, err := c.blockOps(verb, args[2:])
	if err != nil {
		return err
	}

	for _, raw := range ops {
		op, ok := raw.(object)
		if !ok {
			return colabstore.ErrInvalid
		}
		if op["op"] == "insert" {
			if _, exists := op["id"]; !exists {
				op["id"] = newID()
			}
			key, _ := op["id"].(string)
			if !colabmodel.ValidGeneratedID(key) {
				return colabstore.ErrInvalid
			}
		}
	}
	return c.structured(ctx, id, "", "blocks", "block.batch", object{"ops": ops}, object{"blockIds": []string{}})
}

var errNotStructured = errors.New("COLAB_NOT_STRUCTURED")

// noBlock refuses a word that names no block of the page.
func noBlock(name string) error {
	return says(errors.New("COLAB_BLOCK_NOT_FOUND"), "The page has no block %q, so nothing was changed. tmt colab block ls PAGE --json lists the blocks with their IDs.", name)
}

func blockTypeNames() []string {
	var names []string
	for _, spec := range colabschema.BlockCatalog() {
		names = append(names, spec.Name)
	}
	return names
}

func isReference(value string) bool {
	return strings.HasPrefix(value, "T-") || strings.HasPrefix(value, "colab://block/")
}
func resolveBlock(pageID string, blocks object, value string) (string, error) {
	if ref, ok := strings.CutPrefix(value, "colab://block/"); ok {
		page, key, ok := strings.Cut(ref, "/")
		if !ok || !colabmodel.ValidGeneratedID(key) {
			return "", colabstore.ErrInvalid
		}
		if page != pageID {
			return "", errors.New("COLAB_BLOCK_NOT_FOUND")
		}
		return key, nil
	}
	if strings.HasPrefix(value, "T-") {
		for id, code := range colabschema.TopicCodes(blocks) {
			if code == value {
				return id, nil
			}
		}
		return "", errors.New("COLAB_BLOCK_NOT_FOUND")
	}
	return value, nil
}

// Resolve against the same page snapshot used to prepare the signed batch.
func resolveBlockOps(pageID string, blocks object, ops []any) error {
	for _, raw := range ops {
		op := raw.(object)
		for _, field := range []string{"id", "parent", "after", "row"} {
			if field == "id" && op["op"] == "insert" || field == "row" && op["action"] == "add-row" {
				continue
			}
			value, _ := op[field].(string)
			if isReference(value) {
				key, err := resolveBlock(pageID, blocks, value)
				if err != nil {
					return err
				}
				op[field] = key
			}
		}
	}
	return nil
}

// errInputInvalid is the native CLI's refusal of an argument it can check.
var errInputInvalid = errors.New("COLAB_INPUT_INVALID")

var errBlockUsage = fmt.Errorf("%w: Name a block command and a page: tmt colab block <COMMAND> PAGE; tmt colab block --help lists them.", errInputInvalid)

// markFormat turns --mark, --from, --to and --value or --clear into one
// format step: a flag mark is set or cleared, a valued mark takes a checked
// value or is cleared.
func markFormat(op object) error {
	mark, _ := op["mark"].(string)
	from, errFrom := strconv.ParseUint(fmt.Sprint(op["from"]), 10, 32)
	to, errTo := strconv.ParseUint(fmt.Sprint(op["to"]), 10, 32)
	_, clear := op["clear"]
	value, hasValue := op["value"].(string)
	if !colabschema.ValidMark(mark) || errFrom != nil || errTo != nil || hasValue && clear || op["find"] != nil || op["set"] != nil {
		return errInputInvalid
	}
	format := object{"from": json.Number(strconv.FormatUint(from, 10)), "to": json.Number(strconv.FormatUint(to, 10)), "mark": mark}
	switch {
	case colabschema.IsFlagMark(mark):
		if hasValue {
			return errInputInvalid
		}
		format["value"] = !clear
	case clear:
		format["value"] = nil
	case !hasValue || !colabschema.ValidMarkValue(mark, value):
		return fmt.Errorf("%w: this mark needs a valid --value (or --clear)", errInputInvalid)
	default:
		format["value"] = value
	}
	for _, key := range []string{"mark", "value", "from", "to", "clear"} {
		delete(op, key)
	}
	op["format"] = format
	return nil
}

// tableOperation turns the flat CLI flags into the schema's table operation.
func tableOperation(op object) error {
	var required []string
	switch op["action"] {
	case "add-row":
		if _, given := op["row"]; !given {
			op["row"] = newID()
		}
	case "remove-row":
		required = []string{"row"}
	case "set-cell":
		required = []string{"row", "column", "text"}
	case "add-column", "rename-column":
		required = []string{"column", "name"}
	case "move-column", "remove-column":
		required = []string{"column"}
	default:
		return errInputInvalid
	}
	for _, key := range required {
		if _, given := op[key]; !given {
			return fmt.Errorf("%w: %s needs --%s.", errInputInvalid, op["action"], key)
		}
	}
	if op["action"] == "add-column" {
		column := object{"id": op["column"]}
		for _, key := range []string{"name", "width", "hideNarrow"} {
			if v, ok := op[key]; ok {
				column[key] = v
				delete(op, key)
			}
		}
		op["column"] = column
	}
	return nil
}
