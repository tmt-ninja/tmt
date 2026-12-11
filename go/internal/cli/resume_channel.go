package cli

// channelMode is native invocation::ChannelMode.
type channelMode int

const (
	channelDefault channelMode = iota
	channelRequired
	channelDisabled
)

// requestedChannelMode is the explicit --channel/--no-channel choice.
func requestedChannelMode(inv invocation) channelMode {
	switch {
	case inv.has("channel"):
		return channelRequired
	case inv.has("no-channel"):
		return channelDisabled
	}
	return channelDefault
}

// resumeChannelMode is native run_command/channel.rs resume_mode: an explicit
// flag or a fresh launch keeps the request; a flagless resume takes the
// remembered choice (required, disabled, or the driver default when unset).
func resumeChannelMode(requested channelMode, resuming bool, remembered *bool) channelMode {
	if requested != channelDefault || !resuming {
		return requested
	}
	switch {
	case remembered == nil:
		return channelDefault
	case *remembered:
		return channelRequired
	}
	return channelDisabled
}

// rememberResumeChannel is native run.rs remember_channel: only a fresh
// launch or an explicit flag records the enrolled choice.
func rememberResumeChannel(requested channelMode, resuming bool) bool {
	return !resuming || requested != channelDefault
}
