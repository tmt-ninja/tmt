package remotecmd

import (
	"context"
	legacy "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

type serveOptions struct {
	foreground, background, worker, json bool
	port                                 *uint16
	network                              door.NetworkBinding
}

func parseServe(args []string) (serveOptions, error) {
	var o serveOptions
	seen := map[string]bool{}
	b := &o.network
	values := bindingFlags(b)
	for flag, p := range values {
		// A worker gets the whole binding from its launcher. Its environment is that
		// of any command that starts Remote, and only serve may open the network entry;
		// a restart passes on the one that is open.
		if slices.Contains(args, "--worker") {
			break
		}
		*p, _ = invoke.LookupEnv("TMT_REMOTE_" + strings.ToUpper(strings.ReplaceAll(flag[2:], "-", "_")))
	}
	for i := 0; i < len(args); i++ {
		k, v, has := strings.Cut(args[i], "=")
		if p := values[k]; p != nil && !seen[k] {
			seen[k] = true
			if !has {
				i++
				if i >= len(args) {
					return o, missingOptionValue(k)
				}
				v = args[i]
			}
			if v == "" || strings.HasPrefix(v, "--") {
				return o, missingOptionValue(k)
			}
			*p = v
			continue
		}
		if seen[k] || has && k != "--port" {
			return o, unexpectedOption("serve", k)
		}
		seen[k] = true
		switch k {
		case "--change-origin":
			b.ChangeOrigin = true
		case "--foreground":
			if o.background {
				return o, conflictingOptions("serve", "--background", k)
			}
			o.foreground = true
		case "--background":
			if o.foreground {
				return o, conflictingOptions("serve", "--foreground", k)
			}
			o.background = true
		case "--worker":
			o.worker = true
		case "--json":
			o.json = true
		case "--port":
			if !has {
				i++
				if i >= len(args) {
					return o, missingOptionValue(k)
				}
				v = args[i]
				if strings.HasPrefix(v, "-") {
					return o, unexpectedOption("serve", v)
				}
			}
			n, err := strconv.ParseUint(v, 10, 16)
			if err != nil {
				reason := "invalid digit found in string"
				if errors.Is(err, strconv.ErrRange) {
					reason = clistyle.Escape(v) + " is not in 0..=65535"
				}
				return o, fmt.Errorf("invalid value '%s' for '--port <port>': %s", clistyle.Escape(v), reason)
			}
			port := uint16(n)
			o.port = &port
		default:
			return o, unexpectedOption("serve", k)
		}
	}
	if *b != (door.NetworkBinding{}) && b.Listen == "" {
		return o, inputError("Network options require --listen.")
	}
	if o.worker && !o.foreground {
		return o, requiredOption("serve", "--foreground", "--foreground")
	}
	return o, nil
}

const startupHint = "inspect tmt remote status; use tmt remote stop before starting again"

var handshake = extserve.Handshake{
	Unconfirmed: *extserve.NewStartupError("REMOTE_STARTUP_UNCONFIRMED", "Remote startup could not be confirmed.").WithHint(startupHint),
	Cancelled:   *extserve.NewStartupError("REMOTE_STARTUP_CANCELLED", "Remote startup was cancelled before handoff."),
	Timing:      extserve.Timing{Startup: control.ServeStartup, CleanupWait: control.StopWait, RecordBytes: 4096},
}

type descriptor struct {
	Address string `json:"address"`
	Binding string `json:"binding"`
	Machine string `json:"machineId"`
	Profile string `json:"profile"`
	Calls   int    `json:"startupCoreCalls"`
	State   string `json:"state"`
	Window  string `json:"windowId"`
	// NetworkAddress is the second entry's address, when one is open.
	NetworkAddress string `json:"networkAddress,omitzero"`
	// LastEntry is the network entry of an earlier run that this one did not
	// open. Only a worker tells it, and only to its launcher.
	LastEntry *door.NetworkBinding `json:"lastEntry,omitzero"`
}

// withLastEntry adds the last entry if the whole record still fits. It is a
// reminder for a person, and no start fails because of it.
func (d descriptor) withLastEntry(b *door.NetworkBinding) descriptor {
	with := d
	if with.LastEntry = b; handshake.ReadyFits(with) {
		return with
	}
	return d
}

func validateReady(raw legacy.RawMessage) (legacy.RawMessage, *extserve.StartupError) {
	var d descriptor
	if json.Unmarshal(raw, &d, json.RejectUnknownMembers(true)) != nil || d.Profile != "local-v1" || d.State != "ready" || d.Binding != "loopback-http" || d.Calls != 2 || !remoteprotocol.CoreID(d.Machine) || !remoteprotocol.CoreID(d.Window) {
		return nil, &handshake.Unconfirmed
	}
	origin, path, ok := strings.Cut(d.Address, "/r/")
	if !ok || remoteprotocol.NetworkOrigin(origin) || !remoteprotocol.ValidDoorOrigin(origin) || !remotestore.ValidRoutePrefix("/r/"+path) ||
		d.NetworkAddress != "" && !validNetworkAddress(d.NetworkAddress) {
		return nil, &handshake.Unconfirmed
	}
	return raw, nil
}

func failure(err error) *extserve.StartupError {
	var startup *extserve.StartupError
	var refusal *remoteprotocol.Error
	switch {
	case errors.As(err, &startup):
		return startup
	case errors.As(err, &refusal):
		return extserve.NewStartupError(refusal.Code, refusal.Message)
	case errors.Is(err, context.Canceled):
		return &handshake.Cancelled
	default:
		return extserve.NewStartupError("REMOTE_IO", "Remote serving failed; inspect status or use foreground mode.")
	}
}

func diagnostic(file *os.File) (func(error), error) {
	r, err := extserve.ClearErrorRecord(file, handshake.Timing.RecordBytes)
	if err != nil {
		return nil, err
	}
	return func(err error) {
		code := failure(err).Code
		switch code {
		case "REMOTE_PORT_BUSY":
			r.Failure("bind", code, "The requested port is busy.")
		case "REMOTE_STATE_UNSAFE":
			r.Failure("state", code, "Remote state was refused as unsafe.")
		case "REMOTE_CORE_UNCERTAIN":
			r.Failure("core", code, "Core invocation cleanup is unconfirmed.")
		case "REMOTE_STARTUP_CANCELLED":
			r.Failure("handoff", code, "Startup ended before handoff.")
		default:
			r.Failure("serve", "REMOTE_SERVE_FAILED", "Remote serving failed; inspect status or use foreground mode.")
		}
	}, nil
}
func serve(opts serveOptions, out, stderr *os.File) error {
	var stop atomic.Bool
	launcher := !opts.foreground && (!opts.json || opts.background)
	signals := extserve.RegisterSignals(&stop, launcher)
	defer signals.Close()
	if opts.worker {
		h, startErr := extserve.Adopt(&handshake, &stop)
		if startErr != nil {
			return startErr
		}
		defer h.Close()
		err := foreground(opts, out, stderr, &stop, h)
		if err != nil {
			e := failure(err)
			if len(e.Message) > 1024 || strings.ContainsAny(e.Message, "\r\n\x00") {
				e = extserve.NewStartupError(e.Code, "Remote startup failed.")
			}
			h.Fail(e, e.Code != "REMOTE_CORE_UNCERTAIN")
		}
		return err
	}
	if !launcher {
		return foreground(opts, out, stderr, &stop, nil)
	}
	d, err := launchBinding(opts.port, &stop, opts.network)
	if err != nil {
		return err
	}
	if err := publish(out, d, opts, true); err != nil {
		return extserve.NewStartupError("REMOTE_READY_OUTPUT", "Remote readiness output was not completed; startup may have succeeded.").WithHint(startupHint)
	}
	return nil
}

func publish(out *os.File, d descriptor, opts serveOptions, detached bool) error {
	if opts.json {
		d.LastEntry = nil
		return writeJSON(out, d)
	}
	if err := clistyle.WriteWarning(out, clistyle.OutputTerminal(out, false, nil), "Door ready; pair a device with tmt remote pair", ""); err != nil {
		return err
	}
	origin, _, _ := strings.Cut(d.Address, "/r/")
	if _, err := fmt.Fprintln(out, origin+"/"); err != nil {
		return err
	}
	if d.NetworkAddress != "" {
		if _, err := fmt.Fprintln(out, "Network entry ready at", d.NetworkAddress); err != nil {
			return err
		}
		if err := tailscaleSteps(out, opts.network); err != nil {
			return err
		}
	}
	if err := reopenStep(out, d.LastEntry); err != nil {
		return err
	}
	if detached {
		_, err := fmt.Fprintln(out, "Manage this door: tmt remote status; tmt remote stop")
		return err
	}
	return nil
}
func writeJSON(out *os.File, v any) error {
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return err
	}
	_, err = out.Write(append(b, '\n'))
	return err
}
func result(err error, asJSON bool, out, stderr *os.File) int {
	if err == nil {
		return 0
	}
	e := failure(err)
	hint := ""
	if e.Hint != nil {
		hint = *e.Hint
	}
	if asJSON && e.Code != "REMOTE_READY_OUTPUT" {
		message := e.Message
		if hint != "" {
			message += ": " + hint
		}
		_ = writeJSON(out, map[string]any{"error": map[string]string{"code": e.Code, "message": message}})
	} else {
		_ = clistyle.WriteError(stderr, clistyle.OutputTerminal(stderr, false, nil), e.Message, hint)
	}
	return 1
}

