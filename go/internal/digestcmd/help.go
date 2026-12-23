package digestcmd

import "github.com/tmt-ninja/tmt/go/internal/clistyle"

func commandHelp() map[route]clistyle.HelpSpec {
	return map[route]clistyle.HelpSpec{
		rulesRoute: {
			Program: "tmt digest rules",
			Usage:   "<list|show|set|revert|delete|history|try|dry-run|effect> [ID] --team TEAM [--seat SEAT] [--json]",
			Summary: "Review and change Digest rules",
			Details: "TEAM is a room name or ID, or a squad name as tmt ops squad ls shows it. For set use --file PATH, --mode observe|enforce or --enabled true|false. Delete permanently retires the ID. Use list or show --all to include deleted rules. Set, revert and delete require --reason TEXT and --if-revision N (0 creates a rule). Use try ID --seat SEAT to simulate a timer or active discipline rule without sending. Use set --dry-run for a preview, dry-run --file PATH --since 1h for replay, and effect --revision N --window 1h to compare wake turns.",
			Examples: []clistyle.Example{
				{Command: "tmt digest rules list --team core --json", Note: "List the team's rules"},
				{Command: "tmt digest rules try report --team core --seat worker --json", Note: "Simulate one report timer occurrence without waking worker"},
			},
		},
		memberRoute: {
			Program: "tmt digest",
			Usage:   "[OPTIONS] <MEMBER> <DURATION|auto|off|default>\n       tmt digest <COMMAND>",
			Summary: "Set a member's digest mode",
			Commands: []clistyle.HelpEntry{
				{Name: "rules", Description: "Manage and audit team rules"},
				{Name: "global", Description: "Turn Digest on or off for everyone, or set the global default mode"},
				{Name: "tick", Description: "Run the unified finite clock, including Digest delivery"},
				{Name: "skill", Description: "Print the bundled Digest skill"},
				{Name: "usage", Description: "Report token usage, account limits and message flow"},
				{Name: "decisions", Description: "List the delivery decisions each tick recorded, or report what the digests saved"},
				{Name: "status", Description: "Read digest settings, held messages and labels for all members"},
			},
			Arguments: []clistyle.HelpEntry{
				{Name: "<MEMBER>", Description: "Saved identity name or UUID"},
				{Name: "<DURATION|auto|off|default>", Description: "Duration such as 30s, 5m or 1h, or auto, off or default"},
			},
			Options: []clistyle.HelpOption{
				{Short: 'h', Long: "help", Description: "Print help"},
				{Long: "max-wait", Value: "<DURATION>", Description: "With auto: end a hold after this long (30s to 1h, default 5m)"},
				{Long: "max-count", Value: "<COUNT>", Description: "With auto: end a hold at this many messages (1 to 100, default 5)"},
				{Long: "json", Value: "", Description: "Output one JSON document"},
			},
			Details: "The member itself, its squad's lead, every agent with a lead's rights (tmt orch leads) and the user can change it. Use a duration, auto or off to save a member override (off delivers messages normally). With auto, --max-wait (30s to 1h, default 5m) and --max-count (1 to 100, default 5) set when a hold must end; a value left out keeps the stored one, then the global one, then the default. Use default to remove it and inherit the global default. Set the global default with tmt digest global; the flush count (flushCount) is configured in digest.toml. Run tmt digest tick once a minute to apply settings and deliver due digests; Core still checks that each member is ready to receive them.",
			Examples: []clistyle.Example{
				{Command: "tmt digest worker 5m", Note: "Save an interval for a member"},
				{Command: "tmt digest worker auto --max-wait 90s --max-count 3", Note: "Auto for this member, sent after 90 seconds or 3 held messages"},
				{Command: "tmt digest worker default", Note: "Remove the member setting and inherit the global default"},
			},
		},
		globalRoute: {
			Program: "tmt digest global",
			Usage:   "[OPTIONS] <on|off|auto|DURATION>",
			Summary: "Turn Digest on or off for everyone, or set the global default mode",
			Arguments: []clistyle.HelpEntry{
				{Name: "<on|off|auto|DURATION>", Description: "on or off for everyone, or auto or a duration such as 30s, 5m or 1h"},
			},
			Options: []clistyle.HelpOption{
				{Short: 'h', Long: "help", Description: "Print help"},
				{Long: "max-wait", Value: "<DURATION>", Description: "With auto: end a hold after this long (30s to 1h, default 5m)"},
				{Long: "max-count", Value: "<COUNT>", Description: "With auto: end a hold at this many messages (1 to 100, default 5)"},
				{Long: "json", Value: "", Description: "Output one JSON document"},
			},
			Details: "A mode (auto or a duration such as 10m) saves what every member without its own setting inherits, turns Digest on, and records who set it; that person's messages pass the hold of every member that inherits it. A person marked with tmt identity meta set user true already passes every hold and does not need this. Without a caller identity nothing is recorded. off turns Digest off for everyone: nothing is held or merged, held messages are sent now, and no stored member or default setting changes. on turns it back on with the settings you had. A tick starts now to apply the change without waiting for the next minute. The switch is the enabled key in digest.toml (absent means on). With auto, --max-wait (30s to 1h, default 5m) and --max-count (1 to 100, default 5) set the caps of every auto member that has none of its own; they stay stored when the default later changes.",
			Examples: []clistyle.Example{
				{Command: "tmt digest global off", Note: "Send every message one by one; all stored settings are kept"},
				{Command: "tmt digest global on", Note: "Batch again with the settings you had"},
				{Command: "tmt digest global auto --max-wait 90s --max-count 5", Note: "Auto for everyone without their own setting, ending a hold after 90 seconds or 5 messages"},
			},
		},
		tickRoute: {
			Program: "tmt digest tick",
			Usage:   "",
			Summary: "Run the unified finite clock, including Digest delivery",
			Options: []clistyle.HelpOption{
				{Short: 'h', Long: "help", Description: "Print help"},
			},
			Details: "This entry forwards to the unified tmt tick owner. A competing clock refuses with its current holder. Each finite run observes jobs and Digest delivery until this minute ends. With an interval, held messages are delivered once the oldest has waited that long, or sooner when the flush count is reached. With auto, messages are held while the member is busy and delivered as one digest when it is idle or its turn ends, and at the latest once five are held or the oldest has waited five minutes; the tick keeps the hold alive, so without it auto falls back to normal delivery within two minutes. off delivers messages normally.",
			Examples: []clistyle.Example{
				{Command: "tmt digest tick", Note: "Run jobs and Digest for this minute through Core"},
			},
		},
		skillRoute: {
			Program: "tmt digest skill",
			Usage:   "",
			Summary: "Print the bundled Digest skill",
			Options: []clistyle.HelpOption{
				{Short: 'h', Long: "help", Description: "Print help"},
			},
			Details: "Prints the exact bundled skill without Core discovery or storage access.",
			Examples: []clistyle.Example{
				{Command: "tmt digest skill", Note: "Read the bundled instructions"},
			},
		},
		statusRoute: {
			Program: "tmt digest status",
			Usage:   "[OPTIONS]",
			Summary: "Read digest settings, held messages and labels for all members",
			Options: []clistyle.HelpOption{
				{Short: 'h', Long: "help", Description: "Print help"},
				{Long: "window", Value: "<WINDOW>", Description: "Savings window ending at the collected evidence watermark [default: 24h] [possible values: 24h, 7d, 30d, lifetime]"},
				{Long: "max-buckets", Value: "<N>", Description: "Cut savings.series as Core's consumption.history maxBuckets does (1-720; not with lifetime)"},
				{Long: "json", Value: "", Description: "Output one JSON document"},
			},
			Details: "Reads Core identities and held-message stats in batches. Unavailable stats stay unknown. Savings estimate context inputs avoided since Digest collection began, never billed tokens. This command does not tick or deliver messages.",
			Examples: []clistyle.Example{
				{Command: "tmt digest status", Note: "See every member's mode and held messages"},
				{Command: "tmt digest status --json", Note: "Read one status document without changing settings or delivering messages"},
			},
		},
		decisionsRoute: {
			Program: "tmt digest decisions",
			Usage:   "[OPTIONS]",
			Summary: "List the delivery decisions each tick recorded, or report what the digests saved",
			Options: []clistyle.HelpOption{
				{Short: 'h', Long: "help", Description: "Print help"},
				{Long: "since", Value: "<SINCE>", Description: "Window ending now [default: 24h] [possible values: 24h, 7d, 30d]"},
				{Long: "report", Value: "", Description: "Report the turns the delivered digests saved, instead of listing decisions"},
				{Long: "recompute", Value: "<INTERVAL>", Description: "Also estimate the same arrivals under another interval, such as 20m"},
				{Long: "flush-count", Value: "<N>", Description: "Flush count for the recomputed interval (default: the configured one)"},
				{Long: "json", Value: "", Description: "Output one JSON document"},
			},
			Details: "Each row names the rule that decided a member (interval_deadline, flush_count, auto_hold, auto_cap, auto_idle_point (rows recorded before auto held messages), off or not_due), the held count and oldest held age it saw, and Core's answer to the delivery opportunity. Rows hold counts and times only, never message text. A row is written when a member's rule, answer or oldest held message changes, and holds until that member's next row. With --report, every member and the total show the messages delivered, the deliveries that took them (the baseline is one delivery per message), the turns saved (an upper bound, because a busy agent may combine queued messages anyway), and the delay from arrival to delivery; --recompute INTERVAL adds the same figures for that interval, estimated from arrival times only, so its delay is a lower bound and it compares rules rather than predicting them. This command does not tick or deliver messages.",
			Examples: []clistyle.Example{
				{Command: "tmt digest decisions", Note: "List the last 24 hours of recorded decisions"},
				{Command: "tmt digest decisions --report", Note: "Turns saved and delay against delivering every message on its own"},
				{Command: "tmt digest decisions --report --recompute 20m --json", Note: "Also estimate what a 20m interval would have done"},
			},
		},
		usageRoute: {
			Program: "tmt digest usage",
			Usage:   "<COMMAND>",
			Summary: "Report token usage, account limits and message flow",
			Commands: []clistyle.HelpEntry{
				{Name: "report", Description: "Report token usage, account limits and message flow for all members"},
			},
			Options: []clistyle.HelpOption{
				{Short: 'h', Long: "help", Description: "Print help"},
			},
			Details: "Reads Core only; Digest keeps no usage store.",
			Examples: []clistyle.Example{
				{Command: "tmt digest usage report --json", Note: "Read the last 24 hours as one JSON document"},
			},
		},
		reportRoute: {
			Program: "tmt digest usage report",
			Usage:   "[OPTIONS] <--json|--csv <TABLE>|--explain-price>",
			Summary: "Report token usage, account limits and message flow for all members",
			Options: []clistyle.HelpOption{
				{Short: 'h', Long: "help", Description: "Print help"},
				{Long: "since", Value: "<SINCE>", Description: "Window ending at the last completed 5-minute boundary [default: 24h] [possible values: 1h, 24h, 7d, 30d]"},
				{Long: "from", Value: "<RFC3339>", Description: "Report from this instant (at most 32 days ago) to now, with spend per provider"},
				{Long: "json", Value: "", Description: "Output one JSON document"},
				{Long: "csv", Value: "<TABLE>", Description: "Output one CSV table: usage, credits or exchange [possible values: usage, credits, exchange]"},
				{Long: "explain-price", Value: "", Description: "Show the price row used for each model, or why it has no price: as text, or added to the document with --json (not with --csv)"},
			},
			Details: "Windows end at the last completed 5-minute boundary (window.toMs). Missing evidence is reported as unavailable, never as zero; Claude account limits are unavailable because Core has no source for them. CSV rows equal the JSON rows; a text cell starting with =, +, -, @, tab or carriage return gets a leading ' so a spreadsheet never reads it as a formula.",
			Examples: []clistyle.Example{
				{Command: "tmt digest usage report --json", Note: "Read the last 24 hours as one JSON document"},
				{Command: "tmt digest usage report --since 7d --csv usage", Note: "Export the week's token usage per member and model as CSV"},
				{Command: "tmt digest usage report --from 2026-12-01T00:00:00+08:00 --json", Note: "Read spend per provider since the start of a billing period"},
			},
		},
	}
}
