package sys

import "golang.org/x/sys/unix"

const awakeClock = unix.CLOCK_UPTIME_RAW // CLOCK_MONOTONIC goes on during sleep here
