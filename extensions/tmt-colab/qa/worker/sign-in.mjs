// Signing in is the only way in, and only for as long as it stands.
// Run as smoke.mjs: WORKERD=... node sign-in.mjs BUNDLE
import { strict as assert } from 'node:assert';
import { randomBytes, randomUUID } from 'node:crypto';
import { once } from 'node:events';
import { mkdtempSync, rmSync } from 'node:fs';
import { get } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, before, test } from 'node:test';
import { setTimeout as wait } from 'node:timers/promises';
import {
  local,
  key,
  access,
  grant,
  host,
  person,
  sha,
  signedIn,
  signIn,
  stage,
  token,
} from './local.mjs';

const owner = key(),
  admin = access(owner),
  dir = mkdtempSync(join(tmpdir(), 'colab-sign-in-'));
const MINUTE = 60000;
let server;
before(async () => {
  server = await local(dir, process.argv[2], owner);
});
after(async () => {
  await server?.stop();
  rmSync(dir, { recursive: true, force: true });
});

async function check(status, path, method = 'GET', headers = {}, body) {
  const r = await server.ask(path, method, headers, body);
  const text = await r.text();
  assert.equal(r.status, status, `${method} ${path} ${r.status} ${text.slice(0, 120)}`);
  return r.headers.get('Content-Type')?.startsWith('application/json') && text
    ? JSON.parse(text)
    : text;
}
const as = (given) => ({ 'X-Trial-Access': given, 'X-Trial-Origin': 'https://' + host });
const by = { sharedBy: 'Robin' };
function content(title, addresses) {
  const block = randomUUID();
  const text = { s: 'Test', marks: [] };
  const blocks = { [block]: { type: 'paragraph', parent: 'root', pos: 'a', props: {}, text } };
  return { block, page: { title, blocks, addresses, files: [] } };
}
async function publish(title = 'Weekly', more = {}) {
  const id = randomUUID(),
    who = signedIn();
  const { block, page } = content(title, [who]);
  const raw = JSON.stringify({ ...page, ...more });
  await stage(server, '/owner/pages/' + id, admin, raw);
  await check(204, '/owner/pages/' + id, 'POST', admin, raw);
  return { id, block, grant: who.id, path: '/owner/pages/' + id, guest: '/api/guest/' + id };
}
const change = (block, number, base = number) => ({
  type: 'page-change',
  change: { number, base, ops: [{ id: block, text: [{ i: 'x' }] }] },
});
const comment = (block, body) => ({
  type: 'comment',
  operation: randomUUID(),
  comment: { block, body },
});

test('whoever is signed in opens a page without a secret', async () => {
  const { id, guest, block } = await publish();
  assert.equal((await check(200, guest)).right, 'edit');
  const tab = await person(server.base, id);
  assert.equal(tab.joined.page.meta.title, 'Weekly');
  tab.send(change(block, 1));
  assert.equal((await tab.next('page-changed')).revision, 2);
  tab.socket.close();
});

test('a secret opens nothing, and a page that has one is not taken', async () => {
  const secret = key(),
    old = randomUUID();
  const refused = content('Old', [grant(secret)]).page;
  await stage(server, '/owner/pages/' + old, admin, JSON.stringify(refused));
  await check(400, '/owner/pages/' + old, 'POST', admin, JSON.stringify(refused));
  await check(401, '/api/guest/' + old, 'GET', access(secret));
  const { path } = await publish();
  await check(400, path + '/addresses', 'POST', admin, JSON.stringify(grant(secret)));
  // Tools wait for their own sign-in.
  const tools = path.replace('/owner/pages/', '/mcp/');
  await check(403, tools, 'POST', access(secret), '{}');
  await check(404, tools, 'POST', { ...access(secret), ...as(token('person')) }, '{}');
});

test('one person is one author on every device, by the name that came with the page', async () => {
  const { id, block } = await publish();
  const phone = await person(server.base, id),
    laptop = await person(server.base, id);
  phone.send(comment(block, 'From the phone'));
  assert.equal((await phone.next('commented')).code, undefined);
  for (const tab of [phone, laptop]) {
    const said = (await tab.next('threads')).threads[0].comments[0];
    assert.deepEqual([said.own, said.deviceName], [true, 'Robin']);
    tab.socket.close();
  }
});

test('nobody signs in as somebody else by saying so', async () => {
  const { id, block } = await publish();
  const tab = await person(server.base, id);
  tab.send({ ...comment(block, 'x'), name: 'Kim' });
  assert.equal(await tab.ended, 1008);
});

