import { strict as assert } from 'node:assert';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { once } from 'node:events';
import { randomUUID } from 'node:crypto';
import { local, key, access, grant, sha, signIn, slow, tab, token } from './local.mjs';

const dir = mkdtempSync(join(tmpdir(), 'colab-object-'));
const owner = key(),
  secret = key(),
  agent = key(),
  id = randomUUID(),
  file = randomUUID();
const admin = access(owner),
  path = '/owner/pages/' + id,
  guest = '/api/guest/' + id;
const address = grant(secret),
  mcp = grant(agent, 'mcp');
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
  addresses: [address, mcp],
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
try {
  await start();
  await check(400, path, 'GET', { ...admin, 'X-Trial-URL': 'version-trial.local.workers.dev' });
  await check(400, path, 'GET', { ...admin, 'X-Trial-Host': 'foreign.invalid' });
  for (const name of ['HOST', 'OWNER_SHA256', ...Object.keys(signIn)])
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
  for (const place of ['/', '/' + id, '/renderer.html', '/signed-in', path, guest, '/mcp/' + id])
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
    ['owner', '/mcp/' + id, 'POST'],
    ['person', '/mcp/' + id, 'POST'],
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
  assert.match(await app.text(), /<meta name="tmt-colab-guest" content=""><\/head>/);
  assert.match(app.headers.get('Content-Security-Policy'), /frame-ancestors 'none'/);
  for (const name of ['renderer.html', 'mockup-renderer.html']) {
    const frame = await server.ask('/' + name);
    assert.equal(await frame.text(), name);
    assert.match(frame.headers.get('Content-Security-Policy'), /sandbox allow-scripts$/);
  }
  await check(403, path, 'GET', { ...admin, Origin: 'https://trial.local.workers.dev' });
  await check(403, guest, 'GET', { ...access(secret), Origin: 'https://foreign.invalid' });
  await check(404, '/index.html');
  await check(401, path);
  await check(401, guest, 'GET', access(secret));
  assert.deepEqual((await check(200, '/owner/pages', 'GET', admin)).pages, []);
  await check(409, path, 'POST', admin, JSON.stringify(page));
  assert.deepEqual((await check(200, '/owner/pages', 'GET', admin)).pages, []);
  await check(
    413,
    path,
    'POST',
    admin,
    JSON.stringify({ ...page, blocks: { [block]: 'z'.repeat(4 << 20) } })
  );
  await check(401, guest, 'GET', access(secret));
  for (const room of ['count', 'size', 'stream']) {
    const temp = '/owner/pages/' + randomUUID();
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
  await check(
    409,
    path,
    'POST',
    admin,
    JSON.stringify({ ...page, files: [{ ...page.files[0], sha256: sha('other') }] })
  );
  assert.equal(await expiry('time'), at);
  assert.deepEqual(await expiry('wait'), { chunks: 0 });
  await check(409, path, 'POST', admin, JSON.stringify(page));
  await check(204, path + '/files/' + file, 'PUT', meta, data);
  await check(401, guest, 'GET', access(secret));
  await start();
  await check(204, path + '/files/' + file, 'PUT', meta, data);
  await check(204, path, 'POST', admin, JSON.stringify(page));
  await check(204, path, 'POST', admin, JSON.stringify(page));
  await check(409, path + '/files/' + file, 'PUT', meta, data);
  assert.equal((await check(200, guest, 'GET', access(secret))).right, 'edit');
  assert.equal(await check(200, guest + '/files/' + file, 'GET', access(secret)), data.toString());
  assert.deepEqual((await check(200, path, 'GET', admin)).files, page.files);
  assert.equal((await check(200, '/owner/pages', 'GET', admin)).pages[0].page, id);
  const empty = randomUUID();
  for (const target of [id, empty]) {
    const socket = new WebSocket(
      server.base.replace('http:', 'ws:') + '/api/guest/' + target,
      'colab-guest-v1'
    );
    const options = { signal: AbortSignal.timeout(5000) };
    await once(socket, 'open', options);
    assert.equal(socket.protocol, 'colab-guest-v1');
    const closed = once(socket, 'close', options);
    socket.send(JSON.stringify({ type: 'open', person: randomUUID(), secret: key() }));
    const [event] = await closed;
    assert.deepEqual([event.code, event.reason], [1008, '']);
  }
  assert.deepEqual(
    await check(200, '/owner/pages/' + empty, 'GET', { ...admin, 'X-Trial-Schema': '1' }),
    { tables: [], balance: null, alarm: null }
  );
  await check(401, guest, 'GET', access(agent));
  const rpc = JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/list' });
  const call = () =>
    check(200, '/mcp/' + id, 'POST', { ...access(agent), 'Content-Type': 'application/json' }, rpc);
  assert.ok((await call()).result.tools.length);
  const bytes = Buffer.alloc(524289, 3);
  const newFile = randomUUID(),
    url = guest + '/files/' + newFile;
  const make = async (kind = 'browser', edit = true) => {
    const keyForTest = key(),
      a = grant(keyForTest, kind, edit);
    await check(204, path + '/addresses', 'POST', admin, JSON.stringify(a));
    return { ...access(keyForTest), 'X-Trial-End': path + '/addresses/' + a.id };
  };
  const uploadHeaders = { 'X-Content-SHA256': sha(bytes), 'X-Colab-Name': 'guest.txt' };
  await check(401, url, 'PUT', { ...(await make()), ...uploadHeaders }, bytes);
  await check(410, guest + '/files/' + file, 'GET', await make());
  await check(
    404,
    '/mcp/' + id,
    'POST',
    { ...(await make('mcp')), 'Content-Type': 'application/json' },
    rpc
  );
  const view = await make('browser', false);
  await check(403, url, 'PUT', { Authorization: view.Authorization, ...uploadHeaders }, bytes);
  await check(204, view['X-Trial-End'], 'DELETE', admin);
  // A connection ends with the sign-in that opened it.
  const brief = await tab(server.base, id, secret, true, as(token('person', 2)));
  await new Promise((resolve) => setTimeout(resolve, 2100));
  brief.send({
    type: 'comment',
    name: 'Guest',
    operation: randomUUID(),
    comment: { block, body: 'Late' },
  });
  assert.equal(await brief.ended, 1008);
  const one = await tab(server.base, id, secret);
  const two = await tab(server.base, id, secret);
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
    name: 'Guest',
    comment: { block, body: 'Reply' },
  });
  assert.equal((await one.next('commented')).code, undefined);
  assert.equal((await one.next('threads')).threads[0].comments[0].own, true);
  assert.equal((await two.next('threads')).threads[0].comments[0].own, false);
  await check(204, path, 'POST', admin, JSON.stringify(page));
  const home = await check(200, path, 'GET', admin);
  assert.equal(home.blocks[block].text.s, 'xTest');
  assert.equal(home.threads[0].comments[0].body, 'Reply');
  const uploaded = await check(200, url, 'PUT', { ...access(secret), ...uploadHeaders }, bytes);
  assert.equal(uploaded.bytes, bytes.length);
  assert.deepEqual(
    await check(200, url, 'PUT', { ...access(secret), ...uploadHeaders }, bytes),
    uploaded
  );
  await check(404, url, 'GET', access(secret));
  assert.equal(
    sha(
      new Uint8Array(
        await (await server.ask(path + '/files/' + newFile, 'GET', admin)).arrayBuffer()
      )
    ),
    sha(bytes)
  );
  await check(204, path + '/addresses/' + address.id, 'DELETE', admin);
  await check(401, guest, 'GET', access(secret));
  assert.deepEqual(
    await Promise.race([
      Promise.all([one.ended, two.ended]),
      new Promise((_, reject) => setTimeout(() => reject(Error('end timeout')), 3000).unref()),
    ]),
    [1008, 1008]
  );
  await call();
  await check(409, path, 'DELETE', admin);
  const other = key();
  await check(204, path + '/addresses', 'POST', admin, JSON.stringify(grant(other)));
  const awake = await tab(server.base, id, other);
  await check(204, path, 'GET', { ...admin, 'X-Trial-Wake': 'closed' });
  awake.send({
    type: 'comment',
    name: 'Guest',
    operation: randomUUID(),
    comment: { block, body: 'Too late' },
  });
  assert.equal(
    await Promise.race([
      awake.ended,
      new Promise((_, reject) => setTimeout(() => reject(Error('wake timeout')), 3000).unref()),
    ]),
    1008
  );
  // A restart must not make this page reserve the same batch twice.
  await start(false, 'allocated');
  assert.equal((await check(200, '/owner/pages', 'GET', admin)).publishing, 'daily');
  assert.equal((await check(200, guest, 'GET', access(other))).right, 'edit');
  await start(false, true);
  const listing = await check(200, '/owner/pages', 'GET', admin);
  assert.equal(listing.publishing, 'daily');
  assert.ok(Date.parse(listing.until) > Date.now());
  const exhausted = await server.ask(guest, 'GET', access(other));
  assert.equal(exhausted.status, 429);
  assert.equal((await exhausted.json()).code, 'SHARE_DAILY_LIMIT');
  assert.ok(Number(exhausted.headers.get('Retry-After')) > 0);
  await check(429, path, 'POST', admin, JSON.stringify(page));
  await check(429, path + '/files/' + file, 'PUT', meta, data);
  assert.equal((await check(200, path, 'GET', admin)).threads.length, 1);
  assert.equal(await check(200, path + '/files/' + file, 'GET', admin), data.toString());
  await check(204, path + '/addresses/' + mcp.id, 'DELETE', admin);
  // A new UTC day resumes the stored page and preserves revocations.
  await start(false, 'tomorrow');
  assert.equal((await check(200, '/owner/pages', 'GET', admin)).publishing, 'open');
  const reopened = await tab(server.base, id, other);
  assert.equal(reopened.joined.page.blocks[block].text.s, 'xTest');
  assert.equal((await check(200, path, 'GET', admin)).threads[0].comments[0].body, 'Reply');
  assert.equal(await check(200, guest + '/files/' + file, 'GET', access(other)), data.toString());
  await check(401, guest, 'GET', access(secret));
  await check(
    404,
    '/mcp/' + id,
    'POST',
    { ...access(agent), 'Content-Type': 'application/json' },
    rpc
  );
  reopened.socket.close();
  await start(false, 'partial');
  await check(503, '/owner/pages', 'GET', admin);
  assert.equal((await check(200, path, 'GET', admin)).blocks[block].text.s, 'xTest');
  assert.equal(await check(200, path + '/files/' + file, 'GET', admin), data.toString());
  await check(204, path + '/addresses/' + address.id, 'DELETE', admin);
  await start(true);
  await check(503, guest, 'GET', access(secret));
  await check(503, '/mcp/' + id, 'POST', access(agent), rpc);
  assert.equal((await check(200, path, 'GET', admin)).meta.title, 'Test');
  await start(false, 'partial');
  await check(503, '/owner/pages', 'GET', admin);
  await check(204, path + '/addresses', 'DELETE', admin);
  await check(204, path, 'DELETE', admin);
  await start();
  await check(409, path, 'POST', admin, JSON.stringify(page));
  assert.deepEqual((await check(200, '/owner/pages', 'GET', admin)).pages, []);
  // An end is answered after the last write (#9464): of a download that is read
  // slowly, no further piece is sent. One through another address goes on.
  {
    const target = randomUUID(),
      large = randomUUID(),
      ownerPath = '/owner/pages/' + target,
      where = '/api/guest/' + target + '/files/' + large;
    const ends = grant(secret),
      stays = grant(other);
    const content = Buffer.alloc(8 << 20, 'a large file');
    const listed = { id: large, name: 'large.txt', bytes: content.length, sha256: sha(content) };
    const [first, image] = Object.keys(page.blocks);
    const props = { images: [{ src: 'colab-attachment:' + large }] };
    const upload = { ...admin, 'X-Content-SHA256': sha(content) };
    await check(204, ownerPath + '/files/' + large, 'PUT', upload, content);
    await check(
      204,
      ownerPath,
      'POST',
      admin,
      JSON.stringify({
        ...page,
        blocks: { [first]: page.blocks[first], [image]: { ...page.blocks[image], props } },
        addresses: [ends, stays],
        files: [listed],
      })
    );
    const cut = await slow(server.base, where, access(secret));
    const whole = await slow(server.base, where, access(other));
    await check(204, ownerPath + '/addresses/' + ends.id, 'DELETE', admin);
    // The same end again meets the same state.
    await check(204, ownerPath + '/addresses/' + ends.id, 'DELETE', admin);
    assert.ok((await cut()) < content.length);
    assert.ok((await whole()) > content.length); // with its headers
    await check(204, ownerPath + '/addresses', 'DELETE', admin);
    await check(204, ownerPath, 'DELETE', admin);
  }
  for (const cold of [true, false]) {
    const target = randomUUID(),
      ownerPath = '/owner/pages/' + target;
    const first = grant(secret),
      second = grant(other);
    await check(
      204,
      ownerPath,
      'POST',
      admin,
      JSON.stringify({
        title: 'Overlap',
        blocks: { [block]: page.blocks[block] },
        addresses: [first, second],
        files: [],
      })
    );
    const clients = [];
    if (cold) await start();
    else for (const token of [secret, other]) clients.push(await tab(server.base, target, token));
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
    for (const token of [secret, other])
      await check(401, '/api/guest/' + target, 'GET', access(token));
    const listing = await check(200, '/owner/pages', 'GET', admin);
    assert.deepEqual(listing.pages.find((p) => p.page === target).addresses, []);
    await check(204, ownerPath, 'DELETE', admin);
  }
  console.log('Hosted sharing smoke passed');
} finally {
  if (server) await server.stop();
  rmSync(dir, { recursive: true, force: true });
}
