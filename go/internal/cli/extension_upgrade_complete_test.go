package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const completePlanMissingOps = `{"product":"ops","action":"install","channel":"alpha","version":"1.2.3-alpha.4","status":"pending","selected":true,"hint":"fixture"}`
const completePlanMissingDigest = `{"product":"digest","action":"skills","version":"1.2.3-alpha.4","status":"pending","selected":false,"hint":"fixture"}`
const completePlanClaude = `{"provider":"claude","status":"pending","selected":true,"hint":"fixture","skills":[{"b":true,"a":2}],"hooks":[{"n":9007199254740993,"rate":1.0},false]}`
const completePlanNext = `{"provider":"unknown","status":"needsApproval","selected":false,"hint":"fixture","message":"approval"}`
const completePlanInstalled = `{"products":[{"product":"colab","status":"failed","version":{"a":1.0,"b":2},"error":{"code":"fixture","message":"failed"}}],"pending":[{"product":"remote","version":"1.2.3","selected":"1.2.4"}]}`

func completePlanFixture(installed, missing, providers string) string {
	return fmt.Sprintf(`{"version":2,"installed":%s,"missing":[%s],"providers":[%s]}`, installed, missing, providers)
}

func TestDecodeCompleteExtensionUpgradePlanNativeBounds(t *testing.T) {
	// Matches upgrade_all/complete/tests.rs protocol refusal cases, including
	// the v2 row caps and the serde_json container depth and arbitrary-precision numbers.
	minimal := completePlanFixture(emptyExtensionPlan, "", "")
	plan := completePlanFixture(completePlanInstalled, completePlanMissingOps, completePlanClaude)
	atByteLimit := minimal + strings.Repeat(" ", extensionUpgradePlanLimit-len(minimal))
	knownCase := strings.Replace(completePlanClaude, "claude", "CLAUDE", 1)
	nonASCII := strings.Replace(completePlanClaude, "claude", "muſe", 1)
	number := func(value string) string { return strings.Replace(plan, "9007199254740993", value, 1) }
	providers := func(n int) string {
		rows := make([]string, n)
		for i := range rows {
			rows[i] = strings.Replace(completePlanNext, "unknown", fmt.Sprintf("other-%d", i), 1)
		}
		return strings.Join(rows, ",")
	}
	nested := func(n int) string {
		return strings.Replace(plan, `{"n":9007199254740993,"rate":1.0}`, strings.Repeat("[", n)+"0"+strings.Repeat("]", n), 1)
	}
	version := func(n int) string { return strings.Replace(plan, "1.2.3-alpha.4", strings.Repeat("v", n), 1) }
	for _, tc := range []struct {
		name, input string
		valid       bool
	}{
		{"minimal", minimal, true},
		{"full", plan, true},
		{"exact byte limit", atByteLimit, true},
		{"over byte limit", atByteLimit + " ", false},
		{"version 2 float", strings.Replace(plan, `"version":2`, `"version":2.0`, 1), false},
		{"last duplicate key", strings.Replace(plan, `"version":2`, `"version":0,"version":2`, 1), true},
		{"unknown top-level key", strings.Replace(plan, `"version":2`, `"extra":false,"version":2`, 1), false},
		{"legacy installed refusal", completePlanFixture(`{"products":[],"pending":[{"product":"ops","version":"../bad","selected":"1.2.3"}]}`, "", ""), false},
		{"missing is an array", strings.Replace(minimal, `"missing":[]`, `"missing":null`, 1), false},
		{"providers is an array", strings.Replace(minimal, `"providers":[]`, `"providers":{}`, 1), false},
		{"duplicate product", completePlanFixture(emptyExtensionPlan, completePlanMissingOps+","+completePlanMissingOps, ""), false},
		{"unknown product key", strings.Replace(plan, `"action":"install"`, `"action":"install","archive":"unexpected"`, 1), false},
		{"wrong channel", strings.Replace(plan, `"channel":"alpha"`, `"channel":"stable"`, 1), false},
		{"unknown pending provider", strings.Replace(plan, `"provider":"claude"`, `"provider":"unknown"`, 1), false},
		{"unknown unselected provider", completePlanFixture(emptyExtensionPlan, "", completePlanNext), true},
		{"unknown selected provider", completePlanFixture(emptyExtensionPlan, "", strings.Replace(completePlanNext, "false", "true", 1)), false},
		{"duplicate provider", completePlanFixture(emptyExtensionPlan, "", completePlanClaude+","+completePlanClaude), false},
		{"known provider ASCII fold", completePlanFixture(emptyExtensionPlan, "", completePlanClaude+","+knownCase), true},
		{"provider Unicode confusable", completePlanFixture(emptyExtensionPlan, "", nonASCII), false},
		{"provider hooks wrong type", strings.Replace(plan, `"hooks":[{"n":9007199254740993,"rate":1.0},false]`, `"hooks":null`, 1), false},
		{"16 provider rows", completePlanFixture(emptyExtensionPlan, "", providers(16)), true},
		{"17 provider rows", completePlanFixture(emptyExtensionPlan, "", providers(17)), false},
		{"128 byte version", version(128), true},
		{"129 byte version", version(129), false},
		{"127 containers", nested(123), true},
		{"128 containers", nested(124), false},
		{"over-depth duplicate value", strings.Replace(minimal, `"version":2`,
			`"version":`+strings.Repeat("[", 127)+"0"+strings.Repeat("]", 127)+`,"version":2`, 1), false},
		{"64-bit unsigned number", number("18446744073709551615"), true},
		{"arbitrary-precision exponent", number("1e309"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := decodeCompleteExtensionUpgradePlan([]byte(tc.input)); (got != nil) != tc.valid {
				t.Fatalf("native admission = %t, got %t", tc.valid, got != nil)
			}
		})
	}
}

