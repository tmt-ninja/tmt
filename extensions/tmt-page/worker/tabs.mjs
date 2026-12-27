import { Bridge } from './bridge.mjs';
import { settings as currentSettings } from './access.mjs';
import { allowance } from './limits.mjs';

export function authenticate(db, page, person) {
  const r = db.run(page, 'check', { person });
  return r.status === 200 ? r : null;
}
/** Whether a person's grant of this page has not ended. */
export function stands(db, address) {
  return (
    db.rows("SELECT 1 FROM addresses WHERE id=? AND kind='person' AND ended=0", address).length ===
    1
  );
}

// However long a sign-in lasts, a connection asks for it again after this time.
const LASTS = 900000;
/** Takes the socket of a person that the Worker let in. */
export async function sockets(page, db, id, { person, settings, until: signed }) {
  const refuse = (status) => new Response(null, { status });
  if (!db.live()) return refuse(401);
  const until = Math.min(signed, Date.now() + LASTS);
  if (!(until > Date.now())) return refuse(403);
  // The alarm is there first: a socket never stands without its end.
  await page.wake(until);
  const grant = db.live() && authenticate(db, id, person);
  const session = { id, address: grant?.address, person, settings, until };
  if (!grant || !live(page, db, session)) return refuse(401);
  if (!page.admit(grant.address)) return refuse(429);
  if (page.ctx.getWebSockets().length >= 32) return refuse(503);
  const [client, ws] = Object.values(new WebSocketPair());
  page.ctx.acceptWebSocket(ws);
  ws.serializeAttachment(session);
  return new Response(null, {
    status: 101,
    webSocket: client,
    headers: { 'Sec-WebSocket-Protocol': 'colab-guest-v1', 'Cache-Control': 'no-store' },
  });
}
/** Ends the connections whose time is over, and returns when the next one ends. */
export function sweep(ctx) {
  let next;
  for (const ws of ctx.getWebSockets()) {
    if (ws.readyState !== WebSocket.OPEN) continue;
    const { until } = ws.deserializeAttachment();
    if (until <= Date.now()) ws.close(1008);
    else next = Math.min(next ?? until, until);
  }
  return next;
}
/** Ends the connections of one address or of all, except those under these settings. */
export function close(ctx, address, settings) {
  for (const ws of ctx.getWebSockets()) {
    const a = ws.deserializeAttachment();
    if ((!address || a?.address === address) && (!settings || a?.settings !== settings))
      ws.close(1008);
  }
}
const encoder = new TextEncoder();
function frame(ws, type, raw) {
  const data = encoder.encode(raw),
    size = 32768,
    count = Math.ceil(data.length / size);
  for (let i = 0; i < count; i++) {
    const bytes = data
      .subarray(i * size, (i + 1) * size)
      .toBase64({ alphabet: 'base64url', omitPadding: true });
    ws.send(JSON.stringify({ type, index: i, count, bytes }));
  }
}
// Looked at before each word in either direction: the time, the settings that the
// person was let in under, and the grant.
function live(page, db, session) {
  return (
    session?.until > Date.now() &&
    !page.closed &&
    !page.older &&
    session.settings === currentSettings(page.env) &&
    stands(db, session.address)
  );
}
export function send(page, db, id, result, target) {
  const threads = result.threads && JSON.parse(result.threads);
  for (const ws of page.ctx.getWebSockets()) {
    const a = ws.deserializeAttachment();
    if (!a?.joined || a.id !== id) continue;
    try {
      if (!live(page, db, a)) {
        ws.close(1008);
        continue;
      }
      if (ws === target) {
        for (const [key, type] of [
          ['joined', 'page-joined'],
          ['comment', 'commented'],
          ['refused', 'page-refused'],
          ['repeat', 'page-changed'],
        ])
          if (result[key]) frame(ws, type, result[key]);
      }
      if (result.change) frame(ws, 'page-changed', result.change);
      if (threads && (ws === target || result.commented)) {
        for (const thread of threads) {
          thread.own = thread.writer === a.identity;
          for (const c of thread.comments) c.own = c.writer === a.identity;
        }
        frame(
          ws,
          'threads',
          JSON.stringify({ page: id, writer: a.identity, threads, replies: [] })
        );
      }
    } catch {
      ws.close(1011);
    }
  }
}
export async function message(page, ws, body) {
  try {
    const a = ws.deserializeAttachment();
    const limit = 65536;
    if (
      typeof body !== 'string' ||
      body.length > limit ||
      encoder.encodeInto(body, new Uint8Array(limit)).read !== body.length
    )
      return ws.close(1008);
    const db = new Bridge(page.ctx.storage);
    const f = JSON.parse(body);
    if (!live(page, db, a) || !page.admit(a.address) || (!a.joined && f.type !== 'page-join'))
      return ws.close(1008);
    const ok = await allowance(page, a.id, f.type);
    if (!ok) return ws.close(1013, 'SHARE_DAILY_LIMIT');
    try {
      if (!live(page, db, a)) return ws.close(1008);
      db.credit = page.credit;
      const result = db.run(a.id, 'socket', { ...a, body });
      if (result.status === 429) return ws.close(1013, 'SHARE_DAILY_LIMIT');
      if (result.status !== 204) return ws.close(1008);
      if (result.joined) {
        if (result.writer)
          for (const other of page.ctx.getWebSockets()) {
            const b = other.deserializeAttachment();
            if (other !== ws && b?.writer === result.writer && b.address === a.address)
              other.close(1008);
          }
        ws.serializeAttachment({
          ...a,
          joined: true,
          writer: result.writer,
          identity: result.identity,
        });
      }
      send(page, db, a.id, result, ws);
      await page.tidy(result);
    } finally {
      page.charge(db);
    }
  } catch {
    ws.close(1011);
  }
}
