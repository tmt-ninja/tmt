//go:build darwin || linux

package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestInspectHostDriverUsesNativeProbeBoundsAndOneLockedRecheck(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "state")}
	path := filepath.Join(world, "candidate")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 91\n"), 0700); err != nil {
		t.Fatal(err)
	}
	actualPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + world, "TMT_APPROVAL_FIXTURE=value"}
	calls := 0
	runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls++
		want := []string{"TMT_DRIVER_CALL=1", actualPath, "__tmt-driver", "1", "capabilities"}
		if spec.Path != "/usr/bin/env" || !reflect.DeepEqual(spec.Args, want) ||
			!reflect.DeepEqual(spec.Env, env) || spec.Dir != "" ||
			spec.Timeout != 10*time.Second || spec.MaxOut != 4096 ||
			string(spec.Stdin) != `{"deadlineMs":1000}` {
			t.Fatalf("unexpected capability call: %+v", spec)
		}
		return ports.Bounded{Stdout: []byte(`{"ok":{"kind":"host","name":"candidate","version":"1","protocols":[1],"ops":["snapshot"],"paneId":{"prefix":"candidate-"}}}`)}, nil
	})
	if err := os.Chmod(path, 0770); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectDriver(t.Context(), root, runner, path, world, env); !errors.Is(err, ErrDriverUnsafe) || calls != 0 {
		t.Fatalf("writable candidate was probed: calls=%d (%v)", calls, err)
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(world, 0770); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectDriver(t.Context(), root, runner, path, world, env); !errors.Is(err, ErrDriverUnsafe) || calls != 0 {
		t.Fatalf("candidate in writable parent was probed: calls=%d (%v)", calls, err)
	}
	if err := os.Chmod(world, 0700); err != nil {
		t.Fatal(err)
	}
	approval, err := InspectDriver(t.Context(), root, runner, path, world, env)
	if err != nil || approval.Entry().Name != "candidate" || calls != 1 {
		t.Fatalf("approval=%+v calls=%d (%v)", approval.Entry(), calls, err)
	}
	if _, err := os.Stat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("inspection provisioned the registry root: %v", err)
	}
	// A different approval installed between inspection and consent now owns
	// the prefix. The write must refuse without changing that registry.
	_, existing := fixtureDriverApproval(t)
	existing.Name = "other"
	existing.Capabilities = []byte(`{"kind":"host","name":"other","version":"1","protocols":[1],"ops":["snapshot"],"paneId":{"prefix":"candidate-"}}`)
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeFixtureApproval(t, root, existing)
	registry := filepath.Join(root.Dir, "drivers.json")
	before, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CommitDriverApproval(t.Context(), root, approval); !errors.Is(err, ErrDriverRefused) {
		t.Fatalf("changed approval conflict was accepted: %v", err)
	}
	after, err := os.ReadFile(registry)
	if err != nil || !bytes.Equal(after, before) || calls != 1 {
		t.Fatalf("commit changed a conflicting registry or ran a driver: calls=%d (%v)", calls, err)
	}
}

func TestRuntimeApprovalDoesNotClaimBuiltInExecutables(t *testing.T) {
	caps := &driverprotocol.RuntimeCapabilities{
		Kind: "runtime", Name: "fixture-runtime", Version: "1", Protocols: []uint32{1},
		Ops: []string{"locations"}, Executables: []string{"codex"}, Claims: true,
	}
	approval := DriverApproval{record: driverRecord{Name: caps.Name}, runtime: caps}
	for _, claims := range []bool{true, false} {
		caps.Claims = claims
		declaration, err := driverprotocol.NewRuntimeDeclaration(caps)
		if err != nil {
			t.Fatal(err)
		}
		approval.declaration = declaration
		err = approval.admit(nil)
		if claims && !errors.Is(err, ErrDriverRefused) || !claims && err != nil {
			t.Fatalf("claims=%t: %v", claims, err)
		}
	}
}

