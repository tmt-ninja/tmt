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

it('draws every card up to 150, which stays within the element budget with every dot', () => {
  const full = Array.from({ length: 150 }, (_, index) => ({ ...items[0]!, id: `t${index}` }));
  const html = renderToStaticMarkup(
    <BrowserThreadList label="Comment threads" items={full} unseenLabel="New" onOpen={() => {}} />,
  );
  expect(html.match(/<button/g)).toHaveLength(150);
  expect(html.match(/<(li|button|span|strong)[ >]/g)!.length).toBeLessThanOrEqual(1500);
});

it('draws only part of a long list, and each card says where it is in the whole of it', () => {
  const many = Array.from({ length: 500 }, (_, index) => ({ ...items[0]!, id: `t${index}` }));
  const html = renderToStaticMarkup(
    <BrowserThreadList label="Comment threads" items={many} unseenLabel="New" onOpen={() => {}} />,
  );
  // The tab stop is drawn before anything is measured; the rest takes its space.
  expect(html.match(/<button/g)!.length).toBeLessThan(100);
  expect(html.match(/tabindex="0"/g)).toHaveLength(1);
  expect(html).toContain('aria-posinset="1" aria-setsize="500"');
  expect(html).toContain('class="tmt-thread-list-space"');
});
