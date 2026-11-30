//go:build darwin || linux

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Ported from native tmt-cli talk_command/remote/tests.rs. Its peer-final
// acceptance assertions are TestReplyAcceptsARemotePeerFinalInBothFlavors.

const remoteBenID core.IdentityID = "11111111-1111-4111-8111-111111111111"

type remoteTalkSetup struct {
	root  home.Root
	dir   string
	store *storage.Storage
	app   application
}

func newRemoteTalkSetup(t *testing.T) *remoteTalkSetup {
	t.Helper()
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{ID: remoteBenID, Name: "Ben", CanonicalName: "ben", Lifetime: core.LifetimeSaved},
			uint64(wallClock{}.NowMs()))
	}); err != nil {
		t.Fatal(err)
	}
	return &remoteTalkSetup{root: root, dir: t.TempDir(), store: store,
		app: application{store: store, requests: storage.NewRequestService(store, wallClock{})}}
}

// remote writes a script standing in for tmt-remote: it records its stdin,
// then runs body.
func (s *remoteTalkSetup) remote(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(s.dir, "tmt-remote")
	_ = os.Remove(filepath.Join(s.dir, "stdin"))
	if err := os.WriteFile(path, fmt.Appendf(nil, "#!/bin/sh\ncat > %q\n%s\n", filepath.Join(s.dir, "stdin"), body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func (s *remoteTalkSetup) stdin(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.dir, "stdin"))
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	return value
}

func (s *remoteTalkSetup) send(t *testing.T, program, target string, expect *string, sender string) output.Report {
	t.Helper()
	return s.app.talkRemote(t.Context(), remoteTalkPlan{
		root: s.root, remote: "bob", target: target, expectName: expect, message: "hello across machines",
		sender: &sender, retention: 7, program: program, budget: 10 * time.Second,
	})
}

func (s *remoteTalkSetup) attempt(t *testing.T, id core.RequestID) core.RequestAttempt {
	t.Helper()
	var found *core.RequestAttempt
	if err := s.store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		found, err = tx.Requests().FindByID(id)
		return err
	}); err != nil || found == nil {
		t.Fatalf("attempt %s: %+v %v", id, found, err)
	}
	return *found
}

func remoteAnswer(state string) string {
	return fmt.Sprintf(`printf '%%s' '{"version":1,"state":"%s","remote":"bob","target":{"name":"reviewer"}}'`, state)
}

