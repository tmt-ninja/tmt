package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type responseFake struct {
	ports.RequestService
	submit func(core.SubmitResponse) (core.FinalResponse, error)
	result func(string) (core.RequestID, core.ResponseLookup, error)
}

func (f responseFake) SubmitResponse(_ context.Context, input core.SubmitResponse) (core.FinalResponse, error) {
	return f.submit(input)
}

func (f responseFake) ResultByPrefix(_ context.Context, id string) (core.RequestID, core.ResponseLookup, error) {
	return f.result(id)
}

func TestReplyPassesExactInputAndPublishesOnlyAcknowledgment(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	for _, body := range []string{"", "\ufeff\r\n\x00—\n"} {
		const id = "req_12345678-0000-4000-8000-000000000000"
		const receipt = "v2_AAAAAAAAAAAAAAAAAAAAAA"
		service := responseFake{submit: func(input core.SubmitResponse) (core.FinalResponse, error) {
			want := core.SubmitResponse{RequestID: id, Receipt: receipt, Body: body}
			if input != want {
				t.Errorf("submitted %+v, want %+v", input, want)
			}
			return core.FinalResponse{RequestID: id, Body: body, BodyBytes: uint64(len(body)), SubmittedAtMs: 42}, nil
		}}
		app := application{requests: service}
		want := map[string]any{"status": "submitted", "requestId": id, "bodyBytes": float64(len(body)), "submittedAtMs": float64(42)}
		assertResponse(t, app, []string{"reply", id, "--receipt", receipt, "--message=" + body, "--json"}, 0, want)
	}
}

type quietResponseFake struct {
	responseFake
	ports.RequestNoticeService
}

func (quietResponseFake) ReadNotification(context.Context, core.RequestID) (*core.RequestNotification, error) {
	return nil, nil
}

func (f quietResponseFake) SubmitQuietResponseWithHint(_ context.Context, input core.SubmitResponse, _ *core.GoneWaiter) (core.FinalResponse, *core.OriginatorHint, error) {
	final, err := f.submit(input)
	return final, nil, err
}

func TestQuietReplySelectsQuietFinalWriter(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	const id = "req_12345678-0000-4000-8000-000000000000"
	const receipt = "v2_AAAAAAAAAAAAAAAAAAAAAA"
	const body = "Done"
	var submitted bool
	service := quietResponseFake{responseFake: responseFake{submit: func(input core.SubmitResponse) (core.FinalResponse, error) {
		if want := (core.SubmitResponse{RequestID: id, Receipt: receipt, Body: body}); input != want || submitted {
			t.Fatalf("submitted %+v (repeated: %t), want %+v once", input, submitted, want)
		}
		submitted = true
		return core.FinalResponse{RequestID: id, Body: body, BodyBytes: uint64(len(body)), SubmittedAtMs: 42}, nil
	}}}
	args := []string{"reply", id, "--receipt", receipt, "--quiet", "--message", body, "--json"}
	assertResponse(t, application{requests: service}, args, 0, map[string]any{
		"status": "submitted", "requestId": id, "bodyBytes": float64(len(body)), "submittedAtMs": float64(42),
	})
	if !submitted {
		t.Fatal("quiet final was not written")
	}
}

func TestReplyRejectsInvalidInputBeforeCallingService(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	app := application{requests: responseFake{}}
	for _, tc := range []struct{ body, code string }{
		{body: "\xff", code: "RESPONSE_INPUT_INVALID"},
		{body: strings.Repeat("é", core.MaxExchangeTextBytes/2+1), code: "RESPONSE_INPUT_TOO_LARGE"},
	} {
		var stdout, stderr bytes.Buffer
		args := []string{"reply", "req", "--receipt", "v2_AAAAAAAAAAAAAAAAAAAAAA", "--message=" + tc.body, "--json"}
		if status := app.run(context.Background(), args, &stdout, &stderr); status != 1 || stderr.Len() != 0 || !strings.Contains(stdout.String(), tc.code) {
			t.Fatalf("exit = %d, stdout = %q, stderr = %q", status, &stdout, &stderr)
		}
	}
}

