CREATE INDEX IF NOT EXISTS receipts_live ON receipts(page,epoch,stream,seq) WHERE payload IS NOT NULL;
CREATE INDEX IF NOT EXISTS receipts_namespace ON receipts(page,epoch,stream,namespace,seq);
CREATE TABLE IF NOT EXISTS page_usage(page TEXT PRIMARY KEY, receipts INTEGER NOT NULL, receipt_bytes INTEGER NOT NULL,
    checkpoint_bytes INTEGER NOT NULL, operations INTEGER NOT NULL, operation_bytes INTEGER NOT NULL,
    FOREIGN KEY(page) REFERENCES pages(page)) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS page_usage_receipt AFTER INSERT ON receipts
    BEGIN UPDATE page_usage SET receipts=receipts+1, receipt_bytes=receipt_bytes+coalesce(length(NEW.payload),0) WHERE page=NEW.page; END;
CREATE TRIGGER IF NOT EXISTS page_usage_receipt_payload AFTER UPDATE OF payload ON receipts
    BEGIN UPDATE page_usage SET receipt_bytes=receipt_bytes+coalesce(length(NEW.payload),0)-coalesce(length(OLD.payload),0) WHERE page=NEW.page; END;
CREATE TRIGGER IF NOT EXISTS page_usage_receipt_removed AFTER DELETE ON receipts
    BEGIN UPDATE page_usage SET receipts=receipts-1, receipt_bytes=receipt_bytes-coalesce(length(OLD.payload),0) WHERE page=OLD.page; END;
CREATE TRIGGER IF NOT EXISTS page_usage_checkpoint AFTER INSERT ON checkpoints
    BEGIN UPDATE page_usage SET checkpoint_bytes=checkpoint_bytes+coalesce(length(NEW.payload),0) WHERE page=NEW.page; END;
CREATE TRIGGER IF NOT EXISTS page_usage_checkpoint_payload AFTER UPDATE OF payload ON checkpoints
    BEGIN UPDATE page_usage SET checkpoint_bytes=checkpoint_bytes+coalesce(length(NEW.payload),0)-coalesce(length(OLD.payload),0) WHERE page=NEW.page; END;
CREATE TRIGGER IF NOT EXISTS page_usage_checkpoint_removed AFTER DELETE ON checkpoints
    BEGIN UPDATE page_usage SET checkpoint_bytes=checkpoint_bytes-coalesce(length(OLD.payload),0) WHERE page=OLD.page; END;
CREATE TRIGGER IF NOT EXISTS page_usage_operation AFTER INSERT ON owner_operations WHEN NEW.publication_kind IS NOT NULL
    BEGIN UPDATE page_usage SET operations=operations+1, operation_bytes=operation_bytes+coalesce(length(NEW.outcome)+length(NEW.digest)
        +length(CAST(NEW.id AS BLOB))+length(CAST(NEW.publication_kind AS BLOB))+length(CAST(NEW.space AS BLOB))+length(CAST(NEW.page AS BLOB))
        +length(CAST(NEW.original_epoch AS BLOB))+length(CAST(NEW.original_stream AS BLOB)),0) WHERE page=NEW.page; END;
CREATE TRIGGER IF NOT EXISTS page_usage_operation_removed AFTER DELETE ON owner_operations WHEN OLD.publication_kind IS NOT NULL
    BEGIN UPDATE page_usage SET operations=operations-1, operation_bytes=operation_bytes-coalesce(length(OLD.outcome)+length(OLD.digest)
        +length(CAST(OLD.id AS BLOB))+length(CAST(OLD.publication_kind AS BLOB))+length(CAST(OLD.space AS BLOB))+length(CAST(OLD.page AS BLOB))
        +length(CAST(OLD.original_epoch AS BLOB))+length(CAST(OLD.original_stream AS BLOB)),0) WHERE page=OLD.page; END;
