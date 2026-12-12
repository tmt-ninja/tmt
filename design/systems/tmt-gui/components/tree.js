// This tag renders the real browser-ui BrowserTree supplied by runtime 4 (#7522). `items` is one
// comma-separated entry per row, depth-first: leading `>` marks the depth, then `label`, an optional
// `agent` kind and an optional needs-you count, as `>>gui-4:agent:1`. `current` and `open` name rows
// by label; `filter-from` draws the filter once the tree has that many rows.
export default ({ React, ui }) => ({ items = '', current, open = '', label = 'Tree', 'filter-from': filterFrom, 'filter-label': filterLabel }) => {
  const rows = items.split(',').map((entry) => entry.trim()).filter(Boolean).map((entry, index) => {
    const depth = entry.length - entry.replace(/^>+/, '').length;
    const [name = '', kind = '', count = ''] = entry.slice(depth).split(':').map((part) => part.trim());
    const needs = Number.parseInt(count, 10);
    return { id: `${index}:${name}`, label: name, depth, agent: kind === 'agent', ...(needs > 0 ? { count: needs } : {}) };
  });
  // A row deeper than one below its parent joins the deepest one there is.
  rows.forEach((row, index) => { row.depth = Math.min(row.depth, index ? rows[index - 1].depth + 1 : 0); });
  const byLabel = (name) => rows.find((row) => row.label === name)?.id;
  const from = Number.parseInt(filterFrom ?? '', 10);
  return React.createElement(ui.BrowserTree, {
    rows,
    label,
    current: current ? byLabel(current) : undefined,
    open: open.split(',').map((name) => byLabel(name.trim())).filter(Boolean),
    ...(Number.isFinite(from) ? { filterFrom: from } : {}),
    ...(filterLabel ? { filterLabel } : {}),
  });
};