func TestReplyReadsExactFileAndStdinBodies(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	const body = "\ufeff\r\n\x00—\n"
	path := filepath.Join(t.TempDir(), "response")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	if _, err := writer.WriteString(body); err != nil {
		writer.Close()
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	service := responseFake{submit: func(input core.SubmitResponse) (core.FinalResponse, error) {
		if input.Body != body {
			t.Errorf("body = %q, want %q", input.Body, body)
		}
		return core.FinalResponse{RequestID: input.RequestID, BodyBytes: uint64(len(body)), SubmittedAtMs: 42}, nil
	}}
	app := application{requests: service, stdin: reader}
	want := map[string]any{"status": "submitted", "requestId": "req", "bodyBytes": float64(len(body)), "submittedAtMs": float64(42)}
	for _, source := range [][]string{{"--file", path}, {"--stdin"}} {
		args := append([]string{"reply", "req", "--receipt", "v2_AAAAAAAAAAAAAAAAAAAAAA", "--json"}, source...)
		assertResponse(t, app, args, 0, want)
	}
	if _, err := reader.Stat(); err != nil {
		t.Fatalf("stdin descriptor was closed: %v", err)
	}
}

func TestReplyRejectsFileReadErrorsBeforeCallingService(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	app := application{requests: responseFake{}}
	path := filepath.Join(t.TempDir(), "missing-private-file")
	assertResponse(t, app, []string{"reply", "req", "--receipt", "v2_AAAAAAAAAAAAAAAAAAAAAA", "--file", path, "--json"}, 1, map[string]any{
		"error": map[string]any{"code": "RESPONSE_FILE_ERROR", "message": "Could not read response input file."},
	})
}

// A failed pipe gives no byte at all. The service here has no submit function,
// so a call to it would panic.
func TestEmptyFileOrStdinIsNoAnswer(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, command := range []struct {
		args  []string
		blank string
	}{
		{[]string{"reply", "req", "--receipt", "v2_AAAAAAAAAAAAAAAAAAAAAA"}, "--message ''"},
		{[]string{"answer", "peer", "--identity", "me"}, "'' as the text"},
		{[]string{"answer", "--request", "req", "--identity", "me"}, "'' as the text"},
	} {
		for _, source := range []struct {
			args   []string
			reason string
		}{
			{[]string{"--stdin"}, "standard input was empty"},
			{[]string{"--file", empty}, "the file is empty"},
		} {
			args := slices.Concat(command.args, source.args, []string{"--json"})
			t.Run(strings.Join(args[:2], " ")+" "+source.args[0], func(t *testing.T) {
				reader, writer, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				assertResponse(t, application{requests: responseFake{}, stdin: reader}, args, 1, map[string]any{
					"error": map[string]any{"code": "RESPONSE_INPUT_INVALID", "message": "Nothing was sent: " + source.reason +
						". Run it again with the text, or give " + command.blank + " for an answer that is empty on purpose."},
				})
			})
		}
	}
	service := responseFake{submit: func(input core.SubmitResponse) (core.FinalResponse, error) {
		if input.Body != "" {
			t.Errorf("body = %q, want an empty one", input.Body)
		}
		return core.FinalResponse{RequestID: input.RequestID, SubmittedAtMs: 42}, nil
	}}
	assertResponse(t, application{requests: service}, []string{"reply", "req", "--receipt", "v2_AAAAAAAAAAAAAAAAAAAAAA", "--message", "", "--json"}, 0,
		map[string]any{"status": "submitted", "requestId": "req", "bodyBytes": float64(0), "submittedAtMs": float64(42)})
}

func TestResultUsesServiceSelectionAndNativeReports(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	const prefix = "12345678"
	const id = "req_12345678-0000-4000-8000-000000000000"
	for _, tc := range []struct {
		lookup core.ResponseLookup
		status int
		want   map[string]any
	}{
		{
			lookup: core.ResponseLookup{Status: core.ResponseAvailable, Final: &core.FinalResponse{RequestID: id, Body: "a\r\n\x00", BodyBytes: 4, SubmittedAtMs: 42}},
			want:   map[string]any{"status": "completed", "requestId": id, "response": "a\r\n\x00", "bodyBytes": float64(4), "submittedAtMs": float64(42)},
		},
		{
			lookup: core.ResponseLookup{Status: core.ResponseAvailable, Final: &core.FinalResponse{RequestID: id}},
			want:   map[string]any{"status": "completed", "requestId": id, "response": "", "bodyBytes": float64(0), "submittedAtMs": float64(0)},
		},
		{
			lookup: core.ResponseLookup{Status: core.ResponseWithdrawn, Withdrawal: &core.Withdrawal{Reason: "obsolete", WithdrawnAtMs: 42}},
			want:   map[string]any{"status": "withdrawn", "requestId": id, "reason": "obsolete", "withdrawnAtMs": float64(42)},
		},
		{
			lookup: core.ResponseLookup{Status: core.ResponseNotRequired},
			want:   map[string]any{"status": "not_required", "requestId": id},
		},
		{
			lookup: core.ResponseLookup{Status: core.ResponseUnavailable},
			status: 3,
			want: map[string]any{"status": "unavailable", "requestId": id, "error": map[string]any{
				"code": "RESPONSE_NOT_AVAILABLE", "message": "Response for request '" + id + "' is not available.",
			}},
		},
	} {
		t.Run(string(tc.lookup.Status), func(t *testing.T) {
			service := responseFake{result: func(input string) (core.RequestID, core.ResponseLookup, error) {
				if input != prefix {
					t.Errorf("selection input = %q, want %q", input, prefix)
				}
				return id, tc.lookup, nil
			}}
			assertResponse(t, application{requests: service}, []string{"result", prefix, "--json"}, tc.status, tc.want)
		})
	}
}

func TestServiceRejectionsKeepNativeCodesMessagesAndStatuses(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	for _, tc := range []struct {
		command string
		reject  core.RequestFailure
	}{
		{"reply", core.RequestFailure{Code: "RESPONSE_RECEIPT_INVALID", Message: "Response receipt is invalid.", Status: 1}},
		{"reply", core.RequestFailure{Code: "RESPONSE_RECEIPT_MISMATCH", Message: "Response receipt does not match the request.", Status: 1}},
		{"reply", core.RequestFailure{Code: "RESPONSE_REQUEST_NOT_FOUND", Message: "Request was not found.", Status: 3}},
		{"reply", core.RequestFailure{Code: "RESPONSE_ATTEMPT_MISMATCH", Message: "Response attempt does not match the request.", Status: 1}},
		{"reply", core.RequestFailure{Code: "RESPONSE_RECIPIENT_MISMATCH", Message: "Response does not match the original recipient.", Status: 1}},
		{"reply", core.RequestFailure{Code: "RESPONSE_STATE_INVALID", Message: "Final response cannot be accepted in the current request state.", Status: 1}},
		{"reply", core.RequestFailure{Code: "RESPONSE_EXPIRED", Message: "Final response can no longer be accepted or is no longer retained.", Status: 1}},
		{"reply", core.RequestFailure{Code: "RESPONSE_NOT_REQUIRED", Message: "Announcements and typed passthrough messages do not accept replies.", Status: 1}},
		{"reply", core.RequestFailure{Code: "RESPONSE_CONFLICT", Message: "Request already has a different final response.", Status: 5}},
		{"reply", core.RequestFailure{Code: "REQUEST_WITHDRAWN", Message: "Request was withdrawn by its originator.", Status: 5}},
		{"result", core.RequestFailure{Code: "USAGE_ERROR", Message: "Request-ID prefixes require at least 8 hex characters.", Status: 1}},
		{"result", core.RequestFailure{Code: "USAGE_ERROR", Message: "Request-ID prefix is ambiguous: req_12345678-0000-4000-8000-000000000000, req_12345678-0001-4000-8000-000000000000", Status: 1}},
	} {
		t.Run(tc.command+"/"+tc.reject.Code, func(t *testing.T) {
			wrapped := fmt.Errorf("private storage context: %w", &tc.reject)
			service := responseFake{
				submit: func(core.SubmitResponse) (core.FinalResponse, error) { return core.FinalResponse{}, wrapped },
				result: func(string) (core.RequestID, core.ResponseLookup, error) { return "", core.ResponseLookup{}, wrapped },
			}
			args := []string{tc.command, "12345678", "--json"}
			if tc.command == "reply" {
				args = append(args, "--receipt", "v2_AAAAAAAAAAAAAAAAAAAAAA", "--message", "private body")
			}
			want := map[string]any{"error": map[string]any{"code": tc.reject.Code, "message": tc.reject.Message}}
			assertResponse(t, application{requests: service}, args, tc.reject.Status, want)
		})
	}
}

func TestUnmatchedResultPrefixKeepsRequestedID(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	const prefix = "12345678"
	service := responseFake{result: func(input string) (core.RequestID, core.ResponseLookup, error) {
		return core.RequestID(input), core.ResponseLookup{Status: core.ResponseUnavailable}, nil
	}}
	assertResponse(t, application{requests: service}, []string{"result", prefix, "--json"}, 3, map[string]any{
		"status": "unavailable", "requestId": prefix, "error": map[string]any{
			"code": "RESPONSE_NOT_AVAILABLE", "message": "Response for request '" + prefix + "' is not available.",
		},
	})
}

func TestReplyAndResultPostOpenStorageFailureMatchesNative(t *testing.T) {
	root := t.TempDir()
	t.Setenv(flavor.EnvHome, root)
	const id = "req_12345678-0000-4000-8000-000000000000"
	rejected := &core.RequestFailure{
		Code: "RESPONSE_STATE_INVALID", Message: "Final response cannot be accepted in the current request state.", Status: 1,
	}
	for _, command := range []struct{ name, effect string }{
		{"reply", "Nothing was stored; retrying the identical reply command is safe."},
		{"result", "No result was changed; retrying the identical command is safe."},
	} {
		for _, tc := range []struct {
			name, code, message string
			err                 error
		}{
			{"write denied", "STORAGE_NOT_WRITABLE",
				"TMT cannot write its data directory " + root + ". An agent sandbox may be blocking it: use the provider's escalation for the next authorized command. " + command.effect,
				fmt.Errorf("private transaction: %w", os.ErrPermission)},
			{"generic", "RESPONSE_ERROR", "Could not complete the response operation.", errors.New("private failure")},
			{"typed refusal", rejected.Code, rejected.Message, errors.Join(rejected, os.ErrPermission)},
		} {
			t.Run(command.name+"/"+tc.name, func(t *testing.T) {
				calls := 0
				service := responseFake{
					submit: func(core.SubmitResponse) (core.FinalResponse, error) {
						calls++
						return core.FinalResponse{}, tc.err
					},
					result: func(string) (core.RequestID, core.ResponseLookup, error) {
						calls++
						return "", core.ResponseLookup{}, tc.err
					},
				}
				args := []string{command.name, id, "--json"}
				if command.name == "reply" {
					args = append(args, "--receipt", "v2_AAAAAAAAAAAAAAAAAAAAAA", "--message", "private body")
				}
				assertResponse(t, application{requests: service}, args, 1, map[string]any{
					"error": map[string]any{"code": tc.code, "message": tc.message},
				})
				if calls != 1 {
					t.Fatalf("response service called %d times, want once", calls)
				}
			})
		}
	}
}

func TestResultUnexpectedServiceErrorIsRedacted(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	service := responseFake{result: func(string) (core.RequestID, core.ResponseLookup, error) {
		return "", core.ResponseLookup{}, errors.New("private endpoint data")
	}}
	assertResponse(t, application{requests: service}, []string{"result", "12345678", "--json"}, 1, map[string]any{
		"error": map[string]any{"code": "RESPONSE_ERROR", "message": "Could not complete the response operation."},
	})
}

func assertResponse(t *testing.T, app application, args []string, status int, want map[string]any) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if got := app.run(context.Background(), args, &stdout, &stderr); got != status || stderr.Len() != 0 {
		t.Fatalf("exit = %d, want %d, stdout = %q, stderr = %q", got, status, &stdout, &stderr)
	}
	var doc map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil || !reflect.DeepEqual(doc, want) {
		t.Fatalf("stdout = %q, want %+v, decode error = %v", &stdout, want, err)
	}
}

func TestCodexReplyDenialRejectsSpoofedEnvironment(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	t.Setenv("CODEX_SANDBOX", "seatbelt")
	t.Setenv("TMT_AGENT", "1")
	t.Setenv("CODEX_THREAD_ID", "dbe69285-6405-4f2b-a643-755b742f5a8e")
	service := responseFake{submit: func(core.SubmitResponse) (core.FinalResponse, error) { return core.FinalResponse{}, os.ErrPermission }}
	assertResponse(t, application{requests: service}, []string{"reply", "req_12345678-0000-4000-8000-000000000000", "--receipt", "v2_AAAAAAAAAAAAAAAAAAAAAA", "--message", "private", "--json"}, 1, map[string]any{
		"error": map[string]any{"code": "STORAGE_NOT_WRITABLE", "reason": "codex-sandbox",
			"message": "This Codex sandbox does not let commands write TMT data, so " + flavor.Binary + " reply cannot save.",
			"fix":     "Exit Codex and restart it with " + flavor.Binary + " run <name> codex."},
	})
}
