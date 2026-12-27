// Only code is shared. Go registers one stateless entry point synchronously.
function program() {
  if (!globalThis.colabTurn) {
    const go = new Go();
    void go.run(new WebAssembly.Instance(module, go.importObject));
  }
  return globalThis.colabTurn;
}

export const pieceSize = 512 << 10;
const files = `
 CREATE TABLE IF NOT EXISTS chunks(object TEXT, part INTEGER, bytes BLOB NOT NULL, PRIMARY KEY(object,part)) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS uploads(id TEXT PRIMARY KEY, digest TEXT, size INTEGER, descriptor TEXT, token TEXT UNIQUE, manifest TEXT) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS publication(seed BLOB NOT NULL, receipt TEXT, expires INTEGER);
`;

export class Bridge {
  constructor(storage) {
    this.storage = storage;
    this.read = this.written = 0;
  }
  rows(q, ...args) {
    const result = this.storage.sql.exec(q, ...args);
    const rows = Array.from(result.raw());
    this.read += result.rowsRead;
    this.written += result.rowsWritten;
    return rows;
  }
  query(q, args) {
    return this.rows(q, ...args).map((row) => row.map(String));
  }
  // The enclosing run owns the transaction. Roll it back even if Go
  // translates the error into a protocol response.
  transaction(fn) {
    const ok = fn();
    if (!ok) this.failed = true;
    return ok;
  }
  piece(page, op, file, data, descriptor) {
    const seed = new Uint8Array(this.rows('SELECT seed FROM publication')[0][0]);
    const result = program()(this, page, op, { seed, file, data, descriptor });
    if (result.status !== 204) throw Error('File piece unavailable');
    return result;
  }
  discard() {
    this.rows('DELETE FROM chunks WHERE object NOT IN (SELECT token FROM uploads)');
  }
  available(page, guest, file) {
    const prior = this.rows('SELECT size,digest FROM uploads WHERE id=?', file)[0];
    if (prior) return { bytes: prior[0], digest: prior[1] };
    const sizes = this.rows('SELECT size FROM uploads').flat();
    const result = program()(this, page, 'room', { guest, sizes: JSON.stringify(sizes) });
    if (result.status !== 204) throw Error('File sizes unavailable');
    return result;
  }
  begin(guest) {
    if (this.retired() || (!guest && !this.staged())) return false;
    this.rows(files);
    const row = this.rows('SELECT receipt FROM publication')[0];
    if (Boolean(row?.[0]) !== guest) return false;
    if (!row)
      this.rows(
        'INSERT INTO publication VALUES(?,NULL,?)',
        crypto.getRandomValues(new Uint8Array(32)),
        Date.now() + 86400000
      );
    this.discard();
    return true;
  }
  digest(id) {
    return this.rows('SELECT digest FROM uploads WHERE id=?', id)[0][0];
  }
  has(name) {
    return !!this.rows("SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?", name).length;
  }
  live() {
    return this.has('page') && !!this.rows('SELECT 1 FROM page').length;
  }
  retired() {
    return this.has('retired') && !!this.rows('SELECT 1 FROM retired').length;
  }
  // Whoever shares notes a page before they send anything of it.
  staged() {
    return this.has('standing') && !this.live() && !!this.rows('SELECT 1 FROM standing').length;
  }
  clear() {
    if (this.has('publication')) {
      this.rows('DELETE FROM chunks');
      this.rows('DELETE FROM uploads');
      this.rows('DELETE FROM publication');
    }
  }
  expire() {
    this.storage.transactionSync(() => {
      if (
        this.has('publication') &&
        this.rows('SELECT 1 FROM publication WHERE receipt IS NULL AND expires<=?', Date.now())
          .length
      )
        this.clear();
    });
  }
  // A page of an earlier build gets the present tables, in one step. That happens
  // once and depends on what the page keeps, so it does not count as this turn's.
  upgrade(page) {
    if (!this.has('page')) return;
    if (this.rows("SELECT 1 FROM sqlite_schema WHERE name='version_person'").length) return;
    const { read, written } = this;
    this.storage.transactionSync(() => {
      if (program()(this, page, 'upgrade', {}).status !== 204) throw Error('Upgrade failed');
    });
    Object.assign(this, { read, written });
  }
  run(page, op, input) {
    this.upgrade(page);
    let result;
    const abort = {};
    try {
      this.storage.transactionSync(() => {
        result = this.perform(page, op, input);
        if (this.credit && (this.written > this.credit.write || this.read > this.credit.read)) {
          result = { status: 429 };
          throw abort;
        }
        if (this.failed || result.status >= 400) throw abort;
      });
    } catch (error) {
      if (
        error !== abort ||
        (this.failed && result.status < 400 && !result.comment && !result.refused)
      )
        throw error;
    }
    return result;
  }
  perform(page, op, input) {
    const call = program();
    const conflict = { status: 409, body: '{"code":"SHARE_EXISTS"}' };
    if (op === 'remove' || op === 'retire') {
      const result = call(this, page, op, input);
      if (result.status !== 204) return result;
      this.storage.kv.delete('sharedBy');
      this.clear();
      return { status: 204 };
    }
    if (op === 'publish') {
      if (this.retired()) return conflict;
      this.rows(files);
      const record = this.rows('SELECT seed,receipt FROM publication')[0];
      if (record?.[1]) return record[1] === input.hash ? { status: 204 } : conflict;
      input.seed = record ? new Uint8Array(record[0]) : crypto.getRandomValues(new Uint8Array(32));
      if (!record) this.rows('INSERT INTO publication VALUES(?,NULL,0)', input.seed);
      // Only complete, committed indexes participate in publication.
      const staged = {};
      for (const [id, digest, raw, size, count] of this.rows(
        'SELECT id,digest,descriptor,size,(SELECT count(*) FROM chunks WHERE object=uploads.token) FROM uploads'
      )) {
        if (count !== 1 + Math.ceil(size / pieceSize))
          return { status: 409, body: '{"code":"SHARE_INCOMPLETE"}' };
        staged[id] = { descriptor: JSON.parse(raw), sha256: digest };
      }
      input.staged = JSON.stringify(staged);
      const result = call(this, page, op, input);
      if (result.status === 204)
        this.rows('UPDATE publication SET receipt=?,expires=NULL', input.hash);
      if (result.status === 204 && result.sharedBy)
        this.storage.kv.put('sharedBy', result.sharedBy);
      return result;
    }
    if (op === 'row') input.sharedBy = this.storage.kv.get('sharedBy') ?? '';
    if (op !== 'stage' && op !== 'upload') return call(this, page, op, input);
    const { file, hash, size, token, parts, name } = input;
    const guest = op === 'upload';
    if (this.live() !== guest || this.retired()) return conflict;
    if (!guest) this.rows('UPDATE publication SET expires=?', Date.now() + 86400000);
    const prior = this.rows('SELECT digest,descriptor FROM uploads WHERE id=?', file)[0];
    if (prior) {
      if (prior[0] !== hash || (guest && JSON.parse(prior[1]).filename !== name)) return conflict;
      return guest
        ? { status: 200, body: JSON.stringify({ id: file, name, bytes: size }) }
        : { status: 204 };
    }
    const sizes = this.rows('SELECT size FROM uploads').flat();
    const room = call(this, page, 'stage', { sizes: JSON.stringify([...sizes, size]), guest });
    if (room.status !== 204) return room;
    // The page lists the logical file length. Keep the actual index descriptor
    // beside its envelope for opening the ordered list of piece descriptors.
    const index = new TextEncoder().encode(JSON.stringify({ file, size, hash, parts }));
    const manifest = this.piece(page, 'seal', file, index);
    const info = JSON.parse(manifest.descriptor);
    info.plaintextBytes = String(size);
    info.mediaType = parts[0].mediaType;
    if (guest) info.filename = name;
    input.descriptor = JSON.stringify(info);
    this.rows('INSERT INTO chunks VALUES(?,-1,?)', token, manifest.data);
    this.rows(
      'INSERT INTO uploads VALUES(?,?,?,?,?,?)',
      file,
      hash,
      size,
      input.descriptor,
      token,
      manifest.descriptor
    );
    return guest ? call(this, page, op, input) : { status: 204 };
  }
}
