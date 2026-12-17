package release

import (
	"errors"
	"testing"
)

// Native Channel::Pr accepts any archived SemVer, select_upgrade admits it
// and plan_numeric_version lets a PR installation return to a published
// channel at a lower version (tmt-core native_install.rs :73-81, :163-204,
// :299-345). Published discovery still refuses a PR channel.
func TestNativeUpgradePolicyAdmitsPRChannels(t *testing.T) {
	pr := NativeChannel("pr42")
	if !pr.IsPR() || NativeAlpha.IsPR() || NativeChannel("pr0").IsPR() || NativeChannel("pr042").IsPR() || pr.valid() {
		t.Fatal("PR channel grammar")
	}
	installed := NativeInstalledVersion{Version: "5.0.1-rc.3+pr42", Channel: pr}
	if err := installed.Validate(); err != nil {
		t.Fatalf("PR receipt state refused: %v", err)
	}
	alpha := NativeInstalledVersion{Version: "5.0.0-alpha.8", Channel: NativeAlpha}
	selection, err := SelectNativeUpgrade(alpha, pr, "", false)
	if err != nil || selection.Channel != pr || selection.Pin() != "preserve" {
		t.Fatalf("PR selection = %+v, %v", selection, err)
	}
	if next, err := selection.Plan(alpha, "5.0.1-rc.3+pr42"); err != nil || next != installed {
		t.Fatalf("PR plan = %+v, %v", next, err)
	}
	// Returning to alpha may lower the version; staying on a PR may not.
	back, err := SelectNativeUpgrade(installed, NativeAlpha, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if next, err := back.Plan(installed, "5.0.0-alpha.8"); err != nil || next != alpha {
		t.Fatalf("published return = %+v, %v", next, err)
	}
	same, err := SelectNativeUpgrade(installed, "", "", false)
	if err != nil || same.Channel != pr {
		t.Fatalf("implicit PR selection = %+v, %v", same, err)
	}
	if _, err := same.Plan(installed, "5.0.0-rc.1"); !errors.Is(err, errNativeDowngrade) {
		t.Fatalf("PR downgrade = %v", err)
	}
	for _, test := range []struct {
		exact string
		unpin bool
		want  string
	}{{"5.0.1-rc.3+pr42", false, "pin"}, {"", true, "clear"}} {
		selection, err := SelectNativeUpgrade(alpha, pr, test.exact, test.unpin)
		if err != nil || selection.Pin() != test.want {
			t.Fatalf("pin action = %q, %v", selection.Pin(), err)
		}
	}
}

// Native SchemaError (tmt-core native_install/pr.rs :102-140) is one type
// with three values, each reported by its own NATIVE_SCHEMA_* code.
func TestAdmitNativeCLISchemasReturnsTypedRefusals(t *testing.T) {
	version := func(value uint32) []NativeDatabaseSchema {
		return []NativeDatabaseSchema{{Domain: "tmt-core-db", Version: &value}}
	}
	for _, test := range []struct {
		candidate, alpha, local []NativeDatabaseSchema
		optIn                   bool
		want                    error
	}{
		{nil, version(3), version(3), true, ErrNativeSchemaUnknown},
		{version(2), version(3), version(3), true, ErrNativeSchemaDowngrade},
		{version(4), version(3), version(3), false, ErrNativeSchemaAhead},
	} {
		if _, err := AdmitNativeCLISchemas(test.candidate, test.alpha, test.local, test.optIn); !errors.Is(err, test.want) {
			t.Fatalf("schema refusal = %v, want %v", err, test.want)
		}
	}
	if _, err := NewNativeActionsSource(nil, func(string) (string, bool) { return "", false }); !errors.Is(err, ErrNativePRAuthRequired) {
		t.Fatalf("missing credential = %v", err)
	}
}
