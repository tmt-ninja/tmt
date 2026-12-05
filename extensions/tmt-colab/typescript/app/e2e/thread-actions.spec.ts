import { expect, test, type Page } from '@playwright/test';
import { mkdirSync } from 'node:fs';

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
    test(`discussion actions ${width}px ${theme}: quote, status and busy fences`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await page.goto('/');
      const thread = page.getByTestId('comment-thread');
      const resolve = page.getByRole('button', { name: 'Resolve', exact: true });
      const reopen = page.getByRole('button', { name: 'Reopen', exact: true });
      const capture = async (state: string) => {
        const directory = process.env.COLAB_1804B_CAPTURE_DIR;
        if (!directory) return;
        mkdirSync(directory, { recursive: true });
        await page.screenshot({ path: `${directory}/${width}-${theme}-discussion-${state}.png` });
      };
      for (const state of ['open', 'agent', 'person', 'disabled', 'chat', 'deleted']) {
        await run(page, 'mountWindow', `capture-${state}`);
        await expect(thread).toHaveAttribute('data-layout', 'discussion');
        await expect(thread.locator('.conversation-history')).toBeVisible();
        await expect(thread.locator('.resolved-summary')).toHaveCount(0);
        if (state === 'deleted') {
          await expect(thread.getByRole('combobox')).toHaveCount(0);
          await expect(resolve).toHaveCount(0);
          await expect(reopen).toHaveCount(0);
        } else if (state === 'disabled') {
          await expect(resolve).toBeDisabled();
          await expect(
            thread.getByRole('button', { name: 'Message actions', exact: true }),
          ).toBeDisabled();
        } else if (state === 'agent' || state === 'person') {
          await expect(reopen).toBeEnabled();
          await reopen.focus();
          await page.keyboard.press('Tab');
          await expect(reopen).not.toBeFocused();
          await page.keyboard.press('Shift+Tab');
          await expect(reopen).toBeFocused();
        } else if (state === 'open') {
          await expect(resolve).toBeEnabled();
          await expect(thread.locator('.discussion-quote')).toHaveText('Frozen original quote');
        }
        if (state === 'deleted' || state === 'disabled')
          expect(await run(page, 'windowProof')).toEqual({ statusCalls: 0, closes: 0 });
        await expect(
          thread.getByRole('button', { name: 'Delete thread', exact: true }),
        ).toHaveCount(0);
        await capture(state);
      }
      await run(page, 'mountWindow', 'capture-open');
      const input = thread.getByRole('combobox', { name: 'Message', exact: true });
      await input.fill('Reply draft with a retained caret.');
      await resolve.click();
      const busy = page.getByRole('button', { name: 'Resolving…', exact: true });
      await expect(busy).toBeDisabled();
      await expect(busy).toHaveAttribute('aria-busy', 'true');
      expect(await run(page, 'windowProof')).toEqual({ statusCalls: 1, closes: 0 });
      await capture('busy');
      await run(page, 'finishWindowStatus', 'failed');
      await expect(thread.getByRole('alert')).toBeVisible();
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
