package page

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type FileInfo struct {
	Name        string `json:"name"`
	SizeBytes   int    `json:"sizeBytes"`
	Sha256      string `json:"sha256"`
	DerivedFrom string `json:"derivedFrom,omitempty"`
}
type disclosure struct {
	Included bool   `json:"included"`
	Scope    string `json:"scope"`
	Format   string `json:"format"`
	Version  int    `json:"version"`
}
type recipient struct {
	MachineID string `json:"machineId"`
	AgentID   string `json:"agentId"`
}
type ExportAttachment struct {
	AttachmentID   string         `json:"attachmentId"`
	Source         string         `json:"source"`
	Reference      jsontext.Value `json:"reference"`
	Filename       string         `json:"filename"`
	MediaType      string         `json:"mediaType"`
	PlaintextBytes string         `json:"plaintextBytes"`
	State          string         `json:"state"`
	Reason         string         `json:"reason,omitempty"`
	Sha256         string         `json:"sha256,omitempty"`
	File           string         `json:"file,omitempty"`
}
type manifest struct {
	Format            string                     `json:"format"`
	Version           int                        `json:"version"`
	SpaceID           string                     `json:"spaceId"`
	PageID            string                     `json:"pageId"`
	Title             string                     `json:"title"`
	PageType          string                     `json:"pageType,omitempty"`
	OriginalAuthor    string                     `json:"originalAuthor,omitempty"`
	Creator           any                        `json:"creator,omitempty"`
	Questions         any                        `json:"questions,omitempty"`
	PublisherAgent    string                     `json:"publisherAgent,omitempty"`
	CreationRecipient *recipient                 `json:"creationRecipient,omitempty"`
	ExportedAtMs      uint64                     `json:"exportedAtMs"`
	MembershipHead    colabmodel.PublicationHead `json:"membershipHead"`
	Epoch             string                     `json:"epoch"`
	Plaintext         bool                       `json:"plaintext"`
	Discussions       disclosure                 `json:"discussions"`
	Attachments       []ExportAttachment         `json:"attachments"`
	Files             []FileInfo                 `json:"files"`
}
type Bundle struct {
	files map[string][]byte
	order []string
}

func (b Bundle) File(name string) []byte { return bytes.Clone(b.files[name]) }
func sha(raw []byte) string              { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }

// ExportAssets is supplied by the renderer and attachment owners. Derived
// markup is always separate from the canonical source.
type ExportAssets struct {
	RenderBlocks func([]byte) ([]byte, error)
	Standalone   func([]byte) ([]byte, error)
	Attachments  []ExportAttachment
	Bytes        map[string][]byte
	Board        *ExportBoard // of a page that keeps a whiteboard
}

// ExportBoard is a kept whiteboard: its things as JSON, by ID, and its pictures.
type ExportBoard struct {
	Items    []byte
	Pictures map[string]ExportPicture
}
type ExportPicture struct {
	Kind  string
	Bytes []byte
}

func (v *View) Conversations() Conversations {
	c, _ := v.conversations()
	return c
}

func (v *View) conversations() (Conversations, map[string]bool) {
	a := v.snapshot.Authority
	c := Conversations{Format: "tmt-colab-conversations", Version: 1, SpaceID: a.Space, PageID: a.Page, Title: str(object(v.Content["meta"])["title"]), Epoch: number(a.Policy.Epoch), MembershipHead: a.PublicationHead(), Threads: []Thread{}, Asks: []Ask{}}
	keys := map[string][32]byte{}
	owners := map[string]bool{}
	for id := range v.Own {
		if chain := v.snapshot.Devices[id]; chain != nil {
			cert, err := chain.Certificate()
			if err != nil {
				continue
			}
			keys[id] = cert.SigningKey
			owners[id] = v.ownerDevice(id)
		}
	}
	c.project(v.Own, keys, owners)
	c.markGuests(owners)
	return c, owners
}
func (v *View) Export(at uint64, assets ExportAssets) (Bundle, error) {
	if !v.snapshot.Authority.Policy.Writable() {
		return Bundle{}, ErrInvalid
	}
	return capture(v.Content, v.Conversations(), at, assets)
}

