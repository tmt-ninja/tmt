// Package herdr serves the Herdr host through the public driver protocol.
package herdr

import (
	"io"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type driver struct {
	driverprotocol.BaseHandler
	grammar *driverprotocol.Grammar
	process ports.Process
	version string
}

func (d *driver) Capabilities() driverprotocol.Capabilities {
	return driverprotocol.Capabilities{
		Protocols: []uint32{driverprotocol.Protocol},
		Kind:      "host", Name: "herdr", Version: d.version,
		Ops:    []string{"caller", "server", "resolve-target", "snapshot", "publish", "clear", "capture", "input", "prompt", "focus", "name-agent"},
		PaneID: driverprotocol.PaneIDSyntax{Prefix: "term_"},
		Target: new("w{n}:p{n}"), CallerEnv: []string{"HERDR_PANE_ID", "HERDR_SOCKET_PATH"},
	}
}

// Serve handles one driver invocation and returns its process exit status.
func Serve(args []string, input io.Reader, output io.Writer, version string) int {
	return driverprotocol.Serve(args, input, output, newDriver(process.Runner{}, version))
}

func newDriver(runner ports.Process, version string) *driver {
	d := &driver{process: runner, version: version}
	caps := d.Capabilities()
	grammar, err := driverprotocol.GrammarFromCapabilities(&caps)
	if err != nil {
		panic(err)
	}
	d.grammar = grammar
	return d
}
