package sys

import "errors"

// ErrDataLimitUnsupported means the platform lacks the Linux data limit.
var ErrDataLimitUnsupported = errors.New("RLIMIT_DATA is unsupported")
