//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// installNativePRHandoff serves the candidate side once command wiring admits
// the protocol. The supplied Core root is resolved by that caller.
func installNativePRHandoff(ctx context.Context, root home.Root, input []byte, protocol uint32) (*NativeHandoffInstallation, error) {
	transfer, err := observeNativePRLocalTransfer(ctx, root, input, protocol)
	if err != nil {
		return nil, err
	}
	if err := release.CheckNativeGoExecutable(bytes.NewReader(transfer.artifact.files["tmt"])); err != nil {
		return nil, err
	}
	return activateNativePRTransfer(ctx, transfer, func(ctx context.Context) (uint32, error) {
		return storage.ReadApplicationSchema(ctx, root)
	})
}

func activateNativePRTransfer(ctx context.Context, transfer nativePRLocalTransfer,
	localSchema func(context.Context) (uint32, error),
) (*NativeHandoffInstallation, error) {
	evidence := transfer.evidence
	request := evidence.Transfer
	if !core.ValidUUID(request.ExpectedCurrent) {
		return nil, errors.New("Invalid expected current release UUID.")
	}
	identity := evidence.Actions.identity()
	if _, err := planNativePRVersion(nil, request.Version, request.Channel, request.Pin, nil, identity, true); err != nil {
		return nil, err
	}
	var source []byte
	var err error
	if evidence.Actions != nil {
		if err := evidence.Actions.validateHistorical(request); err != nil {
			return nil, err
		}
		source, err = encodeNativePRReceiptSource(*evidence.Actions)
	} else {
		source, err = nativePublishedReceiptSource(release.NativeReleaseEvidence{
			ReleaseID: evidence.Release.ReleaseID, ManifestSHA256: evidence.Release.ManifestSHA256,
		})
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	prefix := filepath.Clean(request.Prefix)
	if err := requireNativeDirectories(prefix); err != nil {
		return nil, err
	}
	result, err := activateNativeCLI(ctx, prefix, transfer.artifact, nativeCLIActivationPolicy{
		expected: request.ExpectedCurrent, legacy: evidence.Protocol == 2, source: source,
		channel: request.Channel, explicit: evidence.ExplicitChannel, actions: evidence.Actions != nil,
		plan: func(current *release.NativeInstalledVersion, receipt *nativeInstallReceipt) (release.NativeInstalledVersion, error) {
			before, err := receipt.prEvidence()
			if err != nil {
				return release.NativeInstalledVersion{}, err
			}
			return planNativePRVersion(current, request.Version, request.Channel, request.Pin,
				before.identity(), identity, evidence.ExplicitChannel)
		},
		admit: func(receipt *nativeInstallReceipt) error {
			return admitNativePRActivation(ctx, transfer, receipt, localSchema)
		},
	})
	if result.activeExecutable == "" {
		return nil, err
	}
	return &NativeHandoffInstallation{
		Executable: result.Executable, ActiveExecutable: result.activeExecutable,
		Version: result.Version, Changed: result.Changed,
	}, err
}

// Called only after successor and artifact checks, with the install locks held.
func admitNativePRActivation(ctx context.Context, transfer nativePRLocalTransfer, current *nativeInstallReceipt,
	localSchema func(context.Context) (uint32, error),
) error {
	actions := transfer.evidence.Actions
	if actions == nil && (current == nil || prNumber(current.Channel) == 0) {
		return nil
	}
	candidate, alpha, optIn := transfer.schema, transfer.schema, false
	if actions != nil {
		candidate, alpha = actions.Candidate.ApplicationSchema, actions.Admission.LatestAlpha.ApplicationSchema
		optIn = actions.Admission.SchemaAheadOptIn
	}
	local, err := localSchema(ctx)
	if err != nil {
		return errUnknownNativePRSchema
	}
	_, err = release.AdmitNativeCLISchemas(nativePRSchemaDomains(candidate.Databases), nativePRSchemaDomains(alpha.Databases),
		[]release.NativeDatabaseSchema{{Domain: "tmt-core-db", Version: &local}}, optIn)
	return err
}
