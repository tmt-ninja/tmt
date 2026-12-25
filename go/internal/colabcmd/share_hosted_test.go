//go:build colabshare

package colabcmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharehost"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
)

// standIn is Cloudflare as the commands see it: what the tool was given, and what
// the service would answer.
type standIn struct {
	t       *testing.T
	calls   []string
	texts   []string // all that left this computer or could be seen
	exists  bool
	hash    string
	closed  bool
	mode    string
	signed  bool
	breaks  string // the verb that ends with an error, after it was done
	stale   bool   // the change does not spread
	blocked bool   // Cloudflare itself refuses the requests
}

func (s *standIn) run(_ context.Context, dir string, args ...string) ([]byte, error) {
	s.calls = append(s.calls, strings.Join(args, " "))
	s.texts = append(s.texts, args...)
	fail := func(verb string) error {
		if s.breaks == verb {
			return &sharehost.Failed{Text: "the network went away"}
		}
		return nil
	}
	switch args[0] {
	case "whoami":
		if !s.signed {
			return nil, &sharehost.Failed{Text: "not authenticated"}
		}
		return nil, nil
	case "deployments":
		if s.exists {
			return nil, nil
		}
		return nil, &sharehost.Failed{Text: "This Worker does not exist on your account. [code: 10007]"}
	case "delete":
		if err := fail("delete"); err != nil {
			return nil, err
		}
		s.exists = false
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "wrangler.json"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.texts = append(s.texts, string(raw))
	var config struct {
		Name    string
		Vars    struct{ HOST, CLOSED string }
		Objects struct {
			Update struct{ Mode string } `json:"code_update_strategy"`
		} `json:"durable_objects"`
	}
	if err = json.Unmarshal(raw, &config); err != nil {
		s.t.Fatal(err)
	}
	secret, err := os.ReadFile(filepath.Join(dir, "secrets.json"))
	if withFile := strings.Contains(strings.Join(args, " "), "--secrets-file"); withFile != (err == nil) {
		s.t.Errorf("the secret's file: asked for %v, %v", withFile, err)
	}
	if args[1] == "--dry-run" {
		return []byte("Total Upload: 9900.00 KiB / gzip: 2700.00 KiB\n"), fail("check")
	}
	var given struct{ OWNER_SHA256 string }
	if err == nil {
		s.texts = append(s.texts, string(secret))
		if json.Unmarshal(secret, &given) != nil || given.OWNER_SHA256 == "" {
			s.t.Errorf("the secret's file: %s", secret)
		}
		s.hash = given.OWNER_SHA256
	}
	s.exists, s.closed, s.mode = true, config.Vars.CLOSED == "true", config.Objects.Update.Mode
	return []byte("Deployed\n  https://" + config.Vars.HOST + "\n"), fail("deploy")
}

func hostedTest(t *testing.T) (*command, *standIn, func(args ...string) (string, error)) {
	t.Helper()
	s := &standIn{t: t, signed: true}
	before := cloudflare
	t.Cleanup(func() { cloudflare = before })
	cloudflare = hosting{
		func() (sharehost.Wrangler, error) { return sharehost.Wrangler{Run: s.run}, nil },
		func(_ context.Context, w shares.Workspace) error {
			sum := sha256.Sum256([]byte(w.Key))
			switch {
			case !s.exists || s.stale || s.blocked:
				return shares.ErrUnreachable
			case hex.EncodeToString(sum[:]) != s.hash:
				return &shares.Refused{Status: 401, Code: "SHARE_KEY"}
			}
			return nil
		},
		func(context.Context, shares.Workspace) (bool, error) {
			if s.blocked {
				return false, shares.ErrUnreachable
			}
			return s.closed != s.stale, nil
		}, time.Millisecond, 0,
	}
	worker, app := t.TempDir(), t.TempDir()
	for _, name := range []string{"worker.mjs", "page.wasm", "wasm_exec.js", "build.sh"} {
		if err := os.WriteFile(filepath.Join(worker, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(app, builtApp()); err != nil {
		t.Fatal(err)
	}
	c := &command{root: t.TempDir(), person: func() bool { return true }, ask: func(string) (bool, error) { return true, nil }}
	return c, s, func(args ...string) (string, error) {
		var out bytes.Buffer
		c.out = &out
		if args[0] == "deploy" {
			args = append(args, "--worker", worker, "--app-dir", app)
		}
		args = append([]string{"share", "hosted"}, args...)
		_, err := c.shareService(t.Context(), args[1:])
		text := out.String()
		if err != nil {
			_, text = c.refusal(args, err)
		}
		s.texts = append(s.texts, text)
		return text, err
	}
}

func workspaceNow(t *testing.T, c *command) shares.Workspace {
	t.Helper()
	list, err := shares.Read(c.root)
	if err != nil {
		t.Fatal(err)
	}
	w, err := list.Find("trial")
	if err != nil {
		t.Fatal(err)
	}
	return w
}

const trialHost = "pages.example.workers.dev"

func TestAHostedServiceIsMadeShutOpenedAndDeleted(t *testing.T) {
	c, s, run := hostedTest(t)
	must := func(want string, args ...string) {
		t.Helper()
		if text, err := run(args...); err != nil || !strings.Contains(text, want) {
			t.Fatalf("%v: %v: %s", args, err, text)
		}
	}
	must("nothing was sent", "deploy", "trial", "--host", trialHost, "--dry-run")
	if list, err := shares.Read(c.root); err != nil || len(list.List) != 0 || s.exists || len(s.calls) != 1 {
		t.Fatalf("a dry run did something: %v %v %v", list, err, s.calls)
	}
	must("https://"+trialHost, "deploy", "trial", "--host", "https://"+trialHost+"/")
	first := workspaceNow(t, c)
	if first.Ready() != nil || !first.Hosted || s.mode != "deferred" || s.closed {
		t.Fatalf("made: %+v %+v", first, s)
	}
	hash := s.hash
	must("runs at", "deploy", "trial")
	if workspaceNow(t, c).Key != first.Key || s.hash != hash || strings.Contains(s.calls[len(s.calls)-1], "--secrets-file") {
		t.Fatal("an update changed the key")
	}
	must("runs at", "deploy", "trial", "--new-key")
	if now := workspaceNow(t, c); now.Key == first.Key || s.hash == hash || now.Ready() != nil {
		t.Fatal("the key is still the old one")
	}
	must("nothing was sent", "close", "trial", "--dry-run")
	must("Shut down", "close", "trial")
	if !s.closed || s.mode != "immediate" || !workspaceNow(t, c).Closed {
		t.Fatalf("shut down: %+v", s)
	}
	must("runs at", "deploy", "trial")
	if !s.closed {
		t.Fatal("an update opened a service that was shut down")
	}
	must("Open again", "open", "trial")
	if s.closed || workspaceNow(t, c).Closed {
		t.Fatal("still shut down")
	}

	key := workspaceNow(t, c).Key
	if text, err := run("remove", "trial"); err == nil || !strings.Contains(text, "asks for the name") || !s.exists {
		t.Fatalf("removed without a terminal: %v %s", err, text)
	}
	c.reads = func(question string) (string, error) { s.texts = append(s.texts, question); return "yes", nil }
	if text, err := run("remove", "trial"); err == nil || !strings.Contains(text, "not the name") || !s.exists {
		t.Fatalf("removed after another word: %v %s", err, text)
	}
	c.reads = func(string) (string, error) { return "trial", nil }
	must("no share workspaces", "remove", "trial")
	if s.exists {
		t.Fatal("the Worker is still there")
	}
	if folder, err := shares.HostedFolder(c.root, "trial"); err != nil || sharehost.Bundled(folder) {
		t.Fatalf("the program is still here: %v", err)
	}
	// The key is in no argument, configuration, secret or message.
	for _, text := range s.texts {
		if strings.Contains(text, key) || strings.Contains(text, first.Key) {
			t.Fatalf("the key is in %q", text)
		}
	}
}

func TestADeploymentGoesOnWithItsKeyAfterACut(t *testing.T) {
	c, s, run := hostedTest(t)
	s.breaks = "deploy" // it was done, and the answer was lost
	if text, err := run("deploy", "trial", "--host", trialHost); err == nil || !strings.Contains(text, "the network went away") {
		t.Fatalf("a failed deployment: %v %s", err, text)
	}
	key := workspaceNow(t, c).Key
	if !errors.Is(workspaceNow(t, c).Ready(), shares.ErrUnfinished) {
		t.Fatal("an unfinished service takes pages")
	}
	s.breaks, s.stale = "", true
	if text, err := run("deploy", "trial"); err == nil || !strings.Contains(text, "did not answer") {
		t.Fatalf("a deployment without an answer: %v %s", err, text)
	}
	s.stale = false
	if text, err := run("deploy", "trial"); err != nil {
		t.Fatalf("the second run: %v %s", err, text)
	}
	if now := workspaceNow(t, c); now.Key != key || now.Ready() != nil {
		t.Fatal("the second run made another key")
	}
	// The same with a new key: the old one stays until the service took the new one.
	s.breaks = "deploy"
	if _, err := run("deploy", "trial", "--new-key"); err == nil {
		t.Fatal("a failed change of the key")
	}
	next := workspaceNow(t, c)
	if next.Key != key || next.Next == "" || next.Ready() == nil {
		t.Fatalf("after a cut change of the key: ready %v", next.Ready())
	}
	s.breaks = ""
	if text, err := run("deploy", "trial"); err != nil {
		t.Fatalf("the change's second run: %v %s", err, text)
	}
	if now := workspaceNow(t, c); now.Key != next.Next || now.Next != "" {
		t.Fatal("the second run did not take the key of the first")
	}
}

func TestAHostedServiceRefusesInsteadOfGuessing(t *testing.T) {
	c, s, run := hostedTest(t)
	c.reads = func(string) (string, error) { return "trial", nil }
	refuse := func(want string, args ...string) {
		t.Helper()
		if text, err := run(args...); err == nil || !strings.Contains(text, want) {
			t.Errorf("%v: %v: %s", args, err, text)
		}
	}
	refuse("--host is missing", "deploy", "trial")
	refuse("NAME.SUBDOMAIN.workers.dev", "deploy", "trial", "--host", "example.com")
	s.exists = true
	refuse("has a Worker of this name already", "deploy", "trial", "--host", trialHost)
	s.exists, s.signed = false, false
	refuse(sharehost.Login, "deploy", "trial", "--host", trialHost)
	if list, err := shares.Read(c.root); err != nil || len(list.List) != 0 {
		t.Fatalf("a refused deployment left a workspace: %v %v", list, err)
	}
	s.signed = true
	if _, err := run("deploy", "trial", "--host", trialHost); err != nil {
		t.Fatal(err)
	}
	refuse("its pages stay there", "deploy", "trial", "--host", "other.example.workers.dev")
	installed := cloudflare.wrangler
	for name, set := range map[string]func(bool){
		"a change that does not spread": func(on bool) { s.stale = on },
		"Cloudflare refuses":            func(on bool) { s.blocked = on },
		"no login":                      func(on bool) { s.signed = !on },
		"no Node": func(on bool) {
			if cloudflare.wrangler = installed; on {
				cloudflare.wrangler = func() (sharehost.Wrangler, error) { return sharehost.Wrangler{}, sharehost.ErrNode }
			}
		},
	} {
		set(true)
		text, err := run("close", "trial")
		if err == nil || !strings.HasPrefix(text, "Not confirmed: guests may still reach") || !strings.Contains(text, "choose pages, then Settings, then Delete") {
			t.Errorf("%s: %v: %s", name, err, text)
		}
		set(false)
	}
	s.breaks = "delete"
	refuse("the network went away", "remove", "trial")
	s.breaks = ""
	if _, err := shares.Change(t.Context(), c.root, func(w *shares.Workspaces) error {
		w.Put(shares.Page{ID: "44444444-4444-4444-8444-444444444444", Workspace: "trial"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	refuse("44444444-4444-4444-8444-444444444444", "remove", "trial")
	if _, err := c.shareService(t.Context(), []string{"workspace", "remove", "trial"}); err == nil || !strings.Contains(err.Error(), "share hosted remove") {
		t.Errorf("a workspace with a service at Cloudflare was forgotten: %v", err)
	}
	c.person = func() bool { return false }
	for _, verb := range []string{"deploy", "close", "open", "remove"} {
		refuse("Only a person can do this", verb, "trial")
	}
	if !s.exists {
		t.Fatal("a refused command deleted the Worker")
	}
}

func TestAnUnconfirmedEndSaysWhatStaysOpen(t *testing.T) {
	for operation, want := range map[string]string{"share.end": "it may still open", "share.stop": "addresses may still open. The page stays read-only here."} {
		here, there := silent(shares.Workspace{Name: "home"}, operation), silent(shares.Workspace{Name: "trial", Hosted: true}, operation)
		if !strings.Contains(here, want) || !strings.Contains(here, "Start the service") || !strings.Contains(there, want) || !strings.Contains(there, "after midnight UTC") || strings.Contains(there, "Start the service") {
			t.Errorf("%s:\n%s\n%s", operation, here, there)
		}
	}
}

func TestTheToolIsFetchedOnlyAfterAYes(t *testing.T) {
	c, s, run := hostedTest(t)
	asked := ""
	c.ask = func(question string) (bool, error) { asked = question; return false, nil }
	if _, err := run("deploy", "trial", "--host", trialHost, "--dry-run"); err == nil || len(s.calls) != 0 {
		t.Fatalf("it ran after a no: %v %v", err, s.calls)
	}
	if !strings.Contains(asked, "wrangler, version "+sharehost.Version) || !strings.Contains(asked, "npx") {
		t.Fatalf("the question: %s", asked)
	}
	c.ask = func(string) (bool, error) { return true, nil }
	if _, err := run("deploy", "trial", "--host", trialHost, "--dry-run"); err != nil {
		t.Fatal(err)
	}
	c.ask = func(string) (bool, error) { t.Error("asked again"); return false, nil }
	if _, err := run("deploy", "trial", "--host", trialHost, "--dry-run"); err != nil {
		t.Fatal(err)
	}
}
