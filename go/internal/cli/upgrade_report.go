package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type upgradeReport struct {
	launcher string
	// before holds the versions installed when the upgrade started, by product
	// name ("cli" for the CLI): native Prior.versions.
	before map[string]string
	// repeat is the command that repeats this invocation: native Prior.repeat.
	repeat             string
	guidance           *upgradeGuidance
	state              release.NativeInstalledVersion
	changed            bool
	skippedPinned      bool
	skills             *upgradeSkillsReport
	integrations       *install.IntegrationRefreshReport
	databaseRename     *upgradeRenameReport
	databaseCompaction *upgradeCompactionReport
	paneRenameHints    []string
	pickerHint         string
	formerPrefixHint   string
	retiredSquadHint   string
	extensions         []json.RawMessage
	providers          []json.RawMessage
	failure            *upgradeFailure
	exitStatus         int
}

type upgradeRenameReport struct {
	Status string  `json:"status"`
	Reason *string `json:"reason,omitempty"`
}

func failedUpgradeRename(reason string) *upgradeRenameReport {
	return &upgradeRenameReport{Status: "failed", Reason: &reason}
}

func (r *upgradeRenameReport) hint() string {
	if r == nil {
		return ""
	}
	switch r.Status {
	case "in-use":
		return "The Core database keeps its former name while another process holds it. Stop the processes that use it (channel sessions and serves), then finish the rename with: tmt upgrade"
	case "refused":
		return "The Core database keeps its former name: " + *r.Reason + ". Resolve that, then finish the rename with: tmt upgrade"
	case "failed":
		return "The Core database rename did not run: " + *r.Reason + ". Retry with: tmt upgrade"
	default:
		return ""
	}
}

type upgradeCompactionReport struct {
	Status      string  `json:"status"`
	Reason      *string `json:"reason,omitempty"`
	BytesBefore *uint64 `json:"bytesBefore,omitempty"`
	BytesAfter  *uint64 `json:"bytesAfter,omitempty"`
}

func failedUpgradeCompaction(reason string) *upgradeCompactionReport {
	return &upgradeCompactionReport{Status: "failed", Reason: &reason}
}

func (r *upgradeCompactionReport) hint() string {
	if r == nil {
		return ""
	}
	command := flavor.Binary + " upgrade"
	storage := flavor.Binary + " storage"
	switch r.Status {
	case "in-use":
		return "The one-time " + flavor.DatabaseName +
			" compaction did not run because another process was writing; nothing changed. Check " + storage + ", then finish it with: " + command
	case "refused":
		return "The one-time " + flavor.DatabaseName + " compaction did not run: " + *r.Reason +
			"; nothing changed. Check " + storage + ", then finish it with: " + command
	case "failed":
		return "The one-time " + flavor.DatabaseName + " compaction did not run: " + strings.TrimSuffix(*r.Reason, ".") +
			". Check " + storage + ", then retry with: " + command
	}
	return ""
}

// upgradeFailure is native failure_document: the retry is named only beside a
// report, and only NATIVE_UPGRADE_FAILED carries its cause.
type upgradeFailure struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
	Cause      string `json:"cause,omitempty"`
}

type upgradeGuidance struct {
	Actions []extensionAction `json:"actions"`
}

// releaseFailureCode is code, unless err refused a release index that could
// not be authenticated: then the envelope carries that refusal (#8009).
func releaseFailureCode(code string, err error) string {
	if refusal, ok := release.IndexRefusalCode(err); ok {
		return refusal
	}
	return code
}

