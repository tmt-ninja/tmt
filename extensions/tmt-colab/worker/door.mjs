// What stands at the address before the service does. It holds no page and answers
// nobody, but it shows that Access lets the right ones through, also a WebSocket.
import { entered } from './access.mjs';

const headers = {
  'Cache-Control': 'no-store',
  'X-Content-Type-Options': 'nosniff',
  'Referrer-Policy': 'no-referrer',
  'Content-Security-Policy': "default-src 'none'; frame-ancestors 'none'",
};
const refuse = (code) => Response.json({ code }, { status: 403, headers });

export default {
  async fetch(req, env) {
    try {
      const url = new URL(req.url);
      const here = url.origin === 'https://' + env.HOST && req.headers.get('Host') === env.HOST;
      const guest = here ? await entered(req, env) : undefined;
      if (!guest) return refuse('SIGN_IN');
      if (req.headers.get('Upgrade') !== 'websocket') return refuse('SHARE_DOOR');
      const [client, server] = Object.values(new WebSocketPair());
      server.accept();
      server.send(guest.who + ' ' + (env.PROOF ?? ''));
      server.close(1000);
      return new Response(null, { status: 101, webSocket: client, headers });
    } catch {
      return refuse('SIGN_IN');
    }
  },
};
