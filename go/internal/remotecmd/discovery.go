package remotecmd

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/line"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/operations"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func discovery(command string, args []string, out, stderr *os.File) int {
	projection := control.Ordinary
	asJSON := false
	var projected string
	for _, arg := range args {
		switch {
		case arg == "--json" && !asJSON:
			asJSON = true
		case command == "status" && projection == control.Ordinary && arg == "--objects":
			projection = control.Objects
			projected = arg
		case command == "status" && projection == control.Ordinary && arg == "--machine":
			projection = control.Machine
			projected = arg
		case projected != "" && (arg == "--machine" || arg == "--objects") && arg != projected:
			return optionFailure(stderr, conflictingOptions(command, projected, arg))
		default:
			return optionFailure(stderr, unexpectedOption(command, arg))
		}
	}
	if !asJSON && projection != control.Ordinary {
		return optionFailure(stderr, requiredOption(command, "--json", "--json "+projected))
	}
	return result(discover(command, projection, asJSON, out), asJSON, out, stderr)
}

func discover(command string, projection control.Projection, asJSON bool, out *os.File) error {
	root, err := discoveryRoot()
	if err != nil {
		return err
	}
	client := control.Client{Directory: filepath.Join(root, "remote")}
	ctx := context.Background()
	term := clistyle.OutputTerminal(out, asJSON, nil)
	if command == "stop" {
		entry := openEntry(ctx, client)
		stopped, err := client.Stop(ctx)
		if err != nil {
			return err
		}
		if stopped {
			deadline, cancel := context.WithTimeout(ctx, control.StopWait)
			defer cancel()
			if err := remotestore.ConfirmStop(deadline, root); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(out, map[string]bool{"stopped": true})
			}
			if err := clistyle.WriteSuccess(out, term, "Stopped Remote; paired devices are kept"); err != nil {
				return err
			}
			return reopenStep(out, entry)
		}
	} else {
		live, err := client.Status(ctx, projection)
		if err != nil {
			return err
		}
		if live != nil {
			if asJSON {
				return writeJSON(out, live)
			}
			var origin, path string
			if json.Unmarshal(live["origin"], &origin) != nil || json.Unmarshal(live["path"], &path) != nil {
				return errors.New("invalid live address")
			}
			if err := clistyle.WriteSuccess(out, term, "Remote is running"); err != nil {
				return err
			}
			if _, err := fmt.Fprintln(out, origin+path); err != nil {
				return err
			}
			_, err = fmt.Fprint(out, sharingSays(live))
			return err
		}
	}
	port, known, err := remotestore.StoppedPort(ctx, root)
	if err != nil {
		return remotestore.DoorError(err)
	}
	answer := map[string]any{"running": false}
	detail, hint := "Remote is not running", ""
	if command == "status" {
		answer["lastPort"] = nil
		if known {
			answer["lastPort"] = port
			detail += fmt.Sprintf("; last bound port %d", port)
		}
		// The contract fixes the JSON document at two keys; settings has the state.
		switch accessState(root) {
		case "off":
			hint = "Remote is turned off; turn it on in a terminal with tmt remote on"
		case "damaged":
			hint = "settings.json cannot be read, so Remote stays off; run tmt remote on in a terminal"
		case "unavailable":
			hint = "the settings are busy or cannot be read now; run tmt remote status again"
		}
	}
	if asJSON {
		return writeJSON(out, answer)
	}
	return clistyle.WriteWarning(out, term, detail, hint)
}

func discoveryRoot() (string, error) {
	core, err := operations.DiscoverCore()
	if err != nil {
		return "", err
	}
	root, err := core.StorageRoot(func() bool { return false }, time.Now().Add(operations.CoreCall))
	if err != nil {
		var e *remoteprotocol.Error
		if errors.As(err, &e) && !strings.HasPrefix(e.Code, "REMOTE_") {
			return "", remoteprotocol.NewError("REMOTE_CORE_UNAVAILABLE", fmt.Sprintf("Core storage.root failed: %v", e))
		}
		return "", err
	}
	return root, nil
}

// sharingSays tells a person about the line, and nothing where none is set up.
func sharingSays(live map[string]jsontext.Value) string {
	var state line.State
	_ = json.Unmarshal(live["sharing"], &state)
	switch state {
	case line.Connected:
		return "Online sharing: this computer is connected\n"
	case line.Trying:
		return "Online sharing: not connected now; Remote tries again\n"
	case line.Refused:
		return "Online sharing: the service does not take this computer; see tmt colab share workspace ls\n"
	}
	return ""
}
