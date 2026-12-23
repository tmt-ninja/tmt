// @vitest-environment jsdom
import { test, expect } from 'vite-plus/test';
import {
  attachmentReadReport,
  blockImageMints,
  deliveryDiagnostic,
  deliveryStatus,
} from '../acceptance/harness/delivery-diagnostic.js';

test('delivery diagnostic keeps only bounded known states and timestamps', () => {
  expect(
    deliveryDiagnostic(
      1000,
      5000,
      [{ operation: 'dispatch.create', atMs: 2000 }],
      { states: ['accepted', 'private page text'], echo: 'private', reference: 'S21' },
      [
        { event: 'send_clicked', atMs: 1200 },
        { event: 'attachments_recorded', atMs: 1700 },
      ],
      1,
    ),
  ).toEqual({
    timeline: [
      { event: 'send_clicked', elapsedMs: 200 },
      { event: 'attachments_recorded', elapsedMs: 700 },
      { event: 'dispatch', elapsedMs: 1000 },
    ],
    states: ['accepted', 'other'],
    echo: null,
    reference: null,
    agentReceived: true,
  });
});

test('pending and failed uploads differ from a saved comment with a dispatch refusal', () => {
  const panel = document.createElement('div');
  panel.innerHTML =
    '<div data-testid="comment-echo" data-echo="pending">private draft (ref S9)</div>';
  expect(deliveryStatus([panel])).toEqual({ echo: 'pending', reference: null, states: [] });
  panel.innerHTML =
    '<div data-testid="comment-echo" data-echo="failed"><span role="alert">Not sent (ref S11)</span></div>';
  expect(deliveryStatus([panel])).toEqual({ echo: 'failed', reference: 'S11', states: [] });
  panel.innerHTML = '<div data-send-refusal="S13">Saved (ref S13)</div>';
  expect(deliveryStatus([panel])).toEqual({ echo: null, reference: 'S13', states: [] });
  panel.innerHTML = '<div data-send-refusal="private">private (ref secret)</div>';
  expect(deliveryStatus([panel]).reference).toBeNull();
});

test('attachment reads match individual grants across reload and wait for the last response', () => {
  expect(attachmentReadReport([], []).complete).toBe(false);
  const first = { reloaded: false, id: 'private-a' };
  const second = { reloaded: true, id: 'private-b' };
  const mints = [first, second];
  const before = { id: first.id, status: 200, fromServiceWorker: false };
  const pending = { id: second.id };
  const late = attachmentReadReport(mints, [pending, before]);
  expect(late.complete).toBe(false);
  expect(late.rows.map(({ load, state }) => [load, state])).toEqual([
    ['first', 'response'],
    ['reload', 'pending'],
  ]);
  const done = attachmentReadReport(mints, [
    { ...pending, status: 200, fromServiceWorker: true },
    before,
  ]);
  expect(done.complete).toBe(true);
  expect(done.rows[1]).toMatchObject({ status: 200, fromServiceWorker: true });
  expect(JSON.stringify(done)).not.toContain('private');
});

test('equal totals cannot hide a repeated, failed or unrelated attachment read', () => {
  const mints = [
    { reloaded: false, id: 'a' },
    { reloaded: true, id: 'b' },
  ];
  const a = { id: 'a', status: 200 };
  const duplicate = attachmentReadReport(mints, [a, a]);
  expect(duplicate.complete).toBe(false);
  expect(duplicate.rows.map((row) => row.state)).toEqual(['multiple-requests', 'unused']);
  expect(attachmentReadReport(mints, [a, { id: 'c', status: 200 }])).toMatchObject({
    complete: false,
    unmatched: 1,
  });
  expect(attachmentReadReport(mints, [a, { id: 'b', failed: true }]).rows[1].state).toBe('failed');
  expect(attachmentReadReport([mints[0], mints[0]], [a]).complete).toBe(false);
  expect(
    attachmentReadReport([{ reloaded: false }, { reloaded: true, id: null }], []).rows.map(
      (row) => row.state,
    ),
  ).toEqual(['awaiting-reply', 'no-grant']);
  const refused = (code: unknown) =>
    attachmentReadReport([{ reloaded: true, id: null, code, waitMs: 1004 }], []).rows[0];
  expect(refused('unavailable')).toMatchObject({ code: 'unavailable', waitMs: 1004 });
  expect(refused('private text')).toMatchObject({ code: 'other' });
});

test('a fresh single grant cannot conceal a refused batch read or expose its proof', () => {
  const observer = blockImageMints(['private-first', 'private-second']);
  const send = (requestId: string, request: unknown) =>
    observer.frame(JSON.stringify({ type: 'object', requestId, request }), 'sent');
  const grant = (requestId: string, id: string, index?: number) =>
    observer.frame(
      JSON.stringify({
        type: 'object-result',
        requestId,
        index,
        result: { ok: { result: 'minted-read', id, proof: 'private-' + id } },
      }),
      'received',
    );
  const selectors = [{ attachmentId: 'private-second' }, { attachmentId: 'private-first' }];
  send('private-batch', { method: 'httpreadbatch', selectors });
  const read = (id: string, status: number, proof = 'private-' + id) =>
    observer.match('https://private.invalid/objects/read/' + id, proof, status);
  expect(read('a', 404)).toEqual({ status: 404, source: 'unmatched' });
  grant('private-unrelated', 'a', 0);
  grant('private-batch', 'a', 2);
  expect(read('a', 404)).toEqual({ status: 404, source: 'unmatched' });
  grant('private-batch', 'a', 0);
  grant('private-batch', 'b', 1);
  send('private-single', { method: 'httpread', selector: selectors[0] });
  grant('private-single', 'c');
  expect(observer.batches).toEqual([['private-second', 'private-first']]);
  const rows = [read('a', 404), read('b', 200), read('c', 200)];
  expect(rows).toEqual([
    { status: 404, source: 'batch', index: 0, image: 2, proofMatches: true },
    { status: 200, source: 'batch', index: 1, image: 1, proofMatches: true },
    { status: 200, source: 'single', index: null, image: 2, proofMatches: true },
  ]);
  expect(JSON.stringify(rows)).not.toContain('private');
  expect(read('a', 404, 'private-b')).toMatchObject({ proofMatches: false });
});
