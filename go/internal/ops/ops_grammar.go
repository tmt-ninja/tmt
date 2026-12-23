package ops

import (
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Argument order determines the public help display order.

func squadOption() *Arg {
	return &Arg{ID: "squad", Long: "squad", ValueName: "NAME", Help: "Select a squad; needed only when TMT cannot tell which one"}
}

func operand(id, help string) *Arg { return &Arg{ID: id, Required: true, Help: help} }

func flag(id, help string) *Arg { return &Arg{ID: id, Long: id, Action: ActionSetTrue, Help: help} }

func example(command, note string) clistyle.Example {
	return clistyle.Example{Command: command, Note: note}
}

// viewLayerName admits a board view layer name (board/view_state.rs Layer::parse).
func viewLayerName(name string) error {
	if len(name) < 1 || len(name) > 32 {
		return errors.New("View name must be 1–32 lowercase letters, digits or hyphens.")
	}
	for _, c := range []byte(name) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return errors.New("View name must be 1–32 lowercase letters, digits or hyphens.")
		}
	}
	return nil
}

// startupTabFlag admits --tab (config.rs StartupTab::flag).
func startupTabFlag(value string) error {
	switch value {
	case "overview", "agents", "1", "activity", "2":
		return nil
	}
	return errors.New("Tab must be agents or activity (also 1–2; overview opens agents).")
}

// Grammar builds the whole tmt ops command tree, with bin names and global
// arguments propagated.
func Grammar(version string) *Command {
	squad := command(specSquad).alias("sq").sub(
		command(specInit).args(
			operand("name", "Squad name: [a-z][a-z0-9-], up to 24 characters"),
			&Arg{ID: "me", Long: "me", ValueName: "NAME", Help: "Also set your name (same as tmt ops squad me <name>)"},
		),
		command(specMe).args(&Arg{ID: "name", Help: "Your name: the identity that is you"}),
		command(specLead).args(
			&Arg{ID: "name", Help: "Saved identity to lead", RequiredUnless: []string{"none"}},
			&Arg{ID: "none", Long: "none", Action: ActionSetTrue, Conflicts: []string{"name"}, Help: "Clear leadership; former leads remain members"},
			flag("yes", "Answer yes to the question about the lead"),
			squadOption(),
		),
		command(specAdd).args(
			&Arg{ID: "names", Required: true, Many: true, Help: "Identities to add"},
			squadOption(),
		),
		command(specRemove).alias("remove").args(operand("name", "Member to remove"), squadOption()),
		command(specDeleteSquad).args(
			operand("name", "Squad to delete"),
			&Arg{ID: "print", Long: "print", Action: ActionSetTrue, Conflicts: []string{"yes"}, Help: "Print the deletion plan without applying it"},
			flag("yes", "Approve moving the agents and deleting the squad"),
			&Arg{ID: "room-id", Long: "room-id", Help: "Exact room UUID, when two squads have this name"},
		),
		command(specRename).args(
			operand("old", "Current squad name"),
			operand("new", "New squad name"),
			&Arg{ID: "room-id", Long: "room-id", RequiredIfEq: [2]string{"repair", "true"}, Help: "Exact room UUID, for a repair or when two squads have this name"},
			&Arg{ID: "repair", Long: "repair", Action: ActionSetTrue, Requires: []string{"room-id"}, Help: "Repair the retained Ops step without repeating a confirmed room rename"},
		),
		command(specSet).args(
			operand("member", "Member to update"),
			&Arg{ID: "fields", Required: true, Many: true, Help: "field=value pairs"},
			squadOption(),
		),
		command(specRankings),
		command(specLs).alias("status", "list").args(
			squadOption(),
			&Arg{ID: "tab", Long: "tab", ValueName: "NAME", Conflicts: []string{"squad", "refresh-fields"}, Help: "List the same rows as a built-in or configured board tab"},
			flag("refresh-fields", "Run field providers that are due before listing"),
		),
		command(specJump).args(
			&Arg{ID: "member", RequiredUnless: []string{"lead"}, Conflicts: []string{"lead"}, Help: "Member or lead to show"},
			flag("lead", "Show the squad's lead: your own squad's, without --squad"),
			squadOption(),
		),
		command(specBack),
		command(specOpen).args(
			operand("member", "Member or lead"),
			&Arg{ID: "link", Long: "link", ValueName: "FIELD", Help: "The field holding the link"},
			squadOption(),
		),
		command(specCopy).args(
			operand("member", "Member or lead"),
			&Arg{ID: "format", Long: "format", ValueName: "TEMPLATE", Hyphen: true, Help: "Text with {field} placeholders [default: \"{name}: {task} ({state})\"]"},
			squadOption(),
		),
		layoutGrammar(),
		settingsGrammar(),
		themeGrammar(),
		viewGrammar(),
		cronGrammar(),
		digestGrammar(),
		checklistGrammar(),
	)
	root := command(specRoot)
	root.BinName = "tmt ops"
	root.Version = version
	root.args(
		&Arg{ID: "version", Short: 'V', Long: "version", Help: "Show version", Action: ActionVersion, Hidden: true},
		&Arg{ID: "json", Long: "json", Global: true, Action: ActionSetTrue, Help: "Output one JSON document"},
	)
	root.sub(
		squad,
		command(specUi).args(
			&Arg{ID: "squad", Long: "squad", ValueName: "NAME", Action: ActionAppend, Help: "Show only this squad for this session; repeat for several squads; Esc clears"},
			&Arg{ID: "view", Long: "view", ValueName: "NAME", Parse: viewLayerName, Default: "default", Help: "Retain this board's view in a named layer (1–32 lowercase letters, digits or hyphens)"},
			&Arg{ID: "tab", Long: "tab", ValueName: "agents|activity", Parse: startupTabFlag, Help: "Open this tab (also 1–2; overview opens Agents), overriding the startup preference and retained tab"},
			flag("reset-view", "Clear the selected view layer before opening the board (terminal required)"),
			&Arg{ID: "tabs", Long: "tabs", ValueName: "NAMES", Help: "Retired squad-tab selector; use Hide squad or repeatable --squad"},
			flag("popup", "Close after a successful jump (for a tmux popup)"),
			&Arg{ID: "reload-all", Long: "reload-all", Action: ActionSetTrue, Conflicts: []string{"squad", "tabs", "popup", "view", "reset-view", "tab"}, Help: "Reload every open board in place once it is idle, keeping its tab and place"},
		),
		command(specHotkeys).required().sub(
			command(specHotkeysInstall).args(
				flag("print", "Print the bindings and the line; change nothing"),
				flag("yes", "Consent without a prompt"),
				&Arg{ID: "config", Long: "config", ValueName: "PATH", Help: "The tmux configuration to inspect (absolute path)"},
			),
			command(specHotkeysRemove).alias("remove").args(flag("yes", "Consent without a prompt")),
			command(specHotkeysShow),
			command(specHotkeysInvoke).args(&Arg{ID: "slot", Required: true, Choices: []string{"return", "popup", "pane", "lead"}, Help: "The named key in the current driver's settings"}),
		),
		playbookGrammar(),
		command(specLimits),
		command(specSkill).required().sub(
			command(specSkillShow).args(&Arg{ID: "reference", ValueName: "name", Choices: skillReferenceNames(), Help: "Print one reference instead of the entry point"}),
		),
		hiddenComplete(),
	)
	root.build()
	return root
}

