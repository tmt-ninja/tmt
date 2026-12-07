import { expect, it } from 'vite-plus/test';
import { renderToStaticMarkup } from 'react-dom/server';
import { DataTable } from '../src/data-table/index.js';
import { UiTheme } from '../src/ui/theme.js';

type Row = { id: string; title: string };
const rows: Row[] = Array.from({ length: 500 }, (_, n) => ({
  id: `p${n}`,
  title: `Page ${n + 1}`,
}));
const table = (windowed?: { estimate: number }) =>
  renderToStaticMarkup(
    <UiTheme>
      <DataTable<Row>
        label="Pages"
        rows={rows}
        rowKey={(row) => row.id}
        rowLabel={(row) => row.title}
        columns={[{ id: 'title', header: 'Page', role: 'primary', text: (row) => row.title }]}
        windowed={windowed}
      />
    </UiTheme>,
  );
const drawn = (markup: string) => markup.match(/data-table-row=""/g)?.length ?? 0;

it('draws every row unless asked to window them', () => {
  expect(drawn(table())).toBe(500);
  expect(table()).not.toContain('tmt-data-table-space');
});

it('a windowed table draws the first screen and spaces the rest, still counting every row', () => {
  const markup = table({ estimate: 44 });
  // Before any layout, a tall window's rows and the overscan: far fewer than 500.
  expect(drawn(markup)).toBeGreaterThan(10);
  expect(drawn(markup)).toBeLessThan(60);
  expect(markup).toContain('aria-rowcount="501"');
  expect(markup).toContain('aria-rowindex="2"');
  // The undrawn rows keep their estimated height in one spacer below.
  const space = /class="tmt-data-table-space" style="height:(\d+)px"/.exec(markup);
  expect(Number(space?.[1])).toBe((500 - drawn(markup)) * 44);
});
