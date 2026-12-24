// Package operations owns Remote's application operations: direct and held
// dispatch, same-ID observation and Core reads through the public tmt
// executable, the owner's held-send approval, and the settlement of each
// outcome into the device journal.
package operations

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const (
	// OutputLimit bounds one Core call's captured stdout.
	OutputLimit = 16 * 1024 * 1024
	// CoreCall is one fixed public Core subprocess's deadline.
	CoreCall = 15 * time.Second
	// runningDriverBytes bounds a registered-ID-shaped driver in agents.list.
	runningDriverBytes = 32
)

// CoreClient runs one-shot public tmt subprocesses: no Core dependency,
// storage or PATH fallback.
type CoreClient struct {
	launch     invoke.LaunchOptions
	executable string
}

// DiscoverCore uses the invoking tmt executable.
func DiscoverCore() (*CoreClient, error) {
	path, err := invoke.InvokingTMT()
	if err != nil {
		if _, found := invoke.LookupEnv("TMT_EXECUTABLE"); !found {
			return nil, coreFailure("Run through tmt remote; TMT_EXECUTABLE is required.")
		}
		return nil, coreFailure("TMT_EXECUTABLE must be absolute.")
	}
	return &CoreClient{executable: path}, nil
}

// CoreAt uses an absolute executable.
func CoreAt(executable string) (*CoreClient, error) {
	if !filepath.IsAbs(executable) {
		return nil, coreFailure("TMT_EXECUTABLE must be absolute.")
	}
	return &CoreClient{executable: executable}, nil
}

// Executable is the supplied public executable.
func (c *CoreClient) Executable() string { return c.executable }

func coreFailure(message string) *remoteprotocol.Error {
	return remoteprotocol.NewError("REMOTE_CORE_UNAVAILABLE", message)
}

func apiInput(operation string, input any) []byte {
	encoded, _ := json.Marshal(struct {
		Version   int    `json:"version"`
		Operation string `json:"operation"`
		Input     any    `json:"input"`
	}{1, operation, input})
	return encoded
}

type empty struct{}

// Capabilities asks Core's public API for its capabilities.
func (c *CoreClient) Capabilities(stop func() bool) (jsontext.Value, error) {
	return c.call([]string{"api"}, apiInput("capabilities", empty{}), stop, time.Now().Add(CoreCall), OutputLimit)
}

// StorageRoot is Core's absolute data root, clipped to deadline.
func (c *CoreClient) StorageRoot(stop func() bool, deadline time.Time) (string, error) {
	reply, err := c.call([]string{"api"}, apiInput("storage.root", empty{}), stop,
		minTime(deadline, time.Now().Add(CoreCall)), 64*1024)
	if err != nil {
		return "", err
	}
	var root struct {
		DataRoot string `json:"dataRoot"`
	}
	if json.Unmarshal(reply, &root) != nil || !filepath.IsAbs(root.DataRoot) {
		return "", coreFailure("Core storage.root did not report an absolute dataRoot.")
	}
	return root.DataRoot, nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// Agents is tmt list --json.
func (c *CoreClient) Agents(stop func() bool) (jsontext.Value, error) {
	return c.call([]string{"list", "--json"}, nil, stop, time.Now().Add(CoreCall), OutputLimit)
}

// Check captures an agent's pane by its canonical identity UUID; names grant
// no authority.
func (c *CoreClient) Check(agent string, lines *uint64, stop func() bool) (jsontext.Value, error) {
	return c.checkUntil(agent, lines, stop, time.Now().Add(CoreCall))
}

func (c *CoreClient) checkUntil(agent string, lines *uint64, stop func() bool, deadline time.Time) (jsontext.Value, error) {
	if !remoteprotocol.CoreID(agent) {
		return nil, coreFailure("Agent capture requires a canonical identity UUID.")
	}
	argv := []string{"check", "--capture-only", "--json"}
	if lines != nil {
		argv = append(argv, "--lines", strconv.FormatUint(*lines, 10))
	}
	argv = append(argv, "--", agent)
	reply, err := c.call(argv, nil, stop, deadline, OutputLimit)
	switch errorCode(err) {
	case "IDENTITY_CHANGED":
		return nil, remoteprotocol.NewError("REMOTE_AGENT_STALE", "The recipient identity changed.")
	case "NAME_NOT_FOUND":
		return nil, remoteprotocol.NewError("REMOTE_AGENT_NOT_FOUND", "The recipient identity was not found.")
	}
	return reply, err
}

// EnsureClock lets Core bring its background clock back when it is gone. Core
// decides, so there is nothing to report. No request of a browser reaches it.
func (c *CoreClient) EnsureClock(stop func() bool) {
	_, _ = c.call([]string{"api"}, apiInput("service.ensure", empty{}), stop, time.Now().Add(CoreCall), OutputLimit)
}

// API sends one public api request with an output bound.
func (c *CoreClient) API(input []byte, stop func() bool, limit int) (jsontext.Value, error) {
	return c.call([]string{"api"}, input, stop, time.Now().Add(CoreCall), limit)
}

func (c *CoreClient) call(argv []string, input []byte, stop func() bool, deadline time.Time, limit int) (jsontext.Value, error) {
	output, failure := invoke.Run(invoke.Request{Program: c.executable, Args: argv, Input: input, Deadline: deadline,
		MaxStreamBytes: limit, Launch: c.launch}, stop)
	if failure != nil {
		return nil, invocationError(failure)
	}
	document := jsontext.Value(output.Stdout)
	if !document.IsValid() {
		return nil, coreFailure("Core returned invalid JSON.")
	}
	if output.Status.Success() {
		return document, nil
	}
	return nil, decodeCoreError(document)
}

func decodeCoreError(document jsontext.Value) *remoteprotocol.Error {
	var reply struct {
		Error struct {
			Code    *string `json:"code"`
			Message *string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(document, &reply) != nil || reply.Error.Code == nil || reply.Error.Message == nil {
		return coreFailure("Core failed without a structured error.")
	}
	return remoteprotocol.NewError(*reply.Error.Code, *reply.Error.Message)
}

func invocationError(failure *invoke.Error) *remoteprotocol.Error {
	if failure.Cleanup == invoke.CleanupUnconfirmed {
		return remoteprotocol.NewError("REMOTE_CORE_UNCERTAIN", "Core cleanup could not be confirmed; outcome is unknown.")
	}
	switch failure.Kind {
	case invoke.FailureSpawn:
		return coreFailure("Could not start the supplied tmt executable.")
	case invoke.FailureInterrupted:
		if failure.Cleanup == invoke.CleanupNotStarted {
			return coreFailure("Core observation interrupted.")
		}
		return coreFailure("Core observation interrupted; outcome is unknown.")
	case invoke.FailureDeadline:
		return coreFailure("Core timed out; outcome is unknown.")
	case invoke.FailureIO:
		if failure.Phase != invoke.PhaseCommunicate {
			return remoteprotocol.NewError("REMOTE_IO", "Remote I/O failed; the door is closed.")
		}
	}
	return coreFailure("Core output could not be read within its bound.")
}

func errorCode(err error) string {
	var coded *remoteprotocol.Error
	if errors.As(err, &coded) {
		return coded.Code
	}
	return ""
}

// Serving returns a client whose child calls retain the door lease. Startup
// discovery runs on the original client before the lease exists.
func (c *CoreClient) Serving(launch invoke.LaunchOptions) *CoreClient {
	return &CoreClient{executable: c.executable, launch: launch}
}
