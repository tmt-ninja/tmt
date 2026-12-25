package api

import "testing"

const claudeQuestionScreen = `⏺ I need one decision.

────────────────────────────────────────
 ☐ Database

Which database should the new order history use?

❯ 1. Keep PostgreSQL
     No migration, slower history search
  2. Move to ClickHouse
     Fast search
  3. Type something.
────────────────────────────────────────
  4. Chat about this

Enter to select · ↑/↓ to navigate · Esc to cancel
`

const claudePermissionScreen = `────────────────────────────────────────
 Bash command

   terraform apply -target=module.cdn
   Apply the CDN change

 Do you want to proceed?
 ❯ 1. Yes
   2. Yes, and don't ask again for terraform apply commands in /work
   3. No

 Esc to cancel · Tab to amend
`

const codexApprovalScreen = "\x1b[1m• Ran git status\x1b[0m\n\n  Would you like to run the following command?\n\n  Reason: needs the network\n\n  $ go mod download\n\n  1. Yes, proceed (y)\n\x1b[36m› 2. Yes, and don't ask again for this command (p)\x1b[0m\n  3. No, and tell Codex what to do differently (esc)\n\n  Press enter to confirm or esc to cancel\n"

func TestGlanceReadsEveryProvidersMenu(t *testing.T) {
	question := glancePane(claudeQuestionScreen).Menu
	if question == nil || question.Title != "Which database should the new order history use?" || question.Tabs != "☐ Database" ||
		len(question.Options) != 4 || !question.Options[0].Cursor || question.Options[1].Description != "Fast search" || !question.Options[2].Text {
		t.Fatalf("question: %+v", question)
	}
	permission := glancePane(claudePermissionScreen).Menu
	if permission == nil || permission.Title != "Do you want to proceed?" || len(permission.Options) != 3 || len(permission.Body) != 4 {
		t.Fatalf("permission: %+v", permission)
	}
	approval := glancePane(codexApprovalScreen).Menu
	if approval == nil || len(approval.Options) != 3 || !approval.Options[1].Cursor || approval.Title != "$ go mod download" {
		t.Fatalf("approval: %+v", approval)
	}
}

func TestGlanceMenuStateFollowsChecksAndNotTheCursor(t *testing.T) {
	screen := func(first, second string) *paneMenu {
		return glancePane("Pick\n\n" + first + "\n" + second + "\n    Submit\n\nEnter to select · Esc to cancel").Menu
	}
	open, moved, checked := screen("❯ 1. [ ] A", "  2. [ ] B"), screen("  1. [ ] A", "❯ 2. [ ] B"), screen("❯ 1. [✔] A", "  2. [ ] B")
	if open == nil || moved == nil || checked == nil || len(open.Options) != 3 || open.State != moved.State || open.ID != checked.ID || open.State == checked.State {
		t.Fatalf("open %+v moved %+v checked %+v", open, moved, checked)
	}
}

func TestGlanceTakesNoPromptOrReplyForAMenu(t *testing.T) {
	for name, screen := range map[string]string{
		"a list typed at the prompt": "────\n❯ 1. fix the test\n  2. push\n────\n  Opus · esc to interrupt",
		"a list in a reply":          "⏺ Two ways:\n  1. A\n  2. B\n\n❯ \n",
		"two cursors":                "❯ 1. A\n❯ 2. B\nEsc to cancel",
	} {
		if menu := glancePane(screen).Menu; menu != nil {
			t.Errorf("%s: %+v", name, menu)
		}
	}
}

func TestGlanceReadsTheStatusLine(t *testing.T) {
	for screen, want := range map[string]paneGlance{
		"· Unraveling… (2m 52s · ↓ 9.7k tokens)\n  ⎿  Tip\n────\n❯ \n────\n": {Phase: "working", Status: "Unraveling… (2m 52s · ↓ 9.7k tokens)"},
		"✻ Compacting conversation… (31s)\n────\n❯ \n":                       {Phase: "compacting", Status: "Compacting conversation… (31s)"},
		"• Working (12s • esc to interrupt)\n\n› \n":                         {Phase: "working", Status: "Working (12s • esc to interrupt)"},
		"✻ Brewed for 41s\n\n❯ \n":                                           {},
	} {
		got := glancePane(screen)
		if got.Mark = ""; got != want {
			t.Errorf("%q: %+v", screen, got)
		}
	}
}

