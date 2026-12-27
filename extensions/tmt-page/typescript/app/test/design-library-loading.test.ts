import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it } from 'vite-plus/test';
import { DesignLibraryLoading } from '../src/design-library-loading.js';

it('the Design docs loading view has no head row and says so, keeping the bar offset (#7305)', () => {
  const html = renderToStaticMarkup(createElement(DesignLibraryLoading));
  expect(html).toBe('<p role="status" data-shell-head-none="true">Loading design library…</p>');
});
