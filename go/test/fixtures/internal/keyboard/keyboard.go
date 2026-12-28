// Package keyboard gives a stand-in the way of an agent with its terminal.
package keyboard

import (
	"os"
	"os/exec"
)

// TakeOver ends the terminal's own editing of lines, as a real agent does at its
// start and TMT waits for (#9747). Lines still end as before. It fails without a
// terminal, which then needs nothing.
func TakeOver() {
	stty := exec.Command("/bin/stty", "-icanon", "min", "1", "time", "0")
	stty.Stdin = os.Stdin
	_ = stty.Run()
}
