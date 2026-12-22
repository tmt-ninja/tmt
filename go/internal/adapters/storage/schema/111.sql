-- The user's own evaluator commands, and the evaluator a new check job takes
-- when it names none. Built-in evaluators come from the drivers and are not stored.
CREATE TABLE evaluators (
 name TEXT PRIMARY KEY CHECK (length(CAST(name AS BLOB)) BETWEEN 1 AND 32),
 argv TEXT NOT NULL CHECK (json_valid(argv) AND json_type(argv)='array' AND json_array_length(argv) BETWEEN 1 AND 32
  AND length(CAST(argv AS BLOB)) <= 65536)
) WITHOUT ROWID;
CREATE TABLE evaluator_default (
 id INTEGER PRIMARY KEY CHECK (id=1),
 name TEXT NOT NULL CHECK (length(CAST(name AS BLOB)) BETWEEN 1 AND 32),
 model TEXT CHECK (model IS NULL OR length(CAST(model AS BLOB)) BETWEEN 1 AND 100),
 effort TEXT CHECK (effort IS NULL OR effort IN ('low','medium','high'))
);