func failedUpgrade(err error) upgradeReport {
	code := releaseFailureCode("NATIVE_UPGRADE_FAILED", err)
	status := 1
	switch {
	case errors.Is(err, release.ErrNativeSchemaUnknown):
		code = "NATIVE_SCHEMA_UNKNOWN"
	case errors.Is(err, release.ErrNativeSchemaAhead):
		code = "NATIVE_SCHEMA_AHEAD"
	case errors.Is(err, release.ErrNativeSchemaDowngrade):
		code = "NATIVE_SCHEMA_DOWNGRADE"
	case errors.Is(err, release.ErrNativePRAuthRequired):
		code = "NATIVE_PR_AUTH_REQUIRED"
	case errors.Is(err, install.ErrNativeHandoffUnsupported):
		code = "NATIVE_UPGRADE_INSTALLER_UNSUPPORTED"
	case errors.Is(err, release.ErrNativePRChannelUnavailable):
		code = "NATIVE_PR_CHANNEL_UNAVAILABLE"
	}
	message := err.Error()
	if errors.Is(err, context.Canceled) {
		// Native's checkpoint has one sentence for an interrupt before
		// activation, wherever it is noticed (native_upgrade_command.rs
		// :86-95), and it is also the failure's cause (:694-703).
		status, message = 130, "Native update interrupted."
	}
	failure := &upgradeFailure{Code: code, Message: message}
	if code == "NATIVE_UPGRADE_FAILED" {
		failure.Cause = message
	}
	return upgradeReport{failure: failure, exitStatus: status}
}

// reportedFailure is native publish_products_with_hints: a failure told with
// a report says that the pin is kept and names the command that retries.
func (r upgradeReport) reportedFailure() *upgradeFailure {
	if r.failure == nil || r.launcher == "" {
		return r.failure
	}
	failure := *r.failure
	failure.Suggestion = flavor.Binary + " upgrade"
	if pin := r.state.PinnedVersion; pin != "" {
		failure.Message += " The pin to " + pin + " is kept."
		failure.Suggestion += " --to " + pin
	}
	return &failure
}

// upgradeRepeatCommand is native repeat_command.
func upgradeRepeatCommand(inv invocation, channel release.NativeChannel, exact string) string {
	command := flavor.Binary + " upgrade"
	if channel != "" {
		command += " --channel " + string(channel)
	}
	if exact != "" {
		command += " --to " + exact
	}
	for _, flag := range []string{"unpin", "yes", "allow-schema-ahead"} {
		if inv.has(flag) {
			command += " --" + flag
		}
	}
	return command
}

// installedUpgradeVersions is native installed_versions: the CLI and every
// installed extension, read before anything changes.
func installedUpgradeVersions(prefix, cli string) map[string]string {
	versions := map[string]string{"cli": cli}
	for _, product := range officialExtensions {
		if version := install.ReadExtensionInstallation(prefix, product.name, Version).Version; version != nil {
			versions[product.name] = *version
		}
	}
	return versions
}

// readGuidance is native install_guidance::read over the prefix the upgrade
// worked in; this invocation's product rows confirm what is current.
func (r *upgradeReport) readGuidance(ctx context.Context, prefix string) {
	if !flavor.NativeCompatible || r.launcher == "" {
		return
	}
	confirmed := make(map[string]string)
	var pageUnpublished bool
	for _, row := range upgradeRows(r.extensions) {
		product, named := row["product"].(string)
		if product == "page" && row["status"] == "unpublished" {
			pageUnpublished = true
		}
		version, versioned := row["version"].(string)
		if named && versioned && (row["status"] == "changed" || row["status"] == "unchanged" || row["status"] == "installed") {
			confirmed[product] = version
		}
	}
	searchPath := os.Getenv("PATH")
	// A prefix other than the default is named in the suggested commands
	// (list_upgrade.rs listing_with_guidance: non_default(prefix)).
	actions := readExtensionListing(ctx, prefix, nonDefaultExtensionPrefix(prefix), searchPath,
		install.DetectedGuidanceAgent(searchPath), nil, confirmed).Guidance.Actions
	if pageUnpublished {
		actions = withoutPageInstall(actions)
	}
	r.guidance = &upgradeGuidance{Actions: append([]extensionAction{}, actions...)}
}

// publish writes the report. With a report the account goes to stdout and the
// PATH warning and the failure follow on stderr, whatever the exit status.
func (r upgradeReport) publish(stdout, stderr io.Writer, asJSON bool) int {
	if asJSON || r.launcher == "" {
		return publish(stdout, stderr, r, asJSON)
	}
	err := r.Human(stdout)
	if err == nil {
		err = r.writeDiagnostics(stderr)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "error: Could not write CLI output: "+err.Error())
		return 1
	}
	return r.exitStatus
}

