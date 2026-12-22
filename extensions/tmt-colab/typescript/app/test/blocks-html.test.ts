// @vitest-environment jsdom
import { expect, it } from 'vite-plus/test';
import vectors from '../../../contracts/vectors/blocks-html-v1.json';
import { renderBlocks } from '../src/blocks-html.js';

it.each(vectors.cases)('renders: $name', ({ blocks, html }) => {
  expect(renderBlocks(blocks)).toBe(html);
});

it('renders nothing for anything that is not an object of blocks', () => {
  expect(renderBlocks(undefined)).toBe('');
  expect(renderBlocks([])).toBe('');
});

it.each([
  ['mockup', 'Mockup'],
  ['question', 'Interactive question'],
  ['page-view', 'Page view'],
  ['work-bundle', 'Work bundle'],
])('names the unavailable %s in shared readers', (type, label) => {
  const blocks = {
    child: { type, parent: 'root', pos: 'V', props: { markup: '<p>private mockup</p>' } },
  };
  const html = renderBlocks(blocks, 'reader');
  expect(html).toContain(label + ' is not shown in the shared reader.');
  expect(html).not.toContain('private mockup');
});

const imageBlock = (props: unknown) => ({
  picture: { type: 'image', parent: 'root', pos: 'V', props },
});
/** The reader's one image tag, its lists read back as the frame reads them. */
function readerTag(props: unknown) {
  const page = new DOMParser().parseFromString(
    renderBlocks(imageBlock(props), 'reader'),
    'text/html',
  );
  const tags = page.querySelectorAll('tmt-ui-image-block');
  expect(tags).toHaveLength(1);
  const tag = tags[0]!;
  const read = (name: string) => JSON.parse(tag.getAttribute(name)!) as unknown;
  return { page, tag, images: read('images'), files: read('files') };
}

it('draws image and file blocks in shared readers with the shipped part (#6969)', () => {
  const full = 'colab-attachment:0123abcd-0000-4000-8000-000000000001';
  const alt = `A "wide" <b>shot</b> & 'more'`;
  const { page, tag, images, files } = readerTag({
    images: [
      {
        src: 'colab-attachment:0123abcd',
        alt,
        caption: 'Before',
        tag: 'Review',
        filename: 'a.png',
      },
      { src: full },
    ],
    layout: 'grid',
    size: 'l',
  });
  expect(page.querySelector('meta[name="tmt-ds"]')?.getAttribute('content')).toBe('tmt-gui');
  expect(page.querySelector('b')).toBeNull();
  expect(tag.getAttribute('variant')).toBe('image');
  expect(tag.getAttribute('layout')).toBe('grid');
  expect(tag.getAttribute('size')).toBe('l');
  expect(images).toEqual([
    { src: 'colab-attachment:0123abcd', alt, caption: 'Before', tag: 'Review', filename: 'a.png' },
    { src: full, alt: 'Image' },
  ]);
  expect(files).toEqual([]);
});

it('never hands a shared reader an image source other than an attachment', () => {
  const props = { images: [{ src: 'https://example.com/b.png', alt: 'Outside' }] };
  expect(readerTag(props).images).toEqual([{ src: '', alt: 'Outside', status: 'error' }]);
  expect(renderBlocks(imageBlock(props), 'reader')).not.toContain('example.com');
});

it.each(['https://example.com/a.pdf', 'http://example.com/a.pdf', 'mailto:ada@example.com'])(
  'never hands a shared reader the file address %s',
  (href) => {
    const props = { variant: 'file', files: [{ name: 'a.pdf', href }] };
    expect(readerTag(props).files).toEqual([{ name: 'a.pdf', size: '' }]);
    expect(renderBlocks(imageBlock(props), 'reader')).not.toContain('example.com');
  },
);

it('lists file cards in shared readers by their attachment reference', () => {
  const { tag, images, files } = readerTag({
    variant: 'file',
    files: [
      { name: 'notes.txt', size: '12 KB', type: 'text/plain', href: 'colab-attachment:0123abcd' },
      { name: 'kept.txt' },
    ],
  });
  expect(tag.getAttribute('variant')).toBe('file');
  expect(images).toEqual([]);
  expect(files).toEqual([
    { name: 'notes.txt', size: '12 KB', type: 'text/plain', href: 'colab-attachment:0123abcd' },
    { name: 'kept.txt', size: '' },
  ]);
});

it('pins the design system only on a shared page that draws an image or file block', () => {
  const quoted = {
    note: {
      type: 'paragraph',
      parent: 'root',
      pos: 'V',
      text: { s: '<tmt-ui-image-block images="[]">', marks: [] },
    },
  };
  expect(renderBlocks(quoted, 'reader')).not.toContain('tmt-ds');
  expect(renderBlocks(imageBlock({ images: [] }))).not.toContain('tmt-ds');
});
