package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// The isolated build's upgrade follows the tmt-go prerelease channel only
// (go-v<core>-alpha.<n> GitHub prereleases) and installs exactly as
// tmt-go-install.sh does. It never reads or writes the data root; the new
// binary opens it as usual.

type goUpgradeSource interface {
	Newest(context.Context, string) (release.GoRelease, error)
	Exact(context.Context, release.GoVersion, string) (release.GoRelease, error)
	Acquire(context.Context, release.GoRelease) (map[string][]byte, error)
}

func goUpgradeFailure(message string) *output.Failure {
	return &output.Failure{Code: "GO_UPGRADE_FAILED", Message: message, Status: 1}
}

func (app application) runGoUpgrade(ctx context.Context, invocation invocation, stdout, stderr io.Writer) int {
	for _, option := range []string{"channel", "unpin", "allow-schema-ahead"} {
		if invocation.has(option) {
			return publish(stdout, stderr, &output.Failure{Code: "GO_UPGRADE_UNSUPPORTED_OPTION", Status: 1,
				Message: "tmt-go upgrade follows only the tmt-go prerelease channel; --" + option + " does not apply. Use tmt-go upgrade, or --to <go-v tag or version>. Nothing was changed."},
				invocation.json)
		}
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return publish(stdout, stderr, goUpgradeFailure(release.UnsupportedPlatformMessage(runtime.GOOS, runtime.GOARCH)), invocation.json)
	}
	var exact release.GoVersion
	if invocation.has("to") {
		if exact, ok = release.ParseGoVersion(invocation.options["to"]); !ok {
			return publish(stdout, stderr, goUpgradeFailure(fmt.Sprintf("%q is not a tmt-go prerelease; select a go-v<version>-alpha.<n> tag or its version. Nothing was changed.", invocation.options["to"])), invocation.json)
		}
	}
	installation, err := install.ReadGoInstallation(app.hookFlusherExecutable, os.Getenv("TMT_GO_PREFIX"))
	if err != nil {
		return publish(stdout, stderr, goUpgradeFailure(err.Error()), invocation.json)
	}
	running, runningKnown := release.ParseGoVersion(Version)
	source := app.goUpgradeSource
	if source == nil {
		source = release.NewGoSource(invoke.LookupEnv)
	}
	var candidate release.GoRelease
	if invocation.has("to") {
		candidate, err = source.Exact(ctx, exact, target)
	} else {
		if !runningKnown {
			return publish(stdout, stderr, goUpgradeFailure(fmt.Sprintf("This tmt-go reports version %s, not a tmt-go prerelease, so the newest cannot be compared with it. Select one with --to. Nothing was changed.", Version)), invocation.json)
		}
		candidate, err = source.Newest(ctx, target)
	}
	if err != nil {
		return publish(stdout, stderr, goUpgradeFailure(err.Error()), invocation.json)
	}
	report := goUpgradeReport{Previous: Version, Version: candidate.Version.String(), Tag: candidate.Version.Tag(), Link: installation.Link()}
	if !invocation.has("to") && candidate.Version.Compare(running) <= 0 {
		// Never a downgrade: an older newest is reported as current too.
		report.Status, report.Version, report.Tag = "current", running.String(), running.Tag()
		return publish(stdout, stderr, report, invocation.json)
	}
	if runningKnown && candidate.Version.Compare(running) < 0 {
		report.Downgrade = true
		if _, err := fmt.Fprintf(stderr, "Warning: installing tmt-go %s, older than the running %s. Its data root is not downgraded.\n", candidate.Version, running); err != nil {
			return 1
		}
	}
	files, err := source.Acquire(ctx, candidate)
	if err != nil {
		return publish(stdout, stderr, goUpgradeFailure(err.Error()), invocation.json)
	}
	changed, err := installation.InstallGoVersion(candidate.Version.String(), files)
	if err != nil {
		return publish(stdout, stderr, goUpgradeFailure(err.Error()), invocation.json)
	}
	report.Status = "installed"
	if !changed && runningKnown && candidate.Version == running {
		report.Status = "current"
	}
	report.Changed = changed
	return publish(stdout, stderr, report, invocation.json)
}

type goUpgradeReport struct {
	Status    string `json:"status"`
	Version   string `json:"version"`
	Tag       string `json:"tag"`
	Previous  string `json:"previous"`
	Link      string `json:"link"`
	Changed   bool   `json:"changed"`
	Downgrade bool   `json:"downgrade"`
}

func (r goUpgradeReport) Human(w io.Writer) error {
	var err error
	if r.Status == "current" {
		_, err = fmt.Fprintf(w, "tmt-go %s is current at %s.\n", r.Version, r.Link)
	} else {
		_, err = fmt.Fprintf(w, "Installed tmt-go %s at %s (was %s). Earlier versions stay under lib/tmt-go for rollback.\n", r.Version, r.Link, r.Previous)
	}
	return err
}

func (r goUpgradeReport) JSON() any                  { return r }
func (r goUpgradeReport) HumanStream() output.Stream { return output.Stdout }
func (r goUpgradeReport) ExitStatus() int            { return 0 }
