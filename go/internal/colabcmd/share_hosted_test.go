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
	"slices"
	"strconv"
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
	breaks  string // the verb that ends with an error, after it was done
	stale   bool   // the change does not spread
	blocked bool   // Cloudflare itself refuses the requests
	opened  error  // what the service says of itself, once it was deployed open
	door    bool   // the empty Worker is there
	vars    struct{ TEAM, AUD string }
	who     sharehost.Entrants
	fenced  error
	proof   string // of the last upload
	put     int    // how often something was uploaded
	enters  error
	// registration is the number of the computer that the service listens to.
	registration string
	// pending are the pages that did not take over a change, and shut a service
	// that a person closed there.
	pending []string
	shut    bool
	// decision is the number of the last one there, and between runs before a change
	// reaches the pages.
	decision uint64
	between  func()
	// lost runs instead of the answer with that number.
	lost func() error
	// online is what another computer left there.
	online []shares.Online
	brings func(remote string) (sharing, error)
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
	case "deployments":
		if s.exists {
			return []byte(`{"created_on":"2026-12-26T01:02:03Z","versions":[{"version_id":"v1"}]}`), nil
		}
		return nil, &sharehost.Failed{Text: "This Worker does not exist on your account. [code: 10007]"}
	case "versions":
		held := []map[string]string{{"name": "REGISTRATION", "text": s.registration}, {"name": "CLOSED", "text": strconv.FormatBool(s.closed)}}
		if s.registration == "" {
			held = held[1:]
		}
		if s.hash != "" {
			held = append(held, map[string]string{"name": "OWNER_SHA256"})
		}
		raw, _ := json.Marshal(map[string]any{"resources": map[string]any{"bindings": held}})
		return raw, nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "wrangler.json"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.texts = append(s.texts, string(raw))
	var config struct {
		Name    string
		Main    string
		Vars    struct{ HOST, CLOSED, REGISTRATION, ACCESS_TEAM, ACCESS_AUD, PROOF string }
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
	var given struct{ OWNER_SHA256, ACCESS_PERSON, ACCESS_OWNER string }
	if err == nil {
		s.texts = append(s.texts, string(secret))
		if json.Unmarshal(secret, &given) != nil || given.OWNER_SHA256+given.ACCESS_PERSON == "" {
			s.t.Errorf("the secret's file: %s", secret)
		}
		if given.OWNER_SHA256 != "" {
			s.hash = given.OWNER_SHA256
		}
		if given.ACCESS_PERSON != "" {
			s.who = sharehost.Entrants{Person: given.ACCESS_PERSON, Owner: given.ACCESS_OWNER}
		}
	}
	s.door, s.vars.TEAM, s.vars.AUD = strings.HasSuffix(config.Main, "/door.mjs"), config.Vars.ACCESS_TEAM, config.Vars.ACCESS_AUD
	s.registration = config.Vars.REGISTRATION
	s.put, s.proof = s.put+1, config.Vars.PROOF
	s.closed, s.mode = config.Vars.CLOSED == "true", config.Objects.Update.Mode
	return []byte("Deployed\n  https://" + config.Vars.HOST + "\n"), fail("deploy")
}

