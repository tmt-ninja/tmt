package ops

import (
	"encoding/binary"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// File drops (composer/files.rs): a terminal pastes a dropped file's path,
// never its bytes. A paste that is only existing regular files becomes one
// chip per file, an editor fold over the path; sizes come from stat at
// once, image dimensions and the popup's text from a lane read.

const (
	maxDroppedFiles = 16
	maxDropPaste    = 16 * 1024
	headBytes       = 64 * 1024
	headTextBytes   = 8 * 1024
	headTextLines   = 10
	headLineChars   = 200
	fileTableLimit  = 128
)

// droppedFile is one dropped file as stat saw it.
type droppedFile struct {
	path string
	size uint64
}

// fileHead is what a read of the file's first bytes learned.
type fileHead struct {
	dims   *[2]uint32
	kind   string
	lines  []string
	text   bool
	failed bool
}

type fileInfo struct {
	size uint64
	head *fileHead
	seq  uint64
}

// fileTable is this session's file facts by absolute path.
type fileTable struct {
	files map[string]*fileInfo
	next  uint64
}

// note records a drop; true while its head is still to read.
func (t *fileTable) note(file droppedFile) bool {
	if info := t.files[file.path]; info != nil {
		info.size = file.size
		return info.head == nil
	}
	if t.files == nil {
		t.files = map[string]*fileInfo{}
	}
	if len(t.files) >= fileTableLimit {
		oldest, seq := "", uint64(math.MaxUint64)
		for path, info := range t.files {
			if info.seq < seq {
				oldest, seq = path, info.seq
			}
		}
		delete(t.files, oldest)
	}
	t.next++
	t.files[file.path] = &fileInfo{size: file.size, seq: t.next}
	return true
}

// fileSendText is what a chip sends for path: the path, shell-quoted when
// whitespace, a quote or a backslash would blur where it ends.
func fileSendText(path string) string {
	if strings.IndexFunc(path, func(r rune) bool { return unicode.IsSpace(r) || r == '\'' || r == '"' || r == '\\' }) >= 0 {
		return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	}
	return path
}

// filePathOf is the one path a chip's text stands for.
func filePathOf(source string) (string, bool) {
	tokens, ok := shellTokens(source)
	if !ok || len(tokens) != 1 {
		return "", false
	}
	return tokens[0], true
}

// shellTokens splits text with the shell's quoting; false when a quote is
// left open.
func shellTokens(text string) ([]string, bool) {
	var out []string
	var token strings.Builder
	started := false
	runes := []rune(text)
	for index := 0; index < len(runes); index++ {
		switch ch := runes[index]; {
		case unicode.IsSpace(ch):
			if started {
				out = append(out, token.String())
				token.Reset()
				started = false
			}
		case ch == '\\':
			index++
			if index >= len(runes) {
				return nil, false
			}
			token.WriteRune(runes[index])
			started = true
		case ch == '\'':
			started = true
			for {
				index++
				if index >= len(runes) {
					return nil, false
				}
				if runes[index] == '\'' {
					break
				}
				token.WriteRune(runes[index])
			}
		case ch == '"':
			started = true
			for {
				index++
				if index >= len(runes) {
					return nil, false
				}
				if runes[index] == '"' {
					break
				}
				if runes[index] == '\\' {
					index++
					if index >= len(runes) {
						return nil, false
					}
					if c := runes[index]; c == '"' || c == '\\' || c == '$' || c == '`' {
						token.WriteRune(c)
					} else {
						token.WriteRune('\\')
						token.WriteRune(c)
					}
					continue
				}
				token.WriteRune(runes[index])
			}
		default:
			token.WriteRune(ch)
			started = true
		}
	}
	if started {
		out = append(out, token.String())
	}
	return out, true
}

// fileURIPath is file:///a%20b as /a b; localhost is the only host.
func fileURIPath(token string) (string, bool) {
	rest, ok := strings.CutPrefix(token, "file://")
	if !ok {
		return "", false
	}
	rest = strings.TrimPrefix(rest, "localhost")
	if !strings.HasPrefix(rest, "/") {
		return "", false
	}
	var out []byte
	for index := 0; index < len(rest); index++ {
		if rest[index] != '%' {
			out = append(out, rest[index])
			continue
		}
		if index+3 > len(rest) {
			return "", false
		}
		value, err := strconv.ParseUint(rest[index+1:index+3], 16, 8)
		if err != nil {
			return "", false
		}
		out = append(out, byte(value))
		index += 2
	}
	if !utf8.Valid(out) {
		return "", false
	}
	return string(out), true
}

// parseDropped is the dropped files when the whole paste is existing
// regular files; anything else is an ordinary paste.
func parseDropped(text string) []droppedFile {
	if strings.TrimSpace(text) == "" || len(text) > maxDropPaste {
		return nil
	}
	tokens, ok := shellTokens(text)
	if !ok || len(tokens) == 0 || len(tokens) > maxDroppedFiles {
		return nil
	}
	var files []droppedFile
	for _, token := range tokens {
		path := token
		if strings.HasPrefix(token, "file://") {
			if path, ok = fileURIPath(token); !ok {
				return nil
			}
		}
		if !strings.HasPrefix(path, "/") || strings.IndexFunc(path, unicode.IsControl) >= 0 {
			return nil
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		files = append(files, droppedFile{path: path, size: uint64(info.Size())})
	}
	return files
}

func fileName(path string) string { return sanitize(path[strings.LastIndex(path, "/")+1:]) }

func fileSize(bytes uint64) string {
	const kb = 1024.0
	value := float64(bytes)
	switch {
	case bytes < 1024:
		return fmt.Sprintf("%d B", bytes)
	case value < kb*kb:
		return fmt.Sprintf("%d KB", uint64(math.Round(value/kb)))
	case value < kb*kb*kb:
		return fmt.Sprintf("%.1f MB", value/(kb*kb))
	}
	return fmt.Sprintf("%.1f GB", value/(kb*kb*kb))
}

// fileContent is a chip's text without its mark: `name · 1200×800 · 312 KB`,
// in ASCII `name 1200x800 312 KB`.
func fileContent(path string, info *fileInfo, ascii bool) string {
	parts := []string{fileName(path)}
	if info.head != nil && info.head.dims != nil {
		by := "×"
		if ascii {
			by = "x"
		}
		parts = append(parts, fmt.Sprintf("%d%s%d", info.head.dims[0], by, info.head.dims[1]))
	}
	parts = append(parts, fileSize(info.size))
	if ascii {
		return strings.Join(parts, " ")
	}
	return strings.Join(parts, " · ")
}

func fileLabel(path string, info *fileInfo) string { return fileContent(path, info, false) + " ×" }

// filePopup is the path, then what is known of the file.
func filePopup(path string, info *fileInfo) string {
	text := fmt.Sprintf("%s\n\nSize: %s (%d bytes)", path, fileSize(info.size), info.size)
	switch head := info.head; {
	case head == nil:
		text += "\nReading…"
	case head.failed:
		text += "\nCannot read this file."
	default:
		if head.kind != "" {
			text += "\nType: " + head.kind
		}
		if head.dims != nil {
			text += fmt.Sprintf("\nDimensions: %d×%d", head.dims[0], head.dims[1])
		}
		if head.text {
			text += "\n\n" + strings.Join(head.lines, "\n")
		}
	}
	return text
}

func readFileHead(path string) fileHead {
	file, err := os.Open(path)
	if err != nil {
		return fileHead{failed: true}
	}
	defer file.Close()
	bytes, err := io.ReadAll(io.LimitReader(file, headBytes))
	if err != nil {
		return fileHead{failed: true}
	}
	return headOf(bytes)
}

func headOf(bytes []byte) fileHead {
	if kind, dims, ok := imageHead(bytes); ok {
		return fileHead{kind: kind, dims: dims}
	}
	sample := bytes[:min(len(bytes), headTextBytes)]
	// A multi-byte character cut by the sample is still text; any other
	// invalid byte is not.
	valid := 0
	for valid < len(sample) {
		r, size := utf8.DecodeRune(sample[valid:])
		if r == utf8.RuneError && size <= 1 {
			if utf8.FullRune(sample[valid:]) {
				return fileHead{}
			}
			break
		}
		valid += size
	}
	sample = sample[:valid]
	text := string(sample)
	if strings.ContainsRune(text, 0) {
		return fileHead{}
	}
	var lines []string
	for _, line := range strings.SplitAfter(text, "\n") {
		if len(lines) == headTextLines || line == "" {
			break
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if runes := []rune(line); len(runes) > headLineChars {
			line = string(runes[:headLineChars])
		}
		lines = append(lines, sanitize(line))
	}
	return fileHead{kind: "text", lines: lines, text: true}
}

// imageHead is an image's type and its header's size, never decoding a pixel.
func imageHead(b []byte) (string, *[2]uint32, bool) {
	be32 := func(at int) (uint32, bool) {
		if at+4 > len(b) {
			return 0, false
		}
		return binary.BigEndian.Uint32(b[at:]), true
	}
	le16 := func(at int) (uint32, bool) {
		if at+2 > len(b) {
			return 0, false
		}
		return uint32(binary.LittleEndian.Uint16(b[at:])), true
	}
	dims := func(w uint32, okW bool, h uint32, okH bool) *[2]uint32 {
		if !okW || !okH || w == 0 || h == 0 {
			return nil
		}
		return &[2]uint32{w, h}
	}
	switch {
	case strings.HasPrefix(string(b), "\x89PNG\r\n\x1a\n"):
		w, okW := be32(16)
		h, okH := be32(20)
		return "image/png", dims(w, okW, h, okH), true
	case strings.HasPrefix(string(b), "GIF87a"), strings.HasPrefix(string(b), "GIF89a"):
		w, okW := le16(6)
		h, okH := le16(8)
		return "image/gif", dims(w, okW, h, okH), true
	case len(b) >= 2 && b[0] == 0xFF && b[1] == 0xD8:
		w, h, ok := jpegDims(b)
		return "image/jpeg", dims(w, ok, h, ok), true
	case len(b) >= 16 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		w, h, ok := webpDims(b)
		return "image/webp", dims(w, ok, h, ok), true
	}
	return "", nil, false
}

func jpegDims(b []byte) (uint32, uint32, bool) {
	at := 2
	for at+4 <= len(b) {
		if b[at] != 0xFF {
			return 0, 0, false
		}
		marker := b[at+1]
		switch {
		case marker == 0xFF:
			at++
		case marker == 0x01 || marker >= 0xD0 && marker <= 0xD8:
			at += 2
		case marker >= 0xC0 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC:
			if at+9 > len(b) {
				return 0, 0, false
			}
			h := uint32(binary.BigEndian.Uint16(b[at+5:]))
			w := uint32(binary.BigEndian.Uint16(b[at+7:]))
			return w, h, true
		default:
			at += 2 + int(binary.BigEndian.Uint16(b[at+2:]))
		}
	}
	return 0, 0, false
}

func webpDims(b []byte) (uint32, uint32, bool) {
	le24 := func(at int) (uint32, bool) {
		if at+3 > len(b) {
			return 0, false
		}
		return uint32(b[at]) | uint32(b[at+1])<<8 | uint32(b[at+2])<<16, true
	}
	switch string(b[12:16]) {
	case "VP8X":
		w, okW := le24(24)
		h, okH := le24(27)
		return w + 1, h + 1, okW && okH
	case "VP8L":
		if len(b) < 25 || b[20] != 0x2F {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(b[21:])
		return bits&0x3FFF + 1, (bits>>14)&0x3FFF + 1, true
	case "VP8 ":
		if len(b) < 30 || b[23] != 0x9D || b[24] != 0x01 || b[25] != 0x2A {
			return 0, 0, false
		}
		return uint32(binary.LittleEndian.Uint16(b[26:]) & 0x3FFF), uint32(binary.LittleEndian.Uint16(b[28:]) & 0x3FFF), true
	}
	return 0, 0, false
}

// dropFiles makes a paste of only existing files into chips; false for any
// other paste.
func (a *boardApp) dropFiles(text string) bool {
	files := parseDropped(text)
	return files != nil && a.insertDropped(files)
}

// insertDropped opens the selected member's composer when needed and
// inserts one chip per file; false when the open input is not a message
// composer, so the paste stays text.
func (a *boardApp) insertDropped(files []droppedFile) bool {
	switch {
	case a.input != nil && a.input.draftKey == nil:
		return false
	case a.input == nil:
		a.focusComposer()
		if a.input == nil || a.input.draftKey == nil {
			if a.notice == nil {
				a.say("Select an agent to send files")
			}
			return true
		}
	}
	input := a.input
	extra := 0
	for _, file := range files {
		extra += len(fileSendText(file.path)) + 2
	}
	if input.text.Len()+extra > messageLimit {
		a.say("Files exceed " + strconv.Itoa(messageLimit) + " bytes; draft unchanged.")
		return true
	}
	var probes []string
	for _, file := range files {
		before, _ := utf8.DecodeLastRuneInString(input.text.String()[:input.text.Selection().Start])
		if before != utf8.RuneError && !unicode.IsSpace(before) {
			input.text.Insert(" ", messageLimit)
		}
		if a.composer.files.note(file) {
			probes = append(probes, file.path)
		}
		input.text.InsertFolded(fileSendText(file.path), fileLabel(file.path, a.composer.files.files[file.path]), messageLimit)
		input.text.Insert(" ", messageLimit)
	}
	for _, path := range probes {
		a.probeFile(path)
	}
	a.rememberDraft()
	a.updateMentions()
	a.composer.pasteHits = nil
	return true
}

// probeFile reads a dropped file's head on the action lane.
func (a *boardApp) probeFile(path string) {
	a.submit("", func(*Core) func(a *boardApp) {
		head := readFileHead(path)
		return func(a *boardApp) { a.applyFileInfo(path, head) }
	})
}

// applyFileInfo: a finished read relabels the path's chips in the open
// draft and the kept ones.
func (a *boardApp) applyFileInfo(path string, head fileHead) bool {
	info := a.composer.files.files[path]
	if info == nil {
		return false
	}
	info.head = &head
	label := fileLabel(path, info)
	changed := false
	for key, draft := range a.composer.drafts {
		if relabelFile(&draft.text, draft.inlineQuotes, path, label) {
			a.composer.drafts[key] = draft
			changed = true
		}
	}
	if input := a.input; input != nil {
		changed = relabelFile(&input.text, input.inlineQuotes, path, label) || changed
	}
	a.composer.pasteHits = nil
	return changed
}

// relabelFile gives each collapsed file chip over path its label.
func relabelFile(editor *tui.Editor, quotes map[uint64]quoteSource, path, label string) bool {
	sent := fileSendText(path)
	var ranges []tui.ByteRange
	text := editor.String()
	for _, fold := range editor.Folds() {
		if _, quote := quotes[fold.ID]; !quote && !strings.HasPrefix(fold.Label, "⧉") && text[fold.Source.Start:fold.Source.End] == sent {
			ranges = append(ranges, fold.Source)
		}
	}
	changed := false
	for _, source := range ranges {
		changed = editor.RelabelFold(source, label) || changed
	}
	return changed
}
