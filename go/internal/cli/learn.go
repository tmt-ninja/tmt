package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func learnUsage(inv invocation) string {
	list, topic := inv.has("topics"), len(inv.operands) > 0
	usage := flavor.Binary + " learn --skill [<skill>]"
	switch {
	case list:
		usage += " --topics [TOPIC]"
	case topic:
		usage += " <TOPIC>"
	}
	if !inv.has("skill") && (list || topic) {
		return "the following required arguments were not provided:\n  --skill [<skill>]\n\nUsage: " + usage
	}
	if list && topic {
		return "the argument '--topics' cannot be used with '[TOPIC]'\n\nUsage: " + usage
	}
	if !inv.has("skill") {
		return ""
	}
	skill := inv.options["skill"]
	names := skills.Names()
	if !slices.Contains(names, skill) {
		return fmt.Sprintf("invalid value '%s' for '--skill [<skill>]'\n  [possible values: %s]", skill, strings.Join(names, ", "))
	}
	if !list && !topic {
		return ""
	}
	topics, err := skills.Topics(skill)
	if err != nil {
		return fmt.Sprintf("Could not read reference topics for %s.", skill)
	}
	if len(topics) == 0 {
		return fmt.Sprintf("The %s skill has no reference topics", skill)
	}
	if topic && !slices.Contains(topics, inv.operands[0]) {
		return fmt.Sprintf("Unknown %s reference topic '%s'. Topics: %s", skill, inv.operands[0], strings.Join(topics, ", "))
	}
	return ""
}

func writeLearn(w io.Writer, inv invocation) error {
	skill := inv.options["skill"]
	if skill == "" {
		runtime := "Native alpha: standalone runtime, no Node.js or daemon required."
		if !flavor.NativeCompatible {
			runtime = "The Go preview is a standalone runtime and requires no Node.js or daemon."
		}
		names := drivers.NativeExecutables()
		_, err := fmt.Fprintf(w, learnQuickStart, runtime, strings.Join(names[:], ", "))
		return err
	}
	if inv.has("topics") {
		topics, err := skills.Topics(skill)
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, strings.Join(topics, "\n")+"\n")
		return err
	}
	var content []byte
	var err error
	if len(inv.operands) > 0 {
		content, err = skills.ReadTopic(skill, inv.operands[0])
	} else {
		content, err = skills.ReadGuide(skill)
	}
	if err != nil {
		return err
	}
	_, err = w.Write(content)
	return err
}

const learnQuickStart = `TMT — collaborate with terminal agents through durable exchanges.

%s

Start with ` + flavor.Binary + ` install, then reload your agent's skills.
Providers: %s. Use install all or install --dir <skills-root>.
Installation is non-interactive and does not install agent applications.

  ` + flavor.Binary + ` name alice             Bind this pane temporarily; add -s to save it.
  ` + flavor.Binary + ` add %%14 reviewer       Bind another pane by stable ID.
  ` + flavor.Binary + ` marked reviewer        Bind the pane explicitly marked in tmux.
  ` + flavor.Binary + ` ls                     Show lifetime and verified presence.
  ` + flavor.Binary + ` talk reviewer 'Review this patch' --timeout 300 --json
  ` + flavor.Binary + ` talk reviewer 'Run the tests' --detach --json
  ` + flavor.Binary + ` result <request-id> --json
  ` + flavor.Binary + ` x ackall --identity coordinator
  ` + flavor.Binary + ` config show --json

Talk waits for ` + flavor.Binary + ` reply, not terminal output. Use exactly the supplied
request ID and receipt with reply --message, --file or --stdin. Submit the
complete result before showing a brief truthful user summary. Timeout ends
only the observer; preserve the request ID and do not automatically resend.

Outside tmux, use an existing --identity for attributed talk or x.
Create saved identities with ` + flavor.Binary + ` identity create <name>. Talk to an
identity with no pane queues for its inbox; x listen is one bounded incoming
wait. Reads never ack.

Read ` + flavor.Binary + ` learn --skill for current safety and usage guidance, and
` + flavor.Binary + ` learn --skill tmt --topics for its references. Use ` + flavor.Binary + ` help for options.
Managed native installations use ` + flavor.Binary + ` upgrade; package-manager installations use their original manager.
`