func (c *Command) required() *Command {
	c.SubRequired = true
	return c
}

func hiddenComplete() *Command {
	c := &Command{Spec: CommandSpec{Name: "__complete"}, Hidden: true}
	c.arg(&Arg{ID: "words", Many: true, Trailing: true, Hyphen: true})
	return c
}

func layoutGrammar() *Command {
	return command(specLayout).required().sub(
		command(specLayoutValidate).args(operand("file", "XML file to check offline")),
	)
}

func settingsGrammar() *Command {
	return command(specConfig).required().sub(
		command(specConfigSet).args(
			&Arg{ID: "key", Required: true, ValueName: "KEY"},
			&Arg{ID: "value", Required: true, ValueName: "VALUE"},
			&Arg{ID: "squad", Long: "squad", ValueName: "NAME"},
		),
		command(specConfigShow).args(
			&Arg{ID: "squad", Long: "squad", ValueName: "NAME", Conflicts: []string{"tab"}},
			&Arg{ID: "tab", Long: "tab", ValueName: "NAME"},
		),
	)
}

func themeScope() *Arg {
	return &Arg{ID: "squad", Long: "squad", ValueName: "NAME", Help: "Use this squad's board theme instead of the all-boards default"}
}

func themeGrammar() *Command {
	return command(CommandSpec{Name: "theme", Summary: "Choose a board theme; CLI colors stay unchanged",
		Details: "Without a subcommand, list themes. Board choices do not change CLI colors.",
		Examples: []clistyle.Example{
			example("tmt ops squad theme", "List themes and mark the current board default"),
			example("tmt ops squad theme set tmt-light", "Choose a default for all boards"),
		}}).args(themeScope()).sub(
		command(CommandSpec{Name: "ls", Summary: "List board themes and the current base's source",
			Details: "The base source is default, cli, board, squad or detected; token overrides layer separately.",
			Examples: []clistyle.Example{
				example("tmt ops squad theme ls", "List themes for all boards"),
				example("tmt ops squad theme ls --squad product", "Inspect one squad's effective theme"),
			}}).alias("list").args(themeScope()),
		command(CommandSpec{Name: "set", Summary: "Set a board theme base; keep token overrides and CLI colors",
			Details: "Only the base is replaced in ops.toml; token overrides and CLI colors stay unchanged.",
			Examples: []clistyle.Example{
				example("tmt ops squad theme set tmt-light", "Use a light theme for all boards"),
				example("tmt ops squad theme set mono --squad product", "Choose a theme for one squad"),
			}}).args(operand("name", "Built-in theme name"), themeScope()),
		command(CommandSpec{Name: "rm", Summary: "Remove a board base override; retain token overrides and CLI colors",
			Details: "Removes only base from the selected theme table. Token overrides and CLI colors are retained.",
			Examples: []clistyle.Example{
				example("tmt ops squad theme rm", "Let all boards inherit the CLI theme"),
				example("tmt ops squad theme rm --squad product", "Remove one squad's base override"),
			}}).args(themeScope()),
	)
}

