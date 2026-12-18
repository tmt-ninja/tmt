
-- colab schema 01
CREATE TABLE IF NOT EXISTS pages(page TEXT PRIMARY KEY, epoch TEXT NOT NULL);
            CREATE TABLE IF NOT EXISTS streams(page TEXT, epoch TEXT, stream TEXT, frozen INTEGER NOT NULL DEFAULT 0,
                PRIMARY KEY(page,epoch,stream), FOREIGN KEY(page) REFERENCES pages(page));
            CREATE TABLE IF NOT EXISTS receipts(page TEXT, epoch TEXT, stream TEXT, seq TEXT, namespace TEXT NOT NULL,
                hash BLOB NOT NULL, digest BLOB NOT NULL, payload BLOB,
                PRIMARY KEY(page,epoch,stream,seq), FOREIGN KEY(page,epoch,stream) REFERENCES streams(page,epoch,stream));
            CREATE TABLE IF NOT EXISTS checkpoints(page TEXT, epoch TEXT, stream TEXT, namespace TEXT, seq TEXT,
                hash BLOB NOT NULL, digest BLOB NOT NULL, head BLOB NOT NULL, payload BLOB, pinned INTEGER NOT NULL DEFAULT 0,
                PRIMARY KEY(page,epoch,stream,namespace,seq), FOREIGN KEY(page,epoch,stream) REFERENCES streams(page,epoch,stream));

-- colab schema 02
CREATE TABLE owner_state(singleton INTEGER PRIMARY KEY CHECK(singleton=1),
        space TEXT NOT NULL, root BLOB NOT NULL, revision TEXT NOT NULL, hash BLOB NOT NULL,
        member_id TEXT NOT NULL, member_sign BLOB NOT NULL, member_enc BLOB NOT NULL);
    CREATE TABLE membership_log(revision TEXT PRIMARY KEY, hash BLOB NOT NULL UNIQUE, envelope BLOB NOT NULL);
    CREATE TABLE recipients(kind TEXT NOT NULL, id TEXT NOT NULL, record BLOB NOT NULL,
        PRIMARY KEY(kind,id));
    CREATE TABLE devices(id TEXT PRIMARY KEY, record BLOB NOT NULL);
    CREATE TABLE epoch_secrets(page TEXT NOT NULL, epoch TEXT NOT NULL, secret BLOB NOT NULL,
        PRIMARY KEY(page,epoch), FOREIGN KEY(page) REFERENCES pages(page));
    CREATE TABLE wraps(page TEXT NOT NULL, epoch TEXT NOT NULL, kind TEXT NOT NULL,
        recipient TEXT NOT NULL, revision TEXT NOT NULL, envelope BLOB NOT NULL,
        PRIMARY KEY(page,epoch,kind,recipient,revision),
        FOREIGN KEY(page,epoch) REFERENCES epoch_secrets(page,epoch));
    CREATE TABLE owner_operations(id TEXT PRIMARY KEY, digest BLOB NOT NULL, outcome BLOB NOT NULL);

-- colab schema 03
CREATE TABLE device_registrations(device_id TEXT PRIMARY KEY, binding BLOB,
        revoked INTEGER NOT NULL CHECK(revoked IN (0,1)), grant_revision TEXT NOT NULL);

-- colab schema 04
CREATE TABLE baselines(page TEXT NOT NULL, epoch TEXT NOT NULL, descriptor BLOB NOT NULL,
        envelope BLOB NOT NULL, PRIMARY KEY(page,epoch),
        FOREIGN KEY(page,epoch) REFERENCES epoch_secrets(page,epoch));

-- colab schema 05
ALTER TABLE pages ADD COLUMN last_update_at_ms INTEGER
        CHECK(last_update_at_ms IS NULL OR
            (typeof(last_update_at_ms)='integer' AND last_update_at_ms>=0 AND last_update_at_ms<=9007199254740991));

-- colab schema 06
ALTER TABLE owner_operations ADD COLUMN publication_kind TEXT;
    ALTER TABLE owner_operations ADD COLUMN space TEXT;
    ALTER TABLE owner_operations ADD COLUMN page TEXT;
    ALTER TABLE owner_operations ADD COLUMN original_epoch TEXT;
    ALTER TABLE owner_operations ADD COLUMN original_stream TEXT
        CHECK((publication_kind IS NULL AND space IS NULL AND page IS NULL
            AND original_epoch IS NULL AND original_stream IS NULL) OR
            (publication_kind IS NOT NULL AND publication_kind='content'
            AND typeof(space)='text' AND typeof(page)='text'
            AND typeof(original_epoch)='text' AND typeof(original_stream)='text'));
    CREATE INDEX owner_operations_page ON owner_operations(page) WHERE publication_kind IS NOT NULL;

