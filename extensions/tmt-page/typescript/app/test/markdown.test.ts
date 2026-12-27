import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it } from 'vite-plus/test';
import { InlineMarkdownText, MarkdownText } from '../src/components/markdown-text.js';
import {
  classifyHref,
  MAX_COLUMNS,
  MAX_DEPTH,
  MAX_SOURCE,
  markdownPlainText,
  parseMarkdown,
  type Block,
  type Inline,
} from '../src/markdown.js';

const origin = 'https://colab.example';
const parse = (source: string) => parseMarkdown(source, origin);
const render = (value: string, names: string[] = []) =>
  renderToStaticMarkup(createElement(MarkdownText, { value, names, origin }));
/** The text a tree shows, markers removed. */
/** The page's block parts, as a message draws them. */
const P = '<p data-slot="text-block" class="tmt-block-text">';
const item = (marker: 'bullet' | 'number', indent: number, label = '') =>
  `<li data-slot="list-item" class="tmt-block-list" data-marker="${marker}" data-indent="${indent}"><span class="tmt-block-list-marker" aria-hidden="true">${label}</span><div class="tmt-block-list-text">`;
const words = (nodes: readonly Inline[]): string =>
  nodes
    .map((node) =>
      node.kind === 'text' || node.kind === 'code' ? node.value : words(node.children),
    )
    .join('');
const paragraph = (block: Block | undefined) => {
  expect(block?.kind).toBe('paragraph');
  return block as Extract<Block, { kind: 'paragraph' }>;
};

it('keeps plain text as paragraphs, with newlines inside a paragraph kept as text', () => {
  const tree = parse('first line\nsecond line\n\nnext paragraph');
  expect(tree).toHaveLength(2);
  expect(words(paragraph(tree[0]).children)).toBe('first line\nsecond line');
  expect(words(paragraph(tree[1]).children)).toBe('next paragraph');
  expect(parse('')).toEqual([]);
  expect(parse('\r\none\r\ntwo')).toEqual(parse('one\ntwo'));
});

it('renders emphasis, strong text, inline code and escapes', () => {
  expect(render('a **bold** and *em* and `code` and \\*literal\\*')).toBe(
    `<div class="markdown-body ">${P}a <strong>bold</strong> and <em>em</em> and <code class="tmt-block-inline-code">code</code> and *literal*</p></div>`,
  );
  // Unmatched or word-internal markers stay literal.
  expect(words(paragraph(parse('snake_case_name and 2 * 3 * 4 and **open')[0]).children)).toBe(
    'snake_case_name and 2 * 3 * 4 and **open',
  );
  expect(words(paragraph(parse('``a ` b``')[0]).children)).toBe('a ` b');
});

it('renders fenced code as text, lists, numbered lists and quotes', () => {
  const fenced = parse('```ts\nconst a = "<b>";\n*not em*\n```\nafter');
  expect(fenced[0]).toEqual({ kind: 'code', value: 'const a = "<b>";\n*not em*' });
  expect(words(paragraph(fenced[1]).children)).toBe('after');
  // An unterminated fence runs to the end of the body.
  expect(parse('```\nopen')[0]).toEqual({ kind: 'code', value: 'open' });
  // The blank lines kept between blocks are layout-neutral whitespace; compare without them.
  const html = render(
    '- one\n- two\n  - nested\n\n3. third\n4. fourth\n\n> quoted\n> text',
  ).replaceAll('>\n\n<', '><');
  expect(html).toContain(
    `<ul>${item('bullet', 0)}${P}one</p></div></li>${item('bullet', 0)}${P}two</p>` +
      `<ul>${item('bullet', 1)}${P}nested</p></div></li></ul></div></li></ul>`,
  );
  expect(html).toContain(
    `<ol start="3">${item('number', 0, '3.')}${P}third</p></div></li>` +
      `${item('number', 0, '4.')}${P}fourth</p></div></li></ol>`,
  );
  expect(html).toContain(
    `<blockquote data-slot="quote-block" class="tmt-block-quote">${P}quoted\ntext</p></blockquote>`,
  );
  // Fenced code is the page's code block, scrolling a long line inside it.
  expect(render('```sh\n<b>x</b>\n```')).toBe(
    '<div class="markdown-body "><div data-slot="code-block" class="tmt-block-code">' +
      '<pre class="tmt-block-code-body" data-wrap="false"><code>&lt;b&gt;x&lt;/b&gt;</code></pre></div></div>',
  );
});

