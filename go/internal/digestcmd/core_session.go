package digestcmd

import (
	"context"
	"encoding/json"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
)

type coreLineSession interface {
	Exchange(context.Context, []byte) ([]byte, error)
	Close() error
}

type persistentAPI struct {
	dial         func(context.Context, string) (coreLineSession, error)
	capabilities json.RawMessage
	ndjson       bool
	channel      coreLineSession
}

func (c coreClient) persistent(dial func(context.Context, string) (coreLineSession, error)) coreClient {
	c.session = &persistentAPI{dial: dial}
	return c
}

func startCoreSession(ctx context.Context, path string) (coreLineSession, error) {
	return process.StartLineSession(ctx, path, []string{"api", "--session"}, os.Environ(), coreFrameBytes)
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
	ctx, cancel := context.WithTimeout(ctx, coreCallTimeout)
	defer cancel()
	if c.session.channel == nil {
		channel, err := c.session.dial(ctx, c.program)
		if err != nil {
			return nil, &operationError{"CORE_UNAVAILABLE", invocationFailure(err)}
		}
		c.session.channel = channel
	}
	reply, err := c.session.channel.Exchange(ctx, data)
	if err != nil {
		c.session.close()
		return nil, &operationError{"CORE_UNAVAILABLE", invocationFailure(err)}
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
		_ = s.channel.Close()
		s.channel = nil
	}
}
