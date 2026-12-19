CREATE TABLE IF NOT EXISTS page_views(page TEXT PRIMARY KEY, sealed BLOB NOT NULL, FOREIGN KEY(page) REFERENCES pages(page));
CREATE TRIGGER IF NOT EXISTS page_views_receipt AFTER UPDATE OF payload ON receipts WHEN NEW.payload IS NULL
    BEGIN DELETE FROM page_views WHERE page=NEW.page; END;
CREATE TRIGGER IF NOT EXISTS page_views_checkpoint AFTER UPDATE OF payload ON checkpoints WHEN NEW.payload IS NULL
    BEGIN DELETE FROM page_views WHERE page=NEW.page; END;
CREATE TRIGGER IF NOT EXISTS page_views_epoch AFTER UPDATE OF epoch ON pages
    BEGIN DELETE FROM page_views WHERE page=NEW.page; END;
CREATE TRIGGER IF NOT EXISTS page_views_deletion AFTER INSERT ON page_deletions
    BEGIN DELETE FROM page_views WHERE page=NEW.page; END;
