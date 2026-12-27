//go:build colabshare

package colabcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func init() {
	usages = append(usages,
		"share start PAGE [--workspace NAME] [--yes] [--json]",
		"share ls [PAGE] [--json]",
		"share address PAGE [--view] [--mcp NAME] [--json]",
		"share url PAGE ADDRESS [--json]",
		"share end PAGE ADDRESS [--json]",
		"share stop PAGE [--keep-local [--yes]] [--json]",
		"share forget PAGE [--json]",
		"share hosted deploy NAME --host HOST --worker DIR [--app-dir DIR] [--new-key] [--dry-run] [--json]",
		"share hosted access NAME",
		"share hosted home NAME",
		"share hosted close NAME [--dry-run] [--json]",
		"share hosted open NAME [--dry-run] [--json]",
		"share hosted remove NAME [--json]",
		"share workspace ls [--json]",
		"share workspace add NAME ADDRESS --key-file FILE|- [--json]",
		"share workspace remove NAME [--json]",
		"share workspace default NAME [--json]",
	)
}

// shareService runs the commands of the share service. Any other word is one of
// today's share commands.
func (c *command) shareService(ctx context.Context, args []string) (known bool, err error) {
	if len(args) == 0 {
		return false, nil
	}
	verb, args := args[0], args[1:]
	switch verb {
	case "hosted":
		return true, c.hosted(ctx, args)
	case "workspace":
		return true, c.shareWorkspace(ctx, args)
	case "ls", "list":
		return true, c.sharedPages(ctx, args)
	case "forget":
		return true, c.forgetLeft(ctx, args)
	case "start", "address", "url", "end", "stop":
		return true, c.sharePage(ctx, verb, args)
	}
	return false, nil
}

// sharing is what the serve answers about a page.
type sharing struct {
	Share    sharingView `json:"share"`
	Address  string      `json:"address"`
	URL      string      `json:"url"`
	Saved    string      `json:"saved"`
	Comments []string    `json:"comments"`
	// Unconfirmed: the page is open here, and its service did not say that the
	// sharing has ended. Earlier: such a share has ended now.
	Unconfirmed bool `json:"unconfirmed"`
	Earlier     bool `json:"earlier"`
	// Undeleted: all is home, and the service still has a copy that nobody can open.
	Undeleted bool `json:"undeleted"`
	// Busy: something is at work on the page's sharing.
	Busy bool `json:"busy"`
}

type sharingView struct {
	Shared *struct {
		Workspace string `json:"workspace"`
		Reachable bool   `json:"reachable"`
		Addresses []struct {
			ID     string `json:"id"`
			Right  string `json:"right"`
			Client string `json:"client"`
			Name   string `json:"name,omitempty"`
		} `json:"addresses"`
	} `json:"shared"`
	Workspaces []struct {
		Name    string `json:"name"`
		Address string `json:"address"`
		Default bool   `json:"default"`
		Hosted  bool   `json:"hosted"`
	} `json:"workspaces"`
	Goes *struct {
		Pictures int      `json:"pictures"`
		Files    int      `json:"files"`
		Bytes    uint64   `json:"bytes"`
		Missing  []string `json:"missing"`
		// Only with a hosted workspace: its count of the page, and its limit.
		Text       uint64 `json:"text"`
		HostedText uint64 `json:"hostedText"`
	} `json:"goes"`
	Unavailable string `json:"unavailable"`
}

// silent says that a service did not answer, and what that leaves open.
func silent(w shares.Workspace, operation string) string {
	next := unreachable
	if w.Hosted {
		next = strings.Replace(unreachableHosted, "WORKSPACE", w.Name, 1)
	}
	return fmt.Sprintf("The share service of the workspace %s, at %s, does not answer. %s%s", w.Name, w.Address, unconfirmed[operation], next)
}

func (c *command) askSharing(ctx context.Context, id, operation string, payload object) (sharing, error) {
	var out sharing
	err := c.post(ctx, serve.SharingPath, object{"version": 1, "page": id, "operation": operation, "payload": payload}, &out)
	if refused := (refusal{}); errors.As(err, &refused) && refused.code == "COLAB_SHARE_UNREACHABLE" {
		name, _ := payload["workspace"].(string)
		if w, found := c.workspaceOf(id, name); found {
			err = says(err, "%s", silent(w, operation))
		}
	}
	return out, err
}

