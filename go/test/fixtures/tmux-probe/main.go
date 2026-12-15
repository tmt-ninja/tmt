// Development-only entry point for the real Go tmux adapter in Docker E2E.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const usage = "Usage: tmux-probe [--json] caller | snapshot [pane-id ...] | server | probe <socket> <pid> [pane-id ...] | probe-server <socket> <pid> | target <target> | set-marker <pane> <name> <canonical-name> <identity-id> <binding-id> <server-id> <pane-pid> | clear-marker <pane> <binding-id> | send <socket> <pane> <message> | capture <socket> <pane> <lines>"

type object = map[string]any

type probeError struct {
	code    string
	message string
}

func (e *probeError) Error() string { return e.message }

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	var document object
	var err error
	var runner *observedRunner
	label := os.Getenv("TMT_E2E_SOCKET")
	root := os.Getenv("TMUX_TMPDIR")
	switch {
	case label == "":
		err = &probeError{"ENVIRONMENT_ERROR", "TMT_E2E_SOCKET must be set for the isolated probe."}
	case filepath.Base(label) != label:
		err = errors.New("invalid private tmux fixture label")
	default:
		socket := filepath.Join(root, "tmux-"+strconv.Itoa(os.Getuid()), label)
		err = verifySocket(socket, root)
		if err == nil {
			var binary string
			binary, err = exec.LookPath("tmux")
			if err == nil {
				runner = &observedRunner{socket: socket, root: root, tmuxPath: binary}
				if len(args) > 0 && args[0] == "--json" {
					args = args[1:]
				}
				for _, arg := range args {
					if !utf8.ValidString(arg) {
						err = &probeError{"USAGE_ERROR", "Arguments must be valid UTF-8."}
						break
					}
				}
				if err == nil {
					runner.diagnostic = len(args) > 0 && args[0] == "caller"
					document, err = dispatch(context.Background(), tmux.Client{Process: runner, Path: binary}, socket, args)
				}
			}
		}
	}
	status := 0
	if err != nil {
		status = 1
		failure := &probeError{"TMUX_ERROR", err.Error()}
		var typed *probeError
		if errors.As(err, &typed) {
			failure = typed
		}
		document = object{"error": object{"code": failure.code, "message": failure.message}}
	}
	document["commandCount"] = 0
	if runner != nil {
		document["commandCount"] = runner.count
		if runner.last != nil && (status != 0 || (args[0] == "caller" && document["pane"] == nil)) {
			document["diagnostic"] = runner.last
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(document); err != nil {
		return 1
	}
	return status
}

func dispatch(ctx context.Context, client tmux.Client, home string, args []string) (object, error) {
	if len(args) == 0 {
		return nil, &probeError{"USAGE_ERROR", usage}
	}
	mode := args[0]
	args = args[1:]
	switch {
	case mode == "caller" && len(args) == 0:
		return caller(ctx, client)
	case mode == "target" && len(args) == 1:
		pane, err := client.ResolvePane(ctx, home, args[0])
		return object{"pane": nilUnlessText(pane.PaneID)}, err
	case mode == "snapshot" || mode == "server" && len(args) == 0:
		return localSnapshot(ctx, client, home, args, mode == "server")
	case (mode == "probe" && len(args) >= 2) || (mode == "probe-server" && len(args) == 2):
		if args[0] == "" {
			return nil, &probeError{"USAGE_ERROR", mode + " requires a nonempty socket."}
		}
		pid, err := parsePID(args[1])
		if err != nil {
			return nil, err
		}
		return probe(ctx, client, args[0], pid, args[2:], mode == "probe-server")
	case mode == "set-marker" && len(args) == 7:
		return setMarker(ctx, client, home, args)
	case mode == "clear-marker" && len(args) == 2:
		return clearMarker(ctx, client, home, args[0], args[1])
	case mode == "capture" && len(args) == 3:
		count, err := strconv.ParseUint(args[2], 10, 64)
		if err != nil {
			return nil, &probeError{"USAGE_ERROR", "Capture lines must be an unsigned integer."}
		}
		if count > math.MaxInt32 {
			return nil, errors.New("capture line count exceeds adapter range")
		}
		screen, err := client.Capture(ctx, ports.PaneRef{Server: args[0], PaneID: args[1]}, ports.CaptureOpts{Lines: int(count)})
		return object{"output": screen.Text}, err
	case mode == "send" && len(args) == 3:
		result, err := client.Deliver(ctx, ports.PaneRef{Server: args[0], PaneID: args[1]}, ports.DeliveryInput{Text: args[2]})
		if err != nil {
			if result == ports.DeliveryUncertain {
				return nil, &probeError{"DELIVERY_UNCERTAIN", "Message delivery is uncertain during " + delivery.FailedStage(err) + "."}
			}
			return nil, &probeError{"DELIVERY_PREPARATION_FAILED", err.Error()}
		}
		return object{"sent": result == ports.DeliveryDelivered}, nil
	default:
		return nil, &probeError{"USAGE_ERROR", usage}
	}
}

func parsePID(text string) (uint64, error) {
	pid, err := strconv.ParseUint(text, 10, 31)
	if err != nil || pid == 0 {
		return 0, &probeError{"USAGE_ERROR", "PID must be a positive safe integer."}
	}
	return pid, nil
}

func caller(ctx context.Context, client tmux.Client) (object, error) {
	var socket string
	var pid uint64
	if claim := os.Getenv("TMUX"); claim != "" {
		fields := strings.Split(claim, ",")
		if len(fields) != 3 || !filepath.IsAbs(fields[0]) {
			return object{"pane": nil}, nil
		}
		parsed, err := parsePID(fields[1])
		if err != nil {
			return object{"pane": nil}, nil
		}
		socket, pid = fields[0], parsed
	}
	pane, err := client.DiscoverCaller(ctx, socket, pid, os.Getenv("TMUX_PANE"), os.Getpid())
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return nil, err
	}
	return object{"pane": nilUnlessText(pane.Pane.PaneID)}, nil
}

