import { readFileSync } from 'node:fs';
import { expect, test } from '@playwright/test';
import { servePageRuntime } from './page-runtime.js';

// Temporary: pictures for the visual review of #8101. This file goes before the merge.
const bundle = JSON.parse(
  readFileSync(
    new URL('../../../../../design/systems/tmt-gui/generated/bundle.json', import.meta.url),
    'utf8',
  ),
);
const mockups: string[] = [
  '<div style="max-width:640px;padding:24px 40px"><tmt-ui-block-document><tmt-ui-block label="Heading" kind="heading"><tmt-ui-heading-block>這週的計畫</tmt-ui-heading-block></tmt-ui-block><tmt-ui-block label="Paragraph" selected handle><tmt-ui-text-block>週五前先完成備份和開關，沒有問題再開給所有新頁面。</tmt-ui-text-block></tmt-ui-block></tmt-ui-block-document><div style="margin:8px 0 0 16px"><tmt-ui-block-menu label="Block actions" kind="actions" items="Comment, Copy link to block, Turn into, Earlier text…, Duplicate, Delete" active="Earlier text…"></tmt-ui-block-menu></div></div>',
  '<div style="max-width:720px;padding:24px"><tmt-ui-surface level="modal"><div style="padding:20px"><h2 style="margin:0 0 16px;font-size:var(--tmt-ui-card-title-size);line-height:var(--tmt-ui-card-title-line-height)">Earlier text</h2><div style="display:grid;grid-template-columns:200px 1fr;gap:20px"><div><ul aria-label="Versions" style="list-style:none;margin:0;padding:0;display:grid;gap:2px"><li style="display:flex;gap:10px;align-items:center;padding:8px 10px;border-radius:6px;"><tmt-ui-browser-avatar name="Ben" kind="person" size="s" decorative></tmt-ui-browser-avatar><span><strong style="font-weight:600">Today 14:20</strong><br><span style="color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">Ben</span></span></li><li style="display:flex;gap:10px;align-items:center;padding:8px 10px;border-radius:6px;background:var(--tmt-ui-color-edge);" aria-current="true"><tmt-ui-browser-avatar name="tmt-gui-lead" kind="agent" size="s" decorative></tmt-ui-browser-avatar><span><strong style="font-weight:600">Today 13:50</strong><br><span style="color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">tmt-gui-lead</span></span></li><li style="display:flex;gap:10px;align-items:center;padding:8px 10px;border-radius:6px;"><tmt-ui-browser-avatar name="Ben" kind="person" size="s" decorative></tmt-ui-browser-avatar><span><strong style="font-weight:600">Yesterday 18:10</strong><br><span style="color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">Ben</span></span></li><li style="display:flex;gap:10px;align-items:center;padding:8px 10px;border-radius:6px;"><tmt-ui-browser-avatar name="Ben" kind="person" size="s" decorative></tmt-ui-browser-avatar><span><strong style="font-weight:600">Dec 16, 09:30</strong><br><span style="color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">Ben</span></span></li></ul></div><div><p style="margin:0;line-height:1.7">週五前先完成備份和開關，<mark style="background:var(--tmt-ui-color-mark-yellow);color:inherit;border-radius:3px">週末由 Ben 試用兩頁，</mark>沒有問題再開給所有新頁面。</p><p style="margin:12px 0 0;color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">Highlighted: not in the text now. Earlier text is kept for 7 days.</p></div></div><div style="display:flex;justify-content:flex-end;gap:8px;margin-top:20px"><tmt-ui-button variant="outline">Copy</tmt-ui-button> <tmt-ui-button>Put this text back</tmt-ui-button></div></div></tmt-ui-surface></div>',
  '<div style="max-width:560px;padding:24px"><tmt-ui-surface level="modal"><div style="padding:20px"><h2 style="margin:0 0 8px;font-size:var(--tmt-ui-card-title-size);line-height:var(--tmt-ui-card-title-line-height)">Removed blocks</h2><ul style="list-style:none;margin:0;padding:0"><li style="display:flex;gap:12px;align-items:center;justify-content:space-between;padding:10px 0;border-bottom:1px solid var(--tmt-ui-color-edge)"><span>舊的時程表，先不要用這版<br><span style="color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">Paragraph · removed by Ben · today 11:05</span></span><tmt-ui-button variant="outline" size="sm">Put back</tmt-ui-button></li><li style="display:flex;gap:12px;align-items:center;justify-content:space-between;padding:10px 0;border-bottom:1px solid var(--tmt-ui-color-edge)"><span>要先問 PM 的三件事<br><span style="color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">To-do · removed by tmt-gui-lead · yesterday 17:40</span></span><tmt-ui-button variant="outline" size="sm">Put back</tmt-ui-button></li></ul><p style="margin:12px 0 0;color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">Removed blocks are kept for 7 days.</p></div></tmt-ui-surface></div>',
  '<div style="padding:20px 16px"><h2 style="margin:0 0 12px;font-size:var(--tmt-ui-card-title-size);line-height:var(--tmt-ui-card-title-line-height)">Earlier text</h2><p style="margin:0;line-height:1.7">週五前先完成備份和開關，<mark style="background:var(--tmt-ui-color-mark-yellow);color:inherit;border-radius:3px">週末由 Ben 試用兩頁，</mark>沒有問題再開給所有新頁面。</p><p style="margin:12px 0 0;color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">Highlighted: not in the text now. Earlier text is kept for 7 days.</p><div style="display:flex;gap:8px;margin:16px 0"><tmt-ui-button variant="outline">Copy</tmt-ui-button> <tmt-ui-button>Put this text back</tmt-ui-button></div><ul aria-label="Versions" style="list-style:none;margin:0;padding:0;display:grid;gap:2px"><li style="display:flex;gap:10px;align-items:center;padding:8px 10px;border-radius:6px;"><tmt-ui-browser-avatar name="Ben" kind="person" size="s" decorative></tmt-ui-browser-avatar><span><strong style="font-weight:600">Today 14:20</strong><br><span style="color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">Ben</span></span></li><li style="display:flex;gap:10px;align-items:center;padding:8px 10px;border-radius:6px;background:var(--tmt-ui-color-edge);" aria-current="true"><tmt-ui-browser-avatar name="tmt-gui-lead" kind="agent" size="s" decorative></tmt-ui-browser-avatar><span><strong style="font-weight:600">Today 13:50</strong><br><span style="color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">tmt-gui-lead</span></span></li><li style="display:flex;gap:10px;align-items:center;padding:8px 10px;border-radius:6px;"><tmt-ui-browser-avatar name="Ben" kind="person" size="s" decorative></tmt-ui-browser-avatar><span><strong style="font-weight:600">Yesterday 18:10</strong><br><span style="color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">Ben</span></span></li><li style="display:flex;gap:10px;align-items:center;padding:8px 10px;border-radius:6px;"><tmt-ui-browser-avatar name="Ben" kind="person" size="s" decorative></tmt-ui-browser-avatar><span><strong style="font-weight:600">Dec 16, 09:30</strong><br><span style="color:var(--tmt-ui-color-secondary);font-size:var(--tmt-ui-caption-size);line-height:var(--tmt-ui-caption-line-height)">Ben</span></span></li></ul></div>',
];

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`captures at ${width} ${theme}`, async ({ page }, info) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      const tint = () =>
        page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
      for (const kind of ['text', 'removed', 'empty', 'long', 'long-removed']) {
        await page.goto('/test/ask-page-browser.html');
        await tint();
        await page.evaluate(async (kind) => {
          const path = '/test/earlier-content-browser.tsx';
          (await import(path)).mount(kind);
        }, kind);
        await expect(page.getByRole('dialog')).toBeVisible();
        if (kind === 'text') await page.getByRole('button', { name: /Today 13:50/ }).click();
        await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
        await page.waitForTimeout(400);
        await page.screenshot({ path: info.outputPath(`built-${kind}.png`) });
      }
      await page.goto('/');
      await tint();
      await page.evaluate(async () => {
        const path = '/test/structured-page-browser.tsx';
        (await import(path)).mount('plan', { earlier: true });
      });
      const block = page.locator('#structured-page-fixture [data-block-id="p"]');
      await block.hover();
      await block.getByRole('button', { name: 'Block actions', exact: true }).click();
      await page.waitForTimeout(400);
      await page.screenshot({ path: info.outputPath('built-menu.png') });
      await servePageRuntime(page);
      for (const [index, markup] of mockups.entries()) {
        await page.goto('/test/ask-page-browser.html');
        await tint();
        await page.evaluate(
          async ([release, markup]) => {
            const path = '/src/renderer.ts';
            const { mountRenderer } = await import(path);
            const host = document.createElement('div');
            host.style.width = '100%';
            host.style.height = '860px';
            document.body.replaceChildren(host);
            await mountRenderer(
              host,
              `<meta name="tmt-ds" content="tmt-gui@0.1.0#${release.hash}">${markup}`,
              {
                signal: new AbortController().signal,
                onState: () => {},
                designSystem: {
                  release: async () => release,
                  draft: async () => release,
                  watch: () => () => {},
                },
              },
            );
          },
          [bundle, markup] as const,
        );
        await page.addStyleTag({
          content: 'iframe { width: 100% !important; height: 860px !important; border: 0; }',
        });
        await page.waitForTimeout(1500);
        await page.screenshot({ path: info.outputPath(`mockup-${index + 1}.png`) });
      }
    });
