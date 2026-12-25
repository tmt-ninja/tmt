package remotecmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// accessState is "on", why no door may serve ("off" or "damaged"), or
// "unavailable" while the settings cannot be read.
func accessState(root string) string {
	var refusal *remoteprotocol.Error
	err := remotestore.CheckAccess(root)
	switch {
	case err == nil:
		return "on"
	case !errors.As(err, &refusal):
		return "unavailable"
	case refusal.Code == remotestore.AccessOff:
		return "off"
	case refusal.Code == remotestore.AccessDamaged:
		return "damaged"
	}
	return "unavailable"
}

func (c command) turnOn() error {
	if accessState(c.root) == "on" {
		return clistyle.WriteSuccess(c.out, c.terminal(), "Remote is already on")
	}
	if err := process.WriteQuestion(os.Stdin, c.stderr, "This lets the TMT GUI and devices you paired connect to this machine again. Turn Remote on? [y/N] "); err != nil {
		return err
	}
	line, err := bufio.NewReader(io.LimitReader(os.Stdin, 64)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if !yes(line) {
		return clistyle.WriteWarning(c.out, c.terminal(), "Remote stays off", "")
	}
	if err := remotestore.SetAccess(c.root, true); err != nil {
		return err
	}
	return clistyle.WriteSuccess(c.out, c.terminal(), "Remote is on; nothing was started. Start it with tmt remote serve --background")
}

// turnOff records the choice first, so a door that does not answer the stop
// request still ends by itself. A choice that was not recorded is an error,
// unless the file already keeps every door closed.
func (c command) turnOff(ctx context.Context) error {
	if err := remotestore.SetAccess(c.root, false); err != nil {
		if state := accessState(c.root); state != "off" && state != "damaged" {
			return err
		}
	}
	stopped, err := c.client.Stop(ctx)
	if err == nil && stopped {
		deadline, cancel := context.WithTimeout(ctx, control.StopWait)
		defer cancel()
		err = remotestore.ConfirmStop(deadline, c.root)
	}
	if err != nil {
		return remoteprotocol.NewError("REMOTE_STOP_UNCONFIRMED", "Remote is off, but the running Remote did not confirm that it ended. It ends by itself within a few seconds; check with tmt remote status.")
	}
	if c.json {
		return writeJSON(c.out, map[string]any{"access": "off", "stopped": stopped})
	}
	message := "Remote is off. The TMT GUI in the browser and paired devices cannot connect; pairings are kept"
	if stopped {
		message = "Remote is off. The TMT GUI in the browser and the connections of paired devices ended; pairings are kept"
	}
	if err := clistyle.WriteSuccess(c.out, c.terminal(), message); err != nil {
		return err
	}
	if _, err = fmt.Fprintln(c.out, "Turn it on again in a terminal: tmt remote on"); err != nil {
		return err
	}
	// A person who turned Remote off is told once, not at every later start.
	raw, err := remotestore.TakeEntry(ctx, c.root)
	if err != nil {
		return nil // the record serves this message only
	}
	return reopenStep(c.out, rememberedEntry(raw))
}