func TestFirstPartyApprovalExpansionMatchesNative(t *testing.T) {
	target := "herdr:{id}"
	launch := []string{"herdr", "open"}
	approved := driverprotocol.Capabilities{
		Kind: "host", Protocols: []uint32{1}, Name: "herdr", Version: "1",
		PaneID: driverprotocol.PaneIDSyntax{Prefix: "herdr_"}, Target: &target,
		Ops: []string{"caller", "snapshot", "probe"}, CallerEnv: []string{"HERDR_PANE", "HERDR_SOCKET"},
		Launch: &launch,
	}
	for _, tc := range []struct {
		name                   string
		runtimeOld, runtimeNew bool
		update                 func(*driverprotocol.Capabilities)
		want                   string
	}{
		{name: "unchanged"},
		{name: "version and conditional publication", update: func(current *driverprotocol.Capabilities) {
			current.Version = "2"
			current.ConditionalPublish = true
		}},
		{name: "narrower declaration", update: func(current *driverprotocol.Capabilities) {
			current.Protocols = []uint32{2, 1}
			current.Ops = []string{"caller"}
			current.CallerEnv = []string{"HERDR_PANE"}
			current.Launch = nil
		}},
		{name: "runtime approval", runtimeOld: true, want: "runtime or changed-kind upgrades require approval again"},
		{name: "runtime candidate", runtimeNew: true, want: "runtime or changed-kind upgrades require approval again"},
		{name: "protocol takes precedence", update: func(current *driverprotocol.Capabilities) {
			current.Protocols = []uint32{2}
			current.Target = nil
			current.Ops = []string{"send"}
		}, want: "it no longer speaks protocol 1"},
		{name: "pane ID takes precedence over operations", update: func(current *driverprotocol.Capabilities) {
			current.PaneID.Prefix = "different_"
			current.Ops = []string{"send"}
		}, want: "it changed its pane-ID or target syntax"},
		{name: "target removed", update: func(current *driverprotocol.Capabilities) {
			current.Target = nil
		}, want: "it changed its pane-ID or target syntax"},
		{name: "same target spelling in another value", update: func(current *driverprotocol.Capabilities) {
			value := target
			current.Target = &value
		}},
		{name: "added operations take precedence over environment", update: func(current *driverprotocol.Capabilities) {
			current.Ops = []string{"send", "caller", "resolve-target"}
			current.CallerEnv = []string{"HERDR_NEW"}
		}, want: "it now also runs send, resolve-target"},
		{name: "added environment takes precedence over launch", update: func(current *driverprotocol.Capabilities) {
			current.CallerEnv = []string{"HERDR_MORE", "HERDR_PANE", "HERDR_EXTRA"}
			current.Launch = &[]string{"herdr", "new"}
		}, want: "it now also reads HERDR_MORE, HERDR_EXTRA"},
		{name: "changed launch", update: func(current *driverprotocol.Capabilities) {
			current.Launch = &[]string{"herdr", "open", "--new"}
		}, want: "it now opens panes with a command you have not approved"},
		{name: "same launch argv in another slice", update: func(current *driverprotocol.Capabilities) {
			current.Launch = &[]string{"herdr", "open"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := approved
			if tc.update != nil {
				tc.update(&current)
			}
			oldHost, newHost := &approved, &current
			if tc.runtimeOld {
				oldHost = nil
			}
			if tc.runtimeNew {
				newHost = nil
			}
			if got := firstPartyApprovalExpansion(1, oldHost, newHost); got != tc.want {
				t.Fatalf("approval expansion = %q, want %q", got, tc.want)
			}
		})
	}
	noLaunch := approved
	noLaunch.Launch = nil
	if got := firstPartyApprovalExpansion(1, &noLaunch, &approved); got != "it now opens panes with a command you have not approved" {
		t.Fatalf("new launch = %q, want fresh-approval reason", got)
	}
}

func TestPrepareFirstPartyRenewalUsesOnlyActiveReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, receipt, probeName, op, state, reason string
		unchanged, unsafe                           bool
		calls                                       int
	}{
		{name: "not managed", state: "missing", reason: "this tmt is not a managed installation:"},
		{name: "companion missing", receipt: "missing", state: "missing", reason: "this tmt release ships no herdr driver"},
		{name: "matching path and digest", receipt: "valid", unchanged: true},
		{name: "receipt digest mismatch", receipt: "wrong", state: "changed", reason: "does not match its release receipt"},
		{name: "writable executable", receipt: "valid", unsafe: true, state: "changed", reason: "must be owned by you and not writable by others"},
		{name: "renamed after upgrade", receipt: "valid", probeName: "other", op: "snapshot", calls: 1, state: "changed", reason: "the shipped driver now calls itself other"},
		{name: "compatible changed receipt", receipt: "valid", probeName: "herdr", op: "snapshot", calls: 1},
		{name: "widened capabilities", receipt: "valid", probeName: "herdr", op: "focus", calls: 1, state: "changed", reason: "the upgraded driver needs approval again: it now also runs focus"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, record := fixtureDriverApproval(t)
			record.Name, record.Source = "herdr", "firstParty"
			record.Capabilities = []byte(`{"kind":"host","name":"herdr","version":"1","protocols":[1],"ops":["snapshot"],"paneId":{"prefix":"herdr-"}}`)
			prefix, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			executable := filepath.Join(prefix, flavor.Binary)
			var path, digest string
			if tc.receipt != "" {
				executable, path, digest = fixtureFirstPartyRelease(t, prefix, []byte("fake core"), []byte("#!/bin/sh\nexit 97\n"), tc.receipt)
			}
			if tc.unchanged {
				record.Path, record.Digest = path, digest
			}
			if tc.unsafe {
				if err := os.Chmod(path, 0770); err != nil {
					t.Fatal(err)
				}
			}
			env := []string{"HOME=" + prefix, "PATH=/usr/bin:/bin"}
			calls := 0
			runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				want := []string{"TMT_DRIVER_CALL=1", path, "__tmt-driver", "1", "capabilities"}
				if spec.Path != "/usr/bin/env" || !reflect.DeepEqual(spec.Args, want) ||
					!reflect.DeepEqual(spec.Env, env) || spec.Dir != "" ||
					spec.Timeout != 10*time.Second || spec.MaxOut != 4096 ||
					string(spec.Stdin) != `{"deadlineMs":1000}` {
					t.Fatalf("unexpected capability call: %+v", spec)
				}
				return fixtureHostAnswer(t, driverprotocol.Capabilities{
					Kind: "host", Name: tc.probeName, Version: "2", Protocols: []uint32{1}, Ops: []string{tc.op},
					PaneID: driverprotocol.PaneIDSyntax{Prefix: "herdr-"},
				}), nil
			})
			renewal, err := prepareFirstPartyRenewal(t.Context(), runner, executable, record, env)
			if calls != tc.calls {
				t.Fatalf("capabilities calls = %d, want %d (%v)", calls, tc.calls, err)
			}
			if renewal != nil && renewal.expansion != "" {
				var updated driverRecord
				updated, err = commitFirstPartyRenewal(t.Context(), home.Root{Dir: filepath.Join(prefix, "untouched")}, *renewal)
				if updated.Name != "" {
					t.Fatalf("compatible writer accepted widened declaration: %+v", updated)
				}
				if _, stat := os.Stat(filepath.Join(prefix, "untouched")); !os.IsNotExist(stat) {
					t.Fatalf("widened declaration entered the writer: %v", stat)
				}
				renewal = nil
			}
			if tc.state != "" {
				var gap *firstPartyDriverGap
				if renewal != nil || !errors.As(err, &gap) || gap.state != tc.state || !strings.Contains(gap.reason, tc.reason) {
					t.Fatalf("renewal=%+v error=%v, want %s with %q", renewal, err, tc.state, tc.reason)
				}
			} else if tc.unchanged {
				if renewal != nil || err != nil {
					t.Fatalf("matching receipt returned %+v (%v)", renewal, err)
				}
			} else if err != nil || renewal == nil || !reflect.DeepEqual(renewal.before, record) ||
				renewal.after.record.Path != path || renewal.after.record.Digest != digest || renewal.after.record.Source != "firstParty" ||
				renewal.after.record.Locations != nil {
				t.Fatalf("compatible renewal = %+v (%v)", renewal, err)
			}
		})
	}
}

