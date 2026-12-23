package colabcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

var handshake = extserve.Handshake{
	Unconfirmed: extserve.StartupError{Code: "COLAB_STARTUP_UNCONFIRMED", Message: "Colab startup could not be confirmed."},
	Cancelled:   extserve.StartupError{Code: "COLAB_STARTUP_CANCELLED", Message: "Colab startup was cancelled."},
	Timing:      extserve.Timing{Startup: 30 * time.Second, CleanupWait: 10 * time.Second, RecordBytes: 16384},
}

type serveOptions struct {
	launch, worker, upgrade, inherit, hub bool
	dir                                   string
}

func parseServe(args []string) (serveOptions, error) {
	var o serveOptions
	seen := map[string]bool{}
	bad := errUsage
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		if seen[a] {
			return o, bad
		}
		seen[a] = true
		switch a {
		case "--foreground", "--background", "--json", "--no-open":
		case "--inherit-serve-lock":
			o.inherit = true
		case "--worker":
			o.worker = true
		case "--hub":
			o.hub = true
		case "--upgrade-check":
			o.upgrade = true
		case "--app-dir":
			if len(args) == 0 || args[0] == "" {
				return o, bad
			}
			var err error
			o.dir, err = filepath.Abs(args[0])
			if err != nil {
				return o, err
			}
			args = args[1:]
		default:
			return o, bad
		}
	}
	switch v, _ := invoke.LookupEnv("TMT_COLAB_HUB"); v {
	case "":
	case "1":
		o.hub = true
	default:
		return o, errors.New("TMT_COLAB_HUB must be 1 or empty")
	}
	fg, bg := seen["--foreground"], seen["--background"]
	if o.inherit && (!o.upgrade && !fg || o.worker) || fg && bg || o.worker && !fg || o.upgrade && (fg || bg || !seen["--json"]) {
		return o, bad
	}
	o.launch = !o.upgrade && !fg && (!seen["--json"] || bg)
	return o, nil
}

// startServe starts a serve in the background and returns its status.
func (c *command) startServe(o serveOptions) (object, error) {
	args := []string{"serve", "--foreground", "--worker"}
	if o.dir != "" {
		args = append(args, "--app-dir", o.dir)
	}
	if o.hub {
		args = append(args, "--hub")
	}
	var value object
	_, failure := extserve.Start(extserve.Launch{Program: c.exe, Args: args, Handshake: &handshake}, &c.stop, func(raw json.RawMessage) (json.RawMessage, *extserve.StartupError) {
		if json.Unmarshal(raw, &value) != nil || value["state"] != "mounted" || value["socket"] != filepath.Join(c.root, "colab", "door.sock") || value["profile"] != "colab-sync-v2" {
			return nil, &handshake.Unconfirmed
		}
		return raw, nil
	})
	if failure != nil {
		return nil, failure
	}
	value["background"] = true
	return value, nil
}

// withServe runs do, and starts a serve and runs do once more when none was
// running. serve.ErrNotServing means that no request was sent, so nothing
// happens twice.
func (c *command) withServe(do func() error) error {
	err := do()
	if !errors.Is(err, serve.ErrNotServing) || c.stop.Load() {
		return err
	}
	start := c.start
	if start == nil {
		start = c.startServe
	}
	_, failure := start(serveOptions{})
	var refused *extserve.StartupError
	if errors.As(failure, &refused) && refused.Code == "COLAB_ALREADY_SERVING" {
		// It runs, or another command started it meanwhile.
		return do()
	}
	if failure != nil {
		return failure
	}
	if !c.json {
		fmt.Fprintln(c.stderr, "Colab was not running, so it was started.")
	}
	return do()
}

