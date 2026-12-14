package ops

import (
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func pressKey(app *boardApp, kind tui.KeyCodeKind, modifiers tui.KeyModifiers) {
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: kind}, Modifiers: modifiers, Kind: tui.KeyPress})
}

func drawSized(app *boardApp, width, height uint16) {
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, width, height)))
}

// pasteCase is composer/paste/tests.rs capture_case for the composer pastes.
func pasteCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	app := sceneBoard(t, look)
	for _, squad := range app.view.home.workspace.Roster.Squads {
		if app.view.home.workspace.SquadLooks == nil {
			app.view.home.workspace.SquadLooks = map[string]Look{}
		}
		app.view.home.workspace.SquadLooks[squad.RoomID] = look
	}
	if scene == "paste-ascii" {
		app.asciiGlyphs = true
	}
	if scene == "paste-terminal-ten" || scene == "paste-terminal-eleven" {
		pressKey(app, tui.KeyEnter, 0)
		lines := 10
		if scene == "paste-terminal-eleven" {
			lines = 11
		}
		app.paste(strings.Join(slicesRepeat("content line", lines), "\r\n") + "\r\n")
		drawSized(app, width, height)
		return app
	}
	if strings.HasPrefix(scene, "paste-form-") {
		app.input = &boardInput{prompt: "Message form", compose: composeTalk, to: "worker", squad: "product"}
		app.paste(strings.Repeat("form source 漢字\r\n", 11))
		if scene == "paste-form-expanded" {
			app.key(tui.KeyEvent{Code: tui.CharKey('p'), Modifiers: tui.KeyModControl, Kind: tui.KeyPress})
		}
		drawSized(app, width, height)
		return app
	}
	pressKey(app, tui.KeyEnter, 0)
	app.paste("before ")
	source := strings.Repeat("x", 1123)
	if scene == "paste-preview" || scene == "paste-scrolled" {
		var lines []string
		for index := range 100 {
			lines = append(lines, "source line "+pad3(index))
		}
		source = strings.Join(lines, "\r\n")
	}
	app.paste(source)
	switch scene {
	case "paste-mixed", "paste-removed", "paste-retained", "paste-ascii":
		app.paste(" between ")
		app.paste(strings.Join(slicesRepeat("second source", 11), "\n"))
		app.paste(" after")
	}
	if scene == "paste-selected" {
		pressKey(app, tui.KeyLeft, tui.KeyModShift)
	}
	drawSized(app, width, height)
	switch scene {
	case "paste-preview", "paste-scrolled", "paste-preview-insert", "paste-preview-refused", "paste-preview-insert-tiny":
		app.previewPasteAtCursor()
		drawSized(app, width, height)
		switch scene {
		case "paste-scrolled":
			pressKey(app, tui.KeyPageDown, 0)
		case "paste-preview-refused":
			app.paste(strings.Repeat("x", messageLimit))
			drawSized(app, width, height)
		case "paste-preview-insert", "paste-preview-insert-tiny":
			app.paste(" inserted 漢字\r\n")
			drawSized(app, width, height)
		}
	case "paste-removed":
		hit := app.composer.pasteHits[len(app.composer.pasteHits)-1]
		app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.remove.X, Row: hit.remove.Y})
	case "paste-retained":
		pressKey(app, tui.KeyEsc, 0)
	}
	return app
}

func pad3(index int) string { s := itoa(index); return strings.Repeat("0", 3-len(s)) + s }

func slicesRepeat(text string, count int) []string {
	out := make([]string, count)
	for index := range out {
		out[index] = text
	}
	return out
}

// quoteCase is composer/tests.rs quote_capture_case.
func quoteCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	app := sceneBoard(t, look)
	app.view.home.workspace.SquadLooks = nil
	pressKey(app, tui.KeyEnter, 0)
	switch scene {
	case "quote-caret-middle", "quote-tiny":
		app.paste("aaaa\nlater line kept")
		pressKey(app, tui.KeyHome, tui.KeyModControl)
		pressKey(app, tui.KeyRight, 0)
		app.addChatQuote("worker", "First question?\nThe complete selected passage.")
	case "quote-two", "quote-three", "quote-remove-middle":
		count := 3
		if scene == "quote-two" {
			count = 2
		}
		for n := 1; n <= count; n++ {
			app.addChatQuote("worker", "Question "+itoa(n)+": keep the reply inline?")
			if scene != "quote-remove-middle" && n < count {
				app.paste("Answer " + itoa(n) + ".")
			}
		}
	case "quote-exact":
		author, ok := app.quoteAuthor(sceneMember)
		if !ok {
			author = "response"
		}
		text := "Exact **raw** source\n\n漢字 é\n"
		key := messageKey{sender: "owner", lead: sceneMember, squad: "team", request: "req-private-quote-source", kind: exchangeReply}
		if !app.input.insertQuote(text, author, quoteSource{exact: true, key: key, end: len(text)}) {
			t.Fatal("the exact quote inserts")
		}
		app.paste("My note on this passage.")
	case "quote-preview":
		var lines strings.Builder
		for n := 1; n <= 30; n++ {
			lines.WriteString("Full selected source line " + itoa(n) + "\r\n")
		}
		app.addChatQuote("worker", lines.String())
	case "quote-mixed":
		app.insertDropped([]droppedFile{{path: "/fixture/spec.txt", size: 4096}})
		app.jobs = nil
		app.paste(strings.Repeat("pasted source ", 100))
		app.addChatQuote("worker", "How do the sources fit together?")
		app.paste("My answer.")
	case "quote-empty":
		app.addChatQuote("worker", "A selected passage with its full source.")
	default:
		t.Fatalf("unknown quote capture %s", scene)
	}
	drawSized(app, width, height)
	if scene == "quote-preview" || scene == "quote-remove-middle" {
		hits := app.composer.pasteHits
		hit := hits[0]
		area := hit.area
		if scene == "quote-remove-middle" {
			for _, each := range hits {
				if strings.Contains(each.label, "Question 2") {
					hit = each
				}
			}
			area = hit.remove
		}
		app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: area.X, Row: area.Y})
	}
	return app
}

