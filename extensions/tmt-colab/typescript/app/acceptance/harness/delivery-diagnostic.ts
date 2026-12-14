/** Project only closed state names and relative times; never serialize records or request bytes. */
export function deliveryDiagnostic(
  start: number,
  end: number,
  calls: readonly { operation: string | null; atMs?: number }[],
  states: readonly string[],
  marks: readonly {
    event: 'send_clicked' | 'attachments_visible' | 'agent_received';
    atMs: number;
  }[],
  agentCount: number,
) {
  const known = new Set(['dispatching', 'held', 'accepted', 'uncertain', 'refused', 'failed']);
  const knownMarks = new Set(['send_clicked', 'attachments_visible', 'agent_received']);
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
    states: states.slice(0, 8).map((state) => (known.has(state) ? state : 'other')),
    agentReceived: agentCount > 0,
  };
}
