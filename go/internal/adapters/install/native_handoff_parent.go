package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var ErrNativeHandoffUnsupported = errors.New("This release needs a newer installer: rerun install.sh with: curl -fsSL https://github.com/tmt-ninja/tmt/releases/latest/download/install.sh | sh")

var errNativeHandoffReport = errors.New("Invalid candidate installer report; inspect the active installation before retrying.")

// nativeHandoffReportMismatch is a well-formed candidate report that names
// another installation: native handoff.rs validate_report's two texts. It is
// still an invalid report to callers that ask errors.Is.
type nativeHandoffReportMismatch string

const (
	nativeHandoffReportPath  nativeHandoffReportMismatch = "Invalid candidate installation path."
	nativeHandoffReportOther nativeHandoffReportMismatch = "Candidate installation report does not match the selected release."
	// Exit 0 with neither a report nor an error (handoff.rs :699-701).
	nativeHandoffReportOmitted nativeHandoffReportMismatch = "Candidate installer omitted its installation report."
)

func (e nativeHandoffReportMismatch) Error() string        { return string(e) }
func (e nativeHandoffReportMismatch) Is(target error) bool { return target == errNativeHandoffReport }

// ActivateNativeHandoff gives one staged, verified candidate the publication
// request. The parent holds no installation lock and never retries a child.
func ActivateNativeHandoff(ctx context.Context, runner ports.Process, env []string, root home.Root, current NativeInstallation,
	selection release.NativeUpgradeSelection, candidate release.NativeCandidate, observe func(release.NativeProgress)) (result NativeActivation, err error) {
	if flavor.Trial {
		return NativeActivation{}, ErrTrialInstallation
	}
	if !flavor.NativeCompatible {
		return NativeActivation{}, ErrNativeHandoffUnsupported
	}
	evidence, files := candidate.VerifiedPayload()
	next, err := selection.Plan(current.State(), evidence.Version)
	if err != nil {
		return NativeActivation{}, err
	}
	if selection.SkippedPinned || next.Version != evidence.Version {
		return NativeActivation{ActiveExecutable: current.Executable(), State: current.State()}, nil
	}
	if err := ctx.Err(); err != nil {
		return NativeActivation{}, err
	}
	archive, manifest := candidate.TransferFiles()
	if len(archive) == 0 || len(manifest) == 0 || len(files["tmt"]) == 0 ||
		evidence.ArchiveName != "tmt-cli-"+current.Target()+".tar.gz" || evidence.Target != current.Target() {
		return NativeActivation{}, errors.New("Installer handoff requires the verified original archive and manifest.")
	}
	if current.State().Channel.IsPR() {
		return activateNativePublishedReturn(ctx, runner, env, current, selection, evidence,
			nativePRPayload{archive: archive, manifest: manifest}, func(ctx context.Context) (uint32, error) {
				return storage.ReadApplicationSchema(ctx, root)
			}, observe, activateNativePRHandoffParent)
	}
	staging, err := os.MkdirTemp("", "tmt-upgrade-")
	if err != nil {
		return NativeActivation{}, err
	}
	defer func() { err = nativeStagingCleanup(err, os.RemoveAll(staging)) }()
	dir, err := filepath.EvalSymlinks(staging)
	if err != nil {
		return NativeActivation{}, err
	}
	pin := "preserve"
	if selection.Exact != "" {
		pin = "pin"
	} else if current.State().PinnedVersion != "" && next.PinnedVersion == "" {
		pin = "clear"
	}
	request := nativeHandoffRequest{
		Protocol: NativeHandoffVersion, Archive: filepath.Join(dir, evidence.ArchiveName),
		Manifest: filepath.Join(dir, "dist-manifest.json"), Prefix: current.receipt.Prefix,
		Target: evidence.Target, Version: evidence.Version, Channel: evidence.Channel, Pin: pin,
		ArchiveSHA256: evidence.ArchiveSHA256, ManifestSHA256: evidence.ManifestSHA256,
		ExpectedCurrent: current.releaseID, ReleaseID: evidence.ReleaseID,
	}
	if err := stageNativeHandoff(dir, files, candidate.ExecutableFiles(), archive, manifest, request); err != nil {
		return NativeActivation{}, err
	}
	return runNativeHandoffParent(ctx, runner, nativeHandoffEnv(env), dir, current, next, request, observe)
}

