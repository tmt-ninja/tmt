package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// OweStartText belongs to the write that admits a start: until its hook has the
// identity text ready, the session observed on this process is owed that text.
// A start that is only staged for a launch leaves the binding on its previous
// process, whose session keeps what it has.
func (r bindingRows) OweStartText(id core.BindingID, runtime core.ProcessIncarnation) error {
	_, err := r.exec(`UPDATE bindings SET start_text_owed=observed_provider_session_id
		WHERE id=? AND runtime_pid=? AND runtime_start_identity=?`, id, runtime.PID, runtime.StartIdentity)
	return err
}

// owedStartText is the session of a start that reported before its launch was
// admitted. Its hook found no admitted session to render for, so the admission
// owes the text.
func (stored storedLaunchIntent) owedStartText() *string {
	if stored.status != "pending" || stored.transition != nil && *stored.transition == launchTransitionEnded {
		return nil
	}
	return stored.session
}

// SettleStartText clears what the binding owes and reports whether that was the
// text of this session, which the binding still observes. Its caller prints the
// text only afterwards, so a text is never sent twice. A late text also records
// why it is late, unless its launch already has a reason.
func (s *Storage) SettleStartText(ctx context.Context, binding core.Binding, driver core.DriverName, session string, late bool) (bool, error) {
	var owed bool
	err := s.transact(ctx, false, func(r records) error {
		err := r.one(`SELECT start_text_owed IS ?2 AND observed_provider_session_id IS ?2 FROM bindings WHERE id=?1`,
			binding.ID, session).Scan(&owed)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := r.exec("UPDATE bindings SET start_text_owed=NULL WHERE id=? AND start_text_owed IS NOT NULL", binding.ID); err != nil {
			return err
		}
		owner := binding.Session.LaunchOwner
		if !owed || !late || owner == nil {
			return nil
		}
		_, err = r.exec(`UPDATE launch_observations SET step='context',reason='budget_timeout'
			WHERE binding_id=? AND owner_pid=? AND owner_start=? AND driver=? AND status='admitted'
				AND step IS NULL AND reason IS NULL AND detail IS NULL`, binding.ID, owner.PID, owner.StartIdentity, driver)
		return err
	})
	return owed && err == nil, err
}