// fileCase is composer/files/tests.rs capture_case.
func fileCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	app := sceneBoard(t, look)
	if app.view.home.workspace.SquadLooks == nil {
		app.view.home.workspace.SquadLooks = map[string]Look{}
	}
	for _, squad := range app.view.home.workspace.Roster.Squads {
		app.view.home.workspace.SquadLooks[squad.RoomID] = look
	}
	if scene == "file-ascii" {
		app.asciiGlyphs = true
	}
	pressKey(app, tui.KeyEnter, 0)
	app.paste("check ")
	shot := droppedFile{path: "/oracle/shots/screenshot.png", size: 312 * 1024}
	dropped := []droppedFile{shot}
	if scene == "file-mixed" || scene == "file-ascii" {
		dropped = append(dropped, droppedFile{path: "/oracle/notes/my notes.md", size: 4096},
			droppedFile{path: "/oracle/data/a-very-long-file-name-that-clips-the-chip-in-narrow-widths.json", size: 1536 * 1024})
	}
	app.insertDropped(dropped)
	// The probes are this fixture's own deliveries.
	app.jobs = nil
	if scene != "file-pending" {
		app.applyFileInfo(shot.path, fileHead{dims: &[2]uint32{1200, 800}, kind: "image/png"})
	}
	app.paste("thanks")
	drawSized(app, width, height)
	return app
}

// reportedPath is markdown.rs reported::PATH, a reported message whose
// quoted screenshot path must stay one file link; the Chinese prose is the
// report's exact text.
const reportedPath = "奇怪為什麼我剛才送給你的訊息在tui chat render出來長這樣 '/var/folders/dd/bs0t1qsx01q5tv2ft5jftw500000gn/T/TemporaryItems/NSIRD_screencaptureui_WKlpZN/Screenshot 2026-10-24 at 10.41.26.png' "

// fileLinkCase is member_links/tests.rs capture_file_case.
func fileLinkCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	app := sceneBoard(t, look)
	app.focus = 1
	response := reportedPath
	switch scene {
	case "file-inert":
		response = "Code: `/tmp/file_name.rs`\nRelative: src/file_name.rs\nWord: prefix/tmp/file_name.rs\nURL: https://example.com/file_name.rs"
	case "file-sent":
		response = "A previous answer."
	}
	app.view.replies = []*Object{Obj("recipientId", sceneMember, "requestId", "file-scene", "response", response)}
	app.view.home.workspace.SquadLooks = nil
	drawSized(app, width, height)
	if scene == "file-sent" {
		owner := app.conversationFinals()
		if owner == nil {
			t.Fatal("visible capture owner")
		}
		send, _ := Decode([]byte(`{"requestId":"file-sent","preparedAtMs":` + strconv.FormatUint(nowMS(), 10) + `,
			"text":"Before '/tmp/my screenshot_file.png' after ","truncated":false,"mode":"passthrough",
			"messageState":{"state":"delivered","reason":{"text":"delivered"}},"passthrough":{"state":"pending"}}`))
		app.applySent(sentKey(*owner), []*Object{send.(*Object)}, nil)
		drawSized(app, width, height)
	}
	if scene == "file-popover" || scene == "file-full" {
		var hit *linkHit
		for index := range app.links.hits {
			if app.links.hits[index].target.kind == linkFile {
				hit = &app.links.hits[index]
				break
			}
		}
		if hit == nil {
			t.Fatal("the file link is painted")
		}
		if scene == "file-full" {
			app.showDestination(hit.target, hit.area)
		} else {
			app.filePopover(hit.target.value, hit.area)
		}
	}
	return app
}