func viewScope() *Arg {
	return &Arg{ID: "squad", Long: "squad", ValueName: "NAME", Help: "Use this squad's view instead of the all-boards default"}
}

func viewGrammar() *Command {
	return command(CommandSpec{Name: "view", Summary: "Choose a board pane arrangement and fold defaults",
		Details: "Without a subcommand, list views. Views change panes and folds only; workflow states, rows and providers stay unchanged.",
		Examples: []clistyle.Example{
			example("tmt ops squad view", "List factory views"),
			example("tmt ops squad view set focus", "Choose a view for all boards"),
		}}).args(viewScope()).sub(
		command(CommandSpec{Name: "ls", Summary: "List factory views and the effective arrangement's source",
			Details: "Custom layouts take precedence; views arrange panes and fold defaults only.",
			Examples: []clistyle.Example{
				example("tmt ops squad view ls", "List views for all boards"),
				example("tmt ops squad view ls --squad product", "Inspect one squad's view"),
			}}).alias("list").args(viewScope()),
		command(CommandSpec{Name: "set", Summary: "Set a board view without changing workflow settings",
			Details: "Writes only view in ops.toml. A hand-written board.layout or panes must be removed manually first.",
			Examples: []clistyle.Example{
				example("tmt ops squad view set notes", "Read lead notes on all boards"),
				example("tmt ops squad view set wide --squad product", "Choose one squad's view"),
			}}).args(operand("name", "Factory view name"), viewScope()),
		command(CommandSpec{Name: "rm", Summary: "Remove only a view override and inherit the arrangement",
			Details: "Removes only view from the chosen layer; custom layouts and all other settings are retained.",
			Examples: []clistyle.Example{
				example("tmt ops squad view rm", "Reset the all-boards view"),
				example("tmt ops squad view rm --squad product", "Reset one squad's view"),
			}}).args(viewScope()),
	)
}

func cronSelected(c *Command) *Command {
	return c.args(operand("squad", "Squad name"), operand("id", "Job id, such as c1"))
}

func cronSchedules(c *Command, required bool) *Command {
	return c.args(
		&Arg{ID: "every", Long: "every", Help: "Elapsed interval: positive whole s, m, h or d"},
		&Arg{ID: "from", Long: "from", Requires: []string{"every"}, Help: "Anchor an interval at HH:MM"},
		&Arg{ID: "at", Long: "at", Help: "Local time HH:MM"},
		&Arg{ID: "on", Long: "on", Requires: []string{"at"}, Help: "Days: weekdays or mon,thu"},
		&Arg{ID: "expression", Long: "cron", Help: "Standard five-field cron expression"},
	).group(Group{ID: "schedule", Args: []string{"every", "at", "expression"}, Required: required})
}

func cronMessageOptions(cmd *Command) *Command {
	return cmd.args(
		&Arg{ID: "priority", Long: "priority", Help: "Message priority: normal (default), low for routine checks, or urgent"},
		&Arg{ID: "max-wait", Long: "max-wait", Help: "Low only: override Digest's max wait (30s to 60m, default 60m)"},
	)
}