func (r *upgradeReport) recordCompleteUpgrade(result completeExtensionChildOutcome) {
	r.extensions, r.providers = result.Products, result.Providers
	if result.Interrupted {
		r.exitStatus = 130
		return
	}
	failed := func(data json.RawMessage) bool {
		var row struct {
			Status   string
			Selected *bool
		}
		return json.Unmarshal(data, &row) == nil && row.Status == "failed" && (row.Selected == nil || *row.Selected)
	}
	if slices.ContainsFunc(r.extensions, failed) || slices.ContainsFunc(r.providers, failed) {
		r.exitStatus = 1
	}
}

func (r upgradeReport) ExitStatus() int { return r.exitStatus }

func (r upgradeReport) HumanStream() output.Stream {
	if r.failure != nil && r.launcher == "" {
		return output.Stderr
	}
	return output.Stdout
}

func (r upgradeReport) status() string {
	switch {
	case r.failure != nil:
		return "failed"
	case r.skippedPinned:
		return "skippedPinned"
	case r.changed:
		return "changed"
	default:
		return "unchanged"
	}
}

type upgradeReportSelection struct {
	Channel       release.NativeChannel `json:"channel"`
	PinnedVersion *string               `json:"pinnedVersion"`
	Pinned        bool                  `json:"pinned"`
	SkippedPinned bool                  `json:"skippedPinned"`
}

// The optional upgrade notices follow the native report's order.
type upgradeReportDocument struct {
	Executable string `json:"executable,omitempty"`
	Version    string `json:"version,omitempty"`
	Changed    bool   `json:"changed"`
	*upgradeReportSelection
	ProviderSetup             []json.RawMessage                `json:"providerSetup"`
	Skills                    *upgradeSkillsReport             `json:"skills"`
	Integrations              []install.IntegrationRefreshRow  `json:"integrations"`
	IntegrationRefreshWarning *install.IntegrationRefreshError `json:"integrationRefreshWarning"`
	PathWarning               *string                          `json:"pathWarning"`
	Error                     *upgradeFailure                  `json:"error,omitempty"`
	Products                  []any                            `json:"products"`
	Guidance                  *upgradeGuidance                 `json:"guidance,omitempty"`
	PaneRenameHints           []string                         `json:"paneRenameHints,omitempty"`
	PickerHint                string                           `json:"pickerHint,omitempty"`
	FormerPrefixHint          string                           `json:"formerPrefixHint,omitempty"`
	RetiredSquadHint          string                           `json:"retiredSquadHint,omitempty"`
	DatabaseRename            *upgradeRenameReport             `json:"databaseRename,omitempty"`
	DatabaseCompaction        *upgradeCompactionReport         `json:"databaseCompaction,omitempty"`
}

// upgradeCLIRow is the CLI's product row in native's key order
// (native_upgrade_command.rs product_rows :739-744, skills :583, releaseUrl :779).
type upgradeCLIRow struct {
	Product    string               `json:"product"`
	Status     string               `json:"status"`
	Version    *string              `json:"version"`
	Error      *upgradeFailure      `json:"error"`
	Skills     *upgradeSkillsReport `json:"skills"`
	ReleaseURL string               `json:"releaseUrl,omitempty"`
}