test('another person never takes over what somebody else had', async () => {
  const { path, guest } = await publish();
  const other = { ACCESS_PERSON: 'kim@example.com' };
  await check(200, path, 'GET', { ...admin });
  const theirs = {
    'X-Trial-Access': token('person', 60, { email: other.ACCESS_PERSON }),
    'X-Trial-Env': JSON.stringify(other),
  };
  await check(204, path, 'GET', { ...admin, 'X-Trial-Settings': JSON.stringify(other) });
  await check(401, guest, 'GET', theirs);
});

test('another site writes nothing with the cookie of a person', async () => {
  const { id, guest, path } = await publish();
  const data = Buffer.from('x'),
    file = guest + '/files/' + randomUUID();
  const meta = { 'X-Content-SHA256': sha(data), 'X-Colab-Name': 'a.txt' };
  for (const site of ['none', 'null', 'https://other.example', 'http://' + host]) {
    const from = { 'X-Trial-Origin': site };
    await check(403, file, 'PUT', { ...meta, ...from }, data);
    const socket = new WebSocket(server.base.replace('http:', 'ws:') + guest, {
      protocols: 'colab-guest-v1',
      headers: from,
    });
    await once(socket, 'error', { signal: AbortSignal.timeout(5000) });
  }
  assert.deepEqual((await check(200, path, 'GET', admin)).files, []);
  await check(200, file, 'PUT', meta, data);
  // Nothing tells another site what a page holds.
  const read = await server.ask(guest, 'GET', { 'X-Trial-Origin': 'https://other.example' });
  assert.equal(read.headers.get('Access-Control-Allow-Origin'), null);
  assert.ok(id);
});

test('a connection stands for 15 minutes at most, and no longer than its sign-in', async () => {
  const { id, block, path } = await publish();
  const long = await person(server.base, id);
  const [{ until }] = await check(200, path, 'GET', { ...admin, 'X-Trial-Sockets': '1' });
  assert.ok(until <= Date.now() + 15 * MINUTE && until > Date.now() + 14 * MINUTE, String(until));
  const soon = { 'X-Trial-Access': token('person', 2) };
  const [brief, idle] = [await person(server.base, id, soon), await publish()];
  // Nobody says anything on the other page, and its connection ends all the same.
  const alone = await person(server.base, idle.id, { 'X-Trial-Access': token('person', 2) });
  await wait(2100);
  assert.equal(await Promise.race([alone.ended, wait(5000, 'open', { ref: false })]), 1008);
  // It hears nothing more, though it says nothing itself.
  long.send(change(block, 1));
  await long.next('page-changed');
  assert.equal(await brief.ended, 1008);
  long.socket.close();
});

for (const [name, settings] of Object.entries({
  person: { ACCESS_PERSON: 'b@example.com' },
  application: { ACCESS_AUD: 'b'.repeat(64) },
  registration: { REGISTRATION: '8' },
}))
  test('a changed setting ends the connections of a page: ' + name, async () => {
    const { id, block, path } = await publish();
    const tab = await person(server.base, id);
    const change = { ...admin, 'X-Trial-Settings': JSON.stringify(settings) };
    await check(204, path, 'GET', change);
    tab.send(comment(block, 'Late'));
    assert.equal(await tab.ended, 1008);
  });

test('taking a page back ends whoever has it open', async () => {
  const { id, path, guest } = await publish();
  const tab = await person(server.base, id);
  await check(204, path + '/addresses', 'DELETE', admin);
  assert.equal(await tab.ended, 1008);
  await check(401, guest);
});

test('a list shows only what answered, and the Mac hears that it is incomplete', async () => {
  const { pages: before } = await check(200, '/api/pages');
  const shared = [];
  for (const title of ['One', 'Two', 'Three', 'Four']) shared.push(await publish(title, by));
  const mode = (at, value) =>
    check(204, shared[at].path, 'GET', { ...admin, 'X-Trial-Mode': value });
  await mode(1, 'broken');
  await mode(2, 'silent');
  const started = Date.now();
  const { pages } = await check(200, '/api/pages');
  assert.ok(Date.now() - started < 4000);
  assert.equal(pages.length, before.length + 2);
  const row = (at) => pages.find(({ id }) => id === shared[at].id);
  const { at, ...first } = row(0);
  assert.deepEqual(first, { id: shared[0].id, title: 'One', state: 'live', ...by });
  assert.ok(Math.abs(Date.now() - at) < 60000);
  assert.equal(row(1), undefined);
  assert.equal(row(2), undefined);
  assert.equal(row(3).title, 'Four');
  const { pages: all, incomplete } = await check(200, '/owner/pages', 'GET', admin);
  const told = (at) => all.find(({ page }) => page === shared[at].id);
  assert.equal(told(0).title, 'One');
  assert.equal(told(3).addresses.length, 1);
  for (const at of [1, 2]) assert.deepEqual(told(at), { page: shared[at].id });
  assert.equal(incomplete, true);
  await mode(2, 'well');
});

