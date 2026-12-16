package colabcmd

import (
	"context"
	"errors"
)

// Dashboard actions: each applies one closed JSON body to the exact
// revision dashboard read returned.
var dashboardActions = map[string]string{
	"item-add":        "item.add",
	"item-remove":     "item.remove",
	"item-move":       "item.move",
	"item-set":        "item.set",
	"summary-set":     "summary.set",
	"summary-clear":   "summary.clear",
	"reading-suggest": "reading.suggest",
}

func (c *command) dashboardAction(ctx context.Context, verb, id string, args []string) error {
	action := dashboardActions[verb]
	flags := map[string]string{}
	for len(args) >= 2 && (args[0] == "--expected-revision" || args[0] == "--file") {
		if _, dup := flags[args[0]]; dup {
			return errors.New("invalid Colab command")
		}
		flags[args[0]], args = args[1], args[2:]
	}
	revision := flags["--expected-revision"]
	_, file := flags["--file"]
	if len(args) != 0 || revision == "" || file == (action == "summary.clear") {
		return errors.New("invalid Colab command")
	}
	body := object{}
	if file {
		raw, err := readSource(c.stdin, flags["--file"])
		if err != nil {
			return err
		}
		value, err := decodeInput(raw)
		if body, _ = value.(object); err != nil || body == nil {
			return errors.New("invalid Colab command")
		}
	}
	return c.structured(ctx, id, revision, "shell", action, body, object{})
}
