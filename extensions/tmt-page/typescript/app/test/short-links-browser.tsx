/** Browser-only fixture over the existing transport port; no native state or services. */
import { createRoot, type Root } from 'react-dom/client';
import { RouterProvider } from '@tanstack/react-router';
import { createAppRouter } from '../src/router.js';
import { localTransport } from '../src/transport.js';
let root: Root | undefined;
export function mount(
  prefix: string,
  collision = true,
  deleted = false,
  publicPath = false,
  read?: string,
  /** A raw public fragment, with a page that has an element named `digest-matrix` far down. */
  fragment?: string,
) {
  root?.unmount();
  document.getElementById('short-fixture')?.remove();
  document.getElementById('root')?.setAttribute('hidden', '');
  const host = document.createElement('div');
  host.id = 'short-fixture';
  document.body.append(host);
  const space = '10000000-0000-4000-8000-000000000001';
  document.querySelector('meta[name="tmt-colab-mount"]')?.remove();
  if (publicPath) {
    const meta = document.createElement('meta');
    meta.name = 'tmt-colab-mount';
    meta.content = '/r/abcdefghijklmnop/x/colab/';
    document.head.append(meta);
  }
  history.replaceState(
    null,
    '',
    publicPath
      ? `/page/${prefix}${fragment ?? (read ? `#read=${read}` : '')}`
      : read
        ? `/#space=${space}&path=${encodeURIComponent(`/short/${prefix}`)}&read=${read}`
        : `/#/short/${prefix}`,
  );
  const pages = [
    {
      id: '12345678-0000-4000-8000-000000000001',
      title: 'Original proposal',
      sharing: 'private' as const,
      source:
        '<h1>Original content</h1>' +
        (fragment === undefined
          ? ''
          : '<div style="height:3000px"></div><h2 id="digest-matrix">Digest matrix</h2><p>The matrix.</p><div style="height:1500px"></div>') +
        (read
          ? '<tmt-read data-id="10000000-0000-4000-8000-000000000401" data-agent="Agent 1" data-why="Read before deciding"><h2 data-title>Recommended passage</h2><p>The passage.</p></tmt-read>'
          : ''),
    },
  ];
  if (collision)
    pages.push({
      id: '12345678-1000-4000-8000-000000000002',
      title: 'Later proposal',
      sharing: 'private',
      source: '<h1>Later content</h1>',
    });
  const known = pages.map((page, index) => ({
    pageId: page.id,
    deleted: deleted && index === 0,
  }));
  // The two IDs part at their tenth character.
  const shortLength = collision ? 10 : undefined;
  const transport = localTransport(
    'Colab',
    pages.filter((_page, index) => !deleted || index !== 0),
  );
  const spaceHome = transport.spaceHome;
  transport.spaceHome = async () => {
    const home = await spaceHome();
    return { ...home, pages: home.pages.map((page) => ({ ...page, shortLength })) };
  };
  transport.namedPages = async (selector) => ({
    pages: known.filter((page) => page.pageId.startsWith(selector)),
    more: false,
  });
  root = createRoot(host);
  // The router starts with no catalog, so a public path resolves against the freshly loaded one;
  // a fragment case starts from the catalog the real boot hands it, so an anchor can ride.
  root.render(
    <RouterProvider
      router={createAppRouter(
        transport,
        publicPath || read ? space : undefined,
        fragment === undefined ? [] : [{ pageId: pages[0]!.id, shortLength }],
      )}
    />,
  );
}
