package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestListingsReadOnlyAndKeepPATHSeparateFromApproval(t *testing.T) {
	world := t.TempDir()
	root := filepath.Join(world, "root")
	first, second := filepath.Join(world, "first"), filepath.Join(world, "second")
	for _, directory := range []string{first, second} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
		// The body would create a marker if listing ever ran the executable.
		if err := os.WriteFile(filepath.Join(directory, "tmt-ops"), []byte("#!/bin/sh\n: > "+core.CommandWord(filepath.Join(world, "executed"))+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", world)
	t.Setenv(flavor.EnvHome, root)
	t.Setenv("PATH", strings.Join([]string{first, second, first}, string(os.PathListSeparator)))
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("TMT_PTY_PANE", "")
	t.Setenv("TMT_PTY_SOCKET", "")
	run := func(target any, args ...string) {
		t.Helper()
		var out, stderr bytes.Buffer
		if status := (application{}).run(t.Context(), append(args, "--json"), &out, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("%q exit %d: %q, %q", args, status, &out, &stderr)
		}
		if err := json.Unmarshal(out.Bytes(), target); err != nil {
			t.Fatalf("%q: %v", &out, err)
		}
	}
	var extensions extensionListReport
	run(&extensions, "extension", "ls")
	if len(extensions.Extensions) != 4 {
		t.Fatalf("inventory: %+v", extensions)
	}
	ops := extensions.Extensions[0]
	if ops.Installed || !ops.Missing || !slices.Equal(ops.ShadowedBy, []string{filepath.Join(first, "tmt-ops"), filepath.Join(second, "tmt-ops")}) {
		t.Fatalf("ops: %+v", ops)
	}
	var drivers struct{ Drivers []any }
	run(&drivers, "driver", "list")
	if drivers.Drivers == nil || len(drivers.Drivers) != 0 {
		t.Fatalf("drivers: %+v", drivers)
	}
	var hosts hostListReport
	run(&hosts, "host", "templates")
	if len(hosts.Hosts) != 2 || hosts.Hosts[0].Host != "tmux" || hosts.CallerHost != nil || hosts.Hosts[0].Launch == nil ||
		!slices.Equal(hosts.Hosts[0].Launch.Argv, []string{"sh", "-c", tmux.LaunchTemplateScript, "tmt-launch", "{session}", "{command}"}) {
		t.Fatalf("hosts: %+v", hosts)
	}
	script := hosts.Hosts[0].Launch.Argv[2]
	marker := "@tmt.opened"
	if !flavor.NativeCompatible {
		marker = "@tmt-go.opened"
	}
	if strings.Count(script, "@tmt") != 1 || !strings.Contains(script, `tmux set-option -p -t "$p" `+marker+" 1") {
		t.Fatalf("unexpected template marker command: %s", script)
	}
	t.Setenv("TMUX", "/invalid/advisory.sock,1,0")
	run(&hosts, "host", "templates")
	if hosts.CallerHost == nil || *hosts.CallerHost != "tmux" {
		t.Fatalf("advisory host: %+v", hosts)
	}
	for _, path := range []string{root, filepath.Join(world, "executed")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("listing made a change at %s: %v", path, err)
		}
	}
}

func TestDriverRemoveDispatchesInBothFlavors(t *testing.T) {
	world := t.TempDir()
	root := filepath.Join(world, "state")
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv(flavor.EnvHome, root)
	var stdout, stderr bytes.Buffer
	status := (application{}).run(t.Context(), []string{"driver", "rm", "missing", "--json"}, &stdout, &stderr)
	if status != 1 || stderr.Len() != 0 ||
		stdout.String() != `{"error":{"code":"DRIVER_NOT_FOUND","message":"No host driver named missing is approved."}}`+"\n" {
		t.Fatalf("missing driver exit %d: %s, %s", status, &stdout, &stderr)
	}
	if _, err := os.Lstat(filepath.Join(root, "drivers.json")); !os.IsNotExist(err) {
		t.Fatalf("missing removal created a registry: %v", err)
	}
}

func TestDriverInventoryUsesOnlyRecordedApproval(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" || !flavor.NativeCompatible {
		t.Skip("requires the native oracle and nativecompat")
	}
	world := t.TempDir()
	root := filepath.Join(world, "state")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv(flavor.EnvHome, root)
	t.Setenv("PATH", filepath.Join(world, "bin"))
	runNativeStatus := func(t *testing.T, status int, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), native, args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+world, "TMT_HOME="+root,
			"XDG_CONFIG_HOME="+filepath.Join(world, "config"), "PATH="+clitest.ToolPath)
		for _, key := range []string{"TMUX", "TMUX_PANE", "TMT_PTY_PANE", "TMT_PTY_SOCKET",
			"FIXTURE_PANE_OK", "FIXTURE_PANE_CHANGED", "FIXTURE_PANE_MISSING"} {
			if value := os.Getenv(key); value != "" {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
		}
		cmd.Dir = world
		data, err := clitest.Output(cmd)
		gotStatus := 0
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("native %q: %v", args, err)
			}
			gotStatus = exit.ExitCode()
		}
		if gotStatus != status || stderr.Len() != 0 {
			t.Fatalf("native %q exited %d, want %d: %s, %s", args, gotStatus, status, data, &stderr)
		}
		return data
	}
	runNative := func(t *testing.T, args ...string) []byte { return runNativeStatus(t, 0, args...) }
	marker := filepath.Join(world, "executed")
	for _, state := range []string{"ok", "changed", "missing", "runtime"} {
		name := "inventory-" + state
		path := filepath.Join(world, name)
		caps := map[string]any{
			"kind": "host", "name": name, "version": "1.2.3", "protocols": []int{1},
			"ops": []string{"snapshot"}, "paneId": map[string]string{"prefix": state + "-"},
			"callerEnv": []string{"FIXTURE_PANE_" + strings.ToUpper(state)}, "target": state + "{n}",
			"launch": []string{"fixture-open", "{session}", "{command}"},
		}
		if state == "runtime" {
			caps = map[string]any{"kind": "runtime", "name": name, "version": "2", "protocols": []int{1},
				"ops": []string{"locations"}, "executables": []string{"fixture-runtime"}}
		}
		declaration, err := json.Marshal(map[string]any{"ok": caps})
		if err != nil {
			t.Fatal(err)
		}
		locations, err := json.Marshal(map[string]any{"ok": map[string]any{
			"configDirs": []string{world}, "skills": filepath.Join(world, "skills"),
		}})
		if err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\n: > " + core.CommandWord(marker) + "\n" +
			`case "$3" in` + "\n" +
			"capabilities) printf '%s\\n' " + core.CommandWord(string(declaration)) + ";;\n" +
			"locations) printf '%s\\n' " + core.CommandWord(string(locations)) + ";;\nesac\n"
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		runNative(t, "driver", "install", path, "--yes", "--json")
		switch state {
		case "changed":
			if err := os.Chmod(path, 0600); err != nil {
				t.Fatal(err)
			}
		case "missing":
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(root, "drivers.json")
	saved, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	approved := saved
	var stdout, stderr bytes.Buffer
	args := []string{"driver", "ls", "--json"}
	if status := (application{}).run(t.Context(), args, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
		t.Fatalf("listing exit %d: %s, %s", status, &stdout, &stderr)
	}
	var got struct{ Drivers []map[string]any }
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	data := runNative(t, args...)
	var want struct{ Drivers []map[string]any }
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Go inventory %s differs from native %s", &stdout, data)
	}
	if len(got.Drivers) != 4 {
		t.Fatalf("inventory: %+v", got)
	}
	for i, state := range []string{"changed", "missing", "ok", "ok"} {
		if got.Drivers[i]["state"] != state {
			t.Fatalf("inventory row %d: %+v", i, got.Drivers[i])
		}
	}
	if row := got.Drivers[3]; row["kind"] != "runtime" || row["claims"] != true {
		t.Fatalf("runtime inventory: %+v", row)
	}
	t.Run("templates", func(t *testing.T) {
		for _, tc := range []struct {
			name, caller                    string
			pty, tmux, ok, changed, missing bool
			ambiguous                       bool
		}{
			{name: "plain"},
			{name: "external", caller: "inventory-ok", ok: true},
			{name: "missing", caller: "inventory-missing", missing: true},
			{name: "nested", caller: "tmux", ok: true, tmux: true},
			{name: "pty nested", caller: "pty", pty: true, tmux: true},
			{name: "two external", ok: true, changed: true, tmux: true, ambiguous: true},
			{name: "pty and external", pty: true, ok: true, ambiguous: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for key, set := range map[string]bool{
					"TMUX_PANE": tc.tmux, "TMT_PTY_PANE": tc.pty,
					"FIXTURE_PANE_OK": tc.ok, "FIXTURE_PANE_CHANGED": tc.changed,
					"FIXTURE_PANE_MISSING": tc.missing,
				} {
					value := ""
					if set {
						value = "advisory-only"
					}
					t.Setenv(key, value)
				}
				args := []string{"host", "templates", "--json"}
				var out, stderr bytes.Buffer
				if status := (application{}).run(t.Context(), args, &out, &stderr); status != 0 || stderr.Len() != 0 {
					t.Fatalf("templates exit %d: %s, %s", status, &out, &stderr)
				}
				var got, want map[string]any
				if err := json.Unmarshal(out.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				expected := runNative(t, args...)
				if err := json.Unmarshal(expected, &want); err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("Go templates %s differ from native %s (%v)", &out, expected, err)
				}
				callerHost, present := got["callerHost"]
				if present == tc.ambiguous || tc.caller != "" && callerHost != tc.caller ||
					tc.caller == "" && callerHost != nil {
					t.Fatalf("callerHost = %#v, present=%t", callerHost, present)
				}
				var hosts hostListReport
				if err := json.Unmarshal(out.Bytes(), &hosts); err != nil || len(hosts.Hosts) != 5 {
					t.Fatalf("invalid template rows: %s (%v)", &out, err)
				}
				for i, row := range hosts.Hosts[2:] {
					if state := []string{"changed", "missing", "ok"}[i]; row.State != state ||
						(row.Launch != nil) != (state == "ok") {
						t.Fatalf("external template row %d: %+v", i, row)
					}
				}
			})
		}
	})
	t.Run("invalid stored launch", func(t *testing.T) {
		invalid := bytes.ReplaceAll(saved, []byte(`"{command}"`), []byte(`"{command}", "{command}"`))
		if bytes.Equal(invalid, saved) {
			t.Fatal("fixture did not contain the recorded launch placeholder")
		}
		if err := os.WriteFile(registry, invalid, 0600); err != nil {
			t.Fatal(err)
		}
		saved = invalid
		args := []string{"host", "templates", "--json"}
		var out, stderr bytes.Buffer
		if status := (application{}).run(t.Context(), args, &out, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("templates exit %d: %s, %s", status, &out, &stderr)
		}
		var got, want hostListReport
		expected := runNative(t, args...)
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(expected, &want); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("Go templates %s differ from native %s (%v)", &out, expected, err)
		}
		if len(got.Hosts) != 5 || got.Hosts[4].State != "ok" || got.Hosts[4].Launch != nil {
			t.Fatalf("invalid stored launch exposed: %s", &out)
		}
	})
	if current, err := os.ReadFile(registry); err != nil || !bytes.Equal(current, saved) {
		t.Fatalf("inventory changed the registry: %v", err)
	}
	for _, name := range []string{marker, filepath.Join(root, flavor.DatabaseName)} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Fatalf("listing touched %s: %v", name, err)
		}
	}
	t.Run("identity names", func(t *testing.T) {
		// This name pre-dates the approval. It remains a legacy selector.
		if err := os.Remove(registry); err != nil {
			t.Fatal(err)
		}
		var made struct{ Identity identityDocument }
		if err := json.Unmarshal(runNative(t, "identity", "create", "ok1", "--json"), &made); err != nil || made.Identity.ID == "" {
			t.Fatalf("create legacy identity: %+v (%v)", made, err)
		}
		if err := os.WriteFile(registry, approved, 0600); err != nil {
			t.Fatal(err)
		}
		runGo := func(status int, args ...string) []byte {
			t.Helper()
			var out, stderr bytes.Buffer
			if actual := (application{}).run(t.Context(), args, &out, &stderr); actual != status || stderr.Len() != 0 {
				t.Fatalf("Go %q exited %d, want %d: %s, %s", args, actual, status, &out, &stderr)
			}
			return out.Bytes()
		}
		for _, name := range []string{"ok1", "changed1", "missing1"} {
			args := []string{"identity", "create", name, "--json"}
			var got, want map[string]any
			goErr := json.Unmarshal(runGo(1, args...), &got)
			nativeErr := json.Unmarshal(runNativeStatus(t, 1, args...), &want)
			if goErr != nil || nativeErr != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("name %q refusal: Go=%v (%v), native=%v (%v)", name, got, goErr, want, nativeErr)
			}
		}
		args := []string{"identity", "show", "ok1", "--json"}
		for _, data := range [][]byte{runGo(0, args...), runNative(t, args...)} {
			var shown struct{ Identity identityDocument }
			if err := json.Unmarshal(data, &shown); err != nil || shown.Identity.ID != made.Identity.ID {
				t.Fatalf("legacy identity: %s (%v), want %s", data, err, made.Identity.ID)
			}
		}
		for _, name := range []string{"changed1", "missing1"} {
			args := []string{"mv", "ok1", name, "--json"}
			var got, want map[string]any
			goErr := json.Unmarshal(runGo(1, args...), &got)
			nativeErr := json.Unmarshal(runNativeStatus(t, 1, args...), &want)
			if goErr != nil || nativeErr != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("rename %q refusal: Go=%v (%v), native=%v (%v)", name, got, goErr, want, nativeErr)
			}
		}
		runGo(0, "mv", "ok1", "Legacy worker", "--json")
		var renamed struct{ Identity identityDocument }
		if err := json.Unmarshal(runGo(0, "identity", "show", "Legacy worker", "--json"), &renamed); err != nil ||
			renamed.Identity.ID != made.Identity.ID {
			t.Fatalf("legacy rename selected a different identity: %+v (%v)", renamed, err)
		}
		if _, err := os.Lstat(marker); !os.IsNotExist(err) {
			t.Fatalf("name selection ran a driver: %v", err)
		}
	})
	t.Run("approval withdrawal", func(t *testing.T) {
		// Native remembers removal of a shipped name even for a path approval.
		input := bytes.ReplaceAll(approved, []byte(`"inventory-ok"`), []byte(`"herdr"`))
		for _, name := range []string{"herdr", "inventory-runtime", "Inventory-missing"} {
			args := []string{"driver", "rm", name, "--json"}
			status := 0
			if name == "Inventory-missing" {
				status = 1
			}
			if err := os.WriteFile(registry, input, 0600); err != nil {
				t.Fatal(err)
			}
			expectedOutput := runNativeStatus(t, status, args...)
			expected, err := os.ReadFile(registry)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(registry, input, 0600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if actual := (application{}).run(t.Context(), args, &out, &stderr); actual != status || stderr.Len() != 0 ||
				!bytes.Equal(out.Bytes(), expectedOutput) {
				t.Fatalf("withdraw %q exit %d: %s, %s; native: %s", name, actual, &out, &stderr, expectedOutput)
			}
			actual, err := os.ReadFile(registry)
			if err != nil {
				t.Fatal(err)
			}
			if status != 0 && !bytes.Equal(actual, input) {
				t.Fatalf("missing exact approval %q rewrote the registry", name)
			}
			var got, want map[string]any
			goErr := json.Unmarshal(actual, &got)
			nativeErr := json.Unmarshal(expected, &want)
			if goErr != nil || nativeErr != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("withdraw %q registry: Go=%s (%v), native=%s (%v)", name, actual, goErr, expected, nativeErr)
			}
		}
		if _, err := os.Lstat(marker); !os.IsNotExist(err) {
			t.Fatalf("withdrawing approval ran a driver: %v", err)
		}
	})
}

