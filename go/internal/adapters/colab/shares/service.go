package shares

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"strconv"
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
	Until  time.Time // when it makes sense to ask again, if the service said so
}

func (e *Refused) Error() string { return "the share service refused: " + e.Code }

// Replaced is the code of a hosted service that listens to another computer.
const Replaced = "SHARE_REPLACED"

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
	// SHA256 comes from the service, in hex.
	SHA256 string `json:"sha256"`
	Data   []byte `json:"-"`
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
	// Revision is that of the text. Freeze said the same one.
	Revision uint64 `json:"revision"`
}

// client speaks to the service itself: no proxy, and it follows nobody elsewhere
// with the key.
var client = &http.Client{
	Transport:     &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (w Workspace) ask(ctx context.Context, method, path, kind string, body io.Reader, within time.Duration, limit int64, header ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, w.Address+"/owner/"+path, body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+w.Key)
	w.Access.sign(r.Header)
	if w.Hosted {
		r.Header.Set("X-Colab-Registration", strconv.FormatUint(w.Registration, 10))
	}
	if kind != "" {
		r.Header.Set("Content-Type", kind)
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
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
			if err := w.Access.answered(reply); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
			}
			// Something else has the port.
			return nil, fmt.Errorf("%w: status %d", ErrUnreachable, reply.StatusCode)
		}
		refused := &Refused{Status: reply.StatusCode, Code: refusal.Code}
		// Whoever takes a hosted service over gives it a new key.
		if w.Hosted && refused.Code == "SHARE_KEY" {
			refused.Code = Replaced
		}
		if n, err := strconv.ParseUint(reply.Header.Get("Retry-After"), 10, 32); err == nil {
			refused.Until = time.Now().Add(time.Duration(n) * time.Second)
		}
		return nil, refused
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

// listed is a page of a service. One that did not answer its own service has no
// Addresses, not even an empty list.
type listed struct {
	Page      string    `json:"page"`
	Title     string    `json:"title"`
	Addresses []Address `json:"addresses"` // without their secrets
}

// there is what a service answers first: its pages, and what else it takes.
type there struct {
	Version int      `json:"version"`
	Pages   []listed `json:"pages"`
	// Decision is the number of the last one about being open, see Decided.
	Decision uint64 `json:"decision"`
	offer
}

func (w Workspace) list(ctx context.Context) (answer there, err error) {
	raw, err := w.ask(ctx, http.MethodGet, "pages", "", nil, 5*time.Second, pageBytes)
	if err != nil {
		return there{}, err
	}
	if json.Unmarshal(raw, &answer) != nil || answer.Version != 1 {
		return there{}, ErrUnreachable
	}
	return answer, nil
}

// GuestsRefused reports whether a guest is told that the service is shut down. An open
// one tells this computer, which is no guest, to sign in. Any other answer, or none, is
// an error.
func (w Workspace) GuestsRefused(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, w.Address+"/api/guest/"+colabmodel.NewGeneratedID(), nil)
	if err != nil {
		return false, err
	}
	w.Access.sign(r.Header)
	reply, err := client.Do(r)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer reply.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(reply.Body, 4<<10))
	var refusal struct{ Code string }
	if err != nil || json.Unmarshal(raw, &refusal) != nil || refusal.Code == "" {
		return false, fmt.Errorf("%w: status %d", ErrUnreachable, reply.StatusCode)
	}
	switch {
	case reply.StatusCode == http.StatusServiceUnavailable && refusal.Code == "SHARE_CLOSED":
		return true, nil
	case reply.StatusCode == http.StatusForbidden && refusal.Code == "SIGN_IN":
		return false, nil
	}
	return false, &Refused{Status: reply.StatusCode, Code: refusal.Code}
}

// Opened asks a hosted service with its key whether it is open. ErrClosed is its own no,
// and any other error leaves it unknown.
func (w Workspace) Opened(ctx context.Context) error {
	answer, err := w.list(ctx)
	if err != nil {
		return err
	}
	switch answer.Publishing {
	case "open", "daily":
		return nil
	case "closed":
		return ErrClosed
	}
	return ErrUnreachable
}

// Has reports whether the service has a page.
func (w Workspace) Has(ctx context.Context, p Page) (bool, error) {
	answer, err := w.list(ctx)
	return slices.ContainsFunc(answer.Pages, func(x listed) bool { return x.Page == p.Remote }), err
}

// Online is a page of a service. One that does not answer now has no Title.
type Online struct{ ID, Title string }

// Others are the service's pages that this computer did not share.
func (w Workspace) Others(ctx context.Context, list Workspaces) (pages []Online, err error) {
	answer, err := w.list(ctx)
	if err != nil {
		return nil, err
	}
	for _, x := range answer.Pages {
		if !slices.ContainsFunc(slices.Concat(list.Pages, list.Unconfirmed), func(p Page) bool { return p.Remote == x.Page }) {
			pages = append(pages, Online{x.Page, x.Title})
		}
	}
	return pages, nil
}