func TestCompleteExtensionUpgradePlanSameNativeScope(t *testing.T) {
	missing := completePlanMissingOps + "," + completePlanMissingDigest
	providers := completePlanClaude + "," + completePlanNext
	input := completePlanFixture(completePlanInstalled, missing, providers)
	read := func(in string) *completeExtensionUpgradePlan {
		t.Helper()
		p := decodeCompleteExtensionUpgradePlan([]byte(in))
		if p == nil {
			t.Fatalf("rejected scope fixture: %s", in)
		}
		return p
	}
	frozen := read(input)
	spelled := read(strings.Replace(input, `"rate":1.0`, `"rate":1e+0`, 1))
	if !spelled.sameScope(read(strings.Replace(input, `"rate":1.0`, `"rate":1E0`, 1))) {
		t.Fatal("native exponent marker and sign normalization changed scope")
	}
	zero := read(strings.Replace(input, `"rate":1.0`, `"rate":0`, 1))
	if !zero.sameScope(read(strings.Replace(input, `"rate":1.0`, `"rate":-0`, 1))) {
		t.Fatal("native integer zero normalization changed scope")
	}
	for _, tc := range []struct {
		name, current string
		same          bool
	}{
		{"same document", input, true},
		{"other hints", strings.ReplaceAll(input, `"hint":"fixture"`, `"hint":"different"`), true},
		{"other selection", strings.ReplaceAll(input, `"selected":true`, `"selected":false`), true},
		{"other diagnostic", strings.Replace(input, `"message":"approval"`, `"message":"different"`, 1), true},
		{"equivalent scope object", strings.Replace(input, `{"b":true,"a":2}`, `{"a":2,"b":true}`, 1), true},
		{"last nested key wins", strings.Replace(input, `{"b":true,"a":2}`, `{"a":9,"a":2,"b":true}`, 1), true},
		{"equivalent failed installed version", strings.Replace(input, `{"a":1.0,"b":2}`, `{"b":2,"a":1.0}`, 1), true},
		{"preserve number spelling", strings.Replace(input, `"rate":1.0`, `"rate":1e0`, 1), false},
		{"numeric kind differs", strings.Replace(input, `"rate":1.0`, `"rate":1`, 1), false},
		{"wide integer differs", strings.Replace(input, "9007199254740993", "9007199254740992", 1), false},
		{"nested array order", strings.Replace(input, `[{"n":9007199254740993,"rate":1.0},false]`, `[false,{"n":9007199254740993,"rate":1.0}]`, 1), false},
		{"installed target differs", strings.Replace(input, `"selected":"1.2.4"`, `"selected":"1.2.5"`, 1), false},
		{"failed installed version differs", strings.Replace(input, `{"a":1.0,"b":2}`, `{"a":1,"b":2}`, 1), false},
		{"installed status differs", strings.Replace(input, `"status":"failed","version":{"a":1.0,"b":2}`, `"status":"unchanged","version":"2.0.0"`, 1), false},
		{"missing version differs", strings.Replace(input, "1.2.3-alpha.4", "1.2.3-alpha.5", 1), false},
		{"missing order", completePlanFixture(completePlanInstalled, completePlanMissingDigest+","+completePlanMissingOps, providers), false},
		{"provider order", completePlanFixture(completePlanInstalled, missing, completePlanNext+","+completePlanClaude), false},
		{"provider scope differs", strings.Replace(input, `"skills":[{"b":true,"a":2}]`, `"skills":[]`, 1), false},
		{"provider name differs", strings.Replace(input, `"provider":"claude"`, `"provider":"CLAUDE"`, 1), false},
		{"provider removed", completePlanFixture(completePlanInstalled, missing, completePlanClaude), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := frozen.sameScope(read(tc.current)); got != tc.same {
				t.Fatalf("native same scope = %t, got %t", tc.same, got)
			}
		})
	}
}

