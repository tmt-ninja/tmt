//go:build colabshare

package pagecmd

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/sharehost"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/shares"
)

var errHostedWorkspace = errors.New("the workspace is hosted")

// hosting is what the commands of a hosted service reach outside.
type hosting struct {
	wrangler func() (sharehost.Wrangler, error)
	// answers asks the service with its key, and refuses asks as a guest.
	answers func(context.Context, shares.Workspace) error
	refuses func(context.Context, shares.Workspace) (bool, error)
	// opened asks with the key whether the service is open.
	opened func(context.Context, shares.Workspace) error
	// fenced asks as a stranger, and enters as this computer, for the value of
	// the last upload.
	fenced func(context.Context, shares.Workspace) error
	enters func(ctx context.Context, w shares.Workspace, proof string) error
	// decided asks for the number of the last decision there. applies has every page
	// take over a change, and returns those that did not.
	decided func(context.Context, shares.Workspace) (uint64, error)
	applies func(context.Context, shares.Workspace, shares.Decision) ([]string, error)
	// others are the pages there that this computer did not share, and home takes
	// one of them home.
	others func(context.Context, shares.Workspace, shares.Workspaces) ([]shares.Online, error)
	home   func(ctx context.Context, c *command, w shares.Workspace, remote string) (sharing, error)
	// A new address and a new version take a while to be everywhere.
	every, within time.Duration
}

var cloudflare = hosting{sharehost.Installed, func(ctx context.Context, w shares.Workspace) error { return w.Reach(ctx) },
	func(ctx context.Context, w shares.Workspace) (bool, error) { return w.GuestsRefused(ctx) },
	func(ctx context.Context, w shares.Workspace) error { return w.Opened(ctx) },
	func(ctx context.Context, w shares.Workspace) error { return w.Fenced(ctx) }, func(ctx context.Context, w shares.Workspace, proof string) error { return w.Enters(ctx, proof) },
	func(ctx context.Context, w shares.Workspace) (uint64, error) { return w.Decided(ctx) },
	func(ctx context.Context, w shares.Workspace, d shares.Decision) ([]string, error) {
		return w.Apply(ctx, d)
	},
	func(ctx context.Context, w shares.Workspace, list shares.Workspaces) ([]shares.Online, error) {
		return w.Others(ctx, list)
	}, takesHome, 2 * time.Second, 90 * time.Second}

const hostWanted = "It is a new name below a domain that you have at Cloudflare, such as pages.example.com, for this service alone."

// byHand is what a person makes first. The order matters: the name is closed
// before it leads anywhere.
const byHand = `Make these by hand once, in Cloudflare's dashboard and in this order. TMT changes no domain, no DNS record and no rule.
1. Zero Trust, Access controls, Service credentials: a service token for this computer.
2. Zero Trust, Access controls, Applications: a self-hosted application for exactly %[1]s, not for a Worker, which would stop every live connection. Session Duration: 24 hours or less. Cookies: HttpOnly on, SameSite Lax. Managed OAuth and 401 Response for Service Auth policies stay off. Its policies: one that allows your email address alone, and one with the action Service Auth for that token alone. Change no rule for the whole domain.
3. Workers & Pages: an empty Worker with the name %[2]s. Under its Domains & Routes turn off workers.dev and the preview addresses, and add the custom domain %[1]s.
4. Manage account, Account API tokens: a token with the scope Specified Workers, there %[2]s alone, with Editor, and nothing else. An account-wide one could move every name of your domains.
Give this terminal the token without showing it: read -rs CLOUDFLARE_API_TOKEN && export CLOUDFLARE_API_TOKEN
Then the account's ID: export CLOUDFLARE_ACCOUNT_ID=ID
Then run the command again.`

const dashboard = "In Cloudflare's dashboard, under Workers & Pages, choose %s, then Settings, then Delete: that takes it off the internet at once, with every page in it."

// proven tells that Access stood before the empty Worker of w. Until then
// nothing else is put there.
func proven(w shares.Workspace) bool { return w.Access != nil && w.Access.Proven }

