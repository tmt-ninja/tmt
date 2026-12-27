package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// upgradeTerminal keeps stream evidence, raw input and rendering together.
type upgradeTerminal struct {
	interaction clistyle.Interaction
	style       clistyle.Terminal
	input       io.Reader
	enterRaw    func() (restore func() error, err error)
}

func (app application) upgradeScreen(inv invocation, stdout, stderr io.Writer) upgradeTerminal {
	if app.upgradeTerminal != nil {
		screen := *app.upgradeTerminal
		screen.interaction.JSON = inv.json
		return screen
	}
	output, _ := stdout.(*os.File)
	diagnostic, _ := stderr.(*os.File)
	return upgradeTerminal{
		interaction: clistyle.DetectInteraction(inv.json, app.stdin, output, diagnostic),
		style:       clistyle.OutputTerminal(output, inv.json, nil),
		input:       app.stdin,
		enterRaw: func() (func() error, error) {
			fd := int(app.stdin.Fd())
			state, err := term.MakeRaw(fd)
			if err != nil {
				return nil, err
			}
			return func() error { return term.Restore(fd, state) }, nil
		},
	}
}

type upgradePreview struct {
	current, selected, migration string
	human, yes, explicit         bool
}

// approveUpgradePlan follows native preview.rs::approve. Only an accepted
// screen can carry the edited selections into the existing apply path.
func approveUpgradePlan(ctx context.Context, screen upgradeTerminal, preview upgradePreview,
	plan *completeExtensionUpgradePlan, stdout, stderr io.Writer,
) (proceed, consent bool, err error) {
	if preview.yes || !preview.human {
		*plan = *plan.withDefaults(preview.yes)
	}
	if !preview.human {
		return true, preview.yes, nil
	}
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	defer func() {
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("Could not present upgrade approval. %w", err)
		}
	}()
	if err := writeUpgradePreview(stdout, screen.style, preview, plan.installed); err != nil {
		return false, false, err
	}
	accepted, err := reviewUpgradeOffers(screen, stdout, plan, preview.yes)
	if err != nil {
		return false, false, err
	}
	if !accepted {
		_, err := io.WriteString(stdout, "  No components were changed.\n")
		return false, false, err
	}
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	if preview.yes {
		for _, row := range plan.providers {
			if hint, ok := row["hint"].(string); ok {
				if _, err := fmt.Fprintf(stdout, "  New provider scope requires interactive approval: %s\n", clistyle.Escape(hint)); err != nil {
					return false, false, err
				}
			}
		}
		return true, true, nil
	}
	hasPending := func(row map[string]any) bool { return row["status"] == "pending" }
	material := preview.explicit || (preview.selected != "" && preview.selected != preview.current) ||
		len(plan.installed.Pending) != 0 || slices.ContainsFunc(plan.missing, hasPending) || slices.ContainsFunc(plan.providers, hasPending)
	if !material {
		return true, true, nil
	}
	if err := process.WriteQuestion(screen.input, stderr, "  Upgrade? [Y/n] "); err != nil {
		return false, false, err
	}
	accepted, err = readConsentAnswer(screen.input, true)
	if err != nil {
		return false, false, err
	}
	if !accepted {
		_, err = io.WriteString(stderr, "  No components were changed.\n")
	}
	return accepted, accepted, err
}

func upgradeMigrationDetail(ctx context.Context, coreSchema func() (uint32, bool)) string {
	if candidate, available := coreSchema(); available {
		if root, failure := adapterRoot(); failure == nil {
			if version, err := storage.ReadApplicationSchema(ctx, root); err == nil {
				switch {
				case candidate > version:
					return "migration needed (data kept)"
				case candidate == version:
					return "no migration needed"
				}
			}
		}
	}
	return "migration unknown"
}

