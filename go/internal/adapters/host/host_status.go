package host

import (
	"context"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// StatusProbe keeps the declaration and the approval from one registry read.
// Checking the executable belongs to the individual probe's time budget.
type StatusProbe struct {
	Name, Title string
	root        home.Root
	programs    userstate.Programs
	record      driverRecord
	caps        *driverprotocol.Capabilities
}

func HostStatusProbes(root home.Root) ([]StatusProbe, error) {
	records, err := readDriverRegistry(root)
	if err != nil {
		return nil, err
	}
	programs := userstate.ReadPrograms(root)
	var probes []StatusProbe
	for _, record := range records {
		caps, _, err := driverDeclaration(record)
		if err != nil {
			return nil, err
		}
		if caps == nil {
			continue
		}
		if !hostgrammar.ValidName(record.Name) || caps.Name != record.Name {
			return nil, ErrDriverRegistryInvalid
		}
		probe := StatusProbe{Name: record.Name, Title: record.Name, root: root, programs: programs, record: record, caps: caps}
		if _, err := driverprotocol.GrammarFromCapabilities(caps); err == nil && caps.Title != nil {
			probe.Title = *caps.Title
		}
		probes = append(probes, probe)
	}
	for _, driver := range shippedDrivers {
		i := slices.IndexFunc(probes, func(p StatusProbe) bool { return p.Name == driver.name })
		if i < 0 {
			probes = append(probes, StatusProbe{Name: driver.name, Title: driver.title})
		} else if probes[i].Title == driver.name {
			probes[i].Title = driver.title
		}
	}
	return probes, nil
}

func (p StatusProbe) Read(ctx context.Context, runner ports.Process) (string, driverprotocol.HostStatusResponse, error) {
	var empty driverprotocol.HostStatusResponse
	if p.caps == nil {
		return "unapproved", empty, errors.New("driver not approved")
	}
	approval := externalApproval{p.record, *p.caps, approvalGap(p.programs, p.record)}
	snapshot := ExternalApprovals{root: p.root, records: []externalApproval{approval}}
	d, _, err := snapshot.driverFor(ctx, runner, p.Name)
	if err != nil || d == nil {
		state, _ := driverInventoryState(ctx, p.record)
		if state == "ok" && approval.reason != "" {
			state = "unapproved"
		}
		return state, empty, errors.New("could not verify driver approval")
	}
	if !d.supports(driverprotocol.OpHostStatus) {
		return "ok", empty, errors.New("driver does not support host-status")
	}
	answer, err := callExternalDriver[driverprotocol.HostStatusRequest, driverprotocol.HostStatusResponse](ctx, d, driverprotocol.HostStatusRequest{})
	if err != nil {
		return "ok", empty, errors.New("driver did not return a valid status")
	}
	return "ok", answer, nil
}
