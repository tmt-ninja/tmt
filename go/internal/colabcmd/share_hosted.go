//go:build colabshare

package colabcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharehost"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
)

var errHostedWorkspace = errors.New("the workspace is hosted")

// hosting is what the commands of a hosted service reach outside.
type hosting struct {
	wrangler func() (sharehost.Wrangler, error)
	// answers asks the service with its key, and refuses asks as a guest.
	answers func(context.Context, shares.Workspace) error
	refuses func(context.Context, shares.Workspace) (bool, error)
	// A new address and a new version take a while to be everywhere.
	every, within time.Duration
}

var cloudflare = hosting{sharehost.Installed, func(ctx context.Context, w shares.Workspace) error { return w.Reach(ctx) },
	func(ctx context.Context, w shares.Workspace) (bool, error) { return w.GuestsRefused(ctx) }, 2 * time.Second, 90 * time.Second}

const dashboard = "In Cloudflare's dashboard, under Workers & Pages, choose %s, then Settings, then Delete: that takes it off the internet at once, with every page in it."

func hostedState(w shares.Workspace) string {
	switch {
	case w.Ready() != nil:
		return "not finished"
	case w.Closed:
		return "shut down"
	}
	return "open"
}

type hostedAsk struct {
	verb, name, host, worker, app string
	newKey, dry                   bool
}

func (c *command) hosted(ctx context.Context, args []string) error {
	in, err := parseHosted(args)
	if err != nil {
		return err
	}
	line := append([]string{"share", "hosted"}, withoutJSON(args)...)
	for i := range line {
		line[i] = shellWord(line[i])
	}
	if err = c.personOnly(strings.Join(line, " ")); err != nil {
		return err
	}
	list, err := shares.Read(c.root)
	if err != nil {
		return err
	}
	dir, err := shares.HostedFolder(c.root, in.name)
	if err != nil {
		return workspaceRefusal(err)
	}
	i := slices.IndexFunc(list.List, func(w shares.Workspace) bool { return w.Name == in.name })
	switch {
	case in.verb == "deploy" && i < 0:
		if in.host == "" {
			return says(errInputInvalid, "Nothing was made: --host is missing. It is NAME.SUBDOMAIN.workers.dev, where SUBDOMAIN is the one of your Cloudflare account.")
		}
		return c.deployHosted(ctx, in, shares.Workspace{Name: in.name, Address: "https://" + in.host, Hosted: true, Unmade: true, Key: shares.NewKey()}, true, dir)
	case i < 0:
		return workspaceRefusal(shares.ErrUnknown)
	case !list.List[i].Hosted:
		return says(errInputInvalid, "Nothing was changed: the workspace %s runs on this computer. Choose another name for a hosted one.", in.name)
	}
	w := list.List[i]
	switch in.verb {
	case "deploy":
		if in.host != "" && in.host != w.Host() {
			return says(errInputInvalid, "Nothing was changed: the workspace %s is at %s, and its pages stay there. Choose another name for another host.", w.Name, w.Host())
		}
		return c.deployHosted(ctx, in, w, false, dir)
	case "remove":
		return c.removeHosted(ctx, w, list.Uses(w.Name), dir)
	}
	return c.closeHosted(ctx, in, w, dir)
}

func parseHosted(args []string) (in hostedAsk, err error) {
	args = withoutJSON(args)
	if len(args) < 2 || !slices.Contains([]string{"deploy", "close", "open", "remove"}, args[0]) {
		return in, errInputInvalid
	}
	in.verb, args = args[0], args[1:]
	words := map[string]*string{"--host": &in.host, "--worker": &in.worker, "--app-dir": &in.app}
	for ; len(args) > 0; args = args[1:] {
		name, value, joined := strings.Cut(args[0], "=")
		to := words[name]
		switch {
		case args[0] == "--dry-run" && in.verb != "remove":
			in.dry = true
		case args[0] == "--new-key" && in.verb == "deploy":
			in.newKey = true
		case to != nil && in.verb == "deploy" && *to == "":
			if !joined {
				if args = args[1:]; len(args) == 0 {
					return in, errInputInvalid
				}
				value = args[0]
			}
			if value == "" {
				return in, errInputInvalid
			}
			*to = value
		case in.name == "" && !strings.HasPrefix(args[0], "-"):
			in.name = args[0]
		default:
			return in, errInputInvalid
		}
	}
	if in.name == "" || in.verb == "deploy" && in.worker == "" {
		return in, errInputInvalid
	}
	if in.host != "" {
		if in.host, err = sharehost.Host(in.host); err != nil {
			return in, says(errInputInvalid, "Nothing was made: --host takes NAME.SUBDOMAIN.workers.dev, where SUBDOMAIN is the one of your Cloudflare account.")
		}
	}
	return in, nil
}

