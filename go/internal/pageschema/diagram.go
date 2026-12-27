package colabschema

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// The native writer's drawability pre-check, in parity with Rust
// blocks/diagram.rs and the browser's admitDiagram. Mermaid owns parsing.
const diagramSourceBytes = 16 * 1024

// DiagramFinding names one diagram an edit left undrawable.
type DiagramFinding struct {
	Operation int    `json:"operation"`
	ID        string `json:"id"`
	Line      int    `json:"line"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Limit     *int   `json:"limit"`
}

// DiagramRefused reports the diagrams a block edit would leave undrawable.
// Nothing was written.
type DiagramRefused struct{ Findings []DiagramFinding }

func (r *DiagramRefused) Error() string {
	lines := make([]string, len(r.Findings))
	for i, f := range r.Findings {
		lines[i] = fmt.Sprintf("Operation %d, diagram line %d: %s", f.Operation, f.Line, f.Message)
	}
	return strings.Join(lines, "\n")
}

type diagramKind int

const (
	flowchartKind diagramKind = iota
	sequenceKind
	stateKind
	ganttKind
	classKind
)

func jsSpace(r rune) bool {
	switch {
	case r >= '\t' && r <= '\r', r == ' ', r == ' ', r == ' ', r >= ' ' && r <= ' ',
		r == ' ', r == ' ', r == ' ', r == ' ', r == '　', r == 0xfeff:
		return true
	}
	return false
}

func firstWord(line string) (string, string, bool) {
	i := strings.IndexFunc(line, jsSpace)
	if i < 0 {
		return line, "", false
	}
	_, size := utf8.DecodeRuneInString(line[i:])
	return line[:i], line[i+size:], true
}

func diagramKindOf(line string) (diagramKind, bool) {
	word, _, _ := firstWord(line)
	switch word {
	case "flowchart", "graph":
		return flowchartKind, true
	case "sequenceDiagram":
		return sequenceKind, true
	case "stateDiagram", "stateDiagram-v2":
		return stateKind, true
	case "gantt":
		return ganttKind, true
	case "classDiagram", "classDiagram-v2":
		return classKind, true
	}
	return 0, false
}

func (k diagramKind) lineLimit() (int, bool) {
	switch k {
	case sequenceKind, ganttKind:
		return 400, true
	case stateKind, classKind:
		return 300, true
	}
	return 0, false
}

func (k diagramKind) stripsStyle(line string) bool {
	word, _, ok := firstWord(line)
	if !ok {
		return false
	}
	var choices []string
	switch k {
	case flowchartKind:
		return false
	case sequenceKind:
		choices = []string{"link", "links", "properties", "details"}
	case stateKind:
		choices = []string{"classDef", "class", "style", "click"}
	case ganttKind:
		choices = []string{"click", "tickInterval", "todayMarker", "excludes"}
	case classKind:
		choices = []string{"style", "classDef", "cssClass", "click", "link", "callback"}
	}
	return slices.ContainsFunc(choices, func(keyword string) bool {
		if k == classKind {
			return word == keyword
		}
		return strings.EqualFold(word, keyword) && isASCII(word)
	})
}

func draws(line string) bool { return line != "" && !strings.HasPrefix(line, "%%") }

func withoutClasses(line string) string {
	var kept strings.Builder
	rest := line
	for {
		i := strings.Index(rest, ":::")
		if i < 0 {
			break
		}
		before, after := rest[:i], rest[i+3:]
		kept.WriteString(before)
		name := 0
		for name < len(after) {
			b := after[name]
			if b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_' || b == '-' {
				name++
				continue
			}
			break
		}
		if name == 0 {
			kept.WriteByte(':')
			rest = rest[i+1:]
		} else {
			rest = after[name:]
		}
	}
	kept.WriteString(rest)
	return kept.String()
}

func lineAt(source string, index int) int { return strings.Count(source[:index], "\n") + 1 }

func checkDiagram(source string) (string, int, *int) {
	if len(source) > diagramSourceBytes {
		limit := diagramSourceBytes
		return "diagram-size", lineAt(source, diagramSourceBytes), &limit
	}
	if i := strings.Index(source, "%%{"); i >= 0 {
		return "diagram-directive", lineAt(source, i), nil
	}
	lines := strings.Split(source, "\n")
	for i := range lines {
		lines[i] = strings.TrimLeftFunc(lines[i], jsSpace)
	}
	first := slices.IndexFunc(lines, draws)
	if first < 0 {
		return "diagram-empty", 1, nil
	}
	kind, ok := diagramKindOf(lines[first])
	if !ok {
		return "diagram-kind", first + 1, nil
	}
	limit, bounded := kind.lineLimit()
	if !bounded {
		return "", 0, nil
	}
	count := 0
	for i, line := range lines {
		if !draws(line) || kind.stripsStyle(line) {
			continue
		}
		if kind != sequenceKind && strings.Contains(line, ":::") && !draws(strings.TrimFunc(withoutClasses(line), jsSpace)) {
			continue
		}
		if count == limit {
			return "diagram-lines", i + 1, &limit
		}
		count++
	}
	return "", 0, nil
}

func diagramMessage(code string, limit *int) string {
	switch code {
	case "diagram-empty":
		return "Not drawable by Colab: supply a diagram kind and source."
	case "diagram-kind":
		return "Not drawable by Colab: use flowchart, sequence, state, Gantt, or class."
	case "diagram-size":
		return fmt.Sprintf("Not drawable by Colab: keep the source within %d UTF-8 bytes.", diagramSourceBytes)
	case "diagram-directive":
		return "Not drawable by Colab: remove the Mermaid directive."
	}
	if limit != nil {
		return fmt.Sprintf("Not drawable by Colab: keep at most %d drawing lines.", *limit)
	}
	return "Not drawable by Colab: the source exceeds its diagram kind's drawing line limit."
}

// checkDiagramChanges judges the final blocks, so a batch may repair its
// own intermediate text edits: each diagram an insert, text or retype
// left with new source must be drawable.
func checkDiagramChanges(before, after fieldsMap, ops []any) error {
	seen := map[string]bool{}
	var findings []DiagramFinding
	for index := len(ops) - 1; index >= 0; index-- {
		op := obj(ops[index])
		kind := stringOf(op["op"])
		id := stringOf(op["id"])
		if kind != "insert" && kind != "text" && kind != "retype" || id == "" || seen[id] {
			continue
		}
		seen[id] = true
		next, old := obj(after[id]), obj(before[id])
		source := stringOf(obj(next["text"])["s"])
		if next["type"] != "diagram" || next["deleted"] != nil || old["type"] == "diagram" && stringOf(obj(old["text"])["s"]) == source {
			continue
		}
		if code, line, limit := checkDiagram(source); code != "" {
			findings = append(findings, DiagramFinding{Operation: index + 1, ID: id, Line: line, Code: code, Message: diagramMessage(code, limit), Limit: limit})
		}
	}
	if len(findings) == 0 {
		return nil
	}
	slices.Reverse(findings)
	return &DiagramRefused{findings}
}
