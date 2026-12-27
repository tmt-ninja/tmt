import { fixturePage } from './ask-fixture.js';
import { shellCases } from './shell-cases.js';
import { pendingDot, openNeedsYou } from '../test/page-actions.js';
import { expect, test, type Page } from '@playwright/test';
import vectors from '../../../contracts/vectors/needs-you-v1.json' with { type: 'json' };
import readings from '../../../contracts/vectors/reading-details-v1.json' with { type: 'json' };

type Reading = (typeof readings.cases)[number];
const groups = [...shellCases(vectors.cases)];

/** The owner's reading rows of one admitted input, and who asks and why on the unread ones. */
async function expectReadings(page: Page, reading: Reading) {
  const rows = page.locator('[data-inline-reading]:not([data-detached])');
  await expect(rows).toHaveCount(reading.expected.length);
  await expect
    .poll(() =>
      rows.evaluateAll((nodes) =>
        nodes.map((node) => ({
          id: (node as HTMLElement).dataset.inlineReading,
          title: node.getAttribute('aria-label')?.replace(/^Reading: /, ''),
          state: (node as HTMLElement).dataset.readingState,
        })),
      ),
    )
    .toEqual(reading.expected.map(({ id, title, state }) => ({ id, title, state })));
  for (const row of reading.expected) {
    if (row.state === 'unread') {
      const band = page.locator(`[data-inline-reading="${row.id}"] .needs-you-bar`);
      await expect(band).toContainText(row.agent);
      await expect(band).toContainText(row.why);
    }
  }
}

// The groups are what runs below: a reading input that no pending input names is never checked.
test('every reading input is one of the pending inputs that run', () => {
  const names = readings.cases.map((row) => row.pendingCase);
  expect(names).toHaveLength(11);
  const running = groups.flat().map((vector) => vector.name);
  expect(running.filter((name) => names.includes(name)).sort()).toEqual([...names].sort());
});

for (const group of groups) {
  test(`native/browser legacy pending parity, starting with ${group[0]!.name}`, async ({
    page,
  }) => {
    const read: string[] = [];
    await page.goto(fixturePage);
    for (const vector of group)
      await test.step(vector.name, async () => {
        await page.evaluate(async (vector) => {
          const fixture = '/test/ask-page-browser.tsx';
          const app = await import(/* @vite-ignore */ fixture);
          await app.mount();
          app.pendingVector(vector);
        }, vector);
        const host = page.locator('#ask-page-fixture');
        const expected = vector.expected;
        const count = expected.length;
        if (count) {
          const trigger = pendingDot(page, count);
          await expect(trigger).toBeVisible();
          // The count is the input's own, so an input without rows is not read before it is drawn.
          const reading = readings.cases.find((row) => row.pendingCase === vector.name);
          if (reading) {
            await expectReadings(page, reading);
            read.push(reading.pendingCase);
          }
          await openNeedsYou(page, trigger);
          const items = page.getByRole('menu').locator('[role=menuitem][data-needs-you-kind]');
          await expect(items).toHaveCount(count);
          // #5814 adds one command, not another pending target or another header count.
          await expect(page.getByRole('menu').getByRole('menuitem')).toHaveCount(count + 1);
          await expect(page.getByRole('menuitem', { name: 'Clear all', exact: true })).toHaveCount(
            1,
          );
          expect(
            await items.evaluateAll((nodes) =>
              nodes.map((node) => ({
                kind: (node as HTMLElement).dataset.needsYouKind,
                id: (node as HTMLElement).dataset.needsYouId,
              })),
            ),
          ).toEqual(expected);
        } else {
          await expect(host.getByLabel('✓ Nothing waits', { exact: true })).toBeVisible();
          await expect(pendingDot(page)).toHaveCount(0);
        }
      });
    expect(read, 'every reading input of the group was checked').toEqual(
      readings.cases
        .map((row) => row.pendingCase)
        .filter((name) => group.some((vector) => vector.name === name)),
    );
  });
}
