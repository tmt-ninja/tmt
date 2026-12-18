package install

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// A PR upgrade previews the candidate without its payload, then acquires
// the same candidate and hands it to its own installer under protocol 4
// (native upgrade/preview.rs prepare_product_with, upgrade.rs :419-468).
func TestNativePRUpgradePreviewsThenActivatesOneCandidate(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "core"))
	current := fixtureNativePRUpgradeCurrent(t)
	selection, err := release.SelectNativeUpgrade(current.State(), "pr42", "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name        string
		alphaSchema uint32
		optIn       bool
		credential  bool
		want        error
	}{
		{name: "current schema", alphaSchema: uint32(storage.SchemaVersion), credential: true},
		{name: "schema ahead refused", alphaSchema: uint32(storage.SchemaVersion) - 1, credential: true, want: release.ErrNativeSchemaAhead},
		{name: "schema ahead consented", alphaSchema: uint32(storage.SchemaVersion) - 1, optIn: true, credential: true},
		{name: "no credential", alphaSchema: uint32(storage.SchemaVersion), want: release.ErrNativePRAuthRequired},
	} {
		t.Run(test.name, func(t *testing.T) {
			world := fixtureNativePRResolverWorld(t, test.alphaSchema)
			var requests []string
			source := NativePRSource{
				Client: world.client(t, func(raw string) { requests = append(requests, raw) }),
				Lookup: fixtureNativePRLookup(t), Root: root,
				Now:   func() (uint64, error) { return world.catalog.PublishedAtMS + 1000, nil },
				alpha: world.readAlpha,
			}
			if !test.credential {
				source.Lookup = func(string) (string, bool) { return "", false }
			}
			prepared, err := PrepareNativePRUpgrade(t.Context(), source, current, selection, test.optIn)
			if test.want != nil {
				if !errors.Is(err, test.want) || prepared.Version != "" {
					t.Fatalf("preview = %+v, %v; want %v", prepared, err, test.want)
				}
				if !test.credential && len(requests) != 0 {
					t.Fatal("a refused credential reached the network")
				}
				return
			}
			if err != nil || prepared.Version != world.candidate.Version || prepared.ArchiveBytes != world.candidate.Archive.Bytes {
				t.Fatalf("preview = %+v, %v", prepared, err)
			}
			for _, raw := range requests {
				if raw == fixturePRPayloadBlob {
					t.Fatal("the preview downloaded the payload")
				}
			}
			var handed *nativePRHandoffEvidence
			activate := func(_ context.Context, _ ports.Process, env []string, installation NativeInstallation,
				evidence nativePRHandoffEvidence, payload nativePRPayload, _ func(release.NativeProgress),
			) (NativeActivation, error) {
				if installation.releaseID != current.releaseID || !bytes.Equal(payload.archive, world.archive) ||
					!bytes.Equal(payload.manifest, world.manifest) || len(env) != 1 {
					t.Fatal("the installer received another installation, payload or environment")
				}
				handed = &evidence
				return NativeActivation{Changed: true}, nil
			}
			result, err := activateNativePRUpgrade(t.Context(), nil, []string{"PATH=/private/bin"}, current, prepared, source, nil, activate)
			if err != nil || !result.Changed || handed == nil || handed.Actions == nil || !handed.ExplicitChannel ||
				handed.Transfer.Channel != "pr42" || handed.Transfer.Pin != "preserve" ||
				handed.Transfer.Version != world.candidate.Version || handed.Transfer.Target != world.candidate.Target ||
				handed.Transfer.ArchiveSHA256 != world.candidate.Archive.SHA256 ||
				handed.Transfer.ManifestSHA256 != world.candidate.DistManifest.SHA256 ||
				handed.Actions.Admission.SchemaAheadOptIn != test.optIn {
				t.Fatalf("activation = %+v, %v, evidence %+v", result, err, handed)
			}

			// A candidate that changes after its preview is refused before
			// the installer runs.
			stale := prepared
			stale.fingerprint = strings.Repeat("0", 64)
			_, err = activateNativePRUpgrade(t.Context(), nil, nil, current, stale, source, nil,
				func(context.Context, ports.Process, []string, NativeInstallation, nativePRHandoffEvidence, nativePRPayload, func(release.NativeProgress)) (NativeActivation, error) {
					t.Fatal("a changed candidate reached its installer")
					return NativeActivation{}, nil
				})
			if err == nil || err.Error() != "The release changed after the upgrade preview. Nothing was changed; rerun tmt upgrade." {
				t.Fatalf("drift = %v", err)
			}
		})
	}
}

