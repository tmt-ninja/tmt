package ops

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Ports of hotkeys.rs and config.rs key tests.

func mustKeys(t *testing.T, text string, driver KeyDriver) DriverKeys {
	t.Helper()
	config, err := configAt(t, text)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := config.DriverKeys(driver)
	if err != nil {
		t.Fatal(text, err)
	}
	return keys
}

func chord(binding *DriverKey) string {
	if binding == nil {
		return ""
	}
	return binding.Key
}

func TestTmuxKeysDefaultToSBAndBackGAndLeadIsOptIn(t *testing.T) {
	keys := mustKeys(t, "", KeyTmux)
	if chord(keys.Popup) != "S" || chord(keys.Pane) != "B" || chord(keys.Back) != "G" || keys.BackChosen || keys.Lead != nil {
		t.Fatal(keys)
	}
	if keys := mustKeys(t, "[tmux]\nback = \"\"\n", KeyTmux); keys.Back != nil || !keys.BackChosen {
		t.Fatal(keys)
	}
	if keys := mustKeys(t, "[tmux]\nlead = \"G\"\n", KeyTmux); keys.Back != nil || chord(keys.Lead) != "G" {
		t.Fatal(keys)
	}
	keys = mustKeys(t, "[tmux]\npopup = \"C-s\"\npane = \"F5\"\nback = \"b\"\nlead = \"J\"\n", KeyTmux)
	if chord(keys.Popup) != "C-s" || chord(keys.Pane) != "F5" || chord(keys.Back) != "b" || chord(keys.Lead) != "J" {
		t.Fatal(keys)
	}
	for _, body := range []string{
		"[tmux]\npopup = \"\"\n", "[tmux]\npopup = \"SS\"\n", "[tmux]\npopup = \";\"\n", "[tmux]\npopup = \"'\"\n",
		"[tmux]\npopup = \"#\"\n", "[tmux]\npane = \"F13\"\n", "[tmux]\npane = \"C-\"\n", "[tmux]\npane = \"C-ab\"\n",
		"[tmux]\npane = \"S\"\n", "[tmux]\nback = \"B\"\n", "[tmux]\nlead = \"S\"\n", "[tmux]\nback = \"J\"\nlead = \"J\"\n",
		"[tmux]\nlead = \"#\"\n", "[tmux]\nhotkey = \"S\"\n", "tmux = \"S\"\n", "[tmux]\npopup = 1\n",
	} {
		config, err := configAt(t, body)
		if err == nil {
			_, err = config.DriverKeys(KeyTmux)
		}
		if err == nil || err.Code != "SQUAD_CONFIG_INVALID" {
			t.Fatal(body, err)
		}
	}
}

func TestDriverKeySettingsExtendTheSlotsAndDistinguishKeyTables(t *testing.T) {
	text := `
[tmux]
popup = "G"
popup_action = "split"
back = "G"
back_prefix = false
back_action = "go-to-board"
lead = "M-l"
lead_prefix = false
lead_action = "command"
lead_command = ["notice", "literal $argument"]

[herdr]
back = "M-g"
back_prefix = false

[hosted]
back = "C-b"
`
	tmux := mustKeys(t, text, KeyTmux)
	if !reflect.DeepEqual(*tmux.Popup, DriverKey{"G", true, KeyAction{Kind: KeySplit}}) || tmux.Back.Key != "G" || tmux.Back.Prefix || tmux.Back.Action.Kind != KeyGoToBoard {
		t.Fatal(tmux)
	}
	if !reflect.DeepEqual(tmux.Lead.Action, KeyAction{KeyCommand, []string{"notice", "literal $argument"}}) {
		t.Fatal(tmux.Lead)
	}
	if back := mustKeys(t, text, KeyHerdr).Back; back.Key != "M-g" || back.Prefix || back.Action.Kind != KeyGoToBoard {
		t.Fatal(back)
	}
	if back := mustKeys(t, text, KeyHosted).Back; back.Key != "C-b" || back.Prefix || back.Action.Kind != KeyGoToBoard {
		t.Fatal(back)
	}
	for _, c := range []struct {
		driver KeyDriver
		text   string
	}{
		{KeyTmux, "[tmux]\nback_prefix = \"false\"\n"},
		{KeyTmux, "[tmux]\nback_action = \"command\"\n"},
		{KeyHerdr, "[herdr]\nback_command = [\"notice\"]\n"},
		{KeyHosted, "[hosted]\nback_prefix = true\n"},
	} {
		config, err := configAt(t, c.text)
		if err == nil {
			_, err = config.DriverKeys(c.driver)
		}
		if err == nil || err.Code != "SQUAD_CONFIG_INVALID" {
			t.Fatal(c.text, err)
		}
	}
}