// sharedPageID also finds a page that is deleted here, as long as an earlier
// share of it may be open, or a copy of it online.
func (c *command) sharedPageID(ctx context.Context, selector string) (string, error) {
	id, err := c.pageID(ctx, selector)
	if err != nil {
		if list, unread := shares.Read(c.root); unread == nil && len(list.Earlier(selector))+len(list.LeftOf(selector)) > 0 {
			return selector, nil
		}
	}
	return id, err
}

// earlierRefused says what to do when an earlier share of a page, which is open
// here already, could not be ended.
func (c *command) earlierRefused(id string, err error) error {
	var refused refusal
	list, unread := shares.Read(c.root)
	if unread != nil || !errors.As(err, &refused) || refused.code != "COLAB_SHARE_UNREACHABLE" && refused.code != "COLAB_SHARE_LOST" {
		return err
	}
	earlier := list.Earlier(id)
	if _, now := list.Page(id); now == nil || len(earlier) == 0 {
		return err
	}
	w, _ := c.workspaceOf(id, "")
	return says(refused, "The page is open here already, but its earlier sharing was not ended: the share service of the workspace %s, at %s, does not answer or is another one, so an old address may still show the copy there. Start that service, then run the command again. Until it says that the copy is gone, the page stays on the list. If the service is gone for good, tmt page share %s remove %s shows what may stay online, and asks.", w.Name, w.Address, map[bool]string{true: "hosted", false: "workspace"}[w.Hosted], w.Name)
}

// workspaceOf is where a page is shared, or else the named or default workspace.
func (c *command) workspaceOf(id, name string) (shares.Workspace, bool) {
	list, err := shares.Read(c.root)
	if err != nil {
		return shares.Workspace{}, false
	}
	if p, err := list.Page(id); err == nil {
		name = p.Workspace
	} else if earlier := list.Earlier(id); name == "" && len(earlier) > 0 {
		name = earlier[0].Workspace
	}
	w, err := list.Find(name)
	return w, err == nil
}

