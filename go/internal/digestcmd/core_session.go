package digestcmd

import (
	"context"
	"encoding/json"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

type coreLineSession interface {
	Exchange([]byte, time.Time, func() bool) ([]byte, *invoke.Error)
	Close(time.Time, func() bool) (*invoke.Output, *invoke.Error)
}

type persistentAPI struct {
	dial         func(invoke.LineChannelOptions, func() bool) (coreLineSession, *invoke.Error)
	capabilities json.RawMessage
	ndjson       bool
	channel      coreLineSession
}

func (c coreClient) persistent(dial func(invoke.LineChannelOptions, func() bool) (coreLineSession, *invoke.Error)) coreClient {
	c.session = &persistentAPI{dial: dial}
	return c
}

func dialCoreSession(options invoke.LineChannelOptions, stop func() bool) (coreLineSession, *invoke.Error) {
	channel, err := invoke.StartLineChannel(options, stop)
	if err != nil {
		return nil, err
	}
	return channel, nil
}

func (c coreClient) negotiate(ctx context.Context) (json.RawMessage, *operationError) {
	if c.session.capabilities == nil {
		const request = `{"version":1,"operation":"capabilities","input":{}}`
		capabilities, failure := c.capture(ctx, []string{"api"}, []byte(request))
		if failure != nil {
			return nil, failure
		}
		var response struct {
			Session struct {
				Framing string `json:"framing"`
			} `json:"session"`
		}
		_ = json.Unmarshal(capabilities, &response)
		c.session.capabilities = capabilities
		c.session.ndjson = response.Session.Framing == "ndjson"
	}
	return c.session.capabilities, nil
}

func (c coreClient) exchange(ctx context.Context, data []byte) (json.RawMessage, *operationError) {
	deadline, stop := coreDeadline(ctx), coreStop(ctx)
	if c.session.channel == nil {
		channel, err := c.session.dial(invoke.LineChannelOptions{
			Program: c.program, Args: []string{"api", "--session"}, Deadline: deadline, MaxFrameBytes: coreFrameBytes,
		}, stop)
		if err != nil {
			return nil, &operationError{"CORE_UNAVAILABLE", err.Error()}
		}
		c.session.channel = channel
	}
	reply, err := c.session.channel.Exchange(data, deadline, stop)
	if err != nil {
		c.session.close()
		return nil, &operationError{"CORE_UNAVAILABLE", err.Error()}
	}
	if !validCoreDocument(reply) {
		c.session.close()
		return nil, invalidCoreDocument()
	}
	if failure := coreReplyError(reply, false); failure != nil {
		if failure.Code == "API_SESSION_STALE" {
			c.session.close()
		}
		return nil, failure
	}
	return reply, nil
}

func (s *persistentAPI) close() {
	if s.channel != nil {
		// Digest drops the session on failure and when the invocation ends.
		// The current request is never replayed.
		_, _ = s.channel.Close(time.Now().Add(time.Second), nil)
		s.channel = nil
	}
}