// wrangler asks before the tool is fetched for the first time.
func (c *command) wrangler(dir string) (w sharehost.Wrangler, err error) {
	if w, err = cloudflare.wrangler(); err != nil {
		return w, hostedRefusal(err)
	}
	known := filepath.Join(filepath.Dir(dir), "wrangler-"+sharehost.Version)
	if _, err = os.Stat(known); err == nil {
		return w, nil
	}
	if c.ask == nil {
		return w, says(errConfirm, "Nothing was done: this needs Cloudflare's tool, the npm package wrangler %s, and asks before it is fetched. Run the command in a terminal, without --json.", sharehost.Version)
	}
	yes, err := c.ask(fmt.Sprintf("This uses Cloudflare's own tool. The npm package wrangler, version %s, is fetched with Node's npx if it is not here yet. Go on? [y/N] ", sharehost.Version))
	if err != nil {
		return w, err
	}
	if !yes {
		return w, says(errConfirm, "Nothing was fetched and nothing was done.")
	}
	if err = os.MkdirAll(filepath.Dir(dir), 0700); err == nil {
		err = os.WriteFile(known, nil, 0600)
	}
	return w, err
}

func (c *command) deployHosted(ctx context.Context, in hostedAsk, w shares.Workspace, fresh bool, dir string) error {
	worker, err := filepath.Abs(in.worker)
	if err != nil {
		return err
	}
	if in.app != "" {
		if in.app, err = filepath.Abs(in.app); err != nil {
			return err
		}
	}
	app, err := serve.SelectApp(in.app, c.app)
	if err != nil || app == nil {
		return says(errInputInvalid, "Nothing was made: there is no complete browser app here. Give --app-dir the folder of a built one.")
	}
	tool, err := c.wrangler(dir)
	if err != nil {
		return err
	}
	site := sharehost.Site{Host: w.Host(), Closed: w.Closed}
	if in.dry {
		dir += ".dry"
		defer os.RemoveAll(dir)
	} else if err = tool.SignedIn(ctx, filepath.Dir(dir)); err != nil {
		return hostedRefusal(err)
	}
	if fresh && !in.dry {
		// A first deployment would silently replace a Worker of this name.
		if err = tool.Free(ctx, filepath.Dir(dir), site); err != nil {
			return hostedRefusal(err)
		}
	}
	if err = sharehost.Bundle(dir, os.DirFS(worker), app.Files()); err != nil {
		return hostedRefusal(err)
	}
	if in.dry {
		upload, err := tool.Check(ctx, dir, site, shares.NewKey())
		if err != nil {
			return hostedRefusal(err)
		}
		return c.say(object{"workspace": w.Name, "host": site.Host, "worker": site.Worker(), "upload": upload, "sent": false},
			"Checked, and nothing was sent or made. It would put the Worker %s at https://%s, with %s. Logs, traces and preview addresses are off. Only this computer gets the key for it.", site.Worker(), site.Host, upload)
	}
	// The key is kept before Cloudflare knows it: cut off here, the next run goes
	// on with the same one.
	key := ""
	if _, err = shares.Change(ctx, c.root, func(list *shares.Workspaces) error {
		if fresh {
			if err := list.Add(w); err != nil {
				return err
			}
		}
		return list.Hosting(w.Name, func(x *shares.Workspace) {
			if x.Unmade {
				key = x.Key
			} else if in.newKey && x.Next == "" {
				x.Next = shares.NewKey()
			}
			if x.Next != "" {
				key = x.Next
			}
		})
	}); err != nil {
		return workspaceRefusal(err)
	}
	if err = tool.Deploy(ctx, dir, site, key); err != nil {
		return hostedRefusal(err)
	}
	if key != "" {
		w.Key = key
	}
	if err = c.until(ctx, func() error { return cloudflare.answers(ctx, w) }); err != nil {
		return says(errors.Join(errHostedUnconfirmed, err), "Cloudflare took the Worker, but it did not answer at https://%s yet, so no page can be shared there. Run the same command again in a few minutes: it goes on from there.", site.Host)
	}
	if _, err = shares.Change(ctx, c.root, func(list *shares.Workspaces) error {
		return list.Hosting(w.Name, func(x *shares.Workspace) { x.Key, x.Next, x.Unmade = w.Key, "", false })
	}); err != nil {
		return err
	}
	return c.say(object{"workspace": w.Name, "host": site.Host, "state": hostedState(shares.Workspace{Closed: w.Closed})},
		"The share service runs at https://%s and took its key, which is kept on this computer only. Share a page there with tmt colab share start PAGE --workspace %s. In an emergency, tmt colab share hosted close %s shuts it down.", site.Host, w.Name, w.Name)
}