func (c *command) sharePage(ctx context.Context, verb string, args []string) error {
	var words []string
	var workspace, name string
	var yes, view, mcp, keep bool
	command := "share " + verb
	for ; len(args) > 0; args = args[1:] {
		flag, value, joined := strings.Cut(args[0], "=")
		takes := func() bool {
			if !joined && len(args) > 1 {
				value, args = args[1], args[1:]
			}
			return value != "" && !strings.HasPrefix(value, "-")
		}
		command += " " + shellWord(args[0])
		switch {
		case !strings.HasPrefix(flag, "-"):
			words = append(words, args[0])
			continue
		case flag == "--keep-local" && !joined && verb == "stop":
			keep = true
			continue
		case flag == "--yes" && !joined && (verb == "start" || verb == "stop"):
			yes = true
			continue
		case flag == "--view" && !joined && verb == "address":
			view = true
			continue
		case flag == "--workspace" && verb == "start" && workspace == "" && takes():
			workspace = value
		case flag == "--mcp" && verb == "address" && !mcp && takes():
			mcp, name = true, value
		default:
			return errInputInvalid
		}
		if !joined {
			command += " " + shellWord(value)
		}
	}
	want := 1
	if verb == "url" || verb == "end" {
		want = 2
	}
	if len(words) != want || verb == "stop" && yes && !keep {
		return errInputInvalid
	}
	if err := c.personOnly(command); err != nil {
		return err
	}
	id, err := c.sharedPageID(ctx, words[0])
	if err != nil {
		return err
	}
	var out sharing
	switch verb {
	case "start":
		return c.startSharing(ctx, id, words[0], workspace, yes)
	case "address":
		payload := object{"right": "edit", "client": "browser"}
		if view {
			payload["right"] = "view"
		}
		if mcp {
			payload["client"], payload["name"] = "mcp", name
		}
		if out, err = c.askSharing(ctx, id, "share.address", payload); err != nil {
			return err
		}
		return c.printAddress(ctx, id, out.Address, out.Share)
	case "url":
		if out, err = c.askSharing(ctx, id, "share.read", object{}); err != nil {
			return err
		}
		address, err := out.Share.address(words[1])
		if err != nil {
			return err
		}
		return c.printAddress(ctx, id, address, out.Share)
	case "end":
		if out, err = c.askSharing(ctx, id, "share.read", object{}); err != nil {
			return err
		}
		address, err := out.Share.address(words[1])
		if err != nil {
			return err
		}
		if out, err = c.askSharing(ctx, id, "share.end", object{"address": address}); err != nil {
			return err
		}
		return c.say(object{"pageId": id, "ended": address, "share": out.Share.Shared}, "Ended. Nobody can open %s any more.", address)
	}
	if keep {
		var done bool
		if out, done, err = c.keepLocal(ctx, id, words[0], yes); err != nil || !done {
			return err
		}
	} else if out, err = goOn("COLAB_SHARE_UNFINISHED", func() (sharing, error) { return c.askSharing(ctx, id, "share.stop", object{}) }); err != nil {
		return c.earlierRefused(id, err)
	}
	if keep && out.Unconfirmed {
		result, text := object{"pageId": id, "keptLocal": true, "stopped": false, "unconfirmed": true},
			"The page is open here again, with the text from before it was shared. Its share service could not be reached at its address, so it is not known whether the sharing has ended: an old address may still show the copy that is there. When the service runs there again, end the sharing with: tmt page share stop "+id
		if out.Undeleted {
			result["undeleted"] = true
			text += "\nAnother online copy of this page is not deleted yet. Nobody can open that one any more. The same command deletes it."
		}
		return c.say(result, "%s", text)
	}
	if out.Undeleted && out.Earlier {
		if out.Unconfirmed {
			return c.say(object{"pageId": id, "stopped": false, "undeleted": true, "unconfirmed": true}, "%s", notDeleted+id+notEnded+id)
		}
		return c.say(object{"pageId": id, "stopped": true, "undeleted": true}, "%s", notDeleted+id)
	}
	if out.Earlier {
		return c.say(object{"pageId": id, "stopped": true}, "The earlier sharing has ended: nobody can open its addresses any more, and the copy on the service is deleted. The page here was not changed.")
	}
	result, text := object{"pageId": id, "stopped": true}, "The page is no longer shared, and its text is here again."
	if keep && out.Saved == "" {
		result["keptLocal"], text = true, "The page is no longer shared, and is open again here."
	}
	if out.Saved != "" {
		result["saved"], text = out.Saved, "The page is no longer shared. Its text did not fit into the page here, so it is in a new page: "+out.Saved
	}
	if len(out.Comments) > 0 {
		result["comments"] = out.Comments
		text += " The comments did not fit beside the text and are in a page of their own: " + strings.Join(out.Comments, ", ")
	}
	if !keep {
		text += "\nIf blocks were deleted while it was shared, they cannot be restored here."
	}
	if out.Undeleted {
		result["undeleted"] = true
		text += "\n"
		if !keep {
			text += "Saved here. "
		}
		text += notDeleted + id
	}
	if out.Unconfirmed {
		result["unconfirmed"] = true
		text += notEnded + id
	}
	return c.say(result, "%s", text)
}

const (
	notDeleted = "The online copy is not deleted yet. Nobody can open it any more. To delete it, run: tmt page share stop "
	notEnded   = "\nAn earlier sharing of this page did not end: its service did not confirm it, so an old address may still show the copy there. When that service runs, end it with: tmt page share stop "
)

