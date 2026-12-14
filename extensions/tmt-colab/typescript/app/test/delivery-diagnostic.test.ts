import { test, expect } from 'vite-plus/test';
import { deliveryDiagnostic } from '../acceptance/harness/delivery-diagnostic.js';

test('delivery diagnostic keeps only bounded known states and timestamps', () => {
  expect(
    deliveryDiagnostic(
      1000,
      5000,
      [{ operation: 'dispatch.create', atMs: 2000 }],
      ['accepted', 'private page text'],
      [{ event: 'send_clicked', atMs: 1200 }],
      1,
    ),
  ).toEqual({
    timeline: [
      { event: 'send_clicked', elapsedMs: 200 },
      { event: 'dispatch', elapsedMs: 1000 },
    ],
    states: ['accepted', 'other'],
    agentReceived: true,
  });
});