// ensureServing starts Remote in the background for a command that needs it.
// Remote that is turned off never gets here, and only the loopback entry opens.
func (c command) ensureServing(ctx context.Context) error {
	conn, err := c.client.Connect(ctx)
	if err == nil {
		return conn.Close()
	}
	if code := refusalCode(err); code != "REMOTE_NOT_RUNNING" {
		return err
	}
	var stop atomic.Bool
	signals := extserve.RegisterSignals(&stop, true)
	defer signals.Close()
	d, err := launchBinding(nil, &stop, door.NetworkBinding{})
	if err != nil {
		// Another command may have started it meanwhile.
		if conn, again := c.client.Connect(ctx); again == nil {
			return conn.Close()
		}
		return err
	}
	if c.json {
		return nil
	}
	if _, err = fmt.Fprintln(c.stderr, "Started Remote in the background. To stop it, run tmt remote stop."); err != nil {
		return err
	}
	return reopenStep(c.stderr, d.LastEntry)
}

func refusalCode(err error) string {
	var refusal *remoteprotocol.Error
	if errors.As(err, &refusal) {
		return refusal.Code
	}
	return ""
}

func bindingFlags(b *door.NetworkBinding) map[string]*string {
	return map[string]*string{"--listen": &b.Listen, "--public-origin": &b.PublicOrigin, "--tls": &b.TLS, "--tls-cert": &b.Cert, "--tls-key": &b.Key, "--proxy-peers": &b.ProxyPeers}
}
func launchBinding(port *uint16, stop *atomic.Bool, b door.NetworkBinding) (descriptor, error) {
	program, err := os.Executable()
	if err != nil {
		return descriptor{}, &handshake.Unconfirmed
	}
	args := []string{"serve", "--foreground", "--worker"}
	if port != nil {
		args = append(args, "--port", strconv.Itoa(int(*port)))
	}
	for flag, v := range bindingFlags(&b) {
		if *v != "" {
			args = append(args, flag, *v)
		}
	}
	if b.ChangeOrigin {
		args = append(args, "--change-origin")
	}
	raw, startErr := extserve.Start(extserve.Launch{Program: program, Args: args, Handshake: &handshake}, stop, validateReady)
	if startErr != nil {
		return descriptor{}, startErr
	}
	var d descriptor
	if json.Unmarshal(raw, &d) != nil {
		return descriptor{}, &handshake.Unconfirmed
	}
	return d, nil
}