// keepLocal gives up the shared text of a page whose service is gone. It is not
// done when the person says no.
func (c *command) keepLocal(ctx context.Context, id, selector string, yes bool) (out sharing, done bool, err error) {
	out, err = c.askSharing(ctx, id, "share.stop", object{"keepLocal": true, "confirmed": yes})
	if refused := (refusal{}); !yes && errors.As(err, &refused) && refused.code == errConfirm.Error() {
		const what = "The share service does not answer, or does not have this page. If it is only stopped, start it first and run tmt page share stop PAGE, which brings the text back. Going on gives up all that was written since the page was shared: the page here opens again with the text from before. If that service comes back, the old addresses may still open what it has."
		if c.ask == nil {
			return out, false, says(errConfirm, "Nothing was changed yet. %s To go on, run: tmt page share stop %s --keep-local --yes", what, shellWord(selector))
		}
		if yes, err = c.ask(what + " Give it up? [y/N] "); err != nil {
			return out, false, err
		}
		if !yes {
			_, err = fmt.Fprintln(c.out, "Nothing was changed.")
			return out, false, err
		}
		out, err = c.askSharing(ctx, id, "share.stop", object{"keepLocal": true, "confirmed": true})
	}
	return out, err == nil, err
}

// address finds one address of the page by its ID, or by the start of it.
func (v sharingView) address(selector string) (string, error) {
	var found []string
	if v.Shared != nil && len(selector) >= 8 {
		for _, a := range v.Shared.Addresses {
			if strings.HasPrefix(a.ID, selector) {
				found = append(found, a.ID)
			}
		}
	}
	if len(found) != 1 {
		return "", errors.New("COLAB_SHARE_ADDRESS_UNKNOWN")
	}
	return found[0], nil
}

func (c *command) say(value object, format string, args ...any) error {
	if c.json {
		return c.print(value)
	}
	_, err := fmt.Fprintf(c.out, format+"\n", args...)
	return err
}

