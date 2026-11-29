package cli

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type clockReport struct {
	value  any
	fields []clistyle.DetailField
}

func (r clockReport) JSON() any                  { return r.value }
func (r clockReport) HumanStream() output.Stream { return output.Stdout }
func (r clockReport) ExitStatus() int            { return 0 }
func (r clockReport) Human(w io.Writer) error {
	return clistyle.WriteDetail(w, outputTerminal(w), "Clock", r.fields)
}

func runTickStatus(root home.Root, inv invocation, stdout, stderr io.Writer) int {
	status, err := tick.Status(root, uint64(wallClock{}.NowMs()))
	if err != nil {
		if errors.Is(err, tick.ErrInvalid) {
			return publish(stdout, stderr, bindingFailure("TICK_INPUT_INVALID", tick.ErrInvalid.Error(), 1), inv.json)
		}
		return publish(stdout, stderr, bindingFailure("TICK_IO", "Tick I/O failed: "+err.Error(), 1), inv.json)
	}
	holder := "null"
	if !inv.json && status.Holder != nil {
		data, err := json.Marshal(status.Holder)
		if err != nil {
			return publish(stdout, stderr, bindingFailure("OUTPUT_ERROR", "Could not encode clock status.", 1), false)
		}
		// Native's compact holder representation sorts object keys.
		canonical := jsontext.Value(data)
		if err := canonical.Canonicalize(); err != nil {
			return publish(stdout, stderr, bindingFailure("OUTPUT_ERROR", "Could not encode clock status.", 1), false)
		}
		holder = string(canonical)
	}
	return publish(stdout, stderr, clockReport{value: status, fields: []clistyle.DetailField{
		{Label: "state", Value: status.State}, {Label: "holder", Value: holder},
	}}, inv.json)
}
