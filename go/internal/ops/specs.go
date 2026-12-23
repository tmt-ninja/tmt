// Ops command grammar.

package ops

import "github.com/tmt-ninja/tmt/go/internal/clistyle"

var specDeleteSquad = CommandSpec{
	Name:    "delete",
	Summary: "Delete a squad and move its agents to Common pool",
	Details: "Agents keep running and room history is kept. Use --print to see who moves. Noninteractive deletion requires --yes.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad delete product --print", Note: "Review a squad deletion"},
		{Command: "tmt ops squad delete product --yes", Note: "Delete the reviewed squad"},
	},
}

var specRename = CommandSpec{
	Name:    "rename",
	Summary: "Rename a squad while retaining its room and history",
	Details: "A partial result retains the renamed room and prints an explicit repair command; no automatic retry or room-name rollback.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad rename product platform", Note: "Rename a squad"},
		{Command: "tmt ops squad rename product platform --room-id 44444444-4444-4444-8444-444444444444 --repair", Note: "Repair the retained Ops step"},
	},
}

var specConfig = CommandSpec{
	Name:    "config",
	Summary: "Inspect effective Squad board settings",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad config show", Note: "Inspect board defaults and their sources"},
	},
}

var specChecklist = CommandSpec{
	Name:    "checklist",
	Summary: "Operate manually authored room-owned checklists",
	Details: "Explicit UUIDs and exact revisions; no actor override or implicit dispatch. Outcome Unknown never authorizes blind replay.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist ls --room 44444444-4444-4444-8444-444444444444", Note: "Read a checklist"},
	},
}

var specChecklistLs = CommandSpec{
	Name:    "ls",
	Summary: "List checklist items without initializing storage",
	Details: "Archive, completion and assignee filters project the authored inventory; they never replace it.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist ls --room 44444444-4444-4444-8444-444444444444", Note: "Read an exact room"},
	},
}

var specChecklistEvents = CommandSpec{
	Name:    "events",
	Summary: "Read what changed in a checklist, oldest first",
	Details: "One row per applied change: who, when, what and the resulting revision, never a title or body. --after takes the last event id already seen (0 reads from the beginning); `nextCursor` is the id to pass next. `gap` says history before the cursor may be missing: `legacy` for changes made before the log existed, `pruned` for events retention removed (30 days or the newest 1000 per room).",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist events --room 44444444-4444-4444-8444-444444444444", Note: "Read the log from the beginning"},
		{Command: "tmt ops squad checklist events --room 44444444-4444-4444-8444-444444444444 --after 12", Note: "Continue after the last event seen"},
	},
}

var specChecklistAdd = CommandSpec{
	Name:    "add",
	Summary: "Add an item to your own conversation checklist",
	Details: "Acts as the calling agent on its own list; the room comes from your squad (--room when you are on several). Prints the item as #Title (short id).",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist add 'Rerun P02 on the final head'", Note: "Add an item"},
		{Command: "tmt ops squad checklist add 'Read the design' --reference https://example.org/design", Note: "Add with a link"},
	},
}

var specChecklistDone = CommandSpec{
	Name:    "done",
	Summary: "Mark an item of your own conversation checklist done",
	Details: "ITEM is the short id from #Title (3f2a), another unique UUID prefix of at least 4 hex characters, or the full UUID. Complete only items you own or were asked to; never another person's.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist done 3f2a", Note: "Complete an item"},
	},
}

var specChecklistShow = CommandSpec{
	Name:    "show",
	Summary: "Show one exact checklist item",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist show --room 44444444-4444-4444-8444-444444444444 --checklist 55555555-5555-4555-8555-555555555555 --item 66666666-6666-4666-8666-666666666666", Note: "Inspect one item"},
	},
}

var specChecklistCreate = CommandSpec{
	Name:    "create",
	Summary: "Create an open item with supplied frozen UUIDs",
	Details: "An initial assignee requires manager permission, including self-assignment. References are inert HTTP(S) provenance.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist create 'Review the queue' --room 44444444-4444-4444-8444-444444444444 --checklist 55555555-5555-4555-8555-555555555555 --item 66666666-6666-4666-8666-666666666666 --expect-inventory absent", Note: "Create the first unassigned item"},
	},
}

var specChecklistEdit = CommandSpec{
	Name:    "edit",
	Summary: "Edit only supplied title, body or reference fields",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist edit --room 44444444-4444-4444-8444-444444444444 --checklist 55555555-5555-4555-8555-555555555555 --item 66666666-6666-4666-8666-666666666666 --expect-revision 1 --title 'Review the release'", Note: "Edit against a reviewed revision"},
	},
}