// startSharing says what goes out and where before anything does.
func (c *command) startSharing(ctx context.Context, id, selector, workspace string, yes bool) error {
	out, err := c.askSharing(ctx, id, "share.read", object{})
	if err != nil {
		return err
	}
	view := out.Share
	switch {
	case view.Shared != nil:
		return errors.New("COLAB_SHARE_EXISTS")
	case view.Unavailable == "board":
		return errors.New("COLAB_SHARE_BOARD")
	case view.Goes == nil:
		return errors.New("COLAB_SHARE_BLOCKS_ONLY")
	case len(view.Goes.Missing) > 0:
		return says(errors.New("COLAB_SHARE_FILE_MISSING"), "Nothing was shared: the page shows files that are not here: %s. Add them again or delete their blocks, then share the page.", strings.Join(view.Goes.Missing, ", "))
	}
	address, hosted := "", false
	for _, w := range view.Workspaces {
		if w.Name == workspace || workspace == "" && w.Default {
			workspace, address, hosted = w.Name, w.Address, w.Hosted
		}
	}
	if address == "" {
		return errors.New("COLAB_SHARE_WORKSPACE_UNKNOWN")
	}
	if hosted && view.Goes.Text > view.Goes.HostedText {
		return says(errors.New("COLAB_SHARE_TOO_LARGE"), "Nothing was shared, and nothing was sent: the page is %s, and the hosted workspace %s takes at most %s. Move a part of it to another page, or share it in a workspace on this computer, which takes larger ones.", size(view.Goes.Text), workspace, size(view.Goes.HostedText))
	}
	goes := fmt.Sprintf("1 page, %s, %s, %s", count(view.Goes.Pictures, "picture"), count(view.Goes.Files, "file"), size(view.Goes.Bytes))
	if hosted {
		goes += fmt.Sprintf(", %s of at most %s of text", size(view.Goes.Text), size(view.Goes.HostedText))
	}
	readers := "Everyone with the address can change it there"
	if hosted {
		readers = "Only you can open and change it there, after you sign in"
	}
	what := fmt.Sprintf("This goes to the workspace %s (%s): %s. %s, and the page here is read-only until you stop.", workspace, address, goes, readers)
	if !yes && c.ask != nil {
		if yes, err = c.ask(what + " Share it? [y/N] "); err != nil {
			return err
		}
		if !yes {
			_, err = fmt.Fprintln(c.out, "Nothing was shared.")
			return err
		}
	}
	if !yes {
		return says(errConfirm, "Nothing was shared yet. %s To share it, run: tmt page share start %s --workspace %s --yes", what, shellWord(selector), workspace)
	}
	if out, err = c.askSharing(ctx, id, "share.start", object{"workspace": workspace}); err != nil {
		return err
	}
	if !c.json {
		if _, err = fmt.Fprintf(c.out, "Shared in the workspace %s: %s.\n", workspace, goes); err != nil {
			return err
		}
	}
	if out.Share.Shared == nil || len(out.Share.Shared.Addresses) != 1 {
		return errors.New("COLAB_OUTCOME_UNKNOWN")
	}
	return c.printAddress(ctx, id, out.Share.Shared.Addresses[0].ID, out.Share)
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func size(bytes uint64) string {
	switch {
	case bytes >= 1_000_000:
		return fmt.Sprintf("%.1f MB", float64(bytes)/1e6)
	case bytes >= 1000:
		return fmt.Sprintf("%d kB", bytes/1000)
	}
	return fmt.Sprintf("%d bytes", bytes)
}

// printAddress gives the person the whole address. Whoever has it can use it.
func (c *command) printAddress(ctx context.Context, id, address string, view sharingView) error {
	out, err := c.askSharing(ctx, id, "share.copy", object{"address": address})
	if err != nil {
		return err
	}
	for _, a := range view.Shared.Addresses {
		if a.ID == address {
			value := object{"pageId": id, "workspace": view.Shared.Workspace, "address": a, "url": out.URL}
			if a.Client == shares.Person {
				return c.say(value, "%s\nOnly you can open it, by signing in as %s. The address alone opens nothing.", out.URL, a.Name)
			}
			return c.say(value, "%s\n%s in a %s; whoever has this address can use it. Its ID is %s.", out.URL, map[string]string{"edit": "View and edit", "view": "View only"}[a.Right], map[string]string{"browser": "browser", "mcp": "MCP client"}[a.Client], a.ID)
		}
	}
	return errors.New("COLAB_SHARE_ADDRESS_UNKNOWN")
}

// sharedPages lists what is shared. It shows no address that opens a page.
func (c *command) sharedPages(ctx context.Context, args []string) error {
	list, err := shares.Read(c.root)
	if err != nil {
		return err
	}
	var ids []string
	switch {
	case len(args) == 0:
		for _, p := range list.Pages {
			ids = append(ids, p.ID)
		}
		for _, p := range list.Unconfirmed {
			if !slices.Contains(ids, p.ID) {
				ids = append(ids, p.ID)
			}
		}
		for _, x := range list.Left {
			if !slices.Contains(ids, x.Page) {
				ids = append(ids, x.Page)
			}
		}
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		id, err := c.sharedPageID(ctx, args[0])
		if err != nil {
			return err
		}
		ids = []string{id}
	default:
		return errInputInvalid
	}
	rows := []object{}
	for _, id := range ids {
		undeleted, unconfirmed := false, false
		for _, p := range list.Earlier(id) {
			undeleted = undeleted || p.State == shares.AtHome
			unconfirmed = unconfirmed || p.State != shares.AtHome
		}
		left := list.LeftOf(id)
		var out sharing
		if _, err := list.Page(id); err == nil || !unconfirmed && !undeleted && len(left) == 0 { // else it may be deleted here
			if out, err = c.askSharing(ctx, id, "share.read", object{}); err != nil {
				return err
			}
		}
		row := object{"pageId": id, "share": out.Share.Shared}
		busy := out.Busy && out.Share.Shared != nil && len(out.Share.Shared.Addresses) == 0
		if busy {
			row["busy"] = true
		}
		if unconfirmed {
			row["unconfirmed"] = true
		}
		if undeleted {
			row["undeleted"] = true
		}
		if len(left) > 0 {
			row["mayBeOnline"] = left
		}
		rows = append(rows, row)
		if c.json {
			continue
		}
		if s := out.Share.Shared; s == nil {
			fmt.Fprintf(c.out, "%s  not shared\n", id)
		} else {
			state := ""
			switch {
			case busy:
				state = "  (being shared or brought back now; look again in a moment)"
			case !s.Reachable:
				state = "  (the service does not answer; it may hold more addresses open than are shown here)"
			case len(s.Addresses) == 0:
				state = "  (nobody can open it; tmt page share stop " + id + " brings the text back)"
			}
			fmt.Fprintf(c.out, "%s  %s%s\n", id, s.Workspace, state)
			for _, a := range s.Addresses {
				fmt.Fprintf(c.out, "  %s  %s  %s  %s\n", displayTitle(a.ID), a.Right, displayTitle(a.Client), displayTitle(a.Name))
			}
		}
		if undeleted {
			fmt.Fprintf(c.out, "  %s%s\n", notDeleted, id)
		}
		if unconfirmed {
			fmt.Fprintf(c.out, "  An earlier sharing may still be open: its service did not say that it ended. When the page is not shared, tmt page share stop %s ends it.\n", id)
		}
		for _, x := range left {
			fmt.Fprintf(c.out, "  May still be online: %s, %s\n    From the workspace %s, removed %s. Its service last: %s. TMT cannot close it. tmt page share forget %s clears this note.\n", named(x), x.Address, x.Workspace, x.At.Local().Format("2006-01-02 15:04"), x.Answer, id)
		}
	}
	if c.json {
		return c.print(object{"pages": rows})
	}
	if len(rows) == 0 {
		_, err = fmt.Fprintln(c.out, "No page is shared.")
	}
	return err
}

func (c *command) shareWorkspace(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errInputInvalid
	}
	verb, args := args[0], args[1:]
	switch verb {
	case "ls", "list":
		if len(args) != 0 {
			return errInputInvalid
		}
		list, err := shares.Read(c.root)
		if err != nil {
			return err
		}
		return c.printWorkspaces(list)
	case "add":
		return c.addWorkspace(ctx, args)
	case "remove", "rm", "default":
		if len(args) != 1 {
			return errInputInvalid
		}
		name := args[0]
		if verb != "default" {
			verb = "remove"
		}
		if err := c.personOnly("share workspace " + verb + " " + shellWord(name)); err != nil {
			return err
		}
		if verb == "default" {
			return c.changeWorkspaces(ctx, func(w *shares.Workspaces) error { return w.SetDefault(name) })
		}
		list, err := shares.Read(c.root)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(list.List, func(x shares.Workspace) bool { return x.Name == name })
		if i < 0 {
			return workspaceRefusal(shares.ErrUnknown)
		}
		if list.List[i].Hosted {
			return workspaceRefusal(errHostedWorkspace)
		}
		left, err := c.leaveCopies(ctx, list.List[i], func() error { return list.List[i].Reach(ctx) })
		if err != nil {
			return err
		}
		return c.changeWorkspaces(ctx, func(w *shares.Workspaces) error { return removeWorkspace(w, name, left...) })
	}
	return errInputInvalid
}

