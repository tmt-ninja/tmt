package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const completePlanMissingOps = `{"product":"ops","action":"install","channel":"alpha","version":"1.2.3-alpha.4","status":"pending","selected":true,"hint":"fixture"}`
const completePlanMissingDigest = `{"product":"digest","action":"skills","version":"1.2.3-alpha.4","status":"pending","selected":false,"hint":"fixture"}`
const completePlanClaude = `{"provider":"claude","status":"pending","selected":true,"hint":"fixture","skills":[{"b":true,"a":2}],"hooks":[{"n":9007199254740993,"rate":1.0},false]}`
const completePlanNext = `{"provider":"unknown","status":"needsApproval","selected":false,"hint":"fixture","message":"approval"}`
const completePlanInstalled = `{"products":[{"product":"page","status":"failed","version":{"a":1.0,"b":2},"error":{"code":"fixture","message":"failed"}}],"pending":[{"product":"remote","version":"1.2.3","selected":"1.2.4"}]}`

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

func TestPageReplacementScope(t *testing.T) {
	old := install.ExtensionInstallation{Channel: new("stable"), Version: new("1.0.0")}
	offer := pageReplacementOffer(t.Context(), old, install.ExtensionInstallation{Missing: true}, func(_ context.Context, product string, ch release.NativeChannel) (string, error) {
		if product != "page" || ch != release.NativeStable {
			t.Fatalf("discovery %s %s", product, ch)
		}
		return "2.0.0", nil
	})
	if !validCompleteMissingRow(offer) || offer["channel"] != "stable" || offer["version"] != "2.0.0" {
		t.Fatalf("stable offer %+v", offer)
	}
	for _, cause := range []error{context.DeadlineExceeded, errors.New(release.ErrNativePointerMissing.Error())} {
		failed := pageReplacementOffer(t.Context(), old, install.ExtensionInstallation{Missing: true}, func(context.Context, string, release.NativeChannel) (string, error) { return "", cause })
		if failed["status"] != "failed" || failed["message"] != cause.Error() {
			t.Errorf("masked lookup failure: %v", failed)
		}
	}
	waiting := pageReplacementOffer(t.Context(), old, install.ExtensionInstallation{Missing: true}, func(context.Context, string, release.NativeChannel) (string, error) {
		return "", release.ErrNativePointerMissing
	})
	if waiting["channel"] != "stable" || !validCompleteMissingRow(waiting) {
		t.Fatalf("stable channel lost: %v", waiting)
	}
	waiting["selected"] = true
	if validCompleteMissingRow(waiting) {
		t.Fatal("unpublished release selected")
	}
	p := &completeExtensionUpgradePlan{installed: &extensionUpgradePlan{}, missing: []map[string]any{offer}}
	for key, value := range map[string]string{"previous": "1.0.1", "channel": "alpha", "action": "resume"} {
		changed := p.withDefaults(true)
		changed.missing[0][key] = value
		if p.sameScope(changed) {
			t.Fatalf("approval survived changed %s", key)
		}
	}
	if p.withDefaults(false).missing[0]["selected"] != false {
		t.Fatal("replacement without consent")
	}
}

