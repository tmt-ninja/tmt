package cli

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

func TestGuidedSetupAppliedJSONOutcomeOrder(t *testing.T) {
	plan := guidedExtensionPlan{
		{product: "ops", selected: true}, {product: "remote", selected: true},
		{product: "colab", selected: true}, {product: "digest", selected: true},
	}
	installed := orderedCompleteObject{
		{"extension", "ops"}, {"installed", true}, {"changed", true}, {"version", "1.2.3"},
		{"executable", "/private/ops"},
		{"skills", orderedCompleteObject{{"status", "current"}, {"available", []string{"ops"}}}},
		{"retiredSquadHint", "fixture hint"},
	}
	failure := bindingFailure("EXTENSION_INSTALL_FAILED", "fixture refuses before activation", 1)
	failure.Suggestion = "Keep the installed prefix."
	outcomes := map[string]guidedSetupProductOutcome{
		"ops": {payload: installed}, "remote": {failure: failure},
		"digest": {payload: guidedSetupOutcomePayload("digest", false, "current")},
	}
	report, status, err := guidedSetupAppliedDocument(install.GuidedSetupHooks{}, plan, guidedSetupAgentOutcome{
		skipped: []string{"/private/tmt-inbox", "/private/tmt"},
		errors:  []guidedSetupError{{Code: "SETUP_ERROR", Message: "first"}, {Code: "SETUP_ERROR", Message: "second"}},
	}, outcomes, []extensionAction{{"setup", "use", []string{"tmt", "setup"}, "Set up agents and optional features"}})
	if err != nil || status != 1 {
		t.Fatalf("partial setup: status=%d error=%v", status, err)
	}
	if installed.get("selected") != nil || installed.get("status") != nil {
		t.Fatal("projection mutated the supplied installation payload")
	}
	assertGuidedJSON(t, report, `{
  "detectedProviders":[],"integrations":[],"agents":[],"plan":[],"kept":[],
  "applied":true,"skipped":["/private/tmt-inbox","/private/tmt"],
  "extensions":[
    {"extension":"ops","installed":true,"changed":true,"version":"1.2.3","executable":"/private/ops","skills":{"status":"current","available":["ops"]},"retiredSquadHint":"fixture hint","selected":true,"status":"installed"},
    {"extension":"remote","selected":true,"status":"failed","error":{"code":"EXTENSION_INSTALL_FAILED","message":"fixture refuses before activation","suggestion":"Keep the installed prefix."},"retry":"tmt setup --yes"},
    {"extension":"colab","selected":true,"status":"skipped","reason":"Remote is not ready; Colab needs Remote. Rerun: tmt setup --yes"},
    {"extension":"digest","installed":true,"changed":false,"skills":{"status":"current"},"selected":true,"status":"current"}
  ],
  "guidance":{"actions":[{"id":"setup","kind":"use","argv":["tmt","setup"],"description":"Set up agents and optional features"}]},
  "agentErrors":[{"code":"SETUP_ERROR","message":"first"},{"code":"SETUP_ERROR","message":"second"}],
  "error":{"code":"SETUP_INCOMPLETE","message":"Some setup items need attention. Completed items were kept. Rerun: tmt setup --yes"}
}`)
}

func TestGuidedSetupAppliedJSONSelectionAndStatus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ops        int
		remote     int
		warning    bool
		omitDigest bool
		wantStatus int
		wantRows   []string
	}{
		{name: "success", wantRows: []string{"installed", "current", "installed", "installed"}},
		{name: "ordinary-independent-failure", ops: 1, wantStatus: 1,
			wantRows: []string{"failed", "current", "installed", "installed"}},
		{name: "successful-remote-with-warning", warning: true, wantStatus: 1,
			wantRows: []string{"installed", "needs_attention", "installed", "installed"}},
		{name: "interruption-before-colab", remote: 130, omitDigest: true, wantStatus: 130,
			wantRows: []string{"installed", "interrupted", "skipped", "not_selected"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := guidedExtensionPlan{
				{product: "ops", selected: true}, {product: "remote", selected: true},
				{product: "colab", selected: true}, {product: "digest", selected: !tc.omitDigest},
			}
			outcomes := make(map[string]guidedSetupProductOutcome)
			for _, row := range plan {
				outcomes[row.product] = guidedSetupProductOutcome{payload: guidedSetupOutcomePayload(row.product, row.product != "remote", "current")}
			}
			if tc.ops != 0 {
				outcomes["ops"] = guidedSetupProductOutcome{failure: bindingFailure("EXTENSION_INSTALL_FAILED", "ops failed", tc.ops)}
			}
			if tc.remote != 0 {
				outcomes["remote"] = guidedSetupProductOutcome{failure: bindingFailure("EXTENSION_INSTALL_FAILED", "interrupted before activation", tc.remote)}
			}
			if tc.warning {
				outcomes["remote"] = guidedSetupProductOutcome{payload: guidedSetupOutcomePayload("remote", true, "warning")}
			}
			report, status, err := guidedSetupAppliedDocument(install.GuidedSetupHooks{}, plan, guidedSetupAgentOutcome{}, outcomes, nil)
			if err != nil || status != tc.wantStatus || (report.Error != nil) != (status != 0) {
				t.Fatalf("status=%d report=%+v error=%v", status, report, err)
			}
			wire, err := json.Marshal(report.Extensions)
			if err != nil {
				t.Fatal(err)
			}
			var rows []struct {
				Status string `json:"status"`
			}
			if err := json.Unmarshal(wire, &rows); err != nil {
				t.Fatal(err)
			}
			var statuses []string
			for _, row := range rows {
				statuses = append(statuses, row.Status)
			}
			if !reflect.DeepEqual(statuses, tc.wantRows) {
				t.Fatalf("statuses=%v want=%v", statuses, tc.wantRows)
			}
			if status == 130 {
				assertGuidedJSON(t, report.Extensions[2:], `[
  {"extension":"colab","selected":true,"status":"skipped","reason":"Setup was interrupted. Rerun: tmt setup --yes"},
  {"extension":"digest","selected":false,"status":"not_selected"}
]`)
			}
		})
	}
}