// removeWorkspace names the pages that keep a workspace here.
func removeWorkspace(w *shares.Workspaces, name string, left ...shares.Left) error {
	err := w.Remove(name, left...)
	if errors.Is(err, shares.ErrInUse) {
		return says(errors.Join(errInputInvalid, err), "The workspace was not removed: its service has these pages, or may still have a copy of them, and its key is needed to delete that: %s. While the service runs, tmt page share stop PAGE ends each. If it is gone for good, tmt page share stop PAGE --keep-local opens the page here, and then this command asks about the copy.", strings.Join(w.Uses(name), ", "))
	}
	return err
}

func (c *command) addWorkspace(ctx context.Context, args []string) error {
	var words []string
	var file string
	for len(args) > 0 {
		value, joined := strings.CutPrefix(args[0], "--key-file=")
		switch {
		case args[0] == "--key-file" && len(args) > 1:
			value, args = args[1], args[1:]
		case joined:
		case strings.HasPrefix(args[0], "-"):
			return errInputInvalid
		default:
			words, args = append(words, args[0]), args[1:]
			continue
		}
		if file != "" || value == "" {
			return errInputInvalid
		}
		file, args = value, args[1:]
	}
	if len(words) != 2 || file == "" {
		return errInputInvalid
	}
	x := shares.Workspace{Name: words[0], Address: words[1]}
	if err := c.personOnly(fmt.Sprintf("share workspace add %s %s --key-file %s", shellWord(x.Name), shellWord(x.Address), shellWord(file))); err != nil {
		return err
	}
	raw, err := serve.ReadLinkSeed(c.stdin, file)
	if err != nil {
		return says(errInputInvalid, "The workspace was not added: its key could not be read. --key-file takes a file that only you can read (mode 0600), or - for standard input.")
	}
	defer clear(raw)
	x.Key = strings.TrimRight(string(raw), "\r\n")
	return c.changeWorkspaces(ctx, func(w *shares.Workspaces) error { return w.Add(x) })
}

