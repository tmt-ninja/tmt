import { readFileSync } from 'node:fs';
import { expect, it, vi } from 'vite-plus/test';
import * as c from '@tmt/colab-client';
import {
  Admission,
  STATEMENT_ENVELOPE_BYTES,
  citedRevision,
  ownerOnlyPriorEpochCuts,
  statementPage,
} from '../src/admission.js';
import { Frames } from '../src/frames.js';
import { Catchup } from '../src/catchup.js';
import { Objects } from '../src/objects.js';
import type { Registration } from '../src/registration.js';
import { forgetVerifiedStatements } from '../src/verified-statements.js';

const records = new Map<string, unknown>();
let failWrite = false;
let writes = 0;
vi.mock('../src/storage.js', () => ({
  record: async (key: string, ...values: unknown[]) => {
    if (values.length) {
      if (failWrite) throw new Error('Fixture durable write failed');
      writes++;
      records.set(key, structuredClone(values[0]));
    } else return records.get(key);
  },
}));
vi.stubGlobal('navigator', { locks: { request: async (_key: string, fn: () => unknown) => fn() } });
const v = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/authority-v1.json', import.meta.url), 'utf8'),
);
const hex = (s: string) => Uint8Array.from(s.match(/../g) ?? [], (v) => parseInt(v, 16));
const transport = (value: unknown) => c.encodeBinary(c.text(JSON.stringify(value)));
const raw = transport(v.statement);
const successor = c.statement.Envelope.fromJson(c.text(JSON.stringify(v.historyCases[0].envelope)));
async function secondHead() {
  return {
    ...head(),
    revision: '2',
    statementHash: c.encodeBinary(await successor.hash()),
    statements: [raw, c.encodeBinary(successor.toJson())],
  };
}
const root = hex(v.public);

it('proves every prior epoch only when every content writer has a current owner chain', () => {
  const cut = (epoch: string, writer: string, namespace: 'content' | 'own', seq = '1') => ({
    pageId: v.page,
    epoch,
    namespace,
    cut: c.encodeBinary(
      c.streamCut.input({
        streamId: writer,
        namespace,
        checkpointHash: null,
        checkpointSeq: '0',
        tailHeadSeq: seq,
        tailHeadHash: new Uint8Array(32).fill(seq === '0' ? 0 : 1),
      }),
    ),
  });
  const advance = (epoch: string, cuts: ReturnType<typeof cut>[]) =>
    ({
      payload: { operation: 'epoch.advance', value: { pageId: v.page, epoch, cuts } },
    }) as unknown as c.statement.Verified;
  const owner = (id: string) => id === v.page;
  const epoch1 = [cut('1', v.page, 'content'), cut('1', v.page, 'own', '0')];
  const epoch2 = [cut('2', v.page, 'content'), cut('2', v.page, 'own', '0')];
  const log = [advance('2', epoch1), advance('3', epoch2)];
  const confirmed = () => true;
  expect(ownerOnlyPriorEpochCuts(log, v.page, '3', owner)).toBe(false); // No envelope proof.
  expect(ownerOnlyPriorEpochCuts(log, v.page, '3', owner, confirmed)).toBe(true);
  expect(ownerOnlyPriorEpochCuts(log, v.page, '3', () => false, confirmed)).toBe(false); // missing/revoked chain
  expect(ownerOnlyPriorEpochCuts([advance('3', epoch2)], v.page, '3', owner, confirmed)).toBe(
    false,
  );
  expect(ownerOnlyPriorEpochCuts([advance('2', epoch1)], v.page, '3', owner, confirmed)).toBe(
    false,
  );
  expect(
    ownerOnlyPriorEpochCuts(
      [advance('2', [...epoch1, cut('1', v.device, 'content')])],
      v.page,
      '2',
      owner,
      confirmed,
    ),
  ).toBe(false);
  expect(
    ownerOnlyPriorEpochCuts(
      [advance('2', [cut('1', v.device, 'content')])],
      v.page,
      '2',
      owner,
      confirmed,
    ),
  ).toBe(false); // link-issued writer
});

