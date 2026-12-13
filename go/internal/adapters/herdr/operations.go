package herdr

import (
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func (d *driver) checkedPane(socket, id string, until time.Time) (*listedPane, *driverprotocol.DriverError) {
	pane, err := d.find(socket, id, until)
	if err != nil {
		return nil, err.protocol()
	}
	if pane == nil {
		return nil, paneGone()
	}
	return pane, nil
}

func (d *driver) Publish(request driverprotocol.Request[driverprotocol.PublishRequest]) *driverprotocol.DriverError {
	until := deadline(request.DeadlineMs)
	body := request.Body
	if err := d.validatePane(body.Socket, body.PaneID); err != nil {
		return err
	}
	if !validPID(body.PanePID) {
		return badRequest("the pane pid is invalid")
	}
	tokens := encodeMarker(body.Marker)
	if tokens == nil {
		return badRequest("the name is too long to mark a Herdr pane")
	}
	gone := func() *driverprotocol.DriverError {
		return driverprotocol.NewDriverError(driverprotocol.ErrorNotFound, "the pane no longer runs that shell")
	}
	pane, err := d.find(body.Socket, body.PaneID, until)
	if err != nil {
		return err.protocol()
	}
	if pane == nil {
		return gone()
	}
	proc, err := d.processInfo(body.Socket, pane.target, until)
	if err != nil {
		return err.protocol()
	}
	if proc == nil || proc.shellPID != body.PanePID {
		return gone()
	}
	args := []string{"pane", "report-metadata", pane.target, "--source", markerSource}
	writtenKeys := make(map[string]bool, len(tokens))
	for _, token := range tokens {
		args = append(args, "--token", token)
		key, _, _ := strings.Cut(token, "=")
		writtenKeys[key] = true
	}
	for _, key := range markerKeys() {
		if !writtenKeys[key] {
			args = append(args, "--clear-token", key)
		}
	}
	if _, err := d.execute(body.Socket, until, args...); err != nil {
		return err.protocol()
	}
	// Herdr can acknowledge a stale report without keeping it.
	observed, err := d.find(body.Socket, body.PaneID, until)
	if err != nil {
		return err.protocol()
	}
	if observed != nil {
		if marker := decodeMarker(observed.tokens); marker != nil && *marker == body.Marker {
			return nil
		}
	}
	return driverprotocol.NewDriverError(driverprotocol.ErrorFailed, "Herdr did not keep the TMT marker")
}

func (d *driver) Clear(request driverprotocol.Request[driverprotocol.ClearRequest]) (driverprotocol.ClearResponse, *driverprotocol.DriverError) {
	until := deadline(request.DeadlineMs)
	body := request.Body
	if err := d.validatePane(body.Socket, body.PaneID); err != nil {
		return driverprotocol.ClearResponse{}, err
	}
	pane, err := d.find(body.Socket, body.PaneID, until)
	if err != nil || pane == nil || !bindingMatches(pane.tokens, body.BindingID) {
		return driverprotocol.ClearResponse{}, err.protocol()
	}
	args := []string{"pane", "report-metadata", pane.target, "--source", markerSource}
	for _, key := range markerKeys() {
		if _, present := pane.tokens[key]; present {
			args = append(args, "--clear-token", key)
		}
	}
	_, err = d.execute(body.Socket, until, args...)
	return driverprotocol.ClearResponse{Cleared: err == nil}, err.protocol()
}

func (d *driver) Capture(request driverprotocol.Request[driverprotocol.CaptureRequest]) (driverprotocol.CaptureResponse, *driverprotocol.DriverError) {
	until := deadline(request.DeadlineMs)
	body := request.Body
	if err := d.validatePane(body.Socket, body.PaneID); err != nil {
		return driverprotocol.CaptureResponse{}, err
	}
	pane, err := d.checkedPane(body.Socket, body.PaneID, until)
	if err != nil {
		return driverprotocol.CaptureResponse{}, err
	}
	args := []string{"pane", "read", pane.target, "--source"}
	if body.Lines == 0 {
		args = append(args, "visible")
	} else {
		args = append(args, "recent", "--lines", strconv.FormatUint(uint64(body.Lines), 10))
	}
	args = append(args, "--format", "text")
	text, herdrErr := d.execute(body.Socket, until, args...)
	return driverprotocol.CaptureResponse{Text: invoke.LossyUTF8(string(text))}, herdrErr.protocol()
}

func (d *driver) Input(request driverprotocol.Request[driverprotocol.InputRequest]) *driverprotocol.DriverError {
	until := deadline(request.DeadlineMs)
	body := request.Body
	if err := d.validatePane(body.Socket, body.PaneID); err != nil {
		return err
	}
	if strings.ContainsAny(body.Text, "\r\n") {
		return badRequest("Herdr input takes one line of text")
	}
	pane, err := d.checkedPane(body.Socket, body.PaneID, until)
	if err != nil {
		return err
	}
	// Herdr's text argument is literal and last, even when it starts with '-'.
	if body.Text != "" {
		if _, err := d.execute(body.Socket, until, "pane", "send-text", pane.target, body.Text); err != nil {
			return err.protocol()
		}
	}
	if body.Enter {
		_, err := d.execute(body.Socket, until, "pane", "send-keys", pane.target, "Enter")
		if err != nil {
			failure := err.protocol()
			if body.Text != "" && failure.Code == driverprotocol.ErrorNotFound {
				failure.Code = driverprotocol.ErrorFailed
			}
			return failure
		}
	}
	return nil
}

func (d *driver) Prompt(request driverprotocol.Request[driverprotocol.PromptRequest]) *driverprotocol.DriverError {
	until := deadline(request.DeadlineMs)
	body := request.Body
	if err := d.validatePane(body.Socket, body.PaneID); err != nil {
		return err
	}
	pane, err := d.checkedPane(body.Socket, body.PaneID, until)
	if err != nil {
		return err
	}
	_, herdrErr := d.execute(body.Socket, until, "agent", "prompt", pane.target, body.Text)
	if herdrErr == nil {
		return nil
	}
	failure := herdrErr.protocol()
	switch herdrErr.apiCode {
	case "agent_not_found":
		failure.Code = driverprotocol.ErrorNoAgent
	case "agent_blocked":
		failure.Code = driverprotocol.ErrorBlocked
	case "agent_not_ready":
		failure.Code = driverprotocol.ErrorNotReady
	}
	return failure
}
