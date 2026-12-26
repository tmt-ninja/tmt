// The way between the page and the agent's side (agent.mjs), on this machine only.
const pages = new Set();
let last;

const body = async (request) => {
  let text = '';
  for await (const part of request) text += part;
  return JSON.parse(text);
};

/** Whether the request was one of the trial's own. */
export function bridge(request, response) {
  const { pathname } = new URL(request.url, 'http://trial');
  if (!pathname.startsWith('/board-trial/agent/')) return false;
  const answer = (value) => {
    response.writeHead(200, { 'Content-Type': 'application/json' });
    response.end(JSON.stringify(value));
  };
  const what = pathname.slice('/board-trial/agent/'.length);
  if (what === 'events') {
    response.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' });
    response.write(':\n\n');
    pages.add(response);
    request.on('close', () => pages.delete(response));
  } else if (what === 'last') answer(last ?? null);
  else
    body(request).then(
      (value) => {
        if (what === 'given') last = value;
        else for (const page of pages) page.write(`data: ${JSON.stringify(value)}\n\n`);
        answer({ pages: pages.size });
      },
      () => {
        response.writeHead(400);
        response.end();
      },
    );
  return true;
}
