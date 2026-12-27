// Package rex serves the Rex host through the public driver protocol.
package rex

import (
	"io"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	panePrefix  = "rex_"
	blockPrefix = "block:"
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
		Kind:      "host", Name: "rex", Title: new("Rex"), Version: d.version,
		Ops:       []string{"caller", "server", "snapshot", "publish", "clear", "capture", "input", "focus", "close", "layout", "host-status"},
		PaneID:    driverprotocol.PaneIDSyntax{Prefix: panePrefix},
		CallerEnv: []string{"REX_BLOCK", "REX_SERVER"},
		// Rex has no place for a marker on a pane.
		StateDir: true, ConditionalPublish: true,
		Launch: &[]string{"sh", "-c", launchScript, "tmt-launch", "{session}", "{command}"},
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

// A pane ID is the block's UUID without hyphens, which the protocol's pane
// syntax does not allow.
func paneID(block string) (string, bool) {
	uuid, ok := strings.CutPrefix(block, blockPrefix)
	if !ok || len(uuid) != 36 {
		return "", false
	}
	digits := strings.ReplaceAll(uuid, "-", "")
	id := panePrefix + digits
	back, ok := blockID(id)
	return id, ok && back == block
}

func blockID(pane string) (string, bool) {
	digits, ok := strings.CutPrefix(pane, panePrefix)
	if !ok || len(digits) != 32 || strings.Trim(digits, "0123456789abcdef") != "" {
		return "", false
	}
	return blockPrefix + digits[:8] + "-" + digits[8:12] + "-" + digits[12:16] + "-" + digits[16:20] + "-" + digits[20:], true
}