it('requires a verified owner statement and an admitted owner chain for baseline provenance', async () => {
  vi.useFakeTimers();
  vi.setSystemTime(50);
  try {
    const signer = await crypto.subtle.importKey(
      'pkcs8',
      c.concat(hex('302e020100300506032b657004220420'), hex(v.seed)),
      'Ed25519',
      false,
      ['sign'],
    );
    const oldEnvelope = await c.Envelope.seal(
      {
        space: v.space,
        page: v.page,
        epoch: '1',
        kind: 'update',
        namespace: 'content',
        authorDevice: v.page,
        membershipRevision: '1',
        streamSeq: '1',
        prevHash: new Uint8Array(32),
      },
      hex(v.epochKey),
      signer,
      new Uint8Array([1]),
    );
    const cut = c.encodeBinary(
      c.streamCut.input({
        streamId: v.page,
        namespace: 'content',
        checkpointHash: null,
        checkpointSeq: '0',
        tailHeadSeq: '1',
        tailHeadHash: await oldEnvelope.hash(),
      }),
    );
    const digest = c.encodeBinary(new Uint8Array(32));
    const payload = c.text(
      JSON.stringify({
        pageId: v.page,
        epoch: '2',
        cuts: [{ pageId: v.page, epoch: '1', namespace: 'content', cut }],
        baseline: {
          pageId: v.page,
          epoch: '2',
          sourceDigest: digest,
          baselineCommitment: digest,
          title: 'Page',
          objectEnvelopeHash: digest,
          membershipRevision: '2',
        },
        wraps: [],
      }),
    );
    const input = c.statement.input({
      space: v.space,
      operation: 'epoch.advance',
      revision: '2',
      previousHash: hex(v.statementHash),
      payloadDigest: await c.digest(payload),
    });
    const signed = {
      statement: c.encodeBinary(input),
      payload: c.encodeBinary(payload),
      signature: c.encodeBinary(await c.sign(signer, input)),
    };
    const advanced = c.statement.Envelope.fromJson(c.text(JSON.stringify(signed)));
    const make = () =>
      new Admission(v.space, v.page, '2', root, {} as Registration, {
        linkId: v.device,
        principal: 'fixture',
        expiresAt: Number.MAX_SAFE_INTEGER,
      });
    const frame = {
      revision: '2',
      statementHash: c.encodeBinary(await advanced.hash()),
      ownerKey: c.encodeBinary(root),
      statements: [raw, c.encodeBinary(advanced.toJson())],
      more: false,
    };
    const valid = make();
    await valid.membership(frame, true);
    expect(valid.ownerOnlyPriorEpoch()).toBe(false); // Missing chain is not proof.
    await valid.chains([{ deviceId: v.page, chain: transport(v.chain) }]);
    expect(valid.ownerOnlyPriorEpoch()).toBe(false); // A matching signed envelope is still needed.
    expect(valid.ownerOnlyPriorEpoch(() => true)).toBe(true);
    const objects = new Objects(valid, '2');
    const verified = (epoch: string, cut: ReturnType<typeof c.streamCut.decode>) =>
      objects.priorCutVerified(epoch, cut);
    expect(valid.ownerOnlyPriorEpoch(verified)).toBe(false);
    expect(
      await objects.admitPriorEvidence([
        {
          streamId: v.page,
          namespace: 'content',
          checkpoint: null,
          anchor: {
            seq: '1',
            envelopeHash: c.encodeBinary(await oldEnvelope.hash()),
            envelope: c.encodeBinary(oldEnvelope.toBytes()),
          },
          tail: [],
        },
      ]),
    ).toBe(true);
    expect(valid.ownerOnlyPriorEpoch(verified)).toBe(true);
    const otherSigner = await crypto.subtle.importKey(
      'pkcs8',
      c.concat(hex('302e020100300506032b657004220420'), hex(v.recipientSeed)),
      'Ed25519',
      false,
      ['sign'],
    );
    const otherEnvelope = await c.Envelope.seal(
      c.decodeHeader(oldEnvelope.header()).context,
      hex(v.epochKey),
      otherSigner,
      new Uint8Array([1]),
    );
    const otherCut = c.encodeBinary(
      c.streamCut.input({
        streamId: v.page,
        namespace: 'content',
        checkpointHash: null,
        checkpointSeq: '0',
        tailHeadSeq: '1',
        tailHeadHash: await otherEnvelope.hash(),
      }),
    );
    const altered = JSON.parse(c.decodeText(payload)) as { cuts: { cut: string }[] };
    altered.cuts[0].cut = otherCut;
    const otherPayload = c.text(JSON.stringify(altered));
    const otherInput = c.statement.input({
      space: v.space,
      operation: 'epoch.advance',
      revision: '2',
      previousHash: hex(v.statementHash),
      payloadDigest: await c.digest(otherPayload),
    });
    const otherAdvance = c.statement.Envelope.fromJson(
      c.text(
        JSON.stringify({
          statement: c.encodeBinary(otherInput),
          payload: c.encodeBinary(otherPayload),
          signature: c.encodeBinary(await c.sign(signer, otherInput)),
        }),
      ),
    );
    const mismatch = make();
    await mismatch.membership(
      {
        ...frame,
        statementHash: c.encodeBinary(await otherAdvance.hash()),
        statements: [raw, c.encodeBinary(otherAdvance.toJson())],
      },
      true,
    );
    await mismatch.chains([{ deviceId: v.page, chain: transport(v.chain) }]);
    const mismatchObjects = new Objects(mismatch, '2');
    expect(
      await mismatchObjects.admitPriorEvidence([
        {
          streamId: v.page,
          namespace: 'content',
          checkpoint: null,
          anchor: {
            seq: '1',
            envelopeHash: c.encodeBinary(await otherEnvelope.hash()),
            envelope: c.encodeBinary(otherEnvelope.toBytes()),
          },
          tail: [],
        },
      ]),
    ).toBe(true);
    expect(
      mismatch.ownerOnlyPriorEpoch((epoch, item) => mismatchObjects.priorCutVerified(epoch, item)),
    ).toBe(false);
    // The hub signs a guest's comments. Their chain is the owner's to the letter.
    const hub = make();
    await hub.membership(frame, true);
    await hub.chains([{ deviceId: v.page, chain: transport(v.chain), guest: true }]);
    expect(hub.ownerDevice(v.page)).toBe(false);
    expect(hub.ownerOnlyPriorEpoch(() => true)).toBe(false);
    await expect(
      make().chains([{ deviceId: v.page, chain: transport(v.chain), guest: false }]),
    ).rejects.toThrow();
    const capped = make();
    await capped.membership(frame, true);
    const template = c.certificate.Chain.fromJson(c.text(JSON.stringify(v.chain))).certificate();
    const extraChains = await Promise.all(
      Array.from({ length: 64 }, async (_, index) => {
        const deviceId = `00000000-0000-4000-8000-${(index + 256).toString(16).padStart(12, '0')}`;
        const cert = c.certificate.input({ ...template, deviceId });
        return {
          deviceId,
          chain: transport({
            ...v.chain,
            deviceCertificate: c.encodeBinary(cert),
            issuerSignature: c.encodeBinary(await c.sign(signer, cert)),
          }),
        };
      }),
    );
    await capped.chains([
      { deviceId: v.page, chain: transport(v.chain) },
      ...extraChains.slice(0, 63),
    ]);
    expect(capped.ownerOnlyPriorEpoch(() => true)).toBe(true);
    await capped.chains(extraChains.slice(63));
    expect(capped.ownerOnlyPriorEpoch(() => true)).toBe(false);
    const revoked = make();
    await revoked.membership(frame, true);
    await revoked.chains([{ deviceId: v.page, chain: transport(v.chain) }]);
    const revokePayload = c.text(JSON.stringify({ deviceId: v.page, cuts: [] }));
    const revokeInput = c.statement.input({
      space: v.space,
      operation: 'device.revoke',
      revision: '3',
      previousHash: await advanced.hash(),
      payloadDigest: await c.digest(revokePayload),
    });
    const revoke = c.statement.Envelope.fromJson(
      c.text(
        JSON.stringify({
          statement: c.encodeBinary(revokeInput),
          payload: c.encodeBinary(revokePayload),
          signature: c.encodeBinary(await c.sign(signer, revokeInput)),
        }),
      ),
    );
    await revoked.membership(
      {
        revision: '3',
        statementHash: c.encodeBinary(await revoke.hash()),
        ownerKey: c.encodeBinary(root),
        statements: [c.encodeBinary(revoke.toJson())],
        more: false,
      },
      true,
    );
    expect(revoked.ownerOnlyPriorEpoch(() => true)).toBe(false);
    valid.invalidatePriorEpochProof();
    expect(valid.ownerOnlyPriorEpoch(() => true)).toBe(false);
    const forged = make();
    await expect(
      forged.membership(
        {
          ...frame,
          statements: [
            raw,
            transport({ ...signed, signature: c.encodeBinary(new Uint8Array(64)) }),
          ],
        },
        true,
      ),
    ).rejects.toThrow();
    expect(forged.ownerOnlyPriorEpoch()).toBe(false);
  } finally {
    vi.useRealTimers();
  }
});
function admission() {
  return new Admission(v.space, v.page, '1', root, {
    deviceId: v.page,
    chain: c.certificate.Chain.fromJson(c.text(JSON.stringify(v.chain))),
    issuer: c.statement.Envelope.fromJson(c.text(JSON.stringify(v.statement))),
  } as Registration);
}

