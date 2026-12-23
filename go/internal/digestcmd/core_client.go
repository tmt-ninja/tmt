package digestcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const (
	coreFrameBytes  = 1 << 20
	coreCallTimeout = 15 * time.Second
)

// coreClient talks only to Core's public command and API surfaces.
type coreClient struct {
	program string
	run     func(invoke.Request, func() bool) (*invoke.Output, *invoke.Error)
	session *persistentAPI
}

func newCoreClient(path string) coreClient {
	return coreClient{program: path, run: invoke.Run}
}

func coreDeadline(ctx context.Context) time.Time {
	deadline := time.Now().Add(coreCallTimeout)
	if caller, ok := ctx.Deadline(); ok && caller.Before(deadline) {
		return caller
	}
	return deadline
}

func coreStop(ctx context.Context) func() bool {
	return func() bool { return errors.Is(ctx.Err(), context.Canceled) }
}

func (c coreClient) api(ctx context.Context, operation string, input any) (json.RawMessage, *operationError) {
	request := struct {
		Version   int    `json:"version"`
		Operation string `json:"operation"`
		Input     any    `json:"input"`
	}{1, operation, input}
	data, err := output.Marshal(request)
	if err != nil {
		return nil, &operationError{"DIGEST_INPUT_INVALID", err.Error()}
	}
	if c.session == nil {
		return c.capture(ctx, []string{"api"}, data)
	}
	capabilities, failure := c.negotiate(ctx)
	if failure != nil {
		return nil, failure
	}
	if operation == "capabilities" {
		return bytes.Clone(capabilities), nil
	}
	if !c.session.ndjson {
		return c.capture(ctx, []string{"api"}, data)
	}
	return c.exchange(ctx, data)
}

func (c coreClient) capture(ctx context.Context, args []string, input []byte) (json.RawMessage, *operationError) {
	result, err := c.run(invoke.Request{
		Program:        c.program,
		Args:           args,
		Input:          input,
		Deadline:       coreDeadline(ctx),
		MaxStreamBytes: coreFrameBytes,
	}, coreStop(ctx))
	if err != nil {
		return nil, &operationError{"CORE_UNAVAILABLE", err.Error()}
	}
	if !validCoreDocument(result.Stdout) {
		return nil, invalidCoreDocument()
	}
	if result.Status.Success() {
		return result.Stdout, nil
	}
	return nil, coreReplyError(result.Stdout, true)
}

func validCoreDocument(data []byte) bool {
	return utf8.Valid(data) && json.Valid(data)
}

func invalidCoreDocument() *operationError {
	return &operationError{"CORE_RESPONSE_INVALID", "Core did not return a JSON document"}
}

func coreReplyError(data []byte, requireError bool) *operationError {
	var response struct {
		Error map[string]json.RawMessage `json:"error"`
	}
	_ = json.Unmarshal(data, &response)
	if response.Error == nil && !requireError {
		return nil
	}
	failure := operationError{"CORE_FAILED", "A TMT command failed without saying why. Run it again."}
	if raw := response.Error["code"]; len(raw) != 0 {
		_ = json.Unmarshal(raw, &failure.Code)
	}
	if raw := response.Error["message"]; len(raw) != 0 {
		_ = json.Unmarshal(raw, &failure.Message)
	}
	return &failure
}
