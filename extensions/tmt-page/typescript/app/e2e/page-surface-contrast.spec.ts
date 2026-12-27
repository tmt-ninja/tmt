import { mkdirSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { text as labels } from '../src/strings.js';
import { rgb, tokens } from './tokens.js';

/**
 * Colab draws its cards over the author's page (#3959): whatever the page paints, and whatever
 * the app theme is, a card's text stays readable against what is really behind it. A card is the
 * page sheet with a 1px light rule, not the needs-you band and not a dark edge (#4068), of the
 * scheme the page paints (#4081): a light page gets the light sheet and a dark page the dark one in
 * either theme, and a page that paints nothing is the frame's white canvas, so its cards are light.
 */
const fixture = '/test/ask-page-browser.tsx';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );

const pages = {
  light: { options: { darkPage: false }, backdrop: '#ffffff' },
  dark: { options: { darkPage: true }, backdrop: '#181818' },
  bare: { options: { bare: true }, backdrop: '#ffffff' },
} as const;

const cases = {
  'question group': async (page: Page, options: object) => {
    await run(page, 'questionGroup', options);
  },
  question: (page: Page, options: object) => run(page, 'question', { other: true, ...options }),
  reading: (page: Page, options: object) => run(page, 'reading', { count: 1, ...options }),
  review: (page: Page, options: object) => run(page, 'review', { sections: 1, ...options }),
} as const;

