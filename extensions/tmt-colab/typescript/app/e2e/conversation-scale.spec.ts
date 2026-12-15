import { expect, test } from '@playwright/test';
import { mkdir, writeFile } from 'node:fs/promises';
import { join } from 'node:path';

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`conversation scale at ${width}px ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await page.goto('/');
      for (const surface of ['annotation', 'chat'] as const)
        await test.step(surface, async () => {
          await page.evaluate(async (surface) => {
            const fixture = '/test/conversation-scale-browser.tsx';
            (await import(fixture)).mount(surface);
          }, surface);
          const window = page.getByTestId(
            surface === 'annotation' ? 'comment-thread' : 'chat-panel',
          );
          // Chat's turns are the shared chat bubbles and its composer the shared chat composer (#7026).
          const chat = surface === 'chat';
          const body = chat ? '.tmt-chat-bubble-body' : '.conversation-body';
          const byline = chat ? '.tmt-chat-bubble-meta' : '.comment-byline';
          await expect(
            window.getByRole('combobox', { name: 'Message', exact: true }),
          ).toContainText('Please check the spacing.');
          await expect(window.locator('.agent-chip[data-variant="chip"]')).toHaveCount(1);
          await expect(window.locator('[data-turn-role="agent"]')).toHaveCount(1);
          await page.evaluate(() => document.fonts.ready);
          const metrics = await window.evaluate((window) => {
            const selectors = {
              human: '[data-turn-role="user"]',
              message: '[data-turn-role="user"] .conversation-body',
              agent: '[data-turn-role="agent"]',
              agentMessage: '[data-turn-role="agent"] .conversation-body',
              byline: '.comment-byline',
              composer: '.conversation-composer',
              editor: '.rich-input-field',
              mention: '.agent-chip[data-variant="chip"]',
              helper: '.annotation-helper',
              hint: '.annotation-hint',
            };
            return Object.fromEntries(
              Object.entries(selectors).map(([name, selector]) => {
                const element = window.querySelector(selector);
                if (!element) return [name, null];
                const style = getComputedStyle(element);
                return [
                  name,
                  Object.fromEntries(
                    [
                      'fontSize',
                      'lineHeight',
                      'padding',
                      'margin',
                      'gap',
                      'minHeight',
                      'maxHeight',
                    ].map((property) => [property, style[property as keyof CSSStyleDeclaration]]),
                  ),
                ];
              }),
            );
          });
          const pill = await page.getByTestId('scale-annotate').evaluate((element) => {
            const style = getComputedStyle(element);
            return {
              fontSize: style.fontSize,
              lineHeight: style.lineHeight,
              padding: style.padding,
              gap: style.gap,
            };
          });
          const directory = process.env.COLAB_CAPTURE_DIR;
          if (directory) {
            await mkdir(directory, { recursive: true });
            const name = `${surface}-${width}-${theme}`;
            await writeFile(
              join(directory, `${name}.json`),
              JSON.stringify({ width, theme, surface, metrics, pill }, null, 2),
            );
            await page.screenshot({ path: join(directory, `${name}.png`), fullPage: true });
          }
          {
            // The composer's field is the 13px reading size of the design system's field.
            await expect(window.locator('.rich-input-field')).toHaveCSS('font-size', '13px');
            await expect(window.locator('.rich-input-field')).toHaveCSS('line-height', '20.8px');
            await expect(window.locator(body).first()).toHaveCSS(
              'font-size',
              chat ? '14px' : '13px',
            );
            await expect(window.locator(`[data-turn-role="agent"] ${body}`)).toHaveCSS(
              'font-size',
              chat ? '14px' : '13px',
            );
            // The bordered chip is caption size; its text beside it stays at the message size.
            await expect(window.locator('.agent-chip[data-variant="chip"]')).toHaveCSS(
              'font-size',
              '11px',
            );
            await expect(window.locator(byline).first()).toHaveCSS('font-size', '11px');
            // Discussion uses whole-pixel bylines so the composer stays fixed at scroll end.
            await expect(window.locator(byline).first()).toHaveCSS(
              'line-height',
              chat ? '16.5px' : '17px',
            );
            await expect(window.locator('.conversation-composer')).toHaveCSS(
              'padding',
              chat ? '12px 16px 16px' : '12px 0px 16px',
            );
            // Chat's field is the frame: 8px in from its 1px edge, the text on that inline padding.
            if (chat) {
              await expect(window.locator('.tmt-chat-composer-field')).toHaveCSS('padding', '8px');
              await expect(window.locator('.rich-input-field')).toHaveCSS('padding-left', '0px');
              await expect(window.locator('.rich-input-field')).toHaveCSS('padding-right', '0px');
            }
            if (!chat) {
              await expect(window).toHaveAttribute('data-layout', 'discussion');
            }
            await page.evaluate(async () => {
              const fixture = '/test/conversation-scale-browser.tsx';
              (await import(fixture)).mountInline();
            });
            await expect(page.locator('#scale-fixture .conversation-turn')).toHaveCSS(
              'padding',
              '8px 16px',
            );
          }
        });
    });