/** A service that has not asked for the keys of the sign-in yet. */
async function cold(t, keysAfter) {
  const own = mkdtempSync(join(tmpdir(), 'colab-sign-in-'));
  const fresh = await local(own, process.argv[2], owner, false, false, keysAfter);
  t.after(async () => {
    await fresh.stop();
    rmSync(own, { recursive: true, force: true });
  });
  return fresh;
}
test('all who come at a cold start wait for the same keys', async (t) => {
  const fresh = await cold(t, 500);
  const all = await Promise.all(Array.from({ length: 40 }, () => fresh.ask('/signed-in')));
  assert.deepEqual([...new Set(all.map(({ status }) => status))], [200]);
});
test('nobody waits for keys that somebody else asked for and left', async (t) => {
  const fresh = await cold(t, 60000);
  const left = fetch(fresh.base + '/signed-in', { signal: AbortSignal.timeout(1000) });
  await assert.rejects(left, { name: 'TimeoutError' });
  assert.equal((await fresh.ask('/signed-in')).status, 200);
});
test('the start of a sign-in is a number', async () => {
  const now = Math.floor(Date.now() / 1000);
  for (const nbf of ['0', String(now), null, false, [now], now + 3600])
    await check(403, '/signed-in', 'GET', { 'X-Trial-Access': token('person', 60, { nbf }) });
  await check(200, '/signed-in', 'GET', { 'X-Trial-Access': token('person', 60, { nbf: now }) });
});

test('the list is for the person alone', async () => {
  for (const who of ['owner', 'agent'])
    await check(403, '/api/pages', 'GET', { 'X-Trial-Access': token(who) });
  await check(403, '/api/pages', 'GET', { 'X-Trial-Access': 'none' });
});

test('only the registered Mac acts as the owner', async () => {
  const { path } = await publish();
  const next = content('Next', [signedIn()]).page;
  for (const number of ['none', '6', '8', '07', '7.0', '-7', '']) {
    const from = { ...admin, 'X-Colab-Registration': number };
    for (const [method, at, body] of [
      ['GET', '/owner/pages'],
      ['GET', path],
      ['DELETE', path + '/addresses'],
      ['POST', '/owner/pages/' + randomUUID(), JSON.stringify(next)],
    ])
      assert.equal((await check(409, at, method, from, body)).code, 'SHARE_REPLACED');
  }
  // A wrong key learns nothing of the number.
  const stranger = { ...access(key()), 'X-Colab-Registration': '6' };
  assert.equal((await check(401, path, 'GET', stranger)).code, 'SHARE_KEY');
  await check(200, path, 'GET', admin);
  await check(503, path, 'GET', { ...admin, 'X-Trial-Bad': 'REGISTRATION' });
});

/** A service of its own, for what changes all of it. */
async function alone(t) {
  const folder = mkdtempSync(join(tmpdir(), 'colab-sign-in-'));
  const shared = server;
  const start = async () => (server = await local(folder, process.argv[2], owner));
  t.after(async () => {
    await server.stop();
    server = shared;
    rmSync(folder, { recursive: true, force: true });
  });
  await start();
  return {
    async restart() {
      await server.stop();
      await start();
    },
  };
}

test('a change for the whole service is done when every page has it', async (t) => {
  await alone(t);
  const pages = [await publish('One'), await publish('Two'), await publish('Three')];
  const tabs = [];
  for (const { id } of pages) tabs.push(await person(server.base, id));
  const next = { REGISTRATION: '8' };
  const now = { 'X-Trial-Env': JSON.stringify(next), 'X-Colab-Registration': '8' };
  const newer = (at, value) =>
    check(204, pages[at].path, 'GET', { ...admin, 'X-Trial-Settings': JSON.stringify(value) });
  await server.ask('/', 'GET', { 'X-Trial-Line': JSON.stringify(next) });
  await newer(0, next);
  await newer(2, next);
  const apply = () => check(200, '/owner/apply', 'POST', { ...admin, ...now }, '{}');
  // The second page still runs with what was there before.
  assert.deepEqual(await apply(), { registration: 8, pending: [pages[1].id] });
  assert.equal(await tabs[0].ended, 1008);
  assert.equal(await tabs[2].ended, 1008);
  await check(503, pages[1].guest, 'GET', now);
  await newer(1, next);
  assert.deepEqual(await apply(), { registration: 8, pending: [] });
  assert.equal(await tabs[1].ended, 1008);
  await check(200, pages[1].guest, 'GET', now);
  // A page never goes back to an earlier number.
  await newer(0, { REGISTRATION: '7' });
  await check(503, pages[0].guest);
  await check(503, pages[0].path, 'GET', admin);
});