func TestGuidedSetupAppliedJSONUsesFrozenFailures(t *testing.T) {
	planned := bindingFailure("EXTENSION_INSTALLATION_INVALID", "frozen refusal", 1)
	planned.Suggestion = "not passed through a frozen plan rejection"
	extensions := guidedExtensionPlan{{product: "ops", selected: true, failure: planned}}
	outcomes := map[string]guidedSetupProductOutcome{
		"ops": {payload: guidedSetupOutcomePayload("ops", true, "current")},
	}
	report, status, err := guidedSetupAppliedDocument(install.GuidedSetupHooks{}, extensions, guidedSetupAgentOutcome{}, outcomes, nil)
	if err != nil || status != 1 {
		t.Fatalf("planned refusal: status=%d error=%v", status, err)
	}
	assertGuidedJSON(t, report.Extensions, `[
  {"extension":"ops","selected":true,"status":"failed","error":{"code":"EXTENSION_INSTALLATION_INVALID","message":"frozen refusal"},"retry":"tmt setup --yes"}
]`)

	extensions[0].failure = nil
	if _, _, err := guidedSetupAppliedDocument(install.GuidedSetupHooks{}, extensions, guidedSetupAgentOutcome{}, nil, nil); err == nil {
		t.Fatal("missing selected product outcome was accepted")
	}
	report, status, err = guidedSetupAppliedDocument(install.GuidedSetupHooks{}, nil, guidedSetupAgentOutcome{
		errors: []guidedSetupError{{Code: "SETUP_ERROR", Message: "agent failure"}},
	}, nil, nil)
	if err != nil || status != 1 || report.Error == nil {
		t.Fatalf("agent-only failure: status=%d report=%+v error=%v", status, report, err)
	}
}

func guidedSetupOutcomePayload(product string, changed bool, skillStatus string) orderedCompleteObject {
	return orderedCompleteObject{
		{"extension", product}, {"installed", true}, {"changed", changed},
		{"skills", orderedCompleteObject{{"status", skillStatus}}},
	}
}

func TestGuidedSetupOnlyResolvesAdmittedProducts(t *testing.T) {
	plan := guidedExtensionPlan{
		{product: "ops", selected: true, failure: bindingFailure("EXTENSION_INSTALLATION_INVALID", "already refused", 1)},
		{product: "remote", selected: true},
		{product: "colab", selected: true},
		{product: "digest"},
	}
	var calls, notices []string
	report, status, err := collectGuidedSetupApplied(install.GuidedSetupHooks{}, plan, guidedSetupAgentOutcome{}, nil,
		func(product string) guidedSetupProductOutcome {
			calls = append(calls, product)
			return guidedSetupProductOutcome{failure: bindingFailure("EXTENSION_INSTALL_FAILED", "cancelled", 130)}
		},
		func(product, status, _ string, _ guidedSetupProductOutcome) error {
			notices = append(notices, product+":"+status)
			return nil
		})
	if err != nil || status != 130 || report.Error == nil || report.ready != 0 ||
		!reflect.DeepEqual(calls, []string{"remote"}) ||
		!reflect.DeepEqual(notices, []string{"ops:failed", "remote:interrupted", "colab:skipped"}) {
		t.Fatalf("calls=%v notices=%v status=%d report=%+v error=%v", calls, notices, status, report, err)
	}
}

