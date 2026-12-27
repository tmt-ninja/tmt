package shares

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/sharepage"
)

// A hosted service is on the internet. It takes a page in pieces: each file
// alone, then the page with its addresses, which makes all of it visible. It
// says before the first piece whether it takes one, and how large.

var (
	// ErrClosed reports a service that was shut down in an emergency. It still
	// gives pages back.
	ErrClosed = errors.New("the share service is shut down")
	// ErrDaily is any Daily, and ErrTooLarge any TooLarge.
	ErrDaily    = errors.New("the share service has reached its limit for today")
	ErrTooLarge = errors.New("the page is too large for the share service")
)

// NothingSent reports whether a page was refused before any of it left.
func NothingSent(err error) bool {
	return errors.Is(err, ErrClosed) || errors.Is(err, ErrDaily) || errors.Is(err, ErrTooLarge)
}

// HostedText is the most that Size may be for a hosted service.
const HostedText = sharepage.HostedLimit

// Size counts a page with this many files as a hosted service does.
func (t Text) Size(files int) (int, error) {
	meta := map[string]any{"title": t.Title, "pageType": "blocks"}
	if t.Icon != nil {
		meta["icon"] = t.Icon
	}
	return sharepage.HostedBytes(meta, t.Blocks, files)
}

// Daily reports that the service has used up its day.
type Daily struct{ Until time.Time }

func (e *Daily) Error() string { return ErrDaily.Error() }
func (e *Daily) Unwrap() error { return ErrDaily }

// What of a page can be too large.
const (
	TextBytes = "text"
	FileCount = "files"
	FileBytes = "file"
)

// TooLarge reports a page that the service does not take. Nothing of it was sent.
type TooLarge struct {
	What      string
	Has, Most uint64
}

func (e *TooLarge) Error() string {
	return fmt.Sprintf("%v: %s %d, at most %d", ErrTooLarge, e.What, e.Has, e.Most)
}

func (e *TooLarge) Unwrap() error { return ErrTooLarge }

// offer is what a hosted service says of itself with its list of pages.
type offer struct {
	Limits struct {
		PageBytes uint64 `json:"pageBytes"`
		Files     uint64 `json:"files"`
		FileBytes uint64 `json:"fileBytes"`
	} `json:"limits"`
	Publishing string    `json:"publishing"`
	Until      time.Time `json:"until"`
}

// takes reports why the service does not take this page now.
func (o offer) takes(text uint64, files []File) error {
	switch o.Publishing {
	case "open":
	case "daily":
		return &Daily{o.Until}
	case "closed":
		return ErrClosed
	default:
		return ErrUnreachable // it is no hosted service
	}
	if text > o.Limits.PageBytes {
		return &TooLarge{TextBytes, text, o.Limits.PageBytes}
	}
	if n := uint64(len(files)); n > o.Limits.Files {
		return &TooLarge{FileCount, n, o.Limits.Files}
	}
	for _, f := range files {
		if n := uint64(len(f.Data)); n > o.Limits.FileBytes {
			return &TooLarge{FileBytes, n, o.Limits.FileBytes}
		}
	}
	return nil
}

// listing names the files of a page with their hashes, so that the request says
// all that is published.
func listing(files []File) []any {
	list := []any{}
	for _, f := range files {
		list = append(list, map[string]any{"id": f.ID, "name": f.Name, "bytes": len(f.Data), "sha256": HashOf(f.Data)})
	}
	return list
}

// Decision is what a change of a hosted service says about guests: nothing, that it
// is shut down, or that it opens. Opening names the number of the last decision there
// that it knew of, and is refused with Superseded once there is a later one.
type Decision struct {
	Shut  bool   `json:"shut,omitempty"`
	Open  bool   `json:"open,omitempty"`
	After uint64 `json:"after"`
}

// Superseded is the refusal of a decision that a later one overtook.
const Superseded = "SHARE_SUPERSEDED"

// Decided returns the number of the last decision at a hosted service.
func (w Workspace) Decided(ctx context.Context) (uint64, error) {
	answer, err := w.list(ctx)
	return answer.Decision, err
}

// Apply has every page of a hosted service take over what was deployed or decided.
// It returns the pages that did not say so; until they do, the change is not done,
// and the same can be asked for again.
func (w Workspace) Apply(ctx context.Context, d Decision) (pending []string, err error) {
	body, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	raw, err := w.ask(ctx, http.MethodPost, "apply", "application/json", bytes.NewReader(body), quick, 1<<20)
	if err != nil {
		return nil, err
	}
	var told struct {
		Registration uint64
		Pending      []string
	}
	if json.Unmarshal(raw, &told) != nil || told.Pending == nil || told.Registration != w.Registration {
		return nil, ErrUnreachable
	}
	return told.Pending, nil
}

// HashOf is a SHA-256 as the service writes it.
func HashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// publishHosted sends nothing before the service has said that it takes the page.
func (w Workspace) publishHosted(ctx context.Context, p Page, page []byte, text Text, files []File) error {
	size, err := text.Size(len(files))
	if err != nil {
		return err
	}
	there, err := w.list(ctx)
	if err != nil {
		return err
	}
	if err = there.takes(uint64(size), files); err != nil {
		return err
	}
	// A page that is there takes no file of whoever shares, and may cut one off.
	if at, err := w.stage(ctx, p, page); err != nil || at.has(page) {
		return err
	}
	for _, f := range files {
		_, err = w.ask(ctx, http.MethodPut, "pages/"+p.Remote+"/files/"+f.ID, "application/octet-stream", bytes.NewReader(f.Data), publish, 1<<20, "X-Content-SHA256", HashOf(f.Data))
		if err != nil {
			return err
		}
	}
	return w.make(ctx, p, page, "application/json", bytes.NewReader(page))
}

// encode leaves <, > and & as they are: each would be six times as long.
func encode(value any) ([]byte, error) {
	var raw bytes.Buffer
	encoder := json.NewEncoder(&raw)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(value)
	return raw.Bytes(), err
}

// hostAddress accepts https://HOST and nothing after it.
func hostAddress(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Port() != "" || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", ErrAddress
	}
	return "https://" + strings.ToLower(u.Hostname()), nil
}
