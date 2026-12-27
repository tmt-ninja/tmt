import { entered, guarded, personHash, settings } from './access.mjs';
import { upload, download } from './files.mjs';
import { Bridge } from './bridge.mjs';
import { Index, allowance, daily, index } from './limits.mjs';
import {
  sockets,
  stands,
  send,
  close,
  sweep,
  authenticate,
  message as handleSocket,
} from './tabs.mjs';
export { Index };

const uuid = /^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/;
// build.sh supplies policy and rendererPolicy from the native app.
const MiB = 1 << 20;
const encoder = new TextEncoder();
function configured(env) {
  const label = '[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?';
  return (
    typeof env.HOST === 'string' &&
    new RegExp('^(?:' + label + '\\.){2,}' + label + '$').test(env.HOST) &&
    typeof env.OWNER_SHA256 === 'string' &&
    /^[a-f0-9]{64}$/.test(env.OWNER_SHA256) &&
    /^[1-9][0-9]{0,15}$/.test(env.REGISTRATION) &&
    Number.isSafeInteger(Number(env.REGISTRATION)) &&
    (env.CLOSED === 'true' || env.CLOSED === 'false') &&
    guarded(env)
  );
}
function headers(type) {
  return {
    'Content-Type': type,
    'Cache-Control': 'no-store',
    'X-Content-Type-Options': 'nosniff',
    'Referrer-Policy': 'no-referrer',
    'Content-Security-Policy': policy,
  };
}
function refuse(status, code) {
  return Response.json({ code }, { status, headers: headers('application/json') });
}
function bearer(req) {
  return /^Bearer ([^ ,]{1,256})$/.exec(req.headers.get('Authorization'))?.[1] ?? '';
}
async function hash(bytes) {
  return new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)).toHex();
}
async function owner(req, env) {
  const key = bearer(req);
  if (!key || !/^[0-9a-f]{64}$/.test(env.OWNER_SHA256)) return false;
  const digest = await hash(encoder.encode(key));
  return crypto.subtle.timingSafeEqual(encoder.encode(digest), encoder.encode(env.OWNER_SHA256));
}
function route(path, method) {
  const [, first, second, id, what, last, ...extra] = path.split('/');
  if (extra.length) return;
  if (path === '/owner/line' && method === 'GET') return { op: 'line' };
  if (path === '/api/mac' && method === 'GET') return { op: 'mac' };
  if (path === '/api/pages' && method === 'GET') return { op: 'home' };
  if (path === '/api/close' && method === 'POST') return { op: 'close' };
  if (path === '/owner/apply' && method === 'POST') return { op: 'settle' };
  if (first === 'owner' && second === 'pages') {
    if (id === undefined && method === 'GET') return { op: 'pages' };
    if (!uuid.test(id)) return;
    if (what === undefined)
      return { id, op: { GET: 'read', POST: 'publish', DELETE: 'remove' }[method] };
    if (last === undefined && what === 'state' && method === 'GET') return { id, op: 'state' };
    if (last === undefined && what === 'stage' && method === 'POST') return { id, op: 'begin' };
    if (last === undefined && what === 'stage' && method === 'DELETE') return { id, op: 'retire' };
    if (last === undefined && what === 'freeze' && method === 'POST') return { id, op: 'freeze' };
    if (last === undefined && (what === 'apply' || what === 'shut') && method === 'POST')
      return { id, op: what };
    if (what === 'files' && uuid.test(last))
      return { id, file: last, op: { GET: 'file', PUT: 'stage' }[method] };
    if (what === 'addresses') {
      if (method === 'DELETE' && (last === undefined || uuid.test(last)))
        return { id, op: 'end', address: last ?? '' };
      if (method === 'POST' && last === undefined) return { id, op: 'add' };
    }
  }
  if (first === 'api' && second === 'guest' && uuid.test(id)) {
    if (what === undefined && method === 'GET') return { id, op: 'check' };
    if (what === 'files' && uuid.test(last) && method === 'GET')
      return { id, op: 'download', file: last };
    if (what === 'files' && uuid.test(last) && method === 'PUT')
      return { id, file: last, op: 'upload' };
  }
}
async function app(env, url) {
  const entry = url.pathname === '/' || uuid.test(url.pathname.slice(1));
  if (!entry && !/^\/(assets\/[\w.-]+|(?:mockup-)?renderer\.html)$/.test(url.pathname))
    return refuse(404, 'NOT_FOUND');
  const asset = await env.ASSETS.fetch(
    new URL(entry ? '/index.html' : url.pathname, url.origin).href
  );
  if (!asset.ok) return refuse(404, 'NOT_FOUND');
  const body = entry
    ? (await asset.text()).replace(
        '</head>',
        '<meta name="tmt-colab-guest" content="person"></head>'
      )
    : asset.body;
  const h = headers(asset.headers.get('Content-Type') ?? 'application/octet-stream');
  if (url.pathname === '/renderer.html' || url.pathname === '/mockup-renderer.html')
    h['Content-Security-Policy'] = rendererPolicy;
  return new Response(body, { headers: h });
}
// Where a person signs in again beside an open page.
const signedIn =
  '<!doctype html><html lang="en"><meta charset="utf-8"><title>Signed in · tmt</title>' +
  '<p>You are signed in. Close this tab and go back to the page.</p></html>';
