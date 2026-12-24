-- The options that a person gave when a member was started with one tool. No
-- options text means that they are not known. agreed names the missing ones that
-- a person agreed to start without.
CREATE TABLE identity_start_options (
 identity_id TEXT NOT NULL REFERENCES identities(id) ON DELETE CASCADE,
 driver TEXT NOT NULL CHECK (length(driver) BETWEEN 1 AND 64),
 options TEXT CHECK (options IS NULL OR length(CAST(options AS BLOB)) BETWEEN 2 AND 16384),
 agreed TEXT CHECK (agreed IS NULL OR length(agreed) BETWEEN 1 AND 64),
 PRIMARY KEY (identity_id, driver),
 CHECK (options IS NOT NULL OR agreed IS NOT NULL)
);
CREATE TRIGGER identity_start_options_advances_change_cursor_on_insert AFTER INSERT ON identity_start_options
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER identity_start_options_advances_change_cursor_on_update AFTER UPDATE ON identity_start_options
WHEN OLD.options IS NOT NEW.options OR OLD.agreed IS NOT NEW.agreed
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER identity_start_options_advances_change_cursor_on_delete AFTER DELETE ON identity_start_options
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
