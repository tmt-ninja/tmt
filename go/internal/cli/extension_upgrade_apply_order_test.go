package cli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// The apply order of a whole plan has no both-arm pair: a native arm needs a
// completed activation and native's release source has no test seam. These
// rows replace the network and the activation as native's own tests do
// (rust/crates/tmt-cli/src/extension_install_command/upgrade_all/complete/tests.rs,
// the Steps fakes) and expect what those tests expect, line beside each.

const applyOrderRestartHint = "Remote upgraded and restarted in the background."

type applyOrderFixture struct {
	run  *completeApplyRun
	log  []string
	fail map[string]error
}

func newApplyOrderFixture(t *testing.T, installed, missing string) *applyOrderFixture {
	t.Helper()
	plan := decodeCompleteExtensionUpgradePlan([]byte(completePlanFixture(installed, missing, "")))
	if plan == nil {
		t.Fatal("invalid fixture")
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	f := &applyOrderFixture{fail: map[string]error{}}
	// An empty private prefix: every product is missing, as in native's tests.
	f.run = (application{}).newCompleteApplyRun(ctx, cancel, home.Root{Dir: t.TempDir()}, t.TempDir(), t.TempDir(), plan, nil)
	f.run.upgrade = func(row extensionUpgradePlanPending, _ prefetchedExtensionUpgrade, _ bool,
		deferred *func() string) (extensionUpgradeApplyRow, func(), error) {
		f.log = append(f.log, row.Product)
		applied := extensionUpgradeApplyRow{Product: row.Product, Status: "changed", Version: row.Selected,
			Details: &localExtensionInstallReport{product: row.Product, version: row.Selected, upgrade: true, changed: true}}
		if row.Product == "remote" {
			*deferred = func() string {
				f.log = append(f.log, "remote restart")
				return applyOrderRestartHint
			}
		}
		if err := f.fail[row.Product]; err != nil {
			applied.Status, applied.Details = "failed", nil
			applied.Error = extensionUpgradeApplyError(row.Product, err, "")
			return applied, nil, err
		}
		if row.Product == "remote" {
			return applied, func() { f.log = append(f.log, "remote settled") }, nil
		}
		return applied, nil, nil
	}
	f.run.install = func(product, _ string, _ bool, _ install.ExtensionInstallation,
		_ func(release.NativeProgress)) (map[string]any, bool, bool, error) {
		f.log = append(f.log, product)
		if err := f.fail[product]; err != nil {
			return nil, false, false, err
		}
		return map[string]any{"extension": product, "installed": true, "changed": true}, true, false, nil
	}
	return f
}

func (f *applyOrderFixture) statuses() []string {
	statuses := make([]string, len(f.run.rows))
	for i, row := range f.run.rows {
		statuses[i] = row.get("product").(string) + " " + row.get("status").(string)
	}
	return statuses
}

const applyOrderUpgrades = `{"products":[],"pending":[` +
	`{"product":"ops","version":"0.1.0-alpha.1","selected":"0.1.0-alpha.2"},` +
	`{"product":"remote","version":"0.1.0-alpha.1","selected":"0.1.0-alpha.2"},` +
	`{"product":"colab","version":"0.1.0-alpha.1","selected":"0.1.0-alpha.2"},` +
	`{"product":"digest","version":"0.1.0-alpha.1","selected":"0.1.0-alpha.2"}]}`

func applyOrderMissing(products ...string) string {
	rows := make([]string, len(products))
	for i, product := range products {
		rows[i] = `{"product":"` + product + `","action":"install","channel":"alpha","version":"0.1.0-alpha.2","status":"pending","selected":true,"hint":"fixture"}`
	}
	return strings.Join(rows, ",")
}

// complete/tests.rs:544-597 and :599-654: the one Remote restart runs after
// every item, also when Remote itself or a later product failed; its hint
// lands on the Remote row and Remote's final progress line follows it.
func TestCompleteApplyRestartsRemoteOnceAfterEveryItem(t *testing.T) {
	for _, failing := range []string{"", "remote", "digest"} {
		t.Run("failing="+failing, func(t *testing.T) {
			f := newApplyOrderFixture(t, applyOrderUpgrades, "")
			if failing != "" {
				f.fail[failing] = errors.New("fixture refused")
			}
			f.run.settle()
			want := []string{"ops", "remote", "colab", "digest", "remote restart", "remote settled"}
			if failing == "remote" {
				// A failed row sent its final line when it failed.
				want = want[:5]
			}
			if !slices.Equal(f.log, want) {
				t.Fatalf("order = %v, want %v", f.log, want)
			}
			wantStatus := []string{"ops changed", "remote changed", "colab changed", "digest changed"}
			if failing != "" {
				wantStatus[slices.Index([]string{"ops", "remote", "colab", "digest"}, failing)] = failing + " failed"
			}
			if got := f.statuses(); !slices.Equal(got, wantStatus) {
				t.Fatalf("rows = %v, want %v (plan order)", got, wantStatus)
			}
			remote := completeUpgradeRow(f.run.rows[1])
			if failing == "remote" {
				if !strings.Contains(string(remote), `"suggestion":"`+applyOrderRestartHint+`"`) {
					t.Fatalf("failed Remote row = %s", remote)
				}
			} else if !strings.Contains(string(remote), `"restartHint":"`+applyOrderRestartHint+`"`) {
				t.Fatalf("Remote row = %s", remote)
			}
			if f.run.interrupted {
				t.Fatal("a refusal is not an interrupt")
			}
		})
	}
}

// complete.rs waits (:661-668): Colab is held behind a Remote item of the
// same plan that may change, and the rows keep their plan positions.
func TestCompleteApplyHoldsColabBehindRemote(t *testing.T) {
	f := newApplyOrderFixture(t,
		`{"products":[],"pending":[{"product":"colab","version":"0.1.0-alpha.1","selected":"0.1.0-alpha.2"}]}`,
		applyOrderMissing("remote"))
	f.run.settle()
	if want := []string{"remote", "colab"}; !slices.Equal(f.log, want) {
		t.Fatalf("order = %v, want %v", f.log, want)
	}
	if got, want := f.statuses(), []string{"colab changed", "remote changed"}; !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want %v (plan order)", got, want)
	}

	// An unselected Remote offer changes nothing, so Colab does not wait.
	f = newApplyOrderFixture(t,
		`{"products":[],"pending":[{"product":"colab","version":"0.1.0-alpha.1","selected":"0.1.0-alpha.2"}]}`,
		strings.Replace(applyOrderMissing("remote"), `"selected":true`, `"selected":false`, 1))
	f.run.settle()
	if got, want := f.statuses(), []string{"colab changed", "remote consentRequired"}; !slices.Equal(f.log, []string{"colab"}) || !slices.Equal(got, want) {
		t.Fatalf("order = %v rows = %v", f.log, got)
	}
}

