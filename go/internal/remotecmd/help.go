package remotecmd

import "github.com/tmt-ninja/tmt/go/internal/clistyle"

var commandOrder = []string{"open", "members", "agents", "login", "rotate", "serve", "on", "off", "diagnostics", "backup", "stop", "restart", "status", "pair", "settings", "approve", "cancel"}

// forwardingStays belongs to every command that closes a network entry.
const forwardingStays = "Remote does not change Tailscale: a forwarding rule for the network entry stays. Look at it with tailscale serve status."

var helpOption = clistyle.HelpOption{Short: 'h', Long: "help", Description: "Print help"}
var jsonOption = clistyle.HelpOption{Long: "json", Description: "Print JSON"}

func rootHelp() clistyle.HelpSpec {
	root := clistyle.HelpSpec{
		Program: program, Usage: "[OPTIONS] <COMMAND>", Summary: "Optional local remote door (pilot)",
		Options:  []clistyle.HelpOption{helpOption, {Short: 'V', Long: "version", Description: "Print version"}},
		Details:  "Paired devices dispatch through the public core API. Held sends require local approval. Core never listens.",
		Examples: []clistyle.Example{{Command: program + " serve", Note: "Open the owner-device loopback door"}},
	}
	for _, command := range commandOrder {
		root.Commands = append(root.Commands, clistyle.HelpEntry{Name: command, Description: commandHelp[command].Summary})
	}
	return root
}

func remoteHelp(name, usage, summary, details, example, note string, opts ...clistyle.HelpOption) clistyle.HelpSpec {
	return clistyle.HelpSpec{Program: program + " " + name, Usage: usage, Summary: summary, Details: details,
		Options:  append([]clistyle.HelpOption{helpOption, jsonOption}, opts...),
		Examples: []clistyle.Example{{Command: program + " " + example, Note: note}}}
}