const decision = async () => (await check(200, '/owner/pages', 'GET', admin)).decision;
const opens = (after, status = 200) =>
  check(status, '/owner/apply', 'POST', admin, JSON.stringify({ open: true, after }));

test('closing stays closed, however late an earlier opening comes', async (t) => {
  const service = await alone(t);
  const pages = [await publish('One'), await publish('Two')];
  const mode = (value) => check(204, pages[1].path, 'GET', { ...admin, 'X-Trial-Mode': value });
  const arrives = () => check(200, pages[1].path, 'GET', { ...admin, 'X-Trial-Arrive': '1' });
  const arrived = () => check(204, pages[1].path, 'GET', { ...admin, 'X-Trial-Arrive': 'held' });
  const byPerson = () => check(200, '/api/close', 'POST');
  const byMac = () => check(200, '/owner/apply', 'POST', admin, '{"shut":true}');
  const closed = async () => {
    for (const { guest } of pages) assert.equal((await check(503, guest)).code, 'SHARE_CLOSED');
    assert.equal((await check(503, '/api/pages')).code, 'SHARE_CLOSED');
    assert.equal((await check(200, '/owner/pages', 'GET', admin)).publishing, 'closed');
  };
  for (const close of [byPerson, byMac]) {
    // One page does not hear of the opening before the service gave up waiting for it.
    await close();
    let before = await decision();
    await mode('held');
    assert.deepEqual((await opens(before)).pending, [pages[1].id]);
    assert.deepEqual((await close()).pending, []);
    assert.equal(await arrives(), 409);
    await closed();
    // The same opening once more, also after a restart.
    assert.equal((await opens(before, 409)).code, 'SHARE_SUPERSEDED');
    await service.restart();
    assert.equal((await opens(before, 409)).code, 'SHARE_SUPERSEDED');
    await closed();
    // Closed while the opening still waits: it does not say that it is done.
    before = await decision();
    await mode('held');
    const waits = opens(before, 409);
    while ((await decision()) === before) await wait(20);
    assert.deepEqual((await close()).pending, []);
    assert.equal(await arrives(), 409);
    assert.equal((await waits).code, 'SHARE_SUPERSEDED');
    await closed();
    // A restart in the middle of an opening that nothing overtook: it goes on.
    before = await decision();
    await mode('broken');
    assert.deepEqual((await opens(before)).pending, [pages[1].id]);
    await service.restart();
    assert.deepEqual((await opens(before)).pending, []);
    assert.equal(await decision(), before + 1);
    for (const { guest } of pages) await check(200, guest);
    assert.equal((await check(200, '/owner/pages', 'GET', admin)).incomplete, false);
  }
  // The number is from before the pages are asked, so a close meanwhile is later.
  await mode('held-read');
  const reads = decision();
  await arrived();
  assert.deepEqual((await byPerson()).pending, []);
  assert.equal(await arrives(), 200);
  assert.equal((await opens(await reads, 409)).code, 'SHARE_SUPERSEDED');
  await closed();
  // Closed, opened, and closed again while one page is out: the first close does not
  // say that it is done with what the pages answered to it.
  await mode('held');
  const first = check(409, '/owner/apply', 'POST', admin, '{"shut":true}');
  await arrived();
  assert.deepEqual((await opens(await decision())).pending, []);
  await mode('broken');
  assert.deepEqual((await byMac()).pending, [pages[1].id]);
  assert.equal(await arrives(), 409);
  assert.equal((await first).code, 'SHARE_SUPERSEDED');
  await mode('well');
  assert.deepEqual((await byMac()).pending, []);
  await closed();
  // Nothing but the service itself tells a page to open.
  await check(404, pages[0].path + '/apply', 'POST', { ...admin, 'X-Colab-Open': '1' });
});

