package cli

import (
	"slices"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

type optionSpec struct {
	name, help   string
	short        rune
	shortOnly    bool
	value        bool
	defaultValue string
	hyphen       bool
	hidden       bool
	repeat       bool
}

type operandSpec struct {
	name     string
	required bool
}

type commandSpec struct {
	name, summary, usage string
	aliases              []string
	visibleAlias         string
	options              []string
	operands             []operandSpec
	children             []commandSpec
	trailing             bool
	variadic             bool
	hidden               bool
	humanOnly            bool
	// valueNames are this command's clap value_name overrides; an option
	// without one shows its id, clap's default ("--limit <limit>").
	valueNames map[string]string
}

func (c *commandSpec) child(name string) *commandSpec {
	for i := range c.children {
		child := &c.children[i]
		if child.name == name || child.visibleAlias == name || slices.Contains(child.aliases, name) {
			return child
		}
	}
	return nil
}

func (c *commandSpec) accepts(name string) bool {
	if name == "help" || name == "json" {
		return true
	}
	if c == &grammar {
		return name == "version" || name == "team"
	}
	if name == "team" {
		switch c.name {
		case "help", "ls", "add", "name", "rm", "talk", "check", "stop", "whoami", "team":
			return true
		}
	}
	return slices.Contains(c.options, name)
}

func required(name string) operandSpec { return operandSpec{name: name, required: true} }
func optional(name string) operandSpec { return operandSpec{name: name} }

var rootOptions = []string{"json", "force", "config", "delay", "wait", "detach", "timeout", "lines", "no-preamble", "team", "help", "version"}

var options = []optionSpec{
	{name: "terminal-owner", value: true},
	{name: "member-pid", value: true},
	{name: "member-start", value: true},
	{name: "created-ms", value: true},
	{name: "terminal-directory", value: true},
	{name: "json", help: "Output one JSON document"},
	{name: "force", short: 'f', help: "Authorize the command's documented protected replacement or removal"},
	{name: "config", value: true, hyphen: true, hidden: true},
	{name: "delay", value: true, hyphen: true, help: "Pre-send delay in seconds or with ms/s/m suffix"},
	{name: "wait", hidden: true},
	{name: "detach", help: "Return after sending"},
	{name: "detach-others", short: 'd', shortOnly: true},
	{name: "timeout", value: true, hyphen: true, help: "Observer timeout in seconds or with ms/s/m suffix"},
	{name: "lines", value: true, hyphen: true, help: "Diagnostic capture line count"},
	{name: "no-preamble", help: "Skip the recipient preamble"},
	{name: "team", value: true, hyphen: true, hidden: true},
	{name: "help", short: 'h', help: "Print help"},
	{name: "version", short: 'V', help: "Print version"},
	{name: "save", short: 's', help: "Preserve this identity after its pane is gone"},
	{name: "operation-id", value: true, help: "Reuse a UUID for safe retry of the same composition"},
	{name: "room", value: true, help: "Restrict to a room UUID or unique exact name"},
	{name: "saved", help: "Only saved identities"},
	{name: "temp", help: "Only temporary identities"},
	{name: "here", help: "Only agents in this tmux session"},
	{name: "all", help: "Show offline identities one per row"},
	{name: "detected", help: "Also show agent panes that have no identity"},
	{name: "host", value: true, help: "Host to use for this operation"},
	{name: "session", value: true, help: "Open a new pane in this session of --host, creating the session if missing"},
	{name: "socket", value: true, help: "Exact host socket"},
	{name: "expect", value: true, help: "Require the exact discovery target digest before binding"},
	{name: "identity", value: true, help: "Select an explicit identity"},
	{name: "close", help: "Also close the pane " + flavor.Binary + " opened for the agent; never one you created"},
	{name: "capture-only", help: "Capture the pane without delivering a retained Digest checklist"},
	{name: "expect-name", value: true, help: "Refuse unless the UUID still has this name"},
	{name: "context", help: "Read bounded identity and pending-work context without changing state"},
	{name: "model", value: true, help: "Start a known agent with this model; put this option before the name"},
	{name: "fast", value: true, help: "Use fast mode for this member (on or off)"},
	{name: "effort", value: true, help: "Start a known agent with this reasoning effort; put this option before the name"},
	{name: "isolated", help: "Start claude, codex or agy in a clean provider profile named after this agent"},
	{name: "profile", value: true, help: "Start claude, codex or agy in this named clean provider profile"},
	{name: "dry-run", help: "Report the profile, its skills, hooks and sign-in state; start nothing"},
	{name: "driver", value: true},
	{name: "move"},
	{name: "new"},
	{name: "retry"},
	{name: acceptMissingOptions, help: "Start although the shown start options of the member would be missing"},
	{name: "show"},
	{name: "forget"},
	{name: "forget-launch"},
	{name: "resume", help: "Resume the remembered session; put this option before the name"},
	{name: "channel", help: "Require an experimental message channel"},
	{name: "no-channel", help: "Use plain paste delivery for this launch (put before the name)"},
	{name: "priority", value: true, help: "Delivery priority: urgent, normal (default) or low"},
	{name: "max-wait", value: true, help: "Maximum delivery wait for low priority (30s to 60m)"},
	{name: "no-reply", help: "Send a one-way message: no receipt, no wait and no result notice"},
	{name: "reply", help: "Ask for a reply; keeps one for an explicit --kind fyi"},
	{name: "urgent", help: "Bypass Digest only; all delivery guards still apply"},
	{name: "passthrough", help: "Type a person's own message into the agent's pane as is; not a request, returns at once"},
	{name: "kind", value: true, help: "Checklist purpose (default: fyi); naming fyi means low priority and no reply"},
	{name: "limit", value: true, help: "Maximum exchanges, 1 through 200"},
	{name: "after", value: true, help: "List revisions after this cursor"},
	{name: "since", value: true, help: "Window: integer seconds or ms/s/m/h/d; default 24h, maximum 30d"},
	{name: "bucket", value: true, help: "Sum rows into buckets of this length, a multiple of 30m (default 30m)"},
	{name: "incoming", help: "Use recipient-facing request attention"},
	{name: "revision", value: true, help: "Observed revision to acknowledge"},
	{name: "reason", value: true, help: "Why the request is obsolete (1–1024 UTF-8 bytes)"},
	{name: "debounce", value: true, help: "Trailing quiet interval in seconds or ms/s/m suffix"},
	{name: "file", value: true, help: "Read content from a regular file"},
	{name: "message", value: true, help: "Submit exact inline content"},
	{name: "stdin", help: "Read complete input through EOF"},
	{name: "receipt", value: true, help: "Receipt supplied by talk"},
	{name: "binding", value: true, help: "Exact binding ID, as a talk error printed it"},
	{name: "generation", value: true, help: "The exact enrollment generation, as inspect or talk printed it"},
	{name: "quiet", help: "A pure acknowledgement only: never wakes the sender, who gets it with their next batch or turn"},
	{name: "from", value: true, help: "Only requests from this identity"},
	{name: "request", value: true, help: "Answer this open request ID"},
	{name: "where", value: true, repeat: true},
	{name: "has", value: true, repeat: true},
	{name: "mood", value: true},
	{name: "for", value: true},
	{name: "prefix", value: true},
	{name: "skill", value: true, defaultValue: "tmt"},
	{name: "topics"},
	{name: "check"},
	{name: "global"},
	{name: "client"},
	{name: "into", value: true},
	{name: "when-idle", help: "Wait until the agent's current turn ends"},
	{name: "cancel", help: "Cancel a restart that still waits for the turn to end"},
	{name: "operation", value: true, hidden: true},
	{name: "relayed", hidden: true},
	{name: "activity-only", hidden: true},
	{name: "launch", value: true, hidden: true},
	{name: "discover-launch", hidden: true},
	{name: "worker", hidden: true},
	{name: "caller-session", hidden: true},
	{name: "work-budget-ms", value: true, hidden: true},
	{name: "literal", hidden: true},
	{name: "zsh-order", hidden: true},
}

var grammar = commandSpec{
	name: flavor.Binary, summary: "TMT native alpha: collaborate with terminal agents through durable exchanges",
	children: []commandSpec{
		{name: "help", summary: "Show help for a command", trailing: true, humanOnly: true, operands: []operandSpec{optional("command-path")}},
		{name: "extension", summary: "Manage consented extension integrations", children: []commandSpec{
			{name: "hooks", summary: "Manage lifecycle hooks for trusted extensions", children: []commandSpec{
				{name: "enable", summary: "Trust tmt-<name> on PATH to receive lifecycle observations", operands: []operandSpec{required("name")}},
				{name: "disable", summary: "Stop delivering hooks to an extension", operands: []operandSpec{required("name")}},
				{name: "ls", aliases: []string{"list"}, summary: "List extensions with enabled hooks"},
			}},
			{name: "ls", aliases: []string{"list"}, summary: "List official extensions, versions and PATH shadowing", options: []string{"prefix", "check"}},
		}},
		{name: "driver", summary: "Manage consented drivers", children: []commandSpec{
			{name: "install", summary: "Approve a driver after showing what it declares", options: []string{"yes"}, operands: []operandSpec{required("path")}},
			{name: "ls", aliases: []string{"list"}, summary: "List approved drivers"},
			{name: "rm", summary: "Withdraw approval of a host driver", operands: []operandSpec{required("name")}},
		}},
		{name: approveCommand, summary: "Review the drivers, extension hooks and checks that wait for you, and allow them (you, in your own terminal)"},
		{name: "host", summary: "Inspect the terminal hosts TMT can drive", children: []commandSpec{
			{name: "templates", summary: "Show the default launch templates"},
		}},
		{name: "learn", summary: "Read agent guidance", humanOnly: true, options: []string{"skill", "topics"}, operands: []operandSpec{optional("TOPIC")}},
		{name: "completion", summary: "Check shell completion setup", operands: []operandSpec{optional("shell")}},
		{name: "storage", summary: "Show what local stores occupy on disk"},
		{name: "init", summary: "Create workspace settings"},
		{name: "config", summary: "View or modify settings", children: []commandSpec{
			{name: "show", summary: "Show settings"},
			{name: "ls", aliases: []string{"list"}, summary: "List every setting in plain words"},
			{name: "set", summary: "Set a setting", options: []string{"global"}, operands: []operandSpec{required("key"), required("value")}},
			{name: "rm", aliases: []string{"clear"}, summary: "Reset setting overrides", options: []string{"global"}, operands: []operandSpec{optional("key")}},
		}},
		{name: "providers", summary: "Inspect provider launch configuration", children: []commandSpec{
			{name: "show", summary: "Show effective global provider launch settings and their sources"},
		}},
		{name: "identity", summary: "Manage identity records, metadata and self-reported status", children: []commandSpec{
			{name: "create", summary: "Create or save an identity", operands: []operandSpec{required("name")}},
			{name: "mv", aliases: []string{"rename"}, summary: "Rename an identity", operands: []operandSpec{required("old"), required("new")}},
			{name: "show", summary: "Show an identity", operands: []operandSpec{optional("name")}, options: []string{"expect-name"}},
			{name: "ls", aliases: []string{"list"}, summary: "List non-retired identities", options: []string{"where", "has"}},
			{name: "status", summary: "Manage self-reported status", children: []commandSpec{
				{name: "show", summary: "Show current or stale status", options: []string{"identity"}},
				{name: "set", summary: "Replace status and renew its expiry", options: []string{"identity", "mood", "for"}, operands: []operandSpec{required("activity")}},
				{name: "rm", aliases: []string{"clear"}, summary: "Remove self-reported status", options: []string{"identity"}},
			}},
			{name: "meta", summary: "Manage descriptive metadata", children: []commandSpec{
				{name: "apply", summary: "Apply conditional metadata changes from JSON stdin", options: []string{"identity"}},
				{name: "set", summary: "Set a metadata value", options: []string{"identity"}, operands: []operandSpec{required("key"), required("value")}},
				{name: "show", aliases: []string{"get"}, summary: "Show a metadata value", options: []string{"identity"}, operands: []operandSpec{required("key")}},
				{name: "ls", aliases: []string{"list"}, summary: "List metadata values", options: []string{"identity"}},
				{name: "rm", summary: "Remove a metadata value", options: []string{"identity"}, operands: []operandSpec{required("key")}},
			}},
		}},
		{name: "notes", summary: "Access saved identity notes", children: []commandSpec{
			{name: "path", summary: "Initialize and print the local Markdown path", options: []string{"identity"}},
		}},
		{name: "role", summary: "Manage role profiles", options: []string{"identity"}, children: []commandSpec{
			{name: "show", summary: "Show a role", options: []string{"identity"}},
			{name: "set", summary: "Set a role from inline text or file", options: []string{"identity", "file"}, operands: []operandSpec{optional("content")}},
			{name: "rm", aliases: []string{"clear"}, summary: "Remove only the role", options: []string{"identity"}},
		}},
		{name: "preamble", summary: "Manage identity-owned preambles", children: []commandSpec{
			{name: "show", summary: "Show preambles", operands: []operandSpec{optional("agent")}},
			{name: "set", summary: "Set a preamble", operands: []operandSpec{required("agent"), required("content")}, variadic: true},
			{name: "rm", aliases: []string{"clear"}, summary: "Remove only the preamble", operands: []operandSpec{required("agent")}},
		}},
		{name: "resume", summary: "Resume an identity's remembered session in this pane", humanOnly: true,
			operands: []operandSpec{optional("name")},
			options:  []string{"driver", "move", "new", "retry", "show", "forget", "forget-launch", "host", "model", "effort", "channel", "no-channel", "operation", "relayed", acceptMissingOptions}, valueNames: map[string]string{"driver": "DRIVER"}},
		{name: "settings", summary: "Read or change one member's settings for its next turn", operands: []operandSpec{required("name")}, options: []string{"model", "effort", "fast"}},
		{name: "restart", summary: "Restart an agent in its own place, keeping its identity, or change its tool, model or effort",
			operands: []operandSpec{required("name")}, options: []string{"driver", "model", "effort", "new", "host", "when-idle", "cancel", acceptMissingOptions}, valueNames: map[string]string{"driver": "DRIVER"}},
		{name: "run", summary: "Start a known agent, or bind this pane and run a command", usage: "AGENT [ARGS...] | NAME [COMMAND...]",
			humanOnly: true, trailing: true, operands: []operandSpec{required("run-argv")},
			options: []string{"save", "model", "effort", "isolated", "profile", "dry-run", "resume", "host", "session", "channel", "no-channel", acceptMissingOptions}, valueNames: map[string]string{"profile": "name"}},
		{name: "ls", aliases: []string{"list"}, summary: "List global identities, lifetime and live presence",
			operands: []operandSpec{optional("target")}, options: []string{"room", "saved", "temp", "here", "all", "detected", "host", "socket"}, valueNames: map[string]string{"host": "HOST", "socket": "PATH"}},
		{name: "discover", summary: "Observe bounded candidate panes without changing state", options: []string{"host", "socket"}, valueNames: map[string]string{"host": "HOST", "socket": "PATH"}},
		{name: "marked", summary: "Bind the pane explicitly marked in tmux; temporary unless saved", operands: []operandSpec{required("name")}, options: []string{"save"}},
		{name: "add", summary: "Bind an explicit pane; temporary unless saved",
			operands: []operandSpec{required("pane-target"), optional("name")}, options: []string{"save", "identity", "expect", "socket"}, valueNames: map[string]string{"expect": "DIGEST", "socket": "PATH"}},
		{name: "name", visibleAlias: "this", summary: "Bind this pane; temporary unless saved",
			operands: []operandSpec{required("name")}, options: []string{"save"}},
		{name: "rm", aliases: []string{"remove"}, summary: "Retire identity and remove role/preamble; keep pane/exchanges (--force for saved)",
			operands: []operandSpec{required("name")}, options: []string{"force"}},
		{name: "mv", aliases: []string{"rename"}, summary: "Rename an identity; its UUID, session, profile, notes and history stay",
			operands: []operandSpec{required("old"), required("new")}},
		{name: "talk", visibleAlias: "send", summary: "Send a request and wait for its durable reply",
			operands: []operandSpec{required("target"), required("message")},
			options:  []string{"force", "delay", "detach", "timeout", "no-preamble", "identity", "room", "urgent", "passthrough", "kind", "priority", "max-wait", "no-reply", "reply"}},
		{name: "check", visibleAlias: "read", summary: "Capture diagnostic pane output",
			operands: []operandSpec{required("target"), optional("capture-lines")}, options: []string{"lines", "capture-only", "expect-name"}},
		{name: "channel", summary: "Inspect or recover a message-channel enrollment", children: []commandSpec{
			{name: "inspect", summary: "Show an enrollment and whether each process it recorded still runs", operands: []operandSpec{optional("target")}, options: []string{"binding"}},
			{name: "recover", summary: "Remove an abandoned enrollment so its pane is pasted to again", operands: []operandSpec{optional("target")}, options: []string{"binding", "generation"}},
		}},
		{name: "attach", summary: "Use a built-in-host member's terminal", humanOnly: true,
			operands: []operandSpec{required("target")}, options: []string{"detach-others"}},
		{name: "focus", summary: "Show an identity or pane in this client", operands: []operandSpec{optional("target")}, options: []string{"client", "into"}},
		{name: "stop", summary: "Stop an agent safely, keeping its identity, binding and session",
			operands: []operandSpec{required("name")}, options: []string{"close"}},
		{name: "unbind", summary: "Detach this pane; retire temporary identity"},
		{name: "whoami", summary: "Show this pane's verified identity", options: []string{"context"}},
		{name: "reply", summary: "Submit an exact final response",
			operands: []operandSpec{required("request-id")}, options: []string{"file", "message", "stdin", "receipt", "quiet"}},
		{name: "send-now", summary: "Send an eligible queued message now", operands: []operandSpec{required("request-id")}, options: []string{"identity"}},
		{name: "result", summary: "Retrieve a retained final response", operands: []operandSpec{required("request-id")}},
		{name: "room", summary: "Manage shared communication rooms (not access controls)", children: []commandSpec{
			{name: "create", summary: "Create an empty room", operands: []operandSpec{required("name")}},
			{name: "ls", aliases: []string{"list"}, summary: "List rooms and membership counts"},
			{name: "rm", aliases: []string{"retire"}, summary: "Stop new room work while retaining content and history", operands: []operandSpec{required("room")}},
			{name: "show", summary: "Show a room by UUID or unique exact name", operands: []operandSpec{required("room")}},
			{name: "join", summary: "Join a room without changing other members", operands: []operandSpec{required("room")}, options: []string{"identity"}},
			{name: "leave", summary: "Leave a room without deleting its history", operands: []operandSpec{required("room")}, options: []string{"identity"}},
			{name: "send", summary: "Queue one replyable inbox request per room member",
				operands: []operandSpec{required("room"), required("message")}, options: []string{"identity", "operation-id"}},
			{name: "broadcast", summary: "Queue a no-reply announcement per room member",
				operands: []operandSpec{required("room"), required("message")}, options: []string{"identity", "operation-id"}},
		}},
		{name: "terminal", summary: "List, read and type into a member's extra terminals", children: []commandSpec{
			{name: "ls", aliases: []string{"list"}, summary: "List a member's extra terminals, oldest first", operands: []operandSpec{required("member")}},
			{name: "read", summary: "Print an extra terminal's current screen as text", operands: []operandSpec{required("terminal")}},
			{name: "send", summary: "Type one line, then Enter, into an extra terminal", operands: []operandSpec{required("terminal"), required("line")}},
		}},
		{name: "inbox", summary: "List requests waiting on you for a final response, and unread announcements", options: []string{"identity", "limit", "from"}},
		{name: "answer", summary: "Answer the request an identity is waiting on you for",
			operands: []operandSpec{optional("from"), optional("content")}, options: []string{"identity", "request", "file", "stdin"}},
		{name: "x", summary: "Inspect and acknowledge exchanges", options: []string{"identity", "limit", "after"}, children: []commandSpec{
			{name: "flow", summary: "Read content-free exchange counts for the whole local team", options: []string{"since", "bucket"}},
			{name: "ls", aliases: []string{"list"}, summary: "List unacknowledged exchanges", options: []string{"identity", "limit", "after"}},
			{name: "show", summary: "Show retained exchange content", operands: []operandSpec{required("request-id")}, options: []string{"identity", "incoming"}},
			{name: "ack", summary: "Acknowledge an observed revision", operands: []operandSpec{required("request-id")}, options: []string{"identity", "incoming", "revision"}},
			{name: "withdraw", summary: "Withdraw your obsolete unanswered request", operands: []operandSpec{required("request-id")}, options: []string{"identity", "reason"}},
			{name: "ackall", summary: "Acknowledge the current identity snapshot", options: []string{"identity", "incoming"}},
			{name: "listen", summary: "Wait for incoming inbox activity", options: []string{"identity", "room", "timeout", "debounce"}},
		}},
	},
}

// ensureGrammar completes the command grammar once, on first use, in the
// order the package's init functions ran: a bare --version never builds it.
var ensureGrammar = sync.OnceFunc(func() {
	registerPublicGrammar()
	registerGuidanceRefreshEntryGrammar()
	registerInstallGuidanceGrammar()
	registerMcpEntryGrammar()
	registerNativeHandoffEntryGrammar()
	registerSetupStatusGrammar()
	registerUninstallEntryGrammar()
	registerUpgradeEntryGrammar()
})

func registerPublicGrammar() {
	// Public help also reserves the names of commands whose execution is pending.
	grammar.children = append(grammar.children, commandSpec{name: "upgrade", visibleAlias: "update"})
	registerPublicHelpTopics(&grammar)
	extensionInstall := grammar.child("extension").child("install")
	extensionInstall.operands = []operandSpec{required("name")}
	extensionInstall.options = []string{"yes", "prefix", "channel", "to", "repair", "archive", "manifest", "skills"}
	extensionUpgrade := grammar.child("extension").child("upgrade")
	extensionUpgrade.operands = []operandSpec{required("name")}
	extensionUpgrade.options = []string{"yes", "prefix", "channel", "to", "unpin"}
	extensionRemove := grammar.child("extension").child("rm")
	extensionRemove.aliases = []string{"uninstall"}
	extensionRemove.operands = []operandSpec{required("name")}
	extensionRemove.options = []string{"yes", "prefix"}
	options = append(options,
		optionSpec{name: "repair"},
		optionSpec{name: "archive", value: true},
		optionSpec{name: "manifest", value: true},
		optionSpec{name: "skills"},
		optionSpec{name: "progress"},
		optionSpec{name: "complete"})
	registerOrchGrammar()
	registerEvaluatorGrammar()
	registerWorkspaceGrammar()
	for _, name := range []string{
		"team",
		"__consumption-sample", "__native-compact-database",
		"__native-install", "__native-refresh-integrations", "__native-refresh-skills",
		"__native-rename-database", "__native-schema",
	} {
		grammar.children = append(grammar.children, commandSpec{name: name, hidden: true})
	}
	grammar.children = append(grammar.children,
		commandSpec{name: "__native-upgrade-extensions", summary: "Internal extension upgrade plan/apply", hidden: true, options: []string{"plan", "yes", "progress", "complete"}},
		commandSpec{name: "__allowance", summary: "Internal bounded intake of provider allowance observations", hidden: true, operands: []operandSpec{required("provider")}},
		commandSpec{name: "__rule-hook", summary: "Internal observe-only shell rule callback", hidden: true, humanOnly: true, operands: []operandSpec{required("provider")}},
		commandSpec{name: "__member-operation", summary: "Internal finite worker of one member operation", hidden: true, operands: []operandSpec{required("identity-id"), required("operation-id")}},
		commandSpec{name: takeOverCommand, summary: "Internal hand-over of a restart to an older launcher", hidden: true, operands: []operandSpec{required("identity-id"), required("pid"), required("start")}},
		commandSpec{name: "__clock", summary: "Internal background clock", hidden: true, humanOnly: true},
		commandSpec{name: "__flush", summary: "Internal finite hook queue flusher", hidden: true, operands: []operandSpec{required("log-id")}},
		commandSpec{name: "__pty-serve", summary: "Internal built-in host member supervisor", hidden: true, trailing: true,
			options:  []string{"terminal-owner", "member-pid", "member-start", "created-ms", "terminal-directory"},
			operands: []operandSpec{required("directory"), required("id"), required("cols"), required("rows"), required("program")}},
		commandSpec{name: runtime.HeadlessCommand, summary: "Internal runner of an agent without a screen", hidden: true, humanOnly: true, trailing: true,
			operands: []operandSpec{required("provider"), required("pane"), required("start"), required("program")}},
		commandSpec{name: "__reply-notice-worker", summary: "Internal bounded reply notice worker", hidden: true, humanOnly: true, operands: []operandSpec{required("batch-id"), required("log-id")}},
		commandSpec{name: "__request-observer", summary: "Internal bounded request timeout observer", hidden: true, humanOnly: true, operands: []operandSpec{required("request-id")}},
		commandSpec{name: "__completion-script", summary: "Internal shell completion script", hidden: true, humanOnly: true, operands: []operandSpec{required("shell")}},
		commandSpec{name: "__complete", summary: "Internal shell completion context", hidden: true, humanOnly: true, trailing: true, options: []string{"literal", "zsh-order"}},
		commandSpec{name: "__channel-server", summary: "Internal channel supervisor", hidden: true, humanOnly: true,
			operands: []operandSpec{required("provider"), required("binding"), required("generation"), required("directory")}},
	)
	grammar.children = append(grammar.children, commandSpec{
		name: "__hook", hidden: true, summary: "Internal bounded provider lifecycle callback",
		operands: []operandSpec{required("provider")}, options: []string{"activity-only", "worker", "caller-session", "work-budget-ms"},
	})
	grammar.children = append(grammar.children, commandSpec{
		name: "__digest-hook", aliases: []string{"__focus-hook"}, hidden: true,
		summary: "Internal launch-admitted Digest continuation", operands: []operandSpec{required("provider")},
		options: []string{"activity-only", "launch", "discover-launch", "worker", "work-budget-ms"},
	})
}
