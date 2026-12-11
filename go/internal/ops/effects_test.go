package ops

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Ports of effects.rs tests.
func TestLinksOpenOnlyAsOneArgumentToWebAndMailTargets(t *testing.T) {
	link := "https://example.com/a b?x='1';y=\"2\"&z=$(rm -rf /)"
	if got := openArgv(link, []string{"firefox", "--new-tab={url}"}); !slices.Equal(got, []string{"firefox", "--new-tab=" + link}) {
		t.Fatal(got)
	}
	if got := openArgv(link, []string{"open", "-a", "Safari"}); !slices.Equal(got, []string{"open", "-a", "Safari", link}) {
		t.Fatal(got)
	}
	for _, link := range []string{"https://example.com/x", "http://example.com", "mailto:a@example.com", "mailto:a@example.com?subject=hi"} {
		if _, err := openableLink(link); err != nil {
			t.Error(link, err)
		}
	}
	for _, link := range []string{"javascript:alert(1)", "tmt:jump/worker", "file:///etc/passwd", "ftp://example.com", "mailto:", "mailto:a b@example.com", "https://", "https://exa mple.com", "/relative",
		"https:///path", "https://example.com/\x1b[2J", "HTTPS://example.com", "example.com"} {
		if _, err := openableLink(link); err == nil {
			t.Error("opened", link)
		}
	}
	if !cmdSafe("https://example.com/a?b=1;c") || cmdSafe("https://example.com/?a=1&b=2") || cmdSafe("https://example.com/%41") {
		t.Fatal("cmd.exe safety")
	}
	if link, _ := defaultLink(Obj("fields", Obj("issue_link", "https://i/1", "pr_link", "https://p/2"))); link != "https://p/2" {
		t.Fatal(link)
	}
	if link, _ := defaultLink(Obj("fields", Obj("doc_link", "https://d"))); link != "https://d" {
		t.Fatal(link)
	}
	if _, ok := defaultLink(Obj("fields", Obj())); ok {
		t.Fatal("empty fields have a link")
	}
}

func TestOSC52AndTmuxVersions(t *testing.T) {
	if osc52("hi") != "\x1b]52;c;aGk=\a" || osc52("安装 x") != "\x1b]52;c;5a6J6KOFIHg=\a" || base64Text(nil) != "" || base64Text([]byte("abc")) != "YWJj" {
		t.Fatal("osc52")
	}
	for text, want := range map[string][2]int{"tmux 3.7c": {3, 7}, "tmux 3.2": {3, 2}, "tmux next-3.8": {3, 8}, "tmux 3.1c": {3, 1}} {
		if major, minor, ok := tmuxVersion(text); !ok || major != want[0] || minor != want[1] {
			t.Error(text, major, minor, ok)
		}
	}
	if _, _, ok := tmuxVersion("screen 4"); ok {
		t.Fatal("screen read as tmux")
	}
}

func TestAClipboardProgramGetsTheTextOnStdinWithoutAShell(t *testing.T) {
	out := filepath.Join(t.TempDir(), "clip")
	text := "auth-fix: $(rm -rf ~) `id` ; rotate"
	if copied, err := copyText(text, []string{"/bin/sh", "-c", "cat > '" + out + "'"}, "/nonexistent.sock"); err != nil || copied != CopiedProgram {
		t.Fatal(copied, err)
	}
	if body, _ := os.ReadFile(out); string(body) != text {
		t.Fatalf("%q", body)
	}
	if _, err := copyText("x", []string{"/bin/sh", "-c", "exit 3"}, ""); err == nil || err.Error() != "Copy failed: exit 3 (sh)" {
		t.Fatal(err)
	}
}

func TestJumpRecordsTheLeftPaneAndBackReturnsToIt(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("TMUX", "/private/sock,1,0")
	root := t.TempDir()
	config := &Config{path: filepath.Join(root, "ops.toml"), document: mustParseTOML(t, "")}
	core := fakeTMT(t, `case "$1:$2" in
  api:*) cat >/dev/null; printf '{"members":[{"id":"%s","name":"worker","lifetime":"saved","metadata":{}}]}\n' "`+departWorker+`" ;;
  ls:*) printf '{"identities":[]}\n' ;;
  focus:--client) printf '{"client":"/dev/ttys001"}\n' ;;
  focus:*) printf '{"focused":{"pane":"%%9"},"from":{"pane":"%%2"},"client":"/dev/ttys001"}\n' "$2" ;;
  *) exit 2 ;;
esac`)
	squad := &Squad{Name: "p", RoomID: "room"}
	outcome, err := Jump(core, squad, config, "worker")
	if err != nil || Encode(outcome.Document) != `{"member":"worker","focused":{"pane":"%9"},"from":{"pane":"%2"},"client":"/dev/ttys001"}` {
		t.Fatal(err, Encode(outcome.Document))
	}
	if text := actionText("jump", outcome.Document, plain); text != "✓ Jumped to worker (%9)\n" {
		t.Fatalf("%q", text)
	}
	if _, err := Jump(core, squad, config, "nobody"); err == nil || err.Code != "SQUAD_NOT_MEMBER" {
		t.Fatal(err)
	}
	back, err := Back(core)
	if err != nil || Encode(back.Document) != `{"back":{"focused":{"pane":"%9"},"client":"/dev/ttys001"}}` {
		t.Fatal(err, Encode(back.Document))
	}
	empty, _ := Back(core)
	if text := actionText("back", empty.Document, plain); text != "Nothing to go back to.\n" {
		t.Fatalf("%q", text)
	}
	stack, _ := backStackFor("c")
	for i := 0; i < 40; i++ {
		stack.push("%" + strings.Repeat("1", i%3+1))
	}
	if got := len(stack.read()); got != backStackLimit {
		t.Fatal(got)
	}
}

func mustParseTOML(t *testing.T, text string) *TOMLTable {
	t.Helper()
	document, err := ParseTOML(text)
	if err != nil {
		t.Fatal(err)
	}
	return document
}