func TestPageReplacement(t *testing.T) {
	if flavor.Trial {
		t.Skip("requires ordinary installation")
	}
	// Feed the archive the actual package names. Inventing the destination
	// names here would hide a release that movePageSkills cannot use.
	const skillRoot = "../../../extensions/tmt-colab/skills"
	entries, err := os.ReadDir(skillRoot)
	if err != nil {
		t.Fatal(err)
	}
	bundle := make(map[string]string)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		body, err := os.ReadFile(filepath.Join(skillRoot, entry.Name(), "SKILL.md"))
		if err != nil {
			t.Fatal(err)
		}
		bundle["skills/"+entry.Name()+"/SKILL.md"] = string(body)
	}

	const current, next = "1.2.3-alpha.4", "1.2.3-alpha.5"
	for _, scenario := range []string{"ordinary", "interrupted", "pinned", "exact", "exact unpinned", "unpin", "resume exact", "changed pin", "edited", "foreign", "download failure", "damaged page", "occupied destination"} {
		t.Run(scenario, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, world)
			env["TMT_GO_HOME"] = env["TMT_HOME"]
			if !flavor.NativeCompatible {
				env["TMT_HOME"] = filepath.Join(world, "native")
			}
			for k, v := range env {
				t.Setenv(k, v)
			}
			root, prefix := home.Root{Dir: env["TMT_GO_HOME"]}, env["PREFIX"]
			pin := ""
			explicit := slices.Contains([]string{"exact", "exact unpinned", "unpin", "resume exact", "changed pin"}, scenario)
			if scenario == "pinned" || explicit && scenario != "exact unpinned" {
				pin = current
			}
			writeExtensionPlanRelease(t, prefix, "colab", "tmt-colab", pin, []byte("former command"))
			writeExtensionPlanRelease(t, prefix, "remote", "tmt-remote", current, []byte("remote"))
			if err := os.WriteFile(filepath.Join(prefix, "lib", "tmt-colab", "install.lock"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			input := []install.OwnedSkill{}
			for _, name := range []string{"tmt-colab", "tmt-design-system"} {
				input = append(input, install.OwnedSkill{Name: name, Files: []install.SkillFile{{Path: "SKILL.md", Content: "previous"}}})
			}
			links, err := install.InstallOwnedSkills(root, "colab", input, false)
			if err != nil || len(links) != 2 {
				t.Fatalf("skill fixture %v %v", links, err)
			}
			paths := map[string]string{}
			for _, link := range links {
				paths[link.Name] = link.Target
			}
			old := paths["tmt-colab"]
			data := filepath.Join(root.Dir, "colab")
			if err := os.MkdirAll(data, 0700); err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{"pages", "draft", "settings", "pairing"} {
				if err := os.WriteFile(filepath.Join(data, file), []byte(file), 0600); err != nil {
					t.Fatal(err)
				}
			}
			before := snapshotInstallFixture(t, data)
			switch scenario {
			case "occupied destination", "resume exact":
				if err := os.Symlink(data, filepath.Join(filepath.Dir(old), "tmt-page")); err != nil {
					t.Fatal(err)
				}
			case "edited":
				if err := os.WriteFile(filepath.Join(old, "SKILL.md"), []byte("edited"), 0600); err != nil {
					t.Fatal(err)
				}
			case "foreign":
				if err := os.Remove(old); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(data, old); err != nil {
					t.Fatal(err)
				}
			}
			plan := func(action string) *completeExtensionUpgradePlan {
				t.Helper()
				p := prepareCompleteExtensionProducts(t.Context(), root, prefix, false, nil, func(_ context.Context, product string, ch release.NativeChannel) (string, error) {
					if product == "page" && (action != "replace" || ch != release.NativeAlpha) {
						t.Errorf("unexpected discovery %s %s", action, ch)
					}
					return next, nil
				})
				wire, err := encodeCompleteExtensionUpgradePlan(p)
				approved := decodeCompleteExtensionUpgradePlan(wire)
				if err != nil || approved == nil || !approved.sameScope(prepareCompleteExtensionProducts(t.Context(), root, prefix, false, approved, nil)) {
					t.Fatalf("invalid frozen plan %s %v", wire, err)
				}
				if action == "pinned" {
					for _, v := range approved.orderedInstalledRows() {
						row := v.(orderedDocument)
						if row.get("product") == "page" && row.get("status") == "skippedPinned" && strings.Contains(row.get("message").(string), "colab "+current) && strings.Contains(row.get("message").(string), flavor.Binary+" extension upgrade page --to") {
							return approved
						}
					}
					t.Fatalf("missing pin %s", wire)
				}
				for _, row := range approved.missing {
					if row["product"] == "page" && row["action"] == action && row["previous"] == current && row["version"] == next {
						approved.missing = []map[string]any{row}
						return approved
					}
				}
				t.Fatalf("missing offer %s", wire)
				return nil
			}
			if scenario == "pinned" {
				approved := plan("pinned")
				r := upgradeReport{launcher: flavor.Binary}
				r.recordCompleteUpgrade(completeUpgradeWithoutConsent(approved))
				for _, asJSON := range []bool{false, true} {
					var out bytes.Buffer
					if code := r.publish(&out, &out, asJSON); code != 0 || !strings.Contains(out.String(), flavor.Binary+" extension upgrade page --to") || !strings.Contains(out.String(), "--unpin") {
						t.Errorf("pinned upgrade %d %s", code, &out)
					}
				}
				app := application{}
				for _, args := range [][]string{{"ls"}, {"ls", "--json"}, {"install", "page", "--to", next, "--yes"}, {"upgrade", "page", "--yes"}} {
					var out bytes.Buffer
					status := app.run(t.Context(), append(append([]string{"extension"}, args...), "--prefix", prefix), &out, &out)
					if (status == 0) != (args[0] == "ls") || !strings.Contains(out.String(), flavor.Binary+" extension upgrade page --to") || !strings.Contains(out.String(), "--unpin") || !install.ReadExtensionInstallation(prefix, "page", Version).Missing {
						t.Fatalf("%v: %d %s", args, status, &out)
					}
				}
				return
			}
			if scenario == "ordinary" {
				saved := snapshotInstallFixture(t, world)
				waiting := prepareCompleteExtensionProducts(t.Context(), root, prefix, false, nil, func(_ context.Context, product string, _ release.NativeChannel) (string, error) {
					if product == "page" {
						return "", release.ErrNativePointerMissing
					}
					return next, nil
				})
				if waiting.missing[0]["status"] != "unpublished" || !reflect.DeepEqual(snapshotInstallFixture(t, world), saved) {
					t.Fatal("publication gap changed the predecessor or skills")
				}
			}
			var p *completeExtensionUpgradePlan
			if !explicit {
				p = plan("replace")
			}
			calls := 0
			app := application{extensionAcquire: func(_ context.Context, product string, channel release.NativeChannel, exact, target string, _ func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
				calls++
				if scenario == "download failure" {
					return release.NativeReleaseEvidence{}, errors.New("fixture unavailable")
				}
				if scenario == "unpin" {
					if exact != "" {
						t.Fatalf("expected channel lookup, got %q", exact)
					}
					exact = next
				}
				if scenario == "changed pin" {
					file := filepath.Join(prefix, "lib", "tmt-colab", "current", "receipt.json")
					body, err := os.ReadFile(file)
					if err != nil {
						t.Fatal(err)
					}
					body = bytes.Replace(body, []byte(`"pinned_version":"`+current+`"`), []byte(`"pinned_version":null`), 1)
					if err := os.WriteFile(file, body, 0600); err != nil {
						t.Fatal(err)
					}
				}
				if product != "page" || channel != release.NativeAlpha || exact != next {
					t.Fatalf("unexpected request %s %s %s", product, channel, exact)
				}
				name := "tmt-page-" + target + ".tar.gz"
				manifest, archive := privateExtensionArchive(t, product, name, target, exact, "", bundle)
				evidence := release.NativeReleaseEvidence{Version: exact, Channel: channel, Target: target, ReleaseID: 42, ArchiveName: name, ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
				return evidence, checks.Verify(evidence, manifest, archive)
			}}
			if scenario == "interrupted" || scenario == "damaged page" {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				replacement := install.PageReplacement{Previous: current, Version: next, Channel: release.NativeAlpha}
				_, err := replacement.Apply(ctx, root, prefix, Version, app.extensionAcquire, func(event release.NativeProgress) {
					if event.Kind == "activated" {
						cancel()
					}
				})
				former, readErr := install.PreviousPageExtension(prefix)
				if !errors.Is(err, context.Canceled) || readErr != nil || former.Missing || install.ReadExtensionInstallation(prefix, "page", Version).Version == nil {
					t.Fatalf("interruption %v %v %+v", err, readErr, former)
				}
				p = plan("resume")
				if scenario == "damaged page" {
					if err := os.WriteFile(filepath.Join(prefix, "bin", "tmt-page"), []byte("changed"), 0700); err != nil {
						t.Fatal(err)
					}
				}
			}
			var status int
			if explicit {
				args := []string{"extension", "upgrade", "page", "--yes", "--prefix", prefix, "--json"}
				if scenario == "unpin" {
					args = append(args, "--unpin")
				} else {
					args = append(args, "--to", next)
				}
				var out bytes.Buffer
				if scenario == "resume exact" {
					if app.run(t.Context(), args, &out, &out) == 0 || install.ReadExtensionInstallation(prefix, "page", Version).Version == nil {
						t.Fatalf("interruption %s", &out)
					}
					if err := os.Remove(filepath.Join(filepath.Dir(old), "tmt-page")); err != nil {
						t.Fatal(err)
					}
					out.Reset()
				}
				status = app.run(t.Context(), args, &out, &out)
				page := install.ReadExtensionInstallation(prefix, "page", Version)
				if scenario == "changed pin" {
					former, err := install.PreviousPageExtension(prefix)
					if err != nil || former.Missing || former.Pinned != nil || status == 0 || !page.Missing || calls != 1 {
						t.Fatalf("pin change %v %+v %+v %s", err, former, page, &out)
					}
					return
				}
				if status != 0 || page.Version == nil || *page.Version != next || (scenario == "unpin") != (page.Pinned == nil) || page.Pinned != nil && *page.Pinned != next {
					t.Fatalf("replacement %+v %s", page, &out)
				}
			} else {
				result, applyErr := app.applyCompleteExtensionUpgradePlan(t.Context(), root, env["HOME"], prefix, p, nil)
				status, err = result.exitStatus(), applyErr
				if status != 0 {
					t.Logf("apply %+v", result)
				}
			}
			former, readErr := install.PreviousPageExtension(prefix)
			if err != nil || readErr != nil || calls != 1 || !reflect.DeepEqual(before, snapshotInstallFixture(t, data)) {
				t.Fatalf("apply %v %v calls %d %+v", err, readErr, calls, status)
			}
			if scenario == "download failure" {
				if former.Missing || status == 0 || !install.ReadExtensionInstallation(prefix, "page", Version).Missing {
					t.Fatalf("failed download %+v", status)
				}
				return
			}
			if scenario == "damaged page" {
				if former.Missing || status == 0 {
					t.Fatalf("removed old command despite damage %+v", status)
				}
				return
			}
			if scenario == "occupied destination" {
				dest, err := os.Readlink(filepath.Join(filepath.Dir(old), "tmt-page"))
				if err != nil || dest != data || former.Missing || status == 0 {
					t.Fatalf("foreign destination %q %v %+v", dest, err, status)
				}
				return
			}
			if status != 0 || !former.Missing {
				t.Fatalf("replacement %+v %+v", status, former)
			}
			owners, err := skills.ReadOwners(root.Dir)
			if err != nil || owners["tmt-page"].Owner != "page" || owners["tmt-design-system"].Owner != "page" || owners["tmt-colab"].Owner != "" {
				t.Fatalf("owners %+v %v", owners, err)
			}
			read := func(dir string) string {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			if read(paths["tmt-design-system"]) != bundle["skills/tmt-design-system/SKILL.md"] {
				t.Fatal("design skill was not transferred")
			}
			switch scenario {
			case "edited":
				if read(old) != "edited" {
					t.Fatal("edited skill changed")
				}
			case "foreign":
				if dest, err := os.Readlink(old); err != nil || dest != data {
					t.Fatal("foreign link changed")
				}
			default:
				if _, err := os.Lstat(old); !os.IsNotExist(err) || read(filepath.Join(filepath.Dir(old), "tmt-page")) != bundle["skills/tmt-page/SKILL.md"] {
					t.Fatal("skill was not renamed")
				}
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
	partial := writeExtensionPlanRelease(t, prefix, "page", "tmt-page", "", []byte("private partially removed"))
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
	if targets["ops"].status != "unchanged" || targets["remote"].status != "skippedPinned" || targets["page"].status != "failed" ||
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

func TestPrepareCompleteExtensionProvidersPrivateScope(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	root := home.Root{Dir: filepath.Join(env["HOME"], "state")}
	for key, value := range env {
		t.Setenv(key, value)
	}
	makeFile := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"claude", "codex"} {
		makeFile(filepath.Join(env["PATH"], name), "#!/bin/sh\nexit 99\n", 0755)
	}
	makeFile(filepath.Join(env["PATH"], "opencode"), "not executable", 0644)
	claude := filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json")
	codex := filepath.Join(env["CODEX_HOME"], "hooks.json")
	const existing = "{\n  \"permissions\": {\"allow\": [\"Bash\"]}\n}\n"
	makeFile(claude, existing, 0600)
	if err := os.MkdirAll(filepath.Join(env["HOME"], ".gemini"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(env["PI_CODING_AGENT_DIR"], 0700); err != nil {
		t.Fatal(err)
	}
	prefix := env["PREFIX"]
	launcher := filepath.Join(prefix, "bin", flavor.Binary)

	// The registered missing target is outside this new scope. The exact
	// current link is already satisfied even without a registry entry.
	claudeSkills := filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills")
	registered := filepath.Join(claudeSkills, "tmt-inbox")
	makeFile(filepath.Join(root.Dir, "skill-installations.json"), fmt.Sprintf(`{"version":1,"targets":[%q]}`, registered), 0600)
	source, err := skills.BundledSourceRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(claudeSkills, 0700); err != nil {
		t.Fatal(err)
	}
	coreLink := filepath.Join(claudeSkills, "tmt")
	if err := os.Symlink(filepath.Join(source, "tmt"), coreLink); err != nil {
		t.Fatal(err)
	}
	prepare := func() []map[string]any {
		t.Helper()
		before := snapshotInstallFixture(t, world)
		got := prepareCompleteExtensionProviders(root, prefix)
		if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
			t.Fatal("provider preview changed the private fixture")
		}
		return got
	}
	before := prepare()
	var providers []any
	for _, row := range before {
		providers = append(providers, row["provider"])
	}
	if !reflect.DeepEqual(providers, []any{"claude", "codex", "pi", "opencode"}) {
		t.Fatalf("provider ordering, detection or shared scope deduplication: %+v", before)
	}
	if len(before[0]["skills"].([]any)) != 0 || len(before[1]["skills"].([]any)) != 2 ||
		len(before[2]["skills"].([]any)) != 2 || len(before[2]["hooks"].([]any)) != 0 ||
		before[3]["status"] != "skipped" || before[3]["message"] != "it is not executable" {
		t.Fatalf("unexpected skill-only and occupied scopes: %+v", before)
	}
	for i, settings := range []string{claude, codex} {
		hooks := before[i]["hooks"].([]any)
		if len(hooks) != 1 {
			t.Fatalf("provider has no exact hook scope: %+v", before[i])
		}
		hook := hooks[0].(map[string]any)
		if hook["path"] != settings || hook["launcher"] != launcher || hook["usage"] != true ||
			len(hook["after"].(string)) != 64 || !strings.Contains(hook["events"].(string), "Stop (context usage") {
			t.Fatalf("unexpected hook scope: %+v", hook)
		}
		if i == 0 && hook["before"] != fmt.Sprintf("%x", sha256.Sum256([]byte(existing))) || i == 1 && hook["before"] != nil {
			t.Fatalf("unexpected before digest: %+v", hook)
		}
	}

	record := filepath.Join(root.Dir, "setup-record.json")
	makeFile(record, fmt.Sprintf(`{"version":1,"hooks":[{"driver":"claude","settings":%q,"launcher":%q,"usage":false}]}`, claude, launcher), 0600)
	rows := prepare()
	if len(rows) != 3 || rows[0]["provider"] != "codex" {
		t.Fatalf("already-recorded Claude appeared as new scope: %+v", rows)
	}
	if err := os.Remove(coreLink); err != nil {
		t.Fatal(err)
	}
	makeFile(coreLink, "private foreign entry", 0600)
	makeFile(codex, "{invalid", 0600)
	rows = prepare()
	if len(rows) != 5 || rows[0]["status"] != "needsApproval" ||
		rows[0]["message"] != "An unrecorded provider skill target is occupied; review setup manually." ||
		rows[1]["status"] != "needsApproval" || rows[1]["hooks"] != nil || rows[1]["skills"] != nil ||
		rows[2]["provider"] != "gemini" || rows[2]["status"] != "pending" || len(rows[2]["hooks"].([]any)) != 0 {
		t.Fatalf("manual approval and config-only guidance lost exact ownership: %+v", rows)
	}

	makeFile(filepath.Join(env["PATH"], "agy"), "#!/bin/sh\nexit 99\n", 0755)
	agySettings := filepath.Join(env["HOME"], ".gemini", "config", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(agySettings), 0700); err != nil {
		t.Fatal(err)
	}
	const shared = "{\"fixture\":true}\n"
	sharedHooks := filepath.Join(world, "shared", "hooks.json")
	makeFile(sharedHooks, shared, 0600)
	if err := os.Symlink(sharedHooks, agySettings); err != nil {
		t.Fatal(err)
	}
	rows = prepare()
	if len(rows) != 6 || rows[3]["provider"] != "agy" || rows[3]["status"] != "pending" {
		t.Fatalf("native Agy hook scope missing: %+v", rows)
	}
	hook := rows[3]["hooks"].([]any)[0].(map[string]any)
	if hook["path"] != agySettings || hook["before"] != fmt.Sprintf("%x", sha256.Sum256([]byte(shared))) {
		t.Fatalf("Agy settings scope or source digest changed: %+v", hook)
	}
	if err := os.Remove(agySettings); err != nil {
		t.Fatal(err)
	}
	offScope := filepath.Join(world, "auth.json")
	makeFile(offScope, "synthetic-credential-fixture", 0600)
	if err := os.Symlink(offScope, agySettings); err != nil {
		t.Fatal(err)
	}
	rows = prepare()
	if len(rows) != 6 || rows[3]["provider"] != "agy" || rows[3]["status"] != "needsApproval" ||
		rows[3]["message"] != "The linked settings target is outside the upgrade preview scope; review setup manually." {
		t.Fatalf("unexpected output for off-scope linked input: %+v", rows)
	}
}

func TestEncodeCompleteExtensionUpgradePlanBoundAndNativeOrder(t *testing.T) {
	wire := completePlanFixture(completePlanInstalled, completePlanMissingOps, completePlanClaude)
	// Native serde_json keeps an overwritten key in its original position
	// and normalizes numeric exponents without rounding large integers.
	duplicate := strings.Replace(wire, `"b":true,"a":2`, `"b":null,"a":-0,"b":1E2`, 1)
	want := strings.Replace(wire, `"b":true,"a":2`, `"b":1e+2,"a":0`, 1)
	plan := decodeCompleteExtensionUpgradePlan([]byte(duplicate))
	if plan == nil {
		t.Fatal("fixture refused")
	}
	encoded, err := encodeCompleteExtensionUpgradePlan(plan)
	if err != nil || string(encoded) != want {
		t.Fatalf("encoded = %s (%v), want %s", encoded, err, want)
	}

	plan = decodeCompleteExtensionUpgradePlan([]byte(completePlanFixture(emptyExtensionPlan, completePlanMissingOps, "")))
	plan.wire = nil // Exercise a generated plan at the encoder's boundary.
	encoded, err = encodeCompleteExtensionUpgradePlan(plan)
	if err != nil {
		t.Fatal(err)
	}
	plan.missing[0]["hint"] = "fixture" + strings.Repeat("a", extensionUpgradePlanLimit-len(encoded))
	if encoded, err = encodeCompleteExtensionUpgradePlan(plan); err != nil || len(encoded) != extensionUpgradePlanLimit {
		t.Fatalf("64 KiB plan: size=%d err=%v", len(encoded), err)
	}
	plan.missing[0]["hint"] = plan.missing[0]["hint"].(string) + "a"
	if encoded, err = encodeCompleteExtensionUpgradePlan(plan); err == nil || encoded != nil {
		t.Fatalf("oversized plan: size=%d err=%v", len(encoded), err)
	}
}

func TestCompleteExtensionUpgradePlanDefaultsAndConsentProjection(t *testing.T) {
	installed := strings.Replace(completePlanInstalled, `"products":[`,
		`"products":[{"product":"digest","status":"unchanged","version":"1.2.3-alpha.4"},`, 1)
	wire := completePlanFixture(installed, completePlanMissingDigest+","+completePlanMissingOps,
		completePlanClaude+","+completePlanNext)
	plan := decodeCompleteExtensionUpgradePlan([]byte(wire))
	if plan == nil {
		t.Fatal("fixture refused")
	}
	for _, consent := range []bool{false, true} {
		selected := plan.withDefaults(consent)
		for _, row := range selected.missing {
			if row["selected"] != consent {
				t.Fatalf("extension selection with consent %t = %v", consent, row)
			}
		}
		for _, row := range selected.providers {
			if row["selected"] != false {
				t.Fatalf("provider selected by default with consent %t = %v", consent, row)
			}
		}
		if !plan.sameScope(selected) {
			t.Fatal("defaults changed frozen scope")
		}
	}
	encoded, err := jsonv2.Marshal(plan.withoutConsent())
	want := `{"products":[{"product":"page","status":"failed","version":{"a":1.0,"b":2},"error":{"code":"fixture","message":"failed"}},{"product":"remote","status":"consentRequired","version":"1.2.3","availableVersion":"1.2.4","hint":"tmt upgrade --yes"},` +
		strings.Replace(completePlanMissingDigest, "pending", "consentRequired", 1) + "," +
		strings.Replace(completePlanMissingOps, "pending", "consentRequired", 1) + `],"providers":[` +
		strings.Replace(completePlanClaude, "pending", "consentRequired", 1) + "," + completePlanNext + "]}"
	if err != nil || string(encoded) != want {
		t.Fatalf("no consent = %s (%v), want %s", encoded, err, want)
	}
	unchanged, err := encodeCompleteExtensionUpgradePlan(plan)
	if err != nil || string(unchanged) != wire {
		t.Fatalf("defaults or no-consent projection mutated source: %s (%v)", unchanged, err)
	}
}

func TestCompleteExtensionUpgradePlanSelectionDependencies(t *testing.T) {
	remote := strings.Replace(completePlanMissingOps, "ops", "remote", 1)
	page := strings.Replace(completePlanMissingOps, "ops", "page", 1)
	plan := decodeCompleteExtensionUpgradePlan([]byte(completePlanFixture(emptyExtensionPlan, remote+","+page, completePlanClaude)))
	if plan == nil {
		t.Fatal("fixture refused")
	}
	selected := plan.withDefaults(false)
	if hint := selected.toggleSelection(1); hint != "Remote was checked because the page extension needs it." ||
		selected.missing[0]["selected"] != true || selected.missing[1]["selected"] != true {
		t.Fatalf("Page selection: %s %+v", hint, selected.missing)
	}
	if hint := selected.toggleSelection(0); hint != "The page extension was unchecked because it needs Remote." ||
		selected.missing[0]["selected"] != false || selected.missing[1]["selected"] != false {
		t.Fatalf("Remote deselection: %s %+v", hint, selected.missing)
	}
	if hint := selected.toggleSelection(2); hint != "" || selected.providers[0]["selected"] != true {
		t.Fatalf("explicit provider selection: %s %+v", hint, selected.providers)
	}
	if !plan.sameScope(selected) {
		t.Fatal("chooser changed frozen scope")
	}

	failedRemote := `{"product":"remote","action":"install","status":"failed","selected":false,"message":"failure","hint":"recovery"}`
	plan = decodeCompleteExtensionUpgradePlan([]byte(completePlanFixture(emptyExtensionPlan, failedRemote+","+page, "")))
	selected = plan.withDefaults(false)
	if hint := selected.toggleSelection(0); hint != "This item needs the displayed recovery command." ||
		selected.missing[0]["selected"] != false {
		t.Fatalf("failed Remote selection: %s %+v", hint, selected.missing)
	}
	if hint := selected.toggleSelection(1); hint != "Remote needs attention before the page extension can be installed." ||
		selected.missing[1]["selected"] != false {
		t.Fatalf("Page without eligible Remote: %s %+v", hint, selected.missing)
	}
}

func TestApplyCompleteProductOffersPrivate(t *testing.T) {
	const previous, selected = "1.2.3-alpha.4", "1.2.3-alpha.5"
	ops := strings.Replace(completePlanMissingOps, previous, selected, 1)
	page := strings.Replace(ops, "ops", "page", 1)
	digest := strings.Replace(ops, "ops", "digest", 1)
	skillsOps := strings.Replace(strings.Replace(completePlanMissingDigest, "digest", "ops", 1), `"selected":false`, `"selected":true`, 1)
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	name := "tmt-ops-" + target + ".tar.gz"
	manifest, archive := privateExtensionArchive(t, "ops", name, target, selected, "",
		map[string]string{"skills/ops-fixture/SKILL.md": "approved skills"})
	for _, tc := range []struct {
		name, offers, first, message, second string
		acquisitions                         int
	}{
		{name: "exact missing release", offers: ops, first: "changed", acquisitions: 1},
		{name: "declined", offers: strings.Replace(ops, `"selected":true`, `"selected":false`, 1), first: "consentRequired"},
		{name: "occupied before apply", offers: ops, first: "failed", message: "Installation changed after approval; run tmt upgrade again."},
		{name: "concurrent activation", offers: ops, first: "failed", acquisitions: 1},
		// Every selected install downloads ahead (complete.rs Item::prefetch),
		// so Page's archive is fetched before its Remote check refuses it.
		{name: "page requires remote", offers: page, first: "failed", message: "The page extension requires Remote. Remote is not ready.", acquisitions: 1},
		{name: "already interrupted", offers: ops + "," + digest, first: "failed", message: "Upgrade interrupted; no later item was changed.", second: "failed"},
		// Both selected installs download at once (complete.rs:596-611); the
		// fake lets both start before the interrupt, so exactly two are asked.
		{name: "interrupted in acquisition", offers: ops + "," + digest, first: "failed", second: "failed", acquisitions: 2},
		{name: "skill only", offers: skillsOps, first: "unchanged"},
		{name: "skill drift", offers: strings.Replace(skillsOps, previous, selected, 1), first: "failed", message: "Installation changed after approval; run tmt upgrade again."},
		{name: "pinned skill release", offers: skillsOps, first: "failed", message: "Installation changed after approval; run tmt upgrade again."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, world)
			for name, value := range env {
				t.Setenv(name, value)
			}
			prefix := env["PREFIX"]
			root := home.Root{Dir: filepath.Join(env["HOME"], "state")}
			plan := decodeCompleteExtensionUpgradePlan([]byte(completePlanFixture(emptyExtensionPlan, tc.offers, completePlanClaude)))
			if plan == nil {
				t.Fatal("offer fixture refused")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			acquisitions := 0
			seed := func(pin string) {
				t.Helper()
				if pin == "" {
					manifest, archive := privateExtensionArchive(t, "ops", name, target, previous, "",
						map[string]string{"skills/ops-fixture/SKILL.md": "approved skills"})
					for file, content := range map[string][]byte{name: archive, "manifest.json": manifest} {
						if err := os.WriteFile(filepath.Join(world, file), content, 0600); err != nil {
							t.Fatal(err)
						}
					}
					if _, err := install.InstallLocalExtension(t.Context(), "ops", prefix, filepath.Join(world, name),
						filepath.Join(world, "manifest.json"), release.NativeAlpha, Version, nil); err != nil {
						t.Fatal(err)
					}
					return
				}
				writeExtensionPlanRelease(t, prefix, "ops", "tmt-ops", pin, []byte("#!/bin/sh\nexit 49\n"))
			}
			if !flavor.Trial {
				switch tc.name {
				case "occupied before apply", "skill only", "skill drift":
					seed("")
				case "pinned skill release":
					seed(previous)
				case "already interrupted":
					cancel()
				}
			}
			before := snapshotInstallFixture(t, world)
			var acquiring sync.Mutex
			started := newDownloadBarrier(t, 2)
			app := application{extensionAcquire: func(ctx context.Context, product string, channel release.NativeChannel, exact, gotTarget string,
				observe func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
				if tc.name == "interrupted in acquisition" {
					// Each download runs on its own goroutine: hold both until
					// both have started, so the interrupt finds exactly two.
					started.arrive()
				}
				acquiring.Lock()
				defer acquiring.Unlock()
				acquisitions++
				if !strings.Contains(tc.offers, `"product":"`+product+`"`) || channel != release.NativeAlpha || exact != selected || gotTarget != target {
					t.Errorf("unexpected selection: %s %s %s %s", product, channel, exact, gotTarget)
				}
				if tc.name == "concurrent activation" {
					seed(previous)
					before = snapshotInstallFixture(t, world)
				}
				if tc.name == "interrupted in acquisition" {
					cancel()
				}
				evidence := release.NativeReleaseEvidence{Version: exact, Channel: channel, Target: target, ReleaseID: 42, ArchiveName: name,
					ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
				return evidence, checks.Verify(evidence, manifest, archive)
			}}
			var progress strings.Builder
			result, err := app.applyCompleteExtensionUpgradePlan(ctx, root, env["HOME"], prefix, plan, &progress)
			interrupted := result.Interrupted
			var rows []orderedDocument
			for _, row := range result.Products {
				// The plan has no installed row: every product row is an offer's.
				rows = append(rows, row.(orderedDocument))
			}
			if flavor.Trial {
				if !errors.Is(err, install.ErrTrialInstallation) || acquisitions != 0 || rows != nil || interrupted ||
					!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
					t.Fatalf("trial effects: %v %v %t acquisitions=%d", rows, err, interrupted, acquisitions)
				}
				return
			}
			wantInterrupted := tc.name == "already interrupted" || tc.name == "interrupted in acquisition"
			if err != nil || len(rows) == 0 || rows[0].get("status") != tc.first || acquisitions != tc.acquisitions ||
				interrupted != wantInterrupted || tc.message != "" && rows[0].get("message") != tc.message {
				t.Fatalf("apply %v, interrupted=%t acquisitions=%d error=%v", rows, interrupted, acquisitions, err)
			}
			// An interrupt during the download ahead of the activation stops
			// the item before its installer runs: complete.rs Run::install
			// :759-762 (`self.interrupted |= (self.checkpoint)()`, then skipped).
			if tc.name == "interrupted in acquisition" && rows[0].get("message") != "Upgrade interrupted; no later item was changed." {
				t.Fatalf("interrupted acquisition row: %v", rows[0])
			}
			if tc.second != "" && (len(rows) != 2 || rows[1].get("status") != tc.second ||
				rows[1].get("message") != "Upgrade interrupted; no later item was changed.") {
				t.Fatalf("unexpected later offer: %v", rows)
			}
			if tc.first == "changed" || tc.first == "unchanged" {
				observed := install.ReadExtensionInstallation(prefix, "ops", Version)
				want := selected
				if tc.name == "skill only" {
					want = previous
				}
				installedSkill := filepath.Join(env["HOME"], ".agents", "skills", "ops-fixture", "SKILL.md")
				content, err := os.ReadFile(installedSkill)
				if observed.Version == nil || *observed.Version != want || observed.Pinned != nil ||
					string(content) != "approved skills" || err != nil || !strings.Contains(progress.String(), `"kind":"settled","warning":false`) {
					t.Fatalf("release=%+v skill=%q err=%v progress=%s", observed, content, err, &progress)
				}
			} else if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
				t.Fatal("refused offer changed files")
			}
			if plan.providers[0]["selected"] != true || plan.providers[0]["status"] != "pending" {
				t.Fatal("product apply touched provider consent")
			}
		})
	}
}

func TestApplyCompleteProviderOffersPrivate(t *testing.T) {
	for _, tc := range []struct {
		name, wantStatus string
	}{
		{name: "selected shared roots", wantStatus: "changed"},
		{name: "declined", wantStatus: "consentRequired"},
		{name: "drift", wantStatus: "failed"},
		{name: "interrupted", wantStatus: "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(world)
			env := installProviderFixture(t, world)
			for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
				env[key] = "http://127.0.0.1:1"
			}
			env["NO_PROXY"], env["no_proxy"] = "", ""
			for key, value := range env {
				t.Setenv(key, value)
			}
			prefix := env["PREFIX"]
			root := home.Root{Dir: env["TMT_HOME"]}
			marker := filepath.Join(world, "provider-ran")
			write := func(path, text string, mode os.FileMode) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), mode); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"claude", "codex", "gemini"} {
				write(filepath.Join(env["PATH"], name), fmt.Sprintf("#!/bin/sh\n: > %q\nexit 99\n", marker), 0755)
			}
			claude := filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json")
			codex := filepath.Join(env["CODEX_HOME"], "hooks.json")
			const settings = "{\"permissions\":{\"allow\":[\"Bash\"]}}\n"
			write(claude, settings, 0600)
			write(codex, "{}\n", 0600)
			credential := filepath.Join(env["CLAUDE_CONFIG_DIR"], "auth.json")
			const fakeCredential = "synthetic fixture; unrelated to hooks"
			write(credential, fakeCredential, 0600)
			plan := decodeCompleteExtensionUpgradePlan([]byte(completePlanFixture(emptyExtensionPlan, "", "")))
			plan.wire = nil
			plan.providers = prepareCompleteExtensionProviders(root, prefix)
			if len(plan.providers) != 2 || plan.providers[0]["provider"] != "claude" ||
				plan.providers[1]["provider"] != "codex" || len(plan.providers[1]["skills"].([]any)) != 2 {
				t.Fatalf("shared guide scope was duplicated or omitted: %+v", plan.providers)
			}
			if tc.name == "declined" {
				plan = plan.withDefaults(true)
			}
			if tc.name == "drift" {
				write(claude, "{\"newSettings\":true}\n", 0600)
				write(codex, "{\"newSettings\":true}\n", 0600)
			}

			_, _, expected := plan.orderedRows()
			for i, row := range expected {
				if tc.wantStatus == "failed" {
					message := "Provider scope changed after approval; review setup again."
					if tc.name == "interrupted" {
						message = "Setup interrupted; no later provider was changed."
					}
					expected[i] = failedCompleteProvider(row, message)
				} else {
					row.set("status", tc.wantStatus)
				}
			}
			want, err := jsonv2.Marshal(expected)
			if err != nil {
				t.Fatal(err)
			}

			before := snapshotInstallFixture(t, world)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.name == "interrupted" {
				cancel()
			}
			rows, interrupted, err := applyCompleteProviderOffers(ctx, root, prefix, plan)
			if flavor.Trial {
				if !errors.Is(err, install.ErrTrialInstallation) || rows != nil || interrupted ||
					!reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
					t.Fatalf("trial apply changed files or returned an effect: %v %t %v", rows, interrupted, err)
				}
				return
			}
			got, encodeErr := jsonv2.Marshal(rows)
			if err != nil || encodeErr != nil || interrupted != (tc.name == "interrupted") || string(got) != string(want) {
				t.Fatalf("Go apply = %s (interrupted=%t, %v, %v), want %s", got, interrupted, err, encodeErr, want)
			}
			// Go's whole apply result, in the same shape native's is held to.
			document, documentErr := jsonv2.Marshal(completeExtensionApplyResult{Products: []any{}, Providers: rows, Interrupted: interrupted})
			if text := string(document); documentErr != nil || !strings.HasPrefix(text, `{"products":`) ||
				!strings.HasSuffix(text, fmt.Sprintf(`,"providers":%s,"interrupted":%t}`, want, interrupted)) {
				t.Fatalf("Go apply result's member order = %s (%v), want products, providers %s, interrupted", text, documentErr, want)
			}
			if tc.wantStatus != "changed" {
				if !reflect.DeepEqual(before, snapshotInstallFixture(t, world)) {
					t.Fatal("refused provider apply changed the fixture")
				}
				return
			}
			for i, path := range []string{claude, codex} {
				body, err := os.ReadFile(path)
				hook := plan.providers[i]["hooks"].([]any)[0].(map[string]any)
				if err != nil || fmt.Sprintf("%x", sha256.Sum256(body)) != hook["after"] {
					t.Fatalf("settings do not match the approved bytes: %s (%v)", path, err)
				}
			}
			record, err := usage.ReadSetupRecord(root)
			if err != nil || len(record.Hooks) != 2 || len(record.PerLaunch) != 0 {
				t.Fatalf("setup record = %+v (%v)", record, err)
			}
			for i, hook := range record.Hooks {
				want := plan.providers[i]["hooks"].([]any)[0].(map[string]any)
				if hook.Settings != want["path"] || hook.Launcher != want["launcher"] || hook.Usage == nil || !*hook.Usage {
					t.Fatalf("setup record did not preserve approved scope: %+v", hook)
				}
			}
			for _, row := range plan.providers {
				for _, item := range row["skills"].([]any) {
					path := item.(map[string]any)["path"].(string)
					if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
						t.Fatalf("approved guide not linked: %s (%v)", path, err)
					}
				}
			}
			body, err := os.ReadFile(credential)
			if err != nil || string(body) != fakeCredential {
				t.Fatal("unrelated file changed")
			}
			for _, path := range []string{marker, filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills", "tmt-allowance")} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatalf("unexpected provider execution or mod: %s (%v)", path, err)
				}
			}
		})
	}
}

