package workspace

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

func (w *placeWorld) exec(statement string) {
	w.t.Helper()
	db, err := sql.Open("sqlite", w.root.Database)
	if err != nil {
		w.t.Fatal(err)
	}
	_, err = db.ExecContext(w.t.Context(), statement)
	if err := errors.Join(err, db.Close()); err != nil {
		w.t.Fatal(err)
	}
}

// Only a failed start that is proven to be over is started again (#8731).
func TestOnlyAFailedStartThatIsOverIsStartedAgain(t *testing.T) {
	here, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	first, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), 1)
	if err != nil || first.Incarnation.Start == here.Incarnation.Start {
		t.Fatalf("no other start to compare: %+v, %v", first, err)
	}
	living := fmt.Sprintf("runtime_pid=%d,runtime_start_identity='%s'", here.Incarnation.PID, here.Incarnation.Start)
	gone := fmt.Sprintf("runtime_pid=%d,runtime_start_identity='%s'", here.Incarnation.PID, first.Incarnation.Start)
	for _, test := range []struct {
		name, preferences, binding string
		want                       bool
	}{
		{"failed and gone", "stale_at_ms=3", "runtime_state='ended'," + gone, true},
		{"it did not fail", "stale_at_ms=NULL", "runtime_state='ended'," + gone, false},
		{"another start is under way", "stale_at_ms=3,resume_pending_at_ms=4", "runtime_state='ended'," + gone, false},
		{"its agent lives", "stale_at_ms=3", "runtime_state='running'," + living, false},
		{"it says ended, but the agent lives", "stale_at_ms=3", "runtime_state='ended'," + living, false},
		{"nobody can tell", "stale_at_ms=3", "runtime_state='ended',runtime_start_identity='unreadable',runtime_pid=" + fmt.Sprint(os.Getpid()), false},
		{"no agent is known yet", "stale_at_ms=3", "runtime_state='unknown',runtime_pid=NULL,runtime_start_identity=NULL", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			world := newPlaceWorld(t)
			world.exec("UPDATE identity_session_preferences SET " + test.preferences + " WHERE identity_id='" + placeAnn + "'")
			world.exec("UPDATE bindings SET " + test.binding + " WHERE identity_id='" + placeAnn + "'")
			rows, _, err := world.source.plan(t.Context(), world.root, "/opt/tmt", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				if row.saved.Identity == nil || row.saved.Identity.ID != placeAnn {
					continue
				}
				if row.again != test.want {
					t.Fatalf("starts again: %t, want %t (%s)", row.again, test.want, row.Message)
				}
				if !test.want && test.preferences != "stale_at_ms=NULL" && (len(row.argv) != 0 || !strings.Contains(row.Message, "its last start failed; tmt resume -- ann")) {
					t.Fatalf("it is not only named: %v %s", row.argv, row.Message)
				}
				return
			}
			t.Fatal("ann is in no row")
		})
	}
}

// Between the plan and the start another start can begin.
func TestAFailedStartIsLookedAtAgainRightBefore(t *testing.T) {
	world := newPlaceWorld(t)
	first, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	gone := &core.ProcessIncarnation{PID: uint64(os.Getpid()), StartIdentity: first.Incarnation.Start}
	world.exec("UPDATE identity_session_preferences SET stale_at_ms=3 WHERE identity_id='" + placeAnn + "'")
	set := func(columns string) {
		world.exec("UPDATE bindings SET " + columns + " WHERE identity_id='" + placeAnn + "'")
	}
	set(fmt.Sprintf("runtime_state='ended',runtime_pid=%d,runtime_start_identity='%s'", gone.PID, gone.StartIdentity))
	if !stillOver(t.Context(), world.root, placeAnn, gone) {
		t.Fatal("nothing changed, and the member does not start")
	}
	set("runtime_start_identity='another'")
	if stillOver(t.Context(), world.root, placeAnn, gone) {
		t.Fatal("another start took the record since")
	}
	set("runtime_start_identity='" + gone.StartIdentity + "'")
	world.exec("UPDATE identity_session_preferences SET resume_pending_at_ms=5 WHERE identity_id='" + placeAnn + "'")
	if stillOver(t.Context(), world.root, placeAnn, gone) {
		t.Fatal("another start is under way")
	}
}
