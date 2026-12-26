import { expect, test, type Locator, type Page } from '@playwright/test';
import { fixturePage } from './ask-fixture.js';

/** The contrast of a control's words with what is drawn behind them, and both colours. */
const contrast = (control: Locator) =>
  control.evaluate((button) => {
    const canvas = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!;
    const rgba = (value: string) => {
      canvas.clearRect(0, 0, 1, 1);
      canvas.fillStyle = value;
      canvas.fillRect(0, 0, 1, 1);
      const [r, g, b, a] = canvas.getImageData(0, 0, 1, 1).data;
      return [r!, g!, b!, a! / 255];
    };
    const over = (top: number[], below: number[], opacity = 1) => {
      const alpha = top[3]! * opacity;
      return [0, 1, 2].map((i) => top[i]! * alpha + below[i]! * (1 - alpha)).concat(1);
    };
    const words = button.querySelector('.tmt-ui-action-label') ?? button;
    let ink = rgba(getComputedStyle(words).color);
    let fill: number[] | undefined;
    // From the root to the button: each fill over what is behind it.
    const line: Element[] = [];
    for (let node: Element | null = button; node; node = node.parentElement) line.unshift(node);
    let behind = [255, 255, 255, 1];
    for (const node of line) {
      const { backgroundColor, opacity } = getComputedStyle(node);
      fill = over(rgba(backgroundColor), behind, Number(opacity));
      if (node === button) ink = over(ink, over(rgba(backgroundColor), behind), 1);
      if (node === button) ink = over([...ink.slice(0, 3), 1], behind, Number(opacity));
      behind = fill;
    }
    // A selected surface is tinted over, its buttons too.
    const block = button.closest('[data-chosen="surface"]');
    if (block) {
      const tint = rgba(getComputedStyle(block, '::after').backgroundColor);
      ink = over(tint, ink);
      behind = over(tint, behind);
    }
    const light = (color: number[]) =>
      [0.2126, 0.7152, 0.0722].reduce((sum, weight, i) => {
        const part = color[i]! / 255;
        return sum + weight * (part <= 0.03928 ? part / 12.92 : ((part + 0.055) / 1.055) ** 2.4);
      }, 0);
    const [high, low] = [light(ink), light(behind)].sort((a, b) => b - a) as [number, number];
    const name = (color: number[]) => color.slice(0, 3).map(Math.round).join(' ');
    return { ratio: (high + 0.05) / (low + 0.05), words: name(ink), fill: name(behind) };
  });

async function mount(page: Page, theme: 'light' | 'dark') {
  await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
  await page.goto(fixturePage);
  await page.evaluate(async () => {
    const path = '/test/button-states-browser.tsx';
    (await import(path)).mount();
  });
}

/** Labels that the palette gives less than 4.5 today, at the least in light and in dark (QA-412). A
 * selected block is tinted over, its buttons too. Every other label has 4.5. An entry goes once the
 * palette is better; none is added for a new button. */
const faint: readonly (readonly [place: string, control: RegExp, light: number, dark: number])[] = [
  ['page', /^Button destructive, \w+ (at rest|with focus)$/, 4.5, 4.1],
  ['selected block', /^Button destructive, \w+ (at rest|with focus)$/, 3.9, 2.7],
  ['selected block', /^Button destructive, (button|link) (under the pointer|pressed)$/, 3.7, 3.2],
  ['selected block', /^Button \w+, busy /, 3.1, 3.2],
  ['selected block', /^BrowserAction ghost, (button at rest|busy )/, 3, 2.8],
  ['selected block', /^BrowserAction destructive, /, 4, 3],
];
/** Words of a disabled button are faint on purpose, but a label in the color of its fill is 1. */
const DISABLED = 1.7;
const least = (theme: 'light' | 'dark', place: string, control: string) => {
  if (control.includes(', disabled ')) return DISABLED;
  const known = faint.find(([where, which]) => where === place && which.test(control));
  return known ? known[theme === 'light' ? 2 : 3] : 4.5;
};

for (const theme of ['light', 'dark'] as const)
  test(`every button keeps readable words in every state, ${theme}`, async ({ page }) => {
    await mount(page, theme);
    const rows = page.locator('[data-buttons]');
    await expect(rows).toHaveCount(22);
    const faults: string[] = [];
    for (const place of ['page', 'selected block'])
      for (const row of await page
        .getByRole('region', { name: place })
        .locator('[data-buttons]')
        .all()) {
        const variant = await row.getAttribute('data-buttons');
        const check = async (control: Locator, state: string) => {
          const { ratio, words, fill } = await contrast(control);
          const line = `${place}, ${variant}, ${state}: ${ratio.toFixed(2)} (${words} on ${fill})`;
          if (process.env.BUTTON_STATES) console.log(`${theme}, ${line}`);
          if (ratio < least(theme, place, `${variant}, ${state}`)) faults.push(line);
        };
        const link = row.getByRole('link', { name: 'Link' });
        for (const [kind, control] of [
          ['button', row.getByRole('button', { name: 'Ready' })],
          ...((await link.count()) ? [['link', link] as const] : []),
        ] as const) {
          await page.mouse.move(0, 0);
          await check(control, `${kind} at rest`);
          await control.hover();
          await check(control, `${kind} under the pointer`);
          await page.mouse.down();
          await check(control, `${kind} pressed`);
          await page.mouse.up();
          await page.mouse.move(0, 0);
          await page.keyboard.press('Shift');
          await control.focus();
          await check(control, `${kind} with focus`);
          await control.blur();
        }
        for (const state of ['Busy', 'Disabled']) {
          const control = row.getByRole('button', { name: state });
          await control.hover({ force: true });
          await check(control, `${state.toLowerCase()} under the pointer`);
        }
      }
    expect(faults).toEqual([]);
  });