func (r upgradeReport) JSON() any {
	failure := r.reportedFailure()
	product := &upgradeCLIRow{Product: "cli", Status: r.status(), Error: failure, Skills: r.skills, ReleaseURL: r.cliReleaseURL()}
	products := []any{product}
	for _, row := range r.extensions {
		products = append(products, upgradeRowWithReleaseURL(row))
	}
	providers := r.providers
	if providers == nil {
		providers = []json.RawMessage{}
	}
	doc := upgradeReportDocument{
		Changed: r.changed, ProviderSetup: providers, Skills: r.skills,
		PathWarning: r.pathWarning(), Error: failure, Products: products, Guidance: r.guidance,
		PaneRenameHints: r.paneRenameHints,
		PickerHint:      r.pickerHint, FormerPrefixHint: r.formerPrefixHint, RetiredSquadHint: r.retiredSquadHint,
		DatabaseRename: r.databaseRename, DatabaseCompaction: r.databaseCompaction,
	}
	if r.integrations != nil {
		doc.Integrations = r.integrations.Integrations
		doc.IntegrationRefreshWarning = r.integrations.Error
	}
	if r.launcher != "" {
		var pin *string
		if r.state.PinnedVersion != "" {
			pin = &r.state.PinnedVersion
		}
		doc.Executable, doc.Version = r.launcher, r.state.Version
		doc.upgradeReportSelection = &upgradeReportSelection{
			Channel: r.state.Channel, PinnedVersion: pin, Pinned: pin != nil, SkippedPinned: r.skippedPinned,
		}
		product.Version = &r.state.Version
	}
	return doc
}

const upgradeRepository = "https://github.com/tmt-ninja/tmt"

// upgradeReleaseURL is the link native product_rows gives a changed product:
// the pull request of a PR channel (the CLI only), the release list for a
// build version, else the release tag.
func upgradeReleaseURL(product, version string, channel release.NativeChannel) string {
	if version == "" || strings.ContainsFunc(version, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '.' || r == '-' || r == '+')
	}) {
		return ""
	}
	tag := "v"
	if product != "cli" {
		tag = "tmt-" + product + "-v"
	} else if number, pr := strings.CutPrefix(string(channel), "pr"); pr {
		return upgradeRepository + "/pull/" + number
	}
	if strings.Contains(version, "+") {
		return upgradeRepository + "/releases"
	}
	return upgradeRepository + "/releases/tag/" + tag + version
}

func (r upgradeReport) cliReleaseURL() string {
	if !r.changed || r.launcher == "" {
		return ""
	}
	return upgradeReleaseURL("cli", r.state.Version, r.state.Channel)
}

// upgradeRowWithReleaseURL sets releaseUrl on a changed row of an official
// extension, as native product_rows does (native_upgrade_command.rs:746-779,
// `row["releaseUrl"] = url.into()`): a key the row already carries keeps its
// place and takes the new value, a new key follows the row's own.
func upgradeRowWithReleaseURL(data json.RawMessage) json.RawMessage {
	var row map[string]any
	if json.Unmarshal(data, &row) != nil || row["status"] != "changed" {
		return data
	}
	product, _ := row["product"].(string)
	version, _ := row["version"].(string)
	if !slices.ContainsFunc(officialExtensions, func(candidate extensionProduct) bool { return candidate.name == product }) {
		return data
	}
	url := upgradeReleaseURL(product, version, "")
	if url == "" {
		return data
	}
	link, _ := output.Marshal(url)
	decoder := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true))
	var out bytes.Buffer
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != '{' {
		return data
	}
	out.WriteByte('{')
	set := false
	for decoder.PeekKind() != '}' {
		// A value read from the decoder is only valid until the next read.
		key, err := decoder.ReadValue()
		if err != nil {
			return data
		}
		name := key.Clone()
		value, err := decoder.ReadValue()
		if err != nil {
			return data
		}
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		out.Write(name)
		out.WriteByte(':')
		if string(name) == `"releaseUrl"` {
			out.Write(link)
			set = true
		} else {
			out.Write(value)
		}
	}
	if !set {
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		out.WriteString(`"releaseUrl":`)
		out.Write(link)
	}
	out.WriteByte('}')
	return out.Bytes()
}

// upgradeRows reads worker rows as native reads its Values: a field of
// another type is simply absent.
func upgradeRows(rows []json.RawMessage) []map[string]any {
	result := make([]map[string]any, len(rows))
	for i, data := range rows {
		if json.Unmarshal(data, &result[i]) != nil || result[i] == nil {
			result[i] = map[string]any{}
		}
	}
	return result
}