// nativeStagingCleanup is native handoff.rs :704-730: a staging directory
// that cannot be removed is reported after the installation's own outcome.
func nativeStagingCleanup(outcome, cleanup error) error {
	switch {
	case cleanup == nil:
		return outcome
	case outcome == nil:
		return fmt.Errorf("Native installation completed, but owned staging cleanup failed: %w", cleanup)
	}
	return fmt.Errorf("%w; owned staging cleanup failed: %w", outcome, cleanup)
}

// stageNativeHandoff writes the candidate with native's modes: 0700 for the
// files the archive marks executable, 0600 for the rest.
func stageNativeHandoff(dir string, files map[string][]byte, executable map[string]bool, archive, manifest []byte, request nativeHandoffRequest) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Mkdir("candidate", 0700); err != nil {
		return err
	}
	for name, body := range files {
		mode := os.FileMode(0600)
		if executable[name] {
			mode = 0700
		}
		if err := writeStagedNativeFile(root, filepath.Join("candidate", name), body, mode); err != nil {
			return err
		}
	}
	if err := writeStagedNativeFile(root, filepath.Base(request.Archive), archive, 0600); err != nil {
		return err
	}
	return writeStagedNativeFile(root, filepath.Base(request.Manifest), manifest, 0600)
}

func nativeHandoffEnv(env []string) []string {
	result := make([]string, 0, len(env))
	for _, value := range env {
		key, _, _ := strings.Cut(value, "=")
		if key != "GH_TOKEN" && key != "GITHUB_TOKEN" {
			result = append(result, value)
		}
	}
	return result
}

func runNativeHandoffParent(ctx context.Context, runner ports.Process, env []string, dir string, current NativeInstallation,
	next release.NativeInstalledVersion, request nativeHandoffRequest, observe func(release.NativeProgress)) (NativeActivation, error) {
	var confirm func() error
	if current.RequiresLayoutMove() {
		confirm = current.ConfirmActive
	}
	return runNativeHandoffProcess(ctx, runner, env, dir, current, next, NativeHandoffVersion, NativeHandoffLimit,
		func() ([]byte, error) { return output.Marshal(request) }, confirm, observe)
}

func runNativeHandoffProcess(ctx context.Context, runner ports.Process, env []string, dir string, current NativeInstallation,
	next release.NativeInstalledVersion, protocol, limit int, encode func() ([]byte, error), confirm func() error,
	observe func(release.NativeProgress),
) (NativeActivation, error) {
	if err := ctx.Err(); err != nil {
		return NativeActivation{}, err
	}
	args := []string{"__native-install", "--handoff-version", strconv.Itoa(protocol)}
	spec := ports.ProcessSpec{
		Path: filepath.Join(dir, "candidate", "tmt"), Args: append(slices.Clone(args), "--probe", "--json"),
		Env: env, Timeout: 30 * time.Second, MaxOut: limit,
	}
	probeStarted := time.Now()
	probe, err := runner.Run(ctx, spec)
	if ctx.Err() != nil {
		return NativeActivation{}, ctx.Err()
	}
	strict := protocol == nativeMovedPRHandoffVersion
	if strict && len(probe.Stdout) > limit {
		probe.Truncated = true
	}
	if refusal := nativeProbeRefusal(probe, err, time.Since(probeStarted), spec.Timeout, protocol, strict); refusal != nil {
		return NativeActivation{}, refusal
	}
	input, err := encode()
	if err != nil {
		return NativeActivation{}, err
	}
	if len(input) > limit {
		return NativeActivation{}, errors.New("Installer handoff exceeds its bound.")
	}
	if observe != nil {
		observe(release.NativeProgress{Kind: "activating"})
	}
	if err := ctx.Err(); err != nil {
		return NativeActivation{}, err
	}
	if confirm != nil {
		if err := confirm(); err != nil {
			return NativeActivation{}, err
		}
	}
	if protocol == nativeMovedPRHandoffVersion && ctx.Err() != nil {
		return NativeActivation{}, ctx.Err()
	}
	spec.Args, spec.Stdin, spec.Timeout = append(args, "--json"), input, 60*time.Second
	// After transfer starts the bounded child owns the transaction. A parent
	// interrupt is reported after it settles, from the result it actually gave.
	out, err := runner.Run(context.WithoutCancel(ctx), spec)
	if err != nil || out.Truncated || out.ExitCode != 0 && out.ExitCode != 1 {
		return NativeActivation{}, errors.New("Candidate installer did not return a completed report; inspect the active installation before retrying.")
	}
	decode := decodeNativeHandoffActivation
	if protocol == nativeMovedPRHandoffVersion {
		decode = decodeNativePRParentActivation
	}
	activation, err := decode(out, current, next)
	if activation.ActiveExecutable != "" && observe != nil {
		observe(release.NativeProgress{Kind: "activated"})
	}
	return activation, err
}