it('advances only along a separately verified membership chain for the same page', async () => {
  records.clear();
  const current = admission();
  await current.membership(head(), true);
  const fresh = admission();
  await fresh.membership(await secondHead(), true);
  await current.advanceFrom(fresh);
  expect(current.head?.revision).toBe(2n);
  expect(current.head?.hash).toEqual(fresh.head?.hash);
  await expect(current.advanceFrom(admission())).rejects.toThrow();
});
function head() {
  return {
    revision: '1',
    statementHash: c.encodeBinary(hex(v.statementHash)),
    ownerKey: c.encodeBinary(root),
    statements: [raw],
    more: false,
  };
}
function first(membershipHead: unknown = head()) {
  return JSON.stringify({
    version: 1,
    type: 'catchup',
    space: v.space,
    page: v.page,
    epoch: '1',
    membershipHead,
    baseline: null,
    streams: [],
    more: true,
  });
}
it('reuses a verified statement only for the same bytes, key and head, and skips an unchanged write (#6456)', async () => {
  records.clear();
  forgetVerifiedStatements();
  const verify = vi.spyOn(c.statement.Envelope.prototype, 'verifyNext');
  try {
    const opened = admission();
    await opened.membership(head(), true);
    expect(verify).toHaveBeenCalledTimes(1);
    // A second page open restores the same log: no statement is verified again, and a catch-up
    // that adds nothing leaves the durable log unwritten.
    const again = admission();
    const writesBefore = writes;
    // The fixture registration's certificate is valid at this clock (as in the restore case below).
    vi.useFakeTimers();
    vi.setSystemTime(50);
    await again.restore();
    vi.useRealTimers();
    await again.membership({ ...head(), statements: [] }, true);
    expect(verify).toHaveBeenCalledTimes(1);
    expect(writes).toBe(writesBefore);
    // A caller that changes its result cannot change what a later hit returns.
    const first = again.statements()[0]!;
    const original = c.encodeBinary(first.head.hash);
    first.head.hash.fill(0);
    first.head.ownerMember.signingKey.fill(0);
    (first.header as { revision: string }).revision = '9';
    const later = admission();
    await later.membership(head(), true);
    expect(verify).toHaveBeenCalledTimes(1);
    expect(c.encodeBinary(later.statements()[0]!.head.hash)).toBe(original);
    expect(later.statements()[0]!.header.revision).toBe('1');
    expect(later.head?.ownerMember.signingKey.some((byte) => byte !== 0)).toBe(true);
    expect(again.head?.revision).toBe(1n);
    // One changed signature byte, after a cached success of the original, is verified and refused.
    const wire = JSON.parse(c.decodeText(c.binary(raw, STATEMENT_ENVELOPE_BYTES)));
    const signature = c.binary(wire.signature, 64, 64);
    signature[0] ^= 1;
    const tampered = transport({ ...wire, signature: c.encodeBinary(signature) });
    records.clear();
    await expect(
      admission().membership({ ...head(), statements: [tampered] }, true),
    ).rejects.toThrow();
    expect(verify).toHaveBeenCalledTimes(2);
    // A different owner key verifies again, and refuses.
    const other = new Uint8Array(root);
    other[0] ^= 1;
    const keyed = new Admission(v.space, v.page, '1', other, {
      deviceId: v.page,
      chain: c.certificate.Chain.fromJson(c.text(JSON.stringify(v.chain))),
      issuer: c.statement.Envelope.fromJson(c.text(JSON.stringify(v.statement))),
    } as Registration);
    await expect(
      keyed.membership({ ...head(), ownerKey: c.encodeBinary(other) }, true),
    ).rejects.toThrow();
    expect(verify).toHaveBeenCalledTimes(3);
  } finally {
    verify.mockRestore();
  }
});
it('agrees with the serve on the page a statement is confined to and on the cited revision (#8178)', () => {
  const vector = JSON.parse(
    readFileSync(new URL('../../../contracts/vectors/page-head-v1.json', import.meta.url), 'utf8'),
  ) as {
    statements: { operation: string; payload: string; page: string | null }[];
    citations: { name: string; head: string; pageHead: string; cited: string }[];
  };
  expect(vector.statements.length).toBeGreaterThanOrEqual(14);
  for (const { operation, payload, page } of vector.statements)
    expect(statementPage(c.payload.decode(operation, c.text(payload))), operation).toBe(page);
  expect(vector.citations.length).toBeGreaterThanOrEqual(4);
  const at = (revision: string) => ({ revision: BigInt(revision) }) as c.statement.Head;
  for (const { name, head, pageHead, cited } of vector.citations)
    expect(citedRevision({ head: at(head), pageHead: at(pageHead) }), name).toBe(BigInt(cited));
});

