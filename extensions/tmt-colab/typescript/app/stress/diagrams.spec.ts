import { mkdirSync, writeFileSync } from 'node:fs';
import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { expectLive, freePort, openPage, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

/** Draws one diagram of each common kind, light and dark, to compare two releases. */
const output = process.env.COLAB_LOOK_DIR;
test.skip(!output, 'Set COLAB_LOOK_DIR');
test.afterEach(disposeActiveWorlds);

const kinds: Record<string, string> = {
  flow: 'flowchart LR\n  A[Plan 計畫] --> B{Ready?}\n  B -->|yes| C[Ship]\n  B -->|no| A\n  subgraph Team\n    C --> D[(Store)]\n  end',
  sequence:
    'sequenceDiagram\n  participant Ben\n  participant Agent\n  Ben->>Agent: a question\n  Agent-->>Ben: the answer\n  Note over Ben,Agent: done',
  state:
    'stateDiagram-v2\n  [*] --> Idle\n  Idle --> Working: message\n  Working --> Idle: answer\n  Working --> [*]',
  class: 'classDiagram\n  class Page {\n    +String title\n    +open()\n  }\n  Page <|-- Sheet',
  gantt:
    'gantt\n  dateFormat YYYY-MM-DD\n  title Plan\n  section One\n  First :a1, 2026-01-01, 3d\n  Second :after a1, 4d',
};
test('diagrams of each kind, light and dark', async () => {
  test.setTimeout(150_000);
  mkdirSync(output!, { recursive: true });
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'the-mac', { talk: true });
    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const made = colab(['page', 'create', '--title', 'Diagrams', '--no-open']);
    const ids = Object.fromEntries(Object.keys(kinds).map((kind) => [kind, crypto.randomUUID()]));
    colab(
      ['block', 'batch', made.pageId, '--file', '-'],
      JSON.stringify(
        Object.entries(kinds).map(([kind, text]) => ({
          op: 'insert',
          type: 'diagram',
          id: ids[kind],
          text,
        })),
      ),
    );
    const found: Record<string, unknown> = {};
    for (const theme of ['light', 'dark']) {
      await browser.context.addInitScript(
        (value) => localStorage.setItem('tmt-ui-theme', value),
        theme,
      );
      const page = await openPage(door, browser, made);
      await page.emulateMedia({ colorScheme: theme as 'light' | 'dark' });
      await page.setViewportSize({ width: 1280, height: 1000 });
      await expectLive(page);
      for (const [kind, id] of Object.entries(ids)) {
        const block = page.locator(`[data-block-id="${id}"]`);
        await block.scrollIntoViewIfNeeded();
        const svg = block
          .locator('svg[aria-roledescription], svg[id^="mermaid"], svg[id*="diagram"]')
          .first();
        await expect(svg).toBeVisible({ timeout: 20_000 });
        await page.mouse.move(2, 500);
        await page.waitForTimeout(500);
        await block.screenshot({ path: `${output}/${kind}-${theme}.png` });
        found[`${kind}-${theme}`] = await svg.evaluate((one: Element) => {
          const box = one.getBoundingClientRect();
          const colours: Record<string, number> = {};
          for (const part of one.querySelectorAll(
            'rect,path,text,span,polygon,circle,line,tspan',
          )) {
            const style = getComputedStyle(part);
            const key = `${part.tagName} ${style.fill} ${style.stroke} ${style.color} ${style.fontSize}`;
            colours[key] = (colours[key] ?? 0) + 1;
          }
          return {
            width: Math.round(box.width),
            height: Math.round(box.height),
            text: one.textContent?.replace(/#[\s\S]*?\}/g, '').slice(-200),
            colours,
          };
        });
      }
      await page.close();
    }
    writeFileSync(`${output}/found.json`, JSON.stringify(found, null, 1));
  });
});