func TestExtensionListingUsesPrivatePrefixReceipts(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(world, "extension prefix")
	coreRoot := filepath.Join(world, "core")
	claudeHome := filepath.Join(world, "fake-claude")
	bin, alias, foreign := filepath.Join(prefix, "bin"), filepath.Join(world, "alias"), filepath.Join(world, "foreign")
	const id = "bc28fd01-3800-4b38-aca7-feba6407cfec"
	opsRoot := filepath.Join(prefix, "lib", "tmt-ops")
	opsRelease := filepath.Join(opsRoot, "releases", id)
	remoteRoot := filepath.Join(prefix, "lib", "tmt-remote")
	for _, path := range []string{bin, alias, foreign, opsRelease, remoteRoot, claudeHome} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path string, body []byte, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, body, mode); err != nil {
			t.Fatal(err)
		}
	}
	link := func(destination, name string) {
		t.Helper()
		if err := os.Symlink(destination, name); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(world, "executed")
	script := []byte("#!/bin/sh\n: > " + core.CommandWord(marker) + "\n")
	hashes := map[string]string{}
	for _, name := range []string{"LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt", "tmt-ops", "TMT-USES.json"} {
		body, mode := []byte("private inventory fixture"), os.FileMode(0600)
		switch name {
		case "tmt-ops":
			body, mode = script, 0700
		case "TMT-USES.json":
			body = []byte("{\"version\":1,\"uses\":[{\"feature\":\"attention\",\"label\":\"Board\",\"extension\":\"digest\",\"requires\":\">=0.0.1\"}]}")
		}
		write(filepath.Join(opsRelease, name), body, mode)
		hashes[name] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	const version = "1.2.3-alpha.4"
	receipt, err := json.Marshal(map[string]any{
		"schema_version": 1, "release_id": id, "prefix": prefix, "version": version, "channel": "alpha", "pinned_version": version,
		"archive": "tmt-ops-" + target + ".tar.gz", "archive_sha256": strings.Repeat("0", 64), "target": target,
		"source": "local-archive", "file_sha256": hashes,
	})
	if err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(opsRelease, "receipt.json")
	write(receiptPath, receipt, 0600)
	link(filepath.Join("releases", id), filepath.Join(opsRoot, "current"))
	link("../lib/tmt-ops/current/tmt-ops", filepath.Join(bin, "tmt-ops"))
	link(filepath.Join(bin, "tmt-ops"), filepath.Join(alias, "tmt-ops"))
	link(filepath.Join("releases", id), filepath.Join(remoteRoot, "current"))
	write(filepath.Join(foreign, "tmt-ops"), script, 0700)
	write(filepath.Join(bin, "tmt-colab"), script, 0700)
	search := strings.Join([]string{bin, alias, foreign, foreign}, string(os.PathListSeparator))
	t.Setenv("HOME", world)
	t.Setenv(flavor.EnvHome, coreRoot)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeHome)
	t.Setenv("PATH", search)
	var publisherCalls []string
	opsLatest := version
	publisher := func(_ context.Context, product string, channel release.NativeChannel) (string, error) {
		publisherCalls = append(publisherCalls, product+"/"+string(channel))
		switch product {
		case "ops":
			return opsLatest, nil
		case "remote":
			return "", errors.New("fixture publisher unavailable")
		case "colab", "digest":
			return "1.9.0-alpha.1", nil
		default:
			t.Fatalf("unexpected publisher product %q", product)
			return "", nil
		}
	}
	app := application{extensionLatest: publisher}
	runGo := func(args []string) []byte {
		t.Helper()
		var out, stderr bytes.Buffer
		if status := app.run(t.Context(), args, &out, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("Go extension ls exit %d stdout=%q stderr=%q", status, &out, &stderr)
		}
		return out.Bytes()
	}
	args := []string{"extension", "ls", "--prefix", prefix}
	goJSON := runGo(append(slices.Clone(args), "--json"))
	var report extensionListReport
	if err := json.Unmarshal(goJSON, &report); err != nil || len(report.Extensions) != 4 {
		t.Fatalf("listing = %s (%v)", goJSON, err)
	}
	ops, remote, colab, digest := report.Extensions[0], report.Extensions[1], report.Extensions[2], report.Extensions[3]
	if !ops.Installed || ops.Missing || ops.Version == nil || *ops.Version != version || ops.Channel == nil || *ops.Channel != "alpha" ||
		ops.Pinned == nil || *ops.Pinned != version || !slices.Equal(ops.ShadowedBy, []string{filepath.Join(foreign, "tmt-ops")}) ||
		len(ops.Uses) != 1 || ops.Uses[0].Available {
		t.Fatalf("managed row = %+v", ops)
	}
	if remote.Status != "partiallyRemoved" || remote.Missing || colab.Status != "unmanaged" || colab.Missing ||
		!digest.Missing || digest.Installed {
		t.Fatalf("unexpected prefix inventory: %s", goJSON)
	}
	goHuman := runGo(args)
	if !bytes.Contains(goHuman, []byte(version+" (pinned "+version+")")) ||
		!bytes.Contains(goHuman, []byte("Board needs the Digest extension")) {
		t.Fatalf("missing human receipt detail: %s", goHuman)
	}
	compareNative := func(goJSON, goHuman []byte) {
		t.Helper()
		native := os.Getenv("TMT_GO_PARITY_NATIVE")
		if !flavor.NativeCompatible || native == "" {
			return
		}
		env := append(tmuxtest.GuardEnv(), "HOME="+world, "TMT_HOME="+coreRoot, "TMT_GO_HOME="+coreRoot,
			"XDG_CONFIG_HOME="+filepath.Join(world, "xdg"), "CLAUDE_CONFIG_DIR="+claudeHome, "PATH="+search)
		runNative := func(args []string) []byte {
			t.Helper()
			got, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{Path: native, Args: args, Env: env, Dir: world,
				Timeout: 8 * time.Second, MaxOut: 32 << 10})
			if err != nil || got.ExitCode != 0 || len(got.Stderr) != 0 {
				t.Fatalf("native extension ls exit %d stdout=%q stderr=%q (%v)", got.ExitCode, got.Stdout, got.Stderr, err)
			}
			return got.Stdout
		}
		var got, want any
		wantJSON := runNative(append(slices.Clone(args), "--json"))
		if err := json.Unmarshal(goJSON, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(wantJSON, &want); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("Go JSON: %s\nnative JSON: %s (%v)", goJSON, wantJSON, err)
		}
		if wantHuman := runNative(args); !bytes.Equal(goHuman, wantHuman) {
			t.Fatalf("Go listing:\n%s\nnative listing:\n%s", goHuman, wantHuman)
		}
	}
	compareNative(goJSON, goHuman)
	if len(publisherCalls) != 0 {
		t.Fatal("ordinary listing contacted the fixture publisher")
	}
	t.Setenv("PATH", strings.Join([]string{bin, alias}, string(os.PathListSeparator)))
	check := append(slices.Clone(args), "--check")
	checked := runGo(append(slices.Clone(check), "--json"))
	if err := json.Unmarshal(checked, &report); err != nil ||
		!slices.Equal(publisherCalls, []string{"ops/alpha", "remote/alpha", "colab/alpha", "digest/alpha"}) {
		t.Fatalf("checked inventory requests %q: %s (%v)", publisherCalls, checked, err)
	}
	var updates []string
	for _, row := range report.Extensions {
		updates = append(updates, row.Update)
	}
	if !slices.Equal(updates, []string{"current", "unknown", "available", "available"}) ||
		!slices.ContainsFunc(report.Guidance.Actions, func(action extensionAction) bool { return action.ID == "ops-ui" }) {
		t.Fatalf("fixture publisher updates or guidance = %s", checked)
	}
	checkedHuman := runGo(check)
	for _, status := range []string{"current", "unknown", "available"} {
		if !bytes.Contains(checkedHuman, []byte("update: "+status)) {
			t.Fatalf("missing %s from human update column: %s", status, checkedHuman)
		}
	}
	opsLatest = "1.2.3-alpha.5"
	if err := json.Unmarshal(runGo(append(slices.Clone(check), "--json")), &report); err != nil ||
		report.Extensions[0].Update != "available" ||
		slices.ContainsFunc(report.Guidance.Actions, func(action extensionAction) bool { return action.ID == "ops-ui" }) {
		t.Fatal("a newer published release did not change the installed product's update status")
	}
	t.Setenv("PATH", search)
	executable := filepath.Join(opsRelease, "tmt-ops")
	damaged := append(bytes.Clone(script), []byte("# changed private fixture\n")...)
	write(executable, damaged, 0700)
	damagedJSON := runGo(append(slices.Clone(args), "--json"))
	if err := json.Unmarshal(damagedJSON, &report); err != nil || report.Extensions[0].Status != "repairRequired" ||
		report.Extensions[0].Installed || !strings.Contains(report.Extensions[0].Hint, "<original-archive>") {
		t.Fatalf("owned damaged release did not receive archive repair guidance: %s", damagedJSON)
	}
	compareNative(damagedJSON, runGo(args))
	if err := os.Chmod(opsRelease, 0770); err != nil {
		t.Fatal(err)
	}
	unsafeJSON := runGo(append(slices.Clone(args), "--json"))
	if err := json.Unmarshal(unsafeJSON, &report); err != nil || report.Extensions[0].Installed ||
		report.Extensions[0].Status != "invalid" || strings.Contains(report.Extensions[0].Hint, "--repair") {
		t.Fatalf("unsafe release received repair guidance: %s", unsafeJSON)
	}
	compareNative(unsafeJSON, runGo(args))
	if got, err := os.ReadFile(executable); err != nil || !bytes.Equal(got, damaged) {
		t.Fatal("extension listing changed the damaged executable")
	}
	write(executable, script, 0700)
	if err := os.Chmod(opsRelease, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		field  string
		value  any
		raw    string
		detail string
	}{
		{name: "size bound", raw: strings.Repeat(" ", 1<<20), detail: "File exceeds the input bound."},
		{name: "trailing document", raw: `{} {}`, detail: "Invalid or excessive PR metadata JSON."},
		{name: "syntax", raw: `{"schema_version":`, detail: "Invalid or excessive PR metadata JSON."},
		{name: "duplicate key", raw: `{"source":{"kind":"one","kind":"two"}}`, detail: "Invalid or excessive PR metadata JSON."},
		{name: "reserved key", raw: `{"$serde_json::private::Number":"1"}`, detail: "Invalid or excessive PR metadata JSON."},
		{name: "nesting bound", raw: strings.Repeat("[", 13) + "0" + strings.Repeat("]", 13), detail: "Invalid or excessive PR metadata JSON."},
		{name: "non-object", raw: `[]`, detail: "Native receipt ownership does not match its installation."},
		{name: "schema", field: "schema_version", value: 2, detail: "Native receipt ownership does not match its installation."},
		{name: "owner", field: "release_id", value: "different", detail: "Native receipt ownership does not match its installation."},
		{name: "owner field type", field: "prefix", value: 2, detail: "Invalid native installation receipt."},
		{name: "archive digest", field: "archive_sha256", value: "bad", detail: "Native receipt digest or pin metadata is invalid."},
		{name: "version", field: "version", value: "1.02.3", detail: "Invalid installed version."},
		{name: "channel", field: "channel", value: "beta", detail: "Invalid installed channel."},
		{name: "pin", field: "pinned_version", value: false, detail: "Invalid installed pin."},
		{name: "state", field: "pinned_version", value: "1.2.3", detail: "Installed version, channel and pin disagree."},
		{name: "provenance", field: "source", value: "unverified", detail: "Invalid native release provenance."},
		{name: "PR provenance", field: "channel", value: "pr12", detail: "Native PR channel requires matching Actions provenance."},
		{name: "missing digests", field: "file_sha256", value: nil, detail: "Missing installed file digests."},
		{name: "CLI requirement", field: "requires_cli", value: "<1.2.3", detail: "Invalid installed CLI requirement."},
		{name: "digest inventory", field: "file_sha256", value: map[string]string{}, detail: "Unexpected installed file digest inventory."},
		{name: "individual digest", field: "file_sha256.LICENSE", value: false, detail: "Invalid installed file digest."},
		{name: "bundled skill", field: "file_sha256.skills/tool/readme.md", value: strings.Repeat("0", 64), detail: "Each bundled agent skill needs a SKILL.md and at most 64 files."},
		{name: "target field", field: "target", value: nil, detail: "Invalid native installation receipt."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.raw)
			if tc.field != "" {
				var fields map[string]any
				if err := json.Unmarshal(receipt, &fields); err != nil {
					t.Fatal(err)
				}
				if key, ok := strings.CutPrefix(tc.field, "file_sha256."); ok {
					fields["file_sha256"].(map[string]any)[key] = tc.value
				} else {
					fields[tc.field] = tc.value
				}
				var err error
				body, err = json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
			}
			write(receiptPath, body, 0600)
			got := runGo(append(slices.Clone(args), "--json"))
			var report extensionListReport
			if err := json.Unmarshal(got, &report); err != nil {
				t.Fatal(err)
			}
			row := report.Extensions[0]
			if row.Status != "invalid" || row.Installed || row.Detail != tc.detail || strings.Contains(row.Hint, "--repair") {
				t.Fatalf("malformed receipt = %+v, want invalid with %q", row, tc.detail)
			}
			compareNative(got, runGo(args))
			if stored, err := os.ReadFile(receiptPath); err != nil || !bytes.Equal(stored, body) {
				t.Fatalf("listing changed malformed receipt: %v", err)
			}
		})
	}
	write(receiptPath, receipt, 0600)
	write(filepath.Join(foreign, "claude"), script, 0700)
	if err := json.Unmarshal(runGo(append(slices.Clone(args), "--json")), &report); err != nil ||
		!slices.ContainsFunc(report.Guidance.Actions, func(action extensionAction) bool {
			return action.ID == "run-agent" && slices.Equal(action.Args, []string{flavor.Binary, "run", "claude"})
		}) {
		t.Fatal("the fake executable did not supply native run guidance")
	}
	link("../lib/tmt-remote/current/tmt-remote", filepath.Join(bin, "tmt-remote"))
	if err := json.Unmarshal(runGo(append(slices.Clone(args), "--json")), &report); err != nil ||
		report.Extensions[1].Installed || report.Extensions[1].Status != "invalid" {
		t.Fatal("a dangling managed activation acquired installed status")
	}
	if got, err := os.ReadFile(receiptPath); err != nil || !bytes.Equal(got, receipt) {
		t.Fatalf("listing changed receipt: %v", err)
	}
	for _, path := range []string{marker, coreRoot} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("listing unexpectedly created %q: %v", path, err)
		}
	}
}
