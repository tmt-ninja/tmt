//go:build darwin || linux

package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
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

const driverRegistryLimit = 64 * 1024

var (
	ErrDriverUnavailable         = errors.New("the approved host driver is unavailable")
	ErrDriverCallRefused         = errors.New("a host driver cannot call the Core CLI")
	ErrDriverRegistryInvalid     = errors.New("The driver registry is not valid.")
	ErrDriverRegistryVersion     = errors.New("The driver registry uses an unsupported version.")
	ErrDriverRegistryTooLarge    = errors.New("File exceeds the input bound.")
	ErrDriverRegistryOutputBound = errors.New("The approvals exceed the registry byte limit; nothing changed.")
)

type driverRecord struct {
	Name         string              `json:"name"`
	Path         string              `json:"path"`
	Digest       string              `json:"digest"`
	Fingerprint  sys.FileFingerprint `json:"fingerprint"`
	Protocol     uint32              `json:"protocol"`
	Capabilities json.RawMessage     `json:"capabilities"`
	Locations    json.RawMessage     `json:"locations,omitempty"`
	ApprovedAtMs *uint64             `json:"approvedAtMs"`
	Source       string              `json:"source,omitempty"`
}

type driverRegistry struct {
	Version  *uint8         `json:"version"`
	Drivers  []driverRecord `json:"drivers"`
	Declined []string       `json:"declined,omitempty"`
}

func readDriverRegistry(root home.Root) ([]driverRecord, error) {
	registry, err := readDriverRegistryDocument(root)
	return registry.Drivers, err
}

func readDriverRegistryDocument(root home.Root) (driverRegistry, error) {
	if !filepath.IsAbs(root.Dir) {
		return driverRegistry{}, os.ErrInvalid
	}
	dir, err := os.OpenRoot(root.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return driverRegistry{}, nil
	}
	if err != nil {
		return driverRegistry{}, err
	}
	defer dir.Close()
	handle, err := dir.Open(".")
	if err != nil {
		return driverRegistry{}, err
	}
	defer handle.Close()
	return readDriverRegistryAt(handle)
}

func readDriverRegistryAt(handle *os.File) (driverRegistry, error) {
	file, err := sys.OpenEntryNoFollow(handle, "drivers.json", os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		version := uint8(1)
		return driverRegistry{Version: &version, Drivers: []driverRecord{}}, nil
	}
	if err != nil {
		return driverRegistry{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return driverRegistry{}, err
	}
	if !info.Mode().IsRegular() {
		return driverRegistry{}, fs.ErrInvalid
	}
	if info.Size() > driverRegistryLimit {
		return driverRegistry{}, ErrDriverRegistryTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, driverRegistryLimit+1))
	if err != nil {
		return driverRegistry{}, err
	}
	if len(data) > driverRegistryLimit {
		return driverRegistry{}, ErrDriverRegistryTooLarge
	}
	if !json.Valid(data) {
		return driverRegistry{}, ErrDriverRegistryInvalid
	}
	decode := json.NewDecoder(bytes.NewReader(data))
	decode.DisallowUnknownFields()
	var registry driverRegistry
	if err := decode.Decode(&registry); err != nil || registry.Drivers == nil || registry.Version == nil {
		return driverRegistry{}, ErrDriverRegistryInvalid
	}
	if *registry.Version != 1 {
		return driverRegistry{}, ErrDriverRegistryVersion
	}
	for _, record := range registry.Drivers {
		if record.ApprovedAtMs == nil || record.Name == "" || record.Protocol == 0 ||
			len(record.Digest) != sha256.Size*2 || len(record.Capabilities) == 0 || record.Path == "" ||
			record.Source != "" && record.Source != "path" && record.Source != "firstParty" {
			return driverRegistry{}, ErrDriverRegistryInvalid
		}
	}
	return registry, nil
}

