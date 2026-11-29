package install

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestNativeManagedActivationPreservesRunnablePredecessorAndNativeNeighbor(t *testing.T) {
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	namespace := filepath.Join(prefix, "lib", flavor.Binary)
	id := "8faaf368-2d20-4720-aa0f-7731aa7dbf54"
	releases := filepath.Join(namespace, "releases")
	old := filepath.Join(releases, id)
	bin := filepath.Join(prefix, "bin")
	for _, dir := range []string{old, bin} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	currentLink := filepath.Join(namespace, "current")
	launcher := filepath.Join(bin, flavor.Binary)
	for path, target := range map[string]string{
		currentLink: filepath.Join("releases", id),
		launcher:    filepath.Join("..", "lib", flavor.Binary, "current", flavor.Binary),
	} {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	older := "1.2.3-alpha.4"
	newer := "1.2.3-alpha.5"
	buildNativeManagedFixture(t, filepath.Join(old, flavor.Binary), older)
	oldBytes, err := os.ReadFile(filepath.Join(old, flavor.Binary))
	if err != nil {
		t.Fatal(err)
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	digest := func(body []byte) string { return fmt.Sprintf("%x", sha256.Sum256(body)) }
	archive := "tmt-cli-" + target + ".tar.gz"
	receipt := nativeInstallReceipt{
		SchemaVersion: 1, ReleaseID: id, Prefix: prefix, Version: older, Channel: release.NativeAlpha,
		PinnedVersion: []byte("null"), Archive: archive, ArchiveSHA256: strings.Repeat("a", 64),
		Target: target, Source: []byte(`"local-archive"`),
		FileSHA256: map[string]string{flavor.Binary: digest(oldBytes)},
	}
	candidate := map[string][]byte{}
	for _, name := range []string{"LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
		body := []byte("fixture notice " + name)
		if err := os.WriteFile(filepath.Join(old, name), body, 0644); err != nil {
			t.Fatal(err)
		}
		receipt.FileSHA256[name] = digest(body)
		candidate[name] = body
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, nativeReceiptName), body, 0600); err != nil {
		t.Fatal(err)
	}
	newExecutable := filepath.Join(t.TempDir(), flavor.Binary)
	buildNativeManagedFixture(t, newExecutable, newer)
	candidate["tmt"], err = os.ReadFile(newExecutable)
	if err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(bin, "tmt")
	if flavor.NativeCompatible {
		native = filepath.Join(prefix, "native", "bin", "tmt")
		if err := os.MkdirAll(filepath.Dir(native), 0700); err != nil {
			t.Fatal(err)
		}
	}
	nativeBytes := []byte("unrelated native tmt fixture")
	if oracle := os.Getenv("TMT_GO_PARITY_NATIVE"); oracle != "" {
		nativeBytes, err = os.ReadFile(oracle)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(native, nativeBytes, 0755); err != nil {
		t.Fatal(err)
	}
	probe := func(want string) {
		t.Helper()
		scratch := t.TempDir()
		result, err := (process.Runner{}).Run(t.Context(), ports.ProcessSpec{
			Path: launcher, Args: []string{"--version"}, Dir: scratch,
			Env:     []string{"HOME=" + scratch, "TMUX_TMPDIR=" + scratch, "PATH=/usr/bin:/bin", "TMT_HOME=" + filepath.Join(scratch, "native"), "TMT_GO_HOME=" + filepath.Join(scratch, "go")},
			Timeout: 3 * time.Second, MaxOut: 4096,
		})
		if err != nil || result.ExitCode != 0 || strings.TrimSpace(string(result.Stdout)) != flavor.Binary+" "+want {
			t.Fatalf("active binary version = %q status %d (%v)", result.Stdout, result.ExitCode, err)
		}
	}
	current, err := ReadNativeInstallation(launcher)
	if err != nil {
		t.Fatal(err)
	}
	next := release.NativeInstalledVersion{Version: newer, Channel: release.NativeAlpha}
	evidence := release.NativeReleaseEvidence{
		Channel: next.Channel, Version: newer, ArchiveName: archive,
		ArchiveSHA256: strings.Repeat("b", 64), ManifestSHA256: strings.Repeat("c", 64), ReleaseID: 63, Target: target,
	}
	selection, err := release.SelectNativeUpgrade(current.State(), "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	conflict := evidence
	conflict.Version = older
	if _, err := activateNativeRelease(t.Context(), current, selection, conflict, candidate, nil); err == nil || !strings.Contains(err.Error(), "release archive differs") {
		t.Fatalf("different archive at the installed version = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = activateNativeRelease(ctx, current, selection, evidence, candidate, func(event release.NativeProgress) {
		if event.Kind == "activating" {
			cancel()
		}
	})
	if err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("canceled activation = %v", err)
	}
	if entries, err := os.ReadDir(releases); err != nil || len(entries) != 1 || entries[0].Name() != id {
		t.Fatalf("canceled stage was retained: %v (%v)", entries, err)
	}
	probe(older)
	var phases []string
	result, err := activateNativeRelease(t.Context(), current, selection, evidence, candidate, func(event release.NativeProgress) {
		phases = append(phases, event.Kind)
	})
	if err != nil || !result.Changed || result.State != next || !reflect.DeepEqual(phases, []string{"activating", "activated"}) {
		t.Fatalf("activation = %+v %v (%v)", result, phases, err)
	}
	selected, err := ReadNativeInstallation(launcher)
	if err != nil || selected.State() != next || selected.Executable() != result.ActiveExecutable {
		t.Fatalf("new active release = %+v (%v)", selected, err)
	}
	probe(newer)
	for _, fixture := range []struct {
		path     string
		expected []byte
	}{
		{native, nativeBytes},
		{filepath.Join(old, flavor.Binary), oldBytes},
	} {
		got, err := os.ReadFile(fixture.path)
		if err != nil || !bytes.Equal(got, fixture.expected) {
			t.Fatalf("activation changed %s: %v", fixture.path, err)
		}
	}
	if _, err := activateNativeRelease(t.Context(), current, selection, evidence, candidate, nil); err == nil {
		t.Fatal("superseded release could activate again")
	}
}