func upgradeRowText(value any, path ...string) (string, bool) {
	for _, key := range path {
		object, _ := value.(map[string]any)
		value = object[key]
	}
	text, ok := value.(string)
	return text, ok
}

// upgradeStanding is summary.rs Standing: where a component stands afterwards.
type upgradeStanding int

const (
	upgradeCurrent upgradeStanding = iota
	upgradeUpdated
	upgradePinned
	upgradeNotChecked
	upgradeDeclined
	upgradeFailed
)

func upgradeStandingOf(status string) upgradeStanding {
	switch status {
	case "changed":
		return upgradeUpdated
	case "skippedPinned":
		return upgradePinned
	case "notChecked":
		return upgradeNotChecked
	case "consentRequired":
		return upgradeDeclined
	case "failed":
		return upgradeFailed
	default:
		return upgradeCurrent
	}
}

func (s upgradeStanding) mark() clistyle.Mark {
	switch s {
	case upgradeUpdated:
		return clistyle.MarkDone
	case upgradeFailed:
		return clistyle.MarkFailed
	default:
		return clistyle.MarkWarning
	}
}

func (s upgradeStanding) word() string {
	return [...]string{"current", "updated", "pinned", "not checked", "needs approval", "failed"}[s]
}

// upgradeComponent is summary.rs Component: one product with the versions the
// table shows for it.
type upgradeComponent struct {
	name     string
	from, to *string
	standing upgradeStanding
}

func newUpgradeComponent(row map[string]any, before map[string]string) upgradeComponent {
	product, named := upgradeRowText(row, "product")
	if !named {
		product = "extension"
	}
	status, stated := upgradeRowText(row, "status")
	if !stated {
		status = "failed"
	}
	component := upgradeComponent{name: product, standing: upgradeStandingOf(status)}
	if product == "cli" {
		component.name = flavor.Binary
	}
	var version, prior *string
	if text, ok := upgradeRowText(row, "version"); ok {
		version = &text
	}
	if text, ok := before[product]; ok {
		prior = &text
	}
	switch component.standing {
	case upgradeUpdated:
		component.from, component.to = prior, version
	case upgradeDeclined:
		component.from = version
		if text, ok := upgradeRowText(row, "availableVersion"); ok {
			component.to = &text
		}
	case upgradeFailed:
		component.from = prior
		if version != nil && (prior == nil || *version != *prior) {
			component.to = version
		}
	default:
		component.to = version
	}
	return component
}

func (c upgradeComponent) versions() string {
	switch {
	case c.from != nil && c.to != nil && *c.from != *c.to:
		return *c.from + " → " + *c.to
	case c.to != nil:
		return *c.to
	case c.from != nil:
		return *c.from
	default:
		return ""
	}
}

// upgradeNext is summary.rs Next: what the reader still has to do and what
// only helps, each said once.
type upgradeNext struct{ required, optional []string }

func (n *upgradeNext) require(text string) {
	if !slices.Contains(n.required, text) {
		n.required = append(n.required, text)
	}
}

func (n *upgradeNext) offer(text string) {
	if !slices.Contains(n.optional, text) {
		n.optional = append(n.optional, text)
	}
}

func (n upgradeNext) write(w io.Writer, terminal clistyle.Terminal) error {
	optional := slices.DeleteFunc(slices.Clone(n.optional), func(text string) bool { return slices.Contains(n.required, text) })
	if len(n.required) == 0 && len(optional) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w, terminal.Paint(clistyle.TokenTitle, "Next:")); err != nil {
		return err
	}
	for _, text := range n.required {
		if _, err := fmt.Fprintf(w, "  %s\n", clistyle.Escape(text)); err != nil {
			return err
		}
	}
	for _, text := range optional {
		if _, err := fmt.Fprintf(w, "  %s\n", terminal.Paint(clistyle.TokenDim, clistyle.Escape(text))); err != nil {
			return err
		}
	}
	return nil
}

