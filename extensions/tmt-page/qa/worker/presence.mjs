// Whether the Mac answers: the line from Remote to the index object, and the
// question of a page. Run as smoke.mjs: WORKERD=... node presence.mjs BUNDLE
import { strict as assert } from 'node:assert';
import { randomBytes, randomUUID } from 'node:crypto';
import { once } from 'node:events';
import { mkdtempSync, rmSync } from 'node:fs';
import { connect } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as wait } from 'node:timers/promises';
import { local, key, access, sha, token } from './local.mjs';

const owner = key();
const good = { ...access(owner), 'X-Colab-Registration': '7' };
const hello = '{"channel":0,"type":"hello","version":1}';
const welcome = '{"channel":0,"type":"welcome","version":1}';
const [text, binary, closing, ping, pong] = [1, 2, 8, 9, 10];

// A line made by hand, since the built-in client cannot send a ping frame.
async function open(server, headers = good) {
  const socket = connect(new URL(server.base).port, '127.0.0.1');
  const line = { status: 0, pongs: 0, asked: 0, got: [], waiting: [], code: undefined };
  line.send = (value, op = text) => {
    const data = Buffer.from(value),
      mask = randomBytes(4);
    const size =
      data.length < 126 ? [128 | data.length] : [254, data.length >> 8, data.length & 255];
    socket.write(
      Buffer.concat([Buffer.from([128 | op, ...size]), mask, data.map((x, i) => x ^ mask[i % 4])])
    );
  };
  line.next = async () => {
    if (line.got.length) return line.got.shift();
    return Promise.race([
      new Promise((resolve) => line.waiting.push(resolve)),
      wait(7000, undefined, { ref: false }).then(() => assert.fail('no message')),
    ]);
  };
  line.answer = (message) => {
    const { nonce } = JSON.parse(message);
    line.send(JSON.stringify({ channel: 0, type: 'answer', nonce }));
  };
  line.drop = () => socket.destroy();
  line.ended = new Promise((resolve) => socket.once('close', () => resolve(line.code)));
  socket.on('error', () => {});
  let rest = Buffer.alloc(0);
  const opened = new Promise((resolve) => {
    socket.on('data', (data) => {
      rest = Buffer.concat([rest, data]);
      if (!line.status) {
        const end = rest.indexOf('\r\n\r\n');
        if (end < 0) return;
        const head = rest.subarray(0, end).toString();
        line.status = Number(head.split(' ')[1]);
        line.protocol = /^sec-websocket-protocol: (.*)$/im.exec(head)?.[1];
        line.head = rest.subarray(end + 4).toString();
        rest = rest.subarray(end + 4);
        resolve();
        if (line.status !== 101) return socket.destroy();
      }
      while (rest.length >= 2) {
        const long = (rest[1] & 127) === 126;
        if (long && rest.length < 4) return;
        const from = long ? 4 : 2,
          size = long ? rest.readUInt16BE(2) : rest[1] & 127;
        if (rest.length < from + size) return;
        const op = rest[0] & 15,
          data = rest.subarray(from, from + size);
        rest = rest.subarray(from + size);
        if (op === pong) line.pongs++;
        if (op === text) {
          if (data.includes('"ask"')) line.asked++;
          if (line.waiting.length) line.waiting.shift()(data.toString());
          else line.got.push(data.toString());
        }
        if (op === closing) {
          line.code = data.length ? data.readUInt16BE(0) : 1005;
          line.send(data, closing);
          socket.end();
        }
      }
    });
    socket.once('close', resolve);
  });
  await once(socket, 'connect');
  const lines = [
    'GET /owner/line HTTP/1.1',
    'Host: trial',
    'Connection: Upgrade',
    'Upgrade: websocket',
    'Sec-WebSocket-Version: 13',
    'Sec-WebSocket-Protocol: colab-line-v1',
    'Sec-WebSocket-Key: ' + randomBytes(16).toString('base64'),
    ...Object.entries(headers).map(([name, value]) => name + ': ' + value),
  ];
  socket.write(lines.join('\r\n') + '\r\n\r\n');
  await opened;
  return line;
}
async function ready(server, headers) {
  const line = await open(server, headers);
  assert.equal(line.status, 101);
  assert.equal(line.protocol, 'colab-line-v1');
  line.send(hello);
  assert.equal(await line.next(), welcome);
  return line;
}
const mac = (server, headers = {}) => server.ask('/api/mac', 'GET', headers);
async function says(want, asked) {
  const r = await asked;
  assert.equal(r.status, 200);
  assert.equal(r.headers.get('Cache-Control'), 'no-store');
  assert.deepEqual(await r.json(), { mac: want });
}
async function unknown(asked) {
  const r = await asked;
  assert.ok(r.status >= 500, 'answered ' + r.status + ' ' + (await r.text()));
}
const trial = (server, value) => server.ask('/', 'GET', { 'X-Trial-Line': value });
async function answered(server, line) {
  const asked = mac(server);
  line.answer(await line.next());
  await says('answers', asked);
}

