package remotestore

const migrationLedgerDDL = "CREATE TABLE IF NOT EXISTS _migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)"

// remoteMigrations preserves the numbered _migrations ledger of remote.db.
// The historical cloud migrations are retained only for database compatibility.
// short_route_prefix and members also transform data in their migration transaction.
var remoteMigrations = [...]struct {
	name string
	sql  string
}{
	{"machine", `CREATE TABLE machine(
             singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
             machine_id TEXT NOT NULL,
             route_prefix TEXT NOT NULL)`},
	{"grants", `CREATE TABLE grants(
             client_id TEXT PRIMARY KEY,
             public_key BLOB NOT NULL CHECK(length(public_key) = 32),
             kind TEXT NOT NULL CHECK(kind IN ('addon', 'browser', 'cli')),
             origin TEXT NOT NULL,
             name TEXT NOT NULL,
             agents TEXT NOT NULL,
             scopes TEXT NOT NULL,
             mode TEXT NOT NULL CHECK(mode IN ('direct', 'hold')),
             issued_at_ms INTEGER NOT NULL,
             expires_at_ms INTEGER,
             revision INTEGER NOT NULL CHECK(revision > 0),
             disabled INTEGER NOT NULL CHECK(disabled IN (0, 1)));
         -- One live grant per device key; a revoked key may pair again.
         CREATE UNIQUE INDEX grants_live_key ON grants(public_key) WHERE disabled = 0;`},
	{"sessions", `CREATE TABLE sessions(
             client_id TEXT PRIMARY KEY REFERENCES grants(client_id),
             session_id TEXT NOT NULL UNIQUE,
             window_id TEXT NOT NULL,
             grant_revision INTEGER NOT NULL,
             next_client_sequence TEXT NOT NULL,
             next_server_sequence TEXT NOT NULL)`},
	{"journal", `CREATE TABLE streams(client_id TEXT PRIMARY KEY REFERENCES grants(client_id),
            incarnation TEXT NOT NULL, key BLOB NOT NULL, tip INTEGER NOT NULL DEFAULT 0,
            floor INTEGER NOT NULL DEFAULT 0, observed INTEGER NOT NULL DEFAULT 0,
            acknowledged INTEGER NOT NULL DEFAULT 0,last_ms INTEGER NOT NULL DEFAULT 0);
         CREATE TABLE entries(client_id TEXT NOT NULL REFERENCES streams(client_id),
            position INTEGER NOT NULL, envelope BLOB NOT NULL, at_ms INTEGER NOT NULL,
            PRIMARY KEY(client_id,position));
         CREATE TABLE operations(id TEXT PRIMARY KEY, client_id TEXT NOT NULL REFERENCES grants(client_id),
            operation TEXT NOT NULL, digest BLOB NOT NULL, frozen BLOB, phase TEXT NOT NULL,
            receipt TEXT NOT NULL, references_json TEXT NOT NULL DEFAULT '[]', updated_ms INTEGER NOT NULL);
         CREATE INDEX operations_client ON operations(client_id);
         CREATE TABLE budgets(subject TEXT NOT NULL,kind TEXT NOT NULL,started_ms INTEGER NOT NULL,
            used INTEGER NOT NULL,PRIMARY KEY(subject,kind));
         CREATE TABLE audit(position INTEGER PRIMARY KEY,at_ms INTEGER NOT NULL,
            client_id TEXT NOT NULL,envelope_id TEXT NOT NULL,operation TEXT NOT NULL,operation_id TEXT,resources_json TEXT NOT NULL,
            digest BLOB NOT NULL,grant_revision INTEGER NOT NULL,decision TEXT NOT NULL,code TEXT NOT NULL);`},
	{"door_port", `CREATE TABLE door_port(
             singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
             port INTEGER NOT NULL CHECK(port BETWEEN 1 AND 65535))`},
	{"short_route_prefix", ``},
	{"multi_session", `ALTER TABLE sessions RENAME TO single_sessions;
         CREATE TABLE sessions(
             client_id TEXT NOT NULL REFERENCES grants(client_id),
             session_id TEXT PRIMARY KEY,
             window_id TEXT NOT NULL,
             grant_revision INTEGER NOT NULL,
             next_client_sequence TEXT NOT NULL,
             next_server_sequence TEXT NOT NULL,
             ended_reason TEXT, ended_at_ms INTEGER, ended_limit INTEGER);
         INSERT INTO sessions SELECT client_id,session_id,window_id,grant_revision,
             next_client_sequence,next_server_sequence,NULL,NULL,NULL FROM single_sessions;
         DROP TABLE single_sessions;
         CREATE INDEX sessions_client ON sessions(client_id);
         ALTER TABLE operations ADD COLUMN session_id TEXT;
         ALTER TABLE operations ADD COLUMN grant_revision INTEGER;
         UPDATE operations SET grant_revision=(SELECT revision FROM grants WHERE grants.client_id=operations.client_id);`},
	{"management", `CREATE TABLE settings_designation(
        singleton INTEGER PRIMARY KEY CHECK(singleton=1),
        machine_id TEXT NOT NULL, client_id TEXT NOT NULL REFERENCES grants(client_id),
        public_key BLOB NOT NULL CHECK(length(public_key)=32));
     CREATE TABLE management_receipts(
        id TEXT PRIMARY KEY, client_id TEXT NOT NULL REFERENCES grants(client_id),
        operation TEXT NOT NULL, digest BLOB NOT NULL CHECK(length(digest)=32),
        grant_revision INTEGER NOT NULL, adopted_ms INTEGER NOT NULL, deadline_ms INTEGER NOT NULL,
        outcome TEXT NOT NULL);
     CREATE INDEX management_receipts_client ON management_receipts(client_id);`},
	{"device_last_use", `CREATE TABLE device_last_use(
        client_id TEXT PRIMARY KEY REFERENCES grants(client_id),
        used_at_ms INTEGER NOT NULL CHECK(used_at_ms>=0 AND used_at_ms<=9007199254740991));`},
	{"cloud_transport", `CREATE TABLE cloud_transport(
        peer_id TEXT NOT NULL,
        kind TEXT NOT NULL CHECK(kind IN ('inbox','outbox','checkpoint')),
        id TEXT NOT NULL, digest BLOB CHECK(digest IS NULL OR length(digest)=32),
        carrier BLOB NOT NULL, response BLOB, refusal TEXT CHECK(refusal IS NULL OR (length(refusal) BETWEEN 1 AND 64 AND refusal NOT GLOB '*[^A-Z_]*')), created_ms INTEGER NOT NULL CHECK(created_ms BETWEEN 0 AND 9007199254740991),
        attempted INTEGER NOT NULL DEFAULT 0 CHECK(attempted IN (0,1)),
        PRIMARY KEY(peer_id,kind,id)); CREATE INDEX cloud_transport_expiry ON cloud_transport(kind,created_ms);`},
	{"cloud_pairing", `CREATE TABLE cloud_peers(
        project TEXT NOT NULL, client_id TEXT NOT NULL REFERENCES grants(client_id),
        owner TEXT NOT NULL, owner_key BLOB NOT NULL CHECK(length(owner_key)=32),
        generation INTEGER NOT NULL CHECK(generation>0),
        PRIMARY KEY(project,client_id));
     CREATE TABLE cloud_pair_receipts(
        offer TEXT PRIMARY KEY, digest BLOB NOT NULL CHECK(length(digest)=32),
        deadline_ms INTEGER NOT NULL, receipt BLOB NOT NULL, challenge TEXT NOT NULL,
        proof BLOB NOT NULL CHECK(length(proof)=32));
     CREATE TABLE cloud_peer_routes(
        project TEXT NOT NULL, uid TEXT NOT NULL,
        client_id TEXT NOT NULL REFERENCES grants(client_id),
        generation INTEGER NOT NULL CHECK(generation>0),
        revoked INTEGER NOT NULL CHECK(revoked IN(0,1)),
        pending INTEGER NOT NULL CHECK(pending IN(0,1)),
        PRIMARY KEY(project,uid));
     CREATE UNIQUE INDEX cloud_peer_live_route ON cloud_peer_routes(project,client_id) WHERE revoked=0;
     CREATE TABLE cloud_reroute_counters(machine_id TEXT PRIMARY KEY,generation INTEGER NOT NULL CHECK(generation>0));
     CREATE TABLE cloud_owner_projects(project TEXT PRIMARY KEY,config TEXT NOT NULL);
     CREATE TABLE cloud_remotes(name TEXT PRIMARY KEY,owner TEXT NOT NULL UNIQUE,connection TEXT NOT NULL);`},
	{"cloud_final_binding", `ALTER TABLE cloud_transport ADD COLUMN binding TEXT;`},
	{"cloud_pair_tokens", `ALTER TABLE cloud_peers ADD COLUMN reroute_hash BLOB CHECK(reroute_hash IS NULL OR length(reroute_hash)=32);`},
	{"members", `CREATE TABLE members(
        remote_id TEXT NOT NULL, member_id TEXT NOT NULL,
        role TEXT NOT NULL CHECK(role IN ('owner','user')),
        display_name TEXT NOT NULL,
        sending_enabled INTEGER NOT NULL CHECK(sending_enabled IN (0,1)),
        revision INTEGER NOT NULL CHECK(revision BETWEEN 1 AND 9007199254740991),
        created_at_ms INTEGER NOT NULL CHECK(created_at_ms BETWEEN 0 AND 9007199254740991),
        revoked_at_ms INTEGER CHECK(revoked_at_ms BETWEEN 0 AND 9007199254740991),
        PRIMARY KEY(remote_id,member_id));
     CREATE TABLE member_machines(
        remote_id TEXT NOT NULL, client_id TEXT NOT NULL REFERENCES grants(client_id),
        member_id TEXT NOT NULL,
        associated_at_ms INTEGER NOT NULL CHECK(associated_at_ms BETWEEN 0 AND 9007199254740991),
        PRIMARY KEY(remote_id,client_id),
        FOREIGN KEY(remote_id,member_id) REFERENCES members(remote_id,member_id));
     CREATE INDEX member_machines_member ON member_machines(remote_id,member_id);`},
	{"operation_members", `ALTER TABLE operations ADD COLUMN member_id TEXT;
     UPDATE operations SET member_id=(SELECT mm.member_id FROM member_machines mm
       WHERE mm.client_id=operations.client_id AND mm.remote_id=(SELECT machine_id FROM machine WHERE singleton=1));`},
	{"squad_summaries", `ALTER TABLE cloud_transport ADD COLUMN summary_metadata INTEGER NOT NULL DEFAULT 0 CHECK(summary_metadata IN (0,1));
     CREATE TABLE squad_cache(
        client_id TEXT PRIMARY KEY REFERENCES grants(client_id), public_key BLOB NOT NULL,
        grant_revision INTEGER NOT NULL, member_id TEXT, sequence INTEGER NOT NULL,
        summary BLOB, received_ms INTEGER NOT NULL);
     CREATE TABLE squad_publications(
        client_id TEXT PRIMARY KEY REFERENCES grants(client_id), grant_revision INTEGER NOT NULL,
        desired BLOB, fingerprint BLOB, changed_ms INTEGER,
        sent_hash BLOB, sent_ms INTEGER, sent_summary BLOB, sequence INTEGER NOT NULL DEFAULT 0,
        active_id TEXT, active_payload BLOB, active_revision INTEGER, retry_ms INTEGER NOT NULL DEFAULT 0);`},
	{"issued_invitations", `CREATE TABLE issued_invitations(
        remote_id TEXT NOT NULL, offer_id TEXT NOT NULL,
        issued_ms INTEGER NOT NULL CHECK(issued_ms BETWEEN 0 AND 9007199254740991), expires_ms INTEGER NOT NULL CHECK(expires_ms BETWEEN 1 AND 9007199254740991 AND expires_ms>issued_ms),
        state TEXT NOT NULL CHECK(state IN ('open','awaiting-owner','confirmed','refused','cancelled','expired','unconfirmed','interrupted')),
        confirmation_known INTEGER NOT NULL CHECK(confirmation_known IN (0,1)),
        cleanup TEXT NOT NULL CHECK(cleanup IN ('not-requested','acknowledged','unconfirmed')),
        terminal INTEGER NOT NULL CHECK(terminal IN (0,1)), updated_ms INTEGER NOT NULL,
        PRIMARY KEY(remote_id,offer_id));
     CREATE INDEX issued_invitations_page ON issued_invitations(remote_id,issued_ms DESC,offer_id DESC);`},
	{"retire_terminal_command_scope", `UPDATE grants
         SET scopes=substr(replace(' ' || scopes || ' ', ' terminal.command ', ' '),
                           2, max(0, length(scopes) - length(' terminal.command')))
         WHERE instr(' ' || scopes || ' ', ' terminal.command ') > 0;`},
}