// complete/tests.rs:153-194: a failed Remote install skips Colab, which needs
// it, and an independent product is still installed.
func TestCompleteApplyRemoteFailureSkipsColabOnly(t *testing.T) {
	f := newApplyOrderFixture(t, `{"products":[],"pending":[]}`, applyOrderMissing("ops", "remote", "colab", "digest"))
	f.fail["remote"] = errors.New("fixture verification refused")
	f.run.settle()
	if want := []string{"ops", "remote", "digest"}; !slices.Equal(f.log, want) {
		t.Fatalf("called = %v, want %v", f.log, want)
	}
	if got, want := f.statuses(), []string{"ops changed", "remote failed", "colab failed", "digest changed"}; !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	if message, _ := f.run.rows[2].get("message").(string); message != "Remote is not ready; Colab needs Remote." {
		t.Fatalf("Colab row = %v", f.run.rows[2])
	}
}

// complete/tests.rs:196-215: an interrupt inside an installer keeps the
// completed work and stops every later item.
func TestCompleteApplyInstallerInterruptStopsLaterItems(t *testing.T) {
	f := newApplyOrderFixture(t, `{"products":[],"pending":[]}`, applyOrderMissing("ops", "remote", "colab", "digest"))
	f.fail["remote"] = context.Canceled
	f.run.settle()
	if want := []string{"ops", "remote"}; !slices.Equal(f.log, want) {
		t.Fatalf("called = %v, want %v", f.log, want)
	}
	if got, want := f.statuses(), []string{"ops changed", "remote failed", "colab failed", "digest failed"}; !f.run.interrupted || !slices.Equal(got, want) {
		t.Fatalf("interrupted=%t rows = %v", f.run.interrupted, got)
	}
}
