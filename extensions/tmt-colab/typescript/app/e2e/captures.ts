import type { Page } from '@playwright/test';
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
