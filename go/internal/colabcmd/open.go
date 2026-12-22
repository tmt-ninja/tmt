package colabcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// Keep tombstones in the match set so an old short link cannot silently
// select another page when their prefixes collide. A work number names its
// page exactly; two pages holding one number are refused, never chosen.
func resolvePage(catalog *colabstore.Catalog, selector string) (string, error) {
	var found colabstore.PageID
	for _, p := range catalog.All {
		if named(p, selector) {
			if found.ID != "" {
				return "", errors.New("COLAB_PAGE_AMBIGUOUS")
			}
			found = p
		}
	}
	if found.ID == "" {
		return "", errors.New("COLAB_PAGE_NOT_FOUND")
	}
	if found.Deleted {
		return "", errors.New("COLAB_PAGE_DELETED")
	}
	return found.ID, nil
}

// deletedPage is the one deleted page a selector names.
func deletedPage(catalog *colabstore.Catalog, selector string) string {
	for _, p := range catalog.All {
		if p.Deleted && named(p, selector) {
			return p.ID
		}
	}
	return ""
}

// named reports whether a selector names a page: by its work number, or by
// a page ID prefix of at least eight characters.
func named(p colabstore.PageID, selector string) bool {
	if number := colabstore.WorkNumber(selector); number != "" {
		return p.WorkNumber == number
	}
	return len(selector) >= 8 && strings.HasPrefix(p.ID, selector)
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
		return errors.New("COLAB_NOT_STRUCTURED")
	}
	return linkableBlock(blocks, block)
}

func linkableBlock(blocks object, block string) error {
	entry, ok := blocks[block].(object)
	if !ok || colabschema.BlockHidden(blocks, block) || entry["type"] == "row" {
		return errors.New("COLAB_BLOCK_NOT_FOUND")
	}
	return nil
}

func (c *command) open(ctx context.Context, args []string) error {
	var operand, block string
	launch := os.Getenv("TMT_AGENT") == ""
	for len(args) > 0 {
		word := args[0]
		args = args[1:]
		switch word {
		case "--no-open", "--open":
			launch = word == "--open"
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
	path := "/colab/"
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
		id, err := resolvePage(catalog, operand)
		if err != nil {
			return err
		}
		facts["pageId"], facts["shortLink"] = id, nil
		if number := catalog.Number(id); number != "" {
			facts["workNumber"] = number
		}
		path += "p/" + catalog.ShortID(id)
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
	door := serve.CreationDoor(c.core, c.stop.Load)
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
	var stale string
	if !running {
		next = append(next, "tmt colab serve")
	} else if stale = serve.StaleServe(ctx, c.root); stale != "" {
		facts["warning"] = stale
	}
	facts["running"], facts["path"], facts["next"] = running, path, next
	if c.json {
		return c.print(facts)
	}
	if stale != "" {
		fmt.Fprintln(c.stderr, stale)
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
	return nil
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
