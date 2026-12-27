import { expect, type Locator, type Page, type Request, type WebSocket } from '@playwright/test';

// Diagnostic only. The SDK verifies the response. Keep a bounded set of categories
// so CI can distinguish a refused result read from a reply that never reached the page.
export function watchResults(page: Page) {
  const reads: string[] = [];
  const watch = async (request: Request) => {
    if (request.method() !== 'POST' || !request.url().endsWith('/append')) return;
    if (reads.length >= 12) return;
    const index = reads.length;
    try {
      if (request.postDataJSON().operation !== 'result') return;
      reads.push('reading');
      const response = await request.response();
      if (!response || response.status() !== 200) {
        reads[index] = response ? `HTTP ${response.status()}` : 'transport failure';
        return;
      }
      const { payload } = await response.json();
      const { state, error } = JSON.parse(Buffer.from(payload, 'base64url').toString('utf8'));
      reads[index] = error
        ? (['REMOTE_RATE_LIMITED', 'REMOTE_CORE_UNAVAILABLE', 'REMOTE_STATE_UNAVAILABLE'].find(
            (code) => code === error.code,
          ) ?? 'refused')
        : (['pending', 'replied', 'unavailable'].find((value) => value === state) ?? 'unknown');
    } catch {
      if (index < reads.length) reads[index] = 'unreadable';
    }
  };
  page.on('request', watch);
  return {
    summary: () => reads.join(', ') || 'none',
    stop: () => page.off('request', watch),
  };
}

const median = (values: number[]) =>
  values.length ? Math.round(values.sort((a, b) => a - b)[values.length >> 1]!) : 0;

/** Where a creation's page connections spend their time (#8182): from opening one to asking for its
 * save, and from there to the answer. */
function watchConnections(page: ReturnType<Locator['page']>) {
  const opening: number[] = [];
  const saving: number[] = [];
  let opened = 0;
  const watch = (socket: WebSocket) => {
    if (!new URL(socket.url()).pathname.endsWith('/sync')) return;
    opened++;
    let since = performance.now();
    const lap = (into: number[]) => {
      const now = performance.now();
      into.push(now - since);
      since = now;
    };
    socket.on('framesent', ({ payload }) => {
      if (payload.includes('"type":"save"')) lap(opening);
    });
    socket.on('framereceived', ({ payload }) => {
      if (payload.includes('"type":"saveresult"')) lap(saving);
    });
  };
  page.on('websocket', watch);
  return () => {
    page.off('websocket', watch);
    return `${opened} page connections, ${saving.length} saves; median ms to a save's request ${median(opening)}, to its answer ${median(saving)}`;
  };
}

/** A new design system's creation, as its dialog reports it (#7240). Creating copies the template's
 * pages and then publishes the first version; the dialog's status line names each step, says "Still
 * creating" after 60 s with no step, and an alert names a refusal. This waits while the steps
 * advance, and fails at once in the dialog's own words on a stall or a refusal, never on a fixed
 * budget shorter than a slow runner's creation. */
export async function awaitCreation(dialog: Locator, limit: number) {
  const started = Date.now();
  let step = '';
  // When each step began: the step's words without its counts.
  const steps = new Map<string, number>();
  const connections = watchConnections(dialog.page());
  const state = async () => {
    if ((await dialog.count()) === 0) return 'closed';
    const refusal = (await dialog.getByRole('alert').allTextContents()).join(' ');
    if (refusal) return `refused: ${refusal}`;
    step = (await dialog.getByRole('status').allTextContents()).join(' ') || step;
    const name = step.replace(/:? \d.*|…/, '');
    if (name && !steps.has(name)) steps.set(name, Date.now() - started);
    return step.startsWith('Still creating') ? `stalled: ${step}` : 'creating';
  };
  let last = 'creating';
  await expect
    .poll(async () => (last = await state()), { timeout: limit, intervals: [250] })
    .not.toBe('creating');
  // The CI log keeps how long creation took on that runner and where it ended (#7240).
  console.log(
    `design system creation: ${last} after ${Date.now() - started} ms (last step: ${step || 'none'})`,
  );
  console.log(
    `design system creation steps: ${[...steps].map(([name, at]) => `${name} at ${at} ms`).join(', ')}; ${connections()}`,
  );
  expect(last, 'the New design system dialog').toBe('closed');
}