// accountRows are the product rows as the JSON document carries them, the
// CLI first.
func (r upgradeReport) accountRows() []map[string]any {
	cli := map[string]any{"product": "cli", "status": r.status(), "version": r.state.Version}
	if url := r.cliReleaseURL(); url != "" {
		cli["releaseUrl"] = url
	}
	extensions := make([]json.RawMessage, len(r.extensions))
	for i, row := range r.extensions {
		extensions[i] = upgradeRowWithReleaseURL(row)
	}
	return append([]map[string]any{cli}, upgradeRows(extensions)...)
}

// Human is native publish_products_with_hints for people: the integration
// tables, then summary.rs's account. A failure without a report is the whole
// account.
func (r upgradeReport) Human(w io.Writer) error {
	terminal := outputTerminal(w)
	if r.launcher == "" {
		if r.failure == nil {
			return nil
		}
		return clistyle.WriteError(w, terminal, r.failure.Message, "")
	}
	if err := writeUpgradeIntegrations(w, terminal, r.integrations); err != nil {
		return err
	}
	providers := upgradeRows(r.providers)
	if err := writeUpgradeProviderSetup(w, terminal, providers); err != nil {
		return err
	}
	return r.writeAccount(w, terminal, r.accountRows(), providers)
}

// writeAccount is summary.rs write over the product rows the JSON document
// carries, the CLI first: a table of what changed or needs attention, one
// muted line for what is current, a summary and one list of next steps.
func (r upgradeReport) writeAccount(w io.Writer, terminal clistyle.Terminal, rows, providers []map[string]any) error {
	shown := make([]upgradeComponent, 0, len(rows))
	table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed)
	attention := false
	var current []string
	for _, row := range rows {
		if row["status"] == "unpublished" {
			continue
		}
		component := newUpgradeComponent(row, r.before)
		shown = append(shown, component)
		if component.standing == upgradeCurrent {
			if component.to != nil {
				current = append(current, component.name+" "+*component.to)
			} else {
				current = append(current, component.name)
			}
			continue
		}
		mark := component.standing.mark()
		table.AddRow(clistyle.Cell{Text: component.name}, clistyle.Cell{Text: component.versions()},
			clistyle.Cell{Text: mark.Glyph(clistyle.CurrentGlyphs()) + " " + component.standing.word(), Token: mark.Token()})
		attention = true
	}
	if attention {
		if err := table.Write(w, terminal); err != nil {
			return err
		}
	}
	var next upgradeNext
	for _, row := range rows {
		if url, ok := upgradeRowText(row, "releaseUrl"); ok {
			next.offer("What changed (" + newUpgradeComponent(row, nil).name + "): " + url)
		}
	}
	retrying := r.repeat != "" && slices.ContainsFunc(rows[1:], func(row map[string]any) bool { return row["status"] == "failed" })
	if retrying {
		next.require(r.repeat)
	}
	for _, row := range rows[1:] {
		if err := writeUpgradeExtensionDetails(w, terminal, row, retrying, &next); err != nil {
			return err
		}
	}
	if len(current) != 0 {
		if _, err := fmt.Fprintln(w, terminal.Paint(clistyle.TokenDim, "Up to date: "+strings.Join(current, ", "))); err != nil {
			return err
		}
	}
	if r.skills != nil && r.skills.Warning != nil {
		if err := clistyle.WriteWarning(w, terminal, r.skills.Warning["message"], ""); err != nil {
			return err
		}
	}
	if err := r.writeUpgradeSummary(w, terminal, shown); err != nil {
		return err
	}
	for _, hint := range append(slices.Clone(r.paneRenameHints), r.databaseRename.hint()) {
		if hint != "" {
			next.require(hint)
		}
	}
	for _, hint := range upgradeIntegrationHints(r.integrations) {
		next.require(hint)
	}
	for _, row := range providers {
		if hint, ok := upgradeRowText(row, "hint"); ok && row["status"] != "changed" {
			next.require(hint)
		}
	}
	if !r.skippedPinned && r.skills != nil {
		for _, target := range r.skills.Conflicts {
			next.require(refreshConflictHint(target))
		}
	}
	for _, hint := range []string{r.pickerHint, r.formerPrefixHint, r.retiredSquadHint, r.databaseCompaction.hint()} {
		if hint != "" {
			next.offer(hint)
		}
	}
	if !r.skippedPinned && r.skillsChanged() {
		next.offer("Reload or restart your agent to use updated guidance; existing conversations can read " + flavor.Binary + " learn --skill")
	}
	if r.guidance != nil {
		for _, action := range r.guidance.Actions {
			// The operation's own retry or consent command, with its prefix, stays.
			if action.Kind == "install" && len(action.Args) > 3 && slices.ContainsFunc(rows[1:], func(row map[string]any) bool {
				_, hinted := upgradeRowText(row, "hint")
				return hinted && row["product"] == action.Args[3]
			}) {
				continue
			}
			if action.ID == "upgrade" && retrying {
				continue
			}
			command := extensionCommand(action.Args)
			if slices.ContainsFunc(slices.Concat(next.required, next.optional), func(line string) bool {
				return line == command || strings.HasSuffix(line, ": "+command)
			}) {
				continue
			}
			line := command + "  — " + action.Description
			if action.Kind == "repair" {
				next.require(line)
			} else {
				next.offer(line)
			}
		}
	}
	return next.write(w, terminal)
}