func testKey(key string, kind KeyActionKind) *DriverKey {
	return &DriverKey{Key: key, Prefix: true, Action: KeyAction{Kind: kind}}
}

func testKeys() DriverKeys {
	return DriverKeys{Popup: testKey("S", KeyPopup), Pane: testKey("B", KeySplit)}
}

func TestTakenKeysKeepTheirJSONMessageAndSplitTheNextStep(t *testing.T) {
	err := hotkeysTaken([]string{"prefix S is bound to x", "prefix B is bound to y"})
	if Encode(err.document()) != `{"error":{"code":"SQUAD_HOTKEY_TAKEN","message":"Nothing was changed: prefix S is bound to x; prefix B is bound to y. Choose other keys under [tmux] in ops.toml."}}` {
		t.Fatal(Encode(err.document()))
	}
	if err.Code != "SQUAD_HOTKEY_TAKEN" || err.Message != "Nothing was changed: prefix S is bound to x; prefix B is bound to y. Choose other keys under [tmux] in ops.toml." {
		t.Fatal(err)
	}
	if _, hint := err.human(); hint != "Choose other keys under [tmux] in ops.toml." {
		t.Fatal(hint)
	}
}

func TestTheDefaultBackKeyGivesWayToAUserBindingAndAChosenOneDoesNot(t *testing.T) {
	giveWay := func(keys *DriverKeys, files []tmuxFile, server []liveKey) []string {
		if keys.Back == nil || keys.BackChosen {
			return nil
		}
		found := boundElsewhere(keys.Back, files, server)
		if len(found) > 0 {
			keys.Back = nil
		}
		return found
	}
	fresh := func() DriverKeys { k := testKeys(); k.Back = testKey("G", KeyGoToBoard); return k }
	mine := func(note string) []liveKey { return []liveKey{{true, "G", note, "copy-mode"}} }
	free := fresh()
	if giveWay(&free, nil, nil) != nil || chord(free.Back) != "G" {
		t.Fatal(free)
	}
	ours := fresh()
	if giveWay(&ours, nil, mine("tmt ops back")) != nil || chord(ours.Back) != "G" {
		t.Fatal(ours)
	}
	onServer := fresh()
	if got := giveWay(&onServer, nil, mine("")); !reflect.DeepEqual(got, []string{"prefix G on the running server: copy-mode"}) || onServer.Back != nil {
		t.Fatal(got)
	}
	file := tmuxFile{"/h/.tmux.conf", "bind G last-window\n"}
	inFile := fresh()
	if got := giveWay(&inFile, []tmuxFile{file}, nil); !reflect.DeepEqual(got, []string{"prefix G in /h/.tmux.conf: bind G last-window"}) || inFile.Back != nil {
		t.Fatal(got)
	}
	chosen := fresh()
	chosen.BackChosen = true
	if giveWay(&chosen, []tmuxFile{file}, nil) != nil || chord(chosen.Back) != "G" {
		t.Fatal(chosen)
	}
	if got := hotkeyCollisions(chosen, []tmuxFile{file}, nil); !reflect.DeepEqual(got, []string{"prefix G in /h/.tmux.conf: bind G last-window"}) {
		t.Fatal(got)
	}
}

func TestTheStableLauncherIsRecordedNotTheReleaseItResolvesTo(t *testing.T) {
	root := t.TempDir()
	release := filepath.Join(root, "releases/abc123/bin")
	bin, other := filepath.Join(root, "bin"), filepath.Join(root, "other")
	for _, dir := range []string{release, bin, other} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(release, "tmt"), nil, 0o600)
	os.WriteFile(filepath.Join(other, "tmt"), nil, 0o600)
	if err := os.Symlink(filepath.Join(release, "tmt"), filepath.Join(bin, "tmt")); err != nil {
		t.Fatal(err)
	}
	if got := hotkeyLauncher(filepath.Join(release, "tmt"), other+string(os.PathListSeparator)+bin); got != filepath.Join(bin, "tmt") {
		t.Fatal(got)
	}
	if got := hotkeyLauncher(filepath.Join(release, "tmt"), ""); got != filepath.Join(release, "tmt") {
		t.Fatal(got)
	}
}

