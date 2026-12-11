package core

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
)

func fixtureHostGrammar(t *testing.T, name, prefix, template string) *hostgrammar.HostGrammar {
	t.Helper()
	var target *string
	if template != "" {
		target = &template
	}
	grammar, err := hostgrammar.New(name, prefix, target)
	if err != nil {
		t.Fatal(err)
	}
	return grammar
}

// Mirrors native tmt-core/tests/external_hosts.rs with independent invocation values.
func TestExternalHostTargetsPreserveOrderConflictsAndLimit(t *testing.T) {
	grammars := []*hostgrammar.HostGrammar{
		fixtureHostGrammar(t, "fake", "fake-", "f{n}"),
		fixtureHostGrammar(t, "herdr", "term_", "w{n}:p{n}"),
		fixtureHostGrammar(t, "tmux", "tm-", ""),
		fixtureHostGrammar(t, "wrong-pty", "pty_", ""),
		fixtureHostGrammar(t, "copy", "fake-", ""),
		fixtureHostGrammar(t, "ambiguity", "amb-", "f{n}"),
	}
	for i := 0; i < 20; i++ {
		grammars = append(grammars, fixtureHostGrammar(t, fmt.Sprintf("extra%d", i), fmt.Sprintf("x%d-", i), ""))
	}
	targets := NewHostTargets(grammars)
	grammars[0] = nil
	for pane, want := range map[string]string{
		"%2": "tmux", "pty_1": "pty", "fake-1": "fake", "term_65ca1161edc141": "herdr", "x13-1": "extra13",
		"x14-1": "", "tm-1": "", "amb-1": "", "TERM_1": "", "w1:p2": "",
	} {
		if got, found := targets.PaneIDHost(pane); got != want || found != (want != "") {
			t.Errorf("PaneIDHost(%q) = %q %t, want %q", pane, got, found, want)
		}
	}
	if (HostTargets{}).IsPaneTarget("f1") || NewHostTargets(nil).IsPaneTarget("w1:p2") {
		t.Fatal("an invocation leaked external targets into the built-in rules")
	}
	if !targets.IsPaneTarget("f1") || targets.IsPaneTarget("fake-1") {
		t.Fatal("external pane IDs and address syntax were conflated")
	}
}

func TestExternalHostTargetsReserveOnlyNewNames(t *testing.T) {
	targets := NewHostTargets([]*hostgrammar.HostGrammar{
		fixtureHostGrammar(t, "herdr", "term_", "w{n}:p{n}"),
		fixtureHostGrammar(t, "fake", "fake-", "f{n}"),
	})
	for _, target := range []string{"w1:p2", "w1:p2E", " ｗ１:ｐ２Ｅ ", "Work:1.2", "f1"} {
		if !targets.IsPaneTarget(target) {
			t.Errorf("%q was not recognized as a pane target", target)
		}
		if _, err := targets.ValidateName(target); !errors.Is(err, ErrNamePaneTarget) {
			t.Errorf("%q name refusal = %v", target, err)
		}
	}
	for _, name := range []string{"w1:p2e", "W1:P2E", "web:prod", "sol", "fred"} {
		if targets.IsPaneTarget(name) {
			t.Errorf("%q was unexpectedly recognized as a target", name)
		}
		if _, err := targets.ValidateName(name); err != nil {
			t.Errorf("%q was not accepted as a name: %v", name, err)
		}
	}
	if _, err := targets.ValidateName("W1:P2"); targets.IsPaneTarget("W1:P2") || !errors.Is(err, ErrNamePaneTarget) {
		t.Fatalf("canonical pane key refusal = %v", err)
	}
	if name, err := ValidateExistingName("W1:P2"); err != nil || name.CanonicalName() != "w1:p2" {
		t.Fatalf("legacy name = %+v %v", name, err)
	}
	holder := &Identity{ID: testIdentityID, Name: "w1:p2e", CanonicalName: "w1:p2e"}
	records := identityReader{byName: map[string]*Identity{holder.CanonicalName: holder}}
	if pane, err := targets.AddressesPane(identityReader{}, "w1:p2E"); err != nil || !pane {
		t.Fatalf("unowned target = %t %v", pane, err)
	}
	if pane, err := targets.AddressesPane(records, "w1:p2E"); err != nil || pane {
		t.Fatalf("legacy holder was displaced: %t %v", pane, err)
	}
	if found, err := targets.ResolveIdentity(records, "w1:p2E"); err != nil || found != holder {
		t.Fatalf("legacy name lookup = %+v %v", found, err)
	}
}