// until asks again while a change spreads.
func (c *command) until(ctx context.Context, done func() error) error {
	for deadline := time.Now().Add(cloudflare.within); ; {
		err := done()
		if err == nil || !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(cloudflare.every):
		}
	}
}

var errHostedUnconfirmed = errors.New("COLAB_SHARE_HOSTED_UNCONFIRMED")

// closeHosted shuts the service down for guests, or opens it again. It says so
// only after a guest was refused by the service itself, or not any more.
func (c *command) closeHosted(ctx context.Context, in hostedAsk, w shares.Workspace, dir string) error {
	shut := in.verb == "close"
	if !sharehost.Bundled(dir) {
		return says(errInputInvalid, "Nothing was changed: the program of %s is not on this computer. Run its tmt colab share hosted deploy command first. "+dashboard, w.Name, sharehost.Site{Host: w.Host()}.Worker())
	}
	// Now cuts the connections of the pages that are open.
	site := sharehost.Site{Host: w.Host(), Closed: shut, Now: true}
	tool, err := c.wrangler(dir)
	if errors.Is(err, sharehost.ErrNode) && !in.dry {
		return unconfirmedClose(shut, site, err)
	}
	if err != nil {
		return err
	}
	if in.dry {
		upload, err := tool.Check(ctx, dir, site, shares.NewKey())
		if err != nil {
			return hostedRefusal(err)
		}
		return c.say(object{"workspace": w.Name, "host": site.Host, "upload": upload, "sent": false}, "Checked, and nothing was sent or changed at https://%s.", site.Host)
	}
	if err = tool.SignedIn(ctx, dir); err != nil {
		return unconfirmedClose(shut, site, hostedRefusal(err))
	}
	// Kept first when it shuts down: a later deployment never opens it by mistake.
	keep := func() error {
		_, err := shares.Change(ctx, c.root, func(list *shares.Workspaces) error {
			return list.Hosting(w.Name, func(x *shares.Workspace) { x.Closed = shut })
		})
		return err
	}
	if shut {
		if err = keep(); err != nil {
			return err
		}
	}
	if err = tool.Deploy(ctx, dir, site, ""); err != nil {
		return unconfirmedClose(shut, site, hostedRefusal(err))
	}
	if err = c.until(ctx, func() error {
		refused, err := cloudflare.refuses(ctx, w)
		if err == nil && refused != shut {
			err = errHostedUnconfirmed
		}
		return err
	}); err != nil {
		return unconfirmedClose(shut, site, err)
	}
	if !shut {
		if err = keep(); err != nil {
			return err
		}
		return c.say(object{"workspace": w.Name, "state": "open"}, "Open again: the addresses at https://%s work as before.", site.Host)
	}
	return c.say(object{"workspace": w.Name, "state": "shut down"}, "Shut down: https://%s refuses every guest now, and takes no page. Its pages are still there. tmt colab share stop PAGE takes one home, and tmt colab share hosted open %s opens it again.", site.Host, w.Name)
}

