// @vitest-environment jsdom
import { expect, it, vi } from 'vite-plus/test';
import { adoptDiagramRules } from '../src/diagram-paint.js';

it('skips a rejected selector, confines the remaining rules, and disposes its sheet', () => {
  // JSDOM parses ordinary CSSStyleSheet rules but does not expose constructable replaceSync.
  const NativeSheet = CSSStyleSheet;
  vi.stubGlobal(
    'CSSStyleSheet',
    class extends NativeSheet {
      insertRule(rule: string, index?: number) {
        // The JSDOM shim accepts pseudo-elements inside :is(); simulate a CSSOM refusal.
        if (rule.startsWith(':is(.node::before)'))
          throw new DOMException('Invalid selector', 'SyntaxError');
        return super.insertRule(rule, index);
      }

      replaceSync(css: string) {
        const style = document.createElement('style');
        style.textContent = css;
        document.head.append(style);
        try {
          for (const rule of style.sheet!.cssRules)
            this.insertRule(rule.cssText, this.cssRules.length);
        } finally {
          style.remove();
        }
      }
    },
  );
  const doc = document.implementation.createHTMLDocument();
  const existing = new NativeSheet();
  doc.adoptedStyleSheets = [existing];
  doc.body.innerHTML = `
    <div class="node"></div>
    <svg id="diagram-other"><g class="node"></g></svg>
    <svg id="diagram-check"><g class="node"></g></svg>
    <div class="neighbour"></div>
  `;
  const drawing = doc.querySelector<SVGElement>('#diagram-check')!;
  let dispose: (() => void) | undefined;
  try {
    dispose = adoptDiagramRules(
      drawing,
      '#diagram-check { font-size: 16px } .node::before { content: none } .node, #diagram-check + .neighbour { fill: none }',
    );
    expect(doc.adoptedStyleSheets).toHaveLength(2);
    const rules = [...doc.adoptedStyleSheets[1]!.cssRules] as CSSStyleRule[];
    expect(rules).toHaveLength(2);
    for (const rule of rules) {
      expect(rule.selectorText).toMatch(/:where\(#diagram-check, #diagram-check \*\)$/);
      const matches = [...doc.querySelectorAll(rule.selectorText)];
      expect(matches).toHaveLength(1);
      expect(matches.every((node) => drawing.contains(node))).toBe(true);
    }
  } finally {
    dispose?.();
    vi.unstubAllGlobals();
  }
  expect(doc.adoptedStyleSheets).toEqual([existing]);
});