var specChecklistAssign = CommandSpec{
	Name:    "assign",
	Summary: "Assign an unarchived item to an exact active member UUID",
	Details: "Requires manager permission.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist assign --room 44444444-4444-4444-8444-444444444444 --checklist 55555555-5555-4555-8555-555555555555 --item 66666666-6666-4666-8666-666666666666 --expect-revision 1 --assignee 77777777-7777-4777-8777-777777777777", Note: "Choose an active member"},
	},
}

var specChecklistUnassign = CommandSpec{
	Name:    "unassign",
	Summary: "Clear assignment without resolving the former assignee",
	Details: "Requires manager permission.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist unassign --room 44444444-4444-4444-8444-444444444444 --checklist 55555555-5555-4555-8555-555555555555 --item 66666666-6666-4666-8666-666666666666 --expect-revision 1", Note: "Clear an assignment"},
	},
}

var specChecklistComplete = CommandSpec{
	Name:    "complete",
	Summary: "Complete an unarchived item without dispatch or attention changes",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist complete --room 44444444-4444-4444-8444-444444444444 --checklist 55555555-5555-4555-8555-555555555555 --item 66666666-6666-4666-8666-666666666666 --expect-revision 7", Note: "Acknowledge revision seven as revision eight"},
	},
}

var specChecklistReopen = CommandSpec{
	Name:    "reopen",
	Summary: "Reopen an unarchived item",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist reopen --room 44444444-4444-4444-8444-444444444444 --checklist 55555555-5555-4555-8555-555555555555 --item 66666666-6666-4666-8666-666666666666 --expect-revision 8", Note: "Reopen against its exact revision"},
	},
}

var specChecklistArchive = CommandSpec{
	Name:    "archive",
	Summary: "Archive an item while retaining content, completion and order",
	Details: "Requires manager permission; archived items must be explicitly restored before editing.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist archive --room 44444444-4444-4444-8444-444444444444 --checklist 55555555-5555-4555-8555-555555555555 --item 66666666-6666-4666-8666-666666666666 --expect-revision 8", Note: "Archive one item"},
	},
}

var specChecklistRestore = CommandSpec{
	Name:    "restore",
	Summary: "Restore an archived item without changing completion or order",
	Details: "Requires manager permission.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist restore --room 44444444-4444-4444-8444-444444444444 --checklist 55555555-5555-4555-8555-555555555555 --item 66666666-6666-4666-8666-666666666666 --expect-revision 9", Note: "Restore one item"},
	},
}

var specChecklistDelete = CommandSpec{
	Name:    "delete",
	Summary: "Delete an exact item and retain its minimal tombstone",
	Details: "Requires manager permission and matching item/revision confirmation. UUIDs cannot be reused; Unknown remains Unknown after readback.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist delete --room 44444444-4444-4444-8444-444444444444 --checklist 55555555-5555-4555-8555-555555555555 --item 66666666-6666-4666-8666-666666666666 --expect-revision 9 --expect-inventory 1 --confirm-item 66666666-6666-4666-8666-666666666666 --confirm-revision 9", Note: "Confirm the exact item and revision"},
	},
}

var specChecklistReorder = CommandSpec{
	Name:    "reorder",
	Summary: "Reorder all nondeleted items including archived items",
	Details: "Requires manager permission; a filtered item array is not the authored inventory.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad checklist reorder --room 44444444-4444-4444-8444-444444444444 --checklist 55555555-5555-4555-8555-555555555555 --expect-inventory 1 --order '[\"66666666-6666-4666-8666-666666666666\"]'", Note: "Submit the full reviewed order"},
	},
}

var specDigest = CommandSpec{
	Name:    "digest",
	Summary: "Show, set or clear a member digest window",
	Details: "Showing, setting and clearing digest all require the recorded user or the current squad lead. Whole s/m/h segments from 1s through 24h; no recurring cadence. Revision conflicts require reload and retry.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad digest worker 30m", Note: "Digest for thirty minutes"},
		{Command: "tmt ops squad digest worker", Note: "Inspect the current policy"},
		{Command: "tmt ops squad digest worker off", Note: "Clear digest"},
	},
}

var specDigestSuggest = CommandSpec{
	Name:    "suggest",
	Summary: "Suggest a plan change as the Digest owner; the person applies it in Ops Activity",
	Details: "Only the Digest owner chosen in Ops Activity may suggest. Core previews the changed plan to check it; nothing changes until the person presses Apply. Fields: state, receiving (auto, direct, batch:<minutes>, urgent, hold), sending, routine, talkLimit (count or unlimited); inherit removes a field.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad digest suggest --plan 'Codex saver' --set receiving=batch:10 --set talkLimit=12 --note 'go-3 and go-4 averaged 14 talks/h'", Note: "Batch more and cap talks"},
	},
}

