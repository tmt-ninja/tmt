//go:build colabshare

package colabcmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// away tells what a service said last, and whether that leaves a person no other
// way than to leave its copies there. One that answers can still delete them.
func away(w shares.Workspace, err error) (answer string, away bool) {
	var refused *shares.Refused
	switch {
	case errors.As(err, &refused) && refused.Code == shares.Replaced:
		return "another computer shares there now", true
	case errors.As(err, &refused):
		return "it does not take this workspace's key", !w.Hosted && refused.Status == http.StatusUnauthorized
	case errors.Is(err, shares.ErrAccess):
		return "", false
	}
	return "no answer", errors.Is(err, shares.ErrUnreachable)
}

// leaveCopies asks a person about the copies that a workspace may still have,
// before it is removed. Without any it asks nothing.
func (c *command) leaveCopies(ctx context.Context, w shares.Workspace, answers func() error) (left []shares.Left, err error) {
	list, err := shares.Read(c.root)
	if err != nil || len(list.Active(w.Name)) > 0 { // Remove refuses these
		return nil, err
	}
	for _, p := range list.Unconfirmed {
		if p.Workspace == w.Name {
			left = append(left, shares.Left{Page: p.ID, Title: c.titleOf(ctx, p.ID), Workspace: w.Name, Remote: p.Remote, Address: w.Address + "/" + p.Remote})
		}
	}
	if len(left) == 0 {
		return nil, nil
	}
	check := func() error {
		answer, gone := away(w, answers())
		if !gone {
			return says(errors.Join(errInputInvalid, shares.ErrInUse), "The workspace was not removed: its service answers, so it can still delete its copies of these pages: %s. End each with tmt page share stop PAGE, then run this command again.", strings.Join(list.Uses(w.Name), ", "))
		}
		for i := range left {
			left[i].Answer, left[i].At = answer, time.Now().UTC().Truncate(time.Second)
		}
		return nil
	}
	if err = check(); err != nil {
		return nil, err
	}
	what := "The service never said that its copies of these pages are gone:\n"
	for _, x := range left {
		what += fmt.Sprintf("  %s  %s  (%s)\n", named(x), x.Address, x.Answer)
	}
	what += "They may still be online, and without the workspace TMT can no longer close them."
	if c.ask == nil {
		return nil, says(errConfirm, "Nothing was removed. %s To go on, run the command in a terminal, without --json.", what)
	}
	yes, err := c.ask(what + " tmt page share ls keeps a note of them. Remove the workspace all the same? [y/N] ")
	if err != nil {
		return nil, err
	}
	if !yes {
		return nil, says(errConfirm, "Nothing was removed.")
	}
	return left, check() // the service may have come back meanwhile
}

func named(x shares.Left) string {
	if x.Title == "" {
		return x.Page
	}
	return fmt.Sprintf("%s %q", x.Page, x.Title)
}

// titleOf is empty for a page that is deleted here.
func (c *command) titleOf(ctx context.Context, id string) (title string) {
	_ = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		v, err := o.Read(ctx, id)
		if err == nil {
			meta, _ := v.Content["meta"].(object)
			title, _ = meta["title"].(string)
		}
		return err
	})
	return colabstore.DisplayTitle(title)
}

// forgetLeft clears the note of copies that may still be online.
func (c *command) forgetLeft(ctx context.Context, args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errInputInvalid
	}
	if err := c.personOnly("share forget " + shellWord(args[0])); err != nil {
		return err
	}
	id, err := c.sharedPageID(ctx, args[0])
	if err != nil {
		return err
	}
	var cleared []shares.Left
	if _, err = shares.Change(ctx, c.root, func(w *shares.Workspaces) error {
		cleared = w.LeftOf(id)
		w.Clear(id)
		return nil
	}); err != nil {
		return err
	}
	if len(cleared) == 0 {
		return says(errInputInvalid, "Nothing was changed: there is no note of a copy of this page. tmt page share ls lists them.")
	}
	return c.say(object{"pageId": id, "cleared": cleared}, "Cleared: tmt page share ls no longer shows the copies of this page. Nothing changed online.")
}