func (c *command) serve(ctx context.Context, o serveOptions, h *extserve.Handoff) error {
	if o.launch {
		value, err := c.startServe(o)
		if err != nil {
			return err
		}
		return c.present(value)
	}
	var server *serve.Server
	fail := func(err error, confirmed bool) error {
		failure := extserve.NewStartupError("COLAB_START_FAILED", err.Error())
		if errors.Is(err, colabstore.ErrAlreadyServing) {
			failure.Code = "COLAB_ALREADY_SERVING"
		}
		if c.stop.Load() {
			failure = &handshake.Cancelled
		}
		if server != nil && server.Discard() != nil {
			confirmed = false
		}
		if h != nil {
			h.Fail(failure, confirmed)
		}
		if !confirmed {
			return &handshake.Unconfirmed
		}
		return failure
	}
	app, err := serve.SelectApp(o.dir, c.app)
	if err != nil {
		return fail(err, true)
	}
	if o.upgrade {
		if app == nil {
			return errors.New("the installed release has no usable browser app")
		}
		key, err := colabstore.ReadKeyring(c.root)
		if err != nil {
			return err
		}
		defer key.Close()
		store, err := colabstore.Read(ctx, c.root)
		if err != nil {
			return err
		}
		if err = store.Close(); err != nil {
			return err
		}
		return c.print(object{"state": "prepared", "version": Version, "spaceId": key.SpaceID(), "schema": colabstore.SchemaVersion})
	}
	// The command link follows the next install. This serve keeps running its own
	// release, also for the decoder, when that one cannot take over.
	if c.exe, err = filepath.EvalSymlinks(c.exe); err != nil {
		return fail(err, true)
	}
	if o.hub && !networkColab {
		// Before the space is marked as a hub's: an earlier version cannot read it then.
		return fail(errors.New("this version of tmt cannot serve a hub yet; start without --hub"), true)
	}
	if o.hub {
		if err = serve.PrepareHub(ctx, c.root, c.exe, c.core, o.inherit); err != nil {
			return fail(err, true)
		}
	}
	server, err = serve.BindWithLock(ctx, c.root, c.exe, app, o.inherit)
	if err != nil {
		return fail(err, true)
	}
	if o.hub {
		if err = server.StartHub(ctx); err != nil {
			return fail(err, true)
		}
	}
	server.TrackRelease(c.exe, Version, c.json || o.worker, c.stderr)
	door, err := server.Connect(c.core, c.stop.Load)
	if err != nil {
		return fail(err, false)
	}
	if ctx.Err() != nil {
		return fail(ctx.Err(), true)
	}
	value := status(ctx, server, door)
	if h != nil {
		if failure := h.Ready(value); failure != nil {
			return fail(failure, true)
		}
	} else if err = c.present(value); err != nil {
		return fail(err, true)
	}
	return server.Run(ctx, door.State)
}
func status(ctx context.Context, s *serve.Server, d serve.Door) object {
	value := object{"state": "mounted", "profile": "colab-sync-v2", "socket": s.Path, "spaceId": s.Space(), "door": d.State, "origin": nil, "url": nil, "paired": nil, "devices": d.Devices, "pages": nil, "page": nil, "shortLink": nil, "opened": false, "warning": nil, "memoryLimit": colabdecoder.MemoryLimit()}
	next := []string{}
	if d.Origin != "" {
		value["origin"] = d.Origin
		value["url"] = d.Origin + "/colab/"
		if d.Devices != nil {
			value["paired"] = *d.Devices > 0
		}
		if d.Devices == nil || *d.Devices == 0 {
			next = append(next, "tmt remote pair")
		}
	} else {
		value["warning"] = "Browser access unavailable."
	}
	if catalog, err := s.Catalog(ctx); err == nil {
		pages := catalog.IDs
		value["pages"] = len(pages)
		if len(pages) == 0 {
			next = append(next, "tmt colab page create --title <title>")
		} else {
			id := catalog.ShortID(pages[0])
			value["page"] = d.Origin + "/colab/p/" + id
			if d.Origin != "" {
				value["shortLink"] = value["page"]
			}
		}
	}
	value["next"] = next
	return value
}
func (c *command) present(value object) error {
	if c.json {
		return c.print(value)
	}
	_, err := fmt.Fprintln(c.out, "Colab is running", value["spaceId"], value["socket"], value["door"])
	if err == nil && value["url"] != nil {
		_, err = fmt.Fprintln(c.out, value["url"])
	}
	return err
}

// An empty door with no error means no request was sent. A lost or invalid
// reply cannot be retried, even if the listener subsequently disappears.
func requestStop(ctx context.Context, root string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	code, raw, err := serve.Post(ctx, root, serve.StopPath, nil)
	if errors.Is(err, serve.ErrNotServing) {
		return "", nil
	}
	var reply struct {
		Stopping bool
		Door     string
	}
	if err == nil && code == 200 && json.Unmarshal(raw, &reply) == nil && reply.Stopping {
		switch reply.Door {
		case "attached", "started", "unavailable":
			return reply.Door, nil
		}
	}
	return "", errors.New("COLAB_UNAVAILABLE")
}

func (c *command) stopServe(ctx context.Context) error {
	state := "not-running"
	var door *string
	deadline := time.Now().Add(5 * time.Second)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// During exec the replacement inherits the lock before it can listen.
		// After an acknowledgement only wait for cleanup, never post again.
		if door == nil && time.Now().Before(deadline) {
			value, err := requestStop(ctx, c.root)
			if err != nil {
				return err
			}
			if value != "" {
				state, door = "stopped", &value
				deadline = time.Now().Add(10 * time.Second)
			}
		}
		if state == "not-running" {
			// AcquireServeLock would create state on an empty installation.
			if _, err := os.Lstat(filepath.Join(c.root, "colab", "serve.lock")); errors.Is(err, os.ErrNotExist) {
				break
			} else if err != nil {
				return err
			}
		}
		lock, err := colabstore.AcquireServeLock(c.root)
		if err == nil {
			confirmed := state == "not-running" || serve.CleanupConfirmed(c.root)
			if err := lock.Close(); err != nil {
				return err
			}
			if !confirmed {
				return extserve.NewStartupError("COLAB_OUTCOME_UNKNOWN", "Colab cleanup could not be confirmed. Check tmt remote status --json.")
			}
			break
		}
		if !errors.Is(err, colabstore.ErrAlreadyServing) {
			return err
		}
		state = "stopped"
		if !time.Now().Before(deadline) {
			if door == nil {
				return fmt.Errorf("%w: Colab serve replacement is still in progress", serve.ErrNotServing)
			}
			return errors.New("COLAB_OUTCOME_UNKNOWN")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	if c.json {
		return c.print(object{"state": state, "door": door})
	}
	_, err := fmt.Fprintln(c.out, "Colab", state)
	return err
}