func decodeNativeHandoffActivation(out ports.Bounded, current NativeInstallation, next release.NativeInstalledVersion) (NativeActivation, error) {
	return decodeNativeHandoffActivationProtocol(out, current, next, NativeHandoffVersion)
}

func decodeNativeHandoffActivationProtocol(out ports.Bounded, current NativeInstallation, next release.NativeInstalledVersion, version uint32) (NativeActivation, error) {
	var fields map[string]json.RawMessage
	var protocol uint32
	var message *string
	if len(out.Stderr) != 0 || json.Unmarshal(out.Stdout, &fields) != nil || len(fields) != 3 ||
		json.Unmarshal(fields["protocol"], &protocol) != nil || protocol != version ||
		json.Unmarshal(fields["error"], &message) != nil || (out.ExitCode == 1) != (message != nil) {
		return NativeActivation{}, errNativeHandoffReport
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(fields["installation"], &result) != nil {
		return NativeActivation{}, errNativeHandoffReport
	}
	if result == nil {
		if message == nil {
			return NativeActivation{}, nativeHandoffReportOmitted
		}
		return NativeActivation{}, errors.New(*message)
	}
	activation, err := validateNativeHandoffActivation(result, current, next)
	if err != nil {
		return NativeActivation{}, err
	}
	if message != nil {
		return activation, errors.New(*message)
	}
	return activation, nil
}

func validateNativeHandoffActivation(fields map[string]json.RawMessage, current NativeInstallation,
	next release.NativeInstalledVersion) (NativeActivation, error) {
	var launcher, active, version *string
	var changed *bool
	if len(fields) != 4 ||
		json.Unmarshal(fields["executable"], &launcher) != nil || launcher == nil ||
		json.Unmarshal(fields["active_executable"], &active) != nil || active == nil ||
		json.Unmarshal(fields["version"], &version) != nil || version == nil ||
		json.Unmarshal(fields["changed"], &changed) != nil || changed == nil {
		return NativeActivation{}, errNativeHandoffReport
	}
	// Native validate_report (handoff.rs :748-776), in its order: an active
	// path without a parent, then a report for another version, launcher or
	// release directory.
	// Rust's Path has no parent for the empty path and for any spelling of the
	// root ("/", "//", "/.").
	if *active == "" || filepath.Clean(*active) == "/" {
		return NativeActivation{}, nativeHandoffReportPath
	}
	// Go-only, before native's texts: Rust reads "<release>/tmt/" as the same
	// path, so native accepts spellings this refuses; they keep Go's own text.
	if filepath.Clean(*active) != *active {
		return NativeActivation{}, errNativeHandoffReport
	}
	parent := filepath.Dir(*active)
	if *version != next.Version || *launcher != current.Launcher() || filepath.Base(*active) != flavor.Binary ||
		filepath.Dir(parent) != filepath.Join(current.activationRoot(), "releases") || !core.ValidUUID(filepath.Base(parent)) {
		return NativeActivation{}, nativeHandoffReportOther
	}
	if *changed == (*active == current.Executable()) || current.RequiresLayoutMove() && !*changed {
		return NativeActivation{}, errNativeHandoffReport
	}
	return NativeActivation{ActiveExecutable: *active, State: next, Changed: *changed}, nil
}
