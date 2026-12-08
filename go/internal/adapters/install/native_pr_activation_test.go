//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestNativePRLockedTransferMatchesNative(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install, upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(world, "fixture-tmt")
	buildNativeManagedFixture(t, binary, "1.2.3-alpha.8")
	executable, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	name := "tmt-cli-" + target + ".tar.gz"
	files := map[string][]byte{"tmt": executable, "LICENSE": []byte("private license"),
		"NATIVE-INSTALL.md": []byte("private guidance"), "THIRD-PARTY-NOTICES.txt": []byte("private notice")}
	const stale = "The installed release or pin changed while downloading. Retry from the active executable."
	const downgrade = "The selected application schema is older than local data; wait for a compatible release."
	for _, mode := range []struct {
		name     string
		protocol uint32
		former   bool
	}{
		{"same layout", 4, false},
		{"former in place", 2, true},
		{"first move", 4, true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			for _, implementation := range []string{"Go", "Rust"} {
				t.Run(implementation, func(t *testing.T) {
					oracle := binary
					if implementation == "Rust" {
						oracle = os.Getenv("TMT_GO_PARITY_NATIVE")
						if oracle == "" {
							t.Skip("native installer oracle unavailable")
						}
					}
					must := func(err error) {
						t.Helper()
						if err != nil {
							t.Fatal(err)
						}
					}
					fake := t.TempDir()
					fake, err := filepath.EvalSymlinks(fake)
					must(err)
					prefix := filepath.Join(fake, "prefix")
					root := storagetest.Seed(t, filepath.Join(fake, "core"))
					env := map[string]string{"HOME": fake, "XDG_CONFIG_HOME": filepath.Join(fake, ".config"),
						"TMT_HOME": root.Dir, "TMT_GO_HOME": filepath.Join(fake, "go-core"),
						"CLAUDE_CONFIG_DIR": filepath.Join(fake, ".claude"), "CODEX_HOME": filepath.Join(fake, ".codex")}
					assertNativePRPrivateSettings(t, fake, env)
					run := func(input []byte, args ...string) ports.Bounded {
						t.Helper()
						var entries []string
						for k, v := range env {
							entries = append(entries, k+"="+v)
						}
						out, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{Path: oracle, Args: args, Dir: fake,
							Stdin: input, Env: entries, Timeout: 15 * time.Second, MaxOut: 96 << 10})
						must(err)
						if out.Truncated || len(out.Stderr) != 0 {
							t.Fatalf("unexpected private oracle output: %q", out.Stderr)
						}
						return out
					}
					proof, _ := testHistoricalActionsEvidence()
					proof.Candidate.Target, proof.Candidate.Archive.Name = target, name
					proof.Candidate.PayloadArtifact.Name = fmt.Sprintf("tmt-pr-rc-payload-v2-pr42-cli-%s-9001-a2", target)
					schema, err := compiledNativePRSchema(proof.HeadSHA)
					must(err)
					if implementation == "Rust" {
						out := run(nil, "__native-schema", "--source-sha", proof.HeadSHA, "--json")
						if out.ExitCode != 0 {
							t.Fatalf("native schema export failed: %s", out.Stdout)
						}
						must(json.Unmarshal(out.Stdout, &schema))
					}
					proof.Candidate.ApplicationSchema = schema
					proof.Admission = fixtureNativePRHistoricalAdmission(proof)
					proof.Admission.SchemaAheadOptIn = true
					proof.Admission.LocalSchemas = schema.Databases
					proof.Admission.LatestAlpha.ApplicationSchema.Databases = schema.Databases

					base := stageNativeHandoffFixture(t, prefix, "", release.NativeReleaseEvidence{
						Target: target, Version: "1.2.2", ArchiveName: name, Channel: release.NativeStable, ReleaseID: 17,
					}, files)
					_, err = InstallOfflineCLI(t.Context(), base.Archive, base.Manifest, prefix, target, release.NativeStable, false, false)
					must(err)
					seed, err := InspectNativeInstallation(filepath.Join(prefix, "bin", "tmt"))
					must(err)
					activeRoot := filepath.Join(prefix, "lib", "tmt")
					if mode.former {
						_, former := putOfflineCLIInFormerLayout(t, prefix)
						if mode.protocol == 2 {
							activeRoot = former
						}
					}
					req := stageNativeHandoffFixture(t, prefix, seed.releaseID, release.NativeReleaseEvidence{
						Target: target, Version: proof.Candidate.Version, ArchiveName: name, Channel: "pr42",
					}, files)
					if mode.protocol == 2 {
						req.Protocol = 1
					}
					body, err := os.ReadFile(req.Manifest)
					must(err)
					var manifest map[string]json.RawMessage
					must(json.Unmarshal(body, &manifest))
					manifest["tmt_application_schema"], err = json.Marshal(schema)
					must(err)
					body, err = json.Marshal(manifest)
					must(err)
					must(os.WriteFile(req.Manifest, body, 0600))
					archive, err := os.Stat(req.Archive)
					must(err)
					req.ManifestSHA256 = nativePRDigest(body)
					proof.Candidate.DistManifest.Bytes, proof.Candidate.DistManifest.SHA256 = uint64(len(body)), req.ManifestSHA256
					proof.Candidate.Archive.Bytes, proof.Candidate.Archive.SHA256 = uint64(archive.Size()), req.ArchiveSHA256

					apply := func(want string) *NativeHandoffInstallation {
						t.Helper()
						wire, err := json.Marshal(map[string]any{"protocol": mode.protocol, "transfer": req,
							"provenance": map[string]any{"kind": "github-actions", "evidence": proof}, "explicit_channel": true})
						must(err)
						out := run(wire, "__native-install", "--handoff-version", fmt.Sprint(mode.protocol), "--json")
						var decoded struct {
							Protocol     uint32
							Installation *NativeHandoffInstallation
							Error        *string
						}
						must(json.Unmarshal(out.Stdout, &decoded))
						if decoded.Protocol != mode.protocol || (out.ExitCode == 0) != (decoded.Error == nil) {
							t.Fatalf("transfer response = %s (status %d)", out.Stdout, out.ExitCode)
						}
						installed := decoded.Installation
						got := ""
						if decoded.Error != nil {
							got = *decoded.Error
						}
						if got != want || (installed == nil) != (want != "") {
							t.Fatalf("publication error = %q, want %q", got, want)
						}
						return installed
					}
					report := apply("")
					if !report.Changed || report.Version != req.Version ||
						filepath.Dir(filepath.Dir(filepath.Dir(report.ActiveExecutable))) != activeRoot {
						t.Fatalf("wrong published layout: %+v", report)
					}
					installed, err := InspectNativeInstallation(report.ActiveExecutable)
					must(err)
					got, err := installed.receipt.prEvidence()
					must(err)
					if !reflect.DeepEqual(got, &proof) {
						t.Fatal("published receipt did not preserve its typed Actions evidence")
					}
					before := snapshotNativeInspection(t, prefix)
					apply(stale)
					req.ExpectedCurrent = installed.releaseID
					if replay := apply(""); replay.Changed || replay.ActiveExecutable != report.ActiveExecutable {
						t.Fatalf("exact replay changed receipt: %+v", replay)
					}
					db, err := sql.Open("sqlite", root.Database)
					must(err)
					_, err = db.ExecContext(t.Context(), "INSERT INTO _migrations VALUES (?, 'fixture-future', 'now')", storage.SchemaVersion+1)
					must(err)
					must(db.Close())
					if implementation == "Go" {
						transfer := nativePRLocalTransfer{
							evidence: nativePRHandoffEvidence{Protocol: mode.protocol, Transfer: req, Actions: &proof, ExplicitChannel: true},
							artifact: localCLIArchive{name: name, version: req.Version, target: target, digest: req.ArchiveSHA256, files: files},
							schema:   schema,
						}
						result, err := activateNativePRTransfer(t.Context(), transfer, func(ctx context.Context) (uint32, error) {
							locks := []string{activeRoot}
							if mode.former && mode.protocol == 4 {
								locks = append(locks, filepath.Join(prefix, "lib", "tmux-team"))
							}
							for _, path := range locks {
								directory, lock, err := lockNativeNamespace(path)
								if err == nil {
									lock.Close()
									directory.Close()
									t.Fatal("schema observation ran without the publication lock")
								}
								// Native file_lock.rs :25-29 ends with the errno text.
								if err.Error() != publicationLockHeld() {
									t.Fatalf("could not verify contention on %q: %v", path, err)
								}
							}
							return storage.ReadApplicationSchema(ctx, root)
						})
						if result != nil || err == nil || err.Error() != downgrade {
							t.Fatalf("locked local schema advance = %+v, %v", result, err)
						}
					} else {
						apply(downgrade)
					}
					if !maps.Equal(before, snapshotNativeInspection(t, prefix)) {
						t.Fatal("stale, replay or schema refusal changed the private installation")
					}
					t.Logf("NATIVE_PR_LOCKED_TRANSFER arm=%s mode=%q protocol=%d passed", implementation, mode.name, mode.protocol)
				})
			}
		})
	}
}

