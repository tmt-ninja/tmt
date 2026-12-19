//go:build darwin || linux

package usage

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const usageLocatorLimit = 4096
const TailLimit = 1024 * 1024

// Head scan bounds. The scan streams the bytes between the stored cursor and
// the tail so a sample can attribute a delta larger than TailLimit; past a
// bound the delta stays unattributed and the caller names the reason.
const (
	HeadScanBytes = 512 << 20 // source bytes read per sample
	HeadKeepBytes = 8 << 20   // matched lines retained per sample
	headLineMax   = 256 << 10 // longer lines are skipped, never parsed
)

// HeadLine is one complete source line kept by a head scan. End is the source
// offset just after its newline.
type HeadLine struct {
	End  uint64
	Line []byte
}

// HeadKeep is a keep filter's verdict on one head line.
type HeadKeep uint8

const (
	HeadDrop   HeadKeep = iota // not needed
	HeadRetain                 // kept in Lines
	HeadLatest                 // only the newest such line is kept, in Latest
)

// HeadScan is the outcome of streaming [From, TailFrom). Lines holds only the
// lines the caller's filter retained and Latest the newest line it marked
// HeadLatest. Done is false when a byte, memory or time bound ended the scan
// early; Lines and Latest are then empty.
type HeadScan struct {
	From, TailFrom uint64
	Lines          []HeadLine
	Latest         *HeadLine
	Done           bool
}

type Source struct {
	Locator string
	Cursor  core.UsageSourceCursor
	Tail    []byte
	Raw     []byte
	Head    *HeadScan // nil unless ReadSourceFrom scanned before the tail
}

// ReadSource captures a bounded tail from one admitted no-follow descriptor.
func ReadSource(ctx context.Context, root *os.Root, name string) (*Source, error) {
	return ReadSourceFrom(ctx, root, name, nil, nil)
}

