// Only one person and the service token of one Mac enter. Cloudflare Access signs who it
// let in, and each request proves it here again: without it nothing is answered.
const host = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.cloudflareaccess\.com$/;
const client = /^[a-f0-9]{32}\.access$/;
const HOUR = 3600000;
// A sender's unknown key asks for the keys again at most once in this time.
const MINUTE = 60000;
const encoder = new TextEncoder();
// Longer than one fetch of the keys may take.
const PATIENCE = 6000;
let known = { team: '', keys: new Map(), at: 0, asked: [] };
// The fetch that is under way, for all who wait for the same keys.
let asking;

/** Whether the deployment says who may enter. Nobody does until then. */
export function guarded(env) {
  return (
    host.test(env.ACCESS_TEAM) &&
    /^[a-f0-9]{64}$/.test(env.ACCESS_AUD) &&
    /^[^\s@]+@[^\s@]+$/.test(env.ACCESS_PERSON) &&
    client.test(env.ACCESS_OWNER)
  );
}

function decode(part) {
  return Uint8Array.from(atob(part.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0));
}
function read(part) {
  const value = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(decode(part)));
  if (value === null || typeof value !== 'object') throw Error('not an object');
  return value;
}

/** How a page knows the person of these settings. Another one is somebody else. */
export async function personHash(env) {
  const said = encoder.encode('tmt-colab-person-v1\n' + env.ACCESS_PERSON.toLowerCase());
  return new Uint8Array(await crypto.subtle.digest('SHA-256', said)).toHex();
}
/** What was let in under these settings stands only as long as they do. */
export function settings(env) {
  return JSON.stringify([
    env.ACCESS_TEAM,
    env.ACCESS_AUD,
    env.ACCESS_PERSON,
    env.OWNER_SHA256,
    env.REGISTRATION,
  ]);
}

async function fetched(team, now) {
  const answer = await fetch('https://' + team + '/cdn-cgi/access/certs', {
    redirect: 'manual',
    signal: AbortSignal.timeout(5000),
  });
  if (answer.status !== 200) throw Error('no keys');
  const { keys } = await answer.json();
  const found = new Map();
  for (const { kid, kty, n, e } of keys.slice(0, 8)) {
    if (typeof kid !== 'string' || kty !== 'RSA') continue;
    const rsa = { name: 'RSASSA-PKCS1-v1_5', hash: 'SHA-256' };
    found.set(kid, await crypto.subtle.importKey('jwk', { kty, n, e }, rsa, false, ['verify']));
  }
  known = { ...known, team, keys: found, at: now };
}
/** Waits for a fetch that may belong to another request. Whether it came to an end:
 * one whose request was cut off never does, so nobody waits for it without a limit. */
async function ended(done) {
  let timer;
  const late = new Promise((resolve) => (timer = setTimeout(resolve, PATIENCE, false)));
  try {
    return await Promise.race([done.then(() => true), late]);
  } finally {
    clearTimeout(timer);
  }
}
async function key(team, kid, now) {
  const fresh = () => known.team === team && now - known.at < HOUR;
  // What another request began can end with that request, so it is asked for once more.
  for (let again = true; ; again = false) {
    // Several requests can find the keys missing at once. One that names a key
    // which nobody knows cannot make the next one ask again.
    const asked = known.asked.filter((at) => now - at < MINUTE);
    if (fresh() ? known.keys.has(kid) || asked.length > 0 : asked.length >= 20) break;
    let one = asking;
    const mine = one?.team !== team;
    if (mine) {
      known.asked = [...asked, now];
      one = asking = { team, done: fetched(team, now) };
    }
    try {
      if ((await ended(one.done)) || mine || !again) break;
    } catch (e) {
      if (mine || !again) throw e;
    } finally {
      if (asking === one) asking = undefined;
    }
  }
  return fresh() ? known.keys.get(kid) : undefined;
}

/** Who sent this request, 'person' or 'owner', and until when that
 * stands, in milliseconds. Nothing for everybody else, and when in doubt. */
export async function entered(req, env, now = Date.now()) {
  try {
    if (!guarded(env)) return;
    const token = req.headers.get('Cf-Access-Jwt-Assertion') ?? '';
    const parts = token.split('.');
    if (token.length > 8192 || parts.length !== 3) return;
    const head = read(parts[0]);
    if (head.alg !== 'RS256' || typeof head.kid !== 'string' || head.crit !== undefined) return;
    const signer = await key(env.ACCESS_TEAM, head.kid, now);
    const said = encoder.encode(parts[0] + '.' + parts[1]);
    if (
      !signer ||
      !(await crypto.subtle.verify(signer.algorithm.name, signer, decode(parts[2]), said))
    )
      return;
    const { iss, aud, type, exp, nbf, email, common_name: service, sub } = read(parts[1]);
    if (
      iss !== 'https://' + env.ACCESS_TEAM ||
      !(Array.isArray(aud) ? aud : [aud]).includes(env.ACCESS_AUD) ||
      type !== 'app' ||
      !Number.isFinite(exp) ||
      exp * 1000 <= now ||
      (nbf !== undefined && !(Number.isFinite(nbf) && nbf * 1000 <= now + MINUTE))
    )
      return;
    const until = exp * 1000;
    if (service !== undefined) {
      if (email !== undefined || sub) return;
      if (service === env.ACCESS_OWNER) return { who: 'owner', until };
      return;
    }
    if (typeof email === 'string' && email.toLowerCase() === env.ACCESS_PERSON.toLowerCase())
      return { who: 'person', until };
  } catch {
    // Not a token, or no keys: nobody enters.
  }
}