// RemoveDriverApproval withdraws the exact named approval under the same
// lock native registry::remove uses. A missing record has no registry write.
func RemoveDriverApproval(ctx context.Context, root home.Root, name string) (string, error) {
	var kind string
	err := updateDriverRegistry(ctx, root, func(registry *driverRegistry) (bool, error) {
		for _, record := range registry.Drivers {
			host, runtime, err := driverDeclaration(record)
			if err != nil {
				return false, err
			}
			if record.Name != name || kind != "" {
				continue
			}
			if host != nil {
				kind = "host"
			} else if runtime != nil {
				kind = "runtime"
			}
		}
		if kind == "" {
			return false, nil
		}
		if err := userstate.ForgetProgram(ctx, root, userstate.Driver, name); err != nil {
			return false, err
		}
		registry.Drivers = slices.DeleteFunc(registry.Drivers, func(record driverRecord) bool {
			return record.Name == name
		})
		if shippedDriver(name) && !slices.Contains(registry.Declined, name) {
			registry.Declined = append(registry.Declined, name)
		}
		return true, nil
	})
	if err != nil {
		return "", err
	}
	return kind, nil
}

func updateDriverRegistry(ctx context.Context, root home.Root, change func(*driverRegistry) (bool, error)) error {
	if !filepath.IsAbs(root.Dir) {
		return os.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		return err
	}
	dir, err := os.OpenRoot(root.Dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	parent, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	lock, err := sys.OpenEntryNoFollow(parent, "drivers.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("Publication lock is not a regular file.")
	}
	// Native file_lock.rs exclusive (:24-29) answers every failed flock with
	// this sentence and nix's Display of the errno.
	const refused = "Cannot acquire publication lock; another installer may be running: "
	locked, err := sys.TryLockExclusive(lock)
	if err != nil {
		return errors.New(refused + sys.FlockErrorText(err))
	}
	if !locked {
		return errors.New(refused + sys.FlockContentionText())
	}
	registry, err := readDriverRegistryAt(parent)
	if err != nil {
		return err
	}
	changed, err := change(&registry)
	if err != nil || !changed {
		return err
	}
	for i := range registry.Drivers {
		if registry.Drivers[i].Source == "path" {
			registry.Drivers[i].Source = ""
		}
	}
	data, err := json.MarshalIndent(registry, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > driverRegistryLimit {
		return ErrDriverRegistryOutputBound
	}
	return publishDriverRegistry(ctx, dir, parent, data)
}

func publishDriverRegistry(ctx context.Context, dir *os.Root, parent *os.File, data []byte) error {
	stage := ".drivers.json." + rand.Text() + ".tmp"
	file, err := dir.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(stage)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := dir.Rename(stage, "drivers.json"); err != nil {
		return err
	}
	return parent.Sync()
}

func driverDeclaration(record driverRecord) (*driverprotocol.Capabilities, *driverprotocol.RuntimeCapabilities, error) {
	var declaration struct{ Kind string }
	if json.Unmarshal(record.Capabilities, &declaration) != nil {
		return nil, nil, ErrDriverRegistryInvalid
	}
	switch declaration.Kind {
	case "host":
		var caps driverprotocol.Capabilities
		if json.Unmarshal(record.Capabilities, &caps) == nil {
			return &caps, nil, nil
		}
	case "runtime":
		var caps driverprotocol.RuntimeCapabilities
		if json.Unmarshal(record.Capabilities, &caps) == nil {
			return nil, &caps, nil
		}
	}
	return nil, nil, ErrDriverRegistryInvalid
}

// DriverInventoryEntry describes a recorded approval and the current trust of
// its executable.
type DriverInventoryEntry struct {
	Name         string
	Path         string
	Digest       string
	Protocol     uint32
	ApprovedAtMs uint64
	FirstParty   bool
	Host         *driverprotocol.Capabilities
	Runtime      *driverprotocol.RuntimeCapabilities
	Locations    json.RawMessage
	State        string
	Reason       *string
	// Unapproved is an intact program that only lacks the user's approval.
	Unapproved bool
	program    userstate.Program
}

func ReadDriverInventory(ctx context.Context, root home.Root) ([]DriverInventoryEntry, error) {
	return readDriverInventory(ctx, root, nil, "", nil)
}

// ReadDriverInventoryWithRenewal is the merged driver ls entry. It can adopt
// compatible shipped replacements but never grants a first or wider approval.
func ReadDriverInventoryWithRenewal(ctx context.Context, root home.Root, runner ports.Process, executable string, env []string) ([]DriverInventoryEntry, error) {
	if !flavor.NativeCompatible || flavor.Trial {
		return ReadDriverInventory(ctx, root)
	}
	return readDriverInventory(ctx, root, runner, executable, env)
}

func readDriverInventory(ctx context.Context, root home.Root, runner ports.Process, executable string, env []string) ([]DriverInventoryEntry, error) {
	registry, err := readDriverRegistryDocument(root)
	if err != nil {
		return nil, err
	}
	entries := make([]DriverInventoryEntry, 0, len(registry.Drivers))
	programs := userstate.ReadPrograms(root)
	for _, record := range registry.Drivers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		host, runtime, err := driverDeclaration(record)
		if err != nil {
			return nil, err
		}
		var state string
		var reason *string
		if runner != nil && shippedDriver(record.Name) && record.Source == "firstParty" &&
			!slices.Contains(registry.Declined, record.Name) {
			previous := record
			record, state, reason = inventoryAfterFirstPartyRenewal(ctx, root, runner, executable, record, env)
			if previous.Digest != record.Digest || previous.Path != record.Path {
				host, runtime, err = driverDeclaration(record)
				if err != nil {
					return nil, err
				}
			}
		} else {
			state, reason = driverInventoryState(ctx, record)
		}
		unapproved := state == "ok" && !programs.Approved(record.program())
		if unapproved && runner != nil {
			// The renewal above may have recorded it just now.
			programs = userstate.ReadPrograms(root)
			unapproved = !programs.Approved(record.program())
		}
		if unapproved {
			text := "you have not approved this entry; review it with: " + flavor.Binary + " approve"
			state, reason = "changed", &text
		}
		entry := DriverInventoryEntry{
			Name: record.Name, Path: record.Path, Digest: record.Digest, Protocol: record.Protocol,
			ApprovedAtMs: *record.ApprovedAtMs, FirstParty: record.Source == "firstParty", Locations: record.Locations,
			State: state, Reason: reason, Unapproved: unapproved, program: record.program(), Host: host, Runtime: runtime,
		}
		entries = append(entries, entry)
	}
	return entries, ctx.Err()
}

func driverInventoryState(ctx context.Context, record driverRecord) (string, *string) {
	if record.Source == "firstParty" {
		executable, err := os.Executable()
		if err != nil {
			reason := "this tmt is not a managed installation: " + err.Error()
			return "missing", &reason
		}
		path, digest, err := install.ReadActiveNativeCompanion(executable, "tmt-driver-"+record.Name)
		switch {
		case err != nil:
			reason := "this tmt is not a managed installation: " + err.Error()
			return "missing", &reason
		case path == "":
			reason := fmt.Sprintf("this tmt release ships no %s driver", record.Name)
			return "missing", &reason
		case path != record.Path || digest != record.Digest:
			// Read-only admission reports drift without probing a replacement.
			reason := "the shipped driver has changed since it was approved"
			return "changed", &reason
		}
		return shippedDriverDigestState(ctx, record)
	}
	if _, err := os.Lstat(record.Path); errors.Is(err, fs.ErrNotExist) {
		reason := "nothing is at the approved path"
		return "missing", &reason
	}
	driver := externalDriver{record: record}
	if driver.unchanged() && driver.verifyDigest(ctx) {
		return "ok", nil
	}
	reason := "the executable changed since it was approved"
	return "changed", &reason
}

func inventoryAfterFirstPartyRenewal(ctx context.Context, root home.Root, runner ports.Process, executable string, record driverRecord, env []string) (driverRecord, string, *string) {
	renewal, err := prepareFirstPartyRenewal(ctx, runner, executable, record, env)
	if err == nil && renewal != nil {
		var updated driverRecord
		updated, err = commitFirstPartyRenewal(ctx, root, *renewal)
		if err == nil {
			record = updated
		}
	}
	if err != nil {
		var gap *firstPartyDriverGap
		if errors.As(err, &gap) {
			return record, gap.state, &gap.reason
		}
		reason := err.Error()
		return record, "changed", &reason
	}
	state, reason := shippedDriverDigestState(ctx, record)
	return record, state, reason
}

func shippedDriverDigestState(ctx context.Context, record driverRecord) (string, *string) {
	// The active release receipt pins the digest at the shipped path.
	// A metadata-only change does not supersede a matching receipt.
	fingerprint, err := sys.FingerprintPath(record.Path)
	if err == nil && fingerprint.Mode&0170000 == 0100000 {
		record.Fingerprint = fingerprint
		driver := externalDriver{record: record}
		if driver.verifyDigest(ctx) {
			return "ok", nil
		}
	}
	reason := "the shipped driver doesn't match its release receipt"
	return "changed", &reason
}

// ExternalCallerVariables reads caller names from approved host grammars
// without executing a driver. An isolated shell drops these inherited locators.
func ExternalCallerVariables(root home.Root) []string {
	records, err := readDriverRegistry(root)
	if err != nil {
		return nil
	}
	var names []string
	for _, record := range records {
		var caps driverprotocol.Capabilities
		if json.Unmarshal(record.Capabilities, &caps) != nil || caps.Kind != "host" {
			continue
		}
		grammar, err := driverprotocol.GrammarFromCapabilities(&caps)
		if err == nil {
			names = append(names, grammar.CallerEnv()...)
		}
	}
	return names
}

type externalDriver struct {
	record  driverRecord
	caps    driverprotocol.Capabilities
	grammar *driverprotocol.Grammar
	runner  ports.Process
	env     []string
	root    home.Root
	patient bool
}

// ExternalApprovals is one read-only snapshot of the registry for a host operation.
type ExternalApprovals struct {
	root       home.Root
	records    []externalApproval
	unreadable bool
	patient    bool
}

// ForStart makes these drivers answer for a command that starts an agent, which
// cannot do without the caller's pane: SelectFocus asks a driver again that was
// late or busy, for RequiredCallerBudget in all.
func (a ExternalApprovals) ForStart() ExternalApprovals {
	a.patient = true
	return a
}

type externalApproval struct {
	record driverRecord
	caps   driverprotocol.Capabilities
	reason string
}

func ReadExternalApprovals(root home.Root) ExternalApprovals {
	records, err := readDriverRegistry(root)
	if err != nil {
		return ExternalApprovals{root: root, unreadable: true}
	}
	approvals := ExternalApprovals{root: root}
	programs := userstate.ReadPrograms(root)
	for _, record := range records {
		var caps driverprotocol.Capabilities
		if json.Unmarshal(record.Capabilities, &caps) != nil || caps.Kind != "host" {
			continue
		}
		approvals.records = append(approvals.records, externalApproval{record, caps, approvalGap(programs, record)})
	}
	return approvals
}

// CallerHost is one approved host's declared caller variables.
type CallerHost struct {
	Name      string
	CallerEnv []string
}

// CallerHosts lists the approved hosts with their declared caller variables,
// in registry order and once per name (native host.rs named_host reads the
// approved records the same way). Gaps are not approved and are omitted.
func (a ExternalApprovals) CallerHosts() []CallerHost {
	var hosts []CallerHost
	for _, approval := range a.records {
		if approval.reason != "" || slices.ContainsFunc(hosts, func(host CallerHost) bool {
			return host.Name == approval.record.Name
		}) {
			continue
		}
		hosts = append(hosts, CallerHost{Name: approval.record.Name, CallerEnv: slices.Clone(approval.caps.CallerEnv)})
	}
	return hosts
}

// NamesExternalCaller checks the approved caller locators without running a driver.
func (a ExternalApprovals) NamesExternalCaller(lookup func(string) (string, bool)) bool {
	for _, approval := range a.records {
		if approval.reason == "" && slices.ContainsFunc(approval.caps.CallerEnv, func(key string) bool {
			_, set := lookup(key)
			return set
		}) {
			return true
		}
	}
	return false
}

// Targets registers syntax from the invocation's approval snapshot. Native
// host/external.rs::register retains recorded path syntax even when the
// executable drifts. Driver calls have their own fresh executable proof.
func (a ExternalApprovals) Targets() core.HostTargets {
	var grammars []*hostgrammar.HostGrammar
	for _, approval := range a.records {
		if approval.reason != "" {
			continue
		}
		grammar, err := driverprotocol.GrammarFromCapabilities(&approval.caps)
		if err == nil && grammar.Name() == approval.record.Name {
			grammars = append(grammars, grammar.Host())
		}
	}
	return core.NewHostTargets(grammars)
}

// externalDriverFor admits exactly the recorded executable. It never probes
// capabilities or runs a candidate found on PATH.
func externalDriverFor(ctx context.Context, root home.Root, runner ports.Process, name string) (*externalDriver, string, error) {
	return ReadExternalApprovals(root).driverFor(ctx, runner, name)
}

// driverChildEnv is the environment of a host driver's process: native
// starts it through /usr/bin/env, which only adds the call guard to core's
// environment (driver_protocol/process.rs invoke :276-296). home.ChildEnv is
// that environment: the caller's own in the native-compatible build, this
// build's pinned root in the isolated one.
func driverChildEnv(env []string, root home.Root) []string {
	return invoke.OverlayEnv(home.ChildEnv(env, root), []string{driverprotocol.CallEnv + "=1"})
}

func (a ExternalApprovals) driverFor(ctx context.Context, runner ports.Process, name string) (*externalDriver, string, error) {
	if _, marked := invoke.LookupEnv(driverprotocol.CallEnv); marked {
		return nil, "", ErrDriverCallRefused
	}
	if a.unreadable {
		return nil, "driver_registry_unreadable", nil
	}
	for _, approval := range a.records {
		record := approval.record
		if record.Name != name {
			continue
		}
		if approval.reason != "" {
			return nil, approval.reason, nil
		}
		driver := &externalDriver{record: record, caps: approval.caps, runner: runner,
			env: driverChildEnv(os.Environ(), a.root), root: a.root, patient: a.patient}
		if runner == nil || record.Protocol != driverprotocol.Protocol ||
			driver.caps.Name != name || !slices.Contains(driver.caps.Protocols, driverprotocol.Protocol) {
			return nil, "", ErrDriverUnavailable
		}
		var err error
		driver.grammar, err = driverprotocol.GrammarFromCapabilities(&driver.caps)
		if err != nil || !driver.unchanged() || !driver.verifyDigest(ctx) {
			return nil, "", ErrDriverUnavailable
		}
		return driver, "", nil
	}
	return nil, "driver_not_approved", nil
}

// program binds all of the record that decides what TMT starts: also its
// capabilities, whose launch template names a program.
func (r driverRecord) program() userstate.Program {
	r.ApprovedAtMs, r.Source = nil, ""
	entry, err := json.Marshal(r)
	if err != nil {
		return userstate.Program{}
	}
	return userstate.NewProgram(userstate.Driver, r.Name, entry)
}

func approvalGap(programs userstate.Programs, record driverRecord) string {
	approved := programs.Approved(record.program())
	if record.Source != "firstParty" {
		if !approved {
			return "driver_not_approved"
		}
		return ""
	}
	if gap := firstPartyApprovalGap(record); gap != "" || approved {
		return gap
	}
	return "driver_approval_outdated"
}

func firstPartyApprovalGap(record driverRecord) string {
	executable, err := os.Executable()
	if err != nil {
		return "driver_not_shipped"
	}
	return companionApprovalGap(executable, record)
}

func companionApprovalGap(executable string, record driverRecord) string {
	path, digest, err := install.ReadActiveNativeCompanion(executable, "tmt-driver-"+record.Name)
	switch {
	case err != nil || path == "":
		return "driver_not_shipped"
	case path != record.Path || digest != record.Digest:
		return "driver_approval_outdated"
	default:
		return ""
	}
}

func (d *externalDriver) supports(op driverprotocol.Op) bool {
	return slices.Contains(d.caps.Ops, op.String())
}

func (d *externalDriver) unchanged() bool {
	if !filepath.IsAbs(d.record.Path) {
		return false
	}
	parent, err := os.Stat(filepath.Dir(d.record.Path))
	if err != nil || !parent.IsDir() || parent.Mode().Perm()&022 != 0 {
		return false
	}
	seen, err := sys.FingerprintPath(d.record.Path)
	return err == nil && seen == d.record.Fingerprint && seen.UID == uint32(os.Getuid()) &&
		seen.Mode&0170000 == 0100000 && seen.Mode&0111 != 0 && seen.Mode&022 == 0
}

func (d *externalDriver) verifyDigest(ctx context.Context) bool {
	digest, ok := d.executableDigest(ctx)
	return ok && digest == d.record.Digest
}

func (d *externalDriver) executableDigest(ctx context.Context) (string, bool) {
	expected := d.record.Fingerprint
	if expected.Size >= math.MaxInt64 || ctx.Err() != nil {
		return "", false
	}
	dir, err := os.OpenRoot(filepath.Dir(d.record.Path))
	if err != nil {
		return "", false
	}
	defer dir.Close()
	handle, err := dir.Open(".")
	if err != nil {
		return "", false
	}
	defer handle.Close()
	file, err := sys.OpenEntryNoFollow(handle, filepath.Base(d.record.Path), os.O_RDONLY, 0)
	if err != nil {
		return "", false
	}
	defer file.Close()
	before, err := sys.FingerprintFile(file)
	if err != nil || before != expected {
		return "", false
	}
	hash := sha256.New()
	data := make([]byte, 32*1024)
	remaining := io.LimitReader(file, int64(expected.Size)+1)
	count := uint64(0)
	for ctx.Err() == nil {
		n, err := remaining.Read(data)
		count += uint64(n)
		_, _ = hash.Write(data[:n])
		if err == io.EOF {
			after, statErr := sys.FingerprintFile(file)
			if statErr == nil && after == expected && count == expected.Size {
				return hex.EncodeToString(hash.Sum(nil)), true
			}
			return "", false
		}
		if err != nil {
			break
		}
	}
	return "", false
}

func callExternalDriver[Request any, Answer driverprotocol.Answer[*driverprotocol.Grammar]](
	ctx context.Context, d *externalDriver, body Request,
) (Answer, error) {
	var zero Answer
	op := zero.Op()
	if d.patient && slices.Contains([]driverprotocol.Op{driverprotocol.OpCaller, driverprotocol.OpServer, driverprotocol.OpSnapshot}, op) {
		once := *d
		once.patient = false
		for {
			answer, err := callExternalDriver[Request, Answer](ctx, &once, body)
			if !lateOrBusy(err) {
				return answer, err
			}
			select {
			case <-ctx.Done():
				return zero, err
			case <-time.After(callerAgainAfter):
			}
		}
	}
	output, err := d.run(ctx, op, body)
	if err != nil {
		return zero, err
	}
	answer, refusal, invalid := driverprotocol.Decode[*driverprotocol.Grammar, Answer](d.grammar, output)
	if invalid != nil {
		return zero, &DriverFailure{Driver: d.record.Name, Kind: DriverDecode, Decode: invalid}
	}
	if refusal != nil {
		return zero, &DriverFailure{Driver: d.record.Name, Kind: DriverRefused, DriverError: refusal}
	}
	return answer, nil
}

const callerAgainAfter = 100 * time.Millisecond

// lateOrBusy reports a driver that gave no answer in its time, or that says
// failed, as one does whose own host was late. Every other answer stands.
func lateOrBusy(err error) bool {
	var failure *DriverFailure
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) || !errors.As(err, &failure) {
		return false
	}
	return failure.Kind == DriverProcess && errors.Is(err, context.DeadlineExceeded) ||
		failure.Kind == DriverRefused && failure.Code == driverprotocol.ErrorFailed
}

