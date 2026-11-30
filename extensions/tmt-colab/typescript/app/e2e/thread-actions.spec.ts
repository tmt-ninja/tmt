import { expect, test, type Page } from '@playwright/test';
import { mkdirSync, writeFileSync } from 'node:fs';

const fixture = '/test/annotation-browser.tsx';
async function run(page: Page, method: string, argument?: string) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
const before = process.env.COLAB_1804B_CAPTURE_PHASE === 'before';
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const) {
    test(`thread actions ${width}px ${theme}: status, tooltip and busy fences`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await page.goto('/');
      const window = page.getByTestId('comment-thread');
      const capture = async (state: string) => {
        await page.mouse.move(width - 1, 899);
        const directory = process.env.COLAB_1804B_CAPTURE_DIR;
        if (!directory) return;
        mkdirSync(directory, { recursive: true });
        const name = `${width}-${theme}-${state}`;
        await page.screenshot({ path: `${directory}/${name}.png` });
        writeFileSync(
          `${directory}/${name}.json`,
          JSON.stringify(
            await window.evaluate((node) => ({
              title: node.querySelector('.thread-state')?.textContent,
              header: node.querySelector('.thread-bar')?.getBoundingClientRect().toJSON(),
              actions: node.querySelector('.thread-bar-actions')?.getBoundingClientRect().toJSON(),
              quote: node.querySelector('.annotation-quote')?.getBoundingClientRect().toJSON(),
              scrollTop: node.querySelector('.thread-messages')?.scrollTop,
              focus: document.activeElement?.getAttribute('aria-label'),
              buttons: Array.from(node.querySelectorAll('button')).map((button) => ({
                label: button.getAttribute('aria-label') || button.textContent,
                disabled: button.disabled,
                busy: button.getAttribute('aria-busy'),
                title: button.getAttribute('title'),
                rect: button.getBoundingClientRect().toJSON(),
              })),
            })),
            null,
            2,
          ),
        );
      };
      for (const state of ['open', 'agent', 'person', 'disabled', 'chat', 'deleted']) {
        await run(page, 'mountWindow', `capture-${state}`);
        await expect(window).toBeVisible();
        const title = window.locator('.thread-state');
        await expect(title).toContainText(
          state === 'agent'
            ? 'Resolved by Release coordination assistant'
            : state === 'person'
              ? 'Resolved by Browser'
              : state === 'deleted'
                ? 'Deleted thread'
                : 'Open',
        );
        if (state === 'agent' || state === 'person') {
          await expect(window.locator('.conversation-history')).toBeHidden();
          await capture(`${state}-collapsed`);
          await window.getByRole('button', { name: 'Show conversation', exact: true }).click();
          await expect(window.locator('.conversation-history')).toBeVisible();
        }
        if (!before) {
          const actions = window.locator('.thread-bar-actions');
          const titleRect = (await title.boundingBox())!;
          const actionRect = (await actions.boundingBox())!;
          expect(titleRect.x + titleRect.width).toBeLessThanOrEqual(actionRect.x);
          expect(
            Math.abs(titleRect.y + titleRect.height / 2 - actionRect.y - actionRect.height / 2),
          ).toBeLessThan(2);
          await expect(actions.locator('button')).toHaveCount(
            state === 'chat' || state === 'deleted' ? 1 : 2,
          );
          for (const button of await actions.locator('button').all())
            await expect(button).toHaveClass(/tmt-ui-icon-action-control/);
          expect(await actions.locator('button[title]').count()).toBe(0);
          await expect(
            window.getByRole('button', { name: 'Delete thread', exact: true }),
          ).toHaveCount(0);
          if (state !== 'deleted')
            await expect(
              page.getByRole('button', { name: /^Send(?: · to .+)?$/, exact: true }),
            ).toHaveAttribute('data-variant', 'primary');
        }
        if (state === 'deleted') {
          await expect(window).toContainText(
            'Keep the conversation beside the selected page text.',
          );
          await expect(window.getByRole('combobox')).toHaveCount(0);
          await expect(
            window.getByRole('button', { name: 'Resolve thread', exact: true }),
          ).toHaveCount(0);
          await expect(window.getByRole('button', { name: 'Reopen', exact: true })).toHaveCount(0);
          expect(await run(page, 'windowProof')).toEqual({ statusCalls: 0, closes: 0 });
        } else if (state === 'disabled') {
          await expect(
            window.getByRole('button', { name: 'Message actions', exact: true }),
          ).toBeDisabled();
        } else {
          await window.getByTestId('comment-entry').hover();
          await window.getByRole('button', { name: 'Message actions', exact: true }).click();
          await expect(window.getByRole('menuitem', { name: 'Delete', exact: true })).toBeVisible();
          await page.keyboard.press('Escape');
        }
        await capture(state);
        if (state === 'open') {
          const history = window.locator('.thread-messages');
          await history.evaluate((node) => {
            node.scrollTop = 0;
          });
          await expect(window.locator('.thread-state')).toHaveAttribute(
            'title',
            'Frozen original quote',
          );
          // The window keeps the quote under its accent rule, as a new annotation's does, so it does
          // not change height at the first send.
          await expect(window.locator('blockquote')).toHaveCount(1);
          await expect(window.locator('blockquote.annotation-quote')).toHaveText(
            'Frozen original quote',
          );
          expect(await history.evaluate((node) => node.scrollTop)).toBe(0);
          await capture('quote-top');
        }
        if (state === 'agent') {
          const reopen = window.getByRole('button', { name: 'Reopen', exact: true });
          await reopen.focus();
          await page.keyboard.press('Tab');
          await page.keyboard.press('Shift+Tab');
          if (!before)
            await expect(reopen.locator('..').locator('.tmt-ui-icon-action-tooltip')).toBeVisible();
          await capture('focus-reopen');
        }
        if (state === 'disabled') {
          await expect(
            window.getByRole('button', { name: 'Resolve thread', exact: true }),
          ).toBeDisabled();
          await expect(
            window.getByRole('button', { name: 'Delete thread', exact: true }),
          ).toHaveCount(0);
          expect(await run(page, 'windowProof')).toEqual({ statusCalls: 0, closes: 0 });
        }
      }
      await run(page, 'mountWindow', 'capture-open');
      const input = page.getByRole('combobox', { name: 'Message', exact: true });
      await input.fill('Reply draft with a retained caret.');
      await capture('reply');
      for (const label of ['Resolve thread', 'Collapse thread']) {
        const button = window.getByRole('button', { name: label, exact: true });
        await button.focus();
        await page.keyboard.press('Tab');
        await page.keyboard.press('Shift+Tab');
        await expect(button).toBeFocused();
        if (!before) {
          const tooltip = button.locator('..').locator('.tmt-ui-icon-action-tooltip');
          await expect(tooltip).toBeVisible();
          await expect(tooltip).toHaveText(label === 'Collapse thread' ? 'Collapse · Esc' : label);
          await page.keyboard.press('Escape');
          await expect(tooltip).toBeHidden();
          expect(await run(page, 'windowProof')).toEqual({ statusCalls: 0, closes: 0 });
          await page.keyboard.press('Tab');
          await page.keyboard.press('Shift+Tab');
          await expect(tooltip).toBeVisible();
        }
        await capture(`focus-${label === 'Resolve thread' ? 'resolve' : 'close'}`);
      }
      await window.getByRole('button', { name: 'Resolve thread', exact: true }).click();
      await expect(window.getByRole('button', { name: 'Resolving…', exact: true })).toBeDisabled();
      await expect(
        window.getByRole('button', { name: 'Collapse thread', exact: true }),
      ).toBeDisabled();
      await expect(window.getByRole('button', { name: 'Delete thread', exact: true })).toHaveCount(
        0,
      );
      if (!before)
        await expect(
          window.getByRole('button', { name: 'Resolving…', exact: true }),
        ).toHaveAttribute('aria-busy', 'true');
      await capture('busy');
      expect(await run(page, 'windowProof')).toEqual({ statusCalls: 1, closes: 0 });
      await run(page, 'finishWindowStatus', 'failed');
      await expect(window.getByRole('alert')).toBeVisible();
      await expect(input).toHaveText('Reply draft with a retained caret.', { useInnerText: true });
    });
    test(`thread submits ${width}px ${theme}: visible busy feedback and retained failed draft`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await page.goto('/');
      for (const kind of ['edit']) {
        await run(page, 'mountWindow', kind === 'post' ? 'capture-compose' : 'capture-open');
        {
          await page.getByRole('button', { name: 'Message actions', exact: true }).click();
          await page.getByRole('menuitem', { name: 'Edit', exact: true }).click();
        }
        const input = page.getByRole('combobox', {
          name: kind === 'post' ? 'Post comment' : 'Edit comment',
          exact: true,
        });
        const draft = `Retain this ${kind} draft on failure.`;
        await input.fill(draft);
        const form = input.locator('xpath=ancestor::form');
        const submit = form.locator('.comment-actions > button:not([type="button"])');
        await submit.click();
        await expect(submit).toBeDisabled();
        if (!before) {
          await expect(submit).toHaveAttribute('aria-busy', 'true');
          await expect(
            submit.locator('.tmt-ui-action-mark[data-busy="true"] .tmt-ui-busy-mark'),
          ).toBeVisible();
        }
        expect(await run(page, 'windowWriteProof')).toEqual({ writes: 1, captured: [draft] });
        const directory = process.env.COLAB_1804B_CAPTURE_DIR;
        if (directory) {
          mkdirSync(directory, { recursive: true });
          await input.scrollIntoViewIfNeeded();
          await page.screenshot({ path: `${directory}/${width}-${theme}-submit-${kind}-busy.png` });
        }
        await run(page, 'finishWindowWrite', 'failed');
        await expect(page.getByRole('alert')).toBeVisible();
        await expect(input).toHaveText(draft, { useInnerText: true });
        await expect(submit).toBeEnabled();
        if (!before) await expect(submit.locator('.tmt-ui-action-mark')).toBeHidden();
        expect(await run(page, 'windowWriteProof')).toEqual({ writes: 1, captured: [draft] });
      }
    });
    test(`page icon actions ${width}px ${theme}: disclosure keeps host Escape`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await page.goto('/');
      await page.evaluate(async () => {
        const path = '/test/page-layout-browser.tsx';
        (await import(path)).mount(
          '<h1>Review page</h1><p>Conversation tools stay beside the page.</p>',
        );
      });
      await expect(page.frameLocator('iframe').locator('h1')).toBeVisible();
      const capture = async (state: string) => {
        await page.mouse.move(width - 1, 899);
        const directory = process.env.COLAB_1804B_CAPTURE_DIR;
        if (!directory) return;
        await page.screenshot({ path: `${directory}/${width}-${theme}-header-${state}.png` });
      };
      const focus = async (name: string) => {
        const button = page.getByRole('button', { name, exact: true });
        await button.focus();
        await page.keyboard.press('Tab');
        await page.keyboard.press('Shift+Tab');
        await expect(button).toBeFocused();
        if (!before) {
          await expect(button).toHaveClass(/tmt-ui-icon-action-control/);
          await expect(button.locator('..').locator('.tmt-ui-icon-action-tooltip')).toBeVisible();
        }
        return button;
      };
      const more = await focus('More');
      await capture('focus-more');
      await more.press('ArrowDown');
      await expect(more).toHaveAttribute('aria-expanded', 'true');
      await expect(more.locator('..').locator('.tmt-ui-icon-action-tooltip')).toBeHidden();
      await capture('menu');
      await page.keyboard.press('Escape');
      await expect(more).toHaveAttribute('aria-expanded', 'false');
      await expect(more).toBeFocused();
      // Theme is the pill's menu foot (#7026): the pill opens it from the keyboard.
      await page
        .getByRole('button', { name: /^tmt · / })
        .locator('visible=true')
        .first()
        .press('Enter');
      const themeOption = page
        .getByRole('group', { name: 'Theme', exact: true })
        .getByRole('button', { name: theme === 'dark' ? 'Light' : 'Dark', exact: true });
      await themeOption.focus();
      await capture('focus-theme');
      await themeOption.press('Enter');
      await expect(page.locator('html')).toHaveAttribute(
        'data-theme',
        theme === 'dark' ? 'light' : 'dark',
      );
      await expect(themeOption).toHaveAttribute('aria-pressed', 'true');
      await expect(themeOption).toBeFocused();
    });
  }
