// The index grants bounded batches. A sleeping page keeps its unspent
// balance. Remove the checkpoint before spending so a crash cannot replay it.
const day = 86400000;
const today = () => Math.floor(Date.now() / day);
const tomorrow = () => (today() + 1) * day;
const batch = { requests: 64, read: 50000, write: 512 };
const cap = { requests: 30000, read: 3000000, write: 60000 };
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
export function index(env, op) {
  return env.INDEX.get(env.INDEX.idFromName('workspace')).fetch('https://index.invalid/' + op);
}
// Allow two checkpoint writes even for reads. Publishing can touch every
// block. Charge a stream for all its pulls up front.
export async function allowance(page, op) {
  page.credit ??= page.ctx.storage.kv.get('balance');
  const minimum = {
    requests: 1,
    read: 18000,
    write:
      2 +
      (op === 'publish'
        ? 2304
        : op === 'check' || op === 'download'
          ? 0
          : op === 'mcp' || op === 'page-change'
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
      const res = await index(page.env, 'reserve/' + fields);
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
    this.env = env;
    this.sql = ctx.storage.sql;
    this.sql.exec(
      'CREATE TABLE IF NOT EXISTS pages(id TEXT PRIMARY KEY,generation TEXT) WITHOUT ROWID; CREATE TABLE IF NOT EXISTS budget(day INTEGER PRIMARY KEY,requests INTEGER,read INTEGER,write INTEGER)'
    );
  }
  async fetch(req) {
    const [, op, arg] = new URL(req.url).pathname.split('/');
    const day = today();
    const used = this.sql.exec('SELECT * FROM budget WHERE day=?', day).toArray()[0] ?? {
      requests: 0,
      read: 0,
      write: 0,
    };
    if (op === 'reserve') {
      const amount = { requests: 0, read: 0, write: 0 };
      for (const pair of arg.split(',')) {
        const [key, n] = pair.split('-');
        if (!Object.hasOwn(amount, key) || !/^[1-9][0-9]{0,2}$/.test(n)) return daily();
        amount[key] = Number(n) * batch[key];
        used[key] += amount[key];
      }
      if (Object.keys(batch).some((k) => used[k] > cap[k])) return daily();
      this.sql.exec(
        'INSERT OR REPLACE INTO budget VALUES(?,?,?,?)',
        day,
        used.requests,
        used.read,
        used.write
      );
      this.sql.exec('DELETE FROM budget WHERE day<?', day);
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
        headers: { 'X-Colab-List': '1' },
      });
      if (response.status === 404) {
        this.sql.exec('DELETE FROM pages WHERE id=? AND generation=?', id, generation);
        continue;
      }
      if (!response.ok) return Response.json({ code: 'UNAVAILABLE' }, { status: 503, headers });
      pages.push(await response.json());
    }
    const full = Object.keys(batch).some(
      (k) => used[k] + batch[k] * (k === 'write' ? 5 : 1) > cap[k]
    );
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
}