const recovery = new Set(
  'pages state freeze read file remove retire end list settle apply shut'.split(' ')
);
async function request(req, env) {
  if (!configured(env)) return refuse(503, 'UNAVAILABLE');
  const guest = await entered(req, env);
  if (!guest) return refuse(403, 'SIGN_IN');
  const url = new URL(req.url),
    origin = req.headers.get('Origin');
  if (
    url.origin !== 'https://' + env.HOST ||
    req.headers.get('Host') !== env.HOST ||
    url.search ||
    url.hash
  )
    return refuse(400, 'INVALID');
  const isOwner = url.pathname.startsWith('/owner/');
  // A browser sends its sign-in along for any site. So whatever changes something,
  // and a socket, has to say that it comes from here.
  const reads = req.method === 'GET' && !req.headers.has('Upgrade');
  if (isOwner ? origin !== null : origin !== url.origin && !(origin === null && reads))
    return refuse(403, 'INVALID');
  if (!isOwner && env.CLOSED === 'true') return refuse(503, 'SHARE_CLOSED');
  if (guest.who !== (isOwner ? 'owner' : 'person')) return refuse(403, 'SIGN_IN');
  if (url.pathname === '/signed-in' && req.method === 'GET')
    return new Response(signedIn, { headers: headers('text/html; charset=utf-8') });
  if (!isOwner || !(await owner(req, env))) {
    if (
      !(await env.GATE.limit({ key: req.headers.get('CF-Connecting-IP') ?? 'anonymous' })).success
    )
      return refuse(429, 'BUSY');
    if (isOwner) return refuse(401, 'SHARE_KEY');
  }
  // Another Mac has taken over since, or this one has not heard of it.
  if (isOwner && req.headers.get('X-Colab-Registration') !== env.REGISTRATION)
    return refuse(409, 'SHARE_REPLACED');
  const r = route(url.pathname, req.method);
  // Only the index tells a page what holds for the whole service.
  if (r?.op === 'apply' || r?.op === 'shut') return refuse(404, 'NOT_FOUND');
  if (!r?.op) return !isOwner && req.method === 'GET' ? app(env, url) : refuse(404, 'NOT_FOUND');
  if (!recovery.has(r.op) && env.CLOSED === 'true') return refuse(503, 'SHARE_CLOSED');
  if (r.op === 'pages' || r.op === 'mac') return index(env, r.op);
  if (r.op === 'close') return index(env, 'close/person');
  if (r.op === 'settle') {
    let said;
    try {
      said = JSON.parse(new TextDecoder().decode(await body(req, 256, () => {})));
    } catch {
      return refuse(400, 'INVALID');
    }
    if (said?.shut === true) return index(env, 'close');
    if (said?.open !== true) return index(env, 'apply');
    if (!Number.isSafeInteger(said.after) || said.after < 0) return refuse(400, 'INVALID');
    return index(env, 'open/' + said.after);
  }
  if (r.op === 'home') {
    const h = { 'X-Colab-Person': await personHash(env), 'X-Colab-Until': String(guest.until) };
    return index(env, 'home', { headers: h });
  }
  if (r.op === 'line') {
    const h = new Headers({ 'X-Colab-Until': String(guest.until) });
    for (const name of ['Upgrade', 'Sec-WebSocket-Protocol'])
      if (req.headers.has(name)) h.set(name, req.headers.get(name));
    return index(env, 'line', { headers: h });
  }
  const h = new Headers(req.headers);
  h.delete('Authorization');
  h.delete('X-Colab-List');
  h.delete('Cf-Access-Jwt-Assertion');
  h.delete('Cookie');
  h.set('X-Colab-Until', String(guest.until));
  h.set('X-Colab-Settings', settings(env));
  h.delete('X-Colab-Person');
  if (!isOwner) h.set('X-Colab-Person', await personHash(env));
  return env.PAGE.get(env.PAGE.idFromName(r.id)).fetch(new Request(req, { headers: h }));
}
export default {
  async fetch(req, env) {
    try {
      return await request(req, env);
    } catch {
      return refuse(503, 'UNAVAILABLE');
    }
  },
};