func reportJSON(t *testing.T, report output.Report) map[string]any {
	t.Helper()
	data, err := json.Marshal(report.JSON())
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestRemoteTalkSentHandsRemoteTheRequestReceipt(t *testing.T) {
	s := newRemoteTalkSetup(t)
	report, ok := s.send(t, s.remote(t, remoteAnswer("sent")), "reviewer", nil, "Ben").(remoteTalkReport)
	if !ok || report.Status != "sent" {
		t.Fatalf("report %+v", report)
	}
	id := report.RequestID
	attempt := s.attempt(t, id)
	if attempt.Status != core.AttemptSent || attempt.Originator.Kind != core.OriginatorExplicit {
		t.Fatalf("attempt %+v", attempt)
	}
	stdin := s.stdin(t)
	want := map[string]any{
		"version": 1.0, "remote": "bob", "requestId": strings.TrimPrefix(string(id), "req_"),
		"createdAtMs": float64(attempt.PreparedAtMs),
		"from":        map[string]any{"id": string(remoteBenID), "name": "Ben"},
		"target":      map[string]any{"name": "reviewer"}, "message": "hello across machines",
	}
	receipt, _ := stdin["reply"].(map[string]any)
	delete(stdin, "reply")
	if !reflect.DeepEqual(stdin, want) || receipt["requestId"] != string(id) {
		t.Fatalf("stdin %#v reply %#v", stdin, receipt)
	}
	// The receipt Remote holds is the request's own.
	if want := core.EncodeReceipt(id, attempt.AttemptID, attempt.Route); receipt["receipt"] != string(want) {
		t.Fatalf("receipt %v, want %s", receipt["receipt"], want)
	}
	if _, err := core.DecodeReceipt(core.Receipt(receipt["receipt"].(string)), id); err != nil {
		t.Fatal(err)
	}
	if got := reportJSON(t, report); !reflect.DeepEqual(got, map[string]any{
		"status": "sent", "requestId": string(id), "remote": "bob", "target": map[string]any{"name": "reviewer"},
	}) {
		t.Fatalf("json %#v", got)
	}
	var human bytes.Buffer
	if err := report.Human(&human); err != nil || !strings.Contains(human.String(),
		fmt.Sprintf("Sent request %s to reviewer on bob; it is in the peer's inbox", id)) {
		t.Fatalf("human %q %v", &human, err)
	}
}

func TestRemoteTalkHeldRequestIsQueued(t *testing.T) {
	s := newRemoteTalkSetup(t)
	report, ok := s.send(t, s.remote(t, remoteAnswer("held")), "reviewer", nil, "Ben").(remoteTalkReport)
	if !ok || report.Status != "queued" || s.attempt(t, report.RequestID).Status != core.AttemptQueued {
		t.Fatalf("report %+v", report)
	}
	var human bytes.Buffer
	if err := report.Human(&human); err != nil || !strings.Contains(human.String(),
		fmt.Sprintf("Queued request %s for reviewer on bob; it waits for the peer owner's approval", report.RequestID)) {
		t.Fatalf("human %q %v", &human, err)
	}
}

// CLI-18: the validated --expect-name pins the UUID target on the Remote route.
func TestRemoteTalkTargetNamedByUUIDIsPinnedWithItsExpectedName(t *testing.T) {
	s := newRemoteTalkSetup(t)
	id, name := "7f0c2f2e-2b1a-4c1e-9d2a-0a1b2c3d4e5f", "reviewer"
	report, ok := s.send(t, s.remote(t, remoteAnswer("sent")), id, &name, "Ben").(remoteTalkReport)
	if !ok || report.Target.ID == nil || *report.Target.ID != id {
		t.Fatalf("report %+v", report)
	}
	if got := s.stdin(t)["target"]; !reflect.DeepEqual(got, map[string]any{"id": id, "name": name}) {
		t.Fatalf("target %#v", got)
	}
	route := s.attempt(t, report.RequestID).Route.Remote
	if route == nil || route.TargetID == nil || string(*route.TargetID) != id || route.TargetName != name || route.SenderName != "Ben" {
		t.Fatalf("route %+v", route)
	}
	if got := reportJSON(t, report)["target"]; !reflect.DeepEqual(got, map[string]any{"name": name, "id": id}) {
		t.Fatalf("json target %#v", got)
	}
}

func TestRemoteTalkProvenUndeliveredFailsDefinitely(t *testing.T) {
	for _, tc := range []struct{ tag, body, code, message string }{
		{"refused", `printf '%s' '{"version":1,"state":"refused","remote":"bob","target":{"name":"reviewer"},"reason":"REMOTE_AGENT_NOT_FOUND"}'`,
			"REMOTE_REFUSED", "The peer refused the message; nothing was delivered. (REMOTE_AGENT_NOT_FOUND)"},
		{"unavailable", remoteAnswer("unavailable"), "REMOTE_UNAVAILABLE", "The peer is unavailable; nothing was delivered."},
		{"envelope", `printf '%s' '{"error":{"code":"REMOTE_CLOUD_MESSAGE_TOO_LARGE","message":"x"}}'; exit 1`,
			"REMOTE_CLOUD_MESSAGE_TOO_LARGE", "Remote refused to send the message; nothing was delivered."},
	} {
		s := newRemoteTalkSetup(t)
		failure, ok := s.send(t, s.remote(t, tc.body), "reviewer", nil, "Ben").(*output.Failure)
		if !ok || failure.Code != tc.code || failure.Message != tc.message || failure.Request == nil ||
			failure.Request.DeliveryState != "" || failure.Status != 1 {
			t.Fatalf("%s: %+v", tc.tag, failure)
		}
		if got := s.attempt(t, core.RequestID(failure.Request.RequestID)).Status; got != core.AttemptDefinitelyFailed {
			t.Fatalf("%s: status %s", tc.tag, got)
		}
	}
}

func TestRemoteTalkAnythingThatMayHaveSentIsUncertain(t *testing.T) {
	for _, tc := range []struct{ tag, body, message string }{
		{"unconfirmed", remoteAnswer("unconfirmed"), "The peer may have received the message."},
		{"silent", "exit 0", "Remote gave no valid answer; the message may have been sent."},
		{"crashed", "exit 9", "Remote exited without a valid answer; the message may have been sent."},
	} {
		s := newRemoteTalkSetup(t)
		failure, ok := s.send(t, s.remote(t, tc.body), "reviewer", nil, "Ben").(*output.Failure)
		if !ok || failure.Code != "REMOTE_UNCONFIRMED" || failure.Message != tc.message || failure.Request == nil ||
			failure.Request.DeliveryState != "uncertain" || !strings.HasPrefix(failure.Suggestion, "Do not resend.") {
			t.Fatalf("%s: %+v", tc.tag, failure)
		}
		if got := s.attempt(t, core.RequestID(failure.Request.RequestID)).Status; got != core.AttemptUncertain {
			t.Fatalf("%s: status %s", tc.tag, got)
		}
	}
}

func TestRemoteTalkUnknownSenderStopsBeforeAnythingIsStoredOrSent(t *testing.T) {
	s := newRemoteTalkSetup(t)
	failure, ok := s.send(t, s.remote(t, remoteAnswer("sent")), "reviewer", nil, "Nobody").(*output.Failure)
	if !ok || failure.Code != "NAME_NOT_FOUND" {
		t.Fatalf("failure %+v", failure)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "stdin")); !os.IsNotExist(err) {
		t.Fatalf("Remote was run: %v", err)
	}
	page, err := s.app.requests.ListX(t.Context(), core.XQuery{Identity: remoteBenID, Direction: core.XOutgoing})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("stored: %+v %v", page, err)
	}
}