func TestFrozenProviderApplyPreservesLateGuide(t *testing.T) {
	if flavor.Trial {
		t.Skip("trial refuses provider apply before publication")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(world)
	env := installProviderFixture(t, world)
	for name, value := range env {
		t.Setenv(name, value)
	}
	// Config-only Gemini offers the shared guide targets without hooks.
	if err := os.Mkdir(filepath.Join(env["HOME"], ".gemini"), 0700); err != nil {
		t.Fatal(err)
	}
	root := home.Root{Dir: env["TMT_HOME"]}
	plans, err := install.ReadSetupUpgradePlans(root, env["PREFIX"])
	if err != nil || len(plans) != 1 || len(plans[0].Offer.Skills) != 2 || len(plans[0].Offer.Hooks) != 0 {
		t.Fatalf("frozen provider plan: %+v (%v)", plans, err)
	}
	conflict := plans[0].Offer.Skills[1].Path
	if err := os.MkdirAll(conflict, 0700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(conflict, "SKILL.md")
	if err := os.WriteFile(foreign, []byte("foreign guide"), 0600); err != nil {
		t.Fatal(err)
	}
	err = plans[0].Apply(t.Context())
	body, readErr := os.ReadFile(foreign)
	if err == nil || !strings.Contains(err.Error(), "A new provider skill target changed after approval") ||
		readErr != nil || string(body) != "foreign guide" {
		t.Fatalf("late target = %q (%v), apply %v", body, readErr, err)
	}
	for _, missing := range []string{plans[0].Offer.Skills[0].Path, filepath.Join(root.Dir, "skill-installations.json"),
		filepath.Join(root.Dir, "skill-assets")} {
		if _, err := os.Lstat(missing); !os.IsNotExist(err) {
			t.Fatalf("conflicted scope published %s (%v)", missing, err)
		}
	}
}

func TestCompleteInstalledUpgradeEncodesTypedDetails(t *testing.T) {
	const version = "1.2.3-alpha.5"
	row := extensionUpgradeApplyRow{
		Product: "ops", Status: "changed", Version: version,
		Details: &localExtensionInstallReport{
			product: "ops", version: version, executable: "/fixture/bin/tmt-ops", changed: true, upgrade: true,
			restartHint: "Restart Ops", publication: newExtensionSkillPublication([]string{"tmt-ops"}),
		},
	}
	const want = `{"product":"ops","status":"changed","version":"1.2.3-alpha.5","details":{"extension":"ops","installed":true,"changed":true,"version":"1.2.3-alpha.5","skippedPinned":false,"executable":"/fixture/bin/tmt-ops","skills":{"status":"current","available":["tmt-ops"],"published":[],"removed":[]},"restartHint":"Restart Ops"}}`
	got, err := jsonv2.Marshal(completeInstalledUpgradeOutcome(row))
	if err != nil || string(got) != want {
		t.Fatalf("complete worker row = %s (%v), want %s", got, err, want)
	}
	got, err = json.Marshal(row)
	if err != nil || string(got) != want {
		t.Fatalf("legacy worker row = %s (%v), want %s", got, err, want)
	}
}

func TestCompleteExtensionWorkerAppliesInNativeOrder(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("shared installation workers require the merged nativecompat build")
	}
	if flavor.Trial {
		t.Skip("trial refuses worker apply")
	}
	executable := buildExtensionPlanCore(t)
	for _, canceled := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupted=%t", canceled), func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(world)
			env := installProviderFixture(t, world)
			if !flavor.NativeCompatible {
				env[flavor.EnvHome] = filepath.Join(world, "go-state")
			}
			for key, value := range env {
				t.Setenv(key, value)
			}
			prefix := env["PREFIX"]
			root := home.Root{Dir: env[flavor.EnvHome]}
			launcher := writeExtensionPlanRelease(t, prefix, "cli", flavor.Binary, "", executable)
			writeExtensionPlanRelease(t, prefix, "ops", "tmt-ops", "", []byte("#!/bin/sh\nexit 49\n"))
			if err := os.WriteFile(filepath.Join(env["PATH"], "codex"), []byte("#!/bin/sh\nexit 99\n"), 0755); err != nil {
				t.Fatal(err)
			}
			const previous, selected = "1.2.3-alpha.4", "1.2.3-alpha.5"
			plan := decodeCompleteExtensionUpgradePlan([]byte(completePlanFixture(
				`{"products":[{"product":"digest","status":"unchanged","version":"1.2.3-alpha.4"}],"pending":[{"product":"ops","version":"1.2.3-alpha.4","selected":"1.2.3-alpha.5"}]}`,
				strings.Replace(completePlanMissingDigest, `"action":"skills","version":"1.2.3-alpha.4","status":"pending","selected":false`,
					`"action":"install","version":"1.2.3-alpha.5","channel":"alpha","status":"pending","selected":true`, 1), "")))
			if plan == nil {
				t.Fatal("invalid fixture")
			}
			plan.wire = nil
			plan.providers = prepareCompleteExtensionProviders(root, prefix)
			wire, err := encodeCompleteExtensionUpgradePlan(plan)
			if err != nil {
				t.Fatal(err)
			}
			stdinPath := filepath.Join(world, "approved.json")
			if err := os.WriteFile(stdinPath, wire, 0600); err != nil {
				t.Fatal(err)
			}
			input, err := os.Open(stdinPath)
			if err != nil {
				t.Fatal(err)
			}
			defer input.Close()
			var acquired []string
			var acquiring sync.Mutex
			started := newDownloadBarrier(t, 2)
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			app := application{hookFlusherExecutable: launcher, stdin: input,
				extensionAcquire: func(_ context.Context, product string, channel release.NativeChannel, exact, target string,
					_ func(release.NativeProgress), checks release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
					// Native's rule in place of the old "Digest is acquired only
					// after Ops is activated": every item downloads at once
					// (complete.rs run :596-611; complete/tests.rs:544-597, every
					// row Selected before the first Downloaded), so both downloads
					// have started before either product is activated. The fake
					// holds both until both started, then checks nothing changed.
					started.arrive()
					acquiring.Lock()
					defer acquiring.Unlock()
					acquired = append(acquired, product)
					if current := install.ReadExtensionInstallation(prefix, "ops", Version); current.Version == nil || *current.Version != previous ||
						!install.ReadExtensionInstallation(prefix, "digest", Version).Missing {
						t.Errorf("%s was downloaded after an activation: ops %+v", product, current)
					}
					record, err := usage.ReadSetupRecord(root)
					if err != nil || len(record.Hooks) != 1 || record.Hooks[0].Driver != "codex" {
						t.Errorf("provider apply did not precede product acquisition: %+v (%v)", record, err)
					}
					if exact != selected || channel != release.NativeAlpha {
						t.Errorf("wrong acquisition: %s %s %s", product, exact, channel)
					}
					if canceled {
						// A real interrupt while the downloads run.
						interrupt()
						return release.NativeReleaseEvidence{}, context.Canceled
					}
					name := "tmt-" + product + "-" + target + ".tar.gz"
					manifest, archive := privateExtensionArchive(t, product, name, target, exact, "")
					evidence := release.NativeReleaseEvidence{Version: exact, Channel: channel, Target: target, ReleaseID: 42, ArchiveName: name,
						ArchiveSHA256: fmt.Sprintf("%x", sha256.Sum256(archive)), ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest))}
					return evidence, checks.Verify(evidence, manifest, archive)
				}}
			var stdout, stderr bytes.Buffer
			status := app.run(ctx, []string{"__native-upgrade-extensions", "--complete", "--yes", "--json"}, &stdout, &stderr)
			var result struct {
				Products []struct {
					Product, Status, Message string
					Interrupted              bool
				}
				Providers   []struct{ Provider, Status string }
				Interrupted bool
			}
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || stderr.Len() != 0 || len(result.Products) != 2 ||
				len(result.Providers) != 1 || result.Providers[0].Status != "changed" || result.Interrupted != canceled ||
				result.Products[0].Product != "ops" || result.Products[1].Product != "digest" {
				t.Fatalf("result %s (status %d, stderr %s, err %v)", &stdout, status, &stderr, err)
			}
			if canceled {
				current := install.ReadExtensionInstallation(prefix, "ops", Version)
				// Neither item reaches its activation: both are stopped rows
				// (complete.rs Run::apply :693-695 for the upgrade item,
				// Run::install :759-762 for the install).
				const stopped = "Upgrade interrupted; no later item was changed."
				if slices.Sort(acquired); status != 130 || !reflect.DeepEqual(acquired, []string{"digest", "ops"}) ||
					current.Version == nil || *current.Version != previous ||
					result.Products[0].Message != stopped || result.Products[1].Message != stopped ||
					!install.ReadExtensionInstallation(prefix, "digest", Version).Missing {
					t.Fatalf("interruption: status=%d acquired=%v result=%s", status, acquired, &stdout)
				}
			} else if slices.Sort(acquired); status != 0 || !reflect.DeepEqual(acquired, []string{"digest", "ops"}) ||
				result.Products[0].Status != "changed" || result.Products[1].Status != "changed" {
				t.Fatalf("apply: status=%d acquired=%v result=%s", status, acquired, &stdout)
			}
		})
	}
}

