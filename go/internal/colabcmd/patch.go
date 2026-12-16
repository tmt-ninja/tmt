package colabcmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

var errPatch = errors.New("expected page patch PAGE --lines A:B --range-sha256 HASH --file PATH")

func rangeBytes(source, lines string) (int, int, error) {
	a, b, ok := strings.Cut(lines, ":")
	first, e1 := strconv.Atoi(a)
	last, e2 := strconv.Atoi(b)
	if !ok || e1 != nil || e2 != nil || first < 1 || last < first {
		return 0, 0, errPatch
	}
	if source == "" && first == 1 && last == 1 {
		return 0, 0, nil
	}
	start, offset := 0, 0
	for n := 1; offset < len(source); n++ {
		if n == first {
			start = offset
		}
		end := strings.IndexByte(source[offset:], '\n')
		if end < 0 {
			offset = len(source)
		} else {
			offset += end + 1
		}
		if n == last {
			return start, offset, nil
		}
	}
	return 0, 0, errPatch
}
func readSource(stdin io.Reader, file string) (string, error) {
	if file == "" {
		return "", errPatch
	}
	source := stdin
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return "", err
		}
		defer f.Close()
		source = f
	}
	data, err := io.ReadAll(io.LimitReader(source, (2<<20)+1))
	if err != nil {
		return "", err
	}
	if len(data) > 2<<20 {
		return "", fmt.Errorf("%w: source contains at least %d bytes (2 MiB). A page allows at most 2097152 bytes (2 MiB). Nothing was written.", colabstore.ErrCapacity, len(data))
	}
	if !utf8.Valid(data) {
		return "", colabstore.ErrInvalid
	}
	return string(data), nil
}
func replaceAnchors(source string, finds, replacements []string) (string, error) {
	type change struct {
		start, end int
		text       string
	}
	if len(finds) == 0 || len(finds) != len(replacements) {
		return "", errPatch
	}
	var edits []change
	for i, find := range finds {
		if find == "" {
			return "", errPatch
		}
		start := strings.Index(source, find)
		if start < 0 || start != strings.LastIndex(source, find) {
			return "", colabstore.ErrConflict
		}
		edits = append(edits, change{start, start + len(find), replacements[i]})
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var result strings.Builder
	offset := 0
	for _, edit := range edits {
		if edit.start < offset {
			return "", colabstore.ErrConflict
		}
		if result.Len()+edit.start-offset+len(edit.text) > 2<<20 {
			return "", colabstore.ErrCapacity
		}
		result.WriteString(source[offset:edit.start])
		result.WriteString(edit.text)
		offset = edit.end
	}
	result.WriteString(source[offset:])
	return result.String(), nil
}

func (c *command) patch(ctx context.Context, id string, args []string) error {
	if !colabmodel.ValidGeneratedID(id) {
		return errPatch
	}
	flags := map[string]string{}
	var finds, replacements []string
	strict := false
	for len(args) > 0 {
		if args[0] == "--strict" && !strict {
			strict = true
			args = args[1:]
			continue
		}
		if len(args) < 2 {
			return errPatch
		}
		switch args[0] {
		case "--find", "--replace", "--find-file", "--replace-file":
			value := args[1]
			if strings.HasSuffix(args[0], "-file") {
				var err error
				value, err = readSource(c.stdin, value)
				if err != nil {
					return err
				}
			}
			if strings.HasPrefix(args[0], "--find") {
				finds = append(finds, value)
			} else {
				replacements = append(replacements, value)
			}
			args = args[2:]
			continue
		case "--file", "--range-sha256", "--lines", "--expected-revision":
		default:
			return errPatch
		}
		if _, exists := flags[args[0]]; exists {
			return errPatch
		}
		flags[args[0]] = args[1]
		args = args[2:]
	}
	anchors := len(finds)+len(replacements) > 0
	var replacement string
	if anchors {
		for key := range flags {
			if key != "--expected-revision" {
				return errPatch
			}
		}
		if len(finds) != len(replacements) {
			return errPatch
		}
	} else {
		if !colabmodel.ValidObjectID(flags["--range-sha256"]) || flags["--file"] == "" || flags["--lines"] == "" {
			return errPatch
		}
		var err error
		replacement, err = readSource(c.stdin, flags["--file"])
		if err != nil {
			return err
		}
	}
	operation := newID()
	publisher := serve.PublisherLabel(c.core, c.stop.Load)
	var findings []pagecheck.Finding
	var removed, base int
	var large bool
	var reopened []string
	change := func(v *page.View) (colabdecoder.ContentEdit, error) {
		var edit colabdecoder.ContentEdit
		meta, _ := v.Content["meta"].(object)
		source, ok := v.Content["html"].(string)
		if !ok || meta["pageType"] == "blocks" {
			return edit, colabstore.ErrInvalid
		}
		if rev := flags["--expected-revision"]; rev != "" && rev != v.Revision {
			return edit, colabstore.ErrConflict
		}
		if anchors {
			var e error
			edit.Source, e = replaceAnchors(source, finds, replacements)
			if e != nil {
				return edit, e
			}
		} else {
			start, end, e := rangeBytes(source, flags["--lines"])
			if e != nil {
				return edit, e
			}
			hash := sha256.Sum256([]byte(source[start:end]))
			if hex.EncodeToString(hash[:]) != flags["--range-sha256"] {
				return edit, colabstore.ErrConflict
			}
			edit.Source = source[:start] + replacement + source[end:]
		}
		if len(edit.Source) > 2<<20 {
			return edit, colabstore.ErrCapacity
		}
		// The markup check the write prints as warnings, or refuses on
		// under --strict before anything is committed.
		report, e := pagecheck.Check(edit.Source)
		if e != nil {
			return edit, colabstore.ErrCapacity
		}
		report.ResolveReferences(documentMatches(v, report.References))
		if strict && len(report.Findings) > 0 {
			return edit, checkRefused(report, reportJSON(report, len(edit.Source)), "The page")
		}
		findings = report.Findings
		removed, large = largeRewrite(source, edit.Source)
		base = len(source)
		edit.PublisherAgent = publisher
		return edit, nil
	}
	out, err := serve.Publish(ctx, c.root, c.exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		edit, e := change(v)
		if e != nil {
			return nil, e
		}
		// Answers whose question this edit changes need a fresh answer.
		if reopened, e = o.ReopenedQuestions(ctx, v, edit.Source); e != nil {
			return nil, e
		}
		return o.PrepareContent(ctx, v, w, operation, edit)
	})
	if err != nil {
		return err
	}
	receipt := object{"operationId": operation, "pageId": id, "revision": out.Revision, "changed": out.Status == "committed"}
	publicationReceipt(receipt, out)
	warnings := findingsJSON(findings)
	if large && receipt["changed"] == true {
		warnings = append(warnings, object{"code": "large-patch", "message": fmt.Sprintf("This patch replaced %d of %d source bytes (more than half). Prefer smaller anchored patches; use several unique ranges in one commit.", removed, base)})
	}
	receipt["warnings"] = warnings
	if len(reopened) > 0 && receipt["changed"] == true {
		receipt["reopenedQuestions"] = reopened
		receipt["questionHint"] = "A fresh answer is needed for " + strings.Join(reopened, ", ") + ". The previous answer applies to an earlier version."
	}
	return c.print(receipt)
}

