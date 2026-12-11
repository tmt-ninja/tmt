//go:build !linux

package sys

func LimitData(_ uint64) error { return ErrDataLimitUnsupported }
