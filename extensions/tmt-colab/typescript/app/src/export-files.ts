/** What the export panel shows before a copy is made. The code that makes one loads with it (`dialogs.ts`). */
export const DISCLOSURE =
  'This creates an unencrypted copy of the page. Anyone with these files can read it.';
/** A published file name: one of the four page files, or `attachments/<attachmentId>`. */
export type ExportFile = string;
/** The four page files every export publishes, in order; a page's `work.json` follows its HTML when it has work, a page that opts in to the runtime adds `page.standalone.html` (#1693), and attachments sit between the conversations and the manifest. */
export const PAGE_FILES: readonly ExportFile[] = [
  'page.html',
  'conversations.json',
  'conversations.md',
  'manifest.json',
];
/** The page with its runtime inside, for a page that opts in (#1693). */
export const STANDALONE_FILE: ExportFile = 'page.standalone.html';
