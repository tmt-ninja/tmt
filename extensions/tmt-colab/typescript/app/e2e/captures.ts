import type { Locator, Page } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

/** Where design-review screenshots go: never a machine-specific path, so a spec passes on any host. */
export const captureDirectory = () =>
  process.env.COLAB_CAPTURE_DIR ?? path.join(tmpdir(), 'colab-app-captures');

/** A screenshot path in the capture directory, created on demand. */
export function capturePath(name: string) {
  const directory = captureDirectory();
  mkdirSync(directory, { recursive: true });
  return path.join(directory, name);
}

/** CI collects failure traces but discards the temporary design-review directory. Keep local
 * captures and explicit review runs. Never gate pixel assertions or report attachments. */
export const captureForReview = !process.env.CI || !!process.env.COLAB_CAPTURE_DIR;

/** Temporary review images only. Keep assertion inputs and attachments at the call site. */
export async function reviewScreenshot(page: Page, name: string, options?: { fullPage: boolean }) {
  if (captureForReview) await page.screenshot({ path: capturePath(name), ...options });
}

export const loadingCaptures = process.env.COLAB_LOADING_CAPTURE_DIR || undefined;

// Sample one full turn on the real CSS animation, without relying on wall-clock timing.
export async function captureTurn(mark: Locator, name: string) {
  if (!loadingCaptures) return;
  const page = mark.page();
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  try {
    await mark.scrollIntoViewIfNeeded();
    for (let step = 0; step < 24; step++) {
      await mark.evaluate((node, index) => {
        const animation = node
          .getAnimations({ subtree: true })
          .find((a) => a instanceof CSSAnimation && a.animationName === 'tmt-ui-busy');
        if (!animation) throw new Error('Missing stepped loading animation');
        animation.pause();
        animation.currentTime =
          ((index + 0.5) * Number(animation.effect!.getTiming().duration)) / 24;
      }, step);
      await mark.screenshot({
        path: `${loadingCaptures}/${name}-${String(step).padStart(2, '0')}.png`,
      });
    }
  } finally {
    await page.emulateMedia({ reducedMotion: 'reduce' });
  }
}