// Source search returns exact line bytes that can be used in a fenced patch.
type readSelection struct {
	legacy         bool
	pattern, lines string
	context        int
}

func (s readSelection) active() bool { return s.pattern != "" || s.lines != "" }

func parseReadSelection(args []string) (readSelection, error) {
	var s readSelection
	seen := map[string]bool{}
	for len(args) > 0 {
		key := args[0]
		args = args[1:]
		if seen[key] {
			return s, colabstore.ErrInvalid
		}
		seen[key] = true
		if key == "--legacy" {
			s.legacy = true
			continue
		}
		if len(args) == 0 || args[0] == "" {
			return s, colabstore.ErrInvalid
		}
		value := args[0]
		args = args[1:]
		switch key {
		case "--grep":
			if len(value) > 4096 || !utf8.ValidString(value) {
				return s, colabstore.ErrInvalid
			}
			s.pattern = value
		case "--context":
			n, err := strconv.ParseUint(value, 10, 16)
			if err != nil || n > 1000 {
				return s, colabstore.ErrInvalid
			}
			s.context = int(n)
		case "--lines":
			if strings.Trim(value, "0123456789:") != "" {
				return s, colabstore.ErrInvalid
			}
			s.lines = value
		default:
			return s, colabstore.ErrInvalid
		}
	}
	if seen["--context"] && !seen["--grep"] || seen["--grep"] && seen["--lines"] {
		return s, colabstore.ErrInvalid
	}
	return s, nil
}