func hostedTest(t *testing.T) (*command, *standIn, func(args ...string) (string, error)) {
	t.Helper()
	s := &standIn{t: t, exists: true}
	t.Setenv("CLOUDFLARE_API_TOKEN", "token")
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "account")
	before := cloudflare
	t.Cleanup(func() { cloudflare = before })
	cloudflare = hosting{
		func() (sharehost.Wrangler, error) { return sharehost.Wrangler{Run: s.run}, nil },
		func(_ context.Context, w shares.Workspace) error {
			sum := sha256.Sum256([]byte(w.Key))
			switch {
			case !s.exists || s.stale || s.blocked:
				return shares.ErrUnreachable
			case s.door:
				return &shares.Refused{Status: 403, Code: "SHARE_DOOR"}
			case hex.EncodeToString(sum[:]) != s.hash:
				return &shares.Refused{Status: 401, Code: shares.Replaced}
			case strconv.FormatUint(w.Registration, 10) != s.registration:
				return &shares.Refused{Status: 409, Code: "SHARE_REPLACED"}
			}
			return nil
		},
		func(context.Context, shares.Workspace) (bool, error) {
			if s.blocked {
				return false, shares.ErrUnreachable
			}
			return s.closed != s.stale, nil
		},
		func(_ context.Context, w shares.Workspace) error {
			if strconv.FormatUint(w.Registration, 10) != s.registration {
				return &shares.Refused{Status: 409, Code: "SHARE_REPLACED"}
			}
			if s.closed || s.shut {
				return shares.ErrClosed
			}
			return s.opened
		},
		func(context.Context, shares.Workspace) error { return s.fenced },
		func(_ context.Context, w shares.Workspace, proof string) error {
			if proof == "" || proof != s.proof {
				return shares.ErrAnother
			}
			if !s.door || w.Access.Client != s.who.Owner {
				return shares.ErrUnreachable
			}
			return s.enters
		},
		func(_ context.Context, w shares.Workspace) (uint64, error) {
			if strconv.FormatUint(w.Registration, 10) != s.registration {
				return 0, &shares.Refused{Status: 409, Code: "SHARE_REPLACED"}
			}
			if s.lost != nil {
				return 0, s.lost()
			}
			return s.decision, nil
		},
		func(_ context.Context, w shares.Workspace, d shares.Decision) ([]string, error) {
			if s.between != nil {
				s.between()
			}
			if strconv.FormatUint(w.Registration, 10) != s.registration {
				return nil, &shares.Refused{Status: 409, Code: "SHARE_REPLACED"}
			}
			switch {
			case d.Shut:
				s.shut, s.decision = true, s.decision+1
			case d.Open && d.After == s.decision:
				s.shut, s.decision = len(s.pending) > 0, s.decision+1
			case d.Open && (d.After+1 != s.decision || s.shut):
				return nil, &shares.Refused{Status: 409, Code: shares.Superseded}
			}
			return s.pending, nil
		},
		func(context.Context, shares.Workspace, shares.Workspaces) ([]shares.Online, error) {
			return s.online, nil
		},
		func(_ context.Context, _ *command, _ shares.Workspace, remote string) (sharing, error) {
			return s.brings(remote)
		},
		time.Millisecond, 0,
	}
	worker, app := t.TempDir(), t.TempDir()
	for _, name := range []string{"worker.mjs", "door.mjs", "access.mjs", "page.wasm", "wasm_exec.js", "build.sh"} {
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

const trialHost = "pages.example.com"

var (
	macToken  = strings.Repeat("1", 32) + ".access"
	macSecret = "cfast_" + strings.Repeat("s", 48)
	signIn    = []string{"https://Team.cloudflareaccess.com/", strings.Repeat("a", 64), "person@example.com", "Robin", macToken, macSecret}
)

// types answers the questions in turn. Only the secret's is a hidden one.
func types(t *testing.T, c *command, answers ...string) {
	next := func(hidden bool) func(string) (string, error) {
		return func(question string) (string, error) {
			answer := answers[0]
			answers = answers[1:]
			if hidden != strings.Contains(question, "Secret (it is not shown)") {
				t.Errorf("hidden is %v: %s", hidden, question)
			}
			return answer, nil
		}
	}
	c.reads, c.hidden = next(false), next(true)
}

// made is a service that went through both steps.
func made(t *testing.T, c *command, run func(...string) (string, error)) {
	t.Helper()
	for _, args := range [][]string{{"deploy", "trial", "--host", trialHost}, {"access", "trial"}, {"deploy", "trial"}} {
		types(t, c, signIn...)
		if text, err := run(args...); err != nil {
			t.Fatalf("%v: %v %s", args, err, text)
		}
	}
	c.reads, c.hidden = nil, nil
}

func TestNothingOfOursIsThereBeforeTheAddressIsProvenClosed(t *testing.T) {
	c, s, run := hostedTest(t)
	if text, err := run("deploy", "trial", "--host", trialHost, "--dry-run"); err != nil || !strings.Contains(text, "Step 1") || !strings.Contains(text, "Step 2") || len(s.calls) != 2 {
		t.Fatalf("the dry run: %v %s %v", err, text, s.calls)
	}
	for range 2 { // again changes nothing
		if text, err := run("deploy", "trial", "--host", trialHost); err != nil || !strings.Contains(text, "Step 1 of 2") || !s.door || s.hash != "" {
			t.Fatalf("the first step: %v %s %+v", err, text, s)
		}
	}
	if !errors.Is(workspaceNow(t, c).Ready(), shares.ErrUnfinished) {
		t.Fatal("the empty Worker takes pages")
	}
	if text, err := run("access", "trial"); err == nil || !strings.Contains(text, "Run it in a terminal") {
		t.Fatalf("without a terminal: %v %s", err, text)
	}
	for i := range signIn {
		wrong := slices.Clone(signIn)
		wrong[i] = "x y"
		if i == 3 {
			wrong[i] = " Robin"
		}
		types(t, c, wrong...)
		before := len(s.calls)
		if text, err := run("access", "trial"); err == nil || !strings.HasPrefix(text, "Nothing was changed") || strings.Contains(text, wrong[i]) || len(s.calls) != before {
			t.Errorf("answer %d: %v %s", i, err, text)
		}
	}
	for cause, want := range map[error]string{shares.ErrOpen: "without a sign-in reached", shares.ErrAnother: "does not lead to the Worker tmt-pages-example-com", shares.ErrNoSocket: "stop here", shares.ErrAccess: "did not let this computer in", shares.ErrUnreachable: "did not answer"} {
		if s.fenced, s.enters = nil, cause; cause == shares.ErrOpen {
			s.fenced, s.enters = cause, nil
		}
		types(t, c, signIn...)
		if text, err := run("access", "trial"); err == nil || !strings.HasPrefix(text, "Not proven") || !strings.Contains(text, want) {
			t.Errorf("%v: %v %s", cause, err, text)
		}
		if text, err := run("deploy", "trial"); err != nil || !s.door || !strings.Contains(text, "Step 1 of 2") || workspaceNow(t, c).Access != nil {
			t.Fatalf("after %v: %v %s", cause, err, text)
		}
	}
	s.fenced, s.enters = nil, nil
	types(t, c, signIn...)
	if text, err := run("access", "trial"); err != nil || !s.door || !strings.Contains(text, "Proven") || !strings.Contains(text, "private window") {
		t.Fatalf("the proof: %v %s", err, text)
	}
	if want := (sharehost.Entrants{Person: "person@example.com", Owner: macToken}); s.who != want || s.vars.TEAM != "team.cloudflareaccess.com" || s.vars.AUD != signIn[1] {
		t.Fatalf("who may enter: %+v %+v", s.who, s.vars)
	}
	// The proof is asked for again before each deployment of ours.
	s.fenced = shares.ErrOpen
	if text, err := run("deploy", "trial"); err == nil || !s.door || !strings.HasPrefix(text, "Nothing was put there") {
		t.Fatalf("an address that opened again: %v %s", err, text)
	}
	s.fenced = nil
	if text, err := run("deploy", "trial"); err != nil || s.door || workspaceNow(t, c).Ready() != nil || s.vars.AUD != signIn[1] {
		t.Fatalf("the second step: %v %s", err, text)
	}
	// Another token for this computer, with the service running.
	fresh := slices.Clone(signIn)
	fresh[4], fresh[5] = strings.Repeat("3", 32)+".access", "cfast_"+strings.Repeat("n", 48)
	types(t, c, fresh...)
	if text, err := run("access", "trial"); err != nil || s.door || workspaceNow(t, c).Access.Secret != fresh[5] {
		t.Fatalf("a new token: %v %s", err, text)
	}
	// The secrets of the token are in nothing that left or was shown, and the
	// person only in the file for Cloudflare. Their address is not kept here either.
	kept, _ := json.Marshal(workspaceNow(t, c))
	for _, text := range append(s.texts, string(kept)) {
		if (strings.Contains(text, macSecret) || strings.Contains(text, fresh[5])) && text != string(kept) || strings.Contains(text, "person@example.com") && !strings.HasPrefix(text, `{"ACCESS_OWNER"`) {
			t.Fatalf("it is in %q", text)
		}
	}
}

func TestNothingIsPutThereBeforeTheSpendingLimitsAreConfirmed(t *testing.T) {
	c, s, run := hostedTest(t)
	args := []string{"deploy", "trial", "--host", trialHost}
	if text, err := run(append(slices.Clone(args), "--dry-run")...); err != nil || !strings.Contains(text, spendingLimits) {
		t.Fatalf("the dry run: %v %s", err, text)
	}
	yes := c.ask
	asked := ""
	refused := func(what string) {
		t.Helper()
		door, hash := s.door, s.hash
		c.ask = func(question string) (bool, error) {
			asked = question
			return !strings.Contains(question, spendingLimits), nil
		}
		if text, err := run(args...); err == nil || !strings.HasPrefix(text, "Nothing was put at") || !strings.Contains(asked, what) || s.door != door || s.hash != hash {
			t.Fatalf("%s after a no: %v %s %q", what, err, text, asked)
		}
		// The tool is known by now, so this is the only question.
		c.ask = nil
		if text, err := run(args...); err == nil || !strings.Contains(text, "Run the command in a terminal") || s.door != door || s.hash != hash {
			t.Fatalf("%s with nobody to ask: %v %s", what, err, text)
		}
		c.ask = yes
	}
	refused("an empty program")
	if list, err := shares.Read(c.root); err != nil || len(list.List) != 0 || s.put != 0 {
		t.Fatalf("something is there: %v %v", list, err)
	}
	if text, err := run(args...); err != nil {
		t.Fatalf("%v %s", err, text)
	}
	types(t, c, signIn...)
	if text, err := run("access", "trial"); err != nil {
		t.Fatalf("%v %s", err, text)
	}
	refused("the share service")
	made(t, c, run)
	c.ask = func(question string) (bool, error) { t.Errorf("an update asked: %s", question); return false, nil }
	if text, err := run("deploy", "trial"); err != nil {
		t.Fatalf("an update: %v %s", err, text)
	}
}

func TestAHostedServiceIsMadeShutOpenedAndDeleted(t *testing.T) {
	c, s, run := hostedTest(t)
	must := func(want string, args ...string) {
		t.Helper()
		if text, err := run(args...); err != nil || !strings.Contains(text, want) {
			t.Fatalf("%v: %v: %s", args, err, text)
		}
	}
	must("nothing was sent", "deploy", "trial", "--host", trialHost, "--dry-run")
	if list, err := shares.Read(c.root); err != nil || len(list.List) != 0 || s.put != 0 || len(s.calls) != 2 {
		t.Fatalf("a dry run did something: %v %v %v", list, err, s.calls)
	}
	made(t, c, run)
	first := workspaceNow(t, c)
	if first.Ready() != nil || !first.Hosted || first.Registration < 1 || first.Raised != 0 || s.registration != strconv.FormatUint(first.Registration, 10) || s.mode != "immediate" || s.closed {
		t.Fatalf("made: %+v %+v", first, s)
	}
	hash := s.hash
	must("runs at", "deploy", "trial")
	if workspaceNow(t, c).Key != first.Key || s.hash != hash || strings.Contains(s.calls[len(s.calls)-1], "--secrets-file") {
		t.Fatal("an update changed the key")
	}
	must("runs at", "deploy", "trial", "--new-key")
	if now := workspaceNow(t, c); now.Key == first.Key || now.Registration <= first.Registration || now.Raised != 0 || s.registration != strconv.FormatUint(now.Registration, 10) || s.hash == hash || now.Ready() != nil {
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
	if text, err := run("remove", "trial"); err == nil || !strings.Contains(text, "asks for the name") {
		t.Fatalf("removed without a terminal: %v %s", err, text)
	}
	c.reads = func(string) (string, error) { t.Error("asked about a service that still runs"); return "trial", nil }
	if text, err := run("remove", "trial"); err == nil || !strings.HasPrefix(text, "Nothing was removed") || !strings.Contains(text, "choose tmt-pages-example-com, then Settings, then Delete") {
		t.Fatalf("removed while it runs: %v %s", err, text)
	}
	s.exists = false // a person deleted it
	c.reads = func(question string) (string, error) { s.texts = append(s.texts, question); return "yes", nil }
	if text, err := run("remove", "trial"); err == nil || !strings.Contains(text, "not the name") || workspaceNow(t, c).Key != key {
		t.Fatalf("removed after another word: %v %s", err, text)
	}
	// It may still have a copy: a person hears of it, and one that turns up
	// while the question stands keeps the workspace.
	late := shares.Page{ID: "44444444-4444-4444-8444-444444444444", Workspace: "trial", Remote: "55555555-5555-4555-8555-555555555555"}
	later := shares.Page{ID: "66666666-6666-4666-8666-666666666666", Workspace: "trial", Remote: "77777777-7777-4777-8777-777777777777"}
	change := func(how func(*shares.Workspaces)) {
		t.Helper()
		if _, err := shares.Change(t.Context(), c.root, func(w *shares.Workspaces) error { how(w); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	change(func(w *shares.Workspaces) { w.Leave(late) })
	c.reads = func(string) (string, error) { return "trial", nil }
	stays := func(want string, ask func(string) (bool, error)) {
		t.Helper()
		c.ask = ask
		if text, err := run("remove", "trial"); err == nil || !strings.Contains(text, want) || workspaceNow(t, c).Key != key {
			t.Fatalf("removed: %v %s", err, text)
		}
		if folder, err := shares.HostedFolder(c.root, "trial"); err != nil || !sharehost.Bundled(folder) {
			t.Fatalf("the program is gone: %v", err)
		}
	}
	stays("Nothing was removed", func(question string) (bool, error) {
		s.texts = append(s.texts, question)
		if !strings.Contains(question, "https://pages.example.com/"+late.Remote) || !strings.Contains(question, "no answer") {
			t.Error(question)
		}
		return false, nil
	})
	stays(later.ID, func(string) (bool, error) {
		change(func(w *shares.Workspaces) { w.Leave(later) })
		return true, nil
	})
	change(func(w *shares.Workspaces) { w.Confirm(later) })
	c.ask = func(string) (bool, error) { return true, nil }
	must("no share workspaces", "remove", "trial")
	if list, err := shares.Read(c.root); err != nil || len(list.LeftOf(late.ID)) != 1 {
		t.Fatalf("no note of the copy: %v %v", list, err)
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
	for _, args := range [][]string{{"deploy", "trial", "--host", trialHost}, {"access", "trial"}} {
		types(t, c, signIn...)
		if text, err := run(args...); err != nil {
			t.Fatalf("%v: %v %s", args, err, text)
		}
	}
	s.breaks = "deploy" // it was done, and the answer was lost
	if text, err := run("deploy", "trial"); err == nil || !strings.Contains(text, "the network went away") {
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

// Whatever holds for the whole service gets a higher number, which this computer
// takes over once the service answers to it. It is done when each page has it.
func TestAChangeOfAHostedServiceIsDoneWhenEachPageHasIt(t *testing.T) {
	c, s, run := hostedTest(t)
	made(t, c, run)
	before := workspaceNow(t, c)
	for _, args := range [][]string{{"access", "trial"}, {"close", "trial"}, {"open", "trial"}, {"deploy", "trial", "--new-key"}} {
		types(t, c, signIn...)
		s.breaks = "deploy" // it was done, and the answer was lost
		if text, err := run(args...); err == nil {
			t.Fatalf("%v: %s", args, text)
		}
		cut := workspaceNow(t, c)
		if cut.Registration != before.Registration || cut.Raised <= before.Registration {
			t.Fatalf("%v, cut off: %d and %d after %d", args, cut.Registration, cut.Raised, before.Registration)
		}
		s.breaks, s.pending = "", []string{"44444444-4444-4444-8444-444444444444"}
		types(t, c, signIn...)
		if text, err := run(args...); err == nil || !strings.Contains(strings.ToLower(text), "confirm") {
			t.Fatalf("%v, with a page that does not answer: %v %s", args, err, text)
		}
		s.pending = nil
		types(t, c, signIn...)
		if text, err := run(args...); err != nil {
			t.Fatalf("%v, asked again: %v %s", args, err, text)
		}
		now := workspaceNow(t, c)
		if now.Registration <= before.Registration || now.Raised != 0 || s.registration != strconv.FormatUint(now.Registration, 10) {
			t.Fatalf("%v: %d after %d, and there it is %s", args, now.Registration, before.Registration, s.registration)
		}
		before = now
	}
	// What a person closed there stays closed until this computer opens it.
	s.shut = true
	for _, args := range [][]string{{"deploy", "trial"}, {"access", "trial"}, {"close", "trial"}} {
		types(t, c, signIn...)
		if text, err := run(args...); err != nil || !s.shut {
			t.Fatalf("%v: open %v, %v %s", args, !s.shut, err, text)
		}
	}
	if text, err := run("open", "trial"); err != nil || s.shut {
		t.Fatalf("open: %v %s", err, text)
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
	for _, host := range []string{"example.com", "pages.example.workers.dev"} {
		refuse("a new name below a domain", "deploy", "trial", "--host", host)
	}
	hand := func(why string) {
		t.Helper()
		for _, want := range []string{why, "exactly pages.example.com", "name tmt-pages-example-com", "there tmt-pages-example-com alone, with Editor"} {
			refuse(want, "deploy", "trial", "--host", trialHost)
		}
	}
	s.exists = false
	hand("the Worker is not there")
	s.exists = true
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	hand("no Cloudflare token")
	if list, err := shares.Read(c.root); err != nil || len(list.List) != 0 || s.put != 0 {
		t.Fatalf("a refused deployment left something: %v %v", list, err)
	}
	t.Setenv("CLOUDFLARE_API_TOKEN", "token")
	made(t, c, run)
	c.reads = func(string) (string, error) { return "trial", nil }
	refuse("its pages stay there", "deploy", "trial", "--host", "other.example.com")
	installed := cloudflare.wrangler
	for name, set := range map[string]func(bool){
		"a change that does not spread": func(on bool) { s.stale = on },
		"Cloudflare refuses":            func(on bool) { s.blocked = on },
		"no token": func(on bool) {
			if t.Setenv("CLOUDFLARE_API_TOKEN", "token"); on {
				t.Setenv("CLOUDFLARE_API_TOKEN", "")
			}
		},
		"no Node": func(on bool) {
			if cloudflare.wrangler = installed; on {
				cloudflare.wrangler = func() (sharehost.Wrangler, error) { return sharehost.Wrangler{}, sharehost.ErrNode }
			}
		},
	} {
		set(true)
		text, err := run("close", "trial")
		if err == nil || !strings.HasPrefix(text, "Not confirmed: guests may still reach") || !strings.Contains(text, "choose tmt-pages-example-com, then Settings, then Delete") {
			t.Errorf("%s: %v: %s", name, err, text)
		}
		set(false)
	}
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	refuse("read -rs CLOUDFLARE_API_TOKEN", "deploy", "trial")
	t.Setenv("CLOUDFLARE_API_TOKEN", "token")
	refuse("still answers", "remove", "trial")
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
	for _, verb := range []string{"deploy", "access", "close", "open", "remove"} {
		refuse("Only a person can do this", verb, "trial")
	}
	if workspaceNow(t, c).Ready() != nil {
		t.Fatal("a refused command changed the workspace")
	}
}

func TestOpenSaysSoOnlyWhenTheServiceDoes(t *testing.T) {
	c, s, run := hostedTest(t)
	made(t, c, run)
	if _, err := run("close", "trial"); err != nil {
		t.Fatal(err)
	}
	for _, said := range []error{shares.ErrClosed, shares.ErrUnreachable, &shares.Refused{Status: 429, Code: "BUSY"}} {
		s.opened = said
		if text, err := run("open", "trial"); err == nil || !strings.HasPrefix(text, "It was not confirmed that") || !workspaceNow(t, c).Closed {
			t.Errorf("%v: %v %s", said, err, text)
		}
	}
	s.opened = nil
	if text, err := run("open", "trial"); err != nil || !strings.HasPrefix(text, "Open again") || workspaceNow(t, c).Closed {
		t.Fatal(text, err)
	}
}

// However late an opening is, what was closed since stays closed, here and there.
func TestAnOpeningNeverUndoesALaterClose(t *testing.T) {
	c, s, run := hostedTest(t)
	made(t, c, run)
	if _, err := run("close", "trial"); err != nil {
		t.Fatal(err)
	}
	stays := func(text string, err error) {
		t.Helper()
		if err == nil || !strings.HasPrefix(text, "Not opened:") || !s.shut || !workspaceNow(t, c).Closed {
			t.Fatalf("shut there %v, here %+v: %v %s", s.shut, workspaceNow(t, c), err, text)
		}
	}
	// A person closes it at the service itself.
	s.between = func() { s.between, s.shut, s.decision = nil, true, s.decision+1 }
	stays(run("open", "trial"))
	// It is closed while the answer with the number of the last decision is lost.
	deployed := s.registration
	s.lost = func() error {
		s.lost, s.shut, s.decision = nil, true, s.decision+1
		return shares.ErrUnreachable
	}
	if text, err := run("open", "trial"); err == nil || !strings.HasPrefix(text, "Nothing was changed:") || !s.shut || s.registration != deployed || !workspaceNow(t, c).Closed {
		t.Fatalf("after a lost answer: %v %s", err, text)
	}
	if now := workspaceNow(t, c); now.Raised != 0 || strconv.FormatUint(now.Registration, 10) != s.registration {
		t.Fatalf("after an overtaken opening: %+v", now)
	}
	// Another terminal of this computer closes it. Its number is another one.
	var first, second string
	s.between = func() {
		s.between, first = nil, s.registration
		out := c.out
		if text, err := run("close", "trial"); err != nil {
			t.Errorf("close: %v %s", err, text)
		}
		c.out, second = out, s.registration
	}
	if text, err := run("open", "trial"); err == nil || !s.shut || !workspaceNow(t, c).Closed {
		t.Fatalf("closed by another terminal: %v %s", err, text)
	}
	if first == second || second != s.registration {
		t.Fatal("two changes with the same number:", first, second)
	}
	// The upload of the opening arrives last. The service is still this computer's.
	s.registration, s.closed = first, false
	if text, err := run("close", "trial"); err != nil || !s.shut || !s.closed {
		t.Fatalf("close after a late upload: %v %s", err, text)
	}
	if text, err := run("open", "trial"); err != nil || s.shut || workspaceNow(t, c).Closed {
		t.Fatalf("a new opening: %v %s", err, text)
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

// A second computer never puts something over a service in use before a person
// said so, and the first one then changes nothing there any more.
func TestEnterKeepsWhatThisComputerHasForTheHost(t *testing.T) {
	c, s, run := hostedTest(t)
	made(t, c, run)
	// The first services kept no person and no name.
	if _, err := shares.Change(t.Context(), c.root, func(list *shares.Workspaces) error {
		return list.Hosting("trial", func(w *shares.Workspace) { w.Access.Person, w.Access.Name = "", "" })
	}); err != nil {
		t.Fatal(err)
	}
	var asked []string
	answer := func(answers ...string) {
		types(t, c, answers...)
		reads, hidden := c.reads, c.hidden
		note := func(ask func(string) (string, error)) func(string) (string, error) {
			return func(q string) (string, error) { asked = append(asked, q); return ask(q) }
		}
		asked, c.reads, c.hidden = nil, note(reads), note(hidden)
	}
	offers := func(want ...bool) {
		t.Helper()
		if len(asked) != len(want) {
			t.Fatalf("asked: %q", asked)
		}
		for i, q := range asked {
			if strings.Contains(q, "Enter keeps") != want[i] || strings.Contains(q, macSecret) {
				t.Errorf("question %d: %s", i, q)
			}
		}
	}

	// Nothing stands in for the email address, nor for a name that was not kept.
	key, put := workspaceNow(t, c).Key, s.put
	for _, missing := range [][]string{{"", "", ""}, {"", "", signIn[2], ""}} {
		answer(missing...)
		if text, err := run("access", "trial"); err == nil || !strings.HasPrefix(text, "Nothing was changed") || s.put != put {
			t.Fatalf("without a person: %v %s", err, text)
		}
	}
	answer("", "", signIn[2], signIn[3], "", "")
	if text, err := run("access", "trial"); err != nil || strings.Contains(text, macSecret) {
		t.Fatalf("%v %s", err, text)
	}
	offers(true, true, false, false, true, true)
	w := workspaceNow(t, c)
	if a := w.Access; w.Key != key || a.Team != "team.cloudflareaccess.com" || a.Audience != signIn[1] || a.Client != macToken || a.Secret != macSecret || a.Name != signIn[3] || a.Person == "" || !a.Proven || s.who.Person != signIn[2] || s.who.Owner != macToken {
		t.Fatalf("kept: %+v", a)
	}

	// With another token, its secret is asked for, and Enter is none.
	put = s.put
	answer("", "", signIn[2], "", strings.Repeat("2", 32)+".access", "")
	if text, err := run("access", "trial"); err == nil || !strings.Contains(text, "a Client Secret") || s.put != put || workspaceNow(t, c).Access.Client != macToken {
		t.Fatalf("another token with the kept secret: %v %s", err, text)
	}
	offers(true, true, false, true, true, false)

	// The secret stays with the host it was made for.
	if text, err := run("deploy", "trial", "--host", "other.example.com"); err == nil || s.put != put || workspaceNow(t, c).Host() != trialHost {
		t.Fatalf("moved to another host: %v %s", err, text)
	}
	s.hash, s.registration = "", "" // that host has an empty Worker
	if text, err := run("deploy", "second", "--host", "other.example.com"); err != nil {
		t.Fatalf("%v %s", err, text)
	}
	answer(signIn[0], signIn[1], signIn[2], signIn[3], macToken, "")
	if text, err := run("access", "second"); err == nil || !strings.Contains(text, "a Client Secret") {
		t.Fatalf("the secret of another host: %v %s", err, text)
	}
	offers(false, false, false, false, false, false)
}

func TestAnotherComputerTakesAServiceOverOnlyAfterAYes(t *testing.T) {
	c, s, run := hostedTest(t)
	made(t, c, run)
	first, hash, put := workspaceNow(t, c), s.hash, s.put
	firstRoot, secondRoot := c.root, t.TempDir()

	c.root = secondRoot
	c.ask = func(question string) (bool, error) {
		return !strings.Contains(question, "takes its place"), nil
	}
	if text, err := run("deploy", "trial", "--host", trialHost); err == nil || !strings.HasPrefix(text, "Nothing was changed") || s.put != put {
		t.Fatalf("after a no: %v %s", err, text)
	}
	if list, err := shares.Read(c.root); err != nil || len(list.List) != 0 {
		t.Fatalf("kept after a no: %v %v", list, err)
	}
	c.ask = func(string) (bool, error) { return true, nil }
	for range 2 { // again changes nothing
		if text, err := run("deploy", "trial", "--host", trialHost); err != nil || !strings.Contains(text, "still shares there") || s.put != put || s.hash != hash {
			t.Fatalf("after a yes: %v %s", err, text)
		}
	}
	if text, err := run("close", "trial"); err == nil || !strings.Contains(text, "another computer") || s.put != put {
		t.Fatalf("closed for the other one: %v %s", err, text)
	}
	if text, err := run("home", "trial"); err == nil || !strings.Contains(text, "tmt page share hosted access trial") {
		t.Fatalf("pages of the other one, which still shares: %v %s", err, text)
	}
	s.fenced = shares.ErrOpen
	types(t, c, signIn...)
	if text, err := run("access", "trial"); err == nil || !strings.HasPrefix(text, "Nothing was changed") || s.put != put {
		t.Fatalf("an open address: %v %s", err, text)
	}
	s.fenced, s.breaks = nil, "deploy" // it was done, and the answer was lost
	types(t, c, signIn...)
	if _, err := run("access", "trial"); err == nil || workspaceNow(t, c).Ready() == nil {
		t.Fatal("a cut takeover is done")
	}
	s.breaks = ""
	types(t, c, signIn...)
	if text, err := run("access", "trial"); err != nil || !strings.Contains(text, "shares at") || !strings.Contains(text, "tmt page share hosted home trial") || s.door {
		t.Fatalf("the takeover: %v %s", err, text)
	}
	second := workspaceNow(t, c)
	if second.Ready() != nil || second.Takes || !proven(second) || second.Registration <= first.Registration || s.hash == hash || s.registration != strconv.FormatUint(second.Registration, 10) {
		t.Fatalf("taken over: %+v", second)
	}
	if text, err := run("deploy", "trial"); err != nil || !strings.Contains(text, "runs at") {
		t.Fatalf("an update from the second one: %v %s", err, text)
	}
	takesPagesHome(t, c, s, run)

	c.root = firstRoot
	hash, put = s.hash, s.put
	c.ask = func(string) (bool, error) { return false, nil }
	for _, args := range [][]string{{"deploy", "trial"}, {"deploy", "trial", "--new-key"}, {"access", "trial"}, {"close", "trial"}, {"open", "trial"}} {
		types(t, c, signIn...)
		if text, err := run(args...); err == nil || !strings.HasPrefix(text, "Nothing was changed") || !strings.Contains(text, "ther computer") || s.put != put || s.hash != hash {
			t.Fatalf("%v from the first one: %v %s", args, err, text)
		}
	}
	// It forgets the service without touching it.
	c.reads = func(question string) (string, error) {
		if !strings.Contains(question, "nothing changes there") {
			t.Errorf("asked: %s", question)
		}
		return "trial", nil
	}
	if text, err := run("remove", "trial"); err != nil || s.put != put || !s.exists {
		t.Fatalf("forgotten: %v %s", err, text)
	}
}

// takesPagesHome is the second computer with the pages that the first one left.
func takesPagesHome(t *testing.T, c *command, s *standIn, run func(...string) (string, error)) {
	t.Helper()
	if text, err := run("home", "trial"); err != nil || !strings.HasPrefix(text, "No page of another computer") {
		t.Fatalf("nothing is there: %v %s", err, text)
	}
	asked := []string{}
	silent := true
	s.online = []shares.Online{{ID: "first", Title: "Plan\x1b[2J\nof \u202eMay\u2067"}, {ID: "second"}}
	s.brings = func(remote string) (sharing, error) {
		asked = append(asked, remote)
		if remote == "first" && silent {
			return sharing{}, refusal{503, "COLAB_SHARE_UNREACHABLE"}
		}
		return sharing{Saved: "here-" + remote, Undeleted: remote == "second"}, nil
	}
	question := ""
	c.ask = func(q string) (bool, error) { question = q; return false, nil }
	if text, err := run("home", "trial"); err == nil || !strings.HasPrefix(text, "Nothing was changed") || len(asked) != 0 {
		t.Fatalf("after a no: %v %s", err, text)
	}
	if !strings.Contains(question, "2 pages") || !strings.Contains(question, "- Plan [2J of May\n- second\n") {
		t.Fatalf("asked: %q", question)
	}
	c.ask = nil
	if text, err := run("home", "trial"); err == nil || !strings.Contains(text, "tmt page share hosted home trial in a terminal") || len(asked) != 0 {
		t.Fatalf("without a terminal: %v %s", err, text)
	}
	c.ask = func(string) (bool, error) { return true, nil }
	if text, err := run("home", "trial"); err == nil || !strings.HasPrefix(text, "1 page is not home") || !strings.Contains(text, "tmt page share hosted home trial") || !slices.Equal(asked, []string{"first", "second"}) {
		t.Fatalf("one does not answer: %v %s %v", err, text, asked)
	}
	brings := s.brings
	for _, x := range []struct {
		second error
		want   string
	}{
		{refusal{503, "COLAB_SHARE_NO_ROOM"}, "2 pages are not home. Nothing was deleted online. What is not home may still be open there"},
		{errors.New("the line was cut"), "2 pages are not home. What is not home"},
		{nil, "1 page is not home. Deleted online, once it was home: 1 page. What is not home"},
	} {
		s.brings = func(remote string) (sharing, error) {
			if remote == "first" {
				return brings(remote)
			}
			return sharing{Saved: "here-" + remote}, x.second
		}
		if text, err := run("home", "trial"); err == nil || !strings.HasPrefix(text, x.want) {
			t.Fatalf("%v: %v %s", x.second, err, text)
		}
	}
	s.brings = brings
	silent, s.online = false, s.online[:1]
	text, err := run("home", "trial")
	if err != nil || !strings.Contains(text, "as the page here-first") || !strings.Contains(text, "All are home") || !strings.Contains(text, "tmt page share stop PAGE --keep-local") {
		t.Fatalf("again: %v %s", err, text)
	}
	s.online = nil
}