it("keeps a page's head and revision when a statement names only another page (#8178)", async () => {
  // The fixture registration's certificate is valid at this clock.
  vi.useFakeTimers();
  vi.setSystemTime(50);
  const other = '60000000-0000-4000-8000-000000000009';
  try {
    // The first statement enrolls the owner; the second changes the history of `v.page` alone.
    for (const [page, pageHead] of [
      [v.page, 2n],
      [other, 1n],
    ] as const) {
      records.clear();
      const open = () => new Admission(v.space, page, '1', root, admission().registration);
      const a = open();
      await a.membership(head(), true);
      const before = await new Objects(a).revision();
      await a.membership(
        { ...(await secondHead()), statements: (await secondHead()).statements.slice(1) },
        true,
      );
      expect(a.head!.revision).toBe(2n);
      expect(a.pageHead!.revision).toBe(pageHead);
      expect(citedRevision(a)).toBe(pageHead);
      expect((await new Objects(a).revision()) === before).toBe(page === other);
      const restored = open();
      await restored.restore();
      expect(restored.pageHead).toEqual(a.pageHead);
    }
  } finally {
    vi.useRealTimers();
  }
});

it('persists a verified root/log before dependent state, and rejects lower heads/forks', async () => {
  records.clear();
  const a = admission();
  await new Catchup(a, 'private').admit(first(await secondHead()));
  expect(a.head?.revision).toBe(2n);
  expect(records.get(`log:${v.space}`)).toEqual((await secondHead()).statements);
  await expect(
    a.membership(
      {
        ...(await secondHead()),
        statements: [],
        statementHash: c.encodeBinary(new Uint8Array(32)),
      },
      true,
    ),
  ).rejects.toThrow();
  await expect(a.membership({ ...head(), statements: [] }, true)).rejects.toThrow();
  expect(a.head?.revision).toBe(2n);
});
it('rejects duplicate/unknown fields, wrong scope, incomplete logs and stream effects', async () => {
  records.clear();
  const bad = [
    first().replace('"version":1', '"version":1,"version":1'),
    first().replace('"baseline":null', '"baseline":null,"unexpected":true'),
    first().replace(`"page":"${v.page}"`, '"page":"00000000-0000-4000-8000-000000000099"'),
    first({ ...head(), statements: [] }),
    first().replace('"streams":[]', '"streams":[{}]'),
  ];
  for (const frame of bad)
    await expect(new Catchup(admission(), 'private').admit(frame)).rejects.toThrow();
});
it('accepts a valid owner author chain and rejects a forged chain with the same IDs', async () => {
  records.clear();
  vi.useFakeTimers();
  vi.setSystemTime(50);
  try {
    const a = admission();
    await new Catchup(a, 'private').admit(first());
    await a.chains([{ deviceId: v.page, chain: transport(v.chain) }]);
    expect(a.author(v.page, '1')).toEqual(root);
    // Owner-member provenance is exactly an admitted owner-issued chain: an
    // unadmitted device (a bridge or non-owner member has none) never qualifies.
    expect(a.ownerDevice(v.page)).toBe(true);
    expect(a.ownerDevice(v.device)).toBe(false);
    expect(() => a.author(v.device, '1')).toThrow('Fresh membership');
    expect(() => a.author(v.page, '2')).toThrow('Fresh membership');
    const bad = { ...v.chain, issuerSignature: c.encodeBinary(new Uint8Array(64)) };
    await expect(a.chains([{ deviceId: v.page, chain: transport(bad) }])).rejects.toThrow();
    const stranger = { ...v.chain, issuerId: v.device };
    await expect(a.chains([{ deviceId: v.page, chain: transport(stranger) }])).rejects.toThrow();
    expect(a.ownerDevice(v.page)).toBe(true);
  } finally {
    vi.useRealTimers();
  }
});