func capture(content Object, c Conversations, at uint64, assets ExportAssets) (Bundle, error) {
	meta := object(content["meta"])
	m := manifest{Format: "tmt-colab-page-export", Version: 1, SpaceID: c.SpaceID, PageID: c.PageID, Title: c.Title, PageType: str(meta["pageType"]), OriginalAuthor: str(meta["originalAuthor"]), Creator: meta["creator"], Questions: meta["questions"], PublisherAgent: str(meta["publisherAgent"]), ExportedAtMs: at, MembershipHead: c.MembershipHead, Epoch: c.Epoch, Plaintext: true, Discussions: disclosure{true, "current-epoch", c.Format, 1}, Attachments: assets.Attachments}
	if r := object(meta["creationRecipient"]); r != nil {
		m.CreationRecipient = &recipient{str(r["machineId"]), str(r["agentId"])}
	}
	b := Bundle{files: map[string][]byte{}}
	add := func(name string, data []byte, derived string) {
		b.order = append(b.order, name)
		b.files[name] = data
		m.Files = append(m.Files, FileInfo{name, len(data), sha(data), derived})
	}
	source := []byte(str(content["html"]))
	switch m.PageType {
	case "blocks":
		if assets.RenderBlocks == nil {
			return Bundle{}, ErrInvalid
		}
		raw, err := json.Marshal(content["blocks"], json.Deterministic(true))
		if err != nil {
			return Bundle{}, err
		}
		add("blocks.json", raw, "")
		if meta["board"] != nil { // it has no blocks to render
			if assets.Board == nil {
				return Bundle{}, ErrInvalid
			}
			things := jsontext.Value(bytes.Clone(assets.Board.Items))
			if err := things.Canonicalize(); err != nil {
				return Bundle{}, err
			}
			add("board.json", things, "")
			for _, id := range slices.Sorted(maps.Keys(assets.Board.Pictures)) {
				picture := assets.Board.Pictures[id]
				kind, image := strings.CutPrefix(picture.Kind, "image/")
				if !image {
					return Bundle{}, ErrInvalid
				}
				add("board/"+id+"."+kind, bytes.Clone(picture.Bytes), "")
			}
			break
		}
		html, err := assets.RenderBlocks(bytes.Clone(raw))
		if err != nil {
			return Bundle{}, err
		}
		add("page.html", bytes.Clone(html), "blocks.json")
		if meta["convertedAt"] != nil {
			add("legacy.html", source, "")
		}
	case "shell":
		raw, err := json.Marshal(meta["shell"], json.Deterministic(true))
		if err != nil {
			return Bundle{}, err
		}
		add("shell.json", raw, "")
	case "":
		add("page.html", source, "")
	default:
		return Bundle{}, ErrInvalid
	}
	if work := meta["work"]; work != nil {
		raw, err := json.Marshal(work, json.Deterministic(true))
		if err != nil {
			return Bundle{}, err
		}
		add("work.json", raw, "")
	}
	if assets.Standalone != nil && m.PageType == "" {
		derived, err := assets.Standalone(bytes.Clone(source))
		if err != nil {
			return Bundle{}, err
		}
		if derived != nil {
			add("page.standalone.html", bytes.Clone(derived), "page.html")
		}
	}
	raw, err := json.Marshal(c, json.Deterministic(true))
	if err != nil {
		return Bundle{}, err
	}
	md := []byte(c.Markdown())
	if len(raw)+len(md) > 8<<20 {
		return Bundle{}, ErrInvalid
	}
	add("conversations.json", raw, "")
	add("conversations.md", md, "")
	budget := 64 << 20
	for _, r := range m.Attachments {
		selector, err := colabmodel.ParseAttachmentSelector(r.Reference)
		if err != nil || selector.AttachmentID != r.AttachmentID {
			return Bundle{}, ErrInvalid
		}
		if r.State != "included" {
			if r.File != "" || r.Sha256 != "" {
				return Bundle{}, ErrInvalid
			}
			continue
		}
		data, ok := assets.Bytes[r.File]
		budget -= len(data)
		if !ok || budget < 0 || r.File != "attachments/"+r.AttachmentID || b.files[r.File] != nil || sha(data) != r.Sha256 || number(uint64(len(data))) != r.PlaintextBytes {
			return Bundle{}, ErrInvalid
		}
		b.order = append(b.order, r.File)
		b.files[r.File] = bytes.Clone(data)
	}
	b.order = append(b.order, "manifest.json")
	b.files["manifest.json"], err = json.Marshal(m, json.Deterministic(true))
	return b, err
}