func writeUpgradePreview(out io.Writer, terminal clistyle.Terminal, preview upgradePreview, installed *extensionUpgradePlan) error {
	if _, err := fmt.Fprintf(out, "\n  %s\n\n", terminal.Paint(clistyle.TokenTitle, "Upgrade")); err != nil {
		return err
	}
	table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnDetail, clistyle.ColumnDetail)
	cliStatus := "pending"
	switch {
	case preview.selected == "":
		cliStatus = "skippedPinned"
	case preview.selected == preview.current && !preview.explicit:
		cliStatus = "unchanged"
	}
	addUpgradePreviewRow(table, "tmt", extensionUpgradeTarget{status: cliStatus, version: preview.current, selected: preview.selected}, preview.migration)
	targets := extensionUpgradePlanTargets(installed)
	for _, product := range slices.Sorted(maps.Keys(targets)) {
		addUpgradePreviewRow(table, product, targets[product], "migration unknown")
	}
	if err := table.Write(out, terminal); err != nil {
		return err
	}
	if _, err := io.WriteString(out, "\n"); err != nil {
		return err
	}
	for _, note := range [...]string{"Application data is kept.", "Bundled agent skills are included."} {
		width := len(note)
		if terminal.Width != nil {
			width = max(0, *terminal.Width-2)
		}
		for _, line := range clistyle.FitLines(note, width, clistyle.AlignLeft, clistyle.TruncateEnd, 6) {
			if _, err := fmt.Fprintf(out, "  %s\n", strings.TrimRight(line, " ")); err != nil {
				return err
			}
		}
	}
	_, err := io.WriteString(out, "\n")
	return err
}

func addUpgradePreviewRow(table *clistyle.Table, product string, target extensionUpgradeTarget, migration string) {
	version := target.version
	if version == "" {
		version = "unknown"
	}
	if target.selected != "" && target.selected != version {
		version += " → " + target.selected
	}
	detail := "up to date"
	switch target.status {
	case "pending":
		detail = migration
		if hint := extensionUpgradeRestartHint(product, target.selected); hint != "" && target.selected != "" {
			detail += "; " + hint
		}
	case "skippedPinned":
		detail = "pinned"
	case "notChecked":
		detail = "not checked (CLI pinned)"
	case "failed":
		detail = "preview unavailable"
	}
	table.AddRow(clistyle.Cell{Text: product, Token: clistyle.TokenTitle}, clistyle.Cell{Text: version},
		clistyle.Cell{Text: detail, Token: clistyle.TokenDim})
}

func reviewUpgradeOffers(screen upgradeTerminal, out io.Writer, plan *completeExtensionUpgradePlan, yes bool) (bool, error) {
	// Keep non-actionable notices out of the picker. The row maps stay shared
	// so selection changes still reach the approved plan.
	visible := *plan
	visible.missing = slices.DeleteFunc(slices.Clone(plan.missing), func(row map[string]any) bool { return row["status"] == "unpublished" })
	plan = &visible
	labels := make([]string, 0, len(plan.missing)+len(plan.providers))
	for _, row := range plan.missing {
		label := fmt.Sprintf("%s: %s %s (bundled skills included)", row["product"], row["action"], upgradeScopeText(row, "version", "unknown"))
		if previous, ok := row["previous"].(string); ok {
			label = fmt.Sprintf("Replace colab %s with page %s on %s and move its managed skills", previous, row["version"], row["channel"])
		}
		if row["product"] == "page" {
			label += "; needs remote"
		}
		labels = append(labels, label)
	}
	for _, row := range plan.providers {
		labels = append(labels, fmt.Sprintf("%s integration: %s", row["provider"], row["hint"]))
	}
	rows := slices.Concat(plan.missing, plan.providers)
	accepted := true
	if yes {
		for i, label := range labels {
			if _, err := fmt.Fprintf(out, "  [%s] %s\n", upgradeCheckMark(rows[i]), clistyle.Escape(label)); err != nil {
				return false, err
			}
		}
	} else if len(labels) != 0 {
		var err error
		accepted, err = chooseUpgradeOffers(screen, out, plan, labels, rows)
		if err != nil {
			return false, err
		}
	}
	return accepted, writeUpgradeProviderScopes(out, plan.providers)
}

func upgradeCheckMark(row map[string]any) string {
	if row["selected"] == true {
		return "x"
	}
	return " "
}

func chooseUpgradeOffers(screen upgradeTerminal, out io.Writer, plan *completeExtensionUpgradePlan,
	labels []string, rows []map[string]any,
) (accepted bool, err error) {
	return chooseInstallOffers(screen, out, labels, func(i int) string {
		return upgradeCheckMark(rows[i])
	}, plan.toggleSelection)
}