func TestGuidedSetupProgressSettlesBeforeProductRows(t *testing.T) {
	extensions := guidedExtensionPlan{
		{product: "ops", selected: true}, {product: "remote", selected: true},
		{product: "colab", selected: true}, {product: "digest", selected: true},
	}
	for _, test := range []struct {
		name, skillStatus, terminalDetail, finalLine string
		asJSON                                       bool
		remoteStatus                                 int
		wantStatus                                   int
	}{
		{name: "success", skillStatus: "current", terminalDetail: "release and bundled skills ready", finalLine: "✓ ops: installed\n"},
		{name: "skill warning", skillStatus: "warning", terminalDetail: "installed; skills need attention", finalLine: "warning: ops: needs attention:", wantStatus: 1},
		{name: "independent failure", skillStatus: "current", terminalDetail: "release and bundled skills ready", finalLine: "✓ ops: installed\n", remoteStatus: 1, wantStatus: 1},
		{name: "cancelled", skillStatus: "current", terminalDetail: "release and bundled skills ready", finalLine: "✓ ops: installed\n", remoteStatus: 130, wantStatus: 130},
		{name: "JSON quiet", skillStatus: "current", asJSON: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var buffer bytes.Buffer
			var calls []string
			var write func(string, string, string, guidedSetupProductOutcome) error
			if !test.asJSON {
				write = func(product, status, reason string, outcome guidedSetupProductOutcome) error {
					return writeGuidedProductResult(&buffer, clistyle.Terminal{}, product, status, reason, outcome)
				}
			}
			report, status, err := collectGuidedSetupWithProgress(install.GuidedSetupHooks{}, extensions, guidedSetupAgentOutcome{}, &buffer,
				func(product string, observe func(release.NativeProgress)) guidedSetupProductOutcome {
					calls = append(calls, product)
					if (observe == nil) != test.asJSON {
						t.Fatal("observer does not match output mode")
					}
					switch product {
					case "ops":
						if observe != nil {
							total := uint64(128)
							for _, event := range []release.NativeProgress{
								{Kind: "selected", Version: "1.2.3-alpha.4", ArchiveBytes: total},
								{Kind: "download", ReceivedBytes: total, TotalBytes: &total},
								{Kind: "downloaded"}, {Kind: "verifying"}, {Kind: "verified"},
								{Kind: "activating"}, {Kind: "activated"},
							} {
								observe(event)
							}
						}
						return guidedSetupProductOutcome{payload: guidedSetupOutcomePayload(product, true, test.skillStatus)}
					case "remote":
						if test.remoteStatus != 0 {
							return guidedSetupProductOutcome{failure: bindingFailure("EXTENSION_INSTALL_FAILED", "private fixture refusal", test.remoteStatus)}
						}
					}
					return guidedSetupProductOutcome{payload: guidedSetupOutcomePayload(product, false, "current")}
				}, write)
			if err != nil || status != test.wantStatus || len(report.Extensions) != len(extensions) {
				t.Fatalf("guided report status = %d, err=%v, rows=%d", status, err, len(report.Extensions))
			}
			wantCalls := []string{"ops", "remote", "colab", "digest"}
			if test.remoteStatus == 130 {
				wantCalls = []string{"ops", "remote"}
			} else if test.remoteStatus != 0 {
				wantCalls = []string{"ops", "remote", "digest"}
			}
			if !reflect.DeepEqual(calls, wantCalls) {
				t.Fatalf("unexpected admitted products: %v, want %v", calls, wantCalls)
			}
			if test.asJSON {
				if buffer.Len() != 0 {
					t.Fatalf("JSON path printed progress: %q", &buffer)
				}
				return
			}
			output := buffer.String()
			wantOrder := []string{"Set up ops 1.2.3-alpha.4", "checking release record and archive",
				"checksum matches the release record; archive checked", "publishing verified release",
				"settling bundled agent skills", test.terminalDetail, test.finalLine}
			for _, part := range wantOrder {
				_, remaining, ok := strings.Cut(output, part)
				if !ok {
					t.Fatalf("missing or out-of-order %q in %q", part, &buffer)
				}
				output = remaining
			}
			if strings.Contains(buffer.String(), "Set up colab") || strings.Contains(buffer.String(), "Set up digest") {
				t.Fatalf("unchanged or skipped product drew progress: %q", &buffer)
			}
			if test.remoteStatus != 0 {
				wantFailure := "warning: remote: failed: private fixture refusal"
				if test.remoteStatus == 130 {
					wantFailure = "warning: remote: interrupted: private fixture refusal"
				}
				wantOrder = []string{"Set up remote", "stopped; inspect the reported installation outcome", wantFailure, "warning: colab: skipped:"}
				for _, part := range wantOrder {
					_, remaining, ok := strings.Cut(output, part)
					if !ok {
						t.Fatalf("missing or out-of-order %q in %q", part, &buffer)
					}
					output = remaining
				}
			} else if strings.Contains(buffer.String(), "Set up remote") {
				t.Fatalf("current Remote drew progress: %q", &buffer)
			}
		})
	}
}