it('opens the independent device wrap only into a non-extractable HKDF handle', async () => {
  records.clear();
  const key = await crypto.subtle.importKey(
    'pkcs8',
    c.concat(hex('302e020100300506032b656e04220420'), hex(v.recipientSeed)),
    'X25519',
    false,
    ['deriveBits'],
  );
  const envelope = c.wrap.Envelope.fromJson(c.text(JSON.stringify(v.wrap)));
  const enc = await c.RecipientKey.fromHandle(key, envelope.header().recipientKey);
  const a = new Admission(v.space, v.page, '1', root, {
    deviceId: v.device,
    keys: { enc },
  } as Registration);
  await a.membership(await secondHead(), true);
  await a.wraps([transport(v.wrap)]);
  expect(a.root?.extractable).toBe(false);
  await expect(crypto.subtle.exportKey('raw', a.root!)).rejects.toThrow();
  const proof = new Uint8Array(
    await crypto.subtle.deriveBits(
      { name: 'HKDF', hash: 'SHA-256', salt: new Uint8Array(), info: c.text('proof') },
      a.root!,
      256,
    ),
  );
  expect(c.equal(proof, await c.hkdf(hex(v.epochKey), c.text('proof')))).toBe(true);
  await expect(
    a.wraps([transport({ ...v.wrap, signature: c.encodeBinary(new Uint8Array(64)) })]),
  ).rejects.toThrow();
});

it('reads only the exact revoked-device cut, not replacement checkpoints or offline tails', async () => {
  records.clear();
  vi.useFakeTimers();
  vi.setSystemTime(50);
  try {
    const a = admission();
    await new Catchup(a, 'private').admit(first(await secondHead()));
    await a.chains([{ deviceId: v.page, chain: transport(v.chain) }]);
    a.root = await crypto.subtle.importKey('raw', hex(v.epochKey), 'HKDF', false, ['deriveBits']);
    const signer = await crypto.subtle.importKey(
      'pkcs8',
      c.concat(hex('302e020100300506032b657004220420'), hex(v.seed)),
      'Ed25519',
      false,
      ['sign'],
    );
    const prefix = new Uint8Array(32).fill(4),
      ctx: c.Context = {
        space: v.space,
        page: v.page,
        epoch: '1',
        authorDevice: v.page,
        kind: 'checkpoint',
        namespace: 'content',
        membershipRevision: '1',
        streamSeq: '4',
        prevHash: prefix,
      };
    const seal = (context: c.Context) =>
      c.Envelope.seal(context, hex(v.epochKey), signer, new Uint8Array([255]));
    const cp = await seal(ctx),
      own = await seal({ ...ctx, namespace: 'own' });
    const five = await seal({ ...ctx, kind: 'update', streamSeq: '5' });
    const six = await seal({
      ...ctx,
      kind: 'update',
      namespace: 'own',
      streamSeq: '6',
      prevHash: await five.hash(),
    });
    const cuts = await Promise.all(
      [
        ['content', cp, five],
        ['own', own, six],
      ].map(async ([namespace, checkpoint, tail]) => {
        const cp = checkpoint as c.Envelope,
          t = tail as c.Envelope;
        return {
          pageId: v.page,
          epoch: '1',
          namespace,
          cut: c.encodeBinary(
            c.streamCut.input({
              streamId: v.page,
              namespace: namespace as string,
              checkpointHash: await cp.hash(),
              checkpointSeq: '4',
              tailHeadSeq: c.decodeHeader(t.header()).context.streamSeq,
              tailHeadHash: await t.hash(),
            }),
          ),
        };
      }),
    );
    const payload = c.text(JSON.stringify({ deviceId: v.page, cuts }));
    const input = c.statement.input({
      space: v.space,
      operation: 'device.revoke',
      revision: '3',
      previousHash: a.head!.hash,
      payloadDigest: await c.digest(payload),
    });
    const revoked = c.statement.Envelope.fromJson(
      c.text(
        JSON.stringify({
          statement: c.encodeBinary(input),
          payload: c.encodeBinary(payload),
          signature: c.encodeBinary(await c.sign(signer, input)),
        }),
      ),
    );
    await a.membership(
      {
        revision: '3',
        statementHash: c.encodeBinary(await revoked.hash()),
        ownerKey: c.encodeBinary(root),
        statements: [c.encodeBinary(revoked.toJson())],
        more: false,
      },
      true,
    );
    const entry = async (e: c.Envelope) => ({
      seq: c.decodeHeader(e.header()).context.streamSeq,
      envelopeHash: c.encodeBinary(await e.hash()),
      envelope: c.encodeBinary(e.toBytes()),
    });
    const objects = new Objects(a);
    await objects.admit(v.page, await entry(cp), 'checkpoint', 'content');
    await objects.admit(v.page, await entry(own), 'checkpoint', 'own');
    expect(() => objects.finish()).toThrow();
    await objects.admit(v.page, await entry(five));
    await objects.admit(v.page, await entry(six));
    objects.finish();
    await expect(
      new Objects(a).admit(v.page, await entry(await seal(ctx)), 'checkpoint', 'content'),
    ).rejects.toThrow();
    await expect(
      objects.admit(
        v.page,
        await entry(
          await seal({ ...ctx, kind: 'update', streamSeq: '7', prevHash: await six.hash() }),
        ),
      ),
    ).rejects.toThrow();
    await expect(
      objects.admit(
        v.page,
        await entry(
          await seal({
            ...ctx,
            kind: 'update',
            streamSeq: '7',
            membershipRevision: '3',
            prevHash: await six.hash(),
          }),
        ),
      ),
    ).rejects.toThrow();
    expect(() => a.author(v.page, '1')).toThrow();
  } finally {
    vi.useRealTimers();
  }
});