func fixtureFirstPartyRelease(t *testing.T, prefix string, executable, companion []byte, receipt string) (string, string, string) {
	t.Helper()
	const id = "b28484aa-b05d-45ed-a4da-915f7d943cc6"
	root := filepath.Join(prefix, "lib", flavor.Binary)
	directory := filepath.Join(root, "releases", id)
	bin := filepath.Join(prefix, "bin")
	for _, path := range []string{directory, bin} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join("releases", id), filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "lib", flavor.Binary, "current", flavor.Binary), filepath.Join(bin, flavor.Binary)); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		flavor.Binary: executable, "LICENSE": []byte("fixture"),
		"NATIVE-INSTALL.md": []byte("fixture"), "THIRD-PARTY-NOTICES.txt": []byte("fixture"),
	}
	if receipt != "missing" {
		files["tmt-driver-herdr"] = companion
	}
	hashes := map[string]string{}
	for name, data := range files {
		mode := os.FileMode(0600)
		if name == flavor.Binary || name == "tmt-driver-herdr" {
			mode = 0700
		}
		if err := os.WriteFile(filepath.Join(directory, name), data, mode); err != nil {
			t.Fatal(err)
		}
		hashes[name] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unknown fixture target")
	}
	digest := hashes["tmt-driver-herdr"]
	if receipt == "wrong" {
		hashes["tmt-driver-herdr"] = strings.Repeat("0", 64)
	}
	data, err := json.Marshal(map[string]any{
		"schema_version": 1, "release_id": id, "prefix": prefix, "version": "1.2.3-alpha.4",
		"channel": "alpha", "pinned_version": "1.2.3-alpha.4",
		"archive": "tmt-cli-" + target + ".tar.gz", "archive_sha256": strings.Repeat("0", 64),
		"target": target, "file_sha256": hashes, "source": "local-archive",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "receipt.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(directory, flavor.Binary), filepath.Join(directory, "tmt-driver-herdr"), digest
}

func TestCommitFirstPartyRenewalKeepsExactApprovalUnderLock(t *testing.T) {
	for _, tc := range []struct {
		name, refusal string
	}{
		{name: "compatible"},
		{name: "removed", refusal: "the approval changed while it was being updated"},
		{name: "replaced", refusal: "the approval changed while it was being updated"},
		{name: "locked", refusal: "Cannot acquire publication lock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, record := fixtureDriverApproval(t)
			record.Name, record.Source = "herdr", "firstParty"
			after := record
			after.Path = filepath.Join(root.Dir, "current-companion")
			after.Digest = strings.Repeat("a", 64)
			after.ApprovedAtMs = nil
			unrelated := record
			unrelated.Name, unrelated.Source = "z-last", ""
			held := []driverRecord{unrelated, record}
			switch tc.name {
			case "removed":
				held = held[:1]
			case "replaced":
				stamp := *record.ApprovedAtMs + 1
				held[1].ApprovedAtMs = &stamp
			case "locked":
				lock, err := os.OpenFile(filepath.Join(root.Dir, "drivers.lock"), os.O_CREATE|os.O_RDWR, 0600)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
				if held, err := sys.TryLockExclusive(lock); err != nil || !held {
					t.Fatalf("fixture could not hold registry lock: %v", err)
				}
			}
			before := writeRenewalRegistryFixture(t, root, held)
			got, err := commitFirstPartyRenewal(t.Context(), root, firstPartyRenewal{before: record, after: DriverApproval{record: after}})
			if tc.refusal != "" {
				var gap *firstPartyDriverGap
				if !errors.As(err, &gap) || gap.state != "changed" || !strings.Contains(gap.reason, tc.refusal) {
					t.Fatalf("commit = %+v (%v), want %q", got, err, tc.refusal)
				}
				data, err := os.ReadFile(filepath.Join(root.Dir, "drivers.json"))
				if err != nil || !bytes.Equal(data, before) {
					t.Fatalf("registry changed on refusal: %s (%v)", data, err)
				}
				return
			}
			after.ApprovedAtMs = record.ApprovedAtMs
			if err != nil || !reflect.DeepEqual(got, after) {
				t.Fatalf("commit = %+v (%v), want %+v", got, err, after)
			}
			records, err := readDriverRegistry(root)
			if err != nil || len(records) != 2 || records[0].Path != after.Path || records[0].Digest != after.Digest ||
				*records[0].ApprovedAtMs != *record.ApprovedAtMs || records[1].Name != unrelated.Name {
				t.Fatalf("stored registry = %+v (%v)", records, err)
			}
		})
	}
}

