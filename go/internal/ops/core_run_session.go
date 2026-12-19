package ops

import (
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// runSession is a dedicated `tmt api --session` that holds Core's staged
// run result until Keep or close (core.rs StandaloneSession).
type runSession struct {
	channel *invoke.LineChannel
	keepTag *uint64
}

const (
	runRequestBudget = 130 * time.Second
	runFrameLimit    = 512 * 1024
	runTextLimit     = 4096
	runStreamLimit   = 4 * 65_536
)

func unconfirmedRun() *SquadError {
	return unavailable("Command outcome unconfirmed. Check before retrying.")
}

// runSession opens the session; stop cancels its start.
func (c *Core) runSession(stop func() bool) (*runSession, *SquadError) {
	channel, err := c.openAPIChannel(time.Now().Add(coreTimeout), stop)
	if err != nil {
		return nil, invocationError(err)
	}
	return &runSession{channel: channel}, nil
}

func (c *Core) openAPIChannel(deadline time.Time, stop func() bool) (*invoke.LineChannel, *invoke.Error) {
	options := invoke.LineChannelOptions{Program: c.executable, Args: []string{"api", "--session"}, Deadline: deadline, MaxFrameBytes: coreOutputLimit}
	if !c.deadline.IsZero() {
		options.Launch = invoke.LaunchOptions{Group: invoke.InheritCallerGroup, Environment: configLookupEnvironment()}
	}
	return invoke.StartLineChannel(options, stop)
}

func (s *runSession) close() {
	if s.channel != nil {
		_, _ = s.channel.Close(time.Now().Add(coreTimeout), nil)
		s.channel = nil
	}
}

func runResource(frame []byte, err *invoke.Error) (any, *SquadError) {
	if err != nil {
		return nil, unconfirmedRun()
	}
	document, decodeErr := Decode(frame)
	if decodeErr != nil {
		return nil, unconfirmedRun()
	}
	if Path(document, "error") != nil {
		return nil, resourceError(document)
	}
	return document, nil
}

// run starts one command; progress gets its live output, or legacy when
// Core cannot stream it.
func (s *runSession) run(input *Object, stop func() bool, progress func(stderr bool, text string, legacy bool)) (*Object, *SquadError) {
	channel := s.channel
	advertisement, err := channel.Exchange([]byte(`{"version":1,"operation":"capabilities","input":{}}`), time.Now().Add(coreTimeout), stop)
	capabilities, failure := runResource(advertisement, err)
	if failure != nil || capabilities == nil {
		if stop() {
			return nil, newError("SHELL_RUN_CANCELLED", "Command stopped before it started.")
		}
		return nil, unavailable("Could not verify command capabilities. Nothing was started.")
	}
	if _, ok := capabilities.(*Object); !ok {
		return nil, unavailable("Could not verify command capabilities. Nothing was started.")
	}
	stream := Path(capabilities, "session", "terminalCommandOutput") == true
	input = input.Clone()
	if stream {
		zero := uint64(0)
		s.keepTag = &zero
		input.Set("stream", true)
	} else {
		s.keepTag = nil
		progress(false, "", true)
	}
	request := []byte(Encode(Obj("version", Num(1), "operation", "terminal.command.run", "input", input)))
	deadline := time.Now().Add(runRequestBudget)
	var frame []byte
	if stream {
		sequence, bytes := uint64(0), 0
		frame, err = channel.ExchangeFrames(request, deadline, stop, func(raw []byte) (bool, error) {
			invalid := errors.New("invalid command output frame")
			if len(raw) > runFrameLimit {
				return false, invalid
			}
			document, decodeErr := Decode(raw)
			object, ok := document.(*Object)
			if decodeErr != nil || !ok {
				return false, invalid
			}
			output, ok := object.Get("commandOutput").(*Object)
			if !ok {
				_, isError := object.Get("error").(*Object)
				_, runID := Str(object.Get("runId"))
				_, stdout := Str(object.Get("stdout"))
				_, stderr := Str(object.Get("stderr"))
				if isError || runID && stdout && stderr {
					return true, nil
				}
				return false, invalid
			}
			text, okText := Str(output.Get("text"))
			streamName, _ := Str(output.Get("stream"))
			number, okNumber := U64(output.Get("sequence"))
			bytes += len(text)
			if !okText || streamName != "stdout" && streamName != "stderr" || len(object.Keys()) != 1 || len(output.Keys()) != 3 ||
				!okNumber || number != sequence || text == "" || len(text) > runTextLimit || bytes > runStreamLimit {
				return false, invalid
			}
			sequence++
			progress(streamName == "stderr", text, false)
			return false, nil
		})
	} else {
		frame, err = channel.ExchangeDrain(request, deadline, stop)
	}
	_, open := channel.Pid()
	outcome, failure := runResource(frame, err)
	switch {
	case !open:
		s.channel = nil
		if result, ok := outcome.(*Object); ok && failure == nil {
			// Completion can race Stop: EOF released the staged result, so
			// the output stays useful without Keep.
			result = result.Clone()
			result.Remove("runId")
			outcome = result
		}
	case failure != nil && failure.Code == "SHELL_RUN_CANCELLED":
		output, closeErr := channel.Close(time.Now().Add(2*time.Second), nil)
		s.channel = nil
		if closeErr != nil || !output.Status.Success() || len(output.Stdout) != 0 {
			return nil, unconfirmedRun()
		}
	}
	if failure != nil {
		return nil, failure
	}
	result, ok := outcome.(*Object)
	if !ok {
		return nil, unconfirmedRun()
	}
	return result, nil
}

// keep keeps the staged result as a saved terminal.
func (s *runSession) keep(runID string) (*Object, *SquadError) {
	if s.channel == nil {
		return nil, newError("API_UNAVAILABLE", "The result session has closed.")
	}
	unconfirmed := unavailable("Keep outcome unconfirmed. Check the saved list.")
	input := Obj("runId", runID)
	if s.keepTag != nil {
		*s.keepTag++
		input.Set("replyTag", Num(*s.keepTag))
	}
	request := []byte(Encode(Obj("version", Num(1), "operation", "terminal.command.keep", "input", input)))
	deadline := time.Now().Add(coreTimeout)
	var outcome any
	var failure *SquadError
	if s.keepTag != nil {
		tag := *s.keepTag
		var resource any
		_, err := s.channel.ExchangeFrames(request, deadline, nil, func(raw []byte) (bool, error) {
			invalid := errors.New("unmatched Keep response")
			document, decodeErr := Decode(raw)
			object, ok := document.(*Object)
			if decodeErr != nil || !ok || len(object.Keys()) != 1 {
				return false, invalid
			}
			reply, ok := object.Get("keepReply").(*Object)
			if !ok || len(reply.Keys()) != 2 || !Equal(reply.Get("replyTag"), Num(tag)) {
				return false, invalid
			}
			if held, ok := reply.Get("resource").(*Object); ok {
				resource = held
				return true, nil
			}
			return false, invalid
		})
		if err != nil || resource == nil {
			return nil, unconfirmed
		}
		outcome = resource
		if Path(resource, "error") != nil {
			failure = resourceError(resource)
		}
	} else {
		frame, err := s.channel.Exchange(request, deadline, nil)
		outcome, failure = runResource(frame, err)
	}
	if failure != nil {
		return nil, failure
	}
	result, ok := outcome.(*Object)
	if _, terminal := Str(Path(result, "terminalId")); !ok || !terminal {
		return nil, unconfirmed
	}
	return result, nil
}
