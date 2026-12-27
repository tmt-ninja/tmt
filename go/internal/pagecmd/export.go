package colabcmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const exportDisclosure = "This creates an unencrypted copy of the page. Anyone with these files can read it."

// Export limits match the native exporter: included attachment bytes and
// the time spent reading them; later entries are unavailable.
const (
	exportAttachmentBytes = 64 << 20
	exportBudget          = 120 * time.Second
)

// export writes a plaintext copy of one page into a fresh directory. Only
// the serve holds the object channel, so attachments are read through it
// and a stopped serve leaves every entry unavailable.
func (c *command) export(ctx context.Context, selector string, args []string) error {
	parent, err := os.Getwd()
	if err != nil {
		return err
	}
	if len(args) == 2 && args[0] == "--dir" {
		parent = args[1]
	} else if len(args) != 0 {
		return errUsage
	}
	var id string
	var view *page.View
	err = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		var err error
		if id, err = resolvePage(ctx, o, selector); err != nil {
			return err
		}
		view, err = o.Read(ctx, id)
		return err
	})
	if err != nil {
		return err
	}
	assets := page.ExportAssets{RenderBlocks: page.RenderBlocksHTML, Attachments: []page.ExportAttachment{}, Bytes: map[string][]byte{}}
	app, err := serve.SelectApp("", c.app)
	if err != nil {
		return err
	}
	if app != nil {
		assets.Standalone = app.Standalone
	}
	if meta, _ := view.Content["meta"].(object); meta["board"] != nil {
		if assets.Board, err = serve.ExportBoard(ctx, c.root, id); err != nil {
			return err
		}
	}
	started, total := time.Now(), 0
	for _, a := range view.AttachmentCandidates() {
		reference, err := a.Selector.JSON()
		if err != nil {
			return err
		}
		d := a.Descriptor
		row := page.ExportAttachment{AttachmentID: d.AttachmentID, Source: a.Source, Reference: reference, Filename: d.Filename, MediaType: d.MediaType, PlaintextBytes: d.PlaintextBytes, State: "unavailable", Reason: "unavailable"}
		declared, err := strconv.Atoi(d.PlaintextBytes)
		if err != nil {
			return colabmodel.ErrInvalid
		}
		if total+declared > exportAttachmentBytes {
			row.Reason = "too-large"
		} else if time.Since(started) < exportBudget {
			var read serve.AttachmentRead
			// An export works without a serve and lists its files as unavailable, so it starts none.
			err := c.exchange(ctx, func(do func() error) error { return do() }, serve.AttachReadPath, serve.AttachReadRequest{Version: 1, Page: id, Reference: reference}, &read)
			data, ok := colabmodel.Binary(read.Bytes, colabmodel.AttachmentPlaintextBytes)
			switch {
			case err == nil && ok && len(data) == declared:
				total += declared
				sum := sha256.Sum256(data)
				row.State, row.Reason, row.Sha256, row.File = "included", "", hex.EncodeToString(sum[:]), "attachments/"+d.AttachmentID
				assets.Bytes[row.File] = data
			case err == nil:
				// A length that disagrees with the descriptor is never disclosed.
			case refused(err, 409):
				row.Reason = "changed"
			case refused(err, 403):
				row.Reason = "denied"
			}
		}
		assets.Attachments = append(assets.Attachments, row)
	}
	bundle, err := view.Export(uint64(time.Now().UnixMilli()), assets)
	if err != nil {
		return err
	}
	if !c.json {
		fmt.Fprintln(os.Stderr, "PLAINTEXT EXPORT: "+exportDisclosure)
	}
	dir, err := bundle.Publish(parent)
	if err != nil {
		return err
	}
	files := bundle.Files()
	if !c.json {
		_, err = fmt.Fprintf(c.out, "Page %s exported to %s (%d files)\n", id, dir, len(files))
		return err
	}
	return c.print(object{"directory": dir, "files": files, "disclosure": exportDisclosure, "pageId": id})
}

// refused reports a serve refusal with this status.
func refused(err error, status int) bool {
	var r refusal
	return errors.As(err, &r) && r.status == status || strings.Contains(err.Error(), fmt.Sprintf(" %d ", status))
}

func (c *command) writeSource(v *page.View, id, source string, selection readSelection) error {
	receipt := object{"pageId": id, "revision": v.Revision}
	if selection.lines != "" {
		blocks, _, err := selection.blocks(source)
		if err != nil {
			return err
		}
		b := blocks[0]
		source = b.Source
		receipt["lineStart"], receipt["lineEnd"], receipt["rangeSha256"] = b.First, b.Last, b.Hash
	}
	if len(source) > 8<<20 {
		return errReadLimit
	}
	file, err := page.PublishSource(selection.out, []byte(source))
	if err != nil {
		return err
	}
	if c.json {
		receipt["path"], receipt["bytes"], receipt["sha256"] = file.Name, file.SizeBytes, file.Sha256
		return c.print(receipt)
	}
	if c.stderr != nil {
		epoch, head := v.ReadHead()
		fmt.Fprintf(c.stderr, "PAGE SOURCE\n  page  %s\n  revision  %s\n  membership  %s\n  head  %s\n  epoch  %s\n", id, v.Revision, head.Revision, head.StatementHash, epoch)
		meta, _ := v.Content["meta"].(object)
		for _, key := range []string{"template", "fromTemplate"} {
			if mark, ok := meta[key].(object); ok {
				fmt.Fprintf(c.stderr, "  %s  %s\n", key, mark["name"])
			}
		}
		fmt.Fprintln(c.stderr, exportDisclosure)
	}
	_, err = fmt.Fprintln(c.out, file.Name)
	return err
}