// DriverFailureKind is the native HostError variant of a driver call.
type DriverFailureKind uint8

const (
	// DriverRefused is HostError::Refused: the driver answered an error.
	DriverRefused DriverFailureKind = iota + 1
	// DriverProcess is CallError::Process: the driver did not run to a
	// clean exit within its bounds.
	DriverProcess
	// DriverDecode is CallError::Decode: the answer broke the protocol.
	DriverDecode
	// DriverUntrusted is CallError::Untrusted: the approved executable
	// changed after the driver opened, so the call never ran.
	DriverUntrusted
	// DriverEvidence is HostError::Evidence: Core's own evidence about the
	// external host contradicts the request; Reason names it.
	DriverEvidence
)

// DriverFailure is one failed driver call, with the driver that failed.
// Error keeps the Go text existing matchers read; HostText is native
// host.rs HostError Display. errors.As still reaches a refusal's
// *DriverError and a decode's *DecodeError.
type DriverFailure struct {
	Driver string
	Kind   DriverFailureKind
	// Reason is an Evidence failure's native reason.
	Reason string
	*driverprotocol.DriverError
	Decode *driverprotocol.DecodeError
	// Command is native CommandFailure's Debug text; cleanup marks an
	// unconfirmed child cleanup.
	Command string
	cleanup bool
	cause   error
}

