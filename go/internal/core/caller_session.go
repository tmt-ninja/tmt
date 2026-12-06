package core

// CallerSession is a provider's documented caller locator (native
// runtime/lifecycle.rs CallerSession): the session it names and, when the
// provider reports one, its runtime PID. It establishes no authority alone.
type CallerSession struct {
	Session    string
	RuntimePID *uint32
}

// CallerSessionMarkerState is native CallerSessionMarker: no marker, a
// marker that does not parse, or valid coordinates.
type CallerSessionMarkerState uint8

const (
	CallerSessionAbsent CallerSessionMarkerState = iota
	CallerSessionInvalid
	CallerSessionValid
)

type CallerSessionMarker struct {
	State   CallerSessionMarkerState
	Session CallerSession
}

// ClassifyCallerSession is native CallerSessionMarker::classify.
func ClassifyCallerSession(present bool, session *CallerSession) CallerSessionMarker {
	switch {
	case session != nil:
		return CallerSessionMarker{State: CallerSessionValid, Session: *session}
	case present:
		return CallerSessionMarker{State: CallerSessionInvalid}
	}
	return CallerSessionMarker{}
}

// ValidProviderSessionID is native ProviderSessionId::new.
func ValidProviderSessionID(value string) bool { return validHookToken(value) }

// CallerSessionRefusal is native CallerSessionRefusal: why a provider's own
// state proves no root caller session. Its text is the refusal layer.
type CallerSessionRefusal string

const (
	CallerSessionConfiguration     CallerSessionRefusal = "provider-configuration"
	CallerSessionIndexUnavailable  CallerSessionRefusal = "provider-index-unavailable"
	CallerSessionIndexShape        CallerSessionRefusal = "provider-index-shape"
	CallerSessionHeaderUnavailable CallerSessionRefusal = "provider-header-unavailable"
	CallerSessionHeaderShape       CallerSessionRefusal = "provider-header-shape"
	CallerSessionNotRoot           CallerSessionRefusal = "provider-not-root"
)

func (r CallerSessionRefusal) Error() string { return string(r) }
