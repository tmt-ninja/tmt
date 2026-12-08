package exthooks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestContextContributionsShareDeadlineAndVerifyConsent(t *testing.T) {
	root, _, bin := updateFixture(t)
	id := core.IdentityID("11111111-1111-4111-8111-111111111111")
	var calls []string
	var deadline time.Time
	runner := probeRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		name := filepath.Base(spec.Path)
		calls = append(calls, name)
		current, ok := ctx.Deadline()
		if !ok || (!deadline.IsZero() && deadline != current) ||
			spec.Timeout <= 0 || spec.Timeout > contextDeadline || spec.MaxOut != contextOutput ||
			!slices.Equal(spec.Args, []string{"__tmt-hooks", "1", "context"}) ||
			!slices.Contains(spec.Env, deliveryMarker+"=1") ||
			// Native extension_hooks.rs :589 writes version first.
			string(spec.Stdin) != `{"version":1,"identityId":"11111111-1111-4111-8111-111111111111"}` {
			t.Fatalf("unexpected context call %q %v with deadline %s and output cap %d", name, spec.Args, current, spec.MaxOut)
		}
		deadline = current
		switch name {
		case "tmt-a":
			return ports.Bounded{}, errors.New("fixture execution failed")
		case "tmt-b":
			return ports.Bounded{ExitCode: 1, Stdout: []byte(`{"summary":"not successful"}`)}, nil
		case "tmt-c":
			return ports.Bounded{Stdout: []byte(`{"summary":"too much stderr"}`), Stderr: make([]byte, contextOutput+1)}, nil
		case "tmt-d":
			return ports.Bounded{Stdout: []byte(`{"summary":" attributed "}`)}, nil
		default:
			t.Fatalf("unconsented or changed extension invoked: %s", name)
			return ports.Bounded{}, nil
		}
	})
	if got := ContextContributions(t.Context(), root, runner, id); len(got) != 0 || len(calls) != 0 {
		t.Fatalf("missing consent invoked %q -> %+v", calls, got)
	}
	for _, name := range []string{"e", "d", "c", "b", "a"} {
		file := filepath.Join(bin, "tmt-"+name)
		if err := os.WriteFile(file, []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
		probe := probeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
			return ports.Bounded{Stdout: []byte("TMT-HOOKS/1\ncontext_v1\n")}, nil
		})
		if _, err := Enable(t.Context(), probe, root, name, bin, filepath.Join(bin, "core")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(bin, "tmt-e"), 0777); err != nil {
		t.Fatal(err)
	}
	if got := ContextContributions(t.Context(), root, runner, id); !slices.Equal(got, []ContextContribution{{Extension: "d", Summary: " attributed "}}) ||
		!slices.Equal(calls, []string{"tmt-a", "tmt-b", "tmt-c", "tmt-d"}) {
		t.Fatalf("calls %q, contributions %+v", calls, got)
	}
	t.Setenv(deliveryMarker, "")
	if got := ContextContributions(t.Context(), root, runner, id); len(got) != 0 || len(calls) != 4 {
		t.Fatalf("recursive context ran: %q %+v", calls, got)
	}
}

func TestExtensionContextSummaryStrictShapeAndScalarLimit(t *testing.T) {
	long := strings.Repeat("☃", 240)
	for _, tc := range []struct{ input, want string }{
		{`{"summary":"  informational "}`, "  informational "},
		{`{"summary":"` + long + `"}`, long},
		{`{"summary":"` + long + `x"}`, ""},
		{`{"summary":"\u2003"}`, ""},
		{`{"summary":null}`, ""},
		{`{"summary":"value","extra":true}`, ""},
		{`{"summary":"one","summary":"two"}`, ""},
		{"{\"summary\":\"\xff\"}", ""},
	} {
		if got := decodeSummary([]byte(tc.input)); got != tc.want {
			t.Fatalf("summary for %q = %q", tc.input, got)
		}
	}
}

// Native extension_hooks.rs context_contributions :578-610: the shared cap
// bounds the child through the runner; an answer the runner returned without
// error is kept even when the cap has passed by the time it is read, a runner
// error is no contribution, and a child that has not answered is cut at the
// cap, or at the caller's own deadline when that is nearer.
func TestContextContributionKeepsAnAnswerTheRunnerReturned(t *testing.T) {
	root, _, bin := updateFixture(t)
	id := core.IdentityID("11111111-1111-4111-8111-111111111111")
	if err := os.WriteFile(filepath.Join(bin, "tmt-d"), []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	probe := probeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		return ports.Bounded{Stdout: []byte("TMT-HOOKS/1\ncontext_v1\n")}, nil
	})
	if _, err := Enable(t.Context(), probe, root, "d", bin, filepath.Join(bin, "core")); err != nil {
		t.Fatal(err)
	}
	answer := ports.Bounded{Stdout: []byte(`{"summary":"kept"}`)}
	want := []ContextContribution{{Extension: "d", Summary: "kept"}}

	// The child answered inside the cap; the runner hands the answer over
	// just after it. Native has no second look at the clock.
	late := probeRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		deadline, bounded := ctx.Deadline()
		if !bounded || spec.Timeout <= 0 || spec.Timeout > contextDeadline {
			t.Fatalf("context call without the shared cap: %v, %v", deadline, spec.Timeout)
		}
		time.Sleep(time.Until(deadline) + 20*time.Millisecond)
		return answer, nil
	})
	if got := ContextContributions(t.Context(), root, late, id); !slices.Equal(got, want) {
		t.Fatalf("an answer returned without error = %+v, want %+v", got, want)
	}

	// The same answer beside a runner error is no contribution.
	for _, failure := range []error{context.DeadlineExceeded, errors.New("child cleanup unconfirmed")} {
		failed := probeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) { return answer, failure })
		if got := ContextContributions(t.Context(), root, failed, id); len(got) != 0 {
			t.Fatalf("runner error %v kept %+v", failure, got)
		}
	}

	// A child that has not answered is cut at the cap, and at the caller's
	// deadline when that is nearer: the hook's own budget does not grow.
	silent := probeRunner(func(ctx context.Context, _ ports.ProcessSpec) (ports.Bounded, error) {
		<-ctx.Done()
		return ports.Bounded{}, ctx.Err()
	})
	started := time.Now()
	if got := ContextContributions(t.Context(), root, silent, id); len(got) != 0 {
		t.Fatalf("a silent child contributed %+v", got)
	}
	if elapsed := time.Since(started); elapsed < contextDeadline-20*time.Millisecond || elapsed > contextDeadline+time.Second {
		t.Fatalf("a silent child was cut after %v, want about %v", elapsed, contextDeadline)
	}
	near, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	started = time.Now()
	if got := ContextContributions(near, root, silent, id); len(got) != 0 {
		t.Fatalf("a silent child contributed %+v", got)
	}
	if elapsed := time.Since(started); elapsed > contextDeadline-50*time.Millisecond {
		t.Fatalf("the caller's nearer deadline did not bound the child: %v", elapsed)
	}
}
