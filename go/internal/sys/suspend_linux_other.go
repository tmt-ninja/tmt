//go:build linux && !amd64 && !arm64

package sys

// Without a handler of its own, SIGTSTP keeps its default action here.
func catchSuspend() (next func() bool, _ error) { return nil, nil }

func recatchSuspend() {}

func uncatchSuspend() error { return nil }
