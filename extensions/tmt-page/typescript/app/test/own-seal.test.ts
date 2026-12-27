import { readFileSync } from 'node:fs';
import { expect, it, vi } from 'vite-plus/test';
import * as c from '@tmt/colab-client';
import * as Y from 'yjs';
import type { Admission } from '../src/admission.js';
import { sealOwnUpdate } from '../src/own-seal.js';

const v = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/authority-v1.json', import.meta.url), 'utf8'),
);
const requests = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/edit-request-v1.json', import.meta.url), 'utf8'),
);
const hex = (s: string) => Uint8Array.from(s.match(/../g) ?? [], (b) => parseInt(b, 16));
async function fixture() {
  const root = await crypto.subtle.importKey('raw', new Uint8Array(32).fill(7), 'HKDF', false, [
    'deriveBits',
  ]);
  const sign = await crypto.subtle.importKey(
    'pkcs8',
    c.concat(hex('302e020100300506032b657004220420'), hex(v.seed)),
    'Ed25519',
    false,
    ['sign'],
  );
  const a = {
    space: v.space,
    page: v.page,
    epoch: '1',
    root,
    head: { revision: 3n },
    pageHead: { revision: 3n },
    registration: { deviceId: v.page, keys: { sign } },
  } as unknown as Admission;
  return { a, root };
}
it('seals the C3a own edit-request vector through the shared Colab envelope path', async () => {
  const { a, root } = await fixture(),
    row = requests.cases.find((r: { name: string }) => r.name === 'with-hunks');
  const record = await c.editRequest.verifiedEditRequest(row.record, row.root, row.key),
    doc = new Y.Doc();
  doc.getMap('intents').set(row.key, record);
  const update = new Uint8Array(Y.encodeStateAsUpdate(doc)),
    author = vi.fn(() => hex(v.public));
  const entry = await sealOwnUpdate(a, { seq: 0n, hash: new Uint8Array(32) }, update, author);
  expect(author).toHaveBeenCalledExactlyOnceWith(v.page, '3');
  const bytes = c.binary(entry.envelope, 393216);
  const envelope = c.Envelope.fromBytes(bytes);
  const header = c.decodeHeader(envelope.header());
  expect(c.encodeBinary(await envelope.hash())).toBe(entry.envelopeHash);
  expect(header.context).toMatchObject({
    space: a.space,
    page: a.page,
    epoch: '1',
    namespace: 'own',
    streamSeq: '1',
    membershipRevision: '3',
    authorDevice: v.page,
  });
  const opened = await envelope.open(header.context, root, hex(v.public)),
    roundtrip = new Y.Doc();
  try {
    Y.applyUpdate(roundtrip, opened);
    expect(roundtrip.getMap('intents').get(row.key)).toEqual(record);
    expect(roundtrip.getText('html').toString()).toBe('');
    expect(Buffer.from(bytes).includes(Buffer.from('<p>edited</p>'))).toBe(false);
    expect(bytes.length).toBeLessThanOrEqual(393216);
  } finally {
    opened.fill(0);
    roundtrip.destroy();
    doc.destroy();
  }
});
it('never seals when the injected existing author admission refuses', async () => {
  const { a } = await fixture(),
    seal = vi.spyOn(c.Envelope, 'seal');
  try {
    await expect(
      sealOwnUpdate(a, { seq: 0n, hash: new Uint8Array(32) }, new Uint8Array([1]), () => {
        throw { code: 'REMOTE_SCOPE_DENIED' };
      }),
    ).rejects.toEqual({ code: 'REMOTE_SCOPE_DENIED' });
    expect(seal).not.toHaveBeenCalled();
  } finally {
    seal.mockRestore();
  }
});
