/** A door that admits one reader link, without any server. */
import { readFileSync } from 'node:fs';
import { vi } from 'vite-plus/test';
import * as c from '@tmt/colab-client';
import { parseReaderFragment } from '../src/reader-link.js';

export const vector = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/authority-v1.json', import.meta.url), 'utf8'),
);
export const hex = (s: string) => Uint8Array.from(s.match(/../g) ?? [], (n) => parseInt(n, 16));

export const fields = {
  v: '1',
  space: vector.space as string,
  page: vector.page as string,
  link: vector.linkId as string,
  rev: '4',
  st: c.encodeBinary(new Uint8Array(32).fill(9)),
  seed: c.encodeBinary(new Uint8Array(32).fill(7)),
  root: c.encodeBinary(hex(vector.public)),
  role: 'viewer',
};
/** The link to the vector's page, with this role. */
export const linkedPage = (role: string) =>
  parseReaderFragment('#' + new URLSearchParams({ ...fields, role }).toString());
// A door that answers the challenge and presents `ownerKey`; any later request fails.
export const readerDoor = (ownerKey = hex(vector.public)) =>
  vi.fn(async (input: URL | string, init?: RequestInit) => {
    const url = String(input);
    const json = (value: unknown) => new Response(JSON.stringify(value));
    if (url.endsWith('api/readers/challenge')) {
      const body = JSON.parse(String(init?.body));
      const chain = c.certificate.Chain.fromJson(c.binary(body.chain, 65536));
      return json({
        challengeId: '50000000-0000-4000-8000-000000000001',
        nonce: c.encodeBinary(new Uint8Array(32)),
        space: vector.space,
        page: vector.page,
        epoch: '1',
        chainDigest: c.encodeBinary(await chain.digest()),
        expiresAt: Date.now() + 60_000,
      });
    }
    if (url.endsWith('api/readers/session')) {
      return json({
        principal: '40000000-0000-4000-8000-000000000001',
        token: c.encodeBinary(new Uint8Array(32)),
        space: vector.space,
        page: vector.page,
        epoch: '1',
        ownerKey: c.encodeBinary(ownerKey),
        expiresAt: Date.now() + 60_000,
      });
    }
    throw new Error('No further request is expected');
  });