/** The text contrast, and the surface and boundary, of the parent-drawn cards on the page. */
const measure = (page: Page, backdrop: string) =>
  page.evaluate((backdrop) => {
    const canvas = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!;
    const rgba = (value: string): [number, number, number, number] => {
      canvas.clearRect(0, 0, 1, 1);
      canvas.fillStyle = '#000';
      canvas.fillStyle = value;
      canvas.fillRect(0, 0, 1, 1);
      const [r, g, b, a] = canvas.getImageData(0, 0, 1, 1).data;
      return [r, g, b, a / 255];
    };
    const over = (top: number[], bottom: number[]): [number, number, number, number] => {
      const alpha = top[3] + bottom[3] * (1 - top[3]);
      const channel = (i: number) =>
        (top[i] * top[3] + bottom[i] * bottom[3] * (1 - top[3])) / (alpha || 1);
      return [channel(0), channel(1), channel(2), alpha];
    };
    const luminance = ([r, g, b]: number[]) => {
      const lin = (c: number) => {
        const s = c / 255;
        return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
      };
      return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
    };
    const ratio = (a: number[], b: number[]) => {
      const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
      return (hi + 0.05) / (lo + 0.05);
    };
    const page = rgba(backdrop);
    /** What is drawn behind an element: its ancestors' fills over the author's page. */
    const behind = (element: Element, root: Element) => {
      const layers: number[][] = [];
      for (let node: Element | null = element; node; node = node.parentElement) {
        const fill = rgba(getComputedStyle(node).backgroundColor);
        if (fill[3] > 0) layers.push(fill);
        // The sibling iframe paints over the app paper below this overlay.
        if (fill[3] === 1 || node === root) break;
      }
      return layers.reduceRight((below, layer) => over(layer, below), page as number[]);
    };
    const visible = (element: Element) => {
      const style = getComputedStyle(element);
      const box = element.getBoundingClientRect();
      return (
        style.visibility === 'visible' &&
        box.width > 1 &&
        box.height > 1 &&
        !element.closest('[hidden]')
      );
    };
    const text: {
      text: string;
      indicator: boolean;
      ratio: number;
      ink: string;
      surface: string;
    }[] = [];
    const cards: { selector: string; fill: string; rule: string; other: string }[] = [];
    for (const root of document.querySelectorAll('.inline-block-layer')) {
      if (!visible(root)) continue;
      for (const element of [root, ...root.querySelectorAll('*')]) {
        // An inactive control is exempt from the text bound, as in WCAG.
        if (!visible(element) || element.closest(':disabled, [aria-disabled="true"]')) continue;
        const own = [...element.childNodes]
          .filter((node) => node.nodeType === Node.TEXT_NODE)
          .map((node) => node.textContent?.trim() ?? '')
          .join(' ')
          .trim();
        if (own) {
          const surface = behind(element, root);
          const ink = over(rgba(getComputedStyle(element).color), surface);
          text.push({
            text: own.slice(0, 40),
            indicator: own === '◆' && element.getAttribute('aria-hidden') === 'true',
            ratio: ratio(ink, surface),
            ink: `rgb(${ink.slice(0, 3).map(Math.round)})`,
            surface: `rgb(${surface.slice(0, 3).map(Math.round)})`,
          });
        }
        // A card's own surface and boundary: the question block.
        if (
          element.matches(
            '.question-compact-block:not([data-multiple]), .question-compact-block[data-multiple] > .question-group-row:first-child, .question-compact-block[data-multiple] > .question-group-row[data-answered]',
          )
        ) {
          const style = getComputedStyle(element);
          // Both draw their rule as a border (the block's top and bottom); neither carries an outline.
          const border = `${style.borderTopWidth} ${style.borderTopStyle} ${style.borderTopColor}`;
          cards.push({
            selector: element.className.split(' ')[0],
            fill: style.backgroundColor,
            rule: border,
            other: style.outlineStyle,
          });
        }
      }
    }
    return { text, cards };
  }, backdrop);

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    for (const [paint, { options, backdrop }] of Object.entries(pages))
      test(`cards stay readable on a ${paint} page in the ${theme} theme at ${width}`, async ({
        page,
      }) => {
        await page.setViewportSize({ width, height: 1100 });
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await page.goto('/');
        const failures: Awaited<ReturnType<typeof measure>>['text'] = [];
        for (const [name, mount] of Object.entries(cases))
          await test.step(name, async () => {
            await run(page, 'mount', { statusAgents: name === 'reading' });
            await mount(page, options);
            await expect(
              page.locator('.inline-block-layer:not([data-detached])').first(),
            ).toBeVisible();
            await expect(
              page.frameLocator('#ask-page-fixture iframe').locator('html'),
            ).toHaveAttribute('data-theme', theme);
            // The frame reports what the page paints once it has loaded; a bare page paints white.
            const cardsOnPage = name === 'question group' || name === 'question';
            const scheme = paint === 'dark' ? 'dark' : 'light';
            if (cardsOnPage)
              await expect(
                page
                  .locator('.page-cards', {
                    has: page.locator('.inline-block-layer:not([data-detached])'),
                  })
                  .first(),
              ).toHaveAttribute('data-theme', scheme);
            const capture = async (state = '') => {
              const captures = process.env.COLAB_CONTRAST_CAPTURE_DIR;
              if (!captures) return;
              mkdirSync(captures, { recursive: true });
              await page.screenshot({
                fullPage: true,
                path: `${captures}/${name.replaceAll(' ', '-')}${state}-${paint}-${theme}-${width}.png`,
              });
            };
            await capture();
            const { text, cards } = await measure(page, backdrop);
            const inspect = async (selector: string) => {
              const target = page.locator(selector);
              await expect(target).toBeVisible();
              const sample = await measure(page, backdrop);
              const words = (await target.innerText()).trim().slice(0, 40);
              expect(sample.text.map((entry) => entry.text)).toContain(words);
              text.push(...sample.text);
            };
            if (name === 'reading') {
              const band = page.locator('[data-inline-reading]');
              await band.getByRole('button', { name: labels.readingMark, exact: true }).click();
              await expect(band).toHaveAttribute('data-reading-state', 'read');
              await run(page, 'readingDelivery', 'unavailable');
              await band.getByRole('button', { name: labels.readingWhy, exact: true }).click();
              await inspect('.reading-reason');
              await capture('-why');
            }
            if (name === 'review') {
              const card = page.locator('.review-card');
              await expect(card.locator('.review-recipient')).toBeVisible();
              await card
                .getByRole('button', { name: labels.reviewNeedsChange, exact: true })
                .click();
              const request = 'Please shorten this paragraph.';
              await card.getByLabel(labels.reviewChangeLabel, { exact: true }).fill(request);
              await inspect('.review-field label');
              await capture('-field');
              await card
                .getByRole('button', { name: labels.reviewChangeSend, exact: true })
                .click();
              await expect(card.locator('.review-note')).toHaveText(request);
              await inspect('.review-note');
              await capture('-sent');
            }
            if (process.env.CONTRAST_DEBUG)
              console.log(
                name,
                paint,
                theme,
                JSON.stringify(text.map((t) => [t.text, t.ratio.toFixed(2), t.ink, t.surface])),
                JSON.stringify(cards),
              );
            expect(text.length).toBeGreaterThan(0);
            // A measurement that is not a number would pass every bound below.
            expect(text.every((entry) => Number.isFinite(entry.ratio))).toBe(true);
            // Text requires 4.5:1; an aria-hidden status glyph is a non-text indicator (3:1).
            failures.push(...text.filter((entry) => entry.ratio < (entry.indicator ? 3 : 4.5)));
            // Every card is the painted scheme's sheet with a 1px light rule and no dark edge; the 3:1 boundary
            // floor does not apply to it, by Ben's decision (#4068, as for floating panels in #4025).
            const sheet = rgb(tokens.browser.surface.sheet[scheme]);
            const rule = rgb(tokens.browser.surface.rule[scheme]);
            // A reading and a review band hold no card of these two kinds.
            if (cardsOnPage) expect(cards.length).toBeGreaterThan(0);
            expect(
              cards.filter(
                (card) =>
                  card.fill !== sheet || card.rule !== `1px solid ${rule}` || card.other !== 'none',
              ),
            ).toEqual([]);
          });
        // Report both bands even when the first one fails.
        expect(failures).toEqual([]);
      });

