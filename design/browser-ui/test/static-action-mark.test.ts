import { expect, it } from 'vite-plus/test';
import { createActionMark } from '../src/static';

class Node {
  className = '';
  dataset: Record<string, string> = {};
  attributes = new Map<string, string>();
  children: Node[] = [];
  constructor(readonly tag: string) {}
  setAttribute(name: string, value: string) {
    this.attributes.set(name, value);
  }
  append(child: Node) {
    this.children.push(child);
  }
}
const doc = {
  createElement: (tag: string) => new Node(tag),
  createElementNS: (_space: string, tag: string) => new Node(tag),
} as unknown as Document;

it('builds the reserved, hidden busy-mark slot with the shared circular arc', () => {
  const mark = createActionMark(doc) as unknown as Node;
  expect(mark.tag).toBe('span');
  expect(mark.className).toBe('tmt-ui-action-mark');
  expect(mark.attributes.get('aria-hidden')).toBe('true');
  expect(mark.dataset.busy).toBe('false');
  // The same markup BusyMark renders: busy mark > svg > one arc, classed, no style.
  const busy = mark.children[0]!;
  expect(busy.className).toBe('tmt-ui-busy-mark');
  const svg = busy.children[0]!;
  expect(svg.tag).toBe('svg');
  expect(svg.attributes.get('viewBox')).toBe('0 0 16 16');
  expect(svg.children).toHaveLength(1);
  const arc = svg.children[0]!;
  expect(arc.tag).toBe('path');
  expect(arc.attributes.get('class')).toBe('tmt-ui-busy-dot');
  expect(arc.attributes.get('d')).toBe('M8 2a6 6 0 1 1-6 6');
  expect(arc.attributes.has('style')).toBe(false);
});
