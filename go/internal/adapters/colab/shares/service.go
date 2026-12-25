package shares

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// ErrUnreachable reports a service that did not answer. Whether it did what was
// asked is not known; everything here can be asked again.
var ErrUnreachable = errors.New("the share service does not answer")

// Refused is a service's refusal. Nothing was done.
type Refused struct {
	Status int
	Code   string
}

func (e *Refused) Error() string { return "the share service refused: " + e.Code }

const (
	quick     = 20 * time.Second
	publish   = 5 * time.Minute
	pageBytes = 64 << 20  // the list of pages
	homeBytes = 256 << 20 // a page with its comments, as JSON
)

// Text is a page of blocks.
type Text struct {
	Title  string         `json:"title"`
	Icon   any            `json:"icon,omitempty"`
	Blocks map[string]any `json:"blocks"`
}

// File is a file that a block shows.
type File struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Bytes uint64 `json:"bytes"`
	Data  []byte `json:"-"`
}

// Home is a shared page as the service gives it back.
type Home struct {
	Meta struct {
		Title string `json:"title"`
		Icon  any    `json:"icon"`
	} `json:"meta"`
	Blocks  map[string]any  `json:"blocks"`
	Threads json.RawMessage `json:"threads"`
	Files   []File          `json:"files"`
}