func writeRenewalRegistryFixture(t *testing.T, root home.Root, records []driverRecord) []byte {
	t.Helper()
	version := uint8(1)
	data, err := json.Marshal(driverRegistry{Version: &version, Drivers: records})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Dir, "drivers.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestFirstPartyRenewalRegistryMatchesNative(t *testing.T) {
	oracle := os.Getenv("TMT_GO_PARITY_NATIVE")
	if oracle == "" || !flavor.NativeCompatible || flavor.Trial {
		t.Skip("merged flavor and native oracle required")
	}
	core, err := os.ReadFile(oracle)
	if err != nil {
		t.Fatal(err)
	}
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const answer = `{"ok":{"kind":"host","name":"herdr","version":"2","protocols":[1],"ops":["snapshot"],"paneId":{"prefix":"herdr-"}}}`
	// This receipt owns only a synthetic capabilities script. A test that
	// accidentally calls any other operation must fail at the script.
	script := "#!/bin/sh\n[ \"$TMT_DRIVER_CALL/$1/$2/$3\" = '1/__tmt-driver/1/capabilities' ] || exit 91\nprintf '%s\\n' '" + answer + "'\n"
	executable, _, _ := fixtureFirstPartyRelease(t, prefix, core, []byte(script), "valid")
	_, old := fixtureDriverApproval(t)
	old.Name, old.Source = "herdr", "firstParty"
	old.Capabilities = []byte(`{"kind":"host","name":"herdr","version":"1","protocols":[1],"ops":["snapshot"],"paneId":{"prefix":"herdr-"},"target":null,"callerEnv":[]}`)
	goRoot := home.Root{Dir: filepath.Join(prefix, "go-state")}
	nativeRoot := home.Root{Dir: filepath.Join(prefix, "native-state")}
	writeRenewalRegistryFixture(t, goRoot, []driverRecord{old})
	writeRenewalRegistryFixture(t, nativeRoot, []driverRecord{old})
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(prefix, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(prefix, "config"), "PATH="+clitest.ToolPath,
		"TMT_HOME="+nativeRoot.Dir, "TMT_GO_HOME="+goRoot.Dir)
	runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		return ports.Bounded{Stdout: []byte(answer)}, nil
	})
	renewal, err := prepareFirstPartyRenewal(t.Context(), runner, executable, old, env)
	if err != nil || renewal == nil {
		t.Fatalf("Go preparation = %+v (%v)", renewal, err)
	}
	if _, err := commitFirstPartyRenewal(t.Context(), goRoot, *renewal); err != nil {
		t.Fatal(err)
	}
	result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
		Path: executable, Args: []string{"driver", "ls", "--json"}, Env: env,
		Dir: prefix, Timeout: 15 * time.Second, MaxOut: 8192,
	})
	if err != nil || result.ExitCode != 0 || result.Truncated ||
		!bytes.Contains(result.Stdout, []byte(`"state":"ok"`)) {
		t.Fatalf("native driver ls = %s, stderr = %s, exit = %d (%v)", result.Stdout, result.Stderr, result.ExitCode, err)
	}
	read := func(root home.Root) (driverRecord, *driverprotocol.Capabilities) {
		t.Helper()
		records, err := readDriverRegistry(root)
		if err != nil || len(records) != 1 {
			t.Fatalf("registry at %s = %+v (%v)", root.Dir, records, err)
		}
		record := records[0]
		caps, _, err := driverDeclaration(record)
		if err != nil || caps == nil {
			t.Fatalf("declaration at %s = %+v (%v)", root.Dir, caps, err)
		}
		record.Capabilities = nil
		return record, caps
	}
	goRow, goCaps := read(goRoot)
	nativeRow, nativeCaps := read(nativeRoot)
	if !reflect.DeepEqual(goRow, nativeRow) || !reflect.DeepEqual(goCaps, nativeCaps) ||
		*goRow.ApprovedAtMs != *old.ApprovedAtMs || goCaps.Version != "2" {
		t.Fatalf("Go row %+v %+v differs from native %+v %+v", goRow, goCaps, nativeRow, nativeCaps)
	}
}