type sourceBlock struct {
	First  int    `json:"lineStart"`
	Last   int    `json:"lineEnd"`
	Hash   string `json:"rangeSha256"`
	Source string `json:"source"`
}

var errReadLimit = errors.New("COLAB_READ_TOO_LARGE")

func (s readSelection) blocks(source string) ([]sourceBlock, int, error) {
	blocks := []sourceBlock{}
	matches := 0
	if s.lines != "" {
		start, end, err := rangeBytes(source, s.lines)
		if err != nil {
			return nil, 0, errors.New("COLAB_READ_RANGE")
		}
		a, b, _ := strings.Cut(s.lines, ":")
		first, _ := strconv.Atoi(a)
		last, _ := strconv.Atoi(b)
		blocks = append(blocks, sourceBlock{First: first, Last: last, Source: source[start:end]})
	} else {
		// Walk the literal matches once, then materialize the merged
		// ranges in a single pass, preserving CRLF and the final newline.
		last := strings.Count(source, "\n")
		if !strings.HasSuffix(source, "\n") {
			last++
		}
		offset, line := 0, 1
		for s.pattern != "" {
			index := strings.Index(source[offset:], s.pattern)
			if index < 0 {
				break
			}
			matches++
			if matches > 1000 {
				return nil, 0, errReadLimit
			}
			line += strings.Count(source[offset:offset+index], "\n")
			first := max(1, line-s.context)
			end := min(last, line+strings.Count(s.pattern[:len(s.pattern)-1], "\n")+s.context)
			line += strings.Count(s.pattern, "\n")
			offset += index + len(s.pattern)
			if n := len(blocks); n > 0 && first <= blocks[n-1].Last+1 {
				blocks[n-1].Last = max(blocks[n-1].Last, end)
			} else {
				blocks = append(blocks, sourceBlock{First: first, Last: end})
			}
		}
		index, start, pos, n := 0, 0, 0, 0
		for text := range strings.Lines(source) {
			if index == len(blocks) {
				break
			}
			n++
			if n == blocks[index].First {
				start = pos
			}
			pos += len(text)
			if n == blocks[index].Last {
				blocks[index].Source = source[start:pos]
				index++
			}
		}
	}
	for i, b := range blocks {
		blocks[i].Hash = fmt.Sprintf("%x", sha256.Sum256([]byte(b.Source)))
	}
	return blocks, matches, nil
}

func (c *command) selectedSource(source string, out object, s readSelection) error {
	blocks, count, err := s.blocks(source)
	if err != nil {
		return err
	}
	const limit = 8 << 20
	var buf bytes.Buffer
	if c.json {
		if s.pattern != "" {
			delete(out, "source")
			out["matches"], out["blocks"] = count, blocks
		} else {
			b := blocks[0]
			out["source"], out["lineStart"], out["lineEnd"], out["rangeSha256"] = b.Source, b.First, b.Last, b.Hash
		}
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(out); err != nil {
			return err
		}
	} else {
		for _, b := range blocks {
			fmt.Fprintf(&buf, "Lines %d:%d · rangeSha256 %s\n", b.First, b.Last, b.Hash)
			n := b.First
			if b.Source == "" {
				fmt.Fprintf(&buf, "%d\t\n", n)
			}
			for line := range strings.Lines(b.Source) {
				fmt.Fprintf(&buf, "%d\t%s", n, line)
				if !strings.HasSuffix(line, "\n") {
					buf.WriteByte('\n')
				}
				n++
				if buf.Len() > limit {
					return errReadLimit
				}
			}
		}
	}
	if buf.Len() > limit {
		return errReadLimit
	}
	_, err = buf.WriteTo(c.out)
	return err
}