func TestRemoteTalkNamesAndPeerAreBoundedBeforeAnythingIsStored(t *testing.T) {
	empty := ""
	for _, tc := range []struct {
		remote, target string
		expect         *string
	}{
		{"", "reviewer", nil},
		{strings.Repeat("r", 65), "reviewer", nil},
		{"bob", "", nil},
		{"bob", strings.Repeat("n", 129), nil},
		{"bob", "with\ncontrol", nil},
		{"bob", "7f0c2f2e-2b1a-4c1e-9d2a-0a1b2c3d4e5f", &empty},
	} {
		failure := validateRemoteTalk(&remoteTalkPlan{remote: tc.remote, target: tc.target, expectName: tc.expect, message: "hi"})
		if failure == nil || failure.Code != "REMOTE_TARGET_INVALID" {
			t.Fatalf("%q %q: %+v", tc.remote, tc.target, failure)
		}
	}
	if failure := validateRemoteTalk(&remoteTalkPlan{remote: "bob", target: "reviewer", message: "hi"}); failure != nil {
		t.Fatal(failure)
	}
}

// Contract remote-message-v1: a missing or incompatible Remote refuses with
// REMOTE_UNAVAILABLE before anything is stored, and Core never probes it.
func TestRemoteTalkWithoutAnInstalledRemoteStoresNothing(t *testing.T) {
	s := newRemoteTalkSetup(t)
	root := s.root
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv(flavor.EnvHome, root.Dir)
	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "probed")
	t.Setenv("PATH", bin)
	run := func() map[string]any {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if got := Main([]string{"talk", "reviewer", "hello", "--remote", "bob", "--identity", "Ben", "--json"}, &stdout, &stderr); got != 1 {
			t.Fatalf("exit %d stdout %q stderr %q", got, &stdout, &stderr)
		}
		var value map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
			t.Fatalf("%q: %v", &stdout, err)
		}
		return value
	}
	want := map[string]any{"error": map[string]any{
		"code":       "REMOTE_UNAVAILABLE",
		"message":    "Remote is not installed or does not support this message protocol; no message was sent.",
		"suggestion": "Install or upgrade Remote with TMT's extension install and upgrade commands, then run the command again.",
	}}
	if got := run(); !reflect.DeepEqual(got, want) {
		t.Fatalf("no command: %#v", got)
	}
	// A tmt-remote on PATH without a managed installation declaring protocol 1.
	if err := os.WriteFile(filepath.Join(bin, "tmt-remote"), fmt.Appendf(nil, "#!/bin/sh\ntouch %q\n", marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := run(); !reflect.DeepEqual(got, want) {
		t.Fatalf("unmanaged command: %#v", got)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("Remote was probed: %v", err)
	}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	page, err := storage.NewRequestService(store, wallClock{}).ListX(t.Context(), core.XQuery{Identity: remoteBenID, Direction: core.XOutgoing})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("stored %+v %v", page, err)
	}
}

