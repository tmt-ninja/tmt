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
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

var errPatch = fmt.Errorf("%w: Use one page patch form: --find and --replace, --lines with --range-sha256 and --file, or --diff PATH.", errInputInvalid)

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

// readSource reads the source of an HTML page, or a small input.
func readSource(stdin io.Reader, file string) (string, error) {
	const most = 2 << 20
	return readInput(stdin, file, most, func(read int) error {
		return fmt.Errorf("%w: source contains at least %d bytes (2 MiB). A page allows at most %d bytes (2 MiB). Nothing was written.", colabstore.ErrCapacity, read, most)
	})
}

// readBlockInput reads what goes to a page of blocks, which holds more than an HTML page.
func readBlockInput(stdin io.Reader, file string) (string, error) {
	return readInput(stdin, file, colabschema.BlockBatchBytes, func(int) error { return colabschema.ErrBatchBytes })
}

func readInput(stdin io.Reader, file string, most int, over func(read int) error) (string, error) {
	if file == "" {
		return "", errPatch
	}
	source := stdin
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return "", says(err, "The file %s could not be read: %v. Nothing was changed.", file, errors.Unwrap(err))
		}
		defer f.Close()
		source = f
	}
	data, err := io.ReadAll(io.LimitReader(source, int64(most)+1))
	if err != nil {
		return "", err
	}
	if len(data) > most {
		return "", over(len(data))
	}
	if !utf8.Valid(data) {
		return "", says(colabstore.ErrInvalid, "The input is not UTF-8 text. Save it as UTF-8, then run the command again. Nothing was changed.")
	}
	return string(data), nil
}

type diffHunk struct {
	line             uint64
	old, replacement string
}

