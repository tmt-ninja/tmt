package cli

import (
	"cmp"
	"io"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type clockReport struct {
	value  any
	title  string // "Clock" when empty
	fields []clistyle.DetailField
}

// write matches tick_command.rs::publish: finish rendering and flush before
// returning control to the clock, preserving the original output error.
func (r clockReport) write(w io.Writer, asJSON bool) error {
	var err error
	if asJSON {
		err = output.EncodeJSON(w, r.value, "")
	} else {
		err = clistyle.WriteDetail(w, outputTerminal(w), cmp.Or(r.title, "Clock"), r.fields)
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
	fields := []clistyle.DetailField{{Label: "state", Value: status.State}}
	if holder := status.Holder; holder != nil {
		since := max(wallClock{}.NowMs()-int64(holder.StartedAtMs), 0)
		fields = append(fields, clistyle.DetailField{Label: "pid", Value: strconv.FormatUint(uint64(holder.PID), 10)},
			clistyle.DetailField{Label: "since", Value: clistyle.RelativeTime(time.Duration(since) * time.Millisecond)},
			clistyle.DetailField{Label: "version", Value: holder.Build})
		if holder.Pane != nil {
			fields = append(fields, clistyle.DetailField{Label: "pane", Value: *holder.Pane})
		}
	}
	report := clockReport{value: status, fields: fields}
	if err := report.write(stdout, inv.json); err != nil {
		return publishTickFailure(stdout, stderr, inv.json, err)
	}
	return 0
}
