import { expect, it } from 'vite-plus/test';
import { renderToStaticMarkup } from 'react-dom/server';
import { BrowserPageSubheader } from '../src/list-table.js';

it('renders the subheader optional count, subtitle and actions without inventing them', () => {
  const basic = renderToStaticMarkup(<BrowserPageSubheader title="People" />);
  expect(basic).not.toContain('tmt-ui-shell-count');
  const full = renderToStaticMarkup(
    <BrowserPageSubheader
      title="People"
      count={4}
      subtitle="Four people"
      actions={<button>Invite</button>}
    />,
  );
  expect(full).toContain('tmt-ui-shell-count');
  expect(full).toContain('Four people');
  expect(full).toContain('Invite');
});
