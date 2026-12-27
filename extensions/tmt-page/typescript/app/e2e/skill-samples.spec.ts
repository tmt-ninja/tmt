import { shellCases } from './shell-cases.js';
import { references, templates } from '../test/skill-samples.js';
import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';

// #3927: the layout and component references teach markup for a `column` page. Every sample must
// render there: each top-level block on the column, and nothing wider than the window.
// #3928: every page template renders the same way in the layout it sets, with its blocks on the
// frame; its captures are the design review of the starting pages.
const fixture = '/test/ask-page-browser.tsx';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const frame = (page: Page) => page.frameLocator('#ask-page-fixture iframe');

for (const width of [1440, 390])
  for (const samples of shellCases([...references, ...templates]))
    test(`samples fit their frames at ${width}, starting with ${samples[0]!.name}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto('/');
      for (const { name, source, layout, capture } of samples)
        await test.step(`${name} on the ${layout} frame`, async () => {
          await run(page, 'mount', { statusAgents: true, layout });
          await run(page, 'authored', source);
          await expect(frame(page).locator('html')).toHaveAttribute('data-colab-layout', layout);
          const blocks = await frame(page)
            .locator('body')
            .evaluate((body) => {
              const skipped = 'script, style, template, noscript, link, meta, [hidden]';
              return (
                [...body.children]
                  .filter((element) => !element.matches(skipped))
                  // The frame's own spacers and markers, which it does not treat as blocks either.
                  .filter(
                    (element) =>
                      !element.matches(
                        '[data-colab-highlight], [data-colab-block-slot], [data-colab-chip-slot]',
                      ),
                  )
                  .map((element) => {
                    const { left, right, height } = element.getBoundingClientRect();
                    return {
                      tag: element.tagName.toLowerCase(),
                      full: element.getAttribute('data-width') === 'full',
                      left,
                      right,
                      height,
                      overflow: element.scrollWidth - element.clientWidth,
                    };
                  })
              );
            });
          expect(blocks.length, 'the sample has at least one top-level block').toBeGreaterThan(0);
          const size = await page
            .locator('#ask-page-fixture iframe')
            .evaluate((n) => n.clientWidth);
          // The frame keeps a 28 px marker lane at the right edge; the column is centred in the rest and a
          // full block runs over the lane.
          const usable = size - 28;
          const column = Math.min(1280, usable - 32);
          for (const block of blocks) {
            const label = `<${block.tag}>`;
            // Question lines are drawn by the parent on the same column (column-bands.spec.ts): the
            // question elements in the frame are anchors without a box of their own.
            if (block.tag.startsWith('tmt-question')) continue;
            expect.soft(block.height, `${label} is drawn`).toBeGreaterThan(0);
            expect
              .soft(block.left, `${label} left`)
              .toBeCloseTo(block.full ? 0 : (usable - column) / 2, 0);
            expect
              .soft(block.right, `${label} right`)
              .toBeCloseTo(block.full ? size : (usable + column) / 2, 0);
            expect.soft(block.overflow, `${label} does not scroll sideways`).toBeLessThanOrEqual(0);
          }
          const overflow = await frame(page)
            .locator('html')
            .evaluate((html) => html.scrollWidth - innerWidth);
          expect(overflow).toBeLessThanOrEqual(0);
          if (capture)
            await page.screenshot({
              path: capturePath(`3928-template-${capture}-${width}.png`),
              fullPage: true,
            });
        });
    });