func chooseInstallOffers(screen upgradeTerminal, out io.Writer, labels []string,
	checkMark func(int) string, toggle func(int) string,
) (accepted bool, err error) {
	if len(labels) == 0 {
		return true, nil
	}
	restore, err := screen.enterRaw()
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, restore()) }()
	const controls = "↑/↓ move · space select · Enter review · Ctrl-C cancel"
	cursor, reason := 0, controls
	width := clistyle.SmallWidth
	if screen.style.Width != nil {
		width = *screen.style.Width
	}
	writeLine := func(text string) error {
		_, err := io.WriteString(out, clistyle.Fit(text, max(0, width-1), clistyle.AlignLeft, clistyle.TruncateEnd)+"\r\n")
		return err
	}
	for {
		for i, label := range labels {
			marker := " "
			if i == cursor {
				marker = ">"
			}
			if err := writeLine(fmt.Sprintf("%s [%s] %s", marker, checkMark(i), label)); err != nil {
				return false, err
			}
		}
		if err := writeLine(reason); err != nil {
			return false, err
		}
		if buffer, ok := out.(interface{ Flush() error }); ok {
			if err := buffer.Flush(); err != nil {
				return false, err
			}
		}
		key, err := readUpgradeKey(screen.input)
		if err != nil {
			return false, err
		}
		switch key {
		case upgradeReview:
			return true, nil
		case upgradeCancel:
			return false, nil
		case upgradeUp:
			cursor = (cursor + len(labels) - 1) % len(labels)
		case upgradeDown:
			cursor = (cursor + 1) % len(labels)
		case upgradeToggle:
			reason = toggle(cursor)
			if reason == "" {
				reason = controls
			}
		}
		if _, err := fmt.Fprintf(out, "\x1b[%dA\x1b[J", len(labels)+1); err != nil {
			return false, err
		}
	}
}

type upgradeKey uint8

const (
	upgradeReview upgradeKey = iota + 1
	upgradeCancel
	upgradeUp
	upgradeDown
	upgradeToggle
)

func readUpgradeKey(input io.Reader) (upgradeKey, error) {
	var token [1]byte
	var state uint8
	for {
		if _, err := io.ReadFull(input, token[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return upgradeCancel, nil
			}
			return 0, err
		}
		byteRead, previous := token[0], state
		state = 0
		switch {
		case byteRead == 3 || byteRead == 4:
			return upgradeCancel, nil
		case previous == 0 && byteRead == 27:
			state = 1
		case previous == 1 && (byteRead == '[' || byteRead == 'O'):
			state = 2
		case previous == 2 && byteRead == 'A':
			return upgradeUp, nil
		case previous == 2 && byteRead == 'B':
			return upgradeDown, nil
		case previous == 0 && byteRead == ' ':
			return upgradeToggle, nil
		case previous == 0 && (byteRead == '\r' || byteRead == '\n'):
			return upgradeReview, nil
		}
	}
}

func writeUpgradeProviderScopes(out io.Writer, providers []map[string]any) error {
	var hooks, usage bool
	for _, row := range providers {
		if row["selected"] != true {
			continue
		}
		for _, hook := range completeScopeObjects(row["hooks"]) {
			hooks = true
			usage = usage || hook["usage"] == true
		}
	}
	if hooks {
		note := setupAnswersNote
		if usage {
			note = setupUsageNote
		}
		if _, err := fmt.Fprintln(out, note); err != nil {
			return err
		}
	}
	for _, row := range providers {
		if row["selected"] != true {
			continue
		}
		for _, skill := range completeScopeObjects(row["skills"]) {
			if _, err := fmt.Fprintf(out, "  skill: %s\n", clistyle.Escape(upgradeScopeText(skill, "path", "unknown"))); err != nil {
				return err
			}
		}
		for _, hook := range completeScopeObjects(row["hooks"]) {
			if _, err := fmt.Fprintf(out, "  %s: %s\n", clistyle.Escape(upgradeScopeText(hook, "path", "unknown")),
				clistyle.Escape(upgradeScopeText(hook, "events", "hooks"))); err != nil {
				return err
			}
		}
	}
	return nil
}

func upgradeScopeText(row map[string]any, key, fallback string) string {
	if value, ok := row[key].(string); ok {
		return value
	}
	return fallback
}
