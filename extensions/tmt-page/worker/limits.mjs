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
// How long a list waits for one page.
const patience = 3000;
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
/** Asks the index, which answers only under the settings that this was let in by. */
export function index(env, op, init) {
  const workspace = env.INDEX.get(env.INDEX.idFromName('workspace'));
  const h = new Headers(init?.headers);
  h.set('X-Colab-Settings', settings(env));
  return workspace.fetch('https://index.invalid/' + op, { ...init, headers: h });
}
function refuse(status, code) {
  return Response.json({ code }, { status, headers });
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
        : op === 'check' || op === 'row' || op === 'download'
          ? 0
          : op === 'page-change'
            ? 1280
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
    let failed = false;
    await page.ctx.blockConcurrencyWhile(async () => {
      const fields = needs();
      if (!fields) return;
      const res = await index(page.env, 'reserve/' + id + '/' + fields);
      if (res.status === 429) return;
      // Not thrown in here, which would end every connection of the page.
      if (!res.ok) {
        failed = true;
        return;
      }
      const granted = await res.json();
      if (granted.day !== today()) return;
      if (page.credit?.day !== granted.day)
        page.credit = { day: granted.day, requests: 0, read: 0, write: 0 };
      for (const k of Object.keys(batch)) page.credit[k] += granted.amount[k];
    });
    if (failed) throw Error();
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
    // What was asked under other settings, or of a program from before, is not done.
    const { kv } = this.ctx.storage;
    const registration = Number(this.env.REGISTRATION);
    const heard = kv.get('registration') ?? 0;
    if (req.headers.get('X-Colab-Settings') !== settings(this.env) || registration < heard)
      return refuse(503, 'UNAVAILABLE');
    if (registration > heard) kv.put('registration', registration);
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
    const shut = () => kv.get('shut') === true;
    // What holds for the whole service is done when each page has it. A page that did
    // not say so is told by name, and the same can be asked again.
    if (op === 'apply' || op === 'open' || op === 'close') {
      const { number, closes } = this.decide(op, Number(arg)) ?? {};
      if (number === undefined) return refuse(409, 'SHARE_SUPERSEDED');
      const who = { 'X-Colab-Decision': String(number) };
      if (op === 'open') who['X-Colab-Open'] = '1';
      const pending = await this.ask('/owner/pages/', who, (id) => id, closes ? '/shut' : '/apply');
      // Another decision can have come while the pages were asked. Then these answers
      // say nothing about how the service stands now, also when both were to close it.
      if (op !== 'apply' && this.decided().number !== number)
        return refuse(409, 'SHARE_SUPERSEDED');
      if (op === 'open' && !pending.length) kv.delete('shut');
      const told = arg === 'person' ? { pending } : { registration, pending };
      return Response.json(told, { headers });
    }
    if (shut() && (op === 'note' || op === 'home')) return refuse(503, 'SHARE_CLOSED');
    if (op === 'note') {
      if (this.sql.exec('SELECT count(*) AS n FROM pages WHERE id!=?', arg).one().n >= 32)
        return refuse(413, 'CAPACITY');
      this.sql.exec('INSERT OR REPLACE INTO pages VALUES(?,?)', arg, crypto.randomUUID());
      return new Response(null, { status: 204 });
    }
    // For the person a page checks the grant before it tells its title. Without an
    // answer nobody knows whether it is for them.
    if (op === 'home') {
      const who = {};
      for (const name of ['X-Colab-Person', 'X-Colab-Until']) who[name] = req.headers.get(name);
      const pages = await this.ask('/api/guest/', who, () => undefined);
      if (shut()) return refuse(503, 'SHARE_CLOSED');
      return Response.json({ pages }, { headers });
    }
    // From before the pages are asked: a decision that comes meanwhile is a later one.
    const { number: decision } = this.decided();
    const pages = await this.ask('/owner/pages/', {}, (page) => ({ page }));
    const full = !this.fits('', publication);
    const publishing = shut() || this.env.CLOSED === 'true' ? 'closed' : full ? 'daily' : 'open';
    return Response.json(
      {
        version: 1,
        pages,
        incomplete: pages.some(({ addresses }) => !addresses),
        decision,
        limits: { pageBytes: 4 << 20, files: 128, fileBytes: 8 << 20 },
        publishing,
        until: publishing === 'daily' ? new Date(tomorrow()).toISOString() : undefined,
      },
      { headers }
    );
  }
  // Whether the service is open was decided so many times, and the last time it was closed.
  decided() {
    const { kv } = this.ctx.storage;
    return kv.get('decision') ?? { number: 0, closes: kv.get('shut') === true };
  }
  // Counts a decision. One to open names the last one that it knew of, so whatever was
  // decided since stands, however late it comes. Asked again, it is the same decision.
  decide(op, after) {
    const { kv } = this.ctx.storage;
    const now = this.decided();
    if (op === 'apply') return now;
    if (op === 'open' && now.number !== after)
      return now.number === after + 1 && !now.closes ? now : undefined;
    const next = { number: now.number + 1, closes: op === 'close' };
    kv.put('decision', next);
    if (next.closes) kv.put('shut', true);
    return next;
  }
  // Asks every page at once. One that is not there, or not for this person, is left
  // out. For one that does not answer in time stands what alone makes of its ID.
  async ask(path, who, alone, to = '') {
    const all = this.sql.exec('SELECT * FROM pages ORDER BY id').toArray();
    const rows = await Promise.all(
      all.map(async ({ id, generation }) => {
        let timer;
        const late = new Promise((_, reject) => {
          timer = setTimeout(() => reject(Error('late')), patience);
        });
        const told = async () => {
          const page = this.env.PAGE.get(this.env.PAGE.idFromName(id));
          const response = await page.fetch('https://page.invalid' + path + id + to, {
            method: to ? 'POST' : 'GET',
            headers: { ...who, 'X-Colab-List': '1', 'X-Colab-Settings': settings(this.env) },
          });
          if (response.status === 204) return;
          const row = await response.json();
          if (response.ok) return row;
          if (response.status === 404)
            this.sql.exec('DELETE FROM pages WHERE id=? AND generation=?', id, generation);
          return response.status === 404 || response.status === 401 ? undefined : alone(id);
        };
        try {
          return await Promise.race([told(), late]);
        } catch {
          return alone(id);
        } finally {
          clearTimeout(timer);
        }
      })
    );
    return rows.filter(Boolean);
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