// Addresses lists the addresses of a page that are open now: first those known
// here, then any other, as after the service started from a backup. Of these
// nobody has the secret, as the service keeps its hash only.
func (w Workspace) Addresses(ctx context.Context, p Page) ([]Address, error) {
	answer, err := w.list(ctx)
	if err != nil {
		return nil, err
	}
	var open []Address
	if i := slices.IndexFunc(answer.Pages, func(x listed) bool { return x.Page == p.Remote }); i >= 0 {
		if open = answer.Pages[i].Addresses; open == nil {
			return nil, ErrUnreachable
		}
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
	page["files"] = listing(files)
	if w.Hosted && p.By != "" {
		page["sharedBy"] = p.By
	}
	raw, err := encode(page)
	if err != nil {
		return err
	}
	if w.Hosted {
		return w.publishHosted(ctx, p, raw, text, files)
	}
	if at, err := w.stage(ctx, p, raw); err != nil || at.has(raw) {
		return err
	}
	return w.publishWhole(ctx, p, raw, files)
}

// make sends the request that makes the page, all of it or nothing. If no answer
// comes, the page says whether it is there.
func (w Workspace) make(ctx context.Context, p Page, page []byte, kind string, body io.Reader) error {
	_, err := w.ask(ctx, http.MethodPost, "pages/"+p.Remote, kind, body, publish, 1<<20)
	if errors.Is(err, ErrUnreachable) {
		if at, e := w.State(context.WithoutCancel(ctx), p); e == nil && at.has(page) {
			return nil
		}
	}
	return err
}

// Standing is how a page stands in its service.
type Standing struct {
	State    string `json:"state"`
	Receipt  string `json:"receipt"`
	Revision uint64 `json:"revision"`
}

// has reports whether this request made the page, and the page is still there.
func (at Standing) has(request []byte) bool {
	return (at.State == "live" || at.State == "frozen") && at.Receipt == HashOf(request)
}

// State asks how a page stands. One that is not there has the state none.
func (w Workspace) State(ctx context.Context, p Page) (at Standing, err error) {
	raw, err := w.ask(ctx, http.MethodGet, "pages/"+p.Remote+"/state", "", nil, quick, 1<<20)
	return standing(raw, notNow(err))
}

// stage notes the page before anything of it is sent, and tells how it stands.
func (w Workspace) stage(ctx context.Context, p Page, page []byte) (Standing, error) {
	body, err := json.Marshal(map[string]string{"receipt": HashOf(page)})
	if err != nil {
		return Standing{}, err
	}
	return standing(w.ask(ctx, http.MethodPost, "pages/"+p.Remote+"/stage", "application/json", bytes.NewReader(body), quick, 1<<20))
}

func standing(raw []byte, err error) (at Standing, _ error) {
	if err != nil {
		return at, err
	}
	if json.Unmarshal(raw, &at) != nil || at.State == "" {
		return Standing{}, ErrUnreachable
	}
	return at, nil
}

func (w Workspace) publishWhole(ctx context.Context, p Page, raw []byte, files []File) error {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormField("page")
	if err == nil {
		_, err = part.Write(raw)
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
	return w.make(ctx, p, raw, form.FormDataContentType(), &body)
}

// Open makes another address of a page.
func (w Workspace) Open(ctx context.Context, p Page, a Address) error {
	return w.tell(ctx, http.MethodPost, "pages/"+p.Remote+"/addresses", given(a))
}

// notNow treats a used-up day as no answer where a share ends or comes home:
// what was asked is not known to be done, and has to be asked again.
func notNow(err error) error {
	if refused := (*Refused)(nil); errors.As(err, &refused) && refused.Code == "SHARE_DAILY_LIMIT" {
		return fmt.Errorf("%w: its day is used up", ErrUnreachable)
	}
	return err
}

// End ends one address. Asked again, it changes nothing.
func (w Workspace) End(ctx context.Context, p Page, address string) error {
	return notNow(w.tell(ctx, http.MethodDelete, "pages/"+p.Remote+"/addresses/"+address, nil))
}

// EndAll ends every address of a page, so that nobody writes there any more.
func (w Workspace) EndAll(ctx context.Context, p Page) error {
	return notNow(w.tell(ctx, http.MethodDelete, "pages/"+p.Remote+"/addresses", nil))
}

// Fetch reads a page. Its files come without their bytes.
func (w Workspace) Fetch(ctx context.Context, p Page) (*Home, error) {
	raw, err := w.ask(ctx, http.MethodGet, "pages/"+p.Remote, "", nil, publish, homeBytes)
	if err != nil {
		return nil, notNow(err)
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
	sum := sha256.Sum256(data)
	if err == nil && (uint64(len(data)) != f.Bytes || f.SHA256 != hex.EncodeToString(sum[:])) {
		err = fmt.Errorf("%w: a file came in part or changed", ErrUnreachable)
	}
	return data, notNow(err)
}

// Freeze stops every change to a page for good, and returns its last revision.
func (w Workspace) Freeze(ctx context.Context, p Page) (uint64, error) {
	raw, err := w.ask(ctx, http.MethodPost, "pages/"+p.Remote+"/freeze", "", nil, quick, 1<<20)
	if err != nil {
		return 0, notNow(err)
	}
	var at struct{ Revision uint64 }
	if json.Unmarshal(raw, &at) != nil || at.Revision == 0 {
		return 0, ErrUnreachable
	}
	return at.Revision, nil
}

// Drop takes a page out of the service for good, also one that is out already.
// The service refuses one that is live.
func (w Workspace) Drop(ctx context.Context, p Page) error {
	return notNow(w.tell(ctx, http.MethodDelete, "pages/"+p.Remote, nil))
}

// Retire sees to it that a page which is not in the service never comes there.
// The service refuses that for one that came, whether it is frozen or not.
func (w Workspace) Retire(ctx context.Context, p Page) error {
	return notNow(w.tell(ctx, http.MethodDelete, "pages/"+p.Remote+"/stage", nil))
}
