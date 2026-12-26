import { Bridge } from './bridge.mjs';
import { allowance } from './limits.mjs';

export function authenticate(db, page, secret, mcp = false) {
  const r = db.run(page, mcp ? 'mcpCheck' : 'check', { secret });
  return r.status === 200 ? r : null;
}

export function sockets(page, id, signed) {
  const all = page.ctx.getWebSockets();
  if (all.length >= 32 || all.filter((ws) => !ws.deserializeAttachment()?.address).length >= 4)
    return new Response(null, { status: 503 });
  const [client, ws] = Object.values(new WebSocketPair());
  page.ctx.acceptWebSocket(ws);
  ws.serializeAttachment({ id, until: Date.now() + 10000, signed });
  setTimeout(() => {
    if (!ws.deserializeAttachment()?.address) ws.close(1008);
  }, 10000);
  return new Response(null, {
    status: 101,
    webSocket: client,
    headers: { 'Sec-WebSocket-Protocol': 'colab-guest-v1', 'Cache-Control': 'no-store' },
  });
}
export function close(ctx, address) {
  for (const ws of ctx.getWebSockets()) {
    const a = ws.deserializeAttachment();
    if (!address || a?.address === address) ws.close(1008);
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
// A connection stands no longer than the sign-in that opened it.
function live(db, session) {
  return (
    session?.address &&
    session.signed > Date.now() &&
    db.rows("SELECT 1 FROM addresses WHERE id=? AND kind='browser' AND ended=0", session.address)
      .length === 1
  );
}
export function send(page, db, id, result, target) {
  const threads = result.threads && JSON.parse(result.threads);
  for (const ws of page.ctx.getWebSockets()) {
    const a = ws.deserializeAttachment();
    if (!a?.joined || a.id !== id) continue;
    try {
      if (page.env.CLOSED === 'true' || !live(db, a)) {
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
    const limit = a?.address ? 65536 : 1024;
    if (
      page.env.CLOSED === 'true' ||
      !(a?.signed > Date.now()) ||
      typeof body !== 'string' ||
      body.length > limit ||
      encoder.encodeInto(body, new Uint8Array(limit)).read !== body.length
    )
      return ws.close(1008);
    const db = new Bridge(page.ctx.storage);
    const f = JSON.parse(body);
    if (!a.address) {
      if (
        f.type !== 'open' ||
        Date.now() > a.until ||
        typeof f.secret !== 'string' ||
        typeof f.person !== 'string' ||
        f.person.length !== 36
      )
        return ws.close(1008);
      const grant = authenticate(db, a.id, f.secret);
      if (
        !grant ||
        !page.admit(grant.address) ||
        page.ctx.getWebSockets().filter((s) => s.deserializeAttachment()?.address === grant.address)
          .length >= 8
      )
        return ws.close(1008);
      ws.serializeAttachment({
        id: a.id,
        signed: a.signed,
        address: grant.address,
        person: f.person,
      });
      return;
    }
    if (!live(db, a) || !page.admit(a.address) || (!a.joined && f.type !== 'page-join'))
      return ws.close(1008);
    const ok = await allowance(page, a.id, f.type);
    if (!ok) return ws.close(1013, 'SHARE_DAILY_LIMIT');
    try {
      if (!live(db, a) || page.env.CLOSED === 'true') return ws.close(1008);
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
    } finally {
      page.charge(db);
    }
  } catch {
    ws.close(1011);
  }
}
