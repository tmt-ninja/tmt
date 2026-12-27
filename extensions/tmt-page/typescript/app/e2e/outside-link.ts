import { expect, type Locator } from '@playwright/test';

export const longOutsidePath = `review/${'release-checklist-and-implementation-notes-'.repeat(5)}?tab=discussion#follow-up`;

/** The top-layer confirmation belongs to its opener's content, clear of the persistent chrome. */
export async function expectOutsideLinkPlacement(bar: Locator, surface: Locator) {
  await expect(bar).toBeVisible();
  await expect(surface).toBeVisible();
  const owner = (await surface.elementHandle())!;
  await expect
    .poll(() =>
      bar.evaluate((node, surface) => {
        const bar = node.getBoundingClientRect();
        const bounds = surface.getBoundingClientRect();
        const page = surface.closest('.page')!;
        const chrome = [
          ...page.querySelectorAll(
            '.tmt-side-rail, .tmt-side-panel .tmt-ui-tabs-header, .tmt-side-panel-header',
          ),
        ].filter((element) => element.getClientRects().length);
        return {
          contained:
            bar.left >= Math.max(0, bounds.left) &&
            bar.top >= Math.max(0, bounds.top) &&
            bar.right <= Math.min(document.documentElement.clientWidth, bounds.right) &&
            bar.bottom <= Math.min(document.documentElement.clientHeight, bounds.bottom),
          covered: chrome.flatMap((element) => {
            const box = element.getBoundingClientRect();
            if (
              bar.left < box.right &&
              bar.right > box.left &&
              bar.top < box.bottom &&
              bar.bottom > box.top
            )
              return [element.className];
            return [...element.querySelectorAll('button')].flatMap((button) => {
              const rect = button.getBoundingClientRect();
              if (!rect.width || !rect.height || getComputedStyle(button).visibility === 'hidden')
                return [];
              const hit = document.elementFromPoint(
                rect.x + rect.width / 2,
                rect.y + rect.height / 2,
              );
              return button.contains(hit)
                ? []
                : [button.getAttribute('aria-label') ?? button.textContent];
            });
          }),
        };
      }, owner),
    )
    .toEqual({ contained: true, covered: [] });
}
