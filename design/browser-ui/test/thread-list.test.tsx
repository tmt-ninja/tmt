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

it('draws the cards near the viewport and the one it opens at, each placed among all threads', () => {
  const many = Array.from({ length: 500 }, (_, index) => ({ ...items[0]!, id: `t${index}` }));
  const html = renderToStaticMarkup(
    <BrowserThreadList
      label="Comment threads"
      items={many}
      unseenLabel="New"
      initial="t400"
      onOpen={() => {}}
    />,
  );
  expect(html.match(/<button/g)!.length).toBeLessThan(40);
  expect(html.match(/aria-setsize="500"/g)).toHaveLength(html.match(/<button/g)!.length);
  expect(html).toContain('aria-posinset="1"');
  expect(html).toContain('aria-posinset="401"');
  // The card it opens at is the one tab stop.
  expect(html.match(/tabindex="0"/g)).toHaveLength(1);
  expect(html).toContain('data-thread-id="t400" tabindex="0"');
});
