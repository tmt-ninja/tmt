package tmux

import (
	"strings"
	"testing"
)

func TestWorkspaceTopologyParserRefusesMixedOrMalformedEvidence(t *testing.T) {
	socket := "/unused/private.sock"
	row := []string{
		"", socket, "123", "456", "$0", "session", "@0", "0", "1", "window",
		"layout", "visible", "120", "40", "%0", "0", "1", "0", "0", "120", "40",
		"/work", "124", "", "", "/dev/pts/5", "saved/%4",
	}
	wire := strings.Join(row, workspaceSessionSeparator)
	topology, err := parseWorkspaceTopology(wire+"\n", socket)
	if err != nil || len(topology.Rows) != 1 || topology.Server.PID != 123 ||
		topology.Rows[0].Pane.ID != "%0" || topology.Rows[0].Pane.PID != 124 || topology.Rows[0].TTY != "/dev/pts/5" || topology.Rows[0].StandsFor != "saved/%4" {
		t.Fatalf("parsed topology = %+v, %v", topology, err)
	}
	for i, bad := range map[int]string{
		0: "invalid marker", 1: "different socket", 2: "0", 8: "2", 14: "*", 22: "-1",
		// Native reads raw values: a newline or the separator inside one breaks the row.
		21: "/work\nmore", 9: "window" + workspaceSessionSeparator + "name",
	} {
		copyRow := append([]string(nil), row...)
		copyRow[i] = bad
		if _, err := parseWorkspaceTopology(wire+"\n"+strings.Join(copyRow, workspaceSessionSeparator), socket); err == nil {
			t.Errorf("accepted malformed row at field %d", i)
		}
	}
}
