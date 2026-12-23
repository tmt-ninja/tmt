package sys

import "golang.org/x/sys/unix"

const awakeClock = unix.CLOCK_MONOTONIC // CLOCK_BOOTTIME goes on during sleep here
