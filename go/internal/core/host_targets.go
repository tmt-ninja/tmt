package core

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
)

const maxExternalHostTargets = 16

// HostTargets is the immutable target grammar set for one invocation.
// Its zero value knows the built-in tmux and PTY grammars.
type HostTargets struct {
	external []*hostgrammar.HostGrammar
}

// NewHostTargets accepts already-admitted grammars in registry order.
// It never checks or grants permission to execute a driver.
func NewHostTargets(grammars []*hostgrammar.HostGrammar) HostTargets {
	var targets HostTargets
	for _, grammar := range grammars {
		if len(targets.external) == maxExternalHostTargets {
			break
		}
		if grammar != nil && grammar.Name() != "" && !targets.conflicts(grammar) {
			targets.external = append(targets.external, grammar)
		}
	}
	return targets
}

func (targets HostTargets) conflicts(candidate *hostgrammar.HostGrammar) bool {
	builtins := HostTargets{}
	if candidate.Name() == "tmux" || candidate.Name() == "pty" {
		return true
	}
	if _, ok := builtins.PaneIDHost(candidate.PaneIDPrefix() + "1"); ok {
		return true
	}
	if sample, ok := candidate.SampleTarget(); ok && builtins.isPaneTargetText(sample) {
		return true
	}
	for _, registered := range targets.external {
		if _, conflicts := candidate.Conflict(registered); conflicts {
			return true
		}
	}
	return false
}

// PaneIDHost identifies the owner of an opaque pane ID without normalizing it.
func (targets HostTargets) PaneIDHost(value string) (string, bool) {
	if id, ok := strings.CutPrefix(value, "%"); ok && isASCIIDigits(id) {
		return "tmux", true
	}
	if isPTYPaneID(value) {
		return "pty", true
	}
	for _, grammar := range targets.external {
		if grammar.IsPaneID(value) {
			return grammar.Name(), true
		}
	}
	return "", false
}

func (targets HostTargets) IsPaneTarget(value string) bool {
	return targets.isPaneTargetText(TargetText(value))
}

func (targets HostTargets) isPaneTargetText(value string) bool {
	if isTmuxTarget(value) || isPTYPaneID(value) {
		return true
	}
	for _, grammar := range targets.external {
		if grammar.IsTarget(value) {
			return true
		}
	}
	return false
}
