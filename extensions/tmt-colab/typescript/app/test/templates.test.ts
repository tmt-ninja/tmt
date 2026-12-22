import { execFileSync } from 'node:child_process';
import { describe, expect, it } from 'vite-plus/test';
import { newPageId } from '../src/management.js';
import {
  catalogOrder,
  createCommand,
  htmlReason,
  pickerOrder,
  validateListing,
  type TemplateEntry,
} from '../src/templates.js';

const entry = (name: string, extra: Partial<TemplateEntry> = {}): TemplateEntry => ({
  name,
  layout: 'column',
  summary: `${name} summary`,
  source: 'builtIn',
  default: false,
  usedBy: 0,
  ...extra,
});
const space = (name: string, n: number, extra: Partial<TemplateEntry> = {}) =>
  entry(name, {
    source: 'space',
    id: `d000000${n}-1111-4111-8111-000000000001`,
    author: 'ben',
    ...extra,
  });

describe('templates (#5077)', () => {
  it('names a new page as the owner does', async () => {
    // The same vector as subpage_create.rs `a_new_page_is_named_by_its_operation_in_its_own_domain`.
    expect(await newPageId('s'.repeat(43), '60000000-0000-4000-8000-000000000001')).toBe(
      '0ac15bfb-9bf1-4385-990f-ab16d9fcaad7',
    );
  });

  it('admits only the listing shape the owner answers', () => {
    const good = {
      default: 'starter',
      templates: [entry('starter', { default: true }), space('weekly-review', 1)],
    };
    expect(() => validateListing(good)).not.toThrow();
    expect(() => validateListing({ ...good, defaultGone: 'old' })).not.toThrow();
    for (const bad of [
      { ...good, extra: 1 },
      { ...good, default: 'report' },
      { ...good, templates: [entry('starter'), space('weekly-review', 1)] },
      { ...good, templates: [entry('starter', { default: true }), entry('Bad Name')] },
      { ...good, templates: [entry('starter', { default: true, id: 'x' })] },
      {
        ...good,
        templates: [entry('starter', { default: true }), space('w', 1, { id: undefined })],
      },
      { ...good, templates: [entry('starter', { default: true, usedBy: -1 })] },
      { ...good, templates: [entry('starter', { default: true, layout: 'wide' as never })] },
    ])
      expect(() => validateListing(JSON.parse(JSON.stringify(bad)))).toThrow();
  });

  it('orders the default first, then TMT, then this space; the picker adds the last used', () => {
    const all = [
      entry('starter'),
      entry('report'),
      space('weekly-review', 1, { default: true }),
      space('design-proposal', 2),
      entry('board'),
    ];
    expect(catalogOrder(all).map((t) => t.name)).toEqual([
      'weekly-review',
      'starter',
      'report',
      'board',
      'design-proposal',
    ]);
    expect(
      pickerOrder(all, ['design-proposal', 'weekly-review', 'board', 'report', 'starter']).map(
        (t) => t.name,
      ),
    ).toEqual(['weekly-review', 'design-proposal', 'board', 'report', 'starter']);
  });

  it('gives the terminal command for the chosen card: a template is HTML, Blank page is blocks (#6707)', () => {
    // The CLI's default page is a page of blocks, so a template, the default one too, is named.
    expect(createCommand('Week 43', entry('starter', { default: true }))).toBe(
      'tmt colab page create --title "Week 43" --html --template starter --reason',
    );
    expect(createCommand('Say "hi" $x', space('weekly-review', 1), 'Web Ops')).toBe(
      'tmt colab page create --title "Say \\"hi\\" \\$x" --html --template weekly-review --project "Web Ops" --reason',
    );
    expect(createCommand('  ', undefined)).toBe('tmt colab page create --title "Notes"');
  });

  it('gives an HTML command its reason as one quoted argument, last (#8392)', () => {
    expect(createCommand('A', entry('board'), 'Web Ops', false, 'A wide grid')).toBe(
      `tmt colab page create --title "A" --html --template board --project "Web Ops" --reason 'A wide grid'`,
    );
    expect(createCommand('A', undefined, undefined, true, 'A wide grid')).toBe(
      `tmt colab page create --title "A" --html --layout column --reason 'A wide grid'`,
    );
    // A page of blocks takes no reason, also when one was typed before.
    expect(createCommand('A', undefined, 'blog', false, 'A wide grid')).toBe(
      'tmt colab page create --title "A" --project "blog"',
    );
  });

  it('quotes a reason so that a shell reads back the same words (#8392)', () => {
    const reason = `it's "50%" $HOME \`id\` \\ ! ; echo * --title x | 圖表`;
    const command = createCommand('A', undefined, undefined, true, reason);
    const read = execFileSync('/bin/sh', ['-c', `tmt() { printf '%s\\n' "$@"; }; ${command}`], {
      encoding: 'utf8',
    });
    expect(read.split('\n').slice(0, -1)).toEqual([
      'colab',
      'page',
      'create',
      '--title',
      'A',
      '--html',
      '--layout',
      'column',
      '--reason',
      reason,
    ]);
  });

  it('takes the reasons the CLI takes: one trimmed line of up to 1,024 bytes (#8392)', () => {
    for (const empty of ['', '   ']) expect(htmlReason(empty)).toBe('missing');
    expect(htmlReason('  A wide grid ')).toEqual({ reason: 'A wide grid' });
    // The limit counts bytes after the trim: 圖 is three.
    for (const fits of ['a'.repeat(1024), `${'圖'.repeat(341)}a`])
      expect(htmlReason(` ${fits} `)).toEqual({ reason: fits });
    for (const refused of [
      'a'.repeat(1025),
      '圖'.repeat(342),
      'a\nb',
      'a\tb',
      'a\u007fb',
      'a\ud800',
    ])
      expect(htmlReason(refused)).toBe('invalid');
  });
});