func TestGeneratedBindingsCarryNotesAndOneQuotedLauncher(t *testing.T) {
	text, err := hotkeyBindings(testKeys(), "/Users/me/.local/bin/tmt")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`bind-key -N "tmt ops popup" S display-popup -E -w 90% -h 85% "exec '/Users/me/.local/bin/tmt' ops ui --popup"`,
		`bind-key -N "tmt ops pane" B split-window -h "exec '/Users/me/.local/bin/tmt' ops ui"`,
	}
	if got := rustLines(text)[2:]; !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	withBack := testKeys()
	withBack.Back = testKey("b", KeyBack)
	backText, _ := hotkeyBindings(withBack, "/x/tmt")
	if !strings.HasSuffix(backText, `bind-key -N "tmt ops back" b run-shell "'/x/tmt' ops squad back"`+"\n") || strings.Contains(backText, "jump --lead") {
		t.Fatal(backText)
	}
	withLead := testKeys()
	withLead.Lead = testKey("J", KeyLead)
	if leadText, _ := hotkeyBindings(withLead, "/x/tmt"); !strings.HasSuffix(leadText, `bind-key -N "tmt ops lead" J run-shell "TMUX_PANE=#{pane_id} '/x/tmt' ops squad jump --lead"`+"\n") {
		t.Fatal(leadText)
	}
	if path, ok := recordedLauncher(text); !ok || path != "/Users/me/.local/bin/tmt" {
		t.Fatal(path)
	}
	for _, bad := range []string{"relative/tmt", "/a'b/tmt", "/a#b/tmt", "/a$b/tmt", "/a\"b/tmt", "/a\nb"} {
		if _, err := hotkeyBindings(testKeys(), bad); err == nil {
			t.Fatal(bad)
		}
	}
	if line, _ := hotkeyOwnedLine("/c/tmt-local/squad.tmux.conf"); line != "source-file -q '/c/tmt-local/squad.tmux.conf' # tmt ops hotkeys" {
		t.Fatal(line)
	}
}

func TestTmuxLoadsHomeThenXDGThenDotConfig(t *testing.T) {
	if got := hotkeyCandidates("/h", "/x"); !reflect.DeepEqual(got, []string{"/h/.tmux.conf", "/x/tmux/tmux.conf", "/h/.config/tmux/tmux.conf"}) {
		t.Fatal(got)
	}
	if len(hotkeyCandidates("/h", "/h/.config")) != 2 || len(hotkeyCandidates("/h", "relative")) != 2 {
		t.Fatal("xdg")
	}
}

func TestCollisionsComeFromFilesAndForeignServerBindingsOnly(t *testing.T) {
	files := []tmuxFile{{"/h/.tmux.conf", "bind S choose-session\nbind -n B send-keys x\nbind-key -T copy-mode S x\nbind-key -r -N \"my note\" B resize-pane -L\n"}}
	server := []liveKey{{true, "S", "tmt ops popup", "display-popup …"}, {true, "B", "", "split-window"}, {true, "p", "", "previous-window"}}
	want := []string{
		"prefix S in /h/.tmux.conf: bind S choose-session",
		`prefix B in /h/.tmux.conf: bind-key -r -N "my note" B resize-pane -L`,
		"prefix B on the running server: split-window",
	}
	if got := hotkeyCollisions(testKeys(), files, server); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}

func TestADirectKeyOnlyChecksTheDirectKeyTable(t *testing.T) {
	keys := testKeys()
	keys.Back = &DriverKey{Key: "M-g", Action: KeyAction{Kind: KeyGoToBoard}}
	text, _ := hotkeyBindings(keys, "/x/tmt")
	if !strings.Contains(text, `bind-key -N "tmt ops back" -T root M-g run-shell`) {
		t.Fatal(text)
	}
	got := hotkeyCollisions(keys, []tmuxFile{{"/h/.tmux.conf", "bind -n M-g last-window"}}, []liveKey{{true, "M-g", "someone else's key", "choose-tree"}})
	if !reflect.DeepEqual(got, []string{"root M-g in /h/.tmux.conf: bind -n M-g last-window"}) {
		t.Fatal(got)
	}
}