func fixtureNativePRUpgradeCurrent(t *testing.T) NativeInstallation {
	t.Helper()
	world := fixtureNativePRResolverWorld(t, uint32(storage.SchemaVersion))
	state := release.NativeInstalledVersion{Version: "1.0.0-alpha.1", Channel: release.NativeAlpha}
	return NativeInstallation{
		releaseID: "12345678-1234-4234-8234-123456789abc",
		receipt: nativeInstallReceipt{Prefix: "/fixture/prefix", Version: state.Version, Channel: state.Channel,
			Target: world.candidate.Target},
		state: state,
	}
}

// A published release replacing a PR installation first passes the local
// schema check, then goes to its own installer under protocol 4 with its
// release provenance (native upgrade.rs :472-476, handoff.rs :499-505).
func TestNativePublishedReturnFromPRChecksLocalSchemaFirst(t *testing.T) {
	world := fixtureNativePRResolverWorld(t, uint32(storage.SchemaVersion))
	current := fixtureNativePRUpgradeCurrent(t)
	current.state = release.NativeInstalledVersion{Version: world.candidate.Version, Channel: "pr42"}
	selection, err := release.SelectNativeUpgrade(current.State(), release.NativeAlpha, "", false)
	if err != nil {
		t.Fatal(err)
	}
	evidence := release.NativeReleaseEvidence{Channel: release.NativeAlpha, Version: "1.2.3-alpha.8", Target: world.candidate.Target,
		ArchiveName: world.candidate.Archive.Name, ArchiveSHA256: world.candidate.Archive.SHA256,
		ManifestSHA256: nativePRDigest(world.manifest), ReleaseID: 71}
	schema := uint32(storage.SchemaVersion)
	for _, test := range []struct {
		name     string
		local    uint32
		manifest []byte
		want     error
	}{
		{name: "current schema", local: schema, manifest: world.manifest},
		{name: "local data ahead", local: schema + 1, manifest: world.manifest, want: release.ErrNativeSchemaDowngrade},
		{name: "no manifest schema", local: schema, manifest: []byte(`{"releases":[]}`), want: release.ErrNativeSchemaUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			var handed *nativePRHandoffEvidence
			result, err := activateNativePublishedReturn(t.Context(), nil, nil, current, selection, evidence,
				nativePRPayload{archive: world.archive, manifest: test.manifest},
				func(context.Context) (uint32, error) { return test.local, nil }, nil,
				func(_ context.Context, _ ports.Process, _ []string, _ NativeInstallation, e nativePRHandoffEvidence,
					payload nativePRPayload, _ func(release.NativeProgress),
				) (NativeActivation, error) {
					if !bytes.Equal(payload.archive, world.archive) {
						t.Fatal("the installer received another archive")
					}
					handed = &e
					return NativeActivation{Changed: true}, nil
				})
			if test.want != nil {
				if !errors.Is(err, test.want) || handed != nil {
					t.Fatalf("return = %v, installer reached %v; want %v", err, handed != nil, test.want)
				}
				return
			}
			if err != nil || !result.Changed || handed == nil || handed.Protocol != nativeMovedPRHandoffVersion ||
				handed.Actions != nil || handed.Release == nil || handed.Release.ReleaseID != 71 || !handed.ExplicitChannel ||
				handed.Transfer.Channel != release.NativeAlpha || handed.Transfer.ReleaseID != 71 || handed.Transfer.Pin != "preserve" {
				t.Fatalf("return = %+v, %v, evidence %+v", result, err, handed)
			}
		})
	}
}
