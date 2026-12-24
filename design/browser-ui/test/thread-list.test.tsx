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

it('draws every card up to 200, and windows a list of 201', () => {
  const cards = (count: number) =>
    renderToStaticMarkup(
      <BrowserThreadList
        label="Comment threads"
        items={Array.from({ length: count }, (_, n) => ({ ...items[0]!, id: `t${n}` }))}
        unseenLabel="New"
        onOpen={() => {}}
      />,
    );
  const whole = cards(200);
  expect(whole.match(/<button/g)).toHaveLength(200);
  expect(whole).not.toContain('<li aria-hidden');
  expect(whole).toContain('data-thread-id="t199"');
  const windowed = cards(201);
  expect(windowed.match(/<button/g)!.length).toBeLessThan(60);
  expect(windowed).toContain('<li aria-hidden');
  expect(windowed).not.toContain('data-thread-id="t200"');
});

it('draws the first screen of a long list, and each card names its place in the whole list', () => {
  const many = Array.from({ length: 500 }, (_, n) => ({ ...items[0]!, id: `t${n}` }));
  const html = renderToStaticMarkup(
    <BrowserThreadList
      label="Comment threads"
      items={many}
      initialCurrent="t400"
      unseenLabel="New"
      onOpen={() => {}}
    />,
  );
  const drawn = html.match(/<button/g)!.length;
  expect(drawn).toBeGreaterThan(8);
  expect(drawn).toBeLessThan(60);
  expect(html.match(/aria-setsize="500"/g)).toHaveLength(drawn);
  expect(html).toContain('aria-posinset="1"');
  // The one tab stop is drawn although it is far from the first screen.
  expect(html.match(/tabindex="0"/g)).toHaveLength(1);
  expect(html).toMatch(/aria-posinset="401"><button[^>]*data-thread-id="t400"[^>]*tabindex="0"/);
});