func TestShippedHerdrDoesNotProbeOutsideMergedFlavor(t *testing.T) {
	if flavor.NativeCompatible && !flavor.Trial {
		t.Skip("isolated and trial flavors only")
	}
	root := home.Root{Dir: filepath.Join(t.TempDir(), "missing")}
	spy := externalRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("non-merged build attempted to run a driver")
		return ports.Bounded{}, nil
	})
	if notice := RefreshShippedHerdr(t.Context(), root, spy, "/unmanaged",
		[]string{"HERDR_PANE_ID=herdr-1", "HERDR_SOCKET_PATH=/unused"}); notice != "" {
		t.Fatalf("unexpected approval notice %q", notice)
	}
	if _, err := os.Stat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("non-merged build created the approval root: %v", err)
	}
}

func TestShippedHerdrCommandAdmissionMatchesNative(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" || !flavor.NativeCompatible || flavor.Trial {
		t.Skip("merged flavor and native oracle required")
	}
	goBinary := filepath.Join(t.TempDir(), flavor.Binary)
	if logs, err := clitest.FixtureBuild(t.Context(), "-tags=nativecompat", "-o", goBinary, "../../../cmd/tmt-go").CombinedOutput(); err != nil {
		t.Fatalf("build Go fixture: %v\n%s", err, logs)
	}
	const first = "✓ Approved host driver herdr automatically: it ships with this tmt. Remove it with: tmt driver rm herdr\n"
	const widened = "✓ Approved host driver herdr again after an upgrade: it now also runs focus. Remove it with: tmt driver rm herdr\n"
	for _, tc := range []struct {
		name, oldSource, receipt, currentOp, notice string
		args                                        []string
		locator, decline, lock, adopted             bool
		goProbes, rustProbes                        int
	}{
		{name: "absent without caller", receipt: "valid"},
		{name: "first approval", receipt: "valid", locator: true, adopted: true, goProbes: 1, rustProbes: 1, notice: first},
		{name: "compatible on ordinary command", receipt: "valid", oldSource: "firstParty", adopted: true, goProbes: 1, rustProbes: 2},
		{name: "compatible on driver ls", receipt: "valid", oldSource: "firstParty", adopted: true, goProbes: 1, rustProbes: 1, args: []string{"driver", "ls"}},
		{name: "widened without caller", receipt: "valid", oldSource: "firstParty", currentOp: "focus", adopted: true, goProbes: 1, rustProbes: 1, notice: widened},
		// Native's registration and state read each try a widened candidate on
		// driver ls. Go shares the one result across the inventory decision.
		{name: "widened on driver ls", receipt: "valid", oldSource: "firstParty", currentOp: "focus", goProbes: 1, rustProbes: 2, args: []string{"driver", "ls"}},
		{name: "declined", receipt: "valid", locator: true, decline: true},
		{name: "path approval", receipt: "valid", locator: true, oldSource: "path"},
		{name: "missing companion", receipt: "missing", locator: true},
		{name: "wrong receipt digest", receipt: "wrong", locator: true},
		{name: "lock lost", receipt: "valid", locator: true, lock: true, goProbes: 1, rustProbes: 1},
		{name: "discover keeps registry untouched", receipt: "valid", locator: true, args: []string{"discover", "--host", "herdr"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, tool := range []struct {
				name, path string
				probes     int
			}{{"Go", goBinary, tc.goProbes}, {"Rust", native, tc.rustProbes}} {
				t.Run(tool.name, func(t *testing.T) {
					prefix, err := filepath.EvalSymlinks(t.TempDir())
					if err != nil {
						t.Fatal(err)
					}
					core, err := os.ReadFile(tool.path)
					if err != nil {
						t.Fatal(err)
					}
					op := tc.currentOp
					if op == "" {
						op = "snapshot"
					}
					const caps = `{"kind":"host","name":"herdr","version":"2","protocols":[1],"ops":["%s"],"paneId":{"prefix":"herdr-"},"callerEnv":["HERDR_PANE_ID","HERDR_SOCKET_PATH"]}`
					script := fmt.Sprintf(`#!/bin/sh
[ "$TMT_DRIVER_CALL/$1/$2/$3" = '1/__tmt-driver/1/capabilities' ] || exit 91
printf 'probe\n' >> "$HERDR_FIXTURE_TRACE"
printf '%%s\n' '{"ok":`+caps+`}'
`, op)
					executable, companion, digest := fixtureFirstPartyRelease(t, prefix, core, []byte(script), tc.receipt)
					root := home.Root{Dir: filepath.Join(prefix, "state")}
					registryPath := filepath.Join(root.Dir, "drivers.json")
					var before []byte
					if tc.oldSource != "" {
						_, old := fixtureDriverApproval(t)
						old.Name, old.Source = shippedHerdr, tc.oldSource
						old.Capabilities = []byte(`{"kind":"host","name":"herdr","version":"1","protocols":[1],"ops":["snapshot"],"paneId":{"prefix":"herdr-"},"callerEnv":["HERDR_PANE_ID","HERDR_SOCKET_PATH"]}`)
						before = writeRenewalRegistryFixture(t, root, []driverRecord{old})
					}
					if tc.decline {
						if err := os.Mkdir(root.Dir, 0700); err != nil {
							t.Fatal(err)
						}
						before = []byte(`{"version":1,"drivers":[],"declined":["herdr"]}`)
						if err := os.WriteFile(registryPath, before, 0600); err != nil {
							t.Fatal(err)
						}
					}
					if tc.lock {
						if err := os.Mkdir(root.Dir, 0700); err != nil {
							t.Fatal(err)
						}
						lock, err := os.OpenFile(filepath.Join(root.Dir, "drivers.lock"), os.O_CREATE|os.O_RDWR, 0600)
						if err != nil {
							t.Fatal(err)
						}
						defer lock.Close()
						if held, err := sys.TryLockExclusive(lock); err != nil || !held {
							t.Fatalf("fixture could not hold the registry lock: %v", err)
						}
					}
					trace := filepath.Join(prefix, "probes")
					env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(prefix, "home"),
						"XDG_CONFIG_HOME="+filepath.Join(prefix, "config"), "PATH="+clitest.ToolPath,
						"TMT_HOME="+root.Dir, "TMT_GO_HOME="+filepath.Join(prefix, "unused-state"),
						"HERDR_FIXTURE_TRACE="+trace)
					if tc.locator {
						env = append(env, "HERDR_PANE_ID=herdr-1", "HERDR_SOCKET_PATH="+filepath.Join(prefix, "fake.socket"))
					}
					args := tc.args
					if args == nil {
						args = []string{"host", "templates"}
					}
					result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
						Path: executable, Args: append(args, "--json"), Env: env, Dir: prefix,
						Timeout: 30 * time.Second, MaxOut: 16384,
					})
					if err != nil || result.ExitCode != 0 || result.Truncated || !json.Valid(result.Stdout) {
						t.Fatalf("%v stdout = %s, stderr = %s, exit = %d (%v)", args, result.Stdout, result.Stderr, result.ExitCode, err)
					}
					if string(result.Stderr) != tc.notice {
						t.Fatalf("stderr = %q, want %q", result.Stderr, tc.notice)
					}
					log, err := os.ReadFile(trace)
					if err != nil && !os.IsNotExist(err) || string(log) != strings.Repeat("probe\n", tool.probes) {
						t.Fatalf("probe trace = %q (%v), want %d probes", log, err, tool.probes)
					}
					data, err := os.ReadFile(registryPath)
					if !tc.adopted {
						if before == nil && !os.IsNotExist(err) || before != nil && (err != nil || !bytes.Equal(data, before)) {
							t.Fatalf("registry changed = %s (%v)", data, err)
						}
						if tc.name == "widened on driver ls" && !bytes.Contains(result.Stdout, []byte("the upgraded driver needs approval again: it now also runs focus")) {
							t.Fatalf("widened inventory omitted the reason: %s", result.Stdout)
						}
						return
					}
					records, err := readDriverRegistry(root)
					if err != nil || len(records) != 1 {
						t.Fatalf("registry after admission = %+v (%v)", records, err)
					}
					row := records[0]
					host, _, err := driverDeclaration(row)
					wantStampPreserved := tc.notice == ""
					if err != nil || host == nil || row.Name != shippedHerdr || row.Source != "firstParty" ||
						row.Path != companion || row.Digest != digest || host.Version != "2" ||
						!reflect.DeepEqual(host.Ops, []string{op}) || (*row.ApprovedAtMs == 1) != wantStampPreserved {
						t.Fatalf("adopted row = %+v, host = %+v (%v)", row, host, err)
					}
					if args[0] == "host" && (!bytes.Contains(result.Stdout, []byte(`"host":"herdr"`)) ||
						!bytes.Contains(result.Stdout, []byte(`"state":"ok"`))) {
						t.Fatalf("ordinary host routing did not see the approval: %s", result.Stdout)
					}
				})
			}
		})
	}
}