// GO1-04: Remote forwards a peer's final with the request's own receipt
// (contracts/remote-message-v1.md: tmt reply <requestId> --receipt <receipt>
// --stdin). Both flavors accept it exactly once into the remote attempt.
func TestReplyAcceptsARemotePeerFinalInBothFlavors(t *testing.T) {
	ctx := t.Context()
	world := t.TempDir()
	launcher := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	for _, tc := range []struct{ flavor, executable, rootKey string }{
		{"go", launcher, flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		if tc.executable == "" || (tc.flavor == "native" && !flavor.NativeCompatible) {
			continue
		}
		t.Run(tc.flavor, func(t *testing.T) {
			s := newRemoteTalkSetup(t)
			report, ok := s.send(t, s.remote(t, remoteAnswer("sent")), "reviewer", nil, "Ben").(remoteTalkReport)
			if !ok {
				t.Fatalf("remote send %+v", report)
			}
			receipt, _ := s.stdin(t)["reply"].(map[string]any)["receipt"].(string)
			if err := s.store.Close(); err != nil {
				t.Fatal(err)
			}
			private := filepath.Join(world, tc.flavor)
			if err := os.MkdirAll(filepath.Join(private, "home"), 0700); err != nil {
				t.Fatal(err)
			}
			reply := func(body string) ([]byte, int) {
				t.Helper()
				cmd := exec.CommandContext(ctx, tc.executable, "reply", string(report.RequestID), "--receipt", receipt, "--stdin", "--json")
				cmd.Dir, cmd.Stdin = private, strings.NewReader(body)
				cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(private, "home"), tc.rootKey+"="+s.root.Dir,
					"XDG_CONFIG_HOME="+filepath.Join(private, "config"), "PATH="+clitest.ToolPath)
				out, err := clitest.Output(cmd)
				var exit *exec.ExitError
				if errors.As(err, &exit) {
					return out, exit.ExitCode()
				} else if err != nil {
					t.Fatal(err)
				}
				return out, 0
			}
			if out, status := reply("peer answer"); status != 0 || !strings.Contains(string(out), `"requestId":"`+string(report.RequestID)+`"`) {
				t.Fatalf("reply %d: %s", status, out)
			}
			if out, status := reply("peer answer"); status != 0 {
				t.Fatalf("identical retry %d: %s", status, out)
			}
			if out, status := reply("another answer"); status != 5 || !strings.Contains(string(out), `"code":"RESPONSE_CONFLICT"`) {
				t.Fatalf("conflicting retry %d: %s", status, out)
			}
			store, err := storage.Open(ctx, s.root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			result, err := storage.NewRequestService(store, wallClock{}).Result(ctx, report.RequestID)
			if err != nil || result.Status != core.ResponseAvailable || result.Final == nil || result.Final.Body != "peer answer" ||
				result.Final.Route.Kind != core.RequestRouteRemote {
				t.Fatalf("stored final %+v: %v", result, err)
			}
		})
	}
}
