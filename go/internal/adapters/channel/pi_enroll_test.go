//go:build darwin || linux

package channel

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// The embedded extension is native drivers/pi/channel-extension.mjs, byte for byte.
func TestPiChannelExtensionIsTheNativeFile(t *testing.T) {
	native, err := os.ReadFile("../../../../rust/crates/tmt-adapters/src/drivers/pi/channel-extension.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(native, piChannelExtension) {
		t.Fatal("pi-channel-extension.mjs differs from the native channel-extension.mjs")
	}
}

// Native PiChannel preflight: the socket path must fit and Pi must report exactly 1.6.1.
func TestPiPreflightRequiresTheSupportedVersion(t *testing.T) {
	command := ports.ProcessSpec{Path: "/fixtures/pi", Env: []string{"HOME=" + t.TempDir()}}
	version := "1.6.1"
	runner := testRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if spec.Path != command.Path || !slices.Equal(spec.Args, []string{"--version"}) {
			t.Fatalf("unexpected version probe %+v", spec)
		}
		return ports.Bounded{Stdout: []byte(version + "\n")}, nil
	})
	root := home.Root{Dir: "/tmp/short"}
	if err := PreflightPi(t.Context(), runner, root, command); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"1.6.0", "1.6.2", "1.5.2", "1.6.1 extra"} {
		version = other
		if err := PreflightPi(t.Context(), runner, root, command); !errors.Is(err, ErrProviderVersion) {
			t.Fatalf("%q preflight = %v", other, err)
		}
	}
	long := home.Root{Dir: "/tmp/" + strings.Repeat("x", 80)}
	if err := PreflightPi(t.Context(), runner, long, command); !errors.Is(err, ErrPathTooLong) {
		t.Fatalf("long path preflight = %v", err)
	}
}

