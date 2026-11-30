import { execFileSync, spawnSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';
import {
  assertUiUtilities,
  oneSidedRounded,
  productStyleLiterals,
  uiCandidates,
} from '../scripts/ui-source-policy.mjs';

it('requires literal prefixed, square, token-backed utilities instead of stock styling', () => {
  expect(uiCandidates('className="tmt:bg-background tmt:p-2"')).toEqual([
    'tmt:bg-background',
    'tmt:p-2',
  ]);
  for (const source of [
    'className="bg-background"',
    'className="tmt:rounded-md"',
    'className="tmt:shadow-md"',
    'className="tmt:focus:ring-2"',
    'className="tmt:bg-[#fff]"',
    'className="tmt:text-red-500"',
    'className="tmt:bg-[rgb(0,0,0)]"',
    'className="tmt:bg-[blue]"',
    'className="tmt:bg-(--other-palette)"',
    'className="tmt:[border-radius:12px]"',
  ])
    expect(() => uiCandidates(source), source).toThrow();
});

it('allows the named radius tokens, the elevation levels and token-backed motion, nothing else', () => {
  for (const source of [
    'className="tmt:rounded-control"',
    'className="tmt:rounded-small"',
    'className="tmt:rounded-surface"',
    'className="tmt:rounded-pill"',
    'className="tmt:shadow-overlay"',
    'className="tmt:shadow-elevation-1"',
    'className="tmt:shadow-elevation-3"',
    'className="tmt:duration-(--tmt-foundation-motion-fast) tmt:ease-(--tmt-foundation-motion-ease-out)"',
    'className="tmt:data-[state=open]:animate-[tmt-foundation-pop-in_var(--tmt-foundation-motion-fast)_var(--tmt-foundation-motion-ease-out)_both]"',
  ])
    expect(() => uiCandidates(source), source).not.toThrow();
  for (const source of [
    'className="tmt:rounded"',
    'className="tmt:rounded-full"',
    'className="tmt:rounded-lg"',
    'className="tmt:shadow"',
    'className="tmt:shadow-lg"',
    'className="tmt:ring"',
    'className="tmt:ring-2"',
    'className="tmt:hover:shadow-md"',
    'className="tmt:duration-200"',
    'className="tmt:duration-[150ms]"',
    'className="tmt:delay-100"',
    'className="tmt:ease-in-out"',
    'className="tmt:ease-[cubic-bezier(0,0,1,1)]"',
    'className="tmt:animate-[spin_1s_linear_infinite]"',
    'className="tmt:shadow-elevation-2"',
  ])
    expect(() => uiCandidates(source), source).toThrow();
});

it('allows namespaced font-body identifiers but rejects real global output and element selectors', () => {
  for (const css of [
    '.tmt\\:font-body { font-family: var(--tmt-foundation-font-body); }',
    '.body { color: inherit; }',
    '.tmt\\:body { color: inherit; }',
  ])
    expect(() => assertUiUtilities(css), css).not.toThrow();
  for (const css of [
    'body { margin: 0; }',
    'html { color: red; }',
    'body:hover { color: red; }',
    'html[data-theme] { color: red; }',
    'html, body { color: red; }',
    '.tmt\\:parent { & body { color: red; } }',
    ':root { --host: red; }',
    '@property --host { syntax: "*"; inherits: true; }',
    '@import "host.css";',
    '@layer theme { * { color: red; } }',
  ])
    expect(() => assertUiUtilities(css), css).toThrow('Unexpected global output');
});

it('retains quotes inside stock attribute variants without truncating the utility', () => {
  const candidate = "tmt:[&_svg:not([class*='size-'])]:size-4";
  expect(uiCandidates(`className="${candidate} tmt:p-2"`)).toEqual([candidate, 'tmt:p-2']);
  for (const source of [
    'className="tmt:[data-state=ready"',
    'className={"tmt:" + value}',
    'className={`tmt:p-${size}`}',
  ])
    expect(() => uiCandidates(source)).toThrow('complete literal');
});

it('keeps retired radius custom properties out of authored browser sources', () => {
  const result = spawnSync(
    'git',
    [
      'grep',
      '-nI',
      '-E',
      '--',
      '--tmt-(ui|foundation)-(radius(-[sl])?|ref-radius)([^a-zA-Z0-9_-]|$)',
      '*.css',
      '*.ts',
      '*.tsx',
      '*.mjs',
      ':!**/generated/**',
      ':!**/test/**',
    ],
    { cwd: new URL('../../../', import.meta.url), encoding: 'utf8' },
  );
  expect(result.error).toBeUndefined();
  // git grep exits 1 when no tracked source contains the retired names.
  expect(result.status, result.stdout || result.stderr).toBe(1);
});

it('rejects literal radius and paint and allows shared roles and square separators', () => {
  expect(productStyleLiterals('.a { border-radius: 7px; color: #123; background: red }')).toEqual([
    '.a { border-radius: 7px }',
    '.a { color: #123 }',
    '.a { background: red }',
  ]);
  expect(
    productStyleLiterals('.a { border-radius: var(--radius-field); color: var(--ink) }'),
  ).toEqual([]);
  expect(
    oneSidedRounded(`
      .head { border-radius: var(--radius-card) var(--radius-card) 0 0; border-bottom: 1px solid }
      .foot { border-radius: 0 0 var(--radius-card) var(--radius-card); border-top: 1px solid }
      .choice { border-radius: var(--radius-field); box-shadow: inset 0 0 0 1px currentColor }
      .stripe { border-radius: var(--radius-field); box-shadow: inset 2px 0 0 currentColor }
      .accent { border-radius: var(--radius-field); border-inline-start: 2px solid }
    `),
  ).toEqual(['.stripe', '.accent']);
});

it('keeps Colab, Remote and Digest on browser role tokens and stripe geometry', () => {
  const repo = new URL('../../../', import.meta.url);
  const colab = 'extensions/tmt-colab/typescript/app/src/';
  // Digest is served by Remote and shares its product stylesheets.
  const remote = 'extensions/tmt-remote/';
  const design = 'design/browser-ui/src/';
  const files = execFileSync(
    'git',
    [
      'ls-files',
      '-z',
      '--',
      design,
      colab,
      `${remote}rust/tmt-remote/assets/`,
      `${remote}typescript/remote-client/src/`,
    ],
    { cwd: repo, encoding: 'utf8' },
  )
    .split('\0')
    .filter((file) => file.endsWith('.css') && file !== `${colab}runtime/theme.css`);
  expect(files.some((file) => file.startsWith(colab))).toBe(true);
  expect(files.some((file) => file.startsWith(remote))).toBe(true);
  const allowedPaint = new Map([
    // An authored page canvas stays white through theme changes in both viewers.
    [
      `${colab}style.css`,
      [
        '.frame-host { background: #fff }',
        '.frame-host iframe { background: #fff }',
        '.tmt-block-mockup-frame iframe { background: #fff }',
      ],
    ],
    [
      `${colab}reader-style.css`,
      ['.frame-host { background: #fff }', '.frame-host iframe { background: #fff }'],
    ],
    // The remove control overlays arbitrary image pixels and carries fixed contrast.
    [
      `${colab}attachment-tray.css`,
      [
        '.attachment-pending-remove { background: rgb(20 30 35 / 0.72) }',
        '.attachment-pending-remove { --tmt-ui-color-text: #fff }',
        '.attachment-pending-remove { color: #fff }',
      ],
    ],
    // The template-rule label can be embedded in an authored frame without design tokens.
    [
      `${colab}page-frame.css`,
      ['> span { border-radius: var(--tmt-ui-radius-menu, 18px) !important }'],
    ],
  ]);
  const defects = files.flatMap((file) => {
    const css = readFileSync(new URL(file, repo), 'utf8');
    const stripes = oneSidedRounded(css);
    const literals = file.startsWith(design) ? [] : productStyleLiterals(css);
    return [
      ...stripes,
      ...literals.filter((literal) => !allowedPaint.get(file)?.includes(literal)),
    ].map((finding) => `${file}: ${finding}`);
  });
  expect(defects).toEqual([]);
});
