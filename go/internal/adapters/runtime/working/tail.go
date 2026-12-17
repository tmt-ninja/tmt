//go:build darwin || linux

package working

import (
	"bytes"
	"context"
	"io"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// MaxRead bounds the bytes one read takes from one transcript, both for a
// catch-up and for the look-back after a reset.
const MaxRead = 256 * 1024

// Cursor is where the last read of one transcript ended.
type Cursor struct {
	Device, Inode, Offset uint64
}

// Appended is one bounded read: complete lines only, oldest first.
type Appended struct {
	Lines [][]byte
	Next  Cursor
	// Reset: the lines start over (first read, replaced or shrunk file), so
	// the caller drops what it derived before.
	Reset bool
}

// ReadAppended reads the complete lines appended after cursor (nil: the
// first read) to the no-follow transcript locator beneath root. A missing,
// unreadable or invalid transcript is no state (nil, nil), never an error;
// only a cancelled or expired ctx is.
func ReadAppended(ctx context.Context, root *os.Root, locator string, cursor *Cursor) (*Appended, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := usage.OpenTranscript(root, locator)
	if err != nil {
		return nil, nil
	}
	defer file.Close()
	info, err := sys.FingerprintFile(file)
	if err != nil || info.Size > 1<<62 {
		return nil, nil
	}
	size := info.Size
	read := &Appended{Next: Cursor{Device: info.Device, Inode: info.Inode}}
	var start uint64
	if cursor == nil || cursor.Device != info.Device || cursor.Inode != info.Inode || cursor.Offset > size {
		read.Reset = true
		start = size - min(size, MaxRead)
	} else {
		start = cursor.Offset
	}
	end := min(size, start+MaxRead)
	if end == start {
		read.Next.Offset = start
		return read, nil
	}
	buffer := make([]byte, end-start)
	if _, err := io.ReadFull(io.NewSectionReader(file, int64(start), int64(end-start)), buffer); err != nil {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	body := buffer
	if read.Reset && start > 0 {
		// The look-back begins mid-line: skip to the next line start.
		split := bytes.IndexByte(body, '\n')
		if split < 0 {
			read.Next.Offset = start
			return read, nil
		}
		body = body[split+1:]
	}
	complete := bytes.LastIndexByte(body, '\n')
	if complete < 0 {
		// A line longer than MaxRead can never complete within the bound:
		// skip it once the read is full, else wait for its end.
		read.Next.Offset = start + uint64(len(buffer)-len(body))
		if uint64(len(buffer)) == MaxRead {
			read.Next.Offset = end
		}
		return read, nil
	}
	read.Next.Offset = start + uint64(len(buffer)-len(body)) + uint64(complete) + 1
	for line := range bytes.SplitSeq(body[:complete], []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) > 0 {
			read.Lines = append(read.Lines, line)
		}
	}
	return read, nil
}