func assertNativePRPrivateSettings(t *testing.T, fake string, env map[string]string) {
	t.Helper()
	providers, _ := providerGuidanceTargets(fake, fake, func(key string) string { return env[key] })
	count := 0
	for _, provider := range providers {
		if provider.settings == "" {
			continue
		}
		path, err := resolveExistingAncestors(provider.settings)
		if err != nil || !containsPath(fake, path) {
			t.Fatalf("native settings escaped the fake home: %q (%v)", path, err)
		}
		count++
	}
	if count != 3 {
		t.Fatalf("unexpected native settings inventory: %d", count)
	}
}

func TestNativePRActivationSchemaPolicy(t *testing.T) {
	proof, request := testHistoricalActionsEvidence()
	proof.Admission = fixtureNativePRHistoricalAdmission(proof)
	proof.Admission.SchemaAheadOptIn = true
	transfer := nativePRLocalTransfer{evidence: nativePRHandoffEvidence{Transfer: request, Actions: &proof},
		schema: proof.Candidate.ApplicationSchema}
	current := &nativeInstallReceipt{Channel: request.Channel}
	for _, test := range []struct {
		local uint32
		err   error
		want  string
	}{
		{101, nil, ""},
		{102, nil, "The selected application schema is older than local data; wait for a compatible release."},
		{0, errors.New("fixture local read failed"), errUnknownNativePRSchema.Error()},
	} {
		for _, actions := range []*nativePRActionsEvidence{&proof, nil} {
			transfer.evidence.Actions = actions
			err := admitNativePRActivation(t.Context(), transfer, current, func(_ context.Context) (uint32, error) {
				return test.local, test.err
			})
			if test.want == "" && err != nil || test.want != "" && (err == nil || test.want != err.Error()) {
				t.Fatalf("schema refusal = %v, want %q", err, test.want)
			}
		}
	}
}