var specDigestSuggestions = CommandSpec{
	Name:    "suggestions",
	Summary: "List the Digest owner and its open and settled suggestions",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad digest suggestions --json", Note: "See what was applied"},
	},
}

var specCron = CommandSpec{
	Name:    "cron",
	Summary: "Manage time-based Squad jobs",
	Details: "Jobs send normal messages by default. Set routine checks to low so Digest can deliver them with other work. Members can add, edit, pause, resume and remove their own jobs in their own squad. Other members' jobs, reassignment, send now and other squads' jobs stay with the recorded user or that squad's lead; a refusal names them. The lead is notified of member changes when possible. Jobs are stored separately from ops.toml; no run results or catch-up.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron ls", Note: "List jobs across every squad"},
	},
}

var specCronLs = CommandSpec{
	Name:    "ls",
	Summary: "List jobs, owners and future slots",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron ls --squad product", Note: "List one squad's jobs"},
	},
}

var specCronShow = CommandSpec{
	Name:    "show",
	Summary: "Show a job's full message and next three slots",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron show product c1", Note: "Inspect one job"},
	},
}

var specCronAdd = CommandSpec{
	Name:    "add",
	Summary: "Create a time-based job for a squad member",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron add product worker --every 30m --priority low 'Review the queue'", Note: "Schedule a routine check"},
		{Command: "tmt ops squad cron add product worker --at 09:00 --on weekdays 'Review the queue'", Note: "Schedule a weekday reminder"},
		{Command: "tmt ops squad cron add product worker --cron '0 */3 * * *' 'Review the queue'", Note: "Use five-field cron syntax"},
	},
}

var specCronEdit = CommandSpec{
	Name:    "edit",
	Summary: "Change a job's message, priority or schedule",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron edit product c1 --priority low --max-wait 15m", Note: "Limit the wait for a routine check"},
	},
}

var specCronRm = CommandSpec{
	Name:    "rm",
	Summary: "Remove a job; retain its id counter and exchange history",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron rm product c1", Note: "Remove one job"},
	},
}

var specCronPause = CommandSpec{
	Name:    "pause",
	Summary: "Pause a job and record who paused it",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron pause product c1", Note: "Pause one job"},
	},
}

var specCronResume = CommandSpec{
	Name:    "resume",
	Summary: "Resume a job with a current owner",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron resume product c1", Note: "Resume one job"},
	},
}

var specCronReassign = CommandSpec{
	Name:    "reassign",
	Summary: "Assign a job to another member, retaining its pause",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron reassign product c1 reviewer", Note: "Choose a new owner"},
	},
}

var specCronSend = CommandSpec{
	Name:    "send",
	Summary: "Send a job's exact message once now without changing its schedule",
	Details: "Requires the recorded user or the squad's lead. Paused jobs may be sent; jobs without an owner must be reassigned.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron send product c1", Note: "Send one job now"},
	},
}

var specCronRun = CommandSpec{
	Name:    "run",
	Summary: "Keep the Squad cron clock running here until Ctrl-C",
	Details: "Only one clock holds the lease. Startup and takeover start at now; periods without a clock are never caught up. Scheduled requests are anonymous.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron run", Note: "Keep the clock in this pane"},
	},
}

var specCronTick = CommandSpec{
	Name:    "tick",
	Summary: "Send scheduled slots from the last sixty seconds, then exit",
	Details: "Requires the clock lease. Repeated ticks reuse slot operation IDs; no run results are stored.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron tick", Note: "Run one clock pass"},
	},
}

var specCronClock = CommandSpec{
	Name:    "clock",
	Summary: "Show read-only clock lease evidence: pane, pid and since",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron clock", Note: "Find the current clock"},
	},
}

var specCronIdleScan = CommandSpec{
	Name:    "idle-scan",
	Summary: "Look once for members idle past their squad's alert and tell the lead",
	Details: "Core's background clock runs this every minute while an idle alert is on. An alert that was already sent is not sent again.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad cron idle-scan --json", Note: "Run one scan"},
	},
}

var specConfigShow = CommandSpec{
	Name:    "show",
	Summary: "Show effective board settings and where they come from",
	Details: "Read-only. Configured commands are displayed, never executed.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad config show --squad product", Note: "Inspect one squad"},
		{Command: "tmt ops squad config show --tab all --json", Note: "Inspect an aggregate tab as JSON"},
	},
}