func (f *DriverFailure) Error() string {
	switch f.Kind {
	case DriverRefused:
		return f.DriverError.Error()
	case DriverDecode:
		return f.Decode.Error()
	default:
		return f.cause.Error()
	}
}

func (f *DriverFailure) Unwrap() error {
	switch f.Kind {
	case DriverRefused:
		return f.DriverError
	case DriverDecode:
		return f.Decode
	default:
		return f.cause
	}
}

// HostText is native host.rs HostError Display, or empty when Go cannot
// reproduce it.
func (f *DriverFailure) HostText() string {
	switch f.Kind {
	case DriverRefused:
		return "Host driver " + f.Driver + ": " + f.Message
	case DriverDecode:
		return "Driver " + f.Driver + ": " + f.Decode.Error()
	case DriverEvidence:
		return "Host driver " + f.Driver + ": " + f.Reason + "."
	case DriverUntrusted:
		return "Driver " + f.Driver + " is not trusted until it is approved again: the executable changed or is no longer private"
	default:
		if f.Command == "" {
			return ""
		}
		text := "Driver " + f.Driver + ": External command failed: " + f.Command
		if f.cleanup {
			text += " (cleanup failed)"
		}
		return text
	}
}

// driverRunFailure is a driver call whose child did not finish: native
// process.rs CommandError through the shared process.RunFailure. An error
// that is not the runner's own (a cancelled caller, which native's call
// cannot be) keeps the Io kind this package has always given it.
func driverRunFailure(driver string, op driverprotocol.Op, err error) *DriverFailure {
	failure := &DriverFailure{Driver: driver, Kind: DriverProcess, Command: "Io",
		cleanup: errors.Is(err, process.ErrChildCleanupUnconfirmed), cause: fmt.Errorf("driver %s %s: %w", driver, op, err)}
	if native := process.RunFailure(err); native != nil {
		failure.Command, failure.cleanup = native.Kind, native.Cleanup
	}
	return failure
}

