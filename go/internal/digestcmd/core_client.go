package digestcmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const coreFrameBytes = 1 << 20

// coreClient talks only to Core's public command and API surfaces.
type coreClient struct {
	program string
	runner  ports.Process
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
	return c.capture(ctx, []string{"api"}, data)
}

func (c coreClient) capture(ctx context.Context, args []string, input []byte) (json.RawMessage, *operationError) {
	result, err := c.runner.Run(ctx, ports.ProcessSpec{
		Path:    c.program,
		Args:    args,
		Env:     os.Environ(),
		Stdin:   input,
		Timeout: 15 * time.Second,
		MaxOut:  coreFrameBytes,
	})
	if err != nil {
		return nil, &operationError{"CORE_UNAVAILABLE", invocationFailure(err)}
	}
	if !json.Valid(result.Stdout) {
		return nil, &operationError{"CORE_RESPONSE_INVALID", "Core did not return a JSON document"}
	}
	if result.ExitCode == 0 && result.Signal == 0 {
		return result.Stdout, nil
	}
	var response struct {
		Error struct {
			Code    *string `json:"code"`
			Message *string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(result.Stdout, &response)
	failure := operationError{"CORE_FAILED", "Core command failed"}
	if response.Error.Code != nil {
		failure.Code = *response.Error.Code
	}
	if response.Error.Message != nil {
		failure.Message = *response.Error.Message
	}
	return nil, &failure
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
