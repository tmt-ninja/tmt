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
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

var (
	ErrDriverUnsafe  = errors.New("driver executable refused")
	ErrDriverRefused = errors.New("driver approval refused")
)

// DriverApproval carries the exact declaration inspected before consent.
type DriverApproval struct {
	record      driverRecord
	caps        *driverprotocol.Capabilities
	grammar     *driverprotocol.Grammar
	runtime     *driverprotocol.RuntimeCapabilities
	declaration *driverprotocol.RuntimeDeclaration
}

func (a DriverApproval) Entry() DriverInventoryEntry {
	entry := DriverInventoryEntry{
		Name: a.record.Name, Path: a.record.Path, Digest: a.record.Digest,
		Protocol: a.record.Protocol, Host: a.caps, Runtime: a.runtime, Locations: a.record.Locations,
	}
	if a.record.ApprovedAtMs != nil {
		entry.ApprovedAtMs = *a.record.ApprovedAtMs
	}
	return entry
}

// InspectDriver mirrors registry::inspect and process::probe for an
// path or an explicit first-party name. It inspects capabilities and runtime
// locations without writing the registry.
func InspectDriver(ctx context.Context, root home.Root, runner ports.Process, path, userHome string, env []string) (DriverApproval, error) {
	var expectedName, expectedDigest string
	if shippedDriver(path) {
		name := path
		executable, err := os.Executable()
		if err != nil {
			return DriverApproval{}, fmt.Errorf("%w: Could not locate %s.", ErrDriverRefused, flavor.Binary)
		}
		companion, digest, err := install.ReadActiveNativeCompanion(executable, "tmt-driver-"+name)
		if err != nil {
			return DriverApproval{}, fmt.Errorf("%w: The %s driver ships only with a managed native installation (%s). Approve a driver executable with: %s driver install <path>",
				ErrDriverRefused, name, err, flavor.Binary)
		}
		if companion == "" {
			return DriverApproval{}, fmt.Errorf("%w: This %s release ships no %s driver.", ErrDriverRefused, flavor.Binary, name)
		}
		path, expectedName, expectedDigest = companion, name, digest
	}
	approval, err := describeDriver(ctx, runner, path, expectedName, expectedDigest, env)
	if err != nil {
		return DriverApproval{}, err
	}
	records, err := readDriverRegistry(root)
	if err != nil {
		return DriverApproval{}, err
	}
	if err := approval.admit(records); err != nil {
		return DriverApproval{}, err
	}
	if approval.runtime != nil {
		locations, err := readRuntimeApprovalLocations(ctx, &externalDriver{record: approval.record, runner: runner, env: env}, approval.declaration, userHome, env)
		if err != nil {
			return DriverApproval{}, err
		}
		approval.record.Locations, err = output.Marshal(locations)
		if err != nil {
			return DriverApproval{}, err
		}
	}
	return approval, nil
}

