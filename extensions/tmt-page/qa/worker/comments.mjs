// A guest gets the comments of what the page shows; whoever shares it gets all.
import { strict as assert } from 'node:assert';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { randomUUID } from 'node:crypto';
import { access, key, local, person, signedIn, stage } from './local.mjs';

const dir = mkdtempSync(join(tmpdir(), 'colab-object-'));
const owner = key(),
  block = randomUUID(),
  path = '/owner/pages/' + randomUUID(),
  id = path.slice(-36);
const page = JSON.stringify({
  title: 'Test',
  blocks: {
    [block]: {
      type: 'paragraph',
      parent: 'root',
      pos: 'a',
      props: {},
      text: { s: 'Test', marks: [] },
    },
  },
  addresses: [signedIn()],
  files: [],
});
const server = await local(dir, process.argv[2], owner);
const ask = async (where, method, body) => {
  const r = await server.ask(where, method, access(owner), body);
  assert.ok(r.ok, method + ' ' + where + ' ' + r.status);
  return r.status === 204 ? undefined : r.json();
};
try {
  await stage(server, path, access(owner), page);
  await ask(path, 'POST', page);
  const one = await person(server.base, id);
  const two = await person(server.base, id);
  one.send({
    type: 'comment',
    operation: randomUUID(),
    comment: { block, body: 'Why?' },
  });
  await one.next('commented');
  for (const guest of [one, two]) assert.equal((await guest.next('threads')).threads.length, 1);
  for (const [number, op, count] of [
    [1, 'delete', 0],
    [2, 'restore', 1],
  ]) {
    const body = { ops: [{ op, id: block }] };
    const edit = { kind: 'blocks', action: 'block.batch', body };
    one.send({ type: 'page-change', change: { number, base: number, ops: [{ edit }] } });
    for (const guest of [one, two]) {
      assert.equal((await guest.next('page-changed')).revision, number + 1);
      assert.equal((await guest.next('threads')).threads.length, count, op);
    }
    const late = await person(server.base, id);
    assert.equal(late.threads.length, count, 'who comes after the ' + op);
    late.socket.close();
    assert.equal((await ask(path, 'GET')).threads.length, 1);
  }
  one.socket.close();
  two.socket.close();
  console.log('comments of what the page shows: ok');
} finally {
  await server.stop();
  rmSync(dir, { recursive: true, force: true });
}
