import { createBusyMark } from '@tmt/browser-ui/static';

/** A Remote page's wait for its first read: the busy mark, centred where the read fills. */
export function pageLoading(): HTMLElement {
  const row = document.createElement('p');
  row.className = 'tmt-page-loading';
  row.setAttribute('role', 'status');
  row.setAttribute('aria-label', 'Loading');
  const mark = createBusyMark(document);
  // The ring that the shell shows first (#9336).
  mark.className += ' tmt-ui-busy-steps';
  row.append(mark);
  return row;
}