const cases = {
  async 'only the owner opens a line and only the person asks'(server) {
    for (const [status, headers] of [
      [401, {}],
      [401, { ...good, ...access(key()) }],
      [403, { ...good, 'X-Trial-Access': 'none' }],
      [403, { ...good, 'X-Trial-Access': token('person') }],
      [403, { ...good, 'X-Trial-Access': token('agent') }],
      [403, { ...good, Origin: 'https://trial.local.workers.dev' }],
      // Only the number in force: neither the Mac before nor one that comes later.
      [409, { ...good, 'X-Colab-Registration': '6' }],
      [409, { ...good, 'X-Colab-Registration': '8' }],
    ]) {
      const line = await open(server, headers);
      assert.equal(line.status, status, Object.keys(headers).join(' '));
    }
    assert.equal((await server.ask('/owner/line', 'GET', good)).status, 426);
    for (const who of ['owner', 'agent'])
      assert.equal((await mac(server, { 'X-Trial-Access': token(who) })).status, 403);
    assert.equal((await mac(server, { 'X-Trial-Access': 'none' })).status, 403);
    assert.equal((await server.ask('/api/mac', 'POST')).status, 404);
    await says('silent', mac(server));
  },
  async 'a fresh question for each answer'(server) {
    const line = await ready(server);
    const seen = new Set();
    for (let i = 0; i < 3; i++) {
      const asked = mac(server);
      const message = JSON.parse(await line.next());
      assert.deepEqual(Object.keys(message).sort(), ['channel', 'nonce', 'type']);
      assert.equal(message.channel, 0);
      assert.equal(message.type, 'ask');
      assert.match(message.nonce, /^[\w-]{22}$/);
      seen.add(message.nonce);
      line.answer(JSON.stringify(message));
      await says('answers', asked);
    }
    assert.equal(seen.size, 3);
    line.drop();
    await line.ended;
    await says('silent', mac(server));
  },
  async 'five seconds, and an answer that is late or wrong is none'(server) {
    const line = await ready(server);
    const began = Date.now();
    const asked = mac(server);
    const first = await line.next();
    line.send(JSON.stringify({ channel: 0, type: 'answer', nonce: 'A'.repeat(22) }));
    await says('silent', asked);
    const took = Date.now() - began;
    assert.ok(took >= 4900 && took < 6500, 'took ' + took);
    // The late answer to the first question is not one to the second.
    const again = mac(server);
    const second = await line.next();
    line.answer(first);
    assert.equal(await Promise.race([again.then(() => 'told'), wait(500, 'waits')]), 'waits');
    line.answer(second);
    await says('answers', again);
  },
  async 'questions at once share one, and a minute has a bound'(server) {
    const line = await ready(server);
    const many = Array.from({ length: 8 }, () => mac(server));
    const message = await line.next();
    await wait(300);
    line.answer(message);
    await Promise.all(many.map((asked) => says('answers', asked)));
    assert.equal(line.asked, 1);
    for (let i = 1; i < 20; i++) await answered(server, line);
    assert.equal((await mac(server)).status, 429);
    assert.equal(line.asked, 20);
  },
  async 'the newer line replaces the older, once it has said what it is'(server) {
    const old = await ready(server);
    const next = await open(server);
    assert.equal(next.status, 101);
    await answered(server, old);
    next.send(hello);
    assert.equal(await next.next(), welcome);
    assert.equal(await old.ended, 4001);
    await answered(server, next);
    assert.equal(old.asked, 1);
  },
  async 'anything that version 1 does not know ends the line'(server) {
    const nonce = 'A'.repeat(22);
    for (const [code, message, op] of [
      [1008, '{"channel":1,"type":"answer","nonce":"' + nonce + '"}'],
      [1008, '{"type":"answer","nonce":"' + nonce + '"}'],
      [1008, '{"channel":0,"type":"carry","nonce":"' + nonce + '"}'],
      [1008, '{"channel":0,"type":"answer","nonce":"' + nonce + '","text":"hi"}'],
      [1008, '{"channel":0,"type":"answer"}'],
      [1008, hello],
      [1008, 'answer'],
      [1008, 'null'],
      [1008, hello, binary],
      [1008, '{"channel":0,"type":"answer","nonce":"' + 'A'.repeat(1024) + '"}'],
    ]) {
      const line = await ready(server);
      line.send(message, op);
      assert.equal(await line.ended, code, message.slice(0, 80));
    }
    for (const [code, message] of [
      [4002, '{"channel":0,"type":"hello","version":2}'],
      [1008, '{"channel":0,"type":"answer","nonce":"' + nonce + '"}'],
      [1008, '{"channel":0,"type":"hello"}'],
    ]) {
      const line = await open(server);
      line.send(message);
      assert.equal(await line.ended, code, message);
    }
    await says('silent', mac(server));
  },
  async 'a line that does not say hello in time is not asked, and ends at the next look'(server) {
    const late = await open(server),
      line = await open(server);
    await says('silent', mac(server));
    await wait(10100);
    late.send(hello);
    assert.equal(await late.ended, 1008);
    await says('silent', mac(server));
    assert.equal(await line.ended, 1008);
    assert.equal(line.asked + late.asked, 0);
    // Lines that say nothing cannot keep the Mac out for longer than that.
    const crowd = [];
    for (let i = 0; i < 4; i++) crowd.push(await open(server));
    assert.equal((await open(server)).status, 503);
    await wait(10100);
    await answered(server, await ready(server));
    for (const one of crowd) assert.equal(await one.ended, 1008);
  },
  async 'a restart or a new setting while a question waits is not known'(server) {
    let line = await ready(server);
    let asked = mac(server);
    await line.next();
    await trial(server, 'abort').catch(() => {});
    await unknown(asked);
    for (const setting of [{ REGISTRATION: '8' }, { OWNER_SHA256: sha('x') }, { CLOSED: 'true' }]) {
      line = await ready(server);
      asked = mac(server);
      const message = await line.next();
      await trial(server, JSON.stringify(setting));
      line.answer(message);
      await unknown(asked);
      assert.equal(await line.ended, 1008);
      await trial(server, '{}');
      await trial(server, 'abort').catch(() => {});
    }
  },
  async 'a line ends 15 minutes after it was let in, whatever goes over it'(server) {
    const line = await ready(server);
    const minutes = (n) => trial(server, 'later-' + n);
    await minutes(14);
    line.send('', ping);
    await answered(server, line);
    await minutes(2);
    await unknown(mac(server));
    assert.equal(await line.ended, 1008);
    assert.equal(line.asked, 1);
    await answered(server, await ready(server));
  },
  // A deployment keeps the sockets of an object that sleeps.
  async 'a line from before a new setting is closed and not asked'(server) {
    // The number comes last: the object goes back to no earlier one.
    for (const setting of [{ OWNER_SHA256: sha('x') }, { REGISTRATION: '8' }]) {
      const line = await ready(server);
      const now = JSON.stringify(setting);
      await trial(server, now);
      await unknown(mac(server)); // asked under the settings from before
      await says('silent', mac(server, { 'X-Trial-Env': now }));
      assert.equal(await line.ended, 1008);
      assert.equal(line.asked, 0);
      await trial(server, '{}');
      await trial(server, 'abort').catch(() => {});
    }
  },
  async 'a line ends with its sign-in, which says nothing about the Mac'(server) {
    const line = await ready(server, { ...good, 'X-Trial-Access': token('owner', 3) });
    await answered(server, line);
    await wait(3500);
    await unknown(mac(server));
    assert.equal(await line.ended, 1008);
    await says('silent', mac(server));
    assert.equal(line.asked, 1);
  },
  async 'shut down, it takes no line and no question'(server) {
    assert.equal((await open(server)).status, 503);
    assert.equal((await mac(server)).status, 503);
  },
  async 'the object sleeps while the line stands'(server) {
    const line = await ready(server);
    await answered(server, line);
    const instance = async () => (await trial(server, 'instance')).json();
    const first = await instance();
    for (let i = 0; i < 6; i++) {
      await wait(3000);
      line.send('', ping);
    }
    const second = await instance();
    assert.notEqual(second, first, 'the object stayed awake');
    assert.equal(line.pongs, 6);
    await answered(server, line);
    // The same measure sees an object that is kept awake.
    for (let i = 0; i < 6; i++) {
      await wait(3000);
      assert.equal(await instance(), second, 'the measure does not tell sleep from waking');
    }
  },
};

const chosen = Object.entries(cases).filter(([name]) => name.includes(process.argv[3] ?? ''));
assert.ok(chosen.length, 'no such case');
let failed = 0;
async function run([name, body]) {
  const dir = mkdtempSync(join(tmpdir(), 'colab-line-' + randomUUID().slice(0, 8)));
  let server;
  try {
    server = await local(dir, process.argv[2], owner, name.startsWith('shut down'));
    await body(server);
    console.log('ok    ' + name);
  } catch (e) {
    failed++;
    console.log('FAIL  ' + name + ': ' + e.message.split('\n')[0]);
  } finally {
    await server?.stop();
    rmSync(dir, { recursive: true, force: true });
  }
}
// Most of the time is waiting; four runtimes at once are light.
const queue = [...chosen].reverse();
await Promise.all(
  Array.from({ length: 4 }, async () => {
    while (queue.length) await run(queue.shift());
  })
);
console.log(chosen.length - failed + ' of ' + chosen.length + ' passed');
process.exitCode = failed ? 1 : 0;
