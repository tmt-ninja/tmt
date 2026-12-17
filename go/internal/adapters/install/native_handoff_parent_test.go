package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type fixtureHandoffPublisher func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (f fixtureHandoffPublisher) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return f(ctx, spec)
}

func proveNativeHandoffParent(t *testing.T, current NativeInstallation, transfer nativeHandoffRequest) {
	t.Helper()
	candidate, err := release.VerifyNativeTransfer(transfer.Archive, transfer.Manifest, release.NativeReleaseEvidence{
		Channel: transfer.Channel, Version: transfer.Version, ArchiveName: filepath.Base(transfer.Archive),
		ArchiveSHA256: transfer.ArchiveSHA256, ManifestSHA256: transfer.ManifestSHA256,
		ReleaseID: transfer.ReleaseID, Target: transfer.Target,
	})
	if err != nil {
		t.Fatal(err)
	}
	selection, err := release.SelectNativeUpgrade(current.State(), transfer.Channel, transfer.Version, false)
	if err != nil {
		t.Fatal(err)
	}
	archive, manifest := candidate.TransferFiles()
	reportedActive := filepath.Join(current.root, "releases", "33333333-3333-4333-8333-333333333333", "tmt")
	for _, scenario := range []string{"success", "unsupported", "uncertain", "partial", "wrong path", "cancel after probe", "cancel after start"} {
		t.Run("handoff-parent/"+scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			var stage string
			publisher := fixtureHandoffPublisher(func(child context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				if !slices.Equal(spec.Env, []string{"PATH=/fixture/bin"}) || spec.MaxOut != NativeHandoffLimit ||
					filepath.Base(spec.Path) != "tmt" || filepath.Base(filepath.Dir(spec.Path)) != "candidate" {
					t.Fatalf("unexpected child specification: %+v", spec)
				}
				switch calls {
				case 1:
					stage = filepath.Dir(filepath.Dir(spec.Path))
					if !slices.Equal(spec.Args, []string{"__native-install", "--handoff-version", "3", "--probe", "--json"}) ||
						spec.Timeout != 30*time.Second || len(spec.Stdin) != 0 {
						t.Fatalf("unexpected probe: %+v", spec)
					}
					proof, err := os.ReadFile(spec.Path)
					if err != nil || !bytes.Equal(proof, candidate.Executable()) {
						t.Fatalf("staged executable differs: %v", err)
					}
					if scenario == "unsupported" {
						return ports.Bounded{Stdout: []byte(`{"protocol":1}`)}, nil
					}
					if scenario == "cancel after probe" {
						cancel()
					}
					return ports.Bounded{Stdout: []byte(`{"protocol":3}`)}, nil
				case 2:
					if spec.Path != filepath.Join(stage, "candidate", "tmt") ||
						!slices.Equal(spec.Args, []string{"__native-install", "--handoff-version", "3", "--json"}) ||
						spec.Timeout != 60*time.Second {
						t.Fatalf("unexpected install: %+v", spec)
					}
					request, err := decodeNativeHandoff(spec.Stdin)
					if err != nil || request.ExpectedCurrent != current.releaseID || request.Prefix != current.receipt.Prefix ||
						request.Pin != "pin" || request.ReleaseID != transfer.ReleaseID || request.Version != transfer.Version ||
						request.Archive != filepath.Join(stage, filepath.Base(transfer.Archive)) || request.Manifest != filepath.Join(stage, "dist-manifest.json") {
						t.Fatalf("installer request = %+v, %v", request, err)
					}
					for path, expected := range map[string][]byte{request.Archive: archive, request.Manifest: manifest} {
						body, err := os.ReadFile(path)
						if err != nil || !bytes.Equal(body, expected) {
							t.Fatalf("staged transfer %s differs: %v", filepath.Base(path), err)
						}
					}
					if scenario == "uncertain" {
						return ports.Bounded{}, errors.New("fixture lost the report")
					}
					if scenario == "cancel after start" {
						cancel()
						if child.Err() != nil {
							t.Fatal("parent cancellation interrupted the bounded installer transaction")
						}
					}
					installation := NativeHandoffInstallation{
						Executable: current.Launcher(), ActiveExecutable: reportedActive, Version: transfer.Version, Changed: true,
					}
					if scenario == "wrong path" {
						installation.ActiveExecutable = filepath.Join(stage, "candidate", "tmt")
					}
					var failure *string
					status := 0
					if scenario == "partial" {
						message := "fixture durability failure"
						failure, status = &message, 1
					}
					result, err := json.Marshal(map[string]any{"protocol": 3, "installation": installation, "error": failure})
					if err != nil {
						t.Fatal(err)
					}
					return ports.Bounded{Stdout: result, ExitCode: status}, nil
				default:
					t.Fatal("an installer attempt was replayed")
					return ports.Bounded{}, nil
				}
			})
			result, err := ActivateNativeHandoff(ctx, publisher,
				[]string{"PATH=/fixture/bin", "GH_TOKEN=fixture", "GITHUB_TOKEN=fixture"}, home.Root{}, current, selection, candidate, nil)
			switch scenario {
			case "unsupported":
				if !errors.Is(err, ErrNativeHandoffUnsupported) || calls != 1 {
					t.Fatalf("unsupported probe used installation: calls=%d, error=%v", calls, err)
				}
			case "cancel after probe":
				if !errors.Is(err, context.Canceled) || calls != 1 {
					t.Fatalf("canceled probe used installation: calls=%d, error=%v", calls, err)
				}
			case "uncertain":
				if err == nil || !strings.Contains(err.Error(), "inspect the active installation") ||
					result.ActiveExecutable != "" || calls != 2 {
					t.Fatalf("unverified result = %+v, calls=%d, error=%v", result, calls, err)
				}
			case "wrong path":
				// A well-formed report for another place is native's
				// validate_report refusal (handoff.rs :748-776), and still an
				// invalid report.
				if err == nil || err.Error() != "Candidate installation report does not match the selected release." ||
					!errors.Is(err, errNativeHandoffReport) || result.ActiveExecutable != "" || calls != 2 {
					t.Fatalf("unverified result = %+v, calls=%d, error=%v", result, calls, err)
				}
			default:
				if (err != nil) != (scenario == "partial") || !result.Changed || result.ActiveExecutable != reportedActive ||
					result.State.PinnedVersion != transfer.Version || calls != 2 {
					t.Fatalf("verified result = %+v, calls=%d, error=%v", result, calls, err)
				}
			}
			if _, err := os.Lstat(stage); !os.IsNotExist(err) {
				t.Fatalf("installer stage was not removed: %v", err)
			}
			if err := confirmNativeCurrent(current); err != nil {
				t.Fatalf("fixture publisher changed the private install: %v", err)
			}
		})
	}
}