// linkPopoverCase is member_links/popover.rs capture_case for link-*.
func linkPopoverCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	url := "https://docs.example.com/guides/getting-started/installing-the-board?ref=chat&section=links"
	app := sceneBoard(t, look)
	app.opener = []string{"oracle-open", "{url}"}
	app.view.replies = []*Object{Obj("recipientId", sceneMember, "requestId", "link-scene", "response", "Read [the install guide]("+url+") before you start.")}
	if app.view.home.workspace.SquadLooks == nil {
		app.view.home.workspace.SquadLooks = map[string]Look{}
	}
	for _, squad := range app.view.home.workspace.Roster.Squads {
		app.view.home.workspace.SquadLooks[squad.RoomID] = look
	}
	app.focus = 1
	drawSized(app, width, height)
	var area *tui.Rect
	for _, hit := range app.links.hits {
		if hit.target.kind == linkURL {
			area = &hit.area
			break
		}
	}
	if area == nil {
		t.Fatal("the link is painted at this width")
	}
	app.openURLLink(linkHit{area: *area, surface: *area, target: linkTarget{kind: linkURL, value: url}, reader: true})
	switch scene {
	case "link-no-browser":
		app.menu.entries = app.linkEntries(url, false)
		app.menu.selected = 2
	case "link-full":
		app.menu = nil
		app.showDestination(linkTarget{kind: linkURL, value: url}, *area)
	}
	drawSized(app, width, height)
	return app
}

// commandReaderCase is member_links/command_popover.rs capture_case
// without opening the command.
func commandReaderCase(t *testing.T, look Look, response string) *boardApp {
	app := sceneBoard(t, look)
	app.references.agents = map[string]inventoryAgent{sceneMember: {name: "worker", canonical: "worker"}}
	app.view.home.workspace.SquadLooks = nil
	app.view.replies = []*Object{Obj("recipientId", sceneMember, "requestId", "command-scene", "response", response)}
	app.focus = 1
	return app
}

func TestFenceStripIdentity(t *testing.T) {
	body := "make test"
	fence := mdFence{body: &body, command: &body}
	strip := func() []paintedLink {
		_, links, ok := buildFenceStrip(fence, 40, 0, Look{}, true)
		if !ok || len(links) != 2 || links[0].target.kind != linkFenceRun || links[1].target.kind != linkFenceCopy {
			t.Fatal("expected Run and Copy on the strip")
		}
		if links[0].target.fence == nil || links[0].target.fence != links[1].target.fence {
			t.Fatal("Run and Copy must identify the same strip")
		}
		return links
	}
	first, second := strip(), strip()
	if first[1].target.equal(second[1].target) {
		t.Fatal("copying one strip must not mark another identical strip")
	}
}

// fenceCase is member_links/tests.rs capture_fence_case.
func fenceCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	app := commandReaderCase(t, look, "Try this:\n\n```sh\nmake test\n```\n\nThen review the output.")
	drawSized(app, width, height)
	var hit *linkHit
	for index := range app.links.hits {
		if app.links.hits[index].target.kind == linkFenceCopy {
			hit = &app.links.hits[index]
			break
		}
	}
	if hit == nil {
		t.Fatal("visible fence control")
	}
	switch scene {
	case "talk-fence-copy-focus":
		focused := *hit
		app.links.focused = &focused
	case "talk-fence-copied":
		app.fenceCopied(hit.target.fence, 1)
	}
	return app
}

// commandCase is member_links/popover.rs capture_case for command-popover
// and command-forms.
func commandCase(t *testing.T, scene string, look Look, width, height uint16) *boardApp {
	if scene == "command-forms" {
		return commandReaderCase(t, look, "Run `！ pwd`.\n\n~~~bash\nprintf first\nprintf second\n~~~\n\n```console\n$ ls -l\n! output\n$ whoami\n```")
	}
	app := commandReaderCase(t, look, "Please run `! printf '%s' 'hello from the terminal'`.")
	terminal := func(n int, busy bool, program *string) listedTerminal {
		return listedTerminal{id: "term_" + strings.Repeat(itoa(n), 32), socket: map[bool]string{false: "/tmp/oracle-inert-terminal.sock", true: "/tmp/oracle-inert-busy.sock"}[busy],
			busy: busy, createdMS: uint64(n), shell: ptr("sh"), program: program}
	}
	app.terminals.listed(sceneMember, terminalList{terminals: []listedTerminal{terminal(1, false, nil), terminal(2, true, ptr("build"))}}, 0)
	drawSized(app, width, height)
	for _, hit := range app.links.hits {
		if hit.target.kind == linkCommand {
			app.commandPopover(*hit.target.command, hit.area)
			drawSized(app, width, height)
			if scene == "command-prefilled" {
				pressKey(app, tui.KeyEnter, 0)
				resolveRunTarget(t, app)
				drawSized(app, width, height)
			}
			return app
		}
	}
	t.Fatal("the command is painted")
	return nil
}