// Independent root-signed fixture, using only the authority vector's public seed.
async function largeStatement(
  revision = '2',
  previousHash = hex(v.statementHash),
  titleSize = 250 * 1024,
) {
  const signer = await crypto.subtle.importKey(
    'pkcs8',
    c.concat(hex('302e020100300506032b657004220420'), hex(v.seed)),
    'Ed25519',
    false,
    ['sign'],
  );
  const value = {
    pageId: v.page,
    epoch: '2',
    cuts: [],
    wraps: [],
    baseline: {
      pageId: v.page,
      epoch: '2',
      membershipRevision: revision,
      title: 'x'.repeat(titleSize),
      sourceDigest: c.encodeBinary(new Uint8Array(32)),
      baselineCommitment: c.encodeBinary(new Uint8Array(32)),
      objectEnvelopeHash: c.encodeBinary(new Uint8Array(32)),
    },
  };
  const payload = c.text(JSON.stringify(value)),
    input = c.statement.input({
      space: v.space,
      operation: 'epoch.advance',
      revision,
      previousHash,
      payloadDigest: await c.digest(payload),
    });
  const wire = {
    statement: c.encodeBinary(input),
    payload: c.encodeBinary(payload),
    signature: c.encodeBinary(await c.sign(signer, input)),
  };
  // Preserve transport spelling, including whitespace, rather than reserializing.
  const bytes = c.text('\n' + JSON.stringify(wire, null, 1) + '\n'),
    envelope = c.statement.Envelope.fromJson(bytes);
  return { bytes, hash: c.encodeBinary(await envelope.hash()), wire };
}
const scope = { version: 1, space: v.space, page: v.page, epoch: '1' };
function reference(hash: string, later = false, targetHash = hash) {
  const membership = { statements: [{ statementHash: hash }], more: false };
  return {
    ...scope,
    type: 'catchup',
    streams: [],
    more: true,
    ...(later
      ? { membership }
      : {
          baseline: null,
          membershipHead: {
            ...head(),
            ...membership,
            revision: '2',
            statementHash: targetHash,
          },
        }),
  };
}
function chunks(bytes: Uint8Array, hash: string) {
  const count = Math.ceil(bytes.length / 32768);
  return Array.from({ length: count }, (_, index) => ({
    ...scope,
    type: 'chunk',
    statementHash: hash,
    index,
    count,
    bytes: c.encodeBinary(bytes.slice(index * 32768, (index + 1) * 32768)),
  }));
}
it('admits fresh/later and resumed/first statement references only after exact verified reassembly', async () => {
  const f = await largeStatement();
  expect(f.bytes.length).toBeGreaterThan(64 * 1024);
  expect(chunks(f.bytes, f.hash).length).toBeGreaterThan(8);
  expect(f.bytes).not.toEqual(c.statement.Envelope.fromJson(f.bytes).toJson());
  for (const later of [false, true]) {
    records.clear();
    const a = admission(),
      catchup = new Catchup(a, 'private'),
      frames = new Frames(a);
    try {
      if (later)
        await catchup.admit(first({ ...head(), revision: '2', statementHash: f.hash, more: true }));
      else await a.membership(head(), true);
      const before = records.get(`log:${v.space}`);
      expect(frames.receive(JSON.stringify(reference(f.hash, later)))).toBeNull();
      for (const [index, chunk] of chunks(f.bytes, f.hash).entries()) {
        const complete = frames.receive(JSON.stringify(chunk));
        if (index + 1 < chunk.count) {
          expect(complete).toBeNull();
          expect(a.head?.revision).toBe(1n);
          expect(records.get(`log:${v.space}`)).toEqual(before);
        } else {
          expect(complete).not.toBeNull();
          await catchup.admitValue(complete);
        }
      }
      expect(a.head?.revision).toBe(2n);
      expect(c.encodeBinary(a.head!.hash)).toBe(f.hash);
      expect(records.get(`log:${v.space}`)).toEqual([raw, c.encodeBinary(f.bytes)]);
      vi.useFakeTimers();
      vi.setSystemTime(50);
      const restored = admission();
      await restored.restore();
      expect(restored.head).toEqual(a.head);
    } finally {
      frames.close();
      vi.useRealTimers();
    }
  }
});
it('rejects signed-chain, payload, signature, reference and target substitutions without publishing or persisting', async () => {
  const valid = await largeStatement(),
    wrongPrevious = await largeStatement('2', new Uint8Array(32)),
    wrongRevision = await largeStatement('3');
  const payload = JSON.parse(c.decodeText(c.binary(valid.wire.payload, c.payload.MAX_BYTES)));
  payload.baseline.title = 'y' + payload.baseline.title.slice(1);
  const changedPayload = c.text(JSON.stringify({ ...valid.wire, payload: transport(payload) }));
  const forged = c.text(
    JSON.stringify({ ...valid.wire, signature: c.encodeBinary(new Uint8Array(64)) }),
  );
  const forgedHash = c.encodeBinary(await c.statement.Envelope.fromJson(forged).hash());
  for (const [bytes, hash, target] of [
    [valid.bytes, c.encodeBinary(new Uint8Array(32)), valid.hash],
    [changedPayload, valid.hash, valid.hash],
    [forged, forgedHash, forgedHash],
    [wrongPrevious.bytes, wrongPrevious.hash, wrongPrevious.hash],
    [wrongRevision.bytes, wrongRevision.hash, wrongRevision.hash],
    [valid.bytes, valid.hash, c.encodeBinary(new Uint8Array(32))],
  ] as [Uint8Array, string, string][]) {
    records.clear();
    const a = admission();
    await a.membership(head(), true);
    const before = a.head,
      durable = records.get(`log:${v.space}`),
      frames = new Frames(a);
    try {
      frames.receive(JSON.stringify(reference(hash, false, target)));
      let complete = null;
      for (const chunk of chunks(bytes, hash)) complete = frames.receive(JSON.stringify(chunk));
      await expect(new Catchup(a, 'private').admitValue(complete)).rejects.toThrow();
      expect(a.head).toEqual(before);
      expect(records.get(`log:${v.space}`)).toEqual(durable);
      // Rejection did not corrupt the candidate target or previous head.
      await a.membership({ ...head(), statements: [] }, true);
    } finally {
      frames.close();
    }
  }
});
it('retains the previous head when a durable prefix conflicts or persistence fails', async () => {
  const f = await largeStatement();
  for (const failure of ['prefix', 'write']) {
    records.clear();
    const a = admission();
    await a.membership(head(), true);
    if (failure === 'prefix') records.set(`log:${v.space}`, ['fork']);
    else failWrite = true;
    const before = records.get(`log:${v.space}`),
      frames = new Frames(a);
    try {
      frames.receive(JSON.stringify(reference(f.hash)));
      let complete = null;
      for (const chunk of chunks(f.bytes, f.hash)) complete = frames.receive(JSON.stringify(chunk));
      await expect(new Catchup(a, 'private').admitValue(complete)).rejects.toThrow();
      expect(a.head?.revision).toBe(1n);
      expect(records.get(`log:${v.space}`)).toEqual(before);
    } finally {
      frames.close();
      failWrite = false;
    }
  }
});
it('stages an entire inline page and refuses unassembled references', async () => {
  records.clear();
  const a = admission(),
    second = await secondHead(),
    forged = JSON.parse(c.decodeText(successor.toJson()));
  forged.signature = c.encodeBinary(new Uint8Array(64));
  await expect(
    a.membership({ ...second, statements: [raw, transport(forged)] }, true),
  ).rejects.toThrow();
  expect(a.head).toBeNull();
  expect(records.get(`log:${v.space}`)).toBeUndefined();
  await expect(
    a.membership({ ...head(), statements: [{ statementHash: head().statementHash }] }, true),
  ).rejects.toThrow();
  expect(a.head).toBeNull();
});
it('rejects statement identity, order, bounds and interleaving, discarding partial assemblies', async () => {
  const f = await largeStatement(),
    part = chunks(f.bytes, f.hash)[0];
  expect(STATEMENT_ENVELOPE_BYTES).toBe(1_051_989);
  for (const change of [
    { epoch: '2' },
    { space: 'wrong' },
    { page: v.device },
    { statementHash: c.encodeBinary(new Uint8Array(32)) },
    { objectId: 'a'.repeat(64) },
    { envelopeHash: f.hash },
    { extra: true },
    { index: 1 },
    { index: -1 },
    { index: 0.5 },
    { count: 0 },
    { count: 34 },
    { count: 1.5 },
    { bytes: '' },
    { bytes: c.encodeBinary(new Uint8Array(1)) },
  ]) {
    const frames = new Frames(admission());
    frames.receive(JSON.stringify(reference(f.hash)));
    expect(() => frames.receive(JSON.stringify({ ...part, ...change }))).toThrow();
    expect(() => frames.receive(JSON.stringify(part))).toThrow();
    frames.close();
  }
  for (const malformed of [
    {
      ...reference(f.hash),
      membershipHead: { ...head(), statements: [{ statementHash: f.hash }, raw] },
    },
    {
      ...reference(f.hash),
      baseline: raw,
      baselineObject: { envelopeHash: f.hash, envelope: { objectId: 'a'.repeat(64) } },
    },
    {
      ...reference(f.hash),
      membershipHead: { ...head(), statements: [{ statementHash: f.hash, extra: true }] },
    },
    { ...reference(f.hash), wraps: [] },
  ]) {
    const frames = new Frames(admission());
    expect(() => frames.receive(JSON.stringify(malformed))).toThrow();
    frames.close();
  }
  const frames = new Frames(admission());
  frames.receive(JSON.stringify(reference(f.hash)));
  frames.receive(JSON.stringify(part));
  expect(() =>
    frames.receive(JSON.stringify({ ...part, index: 1, count: part.count + 1 })),
  ).toThrow();
  frames.receive(JSON.stringify(reference(f.hash)));
  expect(() => frames.receive(first())).toThrow();
  frames.close();
});
it('enforces the aggregate statement cap, never times out and cleans up on close', async () => {
  const f = await largeStatement(),
    frames = new Frames(admission());
  try {
    frames.receive(JSON.stringify(reference(f.hash)));
    const oversized = chunks(new Uint8Array(STATEMENT_ENVELOPE_BYTES + 1), f.hash);
    for (const part of oversized.slice(0, -1)) frames.receive(JSON.stringify(part));
    expect(() => frames.receive(JSON.stringify(oversized.at(-1)))).toThrow();
    vi.useFakeTimers();
    // No deadline: the acquisition waits through minutes of silence and then completes.
    frames.receive(JSON.stringify(reference(f.hash)));
    const parts = chunks(f.bytes, f.hash);
    let done: Record<string, unknown> | null = null;
    for (const part of parts) {
      await vi.advanceTimersByTimeAsync(60_000);
      done = frames.receive(JSON.stringify(part));
    }
    expect(done).not.toBeNull();
    // Closing drops the acquisition, so a later part is refused.
    frames.receive(JSON.stringify(reference(f.hash)));
    frames.close();
    expect(() => frames.receive(JSON.stringify(parts[0]))).toThrow();
  } finally {
    frames.close();
    vi.useRealTimers();
  }
});

