package boardowner

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// The bounds of a board's pictures. The browser makes a picture smaller first.
const (
	FileBytes      = 1 << 20
	BoardFileBytes = 20 << 20
	// looseFor is how long a picture stays that nothing on the board names, as
	// between its upload and the change that puts it there.
	looseFor = 24 * 60 * 60 * 1000
)

var (
	ErrNoFile   = pagestore.ErrNoFile
	ErrTooLarge = &colabschema.BlockRefused{Code: "COLAB_CAPACITY", Reason: fmt.Sprintf("the picture is larger than %d MiB; cut it or make it smaller", FileBytes>>20)}
)

var fileTypes = []string{"image/png", "image/webp", "image/jpeg", "image/gif"}

// FileID names a picture by its bytes, so the same one is stored once.
func FileID(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

// AddFile stores a picture before a change names it. Its type is what the bytes
// say: a browser goes by the name of the file that somebody chose.
func (b *Board) AddFile(ctx context.Context, from *Sub, value []byte, at uint64) (string, error) {
	kind := http.DetectContentType(value)
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case !b.subs[from]:
		return "", ErrClosed
	case from.Writer == "":
		return "", ErrDenied
	case !slices.Contains(fileTypes, kind):
		return "", ErrInvalid
	case len(value) > FileBytes:
		return "", ErrTooLarge
	}
	if err := b.know(ctx, from, at); err != nil {
		return "", err
	}
	id := FileID(value)
	there, drop, err := b.room(ctx, id, len(value))
	if there || err != nil {
		return id, err
	}
	if err = b.store.DropFiles(ctx, b.page, drop...); err != nil {
		return "", err
	}
	return id, b.store.PutFile(ctx, b.page, id, kind, value, at)
}

// Takes says whether the board has a picture, so that nobody sends it twice,
// and refuses one that it has no room for before all of it was sent.
func (b *Board) Takes(ctx context.Context, id string, size int) (there bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	there, _, err = b.room(ctx, id, size)
	return there, err
}

// room says whether a picture is there, or else which others go for it. What the
// board does not show makes room, the oldest first. A tab that puts one of them
// on the board after that is told so, and adds it again.
func (b *Board) room(ctx context.Context, id string, size int) (there bool, drop []string, err error) {
	if b.page == nil {
		return false, nil, nil
	}
	files, err := b.store.Files(ctx, b.page)
	if _, there = files[id]; there || err != nil {
		return there, nil, err
	}
	for _, f := range files {
		size += f.Size
	}
	shown := names(b.now.items)
	loose := slices.DeleteFunc(slices.Collect(maps.Keys(files)), func(id string) bool { return shown[id] })
	slices.SortFunc(loose, func(x, y string) int { return cmp.Or(cmp.Compare(files[x].At, files[y].At), cmp.Compare(x, y)) })
	for _, id := range loose {
		if size <= BoardFileBytes {
			break
		}
		size -= files[id].Size
		drop = append(drop, id)
	}
	if size > BoardFileBytes {
		return false, nil, &colabschema.BlockRefused{Code: "COLAB_CAPACITY", Reason: fmt.Sprintf("the board's pictures would be larger than %d MiB; delete one, or use a new thread's board", BoardFileBytes>>20)}
	}
	return false, drop, nil
}

// hasPictures refuses a change that shows a picture which the board does not
// have, or has no longer.
func (b *Board) hasPictures(ctx context.Context, r colabschema.BoardResult) error {
	var files map[string]pagestore.FileFacts
	for _, op := range r.Ops {
		file, _ := r.Board[op.ID]["file"].(string)
		if before, _ := b.now.items[op.ID]["file"].(string); file == "" || file == before {
			continue
		}
		if files == nil && b.page != nil {
			var err error
			if files, err = b.store.Files(ctx, b.page); err != nil {
				return err
			}
		}
		if _, there := files[file]; !there {
			return &colabschema.BlockRefused{Code: "COLAB_STATE_MISSING", Reason: "a picture is not with the board any more; add it again"}
		}
	}
	return nil
}

// File reads a picture, for anybody who sees the board.
func (b *Board) File(ctx context.Context, id string) (kind string, value []byte, err error) {
	b.mu.Lock()
	page := b.page
	b.mu.Unlock()
	if page == nil {
		return "", nil, ErrNoFile
	}
	return b.store.File(ctx, page, id)
}

// Pictures lists the pictures that a board shows.
func Pictures(items colabschema.Board) []string { return slices.Sorted(maps.Keys(names(items))) }

func names(items colabschema.Board) map[string]bool {
	named := map[string]bool{}
	for _, item := range items {
		if id, _ := item["file"].(string); id != "" {
			named[id] = true
		}
	}
	return named
}

// loose lists the pictures that neither the board nor its deleted things name.
func (b *Board) loose(ctx context.Context, now uint64) ([]string, error) {
	if b.page == nil {
		return nil, nil
	}
	files, err := b.store.Files(ctx, b.page)
	if err != nil {
		return nil, err
	}
	trash, err := b.deleted(ctx, now) // a thing past its time is not among them
	if err != nil {
		return nil, err
	}
	shown, gone := names(b.now.items), names(trash)
	var out []string
	for id, f := range files {
		if !shown[id] && !gone[id] && now > f.At+looseFor {
			out = append(out, id)
		}
	}
	return out, nil
}

// checkFiles reads every picture, and compares it with its name. What the board
// shows has to be among them.
func (b *Board) checkFiles(ctx context.Context) error {
	if b.page == nil {
		return nil
	}
	files, err := b.store.Files(ctx, b.page)
	for id := range names(b.now.items) {
		if _, there := files[id]; !there && err == nil {
			err = fmt.Errorf("whiteboard %s shows a picture that is not stored; delete it there first", b.id)
		}
	}
	for id := range files {
		if err != nil {
			break
		}
		var value []byte
		if _, value, err = b.store.File(ctx, b.page, id); err == nil && FileID(value) != id {
			err = fmt.Errorf("a picture of whiteboard %s is damaged", b.id)
		}
	}
	return err
}
