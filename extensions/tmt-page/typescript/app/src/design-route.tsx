import { pageHome } from '@tmt/browser-ui/shell';
/** The Design destination hosts the existing design-system library; it owns no content copy. */
import { text } from './strings.js';
import { useContext, useEffect, type ReactNode } from 'react';
import { useRouter, useRouterState, useRouteContext } from '@tanstack/react-router';
import { BrowserShell, HostedShell } from '@tmt/browser-ui/react';
import { shellRail, type ShellMenu, type ShellModule } from '@tmt/browser-ui/shell';
import { ShellHostSlot } from './colab-shell.js';
import { DesignLibrary } from './design-library.js';
import './design-route.css';
import { designBase } from './entry.js';
import { ShellNotices } from './shell-notices.js';

export function DesignRoute() {
  const slot = useContext(ShellHostSlot);
  const router = useRouter();
  const { transport } = useRouteContext({ from: '__root__' });
  const route = useRouterState({
    select: (state) => `${state.location.pathname}${state.location.searchStr}`,
  });
  // A point-and-fix link names its example as the hash (`#<component>:<id>`); the page reads it.
  const anchor = useRouterState({
    select: (state) => decodeURIComponent(state.location.hash.replace(/^#/, '')),
  });
  const base = designBase();
  const path = `${base}${route.slice('/design'.length)}`;
  const navigate = (href: string) => {
    void router.navigate({ href });
  };
  useEffect(() => {
    if (slot) slot.setTitle('Design');
    else document.title = 'Design · TMT';
  }, [slot]);
  // The router updates location before an outgoing route is unmounted. Do not let the docs'
  // default-route redirect take ownership of a navigation leaving Design.
  if (route !== '/design' && !route.startsWith('/design/') && !route.startsWith('/design?'))
    return null;
  const host: ShellModule = {
    extension: 'colab',
    rail: {
      label: text.product,
      icon: 'file-text',
      path: `${location.origin}${pageHome}`,
      order: 100,
    },
    menu: [],
    settings: [],
  };
  const shell = (
    menu: ShellMenu,
    content: ReactNode,
    select: (id: string, href: string) => boolean,
  ) =>
    slot ? (
      <HostedShell slot={slot} menu={menu} select={select}>
        <ShellNotices>{content}</ShellNotices>
      </HostedShell>
    ) : (
      <BrowserShell
        view={{
          rail: shellRail(
            undefined,
            { origin: location.origin, href: `${location.origin}${base}/` },
            host,
          ),
          menu,
        }}
        select={select}
      >
        <ShellNotices>{content}</ShellNotices>
      </BrowserShell>
    );
  return (
    <DesignLibrary
      transport={transport}
      path={path}
      anchor={anchor}
      navigate={navigate}
      shell={shell}
    />
  );
}