async function body(req, max, recheck) {
  if (Number(req.headers.get('Content-Length')) > max) throw refuse(413, 'CAPACITY');
  if (!req.body) throw refuse(400, 'INVALID');
  const expected = Number(req.headers.get('Content-Length'));
  const data = new Uint8Array(expected > 0 ? expected : max);
  const reader = req.body.getReader({ mode: 'byob' });
  let length = 0;
  const timer = setTimeout(() => reader.cancel().catch(() => {}), 30000);
  const until = Date.now() + 30000;
  try {
    for (;;) {
      const { value, done } = await reader.readAtLeast(65536, new Uint8Array(65536));
      recheck();
      if (Date.now() >= until) throw refuse(408, 'INVALID');
      if (done) break;
      if (length + value.length > data.length) {
        void reader.cancel();
        throw refuse(413, 'CAPACITY');
      }
      data.set(value, length);
      length += value.length;
      value.buffer.transfer(0);
    }
  } finally {
    clearTimeout(timer);
  }
  return data.subarray(0, length);
}
async function input(req, r, recheck) {
  const arg = { ...r, person: req.headers.get('X-Colab-Person') ?? '' };
  switch (r.op) {
    case 'add':
    case 'begin':
    case 'publish': {
      const bytes = await body(req, r.op === 'publish' ? 5 * MiB : 4096, recheck);
      if (r.op === 'publish') arg.hash = await hash(bytes);
      try {
        arg.body = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
      } catch {
        throw refuse(400, 'INVALID');
      } finally {
        bytes.buffer.transfer(0);
      }
      break;
    }
  }
  return arg;
}
function response(result) {
  const { status, body, threads } = result;

  const text =
    threads && body && !result.address ? body.slice(0, -1) + ',"threads":' + threads + '}' : body;
  return new Response(status === 204 ? null : text, {
    status,
    headers: headers('application/json'),
  });
}