it('uses the signed sealed epoch cut before a later revoke, never unsealed or beyond-cut history', async () => {
  records.clear();
  const signer = hex(v.public);
  for (const value of v.sealedHistoryCases) {
    // Each independent signed-log vector has its own durable browser state.
    records.clear();
    const a = admission(),
      log = value.log.map((raw: unknown) =>
        c.statement.Envelope.fromJson(c.text(JSON.stringify(raw))),
      ),
      latest = log.at(-1)!;
    await a.membership(
      {
        revision: String(log.length),
        statementHash: c.encodeBinary(await latest.hash()),
        ownerKey: c.encodeBinary(signer),
        statements: log.map((entry: c.statement.Envelope) => c.encodeBinary(entry.toJson())),
        more: false,
      },
      true,
    );
    await a.chains([{ deviceId: v.page, chain: transport(value.chain) }]);
    a.root = await crypto.subtle.importKey('raw', hex(v.epochKey), 'HKDF', false, ['deriveBits']);
    const admitted = new Objects(a).admit(
      v.page,
      {
        seq: value.seq,
        envelopeHash: value.envelopeHash,
        // The frozen receipt is v1 JSON; the browser admits the v2 form (#5876).
        envelope: c.encodeBinary(
          c.Envelope.fromJson(c.text(JSON.stringify(value.receipt))).toBytes(),
        ),
      },
      value.kind,
      'own',
    );
    if (value.admitted) {
      expect((await admitted)?.update).toEqual(c.binary(value.plaintext, 128));
    } else await expect(admitted).rejects.toThrow();
    a.closeKeys();
  }
});