// writeUpgradeProviderSetup is integrations.rs write_setup.
func writeUpgradeProviderSetup(w io.Writer, terminal clistyle.Terminal, rows []map[string]any) error {
	if len(rows) == 0 {
		return nil
	}
	table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnFixed)
	for _, row := range rows {
		provider, named := upgradeRowText(row, "provider")
		if !named {
			provider = "provider"
		}
		status := "needs approval"
		switch row["status"] {
		case "changed":
			status = "configured"
		case "failed", "skipped":
			status = row["status"].(string)
		}
		table.AddRow(clistyle.Cell{Text: provider + " integration"}, clistyle.Cell{Text: status})
	}
	if err := table.Write(w, terminal); err != nil {
		return err
	}
	for _, row := range rows {
		if message, ok := upgradeRowText(row, "message"); ok {
			if err := clistyle.WriteWarning(w, terminal, message, ""); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeUpgradeExtensionDetails is summary.rs extension_details: a component's
// own failure and warnings stay beside the table; what to do goes to Next.
func writeUpgradeExtensionDetails(w io.Writer, terminal clistyle.Terminal, row map[string]any, retrying bool, next *upgradeNext) error {
	if row["status"] == "unpublished" {
		message, _ := upgradeRowText(row, "message")
		return clistyle.WriteHint(w, terminal, message)
	}
	generic := func(hint string) bool { return retrying && hint == flavor.Binary+" upgrade" }
	if row["status"] == "failed" {
		product, named := upgradeRowText(row, "product")
		if !named {
			product = "extension"
		}
		code, coded := upgradeRowText(row, "error", "code")
		if !coded {
			code = "EXTENSION_UPGRADE_FAILED"
		}
		message, told := upgradeRowText(row, "error", "message")
		if !told {
			if message, told = upgradeRowText(row, "message"); !told {
				message = "Extension update failed"
			}
		}
		if err := clistyle.WriteError(w, terminal, product+": "+code+": "+message, ""); err != nil {
			return err
		}
	}
	if message, ok := upgradeRowText(row, "details", "skills", "warning", "message"); ok {
		if err := clistyle.WriteWarning(w, terminal, message, ""); err != nil {
			return err
		}
	}
	hint, hinted := upgradeRowText(row, "details", "restartHint")
	if !hinted {
		hint, hinted = upgradeRowText(row, "error", "suggestion")
	}
	if hinted && !generic(hint) {
		next.require(hint)
	}
	hint, hinted = upgradeRowText(row, "hint")
	switch row["status"] {
	case "consentRequired":
		if hinted {
			next.require(hint)
		}
	case "skippedPinned", "notChecked":
		if message, ok := upgradeRowText(row, "message"); ok {
			next.offer(message)
		} else if hinted {
			next.offer(hint)
		}
	default:
		if hinted && !generic(hint) {
			next.require(hint)
		}
	}
	return nil
}

func (r upgradeReport) skillsChanged() bool {
	return r.skills != nil && slices.ContainsFunc(r.skills.Refreshed, func(skill install.RefreshedGuidance) bool { return skill.Changed })
}

// writeUpgradeSummary is summary.rs summary: one line of counts.
func (r upgradeReport) writeUpgradeSummary(w io.Writer, terminal clistyle.Terminal, shown []upgradeComponent) error {
	count := func(standing upgradeStanding) int {
		total := 0
		for _, component := range shown {
			if component.standing == standing {
				total++
			}
		}
		return total
	}
	plural := func(n int) string {
		if n == 1 {
			return ""
		}
		return "s"
	}
	updated, failed, declined, pinned := count(upgradeUpdated), count(upgradeFailed), count(upgradeDeclined), count(upgradePinned)
	mark := clistyle.MarkDone
	var parts []string
	switch {
	case failed > 0:
		// What went wrong leads; what still worked follows.
		mark = clistyle.MarkFailed
		parts = append(parts, fmt.Sprintf("%d failed", failed))
		if updated > 0 {
			parts = append(parts, fmt.Sprintf("updated %d", updated))
		}
	case updated > 0:
		parts = append(parts, fmt.Sprintf("Updated %d", updated))
	case declined == 0 && pinned == 0:
		parts = append(parts, "Up to date")
	default:
		mark = clistyle.MarkWarning
		parts = append(parts, "Nothing changed")
	}
	if declined > 0 {
		parts = append(parts, fmt.Sprintf("%d waiting for approval", declined))
	}
	if pinned > 0 {
		parts = append(parts, fmt.Sprintf("%d pinned", pinned))
	}
	if !r.skippedPinned && r.skills != nil {
		if r.skillsChanged() {
			parts = append(parts, "skills refreshed")
		} else {
			parts = append(parts, "skills current")
		}
		// Only a missing skill of the bundle itself is worth the line.
		bundled := skills.Names()
		missing := 0
		for _, target := range r.skills.Skipped {
			if slices.Contains(bundled[:], filepath.Base(target)) {
				missing++
			}
		}
		if missing > 0 {
			parts = append(parts, fmt.Sprintf("%d skill%s missing", missing, plural(missing)))
		}
		if conflicts := len(r.skills.Conflicts); conflicts > 0 {
			parts = append(parts, fmt.Sprintf("%d skill conflict%s preserved", conflicts, plural(conflicts)))
		}
	}
	_, err := fmt.Fprintf(w, "%s %s\n", terminal.Paint(mark.Token(), mark.Glyph(clistyle.CurrentGlyphs())), strings.Join(parts, " · "))
	return err
}

// writeDiagnostics follows the account on stderr: the PATH warning, then the
// failure with its retry.
func (r upgradeReport) writeDiagnostics(w io.Writer) error {
	if warning := r.pathWarning(); warning != nil {
		if err := warn(w, *warning); err != nil {
			return err
		}
	}
	if failure := r.reportedFailure(); failure != nil {
		return styledFailure{&output.Failure{Code: failure.Code, Message: failure.Message, Suggestion: failure.Suggestion, Status: r.exitStatus}}.Human(w)
	}
	return nil
}

func (r upgradeReport) pathWarning() *string {
	if r.launcher == "" {
		return nil
	}
	expected, err := filepath.EvalSymlinks(r.launcher)
	for _, directory := range filepath.SplitList(os.Getenv("PATH")) {
		candidate := filepath.Join(directory, flavor.Binary)
		info, statErr := os.Stat(candidate)
		if statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			continue
		}
		if target, linkErr := filepath.EvalSymlinks(candidate); linkErr == nil && err == nil && target == expected {
			return nil
		}
		break
	}
	message := "PATH does not select this managed " + flavor.Binary + ". Use " + r.launcher +
		" directly or put its bin directory first; no shell profile or package-manager files were changed."
	return &message
}