export class Page {
  constructor(ctx, env) {
    this.ctx = ctx;
    this.env = env;
    this.busy = new Map();
    this.generation = 0;
    this.spending = 0;
    this.suspended();
  }
  suspended() {
    if (!configured(this.env) || this.closed || this.older) {
      close(this.ctx);
      return true;
    }
    return false;
  }
  // By the settings, or by the person, whom only the Mac can undo.
  get closed() {
    return this.env.CLOSED === 'true' || this.ctx.storage.kv.get('shut') === true;
  }
  // The highest registration that this page has heard of. With an earlier one this
  // is a program from before, which must not serve any more.
  get older() {
    return Number(this.env.REGISTRATION) < (this.ctx.storage.kv.get('registration') ?? 0);
  }
  // Takes over what holds for the whole service, and ends what came in before. What was
  // decided before the last thing that it heard comes too late.
  apply(op, open, decision) {
    const { kv } = this.ctx.storage;
    if (!(decision >= (kv.get('decision') ?? 0))) return refuse(409, 'SHARE_SUPERSEDED');
    kv.put('decision', decision);
    kv.put('registration', Number(this.env.REGISTRATION));
    if (op === 'shut') kv.put('shut', true);
    else if (open) kv.delete('shut');
    if (!this.suspended()) close(this.ctx, undefined, settings(this.env));
    return new Response(null, { status: 204 });
  }
  // Bound a live page independently of the edge IP gate. Only validated
  // address IDs enter the per-minute counters.
  admit(address) {
    const minute = Math.floor(Date.now() / 60000);
    if (this.minute !== minute) {
      this.minute = minute;
      this.count = 0;
      this.hits = new Map();
    }

    const n = (this.hits.get(address) ?? 0) + 1;
    if (n > 180 || this.count >= 600) return false;
    this.hits.set(address, n);
    this.count++;
    return true;
  }
  async fetch(req) {
    this.suspended();
    if (!configured(this.env)) return refuse(503, 'UNAVAILABLE');
    const r = route(new URL(req.url).pathname, req.method);
    if (!r?.op || !this.ctx.id.equals(this.env.PAGE.idFromName(r.id)))
      return refuse(404, 'NOT_FOUND');
    if (req.headers.get('X-Colab-List') === '1')
      r.op = { read: 'list', check: 'row' }[r.op] ?? r.op;
    if (this.closed && !recovery.has(r.op)) return refuse(503, 'SHARE_CLOSED');
    const db = new Bridge(this.ctx.storage);
    const guest = ['check', 'row', 'download', 'upload'].includes(r.op);
    const person = req.headers.get('X-Colab-Person') ?? '';
    const entry = {
      person,
      settings: req.headers.get('X-Colab-Settings'),
      until: Number(req.headers.get('X-Colab-Until')),
    };
    // One of the two has newer settings than the other.
    if (this.older || entry.settings !== settings(this.env)) return refuse(503, 'UNAVAILABLE');
    if (r.op === 'apply' || r.op === 'shut')
      return this.apply(
        r.op,
        req.headers.get('X-Colab-Open') === '1',
        Number(req.headers.get('X-Colab-Decision') ?? NaN)
      );
    const ws = r.op === 'check' && req.headers.get('Upgrade') === 'websocket';
    if (ws) {
      if (
        req.headers.get('Origin') !== 'https://' + this.env.HOST ||
        req.headers.get('Sec-WebSocket-Protocol') !== 'colab-guest-v1'
      )
        return refuse(403, 'INVALID');
      return await sockets(this, db, r.id, entry);
    }
    if (guest && !db.live()) return refuse(401, 'SHARE_ENDED');
    let key = recovery.has(r.op) ? 'recovery' : 'owner';
    if (guest) {
      const check = authenticate(db, r.id, person);
      if (!check) return refuse(401, 'SHARE_ENDED');
      if (!check.edit && r.op === 'upload') return refuse(403, 'SHARE_VIEW_ONLY');
      key = check.address;
      if (!this.admit(key)) return refuse(429, 'BUSY');
    }
    const n = this.busy.get(key) ?? 0;
    if (n >= 3 || (guest && this.busy.size >= 12)) return refuse(503, 'BUSY');
    let spending = false;
    const large = r.op === 'publish';
    if (large && this.reading) return refuse(503, 'BUSY');
    if (large) this.reading = true;
    this.busy.set(key, n + 1);
    try {
      const generation = this.generation;
      // Runs again in the same step as whatever is stored or handed out.
      const recheck = () => {
        if (this.older || entry.settings !== settings(this.env)) throw refuse(503, 'UNAVAILABLE');
        if (this.closed && !recovery.has(r.op)) throw refuse(503, 'SHARE_CLOSED');
        if (guest && !(entry.until > Date.now())) throw refuse(403, 'SIGN_IN');
        if (guest && !stands(db, key)) throw refuse(401, 'SHARE_ENDED');
      };
      const arg = await input(req, r, recheck);
      arg.recheck = recheck;
      recheck();
      if (!recovery.has(r.op)) {
        spending = await allowance(this, r.id, r.op, arg.body?.length);
        if (!spending) return daily();
      }
      if (r.op === 'upload' || r.op === 'stage') return await upload(this, db, r, req, arg, refuse);
      if (r.op === 'publish') {
        if (this.uploading) return refuse(503, 'BUSY');
        return await this.ctx.blockConcurrencyWhile(async () => {
          if (generation !== this.generation) return refuse(409, 'SHARE_EXISTS');
          const noted = await index(this.env, 'note/' + r.id);
          if (!noted.ok) return noted;
          if (!db.live()) await this.scheduleCleanup();
          db.expire();
          return this.finish(db, r, arg);
        });
      }
      return this.finish(db, r, arg);
    } catch (error) {
      return error instanceof Response ? error : refuse(503, 'UNAVAILABLE');
    } finally {
      if (large) this.reading = false;
      const left = this.busy.get(key) - 1;
      if (left) this.busy.set(key, left);
      else this.busy.delete(key);
      if (spending) this.charge(db);
    }
  }
  finish(db, r, arg) {
    arg.recheck();
    if (!recovery.has(r.op)) db.credit = this.credit;
    const result = db.run(r.id, r.op, arg);
    if (result.status === 429) return daily();
    if (result.status === 204 && r.op === 'publish')
      this.ctx.storage.kv.put('registration', Number(this.env.REGISTRATION));
    const gone = result.status === 204 && (r.op === 'remove' || r.op === 'retire');
    if (gone) {
      this.generation++;
      if (db.retired()) this.ctx.storage.kv.delete('balance');
    }
    if (gone || (result.status === 204 && r.op === 'end')) close(this.ctx, r.address);
    if (result.change || result.commented) send(this, db, r.id, result);
    if (result.object) return download(db, r, result, headers, arg.recheck);
    return response(result);
  }
  charge(db) {
    const idle = --this.spending === 0;
    const keep = idle && db.live();
    this.credit.read -= db.read;
    this.credit.write -= db.written;
    if (keep) this.ctx.storage.kv.put('balance', this.credit);
  }
  // The one alarm serves the daily cleanup and the ends of the connections.
  async wake(at) {
    const storage = this.ctx.storage;
    const next = await storage.getAlarm();
    if (next === null || next > at) await storage.setAlarm(at);
  }
  async scheduleCleanup() {
    // An earlier alarm will read the committed expiry and reschedule if needed.
    await this.wake(Date.now() + 86400000);
  }
  // The page keeps more earlier versions than it aims at, so the cleanup starts now.
  async tidy(result) {
    if (!result.over) return;
    this.ctx.storage.kv.delete('cleanup');
    await this.wake(Date.now());
  }
  async alarm(info) {
    const { kv } = this.ctx.storage;
    const now = Date.now();
    this.suspended();
    const due = [];
    const next = sweep(this.ctx);
    if (next) due.push(next);
    const cleanup = kv.get('cleanup') ?? 0;
    const db = new Bridge(this.ctx.storage);
    if (db.live()) {
      if (cleanup <= now) {
        // One bounded step. What it leaves is due at once, also after a restart.
        let after = now;
        try {
          if (!this.uploading) db.discard();
          const id = db.rows('SELECT id FROM page')[0][0];
          const result = db.run(id, 'expire', {});
          if (result.status !== 204) throw Error('Expiry failed');
          if (!result.more) after = now + 86400000;
        } catch (error) {
          // The runtime tries again a few times, and then nobody would.
          if ((info?.retryCount ?? 0) < 5) throw error;
          after = now + 3600000;
        }
        kv.put('cleanup', after);
      }
      due.push(kv.get('cleanup'));
    } else {
      kv.delete('cleanup');
      db.expire();
      if (db.has('publication')) {
        const at = db.rows('SELECT expires FROM publication WHERE receipt IS NULL')[0];
        if (at) due.push(at[0]);
      }
    }
    if (due.length) await this.wake(Math.min(...due));
  }
  webSocketMessage(ws, message) {
    if (this.suspended()) return;
    return handleSocket(this, ws, message);
  }
  webSocketClose(ws) {
    if (!this.suspended()) ws.close();
  }
  webSocketError(ws) {
    if (!this.suspended()) ws.close(1011);
  }
}
