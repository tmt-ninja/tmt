package digestcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	coreFrameBytes  = 1 << 20
	coreCallTimeout = 15 * time.Second
)

// coreClient talks only to Core's public command and API surfaces.
type coreClient struct {
	program string
	runner  ports.Process
	session *persistentAPI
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
	result, err := c.runner.Run(ctx, ports.ProcessSpec{
		Path:    c.program,
		Args:    args,
		Env:     os.Environ(),
		Stdin:   input,
		Timeout: coreCallTimeout,
		MaxOut:  coreFrameBytes,
	})
	if err != nil {
		return nil, &operationError{"CORE_UNAVAILABLE", invocationFailure(err)}
	}
	if !validCoreDocument(result.Stdout) {
		return nil, invalidCoreDocument()
	}
	if result.ExitCode == 0 && result.Signal == 0 {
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
	failure := operationError{"CORE_FAILED", "Core command failed"}
	if raw := response.Error["code"]; len(raw) != 0 {
		_ = json.Unmarshal(raw, &failure.Code)
	}
	if raw := response.Error["message"]; len(raw) != 0 {
		_ = json.Unmarshal(raw, &failure.Message)
	}
	return &failure
}

func invocationFailure(err error) string {
	kind := "Io(Communicate)"
	switch {
	case errors.Is(err, process.ErrChildNotStarted):
		kind = "Spawn"
	case errors.Is(err, context.DeadlineExceeded):
		kind = "Deadline"
	case errors.Is(err, context.Canceled):
		kind = "Interrupted"
	case errors.Is(err, process.ErrOutputLimit):
		kind = "OutputLimit(Stdout)"
		if strings.Contains(err.Error(), "stderr:") {
			kind = "OutputLimit(Stderr)"
		}
	}
	message := "Invocation failed: " + kind
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		message += " (cleanup unconfirmed; outcome unknown)"
	}
	return message
}