it('keeps unsupported syntax as the text the author wrote', () => {
  const source =
    '#### Deep heading\n\n#nospace\n\n![image](https://example.com/x.png)\n\n| a |\n---';
  const tree = parse(source);
  expect(tree.every((block) => block.kind === 'paragraph')).toBe(true);
  expect(render(source)).not.toMatch(/<(h\d|img|hr|table)[ >]/);
  expect(render(source)).toContain('#### Deep heading');
  expect(render(source)).toContain('#nospace');
});

it('retains the source numbers in nested Markdown lists', () => {
  const html = render('- outer\n  1. one\n  7. seven').replaceAll('>\n\n<', '><');
  expect(html).toContain(
    `<ol start="1">${item('number', 0, '1.')}${P}one</p></div></li>` +
      `${item('number', 0, '7.')}${P}seven</p></div></li></ol>`,
  );
});

it('draws standalone thematic breaks as page dividers and leaves them out of previews', () => {
  const source = 'before\n\n---\nafter';
  expect(parse(source).map((block) => block.kind)).toEqual(['paragraph', 'divider', 'paragraph']);
  expect(render(source).replaceAll('>\n\n<', '><')).toContain(
    'before</p><hr data-slot="divider-block" class="tmt-block-divider"/>' + P + 'after</p>',
  );
  expect(markdownPlainText(source, origin)).toBe('before after');
  for (const marker of ['---', '* * *', '  ___'])
    expect(parse(marker)).toEqual([{ kind: 'divider' }]);
  expect(parse('```\n---\n```')).toEqual([{ kind: 'code', value: '---' }]);
  expect(words(paragraph(parse('before\n---')[0]).children)).toBe('before\n---');
});

it('reads # to ### headings in the page heading sizes', () => {
  const tree = parse('# One *em*\n## Two ##\n### Three\ntext after');
  expect(tree.slice(0, 3)).toEqual([
    {
      kind: 'heading',
      level: 1,
      children: [
        { kind: 'text', value: 'One ' },
        { kind: 'emphasis', children: [{ kind: 'text', value: 'em' }] },
      ],
    },
    { kind: 'heading', level: 2, children: [{ kind: 'text', value: 'Two' }] },
    { kind: 'heading', level: 3, children: [{ kind: 'text', value: 'Three' }] },
  ]);
  // A heading line ends a paragraph, and the next line starts one.
  expect(words(paragraph(tree[3]).children)).toBe('text after');
  expect(parse('before\n## Split')[1]?.kind).toBe('heading');
  expect(render('# One\n### Three')).toBe(
    '<div class="markdown-body "><h2 data-slot="heading-block" class="tmt-block-heading" data-level="2">One</h2>' +
      '\n\n<h3 data-slot="heading-block" class="tmt-block-heading" data-level="3">Three</h3></div>',
  );
});

it('reads a pipe table: header, delimiter and body rows, with inline marks and escaped pipes', () => {
  const tree = parse(
    '| a | **b** |\n|:--|--:|\n| 1 | 2 \\| 3 |\n| x |\n| y | z | extra |\n\nafter',
  );
  const table = tree[0] as Extract<Block, { kind: 'table' }>;
  expect(table.kind).toBe('table');
  expect(table.head.map(words)).toEqual(['a', 'b']);
  expect(table.head[1]![0]!.kind).toBe('strong');
  // Short rows are filled and long rows cut to the header's columns.
  expect(table.rows.map((row) => row.map(words))).toEqual([
    ['1', '2 | 3'],
    ['x', ''],
    ['y', 'z'],
  ]);
  expect(words(paragraph(tree[1]).children)).toBe('after');
  // Pipes need not frame the row; a paragraph line before the header stays a paragraph.
  const bare = parse('intro\na | b\n--- | ---\n1 | 2');
  expect(words(paragraph(bare[0]).children)).toBe('intro');
  expect((bare[1] as Extract<Block, { kind: 'table' }>).rows.map((row) => row.map(words))).toEqual([
    ['1', '2'],
  ]);
  // A delimiter whose cell count differs, or more than MAX_COLUMNS columns, is no table.
  expect(parse('| a | b |\n|---|\n| 1 | 2 |').every((block) => block.kind === 'paragraph')).toBe(
    true,
  );
  const wide = `|${' c |'.repeat(MAX_COLUMNS + 1)}\n|${'---|'.repeat(MAX_COLUMNS + 1)}`;
  expect(parse(wide).every((block) => block.kind === 'paragraph')).toBe(true);
  const widest = `|${' c |'.repeat(MAX_COLUMNS)}\n|${'---|'.repeat(MAX_COLUMNS)}`;
  expect(parse(widest)[0]?.kind).toBe('table');
  // It draws as the page's table block, its cells' text never markup.
  const html = render('| a | <b>x</b> |\n|---|---|\n| 1 | [p](/p/deadbeef) |');
  expect(html).toContain(
    '<div data-slot="table-block" class="tmt-block-table" data-density="roomy">',
  );
  expect(html).toContain('<table class="tmt-ui-table" aria-label="Table in the message">');
  expect(html).toContain('<th scope="col">&lt;b&gt;x&lt;/b&gt;</th>');
  expect(html).toContain('<a class="tmt-block-link" href="/page/deadbeef">p</a>');
});