func nilUnlessText(text string) any {
	if text == "" {
		return nil
	}
	return text
}

func setMarker(ctx context.Context, client tmux.Client, socket string, args []string) (object, error) {
	pid, err := parsePID(args[6])
	if err != nil {
		return nil, err
	}
	ref := ports.PaneRef{Server: socket, PaneID: args[0]}
	observed, err := client.ProbeBinding(ctx, ref)
	if err != nil {
		return nil, err
	}
	if observed.State != core.EndpointProbeLive || len(observed.Panes) != 1 ||
		observed.Server.ID != args[5] || observed.Panes[0].PID != pid {
		return nil, errors.New("Could not write pane metadata: endpoint did not match.")
	}
	binding := core.Binding{
		ID: core.BindingID(args[4]), IdentityID: core.IdentityID(args[3]), Server: observed.Server,
		PaneID: ref.PaneID, PanePID: pid, PaneIncarnation: observed.Panes[0].Incarnation,
	}
	identity := core.Identity{ID: binding.IdentityID, Name: core.Name(args[1]), CanonicalName: args[2]}
	changed, err := client.PublishBinding(ctx, binding, identity)
	if err != nil {
		return nil, fmt.Errorf("Could not write pane metadata: %w", err)
	}
	return object{"changed": changed}, nil
}

func clearMarker(ctx context.Context, client tmux.Client, socket, paneID, bindingID string) (object, error) {
	observed, err := client.ProbeBinding(ctx, ports.PaneRef{Server: socket, PaneID: paneID})
	if err != nil {
		return nil, fmt.Errorf("Could not read pane metadata: %w", err)
	}
	if len(observed.Panes) != 1 || observed.Panes[0].Marker == nil ||
		string(observed.Panes[0].Marker.BindingID) != bindingID {
		return object{"changed": false}, nil
	}
	pane := observed.Panes[0]
	marker := pane.Marker
	binding := core.Binding{ID: marker.BindingID, IdentityID: marker.IdentityID, Server: observed.Server,
		PaneID: paneID, PanePID: pane.PID, PaneIncarnation: pane.Incarnation}
	identity := core.Identity{ID: marker.IdentityID, Name: marker.Name, CanonicalName: marker.CanonicalName}
	changed, err := client.ClearBinding(ctx, binding, identity)
	return object{"changed": changed}, err
}