// driverExitFailure is a driver call whose child finished without a usable
// answer: output past the bound, or native CommandFailure::Exit through the
// shared process.ExitFailure. A status that is neither a signal nor a
// positive code has no native text.
func driverExitFailure(driver string, op driverprotocol.Op, got ports.Bounded) *DriverFailure {
	failure := &DriverFailure{Driver: driver, Kind: DriverProcess, cause: fmt.Errorf("driver %s failed %s", driver, op)}
	switch {
	case got.Truncated:
		failure.Command = "OutputLimit"
	case got.Signal != 0 || got.ExitCode > 0:
		failure.Command = process.ExitFailure(got).Kind
	}
	return failure
}

var errDriverCallNotStarted = errors.New("the host driver call did not start")

func (d *externalDriver) run(ctx context.Context, op driverprotocol.Op, body any) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(errDriverCallNotStarted, err)
	}
	// Native driver_protocol/process.rs run: an executable that changed
	// since the driver opened is CallError::Untrusted, and nothing runs.
	if !d.unchanged() {
		return nil, &DriverFailure{Driver: d.record.Name, Kind: DriverUntrusted,
			cause: fmt.Errorf("%w: driver %s executable changed", errDriverCallNotStarted, d.record.Name)}
	}
	bounds := op.Bounds()
	ctx, cancel := context.WithTimeout(ctx, bounds.Deadline)
	defer cancel()
	deadline, _ := ctx.Deadline()
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return nil, errors.Join(errDriverCallNotStarted, context.DeadlineExceeded)
	}
	stateDir := ""
	if d.caps.StateDir && op.UsesStateDir() {
		var err error
		if stateDir, err = admitDriverState(d.root, d.record.Name, op == driverprotocol.OpPublish); err != nil {
			return nil, &DriverFailure{Driver: d.record.Name, Kind: DriverEvidence,
				Reason: err.Error(), cause: errors.Join(errDriverCallNotStarted, err)}
		}
	}
	request, err := output.Marshal(driverprotocol.Request[any]{DeadlineMs: uint64(remaining.Milliseconds()), StateDir: stateDir, Body: body})
	if err != nil || len(request) > driverprotocol.MaxRequestBytes {
		return nil, fmt.Errorf("%w: invalid external host request", errDriverCallNotStarted)
	}
	got, err := d.runner.Run(ctx, ports.ProcessSpec{
		Path: "/usr/bin/env", Env: d.env, Stdin: request, Timeout: remaining, MaxOut: bounds.MaxOutputBytes,
		Args: []string{driverprotocol.CallEnv + "=1", d.record.Path, driverprotocol.Subcommand,
			strconv.FormatUint(uint64(driverprotocol.Protocol), 10), op.String()},
	})
	if err != nil {
		return nil, driverRunFailure(d.record.Name, op, err)
	}
	if got.Truncated || got.ExitCode != 0 || got.Signal != 0 {
		return nil, driverExitFailure(d.record.Name, op, got)
	}
	return got.Stdout, nil
}