func TestCompleteExtensionWorkerPlanReadFallback(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("shared installation workers require the merged nativecompat build")
	}
	if flavor.Trial {
		t.Skip("trial refuses the worker before reading")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	if !flavor.NativeCompatible {
		env[flavor.EnvHome] = filepath.Join(world, "go-state")
	}
	for key, value := range env {
		t.Setenv(key, value)
	}
	launcher := writeExtensionPlanRelease(t, env["PREFIX"], "cli", flavor.Binary, "", buildExtensionPlanCore(t))
	empty := completePlanFixture(emptyExtensionPlan, "", "")
	var lock sync.Mutex
	discoveries := 0
	app := application{hookFlusherExecutable: launcher, extensionLatest: func(_ context.Context, _ string, _ release.NativeChannel) (string, error) {
		lock.Lock()
		defer lock.Unlock()
		discoveries++
		return "1.2.3-alpha.5", nil
	}}
	for _, tc := range []struct {
		input, mode, wantCode string
		wantDiscoveries       int
	}{
		{"{bad", "--plan", "", 4},
		{empty, "--plan", "", 0},
		{"", "--yes", "EXTENSION_UPGRADE_FAILED", 0},
	} {
		path := world // Reading a directory models a stdin read failure.
		if tc.input != "" {
			path = filepath.Join(world, "plan-input.json")
			if err := os.WriteFile(path, []byte(tc.input), 0600); err != nil {
				t.Fatal(err)
			}
		}
		input, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		app.stdin = input
		discoveries = 0
		var stdout, stderr bytes.Buffer
		status := app.run(t.Context(), []string{"__native-upgrade-extensions", "--complete", tc.mode, "--json"}, &stdout, &stderr)
		input.Close()
		if discoveries != tc.wantDiscoveries {
			t.Fatalf("%s made %d discovery calls, want %d", tc.mode, discoveries, tc.wantDiscoveries)
		}
		if tc.mode == "--plan" {
			if status != 0 || stderr.String() != completeExtensionUpgradeCapability || decodeCompleteExtensionUpgradePlan(stdout.Bytes()) == nil {
				t.Fatalf("plan = %s %s (status %d)", &stdout, &stderr, status)
			}
		} else if status != 1 || stderr.Len() != 0 || !strings.Contains(stdout.String(), tc.wantCode) {
			t.Fatalf("apply = %s %s (status %d)", &stdout, &stderr, status)
		}
	}
}

