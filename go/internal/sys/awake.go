//go:build darwin || linux

package sys

import "golang.org/x/sys/unix"

// AwakeMs is how long the computer has been awake since it started. It stands
// still during sleep and is the same for every process, or 0 when unknown.
func AwakeMs() uint64 {
	var at unix.Timespec
	if err := unix.ClockGettime(awakeClock, &at); err != nil || at.Nano() < 0 {
		return 0
	}
	return uint64(at.Nano()) / 1_000_000
}
