import { Mac } from './mac.mjs';
import { settings } from './access.mjs';
// The index grants bounded batches. A sleeping page keeps its unspent
// balance. Remove the checkpoint before spending so a crash cannot replay it.
const day = 86400000;
const today = () => Math.floor(Date.now() / day);
const tomorrow = () => (today() + 1) * day;
const batch = { requests: 64, read: 50000, write: 512 };
const cap = { requests: 30000, read: 3000000, write: 60000 };
// Only indexed pages have a protected share. Batches already issued
// to a page count toward its share, even when it goes to sleep.
const share = { requests: 512, read: 50000, write: 1536 };
// What publishing a page of any size may take, in whole batches.
const publication = { ...share, write: 5 * batch.write };
const headers = { 'Cache-Control': 'no-store', 'X-Content-Type-Options': 'nosniff' };
export function daily() {
  return Response.json(
    { code: 'SHARE_DAILY_LIMIT' },
    {
      status: 429,
      headers: { ...headers, 'Retry-After': String(Math.ceil((tomorrow() - Date.now()) / 1000)) },
    }
  );
}
export function index(env, op, init) {
  const workspace = env.INDEX.get(env.INDEX.idFromName('workspace'));
  return workspace.fetch('https://index.invalid/' + op, init);
}
// Allow two checkpoint writes even for reads. Publishing can touch every
// block. Charge a stream for all its pulls up front.
export async function allowance(page, id, op, length = 0) {
  page.credit ??= page.ctx.storage.kv.get('balance');
  const minimum = {
    requests: op === 'publish' ? share.requests : 1,
    read: 18000,
    write:
      2 +
      (op === 'publish'
        ? length <= 40000
          ? share.write - 2
          : 2304
        : op === 'check' || op === 'download'
          ? 0
          : op === 'page-change'
            ? 1024
            : 64),
  };
  function needs() {
    const a = page.credit?.day === today() ? page.credit : { requests: 0, read: 0, write: 0 };
    const fields = [];
    for (const k of Object.keys(batch)) {
      const count = Math.ceil((minimum[k] - a[k]) / batch[k]);
      if (count > 0) fields.push(k + '-' + count);
    }
    return fields.join(',');
  }
  if (needs()) {
    await page.ctx.blockConcurrencyWhile(async () => {
      const fields = needs();
      if (!fields) return;
      const res = await index(page.env, 'reserve/' + id + '/' + fields);
      if (res.status === 429) return;
      if (!res.ok) throw Error();
      const granted = await res.json();
      if (granted.day !== today()) return;
      if (page.credit?.day !== granted.day)
        page.credit = { day: granted.day, requests: 0, read: 0, write: 0 };
      for (const k of Object.keys(batch)) page.credit[k] += granted.amount[k];
    });
  }
  if (needs()) return false;
  if (!page.spending) page.ctx.storage.kv.delete('balance');
  page.spending++;
  page.credit.requests--;
  page.credit.write -= 2;
  page.credit.read--;
  if (op === 'download') page.credit.read -= 64;
  return true;
}

export class Index {
  constructor(ctx, env) {
    this.ctx = ctx;
    this.env = env;
    this.mac = new Mac(this);
    this.sql = ctx.storage.sql;
    this.sql.exec(
      'CREATE TABLE IF NOT EXISTS pages(id TEXT PRIMARY KEY,generation TEXT) WITHOUT ROWID; CREATE TABLE IF NOT EXISTS budget(day INTEGER PRIMARY KEY,requests INTEGER,read INTEGER,write INTEGER)'
    );
    this.sql.exec(
      'CREATE TABLE IF NOT EXISTS grants(id TEXT PRIMARY KEY, day INTEGER, requests INTEGER, read INTEGER, write INTEGER) WITHOUT ROWID'
    );
  }
  fits(id, amount) {
    const used = this.sql.exec('SELECT * FROM budget WHERE day=?', today()).toArray()[0] ?? {
      requests: 0,
      read: 0,
      write: 0,
    };
    const others = this.sql
      .exec(
        'SELECT requests,read,write FROM pages p LEFT JOIN grants g ON p.id=g.id AND g.day=? WHERE p.id!=?',
        today(),
        id
      )
      .toArray();
    return Object.keys(batch).every((k) => {
      let held = 0;
      for (const other of others) held += Math.max(0, share[k] - (other[k] ?? 0));
      return used[k] + held + amount[k] <= cap[k];
    });
  }
  async fetch(req) {
    const [, op, arg, fields] = new URL(req.url).pathname.split('/');
    if (op === 'line') return this.mac.open(req);
    if (op === 'mac') return this.mac.ask();
    const day = today();
    if (op === 'reserve') {
      const amount = { requests: 0, read: 0, write: 0 };
      for (const pair of fields.split(',')) {
        const [key, n] = pair.split('-');
        if (!Object.hasOwn(amount, key) || !/^[1-9][0-9]{0,2}$/.test(n)) return daily();
        amount[key] = Number(n) * batch[key];
      }
      if (!this.fits(arg, amount)) return daily();
      this.sql.exec(
        'INSERT INTO budget VALUES(?,?,?,?) ON CONFLICT(day) DO UPDATE SET requests=requests+excluded.requests,read=read+excluded.read,write=write+excluded.write',
        day,
        amount.requests,
        amount.read,
        amount.write
      );
      this.sql.exec(
        'INSERT INTO grants VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET day=excluded.day,requests=excluded.requests+iif(day=excluded.day,requests,0),read=excluded.read+iif(day=excluded.day,read,0),write=excluded.write+iif(day=excluded.day,write,0)',
        arg,
        day,
        amount.requests,
        amount.read,
        amount.write
      );
      if (this.sql.exec('DELETE FROM budget WHERE day<? RETURNING day', day).toArray().length)
        this.sql.exec('DELETE FROM grants WHERE day<?', day);
      return Response.json({ day, amount });
    }
    if (op === 'note') {
      if (this.sql.exec('SELECT count(*) AS n FROM pages WHERE id!=?', arg).one().n >= 32)
        return Response.json({ code: 'CAPACITY' }, { status: 413, headers });
      this.sql.exec('INSERT OR REPLACE INTO pages VALUES(?,?)', arg, crypto.randomUUID());
      return new Response(null, { status: 204 });
    }
    const pages = [];
    for (const { id, generation } of this.sql.exec('SELECT * FROM pages ORDER BY id').toArray()) {
      const page = this.env.PAGE.get(this.env.PAGE.idFromName(id));
      const response = await page.fetch('https://page.invalid/owner/pages/' + id, {
        headers: { 'X-Colab-List': '1', 'X-Colab-Settings': settings(this.env) },
      });
      if (response.status === 404) {
        this.sql.exec('DELETE FROM pages WHERE id=? AND generation=?', id, generation);
        continue;
      }
      if (!response.ok) return Response.json({ code: 'UNAVAILABLE' }, { status: 503, headers });
      pages.push(await response.json());
    }
    const full = !this.fits('', publication);
    const publishing = this.env.CLOSED === 'true' ? 'closed' : full ? 'daily' : 'open';
    return Response.json(
      {
        version: 1,
        pages,
        limits: { pageBytes: 4 << 20, files: 128, fileBytes: 8 << 20 },
        publishing,
        until: publishing === 'daily' ? new Date(tomorrow()).toISOString() : undefined,
      },
      { headers }
    );
  }
  webSocketMessage(ws, body) {
    this.mac.message(ws, body);
  }
  webSocketClose(ws) {
    this.mac.closed(ws);
  }
  webSocketError(ws) {
    this.mac.closed(ws);
  }
}