func siteOf(w shares.Workspace) sharehost.Site {
	site := sharehost.Site{Host: w.Host(), Closed: w.Closed, Registration: w.Number(), Door: !proven(w) && !w.Takes}
	if w.Access != nil {
		site.Team, site.Audience = w.Access.Team, w.Access.Audience
	}
	return site
}

func hostedState(w shares.Workspace) string {
	switch {
	case w.Takes:
		return "still with another computer"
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
			return says(errInputInvalid, "Nothing was made: --host is missing. "+hostWanted)
		}
		return c.deployHosted(ctx, in, shares.Workspace{Name: in.name, Address: "https://" + in.host, Hosted: true, Unmade: true, Registration: uint64(time.Now().Unix()), Key: shares.NewKey()}, true, dir)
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
	case "access":
		return c.accessHosted(ctx, w, dir)
	case "home":
		return c.homeHosted(ctx, w)
	case "remove":
		return c.removeHosted(ctx, w, list.Active(w.Name), dir)
	}
	return c.closeHosted(ctx, in, w, dir)
}

func parseHosted(args []string) (in hostedAsk, err error) {
	args = withoutJSON(args)
	if len(args) < 2 || !slices.Contains([]string{"deploy", "access", "home", "close", "open", "remove"}, args[0]) {
		return in, errInputInvalid
	}
	in.verb, args = args[0], args[1:]
	words := map[string]*string{"--host": &in.host, "--worker": &in.worker, "--app-dir": &in.app}
	for ; len(args) > 0; args = args[1:] {
		name, value, joined := strings.Cut(args[0], "=")
		to := words[name]
		switch {
		case args[0] == "--dry-run" && in.verb != "remove" && in.verb != "access" && in.verb != "home":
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
			return in, says(errInputInvalid, "Nothing was made: --host does not take this one. "+hostWanted)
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
	site := siteOf(w)
	var now sharehost.Standing
	if in.dry {
		dir += ".dry"
		defer os.RemoveAll(dir)
	} else if now, err = tool.Standing(ctx, filepath.Dir(dir), site); w.Unmade && (errors.Is(err, sharehost.ErrToken) || errors.Is(err, sharehost.ErrMissing)) {
		return says(errors.Join(errInputInvalid, err), "Nothing was put at https://%[1]s yet: %[3]v. "+byHand, site.Host, site.Worker(), err)
	} else if err != nil {
		return hostedRefusal(err)
	}
	if err = sharehost.Bundle(dir, os.DirFS(worker), app.Files()); err != nil {
		return hostedRefusal(err)
	}
	if in.dry {
		var sizes [2]string
		for i := range sizes {
			site.Door = i == 0
			if sizes[i], err = tool.Check(ctx, dir, site, sharehost.Secrets(shares.NewKey(), &sharehost.Entrants{Person: "person@example.com"})); err != nil {
				return hostedRefusal(err)
			}
		}
		return c.say(object{"workspace": w.Name, "host": site.Host, "worker": site.Worker(), "door": sizes[0], "upload": sizes[1], "sent": false},
			"Checked, and nothing was sent or made.\nStep 1 would put an empty program into your Worker %s, for https://%s, with %s. It answers nobody.\nStep 2 would put the share service in its place, with %s, and only after that was proven.\nNo domain, DNS record or rule changes. Logs, traces, and the workers.dev, version and preview addresses are off. Only this computer gets the key for it.\n%s", site.Worker(), site.Host, sizes[0], sizes[1], spendingLimits)
	}
	if w.Takes || fresh && now.Served || !holds(w, now) {
		return c.takeOver(ctx, w, now, fresh)
	}
	if w.Unmade {
		if err = c.spending(site); err != nil {
			return err
		}
	}
	if site.Door {
		return c.doorHosted(ctx, tool, w, fresh, dir)
	}
	// Our program goes only where a stranger is turned away before it.
	if err = c.until(ctx, func() error { return cloudflare.fenced(ctx, w) }); err != nil {
		return says(errors.Join(errInputInvalid, err), "Nothing was put there: it was not confirmed that Cloudflare Access turns strangers away at https://%s. Look at the application in Cloudflare's dashboard, under Zero Trust, Access controls. Then run tmt page share hosted access %s. (%v)", site.Host, w.Name, err)
	}
	// The key is kept before Cloudflare knows it: cut off here, the next run goes
	// on with the same one.
	key := ""
	if _, err = shares.Change(ctx, c.root, func(list *shares.Workspaces) error {
		return list.Hosting(w.Name, func(x *shares.Workspace) {
			defer func() { site.Registration = x.Number() }()
			if x.Unmade {
				key = x.Key
			} else if in.newKey && x.Next == "" {
				x.Next = shares.NewKey()
				x.Raise(time.Now(), now.Registration)
			}
			if x.Next != "" {
				key = x.Next
			}
		})
	}); err != nil {
		return workspaceRefusal(err)
	}
	if err = tool.Deploy(ctx, dir, site, sharehost.Secrets(key, nil)); err != nil {
		return hostedRefusal(err)
	}
	if key != "" {
		w.Key = key
	}
	w.Registration = site.Registration
	if err = c.until(ctx, func() error { return cloudflare.answers(ctx, w) }); err != nil {
		return says(errors.Join(errHostedUnconfirmed, err), "Cloudflare took the Worker, but it did not answer at https://%s yet, so no page can be shared there. Run the same command again in a few minutes: it goes on from there.", site.Host)
	}
	if _, err = shares.Change(ctx, c.root, func(list *shares.Workspaces) error {
		return list.Hosting(w.Name, func(x *shares.Workspace) {
			x.Key, x.Next, x.Unmade = w.Key, "", false
			x.Took(w.Registration)
		})
	}); err != nil {
		return err
	}
	if err = c.applied(ctx, w, shares.Decision{}); err != nil {
		return err
	}
	return c.say(object{"workspace": w.Name, "host": site.Host, "state": hostedState(shares.Workspace{Closed: w.Closed})},
		"The share service runs at https://%s and took its key, which is kept on this computer only. Share a page there with tmt page share start PAGE --workspace %s. In an emergency, tmt page share hosted close %s shuts it down.", site.Host, w.Name, w.Name)
}

// holds tells that the service listens to w, or that there is none. A change that
// was cut off here may have reached it, also after a later one: whoever takes the
// service over has a higher number.
func holds(w shares.Workspace, now sharehost.Standing) bool {
	return !now.Served || now.Registration <= w.Registration || now.Registration == w.Raised
}

// takeOver asks before this computer takes the place of another one. Nothing
// changes there before the service is given this one's key; see accessHosted.
func (c *command) takeOver(ctx context.Context, w shares.Workspace, now sharehost.Standing, fresh bool) error {
	next := func() error {
		return c.say(object{"workspace": w.Name, "host": w.Host(), "state": hostedState(shares.Workspace{Takes: true}), "next": "tmt page share hosted access " + w.Name},
			"Nothing changed at https://%[1]s yet: the other computer still shares there.\nMake a service token for this computer in Cloudflare's dashboard, under Zero Trust, Access controls, Service credentials. Add it to the application's policy with the action Service Auth, and take the other computer's out.\nThen run tmt page share hosted access %[2]s. It asks who may enter, and gives the service to this computer.", w.Host(), w.Name)
	}
	if w.Takes {
		return next()
	}
	if c.ask == nil {
		return says(errConfirm, "Nothing was changed: another computer shares at https://%s. This asks whether this one takes its place. Run the command in a terminal, without --json.", w.Host())
	}
	yes, err := c.ask(fmt.Sprintf("Another computer shares at https://%s. What runs there was put there at %s.\nIf this computer takes its place, the other one can share, change and take back nothing there any more. The pages stay online and keep their addresses. On the other computer they stay read-only.\nIf it still works, take its pages home there first. If not, this one can do it afterwards, as new pages. Take its place? [y/N] ", w.Host(), now.Since))
	if err != nil {
		return err
	}
	if !yes {
		return says(errConfirm, "Nothing was changed: the other computer still shares at https://%s.", w.Host())
	}
	w.Key, w.Next, w.Unmade, w.Takes, w.Access = shares.NewKey(), "", true, true, nil
	w.Closed, w.Registration, w.Raised = now.Closed, now.Registration, 0
	if _, err = shares.Change(ctx, c.root, func(list *shares.Workspaces) error {
		if fresh {
			return list.Add(w)
		}
		return list.Hosting(w.Name, func(x *shares.Workspace) { *x = w })
	}); err != nil {
		return workspaceRefusal(err)
	}
	return next()
}

// replaced is the refusal of whatever another computer decides now.
func replaced(w shares.Workspace) error {
	return says(errInputInvalid, "Nothing was changed: another computer shares at https://%s now. Do it there, or run the tmt page share hosted deploy command of %s here, which asks whether this computer takes its place. To shut it down without either, sign in at https://%[1]s and choose Close everything.", w.Host(), w.Name)
}

const spendingLimits = "On a paid Workers plan, nothing stops the cost at the end of what the plan includes. Set two spending limits first, one for Workers and one for Durable Objects: in Cloudflare's dashboard under Billing, Spend Management. Each counts for the whole account. The service keeps its own daily limits on any plan."

// spending asks before anything is put there, until the service was made.
func (c *command) spending(site sharehost.Site) error {
	what := "the share service"
	if site.Door {
		what = "an empty program"
	}
	if c.ask == nil {
		return says(errConfirm, "Nothing was put at https://%s: this asks about the spending limits first. Run the command in a terminal, without --json.", site.Host)
	}
	yes, err := c.ask(fmt.Sprintf("This puts %s into your Worker for https://%s.\n%s\nTMT cannot see whether they are set. Are both on, or is the account on the Free plan? [y/N] ", what, site.Host, spendingLimits))
	if err == nil && !yes {
		err = says(errConfirm, "Nothing was put at https://%s. Set both spending limits, then run the command again.", site.Host)
	}
	return err
}

// doorHosted makes sure that nothing of ours or of a template answers there.
func (c *command) doorHosted(ctx context.Context, tool sharehost.Wrangler, w shares.Workspace, fresh bool, dir string) error {
	if fresh {
		if _, err := shares.Change(ctx, c.root, func(list *shares.Workspaces) error { return list.Add(w) }); err != nil {
			return workspaceRefusal(err)
		}
	}
	if err := tool.Deploy(ctx, dir, siteOf(w), nil); err != nil {
		return hostedRefusal(err)
	}
	return c.say(object{"workspace": w.Name, "host": w.Host(), "state": "empty", "next": "tmt page share hosted access " + w.Name},
		"Step 1 of 2 is done: the Worker for https://%[1]s is empty. It has no page and answers nobody.\nNow run tmt page share hosted access %[2]s. It asks who may enter, and proves that the name leads to this Worker, that strangers are turned away and that a live connection gets through. Nothing else is put there before that.", w.Host(), w.Name)
}

// accessHosted takes in who may enter, puts it there and proves it. Before the
// first proof it is the empty Worker that is asked.
func (c *command) accessHosted(ctx context.Context, w shares.Workspace, dir string) error {
	if proven(w) && w.Ready() != nil {
		return says(errInputInvalid, "Nothing was changed: the deployment of %s is not finished. Run its tmt page share hosted deploy command again first.", w.Name)
	}
	if !sharehost.Bundled(dir) {
		return says(errInputInvalid, "Nothing was changed: the program of %s is not on this computer. Run its tmt page share hosted deploy command first.", w.Name)
	}
	if c.reads == nil || c.hidden == nil {
		return says(errConfirm, "Nothing was changed: this asks for a service token, which nobody but you may see. Run it in a terminal, without --json.")
	}
	next, who := shares.Access{}, sharehost.Entrants{}
	// What this computer keeps for this host, whose address never changes. The email
	// address is not kept, only its hash.
	kept := shares.Access{}
	if w.Access != nil {
		kept = *w.Access
	}
	for _, q := range []struct {
		ask    func(string) (string, error)
		text   string
		kept   *string
		wanted string
		take   func(string) bool
	}{
		{c.reads, "Your team's address, NAME.cloudflareaccess.com", &kept.Team, "the team's address", func(s string) (ok bool) { next.Team, ok = sharehost.Team(s); return ok }},
		{c.reads, "The application's Audience (AUD) tag", &kept.Audience, "an AUD tag, which has 64 characters", func(s string) bool { next.Audience = s; return sharehost.Audience(s) }},
		{c.reads, "The email address of the one person who may enter", nil, "an email address", func(s string) bool {
			hash := pagerecord.PersonHash(s)
			who.Person, next.Person = s, base64.RawURLEncoding.EncodeToString(hash[:])
			return sharehost.Person(s)
		}},
		{c.reads, "Their name, as it stands beside their comments", &kept.Name, "a name of at most 64 characters", func(s string) bool { next.Name = s; return sharepage.ValidPersonName(s) }},
		{c.reads, "This computer's service token, Client ID", &kept.Client, "a Client ID, which ends in .access", func(s string) bool { next.Client, who.Owner = s, s; return sharehost.Client(s) }},
		{c.hidden, "This computer's service token, Client Secret (it is not shown)", &kept.Secret, "a Client Secret", func(s string) bool { next.Secret = s; return len(s) >= 32 && !strings.ContainsAny(s, " \t:") }},
	} {
		// A secret belongs to its Client ID. It is named here, and never shown.
		if q.kept == &kept.Secret && next.Client != kept.Client {
			kept.Secret = ""
		}
		question, has := q.text+": ", q.kept != nil && *q.kept != ""
		if has {
			shown := *q.kept
			if q.kept == &kept.Secret {
				shown = "the one kept on this computer"
			}
			question = q.text + ". Enter keeps " + shown + ": "
		}
		typed, err := q.ask(question)
		if err != nil {
			return err
		}
		if typed == "" && has {
			typed = *q.kept
		}
		if !q.take(typed) {
			return says(errInputInvalid, "Nothing was changed: that is not %s. Run the command again.", q.wanted)
		}
	}
	tool, err := c.wrangler(dir)
	if err != nil {
		return err
	}
	now, err := tool.Standing(ctx, dir, siteOf(w))
	if err != nil {
		return hostedRefusal(err)
	}
	if !w.Takes && !holds(w, now) {
		return replaced(w)
	}
	first, key := !proven(w) && !w.Takes, ""
	next.Proven = proven(w)
	w.Access = &next
	if w.Takes {
		// The service in use is replaced only where strangers are turned away already.
		if err = c.until(ctx, func() error { return cloudflare.fenced(ctx, w) }); err != nil {
			return says(errors.Join(errInputInvalid, err), "Nothing was changed: it was not confirmed that Cloudflare Access turns strangers away at https://%s. Look at the application in Cloudflare's dashboard, under Zero Trust, Access controls, and at the team's address. Then run the command again. (%v)", w.Host(), err)
		}
		key, w.Closed = w.Key, now.Closed
		if _, err = shares.Change(ctx, c.root, func(list *shares.Workspaces) error {
			return list.Hosting(w.Name, func(x *shares.Workspace) {
				x.Closed = now.Closed
				if now.Registration != x.Raised {
					x.Registration, x.Raised = now.Registration, 0
				}
			})
		}); err != nil {
			return err
		}
	}
	if !first {
		if err = c.raise(ctx, &w, now); err != nil {
			return err
		}
	}
	site := siteOf(w)
	site.Proof = shares.NewKey()
	if err = tool.Deploy(ctx, dir, site, sharehost.Secrets(key, &who)); err != nil {
		return hostedRefusal(err)
	}
	// The service itself is known by its key.
	enters := func() error { return cloudflare.answers(ctx, w) }
	if first {
		enters = func() error { return cloudflare.enters(ctx, w, site.Proof) }
	}
	if err = c.until(ctx, func() error { return errors.Join(cloudflare.fenced(ctx, w), enters()) }); err != nil {
		why := "Cloudflare or the Worker did not answer as it should"
		switch {
		case errors.Is(err, shares.ErrOpen):
			why = "a request without a sign-in reached the Worker. The application has to be for exactly this address"
		case errors.Is(err, shares.ErrAnother):
			why = "the name does not lead to the Worker " + site.Worker() + " with what was just put there. Look at the Worker's Domains & Routes"
		case errors.Is(err, shares.ErrNoSocket):
			why = "Cloudflare lets this computer in, but no live connection, and a page cannot do without one. If the application is for the address and not for the Worker, stop here: the service cannot be closed there"
		case errors.Is(err, shares.ErrAccess):
			why = "Cloudflare did not let this computer in. Look at the policy with the action Service Auth, at the AUD tag and at the token"
		}
		return says(errors.Join(errHostedUnconfirmed, err), "Not proven at https://%s: %s. What you typed was not kept here. When it is right, run the command again. (%v)", w.Host(), why, err)
	}
	next.Proven = true
	if _, err = shares.Change(ctx, c.root, func(list *shares.Workspaces) error {
		return list.Hosting(w.Name, func(x *shares.Workspace) {
			x.Access = &next
			if !first {
				x.Took(w.Registration)
			}
			if w.Takes {
				x.Unmade, x.Takes = false, false
			}
		})
	}); err != nil {
		return err
	}
	if !first {
		if err = c.applied(ctx, w, shares.Decision{}); err != nil {
			return err
		}
		if w.Takes {
			return c.say(object{"workspace": w.Name, "host": w.Host(), "state": hostedState(shares.Workspace{Closed: w.Closed}), "next": "tmt page share hosted home " + w.Name},
				"This computer shares at https://%[1]s now, and the other one cannot any more. The pages that were online there stay as they are. Now delete the other computer's service token in Cloudflare's dashboard. Then tmt page share hosted home %[2]s takes those pages home, as new pages here.", w.Host(), w.Name)
		}
		return c.say(object{"workspace": w.Name, "host": w.Host(), "state": "closed to others"}, "Changed at https://%s: strangers are turned away, and this computer gets in with its new token.", w.Host())
	}
	return c.say(object{"workspace": w.Name, "host": w.Host(), "state": "proven", "next": "tmt page share hosted deploy " + w.Name}, `Proven at https://%[1]s: the name leads to your empty Worker, a stranger, a wrong token and a stranger's live connection are turned away, and this computer gets through, also with a live connection.
Check these yourself before you go on:
- In a private window, https://%[1]s asks for a sign-in, and another account of yours is refused.
- In the dashboard, under the Worker's Domains & Routes, only this address is on: no workers.dev, version or preview address.
- In the Worker's metrics, see whether the refused requests are counted.
Then run its tmt page share hosted deploy command again, which puts the share service there.`, w.Host())
}

// raise keeps the number of a change before Cloudflare hears of it. From here on
// w speaks with that number.
func (c *command) raise(ctx context.Context, w *shares.Workspace, now sharehost.Standing) error {
	_, err := shares.Change(ctx, c.root, func(list *shares.Workspaces) error {
		return list.Hosting(w.Name, func(x *shares.Workspace) { w.Registration = x.Raise(time.Now(), now.Registration) })
	})
	return err
}

// applied waits until every page has taken over what was deployed or decided. What a
// later decision overtook is not asked for again.
func (c *command) applied(ctx context.Context, w shares.Workspace, d shares.Decision) error {
	pending, later := 0, false
	if err := c.until(ctx, func() error {
		list, err := cloudflare.applies(ctx, w, d)
		var refused *shares.Refused
		if later = errors.As(err, &refused) && refused.Code == shares.Superseded; later {
			return nil
		}
		if pending = len(list); err == nil && pending > 0 {
			err = errHostedUnconfirmed
		}
		return err
	}); later {
		return errOvertaken
	} else if err != nil && pending > 0 {
		return says(errors.Join(errHostedUnconfirmed, err), "The change is at https://%s, but %d of its pages did not confirm it yet. Run the same command again: it asks them again.", w.Host(), pending)
	} else if err != nil {
		return says(errors.Join(errHostedUnconfirmed, err), "The change is at https://%s, but whether every page has it was not confirmed. Run the same command again. (%v)", w.Host(), err)
	}
	return nil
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

// errOvertaken: another decision about the service came after this one.
var errOvertaken = errors.New("a later decision about the service stands")

// closeHosted shuts the service down for guests, or opens it again. It says so
// only after a guest was refused by the service itself, or not any more.
func (c *command) closeHosted(ctx context.Context, in hostedAsk, w shares.Workspace, dir string) error {
	shut := in.verb == "close"
	if w.Takes {
		return replaced(w)
	}
	if !proven(w) {
		return says(errInputInvalid, "Nothing was changed: only the empty Worker is at %s, which answers nobody and has no page.", w.Host())
	}
	if !sharehost.Bundled(dir) {
		return says(errInputInvalid, "Nothing was changed: the program of %s is not on this computer. Run its tmt page share hosted deploy command first. "+dashboard, w.Name, sharehost.Site{Host: w.Host()}.Worker())
	}
	site := siteOf(w)
	site.Closed = shut
	tool, err := c.wrangler(dir)
	if errors.Is(err, sharehost.ErrNode) && !in.dry {
		return unconfirmedClose(shut, site, err)
	}
	if err != nil {
		return err
	}
	if in.dry {
		upload, err := tool.Check(ctx, dir, site, sharehost.Secrets(shares.NewKey(), nil))
		if err != nil {
			return hostedRefusal(err)
		}
		return c.say(object{"workspace": w.Name, "host": site.Host, "upload": upload, "sent": false}, "Checked, and nothing was sent or changed at https://%s.", site.Host)
	}
	now, err := tool.Standing(ctx, dir, site)
	if err != nil {
		return unconfirmedClose(shut, site, hostedRefusal(err))
	}
	if !holds(w, now) {
		return replaced(w)
	}
	decision := shares.Decision{Shut: shut, Open: !shut}
	if !shut {
		// Whatever is decided from here on stands, however long this takes. It is asked
		// once: a later answer could count what was decided since the first question.
		at := w
		at.Registration = now.Registration
		if decision.After, err = cloudflare.decided(ctx, at); err != nil {
			return says(errors.Join(errHostedUnconfirmed, err), "Nothing was changed: the service at https://%[1]s did not say whether it was closed since. Run the command again. If that does not help, run tmt page share hosted close %[2]s and then this one. (%[3]v)", site.Host, w.Name, err)
		}
	}
	if err = c.raise(ctx, &w, now); err != nil {
		return err
	}
	site.Registration = w.Registration
	// Kept first when it shuts down: a later deployment never opens it by mistake.
	if shut {
		if _, err = shares.Change(ctx, c.root, func(list *shares.Workspaces) error {
			return list.Hosting(w.Name, func(x *shares.Workspace) { x.Closed = true })
		}); err != nil {
			return err
		}
	}
	// done keeps what the service answered to, unless something later has begun here.
	done := func(opened bool) error {
		last := false
		_, err := shares.Change(ctx, c.root, func(list *shares.Workspaces) error {
			return list.Hosting(w.Name, func(x *shares.Workspace) {
				if last = x.Took(w.Registration); last && opened {
					x.Closed = false
				}
			})
		})
		if err == nil && !last {
			err = errOvertaken
		}
		return err
	}
	overtaken := func() error {
		return says(errors.Join(errInputInvalid, errOvertaken), "Not opened: https://%s was closed again while this ran, or something else changed there, and that stands. To open it, run tmt page share hosted open %s again.", site.Host, w.Name)
	}
	if err = tool.Deploy(ctx, dir, site, nil); err != nil {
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
	// Also what a person closed there opens again, and nothing else opens it.
	if err = c.applied(ctx, w, decision); err != nil && shut {
		return unconfirmedClose(shut, site, err)
	} else if errors.Is(err, errOvertaken) {
		if err = done(false); err != nil && !errors.Is(err, errOvertaken) {
			return err
		}
		return overtaken()
	} else if err != nil {
		return err
	}
	if !shut {
		if err = c.until(ctx, func() error { return cloudflare.opened(ctx, w) }); err != nil {
			return unconfirmedClose(shut, site, err)
		}
	}
	if err = done(!shut); errors.Is(err, errOvertaken) && !shut {
		return overtaken()
	} else if errors.Is(err, errOvertaken) {
		return unconfirmedClose(shut, site, err)
	} else if err != nil {
		return err
	}
	if !shut {
		return c.say(object{"workspace": w.Name, "state": "open"}, "Open again: the service at https://%s says so itself. Its pages open after a sign-in, as before.", site.Host)
	}
	return c.say(object{"workspace": w.Name, "state": "shut down"}, "Shut down: https://%s refuses every guest now, and takes no page. Its pages are still there. tmt page share stop PAGE takes one home, and tmt page share hosted open %s opens it again.", site.Host, w.Name)
}

func unconfirmedClose(shut bool, site sharehost.Site, err error) error {
	if !shut {
		return says(errors.Join(errHostedUnconfirmed, err), "It was not confirmed that the service at https://%s is open again. Run the command again. (%v)", site.Host, err)
	}
	return says(errors.Join(errHostedUnconfirmed, err), "Not confirmed: guests may still reach the pages at https://%s. Run the command again. To be sure without it: "+dashboard+" (%v)", site.Host, site.Worker(), err)
}

// removeHosted forgets a service that a person deleted: the token opens the Worker
// and cannot delete it. It always asks.
func (c *command) removeHosted(ctx context.Context, w shares.Workspace, uses []string, dir string) error {
	if len(uses) > 0 {
		return says(errInputInvalid, "Nothing was removed: these pages are shared there: %s. Take each home first with tmt page share stop PAGE.", strings.Join(uses, ", "))
	}
	if c.reads == nil {
		return says(errConfirm, "Nothing was removed. This cannot be undone, so it asks for the name of the workspace: run it in a terminal, without --json.")
	}
	site := siteOf(w)
	question := "https://%s does not answer, which does not prove that it is gone. Only if you deleted the Worker %s in Cloudflare's dashboard, this forgets the workspace and its key here, for good. Type its name, %s, to go on: "
	err := cloudflare.answers(ctx, w)
	var refused *shares.Refused
	if cut := w.Raised != 0 || w.Next != ""; !cut && (w.Takes || errors.As(err, &refused) && refused.Code == shares.Replaced) {
		question = "Another computer shares at https://%s, with the Worker %s, and nothing changes there. This forgets the workspace and its key on this computer only. Type its name, %s, to go on: "
	} else if err == nil || !errors.Is(err, shares.ErrUnreachable) || errors.Is(err, shares.ErrAccess) {
		return says(errors.Join(errInputInvalid, err), "Nothing was removed: https://%s still answers, and only you can delete it. "+dashboard+" Its name goes with it. Then delete its Access application, its service token and the API token, and run this command again.", site.Host, site.Worker())
	}
	typed, err := c.reads(fmt.Sprintf(question, site.Host, site.Worker(), w.Name))
	if err != nil {
		return err
	}
	if typed != w.Name {
		return says(errConfirm, "Nothing was removed: that is not the name.")
	}
	left, err := c.leaveCopies(ctx, w, func() error { return cloudflare.answers(ctx, w) })
	if err != nil {
		return err
	}
	list, err := shares.Change(ctx, c.root, func(list *shares.Workspaces) error { return removeWorkspace(list, w.Name, left...) })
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
		sharehost.ErrNode:       "Nothing was done: this needs Node 22.19 or later, with npx. Install it, then run the command again.",
		sharehost.ErrToken:      "Nothing was changed: this terminal has no Cloudflare token for the Worker. Give it one without showing it: read -rs CLOUDFLARE_API_TOKEN && export CLOUDFLARE_API_TOKEN. Then the account's ID: export CLOUDFLARE_ACCOUNT_ID=ID. Then run the command again.",
		sharehost.ErrMissing:    "Nothing was changed: the token finds no Worker for this service. Look in Cloudflare's dashboard whether the Worker is there and whether the token is for it, then run the command again.",
		sharehost.ErrUnreadable: "Nothing was changed: Cloudflare did not say what is in the Worker, so another computer's service may be there. Run the command again. If that does not help, look at the Worker's deployments in Cloudflare's dashboard.",
		sharehost.ErrWorker:     "Nothing was made: --worker does not name the folder of a built share Worker. Build it again.",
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
