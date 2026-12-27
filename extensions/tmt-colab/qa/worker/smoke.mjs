import { strict as assert } from 'node:assert';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { once } from 'node:events';
import { randomUUID } from 'node:crypto';
import { local, key, access, sha, signedIn, signIn, slow, person, token, stage } from './local.mjs';

const dir = mkdtempSync(join(tmpdir(), 'colab-object-'));
const owner = key(),
  id = randomUUID(),
  file = randomUUID();
const admin = access(owner),
  path = '/owner/pages/' + id,
  guest = '/api/guest/' + id;
const address = signedIn();
const data = Buffer.from('synthetic file');
const meta = { ...admin, 'X-Content-SHA256': sha(data) };
const block = randomUUID();
const page = {
  title: 'Test',
  blocks: {
    [block]: {
      type: 'paragraph',
      parent: 'root',
      pos: 'a',
      props: {},
      text: { s: 'Test', marks: [] },
    },
    [randomUUID()]: {
      type: 'image',
      parent: 'root',
      pos: 'm',
      props: { images: [{ src: 'colab-attachment:' + file }] },
    },
  },
  addresses: [address],
  files: [{ id: file, name: 'test.txt', bytes: data.length, sha256: sha(data) }],
};
let server;
async function start(closed = false, full = false) {
  if (server) await server.stop();
  server = await local(dir, process.argv[2], owner, closed, full);
}
async function check(status, ...args) {
  const r = await server.ask(...args);
  const text = await r.text();
  assert.equal(
    r.status,
    status,
    args[1] + ' ' + args[0] + ' ' + r.status + ' ' + text.slice(0, 120)
  );
  if (text && r.headers.get('Content-Type')?.startsWith('application/json'))
    return JSON.parse(text);
  return text;
}
async function retire(path) {
  await check(200, path + '/freeze', 'POST', admin);
  await check(204, path, 'DELETE', admin);
}
try {
  await start();
  await check(400, path, 'GET', { ...admin, 'X-Trial-URL': 'version-trial.local.workers.dev' });
  await check(400, path, 'GET', { ...admin, 'X-Trial-Host': 'foreign.invalid' });
  for (const name of ['HOST', 'OWNER_SHA256', 'REGISTRATION', ...Object.keys(signIn)])
    await check(503, '/' + id, 'GET', { 'X-Trial-Bad': name });
  for (const n of [1, 2, 32]) {
    const budget = (status, op) => check(status, '/' + op, 'GET', { 'X-Trial-Index': String(n) });
    for (let i = 0; i < n; i++) await budget(204, 'note/' + i);
    // Use every whole batch except the shares of the other pages.
    const writes = 117 - 3 * (n - 1),
      reads = 60 - (n - 1),
      requests = 468 - 8 * (n - 1);
    const spent = await budget(
      200,
      'reserve/0/write-' + writes + ',read-' + reads + ',requests-' + requests
    );
    assert.equal(spent.amount.write, writes * 512);
    for (const key of ['write', 'read', 'requests']) await budget(429, 'reserve/0/' + key + '-1');
    await budget(429, 'reserve/new/write-3');
    for (let i = 1; i < n; i++) await budget(200, 'reserve/' + i + '/write-3,read-1,requests-8');
  }
  // The list says 'open' only while there is room for a page of any size.
  const room = (status, op) => check(status, '/' + op, 'GET', { 'X-Trial-Index': 'room' });
  await room(200, 'reserve/' + id + '/write-112');
  assert.equal((await room(200, 'pages')).publishing, 'open');
  await room(200, 'reserve/' + id + '/write-1');
  assert.equal((await room(200, 'pages')).publishing, 'daily');
  await room(429, 'reserve/new/write-5');
  assert.deepEqual(await check(200, path, 'GET', { ...admin, 'X-Trial-Admission': '1' }), [
    180,
    true,
  ]);
  // Nothing is answered without the right sign-in: no page, file, route or key.
  const as = (given) => ({ 'X-Trial-Access': given });
  for (const place of ['/', '/' + id, '/renderer.html', '/signed-in', path, guest])
    for (const given of [
      'none',
      'x.y.z',
      token('person', -1),
      token('person', 60, { email: 'b@example.com' }),
    ]) {
      const { code } = await check(403, place, 'GET', { ...admin, ...as(given) });
      assert.equal(code, 'SIGN_IN');
    }
  // Each token opens its own part and no other, with the right key too.
  for (const [who, place, method] of [
    ['agent', path, 'GET'],
    ['person', path, 'GET'],
    ['owner', guest, 'GET'],
    ['agent', guest, 'GET'],
    ['owner', '/' + id, 'GET'],
    ['agent', '/' + id, 'GET'],
  ])
    await check(403, place, method, { ...admin, ...as(token(who)) });
  assert.match(await check(200, '/signed-in'), /You are signed in/);
  // What stands there first lets the same ones through, and has nothing for them.
  const door = { 'X-Trial-Door': 'yes' };
  assert.equal((await check(403, '/' + id, 'GET', door)).code, 'SHARE_DOOR');
  assert.equal((await check(403, '/' + id, 'GET', { ...door, ...as('none') })).code, 'SIGN_IN');
  const through = new WebSocket(server.base.replace('http:', 'ws:') + '/owner/pages', {
    headers: door,
  });
  const [{ data: said }] = await once(through, 'message', { signal: AbortSignal.timeout(5000) });
  assert.equal(said, 'owner trial');
  const app = await server.ask('/' + id);
  assert.equal(app.status, 200);
  assert.equal(app.headers.get('cache-control'), 'no-store');
  assert.match(await app.text(), /<meta name="tmt-colab-guest" content="person"><\/head>/);
  assert.match(app.headers.get('Content-Security-Policy'), /frame-ancestors 'none'/);
  for (const name of ['renderer.html', 'mockup-renderer.html']) {
    const frame = await server.ask('/' + name);
    assert.equal(await frame.text(), name);
    assert.match(frame.headers.get('Content-Security-Policy'), /sandbox allow-scripts$/);
  }
  await check(403, path, 'GET', { ...admin, 'X-Trial-Origin': 'https://trial.local.workers.dev' });
  await check(403, guest, 'GET', { 'X-Trial-Origin': 'https://foreign.invalid' });
  await check(404, '/index.html');
  await check(401, path);
  await check(401, guest);
  assert.deepEqual((await check(200, '/owner/pages', 'GET', admin)).pages, []);
  await check(409, path, 'POST', admin, JSON.stringify(page));
  await check(409, path + '/files/' + file, 'PUT', meta, data);
  // Whoever shares notes the page first. Then its files and this request are taken.
  await stage(server, path, admin, JSON.stringify(page));
  await check(409, path, 'POST', admin, JSON.stringify(page));
  assert.deepEqual((await check(200, '/owner/pages', 'GET', admin)).pages, []);
  await check(
    413,
    path,
    'POST',
    admin,
    JSON.stringify({ ...page, blocks: { [block]: 'z'.repeat(4 << 20) } })
  );
  await check(401, guest);
  for (const room of ['count', 'size', 'stream']) {
    const temp = '/owner/pages/' + randomUUID();
    await stage(server, temp, admin, 'room');
    await check(204, temp + '/files/' + file, 'PUT', meta, data);
    const payload = Buffer.alloc(room === 'stream' ? 527361 : 4096);
    const result = await check(
      200,
      temp + '/files/' + randomUUID(),
      'PUT',
      { ...admin, 'X-Trial-Room': room, 'X-Content-SHA256': sha(payload) },
      payload
    );
    assert.deepEqual(
      result,
      { status: 409, reads: room === 'stream' ? 2 : 0, peak: room === 'stream' ? 3 : 0, chunks: 2 },
      room
    );
    if (room === 'count') await check(204, temp + '/files/' + file, 'PUT', meta, data);
    await check(204, temp, 'DELETE', admin);
  }
  await check(400, path + '/files/' + file, 'PUT', admin, data);
  await check(
    400,
    path + '/files/' + file,
    'PUT',
    { ...meta, 'X-Content-SHA256': '0'.repeat(64) },
    data
  );
  await check(204, path + '/files/' + file, 'PUT', meta, data);
  const expiry = (mode) => check(200, path, 'GET', { ...admin, 'X-Trial-Expire': mode });
  const at = await expiry('arm');
  const attempt = path + '/files/' + randomUUID();
  await check(503, attempt, 'PUT', { ...meta, 'X-Trial-End': 'interrupt' }, Buffer.alloc(524289));
  assert.equal(await expiry('time'), at);
  await check(400, attempt, 'PUT', meta, Buffer.from('other'));
  assert.equal(await expiry('time'), at);
  const wrong = JSON.stringify({ ...page, files: [{ ...page.files[0], sha256: sha('other') }] });
  await check(409, path, 'POST', admin, wrong);
  const elsewhere = '/owner/pages/' + randomUUID();
  await stage(server, elsewhere, admin, wrong);
  await check(204, elsewhere + '/files/' + file, 'PUT', meta, data);
  assert.equal((await check(409, elsewhere, 'POST', admin, wrong)).code, 'SHARE_INCOMPLETE');
  await check(204, elsewhere, 'DELETE', admin);
  assert.equal(await expiry('time'), at);
  assert.deepEqual(await expiry('wait'), { chunks: 0 });
  await check(409, path, 'POST', admin, JSON.stringify(page));
  await check(204, path + '/files/' + file, 'PUT', meta, data);
  await check(401, guest);
  await start();
  await check(204, path + '/files/' + file, 'PUT', meta, data);
  await check(204, path, 'POST', admin, JSON.stringify(page));
  await check(204, path, 'POST', admin, JSON.stringify(page));
  await check(409, path + '/files/' + file, 'PUT', meta, data);
  assert.equal((await check(200, guest)).right, 'edit');
  assert.equal(await check(200, guest + '/files/' + file), data.toString());
  assert.deepEqual((await check(200, path, 'GET', admin)).files, page.files);
  assert.equal((await check(200, '/owner/pages', 'GET', admin)).pages[0].page, id);
  // A page that is not there takes no connection, and nothing is stored for it.
  const empty = randomUUID();
  const socket = new WebSocket(
    server.base.replace('http:', 'ws:') + '/api/guest/' + empty,
    'colab-guest-v1'
  );
  await once(socket, 'error', { signal: AbortSignal.timeout(5000) });
  assert.deepEqual(
    await check(200, '/owner/pages/' + empty, 'GET', { ...admin, 'X-Trial-Schema': '1' }),
    { tables: [], balance: null, alarm: null }
  );
  const bytes = Buffer.alloc(524289, 3);
  const newFile = randomUUID(),
    url = guest + '/files/' + newFile;
  const make = async (edit = true) => {
    const at = randomUUID(),
      its = '/owner/pages/' + at,
      a = signedIn(edit);
    const raw = JSON.stringify({ ...page, addresses: [a] });
    await stage(server, its, admin, raw);
    await check(204, its + '/files/' + file, 'PUT', meta, data);
    await check(204, its, 'POST', admin, raw);
    return { path: its, guest: '/api/guest/' + at, end: its + '/addresses/' + a.id };
  };
  const uploadHeaders = { 'X-Content-SHA256': sha(bytes), 'X-Colab-Name': 'guest.txt' };
  const during = await make();
  await check(
    401,
    during.guest + '/files/' + newFile,
    'PUT',
    { ...uploadHeaders, 'X-Trial-End': during.end },
    bytes
  );
  const reading = await make();
  await check(410, reading.guest + '/files/' + file, 'GET', { 'X-Trial-End': reading.end });
  const view = await make(false);
  assert.equal((await check(200, view.guest)).right, 'view');
  await check(403, view.guest + '/files/' + newFile, 'PUT', uploadHeaders, bytes);
  await check(204, view.end, 'DELETE', admin);
  for (const gone of [during, reading, view]) await retire(gone.path);
  // A connection ends with the sign-in that opened it.
  const brief = await person(server.base, id, as(token('person', 2)));
  await new Promise((resolve) => setTimeout(resolve, 2100));
  brief.send({
    type: 'comment',
    operation: randomUUID(),
    comment: { block, body: 'Late' },
  });
  assert.equal(await brief.ended, 1008);
  const one = await person(server.base, id);
  const two = await person(server.base, id);
  assert.equal(one.joined.revision, 1);
  one.send({
    type: 'page-change',
    change: { number: 1, base: 1, ops: [{ id: block, text: [{ i: 'x' }] }] },
  });
  assert.equal((await one.next('page-changed')).revision, 2);
  assert.equal((await two.next('page-changed')).revision, 2);
  one.send({
    type: 'comment',
    operation: randomUUID(),
    comment: { block, body: 'Reply' },
  });
  assert.equal((await one.next('commented')).code, undefined);
  assert.equal((await one.next('threads')).threads[0].comments[0].own, true);
  assert.equal((await two.next('threads')).threads[0].comments[0].own, true);
  await check(204, path, 'POST', admin, JSON.stringify(page));
  const home = await check(200, path, 'GET', admin);
  assert.equal(home.blocks[block].text.s, 'xTest');
  assert.equal(home.threads[0].comments[0].body, 'Reply');
  const uploaded = await check(200, url, 'PUT', uploadHeaders, bytes);
  assert.equal(uploaded.bytes, bytes.length);
  assert.deepEqual(await check(200, url, 'PUT', uploadHeaders, bytes), uploaded);
  await check(404, url);
  assert.equal(
    sha(
      new Uint8Array(
        await (await server.ask(path + '/files/' + newFile, 'GET', admin)).arrayBuffer()
      )
    ),
    sha(bytes)
  );
  await check(409, path, 'DELETE', admin);
  await check(204, path, 'GET', { ...admin, 'X-Trial-Wake': 'closed' });
  one.send({
    type: 'comment',
    operation: randomUUID(),
    comment: { block, body: 'Too late' },
  });
  assert.deepEqual(
    await Promise.race([
      Promise.all([one.ended, two.ended]),
      new Promise((_, reject) => setTimeout(() => reject(Error('wake timeout')), 3000).unref()),
    ]),
    [1008, 1008]
  );
  // A restart must not make this page reserve the same batch twice.
  await start(false, 'allocated');
  assert.equal((await check(200, '/owner/pages', 'GET', admin)).publishing, 'daily');
  assert.equal((await check(200, guest)).right, 'edit');
  await start(false, true);
  const listing = await check(200, '/owner/pages', 'GET', admin);
  assert.equal(listing.publishing, 'daily');
  assert.ok(Date.parse(listing.until) > Date.now());
  const exhausted = await server.ask(guest);
  assert.equal(exhausted.status, 429);
  assert.equal((await exhausted.json()).code, 'SHARE_DAILY_LIMIT');
  assert.ok(Number(exhausted.headers.get('Retry-After')) > 0);
  await check(429, path, 'POST', admin, JSON.stringify(page));
  await check(429, path + '/files/' + file, 'PUT', meta, data);
  assert.equal((await check(200, path, 'GET', admin)).threads.length, 1);
  assert.equal(await check(200, path + '/files/' + file, 'GET', admin), data.toString());
  // A new UTC day resumes the stored page and preserves revocations.
  await start(false, 'tomorrow');
  assert.equal((await check(200, '/owner/pages', 'GET', admin)).publishing, 'open');
  const reopened = await person(server.base, id);
  assert.equal(reopened.joined.page.blocks[block].text.s, 'xTest');
  assert.equal((await check(200, path, 'GET', admin)).threads[0].comments[0].body, 'Reply');
  assert.equal(await check(200, guest + '/files/' + file), data.toString());
  reopened.socket.close();
  await start(false, 'partial');
  assert.deepEqual((await check(200, '/owner/pages', 'GET', admin)).pages, [{ page: id }]);
  assert.equal((await check(200, path, 'GET', admin)).blocks[block].text.s, 'xTest');
  assert.equal(await check(200, path + '/files/' + file, 'GET', admin), data.toString());
  await check(204, path + '/addresses/' + address.id, 'DELETE', admin);
  await start(true);
  await check(503, guest);
  assert.equal((await check(200, path, 'GET', admin)).meta.title, 'Test');
  await start(false, 'partial');
  assert.deepEqual((await check(200, '/owner/pages', 'GET', admin)).pages, [{ page: id }]);
  await check(204, path + '/addresses', 'DELETE', admin);
  await retire(path);
  await start();
  await check(409, path, 'POST', admin, JSON.stringify(page));
  assert.deepEqual((await check(200, '/owner/pages', 'GET', admin)).pages, []);
  // An end is answered after the last write (#9464): of a download that is read
  // slowly, no further piece is sent. One of another page goes on.
  const content = Buffer.alloc(8 << 20, 'a large file');
  const slowly = [];
  for (let i = 0; i < 2; i++) {
    const target = randomUUID(),
      large = randomUUID(),
      its = '/owner/pages/' + target,
      one = signedIn();
    const [first, image] = Object.keys(page.blocks);
    const props = { images: [{ src: 'colab-attachment:' + large }] };
    const raw = JSON.stringify({
      ...page,
      blocks: { [first]: page.blocks[first], [image]: { ...page.blocks[image], props } },
      addresses: [one],
      files: [{ id: large, name: 'large.txt', bytes: content.length, sha256: sha(content) }],
    });
    await stage(server, its, admin, raw);
    const upload = { ...admin, 'X-Content-SHA256': sha(content) };
    await check(204, its + '/files/' + large, 'PUT', upload, content);
    await check(204, its, 'POST', admin, raw);
    const rest = await slow(server.base, '/api/guest/' + target + '/files/' + large);
    slowly.push({ its, rest, end: its + '/addresses/' + one.id });
  }
  const [cut, whole] = slowly;
  await check(204, cut.end, 'DELETE', admin);
  await check(204, cut.end, 'DELETE', admin); // the same end again
  assert.ok((await cut.rest()) < content.length);
  assert.ok((await whole.rest()) > content.length); // with its headers
  await check(204, whole.end, 'DELETE', admin);
  for (const { its } of slowly) await retire(its);
  for (const cold of [true, false]) {
    const target = randomUUID(),
      ownerPath = '/owner/pages/' + target;
    const first = signedIn();
    const overlap = JSON.stringify({
      title: 'Overlap',
      blocks: { [block]: page.blocks[block] },
      addresses: [first],
      files: [],
    });
    await stage(server, ownerPath, admin, overlap);
    await check(204, ownerPath, 'POST', admin, overlap);
    const clients = [];
    if (cold) await start();
    else for (let i = 0; i < 2; i++) clients.push(await person(server.base, target));
    const paths = [ownerPath + '/addresses', ownerPath + '/addresses/' + first.id];
    if (cold) paths.reverse();
    await Promise.all(
      paths.map((url) => check(204, url, 'DELETE', { ...admin, 'X-Trial-Overlap': '1' }))
    );
    for (const client of clients)
      assert.equal(
        await Promise.race([
          client.ended,
          new Promise((_, reject) =>
            setTimeout(() => reject(Error('Close timeout')), 3000).unref()
          ),
        ]),
        1008
      );
    await start();
    await check(401, '/api/guest/' + target);
    const listing = await check(200, '/owner/pages', 'GET', admin);
    assert.deepEqual(listing.pages.find((p) => p.page === target).addresses, []);
    await retire(ownerPath);
  }
  console.log('Hosted sharing smoke passed');
} finally {
  if (server) await server.stop();
  rmSync(dir, { recursive: true, force: true });
}
