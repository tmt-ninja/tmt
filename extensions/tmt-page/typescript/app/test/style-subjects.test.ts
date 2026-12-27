import { expect, it } from 'vite-plus/test';
// @ts-expect-error The verifier is a plain script with no type declarations.
import { unnamedSubjects } from '../../../scripts/verify-style-subjects.mjs';

// The browser computes the whole page's style after each insertion when one rule asks `:has()`
// (#9083) or looks at the element before (#9243), and styles elements it does not name. The build
// refuses such a rule.
it.each([
  '.bar:has(.tabs) > *',
  '.bar:has(.tabs) :is(.status, .actions) > *',
  '.block:has(> .menu[data-sheet]) > :not(.menu, .handle)',
  '.block:not(:has(.menu)) + :not(:is(.a, :not(.b:has(.c))))',
  '.block:has(.menu) :is(.a, *)',
  '.block:has(.menu) > :hover',
  ':is(.block:has(.menu) > *)',
  '.body > * + *',
  '.body > :where(* + *)',
  ':where(.prose) > :where(:first-child, style + *)',
  '.a ~ :not(.b)',
])('refuses %s', (selector) => {
  expect(unnamedSubjects(`${selector}{color:red}`)).toEqual([selector]);
});

it.each([
  '.bar:has(.tabs) > .status',
  '.bar:has(.tabs) > .status::before',
  '.bar:has(.tabs) > [data-part="a b"]:not(:first-child)',
  '.bar:has(.tabs) > :is(.status, .actions)',
  '.bar:has(.tabs) h2',
  '.bar:has(> *)',
  '.bar > *',
  ':root:has(.menu)',
  '.body > :where(:not(:first-child))',
  '.block + .block',
  ':where(.prose) > :where(:first-child, :is(style, script) + :is(h1, dl))',
  '.a + .b > *',
])('takes %s', (selector) => {
  expect(unnamedSubjects(`${selector}{color:red}`)).toEqual([]);
});

it('reads rules inside other rules, conditions, comments and strings', () => {
  expect(
    unnamedSubjects(
      `/* .a:has(b) > * {} */.x{content:"{.a:has(b) > *"}` +
        `@media (width>1px){@layer a{.a:has(b)>*,.c{top:0}}}` +
        `.d:has(e){color:red;> *{top:0}&>:not(.f){top:0}.g{top:0}}@keyframes k{0%{top:0}}`,
    ),
  ).toEqual(['.a:has(b)>*', ':is(.d:has(e)) > *', ':is(.d:has(e))>:not(.f)']);
});
