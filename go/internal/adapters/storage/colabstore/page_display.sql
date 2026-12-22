CREATE TABLE IF NOT EXISTS page_displays(page TEXT PRIMARY KEY, sealed BLOB NOT NULL, FOREIGN KEY(page) REFERENCES pages(page));
CREATE TRIGGER IF NOT EXISTS page_displays_receipt AFTER UPDATE OF payload ON receipts WHEN NEW.payload IS NULL
    BEGIN DELETE FROM page_displays WHERE page=NEW.page; END;
CREATE TRIGGER IF NOT EXISTS page_displays_checkpoint AFTER UPDATE OF payload ON checkpoints WHEN NEW.payload IS NULL
    BEGIN DELETE FROM page_displays WHERE page=NEW.page; END;
CREATE TRIGGER IF NOT EXISTS page_displays_epoch AFTER UPDATE OF epoch ON pages
    BEGIN DELETE FROM page_displays WHERE page=NEW.page; END;
CREATE TRIGGER IF NOT EXISTS page_displays_deletion AFTER INSERT ON page_deletions
    BEGIN DELETE FROM page_displays WHERE page=NEW.page; END;