// Native PiChannel enroll over acquire_lease on channels/pi.
func TestPiLeaseInstallsTheExtensionAndCarriesTheChannelEnvironment(t *testing.T) {
	ctx := t.Context()
	claude := fixtureEnrollment(t)
	in := PiEnrollment{Root: claude.Root, Identity: claude.Identity, Binding: claude.Binding, Probe: claude.Probe,
		LaunchOwner: claude.LaunchOwner, Command: claude.Command, ResumeSession: "resume-session"}
	runner := testRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		return ports.Bounded{Stdout: []byte("Sat Jan  1 00:00:00 2000 S\n")}, nil
	})
	lease, err := EnrollPi(ctx, runner, in)
	if err != nil {
		t.Fatal(err)
	}
	directory := piChannelDirectory(in.Root)
	for _, path := range []string{filepath.Dir(directory), directory} {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			t.Fatalf("%s is not owner-only: %+v %v", path, info, err)
		}
	}
	extension := filepath.Join(directory, "channel-v1.mjs")
	data, err := os.ReadFile(extension)
	if info, statErr := os.Lstat(extension); err != nil || statErr != nil || info.Mode().Perm() != 0600 || !bytes.Equal(data, piChannelExtension) {
		t.Fatalf("extension not installed privately: %v %v", err, statErr)
	}
	record, err := readPiRecord(directory, testBinding)
	if err != nil || record == nil || record.IdentityID != testIdentity || record.LaunchOwner != storedProcess(in.LaunchOwner) ||
		record.Foreground != nil || record.Claude != nil || record.Pane == nil || *record.Pane != recordedPane(in.Binding) {
		t.Fatalf("pending Pi enrollment = %+v, %v", record, err)
	}
	command := lease.Command()
	wantEnv := append(slices.Clone(in.Command.Env),
		"TMT_PI_CHANNEL_SOCKET="+filepath.Join(directory, testBinding+".sock"),
		"TMT_PI_CHANNEL_GENERATION="+record.Generation,
		"TMT_PI_CHANNEL_RESUME=resume-session")
	wantArgs := append(slices.Clone(in.Command.Args), "--extension", extension)
	if command.Path != in.Command.Path || !slices.Equal(command.Env, wantEnv) || !slices.Equal(command.Args, wantArgs) {
		t.Fatalf("Pi command = %+v", command)
	}
	child := core.ProcessIncarnation{PID: 8765, StartIdentity: testStart}
	if err := lease.ForegroundStarted(ctx, child); err != nil {
		t.Fatal(err)
	}
	if now, err := readPiRecord(directory, testBinding); err != nil || now.Foreground == nil || *now.Foreground != storedProcess(child) {
		t.Fatalf("foreground = %+v, %v", now, err)
	}
	// A tampered extension is replaced on the next enrollment.
	if err := os.WriteFile(extension, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	differentOwner := in
	differentOwner.LaunchOwner.PID++
	if _, err := EnrollPi(ctx, runner, differentOwner); !errors.Is(err, ErrOccupied) {
		t.Fatalf("enrollment over a live launch = %v", err)
	}
	replacement, err := EnrollPi(ctx, runner, in)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(extension); !bytes.Equal(data, piChannelExtension) {
		t.Fatal("tampered extension was not replaced")
	}
	if err := lease.Withdraw(ctx); !errors.Is(err, ErrOccupied) {
		t.Fatalf("stale withdrawal = %v", err)
	}
	if err := replacement.Withdraw(ctx); err != nil {
		t.Fatal(err)
	}
	if record, err := readPiRecord(directory, testBinding); err != nil || record != nil {
		t.Fatalf("withdrawal left %+v, %v", record, err)
	}
	// The Claude directory holds no Pi record.
	if _, err := os.Lstat(filepath.Join(filepath.Dir(directory), testBinding+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Pi enrollment wrote a Claude record: %v", err)
	}
}

// Native PiChannel inspect and recover are ClaudeChannel's on channels/pi:
// the same report and exact-generation removal, with Pi's paths and driver.
func TestPiRecoveryRemovesOnlyTheNamedPiEnrollmentAndSocket(t *testing.T) {
	in := fixtureEnrollment(t)
	dir, err := openPiDir(in.Root, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dir.close)
	pane := recordedPane(in.Binding)
	record := claudeRecord{Version: 1, BindingID: testBinding, IdentityID: testIdentity, Generation: launchGeneration(),
		LaunchOwner: storedProcess(in.LaunchOwner), Pane: &pane}
	if err := dir.writeClaude(record); err != nil {
		t.Fatal(err)
	}
	directory := piChannelDirectory(in.Root)
	socket := filepath.Join(directory, testBinding+".sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	runner := reusedProcess()
	reports, err := InspectEnrollments(t.Context(), runner, in.Root, testBinding)
	if err != nil || len(reports) != 1 {
		t.Fatalf("inspect = %+v, %v", reports, err)
	}
	report := reports[0]
	wantRecord := filepath.Join(directory, testBinding+".json")
	if report.Driver != "pi" || report.Record != wantRecord || report.State != EnrollmentUnconfirmed || report.Recover == nil ||
		!slices.Equal(report.Removes, []string{wantRecord, socket}) {
		t.Fatalf("Pi report = %+v", report)
	}
	if _, err := RecoverEnrollment(t.Context(), runner, in.Root, testBinding, otherBinding); !errors.Is(err, ErrEnrollmentChanged) {
		t.Fatalf("wrong generation recovered: %v", err)
	}
	result, err := RecoverEnrollment(t.Context(), runner, in.Root, testBinding, record.Generation)
	if err != nil || !result.Recovered || result.Driver != "pi" || !slices.Equal(result.Removed, report.Removes) {
		t.Fatalf("recovery = %+v, %v", result, err)
	}
	for _, path := range []string{wantRecord, socket} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s survived recovery: %v", path, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(directory, lockName)); err != nil {
		t.Fatalf("recovery removed the Pi lock: %v", err)
	}
	if reports, err := InspectEnrollments(t.Context(), runner, in.Root, testBinding); err != nil || len(reports) != 0 {
		t.Fatalf("after recovery = %+v, %v", reports, err)
	}
}
