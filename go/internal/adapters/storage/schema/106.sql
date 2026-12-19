-- Every provider session this seat's usage ledger has sampled. A session's
-- start credit is given once, the first time the ledger meets that session.
CREATE TABLE consumption_sessions (
  identity_id TEXT NOT NULL REFERENCES identities(id) ON DELETE CASCADE,
  driver TEXT NOT NULL CHECK (length(driver) BETWEEN 1 AND 64),
  session TEXT NOT NULL CHECK (length(session) BETWEEN 1 AND 256),
  PRIMARY KEY (identity_id, driver, session)
) WITHOUT ROWID;

-- The session each seat is on now was already sampled or is being sampled.
INSERT INTO consumption_sessions (identity_id, driver, session)
  SELECT identity_id, driver, session FROM consumption_sources;