it('admits archived reads from signed policy while writes and deleted reads stay refused', async () => {
  records.clear();
  vi.useFakeTimers();
  vi.setSystemTime(50);
  try {
    const a = admission();
    await a.membership(head(), true);
    await a.chains([{ deviceId: v.page, chain: transport(v.chain) }]);
    const signer = await crypto.subtle.importKey(
      'pkcs8',
      c.concat(hex('302e020100300506032b657004220420'), hex(v.seed)),
      'Ed25519',
      false,
      ['sign'],
    );
    for (const operation of ['page.share', 'page.archive', 'page.delete'] as const) {
      const payload = c.text(
        JSON.stringify(
          operation === 'page.share'
            ? { pageId: v.page, epoch: '1', mode: 'private' }
            : { pageId: v.page },
        ),
      );
      const revision = (a.head!.revision + 1n).toString();
      const input = c.statement.input({
        space: v.space,
        operation,
        revision,
        previousHash: a.head!.hash,
        payloadDigest: await c.digest(payload),
      });
      const envelope = c.statement.Envelope.fromJson(
        c.text(
          JSON.stringify({
            statement: c.encodeBinary(input),
            payload: c.encodeBinary(payload),
            signature: c.encodeBinary(await c.sign(signer, input)),
          }),
        ),
      );
      await a.membership(
        {
          revision,
          statementHash: c.encodeBinary(await envelope.hash()),
          ownerKey: c.encodeBinary(root),
          statements: [c.encodeBinary(envelope.toJson())],
          more: false,
        },
        true,
      );
      if (operation === 'page.share') {
        expect(a.archived).toBe(false);
        expect(() => a.validateRead('private')).not.toThrow();
        continue;
      }
      expect(a.archived).toBe(true);
      expect(() => a.validatePage('private')).toThrow('Page unavailable');
      if (operation === 'page.archive') expect(() => a.validateRead('private')).not.toThrow();
      else expect(() => a.validateRead('private')).toThrow('Page unavailable');
    }
  } finally {
    vi.useRealTimers();
  }
});

it('admits independent restore histories, rejects invalid histories before persistence, and keeps historical write cuts', async () => {
  const corpus = JSON.parse(
    readFileSync(new URL('../../../contracts/vectors/unarchive-v1.json', import.meta.url), 'utf8'),
  );
  vi.useFakeTimers();
  vi.setSystemTime(50);
  try {
    for (const sample of corpus.cases) {
      records.clear();
      const a = new Admission(corpus.space, corpus.page, '1', hex(corpus.public), {
        deviceId: corpus.page,
      } as Registration);
      const last = c.statement.Envelope.fromJson(c.text(JSON.stringify(sample.log.at(-1))));
      const membership = {
        revision: String(sample.log.length),
        statementHash: c.encodeBinary(await last.hash()),
        ownerKey: c.encodeBinary(hex(corpus.public)),
        statements: sample.log.map(transport),
        more: false,
      };
      if (!sample.admitted) {
        await expect(a.membership(membership, true), sample.name).rejects.toThrow();
        expect(a.head, sample.name).toBeNull();
        expect(records.get(`log:${corpus.space}`), sample.name).toBeUndefined();
        continue;
      }
      await a.membership(membership, true);
      await a.chains([{ deviceId: corpus.page, chain: transport(corpus.chain) }]);
      expect(a.archived, sample.name).toBe(sample.archived);
      if (sample.archived || sample.deleted) expect(() => a.validatePage('private')).toThrow();
      else expect(() => a.validatePage('private')).not.toThrow();
      if (sample.deleted) expect(() => a.validateRead('private')).toThrow();
      else expect(() => a.validateRead('private')).not.toThrow();
      for (const [index, writable] of sample.writable.entries()) {
        const context: c.Context = {
          space: corpus.space,
          page: corpus.page,
          epoch: '1',
          authorDevice: corpus.page,
          kind: 'update',
          namespace: 'own',
          membershipRevision: String(index + 1),
          streamSeq: '1',
          prevHash: new Uint8Array(32),
        };
        const read = () => a.readAuthor(context, new Uint8Array(32));
        if (writable) expect(read, `${sample.name} at ${index + 1}`).not.toThrow();
        else expect(read, `${sample.name} at ${index + 1}`).toThrow();
      }
    }
  } finally {
    vi.useRealTimers();
  }
});