var commandHelp = map[string]clistyle.HelpSpec{
	"backup": remoteHelp("backup", "objects --output <FILE> --json", "Back up the Remote attachment ledger",
		"Copies only the object list, including while the door is running. Use a new file in a private directory. Back up attachment payloads separately.",
		"backup objects --output backup/remote/objects.db --json", "Check and publish a consistent SQLite copy",
		clistyle.HelpOption{Long: "output", Value: "<FILE>", Description: "New file in an owned 0700 directory"}),
	"agents": remoteHelp("agents", "create <name> [--owner <member-id>] [--confirm]", "Invite an agent owned by a person", "The sole active network owner is the default. Share the one-time fragment privately.", "agents create helper", "Create a CLI invitation"),
	"login":  remoteHelp("login", "<https-join-address>", "Enrol a CLI device", "Supply only the fragment on stdin or in TMT_REMOTE_INVITE. Never put the fragment in the command line.", "login https://door.example/r/abcdefghijklmnop/join", "Read the invitation from stdin"),
	"rotate": remoteHelp("rotate", "", "Replace this device key", "Retry after a lost response to recover the staged device.", "rotate", "Rotate this device"),
	"open": remoteHelp("open", "[OPTIONS] [target]", "Open a local page and connect this browser",
		"Only a short path on the running local door is accepted. New browsers receive read-only access. While a manual pairing is open, the page opens without connecting a new browser. Printed links never contain a pairing code. --json alone never opens; --open explicitly opens even with --json. --no-open always suppresses opening.",
		"open /remote/overview", "Open this Remote overview",
		clistyle.HelpOption{Long: "open", Description: "Open even when automatic opening is suppressed"},
		clistyle.HelpOption{Long: "no-open", Description: "Print the short link without opening or pairing"}),
	"members": remoteHelp("members", "[OPTIONS] [COMMAND]", "List people paired with this Remote", "Local owner only. Works while Remote is stopped. Invite with members invite <name> [--role owner|user] [--confirm]. Confirm a device with members confirm <invite-id> <four words>. Person names and machine names are separate. Ambiguous names require a member ID.",
		"members --json", "Read the people roster and current revisions"),
	"serve": remoteHelp("serve", "[OPTIONS]", "Start the Remote door on loopback by default",
		"Human output starts in the background; use status and stop to inspect and end it.\n--foreground owns the door until Ctrl-C or SIGTERM. Bare --json remains foreground; use --background --json to detach.\nSigned direct sends reach core; held sends wait for local approval.\nMounts colab under <prefix>/x/colab/ while its owner-only socket exists.\nWithout --port, reuse the last bound port; if busy, refuse until freed or explicitly overridden. --port 0 selects a random unused port.",
		"serve --json", "Print the bound descriptor for local testing",
		clistyle.HelpOption{Long: "foreground", Description: "Keep the door owned by this command"},
		clistyle.HelpOption{Long: "background", Description: "Detach after the private readiness handoff"},
		clistyle.HelpOption{Long: "listen", Value: "<ip:port>", Description: "Also open a network entry; the loopback entry stays"},
		clistyle.HelpOption{Long: "public-origin", Value: "<https-origin>", Description: "Exact public origin; on Tailscale https:// and the DNSName that tailscale status --json shows, without its last dot"},
		clistyle.HelpOption{Long: "tls", Value: "<direct|proxy>", Description: "Select one TLS boundary"},
		clistyle.HelpOption{Long: "tls-cert", Value: "<file>", Description: "Direct TLS certificate"},
		clistyle.HelpOption{Long: "tls-key", Value: "<file>", Description: "Direct TLS private key"},
		clistyle.HelpOption{Long: "proxy-peers", Value: "<cidrs>", Description: "Comma-separated trusted proxy networks"},
		clistyle.HelpOption{Long: "change-origin", Description: "Revoke old network grants and change the origin"},
		clistyle.HelpOption{Long: "port", Value: "<port>", Description: "Loopback port; omitted reuses the last port, 0 selects an unused port"}),
	"on": {Program: program + " on", Summary: "Allow Remote doors again after tmt remote off",
		Options:  []clistyle.HelpOption{helpOption},
		Details:  "Needs a person's confirmation in a terminal. Starts nothing. Also replaces a settings.json that cannot be read; its other settings return to their defaults.",
		Examples: []clistyle.Example{{Command: program + " on", Note: "Confirm, then start the door with tmt remote serve"}}},
	"off": remoteHelp("off", "[OPTIONS]", "End the running door and refuse every new one",
		"Ends the TMT GUI in the browser and the connections of paired devices. Pairings and grants are kept. No flag, environment variable, extension or upgrade starts a door until tmt remote on. An agent runs this only when the person asked for it.\n"+forwardingStays,
		"off", "Keep Remote off until you turn it on again"),
	"diagnostics": remoteHelp("diagnostics", "[OPTIONS]", "Export recent local connection diagnostics",
		"Reads bounded diagnostic rings from the running local door. --since takes a positive number of seconds, minutes or hours up to 24h. Observations contain only event categories, close codes and timings.",
		"diagnostics --since 30m --json", "Copy the door and last reported tab events from the past 30 minutes",
		clistyle.HelpOption{Long: "since", Value: "<since>", Description: "Time window, for example 30m [default: 30m]"}),
	"stop": remoteHelp("stop", "[OPTIONS]", "Gracefully stop the running door and keep paired devices",
		"Uses the same shutdown path as Ctrl-C/SIGTERM. Keeps pairings and grants.\nWaits at most 40 seconds for the lifecycle lease after acknowledgment; never signals a PID.\n"+forwardingStays,
		"stop --json", "Stop through the owner-only control socket and wait for cleanup"),
	"restart": remoteHelp("restart", "[OPTIONS]", "Restart an idle background Remote at the same endpoint",
		"Foreground, legacy and busy services are left running. An open network entry is opened again as it was. Uses the existing stop and startup bounds; never signals a discovered PID or retries an uncertain restart.",
		"restart --json --no-open", "Let Remote admit and perform one restart",
		clistyle.HelpOption{Long: "no-open", Description: "Keep browser opening suppressed"}),
	"status": remoteHelp("status", "[OPTIONS]", "Inspect the running door address without changing Remote state",
		"Read-only; does not start the door or pair a device. Live addresses come from serve.\nStopped status reports only the remembered port, which is not a live address.\n--machine adds the running owner's machine UUID. --machine and --objects each require --json and cannot be combined; an older running door may not support these optional projections.",
		"status --json", "Discover the live origin and route path, or the last port when stopped",
		clistyle.HelpOption{Long: "machine", Description: "Include the live machine UUID (requires --json)"},
		clistyle.HelpOption{Long: "objects", Description: "Include live Local object-channel readiness (requires --json)"}),
	"pair": remoteHelp("pair", "[OPTIONS]", "Authorize one device; starts Remote if it is not running",
		"The device opens the link or enters the code. Compare the four words on both sides, then confirm once.\nNew pairings default to read only with no expiry. --name <text> overrides the device name; --expires <duration|never> narrows its lifetime (positive s, m, h or d, e.g. 1h or 7d).\n--talk allows this device to send to agents. --agents <uuid,...> and --hold require --talk and narrow its sending policy.\n--json streams one event per line and reads confirm or refuse from stdin.",
		"pair", "Open the pairing link in your browser, then confirm the device here",
		clistyle.HelpOption{Long: "name", Value: "<text>", Description: "Owner's final device name"},
		clistyle.HelpOption{Long: "expires", Value: "<duration|never>", Description: "Grant lifetime, such as 1h or 7d; default never [default: never]"},
		clistyle.HelpOption{Long: "talk", Description: "Allow this device to send to agents"},
		clistyle.HelpOption{Long: "agents", Value: "<agents>...", Description: "Limit sending to these agent UUIDs"},
		clistyle.HelpOption{Long: "hold", Description: "Hold sending for local approval"},
		clistyle.HelpOption{Long: "open", Description: "Open the browser when the environment permits, overriding the setting"},
		clistyle.HelpOption{Long: "no-open", Description: "Print the pairing link without opening the browser"}),
	"settings": remoteHelp("settings", "[OPTIONS] [key] [value]", "Show or change local Remote settings",
		"Browser opening defaults to on. sessions-per-device accepts a positive integer or off (default: off); changes apply at the next session open. remote-name sets the local Remote presentation name. Settings are stored only in Remote's data directory.",
		"settings open off", "Print pairing links without opening the browser"),
	"approve": remoteHelp("approve", "[OPTIONS] <operation-id>", "Confirm one frozen held operation locally",
		"Only the local owner can approve. --json emits held/ended events and reads one confirm/refuse JSON line from stdin.",
		"approve <operation-id>", "Inspect the exact frozen message, then confirm once"),
	"cancel": remoteHelp("cancel", "[OPTIONS] <operation-id>", "Cancel one held operation locally",
		"Cancellation cannot undo a dispatch that already started.",
		"cancel <operation-id>", "Cancel without creating a core request"),
}

