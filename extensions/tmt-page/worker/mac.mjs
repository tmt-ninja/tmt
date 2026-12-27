// Whether the owner's Mac answers. Remote holds one line from there to the index
// object; a page asks over it. The object sleeps while the line stands: the
// runtime answers ping frames itself, and what a line is stands beside its socket.
const headers = { 'Cache-Control': 'no-store', 'X-Content-Type-Options': 'nosniff' };
const encoder = new TextEncoder();
const MINUTE = 60000;
// A line is let in for this long, and traffic never moves that.
const longest = 15 * MINUTE;
// How long the Mac has for an answer.
const patience = 5000;
const replaced = 4001,
  unknownVersion = 4002;

function refuse(status, code) {
  return Response.json({ code }, { status, headers });
}
function members(value, ...names) {
  return Object.keys(value).length === names.length && names.every((n) => Object.hasOwn(value, n));
}

export class Mac {
  asked = []; // when the questions of the last minute were sent
  waiting; // the one question that is open, {ws, nonce, by, answer, settle, fail}
  constructor(index) {
    this.index = index;
  }
  // A deployment keeps the sockets of a sleeping object, so a line is held
  // against the settings each time and not only when it opens. Its times are
  // checked here too: a timer would keep the object awake.
  current(a) {
    const { env } = this.index;
    return (
      env.CLOSED === 'false' && a?.registration === env.REGISTRATION && a.key === env.OWNER_SHA256
    );
  }
  stands(a) {
    return this.current(a) && a.until > Date.now() && (a.hello || a.by > Date.now());
  }
  lines() {
    return this.index.ctx
      .getWebSockets('mac')
      .filter((ws) => ws.readyState === WebSocket.OPEN)
      .map((ws) => ({ ws, a: ws.deserializeAttachment() }));
  }
  sweep() {
    for (const { ws, a } of this.lines()) if (!this.stands(a)) this.end(ws, 1008);
  }
  /** Takes a line. The Worker has proven the owner. */
  open(req) {
    if (
      req.headers.get('Upgrade')?.toLowerCase() !== 'websocket' ||
      req.headers.get('Sec-WebSocket-Protocol') !== 'colab-line-v1'
    )
      return refuse(426, 'INVALID');
    this.sweep();
    if (this.lines().length >= 4) return refuse(503, 'BUSY');
    const [client, ws] = Object.values(new WebSocketPair());
    this.index.ctx.acceptWebSocket(ws, ['mac']);
    const { REGISTRATION: registration, OWNER_SHA256: key } = this.index.env;
    const now = Date.now();
    const until = Math.min(Number(req.headers.get('X-Colab-Until')), now + longest);
    ws.serializeAttachment({ registration, key, until, by: now + 10000 });
    return new Response(null, {
      status: 101,
      webSocket: client,
      headers: { 'Sec-WebSocket-Protocol': 'colab-line-v1', 'Cache-Control': 'no-store' },
    });
  }
  /** Tells a page whether the Mac answers now: never from an earlier answer. */
  async ask() {
    try {
      return Response.json({ mac: await this.question() }, { headers });
    } catch (e) {
      return e instanceof Response ? e : refuse(503, 'UNAVAILABLE');
    }
  }
  async question() {
    // The present Mac's line that ran out says nothing about the Mac.
    const ranOut = this.lines().some(({ a }) => a?.hello && this.current(a) && !this.stands(a));
    this.sweep();
    const line = this.lines().find(({ a }) => a?.hello)?.ws;
    if (!line && ranOut) throw Error('ran out');
    if (!line) return 'silent';
    if (this.waiting) return this.waiting.answer;
    const now = Date.now();
    this.asked = this.asked.filter((at) => now - at < MINUTE);
    if (this.asked.length >= 20) throw refuse(429, 'BUSY');
    this.asked.push(now);
    const nonce = crypto.getRandomValues(new Uint8Array(16)).toBase64({
      alphabet: 'base64url',
      omitPadding: true,
    });
    const { promise: answer, resolve: settle, reject: fail } = Promise.withResolvers();
    const question = (this.waiting = {
      ws: line,
      nonce,
      by: now + patience,
      answer,
      settle,
      fail,
    });
    const timer = setTimeout(
      () => (this.stands(line.deserializeAttachment()) ? settle('silent') : fail(Error('changed'))),
      patience
    );
    try {
      line.send(JSON.stringify({ channel: 0, type: 'ask', nonce }));
      return await answer;
    } finally {
      clearTimeout(timer);
      if (this.waiting === question) this.waiting = undefined;
    }
  }
  // Ending a line here says nothing about the Mac, so its question is not known.
  end(ws, code) {
    if (this.waiting?.ws === ws) this.waiting.fail(Error('ended'));
    ws.close(code);
  }
  closed(ws) {
    if (this.waiting?.ws === ws) this.waiting.settle('silent');
  }
  message(ws, body) {
    try {
      const a = ws.deserializeAttachment();
      if (!this.stands(a) || typeof body !== 'string' || encoder.encode(body).length > 1024)
        return this.end(ws, 1008);
      const said = JSON.parse(body);
      if (said.channel !== 0) return this.end(ws, 1008);
      if (!a.hello) {
        if (said.type !== 'hello' || !Number.isSafeInteger(said.version)) return this.end(ws, 1008);
        if (said.version !== 1) return this.end(ws, unknownVersion);
        if (!members(said, 'channel', 'type', 'version')) return this.end(ws, 1008);
        for (const other of this.lines())
          if (other.ws !== ws && other.a?.hello) this.end(other.ws, replaced);
        ws.serializeAttachment({ ...a, hello: true });
        return ws.send(JSON.stringify({ channel: 0, type: 'welcome', version: 1 }));
      }
      if (
        said.type !== 'answer' ||
        !members(said, 'channel', 'type', 'nonce') ||
        !/^[\w-]{22}$/.test(said.nonce)
      )
        return this.end(ws, 1008);
      // One that comes late answers nothing.
      const open = this.waiting;
      if (open?.ws === ws && open.nonce === said.nonce && Date.now() < open.by)
        open.settle('answers');
    } catch {
      this.end(ws, 1008);
    }
  }
}