func diffRange(raw string) (start, count uint64, ok bool) {
	first, n, given := strings.Cut(raw, ",")
	start, err := strconv.ParseUint(first, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	if !given {
		return start, 1, true
	}
	count, err = strconv.ParseUint(n, 10, 64)
	return start, count, err == nil
}

func diffHeader(line string) (start, removed, added uint64, ok bool) {
	rest, ok := strings.CutPrefix(line, "@@ -")
	if !ok {
		return
	}
	old, rest, ok := strings.Cut(rest, " +")
	if !ok {
		return
	}
	next, _, ok := strings.Cut(rest, " @@")
	if !ok {
		return
	}
	start, removed, ok = diffRange(old)
	if !ok {
		return
	}
	_, added, ok = diffRange(next)
	return
}

func stripDiffLF(buf *bytes.Buffer) {
	if b := buf.Bytes(); len(b) > 0 && b[len(b)-1] == '\n' {
		buf.Truncate(len(b) - 1)
	}
}

// The header counts delimit each hunk. Inside one, even --- and +++
// are payload. Only LF separates lines, so a CR remains part of the text.
func parseDiff(raw string) ([]diffHunk, error) {
	var hunks []diffHunk
	for raw != "" {
		line, tail, _ := strings.Cut(raw, "\n")
		raw = tail
		start, minus, plus, ok := diffHeader(line)
		if !ok {
			if len(hunks) > 0 && line != "" && !strings.HasPrefix(line, "diff ") && !strings.HasPrefix(line, "index ") && !strings.HasPrefix(line, "--- ") && !strings.HasPrefix(line, "+++ ") {
				return nil, fmt.Errorf("%w: Unexpected text after hunk %d: %q. Nothing was written.", errInputInvalid, len(hunks), line)
			}
			continue
		}
		number := len(hunks) + 1
		invalid := func(why string) error {
			return fmt.Errorf("%w: Hunk %d %s. Nothing was written.", errInputInvalid, number, why)
		}
		var old, next bytes.Buffer
		var last byte
		for minus != 0 || plus != 0 || strings.HasPrefix(raw, "\\") {
			if raw == "" {
				return nil, invalid("ends before its header says")
			}
			line, raw, _ = strings.Cut(raw, "\n")
			if line == "" {
				line = " "
			}
			kind := line[0]
			switch kind {
			case '\\':
				if last == 0 {
					return nil, invalid("has a stray marker")
				}
				if last != '+' {
					stripDiffLF(&old)
				}
				if last != '-' {
					stripDiffLF(&next)
				}
				continue
			case ' ', '-', '+':
			default:
				return nil, invalid("has a line that is not context, removed or added")
			}
			if kind != '+' && minus == 0 || kind != '-' && plus == 0 {
				return nil, invalid("has more lines than its header says")
			}
			if kind != '+' {
				old.WriteString(line[1:])
				old.WriteByte('\n')
				minus--
			}
			if kind != '-' {
				next.WriteString(line[1:])
				next.WriteByte('\n')
				plus--
			}
			last = kind
		}
		if old.Len() == 0 {
			return nil, invalid("has no context or removed line to anchor it; add context lines")
		}
		hunks = append(hunks, diffHunk{start, old.String(), next.String()})
	}
	if len(hunks) == 0 {
		return nil, fmt.Errorf("%w: The diff has no hunks. Nothing was written.", errInputInvalid)
	}
	return hunks, nil
}

var errPatchConflict = errors.New("COLAB_PATCH_CONFLICT")

func patchConflict(why string) error {
	return fmt.Errorf("%w: %s Read the page again and patch against what it holds now. Nothing was written.", errPatchConflict, why)
}

// Prefer the exact stated line. Otherwise the entire old side must match
// at one line boundary, even when occurrences overlap.
func applyDiff(source string, hunks []diffHunk) (string, error) {
	starts := make(map[uint64]int, len(hunks))
	for _, h := range hunks {
		starts[h.line] = -1
	}
	var line uint64 = 1
	offset := 0
	for part := range strings.SplitAfterSeq(source, "\n") {
		if _, want := starts[line]; want {
			starts[line] = offset
		}
		line++
		offset += len(part)
	}
	framed := "\n" + source
	edits := make([]sourceChange, 0, len(hunks))
	for i, h := range hunks {
		at := starts[h.line]
		if at < 0 || !strings.HasPrefix(source[at:], h.old) {
			anchor := "\n" + h.old
			at = strings.Index(framed, anchor)
			if at < 0 {
				return "", patchConflict(fmt.Sprintf("Hunk %d (old line %d) does not match the page: its context and removed lines are not there as written.", i+1, h.line))
			}
			matches := 1
			for rest := framed[at+1:]; ; {
				pos := strings.Index(rest, anchor)
				if pos < 0 {
					break
				}
				matches++
				rest = rest[pos+1:]
			}
			if matches > 1 {
				return "", patchConflict(fmt.Sprintf("Hunk %d (old line %d) matches the page %d times; add context lines until it matches once.", i+1, h.line, matches))
			}
		}
		edits = append(edits, sourceChange{at, at + len(h.old), h.replacement, i + 1})
	}
	return applyChanges(source, edits)
}

type sourceChange struct {
	start, end int
	text       string
	hunk       int
}

func replaceAnchors(source string, finds, replacements []string) (string, error) {
	if len(finds) == 0 || len(finds) != len(replacements) {
		return "", errPatch
	}
	var edits []sourceChange
	for i, find := range finds {
		if find == "" {
			return "", errPatch
		}
		start := strings.Index(source, find)
		if start < 0 || start != strings.LastIndex(source, find) {
			why := "The text to replace is not on the page"
			if start >= 0 {
				why = "The text to replace is on the page more than once; add the text around it"
			}
			return "", patchConflict(fmt.Sprintf("%s: %.80q.", why, find))
		}
		edits = append(edits, sourceChange{start, start + len(find), replacements[i], 0})
	}
	return applyChanges(source, edits)
}

func applyChanges(source string, edits []sourceChange) (string, error) {
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var result strings.Builder
	offset := 0
	for i, edit := range edits {
		if edit.start < offset {
			if edit.hunk != 0 {
				return "", patchConflict(fmt.Sprintf("Hunks %d and %d overlap on the page.", edits[i-1].hunk, edit.hunk))
			}
			return "", patchConflict("Two of the texts to replace overlap on the page.")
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
	id, err := c.expandPageID(ctx, id)
	if err != nil {
		return err
	}
	flags := map[string]string{}
	var finds, replacements []string
	strict := false
	stdin := false
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--strict" && !strict {
			strict = true
			continue
		}
		key, value, joined := strings.Cut(arg, "=")
		if !joined {
			if len(args) == 0 {
				return errPatch
			}
			value, args = args[0], args[1:]
		}
		if value == "-" && (key == "--diff" || strings.HasSuffix(key, "-file") || key == "--file") {
			if stdin {
				return fmt.Errorf("%w: Only one patch input may read stdin; put the other inputs in files.", errInputInvalid)
			}
			stdin = true
		}
		switch key {
		case "--find", "--find-file":
			if len(finds) > 0 && flags["find"] != key {
				return errPatch
			}
			flags["find"] = key
			finds = append(finds, value)
		case "--replace", "--replace-file":
			if len(replacements) > 0 && flags["replace"] != key {
				return errPatch
			}
			flags["replace"] = key
			replacements = append(replacements, value)
		case "--diff", "--file", "--range-sha256", "--lines", "--expected-revision":
			if _, dup := flags[key]; dup {
				return errPatch
			}
			flags[key] = value
		default:
			return errPatch
		}
	}
	revision, guarded := flags["--expected-revision"]
	if guarded && (!strings.HasPrefix(revision, "v1:") || !colabmodel.ValidObjectID(strings.TrimPrefix(revision, "v1:"))) {
		return errPatch
	}
	delete(flags, "--expected-revision")
	// Check that exactly one form was requested before consuming any source.
	anchors := len(finds)+len(replacements) > 0
	var replacement string
	var hunks []diffHunk
	if path, diff := flags["--diff"]; diff {
		if len(flags) != 1 || path == "" {
			return errPatch
		}
		raw, err := readSource(c.stdin, path)
		if err != nil {
			return err
		}
		hunks, err = parseDiff(raw)
		if err != nil {
			return err
		}
	} else if anchors {
		if len(flags) != 2 || len(finds) != len(replacements) {
			return errPatch
		}
		for _, pair := range []struct {
			flag   string
			values []string
		}{{flags["find"], finds}, {flags["replace"], replacements}} {
			if strings.HasSuffix(pair.flag, "-file") {
				for i, path := range pair.values {
					value, err := readSource(c.stdin, path)
					if err != nil {
						return err
					}
					pair.values[i] = value
				}
			}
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
	caller, publisher, _ := serve.EditCaller(c.core, c.stop.Load)
	agent := os.Getenv("TMT_AGENT") != ""
	var automatic, release []string
	var findings []pagecheck.Finding
	var removed, base int
	var large bool
	var reopened []string
	change := func(v *page.View) (colabdecoder.ContentEdit, error) {
		var edit colabdecoder.ContentEdit
		meta, _ := v.Content["meta"].(object)
		source, ok := v.Content["html"].(string)
		if !ok || meta["pageType"] == "blocks" {
			return edit, sourceOnly(meta, "page patch")
		}
		if guarded && revision != v.Revision {
			return edit, colabstore.ErrConflict
		}
		if anchors || len(hunks) > 0 {
			var e error
			if anchors {
				edit.Source, e = replaceAnchors(source, finds, replacements)
			} else {
				edit.Source, e = applyDiff(source, hunks)
			}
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
				return edit, patchConflict("These lines are not what --range-sha256 names.")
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
	operation, out, err := publishPatch(ctx, guarded, func(operation string) (*colabstore.Outcome, error) {
		if agent && caller != "" {
			acquired, e := c.acquirePatch(ctx, id, caller, *publisher, revision, finds)
			if e != nil {
				return nil, e
			}
			if acquired.Changed {
				automatic = append(automatic, acquired.Locks[0]["lockId"].(string))
				if guarded {
					revision = acquired.Revision
				}
			}
		}
		return serve.Publish(ctx, c.root, c.exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
			edit, e := change(v)
			if e != nil {
				return nil, e
			}
			release, e = c.patchLocks(ctx, v, w.ID, id, caller, v.Content["html"].(string), edit.Source, agent)
			if e != nil {
				return nil, e
			}
			// Answers whose question this edit changes need a fresh answer.
			if reopened, e = o.ReopenedQuestions(ctx, v, edit.Source); e != nil {
				return nil, e
			}
			return o.PrepareContent(ctx, v, w, operation, edit)
		})
	})
	if err != nil {
		return c.releasePatch(ctx, id, automatic, nil, err)
	}
	receipt := object{"operationId": operation, "pageId": id, "revision": out.Revision, "changed": out.Status == "committed"}
	publicationReceipt(receipt, out)
	c.releasePatch(ctx, id, release, receipt, nil)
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

// Only a verified stale-base receipt proves the previous attempt wrote
// nothing. Re-evaluate the original patch on a fresh fold and use a new
// operation ID for the new payload. A revision fence forbids rebasing.
func publishPatch(ctx context.Context, guarded bool, publish func(string) (*colabstore.Outcome, error)) (string, *colabstore.Outcome, error) {
	for retries := 0; ; retries++ {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		id := newID()
		out, err := publish(id)
		if guarded || retries == 3 || !errors.Is(err, serve.ErrStaleBase) {
			return id, out, err
		}
	}
}

// Source search returns exact line bytes that can be used in a fenced patch.
type readSelection struct {
	legacy              bool
	pattern, lines, out string
	context             int
}

func (s readSelection) active() bool { return s.pattern != "" || s.lines != "" }

func parseReadSelection(args []string) (readSelection, error) {
	var s readSelection
	seen := map[string]bool{}
	for len(args) > 0 {
		key, value, joined := strings.Cut(args[0], "=")
		args = args[1:]
		if seen[key] {
			return s, colabstore.ErrInvalid
		}
		seen[key] = true
		if key == "--legacy" && !joined {
			s.legacy = true
			continue
		}
		if !joined {
			if len(args) == 0 {
				return s, colabstore.ErrInvalid
			}
			value, args = args[0], args[1:]
		}
		if value == "" {
			return s, colabstore.ErrInvalid
		}
		switch key {
		case "--out":
			s.out = value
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
	if seen["--context"] && !seen["--grep"] || seen["--grep"] && (seen["--lines"] || seen["--out"]) {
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
			lines := strings.Count(source, "\n")
			if source != "" && !strings.HasSuffix(source, "\n") {
				lines++
			}
			return nil, 0, says(errors.New("COLAB_READ_RANGE"), "The page does not have lines %s: its last line is %d. Ask for --lines FIRST:LAST inside 1:%d.", s.lines, lines, max(1, lines))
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

// sourceOnly refuses an operation on HTML source for a page that has none. A
// page of blocks is found and changed block by block, so the refusal names
// those commands instead of a bare store error (#8081).
func sourceOnly(meta object, operation string) error {
	if meta["pageType"] != "blocks" {
		return colabstore.ErrInvalid
	}
	return fmt.Errorf("%w: %s works on HTML source, and this is a page of blocks. Find the block with `tmt colab block ls PAGE --json`, then change it with `tmt colab block text PAGE BLOCK --find OLD --replace NEW`.", errInputInvalid, operation)
}