func (c *command) changeWorkspaces(ctx context.Context, change func(*shares.Workspaces) error) error {
	list, err := shares.Change(ctx, c.root, change)
	if err != nil {
		return workspaceRefusal(err)
	}
	return c.printWorkspaces(list)
}

// printWorkspaces never shows a key.
func (c *command) printWorkspaces(list shares.Workspaces) error {
	rows := []object{}
	for _, w := range list.List {
		rows = append(rows, object{"name": w.Name, "address": w.Address, "default": w.Name == list.Default})
		if w.Hosted {
			rows[len(rows)-1]["hosted"], rows[len(rows)-1]["state"] = true, hostedState(w)
		}
	}
	if c.json {
		return c.print(object{"workspaces": rows})
	}
	if len(rows) == 0 {
		_, err := fmt.Fprintln(c.out, "There are no share workspaces yet. Add one with tmt page share workspace add NAME ADDRESS --key-file FILE.")
		return err
	}
	for _, row := range rows {
		mark := ""
		if row["default"] == true {
			mark = "  (default)"
		}
		if state, _ := row["state"].(string); state != "" {
			mark += "  (hosted, " + state + ")"
		}
		if _, err := fmt.Fprintf(c.out, "%s  %s%s\n", row["name"], row["address"], mark); err != nil {
			return err
		}
	}
	if list.Default == "" {
		_, err := fmt.Fprintln(c.out, "None of them is the default. Choose one with tmt page share workspace default NAME.")
		return err
	}
	return nil
}

func workspaceRefusal(err error) error {
	for cause, text := range map[error]string{
		errHostedWorkspace: "The workspace was not removed: it runs at Cloudflare, and without its key here nobody could take its pages home. tmt page share hosted remove NAME says how to delete the service, and then forgets the workspace.",
		shares.ErrName:     "The workspace was not added: its name takes 1 to 40 lowercase letters, digits and hyphens.",
		shares.ErrAddress:  "The workspace was not added: for now a share service runs on this computer only. Give its address with the port, such as http://127.0.0.1:7420.",
		shares.ErrKey:      "The workspace was not added: this is not the owner key of a share service. Use the key file that the service made at its first start.",
		shares.ErrTaken:    "The workspace was not added: another one has this name. Choose another name, or remove that one first.",
		shares.ErrUnknown:  "There is no share workspace with this name, so nothing was changed. tmt page share workspace ls lists them.",
	} {
		if errors.Is(err, cause) {
			return says(errInputInvalid, "%s", text)
		}
	}
	return err
}

// personOnly refuses everybody but a person at this computer. command is what
// an agent shows them.
func (c *command) personOnly(command string) error {
	isPerson := c.person
	if isPerson == nil {
		isPerson = c.callerIsPerson
	}
	if isPerson() {
		return nil
	}
	return &humanRequired{command}
}

// callerIsPerson asks Core who runs this command. Doubt is no person.
func (c *command) callerIsPerson() bool {
	out, failure := invoke.Run(invoke.Request{Program: c.core, Args: []string{"whoami", "--json"}, Deadline: time.Now().Add(5 * time.Second), MaxStreamBytes: 64 << 10}, c.stop.Load)
	var caller struct{ CallerKind string }
	return failure == nil && json.Unmarshal(out.Stdout, &caller) == nil && caller.CallerKind == "human"
}

// shellWord is a word as a person can paste it.
func shellWord(word string) string {
	if word != "" && !strings.ContainsFunc(word, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:@", r))
	}) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
