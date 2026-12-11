package agy

import (
	"slices"
	"testing"
)

// Native AgyLifecycle::prepare_launch distinguishes provider subcommands,
// their use as flag values, a prompt boundary and an existing exact grant.
func TestWritableStateDirectoryMatchesNativeLaunchGrammar(t *testing.T) {
	const state = "/tmp/agy-state"
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"interactive", nil, []string{"--add-dir", state}},
		{"flag values", []string{"--project", "update", "--settings=help", "--", "prompt"},
			[]string{"--project", "update", "--settings=help", "--add-dir", state, "--", "prompt"}},
		{"subcommand", []string{"--project", "work", "acp"}, []string{"--project", "work", "acp"}},
		{"separate grant", []string{"--add-dir", state, "--", "prompt"}, []string{"--add-dir", state, "--", "prompt"}},
		{"inline grant", []string{"--add-dir=" + state}, []string{"--add-dir=" + state}},
		{"prompt tail", []string{"--", "--add-dir", state}, []string{"--add-dir", state, "--", "--add-dir", state}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := WithWritableStateDirectory(tc.args, state); !slices.Equal(got, tc.want) {
				t.Fatalf("Antigravity launch = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLaunchModelReplacesOnlyProviderOptions(t *testing.T) {
	args := []string{"--project", "sandbox", "-m=old", "--model", "older", "--", "--model", "prompt"}
	want := []string{"--project", "sandbox", "--model", "selected", "--", "--model", "prompt"}
	if got := WithLaunchModel(args, "selected"); !slices.Equal(got, want) {
		t.Fatalf("Antigravity launch = %q, want %q", got, want)
	}
}