// client speaks to this computer only: no proxy, and it follows nobody elsewhere
// with the key.
var client = &http.Client{
	Transport:     &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (w Workspace) ask(ctx context.Context, method, path, kind string, body io.Reader, within time.Duration, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, w.Address+"/owner/"+path, body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+w.Key)
	if kind != "" {
		r.Header.Set("Content-Type", kind)
	}
	reply, err := client.Do(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer reply.Body.Close()
	data, err := io.ReadAll(io.LimitReader(reply.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.Join(ErrUnreachable, err)
	}
	if reply.StatusCode/100 != 2 {
		var refusal struct{ Code string }
		if json.Unmarshal(data, &refusal) != nil || refusal.Code == "" {
			// Something else has the port.
			return nil, fmt.Errorf("%w: status %d", ErrUnreachable, reply.StatusCode)
		}
		return nil, &Refused{reply.StatusCode, refusal.Code}
	}
	return data, nil
}

func (w Workspace) tell(ctx context.Context, method, path string, value any) error {
	var body io.Reader
	kind := ""
	if value != nil {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		body, kind = bytes.NewReader(raw), "application/json"
	}
	_, err := w.ask(ctx, method, path, kind, body, quick, 1<<20)
	return err
}

// Reach reports whether the service answers and takes the key.
func (w Workspace) Reach(ctx context.Context) error {
	_, err := w.list(ctx)
	return err
}

type listed struct {
	Page      string    `json:"page"`
	Addresses []Address `json:"addresses"` // without their secrets
}

func (w Workspace) list(ctx context.Context) ([]listed, error) {
	raw, err := w.ask(ctx, http.MethodGet, "pages", "", nil, 5*time.Second, pageBytes)
	if err != nil {
		return nil, err
	}
	var answer struct {
		Version int      `json:"version"`
		Pages   []listed `json:"pages"`
	}
	if json.Unmarshal(raw, &answer) != nil || answer.Version != 1 {
		return nil, ErrUnreachable
	}
	return answer.Pages, nil
}

// Has reports whether the service has a page.
func (w Workspace) Has(ctx context.Context, p Page) (bool, error) {
	pages, err := w.list(ctx)
	return slices.ContainsFunc(pages, func(x listed) bool { return x.Page == p.Remote }), err
}

// Addresses lists the addresses of a page that are open now: first those known
// here, then any other, as after the service started from a backup. Of these
// nobody has the secret, as the service keeps its hash only.
func (w Workspace) Addresses(ctx context.Context, p Page) ([]Address, error) {
	pages, err := w.list(ctx)
	if err != nil {
		return nil, err
	}
	var open []Address
	if i := slices.IndexFunc(pages, func(x listed) bool { return x.Page == p.Remote }); i >= 0 {
		open = pages[i].Addresses
	}
	has := func(list []Address) func(Address) bool {
		return func(a Address) bool { return slices.ContainsFunc(list, func(b Address) bool { return a.ID == b.ID }) }
	}
	known := slices.DeleteFunc(slices.Clone(p.Addresses), func(a Address) bool { return !has(open)(a) })
	return append(known, slices.DeleteFunc(open, has(p.Addresses))...), nil
}

func given(a Address) map[string]any {
	out := map[string]any{"id": a.ID, "hash": a.hash(), "edit": a.Edit, "kind": a.Kind}
	if a.Name != "" {
		out["name"] = a.Name
	}
	return out
}

// Publish puts a page into the service with its files and addresses, or nothing
// of it. The same page again is no error.
func (w Workspace) Publish(ctx context.Context, p Page, text Text, files []File) error {
	addresses := []any{}
	for _, a := range p.Addresses {
		addresses = append(addresses, given(a))
	}
	page := map[string]any{"title": text.Title, "blocks": text.Blocks, "addresses": addresses}
	if text.Icon != nil {
		page["icon"] = text.Icon
	}
	var raw bytes.Buffer
	encoder := json.NewEncoder(&raw)
	encoder.SetEscapeHTML(false) // <, > and & would be six times as long
	if err := encoder.Encode(page); err != nil {
		return err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormField("page")
	if err == nil {
		_, err = part.Write(raw.Bytes())
	}
	for _, f := range files {
		if err == nil {
			part, err = form.CreatePart(textproto.MIMEHeader{
				"Content-Disposition": {multipart.FileContentDisposition(f.ID, f.Name)},
				"Content-Type":        {"application/octet-stream"},
			})
		}
		if err == nil {
			_, err = part.Write(f.Data)
		}
	}
	if err = errors.Join(err, form.Close()); err != nil {
		return err
	}
	_, err = w.ask(ctx, http.MethodPost, "pages/"+p.Remote, form.FormDataContentType(), &body, publish, 1<<20)
	return err
}

// Open makes another address of a page.
func (w Workspace) Open(ctx context.Context, p Page, a Address) error {
	return w.tell(ctx, http.MethodPost, "pages/"+p.Remote+"/addresses", given(a))
}

// End ends one address. Asked again, it changes nothing.
func (w Workspace) End(ctx context.Context, address string) error {
	return w.tell(ctx, http.MethodDelete, "addresses/"+address, nil)
}

// EndAll ends every address of a page, so that nobody writes there any more.
func (w Workspace) EndAll(ctx context.Context, p Page) error {
	return w.tell(ctx, http.MethodDelete, "pages/"+p.Remote+"/addresses", nil)
}

// Fetch reads a page. Its files come without their bytes.
func (w Workspace) Fetch(ctx context.Context, p Page) (*Home, error) {
	raw, err := w.ask(ctx, http.MethodGet, "pages/"+p.Remote, "", nil, publish, homeBytes)
	if err != nil {
		return nil, err
	}
	var home Home
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err = d.Decode(&home); err != nil || home.Blocks == nil {
		return nil, errors.Join(ErrUnreachable, err)
	}
	for _, f := range home.Files {
		if !colabmodel.ValidGeneratedID(f.ID) {
			return nil, ErrUnreachable
		}
	}
	return &home, nil
}

// Download reads one file of a page.
func (w Workspace) Download(ctx context.Context, p Page, f File) ([]byte, error) {
	data, err := w.ask(ctx, http.MethodGet, "pages/"+p.Remote+"/files/"+f.ID, "", nil, publish, colabmodel.AttachmentPlaintextBytes)
	if err == nil && uint64(len(data)) != f.Bytes {
		err = fmt.Errorf("%w: a file came in part", ErrUnreachable)
	}
	return data, err
}

// Drop takes a page out of the service, also one that is out already. The service
// refuses while an address is open.
func (w Workspace) Drop(ctx context.Context, p Page) error {
	return w.tell(ctx, http.MethodDelete, "pages/"+p.Remote, nil)
}
