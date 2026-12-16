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
		return errors.New("invalid Colab command")
	}
	var id string
	var view *page.View
	err = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		if id, err = resolvePage(catalog, selector); err != nil {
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
			err := c.post(ctx, serve.AttachReadPath, serve.AttachReadRequest{Version: 1, Page: id, Reference: reference}, &read)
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
