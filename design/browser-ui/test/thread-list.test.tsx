import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it } from 'vite-plus/test';
import { BrowserThreadList } from '../src/thread-list/index.js';

const items = [
  {
    id: 'a',
    quote: 'First quote',
    author: 'Ben',
    message: 'Hello',
    meta: '2 replies',
    unseen: true,
  },
  {
    id: 'b',
    quote: 'Second',
    author: 'gui-4',
    message: 'Done',
    meta: 'Resolved · 3',
    resolved: true,
  },
];

it('draws a named list of cards, one tab stop, with the unseen dot in words', () => {
  const html = renderToStaticMarkup(
    <BrowserThreadList label="Comment threads" items={items} unseenLabel="New" onOpen={() => {}} />,
  );
  expect(html).toContain('<ul class="tmt-thread-list" aria-label="Comment threads">');
  expect(html.match(/<button/g)).toHaveLength(2);
  expect(html.match(/tabindex="0"/g)).toHaveLength(1);
  expect(html.match(/tabindex="-1"/g)).toHaveLength(1);
  expect(html.indexOf('tabindex="0"')).toBeLessThan(html.indexOf('data-thread-id="b"'));
  expect(html).toContain('<span class="tmt-ui-visually-hidden">New</span>');
  expect(html.match(/data-resolved/g)).toHaveLength(1);
  expect(html.indexOf('First quote')).toBeLessThan(html.indexOf('Hello'));
});

it('shows the host’s empty state instead of an empty list', () => {
  const html = renderToStaticMarkup(
    <BrowserThreadList
      label="Comment threads"
      items={[]}
      unseenLabel="New"
      onOpen={() => {}}
      empty={<p>No comments yet.</p>}
    />,
  );
  expect(html).toBe('<p>No comments yet.</p>');
});

const many = Array.from({ length: 500 }, (_, n) => ({
  id: `thread-${n + 1}`,
  quote: `Quote ${n + 1}`,
  author: 'Ben',
  message: 'Hello',
  meta: '1 message',
}));
const drawn = (html: string) =>
  [...html.matchAll(/data-thread-id="thread-(\d+)"/g)].map((m) => +m[1]!);

it('draws only the cards near the viewport of a long list, saying each one’s place', () => {
  const html = renderToStaticMarkup(
    <BrowserThreadList label="Comment threads" items={many} unseenLabel="New" onOpen={() => {}} />,
  );
  expect(drawn(html)[0]).toBe(1);
  expect(drawn(html).length).toBeLessThan(50);
  expect(html).toContain('aria-setsize="500" aria-posinset="1"');
  expect(html.match(/tabindex="0"/g)).toHaveLength(1);
});

it('draws the card the host returns to and makes it the tab stop, wherever it is', () => {
  const html = renderToStaticMarkup(
    <BrowserThreadList
      label="Comment threads"
      items={many}
      unseenLabel="New"
      onOpen={() => {}}
      returnTo="thread-400"
    />,
  );
  expect(drawn(html)).toContain(400);
  expect(drawn(html)).not.toContain(200);
  expect(html).toMatch(/data-thread-id="thread-400" tabindex="0"/);
  expect(html).toContain('aria-setsize="500" aria-posinset="400"');
});