var specConfigSet = CommandSpec{
	Name:    "set",
	Summary: "Validate and save one simple Squad setting",
	Details: "Uses ops.toml only. Refuses changed files and read-only settings. Lists use JSON array syntax.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad config set board.refresh 10s --squad product", Note: "Set one squad’s refresh interval"},
		{Command: "tmt ops squad config set board.hidden_columns '[\"pr_link\"]' --squad product", Note: "Hide a positional track without changing the grid"},
	},
}

var specRoot = CommandSpec{
	Name:    "ops",
	Summary: "TMT Ops: squads and a terminal board",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops ui", Note: "Open the board"},
		{Command: "tmt ops squad ls", Note: "List squad members"},
	},
}

var specSquad = CommandSpec{
	Name:    "squad",
	Summary: "Manage squads and their members (alias: sq)",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad init product", Note: "Create a squad"},
		{Command: "tmt ops squad ls", Note: "List every member"},
	},
}

var specInit = CommandSpec{
	Name:    "init",
	Summary: "Create the squad room squad-<name>; never asks anything",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad init product", Note: "Create a squad"},
		{Command: "tmt ops squad init product --me ada", Note: "Create one and set your name, for a script"},
	},
}

var specMe = CommandSpec{
	Name:    "me",
	Summary: "Show or set which identity is you (for ◆ waiting on you)",
	Details: "Your name is Core's user.name setting (default: your OS login name); this\nsets it, like tmt config set user.name ada --global. Without a user name, ◆ uses the saved\nidentity bound to your pane, and the board's talk, answer and annotate act as the pane's identity.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad me", Note: "See who you are"},
		{Command: "tmt ops squad me ada", Note: "Set your name"},
	},
}

var specLead = CommandSpec{
	Name:    "lead",
	Summary: "Choose or clear a lead, then preview publishing all Ops leads to Core",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad lead sol", Note: "Make sol the lead"},
		{Command: "tmt ops squad lead sol --squad product --yes", Note: "Choose the squad and approve publishing all Ops leads to Core"},
		{Command: "tmt ops squad lead --none", Note: "Clear leadership without removing the former lead"},
	},
}

var specAdd = CommandSpec{
	Name:    "add",
	Summary: "Add running agents to the squad",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad add auth-fix docs-sweep", Note: "Add two running agents as members"},
		{Command: "tmt ops squad add worker --squad product", Note: "Add one to a chosen squad"},
	},
}

var specRemove = CommandSpec{
	Name:    "rm",
	Summary: "Remove a member and clear its squad fields; the agent keeps running",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad rm auth-fix", Note: "Remove a member; the agent keeps running"},
	},
}

var specSet = CommandSpec{
	Name:    "set",
	Summary: "Set member fields such as state, task, pending, note or links (field= clears)",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad set auth-fix state=blocked pending=\"approve the plan\"", Note: "Mark a member blocked on your decision"},
		{Command: "tmt ops squad set auth-fix pending=", Note: "Clear a field with an empty value"},
		{Command: "tmt ops squad set auth-fix pr_link=https://github.com/acme/app/pull/412", Note: "Record a link for open and copy"},
	},
}

var specRankings = CommandSpec{
	Name:    "rankings",
	Summary: "Rank providers and agents by token usage in the board window",
	Details: "Print the full list behind the Providers and Agents panel on the Agents page, for the saved live window. Coverage counts reporting agents. Partial totals are lower bounds.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad rankings --json", Note: "Read the window, coverage and token rankings"},
	},
}

var specLs = CommandSpec{
	Name:    "ls",
	Summary: "List members or a board tab as text, or JSON with --json",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad ls", Note: "List every member and its state"},
		{Command: "tmt ops squad ls --tab leads", Note: "List every squad lead"},
		{Command: "tmt ops squad ls --json", Note: "Read the squad from a script"},
	},
}

var specUi = CommandSpec{
	Name:    "ui",
	Summary: "Open the terminal board (lists the members without a terminal)",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops ui --view popup --popup", Note: "Keep a separate popup view"},
		{Command: "tmt ops ui --squad product --squad infra", Note: "Show several squads without changing saved hidden squads"},
		{Command: "tmt ops ui --reload-all", Note: "Reload every open board once it is idle, after an upgrade"},
	},
}

