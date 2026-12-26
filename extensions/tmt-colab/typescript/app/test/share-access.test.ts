import { createHmac, createSign, generateKeyPairSync } from 'node:crypto';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vite-plus/test';

const TEAM = 'trial.cloudflareaccess.com';
const env = {
  ACCESS_TEAM: TEAM,
  ACCESS_AUD: 'a'.repeat(64),
  ACCESS_PERSON: 'Person@example.com',
  ACCESS_OWNER: `${'1'.repeat(32)}.access`,
  ACCESS_AGENT: `${'2'.repeat(32)}.access`,
};
const pair = () => generateKeyPairSync('rsa', { modulusLength: 2048 });
const [ours, next, foreign] = [pair(), pair(), pair()];
const NOW = Date.UTC(2026, 11, 26);
const seconds = NOW / 1000;
const encode = (value: unknown) => Buffer.from(JSON.stringify(value)).toString('base64url');
const person = {
  type: 'app',
  aud: [env.ACCESS_AUD],
  iss: `https://${TEAM}`,
  iat: seconds,
  nbf: seconds,
  exp: seconds + 600,
  email: 'person@example.com',
  sub: 'someone',
};
const { email: _email, nbf: _nbf, ...machine } = person;
const service = (id: string) => ({ ...machine, common_name: id, sub: '' });
const sign = (claims: object, key = ours, head: object = {}) => {
  const body = `${encode({ alg: 'RS256', kid: 'one', ...head })}.${encode(claims)}`;
  return `${body}.${createSign('SHA256').update(body).sign(key.privateKey, 'base64url')}`;
};

type Entered = (
  req: Request,
  given: object,
  now: number,
) => Promise<{ who: string; until: number } | undefined>;
let entered: Entered;
let served: Record<string, typeof ours>;
const answer = async (_url: string) =>
  Response.json({
    keys: Object.entries(served).map(([kid, { publicKey }]) => ({
      ...publicKey.export({ format: 'jwk' }),
      kid,
    })),
  });
const certs = vi.fn(answer);
const enters = (token: string | undefined, given: object = env, now = NOW) =>
  entered(
    new Request('https://pages.example.workers.dev/', {
      headers: token === undefined ? {} : { 'Cf-Access-Jwt-Assertion': token },
    }),
    given,
    now,
  );

beforeEach(async () => {
  served = { one: ours };
  certs.mockReset().mockImplementation(answer);
  vi.stubGlobal('fetch', certs);
  vi.resetModules();
  // @ts-expect-error The Worker is plain JavaScript.
  ({ entered } = (await import('../../../worker/access.mjs')) as { entered: Entered });
});
afterEach(() => vi.unstubAllGlobals());

describe('who may enter a closed trial', () => {
  it('is one person and two service tokens, until their sign-in ends', async () => {
    const until = NOW + 600_000;
    expect(await enters(sign(person))).toEqual({ who: 'person', until });
    expect(await enters(sign(service(env.ACCESS_OWNER)))).toEqual({ who: 'owner', until });
    expect(await enters(sign(service(env.ACCESS_AGENT)))).toEqual({ who: 'agent', until });
    expect(certs.mock.calls).toEqual([[`https://${TEAM}/cdn-cgi/access/certs`, expect.anything()]]);
  });

  const claims: Record<string, object> = {
    'another person': { ...person, email: 'other@example.com' },
    nobody: { ...person, email: undefined },
    'another service token': service(`${'3'.repeat(32)}.access`),
    'a service token that also names a person': {
      ...service(env.ACCESS_OWNER),
      email: person.email,
    },
    'another issuer': { ...person, iss: 'https://other.cloudflareaccess.com' },
    'another audience': { ...person, aud: ['b'.repeat(64)] },
    'no audience': { ...person, aud: undefined },
    'a sign-in to the team alone': { ...person, type: 'org' },
    'one that has ended': { ...person, exp: seconds },
    'one without an end': { ...person, exp: undefined },
    'one with an end in words': { ...person, exp: 'tomorrow' },
    'one that begins later': { ...person, nbf: seconds + 120 },
  };
  it.each(Object.entries(claims))('is not %s', async (_name, claim) => {
    expect(await enters(sign(claim))).toBeUndefined();
  });

  it('needs a signature by a key of the team, of the one kind it uses', async () => {
    const [head, body, signature] = sign(person).split('.');
    const pem = ours.publicKey.export({ type: 'spki', format: 'pem' });
    const shared = `${encode({ alg: 'HS256', kid: 'one' })}.${body}`;
    for (const token of [
      undefined,
      '',
      'x.y.z',
      sign(person, foreign),
      `${head}.${encode({ ...person, exp: seconds + 9999 })}.${signature}`,
      `${head}.${body}.`,
      `${encode({ alg: 'none', kid: 'one' })}.${body}.`,
      `${encode({ alg: 'none', kid: 'one' })}.${body}.${signature}`,
      `${shared}.${createHmac('sha256', pem).update(shared).digest('base64url')}`,
      sign(person, ours, { kid: 'two' }),
      sign(person, ours, { kid: undefined }),
      `${sign(person)}.more`,
      `${sign(person)}${'A'.repeat(8192)}`,
    ])
      expect(await enters(token), String(token).slice(0, 80)).toBeUndefined();
    expect(await enters(sign(person))).toBeDefined();
  });

  it.each(Object.keys(env))('is nobody while %s is missing or wrong', async (name) => {
    for (const value of [undefined, '', 'x'])
      expect(await enters(sign(person), { ...env, [name]: value })).toBeUndefined();
    expect(certs).not.toHaveBeenCalled();
  });
  it('is nobody while both service tokens are the same one', async () => {
    expect(await enters(sign(person), { ...env, ACCESS_AGENT: env.ACCESS_OWNER })).toBeUndefined();
  });

  it('takes a new key after one look, and an unknown one costs no more than that', async () => {
    expect(await enters(sign(person))).toBeDefined();
    const later = NOW + 120_000;
    for (let n = 0; n < 50; n++)
      expect(await enters(sign(person, foreign, { kid: `k${n}` }), env, later)).toBeUndefined();
    expect(certs).toHaveBeenCalledTimes(2);
    served = { one: ours, two: next };
    expect(await enters(sign(person, next, { kid: 'two' }), env, later + 61_000)).toBeDefined();
    expect(certs).toHaveBeenCalledTimes(3);
  });

  it('forgets a key within an hour, and lets nobody in without keys', async () => {
    const long = { ...person, exp: seconds + 86_400 };
    expect(await enters(sign(long))).toBeDefined();
    served = { two: next };
    expect(await enters(sign(long), env, NOW + 3_599_000)).toBeDefined();
    expect(await enters(sign(long), env, NOW + 3_600_000)).toBeUndefined();
    certs.mockRejectedValue(new Error('offline'));
    const night = NOW + 10_000_000;
    for (let n = 0; n < 50; n++)
      expect(await enters(sign(long, next, { kid: 'two' }), env, night)).toBeUndefined();
    expect(certs.mock.calls.length).toBeLessThanOrEqual(22);
  });
});