func cronGrammar() *Command {
	return command(specCron).required().args(
		&Arg{ID: "identity", Long: "identity", Global: true, Help: "Who asks; without it, the agent of this terminal, then the user"},
	).sub(
		command(specCronLs).alias("list").args(&Arg{ID: "squad", Long: "squad", Help: "List one squad instead of all squads"}),
		cronSelected(command(specCronShow)),
		cronMessageOptions(cronSchedules(command(specCronAdd), true)).args(
			operand("squad", "Squad name"),
			operand("member", "Member to own the job"),
			operand("message", "Exact message to send"),
			flag("paused", "Create the job paused"),
		),
		cronMessageOptions(cronSchedules(cronSelected(command(specCronEdit)), false)).args(
			&Arg{ID: "message", Long: "message", Help: "Replace the exact message"},
		).group(Group{ID: "edit", Args: []string{"message", "priority", "max-wait", "every", "at", "expression"}, Multiple: true, Required: true}),
		cronSelected(command(specCronRm)),
		cronSelected(command(specCronPause)),
		cronSelected(command(specCronResume)),
		cronSelected(command(specCronReassign)).args(operand("member", "New owner, a current squad member")),
		command(specCronSend).args(operand("squad", "Squad name"), operand("id", "Job id, such as c1")),
		command(specCronRun),
		command(specCronTick),
		command(specCronClock),
		// Core's clock calls this one; people use the board or `cron run`.
		&Command{Spec: specCronIdleScan, Hidden: true},
	)
}

func digestGrammar() *Command {
	c := command(specDigest).args(
		operand("member", "Active member or lead"),
		&Arg{ID: "duration", Hyphen: true, Help: "Whole s/m/h segments, 1s through 24h; off clears; omit to show"},
		squadOption(),
	).sub(
		command(specDigestSuggest).args(
			&Arg{ID: "plan", Long: "plan", Required: true, Help: "Plan name or UUID"},
			&Arg{ID: "set", Long: "set", Required: true, Action: ActionAppend, Help: "FIELD=VALUE, repeatable"},
			&Arg{ID: "note", Long: "note", Help: "Why, in one line (500 characters at most)"},
			&Arg{ID: "identity", Long: "identity", Help: "Explicit actor; otherwise verified caller"},
		),
		command(specDigestSuggestions),
	)
	c.SubNegatesReqs = true
	c.ArgsConflictSubs = true
	return c
}

func checklistOption(id, value, help string) *Arg {
	return &Arg{ID: id, Long: id, ValueName: value, Help: help}
}

func checklistRoom(c *Command) *Command {
	room := checklistOption("room", "UUID", "Exact Squad room UUID")
	room.Required = true
	return c.args(room, checklistOption("member", "NAME|UUID", "Use this member's conversation list in the room, created on its first add"))
}

func checklistOptionalRoom(c *Command) *Command {
	member := checklistOption("member", "NAME|UUID", "Use this member's conversation list in the room, created on its first add")
	member.Requires = []string{"room"}
	return c.args(checklistOption("room", "UUID", "Squad room UUID; omit it to use your own list in your squad"), member)
}

func checklistList(c *Command) *Command {
	list := checklistOption("checklist", "UUID", "Exact checklist UUID")
	list.RequiredUnless = []string{"member"}
	return checklistRoom(c).args(list)
}

func checklistItem(c *Command) *Command {
	item := checklistOption("item", "UUID", "Exact item UUID")
	item.Required = true
	return checklistList(c).args(item)
}

func checklistRevision(id, help string) *Arg {
	a := checklistOption(id, "POSITIVE", help)
	a.NegativeNumber, a.Required = true, true
	return a
}

func checklistMutation(c *Command) *Command {
	return checklistItem(c).args(checklistRevision("expect-revision", "Exact positive item revision"))
}

func required(a *Arg) *Arg {
	a.Required = true
	return a
}

func negative(a *Arg) *Arg {
	a.NegativeNumber = true
	return a
}

