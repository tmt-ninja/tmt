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
)

var handshake = extserve.Handshake{
	Unconfirmed: extserve.StartupError{Code: "COLAB_STARTUP_UNCONFIRMED", Message: "Colab startup could not be confirmed."},
	Cancelled:   extserve.StartupError{Code: "COLAB_STARTUP_CANCELLED", Message: "Colab startup was cancelled."},
	Timing:      extserve.Timing{Startup: 30 * time.Second, CleanupWait: 10 * time.Second, RecordBytes: 16384},
}

type serveOptions struct {
	launch, worker, upgrade, inherit bool
	dir                              string
}

func parseServe(args []string) (serveOptions, error) {
	var o serveOptions
	seen := map[string]bool{}
	bad := errors.New("invalid Colab serve options")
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
	fg, bg := seen["--foreground"], seen["--background"]
	if o.inherit && (!o.upgrade && !fg || o.worker) || fg && bg || o.worker && !fg || o.upgrade && (fg || bg || !seen["--json"]) {
		return o, bad
	}
	o.launch = !o.upgrade && !fg && (!seen["--json"] || bg)
	return o, nil
}
func (c *command) serve(ctx context.Context, o serveOptions, h *extserve.Handoff) error {
	if o.launch {
		args := []string{"serve", "--foreground", "--worker"}
		if o.dir != "" {
			args = append(args, "--app-dir", o.dir)
		}
		var value object
		_, failure := extserve.Start(extserve.Launch{Program: c.exe, Args: args, Handshake: &handshake}, &c.stop, func(raw json.RawMessage) (json.RawMessage, *extserve.StartupError) {
			if json.Unmarshal(raw, &value) != nil || value["state"] != "mounted" || value["socket"] != filepath.Join(c.root, "colab", "door.sock") || value["profile"] != "colab-sync-v2" {
				return nil, &handshake.Unconfirmed
			}
			return raw, nil
		})
		if failure != nil {
			return failure
		}
		value["background"] = true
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
	var app *serve.App
	var err error
	if o.dir != "" {
		app, err = serve.LoadApp(o.dir)
	} else if c.app != nil {
		app, err = serve.ReadApp(c.app)
	}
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
	server, err = serve.BindWithLock(ctx, c.root, c.exe, app, o.inherit)
	if err != nil {
		return fail(err, true)
	}
	server.TrackRelease(c.exe, Version, c.json || o.worker)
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

func (c *command) stopServe(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	code, raw, err := serve.Post(ctx, c.root, serve.StopPath, nil)
	var result struct {
		Stopping bool
		Door     string
	}
	state := "not-running"
	var door any
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		if code != 200 || json.Unmarshal(raw, &result) != nil || !result.Stopping {
			return errors.New("Colab stop was not acknowledged")
		}
		state, door = "stopped", result.Door
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			lock, e := colabstore.AcquireServeLock(c.root)
			if e == nil {
				if err = lock.Close(); err != nil {
					return err
				}
				break
			}
			if !errors.Is(e, colabstore.ErrAlreadyServing) {
				return e
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
		}
	}
	if c.json {
		return c.print(object{"state": state, "door": door})
	}
	_, err = fmt.Fprintln(c.out, "Colab", state)
	return err
}
