package core

import (
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
)

type registryIdentities struct{ byName map[string]*Identity }

func (r registryIdentities) FindByID(IdentityID) (*Identity, error) { return nil, nil }
func (r registryIdentities) FindByCanonicalName(name string) (*Identity, error) {
	return r.byName[name], nil
}

// TestRegisteredHostsReserveTargetsOncePerProcess is native tmt-core
// host.rs register_external_hosts: before registration the package-level
// helpers know only the built-in hosts; after it, an approved host's target
// is never a new name and a selector in its syntax addresses a pane, while an
// identity that already held that name keeps it. A second registration is a
// programming error.
func TestRegisteredHostsReserveTargetsOncePerProcess(t *testing.T) {
	resetRegisteredHostsForTest()
	t.Cleanup(resetRegisteredHostsForTest)
	if _, err := ValidateName("h1"); err != nil || IsPaneTarget("h1") {
		t.Fatalf("before registration h1 = %v, pane target %t", err, IsPaneTarget("h1"))
	}
	RegisterExternalHosts(NewHostTargets([]*hostgrammar.HostGrammar{fixtureHostGrammar(t, "herdr", "herdr-", "h{n}")}))
	if _, err := ValidateName("h1"); !errors.Is(err, ErrNamePaneTarget) || !IsPaneTarget("h1") {
		t.Fatalf("after registration h1 = %v, pane target %t", err, IsPaneTarget("h1"))
	}
	if host, ok := RegisteredHostTargets().PaneIDHost("herdr-1"); !ok || host != "herdr" {
		t.Fatalf("registered pane ID host = %q %t", host, ok)
	}
	records := registryIdentities{byName: map[string]*Identity{}}
	if addressed, err := AddressesPane(records, "h1"); err != nil || !addressed {
		t.Fatalf("h1 addresses a pane = %t, %v", addressed, err)
	}
	// Native find_by_name refuses the target as a name; native
	// resolve_identity (explicit selection) only finds no identity.
	if _, err := FindIdentityByName(records, "h1"); !errors.Is(err, ErrNamePaneTarget) {
		t.Fatalf("finding the target h1 by name = %v", err)
	}
	if found, err := ResolveIdentity(records, "h1"); err != nil || found != nil {
		t.Fatalf("selecting the target h1 = %+v, %v", found, err)
	}
	legacy := &Identity{ID: "legacy", Name: "h1", CanonicalName: "h1"}
	records.byName["h1"] = legacy
	if found, err := FindIdentityByName(records, "h1"); err != nil || found != legacy {
		t.Fatalf("an identity named before the approval = %+v, %v", found, err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("a second registration was accepted")
		}
	}()
	RegisterExternalHosts(HostTargets{})
}
