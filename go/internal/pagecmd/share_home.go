//go:build colabshare

package colabcmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// takesHome asks the serve for one page that another computer shared.
func takesHome(ctx context.Context, c *command, w shares.Workspace, remote string) (sharing, error) {
	return goOn("COLAB_SHARE_UNFINISHED", func() (sharing, error) {
		return c.askSharing(ctx, remote, "share.home", object{"workspace": w.Name})
	})
}

// homeHosted takes home what another computer left online, after this one took its
// place. One page that does not come keeps no other.
func (c *command) homeHosted(ctx context.Context, w shares.Workspace) error {
	if w.Takes {
		return says(errInputInvalid, "Nothing was changed: another computer still shares at https://%s. Run tmt page share hosted access %s first, which gives the service to this one.", w.Host(), w.Name)
	}
	if w.Ready() != nil || !proven(w) {
		return says(errInputInvalid, "Nothing was changed: %s is not finished. Run its tmt page share hosted deploy command first.", w.Name)
	}
	list, err := shares.Read(c.root)
	if err != nil {
		return err
	}
	pages, err := cloudflare.others(ctx, w, list)
	if err != nil {
		var refused *shares.Refused
		if errors.As(err, &refused) && refused.Code == shares.Replaced {
			return replaced(w)
		}
		return says(errors.Join(errors.New("COLAB_SHARE_UNREACHABLE"), err), "Nothing was changed: https://%s did not say which pages it has. Run the command again.", w.Host())
	}
	if len(pages) == 0 {
		return c.say(object{"workspace": w.Name, "pages": []any{}}, "No page of another computer is at https://%s.", w.Host())
	}
	names := make([]string, len(pages))
	for i, p := range pages {
		if names[i] = colabstore.DisplayTitle(p.Title); names[i] == "" {
			names[i] = p.ID
		}
	}
	what := fmt.Sprintf("Another computer left %s at https://%s:\n- %s\nEach comes home as a new page here, with its files and comments. After that it is no longer online.", count(len(pages), "page"), w.Host(), strings.Join(names, "\n- "))
	if c.ask == nil {
		return says(errConfirm, "Nothing was changed. %s\nThis asks first: run tmt page share hosted home %s in a terminal, without --json.", what, w.Name)
	}
	yes, err := c.ask(what + "\nTake them home? [y/N] ")
	if err != nil {
		return err
	}
	if !yes {
		return says(errConfirm, "Nothing was changed: the pages are still online.")
	}
	var failed error
	left, deleted := 0, 0
	untouched := true // so far every page was refused before anything was deleted
	for i, p := range pages {
		out, err := cloudflare.home(ctx, c, w, p.ID)
		line := fmt.Sprintf("%s: home, as the page %s.", names[i], out.Saved)
		if err != nil {
			failed, left = cmp.Or(failed, err), left+1
			var refused refusal
			untouched = untouched && errors.As(err, &refused)
			line = fmt.Sprintf("%s: not home yet. %s", names[i], whyNotHome(err))
		} else if len(out.Comments) > 0 {
			line += " Its comments are in a page of their own: " + strings.Join(out.Comments, ", ") + "."
		}
		if err == nil && !out.Undeleted {
			deleted++
			untouched = false
		} else if err == nil {
			untouched = false
			line += " The online copy is not deleted yet, and nobody can open it. To delete it, run: tmt page share stop " + out.Saved
		}
		if _, err = fmt.Fprintln(c.out, line); err != nil {
			return err
		}
	}
	if left > 0 {
		online := ""
		if untouched {
			online = " Nothing was deleted online."
		} else if deleted > 0 {
			online = fmt.Sprintf(" Deleted online, once it was home: %s.", count(deleted, "page"))
		}
		return says(failed, "%s not home.%s What is not home may still be open there, so people may still write in it. Run tmt page share hosted home %s again: it goes on where this ended, and makes no page twice.", isOrAre(left), online, w.Name)
	}
	_, err = fmt.Fprintln(c.out, "All are home. On the other computer the old pages stay read-only; there tmt page share stop PAGE --keep-local opens one again, with its text from before it was shared.")
	return err
}

// whyNotHome is short: the command to go on with stands once, at the end.
func whyNotHome(err error) string {
	switch err.Error() {
	case "COLAB_SHARE_UNREACHABLE":
		return "The service did not answer."
	case "COLAB_SHARE_LOST":
		return "The service does not have it any more."
	case "COLAB_SHARE_UNFINISHED":
		return "It takes longer than one run."
	case "COLAB_SHARE_NO_ROOM":
		return "There is no room for its files here."
	}
	return err.Error()
}

func isOrAre(n int) string {
	if n == 1 {
		return "1 page is"
	}
	return fmt.Sprintf("%d pages are", n)
}