for (const [width, theme, painted] of [
  [1200, 'light', 'dark'],
  [1200, 'dark', 'light'],
  // Wide framed pages put their outline at the screen edge (#7155).
  [1440, 'light', 'dark'],
  [1512, 'light', 'dark'],
  [1512, 'dark', 'light'],
  [390, 'light', 'dark'],
] as const) {
  test(`HTML outline stays legible on a ${painted} page in the ${theme} app at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
    await page.goto('/');
    await page.mouse.move(width / 2, 450);
    await run(page, 'mount', { layout: 'column' });
    const paper = pages[painted].backdrop;
    const ink = rgb(tokens.browser.color.text[painted]);
    await run(
      page,
      'authored',
      `<style>body { background: ${paper}; color: ${ink}; }</style>
       <h2>Overview</h2><p style="min-height:240px">Review the release checklist.</p>
       <h2>Decisions</h2><p style="min-height:240px">Pick the launch layout.</p>
       <h2>Next steps</h2><p style="min-height:240px">Publish the release notes.</p>`,
    );

    const frame = page.frameLocator('#ask-page-fixture iframe');
    await expect(frame.locator('body')).toHaveCSS('background-color', rgb(paper));
    // Compact controls sit over the author's paper. The desktop column shares
    // the shell's surface and must remain readable when the page theme differs.
    const scheme = width >= 1280 ? theme : painted;
    const outline = page.getByRole('navigation', { name: 'Page outline' });
    const sheet = rgb(tokens.browser.surface.sheet[scheme]);
    const rule = rgb(tokens.browser.surface.rule[scheme]);
    const shell = page.locator('#ask-page-fixture .tmt-ui-shell');
    await expect(shell).toHaveCSS('background-color', rgb(tokens.browser.surface.paper[theme]));

    const capture = async (state: string) => {
      const dir = process.env.COLAB_CONTRAST_CAPTURE_DIR;
      if (!dir) return;
      mkdirSync(dir, { recursive: true });
      await page.screenshot({
        path: `${dir}/outline-${theme}-app-${painted}-page-${width}-${state}.png`,
      });
    };
    if (width === 390) {
      const row = outline.locator('.page-outline-toggle');
      await expect(row).toBeVisible();
      await capture('row');
      await expect(outline).toHaveCSS('background-color', sheet);
      await expect(outline).toHaveCSS('border-top-color', rule);
      await expect(row).toHaveCSS('color', ink);
    } else if (width === 1200) {
      // Below the desktop edge presentation the HTML outline uses the compact toggle.
      const toggle = outline.locator('.page-outline-toggle');
      const panel = outline.locator('.page-outline-list');
      await expect(toggle).toHaveAttribute('aria-expanded', 'false');
      await capture('compact');
      await toggle.click();
      await expect(panel.getByRole('button', { name: 'Decisions', exact: true })).toBeVisible();
      await capture('panel');
      await expect(toggle).toHaveCSS('background-color', sheet);
      await expect(toggle).toHaveCSS('color', ink);
      await expect(panel).toHaveCSS('background-color', sheet);
      await expect(panel).toHaveCSS('border-top-color', rgb(tokens.browser.color.edge[painted]));
    } else {
      const strip = outline.locator('.page-outline-strip');
      const panel = outline.locator('.page-outline-float');
      await expect(strip).toHaveAttribute('aria-expanded', 'false');
      const ticks = strip.locator('.page-outline-bar');
      await expect(ticks).toHaveCount(3);
      const box = (await strip.boundingBox())!;
      const first = (await ticks.first().boundingBox())!;
      const last = (await ticks.last().boundingBox())!;
      if (process.env.COLAB_CONTRAST_CAPTURE_DIR) {
        const dir = process.env.COLAB_CONTRAST_CAPTURE_DIR;
        mkdirSync(dir, { recursive: true });
        await strip.screenshot({ path: `${dir}/outline-strip-close-${painted}-${width}.png` });
      }
      expect(first.y - box.y).toBeCloseTo(14, 0);
      expect(box.y + box.height - last.y - last.height).toBeCloseTo(14, 0);
      for (const tick of await ticks.all()) {
        const bar = (await tick.boundingBox())!;
        expect(bar.x + bar.width / 2).toBeCloseTo(box.x + box.width / 2, 1);
        expect(bar.x - box.x).toBeGreaterThanOrEqual(10);
        expect(box.x + box.width - bar.x - bar.width).toBeGreaterThanOrEqual(10);
      }
      await capture('strip');
      await expect(shell.locator('.tmt-side-rail').filter({ has: outline })).toHaveCSS(
        'background-color',
        sheet,
      );
      await expect(strip).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
      await strip.hover();
      await expect(panel.getByRole('button', { name: 'Decisions', exact: true })).toBeVisible();
      await capture('panel');
      await expect(strip).toHaveCSS('background-color', rgb(tokens.browser.surface.hover[scheme]));
      await expect(strip.locator('.page-outline-bar').first()).toHaveCSS(
        'background-color',
        rgb(tokens.browser.color.text[scheme]),
      );
      await expect(panel).toHaveCSS('background-color', sheet);
      await expect(panel).toHaveCSS('border-top-color', rule);
      await expect(panel.locator('.page-outline-float-title')).toHaveCSS(
        'color',
        rgb(tokens.browser.color.text[scheme]),
      );
      const assertRowPaint = async (list: typeof outline, mode: string) => {
        const current = list.getByRole('button', { name: 'Overview', exact: true });
        const hovered = list.getByRole('button', { name: 'Decisions', exact: true });
        await expect(current).toHaveAttribute('aria-current', 'location');
        await hovered.hover();
        const hoverColor = rgb(tokens.browser.surface.hover[scheme]);
        const measure = (row: typeof current) =>
          row.evaluate((node) => {
            const box = node.getBoundingClientRect();
            const css = getComputedStyle(node);
            return {
              top: box.top,
              bottom: box.bottom,
              paintTop: box.top + parseFloat(css.borderTopWidth),
              paintBottom: box.bottom - parseFloat(css.borderBottomWidth),
            };
          });
        for (const row of [current, hovered]) {
          await expect(row).toHaveCSS(
            'background-color',
            row === current ? rgb(tokens.browser.surface.selection[scheme]) : hoverColor,
          );
          await expect(row).toHaveCSS('background-clip', 'padding-box');
        }
        const a = await measure(current);
        const b = await measure(hovered);
        expect(b.top - a.bottom).toBe(0);
        expect(b.paintTop - a.paintBottom).toBe(2);
        const gapIsClickable = await current.evaluate((node, gap) => {
          const next = node.closest('li')?.nextElementSibling?.querySelector('button');
          const box = node.getBoundingClientRect();
          const x = box.left + box.width / 2;
          // Chromium can assign the seam pixel to either row when layout is fractional.
          // Every sample between the two painted backgrounds must still hit a row.
          return [0, 0.5, 1, 1.5, 2].every((offset) => {
            const hit = document.elementFromPoint(x, gap + offset)?.closest('button');
            return hit === node || hit === next;
          });
        }, a.paintBottom);
        expect(gapIsClickable).toBe(true);
        const dir = process.env.COLAB_CONTRAST_CAPTURE_DIR;
        if (dir) {
          await list.screenshot({
            path: `${dir}/outline-adjacent-${mode}-${painted}-${width}.png`,
          });
        }
      };
      await assertRowPaint(panel.locator('.page-outline-list'), 'floating');
      await outline.getByRole('button', { name: 'Open outline column', exact: true }).click();
      await expect(outline).toHaveAttribute('data-inline-pinned', '');
      await assertRowPaint(outline.locator('.page-outline-list'), 'pinned');
    }
  });
}