-- colab schema 07
CREATE TABLE page_labels(page TEXT NOT NULL, label TEXT NOT NULL,
        PRIMARY KEY(page,label), FOREIGN KEY(page) REFERENCES pages(page)) WITHOUT ROWID;

-- colab schema 08
CREATE TABLE cloud_publications(
        page TEXT NOT NULL, epoch TEXT NOT NULL, stream TEXT NOT NULL,
        binding BLOB NOT NULL CHECK(length(binding)=32), uid TEXT NOT NULL,
        bootstrap_seq TEXT NOT NULL, confirmed_seq TEXT NOT NULL,
        PRIMARY KEY(page,epoch,stream), FOREIGN KEY(page) REFERENCES pages(page));

-- colab schema 09
CREATE TABLE link_admissions(link TEXT PRIMARY KEY, token TEXT NOT NULL) WITHOUT ROWID;

-- colab schema 10
CREATE TABLE link_publications(page TEXT NOT NULL, link TEXT NOT NULL,
        PRIMARY KEY(page,link), FOREIGN KEY(page) REFERENCES pages(page)) WITHOUT ROWID;

-- colab schema 11
CREATE TABLE cloud_page_rows(page TEXT PRIMARY KEY, epoch TEXT NOT NULL,
        expires_at_ms INTEGER NOT NULL CHECK(expires_at_ms>=0),
        FOREIGN KEY(page) REFERENCES pages(page)) WITHOUT ROWID;

-- colab schema 12
CREATE TABLE edit_decisions(page TEXT NOT NULL, epoch TEXT NOT NULL, writer TEXT NOT NULL,
        operation TEXT NOT NULL, state TEXT NOT NULL CHECK(state IN ('applied','conflict','refused')),
        PRIMARY KEY(page,epoch,writer,operation), FOREIGN KEY(page) REFERENCES pages(page)) WITHOUT ROWID;

-- colab schema 13
CREATE TABLE projects(name TEXT PRIMARY KEY) WITHOUT ROWID;
    INSERT INTO projects(name) SELECT DISTINCT label FROM page_labels;
    CREATE TABLE page_projects(page TEXT NOT NULL, project TEXT NOT NULL,
        PRIMARY KEY(page,project), FOREIGN KEY(page) REFERENCES pages(page),
        FOREIGN KEY(project) REFERENCES projects(name)) WITHOUT ROWID;
    INSERT INTO page_projects(page,project) SELECT page,label FROM page_labels;
    DROP TABLE page_labels;

-- colab schema 14
ALTER TABLE checkpoints ADD COLUMN signer TEXT;

-- colab schema 15
ALTER TABLE pages ADD COLUMN last_activity_at_ms INTEGER
        CHECK(last_activity_at_ms IS NULL OR
            (typeof(last_activity_at_ms)='integer' AND last_activity_at_ms>=0 AND last_activity_at_ms<=9007199254740991));

-- colab schema 16
CREATE TABLE page_titles(page TEXT PRIMARY KEY, progress TEXT NOT NULL,
        title TEXT NOT NULL CHECK(length(CAST(title AS BLOB)) BETWEEN 1 AND 512),
        FOREIGN KEY(page) REFERENCES pages(page)) WITHOUT ROWID;

-- colab schema 17
CREATE TABLE page_pins(page TEXT PRIMARY KEY, seq INTEGER NOT NULL,
        FOREIGN KEY(page) REFERENCES pages(page)) WITHOUT ROWID;

-- colab schema 18
CREATE TABLE project_pins(name TEXT PRIMARY KEY, seq INTEGER NOT NULL,
        FOREIGN KEY(name) REFERENCES projects(name)) WITHOUT ROWID;
    CREATE TABLE project_pin_choice(chosen INTEGER PRIMARY KEY CHECK(chosen=1));

-- colab schema 19
ALTER TABLE edit_decisions ADD COLUMN result TEXT;

-- colab schema 20
CREATE TABLE page_auto_cleaned(page TEXT PRIMARY KEY, at_ms INTEGER NOT NULL
        CHECK(typeof(at_ms)='integer' AND at_ms>=0 AND at_ms<=9007199254740991),
        FOREIGN KEY(page) REFERENCES pages(page) ON DELETE CASCADE) WITHOUT ROWID;

-- colab schema 21
CREATE TABLE attachment_unreferenced(page TEXT NOT NULL,
        object TEXT NOT NULL CHECK(length(object)=64 AND object NOT GLOB '*[^0-9a-f]*'),
        payload_bytes INTEGER NOT NULL
            CHECK(typeof(payload_bytes)='integer' AND payload_bytes>=0 AND payload_bytes<=9007199254740991),
        since_ms INTEGER NOT NULL
            CHECK(typeof(since_ms)='integer' AND since_ms>=0 AND since_ms<=9007199254740991),
        PRIMARY KEY(page,object),
        FOREIGN KEY(page) REFERENCES pages(page) ON DELETE CASCADE) WITHOUT ROWID;

