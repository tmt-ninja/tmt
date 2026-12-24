/** HTML pages with a design of their own, for the sheet (#9003): a colored banner, a dark page and a
 * plain white one. */
const WORDS = 'The team kept the order of the list and moved only what was asked for this week. ';
const section = (title: string, n: number) =>
  `<h2>${title}</h2><p id="p${n}">Passage ${n} of the page. ${WORDS.repeat(3)}</p>` +
  `<p>${WORDS.repeat(4)}</p><ul><li>First point</li><li>Second point</li><li>Third point</li></ul>` +
  `<p>${WORDS.repeat(5)}</p>`;
const body = ['Where we are', 'What changed', 'Open points', 'Next steps', 'Notes']
  .map((title, at) => section(title, at + 1))
  .join('');
const page = (css: string, head: string) =>
  `<style>*{box-sizing:border-box}body{margin:0;font:16px/1.65 system-ui}main{max-width:760px;margin:0 auto;padding:32px 24px 64px}h2{margin:36px 0 8px}${css}</style>${head}<main>${body}</main>`;

export const sheetPages = {
  banner: page(
    'body{background:#f6f3ee;color:#24211c}header{padding:56px 24px;background:#1f5c4d;color:#fff}header>div{max-width:712px;margin:auto}h1{margin:0 0 8px;font-size:40px;line-height:1.15}header p{margin:0}',
    '<header><div><h1>Autumn review</h1><p>A page with a banner from edge to edge.</p></div></header>',
  ),
  dark: page(
    'html,body{background:#11151c;color:#dbe2ee}h1{margin:0;padding:48px 24px 0;max-width:760px;margin:auto}a{color:#9ec1ff}',
    '<h1>Night shift</h1>',
  ),
  /** No headings, and words to the very edge. */
  bare: `<style>body{margin:0;font:16px/1.65 system-ui}</style><p id="p1">Passage 1 of the page. ${WORDS.repeat(8)}</p><p id="p2">Passage 2 of the page. ${WORDS.repeat(8)}</p><p id="p3">Passage 3 of the page. ${WORDS.repeat(8)}</p>`,
  white: page('h1{max-width:760px;margin:auto;padding:40px 24px 0}', '<h1>Plain notes</h1>'),
};
export type SheetPage = keyof typeof sheetPages;