func TestPublishingGeneratedKeysDoesNotFollowALinkIntoUserConfig(t *testing.T) {
	root := t.TempDir()
	user, generated := filepath.Join(root, "tmux.conf"), filepath.Join(root, hotkeyFile)
	os.WriteFile(user, []byte("set -g mouse on\n"), 0o600)
	if err := os.Symlink(user, generated); err != nil {
		t.Fatal(err)
	}
	if err := publishHotkeys(generated, nil, "bindings\n"); err == nil || err.Code != "SQUAD_ACTION_REFUSED" {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(user); string(data) != "set -g mouse on\n" {
		t.Fatal(string(data))
	}
	if info, _ := os.Lstat(generated); info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("replaced the link")
	}
}

func TestServerListingsFromTmux33And37ParseAlike(t *testing.T) {
	commands := "bind-key -r -T prefix B       resize-pane -L\n" +
		"bind-key    -T prefix S       display-popup -E -h \"85%\" -w \"90%\" \"exec '/x y/tmt' ops ui --popup\"\n" +
		"bind-key    -T prefix p       previous-window\n" +
		"bind-key    -T root   S       send-keys x\n"
	want := []liveKey{
		{true, "B", "", "resize-pane -L"},
		{true, "S", "tmt ops popup", `display-popup -E -h "85%" -w "90%" "exec '/x y/tmt' ops ui --popup"`},
		{true, "p", "Select the previous window", "previous-window"},
	}
	for _, notes := range []string{"S       tmt ops popup\np       Select the previous window\n", " S       tmt ops popup\n p       Select the previous window\n"} {
		if got := parseLiveKeys(true, notes, commands); !reflect.DeepEqual(got, want) {
			t.Fatal(got)
		}
	}
}

func TestPublicationRechecksTheGeneratedFileBeforeReplacingIt(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, hotkeyFile)
	original, replacement := hotkeyGenerated+"\n# original\n", hotkeyGenerated+"\n# replacement\n"
	if err := publishHotkeys(path, nil, original); err != nil {
		t.Fatal(err)
	}
	if err := publishHotkeys(path, []byte(original), replacement); err != nil {
		t.Fatal(err)
	}
	if err := publishHotkeys(path, []byte(original), ""); err == nil || err.Code != "SQUAD_CONFIG_CHANGED" {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != replacement {
		t.Fatal(string(data))
	}
	if entries, _ := os.ReadDir(root); len(entries) != 1 {
		t.Fatal(entries)
	}
}

func TestBoardsRankTheCallersRoomThenRecentUse(t *testing.T) {
	room, other := "r1", "r2"
	boards := []boardPane{{pane: "%1", pid: 10, room: &other, lastUse: 9}, {pane: "%2", pid: 11, room: &room, lastUse: 1}, {pane: "%3", pid: 12, lastUse: 5}}
	rankBoards(boards, []string{room})
	if boards[0].pane != "%2" || boards[1].pane != "%1" || boards[2].pane != "%3" {
		t.Fatal(boards)
	}
	if _, ok := decodeBoardPane(decodeText(t, `{"server":"s","pane":"%1","pid":4294967296,"room":null,"last_use":1}`)); ok {
		t.Fatal("an out-of-range pid decoded")
	}
}

func TestACallersMatchingBoardTakesPrecedenceOverANewerUnscopedBoard(t *testing.T) {
	board := func(pid uint32, room string, lastUse uint64) boardPane {
		b := boardPane{server: "test", pane: "%" + formatUint(uint64(pid)), pid: pid, lastUse: lastUse}
		if room != "" {
			b.room = &room
		}
		return b
	}
	boards := []boardPane{board(1, "", 40), board(2, "a", 10), board(3, "b", 30), board(4, "a", 20)}
	pids := func() []uint32 {
		var out []uint32
		for _, b := range boards {
			out = append(out, b.pid)
		}
		return out
	}
	rankBoards(boards, []string{"a"})
	if got := pids(); !reflect.DeepEqual(got, []uint32{4, 2, 1, 3}) {
		t.Fatal(got)
	}
	rankBoards(boards, nil)
	if got := pids(); !reflect.DeepEqual(got, []uint32{1, 3, 4, 2}) {
		t.Fatal(got)
	}
}
