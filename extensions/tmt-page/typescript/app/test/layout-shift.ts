import { expect, type Page } from '@playwright/test';

type Shift = PerformanceEntry & {
  hadRecentInput: boolean;
  value: number;
  sources: { node: Node | null; previousRect: DOMRect; currentRect: DOMRect }[];
};
type Observed = typeof window & { takeShifts(): Shift[] };

/** Observe the top document from first paint, including shifts before the app starts. */
export async function watchLayout(page: Page) {
  await page.addInitScript(() => {
    if (window !== window.top) return;
    const entries: PerformanceEntry[] = [];
    const observer = new PerformanceObserver((list) => entries.push(...list.getEntries()));
    observer.observe({ type: 'layout-shift', buffered: true });
    (window as Observed).takeShifts = () =>
      [...entries.splice(0), ...observer.takeRecords()] as Shift[];
  });
}

/** Drain an independent phase after paint. CLS is the largest session, with
 * less than a second between changes and less than five seconds in total. What moved goes to the log. */
export async function layoutShift(page: Page) {
  return (await shifts(page)).peak;
}

async function shifts(page: Page) {
  const { peak, moved } = await page.evaluate(async () => {
    await document.fonts.ready;
    await new Promise<void>((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
    );
    let start = 0;
    let last = 0;
    let session = 0;
    let peak = 0;
    const moved: string[] = [];
    for (const event of (window as Observed).takeShifts()) {
      if (event.hadRecentInput) continue;
      for (const { node, previousRect: from, currentRect: to } of event.sources) {
        const name = `${node instanceof Element ? `${node.tagName}.${node.className}` : node?.nodeName} "${node?.textContent?.trim().slice(0, 40) ?? ''}"`;
        moved.push(
          `${name} ${[from.x, from.y, from.width, from.height]} -> ${[to.x, to.y, to.width, to.height]}`,
        );
      }
      if (!session || event.startTime - last >= 1000 || event.startTime - start >= 5000) {
        start = event.startTime;
        session = 0;
      }
      last = event.startTime;
      session += event.value;
      peak = Math.max(peak, session);
    }
    return { peak, moved };
  });
  const what = moved.join('; ');
  if (peak) console.log(`layout shift ${peak}: ${what}`);
  return { peak, what };
}

export async function expectStableLayout(page: Page, phase: string) {
  const { peak, what } = await shifts(page);
  expect(peak, `${phase}: ${what}`).toBeLessThanOrEqual(0.05);
}

/** Nothing moved at all; a failure names what did (#9224). */
export async function expectNoShift(page: Page, phase: string) {
  const { peak, what } = await shifts(page);
  expect(peak, `${phase}: ${what}`).toBe(0);
}
