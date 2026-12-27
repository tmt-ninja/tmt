/** Runs in the browser. Only return the send reference from a notice, never its text. */
export function deliveryStatus([panel]: Element[]) {
  const echo = panel?.querySelector('[data-testid="comment-echo"]');
  const notice =
    echo?.querySelector('[role="alert"]') ?? panel?.querySelector('[data-send-refusal]');
  const reference = notice?.textContent?.match(/\(ref (S\d{1,2})\)$/)?.[1];
  return {
    echo: echo?.getAttribute('data-echo') ?? null,
    reference: reference ?? null,
    states: Array.from(panel?.querySelectorAll('[data-testid="ask-entry"]') ?? [])
      .slice(0, 8)
      .map((node) => node.getAttribute('data-ledger-state') ?? ''),
  };
}

/** Project only closed state names and relative times; never serialize records or request bytes. */
export function deliveryDiagnostic(
  start: number,
  end: number,
  calls: readonly { operation: string | null; atMs?: number }[],
  status: ReturnType<typeof deliveryStatus>,
  marks: readonly {
    event: 'send_clicked' | 'attachments_recorded' | 'agent_received';
    atMs: number;
  }[],
  agentCount: number,
) {
  const known = new Set(['dispatching', 'held', 'accepted', 'uncertain', 'refused', 'failed']);
  const knownMarks = new Set(['send_clicked', 'attachments_recorded', 'agent_received']);
  const within = (atMs: unknown): atMs is number =>
    typeof atMs === 'number' && Number.isSafeInteger(atMs) && atMs >= start && atMs <= end;
  const timeline = [
    ...marks.filter((mark) => knownMarks.has(mark.event) && within(mark.atMs)),
    ...calls.flatMap((call) =>
      call.operation === 'dispatch.create' && within(call.atMs)
        ? [{ event: 'dispatch' as const, atMs: call.atMs }]
        : [],
    ),
  ]
    .sort((a, b) => a.atMs - b.atMs)
    .slice(0, 32)
    .map(({ event, atMs }) => ({ event, elapsedMs: atMs - start }));
  return {
    timeline,
    echo: status.echo === 'pending' || status.echo === 'failed' ? status.echo : null,
    reference:
      status.reference && /^S(?:[1-9]|1\d|20)$/.test(status.reference) ? status.reference : null,
    states: status.states.slice(0, 8).map((state) => (known.has(state) ? state : 'other')),
    agentReceived: agentCount > 0,
  };
}

/** Keep request and grant IDs local. The viewer's WebSocket and HTTP events may arrive out of order. */
export type MessageMint = {
  reloaded: boolean;
  id?: string | null; // undefined until the reply, null if the reply granted no read
  code?: unknown; // why the reply granted no read
  waitMs?: number; // from the request to its reply
};

export type ObjectRead = {
  id: string;
  failed?: boolean;
  status?: number;
  fromServiceWorker?: boolean;
};

const READ_CODES = new Set<unknown>([
  'no-object-channel',
  'unavailable',
  'unknown',
  'denied',
  'invalid',
  'capacity',
  'conflict',
]);

export function attachmentReadReport(mints: MessageMint[], reads: ObjectRead[]) {
  const ids = new Set<string>();
  const byId = new Map<string, ObjectRead | null>();
  for (const read of reads) byId.set(read.id, byId.has(read.id) ? null : read);
  const rows = mints.map(({ reloaded, id, code, waitMs }) => {
    const load = reloaded ? 'reload' : 'first';
    if (id === undefined) return { load, state: 'awaiting-reply' };
    if (id === null)
      return { load, state: 'no-grant', code: READ_CODES.has(code) ? code : 'other', waitMs };
    if (ids.has(id)) return { load, state: 'repeated-grant' };
    ids.add(id);
    const read = byId.get(id);
    if (read === undefined) return { load, state: 'unused' };
    if (read === null) return { load, state: 'multiple-requests' };
    if (read.failed) return { load, state: 'failed' };
    if (read.status === undefined) return { load, state: 'pending' };
    return {
      load,
      state: 'response',
      status: read.status,
      fromServiceWorker: read.fromServiceWorker,
    };
  });
  const unmatched = reads.filter((read) => !ids.has(read.id)).length;
  return {
    complete: mints.length > 0 && unmatched === 0 && rows.every((row) => row.state === 'response'),
    unmatched,
    rows: rows.slice(0, 32),
  };
}

/** Join streamed grants and later single mints to HTTP responses, even if Playwright
 * reports the two transports out of order. Keep URL tokens and proofs out of reports. */
export function blockImageMints(ids: string[]) {
  const batches: string[][] = [];
  const requests = new Map<string, { batch: boolean; selectors: string[] }>();
  const grants = new Map<string, { index: number | null; image: number; proof: string }>();
  return {
    batches,
    frame(payload: string | Buffer, direction: 'sent' | 'received') {
      if (typeof payload !== 'string' || !payload.includes('"requestId"')) return;
      let frame;
      try {
        frame = JSON.parse(payload);
      } catch {
        return;
      }
      if (typeof frame?.requestId !== 'string') return;
      const { requestId, request } = frame;
      if (direction === 'sent' && frame.type === 'object') {
        const batch = request?.method === 'httpreadbatch';
        if (!batch && request?.method !== 'httpread') return;
        const items = batch ? request.selectors : [request.selector];
        if (!Array.isArray(items)) return;
        const selectors = items.map((item) => item?.attachmentId);
        if (batch) batches.push(selectors);
        requests.set(requestId, { batch, selectors });
        return;
      }
      const mint = requests.get(requestId);
      const ok = frame.result?.ok;
      if (
        direction !== 'received' ||
        frame.type !== 'object-result' ||
        !mint ||
        ok?.result !== 'minted-read'
      )
        return;
      const index = mint.batch ? frame.index : 0;
      if (!Number.isSafeInteger(index) || index < 0 || index >= mint.selectors.length) return;
      if (typeof ok.id !== 'string' || typeof ok.proof !== 'string') return;
      grants.set(ok.id, {
        index: mint.batch ? index : null,
        image: ids.indexOf(mint.selectors[index]) + 1,
        proof: ok.proof,
      });
    },
    match(url: string, proof: string | undefined, status: number) {
      const id = new URL(url).pathname.split('/objects/read/')[1];
      const grant = grants.get(id);
      if (!grant) return { status, source: 'unmatched' };
      return {
        status,
        source: grant.index === null ? 'single' : 'batch',
        index: grant.index,
        image: grant.image,
        proofMatches: proof === grant.proof,
      };
    },
  };
}
