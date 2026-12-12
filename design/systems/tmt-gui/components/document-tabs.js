// This tag renders the real browser-ui BrowserDocumentTabs supplied by runtime 4 (#7522). `items` is
// one comma-separated entry per open page: `title`, then an optional kind (`page`, `team`, `agent`)
// and `!` when the page needs the reader, as `Core tracking:team:!`. `current` names the open page by
// title. `words` gives the five words the strip says, in a page's own language: Close, more, tabs,
// Close others and needs you; any other count keeps the English ones. A mockup's tabs switch and
// close in place; nothing else opens or closes a page.
export default ({ React, ui }) => ({ items = '', current, label = 'Open pages', words = '' }) => {
  const said = words.split(',').map((word) => word.trim());
  const own = said.length === 5 && said.every(Boolean)
    ? {
        close: (title) => `${said[0]} ${title}`,
        more: (count) => `${count} ${said[1]}`,
        count: (count) => `${count} ${said[2]}`,
        closeOthers: said[3],
        needsYou: said[4],
      }
    : undefined;
  const initial = items.split(',').map((entry) => entry.trim()).filter(Boolean).map((entry, index) => {
    const [title = '', kind = '', flag = ''] = entry.split(':').map((part) => part.trim());
    return {
      id: `${index}:${title}`,
      title,
      ...(['page', 'team', 'agent'].includes(kind) ? { kind } : {}),
      ...(flag === '!' || kind === '!' ? { attention: true } : {}),
    };
  });
  const [tabs, setTabs] = React.useState(initial);
  const [open, setOpen] = React.useState(() => initial.find((tab) => tab.title === current)?.id ?? initial[0]?.id);
  return React.createElement(ui.BrowserDocumentTabs, {
    tabs,
    current: open,
    label,
    onSelect: setOpen,
    onClose: (id) => setTabs((all) => all.filter((tab) => tab.id !== id)),
    onCloseOthers: (id) => setTabs((all) => all.filter((tab) => tab.id === id)),
    ...(own ? { words: own } : {}),
  });
};