func unconfirmedClose(shut bool, site sharehost.Site, err error) error {
	if !shut {
		return says(errors.Join(errHostedUnconfirmed, err), "It was not confirmed that the service at https://%s is open again. Run the command again. (%v)", site.Host, err)
	}
	return says(errors.Join(errHostedUnconfirmed, err), "Not confirmed: guests may still reach the pages at https://%s. Run the command again. To be sure without it: "+dashboard+" (%v)", site.Host, site.Worker(), err)
}

// removeHosted deletes the service with all in it. It always asks.
func (c *command) removeHosted(ctx context.Context, w shares.Workspace, uses []string, dir string) error {
	if len(uses) > 0 {
		return says(errInputInvalid, "Nothing was deleted: these pages are shared there, or may still be: %s. Take each home first with tmt colab share stop PAGE.", strings.Join(uses, ", "))
	}
	if c.reads == nil {
		return says(errConfirm, "Nothing was deleted. This cannot be undone, so it asks for the name of the workspace: run it in a terminal, without --json.")
	}
	site := sharehost.Site{Host: w.Host()}
	tool, err := c.wrangler(dir)
	if err != nil {
		return err
	}
	if err = tool.SignedIn(ctx, filepath.Dir(dir)); err != nil {
		return hostedRefusal(err)
	}
	typed, err := c.reads(fmt.Sprintf("This deletes the share service at https://%s with everything in it, for good. Type its name, %s, to go on: ", site.Host, w.Name))
	if err != nil {
		return err
	}
	if typed != w.Name {
		return says(errConfirm, "Nothing was deleted: that is not the name.")
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err = tool.Delete(ctx, dir, site); err != nil {
		return hostedRefusal(err)
	}
	gone := func() error {
		if err := cloudflare.answers(ctx, w); err == nil || !errors.Is(err, shares.ErrUnreachable) {
			return errors.Join(errHostedUnconfirmed, err)
		}
		return nil
	}
	if err = c.until(ctx, gone); err != nil {
		return says(err, "Not confirmed: Cloudflare said that the Worker is deleted, but https://%s still answers. The workspace and its key stay here. Run the command again in a few minutes. Otherwise: "+dashboard, site.Host, site.Worker())
	}
	list, err := shares.Change(ctx, c.root, func(list *shares.Workspaces) error { return list.Remove(w.Name) })
	if err != nil {
		return workspaceRefusal(err)
	}
	if err = os.RemoveAll(dir); err != nil {
		return err
	}
	return c.printWorkspaces(list)
}

func hostedRefusal(err error) error {
	for cause, text := range map[error]string{
		sharehost.ErrNode:      "Nothing was done: this needs Node 22.19 or later, with npx. Install it, then run the command again.",
		sharehost.ErrLogin:     "Nothing was changed: Cloudflare's tool is not signed in on this computer. Sign in with this command, then run yours again: " + sharehost.Login,
		sharehost.ErrTaken:     "Nothing was made: your Cloudflare account has a Worker of this name already, and this would replace it. Choose another name in --host.",
		sharehost.ErrWorker:    "Nothing was made: --worker does not name the folder of a built share Worker. Build it again.",
		sharehost.ErrElsewhere: "Cloudflare put the Worker at another address than --host says, so no page can be shared there. Delete it with tmt colab share hosted remove NAME, then deploy with the right --host.",
	} {
		if errors.Is(err, cause) {
			return says(errors.Join(errInputInvalid, cause), "%s", text)
		}
	}
	if failed := (*sharehost.Failed)(nil); errors.As(err, &failed) {
		return says(errHostedFailed, "Cloudflare's tool ended with an error, so this was not finished. Run the command again when its reason is gone. It said:\n%s", failed.Text)
	}
	return err
}

var errHostedFailed = errors.New("COLAB_SHARE_HOSTED_FAILED")