// Publish writes a private, fresh directory. Never replace an existing file.
func (b Bundle) Publish(parent string) (string, error) {
	if len(b.files["manifest.json"]) == 0 {
		return "", ErrInvalid
	}
	dir, err := os.MkdirTemp(parent, "colab-export-")
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return dir, err
	}
	defer root.Close()
	// A folder exists only when the export includes a file for it.
	for _, folder := range []string{"attachments", "board"} {
		if slices.ContainsFunc(b.order, func(name string) bool { return strings.HasPrefix(name, folder+"/") }) {
			if err = root.Mkdir(folder, 0700); err != nil {
				return dir, err
			}
		}
	}
	for name, raw := range b.files {
		if !filepath.IsLocal(name) || strings.Contains(name, "..") {
			return dir, ErrInvalid
		}
		file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return dir, err
		}
		_, writeErr := file.Write(raw)
		err = file.Close()
		if writeErr != nil {
			return dir, writeErr
		}
		if err != nil {
			return dir, err
		}
	}
	return dir, nil
}

// Files follows publication order, with attachments before the manifest.
func (b Bundle) Files() []FileInfo {
	out := make([]FileInfo, 0, len(b.order))
	for _, name := range b.order {
		out = append(out, FileInfo{Name: name, SizeBytes: len(b.files[name]), Sha256: sha(b.files[name])})
	}
	return out
}

// OwnerWriters are the writers whose certificates the owner member issued:
// the devices whose actions count as the person's.
func (v *View) OwnerWriters() map[string]bool {
	_, owners := v.conversations()
	out := map[string]bool{}
	for id, owner := range owners {
		if owner {
			out[id] = true
		}
	}
	return out
}

var ErrSourcePublication = errors.New("source export failed")

// PublishSource links a complete private file into the requested directory.
// Both the staged and final names must refer to the file we wrote.
func PublishSource(path string, raw []byte) (FileInfo, error) {
	if path == "" || path == "." || strings.HasSuffix(path, "/") || strings.HasSuffix(path, "/.") || slices.Contains(strings.Split(path, "/"), "..") || !utf8.ValidString(path) {
		return FileInfo{}, os.ErrInvalid
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return FileInfo{}, err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return FileInfo{}, err
	}
	if !utf8.ValidString(dir) {
		return FileInfo{}, os.ErrInvalid
	}
	parent, err := sys.OpenReadOnlyNoFollow(dir)
	if err != nil {
		return FileInfo{}, err
	}
	defer parent.Close()
	leaf := filepath.Base(abs)
	if err := linkSource(parent, leaf, raw); err != nil {
		return FileInfo{}, errors.Join(ErrSourcePublication, err)
	}
	return FileInfo{Name: filepath.Join(dir, leaf), SizeBytes: len(raw), Sha256: sha(raw)}, nil
}

func linkSource(parent *os.File, leaf string, raw []byte) (err error) {
	name := ".tmt-colab-source-" + rand.Text()
	if err := sys.MakeDirectoryEntry(parent, name, 0700); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, sys.UnlinkEntry(parent, name, true)) }()
	stage, err := sys.OpenEntryNoFollow(parent, name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer stage.Close()
	stageInfo, err := stage.Stat()
	if err != nil {
		return err
	}
	if !stageInfo.IsDir() || stageInfo.Mode().Perm()&0077 != 0 || !sys.FileOwnedByEffectiveUser(stageInfo) {
		return os.ErrPermission
	}
	f, err := sys.OpenEntryNoFollow(stage, "source", os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close(), sys.UnlinkEntry(stage, "source", false)) }()
	if err := f.Chmod(0600); err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	original, err := f.Stat()
	if err != nil {
		return err
	}
	directory, err := parent.Stat()
	if err != nil {
		return err
	}
	verify := func(dir *os.File, entry string) error {
		current, err := os.Lstat(parent.Name())
		if err != nil {
			return err
		}
		if !os.SameFile(current, directory) {
			return os.ErrInvalid
		}
		file, err := sys.OpenEntryNoFollow(dir, entry, os.O_RDONLY, 0)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		if !os.SameFile(info, original) || info.Mode().Perm() != 0600 {
			return os.ErrInvalid
		}
		data, err := io.ReadAll(io.LimitReader(file, int64(len(raw))+1))
		if err != nil {
			return err
		}
		if !bytes.Equal(raw, data) {
			return os.ErrInvalid
		}
		return nil
	}
	if err := verify(stage, "source"); err != nil {
		return err
	}
	if err := sys.LinkEntry(stage, "source", parent, leaf); err != nil {
		return err
	}
	if err := verify(parent, leaf); err != nil {
		return err
	}
	return parent.Sync()
}