it('opens same-space page links and keeps outside links inert', () => {
  expect(classifyHref('/p/deadbeef', origin)).toEqual({ kind: 'page', href: '/page/deadbeef' });
  expect(classifyHref('/p/w-116#a', origin, false)).toEqual({
    kind: 'page',
    href: '/page/W-116#a',
  });
  expect(classifyHref(`${origin}/colab/p/W-116`, origin, true)).toEqual({
    kind: 'page',
    href: '/page/W-116',
  });
  expect(classifyHref('/p/W-0', origin)).toEqual({ kind: 'none' });
  // A topic's code, in any letter case, inside the app (#9479).
  for (const href of ['/page/T-8F4A', '/page/t-8f4a', '/colab/p/T-8F4A', `${origin}/p/T-8F4A`])
    expect(classifyHref(href, origin, true), href).toEqual({ kind: 'page', href: '/page/T-8F4A' });
  expect(classifyHref('/p/T-8F4A', origin, false)).toEqual({ kind: 'none' });
  expect(classifyHref('/p/deadbeef#section-1', origin)).toEqual({
    kind: 'page',
    href: '/page/deadbeef#section-1',
  });
  expect(classifyHref(`${origin}/p/deadbeef#a`, origin)).toEqual({
    kind: 'page',
    href: '/page/deadbeef#a',
  });
  expect(classifyHref('https://example.com/a?b=1', origin)).toEqual({
    kind: 'outside',
    href: 'https://example.com/a?b=1',
  });
  expect(classifyHref('http://localhost:3000/x', origin).kind).toBe('outside');
  const html = render('[page](/p/deadbeef) and [site](https://example.com/a)');
  expect(html).toContain('<a class="tmt-block-link" href="/page/deadbeef">page</a>');
  // An outside link is the words and the URL, never an anchor.
  expect(html).toContain('site (https://example.com/a)');
  expect(html.match(/<a /g)).toHaveLength(1);
});

it('opens a page link at the app route inside the one TMT web app', () => {
  const shell = true;
  expect(classifyHref('/p/deadbeef', origin, shell)).toEqual({
    kind: 'page',
    href: '/page/deadbeef',
  });
  expect(classifyHref('/p/DEADBEEF#section-1', origin, shell)).toEqual({
    kind: 'page',
    href: '/page/deadbeef#section-1',
  });
  expect(classifyHref('/colab/p/deadbeef#a', origin, shell)).toEqual({
    kind: 'page',
    href: '/page/deadbeef#a',
  });
  expect(classifyHref(`${origin}/colab/p/deadbeef#a`, origin, shell)).toEqual({
    kind: 'page',
    href: '/page/deadbeef#a',
  });
  expect(classifyHref(`${origin}/p/deadbeef`, origin, shell)).toEqual({
    kind: 'page',
    href: '/page/deadbeef',
  });
  // The app route is no page link on a page's own origin, and a bad prefix is never one.
  expect(classifyHref('/colab/p/deadbeef', origin)).toEqual({ kind: 'none' });
  for (const raw of ['/colab/p/short', '/colabp/deadbeef', '//colab/p/deadbeef'])
    expect(classifyHref(raw, origin, shell)).toEqual({ kind: 'none' });
});

