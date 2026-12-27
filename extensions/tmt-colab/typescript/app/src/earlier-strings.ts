/** What left a page and can come back for seven days (#8101). The words load with the blocks: in
 * `strings.ts` they would be in first paint. */
export const earlierText = {
  title: 'Earlier text',
  versions: 'Versions',
  version: (revision: number, time: string) => `v${revision} · ${time}`,
  reading: 'Reading…',
  none: 'This block had no other text in the last 7 days.',
  failed: 'The earlier text could not be read. Close this and try again.',
  highlighted: 'Highlighted: not in the text now. Earlier text is kept for 7 days.',
  kept: 'Earlier text is kept for 7 days.',
  unknown: 'Unknown',
  copy: 'Copy',
  copied: 'Copied.',
  copyFailed: 'Could not copy.',
  putTextBack: 'Put this text back',
  removedTitle: 'Removed blocks',
  nothingRemoved: 'No block was removed in the last 7 days.',
  removedFailed: 'The removed blocks could not be read. Close this and try again.',
  removedKept: 'Removed blocks are kept for 7 days.',
  removedBy: (name: string | undefined, time: string) => {
    const when = time.replace(/^(?:Today|Yesterday)/u, (day) => day.toLowerCase());
    return name ? `removed by ${name} · ${when}` : `removed ${when}`;
  },
  under: (count: number) => (count === 1 ? 'with 1 block in it' : `with ${count} blocks in it`),
  putBack: 'Put back',
  putBackNamed: (opening: string) => `Put back: ${opening}`,
  isBack: 'The block is back.',
  notBack: 'The block was not put back. Reload the page, then try again.',
  /** Today 14:20, Yesterday 18:10, or Dec 16, 09:30. */
  time: (at: number, now: number) => {
    const day = new Date(at).toDateString();
    const yesterday = new Date(now);
    yesterday.setDate(yesterday.getDate() - 1);
    const clock = new Date(at).toLocaleTimeString('en-GB', {
      hour: '2-digit',
      minute: '2-digit',
    });
    if (day === new Date(now).toDateString()) return `Today ${clock}`;
    if (day === yesterday.toDateString()) return `Yesterday ${clock}`;
    return `${new Date(at).toLocaleDateString('en-US', { month: 'short', day: 'numeric' })}, ${clock}`;
  },
  kinds: {
    paragraph: 'Paragraph',
    heading: 'Heading',
    list: 'List',
    todo: 'To-do',
    quote: 'Quote',
    callout: 'Callout',
    code: 'Code',
    question: 'Question',
    table: 'Table',
    row: 'Table row',
    card: 'Card',
    image: 'Image',
    mockup: 'Mockup',
    divider: 'Divider',
    chart: 'Chart',
    diagram: 'Diagram',
    'work-bundle': 'Work bundle',
    'page-view': 'Page view',
  },
};
