
-- The provider session whose start was admitted and whose identity text has not
-- reached the agent yet. Only provider hooks read it, so it advances no cursor.
ALTER TABLE bindings ADD COLUMN start_text_owed TEXT
 CHECK (start_text_owed IS NULL OR length(CAST(start_text_owed AS BLOB)) BETWEEN 1 AND 1024);
