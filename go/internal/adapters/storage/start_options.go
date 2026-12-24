package storage

import (
	"database/sql"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func (r bindingRows) ReadStartOptions(identity core.IdentityID, driver core.DriverName) (core.StartOptionsRecord, error) {
	var record core.StartOptionsRecord
	var document, agreed sql.NullString
	err := r.one("SELECT CAST(options AS TEXT), agreed FROM identity_start_options WHERE identity_id=? AND driver=?", identity, driver).
		Scan(&document, &agreed)
	if errors.Is(err, sql.ErrNoRows) {
		return record, nil
	}
	if err != nil {
		return record, err
	}
	record.Agreed = agreed.String
	record.Options = core.ReadStartOptions(document.String)
	return record, nil
}

// RecordStartOptions replaces the record. An agreement stays only while the
// options that it names are still the missing ones, which its reader compares.
func (r bindingRows) RecordStartOptions(identity core.IdentityID, driver core.DriverName, options core.StartOptions) error {
	if !validResumeToken(string(driver)) {
		return errors.New("invalid start options")
	}
	document, err := options.Document()
	if err != nil {
		return err
	}
	_, err = r.exec(`INSERT INTO identity_start_options (identity_id, driver, options) VALUES (?, ?, ?)
		ON CONFLICT (identity_id, driver) DO UPDATE SET options=excluded.options`, identity, driver, document)
	return err
}

func (r bindingRows) AgreeStartOptions(identity core.IdentityID, driver core.DriverName, missing string) error {
	if missing == "" || len(missing) > 64 || !validResumeToken(string(driver)) {
		return errors.New("invalid start options agreement")
	}
	_, err := r.exec(`INSERT INTO identity_start_options (identity_id, driver, agreed) VALUES (?, ?, ?)
		ON CONFLICT (identity_id, driver) DO UPDATE SET agreed=excluded.agreed`, identity, driver, missing)
	return err
}