var specHotkeys = CommandSpec{
	Name:    "hotkeys",
	Summary: "Generate tmux keys for the Ops board",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops hotkeys show", Note: "See whether the keys are installed"},
		{Command: "tmt ops hotkeys install --print", Note: "See what install would write; nothing changes"},
	},
}

var specHotkeysInstall = CommandSpec{
	Name:    "install",
	Summary: "Write Ops bindings and show how to source them",
	Details: "With consent, Ops writes ops.tmux.conf and loads it on the running tmux server.\nAdd the printed source-file line to your tmux configuration for future sessions.",
	Examples: []clistyle.Example{
		{Command: "tmt ops hotkeys install --print", Note: "See the bindings and the line; change nothing"},
		{Command: "tmt ops hotkeys install", Note: "Show the plan, ask, then install"},
		{Command: "tmt ops hotkeys install --yes", Note: "Consent without a prompt"},
	},
}

var specHotkeysRemove = CommandSpec{
	Name:    "rm",
	Summary: "Disable the generated Ops bindings",
	Details: "Ops clears ops.tmux.conf and unbinds its own keys on the running tmux server.\nRemove the source-file line from your tmux configuration if you added it.",
	Examples: []clistyle.Example{
		{Command: "tmt ops hotkeys rm", Note: "Ask, then remove squad's keys"},
		{Command: "tmt ops hotkeys rm --yes", Note: "Remove them without a prompt"},
	},
}

var specHotkeysShow = CommandSpec{
	Name:    "show",
	Summary: "Report the hotkeys' state; change nothing",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops hotkeys show", Note: "See whether the keys are installed and current"},
		{Command: "tmt ops hotkeys show --json", Note: "Check it from a script"},
	},
}

var specHotkeysInvoke = CommandSpec{
	Name:    "invoke",
	Summary: "Run a configured Ops key from its host pane",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops hotkeys invoke return", Note: "Use the configured return key"},
	},
}

var specJump = CommandSpec{
	Name:    "jump",
	Summary: "Show a member's pane in your tmux client (tmt focus)",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad jump auth-fix", Note: "Show a member's pane in your tmux client"},
		{Command: "tmt ops squad jump --lead", Note: "Show your squad's lead"},
	},
}

var specBack = CommandSpec{
	Name:    "back",
	Summary: "Return your tmux client to where its last squad jump came from",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad back", Note: "Return to where the last jump came from"},
	},
}

var specOpen = CommandSpec{
	Name:    "open",
	Summary: "Open a member's http(s) link: pr_link, link or another *_link field",
	Details: "Only http and https links open; anything else is refused.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad open auth-fix", Note: "Open a member's pull request link"},
		{Command: "tmt ops squad open auth-fix --link issue_link", Note: "Open another link field"},
	},
}

var specCopy = CommandSpec{
	Name:    "copy",
	Summary: "Copy a member's summary to the clipboard",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad copy auth-fix", Note: "Copy \"name: task (state)\""},
		{Command: "tmt ops squad copy auth-fix --format '- [{name}]({pr_link})'", Note: "Copy a Markdown list item"},
	},
}

var specLimits = CommandSpec{
	Name:    "limits",
	Summary: "Show the sampled weekly-limit history the board keeps",
	Details: "Read-only: it reads the board's local sample cache (eight days, ten-minute buckets). Samples are taken only while a board is open, so a closed board leaves gaps and a new machine has none. Each point is [observed ms, percent left, window reset ms].",
	Examples: []clistyle.Example{
		{Command: "tmt ops limits --json", Note: "Print the history for a script"},
	},
}

var specSkill = CommandSpec{
	Name:    "skill",
	Summary: "The tmt-ops skill for lead agents",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops skill show", Note: "Print the skill for a lead agent"},
	},
}

var specSkillShow = CommandSpec{
	Name:    "show",
	Summary: "Print the skill",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops skill show", Note: "Print the skill; redirect it into an agent's skill directory"},
		{Command: "tmt ops skill show views", Note: "Print one of its references"},
	},
}

var specLayout = CommandSpec{
	Name:    "layout",
	Summary: "Check markup authoring files offline",
	Details: "",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad layout validate board.xml", Note: "Check an authoring file"},
	},
}

var specLayoutValidate = CommandSpec{
	Name:    "validate",
	Summary: "Validate XML, styles and declared Squad bindings",
	Details: "Offline authoring check only. The board does not load this file. No core or config discovery.",
	Examples: []clistyle.Example{
		{Command: "tmt ops squad layout validate board.xml", Note: "Check an authoring file"},
		{Command: "tmt ops squad layout validate board.xml --json", Note: "Get the validation result as JSON"},
	},
}
