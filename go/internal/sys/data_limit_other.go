//go:build !linux

package sys

// DataLimitSupported reports that LimitData is enforced on this platform.
const DataLimitSupported = false

func LimitData(_ uint64) error { return ErrDataLimitUnsupported }