/** The status that a line of the Mac gets. */
async function macLine(headers) {
  const { hostname, port } = new URL(server.base);
  const upgrade = { Connection: 'Upgrade', Upgrade: 'websocket' };
  const more = { 'Sec-WebSocket-Version': '13', 'Sec-WebSocket-Protocol': 'colab-line-v1' };
  const keyed = { 'Sec-WebSocket-Key': randomBytes(16).toString('base64'), ...more };
  const asked = get({
    hostname,
    port,
    path: '/owner/line',
    headers: { ...headers, ...upgrade, ...keyed },
    signal: AbortSignal.timeout(10000),
  });
  return new Promise((resolve, reject) => {
    asked.on('error', reject);
    asked.on('response', (r) => resolve(r.resume().statusCode));
    asked.on('upgrade', (r, socket) => {
      socket.destroy();
      resolve(r.statusCode);
    });
  });
}

test('what was asked under other settings changes nothing', async (t) => {
  await alone(t);
  const { guest } = await publish('One');
  const next = { REGISTRATION: '8' };
  const now = { ...admin, 'X-Trial-Env': JSON.stringify(next), 'X-Colab-Registration': '8' };
  const line = (value) => server.ask('/', 'GET', { 'X-Trial-Line': JSON.stringify(value) });
  const shut = (status, who) => check(status, '/owner/apply', 'POST', who, '{"shut":true}');
  await shut(503, now); // the index has not heard of it
  await check(200, guest);
  // Nor does it take the Mac's line, or say whether the Mac answers.
  await check(200, '/api/mac');
  await check(503, '/api/mac', 'GET', { 'X-Trial-Env': JSON.stringify(next) });
  assert.equal(await macLine(admin), 101);
  assert.equal(await macLine(now), 503);
  await line(next);
  await shut(503, admin); // and here it is the other way round
  assert.equal(await macLine(admin), 503);
  assert.equal(await macLine(now), 101);
  // A page with other settings than the index gets nothing to spend, and stays.
  const path = '/owner/pages/' + randomUUID();
  await check(503, path + '/stage', 'POST', admin, JSON.stringify({ receipt: sha('x') }));
  await check(503, '/api/close', 'POST');
  await check(200, guest);
  await check(200, '/owner/pages', 'GET', now);
  // The index goes back to no earlier number either.
  await line({ REGISTRATION: '7' });
  await check(503, '/owner/pages', 'GET', admin);
  await shut(503, admin);
});

test('a person closes everything without the Mac, and only the Mac opens it', async (t) => {
  const service = await alone(t);
  const pages = [await publish('One'), await publish('Two')];
  const tab = await person(server.base, pages[0].id);
  const shut = (status, headers) => check(status, '/api/close', 'POST', headers);
  await shut(403, { 'X-Trial-Origin': 'https://elsewhere.example' });
  await shut(403, { 'X-Trial-Origin': 'none' });
  for (const who of ['owner', 'agent', 'none'])
    await shut(403, as(who === 'none' ? who : token(who)));
  await check(200, pages[0].guest);

  const mode = (value) => check(204, pages[1].path, 'GET', { ...admin, 'X-Trial-Mode': value });
  await mode('broken');
  assert.deepEqual(await shut(200), { pending: [pages[1].id] });
  assert.equal(await tab.ended, 1008);
  assert.equal((await check(503, pages[0].guest)).code, 'SHARE_CLOSED');
  assert.equal((await check(503, '/api/pages')).code, 'SHARE_CLOSED');
  await mode('well');
  assert.deepEqual(await shut(200), { pending: [] });
  await service.restart();
  for (const { guest, path } of pages) {
    assert.equal((await check(503, guest)).code, 'SHARE_CLOSED');
    await check(200, path, 'GET', admin); // the Mac can take them home
  }
  assert.equal((await check(200, '/owner/pages', 'GET', admin)).publishing, 'closed');
  const { page } = content('New', [signedIn()]);
  const path = '/owner/pages/' + randomUUID(),
    raw = JSON.stringify(page);
  await stage(server, path, admin, raw);
  assert.equal((await check(503, path, 'POST', admin, raw)).code, 'SHARE_CLOSED');

  const apply = (body) => check(200, '/owner/apply', 'POST', admin, body);
  assert.deepEqual(await apply('{}'), { registration: 7, pending: [] });
  await check(503, pages[0].guest);
  await check(400, '/owner/apply', 'POST', admin, '{"open":true}');
  assert.deepEqual(await opens(await decision()), { registration: 7, pending: [] });
  for (const { guest } of pages) await check(200, guest);
  await check(204, path, 'POST', admin, raw);
});