// downloadBarrier holds concurrent fake downloads until all of them have
// started. A regression that starts fewer fails the test with their number
// instead of blocking until the package timeout.
type downloadBarrier struct {
	t       *testing.T
	mu      sync.Mutex
	want    int
	arrived int
	all     chan struct{}
}

func newDownloadBarrier(t *testing.T, want int) *downloadBarrier {
	return &downloadBarrier{t: t, want: want, all: make(chan struct{})}
}

func (b *downloadBarrier) arrive() {
	b.mu.Lock()
	b.arrived++
	if b.arrived == b.want {
		close(b.all)
	}
	b.mu.Unlock()
	select {
	case <-b.all:
	case <-time.After(30 * time.Second):
		b.mu.Lock()
		defer b.mu.Unlock()
		b.t.Errorf("only %d of %d downloads started", b.arrived, b.want)
	}
}

func TestPagePublicationGap(t *testing.T) {
	if flavor.Trial {
		t.Skip("requires ordinary installation")
	}
	for _, predecessor := range []bool{true, false} {
		t.Run(fmt.Sprintf("colab=%t", predecessor), func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := installProviderFixture(t, world)
			env["TMT_HOME"] = filepath.Join(env["HOME"], "core")
			env["TMT_GO_HOME"] = env["TMT_HOME"]
			for k, v := range env {
				t.Setenv(k, v)
			}
			root, prefix := home.Root{Dir: env["TMT_HOME"]}, env["PREFIX"]
			const current = "1.2.3-alpha.4"
			for _, product := range []string{"remote", "ops", "digest"} {
				writeExtensionPlanRelease(t, prefix, product, "tmt-"+product, current, []byte(product))
			}
			if predecessor {
				writeExtensionPlanRelease(t, prefix, "colab", "tmt-colab", "", []byte("old"))
			}
			before := snapshotInstallFixture(t, prefix)
			missing := func(context.Context, string, release.NativeChannel) (string, error) {
				return "", fmt.Errorf("lookup: %w", release.ErrNativePointerMissing)
			}
			check := func(text string) bool {
				return strings.Count(text, "Pages is not available yet") == 1 && strings.Contains(text, "Colab stays") == predecessor
			}
			checked := readExtensionListing(t.Context(), prefix, "", filepath.Join(prefix, "bin"), "", func(ctx context.Context, product string, ch release.NativeChannel) (string, error) {
				if product == "page" {
					return missing(ctx, product, ch)
				}
				return current, nil
			}, nil)
			if !slices.ContainsFunc(checked.Extensions, func(row extensionListRow) bool {
				return row.Update == "unpublished" && (row.Name == "colab" && predecessor || row.Name == "page" && !predecessor)
			}) {
				t.Errorf("checked listing: %+v", checked.Extensions)
			}
			if predecessor {
				list := readExtensionListing(t.Context(), prefix, "", filepath.Join(prefix, "bin"), "", nil, nil)
				var out bytes.Buffer
				if err := list.Human(&out); err != nil || !strings.Contains(out.String(), "colab") || !slices.ContainsFunc(list.Extensions, func(row extensionListRow) bool {
					return row.Name == "colab" && row.Installed && row.Status == "" && row.onPath && *row.Version == current
				}) {
					t.Errorf("listing: %v %s", err, out.String())
				}
			}
			t.Run("upgrade", func(t *testing.T) {
				p := prepareCompleteExtensionProducts(t.Context(), root, prefix, false, nil, missing)
				wire, err := encodeCompleteExtensionUpgradePlan(p)
				approved := decodeCompleteExtensionUpgradePlan(wire)
				if err != nil || approved == nil || !approved.sameScope(prepareCompleteExtensionProducts(t.Context(), root, prefix, false, approved, nil)) || completeUpgradeHasActions(approved.withDefaults(true)) {
					t.Fatalf("invalid wait plan %s %v", wire, err)
				}
				var out bytes.Buffer
				if ok, err := reviewUpgradeOffers(upgradeTerminal{}, &out, approved, true); !ok || err != nil || out.Len() != 0 {
					t.Errorf("offered unavailable page: %q", out.String())
				}
				r := upgradeReport{launcher: "tmt"}
				r.recordCompleteUpgrade(completeUpgradeWithoutConsent(approved))
				r.readGuidance(t.Context(), prefix)
				for _, asJSON := range []bool{false, true} {
					out.Reset()
					if code := r.publish(&out, &out, asJSON); code != 0 || !check(out.String()) || strings.Contains(out.String(), "install-page") || strings.Contains(out.String(), "failed") || asJSON && !json.Valid(out.Bytes()) {
						t.Errorf("upgrade exit %d: %s", code, out.String())
					}
				}
				applied, err := (application{}).applyCompleteExtensionUpgradePlan(t.Context(), root, env["HOME"], prefix, approved, nil)
				data, _ := json.Marshal(applied)
				if _, ok := parseCompleteExtensionChildResult(data, 0, approved); err != nil || !ok || applied.exitStatus() != 0 || !check(string(data)) {
					t.Errorf("apply %s %v", data, err)
				}
			})
			t.Run("setup", func(t *testing.T) {
				app := application{extensionLatest: missing, extensionAcquire: func(context.Context, string, release.NativeChannel, string, string, func(release.NativeProgress), release.ExtensionArchiveChecks) (release.NativeReleaseEvidence, error) {
					return release.NativeReleaseEvidence{}, release.ErrNativePointerMissing
				}}
				if !predecessor {
					var output bytes.Buffer
					ui := missingExtensionOfferUI{stdout: &output}
					offer, failure := ui.prepareMissingExtensionOffer(t.Context(), "page", []string{"page"}, "fixture", func(context.Context, string, string) (release.NativeExtensionPreview, error) {
						return release.NativeExtensionPreview{}, release.ErrNativePointerMissing
					}, nil)
					if failure != nil || offer.accepted || !check(output.String()) {
						t.Errorf("missing command %v %s", failure, output.String())
					}
					for _, asJSON := range []bool{false, true} {
						var direct bytes.Buffer
						inv := invocation{operands: []string{"page"}, options: map[string]string{"prefix": prefix, "yes": ""}, json: asJSON}
						if code := app.runExtensionInstall(t.Context(), inv, &direct, &direct); code != 0 || !check(direct.String()) || asJSON && !json.Valid(direct.Bytes()) {
							t.Errorf("direct install %d: %s", code, direct.String())
						}
					}
				}
				outcome := app.applyGuidedExtensionProduct(t.Context(), root, env["HOME"], prefix, "page", nil)
				plan := guidedExtensionPlan{{product: "remote", selected: true}, {product: "page", selected: true}}
				var out bytes.Buffer
				report, code, err := collectGuidedSetupApplied(install.GuidedSetupHooks{}, plan, guidedSetupAgentOutcome{}, nil, func(product string) guidedSetupProductOutcome {
					if product == "remote" {
						return guidedSetupProductOutcome{payload: guidedSetupOutcomePayload(product, false, "current")}
					}
					return outcome
				}, func(product, status, reason string, o guidedSetupProductOutcome) error {
					return writeGuidedProductResult(&out, outputTerminal(&out), product, status, reason, o)
				})
				data, _ := json.Marshal(report)
				if err != nil || code != 0 || report.Error != nil || report.ready != 1 || !check(string(data)) || !check(out.String()) {
					t.Errorf("setup %d %s %s %v", code, out.String(), data, err)
				}
			})
			if after := snapshotInstallFixture(t, prefix); !reflect.DeepEqual(before, after) {
				t.Error("installation changed before publication")
			}
		})
	}
}
