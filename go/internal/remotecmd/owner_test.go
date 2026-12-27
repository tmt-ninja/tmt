package remotecmd

import (
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func installFakeOpeners(t *testing.T, root string) {
	t.Helper()
	for _, name := range []string{"xdg-open", "open", "wslview", "explorer.exe"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(`#!/bin/sh
set -eu
test "$#" -eq 1
case "$1" in http://127.0.0.1:*/remote/pair#auto=*) ;; *) exit 11 ;; esac
echo "$1"
echo "$1" >&2
echo launched >> "$HOME/opened"
test ! -e "$HOME/fail"
`), 0700); err != nil {
			t.Fatal(err)
		}
	}
}

type runCommand func(bool, ...string) string

func checkDocument(t *testing.T, raw string) fields {
	t.Helper()
	var d fields
	if json.Unmarshal([]byte(raw), &d) != nil || d == nil {
		t.Fatal("expected a JSON object")
	}
	return d
}

func verifyOwnerCommands(t *testing.T, root, origin string, run runCommand) {
	t.Helper()
	if got := run(true, "restart", "--no-open", "--json"); got != `{"outcome":"deferred","reason":"foreground"}` {
		t.Fatal(got)
	}
	if d := checkDocument(t, run(true, "diagnostics", "--since", "1m", "--json")); d["door"] == nil || d["tab"] == nil || string(d["sinceMs"]) != "60000" {
		t.Fatal(d)
	}
	if d := checkDocument(t, run(true, "members", "--json")); string(d["members"]) != "[]" {
		t.Fatal(d)
	}
	for _, args := range [][]string{{"launch", "/remote/settings"}, {"launch", "/remote/settings", "--no-open"}, {"open", "/remote/settings", "--json"}, {"open", "/remote/settings", "--open", "--no-open", "--json"}} {
		d := checkDocument(t, run(true, args...))
		if len(d) != 4 || string(d["version"]) != "1" || d.text("link") != origin+"/remote/settings" || string(d["opened"]) != "false" || d.text("state") != "skipped" {
			t.Fatal(args, " suppression failed")
		}
	}
	for _, target := range []string{"/", "/settings", "/page/", "/page/W-7", "/colab/", "/p/abcd"} {
		if d := checkDocument(t, run(true, "open", target, "--no-open", "--json")); d.text("link") != origin+target {
			t.Error(target)
		}
	}
	for _, target := range []string{"https://foreign.example/", "/home", "/page/a.b", "/colab/a.b", "/x/colab/"} {
		if d := checkDocument(t, run(false, "launch", target, "--open")); string(d["version"]) != "1" || d.object("error").text("code") != "REMOTE_INPUT_INVALID" {
			t.Error(target)
		}
	}
	marker := filepath.Join(root, "opened")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("opener invoked during suppression")
	}
	if err := os.WriteFile(filepath.Join(root, "fail"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"failed", "opened"} {
		if state == "opened" {
			if err := os.Remove(filepath.Join(root, "fail")); err != nil {
				t.Fatal(err)
			}
		}
		raw := run(true, "launch", "/remote/settings", "--open")
		d := checkDocument(t, raw)
		if strings.Contains(raw, "#auto=") || d.text("state") != state || d.text("link") != origin+"/remote/settings" || (string(d["opened"]) == "true") != (state == "opened") {
			t.Error("unexpected opener result or fragment leak", state)
		}
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "launched\nlaunched\n" {
		t.Fatal("expected one launch per explicit request", err)
	}
}

func TestStrictApprovalInput(t *testing.T) {
	for _, s := range []string{"", "yes", "confirm", `{"op":"confirm","extra":0}`, `{"op":"confirm","op":"confirm"}`, `{"op":"confirm"}{}`} {
		if approved(s, true) {
			t.Errorf("accepted %q", s)
		}
	}
	if !approved(`{"op":"confirm"}`, true) || !approved("yes", false) || approved("confirm", false) {
		t.Fatal("wrong approval grammar")
	}
}

func verifySettings(t *testing.T, dir string, run runCommand) {
	t.Helper()
	if !strings.Contains(run(true, "settings", "--help"), "tmt remote settings remote-name 'Studio Remote'") {
		t.Fatal("missing example")
	}
	if !strings.Contains(run(true, "members", "machines", "--help"), "--cursor") || !strings.Contains(run(true, "members", "designate", "--help"), "--grant-revision") {
		t.Fatal("missing nested help")
	}
	defaults := checkDocument(t, run(true, "settings", "--json"))
	if len(defaults) != 6 || defaults.text("access") != "on" || defaults.text("source") != "default" || string(defaults["open"]) != "true" || defaults.text("sessionsPerDeviceSource") != "default" || string(defaults["sessionsPerDevice"]) != "null" || string(defaults["remoteName"]) != "null" {
		t.Fatal("wrong defaults")
	}
	for _, args := range [][]string{{"open", "yes"}, {"remote-name", " "}, {"remote-name", "bad\nname"}, {"remote-name", strings.Repeat("é", 33)}, {"sessions-per-device", "0"}, {"sessions-per-device", "01"}} {
		if !strings.Contains(run(false, "settings", args[0], args[1], "--json"), "REMOTE_INPUT_INVALID") {
			t.Error("invalid setting", args[0])
		}
	}
	run(true, "settings", "open", "off", "--json")
	run(true, "settings", "sessions-per-device", "2", "--json")
	name := "Studio's Remote"
	run(true, "settings", "remote-name", name, "--json")
	file := filepath.Join(dir, "settings.json")
	stamp := time.Unix(1234567890, 0)
	if err := os.Chtimes(file, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	raw := run(true, "settings", "remote-name", name, "--json")
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 || !info.ModTime().Equal(stamp) {
		t.Fatal("private settings rewritten on no-op", err)
	}
	d := checkDocument(t, raw)
	if d.text("remoteName") != name || string(d["open"]) != "false" || d.text("source") != "settings.json" || string(d["sessionsPerDevice"]) != "2" || d.text("sessionsPerDeviceSource") != "settings.json" {
		t.Fatal("independent settings did not survive")
	}
	if human := run(true, "settings"); !strings.Contains(human, name) || !strings.Contains(human, "2 (settings.json)") {
		t.Fatal("missing settings detail")
	}
	const maximum = "18446744073709551615"
	if d := checkDocument(t, run(true, "settings", "sessions-per-device", maximum, "--json")); string(d["sessionsPerDevice"]) != maximum {
		t.Fatal("session limit narrowed")
	}
	if off := checkDocument(t, run(true, "settings", "sessions-per-device", "off", "--json")); string(off["sessionsPerDevice"]) != "null" || off.text("sessionsPerDeviceSource") != "settings.json" {
		t.Fatal("off source lost")
	}
	for _, leaf := range []string{"remote.db", "machine.key", "serve.lock"} {
		if _, err := os.Stat(filepath.Join(dir, leaf)); !os.IsNotExist(err) {
			t.Fatal("settings created", leaf)
		}
	}
}

func TestUnverifiedMemberAnswersAreNeverSuccess(t *testing.T) {
	target := checkDocument(t, `{"remoteId":"r","memberId":"m","memberRevision":3}`)
	c := command{action: "sending", words: []string{"m", "on"}}
	valid := `{"state":"committed","alreadyRevoked":false,"changed":true,"member":{"remoteId":"r","memberId":"m","revision":3,"sendingEnabled":true}}`
	if !c.verified(checkDocument(t, valid), target) {
		t.Fatal("valid receipt refused")
	}
	for _, bad := range []string{`{}`, strings.Replace(valid, "committed", "pending", 1), strings.Replace(valid, `"r"`, `"other"`, 1), strings.Replace(valid, `"m"`, `"other"`, 1), strings.Replace(valid, "3", "2", 1), strings.Replace(valid, "true", "null", 1), strings.Replace(valid, "false", "null", 1), strings.ReplaceAll(valid, "true", "false")} {
		if c.verified(checkDocument(t, bad), target) {
			t.Error("unverified receipt accepted", bad)
		}
	}
	c.action = "undesignate"
	if c.verified(checkDocument(t, `{"state":"committed","changed":true}`), nil) {
		t.Error("missing designation accepted as explicit null")
	}
}

func TestOfflineBrowserDesignationUsesOnlyRememberedOrigin(t *testing.T) {
	ctx := t.Context()
	root, err := os.MkdirTemp("", "owner-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	const port = 32122
	const origin = "http://127.0.0.1:32122"
	store, err := remotestore.OpenServing(ctx, root)
	if err != nil {
		t.Fatal(err)
	}

	defer store.Close()
	m, err := store.Machine(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id := remoteprotocol.NewID()
	grant, err := (remoteprotocol.OwnerPolicy{}).GrantFor(remoteprotocol.Enrollment{MachineID: m.ID, WindowID: remoteprotocol.NewID(), OfferID: remoteprotocol.NewID(), Kind: "browser", Origin: origin, Name: "Local browser", PublicKey: [32]byte{8}}, id, uint64(time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitGrant(ctx, grant, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	call := func(words ...string) error {
		t.Helper()
		c, err := parseCommand(append([]string{"members", "--json"}, words...))
		if err != nil {
			t.Fatal(err)
		}
		c.root = root
		c.client.Directory = filepath.Join(root, "remote")
		out, err := os.CreateTemp(root, "result")
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		c.out = out
		return c.members(ctx)
	}
	check := func(want string, err error) {
		t.Helper()
		var e *remoteprotocol.Error
		if !errors.As(err, &e) || e.Code != want {
			t.Fatalf("want %s got %v", want, err)
		}
	}
	check("REMOTE_NOT_RUNNING", call("designate", id))
	for _, p := range []uint16{port + 1, port} {
		s, err := remotestore.OpenServing(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		err = s.RememberPort(ctx, p)
		if closeErr := s.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
		if p != port {
			check("REMOTE_INPUT_INVALID", call("designate", id))
			continue
		}
		if err := call("designate", id); err != nil {
			t.Fatal(err)
		}
	}
	check("REMOTE_MEMBER_CONFLICT", call("undesignate", "--grant-revision", "0"))
	read := func() string {
		s, err := remotestore.OpenServing(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		machine, err := s.DesignatedMachine(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if machine == nil {
			return ""
		}
		return machine.ClientID
	}
	if read() != id {
		t.Fatal("stale revision removed designation")
	}
	if err := call("undesignate"); err != nil || read() != "" {
		t.Fatal("offline recovery failed", err)
	}
}

func TestPlatformOpenerSelectionAndLiteralArgument(t *testing.T) {
	root := t.TempDir()
	const link = "https://example.test/a?arg=a&b=$HOME"
	if platformOpener("linux", false, root) != nil {
		t.Fatal("unexpected system fallback")
	}
	for _, tc := range []struct {
		name     string
		platform string
		wsl      bool
	}{
		{"open", "darwin", false}, {"xdg-open", "linux", false}, {"explorer.exe", "linux", true}, {"wslview", "linux", true},
	} {
		path := filepath.Join(root, tc.name)
		script := "#!/bin/sh\n[ \"$#\" = 1 ] && [ \"$1\" = '" + link + "' ] || exit 1\nprintf %s \"$0\" > \"$0.called\"\n"
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		if platformOpener("freebsd", false, root) != nil {
			t.Fatal("unsupported platform found an opener")
		}
		launch := platformOpener(tc.platform, tc.wsl, root)
		if launch == nil || launch(link) != nil {
			t.Fatal("launch failed", tc.name)
		}
		if b, err := os.ReadFile(path + ".called"); err != nil || string(b) != path {
			t.Fatal("wrong opener", tc.name, err)
		}
	}
}

func TestPairReportsEarlyOpenerExit(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root)
	t.Setenv("WSL_DISTRO_NAME", "fixture")
	path := filepath.Join(root, "wslview")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 7\n"), 0700); err != nil {
		t.Fatal(err)
	}
	stderr, err := os.CreateTemp(root, "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	out, err := os.CreateTemp(root, "out")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	c := command{root: root, flags: map[string]string{"open": ""}, out: out, stderr: stderr}
	code := remoteprotocol.PairingCodeText([16]byte{1})
	link := "http://127.0.0.1:1234/remote/pair#" + strings.ReplaceAll(code, "-", "")
	b, err := json.Marshal(map[string]string{"code": code, "link": link})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.offer(checkDocument(t, string(b))); err != nil {
		t.Fatal(err)
	}
	warning, err := os.ReadFile(stderr.Name())
	if err != nil || !strings.Contains(string(warning), "Could not open the browser (\""+path+"\" exited with exit status: 7); use the link above") || strings.Contains(string(warning), "#") {
		t.Fatalf("warning %s (%v)", warning, err)
	}
}