// The v1 opener rejects later ledger numbers and uses positional inserts
// into members. Keep optional attributes in a one-to-one extension of that
// row so a rollback can still start and pair loopback devices.
const networkSchema = `
CREATE TABLE IF NOT EXISTS network_binding(singleton INTEGER PRIMARY KEY CHECK(singleton=1),origin TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS network_members(
 remote_id TEXT NOT NULL, member_id TEXT PRIMARY KEY,
 kind TEXT NOT NULL CHECK(kind IN ('person','agent')), owner_member_id TEXT REFERENCES network_members(member_id),
 CHECK((kind='agent')=(owner_member_id IS NOT NULL)),
 FOREIGN KEY(remote_id,member_id) REFERENCES members(remote_id,member_id));
CREATE TABLE IF NOT EXISTS invites(
 invite_id TEXT PRIMARY KEY, member_id TEXT NOT NULL REFERENCES network_members(member_id),
 kind TEXT NOT NULL CHECK(kind IN ('browser','cli')), secret_hash BLOB UNIQUE NOT NULL CHECK(length(secret_hash)=32),
 expires_at_ms INTEGER NOT NULL, used_at_ms INTEGER, created_by TEXT NOT NULL,
 origin TEXT NOT NULL, confirm INTEGER NOT NULL, approved_key BLOB, replace_id TEXT, claimed_id TEXT REFERENCES grants(client_id));
CREATE TABLE IF NOT EXISTS network_managers(
 client_id TEXT PRIMARY KEY REFERENCES grants(client_id), public_key BLOB NOT NULL CHECK(length(public_key)=32), granted_at_ms INTEGER NOT NULL);
`
