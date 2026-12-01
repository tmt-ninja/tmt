package cli

import (
	"fmt"
	"strings"
	"testing"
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