// describeDriver inspects the executable and probes its declaration before
// callers consult the registry or request runtime locations.
func describeDriver(ctx context.Context, runner ports.Process, path, expectedName, expectedDigest string,
	env []string,
) (DriverApproval, error) {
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
	d := externalDriver{record: driverRecord{Path: path, Fingerprint: fingerprint, Protocol: driverprotocol.Protocol},
		runner: runner, env: env}
	digest, ok := d.executableDigest(ctx)
	if !ok || !d.unchanged() {
		return approval, fmt.Errorf("%w: %s changed while preparing approval.", ErrDriverUnsafe, path)
	}
	if expectedDigest != "" && digest != expectedDigest {
		return approval, fmt.Errorf("%w: %s does not match its release receipt.", ErrDriverUnsafe, path)
	}

	op := driverprotocol.OpCapabilities
	bounds := op.Bounds()
	request, err := output.Marshal(driverprotocol.Request[struct{}]{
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
		caps, declaration, decode := driverprotocol.DecodeRuntimeCapabilities(result.Stdout)
		if decode != nil {
			return approval, fmt.Errorf("%w: %s is not a driver: %s", ErrDriverRefused, path, decode)
		}
		caps.Env = append([]string{}, caps.Env...)
		approval.runtime, approval.declaration = caps, declaration
		d.record.Name = caps.Name
		d.record.Capabilities, err = output.Marshal(caps)
	} else {
		caps, grammar, decode := driverprotocol.DecodeCapabilities(result.Stdout)
		if decode != nil {
			return approval, fmt.Errorf("%w: %s is not a driver: %s", ErrDriverRefused, path, decode)
		}
		caps.CallerEnv = append([]string{}, caps.CallerEnv...)
		approval.caps, approval.grammar = caps, grammar
		d.record.Name = caps.Name
		d.record.Capabilities, err = output.Marshal(caps)
	}
	if err != nil {
		return DriverApproval{}, err
	}
	if expectedName != "" {
		if d.record.Name != expectedName {
			return DriverApproval{}, fmt.Errorf("%w: The shipped %s driver calls itself %s.", ErrDriverRefused, expectedName, d.record.Name)
		}
		d.record.Source = "firstParty"
	}
	d.record.Digest = digest
	approval.record = d.record
	return approval, nil
}

type firstPartyDriverGap struct {
	state  string
	reason string
}

func (gap *firstPartyDriverGap) Error() string { return gap.reason }

// shippedDrivers are the host drivers a release ships, each with the caller
// variables that together place a process in one of the host's panes.
var shippedDrivers = [...]struct {
	name, title string
	present     []string
}{
	{"herdr", "Herdr", []string{"HERDR_PANE_ID", "HERDR_SOCKET_PATH"}},
	{"rex", "Rex", []string{"REX_BLOCK"}},
}

func shippedDriver(name string) bool {
	for _, driver := range shippedDrivers {
		if driver.name == name {
			return true
		}
	}
	return false
}

type firstPartyRenewal struct {
	before    driverRecord
	after     DriverApproval
	expansion string
}

// prepareFirstPartyRenewal resolves the active companion as native
// shipped_current does. A matching receipt needs no capability probe.
func prepareFirstPartyRenewal(ctx context.Context, runner ports.Process, executable string,
	approved driverRecord, env []string,
) (*firstPartyRenewal, error) {
	caps, _, err := driverDeclaration(approved)
	if err != nil {
		return nil, &firstPartyDriverGap{"changed", err.Error()}
	}
	path, digest, err := install.ReadActiveNativeCompanion(executable, "tmt-driver-"+approved.Name)
	switch {
	case err != nil:
		return nil, &firstPartyDriverGap{"missing", "this tmt is not a managed installation: " + err.Error()}
	case path == "":
		return nil, &firstPartyDriverGap{"missing", fmt.Sprintf("this tmt release ships no %s driver", approved.Name)}
	case path == approved.Path && digest == approved.Digest:
		return nil, nil
	}
	current, err := describeShippedDriver(ctx, runner, approved.Name, path, digest, env)
	if err != nil {
		return nil, err
	}
	expansion := firstPartyApprovalExpansion(approved.Protocol, caps, current.caps)
	return &firstPartyRenewal{before: approved, after: current, expansion: expansion}, nil
}

func describeShippedDriver(ctx context.Context, runner ports.Process, name, path, digest string, env []string) (DriverApproval, error) {
	current, err := describeDriver(ctx, runner, path, "", digest, env)
	if err != nil {
		reason := err.Error()
		for _, category := range []error{ErrDriverUnsafe, ErrDriverRefused} {
			if errors.Is(err, category) {
				reason = strings.TrimPrefix(reason, category.Error()+": ")
			}
		}
		return DriverApproval{}, &firstPartyDriverGap{"changed", reason}
	}
	if current.record.Name != name {
		return DriverApproval{}, &firstPartyDriverGap{"changed", "the shipped driver now calls itself " + current.record.Name}
	}
	current.record.Source = "firstParty"
	return current, nil
}

// RefreshShippedDrivers runs the ordinary CLI's compatible renewal and the
// first/widened approval policy. It returns a notice for each committed approval.
func RefreshShippedDrivers(ctx context.Context, root home.Root, runner ports.Process, executable string, env []string) []string {
	if !flavor.NativeCompatible || flavor.Trial || executable == "" {
		return nil
	}
	var notices []string
	for _, driver := range shippedDrivers {
		present := !slices.ContainsFunc(driver.present, func(name string) bool {
			_, set := invoke.EnvValue(env, name)
			return !set
		})
		if notice := refreshShippedDriver(ctx, root, runner, executable, env, driver.name, present); notice != "" {
			notices = append(notices, notice)
		}
	}
	return notices
}

func refreshShippedDriver(ctx context.Context, root home.Root, runner ports.Process, executable string, env []string, name string, hostPresent bool) string {
	registry, err := readDriverRegistryDocument(root)
	if err != nil || slices.Contains(registry.Declined, name) {
		return ""
	}
	index := slices.IndexFunc(registry.Drivers, func(record driverRecord) bool { return record.Name == name })
	if index < 0 {
		if !hostPresent {
			return ""
		}
		path, digest, err := install.ReadActiveNativeCompanion(executable, "tmt-driver-"+name)
		if err != nil || path == "" {
			return ""
		}
		current, err := describeShippedDriver(ctx, runner, name, path, digest, env)
		if err != nil || current.caps == nil || current.admit(registry.Drivers) != nil ||
			!commitAutomaticDriverApproval(ctx, root, current, nil) {
			return ""
		}
		return fmt.Sprintf("Approved host driver %[1]s automatically: it ships with this tmt. Remove it with: tmt driver rm %[1]s", name)
	}
	approved := registry.Drivers[index]
	if approved.Source != "firstParty" {
		return ""
	}
	renewal, err := prepareFirstPartyRenewal(ctx, runner, executable, approved, env)
	if err != nil {
		return ""
	}
	if renewal == nil {
		recordShippedDriver(ctx, root, runner, approved, env)
		return ""
	}
	if renewal.expansion == "" {
		_, _ = commitFirstPartyRenewal(ctx, root, *renewal)
		return ""
	}
	if renewal.after.caps == nil || !commitAutomaticDriverApproval(ctx, root, renewal.after, &approved) {
		return ""
	}
	return fmt.Sprintf("Approved host driver %[1]s again after an upgrade: %[2]s. Remove it with: tmt driver rm %[1]s", name, renewal.expansion)
}

// recordShippedDriver records a driver whose path and digest are those of the
// receipt. The receipt does not cover the capabilities, so the driver itself
// states them again.
func recordShippedDriver(ctx context.Context, root home.Root, runner ports.Process, approved driverRecord, env []string) {
	if userstate.ReadPrograms(root).Approved(approved.program()) {
		return
	}
	current, err := describeShippedDriver(ctx, runner, approved.Name, approved.Path, approved.Digest, env)
	if err == nil && current.caps != nil {
		commitAutomaticDriverApproval(ctx, root, current, &approved)
	}
}

// RefreshBuiltDrivers does the same for a TMT that is run from its build
// folder, with the drivers that lie beside it: whoever can replace them can
// replace TMT as well. A new build changes them, and needs no new approval.
func RefreshBuiltDrivers(ctx context.Context, root home.Root, runner ports.Process, executable string, env []string) {
	registry, err := readDriverRegistryDocument(root)
	if err != nil {
		return
	}
	programs := userstate.ReadPrograms(root)
	for _, record := range registry.Drivers {
		if record.Source == "firstParty" || !shippedDriver(record.Name) || programs.Approved(record.program()) && (&externalDriver{record: record}).unchanged() ||
			!install.BesideBuiltExecutable(root, executable, record.Path) {
			continue
		}
		current, err := describeDriver(ctx, runner, record.Path, "", "", env)
		if err == nil && current.caps != nil && current.record.Name == record.Name && current.record.Path == record.Path {
			commitAutomaticDriverApproval(ctx, root, current, &record)
		}
	}
}

// HasUnapprovedDrivers reads no program, so any command can ask it.
func HasUnapprovedDrivers(root home.Root) bool {
	records, err := readDriverRegistry(root)
	if err != nil || len(records) == 0 {
		return false
	}
	programs := userstate.ReadPrograms(root)
	return slices.ContainsFunc(records, func(record driverRecord) bool { return !programs.Approved(record.program()) })
}

// Program is the entry as it stands, for the user's approval.
func (e DriverInventoryEntry) Program() userstate.Program { return e.program }

func commitAutomaticDriverApproval(ctx context.Context, root home.Root, approval DriverApproval, expected *driverRecord) bool {
	committed := false
	err := updateDriverRegistry(ctx, root, func(registry *driverRegistry) (bool, error) {
		index := slices.IndexFunc(registry.Drivers, func(record driverRecord) bool { return record.Name == approval.record.Name })
		if slices.Contains(registry.Declined, approval.record.Name) ||
			(expected == nil && index >= 0) ||
			(expected != nil && (index < 0 || !reflect.DeepEqual(registry.Drivers[index], *expected))) {
			return false, nil
		}
		if err := approval.admit(registry.Drivers); err != nil {
			return false, err
		}
		stamp := uint64(time.Now().UnixMilli())
		approval.record.ApprovedAtMs = &stamp
		if err := userstate.ApprovePrograms(ctx, root, approval.record.program()); err != nil {
			return false, err
		}
		replaceDriverApproval(registry, approval.record)
		committed = true
		return true, nil
	})
	return err == nil && committed
}

// commitFirstPartyRenewal preserves the original approval under the registry
// lock only if the exact record observed before the probe still holds.
func commitFirstPartyRenewal(ctx context.Context, root home.Root, renewal firstPartyRenewal) (driverRecord, error) {
	if renewal.expansion != "" {
		return driverRecord{}, &firstPartyDriverGap{"changed", "the upgraded driver needs approval again: " + renewal.expansion}
	}
	current := renewal.after.record
	current.ApprovedAtMs = renewal.before.ApprovedAtMs
	err := updateDriverRegistry(ctx, root, func(registry *driverRegistry) (bool, error) {
		if !slices.ContainsFunc(registry.Drivers, func(record driverRecord) bool {
			return reflect.DeepEqual(record, renewal.before)
		}) {
			return false, errors.New("the approval changed while it was being updated")
		}
		if err := userstate.ApprovePrograms(ctx, root, current.program()); err != nil {
			return false, err
		}
		replaceDriverApproval(registry, current)
		return true, nil
	})
	if err != nil {
		return driverRecord{}, &firstPartyDriverGap{"changed", err.Error()}
	}
	return current, nil
}

func readRuntimeApprovalLocations(ctx context.Context, driver *externalDriver, declaration *driverprotocol.RuntimeDeclaration,
	userHome string, env []string,
) (driverprotocol.LocationsResponse, error) {
	var empty driverprotocol.LocationsResponse
	if !driver.unchanged() || !driver.verifyDigest(ctx) {
		return empty, fmt.Errorf("%w: Driver %s is not trusted until it is approved again: the executable changed or is no longer private", ErrDriverRefused, driver.record.Name)
	}
	request := driverprotocol.LocationsRequest{Home: userHome, Env: make(map[string]string)}
	for _, name := range declaration.Env() {
		if value, ok := invoke.EnvValue(env, name); ok {
			request.Env[name] = value
		}
	}
	data, err := driver.run(ctx, driverprotocol.OpLocations, request)
	if err != nil {
		return empty, fmt.Errorf("%w: %w", ErrDriverRefused, err)
	}
	locations, refusal, decode := driverprotocol.Decode[*driverprotocol.RuntimeDeclaration, driverprotocol.LocationsResponse](declaration, data)
	switch {
	case decode != nil:
		return empty, fmt.Errorf("%w: Driver %s: %s", ErrDriverRefused, driver.record.Name, decode)
	case refusal != nil:
		return empty, fmt.Errorf("%w: Driver %s is not trusted until it is approved again: %s", ErrDriverRefused, driver.record.Name, refusal.Message)
	case !locations.Within(userHome):
		return empty, fmt.Errorf("%w: Driver %s is not trusted until it is approved again: skills must lie inside configDirs or this home's shared skills root",
			ErrDriverRefused, driver.record.Name)
	default:
		return locations, nil
	}
}

func CommitDriverApproval(ctx context.Context, root home.Root, approval DriverApproval) (DriverInventoryEntry, error) {
	err := updateDriverRegistry(ctx, root, func(registry *driverRegistry) (bool, error) {
		if err := approval.admit(registry.Drivers); err != nil {
			return false, err
		}
		stamp := uint64(time.Now().UnixMilli())
		approval.record.ApprovedAtMs = &stamp
		if err := userstate.ApprovePrograms(ctx, root, approval.record.program()); err != nil {
			return false, err
		}
		replaceDriverApproval(registry, approval.record)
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

func replaceDriverApproval(registry *driverRegistry, current driverRecord) {
	registry.Drivers = slices.DeleteFunc(registry.Drivers, func(record driverRecord) bool {
		return record.Name == current.Name
	})
	registry.Drivers = append(registry.Drivers, current)
	slices.SortFunc(registry.Drivers, func(a, b driverRecord) int {
		return cmp.Compare(a.Name, b.Name)
	})
}

// firstPartyApprovalExpansion mirrors native registry::beyond. It returns
// the first reason a shipped declaration requires fresh approval.
func firstPartyApprovalExpansion(protocol uint32, approved, current *driverprotocol.Capabilities) string {
	if approved == nil || current == nil {
		return "runtime or changed-kind upgrades require approval again"
	}
	if !slices.Contains(current.Protocols, protocol) {
		return fmt.Sprintf("it no longer speaks protocol %d", protocol)
	}
	if current.PaneID != approved.PaneID || !reflect.DeepEqual(current.Target, approved.Target) {
		return "it changed its pane-ID or target syntax"
	}
	var expandedOps []string
	for _, op := range current.Ops {
		if !slices.Contains(approved.Ops, op) {
			expandedOps = append(expandedOps, op)
		}
	}
	if len(expandedOps) != 0 {
		return "it now also runs " + strings.Join(expandedOps, ", ")
	}
	var expandedEnv []string
	for _, name := range current.CallerEnv {
		if !slices.Contains(approved.CallerEnv, name) {
			expandedEnv = append(expandedEnv, name)
		}
	}
	if len(expandedEnv) != 0 {
		return "it now also reads " + strings.Join(expandedEnv, ", ")
	}
	if current.Launch != nil && !reflect.DeepEqual(current.Launch, approved.Launch) {
		return "it now opens panes with a command you have not approved"
	}
	if current.StateDir && !approved.StateDir {
		return "it now also keeps its own state"
	}
	return ""
}

func (a DriverApproval) admit(records []driverRecord) error {
	if a.grammar != nil {
		return admitHostApproval(a.grammar.Host(), records)
	}
	if a.declaration == nil {
		return ErrDriverRefused
	}
	if a.record.Name == "tmux" {
		return fmt.Errorf("%w: Driver %s uses a built-in host name.", ErrDriverRefused, a.record.Name)
	}
	builtins := drivers.NativeExecutables()
	others := 0
	wrongKind := false
	claimed := make(map[string]bool)
	for _, record := range records {
		host, runtime, err := driverDeclaration(record)
		if err != nil {
			return err
		}
		if record.Name == a.record.Name {
			wrongKind = wrongKind || host != nil
			continue
		}
		others++
		if runtime != nil && runtime.Claims {
			for _, executable := range runtime.Executables {
				claimed[executable] = true
			}
		}
	}
	for _, executable := range a.declaration.Executables() {
		if a.declaration.Claims(executable) && (slices.Contains(builtins[:], executable) || claimed[executable]) {
			return fmt.Errorf("%w: Command %s is already claimed.", ErrDriverRefused, executable)
		}
	}
	if wrongKind {
		return fmt.Errorf("%w: Driver name %s is already approved for another kind.", ErrDriverRefused, a.record.Name)
	}
	if others >= 16 {
		return fmt.Errorf("%w: At most 16 drivers can be installed.", ErrDriverRefused)
	}
	return nil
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