var memberCommands = []struct{ action, operands, summary, details string }{
	{"machines", "<member>", "List one member's machines", "Use a stable member ID or exact unique person name. Inactive machines grant no sending authority."},
	{"rename", "<member> <name>", "Rename one person", "Keep machine names and authority unchanged."},
	{"sending", "<member> <on|off>", "Enable or disable sending for one person", "Other grant policy and explicit hold stay unchanged."},
	{"revoke", "<member>", "Revoke one person, their machines and their agents", "Use it when a device is lost or the person must not come back. To take away one device only, use members remove-machine. Works while Remote is stopped. Re-read members after an interrupted command before running it again."},
	{"rename-machine", "<client-id> <name>", "Rename one machine", "Use an exact client ID. The person keeps their name."},
	{"remove-machine", "<client-id>", "Revoke one exact machine", "Use it when the person goes on with another device; members machines <member> lists the client IDs. A person invited to the network entry stays, also without a machine, and so do their agents. A person paired on this computer is revoked with their last machine. To end all access of a person, use members revoke."},
	{"designate", "<client-id>", "Designate the owner's browser", "Only a live browser for this door can be designated."},
	{"undesignate", "", "Remove browser management authority", "Local recovery works while Remote is stopped. Browser pairing and agent policy stay unchanged."},
}

func memberHelp(action string) (clistyle.HelpSpec, bool) {
	page := []clistyle.HelpOption{{Long: "cursor", Value: "<cursor>", Description: "Continue the same bounded view"}, {Long: "limit", Value: "<limit>", Description: "Maximum rows on this page [default: 50]"}}
	if action == "" {
		spec := commandHelp["members"]
		spec.Options = append(spec.Options, page...)
		for _, item := range memberCommands {
			spec.Commands = append(spec.Commands, clistyle.HelpEntry{Name: item.action, Description: item.summary})
		}
		return spec, true
	}
	for _, item := range memberCommands {
		if action != item.action {
			continue
		}
		opts := page
		if action != "machines" {
			opts = []clistyle.HelpOption{{Long: "member-revision", Value: "<revision>", Description: "Require this observed member revision"}}
			if machineAction(action) {
				opts = append(opts, clistyle.HelpOption{Long: "grant-revision", Value: "<revision>", Description: "Require this observed machine grant revision"})
			}
		}
		usage, example := "[OPTIONS]", "members "+action
		if item.operands != "" {
			usage += " " + item.operands
			example += " " + item.operands
		}
		return remoteHelp("members "+action, usage, item.summary, item.details, example+" --json", item.summary, opts...), true
	}
	return clistyle.HelpSpec{}, false
}

func helpFor(name string) (clistyle.HelpSpec, bool) {
	if name == "members" {
		return memberHelp("")
	}
	spec, found := commandHelp[name]
	if name == "settings" {
		spec.Examples = append(spec.Examples, clistyle.Example{Command: program + " settings remote-name 'Studio Remote'", Note: "Name this local Remote"})
	}
	if name == "launch" {
		spec = commandHelp["open"]
		spec.Program = program + " launch"
		spec.Usage = "[OPTIONS] <target>"
		spec.Options = nil
		for _, option := range commandHelp["open"].Options {
			if option.Long != "json" {
				spec.Options = append(spec.Options, option)
			}
		}
		return spec, true
	}
	return spec, found
}
