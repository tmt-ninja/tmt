import { expect, type Locator, type WebSocket } from '@playwright/test';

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
