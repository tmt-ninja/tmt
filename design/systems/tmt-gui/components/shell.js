// The real shell renders the page-authored rail inside its originating stage. It carries the
// product's common controls, so its pill opens the whole menu: Search, the modules, the theme and
// the pairing line (#7026). `open` shows that menu as the page draws it.
export default ({ React, ui }) => {
  const common = { openSearch() {}, remote: { kind: 'unconfirmed', href: '#' } };
  return function Shell({ items = 'Colab,Design', open = false, children }) {
    // One view per item list: a new view redraws the shell, which closes an open menu.
    const view = React.useMemo(() => ({
      rail: {
        main: items.split(',').map((item) => item.trim()).filter(Boolean).map((label, index) => ({
          id: String(index), label, icon: 'box', href: '#', current: index === 0,
        })),
        bottom: [],
      },
    }), [items]);
    // The page mounts once the shell has drawn its controls; the menu opens after this commit's
    // effects, when the shared bar holds the pill.
    const opened = React.useCallback((node) => {
      if (!open || !node) return;
      requestAnimationFrame(() => {
        const pill = node.closest('.tmt-ui-shell')?.querySelector('.tmt-ui-shell-open');
        // Open, not toggle: a development ref runs twice.
        if (pill?.getAttribute('aria-expanded') !== 'true') pill?.click();
      });
    }, [open]);
    return React.createElement(ui.UiTheme, null, React.createElement(ui.BrowserShell,
      { view, select: () => true, commonControls: common },
      React.createElement('div', { ref: opened, style: { display: 'contents' } }, children)));
  };
};
