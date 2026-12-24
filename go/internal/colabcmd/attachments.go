package colabcmd

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// attachment runs `attachment attach <page> <file>` or
// `attachment attach <page> --resume <slot>` through the running serve,
// which seals, uploads, proves and lists the file.
func (c *command) attachment(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "pending" || len(args) == 2 && args[0] == "cancel" {
		request := map[string]any{"version": 1}
		path := serve.AttachPendingPath
		if args[0] == "cancel" {
			request["slot"], path = args[1], serve.AttachCancelPath
		}
		var reply json.RawMessage
		if err := c.post(ctx, path, request, &reply); err != nil {
			return err
		}
		_, err := fmt.Fprintf(c.out, "%s\n", reply)
		return err
	}
	if len(args) >= 3 && args[0] == "read" {
		// The attachment is named by its ID or by --reference FILE.
		if strings.HasPrefix(args[2], "--") {
			return c.attachmentRead(ctx, args[1], "", args[2:])
		}
		return c.attachmentRead(ctx, args[1], args[2], args[3:])
	}
	if len(args) < 3 || args[0] != "attach" {
		return errUsage
	}
	selector, rest := args[1], args[2:]
	var file, slot string
	switch {
	case len(rest) == 2 && rest[0] == "--resume":
		slot = rest[1]
	case len(rest) == 1:
		file = rest[0]
	default:
		return colabstore.ErrInvalid
	}
	var id string
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		if id, err = resolvePage(ctx, o, selector); err != nil {
			return err
		}
		// An archived page refuses before anything is staged.
		for _, row := range catalog.Pages {
			if row.ID == id && row.Archived {
				return errPageInactive
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	request := map[string]any{"version": 1, "page": id}
	if file != "" {
		name := filepath.Base(file)
		if !colabmodel.ValidAttachmentLabels(name, "application/octet-stream") {
			return fmt.Errorf("%w: %s is not an attachable file name", colabstore.ErrInvalid, name)
		}
		source, err := readAttachable(file)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(source)
		staged := serve.Staged{}
		err = c.post(ctx, serve.AttachStagePath, map[string]any{"version": 1, "page": id, "filename": name, "source": base64.RawURLEncoding.EncodeToString(source)}, &staged)
		clear(source)
		if err != nil {
			return err
		}
		slot = staged.Slot
		fmt.Fprintf(os.Stderr, "slot %s (if this is interrupted: tmt colab attachment attach %s --resume %s)\n", slot, id, slot)
		request["sha256"] = hex.EncodeToString(digest[:])
	}
	request["slot"] = slot
	var attached serve.AttachedFile
	if err := c.post(ctx, serve.AttachPath, request, &attached); err != nil {
		var refused refusal
		if errors.As(err, &refused) && refused.code == "COLAB_STALE_BASE" {
			// The serve discarded the upload and its slot, so there is nothing to resume.
			fmt.Fprintln(os.Stderr, "The page changed while the file was being attached. Nothing was attached. Run the same command again.")
			return err
		}
		if refused.code == pageowner.ErrShared.Error() {
			fmt.Fprintf(os.Stderr, "Nothing was attached. The file waits here. When the page is no longer shared, run: tmt colab attachment attach %s --resume %s\n", id, slot)
			return err
		}
		if refused.code == "COLAB_STATE_MISSING" {
			return says(err, "This page has no unfinished upload %q, so nothing was attached. tmt colab attachment pending lists them. To add a file, run tmt colab attachment attach PAGE FILE.", slot)
		}
		fmt.Fprintf(os.Stderr, "The outcome is uncertain. Rerun to finish without a second upload: tmt colab attachment attach %s --resume %s\n", id, slot)
		return err
	}
	if !c.json {
		_, err := fmt.Fprintf(c.out, "%s attached %s (%s, %d bytes)\n", id, attached.AttachmentID, attached.Filename, attached.PlaintextBytes)
		return err
	}
	return c.print(object{"pageId": id, "slot": slot, "attachment": attached})
}

// readAttachable reads one regular file. A missing path, a link or a
// directory is refused as invalid input before anything is staged.
func readAttachable(path string) ([]byte, error) {
	link, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, says(errInputInvalid, "There is no file %s, so nothing was attached. Check the path.", path)
	}
	if err != nil || !link.Mode().IsRegular() {
		return nil, says(errInputInvalid, "%s is a folder or a link, not a file, so nothing was attached. Give the file itself.", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %s cannot be read", errInputInvalid, path)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// The file opened is the one checked: no link swapped in meanwhile.
	if !info.Mode().IsRegular() || !os.SameFile(link, info) {
		return nil, fmt.Errorf("%w: %s is not a regular file", errInputInvalid, path)
	}
	if info.Size() > colabmodel.AttachmentPlaintextBytes {
		return nil, fmt.Errorf("%w: %s is over the 8 MiB attachment limit", colabstore.ErrCapacity, path)
	}
	source, err := io.ReadAll(io.LimitReader(f, colabmodel.AttachmentPlaintextBytes+1))
	if err == nil && len(source) > colabmodel.AttachmentPlaintextBytes {
		err = fmt.Errorf("%w: %s is over the 8 MiB attachment limit", colabstore.ErrCapacity, path)
	}
	return source, err
}

// errPageInactive refuses a file for an archived page.
var errPageInactive = errors.New("COLAB_PAGE_INACTIVE")

// post sends one private local request to the running serve.
func (c *command) post(ctx context.Context, path string, request, reply any) error {
	return c.exchange(ctx, c.withServe, path, request, reply)
}

// exchange sends one request to the serve. through decides what happens when
// none runs; an answer, also a refusal, is never asked for twice.
func (c *command) exchange(ctx context.Context, through func(func() error) error, path string, request, reply any) error {
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	var code int
	var raw []byte
	if err = through(func() (err error) {
		code, raw, err = serve.Post(ctx, c.root, path, body)
		return err
	}); err != nil {
		return err
	}
	if code != 200 {
		var failure struct{ Code, Message string }
		json.Unmarshal(raw, &failure)
		if codedRefusal.MatchString(failure.Code) {
			return refusal{code, failure.Code}
		}
		if failure.Code == "UNAVAILABLE" {
			return says(serve.ErrNotServing, "Colab has no connection to Remote, which keeps the files, so this was not done. Look at tmt remote status, then run the command again.")
		}
		return fmt.Errorf("COLAB_ATTACHMENT_REFUSED: %d %s %s", code, failure.Code, failure.Message)
	}
	return json.Unmarshal(raw, reply)
}

const attachmentDisclosure = "This is a plaintext copy of an encrypted page file. Anyone who can read this directory can read it."

// attachmentRead writes one verified attachment and its manifest into a
// fresh private directory. The type comes from the bytes, never the label.
func (c *command) attachmentRead(ctx context.Context, selector, attachment string, args []string) error {
	// --reference FILE names the exact reference an attach reported, instead of an ID.
	parent := os.TempDir()
	var reference json.RawMessage
	for len(args) >= 2 {
		switch args[0] {
		case "--output":
			parent = args[1]
		case "--reference":
			raw, err := readSource(c.stdin, args[1])
			if err != nil {
				return err
			}
			if _, err := colabmodel.ParseAttachmentSelector([]byte(raw)); err != nil {
				return errInputInvalid
			}
			reference = json.RawMessage(raw)
		default:
			return colabstore.ErrInvalid
		}
		args = args[2:]
	}
	if len(args) != 0 {
		return colabstore.ErrInvalid
	}
	if (reference == nil) == (attachment == "") || attachment != "" && !attachmentPrefix.MatchString(attachment) {
		return errInputInvalid
	}
	var id string
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		var err error
		id, err = resolvePage(ctx, o, selector)
		return err
	})
	if err != nil {
		return err
	}
	var read serve.AttachmentRead
	if err := c.post(ctx, serve.AttachReadPath, serve.AttachReadRequest{Version: 1, Page: id, Attachment: attachment, Reference: reference}, &read); err != nil {
		return err
	}
	data, ok := colabmodel.Binary(read.Bytes, colabmodel.AttachmentPlaintextBytes)
	if !ok {
		return errors.New("COLAB_OUTCOME_UNKNOWN")
	}
	media := objectchannel.MediaType(data)
	name := "attachment." + map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp", "application/pdf": "pdf", "text/plain": "txt"}[media]
	if name == "attachment." {
		name += "bin"
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	manifest, err := json.Marshal(object{"format": "tmt-colab-attachment-read", "version": 1, "pageId": id, "reference": read.Reference, "file": object{"name": name, "mediaType": media, "sizeBytes": len(data), "sha256": digest}})
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(parent, "colab-attachment-")
	if err != nil {
		return err
	}
	files := []object{}
	for _, f := range []struct {
		name string
		data []byte
	}{{name, data}, {"manifest.json", manifest}} {
		if err := os.WriteFile(filepath.Join(dir, f.name), f.data, 0600); err != nil {
			return err
		}
		h := sha256.Sum256(f.data)
		files = append(files, object{"name": f.name, "bytes": len(f.data), "sha256": hex.EncodeToString(h[:])})
	}
	if !c.json {
		fmt.Fprintln(os.Stderr, attachmentDisclosure)
		_, err = fmt.Fprintf(c.out, "%s\n", filepath.Join(dir, name))
		return err
	}
	return c.print(object{"directory": dir, "files": files, "disclosure": attachmentDisclosure, "pageId": id, "path": filepath.Join(dir, name), "reference": read.Reference})
}

// refusal is a serve refusal that carries its own code.
type refusal struct {
	status int
	code   string
}

func (r refusal) Error() string { return r.code }

// attachmentPrefix is an attachment ID or a prefix of at least 8 of its
// characters.
var attachmentPrefix = regexp.MustCompile(`^[0-9a-f]{8}[0-9a-f-]{0,28}$`)