it('never turns an unsafe link target into a link', () => {
  const unsafe = [
    'javascript:alert(1)',
    'JaVaScRiPt:alert(1)',
    'jav\tascript:alert(1)',
    'jav\nascript:alert(1)',
    '&#106;avascript:alert(1)',
    'data:text/html,<script>alert(1)</script>',
    'file:///etc/passwd',
    'colab-attachment:abc',
    'mailto:someone@example.com',
    'vbscript:x',
    '//evil.example/x',
    '/\\evil.example',
    '/p/not-a-prefix',
    'https://user:secret@example.com/',
    'http://example.com/',
    'ftp://example.com/',
    ' https://example.com/',
    '',
  ];
  for (const target of unsafe) {
    expect(classifyHref(target, origin), JSON.stringify(target)).toEqual({ kind: 'none' });
    const html = render(`[label](${target})`);
    expect(html, JSON.stringify(target)).not.toContain('<a ');
    expect(html, JSON.stringify(target)).not.toContain('href=');
  }
  // The text the author wrote is kept.
  expect(words(paragraph(parse('[x](javascript:alert(1))')[0]).children)).toBe(
    '[x](javascript:alert(1))',
  );
});

it('treats HTML, entities and markup in text and link labels as text', () => {
  const html = render(
    '<script>alert(1)</script> <img src=x onerror=alert(1)> &lt;script&gt; &#60; ' +
      '[<b>x</b>](/p/deadbeef) **<i>y</i>** `<u>z</u>`',
  );
  expect(html).not.toMatch(/<(script|img|b|i|u)[ >]/);
  expect(html).toContain('&lt;script&gt;alert(1)&lt;/script&gt;');
  expect(html).toContain('&amp;lt;script&amp;gt; &amp;#60;');
  // A fenced block cannot close the markup around it.
  const fenced = render('```\n</pre><script>alert(1)</script>\n```');
  expect(fenced).not.toContain('<script');
  expect(fenced).toContain('&lt;/pre&gt;&lt;script&gt;');
});

