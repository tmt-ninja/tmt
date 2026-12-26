// Signing in is the only way in, and only for as long as it stands.
// Run as smoke.mjs: WORKERD=... node sign-in.mjs BUNDLE
import { strict as assert } from 'node:assert';
import { randomUUID } from 'node:crypto';
import { once } from 'node:events';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, before, test } from 'node:test';
import { setTimeout as wait } from 'node:timers/promises';
import { local, key, access, grant, host, person, sha, signedIn, signIn, stage, token } from './local.mjs';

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
const by = { sharedBy: 'Robin', at: 1766750000000 };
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

test('the list has every page, also when some do not answer', async () => {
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
  assert.equal(pages.length, before.length + 4);
  const row = (at) => pages.find(({ id }) => id === shared[at].id);
  assert.deepEqual(row(0), { id: shared[0].id, title: 'One', state: 'live', ...by });
  assert.deepEqual(row(1), { id: shared[1].id });
  assert.deepEqual(row(2), { id: shared[2].id });
  assert.equal(row(3).title, 'Four');
  // The Mac's own list is no worse.
  assert.equal((await check(200, '/owner/pages', 'GET', admin)).pages.length, pages.length);
  await mode(2, 'well');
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
