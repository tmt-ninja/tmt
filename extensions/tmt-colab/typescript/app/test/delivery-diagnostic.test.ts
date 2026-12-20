// @vitest-environment jsdom
import { test, expect } from 'vite-plus/test';
import { deliveryDiagnostic, deliveryStatus } from '../acceptance/harness/delivery-diagnostic.js';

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