// ReadSourceFrom is ReadSource that also streams the part of the file between
// a previous cursor and the tail, keeping the lines keep accepts. The scan
// runs only when the cursor lies before the tail and names the same file; a
// cursor with no device and inode names any file (a scan from its offset).
func ReadSourceFrom(ctx context.Context, root *os.Root, name string, from *core.UsageSourceCursor, keep func([]byte) HeadKeep) (*Source, error) {
	if !ValidLocator(name) || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	file, err := OpenTranscript(root, name)
	if err != nil {
		return nil, nil
	}
	defer file.Close()
	info, err := sys.FingerprintFile(file)
	if err != nil || info.Size > 1<<63-1 {
		return nil, nil
	}
	end := int64(info.Size)
	start := max(0, end-TailLimit)
	tail := make([]byte, end-start)
	if _, err := io.ReadFull(io.NewSectionReader(file, start, end-start), tail); err != nil {
		return nil, nil
	}
	raw := tail
	if start > 0 {
		split := bytes.IndexByte(tail, '\n')
		if split < 0 {
			tail = nil
		} else {
			tail = tail[split+1:]
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source := &Source{Locator: name, Cursor: core.UsageSourceCursor{Device: info.Device, Inode: info.Inode, Offset: info.Size}, Tail: tail, Raw: raw}
	if tailFrom := info.Size - uint64(len(tail)); from != nil && keep != nil && tail != nil &&
		(from.Device == 0 && from.Inode == 0 || from.Device == info.Device && from.Inode == info.Inode) && from.Offset < tailFrom {
		source.Head = scanHead(ctx, file, from.Offset, tailFrom, keep)
	}
	return source, nil
}

// scanHead streams [from, tailFrom) once. Lines over headLineMax are skipped
// unparsed; they cannot be the small metadata lines a keep filter wants.
func scanHead(ctx context.Context, file *os.File, from, tailFrom uint64, keep func([]byte) HeadKeep) *HeadScan {
	scan := &HeadScan{From: from, TailFrom: tailFrom}
	if tailFrom-from > HeadScanBytes {
		return scan
	}
	reader := bufio.NewReaderSize(io.NewSectionReader(file, int64(from), int64(tailFrom-from)), headLineMax)
	offset, kept, oversize := from, 0, false
	for offset < tailFrom && ctx.Err() == nil {
		line, err := reader.ReadSlice('\n')
		offset += uint64(len(line))
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			oversize = true
		case oversize:
			oversize = false // the rest of a skipped line
		case err == nil:
			switch keep(line) {
			case HeadRetain:
				if kept += len(line); kept > HeadKeepBytes {
					scan.Lines, scan.Latest = nil, nil
					return scan
				}
				scan.Lines = append(scan.Lines, HeadLine{End: offset, Line: bytes.Clone(line)})
			case HeadLatest:
				scan.Latest = &HeadLine{End: offset, Line: bytes.Clone(line)}
			}
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			break
		}
	}
	scan.Done = offset == tailFrom && ctx.Err() == nil
	if !scan.Done {
		scan.Lines, scan.Latest = nil, nil
	}
	return scan
}

func ValidLocator(name string) bool {
	return len(name) > 0 && len(name) <= usageLocatorLimit && filepath.IsLocal(name) &&
		filepath.Clean(name) == name && filepath.Ext(name) == ".jsonl" && utf8.ValidString(name) &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

// RelativeLocator admits one native absolute hook coordinate lexically
// beneath its provider root. Reading still needs the no-follow descriptor.
func RelativeLocator(root string, sourcePath *string) *string {
	if sourcePath == nil || !filepath.IsAbs(root) || !filepath.IsAbs(*sourcePath) ||
		filepath.Clean(*sourcePath) != *sourcePath {
		return nil
	}
	relative, err := filepath.Rel(root, *sourcePath)
	if err != nil || !ValidLocator(relative) {
		return nil
	}
	return &relative
}

// OpenTranscript opens one regular JSONL leaf through its scoped directory.
func OpenTranscript(root *os.Root, name string) (*os.File, error) {
	if !ValidLocator(name) {
		return nil, errors.New("Invalid provider usage locator")
	}
	dir, err := OpenDir(root, filepath.Dir(name))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	file, err := sys.OpenEntryNoFollow(dir, filepath.Base(name), os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, errors.New("Provider usage source is not a regular file")
	}
	return file, nil
}

func OpenDir(root *os.Root, relative string) (*os.File, error) {
	dir, err := root.Open(".")
	if err != nil || relative == "." {
		return dir, err
	}
	for name := range strings.SplitSeq(relative, string(os.PathSeparator)) {
		child, err := sys.OpenEntryNoFollow(dir, name, os.O_RDONLY, 0)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		info, err := child.Stat()
		if err != nil || !info.IsDir() {
			_ = child.Close()
			return nil, errors.New("Provider usage directory changed")
		}
		dir = child
	}
	return dir, nil
}

// LatestRecordEnd returns the absolute end of the last matching complete
// JSONL record in the bounded tail. Appending unrelated records leaves it
// unchanged. The driver checks consent and session before calling.
func LatestRecordEnd(ctx context.Context, dir, path string, matches func([]byte) bool) uint64 {
	locator := RelativeLocator(dir, &path)
	if locator == nil {
		return 0
	}
	source, err := ReadScopedSource(ctx, dir, *locator)
	if err != nil || source == nil {
		return 0
	}
	tail := source.Tail
	base := source.Cursor.Offset - uint64(len(tail))
	for end := bytes.LastIndexByte(tail, '\n'); end >= 0 && ctx.Err() == nil; {
		start := bytes.LastIndexByte(tail[:end], '\n') + 1
		if matches(tail[start:end]) {
			return base + uint64(end+1)
		}
		end = start - 1
	}
	return 0
}

// ReadScopedSource retains the verified root until the source is captured.
func ReadScopedSource(ctx context.Context, path, locator string) (*Source, error) {
	return ReadScopedSourceFrom(ctx, path, locator, nil, nil)
}

// ReadScopedSourceFrom is ReadScopedSource with a head scan; see ReadSourceFrom.
func ReadScopedSourceFrom(ctx context.Context, path, locator string, from *core.UsageSourceCursor, keep func([]byte) HeadKeep) (*Source, error) {
	if !filepath.IsAbs(path) || !ValidLocator(locator) || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil
	}
	defer root.Close()
	return ReadSourceFrom(ctx, root, locator, from, keep)
}
