package install

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// NativePRSource is one invocation's PR acquisition: the HTTPS client, the
// environment its credential comes from, the Core root whose schema is local
// evidence and the admission clock, the wall clock when nil.
type NativePRSource struct {
	Client *http.Client
	Lookup home.Env
	Root   home.Root
	Now    func() (uint64, error)
	// alpha is set only by this package's tests: every other source reads the
	// signed latest alpha through release.
	alpha func(context.Context, string) (release.NativeAlphaManifest, error)
}

func (s NativePRSource) clock() func() (uint64, error) {
	if s.Now != nil {
		return s.Now
	}
	return func() (uint64, error) {
		now := time.Now().UnixMilli()
		if now < 0 {
			return 0, errors.New("system time is before the Unix epoch")
		}
		return uint64(now), nil
	}
}

// NativePRUpgrade is a PR candidate admitted for an upgrade preview. It holds
// no payload and confers no authority to publish.
type NativePRUpgrade struct {
	Version      string
	ArchiveBytes uint64
	// CoreSchema is the candidate's verified Core application schema.
	CoreSchema uint32

	request     nativePRResolveRequest
	selection   release.NativeUpgradeSelection
	fingerprint string
}

// nativePRDeadline is native's per-stage PR resolution budget
// (upgrade/preview.rs :151, upgrade.rs :214).
const nativePRDeadline = time.Minute

// PrepareNativePRUpgrade resolves the selected PR candidate without its
// payload and checks it against the installed version policy (native
// upgrade/preview.rs prepare_product_with :132-215).
func PrepareNativePRUpgrade(ctx context.Context, source NativePRSource, current NativeInstallation,
	selection release.NativeUpgradeSelection, optIn bool,
) (NativePRUpgrade, error) {
	pr := prNumber(selection.Channel)
	if pr == 0 {
		return NativePRUpgrade{}, errors.New("PR channel required.")
	}
	request := nativePRResolveRequest{root: source.Root, pr: pr, target: current.Target(), exact: selection.Exact,
		optIn: optIn, deadline: time.Now().Add(nativePRDeadline)}
	resolved, err := resolveNativePR(ctx, request, source)
	if err != nil {
		return NativePRUpgrade{}, err
	}
	candidate := resolved.provenance.Candidate
	if err := planNativePRUpgrade(current, selection, resolved); err != nil {
		return NativePRUpgrade{}, err
	}
	return NativePRUpgrade{
		Version: candidate.Version, ArchiveBytes: candidate.Archive.Bytes, CoreSchema: candidate.ApplicationSchema.Databases[0].Version,
		request: request, selection: selection, fingerprint: resolved.fingerprint,
	}, nil
}

func planNativePRUpgrade(current NativeInstallation, selection release.NativeUpgradeSelection, resolved nativePRResolvedAdmission) error {
	before, err := current.receipt.prEvidence()
	if err != nil {
		return err
	}
	state := current.State()
	_, err = planNativePRVersion(&state, resolved.provenance.Candidate.Version, selection.Channel, selection.Pin(),
		before.identity(), resolved.provenance.identity(), selection.Explicit())
	return err
}

// ActivateNativePRUpgrade acquires the previewed candidate and delegates it to
// its own installer. A candidate that changed since the preview is refused
// (native upgrade.rs :444-449).
func ActivateNativePRUpgrade(ctx context.Context, runner ports.Process, env []string, current NativeInstallation,
	prepared NativePRUpgrade, source NativePRSource, observe func(release.NativeProgress),
) (NativeActivation, error) {
	return activateNativePRUpgrade(ctx, runner, env, current, prepared, source, observe, activateNativePRHandoffParent)
}

type nativePRParentActivation func(context.Context, ports.Process, []string, NativeInstallation,
	nativePRHandoffEvidence, nativePRPayload, func(release.NativeProgress)) (NativeActivation, error)

func activateNativePRUpgrade(ctx context.Context, runner ports.Process, env []string, current NativeInstallation,
	prepared NativePRUpgrade, source NativePRSource, observe func(release.NativeProgress), activate nativePRParentActivation,
) (NativeActivation, error) {
	request := prepared.request
	request.apply, request.deadline = true, time.Now().Add(nativePRDeadline)
	if observe != nil {
		observe(release.NativeProgress{Kind: "selected", Version: prepared.Version, ArchiveBytes: prepared.ArchiveBytes})
	}
	resolved, err := resolveNativePR(ctx, request, source)
	if err != nil {
		return NativeActivation{}, err
	}
	if resolved.fingerprint != prepared.fingerprint {
		return NativeActivation{}, errors.New("The release changed after the upgrade preview. Nothing was changed; rerun tmt upgrade.")
	}
	if err := planNativePRUpgrade(current, prepared.selection, resolved); err != nil {
		return NativeActivation{}, err
	}
	if observe != nil {
		total := prepared.ArchiveBytes
		observe(release.NativeProgress{Kind: "download", ReceivedBytes: total, TotalBytes: &total})
		observe(release.NativeProgress{Kind: "downloaded"})
	}
	candidate := resolved.provenance.Candidate
	evidence := nativePRHandoffEvidence{
		Protocol: nativeMovedPRHandoffVersion, ExplicitChannel: prepared.selection.Explicit(), Actions: &resolved.provenance,
		Transfer: nativeHandoffRequest{
			Target: candidate.Target, Version: candidate.Version, Channel: prepared.selection.Channel, Pin: prepared.selection.Pin(),
			ArchiveSHA256: candidate.Archive.SHA256, ManifestSHA256: candidate.DistManifest.SHA256,
		},
	}
	return activate(ctx, runner, env, current, evidence, resolved.payload, observe)
}

// activateNativePublishedReturn delegates a published release that replaces a
// PR installation. Native checks its schema against local data first, with no
// consent, then uses the PR installer protocol (upgrade.rs :472-476,
// handoff.rs :499-505).
func activateNativePublishedReturn(ctx context.Context, runner ports.Process, env []string, current NativeInstallation,
	selection release.NativeUpgradeSelection, evidence release.NativeReleaseEvidence, payload nativePRPayload,
	local func(context.Context) (uint32, error), observe func(release.NativeProgress), activate nativePRParentActivation,
) (NativeActivation, error) {
	schema, err := readNativePRManifestSchema(payload.manifest)
	if err != nil {
		return NativeActivation{}, err
	}
	if err := schema.validate("cli", schema.SourceSHA); err != nil {
		return NativeActivation{}, err
	}
	version, err := local(ctx)
	if err != nil {
		return NativeActivation{}, errUnknownNativePRSchema
	}
	domains := nativePRSchemaDomains(schema.Databases)
	if _, err := release.AdmitNativeCLISchemas(domains, domains,
		[]release.NativeDatabaseSchema{{Domain: "tmt-core-db", Version: &version}}, false); err != nil {
		return NativeActivation{}, err
	}
	handoff := nativePRHandoffEvidence{
		Protocol: nativeMovedPRHandoffVersion, ExplicitChannel: selection.Explicit(),
		Release: &nativePRReleaseEvidence{ReleaseID: evidence.ReleaseID, ManifestSHA256: evidence.ManifestSHA256},
		Transfer: nativeHandoffRequest{
			Target: evidence.Target, Version: evidence.Version, Channel: evidence.Channel, Pin: selection.Pin(),
			ArchiveSHA256: evidence.ArchiveSHA256, ManifestSHA256: evidence.ManifestSHA256, ReleaseID: evidence.ReleaseID,
		},
	}
	return activate(ctx, runner, env, current, handoff, payload, observe)
}
