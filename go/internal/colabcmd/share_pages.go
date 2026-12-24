//go:build colabshare

package colabcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func init() {
	usages = append(usages,
		"share workspace ls [--json]",
		"share workspace add NAME ADDRESS --key-file FILE|- [--json]",
		"share workspace remove NAME [--json]",
		"share workspace default NAME [--json]",
	)
}

// shareService runs the commands of the share service. Any other word is one of
// today's share commands.
func (c *command) shareService(ctx context.Context, args []string) (known bool, err error) {
	if len(args) == 0 || args[0] != "workspace" {
		return false, nil
	}
	return true, c.shareWorkspace(ctx, args[1:])
}

func (c *command) shareWorkspace(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errInputInvalid
	}
	verb, args := args[0], args[1:]
	switch verb {
	case "ls", "list":
		if len(args) != 0 {
			return errInputInvalid
		}
		list, err := shares.Read(c.root)
		if err != nil {
			return err
		}
		return c.printWorkspaces(list)
	case "add":
		return c.addWorkspace(ctx, args)
	case "remove", "rm", "default":
		if len(args) != 1 {
			return errInputInvalid
		}
		name := args[0]
		change := (*shares.Workspaces).Remove
		if verb == "default" {
			change = (*shares.Workspaces).SetDefault
		} else {
			verb = "remove"
		}
		if err := c.personOnly("share workspace " + verb + " " + shellWord(name)); err != nil {
			return err
		}
		return c.changeWorkspaces(ctx, func(w *shares.Workspaces) error { return change(w, name) })
	}
	return errInputInvalid
}

func (c *command) addWorkspace(ctx context.Context, args []string) error {
	var words []string
	var file string
	for len(args) > 0 {
		value, joined := strings.CutPrefix(args[0], "--key-file=")
		switch {
		case args[0] == "--key-file" && len(args) > 1:
			value, args = args[1], args[1:]
		case joined:
		case strings.HasPrefix(args[0], "-"):
			return errInputInvalid
		default:
			words, args = append(words, args[0]), args[1:]
			continue
		}
		if file != "" || value == "" {
			return errInputInvalid
		}
		file, args = value, args[1:]
	}
	if len(words) != 2 || file == "" {
		return errInputInvalid
	}
	x := shares.Workspace{Name: words[0], Address: words[1]}
	if err := c.personOnly(fmt.Sprintf("share workspace add %s %s --key-file %s", shellWord(x.Name), shellWord(x.Address), shellWord(file))); err != nil {
		return err
	}
	raw, err := serve.ReadLinkSeed(c.stdin, file)
	if err != nil {
		return says(errInputInvalid, "The workspace was not added: its key could not be read. --key-file takes a file that only you can read (mode 0600), or - for standard input.")
	}
	defer clear(raw)
	x.Key = strings.TrimRight(string(raw), "\r\n")
	return c.changeWorkspaces(ctx, func(w *shares.Workspaces) error { return w.Add(x) })
}

func (c *command) changeWorkspaces(ctx context.Context, change func(*shares.Workspaces) error) error {
	list, err := shares.Change(ctx, c.root, change)
	if err != nil {
		return workspaceRefusal(err)
	}
	return c.printWorkspaces(list)
}

// printWorkspaces never shows a key.
func (c *command) printWorkspaces(list shares.Workspaces) error {
	rows := []object{}
	for _, w := range list.List {
		rows = append(rows, object{"name": w.Name, "address": w.Address, "default": w.Name == list.Default})
	}
	if c.json {
		return c.print(object{"workspaces": rows})
	}
	if len(rows) == 0 {
		_, err := fmt.Fprintln(c.out, "There are no share workspaces yet. Add one with tmt colab share workspace add NAME ADDRESS --key-file FILE.")
		return err
	}
	for _, row := range rows {
		mark := ""
		if row["default"] == true {
			mark = "  (default)"
		}
		if _, err := fmt.Fprintf(c.out, "%s  %s%s\n", row["name"], row["address"], mark); err != nil {
			return err
		}
	}
	if list.Default == "" {
		_, err := fmt.Fprintln(c.out, "None of them is the default. Choose one with tmt colab share workspace default NAME.")
		return err
	}
	return nil
}

func workspaceRefusal(err error) error {
	for cause, text := range map[error]string{
		shares.ErrName:    "The workspace was not added: its name takes 1 to 40 lowercase letters, digits and hyphens.",
		shares.ErrAddress: "The workspace was not added: for now a share service runs on this computer only. Give its address with the port, such as http://127.0.0.1:7420.",
		shares.ErrKey:     "The workspace was not added: this is not the owner key of a share service. Use the key file that the service made at its first start.",
		shares.ErrTaken:   "The workspace was not added: another one has this name. Choose another name, or remove that one first.",
		shares.ErrUnknown: "There is no share workspace with this name, so nothing was changed. tmt colab share workspace ls lists them.",
	} {
		if errors.Is(err, cause) {
			return says(errInputInvalid, "%s", text)
		}
	}
	return err
}

// personOnly refuses everybody but a person at this computer. command is what
// an agent shows them.
func (c *command) personOnly(command string) error {
	isPerson := c.person
	if isPerson == nil {
		isPerson = c.callerIsPerson
	}
	if isPerson() {
		return nil
	}
	return &humanRequired{command}
}

// callerIsPerson asks Core who runs this command. Doubt is no person.
func (c *command) callerIsPerson() bool {
	out, failure := invoke.Run(invoke.Request{Program: c.core, Args: []string{"whoami", "--json"}, Deadline: time.Now().Add(5 * time.Second), MaxStreamBytes: 64 << 10}, c.stop.Load)
	var caller struct{ CallerKind string }
	return failure == nil && json.Unmarshal(out.Stdout, &caller) == nil && caller.CallerKind == "human"
}

// shellWord is a word as a person can paste it.
func shellWord(word string) string {
	if word != "" && !strings.ContainsFunc(word, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:@", r))
	}) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
