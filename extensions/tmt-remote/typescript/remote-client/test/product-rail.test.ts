import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';

// Design is a product rail module (#5866, #5873): Colab's Design extra, beside Colab, served by
// the active shell’s design/ fallback. The door's shell script ships that one fixed item.
it('ships the Design rail item, routed to Colab, in the product shell', () => {
  const shell = readFileSync(new URL('../../../assets/remote-v1.js', import.meta.url), 'utf8');
  expect(shell).toContain(
    String.raw`var pageBase = /^\/colab(?:\/|$)/.test(globalThis.location?.pathname ?? "") ? "/colab" : "/page";`,
  );
  expect(shell).toContain('var pageHome = pageBase + "/";');
  expect(shell).toMatch(
    /id: "design",\s*label: "Design",\s*icon: "palette",\s*path: pageHome \+ "design\/"/,
  );
});
