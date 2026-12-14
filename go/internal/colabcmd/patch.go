package colabcmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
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
	if len(data) > 2<<20 || !utf8.Valid(data) {
		return "", colabstore.ErrInvalid
	}
	return string(data), nil
}
func (c *command) patch(ctx context.Context, id string, args []string) error {
	if !colabmodel.ValidGeneratedID(id) {
		return errPatch
	}
	flags := map[string]string{}
	for len(args) > 0 {
		if len(args) < 2 {
			return errPatch
		}
		switch args[0] {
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
	if !colabmodel.ValidObjectID(flags["--range-sha256"]) || flags["--file"] == "" || flags["--lines"] == "" {
		return errPatch
	}
	replacement, err := readSource(c.stdin, flags["--file"])
	if err != nil {
		return err
	}
	operation := newID()
	out, err := serve.Edit(ctx, c.root, c.exe, id, operation, func(v *page.View) (colabdecoder.ContentEdit, error) {
		var edit colabdecoder.ContentEdit
		meta, _ := v.Content["meta"].(object)
		source, ok := v.Content["html"].(string)
		if !ok || meta["pageType"] == "blocks" {
			return edit, colabstore.ErrInvalid
		}
		if rev := flags["--expected-revision"]; rev != "" && rev != v.Revision {
			return edit, colabstore.ErrConflict
		}
		start, end, e := rangeBytes(source, flags["--lines"])
		if e != nil {
			return edit, e
		}
		hash := sha256.Sum256([]byte(source[start:end]))
		if hex.EncodeToString(hash[:]) != flags["--range-sha256"] {
			return edit, colabstore.ErrConflict
		}
		edit.Source = source[:start] + replacement + source[end:]
		if len(edit.Source) > 2<<20 {
			return edit, colabstore.ErrCapacity
		}
		return edit, nil
	})
	if err != nil {
		return err
	}
	return c.print(object{"operationId": operation, "pageId": id, "revision": out.Revision, "changed": out.Status == "committed"})
}
