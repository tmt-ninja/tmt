package cli

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type clockReport struct {
	value  any
	fields []clistyle.DetailField
}

// write matches tick_command.rs::publish: finish rendering and flush before
// returning control to the clock, preserving the original output error.
func (r clockReport) write(w io.Writer, asJSON bool) error {
	var err error
	if asJSON {
		encoder := json.NewEncoder(w)
		encoder.SetEscapeHTML(false)
		err = encoder.Encode(r.value)
	} else {
		err = clistyle.WriteDetail(w, outputTerminal(w), "Clock", r.fields)
	}
	if err == nil {
		if buffered, ok := w.(interface{ Flush() error }); ok {
			err = buffered.Flush()
		}
	}
	if err != nil {
		return clockOutputError{err}
	}
	return nil
}

func runTickStatus(root home.Root, inv invocation, stdout, stderr io.Writer) int {
	status, err := tick.Status(root, uint64(wallClock{}.NowMs()))
	if err != nil {
		return publishTickFailure(stdout, stderr, inv.json, err)
	}
	holder := "null"
	if !inv.json && status.Holder != nil {
		data, err := jsonv2.Marshal(status.Holder)
		if err != nil {
			return publishTickFailure(stdout, stderr, false, clockOutputError{err})
		}
		// Match the native holder's declaration order.
		holder = string(data)
	}
	report := clockReport{value: status, fields: []clistyle.DetailField{
		{Label: "state", Value: status.State}, {Label: "holder", Value: holder},
	}}
	if err := report.write(stdout, inv.json); err != nil {
		return publishTickFailure(stdout, stderr, inv.json, err)
	}
	return 0
}
