//go:build nativecompat && releaseproof && !trial

// The private proof runs only in the verifier's disposable HOME. The predecessor
// CLI has already installed Colab and published its skills.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func main() {
	if err := proveReplacement(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func proveReplacement() error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	// Only act on the temporary prefix beside this proof executable.
	exe, err := os.Executable()
	if err != nil || len(os.Args) != 8 || filepath.Dir(exe) != cwd || invoke.Getenv("HOME") != cwd ||
		invoke.Getenv("TMPDIR") != cwd || filepath.Dir(os.Args[1]) != cwd || filepath.Dir(invoke.Getenv("TMT_HOME")) != cwd {
		return errors.New("Pages replacement needs an isolated verification directory")
	}
	root, err := home.Resolve(invoke.LookupEnv, cwd)
	if err != nil {
		return err
	}
	prefix, running, previous, version := os.Args[1], os.Args[2], os.Args[3], os.Args[4]
	before, err := skills.ReadOwners(root.Dir)
	if err != nil {
		return err
	}
	names := []string{"tmt-colab", "tmt-design-system"}
	for _, name := range names {
		if before[name].Owner != "colab" || len(before[name].Targets) == 0 {
			return fmt.Errorf("Colab did not publish %s", name)
		}
		for _, target := range before[name].Targets {
			relative, err := filepath.Rel(cwd, target)
			if err != nil || !filepath.IsLocal(relative) {
				return fmt.Errorf("skill target outside the proof home: %s", target)
			}
			if _, err := os.Readlink(target); err != nil {
				return err
			}
			if _, err := os.Stat(filepath.Join(target, "SKILL.md")); err != nil {
				return err
			}
		}
	}

	// Reproduce an interrupted upgrade with the real signed archive and receipts.
	// The public CLI correctly refuses a second install alongside Colab.
	ctx := context.Background()
	channel := release.NativeChannel(os.Args[5])
	active, err := install.InstallLocalExtension(ctx, "page", prefix, os.Args[6], os.Args[7], channel, running, nil)
	if err != nil {
		return err
	}
	if !active.Fresh || !active.Changed || active.Version != version {
		return errors.New("expected a fresh Pages activation at the candidate version")
	}
	plan := install.PageReplacement{Previous: previous, Version: version, Channel: channel, Resume: true}
	result, err := plan.Apply(ctx, root, prefix, running, nil, nil)
	if err != nil {
		return err
	}
	if !result.Changed || result.Version != version {
		return errors.New("Pages replacement did not select the candidate")
	}
	after, err := skills.ReadOwners(root.Dir)
	if err != nil {
		return err
	}
	if _, exists := after["tmt-colab"]; exists {
		return errors.New("retired Colab skill still registered")
	}
	for _, old := range names {
		name := old
		if old == "tmt-colab" {
			name = "tmt-page"
		}
		for _, target := range before[old].Targets {
			replacement := filepath.Join(filepath.Dir(target), name)
			if after[name].Owner != "page" || !slices.Contains(after[name].Targets, replacement) {
				return fmt.Errorf("Pages did not take over %s", replacement)
			}
			if _, err := os.Readlink(replacement); err != nil {
				return err
			}
			if old != name {
				if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("retired skill still present: %s", target)
				}
			}
		}
	}
	// Check actual managed links and their bytes against the active receipt.
	page := install.ReadExtensionInstallation(prefix, "page", running)
	var current bool
	var checkErr error
	if err := page.WithActiveSkills(prefix, "page", func(bundle []install.OwnedSkill) {
		current, checkErr = install.OwnedSkillsCurrent(root, "page", bundle)
	}); err != nil {
		return err
	}
	if checkErr != nil {
		return checkErr
	}
	if !current {
		return errors.New("managed skills do not match the active Pages release")
	}
	return nil
}