func TestPrepareCompleteExtensionProductsUsesInventoryAndNativeSkillDecisions(t *testing.T) {
	if flavor.Trial {
		t.Skip("installing the private fixture requires ordinary publication")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	prefix := filepath.Join(world, "private prefix's")
	if err := os.Rename(env["PREFIX"], prefix); err != nil {
		t.Fatal(err)
	}
	env["PREFIX"] = prefix
	root := home.Root{Dir: filepath.Join(env["HOME"], "state")}
	for key, value := range env {
		t.Setenv(key, value)
	}
	if err := os.Mkdir(env["CLAUDE_CONFIG_DIR"], 0700); err != nil {
		t.Fatal(err)
	}
	const current, next = "1.2.3-alpha.4", "1.2.3-alpha.5"
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	name := "tmt-ops-" + target + ".tar.gz"
	manifest, archive := privateExtensionArchive(t, "ops", name, target, current, "", map[string]string{
		"skills/example/SKILL.md":            "owned skill bytes",
		"skills/example/references/notes.md": "reference bytes",
	})
	for path, data := range map[string][]byte{name: archive, "manifest.json": manifest} {
		if err := os.WriteFile(filepath.Join(world, path), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, err = install.InstallLocalExtension(t.Context(), "ops", prefix, filepath.Join(world, name),
		filepath.Join(world, "manifest.json"), release.NativeAlpha, Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	writeExtensionPlanRelease(t, prefix, "remote", "tmt-remote", current, []byte("private pinned"))
	partial := writeExtensionPlanRelease(t, prefix, "colab", "tmt-colab", "", []byte("private partially removed"))
	if err := os.Remove(partial); err != nil {
		t.Fatal(err)
	}
	discoveries := make(map[string][]release.NativeChannel)
	var lock sync.Mutex
	latest := func(_ context.Context, product string, channel release.NativeChannel) (string, error) {
		lock.Lock()
		discoveries[product] = append(discoveries[product], channel)
		lock.Unlock()
		if product == "digest" {
			return next, nil
		}
		return current, nil
	}
	prepare := func(pinned bool, approved *completeExtensionUpgradePlan, discover extensionLatestVersion) *completeExtensionUpgradePlan {
		t.Helper()
		before := snapshotInstallFixture(t, world)
		plan := prepareCompleteExtensionProducts(t.Context(), root, prefix, pinned, approved, discover)
		if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatal("read-only offer planning changed the private files")
		}
		return plan
	}
	digestOffer := map[string]any{
		"product": "digest", "action": "install", "channel": "alpha", "version": next, "status": "pending",
		"selected": true, "hint": "tmt extension install digest --yes --prefix " + core.CommandWord(prefix),
	}
	opsOffer := map[string]any{
		"product": "ops", "action": "skills", "version": current, "status": "pending", "selected": true,
		"hint": "tmt extension install ops --yes --prefix " + core.CommandWord(prefix),
	}
	fresh := prepare(false, nil, latest)
	targets := extensionUpgradePlanTargets(fresh.installed)
	if targets["ops"].status != "unchanged" || targets["remote"].status != "skippedPinned" || targets["colab"].status != "failed" ||
		!reflect.DeepEqual(fresh.missing, []map[string]any{opsOffer, digestOffer}) ||
		!reflect.DeepEqual(discoveries, map[string][]release.NativeChannel{"ops": {release.NativeAlpha}, "digest": {release.NativeAlpha}}) {
		t.Fatalf("fresh installed=%+v missing=%+v discovery=%+v", targets, fresh.missing, discoveries)
	}

	never := func(context.Context, string, release.NativeChannel) (string, error) {
		panic("frozen or pinned planner reached discovery")
	}
	// Native complete.rs::read_from_approved consumes only the frozen targets,
	// even when the caller unchecked a previously offered item.
	digestOffer["selected"] = false
	wire, err := json.Marshal(map[string]any{"version": 2, "installed": fresh.installed, "missing": fresh.missing, "providers": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	frozen := decodeCompleteExtensionUpgradePlan(wire)
	if frozen == nil || !frozen.sameScope(prepare(false, frozen, never)) {
		t.Fatalf("frozen plan failed exact target replay: %s", wire)
	}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		executable, err := os.ReadFile(native)
		if err != nil {
			t.Fatal(err)
		}
		launcher := writeExtensionPlanRelease(t, prefix, "cli", flavor.Binary, "", executable)
		env["TMT_HOME"] = root.Dir
		for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
			env[name] = "http://127.0.0.1:1"
		}
		env["NO_PROXY"], env["no_proxy"] = "", ""
		environment := tmuxtest.GuardEnv()
		for key, value := range env {
			environment = append(environment, key+"="+value)
		}
		before := snapshotInstallFixture(t, world)
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: launcher, Dir: world, Env: environment,
			Args:  []string{"__native-upgrade-extensions", "--complete", "--plan", "--progress", "--json"},
			Stdin: wire, Timeout: 8 * time.Second, MaxOut: extensionUpgradePlanLimit,
		})
		if err != nil || result.ExitCode != 0 || result.Truncated || string(result.Stderr) != "{\"upgradePlan\":2}\n" {
			t.Fatalf("native frozen plan = %s %s (%v, exit %d)", result.Stdout, result.Stderr, err, result.ExitCode)
		}
		nativePlan := decodeCompleteExtensionUpgradePlan(result.Stdout)
		goPlan := prepare(false, frozen, never)
		if nativePlan == nil {
			t.Fatalf("invalid native offer document: %s", result.Stdout)
		}
		// Provider preparation belongs to a separate slice.
		nativePlan.providers = nil
		if !goPlan.sameScope(nativePlan) || !reflect.DeepEqual(goPlan.missing, nativePlan.missing) ||
			!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatalf("native %s; Go installed=%+v missing=%+v", result.Stdout, goPlan.installed, goPlan.missing)
		}
	}
	frozen.missing = frozen.missing[:1]
	refusal := prepare(false, frozen, never)
	if len(refusal.missing) != 2 || refusal.missing[1]["status"] != "failed" ||
		refusal.missing[1]["message"] != "Installation changed after approval; run tmt upgrade again." {
		t.Fatalf("absent frozen coordinate: %+v", refusal.missing)
	}
	offline := prepare(true, nil, never)
	if len(offline.missing) != 0 || len(offline.installed.Pending) != 0 || offline.installed.Products[0].Status != "notChecked" ||
		offline.installed.Products[0].Reason != "cliPinned" || offline.installed.Products[1].Status != "skippedPinned" {
		t.Fatalf("pinned offline plan: %+v", offline)
	}

	if _, err := install.InstallOwnedSkills(root, "ops", []install.OwnedSkill{
		{Name: "example", Files: []install.SkillFile{
			{Path: "SKILL.md", Content: "owned skill bytes"},
			{Path: "references/notes.md", Content: "reference bytes"},
		}},
	}, false); err != nil {
		t.Fatal(err)
	}
	digestOffer["selected"] = true
	withOwned := prepare(false, nil, latest)
	if !reflect.DeepEqual(withOwned.missing, []map[string]any{digestOffer}) {
		t.Fatalf("current owned bundle was offered again: %+v", withOwned.missing)
	}
	skillDir := filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills")
	if err := os.Rename(skillDir, skillDir+".fixture"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(skillDir+".fixture", skillDir); err != nil {
		t.Fatal(err)
	}
	if offer := prepare(false, nil, latest).missing; !reflect.DeepEqual(offer, []map[string]any{opsOffer, digestOffer}) {
		t.Fatalf("linked provider directory supplied current-skill evidence: %+v", offer)
	}
	if err := os.Remove(skillDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(skillDir+".fixture", skillDir); err != nil {
		t.Fatal(err)
	}
	source, err := os.Readlink(filepath.Join(skillDir, "example"))
	if err != nil {
		t.Fatal(err)
	}
	ref := filepath.Join(source, "references", "notes.md")
	if err := os.Remove(ref); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(source, "SKILL.md"), ref); err != nil {
		t.Fatal(err)
	}
	broken := prepare(false, nil, latest)
	if len(broken.missing) != 2 || broken.missing[0]["status"] != "failed" || broken.missing[0]["action"] != "install" ||
		broken.missing[0]["selected"] != false || broken.missing[0]["version"] != nil {
		t.Fatalf("linked store entry did not produce a failed offer: %+v", broken.missing)
	}
}

func TestPrepareCompleteExtensionProductsObservesPrefixOnce(t *testing.T) {
	prefix := t.TempDir()
	if err := os.Mkdir(filepath.Join(prefix, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	latest := func(_ context.Context, product string, channel release.NativeChannel) (string, error) {
		if channel != release.NativeAlpha {
			return "", fmt.Errorf("missing offer discovered %s", channel)
		}
		if product == "ops" {
			// This private external change happens after inventory selection.
			// Installed and missing rows must still describe the same snapshot.
			if err := os.WriteFile(filepath.Join(prefix, "bin", "tmt-ops"), []byte("fixture occupation"), 0600); err != nil {
				return "", err
			}
		}
		return "1.2.3-alpha.4", nil
	}
	plan := prepareCompleteExtensionProducts(t.Context(), home.Root{}, prefix, false, nil, latest)
	if len(plan.installed.Products) != 0 || len(plan.installed.Pending) != 0 || len(plan.missing) != 4 ||
		plan.missing[0]["product"] != "ops" || plan.missing[0]["status"] != "pending" {
		t.Fatalf("v2 offers mixed two inventories: %+v", plan)
	}
}