// Synthetic screens from the reported interaction. No customer data.
func TestScopedPermission(t *testing.T) {
	const header = "──────────────\nPermission required\nSpreadsheet · Read sheet\n"
	const hint = "\nTab to navigate · Enter to select"
	read := func(s string) *paneMenu { return glancePane(header + s).Menu }
	start := read("❯ Permission [ Allow once ▾ ]\n[ Reject ] [ Allow ]" + hint)
	moved := read("Permission [ Allow once ▾ ]\n[ Reject ] ❯ [ Allow ]" + hint)
	changed := read("Permission [ Always allow ▾ ]\n[ Reject ] ❯ [ Allow ]" + hint)
	picker := read("Permission [ Allow once ▾ ]\n❯ Allow once\nAlways allow\n[ Reject ] [ Allow ]\n↑/↓ to navigate · Enter to select")
	if start == nil || moved == nil || changed == nil || picker == nil || !start.tabOrder || start.State != moved.State || changed.State == start.State || picker.State == start.State || len(picker.Options) != 2 || picker.Scope != "picker" || !moved.Options[2].Cursor {
		t.Fatalf("%+v %+v %+v %+v", start, moved, changed, picker)
	}
	for _, s := range []string{"Permission [ Allow once ▾ ]\n[ Reject ] [ Allow ]" + hint, "❯ Permission [ Allow once ▾ ]\n[ Reject ] ❯ [ Allow ]" + hint, "❯ Permission [ Allow once ▾ ]\n[ Reject ] [ Allow ]\nUnknown keys"} {
		if m := read(s); m == nil || m.Scope != "terminal" {
			t.Fatalf("unsafe fallback %+v", m)
		}
	}
	if glancePane("Permission required\nExample\n❯ Permission [ Allow once ▾ ]\n[ Reject ] [ Allow ]"+hint).Menu != nil {
		t.Fatal("bare example became a permission")
	}
}

func TestGlanceMarkFollowsNewOutputAndNotTimers(t *testing.T) {
	mark := func(output, status, below string) string {
		glance := glancePane("⏺ Reading\n" + output + "\n\n✻ Churning… (" + status + ")\n\n────\n❯ \n────\n" + below)
		if glance.Phase != "working" || glance.Mark == "" {
			t.Fatalf("glance: %+v", glance)
		}
		return glance.Mark
	}
	first := mark("one", "58s · ↓ 495 tokens", "5h 60%")
	if mark("one", "1m 2s · ↓ 495 tokens", "5h 59%") != first {
		t.Fatal("a timer or the footer is not new output")
	}
	if mark("two", "58s · ↓ 495 tokens", "5h 60%") == first || mark("one", "58s · ↓ 716 tokens", "5h 60%") == first {
		t.Fatal("new output or tokens are new")
	}
	if glancePane(codexApprovalScreen).Mark != "" {
		t.Fatal("a menu is not work")
	}
}

func TestGlanceStartKnowsTheProvidersFirstQuestions(t *testing.T) {
	for screen, want := range map[string]string{
		" Do you trust the files in this folder?\n\n /work\n\n ❯ 1. Yes, proceed\n   2. No, exit\n":                 "trust",
		" Quick safety check: Is this a project you created or one you trust?\n\n ❯ 1. Yes, I trust this folder\n":  "trust",
		"> You are in /work\n\n  Do you trust the contents of this\n  directory? Working with untrusted contents\n": "trust",
		" Select login method:\n\n ❯ 1. Claude account with subscription\n":                                         "sign-in",
		"  Welcome to Codex\n\n› 1. Sign in with ChatGPT\n  2. Provide your own API key\n":                          "sign-in",
		"› Ask Codex to do anything\n\n  ? for shortcuts\n":                                                         "",
		" Do you trust the files in this folder?\n Select login method:\n":                                          "",
		"READY claude\n": "",
		"⏺ The login page needs a sign-in button and a trust badge.\n": "",
	} {
		if got := glanceStart(screen); got != want {
			t.Errorf("%q = %q", screen, got)
		}
	}
}