-- colab schema 22
SELECT 1;

-- colab schema 23
CREATE TABLE project_meta(name TEXT PRIMARY KEY, prefix TEXT NOT NULL UNIQUE) WITHOUT ROWID;
    CREATE TABLE work_counters(prefix TEXT PRIMARY KEY, next INTEGER NOT NULL CHECK(next>0)) WITHOUT ROWID;
    CREATE TABLE work_numbers(item TEXT PRIMARY KEY, prefix TEXT NOT NULL, n INTEGER NOT NULL,
        UNIQUE(prefix,n)) WITHOUT ROWID;

-- colab schema 24
ALTER TABLE project_meta ADD COLUMN release_tag_prefix TEXT;
    CREATE TABLE work_release_facts(pr TEXT NOT NULL, merge_sha TEXT NOT NULL, tag TEXT NOT NULL, observed_ms INTEGER NOT NULL,
        PRIMARY KEY(pr,merge_sha,tag)) WITHOUT ROWID;
    CREATE TABLE work_release_checks(pr TEXT NOT NULL, merge_sha TEXT NOT NULL, tag TEXT NOT NULL,
        contains INTEGER NOT NULL CHECK(contains IN (0,1)), PRIMARY KEY(pr,merge_sha,tag)) WITHOUT ROWID;
    CREATE TABLE work_status_cache(page TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, value TEXT NOT NULL) WITHOUT ROWID;

-- colab schema 25
CREATE TABLE work_observed(item TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('done','blocked')),
        at_ms INTEGER NOT NULL CHECK(at_ms>=0), PRIMARY KEY(item,kind)) WITHOUT ROWID;

-- colab schema 26
ALTER TABLE project_meta ADD COLUMN order_revision INTEGER NOT NULL DEFAULT 0 CHECK(order_revision >= 0);
    ALTER TABLE project_meta ADD COLUMN order_items TEXT NOT NULL DEFAULT '[]';

-- colab schema 27
ALTER TABLE project_meta ADD COLUMN repository TEXT;
    CREATE TABLE work_title_exclusions(item TEXT NOT NULL, repo TEXT NOT NULL, number INTEGER NOT NULL,
        PRIMARY KEY(item,repo,number)) WITHOUT ROWID;

-- colab schema 28
CREATE TABLE answer_forms(page TEXT NOT NULL, writer TEXT NOT NULL, message TEXT NOT NULL,
        form TEXT, PRIMARY KEY(page,writer,message), FOREIGN KEY(page) REFERENCES pages(page) ON DELETE CASCADE) WITHOUT ROWID;

-- colab schema 29
CREATE TABLE page_deletions(page TEXT PRIMARY KEY, revision INTEGER NOT NULL,
        at_ms INTEGER NOT NULL CHECK(typeof(at_ms)='integer' AND at_ms>=0 AND at_ms<=9007199254740991),
        actor_kind TEXT NOT NULL CHECK(actor_kind IN ('device','cli')), actor TEXT,
        FOREIGN KEY(page) REFERENCES pages(page)) WITHOUT ROWID;

-- colab schema 30
ALTER TABLE pages ADD COLUMN history_reclaimed_at_ms INTEGER;
    CREATE TABLE recovery_operations(id TEXT PRIMARY KEY, at_ms INTEGER NOT NULL,
        digest BLOB NOT NULL CHECK(length(digest)=32), outcome BLOB NOT NULL) WITHOUT ROWID;
    CREATE INDEX recovery_operations_age ON recovery_operations(at_ms,id);

-- colab schema 31
CREATE TABLE page_views(page TEXT PRIMARY KEY, sealed BLOB NOT NULL, FOREIGN KEY(page) REFERENCES pages(page));
    CREATE TRIGGER page_views_receipt AFTER UPDATE OF payload ON receipts WHEN NEW.payload IS NULL
        BEGIN DELETE FROM page_views WHERE page=NEW.page; END;
    CREATE TRIGGER page_views_checkpoint AFTER UPDATE OF payload ON checkpoints WHEN NEW.payload IS NULL
        BEGIN DELETE FROM page_views WHERE page=NEW.page; END;
    CREATE TRIGGER page_views_epoch AFTER UPDATE OF epoch ON pages
        BEGIN DELETE FROM page_views WHERE page=NEW.page; END;
    CREATE TRIGGER page_views_deletion AFTER INSERT ON page_deletions
        BEGIN DELETE FROM page_views WHERE page=NEW.page; END;