func checklistGrammar() *Command {
	shown := checklistOption("item", "UUID|PREFIX", "Exact item UUID, or a unique prefix of at least 4 hex characters in this list")
	shown.Required = true
	completion := checklistOption("completion", "STATE", "Filter completion without changing order")
	completion.Choices = []string{"open", "complete"}
	body := checklistOption("body", "TEXT", "Replace only the body")
	body.Conflicts = []string{"clear-body"}
	reference := checklistOption("reference", "HTTP(S)", "Replace only the inert reference")
	reference.Conflicts = []string{"clear-reference"}
	return command(specChecklist).required().sub(
		checklistOptionalRoom(command(specChecklistLs)).alias("list").args(
			flag("include-archived", "Include archived items"),
			completion,
			checklistOption("assignee", "UUID", "Filter an exact assignee UUID"),
		),
		checklistRoom(command(specChecklistEvents)).args(
			negative(checklistOption("after", "CURSOR", "Last event id already seen; 0 reads from the beginning")),
			negative(checklistOption("limit", "COUNT", "At most this many events, 1 to 500 (default 100)")),
		),
		checklistList(command(specChecklistShow)).args(shown),
		command(specChecklistAdd).args(
			operand("title", "Title of the item, as you want it read"),
			checklistOption("body", "TEXT", "Optional longer text"),
			checklistOption("reference", "HTTP(S)", "Optional inert link; never fetched or opened"),
			checklistOption("room", "UUID", "Squad room UUID; only needed when you are on several squads"),
		),
		command(specChecklistDone).args(
			&Arg{ID: "item", Required: true, ValueName: "ITEM", Help: "Short id from #Title (3f2a), a unique UUID prefix, or the UUID"},
			checklistOption("room", "UUID", "Squad room UUID; only needed when you are on several squads"),
		),
		checklistItem(command(specChecklistCreate)).args(
			operand("title", "Manually authored title"),
			required(negative(checklistOption("expect-inventory", "absent|POSITIVE", "Frozen checklist inventory expectation"))),
			checklistOption("body", "TEXT", "Optional authored body"),
			checklistOption("reference", "HTTP(S)", "Optional inert reference; never fetched or opened"),
			checklistOption("assignee", "UUID", "Explicit active member UUID; requires manager permission"),
		),
		checklistMutation(command(specChecklistEdit)).args(
			checklistOption("title", "TEXT", "Replace only the title"),
			body,
			flag("clear-body", "Explicitly clear the body"),
			reference,
			flag("clear-reference", "Explicitly clear the reference"),
		).group(Group{ID: "edit", Args: []string{"title", "body", "clear-body", "reference", "clear-reference"}, Multiple: true, Required: true}),
		checklistMutation(command(specChecklistAssign)).args(required(checklistOption("assignee", "UUID", "Explicit active member UUID"))),
		checklistMutation(command(specChecklistUnassign)),
		checklistMutation(command(specChecklistComplete)),
		checklistMutation(command(specChecklistReopen)),
		checklistMutation(command(specChecklistArchive)),
		checklistMutation(command(specChecklistRestore)),
		checklistMutation(command(specChecklistDelete)).args(
			checklistRevision("expect-inventory", "Exact positive inventory revision"),
			required(checklistOption("confirm-item", "UUID", "Confirm this exact item UUID")),
			checklistRevision("confirm-revision", "Confirm this exact item revision"),
		),
		checklistList(command(specChecklistReorder)).args(
			checklistRevision("expect-inventory", "Exact positive inventory revision"),
			required(checklistOption("order", "JSON_UUID_ARRAY", "Full nondeleted order, including archived items")),
		),
	)
}

func playbookGrammar() *Command {
	name := func() *Arg { return operand("playbook", "Playbook name (see `playbook ls`)") }
	yes := func() *Arg { return flag("yes", "Consent without a prompt") }
	return command(CommandSpec{Name: "playbook", Summary: "Optional layouts for lead agents to propose (squad never runs them)",
		Examples: []clistyle.Example{
			example("tmt ops playbook ls", "See which playbooks exist"),
			example("tmt ops playbook show tmux-squad", "Read one before installing it"),
			example("tmt ops playbook install tmux-squad", "Install it for your agents, after a prompt"),
		}}).required().sub(
		command(CommandSpec{Name: "ls", Summary: "List the playbooks", Examples: []clistyle.Example{
			example("tmt ops playbook ls", "List names and descriptions"),
			example("tmt ops playbook ls --json", "Read them from a script"),
		}}).alias("list"),
		command(CommandSpec{Name: "show", Summary: "Print a playbook exactly as embedded", Examples: []clistyle.Example{
			example("tmt ops playbook show tmux-squad", "Print the tmux-squad playbook; nothing is installed"),
		}}).args(name()),
		command(CommandSpec{Name: "install", Summary: "Show the plan, ask, then publish the playbook as an agent skill", Examples: []clistyle.Example{
			example("tmt ops playbook install tmux-squad --print", "See the plan first; nothing changes"),
			example("tmt ops playbook install tmux-squad", "Ask, then install for your agents"),
			example("tmt ops playbook install tmux-squad --yes --force", "Replace an unmanaged skill of that name, keeping a backup"),
		}}).args(name(), flag("print", "Print the plan; change nothing"), yes(),
			flag("force", "Back up and replace a skill of that name tmt does not manage")),
		command(CommandSpec{Name: "rm", Summary: "Remove only this playbook's skill", Examples: []clistyle.Example{
			example("tmt ops playbook rm tmux-squad", "Ask, then remove it from your agents"),
		}}).alias("remove").args(name(), yes()),
	)
}
