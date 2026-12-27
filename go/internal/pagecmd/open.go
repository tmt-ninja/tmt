package colabcmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// A pageFinder is the store, or one read of it.
type pageFinder interface {
	NamedPages(ctx context.Context, selector string) (*colabstore.NamedPages, error)
}

type ownerPages struct{ *page.Owner }

func (o ownerPages) NamedPages(ctx context.Context, selector string) (*colabstore.NamedPages, error) {
	return o.Store.NamedPages(ctx, o.Key, selector)
}

func resolvePage(ctx context.Context, o *page.Owner, selector string) (string, error) {
	return onePage(ctx, ownerPages{o}, selector)
}

// Deleted pages stay in the match set so an old short link cannot silently
// select another page when their prefixes collide. A work number names its
// page exactly; two pages holding one number are refused, never chosen. The
// refusal of a deleted page comes with its ID.
func onePage(ctx context.Context, pages pageFinder, selector string) (string, error) {
	// Messages keep their original reference even after the public name changes.
	for _, prefix := range []string{"tmt/page/", "tmt/colab/"} {
		if raw, ok := strings.CutPrefix(selector, prefix); ok && colabstore.WorkNumber(raw) != "" {
			selector = raw
			break
		}
	}
	named, err := pages.NamedPages(ctx, selector)
	switch {
	case err != nil:
		return "", err
	case len(named.Pages) == 0:
		return "", errors.New("COLAB_PAGE_NOT_FOUND")
	case len(named.Pages) > 1:
		return "", errors.New("COLAB_PAGE_AMBIGUOUS")
	case named.Pages[0].Deleted:
		return named.Pages[0].ID, errors.New("COLAB_PAGE_DELETED")
	}
	return named.Pages[0].ID, nil
}

func serving(root string) (bool, error) {
	lock, err := colabstore.AcquireServeLock(root)
	if errors.Is(err, colabstore.ErrAlreadyServing) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, lock.Close()
}

func checkBlock(ctx context.Context, o *page.Owner, id, block string) error {
	v, err := o.Read(ctx, id)
	if err != nil {
		return err
	}
	blocks, ok := v.Content["blocks"].(object)
	if !ok {
		return errNotStructured
	}
	return linkableBlock(blocks, block)
}

func linkableBlock(blocks object, block string) error {
	entry, ok := blocks[block].(object)
	if !ok || colabschema.BlockHidden(blocks, block) || entry["type"] == "row" {
		return pageops.ErrNoBlock
	}
	return nil
}

const publicPageHome = "/page/"

// Ask the running loopback door whether it serves /page/. No user data, proxy or redirects.
func pageHome(ctx context.Context, origin string) string {
	if origin == "" {
		return publicPageHome
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, origin+publicPageHome, nil)
	if err == nil && req.URL.Scheme == "http" && req.URL.Hostname() == "127.0.0.1" {
		if res, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(req); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return publicPageHome
			}
		}
	}
	// Both generations accept the old form, including when the probe was inconclusive.
	return "/colab/"
}

// Prefer the durable work number, falling back to the unique ID prefix.
func pageAddress(home, prefix, number string) string {
	if home == "/colab/" {
		return home + "p/" + prefix
	}
	if number != "" {
		return home + number
	}
	return home + prefix
}

func (c *command) open(ctx context.Context, args []string) error {
	var operand, block string
	person := os.Getenv("TMT_AGENT") == ""
	// Over SSH the person sits at another computer, so its link is printed.
	away := person && invoke.OverSSH() && !invoke.HasDisplay()
	launch := person && !away
	for len(args) > 0 {
		word := args[0]
		args = args[1:]
		switch word {
		case "--no-open", "--open":
			launch, away = word == "--open", false
		case "--block":
			if len(args) == 0 || args[0] == "" || block != "" {
				return colabstore.ErrInvalid
			}
			block, args = args[0], args[1:]
		default:
			if operand != "" || word == "" || strings.HasPrefix(word, "-") {
				return colabstore.ErrInvalid
			}
			operand = word
		}
	}
	if block != "" && operand == "" {
		return colabstore.ErrInvalid
	}
	door := serve.CreationDoor(c.core, c.stop.Load)
	path := pageHome(ctx, door.Origin)
	facts := object{"pageId": nil, "opened": false, "link": nil, "paired": nil}
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		facts["spaceId"] = catalog.Space
		if operand == "" {
			return nil
		}
		id, err := resolvePage(ctx, o, operand)
		if err != nil {
			return err
		}
		facts["pageId"], facts["shortLink"] = id, nil
		if number := catalog.Number(id); number != "" {
			facts["workNumber"] = number
		}
		path = pageAddress(path, catalog.ShortID(id), catalog.Number(id))
		if block != "" {
			if err := checkBlock(ctx, o, id, block); err != nil {
				return err
			}
			path += "#anchor=block-" + block
		}
		return nil
	})
	if err != nil {
		return err
	}
	running, err := serving(c.root)
	if err != nil {
		return err
	}
	next := []string{}
	shown := path
	if door.Origin != "" {
		shown = door.Origin + path
		facts["link"] = shown
		if operand != "" {
			facts["shortLink"] = shown
		}
		if door.Devices != nil {
			facts["paired"] = *door.Devices > 0
		}
		if door.Devices == nil || *door.Devices == 0 {
			next = append(next, "tmt remote pair")
		}
	}
	if !running {
		next = append(next, "tmt page serve")
	}
	facts["running"], facts["path"], facts["next"] = running, path, next
	if c.json {
		return c.print(facts)
	}
	if running && launch && door.Origin != "" && block == "" {
		var warning string
		shown, warning = described(shown, serve.Launch(c.core, c.stop.Load, path))
		if warning != "" {
			fmt.Fprintln(os.Stderr, warning)
		}
	}
	if _, err := fmt.Fprintln(c.out, shown); err != nil {
		return err
	}
	for _, step := range next {
		if _, err := fmt.Fprintln(c.out, step); err != nil {
			return err
		}
	}
	if away && door.Origin != "" {
		fmt.Fprintln(os.Stderr, overSSH(door.Origin))
	}
	return nil
}

// overSSH says how the computer in front of the person reaches this link. The
// port is the same on both sides, because the link and the door name it.
func overSSH(origin string) string {
	port := origin[strings.LastIndex(origin, ":")+1:]
	return "You are logged in over SSH, so no browser was opened on this computer.\n" +
		"On the computer in front of you, run this and leave it running, with the name you log in with here as HOST:\n" +
		"  ssh -N -L " + port + ":127.0.0.1:" + port + " HOST\n" +
		"Then open the link there. A browser that is new here also needs a link from: tmt remote pair\n" +
		"To open the browser of this computer, add --open."
}

// described is the open row for a link and the warning a failed launch
// prints, in the words of Rust's open::describe.
func described(link string, launch error) (string, string) {
	if launch == nil {
		return "opened in your browser: " + link, ""
	}
	why := strings.TrimRight(strings.TrimSpace(strings.SplitN(launch.Error(), "\n", 2)[0]), ".")
	return link, "Could not open the browser. " + why + ". Open the link above yourself"
}
