//go:build darwin || linux

package host

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var (
	ErrDriverUnsafe          = errors.New("driver executable refused")
	ErrDriverRefused         = errors.New("driver approval refused")
	ErrRuntimeDriverApproval = errors.New("runtime driver approval is not ported")
)

// DriverApproval carries the exact declaration inspected before consent.
type DriverApproval struct {
	record  driverRecord
	caps    *driverprotocol.Capabilities
	grammar *driverprotocol.Grammar
}

func (a DriverApproval) Entry() DriverInventoryEntry {
	entry := DriverInventoryEntry{
		Name: a.record.Name, Path: a.record.Path, Digest: a.record.Digest,
		Protocol: a.record.Protocol, Host: a.caps,
	}
	if a.record.ApprovedAtMs != nil {
		entry.ApprovedAtMs = *a.record.ApprovedAtMs
	}
	return entry
}

// InspectHostDriver mirrors registry::inspect and process::probe for an
// explicit path. It runs only capabilities and changes no registry state.
func InspectHostDriver(ctx context.Context, root home.Root, runner ports.Process, path string, env []string) (DriverApproval, error) {
	var approval DriverApproval
	path, err := filepath.Abs(path)
	if err != nil {
		return approval, err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return approval, err
	}
	fingerprint, err := sys.FingerprintPath(path)
	if err != nil {
		return approval, err
	}
	if fingerprint.Mode&0170000 != 0100000 || fingerprint.Mode&0111 == 0 {
		return approval, fmt.Errorf("%w: %s is not an executable file.", ErrDriverUnsafe, path)
	}
	if fingerprint.UID != uint32(os.Getuid()) || fingerprint.Mode&022 != 0 {
		return approval, fmt.Errorf("%w: %s must be owned by you and not writable by others.", ErrDriverUnsafe, path)
	}
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return approval, err
	}
	if parent.Mode().Perm()&022 != 0 {
		return approval, fmt.Errorf("%w: %s must not be writable by others.", ErrDriverUnsafe, filepath.Dir(path))
	}
	d := externalDriver{record: driverRecord{Path: path, Fingerprint: fingerprint, Protocol: driverprotocol.Protocol}}
	digest, ok := d.executableDigest(ctx)
	if !ok || !d.unchanged() {
		return approval, fmt.Errorf("%w: %s changed while preparing approval.", ErrDriverUnsafe, path)
	}

	op := driverprotocol.OpCapabilities
	bounds := op.Bounds()
	request, err := json.Marshal(driverprotocol.Request[struct{}]{
		DeadlineMs: uint64(bounds.Deadline.Milliseconds()), Body: struct{}{},
	})
	if err != nil {
		return approval, err
	}
	result, err := runner.Run(ctx, ports.ProcessSpec{
		Path: "/usr/bin/env", Env: env, Stdin: request,
		Args: []string{driverprotocol.CallEnv + "=1", path, driverprotocol.Subcommand,
			strconv.FormatUint(uint64(driverprotocol.Protocol), 10), op.String()},
		Timeout: 10 * time.Second, MaxOut: bounds.MaxOutputBytes,
	})
	if err != nil {
		return approval, fmt.Errorf("%w: %s is not a driver: it did not answer capabilities: %w", ErrDriverRefused, path, err)
	}
	if result.Truncated || result.ExitCode != 0 {
		return approval, fmt.Errorf("%w: %s is not a driver: it did not answer capabilities.", ErrDriverRefused, path)
	}
	var response struct{ OK struct{ Kind string } }
	if json.Unmarshal(result.Stdout, &response) == nil && response.OK.Kind == "runtime" {
		return approval, ErrRuntimeDriverApproval
	}
	caps, grammar, decode := driverprotocol.DecodeCapabilities(result.Stdout)
	if decode != nil {
		return approval, fmt.Errorf("%w: %s is not a driver: %s", ErrDriverRefused, path, decode)
	}
	caps.CallerEnv = append([]string{}, caps.CallerEnv...)
	capabilities, err := json.Marshal(caps)
	if err != nil {
		return approval, err
	}
	d.record.Name, d.record.Digest, d.record.Capabilities = caps.Name, digest, capabilities
	records, err := readDriverRegistry(root)
	if err != nil {
		return approval, err
	}
	if err := admitHostApproval(grammar.Host(), records); err != nil {
		return approval, err
	}
	return DriverApproval{record: d.record, caps: caps, grammar: grammar}, nil
}

func CommitDriverApproval(ctx context.Context, root home.Root, approval DriverApproval) (DriverInventoryEntry, error) {
	if approval.grammar == nil {
		return DriverInventoryEntry{}, ErrDriverRefused
	}
	err := updateDriverRegistry(ctx, root, func(registry *driverRegistry) (bool, error) {
		if err := admitHostApproval(approval.grammar.Host(), registry.Drivers); err != nil {
			return false, err
		}
		stamp := uint64(time.Now().UnixMilli())
		approval.record.ApprovedAtMs = &stamp
		registry.Drivers = slices.DeleteFunc(registry.Drivers, func(record driverRecord) bool {
			return record.Name == approval.record.Name
		})
		registry.Drivers = append(registry.Drivers, approval.record)
		slices.SortFunc(registry.Drivers, func(a, b driverRecord) int {
			return cmp.Compare(a.Name, b.Name)
		})
		registry.Declined = slices.DeleteFunc(registry.Declined, func(name string) bool {
			return name == approval.record.Name
		})
		return true, nil
	})
	if err != nil {
		return DriverInventoryEntry{}, err
	}
	return approval.Entry(), nil
}

func admitHostApproval(grammar *hostgrammar.HostGrammar, records []driverRecord) error {
	name := grammar.Name()
	builtin := core.HostTargets{}
	paneHost, _ := builtin.PaneIDHost(grammar.PaneIDPrefix() + "1")
	sample, _ := grammar.SampleTarget()
	targetHost := ""
	if builtin.IsPaneTarget(sample) {
		targetHost = "tmux"
		if host, _ := builtin.PaneIDHost(sample); host == "pty" {
			targetHost = host
		}
	}
	for _, host := range []string{"tmux", "pty"} {
		var conflict string
		switch {
		case name == host:
			conflict = host + " is a built-in host"
		case paneHost == host:
			conflict = "its pane IDs look like " + host + "'s"
		case targetHost == host:
			conflict = "its targets look like " + host + "'s"
		}
		if conflict != "" {
			return fmt.Errorf("%w: Host driver %s can't be installed: %s.", ErrDriverRefused, name, conflict)
		}
	}
	others := 0
	wrongKind := false
	for _, record := range records {
		host, runtime, err := driverDeclaration(record)
		if err != nil {
			return err
		}
		if record.Name == name {
			wrongKind = wrongKind || runtime != nil
			continue
		}
		others++
		if host == nil {
			continue
		}
		other, err := driverprotocol.GrammarFromCapabilities(host)
		if err == nil {
			if conflict, ok := grammar.Conflict(other.Host()); ok {
				return fmt.Errorf("%w: Host driver %s can't be installed beside %s: %s.", ErrDriverRefused, name, record.Name, conflict)
			}
		}
	}
	if wrongKind {
		return fmt.Errorf("%w: Driver name %s is already approved for another kind.", ErrDriverRefused, name)
	}
	if others >= 16 {
		return fmt.Errorf("%w: At most 16 drivers can be installed.", ErrDriverRefused)
	}
	return nil
}
