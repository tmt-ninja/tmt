//go:build darwin || linux

package cli

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type boundStartRepo struct {
	callerBindingRepo
	adopted   []ports.InitialSessionAdoption
	committed []ports.IndependentSessionCommit
}

func (r *boundStartRepo) AdoptInitialSession(event ports.InitialSessionAdoption) (bool, error) {
	r.adopted = append(r.adopted, event)
	return true, nil
}

func (r *boundStartRepo) CommitIndependentSession(event ports.IndependentSessionCommit) (bool, error) {
	r.committed = append(r.committed, event)
	return true, nil
}

// Native bind_remembered continues a SessionStart as Caller::Bound, whose
// Started proposal commits through commit_session (provider_hook_command.rs
// :1853, :2384) even though the identity remembers a session; only a binding
// with nothing remembered takes adopt_initial_session's path.
func TestAStartOnARememberedBindingCommitsTheBoundStart(t *testing.T) {
	const session = "22222222-2222-4222-8222-222222222222"
	runtime := core.ProcessIncarnation{PID: 40, StartIdentity: "ps-v1:Sun Dec 6 09:42:24 2026"}
	for _, tc := range []struct {
		name     string
		driver   core.DriverName
		selected *core.ResumeSession
		commit   bool
		mode     core.ResumeRuntimeMode
	}{
		{"remembered claude", core.DriverClaude, &core.ResumeSession{Driver: core.DriverClaude, ProviderSession: session}, true, core.ResumeRuntimeDefault},
		{"remembered codex", core.DriverCodex, &core.ResumeSession{Driver: core.DriverCodex, ProviderSession: session}, true, core.ResumeRuntimeEmbedded},
		{"nothing remembered", core.DriverClaude, nil, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding := core.Binding{ID: "binding", IdentityID: "identity", Session: core.BindingSessionState{RuntimeState: "unknown"}}
			repo := &boundStartRepo{callerBindingRepo: callerBindingRepo{row: binding}}
			store := talkRecoveryStore{tx: listingTestTx{bindings: repo}}
			current := &core.ResumeSnapshot{PriorBinding: &binding, Selected: tc.selected, Fence: core.ResumeFence{Version: 3}}
			admitted := binding
			admitted.Session = core.BindingSessionState{RuntimeState: "running", LastTransition: new("started"),
				Runtime: &runtime, ProviderSessionID: new(session)}
			read := func() (*core.ResumeSnapshot, error) {
				return &core.ResumeSnapshot{PriorBinding: &admitted, Selected: tc.selected, Fence: current.Fence}, nil
			}
			got := admitIndependentHookKey(t.Context(), home.Root{}, store, current, runtime, tc.driver, session, read)
			if got == nil {
				t.Fatal("start was not admitted")
			}
			if tc.commit {
				if len(repo.adopted) != 0 || len(repo.committed) != 1 {
					t.Fatalf("adopted %d, committed %d", len(repo.adopted), len(repo.committed))
				}
				event := repo.committed[0]
				if event.Driver != tc.driver || event.Mode != tc.mode || event.ProviderSession != session || event.Fence != current.Fence ||
					event.Next.RuntimeState != "running" || event.Next.Runtime == nil || *event.Next.Runtime != runtime ||
					event.Next.ProviderSessionID == nil || *event.Next.ProviderSessionID != session || event.Refusal != nil {
					t.Fatalf("bound start commit = %+v", event)
				}
				return
			}
			if len(repo.adopted) != 1 || len(repo.committed) != 0 {
				t.Fatalf("adopted %d, committed %d", len(repo.adopted), len(repo.committed))
			}
		})
	}
}