it('keeps mentions working in text and inside emphasis, not inside code', () => {
  const html = render('ask **@Atlas** or `@Atlas` or @Atlas', ['Atlas']);
  expect(html.match(/agent-chip"/g)).toHaveLength(2);
  expect(html).toMatch(/<strong><span class="agent-chip"/);
  expect(html).toContain('<code class="tmt-block-inline-code">@Atlas</code>');
});

it('falls back to plain text for a body that is too large, too deep or too busy', () => {
  const big = `${'word '.repeat(MAX_SOURCE / 5)}**x**`;
  expect(big.length).toBeGreaterThan(MAX_SOURCE);
  const plain = parse(big);
  expect(plain.every((block) => block.kind === 'paragraph')).toBe(true);
  expect(words(paragraph(plain[0]).children)).toContain('**x**');
  // Nested quotes and lists stop at the depth cap, keeping the text.
  const quotes = parse(`${'> '.repeat(MAX_DEPTH + 3)}deep`);
  expect(JSON.stringify(quotes)).toContain('deep');
  const lists = parse(`${'  '.repeat(0)}- a\n  - b\n    - c\n      - d\n        - e deep`);
  expect(JSON.stringify(lists)).toContain('e deep');
  // Thousands of tiny nodes are over the node budget and stay plain.
  const busy = parse('*a* '.repeat(2000));
  expect(busy.every((block) => block.kind === 'paragraph')).toBe(true);
  expect(JSON.stringify(busy)).not.toContain('emphasis');
  // 5,000 markers in a row neither hang nor throw.
  expect(() => parse('*'.repeat(5000))).not.toThrow();
  expect(() => parse('['.repeat(5000))).not.toThrow();
  expect(() => parse('`'.repeat(5000))).not.toThrow();
  expect(() => parse('> '.repeat(2000))).not.toThrow();
});

it('keeps blank lines between blocks in the text so a copied body keeps its paragraphs', () => {
  const html = render('one\n\ntwo');
  expect(html.replace(/<[^>]+>/g, '')).toBe('one\n\ntwo');
});

it('lowercases the prefix of a page link so the anchor and the in-app route agree', () => {
  expect(classifyHref('/p/DEADBEEF#Top', origin)).toEqual({
    kind: 'page',
    href: '/page/deadbeef#Top',
  });
  expect(classifyHref(`${origin}/p/DEADBEEF`, origin)).toEqual({
    kind: 'page',
    href: '/page/deadbeef',
  });
});

// A commenter can post a body made of openers nothing closes; every viewer parses it. Each scan over
// such a body must stay linear (each of these took 300-440 ms at 20 000 characters when an unmatched
// opener rescanned to the end), so the bound is far above the linear cost and far below the old one.
it('parses bodies of unmatched or nested openers in linear time', () => {
  const limit = 80;
  const bodies: Record<string, string> = {
    'unmatched [': '['.repeat(MAX_SOURCE - 1),
    'nested [ ]': `${'['.repeat(9000)}${']'.repeat(9000)}`,
    'unmatched [ then code': `${'['.repeat(3000)}${'`` '.repeat(5600)}`,
    'unmatched * openers': '*a '.repeat(6666),
    'unmatched _ openers': '_a '.repeat(6666),
    'unmatched ** openers': '**a '.repeat(5000),
    'unmatched __ openers': '__a '.repeat(5000),
    'links without a target end': '[a]('.repeat(4000),
    'links with a far target end': `${'[a]('.repeat(4000)})`,
    'backtick runs of every length': Array.from({ length: 190 }, (_, n) => '`'.repeat(n + 1)).join(
      ' ',
    ),
  };
  for (const [name, body] of Object.entries(bodies)) {
    expect(body.length, name).toBeLessThanOrEqual(MAX_SOURCE);
    // Best of three, so a busy machine cannot fail a linear parse.
    const took = Math.min(
      ...[0, 1, 2].map(() => {
        const start = performance.now();
        parse(body);
        return performance.now() - start;
      }),
    );
    expect(took, `${name}: ${took.toFixed(1)} ms`).toBeLessThan(limit);
  }
});

it('still pairs other delimiters and links after an earlier opener found no closer', () => {
  // The first * has no closer outside the code span; the later pairs still form.
  const nodes = paragraph(parse('a *b c `x*y` and `z` then _d_ and [h](/p/deadbeef)')[0]).children;
  expect(nodes.map((node) => node.kind)).toEqual([
    'text',
    'code',
    'text',
    'code',
    'text',
    'emphasis',
    'text',
    'link',
  ]);
  expect(words(nodes)).toBe('a *b c x*y and z then d and h');
});

it('draws a body as one line of phrasing for a preview, and as plain text', () => {
  const source =
    '## Plan\n\nA **bold** and *em* `x` [link](/p/deadbeef) [out](https://example.com)\nnext line\n\n' +
    '- item\n\n> quote\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n```\ncode\nblock\n```';
  const html = renderToStaticMarkup(
    createElement(InlineMarkdownText, { value: source, origin, names: [] }),
  );
  // No wrapper, no blocks and no links: strong, emphasis and inline code only.
  expect(html).not.toMatch(/<(div|p|h\d|ul|li|blockquote|table|pre|a|button)[ >]/);
  expect(html).toBe(
    'Plan A <strong>bold</strong> and <em>em</em> <code class="tmt-block-inline-code">x</code> link out (https://example.com) next line item quote a b 1 2 <code class="tmt-block-inline-code">code block</code>',
  );
  expect(markdownPlainText(source, origin)).toBe(
    'Plan A bold and em x link out (https://example.com) next line item quote a b 1 2 code block',
  );
  expect(markdownPlainText('', origin)).toBe('');
});

it("reads a question's description as paragraphs and lists only, all else as written (#7452)", () => {
  const source = [
    'Both pass **review**; see [the spec](/p/abcdefgh) and `ship.md`.',
    'List: ships *this week*.',
    '',
    '- Fast',
    '- Small',
    '',
    '# Not a heading',
    '> not a quote',
    '---',
    '| a | b |',
    '| - | - |',
    '```',
    '![image](https://example.com/a.png) <b>bold</b>',
  ].join('\n');
  const tree = parseMarkdown(source, origin, { description: true });
  expect(tree.map((block) => block.kind)).toEqual(['paragraph', 'list', 'paragraph']);
  const html = renderToStaticMarkup(
    createElement(MarkdownText, { value: source, origin, description: true }),
  );
  expect(html).toContain('<strong>review</strong>');
  expect(html).toContain('<em>this week</em>');
  expect(html).toContain('<code class="tmt-block-inline-code">ship.md</code>');
  expect(html).toContain('<ul>');
  expect(html).not.toMatch(/<(h[1-6]|blockquote|hr|table|pre|img|b)[ >]/);
  // The heading, quote, rule, table, fence and HTML keep the characters written; an image is its
  // `!` and a link, as in a comment.
  for (const literal of [
    '# Not a heading',
    '&gt; not a quote',
    '---',
    '| a | b |',
    '```',
    '&lt;b&gt;bold&lt;/b&gt;',
  ])
    expect(html).toContain(literal);
  // The same text in a comment keeps the whole subset.
  expect(parse(source).map((block) => block.kind)).toContain('heading');
});
